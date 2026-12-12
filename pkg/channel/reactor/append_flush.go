package reactor

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/machine"
	"github.com/WuKongIM/WuKongIM/pkg/channel/replication"
	"github.com/WuKongIM/WuKongIM/pkg/observability/rpctrace"
)

func (r *Reactor) nextBatchOpID() ch.OpID {
	if r.cfg.NextOpID != nil {
		return r.cfg.NextOpID()
	}
	return ch.OpID(1<<63 + r.nextOp.Add(1))
}

func (r *Reactor) tryFlushAppend(rc *runtimeChannel, now time.Time) {
	if r == nil || rc == nil {
		return
	}
	defer r.scheduleAppendFlushFromState(rc)
	r.sweepAppendCancellationsForChannelAt(rc, now)
	if rc.appendInflight != nil || rc.quorumPendingResolving != 0 {
		return
	}
	if rc.appendStoreBlocked && now.Before(rc.appendRetryAt) {
		return
	}
	if !r.appendQueueReadyToFlush(rc, now) {
		return
	}
	if rc.quorumPendingDirty {
		r.tryStartQuorumResolvePending(rc, now)
		return
	}
	batchOpID := r.nextBatchOpID()
	batch := &rc.appendInflightBuf
	if r.cfg.QuorumLog != nil {
		// Durable proposal identity belongs to one caller request; physical
		// batching is owned below this seam by local and peer durability owners.
		rc.appendQ.popProposalInto(batch, &rc.appendInflightReq, batchOpID, rc.state, now)
	} else {
		*batch = rc.appendQ.popBatch(batchOpID, rc.state)
	}
	r.observeAppendQueuePressure(rc)
	if len(batch.requests) == 0 {
		rc.clearAppendInflight()
		rc.appendQ.storeBlocked = false
		return
	}
	for _, req := range batch.requests {
		if err := r.validateAppendRouteFence(rc, req.req); err != nil {
			rc.appendQ.storeBlocked = false
			r.failAppendBatch(rc, *batch, err)
			rc.clearAppendInflight()
			return
		}
	}
	if q := batch.requests[0].mqttAnchor; q != nil {
		if err := r.validateMQTTAnchorAdmission(batch.requests[0].ctx, rc, *q); err != nil {
			rc.appendQ.storeBlocked = false
			r.failAppendBatch(rc, *batch, err)
			rc.clearAppendInflight()
			return
		}
	}
	if q := batch.requests[0].mqttRetirement; q != nil {
		if err := r.validateMQTTRetirementAdmission(batch.requests[0].ctx, rc, *q); err != nil {
			rc.appendQ.storeBlocked = false
			r.failAppendBatch(rc, *batch, err)
			rc.clearAppendInflight()
			return
		}
	}
	var singleWaiter [1]machine.AppendBatchWaiter
	var singleRecordBuf [1]ch.Record
	var waiters []machine.AppendBatchWaiter
	if len(batch.requests) == 1 {
		req := &batch.requests[0]
		singleWaiter[0] = machine.AppendBatchWaiter{
			OpID:                      req.opID,
			CommitMode:                req.commitMode,
			OmitResultPayload:         req.req.OmitResultPayload,
			Records:                   req.recordSlice(&singleRecordBuf),
			PayloadsImmutable:         true,
			ServerAllocatedMessageIDs: req.req.ServerAllocatedMessageIDs,
		}
		waiters = singleWaiter[:]
	} else {
		waiters = appendBatchWaiters(batch.requests)
	}
	var proposalScratch *machine.SingleWaiterScratch
	if r.cfg.QuorumLog != nil && len(batch.requests) == 1 && batch.requests[0].mqttAnchor == nil && batch.requests[0].mqttRetirement == nil {
		proposalScratch = &rc.appendProposalScratch
	}
	decision := rc.state.ProposeAppendBatchInto(machine.AppendBatchCommand{
		BatchOpID: batch.batchOpID,
		Waiters:   waiters,
	}, proposalScratch)
	if decision.Err != nil {
		rc.appendQ.storeBlocked = false
		r.failAppendBatch(rc, *batch, decision.Err)
		rc.clearAppendInflight()
		return
	}
	if len(decision.Tasks) == 0 {
		rc.clearAppendInflight()
		rc.appendQ.storeBlocked = false
		return
	}
	task := decision.Tasks[0]
	batch.fence = task.Fence
	batch.records = task.StoreAppend.Records
	for i := range batch.records {
		if batch.records[i].Epoch == 0 {
			batch.records[i].Epoch = rc.state.Epoch
		}
	}
	batch.trace = selectAppendTraceBatch(*batch)
	var submitErr error
	if q := batch.requests[0].mqttAnchor; q != nil {
		batch.authority = rc.quorumAuthority.ID
		submitErr = r.submitQuorumMQTTAnchor(batch.fence, *q)
	} else if q := batch.requests[0].mqttRetirement; q != nil {
		batch.authority = rc.quorumAuthority.ID
		submitErr = r.submitQuorumMQTTRetirement(batch.fence, *q)
	} else if r.cfg.QuorumLog != nil {
		batch.authority = rc.quorumAuthority.ID
		batch.commandID = appendProposalCommandID(rc.state.Key, batch.authority, batch.records)
		// Accepted durability keeps independent execution ownership while copying
		// only the original proposal's bounded observation sidecar.
		submitErr = r.submitQuorumCommit(rpctrace.Copy(context.Background(), batch.requests[0].ctx), batch.fence, replication.Proposal{
			Key: rc.state.Key, Expected: batch.authority, CommandID: batch.commandID, Records: batch.records,
			PayloadsImmutable:         true,
			ServerAllocatedMessageIDs: task.StoreAppend.ServerAllocatedMessageIDs,
			MQTTSourceActivation:      batch.requests[0].mqttSourceActivation,
		})
	} else {
		submitErr = r.submitStoreAppend(context.Background(), batch.requests[0].req.ChannelID, task)
	}
	if submitErr != nil {
		rc.state.AbortAppendBatchProposal(batch.batchOpID)
		if errors.Is(submitErr, ch.ErrBackpressured) {
			rc.appendQ.restoreFront(*batch)
			rc.clearAppendInflight()
			rc.appendStoreBlocked = true
			rc.appendRetryAt = now.Add(r.cfg.AppendStoreRetryBackoff)
			r.observeAppendQueuePressure(rc)
			return
		}
		rc.appendQ.storeBlocked = false
		r.failAppendBatch(rc, *batch, submitErr)
		rc.clearAppendInflight()
		return
	}
	r.markAppendStoreSubmitted(rc, *batch, now)
	rc.appendInflight = batch
	rc.appendStoreBlocked = false
	rc.appendRetryAt = time.Time{}
	r.observeAppendBatch(*batch, now)
}

