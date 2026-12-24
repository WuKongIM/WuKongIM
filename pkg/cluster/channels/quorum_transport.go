package channels

import (
	"context"
	"encoding/binary"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/replication"
	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	wktransport "github.com/WuKongIM/WuKongIM/pkg/transport"
)

var errInvalidQuorumExchangeFrame = errors.New("channels: invalid quorum exchange frame")

// QuorumExchangeServer is the bounded follower-side quorum exchange surface.
type QuorumExchangeServer interface {
	Handle(context.Context, ch.NodeID, replication.ExchangeBatch) (replication.ExchangeBatchResult, error)
}

type quorumExchangeServerInto interface {
	HandleInto(context.Context, ch.NodeID, replication.ExchangeBatch, []replication.ExchangeItemResult) (replication.ExchangeBatchResult, error)
}

type quorumExchangeBorrowedPayloadServer interface {
	SupportsBorrowedPayload() bool
}

const (
	// Align retained follower RPC decode/response scratch capacity with
	// replication.MaxExchangeBatchItems (256) and freelist bound with peak
	// concurrent follower RPC handlers (64).
	maxPooledQuorumExchangeCap        = replication.MaxExchangeBatchItems
	maxPooledQuorumExchangeRecordsCap = 1024
	maxPooledQuorumExchangeFree       = 64
	maxPooledQuorumExchangeBgFree     = 4

	// defaultQuorumCompactRetryInterval bounds how long a peer that returned
	// ErrServiceNotFound on RPCChannelQuorumExchangeCompact falls back directly
	// to legacy RPCChannelQuorumExchange before re-probing after rolling upgrade.
	defaultQuorumCompactRetryInterval = 30 * time.Second
)

type quorumExchangeHandlerScratch struct {
	items       []replication.ExchangeItem
	replicates  []replication.ReplicateRequest
	records     []ch.Record
	resultItems []replication.ExchangeItemResult
}

type quorumExchangeScratchPool struct {
	mu     sync.Mutex
	free   []*quorumExchangeHandlerScratch
	bgFree []*quorumExchangeHandlerScratch
}

func (p *quorumExchangeScratchPool) borrow() *quorumExchangeHandlerScratch {
	return p.borrowFor(replication.ExchangePriorityForeground)
}

func (p *quorumExchangeScratchPool) borrowFor(priority replication.ExchangePriority) *quorumExchangeHandlerScratch {
	p.mu.Lock()
	if priority == replication.ExchangePriorityBackground {
		if n := len(p.bgFree); n > 0 {
			s := p.bgFree[n-1]
			p.bgFree[n-1] = nil
			p.bgFree = p.bgFree[:n-1]
			p.mu.Unlock()
			return s
		}
		p.mu.Unlock()
		return &quorumExchangeHandlerScratch{
			items:       make([]replication.ExchangeItem, 0, 2),
			replicates:  make([]replication.ReplicateRequest, 0, 2),
			records:     make([]ch.Record, 0, 2),
			resultItems: make([]replication.ExchangeItemResult, 0, 2),
		}
	}
	if n := len(p.free); n > 0 {
		s := p.free[n-1]
		p.free[n-1] = nil
		p.free = p.free[:n-1]
		p.mu.Unlock()
		return s
	}
	p.mu.Unlock()
	return &quorumExchangeHandlerScratch{
		items:       make([]replication.ExchangeItem, 0, 2),
		replicates:  make([]replication.ReplicateRequest, 0, 2),
		records:     make([]ch.Record, 0, 2),
		resultItems: make([]replication.ExchangeItemResult, 0, 2),
	}
}

func (p *quorumExchangeScratchPool) release(s *quorumExchangeHandlerScratch) {
	p.releaseFor(replication.ExchangePriorityForeground, s)
}

