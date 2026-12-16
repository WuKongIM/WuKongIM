package diagnostics

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestHotspot16BoundedIndexAndTraceIDDetachOptContract defines the failure
// modes for Hotspot 16 in internal/observability/diagnostics before
// implementation:
//  1. boundedIndex and boundedRangeIndex must preserve exact FIFO event
//     retention per key, oldest-key eviction, and GC release of evicted keys,
//     while allocating 0 on steady-state Add calls to saturated keys and on
//     circular-ring key eviction.
//  2. Store.Record must detach retained Event.TraceID strings from oversized
//     caller slabs (e.g. pooled 512B/4MiB buffers) so GC reclaims the backing
//     slab even while the event stays retained in the ring.
func TestHotspot16BoundedIndexAndTraceIDDetachOptContract(t *testing.T) {
	t.Run("bounded_index_steady_state_zero_alloc_and_fifo", func(t *testing.T) {
		idx := newBoundedIndex(4, 3)
		for i := uint64(1); i <= 6; i++ {
			idx.Add("hot", i)
		}
		got := idx.Get("hot")
		want := []uint64{3, 4, 5, 6}
		if len(got) != len(want) {
			t.Fatalf("got=%v want=%v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("got=%v want=%v", got, want)
			}
		}

		// Saturated hot key must incur 0 allocations on subsequent Add calls.
		var nextID uint64 = 100
		allocs := testing.AllocsPerRun(200, func() {
			nextID++
			idx.Add("hot", nextID)
		})
		if allocs != 0 {
			t.Fatalf("boundedIndex.Add(saturated hot key) allocs=%.1f, want 0", allocs)
		}

		// Eviction preserves oldest-first FIFO across wrap-around.
		idx.Add("k2", 10)
		idx.Add("k3", 20)
		idx.Add("k4", 30) // evicts "hot"
		if idx.Len() != 3 || len(idx.Get("hot")) != 0 || len(idx.Get("k4")) != 1 {
			t.Fatalf("eviction broken: len=%d hot=%v k4=%v", idx.Len(), idx.Get("hot"), idx.Get("k4"))
		}
		idx.Add("k5", 40) // evicts "k2"
		if idx.Len() != 3 || len(idx.Get("k2")) != 0 || len(idx.Get("k5")) != 1 {
			t.Fatalf("wrap-around eviction broken: len=%d k2=%v k5=%v", idx.Len(), idx.Get("k2"), idx.Get("k5"))
		}
	})

	t.Run("bounded_range_index_steady_state_zero_alloc_and_fifo", func(t *testing.T) {
		idx := newBoundedRangeIndex(4, 3)
		for i := uint64(1); i <= 6; i++ {
			idx.Add("ch", rangeEntry{start: i, end: i, id: i})
		}
		if got := idx.Get("ch", 2); len(got) != 0 {
			t.Fatalf("evicted range still present: %v", got)
		}
		if got := idx.Get("ch", 6); len(got) != 1 || got[0] != 6 {
			t.Fatalf("retained range missing: %v", got)
		}

		var seq uint64 = 100
		allocs := testing.AllocsPerRun(200, func() {
			seq++
			idx.Add("ch", rangeEntry{start: seq, end: seq, id: seq})
		})
		if allocs != 0 {
			t.Fatalf("boundedRangeIndex.Add(saturated key) allocs=%.1f, want 0", allocs)
		}

		idx.Add("ch2", rangeEntry{start: 1, end: 1, id: 10})
		idx.Add("ch3", rangeEntry{start: 1, end: 1, id: 20})
		idx.Add("ch4", rangeEntry{start: 1, end: 1, id: 30})
		if len(idx.Get("ch", seq)) != 0 || len(idx.Get("ch4", 1)) != 1 {
			t.Fatalf("range index eviction broken")
		}
	})

	t.Run("store_record_detaches_trace_id_backing_slab", func(t *testing.T) {
		const slabBytes = 4 << 20
		store := NewStore(StoreOptions{
			Capacity:        16,
			MaxKeysPerIndex: 16,
			MaxEventsPerKey: 4,
			Now:             func() time.Time { return time.Unix(1700000000, 0).UTC() },
		})
		runtime.GC()
		runtime.GC()
		var before runtime.MemStats
		runtime.ReadMemStats(&before)

		for i := 0; i < 8; i++ {
			big := strings.Repeat(fmt.Sprintf("%x", i), slabBytes)
			traceID := big[:32]
			store.Record(Event{
				Stage:   StageRPCClient,
				TraceID: traceID,
			})
		}

		runtime.GC()
		runtime.GC()
		var after runtime.MemStats
		runtime.ReadMemStats(&after)

		// Without strings.Clone on Event.TraceID, 8 * 4 MiB = 32 MiB stays pinned.
		if int64(after.HeapAlloc)-int64(before.HeapAlloc) > 4<<20 {
			t.Fatalf("Store.Record pinned traceID backing slabs: heap delta=%d bytes (before=%d after=%d)",
				int64(after.HeapAlloc)-int64(before.HeapAlloc), before.HeapAlloc, after.HeapAlloc)
		}
		res := store.Query(context.Background(), Query{TraceID: strings.Repeat("0", 32)})
		if len(res.Events) != 1 || res.Events[0].TraceID != strings.Repeat("0", 32) {
			t.Fatalf("expected detached traceID event to remain queryable: %+v", res.Events)
		}
	})
}
