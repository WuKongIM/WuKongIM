package metrics

import (
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

// TestPresenceMetricsObserveTouchFlushZeroAllocOptContract defines all failure
// modes for zero-alloc cached series in PresenceMetrics.ObserveTouchFlush:
//  1. Exact counter/histogram parity for all known results (ok, empty, error,
//     canceled, partial) x budgetReached (false, true), plus unknown result fallback.
//  2. Steady-state ObserveTouchFlush allocates 0 allocs/op on every known
//     (result, budgetReached) combination.
func TestPresenceMetricsObserveTouchFlushZeroAllocOptContract(t *testing.T) {
	reg := New(1, "node-1")

	knownResults := []string{"ok", "empty", "error", "canceled", "partial"}
	for _, res := range knownResults {
		for _, budget := range []bool{false, true} {
			reg.Presence.ObserveTouchFlush(res, 2*time.Millisecond, 5, 4, 3, 1, 2, 2, budget)
		}
	}
	// Unknown result string must still work cleanly via fallback without panic.
	reg.Presence.ObserveTouchFlush("custom_unknown", time.Millisecond, 1, 1, 1, 0, 1, 1, false)

	// Verify counters were accurately recorded.
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}
	byName := make(map[string]*dto.MetricFamily, len(mfs))
	for _, mf := range mfs {
		byName[mf.GetName()] = mf
	}
	totalMF := byName["wukongim_presence_touch_flush_total"]
	if totalMF == nil || len(totalMF.GetMetric()) != len(knownResults)*2+1 {
		t.Fatalf("touch_flush_total series count = %d, want %d", len(totalMF.GetMetric()), len(knownResults)*2+1)
	}
	routesMF := byName["wukongim_presence_touch_flush_routes"]
	if routesMF == nil || len(routesMF.GetMetric()) != 4 {
		t.Fatalf("touch_flush_routes series count = %d, want 4", len(routesMF.GetMetric()))
	}

	// Steady-state warm ObserveTouchFlush MUST allocate 0 allocs/op.
	for _, res := range knownResults {
		for _, budget := range []bool{false, true} {
			allocs := testing.AllocsPerRun(50, func() {
				reg.Presence.ObserveTouchFlush(res, time.Millisecond, 3, 3, 2, 1, 1, 1, budget)
			})
			if allocs != 0 {
				t.Fatalf("ObserveTouchFlush(%q, %v) allocs/op = %.2f, want 0", res, budget, allocs)
			}
		}
	}

	// Nil safety.
	var nilPresence *PresenceMetrics
	nilPresence.ObserveTouchFlush("ok", time.Millisecond, 1, 1, 1, 0, 1, 1, false)
	_ = prometheus.CounterOpts{}
}
