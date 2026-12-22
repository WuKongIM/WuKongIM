package app

import (
	"context"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	clusterpkg "github.com/WuKongIM/WuKongIM/pkg/cluster"
)

type scalarPresenceAuthoritiesCluster struct {
	fakeCluster
	snapshot    clusterpkg.Snapshot
	authorities []clusterpkg.RouteAuthority
}

func (c *scalarPresenceAuthoritiesCluster) Snapshot() clusterpkg.Snapshot {
	return c.snapshot
}

func (c *scalarPresenceAuthoritiesCluster) RouteHashSlot(hashSlot uint16) (clusterpkg.Route, error) {
	a := c.authorities[hashSlot]
	return clusterpkg.Route{
		HashSlot:       a.HashSlot,
		SlotID:         a.SlotID,
		Leader:         a.LeaderNodeID,
		LeaderTerm:     a.LeaderTerm,
		ConfigEpoch:    a.ConfigEpoch,
		Revision:       a.RouteRevision,
		AuthorityEpoch: a.AuthorityEpoch,
	}, nil
}

func (c *scalarPresenceAuthoritiesCluster) RouteAuthorityHashSlot(hashSlot uint16) (clusterpkg.RouteAuthority, error) {
	return c.authorities[hashSlot], nil
}

func (c *scalarPresenceAuthoritiesCluster) ProbeWriteReady(context.Context) error { return nil }

// TestPresenceAuthoritiesIntoReuseOptContract defines all failure modes for
// reusing a caller-owned []cluster.RouteAuthority buffer across periodic
// presenceTouchWorker authority reconciliations:
//  1. currentPresenceAuthoritiesInto(dst) matches currentPresenceAuthorities()
//     exactly and allocates 0 objects/op when dst has >= HashSlotCount capacity.
//  2. presenceTouchWorker.reconcileAuthoritiesInto reuses its buffer via
//     InitialInto across repeated ticks without racing with Start().
func TestPresenceAuthoritiesIntoReuseOptContract(t *testing.T) {
	auths := make([]clusterpkg.RouteAuthority, 256)
	for i := range auths {
		auths[i] = clusterpkg.RouteAuthority{
			HashSlot:       uint16(i),
			SlotID:         uint32(i%12 + 1),
			LeaderNodeID:   uint64(i%3 + 1),
			LeaderTerm:     7,
			ConfigEpoch:    2,
			RouteRevision:  10,
			AuthorityEpoch: 1,
		}
	}
	stub := &scalarPresenceAuthoritiesCluster{
		snapshot:    clusterpkg.Snapshot{HashSlotCount: 256, RoutesReady: true, SlotsReady: true},
		authorities: auths,
	}
	a := &App{cluster: stub}

	want := a.currentPresenceAuthorities()
	buf := make([]clusterpkg.RouteAuthority, 0, 256)
	got := a.currentPresenceAuthoritiesInto(buf)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("currentPresenceAuthoritiesInto mismatch: got len=%d want len=%d", len(got), len(want))
	}

	if !raceEnabled {
		allocs := testing.AllocsPerRun(200, func() {
			buf = a.currentPresenceAuthoritiesInto(buf)
			if len(buf) != 256 {
				t.Fatalf("len=%d want 256", len(buf))
			}
		})
		if allocs != 0 {
			t.Fatalf("currentPresenceAuthoritiesInto warm allocs = %.1f/op, want 0", allocs)
		}
	}

	// Verify presenceTouchWorker prefers InitialInto and stays race-free across
	// Start() + tick() cycles.
	var intoCalls atomic.Int64
	var fallbackCalls atomic.Int64
	w := newPresenceTouchWorker(presenceTouchWorkerOptions{
		NodeID:        1,
		FlushInterval: 2 * time.Millisecond,
		Initial: func() []clusterpkg.RouteAuthority {
			fallbackCalls.Add(1)
			return a.currentPresenceAuthorities()
		},
		InitialInto: func(dst []clusterpkg.RouteAuthority) []clusterpkg.RouteAuthority {
			intoCalls.Add(1)
			return a.currentPresenceAuthoritiesInto(dst)
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	if err := w.Start(ctx); err != nil {
		cancel()
		t.Fatalf("Start: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for intoCalls.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	cancel()
	if err := w.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if intoCalls.Load() < 3 {
		t.Fatalf("expected InitialInto to run >= 3 times, got %d", intoCalls.Load())
	}
	if fallbackCalls.Load() != 0 {
		t.Fatalf("expected Initial fallback not to run when InitialInto is set, got %d calls", fallbackCalls.Load())
	}
}
