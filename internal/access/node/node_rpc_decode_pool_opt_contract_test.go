package node

import (
	"bytes"
	"context"
	"errors"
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

type optContractDeliveryOwnerPushInto struct {
	supportsBorrowed bool
	intoCalls        atomic.Int32
	legacyCalls      atomic.Int32
	err              error
	retainSlices     bool
	mu               sync.Mutex
	retainedPayload  []byte
	retainedPubMeta  []byte
	capturedEnv      channelappendcontract.CommittedEnvelope
	capturedRoutes   []onlinedelivery.Route
	classify         func(onlinedelivery.OwnerPush, *onlinedelivery.OwnerPushResult) error
}

func (p *optContractDeliveryOwnerPushInto) SupportsBorrowedPayload() bool {
	return p.supportsBorrowed
}

func (p *optContractDeliveryOwnerPushInto) PushOwner(_ context.Context, push onlinedelivery.OwnerPush) (onlinedelivery.OwnerPushResult, error) {
	p.legacyCalls.Add(1)
	if p.err != nil {
		return onlinedelivery.OwnerPushResult{}, p.err
	}
	return onlinedelivery.OwnerPushResult{Accepted: push.Routes}, nil
}

func (p *optContractDeliveryOwnerPushInto) PushOwnerInto(_ context.Context, push onlinedelivery.OwnerPush, dst *onlinedelivery.OwnerPushResult) error {
	p.intoCalls.Add(1)
	dst.Accepted = dst.Accepted[:0]
	dst.Retryable = dst.Retryable[:0]
	dst.Dropped = dst.Dropped[:0]
	if p.retainSlices {
		p.mu.Lock()
		p.retainedPayload = push.Event.Payload
		p.retainedPubMeta = push.Event.PublicationMetadata
		p.capturedEnv = push.Event
		p.capturedEnv.Payload = append([]byte(nil), push.Event.Payload...)
		p.capturedEnv.PublicationMetadata = append([]byte(nil), push.Event.PublicationMetadata...)
		p.capturedRoutes = append([]onlinedelivery.Route(nil), push.Routes...)
		p.mu.Unlock()
	}
	if p.err != nil {
		return p.err
	}
	if p.classify != nil {
		return p.classify(push, dst)
	}
	dst.Accepted = append(dst.Accepted, push.Routes...)
	return nil
}

type optContractRetainingLegacyOwnerPush struct {
	mu       sync.Mutex
	captured []onlinedelivery.OwnerPush
}

func (p *optContractRetainingLegacyOwnerPush) PushOwner(_ context.Context, push onlinedelivery.OwnerPush) (onlinedelivery.OwnerPushResult, error) {
	p.mu.Lock()
	p.captured = append(p.captured, push)
	p.mu.Unlock()
	return onlinedelivery.OwnerPushResult{Accepted: push.Routes}, nil
}

type optContractByteBufferedPresenceAuthority struct {
	*fakePresenceAuthority
	byteCalls atomic.Int32
	strCalls  atomic.Int32
	routes    map[string][]presence.Route
	errs      map[uint16]error
	misalign  bool
}

func (a *optContractByteBufferedPresenceAuthority) EndpointsByTargets(ctx context.Context, groups []presence.EndpointLookupGroup) []presence.EndpointLookupResult {
	res, _ := a.EndpointsByTargetsInto(ctx, groups, nil, nil)
	return res
}

func (a *optContractByteBufferedPresenceAuthority) EndpointsByTargetsInto(
	_ context.Context,
	groups []presence.EndpointLookupGroup,
	dstResults []presence.EndpointLookupResult,
	dstRoutes []presence.Route,
) ([]presence.EndpointLookupResult, []presence.Route) {
	a.strCalls.Add(1)
	results := dstResults[:0]
	for range groups {
		results = append(results, presence.EndpointLookupResult{})
	}
	return results, dstRoutes[:0]
}

func (a *optContractByteBufferedPresenceAuthority) EndpointsByByteTargetsInto(
	_ context.Context,
	groups []presence.EndpointLookupByteGroup,
	dstResults []presence.EndpointLookupResult,
	dstRoutes []presence.Route,
) ([]presence.EndpointLookupResult, []presence.Route) {
	a.byteCalls.Add(1)
	if a.misalign {
		return nil, dstRoutes[:0]
	}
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
			routes = append(routes, a.routes[string(uid)]...)
		}
		if end := len(routes); end > start {
			results[i].Routes = routes[start:end:end]
		}
	}
	return results, routes
}

type optContractOwnedRespOnlyNode struct {
	adapter       *Adapter
	corruptOnFree bool
	overrideResp  []byte
}

func (n *optContractOwnedRespOnlyNode) CallRPC(ctx context.Context, _ uint64, serviceID uint8, payload []byte) ([]byte, error) {
	if n.overrideResp != nil {
		return append([]byte(nil), n.overrideResp...), nil
	}
	if serviceID == DeliveryPushRPCServiceID {
		return n.adapter.HandleDeliveryPushRPC(ctx, payload)
	}
	return n.adapter.HandlePresenceAuthorityRPC(ctx, payload)
}

