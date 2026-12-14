package rpc

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/observability/rpctrace"
	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/core"
)

var requestEntryPool = sync.Pool{
	New: func() any { return &requestEntry{} },
}

func getRequestEntry() *requestEntry {
	return requestEntryPool.Get().(*requestEntry)
}

func putRequestEntry(e *requestEntry) {
	*e = requestEntry{}
	requestEntryPool.Put(e)
}

// requestEntry belongs to the service queue until unlinkLocked transfers it to
// an executor or expiry owner. Link and watcher fields are protected by Service.mu.
type requestEntry struct {
	// serviceTask shares the admitted request with the executor without a second
	// allocation or ownership copy. It is submitted only after FIFO removal.
	serviceTask
	prev, next *requestEntry
	queued     bool
	// canRecycle is true only when no queue cancellation callback was installed
	// or its watcher was cleanly detached before firing, guaranteeing no
	// asynchronous OnQueueContextCanceled goroutine can touch this entry later.
	canRecycle bool
	// reqCtxRecyclable is true only when req.Context never escaped to a
	// potentially retaining handler (either !cancelRunning or an audited
	// RecycleExecContext service whose handler returned without panicking).
	reqCtxRecyclable bool
	enqueuedAt       time.Time
	// queueOwner detaches the zero-allocation fast-path cancellation watcher.
	queueOwner QueueCancellationOwner
	// stopExpiry detaches cancellation from a generic request context.
	stopExpiry func() bool
}

// OnQueueContextCanceled runs asynchronously when an unbudgeted inbound request
// context is canceled while queued.
func (e *requestEntry) OnQueueContextCanceled() {
	e.req.Dispatch.Mark(rpctrace.DispatchContextCancelCallback)
	e.service.expire(e, requestError(e.req.Context.Err()), rpctrace.DispatchPathContextExpiry)
}

// watchQueue avoids a child context and its cancellation tree for a deadline
// used only by the FIFO. Service.mu serializes registration, dequeue, and expiry.
func (e *requestEntry) watchQueue(s *Service) {
	ctx := e.req.Context
	if ctx == s.ctx {
		return
	}
	if owner, ok := ctx.(QueueCancellationOwner); ok {
		if owner.InstallQueueWatcher(e) {
			e.queueOwner = owner
			return
		}
	}
	if ctx.Done() != nil {
		// Unbudgeted inbound requests already have an explicit cancellation
		// owner. Reuse its single queue hook instead of allocating a child
		// cancellation tree. Generic contexts retain the standard path.
		callback := e.OnQueueContextCanceled
		if owner, ok := ctx.(interface{ WatchQueueCancellation(func()) func() bool }); ok {
			e.stopExpiry = owner.WatchQueueCancellation(callback)
		} else {
			e.stopExpiry = context.AfterFunc(ctx, callback)
		}
	}
}

// stopQueueWatch detaches any installed cancellation watcher and reports
// whether it is guaranteed that OnQueueContextCanceled will never run.
func (e *requestEntry) stopQueueWatch() bool {
	detached := true
	if e.queueOwner != nil {
		detached = e.queueOwner.DetachQueueWatcher()
		e.queueOwner = nil
	}
	if e.stopExpiry != nil {
		detached = e.stopExpiry() && detached
		e.stopExpiry = nil
	}
	return detached
}

func (s *Service) appendLocked(e *requestEntry) {
	e.prev = s.tail
	if s.tail != nil {
		s.tail.next = e
	} else {
		s.head = e
	}
	s.tail = e
	s.queuedItems++
	s.queuedBytes += e.req.retainedBytes
	if s.observer != nil {
		s.queueRevision = core.NextStateRevision()
	}
	if s.head == e {
		s.armQueueTimerLocked()
	}
}

