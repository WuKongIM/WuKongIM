package rpc

import (
	"context"
	"errors"
	"fmt"
	"github.com/WuKongIM/WuKongIM/pkg/observability/rpctrace"
	"math"
	"sync"
	"sync/atomic"
	"time"

	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/core"
)

const (
	serviceStopGrace        = 100 * time.Millisecond
	serviceSubmitRetryDelay = 10 * time.Microsecond
)

// RequestFinisher cleans up connection request tracking without closure allocation.
type RequestFinisher interface {
	Finish()
}

// ReusableRequestFinisher is an optional internal extension of RequestFinisher
// invoked only when the service proves the inbound request context never escaped
// to a potentially retaining handler, allowing Conn-scoped recycling.
type ReusableRequestFinisher interface {
	FinishReusable()
}

// BorrowedResponder delivers a borrowed response synchronously without closure allocation.
type BorrowedResponder interface {
	RespondBorrowed(Response)
}

// QueueCancelWatcher receives one asynchronous queue cancellation notification.
type QueueCancelWatcher interface {
	OnQueueContextCanceled()
}

// QueueCancellationOwner installs a single zero-allocation queue cancellation hook
// without forcing lazy Done() channel materialization on the request context.
type QueueCancellationOwner interface {
	InstallQueueWatcher(QueueCancelWatcher) bool
	DetachQueueWatcher() bool
}

// ExecWatchStatus reports the outcome of installing an ExecCancelWatcher.
type ExecWatchStatus uint8

const (
	// ExecWatchUnsupported means the context cannot host another direct watcher;
	// callers should fall back to context.AfterFunc.
	ExecWatchUnsupported ExecWatchStatus = iota
	// ExecWatchInstalled means the watcher is active and must be detached via DetachExecWatcher.
	ExecWatchInstalled
	// ExecWatchAlreadyDone means the parent context is already canceled or expired.
	ExecWatchAlreadyDone
)

// ExecCancelWatcher receives one cancellation notification when the parent
// request context terminates while a handler is executing.
type ExecCancelWatcher interface {
	OnExecParentCanceled(err error)
}

// ExecCancellationOwner installs a single zero-allocation execution cancellation
// hook without forcing lazy Done() or standard cancelCtx materialization.
type ExecCancellationOwner interface {
	InstallExecWatcher(ExecCancelWatcher) ExecWatchStatus
	// DetachExecWatcher unregisters the installed watcher and reports true only
	// when it was still active (proving no concurrent parent cancellation took
	// ownership of the watcher).
	DetachExecWatcher() bool
}

// Request is one service invocation owned by the service after a successful Enqueue.
type Request struct {
	// TraceQueue spans admission through actual handler entry, including executor wait.
	TraceQueue rpctrace.Span
	// Dispatch is nil except for selected, bound server header declarations.
	Dispatch *rpctrace.DispatchRecorder
	// Context carries the connection lifetime and negotiated caller budget. Nil
	// uses the service lifetime. Running cancellation is opt-in per service.
	Context context.Context
	// Finish removes connection request tracking after an admitted request ends.
	Finish func()
	// Finisher is an allocation-free alternative to Finish.
	Finisher RequestFinisher
	// entry owns removable queue state and its admission timestamp.
	entry *requestEntry
	// retainedBytes is captured at admission and survives payload release.
	retainedBytes int64
	// Payload carries the request bytes and must be released by the service owner.
	Payload core.OwnedBuffer
	// Reply optionally receives a copied response payload and terminal handler error.
	Reply chan Response
	// RespondBorrowed receives a response whose payload is valid only during the callback.
	// It takes precedence over Reply and must copy or encode bytes before returning.
	// It runs synchronously on the terminal owner goroutine and must not block.
	RespondBorrowed func(Response)
	// Responder is an allocation-free alternative to RespondBorrowed.
	Responder BorrowedResponder
}

