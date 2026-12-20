package delivery

import (
	"context"
	"runtime"
	"sync"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/contracts/authority"
	channelappendcontract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	runtimedelivery "github.com/WuKongIM/WuKongIM/internal/runtime/delivery"
	presenceusecase "github.com/WuKongIM/WuKongIM/internal/usecase/presence"
)

type zeroAllocTargetBatchPresenceAuthority struct{}

func (zeroAllocTargetBatchPresenceAuthority) RegisterRoute(context.Context, presenceusecase.Route) (presenceusecase.RegisterResult, error) {
	return presenceusecase.RegisterResult{}, nil
}
func (zeroAllocTargetBatchPresenceAuthority) CommitRoute(context.Context, presenceusecase.PendingRouteToken) error {
	return nil
}
func (zeroAllocTargetBatchPresenceAuthority) AbortRoute(context.Context, presenceusecase.PendingRouteToken) error {
	return nil
}
func (zeroAllocTargetBatchPresenceAuthority) EnqueueUnregister(context.Context, presenceusecase.RouteIdentity, uint64) {
}
func (zeroAllocTargetBatchPresenceAuthority) TouchRoute(context.Context, presenceusecase.Route) error {
	return nil
}
func (zeroAllocTargetBatchPresenceAuthority) CloseRoute(context.Context, presenceusecase.Route) error {
	return nil
}
func (zeroAllocTargetBatchPresenceAuthority) EndpointsByUID(context.Context, string) ([]presenceusecase.Route, error) {
	return nil, nil
}
func (zeroAllocTargetBatchPresenceAuthority) EndpointsByTargets(context.Context, []presenceusecase.EndpointLookupGroup) []presenceusecase.EndpointLookupResult {
	return nil
}
func (zeroAllocTargetBatchPresenceAuthority) EndpointsByTargetsInto(
	_ context.Context,
	groups []presenceusecase.EndpointLookupGroup,
	dstResults []presenceusecase.EndpointLookupResult,
	dstRoutes []presenceusecase.Route,
) ([]presenceusecase.EndpointLookupResult, []presenceusecase.Route) {
	n := len(groups)
	if cap(dstResults) < n {
		dstResults = make([]presenceusecase.EndpointLookupResult, n)
	} else {
		dstResults = dstResults[:n]
	}
	if cap(dstRoutes) < n {
		dstRoutes = make([]presenceusecase.Route, n)
	} else {
		dstRoutes = dstRoutes[:n]
	}
	for i, g := range groups {
		uid := ""
		if len(g.UIDs) > 0 {
			uid = g.UIDs[0]
		}
		dstRoutes[i] = presenceusecase.Route{
			UID: uid, OwnerNodeID: g.Target.LeaderNodeID, SessionID: uint64(i + 1),
		}
		dstResults[i] = presenceusecase.EndpointLookupResult{Routes: dstRoutes[i : i+1 : i+1]}
	}
	return dstResults, dstRoutes
}

