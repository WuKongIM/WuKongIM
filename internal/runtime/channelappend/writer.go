package channelappend

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
)

// channelWriter is the single-writer state machine for one locally authoritative channel.
// Invariant: at most one goroutine advances a writer at a time (guarded by scheduled).
type channelWriter struct {
	key string

	// ports are the dependencies used to advance this writer's state machine.
	ports writerPorts

	// scheduled reports whether a worker is already queued to advance this writer.
	scheduled atomic.Bool
	// lastIdleUnixNano records when this writer last drained all work, or zero while active.
	lastIdleUnixNano atomic.Int64

	// mu guards state, inbox, and the phase transitions inside advance.
	mu    sync.Mutex
	state *channelState
	// inbox holds submitted batches not yet drained into the channelState pending queue.
	inbox []submittedBatch
	// drainInbox is a bounded reusable spare slice swapped with inbox on drain
	// so steady-state enqueue avoids per-batch slice allocations.
	drainInbox []submittedBatch
	// preparedScratch is owned exclusively by the single active advance goroutine
	// and cleared after each admitPreparedInboxLocked pass.
	preparedScratch []preparedSend
	// coalesceWaiting and coalesceWake wake waitForInboxCoalesce immediately when
	// incoming batches reach inboxCoalesceMaxItems, eliminating polling tickers.
	coalesceWaiting bool
	coalesceWake    chan struct{}
	// coalesceTimer is owned exclusively by the single active advance goroutine
	// and released whenever advance exits idle.
	coalesceTimer *time.Timer
	// commitRetryQueued is guarded by mu and de-duplicates this writer in the
	// global post-commit retry FIFO.
	commitRetryQueued bool
	// commitRetryTurn lets the FIFO-selected writer attempt pool admission while
	// all newer durable commits remain queued behind the contended gate.
	commitRetryTurn bool
	// advanceFn caches w.advance once per writer so writerAdvanceScheduler avoids
	// allocating a closure per scheduled writer turn.
	advanceFn func()
}

const maxPooledInboxCap = 64

// submittedBatch is one admitted SubmitLocal or SubmitLocalOne call awaiting prepare+append.
type submittedBatch struct {
	target     AuthorityTarget
	items      []SendBatchItem
	singleItem [1]SendBatchItem
	hasSingle  bool
	future     *Future
}

func (b *submittedBatch) itemCount() int {
	if b.hasSingle {
		return 1
	}
	return len(b.items)
}

func (b *submittedBatch) itemSlice() []SendBatchItem {
	if b.hasSingle {
		return b.singleItem[:]
	}
	return b.items
}

// preparedInboxBatch pairs an accepted submitted batch identity with its lock-free prepare outcome.
type preparedInboxBatch struct {
	target  AuthorityTarget
	future  *Future
	outcome prepareOutcome
}

type realtimeDispatch struct {
	target AuthorityTarget
	items  []preparedSend
}

// writerPorts are the dependencies a writer needs to advance its state machine.
type writerPorts struct {
	prepare        preparePorts
	append         appendPorts
	commit         commitPorts
	appendPool     *workerPool
	postCommitPool *workerPool
	handoff        *postCommitHandoff
	commitRetries  *postCommitRetryScheduler
	schedule       func(*channelWriter)
	runtimeCtx     context.Context
	coalesceTimers *coalesceTimerPool
	metrics        *groupMetrics

	inboxCoalesceWindow   time.Duration
	inboxCoalesceMaxItems int
}

func newChannelWriter(target AuthorityTarget, limits channelStateLimits) *channelWriter {
	w := &channelWriter{
		key:   targetKey(target),
		state: newChannelState(target, limits),
	}
	w.advanceFn = w.advance
	return w
}

func (w *channelWriter) advanceCallback() func() {
	if w.advanceFn != nil {
		return w.advanceFn
	}
	return w.advance
}

// enqueue appends a batch to the inbox and reports whether the caller should
// schedule this writer onto a worker (true only on the scheduled false->true edge).
func (w *channelWriter) enqueue(batch submittedBatch) bool {
	w.lastIdleUnixNano.Store(0)
	w.mu.Lock()
	w.inbox = append(w.inbox, batch)
	if w.coalesceWaiting && w.coalesceWake != nil && w.inboxItemCountLocked() >= w.ports.inboxCoalesceMaxItems {
		select {
		case w.coalesceWake <- struct{}{}:
		default:
		}
	}
	w.mu.Unlock()
	return w.tryActivate()
}

// tryActivate marks the writer scheduled. It returns true only for the
// goroutine that won the false->true transition, which then owns advancing it.
func (w *channelWriter) tryActivate() bool {
	return w.scheduled.CompareAndSwap(false, true)
}

