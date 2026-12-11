package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
	metafsm "github.com/WuKongIM/WuKongIM/pkg/slot/fsm"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

const nodeMessageUpdateRPCServiceID = clusternet.RPCNodeMessageUpdates

var (
	nodeMessageUpdateRequestMagic  = [...]byte{'W', 'K', 'M', 'Q', '1'}
	nodeMessageUpdateResponseMagic = [...]byte{'W', 'K', 'M', 'S', '1'}
)

const (
	rpcStatusStaleRoute      = "stale_route"
	rpcStatusInvalidArgument = "invalid_argument"
	rpcStatusCorruptValue    = "corrupt_value"
	rpcStatusError           = "error"
)

const (
	nodeBatchStatusCodeOK byte = iota
	nodeBatchStatusCodeNotLeader
	nodeBatchStatusCodeNoLeader
	nodeBatchStatusCodeNoSlot
	nodeBatchStatusCodeStaleRoute
	nodeBatchStatusCodeInvalidArgument
	nodeBatchStatusCodeCorruptValue
	nodeBatchStatusCodeError
)

const (
	msgUpdateReadFlagPending byte = 1 << iota
	msgUpdateReadFlagIDs
	msgUpdateReadFlagAfter
	msgUpdateReadFlagThrough
	msgUpdateReadFlagLimit
)

const (
	msgUpdatePageFlagHead byte = 1 << iota
	msgUpdatePageFlagUpdates
	msgUpdatePageFlagNext
	msgUpdatePageFlagThrough
	msgUpdatePageFlagMore
)

type nodeMessageUpdateRPCRequest struct {
	Groups []nodeMessageUpdateSlotRequest
}

type nodeMessageUpdateSlotRequest struct {
	SlotID uint64
	Reads  []metadb.MessageUpdateRead
}

type nodeMessageUpdateRPCResponse struct {
	Groups []nodeMessageUpdateSlotReply
}

type nodeMessageUpdateSlotReply struct {
	SlotID   uint64
	Status   string
	LeaderID uint64
	Pages    []metadb.MessageUpdatePage
}

type messageUpdateSlotBatch struct {
	slotID  multiraft.SlotID
	indices []int
	reads   []metadb.MessageUpdateRead
}

type messageUpdateNodeTask struct {
	local    bool
	fallback bool
	nodeID   multiraft.NodeID
	groups   []messageUpdateSlotBatch
}

func (s *Store) handleNodeMessageUpdateReadRPC(ctx context.Context, body []byte) ([]byte, error) {
	lease, reqCtx := readpool.WithContext(ctx)
	defer lease.Release()
	req, err := decodeNodeMessageUpdateRPCRequestWithLease(body, lease)
	if err != nil {
		return nil, err
	}
	reply, err := s.readMessageUpdatesNodeLocal(reqCtx, req.Groups)
	if err != nil {
		return nil, err
	}
	return encodeNodeMessageUpdateRPCResponse(reply)
}

func (s *Store) handleNodeMessageUpdateReadRPCOwned(ctx context.Context, body []byte) (transport.EncodedRPCResponse, []byte, error) {
	lease, reqCtx := readpool.WithContext(ctx)
	defer lease.Release()
	req, err := decodeNodeMessageUpdateRPCRequestWithLease(body, lease)
	if err != nil {
		return transport.EncodedRPCResponse{}, nil, err
	}
	reply, err := s.readMessageUpdatesNodeLocal(reqCtx, req.Groups)
	if err != nil {
		return transport.EncodedRPCResponse{}, nil, err
	}
	return encodeNodeMessageUpdateRPCResponseOwned(reply)
}

func (s *Store) readMessageUpdatesNodeLocal(ctx context.Context, groups []nodeMessageUpdateSlotRequest) (nodeMessageUpdateRPCResponse, error) {
	if len(groups) == 0 || len(groups) > metadb.MaxMessageUpdatePage {
		return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
	}
	totalReads := 0
	totalTargets := 0
	var seenSlots map[uint64]struct{}
	if len(groups) > 16 {
		seenSlots = make(map[uint64]struct{}, len(groups))
	}
	for gi, g := range groups {
		if g.SlotID == 0 || len(g.Reads) == 0 {
			return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
		}
		if seenSlots != nil {
			if _, dup := seenSlots[g.SlotID]; dup {
				return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
			}
			seenSlots[g.SlotID] = struct{}{}
		} else {
			for prev := 0; prev < gi; prev++ {
				if groups[prev].SlotID == g.SlotID {
					return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
				}
			}
		}
		totalReads += len(g.Reads)
		if totalReads > metadb.MaxMessageUpdatePage {
			return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
		}
		for _, q := range g.Reads {
			if q.ChannelID == "" {
				return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
			}
			totalTargets += max(1, max(len(q.IDs), q.Limit))
			if totalTargets > metadb.MaxMessageUpdatePage {
				return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
			}
		}
	}

	lease := readpool.FromContext(ctx)
	out := nodeMessageUpdateRPCResponse{
		Groups: msgUpdateSlotReplySlicePool.MakeLen(lease, len(groups)),
	}
	eligible := msgUpdateSlotCheckSlicePool.MakeCap(lease, len(groups))
	for gi, g := range groups {
		slot := multiraft.SlotID(g.SlotID)
		out.Groups[gi].SlotID = g.SlotID

		staleMapping := false
		for _, q := range g.Reads {
			if s.cluster.SlotForKey(q.ChannelID) != slot {
				staleMapping = true
				break
			}
		}
		if staleMapping {
			out.Groups[gi].Status = rpcStatusStaleRoute
			continue
		}
		revision := s.cluster.HashSlotTableVersion()
		leader, err := s.cluster.LeaderOf(slot)
		if err != nil {
			if isSlotNotFound(err) {
				out.Groups[gi].Status = rpcStatusNoSlot
			} else {
				out.Groups[gi].Status = rpcStatusNoLeader
			}
			continue
		}
		if !s.cluster.IsLocal(leader) {
			out.Groups[gi].Status = rpcStatusNotLeader
			out.Groups[gi].LeaderID = uint64(leader)
			continue
		}
		eligible = append(eligible, messageUpdateSlotCheck{
			groupIndex: gi,
			slot:       slot,
			leader:     leader,
			revision:   revision,
		})
	}
	if len(eligible) == 0 {
		return out, nil
	}

	s.executeMessageUpdateSlotBarriers(ctx, groups, eligible)

	flatReads := msgUpdateReadSlicePool.MakeCap(lease, totalReads)
	flatHashSlots := slotUint16SlicePool.MakeCap(lease, totalReads)
	type readySlice struct {
		checkIndex int
		start      int
		count      int
	}
	var readySlicesBuf [32]readySlice
	readySlices := readySlicesBuf[:0]
	if len(eligible) > len(readySlicesBuf) {
		readySlices = make([]readySlice, 0, len(eligible))
	}

	for i := range eligible {
		item := &eligible[i]
		gi := item.groupIndex
		if item.barrierErr != nil {
			if err := ctx.Err(); err != nil {
				return nodeMessageUpdateRPCResponse{}, err
			}
			switch {
			case isReadStaleRoute(item.barrierErr):
				out.Groups[gi].Status = rpcStatusStaleRoute
			case isSlotNotFound(item.barrierErr):
				out.Groups[gi].Status = rpcStatusNoSlot
			case isNotLeader(item.barrierErr) || isNoLeader(item.barrierErr):
				leader, lErr := s.cluster.LeaderOf(item.slot)
				if lErr == nil && leader != 0 && !s.cluster.IsLocal(leader) {
					out.Groups[gi].Status = rpcStatusNotLeader
					out.Groups[gi].LeaderID = uint64(leader)
				} else {
					out.Groups[gi].Status = rpcStatusNoLeader
				}
			default:
				return nodeMessageUpdateRPCResponse{}, item.barrierErr
			}
			continue
		}
		g := groups[gi]
		start := len(flatReads)
		mappingOK := true
		for _, q := range g.Reads {
			if s.cluster.SlotForKey(q.ChannelID) != item.slot {
				mappingOK = false
				break
			}
		}
		if !mappingOK {
			out.Groups[gi].Status = rpcStatusStaleRoute
			continue
		}
		for _, q := range g.Reads {
			flatReads = append(flatReads, q)
			flatHashSlots = append(flatHashSlots, hashSlotForKey(s.cluster, q.ChannelID))
		}
		readySlices = append(readySlices, readySlice{
			checkIndex: i,
			start:      start,
			count:      len(g.Reads),
		})
	}
	if len(readySlices) == 0 {
		return out, nil
	}

	// Share one pinned Pebble snapshot across all barrier-passed local Slots in
	// this node batch, eliminating redundant per-Slot snapshot bookkeeping.
	storageStart := s.startMessageUpdateStage()
	flatPages := msgUpdatePageSlicePool.MakeLen(readpool.FromContext(ctx), len(flatReads))
	err := s.db.ReadMessageUpdatesBatchInto(ctx, flatHashSlots, flatReads, flatPages)
	if err != nil {
		s.finishMessageUpdateStage("storage", storageStart, err)
		if errors.Is(err, metadb.ErrInvalidArgument) {
			for _, rs := range readySlices {
				gi := eligible[rs.checkIndex].groupIndex
				out.Groups[gi].Status = rpcStatusInvalidArgument
			}
			return out, nil
		}
		return nodeMessageUpdateRPCResponse{}, err
	}

	var storageErr error
	for _, rs := range readySlices {
		item := &eligible[rs.checkIndex]
		gi := item.groupIndex
		g := groups[gi]
		now, lErr := s.cluster.LeaderOf(item.slot)
		valid := lErr == nil && now == item.leader && s.cluster.IsLocal(now) && item.revision == s.cluster.HashSlotTableVersion()
		if valid {
			for _, q := range g.Reads {
				if s.cluster.SlotForKey(q.ChannelID) != item.slot {
					valid = false
					break
				}
			}
		}
		if !valid {
			out.Groups[gi].Status = rpcStatusStaleRoute
			if storageErr == nil {
				storageErr = ErrReadStaleRoute
			}
			continue
		}
		out.Groups[gi].Status = rpcStatusOK
		out.Groups[gi].Pages = flatPages[rs.start : rs.start+rs.count]
	}
	s.finishMessageUpdateStage("storage", storageStart, storageErr)
	return out, nil
}

