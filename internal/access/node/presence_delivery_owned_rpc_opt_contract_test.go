package node

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	runtimedelivery "github.com/WuKongIM/WuKongIM/internal/runtime/delivery"
	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
	"github.com/stretchr/testify/require"
)

type ownedPresenceDeliveryTestNode struct {
	ownedCalls    atomic.Int32
	plainCalls    atomic.Int32
	releasedCount atomic.Int32
	responseBytes []byte
	callErr       error
	corruptOnFree bool
}

func (n *ownedPresenceDeliveryTestNode) CallRPC(_ context.Context, _ uint64, _ uint8, _ []byte) ([]byte, error) {
	n.plainCalls.Add(1)
	if n.callErr != nil {
		return nil, n.callErr
	}
	return append([]byte(nil), n.responseBytes...), nil
}

func (n *ownedPresenceDeliveryTestNode) CallRPCOwned(_ context.Context, _ uint64, _ uint8, _ []byte) (transport.OwnedBuffer, error) {
	n.ownedCalls.Add(1)
	if n.callErr != nil {
		return transport.OwnedBuffer{}, n.callErr
	}
	buf := append([]byte(nil), n.responseBytes...)
	return transport.NewOwnedBuffer(buf, func([]byte) {
		n.releasedCount.Add(1)
		if n.corruptOnFree {
			for i := range buf {
				buf[i] = 0xFF
			}
		}
	}), nil
}

type plainPresenceDeliveryTestNode struct {
	plainCalls    atomic.Int32
	responseBytes []byte
}

func (n *plainPresenceDeliveryTestNode) CallRPC(_ context.Context, _ uint64, _ uint8, _ []byte) ([]byte, error) {
	n.plainCalls.Add(1)
	return append([]byte(nil), n.responseBytes...), nil
}

