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

	maxPlanDeadlineTimers = 512
	maxPlanDeadlineCtxs   = 512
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
	ctxs   []*planDeadlineContext
}

func (p *planDeadlinePool) acquire(parent context.Context, timeout time.Duration) *planDeadlineContext {
	if parent == nil {
		parent = context.Background()
	}
	deadline := time.Now().Add(timeout)
	if parentDeadline, ok := parent.Deadline(); ok && parentDeadline.Before(deadline) {
		deadline = parentDeadline
	}
	var dc *planDeadlineContext
	if p != nil {
		p.mu.Lock()
		if n := len(p.ctxs); n > 0 {
			dc = p.ctxs[n-1]
			p.ctxs[n-1] = nil
			p.ctxs = p.ctxs[:n-1]
		}
		p.mu.Unlock()
	}
	if dc == nil {
		dc = &planDeadlineContext{}
		dc.cancelFromParentFn = dc.cancelFromParent
	}
	dc.pool = p
	dc.parent = parent
	dc.deadline = deadline
	dc.clean = false
	dc.armedState.Store(planDeadlineUnarmed)
	dc.doneObserved.Store(false)
	if parent.Err() != nil {
		dc.state.Store(planDeadlineCanceled)
	} else if !time.Now().Before(deadline) {
		dc.state.Store(planDeadlineExpired)
	} else {
		dc.state.Store(planDeadlineActive)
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
	_ = p.releaseTimerAndReport(pt)
}

func (p *planDeadlinePool) releaseTimerAndReport(pt *planDeadlineTimer) bool {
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
	if len(p.timers) < maxPlanDeadlineTimers {
		p.timers = append(p.timers, pt)
		p.mu.Unlock()
		return true
	}
	p.mu.Unlock()
	pt.stopForClose()
	return true
}

func (p *planDeadlinePool) putContext(dc *planDeadlineContext) {
	if p == nil || dc == nil {
		return
	}
	p.mu.Lock()
	if len(p.ctxs) < maxPlanDeadlineCtxs {
		p.ctxs = append(p.ctxs, dc)
	}
	p.mu.Unlock()
}

func (p *planDeadlinePool) drain() {
	if p == nil {
		return
	}
	p.mu.Lock()
	timers := p.timers
	p.timers = nil
	clear(p.ctxs)
	p.ctxs = nil
	p.mu.Unlock()
	for _, pt := range timers {
		pt.stopForClose()
	}
}

const (
	planDeadlineMaxNotifies = 4
)

// planDeadlineContext implements context.Context with lazy Done() creation and
// zero-allocation InstallLocalTimerNotifyToken / InstallLocalTimerNotify /
// InstallCancelNotify wake hooks. Instances remain unpooled so retained
// contexts stay memory-safe after cancel.
type planDeadlineContext struct {
	pool         *planDeadlinePool
	parent       context.Context
	deadline     time.Time
	clean        bool
	state        atomic.Uint32
	armedState   atomic.Uint32
	doneObserved atomic.Bool

	mu                 sync.Mutex
	done               chan struct{}
	closed             bool
	timer              *planDeadlineTimer
	stopParent         func() bool
	parentLCN          planDeadlineLocalTimerNotifier
	parentLCNDone      <-chan struct{}
	parentLCNChained   bool
	parentLCNInFlight  bool
	cancelFromParentFn func()
	notifies           [planDeadlineMaxNotifies]func()
	notifyGens         [planDeadlineMaxNotifies]uint32
	activeNotifies     int
	singleToken        uint64
	cancelToken        uint64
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
	c.doneObserved.Store(true)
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

// InstallLocalTimerNotifyToken registers one concurrent non-blocking wake
// callback in an inline slot (up to 4 concurrent waiters per plan context) so
// parallel leader/owner RPCs sharing one planDeadlineContext avoid Done() and
// context.AfterFunc allocations.
func (c *planDeadlineContext) InstallLocalTimerNotifyToken(notify func()) (parentDone <-chan struct{}, token uint64, installed bool, alreadyDone bool) {
	if notify == nil {
		return nil, 0, false, false
	}
	if c.state.Load() != planDeadlineActive {
		return nil, 0, false, true
	}
	if c.parent.Err() != nil {
		c.state.CompareAndSwap(planDeadlineActive, planDeadlineCanceled)
		return nil, 0, false, true
	}
	remaining := time.Until(c.deadline)
	if remaining <= 0 {
		c.state.CompareAndSwap(planDeadlineActive, planDeadlineExpired)
		return nil, 0, false, true
	}
	c.mu.Lock()
	if c.armedState.Load() == planDeadlineUnarmed {
		c.armedState.Store(planDeadlineArming)
	}
	if c.state.Load() != planDeadlineActive {
		c.mu.Unlock()
		return nil, 0, false, true
	}
	slot := -1
	for i := range c.notifies {
		if c.notifies[i] == nil {
			slot = i
			break
		}
	}
	if slot < 0 {
		c.mu.Unlock()
		return nil, 0, false, false
	}
	if c.timer == nil {
		pt := c.pool.getTimer()
		c.timer = pt
		pt.arm(c, remaining)
	}
	c.notifies[slot] = notify
	c.notifyGens[slot]++
	token = (uint64(c.notifyGens[slot]) << 8) | uint64(slot+1)
	c.activeNotifies++
	if c.parentLCNChained {
		gpDone := c.parentLCNDone
		c.armedState.Store(planDeadlineReady)
		c.mu.Unlock()
		return gpDone, token, true, false
	}
	var (
		lcn      planDeadlineLocalTimerNotifier
		cancelFn func()
	)
	if !c.parentLCNInFlight {
		if p, ok := c.parent.(planDeadlineLocalTimerNotifier); ok {
			c.parentLCNInFlight = true
			lcn = p
			if c.cancelFromParentFn == nil {
				c.cancelFromParentFn = c.cancelFromParent
			}
			cancelFn = c.cancelFromParentFn
		}
	}
	c.armedState.Store(planDeadlineReady)
	c.mu.Unlock()

	if lcn != nil {
		gpDone, parentInstalled, parentAlreadyDone := lcn.InstallLocalTimerNotify(cancelFn)
		if parentAlreadyDone {
			c.mu.Lock()
			c.parentLCNInFlight = false
			c.mu.Unlock()
			c.terminate(planDeadlineCanceled, true)
			return nil, 0, false, true
		}
		if parentInstalled {
			c.mu.Lock()
			c.parentLCNInFlight = false
			if c.state.Load() != planDeadlineActive || c.activeNotifies == 0 {
				wasDone := c.state.Load() != planDeadlineActive
				c.mu.Unlock()
				lcn.DetachLocalTimerNotify()
				if wasDone {
					return nil, 0, false, true
				}
				return nil, 0, false, false
			}
			c.parentLCN = lcn
			c.parentLCNDone = gpDone
			c.parentLCNChained = true
			c.mu.Unlock()
			return gpDone, token, true, false
		}
		c.mu.Lock()
		c.parentLCNInFlight = false
		c.mu.Unlock()
	}
	return c.parent.Done(), token, true, false
}

// DetachLocalTimerNotifyToken clears the exact token-matched wake callback
// under c.mu and detaches any chained parent notifier once the last waiter leaves.
func (c *planDeadlineContext) DetachLocalTimerNotifyToken(token uint64) {
	if token == 0 {
		return
	}
	slot := int(token&0xff) - 1
	gen := uint32(token >> 8)
	if slot < 0 || slot >= planDeadlineMaxNotifies {
		return
	}
	c.mu.Lock()
	var parentLCN planDeadlineLocalTimerNotifier
	if c.notifyGens[slot] == gen && c.notifies[slot] != nil {
		c.notifies[slot] = nil
		if c.activeNotifies > 0 {
			c.activeNotifies--
		}
		if c.activeNotifies == 0 && c.parentLCN != nil {
			parentLCN = c.parentLCN
			c.parentLCN = nil
			c.parentLCNDone = nil
			c.parentLCNChained = false
		}
	}
	c.mu.Unlock()
	if parentLCN != nil {
		parentLCN.DetachLocalTimerNotify()
	}
}

// InstallLocalTimerNotify arms only the pooled plan timer and returns
// parent.Done() directly (or chains into parent.InstallLocalTimerNotify when
// supported) so downstream RPC calls avoid Done() and context.AfterFunc allocs.
func (c *planDeadlineContext) InstallLocalTimerNotify(notify func()) (parentDone <-chan struct{}, installed bool, alreadyDone bool) {
	c.mu.Lock()
	if c.singleToken != 0 {
		c.mu.Unlock()
		return nil, false, false
	}
	c.mu.Unlock()
	parentDone, tok, ok, done := c.InstallLocalTimerNotifyToken(notify)
	if !ok {
		return nil, false, done
	}
	c.mu.Lock()
	if c.singleToken != 0 || c.state.Load() != planDeadlineActive {
		wasDone := c.state.Load() != planDeadlineActive
		c.mu.Unlock()
		c.DetachLocalTimerNotifyToken(tok)
		return nil, false, wasDone
	}
	c.singleToken = tok
	c.mu.Unlock()
	return parentDone, true, false
}

// DetachLocalTimerNotify clears the single-waiter wake callback under c.mu and
// detaches any chained parent local-timer notifier when no waiters remain.
func (c *planDeadlineContext) DetachLocalTimerNotify() {
	c.mu.Lock()
	tok := c.singleToken
	c.singleToken = 0
	c.mu.Unlock()
	c.DetachLocalTimerNotifyToken(tok)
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
	if c.cancelToken != 0 {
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
	slot := -1
	for i := range c.notifies {
		if c.notifies[i] == nil {
			slot = i
			break
		}
	}
	if slot < 0 {
		c.mu.Unlock()
		return false, false
	}
	if c.timer == nil {
		pt := c.pool.getTimer()
		c.timer = pt
		pt.arm(c, remaining)
	}
	if c.stopParent == nil && c.parent.Done() != nil {
		c.stopParent = context.AfterFunc(c.parent, c.cancelFromParent)
	}
	c.notifies[slot] = notify
	c.notifyGens[slot]++
	c.cancelToken = (uint64(c.notifyGens[slot]) << 8) | uint64(slot+1)
	c.activeNotifies++
	c.armedState.Store(planDeadlineReady)
	c.mu.Unlock()
	return true, false
}

// DetachCancelNotify clears the installed cancel-notify wake callback under c.mu.
func (c *planDeadlineContext) DetachCancelNotify() {
	c.mu.Lock()
	tok := c.cancelToken
	c.cancelToken = 0
	c.mu.Unlock()
	c.DetachLocalTimerNotifyToken(tok)
}

func (c *planDeadlineContext) cancel() {
	if c == nil {
		return
	}
	c.terminate(planDeadlineCanceled, false)
}

func (c *planDeadlineContext) markClean() {
	if c != nil {
		c.clean = true
	}
}

func (c *planDeadlineContext) releaseIfClean() {
	if c == nil {
		return
	}
	if !c.clean {
		c.cancel()
		return
	}
	c.release()
}

// release cancels c and recycles it into its planDeadlinePool ONLY when c
// completed cleanly with no Done() observation, live non-canceled parent before
// deadline, no concurrent expiry/cancel, no remaining active notify
// tokens/parent hooks, and clean timer disarming.
func (c *planDeadlineContext) release() {
	if c == nil {
		return
	}
	if c.pool == nil || c.doneObserved.Load() || c.parent.Err() != nil || !time.Now().Before(c.deadline) {
		c.terminate(planDeadlineCanceled, false)
		return
	}
	if !c.state.CompareAndSwap(planDeadlineActive, planDeadlineCanceled) {
		c.terminate(planDeadlineCanceled, false)
		return
	}
	if c.armedState.Load() == planDeadlineUnarmed {
		if c.doneObserved.Load() || c.parent.Err() != nil {
			return
		}
		pool := c.pool
		c.pool = nil
		c.parent = nil
		c.deadline = time.Time{}
		c.clean = false
		c.state.Store(planDeadlineActive)
		pool.putContext(c)
		return
	}
	c.mu.Lock()
	pt := c.timer
	c.timer = nil
	stopParent := c.stopParent
	c.stopParent = nil
	var parentLCN planDeadlineLocalTimerNotifier
	hadParentHook := c.parentLCNChained || c.parentLCNInFlight
	if c.parentLCNChained {
		parentLCN = c.parentLCN
		c.parentLCN = nil
		c.parentLCNDone = nil
		c.parentLCNChained = false
	}
	var notifies [planDeadlineMaxNotifies]func()
	hasNotifies := c.activeNotifies > 0
	if hasNotifies {
		notifies = c.notifies
		c.notifies = [planDeadlineMaxNotifies]func(){}
		c.activeNotifies = 0
	}
	c.singleToken = 0
	c.cancelToken = 0
	canRecycle := !c.doneObserved.Load() &&
		c.done == nil &&
		!c.closed &&
		stopParent == nil &&
		!hadParentHook &&
		!hasNotifies &&
		c.parent.Err() == nil &&
		time.Now().Before(c.deadline)
	for _, fn := range notifies {
		if fn != nil {
			fn()
		}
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
		c.clean = false
		c.parentLCN = nil
		c.parentLCNDone = nil
		c.armedState.Store(planDeadlineUnarmed)
		c.state.Store(planDeadlineActive)
		pool.putContext(c)
	}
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
	c.parentLCNDone = nil
	c.parentLCNChained = false
	var notifies [planDeadlineMaxNotifies]func()
	copy(notifies[:], c.notifies[:])
	c.notifies = [planDeadlineMaxNotifies]func(){}
	c.activeNotifies = 0
	c.singleToken = 0
	c.cancelToken = 0
	if !c.closed && c.done != nil {
		c.closed = true
		close(c.done)
	}
	c.mu.Unlock()

	for _, fn := range notifies {
		if fn != nil {
			fn()
		}
	}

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
