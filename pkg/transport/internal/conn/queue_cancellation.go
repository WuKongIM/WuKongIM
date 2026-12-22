package conn

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/rpc"
)

const (
	// Size per-Conn inbound budget timer/context pools for multiplexed peer
	// connections carrying >64 concurrent RPCs without steady-state timer churn.
	maxConnBudgetTimerPool = 256
	maxConnBudgetCtxPool   = 256
)

var closedInboundDone = func() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

// connBudgetTimer reuses one Conn-scoped AfterFunc timer across inbound
// budgeted requests without allocating a timer or callback closure per RPC.
// Keeping timers scoped to Conn preserves testing/synctest bubbles.
type connBudgetTimer struct {
	mu     sync.Mutex
	t      *time.Timer
	target *budgetedInboundContext
}

func (bt *connBudgetTimer) arm(target *budgetedInboundContext, d time.Duration) {
	bt.mu.Lock()
	bt.target = target
	if bt.t == nil {
		bt.t = time.AfterFunc(d, bt.fire)
	} else {
		bt.t.Reset(d)
	}
	bt.mu.Unlock()
}

func (bt *connBudgetTimer) disarm() bool {
	bt.mu.Lock()
	stopped := bt.t != nil && bt.t.Stop()
	bt.target = nil
	bt.mu.Unlock()
	return stopped
}

func (bt *connBudgetTimer) fire() {
	bt.mu.Lock()
	target := bt.target
	bt.target = nil
	bt.mu.Unlock()
	if target != nil {
		target.expire()
	}
}

// inboundQueueContext implements context.Context directly for unbudgeted inbound
// requests without eagerly allocating a child cancelCtx or Done channel.
// Standard Finish() never recycles the context so direct callers retaining ctx
// stay memory-safe; FinishReusable() recycles into the Conn-scoped free list
// only when no external cancel, Done() observation, escaping callback closure,
// or pending watcher raced with completion.
type inboundQueueContext struct {
	conn *Conn
	id   uint64

	// externalClaimed is guarded by conn.inboundMu and latched by CancelInbound
	// before unlocking so FinishReusable never recycles a concurrently canceled
	// context whose doCancel() may still be in flight.
	externalClaimed bool

	canceled atomic.Bool
	// mu arbitrates lazy stdCtx creation and detaching queue/exec callbacks
	// against cancellation. Callbacks always run outside mu.
	mu                 sync.Mutex
	stdCtx             context.Context
	stdCancel          context.CancelFunc
	queueCancel        func()
	queueWatcher       rpc.QueueCancelWatcher
	watchInstalled     bool
	watchClosureIssued bool
	execWatcher        rpc.ExecCancelWatcher
	execWatchInstalled bool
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

// InstallExecWatcher installs a zero-allocation execution cancellation watcher
// without materializing stdCtx or touching conn.ctx's cancel mutex.
func (r *inboundQueueContext) InstallExecWatcher(w rpc.ExecCancelWatcher) rpc.ExecWatchStatus {
	if w == nil {
		return rpc.ExecWatchUnsupported
	}
	r.mu.Lock()
	if r.execWatchInstalled {
		r.mu.Unlock()
		return rpc.ExecWatchUnsupported
	}
	if r.canceled.Load() || r.conn.ctx.Err() != nil {
		r.mu.Unlock()
		return rpc.ExecWatchAlreadyDone
	}
	r.execWatchInstalled = true
	r.execWatcher = w
	r.mu.Unlock()
	return rpc.ExecWatchInstalled
}

// DetachExecWatcher detaches the execution watcher if it has not fired and
// reports true only when the watcher was still active before detaching.
func (r *inboundQueueContext) DetachExecWatcher() bool {
	r.mu.Lock()
	pending := r.execWatcher != nil
	r.execWatcher = nil
	r.mu.Unlock()
	return pending
}

// WatchQueueCancellation installs the one queue owner's callback. Additional
// registrations use the standard implementation without replacing that owner.
// A successful stop prevents invocation; false does not wait for its completion.
func (r *inboundQueueContext) WatchQueueCancellation(f func()) func() bool {
	r.mu.Lock()
	r.watchClosureIssued = true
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
// It never recycles the context itself so callers retaining ctx stay safe.
func (r *inboundQueueContext) Finish() {
	c := r.conn
	c.inboundMu.Lock()
	if cur, ok := c.inboundRequests[r.id]; ok && cur.owner == r {
		delete(c.inboundRequests, r.id)
	}
	c.inboundMu.Unlock()
	r.cancel()
}

// FinishReusable removes this request from the connection's tracking table and
// returns the inboundQueueContext to the Conn-scoped free list when no external
// cancel, Done() observation, escaping callback closure, or pending watcher
// raced with completion.
func (r *inboundQueueContext) FinishReusable() {
	safeRecycle := r.cancelInternal()
	c := r.conn
	c.inboundMu.Lock()
	if cur, ok := c.inboundRequests[r.id]; ok && cur.owner == r {
		delete(c.inboundRequests, r.id)
	}
	if safeRecycle && !r.externalClaimed && !c.budgetTimersClosed && c.ctx.Err() == nil && len(c.queueCtxPool) < maxConnBudgetCtxPool {
		r.id = 0
		r.externalClaimed = false
		r.watchInstalled = false
		r.watchClosureIssued = false
		r.execWatchInstalled = false
		r.canceled.Store(false)
		c.queueCtxPool = append(c.queueCtxPool, r)
	}
	c.inboundMu.Unlock()
}

// cancel is used by explicit cancel frames, connection close and request finish.
// Close cancels the parent first; the table walk still invokes this method so
// listeners installed before parent cancellation cannot be left behind.
func (r *inboundQueueContext) cancel() {
	_ = r.cancelInternal()
}

func (r *inboundQueueContext) cancelInternal() bool {
	if !r.canceled.CompareAndSwap(false, true) {
		return false
	}
	r.mu.Lock()
	stdCtx := r.stdCtx
	stdCancel := r.stdCancel
	f := r.queueCancel
	w := r.queueWatcher
	ew := r.execWatcher
	watchClosureIssued := r.watchClosureIssued
	r.queueCancel = nil
	r.queueWatcher = nil
	r.execWatcher = nil
	r.mu.Unlock()
	if stdCancel != nil {
		stdCancel()
	}
	if ew != nil {
		ew.OnExecParentCanceled(context.Canceled)
	}
	if f != nil {
		goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskTransportRPCService, f)
	}
	if w != nil {
		goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskTransportRPCService, w.OnQueueContextCanceled)
	}
	return stdCtx == nil && stdCancel == nil && f == nil && w == nil && ew == nil && !watchClosureIssued
}

