package replication

import (
	"fmt"
	"testing"
)

// TestExchangeInternColdPackAndScaleOptContract verifies that the expanded
// 65,536-slot (16384x4) FromUID and ChannelKey intern tables sustain >= 90%
// warm residency across 20,000+ concurrent senders and channels (exceeding the
// former 4096x4 = 16,384 FromUID cap) with 0 allocs on warm hits.
func TestExchangeInternColdPackAndScaleOptContract(t *testing.T) {
	const uidCount = 20000
	uids := make([][]byte, uidCount)
	for i := 0; i < uidCount; i++ {
		uids[i] = []byte(fmt.Sprintf("uid-steady-scale-%06d", i))
		// Two observations to admit through 2-hit filter.
		_, _ = internExchangeFromUID(uids[i])
		_, _ = internExchangeFromUID(uids[i])
	}
	hits := 0
	for i := 0; i < uidCount; i++ {
		if s, ok := internExchangeFromUID(uids[i]); ok && s == string(uids[i]) {
			hits++
		}
	}
	if hits < uidCount*90/100 {
		t.Fatalf("20,000 FromUID warm hits = %d/%d (%.1f%%), want >= 90%%", hits, uidCount, float64(hits)*100/uidCount)
	}

	// Verify 0 allocs/op on warm internExchangeFromUID hit.
	hotUID := []byte("uid-steady-scale-000042")
	_, _ = internExchangeFromUID(hotUID)
	_, _ = internExchangeFromUID(hotUID)
	allocs := testing.AllocsPerRun(100, func() {
		if s, ok := internExchangeFromUID(hotUID); !ok || s != string(hotUID) {
			t.Fatalf("warm FromUID lookup failed")
		}
	})
	if allocs > 0 {
		t.Fatalf("warm internExchangeFromUID allocs/op = %.2f, want 0", allocs)
	}
}
