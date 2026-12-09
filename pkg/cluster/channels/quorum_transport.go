package channels

import (
	"context"
	"encoding/binary"
	"errors"
	"sync"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/replication"
	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
)

var errInvalidQuorumExchangeFrame = errors.New("channels: invalid quorum exchange frame")

// QuorumExchangeServer is the bounded follower-side quorum exchange surface.
type QuorumExchangeServer interface {
	Handle(context.Context, ch.NodeID, replication.ExchangeBatch) (replication.ExchangeBatchResult, error)
}

type quorumExchangeServerInto interface {
	HandleInto(context.Context, ch.NodeID, replication.ExchangeBatch, []replication.ExchangeItemResult) (replication.ExchangeBatchResult, error)
}

const maxPooledQuorumExchangeCap = 64

type quorumExchangeHandlerScratch struct {
	items       []replication.ExchangeItem
	replicates  []replication.ReplicateRequest
	resultItems []replication.ExchangeItemResult
}

var quorumExchangeHandlerScratchPool = sync.Pool{
	New: func() any {
		return &quorumExchangeHandlerScratch{
			items:       make([]replication.ExchangeItem, 0, 8),
			replicates:  make([]replication.ReplicateRequest, 0, 8),
			resultItems: make([]replication.ExchangeItemResult, 0, 8),
		}
	},
}

func borrowQuorumExchangeHandlerScratch() *quorumExchangeHandlerScratch {
	return quorumExchangeHandlerScratchPool.Get().(*quorumExchangeHandlerScratch)
}

func releaseQuorumExchangeHandlerScratch(s *quorumExchangeHandlerScratch) {
	if s == nil {
		return
	}
	clear(s.items)
	if cap(s.items) <= maxPooledQuorumExchangeCap {
		s.items = s.items[:0]
	} else {
		s.items = nil
	}
	clear(s.replicates)
	if cap(s.replicates) <= maxPooledQuorumExchangeCap {
		s.replicates = s.replicates[:0]
	} else {
		s.replicates = nil
	}
	clear(s.resultItems)
	if cap(s.resultItems) <= maxPooledQuorumExchangeCap {
		s.resultItems = s.resultItems[:0]
	} else {
		s.resultItems = nil
	}
	quorumExchangeHandlerScratchPool.Put(s)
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

// ExchangeInto sends one bounded batch in a single framed buffer and decodes
// its position-correlated result into dst when dst has sufficient capacity.
func (l *QuorumPeerLink) ExchangeInto(ctx context.Context, node ch.NodeID, batch replication.ExchangeBatch, dst []replication.ExchangeItemResult) (replication.ExchangeBatchResult, error) {
	if l == nil || ctx == nil || l.local == 0 || l.caller == nil || node == 0 || node == l.local {
		return replication.ExchangeBatchResult{}, ch.ErrInvalidConfig
	}
	var prefix [binary.MaxVarintLen64]byte
	prefixLen := binary.PutUvarint(prefix[:], uint64(l.local))
	frame := make([]byte, prefixLen, prefixLen+replication.EstimateExchangeBatchSize(batch))
	copy(frame, prefix[:prefixLen])
	var err error
	frame, err = replication.AppendExchangeBatch(frame, batch)
	if err != nil {
		return replication.ExchangeBatchResult{}, err
	}
	response, err := clusternet.CallOwnedPayload(ctx, l.caller, uint64(node), clusternet.RPCChannelQuorumExchange, frame)
	if err != nil {
		return replication.ExchangeBatchResult{}, err
	}
	return replication.DecodeExchangeBatchResultInto(response, dst)
}

// RegisterQuorumExchangeHandlerOn registers the stable quorum exchange RPC.
func RegisterQuorumExchangeHandlerOn(registrar HandlerRegistrar, server QuorumExchangeServer) {
	registrar.Register(clusternet.RPCChannelQuorumExchange, clusternet.HandlerFunc(func(ctx context.Context, payload []byte) ([]byte, error) {
		origin, size := binary.Uvarint(payload)
		if size <= 0 || origin == 0 || size == len(payload) {
			return nil, errInvalidQuorumExchangeFrame
		}
		into, canBorrow := server.(quorumExchangeServerInto)
		if canBorrow {
			if gw, ok := server.(*QuorumExchangeGateway); ok && !gw.supportsBorrowedExchange() {
				canBorrow = false
			}
		}
		if !canBorrow {
			batch, err := replication.DecodeExchangeBatch(payload[size:])
			if err != nil {
				return nil, err
			}
			result, err := server.Handle(ctx, ch.NodeID(origin), batch)
			if err != nil {
				return nil, err
			}
			return replication.EncodeExchangeBatchResult(result)
		}
		scratch := borrowQuorumExchangeHandlerScratch()
		defer releaseQuorumExchangeHandlerScratch(scratch)
		batch, reqs, err := replication.DecodeExchangeBatchInto(payload[size:], scratch.items, scratch.replicates)
		scratch.items = batch.Items
		scratch.replicates = reqs
		if err != nil {
			return nil, err
		}
		result, err := into.HandleInto(ctx, ch.NodeID(origin), batch, scratch.resultItems)
		scratch.resultItems = result.Items
		if err != nil {
			return nil, err
		}
		return replication.EncodeExchangeBatchResult(result)
	}))
}

var _ replication.PeerLink = (*QuorumPeerLink)(nil)
