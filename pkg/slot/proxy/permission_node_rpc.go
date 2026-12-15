package proxy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

const nodePermissionBatchRPCServiceID uint8 = clusternet.RPCNodePermissionMetadataBatch

var (
	nodePermissionBatchRequestMagic  = [...]byte{'W', 'K', 'N', 'Q', '1'}
	nodePermissionBatchResponseMagic = [...]byte{'W', 'K', 'N', 'S', '1'}
)

const nodePermissionGroupFlagRuntime byte = 1 << 0

type nodePermissionBatchRPCRequest struct {
	Groups []nodePermissionBatchSlotRequest
}

type nodePermissionBatchSlotRequest struct {
	SlotID uint64
	Reads  []PermissionMetadataRead
}

type nodePermissionBatchRPCResponse struct {
	Groups []nodePermissionBatchSlotReply
}

type nodePermissionBatchSlotReply struct {
	SlotID          uint64
	Status          string
	LeaderID        uint64
	ErrorMessage    string
	RuntimeIncluded bool
	Results         []PermissionMetadataReadResult
}

type permissionSlotSlice struct {
	slotID  multiraft.SlotID
	indices []int
}

type permissionNodeTask struct {
	local    bool
	fallback bool
	nodeID   multiraft.NodeID
	slots    []permissionSlotSlice
}

func (s *Store) readPermissionMetadataBatchNodeGrouped(ctx context.Context, reads []PermissionMetadataRead, readOnly bool) []PermissionMetadataReadResult {
	lease := readpool.FromContext(ctx)
	results := permResultSlicePool.MakeLen(lease, len(reads))
	if len(reads) == 0 {
		return results
	}
	if s == nil || s.cluster == nil || s.db == nil {
		return permissionMetadataErrorResults(results, fmt.Errorf("metastore: permission batch store not ready"))
	}
	if len(reads) > permissionBatchMaxReads {
		return permissionMetadataErrorResults(results, fmt.Errorf("metastore: permission batch has %d reads, max %d", len(reads), permissionBatchMaxReads))
	}

	// Two-pass flat grouping avoids repeated per-Slot slice growth and copying
	// PermissionMetadataRead values for local Slots. Small batches stay on stack.
	var (
		slotOfStack     [256]multiraft.SlotID
		slotIDsStack    [32]multiraft.SlotID
		slotCountsStack [32]int
		slotOf          []multiraft.SlotID
		slotIDs         []multiraft.SlotID
		slotCounts      []int
		slotPos         map[multiraft.SlotID]int
	)
	if len(reads) <= len(slotOfStack) {
		slotOf = slotOfStack[:len(reads)]
	} else {
		slotOf = make([]multiraft.SlotID, len(reads))
	}
	slotIDs = slotIDsStack[:0]
	slotCounts = slotCountsStack[:0]
	validCount := 0
	for index, read := range reads {
		if read.ChannelID == "" {
			results[index].Err = metadb.ErrInvalidArgument
			continue
		}
		slotID := s.cluster.SlotForKey(read.ChannelID)
		if slotID == 0 {
			results[index].Err = errSlotNotFound
			continue
		}
		slotOf[index] = slotID
		pos := -1
		if slotPos != nil {
			if existing, ok := slotPos[slotID]; ok {
				pos = existing
			}
		} else {
			for k, id := range slotIDs {
				if id == slotID {
					pos = k
					break
				}
			}
		}
		if pos < 0 {
			pos = len(slotIDs)
			slotIDs = append(slotIDs, slotID)
			slotCounts = append(slotCounts, 0)
			if slotPos != nil {
				slotPos[slotID] = pos
			} else if len(slotIDs) > len(slotIDsStack) {
				slotPos = make(map[multiraft.SlotID]int, len(slotIDs)*2)
				for k, id := range slotIDs {
					slotPos[id] = k
				}
			}
		}
		slotCounts[pos]++
		validCount++
	}
	if validCount == 0 {
		return results
	}

	var (
		offsetsStack  [32]int
		writePosStack [32]int
		offsets       []int
		writePos      []int
	)
	if len(slotIDs) <= len(offsetsStack) {
		offsets = offsetsStack[:len(slotIDs)]
		writePos = writePosStack[:len(slotIDs)]
	} else {
		offsets = make([]int, len(slotIDs))
		writePos = make([]int, len(slotIDs))
	}
	cursor := 0
	for i, c := range slotCounts {
		offsets[i] = cursor
		cursor += c
	}
	copy(writePos, offsets)
	flatIndices := slotIntSlicePool.MakeLen(lease, validCount)
	for index, slotID := range slotOf {
		if slotID == 0 {
			continue
		}
		var pos int
		if slotPos != nil {
			pos = slotPos[slotID]
		} else {
			for k, id := range slotIDs {
				if id == slotID {
					pos = k
					break
				}
			}
		}
		flatIndices[writePos[pos]] = index
		writePos[pos]++
	}

	// Classify slots by leader on stack, then pack all slot slices into one exact
	// backing array so worker closures never pull oversized fixed buffers onto the heap.
	var (
		slotClassStack  [32]int // -1 local, -2 fallback, >=0 remoteBucket index
		slotClass       []int
		localCount      int
		fallbackCount   int
		remoteBucketCap [8]struct {
			nodeID multiraft.NodeID
			count  int
			offset int
			write  int
		}
		remoteBuckets = remoteBucketCap[:0]
	)
	if len(slotIDs) <= len(slotClassStack) {
		slotClass = slotClassStack[:len(slotIDs)]
	} else {
		slotClass = make([]int, len(slotIDs))
	}
	for i, slotID := range slotIDs {
		leader, err := s.cluster.LeaderOf(slotID)
		switch {
		case err == nil && s.cluster.IsLocal(leader):
			slotClass[i] = -1
			localCount++
		case err == nil && leader != 0:
			found := -1
			for bi := range remoteBuckets {
				if remoteBuckets[bi].nodeID == leader {
					found = bi
					break
				}
			}
			if found < 0 {
				remoteBuckets = append(remoteBuckets, struct {
					nodeID multiraft.NodeID
					count  int
					offset int
					write  int
				}{nodeID: leader})
				found = len(remoteBuckets) - 1
			}
			slotClass[i] = found
			remoteBuckets[found].count++
		default:
			slotClass[i] = -2
			fallbackCount++
		}
	}

	allSlots := permSlotSlicePool.MakeLen(lease, len(slotIDs))
	localWrite := 0
	slotCursor := localCount
	for bi := range remoteBuckets {
		remoteBuckets[bi].offset = slotCursor
		remoteBuckets[bi].write = slotCursor
		slotCursor += remoteBuckets[bi].count
	}
	fallbackStart := slotCursor
	fallbackWrite := fallbackStart
	for i, slotID := range slotIDs {
		sl := permissionSlotSlice{
			slotID:  slotID,
			indices: flatIndices[offsets[i] : offsets[i]+slotCounts[i]],
		}
		cls := slotClass[i]
		switch {
		case cls == -1:
			allSlots[localWrite] = sl
			localWrite++
		case cls >= 0:
			w := remoteBuckets[cls].write
			allSlots[w] = sl
			remoteBuckets[cls].write = w + 1
		default:
			allSlots[fallbackWrite] = sl
			fallbackWrite++
		}
	}

	// Inline insertion sort avoids capturing remoteBuckets in a sort.Slice closure.
	for i := 1; i < len(remoteBuckets); i++ {
		cur := remoteBuckets[i]
		j := i - 1
		for j >= 0 && remoteBuckets[j].nodeID > cur.nodeID {
			remoteBuckets[j+1] = remoteBuckets[j]
			j--
		}
		remoteBuckets[j+1] = cur
	}

	taskCount := len(remoteBuckets) + fallbackCount
	if localCount > 0 {
		taskCount++
	}
	// Single-task fast path avoids allocating tasks slice and worker closure,
	// keeping flatIndicesBuf and allSlotsBuf on the stack for local-only calls.
	if taskCount == 1 {
		switch {
		case localCount > 0:
			s.runLocalPermissionSlots(ctx, reads, allSlots[:localCount], readOnly, results)
		case len(remoteBuckets) == 1:
			b := remoteBuckets[0]
			slots := allSlots[b.offset : b.offset+b.count]
			if len(slots) == 1 {
				s.runSingleRemotePermissionSlot(ctx, reads, slots[0], readOnly, results)
			} else {
				s.runNodeRemotePermissionSlots(ctx, reads, b.nodeID, slots, readOnly, results)
			}
		default:
			s.runSingleRemotePermissionSlot(ctx, reads, allSlots[fallbackStart], readOnly, results)
		}
		return results
	}

	tasks := make([]permissionNodeTask, 0, taskCount)
	if localCount > 0 {
		tasks = append(tasks, permissionNodeTask{local: true, slots: allSlots[:localCount]})
	}
	for _, b := range remoteBuckets {
		tasks = append(tasks, permissionNodeTask{nodeID: b.nodeID, slots: allSlots[b.offset : b.offset+b.count]})
	}
	for i := 0; i < fallbackCount; i++ {
		pos := fallbackStart + i
		tasks = append(tasks, permissionNodeTask{fallback: true, slots: allSlots[pos : pos+1]})
	}
	s.executePermissionMetadataNodeTasks(ctx, reads, tasks, readOnly, results)
	return results
}

