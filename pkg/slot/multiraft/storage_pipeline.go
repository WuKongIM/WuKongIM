package multiraft

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/observability/rpctrace"
	raft "go.etcd.io/raft/v3"
	"go.etcd.io/raft/v3/raftpb"
)

const (
	inlineStorageRespCap          = 8
	inlineStorageEntriesCap       = 8
	maxPooledStorageWorkApplyData = 64 << 10
	maxPooledStorageQueueCap      = 32
)

// storageWork is one accepted Ready's local messages. The append FIFO also
// orders apply-only work behind prior HardState.Commit persistence, without
// inventing a Raft response or performing an empty Save.
type storageWork struct {
	slot                *slot
	append, apply       raftpb.Message
	hasAppend, hasApply bool
	lease               *storageLease
	transport           Transport
	commitBefore        uint64
	// acceptedTerm is the actual owner term at Ready acceptance. An append
	// without a HardState has Term zero and cannot identify a safe batch.
	acceptedTerm uint64

	// pool and remainingParts track deterministic async work recycling.
	// A pooled storageWork returns to pool only on the single atomic transition
	// of remainingParts to 0. Stored as a plain uint32 (accessed via sync/atomic)
	// so value copies in tests do not trip go vet copylocks.
	pool           *storagePipeline
	remainingParts uint32

	// Inline backing storage for common multi-response / multi-entry Ready
	// paths; sliced without overlap across append and apply.
	inlineLease     storageLease
	inlineHardState raftpb.HardState
	inlineResp      [inlineStorageRespCap]raftpb.Message
	inlineEntries   [inlineStorageEntriesCap]raftpb.Entry
	// applyDataSlab reuses a bounded backing slice for borrowed normal
	// w.apply.Entries payloads across recycled storageWork lifetimes.
	applyDataSlab []byte
}

func (w *storageWork) armParts(parts uint8) {
	if w != nil {
		atomic.StoreUint32(&w.remainingParts, uint32(parts))
	}
}

func (w *storageWork) releaseParts(mask uint8) {
	if w == nil || w.pool == nil {
		return
	}
	for {
		cur := atomic.LoadUint32(&w.remainingParts)
		if cur == 0 {
			return
		}
		next := cur &^ uint32(mask)
		if atomic.CompareAndSwapUint32(&w.remainingParts, cur, next) {
			if next == 0 {
				w.pool.releaseWork(w)
			}
			return
		}
	}
}

func (w *storageWork) completePart(part uint8) {
	if w == nil {
		return
	}
	w.lease.complete(part)
	w.releaseParts(part)
}

func (w *storageWork) retire() {
	if w == nil {
		return
	}
	w.lease.retire()
	w.releaseParts(storageAppendPart | storageApplyPart)
}

// cloneMessagesIntoInline detaches append and apply messages into w's inline
// response and entry arrays without aliasing across append and apply.
func (w *storageWork) cloneMessagesIntoInline() {
	respOff := 0
	entryOff := 0
	if w.hasAppend {
		var respBuf []raftpb.Message
		var entryBuf []raftpb.Entry
		if n := len(w.append.Responses); n > 0 && respOff+n <= len(w.inlineResp) {
			respBuf = w.inlineResp[respOff : respOff : respOff+n]
			respOff += n
		}
		if n := len(w.append.Entries); n > 0 && entryOff+n <= len(w.inlineEntries) {
			entryBuf = w.inlineEntries[entryOff : entryOff : entryOff+n]
			entryOff += n
		}
		w.append = cloneStorageMessageWithSlab(w.append, respBuf, entryBuf, nil)
	}
	if w.hasApply {
		var respBuf []raftpb.Message
		var entryBuf []raftpb.Entry
		if n := len(w.apply.Responses); n > 0 && respOff+n <= len(w.inlineResp) {
			respBuf = w.inlineResp[respOff : respOff : respOff+n]
		}
		if n := len(w.apply.Entries); n > 0 && entryOff+n <= len(w.inlineEntries) {
			entryBuf = w.inlineEntries[entryOff : entryOff : entryOff+n]
		}
		var applySlab *[]byte
		if w.slot != nil && w.slot.supportsBorrowedApplyData && w.apply.Snapshot == nil && entriesAllNormal(w.apply.Entries) {
			applySlab = &w.applyDataSlab
		}
		w.apply = cloneStorageMessageWithSlab(w.apply, respBuf, entryBuf, applySlab)
	}
}

