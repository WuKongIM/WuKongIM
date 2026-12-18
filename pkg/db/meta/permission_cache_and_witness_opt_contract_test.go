package meta

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/stretchr/testify/require"
)

// TestPermissionCacheAndSelfHealingWitnessOptContract defines all failure modes
// for generation-fenced permission-fact read caching and self-healing per-slot
// emptiness witnesses on ListActiveChannelMigrationTaskPage and
// ListPersonDirectoryTaskPage before implementation:
//  1. Warm quiescent ReadPermissionSnapshotInto covering PermissionFactChannel,
//     PermissionFactSubscriber (hit/miss), PermissionFactHasSubscribers
//     (true/false), and ready Person Channel fence avoids Pebble point reads /
//     iterators (0 allocs/op with reused dst).
//  2. Every MetaDB mutation path (WriteBatch/Shard Add/Remove/ImportSubscribers,
//     UpsertChannel, DeleteChannel, ApplySendBan, CompletePersonDirectoryTask,
//     RetireChannelRuntimeMeta, AgentGroup member mutations, DeleteHashSlot,
//     ImportHashSlotSnapshot) AND raw engine.Batch writes (e.g. corrupt value
//     injection) immediately invalidate cached permission facts and fail closed.
//  3. Concurrent permission reads and subscriber/channel writes never observe
//     stale data after a committed write or torn multi-fact snapshots.
//  4. Cold empty standard HashSlots (0..255) probe once and short-circuit
//     ListActiveChannelMigrationTaskPage and ListPersonDirectoryTaskPage at
//     0 allocs/op.
//  5. Creating active channel migration tasks or person-directory tasks
//     immediately invalidates witnesses; completing/deleting all tasks allows
//     the next empty scan to self-heal back to 0 allocs/op.
//  6. Non-standard HashSlots (>=256), canceled contexts, and closed DBs fail
//     closed.
func TestPermissionCacheAndSelfHealingWitnessOptContract(t *testing.T) {
	t.Run("permission_fact_cache_zero_alloc_and_invalidation", func(t *testing.T) {
		dir := t.TempDir()
		db, err := Open(dir)
		require.NoError(t, err)
		ctx := context.Background()

		wb := db.NewWriteBatch()
		require.NoError(t, wb.UpsertChannel(4, Channel{ChannelID: "g-hot", ChannelType: 2}))
		require.NoError(t, wb.AddSubscribers(4, "g-hot", 2, []string{"u-1", "u-2"}))
		require.NoError(t, wb.UpsertChannel(5, Channel{ChannelID: "g-empty", ChannelType: 2}))
		require.NoError(t, wb.UpsertChannel(6, Channel{
			ChannelID:                     "u-1@u-2",
			ChannelType:                   1,
			DirectoryProjectionState:      DirectoryProjectionReady,
			DirectoryProjectionGeneration: 3,
		}))
		_, err = wb.batch.CreateChannelRuntimeMeta(HashSlot(6), ChannelRuntimeMeta{
			ChannelID:           "u-1@u-2",
			ChannelType:         1,
			ChannelEpoch:        1,
			LeaderEpoch:         1,
			RouteGeneration:     1,
			Replicas:            []uint64{1, 2, 3},
			ISR:                 []uint64{1, 2, 3},
			Leader:              1,
			MinISR:              2,
			Status:              1,
			DirectoryGeneration: 3,
		})
		require.NoError(t, err)
		require.NoError(t, wb.Commit())
		// Close and reopen so rows sit in flushed SSTables (matching production steady state).
		require.NoError(t, db.Close())
		db, err = Open(dir)
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		reads := []PermissionFactRead{
			{Kind: PermissionFactChannel, HashSlot: 4, ChannelID: "g-hot", ChannelType: 2},
			{Kind: PermissionFactSubscriber, HashSlot: 4, ChannelID: "g-hot", ChannelType: 2, UID: "u-1"},
			{Kind: PermissionFactSubscriber, HashSlot: 4, ChannelID: "g-hot", ChannelType: 2, UID: "u-missing"},
			{Kind: PermissionFactHasSubscribers, HashSlot: 4, ChannelID: "g-hot", ChannelType: 2},
			{Kind: PermissionFactHasSubscribers, HashSlot: 5, ChannelID: "g-empty", ChannelType: 2},
			{Kind: PermissionFactChannel, HashSlot: 6, ChannelID: "u-1@u-2", ChannelType: 1},
			{Kind: PermissionFactChannel, HashSlot: 5, ChannelID: "g-missing", ChannelType: 2},
			{Kind: PermissionFactChannel, HashSlot: 7, ChannelID: "u-a@u-b", ChannelType: 1},
		}
		dst := make([]PermissionFact, len(reads))
		// Warm cache.
		got, err := db.ReadPermissionSnapshotInto(ctx, reads, dst[:0])
		require.NoError(t, err)
		require.True(t, got[0].Found)
		require.True(t, got[1].Value)
		require.False(t, got[2].Value)
		require.True(t, got[3].Value)
		require.False(t, got[4].Value)
		require.True(t, got[5].Found)
		require.True(t, got[5].PersonDirectoryFence.Valid())
		require.Equal(t, uint64(3), got[5].PersonDirectoryFence.DirectoryGeneration)
		require.False(t, got[6].Found)
		require.Equal(t, Channel{}, got[6].Channel)
		require.False(t, got[7].Found)
		require.Equal(t, Channel{}, got[7].Channel)
		require.Equal(t, PersonDirectoryAppendFence{}, got[7].PersonDirectoryFence)

		// Second read hits cache; negative channel hits MUST return zero Channel{}.
		got2, err := db.ReadPermissionSnapshotInto(ctx, reads, dst[:0])
		require.NoError(t, err)
		require.False(t, got2[6].Found)
		require.Equal(t, Channel{}, got2[6].Channel, "negative cached group channel must keep zero Channel{}")
		require.False(t, got2[7].Found)
		require.Equal(t, Channel{}, got2[7].Channel, "negative cached person channel must keep zero Channel{}")
		require.Equal(t, PersonDirectoryAppendFence{}, got2[7].PersonDirectoryFence)

		// Single-fact negative channel read (cold + warm hit) MUST also keep zero Channel{}.
		singleMissing := []PermissionFactRead{{Kind: PermissionFactChannel, HashSlot: 9, ChannelID: "g-single-missing", ChannelType: 2}}
		for range 2 {
			sg, serr := db.ReadPermissionSnapshotInto(ctx, singleMissing, dst[:0])
			require.NoError(t, serr)
			require.False(t, sg[0].Found)
			require.Equal(t, Channel{}, sg[0].Channel, "single-fact negative cached channel must keep zero Channel{}")
		}

		// Warm quiescent read must hit cache with 0 allocs/op.
		if !raceEnabled {
			allocs := testing.AllocsPerRun(100, func() {
				out, rerr := db.ReadPermissionSnapshotInto(ctx, reads, dst[:0])
				if rerr != nil || len(out) != len(reads) || !out[1].Value || out[2].Value || !out[3].Value || out[4].Value || !out[5].PersonDirectoryFence.Valid() || out[6].Found || out[6].Channel != (Channel{}) || out[7].Found || out[7].Channel != (Channel{}) {
					t.Fatalf("unexpected cached permission result: out=%+v err=%v", out, rerr)
				}
			})
			if allocs != 0 {
				t.Fatalf("warm cached ReadPermissionSnapshotInto allocs = %.1f/op, want 0", allocs)
			}
		}

		// Mutation 1: RemoveSubscribers via WriteBatch invalidates Subscriber + HasSubscribers.
		wb2 := db.NewWriteBatch()
		require.NoError(t, wb2.RemoveSubscribers(4, "g-hot", 2, []string{"u-1", "u-2"}))
		require.NoError(t, wb2.Commit())
		got, err = db.ReadPermissionSnapshotInto(ctx, reads[:4], dst[:0])
		require.NoError(t, err)
		require.False(t, got[1].Value, "removed subscriber must not stay cached")
		require.False(t, got[3].Value, "empty channel HasSubscribers must flip to false")

		// Mutation 2: AddSubscribers via Shard direct API invalidates cache.
		require.NoError(t, db.meta.HashSlot(4).AddSubscribers(ctx, "g-hot", 2, []string{"u-1"}, 99))
		got, err = db.ReadPermissionSnapshotInto(ctx, reads[:4], dst[:0])
		require.NoError(t, err)
		require.True(t, got[1].Value, "Shard.AddSubscribers must invalidate cached miss")
		require.True(t, got[3].Value, "Shard.AddSubscribers must invalidate HasSubscribers")

		// Mutation 3: SendBan on channel invalidates PermissionFactChannel.
		wb3 := db.NewWriteBatch()
		_, err = wb3.ApplySendBan(4, SendBanMutation{ChannelID: "g-hot", ChannelType: 2, SendBan: 1})
		require.NoError(t, err)
		require.NoError(t, wb3.Commit())
		got, err = db.ReadPermissionSnapshotInto(ctx, reads[:1], dst[:0])
		require.NoError(t, err)
		require.Equal(t, int64(1), got[0].Channel.SendBan)

		// Mutation 4: AgentGroup member removal invalidates Subscriber cache.
		wbAG := db.NewWriteBatch()
		require.NoError(t, wbAG.UpsertChannel(8, Channel{ChannelID: "ag-1", ChannelType: 12}))
		require.NoError(t, wbAG.AddSubscribers(8, "ag-1", 12, []string{"u-human"}))
		require.NoError(t, wbAG.UpsertAgentGroupMember(8, AgentGroupMember{
			ChannelID: "ag-1", ChannelType: 12, UID: "u-human",
			ActorKind: AgentActorKindHuman, WakeMode: AgentWakeModeAlways,
		}))
		require.NoError(t, wbAG.Commit())
		agReads := []PermissionFactRead{
			{Kind: PermissionFactSubscriber, HashSlot: 8, ChannelID: "ag-1", ChannelType: 12, UID: "u-human"},
			{Kind: PermissionFactHasSubscribers, HashSlot: 8, ChannelID: "ag-1", ChannelType: 12},
		}
		got, err = db.ReadPermissionSnapshotInto(ctx, agReads, dst[:0])
		require.NoError(t, err)
		require.True(t, got[0].Value)
		require.True(t, got[1].Value)
		wbAGDel := db.NewWriteBatch()
		_, err = wbAGDel.RemoveAgentGroupMembers(8, AgentGroupRemoveMembersMutation{
			ChannelID:   "ag-1",
			ChannelType: 12,
			UIDs:        []string{"u-human"},
		})
		require.NoError(t, err)
		require.NoError(t, wbAGDel.Commit())
		got, err = db.ReadPermissionSnapshotInto(ctx, agReads, dst[:0])
		require.NoError(t, err)
		require.False(t, got[0].Value, "RemoveAgentGroupMembers must invalidate subscriber cache")
		require.False(t, got[1].Value, "RemoveAgentGroupMembers must invalidate HasSubscribers cache")

		// Mutation 5: DeleteHashSlotData invalidates cached facts.
		require.NoError(t, db.DeleteHashSlotData(ctx, 4))
		got, err = db.ReadPermissionSnapshotInto(ctx, reads[:4], dst[:0])
		require.NoError(t, err)
		require.False(t, got[0].Found)
		require.False(t, got[1].Value)
		require.False(t, got[3].Value)

		// Mutation 6: Raw engine.Batch corruption injection bypasses MetaDB APIs
		// and MUST invalidate the cache so ReadPermissionSnapshot fails closed.
		wbCorruptSeed := db.NewWriteBatch()
		require.NoError(t, wbCorruptSeed.UpsertChannel(9, Channel{ChannelID: "g-corrupt", ChannelType: 2}))
		require.NoError(t, wbCorruptSeed.AddSubscribers(9, "g-corrupt", 2, []string{"u-bad"}))
		require.NoError(t, wbCorruptSeed.Commit())
		corruptRead := []PermissionFactRead{
			{Kind: PermissionFactSubscriber, HashSlot: 9, ChannelID: "g-corrupt", ChannelType: 2, UID: "u-bad"},
		}
		got, err = db.ReadPermissionSnapshotInto(ctx, corruptRead, dst[:0])
		require.NoError(t, err)
		require.True(t, got[0].Value)

		badKey, err := subscriberRowKey(9, "g-corrupt", 2, "u-bad")
		require.NoError(t, err)
		rawBatch := db.engine.NewBatch()
		require.NoError(t, rawBatch.Set(badKey, []byte{0x01}))
		require.NoError(t, rawBatch.Commit(true))
		require.NoError(t, rawBatch.Close())

		_, err = db.ReadPermissionSnapshotInto(ctx, corruptRead, dst[:0])
		require.Error(t, err, "raw corrupt subscriber write must invalidate cache and fail closed")

		// Concurrency check: reader & writer race cleanly with no torn/stale reads.
		wbConc := db.NewWriteBatch()
		require.NoError(t, wbConc.UpsertChannel(10, Channel{ChannelID: "g-conc", ChannelType: 2}))
		require.NoError(t, wbConc.Commit())
		var stop atomic.Bool
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 60; i++ {
				b := db.NewWriteBatch()
				if i%2 == 0 {
					_ = b.AddSubscribers(10, "g-conc", 2, []string{"u-c"})
				} else {
					_ = b.RemoveSubscribers(10, "g-conc", 2, []string{"u-c"})
				}
				_ = b.Commit()
			}
			stop.Store(true)
		}()
		concReads := []PermissionFactRead{
			{Kind: PermissionFactSubscriber, HashSlot: 10, ChannelID: "g-conc", ChannelType: 2, UID: "u-c"},
			{Kind: PermissionFactHasSubscribers, HashSlot: 10, ChannelID: "g-conc", ChannelType: 2},
		}
		localDst := make([]PermissionFact, 2)
		for !stop.Load() {
			out, rerr := db.ReadPermissionSnapshotInto(ctx, concReads, localDst[:0])
			require.NoError(t, rerr)
			// In one atomic snapshot, Subscriber("u-c") == HasSubscribers because u-c is the sole member.
			require.Equal(t, out[0].Value, out[1].Value, "torn snapshot between Subscriber and HasSubscribers")
		}
		wg.Wait()
	})

	t.Run("self_healing_witnesses_migration_and_person_directory", func(t *testing.T) {
		db, err := Open(t.TempDir())
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		ctx := context.Background()

		shard7 := db.meta.HashSlot(7)

		// Cold probe of empty slot 7.
		mTasks, _, mDone, err := shard7.ListActiveChannelMigrationTaskPage(ctx, ChannelMigrationTaskCursor{}, 16)
		require.NoError(t, err)
		require.Empty(t, mTasks)
		require.True(t, mDone)

		pTasks, _, pDone, err := shard7.ListPersonDirectoryTaskPage(ctx, PersonDirectoryTaskCursor{}, 16)
		require.NoError(t, err)
		require.Empty(t, pTasks)
		require.True(t, pDone)

		assertZeroAllocEmpty := func(label string) {
			t.Helper()
			if raceEnabled {
				return
			}
			migAllocs := testing.AllocsPerRun(50, func() {
				rows, _, done, e := shard7.ListActiveChannelMigrationTaskPage(ctx, ChannelMigrationTaskCursor{}, 16)
				if e != nil || len(rows) != 0 || !done {
					t.Fatalf("%s ListActiveChannelMigrationTaskPage = (%d, %v, %v)", label, len(rows), done, e)
				}
			})
			if migAllocs != 0 {
				t.Fatalf("%s clean ListActiveChannelMigrationTaskPage allocs = %.1f/op, want 0", label, migAllocs)
			}
			pdAllocs := testing.AllocsPerRun(50, func() {
				rows, _, done, e := shard7.ListPersonDirectoryTaskPage(ctx, PersonDirectoryTaskCursor{}, 16)
				if e != nil || len(rows) != 0 || !done {
					t.Fatalf("%s ListPersonDirectoryTaskPage = (%d, %v, %v)", label, len(rows), done, e)
				}
			})
			if pdAllocs != 0 {
				t.Fatalf("%s clean ListPersonDirectoryTaskPage allocs = %.1f/op, want 0", label, pdAllocs)
			}
		}

		assertZeroAllocEmpty("initial_empty")

		// Create active migration task -> must immediately invalidate witness.
		task := ChannelMigrationTask{
			ChannelID:        "g-mig",
			ChannelType:      2,
			TaskID:           "mig-1",
			Kind:             ChannelMigrationKindReplicaReplace,
			Status:           ChannelMigrationStatusPending,
			Phase:            ChannelMigrationPhaseValidate,
			SourceNode:       1,
			TargetNode:       2,
			BaseChannelEpoch: 1,
			BaseLeaderEpoch:  1,
			CreatedAtMS:      1000,
			UpdatedAtMS:      1000,
		}
		require.NoError(t, shard7.CreateChannelMigrationTask(ctx, task))
		mTasks, _, mDone, err = shard7.ListActiveChannelMigrationTaskPage(ctx, ChannelMigrationTaskCursor{}, 16)
		require.NoError(t, err)
		require.Len(t, mTasks, 1)
		require.Equal(t, "mig-1", mTasks[0].TaskID)
		require.True(t, mDone)

		// Advance migration task to terminal state -> active index becomes empty.
		require.NoError(t, shard7.AdvanceChannelMigrationTask(ctx, ChannelMigrationTaskAdvance{
			Guard: ChannelMigrationTaskGuard{
				ChannelID:           "g-mig",
				ChannelType:         2,
				TaskID:              "mig-1",
				ExpectedStatus:      ChannelMigrationStatusPending,
				ExpectedPhase:       ChannelMigrationPhaseValidate,
				ExpectedUpdatedAtMS: 1000,
			},
			Status:        ChannelMigrationStatusCompleted,
			Phase:         ChannelMigrationPhaseClearFence,
			UpdatedAtMS:   2000,
			CompletedAtMS: 2000,
		}))
		// First scan after completion observes empty and self-heals witness back to clean.
		mTasks, _, mDone, err = shard7.ListActiveChannelMigrationTaskPage(ctx, ChannelMigrationTaskCursor{}, 16)
		require.NoError(t, err)
		require.Empty(t, mTasks)
		require.True(t, mDone)

		// Create person-directory task -> must immediately invalidate witness.
		wbPD := db.NewWriteBatch()
		_, err = wbPD.batch.CreateChannelRuntimeMeta(HashSlot(7), ChannelRuntimeMeta{
			ChannelID:           "u-a@u-b",
			ChannelType:         1,
			ChannelEpoch:        1,
			LeaderEpoch:         1,
			RouteGeneration:     1,
			Replicas:            []uint64{1},
			ISR:                 []uint64{1},
			Leader:              1,
			MinISR:              1,
			Status:              1,
			DirectoryGeneration: 1,
		})
		require.NoError(t, err)
		require.NoError(t, wbPD.EnsurePersonDirectoryTask(7, PersonDirectoryTask{
			ChannelID:     "u-a@u-b",
			ChannelType:   1,
			CommittedTail: 1,
			CreatedAt:     100,
			Generation:    1,
		}))
		require.NoError(t, wbPD.Commit())

		pTasks, _, pDone, err = shard7.ListPersonDirectoryTaskPage(ctx, PersonDirectoryTaskCursor{}, 16)
		require.NoError(t, err)
		require.Len(t, pTasks, 1)
		require.Equal(t, "u-a@u-b", pTasks[0].ChannelID)
		require.True(t, pDone)

		// Complete person-directory task -> table becomes empty again.
		wbDone := db.NewWriteBatch()
		require.NoError(t, wbDone.CompletePersonDirectoryTask(7, PersonDirectoryTaskLocation{
			HashSlot:    HashSlot(7),
			ChannelID:   "u-a@u-b",
			ChannelType: 1,
			Generation:  1,
		}))
		require.NoError(t, wbDone.Commit())

		// First scan observes empty and self-heals witness back to clean.
		pTasks, _, pDone, err = shard7.ListPersonDirectoryTaskPage(ctx, PersonDirectoryTaskCursor{}, 16)
		require.NoError(t, err)
		require.Empty(t, pTasks)
		require.True(t, pDone)

		// Both witnesses MUST have self-healed back to 0 allocs/op!
		assertZeroAllocEmpty("after_self_heal")

		// Non-standard HashSlot (>=256), canceled ctx, and closed DB fail closed.
		shardHi := db.meta.HashSlot(HashSlot(300))
		rowsHi, _, doneHi, err := shardHi.ListActiveChannelMigrationTaskPage(ctx, ChannelMigrationTaskCursor{}, 8)
		require.NoError(t, err)
		require.Empty(t, rowsHi)
		require.True(t, doneHi)

		canceled, cancel := context.WithCancel(ctx)
		cancel()
		_, _, _, err = shard7.ListActiveChannelMigrationTaskPage(canceled, ChannelMigrationTaskCursor{}, 8)
		require.ErrorIs(t, err, context.Canceled)
		_, _, _, err = shard7.ListPersonDirectoryTaskPage(canceled, PersonDirectoryTaskCursor{}, 8)
		require.ErrorIs(t, err, context.Canceled)

		// Raw engine write to active migration index invalidates witness.
		rawKey := encodeChannelMigrationActiveIndexKey(HashSlot(7), "raw-ch", 2)
		rb := db.engine.NewBatch()
		require.NoError(t, rb.Set(rawKey, []byte("raw-task")))
		require.NoError(t, rb.Commit(true))
		require.NoError(t, rb.Close())
		// Reading must scan and NOT skip via stale clean witness (even though task row is absent, cursor advances).
		_, curAfterRaw, _, err := shard7.ListActiveChannelMigrationTaskPage(ctx, ChannelMigrationTaskCursor{}, 8)
		require.NoError(t, err)
		require.Equal(t, "raw-ch", curAfterRaw.ChannelID, fmt.Sprintf("raw write must invalidate witness; got cursor=%+v", curAfterRaw))

		require.NoError(t, db.Close())
		_, _, _, err = shard7.ListActiveChannelMigrationTaskPage(ctx, ChannelMigrationTaskCursor{}, 8)
		require.ErrorIs(t, err, dberrors.ErrClosed)
		_, _, _, err = shard7.ListPersonDirectoryTaskPage(ctx, PersonDirectoryTaskCursor{}, 8)
		require.ErrorIs(t, err, dberrors.ErrClosed)
	})
}