type messageUpdateSlotCheck struct {
	groupIndex int
	slot       multiraft.SlotID
	leader     multiraft.NodeID
	revision   uint64
	barrierErr error
	ready      bool
}

func (s *Store) runMessageUpdateSingleBarrier(ctx context.Context, item *messageUpdateSlotCheck, firstChannelID string) {
	barrierStart := s.startMessageUpdateStage()
	var err error
	if reader, ok := s.cluster.(interface {
		ReadSlotBarrier(context.Context, multiraft.SlotID) error
	}); ok {
		err = reader.ReadSlotBarrier(ctx, item.slot)
	} else {
		hs := hashSlotForKey(s.cluster, firstChannelID)
		err = proposeLocalWithHashSlot(ctx, s.cluster, item.slot, hs, metafsm.EncodeNoopCommand())
	}
	s.finishMessageUpdateStage("barrier", barrierStart, err)
	item.barrierErr = err
	item.ready = err == nil
}

func (s *Store) executeMessageUpdateSlotBarriers(ctx context.Context, groups []nodeMessageUpdateSlotRequest, eligible []messageUpdateSlotCheck) {
	if len(eligible) == 1 {
		item := &eligible[0]
		s.runMessageUpdateSingleBarrier(ctx, item, groups[item.groupIndex].Reads[0].ChannelID)
		return
	}
	if batchReader, ok := s.cluster.(interface {
		ReadSlotBarriers(context.Context, []multiraft.SlotID) []error
	}); ok {
		// Batch all eligible local Slots in one runtime call so outbound Raft
		// ReadIndex heartbeats coalesce into one frame per follower peer without
		// spawning per-Slot worker goroutines.
		slots := slotIDSlicePool.MakeLen(readpool.FromContext(ctx), len(eligible))
		for i := range eligible {
			slots[i] = eligible[i].slot
		}
		barrierStart := s.startMessageUpdateStage()
		errs := batchReader.ReadSlotBarriers(ctx, slots)
		for i := range eligible {
			var err error
			if i < len(errs) {
				err = errs[i]
			} else {
				err = ErrReadStaleRoute
			}
			s.finishMessageUpdateStage("barrier", barrierStart, err)
			eligible[i].barrierErr = err
			eligible[i].ready = err == nil
		}
		return
	}
	runMessageUpdateWorkers(len(eligible), func(idx int) {
		item := &eligible[idx]
		s.runMessageUpdateSingleBarrier(ctx, item, groups[item.groupIndex].Reads[0].ChannelID)
	})
}

func (s *Store) executeMessageUpdateBatchBarriers(ctx context.Context, groups []messageUpdateSlotBatch, eligible []messageUpdateSlotCheck) {
	if len(eligible) == 1 {
		item := &eligible[0]
		s.runMessageUpdateSingleBarrier(ctx, item, groups[item.groupIndex].reads[0].ChannelID)
		return
	}
	if batchReader, ok := s.cluster.(interface {
		ReadSlotBarriers(context.Context, []multiraft.SlotID) []error
	}); ok {
		var slotsBuf [32]multiraft.SlotID
		var slots []multiraft.SlotID
		if len(eligible) <= len(slotsBuf) {
			slots = slotsBuf[:len(eligible)]
		} else {
			slots = make([]multiraft.SlotID, len(eligible))
		}
		for i := range eligible {
			slots[i] = eligible[i].slot
		}
		barrierStart := s.startMessageUpdateStage()
		errs := batchReader.ReadSlotBarriers(ctx, slots)
		for i := range eligible {
			var err error
			if i < len(errs) {
				err = errs[i]
			} else {
				err = ErrReadStaleRoute
			}
			s.finishMessageUpdateStage("barrier", barrierStart, err)
			eligible[i].barrierErr = err
			eligible[i].ready = err == nil
		}
		return
	}
	runMessageUpdateWorkers(len(eligible), func(idx int) {
		item := &eligible[idx]
		s.runMessageUpdateSingleBarrier(ctx, item, groups[item.groupIndex].reads[0].ChannelID)
	})
}

func runMessageUpdateWorkers(count int, run func(int)) {
	workers := min(messageUpdateReadWorkers, count)
	if workers <= 1 {
		for i := 0; i < count; i++ {
			run(i)
		}
		return
	}
	jobs := make(chan int, count)
	for i := 0; i < count; i++ {
		jobs <- i
	}
	close(jobs)
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskSlotMessageUpdateRead, func() {
			defer wg.Done()
			for idx := range jobs {
				run(idx)
			}
		})
	}
	wg.Wait()
}

