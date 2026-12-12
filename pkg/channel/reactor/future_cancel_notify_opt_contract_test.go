package reactor

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/stretchr/testify/require"
)

type strictLocalTimerNotifyCtx struct {
	parent       context.Context
	reject       bool
	alreadyDone  bool
	errVal       atomic.Value
	doneCalled   atomic.Bool
	mu           sync.Mutex
	notify       func()
	detachCount  atomic.Int32
	fallbackDone chan struct{}
}

func (c *strictLocalTimerNotifyCtx) Deadline() (time.Time, bool) { return time.Time{}, false }
func (c *strictLocalTimerNotifyCtx) Value(key any) any           { return c.parent.Value(key) }
func (c *strictLocalTimerNotifyCtx) Err() error {
	if v := c.errVal.Load(); v != nil {
		return v.(error)
	}
	return c.parent.Err()
}
func (c *strictLocalTimerNotifyCtx) Done() <-chan struct{} {
	c.doneCalled.Store(true)
	if c.fallbackDone != nil {
		return c.fallbackDone
	}
	return c.parent.Done()
}
func (c *strictLocalTimerNotifyCtx) InstallLocalTimerNotify(notify func()) (<-chan struct{}, bool, bool) {
	if c.alreadyDone {
		return nil, false, true
	}
	if c.reject {
		return nil, false, false
	}
	c.mu.Lock()
	c.notify = notify
	c.mu.Unlock()
	return c.parent.Done(), true, false
}
func (c *strictLocalTimerNotifyCtx) DetachLocalTimerNotify() {
	c.mu.Lock()
	c.notify = nil
	c.mu.Unlock()
	c.detachCount.Add(1)
}
func (c *strictLocalTimerNotifyCtx) fire(err error) {
	c.errVal.Store(err)
	c.mu.Lock()
	fn := c.notify
	c.notify = nil
	if fn != nil {
		fn()
	}
	c.mu.Unlock()
}

type strictGenericNotifyCtx struct {
	errVal      atomic.Value
	doneCalled  atomic.Bool
	mu          sync.Mutex
	notify      func()
	detachCount atomic.Int32
}

func (c *strictGenericNotifyCtx) Deadline() (time.Time, bool) { return time.Time{}, false }
func (c *strictGenericNotifyCtx) Value(any) any               { return nil }
func (c *strictGenericNotifyCtx) Err() error {
	if v := c.errVal.Load(); v != nil {
		return v.(error)
	}
	return nil
}
func (c *strictGenericNotifyCtx) Done() <-chan struct{} {
	c.doneCalled.Store(true)
	return nil
}
func (c *strictGenericNotifyCtx) InstallCancelNotify(notify func()) (bool, bool) {
	c.mu.Lock()
	c.notify = notify
	c.mu.Unlock()
	return true, false
}
func (c *strictGenericNotifyCtx) DetachCancelNotify() {
	c.mu.Lock()
	c.notify = nil
	c.mu.Unlock()
	c.detachCount.Add(1)
}
func (c *strictGenericNotifyCtx) fire(err error) {
	c.errVal.Store(err)
	c.mu.Lock()
	fn := c.notify
	c.notify = nil
	if fn != nil {
		fn()
	}
	c.mu.Unlock()
}

