package workqueue

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/panjf2000/ants/v2"
)

// BatchOptions describes how one accepted item may collect adjacent peers.
type BatchOptions struct {
	// MaxItems caps the number of items delivered in one handler call.
	MaxItems int
	// MaxWait bounds the wait for one adjacent peer after immediately ready items are drained.
	MaxWait time.Duration
}

// BoundedBatchPolicy chooses batch options from the first item in a batch.
type BoundedBatchPolicy[T any] func(first T) BatchOptions

// BoundedBatchPoolHandler processes one admitted item batch.
type BoundedBatchPoolHandler[T any] func(context.Context, []T) error

// CancelAcceptedFunc observes accepted items canceled by Close before executor entry.
type CancelAcceptedFunc[T any] func(T, error)

// BoundedBatchPoolConfig defines worker, admission, batching, and close behavior.
type BoundedBatchPoolConfig[T any] struct {
	// Name is a stable low-cardinality name used in observations.
	Name string
	// Goroutines receives lifecycle and pool ownership observations.
	Goroutines *goruntimeregistry.Registry
	// Task is the fixed module/task owner of this pool and its auxiliary goroutines.
	Task goruntimeregistry.TaskID
	// Workers is the maximum number of concurrently executing batch handler calls.
	Workers int
	// QueueSize bounds accepted items that have not yet entered the executor.
	QueueSize int
	// ReleaseTimeout bounds graceful ants pool release after Close.
	ReleaseTimeout time.Duration
	// Observer receives low-level pool events. It must be concurrency-safe and non-blocking.
	Observer BoundedPoolObserver
	// Policy chooses batch limits from the first item. Nil means single-item batches.
	Policy BoundedBatchPolicy[T]
	// CancelAcceptedOnClose cancels accepted items before executor entry instead of draining them.
	CancelAcceptedOnClose bool
	// CancelAccepted is called for each item canceled by CancelAcceptedOnClose.
	CancelAccepted CancelAcceptedFunc[T]
	// CancelRunningOnClose cancels the pool runtime context as soon as Close starts.
	CancelRunningOnClose bool
	// ReuseBatchSlice opts into bounded pooling of batch item slices across handler
	// invocations. Callers enabling this must not retain the slice passed to the
	// handler past return; the pool clears element references before reuse,
	// including on handler panic or cancellation.
	ReuseBatchSlice bool
}

const maxPooledBatchSliceCap = 64

// BoundedBatchPool admits work into a bounded queue and executes adjacent batches on an ants pool.
type BoundedBatchPool[T any] struct {
	cfg     BoundedBatchPoolConfig[T]
	handler BoundedBatchPoolHandler[T]

	queue chan boundedBatchPoolTask[T]
	slots chan struct{}
	stop  chan struct{}

	ctx    context.Context
	cancel context.CancelFunc
	pool   *ants.PoolWithFuncGeneric[boundedBatchPoolBatch[T]]

	closed   atomic.Bool
	running  atomic.Int64
	rejected atomic.Int64

	batchSliceMu sync.Mutex
	batchSlices  [][]T

	admissionMu    sync.RWMutex
	closeOnce      sync.Once
	closeErr       error
	dispatchWG     sync.WaitGroup
	taskWG         sync.WaitGroup
	unregisterPool func()
}

type boundedBatchPoolTask[T any] struct {
	item       T
	enqueuedAt time.Time
}

type boundedBatchPoolBatch[T any] struct {
	firstEnqueuedAt time.Time
	items           []T
}

