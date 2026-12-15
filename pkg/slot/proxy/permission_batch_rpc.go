package proxy

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
)

const (
	permissionBatchRPCServiceID = clusternet.RPCSlotPermissionMetadataBatch
	permissionBatchMaxReads     = 4096
	permissionBatchSlotWorkers  = 4
)

var (
	permissionBatchRequestMagic         = [...]byte{'W', 'K', 'P', 'Q', 1}
	permissionBatchResponseMagic        = [...]byte{'W', 'K', 'P', 'S', 1}
	permissionBatchRuntimeResponseMagic = [...]byte{'W', 'K', 'P', 'S', 2}
)

// PermissionMetadataReadKind identifies one raw permission fact.
type PermissionMetadataReadKind uint8

const (
	PermissionMetadataReadChannel PermissionMetadataReadKind = iota + 1
	PermissionMetadataReadSubscriberContains
	PermissionMetadataReadSubscriberHasAny
	// PermissionMetadataReadConversation reads lifecycle and runtime routing at one owner.
	PermissionMetadataReadConversation
	// PermissionMetadataReadUserSendPolicy reads the UID-owned sending restriction.
	PermissionMetadataReadUserSendPolicy
	// PermissionMetadataReadAgentGroupMember reads orthogonal AgentGroup (12) member attributes.
	PermissionMetadataReadAgentGroupMember
)

// PermissionMetadataRead is one channel-owned authoritative lookup.
type PermissionMetadataRead struct {
	Kind        PermissionMetadataReadKind
	ChannelID   string
	ChannelType int64
	UID         string
}

// PermissionMetadataReadResult aligns with one PermissionMetadataRead.
type PermissionMetadataReadResult struct {
	PersonDirectoryFence metadb.PersonDirectoryAppendFence `json:"PersonDirectoryFence,omitzero"`
	UserPolicy           metadb.SendBanResult
	Channel              metadb.Channel
	AgentMember          metadb.AgentGroupMember `json:"AgentMember,omitzero"`
	// Runtime is present only for an existing runtime in a conversation metadata read.
	Runtime *metadb.ChannelRuntimeMeta
	Found   bool
	Value   bool
	Err     error
}

type permissionBatchRPCRequest struct {
	SlotID uint64
	Reads  []PermissionMetadataRead
}

type permissionBatchRPCResponse struct {
	// RuntimeIncluded distinguishes an explicit compound reply from a legacy reply.
	RuntimeIncluded bool
	Status          string
	LeaderID        uint64
	Results         []PermissionMetadataReadResult
}

func (r permissionBatchRPCResponse) rpcStatus() string { return r.Status }

func (r permissionBatchRPCResponse) rpcLeaderID() uint64 { return r.LeaderID }

// ReadPermissionMetadataBatch groups raw facts by physical Slot and coalesces
// same-leader Slots into one node-scoped binary RPC while preserving input
// alignment. A Slot-local failure affects only reads owned by that Slot.
func (s *Store) ReadPermissionMetadataBatch(ctx context.Context, reads []PermissionMetadataRead) []PermissionMetadataReadResult {
	return s.readPermissionMetadataBatchNodeGrouped(ctx, reads, false)
}

// ReadPermissionMetadataBatchReadOnly matches ReadPermissionMetadataBatch while
// borrowing cached immutable runtime Replicas/ISR slices on local cache hits.
// Callers must treat returned Runtime Replicas and ISR slices as read-only.
func (s *Store) ReadPermissionMetadataBatchReadOnly(ctx context.Context, reads []PermissionMetadataRead) []PermissionMetadataReadResult {
	return s.readPermissionMetadataBatchNodeGrouped(ctx, reads, true)
}

type slotMetadataBatchDispatch struct {
	next       atomic.Uint64
	groupCount int
	run        func(int)
	wg         sync.WaitGroup
	// workerFn binds runWorker once per pooled dispatcher so SafeGo spawns
	// allocate zero per-call worker or WaitGroup closures.
	workerFn func()
}

var slotMetadataBatchDispatchPool = sync.Pool{
	New: func() any {
		d := &slotMetadataBatchDispatch{}
		d.workerFn = d.runWorker
		return d
	},
}

func (d *slotMetadataBatchDispatch) runLoop() {
	for {
		index := int(d.next.Add(1) - 1)
		if index >= d.groupCount {
			return
		}
		d.run(index)
	}
}

func (d *slotMetadataBatchDispatch) runWorker() {
	defer d.wg.Done()
	d.runLoop()
}

