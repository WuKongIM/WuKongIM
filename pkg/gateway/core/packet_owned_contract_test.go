package core

import (
	"bytes"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/gateway/protocol"
	mqttadapter "github.com/WuKongIM/WuKongIM/pkg/gateway/protocol/mqtt"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/transport"
	gt "github.com/WuKongIM/WuKongIM/pkg/gateway/types"
	wire "github.com/WuKongIM/WuKongIM/pkg/protocol/mqtt"
	"github.com/stretchr/testify/require"
)

type trackingOwnedPacketConn struct {
	id           uint64
	writeErr     error
	tcpCalls     int
	wsCalls      int
	lastMsgType  transport.WebSocketMessageType
	lastWritten  []byte
	releasesSeen atomic.Int32
}

func (c *trackingOwnedPacketConn) ID() uint64         { return c.id }
func (c *trackingOwnedPacketConn) RemoteAddr() string { return "127.0.0.1:1883" }
func (c *trackingOwnedPacketConn) LocalAddr() string  { return "127.0.0.1:1883" }
func (c *trackingOwnedPacketConn) Write(data []byte) error {
	c.lastWritten = append(c.lastWritten[:0], data...)
	return c.writeErr
}
func (c *trackingOwnedPacketConn) Close() error { return nil }
func (c *trackingOwnedPacketConn) WriteOwned(data []byte, releaser transport.OwnedPayloadReleaser) error {
	c.tcpCalls++
	c.lastWritten = append(c.lastWritten[:0], data...)
	if releaser != nil {
		releaser.ReleasePayload()
		c.releasesSeen.Add(1)
	}
	return c.writeErr
}
func (c *trackingOwnedPacketConn) WriteWebSocketMessageOwned(data []byte, messageType transport.WebSocketMessageType, releaser transport.OwnedPayloadReleaser) error {
	c.wsCalls++
	c.lastMsgType = messageType
	c.lastWritten = append(c.lastWritten[:0], data...)
	if releaser != nil {
		releaser.ReleasePayload()
		c.releasesSeen.Add(1)
	}
	return c.writeErr
}

type trackingReleaser struct {
	released atomic.Int32
}

func (r *trackingReleaser) ReleasePayload() { r.released.Add(1) }

type trackingOwnedPacketAdapter struct {
	*mqttadapter.Adapter
	lastReleaser *trackingReleaser
}

func (a *trackingOwnedPacketAdapter) EncodePacketOwned(sess session.Session, value any, meta session.OutboundMeta) ([]byte, transport.OwnedPayloadReleaser, error) {
	out, rel, err := a.Adapter.EncodePacketOwned(sess, value, meta)
	if err != nil {
		return nil, nil, err
	}
	copied := bytes.Clone(out)
	if rel != nil {
		rel.ReleasePayload()
	}
	tr := &trackingReleaser{}
	a.lastReleaser = tr
	return copied, tr, nil
}

var _ protocol.PacketAdapter = (*trackingOwnedPacketAdapter)(nil)

type recordingFrameObserver struct {
	outEvents []gt.FrameEvent
}

func (*recordingFrameObserver) OnConnectionOpen(gt.ConnectionEvent)  {}
func (*recordingFrameObserver) OnConnectionClose(gt.ConnectionEvent) {}
func (*recordingFrameObserver) OnAuth(gt.AuthEvent)                  {}
func (*recordingFrameObserver) OnFrameIn(gt.FrameEvent)              {}
func (o *recordingFrameObserver) OnFrameOut(ev gt.FrameEvent) {
	o.outEvents = append(o.outEvents, ev)
}
func (*recordingFrameObserver) OnFrameHandled(gt.FrameHandleEvent) {}

