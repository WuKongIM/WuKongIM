package reactor

import (
	"fmt"
	"sort"
	"strings"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/transport"
	"github.com/WuKongIM/WuKongIM/pkg/channel/worker"
)

const (
	appendWaitStageStoreAppend         = "store_append_wait"
	appendWaitStagePostStoreCommit     = "post_store_commit_wait"
	appendWaitStageQuorumFollowerPull  = "quorum_follower_pull_wait"
	appendWaitStageQuorumAckOffset     = "quorum_ack_offset_wait"
	appendWaitStageQuorumHWAdvance     = "quorum_hw_advance_wait"
	appendWaitStageQuorumFinalComplete = "quorum_final_complete_wait"
	replicationStagePullHintToSubmit   = "follower_pull_hint_to_submit"
	replicationStagePullRPC            = "follower_pull_rpc"
	replicationStageNeedMetaPullRPC    = "follower_need_meta_pull_rpc"
	replicationStageStoreApply         = "follower_store_apply"
	replicationStageApplyToAckReturn   = "follower_apply_to_ack_return"
	leaderPullStageMailboxWait         = "mailbox_wait"
	leaderPullStageAckApply            = "ack_apply"
	leaderPullStageHandler             = "handler"
)

// Observer receives lightweight runtime metrics from the reactor hot path.
type Observer interface {
	SetReactorMailboxDepth(reactorID int, priority string, depth int)
	SetWorkerQueueDepth(pool string, depth int)
	ObserveAppendBatch(records int, bytes int, wait time.Duration)
	ObserveAppendLatency(mode ch.CommitMode, d time.Duration)
	ObserveWorkerResult(kind worker.TaskKind, err error, d time.Duration)
}

// MailboxPressureObserver receives bounded reactor mailbox capacity and admission events.
type MailboxPressureObserver interface {
	SetReactorMailboxCapacity(reactorID int, priority string, capacity int)
	ObserveReactorMailboxAdmission(reactorID int, priority string, result string)
}

// AppendQueuePressureEvent reports aggregate per-reactor append queue pressure.
type AppendQueuePressureEvent struct {
	// ReactorID identifies the reactor partition.
	ReactorID int
	// Depth is the number of queued append requests.
	Depth int
	// Capacity is the maximum accepted append requests.
	Capacity int
	// Bytes is the queued append payload bytes.
	Bytes int
	// BytesCapacity is the queued append payload byte capacity.
	BytesCapacity int
}

// appendQueuePressureState is the per-reactor or per-channel append queue pressure snapshot.
type appendQueuePressureState struct {
	// Depth is the number of queued append requests.
	Depth int
	// Capacity is the maximum accepted append requests.
	Capacity int
	// Bytes is the queued append payload bytes.
	Bytes int
	// BytesCapacity is the queued append payload byte capacity.
	BytesCapacity int
}

// AppendQueuePressureObserver receives aggregate append queue pressure without channel labels.
type AppendQueuePressureObserver interface {
	SetAppendQueuePressure(event AppendQueuePressureEvent)
}

