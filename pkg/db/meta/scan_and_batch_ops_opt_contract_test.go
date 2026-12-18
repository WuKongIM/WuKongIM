package meta

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestScanPrimaryScratchAndValueBatchOpsOptContract defines all failure modes for:
//  1. Expanding scanPrimaryScratch key buffers so long person-channel primary keys
//     (> 64 B) never overflow afterKeyBuf / spanStartBuf during ListChannelRuntimeMetaPage
//     and ListChannelRuntimeMetaPageInto.
//  2. Value-typed metaBatchOp entries + inline Batch backing arrays for
//     SetSlotAppliedIndex, SetSlotRecoveryCheckpointAt, ClearSlotRecoveryCheckpoint,
//     EnsurePersonDirectoryTask, and EnsureUserChannelMembership.
func TestScanPrimaryScratchAndValueBatchOpsOptContract(t *testing.T) {
	ctx := context.Background()

	t.Run("long_person_key_scan_primary_buffer_and_into_parity", func(t *testing.T) {
		db, err := Open(t.TempDir())
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		const hs uint16 = 7
		wb := db.NewWriteBatch()
		// 72-byte person channel IDs that overflow [64]byte afterKeyBuf/spanStartBuf.
		ids := make([]string, 12)
		for i := range ids {
			ids[i] = fmt.Sprintf("cl-user-long-prefix-alpha-%08d@cl-user-long-prefix-beta-%08d", i, i+1000)
			require.NoError(t, wb.UpsertChannelRuntimeMeta(hs, ChannelRuntimeMeta{
				ChannelID:       ids[i],
				ChannelType:     1,
				ChannelEpoch:    1,
				LeaderEpoch:     1,
				RouteGeneration: 1,
				Replicas:        []uint64{1, 2, 3},
				ISR:             []uint64{1, 2, 3},
				Leader:          1,
				MinISR:          2,
				Status:          1,
			}))
		}
		require.NoError(t, wb.Commit())

		shard := db.meta.HashSlot(HashSlot(hs))
		// Page through all rows via ListChannelRuntimeMetaPage and verify exact order.
		var all []ChannelRuntimeMeta
		var cur ChannelRuntimeMetaCursor
		for {
			page, next, done, perr := shard.ListChannelRuntimeMetaPage(ctx, cur, 3)
			require.NoError(t, perr)
			all = append(all, page...)
			cur = next
			if done {
				break
			}
		}
		require.Len(t, all, len(ids))
		for i, row := range all {
			require.Equal(t, ids[i], row.ChannelID)
		}

		// Verify ListChannelRuntimeMetaPageInto matches and avoids scratch overflow allocs.
		afterCur := ChannelRuntimeMetaCursor{ChannelID: ids[2], ChannelType: 1}
		dst := make([]ChannelRuntimeMeta, 0, 8)
		pageInto, nextCur, done, err := shard.ListChannelRuntimeMetaPageInto(ctx, afterCur, 1, dst[:0])
		require.NoError(t, err)
		require.False(t, done)
		require.Len(t, pageInto, 1)
		require.Equal(t, ids[3], pageInto[0].ChannelID)
		require.Equal(t, ChannelRuntimeMetaCursor{ChannelID: ids[3], ChannelType: 1}, nextCur)

		// Empty-tail cursor after last key: with [192]byte scratch buffers + pooled iter,
		// scanning past the end of a long person key MUST incur <= 2 allocs/op
		// (0 buffer overflows in afterKeyBuf/spanStartBuf; before fix >= 4 allocs/op).
		if !raceEnabled {
			endCur := ChannelRuntimeMetaCursor{ChannelID: ids[len(ids)-1], ChannelType: 1}
			// Warm pool.
			_, _, _, err = shard.ListChannelRuntimeMetaPageInto(ctx, endCur, 4, dst[:0])
			require.NoError(t, err)
			allocs := testing.AllocsPerRun(100, func() {
				out, _, d, serr := shard.ListChannelRuntimeMetaPageInto(ctx, endCur, 4, dst[:0])
				if serr != nil || !d || len(out) != 0 {
					t.Fatalf("unexpected tail scan: len=%d done=%v err=%v", len(out), d, serr)
				}
			})
			if allocs > 1 {
				t.Fatalf("long-key tail ListChannelRuntimeMetaPageInto allocs = %.1f/op, want <= 1", allocs)
			}
		}
	})

	t.Run("value_typed_slot_applied_recovery_person_task_and_membership_ops", func(t *testing.T) {
		dir := t.TempDir()
		db, err := Open(dir)
		require.NoError(t, err)
		defer func() {
			if db != nil {
				_ = db.Close()
			}
		}()
		require.NoError(t, db.meta.EnableRecoveryCheckpoints())
		proof := []byte("proof-payload-32-bytes-012345678")

		// Seed runtime meta so EnsurePersonDirectoryTask succeeds.
		wbInit := db.NewWriteBatch()
		require.NoError(t, wbInit.UpsertChannelRuntimeMeta(3, ChannelRuntimeMeta{
			ChannelID:           "u1@u2",
			ChannelType:         1,
			ChannelEpoch:        1,
			LeaderEpoch:         1,
			RouteGeneration:     1,
			Replicas:            []uint64{1, 2, 3},
			ISR:                 []uint64{1, 2, 3},
			Leader:              1,
			MinISR:              2,
			Status:              1,
			DirectoryGeneration: 2,
		}))
		require.NoError(t, wbInit.Commit())
		epoch := db.meta.RecoveryEpoch()

		// 1. Mixed batch: EnsurePersonDirectoryTask + EnsureUserChannelMembership + SetSlotRecoveryCheckpointAt.
		wb := db.NewWriteBatch()
		require.NoError(t, wb.EnsurePersonDirectoryTask(3, PersonDirectoryTask{
			ChannelID:     "u1@u2",
			ChannelType:   1,
			CommittedTail: 5,
			CreatedAt:     1000,
			Generation:    2,
		}))
		require.NoError(t, wb.EnsureUserChannelMembership(3, UserChannelMembership{
			UID:           "u1",
			ChannelID:     "u1@u2",
			ChannelType:   1,
			JoinSeq:       1,
			SourceVersion: 1,
			UpdatedAt:     1000,
		}))
		require.NoError(t, wb.SetSlotRecoveryCheckpointAt(1, 42, proof, epoch))
		require.NoError(t, wb.Commit())

		// Reopen to verify full sealed recovery-checkpoint durability across restart.
		reopen := func() uint64 {
			require.NoError(t, db.Close())
			var oerr error
			db, oerr = Open(dir)
			require.NoError(t, oerr)
			require.NoError(t, db.meta.EnableRecoveryCheckpoints())
			return db.meta.RecoveryEpoch()
		}
		epoch = reopen()

		// Verify durability of all three mutations.
		applied, err := db.SlotAppliedIndex(ctx, 1)
		require.NoError(t, err)
		require.Equal(t, uint64(42), applied)
		gotIdx, gotProof, ok, err := db.meta.SlotRecoveryCheckpoint(ctx, 1)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, uint64(42), gotIdx)
		require.Equal(t, proof, gotProof)

		task, found, err := db.ForHashSlot(3).GetPersonDirectoryTask(ctx, "u1@u2", 1)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, uint64(2), task.Generation)
		require.Equal(t, uint64(5), task.CommittedTail)

		mem, found, err := db.meta.HashSlot(3).GetUserChannelMembership(ctx, "u1", "u1@u2", 1)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, uint64(1), mem.JoinSeq)

		// 2. Oversized proof (> 96 B) + ClearSlotRecoveryCheckpoint still work identically.
		longProof := make([]byte, 140)
		for i := range longProof {
			longProof[i] = byte(i + 1)
		}
		wbLong := db.NewWriteBatch()
		require.NoError(t, wbLong.SetSlotRecoveryCheckpointAt(1, 43, longProof, epoch))
		require.NoError(t, wbLong.Commit())
		epoch = reopen()
		gotIdx, gotProof, ok, err = db.meta.SlotRecoveryCheckpoint(ctx, 1)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, uint64(43), gotIdx)
		require.Equal(t, longProof, gotProof)

		wbClear := db.NewWriteBatch()
		require.NoError(t, wbClear.ClearSlotRecoveryCheckpoint(1, 44))
		require.NoError(t, wbClear.Commit())
		epoch = reopen()
		_, _, ok, err = db.meta.SlotRecoveryCheckpoint(ctx, 1)
		require.NoError(t, err)
		require.False(t, ok)
		applied, err = db.SlotAppliedIndex(ctx, 1)
		require.NoError(t, err)
		require.Equal(t, uint64(44), applied)

		// 3. Staging allocation contract (no closures, no key/value allocs on staging!).
		if !raceEnabled {
			stagingAllocs := testing.AllocsPerRun(50, func() {
				b := db.meta.NewBatch()
				if serr := b.EnsurePersonDirectoryTask(3, PersonDirectoryTask{
					ChannelID: "u1@u2", ChannelType: 1, CommittedTail: 5, CreatedAt: 1000, Generation: 2,
				}); serr != nil {
					t.Fatal(serr)
				}
				if serr := b.EnsureUserChannelMembership(3, UserChannelMembership{
					UID: "u1", ChannelID: "u1@u2", ChannelType: 1, JoinSeq: 1, SourceVersion: 1, UpdatedAt: 1000,
				}); serr != nil {
					t.Fatal(serr)
				}
				if serr := b.SetSlotRecoveryCheckpointAt(1, 50, proof, epoch); serr != nil {
					t.Fatal(serr)
				}
				_ = b.Close()
			})
			// Only 1 alloc for &Batch{} itself; 0 extra allocs for staging all 4 ops!
			if stagingAllocs > 1 {
				t.Fatalf("staging 4 value-typed meta Batch ops allocs = %.1f/op, want <= 1 (Batch struct only)", stagingAllocs)
			}
		}
	})
}
