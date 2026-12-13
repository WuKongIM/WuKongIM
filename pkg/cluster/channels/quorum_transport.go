package channels

import (
	"context"
	"encoding/binary"
	"errors"
	"sync"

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
)

type quorumExchangeHandlerScratch struct {
	items       []replication.ExchangeItem
	replicates  []replication.ReplicateRequest
	records     []ch.Record
	resultItems []replication.ExchangeItemResult
}

type quorumExchangeScratchPool struct {
	mu   sync.Mutex
	free []*quorumExchangeHandlerScratch
}

func (p *quorumExchangeScratchPool) borrow() *quorumExchangeHandlerScratch {
	p.mu.Lock()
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
	if len(p.free) < maxPooledQuorumExchangeFree {
		p.free = append(p.free, s)
	}
	p.mu.Unlock()
}

// QuorumPeerLink carries the data-bearing quorum protocol over cluster RPC.
type QuorumPeerLink struct {
	local  ch.NodeID
	caller clusternet.Caller
}

// NewQuorumPeerLink creates one node-owned quorum peer transport.
func NewQuorumPeerLink(local ch.NodeID, caller clusternet.Caller) (*QuorumPeerLink, error) {
	if local == 0 || caller == nil {
		return nil, ch.ErrInvalidConfig
	}
	return &QuorumPeerLink{local: local, caller: caller}, nil
}

// Exchange sends one bounded batch and decodes its position-correlated result.
func (l *QuorumPeerLink) Exchange(ctx context.Context, node ch.NodeID, batch replication.ExchangeBatch) (replication.ExchangeBatchResult, error) {
	return l.ExchangeInto(ctx, node, batch, nil)
}

// ExchangeInto sends one bounded batch in a pooled request buffer and decodes
// its position-correlated result from a pooled OwnedBuffer response into dst.
func (l *QuorumPeerLink) ExchangeInto(ctx context.Context, node ch.NodeID, batch replication.ExchangeBatch, dst []replication.ExchangeItemResult) (replication.ExchangeBatchResult, error) {
	if l == nil || ctx == nil || l.local == 0 || l.caller == nil || node == 0 || node == l.local {
		return replication.ExchangeBatchResult{}, ch.ErrInvalidConfig
	}
	var prefix [binary.MaxVarintLen64]byte
	prefixLen := binary.PutUvarint(prefix[:], uint64(l.local))
	rb, reqSlice := wktransport.AcquireRPCRequestBuffer(prefixLen + replication.EstimateExchangeBatchSize(batch))
	reqSlice = append(reqSlice, prefix[:prefixLen]...)
	frame, err := replication.AppendExchangeBatch(reqSlice, batch)
	if err != nil {
		rb.Release()
		return replication.ExchangeBatchResult{}, err
	}
	reqBuf := rb.Finalize(frame)
	response, err := clusternet.CallOwnedBufferWithOwnedResponse(ctx, l.caller, uint64(node), clusternet.RPCChannelQuorumExchange, reqBuf)
	if err != nil {
		return replication.ExchangeBatchResult{}, err
	}
	defer response.Release()
	return replication.DecodeExchangeBatchResultInto(response.Bytes(), dst)
}

// RegisterQuorumExchangeHandlerOn registers the stable quorum exchange RPC with
// pooled zero-copy response ownership when the registrar supports OwnedHandler.
func RegisterQuorumExchangeHandlerOn(registrar HandlerRegistrar, server QuorumExchangeServer) {
	// Handler-scoped bounded freelist survives GC cycles during active serving
	// and is collected once the node's registrar releases the handler.
	var scratchPool quorumExchangeScratchPool
	handleQuorum := func(ctx context.Context, payload []byte, encodeOwned bool) (wktransport.EncodedRPCResponse, []byte, error) {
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
			scratch := scratchPool.borrow()
			defer scratchPool.release(scratch)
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
			est := replication.EstimateExchangeBatchResultSize(result)
			rb, dst := wktransport.AcquireRPCResponseBuffer(est)
			encoded, err := replication.AppendExchangeBatchResult(dst, result)
			if err != nil {
				rb.Release()
				return wktransport.EncodedRPCResponse{}, nil, err
			}
			if enc, finalized := rb.TryFinalize(encoded); finalized {
				return enc, nil, nil
			}
			return wktransport.EncodedRPCResponse{}, encoded, nil
		}
		raw, err := replication.EncodeExchangeBatchResult(result)
		return wktransport.EncodedRPCResponse{}, raw, err
	}

	registrar.Register(clusternet.RPCChannelQuorumExchange, clusternet.OwnedHandler{
		Fallback: func(ctx context.Context, payload []byte) ([]byte, error) {
			_, raw, err := handleQuorum(ctx, payload, false)
			return raw, err
		},
		Owned: func(ctx context.Context, payload []byte) (wktransport.EncodedRPCResponse, []byte, error) {
			return handleQuorum(ctx, payload, true)
		},
	})
}

var _ replication.PeerLink = (*QuorumPeerLink)(nil)
