package codec

import (
	"runtime"
	"sync"
	"testing"
)

type sendSlabPayloadLease interface {
	RetainPayload() bool
	ReleasePayload()
}

// TestSendSlabPayloadLeaseOptContract defines all failure modes for ref-counted
// PayloadLease sharing on pooled SendPacket slabs before implementation:
//  1. AcquirePooledSendPacketSlab releaser satisfies RetainPayload()/ReleasePayload().
//  2. ReleaseFrame() remains strictly idempotent (double ReleaseFrame never
//     decrements an extra RetainPayload() ref).
//  3. Slab is NOT recycled while either frameHeld OR any PayloadLease ref is live
//     (tested in both release orders: ReleaseFrame first and ReleasePayload first),
//     and IS recycled at 0 allocs/op across runtime.GC() once all owners release.
//  4. RetainPayload() on an already-recycled slab fails closed (returns false).
//  5. Encrypted 256B/1KB/4KB/16KB decoded lengths (273, 1041, 4113, 16401) still
//     fit in their pooled buckets and 0 / 18257 still return nil releaser.
//  6. Concurrent RetainPayload / ReleasePayload / ReleaseFrame stays race-free.
func TestSendSlabPayloadLeaseOptContract(t *testing.T) {
	sizes := []int{273, 1041, 4113, 16401}
	for _, sz := range sizes {
		// ReleaseFrame first, then ReleasePayload (typical local-leader SEND:
		// SENDACK returns while trailing follower + online delivery still read Payload).
		pkt, buf, rel := AcquirePooledSendPacketSlab(sz)
		if pkt == nil || len(buf) != sz || rel == nil {
			t.Fatalf("size=%d: AcquirePooledSendPacketSlab = (%v, %d, %v)", sz, pkt, len(buf), rel)
		}
		lease, ok := any(rel).(sendSlabPayloadLease)
		if !ok {
			t.Fatalf("size=%d: releaser %T must implement RetainPayload()/ReleasePayload()", sz, rel)
		}
		buf[0] = 0x5A
		pkt.ClientSeq = 77
		pkt.Payload = buf

		if !lease.RetainPayload() {
			t.Fatalf("size=%d: first RetainPayload failed", sz)
		}
		if !lease.RetainPayload() {
			t.Fatalf("size=%d: second RetainPayload failed", sz)
		}
		// Double ReleaseFrame must be strictly idempotent and must NOT recycle while 2 leases remain.
		rel.ReleaseFrame()
		rel.ReleaseFrame()

		pktOther, bufOther, relOther := AcquirePooledSendPacketSlab(sz)
		if pktOther == pkt {
			t.Fatalf("size=%d: slab recycled prematurely while 2 PayloadLease refs live", sz)
		}
		bufOther[0] = 0xFF
		relOther.ReleaseFrame()
		if buf[0] != 0x5A {
			t.Fatalf("size=%d: live leased payload corrupted: got 0x%x, want 0x5A", sz, buf[0])
		}

		// Releasing 1 of 2 leases still keeps slab pinned.
		lease.ReleasePayload()
		pktOther2, _, relOther2 := AcquirePooledSendPacketSlab(sz)
		if pktOther2 == pkt {
			t.Fatalf("size=%d: slab recycled prematurely while 1 PayloadLease ref live", sz)
		}
		relOther2.ReleaseFrame()

		// Releasing final lease recycles slab; RetainPayload on recycled slab must fail closed.
		lease.ReleasePayload()
		if lease.RetainPayload() {
			t.Fatalf("size=%d: RetainPayload succeeded on already-recycled slab", sz)
		}

		// Reverse order: ReleasePayload before ReleaseFrame must stay pinned until ReleaseFrame.
		pktR, bufR, relR := AcquirePooledSendPacketSlab(sz)
		leaseR := any(relR).(sendSlabPayloadLease)
		bufR[0] = 0x33
		pktR.ClientSeq = 88
		if !leaseR.RetainPayload() {
			t.Fatalf("size=%d: reverse RetainPayload failed", sz)
		}
		leaseR.ReleasePayload()
		pktCheck, _, relCheck := AcquirePooledSendPacketSlab(sz)
		if pktCheck == pktR {
			t.Fatalf("size=%d: slab recycled before ReleaseFrame", sz)
		}
		relCheck.ReleaseFrame()
		if pktR.ClientSeq != 88 || bufR[0] != 0x33 {
			t.Fatalf("size=%d: slab mutated before ReleaseFrame", sz)
		}
		relR.ReleaseFrame()
	}

	// Boundary checks: 0 and >18256 return nil releaser.
	if _, _, rel := AcquirePooledSendPacketSlab(0); rel != nil {
		t.Fatalf("size=0: rel = %v, want nil", rel)
	}
	if _, _, rel := AcquirePooledSendPacketSlab(18257); rel != nil {
		t.Fatalf("size=18257: rel = %v, want nil", rel)
	}

	// Concurrent retain/release under -race.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 150; i++ {
				sz := sizes[(id+i)%len(sizes)]
				p, b, r := AcquirePooledSendPacketSlab(sz)
				l := any(r).(sendSlabPayloadLease)
				b[0] = byte(id)
				p.Payload = b
				if !l.RetainPayload() || !l.RetainPayload() {
					t.Errorf("concurrent RetainPayload failed")
					return
				}
				var inner sync.WaitGroup
				inner.Add(2)
				go func() {
					defer inner.Done()
					_ = b[0]
					l.ReleasePayload()
				}()
				go func() {
					defer inner.Done()
					_ = b[0]
					l.ReleasePayload()
				}()
				r.ReleaseFrame()
				inner.Wait()
			}
		}(g)
	}
	wg.Wait()

	// Steady-state 0 allocs/op across GC when both frame and lease owners release.
	if !raceEnabled {
		for _, sz := range sizes {
			_, _, r := AcquirePooledSendPacketSlab(sz)
			r.ReleaseFrame()
			runtime.GC()
			allocs := testing.AllocsPerRun(50, func() {
				p, b, rel := AcquirePooledSendPacketSlab(sz)
				l := any(rel).(sendSlabPayloadLease)
				b[0] = 1
				p.Payload = b
				if !l.RetainPayload() {
					t.Fatalf("RetainPayload failed")
				}
				rel.ReleaseFrame()
				l.ReleasePayload()
			})
			if allocs != 0 {
				t.Fatalf("size=%d: pooled lease roundtrip allocs/op = %.1f, want 0", sz, allocs)
			}
		}
	}
}
