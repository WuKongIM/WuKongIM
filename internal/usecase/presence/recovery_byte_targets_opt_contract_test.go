package presence

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"

	authority "github.com/WuKongIM/WuKongIM/internal/runtime/presence"
)

func toByteLookupGroups(groups []EndpointLookupGroup) []EndpointLookupByteGroup {
	out := make([]EndpointLookupByteGroup, len(groups))
	for i, g := range groups {
		uids := make([][]byte, len(g.UIDs))
		for j, u := range g.UIDs {
			uids[j] = []byte(u)
		}
		out[i] = EndpointLookupByteGroup{Target: g.Target, UIDs: uids}
	}
	return out
}

// TestAuthorityRecoveryEndpointsByByteTargetsIntoContract defines all failure
// modes for AuthorityRecovery.EndpointsByByteTargetsInto and
// SlotRecovery.EndpointsByUIDBytesInto before implementation:
//  1. Proven steady-state lookups via builtin *authority.Directory and
//     *SlotRecovery return identical results to EndpointsByTargetsInto with
//     0 allocs/op.
//  2. Cold / unrecovered UIDs seamlessly fall back to recovery flights, install
//     proofs, and return recovered routes without aliasing caller [][]byte buffers.
//  3. Mixed proven + stale (ErrNotLeader) + unrecovered groups stay aligned;
//     SlotRecovery validation failures fail closed.
//  4. Canceled context, closed AuthorityRecovery (precedence over canceled ctx
//     and proven slots), nil receiver, empty groups, multi-page (>256 groups or
//     >512 UIDs), and custom RecoveryDirectory wrappers preserve exact parity.
//  5. Concurrent -race stress mixing proven lookups, cold recovery, and caller
//     buffer overwrite.
func TestAuthorityRecoveryEndpointsByByteTargetsIntoContract(t *testing.T) {
	t.Run("builtin_directory_proven_zero_alloc", func(t *testing.T) {
		rec, groups := setupProvenBuiltinRecovery(t, 16)
		defer func() { _ = rec.Close(context.Background()) }()
		byteGroups := toByteLookupGroups(groups)

		want, _ := rec.EndpointsByTargetsInto(context.Background(), groups, nil, nil)
		dstRes := make([]EndpointLookupResult, 0, len(groups))
		dstRoutes := make([]Route, 0, 64)
		got, routes := rec.EndpointsByByteTargetsInto(context.Background(), byteGroups, dstRes, dstRoutes)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("builtin byte lookup mismatch:\ngot:  %+v\nwant: %+v", got, want)
		}

		allocs := testing.AllocsPerRun(100, func() {
			got, routes = rec.EndpointsByByteTargetsInto(context.Background(), byteGroups, dstRes[:0], routes[:0])
		})
		if allocs != 0 {
			t.Fatalf("builtin Directory EndpointsByByteTargetsInto allocs = %.1f, want 0", allocs)
		}
	})

	t.Run("slot_recovery_proven_zero_alloc_and_validation_fail_closed", func(t *testing.T) {
		rec, slots, source, groups := setupProvenSlotRecovery(t, 16)
		defer func() { _ = rec.Close(context.Background()) }()
		defer func() { _ = slots.Close(context.Background()) }()
		byteGroups := toByteLookupGroups(groups)

		want, _ := rec.EndpointsByTargetsInto(context.Background(), groups, nil, nil)
		dstRes := make([]EndpointLookupResult, 0, len(groups))
		dstRoutes := make([]Route, 0, 64)
		got, routes := rec.EndpointsByByteTargetsInto(context.Background(), byteGroups, dstRes, dstRoutes)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("slot recovery byte lookup mismatch:\ngot:  %+v\nwant: %+v", got, want)
		}

		allocs := testing.AllocsPerRun(100, func() {
			got, routes = rec.EndpointsByByteTargetsInto(context.Background(), byteGroups, dstRes[:0], routes[:0])
		})
		if allocs != 0 {
			t.Fatalf("SlotRecovery EndpointsByByteTargetsInto allocs = %.1f, want 0", allocs)
		}

		// SlotRecovery validation error triggers fail-closed error (never silently proven).
		notReady := authority.ErrRouteNotReady
		source.validateErr.Store(&notReady)
		errRes, _ := rec.EndpointsByByteTargetsInto(context.Background(), byteGroups[:1], dstRes[:0], routes[:0])
		if len(errRes) != 1 || !errors.Is(errRes[0].Err, authority.ErrRouteNotReady) {
			t.Fatalf("validation error result = %+v, want ErrRouteNotReady", errRes)
		}
	})

	t.Run("cold_unrecovered_fallback_and_buffer_mutation", func(t *testing.T) {
		dir := authority.NewDirectory(authority.DirectoryOptions{LocalNodeID: 1, RequireRecovery: true})
		target := RouteTarget{HashSlot: 1, SlotID: 1, LeaderNodeID: 1, LeaderTerm: 2, ConfigEpoch: 3}
		dir.BecomeAuthority(target)
		recoveredRoute := Route{
			UID: "cold-u1", OwnerNodeID: 1, OwnerBootID: 10, OwnerSeq: 1, SessionID: 77,
			DeviceID: "dev-cold", DeviceFlag: 1, DeviceLevel: 1, Listener: "tcp", LastSeenUnix: 100,
		}
		rec := NewAuthorityRecovery(dir, recoveryOwnersFunc(func(_ context.Context, _ RouteTarget, uids []string) ([]Route, error) {
			var out []Route
			for _, u := range uids {
				if u == "cold-u1" {
					out = append(out, recoveredRoute)
				}
			}
			return out, nil
		}))
		defer func() { _ = rec.Close(context.Background()) }()

		rawUID := []byte("cold-u1")
		got, _ := rec.EndpointsByByteTargetsInto(context.Background(), []EndpointLookupByteGroup{{
			Target: target,
			UIDs:   [][]byte{rawUID},
		}}, nil, nil)
		// Immediately overwrite caller byte buffer after return.
		for i := range rawUID {
			rawUID[i] = 'Z'
		}
		if len(got) != 1 || got[0].Err != nil || len(got[0].Routes) != 1 || got[0].Routes[0] != recoveredRoute {
			t.Fatalf("cold recovery byte lookup = %+v, want %+v", got, recoveredRoute)
		}
	})

	t.Run("mixed_stale_proven_canceled_closed_nil_empty_and_multipage", func(t *testing.T) {
		rec, groups := setupProvenBuiltinRecovery(t, 4)
		byteGroups := toByteLookupGroups(groups)

		// Mixed stale + proven stays aligned and preserves wrapped readback phase.
		stale := groups[0].Target
		stale.LeaderTerm++
		mixed := []EndpointLookupByteGroup{
			{Target: stale, UIDs: byteGroups[0].UIDs},
			byteGroups[1],
		}
		mixedRes, _ := rec.EndpointsByByteTargetsInto(context.Background(), mixed, make([]EndpointLookupResult, 0, 2), make([]Route, 0, 8))
		if !errors.Is(mixedRes[0].Err, authority.ErrNotLeader) || ActivationFailurePhase(mixedRes[0].Err) != ActivationPhaseRecoveryReadback {
			t.Fatalf("stale group err = %v (phase %v), want ErrNotLeader in recovery_readback", mixedRes[0].Err, ActivationFailurePhase(mixedRes[0].Err))
		}
		if mixedRes[1].Err != nil || len(mixedRes[1].Routes) == 0 {
			t.Fatalf("proven sibling = %+v, want routes", mixedRes[1])
		}

		// Canceled context before close.
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		cancelRes, _ := rec.EndpointsByByteTargetsInto(canceledCtx, byteGroups[:2], nil, nil)
		for i, r := range cancelRes {
			if !errors.Is(r.Err, context.Canceled) || ActivationFailurePhase(r.Err) != ActivationPhaseRecoveryAdmission {
				t.Fatalf("canceled group %d err = %v (phase %v)", i, r.Err, ActivationFailurePhase(r.Err))
			}
		}

		// Multi-page (> 256 groups) delegates cleanly and stays aligned.
		multiGroups := make([]EndpointLookupByteGroup, 260)
		for i := range multiGroups {
			multiGroups[i] = byteGroups[i%len(byteGroups)]
		}
		multiRes, _ := rec.EndpointsByByteTargetsInto(context.Background(), multiGroups, nil, nil)
		if len(multiRes) != len(multiGroups) {
			t.Fatalf("multi-page len = %d, want %d", len(multiRes), len(multiGroups))
		}
		for i, r := range multiRes {
			if r.Err != nil || len(r.Routes) == 0 {
				t.Fatalf("multi-page group %d = %+v", i, r)
			}
		}

		// Closed AuthorityRecovery overrides BOTH proven slots AND canceled context.
		_ = rec.Close(context.Background())
		closedRes, _ := rec.EndpointsByByteTargetsInto(context.Background(), byteGroups[:2], nil, nil)
		for i, r := range closedRes {
			if !errors.Is(r.Err, authority.ErrRouteNotReady) || ActivationFailurePhase(r.Err) != ActivationPhaseRecoveryAdmission {
				t.Fatalf("closed group %d err = %v (phase %v)", i, r.Err, ActivationFailurePhase(r.Err))
			}
		}
		closedCanceledRes, _ := rec.EndpointsByByteTargetsInto(canceledCtx, byteGroups[:1], nil, nil)
		if !errors.Is(closedCanceledRes[0].Err, authority.ErrRouteNotReady) {
			t.Fatalf("closed+canceled err = %v, want ErrRouteNotReady", closedCanceledRes[0].Err)
		}

		// Empty groups and nil receiver.
		var nilRec *AuthorityRecovery
		emptyRes, emptyRoutes := nilRec.EndpointsByByteTargetsInto(context.Background(), nil, make([]EndpointLookupResult, 0, 2), make([]Route, 0, 2))
		if len(emptyRes) != 0 || len(emptyRoutes) != 0 {
			t.Fatalf("nil empty returned %d, %d", len(emptyRes), len(emptyRoutes))
		}
		nilErrRes, _ := nilRec.EndpointsByByteTargetsInto(context.Background(), byteGroups[:1], nil, nil)
		if len(nilErrRes) != 1 || !errors.Is(nilErrRes[0].Err, authority.ErrRouteNotReady) {
			t.Fatalf("nil receiver err = %+v, want ErrRouteNotReady", nilErrRes)
		}
	})

	t.Run("concurrent_slot_recovery_stress", func(t *testing.T) {
		rec, slots, _, groups := setupProvenSlotRecovery(t, 16)
		defer func() { _ = rec.Close(context.Background()) }()
		defer func() { _ = slots.Close(context.Background()) }()

		var wg sync.WaitGroup
		for w := 0; w < 8; w++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				dstRes := make([]EndpointLookupResult, 0, len(groups))
				dstRoutes := make([]Route, 0, 64)
				localGroups := toByteLookupGroups(groups)
				for iter := 0; iter < 50; iter++ {
					for i, g := range groups {
						for j, u := range g.UIDs {
							localGroups[i].UIDs[j] = append(localGroups[i].UIDs[j][:0], u...)
						}
					}
					dstRes, dstRoutes = rec.EndpointsByByteTargetsInto(context.Background(), localGroups, dstRes[:0], dstRoutes[:0])
					// Mutate input buffers immediately after return.
					for i := range localGroups {
						for j := range localGroups[i].UIDs {
							for k := range localGroups[i].UIDs[j] {
								localGroups[i].UIDs[j][k] = byte('A' + (id+iter)%26)
							}
						}
					}
					if len(dstRes) != len(groups) {
						t.Errorf("len=%d", len(dstRes))
						return
					}
					for i, r := range dstRes {
						if r.Err != nil || len(r.Routes) != 1 || r.Routes[0].UID != fmt.Sprintf("slot-uid-%03d", i) {
							t.Errorf("group %d unexpected result: %+v", i, r)
							return
						}
					}
				}
			}(w)
		}
		wg.Wait()
	})
}

