package core

import (
	"sync"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/transport"
	gatewaytypes "github.com/WuKongIM/WuKongIM/pkg/gateway/types"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

type deferrableRecordingConn struct {
	ownedObservedRecordingConn
	defMu           sync.Mutex
	ownedCalls      int
	deferrableCalls int
	wsOwnedCalls    int
}

func (c *deferrableRecordingConn) WriteOwned(data []byte, releaser transport.OwnedPayloadReleaser) error {
	c.defMu.Lock()
	c.ownedCalls++
	c.defMu.Unlock()
	return c.ownedObservedRecordingConn.WriteOwned(data, releaser)
}

func (c *deferrableRecordingConn) WriteOwnedDeferrable(data []byte, releaser transport.OwnedPayloadReleaser) error {
	c.defMu.Lock()
	c.deferrableCalls++
	c.defMu.Unlock()
	if releaser != nil {
		releaser.ReleasePayload()
	}
	return c.Write(data)
}

func (c *deferrableRecordingConn) WriteWebSocketMessageOwned(data []byte, _ transport.WebSocketMessageType, releaser transport.OwnedPayloadReleaser) error {
	c.defMu.Lock()
	c.wsOwnedCalls++
	c.defMu.Unlock()
	if releaser != nil {
		releaser.ReleasePayload()
	}
	return c.Write(data)
}

// TestServerEncodeAndWriteDeferrableRecvOptContract defines all failure modes
// for routing TCP RECV pushes onto transport.DeferrableOwnedWriter:
//  1. TCP frame.RECV uses DeferrableOwnedWriter.WriteOwnedDeferrable when
//     supported and falls back to OwnedWriter.WriteOwned when unsupported.
//  2. Latency-sensitive TCP frames (SENDACK, CONNACK, PINGRESP, DISCONNECT)
//     NEVER call WriteOwnedDeferrable — they strictly use OwnedObservedWriter
//     (observed SENDACK) or OwnedWriter (urgent).
//  3. WebSocket frame.RECV stays on OwnedWebSocketMessageWriter.
func TestServerEncodeAndWriteDeferrableRecvOptContract(t *testing.T) {
	var _ transport.DeferrableOwnedWriter = (*deferrableRecordingConn)(nil)

	t.Run("tcp_recv_uses_deferrable_and_urgent_frames_never_do", func(t *testing.T) {
		obs := &recordingTransportWriteObserver{}
		adapter := &ownedStaticEncodeAdapter{staticEncodeAdapter: staticEncodeAdapter{encoded: []byte("frame")}}
		conn := &deferrableRecordingConn{}
		srv := &Server{options: gatewaytypes.Options{Observer: obs}}
		state := &sessionState{
			server:  srv,
			conn:    conn,
			session: session.New(session.Config{ID: 11}),
			listener: &listenerRuntime{
				options: gatewaytypes.ListenerOptions{Name: "tcp-wk", Network: "tcp"},
				adapter: adapter,
			},
			closedCh: make(chan struct{}),
		}

		if err := srv.encodeAndWrite(state, &frame.RecvPacket{MessageID: 1, ChannelID: "c1", ChannelType: 2}, session.OutboundMeta{}); err != nil {
			t.Fatalf("encodeAndWrite(RECV): %v", err)
		}
		if conn.deferrableCalls != 1 || conn.ownedCalls != 0 || conn.ownedObsCalls != 0 {
			t.Fatalf("after RECV: deferrable=%d owned=%d observed=%d, want 1/0/0",
				conn.deferrableCalls, conn.ownedCalls, conn.ownedObsCalls)
		}

		if err := srv.encodeAndWrite(state, &frame.SendackPacket{ClientSeq: 1, ReasonCode: frame.ReasonSuccess}, session.OutboundMeta{}); err != nil {
			t.Fatalf("encodeAndWrite(SENDACK): %v", err)
		}
		conn.finishAll(nil)
		if conn.deferrableCalls != 1 || conn.ownedObsCalls != 1 {
			t.Fatalf("after SENDACK: deferrable=%d observed=%d, want 1/1", conn.deferrableCalls, conn.ownedObsCalls)
		}

		urgentFrames := []frame.Frame{
			&frame.ConnackPacket{ReasonCode: frame.ReasonSuccess},
			&frame.PongPacket{},
			&frame.DisconnectPacket{ReasonCode: frame.ReasonConnectKick},
		}
		for _, uf := range urgentFrames {
			if err := srv.encodeAndWrite(state, uf, session.OutboundMeta{}); err != nil {
				t.Fatalf("encodeAndWrite(%v): %v", uf.GetFrameType(), err)
			}
		}
		if conn.deferrableCalls != 1 || conn.ownedCalls != len(urgentFrames) {
			t.Fatalf("after urgent frames: deferrable=%d owned=%d, want 1/%d",
				conn.deferrableCalls, conn.ownedCalls, len(urgentFrames))
		}
		if got := adapter.releases.Load(); got != int64(2+len(urgentFrames)) {
			t.Fatalf("releaser calls = %d, want %d", got, 2+len(urgentFrames))
		}
	})

	t.Run("tcp_recv_falls_back_to_owned_writer_when_deferrable_absent", func(t *testing.T) {
		adapter := &ownedStaticEncodeAdapter{staticEncodeAdapter: staticEncodeAdapter{encoded: []byte("recv")}}
		conn := &ownedObservedRecordingConn{}
		srv := &Server{}
		state := &sessionState{
			server:  srv,
			conn:    conn,
			session: session.New(session.Config{ID: 12}),
			listener: &listenerRuntime{
				options: gatewaytypes.ListenerOptions{Name: "tcp-wk", Network: "tcp"},
				adapter: adapter,
			},
			closedCh: make(chan struct{}),
		}

		if err := srv.encodeAndWrite(state, &frame.RecvPacket{MessageID: 2}, session.OutboundMeta{}); err != nil {
			t.Fatalf("encodeAndWrite(RECV fallback): %v", err)
		}
		if adapter.releases.Load() != 1 {
			t.Fatalf("releases = %d, want 1", adapter.releases.Load())
		}
	})

	t.Run("websocket_recv_stays_on_ws_owned_writer", func(t *testing.T) {
		adapter := &ownedStaticEncodeAdapter{staticEncodeAdapter: staticEncodeAdapter{encoded: []byte("ws-recv")}}
		conn := &deferrableRecordingConn{}
		srv := &Server{}
		state := &sessionState{
			server:  srv,
			conn:    conn,
			session: session.New(session.Config{ID: 13}),
			listener: &listenerRuntime{
				options: gatewaytypes.ListenerOptions{Name: "ws-wk", Network: "websocket", Protocol: "wkproto"},
				adapter: adapter,
			},
			closedCh: make(chan struct{}),
		}

		if err := srv.encodeAndWrite(state, &frame.RecvPacket{MessageID: 3}, session.OutboundMeta{}); err != nil {
			t.Fatalf("encodeAndWrite(WS RECV): %v", err)
		}
		if conn.wsOwnedCalls != 1 || conn.deferrableCalls != 0 {
			t.Fatalf("WS RECV: wsOwned=%d deferrable=%d, want 1/0", conn.wsOwnedCalls, conn.deferrableCalls)
		}
	})
}
