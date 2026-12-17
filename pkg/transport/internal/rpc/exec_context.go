package rpc

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

const (
	execContextActive   uint32 = 0
	execContextCanceled uint32 = 1
	execContextExpired  uint32 = 2

	execFlagHasDeadline uint8 = 1 << iota
	execFlagDeadlineFromParent
	execFlagWatchOwnerService
	execFlagRecyclable

	serviceExecShardCount   = 8
	maxServiceExecTimerPool = 512
	minServiceExecTimerPool = 8
	maxServiceExecCtxPool   = 512
	minServiceExecCtxPool   = 16
)

var closedServiceExecDone = func() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

type serviceExecShard struct {
	mu      sync.Mutex
	stopped bool
	head    *serviceExecArmed
	tail    *serviceExecArmed
}

// serviceExecTimer reuses a single Service-scoped AfterFunc timer across
// handler invocations without allocating a timer or callback closure per RPC.
// Recycling happens only when timer.Stop() returns true, guaranteeing no
// concurrent callback can observe a reassigned target.
type serviceExecTimer struct {
	mu     sync.Mutex
	t      *time.Timer
	target *serviceExecContext
}

func (pt *serviceExecTimer) arm(target *serviceExecContext, d time.Duration) {
	pt.mu.Lock()
	pt.target = target
	if pt.t == nil {
		pt.t = time.AfterFunc(d, pt.fire)
	} else {
		pt.t.Reset(d)
	}
	pt.mu.Unlock()
}

func (pt *serviceExecTimer) disarm() bool {
	pt.mu.Lock()
	stopped := pt.t != nil && pt.t.Stop()
	pt.target = nil
	pt.mu.Unlock()
	return stopped
}

func (pt *serviceExecTimer) fire() {
	pt.mu.Lock()
	target := pt.target
	pt.target = nil
	pt.mu.Unlock()
	if target != nil {
		target.onExpire()
	}
}

func (s *Service) attachExecContext(arm *serviceExecArmed) bool {
	idx := uint8(s.execShardSeq.Add(1)) & (serviceExecShardCount - 1)
	shard := &s.execCtxShards[idx]
	shard.mu.Lock()
	if shard.stopped {
		shard.mu.Unlock()
		return false
	}
	arm.serviceShard = idx
	arm.servicePrev = shard.tail
	arm.serviceNext = nil
	if shard.tail != nil {
		shard.tail.serviceNext = arm
	} else {
		shard.head = arm
	}
	shard.tail = arm
	arm.inServiceList = true
	shard.mu.Unlock()
	return true
}

func (s *Service) detachExecContext(arm *serviceExecArmed) bool {
	shard := &s.execCtxShards[arm.serviceShard]
	shard.mu.Lock()
	if !arm.inServiceList {
		shard.mu.Unlock()
		return false
	}
	if arm.servicePrev != nil {
		arm.servicePrev.serviceNext = arm.serviceNext
	} else {
		shard.head = arm.serviceNext
	}
	if arm.serviceNext != nil {
		arm.serviceNext.servicePrev = arm.servicePrev
	} else {
		shard.tail = arm.servicePrev
	}
	arm.servicePrev = nil
	arm.serviceNext = nil
	arm.inServiceList = false
	shard.mu.Unlock()
	return true
}

func (s *Service) cancelExecContexts() {
	for i := range s.execCtxShards {
		shard := &s.execCtxShards[i]
		shard.mu.Lock()
		shard.stopped = true
		head := shard.head
		shard.head = nil
		shard.tail = nil
		for cur := head; cur != nil; cur = cur.serviceNext {
			cur.inServiceList = false
			cur.servicePrev = nil
		}
		shard.mu.Unlock()
		for cur := head; cur != nil; {
			next := cur.serviceNext
			cur.serviceNext = nil
			cur.ownerCtx.terminate(execContextCanceled)
			cur = next
		}
	}
}

func (s *Service) execTimerPoolLimit() int {
	limit := s.opts.Concurrency * 2
	if limit < minServiceExecTimerPool {
		limit = minServiceExecTimerPool
	}
	if limit > maxServiceExecTimerPool {
		limit = maxServiceExecTimerPool
	}
	return limit
}

