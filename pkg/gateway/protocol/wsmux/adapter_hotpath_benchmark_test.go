package wsmux

import (
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	gatewaytypes "github.com/WuKongIM/WuKongIM/pkg/gateway/types"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/codec"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

func BenchmarkWSMuxHotPath(b *testing.B) {
	adapter := New()
	wkCodec := codec.New()

	sendPkt := &frame.SendPacket{
		Framer:      frame.Framer{FrameType: frame.SEND, RedDot: true},
		ClientSeq:   1,
		ClientMsgNo: "cmn-1",
		ChannelID:   "group-1",
		ChannelType: frame.ChannelTypeGroup,
		Payload:     []byte(`{"type":1,"content":"hello"}`),
	}
	wkWire, err := wkCodec.EncodeFrame(sendPkt, frame.LatestVersion)
	if err != nil {
		b.Fatal(err)
	}
	jsonSendWire := []byte(`{"jsonrpc":"2.0","id":"req-1","method":"send","params":{"clientMsgNo":"cmn-1","channelId":"group-1","channelType":2,"payload":{"type":1,"content":"hello"}}}`)
	recvPkt := &frame.RecvPacket{
		Framer:      frame.Framer{FrameType: frame.RECV, RedDot: true},
		MessageID:   1234567890123456,
		MessageSeq:  42,
		ClientMsgNo: "cmn-1",
		Timestamp:   1700000001,
		ChannelID:   "group-1",
		ChannelType: frame.ChannelTypeGroup,
		FromUID:     "u1",
		Payload:     []byte(`{"type":1,"content":"hello"}`),
	}

	b.Run("decode_wkproto_selected", func(b *testing.B) {
		sess := session.New(session.Config{ID: 1})
		sess.SetValue(gatewaytypes.SessionValueProtocolName, "wkproto")
		sess.SetValue(gatewaytypes.SessionValueProtocolVersion, uint8(frame.LatestVersion))
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			frames, n, err := adapter.Decode(sess, wkWire)
			if err != nil || len(frames) != 1 || n != len(wkWire) {
				b.Fatalf("Decode() = (%d, %d, %v)", len(frames), n, err)
			}
		}
	})

	b.Run("decode_jsonrpc_selected", func(b *testing.B) {
		sess := session.New(session.Config{ID: 2})
		sess.SetValue(gatewaytypes.SessionValueProtocolName, "jsonrpc")
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			frames, n, err := adapter.Decode(sess, jsonSendWire)
			if err != nil || len(frames) != 1 || n != len(jsonSendWire) {
				b.Fatalf("Decode() = (%d, %d, %v)", len(frames), n, err)
			}
			_ = adapter.TakeReplyTokens(sess, len(frames))
		}
	})

	b.Run("encode_recv_jsonrpc", func(b *testing.B) {
		sess := session.New(session.Config{ID: 3})
		sess.SetValue(gatewaytypes.SessionValueProtocolName, "jsonrpc")
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			out, err := adapter.Encode(sess, recvPkt, session.OutboundMeta{})
			if err != nil || len(out) == 0 {
				b.Fatalf("Encode() = (%d, %v)", len(out), err)
			}
		}
	})
}
