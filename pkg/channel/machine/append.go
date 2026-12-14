package machine

import (
	"sort"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
)

// AppendCommand asks the leader state machine to append records.
type AppendCommand struct {
	OpID       ch.OpID
	CommitMode ch.CommitMode
	Records    []ch.Record
}

// AppendStoredResult is the durable leader append completion.
type AppendStoredResult struct {
	Fence      ch.Fence
	BaseOffset uint64
	LastOffset uint64
	Outcome    ch.AppendOutcome
	Err        error
}

// QuorumCommittedResult is the complete durable quorum receipt for one
// in-flight append. Unlike AppendStoredResult, it needs no later follower ACK.
type QuorumCommittedResult struct {
	Fence ch.Fence
	First uint64
	Last  uint64
	HW    uint64
	Err   error
}

// FollowerAck reports follower replication progress to the leader.
type FollowerAck struct {
	Follower    ch.NodeID
	MatchOffset uint64
}

// ProposeAppend validates leader state and emits one durable append task.
func (s *ChannelState) ProposeAppend(cmd AppendCommand) Decision {
	return s.ProposeAppendBatch(AppendBatchCommand{
		BatchOpID: cmd.OpID,
		Waiters: []AppendBatchWaiter{{
			OpID:       cmd.OpID,
			CommitMode: cmd.CommitMode,
			Records:    cmd.Records,
		}},
	})
}

// SingleWaiterScratch holds reusable single-waiter, single-record proposal
// storage owned by one single-threaded caller (such as a channel reactor)
// across strictly serialized quorum commits.
type SingleWaiterScratch struct {
	record      [1]ch.Record
	waiter      AppendWaiter
	op          AppendOp
	storeAppend StoreAppendTask
	tasks       [1]Task
}

// Reset clears all references retained by the scratch buffer.
func (s *SingleWaiterScratch) Reset() {
	if s == nil {
		return
	}
	*s = SingleWaiterScratch{}
}

// ProposeAppendBatch validates leader state and emits one durable batch append task.
func (s *ChannelState) ProposeAppendBatch(cmd AppendBatchCommand) Decision {
	return s.ProposeAppendBatchInto(cmd, nil)
}

