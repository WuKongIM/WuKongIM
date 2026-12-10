package conn

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/rpc"
)

var closedInboundDone = func() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

// inboundQueueContext implements context.Context directly for unbudgeted inbound
// requests without eagerly allocating a child cancelCtx or Done channel.
// Only requests without a caller deadline use this hook: budget timer contexts
// retain the standard context.WithTimeout path. The owner is never pooled.
type inboundQueueContext struct {
	conn *Conn
	id   uint64

	canceled atomic.Bool
	// mu arbitrates lazy stdCtx creation and detaching the queue callback against
	// cancellation. Callbacks always run asynchronously and outside mu.
	mu             sync.Mutex
	stdCtx         context.Context
	stdCancel      context.CancelFunc
	queueCancel    func()
	queueWatcher   rpc.QueueCancelWatcher
	watchInstalled bool
}

func (r *inboundQueueContext) Deadline() (time.Time, bool) { return time.Time{}, false }

func (r *inboundQueueContext) Err() error {
	if r.canceled.Load() {
		return context.Canceled
	}
	return r.conn.ctx.Err()
}

func (r *inboundQueueContext) Value(key any) any {
	return r.conn.ctx.Value(key)
}

func (r *inboundQueueContext) Done() <-chan struct{} {
	if r.canceled.Load() || r.conn.ctx.Err() != nil {
		return closedInboundDone
	}
	return r.standardContext().Done()
}

func (r *inboundQueueContext) standardContext() context.Context {
	r.mu.Lock()
	if r.stdCtx == nil {
		r.stdCtx, r.stdCancel = context.WithCancel(r.conn.ctx)
		if r.canceled.Load() {
			r.stdCancel()
		}
	}
	ctx := r.stdCtx
	r.mu.Unlock()
	return ctx
}

// InstallQueueWatcher installs the single queue owner's zero-allocation watcher.
// Returns false if a watcher was already installed so callers fall back to AfterFunc.
func (r *inboundQueueContext) InstallQueueWatcher(w rpc.QueueCancelWatcher) bool {
	if w == nil {
		return false
	}
	r.mu.Lock()
	if r.watchInstalled {
		r.mu.Unlock()
		return false
	}
	r.watchInstalled = true
	if r.canceled.Load() || r.conn.ctx.Err() != nil {
		r.mu.Unlock()
		goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskTransportRPCService, w.OnQueueContextCanceled)
		return true
	}
	r.queueWatcher = w
	r.mu.Unlock()
	return true
}

// DetachQueueWatcher detaches the installed queue watcher if it has not fired.
func (r *inboundQueueContext) DetachQueueWatcher() bool {
	r.mu.Lock()
	pending := r.queueWatcher != nil || r.queueCancel != nil
	r.queueWatcher = nil
	r.queueCancel = nil
	r.mu.Unlock()
	return pending
}

// WatchQueueCancellation installs the one queue owner's callback. Additional
// registrations use the standard implementation without replacing that owner.
// A successful stop prevents invocation; false does not wait for its completion.
func (r *inboundQueueContext) WatchQueueCancellation(f func()) func() bool {
	r.mu.Lock()
	if r.watchInstalled {
		r.mu.Unlock()
		return context.AfterFunc(r.standardContext(), f)
	}
	r.watchInstalled = true
	if r.canceled.Load() || r.conn.ctx.Err() != nil {
		r.mu.Unlock()
		goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskTransportRPCService, f)
		return func() bool { return false }
	}
	r.queueCancel = f
	r.mu.Unlock()
	return r.DetachQueueWatcher
}

// Finish removes this request from the connection's tracking table and cancels it.
func (r *inboundQueueContext) Finish() {
	c := r.conn
	c.inboundMu.Lock()
	if cur, ok := c.inboundRequests[r.id]; ok && cur.owner == r {
		delete(c.inboundRequests, r.id)
	}
	c.inboundMu.Unlock()
	r.cancel()
}

// cancel is used by explicit cancel frames, connection close and request finish.
// Close cancels the parent first; the table walk still invokes this method so
// listeners installed before parent cancellation cannot be left behind.
func (r *inboundQueueContext) cancel() {
	r.canceled.Store(true)
	r.mu.Lock()
	stdCancel := r.stdCancel
	f := r.queueCancel
	w := r.queueWatcher
	r.queueCancel = nil
	r.queueWatcher = nil
	r.mu.Unlock()
	if stdCancel != nil {
		stdCancel()
	}
	if f != nil {
		goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskTransportRPCService, f)
	}
	if w != nil {
		goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskTransportRPCService, w.OnQueueContextCanceled)
	}
}

const (
	inboundBudgetActive   uint32 = 0
	inboundBudgetCanceled uint32 = 1
	inboundBudgetExpired  uint32 = 2
)