// AppendWaitCancelSnapshot captures reactor-local append state at caller cancellation time.
type AppendWaitCancelSnapshot struct {
	// ReactorID is the reactor partition that owns the channel key.
	ReactorID int
	// Key is the stable channel partition key.
	Key ch.ChannelKey
	// ChannelID is the human-facing channel identity.
	ChannelID ch.ChannelID
	// OpID identifies the canceled append waiter.
	OpID ch.OpID
	// CommitMode is the waiter commit mode when it is still known.
	CommitMode ch.CommitMode
	// Role is the local runtime role when the snapshot was taken.
	Role ch.Role
	// Leader is the metadata leader known by this runtime.
	Leader ch.NodeID
	// Epoch is the channel metadata epoch known by this runtime.
	Epoch uint64
	// LeaderEpoch is the channel leader epoch known by this runtime.
	LeaderEpoch uint64
	// LEO is the local log end offset at cancellation time.
	LEO uint64
	// HW is the local high watermark at cancellation time.
	HW uint64
	// TargetOffset is the append waiter target offset when assigned.
	TargetOffset uint64
	// StoreSubmitted reports whether the waiter reached the store append worker.
	StoreSubmitted bool
	// StoreCompleted reports whether the waiter completed durable local append.
	StoreCompleted bool
	// FollowerPullServed reports whether any follower pull covered TargetOffset.
	FollowerPullServed bool
	// AckOffsetObserved reports whether an AckOffset covering TargetOffset reached the leader.
	AckOffsetObserved bool
	// HWAdvanced reports whether HW advancement covered TargetOffset before cancellation.
	HWAdvanced bool
	// Waiters is the number of reactor futures still registered before cancellation cleanup.
	Waiters int
	// PendingAppends is the number of machine append waiters before cancellation cleanup.
	PendingAppends int
	// PendingAppendOrder is the pending append order length before cancellation cleanup.
	PendingAppendOrder int
	// AppendQueuePending is the number of queued append requests before cancellation cleanup.
	AppendQueuePending int
	// AppendQueueRecords is the number of queued append records before cancellation cleanup.
	AppendQueueRecords int
	// AppendQueueBytes is the queued append payload size before cancellation cleanup.
	AppendQueueBytes int
	// AppendInflight reports whether a durable append batch is still in flight.
	AppendInflight bool
	// AppendInflightOpID is the durable append batch operation id when in flight.
	AppendInflightOpID ch.OpID
	// AppendInflightWaiters is the number of client waiters in the in-flight batch.
	AppendInflightWaiters int
	// AppendStoreBlocked reports whether append flushing is blocked behind store submission retry or in-flight work.
	AppendStoreBlocked bool
	// PullWaiters is the number of leader-side pull waiters on the same channel.
	PullWaiters int
	// FollowerStates summarizes leader-visible follower replication state for rare cancellation diagnostics.
	FollowerStates string
	// Err is the cancellation reason observed by the reactor.
	Err error
}

// AppendWaitCancelObserver receives low-volume append cancellation diagnostics.
type AppendWaitCancelObserver interface {
	ObserveAppendWaitCanceled(snapshot AppendWaitCancelSnapshot)
}

// AppendWaitStageObserver receives optional append future wait sub-stage metrics.
type AppendWaitStageObserver interface {
	ObserveAppendWaitStage(stage string, mode ch.CommitMode, result string, d time.Duration)
}

// RuntimeObserver receives low-cardinality active-runtime metrics.
type RuntimeObserver interface {
	SetChannelRuntimeCount(reactorID int, role ch.Role, count int)
	ObserveChannelActivationRejected(reason string)
}

// RuntimeTopologyObserver receives the fixed reactor partition count before
// per-reactor runtime counts are reported.
type RuntimeTopologyObserver interface {
	SetChannelRuntimeReactorCount(count int)
}

// RuntimeEvictionReason is a bounded reason for releasing one loaded runtime.
type RuntimeEvictionReason string

const (
	// RuntimeEvictionReasonIdle means lifecycle fencing proved an idle runtime safe to release.
	RuntimeEvictionReasonIdle RuntimeEvictionReason = "idle"
	// RuntimeEvictionReasonBench means an explicit benchmark control requested the release.
	RuntimeEvictionReasonBench RuntimeEvictionReason = "bench"
)

// RuntimeLifecycleMetricsObserver receives low-cardinality runtime load and eviction events.
// Implementations must not retain Channel identities.
type RuntimeLifecycleMetricsObserver interface {
	ObserveRuntimeLoad(role ch.Role)
	ObserveRuntimeEviction(role ch.Role, reason RuntimeEvictionReason)
}

// ReplicationObserver receives follower replication scheduling metrics.
type ReplicationObserver interface {
	SetFollowerParkedCount(reactorID int, count int)
	ObserveFollowerRecoveryProbe(result string)
	ObservePull(result string, empty bool)
}

// ReplicationStageObserver receives optional follower replication stage metrics.
type ReplicationStageObserver interface {
	ObserveReplicationStage(stage string, result string, d time.Duration)
}

// PullBatchObserver receives optional leader-side grouped Pull service observations.
type PullBatchObserver interface {
	ObservePullBatch(ch.PullBatchObservation)
}

// LeaderPullObserver receives optional leader-side Pull handler stage and completion-shape observations.
type LeaderPullObserver interface {
	ObserveLeaderPullStage(opID ch.OpID, stage string, d time.Duration)
	ObserveLeaderPullCompletedWaiters(opID ch.OpID, count int)
}

type leaderPullObservationCapability interface {
	LeaderPullObservationEnabled() bool
}

type leaderPullObservationSampler interface {
	LeaderPullObservationSampleEvery() uint64
}

func leaderPullObservationEnabled(observer Observer) bool {
	if capability, ok := observer.(leaderPullObservationCapability); ok {
		return capability.LeaderPullObservationEnabled()
	}
	_, ok := observer.(LeaderPullObserver)
	return ok
}

