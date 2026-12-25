package pluginhook

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	pluginevents "github.com/WuKongIM/WuKongIM/internal/contracts/pluginevents"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/wklog"
)

const (
	defaultQueueSize        = 1024
	defaultWorkers          = 1
	defaultInvokeTimeout    = time.Second
	enqueueAdmissionTimeout = 2 * time.Millisecond
	enqueueResultAccepted   = "accepted"
	enqueueResultFull       = "full"
	enqueueResultClosed     = "closed"
	invokeResultOK          = "ok"
	invokeResultError       = "error"
	invokeResultTimeout     = "timeout"
	invokeResultPanic       = "panic"
)

var (
	errNilUsecase        = errors.New("pluginhook: persist-after usecase is required")
	errNilReceiveUsecase = errors.New("pluginhook: receive usecase is required")
	ErrWorkerClosing     = errors.New("pluginhook: worker is closing")
)

type workerState uint8

const (
	workerStateClosed workerState = iota
	workerStateOpen
	workerStateClosing
)

// PersistAfterUsecase runs one PersistAfterCommitted plugin hook invocation.
type PersistAfterUsecase interface {
	PersistAfterCommitted(context.Context, pluginevents.PersistAfterCommitted) error
}

// ReceiveUsecase runs one ReceiveOffline plugin hook invocation.
type ReceiveUsecase interface {
	ReceiveOffline(context.Context, pluginevents.ReceiveOffline) error
}

// ReceiveBatchUsecase runs one batch while applying timeout independently to each recipient.
type ReceiveBatchUsecase interface {
	ReceiveOfflineBatchWithTimeout(context.Context, pluginevents.ReceiveOfflineBatch, time.Duration) error
}

// persistAfterCandidateProbe is an optional lock-free check allowing the worker
// to short-circuit payload cloning when no PersistAfter plugin is registered.
type persistAfterCandidateProbe interface {
	HasPersistAfterCandidates() bool
}

// receiveCandidateProbe is an optional lock-free check allowing the worker to
// short-circuit batch cloning when no Receive plugin is registered.
type receiveCandidateProbe interface {
	HasReceiveCandidates() bool
}

// Observer records enqueue and invoke outcomes for plugin hook runtime metrics.
type Observer interface {
	ObservePersistAfterEnqueue(result string, wait time.Duration)
	ObservePersistAfterInvoke(result string, d time.Duration)
	ObserveReceiveEnqueue(result string, wait time.Duration)
	ObserveReceiveInvoke(result string, d time.Duration)
}

// Options configures the bounded plugin hook worker.
type Options struct {
	// Usecase handles one accepted PersistAfterCommitted event.
	Usecase PersistAfterUsecase
	// ReceiveUsecase handles one accepted ReceiveOffline event. When nil, Usecase is used if it supports ReceiveUsecase.
	ReceiveUsecase ReceiveUsecase
	// QueueSize bounds accepted events waiting for workers.
	QueueSize int
	// Workers controls the number of worker goroutines.
	Workers int
	// Timeout bounds one hook invocation duration.
	Timeout time.Duration
	// Observer receives enqueue and invoke observations.
	Observer Observer
	// Logger receives concise runtime warnings.
	Logger wklog.Logger
}

// workerRun owns one lifecycle generation so close/drain never races with restart.
type workerRun struct {
	ctx            context.Context
	cancel         context.CancelFunc
	queue          chan hookEvent
	acceptDone     chan struct{}
	finalized      chan struct{}
	wg             sync.WaitGroup
	inFlight       atomic.Int32
	spawnedWorkers int
}

type hookEventKind uint8

const (
	hookEventPersistAfter hookEventKind = iota + 1
	hookEventReceive
	hookEventReceiveBatch
)

type hookEvent struct {
	kind         hookEventKind
	persistAfter pluginevents.PersistAfterCommitted
	receive      pluginevents.ReceiveOffline
	receiveBatch pluginevents.ReceiveOfflineBatch
}

// Worker provides fail-open bounded admission for async plugin hook side effects.
type Worker struct {
	usecase           PersistAfterUsecase
	receiveUsecase    ReceiveUsecase
	receiveBatch      ReceiveBatchUsecase
	persistAfterProbe func() bool
	receiveProbe      func() bool
	queueSize         int
	workers           int
	timeout           time.Duration
	observer          Observer
	logger            wklog.Logger

	stateAtomic atomic.Uint32
	mu          sync.Mutex
	state       workerState
	run         *workerRun
}

