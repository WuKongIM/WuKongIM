package conn

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/core"
	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/rpc"
	"github.com/WuKongIM/WuKongIM/pkg/transport/wire"
)

// NegotiateRequestBudgets uses a normal version-1 RPC so older servers can
// explicitly reject the reserved service. Failure never replays a business RPC.
func (c *Conn) NegotiateRequestBudgets(ctx context.Context) error {
	for {
		if c.capability.Load() != 0 {
			return nil
		}
		c.capabilityMu.Lock()
		if c.capability.Load() != 0 {
			c.capabilityMu.Unlock()
			return nil
		}
		if ready := c.capabilityReady; ready != nil {
			c.capabilityMu.Unlock()
			select {
			case <-ready:
				continue
			case <-ctx.Done():
				return ctx.Err()
			case <-c.ctx.Done():
				return core.ErrStopped
			}
		}
		ready := make(chan struct{})
		c.capabilityReady = ready
		c.capabilityMu.Unlock()
		probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		response, err := c.Call(probeCtx, Outbound{ServiceID: wire.CapabilityServiceID, Priority: core.PriorityControl, Payload: core.NewOwnedBuffer([]byte(wire.CapabilityRequestBudgets), nil)})
		cancel()
		state := uint32(0)
		if err == nil {
			if string(response) == wire.CapabilityRequestBudgets {
				state = 2
			} else {
				err = fmt.Errorf("%w: invalid capability response", core.ErrInvalidFrame)
			}
		} else {
			var remote core.RemoteError
			if errors.As(err, &remote) && (remote.Code == core.RemoteErrorCodeServiceNotFound || (remote.Code == core.RemoteErrorCodeGeneric && remote.Message == fmt.Sprintf("transport: service %d not found", wire.CapabilityServiceID))) {
				state = 1
				err = nil
			}
		}
		c.capabilityMu.Lock()
		c.capability.Store(state)
		c.capabilityReady = nil
		close(ready)
		c.capabilityMu.Unlock()
		return err
	}
}

type inboundRequestEntry struct {
	owner       *inboundQueueContext
	budgetOwner *budgetedInboundContext
	cancel      context.CancelFunc
}

func (e inboundRequestEntry) doCancel() {
	if e.owner != nil {
		e.owner.cancel()
		return
	}
	if e.budgetOwner != nil {
		e.budgetOwner.cancel()
		return
	}
	if e.cancel != nil {
		e.cancel()
	}
}

// TrackInbound binds a request budget to this exact connection generation.
// The returned finish function removes tracking and must run on every terminal path.
func (c *Conn) TrackInbound(id uint64, budget time.Duration) (context.Context, func(), error) {
	ctx, finisher, err := c.TrackInboundRequest(id, budget)
	if err != nil {
		return nil, nil, err
	}
	return ctx, finisher.Finish, nil
}

// TrackInboundRequest binds a request budget to this exact connection generation
// and returns a RequestFinisher without allocating an extra finish closure.
func (c *Conn) TrackInboundRequest(id uint64, budget time.Duration) (context.Context, rpc.RequestFinisher, error) {
	var (
		ctx         context.Context
		entry       inboundRequestEntry
		finisher    rpc.RequestFinisher
		budgetOwner *budgetedInboundContext
		bt          *connBudgetTimer
	)
	if budget > 0 {
		deadline := time.Now().Add(budget)
		c.inboundMu.Lock()
		if c.ctx.Err() != nil {
			c.inboundMu.Unlock()
			return nil, nil, core.ErrStopped
		}
		if c.inboundRequests == nil {
			c.inboundRequests = make(map[uint64]inboundRequestEntry)
		}
		if _, exists := c.inboundRequests[id]; exists {
			c.inboundMu.Unlock()
			return nil, nil, fmt.Errorf("%w: duplicate request id", core.ErrInvalidFrame)
		}
		if n := len(c.budgetCtxPool); n > 0 {
			budgetOwner = c.budgetCtxPool[n-1]
			c.budgetCtxPool[n-1] = nil
			c.budgetCtxPool = c.budgetCtxPool[:n-1]
			budgetOwner.id = id
			budgetOwner.deadline = deadline
			budgetOwner.externalClaimed = false
			budgetOwner.watchInstalled = false
			budgetOwner.execWatchInstalled = false
			budgetOwner.state.Store(inboundBudgetActive)
		} else {
			budgetOwner = &budgetedInboundContext{
				conn:     c,
				id:       id,
				deadline: deadline,
			}
		}
		ctx = budgetOwner
		entry = inboundRequestEntry{budgetOwner: budgetOwner}
		finisher = budgetOwner
		c.inboundRequests[id] = entry
		if n := len(c.budgetTimerPool); n > 0 {
			bt = c.budgetTimerPool[n-1]
			c.budgetTimerPool[n-1] = nil
			c.budgetTimerPool = c.budgetTimerPool[:n-1]
		}
		c.inboundMu.Unlock()
		budgetOwner.startTimer(budget, bt)
		return ctx, finisher, nil
	}
	c.inboundMu.Lock()
	if c.ctx.Err() != nil {
		c.inboundMu.Unlock()
		return nil, nil, core.ErrStopped
	}
	if c.inboundRequests == nil {
		c.inboundRequests = make(map[uint64]inboundRequestEntry)
	}
	if _, exists := c.inboundRequests[id]; exists {
		c.inboundMu.Unlock()
		return nil, nil, fmt.Errorf("%w: duplicate request id", core.ErrInvalidFrame)
	}
	var owner *inboundQueueContext
	if n := len(c.queueCtxPool); n > 0 {
		owner = c.queueCtxPool[n-1]
		c.queueCtxPool[n-1] = nil
		c.queueCtxPool = c.queueCtxPool[:n-1]
		owner.id = id
		owner.externalClaimed = false
		owner.watchInstalled = false
		owner.watchClosureIssued = false
		owner.execWatchInstalled = false
		owner.canceled.Store(false)
	} else {
		owner = &inboundQueueContext{conn: c, id: id}
	}
	ctx = owner
	entry = inboundRequestEntry{owner: owner}
	finisher = owner
	c.inboundRequests[id] = entry
	c.inboundMu.Unlock()
	return ctx, finisher, nil
}

// CancelInbound affects only a currently tracked request on this connection.
func (c *Conn) CancelInbound(id uint64) {
	c.inboundMu.Lock()
	entry := c.inboundRequests[id]
	if entry.owner != nil {
		entry.owner.externalClaimed = true
	}
	if entry.budgetOwner != nil {
		entry.budgetOwner.externalClaimed = true
	}
	c.inboundMu.Unlock()
	entry.doCancel()
}

func (c *Conn) cancelInboundRequests() {
	c.inboundMu.Lock()
	requests := c.inboundRequests
	c.inboundRequests = nil
	c.budgetTimersClosed = true
	c.budgetTimerPool = nil
	c.budgetCtxPool = nil
	c.queueCtxPool = nil
	c.inboundMu.Unlock()
	for _, entry := range requests {
		entry.doCancel()
	}
}
