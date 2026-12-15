package proxy

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"strings"

	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
)

const runtimeMetaRPCServiceID uint8 = clusternet.RPCSlotRuntimeMetadata

const (
	runtimeMetaRPCGet        = "get"
	runtimeMetaRPCGetFresh   = "get_fresh"
	runtimeMetaRPCBatchGet   = "batch_get"
	runtimeMetaRPCList       = "list"
	runtimeMetaRPCScanPage   = "scan_page"
	runtimeMetaBatchMaxReads = 4096
)

type runtimeMetaRPCRequest struct {
	Op          string                           `json:"op"`
	SlotID      uint64                           `json:"slot_id"`
	ChannelID   string                           `json:"channel_id,omitempty"`
	ChannelType int64                            `json:"channel_type,omitempty"`
	Keys        []metadb.ChannelKey              `json:"keys,omitempty"`
	After       *metadb.ChannelRuntimeMetaCursor `json:"after,omitempty"`
	Limit       int                              `json:"limit,omitempty"`
	// CodecVersion tracks the binary request version so responses can match legacy callers.
	CodecVersion byte `json:"-"`
}

type runtimeMetaRPCResponse struct {
	Status   string                          `json:"status"`
	LeaderID uint64                          `json:"leader_id,omitempty"`
	Meta     *metadb.ChannelRuntimeMeta      `json:"meta,omitempty"`
	Metas    []metadb.ChannelRuntimeMeta     `json:"metas,omitempty"`
	Cursor   metadb.ChannelRuntimeMetaCursor `json:"cursor,omitempty"`
	Done     bool                            `json:"done,omitempty"`
}

// ChannelRuntimeMetaReadResult is one item-scoped authoritative batch outcome.
type ChannelRuntimeMetaReadResult struct {
	// Meta contains the authoritative record on success.
	Meta metadb.ChannelRuntimeMeta
	// Err contains one item-scoped missing, routing, or Slot read failure.
	Err error
}

func (r runtimeMetaRPCResponse) rpcStatus() string {
	return r.Status
}

func (r runtimeMetaRPCResponse) rpcLeaderID() uint64 {
	return r.LeaderID
}

func (s *Store) getChannelRuntimeMetaAuthoritative(ctx context.Context, slotID multiraft.SlotID, hashSlot uint16, channelID string, channelType int64) (metadb.ChannelRuntimeMeta, error) {
	if s.shouldServeSlotLocally(slotID) {
		return s.db.ForHashSlot(hashSlot).GetChannelRuntimeMeta(ctx, channelID, channelType)
	}

	resp, err := s.callRuntimeMetaRPC(ctx, slotID, runtimeMetaRPCRequest{
		Op:          runtimeMetaRPCGet,
		SlotID:      uint64(slotID),
		ChannelID:   channelID,
		ChannelType: channelType,
	})
	if err != nil {
		return metadb.ChannelRuntimeMeta{}, err
	}
	if resp.Meta == nil {
		return metadb.ChannelRuntimeMeta{}, metadb.ErrNotFound
	}
	return *resp.Meta, nil
}

