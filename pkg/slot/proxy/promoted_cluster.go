package proxy

import (
	"context"

	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

type promotedRPCRegistrar interface {
	RegisterSlotProxyRPC(uint8, func(context.Context, []byte) ([]byte, error))
}

type promotedOwnedRPCRegistrar interface {
	RegisterSlotProxyOwnedRPC(
		uint8,
		func(context.Context, []byte) ([]byte, error),
		func(context.Context, []byte) (transport.EncodedRPCResponse, []byte, error),
	)
}

type ownedRPCServiceCluster interface {
	RPCServiceOwned(context.Context, multiraft.NodeID, multiraft.SlotID, uint8, []byte) (transport.OwnedBuffer, error)
}

type ownedBufferRPCServiceCluster interface {
	RPCServiceOwnedBuffer(context.Context, multiraft.NodeID, multiraft.SlotID, uint8, transport.OwnedBuffer) (transport.OwnedBuffer, error)
}

func callSlotRPCServiceOwned(
	ctx context.Context,
	cluster Cluster,
	nodeID multiraft.NodeID,
	slotID multiraft.SlotID,
	serviceID uint8,
	payload []byte,
) (transport.OwnedBuffer, error) {
	if owned, ok := cluster.(ownedRPCServiceCluster); ok {
		return owned.RPCServiceOwned(ctx, nodeID, slotID, serviceID, payload)
	}
	raw, err := cluster.RPCService(ctx, nodeID, slotID, serviceID, payload)
	if err != nil {
		return transport.OwnedBuffer{}, err
	}
	return transport.NewOwnedBuffer(raw, nil), nil
}

// callSlotRPCServiceOwnedBuffer transfers ownership of a pooled request buffer
// to the cluster transport (always releasing it on every path) and returns a
// pooled response buffer that callers must Release.
func callSlotRPCServiceOwnedBuffer(
	ctx context.Context,
	cluster Cluster,
	nodeID multiraft.NodeID,
	slotID multiraft.SlotID,
	serviceID uint8,
	payload transport.OwnedBuffer,
) (transport.OwnedBuffer, error) {
	if owned, ok := cluster.(ownedBufferRPCServiceCluster); ok {
		return owned.RPCServiceOwnedBuffer(ctx, nodeID, slotID, serviceID, payload)
	}
	detached := append([]byte(nil), payload.Bytes()...)
	payload.Release()
	if owned, ok := cluster.(ownedRPCServiceCluster); ok {
		return owned.RPCServiceOwned(ctx, nodeID, slotID, serviceID, detached)
	}
	raw, err := cluster.RPCService(ctx, nodeID, slotID, serviceID, detached)
	if err != nil {
		return transport.OwnedBuffer{}, err
	}
	return transport.NewOwnedBuffer(raw, nil), nil
}

func registerPromotedStoreRPCHandlers(cluster Cluster, handlers []storeRPCRegistration) bool {
	ownedRegistrar, hasOwned := cluster.(promotedOwnedRPCRegistrar)
	registrar, ok := cluster.(promotedRPCRegistrar)
	if !ok && !hasOwned {
		return false
	}
	for _, handler := range handlers {
		if hasOwned && handler.ownedHandler != nil {
			ownedRegistrar.RegisterSlotProxyOwnedRPC(handler.serviceID, handler.handler, handler.ownedHandler)
			continue
		}
		if ok {
			registrar.RegisterSlotProxyRPC(handler.serviceID, handler.handler)
		}
	}
	return true
}