func (r *Reactor) appendQueueReadyToFlush(rc *runtimeChannel, now time.Time) bool {
	if r == nil || rc == nil {
		return false
	}
	if r.cfg.QuorumLog != nil {
		return !rc.appendQ.storeBlocked && len(rc.appendQ.pending) > 0
	}
	return rc.appendQ.shouldFlush(now)
}

const appendProposalCommandDomain = "wukongim/channel/append-proposal/v1"

func appendProposalCommandID(key ch.ChannelKey, authority replication.AuthorityID, records []ch.Record) ch.CommandID {
	totalSize := 8 + len(appendProposalCommandDomain) + 8 + len(key) + 8*4 + 8*len(records)
	var stackBuf [256]byte
	var b []byte
	if totalSize <= len(stackBuf) {
		b = stackBuf[:0]
	} else {
		b = make([]byte, 0, totalSize)
	}
	b = binary.BigEndian.AppendUint64(b, uint64(len(appendProposalCommandDomain)))
	b = append(b, appendProposalCommandDomain...)
	b = binary.BigEndian.AppendUint64(b, uint64(len(key)))
	b = append(b, key...)
	b = binary.BigEndian.AppendUint64(b, authority.ChannelEpoch)
	b = binary.BigEndian.AppendUint64(b, authority.LeaderTerm)
	b = binary.BigEndian.AppendUint64(b, authority.FenceVersion)
	b = binary.BigEndian.AppendUint64(b, uint64(len(records)))
	for i := range records {
		b = binary.BigEndian.AppendUint64(b, records[i].ID)
	}
	sum := sha256.Sum256(b)
	var command ch.CommandID
	copy(command[:], sum[:])
	return command
}

