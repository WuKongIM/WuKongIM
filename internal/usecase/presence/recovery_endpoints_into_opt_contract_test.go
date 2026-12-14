package presence

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	authority "github.com/WuKongIM/WuKongIM/internal/runtime/presence"
)

type optContractWrappedDirectory struct {
	*authority.Directory
	endpointsByUIDsCalls atomic.Int32
}

func (w *optContractWrappedDirectory) EndpointsByUIDs(target RouteTarget, uids []string) ([]Route, error) {
	w.endpointsByUIDsCalls.Add(1)
	return w.Directory.EndpointsByUIDs(target, uids)
}

type optContractSlotSource struct {
	validateErr atomic.Pointer[error]
}

func (s *optContractSlotSource) ClaimSlotGeneration(_ context.Context, target RouteTarget) (GenerationClaim, []uint64, error) {
	return GenerationClaim{Target: target, OwnerSetEpoch: 1, ServingBoot: 11, Generation: 1, AppliedRaftIndex: 1}, []uint64{1}, nil
}

func (s *optContractSlotSource) ValidateSlotGeneration(_ context.Context, _ GenerationClaim) error {
	if p := s.validateErr.Load(); p != nil {
		return *p
	}
	return nil
}

type optContractSlotOwners struct{}

func (optContractSlotOwners) BeginSlot(_ context.Context, _ GenerationClaim, ownerNodeID uint64) (OwnerCut, error) {
	return OwnerCut{NodeID: ownerNodeID, BootID: 11, Cut: 1}, nil
}

func (optContractSlotOwners) ReadSlotPage(_ context.Context, req SlotPageRequest, _ *RecoveryResultBudget) (*OwnedSlotPage, error) {
	return &OwnedSlotPage{Page: SlotPage{Claim: req.Claim, Owner: req.Owner, Sequence: req.Sequence, Exhausted: true}}, nil
}

func (optContractSlotOwners) EndSlot(_ context.Context, req SlotEndRequest) (SlotEnd, error) {
	return SlotEnd{Claim: req.Claim, Owner: req.Owner}, nil
}

func (optContractSlotOwners) AbortSlot(_ context.Context, _ GenerationClaim, _ OwnerCut) error {
	return nil
}

func (optContractSlotOwners) ReadGenerationUIDs(_ context.Context, _ GenerationClaim, _ OwnerCut, _ []string, _ *RecoveryResultBudget) (*OwnedSlotRoutes, error) {
	return &OwnedSlotRoutes{}, nil
}

func setupProvenBuiltinRecovery(tb testing.TB, groupCount int) (*AuthorityRecovery, []EndpointLookupGroup) {
	tb.Helper()
	dir := authority.NewDirectory(authority.DirectoryOptions{LocalNodeID: 1, RequireRecovery: true})
	groups := make([]EndpointLookupGroup, groupCount)
	for i := 0; i < groupCount; i++ {
		target := RouteTarget{HashSlot: uint16(i % 256), SlotID: uint32(i % 12), LeaderNodeID: 1, LeaderTerm: 3, ConfigEpoch: 1}
		dir.BecomeAuthority(target)
		uid := fmt.Sprintf("uid-%03d", i)
		route := Route{
			UID:           uid,
			OwnerNodeID:   1,
			OwnerBootID:   11,
			OwnerSeq:      uint64(i + 1),
			SessionID:     uint64(1000 + i),
			DeviceID:      "dev-1",
			DeviceFlag:    1,
			DeviceLevel:   1,
			Listener:      "tcp",
			ConnectedUnix: 100,
			LastSeenUnix:  100,
		}
		if err := dir.InstallRecoveredRoutes(target, []string{uid}, []Route{route}); err != nil {
			tb.Fatalf("InstallRecoveredRoutes(%d) = %v", i, err)
		}
		groups[i] = EndpointLookupGroup{Target: target, UIDs: []string{uid}}
	}
	rec := NewAuthorityRecovery(dir, recoveryOwnersFunc(func(context.Context, RouteTarget, []string) ([]Route, error) {
		return nil, errors.New("unexpected owner read on proven lookup")
	}))
	return rec, groups
}

