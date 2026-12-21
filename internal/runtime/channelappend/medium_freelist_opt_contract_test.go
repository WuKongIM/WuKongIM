package channelappend

import (
	"runtime"
	"sync"
	"testing"
)

// TestMediumFreelistOptContract defines all failure modes for bounded
// GC-surviving freelists on small/medium channelappend recipient dispatch
// scratches and plan backings:
//  1. Medium recipientDispatchScratch (<= 512), medium recipientPlanBacking
//     (<= 1024), and smallRecipientPlanBacking (1..2) survive runtime.GC()
//     cycles with 0 heap allocations on re-acquire.
//  2. Releasing more entries than each freelist bound stays strictly capped
//     and clears stale UID/recipient/target pointers before retaining.
//  3. Concurrent acquire/release passes cleanly under -race.
func TestMediumFreelistOptContract(t *testing.T) {
	// 1. Medium recipientDispatchScratch (<= 512) survives GC.
	sc := acquireRecipientDispatchScratch(200)
	sc.authorityUIDs = make([]string, 0, 200)
	sc.authorityResults = make([]RecipientAuthorityResult, 0, 200)
	releaseRecipientDispatchScratch(sc)

	// 2. Medium recipientPlanBacking (<= 1024) survives GC.
	pb := acquireRecipientPlanBacking(200)
	pb.refs.Store(1)
	pb.Release()

	// 3. Small plan backing (1..2) survives GC.
	sb := acquireSmallPlanBacking()
	sb.recipients[0] = Recipient{UID: "u-stale"}
	sb.Release()

	runtime.GC()
	runtime.GC()

	allocsScratch := testing.AllocsPerRun(20, func() {
		s := acquireRecipientDispatchScratch(200)
		if cap(s.authorityUIDs) < 200 || cap(s.authorityResults) < 200 {
			t.Fatalf("medium dispatch scratch lost capacity across GC: uids=%d res=%d", cap(s.authorityUIDs), cap(s.authorityResults))
		}
		releaseRecipientDispatchScratch(s)
		runtime.GC()
	})
	if allocsScratch != 0 {
		t.Fatalf("acquireRecipientDispatchScratch(200) across GC allocs/op = %.2f, want 0", allocsScratch)
	}

	allocsBacking := testing.AllocsPerRun(20, func() {
		b := acquireRecipientPlanBacking(200)
		if cap(b.recipients) < 200 {
			t.Fatalf("medium plan backing lost capacity across GC: cap=%d", cap(b.recipients))
		}
		b.refs.Store(1)
		b.Release()
		runtime.GC()
	})
	if allocsBacking != 0 {
		t.Fatalf("acquireRecipientPlanBacking(200) across GC allocs/op = %.2f, want 0", allocsBacking)
	}

	allocsSmall := testing.AllocsPerRun(20, func() {
		b := acquireSmallPlanBacking()
		if b.recipients[0].UID != "" {
			t.Fatalf("small plan backing leaked stale UID %q", b.recipients[0].UID)
		}
		b.Release()
		runtime.GC()
	})
	if allocsSmall != 0 {
		t.Fatalf("acquireSmallPlanBacking across GC allocs/op = %.2f, want 0", allocsSmall)
	}

	// Strict freelist cap verification.
	for i := 0; i < mediumRecipientDispatchScratchSlots*2; i++ {
		releaseRecipientDispatchScratch(&recipientDispatchScratch{})
	}
	mediumRecipientDispatchScratchFreelist.mu.Lock()
	if mediumRecipientDispatchScratchFreelist.count != mediumRecipientDispatchScratchSlots {
		mediumRecipientDispatchScratchFreelist.mu.Unlock()
		t.Fatalf("mediumRecipientDispatchScratchFreelist.count = %d, want %d",
			mediumRecipientDispatchScratchFreelist.count, mediumRecipientDispatchScratchSlots)
	}
	mediumRecipientDispatchScratchFreelist.mu.Unlock()

	for i := 0; i < mediumPlanBackingSlots*2; i++ {
		b := &recipientPlanBacking{}
		b.refs.Store(1)
		b.Release()
	}
	mediumPlanBackingFreelist.mu.Lock()
	if mediumPlanBackingFreelist.count != mediumPlanBackingSlots {
		mediumPlanBackingFreelist.mu.Unlock()
		t.Fatalf("mediumPlanBackingFreelist.count = %d, want %d",
			mediumPlanBackingFreelist.count, mediumPlanBackingSlots)
	}
	mediumPlanBackingFreelist.mu.Unlock()

	for i := 0; i < smallPlanBackingSlots*2; i++ {
		b := &smallRecipientPlanBacking{}
		b.refs.Store(1)
		b.Release()
	}
	smallPlanBackingFreelist.mu.Lock()
	if smallPlanBackingFreelist.count != smallPlanBackingSlots {
		smallPlanBackingFreelist.mu.Unlock()
		t.Fatalf("smallPlanBackingFreelist.count = %d, want %d",
			smallPlanBackingFreelist.count, smallPlanBackingSlots)
	}
	smallPlanBackingFreelist.mu.Unlock()

	// Concurrent race check.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				s := acquireRecipientDispatchScratch(64)
				releaseRecipientDispatchScratch(s)
				b := acquireRecipientPlanBacking(64)
				b.refs.Store(1)
				b.Release()
				sm := acquireSmallPlanBacking()
				sm.Release()
			}
		}()
	}
	wg.Wait()
}
