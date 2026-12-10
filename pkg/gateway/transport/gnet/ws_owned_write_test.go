package gnet

import (
	"bytes"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/gateway/transport"
	gnetv2 "github.com/panjf2000/gnet/v2"
)

type failingWritevTestConn struct {
	allocTestGnetConn
	writevErr error
}

func (c *failingWritevTestConn) AsyncWritev(bs [][]byte, callback gnetv2.AsyncCallback) error {
	c.lastAsyncWritev = bs
	return c.writevErr
}

type countingReleaser struct {
	releases atomic.Int32
}

func (r *countingReleaser) ReleasePayload() {
	r.releases.Add(1)
}

func TestStateConnWriteWebSocketMessageOwnedLifecycle(t *testing.T) {
	t.Run("steady_state_zero_alloc_small_and_large", func(t *testing.T) {
		raw := &allocTestGnetConn{autoAsyncCallback: true}
		state := &connState{
			raw:              raw,
			maxOutboundBytes: 1 << 20,
			runtime: &listenerRuntime{opts: transport.ListenerOptions{
				Network: "websocket",
			}},
		}
		raw.ctx = state
		conn := &stateConn{state: state}
		rel := &countingReleaser{}

		for _, tc := range []struct {
			name    string
			payload []byte
			msgType transport.WebSocketMessageType
			wantOp  byte
		}{
			{name: "small_text", payload: []byte(`{"jsonrpc":"2.0","id":"1","result":null}`), msgType: transport.WebSocketMessageText, wantOp: wsOpcodeText},
			{name: "large_binary", payload: bytes.Repeat([]byte("b"), 2048), msgType: transport.WebSocketMessageBinary, wantOp: wsOpcodeBinary},
		} {
			t.Run(tc.name, func(t *testing.T) {
				raw.autoAsyncCallback = false
				rel.releases.Store(0)
				if err := conn.WriteWebSocketMessageOwned(tc.payload, tc.msgType, rel); err != nil {
					t.Fatalf("warmup WriteWebSocketMessageOwned(): %v", err)
				}
				if got := rel.releases.Load(); got != 0 {
					t.Fatalf("pre-callback releases = %d, want 0", got)
				}
				if len(raw.lastAsyncWritev) != 2 {
					t.Fatalf("AsyncWritev bufs = %d, want 2", len(raw.lastAsyncWritev))
				}
				decoded, _, err := decodeWSFrame(bytes.Join(raw.lastAsyncWritev, nil))
				if err != nil {
					t.Fatalf("decodeWSFrame: %v", err)
				}
				if decoded.opcode != tc.wantOp || !bytes.Equal(decoded.payload, tc.payload) {
					t.Fatalf("decoded = (op=%d len=%d), want (op=%d len=%d)", decoded.opcode, len(decoded.payload), tc.wantOp, len(tc.payload))
				}
				if err := releaseOutboundWriteCallback(raw, nil); err != nil {
					t.Fatalf("releaseOutboundWriteCallback: %v", err)
				}
				if got := rel.releases.Load(); got != 1 {
					t.Fatalf("post-callback releases = %d, want 1", got)
				}

				raw.autoAsyncCallback = true
				allocs := testing.AllocsPerRun(500, func() {
					if err := conn.WriteWebSocketMessageOwned(tc.payload, tc.msgType, rel); err != nil {
						panic(err)
					}
				})
				if allocs != 0 {
					t.Fatalf("WriteWebSocketMessageOwned allocs = %.0f, want 0", allocs)
				}
			})
		}
	})

	t.Run("closing_and_outbound_overflow_release_synchronously", func(t *testing.T) {
		raw := &allocTestGnetConn{}
		state := &connState{
			raw:              raw,
			maxOutboundBytes: 16,
			runtime: &listenerRuntime{opts: transport.ListenerOptions{
				Network: "websocket",
			}},
		}
		raw.ctx = state
		conn := &stateConn{state: state}

		// Outbound overflow rejects before AsyncWritev and releases payload once.
		relOverflow := &countingReleaser{}
		err := conn.WriteWebSocketMessageOwned(bytes.Repeat([]byte("z"), 64), transport.WebSocketMessageText, relOverflow)
		if !errors.Is(err, transport.ErrOutboundBytesExceeded) {
			t.Fatalf("overflow err = %v, want ErrOutboundBytesExceeded", err)
		}
		if got := relOverflow.releases.Load(); got != 1 {
			t.Fatalf("overflow releases = %d, want 1", got)
		}

		// Physical close fence rejects before AsyncWritev and releases payload once.
		state.closeReceipt.Store(&physicalCloseReceipt{})
		relClosing := &countingReleaser{}
		err = conn.WriteWebSocketMessageOwned([]byte("hi"), transport.WebSocketMessageText, relClosing)
		if !errors.Is(err, transport.ErrConnectionClosing) {
			t.Fatalf("closing err = %v, want ErrConnectionClosing", err)
		}
		if got := relClosing.releases.Load(); got != 1 {
			t.Fatalf("closing releases = %d, want 1", got)
		}
	})

	t.Run("ambiguous_async_writev_error_keeps_ownership_until_callback_and_fences_next", func(t *testing.T) {
		triggerErr := errors.New("gnet wake failed")
		raw := &failingWritevTestConn{writevErr: triggerErr}
		state := &connState{
			raw: raw,
			runtime: &listenerRuntime{opts: transport.ListenerOptions{
				Network: "websocket",
			}},
		}
		raw.ctx = state
		conn := &stateConn{state: state}

		relFirst := &countingReleaser{}
		err := conn.WriteWebSocketMessageOwned([]byte("first"), transport.WebSocketMessageText, relFirst)
		if !errors.Is(err, triggerErr) {
			t.Fatalf("first err = %v, want %v", err, triggerErr)
		}
		if got := relFirst.releases.Load(); got != 0 {
			t.Fatalf("ambiguous error released payload prematurely: %d", got)
		}

		// Subsequent submission is rejected before queueing and released synchronously.
		relSecond := &countingReleaser{}
		err = conn.WriteWebSocketMessageOwned([]byte("second"), transport.WebSocketMessageText, relSecond)
		if !errors.Is(err, triggerErr) {
			t.Fatalf("second err = %v, want %v", err, triggerErr)
		}
		if got := relSecond.releases.Load(); got != 1 {
			t.Fatalf("fenced submission releases = %d, want 1", got)
		}

		// When the queued callback eventually runs, first payload is released once.
		if err := releaseOutboundWriteCallback(raw, triggerErr); err != nil {
			t.Fatalf("callback err = %v", err)
		}
		if got := relFirst.releases.Load(); got != 1 {
			t.Fatalf("post-callback first releases = %d, want 1", got)
		}
	})

	t.Run("write_owned_on_websocket_releases_releaser", func(t *testing.T) {
		raw := &allocTestGnetConn{autoAsyncCallback: true}
		state := &connState{
			raw: raw,
			runtime: &listenerRuntime{opts: transport.ListenerOptions{
				Network: "websocket",
			}},
		}
		raw.ctx = state
		conn := &stateConn{state: state}
		rel := &countingReleaser{}
		if err := conn.WriteOwned([]byte("via-write-owned"), rel); err != nil {
			t.Fatalf("WriteOwned: %v", err)
		}
		if got := rel.releases.Load(); got != 1 {
			t.Fatalf("WriteOwned on websocket releases = %d, want 1", got)
		}
	})
}

func BenchmarkStateConnWriteWebSocketOwned(b *testing.B) {
	for _, tc := range []struct {
		name    string
		payload []byte
	}{
		{name: "small_64B", payload: bytes.Repeat([]byte("a"), 64)},
		{name: "large_2048B", payload: bytes.Repeat([]byte("b"), 2048)},
	} {
		b.Run(tc.name, func(b *testing.B) {
			raw := &allocTestGnetConn{autoAsyncCallback: true}
			state := &connState{
				raw:              raw,
				maxOutboundBytes: 1 << 20,
				runtime: &listenerRuntime{opts: transport.ListenerOptions{
					Network: "websocket",
				}},
			}
			raw.ctx = state
			conn := &stateConn{state: state}
			rel := &countingReleaser{}

			b.SetBytes(int64(len(tc.payload)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := conn.WriteWebSocketMessageOwned(tc.payload, transport.WebSocketMessageText, rel); err != nil {
					b.Fatalf("WriteWebSocketMessageOwned: %v", err)
				}
			}
		})
	}
}
