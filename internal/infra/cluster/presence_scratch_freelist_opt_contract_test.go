package cluster

import (
	"runtime"
	"sync"
	"testing"
)

// TestPresenceLeaderScratchFreelistOptContract locks down the failure modes of
// PresenceAuthorityClient's bounded GC-surviving leader-batch scratch freelist
// and power-of-2 capacity rounding:
//  1. Warmed scratch buffers survive runtime.GC() and allocate 0/op across
//     borrow/release cycles up to maxPooledPresenceLeaderGroups.
//  2. reusePresenceResultsSlice and scratch slice growth round capacities to
//     power-of-2 buckets (min 16, clamped at maxPooledPresenceLeaderGroups) so
//     small group counts (3->5->9->16) do not reallocate on every step.
//  3. Oversized bursts (> maxPooledPresenceLeaderGroups) drop oversized slices
//     cleanly on release.
//  4. Concurrent borrow/release under -race is race-free.
func TestPresenceLeaderScratchFreelistOptContract(t *testing.T) {
	t.Run("survives_gc_zero_allocs_and_rounds_capacity", func(t *testing.T) {
		if raceEnabled {
			t.Skip("skip strict alloc count under -race")
		}
		c := NewPresenceAuthorityClient(nil, nil)

		// Warm up one scratch entry to 64 groups.
		s := c.borrowPresenceLeaderBatchScratch()
		s.ensureGroupCapacity(64)
		c.releasePresenceLeaderBatchScratch(s, 2)

		// Force multiple GC cycles — sync.Pool would clear the scratch here.
		runtime.GC()
		runtime.GC()

		allocs := testing.AllocsPerRun(50, func() {
			sc := c.borrowPresenceLeaderBatchScratch()
			sc.ensureGroupCapacity(12)
			sc.ensureGroupCapacity(48)
			sc.ensureGroupCapacity(64)
			c.releasePresenceLeaderBatchScratch(sc, 2)
		})
		if allocs != 0 {
			t.Fatalf("borrow/ensure/release leader scratch after GC allocated %.1f allocs/op, want 0", allocs)
		}

		res := reusePresenceResultsSlice(nil, 3)
		if cap(res) < 16 {
			t.Fatalf("reusePresenceResultsSlice(nil, 3) cap = %d, want >= 16", cap(res))
		}
	})

	t.Run("oversized_drop_and_concurrent_race_safety", func(t *testing.T) {
		c := NewPresenceAuthorityClient(nil, nil)
		big := c.borrowPresenceLeaderBatchScratch()
		big.ensureGroupCapacity(maxPooledPresenceLeaderGroups + 32)
		c.releasePresenceLeaderBatchScratch(big, 2)

		next := c.borrowPresenceLeaderBatchScratch()
		if cap(next.groups) > maxPooledPresenceLeaderGroups || cap(next.indexes) > maxPooledPresenceLeaderGroups {
			t.Fatalf("oversized slices retained: groups=%d indexes=%d", cap(next.groups), cap(next.indexes))
		}
		c.releasePresenceLeaderBatchScratch(next, 0)

		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 40; i++ {
					sc := c.borrowPresenceLeaderBatchScratch()
					sc.ensureGroupCapacity((i % 48) + 1)
					c.releasePresenceLeaderBatchScratch(sc, 2)
				}
			}()
		}
		wg.Wait()
	})
}