func leaderPullObservationSampleEvery(observer Observer) uint64 {
	if sampler, ok := observer.(leaderPullObservationSampler); ok {
		if every := sampler.LeaderPullObservationSampleEvery(); every > 0 {
			return every
		}
	}
	return 1
}

// LifecycleObserver receives optional leader runtime lifecycle events.
type LifecycleObserver interface {
	ObserveChannelRuntimeLoaded(key ch.ChannelKey)
	ObserveChannelRuntimeEvicted(key ch.ChannelKey, role ch.Role)
	ObservePullHintSent(key ch.ChannelKey, follower ch.NodeID, reason transport.PullHintReason)
	ObservePullHintDropped(key ch.ChannelKey, follower ch.NodeID, err error)
}

// PullHintResultObserver receives optional leader PullHint result counters.
type PullHintResultObserver interface {
	ObservePullHintResult(reason transport.PullHintReason, result string, err error)
}

// PendingMetaObserver receives optional follower bootstrap metrics for
// PendingMeta shells and NeedMeta pull attempts.
type PendingMetaObserver interface {
	SetPendingMetaCount(reactorID int, count int)
	ObservePendingMeta(event string, err error)
	ObserveNeedMetaPull(result string, err error)
}

// FollowerLifecycleObserver receives optional follower lifecycle events without
// requiring existing lifecycle observers to grow new methods.
type FollowerLifecycleObserver interface {
	ObserveFollowerStopped(key ch.ChannelKey, follower ch.NodeID, activityVersion uint64)
}

// SlowPathObserver receives low-cardinality reactor slow-path samples.
type SlowPathObserver interface {
	// ObserveReactorSlowEvent reports a mailbox event whose synchronous handling exceeded the configured threshold.
	ObserveReactorSlowEvent(reactorID int, kind string, d time.Duration)
	// ObserveReactorSlowDue reports one due maintenance item whose synchronous handling exceeded the configured threshold.
	ObserveReactorSlowDue(reactorID int, kind string, d time.Duration)
}

type noopObserver struct{}

func (noopObserver) SetReactorMailboxDepth(reactorID int, priority string, depth int) {}
func (noopObserver) SetWorkerQueueDepth(pool string, depth int)                       {}
func (noopObserver) ObserveAppendBatch(records int, bytes int, wait time.Duration)    {}
func (noopObserver) ObserveAppendLatency(mode ch.CommitMode, d time.Duration)         {}
func (noopObserver) ObserveWorkerResult(kind worker.TaskKind, err error, d time.Duration) {
}

func defaultObserver(observer Observer) Observer {
	if observer == nil {
		return noopObserver{}
	}
	return observer
}

func (rc *runtimeChannel) setAppendTiming(opID ch.OpID, timing appendTiming) {
	if !rc.hasSingleAppendTiming || rc.singleAppendTimingOpID == opID {
		rc.hasSingleAppendTiming = true
		rc.singleAppendTimingOpID = opID
		rc.singleAppendTiming = timing
		if rc.appendTimings != nil {
			delete(rc.appendTimings, opID)
		}
		return
	}
	if rc.appendTimings == nil {
		rc.appendTimings = make(map[ch.OpID]appendTiming, 2)
	}
	rc.appendTimings[opID] = timing
}

func (rc *runtimeChannel) getAppendTiming(opID ch.OpID) (appendTiming, bool) {
	if rc.hasSingleAppendTiming && rc.singleAppendTimingOpID == opID {
		return rc.singleAppendTiming, true
	}
	timing, ok := rc.appendTimings[opID]
	return timing, ok
}

func (rc *runtimeChannel) takeAppendTiming(opID ch.OpID) (appendTiming, bool) {
	if rc.hasSingleAppendTiming && rc.singleAppendTimingOpID == opID {
		timing := rc.singleAppendTiming
		rc.hasSingleAppendTiming = false
		rc.singleAppendTimingOpID = 0
		rc.singleAppendTiming = appendTiming{}
		return timing, true
	}
	timing, ok := rc.appendTimings[opID]
	if ok {
		delete(rc.appendTimings, opID)
	}
	return timing, ok
}

func (rc *runtimeChannel) appendTimingCount() int {
	n := len(rc.appendTimings)
	if rc.hasSingleAppendTiming {
		n++
	}
	return n
}