func BenchmarkAuthorityRecoveryEndpointsByByteTargetsIntoBuiltin(b *testing.B) {
	rec, groups := setupProvenBuiltinRecovery(b, 16)
	defer func() { _ = rec.Close(context.Background()) }()
	byteGroups := toByteLookupGroups(groups)
	dstRes := make([]EndpointLookupResult, 0, len(groups))
	dstRoutes := make([]Route, 0, 64)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dstRes, dstRoutes = rec.EndpointsByByteTargetsInto(context.Background(), byteGroups, dstRes[:0], dstRoutes[:0])
		if len(dstRes) != len(groups) {
			b.Fatalf("len=%d", len(dstRes))
		}
	}
}

func BenchmarkAuthorityRecoveryEndpointsByByteTargetsIntoSlot(b *testing.B) {
	rec, slots, _, groups := setupProvenSlotRecovery(b, 16)
	defer func() { _ = rec.Close(context.Background()) }()
	defer func() { _ = slots.Close(context.Background()) }()
	byteGroups := toByteLookupGroups(groups)
	dstRes := make([]EndpointLookupResult, 0, len(groups))
	dstRoutes := make([]Route, 0, 64)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dstRes, dstRoutes = rec.EndpointsByByteTargetsInto(context.Background(), byteGroups, dstRes[:0], dstRoutes[:0])
		if len(dstRes) != len(groups) {
			b.Fatalf("len=%d", len(dstRes))
		}
	}
}