// Service owns a bounded queue and executor-backed pump for a registered transport service.
type Service struct {
	// ID is the registered service identifier.
	ID uint16

	// handler processes each dequeued request payload.
	handler core.Handler
	// ownedHandler optionally returns a pre-framed pooled EncodedRPCResponse.
	ownedHandler core.OwnedResponseHandler
	// opts stores normalized service limits used by enqueue and executor tasks.
	opts core.ServiceOptions
	// observer receives bounded service pressure events.
	observer core.Observer
	// executor runs dequeued handler work for this service.
	executor *Executor
	// ownExecutor reports whether Stop should release executor.
	ownExecutor bool

	// ctx is canceled by Stop to interrupt workers and cooperative handlers.
	ctx context.Context
	// cancel stops the service root context.
	cancel context.CancelFunc

	// mu protects stopped, pumpStarted, doneClosed, queuedItems, and queuedBytes while Stop races with Enqueue and pump.
	mu sync.Mutex
	// stopped rejects new requests and causes the pump to release late dequeues.
	stopped bool
	// pumpStarted reports whether the service's lazy queue pump goroutine has been launched.
	pumpStarted bool
	// doneClosed guards closing done exactly once across lazy idle stop and pump exit.
	doneClosed bool
	// queuedItems is the item count currently waiting in queue.
	queuedItems int
	// queuedBytes is the byte cost currently waiting in queue.
	queuedBytes int64
	// retainedBytes and retainedItems include queued and executing request owners.
	retainedBytes int64
	retainedItems int
	// queueRevision orders absolute queue snapshots captured under mu.
	queueRevision uint64
	// head and tail form an intrusive FIFO; expired entries can be removed in O(1).
	head, tail *requestEntry
	// queueTimer is reused for the earliest FIFO queue deadline. Service.mu
	// protects rearming; callbacks recheck the current head before expiring it.
	queueTimer *time.Timer
	// queueReady wakes the pump after admission without spawning per-request workers.
	queueReady chan struct{}
	// requestWG joins admitted owners, including concurrent queue expiry callbacks.
	requestWG sync.WaitGroup
	// inflight is the current number of handlers running for this service.
	inflight atomic.Int32
	// inflightStateMu orders physical inflight mutations and their revisions.
	inflightStateMu sync.Mutex
	// tokens bounds this service's handler concurrency on the shared executor.
	tokens chan struct{}

	// stopOnce makes Stop idempotent.
	stopOnce sync.Once
	// pumpWG waits for the queue pump goroutine to exit.
	pumpWG sync.WaitGroup
	// taskWG waits for executor tasks submitted by the pump to finish.
	taskWG sync.WaitGroup
	// done closes after the pump exits and submitted tasks finish.
	done chan struct{}

	// execShardSeq distributes armed serviceExecContext registrations across shards.
	execShardSeq atomic.Uint32
	// execCtxShards tracks armed serviceExecContexts without locking s.ctx.
	execCtxShards [serviceExecShardCount]serviceExecShard
	// execTimerMu protects the bounded Service-local timeout timer and pooled
	// execution-context free lists. Keeping both scoped to this Service
	// preserves testing/synctest bubbles.
	execTimerMu      sync.Mutex
	execTimersClosed bool
	execTimerPool    []*serviceExecTimer
	execCtxPool      []*pooledExecContext
}

// NewService starts a service with a private executor sized to service concurrency.
func NewService(id uint16, handler core.Handler, opts core.ServiceOptions, observer core.Observer) *Service {
	opts = normalizeServiceOptions(opts)
	executor, err := NewExecutor(opts.Concurrency, observer)
	if err != nil {
		panic(fmt.Sprintf("transport: create private service executor: %v", err))
	}
	return newService(id, handler, nil, opts, observer, executor, true)
}

// NewServiceWithExecutor starts a service that submits handler work to executor.
func NewServiceWithExecutor(id uint16, handler core.Handler, opts core.ServiceOptions, observer core.Observer, executor *Executor) *Service {
	return newService(id, handler, nil, normalizeServiceOptions(opts), observer, executor, false)
}

// NewOwnedServiceWithExecutor starts a service backed by an OwnedResponseHandler.
func NewOwnedServiceWithExecutor(id uint16, handler core.OwnedResponseHandler, opts core.ServiceOptions, observer core.Observer, executor *Executor) *Service {
	return newService(id, nil, handler, normalizeServiceOptions(opts), observer, executor, false)
}

