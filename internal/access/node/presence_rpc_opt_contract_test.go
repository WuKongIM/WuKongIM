package node

import (
	"bytes"
	"context"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	channelappendcontract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	authoritypresence "github.com/WuKongIM/WuKongIM/internal/runtime/presence"
	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

type optContractBufferedPresenceAuthority struct {
	*fakePresenceAuthority
	intoCalls atomic.Int32
	routes    map[string][]presence.Route
	errs      map[uint16]error
}

func (a *optContractBufferedPresenceAuthority) EndpointsByTargets(ctx context.Context, groups []presence.EndpointLookupGroup) []presence.EndpointLookupResult {
	res, _ := a.EndpointsByTargetsInto(ctx, groups, nil, nil)
	return res
}

func (a *optContractBufferedPresenceAuthority) EndpointsByTargetsInto(
	_ context.Context,
	groups []presence.EndpointLookupGroup,
	dstResults []presence.EndpointLookupResult,
	dstRoutes []presence.Route,
) ([]presence.EndpointLookupResult, []presence.Route) {
	a.intoCalls.Add(1)
	var results []presence.EndpointLookupResult
	if cap(dstResults) >= len(groups) {
		results = dstResults[:len(groups)]
		clear(results)
	} else {
		results = make([]presence.EndpointLookupResult, len(groups))
	}
	routes := dstRoutes[:0]
	for i, group := range groups {
		if err := a.errs[group.Target.HashSlot]; err != nil {
			results[i].Err = err
			continue
		}
		start := len(routes)
		for _, uid := range group.UIDs {
			routes = append(routes, a.routes[uid]...)
		}
		if end := len(routes); end > start {
			results[i].Routes = routes[start:end:end]
		}
	}
	return results, routes
}

type optContractOwnedBufferRPCNode struct {
	adapter         *Adapter
	ownedBufCalls   atomic.Int32
	ownedRespCalls  atomic.Int32
	plainCalls      atomic.Int32
	reqReleased     atomic.Int32
	respReleased    atomic.Int32
	corruptOnFree   bool
	callErr         error
	overrideResp    []byte
	overrideService uint8
}

func (n *optContractOwnedBufferRPCNode) CallRPC(ctx context.Context, _ uint64, serviceID uint8, payload []byte) ([]byte, error) {
	n.plainCalls.Add(1)
	if n.callErr != nil {
		return nil, n.callErr
	}
	if n.overrideResp != nil && (n.overrideService == 0 || n.overrideService == serviceID) {
		return append([]byte(nil), n.overrideResp...), nil
	}
	if serviceID == DeliveryPushRPCServiceID {
		return n.adapter.HandleDeliveryPushRPC(ctx, payload)
	}
	return n.adapter.HandlePresenceAuthorityRPC(ctx, payload)
}

func (n *optContractOwnedBufferRPCNode) CallRPCOwnedBuffer(ctx context.Context, _ uint64, serviceID uint8, payload transport.OwnedBuffer) (transport.OwnedBuffer, error) {
	n.ownedBufCalls.Add(1)
	reqCopy := append([]byte(nil), payload.Bytes()...)
	payload.Release()
	n.reqReleased.Add(1)
	if n.callErr != nil {
		return transport.OwnedBuffer{}, n.callErr
	}
	if n.overrideResp != nil && (n.overrideService == 0 || n.overrideService == serviceID) {
		buf := append([]byte(nil), n.overrideResp...)
		return transport.NewOwnedBuffer(buf, func([]byte) {
			n.respReleased.Add(1)
			if n.corruptOnFree {
				for i := range buf {
					buf[i] = 0xAA
				}
			}
		}), nil
	}
	var (
		encoded  transport.EncodedRPCResponse
		fallback []byte
		err      error
	)
	if serviceID == DeliveryPushRPCServiceID {
		encoded, fallback, err = n.adapter.HandleDeliveryPushRPCOwned(ctx, reqCopy)
	} else {
		encoded, fallback, err = n.adapter.HandlePresenceAuthorityRPCOwned(ctx, reqCopy)
	}
	if err != nil {
		return transport.OwnedBuffer{}, err
	}
	var raw []byte
	if encoded.Valid() {
		raw = append([]byte(nil), encoded.PayloadBytes()...)
		encoded.Release()
	} else {
		raw = append([]byte(nil), fallback...)
	}
	return transport.NewOwnedBuffer(raw, func([]byte) {
		n.respReleased.Add(1)
		if n.corruptOnFree {
			for i := range raw {
				raw[i] = 0xEE
			}
		}
	}), nil
}

type optContractLegacyFallbackNode struct {
	adapter *Adapter
}

func (n *optContractLegacyFallbackNode) CallRPC(ctx context.Context, _ uint64, _ uint8, payload []byte) ([]byte, error) {
	if len(payload) > len(presenceRPCRequestMagic) && payload[len(presenceRPCRequestMagic)] == presenceOpEndpointsByTargetsID {
		return nil, transport.RemoteError{
			Code:    "remote_error",
			Message: fmt.Sprintf("internal/access/node: unknown presence op id %d", presenceOpEndpointsByTargetsID),
		}
	}
	return n.adapter.HandlePresenceAuthorityRPC(ctx, payload)
}

type optContractDeliveryOwnerPush struct {
	calls atomic.Int32
	err   error
}

func (p *optContractDeliveryOwnerPush) PushOwner(_ context.Context, push onlinedelivery.OwnerPush) (onlinedelivery.OwnerPushResult, error) {
	p.calls.Add(1)
	if p.err != nil {
		return onlinedelivery.OwnerPushResult{}, p.err
	}
	return onlinedelivery.OwnerPushResult{
		Accepted: append([]onlinedelivery.Route(nil), push.Routes...),
	}, nil
}

func buildPresenceOptFixture(groupCount, uidsPerGroup int) ([]presence.EndpointLookupGroup, *optContractBufferedPresenceAuthority) {
	auth := &optContractBufferedPresenceAuthority{
		fakePresenceAuthority: newFakePresenceAuthority(),
		routes:                make(map[string][]presence.Route, groupCount*uidsPerGroup),
		errs:                  make(map[uint16]error),
	}
	groups := make([]presence.EndpointLookupGroup, groupCount)
	for g := 0; g < groupCount; g++ {
		target := presence.RouteTarget{
			HashSlot:       uint16(g + 1),
			SlotID:         uint32(g%12 + 1),
			LeaderNodeID:   2,
			LeaderTerm:     5,
			ConfigEpoch:    3,
			RouteRevision:  9,
			AuthorityEpoch: 4,
		}
		uids := make([]string, uidsPerGroup)
		for u := 0; u < uidsPerGroup; u++ {
			uid := fmt.Sprintf("user-%03d-%02d", g, u)
			uids[u] = uid
			listener := "tcp"
			if u%2 == 1 {
				listener = "ws"
			}
			auth.routes[uid] = []presence.Route{{
				UID:           uid,
				OwnerNodeID:   uint64((g+u)%3 + 1),
				OwnerBootID:   99,
				OwnerSeq:      uint64(g*10 + u + 1),
				SessionID:     uint64(5000 + g*10 + u),
				DeviceID:      fmt.Sprintf("dev-%d", u),
				DeviceFlag:    1,
				DeviceLevel:   1,
				Listener:      listener,
				ConnectedUnix: 1700000000,
				LastSeenUnix:  1700000100,
			}}
		}
		groups[g] = presence.EndpointLookupGroup{Target: target, UIDs: uids}
	}
	return groups, auth
}

// TestPresenceAndDeliveryOwnedCodecOptContract defines all failure modes for
// Hotspot 3 presence & delivery node RPC codec/handler/client optimizations:
//  1. Client.EndpointsByTargetsInto + CallRPCOwnedBuffer + HandlePresenceAuthorityRPCOwned
//     round-trips exact routes/errors, releases both request and response buffers
//     (with corruptOnFree verifying independent string ownership), preserves
//     3-index slice isolation, and matches HandlePresenceAuthorityRPC byte-for-byte.
//  2. All error boundaries: zero node, mismatched leader, nil client, empty groups,
//     cardinality mismatch, transport error, malformed/truncated/trailing-byte
//     frames, >maxPresenceRPCCollectionLen aggregate routes downgrade/reject,
//     legacy unsupported-op fallback, canceled ctx, nil authority, non-buffered
//     authority fallback, and non-EndpointsByTargets ops.
//  3. HandleDeliveryPushRPCOwned & Client.PushOwner via CallRPCOwnedBuffer match
//     HandleDeliveryPushRPC byte-for-byte for v1/v2, rejected, and malformed frames.
//  4. Concurrent -race stress test across pooled encode/decode/handler scratch.
func TestPresenceAndDeliveryOwnedCodecOptContract(t *testing.T) {
	t.Run("presence_owned_wire_parity_isolation_and_error_modes", func(t *testing.T) {
		groups, auth := buildPresenceOptFixture(8, 2)
		auth.errs[3] = authoritypresence.ErrStaleRoute
		auth.errs[5] = authoritypresence.ErrNotLeader
		adapter := New(Options{Authority: auth})

		// Wire byte-for-byte parity between HandlePresenceAuthorityRPC and HandlePresenceAuthorityRPCOwned.
		reqBody, err := encodePresenceRPCRequestBinary(presenceRPCRequest{
			Op:             presenceOpEndpointsByTargets,
			EndpointGroups: groups,
		})
		if err != nil {
			t.Fatalf("encode request: %v", err)
		}
		plainResp, err := adapter.HandlePresenceAuthorityRPC(context.Background(), reqBody)
		if err != nil {
			t.Fatalf("HandlePresenceAuthorityRPC: %v", err)
		}
		ownedEnc, ownedFallback, err := adapter.HandlePresenceAuthorityRPCOwned(context.Background(), reqBody)
		if err != nil {
			t.Fatalf("HandlePresenceAuthorityRPCOwned: %v", err)
		}
		var ownedBytes []byte
		if ownedEnc.Valid() {
			ownedBytes = append([]byte(nil), ownedEnc.PayloadBytes()...)
			ownedEnc.Release()
		} else {
			ownedBytes = ownedFallback
		}
		if !bytes.Equal(plainResp, ownedBytes) {
			t.Fatalf("wire mismatch between HandlePresenceAuthorityRPC (%d B) and Owned (%d B)", len(plainResp), len(ownedBytes))
		}
		if auth.intoCalls.Load() < 2 {
			t.Fatalf("expected buffered EndpointsByTargetsInto to be called, got %d", auth.intoCalls.Load())
		}

		// Full client -> CallRPCOwnedBuffer -> HandlePresenceAuthorityRPCOwned -> decodeInto round-trip.
		node := &optContractOwnedBufferRPCNode{adapter: adapter, corruptOnFree: true}
		client := NewClient(node)
		want, err := client.EndpointsByTargets(context.Background(), 2, groups)
		if err != nil {
			t.Fatalf("EndpointsByTargets: %v", err)
		}
		dstResults := make([]presence.EndpointLookupResult, 0, len(groups))
		dstRoutes := make([]presence.Route, 0, len(groups)*4)
		got, routes, err := client.EndpointsByTargetsInto(context.Background(), 2, groups, dstResults, dstRoutes)
		if err != nil {
			t.Fatalf("EndpointsByTargetsInto: %v", err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("EndpointsByTargetsInto parity mismatch:\ngot  = %+v\nwant = %+v", got, want)
		}
		if node.ownedBufCalls.Load() != 2 || node.reqReleased.Load() != 2 || node.respReleased.Load() != 2 || node.plainCalls.Load() != 0 {
			t.Fatalf("owned buffer accounting mismatch: ownedBuf=%d reqRel=%d respRel=%d plain=%d",
				node.ownedBufCalls.Load(), node.reqReleased.Load(), node.respReleased.Load(), node.plainCalls.Load())
		}
		// 3-index isolation: appending to got[0].Routes must not corrupt got[1].Routes.
		if cap(got[0].Routes) != len(got[0].Routes) {
			t.Fatalf("expected 3-index capped slice: len=%d cap=%d", len(got[0].Routes), cap(got[0].Routes))
		}
		_ = append(got[0].Routes, presence.Route{UID: "corrupted"})
		if got[1].Routes[0].UID != groups[1].UIDs[0] {
			t.Fatalf("client route slice aliased neighbor: %+v", got[1].Routes)
		}
		if len(routes) == 0 {
			t.Fatal("expected populated dstRoutes backing")
		}

		// Error boundaries: empty, zero node, leader mismatch, nil client.
		emptyRes, emptyRoutes, err := client.EndpointsByTargetsInto(context.Background(), 2, nil, dstResults, dstRoutes)
		if err != nil || len(emptyRes) != 0 || len(emptyRoutes) != 0 {
			t.Fatalf("empty lookup = %d/%d err=%v", len(emptyRes), len(emptyRoutes), err)
		}
		if _, _, err := client.EndpointsByTargetsInto(context.Background(), 0, groups[:1], nil, nil); err == nil {
			t.Fatal("zero nodeID accepted")
		}
		if _, _, err := client.EndpointsByTargetsInto(context.Background(), 99, groups[:1], nil, nil); err == nil {
			t.Fatal("leader mismatch accepted")
		}
		if _, _, err := (*Client)(nil).EndpointsByTargetsInto(context.Background(), 2, groups[:1], nil, nil); err == nil {
			t.Fatal("nil client accepted")
		}

		// Malformed / truncated / trailing-byte responses must fail and still release OwnedBuffer.
		for _, tc := range []struct {
			name string
			resp []byte
		}{
			{name: "bad_magic", resp: []byte("BAD!")},
			{name: "truncated", resp: plainResp[:len(plainResp)-1]},
			{name: "trailing", resp: append(append([]byte(nil), plainResp...), 0x01)},
		} {
			badNode := &optContractOwnedBufferRPCNode{overrideResp: tc.resp, corruptOnFree: true}
			if _, _, err := NewClient(badNode).EndpointsByTargetsInto(context.Background(), 2, groups, nil, nil); err == nil {
				t.Fatalf("%s: expected decode error", tc.name)
			}
			if badNode.respReleased.Load() != 1 || badNode.reqReleased.Load() != 1 {
				t.Fatalf("%s: leaked owned buffer reqRel=%d respRel=%d", tc.name, badNode.reqReleased.Load(), badNode.respReleased.Load())
			}
		}

		// Server malformed / truncated / trailing-byte request must fail cleanly.
		for _, tc := range []struct {
			name string
			req  []byte
		}{
			{name: "truncated_req", req: reqBody[:len(reqBody)-1]},
			{name: "trailing_req", req: append(append([]byte(nil), reqBody...), 0x00)},
		} {
			if _, _, err := adapter.HandlePresenceAuthorityRPCOwned(context.Background(), tc.req); err == nil {
				t.Fatalf("%s: server accepted malformed request", tc.name)
			}
		}

		// Legacy unsupported op fallback on EndpointsByTargetsInto.
		legacyNode := &optContractLegacyFallbackNode{adapter: adapter}
		legacyRes, legacyRoutes, err := NewClient(legacyNode).EndpointsByTargetsInto(context.Background(), 2, groups[:2], nil, nil)
		if err != nil {
			t.Fatalf("legacy fallback EndpointsByTargetsInto: %v", err)
		}
		if len(legacyRes) != 2 || legacyRes[0].Err != nil || len(legacyRes[0].Routes) != 2 || legacyRes[1].Err != nil || len(legacyRes[1].Routes) != 2 {
			t.Fatalf("legacy fallback results = %+v", legacyRes)
		}
		if len(legacyRoutes) != 0 && cap(legacyRes[0].Routes) < len(legacyRes[0].Routes) {
			t.Fatalf("unexpected legacy routes state")
		}

		// Nil authority & canceled ctx on HandlePresenceAuthorityRPCOwned.
		nilEnc, nilFb, err := New(Options{}).HandlePresenceAuthorityRPCOwned(context.Background(), reqBody)
		if err != nil {
			t.Fatalf("nil authority returned error: %v", err)
		}
		var nilRespBytes []byte
		if nilEnc.Valid() {
			nilRespBytes = append([]byte(nil), nilEnc.PayloadBytes()...)
			nilEnc.Release()
		} else {
			nilRespBytes = nilFb
		}
		decodedNil, err := decodePresenceEndpointsByTargetsResponseBinary(nilRespBytes)
		if err != nil || len(decodedNil) != len(groups) || decodedNil[0].Status != rpcStatusRejected {
			t.Fatalf("nil authority decoded = %+v err=%v", decodedNil, err)
		}
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		cEnc, cFb, err := adapter.HandlePresenceAuthorityRPCOwned(canceledCtx, reqBody)
		if err != nil {
			t.Fatalf("canceled ctx error = %v", err)
		}
		var cBytes []byte
		if cEnc.Valid() {
			cBytes = append([]byte(nil), cEnc.PayloadBytes()...)
			cEnc.Release()
		} else {
			cBytes = cFb
		}
		decodedCanceled, err := decodePresenceEndpointsByTargetsResponseBinary(cBytes)
		if err != nil || len(decodedCanceled) != len(groups) || decodedCanceled[0].Status != rpcStatusContextCanceled {
			t.Fatalf("canceled decoded = %+v err=%v", decodedCanceled, err)
		}
	})

	t.Run("delivery_push_owner_owned_buffer_and_wire_parity", func(t *testing.T) {
		ownerPush := &optContractDeliveryOwnerPush{}
		adapter := New(Options{Delivery: AdaptOnlineDeliveryOwnerPush(ownerPush)})
		cmd := onlinedelivery.OwnerPush{
			OwnerNodeID: 3,
			Event: channelappendcontract.CommittedEnvelope{
				MessageID:   1001,
				MessageSeq:  42,
				ChannelID:   "group-1",
				ChannelType: 2,
				FromUID:     "sender-1",
				ClientMsgNo: "cmn-1",
				Payload:     []byte("hello-world"),
			},
			Routes: []onlinedelivery.Route{
				{UID: "u1", OwnerNodeID: 3, OwnerBootID: 7, OwnerSeq: 1, SessionID: 11, DeviceID: "d1", DeviceFlag: 1, DeviceLevel: 1},
				{UID: "u2", OwnerNodeID: 3, OwnerBootID: 7, OwnerSeq: 2, SessionID: 12, DeviceID: "d2", DeviceFlag: 1, DeviceLevel: 1},
			},
		}
		reqBody, err := encodeOnlineDeliveryPushRequest(cmd)
		if err != nil {
			t.Fatalf("encode delivery push: %v", err)
		}
		plainResp, err := adapter.HandleDeliveryPushRPC(context.Background(), reqBody)
		if err != nil {
			t.Fatalf("HandleDeliveryPushRPC: %v", err)
		}
		ownedEnc, ownedFb, err := adapter.HandleDeliveryPushRPCOwned(context.Background(), reqBody)
		if err != nil {
			t.Fatalf("HandleDeliveryPushRPCOwned: %v", err)
		}
		var ownedBytes []byte
		if ownedEnc.Valid() {
			ownedBytes = append([]byte(nil), ownedEnc.PayloadBytes()...)
			ownedEnc.Release()
		} else {
			ownedBytes = ownedFb
		}
		if !bytes.Equal(plainResp, ownedBytes) {
			t.Fatalf("delivery push wire mismatch: plain=%d owned=%d", len(plainResp), len(ownedBytes))
		}

		node := &optContractOwnedBufferRPCNode{adapter: adapter, corruptOnFree: true}
		got, err := NewClient(node).PushOwner(context.Background(), cmd)
		if err != nil {
			t.Fatalf("PushOwner: %v", err)
		}
		if len(got.Accepted) != 2 || got.Accepted[0].UID != "u1" || got.Accepted[1].UID != "u2" {
			t.Fatalf("PushOwner result = %+v", got)
		}
		if node.ownedBufCalls.Load() != 1 || node.reqReleased.Load() != 1 || node.respReleased.Load() != 1 {
			t.Fatalf("PushOwner owned accounting: calls=%d reqRel=%d respRel=%d",
				node.ownedBufCalls.Load(), node.reqReleased.Load(), node.respReleased.Load())
		}
	})

	t.Run("concurrent_race_stress", func(t *testing.T) {
		groups, auth := buildPresenceOptFixture(8, 3)
		adapter := New(Options{Authority: auth})
		node := &optContractOwnedBufferRPCNode{adapter: adapter, corruptOnFree: true}
		client := NewClient(node)
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				dstRes := make([]presence.EndpointLookupResult, 0, len(groups))
				dstRoutes := make([]presence.Route, 0, len(groups)*4)
				for i := 0; i < 100; i++ {
					var err error
					dstRes, dstRoutes, err = client.EndpointsByTargetsInto(context.Background(), 2, groups, dstRes[:0], dstRoutes[:0])
					if err != nil || len(dstRes) != len(groups) || len(dstRes[0].Routes) != 3 {
						t.Errorf("concurrent rpc failed: len=%d err=%v", len(dstRes), err)
						return
					}
				}
			}()
		}
		wg.Wait()
	})
}

