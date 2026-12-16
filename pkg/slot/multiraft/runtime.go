package multiraft

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/goroutine"
)

type Runtime struct {
	opts Options

	mu     sync.RWMutex
	closed bool
	slots  map[SlotID]*slot
	// opening reserves identities before a constructor may mutate durable data.
	opening   map[SlotID]struct{}
	openWG    sync.WaitGroup
	scheduler *scheduler
	apply     *applyPipeline
	storage   *storagePipeline
	stopCh    chan struct{}
	wg        sync.WaitGroup
	inflight  atomic.Int64
	// inflightObservationMu linearizes absolute inflight publications. A delayed
	// older worker reloads the latest physical count before it reaches the sink.
	inflightObservationMu sync.Mutex
	tickSlots             []*slot

	// readBarrierMu protects the Runtime-scoped readBarrierRequest and batch free-lists.
	// Keeping pooled channels scoped to this Runtime preserves testing/synctest bubbles.
	readBarrierMu        sync.Mutex
	readBarriersClosed   bool
	readBarrierFree      []*readBarrierRequest
	readBarrierBatchFree [3][]*readBarrierBatch

	// readWaveWindow bounds adaptive runtime-wide cross-Slot ReadBarrier wave
	// coalescing under sustained concurrency. Idle and sequential single-caller
	// traffic bypasses this window with 0ms delay.
	readWaveWindow         time.Duration
	readWaveMu             sync.Mutex
	readWaveClosed         bool
	readWaveArmed          bool
	readWaveFlushEarly     bool
	readWaveDeadline       time.Time
	readWaveLastFlushAt    time.Time
	readWaveNextEligibleAt time.Time
	readWaveLastCoalesced  bool
	readWaveSlots          []*slot
	readWaveWake           chan struct{}
	readWaveFlushCh        chan struct{}
	readWaveFlushMu        sync.Mutex
}

func New(opts Options) (*Runtime, error) {
	opts.Raft = NormalizeRaftOptions(opts.Raft)
	if opts.NodeID == 0 ||
		opts.TickInterval <= 0 ||
		opts.Workers <= 0 ||
		opts.Transport == nil ||
		opts.Raft.ElectionTick <= 0 ||
		opts.Raft.HeartbeatTick <= 0 ||
		opts.Raft.ElectionTick <= opts.Raft.HeartbeatTick {
		return nil, ErrInvalidOptions
	}
	if err := ValidateRaftOptions(opts.Raft); err != nil {
		return nil, err
	}

	budget, err := newStorageBudget(opts.Workers, opts.Raft.MaxApplyingTasks)
	if err != nil {
		return nil, err
	}

	rt := &Runtime{
		opts:            opts,
		slots:           make(map[SlotID]*slot),
		opening:         make(map[SlotID]struct{}),
		scheduler:       newScheduler(opts.Observer),
		apply:           newApplyPipeline(opts.Workers, opts.Goroutines, opts.Observer),
		stopCh:          make(chan struct{}),
		readWaveWindow:  defaultReadBarrierWaveWindow,
		readWaveWake:    make(chan struct{}, 1),
		readWaveFlushCh: make(chan struct{}, 1),
	}
	rt.storage = newStoragePipeline(opts.Workers, budget, opts.Goroutines)
	if opts.Observer != nil {
		opts.Observer.SetSchedulerWorkers(opts.Workers)
	}
	rt.start()
	return rt, nil
}

func (r *Runtime) start() {
	for i := 0; i < r.opts.Workers; i++ {
		r.wg.Add(1)
		goroutine.SafeGo(r.opts.Goroutines, goroutine.TaskSlotRaftWorker, func() {
			defer r.wg.Done()
			r.runWorker()
		})
	}

	r.wg.Add(1)
	goroutine.SafeGo(r.opts.Goroutines, goroutine.TaskSlotRaftTicker, func() {
		defer r.wg.Done()
		r.runTicker()
	})
}

func (r *Runtime) runWorker() {
	for {
		select {
		case <-r.stopCh:
			return
		case <-r.readWaveFlushCh:
			r.flushScheduledReadWaves()
		case slotID := <-r.scheduler.ch:
			r.scheduler.begin(slotID)
			r.inflight.Add(1)
			r.observeSchedulerInflight()
			started := time.Now()
			requeue := r.processSlot(slotID)
			r.observeSchedulerTask("process_slot", time.Since(started))
			r.inflight.Add(-1)
			r.observeSchedulerInflight()
			r.scheduler.finish(slotID, requeue)
		}
	}
}