// NewWorker constructs a bounded plugin hook worker with normalized defaults.
func NewWorker(opts Options) *Worker {
	queueSize := opts.QueueSize
	if queueSize <= 0 {
		queueSize = defaultQueueSize
	}
	workers := opts.Workers
	if workers <= 0 {
		workers = defaultWorkers
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultInvokeTimeout
	}
	logger := opts.Logger
	if logger == nil {
		logger = wklog.NewNop()
	}
	receiveUsecase := opts.ReceiveUsecase
	if receiveUsecase == nil {
		if candidate, ok := opts.Usecase.(ReceiveUsecase); ok {
			receiveUsecase = candidate
		}
	}
	var receiveBatch ReceiveBatchUsecase
	if candidate, ok := receiveUsecase.(ReceiveBatchUsecase); ok {
		receiveBatch = candidate
	} else if candidate, ok := opts.Usecase.(ReceiveBatchUsecase); ok {
		receiveBatch = candidate
	}
	var persistAfterProbe func() bool
	if probe, ok := opts.Usecase.(persistAfterCandidateProbe); ok {
		persistAfterProbe = probe.HasPersistAfterCandidates
	}
	var receiveProbe func() bool
	if probe, ok := receiveUsecase.(receiveCandidateProbe); ok {
		receiveProbe = probe.HasReceiveCandidates
	} else if probe, ok := opts.Usecase.(receiveCandidateProbe); ok {
		receiveProbe = probe.HasReceiveCandidates
	}
	return &Worker{
		usecase:           opts.Usecase,
		receiveUsecase:    receiveUsecase,
		receiveBatch:      receiveBatch,
		persistAfterProbe: persistAfterProbe,
		receiveProbe:      receiveProbe,
		queueSize:         queueSize,
		workers:           workers,
		timeout:           timeout,
		observer:          opts.Observer,
		logger:            logger,
		state:             workerStateClosed,
	}
}