func (s *Store) listChannelRuntimeMetaAuthoritative(ctx context.Context, slotID multiraft.SlotID) ([]metadb.ChannelRuntimeMeta, error) {
	if s.cluster == nil {
		return s.db.ListChannelRuntimeMeta(ctx)
	}
	if s.shouldServeSlotLocally(slotID) {
		metas, err := s.db.ListChannelRuntimeMeta(ctx)
		if err != nil {
			return nil, err
		}
		return filterChannelRuntimeMetaBySlot(s.cluster, slotID, metas), nil
	}

	resp, err := s.callRuntimeMetaRPC(ctx, slotID, runtimeMetaRPCRequest{
		Op:     runtimeMetaRPCList,
		SlotID: uint64(slotID),
	})
	if err != nil {
		// Managed slots are opened lazily. If a slot has not been bootstrapped
		// yet, treat it as currently having no runtime metadata and let the next
		// refresh pick it up once the controller brings the slot online.
		if isSlotNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return append([]metadb.ChannelRuntimeMeta(nil), resp.Metas...), nil
}

func (s *Store) scanChannelRuntimeMetaSlotPageAuthoritative(ctx context.Context, slotID multiraft.SlotID, after metadb.ChannelRuntimeMetaCursor, limit int) ([]metadb.ChannelRuntimeMeta, metadb.ChannelRuntimeMetaCursor, bool, error) {
	if s.shouldServeSlotLocally(slotID) {
		return s.scanChannelRuntimeMetaSlotPageLocal(ctx, slotID, after, limit)
	}

	resp, err := s.callRuntimeMetaRPC(ctx, slotID, runtimeMetaRPCRequest{
		Op:     runtimeMetaRPCScanPage,
		SlotID: uint64(slotID),
		After:  &after,
		Limit:  limit,
	})
	if err != nil {
		return nil, metadb.ChannelRuntimeMetaCursor{}, false, err
	}
	return append([]metadb.ChannelRuntimeMeta(nil), resp.Metas...), resp.Cursor, resp.Done, nil
}

func (s *Store) BatchGetChannelRuntimeMetas(ctx context.Context, keys []metadb.ChannelKey) (map[metadb.ChannelKey]metadb.ChannelRuntimeMeta, error) {
	results, err := s.ReadChannelRuntimeMetadataBatch(ctx, keys)
	if err != nil {
		return nil, err
	}
	out := make(map[metadb.ChannelKey]metadb.ChannelRuntimeMeta, len(keys))
	for i, result := range results {
		if errors.Is(result.Err, metadb.ErrNotFound) {
			continue
		}
		if result.Err != nil {
			return nil, result.Err
		}
		out[keys[i]] = result.Meta
	}
	return out, nil
}

// ReadChannelRuntimeMetadataBatch groups arbitrary keys by physical Slot,
// coalescing same-leader Slots into one node-scoped binary RPC, and preserves
// item-scoped missing or Slot failures without discarding siblings.
func (s *Store) ReadChannelRuntimeMetadataBatch(ctx context.Context, keys []metadb.ChannelKey) ([]ChannelRuntimeMetaReadResult, error) {
	return s.readChannelRuntimeMetadataBatchNodeGrouped(ctx, keys, false)
}

// ReadChannelRuntimeMetadataBatchReadOnly matches ReadChannelRuntimeMetadataBatch
// while borrowing cached immutable Replicas/ISR slices on local cache hits.
// Callers must treat returned Replicas and ISR slices as strictly read-only.
func (s *Store) ReadChannelRuntimeMetadataBatchReadOnly(ctx context.Context, keys []metadb.ChannelKey) ([]ChannelRuntimeMetaReadResult, error) {
	return s.readChannelRuntimeMetadataBatchNodeGrouped(ctx, keys, true)
}

func (s *Store) callRuntimeMetaRPC(ctx context.Context, slotID multiraft.SlotID, req runtimeMetaRPCRequest) (runtimeMetaRPCResponse, error) {
	if req.CodecVersion != 0 {
		return s.callRuntimeMetaRPCWithCodec(ctx, slotID, req)
	}

	latestReq := req
	latestReq.CodecVersion = 3
	resp, err := s.callRuntimeMetaRPCWithCodec(ctx, slotID, latestReq)
	if err == nil {
		return resp, nil
	}
	if !isRuntimeMetaRPCUnsupportedRequestCodecError(err) {
		return runtimeMetaRPCResponse{}, err
	}

	// Fall back to v1 so upgraded nodes can still query slot leaders that have
	// not learned the write-fence aware v2 runtime-meta codec yet.
	legacyReq := req
	legacyReq.CodecVersion = 1
	legacyResp, legacyErr := s.callRuntimeMetaRPCWithCodec(ctx, slotID, legacyReq)
	if legacyErr == nil {
		return legacyResp, nil
	}
	return runtimeMetaRPCResponse{}, err
}

func (s *Store) callRuntimeMetaRPCWithCodec(ctx context.Context, slotID multiraft.SlotID, req runtimeMetaRPCRequest) (runtimeMetaRPCResponse, error) {
	payload, err := encodeRuntimeMetaRPCRequestBinary(req)
	if err != nil {
		return runtimeMetaRPCResponse{}, err
	}
	return callAuthoritativeRPC(ctx, s, slotID, runtimeMetaRPCServiceID, payload, decodeRuntimeMetaRPCResponse)
}

func (s *Store) handleRuntimeMetaRPC(ctx context.Context, body []byte) ([]byte, error) {
	req, err := decodeRuntimeMetaRPCRequest(body)
	if err != nil {
		return nil, err
	}
	if req.Op == runtimeMetaRPCGetFresh {
		meta, err := s.readRuntimeMetaFreshLocalWithMode(ctx, req, true)
		if errors.Is(err, metadb.ErrNotFound) {
			return encodeRuntimeMetaRPCResponseForRequest(req, runtimeMetaRPCResponse{Status: rpcStatusNotFound})
		}
		if err != nil {
			return nil, err
		}
		return encodeRuntimeMetaRPCResponseForRequest(req, runtimeMetaRPCResponse{Status: rpcStatusOK, Meta: &meta})
	}

	slotID := multiraft.SlotID(req.SlotID)
	if statusBody, handled, err := s.handleAuthoritativeRPC(slotID, func(status string, leaderID uint64) ([]byte, error) {
		return encodeRuntimeMetaRPCResponseForRequest(req, runtimeMetaRPCResponse{
			Status:   status,
			LeaderID: leaderID,
		})
	}); handled || err != nil {
		return statusBody, err
	}

	switch req.Op {
	case runtimeMetaRPCGet:
		hashSlot := hashSlotForKey(s.cluster, req.ChannelID)
		meta, err := s.db.ForHashSlot(hashSlot).GetChannelRuntimeMetaReadOnly(ctx, req.ChannelID, req.ChannelType)
		if errors.Is(err, metadb.ErrNotFound) {
			return encodeRuntimeMetaRPCResponseForRequest(req, runtimeMetaRPCResponse{Status: rpcStatusNotFound})
		}
		if err != nil {
			return nil, err
		}
		return encodeRuntimeMetaRPCResponseForRequest(req, runtimeMetaRPCResponse{
			Status: rpcStatusOK,
			Meta:   &meta,
		})
	case runtimeMetaRPCBatchGet:
		out := make([]metadb.ChannelRuntimeMeta, 0, len(req.Keys))
		for _, key := range req.Keys {
			hashSlot := hashSlotForKey(s.cluster, key.ChannelID)
			meta, err := s.db.ForHashSlot(hashSlot).GetChannelRuntimeMetaReadOnly(ctx, key.ChannelID, key.ChannelType)
			if errors.Is(err, metadb.ErrNotFound) {
				continue
			}
			if err != nil {
				return nil, err
			}
			out = append(out, meta)
		}
		return encodeRuntimeMetaRPCResponseForRequest(req, runtimeMetaRPCResponse{
			Status: rpcStatusOK,
			Metas:  out,
		})
	case runtimeMetaRPCList:
		metas, err := s.db.ListChannelRuntimeMeta(ctx)
		if err != nil {
			return nil, err
		}
		return encodeRuntimeMetaRPCResponseForRequest(req, runtimeMetaRPCResponse{
			Status: rpcStatusOK,
			Metas:  filterChannelRuntimeMetaBySlot(s.cluster, slotID, metas),
		})
	case runtimeMetaRPCScanPage:
		var after metadb.ChannelRuntimeMetaCursor
		if req.After != nil {
			after = *req.After
		}
		metas, cursor, done, err := s.scanChannelRuntimeMetaSlotPageLocal(ctx, slotID, after, req.Limit)
		if err != nil {
			return nil, err
		}
		return encodeRuntimeMetaRPCResponseForRequest(req, runtimeMetaRPCResponse{
			Status: rpcStatusOK,
			Metas:  metas,
			Cursor: cursor,
			Done:   done,
		})
	default:
		return nil, fmt.Errorf("metastore: unknown runtime meta rpc op %q", req.Op)
	}
}

func (s *Store) batchGetChannelRuntimeMetaAuthoritative(ctx context.Context, slotID multiraft.SlotID, keys []metadb.ChannelKey, readOnly bool) (map[metadb.ChannelKey]metadb.ChannelRuntimeMeta, error) {
	if s.shouldServeSlotLocally(slotID) {
		out := make(map[metadb.ChannelKey]metadb.ChannelRuntimeMeta, len(keys))
		for _, key := range keys {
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
			if errors.Is(err, metadb.ErrNotFound) {
				continue
			}
			if err != nil {
				return nil, err
			}
			out[key] = meta
		}
		return out, nil
	}

	resp, err := s.callRuntimeMetaRPC(ctx, slotID, runtimeMetaRPCRequest{
		Op:     runtimeMetaRPCBatchGet,
		SlotID: uint64(slotID),
		Keys:   keys,
	})
	if err != nil {
		return nil, err
	}
	out := make(map[metadb.ChannelKey]metadb.ChannelRuntimeMeta, len(resp.Metas))
	for _, meta := range resp.Metas {
		out[metadb.ChannelKey{ChannelID: meta.ChannelID, ChannelType: meta.ChannelType}] = meta
	}
	return out, nil
}

func filterChannelRuntimeMetaBySlot(cluster Cluster, slotID multiraft.SlotID, metas []metadb.ChannelRuntimeMeta) []metadb.ChannelRuntimeMeta {
	filtered := make([]metadb.ChannelRuntimeMeta, 0, len(metas))
	for _, meta := range metas {
		if cluster.SlotForKey(meta.ChannelID) != slotID {
			continue
		}
		filtered = append(filtered, meta)
	}
	return filtered
}

func (s *Store) scanChannelRuntimeMetaSlotPageLocal(ctx context.Context, slotID multiraft.SlotID, after metadb.ChannelRuntimeMetaCursor, limit int) ([]metadb.ChannelRuntimeMeta, metadb.ChannelRuntimeMetaCursor, bool, error) {
	if s.cluster == nil {
		return nil, metadb.ChannelRuntimeMetaCursor{}, false, fmt.Errorf("metastore: cluster not configured")
	}
	if limit <= 0 {
		return nil, metadb.ChannelRuntimeMetaCursor{}, false, metadb.ErrInvalidArgument
	}

	hashSlots := s.cluster.HashSlotsOf(slotID)
	if len(hashSlots) == 0 {
		return nil, metadb.ChannelRuntimeMetaCursor{}, false, errSlotNotFound
	}

	queue := make(runtimeMetaMergeHeap, 0, len(hashSlots))
	for _, hashSlot := range hashSlots {
		item, ok, err := s.loadChannelRuntimeMetaMergeItem(ctx, hashSlot, after)
		if err != nil {
			return nil, metadb.ChannelRuntimeMetaCursor{}, false, err
		}
		if ok {
			heap.Push(&queue, item)
		}
	}

	metas := make([]metadb.ChannelRuntimeMeta, 0, limit)
	cursor := after
	for len(metas) < limit && queue.Len() > 0 {
		item := heap.Pop(&queue).(runtimeMetaMergeItem)
		metas = append(metas, item.Meta)
		cursor = metadb.ChannelRuntimeMetaCursor{
			ChannelID:   item.Meta.ChannelID,
			ChannelType: item.Meta.ChannelType,
		}

		if item.Done {
			continue
		}

		nextItem, ok, err := s.loadChannelRuntimeMetaMergeItem(ctx, item.HashSlot, item.Cursor)
		if err != nil {
			return nil, metadb.ChannelRuntimeMetaCursor{}, false, err
		}
		if ok {
			heap.Push(&queue, nextItem)
		}
	}

	if len(metas) == 0 {
		cursor = after
	}
	return metas, cursor, queue.Len() == 0, nil
}

func (s *Store) loadChannelRuntimeMetaMergeItem(ctx context.Context, hashSlot uint16, after metadb.ChannelRuntimeMetaCursor) (runtimeMetaMergeItem, bool, error) {
	metas, cursor, done, err := s.db.ForHashSlot(hashSlot).ListChannelRuntimeMetaPage(ctx, after, 1)
	if err != nil {
		return runtimeMetaMergeItem{}, false, err
	}
	if len(metas) == 0 {
		return runtimeMetaMergeItem{}, false, nil
	}
	return runtimeMetaMergeItem{
		HashSlot: hashSlot,
		Meta:     metas[0],
		Cursor:   cursor,
		Done:     done,
	}, true, nil
}

func encodeRuntimeMetaRPCResponse(resp runtimeMetaRPCResponse) ([]byte, error) {
	return encodeRuntimeMetaRPCResponseBinary(resp)
}

func encodeRuntimeMetaRPCResponseForRequest(req runtimeMetaRPCRequest, resp runtimeMetaRPCResponse) ([]byte, error) {
	return encodeRuntimeMetaRPCResponseForVersion(resp, req.CodecVersion)
}

func decodeRuntimeMetaRPCResponse(body []byte) (runtimeMetaRPCResponse, error) {
	return decodeRuntimeMetaRPCResponseBinary(body)
}

func isRuntimeMetaRPCUnsupportedRequestCodecError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "invalid runtime meta request codec")
}

type runtimeMetaMergeItem struct {
	HashSlot uint16
	Meta     metadb.ChannelRuntimeMeta
	Cursor   metadb.ChannelRuntimeMetaCursor
	Done     bool
}

type runtimeMetaMergeHeap []runtimeMetaMergeItem

func (h runtimeMetaMergeHeap) Len() int { return len(h) }

func (h runtimeMetaMergeHeap) Less(i, j int) bool {
	return channelRuntimeMetaLess(h[i].Meta, h[j].Meta)
}

func (h runtimeMetaMergeHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
}

func (h *runtimeMetaMergeHeap) Push(x any) {
	*h = append(*h, x.(runtimeMetaMergeItem))
}

func (h *runtimeMetaMergeHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

func channelRuntimeMetaLess(left, right metadb.ChannelRuntimeMeta) bool {
	if len(left.ChannelID) != len(right.ChannelID) {
		return len(left.ChannelID) < len(right.ChannelID)
	}
	if left.ChannelID != right.ChannelID {
		return left.ChannelID < right.ChannelID
	}
	if left.ChannelType != right.ChannelType {
		return left.ChannelType < right.ChannelType
	}
	return left.Leader < right.Leader
}