func (s *Store) runSlotMetadataBatchWorkers(task goruntimeregistry.TaskID, groupCount int, run func(int)) {
	if s == nil {
		runSlotMetadataBatchWorkers(task, groupCount, run)
		return
	}
	workers := min(groupCount, permissionBatchSlotWorkers)
	if workers <= 1 {
		for i := 0; i < groupCount; i++ {
			run(i)
		}
		return
	}
	pool := &s.permissionBatchWorkers
	if task == goruntimeregistry.TaskSlotRuntimeMetaBatch {
		pool = &s.runtimeMetaBatchWorkers
	}
	d := slotMetadataBatchDispatchPool.Get().(*slotMetadataBatchDispatch)
	d.next.Store(0)
	d.groupCount = groupCount
	d.run = run
	d.wg.Add(workers - 1)
	defer func() {
		d.wg.Wait()
		d.run = nil
		d.groupCount = 0
		slotMetadataBatchDispatchPool.Put(d)
	}()
	for range workers - 1 {
		pool.dispatch(task, d)
	}
	d.runLoop()
}

func runSlotMetadataBatchWorkers(task goruntimeregistry.TaskID, groupCount int, run func(int)) {
	workers := min(groupCount, permissionBatchSlotWorkers)
	if workers <= 1 {
		for i := 0; i < groupCount; i++ {
			run(i)
		}
		return
	}
	d := slotMetadataBatchDispatchPool.Get().(*slotMetadataBatchDispatch)
	d.next.Store(0)
	d.groupCount = groupCount
	d.run = run
	d.wg.Add(workers - 1)
	defer func() {
		d.wg.Wait()
		d.run = nil
		d.groupCount = 0
		slotMetadataBatchDispatchPool.Put(d)
	}()
	for range workers - 1 {
		goruntimeregistry.SafeGo(nil, task, d.workerFn)
	}
	d.runLoop()
}

func permissionMetadataErrorResults(results []PermissionMetadataReadResult, err error) []PermissionMetadataReadResult {
	for i := range results {
		results[i].Err = err
	}
	return results
}

func (s *Store) readPermissionMetadataGroup(ctx context.Context, slotID multiraft.SlotID, reads []PermissionMetadataRead, readOnly bool) ([]PermissionMetadataReadResult, error) {
	if s.shouldServeSlotLocally(slotID) {
		return s.readPermissionMetadataLocalMode(ctx, slotID, reads, readOnly)
	}
	payload, err := encodePermissionBatchRPCRequest(permissionBatchRPCRequest{SlotID: uint64(slotID), Reads: reads})
	if err != nil {
		return nil, err
	}
	resp, err := callAuthoritativeRPC(ctx, s, slotID, permissionBatchRPCServiceID, payload, decodePermissionBatchRPCResponse)
	if err != nil {
		return nil, err
	}
	if permissionReadsIncludeRuntime(reads) && !resp.RuntimeIncluded {
		return nil, fmt.Errorf("%w: conversation runtime metadata missing from reply", metadb.ErrCorruptValue)
	}
	return resp.Results, nil
}

func (s *Store) handlePermissionBatchRPC(ctx context.Context, body []byte) ([]byte, error) {
	req, err := decodePermissionBatchRPCRequest(body)
	if err != nil {
		return nil, err
	}
	slotID := multiraft.SlotID(req.SlotID)
	if statusBody, handled, err := s.handleAuthoritativeRPC(slotID, func(status string, leaderID uint64) ([]byte, error) {
		return encodePermissionBatchRPCResponse(permissionBatchRPCResponse{Status: status, LeaderID: leaderID})
	}); handled || err != nil {
		return statusBody, err
	}
	results, err := s.readPermissionMetadataLocalMode(ctx, slotID, req.Reads, true)
	if err != nil {
		return nil, err
	}
	return encodePermissionBatchRPCResponse(permissionBatchRPCResponse{Status: rpcStatusOK, Results: results, RuntimeIncluded: permissionReadsIncludeRuntime(req.Reads)})
}

func (s *Store) readPermissionMetadataLocal(ctx context.Context, slotID multiraft.SlotID, reads []PermissionMetadataRead) ([]PermissionMetadataReadResult, error) {
	return s.readPermissionMetadataLocalMode(ctx, slotID, reads, false)
}