func (s *Store) readMessageUpdatesBatchNodeGrouped(ctx context.Context, reads []metadb.MessageUpdateRead) ([]metadb.MessageUpdatePage, error) {
	if len(reads) > metadb.MaxMessageUpdatePage {
		return nil, metadb.ErrInvalidArgument
	}
	lease := readpool.FromContext(ctx)
	out := msgUpdatePageSlicePool.MakeLen(lease, len(reads))
	if len(reads) == 0 {
		return out, nil
	}
	// Single-channel fast path (all /channel/messagesync history reads): skips
	// multi-slot bucketing, flatIndices/flatReads copies, and task grouping.
	if len(reads) == 1 {
		q := reads[0]
		if max(1, max(len(q.IDs), q.Limit)) > metadb.MaxMessageUpdatePage {
			return nil, metadb.ErrInvalidArgument
		}
		slot := s.cluster.SlotForKey(q.ChannelID)
		if leader, err := s.cluster.LeaderOf(slot); err == nil && s.cluster.IsLocal(leader) {
			idx := [1]int{0}
			grp := [1]messageUpdateSlotBatch{{slotID: slot, indices: idx[:], reads: reads}}
			if err := s.readMessageUpdatesLocalDirect(ctx, grp[:], out); err != nil {
				return nil, err
			}
			return out, nil
		}
	}

	// Two-pass flat grouping keeps slot bucketing on stack and packs per-Slot
	// read slices into a single contiguous allocation while preserving sorted-Slot order.
	var (
		slotOfStack     [metadb.MaxMessageUpdatePage]multiraft.SlotID
		slotIDsStack    [32]multiraft.SlotID
		slotCountsStack [32]int
		slotOf          = slotOfStack[:len(reads)]
		slotIDs         = slotIDsStack[:0]
		slotCounts      = slotCountsStack[:0]
		slotPos         map[multiraft.SlotID]int
	)
	totalTargets := 0
	for i, q := range reads {
		totalTargets += max(1, max(len(q.IDs), q.Limit))
		if totalTargets > metadb.MaxMessageUpdatePage {
			return nil, metadb.ErrInvalidArgument
		}
		slot := s.cluster.SlotForKey(q.ChannelID)
		slotOf[i] = slot
		pos := -1
		if slotPos != nil {
			if existing, ok := slotPos[slot]; ok {
				pos = existing
			}
		} else {
			for k, id := range slotIDs {
				if id == slot {
					pos = k
					break
				}
			}
		}
		if pos < 0 {
			pos = len(slotIDs)
			slotIDs = append(slotIDs, slot)
			slotCounts = append(slotCounts, 0)
			if slotPos != nil {
				slotPos[slot] = pos
			} else if len(slotIDs) > len(slotIDsStack) {
				slotPos = make(map[multiraft.SlotID]int, len(slotIDs)*2)
				for k, id := range slotIDs {
					slotPos[id] = k
				}
			}
		}
		slotCounts[pos]++
	}

	// Sort slot buckets deterministically by SlotID.
	type slotBucket struct {
		slotID multiraft.SlotID
		count  int
	}
	var bucketsBuf [32]slotBucket
	buckets := bucketsBuf[:0]
	for i, id := range slotIDs {
		buckets = append(buckets, slotBucket{slotID: id, count: slotCounts[i]})
	}
	for i := 1; i < len(buckets); i++ {
		cur := buckets[i]
		j := i - 1
		for j >= 0 && buckets[j].slotID > cur.slotID {
			buckets[j+1] = buckets[j]
			j--
		}
		buckets[j+1] = cur
	}
	if slotPos != nil {
		for i, b := range buckets {
			slotPos[b.slotID] = i
		}
	}

	var (
		offsetsStack  [32]int
		writePosStack [32]int
		offsets       []int
		writePos      []int
	)
	if len(buckets) <= len(offsetsStack) {
		offsets = offsetsStack[:len(buckets)]
		writePos = writePosStack[:len(buckets)]
	} else {
		offsets = make([]int, len(buckets))
		writePos = make([]int, len(buckets))
	}
	cursor := 0
	for i, b := range buckets {
		offsets[i] = cursor
		cursor += b.count
	}
	copy(writePos, offsets)

	flatIndices := slotIntSlicePool.MakeLen(lease, len(reads))
	flatReads := msgUpdateReadSlicePool.MakeLen(lease, len(reads))
	for i, slot := range slotOf {
		var pos int
		if slotPos != nil {
			pos = slotPos[slot]
		} else {
			for k, b := range buckets {
				if b.slotID == slot {
					pos = k
					break
				}
			}
		}
		w := writePos[pos]
		flatIndices[w] = i
		flatReads[w] = reads[i]
		writePos[pos] = w + 1
	}

	const (
		msgUpdateGroupFallback uint8 = iota
		msgUpdateGroupLocal
		msgUpdateGroupRemote
	)
	var (
		groupKindStack   [32]uint8
		groupLeaderStack [32]multiraft.NodeID
		groupKind        []uint8
		groupLeader      []multiraft.NodeID
	)
	if len(buckets) <= len(groupKindStack) {
		groupKind = groupKindStack[:len(buckets)]
		groupLeader = groupLeaderStack[:len(buckets)]
	} else {
		groupKind = make([]uint8, len(buckets))
		groupLeader = make([]multiraft.NodeID, len(buckets))
	}

	type remoteUpdateBucket struct {
		nodeID   multiraft.NodeID
		count    int
		offset   int
		writePos int
	}
	var (
		remoteBucketsBuf [8]remoteUpdateBucket
		remoteBuckets    = remoteBucketsBuf[:0]
		localCount       int
		fallbackCount    int
	)
	for i, b := range buckets {
		leader, err := s.cluster.LeaderOf(b.slotID)
		switch {
		case err == nil && s.cluster.IsLocal(leader):
			groupKind[i] = msgUpdateGroupLocal
			localCount++
		case err == nil && leader != 0:
			groupKind[i] = msgUpdateGroupRemote
			groupLeader[i] = leader
			found := -1
			for bi := range remoteBuckets {
				if remoteBuckets[bi].nodeID == leader {
					found = bi
					break
				}
			}
			if found < 0 {
				remoteBuckets = append(remoteBuckets, remoteUpdateBucket{nodeID: leader, count: 1})
			} else {
				remoteBuckets[found].count++
			}
		default:
			groupKind[i] = msgUpdateGroupFallback
			fallbackCount++
		}
	}

	for i := 1; i < len(remoteBuckets); i++ {
		cur := remoteBuckets[i]
		j := i - 1
		for j >= 0 && remoteBuckets[j].nodeID > cur.nodeID {
			remoteBuckets[j+1] = remoteBuckets[j]
			j--
		}
		remoteBuckets[j+1] = cur
	}

	allGroups := msgUpdateSlotBatchPool.MakeLen(lease, len(buckets))
	localCursor := 0
	groupCursor := localCount
	for bi := range remoteBuckets {
		remoteBuckets[bi].offset = groupCursor
		remoteBuckets[bi].writePos = groupCursor
		groupCursor += remoteBuckets[bi].count
	}
	fallbackBase := groupCursor
	fallbackCursor := fallbackBase

	for i, b := range buckets {
		start := offsets[i]
		end := start + b.count
		batch := messageUpdateSlotBatch{
			slotID:  b.slotID,
			indices: flatIndices[start:end],
			reads:   flatReads[start:end],
		}
		switch groupKind[i] {
		case msgUpdateGroupLocal:
			allGroups[localCursor] = batch
			localCursor++
		case msgUpdateGroupRemote:
			leader := groupLeader[i]
			for bi := range remoteBuckets {
				if remoteBuckets[bi].nodeID == leader {
					w := remoteBuckets[bi].writePos
					allGroups[w] = batch
					remoteBuckets[bi].writePos = w + 1
					break
				}
			}
		default:
			allGroups[fallbackCursor] = batch
			fallbackCursor++
		}
	}

	taskCount := len(remoteBuckets) + fallbackCount
	if localCount > 0 {
		taskCount++
	}
	var tasksBuf [8]messageUpdateNodeTask
	tasks := tasksBuf[:0]
	if taskCount > len(tasksBuf) {
		tasks = make([]messageUpdateNodeTask, 0, taskCount)
	}
	if localCount > 0 {
		tasks = append(tasks, messageUpdateNodeTask{local: true, groups: allGroups[:localCount]})
	}
	for _, bucket := range remoteBuckets {
		tasks = append(tasks, messageUpdateNodeTask{
			nodeID: bucket.nodeID,
			groups: allGroups[bucket.offset : bucket.offset+bucket.count],
		})
	}
	for fi := 0; fi < fallbackCount; fi++ {
		idx := fallbackBase + fi
		tasks = append(tasks, messageUpdateNodeTask{fallback: true, groups: allGroups[idx : idx+1]})
	}

	// Fast path: when all slots are locally owned (single-node or single-leader),
	// bypass task closures, intermediate node RPC request/reply structs, and
	// per-task synchronization while preserving full barriers, revalidation, and fallbacks.
	if len(tasks) == 1 && tasks[0].local {
		if err := s.readMessageUpdatesLocalDirect(ctx, tasks[0].groups, out); err != nil {
			return nil, err
		}
		return out, nil
	}
	return s.executeMessageUpdateNodeTasks(ctx, tasks, out)
}