func TestEncodeAndWritePacketOwnedTCPAndWebSocketContracts(t *testing.T) {
	pub := &wire.Publish{
		Topic:    "wk/v1/groups/Z3JvdXA/messages",
		QoS:      1,
		PacketID: 11,
		Payload:  []byte("owned-packet-payload"),
	}
	wantBytes, err := wire.Encode(pub, wire.Limits{})
	require.NoError(t, err)

	t.Run("TCP uses WriteOwned and records OnFrameOut only on success", func(t *testing.T) {
		adapter := &trackingOwnedPacketAdapter{Adapter: mqttadapter.New(wire.Limits{})}
		conn := &trackingOwnedPacketConn{id: 1}
		obs := &recordingFrameObserver{}
		srv := &Server{
			options: gt.Options{
				DefaultSession: gt.SessionOptions{MaxOutboundBytes: 4096},
				Observer:       obs,
			},
		}
		state := &sessionState{
			conn:     conn,
			session:  session.New(session.Config{ID: 1}),
			listener: &listenerRuntime{packetAdapter: adapter, options: gt.ListenerOptions{Name: "mqtt-tcp", Network: "tcp"}},
		}
		require.NoError(t, srv.encodeAndWritePacket(state, pub, session.OutboundMeta{}))
		require.Equal(t, 1, conn.tcpCalls)
		require.Zero(t, conn.wsCalls)
		require.Equal(t, wantBytes, conn.lastWritten)
		require.Equal(t, int32(1), adapter.lastReleaser.released.Load())
		require.Len(t, obs.outEvents, 1)
		require.Equal(t, "PUBLISH", obs.outEvents[0].FrameType)
		require.Equal(t, len(wantBytes), obs.outEvents[0].Bytes)

		// On write error, OnFrameOut must NOT fire and releaser is still invoked.
		conn.writeErr = errors.New("broken pipe")
		require.Error(t, srv.encodeAndWritePacket(state, pub, session.OutboundMeta{}))
		require.Equal(t, int32(1), adapter.lastReleaser.released.Load())
		require.Len(t, obs.outEvents, 1)
	})

	t.Run("WebSocket uses WriteWebSocketMessageOwned with Binary opcode", func(t *testing.T) {
		adapter := &trackingOwnedPacketAdapter{Adapter: mqttadapter.New(wire.Limits{})}
		conn := &trackingOwnedPacketConn{id: 2}
		obs := &recordingFrameObserver{}
		srv := &Server{
			options: gt.Options{
				DefaultSession: gt.SessionOptions{MaxOutboundBytes: 4096},
				Observer:       obs,
			},
		}
		state := &sessionState{
			conn:     conn,
			session:  session.New(session.Config{ID: 2}),
			listener: &listenerRuntime{packetAdapter: adapter, webSocket: adapter.WebSocketPolicy(), options: gt.ListenerOptions{Name: "mqtt-ws", Network: "websocket"}},
		}
		require.NoError(t, srv.encodeAndWritePacket(state, pub, session.OutboundMeta{}))
		require.Zero(t, conn.tcpCalls)
		require.Equal(t, 1, conn.wsCalls)
		require.Equal(t, transport.WebSocketMessageBinary, conn.lastMsgType)
		require.Equal(t, wantBytes, conn.lastWritten)
		require.Equal(t, int32(1), adapter.lastReleaser.released.Load())
		require.Len(t, obs.outEvents, 1)
		require.Equal(t, len(wantBytes), obs.outEvents[0].Bytes)
	})

	t.Run("MaxOutboundBytes exceeded releases pooled payload before returning error", func(t *testing.T) {
		adapter := &trackingOwnedPacketAdapter{Adapter: mqttadapter.New(wire.Limits{})}
		conn := &trackingOwnedPacketConn{id: 3}
		obs := &recordingFrameObserver{}
		srv := &Server{
			options: gt.Options{
				DefaultSession: gt.SessionOptions{MaxOutboundBytes: len(wantBytes) - 1},
				Observer:       obs,
			},
		}
		state := &sessionState{
			conn:     conn,
			session:  session.New(session.Config{ID: 3}),
			listener: &listenerRuntime{packetAdapter: adapter, options: gt.ListenerOptions{Name: "mqtt-tcp", Network: "tcp"}},
		}
		err := srv.encodeAndWritePacket(state, pub, session.OutboundMeta{})
		require.ErrorIs(t, err, transport.ErrOutboundBytesExceeded)
		require.Zero(t, conn.tcpCalls)
		require.Equal(t, int32(1), adapter.lastReleaser.released.Load())
		require.Empty(t, obs.outEvents)
	})
}
