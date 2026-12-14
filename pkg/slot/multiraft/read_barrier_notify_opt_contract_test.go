package multiraft

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type strictBarrierCancelNotifyCtx struct {
	mu           sync.Mutex
	err          error
	notify       func()
	doneCalls    atomic.Int32
	installCalls atomic.Int32
	detachCalls  atomic.Int32
}

func newStrictBarrierCancelNotifyCtx() *strictBarrierCancelNotifyCtx {
	return &strictBarrierCancelNotifyCtx{}
}

func (c *strictBarrierCancelNotifyCtx) Deadline() (time.Time, bool) { return time.Time{}, false }
func (c *strictBarrierCancelNotifyCtx) Value(any) any               { return nil }
func (c *strictBarrierCancelNotifyCtx) Done() <-chan struct{} {
	c.doneCalls.Add(1)
	ch := make(chan struct{})
	close(ch)
	return ch
}
func (c *strictBarrierCancelNotifyCtx) Err() error {
	c.mu.Lock()
	err := c.err
	c.mu.Unlock()
	return err
}
func (c *strictBarrierCancelNotifyCtx) InstallCancelNotify(notify func()) (bool, bool) {
	c.installCalls.Add(1)
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return false, true
	}
	if c.notify != nil {
		c.mu.Unlock()
		return false, false
	}
	c.notify = notify
	c.mu.Unlock()
	return true, false
}
func (c *strictBarrierCancelNotifyCtx) DetachCancelNotify() {
	c.detachCalls.Add(1)
	c.mu.Lock()
	c.notify = nil
	c.mu.Unlock()
}
func (c *strictBarrierCancelNotifyCtx) cancel(err error) {
	if err == nil {
		err = context.Canceled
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

type rejectBarrierCancelNotifyCtx struct {
	context.Context
	installCalls atomic.Int32
}

func (c *rejectBarrierCancelNotifyCtx) InstallCancelNotify(func()) (bool, bool) {
	c.installCalls.Add(1)
	return false, false
}

func (c *rejectBarrierCancelNotifyCtx) DetachCancelNotify() {}

// TestReadBarrierCancelNotifyOptContract verifies that both single-Slot
// ReadBarrier and multi-Slot ReadBarriers use InstallCancelNotify /
// DetachCancelNotify without calling ctx.Done() on normal, already-canceled,
// and mid-flight canceled paths, fall back cleanly to Done() when rejected,
// and never leak stale cancel signals across recycled readBarrierRequest /
// readBarrierBatch instances.
func TestReadBarrierCancelNotifyOptContract(t *testing.T) {
	rt, err := New(Options{
		NodeID:       1,
		Workers:      2,
		TickInterval: 5 * time.Millisecond,
		Transport:    noopReadBarrierTransport{},
		Raft: RaftOptions{
			ElectionTick:  5,
			HeartbeatTick: 1,
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = rt.Close() }()

	ids := []SlotID{1, 2, 3, 4}
	for _, id := range ids {
		if err := rt.BootstrapSlot(context.Background(), BootstrapSlotRequest{
			Slot: SlotOptions{
				ID:           id,
				Storage:      &internalFakeStorage{},
				StateMachine: &internalFakeStateMachine{},
			},
			Voters:   []NodeID{1},
			Campaign: true,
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

	t.Run("multi_slot_and_single_slot_zero_done_calls", func(t *testing.T) {
		for round := 0; round < 16; round++ {
			ctx := newStrictBarrierCancelNotifyCtx()
			errs := rt.ReadBarriers(ctx, ids)
			for i, e := range errs {
				if e != nil {
					t.Fatalf("round %d ReadBarriers[%d] = %v", round, i, e)
				}
			}
			if ctx.doneCalls.Load() != 0 {
				t.Fatalf("round %d ReadBarriers called Done() %d times, want 0", round, ctx.doneCalls.Load())
			}
			if ctx.installCalls.Load() != 1 || ctx.detachCalls.Load() != 1 {
				t.Fatalf("round %d ReadBarriers install=%d detach=%d, want 1/1", round, ctx.installCalls.Load(), ctx.detachCalls.Load())
			}

			sctx := newStrictBarrierCancelNotifyCtx()
			if e := rt.ReadBarrier(sctx, ids[0]); e != nil {
				t.Fatalf("round %d ReadBarrier = %v", round, e)
			}
			if sctx.doneCalls.Load() != 0 {
				t.Fatalf("round %d ReadBarrier called Done() %d times, want 0", round, sctx.doneCalls.Load())
			}
			if sctx.installCalls.Load() != 1 || sctx.detachCalls.Load() != 1 {
				t.Fatalf("round %d ReadBarrier install=%d detach=%d, want 1/1", round, sctx.installCalls.Load(), sctx.detachCalls.Load())
			}
		}
	})

	t.Run("already_canceled_and_rejected_fallback", func(t *testing.T) {
		already := newStrictBarrierCancelNotifyCtx()
		already.cancel(context.DeadlineExceeded)
		for i, e := range rt.ReadBarriers(already, ids) {
			if !errors.Is(e, context.DeadlineExceeded) {
				t.Fatalf("already-canceled ReadBarriers[%d] = %v, want DeadlineExceeded", i, e)
			}
		}
		if already.doneCalls.Load() != 0 {
			t.Fatalf("already-canceled ReadBarriers called Done()")
		}
		if e := rt.ReadBarrier(already, ids[0]); !errors.Is(e, context.DeadlineExceeded) {
			t.Fatalf("already-canceled ReadBarrier = %v, want DeadlineExceeded", e)
		}
		if already.doneCalls.Load() != 0 {
			t.Fatalf("already-canceled ReadBarrier called Done()")
		}

		// Rejected InstallCancelNotify falls back to Done() and succeeds on live context.
		rej := &rejectBarrierCancelNotifyCtx{Context: context.Background()}
		for i, e := range rt.ReadBarriers(rej, ids) {
			if e != nil {
				t.Fatalf("rejected fallback ReadBarriers[%d] = %v", i, e)
			}
		}
		if rej.installCalls.Load() != 1 {
			t.Fatalf("expected 1 InstallCancelNotify probe, got %d", rej.installCalls.Load())
		}
	})

	t.Run("mid_flight_cancel_and_post_cancel_recycle_safety", func(t *testing.T) {
		// Create a multi-node cluster with a paused peer so ReadBarriers stays in-flight
		// until canceled via InstallCancelNotify without touching Done().
		rtBlocked, err := New(Options{
			NodeID:       1,
			Workers:      2,
			TickInterval: 5 * time.Millisecond,
			Transport:    noopReadBarrierTransport{},
			Raft: RaftOptions{
				ElectionTick:  5,
				HeartbeatTick: 1,
			},
		})
		if err != nil {
			t.Fatalf("New blocked runtime: %v", err)
		}
		defer func() { _ = rtBlocked.Close() }()
		for _, id := range []SlotID{10, 11} {
			if err := rtBlocked.BootstrapSlot(context.Background(), BootstrapSlotRequest{
				Slot: SlotOptions{
					ID:           id,
					Storage:      &internalFakeStorage{},
					StateMachine: &internalFakeStateMachine{},
				},
				Voters:   []NodeID{1, 2, 3}, // quorum unavailable -> barrier waits
				Campaign: true,
			}); err != nil {
				t.Fatalf("BootstrapSlot(%d): %v", id, err)
			}
		}
		ctx := newStrictBarrierCancelNotifyCtx()
		go func() {
			time.Sleep(15 * time.Millisecond)
			ctx.cancel(context.Canceled)
		}()
		errs := rtBlocked.ReadBarriers(ctx, []SlotID{10, 11})
		for i, e := range errs {
			if e == nil {
				t.Fatalf("blocked ReadBarriers[%d] = nil, want cancel/not_leader error", i)
			}
		}
		if ctx.doneCalls.Load() != 0 {
			t.Fatalf("mid-flight canceled ReadBarriers called Done() %d times, want 0", ctx.doneCalls.Load())
		}

		// Subsequent healthy barriers on rt must not observe any stale cancel wake.
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 20; i++ {
					c := newStrictBarrierCancelNotifyCtx()
					for _, e := range rt.ReadBarriers(c, ids) {
						if e != nil {
							t.Errorf("concurrent ReadBarriers error: %v", e)
						}
					}
					if c.doneCalls.Load() != 0 {
						t.Errorf("concurrent ReadBarriers called Done()")
					}
				}
			}()
		}
		wg.Wait()
	})
}
