package app

import (
	"fmt"
	"strconv"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

func TestTransportMetricsObserverCachedLabelsParityAndBounds(t *testing.T) {
	obs := &transportMetricsObserver{}

	// Parity for named aliases (including trimmed whitespace) and numeric service IDs.
	events := []transport.Event{
		{ServiceAlias: "slot raft batch", ServiceID: 10},
		{ServiceAlias: "  channel quorum exchange  ", ServiceID: 11},
		{ServiceAlias: "", ServiceID: 7},
		{ServiceAlias: "   ", ServiceID: 300},
	}
	for _, ev := range events {
		want := transportServiceEventLabel(ev) + " retained"
		got := obs.transportServiceRetainedEventLabel(ev)
		if got != want {
			t.Fatalf("transportServiceRetainedEventLabel(%+v) = %q, want %q", ev, got, want)
		}
	}

	// Steady-state cached alias and small service ID must perform 0 heap allocations.
	hotNamed := transport.Event{ServiceAlias: "slot raft batch", ServiceID: 10}
	_ = obs.transportServiceRetainedEventLabel(hotNamed)
	if allocs := testing.AllocsPerRun(100, func() {
		if got := obs.transportServiceRetainedEventLabel(hotNamed); got != "slot raft batch retained" {
			t.Fatalf("unexpected label %q", got)
		}
	}); allocs != 0 {
		t.Fatalf("cached transportServiceRetainedEventLabel(named) allocs = %.1f, want 0", allocs)
	}

	hotUnnamed := transport.Event{ServiceID: 42}
	_ = obs.transportServiceRetainedEventLabel(hotUnnamed)
	if allocs := testing.AllocsPerRun(100, func() {
		if got := obs.transportServiceRetainedEventLabel(hotUnnamed); got != "service_42 retained" {
			t.Fatalf("unexpected label %q", got)
		}
	}); allocs != 0 {
		t.Fatalf("cached transportServiceRetainedEventLabel(unnamed) allocs = %.1f, want 0", allocs)
	}

	// Cache size must remain bounded even if caller supplies >max entries.
	for i := 0; i < maxTransportRetainedLabelCache+50; i++ {
		ev := transport.Event{ServiceAlias: fmt.Sprintf("custom_alias_%d", i)}
		got := obs.transportServiceRetainedEventLabel(ev)
		want := fmt.Sprintf("custom_alias_%d retained", i)
		if got != want {
			t.Fatalf("overflow alias[%d] = %q, want %q", i, got, want)
		}
	}
	obs.mu.Lock()
	cacheLen := len(obs.serviceRetainedLabels)
	obs.mu.Unlock()
	if cacheLen > maxTransportRetainedLabelCache {
		t.Fatalf("serviceRetainedLabels grew beyond bound: %d > %d", cacheLen, maxTransportRetainedLabelCache)
	}

	// Node ID labels must match strconv.FormatUint across small and large IDs with 0 allocs for small IDs.
	for _, id := range []uint64{0, 1, 2, 3, 255, 256, 99999} {
		want := strconv.FormatUint(id, 10)
		if got := transportNodeIDLabel(id); got != want {
			t.Fatalf("transportNodeIDLabel(%d) = %q, want %q", id, got, want)
		}
	}
	if allocs := testing.AllocsPerRun(100, func() {
		if got := transportNodeIDLabel(3); got != "3" {
			t.Fatalf("unexpected node label %q", got)
		}
	}); allocs != 0 {
		t.Fatalf("transportNodeIDLabel(small) allocs = %.1f, want 0", allocs)
	}
}
