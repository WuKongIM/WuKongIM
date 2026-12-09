package proxy

import (
	"context"
	"errors"
	"fmt"
	"sort"

	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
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

func (s *Store) readChannelRuntimeMetadataBatchNodeGrouped(ctx context.Context, keys []metadb.ChannelKey) ([]ChannelRuntimeMetaReadResult, error) {
	if len(keys) == 0 {
		return []ChannelRuntimeMetaReadResult{}, nil
	}
	if len(keys) > runtimeMetaBatchMaxReads {
		return nil, fmt.Errorf("%w: runtime metadata batch has %d reads, max %d", metadb.ErrInvalidArgument, len(keys), runtimeMetaBatchMaxReads)
	}
	results := make([]ChannelRuntimeMetaReadResult, len(keys))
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
		flatIndicesStack [256]int
		offsetsStack     [32]int
		writePosStack    [32]int
		flatIndices      []int
		offsets          []int
		writePos         []int
	)
	if validCount <= len(flatIndicesStack) {
		flatIndices = flatIndicesStack[:validCount]
	} else {
		flatIndices = make([]int, validCount)
	}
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
		localSlotsBuf [32]runtimeMetaSlotSlice
		localSlots    = localSlotsBuf[:0]
		fallbackSlots []runtimeMetaSlotSlice
	)
	type remoteNodeBucket struct {
		nodeID multiraft.NodeID
		slots  []runtimeMetaSlotSlice
	}
	var remoteBucketsBuf [8]remoteNodeBucket
	remoteBuckets := remoteBucketsBuf[:0]
	for i, slotID := range slotIDs {
		sl := runtimeMetaSlotSlice{
			slotID:  slotID,
			indices: flatIndices[offsets[i] : offsets[i]+slotCounts[i]],
		}
		leader, err := s.cluster.LeaderOf(slotID)
		switch {
		case err == nil && s.cluster.IsLocal(leader):
			localSlots = append(localSlots, sl)
		case err == nil && leader != 0:
			found := -1
			for bi := range remoteBuckets {
				if remoteBuckets[bi].nodeID == leader {
					found = bi
					break
				}
			}
			if found < 0 {
				remoteBuckets = append(remoteBuckets, remoteNodeBucket{nodeID: leader, slots: make([]runtimeMetaSlotSlice, 0, 8)})
				found = len(remoteBuckets) - 1
			}
			remoteBuckets[found].slots = append(remoteBuckets[found].slots, sl)
		default:
			fallbackSlots = append(fallbackSlots, sl)
		}
	}

	var tasksBuf [16]runtimeMetaNodeTask
	tasks := tasksBuf[:0]
	if len(localSlots) > 0 {
		tasks = append(tasks, runtimeMetaNodeTask{local: true, slots: localSlots})
	}
	if len(remoteBuckets) > 0 {
		if len(remoteBuckets) > 1 {
			sort.Slice(remoteBuckets, func(i, j int) bool { return remoteBuckets[i].nodeID < remoteBuckets[j].nodeID })
		}
		for _, bucket := range remoteBuckets {
			tasks = append(tasks, runtimeMetaNodeTask{nodeID: bucket.nodeID, slots: bucket.slots})
		}
	}
	for _, fb := range fallbackSlots {
		tasks = append(tasks, runtimeMetaNodeTask{fallback: true, slots: []runtimeMetaSlotSlice{fb}})
	}

	runSlotMetadataBatchWorkers(goruntimeregistry.TaskSlotRuntimeMetaBatch, len(tasks), func(taskIdx int) {
		task := tasks[taskIdx]
		if task.local {
			s.runLocalRuntimeMetaSlots(ctx, keys, task.slots, results)
			return
		}
		if task.fallback || len(task.slots) == 1 {
			s.runSingleRemoteRuntimeMetaSlot(ctx, keys, task.slots[0], results)
			return
		}
		s.runNodeRemoteRuntimeMetaSlots(ctx, keys, task.nodeID, task.slots, results)
	})
	return results, nil
}

