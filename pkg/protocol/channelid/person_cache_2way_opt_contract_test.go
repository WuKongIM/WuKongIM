package channelid

import (
	"fmt"
	"sync"
	"testing"
)

// TestPersonChannelCacheTwoWayCoexistenceOptContract verifies that two distinct
// hot person channel pairs hashing to the exact same cache set index coexist
// without evicting each other (0 allocs/op alternating lookup) while remaining
// race-free under concurrent access.
func TestPersonChannelCacheTwoWayCoexistenceOptContract(t *testing.T) {
	// Find two distinct canonical person pairs that hash to the exact same set index.
	const targetMask = personChannelCacheSize - 1
	type pair struct {
		left, right string
		want        string
	}
	byIdx := make(map[uint32]pair)
	var p1, p2 pair
	found := false
	for i := 0; i < 100000 && !found; i++ {
		uA := fmt.Sprintf("u-a-%d", i)
		uB := fmt.Sprintf("u-b-%d", i)
		hA := crc32String(uA)
		hB := crc32String(uB)
		first, second, fh, sh := uA, uB, hA, hB
		if !(hA > hB || (hA == hB && uA > uB)) {
			first, second, fh, sh = uB, uA, hB, hA
		}
		idx := (fh*2654435761 ^ sh) & targetMask
		cur := pair{left: first, right: second, want: first + "@" + second}
		if prev, ok := byIdx[idx]; ok && prev != cur {
			p1, p2 = prev, cur
			found = true
			break
		}
		byIdx[idx] = cur
	}
	if !found {
		t.Fatal("failed to construct colliding person channel pairs")
	}

	// Warm both colliding pairs.
	if got := EncodePersonChannel(p1.left, p1.right); got != p1.want {
		t.Fatalf("p1 = %q, want %q", got, p1.want)
	}
	if got := EncodePersonChannel(p2.left, p2.right); got != p2.want {
		t.Fatalf("p2 = %q, want %q", got, p2.want)
	}

	// Alternating between the two colliding pairs must hit both ways with 0 allocs/op.
	allocs := testing.AllocsPerRun(200, func() {
		if got := EncodePersonChannel(p1.left, p1.right); got != p1.want {
			t.Fatalf("p1 mismatch: %q", got)
		}
		if got := EncodePersonChannel(p2.left, p2.right); got != p2.want {
			t.Fatalf("p2 mismatch: %q", got)
		}
	})
	if allocs != 0 {
		t.Fatalf("alternating same-set EncodePersonChannel allocs/op = %.1f, want 0 (2-way coexistence)", allocs)
	}

	// Concurrent -race stress across colliding pairs.
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 500 {
				if (id+i)%2 == 0 {
					if got := EncodePersonChannel(p1.right, p1.left); got != p1.want {
						t.Errorf("concurrent p1 = %q, want %q", got, p1.want)
						return
					}
				} else {
					if got := EncodePersonChannel(p2.right, p2.left); got != p2.want {
						t.Errorf("concurrent p2 = %q, want %q", got, p2.want)
						return
					}
				}
			}
		}(g)
	}
	wg.Wait()
}
