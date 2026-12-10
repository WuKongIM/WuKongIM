package jsonrpc

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	pkgjsonrpc "github.com/WuKongIM/WuKongIM/pkg/protocol/jsonrpc"
)

func TestAdapterHotPathContracts(t *testing.T) {
	adapter := New()
	sess := newBenchmarkSession(42)
	if err := adapter.OnOpen(sess); err != nil {
		t.Fatalf("OnOpen: %v", err)
	}
	defer func() {
		if err := adapter.OnClose(sess); err != nil {
			t.Fatalf("OnClose: %v", err)
		}
	}()

	// Concatenated two JSON-RPC objects in one buffer must decode strictly one per call
	// with exact consumed byte offsets and reply-token FIFO order.
	two := []byte(`{"jsonrpc":"2.0","id":"req-1","method":"ping","params":{}} {"jsonrpc":"2.0","id":"req-2","method":"send","params":{"header":{"redDot":true},"clientMsgNo":"cmn-2","channelId":"g-1","channelType":2,"payload":{"text":"hi"}}}`)
	frames1, consumed1, err := adapter.Decode(sess, two)
	if err != nil {
		t.Fatalf("Decode #1: %v", err)
	}
	if len(frames1) != 1 || frames1[0].GetFrameType() != frame.PING {
		t.Fatalf("Decode #1 frames = %#v", frames1)
	}
	if consumed1 <= 0 || consumed1 >= len(two) {
		t.Fatalf("Decode #1 consumed = %d, total = %d", consumed1, len(two))
	}
	frames2, consumed2, err := adapter.Decode(sess, two[consumed1:])
	if err != nil {
		t.Fatalf("Decode #2: %v", err)
	}
	if len(frames2) != 1 || frames2[0].GetFrameType() != frame.SEND {
		t.Fatalf("Decode #2 frames = %#v", frames2)
	}
	if consumed1+consumed2 != len(two) {
		t.Fatalf("consumed total = %d, want %d", consumed1+consumed2, len(two))
	}
	tokens := adapter.TakeReplyTokens(sess, 2)
	if len(tokens) != 2 || tokens[0] != "req-1" || tokens[1] != "req-2" {
		t.Fatalf("tokens = %v, want [req-1 req-2]", tokens)
	}

	// Partial/truncated JSON-RPC frame must return (nil, 0, nil) so the gateway waits for more bytes.
	partial := two[:18]
	pFrames, pConsumed, err := adapter.Decode(sess, partial)
	if err != nil || len(pFrames) != 0 || pConsumed != 0 {
		t.Fatalf("partial Decode = (%v, %d, %v), want (nil, 0, nil)", pFrames, pConsumed, err)
	}

	// Invalid agentRouting on send must still produce a SEND frame + reply token rather than dropping session.
	badAgent := []byte(`{"jsonrpc":"2.0","id":"req-bad-agent","method":"send","params":{"clientMsgNo":"cmn-bad","channelId":"ag-1","channelType":12,"payload":"aGk=","agentRouting":{"mentionUids":["u1"],"mentionAll":true,"extra":"bad"}}}`)
	aFrames, aConsumed, err := adapter.Decode(sess, badAgent)
	if err != nil || len(aFrames) != 1 || aFrames[0].GetFrameType() != frame.SEND || aConsumed != len(badAgent) {
		t.Fatalf("bad agentRouting Decode = (%#v, %d, %v)", aFrames, aConsumed, err)
	}
	if got := adapter.TakeReplyTokens(sess, 1); len(got) != 1 || got[0] != "req-bad-agent" {
		t.Fatalf("bad agentRouting token = %v", got)
	}

	// Outbound Encode wire parity with pkgjsonrpc.FromFrame + json.Marshal.
	cases := []struct {
		name  string
		f     frame.Frame
		token string
	}{
		{
			name: "recv_json",
			f: &frame.RecvPacket{
				Framer:      frame.Framer{RedDot: true},
				MessageID:   999888777,
				MessageSeq:  42,
				ClientMsgNo: "cmn-42",
				FromUID:     "u-sender",
				ChannelID:   "group-42",
				ChannelType: 2,
				Timestamp:   1700000000,
				Payload:     []byte(`{"content":"hello <world> & friends"}`),
			},
		},
		{
			name: "recv_binary",
			f: &frame.RecvPacket{
				MessageID:   12345,
				MessageSeq:  7,
				FromUID:     "u-bin",
				ChannelID:   "group-bin",
				ChannelType: 2,
				Timestamp:   1700000001,
				Payload:     []byte{0x01, 0x02, 0xff},
			},
		},
		{
			name: "sendack",
			f: &frame.SendackPacket{
				MessageID:   999888777,
				MessageSeq:  42,
				ClientMsgNo: "cmn-42",
				ReasonCode:  frame.ReasonSuccess,
			},
			token: "req-42",
		},
		{
			name:  "pong",
			f:     &frame.PongPacket{},
			token: "req-ping",
		},
		{
			name: "connack",
			f: &frame.ConnackPacket{
				ServerVersion: 6,
				ReasonCode:    frame.ReasonSuccess,
				TimeDiff:      12,
				NodeId:        3,
			},
			token: "req-conn",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := adapter.Encode(sess, tc.f, session.OutboundMeta{ReplyToken: tc.token})
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			msg, err := pkgjsonrpc.FromFrame(tc.token, tc.f)
			if err != nil {
				t.Fatalf("FromFrame: %v", err)
			}
			want, err := json.Marshal(msg)
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("Encode mismatch:\n got: %s\nwant: %s", got, want)
			}
			owned, releaser, err := adapter.EncodeOwned(sess, tc.f, session.OutboundMeta{ReplyToken: tc.token})
			if err != nil {
				t.Fatalf("EncodeOwned: %v", err)
			}
			if !bytes.Equal(owned, want) {
				releaser.ReleasePayload()
				t.Fatalf("EncodeOwned mismatch:\n got: %s\nwant: %s", owned, want)
			}
			releaser.ReleasePayload()
		})
	}
}

