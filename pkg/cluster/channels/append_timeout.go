package channels

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

const (
	appendTimeoutActive   uint32 = 0
	appendTimeoutCanceled uint32 = 1
	appendTimeoutExpired  uint32 = 2

	appendTimeoutUnarmed uint32 = 0
	appendTimeoutArming  uint32 = 1
	appendTimeoutReady   uint32 = 2

	maxAppendTimeoutTimers = 256
	maxAppendTimeoutCtxs   = 256
)

var closedAppendTimeoutDone = func() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}()

// appendTimeoutTimer wraps one reusable time.AfterFunc timer owned by an
// appendTimeoutPool. It is recycled only when timer.Stop() returns true so no
// concurrent timer firing can observe a reassigned target.
type appendTimeoutTimer struct {
	mu     sync.Mutex
	t      *time.Timer
	target *appendTimeoutContext
}

func (pt *appendTimeoutTimer) arm(target *appendTimeoutContext, d time.Duration) {
	pt.mu.Lock()
	pt.target = target
	if pt.t == nil {
		pt.t = time.AfterFunc(d, pt.fire)
	} else {
		pt.t.Reset(d)
	}
	pt.mu.Unlock()
}

func (pt *appendTimeoutTimer) disarm() bool {
	pt.mu.Lock()
	stopped := pt.t != nil && pt.t.Stop()
	pt.target = nil
	pt.mu.Unlock()
	return stopped
}

func (pt *appendTimeoutTimer) stopForClose() {
	pt.mu.Lock()
	if pt.t != nil {
		pt.t.Stop()
	}
	pt.target = nil
	pt.mu.Unlock()
}

func (pt *appendTimeoutTimer) fire() {
	pt.mu.Lock()
	target := pt.target
	pt.target = nil
	pt.mu.Unlock()
	if target != nil {
		target.terminate(appendTimeoutExpired, false)
	}
}

// appendTimeoutPool is an instance-scoped timer pool embedded in channels.Service
// to avoid per-append context.WithTimeout / time.AfterFunc / Done() allocations.
// Its zero value is ready for use and close() stops and drops all pooled timers.
type appendTimeoutPool struct {
	mu     sync.Mutex
	closed bool
	timers []*appendTimeoutTimer
	ctxs   []*appendTimeoutContext
}

// acquire returns an appendTimeoutContext bounding parent to timeout, or nil
// when parent is already canceled or already carries an equal/tighter deadline.
func (p *appendTimeoutPool) acquire(parent context.Context, timeout time.Duration) *appendTimeoutContext {
	if parent == nil {
		parent = context.Background()
	}
	if parent.Err() != nil {
		return nil
	}
	deadline := time.Now().Add(timeout)
	if parentDeadline, ok := parent.Deadline(); ok && !parentDeadline.After(deadline) {
		return nil
	}
	var tc *appendTimeoutContext
	if p != nil {
		p.mu.Lock()
		if !p.closed {
			if n := len(p.ctxs); n > 0 {
				tc = p.ctxs[n-1]
				p.ctxs[n-1] = nil
				p.ctxs = p.ctxs[:n-1]
			}
		}
		p.mu.Unlock()
	}
	if tc == nil {
		tc = &appendTimeoutContext{}
		tc.cancelFromParentFn = tc.cancelFromParent
	}
	tc.pool = p
	tc.parent = parent
	tc.deadline = deadline
	tc.clean = false
	tc.state.Store(appendTimeoutActive)
	tc.armedState.Store(appendTimeoutUnarmed)
	tc.doneObserved.Store(false)
	return tc
}

func (p *appendTimeoutPool) getTimer() *appendTimeoutTimer {
	if p == nil {
		return &appendTimeoutTimer{}
	}
	p.mu.Lock()
	if n := len(p.timers); n > 0 {
		pt := p.timers[n-1]
		p.timers[n-1] = nil
		p.timers = p.timers[:n-1]
		p.mu.Unlock()
		return pt
	}
	p.mu.Unlock()
	return &appendTimeoutTimer{}
}

func (p *appendTimeoutPool) releaseTimer(pt *appendTimeoutTimer) {
	_ = p.releaseTimerAndReport(pt)
}

func (p *appendTimeoutPool) releaseTimerAndReport(pt *appendTimeoutTimer) bool {
	if pt == nil {
		return true
	}
	if !pt.disarm() {
		return false
	}
	if p == nil {
		pt.stopForClose()
		return true
	}
	p.mu.Lock()
	if !p.closed && len(p.timers) < maxAppendTimeoutTimers {
		p.timers = append(p.timers, pt)
		p.mu.Unlock()
		return true
	}
	p.mu.Unlock()
	pt.stopForClose()
	return true
}

