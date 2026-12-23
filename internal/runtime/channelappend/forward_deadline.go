package channelappend

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

const (
	forwardDeadlineActive   uint32 = 0
	forwardDeadlineCanceled uint32 = 1
	forwardDeadlineExpired  uint32 = 2

	forwardDeadlineUnarmed uint32 = 0
	forwardDeadlineArming  uint32 = 1
	forwardDeadlineReady   uint32 = 2

	maxForwardDeadlineTimers   = 512
	maxForwardDeadlineContexts = 1024
)

var closedForwardDeadlineDone = func() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}()

type forwardDeadlineLocalTimerNotifier interface {
	InstallLocalTimerNotify(notify func()) (parentDone <-chan struct{}, installed bool, alreadyDone bool)
	DetachLocalTimerNotify()
}

// forwardDeadlineTimer wraps one reusable time.AfterFunc timer owned by a
// forwardDeadlinePool. It is recycled only when timer.Stop() returns true so no
// concurrent firing can observe a reassigned context.
type forwardDeadlineTimer struct {
	mu     sync.Mutex
	t      *time.Timer
	target *forwardDeadlineContext
}

func (pt *forwardDeadlineTimer) arm(target *forwardDeadlineContext, d time.Duration) {
	pt.mu.Lock()
	pt.target = target
	if pt.t == nil {
		pt.t = time.AfterFunc(d, pt.fire)
	} else {
		pt.t.Reset(d)
	}
	pt.mu.Unlock()
}

func (pt *forwardDeadlineTimer) disarm() bool {
	pt.mu.Lock()
	stopped := pt.t != nil && pt.t.Stop()
	pt.target = nil
	pt.mu.Unlock()
	return stopped
}

func (pt *forwardDeadlineTimer) stopForClose() {
	pt.mu.Lock()
	if pt.t != nil {
		pt.t.Stop()
	}
	pt.target = nil
	pt.mu.Unlock()
}

func (pt *forwardDeadlineTimer) fire() {
	pt.mu.Lock()
	target := pt.target
	pt.target = nil
	pt.mu.Unlock()
	if target != nil {
		target.terminate(forwardDeadlineExpired, false)
	}
}

// forwardDeadlinePool is a Router-scoped pool of forwardDeadlineContext and
// timer instances so remote forwarding attempts avoid context.WithTimeout,
// context.AfterFunc, and Done() channel allocations while preserving full
// isolation per Router (including inside testing/synctest bubbles).
type forwardDeadlinePool struct {
	mu     sync.Mutex
	closed bool
	timers []*forwardDeadlineTimer
	ctxs   []*forwardDeadlineContext
}

func (p *forwardDeadlinePool) acquire(parent context.Context, deadline time.Time) *forwardDeadlineContext {
	if parent == nil {
		parent = context.Background()
	}
	var dc *forwardDeadlineContext
	if p != nil {
		p.mu.Lock()
		if !p.closed {
			if n := len(p.ctxs); n > 0 {
				dc = p.ctxs[n-1]
				p.ctxs[n-1] = nil
				p.ctxs = p.ctxs[:n-1]
			}
		}
		p.mu.Unlock()
	}
	if dc == nil {
		dc = &forwardDeadlineContext{}
		dc.cancelFromParentFn = dc.cancelFromParent
	}
	dc.pool = p
	dc.parent = parent
	dc.deadline = deadline
	dc.armedState.Store(forwardDeadlineUnarmed)
	dc.doneObserved.Store(false)
	if parent.Err() != nil {
		dc.state.Store(forwardDeadlineCanceled)
	} else if !time.Now().Before(deadline) {
		dc.state.Store(forwardDeadlineExpired)
	} else {
		dc.state.Store(forwardDeadlineActive)
	}
	return dc
}

func (p *forwardDeadlinePool) putContext(c *forwardDeadlineContext) {
	if p == nil || c == nil {
		return
	}
	p.mu.Lock()
	if !p.closed && len(p.ctxs) < maxForwardDeadlineContexts {
		p.ctxs = append(p.ctxs, c)
	}
	p.mu.Unlock()
}