func normalizeServiceOptions(opts core.ServiceOptions) core.ServiceOptions {
	if opts.Concurrency <= 0 {
		opts.Concurrency = 1
	}
	if opts.QueueSize <= 0 {
		opts.QueueSize = 1
	}
	if opts.MaxQueueBytes <= 0 {
		opts.MaxQueueBytes = 1
	}
	if opts.MaxRetainedBytes == 0 {
		opts.MaxRetainedBytes = opts.MaxQueueBytes
		if opts.MaxQueueBytes <= math.MaxInt64/2 {
			opts.MaxRetainedBytes *= 2
		}
	}
	return opts
}

func newService(id uint16, handler core.Handler, ownedHandler core.OwnedResponseHandler, opts core.ServiceOptions, observer core.Observer, executor *Executor, ownExecutor bool) *Service {
	opts = normalizeServiceOptions(opts)
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{
		ID:           id,
		handler:      handler,
		ownedHandler: ownedHandler,
		opts:         opts,
		observer:     observer,
		executor:     executor,
		ownExecutor:  ownExecutor,
		ctx:          ctx,
		cancel:       cancel,
		queueReady:   make(chan struct{}, 1),
		tokens:       make(chan struct{}, opts.Concurrency),
		done:         make(chan struct{}),
	}
	return s
}

func (s *Service) closeDone() {
	s.mu.Lock()
	if !s.doneClosed {
		s.doneClosed = true
		close(s.done)
	}
	s.mu.Unlock()
}

// TraceOperationFor borrows the narrow registered header classifier. The server
// calls it only after observation admission and before enqueue, including work
// later canceled in the queue; it never validates or retains the request body.
func (s *Service) TraceOperationFor(payload []byte) uint8 {
	if s.opts.TraceOperationFor == nil {
		return 0
	}
	return s.opts.TraceOperationFor(payload)
}

// Enqueue transfers payload ownership on success. Failed admission releases the
// payload but leaves error response and Finish responsibility with the caller.
func (s *Service) Enqueue(req Request) error {
	req.Dispatch.Mark(rpctrace.DispatchEnqueueEnter)
	payloadLen := req.Payload.Len()
	req.retainedBytes = int64(req.Payload.RetainedBytes())
	if s.opts.MaxPayload > 0 && payloadLen > s.opts.MaxPayload {
		req.Dispatch.End(rpctrace.DispatchPathEnqueueRejected)
		req.Payload.Release()
		s.observeAdmissionAndQueue("too_large", payloadLen, s.queueSnapshot())
		req.Dispatch.Mark(rpctrace.DispatchEnqueueObserversDone)
		return core.ErrMsgTooLarge
	}
	if req.Context == nil {
		req.Context = s.ctx
	}
	s.mu.Lock()
	req.Dispatch.Mark(rpctrace.DispatchEnqueueLocked)
	var err error
	result := "ok"
	switch {
	case s.stopped:
		err = core.ErrStopped
		result = "stopped"
	case req.Context.Err() != nil:
		err = requestError(req.Context.Err())
		result = "canceled"
	case s.queuedItems >= s.opts.QueueSize || req.retainedBytes > s.opts.MaxQueueBytes-s.queuedBytes || req.retainedBytes > s.opts.MaxRetainedBytes-s.retainedBytes:
		err = core.ErrBusy
		result = "busy"
	}
	if err != nil {
		snapshot := s.queueSnapshotLocked()
		s.mu.Unlock()
		req.Dispatch.Mark(rpctrace.DispatchEnqueueUnlocked)
		req.Dispatch.End(rpctrace.DispatchPathEnqueueRejected)
		req.Payload.Release()
		s.observeAdmissionAndQueue(result, payloadLen, snapshot)
		req.Dispatch.Mark(rpctrace.DispatchEnqueueObserversDone)
		return err
	}
	var enqueuedAt time.Time
	if s.observer != nil || s.opts.QueueTimeout > 0 || req.Dispatch != nil {
		enqueuedAt = time.Now()
	}
	entry := getRequestEntry()
	entry.serviceTask = serviceTask{service: s, req: req}
	entry.queued = true
	entry.enqueuedAt = enqueuedAt
	entry.req.entry = entry
	if req.Dispatch != nil {
		var deadline time.Time
		if s.opts.QueueTimeout > 0 {
			deadline = entry.enqueuedAt.Add(s.opts.QueueTimeout)
		}
		if caller, ok := req.Context.Deadline(); ok && (deadline.IsZero() || caller.Before(deadline)) {
			deadline = caller
		}
		req.Dispatch.SetQueueDeadline(deadline)
	}
	s.appendLocked(entry)
	s.retainedBytes += req.retainedBytes
	s.retainedItems++
	s.requestWG.Add(1)
	startPump := !s.pumpStarted
	if startPump {
		s.pumpStarted = true
		s.pumpWG.Add(1)
	}
	// Install under the queue lock so cancellation cannot race past ownership transfer.
	entry.watchQueue(s)
	var snapshot queueSnapshot
	var retained core.Event
	if s.observer != nil {
		snapshot = s.queueSnapshotLocked()
		retained = s.retainedEventLocked()
	}
	s.mu.Unlock()
	if startPump {
		goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskTransportRPCService, s.pump)
	}
	req.Dispatch.Mark(rpctrace.DispatchEnqueueUnlocked)
	if s.observer != nil {
		s.observe(retained)
		s.observeAdmissionAndQueue("ok", payloadLen, snapshot)
	}
	req.Dispatch.Mark(rpctrace.DispatchEnqueueObserversDone)
	select {
	case s.queueReady <- struct{}{}:
	default:
	}
	req.Dispatch.Mark(rpctrace.DispatchEnqueueWakeDone)
	return nil
}