func TestFutureAwaitAppendBatchCancelNotifyOptContract(t *testing.T) {
	group, err := NewGroup(Config{
		LocalNode:    1,
		Store:        store.NewMemoryFactory(),
		ReactorCount: 1,
		MailboxSize:  8,
	})
	require.NoError(t, err)
	defer group.Close()

	t.Run("completion_without_materializing_ctx_done_and_pool_reuse", func(t *testing.T) {
		f := group.AcquireFuture()
		ctx := &strictLocalTimerNotifyCtx{parent: context.Background()}

		go func() {
			time.Sleep(5 * time.Millisecond)
			f.CompleteAppendBatch(ch.AppendBatchResult{
				Items: []ch.AppendBatchItemResult{{MessageID: 7, MessageSeq: 11}},
			}, nil)
		}()

		res, resErr, completed := f.AwaitAppendBatch(ctx)
		require.True(t, completed)
		require.NoError(t, resErr)
		require.Equal(t, uint64(11), res.Items[0].MessageSeq)
		require.False(t, ctx.doneCalled.Load(), "AwaitAppendBatch must not call ctx.Done() when InstallLocalTimerNotify succeeds")
		require.Equal(t, int32(1), ctx.detachCount.Load())

		group.ReleaseFuture(f)
		// Re-acquiring should succeed cleanly with zero stale cancelWake tokens.
		f2 := group.AcquireFuture()
		ctx2 := &strictLocalTimerNotifyCtx{parent: context.Background()}
		go func() {
			time.Sleep(5 * time.Millisecond)
			f2.CompleteAppendBatch(ch.AppendBatchResult{
				Items: []ch.AppendBatchItemResult{{MessageID: 8, MessageSeq: 12}},
			}, nil)
		}()
		res2, resErr2, completed2 := f2.AwaitAppendBatch(ctx2)
		require.True(t, completed2)
		require.NoError(t, resErr2)
		require.Equal(t, uint64(12), res2.Items[0].MessageSeq)
		require.False(t, ctx2.doneCalled.Load())
		group.ReleaseFuture(f2)
	})

	t.Run("timer_expiry_wakes_via_local_timer_notify", func(t *testing.T) {
		f := group.AcquireFuture()
		ctx := &strictLocalTimerNotifyCtx{parent: context.Background()}

		go func() {
			time.Sleep(5 * time.Millisecond)
			ctx.fire(context.DeadlineExceeded)
		}()

		_, resErr, completed := f.AwaitAppendBatch(ctx)
		require.False(t, completed)
		require.ErrorIs(t, resErr, context.DeadlineExceeded)
		require.False(t, ctx.doneCalled.Load())
		require.Equal(t, int32(1), ctx.detachCount.Load())
	})

	t.Run("parent_cancel_wakes_via_parent_done", func(t *testing.T) {
		f := group.AcquireFuture()
		parent, parentCancel := context.WithCancel(context.Background())
		ctx := &strictLocalTimerNotifyCtx{parent: parent}

		go func() {
			time.Sleep(5 * time.Millisecond)
			parentCancel()
		}()

		_, resErr, completed := f.AwaitAppendBatch(ctx)
		require.False(t, completed)
		require.ErrorIs(t, resErr, context.Canceled)
		require.False(t, ctx.doneCalled.Load())
		require.Equal(t, int32(1), ctx.detachCount.Load())
	})

	t.Run("already_done_and_generic_cancel_notify_and_fallback", func(t *testing.T) {
		f1 := group.AcquireFuture()
		ctxDone := &strictLocalTimerNotifyCtx{parent: context.Background(), alreadyDone: true}
		ctxDone.errVal.Store(context.DeadlineExceeded)
		_, resErr, completed := f1.AwaitAppendBatch(ctxDone)
		require.False(t, completed)
		require.ErrorIs(t, resErr, context.DeadlineExceeded)
		require.False(t, ctxDone.doneCalled.Load())

		f2 := group.AcquireFuture()
		gCtx := &strictGenericNotifyCtx{}
		go func() {
			time.Sleep(5 * time.Millisecond)
			gCtx.fire(context.Canceled)
		}()
		_, resErr2, completed2 := f2.AwaitAppendBatch(gCtx)
		require.False(t, completed2)
		require.ErrorIs(t, resErr2, context.Canceled)
		require.False(t, gCtx.doneCalled.Load())
		require.Equal(t, int32(1), gCtx.detachCount.Load())

		f3 := group.AcquireFuture()
		fbDone := make(chan struct{})
		fbCtx := &strictLocalTimerNotifyCtx{parent: context.Background(), reject: true, fallbackDone: fbDone}
		go func() {
			time.Sleep(5 * time.Millisecond)
			fbCtx.errVal.Store(context.DeadlineExceeded)
			close(fbDone)
		}()
		_, resErr3, completed3 := f3.AwaitAppendBatch(fbCtx)
		require.False(t, completed3)
		require.ErrorIs(t, resErr3, context.DeadlineExceeded)
		require.True(t, fbCtx.doneCalled.Load(), "rejected InstallLocalTimerNotify must fall back to ctx.Done()")
	})
}