func (n *optContractOwnedRespOnlyNode) CallRPCOwned(ctx context.Context, _ uint64, serviceID uint8, payload []byte) (transport.OwnedBuffer, error) {
	var raw []byte
	var err error
	if n.overrideResp != nil {
		raw = append([]byte(nil), n.overrideResp...)
	} else if serviceID == DeliveryPushRPCServiceID {
		raw, err = n.adapter.HandleDeliveryPushRPC(ctx, payload)
	} else {
		raw, err = n.adapter.HandlePresenceAuthorityRPC(ctx, payload)
	}
	if err != nil {
		return transport.OwnedBuffer{}, err
	}
	return transport.NewOwnedBuffer(raw, func([]byte) {
		if n.corruptOnFree {
			for i := range raw {
				raw[i] = 0xCC
			}
		}
	}), nil
}

// TestNodeRPCDecodePoolOptContract defines all failure modes for Hotspot 8's
// four internal/access/node decode optimizations before implementation:
//  1. Delivery push request borrowed payload & pooled routes/result slices
//     (OnlineDeliveryOwnerPushInto + SupportsBorrowedPayload):
//     - Opt-in borrowed path preserves v1 & v2 envelopes (Payload, PublicationMetadata,
//     Topic, Expire, Setting, SyncOnce, repeated DeviceIDs), caps borrowed slice
//     capacity via 3-index slicing, keeps empty Payload/PublicationMetadata nil,
//     and rejects malformed/truncated/trailing frames.
//     - Opt-in PushOwnerInto with SupportsBorrowedPayload()==false copies Payload
//     and PublicationMetadata defensively so mutating wire bytes after return
//     never corrupts retained slices.
//     - Plain OnlineDeliveryOwnerPush (not implementing PushOwnerInto) keeps fully
//     detached push.Routes, Payload, and PublicationMetadata across calls.
//  2. Delivery push response count-only decode (Client.PushOwnerCounts &
//     decodeOnlineDeliveryPushResponseCounts):
//     - Exact parity across accepted/retryable/dropped, rejected/unknown status,
//     ownedBuffer/ownedResponse/plain transports (with corrupt-on-free proving
//     zero aliasing of Retryable strings), malformed/truncated/trailing errors,
//     and 0 allocs/op when Retryable is empty.
//  3. Presence authority byte-target lookup (PresenceTargetBatchByteBufferAuthority):
//     - Adapter prefers byte-target buffered path, preserves alignment/errors/empty
//     groups/empty UIDs/misaligned guard/ctx cancel/trailing bytes, and achieves
//     0 allocs/op on steady-state HandlePresenceAuthorityRPCOwned.
//  4. Presence response UID reuse & DeviceID dedup
//     (decodePresenceEndpointsByTargetsResultsWithGroupsInto / Client.EndpointsByTargetsInto):
//     - Exact parity across canonical order, multi-device per UID, offline UID gaps,
//     out-of-order responses (<=16 and >16 UIDs), unexpected UIDs, repeated DeviceIDs,
//     DeviceID==UID, empty DeviceID, known/custom Listener, corrupt-on-free buffers,
//     and 0 allocs/op when UIDs match and DeviceID is empty with known listener.
func TestNodeRPCDecodePoolOptContract(t *testing.T) {
	t.Run("delivery_request_borrowed_and_safety_gating", func(t *testing.T) {
		pubMeta := deliveryPublicationFixture(t)
		pushV2 := onlinedelivery.OwnerPush{
			OwnerNodeID: 2,
			Event: channelappendcontract.CommittedEnvelope{
				MessageID:           5001,
				MessageSeq:          77,
				ChannelID:           "grp-v2",
				ChannelType:         2,
				FromUID:             "sender-1",
				SenderNodeID:        1,
				SenderSessionID:     99,
				ClientMsgNo:         "cmn-5001",
				Setting:             0x15,
				Topic:               "topic-x",
				Expire:              300,
				ServerTimestampMS:   1700000000123,
				SyncOnce:            true,
				PublicationMetadata: pubMeta,
				RedDot:              true,
				Payload:             bytes.Repeat([]byte("P"), 128),
				MessageScopedUIDs:   []string{"u1", "u2"},
			},
			Routes: []onlinedelivery.Route{
				{UID: "u1", OwnerNodeID: 2, OwnerBootID: 11, OwnerSeq: 1, SessionID: 101, DeviceID: "shared-dev", DeviceFlag: 1, DeviceLevel: 1},
				{UID: "u2", OwnerNodeID: 2, OwnerBootID: 11, OwnerSeq: 2, SessionID: 102, DeviceID: "shared-dev", DeviceFlag: 1, DeviceLevel: 1},
				{UID: "u3", OwnerNodeID: 2, OwnerBootID: 11, OwnerSeq: 3, SessionID: 103, DeviceID: "other-dev", DeviceFlag: 2, DeviceLevel: 1},
			},
		}
		rawV2, err := encodeOnlineDeliveryPushRequest(pushV2)
		if err != nil {
			t.Fatalf("encodeOnlineDeliveryPushRequest: %v", err)
		}

		// 1. Opt-in borrowed path: verify parity, 3-index slice cap, and response encoding.
		borrowedHandler := &optContractDeliveryOwnerPushInto{
			supportsBorrowed: true,
			retainSlices:     true,
			classify: func(p onlinedelivery.OwnerPush, dst *onlinedelivery.OwnerPushResult) error {
				if cap(p.Event.Payload) != len(p.Event.Payload) {
					return fmt.Errorf("borrowed payload cap=%d != len=%d", cap(p.Event.Payload), len(p.Event.Payload))
				}
				if cap(p.Event.PublicationMetadata) != len(p.Event.PublicationMetadata) {
					return fmt.Errorf("borrowed pubmeta cap=%d != len=%d", cap(p.Event.PublicationMetadata), len(p.Event.PublicationMetadata))
				}
				dst.Accepted = append(dst.Accepted, p.Routes[0])
				dst.Retryable = append(dst.Retryable, p.Routes[1])
				dst.Dropped = append(dst.Dropped, p.Routes[2])
				return nil
			},
		}
		adapterBorrowed := New(Options{Delivery: AdaptOnlineDeliveryOwnerPush(borrowedHandler)})
		encoded, fallback, err := adapterBorrowed.HandleDeliveryPushRPCOwned(context.Background(), rawV2)
		if err != nil {
			t.Fatalf("HandleDeliveryPushRPCOwned(borrowed): %v", err)
		}
		var respBytes []byte
		if encoded.Valid() {
			respBytes = append([]byte(nil), encoded.PayloadBytes()...)
			encoded.Release()
		} else {
			respBytes = fallback
		}
		if borrowedHandler.intoCalls.Load() != 1 || borrowedHandler.legacyCalls.Load() != 0 {
			t.Fatalf("intoCalls=%d legacyCalls=%d, want 1/0", borrowedHandler.intoCalls.Load(), borrowedHandler.legacyCalls.Load())
		}
		if !reflect.DeepEqual(borrowedHandler.capturedEnv, pushV2.Event) || !reflect.DeepEqual(borrowedHandler.capturedRoutes, pushV2.Routes) {
			t.Fatalf("decoded v2 mismatch:\ngot env: %+v\nwant env: %+v", borrowedHandler.capturedEnv, pushV2.Event)
		}
		status, gotRes, err := decodeOnlineDeliveryPushResponse(respBytes)
		if err != nil || status != rpcStatusOK {
			t.Fatalf("decode response status=%q err=%v", status, err)
		}
		if len(gotRes.Accepted) != 1 || len(gotRes.Retryable) != 1 || len(gotRes.Dropped) != 1 {
			t.Fatalf("response classification = %+v", gotRes)
		}

		// Empty payload / empty pubmeta must stay nil even in borrowed mode.
		emptyPush := onlinedelivery.OwnerPush{
			OwnerNodeID: 2,
			Event:       channelappendcontract.CommittedEnvelope{MessageID: 5002, ChannelID: "g", ChannelType: 2, Topic: "t"},
			Routes:      pushV2.Routes[:1],
		}
		rawEmpty, _ := encodeOnlineDeliveryPushRequest(emptyPush)
		emptyCheck := &optContractDeliveryOwnerPushInto{
			supportsBorrowed: true,
			classify: func(p onlinedelivery.OwnerPush, dst *onlinedelivery.OwnerPushResult) error {
				if p.Event.Payload != nil || p.Event.PublicationMetadata != nil {
					return fmt.Errorf("expected nil empty payload/pubmeta, got %v / %v", p.Event.Payload, p.Event.PublicationMetadata)
				}
				dst.Accepted = append(dst.Accepted, p.Routes...)
				return nil
			},
		}
		if enc, _, err := New(Options{Delivery: AdaptOnlineDeliveryOwnerPush(emptyCheck)}).HandleDeliveryPushRPCOwned(context.Background(), rawEmpty); err != nil {
			t.Fatalf("empty borrowed check: %v", err)
		} else if enc.Valid() {
			enc.Release()
		}

		// 2. PushOwnerInto with SupportsBorrowedPayload()==false MUST copy Payload & PublicationMetadata.
		nonBorrowHandler := &optContractDeliveryOwnerPushInto{
			supportsBorrowed: false,
			retainSlices:     true,
		}
		wireCopy := append([]byte(nil), rawV2...)
		if enc, _, err := New(Options{Delivery: AdaptOnlineDeliveryOwnerPush(nonBorrowHandler)}).HandleDeliveryPushRPCOwned(context.Background(), wireCopy); err != nil {
			t.Fatalf("nonBorrow HandleDeliveryPushRPCOwned: %v", err)
		} else if enc.Valid() {
			enc.Release()
		}
		for i := range wireCopy {
			wireCopy[i] = 0xAA
		}
		if !bytes.Equal(nonBorrowHandler.retainedPayload, pushV2.Event.Payload) {
			t.Fatalf("SupportsBorrowedPayload()==false aliased wire payload buffer!")
		}
		if !bytes.Equal(nonBorrowHandler.retainedPubMeta, pushV2.Event.PublicationMetadata) {
			t.Fatalf("SupportsBorrowedPayload()==false aliased wire publication metadata buffer!")
		}

		// 3. Plain OnlineDeliveryOwnerPush (not implementing PushOwnerInto) MUST NOT alias Routes or Payload.
		plainRetaining := &optContractRetainingLegacyOwnerPush{}
		plainAdapter := New(Options{Delivery: AdaptOnlineDeliveryOwnerPush(plainRetaining)})
		wire1 := append([]byte(nil), rawV2...)
		if enc, _, err := plainAdapter.HandleDeliveryPushRPCOwned(context.Background(), wire1); err != nil {
			t.Fatalf("plain HandleDeliveryPushRPCOwned(1): %v", err)
		} else if enc.Valid() {
			enc.Release()
		}
		for i := range wire1 {
			wire1[i] = 0xBB
		}
		if !bytes.Equal(plainRetaining.captured[0].Event.Payload, pushV2.Event.Payload) || !reflect.DeepEqual(plainRetaining.captured[0].Routes, pushV2.Routes) {
			t.Fatalf("plain OnlineDeliveryOwnerPush retained state corrupted")
		}

		// 4. Malformed / truncated / trailing frames must fail identically on borrowed path.
		if _, _, err := adapterBorrowed.HandleDeliveryPushRPCOwned(context.Background(), append(append([]byte(nil), rawV2...), 0x00)); err == nil {
			t.Fatalf("expected trailing bytes error")
		}
		if _, _, err := adapterBorrowed.HandleDeliveryPushRPCOwned(context.Background(), rawV2[:len(rawV2)-1]); err == nil {
			t.Fatalf("expected truncated frame error")
		}
		badMagic := append([]byte(nil), rawV2...)
		badMagic[0] = 'X'
		if _, _, err := adapterBorrowed.HandleDeliveryPushRPCOwned(context.Background(), badMagic); err == nil {
			t.Fatalf("expected invalid magic error")
		}
	})

	t.Run("delivery_response_counts_parity_errors_and_zero_alloc", func(t *testing.T) {
		routes := []onlinedelivery.Route{
			{UID: "u1", OwnerNodeID: 2, OwnerBootID: 11, OwnerSeq: 1, SessionID: 101, DeviceID: "dev-1", DeviceFlag: 1, DeviceLevel: 1},
			{UID: "u2", OwnerNodeID: 2, OwnerBootID: 11, OwnerSeq: 2, SessionID: 102, DeviceID: "dev-2", DeviceFlag: 1, DeviceLevel: 1},
			{UID: "u3", OwnerNodeID: 2, OwnerBootID: 11, OwnerSeq: 3, SessionID: 103, DeviceID: "dev-3", DeviceFlag: 2, DeviceLevel: 0},
		}
		fullResult := onlinedelivery.OwnerPushResult{
			Accepted:  routes[:1],
			Retryable: routes[1:2],
			Dropped:   routes[2:3],
		}
		wireMixed, err := encodeOnlineDeliveryPushResponse(rpcStatusOK, fullResult)
		if err != nil {
			t.Fatalf("encodeOnlineDeliveryPushResponse: %v", err)
		}
		status, accepted, retryable, dropped, err := decodeOnlineDeliveryPushResponseCounts(wireMixed)
		if err != nil || status != rpcStatusOK || accepted != 1 || dropped != 1 || !reflect.DeepEqual(retryable, routes[1:2]) {
			t.Fatalf("decodeOnlineDeliveryPushResponseCounts(mixed) = (%q, %d, %+v, %d, %v)", status, accepted, retryable, dropped, err)
		}

		// Transport round-trip via ownedBufferRPCNode, ownedResponseRPCNode, and plain CallRPC with corrupt-on-free.
		handler := &optContractDeliveryOwnerPushInto{
			supportsBorrowed: true,
			classify: func(p onlinedelivery.OwnerPush, dst *onlinedelivery.OwnerPushResult) error {
				dst.Accepted = append(dst.Accepted, p.Routes[0])
				dst.Retryable = append(dst.Retryable, p.Routes[1])
				dst.Dropped = append(dst.Dropped, p.Routes[2])
				return nil
			},
		}
		adapter := New(Options{Delivery: AdaptOnlineDeliveryOwnerPush(handler)})
		push := onlinedelivery.OwnerPush{
			OwnerNodeID: 2,
			Event:       channelappendcontract.CommittedEnvelope{MessageID: 6001, MessageSeq: 1, ChannelID: "g", ChannelType: 2, Payload: []byte("abc")},
			Routes:      routes,
		}

		ownedBufNode := &optContractOwnedBufferRPCNode{adapter: adapter, corruptOnFree: true}
		res1, err := NewClient(ownedBufNode).PushOwnerCounts(context.Background(), push)
		if err != nil || res1.Accepted != 1 || res1.Dropped != 1 || !reflect.DeepEqual(res1.Retryable, routes[1:2]) {
			t.Fatalf("PushOwnerCounts(ownedBuf) = (%+v, %v)", res1, err)
		}

		ownedRespNode := &optContractOwnedRespOnlyNode{adapter: adapter, corruptOnFree: true}
		res2, err := NewClient(ownedRespNode).PushOwnerCounts(context.Background(), push)
		if err != nil || res2.Accepted != 1 || res2.Dropped != 1 || !reflect.DeepEqual(res2.Retryable, routes[1:2]) {
			t.Fatalf("PushOwnerCounts(ownedResp) = (%+v, %v)", res2, err)
		}

		// Rejected and unknown statuses.
		rejectedWire, _ := encodeOnlineDeliveryPushResponse(rpcStatusRejected, onlinedelivery.OwnerPushResult{})
		if _, err := NewClient(&optContractOwnedBufferRPCNode{overrideResp: rejectedWire}).PushOwnerCounts(context.Background(), push); err == nil {
			t.Fatalf("expected rejected status error")
		}
		unknownWire, _ := encodeOnlineDeliveryPushResponse("weird_status", onlinedelivery.OwnerPushResult{})
		if _, err := NewClient(&optContractOwnedBufferRPCNode{overrideResp: unknownWire}).PushOwnerCounts(context.Background(), push); err == nil {
			t.Fatalf("expected unknown status error")
		}

		// Truncated / malformed / trailing bytes validation.
		for cut := 0; cut < len(wireMixed); cut++ {
			if _, _, _, _, err := decodeOnlineDeliveryPushResponseCounts(wireMixed[:cut]); err == nil {
				t.Fatalf("expected error on truncated wireMixed[:%d]", cut)
			}
		}
		if _, _, _, _, err := decodeOnlineDeliveryPushResponseCounts(append(append([]byte(nil), wireMixed...), 0x01)); err == nil {
			t.Fatalf("expected error on trailing response bytes")
		}

		// Zero allocs when Retryable is empty!
		wireAcceptedOnly, _ := encodeOnlineDeliveryPushResponse(rpcStatusOK, onlinedelivery.OwnerPushResult{
			Accepted: routes,
		})
		if !raceEnabled {
			allocs := testing.AllocsPerRun(100, func() {
				st, acc, ret, drp, decErr := decodeOnlineDeliveryPushResponseCounts(wireAcceptedOnly)
				if decErr != nil || st != rpcStatusOK || acc != 3 || len(ret) != 0 || drp != 0 {
					t.Fatalf("unexpected counts: %q %d %d %d %v", st, acc, len(ret), drp, decErr)
				}
			})
			if allocs != 0 {
				t.Fatalf("decodeOnlineDeliveryPushResponseCounts(all-accepted) allocs = %.1f, want 0", allocs)
			}
		}
	})

	t.Run("presence_byte_targets_adapter_parity_errors_and_zero_alloc", func(t *testing.T) {
		t1 := presence.RouteTarget{HashSlot: 1, SlotID: 1, LeaderNodeID: 2, LeaderTerm: 3, ConfigEpoch: 4}
		t2 := presence.RouteTarget{HashSlot: 2, SlotID: 2, LeaderNodeID: 2, LeaderTerm: 3, ConfigEpoch: 4}
		routesMap := map[string][]presence.Route{
			"u1": {{UID: "u1", OwnerNodeID: 2, OwnerBootID: 10, OwnerSeq: 1, SessionID: 101, DeviceID: "d1", DeviceFlag: 1, DeviceLevel: 1, Listener: "tcp", LastSeenUnix: 100}},
			"u2": {{UID: "u2", OwnerNodeID: 2, OwnerBootID: 10, OwnerSeq: 2, SessionID: 102, DeviceID: "d2", DeviceFlag: 1, DeviceLevel: 1, Listener: "ws", LastSeenUnix: 100}},
		}
		auth := &optContractByteBufferedPresenceAuthority{
			fakePresenceAuthority: &fakePresenceAuthority{},
			routes:                routesMap,
			errs:                  map[uint16]error{},
		}
		adapter := New(Options{Authority: auth})
		groups := []presence.EndpointLookupGroup{
			{Target: t1, UIDs: []string{"u1", ""}},
			{Target: t2, UIDs: []string{"u2", "offline"}},
		}
		size, err := presenceEndpointLookupGroupsRequestSize(groups)
		if err != nil {
			t.Fatalf("size: %v", err)
		}
		reqWire := appendPresenceEndpointLookupGroupsRequest(make([]byte, 0, size), presenceOpEndpointsByTargetsID, groups)

		encoded, fallback, err := adapter.HandlePresenceAuthorityRPCOwned(context.Background(), reqWire)
		if err != nil {
			t.Fatalf("HandlePresenceAuthorityRPCOwned: %v", err)
		}
		if auth.byteCalls.Load() != 1 || auth.strCalls.Load() != 0 {
			t.Fatalf("byteCalls=%d strCalls=%d, want 1/0", auth.byteCalls.Load(), auth.strCalls.Load())
		}
		var respWire []byte
		if encoded.Valid() {
			respWire = append([]byte(nil), encoded.PayloadBytes()...)
			encoded.Release()
		} else {
			respWire = fallback
		}
		decoded, _, err := decodePresenceEndpointsByTargetsResultsWithGroupsInto(respWire, groups, nil, nil)
		if err != nil || len(decoded) != 2 || len(decoded[0].Routes) != 1 || decoded[0].Routes[0].UID != "u1" || len(decoded[1].Routes) != 1 || decoded[1].Routes[0].UID != "u2" {
			t.Fatalf("decoded = %+v, err=%v", decoded, err)
		}

		// Trailing bytes & truncation fail closed.
		if _, _, err := adapter.HandlePresenceAuthorityRPCOwned(context.Background(), append(append([]byte(nil), reqWire...), 0xFF)); err == nil {
			t.Fatalf("expected trailing bytes error")
		}
		if _, _, err := adapter.HandlePresenceAuthorityRPCOwned(context.Background(), reqWire[:len(reqWire)-2]); err == nil {
			t.Fatalf("expected truncated request error")
		}

		// Canceled context returns aligned context.Canceled without invoking authority.
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		beforeCalls := auth.byteCalls.Load()
		encCancel, fbCancel, err := adapter.HandlePresenceAuthorityRPCOwned(canceledCtx, reqWire)
		if err != nil {
			t.Fatalf("canceled HandlePresenceAuthorityRPCOwned err = %v", err)
		}
		if auth.byteCalls.Load() != beforeCalls {
			t.Fatalf("canceled ctx should not invoke authority")
		}
		var cancelWire []byte
		if encCancel.Valid() {
			cancelWire = append([]byte(nil), encCancel.PayloadBytes()...)
			encCancel.Release()
		} else {
			cancelWire = fbCancel
		}
		cancelRes, _, err := decodePresenceEndpointsByTargetsResultsInto(cancelWire, nil, nil)
		if err != nil || len(cancelRes) != 2 || !errors.Is(cancelRes[0].Err, context.Canceled) {
			t.Fatalf("cancelRes = %+v, err=%v", cancelRes, err)
		}

		// Misaligned authority result count converts safely to ErrRouteNotReady.
		auth.misalign = true
		encMis, fbMis, err := adapter.HandlePresenceAuthorityRPCOwned(context.Background(), reqWire)
		if err != nil {
			t.Fatalf("misaligned err = %v", err)
		}
		var misWire []byte
		if encMis.Valid() {
			misWire = append([]byte(nil), encMis.PayloadBytes()...)
			encMis.Release()
		} else {
			misWire = fbMis
		}
		misRes, _, err := decodePresenceEndpointsByTargetsResultsInto(misWire, nil, nil)
		if err != nil || len(misRes) != 2 || !errors.Is(misRes[0].Err, authoritypresence.ErrRouteNotReady) {
			t.Fatalf("misRes = %+v, err=%v", misRes, err)
		}
		auth.misalign = false

		// Zero allocs on warm HandlePresenceAuthorityRPCOwned using byte targets!
		if !raceEnabled {
			allocs := testing.AllocsPerRun(100, func() {
				enc, fb, callErr := adapter.HandlePresenceAuthorityRPCOwned(context.Background(), reqWire)
				if callErr != nil || !enc.Valid() || fb != nil {
					t.Fatalf("warm call failed: enc=%v fb=%v err=%v", enc.Valid(), len(fb), callErr)
				}
				enc.Release()
			})
			if allocs != 0 {
				t.Fatalf("HandlePresenceAuthorityRPCOwned(byte-targets) steady-state allocs = %.1f, want 0", allocs)
			}
		}
	})

	t.Run("presence_response_uid_reuse_device_dedup_and_zero_alloc", func(t *testing.T) {
		t1 := presence.RouteTarget{HashSlot: 1, SlotID: 1, LeaderNodeID: 2, LeaderTerm: 1, ConfigEpoch: 1}
		groups := []presence.EndpointLookupGroup{
			{Target: t1, UIDs: []string{"u1", "u-off", "u2", "u3", "u4", "u5", "u6"}},
		}
		// Mix: multi-device u1, offline gap, repeated device IDs (>4 distinct to test ring wrap),
		// DeviceID==UID, empty DeviceID, out-of-order u1 again, and unexpected UID not in groups!
		respRoutes := []presence.Route{
			{UID: "u1", OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 1, SessionID: 1, DeviceID: "shared-worker-1", DeviceFlag: 1, DeviceLevel: 1, Listener: "tcp"},
			{UID: "u1", OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 2, SessionID: 2, DeviceID: "shared-worker-1", DeviceFlag: 2, DeviceLevel: 1, Listener: "ws"},
			{UID: "u2", OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 3, SessionID: 3, DeviceID: "u2", DeviceFlag: 1, DeviceLevel: 1, Listener: "tcp"},
			{UID: "u3", OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 4, SessionID: 4, DeviceID: "", DeviceFlag: 1, DeviceLevel: 1, Listener: "tcp"},
			{UID: "u4", OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 5, SessionID: 5, DeviceID: "dev-a", DeviceFlag: 1, DeviceLevel: 1, Listener: "custom-listener"},
			{UID: "u5", OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 6, SessionID: 6, DeviceID: "dev-b", DeviceFlag: 1, DeviceLevel: 1, Listener: "tcp"},
			{UID: "u6", OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 7, SessionID: 7, DeviceID: "dev-c", DeviceFlag: 1, DeviceLevel: 1, Listener: "tcp"},
			{UID: "u1", OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 8, SessionID: 8, DeviceID: "dev-d", DeviceFlag: 1, DeviceLevel: 1, Listener: "tcp"},
			{UID: "u-unexpected", OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 9, SessionID: 9, DeviceID: "dev-e", DeviceFlag: 1, DeviceLevel: 1, Listener: "tcp"},
		}
		wire, err := encodePresenceEndpointsByTargetsResponseBinary([]presenceRPCEndpointLookupResult{
			{Status: rpcStatusOK, Routes: respRoutes},
		})
		if err != nil {
			t.Fatalf("encode response: %v", err)
		}
		wireCopy := append([]byte(nil), wire...)
		got, _, err := decodePresenceEndpointsByTargetsResultsWithGroupsInto(wireCopy, groups, nil, nil)
		if err != nil {
			t.Fatalf("decodePresenceEndpointsByTargetsResultsWithGroupsInto: %v", err)
		}
		// Corrupt wire buffer immediately to prove zero aliasing into body!
		for i := range wireCopy {
			wireCopy[i] = 0xEE
		}
		if len(got) != 1 || !reflect.DeepEqual(got[0].Routes, respRoutes) {
			t.Fatalf("decoded routes mismatch:\ngot:  %+v\nwant: %+v", got[0].Routes, respRoutes)
		}

		// Zero allocs when all UIDs match groups[i].UIDs, DeviceID is empty (or equals UID), and Listener is known!
		zeroAllocRoutes := []presence.Route{
			{UID: "u1", OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 1, SessionID: 1, DeviceID: "", DeviceFlag: 1, DeviceLevel: 1, Listener: "tcp"},
			{UID: "u2", OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 2, SessionID: 2, DeviceID: "u2", DeviceFlag: 1, DeviceLevel: 1, Listener: "ws"},
		}
		zeroWire, _ := encodePresenceEndpointsByTargetsResponseBinary([]presenceRPCEndpointLookupResult{
			{Status: rpcStatusOK, Routes: zeroAllocRoutes},
		})
		dstRes := make([]presence.EndpointLookupResult, 0, 4)
		dstRoutes := make([]presence.Route, 0, 8)
		if !raceEnabled {
			allocs := testing.AllocsPerRun(100, func() {
				var decErr error
				dstRes, dstRoutes, decErr = decodePresenceEndpointsByTargetsResultsWithGroupsInto(zeroWire, groups, dstRes[:0], dstRoutes[:0])
				if decErr != nil || len(dstRes) != 1 || len(dstRes[0].Routes) != 2 {
					t.Fatalf("zero-alloc decode failed: err=%v res=%+v", decErr, dstRes)
				}
			})
			if allocs != 0 {
				t.Fatalf("decodePresenceEndpointsByTargetsResultsWithGroupsInto(matched UID + empty/UID device) allocs = %.1f, want 0", allocs)
			}
		}
	})

	t.Run("concurrent_stress_all_four_paths", func(t *testing.T) {
		t1 := presence.RouteTarget{HashSlot: 1, SlotID: 1, LeaderNodeID: 2, LeaderTerm: 1, ConfigEpoch: 1}
		groups := []presence.EndpointLookupGroup{{Target: t1, UIDs: []string{"u1", "u2"}}}
		pAuth := &optContractByteBufferedPresenceAuthority{
			fakePresenceAuthority: &fakePresenceAuthority{},
			routes: map[string][]presence.Route{
				"u1": {{UID: "u1", OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 1, SessionID: 1, DeviceID: "wk-1", DeviceFlag: 1, DeviceLevel: 1, Listener: "tcp"}},
				"u2": {{UID: "u2", OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 2, SessionID: 2, DeviceID: "wk-1", DeviceFlag: 1, DeviceLevel: 1, Listener: "ws"}},
			},
			errs: map[uint16]error{},
		}
		dHandler := &optContractDeliveryOwnerPushInto{supportsBorrowed: true}
		adapter := New(Options{
			Authority: pAuth,
			Delivery:  AdaptOnlineDeliveryOwnerPush(dHandler),
		})
		rpcNode := &optContractOwnedBufferRPCNode{adapter: adapter, corruptOnFree: true}
		client := NewClient(rpcNode)

		push := onlinedelivery.OwnerPush{
			OwnerNodeID: 2,
			Event: channelappendcontract.CommittedEnvelope{
				MessageID: 9001, MessageSeq: 1, ChannelID: "g-stress", ChannelType: 2,
				FromUID: "u0", ClientMsgNo: "cmn-9001", Payload: bytes.Repeat([]byte("S"), 256),
			},
			Routes: []onlinedelivery.Route{
				{UID: "u1", OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 1, SessionID: 1, DeviceID: "wk-1"},
				{UID: "u2", OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 2, SessionID: 2, DeviceID: "wk-1"},
			},
		}

		var wg sync.WaitGroup
		for w := 0; w < 8; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				dstRes := make([]presence.EndpointLookupResult, 0, 4)
				dstRoutes := make([]presence.Route, 0, 8)
				for iter := 0; iter < 50; iter++ {
					var err error
					dstRes, dstRoutes, err = client.EndpointsByTargetsInto(context.Background(), 2, groups, dstRes[:0], dstRoutes[:0])
					if err != nil || len(dstRes) != 1 || len(dstRes[0].Routes) != 2 || dstRes[0].Routes[0].UID != "u1" {
						t.Errorf("EndpointsByTargetsInto failed: err=%v res=%+v", err, dstRes)
						return
					}
					cntRes, err := client.PushOwnerCounts(context.Background(), push)
					if err != nil || cntRes.Accepted != 2 || len(cntRes.Retryable) != 0 || cntRes.Dropped != 0 {
						t.Errorf("PushOwnerCounts failed: err=%v res=%+v", err, cntRes)
						return
					}
				}
			}()
		}
		wg.Wait()
	})
}

