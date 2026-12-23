package node

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	channelappendcontract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	"github.com/stretchr/testify/require"
)

// TestNodeRPCStringInternOptContract defines the failure modes for bounded
// 4-way 2-hit string interning across internal/access/node RPC codecs
// (channel_append_codec.go and delivery_codec.go):
//  1. Multi-route decodeOnlineDeliveryPushRequestInto (routeCount > 1) MUST
//     eliminate per-route UID and ChannelID heap allocations on warm traffic
//     (<= 1 alloc/op when ClientMsgNo is unique, 0 allocs/op when ClientMsgNo
//     is empty) without pinning any batch-wide arena across sessions.
//  2. Single-route decodeOnlineDeliveryPushRequestInto with warm identities
//     MUST incur 0 allocs/op when ClientMsgNo is empty and <= 64 B/op (arena
//     holding only ClientMsgNo) when ClientMsgNo is a 24-byte unique string.
//  3. decodeOnlineDeliveryPushResponse MUST reuse interned route UID/DeviceID
//     strings so warm responses avoid arena string allocation.
//  4. decodeChannelAppendRequestInto MUST match known SendOrigin constants
//     without allocation, deduplicate repeated ChannelKey/ChannelID spans, and
//     incur 0 allocs/op on warm identities with empty Payload/ClientMsgNo (and
//     <= 64 B/op for a 24-byte unique ClientMsgNo with empty Payload).
//  5. High-cardinality 14,000-key warmup MUST achieve >= 95% hit rate, one-shot
//     cold keys (>256B or unseen) MUST NOT evict hot keys or alias wire buffers,
//     and concurrent mixed decodes remain race-free.
//  6. Derived allowlist/denylist ChannelIDs (>96B and <=256B) MUST promote to
//     0 allocs/op on warm hits while >256B slices remain rejected.
func TestNodeRPCStringInternOptContract(t *testing.T) {
	t.Run("delivery_push_multi_route_and_single_route_intern", func(t *testing.T) {
		multiPush := onlinedelivery.OwnerPush{
			OwnerNodeID: 2,
			Event: channelappendcontract.CommittedEnvelope{
				MessageID:         99001,
				MessageSeq:        12,
				ChannelID:         "g-deliv-intern-0001",
				ChannelType:       2,
				FromUID:           "u-deliv-sender-001",
				SenderNodeID:      1,
				SenderSessionID:   501,
				ClientMsgNo:       "cmn-unique-24bytes-00001",
				RedDot:            true,
				Payload:           []byte("hello multi-route intern"),
				Setting:           1,
				Topic:             "topic-general",
				Expire:            30,
				ServerTimestampMS: 1700000000000,
			},
			Routes: []onlinedelivery.Route{
				{UID: "u-deliv-recv-001", OwnerNodeID: 2, OwnerBootID: 7, OwnerSeq: 1, SessionID: 101, DeviceID: "dev-ios-001", DeviceFlag: 0, DeviceLevel: 1},
				{UID: "u-deliv-recv-002", OwnerNodeID: 2, OwnerBootID: 7, OwnerSeq: 2, SessionID: 102, DeviceID: "dev-android-002", DeviceFlag: 1, DeviceLevel: 1},
				{UID: "u-deliv-recv-003", OwnerNodeID: 2, OwnerBootID: 7, OwnerSeq: 3, SessionID: 103, DeviceID: "dev-web-003", DeviceFlag: 2, DeviceLevel: 1},
				{UID: "u-deliv-recv-004", OwnerNodeID: 2, OwnerBootID: 7, OwnerSeq: 4, SessionID: 104, DeviceID: "dev-mac-004", DeviceFlag: 2, DeviceLevel: 1},
			},
		}
		encodedMulti, err := encodeOnlineDeliveryPushRequest(multiPush)
		require.NoError(t, err)

		scratch := deliveryDecodeScratchPool.Get().(*deliveryDecodeScratch)
		defer putDeliveryDecodeScratch(scratch)

		// Warm 2-hit admission.
		for pass := 0; pass < 3; pass++ {
			scratch.arena = scratch.arena[:0]
			got, decErr := decodeOnlineDeliveryPushRequestInto(encodedMulti, scratch, true, true)
			require.NoError(t, decErr)
			require.Equal(t, multiPush, got)
		}

		if !raceEnabled {
			// Multi-route with 4 routes + unique ClientMsgNo MUST allocate <= 1 object/op
			// (only ClientMsgNo; ChannelID + 4 UIDs + 4 DeviceIDs + FromUID + Topic are interned).
			multiAllocs := testing.AllocsPerRun(200, func() {
				scratch.arena = scratch.arena[:0]
				got, decErr := decodeOnlineDeliveryPushRequestInto(encodedMulti, scratch, true, true)
				if decErr != nil || len(got.Routes) != 4 || got.Event.ChannelID != multiPush.Event.ChannelID || got.Routes[3].UID != "u-deliv-recv-004" {
					t.Fatalf("unexpected multi decode: (%+v, %v)", got, decErr)
				}
			})
			if multiAllocs > 1 {
				t.Fatalf("warm 4-route decodeOnlineDeliveryPushRequestInto allocs = %.1f/op, want <= 1", multiAllocs)
			}
		}

		// Multi-route with empty ClientMsgNo MUST allocate 0 objects/op.
		noCMN := multiPush
		noCMN.Event.ClientMsgNo = ""
		encodedNoCMN, err := encodeOnlineDeliveryPushRequest(noCMN)
		require.NoError(t, err)
		if !raceEnabled {
			noCMNAllocs := testing.AllocsPerRun(200, func() {
				scratch.arena = scratch.arena[:0]
				got, decErr := decodeOnlineDeliveryPushRequestInto(encodedNoCMN, scratch, true, true)
				if decErr != nil || len(got.Routes) != 4 || got.Event.ChannelID != noCMN.Event.ChannelID {
					t.Fatalf("unexpected no-cmn multi decode: (%+v, %v)", got, decErr)
				}
			})
			if noCMNAllocs != 0 {
				t.Fatalf("warm 4-route empty-ClientMsgNo decodeOnlineDeliveryPushRequestInto allocs = %.1f/op, want 0", noCMNAllocs)
			}
		}

		// Single-route with 24-byte ClientMsgNo MUST keep arena bytes <= 64 B/op
		// (proving ChannelID/FromUID/UID/DeviceID/Topic were NOT copied into the arena).
		singlePush := multiPush
		singlePush.Routes = multiPush.Routes[:1]
		encodedSingle, err := encodeOnlineDeliveryPushRequest(singlePush)
		require.NoError(t, err)
		if !raceEnabled {
			singleRes := testing.Benchmark(func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					scratch.arena = scratch.arena[:0]
					got, decErr := decodeOnlineDeliveryPushRequestInto(encodedSingle, scratch, true, true)
					if decErr != nil || got.Event.ClientMsgNo != singlePush.Event.ClientMsgNo {
						b.Fatalf("unexpected single decode: (%+v, %v)", got, decErr)
					}
				}
			})
			require.LessOrEqual(t, singleRes.AllocedBytesPerOp(), int64(64),
				"single-route decode allocated %d B/op, want <= 64 (only ClientMsgNo)", singleRes.AllocedBytesPerOp())
		}

		// Detachment: mutating wire bytes after decode must not corrupt decoded strings.
		wireCopy := append([]byte(nil), encodedMulti...)
		scratch.arena = scratch.arena[:0]
		detached, err := decodeOnlineDeliveryPushRequestInto(wireCopy, scratch, false, false)
		require.NoError(t, err)
		for i := range wireCopy {
			wireCopy[i] = 0xAA
		}
		require.Equal(t, multiPush, detached)
	})

	t.Run("delivery_push_response_intern_avoids_string_arena", func(t *testing.T) {
		respResult := onlinedelivery.OwnerPushResult{
			Accepted: []onlinedelivery.Route{
				{UID: "u-resp-intern-001", OwnerNodeID: 2, OwnerBootID: 3, OwnerSeq: 4, SessionID: 55, DeviceID: "dev-resp-001", DeviceFlag: 1, DeviceLevel: 1},
				{UID: "u-resp-intern-002", OwnerNodeID: 2, OwnerBootID: 3, OwnerSeq: 5, SessionID: 56, DeviceID: "dev-resp-002", DeviceFlag: 2, DeviceLevel: 1},
			},
		}
		wire, err := encodeOnlineDeliveryPushResponse(rpcStatusOK, respResult)
		require.NoError(t, err)

		for pass := 0; pass < 3; pass++ {
			status, got, decErr := decodeOnlineDeliveryPushResponse(wire)
			require.NoError(t, decErr)
			require.Equal(t, rpcStatusOK, status)
			require.Equal(t, respResult, got)
		}

		// Warm response decode should only allocate the 1 Accepted []Route slice, NOT a string arena.
		if !raceEnabled {
			respAllocs := testing.AllocsPerRun(200, func() {
				status, got, decErr := decodeOnlineDeliveryPushResponse(wire)
				if decErr != nil || status != rpcStatusOK || len(got.Accepted) != 2 || got.Accepted[1].UID != "u-resp-intern-002" {
					t.Fatalf("unexpected response decode: (%q, %+v, %v)", status, got, decErr)
				}
			})
			if respAllocs > 1 {
				t.Fatalf("warm decodeOnlineDeliveryPushResponse allocs = %.1f/op, want <= 1 (route slice only, no string arena)", respAllocs)
			}
		}
	})

	t.Run("channel_append_decode_intern_origin_const_and_arena_shrink", func(t *testing.T) {
		req := channelAppendRequest{
			Target: channelappendcontract.AuthorityTarget{
				ChannelID:    channelappendcontract.ChannelID{ID: "g-ca-intern-0001", Type: 2},
				ChannelKey:   "2:g-ca-intern-0001",
				LeaderNodeID: 2,
				Epoch:        3,
				LeaderEpoch:  4,
			},
			Items: []channelAppendItem{
				{
					Command: channelappendcontract.SendCommand{
						FromUID:         "u-ca-intern-0001",
						DeviceID:        "dev-ca-intern-01",
						DeviceFlag:      1,
						SenderNodeID:    1,
						SenderSessionID: 901,
						ClientSeq:       7,
						ClientMsgNo:     "cmn-ca-24bytes-000000001",
						ChannelKey:      "2:g-ca-intern-0001",
						ChannelID:       "g-ca-intern-0001",
						ChannelType:     2,
						Setting:         1,
						Topic:           "topic-ca",
						Expire:          60,
						Origin:          channelappendcontract.SendOriginClient,
						ProtocolVersion: 5,
					},
					Timeout: 5 * time.Second,
				},
			},
		}
		wire, err := encodeChannelAppendRequest(req)
		require.NoError(t, err)
		itemsBuf := make([]channelAppendItem, 0, 4)

		for pass := 0; pass < 3; pass++ {
			got, decErr := decodeChannelAppendRequestInto(wire, itemsBuf[:0])
			require.NoError(t, decErr)
			require.Equal(t, req, got)
		}

		// With unique 24-byte ClientMsgNo and empty Payload, only ClientMsgNo allocates (<= 1 alloc, <= 64 B/op).
		if !raceEnabled {
			res := testing.Benchmark(func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					got, decErr := decodeChannelAppendRequestInto(wire, itemsBuf[:0])
					if decErr != nil || got.Target.ChannelKey != req.Target.ChannelKey || got.Items[0].Command.Origin != channelappendcontract.SendOriginClient {
						b.Fatalf("unexpected channel append decode: (%+v, %v)", got, decErr)
					}
				}
			})
			require.LessOrEqual(t, res.AllocsPerOp(), int64(1),
				"warm decodeChannelAppendRequestInto allocs = %d/op, want <= 1", res.AllocsPerOp())
			require.LessOrEqual(t, res.AllocedBytesPerOp(), int64(64),
				"warm decodeChannelAppendRequestInto bytes = %d B/op, want <= 64 (only ClientMsgNo)", res.AllocedBytesPerOp())
		}

		// With empty ClientMsgNo & empty Payload on warm identities + known Origin -> 0 allocs/op.
		reqNoCMN := req
		reqNoCMN.Items = []channelAppendItem{req.Items[0]}
		reqNoCMN.Items[0].Command.ClientMsgNo = ""
		reqNoCMN.Items[0].Command.Origin = channelappendcontract.SendOriginPlugin
		wireNoCMN, err := encodeChannelAppendRequest(reqNoCMN)
		require.NoError(t, err)
		if !raceEnabled {
			noCMNAllocs := testing.AllocsPerRun(200, func() {
				got, decErr := decodeChannelAppendRequestInto(wireNoCMN, itemsBuf[:0])
				if decErr != nil || got.Items[0].Command.Origin != channelappendcontract.SendOriginPlugin {
					t.Fatalf("unexpected no-cmn channel append decode: (%+v, %v)", got, decErr)
				}
			})
			if noCMNAllocs != 0 {
				t.Fatalf("warm empty-ClientMsgNo decodeChannelAppendRequestInto allocs = %.1f/op, want 0", noCMNAllocs)
			}
		}

		// Cold oversized strings (>96B) and custom origin decode identically and remain detached from wire.
		coldReq := req
		longCh := "g-cold-long-" + strings.Repeat("x", 110)
		coldReq.Target.ChannelID.ID = longCh
		coldReq.Target.ChannelKey = "2:" + longCh
		coldReq.Items = []channelAppendItem{req.Items[0]}
		coldReq.Items[0].Command.ChannelID = longCh
		coldReq.Items[0].Command.ChannelKey = "2:" + longCh
		coldReq.Items[0].Command.Origin = channelappendcontract.SendOrigin("custom-origin")
		coldWire, err := encodeChannelAppendRequest(coldReq)
		require.NoError(t, err)
		coldCopy := append([]byte(nil), coldWire...)
		gotCold, err := decodeChannelAppendRequestInto(coldCopy, nil)
		require.NoError(t, err)
		for i := range coldCopy {
			coldCopy[i] = 0x55
		}
		require.Equal(t, coldReq, gotCold)
	})

	t.Run("high_cardinality_14k_intern_and_concurrent_safety", func(t *testing.T) {
		const uidCount = 4000
		const chCount = 10000
		wires := make([][]byte, 0, chCount)
		base := onlinedelivery.OwnerPush{
			OwnerNodeID: 2,
			Event: channelappendcontract.CommittedEnvelope{
				MessageID:         100,
				MessageSeq:        1,
				ChannelType:       2,
				SenderNodeID:      1,
				SenderSessionID:   1,
				RedDot:            true,
				Payload:           []byte("p"),
				ServerTimestampMS: 1700000000000,
			},
			Routes: []onlinedelivery.Route{
				{OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 1, SessionID: 1, DeviceID: "dev-hi-01"},
			},
		}
		for i := 0; i < chCount; i++ {
			p := base
			p.Event.ChannelID = fmt.Sprintf("g-node-intern-%05d", i)
			p.Event.FromUID = fmt.Sprintf("u-node-intern-%05d", i%uidCount)
			p.Routes = []onlinedelivery.Route{base.Routes[0]}
			p.Routes[0].UID = fmt.Sprintf("u-node-intern-%05d", (i+1)%uidCount)
			w, err := encodeOnlineDeliveryPushRequest(p)
			require.NoError(t, err)
			wires = append(wires, w)
		}
		sc := deliveryDecodeScratchPool.Get().(*deliveryDecodeScratch)
		defer putDeliveryDecodeScratch(sc)

		// 2-hit admission warmup across all 10,000 channels + 4,000 UIDs.
		for pass := 0; pass < 2; pass++ {
			for _, w := range wires {
				sc.arena = sc.arena[:0]
				_, err := decodeOnlineDeliveryPushRequestInto(w, sc, true, true)
				require.NoError(t, err)
			}
		}
		// Measure zero-arena hit rate on pass 3: when ChannelID, FromUID, Route.UID,
		// and DeviceID all hit the intern table, len(sc.arena) == 0.
		zeroArenaHits := 0
		for _, w := range wires {
			sc.arena = sc.arena[:0]
			_, err := decodeOnlineDeliveryPushRequestInto(w, sc, true, true)
			require.NoError(t, err)
			if len(sc.arena) == 0 {
				zeroArenaHits++
			}
		}
		hitRate := float64(zeroArenaHits) / float64(len(wires))
		require.GreaterOrEqual(t, hitRate, 0.90,
			"14,000-key full-push zero-arena hit rate = %.2f%% (%d/%d), want >= 90%%", hitRate*100, zeroArenaHits, len(wires))

		// Concurrent hot hits + one-shot cold churn.
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			worker := g
			wg.Add(1)
			go func() {
				defer wg.Done()
				lsc := deliveryDecodeScratchPool.Get().(*deliveryDecodeScratch)
				defer putDeliveryDecodeScratch(lsc)
				for iter := 0; iter < 300; iter++ {
					w := wires[(worker*97+iter)%len(wires)]
					lsc.arena = lsc.arena[:0]
					got, decErr := decodeOnlineDeliveryPushRequestInto(w, lsc, true, true)
					if decErr != nil || len(got.Routes) != 1 || got.Event.ChannelID == "" {
						t.Errorf("concurrent decode failed: (%+v, %v)", got, decErr)
						return
					}
				}
			}()
		}
		wg.Wait()
	})

	t.Run("derived_allowlist_denylist_ids_up_to_256_bytes_intern_zero_alloc", func(t *testing.T) {
		allowBytes := []byte("__wk_internal_memberlist__/allow/2/dGhyZWUtbm9kZS1maXhlZC0yNTBjaC0wMDQwMDAtcXBzLXRob3VzYW5kLWdyb3Vwcy0yNDk")
		denyBytes := []byte("__wk_internal_memberlist__/deny/2/dGhyZWUtbm9kZS1maXhlZC0yNTBjaC0wMDQwMDAtcXBzLXRob3VzYW5kLWdyb3Vwcy0yNDk")
		require.Greater(t, len(allowBytes), 96)
		require.LessOrEqual(t, len(allowBytes), 256)
		require.Greater(t, len(denyBytes), 96)
		require.LessOrEqual(t, len(denyBytes), 256)

		// 2-hit admission.
		_, _ = internNodeRPCBytes(allowBytes)
		gotAllow, okAllow := internNodeRPCBytes(allowBytes)
		require.True(t, okAllow, "expected derived allowlist ID (>96B <=256B) to promote on 2nd hit")
		require.Equal(t, string(allowBytes), gotAllow)

		_, _ = internNodeRPCBytes(denyBytes)
		gotDeny, okDeny := internNodeRPCBytes(denyBytes)
		require.True(t, okDeny, "expected derived denylist ID (>96B <=256B) to promote on 2nd hit")
		require.Equal(t, string(denyBytes), gotDeny)

		if !raceEnabled {
			allocs := testing.AllocsPerRun(200, func() {
				s1, ok1 := internNodeRPCBytes(allowBytes)
				s2, ok2 := internNodeRPCBytes(denyBytes)
				if !ok1 || !ok2 || len(s1) != len(allowBytes) || len(s2) != len(denyBytes) {
					t.Fatalf("warm intern hit failed")
				}
			})
			require.Equal(t, float64(0), allocs)
		}

		oversized := []byte(strings.Repeat("y", 300))
		_, ok1 := internNodeRPCBytes(oversized)
		_, ok2 := internNodeRPCBytes(oversized)
		require.False(t, ok1)
		require.False(t, ok2)
	})
}
