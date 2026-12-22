package wkproto

import (
	"bytes"
	"runtime"
	"sync"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	gatewaytypes "github.com/WuKongIM/WuKongIM/pkg/gateway/types"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

type pow2TestSession struct {
	session.Session
	version uint8
}

func (s *pow2TestSession) Value(key string) any {
	if key == gatewaytypes.SessionValueProtocolVersion {
		return s.version
	}
	return nil
}

// TestEncodeBufferPow2OptContract defines all failure modes for Target 3:
//  1. encodeBufferFreelistCap >= 256 so bursts up to 256 concurrent outbound
//     writes survive GC without falling through to sync.Pool.
//  2. EncodeOwned pre-sizes empty encode buffers to >= 512 bytes and grows
//     pooled buffers in power-of-2 steps (512 -> 1024 -> 2048 -> 4096) instead
//     of reallocating on every slightly larger payload (180 -> 200 -> 220 B).
//  3. Wire bytes produced by EncodeOwned match Encode byte-for-byte across
//     small, medium, and >4096B payloads.
//  4. Concurrent EncodeOwned + ReleasePayload passes cleanly under -race.
func TestEncodeBufferPow2OptContract(t *testing.T) {
	if encodeBufferFreelistCap < 256 {
		t.Fatalf("encodeBufferFreelistCap = %d, want >= 256", encodeBufferFreelistCap)
	}

	adapter := New()
	sess := &pow2TestSession{version: 5}

	// Wire parity across sizes spanning 100B -> 5000B.
	sizes := []int{64, 180, 210, 420, 600, 1200, 2500, 5000}
	for _, n := range sizes {
		pkt := &frame.RecvPacket{
			Framer:      frame.Framer{NoPersist: false, RedDot: true, SyncOnce: false},
			MessageID:   123456,
			MessageSeq:  77,
			ClientMsgNo: "cmsg-pow2-parity-1234567890",
			ChannelID:   "group-pow2-test",
			ChannelType: 2,
			FromUID:     "u-sender-01",
			Timestamp:   1700000000,
			Payload:     bytes.Repeat([]byte("a"), n),
		}
		pkt.Setting.Set(frame.SettingNoEncrypt)
		want, err := adapter.Encode(sess, pkt, session.OutboundMeta{})
		if err != nil {
			t.Fatalf("Encode(%d) error = %v", n, err)
		}
		got, rel, err := adapter.EncodeOwned(sess, pkt, session.OutboundMeta{})
		if err != nil {
			t.Fatalf("EncodeOwned(%d) error = %v", n, err)
		}
		if !bytes.Equal(got, want) {
			rel.ReleasePayload()
			t.Fatalf("EncodeOwned(%d) wire mismatch", n)
		}
		if n <= 420 && cap(got) < 512 {
			rel.ReleasePayload()
			t.Fatalf("EncodeOwned(%d) cap = %d, want >= 512 pre-sized bucket", n, cap(got))
		}
		if n == 600 && cap(got) != 1024 {
			rel.ReleasePayload()
			t.Fatalf("EncodeOwned(600) cap = %d, want 1024 pow2 bucket", cap(got))
		}
		rel.ReleasePayload()
	}

	// Verify 256 concurrent buffers survive GC in freelist.
	held := make([]*pooledEncodeBuffer, 256)
	for i := range held {
		b := acquireEncodeBuffer()
		if cap(b.buf) < 512 || cap(b.buf) > maxFreelistEncodeBufferCap {
			b.buf = make([]byte, 0, 512)
		}
		held[i] = b
	}
	for _, b := range held {
		b.ReleasePayload()
	}
	runtime.GC()
	runtime.GC()

	encodeBufferFreelist.mu.Lock()
	kept := encodeBufferFreelist.count
	encodeBufferFreelist.mu.Unlock()
	if kept < 256 {
		t.Fatalf("encodeBufferFreelist retained %d buffers across GC, want >= 256", kept)
	}

	// Steady-state alternating 160B / 240B / 380B packets must allocate 0 bytes.
	if !raceEnabled {
		pkts := []*frame.RecvPacket{
			{MessageID: 1, ClientMsgNo: "c1", ChannelID: "g1", ChannelType: 2, FromUID: "u1", Payload: bytes.Repeat([]byte("x"), 160)},
			{MessageID: 2, ClientMsgNo: "c2", ChannelID: "g1", ChannelType: 2, FromUID: "u1", Payload: bytes.Repeat([]byte("y"), 240)},
			{MessageID: 3, ClientMsgNo: "c3", ChannelID: "g1", ChannelType: 2, FromUID: "u1", Payload: bytes.Repeat([]byte("z"), 380)},
		}
		for _, p := range pkts {
			p.Setting.Set(frame.SettingNoEncrypt)
		}
		// Warm once
		for _, p := range pkts {
			_, rel, err := adapter.EncodeOwned(sess, p, session.OutboundMeta{})
			if err != nil {
				t.Fatalf("warmup EncodeOwned: %v", err)
			}
			rel.ReleasePayload()
		}
		allocs := testing.AllocsPerRun(50, func() {
			for _, p := range pkts {
				_, rel, err := adapter.EncodeOwned(sess, p, session.OutboundMeta{})
				if err != nil {
					t.Fatalf("EncodeOwned: %v", err)
				}
				rel.ReleasePayload()
			}
		})
		if allocs != 0 {
			t.Fatalf("steady EncodeOwned varying 160..380B allocs/op = %.2f, want 0", allocs)
		}
	}

	// Concurrent EncodeOwned + ReleasePayload under -race.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			pkt := &frame.RecvPacket{
				MessageID:   int64(id + 1),
				ClientMsgNo: "race-cmsg",
				ChannelID:   "race-ch",
				ChannelType: 2,
				FromUID:     "u-race",
				Payload:     bytes.Repeat([]byte("r"), 200+id*50),
			}
			pkt.Setting.Set(frame.SettingNoEncrypt)
			for i := 0; i < 40; i++ {
				_, rel, err := adapter.EncodeOwned(sess, pkt, session.OutboundMeta{})
				if err != nil {
					t.Errorf("EncodeOwned: %v", err)
					return
				}
				rel.ReleasePayload()
			}
		}(g)
	}
	wg.Wait()
}