// budgetedInboundContext implements context.Context, rpc.QueueCancellationOwner,
// and rpc.RequestFinisher for inbound requests with a positive caller budget.
// It deliberately does not implement WatchQueueCancellation so deadline-aware
// callers observe native deadline cancellation semantics while rpc.Service still
// avoids eager Done() channels and context.AfterFunc registrations on the hot path.
// Instances are never pooled.
type budgetedInboundContext struct {
	conn     *Conn
	id       uint64
	deadline time.Time

	state atomic.Uint32
	// mu serializes timer setup/stop, lazy stdCtx creation, and queue watcher
	// attach/detach against cancellation or deadline expiry.
	mu             sync.Mutex
	timer          *time.Timer
	stdCtx         context.Context
	stdCancel      context.CancelFunc
	queueWatcher   rpc.QueueCancelWatcher
	watchInstalled bool
}

func (r *budgetedInboundContext) Deadline() (time.Time, bool) { return r.deadline, true }

func (r *budgetedInboundContext) Err() error {
	switch r.state.Load() {
	case inboundBudgetCanceled:
		return context.Canceled
	case inboundBudgetExpired:
		return context.DeadlineExceeded
	default:
		return r.conn.ctx.Err()
	}
}

func (r *budgetedInboundContext) Value(key any) any {
	return r.conn.ctx.Value(key)
}

func (r *budgetedInboundContext) Done() <-chan struct{} {
	if r.state.Load() != inboundBudgetActive || r.conn.ctx.Err() != nil {
		return closedInboundDone
	}
	return r.standardContext().Done()
}

func (r *budgetedInboundContext) standardContext() context.Context {
	r.mu.Lock()
	if r.stdCtx == nil {
		r.stdCtx, r.stdCancel = context.WithCancel(r.conn.ctx)
		if r.state.Load() != inboundBudgetActive {
			r.stdCancel()
		}
	}
	ctx := r.stdCtx
	r.mu.Unlock()
	return ctx
}

func (r *budgetedInboundContext) startTimer(budget time.Duration) {
	r.mu.Lock()
	if r.state.Load() == inboundBudgetActive {
		r.timer = time.AfterFunc(budget, r.expire)
	}
	r.mu.Unlock()
}

// InstallQueueWatcher installs the single queue owner's zero-allocation watcher.
// Returns false if a watcher was already installed so callers fall back to AfterFunc.
func (r *budgetedInboundContext) InstallQueueWatcher(w rpc.QueueCancelWatcher) bool {
	if w == nil {
		return false
	}
	r.mu.Lock()
	if r.watchInstalled {
		r.mu.Unlock()
		return false
	}
	r.watchInstalled = true
	if r.state.Load() != inboundBudgetActive || r.conn.ctx.Err() != nil {
		r.mu.Unlock()
		goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskTransportRPCService, w.OnQueueContextCanceled)
		return true
	}
	r.queueWatcher = w
	r.mu.Unlock()
	return true
}

// DetachQueueWatcher detaches the installed queue watcher if it has not fired.
func (r *budgetedInboundContext) DetachQueueWatcher() bool {
	r.mu.Lock()
	pending := r.queueWatcher != nil
	r.queueWatcher = nil
	r.mu.Unlock()
	return pending
}

// Finish removes this request from the connection's tracking table and cancels it.
func (r *budgetedInboundContext) Finish() {
	c := r.conn
	c.inboundMu.Lock()
	if cur, ok := c.inboundRequests[r.id]; ok && cur.budgetOwner == r {
		delete(c.inboundRequests, r.id)
	}
	c.inboundMu.Unlock()
	r.cancel()
}

func (r *budgetedInboundContext) cancel() {
	r.terminate(inboundBudgetCanceled)
}

func (r *budgetedInboundContext) expire() {
	r.terminate(inboundBudgetExpired)
}

func (r *budgetedInboundContext) terminate(target uint32) {
	if !r.state.CompareAndSwap(inboundBudgetActive, target) {
		return
	}
	r.mu.Lock()
	timer := r.timer
	r.timer = nil
	stdCancel := r.stdCancel
	w := r.queueWatcher
	r.queueWatcher = nil
	r.mu.Unlock()
	if timer != nil {
		timer.Stop()
	}
	if stdCancel != nil {
		stdCancel()
	}
	if w != nil {
		goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskTransportRPCService, w.OnQueueContextCanceled)
	}
}

var (
	_ rpc.QueueCancellationOwner = (*inboundQueueContext)(nil)
	_ rpc.RequestFinisher        = (*inboundQueueContext)(nil)
	_ rpc.QueueCancellationOwner = (*budgetedInboundContext)(nil)
	_ rpc.RequestFinisher        = (*budgetedInboundContext)(nil)
)