func (s *Store) runLocalRuntimeMetaSlots(
	ctx context.Context,
	keys []metadb.ChannelKey,
	slots []runtimeMetaSlotSlice,
	results []ChannelRuntimeMetaReadResult,
) {
	for _, sl := range slots {
		if !s.shouldServeSlotLocally(sl.slotID) {
			s.runSingleRemoteRuntimeMetaSlot(ctx, keys, sl, results)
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
			meta, err := s.db.ForHashSlot(hashSlot).GetChannelRuntimeMeta(ctx, key.ChannelID, key.ChannelType)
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
	results []ChannelRuntimeMetaReadResult,
) {
	slotKeys := make([]metadb.ChannelKey, len(sl.indices))
	for i, idx := range sl.indices {
		slotKeys[i] = keys[idx]
	}
	metasByKey, err := s.batchGetChannelRuntimeMetaAuthoritative(ctx, sl.slotID, slotKeys)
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
	results []ChannelRuntimeMetaReadResult,
) {
	totalSlotKeys := 0
	for _, sl := range slots {
		totalSlotKeys += len(sl.indices)
	}
	flatSlotKeys := make([]metadb.ChannelKey, totalSlotKeys)
	reqGroups := make([]nodeRuntimeMetaBatchSlotRequest, len(slots))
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

	payload, err := encodeNodeRuntimeMetaBatchRPCRequest(nodeRuntimeMetaBatchRPCRequest{Groups: reqGroups})
	if err != nil {
		for _, sl := range slots {
			for _, idx := range sl.indices {
				results[idx] = ChannelRuntimeMetaReadResult{Err: err}
			}
		}
		return
	}

	body, err := s.cluster.RPCService(ctx, nodeID, slots[0].slotID, nodeRuntimeMetaBatchRPCServiceID, payload)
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
			s.runSingleRemoteRuntimeMetaSlot(ctx, keys, sl, results)
		}
		return
	}

	resp, err := decodeNodeRuntimeMetaBatchRPCResponseWithHints(body, keys, slots)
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
			s.runRuntimeMetaSlotFallback(ctx, keys, sl, reqGroups[i].Keys, multiraft.NodeID(groupReply.LeaderID), nodeID, results)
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
	results []ChannelRuntimeMetaReadResult,
) {
	if hintLeader != 0 && hintLeader != avoidNode {
		if s.cluster.IsLocal(hintLeader) {
			s.runLocalRuntimeMetaSlots(ctx, keys, []runtimeMetaSlotSlice{sl}, results)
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
	s.runSingleRemoteRuntimeMetaSlot(ctx, keys, sl, results)
}

func (s *Store) handleNodeRuntimeMetaBatchRPC(ctx context.Context, body []byte) ([]byte, error) {
	req, err := decodeNodeRuntimeMetaBatchRPCRequest(body)
	if err != nil {
		return nil, err
	}
	totalKeys := 0
	for _, g := range req.Groups {
		totalKeys += len(g.Keys)
	}
	allMetas := make([]*metadb.ChannelRuntimeMeta, totalKeys)
	allPool := make([]metadb.ChannelRuntimeMeta, totalKeys)
	metaCursor := 0
	poolUsed := 0
	resp := nodeRuntimeMetaBatchRPCResponse{
		Groups: make([]nodeRuntimeMetaBatchSlotReply, len(req.Groups)),
	}
	for i, g := range req.Groups {
		metas := allMetas[metaCursor : metaCursor+len(g.Keys)]
		metaCursor += len(g.Keys)
		if err := ctx.Err(); err != nil {
			return nil, err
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
				return nil, err
			}
			if key.ChannelID == "" {
				slotErr = metadb.ErrInvalidArgument
				break
			}
			hashSlot := hashSlotForKey(s.cluster, key.ChannelID)
			meta, err := s.db.ForHashSlot(hashSlot).GetChannelRuntimeMeta(ctx, key.ChannelID, key.ChannelType)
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
	return encodeNodeRuntimeMetaBatchRPCResponse(resp)
}

func encodeNodeRuntimeMetaBatchRPCRequest(req nodeRuntimeMetaBatchRPCRequest) ([]byte, error) {
	if len(req.Groups) == 0 || len(req.Groups) > runtimeMetaBatchMaxReads {
		return nil, fmt.Errorf("%w: node runtime metadata batch has %d groups, max %d", metadb.ErrInvalidArgument, len(req.Groups), runtimeMetaBatchMaxReads)
	}
	totalKeys := 0
	for _, g := range req.Groups {
		if g.SlotID == 0 || len(g.Keys) == 0 {
			return nil, fmt.Errorf("%w: invalid node runtime metadata batch slot group", metadb.ErrInvalidArgument)
		}
		totalKeys += len(g.Keys)
		if totalKeys > runtimeMetaBatchMaxReads {
			return nil, fmt.Errorf("%w: node runtime metadata batch has %d reads, max %d", metadb.ErrInvalidArgument, totalKeys, runtimeMetaBatchMaxReads)
		}
	}
	dst := make([]byte, 0, len(nodeRuntimeMetaBatchRequestMagic)+len(req.Groups)*8+totalKeys*24)
	dst = append(dst, nodeRuntimeMetaBatchRequestMagic[:]...)
	dst = runtimeMetaAppendUvarint(dst, uint64(len(req.Groups)))
	for _, g := range req.Groups {
		dst = runtimeMetaAppendUvarint(dst, g.SlotID)
		dst = runtimeMetaAppendChannelKeys(dst, g.Keys)
	}
	return dst, nil
}

func decodeNodeRuntimeMetaBatchRPCRequest(body []byte) (nodeRuntimeMetaBatchRPCRequest, error) {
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
		Groups: make([]nodeRuntimeMetaBatchSlotRequest, groupCount),
	}
	totalKeys := 0
	seenSlots := make(map[uint64]struct{}, groupCount)
	for g := range req.Groups {
		slotID, next, err := runtimeMetaReadUvarint(body, offset)
		if err != nil {
			return nodeRuntimeMetaBatchRPCRequest{}, err
		}
		if slotID == 0 {
			return nodeRuntimeMetaBatchRPCRequest{}, fmt.Errorf("metastore: node runtime metadata batch slot id is zero")
		}
		if _, dup := seenSlots[slotID]; dup {
			return nodeRuntimeMetaBatchRPCRequest{}, fmt.Errorf("metastore: duplicate slot %d in node runtime metadata batch", slotID)
		}
		seenSlots[slotID] = struct{}{}
		offset = next

		keys, next, err := runtimeMetaReadChannelKeys(body, offset)
		if err != nil {
			return nodeRuntimeMetaBatchRPCRequest{}, err
		}
		offset = next
		if len(keys) == 0 {
			return nodeRuntimeMetaBatchRPCRequest{}, fmt.Errorf("metastore: empty slot %d in node runtime metadata batch", slotID)
		}
		totalKeys += len(keys)
		if totalKeys > runtimeMetaBatchMaxReads {
			return nodeRuntimeMetaBatchRPCRequest{}, fmt.Errorf("%w: node runtime metadata batch has %d reads, max %d", metadb.ErrInvalidArgument, totalKeys, runtimeMetaBatchMaxReads)
		}
		req.Groups[g] = nodeRuntimeMetaBatchSlotRequest{SlotID: slotID, Keys: keys}
	}
	if offset != len(body) {
		return nodeRuntimeMetaBatchRPCRequest{}, fmt.Errorf("metastore: trailing node runtime metadata batch request bytes")
	}
	return req, nil
}

func encodeNodeRuntimeMetaBatchRPCResponse(resp nodeRuntimeMetaBatchRPCResponse) ([]byte, error) {
	if len(resp.Groups) == 0 || len(resp.Groups) > runtimeMetaBatchMaxReads {
		return nil, fmt.Errorf("metastore: node runtime metadata batch response has %d groups, max %d", len(resp.Groups), runtimeMetaBatchMaxReads)
	}
	est := len(nodeRuntimeMetaBatchResponseMagic) + len(resp.Groups)*8
	for _, g := range resp.Groups {
		est += len(g.Metas) * 48
	}
	opts := runtimeMetaEncodeOptions{includeWriteFence: true, includeRouteGeneration: true}
	dst := make([]byte, 0, est)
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

func decodeNodeRuntimeMetaBatchRPCResponse(body []byte) (nodeRuntimeMetaBatchRPCResponse, error) {
	return decodeNodeRuntimeMetaBatchRPCResponseWithHints(body, nil, nil)
}

func decodeNodeRuntimeMetaBatchRPCResponseWithHints(
	body []byte,
	hintKeys []metadb.ChannelKey,
	hintSlots []runtimeMetaSlotSlice,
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
		Groups: make([]nodeRuntimeMetaBatchSlotReply, groupCount),
	}
	var (
		allMetas   []*metadb.ChannelRuntimeMeta
		allPool    []metadb.ChannelRuntimeMeta
		metaCursor int
		poolCursor int
	)
	if len(hintSlots) == groupCount && len(hintKeys) > 0 {
		totalHint := 0
		for _, sl := range hintSlots {
			totalHint += len(sl.indices)
		}
		if totalHint > 0 && totalHint <= runtimeMetaBatchMaxReads {
			allMetas = make([]*metadb.ChannelRuntimeMeta, totalHint)
			allPool = make([]metadb.ChannelRuntimeMeta, totalHint)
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
				metas = make([]*metadb.ChannelRuntimeMeta, metaCount)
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
				meta, next, err := runtimeMetaReadMetaExpected(body, offset, opts, expectedChannelID)
				if err != nil {
					return nodeRuntimeMetaBatchRPCResponse{}, err
				}
				offset = next
				if poolCursor < len(allPool) {
					allPool[poolCursor] = meta
					metas[j] = &allPool[poolCursor]
					poolCursor++
				} else {
					if pool == nil {
						pool = make([]metadb.ChannelRuntimeMeta, metaCount-j)
					}
					pool[used] = meta
					metas[j] = &pool[used]
					used++
				}
			}
			reply.Metas = metas
		}
	}
	if offset != len(body) {
		return nodeRuntimeMetaBatchRPCResponse{}, fmt.Errorf("metastore: trailing node runtime metadata batch response bytes")
	}
	return resp, nil
}
