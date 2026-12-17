package commit_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/commit"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	"github.com/stretchr/testify/require"
)

// TestCoordinatorAdaptiveBurstWindowOptContract defines all failure modes for
// optional adaptive burst coalescing in commit.Coordinator (used by MetaDB)
// before implementation:
//  1. Idle first write uses base FlushWindow, NOT AdaptiveBurstFlushWindow.
//  2. Sustained burst arrivals within AdaptiveBurstIdleWindow widen the
//     collection window to AdaptiveBurstFlushWindow so staggered arrivals
//     wider than base FlushWindow coalesce into one physical commit.
//  3. Reaching MaxRequests flushes early without waiting for the full widened
//     burst window.
//  4. Returning to idle (> AdaptiveBurstIdleWindow) resets back to base
//     FlushWindow.
//  5. Closing Coordinator during an active widened burst window exits cleanly
//     with zero leaked timers under testing/synctest.
func TestCoordinatorAdaptiveBurstWindowOptContract(t *testing.T) {
	t.Run("idle_uses_base_window_burst_widens_and_resets_after_idle", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			db := openTestDB(t)
			c := commit.NewCoordinator(db, commit.Config{
				FlushWindow:              1 * time.Millisecond,
				AdaptiveBurstFlushWindow: 20 * time.Millisecond,
				AdaptiveBurstIdleWindow:  50 * time.Millisecond,
				QueueSize:                32,
				MaxRequests:              8,
			})
			defer c.Close()

			var commits atomic.Int64
			var lastBatchSize atomic.Int64
			c.SetCommitFunc(func(batch *engine.Batch) error {
				commits.Add(1)
				return batch.Commit(false)
			})
			submit := func(k string) error {
				return c.Submit(context.Background(), commit.Request{
					Build: func(batch *engine.Batch) error {
						return batch.Set([]byte(k), []byte("v"))
					},
				})
			}

			// 1. Cold/idle first request must finish at base FlushWindow (~1ms), not 20ms.
			t0 := time.Now()
			require.NoError(t, submit("idle-1"))
			require.Less(t, time.Since(t0), 10*time.Millisecond, "idle write must use base FlushWindow")
			require.Equal(t, int64(1), commits.Load())

			// 2. Immediately submit staggered burst (0ms, +4ms, +8ms) — all wider than
			// base 1ms FlushWindow, all inside widened 20ms AdaptiveBurstFlushWindow.
			beforeBurst := commits.Load()
			var wg sync.WaitGroup
			wg.Add(3)
			errs := make([]error, 3)
			go func() { defer wg.Done(); errs[0] = submit("burst-0") }()
			time.Sleep(4 * time.Millisecond)
			go func() { defer wg.Done(); errs[1] = submit("burst-1") }()
			time.Sleep(4 * time.Millisecond)
			go func() { defer wg.Done(); errs[2] = submit("burst-2") }()
			wg.Wait()
			for i, err := range errs {
				require.NoError(t, err, "burst[%d] failed", i)
			}
			require.Equal(t, int64(1), commits.Load()-beforeBurst, "staggered burst must coalesce into 1 commit under widened window")

			// 3. Reaching MaxRequests (8) during active burst must flush early (< 10ms).
			beforeEarly := commits.Load()
			tEarly := time.Now()
			var earlyWG sync.WaitGroup
			earlyWG.Add(8)
			for i := 0; i < 8; i++ {
				go func(idx int) {
					defer earlyWG.Done()
					_ = submit("early-" + string(rune('a'+idx)))
				}(i)
			}
			earlyWG.Wait()
			require.Less(t, time.Since(tEarly), 10*time.Millisecond, "MaxRequests must trigger early flush during widened burst window")
			require.Equal(t, int64(1), commits.Load()-beforeEarly)
			_ = lastBatchSize.Load()

			// 4. After sleeping past AdaptiveBurstIdleWindow (50ms), single write resets to base 1ms.
			time.Sleep(60 * time.Millisecond)
			tIdle := time.Now()
			require.NoError(t, submit("idle-after-burst"))
			require.Less(t, time.Since(tIdle), 10*time.Millisecond, "post-idle write must reset back to base FlushWindow")

			// 5. Close during active burst window exits cleanly with zero leaked timers.
			go func() { _ = submit("during-close") }()
			synctest.Wait()
			c.Close()
		})
	})
}