// deactivate clears the scheduled flag and reports whether more work arrived
// after the caller stopped advancing (caller must re-activate if true).
func (w *channelWriter) deactivate() bool {
	w.mu.Lock()
	more := w.deactivateLocked()
	w.mu.Unlock()
	return more
}

// deactivateLocked performs the scheduled-to-idle transition while w.mu is held.
func (w *channelWriter) deactivateLocked() bool {
	more := w.hasRunnableWorkLocked()
	if !more {
		// Release the writer-owned coalesce timer before publishing scheduled=false
		// so the next activated advance goroutine never races on w.coalesceTimer.
		w.releaseCoalesceTimer()
		w.lastIdleUnixNano.Store(time.Now().UnixNano())
	}
	w.scheduled.Store(false)
	return more
}

func (w *channelWriter) hasRunnableWorkLocked() bool {
	if w.commitRetryQueued {
		// A queued durable commit owns the channel's next retry turn. New append
		// work may be prepared, but it parks until that turn is selected instead
		// of pinning a blocking appendPool submit ahead of the old commit.
		return false
	}
	includeCommit := w.ports.commit.hasPostCommitWork() && !w.commitRetryQueued
	return len(w.inbox) > 0 || w.state.hasRunnableWork(includeCommit)
}

func (w *channelWriter) inboxItemCountLocked() int {
	count := 0
	for i := range w.inbox {
		count += w.inbox[i].itemCount()
	}
	return count
}

// waitForInboxCoalesce gives nearby same-channel submissions a tiny bounded
// window to join the current writer pass. It never holds channelWriter.mu
// while sleeping.
func (w *channelWriter) waitForInboxCoalesce() {
	window := w.ports.inboxCoalesceWindow
	maxItems := w.ports.inboxCoalesceMaxItems
	if window <= 0 || maxItems <= 1 {
		return
	}
	w.mu.Lock()
	shouldWait := len(w.inbox) > 0 && w.inboxItemCountLocked() < maxItems
	if !shouldWait {
		w.mu.Unlock()
		return
	}
	if w.coalesceWake == nil {
		w.coalesceWake = make(chan struct{}, 1)
	} else {
		select {
		case <-w.coalesceWake:
		default:
		}
	}
	wake := w.coalesceWake
	w.coalesceWaiting = true
	w.mu.Unlock()

	deadline := time.Time{}
	const maxDirectWait = 5 * time.Millisecond
	if window > maxDirectWait {
		deadline = time.Now().Add(window)
	}

	var done <-chan struct{}
	if w.ports.runtimeCtx != nil {
		done = w.ports.runtimeCtx.Done()
	}

	var pooledTimer *time.Timer
	if w.ports.coalesceTimers != nil {
		defer func() {
			if pooledTimer != nil {
				w.ports.coalesceTimers.release(pooledTimer)
			}
		}()
	}

	for {
		step := window
		if !deadline.IsZero() {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				break
			}
			if remaining > maxDirectWait {
				step = maxDirectWait
			} else {
				step = remaining
			}
		}
		var timer *time.Timer
		if w.ports.coalesceTimers != nil {
			if pooledTimer == nil {
				pooledTimer = w.ports.coalesceTimers.acquire(step)
			} else {
				pooledTimer.Reset(step)
			}
			timer = pooledTimer
		} else {
			if w.coalesceTimer == nil {
				w.coalesceTimer = time.NewTimer(step)
			} else {
				w.coalesceTimer.Reset(step)
			}
			timer = w.coalesceTimer
		}
		timedOut := false
		select {
		case <-done:
		case <-timer.C:
			timedOut = true
		case <-wake:
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		if !timedOut || deadline.IsZero() {
			break
		}
		w.mu.Lock()
		ready := len(w.inbox) == 0 || w.inboxItemCountLocked() >= maxItems
		w.mu.Unlock()
		if ready {
			break
		}
	}
	w.mu.Lock()
	w.coalesceWaiting = false
	w.mu.Unlock()
}

func (w *channelWriter) releaseCoalesceTimer() {
	if w.coalesceTimer == nil {
		return
	}
	if !w.coalesceTimer.Stop() {
		select {
		case <-w.coalesceTimer.C:
		default:
		}
	}
	w.coalesceTimer = nil
}

func (w *channelWriter) idleExpired(now time.Time, idleRetention time.Duration) bool {
	if w == nil || idleRetention <= 0 || w.scheduled.Load() {
		return false
	}
	w.mu.Lock()
	idle := len(w.inbox) == 0 && !w.state.hasPendingWork()
	w.mu.Unlock()
	if !idle {
		return false
	}
	idleAt := w.lastIdleUnixNano.Load()
	if idleAt == 0 {
		return false
	}
	return !time.Unix(0, idleAt).Add(idleRetention).After(now)
}

