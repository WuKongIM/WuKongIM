package channelappend

import (
	"context"
	"runtime"
	"sync/atomic"
	"time"

	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/panjf2000/ants/v2"
)

type workerTask struct {
	fn     func()
	onDone func()
}

// workerPool runs channel append work off the caller stack.
type workerPool struct {
	pool        *ants.PoolWithFuncGeneric[workerTask]
	nonblocking bool
	// logicalInflight reserves non-blocking task capacity until the task body
	// has returned. It excludes idle ants workers, whose Running count is not a
	// usable admission signal when worker purging is disabled.
	logicalInflight atomic.Int64
	busy            atomic.Int64
	rejected        atomic.Int64
	// onStateChange requests a serialized group pressure publication after an
	// executing task releases its busy ownership.
	onStateChange  func()
	unregisterPool func()
}

func newWorkerPool(size int) *workerPool {
	return newWorkerPoolWithAdmission(size, false)
}

// newNonblockingWorkerPool creates a bounded pool whose saturated admission
// returns an error instead of pinning the caller until a worker becomes free.
func newNonblockingWorkerPool(size int) *workerPool {
	return newWorkerPoolWithAdmission(size, true)
}

func newWorkerPoolWithAdmission(size int, nonblocking bool) *workerPool {
	if size <= 0 {
		size = 1
	} else if size > maxWorkerPoolSize {
		size = maxWorkerPoolSize
	}
	p := &workerPool{nonblocking: nonblocking}
	pool, err := ants.NewPoolWithFuncGeneric(
		size,
		p.runTask,
		ants.WithNonblocking(nonblocking),
		ants.WithDisablePurge(true),
		ants.WithPanicHandler(func(recovered any) {
			goruntimeregistry.Default().ReportPoolPanic(goruntimeregistry.TaskChannelAppendWorkerPool, recovered)
		}),
	)
	if err != nil {
		panic("channelappend: create worker pool: " + err.Error())
	}
	p.pool = pool
	unregister, err := goruntimeregistry.Default().RegisterPool(goruntimeregistry.TaskChannelAppendWorkerPool, p.poolStats)
	if err != nil {
		pool.Release()
		panic("channelappend: register worker pool: " + err.Error())
	}
	p.unregisterPool = unregister
	return p
}

func (p *workerPool) runTask(task workerTask) {
	p.busy.Add(1)
	if !p.nonblocking {
		defer p.finishBusyTask()
		if task.onDone != nil {
			defer task.onDone()
		}
		task.fn()
		return
	}
	defer func() {
		p.finishBusyTask()
		remaining := p.logicalInflight.Add(-1)
		if remaining < 0 {
			panic("channelappend: worker pool logical inflight underflow")
		}
		if task.onDone != nil {
			task.onDone()
		}
	}()
	task.fn()
}

// submit runs fn on a pooled goroutine. It blocks briefly if all workers are busy.
func (p *workerPool) submit(fn func()) error {
	return p.submitWithCompletion(fn, nil)
}

// submitWithCompletion runs onDone after logical non-blocking capacity is
// released. A just-completed ants worker may not yet have returned to its idle
// queue, so the capacity owner retries that tiny handoff window instead of
// reporting a false overload to the durable retry scheduler.
func (p *workerPool) submitWithCompletion(fn func(), onDone func()) error {
	task := workerTask{fn: fn, onDone: onDone}
	if !p.nonblocking {
		return p.pool.Invoke(task)
	}
	if !p.tryAcquireLogicalCapacity() {
		p.rejected.Add(1)
		return ants.ErrPoolOverload
	}
	for {
		err := p.pool.Invoke(task)
		if err == nil {
			return nil
		}
		if err == ants.ErrPoolOverload {
			// logical capacity proves a prior task has returned; ants only needs
			// to finish putting that worker back on its idle queue.
			runtime.Gosched()
			continue
		}
		p.logicalInflight.Add(-1)
		if err == ants.ErrPoolOverload {
			p.rejected.Add(1)
		}
		return err
	}
}

func (p *workerPool) finishBusyTask() {
	p.busy.Add(-1)
	if p.onStateChange != nil {
		p.onStateChange()
	}
}

func (p *workerPool) tryAcquireLogicalCapacity() bool {
	capacity := int64(p.pool.Cap())
	for {
		inflight := p.logicalInflight.Load()
		if inflight >= capacity {
			return false
		}
		if p.logicalInflight.CompareAndSwap(inflight, inflight+1) {
			return true
		}
	}
}

// running reports logical admitted tasks for a non-blocking pool and currently
// executing ants workers for a blocking pool.
func (p *workerPool) running() int {
	return int(p.busy.Load())
}

// capacity reports the configured worker capacity.
func (p *workerPool) capacity() int {
	return p.pool.Cap()
}

// waiting reports the number of callers blocked waiting for a worker.
func (p *workerPool) waiting() int {
	return p.pool.Waiting()
}

func (p *workerPool) stop(ctx context.Context) error {
	done := make(chan struct{})
	goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskChannelAppendPoolRelease, func() {
		p.pool.Release()
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for p.pool.Running() > 0 {
			<-ticker.C
		}
		if p.unregisterPool != nil {
			p.unregisterPool()
		}
		close(done)
	})
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *workerPool) poolStats() goruntimeregistry.PoolStats {
	if p == nil || p.pool == nil {
		return goruntimeregistry.PoolStats{}
	}
	goroutines := p.pool.Running()
	if !p.pool.IsClosed() {
		goroutines++
	}
	return goruntimeregistry.PoolStats{
		Goroutines:    int64(goroutines),
		BusyTasks:     int64(p.running()),
		Capacity:      int64(p.capacity()),
		QueueDepth:    int64(p.waiting()),
		RejectedTotal: p.rejected.Load(),
	}
}