func (r *Reactor) observeAppendComplete(rc *runtimeChannel, opID ch.OpID, err error) {
	timing, ok := rc.takeAppendTiming(opID)
	if !ok {
		return
	}
	completedAt := time.Now()
	r.recordLeaderQuorumTrace(timing, completedAt, err)
	if !timing.hwAdvancedAt.IsZero() {
		r.observeAppendWaitStage(appendWaitStageQuorumFinalComplete, timing.mode, appendWaitResult(err), completedAt.Sub(timing.hwAdvancedAt))
	}
	if !timing.storeCompletedAt.IsZero() {
		r.observeAppendWaitStage(appendWaitStagePostStoreCommit, timing.mode, appendWaitResult(err), completedAt.Sub(timing.storeCompletedAt))
	}
	wait := completedAt.Sub(timing.enqueuedAt)
	if wait < 0 {
		wait = 0
	}
	r.cfg.Observer.ObserveAppendLatency(timing.mode, wait)
}

func (r *Reactor) markAppendStoreSubmitted(rc *runtimeChannel, batch appendBatch, submittedAt time.Time) {
	if r == nil || rc == nil {
		return
	}
	for reqIdx, req := range batch.requests {
		timing, ok := rc.getAppendTiming(req.opID)
		if !ok {
			continue
		}
		timing.storeSubmittedAt = submittedAt
		timing.traceItems = traceItemsForRequest(batch.trace.items, reqIdx)
		timing.recordCount = batch.requests[reqIdx].recordCount()
		rc.setAppendTiming(req.opID, timing)
	}
}

func (r *Reactor) observeAppendStoreCompleted(rc *runtimeChannel, batch appendBatch, completedAt time.Time, baseOffset uint64, err error) {
	if r == nil || rc == nil {
		return
	}
	nextOffset := baseOffset
	for i := range batch.requests {
		req := &batch.requests[i]
		timing, ok := rc.getAppendTiming(req.opID)
		recordCount := req.recordCount()
		if !ok {
			nextOffset += uint64(recordCount)
			continue
		}
		if !timing.storeSubmittedAt.IsZero() {
			r.observeAppendWaitStage(appendWaitStageStoreAppend, timing.mode, appendWaitResult(err), completedAt.Sub(timing.storeSubmittedAt))
		}
		if err == nil {
			timing.storeCompletedAt = completedAt
			if nextOffset > 0 && recordCount > 0 {
				timing.targetOffset = nextOffset + uint64(recordCount) - 1
			}
			rc.setAppendTiming(req.opID, timing)
		}
		r.recordLeaderQueueAndLocalDurableTrace(*req, timing, batch, completedAt, nextOffset, err)
		nextOffset += uint64(recordCount)
	}
}

func (r *Reactor) markAppendFollowerPullServed(rc *runtimeChannel, records []ch.Record, servedAt time.Time) {
	if r == nil || rc == nil || len(records) == 0 {
		return
	}
	if rc.hasSingleAppendTiming {
		timing := rc.singleAppendTiming
		if timing.tracksQuorumCommitWait() && timing.followerPullServedAt.IsZero() && recordsCoverOffset(records, timing.targetOffset) {
			timing.followerPullServedAt = servedAt
			rc.singleAppendTiming = timing
			r.observeAppendWaitStage(appendWaitStageQuorumFollowerPull, timing.mode, "ok", servedAt.Sub(timing.storeCompletedAt))
		}
	}
	for opID, timing := range rc.appendTimings {
		if !timing.tracksQuorumCommitWait() || !timing.followerPullServedAt.IsZero() || !recordsCoverOffset(records, timing.targetOffset) {
			continue
		}
		timing.followerPullServedAt = servedAt
		rc.appendTimings[opID] = timing
		r.observeAppendWaitStage(appendWaitStageQuorumFollowerPull, timing.mode, "ok", servedAt.Sub(timing.storeCompletedAt))
	}
}

func (r *Reactor) markAppendAckOffsetObserved(rc *runtimeChannel, ackOffset uint64, observedAt time.Time) {
	if r == nil || rc == nil || ackOffset == 0 {
		return
	}
	if rc.hasSingleAppendTiming {
		timing := rc.singleAppendTiming
		if timing.tracksQuorumCommitWait() && timing.ackOffsetObservedAt.IsZero() && ackOffset >= timing.targetOffset {
			timing.ackOffsetObservedAt = observedAt
			rc.singleAppendTiming = timing
			r.observeAppendWaitStage(appendWaitStageQuorumAckOffset, timing.mode, "ok", observedAt.Sub(timing.storeCompletedAt))
		}
	}
	for opID, timing := range rc.appendTimings {
		if !timing.tracksQuorumCommitWait() || !timing.ackOffsetObservedAt.IsZero() || ackOffset < timing.targetOffset {
			continue
		}
		timing.ackOffsetObservedAt = observedAt
		rc.appendTimings[opID] = timing
		r.observeAppendWaitStage(appendWaitStageQuorumAckOffset, timing.mode, "ok", observedAt.Sub(timing.storeCompletedAt))
	}
}

