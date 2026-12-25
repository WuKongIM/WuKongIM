package meta

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/stretchr/testify/require"
)

// TestMetaBatchScratchAndIndexAllocOptContract defines all failure modes for
// pooled MetaDB batch buffers, batchCommitState scratch buffers, and zero-clone
// index staging before implementation:
//  1. Closed Batches remain unusable (return ErrClosed on Commit/mutations) and
//     double-Close is idempotent without double-returning buffers to MetaDB.
//  2. Oversized batch buffers (> maxPooledMetaBatchOps) are dropped on Close,
//     and MetaDB.Close drains the freelist cleanly.
//  3. EnsurePersonDirectoryTask and EnsureUserChannelMembership batches preserve
//     exact channel, task, membership, and activation-index rows across create,
//     idempotent re-apply, and ActivatedAt update paths.
//  4. Warm multi-item batches drastically reduce heap allocations compared to
//     unpooled growth + escaping stack key/pk buffers + redundant index clones.
//  5. Concurrent multi-batch commits stay race-free under -race with zero aliasing.
func TestMetaBatchScratchAndIndexAllocOptContract(t *testing.T) {
	ctx := context.Background()
	db, err := Open(t.TempDir())
	require.NoError(t, err)
	defer db.Close()

	t.Run("close_safety_double_close_and_oversized_drop", func(t *testing.T) {
		mdb := db.meta
		b := mdb.NewBatch()
		require.NoError(t, b.EnsureUserChannelMembership(1, UserChannelMembership{
			UID: "u1", ChannelID: "u1@u2", ChannelType: 1, ActivatedAt: 100,
		}))
		require.NoError(t, b.Close())
		require.NoError(t, b.Close()) // idempotent double close
		require.ErrorIs(t, b.Commit(ctx), dberrors.ErrClosed)
		require.ErrorIs(t, b.EnsureUserChannelMembership(1, UserChannelMembership{
			UID: "u2", ChannelID: "u2@u3", ChannelType: 1, ActivatedAt: 100,
		}), dberrors.ErrClosed)

		// Oversized batch (> maxPooledMetaBatchOps) must not stay pinned in freelist.
		big := mdb.NewBatch()
		for i := 0; i < 300; i++ {
			require.NoError(t, big.EnsureUserChannelMembership(2, UserChannelMembership{
				UID: fmt.Sprintf("big-u-%d", i), ChannelID: fmt.Sprintf("big-u-%d@x", i), ChannelType: 1, ActivatedAt: int64(i + 1),
			}))
		}
		require.NoError(t, big.Close())

		next := mdb.NewBatch()
		require.LessOrEqual(t, cap(next.ops), maxPooledMetaBatchOps)
		require.LessOrEqual(t, cap(next.staging.ensureMembershipOps), maxPooledMetaBatchOps)
		require.NoError(t, next.Close())
	})

	t.Run("person_directory_and_membership_data_index_parity", func(t *testing.T) {
		mdb := db.meta
		const hs HashSlot = 5
		b1 := mdb.NewBatch()
		for i := 0; i < 32; i++ {
			chID := fmt.Sprintf("p%02d@q%02d", i, i+50)
			require.NoError(t, b1.EnsurePersonDirectoryTask(hs, PersonDirectoryTask{
				ChannelID:     chID,
				ChannelType:   1,
				CommittedTail: uint64(i + 1),
				CreatedAt:     int64(1000 + i),
				Generation:    uint64(i + 1),
			}))
		}
		require.NoError(t, b1.Commit(ctx))
		require.NoError(t, b1.Close())

		shard := mdb.HashSlot(hs)
		tasks, _, done, err := shard.ListPersonDirectoryTaskPage(ctx, PersonDirectoryTaskCursor{}, 64)
		require.NoError(t, err)
		require.True(t, done)
		require.Len(t, tasks, 32)
		for i := 0; i < 32; i++ {
			chID := fmt.Sprintf("p%02d@q%02d", i, i+50)
			ch, ok, err := shard.GetChannel(ctx, chID, 1)
			require.NoError(t, err)
			require.True(t, ok)
			require.Equal(t, DirectoryProjectionPending, ch.DirectoryProjectionState)
			require.Equal(t, uint64(i+1), ch.DirectoryProjectionGeneration)
		}

		// Membership create + activation update parity.
		b2 := mdb.NewBatch()
		for i := 0; i < 32; i++ {
			require.NoError(t, b2.EnsureUserChannelMembership(hs, UserChannelMembership{
				UID:         "alice",
				ChannelID:   fmt.Sprintf("alice@bob%02d", i),
				ChannelType: 1,
				ActivatedAt: int64(500 + i),
			}))
		}
		require.NoError(t, b2.Commit(ctx))
		require.NoError(t, b2.Close())

		rows, _, done, err := shard.ListUserChannelMembershipPage(ctx, "alice", UserChannelMembershipCursor{}, 64)
		require.NoError(t, err)
		require.True(t, done)
		require.Len(t, rows, 32)
		require.Equal(t, int64(531), rows[0].ActivatedAt)
		require.Equal(t, int64(500), rows[31].ActivatedAt)

		// EnsureUserChannelMembership is create-if-absent for same SourceVersion (preserves ActivatedAt),
		// while UpsertUserChannelMembership updates ActivatedAt (and deletes old / inserts new activation index).
		b3 := mdb.NewBatch()
		require.NoError(t, b3.EnsureUserChannelMembership(hs, UserChannelMembership{
			UID:         "alice",
			ChannelID:   "alice@bob00",
			ChannelType: 1,
			ActivatedAt: 9999,
		}))
		require.NoError(t, b3.Commit(ctx))
		require.NoError(t, b3.Close())

		rows2, _, done, err := shard.ListUserChannelMembershipPage(ctx, "alice", UserChannelMembershipCursor{}, 64)
		require.NoError(t, err)
		require.True(t, done)
		require.Len(t, rows2, 32)
		require.Equal(t, "alice@bob31", rows2[0].ChannelID, "same-SourceVersion Ensure must preserve existing ActivatedAt")

		// Higher SourceVersion updates the existing membership row via EnsureUserChannelMembership.
		b4 := mdb.NewBatch()
		require.NoError(t, b4.EnsureUserChannelMembership(hs, UserChannelMembership{
			UID:           "alice",
			ChannelID:     "alice@bob00",
			ChannelType:   1,
			JoinSeq:       77,
			SourceVersion: 2,
			ActivatedAt:   500,
		}))
		require.NoError(t, b4.Commit(ctx))
		require.NoError(t, b4.Close())

		got0, ok, err := shard.GetUserChannelMembership(ctx, "alice", "alice@bob00", 1)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, uint64(77), got0.JoinSeq)
		require.Equal(t, uint64(2), got0.SourceVersion)
	})

	t.Run("warm_batch_allocation_budget", func(t *testing.T) {
		if raceEnabled {
			t.Skip("allocation assertions disabled under -race")
		}
		mdb := db.meta
		const hs HashSlot = 9
		members := make([]UserChannelMembership, 32)
		for i := range members {
			members[i] = UserChannelMembership{
				UID:         fmt.Sprintf("bench-u-%02d", i),
				ChannelID:   fmt.Sprintf("bench-u-%02d@peer", i),
				ChannelType: 1,
				ActivatedAt: int64(2000 + i),
			}
		}
		// Warm once so freelist holds pre-sized batch buffers and rows exist.
		warm := mdb.NewBatch()
		for _, m := range members {
			require.NoError(t, warm.EnsureUserChannelMembership(hs, m))
		}
		require.NoError(t, warm.Commit(ctx))
		require.NoError(t, warm.Close())

		// Measure staging 32 ops + Close (isolates Batch op slice growth from Pebble Commit).
		// Before optimization: ops grows 4->8->16->32 (3 allocs) + ensureMembershipOps
		// grows 2->4->8->16->32 (4 allocs) + Batch struct = 8+ allocs/op.
		// After optimization: pooled metaBatchBufs reuses ops + ensureMembershipOps -> <= 1 alloc/op!
		stageAllocs := testing.AllocsPerRun(100, func() {
			b := mdb.NewBatch()
			for _, m := range members {
				if err := b.EnsureUserChannelMembership(hs, m); err != nil {
					t.Fatal(err)
				}
			}
			if err := b.Close(); err != nil {
				t.Fatal(err)
			}
		})
		require.LessOrEqual(t, stageAllocs, 1.0, "warm 32-item Batch stage+Close allocs=%.1f, want <= 1", stageAllocs)

		// Measure applying 32 new EnsurePersonDirectoryTask ops with pre-built keys (isolating MetaDB from fmt.Sprintf).
		const runs = 5
		preTasks := make([][]PersonDirectoryTask, runs+1)
		for r := range preTasks {
			preTasks[r] = make([]PersonDirectoryTask, 32)
			for i := 0; i < 32; i++ {
				preTasks[r][i] = PersonDirectoryTask{
					ChannelID:     fmt.Sprintf("alloc-p-%d-%02d@q", r, i),
					ChannelType:   1,
					CommittedTail: 1,
					CreatedAt:     100,
					Generation:    1,
				}
			}
		}
		runIdx := 0
		taskAllocs := testing.AllocsPerRun(runs, func() {
			batchTasks := preTasks[runIdx]
			runIdx++
			b := mdb.NewBatch()
			for _, task := range batchTasks {
				if err := b.EnsurePersonDirectoryTask(hs, task); err != nil {
					t.Fatal(err)
				}
			}
			if err := b.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err := b.Close(); err != nil {
				t.Fatal(err)
			}
		})
		// Eliminating 5 escaping stack buffers + value alloc + stageChannel pk/idx/valueClone
		// saves ~280+ allocs per 32-task batch (down from ~650+ to <= 430 including Pebble Commit).
		require.LessOrEqual(t, taskAllocs, 430.0, "warm 32-task EnsurePersonDirectoryTask Commit allocs=%.1f, want <= 430", taskAllocs)
	})

	t.Run("concurrent_batch_commits_race_free", func(t *testing.T) {
		mdb := db.meta
		var wg sync.WaitGroup
		for g := 0; g < 6; g++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				hs := HashSlot(20 + id)
				for round := 0; round < 10; round++ {
					b := mdb.NewBatch()
					for i := 0; i < 16; i++ {
						uid := fmt.Sprintf("race-u-%d-%d", id, i)
						if err := b.EnsureUserChannelMembership(hs, UserChannelMembership{
							UID: uid, ChannelID: uid + "@p", ChannelType: 1, ActivatedAt: int64(round*100 + i + 1),
						}); err != nil {
							t.Errorf("EnsureUserChannelMembership: %v", err)
							return
						}
					}
					if err := b.Commit(ctx); err != nil {
						t.Errorf("Commit: %v", err)
						return
					}
					_ = b.Close()
				}
			}(g)
		}
		wg.Wait()
	})
}
