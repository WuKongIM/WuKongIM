package codec

import (
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/stretchr/testify/require"
)

// TestWKProtoPingPongSingletonOptContract defines all failure modes for
// returning immutable canonical PingPacket/PongPacket singletons in
// WKProto.decodeFrame before implementation:
//  1. Canonical 1-byte PING and PONG frames decode to valid *frame.PingPacket
//     and *frame.PongPacket with n=1, zero flags, and 0 allocs/op.
//  2. Non-canonical PING/PONG header bytes with flag bits set (e.g. NoPersist)
//     preserve exact Framer flags on a fresh packet without mutating the
//     canonical singleton.
func TestWKProtoPingPongSingletonOptContract(t *testing.T) {
	p := New()

	pingWire := []byte{byte(frame.PING) << 4}
	pongWire := []byte{byte(frame.PONG) << 4}

	const protoVersion uint8 = 4
	fPing, n, err := p.DecodeFrame(pingWire, protoVersion)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	pingPkt, ok := fPing.(*frame.PingPacket)
	require.True(t, ok, "got %T, want *frame.PingPacket", fPing)
	require.Equal(t, frame.PING, pingPkt.GetFrameType())
	require.False(t, pingPkt.NoPersist)

	fPong, n, err := p.DecodeFrameDetached(pongWire, protoVersion)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	pongPkt, ok := fPong.(*frame.PongPacket)
	require.True(t, ok, "got %T, want *frame.PongPacket", fPong)
	require.Equal(t, frame.PONG, pongPkt.GetFrameType())
	require.False(t, pongPkt.NoPersist)

	// Non-canonical flagged PING/PONG preserves flags independently.
	flaggedPingWire := []byte{(byte(frame.PING) << 4) | 0x01}
	fFlagged, n, err := p.DecodeFrame(flaggedPingWire, protoVersion)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	flaggedPkt, ok := fFlagged.(*frame.PingPacket)
	require.True(t, ok)
	require.True(t, flaggedPkt.NoPersist)
	require.False(t, pingPkt.NoPersist, "flagged decode must not pollute canonical singleton")

	if !raceEnabled {
		pingAllocs := testing.AllocsPerRun(200, func() {
			f, size, derr := p.DecodeFrame(pingWire, protoVersion)
			if derr != nil || size != 1 || f.GetFrameType() != frame.PING {
				t.Fatalf("unexpected ping decode: f=%v size=%d err=%v", f, size, derr)
			}
		})
		if pingAllocs != 0 {
			t.Fatalf("DecodeFrame(canonical PING) allocs = %.1f/op, want 0", pingAllocs)
		}
		pongAllocs := testing.AllocsPerRun(200, func() {
			f, size, derr := p.DecodeFrameDetached(pongWire, protoVersion)
			if derr != nil || size != 1 || f.GetFrameType() != frame.PONG {
				t.Fatalf("unexpected pong decode: f=%v size=%d err=%v", f, size, derr)
			}
		})
		if pongAllocs != 0 {
			t.Fatalf("DecodeFrameDetached(canonical PONG) allocs = %.1f/op, want 0", pongAllocs)
		}
	}
}