func (s *Store) executePermissionMetadataNodeTasks(
	ctx context.Context,
	reads []PermissionMetadataRead,
	tasks []permissionNodeTask,
	readOnly bool,
	results []PermissionMetadataReadResult,
) {
	s.runSlotMetadataBatchWorkers(goruntimeregistry.TaskSlotPermissionBatch, len(tasks), func(taskIdx int) {
		task := tasks[taskIdx]
		if task.local {
			s.runLocalPermissionSlots(ctx, reads, task.slots, readOnly, results)
			return
		}
		if task.fallback || len(task.slots) == 1 {
			slot := task.slots[0]
			s.runSingleRemotePermissionSlot(ctx, reads, slot, readOnly, results)
			return
		}
		s.runNodeRemotePermissionSlots(ctx, reads, task.nodeID, task.slots, readOnly, results)
	})
}

func (s *Store) runLocalPermissionSlots(
	ctx context.Context,
	reads []PermissionMetadataRead,
	slots []permissionSlotSlice,
	readOnly bool,
	results []PermissionMetadataReadResult,
) {
	convCount := 0
	for _, sl := range slots {
		for _, idx := range sl.indices {
			if reads[idx].Kind == PermissionMetadataReadConversation {
				convCount++
			}
		}
	}
	var runtimePool []metadb.ChannelRuntimeMeta
	if convCount > 0 {
		runtimePool = runtimeMetaSlicePool.MakeCap(readpool.FromContext(ctx), convCount)
	}
	for _, sl := range slots {
		err := s.readPermissionMetadataLocalIndices(ctx, sl.slotID, reads, sl.indices, readOnly, results, &runtimePool)
		if err == nil {
			continue
		}
		if isNotLeader(err) || isNoLeader(err) {
			s.runSingleRemotePermissionSlot(ctx, reads, sl, readOnly, results)
			continue
		}
		for _, idx := range sl.indices {
			results[idx] = PermissionMetadataReadResult{Err: err}
		}
	}
}

func (s *Store) readPermissionMetadataLocalIndices(
	ctx context.Context,
	slotID multiraft.SlotID,
	reads []PermissionMetadataRead,
	indices []int,
	readOnly bool,
	results []PermissionMetadataReadResult,
	runtimePool *[]metadb.ChannelRuntimeMeta,
) error {
	compound := false
	for _, idx := range indices {
		if reads[idx].Kind == PermissionMetadataReadConversation {
			compound = true
			break
		}
	}
	revision := uint64(0)
	var leader multiraft.NodeID
	if compound {
		var err error
		revision = s.cluster.HashSlotTableVersion()
		leader, err = s.cluster.LeaderOf(slotID)
		if err != nil {
			return err
		}
		if !s.cluster.IsLocal(leader) {
			return ErrReadStaleRoute
		}
	} else {
		leader, err := s.cluster.LeaderOf(slotID)
		if err != nil {
			return err
		}
		if !s.cluster.IsLocal(leader) {
			return errNotLeader
		}
	}

	for pos, idx := range indices {
		if err := ctx.Err(); err != nil {
			return err
		}
		read := reads[idx]
		if read.ChannelID == "" || s.cluster.SlotForKey(read.ChannelID) != slotID {
			return fmt.Errorf("metastore: permission read %d is not owned by slot %d", pos, slotID)
		}
		hashSlot := hashSlotForKey(s.cluster, read.ChannelID)
		shard := s.db.ForHashSlot(hashSlot)
		res := &results[idx]
		*res = PermissionMetadataReadResult{}
		switch read.Kind {
		case PermissionMetadataReadChannel, PermissionMetadataReadConversation:
			channel, err := shard.GetChannel(ctx, read.ChannelID, read.ChannelType)
			if err != nil && !errors.Is(err, metadb.ErrNotFound) {
				return err
			}
			res.Channel = channel
			res.Found = err == nil
			if read.Kind == PermissionMetadataReadConversation && channel.Disband == 0 {
				var (
					meta    metadb.ChannelRuntimeMeta
					metaErr error
				)
				if readOnly {
					meta, metaErr = shard.GetChannelRuntimeMetaReadOnly(ctx, read.ChannelID, read.ChannelType)
				} else {
					meta, metaErr = shard.GetChannelRuntimeMeta(ctx, read.ChannelID, read.ChannelType)
				}
				if metaErr != nil && !errors.Is(metaErr, metadb.ErrNotFound) {
					return metaErr
				}
				if metaErr == nil {
					*runtimePool = append(*runtimePool, meta)
					res.Runtime = &(*runtimePool)[len(*runtimePool)-1]
				}
			}
		case PermissionMetadataReadSubscriberContains:
			value, err := shard.ContainsSubscriber(ctx, read.ChannelID, read.ChannelType, read.UID)
			if err != nil {
				return err
			}
			res.Value = value
		case PermissionMetadataReadSubscriberHasAny:
			value, err := shard.HasSubscribers(ctx, read.ChannelID, read.ChannelType)
			if err != nil {
				return err
			}
			res.Value = value
		default:
			return fmt.Errorf("metastore: unknown permission read kind %d", read.Kind)
		}
	}
	if compound {
		current, err := s.cluster.LeaderOf(slotID)
		if err != nil || current != leader || !s.cluster.IsLocal(current) || revision != s.cluster.HashSlotTableVersion() {
			return ErrReadStaleRoute
		}
		for _, idx := range indices {
			if s.cluster.SlotForKey(reads[idx].ChannelID) != slotID {
				return ErrReadStaleRoute
			}
		}
	}
	return nil
}

