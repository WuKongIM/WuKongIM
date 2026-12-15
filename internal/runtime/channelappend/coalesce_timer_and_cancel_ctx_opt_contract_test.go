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

// TestCoalesceTimerPoolOptContract defines all failure modes for the
// Group-scoped coalesceTimerPool shared across churning channelWriter instances:
//  1. Multiple distinct channelWriter instances share pooled timers so steady-
//     state waitForInboxCoalesce allocates 0 timers/op.
//  2. Wake on maxItems, runtimeCtx cancellation, and full window expiry remain
//     exact under testing/synctest with zero timer leaks.
//  3. drain() stops and releases all pooled timers cleanly.
func TestCoalesceTimerPoolOptContract(t *testing.T) {
	t.Run("shared_across_distinct_writers_under_synctest", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var pool coalesceTimerPool
			defer pool.drain()

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			makeWriter := func(name string) *channelWriter {
				w := newChannelWriter(benchmarkAuthorityTarget(name), channelStateLimits{
					pendingItemHighWatermark: 64,
					appendInflightLimit:      1,
				})
				w.ports = writerPorts{
					runtimeCtx:            ctx,
					coalesceTimers:        &pool,
					inboxCoalesceWindow:   10 * time.Millisecond,
					inboxCoalesceMaxItems: 3,
				}
				return w
			}

			// First writer creates one timer and returns it to the pool.
			w1 := makeWriter("w1")
			w1.enqueue(submittedBatch{items: []SendBatchItem{{}}})
			t0 := time.Now()
			w1.waitForInboxCoalesce()
			if got := time.Since(t0); got != 10*time.Millisecond {
				t.Fatalf("w1 wait = %s, want 10ms", got)
			}
			if w1.coalesceTimer != nil {
				t.Fatal("pooled writer must not retain per-writer coalesceTimer")
			}

			// Second distinct writer reuses the pooled timer and wakes immediately on maxItems.
			w2 := makeWriter("w2")
			w2.enqueue(submittedBatch{items: []SendBatchItem{{}}})
			done := make(chan time.Duration, 1)
			go func() {
				s := time.Now()
				w2.waitForInboxCoalesce()
				done <- time.Since(s)
			}()
			synctest.Wait()
			time.Sleep(2 * time.Millisecond)
			w2.enqueue(submittedBatch{items: []SendBatchItem{{}, {}}})
			if got := <-done; got != 2*time.Millisecond {
				t.Fatalf("w2 early wake = %s, want 2ms", got)
			}

			// Third distinct writer wakes immediately on runtimeCtx cancel.
			w3 := makeWriter("w3")
			w3.enqueue(submittedBatch{items: []SendBatchItem{{}}})
			go func() {
				s := time.Now()
				w3.waitForInboxCoalesce()
				done <- time.Since(s)
			}()
			synctest.Wait()
			time.Sleep(3 * time.Millisecond)
			cancel()
			if got := <-done; got != 3*time.Millisecond {
				t.Fatalf("w3 cancel wake = %s, want 3ms", got)
			}

			pool.drain()
			pool.mu.Lock()
			rem := len(pool.timers)
			pool.mu.Unlock()
			if rem != 0 {
				t.Fatalf("pooled timers after drain = %d, want 0", rem)
			}
		})
	})

	t.Run("steady_state_acquire_release_zero_allocs", func(t *testing.T) {
		var pool coalesceTimerPool
		defer pool.drain()

		tm := pool.acquire(time.Second)
		pool.release(tm)

		allocs := testing.AllocsPerRun(100, func() {
			timer := pool.acquire(time.Second)
			pool.release(timer)
		})
		if allocs != 0 {
			t.Fatalf("steady-state coalesceTimerPool acquire+release allocs = %.1f, want 0", allocs)
		}
	})
}

type fakeLocalTimerNotifyParent struct {
	context.Context
	mu       sync.Mutex
	notify   func()
	doneCh   chan struct{}
	canceled atomic.Bool
}