func (r *Reactor) markAppendHWAdvanced(rc *runtimeChannel, oldHW uint64, newHW uint64, advancedAt time.Time) {
	if r == nil || rc == nil || newHW == 0 {
		return
	}
	if rc.hasSingleAppendTiming {
		timing := rc.singleAppendTiming
		if timing.tracksQuorumCommitWait() && timing.hwAdvancedAt.IsZero() && oldHW < timing.targetOffset && newHW >= timing.targetOffset {
			timing.hwAdvancedAt = advancedAt
			rc.singleAppendTiming = timing
			r.observeAppendWaitStage(appendWaitStageQuorumHWAdvance, timing.mode, "ok", advancedAt.Sub(timing.storeCompletedAt))
		}
	}
	for opID, timing := range rc.appendTimings {
		if !timing.tracksQuorumCommitWait() || !timing.hwAdvancedAt.IsZero() || oldHW >= timing.targetOffset || newHW < timing.targetOffset {
			continue
		}
		timing.hwAdvancedAt = advancedAt
		rc.appendTimings[opID] = timing
		r.observeAppendWaitStage(appendWaitStageQuorumHWAdvance, timing.mode, "ok", advancedAt.Sub(timing.storeCompletedAt))
	}
}

func (timing appendTiming) tracksQuorumCommitWait() bool {
	return timing.mode == ch.CommitModeQuorum && !timing.storeCompletedAt.IsZero() && timing.targetOffset > 0
}

func recordsCoverOffset(records []ch.Record, offset uint64) bool {
	if offset == 0 {
		return false
	}
	for _, record := range records {
		if record.Index == offset {
			return true
		}
	}
	return false
}

func (r *Reactor) observeAppendWaitStage(stage string, mode ch.CommitMode, result string, d time.Duration) {
	if d < 0 {
		d = 0
	}
	if observer, ok := r.cfg.Observer.(AppendWaitStageObserver); ok {
		observer.ObserveAppendWaitStage(stage, mode, result, d)
	}
}

func (r *Reactor) observeAppendWaitCanceled(rc *runtimeChannel, opID ch.OpID, err error) {
	if r == nil || rc == nil || !rc.hasAppendWaiterState(opID) {
		return
	}
	observer, ok := r.cfg.Observer.(AppendWaitCancelObserver)
	if !ok {
		return
	}
	observer.ObserveAppendWaitCanceled(r.appendWaitCancelSnapshot(rc, opID, err))
}

func (r *Reactor) appendWaitCancelSnapshot(rc *runtimeChannel, opID ch.OpID, err error) AppendWaitCancelSnapshot {
	snapshot := AppendWaitCancelSnapshot{OpID: opID, Err: err}
	if r != nil {
		snapshot.ReactorID = r.cfg.ID
	}
	if rc == nil {
		return snapshot
	}
	snapshot.Waiters = len(rc.waiters)
	snapshot.AppendQueuePending = len(rc.appendQ.pending)
	snapshot.AppendQueueRecords = rc.appendQ.records
	snapshot.AppendQueueBytes = rc.appendQ.bytes
	snapshot.AppendStoreBlocked = rc.appendStoreBlocked || rc.appendQ.storeBlocked
	snapshot.PullWaiters = len(rc.pullWaiters)
	if rc.appendInflight != nil {
		snapshot.AppendInflight = true
		snapshot.AppendInflightOpID = rc.appendInflight.batchOpID
		snapshot.AppendInflightWaiters = len(rc.appendInflight.requests)
	}
	if rc.state != nil {
		snapshot.Key = rc.state.Key
		snapshot.ChannelID = rc.state.ID
		snapshot.Role = rc.state.Role
		snapshot.Leader = rc.state.Leader
		snapshot.Epoch = rc.state.Epoch
		snapshot.LeaderEpoch = rc.state.LeaderEpoch
		snapshot.LEO = rc.state.LEO
		snapshot.HW = rc.state.HW
		snapshot.PendingAppends = len(rc.state.PendingAppends)
		snapshot.PendingAppendOrder = len(rc.state.PendingAppendOrder)
		if waiter := rc.state.PendingAppends[opID]; waiter != nil {
			snapshot.TargetOffset = waiter.Target
			snapshot.CommitMode = waiter.CommitMode
		}
		if rc.state.InflightAppend != nil {
			snapshot.AppendInflight = true
			snapshot.AppendInflightOpID = rc.state.InflightAppend.OpID
			snapshot.AppendInflightWaiters = len(rc.state.InflightAppend.WaiterOpIDs)
		}
		if rc.state.Role == ch.RoleLeader {
			snapshot.FollowerStates = leaderFollowerCancelSummary(rc, time.Now())
		}
	}
	if timing, ok := rc.getAppendTiming(opID); ok {
		if snapshot.CommitMode == 0 {
			snapshot.CommitMode = timing.mode
		}
		if snapshot.TargetOffset == 0 {
			snapshot.TargetOffset = timing.targetOffset
		}
		snapshot.StoreSubmitted = !timing.storeSubmittedAt.IsZero()
		snapshot.StoreCompleted = !timing.storeCompletedAt.IsZero()
		snapshot.FollowerPullServed = !timing.followerPullServedAt.IsZero()
		snapshot.AckOffsetObserved = !timing.ackOffsetObservedAt.IsZero()
		snapshot.HWAdvanced = !timing.hwAdvancedAt.IsZero()
	}
	return snapshot
}

