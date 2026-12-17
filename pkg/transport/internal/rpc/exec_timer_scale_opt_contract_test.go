package rpc

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/core"
	"github.com/stretchr/testify/require"
)

// TestServiceExecTimerScaleOptContract defines failure modes for scaling the
// per-Service exec timer and context pools under 6,000+ QPS RPC concurrency:
//  1. A high-concurrency Service (Concurrency >= 128) must retain >= 256
//     reusable serviceExecTimers and serviceExecContexts without dropping past
//     the legacy 64-timer cap.
//  2. Acquiring and releasing 256 simultaneous serviceExecTimers returns all
//     256 to execTimerPool, and Stop() drains execTimerPool/execCtxPool cleanly
//     with zero leaked timers under testing/synctest.
func TestServiceExecTimerScaleOptContract(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc := NewService(99, func(_ context.Context, _ []byte) ([]byte, error) {
			return nil, nil
		}, core.ServiceOptions{
			Concurrency:   256,
			QueueSize:     512,
			MaxQueueBytes: 1 << 20,
			Timeout:       5 * time.Second,
		}, nil)
		defer svc.Stop()

		require.GreaterOrEqual(t, svc.execTimerPoolLimit(), 256,
			"execTimerPoolLimit() = %d, want >= 256 for Concurrency=256", svc.execTimerPoolLimit())
		require.GreaterOrEqual(t, svc.execCtxPoolLimit(), 256,
			"execCtxPoolLimit() = %d, want >= 256 for Concurrency=256", svc.execCtxPoolLimit())

		const wave = 256
		timers := make([]*serviceExecTimer, wave)
		ctxs := make([]*serviceExecContext, wave)
		for i := 0; i < wave; i++ {
			ctx := svc.acquireExecContext(context.Background(), nil, 10*time.Second)
			ctxs[i] = ctx
			timers[i] = svc.acquireExecTimer(10*time.Second, ctx)
		}
		for i := 0; i < wave; i++ {
			require.True(t, svc.releaseExecTimer(timers[i]))
			svc.putExecContext(ctxs[i].pooled)
			timers[i] = nil
			ctxs[i] = nil
		}

		svc.execTimerMu.Lock()
		pooledTimers := len(svc.execTimerPool)
		pooledCtxs := len(svc.execCtxPool)
		svc.execTimerMu.Unlock()
		require.GreaterOrEqual(t, pooledTimers, wave,
			"execTimerPool dropped timers below 256 concurrency (got %d)", pooledTimers)
		require.GreaterOrEqual(t, pooledCtxs, wave,
			"execCtxPool dropped contexts below 256 concurrency (got %d)", pooledCtxs)

		svc.Stop()
		svc.execTimerMu.Lock()
		require.Empty(t, svc.execTimerPool)
		require.Empty(t, svc.execCtxPool)
		svc.execTimerMu.Unlock()
		synctest.Wait()
	})
}