func (s *Store) runSingleRemotePermissionSlot(
	ctx context.Context,
	reads []PermissionMetadataRead,
	slot permissionSlotSlice,
	readOnly bool,
	results []PermissionMetadataReadResult,
) {
	slotReads := make([]PermissionMetadataRead, len(slot.indices))
	for i, idx := range slot.indices {
		slotReads[i] = reads[idx]
	}
	groupResults, err := s.readPermissionMetadataGroup(ctx, slot.slotID, slotReads, readOnly)
	applyPermissionSlotResults(slot.indices, groupResults, err, results)
}

func (s *Store) runNodeRemotePermissionSlots(
	ctx context.Context,
	reads []PermissionMetadataRead,
	nodeID multiraft.NodeID,
	slots []permissionSlotSlice,
	readOnly bool,
	results []PermissionMetadataReadResult,
) {
	totalSlotReads := 0
	for _, sl := range slots {
		totalSlotReads += len(sl.indices)
	}
	lease := readpool.FromContext(ctx)
	flatSlotReads := permReadSlicePool.MakeLen(lease, totalSlotReads)
	reqGroups := permSlotReqSlicePool.MakeLen(lease, len(slots))
	readCursor := 0
	for i, sl := range slots {
		slotReads := flatSlotReads[readCursor : readCursor+len(sl.indices)]
		readCursor += len(sl.indices)
		for j, idx := range sl.indices {
			slotReads[j] = reads[idx]
		}
		reqGroups[i] = nodePermissionBatchSlotRequest{
			SlotID: uint64(sl.slotID),
			Reads:  slotReads,
		}
	}

	reqBuf, err := encodeNodePermissionBatchRPCRequestOwned(nodePermissionBatchRPCRequest{Groups: reqGroups})
	if err != nil {
		for _, sl := range slots {
			for _, idx := range sl.indices {
				results[idx] = PermissionMetadataReadResult{Err: err}
			}
		}
		return
	}

	respBuf, err := callSlotRPCServiceOwnedBuffer(ctx, s.cluster, nodeID, slots[0].slotID, nodePermissionBatchRPCServiceID, reqBuf)
	if err != nil {
		if isReadStaleRoute(err) {
			for _, sl := range slots {
				for _, idx := range sl.indices {
					results[idx] = PermissionMetadataReadResult{Err: ErrReadStaleRoute}
				}
			}
			return
		}
		if ctx.Err() != nil {
			for _, sl := range slots {
				for _, idx := range sl.indices {
					results[idx] = PermissionMetadataReadResult{Err: err}
				}
			}
			return
		}
		// Rolling-upgrade fallback on ErrServiceNotFound, or replica fallback when
		// the initially observed leader node is unreachable.
		for i, sl := range slots {
			groupResults, fbErr := s.readPermissionMetadataGroup(ctx, sl.slotID, reqGroups[i].Reads, readOnly)
			applyPermissionSlotResults(sl.indices, groupResults, fbErr, results)
		}
		return
	}

	resp, err := decodeNodePermissionBatchRPCResponseWithHintsLease(respBuf.Bytes(), reads, slots, readpool.FromContext(ctx))
	respBuf.Release()
	if err != nil || len(resp.Groups) != len(slots) {
		if err == nil {
			err = fmt.Errorf("metastore: node permission batch returned %d groups for %d slots", len(resp.Groups), len(slots))
		}
		for _, sl := range slots {
			for _, idx := range sl.indices {
				results[idx] = PermissionMetadataReadResult{Err: err}
			}
		}
		return
	}

	for i, groupReply := range resp.Groups {
		sl := slots[i]
		slotReads := reqGroups[i].Reads
		if groupReply.SlotID != uint64(sl.slotID) {
			err := fmt.Errorf("metastore: node permission batch group %d slot mismatch %d != %d", i, groupReply.SlotID, sl.slotID)
			applyPermissionSlotResults(sl.indices, nil, err, results)
			continue
		}
		switch groupReply.Status {
		case rpcStatusOK:
			if permissionReadsIncludeRuntime(slotReads) && !groupReply.RuntimeIncluded {
				applyPermissionSlotResults(sl.indices, nil, fmt.Errorf("%w: conversation runtime metadata missing from reply", metadb.ErrCorruptValue), results)
				continue
			}
			applyPermissionSlotResults(sl.indices, groupReply.Results, nil, results)
		case rpcStatusStaleRoute:
			applyPermissionSlotResults(sl.indices, nil, ErrReadStaleRoute, results)
		case rpcStatusInvalidArgument:
			applyPermissionSlotResults(sl.indices, nil, metadb.ErrInvalidArgument, results)
		case rpcStatusCorruptValue:
			applyPermissionSlotResults(sl.indices, nil, metadb.ErrCorruptValue, results)
		case rpcStatusError:
			msg := groupReply.ErrorMessage
			if msg == "" {
				msg = "metastore: remote permission batch slot error"
			}
			applyPermissionSlotResults(sl.indices, nil, errors.New(msg), results)
		case rpcStatusNotLeader, rpcStatusNoLeader, rpcStatusNoSlot:
			groupResults, fbErr := s.readPermissionMetadataSlotFallback(ctx, sl.slotID, slotReads, multiraft.NodeID(groupReply.LeaderID), nodeID, readOnly)
			applyPermissionSlotResults(sl.indices, groupResults, fbErr, results)
		default:
			applyPermissionSlotResults(sl.indices, nil, fmt.Errorf("metastore: unexpected node permission batch status %q", groupReply.Status), results)
		}
	}
}