// advance pushes the writer's state machine forward as far as it can without
// blocking, submitting blocking append and post-commit effects to isolated pools.
// Exactly one goroutine runs advance for a given writer at a time.
func (w *channelWriter) advance() {
	if !w.ports.commit.hasPostCommitWork() {
		w.advanceAppendOnly()
		return
	}
	var appendEff appendEffect
	var preparedBuf [2]preparedInboxBatch
	for {
		w.waitForInboxCoalesce()
		w.mu.Lock()
		inbox := w.takeInboxLocked()
		if len(inbox) > 0 {
			w.mu.Unlock()
			prepared := w.prepareInboxInto(preparedBuf[:0], inbox)
			w.mu.Lock()
			realtime, handoffRejected := w.admitPreparedInboxLocked(prepared)
			w.recycleInboxLocked(inbox)
			w.mu.Unlock()
			w.resetPreparedScratch()
			clear(prepared)
			w.observeHandoffRejection(handoffRejected)
			w.runRealtimeDispatches(realtime)
			w.mu.Lock()
		}
		retryTurn := w.commitRetryTurn
		hasAppend := false
		var commitT *commitTask
		if retryTurn {
			// The FIFO-selected writer admits only its old durable commit in this
			// pass. A later ordinary pass resumes append-first processing.
			commitT = w.nextCommitTaskLocked()
			if commitT == nil {
				hasAppend = w.nextAppendLocked(&appendEff)
			}
		} else if !w.commitRetryQueued {
			hasAppend = w.nextAppendLocked(&appendEff)
			commitT = w.nextCommitTaskLocked()
		}
		if !hasAppend && commitT == nil {
			more := w.deactivateLocked()
			w.mu.Unlock()
			if more && w.tryActivate() {
				continue // work arrived during the deactivate window; keep going
			}
			return
		}
		w.mu.Unlock()

		if hasAppend {
			w.runAppend(&appendEff)
		}
		if commitT != nil {
			w.runCommitTask(commitT)
		}
	}
}

func (w *channelWriter) advanceAppendOnly() {
	var appendEff appendEffect
	var preparedBuf [2]preparedInboxBatch
	for {
		w.waitForInboxCoalesce()
		w.mu.Lock()
		inbox := w.takeInboxLocked()
		if len(inbox) > 0 {
			w.mu.Unlock()
			prepared := w.prepareInboxInto(preparedBuf[:0], inbox)
			w.mu.Lock()
			realtime, handoffRejected := w.admitPreparedInboxLocked(prepared)
			w.recycleInboxLocked(inbox)
			w.mu.Unlock()
			w.resetPreparedScratch()
			clear(prepared)
			w.observeHandoffRejection(handoffRejected)
			w.runRealtimeDispatches(realtime)
			w.mu.Lock()
		}
		hasAppend := w.nextAppendLocked(&appendEff)
		if !hasAppend {
			more := w.deactivateLocked()
			w.mu.Unlock()
			if more && w.tryActivate() {
				continue // work arrived during the deactivate window; keep going
			}
			return
		}
		w.mu.Unlock()

		w.runAppend(&appendEff)
	}
}

// takeInboxLocked detaches all currently accepted inbox batches from the writer.
func (w *channelWriter) takeInboxLocked() []submittedBatch {
	if len(w.inbox) == 0 {
		return nil
	}
	inbox := w.inbox
	w.inbox = w.drainInbox[:0]
	w.drainInbox = nil
	return inbox
}

// recycleInboxLocked clears drained inbox entries and retains a bounded spare
// slice for the next enqueue pass.
func (w *channelWriter) recycleInboxLocked(inbox []submittedBatch) {
	clear(inbox)
	if cap(inbox) > 0 && cap(inbox) <= maxPooledInboxCap && cap(inbox) > cap(w.drainInbox) {
		w.drainInbox = inbox[:0]
	}
}

func (w *channelWriter) resetPreparedScratch() {
	if len(w.preparedScratch) > 0 {
		clear(w.preparedScratch)
	}
	if cap(w.preparedScratch) > maxPooledPreparedSendCap {
		w.preparedScratch = nil
	} else if w.preparedScratch != nil {
		w.preparedScratch = w.preparedScratch[:0]
	}
}

// prepareInbox runs CPU-side send preparation outside channelWriter.mu.
func (w *channelWriter) prepareInbox(inbox []submittedBatch) []preparedInboxBatch {
	return w.prepareInboxInto(nil, inbox)
}