// NewBoundedBatchPool starts a bounded worker pool that executes adjacent item batches.
func NewBoundedBatchPool[T any](cfg BoundedBatchPoolConfig[T], handler BoundedBatchPoolHandler[T]) (*BoundedBatchPool[T], error) {
	if cfg.Workers <= 0 || cfg.QueueSize <= 0 || handler == nil {
		return nil, ErrInvalidConfig
	}
	if cfg.ReleaseTimeout <= 0 {
		cfg.ReleaseTimeout = defaultReleaseTimeout
	}
	if cfg.Policy == nil {
		cfg.Policy = func(T) BatchOptions {
			return BatchOptions{MaxItems: 1}
		}
	}
	cfg.Goroutines, cfg.Task = normalizeOwnership(cfg.Goroutines, cfg.Task)
	ctx, cancel := context.WithCancel(context.Background())
	p := &BoundedBatchPool[T]{
		cfg:     cfg,
		handler: handler,
		queue:   make(chan boundedBatchPoolTask[T], cfg.QueueSize),
		slots:   make(chan struct{}, cfg.QueueSize),
		stop:    make(chan struct{}),
		ctx:     ctx,
		cancel:  cancel,
	}
	pool, err := ants.NewPoolWithFuncGeneric[boundedBatchPoolBatch[T]](
		cfg.Workers,
		p.runBatch,
		ants.WithNonblocking(true),
		ants.WithDisablePurge(true),
		ants.WithPanicHandler(poolPanicHandler(cfg.Goroutines, cfg.Task)),
	)
	if err != nil {
		cancel()
		return nil, err
	}
	p.pool = pool
	unregister, err := cfg.Goroutines.RegisterPool(cfg.Task, p.poolStats)
	if err != nil {
		pool.Release()
		cancel()
		return nil, err
	}
	p.unregisterPool = unregister
	p.observeCapacity()
	p.observeDepth()
	p.dispatchWG.Add(1)
	goruntimeregistry.SafeGo(cfg.Goroutines, cfg.Task, p.dispatch)
	return p, nil
}

// Submit attempts non-blocking bounded admission.
func (p *BoundedBatchPool[T]) Submit(ctx context.Context, item T) error {
	if p == nil {
		return ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}

	if p.closed.Load() {
		p.observeAdmission(resultClosed)
		return ErrClosed
	}
	if err := ctx.Err(); err != nil {
		p.observeAdmission(contextResult(err))
		return err
	}
	if err := p.acquireSlot(ctx); err != nil {
		if errors.Is(err, ErrFull) {
			p.rejected.Add(1)
		}
		p.observeAdmission(errorResult(err))
		return err
	}

	p.admissionMu.RLock()
	defer p.admissionMu.RUnlock()

	if p.closed.Load() {
		p.releaseSlots(1)
		p.observeAdmission(resultClosed)
		p.observeDepth()
		return ErrClosed
	}
	if err := ctx.Err(); err != nil {
		p.releaseSlots(1)
		p.observeAdmission(contextResult(err))
		p.observeDepth()
		return err
	}
	task := boundedBatchPoolTask[T]{item: item, enqueuedAt: time.Now()}
	select {
	case p.queue <- task:
		p.observeAdmission(resultOK)
		p.observeDepth()
		return nil
	case <-p.stop:
		p.releaseSlots(1)
		p.observeAdmission(resultClosed)
		p.observeDepth()
		return ErrClosed
	case <-ctx.Done():
		p.releaseSlots(1)
		p.observeAdmission(contextResult(ctx.Err()))
		p.observeDepth()
		return ctx.Err()
	default:
		p.releaseSlots(1)
		p.rejected.Add(1)
		p.observeAdmission(resultFull)
		p.observeDepth()
		return ErrFull
	}
}

func (p *BoundedBatchPool[T]) acquireSlot(ctx context.Context) error {
	select {
	case p.slots <- struct{}{}:
		return nil
	case <-p.stop:
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	default:
		return ErrFull
	}
}

// Close closes admission and drains or cancels already accepted work until ctx expires.
func (p *BoundedBatchPool[T]) Close(ctx context.Context) error {
	if p == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	p.closeOnce.Do(func() {
		p.admissionMu.Lock()
		p.closed.Store(true)
		close(p.stop)
		p.admissionMu.Unlock()
		if p.cfg.CancelRunningOnClose {
			p.cancel()
		}

		done := make(chan struct{})
		goruntimeregistry.SafeGo(p.cfg.Goroutines, p.cfg.Task, func() {
			p.dispatchWG.Wait()
			p.taskWG.Wait()
			close(done)
		})
		select {
		case <-done:
			p.closeErr = nil
		case <-ctx.Done():
			p.cancel()
			p.closeErr = ctx.Err()
		}
		if p.pool != nil {
			releaseOwnedPool(
				p.cfg.Goroutines,
				p.cfg.Task,
				func() error { return p.pool.ReleaseTimeout(p.cfg.ReleaseTimeout) },
				p.pool.Running,
				p.unregisterPool,
			)
		}
		p.cancel()
		p.batchSliceMu.Lock()
		p.batchSlices = nil
		p.batchSliceMu.Unlock()
	})
	return p.closeErr
}

