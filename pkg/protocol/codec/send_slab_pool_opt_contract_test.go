package codec

import (
	"bytes"
	"runtime"
	"sync"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

// TestSendPacketSlabPoolOptContract defines all failure modes for recyclable
// size-classed SendPacket slabs before implementation:
//  1. AcquirePooledSendPacketSlab -> populate -> ReleaseFrame -> re-acquire
//     zeroes all SendPacket fields (no stale ClientMsgNo/ChannelID/Payload/Setting)
//     and achieves 0 allocs/op across GC cycles for common payload sizes.
//  2. Double ReleaseFrame on the same releaser is strictly idempotent and never
//     corrupts the freelist by pushing duplicates.
//  3. Unreleased slabs (e.g. retained by local authority) remain completely
//     isolated and unmutated while subsequent acquisitions reuse/allocate independently.
//  4. Zero-byte and oversized (>18,256 B) requests degrade cleanly with nil releaser.
//  5. RawSendFrame.MaterializePooled preserves exact fields and payload bytes
//     identical to MaterializeDetached, and releases back to the slab pool cleanly.
//  6. Concurrent acquire/release across goroutines is race-free under -race.
func TestSendPacketSlabPoolOptContract(t *testing.T) {
	sizes := []int{16, 120, 280, 768, 1104, 4688, 18256}
	for _, sz := range sizes {
		pkt, buf, rel := AcquirePooledSendPacketSlab(sz)
		if pkt == nil || len(buf) != sz || cap(buf) != sz || rel == nil {
			t.Fatalf("size=%d: AcquirePooledSendPacketSlab = (%v, len=%d cap=%d, rel=%v)", sz, pkt, len(buf), cap(buf), rel)
		}
		buf[0] = 0xAB
		buf[sz-1] = 0xCD
		pkt.ClientSeq = 42
		pkt.ChannelID = "stale-chan"
		pkt.ClientMsgNo = "stale-cmn"
		pkt.Payload = buf
		pkt.Setting = frame.SettingReceiptEnabled

		rel.ReleaseFrame()
		// 2. Double release must be strictly idempotent.
		rel.ReleaseFrame()

		// 1. Re-acquire must zero all SendPacket fields and survive forced GC.
		runtime.GC()
		pkt2, buf2, rel2 := AcquirePooledSendPacketSlab(sz)
		if pkt2 == nil || len(buf2) != sz || cap(buf2) != sz || rel2 == nil {
			t.Fatalf("size=%d: re-acquire failed", sz)
		}
		if pkt2.ClientSeq != 0 || pkt2.ChannelID != "" || pkt2.ClientMsgNo != "" || pkt2.Payload != nil || pkt2.Setting != 0 {
			t.Fatalf("size=%d: stale SendPacket fields after recycle: %+v", sz, *pkt2)
		}
		// Ensure double-release did not put two copies of pkt2 in the pool:
		// acquiring a second concurrent slab must yield a distinct packet pointer.
		pkt3, buf3, rel3 := AcquirePooledSendPacketSlab(sz)
		if pkt3 == pkt2 {
			t.Fatalf("size=%d: double ReleaseFrame corrupted freelist (duplicate pointer %p)", sz, pkt2)
		}
		// 3. Unreleased pkt2 stays isolated while pkt3 is mutated and released.
		pkt2.ClientSeq = 999
		buf2[0] = 0x11
		pkt2.Payload = buf2
		pkt3.ClientSeq = 777
		buf3[0] = 0x22
		rel3.ReleaseFrame()
		if pkt2.ClientSeq != 999 || pkt2.Payload[0] != 0x11 {
			t.Fatalf("size=%d: unreleased slab was mutated", sz)
		}
		// Intentionally leave pkt2 unreleased (simulates local authority retaining Payload)
		// and verify fresh acquisition never aliases pkt2.
		pkt4, _, rel4 := AcquirePooledSendPacketSlab(sz)
		if pkt4 == pkt2 {
			t.Fatalf("size=%d: unreleased slab aliased by fresh acquisition", sz)
		}
		rel4.ReleaseFrame()
	}

	// 4. Zero-byte and oversized (>18256) requests return nil releaser cleanly.
	if pkt, buf, rel := AcquirePooledSendPacketSlab(0); pkt == nil || buf != nil || rel != nil {
		t.Fatalf("size=0: got (%v, %v, %v)", pkt, buf, rel)
	}
	if pkt, buf, rel := AcquirePooledSendPacketSlab(18257); pkt == nil || buf != nil || rel != nil {
		t.Fatalf("size=18257: got (%v, %v, %v)", pkt, buf, rel)
	}

	// 5. MaterializePooled matches MaterializeDetached identically.
	raw := RawSendFrame{
		Framer:         frame.Framer{NoPersist: false, RedDot: true},
		Setting:        frame.SettingNoEncrypt,
		ClientSeq:      123,
		ChannelType:    2,
		Expire:         60,
		ClientMsgNoRaw: []byte("cmn-pooled-1"),
		ChannelIDRaw:   []byte("group-pooled-1"),
		PayloadRaw:     bytes.Repeat([]byte("payload-"), 128),
	}
	want := raw.MaterializeDetached()
	got, rel := raw.MaterializePooled()
	if rel == nil {
		t.Fatal("MaterializePooled returned nil releaser for 1024-byte payload")
	}
	if got.ClientSeq != want.ClientSeq || got.ChannelID != want.ChannelID || got.ClientMsgNo != want.ClientMsgNo || !bytes.Equal(got.Payload, want.Payload) {
		t.Fatalf("MaterializePooled mismatch: got=%+v want=%+v", got, want)
	}
	rel.ReleaseFrame()

	// 6. Concurrent acquire/release under -race.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				sz := sizes[(id+i)%len(sizes)]
				p, b, r := AcquirePooledSendPacketSlab(sz)
				b[0] = byte(id)
				p.ClientSeq = uint64(i)
				p.Payload = b
				r.ReleaseFrame()
			}
		}(g)
	}
	wg.Wait()

	// Steady-state acquire + release must be 0 allocs/op even after forced GC.
	if !raceEnabled {
		for _, sz := range []int{280, 1104, 4688, 18256} {
			p, _, r := AcquirePooledSendPacketSlab(sz)
			_ = p
			r.ReleaseFrame()
			runtime.GC()
			allocs := testing.AllocsPerRun(50, func() {
				pkt, buf, rel := AcquirePooledSendPacketSlab(sz)
				buf[0] = 1
				pkt.Payload = buf
				rel.ReleaseFrame()
			})
			if allocs != 0 {
				t.Fatalf("size=%d: AcquirePooledSendPacketSlab+ReleaseFrame allocs/op = %.1f, want 0", sz, allocs)
			}
		}
	}
}
