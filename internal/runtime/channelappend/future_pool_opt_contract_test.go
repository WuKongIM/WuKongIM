package channelappend

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type strictFutureLocalTimerCtx struct {
	parent           context.Context
	mu               sync.Mutex
	err              error
	notify           func()
	rejectLocalTimer bool
	doneCalls        atomic.Int32
	localInstalls    atomic.Int32
	localDetaches    atomic.Int32
	cancelInstalls   atomic.Int32
}

func newStrictFutureLocalTimerCtx(parent context.Context) *strictFutureLocalTimerCtx {
	if parent == nil {
		parent = context.Background()
	}
	return &strictFutureLocalTimerCtx{parent: parent}
}

func (c *strictFutureLocalTimerCtx) Deadline() (time.Time, bool) {
	return time.Now().Add(time.Minute), true
}
func (c *strictFutureLocalTimerCtx) Value(key any) any { return c.parent.Value(key) }
func (c *strictFutureLocalTimerCtx) Err() error {
	c.mu.Lock()
	err := c.err
	c.mu.Unlock()
	if err != nil {
		return err
	}
	return c.parent.Err()
}
func (c *strictFutureLocalTimerCtx) Done() <-chan struct{} {
	c.doneCalls.Add(1)
	ch := make(chan struct{})
	close(ch)
	return ch
}
func (c *strictFutureLocalTimerCtx) InstallLocalTimerNotify(notify func()) (<-chan struct{}, bool, bool) {
	c.localInstalls.Add(1)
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
func (c *strictFutureLocalTimerCtx) DetachLocalTimerNotify() {
	c.localDetaches.Add(1)
	c.mu.Lock()
	c.notify = nil
	c.mu.Unlock()
}
func (c *strictFutureLocalTimerCtx) InstallCancelNotify(notify func()) (bool, bool) {
	c.cancelInstalls.Add(1)
	return false, false
}
func (c *strictFutureLocalTimerCtx) DetachCancelNotify() {}
func (c *strictFutureLocalTimerCtx) expire(err error) {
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

// TestSingleFuturePoolAndLocalTimerNotifyOptContract defines all failure modes
// for single-item Future pooling, 3-party refcounting (writer + caller +
// postCommitReservation), lazy Wait() retirement, and WaitOne local-timer
// notification before implementation:
//  1. acquireSingleFuture + completeItem + WaitOne + Release() recycles *Future
//     with 0 B/op steady-state allocations (under !raceEnabled) and zero stale state.
//  2. All 6 terminal orderings of (writer finish, caller Release, postCommit
//     claimPostCommitReservationRelease) keep Future alive until the 3rd owner
//     drops its ref, then recycle cleanly without premature reuse or leak.
//  3. WaitOne prefers InstallLocalTimerNotify over InstallCancelNotify and
//     ctx.Done(), waking promptly on both local expiry and parentDone cancel.
//  4. Calling Wait(ctx) lazily allocates done and permanently retires the Future
//     from singleFuturePool; calling Release() twice or on unpooled newFuture is
//     an idempotent no-op.
//  5. Concurrent -race stress through acquireSingleFuture + post-commit
//     reservations + early timeout + concurrent WaitOne verifies zero data races.
func TestSingleFuturePoolAndLocalTimerNotifyOptContract(t *testing.T) {
	t.Run("three_party_refcount_all_six_orderings", func(t *testing.T) {
		// Actions: 0=finish(writer), 1=Release(caller), 2=postCommitRelease
		perms := [][3]int{
			{0, 1, 2}, {0, 2, 1},
			{1, 0, 2}, {1, 2, 0},
			{2, 0, 1}, {2, 1, 0},
		}
		for _, perm := range perms {
			f := acquireSingleFuture()
			if !f.pooled || f.refs.Load() != 2 {
				t.Fatalf("acquired pooled=%v refs=%d, want true/2", f.pooled, f.refs.Load())
			}
			if !f.acquirePostCommitReservation(0) {
				t.Fatal("acquirePostCommitReservation(0) failed")
			}
			if f.refs.Load() != 3 {
				t.Fatalf("after postCommit acquire refs=%d, want 3", f.refs.Load())
			}
			for stepIdx, act := range perm {
				switch act {
				case 0:
					f.completeItem(0, SendBatchItemResult{Result: SendResult{MessageID: 99, MessageSeq: 7}})
				case 1:
					f.Release()
					// Idempotent double Release must not underflow refs.
					f.Release()
				case 2:
					if !f.claimPostCommitReservationRelease(0) {
						t.Fatalf("perm %v step %d: first claimPostCommitReservationRelease returned false", perm, stepIdx)
					}
					// Idempotent double claim must return false and not underflow.
					if f.claimPostCommitReservationRelease(0) {
						t.Fatalf("perm %v step %d: second claimPostCommitReservationRelease returned true", perm, stepIdx)
					}
				}
				if stepIdx < 2 && f.refs.Load() <= 0 {
					t.Fatalf("perm %v step %d: premature recycle with refs=%d", perm, stepIdx, f.refs.Load())
				}
			}
		}
	})

	t.Run("waitone_prefers_local_timer_and_lazy_wait_retires", func(t *testing.T) {
		// Normal WaitOne with InstallLocalTimerNotify -> 0 InstallCancelNotify, 0 Done().
		f := acquireSingleFuture()
		ctx := newStrictFutureLocalTimerCtx(context.Background())
		go func() {
			time.Sleep(5 * time.Millisecond)
			f.completeItem(0, SendBatchItemResult{Result: SendResult{MessageID: 123, MessageSeq: 4}})
		}()
		res, err := f.WaitOne(ctx)
		if err != nil || res.Result.MessageID != 123 || res.Result.MessageSeq != 4 {
			t.Fatalf("WaitOne = (%+v, %v), want msgID=123 seq=4", res, err)
		}
		if ctx.localInstalls.Load() != 1 || ctx.localDetaches.Load() != 1 {
			t.Fatalf("local install=%d detach=%d, want 1/1", ctx.localInstalls.Load(), ctx.localDetaches.Load())
		}
		if ctx.cancelInstalls.Load() != 0 || ctx.doneCalls.Load() != 0 {
			t.Fatalf("unexpected cancelInstalls=%d doneCalls=%d", ctx.cancelInstalls.Load(), ctx.doneCalls.Load())
		}
		f.Release()

		// Local expiry wakes WaitOne promptly; caller releases before late writer completion.
		fExp := acquireSingleFuture()
		ctxExp := newStrictFutureLocalTimerCtx(context.Background())
		go func() {
			time.Sleep(10 * time.Millisecond)
			ctxExp.expire(context.DeadlineExceeded)
		}()
		_, err = fExp.WaitOne(ctxExp)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expired WaitOne err = %v, want DeadlineExceeded", err)
		}
		if ctxExp.doneCalls.Load() != 0 || ctxExp.cancelInstalls.Load() != 0 {
			t.Fatalf("expired WaitOne touched done=%d cancel=%d", ctxExp.doneCalls.Load(), ctxExp.cancelInstalls.Load())
		}
		fExp.Release()
		// Late writer completion must remain safe and drop the final ref cleanly.
		fExp.completeItem(0, SendBatchItemResult{Result: SendResult{MessageID: 456}})

		// Parent cancel wakes WaitOne via returned parentDone.
		fPar := acquireSingleFuture()
		pCtx, pCancel := context.WithCancel(context.Background())
		ctxPar := newStrictFutureLocalTimerCtx(pCtx)
		go func() {
			time.Sleep(10 * time.Millisecond)
			pCancel()
		}()
		_, err = fPar.WaitOne(ctxPar)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("parent-canceled WaitOne err = %v, want Canceled", err)
		}
		fPar.Release()
		fPar.completeItem(0, SendBatchItemResult{})

		// Calling Wait(ctx) on a pooled Future lazily allocates done and marks retired.
		fWait := acquireSingleFuture()
		go func() {
			time.Sleep(5 * time.Millisecond)
			fWait.completeItem(0, SendBatchItemResult{Result: SendResult{MessageID: 789}})
		}()
		results, err := fWait.Wait(context.Background())
		if err != nil || len(results) != 1 || results[0].Result.MessageID != 789 {
			t.Fatalf("Wait = (%+v, %v), want msgID=789", results, err)
		}
		if !fWait.retired.Load() {
			t.Fatal("Wait() did not mark pooled Future as retired")
		}
		fWait.Release()

		// Unpooled Future Release is a safe no-op.
		unpooled := newFuture(2)
		unpooled.Release()
	})

	t.Run("zero_alloc_roundtrip_and_concurrent_race_stress", func(t *testing.T) {
		warm := acquireSingleFuture()
		warm.completeItem(0, SendBatchItemResult{Result: SendResult{MessageID: 1}})
		_, _ = warm.WaitOne(context.Background())
		warm.Release()

		if !raceEnabled {
			allocs := testing.AllocsPerRun(100, func() {
				f := acquireSingleFuture()
				f.completeItem(0, SendBatchItemResult{Result: SendResult{MessageID: 7, MessageSeq: 1}})
				res, err := f.WaitOne(context.Background())
				if err != nil || res.Result.MessageID != 7 {
					t.Fatalf("unexpected (%+v, %v)", res, err)
				}
				f.Release()
			})
			if allocs != 0 {
				t.Fatalf("singleFuturePool steady-state roundtrip allocs = %.1f, want 0", allocs)
			}
		}

		// Concurrent -race stress with async completion + post-commit reservation + multiple WaitOne callers.
		var wg sync.WaitGroup
		for g := 0; g < 16; g++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for iter := 0; iter < 50; iter++ {
					f := acquireSingleFuture()
					f.acquirePostCommitReservation(0)
					wantID := uint64(id*1000 + iter + 1)
					var inner sync.WaitGroup
					inner.Add(3)
					go func() {
						defer inner.Done()
						f.completeItem(0, SendBatchItemResult{Result: SendResult{MessageID: wantID}})
					}()
					go func() {
						defer inner.Done()
						f.claimPostCommitReservationRelease(0)
					}()
					go func() {
						defer inner.Done()
						res, err := f.WaitOne(context.Background())
						if err != nil || res.Result.MessageID != wantID {
							t.Errorf("concurrent WaitOne got (%+v, %v), want %d", res, err, wantID)
						}
					}()
					res, err := f.WaitOne(context.Background())
					if err != nil || res.Result.MessageID != wantID {
						t.Errorf("caller WaitOne got (%+v, %v), want %d", res, err, wantID)
					}
					inner.Wait()
					f.Release()
				}
			}(g)
		}
		wg.Wait()
	})
}

func BenchmarkChannelAppendSingleFutureRoundTrip(b *testing.B) {
	warm := acquireSingleFuture()
	warm.completeItem(0, SendBatchItemResult{Result: SendResult{MessageID: 1}})
	_, _ = warm.WaitOne(context.Background())
	warm.Release()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f := acquireSingleFuture()
		f.acquirePostCommitReservation(0)
		f.completeItem(0, SendBatchItemResult{Result: SendResult{MessageID: 7, MessageSeq: 1}})
		res, err := f.WaitOne(context.Background())
		if err != nil || res.Result.MessageID != 7 {
			b.Fatalf("unexpected (%+v, %v)", res, err)
		}
		f.claimPostCommitReservationRelease(0)
		f.Release()
	}
}