// ProposeAppendBatchInto validates leader state and emits one durable batch
// append task, reusing scratch when the batch has one waiter with one record
// and no prior pending append waiters remain open.
func (s *ChannelState) ProposeAppendBatchInto(cmd AppendBatchCommand, scratch *SingleWaiterScratch) Decision {
	if s.Status == ch.StatusDeleted || s.Status == ch.StatusDeleting {
		return Decision{Err: ch.ErrChannelNotFound}
	}
	if s.Role != ch.RoleLeader {
		return Decision{Err: ch.ErrNotLeader}
	}
	if !s.CommitReady {
		return Decision{Err: ch.ErrNotReady}
	}
	if s.InflightAppend != nil {
		return Decision{Err: ch.ErrNotReady}
	}
	waiters := cmd.Waiters
	recordCount := 0
	var seen map[ch.OpID]struct{}
	if len(waiters) > 8 {
		seen = make(map[ch.OpID]struct{}, len(waiters))
	}
	for i := range waiters {
		waiter := &waiters[i]
		if len(waiter.Records) == 0 {
			return Decision{Err: ch.ErrInvalidConfig}
		}
		if seen != nil {
			if _, ok := seen[waiter.OpID]; ok {
				return Decision{Err: ch.ErrInvalidConfig}
			}
			seen[waiter.OpID] = struct{}{}
		} else {
			for j := 0; j < i; j++ {
				if waiters[j].OpID == waiter.OpID {
					return Decision{Err: ch.ErrInvalidConfig}
				}
			}
		}
		if _, ok := s.PendingAppends[waiter.OpID]; ok {
			return Decision{Err: ch.ErrNotReady}
		}
		recordCount += len(waiter.Records)
	}
	if recordCount == 0 {
		return Decision{}
	}
	fence := ch.Fence{ChannelKey: s.Key, Generation: s.Generation, Epoch: s.Epoch, LeaderEpoch: s.LeaderEpoch, OpID: cmd.BatchOpID}
	if len(waiters) == 1 {
		waiter := &waiters[0]
		mode := waiter.CommitMode
		if mode == 0 {
			mode = ch.CommitModeQuorum
		}
		// Pack single-waiter records (when len==1), AppendWaiter, AppendOp,
		// StoreAppendTask, and Tasks slice into one object. Caller-owned
		// scratch is reused only when len(Records)==1 and no prior pending
		// waiters remain so cross-proposal aliasing is impossible.
		var alloc *SingleWaiterScratch
		if scratch != nil && len(waiter.Records) == 1 && len(s.PendingAppends) == 0 {
			*scratch = SingleWaiterScratch{}
			alloc = scratch
		} else {
			alloc = &SingleWaiterScratch{}
		}
		var records []ch.Record
		if len(waiter.Records) == 1 {
			rec := waiter.Records[0]
			if !waiter.PayloadsImmutable {
				rec.Payload = cloneBytes(rec.Payload)
				rec.PublicationMetadata = cloneBytes(rec.PublicationMetadata)
			}
			alloc.record[0] = rec
			records = alloc.record[:]
		} else {
			records = recordsForAppendWaiter(waiter.Records, waiter.PayloadsImmutable)
		}
		alloc.waiter = AppendWaiter{OpID: waiter.OpID, CommitMode: mode, OmitResultPayload: waiter.OmitResultPayload, Records: records}
		s.PendingAppends[waiter.OpID] = &alloc.waiter
		s.appendPendingAppendOrder(waiter.OpID)
		alloc.op.OpID = cmd.BatchOpID
		alloc.op.Records = records
		alloc.op.inlineWaiterOpID[0] = waiter.OpID
		alloc.op.WaiterOpIDs = alloc.op.inlineWaiterOpID[:1]
		alloc.op.inlineWaiterRecordCount[0] = len(records)
		alloc.op.WaiterRecordCounts = alloc.op.inlineWaiterRecordCount[:1]
		s.InflightAppend = &alloc.op
		alloc.storeAppend = StoreAppendTask{Records: records, ServerAllocatedMessageIDs: waiter.ServerAllocatedMessageIDs}
		alloc.tasks[0] = Task{Kind: TaskKindStoreAppend, Fence: fence, StoreAppend: &alloc.storeAppend}
		return Decision{Tasks: alloc.tasks[:]}
	}
	records := make([]ch.Record, 0, recordCount)
	serverAllocatedMessageIDs := true
	waiterOpIDs := make([]ch.OpID, 0, len(waiters))
	waiterRecordCounts := make([]int, 0, len(waiters))
	for i := range waiters {
		waiter := &waiters[i]
		serverAllocatedMessageIDs = serverAllocatedMessageIDs && waiter.ServerAllocatedMessageIDs
		mode := waiter.CommitMode
		if mode == 0 {
			mode = ch.CommitModeQuorum
		}
		cloned := recordsForAppendWaiter(waiter.Records, waiter.PayloadsImmutable)
		records = append(records, cloned...)
		waiterOpIDs = append(waiterOpIDs, waiter.OpID)
		waiterRecordCounts = append(waiterRecordCounts, len(cloned))
		s.PendingAppends[waiter.OpID] = &AppendWaiter{OpID: waiter.OpID, CommitMode: mode, OmitResultPayload: waiter.OmitResultPayload, Records: cloned}
		s.appendPendingAppendOrder(waiter.OpID)
	}
	s.InflightAppend = &AppendOp{OpID: cmd.BatchOpID, Records: records, WaiterOpIDs: waiterOpIDs, WaiterRecordCounts: waiterRecordCounts}
	return Decision{Tasks: []Task{{Kind: TaskKindStoreAppend, Fence: fence, StoreAppend: &StoreAppendTask{Records: records, ServerAllocatedMessageIDs: serverAllocatedMessageIDs}}}}
}

// CancelAppendWaiter removes an append waiter that the client no longer observes.
func (s *ChannelState) CancelAppendWaiter(opID ch.OpID) bool {
	if s == nil {
		return false
	}
	if _, ok := s.PendingAppends[opID]; !ok {
		return false
	}
	delete(s.PendingAppends, opID)
	s.removePendingAppendOrder([]ch.OpID{opID})
	return true
}

// AbortAppendBatchProposal clears a still-inflight batch without completing its waiters.
func (s *ChannelState) AbortAppendBatchProposal(batchOpID ch.OpID) {
	if s.InflightAppend == nil || s.InflightAppend.OpID != batchOpID {
		return
	}
	for _, opID := range s.InflightAppend.WaiterOpIDs {
		delete(s.PendingAppends, opID)
	}
	s.removePendingAppendOrder(s.InflightAppend.WaiterOpIDs)
	s.InflightAppend = nil
}

