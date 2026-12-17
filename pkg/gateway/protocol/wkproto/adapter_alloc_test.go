//go:build !race

package wkproto_test

import (
	"bytes"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/gateway"
	adapterpkg "github.com/WuKongIM/WuKongIM/pkg/gateway/protocol/wkproto"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/testkit"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/codec"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/wkprotoenc"
)

func TestAdapterEncodeOwnedAllocationBudgets(t *testing.T) {
	adapter := adapterpkg.New()

	plainSess := testkit.NewProtocolSession()
	plainSess.SetValue(gateway.SessionValueProtocolVersion, uint8(frame.LatestVersion))

	recv := &frame.RecvPacket{
		MessageID:   42,
		MessageSeq:  9,
		ClientMsgNo: "cmsg-plain",
		Timestamp:   1700000000,
		FromUID:     "sender-1",
		ChannelID:   "group-1",
		ChannelType: frame.ChannelTypeGroup,
		Payload:     []byte("hello-plain-recv-payload"),
	}
	sendack := &frame.SendackPacket{
		MessageID:   42,
		MessageSeq:  9,
		ClientSeq:   7,
		ClientMsgNo: "cmsg-plain",
		ReasonCode:  frame.ReasonSuccess,
	}

	// Warm up pools.
	for _, f := range []frame.Frame{recv, sendack} {
		_, rel, err := adapter.EncodeOwned(plainSess, f, session.OutboundMeta{})
		if err != nil {
			t.Fatalf("warmup EncodeOwned(%T) error = %v", f, err)
		}
		rel.ReleasePayload()
	}

	plainRecvAllocs := testing.AllocsPerRun(500, func() {
		_, rel, err := adapter.EncodeOwned(plainSess, recv, session.OutboundMeta{})
		if err != nil {
			panic(err)
		}
		rel.ReleasePayload()
	})
	if plainRecvAllocs != 0 {
		t.Fatalf("unencrypted RecvPacket EncodeOwned allocs = %.1f/op, want 0", plainRecvAllocs)
	}

	sendackAllocs := testing.AllocsPerRun(500, func() {
		_, rel, err := adapter.EncodeOwned(plainSess, sendack, session.OutboundMeta{})
		if err != nil {
			panic(err)
		}
		rel.ReleasePayload()
	})
	if sendackAllocs != 0 {
		t.Fatalf("SendackPacket EncodeOwned allocs = %.1f/op, want 0", sendackAllocs)
	}

	encSess := testkit.NewProtocolSession()
	keys := wkprotoenc.SessionKeys{
		AESKey: []byte("1234567890abcdef"),
		AESIV:  []byte("abcdef1234567890"),
	}
	sessionCrypto, err := wkprotoenc.NewSessionCrypto(keys)
	if err != nil {
		t.Fatalf("NewSessionCrypto() error = %v", err)
	}
	encSess.SetValue(gateway.SessionValueProtocolVersion, uint8(frame.LatestVersion))
	encSess.SetValue(gateway.SessionValueEncryptionEnabled, true)
	encSess.SetValue(gateway.SessionValueAESKey, keys.AESKey)
	encSess.SetValue(gateway.SessionValueAESIV, keys.AESIV)
	encSess.SetValue(gateway.SessionValueCrypto, sessionCrypto)

	// Warm up encrypted seal + encode pools.
	_, rel, err := adapter.EncodeOwned(encSess, recv, session.OutboundMeta{})
	if err != nil {
		t.Fatalf("warmup encrypted EncodeOwned error = %v", err)
	}
	rel.ReleasePayload()

	encRecvAllocs := testing.AllocsPerRun(500, func() {
		_, rel, err := adapter.EncodeOwned(encSess, recv, session.OutboundMeta{})
		if err != nil {
			panic(err)
		}
		rel.ReleasePayload()
	})
	if encRecvAllocs != 0 {
		t.Fatalf("encrypted RecvPacket EncodeOwned allocs = %.1f/op, want 0", encRecvAllocs)
	}
}

