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

const (
	defaultReleaseTimeout = 100 * time.Millisecond
	executorRetryDelay    = 10 * time.Microsecond
)

// BoundedPoolHandler processes one item admitted by a BoundedPool.
type BoundedPoolHandler[T any] func(context.Context, T) error

// BoundedPoolConfig defines worker and admission limits for a bounded pool.
type BoundedPoolConfig struct {
	// Name is a stable low-cardinality name used in observations.
	Name string
	// Goroutines receives lifecycle and pool ownership observations.
	Goroutines *goruntimeregistry.Registry
	// Task is the fixed module/task owner of this pool and its auxiliary goroutines.
	Task goruntimeregistry.TaskID
	// Workers is the maximum number of concurrently executing handler calls.
	Workers int
	// QueueSize bounds accepted work that has not yet entered the executor.
	QueueSize int
	// ReleaseTimeout bounds graceful ants pool release after Close.
	ReleaseTimeout time.Duration
	// Observer receives low-level pool events. It must be concurrency-safe and non-blocking.
	Observer BoundedPoolObserver
}

// BoundedPool admits work into a lazy bounded ring and executes it on an ants pool.
type BoundedPool[T any] struct {
	cfg     BoundedPoolConfig
	handler BoundedPoolHandler[T]

	stop      chan struct{}
	workReady chan struct{}

	mu              sync.Mutex
	ring            boundedWorkerRing[boundedPoolTask[T]]
	reserved        int
	spaceWait       chan struct{}
	dispatchStarted bool

	ctx    context.Context
	cancel context.CancelFunc
	pool   atomic.Pointer[ants.PoolWithFuncGeneric[boundedPoolTask[T]]]

	closed      atomic.Bool
	queuedDepth atomic.Int64
	running     atomic.Int64
	rejected    atomic.Int64

	closeOnce      sync.Once
	closeErr       error
	dispatchWG     sync.WaitGroup
	taskWG         sync.WaitGroup
	unregisterPool func()
}

type boundedPoolTask[T any] struct {
	item       T
	enqueuedAt time.Time
}