func (p *quorumExchangeScratchPool) releaseFor(priority replication.ExchangePriority, s *quorumExchangeHandlerScratch) {
	if s == nil {
		return
	}
	clear(s.items)
	if cap(s.items) <= maxPooledQuorumExchangeCap {
		s.items = s.items[:0]
	} else {
		s.items = make([]replication.ExchangeItem, 0, 2)
	}
	clear(s.replicates)
	if cap(s.replicates) <= maxPooledQuorumExchangeCap {
		s.replicates = s.replicates[:0]
	} else {
		s.replicates = make([]replication.ReplicateRequest, 0, 2)
	}
	clear(s.records)
	if cap(s.records) <= maxPooledQuorumExchangeRecordsCap {
		s.records = s.records[:0]
	} else {
		s.records = make([]ch.Record, 0, 2)
	}
	clear(s.resultItems)
	if cap(s.resultItems) <= maxPooledQuorumExchangeCap {
		s.resultItems = s.resultItems[:0]
	} else {
		s.resultItems = make([]replication.ExchangeItemResult, 0, 2)
	}
	p.mu.Lock()
	if priority == replication.ExchangePriorityBackground {
		if len(p.bgFree) < maxPooledQuorumExchangeBgFree {
			p.bgFree = append(p.bgFree, s)
		}
	} else if len(p.free) < maxPooledQuorumExchangeFree {
		p.free = append(p.free, s)
	}
	p.mu.Unlock()
}

// QuorumPeerLink carries the data-bearing quorum protocol over cluster RPC.
type QuorumPeerLink struct {
	local                ch.NodeID
	caller               clusternet.Caller
	compactRetryInterval time.Duration
	// hasUnsupported gates the zero-lock steady-state fast path when every peer
	// supports RPCChannelQuorumExchangeCompact (116).
	hasUnsupported     atomic.Bool
	peerMu             sync.RWMutex
	compactUnsupported map[ch.NodeID]int64
}

// NewQuorumPeerLink creates one node-owned quorum peer transport.
func NewQuorumPeerLink(local ch.NodeID, caller clusternet.Caller) (*QuorumPeerLink, error) {
	if local == 0 || caller == nil {
		return nil, ch.ErrInvalidConfig
	}
	return &QuorumPeerLink{
		local:                local,
		caller:               caller,
		compactRetryInterval: defaultQuorumCompactRetryInterval,
	}, nil
}

func (l *QuorumPeerLink) isCompactUnsupported(node ch.NodeID) bool {
	if !l.hasUnsupported.Load() {
		return false
	}
	l.peerMu.RLock()
	until, ok := l.compactUnsupported[node]
	l.peerMu.RUnlock()
	if !ok {
		return false
	}
	return time.Now().UnixNano() < until
}

func (l *QuorumPeerLink) markCompactUnsupported(node ch.NodeID) {
	interval := l.compactRetryInterval
	if interval <= 0 {
		interval = defaultQuorumCompactRetryInterval
	}
	until := time.Now().Add(interval).UnixNano()
	l.peerMu.Lock()
	if l.compactUnsupported == nil {
		l.compactUnsupported = make(map[ch.NodeID]int64, 4)
	}
	l.compactUnsupported[node] = until
	l.hasUnsupported.Store(true)
	l.peerMu.Unlock()
}

func (l *QuorumPeerLink) clearCompactUnsupported(node ch.NodeID) {
	l.peerMu.Lock()
	if len(l.compactUnsupported) > 0 {
		delete(l.compactUnsupported, node)
		if len(l.compactUnsupported) == 0 {
			l.hasUnsupported.Store(false)
		}
	}
	l.peerMu.Unlock()
}

func (l *QuorumPeerLink) encodeRequestBuffer(batch replication.ExchangeBatch) (wktransport.OwnedBuffer, error) {
	var prefix [binary.MaxVarintLen64]byte
	prefixLen := binary.PutUvarint(prefix[:], uint64(l.local))
	rb, reqSlice := wktransport.AcquireRPCRequestBuffer(prefixLen + replication.EstimateExchangeBatchSize(batch))
	reqSlice = append(reqSlice, prefix[:prefixLen]...)
	frame, err := replication.AppendExchangeBatch(reqSlice, batch)
	if err != nil {
		rb.Release()
		return wktransport.OwnedBuffer{}, err
	}
	return rb.Finalize(frame), nil
}

