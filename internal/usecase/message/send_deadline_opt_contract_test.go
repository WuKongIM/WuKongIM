package message

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type sendDeadlineKey string

type optContractLocalTimerParent struct {
	parent     context.Context
	deadline   time.Time
	doneCalled atomic.Bool
	installs   atomic.Int32
	detaches   atomic.Int32
	mu         sync.Mutex
	canceled   bool
	notify     func()
}

func (c *optContractLocalTimerParent) Deadline() (time.Time, bool) {
	if c.deadline.IsZero() {
		return time.Time{}, false
	}
	return c.deadline, true
}
func (c *optContractLocalTimerParent) Value(key any) any { return c.parent.Value(key) }
func (c *optContractLocalTimerParent) Err() error {
	c.mu.Lock()
	canceled := c.canceled
	c.mu.Unlock()
	if canceled {
		return context.Canceled
	}
	return c.parent.Err()
}
func (c *optContractLocalTimerParent) Done() <-chan struct{} {
	c.doneCalled.Store(true)
	return c.parent.Done()
}
func (c *optContractLocalTimerParent) InstallLocalTimerNotify(notify func()) (<-chan struct{}, bool, bool) {
	c.installs.Add(1)
	c.mu.Lock()
	if c.canceled || c.parent.Err() != nil {
		c.mu.Unlock()
		return nil, false, true
	}
	c.notify = notify
	c.mu.Unlock()
	return c.parent.Done(), true, false
}
func (c *optContractLocalTimerParent) DetachLocalTimerNotify() {
	c.detaches.Add(1)
	c.mu.Lock()
	c.notify = nil
	c.mu.Unlock()
}
func (c *optContractLocalTimerParent) cancel() {
	c.mu.Lock()
	c.canceled = true
	fn := c.notify
	c.notify = nil
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// TestSendDeadlineContextOptContract defines all failure modes for the pooled-timer
// sendDeadlineContext replacing context.WithDeadline in message.App before
// implementation:
//  1. Preserves exact context.Context semantics: Deadline(), Value(), lazy Done(),
//     Err() (nil -> Canceled / DeadlineExceeded / parent error).
//  2. Implements InstallLocalTimerNotify/DetachLocalTimerNotify and
//     InstallCancelNotify/DetachCancelNotify without allocating Done() or
//     context.AfterFunc on the hot path; chains cleanly when parent also
//     supports InstallLocalTimerNotify.
//  3. App.bindSendBatchItemDeadlineCtx avoids wrapping when item.Deadline is zero
//     or not earlier than parent.Deadline(), and returns *sendDeadlineContext
//     directly without allocating a context.CancelFunc closure.
//  4. Bounded timer pool works cleanly inside testing/synctest bubbles (no
//     cross-bubble leaks) and under concurrent -race cancel/expire/detach stress.
func TestSendDeadlineContextOptContract(t *testing.T) {
	t.Run("semantics_and_notify_hooks_under_synctest", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var pool sendDeadlinePool
			defer pool.close()

			// Value and Deadline propagation.
			base := context.WithValue(context.Background(), sendDeadlineKey("k"), "v")
			dl := time.Now().Add(50 * time.Millisecond)
			ctx := pool.acquire(base, dl)
			if gotD, ok := ctx.Deadline(); !ok || !gotD.Equal(dl) {
				t.Fatalf("Deadline() = (%v, %v), want (%v, true)", gotD, ok, dl)
			}
			if ctx.Value(sendDeadlineKey("k")) != "v" {
				t.Fatalf("Value(k) = %v, want v", ctx.Value(sendDeadlineKey("k")))
			}
			if ctx.Err() != nil {
				t.Fatalf("initial Err() = %v, want nil", ctx.Err())
			}

			// InstallLocalTimerNotify wakes on timer expiry without allocating Done().
			woke := make(chan struct{}, 1)
			parentDone, installed, alreadyDone := ctx.InstallLocalTimerNotify(func() {
				select {
				case woke <- struct{}{}:
				default:
				}
			})
			if !installed || alreadyDone || parentDone != nil {
				t.Fatalf("InstallLocalTimerNotify = (%v, %v, %v), want (nil, true, false)", parentDone, installed, alreadyDone)
			}
			time.Sleep(50 * time.Millisecond)
			synctest.Wait()
			select {
			case <-woke:
			default:
				t.Fatal("timer expiry did not invoke InstallLocalTimerNotify callback")
			}
			if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
				t.Fatalf("expired Err() = %v, want DeadlineExceeded", ctx.Err())
			}
			ctx.DetachLocalTimerNotify()
			ctx.cancel()

			// Explicit cancel before expiry recycles timer cleanly and reports context.Canceled.
			ctx2 := pool.acquire(context.Background(), time.Now().Add(time.Minute))
			_, inst2, done2 := ctx2.InstallLocalTimerNotify(func() {})
			if !inst2 || done2 {
				t.Fatalf("ctx2 install = (%v, %v)", inst2, done2)
			}
			ctx2.DetachLocalTimerNotify()
			ctx2.cancel()
			if !errors.Is(ctx2.Err(), context.Canceled) {
				t.Fatalf("canceled Err() = %v, want Canceled", ctx2.Err())
			}
			pool.mu.Lock()
			pooledCount := len(pool.timers)
			pool.mu.Unlock()
			if pooledCount == 0 || pooledCount > maxSendDeadlineTimers {
				t.Fatalf("pooled timers = %d, want 1..%d", pooledCount, maxSendDeadlineTimers)
			}

			// Parent cancellation via InstallCancelNotify wakes without calling Done().
			pCtx, pCancel := context.WithCancel(context.Background())
			ctx3 := pool.acquire(pCtx, time.Now().Add(time.Minute))
			woke3 := make(chan struct{}, 1)
			inst3, done3 := ctx3.InstallCancelNotify(func() {
				select {
				case woke3 <- struct{}{}:
				default:
				}
			})
			if !inst3 || done3 {
				t.Fatalf("ctx3 InstallCancelNotify = (%v, %v)", inst3, done3)
			}
			pCancel()
			synctest.Wait()
			select {
			case <-woke3:
			default:
				t.Fatal("parent cancel did not wake InstallCancelNotify")
			}
			if !errors.Is(ctx3.Err(), context.Canceled) {
				t.Fatalf("parent-canceled Err() = %v, want Canceled", ctx3.Err())
			}
			ctx3.DetachCancelNotify()
			ctx3.cancel()

			// Lazy Done() closes on cancel and on expiry.
			ctx4 := pool.acquire(context.Background(), time.Now().Add(20*time.Millisecond))
			doneCh4 := ctx4.Done()
			time.Sleep(20 * time.Millisecond)
			synctest.Wait()
			select {
			case <-doneCh4:
			default:
				t.Fatal("lazy Done() did not close on expiry")
			}
			if !errors.Is(ctx4.Err(), context.DeadlineExceeded) {
				t.Fatalf("ctx4.Err() = %v, want DeadlineExceeded", ctx4.Err())
			}
			ctx4.cancel()

			// Chained parent supporting InstallLocalTimerNotify never calls parent.Done().
			gpCtx, gpCancel := context.WithCancel(context.Background())
			defer gpCancel()
			chainParent := &optContractLocalTimerParent{parent: gpCtx, deadline: time.Now().Add(time.Hour)}
			ctx5 := pool.acquire(chainParent, time.Now().Add(time.Minute))
			pd5, inst5, done5 := ctx5.InstallLocalTimerNotify(func() {})
			if !inst5 || done5 || pd5 != gpCtx.Done() {
				t.Fatalf("chained install = (%v, %v, %v)", pd5, inst5, done5)
			}
			if chainParent.doneCalled.Load() {
				t.Fatal("sendDeadlineContext called parent.Done() on localTimer parent")
			}
			ctx5.DetachLocalTimerNotify()
			ctx5.cancel()
			if chainParent.detaches.Load() == 0 {
				t.Fatal("expected detach from chained localTimer parent")
			}
		})
	})

	t.Run("bind_and_concurrent_race_safety", func(t *testing.T) {
		app := New(Options{})

		// Zero deadline or parent deadline already earlier -> nil *sendDeadlineContext (no wrap).
		noDLItem, dc0 := app.bindSendBatchItemDeadlineCtx(SendBatchItem{Context: context.Background()})
		if dc0 != nil || noDLItem.Context != context.Background() {
			t.Fatalf("expected nil deadlineCtx for zero deadline, got %v", dc0)
		}
		earlierParent, earlierCancel := context.WithDeadline(context.Background(), time.Now().Add(10*time.Second))
		defer earlierCancel()
		_, dc1 := app.bindSendBatchItemDeadlineCtx(SendBatchItem{
			Context:  earlierParent,
			Deadline: time.Now().Add(30 * time.Second),
		})
		if dc1 != nil {
			t.Fatal("expected nil deadlineCtx when parent deadline is already earlier")
		}

		// Tighter deadline wraps with *sendDeadlineContext implementing InstallLocalTimerNotify.
		wrapped, dc2 := app.bindSendBatchItemDeadlineCtx(SendBatchItem{
			Context:  earlierParent,
			Deadline: time.Now().Add(2 * time.Second),
		})
		if dc2 == nil {
			t.Fatal("expected non-nil *sendDeadlineContext for tighter deadline")
		}
		type localTimerIface interface {
			InstallLocalTimerNotify(func()) (<-chan struct{}, bool, bool)
			DetachLocalTimerNotify()
		}
		if _, ok := wrapped.Context.(localTimerIface); !ok {
			t.Fatalf("wrapped context %T does not implement InstallLocalTimerNotify", wrapped.Context)
		}
		dc2.cancel()

		// Concurrent race between parent cancel, timer expiry, detach, and cancel.
		var wg sync.WaitGroup
		for i := 0; i < 64; i++ {
			pCtx, pCancel := context.WithCancel(context.Background())
			item, dc := app.bindSendBatchItemDeadlineCtx(SendBatchItem{
				Context:  pCtx,
				Deadline: time.Now().Add(5 * time.Millisecond),
			})
			_ = item
			var detached atomic.Bool
			var late atomic.Bool
			_, inst, _ := dc.InstallLocalTimerNotify(func() {
				if detached.Load() {
					late.Store(true)
				}
			})
			if !inst {
				pCancel()
				dc.cancel()
				continue
			}
			wg.Add(2)
			go func() {
				defer wg.Done()
				pCancel()
			}()
			go func() {
				defer wg.Done()
				dc.DetachLocalTimerNotify()
				detached.Store(true)
				dc.cancel()
			}()
			wg.Wait()
			if late.Load() {
				t.Fatal("notify fired after DetachLocalTimerNotify returned")
			}
		}
	})
}

func BenchmarkSendDeadlineAcquireNotifyCancel(b *testing.B) {
	var pool sendDeadlinePool
	defer pool.close()
	parent, parentCancel := context.WithCancel(context.Background())
	defer parentCancel()
	deadline := time.Now().Add(time.Hour)
	wake := func() {}
	// Warm timer pool.
	warm := pool.acquire(parent, deadline)
	_, _, _ = warm.InstallLocalTimerNotify(wake)
	warm.DetachLocalTimerNotify()
	warm.cancel()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dc := pool.acquire(parent, deadline)
		_, inst, done := dc.InstallLocalTimerNotify(wake)
		if !inst || done {
			b.Fatalf("unexpected (%v, %v)", inst, done)
		}
		dc.DetachLocalTimerNotify()
		dc.cancel()
	}
}
