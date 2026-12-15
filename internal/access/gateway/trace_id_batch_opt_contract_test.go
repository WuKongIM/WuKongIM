package gateway

import (
	"errors"
	"sync"
	"testing"
)

// TestDefaultTraceIDGeneratorBatchOptContract defines all failure modes for
// batched random TraceID generation before implementation:
//  1. Every generated TraceID is a 32-char lowercase hexadecimal string.
//  2. High-concurrency generation (8 goroutines x 1,000 IDs) produces 100%
//     distinct IDs with zero data races under -race.
//  3. When crypto/rand fails, the monotonic fallback path still produces
//     non-empty distinct IDs.
//  4. Amortized allocations per call drop well below 1 alloc/op (<= 0.25
//     allocs/op via 16-ID slab batching).
func TestDefaultTraceIDGeneratorBatchOptContract(t *testing.T) {
	isLowerHex32 := func(s string) bool {
		if len(s) != 32 {
			return false
		}
		for i := 0; i < len(s); i++ {
			c := s[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
				return false
			}
		}
		return true
	}

	const goroutines = 8
	const perG = 1000
	results := make([][]string, goroutines)
	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ids := make([]string, perG)
			for i := 0; i < perG; i++ {
				id := defaultTraceIDGenerator()
				if !isLowerHex32(id) {
					t.Errorf("invalid trace id %q", id)
					return
				}
				ids[i] = id
			}
			results[idx] = ids
		}(g)
	}
	wg.Wait()

	seen := make(map[string]struct{}, goroutines*perG)
	for _, batch := range results {
		for _, id := range batch {
			if _, dup := seen[id]; dup {
				t.Fatalf("duplicate trace id generated: %q", id)
			}
			seen[id] = struct{}{}
		}
	}

	// 3. Fallback on rand failure produces non-empty distinct IDs.
	orig := traceIDRandRead
	traceIDRandRead = func([]byte) (int, error) { return 0, errors.New("rand unavailable") }
	t.Cleanup(func() { traceIDRandRead = orig })
	var batcher traceIDBatchGenerator
	fb1 := batcher.next()
	fb2 := batcher.next()
	if fb1 == "" || fb2 == "" || fb1 == fb2 {
		t.Fatalf("fallback trace ids invalid: %q, %q", fb1, fb2)
	}
	traceIDRandRead = orig

	// 4. Amortized allocations per call must be <= 0.25 allocs/op.
	if !raceEnabled {
		var sink string
		allocs := testing.AllocsPerRun(256, func() {
			sink = defaultTraceIDGenerator()
		})
		_ = sink
		if allocs > 0.25 {
			t.Fatalf("defaultTraceIDGenerator allocs/op = %.3f, want <= 0.25", allocs)
		}
	}
}