func (p *forwardDeadlinePool) getTimer() *forwardDeadlineTimer {
	if p == nil {
		return &forwardDeadlineTimer{}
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
	return &forwardDeadlineTimer{}
}

func (p *forwardDeadlinePool) releaseTimer(pt *forwardDeadlineTimer) {
	_ = p.releaseTimerAndReport(pt)
}

func (p *forwardDeadlinePool) releaseTimerAndReport(pt *forwardDeadlineTimer) bool {
	if pt == nil {
		return true
	}
	if !pt.disarm() {
		return false
	}
	if p == nil {
		return true
	}
	p.mu.Lock()
	if !p.closed && len(p.timers) < maxForwardDeadlineTimers {
		p.timers = append(p.timers, pt)
		p.mu.Unlock()
		return true
	}
	p.mu.Unlock()
	pt.stopForClose()
	return true
}

// forwardDeadlineContext bounds one remote forwarding attempt independently of
// the caller's longer deadline while chaining InstallLocalTimerNotify into the
// parent context without materializing parent.Done() or breaking caller pool
// recycling.
type forwardDeadlineContext struct {
	pool         *forwardDeadlinePool
	parent       context.Context
	deadline     time.Time
	state        atomic.Uint32
	armedState   atomic.Uint32
	doneObserved atomic.Bool

	mu                 sync.Mutex
	done               chan struct{}
	closed             bool
	timer              *forwardDeadlineTimer
	stopParent         func() bool
	parentLCN          forwardDeadlineLocalTimerNotifier
	cancelFromParentFn func()
	notify             func()
}

func (c *forwardDeadlineContext) Deadline() (time.Time, bool) {
	return c.deadline, true
}

func (c *forwardDeadlineContext) Value(key any) any {
	return c.parent.Value(key)
}

// LocalTimerParent exposes the parent context so downstream trace/RPC layers
// can inspect parent ownership without materializing Done().
func (c *forwardDeadlineContext) LocalTimerParent() context.Context {
	return c.parent
}

func (c *forwardDeadlineContext) Err() error {
	switch c.state.Load() {
	case forwardDeadlineExpired:
		return context.DeadlineExceeded
	case forwardDeadlineCanceled:
		if err := c.parent.Err(); err != nil {
			return err
		}
		return context.Canceled
	}
	if err := c.parent.Err(); err != nil {
		c.state.CompareAndSwap(forwardDeadlineActive, forwardDeadlineCanceled)
		return err
	}
	if !time.Now().Before(c.deadline) {
		c.state.CompareAndSwap(forwardDeadlineActive, forwardDeadlineExpired)
		return context.DeadlineExceeded
	}
	return nil
}

func (c *forwardDeadlineContext) Done() <-chan struct{} {
	c.doneObserved.Store(true)
	if c.state.Load() != forwardDeadlineActive {
		return closedForwardDeadlineDone
	}
	if c.parent.Err() != nil {
		c.state.CompareAndSwap(forwardDeadlineActive, forwardDeadlineCanceled)
		return closedForwardDeadlineDone
	}
	remaining := time.Until(c.deadline)
	if remaining <= 0 {
		c.state.CompareAndSwap(forwardDeadlineActive, forwardDeadlineExpired)
		return closedForwardDeadlineDone
	}
	c.mu.Lock()
	if c.done != nil {
		done := c.done
		c.mu.Unlock()
		return done
	}
	if c.armedState.Load() == forwardDeadlineUnarmed {
		c.armedState.Store(forwardDeadlineArming)
	}
	if c.state.Load() != forwardDeadlineActive {
		c.done = closedForwardDeadlineDone
		c.closed = true
		c.armedState.Store(forwardDeadlineReady)
		c.mu.Unlock()
		return closedForwardDeadlineDone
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
	c.armedState.Store(forwardDeadlineReady)
	c.mu.Unlock()
	return done
}

// InstallLocalTimerNotify arms the pooled forward-attempt timer and chains into
// parent.InstallLocalTimerNotify when supported so downstream transport RPCs
// avoid Done() channel and context.AfterFunc allocations.
func (c *forwardDeadlineContext) InstallLocalTimerNotify(notify func()) (parentDone <-chan struct{}, installed bool, alreadyDone bool) {
	if notify == nil {
		return nil, false, false
	}
	if c.state.Load() != forwardDeadlineActive {
		return nil, false, true
	}
	if c.parent.Err() != nil {
		c.state.CompareAndSwap(forwardDeadlineActive, forwardDeadlineCanceled)
		return nil, false, true
	}
	remaining := time.Until(c.deadline)
	if remaining <= 0 {
		c.state.CompareAndSwap(forwardDeadlineActive, forwardDeadlineExpired)
		return nil, false, true
	}
	c.mu.Lock()
	if c.notify != nil {
		c.mu.Unlock()
		return nil, false, false
	}
	if c.armedState.Load() == forwardDeadlineUnarmed {
		c.armedState.Store(forwardDeadlineArming)
	}
	if c.state.Load() != forwardDeadlineActive {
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
		lcn      forwardDeadlineLocalTimerNotifier
		cancelFn func()
	)
	if p, ok := c.parent.(forwardDeadlineLocalTimerNotifier); ok {
		lcn = p
		if c.cancelFromParentFn == nil {
			c.cancelFromParentFn = c.cancelFromParent
		}
		cancelFn = c.cancelFromParentFn
	}
	c.armedState.Store(forwardDeadlineReady)
	c.mu.Unlock()

	if lcn != nil {
		gpDone, parentInstalled, parentAlreadyDone := lcn.InstallLocalTimerNotify(cancelFn)
		if parentAlreadyDone {
			c.terminate(forwardDeadlineCanceled, true)
			return nil, false, true
		}
		if parentInstalled {
			c.mu.Lock()
			if c.state.Load() != forwardDeadlineActive || c.notify == nil {
				wasDone := c.state.Load() != forwardDeadlineActive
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
	return c.parent.Done(), true, false
}

// DetachLocalTimerNotify clears the installed wake callback under c.mu and
// detaches any chained parent local-timer notifier outside c.mu.
func (c *forwardDeadlineContext) DetachLocalTimerNotify() {
	c.mu.Lock()
	c.notify = nil
	parentLCN := c.parentLCN
	c.parentLCN = nil
	c.mu.Unlock()
	if parentLCN != nil {
		parentLCN.DetachLocalTimerNotify()
	}
}

// InstallCancelNotify registers one non-blocking wake callback for both forward
// timeout expiry and parent cancellation without allocating a Done() channel.
func (c *forwardDeadlineContext) InstallCancelNotify(notify func()) (installed bool, alreadyDone bool) {
	if notify == nil {
		return false, false
	}
	if c.state.Load() != forwardDeadlineActive {
		return false, true
	}
	if c.parent.Err() != nil {
		c.state.CompareAndSwap(forwardDeadlineActive, forwardDeadlineCanceled)
		return false, true
	}
	remaining := time.Until(c.deadline)
	if remaining <= 0 {
		c.state.CompareAndSwap(forwardDeadlineActive, forwardDeadlineExpired)
		return false, true
	}
	c.mu.Lock()
	if c.notify != nil {
		c.mu.Unlock()
		return false, false
	}
	if c.armedState.Load() == forwardDeadlineUnarmed {
		c.armedState.Store(forwardDeadlineArming)
	}
	if c.state.Load() != forwardDeadlineActive {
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
	c.armedState.Store(forwardDeadlineReady)
	c.mu.Unlock()
	return true, false
}

// DetachCancelNotify clears the installed wake callback under c.mu.
func (c *forwardDeadlineContext) DetachCancelNotify() {
	c.mu.Lock()
	c.notify = nil
	c.mu.Unlock()
}

// release cancels c and returns it to its forwardDeadlinePool only when it
// finished cleanly with no Done() observation, live non-canceled parent before
// deadline, no remaining hooks, and clean timer disarming. Any other state
// retires c permanently so late readers continue observing a terminal Context.
func (c *forwardDeadlineContext) release() {
	if c == nil {
		return
	}
	if c.pool == nil || c.doneObserved.Load() || c.parent.Err() != nil || !time.Now().Before(c.deadline) {
		c.terminate(forwardDeadlineCanceled, false)
		return
	}
	if !c.state.CompareAndSwap(forwardDeadlineActive, forwardDeadlineCanceled) {
		c.terminate(forwardDeadlineCanceled, false)
		return
	}
	if c.armedState.Load() == forwardDeadlineUnarmed {
		if c.doneObserved.Load() || c.parent.Err() != nil || !time.Now().Before(c.deadline) {
			return
		}
		pool := c.pool
		c.pool = nil
		c.parent = nil
		c.deadline = time.Time{}
		c.state.Store(forwardDeadlineActive)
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
	notify := c.notify
	c.notify = nil
	canRecycle := !c.doneObserved.Load() &&
		c.done == nil &&
		!c.closed &&
		stopParent == nil &&
		parentLCN == nil &&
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
	if stopParent != nil {
		stopParent()
	}
	timerClean := c.pool.releaseTimerAndReport(pt)
	if canRecycle && timerClean && !c.doneObserved.Load() && c.parent.Err() == nil {
		pool := c.pool
		c.pool = nil
		c.parent = nil
		c.deadline = time.Time{}
		c.armedState.Store(forwardDeadlineUnarmed)
		c.state.Store(forwardDeadlineActive)
		pool.putContext(c)
	}
}

func (c *forwardDeadlineContext) cancelFromParent() {
	c.terminate(forwardDeadlineCanceled, true)
}

func (c *forwardDeadlineContext) terminate(next uint32, fromParent bool) {
	c.state.CompareAndSwap(forwardDeadlineActive, next)
	if c.armedState.Load() == forwardDeadlineUnarmed {
		return
	}
	c.mu.Lock()
	pt := c.timer
	c.timer = nil
	stopParent := c.stopParent
	c.stopParent = nil
	parentLCN := c.parentLCN
	c.parentLCN = nil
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
	if stopParent != nil {
		stopParent()
	}
	if pt != nil {
		c.pool.releaseTimer(pt)
	}
}
