package reactor

import (
	"context"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/machine"
	"github.com/WuKongIM/WuKongIM/pkg/channel/replication"
)

// appendQueueConfig bounds one channel's append queue and flush batch size.
type appendQueueConfig struct {
	// MaxRecords is the record count that triggers a store append flush.
	MaxRecords int
	// MaxBytes is the payload byte budget that triggers a store append flush.
	MaxBytes int
	// MaxWait is the maximum age of the oldest queued append before flushing.
	MaxWait time.Duration
	// AdaptiveFlush enables a shorter cold flush delay for the first queued append.
	AdaptiveFlush bool
	// ColdMaxWait is the cold-channel flush delay used when AdaptiveFlush is enabled.
	ColdMaxWait time.Duration
	// MaxPending bounds queued client append requests.
	MaxPending int
	// MaxPendingBytes bounds queued client append payload bytes.
	MaxPendingBytes int
}

// appendQueue owns pending append requests before the reactor proposes a durable batch.
// It is the per-channel queue primitive for the Task 5 async append flush path;
// store appends run on the bounded async worker pool after the reactor proposes a batch.
type appendQueue struct {
	cfg appendQueueConfig
	// pending preserves client request order for deterministic batching.
	pending []appendRequest
	// records is the total queued record count.
	records int
	// bytes is the total queued payload byte count.
	bytes int
	// flushDue is the deadline derived from the oldest queued request.
	flushDue time.Time
	// storeBlocked prevents new flushes while one store append is in flight.
	storeBlocked bool
}

// appendRequest is one queued client append request.
type appendRequest struct {
	opID   ch.OpID
	req    ch.AppendBatchRequest
	future *Future
	// ctx lets the owning reactor drop not-yet-started appends after caller cancellation.
	ctx        context.Context
	enqueuedAt time.Time
	// inlineRecord backs single-message business appends without allocating a 1-element []ch.Record slice.
	inlineRecord    [1]ch.Record
	hasInlineRecord bool
	records         []ch.Record
	commitMode      ch.CommitMode
	// mqttSourceActivation preserves explicit control intent through queue retries.
	mqttSourceActivation bool
	// mqttAnchor retains owned metadata and copy evidence until terminal completion.
	mqttAnchor *ch.MQTTReplayAnchorRequest
	// mqttRetirement owns placement and immutable committed proof values.
	mqttRetirement *ch.MQTTReplayRetirementRequest
	// traceItems preserves selected transient trace sidecars across restore/retry.
	traceItems []appendTraceItem
	// traceEvaluated records that detail sampling already ran for this request.
	traceEvaluated bool
}

func (r *appendRequest) recordCount() int {
	if r.hasInlineRecord {
		return 1
	}
	return len(r.records)
}

func (r *appendRequest) recordSlice(buf *[1]ch.Record) []ch.Record {
	if r.hasInlineRecord {
		buf[0] = r.inlineRecord[0]
		return buf[:]
	}
	return r.records
}

func (r *appendRequest) recordBytes() int {
	if r.hasInlineRecord {
		rec := &r.inlineRecord[0]
		return max(rec.SizeBytes, len(rec.Payload)+len(rec.PublicationMetadata))
	}
	return recordsBytes(r.records)
}

type appendTiming struct {
	mode                 ch.CommitMode
	enqueuedAt           time.Time
	storeSubmittedAt     time.Time
	storeCompletedAt     time.Time
	targetOffset         uint64
	followerPullServedAt time.Time
	ackOffsetObservedAt  time.Time
	hwAdvancedAt         time.Time
	traceItems           []appendTraceItem
	recordCount          int
}

// appendBatch is one durable store append assembled from queued requests.
type appendBatch struct {
	batchOpID ch.OpID
	fence     ch.Fence
	requests  []appendRequest
	records   []ch.Record
	trace     appendTraceBatch
	// commandID and authority fence the exact proposal submitted to DurableQuorumLog.
	commandID ch.CommandID
	authority replication.AuthorityID
}

func newAppendQueue(cfg appendQueueConfig) appendQueue {
	return appendQueue{cfg: cfg}
}

// PendingRequests returns the number of queued append requests.
func (q *appendQueue) PendingRequests() int {
	if q == nil {
		return 0
	}
	return len(q.pending)
}

// PendingBytes returns the queued append payload bytes.
func (q *appendQueue) PendingBytes() int {
	if q == nil {
		return 0
	}
	return q.bytes
}

