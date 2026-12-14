package delivery

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

const (
	planDeadlineActive   uint32 = 0
	planDeadlineCanceled uint32 = 1
	planDeadlineExpired  uint32 = 2

	planDeadlineUnarmed uint32 = 0
	planDeadlineArming  uint32 = 1
	planDeadlineReady   uint32 = 2

	maxPlanDeadlineTimers = 64
)

var closedPlanDeadlineDone = func() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}()

type planDeadlineLocalTimerNotifier interface {
	InstallLocalTimerNotify(notify func()) (parentDone <-chan struct{}, installed bool, alreadyDone bool)
	DetachLocalTimerNotify()
}

// planDeadlineTimer wraps one reusable time.AfterFunc timer owned by a
// delivery.Runtime's planDeadlinePool. It is recycled only when timer.Stop()
// returns true so no concurrent timer firing can observe a reassigned target.
type planDeadlineTimer struct {
	mu     sync.Mutex
	t      *time.Timer
	target *planDeadlineContext
}

func (pt *planDeadlineTimer) arm(target *planDeadlineContext, d time.Duration) {
	pt.mu.Lock()
	pt.target = target
	if pt.t == nil {
		pt.t = time.AfterFunc(d, pt.fire)
	} else {
		pt.t.Reset(d)
	}
	pt.mu.Unlock()
}

func (pt *planDeadlineTimer) disarm() bool {
	pt.mu.Lock()
	stopped := pt.t != nil && pt.t.Stop()
	pt.target = nil
	pt.mu.Unlock()
	return stopped
}

func (pt *planDeadlineTimer) stopForClose() {
	pt.mu.Lock()
	if pt.t != nil {
		pt.t.Stop()
	}
	pt.target = nil
	pt.mu.Unlock()
}

func (pt *planDeadlineTimer) fire() {
	pt.mu.Lock()
	target := pt.target
	pt.target = nil
	pt.mu.Unlock()
	if target != nil {
		target.terminate(planDeadlineExpired, false)
	}
}

// planDeadlinePool is an instance-scoped timer pool embedded in delivery.Runtime
// to avoid per-plan context.WithTimeout / time.AfterFunc / Done() / CancelFunc
// allocations. drain() stops and drops all pooled timers during Runtime.Stop
// while keeping the pool reusable across Stop/Start cycles.
type planDeadlinePool struct {
	mu     sync.Mutex
	timers []*planDeadlineTimer
}

func (p *planDeadlinePool) acquire(parent context.Context, timeout time.Duration) *planDeadlineContext {
	if parent == nil {
		parent = context.Background()
	}
	deadline := time.Now().Add(timeout)
	if parentDeadline, ok := parent.Deadline(); ok && parentDeadline.Before(deadline) {
		deadline = parentDeadline
	}
	dc := &planDeadlineContext{
		pool:     p,
		parent:   parent,
		deadline: deadline,
	}
	if parent.Err() != nil {
		dc.state.Store(planDeadlineCanceled)
	} else if !time.Now().Before(deadline) {
		dc.state.Store(planDeadlineExpired)
	}
	return dc
}