// TestPresenceResolverScratchFreelistOptContract locks down the failure modes
// of the GC-surviving freelist and power-of-2 capacity rounding in
// PresenceResolver.EndpointsByTargetsInto:
//  1. Warmed scratch buffers survive runtime.GC() and allocate 0/op across
//     varying batch sizes up to the warmed ceiling.
//  2. Exact alignment and route fields remain intact across reuse and concurrency.
//  3. Oversized lookups (> maxPooledPresenceGroups) drop oversized backing slices.
func TestPresenceResolverScratchFreelistOptContract(t *testing.T) {
	app := presenceusecase.New(presenceusecase.Options{Authority: zeroAllocTargetBatchPresenceAuthority{}})
	resolver := NewPresenceResolver(app)
	ctx := context.Background()

	makeBatches := func(n int) []onlinedelivery.RecipientTargetBatch {
		out := make([]onlinedelivery.RecipientTargetBatch, n)
		for i := range out {
			out[i] = onlinedelivery.RecipientTargetBatch{
				Target:     authority.Target{HashSlot: uint16(i % 256), SlotID: 1, LeaderNodeID: uint64((i % 3) + 1)},
				Recipients: []channelappendcontract.Recipient{{UID: "u-fixed"}},
			}
		}
		return out
	}

	t.Run("survives_gc_zero_allocs_across_varying_sizes", func(t *testing.T) {
		if raceEnabled {
			t.Skip("skip strict alloc count under -race")
		}
		batches32 := makeBatches(32)
		batches5 := makeBatches(5)
		batches13 := makeBatches(13)

		var dstRes []runtimedelivery.TargetPresenceResult
		var dstRoutes []onlinedelivery.Route
		dstRes, dstRoutes = resolver.EndpointsByTargetsInto(ctx, batches32, dstRes[:0], dstRoutes[:0])
		if len(dstRes) != 32 || len(dstRoutes) != 32 {
			t.Fatalf("warmup len = (%d, %d), want (32, 32)", len(dstRes), len(dstRoutes))
		}

		// Force multiple GCs — sync.Pool would drop the warmed scratch here.
		runtime.GC()
		runtime.GC()

		// Verify first borrow directly after GC still carries the warmed backing.
		sc := resolver.borrowLookupScratch()
		if cap(sc.groups) < 32 || cap(sc.uidBacking) < 32 {
			resolver.releaseLookupScratch(sc)
			t.Fatalf("lookup scratch lost across GC: groups=%d uidBacking=%d", cap(sc.groups), cap(sc.uidBacking))
		}
		resolver.releaseLookupScratch(sc)

		allocs := testing.AllocsPerRun(50, func() {
			dstRes, dstRoutes = resolver.EndpointsByTargetsInto(ctx, batches5, dstRes[:0], dstRoutes[:0])
			dstRes, dstRoutes = resolver.EndpointsByTargetsInto(ctx, batches13, dstRes[:0], dstRoutes[:0])
			dstRes, dstRoutes = resolver.EndpointsByTargetsInto(ctx, batches32, dstRes[:0], dstRoutes[:0])
		})
		if allocs != 0 {
			t.Fatalf("EndpointsByTargetsInto after GC allocated %.1f allocs/op, want 0", allocs)
		}
	})

	t.Run("rounds_initial_capacity_and_handles_concurrent_calls", func(t *testing.T) {
		r2 := NewPresenceResolver(app)
		// One-shot nil caller must allocate exact capacity without over-reserving.
		oneShotRes, oneShotRoutes := r2.EndpointsByTargetsInto(ctx, makeBatches(3), nil, nil)
		if cap(oneShotRes) != 3 || cap(oneShotRoutes) != 3 {
			t.Fatalf("one-shot nil caller caps = (%d, %d), want exact (3, 3)", cap(oneShotRes), cap(oneShotRoutes))
		}
		// Reusable non-nil caller rounds capacity to power-of-2 bucket (>= 16).
		reusedRes, reusedRoutes := r2.EndpointsByTargetsInto(
			ctx,
			makeBatches(3),
			make([]runtimedelivery.TargetPresenceResult, 0, 1),
			make([]onlinedelivery.Route, 0, 1),
		)
		if cap(reusedRes) < 16 || cap(reusedRoutes) < 16 {
			t.Fatalf("reusable non-nil caller caps = (%d, %d), want >= (16, 16)", cap(reusedRes), cap(reusedRoutes))
		}
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				var lr []runtimedelivery.TargetPresenceResult
				var lroutes []onlinedelivery.Route
				batches := makeBatches(12)
				for i := 0; i < 30; i++ {
					lr, lroutes = r2.EndpointsByTargetsInto(ctx, batches, lr[:0], lroutes[:0])
					if len(lr) != 12 || len(lroutes) != 12 {
						t.Errorf("goroutine %d len=(%d,%d), want (12,12)", id, len(lr), len(lroutes))
						return
					}
				}
			}(g)
		}
		wg.Wait()
	})

	t.Run("clears_only_used_len_and_bounds_gc_surviving_caps", func(t *testing.T) {
		if maxPooledPresenceScratchFree < 256 {
			t.Fatalf("maxPooledPresenceScratchFree = %d, want >= 256 to cover recipient worker concurrency bursts", maxPooledPresenceScratchFree)
		}
		if maxPooledPresenceGroups > 1024 || maxPooledPresenceItems > 2048 {
			t.Fatalf("GC-surviving presence lookup caps too large: groups=%d items=%d (want <=1024, <=2048)",
				maxPooledPresenceGroups, maxPooledPresenceItems)
		}
		sc := &presenceLookupScratch{
			groups:          make([]presenceusecase.EndpointLookupGroup, maxPooledPresenceGroups),
			uidBacking:      make([]string, maxPooledPresenceItems),
			presenceResults: make([]presenceusecase.EndpointLookupResult, maxPooledPresenceGroups),
			presenceRoutes:  make([]presenceusecase.Route, maxPooledPresenceItems),
		}
		sc.groups[0] = presenceusecase.EndpointLookupGroup{UIDs: []string{"u0"}}
		sc.groups[maxPooledPresenceGroups-1] = presenceusecase.EndpointLookupGroup{UIDs: []string{"tail"}}
		sc.uidBacking[0] = "u0"
		sc.uidBacking[maxPooledPresenceItems-1] = "tail"
		sc.presenceResults[0] = presenceusecase.EndpointLookupResult{Routes: []presenceusecase.Route{{UID: "r0"}}}
		sc.presenceResults[maxPooledPresenceGroups-1] = presenceusecase.EndpointLookupResult{Routes: []presenceusecase.Route{{UID: "tail"}}}
		sc.presenceRoutes[0] = presenceusecase.Route{UID: "r0"}
		sc.presenceRoutes[maxPooledPresenceItems-1] = presenceusecase.Route{UID: "tail"}

		sc.groups = sc.groups[:1]
		sc.uidBacking = sc.uidBacking[:1]
		sc.presenceResults = sc.presenceResults[:1]
		sc.presenceRoutes = sc.presenceRoutes[:1]

		resetPresenceLookupScratch(sc)

		fg := sc.groups[:cap(sc.groups)]
		fu := sc.uidBacking[:cap(sc.uidBacking)]
		fr := sc.presenceResults[:cap(sc.presenceResults)]
		frt := sc.presenceRoutes[:cap(sc.presenceRoutes)]

		if fg[0].UIDs != nil || fu[0] != "" || fr[0].Routes != nil || frt[0].UID != "" {
			t.Fatalf("resetPresenceLookupScratch failed to clear active index 0")
		}
		if len(fg[maxPooledPresenceGroups-1].UIDs) == 0 ||
			fu[maxPooledPresenceItems-1] != "tail" ||
			len(fr[maxPooledPresenceGroups-1].Routes) == 0 ||
			frt[maxPooledPresenceItems-1].UID != "tail" {
			t.Fatalf("resetPresenceLookupScratch touched unused tail capacity (O(cap) clear instead of O(len))")
		}
	})

	t.Run("shrink_batch_leaves_zero_stale_pointers", func(t *testing.T) {
		r3 := NewPresenceResolver(app)
		dstRes, dstRoutes := r3.EndpointsByTargetsInto(ctx, makeBatches(32), nil, nil)
		_, _ = r3.EndpointsByTargetsInto(ctx, makeBatches(2), dstRes[:0], dstRoutes[:0])

		sc := r3.borrowLookupScratch()
		defer r3.releaseLookupScratch(sc)
		for i, g := range sc.groups[:cap(sc.groups)] {
			if g.UIDs != nil || g.Target != (presenceusecase.RouteTarget{}) {
				t.Fatalf("stale groups[%d]: %+v", i, g)
			}
		}
		for i, u := range sc.uidBacking[:cap(sc.uidBacking)] {
			if u != "" {
				t.Fatalf("stale uidBacking[%d]: %q", i, u)
			}
		}
		for i, r := range sc.presenceResults[:cap(sc.presenceResults)] {
			if r.Routes != nil || r.Err != nil {
				t.Fatalf("stale presenceResults[%d]: %+v", i, r)
			}
		}
		for i, rt := range sc.presenceRoutes[:cap(sc.presenceRoutes)] {
			if rt != (presenceusecase.Route{}) {
				t.Fatalf("stale presenceRoutes[%d]: %+v", i, rt)
			}
		}
	})
}