// ApplyAppendStored publishes a fenced durable append result.
func (s *ChannelState) ApplyAppendStored(res AppendStoredResult) Decision {
	if !s.matchesInflightFence(res.Fence) {
		return Decision{}
	}
	if res.Err != nil {
		return s.failInflightAppend(res.Err)
	}
	inflight := s.InflightAppend
	s.assignStoredOffsets(inflight.Records, res.BaseOffset)
	s.assignInflightRecordsToWaiters(inflight)
	s.LEO = maxUint64(s.LEO, res.LastOffset)
	if s.Role == ch.RoleLeader {
		s.Progress[s.LocalNode] = ReplicaProgress{Match: s.LEO}
		s.AdvanceHW()
	}
	s.InflightAppend = nil
	decision := s.completeAppendWaiters(inflight.WaiterOpIDs)
	decision.Signals = append(decision.Signals, Signal{Kind: SignalKindReplicate})
	return decision
}

// ApplyQuorumCommitted publishes one exact quorum-durable range and completes
// every covered waiter without entering the displaced Pull/AckOffset path.
func (s *ChannelState) ApplyQuorumCommitted(res QuorumCommittedResult) Decision {
	return s.applyQuorumCommittedInto(res, nil, false)
}

// ApplyQuorumCommittedInto behaves identically to ApplyQuorumCommitted while
// reusing repliesDst when its capacity fits the resulting replies slice and
// carrying single-record replies inline on Reply.Append to avoid per-commit
// single-element slice allocations.
func (s *ChannelState) ApplyQuorumCommittedInto(res QuorumCommittedResult, repliesDst []Reply) Decision {
	return s.applyQuorumCommittedInto(res, repliesDst, true)
}

func (s *ChannelState) applyQuorumCommittedInto(res QuorumCommittedResult, repliesDst []Reply, inlineSingle bool) Decision {
	if !s.matchesInflightFence(res.Fence) {
		return Decision{}
	}
	if res.Err != nil {
		return s.failInflightAppendInto(res.Err, repliesDst)
	}
	inflight := s.InflightAppend
	count := uint64(len(inflight.Records))
	if res.First == 0 || count == 0 || res.Last < res.First || res.Last-res.First+1 != count || res.HW != res.Last {
		return s.failInflightAppendInto(ch.ErrLogConflict, repliesDst)
	}
	s.assignStoredOffsets(inflight.Records, res.First)
	s.assignInflightRecordsToWaiters(inflight)
	s.LEO = maxUint64(s.LEO, res.Last)
	s.HW = maxUint64(s.HW, res.HW)
	progress := s.Progress[s.LocalNode]
	progress.Match = maxUint64(progress.Match, res.Last)
	s.Progress[s.LocalNode] = progress
	s.InflightAppend = nil
	return s.completeAppendWaitersInto(inflight.WaiterOpIDs, repliesDst, inlineSingle)
}

// ApplyFollowerAck updates leader-side follower match progress.
func (s *ChannelState) ApplyFollowerAck(ack FollowerAck) Decision {
	if s.Role != ch.RoleLeader || !s.IsReplica(ack.Follower) {
		return Decision{}
	}
	progress := s.Progress[ack.Follower]
	if ack.MatchOffset > progress.Match {
		progress.Match = ack.MatchOffset
		s.Progress[ack.Follower] = progress
	}
	s.AdvanceHW()
	return s.completeAppendWaiters(s.pendingAppendOrder())
}

func (s *ChannelState) matchesInflightFence(fence ch.Fence) bool {
	return fence.ChannelKey == s.Key && fence.Generation == s.Generation && fence.Epoch == s.Epoch && fence.LeaderEpoch == s.LeaderEpoch && s.InflightAppend != nil && s.InflightAppend.OpID == fence.OpID
}

func (s *ChannelState) failInflightAppend(err error) Decision {
	return s.failInflightAppendInto(err, nil)
}