func (s *Store) readPermissionMetadataLocalMode(ctx context.Context, slotID multiraft.SlotID, reads []PermissionMetadataRead, readOnly bool) ([]PermissionMetadataReadResult, error) {
	// Compound routing facts are usable only while their serving ownership stays
	// unchanged. Ordinary permission-only reads retain their existing contract.
	compound := permissionReadsIncludeRuntime(reads)
	revision := uint64(0)
	var leader multiraft.NodeID
	if compound {
		var err error
		revision = s.cluster.HashSlotTableVersion()
		leader, err = s.cluster.LeaderOf(slotID)
		if err != nil {
			return nil, err
		}
		if !s.cluster.IsLocal(leader) {
			return nil, ErrReadStaleRoute
		}
	}
	results := make([]PermissionMetadataReadResult, len(reads))
	var runtimePool []metadb.ChannelRuntimeMeta
	if compound {
		runtimePool = make([]metadb.ChannelRuntimeMeta, len(reads))
	}
	runtimeUsed := 0
	for i, read := range reads {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if read.ChannelID == "" || s.cluster.SlotForKey(read.ChannelID) != slotID {
			return nil, fmt.Errorf("metastore: permission read %d is not owned by slot %d", i, slotID)
		}
		hashSlot := hashSlotForKey(s.cluster, read.ChannelID)
		shard := s.db.ForHashSlot(hashSlot)
		switch read.Kind {
		case PermissionMetadataReadChannel, PermissionMetadataReadConversation:
			channel, err := shard.GetChannel(ctx, read.ChannelID, read.ChannelType)
			if err != nil && !errors.Is(err, metadb.ErrNotFound) {
				return nil, err
			}
			results[i].Channel = channel
			results[i].Found = err == nil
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
					return nil, metaErr
				}
				if metaErr == nil {
					runtimePool[runtimeUsed] = meta
					results[i].Runtime = &runtimePool[runtimeUsed]
					runtimeUsed++
				}
			}
		case PermissionMetadataReadSubscriberContains:
			value, err := shard.ContainsSubscriber(ctx, read.ChannelID, read.ChannelType, read.UID)
			if err != nil {
				return nil, err
			}
			results[i].Value = value
		case PermissionMetadataReadSubscriberHasAny:
			value, err := shard.HasSubscribers(ctx, read.ChannelID, read.ChannelType)
			if err != nil {
				return nil, err
			}
			results[i].Value = value
		default:
			return nil, fmt.Errorf("metastore: unknown permission read kind %d", read.Kind)
		}
	}
	if compound {
		current, err := s.cluster.LeaderOf(slotID)
		if err != nil || current != leader || !s.cluster.IsLocal(current) || revision != s.cluster.HashSlotTableVersion() {
			return nil, ErrReadStaleRoute
		}
		for _, read := range reads {
			if s.cluster.SlotForKey(read.ChannelID) != slotID {
				return nil, ErrReadStaleRoute
			}
		}
	}
	return results, nil
}

func permissionReadsIncludeRuntime(reads []PermissionMetadataRead) bool {
	for _, read := range reads {
		if read.Kind == PermissionMetadataReadConversation {
			return true
		}
	}
	return false
}

func encodePermissionBatchRPCRequest(req permissionBatchRPCRequest) ([]byte, error) {
	if len(req.Reads) > permissionBatchMaxReads {
		return nil, fmt.Errorf("metastore: permission batch has %d reads, max %d", len(req.Reads), permissionBatchMaxReads)
	}
	dst := make([]byte, 0, len(permissionBatchRequestMagic)+len(req.Reads)*32)
	dst = append(dst, permissionBatchRequestMagic[:]...)
	dst = runtimeMetaAppendUvarint(dst, req.SlotID)
	dst = runtimeMetaAppendUvarint(dst, uint64(len(req.Reads)))
	for _, read := range req.Reads {
		dst = append(dst, byte(read.Kind))
		dst = runtimeMetaAppendString(dst, read.ChannelID)
		dst = runtimeMetaAppendVarint(dst, read.ChannelType)
		dst = runtimeMetaAppendString(dst, read.UID)
	}
	return dst, nil
}

func decodePermissionBatchRPCRequest(body []byte) (permissionBatchRPCRequest, error) {
	if !runtimeMetaHasMagic(body, permissionBatchRequestMagic[:]) {
		return permissionBatchRPCRequest{}, fmt.Errorf("metastore: invalid permission batch request codec")
	}
	offset := len(permissionBatchRequestMagic)
	var req permissionBatchRPCRequest
	var err error
	if req.SlotID, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
		return permissionBatchRPCRequest{}, err
	}
	count, next, err := runtimeMetaReadUvarint(body, offset)
	if err != nil {
		return permissionBatchRPCRequest{}, err
	}
	offset = next
	if count > permissionBatchMaxReads {
		return permissionBatchRPCRequest{}, fmt.Errorf("metastore: permission batch has %d reads, max %d", count, permissionBatchMaxReads)
	}
	readCount, err := runtimeMetaCollectionLen(count, len(body)-offset, "permission batch reads")
	if err != nil {
		return permissionBatchRPCRequest{}, err
	}
	req.Reads = make([]PermissionMetadataRead, readCount)
	for i := range req.Reads {
		if offset >= len(body) {
			return permissionBatchRPCRequest{}, fmt.Errorf("metastore: short permission batch read kind")
		}
		req.Reads[i].Kind = PermissionMetadataReadKind(body[offset])
		offset++
		if req.Reads[i].ChannelID, offset, err = runtimeMetaReadString(body, offset); err != nil {
			return permissionBatchRPCRequest{}, err
		}
		if req.Reads[i].ChannelType, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
			return permissionBatchRPCRequest{}, err
		}
		if req.Reads[i].UID, offset, err = runtimeMetaReadString(body, offset); err != nil {
			return permissionBatchRPCRequest{}, err
		}
	}
	if offset != len(body) {
		return permissionBatchRPCRequest{}, fmt.Errorf("metastore: trailing permission batch request bytes")
	}
	return req, nil
}

