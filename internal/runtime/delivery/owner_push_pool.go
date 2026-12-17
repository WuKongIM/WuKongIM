package delivery

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
)

const (
	ownerPushWorkerIdleTTL  = 10 * time.Second
	maxOwnerPushPoolWorkers = 64
)

type boundedRunDispatch struct {
	next     atomic.Int64
	count    int
	run      func(int)
	wg       sync.WaitGroup
	workerFn func()

	// Optional zero-closure multi-owner batch state used by Runtime.runMultiOwnerBatches
	// when run == nil and rt != nil. All fields are cleared before returning to the pool.
	rt            *Runtime
	ctx           context.Context
	plan          onlinedelivery.RecipientDeliveryPlan
	resolved      []TargetPresenceResult
	owners        []ownerRouteBucket
	routeBacking  []onlinedelivery.Route
	failureStack  [inlineOwnerBuckets]PlanFailureSample
	ownerFailures []PlanFailureSample
}

var boundedRunDispatchPool = sync.Pool{
	New: func() any {
		d := &boundedRunDispatch{}
		d.workerFn = d.runWorker
		return d
	},
}

func (d *boundedRunDispatch) runLoop() {
	if d.run != nil {
		for {
			index := int(d.next.Add(1) - 1)
			if index >= d.count {
				return
			}
			d.run(index)
		}
	}
	rt := d.rt
	ctx := d.ctx
	plan := d.plan
	resolved := d.resolved
	owners := d.owners
	routeBacking := d.routeBacking
	ownerFailures := d.ownerFailures
	for {
		index := int(d.next.Add(1) - 1)
		if index >= d.count {
			return
		}
		bucket := owners[index]
		routes := routeBacking[bucket.offset : bucket.offset+bucket.count]
		if sample := rt.runOwnerBatches(ctx, plan, resolved, bucket.nodeID, routes); sample.Err != nil {
			ownerFailures[index] = sample
		}
	}
}

func (d *boundedRunDispatch) clearMultiOwnerState() {
	clear(d.failureStack[:])
	d.ownerFailures = nil
	d.rt = nil
	d.ctx = nil
	d.plan = onlinedelivery.RecipientDeliveryPlan{}
	d.resolved = nil
	d.owners = nil
	d.routeBacking = nil
	d.run = nil
	d.count = 0
}

func (d *boundedRunDispatch) runWorker() {
	defer d.wg.Done()
	d.runLoop()
}

// ownerPushWorkerPool reuses bounded, pre-labeled owner-push helper goroutines
// for one Runtime generation instead of calling goroutine.SafeGo per plan.
type ownerPushWorkerPool struct {
	registry   *goruntimeregistry.Registry
	maxWorkers int

	closed    atomic.Bool
	taskChPtr atomic.Pointer[chan *boundedRunDispatch]
	spawns    atomic.Int64

	mu     sync.Mutex
	stopCh chan struct{}
	active int
	wg     sync.WaitGroup
}

func newOwnerPushWorkerPool(registry *goruntimeregistry.Registry, maxWorkers int) *ownerPushWorkerPool {
	if maxWorkers <= 0 {
		maxWorkers = 1
	}
	if maxWorkers > maxOwnerPushPoolWorkers {
		maxWorkers = maxOwnerPushPoolWorkers
	}
	return &ownerPushWorkerPool{
		registry:   registry,
		maxWorkers: maxWorkers,
	}
}

func (p *ownerPushWorkerPool) dispatch(d *boundedRunDispatch) {
	if !p.closed.Load() {
		if chPtr := p.taskChPtr.Load(); chPtr != nil {
			select {
			case *chPtr <- d:
				return
			default:
			}
		}
	}

	p.mu.Lock()
	if p.closed.Load() {
		p.mu.Unlock()
		goruntimeregistry.SafeGo(p.registry, goruntimeregistry.TaskOnlineDeliveryOwnerPush, d.workerFn)
		return
	}
	chPtr := p.taskChPtr.Load()
	if chPtr == nil {
		ch := make(chan *boundedRunDispatch)
		chPtr = &ch
		p.stopCh = make(chan struct{})
		p.taskChPtr.Store(chPtr)
	}
	if p.active < p.maxWorkers {
		p.active++
		p.wg.Add(1)
		p.spawns.Add(1)
		taskCh := *chPtr
		stopCh := p.stopCh
		p.mu.Unlock()
		goruntimeregistry.SafeGo(p.registry, goruntimeregistry.TaskOnlineDeliveryOwnerPush, func() {
			p.runWorker(taskCh, stopCh, d)
		})
		return
	}
	p.mu.Unlock()
	goruntimeregistry.SafeGo(p.registry, goruntimeregistry.TaskOnlineDeliveryOwnerPush, d.workerFn)
}

func (p *ownerPushWorkerPool) runWorker(
	taskCh chan *boundedRunDispatch,
	stopCh chan struct{},
	first *boundedRunDispatch,
) {
	defer func() {
		p.mu.Lock()
		p.active--
		p.mu.Unlock()
		p.wg.Done()
	}()
	first.runWorker()
	timer := time.NewTimer(ownerPushWorkerIdleTTL)
	defer timer.Stop()
	for {
		select {
		case d := <-taskCh:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			d.runWorker()
			timer.Reset(ownerPushWorkerIdleTTL)
		case <-stopCh:
			return
		case <-timer.C:
			return
		}
	}
}

func (p *ownerPushWorkerPool) close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.closed.Swap(true) {
		p.mu.Unlock()
		return
	}
	if p.stopCh != nil {
		close(p.stopCh)
	}
	p.mu.Unlock()
	p.wg.Wait()
}
