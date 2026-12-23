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

type spyParentLocalTimerCtx struct {
	parent    context.Context
	deadline  time.Time
	doneCalls atomic.Int64
	installed atomic.Int64
	detached  atomic.Int64

	mu       sync.Mutex
	canceled bool
	done     chan struct{}
	notify   func()
}

func newSpyParentLocalTimerCtx(deadline time.Time) *spyParentLocalTimerCtx {
	return &spyParentLocalTimerCtx{
		parent:   context.Background(),
		deadline: deadline,
	}
}

func (c *spyParentLocalTimerCtx) Deadline() (time.Time, bool) { return c.deadline, true }
func (c *spyParentLocalTimerCtx) Value(key any) any           { return c.parent.Value(key) }
func (c *spyParentLocalTimerCtx) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.canceled {
		return context.Canceled
	}
	if !time.Now().Before(c.deadline) {
		return context.DeadlineExceeded
	}
	return nil
}
func (c *spyParentLocalTimerCtx) Done() <-chan struct{} {
	c.doneCalls.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done == nil {
		c.done = make(chan struct{})
		if c.canceled {
			close(c.done)
		}
	}
	return c.done
}
func (c *spyParentLocalTimerCtx) InstallLocalTimerNotify(notify func()) (<-chan struct{}, bool, bool) {
	c.mu.Lock()
	if c.canceled {
		c.mu.Unlock()
		return nil, false, true
	}
	if c.notify != nil {
		c.mu.Unlock()
		return nil, false, false
	}
	c.notify = notify
	c.mu.Unlock()
	c.installed.Add(1)
	return nil, true, false
}
func (c *spyParentLocalTimerCtx) DetachLocalTimerNotify() {
	c.mu.Lock()
	c.notify = nil
	c.mu.Unlock()
	c.detached.Add(1)
}
func (c *spyParentLocalTimerCtx) Cancel() {
	c.mu.Lock()
	if c.canceled {
		c.mu.Unlock()
		return
	}
	c.canceled = true
	notify := c.notify
	c.notify = nil
	if c.done != nil {
		close(c.done)
	}
	c.mu.Unlock()
	if notify != nil {
		notify()
	}
}

type localTimerInspectRemote struct {
	sawLocalTimer atomic.Bool
	sawParentOK   atomic.Bool
	waitNotify    bool
	useDone       bool
	recordCtx     bool
	lastDoneCh    atomic.Pointer[<-chan struct{}]
	lastCtx       atomic.Pointer[context.Context]
	wakeFn        func()
	wakeCh        chan struct{}
}

type localTimerConsumer interface {
	InstallLocalTimerNotify(notify func()) (parentDone <-chan struct{}, installed bool, alreadyDone bool)
	DetachLocalTimerNotify()
}

type localTimerParentProvider interface {
	LocalTimerParent() context.Context
}

var noopLocalTimerWake = func() {}

func (r *localTimerInspectRemote) handleCtx(ctx context.Context, wantParent context.Context) error {
	if r.recordCtx {
		c := ctx
		r.lastCtx.Store(&c)
	}
	if lp, ok := ctx.(localTimerParentProvider); ok && lp.LocalTimerParent() == wantParent {
		r.sawParentOK.Store(true)
	}
	if r.useDone {
		ch := ctx.Done()
		r.lastDoneCh.Store(&ch)
		if r.waitNotify {
			<-ch
			return ctx.Err()
		}
		return nil
	}
	ltn, ok := ctx.(localTimerConsumer)
	if !ok {
		return nil
	}
	r.sawLocalTimer.Store(true)
	if r.waitNotify {
		wake := r.wakeCh
		if wake == nil {
			wake = make(chan struct{}, 1)
		}
		parentDone, installed, alreadyDone := ltn.InstallLocalTimerNotify(func() {
			select {
			case wake <- struct{}{}:
			default:
			}
		})
		if alreadyDone {
			return ctx.Err()
		}
		if !installed {
			<-ctx.Done()
			return ctx.Err()
		}
		defer ltn.DetachLocalTimerNotify()
		select {
		case <-wake:
			return ctx.Err()
		case <-parentDone:
			return ctx.Err()
		}
	}
	wakeFn := r.wakeFn
	if wakeFn == nil {
		wakeFn = noopLocalTimerWake
	}
	_, installed, alreadyDone := ltn.InstallLocalTimerNotify(wakeFn)
	if installed {
		ltn.DetachLocalTimerNotify()
	}
	if alreadyDone {
		return ctx.Err()
	}
	return nil
}

type localTimerSingleRemote struct {
	localTimerInspectRemote
	wantParent context.Context
}

func (r *localTimerSingleRemote) ForwardSendBatch(ctx context.Context, _ AuthorityTarget, items []SendBatchItem) []SendBatchItemResult {
	err := r.handleCtx(ctx, r.wantParent)
	out := make([]SendBatchItemResult, len(items))
	for i := range out {
		if err != nil {
			out[i].Err = err
		} else {
			out[i].Result = SendResult{MessageID: uint64(i + 1), MessageSeq: uint64(i + 1), Reason: ReasonSuccess}
		}
	}
	return out
}

