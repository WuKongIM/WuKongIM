package core

import (
	"bytes"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/gateway/protocol/wsmux"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/transport"
	gatewaytypes "github.com/WuKongIM/WuKongIM/pkg/gateway/types"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

type benchWSConn struct {
	lastType   transport.WebSocketMessageType
	lastLen    int
	ownedCalls int
	writeErr   error
}

func (c *benchWSConn) ID() uint64                 { return 77 }
func (c *benchWSConn) Close() error               { return nil }
func (c *benchWSConn) LocalAddr() string          { return "127.0.0.1:5200" }
func (c *benchWSConn) RemoteAddr() string         { return "127.0.0.1:40001" }
func (c *benchWSConn) Write(payload []byte) error { c.lastLen = len(payload); return c.writeErr }
func (c *benchWSConn) WriteWebSocketMessage(payload []byte, messageType transport.WebSocketMessageType) error {
	c.lastType = messageType
	c.lastLen = len(payload)
	return c.writeErr
}
func (c *benchWSConn) WriteWebSocketMessageOwned(payload []byte, messageType transport.WebSocketMessageType, releaser transport.OwnedPayloadReleaser) error {
	c.ownedCalls++
	c.lastType = messageType
	c.lastLen = len(payload)
	if releaser != nil {
		releaser.ReleasePayload()
	}
	return c.writeErr
}

func TestServerEncodeAndWriteOwnedWebSocketContracts(t *testing.T) {
	mux := wsmux.New()
	for _, tc := range []struct {
		proto    string
		wantType transport.WebSocketMessageType
	}{
		{proto: "jsonrpc", wantType: transport.WebSocketMessageText},
		{proto: "wkproto", wantType: transport.WebSocketMessageBinary},
	} {
		t.Run(tc.proto, func(t *testing.T) {
			sess := session.New(session.Config{ID: 88})
			sess.SetValue(gatewaytypes.SessionValueProtocolName, tc.proto)
			sess.SetValue(gatewaytypes.SessionValueProtocolVersion, uint8(frame.LatestVersion))
			conn := &benchWSConn{}
			srv := &Server{}
			state := &sessionState{
				server:  srv,
				conn:    conn,
				session: sess,
				listener: &listenerRuntime{
					options: gatewaytypes.ListenerOptions{
						Network:  "websocket",
						Protocol: wsmux.Name,
					},
					adapter: mux,
				},
				closedCh: make(chan struct{}),
			}
			if err := srv.encodeAndWrite(state, &frame.SendackPacket{MessageID: 1, MessageSeq: 2, ReasonCode: frame.ReasonSuccess}, session.OutboundMeta{ReplyToken: "r1"}); err != nil {
				t.Fatalf("encodeAndWrite: %v", err)
			}
			if err := srv.writeImmediateFrame(state, "p1", &frame.PongPacket{}); err != nil {
				t.Fatalf("writeImmediateFrame: %v", err)
			}
			if conn.ownedCalls != 2 || conn.lastType != tc.wantType || conn.lastLen == 0 {
				t.Fatalf("ownedCalls=%d lastType=%v lastLen=%d", conn.ownedCalls, conn.lastType, conn.lastLen)
			}
		})
	}
}

func BenchmarkServerWebSocketEncodeAndWrite(b *testing.B) {
	mux := wsmux.New()
	smallRecv := &frame.RecvPacket{
		Framer:      frame.Framer{RedDot: true},
		MessageID:   1234567890123,
		MessageSeq:  42,
		ClientMsgNo: "cmn-42",
		FromUID:     "u-sender-01",
		ChannelID:   "group-bench-01",
		ChannelType: 2,
		Timestamp:   1712345678,
		Payload:     []byte(`{"type":1,"content":"hello websocket"}`),
	}
	largeRecv := &frame.RecvPacket{
		Framer:      frame.Framer{RedDot: true},
		MessageID:   1234567890124,
		MessageSeq:  43,
		ClientMsgNo: "cmn-43",
		FromUID:     "u-sender-01",
		ChannelID:   "group-bench-01",
		ChannelType: 2,
		Timestamp:   1712345678,
		Payload:     bytes.Repeat([]byte("a"), 1536),
	}
	sendAck := &frame.SendackPacket{
		MessageID:   1234567890123,
		MessageSeq:  42,
		ClientMsgNo: "cmn-42",
		ReasonCode:  frame.ReasonSuccess,
	}
	pong := &frame.PongPacket{}

	for _, proto := range []string{"jsonrpc", "wkproto"} {
		sess := session.New(session.Config{ID: 77})
		sess.SetValue(gatewaytypes.SessionValueProtocolName, proto)
		sess.SetValue(gatewaytypes.SessionValueProtocolVersion, uint8(frame.LatestVersion))
		conn := &benchWSConn{}
		srv := &Server{}
		state := &sessionState{
			server:  srv,
			conn:    conn,
			session: sess,
			listener: &listenerRuntime{
				options: gatewaytypes.ListenerOptions{
					Network:  "websocket",
					Protocol: wsmux.Name,
				},
				adapter: mux,
			},
			closedCh: make(chan struct{}),
		}

		b.Run(proto+"/recv_small", func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if err := srv.encodeAndWrite(state, smallRecv, session.OutboundMeta{}); err != nil {
					b.Fatalf("encodeAndWrite: %v", err)
				}
			}
		})
		b.Run(proto+"/recv_large_1536B", func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if err := srv.encodeAndWrite(state, largeRecv, session.OutboundMeta{}); err != nil {
					b.Fatalf("encodeAndWrite: %v", err)
				}
			}
		})
		b.Run(proto+"/sendack", func(b *testing.B) {
			meta := session.OutboundMeta{ReplyToken: "req-42"}
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if err := srv.encodeAndWrite(state, sendAck, meta); err != nil {
					b.Fatalf("encodeAndWrite: %v", err)
				}
			}
		})
		b.Run(proto+"/immediate_pong", func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if err := srv.writeImmediateFrame(state, "ping-1", pong); err != nil {
					b.Fatalf("writeImmediateFrame: %v", err)
				}
			}
		})
	}
}
