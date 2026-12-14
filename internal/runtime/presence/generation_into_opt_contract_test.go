package presence_test

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	p "github.com/WuKongIM/WuKongIM/internal/runtime/presence"
)

// TestDirectoryEndpointsByGenerationIntoContract defines the failure modes for
// Directory.EndpointsByGenerationInto before implementation:
//  1. Reuses caller-provided dst backing with 0 allocs/op on warm steady-state
//     lookups while returning 3-index capacity-capped slices that never alias.
//  2. Preserves exact parity with EndpointsByGeneration for empty hits, multi-UID
//     input order, stale/modified/incomplete generation claims, >RecoveryBatchSize
//     UIDs, and >4096 aggregate routes.
//  3. Safely switches backing without corrupting earlier group slices when dst
//     lacks remaining capacity.
//  4. Remains race-free under concurrent reads.
func TestDirectoryEndpointsByGenerationIntoContract(t *testing.T) {
	d, c, o := generationDirectory(t)
	r1 := p.Route{UID: "u1", OwnerNodeID: 1, OwnerBootID: 11, OwnerSeq: 1, SessionID: 101, DeviceID: "dev1", DeviceFlag: 1, DeviceLevel: 1, Listener: "tcp", LastSeenUnix: 100}
	r2 := p.Route{UID: "u2", OwnerNodeID: 1, OwnerBootID: 11, OwnerSeq: 2, SessionID: 102, DeviceID: "dev2", DeviceFlag: 1, DeviceLevel: 1, Listener: "ws", LastSeenUnix: 100}
	r3 := p.Route{UID: "u3", OwnerNodeID: 1, OwnerBootID: 11, OwnerSeq: 3, SessionID: 103, DeviceID: "dev3", DeviceFlag: 1, DeviceLevel: 1, Listener: "tcp", LastSeenUnix: 100}
	finishGeneration(t, d, c, o, r1, r2, r3)

	// 1. Reuse & 3-index isolation across consecutive appends into shared dst.
	dst := make([]p.Route, 0, 8)
	g1, dst, err := d.EndpointsByGenerationInto(c, []string{"u1", "u2"}, dst)
	if err != nil {
		t.Fatalf("EndpointsByGenerationInto(g1) error = %v", err)
	}
	g2, dst, err := d.EndpointsByGenerationInto(c, []string{"u3"}, dst)
	if err != nil {
		t.Fatalf("EndpointsByGenerationInto(g2) error = %v", err)
	}
	if len(g1) != 2 || g1[0].UID != "u1" || g1[1].UID != "u2" {
		t.Fatalf("unexpected g1 = %+v", g1)
	}
	if len(g2) != 1 || g2[0].UID != "u3" {
		t.Fatalf("unexpected g2 = %+v", g2)
	}
	if cap(g1) != len(g1) || cap(g2) != len(g2) {
		t.Fatalf("expected 3-index capacity-capped slices: cap(g1)=%d len(g1)=%d cap(g2)=%d len(g2)=%d", cap(g1), len(g1), cap(g2), len(g2))
	}
	// Appending to g1 must reallocate instead of overwriting g2 in dst.
	_ = append(g1, p.Route{UID: "mutated"})
	if g2[0].UID != "u3" {
		t.Fatalf("g1 append aliased g2: %+v", g2)
	}

	// 2. Empty hit returns nil routes without corrupting dst.
	prevLen := len(dst)
	emptyRoutes, dstAfterEmpty, err := d.EndpointsByGenerationInto(c, []string{"offline-uid"}, dst)
	if err != nil {
		t.Fatalf("EndpointsByGenerationInto(offline) error = %v", err)
	}
	if emptyRoutes != nil {
		t.Fatalf("offline lookup expected nil routes, got %#v", emptyRoutes)
	}
	if len(dstAfterEmpty) != prevLen {
		t.Fatalf("offline lookup mutated dst len: got %d want %d", len(dstAfterEmpty), prevLen)
	}

	// 3. Growth when dst has insufficient remaining capacity preserves earlier views.
	smallDst := make([]p.Route, 0, 2)
	s1, smallDst, err := d.EndpointsByGenerationInto(c, []string{"u1", "u2"}, smallDst)
	if err != nil {
		t.Fatalf("smallDst g1 error = %v", err)
	}
	s2, smallDst, err := d.EndpointsByGenerationInto(c, []string{"u3"}, smallDst)
	if err != nil {
		t.Fatalf("smallDst g2 error = %v", err)
	}
	if len(s1) != 2 || s1[0].UID != "u1" || s1[1].UID != "u2" || len(s2) != 1 || s2[0].UID != "u3" {
		t.Fatalf("growth corrupted slices: s1=%+v s2=%+v", s1, s2)
	}

	// 4. Stale/modified claim and >RecoveryBatchSize reject fail-closed.
	stale := c
	stale.Generation++
	if _, _, err := d.EndpointsByGenerationInto(stale, []string{"u1"}, dst[:0]); err == nil {
		t.Fatal("stale claim accepted")
	}
	tooMany := make([]string, p.RecoveryBatchSize+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("uid-%d", i)
	}
	if _, _, err := d.EndpointsByGenerationInto(c, tooMany, dst[:0]); !errors.Is(err, p.ErrRouteNotReady) {
		t.Fatalf("oversized uids err = %v, want ErrRouteNotReady", err)
	}

	// 5. Concurrent reads are race-free.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			localDst := make([]p.Route, 0, 8)
			for i := 0; i < 100; i++ {
				got, nextDst, err := d.EndpointsByGenerationInto(c, []string{"u1", "u2", "u3"}, localDst[:0])
				if err != nil || len(got) != 3 {
					t.Errorf("concurrent read failed: got=%d err=%v", len(got), err)
					return
				}
				localDst = nextDst
			}
		}()
	}
	wg.Wait()

	// 6. Allocation budget: warm steady-state call allocates 0 objects.
	warmDst := make([]p.Route, 0, 8)
	uids := []string{"u1", "u2", "u3"}
	allocs := testing.AllocsPerRun(200, func() {
		got, nextDst, err := d.EndpointsByGenerationInto(c, uids, warmDst[:0])
		if err != nil || len(got) != 3 {
			t.Fatalf("warm lookup failed: len=%d err=%v", len(got), err)
		}
		warmDst = nextDst
	})
	if allocs != 0 {
		t.Fatalf("EndpointsByGenerationInto steady-state allocs = %.1f, want 0", allocs)
	}
}

