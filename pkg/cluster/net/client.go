package clusternet

import (
	"context"

	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

// Caller sends one typed RPC to a peer node.
type Caller interface {
	// Call invokes serviceID on nodeID with payload.
	Call(ctx context.Context, nodeID uint64, serviceID uint8, payload []byte) ([]byte, error)
}

// OwnedCaller sends one typed RPC with caller-owned payload bytes.
type OwnedCaller interface {
	// CallOwned invokes serviceID on nodeID and transfers payload ownership.
	CallOwned(ctx context.Context, nodeID uint64, serviceID uint8, payload transport.OwnedBuffer) ([]byte, error)
}

// ShardCaller sends one typed RPC to a caller-selected peer connection shard.
type ShardCaller interface {
	// CallShard invokes serviceID on nodeID with payload using shardKey for connection selection.
	CallShard(ctx context.Context, nodeID uint64, serviceID uint8, shardKey uint64, payload []byte) ([]byte, error)
}

// OwnedShardCaller sends one typed RPC with caller-owned bytes to a selected peer shard.
type OwnedShardCaller interface {
	// CallShardOwned invokes serviceID on nodeID with shardKey and transfers payload ownership.
	CallShardOwned(ctx context.Context, nodeID uint64, serviceID uint8, shardKey uint64, payload transport.OwnedBuffer) ([]byte, error)
}

// OwnedResponseCaller sends one typed RPC with caller-owned request bytes and
// returns a pooled OwnedBuffer response that callers MUST Release after decode.
type OwnedResponseCaller interface {
	CallOwnedResponse(ctx context.Context, nodeID uint64, serviceID uint8, payload transport.OwnedBuffer) (transport.OwnedBuffer, error)
}

// OwnedResponseShardCaller sends one typed RPC to a selected peer shard and
// returns a pooled OwnedBuffer response that callers MUST Release after decode.
type OwnedResponseShardCaller interface {
	CallShardOwnedResponse(ctx context.Context, nodeID uint64, serviceID uint8, shardKey uint64, payload transport.OwnedBuffer) (transport.OwnedBuffer, error)
}

// Sender sends one typed message to a peer node without waiting for a response.
type Sender interface {
	// Send enqueues payload for serviceID on nodeID.
	Send(ctx context.Context, nodeID uint64, serviceID uint8, payload []byte) error
}

// OwnedSender sends one typed message with caller-owned payload bytes.
type OwnedSender interface {
	// SendOwned enqueues payload for serviceID on nodeID and transfers payload ownership.
	SendOwned(ctx context.Context, nodeID uint64, serviceID uint8, payload transport.OwnedBuffer) error
}

// CallOwnedPayload invokes caller with payload bytes that will not be reused by the caller.
func CallOwnedPayload(ctx context.Context, caller Caller, nodeID uint64, serviceID uint8, payload []byte) ([]byte, error) {
	if owned, ok := caller.(OwnedCaller); ok {
		return owned.CallOwned(ctx, nodeID, serviceID, transport.NewOwnedBuffer(payload, nil))
	}
	return caller.Call(ctx, nodeID, serviceID, payload)
}

// CallShardOwnedPayload invokes caller with shardKey and payload bytes that will not be reused by the caller.
func CallShardOwnedPayload(ctx context.Context, caller Caller, nodeID uint64, serviceID uint8, shardKey uint64, payload []byte) ([]byte, error) {
	if owned, ok := caller.(OwnedShardCaller); ok {
		return owned.CallShardOwned(ctx, nodeID, serviceID, shardKey, transport.NewOwnedBuffer(payload, nil))
	}
	if sharded, ok := caller.(ShardCaller); ok {
		return sharded.CallShard(ctx, nodeID, serviceID, shardKey, payload)
	}
	return CallOwnedPayload(ctx, caller, nodeID, serviceID, payload)
}

// CallOwnedPayloadWithOwnedResponse invokes caller with owned request bytes
// and returns a pooled OwnedBuffer response when supported, falling back to
// wrapping the returned []byte slice without a release callback.
func CallOwnedPayloadWithOwnedResponse(ctx context.Context, caller Caller, nodeID uint64, serviceID uint8, payload []byte) (transport.OwnedBuffer, error) {
	if owned, ok := caller.(OwnedResponseCaller); ok {
		return owned.CallOwnedResponse(ctx, nodeID, serviceID, transport.NewOwnedBuffer(payload, nil))
	}
	resp, err := CallOwnedPayload(ctx, caller, nodeID, serviceID, payload)
	if err != nil {
		return transport.OwnedBuffer{}, err
	}
	return transport.NewOwnedBuffer(resp, nil), nil
}

// CallOwnedBufferWithOwnedResponse invokes caller with a pooled OwnedBuffer
// request (transferring ownership on every path) and returns a pooled
// OwnedBuffer response that callers MUST Release after decode. Plain Caller
// implementations that do not declare OwnedCaller ownership receive a detached
// copy before payload is released.
func CallOwnedBufferWithOwnedResponse(ctx context.Context, caller Caller, nodeID uint64, serviceID uint8, payload transport.OwnedBuffer) (transport.OwnedBuffer, error) {
	if owned, ok := caller.(OwnedResponseCaller); ok {
		return owned.CallOwnedResponse(ctx, nodeID, serviceID, payload)
	}
	if owned, ok := caller.(OwnedCaller); ok {
		resp, err := owned.CallOwned(ctx, nodeID, serviceID, payload)
		if err != nil {
			return transport.OwnedBuffer{}, err
		}
		return transport.NewOwnedBuffer(resp, nil), nil
	}
	detached := append([]byte(nil), payload.Bytes()...)
	payload.Release()
	resp, err := caller.Call(ctx, nodeID, serviceID, detached)
	if err != nil {
		return transport.OwnedBuffer{}, err
	}
	return transport.NewOwnedBuffer(resp, nil), nil
}

// CallShardOwnedPayloadWithOwnedResponse invokes caller on shardKey with owned
// request bytes and returns a pooled OwnedBuffer response when supported.
func CallShardOwnedPayloadWithOwnedResponse(ctx context.Context, caller Caller, nodeID uint64, serviceID uint8, shardKey uint64, payload []byte) (transport.OwnedBuffer, error) {
	if owned, ok := caller.(OwnedResponseShardCaller); ok {
		return owned.CallShardOwnedResponse(ctx, nodeID, serviceID, shardKey, transport.NewOwnedBuffer(payload, nil))
	}
	resp, err := CallShardOwnedPayload(ctx, caller, nodeID, serviceID, shardKey, payload)
	if err != nil {
		return transport.OwnedBuffer{}, err
	}
	return transport.NewOwnedBuffer(resp, nil), nil
}

// SendOwnedPayload sends payload bytes that will not be reused by the caller.
func SendOwnedPayload(ctx context.Context, sender Sender, nodeID uint64, serviceID uint8, payload []byte) error {
	if owned, ok := sender.(OwnedSender); ok {
		return owned.SendOwned(ctx, nodeID, serviceID, transport.NewOwnedBuffer(payload, nil))
	}
	return sender.Send(ctx, nodeID, serviceID, payload)
}

// SendOwnedBuffer sends a pooled OwnedBuffer payload, transferring ownership on
// every path. Plain Sender implementations that do not implement OwnedSender
// receive a detached copy before payload is released.
func SendOwnedBuffer(ctx context.Context, sender Sender, nodeID uint64, serviceID uint8, payload transport.OwnedBuffer) error {
	if owned, ok := sender.(OwnedSender); ok {
		return owned.SendOwned(ctx, nodeID, serviceID, payload)
	}
	detached := append([]byte(nil), payload.Bytes()...)
	payload.Release()
	return sender.Send(ctx, nodeID, serviceID, detached)
}
