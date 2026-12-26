package commit_test

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/commit"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	"github.com/stretchr/testify/require"
)

func threeDistinctCommitShardPartitions(t *testing.T, shards int) (string, string, string) {
	t.Helper()
	var parts []string
	seen := make(map[int]bool, 3)
	for i := 0; i < 200 && len(parts) < 3; i++ {
		cand := fmt.Sprintf("partition-%d", i)
		s := commitPartitionShardForTest(cand, shards)
		if !seen[s] {
			seen[s] = true
			parts = append(parts, cand)
		}
	}
	require.Len(t, parts, 3, "expected 3 distinct shard partitions")
	return parts[0], parts[1], parts[2]
}

// TestShardedCoordinatorAdaptiveInFlightAndUnchainedWakeOptContract defines all
// failure modes for Round 28 cross-shard WAL group-commit coordination:
//  1. Adaptive ceiling prevents 12ms static truncation: when physical commits take
//     18ms (> 12ms), staggered arrivals at +2ms, +8ms, +14ms on a sibling shard
//     keep coalescing into 1 batch and wake immediately at +18ms instead of
//     timing out prematurely at 12ms into split 2-commit waves.
//  2. Unchained per-completion wakeup: if Shard 1 enters commitFunc early (e.g.
//     hitting MaxRequests) while Shard 0 is still committing (inFlight = 2),
//     Shard 0 completing (inFlight 2 -> 1) still immediately wakes Shard 2
//     waiting in coalesceWhileSiblingInFlight instead of chain-locking doneCh.
//  3. Post-sync join window: within PostSyncJoinWindow after a completed commit,
//     the returning shard finishing its 500µs FlushWindow proceeds directly to
//     Build+Commit to join the launching WALMinSyncInterval wave instead of
//     sleeping through another full sibling commit cycle.
func TestShardedCoordinatorAdaptiveInFlightAndUnchainedWakeOptContract(t *testing.T) {
	t.Run("adaptive_ceiling_prevents_12ms_split_wave", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			db := openTestDB(t)
			part0, part1 := distinctCommitShardPartitions(t, 2)

			var shard0Commits atomic.Int64
			var shard1Commits atomic.Int64

			c := commit.NewCoordinator(db, commit.Config{
				FlushWindow: 1 * time.Millisecond,
				QueueSize:   32,
				Shards:      2,
				MaxRequests: 16,
			})
			defer c.Close()

			var holdShard0 atomic.Bool
			shard0Entered := make(chan struct{}, 1)
			releaseShard0 := make(chan struct{})

			c.SetCommitFunc(func(batch *engine.Batch) error {
				if holdShard0.CompareAndSwap(true, false) {
					shard0Commits.Add(1)
					shard0Entered <- struct{}{}
					<-releaseShard0
					return batch.Commit(false)
				}
				// Prime commit duration sample (18ms) when requested via key "prime".
				shard1Commits.Add(1)
				return batch.Commit(false)
			})

			// Prime shardCommitGate with an 18ms physical commit on Shard 0.
			holdShard0.Store(true)
			var primeWG sync.WaitGroup
			primeWG.Add(1)
			go func() {
				defer primeWG.Done()
				require.NoError(t, c.Submit(context.Background(), commit.Request{
					Partition: part0,
					Build:     func(b *engine.Batch) error { return b.Set([]byte("prime"), []byte("v")) },
				}))
			}()
			<-shard0Entered
			time.Sleep(18 * time.Millisecond)
			close(releaseShard0)
			primeWG.Wait()

			// Start second 18ms physical commit on Shard 0.
			releaseShard0 = make(chan struct{})
			holdShard0.Store(true)
			var s0WG sync.WaitGroup
			s0WG.Add(1)
			go func() {
				defer s0WG.Done()
				require.NoError(t, c.Submit(context.Background(), commit.Request{
					Partition: part0,
					Build:     func(b *engine.Batch) error { return b.Set([]byte("s0-2"), []byte("v")) },
				}))
			}()
			<-shard0Entered

			// Submit 3 staggered arrivals on Shard 1 at +2ms, +8ms, +14ms (spanning > 12ms!).
			beforeShard1 := shard1Commits.Load()
			tStart := time.Now()
			var burstWG sync.WaitGroup
			delays := []time.Duration{2 * time.Millisecond, 6 * time.Millisecond, 6 * time.Millisecond}
			for i, d := range delays {
				time.Sleep(d)
				idx := i
				burstWG.Add(1)
				go func() {
					defer burstWG.Done()
					require.NoError(t, c.Submit(context.Background(), commit.Request{
						Partition: part1,
						Build:     func(b *engine.Batch) error { return b.Set([]byte(fmt.Sprintf("s1-%d", idx)), []byte("v")) },
					}))
				}()
			}
			// +14ms elapsed so far; finish Shard 0's 18ms commit at +18ms.
			time.Sleep(4 * time.Millisecond)
			close(releaseShard0)

			burstWG.Wait()
			s0WG.Wait()

			require.Equal(t, int64(1), shard1Commits.Load()-beforeShard1,
				"arrivals spanning 14ms during an 18ms sibling fsync must coalesce into 1 single batch without 12ms split")
			require.Less(t, time.Since(tStart), 22*time.Millisecond,
				"Shard 1 must wake immediately at +18ms when Shard 0 completes instead of waiting out the adaptive ceiling")
		})
	})

	t.Run("unchained_wake_on_every_completed_commit_even_when_sibling_still_inflight", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			db := openTestDB(t)
			part0, part1, part2 := threeDistinctCommitShardPartitions(t, 3)

			c := commit.NewCoordinator(db, commit.Config{
				FlushWindow: 1 * time.Millisecond,
				QueueSize:   32,
				Shards:      3,
				MaxRequests: 2,
			})
			defer c.Close()

			var step atomic.Int64
			s0Entered := make(chan struct{}, 2)
			s1Entered := make(chan struct{}, 1)
			releaseS0 := make(chan struct{})
			releaseS1 := make(chan struct{})

			c.SetCommitFunc(func(batch *engine.Batch) error {
				switch step.Add(1) {
				case 1:
					// Prime 18ms commit so adaptive ceiling is 36ms.
					time.Sleep(18 * time.Millisecond)
				case 2:
					// Shard 0 in-flight commit.
					s0Entered <- struct{}{}
					<-releaseS0
				case 3:
					// Shard 1 early MaxRequests commit (keeps inFlight > 0 when Shard 0 finishes!).
					s1Entered <- struct{}{}
					<-releaseS1
				default:
					// Shard 2 woken commit: completes immediately.
				}
				return batch.Commit(false)
			})

			// Prime 18ms commit.
			require.NoError(t, c.Submit(context.Background(), commit.Request{
				Partition: part0,
				Build:     func(b *engine.Batch) error { return b.Set([]byte("prime"), []byte("v")) },
			}))

			// Start Shard 0 commit (step 2).
			var s0WG sync.WaitGroup
			s0WG.Add(1)
			go func() {
				defer s0WG.Done()
				require.NoError(t, c.Submit(context.Background(), commit.Request{
					Partition: part0,
					Build:     func(b *engine.Batch) error { return b.Set([]byte("s0"), []byte("v")) },
				}))
			}()
			<-s0Entered

			// Shard 2 submits 1 partial request (< MaxRequests=2), entering coalesceWhileSiblingInFlight.
			s2Done := make(chan time.Duration, 1)
			tS2 := time.Now()
			go func() {
				_ = c.Submit(context.Background(), commit.Request{
					Partition: part2,
					Build:     func(b *engine.Batch) error { return b.Set([]byte("s2"), []byte("v")) },
				})
				s2Done <- time.Since(tS2)
			}()
			time.Sleep(2 * time.Millisecond)

			// Shard 1 submits 2 requests (== MaxRequests=2), entering commitFunc early (step 3, inFlight = 2).
			var s1WG sync.WaitGroup
			for i := 0; i < 2; i++ {
				idx := i
				s1WG.Add(1)
				go func() {
					defer s1WG.Done()
					require.NoError(t, c.Submit(context.Background(), commit.Request{
						Partition: part1,
						Build:     func(b *engine.Batch) error { return b.Set([]byte(fmt.Sprintf("s1-%d", idx)), []byte("v")) },
					}))
				}()
			}
			<-s1Entered

			// At +8ms, Shard 0 finishes while Shard 1 is STILL inside commitFunc (inFlight: 2 -> 1).
			time.Sleep(6 * time.Millisecond)
			close(releaseS0)
			s0WG.Wait()

			// Shard 2 MUST wake immediately on Shard 0's completion (< 11ms total, NOT chain-locked until 36ms or releaseS1!).
			s2Elapsed := <-s2Done
			require.Less(t, s2Elapsed, 11*time.Millisecond,
				"Shard 2 must wake immediately when Shard 0 completes even while Shard 1 remains in commitFunc")

			close(releaseS1)
			s1WG.Wait()
		})
	})

	t.Run("post_sync_join_window_admits_returning_shard_into_next_wave", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			db := openTestDB(t)
			part0, part1 := distinctCommitShardPartitions(t, 2)

			c := commit.NewCoordinator(db, commit.Config{
				FlushWindow:        500 * time.Microsecond,
				PostSyncJoinWindow: 800 * time.Microsecond,
				QueueSize:          32,
				Shards:             2,
				MaxRequests:        16,
			})
			defer c.Close()

			var callSeq atomic.Int64
			var inFlight atomic.Int64
			var waveMaxInFlight atomic.Int64
			s0FirstEntered := make(chan struct{}, 1)
			releaseS0First := make(chan struct{})

			c.SetCommitFunc(func(batch *engine.Batch) error {
				n := callSeq.Add(1)
				if n == 1 {
					// Prime 18ms commit.
					time.Sleep(18 * time.Millisecond)
					return batch.Commit(false)
				}
				if n == 2 {
					// S0 first wave commit.
					s0FirstEntered <- struct{}{}
					<-releaseS0First
					return batch.Commit(false)
				}
				// Wave 2: both S1 (woken at 0µs) and S0 (returning after 500µs FlushWindow
				// inside 800µs PostSyncJoinWindow) must overlap inside commitFunc!
				cur := inFlight.Add(1)
				for {
					prev := waveMaxInFlight.Load()
					if cur <= prev || waveMaxInFlight.CompareAndSwap(prev, cur) {
						break
					}
				}
				time.Sleep(15 * time.Millisecond)
				inFlight.Add(-1)
				return batch.Commit(false)
			})

			// Prime 18ms commit.
			require.NoError(t, c.Submit(context.Background(), commit.Request{
				Partition: part0,
				Build:     func(b *engine.Batch) error { return b.Set([]byte("prime"), []byte("v")) },
			}))

			// Start S0 Wave 1 commit.
			var wg sync.WaitGroup
			wg.Add(1)
			go func() {
				defer wg.Done()
				require.NoError(t, c.Submit(context.Background(), commit.Request{
					Partition: part0,
					Build:     func(b *engine.Batch) error { return b.Set([]byte("s0-w1"), []byte("v")) },
				}))
			}()
			<-s0FirstEntered

			// While S0 is in Wave 1 commit, queue work on S1 AND next-wave work on S0.
			tWave2 := time.Now()
			wg.Add(2)
			go func() {
				defer wg.Done()
				require.NoError(t, c.Submit(context.Background(), commit.Request{
					Partition: part1,
					Build:     func(b *engine.Batch) error { return b.Set([]byte("s1-w2"), []byte("v")) },
				}))
			}()
			go func() {
				defer wg.Done()
				require.NoError(t, c.Submit(context.Background(), commit.Request{
					Partition: part0,
					Build:     func(b *engine.Batch) error { return b.Set([]byte("s0-w2"), []byte("v")) },
				}))
			}()
			time.Sleep(3 * time.Millisecond)

			// Complete S0 Wave 1: S1 wakes immediately and enters Wave 2 commitFunc (15ms),
			// while S0 finishes its 500µs FlushWindow within the 800µs PostSyncJoinWindow
			// and MUST join Wave 2 concurrently instead of waiting another 15ms!
			close(releaseS0First)
			wg.Wait()

			require.Equal(t, int64(2), waveMaxInFlight.Load(),
				"returning shard within PostSyncJoinWindow must join the launching sync wave concurrently")
			require.Less(t, time.Since(tWave2), 22*time.Millisecond,
				"both shards must complete in one 15ms Wave-2 commit instead of two serial 15ms waves")
		})
	})

	t.Run("post_sync_join_clamps_1ms_flush_window_to_fit_1ms_wal_min_sync", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			db := openTestDB(t)
			part0, part1 := distinctCommitShardPartitions(t, 2)

			// Match the 3-node real-QPS benchmark config where FlushWindow is 1ms
			// while MessageDB WALMinSyncInterval is 1ms (PostSyncJoinWindow ~850µs).
			c := commit.NewCoordinator(db, commit.Config{
				FlushWindow:        1 * time.Millisecond,
				PostSyncJoinWindow: 850 * time.Microsecond,
				QueueSize:          32,
				Shards:             2,
				MaxRequests:        16,
			})
			defer c.Close()

			var callSeq atomic.Int64
			var inFlight atomic.Int64
			var waveMaxInFlight atomic.Int64
			s0FirstEntered := make(chan struct{}, 1)
			releaseS0First := make(chan struct{})

			c.SetCommitFunc(func(batch *engine.Batch) error {
				n := callSeq.Add(1)
				if n == 1 {
					time.Sleep(18 * time.Millisecond)
					return batch.Commit(false)
				}
				if n == 2 {
					s0FirstEntered <- struct{}{}
					<-releaseS0First
					return batch.Commit(false)
				}
				cur := inFlight.Add(1)
				for {
					prev := waveMaxInFlight.Load()
					if cur <= prev || waveMaxInFlight.CompareAndSwap(prev, cur) {
						break
					}
				}
				time.Sleep(15 * time.Millisecond)
				inFlight.Add(-1)
				return batch.Commit(false)
			})

			require.NoError(t, c.Submit(context.Background(), commit.Request{
				Partition: part0,
				Build:     func(b *engine.Batch) error { return b.Set([]byte("prime-1ms"), []byte("v")) },
			}))

			var wg sync.WaitGroup
			wg.Add(1)
			go func() {
				defer wg.Done()
				require.NoError(t, c.Submit(context.Background(), commit.Request{
					Partition: part0,
					Build:     func(b *engine.Batch) error { return b.Set([]byte("s0-w1"), []byte("v")) },
				}))
			}()
			<-s0FirstEntered

			tWave2 := time.Now()
			wg.Add(2)
			go func() {
				defer wg.Done()
				require.NoError(t, c.Submit(context.Background(), commit.Request{
					Partition: part1,
					Build:     func(b *engine.Batch) error { return b.Set([]byte("s1-w2"), []byte("v")) },
				}))
			}()
			go func() {
				defer wg.Done()
				require.NoError(t, c.Submit(context.Background(), commit.Request{
					Partition: part0,
					Build:     func(b *engine.Batch) error { return b.Set([]byte("s0-w2"), []byte("v")) },
				}))
			}()
			time.Sleep(3 * time.Millisecond)

			close(releaseS0First)
			wg.Wait()

			require.Equal(t, int64(2), waveMaxInFlight.Load(),
				"1ms FlushWindow must clamp inside PostSyncJoinWindow so returning shard joins the 1ms WALMinSyncInterval wave")
			require.Less(t, time.Since(tWave2), 22*time.Millisecond,
				"both shards must complete in one 15ms Wave-2 commit even when FlushWindow == 1ms")
		})
	})
}