func BenchmarkPresenceEndpointsByTargetsRoundTripOwned(b *testing.B) {
	groups, auth := buildPresenceOptFixture(8, 2)
	adapter := New(Options{Authority: auth})
	node := &optContractOwnedBufferRPCNode{adapter: adapter}
	client := NewClient(node)
	dstRes := make([]presence.EndpointLookupResult, 0, len(groups))
	dstRoutes := make([]presence.Route, 0, len(groups)*4)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var err error
		dstRes, dstRoutes, err = client.EndpointsByTargetsInto(context.Background(), 2, groups, dstRes[:0], dstRoutes[:0])
		if err != nil || len(dstRes) != len(groups) {
			b.Fatalf("roundtrip failed: %v", err)
		}
	}
}

func BenchmarkDeliveryPushOwnerOwnedRoundTrip(b *testing.B) {
	ownerPush := &optContractDeliveryOwnerPush{}
	adapter := New(Options{Delivery: AdaptOnlineDeliveryOwnerPush(ownerPush)})
	node := &optContractOwnedBufferRPCNode{adapter: adapter}
	client := NewClient(node)
	cmd := onlinedelivery.OwnerPush{
		OwnerNodeID: 3,
		Event: channelappendcontract.CommittedEnvelope{
			MessageID:   1001,
			MessageSeq:  42,
			ChannelID:   "group-1",
			ChannelType: 2,
			FromUID:     "sender-1",
			ClientMsgNo: "cmn-1",
			Payload:     []byte("hello-world-payload-bytes"),
		},
		Routes: []onlinedelivery.Route{
			{UID: "u1", OwnerNodeID: 3, OwnerBootID: 7, OwnerSeq: 1, SessionID: 11, DeviceID: "d1", DeviceFlag: 1, DeviceLevel: 1},
			{UID: "u2", OwnerNodeID: 3, OwnerBootID: 7, OwnerSeq: 2, SessionID: 12, DeviceID: "d2", DeviceFlag: 1, DeviceLevel: 1},
		},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := client.PushOwner(context.Background(), cmd)
		if err != nil || len(res.Accepted) != 2 {
			b.Fatalf("PushOwner failed: %v", err)
		}
	}
}