// readMessageUpdatesLocalDirect executes local Slot barriers and one pinned
// ReadMessageUpdatesBatchInto directly into caller output slots without
// allocating intermediate RPC request/reply envelopes or task closures.
func (s *Store) readMessageUpdatesLocalDirect(
	ctx context.Context,
	groups []messageUpdateSlotBatch,
	out []metadb.MessageUpdatePage,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var (
		eligibleBuf [32]messageUpdateSlotCheck
		eligible    []messageUpdateSlotCheck
		fallbackBuf [32]struct {
			groupIdx int
			hint     multiraft.NodeID
		}
		fallbacks = fallbackBuf[:0]
	)
	if len(groups) <= len(eligibleBuf) {
		eligible = eligibleBuf[:0]
	} else {
		eligible = make([]messageUpdateSlotCheck, 0, len(groups))
	}
	totalReads := 0
	for gi, g := range groups {
		totalReads += len(g.reads)
		for _, q := range g.reads {
			if s.cluster.SlotForKey(q.ChannelID) != g.slotID {
				return ErrReadStaleRoute
			}
		}
		revision := s.cluster.HashSlotTableVersion()
		leader, err := s.cluster.LeaderOf(g.slotID)
		if err != nil {
			fallbacks = append(fallbacks, struct {
				groupIdx int
				hint     multiraft.NodeID
			}{groupIdx: gi})
			continue
		}
		if !s.cluster.IsLocal(leader) {
			fallbacks = append(fallbacks, struct {
				groupIdx int
				hint     multiraft.NodeID
			}{groupIdx: gi, hint: leader})
			continue
		}
		eligible = append(eligible, messageUpdateSlotCheck{
			groupIndex: gi,
			slot:       g.slotID,
			leader:     leader,
			revision:   revision,
		})
	}

	retainedBytes := 0
	if len(eligible) > 0 {
		s.executeMessageUpdateBatchBarriers(ctx, groups, eligible)

		lease := readpool.FromContext(ctx)
		var (
			flatHashSlotsBuf [64]uint16
			flatHashSlots    []uint16
		)
		flatReads := msgUpdateReadSlicePool.MakeCap(lease, totalReads)
		if totalReads <= len(flatHashSlotsBuf) {
			flatHashSlots = flatHashSlotsBuf[:0]
		} else {
			flatHashSlots = make([]uint16, 0, totalReads)
		}
		type readySlice struct {
			checkIndex int
			start      int
			count      int
		}
		var (
			readyBuf    [32]readySlice
			readySlices []readySlice
		)
		if len(eligible) <= len(readyBuf) {
			readySlices = readyBuf[:0]
		} else {
			readySlices = make([]readySlice, 0, len(eligible))
		}

		for i := range eligible {
			item := &eligible[i]
			gi := item.groupIndex
			if !item.ready {
				switch {
				case errors.Is(item.barrierErr, multiraft.ErrSlotNotFound):
					fallbacks = append(fallbacks, struct {
						groupIdx int
						hint     multiraft.NodeID
					}{groupIdx: gi})
				case errors.Is(item.barrierErr, multiraft.ErrNotLeader):
					var hint multiraft.NodeID
					if cur, lErr := s.cluster.LeaderOf(item.slot); lErr == nil && cur != 0 && !s.cluster.IsLocal(cur) {
						hint = cur
					}
					fallbacks = append(fallbacks, struct {
						groupIdx int
						hint     multiraft.NodeID
					}{groupIdx: gi, hint: hint})
				case errors.Is(item.barrierErr, context.Canceled), errors.Is(item.barrierErr, context.DeadlineExceeded):
					return item.barrierErr
				default:
					return item.barrierErr
				}
				continue
			}
			g := groups[gi]
			for _, q := range g.reads {
				if s.cluster.SlotForKey(q.ChannelID) != item.slot {
					return ErrReadStaleRoute
				}
			}
			start := len(flatReads)
			for _, q := range g.reads {
				flatReads = append(flatReads, q)
				flatHashSlots = append(flatHashSlots, hashSlotForKey(s.cluster, q.ChannelID))
			}
			readySlices = append(readySlices, readySlice{checkIndex: i, start: start, count: len(g.reads)})
		}

		if len(readySlices) > 0 {
			flatPages := msgUpdatePageSlicePool.MakeLen(lease, len(flatReads))
			storageStart := s.startMessageUpdateStage()
			err := s.db.ReadMessageUpdatesBatchInto(ctx, flatHashSlots, flatReads, flatPages)
			if err != nil {
				s.finishMessageUpdateStage("storage", storageStart, err)
				return err
			}
			for _, rs := range readySlices {
				item := &eligible[rs.checkIndex]
				gi := item.groupIndex
				g := groups[gi]
				now, lErr := s.cluster.LeaderOf(item.slot)
				valid := lErr == nil && now == item.leader && s.cluster.IsLocal(now) && item.revision == s.cluster.HashSlotTableVersion()
				if valid {
					for _, q := range g.reads {
						if s.cluster.SlotForKey(q.ChannelID) != item.slot {
							valid = false
							break
						}
					}
				}
				if !valid {
					s.finishMessageUpdateStage("storage", storageStart, ErrReadStaleRoute)
					return ErrReadStaleRoute
				}
				pages := flatPages[rs.start : rs.start+rs.count]
				size := messageUpdatePagesRetainedBytes(pages)
				if retainedBytes+size > metadb.MaxMessageUpdatePageBytes {
					s.finishMessageUpdateStage("storage", storageStart, nil)
					return metadb.ErrInvalidArgument
				}
				retainedBytes += size
				for j, idx := range g.indices {
					out[idx] = pages[j]
				}
			}
			s.finishMessageUpdateStage("storage", storageStart, nil)
		}
	}

	for _, fb := range fallbacks {
		g := groups[fb.groupIdx]
		pages, fbErr := s.readMessageUpdatesSlotFallback(ctx, g.slotID, g.reads, fb.hint, 0)
		if fbErr != nil {
			return fbErr
		}
		if len(pages) != len(g.reads) {
			return metadb.ErrStaleMeta
		}
		size := messageUpdatePagesRetainedBytes(pages)
		if retainedBytes+size > metadb.MaxMessageUpdatePageBytes {
			return metadb.ErrInvalidArgument
		}
		retainedBytes += size
		for j, idx := range g.indices {
			out[idx] = pages[j]
		}
	}
	return ctx.Err()
}

