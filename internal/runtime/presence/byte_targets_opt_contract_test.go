package presence_test

import (
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	p "github.com/WuKongIM/WuKongIM/internal/runtime/presence"
)

func setupByteTargetsTestDirectory(tb testing.TB, groupCount int) (*p.Directory, []p.RouteTarget, []p.GenerationClaim, []p.EndpointLookupGroup, []p.EndpointLookupByteGroup) {
	tb.Helper()
	d := p.NewDirectory(p.DirectoryOptions{LocalNodeID: 1})
	targets := make([]p.RouteTarget, groupCount)
	claims := make([]p.GenerationClaim, groupCount)
	strGroups := make([]p.EndpointLookupGroup, groupCount)
	byteGroups := make([]p.EndpointLookupByteGroup, groupCount)
	owner := p.OwnerCut{NodeID: 1, BootID: 10, Cut: 1}

	for i := 0; i < groupCount; i++ {
		target := p.RouteTarget{
			HashSlot:      uint16(i + 1),
			SlotID:        uint32(i + 1),
			LeaderNodeID:  1,
			LeaderTerm:    3,
			ConfigEpoch:   4,
			RouteRevision: 5,
		}
		d.BecomeAuthority(target)
		claim := p.GenerationClaim{Target: target, OwnerSetEpoch: 1, ServingBoot: 10, Generation: 1, AppliedRaftIndex: 10}
		if err := d.BeginGeneration(claim, []p.OwnerCut{owner}); err != nil {
			tb.Fatalf("BeginGeneration(%d): %v", i, err)
		}
		uidA := fmt.Sprintf("u-slot-%03d-a", i)
		uidB := fmt.Sprintf("u-slot-%03d-b", i)
		uidOff := fmt.Sprintf("u-slot-%03d-off", i)
		routes := []p.Route{
			{UID: uidA, OwnerNodeID: 1, OwnerBootID: 10, OwnerSeq: 1, SessionID: uint64(i*10 + 1), DeviceID: "dev-a", DeviceFlag: 1, DeviceLevel: 1, Listener: "tcp", LastSeenUnix: 100},
			{UID: uidA, OwnerNodeID: 1, OwnerBootID: 10, OwnerSeq: 2, SessionID: uint64(i*10 + 2), DeviceID: "dev-a2", DeviceFlag: 2, DeviceLevel: 1, Listener: "ws", LastSeenUnix: 100},
			{UID: uidB, OwnerNodeID: 1, OwnerBootID: 10, OwnerSeq: 3, SessionID: uint64(i*10 + 3), DeviceID: "dev-b", DeviceFlag: 1, DeviceLevel: 1, Listener: "tcp", LastSeenUnix: 100},
		}
		lastSID := routes[len(routes)-1].SessionID
		if err := d.InstallSlotPage(p.SlotPage{Claim: claim, Owner: owner, Sequence: 1, NextSessionID: lastSID, RowsTotal: uint64(len(routes)), Exhausted: true, Routes: routes}); err != nil {
			tb.Fatalf("InstallSlotPage(%d): %v", i, err)
		}
		if err := d.EndGenerationOwner(p.SlotEnd{Claim: claim, Owner: owner, Sequence: 1, LastSessionID: lastSID, RowsTotal: uint64(len(routes))}); err != nil {
			tb.Fatalf("EndGenerationOwner(%d): %v", i, err)
		}
		if err := d.CompleteGeneration(claim); err != nil {
			tb.Fatalf("CompleteGeneration(%d): %v", i, err)
		}
		targets[i] = target
		claims[i] = claim
		strGroups[i] = p.EndpointLookupGroup{Target: target, UIDs: []string{uidA, uidOff, uidB}}
		byteGroups[i] = p.EndpointLookupByteGroup{Target: target, UIDs: [][]byte{[]byte(uidA), []byte(uidOff), []byte(uidB)}}
	}
	return d, targets, claims, strGroups, byteGroups
}