func (p *appendTimeoutPool) putContext(tc *appendTimeoutContext) {
	if p == nil || tc == nil {
		return
	}
	p.mu.Lock()
	if !p.closed && len(p.ctxs) < maxAppendTimeoutCtxs {
		p.ctxs = append(p.ctxs, tc)
	}
	p.mu.Unlock()
}

func (p *appendTimeoutPool) close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.closed = true
	timers := p.timers
	p.timers = nil
	clear(p.ctxs)
	p.ctxs = nil
	p.mu.Unlock()
	for _, pt := range timers {
		pt.stopForClose()
	}
}

// localTimerCancelNotifyContext is the optional zero-allocation chaining hook
// shared across internal deadline/timeout contexts.
type localTimerCancelNotifyContext interface {
	InstallLocalTimerNotify(notify func()) (parentDone <-chan struct{}, installed bool, alreadyDone bool)
	DetachLocalTimerNotify()
}

// cancelNotifyContext is the optional single-waiter cancel notification hook
// implemented by serviceExecContext and sibling timeout/deadline contexts.
type cancelNotifyContext interface {
	InstallCancelNotify(notify func()) (installed bool, alreadyDone bool)
	DetachCancelNotify()
}

// appendTimeoutContext implements context.Context with lazy Done() creation and
// zero-allocation timer wake hooks. Clean synchronous callers may recycle it via
// release(); any Done() observation, direct cancel(), expiry/cancel race, or
// uncleared notify hook retires the instance to GC.
type appendTimeoutContext struct {
	pool         *appendTimeoutPool
	parent       context.Context
	deadline     time.Time
	clean        bool
	state        atomic.Uint32
	armedState   atomic.Uint32
	doneObserved atomic.Bool

	mu                 sync.Mutex
	done               chan struct{}
	closed             bool
	timer              *appendTimeoutTimer
	stopParent         func() bool
	parentLCN          localTimerCancelNotifyContext
	parentCN           cancelNotifyContext
	cancelFromParentFn func()
	notify             func()
}

func (c *appendTimeoutContext) Deadline() (time.Time, bool) {
	return c.deadline, true
}

func (c *appendTimeoutContext) Value(key any) any {
	return c.parent.Value(key)
}

func (c *appendTimeoutContext) Err() error {
	switch c.state.Load() {
	case appendTimeoutExpired:
		return context.DeadlineExceeded
	case appendTimeoutCanceled:
		if err := c.parent.Err(); err != nil {
			return err
		}
		return context.Canceled
	}
	if err := c.parent.Err(); err != nil {
		c.state.CompareAndSwap(appendTimeoutActive, appendTimeoutCanceled)
		return err
	}
	if !time.Now().Before(c.deadline) {
		c.state.CompareAndSwap(appendTimeoutActive, appendTimeoutExpired)
		return context.DeadlineExceeded
	}
	return nil
}

func (c *appendTimeoutContext) Done() <-chan struct{} {
	c.doneObserved.Store(true)
	if c.state.Load() != appendTimeoutActive {
		return closedAppendTimeoutDone
	}
	if c.parent.Err() != nil {
		c.state.CompareAndSwap(appendTimeoutActive, appendTimeoutCanceled)
		return closedAppendTimeoutDone
	}
	remaining := time.Until(c.deadline)
	if remaining <= 0 {
		c.state.CompareAndSwap(appendTimeoutActive, appendTimeoutExpired)
		return closedAppendTimeoutDone
	}
	c.mu.Lock()
	if c.done != nil {
		done := c.done
		c.mu.Unlock()
		return done
	}
	if c.armedState.Load() == appendTimeoutUnarmed {
		c.armedState.Store(appendTimeoutArming)
	}
	if c.state.Load() != appendTimeoutActive {
		c.done = closedAppendTimeoutDone
		c.closed = true
		c.armedState.Store(appendTimeoutReady)
		c.mu.Unlock()
		return closedAppendTimeoutDone
	}
	if c.timer == nil {
		pt := c.pool.getTimer()
		c.timer = pt
		pt.arm(c, remaining)
	}
	if c.stopParent == nil && c.parent.Done() != nil {
		c.stopParent = context.AfterFunc(c.parent, c.cancelFromParent)
	}
	done := make(chan struct{})
	c.done = done
	c.armedState.Store(appendTimeoutReady)
	c.mu.Unlock()
	return done
}