func (s *Service) acquireExecTimer(d time.Duration, target *serviceExecContext) *serviceExecTimer {
	var pt *serviceExecTimer
	s.execTimerMu.Lock()
	if n := len(s.execTimerPool); n > 0 {
		pt = s.execTimerPool[n-1]
		s.execTimerPool[n-1] = nil
		s.execTimerPool = s.execTimerPool[:n-1]
	}
	s.execTimerMu.Unlock()
	if pt == nil {
		pt = &serviceExecTimer{}
	}
	pt.arm(target, d)
	return pt
}

func (s *Service) releaseExecTimer(pt *serviceExecTimer) bool {
	if pt == nil {
		return true
	}
	if !pt.disarm() {
		return false
	}
	limit := s.execTimerPoolLimit()
	s.execTimerMu.Lock()
	if !s.execTimersClosed && len(s.execTimerPool) < limit {
		s.execTimerPool = append(s.execTimerPool, pt)
	}
	s.execTimerMu.Unlock()
	return true
}

func (s *Service) execCtxPoolLimit() int {
	limit := s.opts.Concurrency * 2
	if limit < minServiceExecCtxPool {
		limit = minServiceExecCtxPool
	}
	if limit > maxServiceExecCtxPool {
		limit = maxServiceExecCtxPool
	}
	return limit
}

// pooledExecContext pairs a serviceExecContext with its embedded inlineArmed
// state for audited synchronous services (ServiceOptions.RecycleExecContext),
// eliminating both context and armed-state heap allocations on the hot path.
type pooledExecContext struct {
	ctx         serviceExecContext
	inlineArmed serviceExecArmed
}

func (s *Service) acquireExecContext(parent, serviceCtx context.Context, timeout time.Duration) *serviceExecContext {
	var (
		deadline time.Time
		flags    uint8
	)
	if parentDeadline, ok := parent.Deadline(); ok {
		deadline = parentDeadline
		flags |= execFlagHasDeadline | execFlagDeadlineFromParent
	}
	if timeout > 0 {
		d := time.Now().Add(timeout)
		if flags&execFlagHasDeadline == 0 || d.Before(deadline) {
			deadline = d
			flags = (flags | execFlagHasDeadline) &^ execFlagDeadlineFromParent
		}
	}
	if serviceCtx != nil {
		if serviceCtx == s.ctx {
			flags |= execFlagWatchOwnerService
		} else {
			return newServiceExecContextWithOwner(parent, serviceCtx, s, timeout)
		}
	}
	var pe *pooledExecContext
	s.execTimerMu.Lock()
	if !s.execTimersClosed {
		if n := len(s.execCtxPool); n > 0 {
			pe = s.execCtxPool[n-1]
			s.execCtxPool[n-1] = nil
			s.execCtxPool = s.execCtxPool[:n-1]
		}
	}
	closed := s.execTimersClosed
	s.execTimerMu.Unlock()
	if closed {
		return newServiceExecContextWithOwner(parent, serviceCtx, s, timeout)
	}
	if pe == nil {
		pe = &pooledExecContext{}
		pe.ctx.pooled = pe
		pe.inlineArmed.ownerCtx = &pe.ctx
	}
	c := &pe.ctx
	c.parent = parent
	c.deadline = deadline
	c.owner = s
	c.flags = flags | execFlagRecyclable
	c.armed.Store(nil)
	c.state.Store(execContextActive)
	return c
}

func (s *Service) putExecContext(pe *pooledExecContext) {
	if s == nil || pe == nil {
		return
	}
	limit := s.execCtxPoolLimit()
	s.execTimerMu.Lock()
	if !s.execTimersClosed && len(s.execCtxPool) < limit {
		s.execCtxPool = append(s.execCtxPool, pe)
	}
	s.execTimerMu.Unlock()
}

func (s *Service) closeExecTimers() {
	s.execTimerMu.Lock()
	s.execTimersClosed = true
	s.execTimerPool = nil
	s.execCtxPool = nil
	s.execTimerMu.Unlock()
}

