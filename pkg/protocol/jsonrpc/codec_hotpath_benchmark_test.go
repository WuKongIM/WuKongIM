package jsonrpc

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
)

func TestJSONRPCEncodeParityWithStdlibMarshal(t *testing.T) {
	pubMeta, err := publication.EncodeAgentRouting(publication.AgentRouting{
		WakeUIDs:       []string{"agent-1", "agent-<2>&\"x\""},
		WakeAll:        true,
		TraceID:        "trace-01",
		CausationMsgID: 987654321012345,
		HopDepth:       3,
	})
	if err != nil {
		t.Fatalf("EncodeAgentRouting() error = %v", err)
	}

	frames := []struct {
		name  string
		reqID string
		frame frame.Frame
	}{
		{
			name: "recv_json_object_with_whitespace_and_html",
			frame: &frame.RecvPacket{
				Framer:              frame.Framer{FrameType: frame.RECV, RedDot: true, NoPersist: true, DUP: true},
				Setting:             frame.SettingReceiptEnabled | frame.SettingTopic,
				MsgKey:              "mk-1",
				Expire:              3600,
				MessageID:           1234567890123456,
				MessageSeq:          42,
				ClientMsgNo:         "cmn-1",
				StreamNo:            "st-1",
				StreamId:            77,
				StreamFlag:          frame.StreamFlagIng,
				Timestamp:           1700000001,
				ChannelID:           "group-1<>&",
				ChannelType:         frame.ChannelTypeAgentGroup,
				Topic:               "topic-a",
				FromUID:             "alice\u2028bob",
				Payload:             []byte("  { \"type\": 1, \"content\": \"<hi>&\\u2028\" }  "),
				PublicationMetadata: pubMeta,
			},
		},
		{
			name: "recv_binary_payload_minimal",
			frame: &frame.RecvPacket{
				Framer:      frame.Framer{FrameType: frame.RECV},
				MessageID:   99,
				MessageSeq:  1,
				Timestamp:   1700000002,
				ChannelID:   "u2",
				ChannelType: frame.ChannelTypePerson,
				FromUID:     "u1",
				Payload:     []byte{0x01, 0x02, 0xff, 'a', 'b'},
			},
		},
		{
			name: "recv_empty_payload",
			frame: &frame.RecvPacket{
				Framer:      frame.Framer{FrameType: frame.RECV},
				MessageID:   100,
				MessageSeq:  2,
				ChannelID:   "g1",
				ChannelType: frame.ChannelTypeGroup,
				FromUID:     "u1",
			},
		},
		{
			name:  "sendack_success",
			reqID: "req-send-1",
			frame: &frame.SendackPacket{
				Framer:     frame.Framer{FrameType: frame.SENDACK, RedDot: true},
				MessageID:  888888888,
				MessageSeq: 19,
				ReasonCode: frame.ReasonSuccess,
			},
		},
		{
			name:  "sendack_error",
			reqID: "req-send-err",
			frame: &frame.SendackPacket{
				Framer:     frame.Framer{FrameType: frame.SENDACK},
				ReasonCode: frame.ReasonNotInWhitelist,
			},
		},
		{
			name:  "connack_success",
			reqID: "req-conn-1",
			frame: &frame.ConnackPacket{
				Framer:        frame.Framer{FrameType: frame.CONNACK},
				ServerVersion: 5,
				ServerKey:     "server-key",
				Salt:          "0123456789abcdef",
				TimeDiff:      -12,
				ReasonCode:    frame.ReasonSuccess,
				NodeId:        3,
			},
		},
		{
			name:  "connack_error",
			reqID: "req-conn-err",
			frame: &frame.ConnackPacket{
				Framer:     frame.Framer{FrameType: frame.CONNACK},
				ReasonCode: frame.ReasonAuthFail,
			},
		},
		{
			name:  "pong",
			reqID: "req-ping-1",
			frame: &frame.PongPacket{},
		},
		{
			name: "event",
			frame: &frame.EventPacket{
				Framer:    frame.Framer{FrameType: frame.EVENT, End: true},
				Id:        "ev-1",
				Type:      "stream.delta",
				Timestamp: 1700000010,
				Data:      []byte(`{"delta":"hello <world>"}`),
			},
		},
		{
			name: "disconnect",
			frame: &frame.DisconnectPacket{
				Framer:     frame.Framer{FrameType: frame.DISCONNECT},
				ReasonCode: frame.ReasonConnectKick,
				Reason:     "kicked by \"admin\"",
			},
		},
		{
			name:  "suback_ok",
			reqID: "req-sub-1",
			frame: &frame.SubackPacket{
				Framer:      frame.Framer{FrameType: frame.SUBACK},
				SubNo:       "sub-1",
				ChannelID:   "ch-1",
				ChannelType: frame.ChannelTypeGroup,
				Action:      frame.Subscribe,
				ReasonCode:  frame.ReasonSuccess,
			},
		},
		{
			name:  "suback_err",
			reqID: "req-sub-err",
			frame: &frame.SubackPacket{
				Framer:     frame.Framer{FrameType: frame.SUBACK},
				ReasonCode: frame.ReasonAuthFail,
			},
		},
	}

	for _, tc := range frames {
		t.Run(tc.name, func(t *testing.T) {
			msg, err := FromFrame(tc.reqID, tc.frame)
			if err != nil {
				t.Fatalf("FromFrame() error = %v", err)
			}
			want, err := json.Marshal(msg)
			if err != nil {
				t.Fatalf("json.Marshal() error = %v", err)
			}
			got, err := Encode(msg)
			if err != nil {
				t.Fatalf("Encode() error = %v", err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("Encode() mismatch:\ngot:  %s\nwant: %s", got, want)
			}
		})
	}
}

func BenchmarkJSONRPCEncode(b *testing.B) {
	recvJSON := FromProtoRecvNotification(&frame.RecvPacket{
		Framer:      frame.Framer{FrameType: frame.RECV, RedDot: true},
		MessageID:   1234567890123456,
		MessageSeq:  42,
		ClientMsgNo: "cmn-bench-0001",
		Timestamp:   1700000001,
		ChannelID:   "bench-group-001",
		ChannelType: frame.ChannelTypeGroup,
		FromUID:     "bench-user-001",
		Payload:     []byte(`{"type":1,"content":"hello world from benchmark"}`),
	})
	recvBin := FromProtoRecvNotification(&frame.RecvPacket{
		Framer:      frame.Framer{FrameType: frame.RECV, RedDot: true},
		MessageID:   1234567890123456,
		MessageSeq:  42,
		ClientMsgNo: "cmn-bench-0001",
		Timestamp:   1700000001,
		ChannelID:   "bench-group-001",
		ChannelType: frame.ChannelTypeGroup,
		FromUID:     "bench-user-001",
		Payload:     []byte("plain-binary-payload-bytes-for-benchmarking"),
	})
	sendResp, _ := FromFrame("req-1001", &frame.SendackPacket{
		Framer:     frame.Framer{FrameType: frame.SENDACK},
		MessageID:  1234567890123456,
		MessageSeq: 42,
		ReasonCode: frame.ReasonSuccess,
	})
	pongResp, _ := FromFrame("req-ping-1", &frame.PongPacket{})
	eventNotif := FromProtoEventNotification(&frame.EventPacket{
		Framer:    frame.Framer{FrameType: frame.EVENT},
		Id:        "ev-1001",
		Type:      "stream.delta",
		Timestamp: 1700000005,
		Data:      []byte(`{"delta":"token chunk"}`),
	})

	for _, tc := range []struct {
		name string
		msg  any
	}{
		{"recv_json_payload", recvJSON},
		{"recv_binary_payload", recvBin},
		{"send_response_ok", sendResp},
		{"pong_response", pongResp},
		{"event_notification", eventNotif},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				out, err := Encode(tc.msg)
				if err != nil || len(out) == 0 {
					b.Fatalf("Encode() = (%d, %v)", len(out), err)
				}
			}
		})
	}
}

func BenchmarkJSONRPCDecode(b *testing.B) {
	cases := []struct {
		name string
		raw  []byte
	}{
		{
			name: "send_request",
			raw:  []byte(`{"jsonrpc":"2.0","id":"req-1001","method":"send","params":{"header":{"redDot":true},"clientMsgNo":"cmn-1","channelId":"group-1","channelType":2,"payload":{"type":1,"content":"hello world"}}}`),
		},
		{
			name: "recvack_notification",
			raw:  []byte(`{"jsonrpc":"2.0","method":"recvack","params":{"messageId":"1234567890123456","messageSeq":42}}`),
		},
		{
			name: "ping_request",
			raw:  []byte(`{"jsonrpc":"2.0","id":"ping-1","method":"ping"}`),
		},
	}

	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				dec := json.NewDecoder(bytes.NewReader(tc.raw))
				msg, _, err := Decode(dec)
				if err != nil || msg == nil {
					b.Fatalf("Decode() = (%v, %v)", msg, err)
				}
			}
		})
	}
}