func (s *Store) readPermissionMetadataSlotFallback(
	ctx context.Context,
	slotID multiraft.SlotID,
	reads []PermissionMetadataRead,
	hintLeader multiraft.NodeID,
	avoidNode multiraft.NodeID,
	readOnly bool,
) ([]PermissionMetadataReadResult, error) {
	if hintLeader != 0 && hintLeader != avoidNode {
		if s.cluster.IsLocal(hintLeader) {
			return s.readPermissionMetadataLocalMode(ctx, slotID, reads, readOnly)
		}
		payload, err := encodePermissionBatchRPCRequest(permissionBatchRPCRequest{SlotID: uint64(slotID), Reads: reads})
		if err != nil {
			return nil, err
		}
		body, err := s.cluster.RPCService(ctx, hintLeader, slotID, permissionBatchRPCServiceID, payload)
		if err == nil {
			resp, decErr := decodePermissionBatchRPCResponse(body)
			if decErr == nil && resp.Status == rpcStatusOK {
				if permissionReadsIncludeRuntime(reads) && !resp.RuntimeIncluded {
					return nil, fmt.Errorf("%w: conversation runtime metadata missing from reply", metadb.ErrCorruptValue)
				}
				return resp.Results, nil
			}
		} else if isReadStaleRoute(err) {
			return nil, ErrReadStaleRoute
		}
	}
	return s.readPermissionMetadataGroup(ctx, slotID, reads, readOnly)
}

func applyPermissionSlotResults(
	indices []int,
	groupResults []PermissionMetadataReadResult,
	err error,
	results []PermissionMetadataReadResult,
) {
	if err != nil {
		for _, idx := range indices {
			results[idx] = PermissionMetadataReadResult{Err: err}
		}
		return
	}
	if len(groupResults) != len(indices) {
		mismatch := fmt.Errorf("metastore: permission batch returned %d results for %d reads", len(groupResults), len(indices))
		for _, idx := range indices {
			results[idx] = PermissionMetadataReadResult{Err: mismatch}
		}
		return
	}
	for i, idx := range indices {
		results[idx] = groupResults[i]
	}
}

func (s *Store) handleNodePermissionBatchRPC(ctx context.Context, body []byte) ([]byte, error) {
	lease, reqCtx := readpool.WithContext(ctx)
	defer lease.Release()
	resp, err := s.executeNodePermissionBatchRPC(reqCtx, body)
	if err != nil {
		return nil, err
	}
	return encodeNodePermissionBatchRPCResponse(resp)
}

func (s *Store) handleNodePermissionBatchRPCOwned(ctx context.Context, body []byte) (transport.EncodedRPCResponse, []byte, error) {
	lease, reqCtx := readpool.WithContext(ctx)
	defer lease.Release()
	resp, err := s.executeNodePermissionBatchRPC(reqCtx, body)
	if err != nil {
		return transport.EncodedRPCResponse{}, nil, err
	}
	return encodeNodePermissionBatchRPCResponseOwned(resp)
}

func (s *Store) executeNodePermissionBatchRPC(ctx context.Context, body []byte) (nodePermissionBatchRPCResponse, error) {
	lease := readpool.FromContext(ctx)
	req, err := decodeNodePermissionBatchRPCRequestWithLease(body, lease)
	if err != nil {
		return nodePermissionBatchRPCResponse{}, err
	}
	totalReads := 0
	totalConv := 0
	for _, g := range req.Groups {
		totalReads += len(g.Reads)
		for _, r := range g.Reads {
			if r.Kind == PermissionMetadataReadConversation {
				totalConv++
			}
		}
	}
	allResults := permResultSlicePool.MakeLen(lease, totalReads)
	var runtimePool []metadb.ChannelRuntimeMeta
	if totalConv > 0 {
		runtimePool = runtimeMetaSlicePool.MakeCap(lease, totalConv)
	}
	resCursor := 0
	resp := nodePermissionBatchRPCResponse{
		Groups: permSlotReplySlicePool.MakeLen(lease, len(req.Groups)),
	}
	for i, g := range req.Groups {
		slotResults := allResults[resCursor : resCursor+len(g.Reads)]
		resCursor += len(g.Reads)
		if err := ctx.Err(); err != nil {
			return nodePermissionBatchRPCResponse{}, err
		}
		slotID := multiraft.SlotID(g.SlotID)
		reply := &resp.Groups[i]
		reply.SlotID = g.SlotID

		leaderID, leaderErr := s.cluster.LeaderOf(slotID)
		switch {
		case isSlotNotFound(leaderErr):
			reply.Status = rpcStatusNoSlot
			continue
		case leaderErr != nil:
			reply.Status = rpcStatusNoLeader
			continue
		case !s.cluster.IsLocal(leaderID):
			reply.Status = rpcStatusNotLeader
			reply.LeaderID = uint64(leaderID)
			continue
		}

		readErr := s.readPermissionMetadataLocalInto(ctx, slotID, g.Reads, true, slotResults, &runtimePool)
		if readErr != nil {
			if ctx.Err() != nil {
				return nodePermissionBatchRPCResponse{}, readErr
			}
			switch {
			case isReadStaleRoute(readErr):
				reply.Status = rpcStatusStaleRoute
			case isSlotNotFound(readErr):
				reply.Status = rpcStatusNoSlot
			case isNotLeader(readErr) || isNoLeader(readErr):
				if cur, lErr := s.cluster.LeaderOf(slotID); lErr == nil && cur != 0 && !s.cluster.IsLocal(cur) {
					reply.Status = rpcStatusNotLeader
					reply.LeaderID = uint64(cur)
				} else {
					reply.Status = rpcStatusNoLeader
				}
			case errors.Is(readErr, metadb.ErrInvalidArgument):
				reply.Status = rpcStatusInvalidArgument
			case errors.Is(readErr, metadb.ErrCorruptValue):
				reply.Status = rpcStatusCorruptValue
			default:
				reply.Status = rpcStatusError
				reply.ErrorMessage = readErr.Error()
			}
			continue
		}
		reply.Status = rpcStatusOK
		reply.RuntimeIncluded = permissionReadsIncludeRuntime(g.Reads)
		reply.Results = slotResults
	}
	return resp, nil
}