// InstallLocalTimerNotify arms only the pooled timeout timer and returns
// parent.Done() directly (or chains into parent.InstallLocalTimerNotify when
// supported) so single-waiter selects observe both timer expiry and parent
// cancellation without allocating a child Done() channel or context.AfterFunc.
func (c *appendTimeoutContext) InstallLocalTimerNotify(notify func()) (parentDone <-chan struct{}, installed bool, alreadyDone bool) {
	if notify == nil {
		return nil, false, false
	}
	if c.state.Load() != appendTimeoutActive {
		return nil, false, true
	}
	if c.parent.Err() != nil {
		c.state.CompareAndSwap(appendTimeoutActive, appendTimeoutCanceled)
		return nil, false, true
	}
	remaining := time.Until(c.deadline)
	if remaining <= 0 {
		c.state.CompareAndSwap(appendTimeoutActive, appendTimeoutExpired)
		return nil, false, true
	}
	c.mu.Lock()
	if c.notify != nil {
		c.mu.Unlock()
		return nil, false, false
	}
	if c.armedState.Load() == appendTimeoutUnarmed {
		c.armedState.Store(appendTimeoutArming)
	}
	if c.state.Load() != appendTimeoutActive {
		c.mu.Unlock()
		return nil, false, true
	}
	if c.timer == nil {
		pt := c.pool.getTimer()
		c.timer = pt
		pt.arm(c, remaining)
	}
	c.notify = notify
	var (
		lcn      localTimerCancelNotifyContext
		cn       cancelNotifyContext
		cancelFn func()
	)
	if p, ok := c.parent.(localTimerCancelNotifyContext); ok {
		lcn = p
		if c.cancelFromParentFn == nil {
			c.cancelFromParentFn = c.cancelFromParent
		}
		cancelFn = c.cancelFromParentFn
	} else if p, ok := c.parent.(cancelNotifyContext); ok {
		cn = p
		if c.cancelFromParentFn == nil {
			c.cancelFromParentFn = c.cancelFromParent
		}
		cancelFn = c.cancelFromParentFn
	}
	c.armedState.Store(appendTimeoutReady)
	c.mu.Unlock()

	if lcn != nil {
		gpDone, parentInstalled, parentAlreadyDone := lcn.InstallLocalTimerNotify(cancelFn)
		if parentAlreadyDone {
			c.terminate(appendTimeoutCanceled, true)
			return nil, false, true
		}
		if parentInstalled {
			c.mu.Lock()
			if c.state.Load() != appendTimeoutActive || c.notify == nil {
				wasDone := c.state.Load() != appendTimeoutActive
				c.notify = nil
				c.mu.Unlock()
				lcn.DetachLocalTimerNotify()
				return nil, false, wasDone
			}
			c.parentLCN = lcn
			c.mu.Unlock()
			return gpDone, true, false
		}
	}
	if cn != nil {
		parentInstalled, parentAlreadyDone := cn.InstallCancelNotify(cancelFn)
		if parentAlreadyDone {
			c.terminate(appendTimeoutCanceled, true)
			return nil, false, true
		}
		if parentInstalled {
			c.mu.Lock()
			if c.state.Load() != appendTimeoutActive || c.notify == nil {
				wasDone := c.state.Load() != appendTimeoutActive
				c.notify = nil
				c.mu.Unlock()
				cn.DetachCancelNotify()
				return nil, false, wasDone
			}
			c.parentCN = cn
			c.mu.Unlock()
			return nil, true, false
		}
	}
	return c.parent.Done(), true, false
}

// DetachLocalTimerNotify clears the wake callback under c.mu and detaches any
// chained parent notifier outside c.mu so terminate cannot invoke notify after
// DetachLocalTimerNotify returns and lock order stays acyclic.
func (c *appendTimeoutContext) DetachLocalTimerNotify() {
	c.mu.Lock()
	c.notify = nil
	parentLCN := c.parentLCN
	c.parentLCN = nil
	parentCN := c.parentCN
	c.parentCN = nil
	c.mu.Unlock()
	if parentLCN != nil {
		parentLCN.DetachLocalTimerNotify()
	}
	if parentCN != nil {
		parentCN.DetachCancelNotify()
	}
}

// InstallCancelNotify registers a single non-blocking wake callback for both
// timeout expiry and parent cancellation without allocating a Done() channel.
func (c *appendTimeoutContext) InstallCancelNotify(notify func()) (installed bool, alreadyDone bool) {
	if notify == nil {
		return false, false
	}
	if c.state.Load() != appendTimeoutActive {
		return false, true
	}
	if c.parent.Err() != nil {
		c.state.CompareAndSwap(appendTimeoutActive, appendTimeoutCanceled)
		return false, true
	}
	remaining := time.Until(c.deadline)
	if remaining <= 0 {
		c.state.CompareAndSwap(appendTimeoutActive, appendTimeoutExpired)
		return false, true
	}
	c.mu.Lock()
	if c.notify != nil {
		c.mu.Unlock()
		return false, false
	}
	if c.armedState.Load() == appendTimeoutUnarmed {
		c.armedState.Store(appendTimeoutArming)
	}
	if c.state.Load() != appendTimeoutActive {
		c.mu.Unlock()
		return false, true
	}
	if c.timer == nil {
		pt := c.pool.getTimer()
		c.timer = pt
		pt.arm(c, remaining)
	}
	if c.stopParent == nil && c.parent.Done() != nil {
		c.stopParent = context.AfterFunc(c.parent, c.cancelFromParent)
	}
	c.notify = notify
	c.armedState.Store(appendTimeoutReady)
	c.mu.Unlock()
	return true, false
}