func (p *planDeadlinePool) getTimer() *planDeadlineTimer {
	if p == nil {
		return &planDeadlineTimer{}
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
	return &planDeadlineTimer{}
}

func (p *planDeadlinePool) releaseTimer(pt *planDeadlineTimer) {
	if pt == nil {
		return
	}
	if !pt.disarm() || p == nil {
		return
	}
	p.mu.Lock()
	if len(p.timers) < maxPlanDeadlineTimers {
		p.timers = append(p.timers, pt)
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	pt.stopForClose()
}

func (p *planDeadlinePool) drain() {
	if p == nil {
		return
	}
	p.mu.Lock()
	timers := p.timers
	p.timers = nil
	p.mu.Unlock()
	for _, pt := range timers {
		pt.stopForClose()
	}
}

// planDeadlineContext implements context.Context with lazy Done() creation and
// zero-allocation InstallLocalTimerNotify / InstallCancelNotify wake hooks.
// Instances remain unpooled so retained contexts stay memory-safe after cancel.
type planDeadlineContext struct {
	pool       *planDeadlinePool
	parent     context.Context
	deadline   time.Time
	state      atomic.Uint32
	armedState atomic.Uint32

	mu                 sync.Mutex
	done               chan struct{}
	closed             bool
	timer              *planDeadlineTimer
	stopParent         func() bool
	parentLCN          planDeadlineLocalTimerNotifier
	cancelFromParentFn func()
	notify             func()
}

func (c *planDeadlineContext) Deadline() (time.Time, bool) {
	return c.deadline, true
}

func (c *planDeadlineContext) Value(key any) any {
	return c.parent.Value(key)
}

func (c *planDeadlineContext) Err() error {
	switch c.state.Load() {
	case planDeadlineExpired:
		return context.DeadlineExceeded
	case planDeadlineCanceled:
		if err := c.parent.Err(); err != nil {
			return err
		}
		return context.Canceled
	}
	if err := c.parent.Err(); err != nil {
		c.state.CompareAndSwap(planDeadlineActive, planDeadlineCanceled)
		return err
	}
	if !time.Now().Before(c.deadline) {
		c.state.CompareAndSwap(planDeadlineActive, planDeadlineExpired)
		return context.DeadlineExceeded
	}
	return nil
}

func (c *planDeadlineContext) Done() <-chan struct{} {
	if c.state.Load() != planDeadlineActive {
		return closedPlanDeadlineDone
	}
	if c.parent.Err() != nil {
		c.state.CompareAndSwap(planDeadlineActive, planDeadlineCanceled)
		return closedPlanDeadlineDone
	}
	remaining := time.Until(c.deadline)
	if remaining <= 0 {
		c.state.CompareAndSwap(planDeadlineActive, planDeadlineExpired)
		return closedPlanDeadlineDone
	}
	c.mu.Lock()
	if c.done != nil {
		done := c.done
		c.mu.Unlock()
		return done
	}
	if c.armedState.Load() == planDeadlineUnarmed {
		c.armedState.Store(planDeadlineArming)
	}
	if c.state.Load() != planDeadlineActive {
		c.done = closedPlanDeadlineDone
		c.closed = true
		c.armedState.Store(planDeadlineReady)
		c.mu.Unlock()
		return closedPlanDeadlineDone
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
	c.armedState.Store(planDeadlineReady)
	c.mu.Unlock()
	return done
}

// InstallLocalTimerNotify arms only the pooled plan timer and returns
// parent.Done() directly (or chains into parent.InstallLocalTimerNotify when
// supported) so downstream RPC calls avoid Done() and context.AfterFunc allocs.
func (c *planDeadlineContext) InstallLocalTimerNotify(notify func()) (parentDone <-chan struct{}, installed bool, alreadyDone bool) {
	if notify == nil {
		return nil, false, false
	}
	if c.state.Load() != planDeadlineActive {
		return nil, false, true
	}
	if c.parent.Err() != nil {
		c.state.CompareAndSwap(planDeadlineActive, planDeadlineCanceled)
		return nil, false, true
	}
	remaining := time.Until(c.deadline)
	if remaining <= 0 {
		c.state.CompareAndSwap(planDeadlineActive, planDeadlineExpired)
		return nil, false, true
	}
	c.mu.Lock()
	if c.notify != nil {
		c.mu.Unlock()
		return nil, false, false
	}
	if c.armedState.Load() == planDeadlineUnarmed {
		c.armedState.Store(planDeadlineArming)
	}
	if c.state.Load() != planDeadlineActive {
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
		lcn      planDeadlineLocalTimerNotifier
		cancelFn func()
	)
	if p, ok := c.parent.(planDeadlineLocalTimerNotifier); ok {
		lcn = p
		if c.cancelFromParentFn == nil {
			c.cancelFromParentFn = c.cancelFromParent
		}
		cancelFn = c.cancelFromParentFn
	}
	c.armedState.Store(planDeadlineReady)
	c.mu.Unlock()

	if lcn != nil {
		gpDone, parentInstalled, parentAlreadyDone := lcn.InstallLocalTimerNotify(cancelFn)
		if parentAlreadyDone {
			c.terminate(planDeadlineCanceled, true)
			return nil, false, true
		}
		if parentInstalled {
			c.mu.Lock()
			if c.state.Load() != planDeadlineActive || c.notify == nil {
				wasDone := c.state.Load() != planDeadlineActive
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

// DetachLocalTimerNotify clears the wake callback under c.mu and detaches any
// chained parent local-timer notifier outside c.mu.
func (c *planDeadlineContext) DetachLocalTimerNotify() {
	c.mu.Lock()
	c.notify = nil
	parentLCN := c.parentLCN
	c.parentLCN = nil
	c.mu.Unlock()
	if parentLCN != nil {
		parentLCN.DetachLocalTimerNotify()
	}
}

// InstallCancelNotify registers one non-blocking wake callback for both
// timeout expiry and parent cancellation without allocating a Done() channel.
func (c *planDeadlineContext) InstallCancelNotify(notify func()) (installed bool, alreadyDone bool) {
	if notify == nil {
		return false, false
	}
	if c.state.Load() != planDeadlineActive {
		return false, true
	}
	if c.parent.Err() != nil {
		c.state.CompareAndSwap(planDeadlineActive, planDeadlineCanceled)
		return false, true
	}
	remaining := time.Until(c.deadline)
	if remaining <= 0 {
		c.state.CompareAndSwap(planDeadlineActive, planDeadlineExpired)
		return false, true
	}
	c.mu.Lock()
	if c.notify != nil {
		c.mu.Unlock()
		return false, false
	}
	if c.armedState.Load() == planDeadlineUnarmed {
		c.armedState.Store(planDeadlineArming)
	}
	if c.state.Load() != planDeadlineActive {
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
	c.armedState.Store(planDeadlineReady)
	c.mu.Unlock()
	return true, false
}

// DetachCancelNotify clears the installed wake callback under c.mu.
func (c *planDeadlineContext) DetachCancelNotify() {
	c.mu.Lock()
	c.notify = nil
	c.mu.Unlock()
}

func (c *planDeadlineContext) cancel() {
	if c == nil {
		return
	}
	c.terminate(planDeadlineCanceled, false)
}

func (c *planDeadlineContext) cancelFromParent() {
	c.terminate(planDeadlineCanceled, true)
}

func (c *planDeadlineContext) terminate(next uint32, fromParent bool) {
	c.state.CompareAndSwap(planDeadlineActive, next)
	if c.armedState.Load() == planDeadlineUnarmed {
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