func (q *appendQueue) push(req appendRequest) error {
	if q == nil {
		return ch.ErrClosed
	}
	if req.recordCount() == 0 {
		return ch.ErrInvalidConfig
	}
	reqBytes := appendRequestBytes(req)
	if q.cfg.MaxPending > 0 && len(q.pending)+1 > q.cfg.MaxPending {
		return ch.ErrBackpressured
	}
	if q.cfg.MaxPendingBytes > 0 && q.bytes+reqBytes > q.cfg.MaxPendingBytes {
		return ch.ErrBackpressured
	}
	q.pending = append(q.pending, req)
	q.records += req.recordCount()
	q.bytes += reqBytes
	if len(q.pending) == 1 && q.cfg.MaxWait > 0 {
		q.flushDue = req.enqueuedAt.Add(q.effectiveMaxWait())
	}
	return nil
}

func (q *appendQueue) effectiveMaxWait() time.Duration {
	if q == nil {
		return 0
	}
	wait := q.cfg.MaxWait
	if q.cfg.AdaptiveFlush && q.cfg.ColdMaxWait > 0 && (wait <= 0 || q.cfg.ColdMaxWait < wait) {
		wait = q.cfg.ColdMaxWait
	}
	return wait
}

func (q *appendQueue) shouldFlush(now time.Time) bool {
	if q == nil || q.storeBlocked || len(q.pending) == 0 {
		return false
	}
	if q.cfg.MaxRecords > 0 && q.records >= q.cfg.MaxRecords {
		return true
	}
	if q.cfg.MaxBytes > 0 && q.bytes >= q.cfg.MaxBytes {
		return true
	}
	return !q.flushDue.IsZero() && !now.Before(q.flushDue)
}

const maxRetainedPendingCap = 64

func (q *appendQueue) popBatch(batchOpID ch.OpID, state *machine.ChannelState) appendBatch {
	if q == nil || len(q.pending) == 0 {
		return appendBatch{batchOpID: batchOpID, fence: appendQueueFence(batchOpID, state)}
	}
	take := q.batchRequestCount()
	requests := append([]appendRequest(nil), q.pending[:take]...)
	batch := appendBatch{
		batchOpID: batchOpID,
		fence:     appendQueueFence(batchOpID, state),
		requests:  requests,
		records:   make([]ch.Record, 0, requestsRecordCount(requests)),
	}
	for i := range requests {
		if requests[i].hasInlineRecord {
			batch.records = append(batch.records, requests[i].inlineRecord[0])
		} else {
			batch.records = append(batch.records, requests[i].records...)
		}
	}
	if take == len(q.pending) {
		clear(q.pending)
		if cap(q.pending) <= maxRetainedPendingCap {
			q.pending = q.pending[:0]
		} else {
			q.pending = nil
		}
	} else {
		rem := len(q.pending) - take
		copy(q.pending[:rem], q.pending[take:])
		clear(q.pending[rem:])
		q.pending = q.pending[:rem]
	}
	q.storeBlocked = true
	q.recount()
	return batch
}

// popProposal removes exactly one caller request for a retry-stable durable
// proposal. If a prior batch threshold triggered the flush, the remaining
// requests stay immediately due so the per-Channel sequencer can drain them.
func (q *appendQueue) popProposal(batchOpID ch.OpID, state *machine.ChannelState, now time.Time) appendBatch {
	var batch appendBatch
	var single [1]appendRequest
	if q.popProposalInto(&batch, &single, batchOpID, state, now) {
		reqs := []appendRequest{single[0]}
		batch.requests = reqs
		if reqs[0].hasInlineRecord {
			batch.records = reqs[0].inlineRecord[:1]
		}
	}
	return batch
}

// popProposalInto pops one caller request directly into caller-owned storage
// (dst and reqBuf) so steady-state quorum flushes avoid heap slice allocations.
func (q *appendQueue) popProposalInto(dst *appendBatch, reqBuf *[1]appendRequest, batchOpID ch.OpID, state *machine.ChannelState, now time.Time) bool {
	*dst = appendBatch{batchOpID: batchOpID, fence: appendQueueFence(batchOpID, state)}
	if q == nil || len(q.pending) == 0 {
		reqBuf[0] = appendRequest{}
		return false
	}
	request := q.pending[0]
	if len(q.pending) == 1 {
		q.pending[0] = appendRequest{}
		if cap(q.pending) <= maxRetainedPendingCap {
			q.pending = q.pending[:0]
		} else {
			q.pending = nil
		}
	} else {
		copy(q.pending, q.pending[1:])
		last := len(q.pending) - 1
		q.pending[last] = appendRequest{}
		q.pending = q.pending[:last]
	}
	q.storeBlocked = true
	q.recount()
	if len(q.pending) > 0 {
		q.flushDue = now
	}
	reqBuf[0] = request
	dst.requests = reqBuf[:1]
	if reqBuf[0].hasInlineRecord {
		dst.records = reqBuf[0].inlineRecord[:1]
	} else {
		dst.records = reqBuf[0].records
	}
	return true
}

