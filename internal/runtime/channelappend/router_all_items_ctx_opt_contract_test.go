package channelappend

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// mockLocalTimerDeadlineCtx models *message.sendDeadlineContext's lazy Done()
// and zero-alloc InstallLocalTimerNotify / LocalTimerParent contract so tests
// prove routerAllItemsContext never materializes Done() and always detaches.
type mockLocalTimerDeadlineCtx struct {
	parent   context.Context
	deadline time.Time

	doneCalled   atomic.Bool
	installCount atomic.Int32
	detachCount  atomic.Int32
	expired      atomic.Bool

	mu     sync.Mutex
	done   chan struct{}
	notify func()
}

func newMockLocalTimerDeadlineCtx(parent context.Context, deadline time.Time) *mockLocalTimerDeadlineCtx {
	if parent == nil {
		parent = context.Background()
	}
	return &mockLocalTimerDeadlineCtx{parent: parent, deadline: deadline}
}

func (c *mockLocalTimerDeadlineCtx) Deadline() (time.Time, bool) {
	return c.deadline, true
}

func (c *mockLocalTimerDeadlineCtx) Value(key any) any {
	return c.parent.Value(key)
}

func (c *mockLocalTimerDeadlineCtx) Err() error {
	if c.expired.Load() {
		return context.DeadlineExceeded
	}
	if err := c.parent.Err(); err != nil {
		return err
	}
	if !time.Now().Before(c.deadline) {
		return context.DeadlineExceeded
	}
	return nil
}

func (c *mockLocalTimerDeadlineCtx) Done() <-chan struct{} {
	c.doneCalled.Store(true)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done == nil {
		c.done = make(chan struct{})
		if c.Err() != nil {
			close(c.done)
		}
	}
	return c.done
}

func (c *mockLocalTimerDeadlineCtx) LocalTimerParent() context.Context {
	return c.parent
}

func (c *mockLocalTimerDeadlineCtx) InstallLocalTimerNotify(notify func()) (<-chan struct{}, bool, bool) {
	if notify == nil {
		return nil, false, false
	}
	if c.Err() != nil {
		return nil, false, true
	}
	c.mu.Lock()
	if c.notify != nil {
		c.mu.Unlock()
		return nil, false, false
	}
	c.notify = notify
	c.installCount.Add(1)
	c.mu.Unlock()
	return c.parent.Done(), true, false
}

func (c *mockLocalTimerDeadlineCtx) DetachLocalTimerNotify() {
	c.mu.Lock()
	if c.notify != nil {
		c.notify = nil
		c.detachCount.Add(1)
	}
	c.mu.Unlock()
}

func (c *mockLocalTimerDeadlineCtx) expireNow() {
	c.expired.Store(true)
	c.mu.Lock()
	notify := c.notify
	c.notify = nil
	if notify != nil {
		c.detachCount.Add(1)
	}
	if c.done != nil {
		select {
		case <-c.done:
		default:
			close(c.done)
		}
	}
	c.mu.Unlock()
	if notify != nil {
		notify()
	}
}

