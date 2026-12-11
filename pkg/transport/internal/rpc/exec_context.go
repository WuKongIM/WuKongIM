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

	serviceExecShardCount   = 8
	maxServiceExecTimerPool = 64
	minServiceExecTimerPool = 8
)

var closedServiceExecDone = func() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

type serviceExecShard struct {
	mu      sync.Mutex
	stopped bool
	head    *serviceExecContext
	tail    *serviceExecContext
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

func (s *Service) attachExecContext(c *serviceExecContext) bool {
	idx := uint8(s.execShardSeq.Add(1)) & (serviceExecShardCount - 1)
	shard := &s.execCtxShards[idx]
	shard.mu.Lock()
	if shard.stopped {
		shard.mu.Unlock()
		return false
	}
	c.serviceShard = idx
	c.servicePrev = shard.tail
	c.serviceNext = nil
	if shard.tail != nil {
		shard.tail.serviceNext = c
	} else {
		shard.head = c
	}
	shard.tail = c
	c.inServiceList = true
	shard.mu.Unlock()
	return true
}

func (s *Service) detachExecContext(c *serviceExecContext) {
	shard := &s.execCtxShards[c.serviceShard]
	shard.mu.Lock()
	if !c.inServiceList {
		shard.mu.Unlock()
		return
	}
	if c.servicePrev != nil {
		c.servicePrev.serviceNext = c.serviceNext
	} else {
		shard.head = c.serviceNext
	}
	if c.serviceNext != nil {
		c.serviceNext.servicePrev = c.servicePrev
	} else {
		shard.tail = c.servicePrev
	}
	c.servicePrev = nil
	c.serviceNext = nil
	c.inServiceList = false
	shard.mu.Unlock()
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
			cur.terminate(execContextCanceled)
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

func (s *Service) releaseExecTimer(pt *serviceExecTimer) {
	if pt == nil {
		return
	}
	if !pt.disarm() {
		return
	}
	limit := s.execTimerPoolLimit()
	s.execTimerMu.Lock()
	if !s.execTimersClosed && len(s.execTimerPool) < limit {
		s.execTimerPool = append(s.execTimerPool, pt)
	}
	s.execTimerMu.Unlock()
}

func (s *Service) closeExecTimers() {
	s.execTimerMu.Lock()
	s.execTimersClosed = true
	s.execTimerPool = nil
	s.execTimerMu.Unlock()
}

// serviceExecContext implements context.Context for a single RPC handler
// invocation with lazy Done() channel, timer, and parent cancellation hooks.
// When handlers complete without calling Done(), zero timers, channels, or
// shared parent mutex acquisitions occur. Instances are never pooled.
type serviceExecContext struct {
	parent             context.Context
	serviceCtx         context.Context
	owner              *Service
	deadline           time.Time
	hasDeadline        bool
	deadlineFromParent bool

	// state and armed use a Dekker pattern so finish() avoids mu on the common
	// path where Done() was never invoked.
	state atomic.Uint32
	armed atomic.Bool

	// serviceShard, inServiceList, servicePrev, and serviceNext are protected
	// by owner.execCtxShards[serviceShard].mu.
	serviceShard  uint8
	inServiceList bool
	servicePrev   *serviceExecContext
	serviceNext   *serviceExecContext

	mu             sync.Mutex
	done           chan struct{}
	timer          *time.Timer
	pooledTimer    *serviceExecTimer
	parentOwner    ExecCancellationOwner
	serviceWatched bool
	stopParent     func() bool
	stopService    func() bool
}

func newServiceExecContext(parent, serviceCtx context.Context, timeout time.Duration) *serviceExecContext {
	return newServiceExecContextWithOwner(parent, serviceCtx, nil, timeout)
}

func newServiceExecContextWithOwner(parent, serviceCtx context.Context, owner *Service, timeout time.Duration) *serviceExecContext {
	var (
		deadline           time.Time
		hasDeadline        bool
		deadlineFromParent bool
	)
	if parentDeadline, ok := parent.Deadline(); ok {
		deadline = parentDeadline
		hasDeadline = true
		deadlineFromParent = true
	}
	if timeout > 0 {
		d := time.Now().Add(timeout)
		if !hasDeadline || d.Before(deadline) {
			deadline = d
			hasDeadline = true
			deadlineFromParent = false
		}
	}
	return &serviceExecContext{
		parent:             parent,
		serviceCtx:         serviceCtx,
		owner:              owner,
		deadline:           deadline,
		hasDeadline:        hasDeadline,
		deadlineFromParent: deadlineFromParent,
	}
}

func (c *serviceExecContext) Deadline() (time.Time, bool) {
	return c.deadline, c.hasDeadline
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
	if c.serviceCtx != nil {
		if err := c.serviceCtx.Err(); err != nil {
			return err
		}
	}
	if c.hasDeadline && !time.Now().Before(c.deadline) {
		c.terminate(execContextExpired)
		return context.DeadlineExceeded
	}
	return nil
}

func (c *serviceExecContext) Done() <-chan struct{} {
	if c.Err() != nil {
		return closedServiceExecDone
	}
	c.mu.Lock()
	c.armed.Store(true)
	if c.state.Load() != execContextActive {
		c.mu.Unlock()
		return closedServiceExecDone
	}
	if err := c.parent.Err(); err != nil {
		c.mu.Unlock()
		c.terminateWithError(err)
		return closedServiceExecDone
	}
	if c.serviceCtx != nil {
		if err := c.serviceCtx.Err(); err != nil {
			c.mu.Unlock()
			c.terminateWithError(err)
			return closedServiceExecDone
		}
	}
	var remaining time.Duration
	if c.hasDeadline {
		remaining = time.Until(c.deadline)
		if remaining <= 0 {
			c.mu.Unlock()
			c.terminate(execContextExpired)
			return closedServiceExecDone
		}
	}
	if c.done == nil {
		ownerIsParent := c.owner != nil && c.parent == c.owner.ctx
		ownerIsService := c.owner != nil && c.serviceCtx == c.owner.ctx
		if ownerIsParent || ownerIsService {
			if !c.owner.attachExecContext(c) {
				c.mu.Unlock()
				c.terminate(execContextCanceled)
				return closedServiceExecDone
			}
			c.serviceWatched = true
		}
		if !ownerIsParent && c.parent != nil {
			if parentOwner, ok := c.parent.(ExecCancellationOwner); ok {
				switch parentOwner.InstallExecWatcher(c) {
				case ExecWatchInstalled:
					c.parentOwner = parentOwner
				case ExecWatchAlreadyDone:
					err := c.parent.Err()
					if err == nil {
						err = context.Canceled
					}
					c.mu.Unlock()
					c.terminateWithError(err)
					return closedServiceExecDone
				default:
					if c.parent.Done() != nil {
						c.stopParent = context.AfterFunc(c.parent, c.onParentDone)
					}
				}
			} else if c.parent.Done() != nil {
				c.stopParent = context.AfterFunc(c.parent, c.onParentDone)
			}
		}
		if c.serviceCtx != nil && c.serviceCtx != c.parent && !ownerIsService && c.serviceCtx.Done() != nil {
			c.stopService = context.AfterFunc(c.serviceCtx, c.onServiceDone)
		}
		if c.hasDeadline && !c.deadlineFromParent {
			if c.owner != nil {
				c.pooledTimer = c.owner.acquireExecTimer(remaining, c)
			} else {
				c.timer = time.AfterFunc(remaining, c.onExpire)
			}
		}
		c.done = make(chan struct{})
	}
	ch := c.done
	c.mu.Unlock()
	return ch
}

// OnExecParentCanceled implements ExecCancelWatcher for zero-allocation parent
// cancellation propagation.
func (c *serviceExecContext) OnExecParentCanceled(err error) {
	c.terminateWithError(err)
}

func (c *serviceExecContext) finish() {
	c.terminate(execContextCanceled)
}

func (c *serviceExecContext) onExpire() {
	c.terminate(execContextExpired)
}

func (c *serviceExecContext) onParentDone() {
	c.terminateWithError(c.parent.Err())
}

func (c *serviceExecContext) onServiceDone() {
	c.terminateWithError(c.serviceCtx.Err())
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
	if !c.armed.Load() {
		return
	}
	c.mu.Lock()
	done := c.done
	timer := c.timer
	pooledTimer := c.pooledTimer
	parentOwner := c.parentOwner
	serviceWatched := c.serviceWatched
	stopParent := c.stopParent
	stopService := c.stopService
	c.timer = nil
	c.pooledTimer = nil
	c.parentOwner = nil
	c.serviceWatched = false
	c.stopParent = nil
	c.stopService = nil
	c.mu.Unlock()
	if pooledTimer != nil {
		c.owner.releaseExecTimer(pooledTimer)
	}
	if timer != nil {
		timer.Stop()
	}
	if parentOwner != nil {
		parentOwner.DetachExecWatcher()
	}
	if stopParent != nil {
		stopParent()
	}
	if serviceWatched {
		c.owner.detachExecContext(c)
	}
	if stopService != nil {
		stopService()
	}
	if done != nil {
		close(done)
	}
}

var _ ExecCancelWatcher = (*serviceExecContext)(nil)