func (w *channelWriter) prepareInboxInto(dst []preparedInboxBatch, inbox []submittedBatch) []preparedInboxBatch {
	if len(inbox) == 0 {
		return nil
	}
	var prepared []preparedInboxBatch
	if cap(dst) >= len(inbox) {
		prepared = dst[:0]
	} else {
		prepared = make([]preparedInboxBatch, 0, len(inbox))
	}
	totalItems := 0
	for i := range inbox {
		totalItems += inbox[i].itemCount()
	}
	scratch := w.preparedScratch[:0]
	if cap(scratch) < totalItems {
		scratch = make([]preparedSend, 0, totalItems)
	}
	for i := range inbox {
		batch := &inbox[i]
		batch.future.rpcTrace.beginPrepare()
		var outcome prepareOutcome
		outcome, scratch = prepareBatchInto(scratch, w.ports.runtimeCtx, batch.itemSlice(), w.ports.prepare, batch.target.WriteFenced)
		batch.future.rpcTrace.endPrepare(outcome.results)
		prepared = append(prepared, preparedInboxBatch{
			target:  batch.target,
			future:  batch.future,
			outcome: outcome,
		})
	}
	w.preparedScratch = scratch
	return prepared
}

// admitPreparedInboxLocked moves prepared work into channelState while w.mu is held.
func (w *channelWriter) admitPreparedInboxLocked(prepared []preparedInboxBatch) ([]realtimeDispatch, int) {
	var realtime []realtimeDispatch
	handoffRejected := 0
	for i := range prepared {
		dispatches, rejected := w.admitPreparedLocked(prepared[i].target, prepared[i].future, prepared[i].outcome)
		realtime = append(realtime, dispatches...)
		handoffRejected += rejected
	}
	return realtime, handoffRejected
}

// admitPreparedLocked applies prepare results: completes terminal items on the
// future immediately and enqueues append-bound items, honoring canAdmit backpressure.
func (w *channelWriter) admitPreparedLocked(target AuthorityTarget, future *Future, outcome prepareOutcome) ([]realtimeDispatch, int) {
	itemCount := outcome.itemCount
	if itemCount == 0 {
		itemCount = len(outcome.results)
	}
	setOutcomeResult := func(index int, res SendBatchItemResult) {
		if outcome.results == nil {
			outcome.results = make([]SendBatchItemResult, itemCount)
		}
		outcome.results[index] = res
	}
	handoffRejected := 0
	for _, item := range outcome.canonicalResults {
		if !preparedCommandMatchesTarget(target, item.command) {
			setOutcomeResult(item.index, SendBatchItemResult{Err: ErrStaleRoute, PayloadNotRetained: item.command.PayloadLease != nil})
		}
	}

	var pendingStack [64]bool
	var pendingFlags []bool
	if itemCount <= len(pendingStack) {
		pendingFlags = pendingStack[:itemCount]
	} else {
		pendingFlags = make([]bool, itemCount)
	}
	pendingCount := 0

	matching := outcome.prepared[:0]
	for _, item := range outcome.prepared {
		if !preparedCommandMatchesTarget(target, item.Command) {
			setOutcomeResult(item.Index, SendBatchItemResult{Err: ErrStaleRoute, PayloadNotRetained: item.Command.PayloadLease != nil})
			continue
		}
		item.future = future
		matching = append(matching, item)
		if !pendingFlags[item.Index] {
			pendingFlags[item.Index] = true
			pendingCount++
		}
	}
	if len(matching) < len(outcome.prepared) {
		clear(outcome.prepared[len(matching):])
	}
	realtimeItems := outcome.realtime[:0]
	for _, item := range outcome.realtime {
		if !preparedCommandMatchesTarget(target, item.Command) {
			setOutcomeResult(item.Index, SendBatchItemResult{Err: ErrStaleRoute})
			continue
		}
		item.future = future
		realtimeItems = append(realtimeItems, item)
		if !pendingFlags[item.Index] {
			pendingFlags[item.Index] = true
			pendingCount++
		}
	}
	if len(realtimeItems) < len(outcome.realtime) {
		clear(outcome.realtime[len(realtimeItems):])
	}
	if len(matching) > 0 {
		w.state.refreshTargetMetadata(target)
		if w.state.canAdmit(len(matching)) {
			admitted := matching[:0]
			hasPostCommit := w.ports.commit.hasPostCommitWork()
			for _, item := range matching {
				if hasPostCommit {
					if !w.ports.handoff.tryAcquire(future, item.Index) {
						if pendingFlags[item.Index] {
							pendingFlags[item.Index] = false
							pendingCount--
						}
						setOutcomeResult(item.Index, SendBatchItemResult{Err: ErrChannelBusy, PayloadNotRetained: item.Command.PayloadLease != nil})
						handoffRejected++
						continue
					}
				}
				admitted = append(admitted, item)
			}
			if len(admitted) < len(matching) {
				clear(matching[len(admitted):])
			}
			w.state.enqueuePrepared(admitted)
			if len(admitted) > 0 {
				future.rpcTrace.admitDurable()
			}
			w.ports.metrics.addPendingAppendItems(len(admitted))
			w.ports.metrics.observePressure()
		} else {
			for _, item := range matching {
				if pendingFlags[item.Index] {
					pendingFlags[item.Index] = false
					pendingCount--
				}
				setOutcomeResult(item.Index, SendBatchItemResult{Err: ErrChannelBusy, PayloadNotRetained: item.Command.PayloadLease != nil})
			}
		}
	}
	if pendingCount < itemCount && future != nil {
		for i := 0; i < itemCount; i++ {
			if pendingFlags[i] {
				continue
			}
			var res SendBatchItemResult
			if i < len(outcome.results) {
				res = outcome.results[i]
			}
			future.completeItem(i, res)
		}
	}
	if len(realtimeItems) == 0 {
		return nil, handoffRejected
	}
	return []realtimeDispatch{{target: target, items: realtimeItems}}, handoffRejected
}

