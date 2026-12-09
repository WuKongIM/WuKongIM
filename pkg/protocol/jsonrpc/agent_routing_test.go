package jsonrpc

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
)

func TestJSONRPCSendAndRecvAgentRoutingRoundTrip(t *testing.T) {
	// Test both camelCase and snake_case SEND decoding via SendRequest.ToProto().
	wireCases := []struct {
		name string
		raw  string
	}{
		{
			name: "camelCase",
			raw:  `{"jsonrpc":"2.0","id":"req-1","method":"send","params":{"channelId":"mission-42","channelType":12,"clientMsgNo":"m-1","payload":{"type":1,"content":"hi"},"agentRouting":{"wakeUids":["agent:ops","agent:dba"],"wakeAll":true,"traceId":"tr-1","causationMsgId":"987654321","hopDepth":2}}}`,
		},
		{
			name: "snake_case",
			raw:  `{"jsonrpc":"2.0","id":"req-2","method":"send","params":{"channel_id":"mission-42","channel_type":12,"client_msg_no":"m-1","payload":{"type":1,"content":"hi"},"agent_routing":{"wake_uids":["agent:ops","agent:dba"],"wake_all":true,"trace_id":"tr-1","causation_msg_id":"987654321","hop_depth":2}}}`,
		},
	}

	for _, tc := range wireCases {
		t.Run(tc.name, func(t *testing.T) {
			msg, _, err := Decode(json.NewDecoder(bytes.NewBufferString(tc.raw)))
			if err != nil {
				t.Fatalf("Decode() error = %v", err)
			}
			req, ok := msg.(SendRequest)
			if !ok {
				t.Fatalf("Decode() type = %T, want SendRequest", msg)
			}
			f, _, err := ToFrame(req)
			if err != nil {
				t.Fatalf("ToFrame() error = %v", err)
			}
			sendPkt, ok := f.(*frame.SendPacket)
			if !ok {
				t.Fatalf("ToFrame() type = %T, want *frame.SendPacket", f)
			}
			routing, isAgent, err := publication.DecodeAgentRouting(sendPkt.PublicationMetadata)
			if err != nil || !isAgent {
				t.Fatalf("DecodeAgentRouting() = (%+v, %v, %v)", routing, isAgent, err)
			}
			if !routing.WakeAll || routing.TraceID != "tr-1" || routing.CausationMsgID != 987654321 || routing.HopDepth != 2 || len(routing.WakeUIDs) != 2 {
				t.Fatalf("decoded routing = %+v", routing)
			}

			// Verify RECV round-trip through FromProtoRecvNotification and MarshalJSON.
			recvPkt := &frame.RecvPacket{
				MessageID:           1001,
				MessageSeq:          7,
				ClientMsgNo:         "m-1",
				Timestamp:           1700000000,
				ChannelID:           "mission-42",
				ChannelType:         frame.ChannelTypeAgentGroup,
				FromUID:             "alice",
				Payload:             []byte(`{"type":1,"content":"hi"}`),
				PublicationMetadata: sendPkt.PublicationMetadata,
			}
			notif := FromProtoRecvNotification(recvPkt)
			encoded, err := json.Marshal(notif)
			if err != nil {
				t.Fatalf("Marshal(RecvNotification) error = %v", err)
			}
			var decoded map[string]any
			if err := json.Unmarshal(encoded, &decoded); err != nil {
				t.Fatalf("Unmarshal(RecvNotification) error = %v", err)
			}
			params := decoded["params"].(map[string]any)
			ar, ok := params["agentRouting"].(map[string]any)
			if !ok {
				t.Fatalf("RecvNotification params missing agentRouting: %s", string(encoded))
			}
			if ar["traceId"] != "tr-1" || ar["causationMsgId"] != "987654321" || ar["wakeAll"] != true {
				t.Fatalf("unexpected agentRouting in RECV: %#v", ar)
			}
		})
	}

	// Invalid agentRouting (bad causationMsgId) must fail ToFrame cleanly and fail-closed in SendParams.ToProto.
	badRaw := `{"jsonrpc":"2.0","id":"req-bad","method":"send","params":{"channelId":"mission-42","channelType":12,"payload":{"type":1,"content":"hi"},"agentRouting":{"causationMsgId":"0123"}}}`
	msg, _, err := Decode(json.NewDecoder(bytes.NewBufferString(badRaw)))
	if err != nil {
		t.Fatalf("Decode(bad) error = %v", err)
	}
	if _, _, err := ToFrame(msg); err == nil {
		t.Fatal("ToFrame(invalid causationMsgId) = nil, want error")
	}
	badPkt := msg.(SendRequest).Params.ToProto()
	if _, _, decErr := publication.DecodeAgentRouting(badPkt.PublicationMetadata); decErr == nil {
		t.Fatalf("SendParams.ToProto(invalid agentRouting) must emit fail-closed metadata, got %x", badPkt.PublicationMetadata)
	}

	// Human AgentGroup message (hopDepth == 0) must still serialize "hopDepth":0 in RECV JSON.
	humanMeta, err := publication.EncodeAgentRouting(publication.AgentRouting{
		WakeUIDs: []string{"agent:ops"},
		HopDepth: 0,
	})
	if err != nil {
		t.Fatalf("EncodeAgentRouting(human) error = %v", err)
	}
	humanNotif := FromProtoRecvNotification(&frame.RecvPacket{
		MessageID:           1003,
		MessageSeq:          9,
		ChannelID:           "mission-42",
		ChannelType:         frame.ChannelTypeAgentGroup,
		FromUID:             "alice",
		Payload:             []byte(`{"type":1}`),
		PublicationMetadata: humanMeta,
	})
	humanJSON, err := json.Marshal(humanNotif)
	if err != nil {
		t.Fatalf("Marshal(humanNotif) error = %v", err)
	}
	var humanDecoded map[string]any
	if err := json.Unmarshal(humanJSON, &humanDecoded); err != nil {
		t.Fatalf("Unmarshal(humanNotif) error = %v", err)
	}
	humanAR := humanDecoded["params"].(map[string]any)["agentRouting"].(map[string]any)
	if hopVal, exists := humanAR["hopDepth"]; !exists || hopVal != float64(0) {
		t.Fatalf("human RECV agentRouting missing explicit hopDepth=0: %s", string(humanJSON))
	}

	// Normal message without agentRouting must omit agentRouting in RECV JSON.
	plainNotif := FromProtoRecvNotification(&frame.RecvPacket{
		MessageID:   1002,
		MessageSeq:  8,
		ChannelID:   "g1",
		ChannelType: frame.ChannelTypeGroup,
		FromUID:     "alice",
		Payload:     []byte(`{"type":1}`),
	})
	plainJSON, err := json.Marshal(plainNotif)
	if err != nil {
		t.Fatalf("Marshal(plain) error = %v", err)
	}
	if bytes.Contains(plainJSON, []byte("agentRouting")) {
		t.Fatalf("plain RECV unexpectedly contains agentRouting: %s", string(plainJSON))
	}
}