func BenchmarkJSONRPCAdapterHotPath(b *testing.B) {
	adapter := New()
	sess := newBenchmarkSession(100)
	if err := adapter.OnOpen(sess); err != nil {
		b.Fatalf("OnOpen: %v", err)
	}
	sendReq := []byte(`{"jsonrpc":"2.0","id":"req-100","method":"send","params":{"header":{"redDot":true},"clientMsgNo":"cmn-100","channelId":"group-bench-100","channelType":2,"payload":{"type":1,"content":"hello world from jsonrpc"}}}`)
	pingReq := []byte(`{"jsonrpc":"2.0","id":"ping-100","method":"ping","params":{}}`)
	recvFrame := &frame.RecvPacket{
		Framer:      frame.Framer{RedDot: true},
		MessageID:   1234567890123,
		MessageSeq:  555,
		ClientMsgNo: "cmn-555",
		FromUID:     "u-sender-01",
		ChannelID:   "group-bench-100",
		ChannelType: 2,
		Timestamp:   1712345678,
		Payload:     []byte(`{"type":1,"content":"hello world from jsonrpc"}`),
	}
	sendAckFrame := &frame.SendackPacket{
		MessageID:   1234567890123,
		MessageSeq:  555,
		ClientMsgNo: "cmn-555",
		ReasonCode:  frame.ReasonSuccess,
	}

	b.Run("Decode_Send", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			frames, consumed, err := adapter.Decode(sess, sendReq)
			if err != nil || len(frames) != 1 || consumed != len(sendReq) {
				b.Fatalf("Decode = (%d, %d, %v)", len(frames), consumed, err)
			}
			_ = adapter.TakeReplyTokens(sess, 1)
		}
	})

	b.Run("Decode_Ping", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			frames, consumed, err := adapter.Decode(sess, pingReq)
			if err != nil || len(frames) != 1 || consumed != len(pingReq) {
				b.Fatalf("Decode = (%d, %d, %v)", len(frames), consumed, err)
			}
			_ = adapter.TakeReplyTokens(sess, 1)
		}
	})

	b.Run("Encode_RecvJSON", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			out, err := adapter.Encode(sess, recvFrame, session.OutboundMeta{})
			if err != nil || len(out) == 0 {
				b.Fatalf("Encode = (%d, %v)", len(out), err)
			}
		}
	})

	b.Run("Encode_SendAck", func(b *testing.B) {
		meta := session.OutboundMeta{ReplyToken: "req-100"}
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			out, err := adapter.Encode(sess, sendAckFrame, meta)
			if err != nil || len(out) == 0 {
				b.Fatalf("Encode = (%d, %v)", len(out), err)
			}
		}
	})

	b.Run("EncodeOwned_RecvJSON", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			out, rel, err := adapter.EncodeOwned(sess, recvFrame, session.OutboundMeta{})
			if err != nil || len(out) == 0 {
				b.Fatalf("EncodeOwned = (%d, %v)", len(out), err)
			}
			rel.ReleasePayload()
		}
	})

	b.Run("EncodeOwned_SendAck", func(b *testing.B) {
		meta := session.OutboundMeta{ReplyToken: "req-100"}
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			out, rel, err := adapter.EncodeOwned(sess, sendAckFrame, meta)
			if err != nil || len(out) == 0 {
				b.Fatalf("EncodeOwned = (%d, %v)", len(out), err)
			}
			rel.ReleasePayload()
		}
	})

	b.Run("DecodeInto_Send", func(b *testing.B) {
		var dst [4]frame.Frame
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			frames, consumed, err := adapter.DecodeInto(sess, sendReq, dst[:0])
			if err != nil || len(frames) != 1 || consumed != len(sendReq) {
				b.Fatalf("DecodeInto = (%d, %d, %v)", len(frames), consumed, err)
			}
			_ = adapter.TakeReplyTokens(sess, 1)
		}
	})
}