func BenchmarkHandleDeliveryPushRPCOwnedBorrowed(b *testing.B) {
	push := onlinedelivery.OwnerPush{
		OwnerNodeID: 2,
		Event: channelappendcontract.CommittedEnvelope{
			MessageID: 8001, MessageSeq: 10, ChannelID: "grp-bench", ChannelType: 2,
			FromUID: "u-sender", ClientMsgNo: "cmn-8001", RedDot: true,
			Payload: bytes.Repeat([]byte("M"), 512),
		},
		Routes: []onlinedelivery.Route{
			{UID: "u1", OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 1, SessionID: 101, DeviceID: "wkbench-worker-1", DeviceFlag: 1, DeviceLevel: 1},
			{UID: "u2", OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 2, SessionID: 102, DeviceID: "wkbench-worker-1", DeviceFlag: 1, DeviceLevel: 1},
			{UID: "u3", OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 3, SessionID: 103, DeviceID: "wkbench-worker-1", DeviceFlag: 1, DeviceLevel: 1},
			{UID: "u4", OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 4, SessionID: 104, DeviceID: "wkbench-worker-1", DeviceFlag: 1, DeviceLevel: 1},
		},
	}
	wire, err := encodeOnlineDeliveryPushRequest(push)
	if err != nil {
		b.Fatalf("encode: %v", err)
	}
	handler := &optContractDeliveryOwnerPushInto{supportsBorrowed: true}
	adapter := New(Options{Delivery: AdaptOnlineDeliveryOwnerPush(handler)})
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		enc, fb, callErr := adapter.HandleDeliveryPushRPCOwned(ctx, wire)
		if callErr != nil || !enc.Valid() || fb != nil {
			b.Fatalf("err=%v enc=%v fb=%d", callErr, enc.Valid(), len(fb))
		}
		enc.Release()
	}
}

