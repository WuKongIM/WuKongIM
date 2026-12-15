package channels

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type optContractCancelNotifyParentCtx struct {
	context.Context
	mu         sync.Mutex
	notify     func()
	canceled   atomic.Bool
	doneCalls  atomic.Int32
	installCnt atomic.Int32
	detachCnt  atomic.Int32
	reject     bool
}

func (c *optContractCancelNotifyParentCtx) Err() error {
	if c.canceled.Load() {
		return context.Canceled
	}
	return c.Context.Err()
}

func (c *optContractCancelNotifyParentCtx) Done() <-chan struct{} {
	c.doneCalls.Add(1)
	return c.Context.Done()
}

func (c *optContractCancelNotifyParentCtx) InstallCancelNotify(notify func()) (bool, bool) {
	c.installCnt.Add(1)
	if c.canceled.Load() {
		return false, true
	}
	if c.reject {
		return false, false
	}
	c.mu.Lock()
	if c.canceled.Load() {
		c.mu.Unlock()
		return false, true
	}
	c.notify = notify
	c.mu.Unlock()
	return true, false
}

func (c *optContractCancelNotifyParentCtx) DetachCancelNotify() {
	c.detachCnt.Add(1)
	c.mu.Lock()
	c.notify = nil
	c.mu.Unlock()
}

func (c *optContractCancelNotifyParentCtx) triggerCancel() {
	c.canceled.Store(true)
	c.mu.Lock()
	fn := c.notify
	c.notify = nil
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// TestAppendTimeoutCancelNotifyChainAndRecycleOptContract defines all failure
// modes for chaining appendTimeoutContext into InstallCancelNotify parents and
// safely recycling clean appendTimeoutContext instances via release():
//  1. When parent implements InstallCancelNotify (like serviceExecContext),
//     InstallLocalTimerNotify chains into parent.InstallCancelNotify without
//     calling parent.Done(), returns nil parentDone, propagates parent cancel
//     immediately, and detaches cleanly on DetachLocalTimerNotify.
//  2. Rejected parent InstallCancelNotify falls back cleanly to parent.Done().
//  3. Clean acquire -> InstallLocalTimerNotify -> DetachLocalTimerNotify ->
//     release recycles both timer and context with 0 allocs/op.
//  4. Any context whose Done() was observed, or whose cancel() was called
//     directly (not release()), or that expired/canceled before release() MUST
//     retire instead of recycling.
func TestAppendTimeoutCancelNotifyChainAndRecycleOptContract(t *testing.T) {
	var pool appendTimeoutPool
	defer pool.close()

	t.Run("chains_into_InstallCancelNotify_without_parent_Done", func(t *testing.T) {
		parent := &optContractCancelNotifyParentCtx{Context: context.Background()}
		tc := pool.acquire(parent, time.Second)
		if tc == nil {
			t.Fatal("acquire returned nil")
		}
		var woke atomic.Int32
		pDone, installed, alreadyDone := tc.InstallLocalTimerNotify(func() { woke.Add(1) })
		if !installed || alreadyDone {
			t.Fatalf("InstallLocalTimerNotify = (%v, %v), want (true, false)", installed, alreadyDone)
		}
		if pDone != nil {
			t.Fatal("expected nil parentDone when chained via InstallCancelNotify")
		}
		if parent.doneCalls.Load() != 0 {
			t.Fatalf("parent.Done() called %d times, want 0", parent.doneCalls.Load())
		}
		parent.triggerCancel()
		if woke.Load() != 1 {
			t.Fatalf("wake count = %d, want 1", woke.Load())
		}
		if tc.Err() != context.Canceled {
			t.Fatalf("tc.Err() = %v, want context.Canceled", tc.Err())
		}
		tc.DetachLocalTimerNotify()
		tc.release()

		// Normal non-canceled detach must invoke parent.DetachCancelNotify cleanly.
		parent2 := &optContractCancelNotifyParentCtx{Context: context.Background()}
		tc2 := pool.acquire(parent2, time.Second)
		pDone2, inst2, done2 := tc2.InstallLocalTimerNotify(func() {})
		if !inst2 || done2 || pDone2 != nil {
			t.Fatalf("tc2 InstallLocalTimerNotify = (%v, %v, %v)", pDone2, inst2, done2)
		}
		tc2.DetachLocalTimerNotify()
		if parent2.detachCnt.Load() != 1 {
			t.Fatalf("parent2.DetachCancelNotify count = %d, want 1", parent2.detachCnt.Load())
		}
		tc2.release()
	})

	t.Run("rejected_InstallCancelNotify_falls_back_to_parent_Done", func(t *testing.T) {
		base, baseCancel := context.WithCancel(context.Background())
		defer baseCancel()
		parent := &optContractCancelNotifyParentCtx{Context: base, reject: true}
		tc := pool.acquire(parent, time.Second)
		pDone, installed, alreadyDone := tc.InstallLocalTimerNotify(func() {})
		if !installed || alreadyDone {
			t.Fatalf("InstallLocalTimerNotify = (%v, %v), want (true, false)", installed, alreadyDone)
		}
		if pDone == nil || parent.doneCalls.Load() != 1 {
			t.Fatalf("expected fallback to parent.Done(), got pDone=%v doneCalls=%d", pDone, parent.doneCalls.Load())
		}
		tc.DetachLocalTimerNotify()
		tc.release()
	})

	t.Run("steady_state_release_recycles_with_zero_allocs_and_retires_on_Done", func(t *testing.T) {
		parent := &optContractCancelNotifyParentCtx{Context: context.Background()}
		wake := func() {}
		// Warm pool with one clean cycle.
		tc := pool.acquire(parent, time.Second)
		_, inst, done := tc.InstallLocalTimerNotify(wake)
		if !inst || done {
			t.Fatalf("warm install = (%v, %v)", inst, done)
		}
		tc.DetachLocalTimerNotify()
		tc.release()

		allocs := testing.AllocsPerRun(100, func() {
			c := pool.acquire(parent, time.Second)
			_, ok, already := c.InstallLocalTimerNotify(wake)
			if !ok || already {
				t.Fatalf("unexpected (%v, %v)", ok, already)
			}
			c.DetachLocalTimerNotify()
			c.release()
		})
		if allocs != 0 {
			t.Fatalf("steady-state appendTimeout acquire+chain+detach+release allocs = %.1f, want 0", allocs)
		}

		// Direct cancel() must NOT recycle; retained context keeps Err() == Canceled.
		direct := pool.acquire(parent, time.Second)
		direct.cancel()
		if direct.Err() != context.Canceled {
			t.Fatalf("direct.Err() = %v, want Canceled", direct.Err())
		}
		next := pool.acquire(parent, time.Second)
		if next == direct {
			t.Fatal("direct cancel() recycled context")
		}
		next.release()

		// Context whose Done() was observed must retire even on release().
		observed := pool.acquire(parent, time.Second)
		ch := observed.Done()
		observed.release()
		select {
		case <-ch:
		default:
			t.Fatal("observed Done() channel was not closed on release()")
		}
		after := pool.acquire(parent, time.Second)
		if after == observed {
			t.Fatal("Done()-observed context was recycled")
		}
		after.release()

		// Context whose parent is already canceled at release() must retire even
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

		// releaseIfClean() retires when markClean() was not called (error/panic
		// path), and recycles with 0 allocs/op when markClean() was called.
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
			tc := pool.acquire(parent, time.Second)
			tc.markClean()
			tc.releaseIfClean()
		})
		if cleanAllocs != 0 {
			t.Fatalf("markClean+releaseIfClean steady-state allocs = %.1f, want 0", cleanAllocs)
		}
	})
}