// NewBoundedPool starts a bounded worker pool.
func NewBoundedPool[T any](cfg BoundedPoolConfig, handler BoundedPoolHandler[T]) (*BoundedPool[T], error) {
	if cfg.Workers <= 0 || cfg.QueueSize <= 0 || handler == nil {
		return nil, ErrInvalidConfig
	}
	if cfg.ReleaseTimeout <= 0 {
		cfg.ReleaseTimeout = defaultReleaseTimeout
	}
	cfg.Goroutines, cfg.Task = normalizeOwnership(cfg.Goroutines, cfg.Task)
	ctx, cancel := context.WithCancel(context.Background())
	p := &BoundedPool[T]{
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

// Submit attempts non-blocking bounded admission.
func (p *BoundedPool[T]) Submit(ctx context.Context, item T) error {
	return p.submit(ctx, item, false)
}

// SubmitWait waits for bounded admission until ctx is canceled or capacity is available.
func (p *BoundedPool[T]) SubmitWait(ctx context.Context, item T) error {
	return p.submit(ctx, item, true)
}

func (p *BoundedPool[T]) ensureRingLocked() {
	if p.ring.limit <= 0 {
		limit := p.cfg.QueueSize
		if limit <= 0 {
			limit = 1
		}
		p.ring = newBoundedWorkerRing[boundedPoolTask[T]](limit)
	}
}

func (p *BoundedPool[T]) ensurePoolLocked() (*ants.PoolWithFuncGeneric[boundedPoolTask[T]], error) {
	if pool := p.pool.Load(); pool != nil {
		return pool, nil
	}
	pool, err := ants.NewPoolWithFuncGeneric[boundedPoolTask[T]](
		p.cfg.Workers,
		p.runTask,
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

func (p *BoundedPool[T]) ensurePool() (*ants.PoolWithFuncGeneric[boundedPoolTask[T]], error) {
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

func (p *BoundedPool[T]) spaceWaitLocked() <-chan struct{} {
	if p.spaceWait == nil {
		p.spaceWait = make(chan struct{})
	}
	return p.spaceWait
}

func (p *BoundedPool[T]) notifySpaceLocked() {
	if p.spaceWait != nil {
		close(p.spaceWait)
		p.spaceWait = nil
	}
}

func (p *BoundedPool[T]) signalWorkReady() {
	if p.workReady == nil {
		return
	}
	select {
	case p.workReady <- struct{}{}:
	default:
	}
}

func (p *BoundedPool[T]) reserveSlotsForTest(n int) {
	p.mu.Lock()
	p.reserved += n
	p.queuedDepth.Store(int64(p.reserved))
	p.mu.Unlock()
}

func (p *BoundedPool[T]) submit(ctx context.Context, item T, wait bool) error {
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
	for {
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
		if p.reserved < p.cfg.QueueSize {
			var pool *ants.PoolWithFuncGeneric[boundedPoolTask[T]]
			if p.handler != nil {
				var err error
				pool, err = p.ensurePoolLocked()
				if err != nil {
					p.mu.Unlock()
					p.observeAdmission(resultError)
					return err
				}
			}
			if p.ring.push(boundedPoolTask[T]{item: item, enqueuedAt: time.Now()}) {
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
		}
		if !wait {
			p.mu.Unlock()
			p.rejected.Add(1)
			p.observeAdmission(resultFull)
			return ErrFull
		}
		waitCh := p.spaceWaitLocked()
		p.mu.Unlock()
		select {
		case <-waitCh:
		case <-p.stop:
			p.observeAdmission(resultClosed)
			return ErrClosed
		case <-ctx.Done():
			err := ctx.Err()
			p.observeAdmission(contextResult(err))
			return err
		}
	}
}

// Close closes admission and drains already accepted work until ctx expires.
func (p *BoundedPool[T]) Close(ctx context.Context) error {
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
		p.notifySpaceLocked()
		close(p.stop)
		p.mu.Unlock()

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
	})
	return p.closeErr
}

func (p *BoundedPool[T]) poolStats() goruntimeregistry.PoolStats {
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
func (p *BoundedPool[T]) QueueDepth() int {
	if p == nil {
		return 0
	}
	return int(p.queuedDepth.Load())
}

// Workers returns the configured worker capacity.
func (p *BoundedPool[T]) Workers() int {
	if p == nil {
		return 0
	}
	return p.cfg.Workers
}

// QueueCapacity returns the configured admission capacity.
func (p *BoundedPool[T]) QueueCapacity() int {
	if p == nil {
		return 0
	}
	return p.cfg.QueueSize
}

func (p *BoundedPool[T]) popTask() (boundedPoolTask[T], bool) {
	p.mu.Lock()
	task, ok := p.ring.pop()
	hasMore := p.ring.count > 0
	p.mu.Unlock()
	if hasMore {
		p.signalWorkReady()
	}
	return task, ok
}

func (p *BoundedPool[T]) dispatch() {
	defer p.dispatchWG.Done()
	var retryTimer *time.Timer
	defer func() {
		if retryTimer != nil {
			retryTimer.Stop()
		}
	}()
	for {
		if task, ok := p.popTask(); ok {
			p.observeDepth()
			if !p.submitToExecutor(task, &retryTimer) {
				return
			}
			continue
		}
		select {
		case <-p.workReady:
		case <-p.stop:
			p.drainQueue(&retryTimer)
			return
		}
	}
}

func (p *BoundedPool[T]) drainQueue(retryTimer **time.Timer) {
	for {
		task, ok := p.popTask()
		if !ok {
			p.observeDepth()
			return
		}
		if !p.submitToExecutor(task, retryTimer) {
			return
		}
	}
}

func (p *BoundedPool[T]) submitToExecutor(task boundedPoolTask[T], retryTimer **time.Timer) bool {
	pool, poolErr := p.ensurePool()
	if poolErr != nil {
		p.releaseSlots(1)
		p.observeDepth()
		return false
	}
	for {
		p.taskWG.Add(1)
		err := pool.Invoke(task)
		if err == nil {
			// Release the slot inside runTask on worker entry so the handler
			// always observes freed queue capacity even if it starts before
			// Invoke returns here.
			return true
		}
		p.taskWG.Done()
		if errors.Is(err, ants.ErrPoolClosed) {
			p.releaseSlots(1)
			p.observeDepth()
			return false
		}
		if !errors.Is(err, ants.ErrPoolOverload) {
			p.releaseSlots(1)
			p.observeDepth()
			return true
		}
		timer := resetReusableTimer(retryTimer, executorRetryDelay)
		select {
		case <-timer.C:
		case <-p.ctx.Done():
			stopReusableTimer(timer)
			p.releaseSlots(1)
			p.observeDepth()
			return false
		}
	}
}

func resetReusableTimer(timerPtr **time.Timer, d time.Duration) *time.Timer {
	timer := *timerPtr
	if timer == nil {
		timer = time.NewTimer(d)
		*timerPtr = timer
		return timer
	}
	stopReusableTimer(timer)
	timer.Reset(d)
	return timer
}

func stopReusableTimer(timer *time.Timer) {
	if timer == nil {
		return
	}
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
}

func (p *BoundedPool[T]) runTask(task boundedPoolTask[T]) {
	defer p.taskWG.Done()
	p.releaseSlots(1)
	p.observeDepth()
	running := int(p.running.Add(1))
	p.observeWorker(running)
	defer func() {
		running := int(p.running.Add(-1))
		p.observeWorker(running)
	}()
	p.observeWait(time.Since(task.enqueuedAt))
	started := time.Now()
	var err error
	defer func() {
		if v := recover(); v != nil {
			p.observeTask(resultPanic, nil, time.Since(started))
			panic(v)
		}
		p.observeTask(errorResult(err), err, time.Since(started))
	}()
	err = p.handler(p.ctx, task.item)
}

func (p *BoundedPool[T]) releaseSlots(count int) {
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
	p.notifySpaceLocked()
	p.mu.Unlock()
}

func (p *BoundedPool[T]) observeCapacity() {
	p.observe(BoundedPoolObservation{
		Name:          p.cfg.Name,
		Kind:          observationCapacity,
		QueueCapacity: p.cfg.QueueSize,
		Workers:       p.cfg.Workers,
	})
}

func (p *BoundedPool[T]) observeDepth() {
	p.observe(BoundedPoolObservation{
		Name:          p.cfg.Name,
		Kind:          observationDepth,
		QueueDepth:    p.QueueDepth(),
		QueueCapacity: p.cfg.QueueSize,
		Workers:       p.cfg.Workers,
	})
}

func (p *BoundedPool[T]) observeAdmission(result string) {
	p.observe(BoundedPoolObservation{
		Name:          p.cfg.Name,
		Kind:          observationAdmission,
		Result:        result,
		QueueDepth:    p.QueueDepth(),
		QueueCapacity: p.cfg.QueueSize,
		Workers:       p.cfg.Workers,
	})
}

func (p *BoundedPool[T]) observeWait(wait time.Duration) {
	p.observe(BoundedPoolObservation{
		Name:          p.cfg.Name,
		Kind:          observationWait,
		QueueDepth:    p.QueueDepth(),
		QueueCapacity: p.cfg.QueueSize,
		Workers:       p.cfg.Workers,
		Wait:          nonNegativeDuration(wait),
	})
}

func (p *BoundedPool[T]) observeTask(result string, err error, duration time.Duration) {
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

func (p *BoundedPool[T]) observeWorker(running int) {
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

func (p *BoundedPool[T]) observe(obs BoundedPoolObservation) {
	if p == nil || p.cfg.Observer == nil {
		return
	}
	p.cfg.Observer.ObserveBoundedPool(obs)
}

func contextResult(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return resultCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return resultTimeout
	default:
		return resultError
	}
}

func errorResult(err error) string {
	switch {
	case err == nil:
		return resultOK
	case errors.Is(err, ErrFull):
		return resultFull
	case errors.Is(err, ErrClosed):
		return resultClosed
	default:
		return contextResult(err)
	}
}

func nonNegativeDuration(d time.Duration) time.Duration {
	if d < 0 {
		return 0
	}
	return d
}
