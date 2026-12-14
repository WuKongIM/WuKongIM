package channels

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type optContractLocalTimerParentCtx struct {
	parent     context.Context
	deadline   time.Time
	doneCalled atomic.Bool
	installs   atomic.Int32
	detaches   atomic.Int32
	rejectNext atomic.Bool
	mu         sync.Mutex
	canceled   bool
	notify     func()
}

func (c *optContractLocalTimerParentCtx) Deadline() (time.Time, bool) {
	if c.deadline.IsZero() {
		return time.Time{}, false
	}
	return c.deadline, true
}
func (c *optContractLocalTimerParentCtx) Value(key any) any { return c.parent.Value(key) }
func (c *optContractLocalTimerParentCtx) Err() error {
	c.mu.Lock()
	canceled := c.canceled
	c.mu.Unlock()
	if canceled {
		return context.Canceled
	}
	return c.parent.Err()
}
func (c *optContractLocalTimerParentCtx) Done() <-chan struct{} {
	c.doneCalled.Store(true)
	return c.parent.Done()
}
func (c *optContractLocalTimerParentCtx) InstallLocalTimerNotify(notify func()) (<-chan struct{}, bool, bool) {
	c.installs.Add(1)
	if c.rejectNext.Load() {
		return nil, false, false
	}
	c.mu.Lock()
	if c.canceled || c.parent.Err() != nil {
		c.mu.Unlock()
		return nil, false, true
	}
	c.notify = notify
	c.mu.Unlock()
	return c.parent.Done(), true, false
}
func (c *optContractLocalTimerParentCtx) DetachLocalTimerNotify() {
	c.detaches.Add(1)
	c.mu.Lock()
	c.notify = nil
	c.mu.Unlock()
}
func (c *optContractLocalTimerParentCtx) cancel() {
	c.mu.Lock()
	c.canceled = true
	fn := c.notify
	c.notify = nil
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// TestAppendTimeoutChainedLocalTimerNotifyContract defines all failure modes for
// chaining localTimerCancelNotifyContext in appendTimeoutContext before implementation:
//  1. When parent implements InstallLocalTimerNotify, appendTimeoutContext
//     chains into parent without calling parent.Done() or context.AfterFunc,
//     returning grandparent's Done() channel and achieving 0 B/op on warm install+detach.
//  2. Canceling parent wakes child notify promptly with Err()==context.Canceled
//     and without deadlocking or re-entering parent.mu.
//  3. Canceling grandparent closes the returned parentDone channel.
//  4. Local timeout expiry wakes child notify with Err()==context.DeadlineExceeded
//     and detaches from parent cleanly.
//  5. Rejected parent InstallLocalTimerNotify falls back cleanly to parent.Done().
//  6. Concurrent cancel/expire/detach stress under -race verifies zero ABBA
//     deadlocks and zero late callbacks after DetachLocalTimerNotify returns.
func TestAppendTimeoutChainedLocalTimerNotifyContract(t *testing.T) {
	t.Run("chains_without_parent_done_and_wakes_on_parent_or_grandparent_or_expiry", func(t *testing.T) {
		var pool appendTimeoutPool
		defer pool.close()

		// 1. Parent cancel wakes child notify; parent.Done() never called.
		gpCtx, gpCancel := context.WithCancel(context.Background())
		defer gpCancel()
		parent := &optContractLocalTimerParentCtx{parent: gpCtx, deadline: time.Now().Add(10 * time.Second)}
		child := pool.acquire(parent, 2*time.Second)
		if child == nil {
			t.Fatal("expected child appendTimeoutContext")
		}
		woke := make(chan struct{}, 1)
		parentDone, installed, alreadyDone := child.InstallLocalTimerNotify(func() {
			select {
			case woke <- struct{}{}:
			default:
			}
		})
		if !installed || alreadyDone {
			t.Fatalf("InstallLocalTimerNotify = (%v, %v), want (true, false)", installed, alreadyDone)
		}
		if parent.doneCalled.Load() {
			t.Fatal("appendTimeoutContext called parent.Done() despite parent supporting InstallLocalTimerNotify")
		}
		if parentDone != gpCtx.Done() {
			t.Fatal("expected returned parentDone to equal grandparent Done()")
		}
		parent.cancel()
		select {
		case <-woke:
		case <-time.After(time.Second):
			t.Fatal("parent cancel did not wake child notify")
		}
		if !errors.Is(child.Err(), context.Canceled) {
			t.Fatalf("child.Err() = %v, want context.Canceled", child.Err())
		}
		child.DetachLocalTimerNotify()
		child.cancel()

		// 2. Grandparent cancel closes returned parentDone.
		gpCtx2, gpCancel2 := context.WithCancel(context.Background())
		parent2 := &optContractLocalTimerParentCtx{parent: gpCtx2, deadline: time.Now().Add(10 * time.Second)}
		child2 := pool.acquire(parent2, 2*time.Second)
		pd2, inst2, done2 := child2.InstallLocalTimerNotify(func() {})
		if !inst2 || done2 {
			t.Fatalf("child2 install = (%v, %v)", inst2, done2)
		}
		gpCancel2()
		select {
		case <-pd2:
		case <-time.After(time.Second):
			t.Fatal("grandparent cancel did not close parentDone")
		}
		child2.DetachLocalTimerNotify()
		child2.cancel()
		if parent2.detaches.Load() == 0 {
			t.Fatal("expected DetachLocalTimerNotify to detach from parent")
		}

		// 3. Local timeout expiry wakes notify and detaches from parent.
		parent3 := &optContractLocalTimerParentCtx{parent: context.Background(), deadline: time.Now().Add(10 * time.Second)}
		child3 := pool.acquire(parent3, 15*time.Millisecond)
		woke3 := make(chan struct{}, 1)
		_, inst3, done3 := child3.InstallLocalTimerNotify(func() {
			select {
			case woke3 <- struct{}{}:
			default:
			}
		})
		if !inst3 || done3 {
			t.Fatalf("child3 install = (%v, %v)", inst3, done3)
		}
		select {
		case <-woke3:
		case <-time.After(time.Second):
			t.Fatal("local timeout expiry did not wake notify")
		}
		if !errors.Is(child3.Err(), context.DeadlineExceeded) {
			t.Fatalf("child3.Err() = %v, want DeadlineExceeded", child3.Err())
		}
		child3.DetachLocalTimerNotify()
		child3.cancel()
		if parent3.detaches.Load() == 0 {
			t.Fatal("expected local timeout expiry/detach to detach from parent")
		}

		// 4. Rejected parent InstallLocalTimerNotify falls back to parent.Done().
		parent4 := &optContractLocalTimerParentCtx{parent: context.Background(), deadline: time.Now().Add(10 * time.Second)}
		parent4.rejectNext.Store(true)
		child4 := pool.acquire(parent4, 2*time.Second)
		_, inst4, done4 := child4.InstallLocalTimerNotify(func() {})
		if !inst4 || done4 {
			t.Fatalf("child4 fallback install = (%v, %v)", inst4, done4)
		}
		if !parent4.doneCalled.Load() {
			t.Fatal("expected fallback to parent.Done() when parent rejects InstallLocalTimerNotify")
		}
		child4.DetachLocalTimerNotify()
		child4.cancel()
	})

	t.Run("zero_alloc_install_detach_and_concurrent_race", func(t *testing.T) {
		var pool appendTimeoutPool
		defer pool.close()

		parent := &optContractLocalTimerParentCtx{parent: context.Background(), deadline: time.Now().Add(time.Minute)}
		child := pool.acquire(parent, 10*time.Second)
		defer child.cancel()
		wake := func() {}
		// Warm timer pool.
		_, _, _ = child.InstallLocalTimerNotify(wake)
		child.DetachLocalTimerNotify()
		allocs := testing.AllocsPerRun(100, func() {
			_, inst, done := child.InstallLocalTimerNotify(wake)
			if !inst || done {
				t.Fatalf("unexpected (%v, %v)", inst, done)
			}
			child.DetachLocalTimerNotify()
		})
		if allocs != 0 {
			t.Fatalf("chained InstallLocalTimerNotify+Detach allocs = %.1f, want 0", allocs)
		}

		// Concurrent race between parent.cancel(), child.cancel(), and DetachLocalTimerNotify().
		var wg sync.WaitGroup
		for i := 0; i < 64; i++ {
			p := &optContractLocalTimerParentCtx{parent: context.Background(), deadline: time.Now().Add(time.Second)}
			c := pool.acquire(p, 50*time.Millisecond)
			var detached atomic.Bool
			var late atomic.Bool
			_, inst, _ := c.InstallLocalTimerNotify(func() {
				if detached.Load() {
					late.Store(true)
				}
			})
			if !inst {
				continue
			}
			wg.Add(2)
			go func() {
				defer wg.Done()
				p.cancel()
			}()
			go func() {
				defer wg.Done()
				c.DetachLocalTimerNotify()
				detached.Store(true)
				c.cancel()
			}()
			wg.Wait()
			if late.Load() {
				t.Fatal("notify invoked after DetachLocalTimerNotify returned")
			}
		}
	})
}

func BenchmarkAppendTimeoutChainedLocalTimerNotify(b *testing.B) {
	var pool appendTimeoutPool
	defer pool.close()
	parent := &optContractLocalTimerParentCtx{parent: context.Background(), deadline: time.Now().Add(time.Hour)}
	child := pool.acquire(parent, time.Minute)
	defer child.cancel()
	wake := func() {}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, inst, done := child.InstallLocalTimerNotify(wake)
		if !inst || done {
			b.Fatalf("unexpected (%v, %v)", inst, done)
		}
		child.DetachLocalTimerNotify()
	}
}