// Start launches worker goroutines. Repeated Start calls while open are idempotent.
func (w *Worker) Start(ctx context.Context) error {
	if w == nil {
		return nil
	}
	if w.usecase == nil {
		return errNilUsecase
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	switch w.state {
	case workerStateOpen:
		return nil
	case workerStateClosing:
		return ErrWorkerClosing
	}

	runCtx, cancel := context.WithCancel(context.Background())
	run := &workerRun{
		ctx:        runCtx,
		cancel:     cancel,
		acceptDone: make(chan struct{}),
		finalized:  make(chan struct{}),
	}
	w.run = run
	w.state = workerStateOpen
	w.stateAtomic.Store(uint32(workerStateOpen))
	return nil
}

// Stop cancels workers and waits for the current run to finalize.
func (w *Worker) Stop(ctx context.Context) error {
	if w == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	run, err := w.beginStop()
	if err != nil || run == nil {
		return err
	}

	select {
	case <-run.finalized:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// EnqueuePersistAfter clones the event and attempts bounded admission without failing the caller.
func (w *Worker) EnqueuePersistAfter(_ context.Context, event pluginevents.PersistAfterCommitted) {
	if w == nil {
		return
	}
	if w.tryFastNoCandidates(hookEventPersistAfter, w.persistAfterProbe) {
		return
	}
	w.enqueue(hookEvent{kind: hookEventPersistAfter, persistAfter: event.Clone()}, w.observePersistAfterEnqueue)
}

// EnqueueReceive clones the event and attempts bounded admission without failing the caller.
func (w *Worker) EnqueueReceive(_ context.Context, event pluginevents.ReceiveOffline) {
	if w == nil {
		return
	}
	if w.tryFastNoCandidates(hookEventReceive, w.receiveProbe) {
		return
	}
	w.enqueue(hookEvent{kind: hookEventReceive, receive: event.Clone()}, w.observeReceiveEnqueue)
}

// EnqueueReceiveBatch clones shared mutable fields once and admits the whole recipient batch.
func (w *Worker) EnqueueReceiveBatch(_ context.Context, event pluginevents.ReceiveOfflineBatch) {
	if w == nil {
		return
	}
	if w.tryFastNoCandidates(hookEventReceiveBatch, w.receiveProbe) {
		return
	}
	w.enqueue(hookEvent{kind: hookEventReceiveBatch, receiveBatch: event.Clone()}, w.observeReceiveEnqueue)
}

// tryFastNoCandidates short-circuits cloning and channel admission when no plugin
// currently advertises the target hook, while preserving open/closed enqueue and
// ok invoke metrics identically to an empty async invocation.
func (w *Worker) tryFastNoCandidates(kind hookEventKind, probe func() bool) bool {
	if probe == nil || probe() {
		return false
	}
	if workerState(w.stateAtomic.Load()) != workerStateOpen {
		w.observeEnqueueByKind(kind, enqueueResultClosed, 0)
		return true
	}
	w.observeEnqueueByKind(kind, enqueueResultAccepted, 0)
	w.observeInvoke(kind, invokeResultOK, 0)
	return true
}

func (w *Worker) observeEnqueueByKind(kind hookEventKind, result string, wait time.Duration) {
	switch kind {
	case hookEventPersistAfter:
		w.observePersistAfterEnqueue(result, wait)
	case hookEventReceive, hookEventReceiveBatch:
		w.observeReceiveEnqueue(result, wait)
	}
}

func (w *Worker) enqueue(event hookEvent, observe func(string, time.Duration)) {
	if w == nil {
		return
	}
	startedAt := time.Now()
	result := enqueueResultAccepted
	defer func() {
		observe(result, time.Since(startedAt))
	}()

	run, state := w.tryEnqueueFast(event)
	switch state {
	case enqueueResultClosed:
		result = enqueueResultClosed
		return
	case enqueueResultAccepted:
		return
	}

	timer := time.NewTimer(enqueueAdmissionTimeout)
	defer timer.Stop()

	select {
	case run.queue <- event:
		run.inFlight.Add(1)
		if !w.runStillOpen(run) {
			result = enqueueResultClosed
		}
		return
	case <-run.acceptDone:
		result = enqueueResultClosed
		return
	case <-timer.C:
		result = enqueueResultFull
		return
	}
}

func (w *Worker) tryEnqueueFast(event hookEvent) (*workerRun, string) {
	run, accepted, open := w.tryEnqueueEvent(nil, event)
	if !open {
		return nil, enqueueResultClosed
	}
	if accepted {
		return nil, enqueueResultAccepted
	}
	return run, enqueueResultFull
}

func (w *Worker) tryEnqueueEvent(expected *workerRun, event hookEvent) (*workerRun, bool, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.state != workerStateOpen || w.run == nil {
		return nil, false, false
	}
	run := w.run
	if expected != nil && run != expected {
		return nil, false, false
	}
	if run.queue == nil {
		run.queue = make(chan hookEvent, w.queueSize)
	}
	select {
	case run.queue <- event:
		need := int(run.inFlight.Add(1))
		w.ensureWorkersLocked(run, need)
		return nil, true, true
	default:
		w.ensureWorkersLocked(run, w.workers)
		return run, false, true
	}
}

func (w *Worker) ensureWorkersLocked(run *workerRun, need int) {
	if need > w.workers {
		need = w.workers
	}
	for run.spawnedWorkers < need {
		run.spawnedWorkers++
		run.wg.Add(1)
		goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskPluginHookWorker, func() {
			defer run.wg.Done()
			w.runWorker(run)
		})
	}
}

func (w *Worker) beginStop() (*workerRun, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	switch w.state {
	case workerStateClosed:
		return nil, nil
	case workerStateOpen:
		run := w.run
		if run == nil {
			w.state = workerStateClosed
			w.stateAtomic.Store(uint32(workerStateClosed))
			return nil, nil
		}
		run.cancel()
		close(run.acceptDone)
		if run.spawnedWorkers == 0 && run.queue == nil {
			w.run = nil
			w.state = workerStateClosed
			w.stateAtomic.Store(uint32(workerStateClosed))
			close(run.finalized)
			return nil, nil
		}
		w.state = workerStateClosing
		w.stateAtomic.Store(uint32(workerStateClosing))
		goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskPluginHookFinalize, func() { w.finalizeRun(run) })
		return run, nil
	case workerStateClosing:
		return w.run, nil
	default:
		return nil, nil
	}
}

func (w *Worker) finalizeRun(run *workerRun) {
	run.wg.Wait()
	if run.queue != nil {
		w.discardQueued(run)
	}

	w.mu.Lock()
	if w.run == run {
		w.run = nil
		w.state = workerStateClosed
		w.stateAtomic.Store(uint32(workerStateClosed))
	}
	w.mu.Unlock()

	close(run.finalized)
}

func (w *Worker) runWorker(run *workerRun) {
	for {
		select {
		case <-run.ctx.Done():
			return
		case event := <-run.queue:
			if run.ctx.Err() != nil {
				run.inFlight.Add(-1)
				return
			}
			w.invoke(run.ctx, event)
			run.inFlight.Add(-1)
		}
	}
}

func (w *Worker) runStillOpen(run *workerRun) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.state == workerStateOpen && w.run == run
}