type storageCompletion struct {
	work    *storageWork
	part    uint8
	persist PersistentState
	err     error
}

// storagePipeline serializes append work per generation and caps physical
// worker concurrency. Completion memory was prepaid by each Ready's lease.
type storagePipeline struct {
	mu             sync.Mutex
	closed         bool
	maxWorkers     int
	spawnedWorkers int
	busyWorkers    int
	goroutines     *goroutine.Registry
	queues         map[*slot][]*storageWork
	queueFree      [][]*storageWork
	ready          chan *slot
	stop           chan struct{}
	wg             sync.WaitGroup
	budget         *storageBudget

	// workPoolMu is a leaf mutex guarding bounded storageWork reuse; drained on close().
	workPoolMu     sync.Mutex
	workPoolClosed bool
	workFree       []*storageWork
}

func (p *storagePipeline) acquireWork() *storageWork {
	if p == nil {
		return &storageWork{}
	}
	p.workPoolMu.Lock()
	if n := len(p.workFree); n > 0 {
		w := p.workFree[n-1]
		p.workFree[n-1] = nil
		p.workFree = p.workFree[:n-1]
		p.workPoolMu.Unlock()
		w.pool = p
		return w
	}
	p.workPoolMu.Unlock()
	return &storageWork{pool: p}
}

func (p *storagePipeline) releaseWork(w *storageWork) {
	if p == nil || w == nil {
		return
	}
	slab := w.applyDataSlab
	if cap(slab) > maxPooledStorageWorkApplyData {
		slab = nil
	} else {
		slab = slab[:0]
	}
	*w = storageWork{applyDataSlab: slab}
	maxFree := max(16, p.budget.nodeCount)
	p.workPoolMu.Lock()
	if !p.workPoolClosed && len(p.workFree) < maxFree {
		p.workFree = append(p.workFree, w)
	}
	p.workPoolMu.Unlock()
}

func newStoragePipeline(workers int, budget *storageBudget, registry *goroutine.Registry) *storagePipeline {
	if workers <= 0 {
		workers = 1
	}
	return &storagePipeline{
		maxWorkers: workers,
		goroutines: registry,
		queues:     make(map[*slot][]*storageWork),
		ready:      make(chan *slot, budget.nodeCount),
		stop:       make(chan struct{}),
		budget:     budget,
	}
}

func (p *storagePipeline) maybeSpawnWorkerLocked() {
	if p.closed || p.spawnedWorkers >= p.maxWorkers {
		return
	}
	idle := p.spawnedWorkers - p.busyWorkers
	if len(p.ready) > idle {
		p.spawnedWorkers++
		p.wg.Add(1)
		goroutine.SafeGo(p.goroutines, goroutine.TaskSlotRaftWorker, func() {
			defer p.wg.Done()
			p.run()
		})
	}
}

// enqueue transfers prepaid Ready ownership to its generation's append FIFO.
// Admission and the running-task count are published before workers can see it.
func (p *storagePipeline) enqueue(w *storageWork) error {
	g := w.slot
	g.mu.Lock()
	if err := g.admissionErrLocked(); err != nil {
		g.mu.Unlock()
		return err
	}
	g.storageTasks++
	g.mu.Unlock()
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		g.mu.Lock()
		g.storageTasks--
		g.mu.Unlock()
		return ErrRuntimeClosed
	}
	q := p.queues[g]
	if q == nil {
		q = p.acquireQueueLocked()
	}
	p.queues[g] = append(q, w)
	if len(q) == 0 {
		p.ready <- g
		p.maybeSpawnWorkerLocked()
	}
	p.mu.Unlock()
	return nil
}