func (s *Store) readPermissionMetadataLocalInto(
	ctx context.Context,
	slotID multiraft.SlotID,
	reads []PermissionMetadataRead,
	readOnly bool,
	results []PermissionMetadataReadResult,
	runtimePool *[]metadb.ChannelRuntimeMeta,
) error {
	compound := permissionReadsIncludeRuntime(reads)
	revision := uint64(0)
	var leader multiraft.NodeID
	if compound {
		var err error
		revision = s.cluster.HashSlotTableVersion()
		leader, err = s.cluster.LeaderOf(slotID)
		if err != nil {
			return err
		}
		if !s.cluster.IsLocal(leader) {
			return ErrReadStaleRoute
		}
	}
	for i, read := range reads {
		if err := ctx.Err(); err != nil {
			return err
		}
		if read.ChannelID == "" || s.cluster.SlotForKey(read.ChannelID) != slotID {
			return fmt.Errorf("metastore: permission read %d is not owned by slot %d", i, slotID)
		}
		hashSlot := hashSlotForKey(s.cluster, read.ChannelID)
		shard := s.db.ForHashSlot(hashSlot)
		res := &results[i]
		*res = PermissionMetadataReadResult{}
		switch read.Kind {
		case PermissionMetadataReadChannel, PermissionMetadataReadConversation:
			channel, err := shard.GetChannel(ctx, read.ChannelID, read.ChannelType)
			if err != nil && !errors.Is(err, metadb.ErrNotFound) {
				return err
			}
			res.Channel = channel
			res.Found = err == nil
			if read.Kind == PermissionMetadataReadConversation && channel.Disband == 0 {
				var (
					meta    metadb.ChannelRuntimeMeta
					metaErr error
				)
				if readOnly {
					meta, metaErr = shard.GetChannelRuntimeMetaReadOnly(ctx, read.ChannelID, read.ChannelType)
				} else {
					meta, metaErr = shard.GetChannelRuntimeMeta(ctx, read.ChannelID, read.ChannelType)
				}
				if metaErr != nil && !errors.Is(metaErr, metadb.ErrNotFound) {
					return metaErr
				}
				if metaErr == nil {
					*runtimePool = append(*runtimePool, meta)
					res.Runtime = &(*runtimePool)[len(*runtimePool)-1]
				}
			}
		case PermissionMetadataReadSubscriberContains:
			value, err := shard.ContainsSubscriber(ctx, read.ChannelID, read.ChannelType, read.UID)
			if err != nil {
				return err
			}
			res.Value = value
		case PermissionMetadataReadSubscriberHasAny:
			value, err := shard.HasSubscribers(ctx, read.ChannelID, read.ChannelType)
			if err != nil {
				return err
			}
			res.Value = value
		default:
			return fmt.Errorf("metastore: unknown permission read kind %d", read.Kind)
		}
	}
	if compound {
		current, err := s.cluster.LeaderOf(slotID)
		if err != nil || current != leader || !s.cluster.IsLocal(current) || revision != s.cluster.HashSlotTableVersion() {
			return ErrReadStaleRoute
		}
		for _, read := range reads {
			if s.cluster.SlotForKey(read.ChannelID) != slotID {
				return ErrReadStaleRoute
			}
		}
	}
	return nil
}

func validateAndEstimateNodePermissionBatchRPCRequest(req nodePermissionBatchRPCRequest) (int, error) {
	if len(req.Groups) == 0 || len(req.Groups) > permissionBatchMaxReads {
		return 0, fmt.Errorf("metastore: node permission batch has %d groups, max %d", len(req.Groups), permissionBatchMaxReads)
	}
	totalReads := 0
	for _, g := range req.Groups {
		if g.SlotID == 0 || len(g.Reads) == 0 {
			return 0, fmt.Errorf("metastore: invalid node permission batch slot group")
		}
		totalReads += len(g.Reads)
		if totalReads > permissionBatchMaxReads {
			return 0, fmt.Errorf("metastore: node permission batch has %d reads, max %d", totalReads, permissionBatchMaxReads)
		}
	}
	return len(nodePermissionBatchRequestMagic) + len(req.Groups)*8 + totalReads*32, nil
}

func appendNodePermissionBatchRPCRequest(dst []byte, req nodePermissionBatchRPCRequest) []byte {
	dst = append(dst, nodePermissionBatchRequestMagic[:]...)
	dst = runtimeMetaAppendUvarint(dst, uint64(len(req.Groups)))
	for _, g := range req.Groups {
		dst = runtimeMetaAppendUvarint(dst, g.SlotID)
		dst = runtimeMetaAppendUvarint(dst, uint64(len(g.Reads)))
		for _, read := range g.Reads {
			dst = append(dst, byte(read.Kind))
			dst = runtimeMetaAppendString(dst, read.ChannelID)
			dst = runtimeMetaAppendVarint(dst, read.ChannelType)
			dst = runtimeMetaAppendString(dst, read.UID)
		}
	}
	return dst
}

func encodeNodePermissionBatchRPCRequest(req nodePermissionBatchRPCRequest) ([]byte, error) {
	est, err := validateAndEstimateNodePermissionBatchRPCRequest(req)
	if err != nil {
		return nil, err
	}
	dst := make([]byte, 0, est)
	return appendNodePermissionBatchRPCRequest(dst, req), nil
}

func encodeNodePermissionBatchRPCRequestOwned(req nodePermissionBatchRPCRequest) (transport.OwnedBuffer, error) {
	est, err := validateAndEstimateNodePermissionBatchRPCRequest(req)
	if err != nil {
		return transport.OwnedBuffer{}, err
	}
	rb, dst := transport.AcquireRPCRequestBuffer(est)
	encoded := appendNodePermissionBatchRPCRequest(dst, req)
	return rb.Finalize(encoded), nil
}

func decodeNodePermissionBatchRPCRequest(body []byte) (nodePermissionBatchRPCRequest, error) {
	return decodeNodePermissionBatchRPCRequestWithLease(body, nil)
}