func (w *Worker) invoke(runCtx context.Context, event hookEvent) {
	startedAt := time.Now()
	result := invokeResultOK
	defer func() {
		if recovered := recover(); recovered != nil {
			result = invokeResultPanic
			w.logger.Warn("pluginhook hook panic")
		}
		w.observeInvoke(event.kind, result, time.Since(startedAt))
	}()

	invokeCtx := runCtx
	cancel := func() {}
	if event.kind != hookEventReceiveBatch {
		invokeCtx, cancel = context.WithTimeout(runCtx, w.timeout)
	}
	defer cancel()

	if err := w.invokeEvent(invokeCtx, event); err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(invokeCtx.Err(), context.DeadlineExceeded) {
			result = invokeResultTimeout
			w.logger.Warn("pluginhook hook timeout")
			return
		}
		if errors.Is(err, context.Canceled) && runCtx.Err() != nil {
			result = invokeResultTimeout
			return
		}
		result = invokeResultError
		w.logger.Warn("pluginhook hook failed")
	}
}

func (w *Worker) invokeEvent(ctx context.Context, event hookEvent) error {
	switch event.kind {
	case hookEventPersistAfter:
		return w.usecase.PersistAfterCommitted(ctx, event.persistAfter)
	case hookEventReceive:
		if w.receiveUsecase == nil {
			return errNilReceiveUsecase
		}
		return w.receiveUsecase.ReceiveOffline(ctx, event.receive)
	case hookEventReceiveBatch:
		if w.receiveBatch != nil {
			return w.receiveBatch.ReceiveOfflineBatchWithTimeout(ctx, event.receiveBatch, w.timeout)
		}
		if w.receiveUsecase == nil {
			return errNilReceiveUsecase
		}
		var joined error
		for _, uid := range event.receiveBatch.UIDs {
			itemCtx, cancel := context.WithTimeout(ctx, w.timeout)
			err := w.receiveUsecase.ReceiveOffline(itemCtx, event.receiveBatch.ForUID(uid))
			cancel()
			if err != nil {
				joined = errors.Join(joined, err)
				if ctx.Err() != nil {
					break
				}
			}
		}
		return joined
	default:
		return nil
	}
}

func (w *Worker) discardQueued(run *workerRun) {
	for {
		select {
		case <-run.queue:
			run.inFlight.Add(-1)
		default:
			return
		}
	}
}

func (w *Worker) observePersistAfterEnqueue(result string, wait time.Duration) {
	if w == nil || w.observer == nil {
		return
	}
	w.observer.ObservePersistAfterEnqueue(result, wait)
}

func (w *Worker) observeReceiveEnqueue(result string, wait time.Duration) {
	if w == nil || w.observer == nil {
		return
	}
	w.observer.ObserveReceiveEnqueue(result, wait)
}

func (w *Worker) observeInvoke(kind hookEventKind, result string, d time.Duration) {
	if w == nil || w.observer == nil {
		return
	}
	switch kind {
	case hookEventReceive, hookEventReceiveBatch:
		w.observer.ObserveReceiveInvoke(result, d)
	default:
		w.observer.ObservePersistAfterInvoke(result, d)
	}
}