func encodePermissionBatchRPCResponse(resp permissionBatchRPCResponse) ([]byte, error) {
	dst := make([]byte, 0, len(permissionBatchResponseMagic)+len(resp.Results)*32)
	if resp.RuntimeIncluded {
		dst = append(dst, permissionBatchRuntimeResponseMagic[:]...)
	} else {
		dst = append(dst, permissionBatchResponseMagic[:]...)
	}
	dst = runtimeMetaAppendString(dst, resp.Status)
	dst = runtimeMetaAppendUvarint(dst, resp.LeaderID)
	dst = runtimeMetaAppendUvarint(dst, uint64(len(resp.Results)))
	for _, result := range resp.Results {
		if result.Err != nil {
			return nil, fmt.Errorf("metastore: permission batch response contains local error: %w", result.Err)
		}
		if result.Found {
			channel := result.Channel
			dst = appendChannelPtr(dst, &channel)
		} else {
			dst = appendChannelPtr(dst, nil)
		}
		dst = runtimeMetaAppendBool(dst, result.Value)
		if resp.RuntimeIncluded {
			dst = runtimeMetaAppendMetaPtr(dst, result.Runtime)
		}
	}
	return dst, nil
}

func decodePermissionBatchRPCResponse(body []byte) (permissionBatchRPCResponse, error) {
	runtimeIncluded := runtimeMetaHasMagic(body, permissionBatchRuntimeResponseMagic[:])
	if !runtimeIncluded && !runtimeMetaHasMagic(body, permissionBatchResponseMagic[:]) {
		return permissionBatchRPCResponse{}, fmt.Errorf("metastore: invalid permission batch response codec")
	}
	offset := len(permissionBatchResponseMagic)
	resp := permissionBatchRPCResponse{RuntimeIncluded: runtimeIncluded}
	var err error
	if resp.Status, offset, err = runtimeMetaReadString(body, offset); err != nil {
		return permissionBatchRPCResponse{}, err
	}
	if resp.LeaderID, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
		return permissionBatchRPCResponse{}, err
	}
	count, next, err := runtimeMetaReadUvarint(body, offset)
	if err != nil {
		return permissionBatchRPCResponse{}, err
	}
	offset = next
	if count > permissionBatchMaxReads {
		return permissionBatchRPCResponse{}, fmt.Errorf("metastore: permission batch response has %d results, max %d", count, permissionBatchMaxReads)
	}
	resultCount, err := runtimeMetaCollectionLen(count, len(body)-offset, "permission batch results")
	if err != nil {
		return permissionBatchRPCResponse{}, err
	}
	resp.Results = make([]PermissionMetadataReadResult, resultCount)
	var runtimePool []metadb.ChannelRuntimeMeta
	if runtimeIncluded && resultCount > 0 {
		runtimePool = make([]metadb.ChannelRuntimeMeta, resultCount)
	}
	runtimeUsed := 0
	runtimeOpts := runtimeMetaEncodeOptions{includeWriteFence: true, includeRouteGeneration: true}
	for i := range resp.Results {
		marker, next, err := runtimeMetaReadMarker(body, offset, "channel")
		if err != nil {
			return permissionBatchRPCResponse{}, err
		}
		offset = next
		if marker != 0 {
			if resp.Results[i].Channel, offset, err = readChannel(body, offset); err != nil {
				return permissionBatchRPCResponse{}, err
			}
			resp.Results[i].Found = true
		}
		if resp.Results[i].Value, offset, err = runtimeMetaReadBool(body, offset); err != nil {
			return permissionBatchRPCResponse{}, err
		}
		if runtimeIncluded {
			rMarker, next, err := runtimeMetaReadMarker(body, offset, "runtime meta")
			if err != nil {
				return permissionBatchRPCResponse{}, err
			}
			offset = next
			if rMarker != 0 {
				meta, next, err := runtimeMetaReadMeta(body, offset, runtimeOpts)
				if err != nil {
					return permissionBatchRPCResponse{}, err
				}
				offset = next
				runtimePool[runtimeUsed] = meta
				resp.Results[i].Runtime = &runtimePool[runtimeUsed]
				runtimeUsed++
			}
		}
	}
	if offset != len(body) {
		return permissionBatchRPCResponse{}, fmt.Errorf("metastore: trailing permission batch response bytes")
	}
	return resp, nil
}