func (p *BoundedBatchPool[T]) borrowBatchSlice(wantCap int) []T {
	if !p.cfg.ReuseBatchSlice {
		return make([]T, 0, wantCap)
	}
	p.batchSliceMu.Lock()
	if n := len(p.batchSlices); n > 0 {
		s := p.batchSlices[n-1]
		p.batchSlices[n-1] = nil
		p.batchSlices = p.batchSlices[:n-1]
		p.batchSliceMu.Unlock()
		if cap(s) >= wantCap {
			return s[:0]
		}
		if cap(s) > 0 {
			return s[:0]
		}
	} else {
		p.batchSliceMu.Unlock()
	}
	return make([]T, 0, wantCap)
}

func (p *BoundedBatchPool[T]) releaseBatchSlice(items []T) {
	if !p.cfg.ReuseBatchSlice || cap(items) == 0 {
		return
	}
	clear(items)
	if cap(items) > maxPooledBatchSliceCap {
		return
	}
	maxFree := max(8, p.cfg.Workers*2)
	p.batchSliceMu.Lock()
	if !p.closed.Load() && len(p.batchSlices) < maxFree {
		p.batchSlices = append(p.batchSlices, items[:0])
	}
	p.batchSliceMu.Unlock()
}

func (p *BoundedBatchPool[T]) poolStats() goruntimeregistry.PoolStats {
	if p == nil {
		return goruntimeregistry.PoolStats{}
	}
	stats := goruntimeregistry.PoolStats{
		BusyTasks:     p.running.Load(),
		Capacity:      int64(p.cfg.Workers),
		QueueDepth:    int64(p.QueueDepth()),
		QueueCapacity: int64(p.cfg.QueueSize),
		RejectedTotal: p.rejected.Load(),
	}
	if p.pool != nil {
		stats.Goroutines = poolGoroutines(p.pool.Running(), p.pool.IsClosed())
	}
	return stats
}

// QueueDepth returns the accepted-but-not-yet-executing item count.
func (p *BoundedBatchPool[T]) QueueDepth() int {
	if p == nil {
		return 0
	}
	return len(p.slots)
}

// Workers returns the configured worker capacity.
func (p *BoundedBatchPool[T]) Workers() int {
	if p == nil {
		return 0
	}
	return p.cfg.Workers
}

// QueueCapacity returns the configured admission capacity.
func (p *BoundedBatchPool[T]) QueueCapacity() int {
	if p == nil {
		return 0
	}
	return p.cfg.QueueSize
}

// Closed reports whether admission has been closed.
func (p *BoundedBatchPool[T]) Closed() bool {
	if p == nil {
		return true
	}
	return p.closed.Load()
}

func (p *BoundedBatchPool[T]) dispatch() {
	defer p.dispatchWG.Done()
	var waitTimer *time.Timer
	defer func() {
		if waitTimer != nil {
			waitTimer.Stop()
		}
	}()
	for {
		select {
		case task := <-p.queue:
			p.observeDepth()
			if p.shouldCancelAccepted() {
				p.cancelItem(task.item)
				p.cancelQueued()
				return
			}
			batch := p.collectBatchWithTimer(task, &waitTimer)
			if len(batch.items) == 0 {
				continue
			}
			if p.shouldCancelAccepted() {
				p.cancelItems(batch.items)
				p.cancelQueued()
				return
			}
			if !p.submitToExecutor(batch, &waitTimer) {
				return
			}
		case <-p.stop:
			if p.cfg.CancelAcceptedOnClose {
				p.cancelQueued()
				return
			}
			p.drainQueue(&waitTimer)
			return
		}
	}
}

func (p *BoundedBatchPool[T]) drainQueue(waitTimer **time.Timer) {
	for {
		select {
		case task := <-p.queue:
			p.observeDepth()
			batch := p.collectBatchWithTimer(task, waitTimer)
			if len(batch.items) == 0 {
				continue
			}
			if !p.submitToExecutor(batch, waitTimer) {
				return
			}
		default:
			p.observeDepth()
			return
		}
	}
}

func (p *BoundedBatchPool[T]) collectBatch(first boundedBatchPoolTask[T]) boundedBatchPoolBatch[T] {
	var waitTimer *time.Timer
	defer func() {
		if waitTimer != nil {
			waitTimer.Stop()
		}
	}()
	return p.collectBatchWithTimer(first, &waitTimer)
}