func (s *Store) executeMessageUpdateNodeTasks(
	ctx context.Context,
	tasks []messageUpdateNodeTask,
	out []metadb.MessageUpdatePage,
) ([]metadb.MessageUpdatePage, error) {
	concurrentTasks := len(tasks) > 1
	cancel := func() {}
	if concurrentTasks {
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
	}

	var retainedMu sync.Mutex
	retainedBytes := 0
	budgetExceeded := false
	var (
		errsBuf [8]error
		errs    []error
	)
	if len(tasks) <= len(errsBuf) {
		errs = errsBuf[:len(tasks)]
	} else {
		errs = make([]error, len(tasks))
	}

	applyPages := func(indices []int, pages []metadb.MessageUpdatePage) bool {
		size := messageUpdatePagesRetainedBytes(pages)
		if concurrentTasks {
			retainedMu.Lock()
			defer retainedMu.Unlock()
		}
		if retainedBytes+size > metadb.MaxMessageUpdatePageBytes {
			budgetExceeded = true
			cancel()
			return false
		}
		if !budgetExceeded {
			retainedBytes += size
			for j, idx := range indices {
				out[idx] = pages[j]
			}
		}
		return true
	}
	markBudgetExceeded := func() {
		if concurrentTasks {
			retainedMu.Lock()
			budgetExceeded = true
			cancel()
			retainedMu.Unlock()
			return
		}
		budgetExceeded = true
	}

	runTask := func(taskIdx int) {
		task := tasks[taskIdx]
		if err := ctx.Err(); err != nil {
			errs[taskIdx] = err
			return
		}
		if task.fallback {
			g := task.groups[0]
			pages, err := s.readMessageUpdatesSlotFallback(ctx, g.slotID, g.reads, 0, 0)
			if err != nil {
				if errors.Is(err, metadb.ErrInvalidArgument) {
					markBudgetExceeded()
					return
				}
				errs[taskIdx] = err
				return
			}
			applyPages(g.indices, pages)
			return
		}

		reqGroups := msgUpdateSlotReqSlicePool.MakeLen(readpool.FromContext(ctx), len(task.groups))
		for i, g := range task.groups {
			reqGroups[i] = nodeMessageUpdateSlotRequest{SlotID: uint64(g.slotID), Reads: g.reads}
		}

		var reply nodeMessageUpdateRPCResponse
		var err error
		if task.local {
			reply, err = s.readMessageUpdatesNodeLocal(ctx, reqGroups)
		} else {
			reply, err = s.callNodeMessageUpdateRPC(ctx, task.nodeID, task.groups[0].slotID, reqGroups)
			if err != nil && isRPCServiceNotFound(err) {
				// Rolling-upgrade fallback: peer does not yet register RPCNodeMessageUpdates.
				for _, g := range task.groups {
					pages, legacyErr := s.readMessageUpdatesSlotLegacy(ctx, g.slotID, g.reads)
					if legacyErr != nil {
						if errors.Is(legacyErr, metadb.ErrInvalidArgument) {
							markBudgetExceeded()
							return
						}
						errs[taskIdx] = legacyErr
						return
					}
					if !applyPages(g.indices, pages) {
						return
					}
				}
				return
			}
			if err != nil && !isReadStaleRoute(err) && !errors.Is(err, metadb.ErrInvalidArgument) && ctx.Err() == nil {
				// Target node may have failed or become unreachable; fall back per Slot
				// so other replicas in PeersForSlot can be probed.
				for _, g := range task.groups {
					pages, fbErr := s.readMessageUpdatesSlotFallback(ctx, g.slotID, g.reads, 0, task.nodeID)
					if fbErr != nil {
						if errors.Is(fbErr, metadb.ErrInvalidArgument) {
							markBudgetExceeded()
							return
						}
						errs[taskIdx] = fbErr
						return
					}
					if !applyPages(g.indices, pages) {
						return
					}
				}
				return
			}
		}
		if err != nil {
			if isReadStaleRoute(err) {
				errs[taskIdx] = ErrReadStaleRoute
				return
			}
			if errors.Is(err, metadb.ErrInvalidArgument) {
				markBudgetExceeded()
				return
			}
			errs[taskIdx] = err
			return
		}
		if len(reply.Groups) != len(task.groups) {
			errs[taskIdx] = metadb.ErrStaleMeta
			return
		}

		for i, groupReply := range reply.Groups {
			g := task.groups[i]
			if groupReply.SlotID != uint64(g.slotID) {
				errs[taskIdx] = metadb.ErrStaleMeta
				return
			}
			switch groupReply.Status {
			case rpcStatusOK:
				if len(groupReply.Pages) != len(g.reads) {
					errs[taskIdx] = metadb.ErrStaleMeta
					return
				}
				if !applyPages(g.indices, groupReply.Pages) {
					return
				}
			case rpcStatusInvalidArgument:
				markBudgetExceeded()
				return
			case rpcStatusStaleRoute:
				errs[taskIdx] = ErrReadStaleRoute
				return
			case rpcStatusNotLeader, rpcStatusNoLeader, rpcStatusNoSlot:
				hint := multiraft.NodeID(groupReply.LeaderID)
				pages, fbErr := s.readMessageUpdatesSlotFallback(ctx, g.slotID, g.reads, hint, task.nodeID)
				if fbErr != nil {
					if errors.Is(fbErr, metadb.ErrInvalidArgument) {
						markBudgetExceeded()
						return
					}
					errs[taskIdx] = fbErr
					return
				}
				if !applyPages(g.indices, pages) {
					return
				}
			default:
				errs[taskIdx] = metadb.ErrStaleMeta
				return
			}
		}
	}

	if len(tasks) == 1 {
		runTask(0)
	} else {
		jobs := make(chan int)
		var wg sync.WaitGroup
		for worker := 0; worker < min(messageUpdateReadWorkers, len(tasks)); worker++ {
			wg.Add(1)
			goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskSlotMessageUpdateRead, func() {
				defer wg.Done()
				for taskIdx := range jobs {
					runTask(taskIdx)
				}
			})
		}
	schedule:
		for i := range tasks {
			select {
			case jobs <- i:
			case <-ctx.Done():
				break schedule
			}
		}
		close(jobs)
		wg.Wait()
	}

	if budgetExceeded {
		return nil, metadb.ErrInvalidArgument
	}
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) callNodeMessageUpdateRPC(
	ctx context.Context,
	nodeID multiraft.NodeID,
	routeSlot multiraft.SlotID,
	groups []nodeMessageUpdateSlotRequest,
) (nodeMessageUpdateRPCResponse, error) {
	reqBuf, err := encodeNodeMessageUpdateRPCRequestOwned(nodeMessageUpdateRPCRequest{Groups: groups})
	if err != nil {
		return nodeMessageUpdateRPCResponse{}, err
	}
	respBuf, err := callSlotRPCServiceOwnedBuffer(ctx, s.cluster, nodeID, routeSlot, nodeMessageUpdateRPCServiceID, reqBuf)
	if err != nil {
		return nodeMessageUpdateRPCResponse{}, err
	}
	defer respBuf.Release()
	return decodeNodeMessageUpdateRPCResponseWithHintsLease(respBuf.Bytes(), groups, readpool.FromContext(ctx))
}

