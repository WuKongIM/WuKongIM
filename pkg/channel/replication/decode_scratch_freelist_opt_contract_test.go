package replication

import (
	"runtime"
	"sync"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
)

// TestDecodeScratchFreelistOptContract defines all failure modes for Target 8c:
//  1. exchangeDecodeScratch survives runtime.GC() in a bounded GC-surviving
//     freelist with 0 allocs/op on steady acquire/release.
//  2. Retained scratch slices clear all references and drop > maxPooledDecodePatches.
//  3. recordSlabArena.alloc rounds slab capacity up to power-of-2 (>= 8, capped at
//     MaxExchangeBatchItems) so varying decode record counts (3 -> 5 -> 8) reuse
//     the same slab without step-reallocation.
//  4. Concurrent acquire/release passes cleanly under -race.
func TestDecodeScratchFreelistOptContract(t *testing.T) {
	t.Run("exchange_decode_scratch_survives_gc", func(t *testing.T) {
		sc := acquireExchangeDecodeScratch()
		var dummy string
		sc.strPatches = append(make([]codecStringPatch, 0, 64), codecStringPatch{dst: &dummy})
		sc.bytesPatches = append(make([]codecBytesPatch, 0, 64), codecBytesPatch{})
		sc.strOffsets = append(make([]int, 0, 64), 12)
		releaseExchangeDecodeScratch(sc)

		runtime.GC()
		runtime.GC()

		sc2 := acquireExchangeDecodeScratch()
		if cap(sc2.strPatches) < 64 || cap(sc2.bytesPatches) < 64 || cap(sc2.strOffsets) < 64 {
			t.Fatalf("exchangeDecodeScratch lost capacity across GC: str=%d bytes=%d off=%d",
				cap(sc2.strPatches), cap(sc2.bytesPatches), cap(sc2.strOffsets))
		}
		if sc2.strPatches[:cap(sc2.strPatches)][0].dst != nil {
			t.Fatalf("exchangeDecodeScratch.strPatches not cleared on release")
		}
		releaseExchangeDecodeScratch(sc2)

		if !raceEnabled {
			allocs := testing.AllocsPerRun(50, func() {
				s := acquireExchangeDecodeScratch()
				releaseExchangeDecodeScratch(s)
			})
			if allocs != 0 {
				t.Fatalf("steady exchangeDecodeScratch allocs/op = %.2f, want 0", allocs)
			}
		}

		// Oversized slices must drop on release.
		big := acquireExchangeDecodeScratch()
		big.strPatches = make([]codecStringPatch, 0, maxPooledDecodePatches+16)
		releaseExchangeDecodeScratch(big)
		if big.strPatches != nil {
			t.Fatalf("oversized strPatches not dropped on release")
		}
	})

	t.Run("record_slab_arena_pow2_growth", func(t *testing.T) {
		var arena recordSlabArena
		arena.init(nil, 3)
		r1 := arena.alloc(3)
		if len(r1) != 3 {
			t.Fatalf("len(r1) = %d, want 3", len(r1))
		}
		if cap(arena.backing) != 8 {
			t.Fatalf("recordSlabArena backing cap = %d, want pow2 min 8", cap(arena.backing))
		}
		// Next alloc of 5 fits inside the same 8-slot backing with 0 new allocs.
		basePtr := &arena.backing[0]
		r2 := arena.alloc(5)
		if len(r2) != 5 {
			t.Fatalf("len(r2) = %d, want 5", len(r2))
		}
		if &arena.backing[0] != basePtr {
			t.Fatalf("recordSlabArena reallocated when 3+5 <= 8")
		}
		// Ensure backing slice cap is capped at MaxExchangeBatchItems when size <= MaxExchangeBatchItems.
		var arena2 recordSlabArena
		arena2.init(nil, 130)
		_ = arena2.alloc(130)
		if cap(arena2.backing) != MaxExchangeBatchItems {
			t.Fatalf("recordSlabArena(130) cap = %d, want %d", cap(arena2.backing), MaxExchangeBatchItems)
		}
		// Still handles > MaxExchangeBatchItems without truncation.
		var arena3 recordSlabArena
		arena3.init(nil, 1)
		rBig := arena3.alloc(MaxExchangeBatchItems + 10)
		if len(rBig) != MaxExchangeBatchItems+10 {
			t.Fatalf("len(rBig) = %d, want %d", len(rBig), MaxExchangeBatchItems+10)
		}
	})

	t.Run("concurrent_freelist_race", func(t *testing.T) {
		var wg sync.WaitGroup
		for g := 0; g < 12; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 64; i++ {
					s := acquireExchangeDecodeScratch()
					s.strOffsets = append(s.strOffsets, i)
					releaseExchangeDecodeScratch(s)
					var a recordSlabArena
					a.init(nil, 4)
					_ = a.alloc(2)
					_ = ch.Record{}
				}
			}()
		}
		wg.Wait()
	})
}
