package wkprotoenc_test

import (
	"bytes"
	"encoding/base64"
	"errors"
	"sync"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	protocolenc "github.com/WuKongIM/WuKongIM/pkg/protocol/wkprotoenc"
	"github.com/valyala/bytebufferpool"
)

func testSessionCrypto(tb testing.TB) (*protocolenc.SessionCrypto, protocolenc.SessionKeys) {
	tb.Helper()
	keys := protocolenc.SessionKeys{
		AESKey: []byte("0123456789abcdef"),
		AESIV:  []byte("fedcba9876543210"),
	}
	sc, err := protocolenc.NewSessionCrypto(keys)
	if err != nil {
		tb.Fatalf("NewSessionCrypto() = %v", err)
	}
	return sc, keys
}

// TestCryptoHotPathOptContract defines all failure modes and allocation
// contracts for Hotspot 4 crypto and RecvPacket verification optimizations:
//  1. DecryptPayloadWithCrypto allocates at most 1 buffer (no duplicate clone),
//     caps returned capacity to len(plain) so callers cannot alias padding bytes,
//     preserves exact parity across empty..16KiB plaintexts, clones oversized
//     whitespace-inflated base64 inputs, and fails closed on invalid inputs.
//  2. ValidateSendPacketWithCrypto allocates 0 objects on valid and mismatched
//     MsgKeys while preserving ErrMissingSessionKey and ErrMsgKeyMismatch order.
//  3. SealRecvPacketWithCryptoInto uses pooled scratch (not bytebufferpool) for
//     RecvPacket verification bytes, matching RecvPacket.VerityBytes byte-for-byte
//     with <= 1 alloc/op even on 4KiB and 16KiB payloads.
//  4. Concurrent -race stress across all three hot paths.
func TestCryptoHotPathOptContract(t *testing.T) {
	sc, keys := testSessionCrypto(t)

	t.Run("decrypt_parity_capacity_cap_error_modes_and_single_alloc", func(t *testing.T) {
		sizes := []int{0, 1, 15, 16, 17, 63, 256, 1024, 4096, 16384}
		for _, sz := range sizes {
			plain := make([]byte, sz)
			for i := range plain {
				plain[i] = byte(i*31 + 7)
			}
			enc, err := protocolenc.EncryptPayloadWithCrypto(plain, sc)
			if err != nil {
				t.Fatalf("EncryptPayloadWithCrypto(%d) = %v", sz, err)
			}
			got, err := protocolenc.DecryptPayloadWithCrypto(enc, sc)
			if err != nil {
				t.Fatalf("DecryptPayloadWithCrypto(%d) = %v", sz, err)
			}
			if !bytes.Equal(got, plain) {
				t.Fatalf("DecryptPayloadWithCrypto(%d) mismatch: len=%d want=%d", sz, len(got), len(plain))
			}
			if cap(got) != len(got) {
				t.Fatalf("DecryptPayloadWithCrypto(%d) cap=%d != len=%d (must cap capacity to avoid padding alias)", sz, cap(got), len(got))
			}
		}

		// Whitespace-inflated base64 must still decode and shrink capacity to len(plain).
		encSmall, err := protocolenc.EncryptPayloadWithCrypto([]byte("hello"), sc)
		if err != nil {
			t.Fatal(err)
		}
		inflated := append(bytes.Repeat([]byte{'\n'}, 256), encSmall...)
		gotInflated, err := protocolenc.DecryptPayloadWithCrypto(inflated, sc)
		if err != nil {
			t.Fatalf("DecryptPayloadWithCrypto(inflated) = %v", err)
		}
		if string(gotInflated) != "hello" || cap(gotInflated) != len(gotInflated) {
			t.Fatalf("inflated decode = %q cap=%d", gotInflated, cap(gotInflated))
		}

		// Failure modes.
		if _, err := protocolenc.DecryptPayloadWithCrypto(encSmall, nil); !errors.Is(err, protocolenc.ErrMissingSessionKey) {
			t.Fatalf("nil crypto err = %v", err)
		}
		if _, err := protocolenc.DecryptPayloadWithCrypto([]byte("!!!not-base64!!!"), sc); err == nil {
			t.Fatal("invalid base64 accepted")
		}
		if _, err := protocolenc.DecryptPayloadWithCrypto([]byte(base64.StdEncoding.EncodeToString([]byte("short"))), sc); !errors.Is(err, protocolenc.ErrMissingSessionKey) {
			t.Fatalf("non-block-aligned err = %v", err)
		}
		// Corrupt ciphertext byte -> invalid PKCS7 padding.
		badEnc := append([]byte(nil), encSmall...)
		badEnc[0] ^= 0x01
		if _, err := protocolenc.DecryptPayloadWithCrypto(badEnc, sc); err == nil {
			t.Fatal("corrupted ciphertext accepted")
		}

		// Allocation contract: 1 alloc/op (no duplicate copy).
		enc256, err := protocolenc.EncryptPayloadWithCrypto(bytes.Repeat([]byte("a"), 256), sc)
		if err != nil {
			t.Fatal(err)
		}
		allocs := testing.AllocsPerRun(200, func() {
			out, err := protocolenc.DecryptPayloadWithCrypto(enc256, sc)
			if err != nil || len(out) != 256 {
				t.Fatalf("decrypt failed: len=%d err=%v", len(out), err)
			}
		})
		if allocs > 1 {
			t.Fatalf("DecryptPayloadWithCrypto(256B) allocs = %.1f, want <= 1", allocs)
		}
	})

	t.Run("validate_send_packet_zero_alloc_and_error_precedence", func(t *testing.T) {
		encPayload, err := protocolenc.EncryptPayloadWithCrypto(bytes.Repeat([]byte("x"), 256), sc)
		if err != nil {
			t.Fatal(err)
		}
		pkt := &frame.SendPacket{
			ClientSeq:   42,
			ClientMsgNo: "cmn-1234567890",
			ChannelID:   "group-001",
			ChannelType: frame.ChannelTypeGroup,
			Payload:     encPayload,
		}
		key, err := protocolenc.SendMsgKeyWithCrypto(pkt, sc)
		if err != nil {
			t.Fatal(err)
		}
		pkt.MsgKey = key

		// Error precedence: nil packet -> ErrMsgKeyMismatch; nil crypto -> ErrMissingSessionKey; wrong key -> ErrMsgKeyMismatch.
		if err := protocolenc.ValidateSendPacketWithCrypto(nil, sc); !errors.Is(err, protocolenc.ErrMsgKeyMismatch) {
			t.Fatalf("nil packet err = %v", err)
		}
		if err := protocolenc.ValidateSendPacketWithCrypto(pkt, nil); !errors.Is(err, protocolenc.ErrMissingSessionKey) {
			t.Fatalf("nil crypto err = %v", err)
		}
		badPkt := *pkt
		badPkt.MsgKey = "short"
		if err := protocolenc.ValidateSendPacketWithCrypto(&badPkt, nil); !errors.Is(err, protocolenc.ErrMissingSessionKey) {
			t.Fatalf("short key with nil crypto err = %v, want ErrMissingSessionKey", err)
		}
		if err := protocolenc.ValidateSendPacketWithCrypto(&badPkt, sc); !errors.Is(err, protocolenc.ErrMsgKeyMismatch) {
			t.Fatalf("short key err = %v", err)
		}
		wrongKey := *pkt
		wrongKey.MsgKey = "00000000000000000000000000000000"
		if err := protocolenc.ValidateSendPacketWithCrypto(&wrongKey, sc); !errors.Is(err, protocolenc.ErrMsgKeyMismatch) {
			t.Fatalf("wrong key err = %v", err)
		}

		// Warm steady-state validation must allocate 0 objects (sync.Pool drops under -race).
		if err := protocolenc.ValidateSendPacketWithCrypto(pkt, sc); err != nil {
			t.Fatalf("ValidateSendPacketWithCrypto() = %v", err)
		}
		if !raceEnabled {
			allocs := testing.AllocsPerRun(200, func() {
				if err := protocolenc.ValidateSendPacketWithCrypto(pkt, sc); err != nil {
					t.Fatalf("ValidateSendPacketWithCrypto() = %v", err)
				}
			})
			if allocs != 0 {
				t.Fatalf("ValidateSendPacketWithCrypto allocs = %.1f, want 0", allocs)
			}
		}
	})

	t.Run("seal_recv_packet_large_payload_verity_parity_and_alloc_budget", func(t *testing.T) {
		for _, sz := range []int{256, 4096, 16384} {
			src := &frame.RecvPacket{
				MessageID:   999888777,
				MessageSeq:  12345,
				ClientMsgNo: "cmn-recv-001",
				Timestamp:   1700000000,
				FromUID:     "sender-1",
				ChannelID:   "channel-1",
				ChannelType: frame.ChannelTypeGroup,
				Payload:     bytes.Repeat([]byte("p"), sz),
			}
			// Verify VerityBytes parity against AppendVerityBytes.
			bb := bytebufferpool.Get()
			bb.Reset()
			src.VerityBytes(bb)
			wantVerity := append([]byte(nil), bb.Bytes()...)
			bytebufferpool.Put(bb)
			gotVerity := src.AppendVerityBytes(nil)
			if !bytes.Equal(gotVerity, wantVerity) {
				t.Fatalf("AppendVerityBytes(%d) mismatch", sz)
			}

			wantSealed, err := protocolenc.SealRecvPacket(src, keys)
			if err != nil {
				t.Fatalf("SealRecvPacket(%d) = %v", sz, err)
			}

			var dst frame.RecvPacket
			payloadDst := make([]byte, 0, sz*2)
			payloadDst, err = protocolenc.SealRecvPacketWithCryptoInto(&dst, src, sc, payloadDst[:0])
			if err != nil {
				t.Fatalf("SealRecvPacketWithCryptoInto(%d) = %v", sz, err)
			}
			if dst.MsgKey != wantSealed.MsgKey || !bytes.Equal(dst.Payload, wantSealed.Payload) {
				t.Fatalf("SealRecvPacketWithCryptoInto(%d) parity mismatch", sz)
			}

			if !raceEnabled {
				allocs := testing.AllocsPerRun(200, func() {
					var err error
					payloadDst, err = protocolenc.SealRecvPacketWithCryptoInto(&dst, src, sc, payloadDst[:0])
					if err != nil || dst.MsgKey != wantSealed.MsgKey {
						t.Fatalf("warm SealRecvPacketWithCryptoInto(%d) failed: %v", sz, err)
					}
				})
				// Only 1 alloc (32B MsgKey string); zero VerityBytes/bytebufferpool allocs even at 16KiB!
				if allocs > 1 {
					t.Fatalf("SealRecvPacketWithCryptoInto(%d) allocs = %.1f, want <= 1", sz, allocs)
				}
			}
		}

		// Mixed-size workload (256B interleaved with 16KiB) must never hit a
		// bytebufferpool calibration eviction cliff.
		small := &frame.RecvPacket{MessageID: 1, MessageSeq: 1, ClientMsgNo: "s", Timestamp: 1, FromUID: "u", ChannelID: "c", ChannelType: 2, Payload: bytes.Repeat([]byte("s"), 256)}
		large := &frame.RecvPacket{MessageID: 2, MessageSeq: 2, ClientMsgNo: "l", Timestamp: 1, FromUID: "u", ChannelID: "c", ChannelType: 2, Payload: bytes.Repeat([]byte("l"), 16384)}
		var dst frame.RecvPacket
		pbuf := make([]byte, 0, 32768)
		for i := 0; i < 64; i++ {
			var err error
			pbuf, err = protocolenc.SealRecvPacketWithCryptoInto(&dst, small, sc, pbuf[:0])
			if err != nil {
				t.Fatal(err)
			}
		}
		pbuf, err := protocolenc.SealRecvPacketWithCryptoInto(&dst, large, sc, pbuf[:0])
		if err != nil {
			t.Fatal(err)
		}
		if !raceEnabled {
			mixedAllocs := testing.AllocsPerRun(100, func() {
				var err error
				pbuf, err = protocolenc.SealRecvPacketWithCryptoInto(&dst, small, sc, pbuf[:0])
				if err != nil {
					t.Fatal(err)
				}
				pbuf, err = protocolenc.SealRecvPacketWithCryptoInto(&dst, large, sc, pbuf[:0])
				if err != nil {
					t.Fatal(err)
				}
			})
			if mixedAllocs > 2 {
				t.Fatalf("mixed 256B+16KiB SealRecvPacketWithCryptoInto allocs = %.1f, want <= 2", mixedAllocs)
			}
		}
	})

	t.Run("concurrent_race_stress", func(t *testing.T) {
		enc, err := protocolenc.EncryptPayloadWithCrypto(bytes.Repeat([]byte("z"), 1024), sc)
		if err != nil {
			t.Fatal(err)
		}
		sendPkt := &frame.SendPacket{
			ClientSeq:   7,
			ClientMsgNo: "cmn-race",
			ChannelID:   "g-race",
			ChannelType: frame.ChannelTypeGroup,
			Payload:     enc,
		}
		sendPkt.MsgKey, err = protocolenc.SendMsgKeyWithCrypto(sendPkt, sc)
		if err != nil {
			t.Fatal(err)
		}
		recvSrc := &frame.RecvPacket{
			MessageID: 100, MessageSeq: 1, ClientMsgNo: "cmn-race", Timestamp: 10,
			FromUID: "u1", ChannelID: "g-race", ChannelType: frame.ChannelTypeGroup,
			Payload: bytes.Repeat([]byte("r"), 2048),
		}
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				var dst frame.RecvPacket
				pbuf := make([]byte, 0, 4096)
				for i := 0; i < 100; i++ {
					if err := protocolenc.ValidateSendPacketWithCrypto(sendPkt, sc); err != nil {
						t.Errorf("ValidateSendPacketWithCrypto: %v", err)
						return
					}
					plain, err := protocolenc.DecryptPayloadWithCrypto(enc, sc)
					if err != nil || len(plain) != 1024 {
						t.Errorf("DecryptPayloadWithCrypto: len=%d err=%v", len(plain), err)
						return
					}
					pbuf, err = protocolenc.SealRecvPacketWithCryptoInto(&dst, recvSrc, sc, pbuf[:0])
					if err != nil || len(dst.MsgKey) != 32 {
						t.Errorf("SealRecvPacketWithCryptoInto: %v", err)
						return
					}
				}
			}()
		}
		wg.Wait()
	})
}