func (r *localTimerSingleRemote) ForwardSendOne(ctx context.Context, _ AuthorityTarget, _ SendBatchItem) SendBatchItemResult {
	if err := r.handleCtx(ctx, r.wantParent); err != nil {
		return SendBatchItemResult{Err: err}
	}
	return SendBatchItemResult{Result: SendResult{MessageID: 1, MessageSeq: 1, Reason: ReasonSuccess}}
}

// TestForwardDeadlinePoolOptContract defines failure modes for pooled
// forwardDeadlineContext replacing context.WithTimeout in Router.forwardOne
// and Router.forwardBatch:
//  1. Wrapping a later-deadline parent supporting InstallLocalTimerNotify
//     never calls parent.Done(), exposes InstallLocalTimerNotify /
//     LocalTimerParent to downstream RPCs, and incurs 0 allocs/op on steady
//     forwardOne calls.
//  2. Inside synctest.Test, forwardTimeout expiry wakes downstream
//     InstallLocalTimerNotify and triggers retry without canceling parent ctx.
//  3. Inside synctest.Test, parent cancellation propagates to downstream
//     InstallLocalTimerNotify immediately without retrying and invalidates
//     the stale route.
//  4. Fallback callers observing attempt.Done() get a closed channel on return
//     or timeout, and the observed context is retired rather than recycled.
//  5. Concurrent mixed forwardOne + forwardBatch calls pass cleanly under -race.
func TestForwardDeadlinePoolOptContract(t *testing.T) {
	t.Run("forward_one_and_batch_preserve_local_timer_notify_zero_parent_done", func(t *testing.T) {
		parent := newSpyParentLocalTimerCtx(time.Now().Add(14 * time.Second))
		remote := &localTimerSingleRemote{wantParent: parent}
		target := routerTarget("ch-fwd-zero", 2, 8)
		router := NewRouter(RouterOptions{
			LocalNodeID:    7,
			ForwardTimeout: 5 * time.Second,
			Resolver:       singleOptTestResolver{target: target},
			Remote:         remote,
		})

		item := routerItem("sender-1", "ch-fwd-zero", 2)
		item.Context = parent
		item.Command.ClientMsgNo = "k-fwd-1"

		// Warm up pool (1 context + 1 timer).
		gotOne := router.SendOne(item)
		if gotOne.Err != nil || gotOne.Result.Reason != ReasonSuccess {
			t.Fatalf("SendOne warm got = %+v, want success", gotOne)
		}
		if !remote.sawLocalTimer.Load() {
			t.Fatal("forwardOne attempt context does not implement InstallLocalTimerNotify")
		}
		if !remote.sawParentOK.Load() {
			t.Fatal("forwardOne attempt context does not expose LocalTimerParent() == parent")
		}
		if got := parent.doneCalls.Load(); got != 0 {
			t.Fatalf("forwardOne called parent.Done() %d times, want 0", got)
		}

		allocs := testing.AllocsPerRun(200, func() {
			res := router.SendOne(item)
			if res.Err != nil {
				t.Fatalf("SendOne steady err = %v", res.Err)
			}
		})
		if got := parent.doneCalls.Load(); got != 0 {
			t.Fatalf("steady forwardOne called parent.Done() %d times, want 0", got)
		}
		if allocs != 0 {
			t.Fatalf("steady forwardOne with InstallLocalTimerNotify allocs = %.1f, want 0", allocs)
		}

		// Also verify forwardBatch preserves InstallLocalTimerNotify and never calls parent.Done().
		remote.sawLocalTimer.Store(false)
		remote.sawParentOK.Store(false)
		gotBatch := router.SendBatch([]SendBatchItem{item})
		if len(gotBatch) != 1 || gotBatch[0].Err != nil {
			t.Fatalf("SendBatch got = %+v, want success", gotBatch)
		}
		if !remote.sawLocalTimer.Load() || !remote.sawParentOK.Load() {
			t.Fatalf("forwardBatch localTimer=%v parentOK=%v, want true/true", remote.sawLocalTimer.Load(), remote.sawParentOK.Load())
		}
		if got := parent.doneCalls.Load(); got != 0 {
			t.Fatalf("forwardBatch called parent.Done() %d times, want 0", got)
		}
	})

	t.Run("forward_timeout_fires_local_notify_and_retries_without_canceling_parent", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			parent := newSpyParentLocalTimerCtx(time.Now().Add(5 * time.Second))
			old := routerTarget("ch-fwd-timeout", 2, 8)
			current := routerTarget("ch-fwd-timeout", 2, 7)
			resolver := &routerResolverForTest{targets: []AuthorityTarget{old, current}}
			remote := &localTimerSingleRemote{
				localTimerInspectRemote: localTimerInspectRemote{waitNotify: true},
				wantParent:              parent,
			}
			local := &routerLocalSubmitterForTest{
				results: []SendBatchItemResult{{Result: SendResult{MessageID: 42, MessageSeq: 1, Reason: ReasonSuccess}}},
			}
			router := NewRouter(RouterOptions{
				LocalNodeID:    7,
				ForwardTimeout: 100 * time.Millisecond,
				Resolver:       resolver,
				Local:          local,
				Remote:         remote,
			})

			item := routerItem("sender-1", "ch-fwd-timeout", 2)
			item.Context = parent
			item.Command.ClientMsgNo = "k-retry"

			got := router.SendOne(item)
			if got.Err != nil || got.Result.MessageID != 42 {
				t.Fatalf("got = %+v, want retry success MessageID=42", got)
			}
			if parent.Err() != nil {
				t.Fatalf("parent ctx unexpectedly canceled: %v", parent.Err())
			}
			if !remote.sawLocalTimer.Load() {
				t.Fatal("forwardOne attempt did not expose InstallLocalTimerNotify on timeout path")
			}
		})
	})

	t.Run("parent_cancel_propagates_to_downstream_local_notify_without_retry", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			parent := newSpyParentLocalTimerCtx(time.Now().Add(10 * time.Second))
			old := routerTarget("ch-fwd-cancel", 2, 8)
			resolver := &routerResolverForTest{targets: []AuthorityTarget{old}}
			remote := &localTimerSingleRemote{
				localTimerInspectRemote: localTimerInspectRemote{waitNotify: true},
				wantParent:              parent,
			}
			router := NewRouter(RouterOptions{
				LocalNodeID:    7,
				ForwardTimeout: 5 * time.Second,
				Resolver:       resolver,
				Remote:         remote,
			})

			go func() {
				time.Sleep(50 * time.Millisecond)
				parent.Cancel()
			}()

			item := routerItem("sender-1", "ch-fwd-cancel", 2)
			item.Context = parent
			item.Command.ClientMsgNo = "k-cancel"

			got := router.SendOne(item)
			if !errors.Is(got.Err, context.Canceled) {
				t.Fatalf("got = %+v, want context.Canceled", got)
			}
			if len(resolver.invalidated) != 1 {
				t.Fatalf("invalidated = %d, want 1", len(resolver.invalidated))
			}
			if parent.doneCalls.Load() != 0 {
				t.Fatalf("parent.Done() called %d times, want 0", parent.doneCalls.Load())
			}
		})
	})

	t.Run("fallback_done_channel_materializes_and_retires_safely", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			parent := newSpyParentLocalTimerCtx(time.Now().Add(10 * time.Second))
			target := routerTarget("ch-fwd-done", 2, 8)
			remote := &localTimerSingleRemote{
				localTimerInspectRemote: localTimerInspectRemote{useDone: true, recordCtx: true},
				wantParent:              parent,
			}
			router := NewRouter(RouterOptions{
				LocalNodeID:    7,
				ForwardTimeout: 5 * time.Second,
				Resolver:       singleOptTestResolver{target: target},
				Remote:         remote,
			})

			item := routerItem("sender-1", "ch-fwd-done", 2)
			item.Context = parent
			got := router.SendOne(item)
			if got.Err != nil {
				t.Fatalf("SendOne got err = %v", got.Err)
			}
			firstCtx := *remote.lastCtx.Load()
			firstDone := *remote.lastDoneCh.Load()
			select {
			case <-firstDone:
			default:
				t.Fatal("observed attempt.Done() was not closed after forwardOne returned")
			}
			if firstCtx.Err() == nil {
				t.Fatal("observed attempt.Err() == nil after release, want non-nil")
			}

			// Next call must NOT reuse the retired observed context.
			got2 := router.SendOne(item)
			if got2.Err != nil {
				t.Fatalf("second SendOne err = %v", got2.Err)
			}
			secondCtx := *remote.lastCtx.Load()
			if secondCtx == firstCtx {
				t.Fatal("retired Done()-observed forwardDeadlineContext was recycled")
			}
			if firstCtx.Err() == nil {
				t.Fatal("retired context Err() mutated after second call")
			}
		})
	})

	t.Run("concurrent_forward_one_and_batch_race_clean", func(t *testing.T) {
		target := routerTarget("ch-fwd-race", 2, 8)
		remote := &localTimerSingleRemote{}
		router := NewRouter(RouterOptions{
			LocalNodeID:    7,
			ForwardTimeout: 5 * time.Second,
			Resolver:       singleOptTestResolver{target: target},
			Remote:         remote,
		})

		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for i := 0; i < 64; i++ {
					parent := newSpyParentLocalTimerCtx(time.Now().Add(14 * time.Second))
					item := routerItem("u-race", "ch-fwd-race", 2)
					item.Context = parent
					if (id+i)%2 == 0 {
						res := router.SendOne(item)
						if res.Err != nil {
							t.Errorf("SendOne err = %v", res.Err)
							return
						}
					} else {
						res := router.SendBatch([]SendBatchItem{item})
						if len(res) != 1 || res[0].Err != nil {
							t.Errorf("SendBatch res = %+v", res)
							return
						}
					}
				}
			}(g)
		}
		wg.Wait()
	})
}
