package proxy

import (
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

const nodeRuntimeMetaBatchRPCServiceID uint8 = clusternet.RPCNodeRuntimeMetadataBatch

var (
	nodeRuntimeMetaBatchRequestMagic  = [...]byte{'W', 'K', 'N', 'M', '1'}
	nodeRuntimeMetaBatchResponseMagic = [...]byte{'W', 'K', 'N', 'R', '1'}
)

type nodeRuntimeMetaBatchRPCRequest struct {
	Groups []nodeRuntimeMetaBatchSlotRequest
}

type nodeRuntimeMetaBatchSlotRequest struct {
	SlotID uint64
	Keys   []metadb.ChannelKey
}

type nodeRuntimeMetaBatchRPCResponse struct {
	Groups []nodeRuntimeMetaBatchSlotReply
}

type nodeRuntimeMetaBatchSlotReply struct {
	SlotID       uint64
	Status       string
	LeaderID     uint64
	ErrorMessage string
	Metas        []*metadb.ChannelRuntimeMeta
}

type runtimeMetaSlotSlice struct {
	slotID  multiraft.SlotID
	indices []int
}

type runtimeMetaNodeTask struct {
	local    bool
	fallback bool
	nodeID   multiraft.NodeID
	slots    []runtimeMetaSlotSlice
}

func (s *Store) readChannelRuntimeMetadataBatchNodeGrouped(ctx context.Context, keys []metadb.ChannelKey, readOnly bool) ([]ChannelRuntimeMetaReadResult, error) {
	if len(keys) == 0 {
		return []ChannelRuntimeMetaReadResult{}, nil
	}
	if len(keys) > runtimeMetaBatchMaxReads {
		return nil, fmt.Errorf("%w: runtime metadata batch has %d reads, max %d", metadb.ErrInvalidArgument, len(keys), runtimeMetaBatchMaxReads)
	}
	lease := readpool.FromContext(ctx)
	results := runtimeMetaResultSlicePool.MakeLen(lease, len(keys))
	if s == nil || s.cluster == nil || s.db == nil {
		return nil, fmt.Errorf("metastore: runtime metadata batch store not ready")
	}

	// Two-pass flat grouping avoids repeated slice growth and avoids building
	// intermediate key maps for local Slots. Small batches stay on stack.
	var (
		slotOfStack     [256]multiraft.SlotID
		slotIDsStack    [32]multiraft.SlotID
		slotCountsStack [32]int
		slotOf          []multiraft.SlotID
		slotIDs         []multiraft.SlotID
		slotCounts      []int
		slotPos         map[multiraft.SlotID]int
	)
	if len(keys) <= len(slotOfStack) {
		slotOf = slotOfStack[:len(keys)]
	} else {
		slotOf = make([]multiraft.SlotID, len(keys))
	}
	slotIDs = slotIDsStack[:0]
	slotCounts = slotCountsStack[:0]
	validCount := 0
	for i, key := range keys {
		if key.ChannelID == "" {
			results[i].Err = metadb.ErrInvalidArgument
			continue
		}
		slotID := s.cluster.SlotForKey(key.ChannelID)
		if slotID == 0 {
			results[i].Err = errSlotNotFound
			continue
		}
		slotOf[i] = slotID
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
		return results, nil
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
	for i, slotID := range slotOf {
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
		flatIndices[writePos[pos]] = i
		writePos[pos]++
	}

	var (
		slotClassStack  [32]int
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

	allSlots := runtimeMetaSlotSlicePool.MakeLen(lease, len(slotIDs))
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
		sl := runtimeMetaSlotSlice{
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
			s.runLocalRuntimeMetaSlots(ctx, keys, allSlots[:localCount], readOnly, results)
		case len(remoteBuckets) == 1:
			b := remoteBuckets[0]
			slots := allSlots[b.offset : b.offset+b.count]
			if len(slots) == 1 {
				s.runSingleRemoteRuntimeMetaSlot(ctx, keys, slots[0], readOnly, results)
			} else {
				s.runNodeRemoteRuntimeMetaSlots(ctx, keys, b.nodeID, slots, readOnly, results)
			}
		default:
			s.runSingleRemoteRuntimeMetaSlot(ctx, keys, allSlots[fallbackStart], readOnly, results)
		}
		return results, nil
	}

	tasks := make([]runtimeMetaNodeTask, 0, taskCount)
	if localCount > 0 {
		tasks = append(tasks, runtimeMetaNodeTask{local: true, slots: allSlots[:localCount]})
	}
	for _, b := range remoteBuckets {
		tasks = append(tasks, runtimeMetaNodeTask{nodeID: b.nodeID, slots: allSlots[b.offset : b.offset+b.count]})
	}
	for i := 0; i < fallbackCount; i++ {
		pos := fallbackStart + i
		tasks = append(tasks, runtimeMetaNodeTask{fallback: true, slots: allSlots[pos : pos+1]})
	}
	s.executeRuntimeMetaNodeTasks(ctx, keys, tasks, readOnly, results)
	return results, nil
}

func (s *Store) executeRuntimeMetaNodeTasks(
	ctx context.Context,
	keys []metadb.ChannelKey,
	tasks []runtimeMetaNodeTask,
	readOnly bool,
	results []ChannelRuntimeMetaReadResult,
) {
	s.runSlotMetadataBatchWorkers(goruntimeregistry.TaskSlotRuntimeMetaBatch, len(tasks), func(taskIdx int) {
		task := tasks[taskIdx]
		if task.local {
			s.runLocalRuntimeMetaSlots(ctx, keys, task.slots, readOnly, results)
			return
		}
		if task.fallback || len(task.slots) == 1 {
			s.runSingleRemoteRuntimeMetaSlot(ctx, keys, task.slots[0], readOnly, results)
			return
		}
		s.runNodeRemoteRuntimeMetaSlots(ctx, keys, task.nodeID, task.slots, readOnly, results)
	})
}

func (s *Store) runLocalRuntimeMetaSlots(
	ctx context.Context,
	keys []metadb.ChannelKey,
	slots []runtimeMetaSlotSlice,
	readOnly bool,
	results []ChannelRuntimeMetaReadResult,
) {
	for _, sl := range slots {
		if !s.shouldServeSlotLocally(sl.slotID) {
			s.runSingleRemoteRuntimeMetaSlot(ctx, keys, sl, readOnly, results)
			continue
		}
		for _, idx := range sl.indices {
			if err := ctx.Err(); err != nil {
				for _, rem := range sl.indices {
					results[rem] = ChannelRuntimeMetaReadResult{Err: err}
				}
				break
			}
			key := keys[idx]
			hashSlot := hashSlotForKey(s.cluster, key.ChannelID)
			shard := s.db.ForHashSlot(hashSlot)
			var (
				meta metadb.ChannelRuntimeMeta
				err  error
			)
			if readOnly {
				meta, err = shard.GetChannelRuntimeMetaReadOnly(ctx, key.ChannelID, key.ChannelType)
			} else {
				meta, err = shard.GetChannelRuntimeMeta(ctx, key.ChannelID, key.ChannelType)
			}
			if err != nil {
				results[idx] = ChannelRuntimeMetaReadResult{Err: err}
				continue
			}
			results[idx] = ChannelRuntimeMetaReadResult{Meta: meta}
		}
	}
}

func (s *Store) runSingleRemoteRuntimeMetaSlot(
	ctx context.Context,
	keys []metadb.ChannelKey,
	sl runtimeMetaSlotSlice,
	readOnly bool,
	results []ChannelRuntimeMetaReadResult,
) {
	slotKeys := make([]metadb.ChannelKey, len(sl.indices))
	for i, idx := range sl.indices {
		slotKeys[i] = keys[idx]
	}
	metasByKey, err := s.batchGetChannelRuntimeMetaAuthoritative(ctx, sl.slotID, slotKeys, readOnly)
	if err != nil {
		for _, idx := range sl.indices {
			results[idx] = ChannelRuntimeMetaReadResult{Err: err}
		}
		return
	}
	for _, idx := range sl.indices {
		meta, ok := metasByKey[keys[idx]]
		if !ok {
			results[idx] = ChannelRuntimeMetaReadResult{Err: metadb.ErrNotFound}
			continue
		}
		results[idx] = ChannelRuntimeMetaReadResult{Meta: meta}
	}
}

func (s *Store) runNodeRemoteRuntimeMetaSlots(
	ctx context.Context,
	keys []metadb.ChannelKey,
	nodeID multiraft.NodeID,
	slots []runtimeMetaSlotSlice,
	readOnly bool,
	results []ChannelRuntimeMetaReadResult,
) {
	totalSlotKeys := 0
	for _, sl := range slots {
		totalSlotKeys += len(sl.indices)
	}
	lease := readpool.FromContext(ctx)
	flatSlotKeys := channelKeySlicePool.MakeLen(lease, totalSlotKeys)
	reqGroups := runtimeMetaSlotReqSlicePool.MakeLen(lease, len(slots))
	keyCursor := 0
	for i, sl := range slots {
		slotKeys := flatSlotKeys[keyCursor : keyCursor+len(sl.indices)]
		keyCursor += len(sl.indices)
		for j, idx := range sl.indices {
			slotKeys[j] = keys[idx]
		}
		reqGroups[i] = nodeRuntimeMetaBatchSlotRequest{
			SlotID: uint64(sl.slotID),
			Keys:   slotKeys,
		}
	}

	reqBuf, err := encodeNodeRuntimeMetaBatchRPCRequestOwned(nodeRuntimeMetaBatchRPCRequest{Groups: reqGroups})
	if err != nil {
		for _, sl := range slots {
			for _, idx := range sl.indices {
				results[idx] = ChannelRuntimeMetaReadResult{Err: err}
			}
		}
		return
	}

	respBuf, err := callSlotRPCServiceOwnedBuffer(ctx, s.cluster, nodeID, slots[0].slotID, nodeRuntimeMetaBatchRPCServiceID, reqBuf)
	if err != nil {
		if ctx.Err() != nil {
			for _, sl := range slots {
				for _, idx := range sl.indices {
					results[idx] = ChannelRuntimeMetaReadResult{Err: err}
				}
			}
			return
		}
		// Rolling-upgrade fallback on ErrServiceNotFound or unreachable node.
		for _, sl := range slots {
			s.runSingleRemoteRuntimeMetaSlot(ctx, keys, sl, readOnly, results)
		}
		return
	}

	resp, err := decodeNodeRuntimeMetaBatchRPCResponseWithHintsLease(respBuf.Bytes(), keys, slots, lease)
	respBuf.Release()
	if err != nil || len(resp.Groups) != len(slots) {
		if err == nil {
			err = fmt.Errorf("metastore: node runtime metadata batch returned %d groups for %d slots", len(resp.Groups), len(slots))
		}
		for _, sl := range slots {
			for _, idx := range sl.indices {
				results[idx] = ChannelRuntimeMetaReadResult{Err: err}
			}
		}
		return
	}

	for i, groupReply := range resp.Groups {
		sl := slots[i]
		if groupReply.SlotID != uint64(sl.slotID) {
			mismatch := fmt.Errorf("metastore: node runtime metadata batch group %d slot mismatch %d != %d", i, groupReply.SlotID, sl.slotID)
			for _, idx := range sl.indices {
				results[idx] = ChannelRuntimeMetaReadResult{Err: mismatch}
			}
			continue
		}
		switch groupReply.Status {
		case rpcStatusOK:
			if len(groupReply.Metas) != len(sl.indices) {
				mismatch := fmt.Errorf("metastore: node runtime metadata batch returned %d metas for %d keys", len(groupReply.Metas), len(sl.indices))
				for _, idx := range sl.indices {
					results[idx] = ChannelRuntimeMetaReadResult{Err: mismatch}
				}
				continue
			}
			for j, idx := range sl.indices {
				if groupReply.Metas[j] == nil {
					results[idx] = ChannelRuntimeMetaReadResult{Err: metadb.ErrNotFound}
					continue
				}
				results[idx] = ChannelRuntimeMetaReadResult{Meta: *groupReply.Metas[j]}
			}
		case rpcStatusStaleRoute:
			for _, idx := range sl.indices {
				results[idx] = ChannelRuntimeMetaReadResult{Err: ErrReadStaleRoute}
			}
		case rpcStatusInvalidArgument:
			for _, idx := range sl.indices {
				results[idx] = ChannelRuntimeMetaReadResult{Err: metadb.ErrInvalidArgument}
			}
		case rpcStatusError:
			msg := groupReply.ErrorMessage
			if msg == "" {
				msg = "metastore: remote runtime metadata batch slot error"
			}
			slotErr := errors.New(msg)
			for _, idx := range sl.indices {
				results[idx] = ChannelRuntimeMetaReadResult{Err: slotErr}
			}
		case rpcStatusNotLeader, rpcStatusNoLeader, rpcStatusNoSlot:
			s.runRuntimeMetaSlotFallback(ctx, keys, sl, reqGroups[i].Keys, multiraft.NodeID(groupReply.LeaderID), nodeID, readOnly, results)
		default:
			unexpected := fmt.Errorf("metastore: unexpected node runtime metadata batch status %q", groupReply.Status)
			for _, idx := range sl.indices {
				results[idx] = ChannelRuntimeMetaReadResult{Err: unexpected}
			}
		}
	}
}

func (s *Store) runRuntimeMetaSlotFallback(
	ctx context.Context,
	keys []metadb.ChannelKey,
	sl runtimeMetaSlotSlice,
	slotKeys []metadb.ChannelKey,
	hintLeader multiraft.NodeID,
	avoidNode multiraft.NodeID,
	readOnly bool,
	results []ChannelRuntimeMetaReadResult,
) {
	if hintLeader != 0 && hintLeader != avoidNode {
		if s.cluster.IsLocal(hintLeader) {
			s.runLocalRuntimeMetaSlots(ctx, keys, []runtimeMetaSlotSlice{sl}, readOnly, results)
			return
		}
		payload, err := encodeRuntimeMetaRPCRequestBinary(runtimeMetaRPCRequest{
			Op:           runtimeMetaRPCBatchGet,
			SlotID:       uint64(sl.slotID),
			Keys:         slotKeys,
			CodecVersion: 3,
		})
		if err == nil {
			body, rpcErr := s.cluster.RPCService(ctx, hintLeader, sl.slotID, runtimeMetaRPCServiceID, payload)
			if rpcErr == nil {
				resp, decErr := decodeRuntimeMetaRPCResponse(body)
				if decErr == nil && resp.Status == rpcStatusOK {
					metasByKey := make(map[metadb.ChannelKey]metadb.ChannelRuntimeMeta, len(resp.Metas))
					for _, meta := range resp.Metas {
						metasByKey[metadb.ChannelKey{ChannelID: meta.ChannelID, ChannelType: meta.ChannelType}] = meta
					}
					for _, idx := range sl.indices {
						meta, ok := metasByKey[keys[idx]]
						if !ok {
							results[idx] = ChannelRuntimeMetaReadResult{Err: metadb.ErrNotFound}
							continue
						}
						results[idx] = ChannelRuntimeMetaReadResult{Meta: meta}
					}
					return
				}
			}
		}
	}
	s.runSingleRemoteRuntimeMetaSlot(ctx, keys, sl, readOnly, results)
}

func (s *Store) handleNodeRuntimeMetaBatchRPC(ctx context.Context, body []byte) ([]byte, error) {
	lease, reqCtx := readpool.WithContext(ctx)
	defer lease.Release()
	resp, err := s.executeNodeRuntimeMetaBatchRPC(reqCtx, body)
	if err != nil {
		return nil, err
	}
	return encodeNodeRuntimeMetaBatchRPCResponse(resp)
}

func (s *Store) handleNodeRuntimeMetaBatchRPCOwned(ctx context.Context, body []byte) (transport.EncodedRPCResponse, []byte, error) {
	lease, reqCtx := readpool.WithContext(ctx)
	defer lease.Release()
	resp, err := s.executeNodeRuntimeMetaBatchRPC(reqCtx, body)
	if err != nil {
		return transport.EncodedRPCResponse{}, nil, err
	}
	return encodeNodeRuntimeMetaBatchRPCResponseOwned(resp)
}

func (s *Store) executeNodeRuntimeMetaBatchRPC(ctx context.Context, body []byte) (nodeRuntimeMetaBatchRPCResponse, error) {
	lease := readpool.FromContext(ctx)
	req, err := decodeNodeRuntimeMetaBatchRPCRequestWithLease(body, lease)
	if err != nil {
		return nodeRuntimeMetaBatchRPCResponse{}, err
	}
	totalKeys := 0
	for _, g := range req.Groups {
		totalKeys += len(g.Keys)
	}
	allMetas := runtimeMetaPtrSlicePool.MakeLen(lease, totalKeys)
	allPool := runtimeMetaSlicePool.MakeLen(lease, totalKeys)
	metaCursor := 0
	poolUsed := 0
	resp := nodeRuntimeMetaBatchRPCResponse{
		Groups: runtimeMetaSlotReplySlicePool.MakeLen(lease, len(req.Groups)),
	}
	for i, g := range req.Groups {
		metas := allMetas[metaCursor : metaCursor+len(g.Keys)]
		metaCursor += len(g.Keys)
		if err := ctx.Err(); err != nil {
			return nodeRuntimeMetaBatchRPCResponse{}, err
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

		var slotErr error
		for j, key := range g.Keys {
			if err := ctx.Err(); err != nil {
				return nodeRuntimeMetaBatchRPCResponse{}, err
			}
			if key.ChannelID == "" {
				slotErr = metadb.ErrInvalidArgument
				break
			}
			hashSlot := hashSlotForKey(s.cluster, key.ChannelID)
			meta, err := s.db.ForHashSlot(hashSlot).GetChannelRuntimeMetaReadOnly(ctx, key.ChannelID, key.ChannelType)
			if errors.Is(err, metadb.ErrNotFound) {
				continue
			}
			if err != nil {
				slotErr = err
				break
			}
			allPool[poolUsed] = meta
			metas[j] = &allPool[poolUsed]
			poolUsed++
		}
		if slotErr != nil {
			switch {
			case errors.Is(slotErr, metadb.ErrInvalidArgument):
				reply.Status = rpcStatusInvalidArgument
			default:
				reply.Status = rpcStatusError
				reply.ErrorMessage = slotErr.Error()
			}
			continue
		}
		reply.Status = rpcStatusOK
		reply.Metas = metas
	}
	return resp, nil
}

func validateAndEstimateNodeRuntimeMetaBatchRPCRequest(req nodeRuntimeMetaBatchRPCRequest) (int, error) {
	if len(req.Groups) == 0 || len(req.Groups) > runtimeMetaBatchMaxReads {
		return 0, fmt.Errorf("%w: node runtime metadata batch has %d groups, max %d", metadb.ErrInvalidArgument, len(req.Groups), runtimeMetaBatchMaxReads)
	}
	totalKeys := 0
	for _, g := range req.Groups {
		if g.SlotID == 0 || len(g.Keys) == 0 {
			return 0, fmt.Errorf("%w: invalid node runtime metadata batch slot group", metadb.ErrInvalidArgument)
		}
		totalKeys += len(g.Keys)
		if totalKeys > runtimeMetaBatchMaxReads {
			return 0, fmt.Errorf("%w: node runtime metadata batch has %d reads, max %d", metadb.ErrInvalidArgument, totalKeys, runtimeMetaBatchMaxReads)
		}
	}
	return len(nodeRuntimeMetaBatchRequestMagic) + len(req.Groups)*8 + totalKeys*24, nil
}

func appendNodeRuntimeMetaBatchRPCRequest(dst []byte, req nodeRuntimeMetaBatchRPCRequest) []byte {
	dst = append(dst, nodeRuntimeMetaBatchRequestMagic[:]...)
	dst = runtimeMetaAppendUvarint(dst, uint64(len(req.Groups)))
	for _, g := range req.Groups {
		dst = runtimeMetaAppendUvarint(dst, g.SlotID)
		dst = runtimeMetaAppendChannelKeys(dst, g.Keys)
	}
	return dst
}

func encodeNodeRuntimeMetaBatchRPCRequest(req nodeRuntimeMetaBatchRPCRequest) ([]byte, error) {
	est, err := validateAndEstimateNodeRuntimeMetaBatchRPCRequest(req)
	if err != nil {
		return nil, err
	}
	dst := make([]byte, 0, est)
	return appendNodeRuntimeMetaBatchRPCRequest(dst, req), nil
}

func encodeNodeRuntimeMetaBatchRPCRequestOwned(req nodeRuntimeMetaBatchRPCRequest) (transport.OwnedBuffer, error) {
	est, err := validateAndEstimateNodeRuntimeMetaBatchRPCRequest(req)
	if err != nil {
		return transport.OwnedBuffer{}, err
	}
	rb, dst := transport.AcquireRPCRequestBuffer(est)
	encoded := appendNodeRuntimeMetaBatchRPCRequest(dst, req)
	return rb.Finalize(encoded), nil
}

func decodeNodeRuntimeMetaBatchRPCRequest(body []byte) (nodeRuntimeMetaBatchRPCRequest, error) {
	return decodeNodeRuntimeMetaBatchRPCRequestWithLease(body, nil)
}

func decodeNodeRuntimeMetaBatchRPCRequestWithLease(body []byte, lease *readpool.Lease) (nodeRuntimeMetaBatchRPCRequest, error) {
	if !runtimeMetaHasMagic(body, nodeRuntimeMetaBatchRequestMagic[:]) {
		return nodeRuntimeMetaBatchRPCRequest{}, fmt.Errorf("metastore: invalid node runtime metadata batch request codec")
	}
	offset := len(nodeRuntimeMetaBatchRequestMagic)
	groupCountU64, next, err := runtimeMetaReadUvarint(body, offset)
	if err != nil {
		return nodeRuntimeMetaBatchRPCRequest{}, err
	}
	offset = next
	if groupCountU64 == 0 || groupCountU64 > runtimeMetaBatchMaxReads {
		return nodeRuntimeMetaBatchRPCRequest{}, fmt.Errorf("%w: node runtime metadata batch has %d groups, max %d", metadb.ErrInvalidArgument, groupCountU64, runtimeMetaBatchMaxReads)
	}
	groupCount, err := runtimeMetaCollectionLen(groupCountU64, len(body)-offset, "node runtime meta groups")
	if err != nil {
		return nodeRuntimeMetaBatchRPCRequest{}, err
	}
	req := nodeRuntimeMetaBatchRPCRequest{
		Groups: runtimeMetaSlotReqSlicePool.MakeLen(lease, groupCount),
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
	estKeys := len(body) / 16
	if estKeys < groupCount {
		estKeys = groupCount
	}
	if estKeys > runtimeMetaBatchMaxReads {
		estKeys = runtimeMetaBatchMaxReads
	}
	allKeys := channelKeySlicePool.MakeCap(lease, estKeys)
	type keyStrPatch struct {
		keyIdx int
		start  int
		end    int
	}
	var (
		patchesBuf [256]keyStrPatch
		patches    = patchesBuf[:0]
		totalBytes int
		seenSlots  map[uint64]struct{}
	)
	if groupCount > 16 {
		seenSlots = make(map[uint64]struct{}, groupCount)
	}
	totalKeys := 0
	for g := range req.Groups {
		slotID, next, err := runtimeMetaReadUvarint(body, offset)
		if err != nil {
			return nodeRuntimeMetaBatchRPCRequest{}, err
		}
		if slotID == 0 {
			return nodeRuntimeMetaBatchRPCRequest{}, fmt.Errorf("metastore: node runtime metadata batch slot id is zero")
		}
		if seenSlots != nil {
			if _, dup := seenSlots[slotID]; dup {
				return nodeRuntimeMetaBatchRPCRequest{}, fmt.Errorf("metastore: duplicate slot %d in node runtime metadata batch", slotID)
			}
			seenSlots[slotID] = struct{}{}
		} else {
			for prev := 0; prev < g; prev++ {
				if req.Groups[prev].SlotID == slotID {
					return nodeRuntimeMetaBatchRPCRequest{}, fmt.Errorf("metastore: duplicate slot %d in node runtime metadata batch", slotID)
				}
			}
		}
		offset = next

		count, next, err := runtimeMetaReadUvarint(body, offset)
		if err != nil {
			return nodeRuntimeMetaBatchRPCRequest{}, err
		}
		offset = next
		if count > runtimeMetaBatchMaxReads {
			return nodeRuntimeMetaBatchRPCRequest{}, fmt.Errorf("%w: runtime metadata batch has %d reads, max %d", metadb.ErrInvalidArgument, count, runtimeMetaBatchMaxReads)
		}
		keysLen, err := runtimeMetaCollectionLen(count, len(body)-offset, "runtime meta keys")
		if err != nil {
			return nodeRuntimeMetaBatchRPCRequest{}, err
		}
		if keysLen == 0 {
			return nodeRuntimeMetaBatchRPCRequest{}, fmt.Errorf("metastore: empty slot %d in node runtime metadata batch", slotID)
		}
		totalKeys += keysLen
		if totalKeys > runtimeMetaBatchMaxReads {
			return nodeRuntimeMetaBatchRPCRequest{}, fmt.Errorf("%w: node runtime metadata batch has %d reads, max %d", metadb.ErrInvalidArgument, totalKeys, runtimeMetaBatchMaxReads)
		}
		startIdx := len(allKeys)
		for i := 0; i < keysLen; i++ {
			var (
				chStart, chEnd int
				chType         int64
			)
			_, chStart, chEnd, offset, err = runtimeMetaReadStringSpan(body, offset, "")
			if err != nil {
				return nodeRuntimeMetaBatchRPCRequest{}, err
			}
			if chType, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
				return nodeRuntimeMetaBatchRPCRequest{}, err
			}
			keyIdx := len(allKeys)
			allKeys = append(allKeys, metadb.ChannelKey{ChannelType: chType})
			if chEnd > chStart {
				patches = append(patches, keyStrPatch{keyIdx: keyIdx, start: chStart, end: chEnd})
				totalBytes += chEnd - chStart
			}
		}
		req.Groups[g].SlotID = slotID
		ranges[g] = groupRange{start: startIdx, end: len(allKeys)}
	}
	if offset != len(body) {
		return nodeRuntimeMetaBatchRPCRequest{}, fmt.Errorf("metastore: trailing node runtime metadata batch request bytes")
	}
	if len(patches) > 0 {
		var sb strings.Builder
		sb.Grow(totalBytes)
		for _, p := range patches {
			sb.Write(body[p.start:p.end])
		}
		packed := sb.String()
		pos := 0
		for _, p := range patches {
			n := p.end - p.start
			allKeys[p.keyIdx].ChannelID = packed[pos : pos+n]
			pos += n
		}
	}
	for g, rg := range ranges {
		req.Groups[g].Keys = allKeys[rg.start:rg.end:rg.end]
	}
	return req, nil
}

func estimateNodeRuntimeMetaBatchRPCResponseSize(resp nodeRuntimeMetaBatchRPCResponse) int {
	est := len(nodeRuntimeMetaBatchResponseMagic) + 16 + len(resp.Groups)*24
	for _, g := range resp.Groups {
		est += len(g.ErrorMessage)
		for _, meta := range g.Metas {
			if meta == nil {
				est += 1
				continue
			}
			est += 96 + len(meta.ChannelID) + len(meta.WriteFenceToken) + (len(meta.Replicas)+len(meta.ISR))*10
		}
	}
	return est
}

func appendNodeRuntimeMetaBatchRPCResponse(dst []byte, resp nodeRuntimeMetaBatchRPCResponse) ([]byte, error) {
	if len(resp.Groups) == 0 || len(resp.Groups) > runtimeMetaBatchMaxReads {
		return nil, fmt.Errorf("metastore: node runtime metadata batch response has %d groups, max %d", len(resp.Groups), runtimeMetaBatchMaxReads)
	}
	opts := runtimeMetaEncodeOptions{includeWriteFence: true, includeRouteGeneration: true}
	dst = append(dst, nodeRuntimeMetaBatchResponseMagic[:]...)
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
			dst = runtimeMetaAppendUvarint(dst, uint64(len(g.Metas)))
			for _, meta := range g.Metas {
				dst = runtimeMetaAppendMetaPtrWithOptions(dst, meta, opts)
			}
		}
	}
	return dst, nil
}

func encodeNodeRuntimeMetaBatchRPCResponse(resp nodeRuntimeMetaBatchRPCResponse) ([]byte, error) {
	if len(resp.Groups) == 0 || len(resp.Groups) > runtimeMetaBatchMaxReads {
		return nil, fmt.Errorf("metastore: node runtime metadata batch response has %d groups, max %d", len(resp.Groups), runtimeMetaBatchMaxReads)
	}
	dst := make([]byte, 0, estimateNodeRuntimeMetaBatchRPCResponseSize(resp))
	return appendNodeRuntimeMetaBatchRPCResponse(dst, resp)
}

func encodeNodeRuntimeMetaBatchRPCResponseOwned(resp nodeRuntimeMetaBatchRPCResponse) (transport.EncodedRPCResponse, []byte, error) {
	if len(resp.Groups) == 0 || len(resp.Groups) > runtimeMetaBatchMaxReads {
		return transport.EncodedRPCResponse{}, nil, fmt.Errorf("metastore: node runtime metadata batch response has %d groups, max %d", len(resp.Groups), runtimeMetaBatchMaxReads)
	}
	rb, dst := transport.AcquireRPCResponseBuffer(estimateNodeRuntimeMetaBatchRPCResponseSize(resp))
	encoded, err := appendNodeRuntimeMetaBatchRPCResponse(dst, resp)
	if err != nil {
		rb.Release()
		return transport.EncodedRPCResponse{}, nil, err
	}
	if enc, ok := rb.TryFinalize(encoded); ok {
		return enc, nil, nil
	}
	return transport.EncodedRPCResponse{}, encoded, nil
}

func decodeNodeRuntimeMetaBatchRPCResponse(body []byte) (nodeRuntimeMetaBatchRPCResponse, error) {
	return decodeNodeRuntimeMetaBatchRPCResponseWithHints(body, nil, nil)
}

func decodeNodeRuntimeMetaBatchRPCResponseWithHints(
	body []byte,
	hintKeys []metadb.ChannelKey,
	hintSlots []runtimeMetaSlotSlice,
) (nodeRuntimeMetaBatchRPCResponse, error) {
	return decodeNodeRuntimeMetaBatchRPCResponseWithHintsLease(body, hintKeys, hintSlots, nil)
}

func decodeNodeRuntimeMetaBatchRPCResponseWithHintsLease(
	body []byte,
	hintKeys []metadb.ChannelKey,
	hintSlots []runtimeMetaSlotSlice,
	lease *readpool.Lease,
) (nodeRuntimeMetaBatchRPCResponse, error) {
	if !runtimeMetaHasMagic(body, nodeRuntimeMetaBatchResponseMagic[:]) {
		return nodeRuntimeMetaBatchRPCResponse{}, fmt.Errorf("metastore: invalid node runtime metadata batch response codec")
	}
	offset := len(nodeRuntimeMetaBatchResponseMagic)
	groupCountU64, next, err := runtimeMetaReadUvarint(body, offset)
	if err != nil {
		return nodeRuntimeMetaBatchRPCResponse{}, err
	}
	offset = next
	if groupCountU64 == 0 || groupCountU64 > runtimeMetaBatchMaxReads {
		return nodeRuntimeMetaBatchRPCResponse{}, fmt.Errorf("metastore: node runtime metadata batch response has %d groups, max %d", groupCountU64, runtimeMetaBatchMaxReads)
	}
	groupCount, err := runtimeMetaCollectionLen(groupCountU64, len(body)-offset, "node runtime meta reply groups")
	if err != nil {
		return nodeRuntimeMetaBatchRPCResponse{}, err
	}
	resp := nodeRuntimeMetaBatchRPCResponse{
		Groups: runtimeMetaSlotReplySlicePool.MakeLen(lease, groupCount),
	}
	var (
		allMetas      []*metadb.ChannelRuntimeMeta
		allPool       []metadb.ChannelRuntimeMeta
		metaCursor    int
		poolCursor    int
		u64Arena      = runtimeUint64Arena{lease: lease}
		patchStack    [128]wireStringPatch
		patches       = patchStack[:0]
		totalStrBytes int
	)
	if len(hintSlots) == groupCount && len(hintKeys) > 0 {
		totalHint := 0
		for _, sl := range hintSlots {
			totalHint += len(sl.indices)
		}
		if totalHint > 0 && totalHint <= runtimeMetaBatchMaxReads {
			allMetas = runtimeMetaPtrSlicePool.MakeLen(lease, totalHint)
			allPool = runtimeMetaSlicePool.MakeLen(lease, totalHint)
			u64Arena.reserve(totalHint * 6)
		}
	}
	totalMetas := 0
	opts := runtimeMetaEncodeOptions{includeWriteFence: true, includeRouteGeneration: true}
	for g := range resp.Groups {
		slotID, next, err := runtimeMetaReadUvarint(body, offset)
		if err != nil {
			return nodeRuntimeMetaBatchRPCResponse{}, err
		}
		if slotID == 0 {
			return nodeRuntimeMetaBatchRPCResponse{}, fmt.Errorf("metastore: node runtime metadata batch reply slot id is zero")
		}
		offset = next
		if offset >= len(body) {
			return nodeRuntimeMetaBatchRPCResponse{}, fmt.Errorf("metastore: short node runtime metadata batch reply status")
		}
		statusCode := body[offset]
		offset++
		status, err := decodeNodeBatchStatusCode(statusCode)
		if err != nil {
			return nodeRuntimeMetaBatchRPCResponse{}, err
		}
		reply := &resp.Groups[g]
		reply.SlotID = slotID
		reply.Status = status
		switch statusCode {
		case nodeBatchStatusCodeNotLeader:
			if reply.LeaderID, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
				return nodeRuntimeMetaBatchRPCResponse{}, err
			}
		case nodeBatchStatusCodeError:
			if reply.ErrorMessage, offset, err = runtimeMetaReadString(body, offset); err != nil {
				return nodeRuntimeMetaBatchRPCResponse{}, err
			}
		case nodeBatchStatusCodeOK:
			count, next, err := runtimeMetaReadUvarint(body, offset)
			if err != nil {
				return nodeRuntimeMetaBatchRPCResponse{}, err
			}
			offset = next
			if count > runtimeMetaBatchMaxReads {
				return nodeRuntimeMetaBatchRPCResponse{}, fmt.Errorf("metastore: node runtime metadata batch response has %d metas, max %d", count, runtimeMetaBatchMaxReads)
			}
			metaCount, err := runtimeMetaCollectionLen(count, len(body)-offset, "node runtime meta reply items")
			if err != nil {
				return nodeRuntimeMetaBatchRPCResponse{}, err
			}
			totalMetas += metaCount
			if totalMetas > runtimeMetaBatchMaxReads {
				return nodeRuntimeMetaBatchRPCResponse{}, fmt.Errorf("metastore: node runtime metadata batch response total %d metas exceeds max %d", totalMetas, runtimeMetaBatchMaxReads)
			}
			var metas []*metadb.ChannelRuntimeMeta
			if metaCursor+metaCount <= len(allMetas) {
				metas = allMetas[metaCursor : metaCursor+metaCount]
				metaCursor += metaCount
			} else {
				metas = runtimeMetaPtrSlicePool.MakeLen(lease, metaCount)
			}
			var groupIndices []int
			if g < len(hintSlots) && uint64(hintSlots[g].slotID) == slotID && len(hintSlots[g].indices) == metaCount {
				groupIndices = hintSlots[g].indices
			}
			var pool []metadb.ChannelRuntimeMeta
			used := 0
			for j := range metas {
				marker, next, err := runtimeMetaReadMarker(body, offset, "runtime meta")
				if err != nil {
					return nodeRuntimeMetaBatchRPCResponse{}, err
				}
				offset = next
				if marker == 0 {
					continue
				}
				var expectedChannelID string
				if j < len(groupIndices) {
					if idx := groupIndices[j]; idx >= 0 && idx < len(hintKeys) {
						expectedChannelID = hintKeys[idx].ChannelID
					}
				}
				var metaDst *metadb.ChannelRuntimeMeta
				if poolCursor < len(allPool) {
					metaDst = &allPool[poolCursor]
					poolCursor++
				} else {
					if pool == nil {
						pool = runtimeMetaSlicePool.MakeLen(lease, metaCount-j)
					}
					metaDst = &pool[used]
					used++
				}
				next, spans, err := runtimeMetaReadMetaSpans(body, offset, opts, expectedChannelID, metaDst, &u64Arena)
				if err != nil {
					return nodeRuntimeMetaBatchRPCResponse{}, err
				}
				offset = next
				if spans.chStart < spans.chEnd {
					patches = append(patches, wireStringPatch{dst: &metaDst.ChannelID, start: spans.chStart, end: spans.chEnd})
					totalStrBytes += spans.chEnd - spans.chStart
				}
				if spans.wfStart < spans.wfEnd {
					patches = append(patches, wireStringPatch{dst: &metaDst.WriteFenceToken, start: spans.wfStart, end: spans.wfEnd})
					totalStrBytes += spans.wfEnd - spans.wfStart
				}
				metas[j] = metaDst
			}
			reply.Metas = metas
		}
	}
	if offset != len(body) {
		return nodeRuntimeMetaBatchRPCResponse{}, fmt.Errorf("metastore: trailing node runtime metadata batch response bytes")
	}
	materializeWireStringPatches(body, patches, totalStrBytes)
	return resp, nil
}