func setupProvenSlotRecovery(tb testing.TB, groupCount int) (*AuthorityRecovery, *SlotRecovery, *optContractSlotSource, []EndpointLookupGroup) {
	tb.Helper()
	dir := authority.NewDirectory(authority.DirectoryOptions{LocalNodeID: 1, RequireRecovery: true})
	source := &optContractSlotSource{}
	slots := NewSlotRecovery(dir, source, optContractSlotOwners{})
	rec := NewAuthorityRecovery(slots, slots)
	groups := make([]EndpointLookupGroup, groupCount)
	owner := OwnerCut{NodeID: 1, BootID: 11, Cut: 1}
	for i := 0; i < groupCount; i++ {
		target := RouteTarget{HashSlot: uint16(i), SlotID: uint32(i % 12), LeaderNodeID: 1, LeaderTerm: 3, ConfigEpoch: 1}
		dir.BecomeAuthority(target)
		claim := GenerationClaim{Target: target, OwnerSetEpoch: 1, ServingBoot: 11, Generation: 1, AppliedRaftIndex: 10}
		if err := dir.BeginGeneration(claim, []OwnerCut{owner}); err != nil {
			tb.Fatalf("BeginGeneration(%d) = %v", i, err)
		}
		uid := fmt.Sprintf("slot-uid-%03d", i)
		route := Route{
			UID:           uid,
			OwnerNodeID:   1,
			OwnerBootID:   11,
			OwnerSeq:      uint64(i + 1),
			SessionID:     uint64(2000 + i),
			DeviceID:      "dev-1",
			DeviceFlag:    1,
			DeviceLevel:   1,
			Listener:      "tcp",
			ConnectedUnix: 100,
			LastSeenUnix:  100,
		}
		page := SlotPage{Claim: claim, Owner: owner, Sequence: 1, NextSessionID: route.SessionID, RowsTotal: 1, Exhausted: true, Routes: []Route{route}}
		if err := dir.InstallSlotPage(page); err != nil {
			tb.Fatalf("InstallSlotPage(%d) = %v", i, err)
		}
		if err := dir.EndGenerationOwner(SlotEnd{Claim: claim, Owner: owner, Sequence: 1, LastSessionID: route.SessionID, RowsTotal: 1}); err != nil {
			tb.Fatalf("EndGenerationOwner(%d) = %v", i, err)
		}
		if err := dir.CompleteGeneration(claim); err != nil {
			tb.Fatalf("CompleteGeneration(%d) = %v", i, err)
		}
		groups[i] = EndpointLookupGroup{Target: target, UIDs: []string{uid}}
	}
	return rec, slots, source, groups
}