func (w *channelWriter) observeHandoffRejection(items int) {
	if items <= 0 {
		return
	}
	observeEffect(w.ports.append.observer, EffectObservation{
		Stage:  effectStagePostCommit,
		Result: channelAppendResultBackpressured,
		Items:  items,
	})
}

func (w *channelWriter) nextAppendLocked(out *appendEffect) bool {
	seq, items, ok := w.state.nextAppendBatch()
	if !ok {
		return false
	}
	w.ports.metrics.addPendingAppendItems(-len(items))
	w.ports.metrics.addAppendInflightItems(len(items))
	w.ports.metrics.observePressure()
	out.target = w.state.target
	out.key = w.key
	out.seq = seq
	out.items = items
	out.agentGuard = w.state.agentGuard
	out.agentGroupCache = w.state.agentGroupCache
	return true
}

// appendTask binds one in-flight appendEffect to a pooled workerTask callback
// so channelWriter.runAppend avoids allocating a closure per append batch.
type appendTask struct {
	writer       *channelWriter
	effect       appendEffect
	observations []*submissionTrace
	scratch      appendBatchScratch
	// runFn caches task.run once per pooled task for zero-allocation workerPool submission.
	runFn func()
}

var appendTaskPool sync.Pool

func acquireAppendTask(w *channelWriter, effect *appendEffect, observations []*submissionTrace) *appendTask {
	var task *appendTask
	if raw := appendTaskPool.Get(); raw != nil {
		task = raw.(*appendTask)
	} else {
		task = &appendTask{}
		task.runFn = task.run
	}
	task.writer = w
	task.effect = *effect
	task.observations = observations
	return task
}

func releaseAppendTask(task *appendTask) {
	if task == nil {
		return
	}
	task.scratch.reset()
	task.writer = nil
	task.effect = appendEffect{}
	task.observations = nil
	appendTaskPool.Put(task)
}

func executeAppendEffect(snapshot *appendEffect, scratch *appendBatchScratch, ctx context.Context, ports appendPorts) (completion appendCompletedEvent) {
	defer func() {
		if recovered := recover(); recovered != nil {
			scratch.detach()
			completion = appendPanicCompletion(*snapshot, recovered)
		}
	}()
	return snapshot.runWithScratch(ctx, ports, scratch)
}

func (t *appendTask) run() {
	w := t.writer
	observations := t.observations
	for _, observation := range observations {
		observation.beginAppend()
	}
	completion := executeAppendEffect(&t.effect, &t.scratch, w.ports.runtimeCtx, w.ports.append)
	if len(observations) > 0 {
		for i := range completion.items {
			item := &completion.items[i]
			if item.item.future != nil {
				item.item.future.rpcTrace.recordAppendResult(t.effect.seq, item.result, item.traceErr)
			}
		}
	}
	for _, observation := range observations {
		observation.endAppend()
	}
	pendingItems := t.effect.items
	releaseAppendTask(t)
	w.applyAppendCompletionWithPending(completion, pendingItems)
	w.rescheduleIfNeeded()
}