func leaderFollowerCancelSummary(rc *runtimeChannel, now time.Time) string {
	if rc == nil || rc.state == nil || len(rc.lifecycle.followers) == 0 {
		return ""
	}
	nodes := make([]int, 0, len(rc.lifecycle.followers))
	for node := range rc.lifecycle.followers {
		nodes = append(nodes, int(node))
	}
	sort.Ints(nodes)
	parts := make([]string, 0, len(nodes))
	for _, rawNode := range nodes {
		node := ch.NodeID(rawNode)
		follower := rc.lifecycle.followers[node]
		if follower == nil {
			continue
		}
		lag := uint64(0)
		if rc.state.LEO > follower.match {
			lag = rc.state.LEO - follower.match
		}
		lastPullMS := int64(-1)
		if !follower.lastPullAt.IsZero() {
			lastPullMS = now.Sub(follower.lastPullAt).Milliseconds()
		}
		lastHintMS := int64(-1)
		if !follower.lastHintAt.IsZero() {
			lastHintMS = now.Sub(follower.lastHintAt).Milliseconds()
		}
		nextPullMS := int64(-1)
		if !follower.nextExpectedPullAt.IsZero() {
			nextPullMS = follower.nextExpectedPullAt.Sub(now).Milliseconds()
		}
		parts = append(parts, fmt.Sprintf(
			"%d:match=%d,lag=%d,hint_inflight=%t,hint_retry=%t,last_hint=%d,last_hint_ms=%d,pending_hint=%d,parked=%t,stop_offered=%t,stopped=%t,last_pull_ms=%d,next_pull_ms=%d",
			node,
			follower.match,
			lag,
			follower.hint.inflight,
			!follower.hint.retryAt.IsZero(),
			follower.lastHintVersion,
			lastHintMS,
			follower.pendingHintVersion,
			follower.parked,
			follower.stopOfferedZero || follower.stopOfferedVersion != 0,
			follower.stoppedZero || follower.stoppedVersion != 0,
			lastPullMS,
			nextPullMS,
		))
	}
	return strings.Join(parts, ";")
}

func (rc *runtimeChannel) hasAppendWaiterState(opID ch.OpID) bool {
	if rc == nil {
		return false
	}
	if _, ok := rc.waiters[opID]; ok {
		return true
	}
	for i := range rc.appendQ.pending {
		if rc.appendQ.pending[i].opID == opID {
			return true
		}
	}
	if rc.state != nil {
		if _, ok := rc.state.PendingAppends[opID]; ok {
			return true
		}
		if rc.state.InflightAppend != nil {
			for _, waiterOpID := range rc.state.InflightAppend.WaiterOpIDs {
				if waiterOpID == opID {
					return true
				}
			}
		}
	}
	return false
}

func appendWaitResult(err error) string {
	if err != nil {
		return "err"
	}
	return "ok"
}

func (r *Reactor) observeAppendBatch(batch appendBatch, now time.Time) {
	if len(batch.requests) == 0 {
		return
	}
	wait := now.Sub(batch.requests[0].enqueuedAt)
	if wait < 0 {
		wait = 0
	}
	r.cfg.Observer.ObserveAppendBatch(len(batch.records), recordsBytes(batch.records), wait)
}