func decodeNodePermissionBatchRPCRequestWithLease(body []byte, lease *readpool.Lease) (nodePermissionBatchRPCRequest, error) {
	if !runtimeMetaHasMagic(body, nodePermissionBatchRequestMagic[:]) {
		return nodePermissionBatchRPCRequest{}, fmt.Errorf("metastore: invalid node permission batch request codec")
	}
	offset := len(nodePermissionBatchRequestMagic)
	groupCountU64, next, err := runtimeMetaReadUvarint(body, offset)
	if err != nil {
		return nodePermissionBatchRPCRequest{}, err
	}
	offset = next
	if groupCountU64 == 0 || groupCountU64 > permissionBatchMaxReads {
		return nodePermissionBatchRPCRequest{}, fmt.Errorf("metastore: node permission batch has %d groups, max %d", groupCountU64, permissionBatchMaxReads)
	}
	groupCount, err := runtimeMetaCollectionLen(groupCountU64, len(body)-offset, "node permission batch groups")
	if err != nil {
		return nodePermissionBatchRPCRequest{}, err
	}
	req := nodePermissionBatchRPCRequest{
		Groups: permSlotReqSlicePool.MakeLen(lease, groupCount),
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
	if estReads > permissionBatchMaxReads {
		estReads = permissionBatchMaxReads
	}
	allReads := permReadSlicePool.MakeCap(lease, estReads)
	type permStrPatch struct {
		readIdx int
		isUID   bool
		start   int
		end     int
		sameAs  int // >=0 references an earlier patch's materialized span
	}
	var (
		patchesBuf [256]permStrPatch
		patches    = patchesBuf[:0]
		totalBytes int
		seenSlots  map[uint64]struct{}
	)
	if groupCount > 16 {
		seenSlots = make(map[uint64]struct{}, groupCount)
	}
	prevUIDStart, prevUIDEnd, prevUIDPatch := 0, 0, -1
	totalReads := 0
	for g := range req.Groups {
		slotID, next, err := runtimeMetaReadUvarint(body, offset)
		if err != nil {
			return nodePermissionBatchRPCRequest{}, err
		}
		if slotID == 0 {
			return nodePermissionBatchRPCRequest{}, fmt.Errorf("metastore: node permission batch slot id is zero")
		}
		if seenSlots != nil {
			if _, dup := seenSlots[slotID]; dup {
				return nodePermissionBatchRPCRequest{}, fmt.Errorf("metastore: duplicate slot %d in node permission batch", slotID)
			}
			seenSlots[slotID] = struct{}{}
		} else {
			for prev := 0; prev < g; prev++ {
				if req.Groups[prev].SlotID == slotID {
					return nodePermissionBatchRPCRequest{}, fmt.Errorf("metastore: duplicate slot %d in node permission batch", slotID)
				}
			}
		}
		offset = next

		count, next, err := runtimeMetaReadUvarint(body, offset)
		if err != nil {
			return nodePermissionBatchRPCRequest{}, err
		}
		offset = next
		if count == 0 || count > permissionBatchMaxReads {
			return nodePermissionBatchRPCRequest{}, fmt.Errorf("metastore: node permission batch slot has %d reads, max %d", count, permissionBatchMaxReads)
		}
		readCount, err := runtimeMetaCollectionLen(count, len(body)-offset, "node permission batch reads")
		if err != nil {
			return nodePermissionBatchRPCRequest{}, err
		}
		totalReads += readCount
		if totalReads > permissionBatchMaxReads {
			return nodePermissionBatchRPCRequest{}, fmt.Errorf("metastore: node permission batch has %d reads, max %d", totalReads, permissionBatchMaxReads)
		}
		startIdx := len(allReads)
		for i := 0; i < readCount; i++ {
			if offset >= len(body) {
				return nodePermissionBatchRPCRequest{}, fmt.Errorf("metastore: short node permission batch read kind")
			}
			var r PermissionMetadataRead
			r.Kind = PermissionMetadataReadKind(body[offset])
			offset++
			var chStart, chEnd int
			_, chStart, chEnd, offset, err = runtimeMetaReadStringSpan(body, offset, "")
			if err != nil {
				return nodePermissionBatchRPCRequest{}, err
			}
			if r.ChannelType, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
				return nodePermissionBatchRPCRequest{}, err
			}
			var uidStart, uidEnd int
			_, uidStart, uidEnd, offset, err = runtimeMetaReadStringSpan(body, offset, "")
			if err != nil {
				return nodePermissionBatchRPCRequest{}, err
			}
			readIdx := len(allReads)
			allReads = append(allReads, r)
			if chEnd > chStart {
				patches = append(patches, permStrPatch{readIdx: readIdx, start: chStart, end: chEnd, sameAs: -1})
				totalBytes += chEnd - chStart
			}
			if uidEnd > uidStart {
				if prevUIDPatch >= 0 && bytes.Equal(body[uidStart:uidEnd], body[prevUIDStart:prevUIDEnd]) {
					patches = append(patches, permStrPatch{readIdx: readIdx, isUID: true, sameAs: prevUIDPatch})
				} else {
					prevUIDStart, prevUIDEnd, prevUIDPatch = uidStart, uidEnd, len(patches)
					patches = append(patches, permStrPatch{readIdx: readIdx, isUID: true, start: uidStart, end: uidEnd, sameAs: -1})
					totalBytes += uidEnd - uidStart
				}
			}
		}
		req.Groups[g].SlotID = slotID
		ranges[g] = groupRange{start: startIdx, end: len(allReads)}
	}
	if offset != len(body) {
		return nodePermissionBatchRPCRequest{}, fmt.Errorf("metastore: trailing node permission batch request bytes")
	}
	if len(patches) > 0 {
		var sb strings.Builder
		sb.Grow(totalBytes)
		var (
			spanPosBuf [256]struct{ off, end int }
			spanPos    []struct{ off, end int }
		)
		if len(patches) <= len(spanPosBuf) {
			spanPos = spanPosBuf[:len(patches)]
		} else {
			spanPos = make([]struct{ off, end int }, len(patches))
		}
		for i, p := range patches {
			if p.sameAs >= 0 {
				spanPos[i] = spanPos[p.sameAs]
				continue
			}
			off := sb.Len()
			sb.Write(body[p.start:p.end])
			spanPos[i] = struct{ off, end int }{off: off, end: sb.Len()}
		}
		packed := sb.String()
		for i, p := range patches {
			s := packed[spanPos[i].off:spanPos[i].end]
			if p.isUID {
				allReads[p.readIdx].UID = s
			} else {
				allReads[p.readIdx].ChannelID = s
			}
		}
	}
	for g, rg := range ranges {
		req.Groups[g].Reads = allReads[rg.start:rg.end:rg.end]
	}
	return req, nil
}

