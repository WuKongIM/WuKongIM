package codec

import (
	"bytes"
	"runtime"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

// TestPopulateSendWithoutMsgKeyAndRecvackPoolOptContract defines all failure
// modes for:
//  1. (*RawSendFrame).PopulateSendPacketWithoutMsgKey omits MsgKey while
//     preserving every other header/string/payload field and cutting allocation
//     bytes vs PopulateSendPacket.
//  2. (*Codec).DecodeRecvackPooled decodes RECVACK frames identically to
//     DecodeFrame, returns an idempotent GC-surviving SendPacketSlabReleaser,
//     and achieves 0 allocs/op in steady state after warmup + runtime.GC().
func TestPopulateSendWithoutMsgKeyAndRecvackPoolOptContract(t *testing.T) {
	c := New()

	// 1. PopulateSendPacketWithoutMsgKey vs PopulateSendPacket.
	sendWire, err := c.EncodeFrame(&frame.SendPacket{
		Setting:     frame.SettingReceiptEnabled,
		MsgKey:      "0123456789abcdef0123456789abcdef",
		ClientSeq:   42,
		ClientMsgNo: "cmn-steady-000000000000000001",
		ChannelID:   "g-hot-channel-001",
		ChannelType: 2,
		Payload:     []byte("encrypted-or-plain"),
	}, frame.LatestVersion)
	if err != nil {
		t.Fatalf("EncodeFrame(SEND): %v", err)
	}
	// Warm ChannelID interner (2-hit admission).
	for i := 0; i < 3; i++ {
		raw, _, matched, decErr := c.DecodeSendRaw(sendWire, frame.LatestVersion)
		if !matched || decErr != nil {
			t.Fatalf("DecodeSendRaw: matched=%v err=%v", matched, decErr)
		}
		var tmp frame.SendPacket
		raw.PopulateSendPacket(&tmp, []byte("p"))
	}

	raw, consumed, matched, err := c.DecodeSendRaw(sendWire, frame.LatestVersion)
	if !matched || err != nil || consumed != len(sendWire) {
		t.Fatalf("DecodeSendRaw = (matched=%v consumed=%d err=%v)", matched, consumed, err)
	}
	var withKey, withoutKey frame.SendPacket
	payload := []byte("plain-body")
	raw.PopulateSendPacket(&withKey, payload)
	raw.PopulateSendPacketWithoutMsgKey(&withoutKey, payload)

	if withoutKey.MsgKey != "" {
		t.Fatalf("PopulateSendPacketWithoutMsgKey MsgKey = %q, want empty", withoutKey.MsgKey)
	}
	if withKey.MsgKey != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("PopulateSendPacket MsgKey = %q, want original", withKey.MsgKey)
	}
	if withoutKey.ClientSeq != withKey.ClientSeq ||
		withoutKey.ClientMsgNo != withKey.ClientMsgNo ||
		withoutKey.ChannelID != withKey.ChannelID ||
		withoutKey.ChannelType != withKey.ChannelType ||
		withoutKey.Setting != withKey.Setting ||
		!bytes.Equal(withoutKey.Payload, withKey.Payload) {
		t.Fatalf("PopulateSendPacketWithoutMsgKey field mismatch:\n got  %+v\n want %+v", withoutKey, withKey)
	}

	// Verify byte savings when MsgKey is omitted.
	var withBuf, withoutBuf frame.SendPacket
	const iters = 1000
	runtime.GC()
	var m1, m2, m3 runtime.MemStats
	runtime.ReadMemStats(&m1)
	for i := 0; i < iters; i++ {
		raw.PopulateSendPacket(&withBuf, payload)
	}
	runtime.ReadMemStats(&m2)
	for i := 0; i < iters; i++ {
		raw.PopulateSendPacketWithoutMsgKey(&withoutBuf, payload)
	}
	runtime.ReadMemStats(&m3)
	withBytes := m2.TotalAlloc - m1.TotalAlloc
	withoutBytes := m3.TotalAlloc - m2.TotalAlloc
	if withoutBytes >= withBytes {
		t.Fatalf("PopulateSendPacketWithoutMsgKey allocated %d B vs PopulateSendPacket %d B, want strictly less", withoutBytes, withBytes)
	}

	// 2. DecodeRecvackPooled: exact decode, idempotent double-release, GC survival, 0 allocs/op.
	recvackWire, err := c.EncodeFrame(&frame.RecvackPacket{
		Framer:     frame.Framer{RedDot: true},
		MessageID:  987654321,
		MessageSeq: 12345,
	}, frame.LatestVersion)
	if err != nil {
		t.Fatalf("EncodeFrame(RECVACK): %v", err)
	}
	pkt, n, matched, rel, err := c.DecodeRecvackPooled(recvackWire, frame.LatestVersion)
	if err != nil || !matched || n != len(recvackWire) || pkt == nil || rel == nil {
		t.Fatalf("DecodeRecvackPooled = (pkt=%v n=%d matched=%v rel=%v err=%v)", pkt, n, matched, rel, err)
	}
	if pkt.MessageID != 987654321 || pkt.MessageSeq != 12345 || !pkt.Framer.RedDot {
		t.Fatalf("decoded RecvackPacket mismatch: %+v", pkt)
	}
	// Idempotent double release.
	rel.ReleaseFrame()
	rel.ReleaseFrame()

	// Must survive GC!
	runtime.GC()
	runtime.GC()
	allocs := testing.AllocsPerRun(200, func() {
		p, n2, m2, r2, e2 := c.DecodeRecvackPooled(recvackWire, frame.LatestVersion)
		if e2 != nil || !m2 || n2 != len(recvackWire) || p == nil || r2 == nil {
			t.Fatalf("steady DecodeRecvackPooled failed: %v", e2)
		}
		r2.ReleaseFrame()
	})
	if allocs > 0 {
		t.Fatalf("steady DecodeRecvackPooled allocs/op = %.2f, want 0", allocs)
	}

	// Non-RECVACK frame returns matched=false without error.
	if p, _, m, r, e := c.DecodeRecvackPooled(sendWire, frame.LatestVersion); e != nil || m || p != nil || r != nil {
		t.Fatalf("DecodeRecvackPooled(SEND) = (%v,%v,%v,%v), want non-match", p, m, r, e)
	}
}