func (s *ChannelState) failInflightAppendInto(err error, repliesDst []Reply) Decision {
	if s.InflightAppend == nil {
		return Decision{}
	}
	var replies []Reply
	if cap(repliesDst) >= len(s.InflightAppend.WaiterOpIDs) {
		replies = repliesDst[:0]
	} else {
		replies = make([]Reply, 0, len(s.InflightAppend.WaiterOpIDs))
	}
	var completedStack [8]ch.OpID
	var completed []ch.OpID
	if len(s.InflightAppend.WaiterOpIDs) <= len(completedStack) {
		completed = completedStack[:0]
	} else {
		completed = make([]ch.OpID, 0, len(s.InflightAppend.WaiterOpIDs))
	}
	for _, opID := range s.InflightAppend.WaiterOpIDs {
		if _, ok := s.PendingAppends[opID]; !ok {
			continue
		}
		delete(s.PendingAppends, opID)
		completed = append(completed, opID)
		replies = append(replies, Reply{Kind: ReplyKindAppend, OpID: opID, Err: err})
	}
	s.removePendingAppendOrder(completed)
	s.InflightAppend = nil
	return Decision{Replies: replies}
}

func (s *ChannelState) assignStoredOffsets(records []ch.Record, base uint64) {
	for i := range records {
		records[i].Index = base + uint64(i)
		if records[i].Epoch == 0 {
			records[i].Epoch = s.Epoch
		}
	}
}

func (s *ChannelState) assignInflightRecordsToWaiters(inflight *AppendOp) {
	if inflight == nil {
		return
	}
	next := 0
	for i, opID := range inflight.WaiterOpIDs {
		count := 0
		if i < len(inflight.WaiterRecordCounts) {
			count = inflight.WaiterRecordCounts[i]
		}
		waiter := s.PendingAppends[opID]
		if waiter == nil {
			next += count
			continue
		}
		if count == 0 {
			count = len(waiter.Records)
		}
		end := next + len(waiter.Records)
		if count > 0 {
			end = next + count
		}
		if end > len(inflight.Records) {
			end = len(inflight.Records)
		}
		source := inflight.Records[next:end]
		if len(waiter.Records) == len(source) {
			assignStoredRecordMetadata(waiter.Records, source)
		} else {
			waiter.Records = cloneRecords(source)
		}
		if len(waiter.Records) > 0 {
			waiter.Target = waiter.Records[len(waiter.Records)-1].Index
		}
		next = end
	}
}

func assignStoredRecordMetadata(target, source []ch.Record) {
	for i := range source {
		target[i].ID = source[i].ID
		target[i].Index = source[i].Index
		target[i].Epoch = source[i].Epoch
		target[i].SizeBytes = source[i].SizeBytes
	}
}

func (s *ChannelState) completeAppendWaiters(order []ch.OpID) Decision {
	return s.completeAppendWaitersInto(order, nil, false)
}

func (s *ChannelState) completeAppendWaitersInto(order []ch.OpID, repliesDst []Reply, inlineSingle bool) Decision {
	if len(s.PendingAppends) == 0 {
		return Decision{}
	}
	if len(order) == 0 {
		order = s.pendingAppendOrder()
		if len(order) == 0 {
			order = s.sortedPendingAppendOpIDs()
		}
	}
	var replies []Reply
	if cap(repliesDst) >= len(order) {
		replies = repliesDst[:0]
	} else {
		replies = make([]Reply, 0, len(order))
	}
	var completedStack [8]ch.OpID
	var completed []ch.OpID
	if len(order) <= len(completedStack) {
		completed = completedStack[:0]
	} else {
		completed = make([]ch.OpID, 0, len(order))
	}
	for _, opID := range order {
		waiter := s.PendingAppends[opID]
		if waiter == nil || waiter.Target == 0 {
			continue
		}
		if waiter.CommitMode == ch.CommitModeQuorum && s.HW < waiter.Target {
			continue
		}
		var reply Reply
		if inlineSingle && len(waiter.Records) == 1 {
			reply = Reply{
				Kind:   ReplyKindAppend,
				OpID:   opID,
				Append: appendItemForRecord(s.ID, waiter.Records[0], waiter.OmitResultPayload),
			}
		} else {
			items := appendItemsForRecords(s.ID, waiter.Records, waiter.OmitResultPayload)
			reply = Reply{Kind: ReplyKindAppend, OpID: opID, AppendItems: items}
			if len(items) > 0 {
				reply.Append = items[0]
			}
		}
		replies = append(replies, reply)
		delete(s.PendingAppends, opID)
		completed = append(completed, opID)
	}
	s.removePendingAppendOrder(completed)
	return Decision{Replies: replies}
}