func appendBatchWaiters(requests []appendRequest) []machine.AppendBatchWaiter {
	waiters := make([]machine.AppendBatchWaiter, 0, len(requests))
	for i := range requests {
		req := &requests[i]
		recs := req.records
		if req.hasInlineRecord {
			recs = req.inlineRecord[:1]
		}
		waiters = append(waiters, machine.AppendBatchWaiter{
			OpID:                      req.opID,
			CommitMode:                req.commitMode,
			OmitResultPayload:         req.req.OmitResultPayload,
			Records:                   recs,
			PayloadsImmutable:         true,
			ServerAllocatedMessageIDs: req.req.ServerAllocatedMessageIDs,
		})
	}
	return waiters
}

func (r *Reactor) sweepAppendCancellations() {
	r.sweepAppendCancellationsAt(time.Now())
}

func (r *Reactor) sweepAppendCancellationsAt(now time.Time) {
	if r == nil || len(r.appendCancelChannels) == 0 {
		return
	}
	if !r.appendCancelSweepNextAt.IsZero() && now.Before(r.appendCancelSweepNextAt) {
		return
	}
	r.appendCancelSweepNextAt = now.Add(defaultAppendCancelSweepInterval)
	for key, rc := range r.appendCancelChannels {
		if rc == nil || rc.appendCancelCount() == 0 {
			delete(r.appendCancelChannels, key)
			continue
		}
		r.sweepAppendCancellationsForChannelAt(rc, now)
		if rc.appendCancelCount() == 0 {
			delete(r.appendCancelChannels, key)
		}
	}
}

func (r *Reactor) sweepAppendCancellationsForChannel(rc *runtimeChannel) {
	r.sweepAppendCancellationsForChannelAt(rc, time.Now())
}

func (r *Reactor) sweepAppendCancellationsForChannelAt(rc *runtimeChannel, now time.Time) {
	if r == nil || rc == nil || rc.appendCancelCount() == 0 {
		return
	}
	r.nudgePendingQuorumFollowersFromCancellationSweep(rc, now)
	if rc.hasSingleAppendCancel {
		ctx := rc.singleAppendCancelCtx
		opID := rc.singleAppendCancelOpID
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				r.cancelAppendWaiter(rc, opID, err)
			}
		}
		return
	}
	for opID, ctx := range rc.appendCancelContexts {
		if ctx == nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			r.cancelAppendWaiter(rc, opID, err)
		}
	}
}

func (r *Reactor) nudgePendingQuorumFollowersFromCancellationSweep(rc *runtimeChannel, now time.Time) {
	if r == nil || rc == nil {
		return
	}
	if !rc.appendCancelNudgeNextAt.IsZero() && now.Before(rc.appendCancelNudgeNextAt) {
		return
	}
	interval := r.cfg.PullHintRetryInterval
	if interval <= 0 {
		interval = time.Second
	}
	rc.appendCancelNudgeNextAt = now.Add(interval)
	r.nudgePendingQuorumFollowers(rc, now)
}

func (r *Reactor) cancelAppendWaiter(rc *runtimeChannel, opID ch.OpID, cancelErr error) bool {
	if r == nil || rc == nil {
		return false
	}
	if cancelErr == nil {
		cancelErr = context.Canceled
	}
	r.observeAppendWaitCanceled(rc, opID, cancelErr)
	r.unregisterAppendCancelContext(rc, opID)
	if req, ok := rc.appendQ.remove(opID); ok {
		future := req.future
		if future == nil {
			future = rc.waiters[opID]
		}
		delete(rc.waiters, opID)
		if rc.state != nil {
			rc.state.CancelAppendWaiter(opID)
		}
		if len(rc.appendQ.pending) == 0 {
			rc.appendStoreBlocked = false
			rc.appendRetryAt = time.Time{}
		}
		r.observeAppendQueuePressure(rc)
		r.completeAppendFuture(rc, opID, future, Result{Err: cancelErr})
		return true
	}
	future := rc.waiters[opID]
	if future != nil {
		delete(rc.waiters, opID)
	}
	if rc.state != nil {
		rc.state.CancelAppendWaiter(opID)
	}
	if future != nil {
		r.completeAppendFuture(rc, opID, future, Result{Err: cancelErr})
		return true
	}
	return false
}

func (r *Reactor) failAppendBatch(rc *runtimeChannel, batch appendBatch, err error) {
	for _, req := range batch.requests {
		delete(rc.waiters, req.opID)
		r.unregisterAppendCancelContext(rc, req.opID)
		r.completeAppendFuture(rc, req.opID, req.future, Result{Err: err})
	}
}
