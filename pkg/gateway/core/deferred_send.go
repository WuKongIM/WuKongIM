package core

import (
	"errors"
	"sync"
	"time"

	gatewaytypes "github.com/WuKongIM/WuKongIM/pkg/gateway/types"
	"github.com/WuKongIM/WuKongIM/pkg/observability/sendtrace"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

var errDeferredSendCompletion = errors.New("gateway: invalid deferred SEND completion")

const (
	maxDeferredSendFreeLanes      = 64
	maxPooledDeferredSendBatchCap = 16
)

// deferredSendShard owns active publication chains only. The shard mutex protects
// links and ownership flags, never handler preparation or a publication callback.
type deferredSendShard struct {
	mu        sync.Mutex
	lanes     map[deferredSendLaneKey]*deferredSendLane
	freeLanes []*deferredSendLane
}
type deferredSendLaneKey struct {
	state *sessionState
	order gatewaytypes.SendOrderKey
}
type deferredSendLane struct {
	key        deferredSendLaneKey
	head, tail *deferredSendRecord
	publishing bool
}
type deferredSendRecord struct {
	job                        *deferredSendBatch
	lane                       *deferredSendLane
	next                       *deferredSendRecord
	task                       asyncDispatchTask
	write                      func() error
	err                        error
	ready, published, released bool
	// readyAt is retained only while tracing this admitted publication record.
	readyAt time.Time
	// errorReported prevents item cleanup from reporting the batch failure again.
	errorReported bool
	// frameRelease records fail-safe opt-in from deferred handlers to recycle
	// task.frameReleaser after BOTH completion and publication finish.
	frameRelease gatewaytypes.FrameReleaseControl
}

// deferredSendBatch keeps early inline completions from releasing frame ownership
// before handler preparation returns. Record slots release individually thereafter.
type deferredSendBatch struct {
	executor                    *sendExecutor
	shard                       int
	owner                       *deferredSendShard
	records                     []deferredSendRecord
	inlineRecord                [1]deferredSendRecord
	started                     time.Time
	observePublication          bool
	sealed, completed, returned bool
	releasedCount               int
	recycled                    bool
	// publishFn and finishFn cache bound method values once per pooled batch.
	publishFn func(int, func() error) error
	finishFn  func(error)
}

var deferredSendBatchPool sync.Pool

func acquireDeferredSendBatch(e *sendExecutor, shard int, n int) *deferredSendBatch {
	b, _ := deferredSendBatchPool.Get().(*deferredSendBatch)
	if b == nil {
		b = &deferredSendBatch{}
		b.publishFn = b.publish
		b.finishFn = b.finish
	}
	b.executor = e
	b.shard = shard
	b.owner = &e.deferred[shard]
	b.started = time.Now()
	b.observePublication = sendtrace.Enabled()
	b.sealed = false
	b.completed = false
	b.returned = false
	b.releasedCount = 0
	b.recycled = false
	if n == 1 {
		b.records = b.inlineRecord[:1]
	} else if cap(b.records) >= n {
		b.records = b.records[:n]
	} else {
		b.records = make([]deferredSendRecord, n)
	}
	return b
}

func releaseDeferredSendBatch(b *deferredSendBatch) {
	if b == nil {
		return
	}
	clear(b.records)
	b.inlineRecord[0] = deferredSendRecord{}
	if cap(b.records) > maxPooledDeferredSendBatchCap || (len(b.records) == 1 && &b.records[0] == &b.inlineRecord[0]) {
		b.records = nil
	} else {
		b.records = b.records[:0]
	}
	b.executor = nil
	b.owner = nil
	b.shard = 0
	b.started = time.Time{}
	b.observePublication = false
	b.sealed = false
	b.completed = false
	b.returned = false
	b.releasedCount = 0
	b.recycled = false
	deferredSendBatchPool.Put(b)
}

func (owner *deferredSendShard) acquireLaneLocked(key deferredSendLaneKey) *deferredSendLane {
	if n := len(owner.freeLanes); n > 0 {
		lane := owner.freeLanes[n-1]
		owner.freeLanes[n-1] = nil
		owner.freeLanes = owner.freeLanes[:n-1]
		lane.key = key
		return lane
	}
	return &deferredSendLane{key: key}
}

func (owner *deferredSendShard) releaseLaneLocked(lane *deferredSendLane) {
	*lane = deferredSendLane{}
	if len(owner.freeLanes) < maxDeferredSendFreeLanes {
		owner.freeLanes = append(owner.freeLanes, lane)
	}
}

func (e *sendExecutor) dispatchDeferredMailboxBatch(shard int, tasks []asyncDispatchTask) {
	limits := gatewaySendBatchLimits(e.server)
	start, bytes := 0, 0
	for i, task := range tasks {
		// Independent protocol packets share this shard's ordered worker, but
		// never enter WK SEND preparation or retain its publication records.
		if task.packet != nil {
			if i > start {
				e.dispatchDeferredBatch(shard, tasks[start:i])
			}
			e.dispatchJoinedMailboxBatch(shard, tasks[i:i+1])
			start, bytes = i+1, 0
			continue
		}
		size := asyncDispatchTaskByteCount(task)
		if i > start && limits.maxBytes > 0 && bytes+size > limits.maxBytes {
			e.dispatchDeferredBatch(shard, tasks[start:i])
			start = i
			bytes = 0
		}
		bytes += size
		if limits.maxRecords > 0 && i-start+1 >= limits.maxRecords {
			e.dispatchDeferredBatch(shard, tasks[start:i+1])
			start = i + 1
			bytes = 0
		}
	}
	if start < len(tasks) {
		e.dispatchDeferredBatch(shard, tasks[start:])
	}
}

// dispatchDeferredBatch runs on the existing ordered mailbox preparation worker.
// It copies task descriptors before the mailbox can recycle its batch slice.
func (e *sendExecutor) dispatchDeferredBatch(shard int, tasks []asyncDispatchTask) {
	if len(tasks) == 0 {
		return
	}
	job := acquireDeferredSendBatch(e, shard, len(tasks))
	owner := job.owner
	owner.mu.Lock()
	if owner.lanes == nil {
		owner.lanes = make(map[deferredSendLaneKey]*deferredSendLane)
	}
	for i, task := range tasks {
		key := deferredSendLaneKey{state: task.state, order: task.orderKey}
		lane := owner.lanes[key]
		if lane == nil {
			lane = owner.acquireLaneLocked(key)
			owner.lanes[key] = lane
		}
		record := &job.records[i]
		*record = deferredSendRecord{job: job, lane: lane, task: task}
		record.frameRelease.SetPayloadLease(task.frameReleaser)
		if lane.tail == nil {
			lane.head = record
		} else {
			lane.tail.next = record
		}
		lane.tail = record
	}
	owner.mu.Unlock()
	defer func() {
		if v := recover(); v != nil {
			e.recordPanic(v, firstAsyncDispatchTask(tasks))
			job.finish(errDeferredSendCompletion)
		}
		job.markReturned()
	}()
	e.server.observeAsyncSendQueue(e)
	e.server.observeAsyncSendBatch(tasks)
	for _, task := range tasks {
		e.server.recordAsyncDispatchWait(task)
	}
	if len(tasks) == 1 {
		if single, ok := e.server.dispatcher.deferredHandler.(gatewaytypes.SingleDeferredSendHandler); ok {
			item, valid := e.server.sendBatchItem(tasks[0], 0)
			if !valid {
				job.finish(errDeferredSendCompletion)
				return
			}
			item.FrameRelease = &job.records[0].frameRelease
			if err := single.OnSendBatchDeferredOne(item, job.publishFn, job.finishFn); err != nil {
				job.finish(err)
			}
			return
		}
	}
	items := e.server.sendBatchItems(tasks)
	if len(items) != len(tasks) {
		job.finish(errDeferredSendCompletion)
		return
	}
	for i := range items {
		items[i].FrameRelease = &job.records[i].frameRelease
	}
	if err := e.server.dispatcher.deferredHandler.OnSendBatchDeferred(items, job.publishFn, job.finishFn); err != nil {
		job.finish(err)
	}
}

func (b *deferredSendBatch) publish(index int, write func() error) error {
	var readyAt time.Time
	if b.observePublication {
		readyAt = time.Now()
	}
	owner := b.owner
	owner.mu.Lock()
	if index < 0 || index >= len(b.records) || write == nil || b.sealed || b.records[index].ready {
		owner.mu.Unlock()
		return errDeferredSendCompletion
	}
	record := &b.records[index]
	record.ready = true
	record.write = write
	record.readyAt = readyAt
	lane := record.lane
	run := lane != nil && lane.startLocked()
	owner.mu.Unlock()
	if run {
		owner.runLane(lane)
	}
	return nil
}

func (l *deferredSendLane) startLocked() bool {
	if l.publishing || l.head == nil || !l.head.ready {
		return false
	}
	l.publishing = true
	return true
}

// finish seals handler ownership and turns any missing result into a terminal
// failure. Buffered results keep their session position until the head completes.
func (b *deferredSendBatch) finish(err error) {
	owner := b.owner
	owner.mu.Lock()
	if b.sealed {
		owner.mu.Unlock()
		return
	}
	b.sealed = true
	if err == nil {
		for i := range b.records {
			if !b.records[i].ready {
				err = errDeferredSendCompletion
				break
			}
		}
	}
	var inlineLanes [1]*deferredSendLane
	lanes := inlineLanes[:0]
	for i := range b.records {
		record := &b.records[i]
		if !record.ready {
			record.ready = true
			record.err = err
			record.errorReported = true
		}
		if !record.published && record.lane != nil && record.lane.startLocked() {
			lanes = append(lanes, record.lane)
		}
	}
	owner.mu.Unlock()
	if err != nil {
		if len(b.records) == 1 {
			if state := b.records[0].task.state; state != nil {
				b.executor.server.handleHandlerError(state, err)
			}
		} else {
			seen := make(map[*sessionState]struct{}, len(b.records))
			for i := range b.records {
				state := b.records[i].task.state
				if state == nil {
					continue
				}
				if _, ok := seen[state]; ok {
					continue
				}
				seen[state] = struct{}{}
				b.executor.server.handleHandlerError(state, err)
			}
		}
	}
	for _, lane := range lanes {
		owner.runLane(lane)
	}
	owner.mu.Lock()
	b.completed = true
	var relBuf [maxPooledDeferredSendBatchCap]gatewaytypes.FrameReleaser
	count, recycle, releasers := b.collectReleaseLocked(relBuf[:0])
	owner.mu.Unlock()
	b.finishRelease(count, recycle, releasers)
}

func (b *deferredSendBatch) markReturned() {
	owner := b.owner
	owner.mu.Lock()
	b.returned = true
	var relBuf [maxPooledDeferredSendBatchCap]gatewaytypes.FrameReleaser
	count, recycle, releasers := b.collectReleaseLocked(relBuf[:0])
	owner.mu.Unlock()
	b.finishRelease(count, recycle, releasers)
}

// collectReleaseLocked needs both preparation fences as well as actual publication.
// The original admission slots, not an additional completion queue, bound storage.
func (b *deferredSendBatch) collectReleaseLocked(relDst []gatewaytypes.FrameReleaser) (int, bool, []gatewaytypes.FrameReleaser) {
	if !b.completed || !b.returned {
		return 0, false, relDst
	}
	count := 0
	for i := range b.records {
		record := &b.records[i]
		if record.published && !record.released {
			record.released = true
			if record.frameRelease.Allowed() && record.task.frameReleaser != nil {
				relDst = append(relDst, record.task.frameReleaser)
			}
			record.frameRelease.Reset()
			record.task = asyncDispatchTask{}
			count++
		}
	}
	b.releasedCount += count
	recycle := !b.recycled && b.releasedCount == len(b.records)
	if recycle {
		b.recycled = true
	}
	return count, recycle, relDst
}

func (b *deferredSendBatch) releaseRecordLocked(record *deferredSendRecord) (bool, bool, gatewaytypes.FrameReleaser) {
	if !b.completed || !b.returned || record.released {
		return false, false, nil
	}
	record.released = true
	var rel gatewaytypes.FrameReleaser
	if record.frameRelease.Allowed() {
		rel = record.task.frameReleaser
	}
	record.frameRelease.Reset()
	record.task = asyncDispatchTask{}
	b.releasedCount++
	recycle := !b.recycled && b.releasedCount == len(b.records)
	if recycle {
		b.recycled = true
	}
	return true, recycle, rel
}

func (b *deferredSendBatch) finishRelease(count int, recycle bool, releasers []gatewaytypes.FrameReleaser) {
	if count == 0 && !recycle && len(releasers) == 0 {
		return
	}
	executor := b.executor
	shard := b.shard
	if recycle {
		releaseDeferredSendBatch(b)
	}
	releaseFrameReleasers(releasers)
	if count == 0 {
		return
	}
	executor.consumeShard(shard, count)
	executor.consume(count)
	executor.server.observeAsyncSendQueue(executor)
	for range count {
		executor.completeAdmission()
	}
}

// runLane is claimed under the shard mutex but executes every callback outside
// it. Other lanes may publish concurrently; each Session serializes wire writes.
// Empty lanes leave no historical map state.
func (owner *deferredSendShard) runLane(lane *deferredSendLane) {
	for {
		owner.mu.Lock()
		record := lane.head
		if record == nil || !record.ready {
			lane.publishing = false
			owner.mu.Unlock()
			return
		}
		job := record.job
		write, err, task, readyAt := record.write, record.err, record.task, record.readyAt
		errorReported := record.errorReported
		owner.mu.Unlock()
		if err == nil && task.state != nil && task.state.isClosed() {
			err = gatewaytypes.ErrSessionClosed
		}
		if err == nil && write != nil {
			recordSessionPublicationWait(task, readyAt)
			err = job.invokePublication(task, write)
		}
		e := job.executor
		e.server.observeFrameHandled(task.state, task.frame, time.Since(job.started), err)
		if err != nil && !errorReported {
			e.server.handleHandlerError(task.state, err)
		}
		owner.mu.Lock()
		record.published = true
		record.write = nil
		record.lane = nil
		lane.head = record.next
		record.next = nil
		laneEmpty := lane.head == nil
		if laneEmpty {
			lane.tail = nil
			lane.publishing = false
			delete(owner.lanes, lane.key)
			owner.releaseLaneLocked(lane)
		}
		released, recycle, rel := job.releaseRecordLocked(record)
		owner.mu.Unlock()
		if released || rel != nil {
			var relBuf [1]gatewaytypes.FrameReleaser
			var rels []gatewaytypes.FrameReleaser
			if rel != nil {
				relBuf[0] = rel
				rels = relBuf[:1]
			}
			count := 0
			if released {
				count = 1
			}
			job.finishRelease(count, recycle, rels)
		}
		if laneEmpty {
			return
		}
	}
}

// recordSessionPublicationWait observes eligibility, not write completion or ACK
// receipt. Core has the original frame identity but never invents a business trace.
func recordSessionPublicationWait(task asyncDispatchTask, readyAt time.Time) {
	if readyAt.IsZero() {
		return
	}
	pkt, ok := task.frame.(*frame.SendPacket)
	if !ok || pkt == nil {
		return
	}
	startedAt := time.Now()
	if startedAt.Before(readyAt) {
		return
	}
	sendtrace.RecordGatewayAttemptPhase(task.attemptToken, sendtrace.AttemptPhase{Stage: sendtrace.StageGatewaySessionPublicationWait, StartedAt: readyAt, Duration: startedAt.Sub(readyAt), Result: sendtrace.ResultOK, Boundary: "ready_to_publication_attempt", EndDerived: true})
	sendtrace.Record(sendtrace.Event{
		Stage:       sendtrace.StageGatewaySessionPublicationWait,
		At:          readyAt,
		Duration:    startedAt.Sub(readyAt),
		ClientMsgNo: pkt.ClientMsgNo,
		Result:      sendtrace.ResultOK,
	})
}

func (b *deferredSendBatch) invokePublication(task asyncDispatchTask, write func() error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			b.executor.recordPanic(v, task)
			err = errDeferredSendCompletion
		}
	}()
	return write()
}
