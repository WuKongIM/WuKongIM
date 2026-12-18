package message

import (
	"context"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
	"github.com/stretchr/testify/require"
)

// TestCheckpointNoEscapeAndBatchByKeyOptContract defines all failure modes for:
//  1. Splitting loadCheckpointWithCache slow path + pooled scratch so warm
//     checkpointCache HITs allocate 0 objects (no hoisted keyBuf heap escape!),
//     and locked StoreCheckpointHWMonotonic / StoreCheckpointHWMonotonicBatch
//     actually hit checkpointCache.
//  2. Engine.PromiseAuthorityBatchByKey & Engine.StoreCheckpointHWMonotonicBatchByKey
//     reusing channelEntry via acquireEntry (without allocating *ChannelLog or
//     *ChannelStore per item), while preserving duplicate-channel ordering,
//     monotonicity, stale-authority rejection, cancellation, and closed-engine checks.
func TestCheckpointNoEscapeAndBatchByKeyOptContract(t *testing.T) {
	ctx := context.Background()

	t.Run("checkpoint_cache_hit_zero_alloc_and_locked_callers", func(t *testing.T) {
		eng, err := Open(t.TempDir())
		require.NoError(t, err)
		defer func() { _ = eng.Close() }()

		store, err := eng.ForChannel(channel.ChannelKey("2:g-cp-noescape"), channel.ChannelID{ID: "g-cp-noescape", Type: 2})
		require.NoError(t, err)
		defer func() { _ = store.Close() }()

		require.NoError(t, store.StoreCheckpoint(channel.Checkpoint{Epoch: 2, LogStartOffset: 1, HW: 10}))

		// Warm hit under checkpointMu MUST allocate 0 objects/op.
		if !raceEnabled {
			store.log.checkpointMu.Lock()
			cp, ok, lerr := store.log.loadCheckpointLocked(ctx)
			store.log.checkpointMu.Unlock()
			require.NoError(t, lerr)
			require.True(t, ok)
			require.Equal(t, uint64(10), cp.HW)

			allocs := testing.AllocsPerRun(100, func() {
				store.log.checkpointMu.Lock()
				got, present, err := store.log.loadCheckpointLocked(ctx)
				store.log.checkpointMu.Unlock()
				if err != nil || !present || got.HW != 10 {
					t.Fatalf("unexpected cached checkpoint: (%+v, %v, %v)", got, present, err)
				}
			})
			if allocs != 0 {
				t.Fatalf("warm loadCheckpointLocked allocs = %.1f/op, want 0", allocs)
			}

			// No-op monotonic HW check (hw <= current.HW) MUST hit checkpointCache with 0 allocs/op.
			noopAllocs := testing.AllocsPerRun(100, func() {
				if err := store.StoreCheckpointHWMonotonic(ctx, 10); err != nil {
					t.Fatalf("StoreCheckpointHWMonotonic noop: %v", err)
				}
			})
			if noopAllocs != 0 {
				t.Fatalf("warm StoreCheckpointHWMonotonic no-op allocs = %.1f/op, want 0", noopAllocs)
			}
		}

		// Raw untracked corruption MUST still fail closed via UntrackedWriteGen.
		rawBatch := eng.db.engine.NewBatch()
		require.NoError(t, rawBatch.Set(encodeCheckpointKey(ChannelKey("2:g-cp-noescape")), []byte("bad")))
		require.NoError(t, rawBatch.Commit(true))
		require.NoError(t, rawBatch.Close())
		store.log.checkpointMu.Lock()
		_, _, err = store.log.loadCheckpointLocked(ctx)
		store.log.checkpointMu.Unlock()
		require.ErrorIs(t, err, dberrors.ErrCorruptValue)
	})

	t.Run("promise_and_checkpoint_batch_by_key_semantics_and_allocs", func(t *testing.T) {
		eng, err := Open(t.TempDir())
		require.NoError(t, err)
		defer func() { _ = eng.Close() }()

		k1 := channel.ChannelKey("2:g-bykey-1")
		id1 := channel.ChannelID{ID: "g-bykey-1", Type: 2}
		k2 := channel.ChannelKey("2:g-bykey-2")
		id2 := channel.ChannelID{ID: "g-bykey-2", Type: 2}

		// 1. PromiseAuthorityBatchByKey: duplicate channel ordering + stale rejection + zero promise rejection.
		p1 := AuthorityPromise{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 1}
		p2 := AuthorityPromise{ChannelEpoch: 1, LeaderTerm: 3, FenceVersion: 1}
		pStale := AuthorityPromise{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1}
		errs := eng.PromiseAuthorityBatchByKey(ctx, []AuthorityPromiseByKeyItem{
			{Key: k1, ID: id1, Promise: p1},
			{Key: k1, ID: id1, Promise: p2},
			{Key: k1, ID: id1, Promise: pStale},
			{Key: k2, ID: id2, Promise: AuthorityPromise{}},
			{Key: k2, ID: id2, Promise: p1},
		})
		require.Len(t, errs, 5)
		require.NoError(t, errs[0])
		require.NoError(t, errs[1])
		require.ErrorIs(t, errs[2], channel.ErrStaleAuthority)
		require.ErrorIs(t, errs[3], channel.ErrInvalidArgument)
		require.NoError(t, errs[4])

		// 2. Equal idempotent promise repeats cleanly without allocating *ChannelLog/*ChannelStore.
		sameItems := []AuthorityPromiseByKeyItem{
			{Key: k1, ID: id1, Promise: p2},
			{Key: k2, ID: id2, Promise: p1},
		}
		if !raceEnabled {
			// Warm cache + entryFree.
			for i := 0; i < 3; i++ {
				res := eng.PromiseAuthorityBatchByKey(ctx, sameItems)
				require.NoError(t, res[0])
				require.NoError(t, res[1])
			}
			allocs := testing.AllocsPerRun(50, func() {
				res := eng.PromiseAuthorityBatchByKey(ctx, sameItems)
				if len(res) != 2 || res[0] != nil || res[1] != nil {
					t.Fatalf("unexpected PromiseAuthorityBatchByKey result: %v", res)
				}
			})
			// Only result slice + minimal batch metadata; zero *ChannelLog/*ChannelStore/entry allocs!
			if allocs > 3 {
				t.Fatalf("warm idempotent PromiseAuthorityBatchByKey(2 items) allocs = %.1f/op, want <= 3", allocs)
			}
		}

		// 3. StoreCheckpointHWMonotonicBatchByKey advances monotonically and rejects duplicates.
		dupRes := eng.StoreCheckpointHWMonotonicBatchByKey(ctx, []CheckpointHWByKeyItem{
			{Key: k1, ID: id1, HW: 15},
			{Key: k1, ID: id1, HW: 10},
		})
		require.Len(t, dupRes, 2)
		require.ErrorIs(t, dupRes[0].Err, channel.ErrInvalidArgument)
		require.ErrorIs(t, dupRes[1].Err, channel.ErrInvalidArgument)

		cpRes := eng.StoreCheckpointHWMonotonicBatchByKey(ctx, []CheckpointHWByKeyItem{
			{Key: k1, ID: id1, HW: 15},
			{Key: k2, ID: id2, HW: 20},
		})
		require.Len(t, cpRes, 2)
		for i := range cpRes {
			require.NoError(t, cpRes[i].Err)
		}
		// Lower HW on subsequent call is a monotonic no-op, retaining 15.
		cpLower := eng.StoreCheckpointHWMonotonicBatchByKey(ctx, []CheckpointHWByKeyItem{
			{Key: k1, ID: id1, HW: 10},
		})
		require.NoError(t, cpLower[0].Err)
		s1, err := eng.ForChannel(k1, id1)
		require.NoError(t, err)
		got1, err := s1.LoadCheckpoint()
		require.NoError(t, err)
		require.Equal(t, uint64(15), got1.HW)
		require.NoError(t, s1.Close())

		// Warm no-op StoreCheckpointHWMonotonicBatchByKey hits checkpointCache with minimal allocs.
		if !raceEnabled {
			noopBatch := []CheckpointHWByKeyItem{
				{Key: k1, ID: id1, HW: 15},
				{Key: k2, ID: id2, HW: 20},
			}
			for i := 0; i < 3; i++ {
				r := eng.StoreCheckpointHWMonotonicBatchByKey(ctx, noopBatch)
				require.NoError(t, r[0].Err)
				require.NoError(t, r[1].Err)
			}
			allocs := testing.AllocsPerRun(50, func() {
				r := eng.StoreCheckpointHWMonotonicBatchByKey(ctx, noopBatch)
				if len(r) != 2 || r[0].Err != nil || r[1].Err != nil {
					t.Fatalf("unexpected StoreCheckpointHWMonotonicBatchByKey result: %+v", r)
				}
			})
			if allocs > 3 {
				t.Fatalf("warm no-op StoreCheckpointHWMonotonicBatchByKey(2 items) allocs = %.1f/op, want <= 3", allocs)
			}
		}
	})
}