// CloseAdmission fences enqueue and pump ownership without waiting for handlers
// or terminal callbacks. The server calls it before exposing an incomplete Stop.
func (s *Service) CloseAdmission() {
	s.mu.Lock()
	s.stopped = true
	s.cancel()
	s.armQueueTimerLocked()
	if !s.pumpStarted && !s.doneClosed {
		s.doneClosed = true
		close(s.done)
	}
	s.mu.Unlock()
	s.cancelExecContexts()
}

// Wait joins all admitted owners. Expiry never means their resources are free.
func (s *Service) Wait(ctx context.Context) error {
	select {
	case <-s.done:
		return nil
	default:
	}
	select {
	case <-s.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Ownership reports payload responsibility through terminal callback completion.
func (s *Service) Ownership() (int, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.retainedItems, s.retainedBytes
}

// Stop rejects admission and releases queued owners before joining active work.
func (s *Service) Stop() {
	s.stopOnce.Do(func() {
		s.mu.Lock()
		s.stopped = true
		s.cancel()
		noPump := !s.pumpStarted
		var drained []Request
		for s.head != nil {
			entry := s.head
			s.unlinkLocked(entry)
			entry.canRecycle = entry.stopQueueWatch()
			drained = append(drained, entry.req)
		}
		if noPump && len(drained) == 0 && !s.doneClosed {
			s.doneClosed = true
			close(s.done)
		}
		event := s.queueEvent("stopped", s.queueSnapshotLocked())
		s.mu.Unlock()
		s.cancelExecContexts()
		s.observe(event)
		for _, req := range drained {
			req.Dispatch.End(rpctrace.DispatchPathStopped)
			deliver(req, Response{Err: core.ErrStopped})
			s.releaseRequest(req)
		}
		select {
		case <-s.done:
		case <-time.After(serviceStopGrace):
		}
		s.closeExecTimers()
		if s.ownExecutor {
			_ = s.executor.Stop()
		}
	})
}

func (s *Service) pump() {
	defer func() {
		s.pumpWG.Done()
		s.taskWG.Wait()
		s.requestWG.Wait()
		s.closeDone()
	}()
	var retryTimer *time.Timer
	defer func() {
		if retryTimer != nil {
			retryTimer.Stop()
		}
	}()
	for {
		if !s.acquireToken() {
			return
		}
		req, ok := s.nextRequest()
		if !ok {
			s.releaseToken()
			return
		}
		payloadLen := req.Payload.Len()
		s.taskWG.Add(1)
		// The queue owner survives execution and all terminal callbacks; pooling
		// happens only in releaseRequest after the queue watcher detached cleanly
		// so no concurrent queued-expiry callback can ever observe a recycled entry.
		task := &req.entry.serviceTask
		for {
			err := s.beforeExecution(req)
			if err == nil {
				err = s.executor.Submit(task)
			}
			if err == nil {
				break
			}
			if errors.Is(err, core.ErrBusy) && s.waitSubmitRetry(&retryTimer) {
				continue
			}
			if errors.Is(err, core.ErrBusy) {
				err = core.ErrStopped
			}
			s.taskWG.Done()
			s.releaseToken()
			req.Dispatch.End(rpctrace.DispatchPathSubmitRejected)
			deliver(req, Response{Err: err})
			s.releaseRequest(req)
			s.observeTask(taskResult(err), payloadLen, 0)
			break
		}
	}
}

func (s *Service) acquireToken() bool {
	select {
	case s.tokens <- struct{}{}:
		return true
	case <-s.ctx.Done():
		return false
	}
}

func (s *Service) releaseToken() {
	select {
	case <-s.tokens:
	default:
	}
}

func (s *Service) waitSubmitRetry(timerPtr **time.Timer) bool {
	timer := *timerPtr
	if timer == nil {
		timer = time.NewTimer(serviceSubmitRetryDelay)
		*timerPtr = timer
	} else {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(serviceSubmitRetryDelay)
	}
	select {
	case <-s.ctx.Done():
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		return false
	case <-timer.C:
		return true
	}
}

// beforeExecution preserves the queue budget through shared-executor admission.
func (s *Service) beforeExecution(req Request) error {
	if s.ctx.Err() != nil {
		return core.ErrStopped
	}
	if err := req.Context.Err(); err != nil {
		return requestError(err)
	}
	if s.opts.QueueTimeout > 0 && req.entry != nil && time.Since(req.entry.enqueuedAt) >= s.opts.QueueTimeout {
		return core.ErrTimeout
	}
	return nil
}

func (s *Service) handle(req Request) error {
	// Recheck after executor admission: dispatch can race with caller cancellation.
	if err := s.beforeExecution(req); err != nil {
		req.Dispatch.End(rpctrace.DispatchPathWorkerRejected)
		deliver(req, Response{Err: err})
		return err
	}
	// Classification borrows the still-owned request only after queue checks.
	// Keep cancellation detached for every request not explicitly declared read-only.
	cancelRunning := s.opts.CancelRunning
	if s.opts.CancelRunningFor != nil {
		cancelRunning = s.opts.CancelRunningFor(req.Payload.Bytes())
	}
	var (
		ctx             context.Context
		execCtx         *serviceExecContext
		handlerPanicked bool
	)
	if req.entry != nil {
		// When !cancelRunning, req.Context never enters execCtx or the handler.
		req.entry.reqCtxRecyclable = !cancelRunning
	}
	if cancelRunning {
		var serviceCtx context.Context
		if req.Context != s.ctx {
			serviceCtx = s.ctx
		}
		if s.opts.Timeout > 0 || serviceCtx != nil {
			if s.opts.RecycleExecContext {
				execCtx = s.acquireExecContext(req.Context, serviceCtx, s.opts.Timeout)
			} else {
				execCtx = newServiceExecContextWithOwner(req.Context, serviceCtx, s, s.opts.Timeout)
			}
			ctx = execCtx
			defer func() { execCtx.finishWithPanic(handlerPanicked) }()
		} else {
			ctx = req.Context
		}
	} else {
		parent := rpctrace.Copy(s.ctx, req.Context)
		if s.opts.Timeout > 0 {
			if s.opts.RecycleExecContext {
				execCtx = s.acquireExecContext(parent, nil, s.opts.Timeout)
			} else {
				execCtx = newServiceExecContextWithOwner(parent, nil, s, s.opts.Timeout)
			}
			ctx = execCtx
			defer func() { execCtx.finishWithPanic(handlerPanicked) }()
		} else {
			ctx = parent
		}
	}

	if req.entry != nil && s.observer != nil {
		s.observe(core.Event{Name: "service_wait", ServiceID: s.ID, ServiceAlias: s.opts.Alias, Result: "ok", Duration: nonNegativeSince(req.entry.enqueuedAt)})
	}
	req.TraceQueue.End(rpctrace.ResultOK)
	handlerSpan := rpctrace.Begin(ctx, rpctrace.StageHandler)
	handlerResult := rpctrace.ResultError
	defer func() { handlerSpan.End(handlerResult) }()
	req.Dispatch.End(rpctrace.DispatchPathHandler)
	req.Dispatch.Mark(rpctrace.DispatchHandlerEnter)
	var (
		encoded core.EncodedRPCResponse
		resp    []byte
		err     error
	)
	handlerPanicked = true
	if s.ownedHandler != nil {
		encoded, resp, err = s.ownedHandler(ctx, req.Payload.Bytes())
	} else {
		resp, err = s.handler(ctx, req.Payload.Bytes())
	}
	handlerPanicked = false
	if req.entry != nil && s.opts.RecycleExecContext {
		req.entry.reqCtxRecyclable = true
	}
	if ctx.Err() != nil {
		err = requestError(ctx.Err())
	}
	if err != nil {
		encoded.Release()
	}
	handlerResult = core.RPCTraceResult(err)
	handlerSpan.End(handlerResult)
	if req.Reply == nil && req.RespondBorrowed == nil && req.Responder == nil {
		encoded.Release()
		return err
	}

	if err == nil && encoded.Valid() {
		if req.Responder != nil {
			deliver(req, Response{EncodedResponse: encoded})
			return nil
		}
		copied := append([]byte(nil), encoded.PayloadBytes()...)
		encoded.Release()
		deliver(req, Response{Payload: copied})
		return nil
	}

	reply := Response{Payload: resp, Err: err}
	if req.RespondBorrowed == nil && req.Responder == nil {
		// Asynchronous receivers need a copy that outlives request payload release.
		reply.Payload = append([]byte(nil), resp...)
	}
	// Reply channels are required to be buffered by callers; non-blocking send keeps Stop from
	// waiting forever when the caller has abandoned a request. RespondBorrowed runs inline on the worker.
	deliver(req, reply)
	return err
}

// releaseRequest returns an admission only when its payload owner finishes.
func (s *Service) releaseRequest(req Request) {
	entry := req.entry
	defer func() {
		if entry != nil && entry.canRecycle {
			putRequestEntry(entry)
		}
		s.requestWG.Done()
	}()
	if req.Finisher != nil {
		if entry != nil && entry.canRecycle && entry.reqCtxRecyclable {
			if reusable, ok := req.Finisher.(ReusableRequestFinisher); ok {
				defer reusable.FinishReusable()
			} else {
				defer req.Finisher.Finish()
			}
		} else {
			defer req.Finisher.Finish()
		}
	} else if req.Finish != nil {
		defer req.Finish()
	}
	req.Payload.Release()
	s.mu.Lock()
	s.retainedBytes -= req.retainedBytes
	s.retainedItems--
	var event core.Event
	if s.observer != nil {
		event = s.retainedEventLocked()
	}
	s.mu.Unlock()
	if s.observer != nil {
		s.observe(event)
	}
}

func (s *Service) retainedEventLocked() core.Event {
	return core.Event{Name: "service_retained", ServiceID: s.ID, ServiceAlias: s.opts.Alias, Result: "ok", Revision: core.NextStateRevision(), Items: s.retainedItems, Bytes: int(s.retainedBytes), BytesCapacity: s.opts.MaxRetainedBytes}
}

type queueSnapshot struct {
	items         int
	capacity      int
	bytes         int64
	bytesCapacity int64
	revision      uint64
}

func (s *Service) queueSnapshot() queueSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.queueSnapshotLocked()
}

func (s *Service) queueSnapshotLocked() queueSnapshot {
	items := s.queuedItems
	if items < 0 {
		items = 0
	}
	if items > s.opts.QueueSize {
		items = s.opts.QueueSize
	}
	return queueSnapshot{
		items:         items,
		capacity:      s.opts.QueueSize,
		bytes:         s.queuedBytes,
		bytesCapacity: s.opts.MaxQueueBytes,
		revision:      s.queueRevision,
	}
}

func (s *Service) observeAdmissionAndQueue(result string, payloadBytes int, snapshot queueSnapshot) {
	if s.observer == nil {
		return
	}
	s.observer.ObserveTransport(core.Event{
		Name:          "service_admission",
		ServiceID:     s.ID,
		ServiceAlias:  s.opts.Alias,
		Result:        result,
		Items:         snapshot.items,
		Capacity:      snapshot.capacity,
		Bytes:         payloadBytes,
		BytesCapacity: snapshot.bytesCapacity,
	})
	s.observe(s.queueEvent(result, snapshot))
}

func (s *Service) queueEvent(result string, snapshot queueSnapshot) core.Event {
	return core.Event{
		Name:          "service_queue",
		ServiceID:     s.ID,
		ServiceAlias:  s.opts.Alias,
		Result:        result,
		Revision:      snapshot.revision,
		Items:         snapshot.items,
		Capacity:      snapshot.capacity,
		Bytes:         int(snapshot.bytes),
		BytesCapacity: snapshot.bytesCapacity,
	}
}

func (s *Service) observeInflight(inflight int, revision uint64) {
	event := core.Event{
		Name:         "service_inflight",
		ServiceID:    s.ID,
		ServiceAlias: s.opts.Alias,
		Result:       "ok",
		Revision:     revision,
		Capacity:     s.opts.Concurrency,
		Inflight:     inflight,
	}
	if s.executor != nil {
		stats := s.executor.Stats()
		event.PoolRunning = stats.Running
		event.PoolCapacity = stats.Capacity
		event.PoolWaiting = stats.Waiting
	}
	s.observe(event)
}

func (s *Service) changeInflight(delta int32) {
	if s.observer == nil {
		s.inflight.Add(delta)
		return
	}
	s.inflightStateMu.Lock()
	inflight := int(s.inflight.Add(delta))
	revision := core.NextStateRevision()
	s.inflightStateMu.Unlock()
	s.observeInflight(inflight, revision)
}

func (s *Service) observeTask(result string, payloadBytes int, duration time.Duration) {
	s.observe(core.Event{
		Name:         "service_task",
		ServiceID:    s.ID,
		ServiceAlias: s.opts.Alias,
		Result:       result,
		Bytes:        payloadBytes,
		Duration:     duration,
	})
}

func (s *Service) observe(event core.Event) {
	if s.observer == nil {
		return
	}
	s.observer.ObserveTransport(event)
}

func taskResult(err error) string {
	if err == nil {
		return "ok"
	}
	if errors.Is(err, core.ErrTimeout) {
		return "timeout"
	}
	return "err"
}

func nonNegativeSince(started time.Time) time.Duration {
	duration := time.Since(started)
	if duration < 0 {
		return 0
	}
	return duration
}

func trySendResponse(ch chan Response, resp Response) {
	if ch == nil {
		return
	}
	select {
	case ch <- resp:
	default:
	}
}

func deliver(req Request, resp Response) {
	if resp.Err != nil {
		req.Dispatch.Mark(rpctrace.DispatchErrorDeliver)
	}
	req.TraceQueue.End(core.RPCTraceResult(resp.Err))
	if req.Responder != nil {
		req.Responder.RespondBorrowed(resp)
		return
	}
	if req.RespondBorrowed != nil {
		req.RespondBorrowed(resp)
		return
	}
	trySendResponse(req.Reply, resp)
}

// serviceTask is one executor unit for a service handler invocation.
type serviceTask struct {
	// service owns the task lifecycle and observation state.
	service *Service
	// req is the request payload transferred from the service queue.
	req Request
	// runFunc keeps executor-only tests independent from a full service.
	runFunc func()
}

func (t *serviceTask) run() {
	if t == nil {
		return
	}
	if t.runFunc != nil {
		t.runFunc()
		return
	}
	s := t.service
	if s == nil {
		return
	}
	// Release after panic recovery has delivered its terminal response.
	defer s.releaseRequest(t.req)

	s.changeInflight(1)
	payloadLen := t.req.Payload.Len()
	var started time.Time
	if s.observer != nil {
		started = time.Now()
	}
	result := "ok"
	defer func() {
		if recovered := recover(); recovered != nil {
			result = "panic"
			deliver(t.req, Response{
				Err: fmt.Errorf("transport: service handler panic: %v", recovered),
			})
		}
		if s.observer != nil {
			s.observeTask(result, payloadLen, nonNegativeSince(started))
		}
		s.changeInflight(-1)
		s.releaseToken()
		s.taskWG.Done()
	}()

	t.req.Dispatch.Mark(rpctrace.DispatchWorkerBookkeepingDone)
	err := s.handle(t.req)
	result = taskResult(err)
}
