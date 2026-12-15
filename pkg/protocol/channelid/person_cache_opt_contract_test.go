package channelid

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

// TestHotspot14PersonChannelCacheOptContract verifies parity, concurrency
// safety, bounded cache eviction, and 0-alloc warm hits for EncodePersonChannel
// and NormalizePersonChannel.
func TestHotspot14PersonChannelCacheOptContract(t *testing.T) {
	// 1. Parity across normal, symmetric, reversed, canonical, long, and invalid inputs.
	pairs := [][2]string{
		{"u1", "u2"},
		{"u2", "u1"},
		{"mixed-user-0001", "mixed-user-0002"},
		{"mixed-user-0002", "mixed-user-0001"},
		{"same-uid", "same-uid"},
		{strings.Repeat("a", 128), strings.Repeat("b", 128)},
		{strings.Repeat("x", 200), strings.Repeat("y", 200)},
	}
	for _, p := range pairs {
		expected := p[1] + "@" + p[0]
		if isCanonicalPersonPair(p[0], p[1]) {
			expected = p[0] + "@" + p[1]
		}
		if got := EncodePersonChannel(p[0], p[1]); got != expected {
			t.Fatalf("EncodePersonChannel(%q, %q) = %q, want %q", p[0], p[1], got, expected)
		}
		normPeer, err := NormalizePersonChannel(p[0], p[1])
		if err != nil || normPeer != expected {
			t.Fatalf("NormalizePersonChannel(%q, %q) = (%q, %v), want (%q, nil)", p[0], p[1], normPeer, err, expected)
		}
		// Reversed pair input with "@".
		rev := p[1] + "@" + p[0]
		normRev, err := NormalizePersonChannel(p[0], rev)
		if err != nil || normRev != expected {
			t.Fatalf("NormalizePersonChannel(%q, %q) = (%q, %v), want (%q, nil)", p[0], rev, normRev, err, expected)
		}
	}

	if _, err := NormalizePersonChannel("", "u2"); err != ErrInvalidPersonChannel {
		t.Fatalf("empty sender err = %v, want ErrInvalidPersonChannel", err)
	}
	if _, err := NormalizePersonChannel("u1", "u2@u3"); err != ErrInvalidPersonChannel {
		t.Fatalf("mismatched sender err = %v, want ErrInvalidPersonChannel", err)
	}

	// 2. Concurrent high-cardinality hammer (> cache capacity) stays race-free and exact.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 3000; i++ {
				a := fmt.Sprintf("user-%d-%05d", id, i)
				b := fmt.Sprintf("peer-%d-%05d", id, i)
				gotAB := EncodePersonChannel(a, b)
				gotBA := EncodePersonChannel(b, a)
				if gotAB != gotBA {
					t.Errorf("asymmetric encode: %q vs %q", gotAB, gotBA)
					return
				}
				norm, err := NormalizePersonChannel(a, b)
				if err != nil || norm != gotAB {
					t.Errorf("NormalizePersonChannel(%q,%q) = (%q,%v), want %q", a, b, norm, err, gotAB)
					return
				}
			}
		}(g)
	}
	wg.Wait()

	// 3. Warm cache hits achieve 0 allocs/op.
	const hotSender = "mixed-user-0001"
	const hotPeer = "mixed-user-0002"
	wantHot := EncodePersonChannel(hotSender, hotPeer)
	if _, err := NormalizePersonChannel(hotSender, hotPeer); err != nil {
		t.Fatal(err)
	}
	allocs := testing.AllocsPerRun(500, func() {
		got, err := NormalizePersonChannel(hotSender, hotPeer)
		if err != nil || got != wantHot {
			t.Fatalf("unexpected warm NormalizePersonChannel: %q %v", got, err)
		}
	})
	if allocs != 0 {
		t.Fatalf("warm NormalizePersonChannel allocs = %.1f/op, want 0", allocs)
	}
}
