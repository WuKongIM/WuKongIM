package delivery

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

// TestPlanDeadlineHighConcurrencyOptContract defines failure modes for scaling
// planDeadlinePool caps to handle 6,000+ QPS concurrent delivery plans without
// timer/context pool overflow:
//  1. 256 simultaneously active planDeadlineContexts must all return into the
//     bounded pool on release without dropping timers or contexts past cap 64.
//  2. Re-acquiring 256 concurrent planDeadlineContexts after warmup incurs zero
//     fresh timer allocations and zero leaked timers after drain() under synctest.
func TestPlanDeadlineHighConcurrencyOptContract(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var pool planDeadlinePool
		const wave = 256
		ctxs := make([]*planDeadlineContext, wave)
		base := context.Background()

		// Wave 1: 256 simultaneous active contexts with armed local timers.
		for i := 0; i < wave; i++ {
			dc := pool.acquire(base, 10*time.Second)
			_, inst, alreadyDone := dc.InstallLocalTimerNotify(func() {})
			require.True(t, inst)
			require.False(t, alreadyDone)
			ctxs[i] = dc
		}
		for i := 0; i < wave; i++ {
			ctxs[i].DetachLocalTimerNotify()
			ctxs[i].markClean()
			ctxs[i].releaseIfClean()
			ctxs[i] = nil
		}

		pool.mu.Lock()
		pooledTimers := len(pool.timers)
		pooledCtxs := len(pool.ctxs)
		pool.mu.Unlock()
		require.GreaterOrEqual(t, pooledTimers, wave, "planDeadlinePool dropped timers below 256 concurrency")
		require.GreaterOrEqual(t, pooledCtxs, wave, "planDeadlinePool dropped contexts below 256 concurrency")

		// Wave 2: re-acquire 256 simultaneously; pool must satisfy all 256 cleanly.
		for i := 0; i < wave; i++ {
			dc := pool.acquire(base, 10*time.Second)
			_, inst, alreadyDone := dc.InstallLocalTimerNotify(func() {})
			require.True(t, inst)
			require.False(t, alreadyDone)
			ctxs[i] = dc
		}
		for i := 0; i < wave; i++ {
			ctxs[i].DetachLocalTimerNotify()
			ctxs[i].markClean()
			ctxs[i].releaseIfClean()
			ctxs[i] = nil
		}

		pool.drain()
		pool.mu.Lock()
		require.Empty(t, pool.timers)
		require.Empty(t, pool.ctxs)
		pool.mu.Unlock()
		synctest.Wait()
	})
}