func (q *appendQueue) restoreFront(batch appendBatch) {
	if q == nil || len(batch.requests) == 0 {
		return
	}
	n := len(batch.requests)
	oldLen := len(q.pending)
	total := n + oldLen
	if cap(q.pending) >= total {
		q.pending = q.pending[:total]
		if oldLen > 0 {
			copy(q.pending[n:], q.pending[:oldLen])
		}
		copy(q.pending[:n], batch.requests)
	} else {
		restored := make([]appendRequest, total)
		copy(restored[:n], batch.requests)
		copy(restored[n:], q.pending)
		q.pending = restored
	}
	if batch.trace.evaluated {
		for reqIdx := 0; reqIdx < n; reqIdx++ {
			q.pending[reqIdx].traceItems = traceItemsForRequest(batch.trace.items, reqIdx)
			q.pending[reqIdx].traceEvaluated = true
		}
	}
	q.storeBlocked = false
	q.recount()
}

func (q *appendQueue) remove(opID ch.OpID) (*appendRequest, bool) {
	if q == nil {
		return nil, false
	}
	for i := range q.pending {
		if q.pending[i].opID != opID {
			continue
		}
		removed := q.pending[i]
		copy(q.pending[i:], q.pending[i+1:])
		last := len(q.pending) - 1
		q.pending[last] = appendRequest{}
		q.pending = q.pending[:last]
		q.recount()
		return &removed, true
	}
	return nil, false
}

func (q *appendQueue) failAll(err error) {
	if q == nil {
		return
	}
	for _, req := range q.pending {
		if req.future != nil {
			req.future.CompleteErr(err)
		}
	}
	q.pending = nil
	q.records = 0
	q.bytes = 0
	q.flushDue = time.Time{}
	q.storeBlocked = false
}

func (q *appendQueue) clear() {
	if q == nil {
		return
	}
	q.pending = nil
	q.records = 0
	q.bytes = 0
	q.flushDue = time.Time{}
	q.storeBlocked = false
}

func (q *appendQueue) recount() {
	q.records = 0
	q.bytes = 0
	q.flushDue = time.Time{}
	for i := range q.pending {
		req := &q.pending[i]
		q.records += req.recordCount()
		q.bytes += appendRequestBytes(*req)
		if i == 0 && q.cfg.MaxWait > 0 {
			q.flushDue = req.enqueuedAt.Add(q.effectiveMaxWait())
		}
	}
}

func (q *appendQueue) batchRequestCount() int {
	take := 0
	records := 0
	bytes := 0
	for i := range q.pending {
		req := &q.pending[i]
		reqRecords := req.recordCount()
		reqBytes := appendRequestBytes(*req)
		if take > 0 && q.cfg.MaxRecords > 0 && records+reqRecords > q.cfg.MaxRecords {
			break
		}
		if take > 0 && q.cfg.MaxBytes > 0 && bytes+reqBytes > q.cfg.MaxBytes {
			break
		}
		take++
		records += reqRecords
		bytes += reqBytes
	}
	if take == 0 {
		return 1
	}
	return take
}

func appendQueueFence(opID ch.OpID, state *machine.ChannelState) ch.Fence {
	fence := ch.Fence{OpID: opID}
	if state == nil {
		return fence
	}
	fence.ChannelKey = state.Key
	fence.Generation = state.Generation
	fence.Epoch = state.Epoch
	fence.LeaderEpoch = state.LeaderEpoch
	return fence
}

func requestsRecordCount(requests []appendRequest) int {
	total := 0
	for i := range requests {
		total += requests[i].recordCount()
	}
	return total
}

func recordsBytes(records []ch.Record) int {
	total := 0
	for _, record := range records {
		total += max(record.SizeBytes, len(record.Payload)+len(record.PublicationMetadata))
	}
	return total
}

// appendRequestBytes includes retained copy membership beyond control payloads.
func appendRequestBytes(req appendRequest) int {
	n := req.recordBytes()
	if q := req.mqttAnchor; q != nil {
		n += 8 * (len(q.Meta.Replicas) + len(q.Meta.ISR) + len(q.Copy.Copies))
	}
	if q := req.mqttRetirement; q != nil {
		n += 8 * (len(q.Meta.Replicas) + len(q.Meta.ISR))
	}
	return n
}