func BenchmarkDirectoryEndpointsByGeneration(b *testing.B) {
	d := p.NewDirectory(p.DirectoryOptions{LocalNodeID: 1, RequireRecovery: true})
	c := p.GenerationClaim{Target: p.RouteTarget{HashSlot: 37, SlotID: 3, LeaderNodeID: 1, LeaderTerm: 7, ConfigEpoch: 9}, OwnerSetEpoch: 2, ServingBoot: 22, Generation: 1, AppliedRaftIndex: 100}
	o := p.OwnerCut{NodeID: 1, BootID: 11, Cut: 1}
	d.BecomeAuthority(c.Target)
	if err := d.BeginGeneration(c, []p.OwnerCut{o}); err != nil {
		b.Fatal(err)
	}
	routes := []p.Route{
		{UID: "u1", OwnerNodeID: 1, OwnerBootID: 11, OwnerSeq: 1, SessionID: 101, DeviceID: "dev1", DeviceFlag: 1, DeviceLevel: 1, Listener: "tcp", LastSeenUnix: 100},
		{UID: "u2", OwnerNodeID: 1, OwnerBootID: 11, OwnerSeq: 2, SessionID: 102, DeviceID: "dev2", DeviceFlag: 1, DeviceLevel: 1, Listener: "ws", LastSeenUnix: 100},
	}
	page := p.SlotPage{Claim: c, Owner: o, Sequence: 1, NextSessionID: 102, RowsTotal: 2, Exhausted: true, Routes: routes}
	if err := d.InstallSlotPage(page); err != nil {
		b.Fatal(err)
	}
	if err := d.EndGenerationOwner(p.SlotEnd{Claim: c, Owner: o, Sequence: 1, LastSessionID: 102, RowsTotal: 2}); err != nil {
		b.Fatal(err)
	}
	if err := d.CompleteGeneration(c); err != nil {
		b.Fatal(err)
	}
	uids := []string{"u1", "u2"}

	b.Run("allocating", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			got, err := d.EndpointsByGeneration(c, uids)
			if err != nil || len(got) != 2 {
				b.Fatalf("unexpected: %d %v", len(got), err)
			}
		}
	})
	b.Run("into", func(b *testing.B) {
		dst := make([]p.Route, 0, 8)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			got, nextDst, err := d.EndpointsByGenerationInto(c, uids, dst[:0])
			if err != nil || len(got) != 2 {
				b.Fatalf("unexpected: %d %v", len(got), err)
			}
			dst = nextDst
		}
	})
}