func BenchmarkCryptoHotPaths(b *testing.B) {
	sc, _ := testSessionCrypto(b)
	enc256, _ := protocolenc.EncryptPayloadWithCrypto(bytes.Repeat([]byte("a"), 256), sc)
	enc4K, _ := protocolenc.EncryptPayloadWithCrypto(bytes.Repeat([]byte("a"), 4096), sc)
	sendPkt := &frame.SendPacket{
		ClientSeq: 1, ClientMsgNo: "cmn-bench", ChannelID: "ch-1", ChannelType: 2, Payload: enc256,
	}
	sendPkt.MsgKey, _ = protocolenc.SendMsgKeyWithCrypto(sendPkt, sc)
	recv4K := &frame.RecvPacket{
		MessageID: 1, MessageSeq: 1, ClientMsgNo: "cmn-bench", Timestamp: 100,
		FromUID: "u1", ChannelID: "ch-1", ChannelType: 2, Payload: bytes.Repeat([]byte("b"), 4096),
	}

	b.Run("DecryptPayloadWithCrypto_256B", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			out, err := protocolenc.DecryptPayloadWithCrypto(enc256, sc)
			if err != nil || len(out) != 256 {
				b.Fatal(err)
			}
		}
	})
	b.Run("DecryptPayloadWithCrypto_4KB", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			out, err := protocolenc.DecryptPayloadWithCrypto(enc4K, sc)
			if err != nil || len(out) != 4096 {
				b.Fatal(err)
			}
		}
	})
	b.Run("ValidateSendPacketWithCrypto_256B", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if err := protocolenc.ValidateSendPacketWithCrypto(sendPkt, sc); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("SealRecvPacketWithCryptoInto_4KB", func(b *testing.B) {
		var dst frame.RecvPacket
		pbuf := make([]byte, 0, 8192)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			var err error
			pbuf, err = protocolenc.SealRecvPacketWithCryptoInto(&dst, recv4K, sc, pbuf[:0])
			if err != nil {
				b.Fatal(err)
			}
		}
	})
}