// TestPresenceAndDeliveryOwnedRPCOptContract verifies failure modes for opt-in
// CallRPCOwned usage in presence_rpc.go and delivery_rpc.go:
//  1. When the node supports CallRPCOwned, presence & delivery clients decode from
//     the pooled OwnedBuffer, ALWAYS release it (on both valid and malformed replies),
//     and return fully owned decoded values uncorrupted when the buffer is overwritten.
//  2. Plain CallRPC-only nodes seamlessly fall back to CallRPC.
func TestPresenceAndDeliveryOwnedRPCOptContract(t *testing.T) {
	t.Run("presence_call_and_endpoints_by_targets_owned_and_fallback", func(t *testing.T) {
		validResp, err := encodePresenceRPCResponseBinary(presenceRPCResponse{
			Status:    rpcStatusOK,
			Endpoints: []presence.Route{{UID: "u1", SessionID: 7, OwnerNodeID: 2}},
		})
		require.NoError(t, err)

		ownedNode := &ownedPresenceDeliveryTestNode{responseBytes: validResp, corruptOnFree: true}
		client := NewClient(ownedNode)
		routes, err := client.EndpointsByUID(context.Background(), presence.RouteTarget{HashSlot: 1, SlotID: 1, LeaderNodeID: 2, LeaderTerm: 1, ConfigEpoch: 1}, "u1")
		require.NoError(t, err)
		require.EqualValues(t, 1, ownedNode.ownedCalls.Load())
		require.EqualValues(t, 0, ownedNode.plainCalls.Load())
		require.EqualValues(t, 1, ownedNode.releasedCount.Load())
		require.Len(t, routes, 1)
		require.Equal(t, "u1", routes[0].UID)
		require.EqualValues(t, 7, routes[0].SessionID)

		// EndpointsByTargets also uses CallRPCOwned and releases OwnedBuffer.
		targetResp, err := encodePresenceEndpointsByTargetsResponseBinary([]presenceRPCEndpointLookupResult{
			{
				Status: rpcStatusOK,
				Routes: []presence.Route{{UID: "u1", SessionID: 11, OwnerNodeID: 2}},
			},
		})
		require.NoError(t, err)
		targetNode := &ownedPresenceDeliveryTestNode{responseBytes: targetResp, corruptOnFree: true}
		results, err := NewClient(targetNode).EndpointsByTargets(context.Background(), 2, []presence.EndpointLookupGroup{
			{Target: presence.RouteTarget{HashSlot: 1, SlotID: 1, LeaderNodeID: 2, LeaderTerm: 1, ConfigEpoch: 1}, UIDs: []string{"u1"}},
		})
		require.NoError(t, err)
		require.Len(t, results, 1)
		require.NoError(t, results[0].Err)
		require.Len(t, results[0].Routes, 1)
		require.Equal(t, "u1", results[0].Routes[0].UID)
		require.EqualValues(t, 11, results[0].Routes[0].SessionID)
		require.EqualValues(t, 1, targetNode.ownedCalls.Load())
		require.EqualValues(t, 1, targetNode.releasedCount.Load())

		// Malformed response must still release OwnedBuffer.
		badNode := &ownedPresenceDeliveryTestNode{responseBytes: []byte("corrupt")}
		badClient := NewClient(badNode)
		_, err = badClient.EndpointsByUID(context.Background(), presence.RouteTarget{HashSlot: 1, SlotID: 1, LeaderNodeID: 2, LeaderTerm: 1, ConfigEpoch: 1}, "u1")
		require.Error(t, err)
		require.EqualValues(t, 1, badNode.ownedCalls.Load())
		require.EqualValues(t, 1, badNode.releasedCount.Load())

		// Plain CallRPC fallback works unchanged.
		plainNode := &plainPresenceDeliveryTestNode{responseBytes: validResp}
		plainClient := NewClient(plainNode)
		routes2, err := plainClient.EndpointsByUID(context.Background(), presence.RouteTarget{HashSlot: 1, SlotID: 1, LeaderNodeID: 2, LeaderTerm: 1, ConfigEpoch: 1}, "u1")
		require.NoError(t, err)
		require.EqualValues(t, 1, plainNode.plainCalls.Load())
		require.Len(t, routes2, 1)
		require.Equal(t, "u1", routes2[0].UID)
	})

	t.Run("delivery_push_online_owned_and_fallback", func(t *testing.T) {
		validResp, err := encodeOnlineDeliveryPushResponse(rpcStatusOK, onlinedelivery.OwnerPushResult{
			Accepted: []onlinedelivery.Route{{UID: "u2", SessionID: 9, OwnerNodeID: 3}},
		})
		require.NoError(t, err)

		ownedNode := &ownedPresenceDeliveryTestNode{responseBytes: validResp, corruptOnFree: true}
		client := NewClient(ownedNode)
		res, err := client.PushOwner(context.Background(), onlinedelivery.OwnerPush{
			OwnerNodeID: 3,
			Routes:      []onlinedelivery.Route{{UID: "u2", SessionID: 9, OwnerNodeID: 3}},
		})
		require.NoError(t, err)
		require.EqualValues(t, 1, ownedNode.ownedCalls.Load())
		require.EqualValues(t, 0, ownedNode.plainCalls.Load())
		require.EqualValues(t, 1, ownedNode.releasedCount.Load())
		require.Len(t, res.Accepted, 1)
		require.Equal(t, "u2", res.Accepted[0].UID)
		require.EqualValues(t, 9, res.Accepted[0].SessionID)

		// Transport error propagates cleanly.
		errBoom := errors.New("dial fail")
		errNode := &ownedPresenceDeliveryTestNode{callErr: errBoom}
		_, err = NewClient(errNode).PushBatch(context.Background(), 3, runtimedelivery.PushCommand{OwnerNodeID: 3})
		require.Error(t, err)
		require.EqualValues(t, 1, errNode.ownedCalls.Load())

		// Plain CallRPC fallback works unchanged.
		plainNode := &plainPresenceDeliveryTestNode{responseBytes: validResp}
		res2, err := NewClient(plainNode).PushOwner(context.Background(), onlinedelivery.OwnerPush{
			OwnerNodeID: 3,
			Routes:      []onlinedelivery.Route{{UID: "u2", SessionID: 9, OwnerNodeID: 3}},
		})
		require.NoError(t, err)
		require.EqualValues(t, 1, plainNode.plainCalls.Load())
		require.Len(t, res2.Accepted, 1)
		require.Equal(t, "u2", res2.Accepted[0].UID)
	})
}