func (s *ChannelState) pendingAppendOrder() []ch.OpID {
	if len(s.PendingAppendOrder) == 0 {
		return nil
	}
	order := make([]ch.OpID, len(s.PendingAppendOrder))
	copy(order, s.PendingAppendOrder)
	return order
}

func (s *ChannelState) sortedPendingAppendOpIDs() []ch.OpID {
	order := make([]ch.OpID, 0, len(s.PendingAppends))
	for opID := range s.PendingAppends {
		order = append(order, opID)
	}
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
	return order
}

func (s *ChannelState) appendPendingAppendOrder(opID ch.OpID) {
	if s.PendingAppendOrder == nil {
		s.PendingAppendOrder = s.inlinePendingAppendOrder[:0]
	}
	for _, pending := range s.PendingAppendOrder {
		if pending == opID {
			return
		}
	}
	s.PendingAppendOrder = append(s.PendingAppendOrder, opID)
}

func (s *ChannelState) removePendingAppendOrder(opIDs []ch.OpID) {
	if len(opIDs) == 0 || len(s.PendingAppendOrder) == 0 {
		return
	}
	if len(opIDs) == 1 {
		target := opIDs[0]
		kept := s.PendingAppendOrder[:0]
		for _, opID := range s.PendingAppendOrder {
			if opID == target {
				continue
			}
			kept = append(kept, opID)
		}
		s.PendingAppendOrder = kept
		return
	}
	if len(opIDs) <= 8 {
		kept := s.PendingAppendOrder[:0]
		for _, opID := range s.PendingAppendOrder {
			matched := false
			for _, target := range opIDs {
				if opID == target {
					matched = true
					break
				}
			}
			if matched {
				continue
			}
			kept = append(kept, opID)
		}
		s.PendingAppendOrder = kept
		return
	}
	remove := make(map[ch.OpID]struct{}, len(opIDs))
	for _, opID := range opIDs {
		remove[opID] = struct{}{}
	}
	kept := s.PendingAppendOrder[:0]
	for _, opID := range s.PendingAppendOrder {
		if _, ok := remove[opID]; ok {
			continue
		}
		kept = append(kept, opID)
	}
	s.PendingAppendOrder = kept
}

func appendItemForRecord(id ch.ChannelID, record ch.Record, omitPayload bool) ch.AppendBatchItemResult {
	msg := ch.Message{
		MessageID:         record.ID,
		MessageSeq:        record.Index,
		ChannelID:         id.ID,
		ChannelType:       id.Type,
		FromUID:           record.FromUID,
		ClientMsgNo:       record.ClientMsgNo,
		ServerTimestampMS: record.ServerTimestampMS,
		SyncOnce:          record.SyncOnce,
		RedDot:            record.RedDot,
		Expire:            record.Expire,
	}
	if !omitPayload {
		msg.Payload = cloneBytes(record.Payload)
		msg.PublicationMetadata = cloneBytes(record.PublicationMetadata)
	}
	return ch.AppendBatchItemResult{MessageID: record.ID, MessageSeq: record.Index, Message: msg}
}

func appendItemsForRecords(id ch.ChannelID, records []ch.Record, omitPayload bool) []ch.AppendBatchItemResult {
	items := make([]ch.AppendBatchItemResult, len(records))
	for i, record := range records {
		items[i] = appendItemForRecord(id, record, omitPayload)
	}
	return items
}

func cloneRecords(in []ch.Record) []ch.Record {
	out := make([]ch.Record, len(in))
	copy(out, in)
	for i := range out {
		out[i].Payload = cloneBytes(out[i].Payload)
		out[i].PublicationMetadata = cloneBytes(out[i].PublicationMetadata)
	}
	return out
}

func recordsForAppendWaiter(in []ch.Record, payloadsImmutable bool) []ch.Record {
	if !payloadsImmutable {
		return cloneRecords(in)
	}
	return append([]ch.Record(nil), in...)
}

func cloneBytes(in []byte) []byte {
	if len(in) == 0 {
		return nil
	}
	out := make([]byte, len(in))
	copy(out, in)
	return out
}

func maxUint64(left, right uint64) uint64 {
	if left > right {
		return left
	}
	return right
}