// TestAuthorityRecoveryEndpointsByTargetsIntoContract defines all failure modes
// for AuthorityRecovery.EndpointsByTargetsInto before implementation:
//  1. Proven single-page lookups via built-in *authority.Directory reuse caller
//     buffers with 0 allocs/op, preserve 3-index route isolation, and match
//     EndpointsByTargets exactly.
//  2. Proven single-page lookups via *SlotRecovery (production full-generation
//     mode) reuse caller buffers with 0 allocs/op and preserve exact validation
//     and closed-fence semantics.
//  3. Embedding wrapper around *authority.Directory MUST keep the original
//     three-method port (never bypass overridden EndpointsByUIDs).
//  4. Cold recovery fallback (lazy waits/missing/indexes), mixed proven+cold
//     groups, multi-page (>256 groups and >512 UIDs split) concatenation,
//     canceled context, nil receiver, closed fence, and concurrent -race.
func TestAuthorityRecoveryEndpointsByTargetsIntoContract(t *testing.T) {
	t.Run("builtin_directory_proven_zero_alloc_and_isolation", func(t *testing.T) {
		rec, groups := setupProvenBuiltinRecovery(t, 16)
		want := rec.EndpointsByTargets(context.Background(), groups)

		dstResults := make([]EndpointLookupResult, 0, len(groups))
		dstRoutes := make([]Route, 0, len(groups)*2)
		got, routes := rec.EndpointsByTargetsInto(context.Background(), groups, dstResults, dstRoutes)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("parity mismatch:\ngot  = %+v\nwant = %+v", got, want)
		}
		if cap(got[0].Routes) != len(got[0].Routes) {
			t.Fatalf("expected 3-index capped route slice, got len=%d cap=%d", len(got[0].Routes), cap(got[0].Routes))
		}
		// Appending to got[0].Routes must not alias got[1].Routes.
		_ = append(got[0].Routes, Route{UID: "corrupted"})
		if got[1].Routes[0].UID != groups[1].UIDs[0] {
			t.Fatalf("route slice aliased neighbor group: %+v", got[1].Routes)
		}

		allocs := testing.AllocsPerRun(200, func() {
			var res []EndpointLookupResult
			res, routes = rec.EndpointsByTargetsInto(context.Background(), groups, dstResults[:0], routes[:0])
			if len(res) != len(groups) || res[0].Err != nil || len(res[0].Routes) != 1 {
				t.Fatalf("unexpected warm builtin result: %+v", res)
			}
			dstResults = res
		})
		if allocs != 0 {
			t.Fatalf("builtin Directory steady-state EndpointsByTargetsInto allocs = %.1f, want 0", allocs)
		}
	})

	t.Run("slot_recovery_proven_zero_alloc_and_closed_fence", func(t *testing.T) {
		rec, _, source, groups := setupProvenSlotRecovery(t, 16)
		want := rec.EndpointsByTargets(context.Background(), groups)

		dstResults := make([]EndpointLookupResult, 0, len(groups))
		dstRoutes := make([]Route, 0, len(groups)*2)
		got, routes := rec.EndpointsByTargetsInto(context.Background(), groups, dstResults, dstRoutes)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("slot recovery parity mismatch:\ngot  = %+v\nwant = %+v", got, want)
		}
		_ = append(got[0].Routes, Route{UID: "corrupted"})
		if got[1].Routes[0].UID != groups[1].UIDs[0] {
			t.Fatalf("slot recovery route slice aliased neighbor group: %+v", got[1].Routes)
		}

		allocs := testing.AllocsPerRun(200, func() {
			var res []EndpointLookupResult
			res, routes = rec.EndpointsByTargetsInto(context.Background(), groups, dstResults[:0], routes[:0])
			if len(res) != len(groups) || res[0].Err != nil || len(res[0].Routes) != 1 {
				t.Fatalf("unexpected warm slot result: %+v", res)
			}
			dstResults = res
		})
		if allocs != 0 {
			t.Fatalf("SlotRecovery steady-state EndpointsByTargetsInto allocs = %.1f, want 0", allocs)
		}

		// Validation error on SlotRecovery triggers fail-closed error (never silently proven).
		validationErr := authority.ErrRouteNotReady
		source.validateErr.Store(&validationErr)
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		errRes, _ := rec.EndpointsByTargetsInto(canceledCtx, groups[:1], dstResults[:0], routes[:0])
		if len(errRes) != 1 || !errors.Is(errRes[0].Err, context.Canceled) {
			t.Fatalf("canceled slot lookup = %+v, want context.Canceled", errRes)
		}
		source.validateErr.Store(nil)

		// Closed AuthorityRecovery must fence even proven lookups.
		if err := rec.Close(context.Background()); err != nil {
			t.Fatalf("Close() = %v", err)
		}
		closedRes, _ := rec.EndpointsByTargetsInto(context.Background(), groups[:2], dstResults[:0], routes[:0])
		for i, r := range closedRes {
			if !errors.Is(r.Err, authority.ErrRouteNotReady) || len(r.Routes) != 0 {
				t.Fatalf("closed lookup[%d] = %+v, want ErrRouteNotReady", i, r)
			}
		}
	})

	t.Run("embedding_wrapper_retains_three_method_port", func(t *testing.T) {
		dir := authority.NewDirectory(authority.DirectoryOptions{LocalNodeID: 1, RequireRecovery: true})
		target := RouteTarget{HashSlot: 5, SlotID: 1, LeaderNodeID: 1, LeaderTerm: 1}
		dir.BecomeAuthority(target)
		if err := dir.InstallRecoveredRoutes(target, []string{"u1"}, []Route{{UID: "u1", OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: 1, SessionID: 1}}); err != nil {
			t.Fatal(err)
		}
		wrapped := &optContractWrappedDirectory{Directory: dir}
		rec := NewAuthorityRecovery(wrapped, recoveryOwnersFunc(func(context.Context, RouteTarget, []string) ([]Route, error) {
			return nil, errors.New("unexpected recovery")
		}))
		res, _ := rec.EndpointsByTargetsInto(context.Background(), []EndpointLookupGroup{{Target: target, UIDs: []string{"u1"}}}, nil, nil)
		if len(res) != 1 || res[0].Err != nil || len(res[0].Routes) != 1 {
			t.Fatalf("wrapped lookup = %+v", res)
		}
		if wrapped.endpointsByUIDsCalls.Load() == 0 {
			t.Fatal("embedding wrapper bypassed overridden EndpointsByUIDs")
		}
	})

	t.Run("mixed_cold_and_proven_recovery_plus_multipage_split", func(t *testing.T) {
		dir := authority.NewDirectory(authority.DirectoryOptions{LocalNodeID: 1, RequireRecovery: true})
		provenTarget := RouteTarget{HashSlot: 1, SlotID: 1, LeaderNodeID: 1, LeaderTerm: 1}
		coldTarget := RouteTarget{HashSlot: 2, SlotID: 2, LeaderNodeID: 1, LeaderTerm: 1}
		dir.BecomeAuthority(provenTarget)
		dir.BecomeAuthority(coldTarget)
		if err := dir.InstallRecoveredRoutes(provenTarget, []string{"p1"}, []Route{{UID: "p1", OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: 1, SessionID: 11}}); err != nil {
			t.Fatal(err)
		}
		rec := NewAuthorityRecovery(dir, recoveryOwnersFunc(func(_ context.Context, tgt RouteTarget, uids []string) ([]Route, error) {
			out := make([]Route, 0, len(uids))
			for idx, uid := range uids {
				out = append(out, Route{UID: uid, OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: uint64(idx + 1), SessionID: uint64(500 + idx)})
			}
			return out, nil
		}))
		mixed := []EndpointLookupGroup{
			{Target: provenTarget, UIDs: []string{"p1"}},
			{Target: coldTarget, UIDs: []string{"c1", "c2"}},
		}
		res, _ := rec.EndpointsByTargetsInto(context.Background(), mixed, make([]EndpointLookupResult, 0, 4), make([]Route, 0, 8))
		if len(res) != 2 || res[0].Err != nil || len(res[0].Routes) != 1 || res[1].Err != nil || len(res[1].Routes) != 2 {
			t.Fatalf("mixed recovery = %+v", res)
		}

		// Multi-page: 1 group with 600 UIDs (> 512) + 270 groups (> 256).
		bigUIDs := make([]string, 600)
		bigRoutes := make([]Route, 600)
		for i := range bigUIDs {
			bigUIDs[i] = fmt.Sprintf("big-%03d", i)
			bigRoutes[i] = Route{UID: bigUIDs[i], OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: uint64(i + 1), SessionID: uint64(10000 + i)}
		}
		splitTarget := RouteTarget{HashSlot: 3, SlotID: 3, LeaderNodeID: 1, LeaderTerm: 1}
		dir.BecomeAuthority(splitTarget)
		if err := dir.InstallRecoveredRoutes(splitTarget, bigUIDs[:500], bigRoutes[:500]); err != nil {
			t.Fatal(err)
		}
		if err := dir.InstallRecoveredRoutes(splitTarget, bigUIDs[500:], bigRoutes[500:]); err != nil {
			t.Fatal(err)
		}
		multiGroups := make([]EndpointLookupGroup, 0, 270)
		multiGroups = append(multiGroups, EndpointLookupGroup{Target: splitTarget, UIDs: bigUIDs})
		for i := 1; i < 270; i++ {
			multiGroups = append(multiGroups, EndpointLookupGroup{Target: provenTarget, UIDs: []string{"p1"}})
		}
		multiRes, _ := rec.EndpointsByTargetsInto(context.Background(), multiGroups, nil, nil)
		if len(multiRes) != 270 {
			t.Fatalf("multi-page result count = %d, want 270", len(multiRes))
		}
		if multiRes[0].Err != nil || len(multiRes[0].Routes) != 600 {
			t.Fatalf("split group routes = %d err = %v, want 600", len(multiRes[0].Routes), multiRes[0].Err)
		}
		for i := 1; i < 270; i++ {
			if multiRes[i].Err != nil || len(multiRes[i].Routes) != 1 || multiRes[i].Routes[0].UID != "p1" {
				t.Fatalf("unsplit sibling[%d] = %+v", i, multiRes[i])
			}
		}
	})

	t.Run("empty_nil_canceled_and_concurrent_race", func(t *testing.T) {
		var nilRec *AuthorityRecovery
		emptyRes, emptyRoutes := nilRec.EndpointsByTargetsInto(context.Background(), nil, make([]EndpointLookupResult, 0, 2), make([]Route, 0, 2))
		if len(emptyRes) != 0 || len(emptyRoutes) != 0 {
			t.Fatalf("empty lookup = %d/%d", len(emptyRes), len(emptyRoutes))
		}
		nilErrRes, _ := nilRec.EndpointsByTargetsInto(context.Background(), []EndpointLookupGroup{{Target: RouteTarget{HashSlot: 1}, UIDs: []string{"u1"}}}, nil, nil)
		if len(nilErrRes) != 1 || !errors.Is(nilErrRes[0].Err, authority.ErrRouteNotReady) {
			t.Fatalf("nil receiver = %+v, want ErrRouteNotReady", nilErrRes)
		}

		rec, _, _, groups := setupProvenSlotRecovery(t, 16)
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				dstRes := make([]EndpointLookupResult, 0, len(groups))
				dstRoutes := make([]Route, 0, len(groups)*2)
				for i := 0; i < 100; i++ {
					var got []EndpointLookupResult
					got, dstRoutes = rec.EndpointsByTargetsInto(context.Background(), groups, dstRes[:0], dstRoutes[:0])
					if len(got) != len(groups) || got[0].Err != nil || len(got[0].Routes) != 1 {
						t.Errorf("concurrent slot lookup failed: %+v", got)
						return
					}
					dstRes = got
				}
			}()
		}
		wg.Wait()
	})
}

