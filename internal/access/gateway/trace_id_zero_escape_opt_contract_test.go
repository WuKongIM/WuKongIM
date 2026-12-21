package gateway

import (
	"runtime"
	"testing"
)

// TestTraceIDBatchZeroEscapeOptContract defines all failure modes for the
// zero-escape inline-buffer, 64-ID batched, GC-surviving defaultTraceIDGenerator:
//  1. Refilling traceIDBatchGenerator does not heap-allocate its raw random
//     byte buffer (only 1 immutable string slab per 64 IDs).
//  2. Surviving runtime.GC() via bounded freelist keeps allocations for a
//     64-ID burst at <= 2 allocs (down from >= 8 allocs with 16-ID sync.Pool +
//     escaping raw buffer).
func TestTraceIDBatchZeroEscapeOptContract(t *testing.T) {
	if raceEnabled {
		t.Skip("allocation count check skipped under -race")
	}

	// Warm up generator freelist and survive a forced GC cycle.
	_ = defaultTraceIDGenerator()
	runtime.GC()

	var sink string
	allocsPer64 := testing.AllocsPerRun(20, func() {
		for i := 0; i < 64; i++ {
			sink = defaultTraceIDGenerator()
		}
	})
	_ = sink
	// With 64-ID slabs and zero-escape inline raw/hex buffers, 64 IDs allocate 1 slab (vs 8 allocs before).
	if allocsPer64 > 2 {
		t.Fatalf("defaultTraceIDGenerator allocs per 64 IDs = %.1f, want <= 2 (raw buffer escape or 16-ID batch still active)", allocsPer64)
	}
}
