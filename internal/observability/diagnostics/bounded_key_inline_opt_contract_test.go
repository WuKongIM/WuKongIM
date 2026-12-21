package diagnostics

import (
	"fmt"
	"testing"
)

// TestBoundedKeyIndexInlineSlotOptContract defines all failure modes for
// inline-first boundedKeySlot storage in boundedKeyIndex before implementation:
//  1. Exact FIFO behavior across maxEvents == 0, 1, 3 (inline wraparound),
//     4 (inline boundary), and 6 (promotion to extra on 5th event + wraparound).
//  2. Get(key) always returns an isolated slice copy (mutating it must not
//     corrupt either inline or extra storage).
//  3. Eviction + slot recycling resets count=0 and reuses promoted extra
//     capacity cleanly at 0 allocs/op.
//  4. Fresh keys receiving 1..4 events incur ZERO per-key []uint64 slice
//     allocations (dramatically fewer total allocs than 1 alloc per fresh key).
func TestBoundedKeyIndexInlineSlotOptContract(t *testing.T) {
	t.Run("fifo_semantics_across_inline_and_promoted_boundaries", func(t *testing.T) {
		// maxEvents == 0 stores nothing.
		idx0 := newBoundedIndex(0, 4)
		idx0.Add("k1", 1)
		if got := idx0.Get("k1"); len(got) != 0 {
			t.Fatalf("maxEvents=0 Get = %v, want empty", got)
		}

		// maxEvents == 1 inline wraparound.
		idx1 := newBoundedIndex(1, 4)
		idx1.Add("k1", 10)
		idx1.Add("k1", 20)
		if got := idx1.Get("k1"); len(got) != 1 || got[0] != 20 {
			t.Fatalf("maxEvents=1 Get = %v, want [20]", got)
		}

		// maxEvents == 3 inline wraparound without extra allocation.
		idx3 := newBoundedIndex(3, 4)
		for id := uint64(1); id <= 5; id++ {
			idx3.Add("k1", id)
		}
		got3 := idx3.Get("k1")
		want3 := []uint64{3, 4, 5}
		if len(got3) != len(want3) || got3[0] != 3 || got3[1] != 4 || got3[2] != 5 {
			t.Fatalf("maxEvents=3 Get = %v, want %v", got3, want3)
		}
		// Mutating returned slice must not affect stored inline array.
		got3[0] = 999
		if check := idx3.Get("k1"); check[0] != 3 {
			t.Fatalf("Get did not isolate inline storage: got %v", check)
		}

		// maxEvents == 4 inline boundary wraparound.
		idx4 := newBoundedIndex(4, 4)
		for id := uint64(1); id <= 6; id++ {
			idx4.Add("k1", id)
		}
		got4 := idx4.Get("k1")
		if len(got4) != 4 || got4[0] != 3 || got4[1] != 4 || got4[2] != 5 || got4[3] != 6 {
			t.Fatalf("maxEvents=4 Get = %v, want [3 4 5 6]", got4)
		}

		// maxEvents == 6 promotion from inline[4] to extra at 5th event + wraparound.
		idx6 := newBoundedIndex(6, 2)
		for id := uint64(1); id <= 4; id++ {
			idx6.Add("k1", id)
		}
		if got := idx6.Get("k1"); len(got) != 4 || got[3] != 4 {
			t.Fatalf("before promotion Get = %v, want [1 2 3 4]", got)
		}
		idx6.Add("k1", 5)
		idx6.Add("k1", 6)
		idx6.Add("k1", 7)
		idx6.Add("k1", 8)
		got6 := idx6.Get("k1")
		want6 := []uint64{3, 4, 5, 6, 7, 8}
		if len(got6) != len(want6) {
			t.Fatalf("promoted Get = %v, want %v", got6, want6)
		}
		for i := range want6 {
			if got6[i] != want6[i] {
				t.Fatalf("promoted Get[%d] = %d, want %d (full=%v)", i, got6[i], want6[i], got6)
			}
		}
		got6[0] = 777
		if check := idx6.Get("k1"); check[0] != 3 {
			t.Fatalf("Get did not isolate promoted extra storage: got %v", check)
		}

		// Evict k1 by adding k2, k3 and verify recycled slot works cleanly for both <=4 and >4 events.
		idx6.Add("k2", 100)
		idx6.Add("k3", 200)
		if got := idx6.Get("k1"); len(got) != 0 {
			t.Fatalf("evicted k1 still present: %v", got)
		}
		if got := idx6.Get("k3"); len(got) != 1 || got[0] != 200 {
			t.Fatalf("recycled slot k3 Get = %v, want [200]", got)
		}
		for id := uint64(201); id <= 207; id++ {
			idx6.Add("k3", id)
		}
		got3Prom := idx6.Get("k3")
		if len(got3Prom) != 6 || got3Prom[0] != 202 || got3Prom[5] != 207 {
			t.Fatalf("recycled slot promoted Get = %v, want [202..207]", got3Prom)
		}
	})

	t.Run("fresh_keys_with_up_to_4_events_incur_zero_per_key_slice_allocs", func(t *testing.T) {
		if raceEnabled {
			t.Skip("alloc count check disabled under -race")
		}
		const nKeys = 500
		keys := make([]string, nKeys)
		for i := range keys {
			keys[i] = fmt.Sprintf("fresh-trace-%05d", i)
		}
		allocs := testing.AllocsPerRun(20, func() {
			idx := newBoundedIndex(defaultMaxEventsKey, defaultMaxKeysIndex)
			for i, k := range keys {
				idx.Add(k, uint64(i*4+1))
				idx.Add(k, uint64(i*4+2))
				idx.Add(k, uint64(i*4+3))
				idx.Add(k, uint64(i*4+4))
			}
		})
		// Before optimization: 500 fresh keys allocated 500 individual []uint64
		// slices plus map/slice growth (~550+ allocs). With inline [4]uint64 slots,
		// only map buckets + order/slots slice growth allocate (< 120 allocs).
		if allocs >= 200 {
			t.Fatalf("500 fresh keys x 4 events allocs = %.1f, want < 200 (zero per-key []uint64 slices)", allocs)
		}
	})

	t.Run("promoted_slot_recycle_zero_alloc", func(t *testing.T) {
		if raceEnabled {
			t.Skip("alloc count check disabled under -race")
		}
		const (
			maxEvents = 8
			maxKeys   = 8
		)
		idx := newBoundedIndex(maxEvents, maxKeys)
		keys := make([]string, 64)
		for i := range keys {
			keys[i] = fmt.Sprintf("prom-key-%03d", i)
		}
		// Warm every slot past inline capacity so extra slices are allocated.
		for i := range maxKeys {
			for j := range maxEvents {
				idx.Add(keys[i], uint64(i*100+j+1))
			}
		}
		cursor := maxKeys
		var id uint64 = 10000
		allocs := testing.AllocsPerRun(100, func() {
			k := keys[cursor%len(keys)]
			cursor++
			for range 6 {
				id++
				idx.Add(k, id)
			}
		})
		if allocs != 0 {
			t.Fatalf("promoted slot recycle (6 events/key) allocs = %.1f/op, want 0", allocs)
		}
	})

	t.Run("order_and_slots_never_overshoot_maxKeys", func(t *testing.T) {
		const maxKeys = 1000
		idx := newBoundedIndex(defaultMaxEventsKey, maxKeys)
		for i := range maxKeys + 200 {
			idx.Add(fmt.Sprintf("cap-key-%05d", i), uint64(i+1))
		}
		if cap(idx.order) > maxKeys {
			t.Fatalf("cap(idx.order) = %d, want <= %d", cap(idx.order), maxKeys)
		}
		if cap(idx.slots) > maxKeys {
			t.Fatalf("cap(idx.slots) = %d, want <= %d", cap(idx.slots), maxKeys)
		}
	})
}