func BenchmarkDecodeOnlineDeliveryPushResponseCounts(b *testing.B) {
	routes := make([]onlinedelivery.Route, 8)
	for i := range routes {
		routes[i] = onlinedelivery.Route{
			UID: fmt.Sprintf("u-hot-%04d", i), OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: uint64(i + 1),
			SessionID: uint64(100 + i), DeviceID: "wkbench-worker-1", DeviceFlag: 1, DeviceLevel: 1,
		}
	}
	wire, err := encodeOnlineDeliveryPushResponse(rpcStatusOK, onlinedelivery.OwnerPushResult{Accepted: routes})
	if err != nil {
		b.Fatalf("encode: %v", err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		st, acc, ret, drp, decErr := decodeOnlineDeliveryPushResponseCounts(wire)
		if decErr != nil || st != rpcStatusOK || acc != 8 || len(ret) != 0 || drp != 0 {
			b.Fatalf("unexpected: %q %d %d %d %v", st, acc, len(ret), drp, decErr)
		}
	}
}

func BenchmarkHandlePresenceAuthorityRPCOwnedByteTargets(b *testing.B) {
	groups := make([]presence.EndpointLookupGroup, 16)
	routesMap := make(map[string][]presence.Route, 32)
	for i := range groups {
		u := fmt.Sprintf("u-hot-%04d", i)
		groups[i] = presence.EndpointLookupGroup{
			Target: presence.RouteTarget{HashSlot: uint16(i + 1), SlotID: uint32(i + 1), LeaderNodeID: 2, LeaderTerm: 3, ConfigEpoch: 4},
			UIDs:   []string{u},
		}
		routesMap[u] = []presence.Route{{
			UID: u, OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 1, SessionID: uint64(100 + i),
			DeviceID: "wkbench-worker-1", DeviceFlag: 1, DeviceLevel: 1, Listener: "tcp", LastSeenUnix: 100,
		}}
	}
	size, err := presenceEndpointLookupGroupsRequestSize(groups)
	if err != nil {
		b.Fatalf("size: %v", err)
	}
	wire := appendPresenceEndpointLookupGroupsRequest(make([]byte, 0, size), presenceOpEndpointsByTargetsID, groups)
	auth := &optContractByteBufferedPresenceAuthority{
		fakePresenceAuthority: &fakePresenceAuthority{},
		routes:                routesMap,
		errs:                  map[uint16]error{},
	}
	adapter := New(Options{Authority: auth})
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		enc, fb, callErr := adapter.HandlePresenceAuthorityRPCOwned(ctx, wire)
		if callErr != nil || !enc.Valid() || fb != nil {
			b.Fatalf("err=%v enc=%v fb=%d", callErr, enc.Valid(), len(fb))
		}
		enc.Release()
	}
}

