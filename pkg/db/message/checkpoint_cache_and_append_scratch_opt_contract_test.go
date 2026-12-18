package message

import (
	"context"
	"fmt"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
	"github.com/WuKongIM/WuKongIM/pkg/quorumlog"
	"github.com/stretchr/testify/require"
)

// TestCheckpointCacheAndAppendScratchOptContract defines all failure modes for
// generation-fenced channelEntry checkpoint caching and pooled/slab-backed
// StoreAppendBatchInto preparation before implementation:
//  1. Warm prepareExactCheckpointLocked / loadCheckpointLocked reads cached
//     checkpoint with 0 allocs/op after commit without hitting Pebble DB.View.
//  2. StoreCheckpoint, StoreCheckpointMonotonic, ApplyFetch, Truncate, and
//     direct raw engine.Batch writes/deletes of encodeCheckpointKey immediately
//     update or invalidate the checkpoint cache so stale HW is never returned
//     and corrupt checkpoints fail closed.
//  3. Multi-channel and same-channel adjacent-chain StoreAppendBatchInto calls
//     preserve exact durability, idempotent replay, conflict/gap errors, and
//     checkpoint monotonicity while eliminating per-batch scratch/map/slice
//     allocations.
func TestCheckpointCacheAndAppendScratchOptContract(t *testing.T) {
	t.Run("checkpoint_cache_zero_alloc_and_invalidation", func(t *testing.T) {
		dir := t.TempDir()
		eng, err := Open(dir)
		require.NoError(t, err)
		ctx := context.Background()

		store := mustForChannel(t, eng, "2:g-cp-cache", channel.ChannelID{ID: "g-cp-cache", Type: 2})
		// Seed initial checkpoint via StoreCheckpoint, then close/reopen so the
		// checkpoint sits in a flushed SSTable (matching production steady state).
		require.NoError(t, store.log.StoreCheckpoint(ctx, Checkpoint{Epoch: 1, LogStartOffset: 0, HW: 5}))
		require.NoError(t, store.Close())
		require.NoError(t, eng.Close())

		eng, err = Open(dir)
		require.NoError(t, err)
		defer func() { _ = eng.Close() }()
		store = mustForChannel(t, eng, "2:g-cp-cache", channel.ChannelID{ID: "g-cp-cache", Type: 2})
		defer func() { _ = store.Close() }()

		// Warm locked checkpoint read, then verify cache populated and 0 allocs/op on warm prepareExactCheckpointLocked.
		store.log.checkpointMu.Lock()
		cp, ok, err := store.log.loadCheckpointLocked(ctx)
		cacheLoaded := store.log.checkpointCache.loaded && store.log.checkpointCache.present && store.log.checkpointCache.checkpoint.HW == 5
		store.log.checkpointMu.Unlock()
		require.NoError(t, err)
		require.True(t, ok)
		require.True(t, cacheLoaded, "loadCheckpointLocked must populate checkpointCache")
		require.Equal(t, Checkpoint{Epoch: 1, LogStartOffset: 0, HW: 5}, cp)

		if !raceEnabled {
			var prep preparedCommitRows
			store.log.checkpointMu.Lock()
			allocs := testing.AllocsPerRun(100, func() {
				prep = preparedCommitRows{}
				if perr := store.prepareExactCheckpointLocked(ctx, 5, 10, 10, false, &prep); perr != nil {
					t.Fatalf("prepareExactCheckpointLocked: %v", perr)
				}
			})
			store.log.checkpointMu.Unlock()
			if allocs != 0 {
				t.Fatalf("warm prepareExactCheckpointLocked allocs = %.1f/op, want 0", allocs)
			}
		}

		// StoreCheckpointMonotonic updates cached checkpoint.
		require.NoError(t, store.log.StoreCheckpointMonotonic(ctx, Checkpoint{Epoch: 1, LogStartOffset: 0, HW: 8}, 10, 10))
		cp, ok, err = store.log.LoadCheckpoint(ctx)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, uint64(8), cp.HW)

		// Regression must fail closed against the updated cached checkpoint.
		err = store.log.StoreCheckpointMonotonic(ctx, Checkpoint{Epoch: 1, LogStartOffset: 0, HW: 7}, 10, 10)
		require.ErrorIs(t, err, dberrors.ErrCorruptState)

		// Direct raw engine.Batch overwrite of checkpoint key must invalidate cache.
		rawBatch := eng.db.engine.NewBatch()
		require.NoError(t, rawBatch.Set(encodeCheckpointKey(store.log.key), encodeCheckpoint(Checkpoint{Epoch: 2, LogStartOffset: 1, HW: 9})))
		require.NoError(t, rawBatch.Commit(true))
		require.NoError(t, rawBatch.Close())

		store.log.checkpointMu.Lock()
		var prep preparedCommitRows
		err = store.prepareExactCheckpointLocked(ctx, 9, 10, 10, false, &prep)
		store.log.checkpointMu.Unlock()
		require.NoError(t, err)
		require.False(t, prep.hasCheckpoint, "raw engine HW=9 must invalidate cached HW=8 so committed=9 needs no rewrite")

		// Direct raw engine.Batch corrupt checkpoint bytes must fail closed.
		badBatch := eng.db.engine.NewBatch()
		require.NoError(t, badBatch.Set(encodeCheckpointKey(store.log.key), []byte{0x01, 0x02}))
		require.NoError(t, badBatch.Commit(true))
		require.NoError(t, badBatch.Close())

		store.log.checkpointMu.Lock()
		prep = preparedCommitRows{}
		err = store.prepareExactCheckpointLocked(ctx, 10, 10, 10, false, &prep)
		store.log.checkpointMu.Unlock()
		require.Error(t, err, "corrupt raw checkpoint must fail closed")

		// Direct raw delete must also invalidate cache.
		delBatch := eng.db.engine.NewBatch()
		require.NoError(t, delBatch.Delete(encodeCheckpointKey(store.log.key)))
		require.NoError(t, delBatch.Commit(true))
		require.NoError(t, delBatch.Close())

		store.log.checkpointMu.Lock()
		prep = preparedCommitRows{}
		err = store.prepareExactCheckpointLocked(ctx, 2, 10, 10, false, &prep)
		store.log.checkpointMu.Unlock()
		require.NoError(t, err)
		require.True(t, prep.hasCheckpoint)
		require.Equal(t, uint64(2), prep.checkpoint.HW)
	})

	t.Run("same_channel_adjacent_chain_and_multi_channel_batch_alloc_budget", func(t *testing.T) {
		eng := openCompatEngine(t)
		ctx := context.Background()

		stores := make([]*ChannelStore, 2)
		for i := range stores {
			ck := channel.ChannelKey(fmt.Sprintf("2:g-chain-%d", i))
			cid := channel.ChannelID{ID: fmt.Sprintf("g-chain-%d", i), Type: 2}
			s := mustForChannel(t, eng, ck, cid)
			defer func() { _ = s.Close() }()
			stores[i] = s
		}

		prev := make([]quorumlog.EntryIdentity, len(stores))
		var seq uint64
		buildItem := func(storeIdx int, base uint64, prevID quorumlog.EntryIdentity, msgID uint64) (AppendBatchItem, quorumlog.EntryIdentity) {
			rec := compatExactTestRecord(t, 5, msgID, fmt.Sprintf("g-chain-%d", storeIdx), fmt.Sprintf("c-%d-%d", storeIdx, msgID))
			manifest := sealCompatProposalManifest(t, DurableProposalManifest{
				Version:        DurableProposalManifestVersion,
				ChannelEpoch:   5,
				LeaderTerm:     7,
				FenceVersion:   9,
				CommandID:      quorumlog.CommandID{byte(storeIdx + 1), byte(msgID >> 24), byte(msgID >> 16), byte(msgID >> 8), byte(msgID)},
				BaseOffset:     base,
				LastOffset:     base + 1,
				PreviousIndex:  prevID.Index,
				PreviousTerm:   prevID.LeaderTerm,
				PreviousDigest: prevID.Digest,
			}, []channel.Record{rec})
			nextID := quorumlog.EntryIdentity{Index: base + 1, LeaderTerm: 7, Digest: manifest.Digest}
			return AppendBatchItem{
				Store:              stores[storeIdx],
				ExactBaseOffset:    true,
				ExpectedBaseOffset: base,
				Records:            []channel.Record{rec},
				Proposal:           manifest,
				Committed:          base + 1,
			}, nextID
		}

		runOneBatch := func(resDst []AppendBatchResult) []AppendBatchResult {
			var items [4]AppendBatchItem
			p0 := prev[0]
			for j := 0; j < 3; j++ {
				seq++
				var next0 quorumlog.EntryIdentity
				items[j], next0 = buildItem(0, p0.Index, p0, seq)
				p0 = next0
			}
			seq++
			var next1 quorumlog.EntryIdentity
			items[3], next1 = buildItem(1, prev[1].Index, prev[1], seq)

			res := StoreAppendBatchInto(ctx, items[:], resDst[:0])
			for i, r := range res {
				if r.Err != nil || r.Outcome != quorumlog.AppendOutcomeDurable {
					t.Fatalf("item %d failed: %+v", i, r)
				}
			}
			prev[0] = p0
			prev[1] = next1
			return res
		}

		resDst := make([]AppendBatchResult, 4)
		for i := 0; i < 4; i++ {
			resDst = runOneBatch(resDst)
		}

		// Verify committed checkpoints and persisted LEO match after adjacent chain.
		cp0, ok, err := stores[0].log.LoadCheckpoint(ctx)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, prev[0].Index, cp0.HW)
		require.Equal(t, prev[0].Index, stores[0].LEO())

		// Verify staged replay inside same batch still works with pooled scratch.
		seq++
		itemA, nextA := buildItem(0, prev[0].Index, prev[0], seq)
		seq++
		itemB, nextB := buildItem(0, nextA.Index, nextA, seq)
		replayRes := StoreAppendBatchInto(ctx, []AppendBatchItem{itemA, itemB, itemA}, resDst[:0])
		require.NoError(t, replayRes[0].Err)
		require.Equal(t, quorumlog.AppendOutcomeDurable, replayRes[0].Outcome)
		require.NoError(t, replayRes[1].Err)
		require.Equal(t, quorumlog.AppendOutcomeDurable, replayRes[1].Outcome)
		require.NoError(t, replayRes[2].Err)
		require.Equal(t, quorumlog.AppendOutcomeAlreadyDurable, replayRes[2].Outcome)
		prev[0] = nextB

		// Pre-built batches measure pure StoreAppendBatchInto overhead.
		if !raceEnabled {
			const runs = 25
			batches := make([][4]AppendBatchItem, runs+1)
			for r := 0; r < runs+1; r++ {
				p0 := prev[0]
				for j := 0; j < 3; j++ {
					seq++
					var next0 quorumlog.EntryIdentity
					batches[r][j], next0 = buildItem(0, p0.Index, p0, seq)
					p0 = next0
				}
				prev[0] = p0
				seq++
				var next1 quorumlog.EntryIdentity
				batches[r][3], next1 = buildItem(1, prev[1].Index, prev[1], seq)
				prev[1] = next1
			}
			idx := 0
			allocs := testing.AllocsPerRun(runs, func() {
				res := StoreAppendBatchInto(ctx, batches[idx][:], resDst[:0])
				if res[0].Err != nil || res[3].Err != nil {
					t.Fatalf("batch %d failed: %+v", idx, res)
				}
				idx++
			})
			// Baseline does ~45+ allocs/op for a 4-item (3 adjacent same-channel +
			// 1 other channel) batch. Pooled appendBatchScratch + slab-backed
			// adjacent prep + checkpointCache must slash this well below 28 allocs/op.
			if allocs > 28 {
				t.Fatalf("4-item (3 adjacent same-channel + 1 other) StoreAppendBatchInto allocs = %.1f/op, want <= 28", allocs)
			}
		}
	})
}
