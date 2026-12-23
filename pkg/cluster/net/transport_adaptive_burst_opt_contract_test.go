package clusternet

import (
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

// TestTransportAdaptiveWriteBurstDefaultsOptContract defines all failure modes
// for cluster/net adaptive burst write micro-coalescing defaults:
//  1. Zero and DefaultLimits() MUST preserve WriteBatchMaxWait == 0 while
//     enabling AdaptiveWriteBurstMaxWait == defaultTransportAdaptiveWriteBurstMaxWait (350us).
//  2. Explicit WriteBatchMaxWait > 0 MUST leave AdaptiveWriteBurstMaxWait == 0
//     (no double coalescing).
//  3. Explicit AdaptiveWriteBurstMaxWait > 0 MUST be preserved unchanged.
//  4. Negative AdaptiveWriteBurstMaxWait MUST panic cleanly, matching WriteBatchMaxWait < 0.
func TestTransportAdaptiveWriteBurstDefaultsOptContract(t *testing.T) {
	if defaultTransportAdaptiveWriteBurstMaxWait != 350*time.Microsecond {
		t.Fatalf("defaultTransportAdaptiveWriteBurstMaxWait = %v, want 350us", defaultTransportAdaptiveWriteBurstMaxWait)
	}

	for _, limits := range []transport.Limits{{}, transport.DefaultLimits()} {
		got := normalizeTransportLimits(limits, 0)
		if got.WriteBatchMaxWait != 0 {
			t.Fatalf("WriteBatchMaxWait = %v, want 0", got.WriteBatchMaxWait)
		}
		if got.AdaptiveWriteBurstMaxWait != defaultTransportAdaptiveWriteBurstMaxWait {
			t.Fatalf("AdaptiveWriteBurstMaxWait = %v, want %v", got.AdaptiveWriteBurstMaxWait, defaultTransportAdaptiveWriteBurstMaxWait)
		}
	}

	explicitStatic := transport.DefaultLimits()
	explicitStatic.WriteBatchMaxWait = time.Millisecond
	gotStatic := normalizeTransportLimits(explicitStatic, 0)
	if gotStatic.WriteBatchMaxWait != time.Millisecond || gotStatic.AdaptiveWriteBurstMaxWait != 0 {
		t.Fatalf("explicit static limits = (WriteBatchMaxWait=%v, AdaptiveWriteBurstMaxWait=%v), want (1ms, 0)", gotStatic.WriteBatchMaxWait, gotStatic.AdaptiveWriteBurstMaxWait)
	}

	explicitAdaptive := transport.DefaultLimits()
	explicitAdaptive.AdaptiveWriteBurstMaxWait = 750 * time.Microsecond
	gotAdaptive := normalizeTransportLimits(explicitAdaptive, 0)
	if gotAdaptive.AdaptiveWriteBurstMaxWait != 750*time.Microsecond || gotAdaptive.WriteBatchMaxWait != 0 {
		t.Fatalf("explicit adaptive limits = (WriteBatchMaxWait=%v, AdaptiveWriteBurstMaxWait=%v), want (0, 750us)", gotAdaptive.WriteBatchMaxWait, gotAdaptive.AdaptiveWriteBurstMaxWait)
	}

	defer func() {
		if r := recover(); r == nil {
			t.Fatal("negative AdaptiveWriteBurstMaxWait did not panic")
		}
	}()
	bad := transport.DefaultLimits()
	bad.AdaptiveWriteBurstMaxWait = -time.Microsecond
	_ = normalizeTransportLimits(bad, 0)
}
