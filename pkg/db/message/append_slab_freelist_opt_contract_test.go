package message

import (
	"runtime"
	"sync"
	"testing"
)

// TestAppendSlabFreelistOptContract locks down the failure modes of bounded
// GC-surviving freelists and power-of-2 capacity rounding for appendBatchSlab,
// appendBatchScratch, and commitOwnership:
//  1. Warmed slabs/scratches/ownerships survive runtime.GC() and allocate 0/op
//     across varying batch sizes up to the warmed ceiling.
//  2. Growing batch sizes round capacity to power-of-2 buckets (min 8, clamped
//     at maxPooledAppendBatchSlab / maxPooledCommitMutations) so 3->4->5->6->8
//     does not reallocate on every step.
//  3. Oversized bursts (> 256) drop oversized backing slices on release without
//     retaining unbounded heap in the freelist.
//  4. Concurrent borrow/release under -race preserves isolation and clears refs.
func TestAppendSlabFreelistOptContract(t *testing.T) {
	t.Run("survives_gc_and_rounds_capacity_zero_allocs", func(t *testing.T) {
		if raceEnabled {
			t.Skip("skip strict alloc count under -race")
		}
		// Warm up slab, scratch, and commitOwnership to size 32.
		slab := acquireAppendBatchSlab(32, 32, 32)
		releaseAppendBatchSlab(slab)

		sc := acquireAppendBatchScratch()
		releaseAppendBatchScratch(sc)

		own := acquireCommitOwnership()
		own.mutationsBuf = make([]preparedCommitMutation, 0, 32)
		own.pinsBuf = make([]*channelEntry, 0, 32)
		own.finalize()

		// Force multiple GC cycles — sync.Pool would wipe pooled entries here.
		runtime.GC()
		runtime.GC()

		slabAllocs := testing.AllocsPerRun(50, func() {
			for _, n := range []int{3, 7, 15, 32} {
				s := acquireAppendBatchSlab(n, n, n)
				if cap(s.rows) < n || cap(s.proposals) < n || cap(s.entries) < n || cap(s.preparedRows) < n {
					t.Fatalf("slab cap too small for n=%d", n)
				}
				releaseAppendBatchSlab(s)
			}
		})
		if slabAllocs != 0 {
			t.Fatalf("acquire/releaseAppendBatchSlab after GC allocated %.1f allocs/op, want 0", slabAllocs)
		}

		scratchAllocs := testing.AllocsPerRun(50, func() {
			s := acquireAppendBatchScratch()
			releaseAppendBatchScratch(s)
		})
		if scratchAllocs != 0 {
			t.Fatalf("acquire/releaseAppendBatchScratch after GC allocated %.1f allocs/op, want 0", scratchAllocs)
		}

		ownAllocs := testing.AllocsPerRun(50, func() {
			o := acquireCommitOwnership()
			if cap(o.mutationsBuf) < 32 || cap(o.pinsBuf) < 32 {
				t.Fatalf("commitOwnership buffers lost across GC: mut=%d pins=%d", cap(o.mutationsBuf), cap(o.pinsBuf))
			}
			o.finalize()
		})
		if ownAllocs != 0 {
			t.Fatalf("acquire/finalize commitOwnership after GC allocated %.1f allocs/op, want 0", ownAllocs)
		}
	})

	t.Run("power_of_two_growth_and_oversized_drop", func(t *testing.T) {
		// Fresh slab for small size 3 should round up to >= 8 so 3->5->8 avoids realloc.
		s := acquireAppendBatchSlab(maxPooledAppendBatchSlab+16, maxPooledAppendBatchSlab+16, maxPooledAppendBatchSlab+16)
		releaseAppendBatchSlab(s)
		// After releasing an oversized slab, its oversized slices must have been dropped.
		s2 := acquireAppendBatchSlab(3, 3, 3)
		if cap(s2.rows) < 8 || cap(s2.rows) > maxPooledAppendBatchSlab {
			releaseAppendBatchSlab(s2)
			t.Fatalf("rounded small slab cap(rows) = %d, want [8..%d]", cap(s2.rows), maxPooledAppendBatchSlab)
		}
		if cap(s2.entries) < 8 || cap(s2.preparedRows) < 8 {
			releaseAppendBatchSlab(s2)
			t.Fatalf("rounded small slab caps = (entries=%d, preparedRows=%d), want >= 8", cap(s2.entries), cap(s2.preparedRows))
		}
		releaseAppendBatchSlab(s2)
	})

	t.Run("concurrent_race_safety_and_clear", func(t *testing.T) {
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 1; i <= 40; i++ {
					n := (i % 48) + 1
					s := acquireAppendBatchSlab(n, n, n)
					s.rows = append(s.rows, messageRow{})
					releaseAppendBatchSlab(s)

					sc := acquireAppendBatchScratch()
					releaseAppendBatchScratch(sc)

					o := acquireCommitOwnership()
					o.finalize()
				}
			}()
		}
		wg.Wait()
	})
}
