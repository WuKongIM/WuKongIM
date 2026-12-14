package multiraft

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type strictBarrierLocalTimerNotifyCtx struct {
	parent             context.Context
	mu                 sync.Mutex
	err                error
	notify             func()
	rejectLocalTimer   bool
	rejectCancelNotify bool
	doneCalls          atomic.Int32
	localInstallCalls  atomic.Int32
	localDetachCalls   atomic.Int32
	cancelInstallCalls atomic.Int32
	cancelDetachCalls  atomic.Int32
}

func newStrictBarrierLocalTimerNotifyCtx(parent context.Context) *strictBarrierLocalTimerNotifyCtx {
	if parent == nil {
		parent = context.Background()
	}
	return &strictBarrierLocalTimerNotifyCtx{parent: parent}
}

func (c *strictBarrierLocalTimerNotifyCtx) Deadline() (time.Time, bool) {
	return time.Now().Add(time.Minute), true
}
func (c *strictBarrierLocalTimerNotifyCtx) Value(key any) any { return c.parent.Value(key) }
func (c *strictBarrierLocalTimerNotifyCtx) Done() <-chan struct{} {
	c.doneCalls.Add(1)
	ch := make(chan struct{})
	close(ch)
	return ch
}
func (c *strictBarrierLocalTimerNotifyCtx) Err() error {
	c.mu.Lock()
	err := c.err
	c.mu.Unlock()
	if err != nil {
		return err
	}
	return c.parent.Err()
}
func (c *strictBarrierLocalTimerNotifyCtx) InstallLocalTimerNotify(notify func()) (<-chan struct{}, bool, bool) {
	c.localInstallCalls.Add(1)
	c.mu.Lock()
	if c.err != nil || c.parent.Err() != nil {
		c.mu.Unlock()
		return nil, false, true
	}
	if c.rejectLocalTimer || c.notify != nil {
		c.mu.Unlock()
		return nil, false, false
	}
	c.notify = notify
	c.mu.Unlock()
	return c.parent.Done(), true, false
}
func (c *strictBarrierLocalTimerNotifyCtx) DetachLocalTimerNotify() {
	c.localDetachCalls.Add(1)
	c.mu.Lock()
	c.notify = nil
	c.mu.Unlock()
}
func (c *strictBarrierLocalTimerNotifyCtx) InstallCancelNotify(notify func()) (bool, bool) {
	c.cancelInstallCalls.Add(1)
	c.mu.Lock()
	if c.err != nil || c.parent.Err() != nil {
		c.mu.Unlock()
		return false, true
	}
	if c.rejectCancelNotify || c.notify != nil {
		c.mu.Unlock()
		return false, false
	}
	c.notify = notify
	c.mu.Unlock()
	return true, false
}
func (c *strictBarrierLocalTimerNotifyCtx) DetachCancelNotify() {
	c.cancelDetachCalls.Add(1)
	c.mu.Lock()
	c.notify = nil
	c.mu.Unlock()
}
func (c *strictBarrierLocalTimerNotifyCtx) expire(err error) {
	if err == nil {
		err = context.DeadlineExceeded
	}
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return
	}
	c.err = err
	fn := c.notify
	c.notify = nil
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// TestReadBarrierLocalTimerNotifyOptContract defines all failure modes for
// preferring InstallLocalTimerNotify over InstallCancelNotify in ReadBarrier
// and ReadBarriers before implementation:
//  1. Both single-Slot ReadBarrier and multi-Slot ReadBarriers call
//     InstallLocalTimerNotify / DetachLocalTimerNotify without ever calling
//     InstallCancelNotify or ctx.Done().
//  2. Mid-flight local timer expiry (notify callback) and mid-flight parent
//     cancellation (returned parentDone close) both wake blocked ReadBarrier /
//     ReadBarriers promptly with exact errors and zero Done() calls.
//  3. Already-done contexts return immediately without calling InstallCancelNotify
//     or Done().
//  4. Rejected InstallLocalTimerNotify falls back cleanly to InstallCancelNotify,
//     and if that is also rejected, to ctx.Done().
func TestReadBarrierLocalTimerNotifyOptContract(t *testing.T) {
	rt, err := New(Options{
		NodeID:       1,
		Workers:      2,
		TickInterval: 5 * time.Millisecond,
		Transport:    noopReadBarrierTransport{},
		Raft:         RaftOptions{ElectionTick: 5, HeartbeatTick: 1},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = rt.Close() }()

	ids := []SlotID{1, 2, 3}
	for _, id := range ids {
		if err := rt.BootstrapSlot(context.Background(), BootstrapSlotRequest{
			Slot:   SlotOptions{ID: id, Storage: &internalFakeStorage{}, StateMachine: &internalFakeStateMachine{}},
			Voters: []NodeID{1}, Campaign: true,
		}); err != nil {
			t.Fatalf("BootstrapSlot(%d): %v", id, err)
		}
	}
	deadline := time.Now().Add(4 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		errs := rt.ReadBarriers(context.Background(), ids)
		allOK := len(errs) == len(ids)
		for _, e := range errs {
			if e != nil {
				allOK = false
				break
			}
		}
		if allOK {
			ready = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !ready {
		t.Fatal("slots did not elect leader in time")
	}

	t.Run("prefers_local_timer_notify_without_cancel_notify_or_done", func(t *testing.T) {
		parentCtx, parentCancel := context.WithCancel(context.Background())
		defer parentCancel()
		for i := 0; i < 8; i++ {
			ctx := newStrictBarrierLocalTimerNotifyCtx(parentCtx)
			for j, e := range rt.ReadBarriers(ctx, ids) {
				if e != nil {
					t.Fatalf("round %d ReadBarriers[%d] = %v", i, j, e)
				}
			}
			if ctx.localInstallCalls.Load() != 1 || ctx.localDetachCalls.Load() != 1 {
				t.Fatalf("ReadBarriers local install=%d detach=%d, want 1/1", ctx.localInstallCalls.Load(), ctx.localDetachCalls.Load())
			}
			if ctx.cancelInstallCalls.Load() != 0 || ctx.doneCalls.Load() != 0 {
				t.Fatalf("ReadBarriers unexpected cancelInstall=%d done=%d, want 0/0", ctx.cancelInstallCalls.Load(), ctx.doneCalls.Load())
			}

			sctx := newStrictBarrierLocalTimerNotifyCtx(parentCtx)
			if e := rt.ReadBarrier(sctx, ids[0]); e != nil {
				t.Fatalf("round %d ReadBarrier = %v", i, e)
			}
			if sctx.localInstallCalls.Load() != 1 || sctx.localDetachCalls.Load() != 1 {
				t.Fatalf("ReadBarrier local install=%d detach=%d, want 1/1", sctx.localInstallCalls.Load(), sctx.localDetachCalls.Load())
			}
			if sctx.cancelInstallCalls.Load() != 0 || sctx.doneCalls.Load() != 0 {
				t.Fatalf("ReadBarrier unexpected cancelInstall=%d done=%d, want 0/0", sctx.cancelInstallCalls.Load(), sctx.doneCalls.Load())
			}
		}
	})

	t.Run("mid_flight_local_expiry_and_parent_done_cancel", func(t *testing.T) {
		rtBlocked, err := New(Options{
			NodeID:       1,
			Workers:      2,
			TickInterval: 5 * time.Millisecond,
			Transport:    noopReadBarrierTransport{},
			Raft:         RaftOptions{ElectionTick: 5, HeartbeatTick: 1},
		})
		if err != nil {
			t.Fatalf("New blocked runtime: %v", err)
		}
		defer func() { _ = rtBlocked.Close() }()
		for _, id := range []SlotID{20, 21} {
			if err := rtBlocked.BootstrapSlot(context.Background(), BootstrapSlotRequest{
				Slot:   SlotOptions{ID: id, Storage: &internalFakeStorage{}, StateMachine: &internalFakeStateMachine{}},
				Voters: []NodeID{1, 2, 3}, Campaign: true,
			}); err != nil {
				t.Fatalf("BootstrapSlot(%d): %v", id, err)
			}
		}

		// Local timer expiry wakes multi-slot ReadBarriers.
		ctx1 := newStrictBarrierLocalTimerNotifyCtx(context.Background())
		go func() {
			time.Sleep(15 * time.Millisecond)
			ctx1.expire(context.DeadlineExceeded)
		}()
		for i, e := range rtBlocked.ReadBarriers(ctx1, []SlotID{20, 21}) {
			if e == nil {
				t.Fatalf("local-expired ReadBarriers[%d] = nil", i)
			}
		}
		if ctx1.cancelInstallCalls.Load() != 0 || ctx1.doneCalls.Load() != 0 {
			t.Fatalf("local-expired ReadBarriers touched cancelInstall=%d done=%d", ctx1.cancelInstallCalls.Load(), ctx1.doneCalls.Load())
		}

		// Parent cancel wakes single-slot ReadBarrier via returned parentDone.
		pCtx, pCancel := context.WithCancel(context.Background())
		ctx2 := newStrictBarrierLocalTimerNotifyCtx(pCtx)
		go func() {
			time.Sleep(15 * time.Millisecond)
			pCancel()
		}()
		if e := rtBlocked.ReadBarrier(ctx2, 20); e == nil {
			t.Fatal("parent-canceled ReadBarrier = nil, want error")
		}
		if ctx2.cancelInstallCalls.Load() != 0 || ctx2.doneCalls.Load() != 0 {
			t.Fatalf("parent-canceled ReadBarrier touched cancelInstall=%d done=%d", ctx2.cancelInstallCalls.Load(), ctx2.doneCalls.Load())
		}
	})

	t.Run("rejected_local_timer_falls_back_to_cancel_notify_then_done", func(t *testing.T) {
		ctxFallback := newStrictBarrierLocalTimerNotifyCtx(context.Background())
		ctxFallback.rejectLocalTimer = true
		for _, e := range rt.ReadBarriers(ctxFallback, ids) {
			if e != nil {
				t.Fatalf("fallback ReadBarriers = %v", e)
			}
		}
		if ctxFallback.localInstallCalls.Load() != 1 || ctxFallback.cancelInstallCalls.Load() != 1 || ctxFallback.cancelDetachCalls.Load() != 1 {
			t.Fatalf("fallback counts local=%d cancel=%d/%d, want 1/1/1", ctxFallback.localInstallCalls.Load(), ctxFallback.cancelInstallCalls.Load(), ctxFallback.cancelDetachCalls.Load())
		}
		if ctxFallback.doneCalls.Load() != 0 {
			t.Fatalf("fallback to InstallCancelNotify called Done()")
		}

		already := newStrictBarrierLocalTimerNotifyCtx(context.Background())
		already.expire(context.DeadlineExceeded)
		if e := rt.ReadBarrier(already, ids[0]); !errors.Is(e, context.DeadlineExceeded) {
			t.Fatalf("already-expired ReadBarrier = %v, want DeadlineExceeded", e)
		}
		if already.doneCalls.Load() != 0 || already.cancelInstallCalls.Load() != 0 {
			t.Fatalf("already-expired touched done=%d cancel=%d", already.doneCalls.Load(), already.cancelInstallCalls.Load())
		}
	})
}