func (w *channelWriter) runAppend(effect *appendEffect) {
	observations := selectAppendTraces(effect.seq, effect.items)
	task := acquireAppendTask(w, effect, observations)
	err := w.ports.appendPool.submit(task.runFn)
	if err != nil {
		snapshot := task.effect
		releaseAppendTask(task)
		for _, observation := range observations {
			observation.rejectAppend()
		}
		w.applyAppendCompletionWithPending(appendScheduleErrorCompletion(snapshot, err), snapshot.items)
		w.rescheduleIfNeeded()
	}
}

func (w *channelWriter) runRealtimeDispatches(dispatches []realtimeDispatch) {
	for _, dispatch := range dispatches {
		w.runRealtimeDispatch(dispatch)
	}
}

func (w *channelWriter) runRealtimeDispatch(dispatch realtimeDispatch) {
	if len(dispatch.items) == 0 {
		return
	}
	effect := realtimeEffect{target: dispatch.target, items: dispatch.items}
	w.ports.commitRetries.lockAdmission()
	if w.ports.commitRetries.isContended() {
		w.ports.commitRetries.unlockAdmission()
		w.completeRealtimeScheduleError(dispatch.items, ErrBackpressured)
		return
	}
	err := w.ports.postCommitPool.submitWithCompletion(func() {
		completions := func() (completions []realtimeItemCompletion) {
			defer func() {
				if recovered := recover(); recovered != nil {
					err := effectPanicError(effectStageRealtime, recovered)
					completions = make([]realtimeItemCompletion, 0, len(effect.items))
					for _, item := range effect.items {
						completions = append(completions, realtimeItemCompletion{item: item, result: SendBatchItemResult{Err: err}})
					}
				}
			}()
			return effect.run(w.ports.runtimeCtx, w.ports.commit)
		}()
		for _, completion := range completions {
			completion.item.future.completeItem(completion.item.Index, completion.result)
		}
	}, w.ports.commitRetries.notifyCapacityCallback())
	w.ports.commitRetries.unlockAdmission()
	if err != nil {
		w.completeRealtimeScheduleError(dispatch.items, err)
	}
}

func (w *channelWriter) completeRealtimeScheduleError(items []preparedSend, err error) {
	result := SendBatchItemResult{Err: effectScheduleError(effectStageRealtime, err)}
	for _, item := range items {
		item.future.completeItem(item.Index, result)
	}
}

func (w *channelWriter) applyAppendCompletion(event appendCompletedEvent) {
	w.applyAppendCompletionWithPending(event, nil)
}

func (w *channelWriter) applyAppendCompletionWithPending(event appendCompletedEvent, completedPending []preparedSend) {
	var eventsStack [2]appendCompletedEvent
	events := eventsStack[:0]
	var releases []postCommitReservation
	hasPostCommit := w.ports.commit.hasPostCommitWork()
	canLease := w.ports.append.supportsPayloadLease() && (!hasPostCommit || w.ports.commit.supportsPayloadLease)
	w.mu.Lock()
	w.state.recyclePending(completedPending)
	w.state.recordAppendCompletion(event)
	for {
		next, ok := w.state.popNextAppendCompletion()
		if !ok {
			break
		}
		w.state.finishAppend(len(next.items))
		if next.agentGuardReset {
			w.state.agentGuard.initialized = false
			if next.agentGuard.lastAlertUnixSec > w.state.agentGuard.lastAlertUnixSec {
				w.state.agentGuard.lastAlertUnixSec = next.agentGuard.lastAlertUnixSec
			}
		} else if next.hasAgentGuard {
			w.state.agentGuard = next.agentGuard
		}
		if next.agentGroupCache.ready && next.agentGroupCache.mutationVersion == w.state.target.SubscriberMutationVersion {
			w.state.agentGroupCache = next.agentGroupCache
		}
		w.ports.metrics.addAppendInflightItems(-len(next.items))
		if hasPostCommit {
			for i := range next.items {
				completion := &next.items[i]
				if completion.committed &&
					completion.traceErr == nil &&
					completion.result.Err == nil &&
					completion.result.Result.Reason == ReasonSuccess {
					envelope := committedEnvelopeForAppend(completion.item, completion.appended)
					if canLease && completion.item.Command.PayloadOwned && !completion.item.Command.NoPersist && completion.item.Command.PayloadLease != nil {
						if len(completion.appended.Message.Payload) == 0 {
							if completion.item.Command.PayloadLease.RetainPayload() {
								envelope.PayloadLease = completion.item.Command.PayloadLease
								completion.result.PayloadNotRetained = true
							}
						} else {
							completion.result.PayloadNotRetained = true
						}
					}
					w.state.enqueueCommitted(envelope, postCommitReservation{
						future: completion.item.future,
						index:  completion.item.Index,
					})
					w.ports.metrics.addPostCommitBacklog(1)
				} else {
					releases = append(releases, postCommitReservation{
						future: completion.item.future,
						index:  completion.item.Index,
					})
				}
			}
		} else if canLease {
			for i := range next.items {
				completion := &next.items[i]
				if completion.committed &&
					completion.traceErr == nil &&
					completion.result.Err == nil &&
					completion.result.Result.Reason == ReasonSuccess &&
					completion.item.Command.PayloadOwned &&
					!completion.item.Command.NoPersist &&
					completion.item.Command.PayloadLease != nil {
					completion.result.PayloadNotRetained = true
				}
			}
		}
		events = append(events, next)
	}
	w.mu.Unlock()
	for _, reservation := range releases {
		w.ports.handoff.release(reservation)
	}
	w.ports.metrics.observePressure()
	for i := range events {
		ev := &events[i]
		for j := range ev.items {
			w.dispatchAppendItemCompletion(ev.items[j], ev.duration)
		}
		releaseAppendCompletionBuf(ev.itemsBuf)
		ev.itemsBuf = nil
		ev.items = nil
	}
}

