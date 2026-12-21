package sendtrace

import (
	"fmt"
	"sync"
	"testing"
)

// TestChannelKeyCache4WayOptContract defines all failure modes for the bounded
// 4-way set-associative channelKeyCache:
//  1. Two distinct (channelID, channelType) keys that collide onto the same
//     set index MUST coexist in the 4-way set without evicting each other
//     (0 allocs/op on alternating lookups after warmup).
//  2. 16,384 distinct hot channels (2x the former 8192 direct-mapped capacity)
//     must achieve >90% steady-state cache hit rate (total allocs across one
//     full pass well below 10% of 16,384 * 2).
//  3. Concurrent access across goroutines is race-free and returns exact keys.
func TestChannelKeyCache4WayOptContract(t *testing.T) {
	// 1. Find two distinct channel IDs that collide on the same 8192-entry set index.
	const chType uint8 = 2
	first := "ch-collision-seed-0"
	targetIdx := hashChannelKey(first, chType) & (channelKeyCacheSize - 1)
	var second string
	for i := 1; i < 200000; i++ {
		cand := fmt.Sprintf("ch-collision-probe-%d", i)
		if hashChannelKey(cand, chType)&(channelKeyCacheSize-1) == targetIdx {
			second = cand
			break
		}
	}
	if second == "" {
		t.Fatal("failed to construct colliding channel IDs")
	}

	// Warm both colliding keys (admit into 4-way set).
	want1 := ChannelKeyFromID(first, chType)
	want2 := ChannelKeyFromID(second, chType)
	_ = ChannelKeyFromID(first, chType)
	_ = ChannelKeyFromID(second, chType)

	// Alternating lookups must NOT evict each other -> 0 allocs/op!
	allocs := testing.AllocsPerRun(200, func() {
		if got := ChannelKeyFromID(first, chType); got != want1 {
			t.Fatalf("first mismatch: %q != %q", got, want1)
		}
		if got := ChannelKeyFromID(second, chType); got != want2 {
			t.Fatalf("second mismatch: %q != %q", got, want2)
		}
	})
	if allocs > 0 {
		t.Fatalf("colliding 2-key alternating lookup allocs/op = %.2f, want 0 (4-way set must hold both)", allocs)
	}

	// 2. 16,384 hot channels must stay resident without heavy thrashing.
	const hotCount = 16384
	ids := make([]string, hotCount)
	wants := make([]string, hotCount)
	for i := 0; i < hotCount; i++ {
		ids[i] = fmt.Sprintf("hot-group-%06d", i)
		wants[i] = ChannelKeyFromID(ids[i], chType)
	}
	// Second pass ensures 2-hit admission if used.
	for i := 0; i < hotCount; i++ {
		if got := ChannelKeyFromID(ids[i], chType); got != wants[i] {
			t.Fatalf("warmup2[%d] mismatch", i)
		}
	}
	passAllocs := testing.AllocsPerRun(1, func() {
		for i := 0; i < hotCount; i++ {
			if got := ChannelKeyFromID(ids[i], chType); got != wants[i] {
				t.Fatalf("pass[%d] mismatch", i)
			}
		}
	})
	if passAllocs > float64(hotCount)/5 {
		t.Fatalf("16,384 hot channel pass allocs = %.0f, want <= %d (excessive cache thrashing)", passAllocs, hotCount/5)
	}

	// 3. Concurrent race safety.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 256; i++ {
				idx := (id*257 + i) % hotCount
				if got := ChannelKeyFromID(ids[idx], chType); got != wants[idx] {
					t.Errorf("concurrent[%d] mismatch: %q != %q", idx, got, wants[idx])
					return
				}
			}
		}(g)
	}
	wg.Wait()
}
