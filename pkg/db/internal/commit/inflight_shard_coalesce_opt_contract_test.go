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

// TestShardedCoordinatorInFlightCoalescingOptContract defines all failure modes
// for bounded cross-shard in-flight physical commit coalescing in sharded
// commit.Coordinator:
//  1. When no sibling shard commit is in flight, a write uses base FlushWindow
//     with zero extra wait.
//  2. While a sibling shard is inside commitFunc (simulating an active WAL
//     F_FULLFSYNC on the shared Pebble DB), staggered arrivals on another shard
//     wider than base FlushWindow keep coalescing into one requestBatch and wake
//     immediately when the sibling commitFunc completes.
//  3. Hitting MaxRequests/MaxBytes during an active sibling commit flushes early,
//     and if a sibling commit blocks longer than the bounded in-flight coalesce
//     cap, the collecting shard still proceeds concurrently without deadlocking.
func TestShardedCoordinatorInFlightCoalescingOptContract(t *testing.T) {
	t.Run("idle_uses_base_window_and_inflight_sibling_coalesces_until_sync_done", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			db := openTestDB(t)
			firstPart, secondPart := distinctCommitShardPartitions(t, 2)

			var shard0Commits atomic.Int64
			var shard1Commits atomic.Int64
			blockShard0 := make(chan struct{})
			shard0Entered := make(chan struct{}, 1)
			var gateShard0 atomic.Bool

			c := commit.NewCoordinator(db, commit.Config{
				FlushWindow: 1 * time.Millisecond,
				QueueSize:   32,
				Shards:      2,
				MaxRequests: 8,
			})
			defer c.Close()

			c.SetCommitFunc(func(batch *engine.Batch) error {
				if gateShard0.CompareAndSwap(true, false) {
					shard0Commits.Add(1)
					shard0Entered <- struct{}{}
					<-blockShard0
					return batch.Commit(false)
				}
				shard1Commits.Add(1)
				return batch.Commit(false)
			})

			// 1. Idle fast path: no sibling in flight -> completes at base 1ms FlushWindow.
			t0 := time.Now()
			require.NoError(t, c.Submit(context.Background(), commit.Request{
				Partition: secondPart,
				Build: func(b *engine.Batch) error {
					return b.Set([]byte("idle"), []byte("v"))
				},
			}))
			require.Less(t, time.Since(t0), 5*time.Millisecond, "idle shard commit must use base FlushWindow")
			require.Equal(t, int64(1), shard1Commits.Load())

			// 2. Start an 8ms physical commit on Shard 0.
			gateShard0.Store(true)
			var shard0WG sync.WaitGroup
			shard0WG.Add(1)
			go func() {
				defer shard0WG.Done()
				_ = c.Submit(context.Background(), commit.Request{
					Partition: firstPart,
					Build: func(b *engine.Batch) error {
						return b.Set([]byte("s0"), []byte("v"))
					},
				})
			}()
			<-shard0Entered

			// Submit 3 staggered writes on Shard 1 spaced by 2.5ms (> 1ms base FlushWindow)
			// while Shard 0's commit is still in flight.
			beforeShard1 := shard1Commits.Load()
			tBurst := time.Now()
			var burstWG sync.WaitGroup
			errs := make([]error, 3)
			for i := 0; i < 3; i++ {
				idx := i
				burstWG.Add(1)
				go func() {
					defer burstWG.Done()
					errs[idx] = c.Submit(context.Background(), commit.Request{
						Partition: secondPart,
						Build: func(b *engine.Batch) error {
							return b.Set([]byte(fmt.Sprintf("s1-%d", idx)), []byte("v"))
						},
					})
				}()
				if i < 2 {
					time.Sleep(2500 * time.Microsecond)
				}
			}
			// Total elapsed so far is 5ms; sleep another 2ms (7ms total in-flight) then release Shard 0.
			time.Sleep(2 * time.Millisecond)
			close(blockShard0)

			burstWG.Wait()
			shard0WG.Wait()
			for i, err := range errs {
				require.NoError(t, err, "shard1 burst[%d]", i)
			}
			require.Equal(t, int64(1), shard1Commits.Load()-beforeShard1,
				"staggered arrivals on Shard 1 during Shard 0 in-flight commit must coalesce into 1 commit")
			require.Less(t, time.Since(tBurst), 10*time.Millisecond,
				"Shard 1 must wake immediately when Shard 0 finishes its in-flight commit instead of waiting out the cap")
		})
	})

	t.Run("max_requests_flushes_early_and_long_sibling_block_remains_bounded", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			db := openTestDB(t)
			firstPart, secondPart := distinctCommitShardPartitions(t, 2)

			blockShard0 := make(chan struct{})
			shard0Entered := make(chan struct{}, 1)
			var gateShard0 atomic.Bool
			var inFlight atomic.Int64
			var maxInFlight atomic.Int64

			c := commit.NewCoordinator(db, commit.Config{
				FlushWindow: 1 * time.Millisecond,
				QueueSize:   32,
				Shards:      2,
				MaxRequests: 4,
			})
			defer c.Close()

			c.SetCommitFunc(func(batch *engine.Batch) error {
				cur := inFlight.Add(1)
				for {
					prev := maxInFlight.Load()
					if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
						break
					}
				}
				defer inFlight.Add(-1)
				if gateShard0.CompareAndSwap(true, false) {
					shard0Entered <- struct{}{}
					<-blockShard0
				}
				return batch.Commit(false)
			})

			gateShard0.Store(true)
			var s0WG sync.WaitGroup
			s0WG.Add(1)
			go func() {
				defer s0WG.Done()
				_ = c.Submit(context.Background(), commit.Request{
					Partition: firstPart,
					Build:     func(b *engine.Batch) error { return b.Set([]byte("s0"), []byte("v")) },
				})
			}()
			<-shard0Entered

			// Hitting MaxRequests (4) on Shard 1 flushes immediately without waiting for Shard 0.
			tEarly := time.Now()
			var earlyWG sync.WaitGroup
			for i := 0; i < 4; i++ {
				idx := i
				earlyWG.Add(1)
				go func() {
					defer earlyWG.Done()
					require.NoError(t, c.Submit(context.Background(), commit.Request{
						Partition: secondPart,
						Build:     func(b *engine.Batch) error { return b.Set([]byte(fmt.Sprintf("e-%d", idx)), []byte("v")) },
					}))
				}()
			}
			earlyWG.Wait()
			require.Less(t, time.Since(tEarly), 4*time.Millisecond, "MaxRequests must flush early even while sibling commit is in flight")
			require.GreaterOrEqual(t, maxInFlight.Load(), int64(2))

			// Partial batch (1 request) on Shard 1 still flushes within bounded cap (<= 20ms) while Shard 0 stays blocked.
			tCap := time.Now()
			require.NoError(t, c.Submit(context.Background(), commit.Request{
				Partition: secondPart,
				Build:     func(b *engine.Batch) error { return b.Set([]byte("cap-1"), []byte("v")) },
			}))
			require.Less(t, time.Since(tCap), 20*time.Millisecond, "in-flight coalesce wait must be bounded so long sibling commits never stall progress")

			close(blockShard0)
			s0WG.Wait()
		})
	})
}
