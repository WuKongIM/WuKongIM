package delivery

import (
	"context"
	"testing"
	"time"
)

// TestPlanDeadlineContextRecycleOptContract defines all failure modes for
// safely recycling clean planDeadlineContext instances in planDeadlinePool via
// release() before implementation:
//  1. Steady-state acquire -> InstallLocalTimerNotifyToken -> Detach -> release
//     reuses pooled contexts with 0 allocs/op.
//  2. Direct cancel() NEVER recycles the context so callers retaining it after
//     cancel() observe stable Canceled Err().
//  3. Any context whose Done() was observed, or that timed out/canceled before
//     release(), or that still has active notify tokens, MUST retire instead of
//     recycling.
//  4. pool.drain() clears pooled contexts and stops all pooled timers cleanly.
func TestPlanDeadlineContextRecycleOptContract(t *testing.T) {
	var pool planDeadlinePool
	defer pool.drain()

	parent := context.Background()
	wake := func() {}

	// Warm one clean cycle.
	dc := pool.acquire(parent, time.Second)
	_, tok, inst, already := dc.InstallLocalTimerNotifyToken(wake)
	if !inst || already || tok == 0 {
		t.Fatalf("warm install = (%d, %v, %v)", tok, inst, already)
	}
	dc.DetachLocalTimerNotifyToken(tok)
	dc.release()

	// 1. Steady-state recycling allocates 0 objects/op.
	allocs := testing.AllocsPerRun(100, func() {
		c := pool.acquire(parent, time.Second)
		_, token, ok, done := c.InstallLocalTimerNotifyToken(wake)
		if !ok || done {
			t.Fatalf("unexpected (%v, %v)", ok, done)
		}
		c.DetachLocalTimerNotifyToken(token)
		c.release()
	})
	if allocs != 0 {
		t.Fatalf("steady-state planDeadline acquire+token+detach+release allocs = %.1f, want 0", allocs)
	}

	// 2. Direct cancel() never recycles.
	direct := pool.acquire(parent, time.Second)
	direct.cancel()
	if direct.Err() != context.Canceled {
		t.Fatalf("direct.Err() = %v, want Canceled", direct.Err())
	}
	other := pool.acquire(parent, time.Second)
	if other == direct {
		t.Fatal("direct cancel() recycled planDeadlineContext")
	}
	other.release()

	// 3. Done()-observed context retires on release().
	obs := pool.acquire(parent, time.Second)
	ch := obs.Done()
	obs.release()
	select {
	case <-ch:
	default:
		t.Fatal("Done() channel not closed on release()")
	}
	afterObs := pool.acquire(parent, time.Second)
	if afterObs == obs {
		t.Fatal("Done()-observed planDeadlineContext was recycled")
	}
	afterObs.release()

	// 4. Context with active notify token at release() retires instead of recycling.
	leakedTok := pool.acquire(parent, time.Second)
	_, _, ok, _ := leakedTok.InstallLocalTimerNotifyToken(wake)
	if !ok {
		t.Fatal("failed to install notify token")
	}
	leakedTok.release()
	afterLeaked := pool.acquire(parent, time.Second)
	if afterLeaked == leakedTok {
		t.Fatal("context with uncleared notify token was recycled")
	}
	afterLeaked.release()

	// 4b. Context whose parent is already canceled at release() must retire even
	// if Err() was never queried on the child before release().
	cParent, cCancel := context.WithCancel(context.Background())
	canceledParentCtx := pool.acquire(cParent, time.Second)
	cCancel()
	canceledParentCtx.release()
	afterCanceledParent := pool.acquire(parent, time.Second)
	if afterCanceledParent == canceledParentCtx {
		t.Fatal("context with canceled parent was recycled")
	}
	afterCanceledParent.release()

	// 4c. releaseIfClean() retires when markClean() was not called (error/panic
	// path) and recycles with 0 allocs/op when markClean() was called.
	unclean := pool.acquire(parent, time.Second)
	unclean.releaseIfClean()
	if unclean.Err() != context.Canceled {
		t.Fatalf("unclean.Err() = %v, want Canceled", unclean.Err())
	}
	afterUnclean := pool.acquire(parent, time.Second)
	if afterUnclean == unclean {
		t.Fatal("unclean context was recycled by releaseIfClean()")
	}
	afterUnclean.markClean()
	afterUnclean.releaseIfClean()

	cleanAllocs := testing.AllocsPerRun(100, func() {
		c := pool.acquire(parent, time.Second)
		_, token, ok, done := c.InstallLocalTimerNotifyToken(wake)
		if !ok || done {
			t.Fatalf("unexpected (%v, %v)", ok, done)
		}
		c.DetachLocalTimerNotifyToken(token)
		c.markClean()
		c.releaseIfClean()
	})
	if cleanAllocs != 0 {
		t.Fatalf("markClean+releaseIfClean steady-state allocs = %.1f, want 0", cleanAllocs)
	}

	// 5. drain() drops pooled contexts cleanly.
	pool.drain()
	pool.mu.Lock()
	remCtxs := len(pool.ctxs)
	remTimers := len(pool.timers)
	pool.mu.Unlock()
	if remCtxs != 0 || remTimers != 0 {
		t.Fatalf("after drain(): ctxs=%d timers=%d, want 0, 0", remCtxs, remTimers)
	}
}
