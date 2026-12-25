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

const (
	maxPooledBatchSliceCap = 256
	minPooledBatchSliceCap = 8
)

func nextBatchSlicePow2Cap(wantCap, maxItems int) int {
	target := wantCap
	if maxItems > 1 && target < min(maxItems, minPooledBatchSliceCap) {
		target = min(maxItems, minPooledBatchSliceCap)
	}
	if target <= 1 {
		return 1
	}
	n := 1
	for n < target {
		n *= 2
	}
	if maxItems > 0 && n > maxItems && wantCap <= maxItems {
		// Still keep power-of-2 up to maxPooledBatchSliceCap when maxItems >= n/2,
		// or clamp to maxItems if maxItems itself is smaller than minPooledBatchSliceCap.
		if maxItems < minPooledBatchSliceCap {
			return maxItems
		}
	}
	return n
}

// BoundedBatchPool admits work into a lazy bounded ring and executes adjacent batches on an ants pool.
type BoundedBatchPool[T any] struct {
	cfg     BoundedBatchPoolConfig[T]
	handler BoundedBatchPoolHandler[T]

	stop      chan struct{}
	workReady chan struct{}

	mu              sync.Mutex
	ring            boundedWorkerRing[boundedBatchPoolTask[T]]
	reserved        int
	dispatchStarted bool

	ctx    context.Context
	cancel context.CancelFunc
	pool   atomic.Pointer[ants.PoolWithFuncGeneric[boundedBatchPoolBatch[T]]]

	closed      atomic.Bool
	queuedDepth atomic.Int64
	running     atomic.Int64
	rejected    atomic.Int64

	batchSliceMu sync.Mutex
	batchSlices  [][]T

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
		cfg:       cfg,
		handler:   handler,
		stop:      make(chan struct{}),
		workReady: make(chan struct{}, 1),
		ctx:       ctx,
		cancel:    cancel,
	}
	unregister, err := cfg.Goroutines.RegisterPool(cfg.Task, p.poolStats)
	if err != nil {
		cancel()
		return nil, err
	}
	p.unregisterPool = unregister
	p.observeCapacity()
	p.observeDepth()
	return p, nil
}

func (p *BoundedBatchPool[T]) ensureRingLocked() {
	if p.ring.limit <= 0 {
		limit := p.cfg.QueueSize
		if limit <= 0 {
			limit = 1
		}
		p.ring = newBoundedWorkerRing[boundedBatchPoolTask[T]](limit)
	}
}

func (p *BoundedBatchPool[T]) ensurePoolLocked() (*ants.PoolWithFuncGeneric[boundedBatchPoolBatch[T]], error) {
	if pool := p.pool.Load(); pool != nil {
		return pool, nil
	}
	pool, err := ants.NewPoolWithFuncGeneric[boundedBatchPoolBatch[T]](
		p.cfg.Workers,
		p.runBatch,
		ants.WithNonblocking(true),
		ants.WithDisablePurge(true),
		ants.WithPanicHandler(poolPanicHandler(p.cfg.Goroutines, p.cfg.Task)),
	)
	if err != nil {
		return nil, err
	}
	p.pool.Store(pool)
	return pool, nil
}

func (p *BoundedBatchPool[T]) ensurePool() (*ants.PoolWithFuncGeneric[boundedBatchPoolBatch[T]], error) {
	if pool := p.pool.Load(); pool != nil {
		return pool, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed.Load() {
		return nil, ants.ErrPoolClosed
	}
	return p.ensurePoolLocked()
}

func (p *BoundedBatchPool[T]) signalWorkReady() {
	if p.workReady == nil {
		return
	}
	select {
	case p.workReady <- struct{}{}:
	default:
	}
}

func (p *BoundedBatchPool[T]) drainWorkReadySignal() {
	if p.workReady == nil {
		return
	}
	select {
	case <-p.workReady:
	default:
	}
}

func (p *BoundedBatchPool[T]) enqueueTaskForTest(task boundedBatchPoolTask[T]) {
	p.mu.Lock()
	p.ensureRingLocked()
	_ = p.ring.push(task)
	p.mu.Unlock()
}

func (p *BoundedBatchPool[T]) popTaskForTest() (boundedBatchPoolTask[T], bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ring.pop()
}

func (p *BoundedBatchPool[T]) ringLenForTest() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ring.count
}

