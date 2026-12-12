package commit

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
)

type strictCommitCancelNotifyCtx struct {
	mu          sync.Mutex
	err         error
	notify      func()
	doneCalled  atomic.Int32
	installed   atomic.Int32
	detached    atomic.Int32
	panicOnDone bool
	doneCh      chan struct{}
}

func (c *strictCommitCancelNotifyCtx) Deadline() (time.Time, bool) { return time.Time{}, false }
func (c *strictCommitCancelNotifyCtx) Value(any) any               { return nil }
func (c *strictCommitCancelNotifyCtx) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}
func (c *strictCommitCancelNotifyCtx) Done() <-chan struct{} {
	c.doneCalled.Add(1)
	if c.panicOnDone {
		panic("unexpected Done() call in Coordinator.submitResult")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.doneCh == nil {
		c.doneCh = make(chan struct{})
		if c.err != nil {
			close(c.doneCh)
		}
	}
	return c.doneCh
}
func (c *strictCommitCancelNotifyCtx) InstallCancelNotify(notify func()) (bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return false, true
	}
	if c.notify != nil {
		return false, false
	}
	c.notify = notify
	c.installed.Add(1)
	return true, false
}
func (c *strictCommitCancelNotifyCtx) DetachCancelNotify() {
	c.mu.Lock()
	c.notify = nil
	c.detached.Add(1)
	c.mu.Unlock()
}
func (c *strictCommitCancelNotifyCtx) cancel(err error) {
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return
	}
	c.err = err
	if c.notify != nil {
		c.notify()
		c.notify = nil
	}
	if c.doneCh != nil {
		close(c.doneCh)
	}
	c.mu.Unlock()
}

// TestCoordinatorSubmitCancelNotifyOptContract verifies failure modes for
// non-blocking queue admission and cancelNotifyContext waiting in submitResult:
//  1. Normal uncontended submit completes with zero ctx.Done() calls and clean detach.
//  2. Mid-commit cancellation wakes submitResult via notify and returns OutcomeUnknown.
//  3. Pre-canceled context returns OutcomeDefinitelyNotCommitted without ctx.Done().
func TestCoordinatorSubmitCancelNotifyOptContract(t *testing.T) {
	db, err := engine.Open(t.TempDir(), engine.Options{})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer db.Close()

	coord := NewCoordinator(db, Config{Shards: 1, FlushWindow: -1})
	defer coord.Close()

	// 1. Normal commit never calls ctx.Done().
	ctx1 := &strictCommitCancelNotifyCtx{panicOnDone: true}
	res := coord.SubmitWithOutcome(ctx1, Request{
		Build: func(batch *engine.Batch) error {
			return batch.Set([]byte("k1"), []byte("v1"))
		},
	})
	if res.Err != nil || res.Outcome != OutcomeCommitted {
		t.Fatalf("SubmitWithOutcome = %+v, want committed nil err", res)
	}
	if ctx1.doneCalled.Load() != 0 {
		t.Fatalf("expected 0 Done() calls, got %d", ctx1.doneCalled.Load())
	}
	if ctx1.installed.Load() != ctx1.detached.Load() {
		t.Fatalf("unbalanced install/detach: %d vs %d", ctx1.installed.Load(), ctx1.detached.Load())
	}

	// 2. Pre-canceled context returns OutcomeDefinitelyNotCommitted without Done().
	ctxPre := &strictCommitCancelNotifyCtx{panicOnDone: true, err: context.Canceled}
	resPre := coord.SubmitWithOutcome(ctxPre, Request{
		Build: func(batch *engine.Batch) error { return nil },
	})
	if !errors.Is(resPre.Err, context.Canceled) || resPre.Outcome != OutcomeDefinitelyNotCommitted {
		t.Fatalf("pre-canceled SubmitWithOutcome = %+v, want DefinitelyNotCommitted Canceled", resPre)
	}
	if ctxPre.doneCalled.Load() != 0 {
		t.Fatalf("expected 0 Done() calls on pre-canceled submit, got %d", ctxPre.doneCalled.Load())
	}

	// 3. Mid-commit cancellation wakes via InstallCancelNotify without Done().
	blockCommit := make(chan struct{})
	commitEntered := make(chan struct{})
	coord.SetCommitFunc(func(batch *engine.Batch) error {
		select {
		case <-commitEntered:
		default:
			close(commitEntered)
		}
		<-blockCommit
		return batch.Commit(false)
	})
	ctxCancel := &strictCommitCancelNotifyCtx{panicOnDone: true}
	go func() {
		<-commitEntered
		ctxCancel.cancel(context.DeadlineExceeded)
	}()
	resCancel := coord.SubmitWithOutcome(ctxCancel, Request{
		Build: func(batch *engine.Batch) error {
			return batch.Set([]byte("k2"), []byte("v2"))
		},
	})
	close(blockCommit)
	if !errors.Is(resCancel.Err, context.DeadlineExceeded) || resCancel.Outcome != OutcomeUnknown {
		t.Fatalf("mid-commit cancel = %+v, want OutcomeUnknown DeadlineExceeded", resCancel)
	}
	if ctxCancel.doneCalled.Load() != 0 {
		t.Fatalf("expected 0 Done() calls on mid-commit cancel, got %d", ctxCancel.doneCalled.Load())
	}
	if ctxCancel.detached.Load() != 1 {
		t.Fatalf("expected 1 detach on mid-commit cancel, got %d", ctxCancel.detached.Load())
	}
}