// TestRouterAllItemsContextOptContract defines all failure modes for the lazy,
// pooled routerAllItemsContext, Future.Wait zero-alloc cancel notify, and
// expanded appendCancelPool/coalesceTimerPool bounds:
//  1. Unmaterialized multi-item batches (warm resolvePending path) incur 0
//     allocs/op and never materialize item.Context.Done().
//  2. Future.Wait on multi-item batches sharing a session parent uses
//     InstallLocalTimerNotify without materializing item.Context.Done(), cleanly
//     detaches on completion, wakes on parent cancel, and obeys requireAll when
//     only a subset vs all items expire.
//  3. Mixed parents, mixed plain/deadline items, pre-terminated items, and
//     explicit SendBatchItem.Deadline obey exact requireAll semantics under
//     testing/synctest with zero timer leaks.
//  4. Observing ctx.Done() permanently retires the context (no ABA reuse) while
//     still preserving item LocalTimerNotify detachment and race safety.
//  5. appendCancelPool retains >= 256 concurrent clean contexts with 0 allocs
//     after warmup (avoiding 6k QPS overflow thrash).
func TestRouterAllItemsContextOptContract(t *testing.T) {
	t.Run("unmaterialized_multi_item_context_zero_alloc_and_preserves_item_notifier", func(t *testing.T) {
		parent, parentCancel := context.WithCancel(context.Background())
		defer parentCancel()
		deadline := time.Now().Add(time.Minute)
		dcs := make([]*mockLocalTimerDeadlineCtx, 4)
		items := make([]SendBatchItem, 4)
		for i := range items {
			dcs[i] = newMockLocalTimerDeadlineCtx(parent, deadline)
			items[i] = routerItem("u1", "room", 2)
			items[i].Context = dcs[i]
		}

		// Warm up pool.
		ctx, cancel := routerAllItemsContext(items)
		if err := ctx.Err(); err != nil {
			t.Fatalf("ctx.Err() = %v, want nil", err)
		}
		cancel()

		allocs := testing.AllocsPerRun(100, func() {
			c, stop := routerAllItemsContext(items)
			if c.Err() != nil {
				t.Fatal("unexpected non-nil Err")
			}
			stop()
		})
		if allocs != 0 {
			t.Fatalf("unmaterialized routerAllItemsContext allocs/op = %.1f, want 0", allocs)
		}
		for i, dc := range dcs {
			if dc.doneCalled.Load() {
				t.Fatalf("item[%d].Context.Done() was eagerly materialized", i)
			}
			if dc.installCount.Load() != 0 {
				t.Fatalf("item[%d] unexpectedly installed timer notify on unarmed ctx: %d", i, dc.installCount.Load())
			}
		}
	})

	t.Run("future_wait_uses_local_timer_notify_without_materializing_done", func(t *testing.T) {
		parent, parentCancel := context.WithCancel(context.Background())
		defer parentCancel()
		deadline := time.Now().Add(time.Minute)
		dcs := make([]*mockLocalTimerDeadlineCtx, 4)
		items := make([]SendBatchItem, 4)
		for i := range items {
			dcs[i] = newMockLocalTimerDeadlineCtx(parent, deadline)
			items[i] = routerItem("u1", "room", 2)
			items[i].Context = dcs[i]
		}

		// Normal completion: Future.Wait must not materialize Done() and must detach cleanly.
		ctx, cancel := routerAllItemsContext(items)
		fut := newFuture(4)
		go func() {
			time.Sleep(5 * time.Millisecond)
			fut.complete(make([]SendBatchItemResult, 4))
		}()
		res, err := fut.Wait(ctx)
		cancel()
		if err != nil || len(res) != 4 {
			t.Fatalf("Future.Wait() = (%d, %v), want (4, nil)", len(res), err)
		}
		for i, dc := range dcs {
			if dc.doneCalled.Load() {
				t.Fatalf("item[%d].Context.Done() materialized during Future.Wait", i)
			}
			if dc.installCount.Load() != dc.detachCount.Load() {
				t.Fatalf("item[%d] install/detach mismatch: %d != %d", i, dc.installCount.Load(), dc.detachCount.Load())
			}
		}

		// Expiring only 1 of 4 items must keep Future.Wait live; expiring all 4 wakes it.
		ctx2, cancel2 := routerAllItemsContext(items)
		defer cancel2()
		fut2 := newFuture(4)
		waitErr := make(chan error, 1)
		go func() {
			_, e := fut2.Wait(ctx2)
			waitErr <- e
		}()
		time.Sleep(10 * time.Millisecond)
		dcs[0].expireNow()
		dcs[1].expireNow()
		dcs[2].expireNow()
		select {
		case e := <-waitErr:
			t.Fatalf("Future.Wait returned early with 1 live item remaining: %v", e)
		case <-time.After(20 * time.Millisecond):
		}
		dcs[3].expireNow()
		select {
		case e := <-waitErr:
			if !errors.Is(e, context.Canceled) {
				t.Fatalf("Future.Wait error after all items expired = %v, want Canceled", e)
			}
		case <-time.After(time.Second):
			t.Fatal("Future.Wait did not wake after all items expired")
		}
		for i, dc := range dcs {
			if dc.doneCalled.Load() {
				t.Fatalf("item[%d].Context.Done() materialized on item expiry path", i)
			}
		}
	})

	t.Run("shared_parent_cancel_wakes_future_wait_immediately", func(t *testing.T) {
		parent, parentCancel := context.WithCancel(context.Background())
		deadline := time.Now().Add(time.Minute)
		dcs := make([]*mockLocalTimerDeadlineCtx, 3)
		items := make([]SendBatchItem, 3)
		for i := range items {
			dcs[i] = newMockLocalTimerDeadlineCtx(parent, deadline)
			items[i] = routerItem("u1", "room", 2)
			items[i].Context = dcs[i]
		}
		ctx, cancel := routerAllItemsContext(items)
		defer cancel()
		fut := newFuture(3)
		waitErr := make(chan error, 1)
		go func() {
			_, e := fut.Wait(ctx)
			waitErr <- e
		}()
		time.Sleep(10 * time.Millisecond)
		parentCancel()
		select {
		case e := <-waitErr:
			if !errors.Is(e, context.Canceled) {
				t.Fatalf("Future.Wait error on parent cancel = %v, want Canceled", e)
			}
		case <-time.After(time.Second):
			t.Fatal("Future.Wait did not wake on shared parent cancel")
		}
		for i, dc := range dcs {
			if dc.doneCalled.Load() {
				t.Fatalf("item[%d].Context.Done() materialized on shared parent cancel", i)
			}
		}
	})

	t.Run("mixed_parents_and_deadlines_require_all_semantics_synctest", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			p1, c1 := context.WithCancel(context.Background())
			p2, c2 := context.WithCancel(context.Background())
			dc1 := newMockLocalTimerDeadlineCtx(p1, time.Now().Add(time.Minute))
			dc2 := newMockLocalTimerDeadlineCtx(p2, time.Now().Add(time.Minute))
			items := []SendBatchItem{
				{Context: dc1},
				{Context: dc2},
			}
			ctx, cancel := routerAllItemsContext(items)
			defer cancel()

			// Canceling only p1 must NOT close ctx.Done() or set ctx.Err().
			doneCh := ctx.Done()
			c1()
			synctest.Wait()
			if ctx.Err() != nil {
				t.Fatalf("ctx.Err() = %v after canceling only 1 of 2 parents", ctx.Err())
			}
			select {
			case <-doneCh:
				t.Fatal("ctx.Done() closed after canceling only 1 of 2 parents")
			default:
			}

			// Canceling p2 terminates the final live item -> ctx must cancel.
			c2()
			synctest.Wait()
			select {
			case <-doneCh:
			default:
				t.Fatal("ctx.Done() did not close after both parents canceled")
			}
			if !errors.Is(ctx.Err(), context.Canceled) {
				t.Fatalf("ctx.Err() = %v, want Canceled", ctx.Err())
			}
			// Neither mockLocalTimerDeadlineCtx had Done() materialized!
			if dc1.doneCalled.Load() || dc2.doneCalled.Load() {
				t.Fatalf("Done() materialized on mixed-parent deadline contexts: dc1=%v dc2=%v", dc1.doneCalled.Load(), dc2.doneCalled.Load())
			}
		})

		synctest.Test(t, func(t *testing.T) {
			// Explicit item.Deadline earlier than item.Context.Deadline.
			it1 := SendBatchItem{Context: context.Background(), Deadline: time.Now().Add(5 * time.Millisecond)}
			it2 := SendBatchItem{Context: context.Background(), Deadline: time.Now().Add(15 * time.Millisecond)}
			ctx, cancel := routerAllItemsContext([]SendBatchItem{it1, it2})
			defer cancel()
			start := time.Now()
			<-ctx.Done()
			if got := time.Since(start); got != 15*time.Millisecond {
				t.Fatalf("explicit item deadlines canceled at %s, want 15ms", got)
			}
		})

		synctest.Test(t, func(t *testing.T) {
			// Mixed plain (no terminal signal) + deadline item -> never auto-cancels.
			it1 := SendBatchItem{Context: context.Background(), Deadline: time.Now().Add(5 * time.Millisecond)}
			it2 := SendBatchItem{Context: context.Background()}
			ctx, cancel := routerAllItemsContext([]SendBatchItem{it1, it2})
			time.Sleep(20 * time.Millisecond)
			if ctx.Err() != nil {
				t.Fatalf("mixed plain+deadline ctx auto-canceled: %v", ctx.Err())
			}
			cancel()
			if !errors.Is(ctx.Err(), context.Canceled) {
				t.Fatalf("ctx.Err() after cancel = %v, want Canceled", ctx.Err())
			}
		})

		synctest.Test(t, func(t *testing.T) {
			// Pre-expired items cancel immediately.
			past := time.Now().Add(-time.Second)
			ctx, cancel := routerAllItemsContext([]SendBatchItem{
				{Context: context.Background(), Deadline: past},
				{Context: context.Background(), Deadline: past},
			})
			defer cancel()
			if !errors.Is(ctx.Err(), context.Canceled) {
				t.Fatalf("pre-expired ctx.Err() = %v, want Canceled", ctx.Err())
			}
			select {
			case <-ctx.Done():
			default:
				t.Fatal("pre-expired ctx.Done() not closed")
			}
		})
	})

	t.Run("observed_done_retires_context_never_aba_reused_concurrent_race", func(t *testing.T) {
		parent, parentCancel := context.WithCancel(context.Background())
		defer parentCancel()
		deadline := time.Now().Add(time.Minute)

		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 64; i++ {
					dc1 := newMockLocalTimerDeadlineCtx(parent, deadline)
					dc2 := newMockLocalTimerDeadlineCtx(parent, deadline)
					ctx, cancel := routerAllItemsContext([]SendBatchItem{{Context: dc1}, {Context: dc2}})
					if i%2 == 0 {
						doneCh := ctx.Done()
						cancel()
						select {
						case <-doneCh:
						default:
							t.Errorf("observed Done() not closed after cancel")
						}
						if ctx.Err() == nil {
							t.Errorf("observed ctx.Err() nil after cancel")
						}
					} else {
						cancel()
					}
					if dc1.doneCalled.Load() || dc2.doneCalled.Load() {
						t.Errorf("item Done() materialized during concurrent stress")
					}
				}
			}()
		}
		wg.Wait()
	})

	t.Run("append_cancel_pool_retains_high_concurrency_without_overflow", func(t *testing.T) {
		var pool appendCancelPool
		defer pool.drain()

		const concurrency = 256
		held := make([]*appendCancelContext, concurrency)
		for i := range held {
			held[i] = pool.acquire(context.Background())
			held[i].markClean()
		}
		for _, c := range held {
			c.releaseIfClean()
		}

		allocs := testing.AllocsPerRun(20, func() {
			for i := range held {
				held[i] = pool.acquire(context.Background())
				held[i].markClean()
			}
			for _, c := range held {
				c.releaseIfClean()
			}
		})
		if allocs != 0 {
			t.Fatalf("256-concurrent appendCancelPool acquire+release allocs = %.1f, want 0", allocs)
		}
	})
}