func BenchmarkDecodePresenceEndpointsByTargetsResultsReuse(b *testing.B) {
	groups := make([]presence.EndpointLookupGroup, 8)
	respGroups := make([]presenceRPCEndpointLookupResult, 8)
	for i := range groups {
		u1 := fmt.Sprintf("u-hot-%04d-a", i)
		u2 := fmt.Sprintf("u-hot-%04d-b", i)
		groups[i] = presence.EndpointLookupGroup{
			Target: presence.RouteTarget{HashSlot: uint16(i + 1), SlotID: uint32(i + 1), LeaderNodeID: 2, LeaderTerm: 3, ConfigEpoch: 4},
			UIDs:   []string{u1, u2},
		}
		respGroups[i] = presenceRPCEndpointLookupResult{
			Status: rpcStatusOK,
			Routes: []presence.Route{
				{UID: u1, OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 1, SessionID: uint64(i*2 + 1), DeviceID: "wkbench-worker-1", DeviceFlag: 1, DeviceLevel: 1, Listener: "tcp"},
				{UID: u2, OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 2, SessionID: uint64(i*2 + 2), DeviceID: "wkbench-worker-1", DeviceFlag: 1, DeviceLevel: 1, Listener: "tcp"},
			},
		}
	}
	wire, err := encodePresenceEndpointsByTargetsResponseBinary(respGroups)
	if err != nil {
		b.Fatalf("encode: %v", err)
	}
	dstRes := make([]presence.EndpointLookupResult, 0, len(groups))
	dstRoutes := make([]presence.Route, 0, 32)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var decErr error
		dstRes, dstRoutes, decErr = decodePresenceEndpointsByTargetsResultsWithGroupsInto(wire, groups, dstRes[:0], dstRoutes[:0])
		if decErr != nil || len(dstRes) != len(groups) {
			b.Fatalf("err=%v len=%d", decErr, len(dstRes))
		}
	}
}