func (s *Service) unlinkLocked(e *requestEntry) {
	wasHead := s.head == e
	if e.prev != nil {
		e.prev.next = e.next
	} else {
		s.head = e.next
	}
	if e.next != nil {
		e.next.prev = e.prev
	} else {
		s.tail = e.prev
	}
	e.prev = nil
	e.next = nil
	e.queued = false
	s.queuedItems--
	s.queuedBytes -= e.req.retainedBytes
	if s.observer != nil {
		s.queueRevision = core.NextStateRevision()
	}
	if wasHead {
		s.armQueueTimerLocked()
	}
}

// armQueueTimerLocked follows FIFO admission order: one fixed queue timeout
// makes the head's deadline no later than any following entry's queue deadline.
// An earlier caller deadline already has its own cancellation watcher.
func (s *Service) armQueueTimerLocked() {
	e := s.head
	if !s.stopped && e != nil && s.opts.QueueTimeout > 0 {
		deadline := e.enqueuedAt.Add(s.opts.QueueTimeout)
		callerDeadline, ok := e.req.Context.Deadline()
		if !ok || deadline.Before(callerDeadline) {
			delay := time.Until(deadline)
			if s.queueTimer == nil {
				s.queueTimer = time.AfterFunc(delay, s.expireQueueDeadline)
			} else {
				s.queueTimer.Reset(delay)
			}
			return
		}
	}
	if s.queueTimer != nil {
		s.queueTimer.Stop()
	}
}

// expireQueueDeadline tolerates a callback that started before Stop or Reset.
// The timer does not capture a request; the callback checks and unlinks the
// current head under Service.mu so no recycled entry can suffer an ABA expiry.
func (s *Service) expireQueueDeadline() {
	s.mu.Lock()
	e := s.head
	if s.stopped || e == nil {
		s.mu.Unlock()
		return
	}
	if time.Since(e.enqueuedAt) < s.opts.QueueTimeout {
		s.armQueueTimerLocked()
		s.mu.Unlock()
		return
	}
	s.expireLocked(e, core.ErrTimeout, rpctrace.DispatchPathQueueExpiry)
}

// expire releases both the FIFO position and payload even while all workers are blocked.
func (s *Service) expire(e *requestEntry, err error, path rpctrace.DispatchPath) {
	s.mu.Lock()
	if !e.queued {
		s.mu.Unlock()
		return
	}
	s.expireLocked(e, err, path)
}

func (s *Service) expireLocked(e *requestEntry, err error, path rpctrace.DispatchPath) {
	s.unlinkLocked(e)
	e.req.Dispatch.Mark(rpctrace.DispatchExpiryUnlink)
	if s.stopped {
		err = core.ErrStopped
	}
	e.canRecycle = e.stopQueueWatch()
	req := e.req
	event := s.queueEvent("expired", s.queueSnapshotLocked())
	s.mu.Unlock()
	req.Dispatch.End(path)
	s.observe(event)
	req.Dispatch.Mark(rpctrace.DispatchExpiryObserversDone)
	deliver(req, Response{Err: err})
	s.releaseRequest(req)
}

func (s *Service) nextRequest() (Request, bool) {
	for {
		s.mu.Lock()
		if s.stopped {
			s.mu.Unlock()
			return Request{}, false
		}
		e := s.head
		if e != nil {
			s.unlinkLocked(e)
			e.req.Dispatch.Mark(rpctrace.DispatchDequeue)
			err := s.beforeExecution(e.req)
			e.canRecycle = e.stopQueueWatch()
			req := e.req
			event := s.queueEvent("ok", s.queueSnapshotLocked())
			s.mu.Unlock()
			if err != nil {
				req.Dispatch.End(rpctrace.DispatchPathDequeueRejected)
			}
			s.observe(event)
			req.Dispatch.Mark(rpctrace.DispatchDequeueObserversDone)
			if err != nil {
				deliver(req, Response{Err: err})
				s.releaseRequest(req)
				continue
			}
			return req, true
		}
		s.mu.Unlock()
		select {
		case <-s.ctx.Done():
			return Request{}, false
		case <-s.queueReady:
		}
	}
}

func requestError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return core.ErrTimeout
	}
	if errors.Is(err, context.Canceled) {
		return core.ErrCanceled
	}
	return err
}