func (p *BoundedBatchPool[T]) collectBatchWithTimer(first boundedBatchPoolTask[T], waitTimer **time.Timer) boundedBatchPoolBatch[T] {
	opts := p.cfg.Policy(first.item)
	maxItems := opts.MaxItems
	if maxItems <= 1 {
		items := append(p.borrowBatchSlice(1), first.item)
		return boundedBatchPoolBatch[T]{
			firstEnqueuedAt: first.enqueuedAt,
			items:           items,
		}
	}
	if maxItems > p.cfg.QueueSize {
		maxItems = p.cfg.QueueSize
	}
	// Queue depth is only an allocation hint. Later arrivals can still grow the
	// batch to maxItems during collection or executor retry.
	initialCapacity := min(maxItems, len(p.queue)+1)
	items := append(p.borrowBatchSlice(initialCapacity), first.item)
	p.drainReadyInto(&items, maxItems)
	if len(items) >= maxItems || opts.MaxWait <= 0 || p.closed.Load() {
		return boundedBatchPoolBatch[T]{
			firstEnqueuedAt: first.enqueuedAt,
			items:           items,
		}
	}

	timer := resetReusableTimer(waitTimer, opts.MaxWait)
	select {
	case next := <-p.queue:
		stopReusableTimer(timer)
		items = append(items, next.item)
		p.observeDepth()
		p.drainReadyInto(&items, maxItems)
	case <-timer.C:
	case <-p.stop:
		stopReusableTimer(timer)
	case <-p.ctx.Done():
		stopReusableTimer(timer)
	}
	p.drainReadyInto(&items, maxItems)
	return boundedBatchPoolBatch[T]{
		firstEnqueuedAt: first.enqueuedAt,
		items:           items,
	}
}

func (p *BoundedBatchPool[T]) drainReadyInto(items *[]T, maxItems int) {
	for len(*items) < maxItems {
		select {
		case next := <-p.queue:
			*items = append(*items, next.item)
			p.observeDepth()
		default:
			return
		}
	}
}

func (p *BoundedBatchPool[T]) submitToExecutor(batch boundedBatchPoolBatch[T], waitTimer **time.Timer) bool {
	if len(batch.items) == 0 {
		return true
	}
	for {
		if p.shouldCancelAccepted() {
			p.cancelItems(batch.items)
			p.releaseBatchSlice(batch.items)
			return false
		}
		p.extendBatchReady(&batch.items)
		p.taskWG.Add(1)
		err := p.pool.Invoke(batch)
		if err == nil {
			// Release slots inside runBatch on worker entry so the handler
			// always observes freed queue capacity even if it starts before
			// Invoke returns here.
			return true
		}
		p.taskWG.Done()
		if errors.Is(err, ants.ErrPoolClosed) {
			if p.shouldCancelAccepted() {
				p.cancelItems(batch.items)
			} else {
				p.releaseSlots(len(batch.items))
				p.observeDepth()
			}
			p.releaseBatchSlice(batch.items)
			return false
		}
		if !errors.Is(err, ants.ErrPoolOverload) {
			p.releaseSlots(len(batch.items))
			p.observeDepth()
			p.releaseBatchSlice(batch.items)
			return true
		}
		if !p.retryExecutor(batch, waitTimer) {
			p.releaseBatchSlice(batch.items)
			return false
		}
	}
}

func (p *BoundedBatchPool[T]) extendBatchReady(items *[]T) {
	if len(*items) == 0 {
		return
	}
	opts := p.cfg.Policy((*items)[0])
	maxItems := opts.MaxItems
	if maxItems <= len(*items) {
		return
	}
	if maxItems > p.cfg.QueueSize {
		maxItems = p.cfg.QueueSize
	}
	p.drainReadyInto(items, maxItems)
}

func (p *BoundedBatchPool[T]) retryExecutor(batch boundedBatchPoolBatch[T], waitTimer **time.Timer) bool {
	timer := resetReusableTimer(waitTimer, executorRetryDelay)
	if p.cfg.CancelAcceptedOnClose {
		select {
		case <-timer.C:
			return true
		case <-p.stop:
			stopReusableTimer(timer)
			p.cancelItems(batch.items)
			return false
		case <-p.ctx.Done():
			stopReusableTimer(timer)
			if p.shouldCancelAccepted() {
				p.cancelItems(batch.items)
			} else {
				p.releaseSlots(len(batch.items))
				p.observeDepth()
			}
			return false
		}
	}
	select {
	case <-timer.C:
		return true
	case <-p.ctx.Done():
		stopReusableTimer(timer)
		p.releaseSlots(len(batch.items))
		p.observeDepth()
		return false
	}
}