// serviceExecArmed holds the lazily allocated cancellation, watcher, and timer
// state for a serviceExecContext whose Done() channel was requested (or for
// ownerless contexts carrying a custom serviceCtx).
type serviceExecArmed struct {
	ownerCtx *serviceExecContext

	// serviceShard, inServiceList, servicePrev, and serviceNext are protected
	// by owner.execCtxShards[serviceShard].mu.
	serviceShard  uint8
	inServiceList bool
	servicePrev   *serviceExecArmed
	serviceNext   *serviceExecArmed

	// customServiceCtx is immutable after construction and non-nil only when
	// serviceCtx != owner.ctx (e.g. unit tests constructing without an owner).
	customServiceCtx context.Context

	mu             sync.Mutex
	armedWatchers  bool
	done           chan struct{}
	notify         func()
	timer          *time.Timer
	pooledTimer    *serviceExecTimer
	parentOwner    ExecCancellationOwner
	serviceWatched bool
	stopParent     func() bool
	stopService    func() bool
}

// serviceExecContext implements context.Context for a single RPC handler
// invocation with lazy Done() channel, timer, and parent cancellation hooks.
// Armed-only fields live in serviceExecArmed so unarmed handlers stay compact.
// Instances are pooled only when ServiceOptions.RecycleExecContext is enabled
// (non-nil pooled back-pointer) and are retired to GC on any Done() observation,
// panic, or concurrent cancel/expiry/stop race.
type serviceExecContext struct {
	parent   context.Context
	deadline time.Time
	owner    *Service
	pooled   *pooledExecContext
	// state and armed use a Dekker pattern so finish() avoids mu on the common
	// path where Done() was never invoked.
	armed atomic.Pointer[serviceExecArmed]
	state atomic.Uint32
	flags uint8
}

func newServiceExecContext(parent, serviceCtx context.Context, timeout time.Duration) *serviceExecContext {
	return newServiceExecContextWithOwner(parent, serviceCtx, nil, timeout)
}

func newServiceExecContextWithOwner(parent, serviceCtx context.Context, owner *Service, timeout time.Duration) *serviceExecContext {
	var (
		deadline time.Time
		flags    uint8
	)
	if parentDeadline, ok := parent.Deadline(); ok {
		deadline = parentDeadline
		flags |= execFlagHasDeadline | execFlagDeadlineFromParent
	}
	if timeout > 0 {
		d := time.Now().Add(timeout)
		if flags&execFlagHasDeadline == 0 || d.Before(deadline) {
			deadline = d
			flags = (flags | execFlagHasDeadline) &^ execFlagDeadlineFromParent
		}
	}
	var customServiceCtx context.Context
	if serviceCtx != nil {
		if owner != nil && serviceCtx == owner.ctx {
			flags |= execFlagWatchOwnerService
		} else {
			customServiceCtx = serviceCtx
		}
	}
	pe := &pooledExecContext{
		ctx: serviceExecContext{
			parent:   parent,
			deadline: deadline,
			owner:    owner,
			flags:    flags,
		},
	}
	c := &pe.ctx
	c.pooled = pe
	pe.inlineArmed.ownerCtx = c
	if customServiceCtx != nil {
		pe.inlineArmed.customServiceCtx = customServiceCtx
		c.armed.Store(&pe.inlineArmed)
	}
	return c
}

func (c *serviceExecContext) serviceContext() context.Context {
	if c.flags&execFlagWatchOwnerService != 0 && c.owner != nil {
		return c.owner.ctx
	}
	if arm := c.armed.Load(); arm != nil {
		return arm.customServiceCtx
	}
	return nil
}

func (c *serviceExecContext) Deadline() (time.Time, bool) {
	return c.deadline, c.flags&execFlagHasDeadline != 0
}

func (c *serviceExecContext) Value(key any) any {
	return c.parent.Value(key)
}

func (c *serviceExecContext) Err() error {
	switch c.state.Load() {
	case execContextCanceled:
		return context.Canceled
	case execContextExpired:
		return context.DeadlineExceeded
	}
	if err := c.parent.Err(); err != nil {
		return err
	}
	if sctx := c.serviceContext(); sctx != nil {
		if err := sctx.Err(); err != nil {
			return err
		}
	}
	if c.flags&execFlagHasDeadline != 0 && !time.Now().Before(c.deadline) {
		c.terminate(execContextExpired)
		return context.DeadlineExceeded
	}
	return nil
}

