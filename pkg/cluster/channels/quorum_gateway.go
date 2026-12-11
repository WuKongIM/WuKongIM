package channels

import (
	"context"
	"sync/atomic"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/replication"
)

type quorumExchangeTarget struct {
	server QuorumExchangeServer
}

// QuorumExchangeGateway keeps the registered RPC stable while restore swaps
// the node-owned replication runtime.
type QuorumExchangeGateway struct {
	current atomic.Pointer[quorumExchangeTarget]
}

// NewQuorumExchangeGateway creates one stable endpoint.
func NewQuorumExchangeGateway(server QuorumExchangeServer) *QuorumExchangeGateway {
	gateway := &QuorumExchangeGateway{}
	gateway.Replace(server)
	return gateway
}

// Replace publishes a fully constructed server for subsequent calls.
func (g *QuorumExchangeGateway) Replace(server QuorumExchangeServer) {
	if g == nil || server == nil {
		return
	}
	g.current.Store(&quorumExchangeTarget{server: server})
}

// Clear fails new calls closed while an owning runtime is absent.
func (g *QuorumExchangeGateway) Clear() {
	if g != nil {
		g.current.Store(nil)
	}
}

// Handle forwards one bounded exchange to the current runtime.
func (g *QuorumExchangeGateway) Handle(ctx context.Context, from ch.NodeID, batch replication.ExchangeBatch) (replication.ExchangeBatchResult, error) {
	return g.HandleInto(ctx, from, batch, nil)
}

// HandleInto forwards one bounded exchange to the current runtime, reusing dst
// for response items when supported by the underlying server.
func (g *QuorumExchangeGateway) HandleInto(ctx context.Context, from ch.NodeID, batch replication.ExchangeBatch, dst []replication.ExchangeItemResult) (replication.ExchangeBatchResult, error) {
	if g == nil {
		return replication.ExchangeBatchResult{}, ch.ErrNotReady
	}
	target := g.current.Load()
	if target == nil || target.server == nil {
		return replication.ExchangeBatchResult{}, ch.ErrNotReady
	}
	if into, ok := target.server.(quorumExchangeServerInto); ok {
		return into.HandleInto(ctx, from, batch, dst)
	}
	return target.server.Handle(ctx, from, batch)
}

func (g *QuorumExchangeGateway) supportsBorrowedExchange() bool {
	if g == nil {
		return false
	}
	target := g.current.Load()
	if target == nil || target.server == nil {
		return false
	}
	_, ok := target.server.(quorumExchangeServerInto)
	return ok
}

func (g *QuorumExchangeGateway) supportsBorrowedPayload() bool {
	if g == nil {
		return false
	}
	target := g.current.Load()
	if target == nil || target.server == nil {
		return false
	}
	capable, ok := target.server.(quorumExchangeBorrowedPayloadServer)
	return ok && capable.SupportsBorrowedPayload()
}

var _ QuorumExchangeServer = (*QuorumExchangeGateway)(nil)
var _ quorumExchangeServerInto = (*QuorumExchangeGateway)(nil)