func (s *Store) readMessageUpdatesSlotLegacy(ctx context.Context, slot multiraft.SlotID, reads []metadb.MessageUpdateRead) ([]metadb.MessageUpdatePage, error) {
	req := messageUpdateReadRPC{Format: 1, SlotID: uint64(slot), Reads: reads}
	if s.shouldServeSlotLocally(slot) {
		reply, err := s.readMessageUpdatesLocal(ctx, req)
		if err != nil {
			return nil, err
		}
		if reply.Status != rpcStatusOK || len(reply.Pages) != len(reads) {
			return nil, metadb.ErrStaleMeta
		}
		return reply.Pages, nil
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	reply, err := callAuthoritativeRPC(ctx, s, slot, messageUpdateRPCServiceID, body, decodeMessageUpdateReply)
	if err != nil {
		return nil, err
	}
	if reply.Status != rpcStatusOK || len(reply.Pages) != len(reads) {
		return nil, metadb.ErrStaleMeta
	}
	return reply.Pages, nil
}

// readMessageUpdatesSlotFallback reroutes one Slot whose initial leader missed
// or rejected ownership, preferring a hinted leader before legacy peer probing.
func (s *Store) readMessageUpdatesSlotFallback(
	ctx context.Context,
	slot multiraft.SlotID,
	reads []metadb.MessageUpdateRead,
	hintLeader multiraft.NodeID,
	avoidNode multiraft.NodeID,
) ([]metadb.MessageUpdatePage, error) {
	if hintLeader != 0 && hintLeader != avoidNode {
		if s.cluster.IsLocal(hintLeader) {
			reply, err := s.readMessageUpdatesLocal(ctx, messageUpdateReadRPC{Format: 1, SlotID: uint64(slot), Reads: reads})
			if err != nil {
				return nil, err
			}
			if reply.Status == rpcStatusOK && len(reply.Pages) == len(reads) {
				return reply.Pages, nil
			}
		} else {
			reply, err := s.callNodeMessageUpdateRPC(ctx, hintLeader, slot, []nodeMessageUpdateSlotRequest{{SlotID: uint64(slot), Reads: reads}})
			if err == nil && len(reply.Groups) == 1 && reply.Groups[0].SlotID == uint64(slot) {
				switch reply.Groups[0].Status {
				case rpcStatusOK:
					if len(reply.Groups[0].Pages) == len(reads) {
						return reply.Groups[0].Pages, nil
					}
				case rpcStatusStaleRoute:
					return nil, ErrReadStaleRoute
				case rpcStatusInvalidArgument:
					return nil, metadb.ErrInvalidArgument
				}
			} else if isReadStaleRoute(err) {
				return nil, ErrReadStaleRoute
			} else if errors.Is(err, metadb.ErrInvalidArgument) {
				return nil, metadb.ErrInvalidArgument
			}
		}
	}
	return s.readMessageUpdatesSlotLegacy(ctx, slot, reads)
}

func messageUpdatePagesRetainedBytes(pages []metadb.MessageUpdatePage) int {
	size := 0
	for _, page := range pages {
		for _, row := range page.Updates {
			size += len(row.Payload) + len(row.ChannelID) + len(row.PendingAfterUID) + 128
		}
	}
	return size
}

func validateAndEstimateNodeMessageUpdateRPCRequest(req nodeMessageUpdateRPCRequest) (int, error) {
	if len(req.Groups) == 0 || len(req.Groups) > metadb.MaxMessageUpdatePage {
		return 0, metadb.ErrInvalidArgument
	}
	totalReads := 0
	totalTargets := 0
	for _, g := range req.Groups {
		if g.SlotID == 0 || len(g.Reads) == 0 {
			return 0, metadb.ErrInvalidArgument
		}
		totalReads += len(g.Reads)
		if totalReads > metadb.MaxMessageUpdatePage {
			return 0, metadb.ErrInvalidArgument
		}
		for _, r := range g.Reads {
			totalTargets += max(1, max(len(r.IDs), r.Limit))
			if totalTargets > metadb.MaxMessageUpdatePage {
				return 0, metadb.ErrInvalidArgument
			}
		}
	}
	return len(nodeMessageUpdateRequestMagic) + len(req.Groups)*8 + totalReads*32 + totalTargets*8, nil
}

func appendNodeMessageUpdateRPCRequest(dst []byte, req nodeMessageUpdateRPCRequest) ([]byte, error) {
	dst = append(dst, nodeMessageUpdateRequestMagic[:]...)
	dst = runtimeMetaAppendUvarint(dst, uint64(len(req.Groups)))
	for _, g := range req.Groups {
		dst = runtimeMetaAppendUvarint(dst, g.SlotID)
		dst = runtimeMetaAppendUvarint(dst, uint64(len(g.Reads)))
		for _, r := range g.Reads {
			dst = runtimeMetaAppendString(dst, r.ChannelID)
			dst = runtimeMetaAppendVarint(dst, r.ChannelType)
			var flags byte
			if r.IncludePending {
				flags |= msgUpdateReadFlagPending
			}
			if len(r.IDs) > 0 {
				flags |= msgUpdateReadFlagIDs
			}
			if r.After != 0 {
				flags |= msgUpdateReadFlagAfter
			}
			if r.Through != 0 {
				flags |= msgUpdateReadFlagThrough
			}
			if r.Limit != 0 {
				flags |= msgUpdateReadFlagLimit
			}
			dst = append(dst, flags)
			if len(r.IDs) > 0 {
				dst = runtimeMetaAppendUvarint(dst, uint64(len(r.IDs)))
				for _, id := range r.IDs {
					dst = runtimeMetaAppendUvarint(dst, id)
				}
			}
			if r.After != 0 {
				dst = runtimeMetaAppendUvarint(dst, r.After)
			}
			if r.Through != 0 {
				dst = runtimeMetaAppendUvarint(dst, r.Through)
			}
			if r.Limit != 0 {
				if r.Limit < 0 || r.Limit > metadb.MaxMessageUpdatePage {
					return nil, metadb.ErrInvalidArgument
				}
				dst = runtimeMetaAppendUvarint(dst, uint64(r.Limit))
			}
		}
	}
	if len(dst) > 256<<10 {
		return nil, metadb.ErrInvalidArgument
	}
	return dst, nil
}

func encodeNodeMessageUpdateRPCRequest(req nodeMessageUpdateRPCRequest) ([]byte, error) {
	est, err := validateAndEstimateNodeMessageUpdateRPCRequest(req)
	if err != nil {
		return nil, err
	}
	dst := make([]byte, 0, est)
	return appendNodeMessageUpdateRPCRequest(dst, req)
}

func encodeNodeMessageUpdateRPCRequestOwned(req nodeMessageUpdateRPCRequest) (transport.OwnedBuffer, error) {
	est, err := validateAndEstimateNodeMessageUpdateRPCRequest(req)
	if err != nil {
		return transport.OwnedBuffer{}, err
	}
	rb, dst := transport.AcquireRPCRequestBuffer(est)
	encoded, err := appendNodeMessageUpdateRPCRequest(dst, req)
	if err != nil {
		rb.Release()
		return transport.OwnedBuffer{}, err
	}
	return rb.Finalize(encoded), nil
}

func decodeNodeMessageUpdateRPCRequest(body []byte) (nodeMessageUpdateRPCRequest, error) {
	return decodeNodeMessageUpdateRPCRequestWithLease(body, nil)
}

func decodeNodeMessageUpdateRPCRequestWithLease(body []byte, lease *readpool.Lease) (nodeMessageUpdateRPCRequest, error) {
	if len(body) > 256<<10 || !runtimeMetaHasMagic(body, nodeMessageUpdateRequestMagic[:]) {
		return nodeMessageUpdateRPCRequest{}, metadb.ErrInvalidArgument
	}
	offset := len(nodeMessageUpdateRequestMagic)
	groupCountU64, next, err := runtimeMetaReadUvarint(body, offset)
	if err != nil {
		return nodeMessageUpdateRPCRequest{}, metadb.ErrInvalidArgument
	}
	offset = next
	if groupCountU64 == 0 || groupCountU64 > metadb.MaxMessageUpdatePage {
		return nodeMessageUpdateRPCRequest{}, metadb.ErrInvalidArgument
	}
	groupCount, err := runtimeMetaCollectionLen(groupCountU64, len(body)-offset, "node message update groups")
	if err != nil {
		return nodeMessageUpdateRPCRequest{}, metadb.ErrInvalidArgument
	}
	req := nodeMessageUpdateRPCRequest{
		Groups: msgUpdateSlotReqSlicePool.MakeLen(lease, groupCount),
	}
	type groupRange struct {
		start int
		end   int
	}
	var (
		rangesBuf [32]groupRange
		ranges    []groupRange
	)
	if groupCount <= len(rangesBuf) {
		ranges = rangesBuf[:groupCount]
	} else {
		ranges = make([]groupRange, groupCount)
	}
	estReads := len(body) / 16
	if estReads < groupCount {
		estReads = groupCount
	}
	if estReads > metadb.MaxMessageUpdatePage {
		estReads = metadb.MaxMessageUpdatePage
	}
	allReads := msgUpdateReadSlicePool.MakeCap(lease, estReads)
	totalReads := 0
	totalTargets := 0
	var seenSlots map[uint64]struct{}
	if groupCount > 16 {
		seenSlots = make(map[uint64]struct{}, groupCount)
	}
	type readStrPatch struct {
		readIdx int
		start   int
		end     int
	}
	var (
		patchStack    [128]readStrPatch
		patches       = patchStack[:0]
		totalStrBytes int
		idArena       = runtimeUint64Arena{lease: lease}
	)
	for g := range req.Groups {
		slotID, next, err := runtimeMetaReadUvarint(body, offset)
		if err != nil || slotID == 0 {
			return nodeMessageUpdateRPCRequest{}, metadb.ErrInvalidArgument
		}
		if seenSlots != nil {
			if _, dup := seenSlots[slotID]; dup {
				return nodeMessageUpdateRPCRequest{}, metadb.ErrInvalidArgument
			}
			seenSlots[slotID] = struct{}{}
		} else {
			for prev := 0; prev < g; prev++ {
				if req.Groups[prev].SlotID == slotID {
					return nodeMessageUpdateRPCRequest{}, metadb.ErrInvalidArgument
				}
			}
		}
		req.Groups[g].SlotID = slotID
		offset = next

		readCountU64, next, err := runtimeMetaReadUvarint(body, offset)
		if err != nil || readCountU64 == 0 || readCountU64 > metadb.MaxMessageUpdatePage {
			return nodeMessageUpdateRPCRequest{}, metadb.ErrInvalidArgument
		}
		offset = next
		readCount, err := runtimeMetaCollectionLen(readCountU64, len(body)-offset, "node message update reads")
		if err != nil {
			return nodeMessageUpdateRPCRequest{}, metadb.ErrInvalidArgument
		}
		totalReads += readCount
		if totalReads > metadb.MaxMessageUpdatePage {
			return nodeMessageUpdateRPCRequest{}, metadb.ErrInvalidArgument
		}
		startIdx := len(allReads)
		for i := 0; i < readCount; i++ {
			var r metadb.MessageUpdateRead
			matched, start, end, nextPos, err := runtimeMetaReadStringSpan(body, offset, "")
			if err != nil {
				return nodeMessageUpdateRPCRequest{}, metadb.ErrInvalidArgument
			}
			offset = nextPos
			if start >= end {
				r.ChannelID = matched
			}
			if r.ChannelType, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
				return nodeMessageUpdateRPCRequest{}, metadb.ErrInvalidArgument
			}
			if offset >= len(body) {
				return nodeMessageUpdateRPCRequest{}, metadb.ErrInvalidArgument
			}
			flags := body[offset]
			offset++
			const validReadFlags = msgUpdateReadFlagPending | msgUpdateReadFlagIDs | msgUpdateReadFlagAfter | msgUpdateReadFlagThrough | msgUpdateReadFlagLimit
			if flags&^validReadFlags != 0 {
				return nodeMessageUpdateRPCRequest{}, metadb.ErrInvalidArgument
			}
			r.IncludePending = flags&msgUpdateReadFlagPending != 0
			if flags&msgUpdateReadFlagIDs != 0 {
				idCountU64, next, err := runtimeMetaReadUvarint(body, offset)
				if err != nil || idCountU64 == 0 || idCountU64 > metadb.MaxMessageUpdatePage {
					return nodeMessageUpdateRPCRequest{}, metadb.ErrInvalidArgument
				}
				offset = next
				idCount, err := runtimeMetaCollectionLen(idCountU64, len(body)-offset, "message update ids")
				if err != nil {
					return nodeMessageUpdateRPCRequest{}, metadb.ErrInvalidArgument
				}
				if totalTargets+idCount > metadb.MaxMessageUpdatePage {
					return nodeMessageUpdateRPCRequest{}, metadb.ErrInvalidArgument
				}
				ids := idArena.alloc(idCount)
				for j := range ids {
					if ids[j], offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
						return nodeMessageUpdateRPCRequest{}, metadb.ErrInvalidArgument
					}
				}
				r.IDs = ids
			}
			if flags&msgUpdateReadFlagAfter != 0 {
				if r.After, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
					return nodeMessageUpdateRPCRequest{}, metadb.ErrInvalidArgument
				}
			}
			if flags&msgUpdateReadFlagThrough != 0 {
				if r.Through, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
					return nodeMessageUpdateRPCRequest{}, metadb.ErrInvalidArgument
				}
			}
			if flags&msgUpdateReadFlagLimit != 0 {
				limitU64, next, err := runtimeMetaReadUvarint(body, offset)
				if err != nil || limitU64 == 0 || limitU64 > metadb.MaxMessageUpdatePage {
					return nodeMessageUpdateRPCRequest{}, metadb.ErrInvalidArgument
				}
				offset = next
				r.Limit = int(limitU64)
			}
			totalTargets += max(1, max(len(r.IDs), r.Limit))
			if totalTargets > metadb.MaxMessageUpdatePage {
				return nodeMessageUpdateRPCRequest{}, metadb.ErrInvalidArgument
			}
			readIdx := len(allReads)
			allReads = append(allReads, r)
			if start < end {
				patches = append(patches, readStrPatch{readIdx: readIdx, start: start, end: end})
				totalStrBytes += end - start
			}
		}
		ranges[g] = groupRange{start: startIdx, end: len(allReads)}
	}
	if offset != len(body) {
		return nodeMessageUpdateRPCRequest{}, metadb.ErrInvalidArgument
	}
	if len(patches) == 1 {
		p := patches[0]
		allReads[p.readIdx].ChannelID = string(body[p.start:p.end])
	} else if len(patches) > 1 {
		var sb strings.Builder
		sb.Grow(totalStrBytes)
		for _, p := range patches {
			sb.Write(body[p.start:p.end])
		}
		packed := sb.String()
		pos := 0
		for _, p := range patches {
			n := p.end - p.start
			allReads[p.readIdx].ChannelID = packed[pos : pos+n]
			pos += n
		}
	}
	for g, rg := range ranges {
		req.Groups[g].Reads = allReads[rg.start:rg.end:rg.end]
	}
	return req, nil
}

