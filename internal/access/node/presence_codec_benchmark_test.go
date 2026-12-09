package node

import (
	"strconv"
	"testing"

	authority "github.com/WuKongIM/WuKongIM/internal/runtime/presence"
	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	"github.com/stretchr/testify/require"
)

func benchmarkPresenceRoutes(n int) []presence.Route {
	routes := make([]presence.Route, n)
	for i := range routes {
		routes[i] = presence.Route{
			UID:           "bench-user-" + strconv.Itoa(i),
			OwnerNodeID:   2,
			OwnerBootID:   99,
			OwnerSeq:      uint64(i + 1),
			SessionID:     uint64(10_000 + i),
			DeviceID:      "ios-device-001",
			DeviceFlag:    1,
			DeviceLevel:   1,
			Listener:      "tcp",
			ConnectedUnix: 1_700_000_000,
			LastSeenUnix:  1_700_000_120,
		}
	}
	return routes
}

func TestPresenceGenerationAndRPCCodecRoundTripAndBounds(t *testing.T) {
	claim := authority.GenerationClaim{
		Target: presence.RouteTarget{
			HashSlot:       42,
			SlotID:         3,
			LeaderNodeID:   1,
			LeaderTerm:     7,
			ConfigEpoch:    9,
			RouteRevision:  11,
			AuthorityEpoch: 13,
		},
		OwnerSetEpoch:      5,
		ServingBoot:        101,
		Generation:         17,
		PreviousGeneration: 16,
		AppliedRaftIndex:   888,
	}
	routes := benchmarkPresenceRoutes(64)

	for _, req := range []generationRequest{
		{Op: generationRegister, Claim: claim, Route: routes[0]},
		{Op: generationTouch, Claim: claim, Routes: routes},
		{Op: generationUnregister, Claim: claim, Identity: routes[0].Identity(), OwnerSeq: 42},
		{Op: generationCommit, Claim: claim, Token: "12345"},
		{Op: generationReadUIDs, Claim: claim, UIDs: []string{"u1", "u2", "u3"}},
	} {
		encoded, err := encodeGenerationRequest(req)
		require.NoError(t, err)
		decoded, err := decodeGenerationRequest(encoded)
		require.NoError(t, err)
		require.Equal(t, req, decoded)
	}

	receipt := &authority.ActivationReceipt{
		Claim:    claim,
		Owner:    authority.OwnerCut{NodeID: 2, BootID: 99, Cut: 100},
		Identity: routes[0].Identity(),
		OwnerSeq: 1,
	}
	for _, resp := range []generationResponse{
		{Op: generationTouch, Status: rpcStatusOK},
		{Op: generationRegister, Status: rpcStatusOK, Register: presence.RegisterResult{Receipt: receipt}},
		{Op: generationCommit, Status: rpcStatusOK, Receipt: receipt},
	} {
		encoded, err := encodeGenerationResponse(resp)
		require.NoError(t, err)
		decoded, err := decodeGenerationResponse(encoded, resp.Op)
		require.NoError(t, err)
		require.Equal(t, resp, decoded)
	}

	// Oversized touch routes must fail closed.
	_, err := encodeGenerationRequest(generationRequest{
		Op:     generationTouch,
		Claim:  claim,
		Routes: make([]presence.Route, 4097),
	})
	require.Error(t, err)

	// Legacy presence RPC request/response round-trip for TouchRoutes.
	rpcReq := presenceRPCRequest{
		Op:     presenceOpTouchRoutes,
		Target: claim.Target,
		Routes: routes,
	}
	rpcBody, err := encodePresenceRPCRequestBinary(rpcReq)
	require.NoError(t, err)
	decodedRPCReq, err := decodePresenceRPCRequest(rpcBody)
	require.NoError(t, err)
	require.Equal(t, rpcReq, decodedRPCReq)

	rpcResp := presenceRPCResponse{
		Status: rpcStatusOK,
		Register: presence.RegisterResult{
			PendingToken: "99",
			Actions: []presence.RouteAction{{
				UID:         "u1",
				OwnerNodeID: 2,
				OwnerBootID: 99,
				SessionID:   100,
				Kind:        presence.ActionKindKickThenClose,
				Reason:      "presence_conflict",
			}},
		},
	}
	respBody, err := encodePresenceRPCResponseBinary(rpcResp)
	require.NoError(t, err)
	decodedRPCResp, err := decodePresenceRPCResponse(respBody)
	require.NoError(t, err)
	require.Equal(t, rpcResp, decodedRPCResp)
}

func BenchmarkPresenceGenerationCodec(b *testing.B) {
	claim := authority.GenerationClaim{
		Target: presence.RouteTarget{
			HashSlot:       42,
			SlotID:         3,
			LeaderNodeID:   1,
			LeaderTerm:     7,
			ConfigEpoch:    9,
			RouteRevision:  11,
			AuthorityEpoch: 13,
		},
		OwnerSetEpoch:      5,
		ServingBoot:        101,
		Generation:         17,
		PreviousGeneration: 16,
		AppliedRaftIndex:   888,
	}
	routes := benchmarkPresenceRoutes(64)

	b.Run("register_req_encode", func(b *testing.B) {
		req := generationRequest{Op: generationRegister, Claim: claim, Route: routes[0]}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			body, err := encodeGenerationRequest(req)
			if err != nil || len(body) == 0 {
				b.Fatalf("encodeGenerationRequest() = (%d, %v)", len(body), err)
			}
		}
	})
	b.Run("touch_req_64_encode", func(b *testing.B) {
		req := generationRequest{Op: generationTouch, Claim: claim, Routes: routes}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			body, err := encodeGenerationRequest(req)
			if err != nil || len(body) == 0 {
				b.Fatalf("encodeGenerationRequest() = (%d, %v)", len(body), err)
			}
		}
	})
	b.Run("touch_resp_ok_encode", func(b *testing.B) {
		resp := generationResponse{Op: generationTouch, Status: rpcStatusOK}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			body, err := encodeGenerationResponse(resp)
			if err != nil || len(body) == 0 {
				b.Fatalf("encodeGenerationResponse() = (%d, %v)", len(body), err)
			}
		}
	})
	b.Run("rpc_touch_req_64_encode", func(b *testing.B) {
		req := presenceRPCRequest{Op: presenceOpTouchRoutes, Target: claim.Target, Routes: routes}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			body, err := encodePresenceRPCRequestBinary(req)
			if err != nil || len(body) == 0 {
				b.Fatalf("encodePresenceRPCRequestBinary() = (%d, %v)", len(body), err)
			}
		}
	})
}