func (w *channelWriter) dispatchAppendItemCompletion(completion appendItemCompletion, dur time.Duration) {
	observeAppendCompletion(w.ports.append.observer, completion, dur)
	recordAppendDurableTrace(completion.item, appendTraceMessageSeq(completion), completion.traceErr, dur)
	completion.item.future.completeItem(completion.item.Index, completion.result)
}

const maxPooledCommitEventsCap = commitBatchMaxEvents

// commitTask binds one in-flight commitEffect and its reusable events backing
// slice to a pooled workerTask callback so post-commit dispatch avoids per-batch
// closure and slice allocations.
type commitTask struct {
	writer *channelWriter
	effect commitEffect
	// runFn caches task.run once per pooled task for zero-allocation workerPool submission.
	runFn func()
}

var commitTaskPool sync.Pool

func acquireCommitTask(w *channelWriter) *commitTask {
	var task *commitTask
	if raw := commitTaskPool.Get(); raw != nil {
		task = raw.(*commitTask)
	} else {
		task = &commitTask{}
		task.runFn = task.run
	}
	task.writer = w
	return task
}

func releaseCommitTask(task *commitTask) {
	if task == nil {
		return
	}
	events := task.effect.events
	if len(events) > 0 {
		clear(events)
	}
	if cap(events) > maxPooledCommitEventsCap {
		events = nil
	} else if events != nil {
		events = events[:0]
	}
	task.writer = nil
	task.effect = commitEffect{events: events}
	commitTaskPool.Put(task)
}

func executeCommitEffect(snapshot *commitEffect, ctx context.Context, ports commitPorts) (completion commitCompletedEvent) {
	defer func() {
		if recovered := recover(); recovered != nil {
			completion = commitPanicCompletion(*snapshot, recovered)
		}
	}()
	return snapshot.run(ctx, ports)
}

func (t *commitTask) run() {
	w := t.writer
	startedAt := time.Now()
	completion := executeCommitEffect(&t.effect, w.ports.runtimeCtx, w.ports.commit)
	completion.duration = elapsedSince(startedAt)
	w.applyCommitCompletion(completion)
	// Recycle only after applyCommitCompletion has consumed completion.committed,
	// which aliases t.effect.events.
	releaseCommitTask(t)
	w.rescheduleIfNeeded()
}

func (w *channelWriter) nextCommitTaskLocked() *commitTask {
	if w.commitRetryQueued {
		return nil
	}
	if w.state.commitInflight || w.state.commitBacklog() == 0 {
		return nil
	}
	task := acquireCommitTask(w)
	if !w.state.nextCommitEffect(w.key, &task.effect) {
		releaseCommitTask(task)
		return nil
	}
	return task
}

func (w *channelWriter) runCommitTask(task *commitTask) {
	w.ports.commitRetries.lockAdmission()
	w.mu.Lock()
	retryTurn := w.commitRetryTurn
	contended := w.ports.commitRetries.isContended()
	w.mu.Unlock()
	if contended && !retryTurn {
		releaseCommitTask(task)
		w.deferPostCommitRetry()
		w.ports.commitRetries.unlockAdmission()
		return
	}
	err := w.ports.postCommitPool.submitWithCompletion(task.runFn, w.ports.commitRetries.notifyCapacityCallback())
	if err != nil {
		releaseCommitTask(task)
		w.deferPostCommitRetry()
	} else if retryTurn {
		w.mu.Lock()
		w.commitRetryTurn = false
		w.mu.Unlock()
		w.ports.commitRetries.finishRetryTurn(postCommitRetryTurnProgress)
		w.ports.metrics.observePressure()
	}
	w.ports.commitRetries.unlockAdmission()
}

