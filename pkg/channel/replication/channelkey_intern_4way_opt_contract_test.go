package replication

import (
	"fmt"
	"sync"
	"testing"
)

// TestInternExchangeChannelKeySetAssociativeOptContract defines the failure
// modes for upgrading internExchangeChannelKey from 1-way direct-mapped to a
// 4-way set-associative cache with 2-hit admission:
//  1. Four distinct hot ChannelKeys hashing to the exact same set must coexist
//     simultaneously and hit at 0 allocs/op without thrashing each other.
//  2. One-shot cold keys colliding on that same set must still incur <= 1 alloc
//     and MUST NOT evict any of the four already-promoted warm keys.
//  3. Concurrent mixed hot hits and cold churn remain race-free and exact.
func TestInternExchangeChannelKeySetAssociativeOptContract(t *testing.T) {
	hotKeys := make([][]byte, 0, 4)
	anchor := []byte("2:assoc4-hot-anchor-0")
	targetSet := exchangeChannelKeyHash(anchor) & (exchangeChannelKeyInternSlots - 1)
	hotKeys = append(hotKeys, anchor)

	coldKeys := make([][]byte, 0, 20)
	for i := 0; i < 400000 && (len(hotKeys) < 4 || len(coldKeys) < 20); i++ {
		cand := []byte(fmt.Sprintf("2:assoc4-cand-%d", i))
		if exchangeChannelKeyHash(cand)&(exchangeChannelKeyInternSlots-1) != targetSet {
			continue
		}
		if len(hotKeys) < 4 {
			hotKeys = append(hotKeys, cand)
		} else {
			coldKeys = append(coldKeys, cand)
		}
	}
	if len(hotKeys) < 4 || len(coldKeys) < 20 {
		t.Fatalf("failed to build colliding test keys: hot=%d cold=%d", len(hotKeys), len(coldKeys))
	}

	// Promote all 4 hot keys via two consecutive observations each (2-hit admission).
	for idx, raw := range hotKeys {
		k1, ok1 := internExchangeChannelKey(raw)
		k2, ok2 := internExchangeChannelKey(raw)
		if !ok1 || !ok2 || string(k1) != string(raw) || string(k2) != string(raw) {
			t.Fatalf("promote hot[%d] failed: (%q,%v) (%q,%v)", idx, k1, ok1, k2, ok2)
		}
	}

	// All 4 colliding hot keys must coexist simultaneously at 0 allocs/op.
	allocs := testing.AllocsPerRun(200, func() {
		for _, raw := range hotKeys {
			k, ok := internExchangeChannelKey(raw)
			if !ok || string(k) != string(raw) {
				t.Fatalf("hot hit mismatch: got (%q,%v) want %q", k, ok, raw)
			}
		}
	})
	if allocs != 0 {
		t.Fatalf("4 colliding hot keys allocs/op = %.1f, want 0 (set-associative coexistence)", allocs)
	}

	// 20 distinct one-shot cold keys colliding on the same set must each take <= 1 alloc
	// and must not evict any of the 4 promoted hot keys.
	cursor := 0
	coldAllocs := testing.AllocsPerRun(15, func() {
		raw := coldKeys[cursor%len(coldKeys)]
		cursor++
		k, ok := internExchangeChannelKey(raw)
		if !ok || string(k) != string(raw) {
			t.Fatalf("cold miss mismatch: got (%q,%v) want %q", k, ok, raw)
		}
	})
	if coldAllocs > 1 {
		t.Fatalf("cold one-shot miss allocs = %.1f, want <= 1", coldAllocs)
	}

	afterColdAllocs := testing.AllocsPerRun(200, func() {
		for _, raw := range hotKeys {
			k, ok := internExchangeChannelKey(raw)
			if !ok || string(k) != string(raw) {
				t.Fatalf("post-cold hot hit mismatch: got (%q,%v) want %q", k, ok, raw)
			}
		}
	})
	if afterColdAllocs != 0 {
		t.Fatalf("one-shot cold keys evicted one of the 4 warm ways: allocs = %.1f, want 0", afterColdAllocs)
	}

	// Concurrent race-freedom under hot hits + cold churn on the same set.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		worker := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			for iter := 0; iter < 500; iter++ {
				var raw []byte
				if (iter+worker)%3 == 0 {
					raw = coldKeys[(iter+worker)%len(coldKeys)]
				} else {
					raw = hotKeys[(iter+worker)%len(hotKeys)]
				}
				k, ok := internExchangeChannelKey(raw)
				if !ok || string(k) != string(raw) {
					t.Errorf("concurrent intern mismatch: got (%q,%v) want %q", k, ok, raw)
					return
				}
			}
		}()
	}
	wg.Wait()
}
