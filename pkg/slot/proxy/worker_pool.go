package proxy

import (
	"sync"
	"sync/atomic"
	"time"

	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
)

const (
	// slotProxyWorkerIdleTTL bounds idle lifetime of warm helper workers so
	// unclosed unit-test Stores reap cleanly (including under testing/synctest)
	// while steady-state traffic reuses warm pre-labeled workers with 0 spawns.
	slotProxyWorkerIdleTTL   = 10 * time.Second
	maxSlotProxyBatchHelpers = 64
)

// slotBatchWorkerPool reuses bounded, pre-labeled helper workers for
// Store.runSlotMetadataBatchWorkers instead of spawning SafeGo per batch.
type slotBatchWorkerPool struct {
	closed    atomic.Bool
	taskChPtr atomic.Pointer[chan *slotMetadataBatchDispatch]
	spawns    atomic.Int64

	mu     sync.Mutex
	stopCh chan struct{}
	active int
	wg     sync.WaitGroup
}

func (p *slotBatchWorkerPool) dispatch(task goruntimeregistry.TaskID, d *slotMetadataBatchDispatch) {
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
		goruntimeregistry.SafeGo(nil, task, d.workerFn)
		return
	}
	chPtr := p.taskChPtr.Load()
	if chPtr == nil {
		ch := make(chan *slotMetadataBatchDispatch)
		chPtr = &ch
		p.stopCh = make(chan struct{})
		p.taskChPtr.Store(chPtr)
	}
	if p.active < maxSlotProxyBatchHelpers {
		p.active++
		p.wg.Add(1)
		p.spawns.Add(1)
		taskCh := *chPtr
		stopCh := p.stopCh
		p.mu.Unlock()
		goruntimeregistry.SafeGo(nil, task, func() {
			p.runWorker(taskCh, stopCh, d)
		})
		return
	}
	p.mu.Unlock()
	goruntimeregistry.SafeGo(nil, task, d.workerFn)
}

func (p *slotBatchWorkerPool) runWorker(
	taskCh chan *slotMetadataBatchDispatch,
	stopCh chan struct{},
	first *slotMetadataBatchDispatch,
) {
	defer func() {
		p.mu.Lock()
		p.active--
		p.mu.Unlock()
		p.wg.Done()
	}()
	first.runWorker()
	timer := time.NewTimer(slotProxyWorkerIdleTTL)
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
			timer.Reset(slotProxyWorkerIdleTTL)
		case <-stopCh:
			return
		case <-timer.C:
			return
		}
	}
}

func (p *slotBatchWorkerPool) close() {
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

// cohortWorkerPool reuses bounded, pre-labeled cohort workers for
// Store.startSendPermissionCohort instead of spawning SafeGo per cohort.
type cohortWorkerPool struct {
	closed    atomic.Bool
	taskChPtr atomic.Pointer[chan *sendPermissionCohort]
	spawns    atomic.Int64

	mu     sync.Mutex
	stopCh chan struct{}
	active int
	wg     sync.WaitGroup
}

func (p *cohortWorkerPool) dispatch(s *Store, c *sendPermissionCohort) {
	if !p.closed.Load() {
		if chPtr := p.taskChPtr.Load(); chPtr != nil {
			select {
			case *chPtr <- c:
				return
			default:
			}
		}
	}

	p.mu.Lock()
	if p.closed.Load() {
		p.mu.Unlock()
		goruntimeregistry.SafeGo(goruntimeregistry.Default(), goruntimeregistry.TaskSlotPermissionBatch, func() {
			defer s.permissionCohortWG.Done()
			s.runSendPermissionCohort(c)
		})
		return
	}
	chPtr := p.taskChPtr.Load()
	if chPtr == nil {
		ch := make(chan *sendPermissionCohort)
		chPtr = &ch
		p.stopCh = make(chan struct{})
		p.taskChPtr.Store(chPtr)
	}
	if p.active < sendPermissionCohortMaxActive {
		p.active++
		p.wg.Add(1)
		p.spawns.Add(1)
		taskCh := *chPtr
		stopCh := p.stopCh
		p.mu.Unlock()
		goruntimeregistry.SafeGo(goruntimeregistry.Default(), goruntimeregistry.TaskSlotPermissionBatch, func() {
			p.runWorker(s, taskCh, stopCh, c)
		})
		return
	}
	p.mu.Unlock()
	goruntimeregistry.SafeGo(goruntimeregistry.Default(), goruntimeregistry.TaskSlotPermissionBatch, func() {
		defer s.permissionCohortWG.Done()
		s.runSendPermissionCohort(c)
	})
}

func (p *cohortWorkerPool) runWorker(
	s *Store,
	taskCh chan *sendPermissionCohort,
	stopCh chan struct{},
	first *sendPermissionCohort,
) {
	defer func() {
		p.mu.Lock()
		p.active--
		p.mu.Unlock()
		p.wg.Done()
	}()
	exec := func(c *sendPermissionCohort) {
		defer s.permissionCohortWG.Done()
		s.runSendPermissionCohort(c)
	}
	exec(first)
	timer := time.NewTimer(slotProxyWorkerIdleTTL)
	defer timer.Stop()
	for {
		select {
		case c := <-taskCh:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			exec(c)
			timer.Reset(slotProxyWorkerIdleTTL)
		case <-stopCh:
			return
		case <-timer.C:
			return
		}
	}
}

func (p *cohortWorkerPool) close() {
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