func estimateNodeMessageUpdateRPCResponseSize(resp nodeMessageUpdateRPCResponse) int {
	est := len(nodeMessageUpdateResponseMagic) + 16 + len(resp.Groups)*24
	for _, g := range resp.Groups {
		est += len(g.Pages) * 24
		for _, p := range g.Pages {
			if p.Head != (metadb.MessageUpdateHead{}) {
				est += 48 + len(p.Head.ChannelID) + len(p.Head.Generation) + len(p.Head.ReplicaSet)
			}
			for _, u := range p.Updates {
				est += len(u.Payload) + len(u.ChannelID) + len(u.PendingAfterUID) + 80
			}
		}
	}
	return est
}

func appendNodeMessageUpdateRPCResponse(dst []byte, resp nodeMessageUpdateRPCResponse) ([]byte, error) {
	if len(resp.Groups) == 0 || len(resp.Groups) > metadb.MaxMessageUpdatePage {
		return nil, metadb.ErrInvalidArgument
	}
	dst = append(dst, nodeMessageUpdateResponseMagic[:]...)
	dst = runtimeMetaAppendUvarint(dst, uint64(len(resp.Groups)))
	for _, g := range resp.Groups {
		dst = runtimeMetaAppendUvarint(dst, g.SlotID)
		code, err := encodeNodeBatchStatusCode(g.Status)
		if err != nil {
			return nil, err
		}
		dst = append(dst, code)
		if code == nodeBatchStatusCodeNotLeader {
			dst = runtimeMetaAppendUvarint(dst, g.LeaderID)
			continue
		}
		if code != nodeBatchStatusCodeOK {
			continue
		}
		dst = runtimeMetaAppendUvarint(dst, uint64(len(g.Pages)))
		for _, p := range g.Pages {
			hasHead := p.Head != (metadb.MessageUpdateHead{})
			var flags byte
			if hasHead {
				flags |= msgUpdatePageFlagHead
			}
			if len(p.Updates) > 0 {
				flags |= msgUpdatePageFlagUpdates
			}
			if p.Next != 0 {
				flags |= msgUpdatePageFlagNext
			}
			if p.Through != 0 {
				flags |= msgUpdatePageFlagThrough
			}
			if p.More {
				flags |= msgUpdatePageFlagMore
			}
			dst = append(dst, flags)
			if hasHead {
				dst = runtimeMetaAppendString(dst, p.Head.ChannelID)
				dst = runtimeMetaAppendVarint(dst, p.Head.ChannelType)
				dst = runtimeMetaAppendString(dst, p.Head.Generation)
				dst = runtimeMetaAppendString(dst, p.Head.ReplicaSet)
				dst = runtimeMetaAppendUvarint(dst, p.Head.UpdateSeq)
			}
			if len(p.Updates) > 0 {
				dst = runtimeMetaAppendUvarint(dst, uint64(len(p.Updates)))
				for _, u := range p.Updates {
					dst = runtimeMetaAppendString(dst, u.ChannelID)
					dst = runtimeMetaAppendVarint(dst, u.ChannelType)
					dst = runtimeMetaAppendUvarint(dst, u.MessageID)
					dst = runtimeMetaAppendUvarint(dst, u.MessageSeq)
					dst = runtimeMetaAppendUvarint(dst, u.Version)
					dst = runtimeMetaAppendUvarint(dst, u.UpdateSeq)
					dst = runtimeMetaAppendUvarint(dst, uint64(len(u.Payload)))
					dst = append(dst, u.Payload...)
					dst = runtimeMetaAppendVarint(dst, u.UpdatedAtMS)
					dst = append(dst, u.Pending)
					dst = runtimeMetaAppendString(dst, u.PendingAfterUID)
				}
			}
			if p.Next != 0 {
				dst = runtimeMetaAppendUvarint(dst, p.Next)
			}
			if p.Through != 0 {
				dst = runtimeMetaAppendUvarint(dst, p.Through)
			}
		}
	}
	if len(dst) > 2*metadb.MaxMessageUpdatePageBytes {
		return nil, metadb.ErrInvalidArgument
	}
	return dst, nil
}

func encodeNodeMessageUpdateRPCResponse(resp nodeMessageUpdateRPCResponse) ([]byte, error) {
	if len(resp.Groups) == 0 || len(resp.Groups) > metadb.MaxMessageUpdatePage {
		return nil, metadb.ErrInvalidArgument
	}
	dst := make([]byte, 0, estimateNodeMessageUpdateRPCResponseSize(resp))
	return appendNodeMessageUpdateRPCResponse(dst, resp)
}

func encodeNodeMessageUpdateRPCResponseOwned(resp nodeMessageUpdateRPCResponse) (transport.EncodedRPCResponse, []byte, error) {
	if len(resp.Groups) == 0 || len(resp.Groups) > metadb.MaxMessageUpdatePage {
		return transport.EncodedRPCResponse{}, nil, metadb.ErrInvalidArgument
	}
	rb, dst := transport.AcquireRPCResponseBuffer(estimateNodeMessageUpdateRPCResponseSize(resp))
	encoded, err := appendNodeMessageUpdateRPCResponse(dst, resp)
	if err != nil {
		rb.Release()
		return transport.EncodedRPCResponse{}, nil, err
	}
	if enc, ok := rb.TryFinalize(encoded); ok {
		return enc, nil, nil
	}
	return transport.EncodedRPCResponse{}, encoded, nil
}

func decodeNodeMessageUpdateRPCResponse(body []byte) (nodeMessageUpdateRPCResponse, error) {
	return decodeNodeMessageUpdateRPCResponseWithHints(body, nil)
}

func decodeNodeMessageUpdateRPCResponseWithHints(body []byte, reqGroups []nodeMessageUpdateSlotRequest) (nodeMessageUpdateRPCResponse, error) {
	return decodeNodeMessageUpdateRPCResponseWithHintsLease(body, reqGroups, nil)
}