func (p *BoundedBatchPool[T]) reserveSlotsForTest(n int) {
	p.mu.Lock()
	p.reserved += n
	p.queuedDepth.Store(int64(p.reserved))
	p.mu.Unlock()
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

	p.mu.Lock()
	if p.closed.Load() {
		p.mu.Unlock()
		p.observeAdmission(resultClosed)
		return ErrClosed
	}
	if err := ctx.Err(); err != nil {
		p.mu.Unlock()
		p.observeAdmission(contextResult(err))
		return err
	}
	p.ensureRingLocked()
	if p.reserved >= p.cfg.QueueSize {
		p.mu.Unlock()
		p.rejected.Add(1)
		p.observeAdmission(resultFull)
		return ErrFull
	}
	var pool *ants.PoolWithFuncGeneric[boundedBatchPoolBatch[T]]
	if p.handler != nil {
		var err error
		pool, err = p.ensurePoolLocked()
		if err != nil {
			p.mu.Unlock()
			p.observeAdmission(resultError)
			return err
		}
	}
	if !p.ring.push(boundedBatchPoolTask[T]{item: item, enqueuedAt: time.Now()}) {
		p.mu.Unlock()
		p.rejected.Add(1)
		p.observeAdmission(resultFull)
		return ErrFull
	}
	p.reserved++
	p.queuedDepth.Store(int64(p.reserved))
	startDispatch := !p.dispatchStarted && p.handler != nil && pool != nil
	if startDispatch {
		p.dispatchStarted = true
		p.dispatchWG.Add(1)
	}
	p.mu.Unlock()
	if startDispatch {
		goruntimeregistry.SafeGo(p.cfg.Goroutines, p.cfg.Task, p.dispatch)
	}
	p.signalWorkReady()
	p.observeAdmission(resultOK)
	p.observeDepth()
	return nil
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
		p.mu.Lock()
		p.closed.Store(true)
		wasStarted := p.dispatchStarted
		hasUnstartedItems := !wasStarted && p.ring.count > 0
		close(p.stop)
		p.mu.Unlock()
		if p.cfg.CancelRunningOnClose {
			p.cancel()
		}
		if hasUnstartedItems && p.cfg.CancelAcceptedOnClose {
			p.cancelQueued()
		}

		if wasStarted {
			if ctx.Done() == nil {
				p.dispatchWG.Wait()
				p.taskWG.Wait()
				p.closeErr = nil
			} else {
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
			}
		}
		if pool := p.pool.Load(); pool != nil {
			releaseOwnedPool(
				p.cfg.Goroutines,
				p.cfg.Task,
				func() error { return pool.ReleaseTimeout(p.cfg.ReleaseTimeout) },
				pool.Running,
				p.unregisterPool,
			)
		} else if p.unregisterPool != nil {
			p.unregisterPool()
		}
		p.cancel()
		p.batchSliceMu.Lock()
		p.batchSlices = nil
		p.batchSliceMu.Unlock()
	})
	return p.closeErr
}

func (p *BoundedBatchPool[T]) borrowBatchSlice(wantCap, maxItems int) []T {
	if !p.cfg.ReuseBatchSlice {
		return make([]T, 0, wantCap)
	}
	targetCap := nextBatchSlicePow2Cap(wantCap, maxItems)
	p.batchSliceMu.Lock()
	for i := len(p.batchSlices) - 1; i >= 0; i-- {
		s := p.batchSlices[i]
		if cap(s) >= targetCap {
			last := len(p.batchSlices) - 1
			p.batchSlices[i] = p.batchSlices[last]
			p.batchSlices[last] = nil
			p.batchSlices = p.batchSlices[:last]
			p.batchSliceMu.Unlock()
			return s[:0]
		}
	}
	if n := len(p.batchSlices); n > 0 {
		// Drop one undersized slice so the pool converges upward to active batch sizes.
		p.batchSlices[n-1] = nil
		p.batchSlices = p.batchSlices[:n-1]
	}
	p.batchSliceMu.Unlock()
	return make([]T, 0, targetCap)
}

func (p *BoundedBatchPool[T]) releaseBatchSlice(items []T) {
	if !p.cfg.ReuseBatchSlice || cap(items) == 0 {
		return
	}
	clear(items[:cap(items)])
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
	if pool := p.pool.Load(); pool != nil {
		stats.Goroutines = poolGoroutines(pool.Running(), pool.IsClosed())
	}
	return stats
}