func (r *Runtime) runTicker() {
	ticker := time.NewTicker(r.opts.TickInterval)
	defer ticker.Stop()

	var (
		waveTimer  *time.Timer
		waveTimerC <-chan time.Time
	)
	stopWaveTimer := func() {
		if waveTimer != nil {
			if !waveTimer.Stop() {
				select {
				case <-waveTimer.C:
				default:
				}
			}
		}
		waveTimerC = nil
	}
	defer stopWaveTimer()

	for {
		select {
		case <-r.stopCh:
			return
		case <-ticker.C:
			r.enqueueTickForOpenSlots()
		case <-r.readWaveWake:
			armed, flushEarly, deadline := r.readWaveTimerState()
			if !armed {
				stopWaveTimer()
				continue
			}
			if flushEarly {
				stopWaveTimer()
				r.signalReadWaveFlush()
				continue
			}
			d := time.Until(deadline)
			if d <= 0 {
				stopWaveTimer()
				r.signalReadWaveFlush()
				continue
			}
			if waveTimer == nil {
				waveTimer = time.NewTimer(d)
			} else {
				if !waveTimer.Stop() {
					select {
					case <-waveTimer.C:
					default:
					}
				}
				waveTimer.Reset(d)
			}
			waveTimerC = waveTimer.C
		case <-waveTimerC:
			waveTimerC = nil
			r.signalReadWaveFlush()
		}
	}
}

func (r *Runtime) enqueueTickForOpenSlots() {
	slots := r.tickSlots[:0]
	r.mu.RLock()
	for _, g := range r.slots {
		slots = append(slots, g)
	}
	r.mu.RUnlock()
	for _, g := range slots {
		g.markTickPending()
		r.scheduler.enqueue(g.id)
	}
	clear(slots)
	r.tickSlots = slots[:0]
}

func (r *Runtime) processSlot(slotID SlotID) bool {
	r.mu.RLock()
	g := r.slots[slotID]
	r.mu.RUnlock()
	if g == nil {
		return false
	}
	if !g.beginProcessing() {
		return false
	}
	defer g.finishProcessing()
	g.statusRefreshedInPass = false

	worked := false
	defer func() {
		if worked && g.shouldProcess() {
			g.refreshStatusAfterPass()
		}
	}()
	if g.storageCountPaused {
		// Reliable completion publication already schedules this Slot. Consume
		// refunds before admitting more inputs; HasReady alone must not spin.
		worked = g.drainStorageCompletions()
		if !g.shouldProcess() || g.storagePipeline.budget.slotCountFull(g) {
			return false
		}
		g.setStorageCountPaused(false)
	}
	worked = g.processRequests() || worked
	if !g.shouldProcess() {
		return false
	}
	// Storage responses can expose more Ready work. Give queued controls a
	// turn in this bounded owner pass while physical persistence runs separately.
	readyWorked, _ := g.processReady(context.Background(), r.opts.Transport)
	worked = readyWorked || worked
	if g.storageCountPaused {
		return false
	}

	if !g.shouldProcess() {
		return false
	}
	if g.processTick() {
		worked = true
		g.flushNextReadWave()
	}
	if !g.shouldProcess() {
		return false
	}
	readyProcessed, _ := g.processReady(context.Background(), r.opts.Transport)
	worked = readyProcessed || worked
	if g.storageCountPaused {
		return false
	}

	if !g.shouldProcess() {
		return false
	}
	worked = g.processControls(context.Background()) || worked
	if !g.shouldProcess() {
		return false
	}
	if g.flushNextReadWaveIfIdle() {
		worked = true
	}
	if !g.shouldProcess() {
		return false
	}
	readyProcessed, requeue := g.processReady(context.Background(), r.opts.Transport)
	worked = readyProcessed || worked
	if g.storageCountPaused {
		return false
	}
	g.compactAfterStorage()
	return requeue
}

func (r *Runtime) observeSchedulerInflight() {
	if r != nil && r.opts.Observer != nil {
		r.inflightObservationMu.Lock()
		defer r.inflightObservationMu.Unlock()
		r.opts.Observer.SetSchedulerInflight(int(r.inflight.Load()))
	}
}

func (r *Runtime) observeSchedulerTask(task string, d time.Duration) {
	if d < 0 {
		d = 0
	}
	if r != nil && r.opts.Observer != nil {
		r.opts.Observer.ObserveSchedulerTask(task, d)
	}
}

// ProposalsQuiescent reports whether every local Slot has completed all
// ordinary proposals admitted before the caller's external fence boundary.
func (r *Runtime) ProposalsQuiescent() bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	if r.closed {
		r.mu.RUnlock()
		return false
	}
	slots := make([]*slot, 0, len(r.slots))
	for _, localSlot := range r.slots {
		slots = append(slots, localSlot)
	}
	r.mu.RUnlock()
	for _, localSlot := range slots {
		if !localSlot.proposalsQuiescent() {
			return false
		}
	}
	return true
}
