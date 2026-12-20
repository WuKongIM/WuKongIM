package delivery

import (
	"runtime"
	"sync"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
)

// TestRuntimePlanScratchFreelistOptContract locks down the GC-surviving bounded
// freelist for Runtime.processPlan's planProcessScratch:
//  1. Warmed scratch buffers survive runtime.GC() and allocate 0/op on reuse.
//  2. Oversized buffers (> maxPooledPlanResults / maxPooledPlanRoutes) are
//     dropped on release without polluting the freelist.
//  3. Concurrent borrow/release under -race is safe and clears references.
func TestRuntimePlanScratchFreelistOptContract(t *testing.T) {
	t.Run("survives_gc_zero_allocs", func(t *testing.T) {
		if raceEnabled {
			t.Skip("skip strict alloc count under -race")
		}
		rt := NewRuntime(RuntimeOptions{LocalNodeID: 1})
		sc := rt.borrowPlanProcessScratch()
		sc.results = make([]TargetPresenceResult, 0, 32)
		sc.presenceRoutes = make([]onlinedelivery.Route, 0, 64)
		rt.releasePlanProcessScratch(sc)

		runtime.GC()
		runtime.GC()

		allocs := testing.AllocsPerRun(50, func() {
			s := rt.borrowPlanProcessScratch()
			if cap(s.results) < 32 || cap(s.presenceRoutes) < 64 {
				t.Fatalf("planProcessScratch lost across GC: results=%d routes=%d", cap(s.results), cap(s.presenceRoutes))
			}
			rt.releasePlanProcessScratch(s)
		})
		if allocs != 0 {
			t.Fatalf("borrow/releasePlanProcessScratch after GC allocated %.1f allocs/op, want 0", allocs)
		}
	})

	t.Run("oversized_drop_and_concurrent_race_safety", func(t *testing.T) {
		rt := NewRuntime(RuntimeOptions{LocalNodeID: 1})
		big := rt.borrowPlanProcessScratch()
		big.results = make([]TargetPresenceResult, 0, maxPooledPlanResults+16)
		big.presenceRoutes = make([]onlinedelivery.Route, 0, maxPooledPlanRoutes+16)
		rt.releasePlanProcessScratch(big)

		next := rt.borrowPlanProcessScratch()
		if cap(next.results) > maxPooledPlanResults || cap(next.presenceRoutes) > maxPooledPlanRoutes {
			t.Fatalf("oversized planProcessScratch slices retained: results=%d routes=%d", cap(next.results), cap(next.presenceRoutes))
		}
		rt.releasePlanProcessScratch(next)

		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 40; i++ {
					s := rt.borrowPlanProcessScratch()
					rt.releasePlanProcessScratch(s)
				}
			}()
		}
		wg.Wait()
	})
}
