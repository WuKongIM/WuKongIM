package meta

import (
	"context"
	"strings"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/stretchr/testify/require"
)

// TestSlotWitnessOptContract defines all failure modes for generation-fenced
// emptiness witnesses on ListPendingMessageUpdates,
// ListMessageUpdateRetentionCandidates, and LoadHashSlotMigrationState before
// implementation:
//  1. Clean empty standard HashSlots (0..255) probe once and subsequently
//     short-circuit with 0 allocs/op on ListPendingMessageUpdates,
//     ListMessageUpdateRetentionCandidates, and LoadHashSlotMigrationState.
//  2. Writing a message update (ApplyMessageUpdate init + update) immediately
//     invalidates the message-update emptiness witness so both
//     ListPendingMessageUpdates and ListMessageUpdateRetentionCandidates return
//     the committed row.
//  3. An orphan raw TableIDMessageUpdatePending or TableIDMessageUpdate row
//     (without TableIDMessageUpdateHead) is NEVER skipped by the probe.
//  4. Writing, updating, and deleting HashSlotMigrationState via BOTH Shard
//     methods and WriteBatch immediately invalidate the migration witness.
//  5. DeleteHashSlot / snapshot import resets witnesses cleanly for re-probing.
//  6. Non-standard HashSlots (>=256), canceled contexts, and closed DBs behave
//     correctly and fail closed.
func TestSlotWitnessOptContract(t *testing.T) {
	db, err := Open(t.TempDir())
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	ctx := context.Background()

	// 1. Cold empty HashSlot 7 probes once and then hits 0 allocs/op.
	store7 := db.ForHashSlot(7)
	rows, _, done, err := store7.ListPendingMessageUpdates(ctx, MessageUpdatePendingCursor{}, 8)
	require.NoError(t, err)
	require.Empty(t, rows)
	require.True(t, done)

	retRows, _, retDone, err := store7.ListMessageUpdateRetentionCandidates(ctx, MessageUpdateRetentionCursor{}, 8)
	require.NoError(t, err)
	require.Empty(t, retRows)
	require.True(t, retDone)

	_, err = db.LoadHashSlotMigrationState(ctx, 7)
	require.ErrorIs(t, err, ErrNotFound)

	if !raceEnabled {
		pendingAllocs := testing.AllocsPerRun(50, func() {
			r, _, d, e := store7.ListPendingMessageUpdates(ctx, MessageUpdatePendingCursor{}, 8)
			if e != nil || len(r) != 0 || !d {
				t.Fatalf("clean ListPendingMessageUpdates = (%d, %v, %v)", len(r), d, e)
			}
		})
		if pendingAllocs != 0 {
			t.Fatalf("clean ListPendingMessageUpdates allocs = %.1f/op, want 0", pendingAllocs)
		}

		retAllocs := testing.AllocsPerRun(50, func() {
			r, _, d, e := store7.ListMessageUpdateRetentionCandidates(ctx, MessageUpdateRetentionCursor{}, 8)
			if e != nil || len(r) != 0 || !d {
				t.Fatalf("clean ListMessageUpdateRetentionCandidates = (%d, %v, %v)", len(r), d, e)
			}
		})
		if retAllocs != 0 {
			t.Fatalf("clean ListMessageUpdateRetentionCandidates allocs = %.1f/op, want 0", retAllocs)
		}

		migAllocs := testing.AllocsPerRun(50, func() {
			_, ok, e := db.meta.HashSlot(7).LoadHashSlotMigrationState(ctx)
			if e != nil || ok {
				t.Fatalf("clean LoadHashSlotMigrationState = (%v, %v)", ok, e)
			}
		})
		if migAllocs != 0 {
			t.Fatalf("clean LoadHashSlotMigrationState allocs = %.1f/op, want 0", migAllocs)
		}
	}

	// 2. ApplyMessageUpdate immediately invalidates witness for slot 7.
	wb := db.NewWriteBatch()
	require.NoError(t, wb.UpsertChannel(7, Channel{ChannelID: "g-edit", ChannelType: 2}))
	_, err = wb.batch.CreateChannelRuntimeMeta(HashSlot(7), ChannelRuntimeMeta{
		ChannelID:       "g-edit",
		ChannelType:     2,
		ChannelEpoch:    1,
		LeaderEpoch:     1,
		RouteGeneration: 1,
		Replicas:        []uint64{1},
		ISR:             []uint64{1},
		Leader:          1,
		MinISR:          1,
		Status:          1,
	})
	require.NoError(t, err)
	initRes, err := wb.ApplyMessageUpdate(7, MessageUpdateMutation{
		Op:          "init",
		ChannelID:   "g-edit",
		ChannelType: 2,
		Generation:  "gen-1",
	})
	require.NoError(t, err)
	updRes, err := wb.ApplyMessageUpdate(7, MessageUpdateMutation{
		Op:                      "update",
		ChannelID:               "g-edit",
		ChannelType:             2,
		Generation:              "gen-1",
		MessageID:               1001,
		MessageSeq:              10,
		ExpectedChannelEpoch:    1,
		ExpectedRouteGeneration: 1,
		RequestID:               "req-1",
		Digest:                  strings.Repeat("a", 64),
		Payload:                 []byte("edited-body"),
		UpdatedAtMS:             123456,
	})
	require.NoError(t, err)
	require.NoError(t, wb.Commit())
	require.Equal(t, "ok", initRes.Status)
	require.Equal(t, "ok", updRes.Status)

	rows, _, done, err = store7.ListPendingMessageUpdates(ctx, MessageUpdatePendingCursor{}, 8)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, uint64(1001), rows[0].MessageID)
	require.True(t, done)

	retRows, _, retDone, err = store7.ListMessageUpdateRetentionCandidates(ctx, MessageUpdateRetentionCursor{}, 8)
	require.NoError(t, err)
	require.Len(t, retRows, 1)
	require.Equal(t, uint64(1001), retRows[0].MessageID)
	require.True(t, retDone)

	// 3. Orphan Pending row without a Head row on slot 8 must NOT be falsely skipped.
	orphanBatch := db.engine.NewBatch()
	orphanRow := MessageUpdate{
		ChannelID:   "g-orphan",
		ChannelType: 2,
		MessageID:   2002,
		MessageSeq:  20,
		Version:     1,
		Pending:     1,
	}
	orphanPK := messageUpdatePendingTable.spec.Primary.Key(orphanRow)
	orphanKey, err := messageUpdatePendingTable.primaryRowKey(HashSlot(8), orphanPK)
	require.NoError(t, err)
	orphanVal, err := messageUpdatePendingTable.encodeValue(orphanKey, orphanRow)
	require.NoError(t, err)
	require.NoError(t, orphanBatch.Set(orphanKey, orphanVal))
	require.NoError(t, messageUpdatePendingTable.stagePutIndexEntries(orphanBatch, HashSlot(8), orphanRow, orphanPK, orphanVal))
	require.NoError(t, orphanBatch.Commit(false))
	require.NoError(t, orphanBatch.Close())

	// Even if ReadMessageUpdates probes slot 8 first, ListPendingMessageUpdates must still find orphanRow.
	_, err = db.ForHashSlot(8).ReadMessageUpdates(ctx, MessageUpdateRead{ChannelID: "g-other", ChannelType: 2, Limit: 4})
	require.NoError(t, err)
	orphanGot, _, _, err := db.ForHashSlot(8).ListPendingMessageUpdates(ctx, MessageUpdatePendingCursor{}, 8)
	require.NoError(t, err)
	require.Len(t, orphanGot, 1)
	require.Equal(t, uint64(2002), orphanGot[0].MessageID)

	// 4. HashSlotMigrationState writes via Shard AND WriteBatch invalidate immediately.
	state7 := HashSlotMigrationState{HashSlot: 7, SourceSlot: 1, TargetSlot: 2, Phase: 1, FenceIndex: 42, LastOutboxIndex: 42}
	require.NoError(t, db.UpsertHashSlotMigrationState(ctx, state7))
	gotMig, err := db.LoadHashSlotMigrationState(ctx, 7)
	require.NoError(t, err)
	require.Equal(t, state7, gotMig)
	require.NoError(t, db.DeleteHashSlotMigrationState(ctx, 7))
	_, err = db.LoadHashSlotMigrationState(ctx, 7)
	require.ErrorIs(t, err, ErrNotFound)

	// Probe slot 9 as clean first, then mutate via WriteBatch.
	_, err = db.LoadHashSlotMigrationState(ctx, 9)
	require.ErrorIs(t, err, ErrNotFound)
	wbMig := db.NewWriteBatch()
	state9 := HashSlotMigrationState{HashSlot: 9, SourceSlot: 3, TargetSlot: 4, Phase: 1, FenceIndex: 99, LastOutboxIndex: 99}
	require.NoError(t, wbMig.UpsertHashSlotMigrationState(state9))
	require.NoError(t, wbMig.Commit())
	gotMig9, err := db.LoadHashSlotMigrationState(ctx, 9)
	require.NoError(t, err)
	require.Equal(t, state9, gotMig9)

	wbDel := db.NewWriteBatch()
	require.NoError(t, wbDel.DeleteHashSlotMigrationState(9))
	require.NoError(t, wbDel.Commit())
	_, err = db.LoadHashSlotMigrationState(ctx, 9)
	require.ErrorIs(t, err, ErrNotFound)

	// 5. DeleteHashSlot resets witness cleanly.
	require.NoError(t, db.DeleteHashSlotData(ctx, 7))
	rows, _, done, err = store7.ListPendingMessageUpdates(ctx, MessageUpdatePendingCursor{}, 8)
	require.NoError(t, err)
	require.Empty(t, rows)
	require.True(t, done)

	// 6. Non-standard HashSlot >= 256, canceled context, and closed DB fail closed.
	_, err = db.LoadHashSlotMigrationState(ctx, 300)
	require.ErrorIs(t, err, ErrNotFound)
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	_, err = db.LoadHashSlotMigrationState(canceledCtx, 7)
	require.ErrorIs(t, err, context.Canceled)
	_, _, _, err = store7.ListPendingMessageUpdates(canceledCtx, MessageUpdatePendingCursor{}, 8)
	require.ErrorIs(t, err, context.Canceled)
	_, _, _, err = store7.ListMessageUpdateRetentionCandidates(canceledCtx, MessageUpdateRetentionCursor{}, 8)
	require.ErrorIs(t, err, context.Canceled)

	require.NoError(t, db.Close())
	_, err = db.LoadHashSlotMigrationState(ctx, 7)
	require.ErrorIs(t, err, dberrors.ErrClosed)
}