func TestAdapterDecodeEncryptedSendAllocationBudgets(t *testing.T) {
	adapter := adapterpkg.New()
	wireCodec := codec.New()

	keys := wkprotoenc.SessionKeys{
		AESKey: []byte("1234567890abcdef"),
		AESIV:  []byte("abcdef1234567890"),
	}
	sessionCrypto, err := wkprotoenc.NewSessionCrypto(keys)
	if err != nil {
		t.Fatalf("NewSessionCrypto() error = %v", err)
	}
	encSess := testkit.NewProtocolSession()
	encSess.SetValue(gateway.SessionValueProtocolVersion, uint8(frame.LatestVersion))
	encSess.SetValue(gateway.SessionValueEncryptionEnabled, true)
	encSess.SetValue(gateway.SessionValueAESKey, keys.AESKey)
	encSess.SetValue(gateway.SessionValueAESIV, keys.AESIV)
	encSess.SetValue(gateway.SessionValueCrypto, sessionCrypto)

	plain600 := bytes.Repeat([]byte("a"), 600)
	encPayload, err := wkprotoenc.EncryptPayloadWithCrypto(plain600, sessionCrypto)
	if err != nil {
		t.Fatalf("EncryptPayloadWithCrypto() error = %v", err)
	}
	sendPkt := &frame.SendPacket{
		ClientSeq:   11,
		ClientMsgNo: "cmn-alloc-0001",
		ChannelID:   "g-alloc-0001",
		ChannelType: frame.ChannelTypeGroup,
		Payload:     encPayload,
	}
	msgKey, err := wkprotoenc.SendMsgKeyWithCrypto(sendPkt, sessionCrypto)
	if err != nil {
		t.Fatalf("SendMsgKeyWithCrypto() error = %v", err)
	}
	sendPkt.MsgKey = msgKey
	encSendWire, err := wireCodec.EncodeFrame(sendPkt, uint8(frame.LatestVersion))
	if err != nil {
		t.Fatalf("EncodeFrame(enc SEND) error = %v", err)
	}

	noEncPkt := &frame.SendPacket{
		Setting:     frame.SettingNoEncrypt,
		ClientSeq:   12,
		ClientMsgNo: "cmn-alloc-0002",
		ChannelID:   "g-alloc-0001",
		ChannelType: frame.ChannelTypeGroup,
		Payload:     plain600,
	}
	noEncWire, err := wireCodec.EncodeFrame(noEncPkt, uint8(frame.LatestVersion))
	if err != nil {
		t.Fatalf("EncodeFrame(no-enc SEND) error = %v", err)
	}

	badKeyPkt := *sendPkt
	badKeyPkt.MsgKey = "00000000000000000000000000000000"
	badKeyWire, err := wireCodec.EncodeFrame(&badKeyPkt, uint8(frame.LatestVersion))
	if err != nil {
		t.Fatalf("EncodeFrame(bad MsgKey) error = %v", err)
	}

	dst := make([]frame.Frame, 0, 4)

	// Warm up scratch pools.
	if _, _, err := adapter.DecodeInto(encSess, encSendWire, dst[:0]); err != nil {
		t.Fatalf("warmup DecodeInto(enc SEND) error = %v", err)
	}
	if _, _, err := adapter.DecodeInto(encSess, noEncWire, dst[:0]); err != nil {
		t.Fatalf("warmup DecodeInto(no-enc SEND) error = %v", err)
	}

	encSendAllocs := testing.AllocsPerRun(200, func() {
		frames, consumed, err := adapter.DecodeInto(encSess, encSendWire, dst[:0])
		if err != nil || consumed != len(encSendWire) || len(frames) != 1 {
			t.Fatalf("unexpected DecodeInto(enc SEND): frames=%d consumed=%d err=%v", len(frames), consumed, err)
		}
	})
	if encSendAllocs > 2 {
		t.Fatalf("encrypted SEND DecodeInto allocs = %.1f/op, want <= 2 (fused SendPacket+Payload + packed strings)", encSendAllocs)
	}

	noEncAllocs := testing.AllocsPerRun(200, func() {
		frames, consumed, err := adapter.DecodeInto(encSess, noEncWire, dst[:0])
		if err != nil || consumed != len(noEncWire) || len(frames) != 1 {
			t.Fatalf("unexpected DecodeInto(no-enc SEND): frames=%d consumed=%d err=%v", len(frames), consumed, err)
		}
	})
	if noEncAllocs > 2 {
		t.Fatalf("SettingNoEncrypt SEND DecodeInto allocs = %.1f/op, want <= 2", noEncAllocs)
	}

	badKeyAllocs := testing.AllocsPerRun(200, func() {
		_, _, err := adapter.DecodeInto(encSess, badKeyWire, dst[:0])
		if err == nil {
			t.Fatal("expected MsgKey mismatch error")
		}
	})
	if badKeyAllocs != 0 {
		t.Fatalf("invalid MsgKey rejection DecodeInto allocs = %.1f/op, want 0", badKeyAllocs)
	}

	// Verify 256B, 300B, 1100B, 4 KiB, 8 KiB, and 16 KiB encrypted SEND payloads
	// all hit size-class-aligned fused slabs (<= 2 allocs/op) without excessive
	// rounding waste on the primary 256B and 4 KiB workload tiers.
	type slabCase struct {
		size       int
		maxBytesOp int64
	}
	for _, tc := range []slabCase{
		{size: 256, maxBytesOp: 576},     // 273B decoded + 168B pkt -> 448B class (+ <=64B string arena; rejects 512B/576B)
		{size: 300, maxBytesOp: 672},     // 321B decoded + 168B pkt -> 512B class (+ <=64B string arena)
		{size: 1024, maxBytesOp: 1440},   // 1041B decoded + 168B pkt + 8B hdr -> 1280B class (+ <=64B string arena; rejects 1408B)
		{size: 1100, maxBytesOp: 1568},   // 1113B decoded + 168B pkt + 8B hdr -> 1408B class (+ <=64B string arena)
		{size: 4096, maxBytesOp: 5120},   // 4113B decoded + 168B pkt + 8B hdr -> 4864B class (+ <=64B string arena; rejects 5376B)
		{size: 8192, maxBytesOp: 9700},   // 8209B decoded + 168B pkt + 8B hdr -> 9472B class (+ <=64B string arena; rejects 9728B)
		{size: 16384, maxBytesOp: 18752}, // 16401B decoded + 168B pkt + 8B hdr -> 18432B class (+ <=64B string arena; rejects 19072B)
	} {
		sz := tc.size
		plainLarge := bytes.Repeat([]byte("L"), sz)
		encLarge, err := wkprotoenc.EncryptPayloadWithCrypto(plainLarge, sessionCrypto)
		if err != nil {
			t.Fatalf("EncryptPayloadWithCrypto(%d) error = %v", sz, err)
		}
		largePkt := &frame.SendPacket{
			ClientSeq:   uint64(20 + sz),
			ClientMsgNo: "cmn-alloc-large",
			ChannelID:   "g-alloc-0001",
			ChannelType: frame.ChannelTypeGroup,
			Payload:     encLarge,
		}
		largePkt.MsgKey, err = wkprotoenc.SendMsgKeyWithCrypto(largePkt, sessionCrypto)
		if err != nil {
			t.Fatalf("SendMsgKeyWithCrypto(%d) error = %v", sz, err)
		}
		largeWire, err := wireCodec.EncodeFrame(largePkt, uint8(frame.LatestVersion))
		if err != nil {
			t.Fatalf("EncodeFrame(%d) error = %v", sz, err)
		}
		if _, _, err := adapter.DecodeInto(encSess, largeWire, dst[:0]); err != nil {
			t.Fatalf("warmup DecodeInto(%d) error = %v", sz, err)
		}
		largeAllocs := testing.AllocsPerRun(200, func() {
			frames, consumed, err := adapter.DecodeInto(encSess, largeWire, dst[:0])
			if err != nil || consumed != len(largeWire) || len(frames) != 1 {
				t.Fatalf("unexpected DecodeInto(%d): frames=%d consumed=%d err=%v", sz, len(frames), consumed, err)
			}
		})
		if largeAllocs > 2 {
			t.Fatalf("encrypted %dB SEND DecodeInto allocs = %.1f/op, want <= 2", sz, largeAllocs)
		}
		benchRes := testing.Benchmark(func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				frames, consumed, err := adapter.DecodeInto(encSess, largeWire, dst[:0])
				if err != nil || consumed != len(largeWire) || len(frames) != 1 {
					b.Fatalf("unexpected DecodeInto(%d): frames=%d consumed=%d err=%v", sz, len(frames), consumed, err)
				}
			}
		})
		if benchRes.AllocedBytesPerOp() > tc.maxBytesOp {
			t.Fatalf("encrypted %dB SEND DecodeInto bytes = %d B/op, want <= %d B/op", sz, benchRes.AllocedBytesPerOp(), tc.maxBytesOp)
		}
	}
}