func decodeNodeMessageUpdateRPCResponseWithHintsLease(body []byte, reqGroups []nodeMessageUpdateSlotRequest, lease *readpool.Lease) (nodeMessageUpdateRPCResponse, error) {
	if len(body) > 2*metadb.MaxMessageUpdatePageBytes || !runtimeMetaHasMagic(body, nodeMessageUpdateResponseMagic[:]) {
		return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
	}
	offset := len(nodeMessageUpdateResponseMagic)
	groupCountU64, next, err := runtimeMetaReadUvarint(body, offset)
	if err != nil || groupCountU64 == 0 || groupCountU64 > metadb.MaxMessageUpdatePage {
		return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
	}
	offset = next
	groupCount, err := runtimeMetaCollectionLen(groupCountU64, len(body)-offset, "node message update reply groups")
	if err != nil {
		return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
	}
	resp := nodeMessageUpdateRPCResponse{
		Groups: msgUpdateSlotReplySlicePool.MakeLen(lease, groupCount),
	}
	var (
		allPages   []metadb.MessageUpdatePage
		pageCursor int
	)
	if len(reqGroups) == groupCount {
		totalHintPages := 0
		for _, rg := range reqGroups {
			totalHintPages += len(rg.Reads)
		}
		if totalHintPages > 0 && totalHintPages <= metadb.MaxMessageUpdatePage {
			allPages = msgUpdatePageSlicePool.MakeLen(lease, totalHintPages)
		}
	}
	payloadArena := readpool.NewArena(lease, 0)
	retainedBytes := 0
	totalPages := 0
	var (
		prevGeneration string
		prevReplicaSet string
		prevPendingUID string
	)
	for g := range resp.Groups {
		slotID, next, err := runtimeMetaReadUvarint(body, offset)
		if err != nil || slotID == 0 {
			return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
		}
		offset = next
		if offset >= len(body) {
			return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
		}
		statusCode := body[offset]
		offset++
		status, err := decodeNodeBatchStatusCode(statusCode)
		if err != nil {
			return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
		}
		resp.Groups[g].SlotID = slotID
		resp.Groups[g].Status = status
		if statusCode == nodeBatchStatusCodeNotLeader {
			if resp.Groups[g].LeaderID, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
				return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
			}
			continue
		}
		if statusCode != nodeBatchStatusCodeOK {
			continue
		}
		pageCountU64, next, err := runtimeMetaReadUvarint(body, offset)
		if err != nil || pageCountU64 > metadb.MaxMessageUpdatePage {
			return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
		}
		offset = next
		pageCount, err := runtimeMetaCollectionLen(pageCountU64, len(body)-offset, "node message update pages")
		if err != nil {
			return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
		}
		totalPages += pageCount
		if totalPages > metadb.MaxMessageUpdatePage {
			return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
		}
		var hintReads []metadb.MessageUpdateRead
		if g < len(reqGroups) && reqGroups[g].SlotID == slotID {
			hintReads = reqGroups[g].Reads
		}
		var pages []metadb.MessageUpdatePage
		if pageCursor+pageCount <= len(allPages) {
			pages = allPages[pageCursor : pageCursor+pageCount : pageCursor+pageCount]
			pageCursor += pageCount
		} else {
			pages = msgUpdatePageSlicePool.MakeLen(lease, pageCount)
		}
		const validPageFlags = msgUpdatePageFlagHead | msgUpdatePageFlagUpdates | msgUpdatePageFlagNext | msgUpdatePageFlagThrough | msgUpdatePageFlagMore
		for p := range pages {
			if offset >= len(body) {
				return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
			}
			flags := body[offset]
			offset++
			if flags&^validPageFlags != 0 {
				return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
			}
			var expectedChannelID string
			if p < len(hintReads) {
				expectedChannelID = hintReads[p].ChannelID
			}
			pages[p].More = flags&msgUpdatePageFlagMore != 0
			if flags&msgUpdatePageFlagHead != 0 {
				head := &pages[p].Head
				if head.ChannelID, offset, err = runtimeMetaReadStringMatch(body, offset, expectedChannelID); err != nil {
					return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
				}
				if head.ChannelID != "" {
					expectedChannelID = head.ChannelID
				}
				if head.ChannelType, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
					return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
				}
				if head.Generation, offset, err = runtimeMetaReadStringMatch(body, offset, prevGeneration); err != nil {
					return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
				}
				if head.Generation != "" {
					prevGeneration = head.Generation
				}
				if head.ReplicaSet, offset, err = runtimeMetaReadStringMatch(body, offset, prevReplicaSet); err != nil {
					return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
				}
				if head.ReplicaSet != "" {
					prevReplicaSet = head.ReplicaSet
				}
				if head.UpdateSeq, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
					return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
				}
			}
			if flags&msgUpdatePageFlagUpdates != 0 {
				updCountU64, next, err := runtimeMetaReadUvarint(body, offset)
				if err != nil || updCountU64 == 0 || updCountU64 > metadb.MaxMessageUpdatePage {
					return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
				}
				offset = next
				updCount, err := runtimeMetaCollectionLen(updCountU64, len(body)-offset, "message updates")
				if err != nil {
					return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
				}
				updates := msgUpdateItemSlicePool.MakeLen(lease, updCount)
				for u := range updates {
					row := &updates[u]
					if row.ChannelID, offset, err = runtimeMetaReadStringMatch(body, offset, expectedChannelID); err != nil {
						return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
					}
					if row.ChannelID != "" {
						expectedChannelID = row.ChannelID
					}
					if row.ChannelType, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
						return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
					}
					if row.MessageID, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
						return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
					}
					if row.MessageSeq, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
						return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
					}
					if row.Version, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
						return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
					}
					if row.UpdateSeq, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
						return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
					}
					payloadLenU64, next, err := runtimeMetaReadUvarint(body, offset)
					if err != nil || payloadLenU64 > metadb.MaxMessageUpdatePayload || int(payloadLenU64) > len(body)-next {
						return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
					}
					offset = next
					if payloadLenU64 > 0 {
						row.Payload = payloadArena.CopyBytes(body[offset : offset+int(payloadLenU64)])
						offset += int(payloadLenU64)
					}
					if row.UpdatedAtMS, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
						return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
					}
					if offset >= len(body) {
						return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
					}
					row.Pending = body[offset]
					offset++
					if row.PendingAfterUID, offset, err = runtimeMetaReadStringMatch(body, offset, prevPendingUID); err != nil {
						return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
					}
					if row.PendingAfterUID != "" {
						prevPendingUID = row.PendingAfterUID
					}
					retainedBytes += len(row.Payload) + len(row.ChannelID) + len(row.PendingAfterUID) + 128
					if retainedBytes > metadb.MaxMessageUpdatePageBytes {
						return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
					}
				}
				pages[p].Updates = updates
			}
			if flags&msgUpdatePageFlagNext != 0 {
				if pages[p].Next, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
					return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
				}
			}
			if flags&msgUpdatePageFlagThrough != 0 {
				if pages[p].Through, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
					return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
				}
			}
		}
		resp.Groups[g].Pages = pages
	}
	if offset != len(body) {
		return nodeMessageUpdateRPCResponse{}, metadb.ErrInvalidArgument
	}
	return resp, nil
}

func encodeNodeBatchStatusCode(status string) (byte, error) {
	switch status {
	case rpcStatusOK:
		return nodeBatchStatusCodeOK, nil
	case rpcStatusNotLeader:
		return nodeBatchStatusCodeNotLeader, nil
	case rpcStatusNoLeader:
		return nodeBatchStatusCodeNoLeader, nil
	case rpcStatusNoSlot:
		return nodeBatchStatusCodeNoSlot, nil
	case rpcStatusStaleRoute:
		return nodeBatchStatusCodeStaleRoute, nil
	case rpcStatusInvalidArgument:
		return nodeBatchStatusCodeInvalidArgument, nil
	case rpcStatusCorruptValue:
		return nodeBatchStatusCodeCorruptValue, nil
	case rpcStatusError:
		return nodeBatchStatusCodeError, nil
	default:
		return 0, fmt.Errorf("metastore: unsupported node batch status %q", status)
	}
}

func decodeNodeBatchStatusCode(code byte) (string, error) {
	switch code {
	case nodeBatchStatusCodeOK:
		return rpcStatusOK, nil
	case nodeBatchStatusCodeNotLeader:
		return rpcStatusNotLeader, nil
	case nodeBatchStatusCodeNoLeader:
		return rpcStatusNoLeader, nil
	case nodeBatchStatusCodeNoSlot:
		return rpcStatusNoSlot, nil
	case nodeBatchStatusCodeStaleRoute:
		return rpcStatusStaleRoute, nil
	case nodeBatchStatusCodeInvalidArgument:
		return rpcStatusInvalidArgument, nil
	case nodeBatchStatusCodeCorruptValue:
		return rpcStatusCorruptValue, nil
	case nodeBatchStatusCodeError:
		return rpcStatusError, nil
	default:
		return "", fmt.Errorf("metastore: unknown node batch status code %d", code)
	}
}