// QueueDepth returns the accepted-but-not-yet-executing item count.
func (p *BoundedBatchPool[T]) QueueDepth() int {
	if p == nil {
		return 0
	}
	return int(p.queuedDepth.Load())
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

func (p *BoundedBatchPool[T]) popTask() (boundedBatchPoolTask[T], bool) {
	p.mu.Lock()
	task, ok := p.ring.pop()
	hasMore := p.ring.count > 0
	p.mu.Unlock()
	if hasMore {
		p.signalWorkReady()
	}
	return task, ok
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
		task, ok := p.popTask()
		if !ok {
			select {
			case <-p.workReady:
				continue
			case <-p.stop:
				if p.cfg.CancelAcceptedOnClose {
					p.cancelQueued()
					return
				}
				p.drainQueue(&waitTimer)
				return
			}
		}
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
			p.releaseBatchSlice(batch.items)
			p.cancelQueued()
			return
		}
		if !p.submitToExecutor(batch, &waitTimer) {
			return
		}
	}
}

func (p *BoundedBatchPool[T]) drainQueue(waitTimer **time.Timer) {
	for {
		task, ok := p.popTask()
		if !ok {
			p.observeDepth()
			return
		}
		p.observeDepth()
		batch := p.collectBatchWithTimer(task, waitTimer)
		if len(batch.items) == 0 {
			continue
		}
		if !p.submitToExecutor(batch, waitTimer) {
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
		items := append(p.borrowBatchSlice(1, 1), first.item)
		return boundedBatchPoolBatch[T]{
			firstEnqueuedAt: first.enqueuedAt,
			items:           items,
		}
	}
	if maxItems > p.cfg.QueueSize {
		maxItems = p.cfg.QueueSize
	}

	p.mu.Lock()
	ready := p.ring.count
	initialCapacity := min(maxItems, ready+1)
	items := append(p.borrowBatchSlice(initialCapacity, maxItems), first.item)
	popped := 0
	for len(items) < maxItems && p.ring.count > 0 {
		next, ok := p.ring.pop()
		if !ok {
			break
		}
		items = append(items, next.item)
		popped++
	}
	hasMore := p.ring.count > 0
	p.mu.Unlock()
	if hasMore {
		p.signalWorkReady()
	}
	if popped > 0 {
		p.observeDepth()
	}

	if len(items) >= maxItems || opts.MaxWait <= 0 || p.closed.Load() {
		return boundedBatchPoolBatch[T]{
			firstEnqueuedAt: first.enqueuedAt,
			items:           items,
		}
	}

	// Clear any stale wakeup token, then re-check the ring before arming MaxWait
	// so only a fresh peer arrival (or timeout/stop) ends the coalescing window.
	p.drainWorkReadySignal()
	if p.drainReadyInto(&items, maxItems) > 0 || len(items) >= maxItems || p.closed.Load() {
		return boundedBatchPoolBatch[T]{
			firstEnqueuedAt: first.enqueuedAt,
			items:           items,
		}
	}

	timer := resetReusableTimer(waitTimer, opts.MaxWait)
	select {
	case <-p.workReady:
		stopReusableTimer(timer)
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

func (p *BoundedBatchPool[T]) drainReadyInto(items *[]T, maxItems int) int {
	if len(*items) >= maxItems {
		return 0
	}
	p.mu.Lock()
	popped := 0
	for len(*items) < maxItems && p.ring.count > 0 {
		next, ok := p.ring.pop()
		if !ok {
			break
		}
		*items = append(*items, next.item)
		popped++
	}
	hasMore := p.ring.count > 0
	p.mu.Unlock()
	if hasMore {
		p.signalWorkReady()
	}
	if popped > 0 {
		p.observeDepth()
	}
	return popped
}

func (p *BoundedBatchPool[T]) submitToExecutor(batch boundedBatchPoolBatch[T], waitTimer **time.Timer) bool {
	if len(batch.items) == 0 {
		return true
	}
	pool, poolErr := p.ensurePool()
	if poolErr != nil {
		if p.shouldCancelAccepted() {
			p.cancelItems(batch.items)
		} else {
			p.releaseSlots(len(batch.items))
			p.observeDepth()
		}
		p.releaseBatchSlice(batch.items)
		return false
	}
	for {
		if p.shouldCancelAccepted() {
			p.cancelItems(batch.items)
			p.releaseBatchSlice(batch.items)
			return false
		}
		p.extendBatchReady(&batch.items)
		p.taskWG.Add(1)
		err := pool.Invoke(batch)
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
		task, ok := p.popTask()
		if !ok {
			p.observeDepth()
			return
		}
		p.cancelItem(task.item)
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
	if count <= 0 {
		return
	}
	p.mu.Lock()
	if p.reserved <= count {
		p.reserved = 0
	} else {
		p.reserved -= count
	}
	p.queuedDepth.Store(int64(p.reserved))
	p.mu.Unlock()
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
	if pool := p.pool.Load(); pool != nil {
		waiting = pool.Waiting()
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