// deferPostCommitRetry restores the current commit to queued state and adds
// this writer to the de-duplicated global FIFO after transient pool overload.
func (w *channelWriter) deferPostCommitRetry() {
	defer w.ports.metrics.observePressure()
	w.mu.Lock()
	w.state.cancelCommitDispatch()
	retryTurn := w.commitRetryTurn
	w.commitRetryTurn = false
	enqueue := !w.commitRetryQueued
	w.commitRetryQueued = true
	w.mu.Unlock()
	if !enqueue {
		if retryTurn {
			w.ports.commitRetries.finishRetryTurn(postCommitRetryTurnOverloaded)
		}
		return
	}
	if w.ports.commitRetries != nil {
		w.ports.commitRetries.enqueue(w)
		if retryTurn {
			w.ports.commitRetries.finishRetryTurn(postCommitRetryTurnOverloaded)
		}
		return
	}
	time.AfterFunc(postCommitRetryInterval, w.retryPostCommit)
}

// retryPostCommit returns FIFO ownership to the writer state machine. If the
// writer is already active, its current advance loop observes the cleared flag.
func (w *channelWriter) retryPostCommit() {
	defer w.ports.metrics.observePressure()
	w.mu.Lock()
	if !w.commitRetryQueued {
		w.mu.Unlock()
		return
	}
	w.commitRetryQueued = false
	hasRetryCommit := !w.state.commitInflight && w.state.commitBacklog() > 0
	w.commitRetryTurn = hasRetryCommit
	more := w.hasRunnableWorkLocked()
	if !hasRetryCommit {
		w.commitRetryTurn = false
	}
	w.mu.Unlock()
	if !hasRetryCommit {
		w.ports.commitRetries.finishRetryTurn(postCommitRetryTurnProgress)
	}
	if !more {
		return
	}
	if !w.tryActivate() {
		return
	}
	if w.ports.schedule != nil {
		w.ports.schedule(w)
		return
	}
	goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskChannelAppendWriterAdvance, w.advance)
}

func (w *channelWriter) applyCommitCompletion(event commitCompletedEvent) {
	defer event.release()
	w.mu.Lock()
	backlogBefore := w.state.commitBacklog()
	if !w.state.matchesCommitCompletion(event.seq, event.attempt) {
		w.mu.Unlock()
		observeEffect(w.ports.append.observer, EffectObservation{
			Stage:    effectStagePostCommit,
			Result:   channelAppendResultStaleCompletion,
			Items:    len(event.items),
			Duration: event.duration,
		})
		return
	}
	result := commitCompletionResult(event)
	releaseCount := len(event.items)
	if releaseCount > len(event.committed) {
		releaseCount = len(event.committed)
	}
	var leasesStack [8]PayloadLease
	leasesToRelease := leasesStack[:0]
	// Release exact item ownership before clearing commitInflight. The advance
	// loop may reuse the commit effect's backing slice as soon as the writer lock
	// is dropped, while event.committed intentionally aliases that slice.
	for _, committed := range event.committed[:releaseCount] {
		w.ports.handoff.release(committed.reservation)
		if !event.panicked && committed.envelope.PayloadLease != nil {
			leasesToRelease = append(leasesToRelease, committed.envelope.PayloadLease)
		}
	}
	if len(event.items) > 0 {
		w.state.recordSubscriberCache(event.subscriberCache)
		w.state.finishCommit(len(event.items))
	} else {
		w.state.finishCommitFailure()
	}
	w.ports.metrics.addPostCommitBacklog(w.state.commitBacklog() - backlogBefore)
	w.mu.Unlock()
	for _, lease := range leasesToRelease {
		lease.ReleasePayload()
	}
	w.ports.metrics.observePressure()
	observeEffect(w.ports.append.observer, EffectObservation{
		Stage: effectStagePostCommit, Result: result, Items: len(event.items), Duration: event.duration,
	})
	for _, item := range event.failures {
		observePostCommitFailure(w.ports.append.observer, postCommitFailureFromItem(event, item))
	}
	for _, item := range event.items {
		if item.err != nil {
			observePostCommitFailure(w.ports.append.observer, postCommitFailureFromItem(event, item))
		}
	}
}

// rescheduleIfNeeded re-activates the writer only when completion handling made
// more work available. This avoids scheduling an empty advance after every
// append completion on the SEND hot path.
func (w *channelWriter) rescheduleIfNeeded() {
	w.mu.Lock()
	more := w.hasRunnableWorkLocked()
	w.mu.Unlock()
	if !more {
		return
	}
	if w.tryActivate() {
		w.ports.schedule(w)
	}
}
