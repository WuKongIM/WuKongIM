package reactor

import (
	"context"
	"errors"
	"fmt"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/machine"
	"github.com/WuKongIM/WuKongIM/pkg/channel/worker"
	"github.com/WuKongIM/WuKongIM/pkg/observability/rpctrace"
)

func (r *Reactor) handleAppend(event Event) {
	rc, err := r.lookupLoadedChannel(event.Key)
	if err != nil {
		event.Future.CompleteErr(err)
		return
	}
	if err := r.validateAppendEvent(event.Context, rc, event); err != nil {
		event.Future.CompleteErr(err)
		return
	}
	admittedAt := time.Now()
	req := newAppendRequest(event, admittedAt)
	if err := r.enqueueAppendRequest(rc, req); err != nil {
		event.Future.CompleteErr(err)
		return
	}
	r.cancelLeaderEvictionForAppend(rc, admittedAt)
	r.trackAppendTiming(rc, req)
	r.registerAppendCancelContext(rc, event.OpID, event.Context)
	r.tryFlushAppend(rc, admittedAt)
}

func (r *Reactor) validateAppendEvent(ctx context.Context, rc *runtimeChannel, event Event) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if event.MQTTAnchor != nil {
		if event.MQTTSourceActivation || event.MQTTRetirement != nil {
			return ch.ErrInvalidConfig
		}
		if err := r.validateMQTTAnchorControl(rc, event); err != nil {
			return err
		}
	}
	if event.MQTTRetirement != nil {
		if event.MQTTSourceActivation {
			return ch.ErrInvalidConfig
		}
		if err := r.validateMQTTRetirementControl(rc, event); err != nil {
			return err
		}
	}
	if event.MQTTSourceActivation {
		if err := r.validateMQTTSourceControl(rc, event); err != nil {
			return err
		}
	}
	if _, ok := rc.waiters[event.OpID]; ok {
		return ch.ErrInvalidConfig
	}
	if rc.state.Status == ch.StatusDeleted || rc.state.Status == ch.StatusDeleting {
		return ch.ErrChannelNotFound
	}
	if rc.state.Role != ch.RoleLeader {
		return ch.ErrNotLeader
	}
	if !rc.state.CommitReady {
		return ch.ErrNotReady
	}
	if rc.state.WriteFence.Set() {
		return ch.ErrWriteFenced
	}
	if event.Append.ExpectedChannelEpoch != 0 && event.Append.ExpectedChannelEpoch != rc.state.Epoch {
		return fmt.Errorf("%w: expected channel epoch %d, actual %d (expected leader epoch %d, actual %d, actual leader %d)",
			ch.ErrStaleMeta,
			event.Append.ExpectedChannelEpoch,
			rc.state.Epoch,
			event.Append.ExpectedLeaderEpoch,
			rc.state.LeaderEpoch,
			rc.state.Leader,
		)
	}
	if event.Append.ExpectedLeaderEpoch != 0 && event.Append.ExpectedLeaderEpoch != rc.state.LeaderEpoch {
		return fmt.Errorf("%w: expected leader epoch %d, actual %d (channel epoch %d, actual leader %d)",
			ch.ErrStaleMeta,
			event.Append.ExpectedLeaderEpoch,
			rc.state.LeaderEpoch,
			rc.state.Epoch,
			rc.state.Leader,
		)
	}
	if err := r.validateAppendRouteFence(rc, event.Append); err != nil {
		return err
	}
	if r.appendAdmissionGuard != nil {
		err := r.appendAdmissionGuard.AllowChannelAppend(ctx, ch.AppendAdmissionRequest{
			ChannelID:   rc.state.ID,
			ChannelKey:  rc.state.Key,
			Epoch:       rc.state.Epoch,
			LeaderEpoch: rc.state.LeaderEpoch,
			Leader:      rc.state.Leader,
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// validateAppendRouteFence binds prepared work to the installed durable authority.
// It performs no metadata I/O and never upgrades a caller's expected version.
func (r *Reactor) validateAppendRouteFence(rc *runtimeChannel, req ch.AppendBatchRequest) error {
	if req.ExpectedRouteGeneration == 0 {
		return nil
	}
	if r.cfg.QuorumLog == nil || req.ExpectedChannelEpoch == 0 || req.ExpectedLeaderEpoch == 0 ||
		normalizedCommitMode(req.CommitMode) != ch.CommitModeQuorum {
		return ch.ErrInvalidConfig
	}
	if rc.state.ID != req.ChannelID || rc.quorumAuthority.ID.ChannelEpoch != req.ExpectedChannelEpoch ||
		rc.quorumAuthority.ID.LeaderTerm != req.ExpectedLeaderEpoch ||
		rc.quorumAuthority.ID.FenceVersion != req.ExpectedRouteGeneration {
		return ch.ErrStaleMeta
	}
	return nil
}

func newAppendRequest(event Event, admittedAt time.Time) appendRequest {
	var anchor *ch.MQTTReplayAnchorRequest
	var retirement *ch.MQTTReplayRetirementRequest
	if event.MQTTAnchor != nil {
		owned := event.MQTTAnchor.Clone()
		anchor = &owned
	}
	if event.MQTTRetirement != nil {
		owned := event.MQTTRetirement.Clone()
		retirement = &owned
	}
	req := appendRequest{
		mqttAnchor:           anchor,
		mqttRetirement:       retirement,
		opID:                 event.OpID,
		req:                  event.Append,
		future:               event.Future,
		ctx:                  event.Context,
		enqueuedAt:           admittedAt,
		commitMode:           normalizedCommitMode(event.Append.CommitMode),
		mqttSourceActivation: event.MQTTSourceActivation,
	}
	if len(event.Append.Messages) == 1 && anchor == nil && retirement == nil {
		req.inlineRecord[0] = appendRecordFromMessage(event.Append.Messages[0], admittedAt, event.Append.PayloadsImmutable)
		req.hasInlineRecord = true
	} else {
		req.records = appendRecordsFromMessages(event.Append.Messages, admittedAt, event.Append.PayloadsImmutable)
	}
	return req
}

func appendRecordFromMessage(msg ch.Message, admittedAt time.Time, payloadsImmutable bool) ch.Record {
	serverTimestampMS := msg.ServerTimestampMS
	if serverTimestampMS == 0 {
		serverTimestampMS = admittedAt.UnixMilli()
	}
	payload := msg.Payload
	metadata := msg.PublicationMetadata
	var payloadLease ch.PayloadLease
	if !payloadsImmutable {
		payload = append([]byte(nil), msg.Payload...)
		metadata = append([]byte(nil), metadata...)
	} else {
		payloadLease = msg.PayloadLease
	}
	return ch.Record{
		ID:                  msg.MessageID,
		Setting:             msg.Setting,
		FromUID:             msg.FromUID,
		ClientMsgNo:         msg.ClientMsgNo,
		Payload:             payload,
		PayloadLease:        payloadLease,
		PublicationMetadata: metadata,
		SizeBytes:           len(msg.Payload) + len(metadata),
		ServerTimestampMS:   serverTimestampMS,
		SyncOnce:            msg.SyncOnce,
		RedDot:              msg.RedDot,
		Expire:              msg.Expire,
	}
}

func appendRecordsFromMessages(messages []ch.Message, admittedAt time.Time, payloadsImmutable bool) []ch.Record {
	records := make([]ch.Record, len(messages))
	for i, msg := range messages {
		records[i] = appendRecordFromMessage(msg, admittedAt, payloadsImmutable)
	}
	return records
}

func normalizedCommitMode(mode ch.CommitMode) ch.CommitMode {
	if mode == 0 {
		return ch.CommitModeQuorum
	}
	return mode
}

func (r *Reactor) enqueueAppendRequest(rc *runtimeChannel, req appendRequest) error {
	if err := rc.appendQ.push(req); err != nil {
		r.observeAppendQueuePressure(rc)
		return err
	}
	r.observeAppendQueuePressure(rc)
	if err := rc.addWaiter(req.opID, req.future); err != nil {
		rc.appendQ.remove(req.opID)
		r.observeAppendQueuePressure(rc)
		return err
	}
	return nil
}

func (r *Reactor) trackAppendTiming(rc *runtimeChannel, req appendRequest) {
	rc.setAppendTiming(req.opID, appendTiming{mode: req.commitMode, enqueuedAt: req.enqueuedAt})
}

func (r *Reactor) handleStoreAppendResult(result worker.Result) {
	rc, err := r.lookupLoadedChannel(result.Fence.ChannelKey)
	if err != nil {
		return
	}
	batch := rc.appendInflight
	current := batch != nil && batch.batchOpID == result.Fence.OpID
	stored := appendStoredResultFromWorker(result)
	oldLEO := rc.state.LEO
	oldHW := rc.state.HW
	now := time.Now()
	if current {
		r.observeAppendStoreCompleted(rc, *batch, now, stored.BaseOffset, stored.Err)
	}
	decision := rc.state.ApplyAppendStored(stored)
	if stored.Err == nil {
		r.markAppendHWAdvanced(rc, oldHW, rc.state.HW, now)
	}
	if stored.Err == nil && rc.state.Role == ch.RoleLeader && rc.state.LEO > oldLEO {
		r.afterSuccessfulLeaderAppendStored(rc, result.Fence.OpID, now)
	}
	r.completeReplies(rc, decision.Replies, nil)
	if current {
		r.finishAppendInflightBatch(rc, stored.Err, now)
	}
}

func (r *Reactor) handleQuorumCommitResult(result worker.Result) {
	defer result.Release()
	observation := result.AppendObservation
	defer func() { observation.End(rpctrace.ResultUnfinished) }()
	rc, err := r.lookupLoadedChannel(result.Fence.ChannelKey)
	if err != nil {
		return
	}
	batch := rc.appendInflight
	current := batch != nil && batch.batchOpID == result.Fence.OpID
	if !current {
		return
	}
	commitErr := result.Err
	var committed machine.QuorumCommittedResult
	committed.Fence = result.Fence
	if commitErr == nil {
		if result.QuorumCommit == nil {
			commitErr = ch.ErrInvalidConfig
		} else {
			receipt := result.QuorumCommit.Receipt
			recordCount := uint64(len(batch.records))
			if receipt.Authority != batch.authority || receipt.CommandID != batch.commandID || receipt.First == 0 ||
				recordCount == 0 || receipt.Last < receipt.First || receipt.Last-receipt.First+1 != recordCount || receipt.HW != receipt.Last {
				commitErr = ch.ErrLogConflict
			} else {
				committed.First = receipt.First
				committed.Last = receipt.Last
				committed.HW = receipt.HW
			}
		}
	}
	committed.Err = commitErr
	now := time.Now()
	r.observeAppendStoreCompleted(rc, *batch, now, committed.First, commitErr)
	oldHW := rc.state.HW
	decision := rc.state.ApplyQuorumCommittedInto(committed, r.replyScratch[:0])
	if commitErr == nil {
		rc.clearQuorumPendingState()
		r.markAppendHWAdvanced(rc, oldHW, rc.state.HW, now)
		r.afterSuccessfulQuorumCommit(rc, now)
	} else if r.quorumSupportsResolvePending() &&
		!errors.Is(commitErr, ch.ErrStaleMeta) &&
		!errors.Is(commitErr, ch.ErrNotReady) &&
		!errors.Is(commitErr, ch.ErrWriteFenced) &&
		!errors.Is(commitErr, ch.ErrInvalidConfig) &&
		!errors.Is(commitErr, ch.ErrLogConflict) {
		rc.quorumPendingDirty = true
		rc.quorumPendingRetryBackoff = 0
	}
	observation.End(rpctrace.ResultFor(commitErr))
	observation = nil
	r.completeReplies(rc, decision.Replies, nil)
	clear(decision.Replies)
	if cap(decision.Replies) <= 64 {
		r.replyScratch = decision.Replies[:0]
	}
	r.finishAppendInflightBatch(rc, commitErr, now)
}

func appendStoredResultFromWorker(result worker.Result) machine.AppendStoredResult {
	stored := machine.AppendStoredResult{Fence: result.Fence, Err: result.Err}
	if result.StoreAppend == nil {
		if stored.Err == nil {
			stored.Err = ch.ErrInvalidConfig
		}
		return stored
	}
	stored.BaseOffset = result.StoreAppend.BaseOffset
	stored.LastOffset = result.StoreAppend.LastOffset
	stored.Outcome = result.StoreAppend.Outcome
	return stored
}

func (r *Reactor) afterSuccessfulLeaderAppendStored(rc *runtimeChannel, batchOpID ch.OpID, now time.Time) {
	rc.recentRecords.append(rc.appendInflightRecords(batchOpID))
	r.markAppendActivity(rc, now)
	rc.lifecycle.version = rc.state.LEO
	r.syncFollowerMatches(rc)
	r.releaseRecentRecordsAcknowledgedByAllFollowers(rc)
	for _, follower := range rc.lifecycle.followers {
		if follower == nil || follower.match >= rc.state.LEO {
			continue
		}
		if follower.stoppedVersion != 0 || follower.stopOfferedVersion != 0 || follower.stopOfferedZero {
			follower.lastPullAt = time.Time{}
		}
		follower.resetStop()
	}
	r.sendPullHintsForAppend(rc, now)
	r.scheduleLaggingFollowerResumeHints(rc, now)
}

func (r *Reactor) afterSuccessfulQuorumCommit(rc *runtimeChannel, now time.Time) {
	// Durable quorum owns replication and repair. Do not duplicate its payloads
	// in the legacy pull cache; compatibility pulls can read the durable store.
	r.markAppendActivity(rc, now)
	rc.lifecycle.version = rc.state.LEO
	r.scheduleLifecycleFromState(rc, now)
}

func (r *Reactor) finishAppendInflightBatch(rc *runtimeChannel, appendErr error, now time.Time) {
	if appendErr != nil {
		for _, req := range rc.appendInflight.requests {
			if future := rc.waiters[req.opID]; future != nil {
				delete(rc.waiters, req.opID)
				r.unregisterAppendCancelContext(rc, req.opID)
				r.completeAppendErr(rc, req.opID, future, appendErr)
			}
		}
	}
	rc.clearAppendInflight()
	rc.appendQ.storeBlocked = false
	r.observeAppendQueuePressure(rc)
	r.tryFlushAppend(rc, now)
}

func (rc *runtimeChannel) clearAppendInflight() {
	if rc == nil {
		return
	}
	rc.appendInflight = nil
	rc.appendInflightBuf = appendBatch{}
	rc.appendInflightReq[0] = appendRequest{}
	if rc.state == nil || rc.state.InflightAppend == nil {
		rc.appendProposalScratch.Reset()
	}
}

func (rc *runtimeChannel) appendInflightRecords(batchOpID ch.OpID) []ch.Record {
	if rc == nil || rc.appendInflight == nil || rc.appendInflight.batchOpID != batchOpID {
		return nil
	}
	return rc.appendInflight.records
}