func estimateNodePermissionBatchRPCResponseSize(resp nodePermissionBatchRPCResponse) int {
	est := len(nodePermissionBatchResponseMagic) + 16 + len(resp.Groups)*24
	for _, g := range resp.Groups {
		est += len(g.ErrorMessage)
		for i := range g.Results {
			r := &g.Results[i]
			est += 48 + len(r.Channel.ChannelID)
			if g.RuntimeIncluded && r.Runtime != nil {
				est += 80 + len(r.Runtime.ChannelID) + len(r.Runtime.WriteFenceToken) + (len(r.Runtime.Replicas)+len(r.Runtime.ISR))*10
			}
		}
	}
	return est
}

func appendNodePermissionBatchRPCResponse(dst []byte, resp nodePermissionBatchRPCResponse) ([]byte, error) {
	if len(resp.Groups) == 0 || len(resp.Groups) > permissionBatchMaxReads {
		return nil, fmt.Errorf("metastore: node permission batch response has %d groups, max %d", len(resp.Groups), permissionBatchMaxReads)
	}
	dst = append(dst, nodePermissionBatchResponseMagic[:]...)
	dst = runtimeMetaAppendUvarint(dst, uint64(len(resp.Groups)))
	for _, g := range resp.Groups {
		dst = runtimeMetaAppendUvarint(dst, g.SlotID)
		code, err := encodeNodeBatchStatusCode(g.Status)
		if err != nil {
			return nil, err
		}
		dst = append(dst, code)
		switch code {
		case nodeBatchStatusCodeNotLeader:
			dst = runtimeMetaAppendUvarint(dst, g.LeaderID)
		case nodeBatchStatusCodeError:
			dst = runtimeMetaAppendString(dst, g.ErrorMessage)
		case nodeBatchStatusCodeOK:
			var flags byte
			if g.RuntimeIncluded {
				flags |= nodePermissionGroupFlagRuntime
			}
			dst = append(dst, flags)
			dst = runtimeMetaAppendUvarint(dst, uint64(len(g.Results)))
			for _, result := range g.Results {
				if result.Err != nil {
					return nil, fmt.Errorf("metastore: node permission batch response contains local error: %w", result.Err)
				}
				if result.Found {
					dst = append(dst, 1)
					dst = appendChannel(dst, result.Channel)
				} else {
					dst = append(dst, 0)
				}
				dst = runtimeMetaAppendBool(dst, result.Value)
				if g.RuntimeIncluded {
					dst = runtimeMetaAppendMetaPtr(dst, result.Runtime)
				}
			}
		}
	}
	return dst, nil
}

func encodeNodePermissionBatchRPCResponse(resp nodePermissionBatchRPCResponse) ([]byte, error) {
	if len(resp.Groups) == 0 || len(resp.Groups) > permissionBatchMaxReads {
		return nil, fmt.Errorf("metastore: node permission batch response has %d groups, max %d", len(resp.Groups), permissionBatchMaxReads)
	}
	dst := make([]byte, 0, estimateNodePermissionBatchRPCResponseSize(resp))
	return appendNodePermissionBatchRPCResponse(dst, resp)
}

func encodeNodePermissionBatchRPCResponseOwned(resp nodePermissionBatchRPCResponse) (transport.EncodedRPCResponse, []byte, error) {
	if len(resp.Groups) == 0 || len(resp.Groups) > permissionBatchMaxReads {
		return transport.EncodedRPCResponse{}, nil, fmt.Errorf("metastore: node permission batch response has %d groups, max %d", len(resp.Groups), permissionBatchMaxReads)
	}
	rb, dst := transport.AcquireRPCResponseBuffer(estimateNodePermissionBatchRPCResponseSize(resp))
	encoded, err := appendNodePermissionBatchRPCResponse(dst, resp)
	if err != nil {
		rb.Release()
		return transport.EncodedRPCResponse{}, nil, err
	}
	if enc, ok := rb.TryFinalize(encoded); ok {
		return enc, nil, nil
	}
	return transport.EncodedRPCResponse{}, encoded, nil
}

func decodeNodePermissionBatchRPCResponse(body []byte) (nodePermissionBatchRPCResponse, error) {
	return decodeNodePermissionBatchRPCResponseWithHints(body, nil, nil)
}

func decodeNodePermissionBatchRPCResponseWithHints(
	body []byte,
	hintReads []PermissionMetadataRead,
	hintSlots []permissionSlotSlice,
) (nodePermissionBatchRPCResponse, error) {
	return decodeNodePermissionBatchRPCResponseWithHintsLease(body, hintReads, hintSlots, nil)
}

