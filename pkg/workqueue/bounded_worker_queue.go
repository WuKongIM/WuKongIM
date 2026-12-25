package workqueue

import (
	"context"
	"sync"
	"sync/atomic"

	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
)

const (
	defaultBoundedWorkerRingInitCap  = 16
	boundedWorkerRingShrinkThreshold = 256
)

type boundedWorkerRing[T any] struct {
	buf     []T
	head    int
	count   int
	limit   int
	initCap int
}

func newBoundedWorkerRing[T any](limit int) boundedWorkerRing[T] {
	if limit <= 0 {
		limit = 1
	}
	initCap := defaultBoundedWorkerRingInitCap
	if initCap > limit {
		initCap = limit
	}
	return boundedWorkerRing[T]{limit: limit, initCap: initCap}
}

func (r *boundedWorkerRing[T]) push(item T) bool {
	if r.count >= r.limit {
		return false
	}
	if r.count == len(r.buf) {
		nextCap := len(r.buf) * 2
		if nextCap < r.initCap {
			nextCap = r.initCap
		}
		if nextCap > r.limit {
			nextCap = r.limit
		}
		grown := make([]T, nextCap)
		if r.count > 0 {
			firstLen := min(r.count, len(r.buf)-r.head)
			copy(grown, r.buf[r.head:r.head+firstLen])
			if firstLen < r.count {
				copy(grown[firstLen:], r.buf[:r.count-firstLen])
			}
		}
		r.buf = grown
		r.head = 0
	}
	tail := (r.head + r.count) % len(r.buf)
	r.buf[tail] = item
	r.count++
	return true
}

func (r *boundedWorkerRing[T]) pop() (T, bool) {
	var zero T
	if r.count == 0 {
		return zero, false
	}
	item := r.buf[r.head]
	r.buf[r.head] = zero
	r.head++
	if r.head == len(r.buf) {
		r.head = 0
	}
	r.count--
	if r.count == 0 {
		r.head = 0
		if len(r.buf) > boundedWorkerRingShrinkThreshold {
			r.buf = nil
		}
	}
	return item, true
}

// BoundedWorkerQueueHandler processes one item admitted by a BoundedWorkerQueue.
type BoundedWorkerQueueHandler[T any] func(context.Context, T) error

// BoundedWorkerQueueConfig defines direct worker and admission limits.
type BoundedWorkerQueueConfig struct {
	// Name is a stable low-cardinality name for diagnostics.
	Name string
	// Goroutines receives lifecycle and pool ownership observations.
	Goroutines *goruntimeregistry.Registry
	// Task is the fixed module/task owner of this queue and its workers.
	Task goruntimeregistry.TaskID
	// Workers is the maximum number of concurrent direct worker goroutines.
	Workers int
	// QueueSize bounds accepted work that has not entered a worker.
	QueueSize int
}

// BoundedWorkerQueue admits work into a lazy bounded ring and executes it on
// on-demand direct worker goroutines up to cfg.Workers.
type BoundedWorkerQueue[T any] struct {
	cfg     BoundedWorkerQueueConfig
	handler BoundedWorkerQueueHandler[T]

	stop chan struct{}

	ctx    context.Context
	cancel context.CancelFunc

	mu          sync.Mutex
	workCond    *sync.Cond
	ring        boundedWorkerRing[T]
	spaceWait   chan struct{}
	liveWorkers int
	idleWorkers int
	// closed gates admission and is protected by mu.
	closed bool

	closeOnce sync.Once
	closeErr  error
	workerWG  sync.WaitGroup

	queued         atomic.Int64
	running        atomic.Int64
	rejected       atomic.Int64
	unregisterPool func()
}

// NewBoundedWorkerQueue starts a bounded direct worker queue whose backing ring
// and worker goroutines scale lazily on demand up to configured limits.
func NewBoundedWorkerQueue[T any](cfg BoundedWorkerQueueConfig, handler BoundedWorkerQueueHandler[T]) (*BoundedWorkerQueue[T], error) {
	if cfg.Workers <= 0 || cfg.QueueSize <= 0 || handler == nil {
		return nil, ErrInvalidConfig
	}
	cfg.Goroutines, cfg.Task = normalizeOwnership(cfg.Goroutines, cfg.Task)
	ctx, cancel := context.WithCancel(context.Background())
	q := &BoundedWorkerQueue[T]{
		cfg:     cfg,
		handler: handler,
		ring:    newBoundedWorkerRing[T](cfg.QueueSize),
		stop:    make(chan struct{}),
		ctx:     ctx,
		cancel:  cancel,
	}
	q.workCond = sync.NewCond(&q.mu)
	unregister, err := cfg.Goroutines.RegisterPool(cfg.Task, q.poolStats)
	if err != nil {
		cancel()
		return nil, err
	}
	q.unregisterPool = unregister
	return q, nil
}

// Submit attempts non-blocking bounded admission.
func (q *BoundedWorkerQueue[T]) Submit(ctx context.Context, item T) error {
	return q.submit(ctx, item, false)
}

// SubmitWait waits for bounded admission until ctx is canceled or capacity is available.
func (q *BoundedWorkerQueue[T]) SubmitWait(ctx context.Context, item T) error {
	return q.submit(ctx, item, true)
}

