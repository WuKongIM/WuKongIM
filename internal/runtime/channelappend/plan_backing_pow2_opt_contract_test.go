package channelappend

import (
	"runtime"
	"testing"
)

// TestRecipientPlanBackingPow2OptContract defines all failure modes for
// power-of-2 capacity rounding on recipientPlanBacking and expanding
// mediumPlanBackingSlots to 64 before implementation:
//  1. planBackingAllocCap rounds need up to next power-of-2 >= minCap, clamped
//     to maxCap, and never exceeds maxRecCap / maxPooledPlanTargets so recycled
//     backings are never discarded on recycle().
//  2. acquireRecipientPlanBacking preserves exact len(b.recipients) == recipientCount
//     while rounding cap(b.recipients) up so mixed group sizes cycling through
//     mediumPlanBackingFreelist avoid staircase reallocations and stabilize to
//     0 allocs/op.
//  3. mediumPlanBackingSlots retains 64 concurrent backings across GC.
func TestRecipientPlanBackingPow2OptContract(t *testing.T) {
	if mediumPlanBackingSlots < 64 {
		t.Fatalf("mediumPlanBackingSlots = %d, want >= 64", mediumPlanBackingSlots)
	}

	// 1. Capacity rounding bounds check.
	for _, tc := range []struct {
		need, minCap, maxCap, want int
	}{
		{1, 32, 1024, 32},
		{32, 32, 1024, 32},
		{33, 32, 1024, 64},
		{129, 32, 1024, 256},
		{513, 32, 1024, 1024},
		{1024, 32, 1024, 1024},
		{1025, 32, 16384, 2048},
		{12000, 32, 16384, 16384},
		{17, 16, 512, 32},
		{600, 16, 512, 600},
	} {
		if got := planBackingAllocCap(tc.need, tc.minCap, tc.maxCap); got != tc.want {
			t.Fatalf("planBackingAllocCap(%d, %d, %d) = %d, want %d", tc.need, tc.minCap, tc.maxCap, got, tc.want)
		}
	}

	// 2. Exact len and rounded cap on fresh acquire; recycle must NOT discard.
	b := acquireRecipientPlanBacking(50)
	if len(b.recipients) != 50 {
		t.Fatalf("len(b.recipients) = %d, want 50", len(b.recipients))
	}
	if cap(b.recipients) < 64 || cap(b.recipients) > maxPooledPlanRecipients {
		t.Fatalf("cap(b.recipients) = %d, want in [64, %d]", cap(b.recipients), maxPooledPlanRecipients)
	}
	targets := b.ensureTargetsCap(17)
	if len(targets) != 0 || cap(targets) < 32 || cap(targets) > maxPooledPlanTargets {
		t.Fatalf("targets len=%d cap=%d, want len=0 cap in [32, %d]", len(targets), cap(targets), maxPooledPlanTargets)
	}
	b.refs.Store(1)
	b.Release()

	// 3. Mixed group sizes cycling through medium freelist stabilize to 0 allocs/op.
	if !raceEnabled {
		// Warm a few backings with mixed sizes up to 500.
		sizes := []int{5, 12, 24, 30, 50, 100, 200, 250, 500, 180, 40, 10}
		for range 4 {
			for _, sz := range sizes {
				pb := acquireRecipientPlanBacking(sz)
				_ = pb.ensureTargetsCap(min(sz, 128))
				pb.refs.Store(1)
				pb.Release()
			}
		}
		runtime.GC()

		idx := 0
		allocs := testing.AllocsPerRun(200, func() {
			sz := sizes[idx%len(sizes)]
			idx++
			pb := acquireRecipientPlanBacking(sz)
			if len(pb.recipients) != sz {
				t.Fatalf("len=%d want %d", len(pb.recipients), sz)
			}
			_ = pb.ensureTargetsCap(min(sz, 128))
			pb.refs.Store(1)
			pb.Release()
		})
		if allocs != 0 {
			t.Fatalf("mixed group sizes acquire/release allocs = %.1f/op, want 0", allocs)
		}
	}

	// 4. 64 concurrent medium backings survive GC inside mediumPlanBackingFreelist.
	held := make([]*recipientPlanBacking, 64)
	for i := range held {
		held[i] = acquireRecipientPlanBacking(64)
		held[i].refs.Store(1)
	}
	for _, pb := range held {
		pb.Release()
	}
	runtime.GC()
	mediumPlanBackingFreelist.mu.Lock()
	gotCount := mediumPlanBackingFreelist.count
	mediumPlanBackingFreelist.mu.Unlock()
	if gotCount < 64 {
		t.Fatalf("mediumPlanBackingFreelist.count = %d after 64 releases + GC, want >= 64", gotCount)
	}
}