func (p *BoundedBatchPool[T]) runBatch(batch boundedBatchPoolBatch[T]) {
	defer p.taskWG.Done()
	defer p.releaseBatchSlice(batch.items)
	p.releaseSlots(len(batch.items))
	p.observeDepth()
	running := int(p.running.Add(1))
	p.observeWorker(running)
	defer func() {
		running := int(p.running.Add(-1))
		p.observeWorker(running)
	}()
	wait := time.Duration(0)
	if len(batch.items) > 0 {
		wait = time.Since(batch.firstEnqueuedAt)
	}
	p.observeWait(wait)

	started := time.Now()
	var err error
	defer func() {
		if v := recover(); v != nil {
			p.observeTask(resultPanic, nil, time.Since(started))
			panic(v)
		}
		p.observeTask(errorResult(err), err, time.Since(started))
	}()
	err = p.handler(p.ctx, batch.items)
}

func (p *BoundedBatchPool[T]) shouldCancelAccepted() bool {
	return p.cfg.CancelAcceptedOnClose && p.closed.Load()
}

func (p *BoundedBatchPool[T]) cancelQueued() {
	for {
		select {
		case task := <-p.queue:
			p.cancelItem(task.item)
		default:
			p.observeDepth()
			return
		}
	}
}

func (p *BoundedBatchPool[T]) cancelItem(item T) {
	p.releaseSlots(1)
	p.observeDepth()
	if p.cfg.CancelAccepted != nil {
		p.cfg.CancelAccepted(item, ErrClosed)
	}
}

func (p *BoundedBatchPool[T]) cancelItems(items []T) {
	if len(items) == 0 {
		return
	}
	p.releaseSlots(len(items))
	p.observeDepth()
	if p.cfg.CancelAccepted == nil {
		return
	}
	for _, item := range items {
		p.cfg.CancelAccepted(item, ErrClosed)
	}
}

func (p *BoundedBatchPool[T]) releaseSlots(count int) {
	for i := 0; i < count; i++ {
		select {
		case <-p.slots:
		default:
			return
		}
	}
}

func (p *BoundedBatchPool[T]) observeCapacity() {
	p.observe(BoundedPoolObservation{
		Name:          p.cfg.Name,
		Kind:          observationCapacity,
		QueueCapacity: p.cfg.QueueSize,
		Workers:       p.cfg.Workers,
	})
}

func (p *BoundedBatchPool[T]) observeDepth() {
	p.observe(BoundedPoolObservation{
		Name:          p.cfg.Name,
		Kind:          observationDepth,
		QueueDepth:    p.QueueDepth(),
		QueueCapacity: p.cfg.QueueSize,
		Workers:       p.cfg.Workers,
	})
}

func (p *BoundedBatchPool[T]) observeAdmission(result string) {
	p.observe(BoundedPoolObservation{
		Name:          p.cfg.Name,
		Kind:          observationAdmission,
		Result:        result,
		QueueDepth:    p.QueueDepth(),
		QueueCapacity: p.cfg.QueueSize,
		Workers:       p.cfg.Workers,
	})
}

func (p *BoundedBatchPool[T]) observeWait(wait time.Duration) {
	p.observe(BoundedPoolObservation{
		Name:          p.cfg.Name,
		Kind:          observationWait,
		QueueDepth:    p.QueueDepth(),
		QueueCapacity: p.cfg.QueueSize,
		Workers:       p.cfg.Workers,
		Wait:          nonNegativeDuration(wait),
	})
}

func (p *BoundedBatchPool[T]) observeTask(result string, err error, duration time.Duration) {
	p.observe(BoundedPoolObservation{
		Name:          p.cfg.Name,
		Kind:          observationTask,
		Result:        result,
		QueueDepth:    p.QueueDepth(),
		QueueCapacity: p.cfg.QueueSize,
		Running:       int(p.running.Load()),
		Workers:       p.cfg.Workers,
		Duration:      nonNegativeDuration(duration),
		Err:           err,
	})
}

func (p *BoundedBatchPool[T]) observeWorker(running int) {
	waiting := 0
	if p.pool != nil {
		waiting = p.pool.Waiting()
	}
	p.observe(BoundedPoolObservation{
		Name:          p.cfg.Name,
		Kind:          observationWorker,
		QueueDepth:    p.QueueDepth(),
		QueueCapacity: p.cfg.QueueSize,
		Running:       running,
		Workers:       p.cfg.Workers,
		Waiting:       waiting,
	})
}

func (p *BoundedBatchPool[T]) observe(obs BoundedPoolObservation) {
	if p == nil || p.cfg.Observer == nil {
		return
	}
	p.cfg.Observer.ObserveBoundedPool(obs)
}