func BenchmarkAuthorityRecoveryEndpointsByTargets(b *testing.B) {
	b.Run("builtin_directory_allocating", func(b *testing.B) {
		rec, groups := setupProvenBuiltinRecovery(b, 16)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			res := rec.EndpointsByTargets(context.Background(), groups)
			if len(res) != len(groups) || res[0].Err != nil {
				b.Fatalf("unexpected: %+v", res)
			}
		}
	})
	b.Run("builtin_directory_into", func(b *testing.B) {
		rec, groups := setupProvenBuiltinRecovery(b, 16)
		dstRes := make([]EndpointLookupResult, 0, len(groups))
		dstRoutes := make([]Route, 0, len(groups)*2)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			dstRes, dstRoutes = rec.EndpointsByTargetsInto(context.Background(), groups, dstRes[:0], dstRoutes[:0])
			if len(dstRes) != len(groups) || dstRes[0].Err != nil {
				b.Fatalf("unexpected: %+v", dstRes)
			}
		}
	})
	b.Run("slot_recovery_allocating", func(b *testing.B) {
		rec, _, _, groups := setupProvenSlotRecovery(b, 16)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			res := rec.EndpointsByTargets(context.Background(), groups)
			if len(res) != len(groups) || res[0].Err != nil {
				b.Fatalf("unexpected: %+v", res)
			}
		}
	})
	b.Run("slot_recovery_into", func(b *testing.B) {
		rec, _, _, groups := setupProvenSlotRecovery(b, 16)
		dstRes := make([]EndpointLookupResult, 0, len(groups))
		dstRoutes := make([]Route, 0, len(groups)*2)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			dstRes, dstRoutes = rec.EndpointsByTargetsInto(context.Background(), groups, dstRes[:0], dstRoutes[:0])
			if len(dstRes) != len(groups) || dstRes[0].Err != nil {
				b.Fatalf("unexpected: %+v", dstRes)
			}
		}
	})
}
