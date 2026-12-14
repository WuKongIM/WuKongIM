package conn

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/rpc"
)

// TestBudgetedInboundContextPoolOptContract verifies every safety and pooling
// contract for Conn-scoped budgetedInboundContext reuse via FinishReusable():
//  1. Standard Finish() (used by TrackInbound / TrackInboundRequest direct
//     callers and escaping services) NEVER recycles budgetedInboundContext:
//     retained ctx.Err() remains context.Canceled across subsequent requests.
//  2. FinishReusable() on a clean, unobserved request recycles the context into
//     Conn.budgetCtxPool (same pointer reused on next TrackInboundRequest).
//  3. FinishReusable() MUST retire (never recycle) when:
//     - Done() was observed (stdCtx != nil),
//     - budget timer fired / raced with FinishReusable(),
//     - CancelInbound(id) claimed the request under inboundMu,
//     - cancelInboundRequests() / Conn close closed the pool.
//  4. Concurrent TrackInboundRequest + FinishReusable + CancelInbound + short
//     budgets + cancelInboundRequests passes cleanly under -race.
func TestBudgetedInboundContextPoolOptContract(t *testing.T) {
	t.Run("standard_finish_never_recycles_and_reusable_recycles_cleanly", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			parent, cancel := context.WithCancel(context.Background())
			defer cancel()
			c := &Conn{ctx: parent}

			// 1. Standard Finish() MUST NOT recycle.
			ctx1, fin1, err := c.TrackInboundRequest(1, time.Second)
			if err != nil {
				t.Fatalf("TrackInboundRequest(1): %v", err)
			}
			fin1.Finish()
			ctx2, fin2, err := c.TrackInboundRequest(2, time.Second)
			if err != nil {
				t.Fatalf("TrackInboundRequest(2): %v", err)
			}
			if ctx2 == ctx1 {
				t.Fatalf("standard Finish() must not recycle budgetedInboundContext")
			}
			if !errors.Is(ctx1.Err(), context.Canceled) {
				t.Fatalf("ctx1.Err() = %v, want context.Canceled", ctx1.Err())
			}

			// 2. FinishReusable() on clean unobserved request recycles into Conn pool.
			reusable2, ok := fin2.(rpc.ReusableRequestFinisher)
			if !ok {
				t.Fatalf("budgetedInboundContext must implement rpc.ReusableRequestFinisher")
			}
			reusable2.FinishReusable()
			ctx3, fin3, err := c.TrackInboundRequest(3, time.Second)
			if err != nil {
				t.Fatalf("TrackInboundRequest(3): %v", err)
			}
			if ctx3 != ctx2 {
				t.Fatalf("expected FinishReusable() to recycle clean budgetedInboundContext")
			}
			if ctx3.Err() != nil {
				t.Fatalf("recycled ctx3.Err() = %v, want nil", ctx3.Err())
			}

			// 3. Observing Done() MUST retire ctx3.
			doneCh := ctx3.Done()
			fin3.(rpc.ReusableRequestFinisher).FinishReusable()
			select {
			case <-doneCh:
			default:
				t.Fatalf("observed Done() channel was not closed")
			}
			ctx4, fin4, err := c.TrackInboundRequest(4, time.Second)
			if err != nil {
				t.Fatalf("TrackInboundRequest(4): %v", err)
			}
			if ctx4 == ctx3 {
				t.Fatalf("budgetedInboundContext with observed Done() MUST NOT be recycled")
			}
			if !errors.Is(ctx3.Err(), context.Canceled) {
				t.Fatalf("retired ctx3.Err() = %v, want context.Canceled", ctx3.Err())
			}

			// 4. CancelInbound claiming id MUST retire ctx4.
			c.CancelInbound(4)
			fin4.(rpc.ReusableRequestFinisher).FinishReusable()
			ctx5, fin5, err := c.TrackInboundRequest(5, 5*time.Millisecond)
			if err != nil {
				t.Fatalf("TrackInboundRequest(5): %v", err)
			}
			if ctx5 == ctx4 {
				t.Fatalf("CancelInbound-claimed budgetedInboundContext MUST NOT be recycled")
			}

			// 5. Budget expiry MUST retire ctx5.
			time.Sleep(10 * time.Millisecond)
			synctest.Wait()
			fin5.(rpc.ReusableRequestFinisher).FinishReusable()
			ctx6, fin6, err := c.TrackInboundRequest(6, time.Second)
			if err != nil {
				t.Fatalf("TrackInboundRequest(6): %v", err)
			}
			if ctx6 == ctx5 {
				t.Fatalf("expired budgetedInboundContext MUST NOT be recycled")
			}
			if !errors.Is(ctx5.Err(), context.DeadlineExceeded) {
				t.Fatalf("retired ctx5.Err() = %v, want DeadlineExceeded", ctx5.Err())
			}

			// 6. cancelInboundRequests clears and closes the pool cleanly.
			cancel()
			c.cancelInboundRequests()
			fin6.(rpc.ReusableRequestFinisher).FinishReusable()
			c.inboundMu.Lock()
			poolLen := len(c.budgetCtxPool)
			c.inboundMu.Unlock()
			if poolLen != 0 {
				t.Fatalf("budgetCtxPool len = %d after cancelInboundRequests, want 0", poolLen)
			}
		})
	})

	t.Run("concurrent_stress_under_race", func(t *testing.T) {
		parent, cancel := context.WithCancel(context.Background())
		c := &Conn{ctx: parent}

		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			base := uint64(g * 1000)
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := uint64(1); i <= 100; i++ {
					id := base + i
					budget := 50 * time.Millisecond
					if i%11 == 0 {
						budget = time.Microsecond
					}
					ctx, fin, err := c.TrackInboundRequest(id, budget)
					if err != nil {
						continue
					}
					if i%7 == 0 {
						go c.CancelInbound(id)
					}
					if i%13 == 0 {
						_ = ctx.Done()
					}
					if rf, ok := fin.(rpc.ReusableRequestFinisher); ok && i%5 != 0 {
						rf.FinishReusable()
					} else {
						fin.Finish()
					}
				}
			}()
		}
		wg.Wait()
		cancel()
		c.cancelInboundRequests()
	})
}

func BenchmarkTrackInboundRequestFinishReusable(b *testing.B) {
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &Conn{ctx: parent}
	defer c.cancelInboundRequests()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, fin, err := c.TrackInboundRequest(uint64(i+1), 5*time.Second)
		if err != nil {
			b.Fatal(err)
		}
		fin.(rpc.ReusableRequestFinisher).FinishReusable()
	}
}
