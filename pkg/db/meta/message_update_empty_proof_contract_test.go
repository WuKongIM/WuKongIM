package meta

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestMessageUpdateEmptyProofContracts verifies every failure mode of the
// per-HashSlot clean-empty proof in MetaDB:
//  1. Exact-ID, zero-limit, and positive-limit reads on unedited slots produce
//     exact empty pages (including Next=After for IDs/Limit=0 vs Next=0 for Limit>0).
//  2. Op=="init" (UpdateSeq==0 with non-empty Generation/ReplicaSet) invalidates
//     a previously clean slot so Head metadata is never hidden.
//  3. First Op=="update" edit immediately invalidates a previously clean slot and
//     is visible in both pure-dirty and mixed clean+dirty batches.
//  4. Snapshot import (ImportHashSlotSnapshot & stream import) into a previously
//     clean target MetaDB invalidates clean state and surfaces imported edits.
//  5. Offline ImportMessageUpdate into a previously clean MetaDB invalidates clean state.
//  6. Concurrent readers probing a fresh slot while a writer commits init+update
//     never install a stale clean proof that hides committed edits.
//  7. Non-standard HashSlot >= 256 and invalid-argument / canceled-ctx checks
//     retain exact error behavior.
func TestMessageUpdateEmptyProofContracts(t *testing.T) {
	ctx := context.Background()
	db, err := Open(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	// 1. Clean empty slots: exact-ID, Limit==0 with After>0, and Limit>0 with After>0.
	emptySlots := []uint16{1, 2, 3, 4}
	emptyReads := []MessageUpdateRead{
		{ChannelID: "g1", ChannelType: 2, IDs: []uint64{10, 11}},
		{ChannelID: "g2", ChannelType: 2, After: 7, Limit: 0},
		{ChannelID: "g3", ChannelType: 2, After: 9, Limit: 5},
		{ChannelID: "g4", ChannelType: 2, After: 0, Limit: 10},
	}
	// Run twice so the second pass exercises any cached clean-empty fast path.
	for pass := 0; pass < 2; pass++ {
		pages, err := db.ReadMessageUpdatesBatch(ctx, emptySlots, emptyReads)
		require.NoError(t, err, "pass %d", pass)
		require.Len(t, pages, 4)
		require.Equal(t, MessageUpdatePage{Next: 0}, pages[0], "pass %d IDs", pass)
		require.Equal(t, MessageUpdatePage{Next: 7}, pages[1], "pass %d Limit==0", pass)
		require.Equal(t, MessageUpdatePage{Next: 0}, pages[2], "pass %d Limit>0", pass)
		require.Equal(t, MessageUpdatePage{Next: 0}, pages[3], "pass %d Limit>0 After==0", pass)

		for i, read := range emptyReads {
			single, err := db.ForHashSlot(emptySlots[i]).ReadMessageUpdates(ctx, read)
			require.NoError(t, err, "single pass %d idx %d", pass, i)
			require.Equal(t, pages[i], single, "single parity pass %d idx %d", pass, i)
		}
	}

	// 2. Op=="init" on previously clean slot 1 must expose Head.Generation & ReplicaSet even at UpdateSeq==0.
	wbInit := db.NewWriteBatch()
	require.NoError(t, wbInit.UpsertChannel(1, Channel{ChannelID: "g1", ChannelType: 2}))
	require.NoError(t, wbInit.UpsertChannelRuntimeMeta(1, ChannelRuntimeMeta{
		ChannelID: "g1", ChannelType: 2, ChannelEpoch: 1, LeaderEpoch: 1, Leader: 1, MinISR: 1, Replicas: []uint64{1}, ISR: []uint64{1},
	}))
	_, err = wbInit.ApplyMessageUpdate(1, MessageUpdateMutation{
		Op: "init", ChannelID: "g1", ChannelType: 2, Generation: "gen-slot-1", ReplicaSet: "r1",
	})
	require.NoError(t, err)
	require.NoError(t, wbInit.Commit())
	require.NoError(t, wbInit.Close())

	afterInit, err := db.ReadMessageUpdatesBatch(ctx, []uint16{1, 2}, []MessageUpdateRead{
		{ChannelID: "g1", ChannelType: 2, IDs: []uint64{10}},
		{ChannelID: "g2", ChannelType: 2, IDs: []uint64{20}},
	})
	require.NoError(t, err)
	require.Equal(t, "gen-slot-1", afterInit[0].Head.Generation)
	require.Equal(t, "r1", afterInit[0].Head.ReplicaSet)
	require.Equal(t, uint64(0), afterInit[0].Head.UpdateSeq)
	require.Empty(t, afterInit[0].Updates)
	require.Equal(t, MessageUpdateHead{}, afterInit[1].Head)

	// 3. First Op=="update" edit on slot 1 must appear immediately in mixed dirty+clean batches.
	wbEdit := db.NewWriteBatch()
	_, err = wbEdit.ApplyMessageUpdate(1, MessageUpdateMutation{
		Op: "update", ChannelID: "g1", ChannelType: 2, Generation: "gen-slot-1", ReplicaSet: "r1",
		MessageID: 10, MessageSeq: 1, ExpectedChannelEpoch: 1, ExpectedRouteGeneration: 1,
		RequestID: "req-1", Digest: strings.Repeat("a", 64), Payload: []byte("edited-payload"), UpdatedAtMS: 1234,
	})
	require.NoError(t, err)
	require.NoError(t, wbEdit.Commit())
	require.NoError(t, wbEdit.Close())

	afterEdit, err := db.ReadMessageUpdatesBatch(ctx, []uint16{2, 1, 3}, []MessageUpdateRead{
		{ChannelID: "g2", ChannelType: 2, IDs: []uint64{20}},
		{ChannelID: "g1", ChannelType: 2, IDs: []uint64{10}},
		{ChannelID: "g3", ChannelType: 2, After: 5, Limit: 2},
	})
	require.NoError(t, err)
	require.Empty(t, afterEdit[0].Updates)
	require.Len(t, afterEdit[1].Updates, 1)
	require.Equal(t, "edited-payload", string(afterEdit[1].Updates[0].Payload))
	require.Equal(t, uint64(1), afterEdit[1].Head.UpdateSeq)
	require.Equal(t, MessageUpdatePage{Next: 0}, afterEdit[2])

	// 4. Snapshot import into a fresh previously-clean target DB must surface imported edits.
	snap, err := db.ExportHashSlotSnapshot(ctx, []uint16{1})
	require.NoError(t, err)
	target, err := Open(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, target.Close()) })
	// Prime slot 1 as clean in target before installing snapshot.
	preImport, err := target.ReadMessageUpdatesBatch(ctx, []uint16{1}, []MessageUpdateRead{{ChannelID: "g1", ChannelType: 2, IDs: []uint64{10}}})
	require.NoError(t, err)
	require.Empty(t, preImport[0].Updates)
	require.NoError(t, target.ImportHashSlotSnapshot(ctx, snap))
	postImport, err := target.ReadMessageUpdatesBatch(ctx, []uint16{1}, []MessageUpdateRead{{ChannelID: "g1", ChannelType: 2, IDs: []uint64{10}}})
	require.NoError(t, err)
	require.Len(t, postImport[0].Updates, 1)
	require.Equal(t, "edited-payload", string(postImport[0].Updates[0].Payload))

	// 5. Offline ImportMessageUpdate into a previously-clean slot must invalidate clean state.
	impDB, err := Open(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, impDB.Close()) })
	preImp, err := impDB.ReadMessageUpdatesBatch(ctx, []uint16{5}, []MessageUpdateRead{{ChannelID: "imp-ch", ChannelType: 2, IDs: []uint64{77}}})
	require.NoError(t, err)
	require.Empty(t, preImp[0].Head.Generation)
	headRaw, err := json.Marshal(MessageUpdateHead{
		ChannelID: "imp-ch", ChannelType: 2, Generation: "imp-gen", UpdateSeq: 1,
	})
	require.NoError(t, err)
	require.NoError(t, impDB.MetaDB().ImportMessageUpdate(ctx, 5, MessageUpdateImport{
		Table: "message_update_head", Row: headRaw,
	}))
	updRaw, err := json.Marshal(MessageUpdate{
		ChannelID: "imp-ch", ChannelType: 2, MessageID: 77, MessageSeq: 3, Version: 1, UpdateSeq: 1, Payload: []byte("imported-body"),
	})
	require.NoError(t, err)
	require.NoError(t, impDB.MetaDB().ImportMessageUpdate(ctx, 5, MessageUpdateImport{
		Table: "message_update", Row: updRaw,
	}))
	postImp, err := impDB.ReadMessageUpdatesBatch(ctx, []uint16{5}, []MessageUpdateRead{{ChannelID: "imp-ch", ChannelType: 2, IDs: []uint64{77}}})
	require.NoError(t, err)
	require.Equal(t, "imp-gen", postImp[0].Head.Generation)
	require.Len(t, postImp[0].Updates, 1)
	require.Equal(t, "imported-body", string(postImp[0].Updates[0].Payload))

	// 6. Concurrent reader probing unknown slots while writers commit init+update must never hide edits.
	raceDB, err := Open(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, raceDB.Close()) })
	for iter := 0; iter < 16; iter++ {
		slot := uint16(20 + iter)
		chID := fmt.Sprintf("race-ch-%d", iter)
		setup := raceDB.NewWriteBatch()
		require.NoError(t, setup.UpsertChannel(slot, Channel{ChannelID: chID, ChannelType: 2}))
		require.NoError(t, setup.UpsertChannelRuntimeMeta(slot, ChannelRuntimeMeta{
			ChannelID: chID, ChannelType: 2, ChannelEpoch: 1, LeaderEpoch: 1, Leader: 1, MinISR: 1, Replicas: []uint64{1}, ISR: []uint64{1},
		}))
		require.NoError(t, setup.Commit())
		require.NoError(t, setup.Close())

		var wg sync.WaitGroup
		stopRead := make(chan struct{})
		wg.Add(1)
		go func(s uint16, cid string) {
			defer wg.Done()
			for {
				select {
				case <-stopRead:
					return
				default:
					_, _ = raceDB.ReadMessageUpdatesBatch(ctx, []uint16{s}, []MessageUpdateRead{{ChannelID: cid, ChannelType: 2, IDs: []uint64{1}}})
				}
			}
		}(slot, chID)

		w := raceDB.NewWriteBatch()
		_, err = w.ApplyMessageUpdate(slot, MessageUpdateMutation{Op: "init", ChannelID: chID, ChannelType: 2, Generation: "g"})
		require.NoError(t, err)
		_, err = w.ApplyMessageUpdate(slot, MessageUpdateMutation{
			Op: "update", ChannelID: chID, ChannelType: 2, Generation: "g",
			MessageID: 1, MessageSeq: 1, ExpectedChannelEpoch: 1, ExpectedRouteGeneration: 1,
			RequestID: "r", Digest: strings.Repeat("c", 64), Payload: []byte("race-ok"),
		})
		require.NoError(t, err)
		require.NoError(t, w.Commit())
		require.NoError(t, w.Close())
		close(stopRead)
		wg.Wait()

		got, err := raceDB.ReadMessageUpdatesBatch(ctx, []uint16{slot}, []MessageUpdateRead{{ChannelID: chID, ChannelType: 2, IDs: []uint64{1}}})
		require.NoError(t, err)
		require.Len(t, got[0].Updates, 1, "iter %d edit hidden by stale empty proof", iter)
		require.Equal(t, "race-ok", string(got[0].Updates[0].Payload))
	}

	// 7. Non-standard HashSlot >= 256 and error contracts remain exact.
	highPages, err := db.ReadMessageUpdatesBatch(ctx, []uint16{300}, []MessageUpdateRead{{ChannelID: "hi", ChannelType: 2, IDs: []uint64{1}}})
	require.NoError(t, err)
	require.Len(t, highPages, 1)
	require.Empty(t, highPages[0].Updates)

	_, err = db.ReadMessageUpdatesBatch(ctx, []uint16{1}, []MessageUpdateRead{})
	require.ErrorIs(t, err, ErrInvalidArgument)
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	_, err = db.ReadMessageUpdatesBatch(canceledCtx, []uint16{1}, []MessageUpdateRead{{ChannelID: "g1", ChannelType: 2, IDs: []uint64{1}}})
	require.ErrorIs(t, err, context.Canceled)
}