func (r *Reactor) observeMailboxDepth(priority Priority) {
	r.cfg.Observer.SetReactorMailboxDepth(r.cfg.ID, priorityName(priority), r.mailbox.Depth(priority))
}

func (r *Reactor) observeMailboxCapacity(priority Priority) {
	if r == nil || r.mailbox == nil {
		return
	}
	if observer, ok := r.cfg.Observer.(MailboxPressureObserver); ok {
		observer.SetReactorMailboxCapacity(r.cfg.ID, priorityName(priority), r.mailbox.Capacity(priority))
	}
}

func (r *Reactor) observeMailboxAdmission(priority Priority, result mailboxSubmitResult) {
	if r == nil {
		return
	}
	if observer, ok := r.cfg.Observer.(MailboxPressureObserver); ok {
		observer.ObserveReactorMailboxAdmission(r.cfg.ID, priorityName(priority), string(result))
	}
}

func (r *Reactor) observeAppendQueuePressure(rc *runtimeChannel) {
	if r == nil || rc == nil {
		return
	}
	observer, ok := r.cfg.Observer.(AppendQueuePressureObserver)
	if !ok {
		return
	}
	current := appendQueuePressureSnapshot(&rc.appendQ)
	r.applyAppendQueuePressureSnapshot(rc, current)
	observer.SetAppendQueuePressure(r.appendQueuePressureEvent())
}

func (r *Reactor) clearAppendQueuePressure(rc *runtimeChannel) {
	if r == nil || rc == nil {
		return
	}
	observer, ok := r.cfg.Observer.(AppendQueuePressureObserver)
	if !ok {
		return
	}
	r.applyAppendQueuePressureSnapshot(rc, appendQueuePressureState{})
	observer.SetAppendQueuePressure(r.appendQueuePressureEvent())
}

func (r *Reactor) applyAppendQueuePressureSnapshot(rc *runtimeChannel, current appendQueuePressureState) {
	previous := rc.appendQueuePressure
	r.appendQueuePressure.Depth += current.Depth - previous.Depth
	r.appendQueuePressure.Capacity += current.Capacity - previous.Capacity
	r.appendQueuePressure.Bytes += current.Bytes - previous.Bytes
	r.appendQueuePressure.BytesCapacity += current.BytesCapacity - previous.BytesCapacity
	rc.appendQueuePressure = current
}

func (r *Reactor) appendQueuePressureEvent() AppendQueuePressureEvent {
	if r == nil {
		return AppendQueuePressureEvent{}
	}
	return AppendQueuePressureEvent{
		ReactorID:     r.cfg.ID,
		Depth:         r.appendQueuePressure.Depth,
		Capacity:      r.appendQueuePressure.Capacity,
		Bytes:         r.appendQueuePressure.Bytes,
		BytesCapacity: r.appendQueuePressure.BytesCapacity,
	}
}

func appendQueuePressureSnapshot(q *appendQueue) appendQueuePressureState {
	if q == nil {
		return appendQueuePressureState{}
	}
	return appendQueuePressureState{
		Depth:         q.PendingRequests(),
		Capacity:      q.cfg.MaxPending,
		Bytes:         q.PendingBytes(),
		BytesCapacity: q.cfg.MaxPendingBytes,
	}
}

func (r *Reactor) observeRuntimeCount(role ch.Role, count int) {
	if observer, ok := r.cfg.Observer.(RuntimeObserver); ok {
		observer.SetChannelRuntimeCount(r.cfg.ID, role, count)
	}
}

func (r *Reactor) observeActivationRejected(reason string) {
	if r == nil {
		return
	}
	r.activationRejectedTotal++
	if observer, ok := r.cfg.Observer.(RuntimeObserver); ok {
		observer.ObserveChannelActivationRejected(reason)
	}
}

func (r *Reactor) observeFollowerParkedCount(count int) {
	if observer, ok := r.cfg.Observer.(ReplicationObserver); ok {
		observer.SetFollowerParkedCount(r.cfg.ID, count)
	}
}

func (r *Reactor) observeRecoveryProbe(result string) {
	if observer, ok := r.cfg.Observer.(ReplicationObserver); ok {
		observer.ObserveFollowerRecoveryProbe(result)
	}
}

func (r *Reactor) observePull(result string, empty bool) {
	if observer, ok := r.cfg.Observer.(ReplicationObserver); ok {
		observer.ObservePull(result, empty)
	}
}

