package delivery

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/contracts/authority"
	channelappendcontract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
)

type panicAfterWritePresenceStub struct{}

func (panicAfterWritePresenceStub) EndpointsByTargets(context.Context, []onlinedelivery.RecipientTargetBatch) []TargetPresenceResult {
	panic("unexpected non-buffered call")
}

func (panicAfterWritePresenceStub) EndpointsByTargetsInto(
	_ context.Context,
	_ []onlinedelivery.RecipientTargetBatch,
	dstResults []TargetPresenceResult,
	dstRoutes []onlinedelivery.Route,
) ([]TargetPresenceResult, []onlinedelivery.Route) {
	if cap(dstRoutes) > 0 {
		dstRoutes = dstRoutes[:1]
		dstRoutes[0] = onlinedelivery.Route{UID: "dirty-before-panic", OwnerNodeID: 2}
	}
	if cap(dstResults) > 0 {
		dstResults = dstResults[:1]
		dstResults[0] = TargetPresenceResult{Routes: dstRoutes}
	}
	panic("simulated presence panic after partial buffer write")
}

// TestRuntimePlanScratchFreelistOptContract locks down the GC-surviving bounded
// freelist for Runtime.processPlan's planProcessScratch:
//  1. Warmed scratch buffers survive runtime.GC() and allocate 0/op on reuse.
//  2. Oversized buffers (> maxPooledPlanResults / maxPooledPlanRoutes) are
//     dropped on release without polluting the freelist or zeroing discarded memory.
//  3. Release clears strictly O(len) used elements (never memsetting unused tail
//     capacity on every small message) and bounds GC-surviving slice capacities.
//  4. Multi-owner plan reuse and panicking presence resolvers leave zero stale
//     pointers in any retained freelist entry.
//  5. Concurrent borrow/release under -race is safe and clears references.
func TestRuntimePlanScratchFreelistOptContract(t *testing.T) {
	t.Run("survives_gc_zero_allocs", func(t *testing.T) {
		if raceEnabled {
			t.Skip("skip strict alloc count under -race")
		}
		rt := NewRuntime(RuntimeOptions{LocalNodeID: 1})
		sc := rt.borrowPlanProcessScratch()
		sc.results = make([]TargetPresenceResult, 0, 32)
		sc.presenceRoutes = make([]onlinedelivery.Route, 0, 64)
		rt.releasePlanProcessScratch(sc)

		runtime.GC()
		runtime.GC()

		allocs := testing.AllocsPerRun(50, func() {
			s := rt.borrowPlanProcessScratch()
			if cap(s.results) < 32 || cap(s.presenceRoutes) < 64 {
				t.Fatalf("planProcessScratch lost across GC: results=%d routes=%d", cap(s.results), cap(s.presenceRoutes))
			}
			rt.releasePlanProcessScratch(s)
		})
		if allocs != 0 {
			t.Fatalf("borrow/releasePlanProcessScratch after GC allocated %.1f allocs/op, want 0", allocs)
		}
	})

	t.Run("clears_only_used_len_and_bounds_gc_surviving_caps", func(t *testing.T) {
		if maxPooledPlanScratchFree < 256 {
			t.Fatalf("maxPooledPlanScratchFree = %d, want >= 256 to cover recipient worker concurrency bursts", maxPooledPlanScratchFree)
		}
		if maxPooledPlanResults > 1024 || maxPooledPlanRoutes > 2048 {
			t.Fatalf("GC-surviving plan scratch caps too large: results=%d routes=%d (want <=1024, <=2048)",
				maxPooledPlanResults, maxPooledPlanRoutes)
		}

		// Allocate at max retained capacity, place sentinels in unused tail [cap-1],
		// and populate index 0 (len=1). resetPlanProcessScratch must clear index 0
		// without touching unused tail [cap-1] (O(len), never O(cap)).
		sc := &planProcessScratch{
			results:        make([]TargetPresenceResult, maxPooledPlanResults),
			presenceRoutes: make([]onlinedelivery.Route, maxPooledPlanRoutes),
			ownerRoutes:    make([]onlinedelivery.Route, maxPooledPlanRoutes),
			owners:         make([]ownerRouteBucket, maxPooledPlanResults),
			offlineUIDs:    make([]string, maxPooledPlanResults),
		}
		sc.results[0] = TargetPresenceResult{Routes: []onlinedelivery.Route{{UID: "u0"}}}
		sc.results[maxPooledPlanResults-1] = TargetPresenceResult{Routes: []onlinedelivery.Route{{UID: "tail"}}}
		sc.presenceRoutes[0] = onlinedelivery.Route{UID: "p0"}
		sc.presenceRoutes[maxPooledPlanRoutes-1] = onlinedelivery.Route{UID: "tail"}
		sc.ownerRoutes[0] = onlinedelivery.Route{UID: "o0"}
		sc.ownerRoutes[maxPooledPlanRoutes-1] = onlinedelivery.Route{UID: "tail"}
		sc.owners[0] = ownerRouteBucket{nodeID: 1, count: 1}
		sc.owners[maxPooledPlanResults-1] = ownerRouteBucket{nodeID: 99}
		sc.offlineUIDs[0] = "off0"
		sc.offlineUIDs[maxPooledPlanResults-1] = "tail"

		// Shrink len to 1 so [1:cap] is the unused tail.
		sc.results = sc.results[:1]
		sc.presenceRoutes = sc.presenceRoutes[:1]
		sc.ownerRoutes = sc.ownerRoutes[:1]
		sc.owners = sc.owners[:1]
		sc.offlineUIDs = sc.offlineUIDs[:1]

		resetPlanProcessScratch(sc)

		fullResults := sc.results[:cap(sc.results)]
		fullPresence := sc.presenceRoutes[:cap(sc.presenceRoutes)]
		fullOwners := sc.ownerRoutes[:cap(sc.ownerRoutes)]
		fullBuckets := sc.owners[:cap(sc.owners)]
		fullOffline := sc.offlineUIDs[:cap(sc.offlineUIDs)]

		if fullResults[0].Routes != nil || fullPresence[0].UID != "" || fullOwners[0].UID != "" || fullBuckets[0].nodeID != 0 || fullOffline[0] != "" {
			t.Fatalf("resetPlanProcessScratch failed to clear active index 0")
		}
		if len(fullResults[maxPooledPlanResults-1].Routes) == 0 ||
			fullPresence[maxPooledPlanRoutes-1].UID != "tail" ||
			fullOwners[maxPooledPlanRoutes-1].UID != "tail" ||
			fullBuckets[maxPooledPlanResults-1].nodeID != 99 ||
			fullOffline[maxPooledPlanResults-1] != "tail" {
			t.Fatalf("resetPlanProcessScratch touched unused tail capacity (O(cap) clear instead of O(len))")
		}
	})

	t.Run("multi_owner_reuse_and_panic_leave_zero_stale_pointers", func(t *testing.T) {
		makeRoutes := func(n int) []onlinedelivery.Route {
			out := make([]onlinedelivery.Route, n)
			for i := 0; i < n; i++ {
				out[i] = onlinedelivery.Route{
					UID:         fmt.Sprintf("u-%d", i+1),
					OwnerNodeID: uint64((i % 3) + 2),
					SessionID:   uint64(100 + i),
					DeviceID:    fmt.Sprintf("dev-%d", i),
				}
			}
			return out
		}
		makePlan := func(n int) onlinedelivery.RecipientDeliveryPlan {
			recips := make([]channelappendcontract.Recipient, n)
			for i := 0; i < n; i++ {
				recips[i] = channelappendcontract.Recipient{UID: fmt.Sprintf("u-%d", i+1)}
			}
			return onlinedelivery.RecipientDeliveryPlan{
				Mode: onlinedelivery.ModeDurable,
				Event: channelappendcontract.CommittedEnvelope{
					ChannelID: "g-zero-stale", ChannelType: 2, MessageID: 88, MessageSeq: 1,
					FromUID: "sender", ClientMsgNo: "cmn-88", Payload: []byte("hi"),
				},
				Targets: []onlinedelivery.RecipientTargetBatch{{
					Target:     authority.Target{HashSlot: 1, SlotID: 1, LeaderNodeID: 1, LeaderTerm: 1, ConfigEpoch: 1, RouteRevision: 1, AuthorityEpoch: 1},
					Recipients: recips,
				}},
			}
		}

		pres := &zeroAllocPresenceStub{routes: makeRoutes(9)}
		rt := NewRuntime(RuntimeOptions{
			LocalNodeID:       1,
			Presence:          pres,
			RemoteOwnerPusher: &zeroAllocRemoteCountPusher{},
			SessionWriter:     &poolContractSessionWriter{},
			Workers:           1,
			OwnerConcurrency:  1,
			RetryMaxAttempts:  1,
		})
		ctx := context.Background()
		// First plan grows ownerRoutes to 9, second plan reuses existing ownerRoutes cap for 3 routes.
		if err := rt.processPlan(ctx, makePlan(9)); err != nil {
			t.Fatalf("first processPlan: %v", err)
		}
		pres.routes = makeRoutes(3)
		if err := rt.processPlan(ctx, makePlan(3)); err != nil {
			t.Fatalf("second processPlan: %v", err)
		}

		sc := rt.borrowPlanProcessScratch()
		for i, r := range sc.results[:cap(sc.results)] {
			if r.Err != nil || r.Routes != nil {
				t.Fatalf("stale results[%d] after multi-owner reuse: %+v", i, r)
			}
		}
		for i, r := range sc.presenceRoutes[:cap(sc.presenceRoutes)] {
			if r != (onlinedelivery.Route{}) {
				t.Fatalf("stale presenceRoutes[%d] after multi-owner reuse: %+v", i, r)
			}
		}
		for i, r := range sc.ownerRoutes[:cap(sc.ownerRoutes)] {
			if r != (onlinedelivery.Route{}) {
				t.Fatalf("stale ownerRoutes[%d] after multi-owner reuse: %+v", i, r)
			}
		}
		for i, b := range sc.owners[:cap(sc.owners)] {
			if b != (ownerRouteBucket{}) {
				t.Fatalf("stale owners[%d] after multi-owner reuse: %+v", i, b)
			}
		}
		for i, u := range sc.offlineUIDs[:cap(sc.offlineUIDs)] {
			if u != "" {
				t.Fatalf("stale offlineUIDs[%d] after multi-owner reuse: %q", i, u)
			}
		}
		rt.releasePlanProcessScratch(sc)

		// Verify a panicking presence resolver never pushes a dirty scratch back.
		panicRT := NewRuntime(RuntimeOptions{
			LocalNodeID: 1,
			Presence:    panicAfterWritePresenceStub{},
		})
		warmed := panicRT.borrowPlanProcessScratch()
		warmed.results = make([]TargetPresenceResult, 0, 8)
		warmed.presenceRoutes = make([]onlinedelivery.Route, 0, 8)
		panicRT.releasePlanProcessScratch(warmed)

		panicRT.runPlan(ctx, makePlan(1))
		afterPanic := panicRT.borrowPlanProcessScratch()
		for i, r := range afterPanic.presenceRoutes[:cap(afterPanic.presenceRoutes)] {
			if r != (onlinedelivery.Route{}) {
				t.Fatalf("dirty presenceRoutes[%d] leaked into freelist after panic: %+v", i, r)
			}
		}
		for i, r := range afterPanic.results[:cap(afterPanic.results)] {
			if r.Routes != nil || r.Err != nil {
				t.Fatalf("dirty results[%d] leaked into freelist after panic: %+v", i, r)
			}
		}
		panicRT.releasePlanProcessScratch(afterPanic)
	})

	t.Run("oversized_drop_and_concurrent_race_safety", func(t *testing.T) {
		rt := NewRuntime(RuntimeOptions{LocalNodeID: 1})
		big := rt.borrowPlanProcessScratch()
		oversizedResults := make([]TargetPresenceResult, maxPooledPlanResults+16)
		oversizedResults[0] = TargetPresenceResult{Routes: []onlinedelivery.Route{{UID: "dropped"}}}
		oversizedRoutes := make([]onlinedelivery.Route, maxPooledPlanRoutes+16)
		oversizedRoutes[0] = onlinedelivery.Route{UID: "dropped"}
		big.results = oversizedResults
		big.presenceRoutes = oversizedRoutes
		rt.releasePlanProcessScratch(big)

		if oversizedResults[0].Routes == nil || oversizedRoutes[0].UID != "dropped" {
			t.Fatalf("oversized slices were unnecessarily zeroed before dropping to nil")
		}

		next := rt.borrowPlanProcessScratch()
		if cap(next.results) > maxPooledPlanResults || cap(next.presenceRoutes) > maxPooledPlanRoutes {
			t.Fatalf("oversized planProcessScratch slices retained: results=%d routes=%d", cap(next.results), cap(next.presenceRoutes))
		}
		rt.releasePlanProcessScratch(next)

		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 40; i++ {
					s := rt.borrowPlanProcessScratch()
					rt.releasePlanProcessScratch(s)
				}
			}()
		}
		wg.Wait()
	})
}
