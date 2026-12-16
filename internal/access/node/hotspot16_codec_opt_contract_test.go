package node

import (
	"context"
	"strings"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

// TestHotspot16PresenceListenerAndForwardSendOneOptContract specifies the
// failure modes for Hotspot 16 Group 1 in internal/access/node before
// implementation:
//  1. readKnownPresenceListener must match standard WuKongIM listener names
//     ("tcp-wkproto", "ws-gateway", "tcp-mqtt", "ws-mqtt", "tcp", "ws", "wss")
//     and promote repeated custom listeners (<= 64 bytes) on 2nd hit without
//     touching scratch.arena or corrupting mutated wire bytes, keeping
//     decodePresenceEndpointsByTargetsResultsWithGroupsInto at 0 allocs/op.
//  2. decodeChannelAppendResponseOne must match decodeChannelAppendResponseInto
//     byte-for-byte on status, result, item count, malformed/trailing bytes, and
//     contradictory non-submission errors, and Client.ForwardSendOne over an
//     owned-buffer RPC node must not escape a respResultsBuf slice on the heap.
func TestHotspot16PresenceListenerAndForwardSendOneOptContract(t *testing.T) {
	t.Run("known_and_custom_presence_listeners_zero_alloc", func(t *testing.T) {
		longListener := strings.Repeat("l", 80)
		listeners := []string{
			"tcp-wkproto",
			"ws-gateway",
			"tcp-mqtt",
			"ws-mqtt",
			"tcp",
			"ws",
			"wss",
			"custom-edge-01",
			longListener,
			"",
		}
		for _, listener := range listeners {
			resp, err := encodePresenceEndpointsByTargetsResponseBinary([]presenceRPCEndpointLookupResult{{
				Status: rpcStatusOK,
				Routes: []presence.Route{{
					UID:        "u-listener-test",
					DeviceID:   "dev-listener-test",
					DeviceFlag: 1,
					Listener:   listener,
				}},
			}})
			if err != nil {
				t.Fatalf("encode listener=%q: %v", listener, err)
			}
			wire := append([]byte(nil), resp...)
			groups := []presence.EndpointLookupGroup{{UIDs: []string{"u-listener-test"}}}
			var resBuf [1]presence.EndpointLookupResult
			var routeBuf [1]presence.Route

			// Two warm-up passes so custom <= 64B listeners promote via 2-hit admission.
			for pass := 0; pass < 2; pass++ {
				copy(wire, resp)
				res, routes, err := decodePresenceEndpointsByTargetsResultsWithGroupsInto(wire, groups, resBuf[:0], routeBuf[:0])
				if err != nil {
					t.Fatalf("listener=%q pass=%d err=%v", listener, pass, err)
				}
				if len(res) != 1 || len(routes) != 1 || routes[0].Listener != listener {
					t.Fatalf("listener=%q pass=%d got=%q", listener, pass, routes[0].Listener)
				}
				for i := range wire {
					wire[i] ^= 0xff
				}
				if routes[0].Listener != listener {
					t.Fatalf("listener=%q mutated after wire overwrite: %q", listener, routes[0].Listener)
				}
			}

			if !raceEnabled && len(listener) <= 64 {
				copy(wire, resp)
				allocs := testing.AllocsPerRun(200, func() {
					res, routes, err := decodePresenceEndpointsByTargetsResultsWithGroupsInto(wire, groups, resBuf[:0], routeBuf[:0])
					if err != nil || len(res) != 1 || len(routes) != 1 || routes[0].Listener != listener {
						t.Fatalf("unexpected decode result for %q: err=%v", listener, err)
					}
				})
				if allocs != 0 {
					t.Fatalf("listener=%q allocs=%.1f, want 0", listener, allocs)
				}
			}
		}
	})

	t.Run("decode_channel_append_response_one_parity_and_zero_alloc", func(t *testing.T) {
		okRes := channelappend.SendBatchItemResult{
			Result: channelappend.SendResult{
				MessageID:  987654321,
				MessageSeq: 42,
				Reason:     channelappend.ReasonSuccess,
			},
		}
		validCases := []struct {
			name string
			resp channelAppendResponse
		}{
			{
				name: "single_ok",
				resp: channelAppendResponse{Status: rpcStatusOK, Results: []channelappend.SendBatchItemResult{okRes}},
			},
			{
				name: "rejected_empty",
				resp: channelAppendResponse{Status: rpcStatusRejected},
			},
			{
				name: "stale_route_empty",
				resp: channelAppendResponse{Status: "stale_route"},
			},
			{
				name: "two_items",
				resp: channelAppendResponse{Status: rpcStatusOK, Results: []channelappend.SendBatchItemResult{okRes, okRes}},
			},
			{
				name: "single_not_submitted_err",
				resp: channelAppendResponse{Status: rpcStatusOK, Results: []channelappend.SendBatchItemResult{{
					Result: channelappend.SendResult{Reason: channelappend.ReasonSystemError},
					Err:    channelappend.ErrAppendNotSubmitted,
				}}},
			},
		}
		for _, tc := range validCases {
			wire, err := encodeChannelAppendResponse(tc.resp)
			if err != nil {
				t.Fatalf("%s encode: %v", tc.name, err)
			}
			want, wantErr := decodeChannelAppendResponseInto(wire, nil)
			status, gotOne, count, gotErr := decodeChannelAppendResponseOne(wire)
			if (wantErr != nil) != (gotErr != nil) {
				t.Fatalf("%s err mismatch: got=%v want=%v", tc.name, gotErr, wantErr)
			}
			if status != want.Status || count != len(want.Results) {
				t.Fatalf("%s meta mismatch: got=(%q,%d) want=(%q,%d)", tc.name, status, count, want.Status, len(want.Results))
			}
			if count == 1 {
				if gotOne.Result != want.Results[0].Result || (gotOne.Err == nil) != (want.Results[0].Err == nil) {
					t.Fatalf("%s item mismatch: got=%+v want=%+v", tc.name, gotOne, want.Results[0])
				}
			}
		}

		// Trailing bytes & corrupt magic must fail identically.
		goodWire, err := encodeChannelAppendResponse(channelAppendResponse{
			Status:  rpcStatusOK,
			Results: []channelappend.SendBatchItemResult{okRes},
		})
		if err != nil {
			t.Fatalf("encode goodWire: %v", err)
		}
		if _, _, _, err := decodeChannelAppendResponseOne(append(append([]byte(nil), goodWire...), 0x01)); err == nil {
			t.Fatal("expected error for trailing bytes")
		}
		if _, _, _, err := decodeChannelAppendResponseOne([]byte("BAD!")); err == nil {
			t.Fatal("expected error for invalid magic")
		}

		allocs := testing.AllocsPerRun(200, func() {
			status, res, count, err := decodeChannelAppendResponseOne(goodWire)
			if err != nil || status != rpcStatusOK || count != 1 || res.Result.MessageSeq != 42 {
				t.Fatalf("unexpected decode: status=%q count=%d res=%+v err=%v", status, count, res, err)
			}
		})
		if allocs != 0 {
			t.Fatalf("decodeChannelAppendResponseOne allocs=%.1f, want 0", allocs)
		}
	})

	t.Run("forward_send_one_owned_rpc_zero_alloc", func(t *testing.T) {
		okWire, err := encodeChannelAppendResponse(channelAppendResponse{
			Status: rpcStatusOK,
			Results: []channelappend.SendBatchItemResult{{
				Result: channelappend.SendResult{
					MessageID:  1001,
					MessageSeq: 7,
					Reason:     channelappend.ReasonSuccess,
				},
			}},
		})
		if err != nil {
			t.Fatalf("encode okWire: %v", err)
		}
		rpcNode := &fakeOwnedAppendRPCNode{respBytes: okWire}
		client := NewClient(rpcNode)
		target := channelappend.AuthorityTarget{
			ChannelID:    channelappend.ChannelID{ID: "ch-1", Type: 2},
			ChannelKey:   "2:ch-1",
			LeaderNodeID: 2,
			Epoch:        1,
			LeaderEpoch:  1,
		}
		item := channelappend.SendBatchItem{
			Command: channelappend.SendCommand{
				ChannelID:   "ch-1",
				ChannelType: 2,
				FromUID:     "u-1",
				ClientMsgNo: "cmn-1",
				MessageID:   1001,
				Payload:     []byte("hello"),
			},
		}
		res := client.ForwardSendOne(context.Background(), target, item)
		if res.Err != nil || res.Result.MessageSeq != 7 {
			t.Fatalf("ForwardSendOne failed: %+v", res)
		}
		if !raceEnabled {
			allocs := testing.AllocsPerRun(200, func() {
				out := client.ForwardSendOne(context.Background(), target, item)
				if out.Err != nil || out.Result.MessageSeq != 7 {
					t.Fatalf("ForwardSendOne failed: %+v", out)
				}
			})
			if allocs != 0 {
				t.Fatalf("ForwardSendOne(owned RPC) allocs=%.1f, want 0", allocs)
			}
		}
	})
}

type fakeOwnedAppendRPCNode struct {
	respBytes []byte
}

func (f *fakeOwnedAppendRPCNode) CallRPC(_ context.Context, _ uint64, _ uint8, _ []byte) ([]byte, error) {
	return f.respBytes, nil
}

func (f *fakeOwnedAppendRPCNode) CallRPCOwnedBuffer(_ context.Context, _ uint64, _ uint8, req transport.OwnedBuffer) (transport.OwnedBuffer, error) {
	req.Release()
	return transport.NewOwnedBuffer(f.respBytes, nil), nil
}
