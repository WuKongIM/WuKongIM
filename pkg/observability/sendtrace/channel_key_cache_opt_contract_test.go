package sendtrace

import (
	"encoding/base64"
	"fmt"
	"strings"
	"sync"
	"testing"
)

// TestHotspot14ChannelKeyCacheOptContract locks in parity, bounded concurrency
// safety, and 0-alloc warm hits for ChannelKeyFromID.
func TestHotspot14ChannelKeyCacheOptContract(t *testing.T) {
	// Concurrent high-cardinality hammer (> cache size) stays exact and race-free.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 2000; i++ {
				chID := fmt.Sprintf("ch-%d-%05d", id, i)
				chType := uint8(1 + (i % 3))
				want := fmt.Sprintf("channel/%d/%s", chType, base64.RawURLEncoding.EncodeToString([]byte(chID)))
				if got := ChannelKeyFromID(chID, chType); got != want {
					t.Errorf("ChannelKeyFromID(%q,%d) = %q, want %q", chID, chType, got, want)
					return
				}
			}
		}(g)
	}
	wg.Wait()

	// Oversized channel ID bypasses cache cleanly and matches exact output.
	longID := strings.Repeat("z", 220)
	wantLong := fmt.Sprintf("channel/2/%s", base64.RawURLEncoding.EncodeToString([]byte(longID)))
	if got := ChannelKeyFromID(longID, 2); got != wantLong {
		t.Fatalf("long ChannelKeyFromID = %q, want %q", got, wantLong)
	}

	// Warm hit achieves 0 allocs/op.
	const hotID = "mixed-user-0001@mixed-user-0002"
	wantHot := ChannelKeyFromID(hotID, 1)
	allocs := testing.AllocsPerRun(500, func() {
		if got := ChannelKeyFromID(hotID, 1); got != wantHot {
			t.Fatalf("warm ChannelKeyFromID = %q, want %q", got, wantHot)
		}
	})
	if allocs != 0 {
		t.Fatalf("warm ChannelKeyFromID allocs = %.1f/op, want 0", allocs)
	}
}