// Exchange sends one bounded batch and decodes its position-correlated result.
func (l *QuorumPeerLink) Exchange(ctx context.Context, node ch.NodeID, batch replication.ExchangeBatch) (replication.ExchangeBatchResult, error) {
	return l.ExchangeInto(ctx, node, batch, nil)
}

// ExchangeInto sends one bounded batch in a pooled request buffer and decodes
// its position-correlated result from a pooled OwnedBuffer response into dst.
// It prefers RPCChannelQuorumExchangeCompact (116) and transparently falls back
// to legacy RPCChannelQuorumExchange (86) on clusternet.ErrServiceNotFound for
// rolling upgrades, acquiring a fresh request buffer for the fallback call.
func (l *QuorumPeerLink) ExchangeInto(ctx context.Context, node ch.NodeID, batch replication.ExchangeBatch, dst []replication.ExchangeItemResult) (replication.ExchangeBatchResult, error) {
	if l == nil || ctx == nil || l.local == 0 || l.caller == nil || node == 0 || node == l.local {
		return replication.ExchangeBatchResult{}, ch.ErrInvalidConfig
	}
	if !l.isCompactUnsupported(node) {
		reqBuf, err := l.encodeRequestBuffer(batch)
		if err != nil {
			return replication.ExchangeBatchResult{}, err
		}
		response, err := clusternet.CallOwnedBufferWithOwnedResponse(ctx, l.caller, uint64(node), clusternet.RPCChannelQuorumExchangeCompact, reqBuf)
		if err == nil {
			if l.hasUnsupported.Load() {
				l.clearCompactUnsupported(node)
			}
			defer response.Release()
			return replication.DecodeExchangeBatchResultCompactInto(response.Bytes(), dst)
		}
		if !errors.Is(err, clusternet.ErrServiceNotFound) {
			return replication.ExchangeBatchResult{}, err
		}
		l.markCompactUnsupported(node)
	}
	reqBuf, err := l.encodeRequestBuffer(batch)
	if err != nil {
		return replication.ExchangeBatchResult{}, err
	}
	response, err := clusternet.CallOwnedBufferWithOwnedResponse(ctx, l.caller, uint64(node), clusternet.RPCChannelQuorumExchange, reqBuf)
	if err != nil {
		return replication.ExchangeBatchResult{}, err
	}
	defer response.Release()
	return replication.DecodeExchangeBatchResultInto(response.Bytes(), dst)
}