func (p *storagePipeline) acquireQueueLocked() []*storageWork {
	if n := len(p.queueFree); n > 0 {
		q := p.queueFree[n-1]
		p.queueFree[n-1] = nil
		p.queueFree = p.queueFree[:n-1]
		return q[:0]
	}
	return make([]*storageWork, 0, storageSlotOwners)
}

func (p *storagePipeline) finishQueuePrefixLocked(g *slot, count int) {
	orig := p.queues[g]
	if len(orig) <= count {
		clear(orig)
		delete(p.queues, g)
		maxFree := 16
		if p.budget != nil && p.budget.nodeCount > maxFree {
			maxFree = p.budget.nodeCount
		}
		if cap(orig) > 0 && cap(orig) <= maxPooledStorageQueueCap && len(p.queueFree) < maxFree {
			p.queueFree = append(p.queueFree, orig[:0])
		}
		return
	}
	remaining := copy(orig, orig[count:])
	clear(orig[remaining:len(orig)])
	p.queues[g] = orig[:remaining]
	p.ready <- g
	p.maybeSpawnWorkerLocked()
}

// run freezes a bounded compatible append prefix, then rotates to other Slots.
// It fences failures and drops queue references before publishing each original
// completion. Arrivals during Save always wait for a later turn.
func (p *storagePipeline) run() {
	for {
		select {
		case <-p.stop:
			return
		case g := <-p.ready:
			var selected [storageSlotOwners]*storageWork
			p.mu.Lock()
			p.busyWorkers++
			frozen := copy(selected[:], p.queues[g])
			p.mu.Unlock()
			count := storageAppendBatchSize(selected[:frozen])
			clear(selected[count:])
			var persist PersistentState
			var err error
			if count == 1 {
				persist, err = g.runStorageAppend(context.Background(), selected[0], nil)
			} else {
				err = g.runStorageAppendBatch(context.Background(), selected[:count])
			}
			// Stop this generation before the FIFO can begin any successor Save.
			// Waiting for the owner to consume the error could persist a later
			// HardState.Commit over an undurable predecessor.
			if err != nil {
				g.fail(err)
			}
			// Drop the queue's payload reference before completion can refund it.
			// Keep nil running-prefix sentinels until publication, preserving FIFO
			// against a concurrent enqueue for this same generation.
			p.mu.Lock()
			clear(p.queues[g][:count])
			p.mu.Unlock()
			for i := 0; i < count; i++ {
				w := selected[i]
				selected[i] = nil
				member := persist
				persist = PersistentState{}
				if count > 1 && err == nil {
					member = storageAppendMemberState(w)
				}
				g.publishStorageCompletion(storageCompletion{work: w, part: storageAppendPart, persist: member, err: err})
			}
			p.mu.Lock()
			p.busyWorkers--
			p.finishQueuePrefixLocked(g, count)
			p.mu.Unlock()
		}
	}
}

func (p *storagePipeline) close() {
	if p != nil {
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return
		}
		p.closed = true
		close(p.stop)
		p.mu.Unlock()
		p.wg.Wait()
		p.mu.Lock()
		clear(p.queueFree)
		p.queueFree = nil
		p.mu.Unlock()
		p.workPoolMu.Lock()
		p.workPoolClosed = true
		clear(p.workFree)
		p.workFree = nil
		p.workPoolMu.Unlock()
	}
}

func storageAppendReady(m raftpb.Message) raft.Ready {
	rd := raft.Ready{Entries: m.Entries, HardState: raftpb.HardState{Term: m.Term, Vote: m.Vote, Commit: m.Commit}}
	if m.Snapshot != nil {
		rd.Snapshot = *m.Snapshot
	}
	return rd
}