func (q *BoundedWorkerQueue[T]) submit(ctx context.Context, item T, wait bool) error {
	if q == nil {
		return ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	for {
		q.mu.Lock()
		if q.closed {
			q.mu.Unlock()
			return ErrClosed
		}
		if err := q.enqueueWithSlotLocked(item); err == nil {
			spawn := false
			if q.ring.count > q.idleWorkers && q.liveWorkers < q.cfg.Workers && q.handler != nil {
				q.liveWorkers++
				q.workerWG.Add(1)
				spawn = true
			} else if q.workCond != nil {
				q.workCond.Signal()
			}
			q.mu.Unlock()
			if spawn {
				goroutines, task := normalizeOwnership(q.cfg.Goroutines, q.cfg.Task)
				goruntimeregistry.SafeGo(goroutines, task, q.runWorker)
			}
			return nil
		}
		if !wait {
			q.mu.Unlock()
			q.rejected.Add(1)
			return ErrFull
		}
		waitCh := q.spaceWaitLocked()
		stop := q.stop
		q.mu.Unlock()

		select {
		case <-waitCh:
		case <-stop:
			return ErrClosed
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (q *BoundedWorkerQueue[T]) enqueueWithSlotLocked(item T) error {
	if q.closed {
		return ErrClosed
	}
	if !q.ring.push(item) {
		return ErrFull
	}
	q.queued.Add(1)
	return nil
}

func (q *BoundedWorkerQueue[T]) spaceWaitLocked() <-chan struct{} {
	if q.spaceWait == nil {
		q.spaceWait = make(chan struct{})
	}
	return q.spaceWait
}

func (q *BoundedWorkerQueue[T]) notifySpaceLocked() {
	if q.spaceWait != nil {
		close(q.spaceWait)
		q.spaceWait = nil
	}
}

// Close closes admission and drains already accepted work until ctx expires.
func (q *BoundedWorkerQueue[T]) Close(ctx context.Context) error {
	if q == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	q.closeOnce.Do(func() {
		q.mu.Lock()
		q.closed = true
		close(q.stop)
		q.notifySpaceLocked()
		if q.workCond != nil {
			q.workCond.Broadcast()
		}
		noWorkers := q.liveWorkers == 0 && q.ring.count == 0
		q.mu.Unlock()

		if noWorkers {
			q.workerWG.Wait()
			if q.unregisterPool != nil {
				q.unregisterPool()
			}
			q.cancel()
			return
		}

		done := make(chan struct{})
		goruntimeregistry.SafeGo(q.cfg.Goroutines, q.cfg.Task, func() {
			q.workerWG.Wait()
			if q.unregisterPool != nil {
				q.unregisterPool()
			}
			close(done)
		})
		select {
		case <-done:
			q.closeErr = nil
		case <-ctx.Done():
			q.cancel()
			q.closeErr = ctx.Err()
		}
		q.cancel()
	})
	return q.closeErr
}

func (q *BoundedWorkerQueue[T]) poolStats() goruntimeregistry.PoolStats {
	if q == nil {
		return goruntimeregistry.PoolStats{}
	}
	return goruntimeregistry.PoolStats{
		BusyTasks:     q.running.Load(),
		Capacity:      int64(q.cfg.Workers),
		QueueDepth:    int64(q.QueueDepth()),
		QueueCapacity: int64(q.cfg.QueueSize),
		RejectedTotal: q.rejected.Load(),
	}
}

// QueueDepth returns the accepted-but-not-yet-executing item count.
func (q *BoundedWorkerQueue[T]) QueueDepth() int {
	if q == nil {
		return 0
	}
	return int(q.queued.Load())
}

// Workers returns the configured worker count.
func (q *BoundedWorkerQueue[T]) Workers() int {
	if q == nil {
		return 0
	}
	return q.cfg.Workers
}

// QueueCapacity returns the configured admission capacity.
func (q *BoundedWorkerQueue[T]) QueueCapacity() int {
	if q == nil {
		return 0
	}
	return q.cfg.QueueSize
}

// Closed reports whether admission has been closed.
func (q *BoundedWorkerQueue[T]) Closed() bool {
	if q == nil {
		return true
	}
	q.mu.Lock()
	closed := q.closed
	q.mu.Unlock()
	return closed
}

func (q *BoundedWorkerQueue[T]) runWorker() {
	normalExit := false
	defer func() {
		if !normalExit {
			respawn := false
			q.mu.Lock()
			q.liveWorkers--
			if q.ring.count > q.idleWorkers && q.liveWorkers < q.cfg.Workers {
				q.liveWorkers++
				q.workerWG.Add(1)
				respawn = true
			}
			q.mu.Unlock()
			if respawn {
				goruntimeregistry.SafeGo(q.cfg.Goroutines, q.cfg.Task, q.runWorker)
			}
		}
		q.workerWG.Done()
	}()
	for {
		q.mu.Lock()
		for q.ring.count == 0 && !q.closed {
			q.idleWorkers++
			q.workCond.Wait()
			q.idleWorkers--
		}
		item, ok := q.ring.pop()
		if !ok {
			q.liveWorkers--
			normalExit = true
			q.mu.Unlock()
			return
		}
		q.queued.Add(-1)
		q.notifySpaceLocked()
		q.mu.Unlock()
		q.runItem(item)
	}
}

func (q *BoundedWorkerQueue[T]) runItem(item T) {
	q.running.Add(1)
	defer q.running.Add(-1)
	_ = q.handler(q.ctx, item)
}