// RegisterQuorumExchangeHandlerOn registers both the compact quorum exchange
// RPC (116) and the legacy quorum exchange RPC (86) with pooled zero-copy
// response ownership when the registrar supports OwnedHandler.
func RegisterQuorumExchangeHandlerOn(registrar HandlerRegistrar, server QuorumExchangeServer) {
	// Handler-scoped bounded freelist survives GC cycles during active serving
	// and is collected once the node's registrar releases the handler.
	var scratchPool quorumExchangeScratchPool
	handleQuorum := func(ctx context.Context, payload []byte, encodeOwned bool, compactResp bool) (wktransport.EncodedRPCResponse, []byte, error) {
		origin, size := binary.Uvarint(payload)
		if size <= 0 || origin == 0 || size == len(payload) {
			return wktransport.EncodedRPCResponse{}, nil, errInvalidQuorumExchangeFrame
		}
		into, canBorrow := server.(quorumExchangeServerInto)
		canBorrowPayload := false
		if canBorrow {
			if gw, ok := server.(*QuorumExchangeGateway); ok {
				if !gw.supportsBorrowedExchange() {
					canBorrow = false
				} else {
					canBorrowPayload = gw.supportsBorrowedPayload()
				}
			} else if bp, ok := server.(quorumExchangeBorrowedPayloadServer); ok {
				canBorrowPayload = bp.SupportsBorrowedPayload()
			}
		}
		var result replication.ExchangeBatchResult
		if !canBorrow {
			batch, err := replication.DecodeExchangeBatch(payload[size:])
			if err != nil {
				return wktransport.EncodedRPCResponse{}, nil, err
			}
			result, err = server.Handle(ctx, ch.NodeID(origin), batch)
			if err != nil {
				return wktransport.EncodedRPCResponse{}, nil, err
			}
		} else {
			priority, ok := replication.PeekExchangeBatchPriority(payload[size:])
			if !ok {
				priority = replication.ExchangePriorityForeground
			}
			scratch := scratchPool.borrowFor(priority)
			defer scratchPool.releaseFor(priority, scratch)
			var (
				batch replication.ExchangeBatch
				reqs  []replication.ReplicateRequest
				err   error
			)
			if canBorrowPayload {
				var recs []ch.Record
				batch, reqs, recs, err = replication.DecodeExchangeBatchBorrowedInto(payload[size:], scratch.items, scratch.replicates, scratch.records)
				scratch.records = recs
			} else {
				batch, reqs, err = replication.DecodeExchangeBatchInto(payload[size:], scratch.items, scratch.replicates)
			}
			scratch.items = batch.Items
			scratch.replicates = reqs
			if err != nil {
				return wktransport.EncodedRPCResponse{}, nil, err
			}
			result, err = into.HandleInto(ctx, ch.NodeID(origin), batch, scratch.resultItems)
			scratch.resultItems = result.Items
			if err != nil {
				return wktransport.EncodedRPCResponse{}, nil, err
			}
		}
		if encodeOwned {
			var est int
			if compactResp {
				est = replication.EstimateExchangeBatchResultCompactSize(result)
			} else {
				est = replication.EstimateExchangeBatchResultSize(result)
			}
			rb, dst := wktransport.AcquireRPCResponseBuffer(est)
			var (
				encoded []byte
				err     error
			)
			if compactResp {
				encoded, err = replication.AppendExchangeBatchResultCompact(dst, result)
			} else {
				encoded, err = replication.AppendExchangeBatchResult(dst, result)
			}
			if err != nil {
				rb.Release()
				return wktransport.EncodedRPCResponse{}, nil, err
			}
			if enc, finalized := rb.TryFinalize(encoded); finalized {
				return enc, nil, nil
			}
			return wktransport.EncodedRPCResponse{}, encoded, nil
		}
		var (
			raw []byte
			err error
		)
		if compactResp {
			raw, err = replication.EncodeExchangeBatchResultCompact(result)
		} else {
			raw, err = replication.EncodeExchangeBatchResult(result)
		}
		return wktransport.EncodedRPCResponse{}, raw, err
	}

	// Register compact (116) before legacy (86) so single-slot legacy test
	// registrars retain the legacy 86 handler while full registrars serve both.
	registrar.Register(clusternet.RPCChannelQuorumExchangeCompact, clusternet.OwnedHandler{
		Fallback: func(ctx context.Context, payload []byte) ([]byte, error) {
			_, raw, err := handleQuorum(ctx, payload, false, true)
			return raw, err
		},
		Owned: func(ctx context.Context, payload []byte) (wktransport.EncodedRPCResponse, []byte, error) {
			return handleQuorum(ctx, payload, true, true)
		},
	})
	registrar.Register(clusternet.RPCChannelQuorumExchange, clusternet.OwnedHandler{
		Fallback: func(ctx context.Context, payload []byte) ([]byte, error) {
			_, raw, err := handleQuorum(ctx, payload, false, false)
			return raw, err
		},
		Owned: func(ctx context.Context, payload []byte) (wktransport.EncodedRPCResponse, []byte, error) {
			return handleQuorum(ctx, payload, true, false)
		},
	})
}

var _ replication.PeerLink = (*QuorumPeerLink)(nil)
