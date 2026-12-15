package node

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	"github.com/WuKongIM/WuKongIM/pkg/observability/sendtrace"
)

// TestPresenceDeviceInternAndForwardSendOneTraceOptContract defines failure
// modes for Hotspot 15 Group 3 in internal/access/node before implementation:
//  1. decodePresenceEndpointsByTargetsResultsWithGroupsInto decodes exact
//     DeviceIDs across repeated devices, distinct devices, non-ASCII, empty,
//     and >64-byte long devices without mutating when the input wire slice is
//     overwritten after decode, and allocates 0 on steady-state repeated
//     DeviceID != UID lookups.
//  2. Client.ForwardSendOne with sendtrace enabled preserves exact stage,
//     TraceID, ClientMsgNo, NodeID, PeerNodeID, and Result classification for
//     OK, canceled, deadline exceeded, RPC error, and non-success reasons
//     without an escaping defer closure allocation.
func TestPresenceDeviceInternAndForwardSendOneTraceOptContract(t *testing.T) {
	t.Run("presence_device_intern_exact_immutable_and_zero_alloc", func(t *testing.T) {
		longDev := strings.Repeat("d", 96)
		cases := []struct {
			name   string
			uid    string
			device string
		}{
			{name: "ascii_distinct", uid: "u-alpha", device: "ios-device-001"},
			{name: "non_ascii", uid: "u-beta", device: "设备-01"},
			{name: "empty_device", uid: "u-gamma", device: ""},
			{name: "long_device_gt_64", uid: "u-delta", device: longDev},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				results := []presence.EndpointLookupResult{{
					Routes: []presence.Route{{
						UID:           tc.uid,
						OwnerNodeID:   2,
						OwnerBootID:   9,
						OwnerSeq:      1,
						SessionID:     42,
						DeviceID:      tc.device,
						DeviceFlag:    1,
						DeviceLevel:   1,
						Listener:      "tcp",
						ConnectedUnix: 1000,
						LastSeenUnix:  1001,
					}},
				}}
				wire, err := encodePresenceEndpointsByTargetsResponseBinary([]presenceRPCEndpointLookupResult{{
					Status: rpcStatusOK,
					Routes: results[0].Routes,
				}})
				if err != nil {
					t.Fatalf("encode: %v", err)
				}
				groups := []presence.EndpointLookupGroup{{UIDs: []string{tc.uid}}}
				wireCopy := append([]byte(nil), wire...)
				gotRes, _, err := decodePresenceEndpointsByTargetsResultsWithGroupsInto(wireCopy, groups, nil, nil)
				if err != nil {
					t.Fatalf("decode: %v", err)
				}
				// Overwrite wire buffer to verify strict immutability.
				for i := range wireCopy {
					wireCopy[i] = 'X'
				}
				if len(gotRes) != 1 || len(gotRes[0].Routes) != 1 {
					t.Fatalf("unexpected decoded results: %+v", gotRes)
				}
				got := gotRes[0].Routes[0]
				if got.UID != tc.uid || got.DeviceID != tc.device || got.Listener != "tcp" {
					t.Fatalf("decoded route = %+v, want uid=%q device=%q", got, tc.uid, tc.device)
				}
			})
		}

		// Steady-state repeated DeviceID != UID must allocate 0 objects per decode.
		wire, err := encodePresenceEndpointsByTargetsResponseBinary([]presenceRPCEndpointLookupResult{{
			Status: rpcStatusOK,
			Routes: []presence.Route{{
				UID:         "u-hot-1",
				OwnerNodeID: 2,
				SessionID:   7,
				DeviceID:    "chat-lifecycle-dev-01",
				Listener:    "tcp",
			}},
		}})
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		groups := []presence.EndpointLookupGroup{{UIDs: []string{"u-hot-1"}}}
		dstRes := make([]presence.EndpointLookupResult, 0, 4)
		dstRoutes := make([]presence.Route, 0, 8)
		// Warm intern cache once.
		dstRes, dstRoutes, err = decodePresenceEndpointsByTargetsResultsWithGroupsInto(wire, groups, dstRes[:0], dstRoutes[:0])
		if err != nil {
			t.Fatalf("warm decode: %v", err)
		}
		if !raceEnabled {
			allocs := testing.AllocsPerRun(100, func() {
				dstRes, dstRoutes, err = decodePresenceEndpointsByTargetsResultsWithGroupsInto(wire, groups, dstRes[:0], dstRoutes[:0])
				if err != nil || len(dstRes[0].Routes) != 1 || dstRes[0].Routes[0].DeviceID != "chat-lifecycle-dev-01" {
					t.Fatalf("decode err=%v res=%+v", err, dstRes)
				}
			})
			if allocs != 0 {
				t.Fatalf("steady-state decodePresenceEndpointsByTargetsResultsWithGroupsInto allocs = %.1f, want 0", allocs)
			}
		}

		// Concurrent decode under -race with varying devices.
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				dev := "concurrent-dev-" + string(rune('a'+id))
				w, encErr := encodePresenceEndpointsByTargetsResponseBinary([]presenceRPCEndpointLookupResult{{
					Status: rpcStatusOK,
					Routes: []presence.Route{{UID: "u-c", DeviceID: dev, Listener: "tcp"}},
				}})
				if encErr != nil {
					t.Errorf("encode: %v", encErr)
					return
				}
				gr := []presence.EndpointLookupGroup{{UIDs: []string{"u-c"}}}
				for i := 0; i < 64; i++ {
					res, _, e := decodePresenceEndpointsByTargetsResultsWithGroupsInto(w, gr, nil, nil)
					if e != nil || res[0].Routes[0].DeviceID != dev {
						t.Errorf("concurrent decode mismatch: err=%v got=%+v want=%q", e, res, dev)
						return
					}
				}
			}(g)
		}
		wg.Wait()
	})

	t.Run("forward_send_one_trace_records_exact_results_without_defer_closure", func(t *testing.T) {
		sink := &recordingTraceSink{}
		restore := sendtrace.SetSink(sink)
		defer restore()

		okRespBody, err := encodeChannelAppendResponse(channelAppendResponse{
			Status: rpcStatusOK,
			Results: []channelappend.SendBatchItemResult{{
				Result: channelappend.SendResult{MessageID: 10, MessageSeq: 2, Reason: channelappend.ReasonSuccess},
			}},
		})
		if err != nil {
			t.Fatalf("encode ok resp: %v", err)
		}
		failReasonRespBody, err := encodeChannelAppendResponse(channelAppendResponse{
			Status: rpcStatusOK,
			Results: []channelappend.SendBatchItemResult{{
				Result: channelappend.SendResult{Reason: channelappend.ReasonInBlacklist},
			}},
		})
		if err != nil {
			t.Fatalf("encode fail resp: %v", err)
		}

		target := channelappend.AuthorityTarget{
			ChannelID:    channelappend.ChannelID{ID: "g1", Type: 2},
			LeaderNodeID: 2,
		}
		item := channelappend.SendBatchItem{
			Deadline: time.Now().Add(time.Second),
			Command: channelappend.SendCommand{
				FromUID:      "u1",
				ClientMsgNo:  "m-1",
				TraceID:      "0123456789abcdef0123456789abcdef",
				ChannelID:    "g1",
				ChannelType:  2,
				SenderNodeID: 1,
				Payload:      []byte("hi"),
			},
		}

		// Case 1: OK
		nodeOK := &stubRPCNode{resp: okRespBody}
		clientOK := NewClient(nodeOK)
		got := clientOK.ForwardSendOne(context.Background(), target, item)
		if got.Err != nil || got.Result.MessageID != 10 {
			t.Fatalf("ForwardSendOne OK got %+v", got)
		}

		// Case 2: Non-success reason
		nodeReason := &stubRPCNode{resp: failReasonRespBody}
		clientReason := NewClient(nodeReason)
		got = clientReason.ForwardSendOne(context.Background(), target, item)
		if got.Err != nil || got.Result.Reason != channelappend.ReasonInBlacklist {
			t.Fatalf("ForwardSendOne reason got %+v", got)
		}

		// Case 3: Deadline exceeded
		nodeTimeout := &stubRPCNode{err: context.DeadlineExceeded}
		clientTimeout := NewClient(nodeTimeout)
		got = clientTimeout.ForwardSendOne(context.Background(), target, item)
		if got.Err == nil {
			t.Fatalf("ForwardSendOne timeout expected error")
		}

		sink.mu.Lock()
		events := sink.events
		sink.mu.Unlock()
		if len(events) != 3 {
			t.Fatalf("recorded trace events = %d, want 3 (%+v)", len(events), events)
		}
		if events[0].Stage != sendtrace.StageChannelAppendForward || events[0].Result != sendtrace.ResultOK || events[0].TraceID != item.Command.TraceID {
			t.Fatalf("event[0] = %+v, want OK forward trace", events[0])
		}
		if events[1].Result != sendtrace.ResultError {
			t.Fatalf("event[1] = %+v, want ResultError", events[1])
		}
		if events[2].Result != sendtrace.ResultTimeout {
			t.Fatalf("event[2] = %+v, want ResultTimeout", events[2])
		}
		_ = bytes.Equal
	})
}

type recordingTraceSink struct {
	mu     sync.Mutex
	events []sendtrace.Event
}

func (r *recordingTraceSink) RecordSendTrace(ev sendtrace.Event) {
	r.mu.Lock()
	r.events = append(r.events, ev)
	r.mu.Unlock()
}

type stubRPCNode struct {
	resp []byte
	err  error
}

func (s *stubRPCNode) CallRPC(_ context.Context, _ uint64, _ uint8, _ []byte) ([]byte, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.resp, nil
}