func decodeNodePermissionBatchRPCResponseWithHintsLease(
	body []byte,
	hintReads []PermissionMetadataRead,
	hintSlots []permissionSlotSlice,
	lease *readpool.Lease,
) (nodePermissionBatchRPCResponse, error) {
	if !runtimeMetaHasMagic(body, nodePermissionBatchResponseMagic[:]) {
		return nodePermissionBatchRPCResponse{}, fmt.Errorf("metastore: invalid node permission batch response codec")
	}
	offset := len(nodePermissionBatchResponseMagic)
	groupCountU64, next, err := runtimeMetaReadUvarint(body, offset)
	if err != nil {
		return nodePermissionBatchRPCResponse{}, err
	}
	offset = next
	if groupCountU64 == 0 || groupCountU64 > permissionBatchMaxReads {
		return nodePermissionBatchRPCResponse{}, fmt.Errorf("metastore: node permission batch response has %d groups, max %d", groupCountU64, permissionBatchMaxReads)
	}
	groupCount, err := runtimeMetaCollectionLen(groupCountU64, len(body)-offset, "node permission batch reply groups")
	if err != nil {
		return nodePermissionBatchRPCResponse{}, err
	}
	resp := nodePermissionBatchRPCResponse{
		Groups: permSlotReplySlicePool.MakeLen(lease, groupCount),
	}
	// Pre-allocate flat result, runtime, and uint64 pools across all slot groups when caller hints match.
	var (
		allResults    []PermissionMetadataReadResult
		allRuntime    []metadb.ChannelRuntimeMeta
		resCursor     int
		rtCursor      int
		u64Arena      = runtimeUint64Arena{lease: lease}
		patchStack    [128]wireStringPatch
		patches       = patchStack[:0]
		totalStrBytes int
	)
	if len(hintSlots) == groupCount && len(hintReads) > 0 {
		totalHintReads := 0
		totalHintConv := 0
		for _, sl := range hintSlots {
			totalHintReads += len(sl.indices)
			for _, idx := range sl.indices {
				if idx >= 0 && idx < len(hintReads) && hintReads[idx].Kind == PermissionMetadataReadConversation {
					totalHintConv++
				}
			}
		}
		if totalHintReads > 0 && totalHintReads <= permissionBatchMaxReads {
			allResults = permResultSlicePool.MakeLen(lease, totalHintReads)
		}
		if totalHintConv > 0 && totalHintConv <= permissionBatchMaxReads {
			allRuntime = runtimeMetaSlicePool.MakeLen(lease, totalHintConv)
			u64Arena.reserve(totalHintConv * 6)
		}
	}
	totalResults := 0
	runtimeOpts := runtimeMetaEncodeOptions{includeWriteFence: true, includeRouteGeneration: true}
	for g := range resp.Groups {
		slotID, next, err := runtimeMetaReadUvarint(body, offset)
		if err != nil {
			return nodePermissionBatchRPCResponse{}, err
		}
		if slotID == 0 {
			return nodePermissionBatchRPCResponse{}, fmt.Errorf("metastore: node permission batch reply slot id is zero")
		}
		offset = next
		if offset >= len(body) {
			return nodePermissionBatchRPCResponse{}, fmt.Errorf("metastore: short node permission batch reply status")
		}
		statusCode := body[offset]
		offset++
		status, err := decodeNodeBatchStatusCode(statusCode)
		if err != nil {
			return nodePermissionBatchRPCResponse{}, err
		}
		reply := &resp.Groups[g]
		reply.SlotID = slotID
		reply.Status = status
		switch statusCode {
		case nodeBatchStatusCodeNotLeader:
			if reply.LeaderID, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
				return nodePermissionBatchRPCResponse{}, err
			}
		case nodeBatchStatusCodeError:
			if reply.ErrorMessage, offset, err = runtimeMetaReadString(body, offset); err != nil {
				return nodePermissionBatchRPCResponse{}, err
			}
		case nodeBatchStatusCodeOK:
			if offset >= len(body) {
				return nodePermissionBatchRPCResponse{}, fmt.Errorf("metastore: short node permission batch reply flags")
			}
			flags := body[offset]
			offset++
			if flags&^nodePermissionGroupFlagRuntime != 0 {
				return nodePermissionBatchRPCResponse{}, fmt.Errorf("metastore: invalid node permission batch reply flags %d", flags)
			}
			reply.RuntimeIncluded = flags&nodePermissionGroupFlagRuntime != 0
			count, next, err := runtimeMetaReadUvarint(body, offset)
			if err != nil {
				return nodePermissionBatchRPCResponse{}, err
			}
			offset = next
			if count > permissionBatchMaxReads {
				return nodePermissionBatchRPCResponse{}, fmt.Errorf("metastore: node permission batch response has %d results, max %d", count, permissionBatchMaxReads)
			}
			resultCount, err := runtimeMetaCollectionLen(count, len(body)-offset, "node permission batch results")
			if err != nil {
				return nodePermissionBatchRPCResponse{}, err
			}
			totalResults += resultCount
			if totalResults > permissionBatchMaxReads {
				return nodePermissionBatchRPCResponse{}, fmt.Errorf("metastore: node permission batch response total %d results exceeds max %d", totalResults, permissionBatchMaxReads)
			}
			var results []PermissionMetadataReadResult
			if resCursor+resultCount <= len(allResults) {
				results = allResults[resCursor : resCursor+resultCount]
				resCursor += resultCount
			} else {
				results = make([]PermissionMetadataReadResult, resultCount)
			}
			var groupIndices []int
			if g < len(hintSlots) && uint64(hintSlots[g].slotID) == slotID && len(hintSlots[g].indices) == resultCount {
				groupIndices = hintSlots[g].indices
			}
			var runtimePool []metadb.ChannelRuntimeMeta
			runtimeUsed := 0
			for i := range results {
				var expectedChannelID string
				if i < len(groupIndices) {
					if idx := groupIndices[i]; idx >= 0 && idx < len(hintReads) {
						expectedChannelID = hintReads[idx].ChannelID
					}
				}
				marker, next, err := runtimeMetaReadMarker(body, offset, "channel")
				if err != nil {
					return nodePermissionBatchRPCResponse{}, err
				}
				offset = next
				chPatchIdx := -1
				if marker != 0 {
					var chStart, chEnd int
					if offset, chStart, chEnd, err = readChannelSpans(body, offset, expectedChannelID, &results[i].Channel); err != nil {
						return nodePermissionBatchRPCResponse{}, err
					}
					if chStart < chEnd {
						chPatchIdx = len(patches)
						patches = append(patches, wireStringPatch{dst: &results[i].Channel.ChannelID, start: chStart, end: chEnd})
						totalStrBytes += chEnd - chStart
					}
					results[i].Found = true
				}
				if results[i].Value, offset, err = runtimeMetaReadBool(body, offset); err != nil {
					return nodePermissionBatchRPCResponse{}, err
				}
				if reply.RuntimeIncluded {
					rMarker, next, err := runtimeMetaReadMarker(body, offset, "runtime meta")
					if err != nil {
						return nodePermissionBatchRPCResponse{}, err
					}
					offset = next
					if rMarker != 0 {
						var metaDst *metadb.ChannelRuntimeMeta
						if rtCursor < len(allRuntime) {
							metaDst = &allRuntime[rtCursor]
							rtCursor++
						} else {
							if runtimePool == nil {
								runtimePool = make([]metadb.ChannelRuntimeMeta, resultCount-i)
							}
							metaDst = &runtimePool[runtimeUsed]
							runtimeUsed++
						}
						next, spans, err := runtimeMetaReadMetaSpans(body, offset, runtimeOpts, expectedChannelID, metaDst, &u64Arena)
						if err != nil {
							return nodePermissionBatchRPCResponse{}, err
						}
						offset = next
						if spans.chStart < spans.chEnd {
							if chPatchIdx >= 0 && bytes.Equal(body[spans.chStart:spans.chEnd], body[patches[chPatchIdx].start:patches[chPatchIdx].end]) {
								patches[chPatchIdx].alias = &metaDst.ChannelID
							} else {
								patches = append(patches, wireStringPatch{dst: &metaDst.ChannelID, start: spans.chStart, end: spans.chEnd})
								totalStrBytes += spans.chEnd - spans.chStart
							}
						}
						if spans.wfStart < spans.wfEnd {
							patches = append(patches, wireStringPatch{dst: &metaDst.WriteFenceToken, start: spans.wfStart, end: spans.wfEnd})
							totalStrBytes += spans.wfEnd - spans.wfStart
						}
						results[i].Runtime = metaDst
					}
				}
			}
			reply.Results = results
		}
	}
	if offset != len(body) {
		return nodePermissionBatchRPCResponse{}, fmt.Errorf("metastore: trailing node permission batch response bytes")
	}
	materializeWireStringPatches(body, patches, totalStrBytes)
	return resp, nil
}
