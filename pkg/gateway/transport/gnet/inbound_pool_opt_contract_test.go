package gnet

import (
	"bytes"
	"errors"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/gateway/transport"
)

func TestEnqueueCopiedDataPoolingIsolationAndBackpressure(t *testing.T) {
	t.Parallel()

	var received [][]byte
	handler := &contractSliceCopyHandler{onData: func(data []byte) {
		received = append(received, append([]byte(nil), data...))
	}}
	rt := &listenerRuntime{handler: handler, active: true}
	state := &connState{
		runtime:         rt,
		maxPendingBytes: 20 << 10,
	}
	state.transport = &stateConn{state: state}

	// Enqueue mixed sizes: 0B, small 18B (RECVACK), medium 1.2KiB (SEND), large 12KiB (>8KiB pool cap).
	inputs := [][]byte{
		bytes.Repeat([]byte{0x11}, 18),
		bytes.Repeat([]byte{0x22}, 1200),
		bytes.Repeat([]byte{0x33}, 12<<10),
		bytes.Repeat([]byte{0x44}, 18),
	}
	var want [][]byte
	for _, in := range inputs {
		src := append([]byte(nil), in...)
		want = append(want, append([]byte(nil), in...))
		if !state.enqueueCopiedDataWithOpcode(0, src) {
			t.Fatalf("enqueueCopiedDataWithOpcode(len=%d) failed", len(src))
		}
		// Immediately clobber source slice (simulating gnet buffer reuse).
		for i := range src {
			src[i] = 0xAA
		}
	}

	// Exceeding maxPendingBytes must be rejected without corrupting queued events.
	oversize := make([]byte, 16<<10)
	if state.enqueueCopiedDataWithOpcode(0, oversize) {
		t.Fatal("expected oversize enqueue to be rejected")
	}

	// Drain all queued events.
	for {
		ev, ok := state.nextEvent()
		if !ok {
			break
		}
		state.handleEvent(ev)
	}
	if state.pendingBytes != 0 {
		t.Fatalf("pendingBytes = %d, want 0", state.pendingBytes)
	}
	if len(received) != len(want) {
		t.Fatalf("received = %d, want %d", len(received), len(want))
	}
	for i := range want {
		if !bytes.Equal(received[i], want[i]) {
			t.Fatalf("event[%d] data mismatch (len=%d want=%d)", i, len(received[i]), len(want[i]))
		}
	}

	// Verify fail() cleans up queued pooled events without panicking or leaking pendingBytes.
	state2 := &connState{runtime: rt, maxPendingBytes: 4096}
	state2.transport = &stateConn{state: state2}
	if !state2.enqueueCopiedDataWithOpcode(0, []byte("short-frame")) {
		t.Fatal("enqueue failed")
	}
	state2.fail(errors.New("boom"))
	if state2.pendingBytes != 0 {
		t.Fatalf("pendingBytes after fail = %d, want 0", state2.pendingBytes)
	}
}

type contractSliceCopyHandler struct {
	onData func([]byte)
}

func (h *contractSliceCopyHandler) OnOpen(transport.Conn) error { return nil }
func (h *contractSliceCopyHandler) OnData(_ transport.Conn, data []byte) error {
	h.onData(data)
	return nil
}
func (h *contractSliceCopyHandler) OnClose(transport.Conn, error) {}

func BenchmarkEnqueueAndReleaseCopiedDataSmall(b *testing.B) {
	handler := &contractSliceCopyHandler{onData: func([]byte) {}}
	rt := &listenerRuntime{handler: handler, active: true}
	state := &connState{runtime: rt, maxPendingBytes: 1 << 20}
	state.transport = &stateConn{state: state}
	payload := bytes.Repeat([]byte{0x5a}, 18)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if !state.enqueueCopiedDataWithOpcode(0, payload) {
			b.Fatal("enqueue failed")
		}
		ev, _ := state.nextEvent()
		state.handleEvent(ev)
	}
}