func (g *slot) acquireSave(ctx context.Context, owner *ownerStorageToken) (bool, error) {
	if g.storagePipeline == nil {
		return false, nil
	}
	prior := owner.setStage(ownerStagePermit)
	defer owner.setStage(prior)
	select {
	case g.storagePipeline.budget.saves <- struct{}{}:
		return true, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func (g *slot) releaseSave() {
	if g.storagePipeline != nil {
		<-g.storagePipeline.budget.saves
	}
}

// runStorageAppend executes only physical persistence. Memory and RawNode
// mutation remain with the Raft owner after the completion is consumed.
func (g *slot) runStorageAppend(ctx context.Context, w *storageWork, owner *ownerStorageToken) (PersistentState, error) {
	if err := g.currentErr(); err != nil {
		return PersistentState{}, err
	}
	if !w.hasAppend {
		return PersistentState{}, nil
	}
	rd := storageAppendReady(w.append)
	var err error
	if len(rd.Entries) > 0 || !raft.IsEmptyHardState(rd.HardState) || !raft.IsEmptySnap(rd.Snapshot) {
		var acquired bool
		acquired, err = g.acquireSave(ctx, owner)
		if err != nil {
			return PersistentState{}, err
		}
		if acquired {
			defer g.releaseSave()
		}
		// Close can begin while this accepted work waits for a node IO permit.
		// Skip work that has not entered Storage; already entered calls still join.
		if err := g.currentErr(); err != nil {
			return PersistentState{}, err
		}
	}
	var stage rpctrace.Stage
	if g.readBarrierTracing {
		stage = readySaveStage(rd)
		g.beginReadReadyOverlay(stage, false)
	}
	persist, err := g.storageView.persistReadyDurableInto(ctx, rd, &w.inlineHardState)
	if g.readBarrierTracing {
		g.endReadReadyOverlay(stage, err, false)
	}
	if err != nil {
		return PersistentState{}, err
	}
	g.observePersistedStorageWork(w)
	return persist, nil
}

// observePersistedStorageWork keeps the fault boundary per original Ready even
// when several members shared one physical Save.
func (g *slot) observePersistedStorageWork(w *storageWork) {
	// This fault marker observes persisted but not yet quorum-committed bytes.
	// The owner captures the commit boundary before handing work to this lane.
	persistMatch := ""
	// gofail: var wkSlotPersistedCommandMatch string
	// persistMatch = wkSlotPersistedCommandMatch
	if persistMatch != "" {
		for _, entry := range w.append.Entries {
			if matchesSlotFaultCommand(entry.Data, persistMatch) && entry.Index > w.commitBefore {
				// gofail: var wkSlotPersistedUncommitted bool
				// _ = wkSlotPersistedUncommitted
			}
		}
	}
}

// publishStorageCompletion never enters the bounded, lossy network queue.
// Closed/fatal generations retire work after its physical call has returned,
// so shutdown does not need a Raft owner that has already stopped.
func (g *slot) publishStorageCompletion(c storageCompletion) {
	g.mu.Lock()
	retired := g.closed || g.fatalErr != nil
	if !retired {
		if g.storageCompletions == nil {
			g.storageCompletions = g.inlineStorageCompletions[:0]
		}
		wasInlineFull := cap(g.storageCompletions) == len(g.inlineStorageCompletions) && len(g.storageCompletions) == len(g.inlineStorageCompletions)
		g.storageCompletions = append(g.storageCompletions, c)
		if wasInlineFull {
			clear(g.inlineStorageCompletions[:])
		}
	} else {
		c.work.retire()
	}
	if c.part == storageAppendPart {
		g.storageTasks--
	} else if g.applying > 0 {
		g.applying--
	}
	if g.cond != nil {
		g.cond.Broadcast()
	}
	wake := g.storageWake
	notify := g.storageNotify
	g.mu.Unlock()
	if wake != nil {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	if notify != nil {
		notify()
	}
}

// drainStorageCompletions runs only on the Raft owner. It publishes durable
// memory, steps original responses and retires credits in completion order.
func (g *slot) drainStorageCompletions() bool {
	worked := false
	for {
		g.mu.Lock()
		if len(g.storageCompletions) == 0 {
			g.mu.Unlock()
			return worked
		}
		c := g.storageCompletions[0]
		copy(g.storageCompletions, g.storageCompletions[1:])
		g.storageCompletions[len(g.storageCompletions)-1] = storageCompletion{}
		g.storageCompletions = g.storageCompletions[:len(g.storageCompletions)-1]
		if len(g.storageCompletions) == 0 {
			if cap(g.storageCompletions) > len(g.inlineStorageCompletions) {
				clear(g.inlineStorageCompletions[:])
			}
			g.storageCompletions = g.inlineStorageCompletions[:0]
		}
		retired := g.closed || g.fatalErr != nil
		g.mu.Unlock()
		worked = true
		if retired {
			c.work.retire()
			continue
		}
		if c.err != nil {
			g.fail(c.err)
			c.work.retire()
			continue
		}
		if c.part == storageAppendPart {
			if err := g.storageView.applyReadyToMemory(c.persist); err != nil {
				g.fail(err)
				c.work.retire()
				continue
			}
			if c.work.hasAppend {
				g.deliverStorageResponses(context.Background(), c.work.append.Responses, c.work.transport)
			}
			if c.work.hasApply {
				task := applyTask{slot: g, entries: c.work.apply.Entries, appliedBefore: g.appliedIndex(), storageWork: c.work}
				if err := g.apply.enqueue(task); err != nil {
					g.fail(err)
					c.work.retire()
					continue
				}
			}
		} else {
			g.deliverStorageResponses(context.Background(), c.work.apply.Responses, c.work.transport)
		}
		c.work.completePart(c.part)
	}
}

func (g *slot) deliverStorageResponses(ctx context.Context, messages []raftpb.Message, transport Transport) {
	start := 0
	for i, m := range messages {
		if m.To == uint64(g.nodeID()) {
			g.sendReadyMessages(ctx, messages[start:i], transport)
			if err := g.rawNode.Step(m); err != nil {
				g.fail(err)
				return
			}
			start = i + 1
		}
	}
	g.sendReadyMessages(ctx, messages[start:], transport)
}

func (g *slot) sendReadyMessages(ctx context.Context, messages []raftpb.Message, transport Transport) {
	if len(messages) == 0 {
		return
	}
	g.transportBuf = wrapMessagesIntoForTransport(g.transportBuf[:0], g.id, messages, transport)
	if g.readBarrierTracing {
		g.beginReadReadyOverlay(rpctrace.StageSlotRaftSend, true)
	}
	err := transport.Send(ctx, g.transportBuf)
	if g.readBarrierTracing {
		g.endReadReadyOverlay(rpctrace.StageSlotRaftSend, err, true)
	}
	clear(g.transportBuf)
	g.transportBuf = g.transportBuf[:0]
}

// waitStorageIdle is owner-only and drains private completions while joining
// both lanes. It never waits under either pipeline lock or for its own callback.
func (g *slot) waitStorageIdle(ctx context.Context, owner *ownerStorageToken) error {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		g.drainStorageCompletions()
		g.mu.Lock()
		idle := g.storageTasks == 0 && g.applying == 0 && len(g.storageCompletions) == 0
		wake := g.storageWake
		g.mu.Unlock()
		if idle {
			return ctx.Err()
		}
		prior := owner.setStage(ownerStageDrain)
		if wake == nil {
			err := g.waitApplyIdle(ctx)
			owner.setStage(prior)
			return err
		}
		select {
		case <-wake:
			owner.setStage(prior)
		case <-ctx.Done():
			owner.setStage(prior)
			return ctx.Err()
		}
	}
}

// retireStorageCompletions runs after the generation's physical lanes join.
func (g *slot) retireStorageCompletions() {
	g.mu.Lock()
	g.retireStorageCompletionsLocked()
	g.mu.Unlock()
}

// retireStorageCompletionsLocked drops completed payloads before refunding them.
// In-flight append/apply work is absent from this mailbox and remains charged
// until its physical call returns and publishes its own completion.
func (g *slot) retireStorageCompletionsLocked() {
	for i := range g.storageCompletions {
		work := g.storageCompletions[i].work
		g.storageCompletions[i] = storageCompletion{}
		work.retire()
	}
	if cap(g.storageCompletions) > len(g.inlineStorageCompletions) {
		clear(g.inlineStorageCompletions[:])
	}
	g.storageCompletions = g.inlineStorageCompletions[:0]
}