// TestDirectoryEndpointsByByteTargetsIntoContract defines all failure modes for
// Directory.EndpointsByByteTargetsInto and Directory.EndpointsByGenerationBytesInto
// before implementation:
//  1. Exact parity with EndpointsByTargetsInto / EndpointsByGenerationInto across
//     single-group, multi-shard multi-group, multi-device ordering, offline UIDs,
//     duplicate UIDs, and empty UIDs (nil and []byte{}).
//  2. Capacity-capped 3-index slicing prevents cross-group aliasing on append and
//     backing growth mid-batch preserves earlier groups.
//  3. Mutating caller input [][]byte slices after return MUST NOT mutate returned
//     Route.UID / DeviceID / Listener strings.
//  4. Stale targets (ErrNotLeader), incomplete/suspect/unrecovered slots
//     (ErrRouteNotReady), oversized batches (> RecoveryBatchSize), empty groups,
//     and nil Directory fail closed while preserving aligned sibling groups.
//  5. Steady-state proven lookups allocate 0 B/op across single-group, multi-group,
//     and generation lookups.
//  6. Concurrent -race stress with mutations and caller byte-buffer overwrites.
func TestDirectoryEndpointsByByteTargetsIntoContract(t *testing.T) {
	t.Run("parity_isolation_and_growth", func(t *testing.T) {
		d, _, claims, strGroups, byteGroups := setupByteTargetsTestDirectory(t, 16)

		wantMulti, _ := d.EndpointsByTargetsInto(strGroups, nil, nil)
		gotMulti, routeBuf := d.EndpointsByByteTargetsInto(byteGroups, make([]p.EndpointLookupResult, 0, len(byteGroups)), make([]p.Route, 0, 2))
		if !reflect.DeepEqual(gotMulti, wantMulti) {
			t.Fatalf("multi-group byte lookup mismatch:\ngot:  %+v\nwant: %+v", gotMulti, wantMulti)
		}

		// Single-group parity + empty/duplicate UIDs.
		singleStr := []p.EndpointLookupGroup{{Target: strGroups[0].Target, UIDs: []string{"", strGroups[0].UIDs[0], strGroups[0].UIDs[0]}}}
		singleBytes := []p.EndpointLookupByteGroup{{Target: byteGroups[0].Target, UIDs: [][]byte{nil, []byte{}, byteGroups[0].UIDs[0], byteGroups[0].UIDs[0]}}}
		wantSingle, _ := d.EndpointsByTargetsInto(singleStr, nil, nil)
		gotSingle, _ := d.EndpointsByByteTargetsInto(singleBytes, nil, nil)
		if !reflect.DeepEqual(gotSingle, wantSingle) {
			t.Fatalf("single-group byte lookup mismatch:\ngot:  %+v\nwant: %+v", gotSingle, wantSingle)
		}

		// Generation parity.
		wantGen, _, err := d.EndpointsByGenerationInto(claims[0], strGroups[0].UIDs, nil)
		if err != nil {
			t.Fatalf("EndpointsByGenerationInto: %v", err)
		}
		gotGen, _, err := d.EndpointsByGenerationBytesInto(claims[0], byteGroups[0].UIDs, make([]p.Route, 0, 1))
		if err != nil {
			t.Fatalf("EndpointsByGenerationBytesInto: %v", err)
		}
		if !reflect.DeepEqual(gotGen, wantGen) {
			t.Fatalf("generation byte lookup mismatch:\ngot:  %+v\nwant: %+v", gotGen, wantGen)
		}

		// 3-index slicing prevents append aliasing into sibling groups.
		if len(gotMulti[0].Routes) == 0 || len(gotMulti[1].Routes) == 0 {
			t.Fatalf("expected non-empty sibling routes")
		}
		origSecond := gotMulti[1].Routes[0]
		_ = append(gotMulti[0].Routes, p.Route{UID: "injected"})
		if gotMulti[1].Routes[0] != origSecond {
			t.Fatalf("appending to group 0 mutated group 1: got %+v, want %+v", gotMulti[1].Routes[0], origSecond)
		}
		_ = routeBuf

		// Mutating input byte slices after return must not affect returned Route strings.
		mutableUID := []byte(strGroups[0].UIDs[0])
		mutableRes, _ := d.EndpointsByByteTargetsInto([]p.EndpointLookupByteGroup{{
			Target: strGroups[0].Target,
			UIDs:   [][]byte{mutableUID},
		}}, nil, nil)
		for i := range mutableUID {
			mutableUID[i] = 'X'
		}
		if len(mutableRes[0].Routes) != 2 || mutableRes[0].Routes[0].UID != strGroups[0].UIDs[0] {
			t.Fatalf("mutating input byte slice corrupted returned UID: %+v", mutableRes[0].Routes)
		}
	})

	t.Run("errors_and_fail_closed", func(t *testing.T) {
		d, targets, claims, _, byteGroups := setupByteTargetsTestDirectory(t, 4)

		// Empty groups.
		emptyRes, emptyRoutes := d.EndpointsByByteTargetsInto(nil, make([]p.EndpointLookupResult, 0, 2), make([]p.Route, 0, 2))
		if len(emptyRes) != 0 || len(emptyRoutes) != 0 {
			t.Fatalf("empty lookup returned %d results, %d routes", len(emptyRes), len(emptyRoutes))
		}

		// Nil directory fails closed with ErrNotLeader.
		var nilDir *p.Directory
		nilRes, _ := nilDir.EndpointsByByteTargetsInto(byteGroups[:1], nil, nil)
		if len(nilRes) != 1 || !errors.Is(nilRes[0].Err, p.ErrNotLeader) {
			t.Fatalf("nil dir result = %+v, want ErrNotLeader", nilRes)
		}

		// Mixed stale target + valid target keeps siblings aligned.
		stale := targets[0]
		stale.LeaderTerm++
		mixed := []p.EndpointLookupByteGroup{
			{Target: stale, UIDs: byteGroups[0].UIDs},
			byteGroups[1],
		}
		mixedRes, _ := d.EndpointsByByteTargetsInto(mixed, nil, nil)
		if !errors.Is(mixedRes[0].Err, p.ErrNotLeader) || mixedRes[1].Err != nil || len(mixedRes[1].Routes) != 3 {
			t.Fatalf("mixed stale/valid result = %+v", mixedRes)
		}

		// Legacy require-recovery directory fails closed with ErrRouteNotReady for unrecovered UIDs.
		legacy := p.NewDirectory(p.DirectoryOptions{LocalNodeID: 1, RequireRecovery: true})
		legacyTarget := p.RouteTarget{HashSlot: 9, SlotID: 9, LeaderNodeID: 1, LeaderTerm: 1, ConfigEpoch: 1}
		legacy.BecomeAuthority(legacyTarget)
		legacyRes, _ := legacy.EndpointsByByteTargetsInto([]p.EndpointLookupByteGroup{{
			Target: legacyTarget,
			UIDs:   [][]byte{[]byte("cold-u")},
		}}, nil, nil)
		if !errors.Is(legacyRes[0].Err, p.ErrRouteNotReady) {
			t.Fatalf("unrecovered legacy lookup err = %v, want ErrRouteNotReady", legacyRes[0].Err)
		}

		// Suspect UID in complete generation fails closed with ErrRouteNotReady.
		// Expire only slot 0 by creating a separate directory where routes expire cleanly.
		dSuspect, _, claimsSuspect, _, byteGroupsSuspect := setupByteTargetsTestDirectory(t, 1)
		dSuspect.ExpireRoutes(time.Unix(1000, 0), time.Second)
		suspectRes, _ := dSuspect.EndpointsByByteTargetsInto(byteGroupsSuspect[:1], nil, nil)
		if !errors.Is(suspectRes[0].Err, p.ErrRouteNotReady) {
			t.Fatalf("suspect lookup err = %v, want ErrRouteNotReady", suspectRes[0].Err)
		}
		if _, _, err := dSuspect.EndpointsByGenerationBytesInto(claimsSuspect[0], byteGroupsSuspect[0].UIDs, nil); !errors.Is(err, p.ErrRouteNotReady) {
			t.Fatalf("suspect generation lookup err = %v, want ErrRouteNotReady", err)
		}

		// Oversized UID slice in EndpointsByGenerationBytesInto fails closed.
		tooMany := make([][]byte, p.RecoveryBatchSize+1)
		for i := range tooMany {
			tooMany[i] = []byte("u")
		}
		if _, _, err := d.EndpointsByGenerationBytesInto(claims[1], tooMany, nil); !errors.Is(err, p.ErrRouteNotReady) {
			t.Fatalf("oversized generation lookup err = %v, want ErrRouteNotReady", err)
		}

		// Stale claim fails closed.
		staleClaim := claims[1]
		staleClaim.Generation++
		if _, _, err := d.EndpointsByGenerationBytesInto(staleClaim, byteGroups[1].UIDs, nil); err == nil {
			t.Fatalf("expected error for stale generation claim")
		}
	})

	t.Run("zero_alloc_steady_state", func(t *testing.T) {
		d, _, claims, _, byteGroups := setupByteTargetsTestDirectory(t, 16)
		dstRes := make([]p.EndpointLookupResult, 0, len(byteGroups))
		dstRoutes := make([]p.Route, 0, 64)

		allocsMulti := testing.AllocsPerRun(100, func() {
			dstRes, dstRoutes = d.EndpointsByByteTargetsInto(byteGroups, dstRes[:0], dstRoutes[:0])
		})
		if allocsMulti != 0 {
			t.Fatalf("multi-group EndpointsByByteTargetsInto allocs = %.1f, want 0", allocsMulti)
		}

		single := byteGroups[:1]
		allocsSingle := testing.AllocsPerRun(100, func() {
			dstRes, dstRoutes = d.EndpointsByByteTargetsInto(single, dstRes[:0], dstRoutes[:0])
		})
		if allocsSingle != 0 {
			t.Fatalf("single-group EndpointsByByteTargetsInto allocs = %.1f, want 0", allocsSingle)
		}

		var got []p.Route
		allocsGen := testing.AllocsPerRun(100, func() {
			var err error
			got, dstRoutes, err = d.EndpointsByGenerationBytesInto(claims[0], byteGroups[0].UIDs, dstRoutes[:0])
			if err != nil || len(got) != 3 {
				t.Fatalf("EndpointsByGenerationBytesInto err=%v len=%d", err, len(got))
			}
		})
		if allocsGen != 0 {
			t.Fatalf("EndpointsByGenerationBytesInto allocs = %.1f, want 0", allocsGen)
		}
	})

	t.Run("concurrent_stress", func(t *testing.T) {
		d, _, claims, strGroups, _ := setupByteTargetsTestDirectory(t, 8)
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(worker int) {
				defer wg.Done()
				buf := make([]byte, 64)
				localGroups := make([]p.EndpointLookupByteGroup, len(strGroups))
				localUIDs := make([][]byte, len(strGroups))
				dstRes := make([]p.EndpointLookupResult, 0, len(strGroups))
				dstRoutes := make([]p.Route, 0, 32)
				for iter := 0; iter < 100; iter++ {
					for i, sg := range strGroups {
						n := copy(buf, sg.UIDs[0])
						localUIDs[i] = append(localUIDs[i][:0], buf[:n]...)
						localGroups[i] = p.EndpointLookupByteGroup{Target: sg.Target, UIDs: [][]byte{localUIDs[i]}}
					}
					dstRes, dstRoutes = d.EndpointsByByteTargetsInto(localGroups, dstRes[:0], dstRoutes[:0])
					for i := range localUIDs {
						for j := range localUIDs[i] {
							localUIDs[i][j] = byte('a' + (worker+iter)%26)
						}
					}
					if len(dstRes) != len(strGroups) || dstRes[0].Err != nil || len(dstRes[0].Routes) != 2 || dstRes[0].Routes[0].UID != strGroups[0].UIDs[0] {
						t.Errorf("unexpected concurrent lookup result: %+v", dstRes[0])
						return
					}
					got, nextDst, err := d.EndpointsByGenerationBytesInto(claims[0], [][]byte{[]byte(strGroups[0].UIDs[0])}, dstRoutes[:0])
					dstRoutes = nextDst
					if err != nil || len(got) != 2 {
						t.Errorf("unexpected concurrent generation lookup: err=%v len=%d", err, len(got))
						return
					}
				}
			}(g)
		}
		wg.Wait()
	})
}

func BenchmarkDirectoryEndpointsByByteTargetsInto(b *testing.B) {
	d, _, _, _, byteGroups := setupByteTargetsTestDirectory(b, 16)
	dstRes := make([]p.EndpointLookupResult, 0, len(byteGroups))
	dstRoutes := make([]p.Route, 0, 64)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dstRes, dstRoutes = d.EndpointsByByteTargetsInto(byteGroups, dstRes[:0], dstRoutes[:0])
		if len(dstRes) != len(byteGroups) {
			b.Fatalf("len=%d", len(dstRes))
		}
	}
}

func BenchmarkDirectoryEndpointsByGenerationBytesInto(b *testing.B) {
	d, _, claims, _, byteGroups := setupByteTargetsTestDirectory(b, 4)
	dstRoutes := make([]p.Route, 0, 16)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		got, nextDst, err := d.EndpointsByGenerationBytesInto(claims[0], byteGroups[0].UIDs, dstRoutes[:0])
		dstRoutes = nextDst
		if err != nil || len(got) != 3 {
			b.Fatalf("err=%v len=%d", err, len(got))
		}
	}
}