// DetachCancelNotify clears the installed wake callback under c.mu.
func (c *appendTimeoutContext) DetachCancelNotify() {
	c.mu.Lock()
	c.notify = nil
	c.mu.Unlock()
}

func (c *appendTimeoutContext) cancel() {
	if c == nil {
		return
	}
	c.terminate(appendTimeoutCanceled, false)
}

func (c *appendTimeoutContext) markClean() {
	if c != nil {
		c.clean = true
	}
}

func (c *appendTimeoutContext) releaseIfClean() {
	if c == nil {
		return
	}
	if !c.clean {
		c.cancel()
		return
	}
	c.release()
}

// release cancels c and recycles it into its appendTimeoutPool ONLY when c
// completed cleanly with no Done() observation, live non-canceled parent before
// deadline, no concurrent expiry/cancel, no armed AfterFunc/notify hooks
// remaining, and clean timer disarming.
func (c *appendTimeoutContext) release() {
	if c == nil {
		return
	}
	if c.pool == nil || c.doneObserved.Load() || c.parent.Err() != nil || !time.Now().Before(c.deadline) {
		c.terminate(appendTimeoutCanceled, false)
		return
	}
	if !c.state.CompareAndSwap(appendTimeoutActive, appendTimeoutCanceled) {
		c.terminate(appendTimeoutCanceled, false)
		return
	}
	if c.armedState.Load() == appendTimeoutUnarmed {
		if c.doneObserved.Load() || c.parent.Err() != nil {
			return
		}
		pool := c.pool
		c.pool = nil
		c.parent = nil
		c.deadline = time.Time{}
		c.clean = false
		c.state.Store(appendTimeoutActive)
		pool.putContext(c)
		return
	}
	c.mu.Lock()
	pt := c.timer
	c.timer = nil
	stopParent := c.stopParent
	c.stopParent = nil
	parentLCN := c.parentLCN
	c.parentLCN = nil
	parentCN := c.parentCN
	c.parentCN = nil
	notify := c.notify
	c.notify = nil
	canRecycle := !c.doneObserved.Load() &&
		c.done == nil &&
		!c.closed &&
		stopParent == nil &&
		parentLCN == nil &&
		parentCN == nil &&
		notify == nil &&
		c.parent.Err() == nil &&
		time.Now().Before(c.deadline)
	if notify != nil {
		notify()
	}
	if !c.closed && c.done != nil {
		c.closed = true
		close(c.done)
	}
	c.mu.Unlock()

	if parentLCN != nil {
		parentLCN.DetachLocalTimerNotify()
	}
	if parentCN != nil {
		parentCN.DetachCancelNotify()
	}
	if stopParent != nil {
		stopParent()
	}
	timerClean := c.pool.releaseTimerAndReport(pt)
	if canRecycle && timerClean && !c.doneObserved.Load() && c.parent.Err() == nil {
		pool := c.pool
		c.pool = nil
		c.parent = nil
		c.deadline = time.Time{}
		c.clean = false
		c.armedState.Store(appendTimeoutUnarmed)
		c.state.Store(appendTimeoutActive)
		pool.putContext(c)
	}
}

func (c *appendTimeoutContext) cancelFromParent() {
	c.terminate(appendTimeoutCanceled, true)
}

func (c *appendTimeoutContext) terminate(next uint32, fromParent bool) {
	c.state.CompareAndSwap(appendTimeoutActive, next)
	if c.armedState.Load() == appendTimeoutUnarmed {
		return
	}
	c.mu.Lock()
	pt := c.timer
	c.timer = nil
	stopParent := c.stopParent
	c.stopParent = nil
	parentLCN := c.parentLCN
	c.parentLCN = nil
	parentCN := c.parentCN
	c.parentCN = nil
	notify := c.notify
	c.notify = nil
	if notify != nil {
		notify()
	}
	if !c.closed && c.done != nil {
		c.closed = true
		close(c.done)
	}
	c.mu.Unlock()

	if !fromParent && parentLCN != nil {
		parentLCN.DetachLocalTimerNotify()
	}
	if !fromParent && parentCN != nil {
		parentCN.DetachCancelNotify()
	}
	if stopParent != nil {
		stopParent()
	}
	if pt != nil {
		c.pool.releaseTimer(pt)
	}
}
