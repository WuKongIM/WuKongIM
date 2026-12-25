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

	mu             sync.RWMutex
	closed         bool
	spawnedWorkers int
	slots          map[SlotID]*slot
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
	tickFlushMu           sync.Mutex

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
	// readWaveIdleExpireAt retains phase-locked wave coalescing across upstream
	// cohort cycles (such as 5ms sendPermissionCohortWindow) while still expiring
	// back to the 0ms idle fast path once traffic goes quiet.
	readWaveIdleExpireAt  time.Time
	readWaveLastCoalesced bool
	// readWaveQuietStreak counts consecutive non-coalesced wave flushes while
	// paced wave mode is active so a single Poisson 1-envelope dip does not
	// shatter synchronized 4ms wave coalescing.
	readWaveQuietStreak uint8
	readWaveSlots       []*slot
	readWaveWake        chan struct{}
	readWaveFlushCh     chan struct{}
	readWaveFlushMu     sync.Mutex

	// Auto-compaction pacer caps automatic log compaction to one Slot at a time
	// per Runtime with a bounded inter-Slot cooldown and deferred dispatch.
	compactionMu          sync.Mutex
	compactionInFlight    bool
	compactionNextAt      time.Time
	compactionDeferred    []deferredCompaction
	compactionDeferredSet map[SlotID]int
	hasDeferredCompaction atomic.Bool
	compactionWG          sync.WaitGroup

	// Bounded Runtime-scoped snapshot buffer pool reused across paced async
	// compactions when Storage implements NonRetainingSnapshotStorage and
	// PinnedSnapshot implements ReusablePinnedSnapshot.
	compactionSnapBufMu sync.Mutex
	compactionSnapBufs  [][]byte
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
	r.mu.Lock()
	r.ensureWorkersForSlotsLocked()
	r.mu.Unlock()

	r.wg.Add(1)
	goroutine.SafeGo(r.opts.Goroutines, goroutine.TaskSlotRaftTicker, func() {
		defer r.wg.Done()
		r.runTicker()
	})
}

func (r *Runtime) ensureWorkersForSlotsLocked() {
	if r.closed {
		return
	}
	target := len(r.slots)
	if target < 1 {
		// Keep one baseline scheduler worker alive for read-wave flush signals
		// and first-Slot bootstrap scheduling; scale additional workers with open
		// Slots up to opts.Workers.
		target = 1
	}
	if target > r.opts.Workers {
		target = r.opts.Workers
	}
	for r.spawnedWorkers < target {
		r.spawnedWorkers++
		r.wg.Add(1)
		goroutine.SafeGo(r.opts.Goroutines, goroutine.TaskSlotRaftWorker, func() {
			defer r.wg.Done()
			r.runWorker()
		})
	}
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
			r.runBatchedTickPass()
			r.dispatchDeferredCompaction()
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

// runBatchedTickPass executes one periodic tick pass across all open Slots:
// idle multi-voter leader Slots tick inline under exclusive scheduler ownership
// so their periodic MsgHeartbeat frames pack into one shared Transport.Send
// batch, while followers, single-voter Slots, tracing Slots, and busy Slots
// fall back to markTickPending + scheduler enqueue without holding r.mu.
func (r *Runtime) runBatchedTickPass() {
	r.tickFlushMu.Lock()
	defer r.tickFlushMu.Unlock()
	r.runBatchedTickPassLocked()
}

func (r *Runtime) runBatchedTickPassLocked() {
	r.mu.RLock()
	if r.closed {
		r.mu.RUnlock()
		return
	}
	slots := r.tickSlots[:0]
	for _, g := range r.slots {
		slots = append(slots, g)
	}
	r.mu.RUnlock()
	if len(slots) == 0 {
		r.tickSlots = slots[:0]
		return
	}

	batchTx := borrowBatchTransport()
	defer releaseBatchTransport(batchTx)
	for _, g := range slots {
		select {
		case <-r.stopCh:
			clear(slots)
			r.tickSlots = slots[:0]
			return
		default:
		}
		if !r.tryInlineTick(g, batchTx) {
			g.markTickPending()
			r.scheduler.enqueue(g.id)
		}
	}
	clear(slots)
	r.tickSlots = slots[:0]
	if len(batchTx.envelopes) > 0 {
		_ = r.opts.Transport.Send(context.Background(), batchTx.envelopes)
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

// tryInlineTick executes one periodic Raft tick inline on an idle multi-voter
// leader Slot using exclusive scheduler ownership, appending outbound
// heartbeats to batchTx instead of issuing per-Slot Transport.Send calls.
func (r *Runtime) tryInlineTick(g *slot, batchTx *batchTransport) bool {
	if g == nil {
		return true
	}
	if g.rawNode == nil || g.readBarrierTracing || !g.isMultiVoterLeader() {
		return false
	}
	if !r.scheduler.tryBegin(g.id) {
		return false
	}
	if !g.beginProcessing() {
		r.scheduler.finish(g.id, false)
		return false
	}
	if g.storageCountPaused || g.hasPendingInlineBlocker() || g.rawNode.HasReady() {
		g.finishProcessing()
		r.scheduler.finish(g.id, false)
		return false
	}
	g.statusRefreshedInPass = false
	g.mu.Lock()
	g.tickCount++
	g.rawNode.Tick()
	g.mu.Unlock()
	g.flushNextReadWaveForTick()
	requeue := false
	if g.rawNode.HasReady() {
		_, requeue = g.processReadyWithBatch(context.Background(), r.opts.Transport, batchTx)
	}
	if g.shouldProcess() {
		st := g.rawNode.BasicStatus()
		if st != g.lastRefreshedBasic || g.needsFullStatusRefresh() {
			g.refreshStatus()
		}
	}
	g.finishProcessing()
	r.scheduler.finish(g.id, requeue)
	return true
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
	g.finalizeAsyncCompactionIfIdle()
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
		g.flushNextReadWaveForTick()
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