const (
	inboundBudgetActive   uint32 = 0
	inboundBudgetCanceled uint32 = 1
	inboundBudgetExpired  uint32 = 2
)

// budgetedInboundContext implements context.Context, rpc.QueueCancellationOwner,
// rpc.ExecCancellationOwner, rpc.RequestFinisher, and rpc.ReusableRequestFinisher
// for inbound requests with a positive caller budget. Standard Finish() never
// recycles the context so direct callers retaining ctx stay memory-safe;
// FinishReusable() recycles into the Conn-scoped free list only when no external
// cancel, expiry, Done() observation, or handler escape occurred.
type budgetedInboundContext struct {
	conn     *Conn
	id       uint64
	deadline time.Time

	// externalClaimed is guarded by conn.inboundMu and latched by CancelInbound
	// before unlocking so FinishReusable never recycles a concurrently canceled
	// context whose doCancel() may still be in flight.
	externalClaimed bool

	state atomic.Uint32
	// mu serializes timer setup/stop, lazy stdCtx creation, and queue/exec watcher
	// attach/detach against cancellation or deadline expiry.
	mu                 sync.Mutex
	timer              *connBudgetTimer
	stdCtx             context.Context
	stdCancel          context.CancelFunc
	queueWatcher       rpc.QueueCancelWatcher
	watchInstalled     bool
	execWatcher        rpc.ExecCancelWatcher
	execWatchInstalled bool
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

func (r *budgetedInboundContext) startTimer(budget time.Duration, bt *connBudgetTimer) {
	if bt == nil {
		bt = &connBudgetTimer{}
	}
	r.mu.Lock()
	if r.state.Load() == inboundBudgetActive {
		bt.arm(r, budget)
		r.timer = bt
		r.mu.Unlock()
		return
	}
	r.mu.Unlock()
	// Already terminated before arming; recycle unused timer if it was already created.
	if bt.t != nil {
		r.conn.returnBudgetTimer(bt)
	}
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

// InstallExecWatcher installs a zero-allocation execution cancellation watcher
// without materializing stdCtx or touching conn.ctx's cancel mutex.
func (r *budgetedInboundContext) InstallExecWatcher(w rpc.ExecCancelWatcher) rpc.ExecWatchStatus {
	if w == nil {
		return rpc.ExecWatchUnsupported
	}
	r.mu.Lock()
	if r.execWatchInstalled {
		r.mu.Unlock()
		return rpc.ExecWatchUnsupported
	}
	if r.state.Load() != inboundBudgetActive || r.conn.ctx.Err() != nil {
		r.mu.Unlock()
		return rpc.ExecWatchAlreadyDone
	}
	r.execWatchInstalled = true
	r.execWatcher = w
	r.mu.Unlock()
	return rpc.ExecWatchInstalled
}

// DetachExecWatcher detaches the execution watcher if it has not fired and
// reports true only when the watcher was still active before detaching.
func (r *budgetedInboundContext) DetachExecWatcher() bool {
	r.mu.Lock()
	pending := r.execWatcher != nil
	r.execWatcher = nil
	r.mu.Unlock()
	return pending
}

// Finish removes this request from the connection's tracking table, cancels it,
// and returns any stopped budget timer to the connection pool under one lock.
// It never recycles the context itself so callers retaining ctx stay safe.
func (r *budgetedInboundContext) Finish() {
	bt, _ := r.terminateInternal(inboundBudgetCanceled)
	c := r.conn
	c.inboundMu.Lock()
	if cur, ok := c.inboundRequests[r.id]; ok && cur.budgetOwner == r {
		delete(c.inboundRequests, r.id)
	}
	if bt != nil && !c.budgetTimersClosed && len(c.budgetTimerPool) < maxConnBudgetTimerPool {
		c.budgetTimerPool = append(c.budgetTimerPool, bt)
	}
	c.inboundMu.Unlock()
}

// FinishReusable removes this request from the connection's tracking table and
// returns both the stopped budget timer and the budgetedInboundContext itself
// to Conn-scoped pools when no external cancel, expiry, Done() observation, or
// pending watcher raced with completion.
func (r *budgetedInboundContext) FinishReusable() {
	bt, safeRecycle := r.terminateInternal(inboundBudgetCanceled)
	c := r.conn
	c.inboundMu.Lock()
	if cur, ok := c.inboundRequests[r.id]; ok && cur.budgetOwner == r {
		delete(c.inboundRequests, r.id)
	}
	if bt != nil && !c.budgetTimersClosed && len(c.budgetTimerPool) < maxConnBudgetTimerPool {
		c.budgetTimerPool = append(c.budgetTimerPool, bt)
	}
	if safeRecycle && !r.externalClaimed && !c.budgetTimersClosed && len(c.budgetCtxPool) < maxConnBudgetCtxPool {
		r.id = 0
		r.deadline = time.Time{}
		r.externalClaimed = false
		r.watchInstalled = false
		r.execWatchInstalled = false
		r.state.Store(inboundBudgetActive)
		c.budgetCtxPool = append(c.budgetCtxPool, r)
	}
	c.inboundMu.Unlock()
}

func (r *budgetedInboundContext) cancel() {
	if bt, _ := r.terminateInternal(inboundBudgetCanceled); bt != nil {
		r.conn.returnBudgetTimer(bt)
	}
}

func (r *budgetedInboundContext) expire() {
	if bt, _ := r.terminateInternal(inboundBudgetExpired); bt != nil {
		r.conn.returnBudgetTimer(bt)
	}
}

func (r *budgetedInboundContext) terminateInternal(target uint32) (*connBudgetTimer, bool) {
	if !r.state.CompareAndSwap(inboundBudgetActive, target) {
		return nil, false
	}
	r.mu.Lock()
	bt := r.timer
	r.timer = nil
	stdCtx := r.stdCtx
	stdCancel := r.stdCancel
	w := r.queueWatcher
	ew := r.execWatcher
	r.queueWatcher = nil
	r.execWatcher = nil
	r.mu.Unlock()
	var reusable *connBudgetTimer
	if bt != nil && bt.disarm() {
		reusable = bt
	}
	if stdCancel != nil {
		stdCancel()
	}
	if ew != nil {
		err := context.Canceled
		if target == inboundBudgetExpired {
			err = context.DeadlineExceeded
		}
		ew.OnExecParentCanceled(err)
	}
	if w != nil {
		goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskTransportRPCService, w.OnQueueContextCanceled)
	}
	safeRecycle := reusable != nil && stdCtx == nil && stdCancel == nil && w == nil && ew == nil
	return reusable, safeRecycle
}

func (c *Conn) returnBudgetTimer(bt *connBudgetTimer) {
	if c == nil || bt == nil {
		return
	}
	c.inboundMu.Lock()
	if !c.budgetTimersClosed && len(c.budgetTimerPool) < maxConnBudgetTimerPool {
		c.budgetTimerPool = append(c.budgetTimerPool, bt)
	}
	c.inboundMu.Unlock()
}

var (
	_ rpc.QueueCancellationOwner  = (*inboundQueueContext)(nil)
	_ rpc.ExecCancellationOwner   = (*inboundQueueContext)(nil)
	_ rpc.RequestFinisher         = (*inboundQueueContext)(nil)
	_ rpc.ReusableRequestFinisher = (*inboundQueueContext)(nil)
	_ rpc.QueueCancellationOwner  = (*budgetedInboundContext)(nil)
	_ rpc.ExecCancellationOwner   = (*budgetedInboundContext)(nil)
	_ rpc.RequestFinisher         = (*budgetedInboundContext)(nil)
	_ rpc.ReusableRequestFinisher = (*budgetedInboundContext)(nil)
)