func (c *serviceExecContext) getOrCreateArmed() *serviceExecArmed {
	arm := c.armed.Load()
	if arm != nil {
		return arm
	}
	var cand *serviceExecArmed
	if c.pooled != nil {
		cand = &c.pooled.inlineArmed
	} else {
		cand = &serviceExecArmed{ownerCtx: c}
	}
	if c.armed.CompareAndSwap(nil, cand) {
		return cand
	}
	return c.armed.Load()
}

// armWatchersLocked installs parent/service cancellation hooks and the service
// timeout timer once while arm.mu is held. Returns false if the context is
// already terminated (unlocking arm.mu and triggering termination as needed).
func (c *serviceExecContext) armWatchersLocked(arm *serviceExecArmed) bool {
	// Dekker check: c.armed is visible before this state load, while terminate
	// updates state before loading c.armed.
	if c.state.Load() != execContextActive {
		arm.mu.Unlock()
		return false
	}
	if err := c.parent.Err(); err != nil {
		arm.mu.Unlock()
		c.terminateWithError(err)
		return false
	}
	serviceCtx := c.serviceContext()
	if serviceCtx != nil {
		if err := serviceCtx.Err(); err != nil {
			arm.mu.Unlock()
			c.terminateWithError(err)
			return false
		}
	}
	var remaining time.Duration
	if c.flags&execFlagHasDeadline != 0 {
		remaining = time.Until(c.deadline)
		if remaining <= 0 {
			arm.mu.Unlock()
			c.terminate(execContextExpired)
			return false
		}
	}
	if !arm.armedWatchers {
		ownerIsParent := c.owner != nil && c.parent == c.owner.ctx
		ownerIsService := c.owner != nil && serviceCtx == c.owner.ctx
		if ownerIsParent || ownerIsService {
			if !c.owner.attachExecContext(arm) {
				arm.mu.Unlock()
				c.terminate(execContextCanceled)
				return false
			}
			arm.serviceWatched = true
		}
		if !ownerIsParent && c.parent != nil {
			if parentOwner, ok := c.parent.(ExecCancellationOwner); ok {
				switch parentOwner.InstallExecWatcher(c) {
				case ExecWatchInstalled:
					arm.parentOwner = parentOwner
				case ExecWatchAlreadyDone:
					err := c.parent.Err()
					if err == nil {
						err = context.Canceled
					}
					arm.mu.Unlock()
					c.terminateWithError(err)
					return false
				default:
					if c.parent.Done() != nil {
						arm.stopParent = context.AfterFunc(c.parent, c.onParentDone)
					}
				}
			} else if c.parent.Done() != nil {
				arm.stopParent = context.AfterFunc(c.parent, c.onParentDone)
			}
		}
		if serviceCtx != nil && serviceCtx != c.parent && !ownerIsService && serviceCtx.Done() != nil {
			arm.stopService = context.AfterFunc(serviceCtx, c.onServiceDone)
		}
		if c.flags&execFlagHasDeadline != 0 && c.flags&execFlagDeadlineFromParent == 0 {
			if c.owner != nil {
				arm.pooledTimer = c.owner.acquireExecTimer(remaining, c)
			} else {
				arm.timer = time.AfterFunc(remaining, c.onExpire)
			}
		}
		arm.armedWatchers = true
	}
	return true
}

func (c *serviceExecContext) Done() <-chan struct{} {
	if c.Err() != nil {
		return closedServiceExecDone
	}
	arm := c.getOrCreateArmed()
	arm.mu.Lock()
	if !c.armWatchersLocked(arm) {
		return closedServiceExecDone
	}
	if arm.done == nil {
		arm.done = make(chan struct{})
	}
	ch := arm.done
	arm.mu.Unlock()
	return ch
}

// InstallCancelNotify registers a single non-blocking wake callback without
// allocating a Done() channel. Callers must invoke DetachCancelNotify before
// recycling their wait target.
func (c *serviceExecContext) InstallCancelNotify(notify func()) (installed bool, alreadyDone bool) {
	if notify == nil {
		return false, false
	}
	if c.Err() != nil {
		return false, true
	}
	arm := c.getOrCreateArmed()
	arm.mu.Lock()
	if arm.notify != nil {
		arm.mu.Unlock()
		return false, false
	}
	if !c.armWatchersLocked(arm) {
		return false, true
	}
	arm.notify = notify
	arm.mu.Unlock()
	return true, false
}