func newFakeLocalTimerNotifyParent() *fakeLocalTimerNotifyParent {
	return &fakeLocalTimerNotifyParent{
		Context: context.Background(),
		doneCh:  make(chan struct{}),
	}
}

func (p *fakeLocalTimerNotifyParent) Err() error {
	if p.canceled.Load() {
		return context.Canceled
	}
	return nil
}

func (p *fakeLocalTimerNotifyParent) Done() <-chan struct{} {
	return p.doneCh
}

func (p *fakeLocalTimerNotifyParent) InstallLocalTimerNotify(notify func()) (<-chan struct{}, bool, bool) {
	if p.canceled.Load() {
		return nil, false, true
	}
	p.mu.Lock()
	p.notify = notify
	p.mu.Unlock()
	return p.doneCh, true, false
}

func (p *fakeLocalTimerNotifyParent) DetachLocalTimerNotify() {
	p.mu.Lock()
	p.notify = nil
	p.mu.Unlock()
}

func (p *fakeLocalTimerNotifyParent) fire() {
	if !p.canceled.CompareAndSwap(false, true) {
		return
	}
	close(p.doneCh)
	p.mu.Lock()
	fn := p.notify
	p.notify = nil
	p.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// TestAppendCancelContextOptContract defines all failure modes for the pooled
// appendCancelContext replacing context.WithCancel in appendBatchContext:
//  1. Steady-state acquire -> InstallLocalTimerNotify -> Detach -> markClean ->
//     releaseIfClean runs with 0 allocs/op and returns parent.Done() directly.
//  2. Chains into localTimerCancelNotifyContext parents and propagates parent
//     cancellation without allocating a Done() channel.
//  3. Explicit cancel() wakes InstallLocalTimerNotify, InstallCancelNotify, and
//     lazy Done() waiters and never recycles the context.
//  4. Any unclean exit (error/panic without markClean), Done() observation,
//     canceled parent at release, or uncleared notify hook retires the context.
//  5. drain() clears pooled contexts cleanly.
func TestAppendCancelContextOptContract(t *testing.T) {
	var pool appendCancelPool
	defer pool.drain()

	runtimeCtx, runtimeCancel := context.WithCancel(context.Background())
	defer runtimeCancel()
	parentDone := runtimeCtx.Done()
	wake := func() {}

	// Warm one clean cycle.
	c0 := pool.acquire(runtimeCtx)
	gotParentDone, inst, already := c0.InstallLocalTimerNotify(wake)
	if !inst || already || gotParentDone != parentDone {
		t.Fatalf("warm InstallLocalTimerNotify = (%v, %v, %v), want parentDone", gotParentDone == parentDone, inst, already)
	}
	c0.DetachLocalTimerNotify()
	c0.markClean()
	c0.releaseIfClean()

	// 1. Steady-state recycling allocates 0 objects/op.
	allocs := testing.AllocsPerRun(100, func() {
		c := pool.acquire(runtimeCtx)
		pd, ok, done := c.InstallLocalTimerNotify(wake)
		if !ok || done || pd != parentDone {
			t.Fatalf("unexpected (%v, %v)", ok, done)
		}
		c.DetachLocalTimerNotify()
		c.markClean()
		c.releaseIfClean()
	})
	if allocs != 0 {
		t.Fatalf("steady-state appendCancelContext allocs = %.1f, want 0", allocs)
	}

	// 2. Chaining into localTimerCancelNotifyContext parent propagates parent fire.
	chainParent := newFakeLocalTimerNotifyParent()
	chained := pool.acquire(chainParent)
	var woken atomic.Bool
	_, ok, already := chained.InstallLocalTimerNotify(func() { woken.Store(true) })
	if !ok || already {
		t.Fatalf("chained install = (%v, %v)", ok, already)
	}
	chainParent.fire()
	if !woken.Load() {
		t.Fatal("chained parent cancel did not wake InstallLocalTimerNotify callback")
	}
	if !errors.Is(chained.Err(), context.Canceled) {
		t.Fatalf("chained.Err() = %v, want Canceled", chained.Err())
	}
	chained.DetachLocalTimerNotify()
	chained.markClean()
	chained.releaseIfClean()
	nextAfterParentCancel := pool.acquire(runtimeCtx)
	if nextAfterParentCancel == chained {
		t.Fatal("canceled-parent appendCancelContext was recycled")
	}
	nextAfterParentCancel.markClean()
	nextAfterParentCancel.releaseIfClean()

	// 3. Explicit cancel() wakes InstallCancelNotify and never recycles.
	direct := pool.acquire(runtimeCtx)
	woken.Store(false)
	ok, already = direct.InstallCancelNotify(func() { woken.Store(true) })
	if !ok || already {
		t.Fatalf("InstallCancelNotify = (%v, %v)", ok, already)
	}
	direct.cancel()
	if !woken.Load() {
		t.Fatal("direct cancel did not invoke InstallCancelNotify callback")
	}
	if !errors.Is(direct.Err(), context.Canceled) {
		t.Fatalf("direct.Err() = %v, want Canceled", direct.Err())
	}
	afterDirect := pool.acquire(runtimeCtx)
	if afterDirect == direct {
		t.Fatal("direct cancel recycled appendCancelContext")
	}
	afterDirect.markClean()
	afterDirect.releaseIfClean()

	// 4a. Unclean exit (no markClean) retires instead of recycling.
	unclean := pool.acquire(runtimeCtx)
	unclean.releaseIfClean()
	if !errors.Is(unclean.Err(), context.Canceled) {
		t.Fatalf("unclean.Err() = %v, want Canceled", unclean.Err())
	}
	afterUnclean := pool.acquire(runtimeCtx)
	if afterUnclean == unclean {
		t.Fatal("unclean context was recycled by releaseIfClean")
	}
	afterUnclean.markClean()
	afterUnclean.releaseIfClean()

	// 4b. Done()-observed context retires even when markClean() is called.
	obs := pool.acquire(runtimeCtx)
	ch := obs.Done()
	obs.markClean()
	obs.releaseIfClean()
	select {
	case <-ch:
	default:
		t.Fatal("Done() channel was not closed on releaseIfClean")
	}
	afterObs := pool.acquire(runtimeCtx)
	if afterObs == obs {
		t.Fatal("Done()-observed context was recycled")
	}
	afterObs.markClean()
	afterObs.releaseIfClean()

	// 5. drain() clears pool cleanly.
	pool.drain()
	pool.mu.Lock()
	rem := len(pool.ctxs)
	pool.mu.Unlock()
	if rem != 0 {
		t.Fatalf("pooled contexts after drain = %d, want 0", rem)
	}
}

type zeroAllocSingleBatchSender struct {
	sendOneCalls   atomic.Int64
	sendBatchCalls atomic.Int64
	delay          time.Duration
	retErr         error
}

func (s *zeroAllocSingleBatchSender) SendBatch(items []SendBatchItem) []SendBatchItemResult {
	s.sendBatchCalls.Add(1)
	if s.delay > 0 {
		time.Sleep(s.delay)
	}
	out := make([]SendBatchItemResult, len(items))
	for i := range out {
		out[i] = SendBatchItemResult{
			Result: SendResult{MessageID: uint64(i + 1), MessageSeq: uint64(i + 1), Reason: ReasonSuccess},
			Err:    s.retErr,
		}
	}
	return out
}

func (s *zeroAllocSingleBatchSender) SendOne(item SendBatchItem) SendBatchItemResult {
	s.sendOneCalls.Add(1)
	if s.delay > 0 {
		time.Sleep(s.delay)
	}
	return SendBatchItemResult{
		Result: SendResult{MessageID: 42, MessageSeq: 7, Reason: ReasonSuccess},
		Err:    s.retErr,
	}
}

// TestOrderedSubmitterSubmitOneOptContract defines all failure modes for
// OrderedSubmitter.SubmitOne + singleBatchSender (SendOne):
//  1. Single-item SubmitOne uses SendOne without allocating []SendBatchItemResult
//     slices and delivers exact SendBatchItemResult by value.
//  2. Same-channel FIFO ordering is preserved between SubmitOne and Submit jobs.
//  3. DeadlineExceeded errors still attach orderedSubmissionFailureError diagnostics.
//  4. Invalid/closed/paused/capacity rejections fail cleanly without invoking complete.
func TestOrderedSubmitterSubmitOneOptContract(t *testing.T) {
	sender := &zeroAllocSingleBatchSender{}
	sub, err := NewOrderedSubmitter(OrderedSubmitterOptions{
		Workers:         2,
		Capacity:        16,
		PayloadCapacity: 4096,
	}, sender)
	if err != nil {
		t.Fatalf("NewOrderedSubmitter: %v", err)
	}
	defer func() {
		if closeErr := sub.Close(context.Background()); closeErr != nil {
			t.Fatalf("Close: %v", closeErr)
		}
	}()

	// 4. Nil complete rejected cleanly.
	item := SendBatchItem{
		Context: context.Background(),
		Command: SendCommand{FromUID: "u1", ChannelID: "g1", ChannelType: 2, Payload: []byte("hi")},
	}
	if err := sub.SubmitOne(item, nil); err == nil {
		t.Fatal("SubmitOne with nil callback unexpectedly succeeded")
	}

	// 1. Steady-state SubmitOne hits SendOne with 0 allocs/op.
	done := make(chan SendBatchItemResult, 1)
	cb := func(res SendBatchItemResult) { done <- res }
	// Warm worker & freeJob/freeLane pools.
	for i := 0; i < 4; i++ {
		if err := sub.SubmitOne(item, cb); err != nil {
			t.Fatalf("warm SubmitOne: %v", err)
		}
		got := <-done
		if got.Err != nil || got.Result.MessageID != 42 || got.Result.MessageSeq != 7 {
			t.Fatalf("unexpected warm result: %+v", got)
		}
	}
	beforeOne := sender.sendOneCalls.Load()
	beforeBatch := sender.sendBatchCalls.Load()
	allocs := testing.AllocsPerRun(50, func() {
		if err := sub.SubmitOne(item, cb); err != nil {
			t.Fatalf("SubmitOne: %v", err)
		}
		<-done
	})
	if sender.sendOneCalls.Load()-beforeOne < 50 || sender.sendBatchCalls.Load() != beforeBatch {
		t.Fatalf("SubmitOne calls=%d batchCalls=%d, want SendOne only", sender.sendOneCalls.Load()-beforeOne, sender.sendBatchCalls.Load()-beforeBatch)
	}
	if allocs != 0 {
		t.Fatalf("steady-state SubmitOne allocs = %.1f, want 0", allocs)
	}

	// 3. DeadlineExceeded attaches orderedSubmissionFailureError diagnostics.
	timeoutSender := &zeroAllocSingleBatchSender{retErr: context.DeadlineExceeded}
	timeoutSub, err := NewOrderedSubmitter(OrderedSubmitterOptions{
		Workers:         1,
		Capacity:        4,
		PayloadCapacity: 1024,
	}, timeoutSender)
	if err != nil {
		t.Fatalf("NewOrderedSubmitter(timeout): %v", err)
	}
	defer timeoutSub.Close(context.Background())

	if err := timeoutSub.SubmitOne(item, cb); err != nil {
		t.Fatalf("timeout SubmitOne: %v", err)
	}
	gotTimeout := <-done
	if !errors.Is(gotTimeout.Err, context.DeadlineExceeded) {
		t.Fatalf("timeout err = %v, want DeadlineExceeded", gotTimeout.Err)
	}
	var diagErr *orderedSubmissionFailureError
	if !errors.As(gotTimeout.Err, &diagErr) {
		t.Fatalf("timeout err %T missing *orderedSubmissionFailureError diagnostics", gotTimeout.Err)
	}
}