func (r *Reactor) observeReplicationStage(stage string, result string, d time.Duration) {
	if d < 0 {
		d = 0
	}
	if observer, ok := r.cfg.Observer.(ReplicationStageObserver); ok {
		observer.ObserveReplicationStage(stage, result, d)
	}
}

func (r *Reactor) observeChannelRuntimeLoaded(key ch.ChannelKey) {
	if observer, ok := r.cfg.Observer.(LifecycleObserver); ok {
		observer.ObserveChannelRuntimeLoaded(key)
	}
}

func (r *Reactor) observeRuntimeLoad(role ch.Role) {
	if observer, ok := r.cfg.Observer.(RuntimeLifecycleMetricsObserver); ok {
		observer.ObserveRuntimeLoad(role)
	}
}

func (r *Reactor) observeChannelRuntimeEvicted(key ch.ChannelKey, role ch.Role, reason RuntimeEvictionReason) {
	if observer, ok := r.cfg.Observer.(LifecycleObserver); ok {
		observer.ObserveChannelRuntimeEvicted(key, role)
	}
	if observer, ok := r.cfg.Observer.(RuntimeLifecycleMetricsObserver); ok {
		observer.ObserveRuntimeEviction(role, reason)
	}
}

func (r *Reactor) observePullHintSent(key ch.ChannelKey, follower ch.NodeID, reason transport.PullHintReason) {
	if observer, ok := r.cfg.Observer.(LifecycleObserver); ok {
		observer.ObservePullHintSent(key, follower, reason)
	}
}

func (r *Reactor) observePullHintDropped(key ch.ChannelKey, follower ch.NodeID, err error) {
	if observer, ok := r.cfg.Observer.(LifecycleObserver); ok {
		observer.ObservePullHintDropped(key, follower, err)
	}
}

func (r *Reactor) observePullHintResult(reason transport.PullHintReason, result string, err error) {
	if observer, ok := r.cfg.Observer.(PullHintResultObserver); ok {
		observer.ObservePullHintResult(reason, result, err)
	}
}

func (r *Reactor) observePendingMetaCount() {
	if observer, ok := r.cfg.Observer.(PendingMetaObserver); ok {
		observer.SetPendingMetaCount(r.cfg.ID, r.pendingMetaCount)
	}
}

func (r *Reactor) observePendingMeta(event string, err error) {
	if observer, ok := r.cfg.Observer.(PendingMetaObserver); ok {
		observer.ObservePendingMeta(event, err)
	}
}

func (r *Reactor) observeNeedMetaPull(result string, err error) {
	if observer, ok := r.cfg.Observer.(PendingMetaObserver); ok {
		observer.ObserveNeedMetaPull(result, err)
	}
}

func (r *Reactor) observeFollowerStopped(key ch.ChannelKey, follower ch.NodeID, activityVersion uint64) {
	if observer, ok := r.cfg.Observer.(FollowerLifecycleObserver); ok {
		observer.ObserveFollowerStopped(key, follower, activityVersion)
	}
}

func (r *Reactor) observeSlowEvent(kind EventKind, d time.Duration) {
	if r == nil || r.cfg.SlowEventThreshold <= 0 || d < r.cfg.SlowEventThreshold {
		return
	}
	if observer, ok := r.cfg.Observer.(SlowPathObserver); ok {
		observer.ObserveReactorSlowEvent(r.cfg.ID, eventKindName(kind), d)
	}
}

func (r *Reactor) observeSlowDue(kind dueKind, d time.Duration) {
	if r == nil || r.cfg.SlowDueThreshold <= 0 || d < r.cfg.SlowDueThreshold {
		return
	}
	if observer, ok := r.cfg.Observer.(SlowPathObserver); ok {
		observer.ObserveReactorSlowDue(r.cfg.ID, dueKindName(kind), d)
	}
}

func (r *Reactor) observeAllMailboxDepths() {
	r.observeMailboxDepth(PriorityHigh)
	r.observeMailboxDepth(PriorityNormal)
	r.observeMailboxDepth(PriorityLow)
}

func (r *Reactor) observeAllMailboxCapacities() {
	r.observeMailboxCapacity(PriorityHigh)
	r.observeMailboxCapacity(PriorityNormal)
	r.observeMailboxCapacity(PriorityLow)
}

func priorityName(priority Priority) string {
	switch priority {
	case PriorityHigh:
		return "high"
	case PriorityLow:
		return "low"
	default:
		return "normal"
	}
}