// DetachCancelNotify unregisters the wake callback under arm.mu so terminate()
// cannot invoke it after DetachCancelNotify returns.
func (c *serviceExecContext) DetachCancelNotify() {
	arm := c.armed.Load()
	if arm == nil {
		return
	}
	arm.mu.Lock()
	arm.notify = nil
	arm.mu.Unlock()
}

// OnExecParentCanceled implements ExecCancelWatcher for zero-allocation parent
// cancellation propagation.
func (c *serviceExecContext) OnExecParentCanceled(err error) {
	c.terminateWithError(err)
}

func (c *serviceExecContext) finish() {
	c.finishWithPanic(false)
}

func (c *serviceExecContext) finishWithPanic(panicked bool) {
	if !c.state.CompareAndSwap(execContextActive, execContextCanceled) {
		return
	}
	canRecycle := !panicked && c.flags&execFlagRecyclable != 0 && c.pooled != nil && c.owner != nil
	arm := c.armed.Load()
	if arm == nil {
		if canRecycle {
			owner := c.owner
			pe := c.pooled
			c.parent = nil
			c.deadline = time.Time{}
			c.owner = nil
			c.flags = 0
			c.state.Store(execContextActive)
			owner.putExecContext(pe)
		}
		return
	}
	safe := c.cleanupArmed(arm, canRecycle)
	if safe {
		owner := c.owner
		pe := c.pooled
		arm.armedWatchers = false
		arm.serviceShard = 0
		c.armed.Store(nil)
		c.parent = nil
		c.deadline = time.Time{}
		c.owner = nil
		c.flags = 0
		c.state.Store(execContextActive)
		owner.putExecContext(pe)
	}
}

func (c *serviceExecContext) onExpire() {
	c.terminate(execContextExpired)
}

func (c *serviceExecContext) onParentDone() {
	c.terminateWithError(c.parent.Err())
}

func (c *serviceExecContext) onServiceDone() {
	if sctx := c.serviceContext(); sctx != nil {
		c.terminateWithError(sctx.Err())
		return
	}
	c.terminate(execContextCanceled)
}

func (c *serviceExecContext) terminateWithError(err error) {
	if errors.Is(err, context.DeadlineExceeded) {
		c.terminate(execContextExpired)
		return
	}
	c.terminate(execContextCanceled)
}

func (c *serviceExecContext) terminate(target uint32) {
	if !c.state.CompareAndSwap(execContextActive, target) {
		return
	}
	arm := c.armed.Load()
	if arm == nil {
		return
	}
	c.cleanupArmed(arm, false)
}

func (c *serviceExecContext) cleanupArmed(arm *serviceExecArmed, checkRecyclable bool) bool {
	arm.mu.Lock()
	done := arm.done
	notify := arm.notify
	arm.notify = nil
	if notify != nil {
		notify()
	}
	timer := arm.timer
	pooledTimer := arm.pooledTimer
	parentOwner := arm.parentOwner
	serviceWatched := arm.serviceWatched
	stopParent := arm.stopParent
	stopService := arm.stopService
	customServiceCtx := arm.customServiceCtx
	arm.timer = nil
	arm.pooledTimer = nil
	arm.parentOwner = nil
	arm.serviceWatched = false
	arm.stopParent = nil
	arm.stopService = nil
	arm.mu.Unlock()
	safe := checkRecyclable && done == nil && timer == nil && customServiceCtx == nil && notify == nil
	if pooledTimer != nil {
		if !c.owner.releaseExecTimer(pooledTimer) {
			safe = false
		}
	}
	if timer != nil {
		timer.Stop()
	}
	if parentOwner != nil {
		if !parentOwner.DetachExecWatcher() {
			safe = false
		}
	}
	if stopParent != nil {
		if !stopParent() {
			safe = false
		}
	}
	if serviceWatched {
		if !c.owner.detachExecContext(arm) {
			safe = false
		}
	}
	if stopService != nil {
		if !stopService() {
			safe = false
		}
	}
	if done != nil {
		close(done)
	}
	return safe
}

var _ ExecCancelWatcher = (*serviceExecContext)(nil)
