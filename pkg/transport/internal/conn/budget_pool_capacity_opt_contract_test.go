package conn

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/rpc"
)

// TestBudgetPoolCapacityOptContract defines the failure modes for raising
// maxConnBudgetTimerPool and maxConnBudgetCtxPool from 64 to 256:
//  1. Pool caps MUST be >= 256 so multiplexed peer connections carrying >64
//     concurrent budgeted RPCs do not churn timers/contexts on every wave.
//  2. Completing 128 concurrent budgeted inbound requests via FinishReusable()
//     MUST retain all 128 timers and contexts in Conn pools and reuse them on
//     the second 128-request wave without creating fresh connBudgetTimer values.
//  3. cancelInboundRequests() MUST still clear both pools completely.
func TestBudgetPoolCapacityOptContract(t *testing.T) {
	if maxConnBudgetTimerPool < 256 || maxConnBudgetCtxPool < 256 {
		t.Fatalf("pool caps timer=%d ctx=%d, want both >= 256", maxConnBudgetTimerPool, maxConnBudgetCtxPool)
	}

	synctest.Test(t, func(t *testing.T) {
		parent, cancel := context.WithCancel(context.Background())
		defer cancel()
		c := &Conn{ctx: parent}

		const concurrency = 128
		finishers := make([]rpc.ReusableRequestFinisher, concurrency)
		firstTimers := make(map[*connBudgetTimer]struct{}, concurrency)
		for i := range concurrency {
			ctx, fin, err := c.TrackInboundRequest(uint64(i+1), time.Second)
			if err != nil {
				t.Fatalf("wave1 TrackInboundRequest(%d): %v", i+1, err)
			}
			bc := ctx.(*budgetedInboundContext)
			bc.mu.Lock()
			firstTimers[bc.timer] = struct{}{}
			bc.mu.Unlock()
			finishers[i] = fin.(rpc.ReusableRequestFinisher)
		}
		for _, fin := range finishers {
			fin.FinishReusable()
		}

		c.inboundMu.Lock()
		gotTimers := len(c.budgetTimerPool)
		gotCtxs := len(c.budgetCtxPool)
		c.inboundMu.Unlock()
		if gotTimers != concurrency || gotCtxs != concurrency {
			t.Fatalf("pooled after wave1: timers=%d ctxs=%d, want %d/%d", gotTimers, gotCtxs, concurrency, concurrency)
		}

		// Wave 2 must reuse all 128 timers from wave 1.
		for i := range concurrency {
			ctx, fin, err := c.TrackInboundRequest(uint64(concurrency+i+1), time.Second)
			if err != nil {
				t.Fatalf("wave2 TrackInboundRequest(%d): %v", i+1, err)
			}
			bc := ctx.(*budgetedInboundContext)
			bc.mu.Lock()
			_, reused := firstTimers[bc.timer]
			bc.mu.Unlock()
			if !reused {
				t.Fatalf("wave2 item %d allocated fresh connBudgetTimer instead of reusing pool", i)
			}
			finishers[i] = fin.(rpc.ReusableRequestFinisher)
		}
		for _, fin := range finishers {
			fin.FinishReusable()
		}

		cancel()
		c.cancelInboundRequests()
		c.inboundMu.Lock()
		afterTimers := len(c.budgetTimerPool)
		afterCtxs := len(c.budgetCtxPool)
		c.inboundMu.Unlock()
		if afterTimers != 0 || afterCtxs != 0 {
			t.Fatalf("pools not cleared after cancelInboundRequests: timers=%d ctxs=%d", afterTimers, afterCtxs)
		}
	})
}
