package delivery

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/contracts/authority"
	channelappendcontract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	"github.com/stretchr/testify/require"
)

type zeroAllocPresenceStub struct {
	routes []onlinedelivery.Route
}

func (p *zeroAllocPresenceStub) EndpointsByTargets(_ context.Context, groups []onlinedelivery.RecipientTargetBatch) []TargetPresenceResult {
	out := make([]TargetPresenceResult, len(groups))
	for i := range groups {
		out[i] = TargetPresenceResult{Routes: p.routes}
	}
	return out
}

func (p *zeroAllocPresenceStub) EndpointsByTargetsInto(
	_ context.Context,
	groups []onlinedelivery.RecipientTargetBatch,
	resultsDst []TargetPresenceResult,
	routesDst []onlinedelivery.Route,
) ([]TargetPresenceResult, []onlinedelivery.Route) {
	resultsDst = resultsDst[:0]
	routesDst = routesDst[:0]
	for range groups {
		start := len(routesDst)
		routesDst = append(routesDst, p.routes...)
		resultsDst = append(resultsDst, TargetPresenceResult{Routes: routesDst[start:len(routesDst)]})
	}
	return resultsDst, routesDst
}

type zeroAllocRemoteCountPusher struct {
	mu      sync.Mutex
	failFor map[uint64]error
	calls   atomic.Int64
	seen    sync.Map
}

func (p *zeroAllocRemoteCountPusher) PushOwner(_ context.Context, push onlinedelivery.OwnerPush) (onlinedelivery.OwnerPushResult, error) {
	p.calls.Add(1)
	if p.failFor != nil {
		p.mu.Lock()
		err := p.failFor[push.OwnerNodeID]
		p.mu.Unlock()
		if err != nil {
			return onlinedelivery.OwnerPushResult{}, err
		}
	}
	return onlinedelivery.OwnerPushResult{Accepted: push.Routes}, nil
}

func (p *zeroAllocRemoteCountPusher) PushOwnerCounts(_ context.Context, push onlinedelivery.OwnerPush) (OwnerPushCountResult, error) {
	p.calls.Add(1)
	if p.failFor != nil {
		p.mu.Lock()
		err := p.failFor[push.OwnerNodeID]
		p.mu.Unlock()
		if err != nil {
			return OwnerPushCountResult{}, err
		}
	}
	return OwnerPushCountResult{Accepted: len(push.Routes)}, nil
}

// TestMultiOwnerZeroAllocDispatchOptContract defines all failure modes for
// eliminating closure, stack-escape, and owner-slice allocations in
// Runtime.processPlan / runMultiOwnerBatches before implementation:
//  1. Steady-state 3-owner dispatch via runMultiOwnerBatches allocates 0
//     objects/op (excluding downstream remote/local adapters, guarded under -race).
//  2. Deterministic failure attribution preserves the lowest-index failing owner
//     when multiple parallel owners fail simultaneously.
//  3. Owner counts exceeding inlineOwnerBuckets (12 distinct owners) overflow
//     cleanly without corrupting or retaining pooled failure arrays.
//  4. Returning a dispatch object to boundedRunDispatchPool clears all plan,
//     resolved, owners, routeBacking, ctx, and failure references.
//  5. Calling runMultiOwnerBatches before Start (ownerPushHelpers == nil) and
//     under high concurrency with -race completes all owners accurately.
func TestMultiOwnerZeroAllocDispatchOptContract(t *testing.T) {
	makeRoutes := func(ownerCount int) []onlinedelivery.Route {
		routes := make([]onlinedelivery.Route, ownerCount)
		for i := 0; i < ownerCount; i++ {
			routes[i] = onlinedelivery.Route{
				UID:         fmt.Sprintf("u-%d", i+1),
				OwnerNodeID: uint64(i + 2), // all remote owners (local=1)
				OwnerBootID: 1,
				OwnerSeq:    1,
				SessionID:   uint64(100 + i),
				DeviceID:    "dev-1",
			}
		}
		return routes
	}

	makePlan := func(ownerCount int) onlinedelivery.RecipientDeliveryPlan {
		recipients := make([]channelappendcontract.Recipient, ownerCount)
		for i := 0; i < ownerCount; i++ {
			recipients[i] = channelappendcontract.Recipient{UID: fmt.Sprintf("u-%d", i+1)}
		}
		return onlinedelivery.RecipientDeliveryPlan{
			Mode: onlinedelivery.ModeDurable,
			Event: channelappendcontract.CommittedEnvelope{
				ChannelID:   "multi-owner-zero-alloc",
				ChannelType: 2,
				MessageID:   777,
				MessageSeq:  42,
				FromUID:     "sender",
				ClientMsgNo: "cmn-777",
				Payload:     []byte("payload"),
			},
			Targets: []onlinedelivery.RecipientTargetBatch{{
				Target:     authority.Target{HashSlot: 1, SlotID: 1, LeaderNodeID: 1, LeaderTerm: 1, ConfigEpoch: 1, RouteRevision: 1, AuthorityEpoch: 1},
				Recipients: recipients,
			}},
		}
	}

	t.Run("steady_state_multi_owner_dispatch_zero_allocs", func(t *testing.T) {
		routes := makeRoutes(3)
		plan := makePlan(3)
		pusher := &zeroAllocRemoteCountPusher{}
		pres := &zeroAllocPresenceStub{routes: routes}
		rt := NewRuntime(RuntimeOptions{
			LocalNodeID:       1,
			Presence:          pres,
			RemoteOwnerPusher: pusher,
			SessionWriter:     &poolContractSessionWriter{},
			Workers:           2,
			OwnerConcurrency:  4,
			RetryMaxAttempts:  1,
		})
		require.NoError(t, rt.Start(context.Background()))
		defer func() { require.NoError(t, rt.Stop(context.Background())) }()

		ctx := context.Background()
		// Warm up helper pool, scratch pools, and dispatch pool.
		for i := 0; i < 8; i++ {
			require.NoError(t, rt.processPlan(ctx, plan))
		}
		if !raceEnabled {
			allocs := testing.AllocsPerRun(200, func() {
				if err := rt.processPlan(ctx, plan); err != nil {
					t.Fatalf("processPlan error: %v", err)
				}
			})
			require.LessOrEqual(t, allocs, 0.0,
				"steady-state 3-owner processPlan/runMultiOwnerBatches must allocate 0 objects, got %.2f", allocs)
		}
	})

	t.Run("preserves_lowest_index_failure_and_handles_overflow_owners", func(t *testing.T) {
		errOwner4 := errors.New("owner-4-failed")
		errOwner9 := errors.New("owner-9-failed")
		routes := makeRoutes(12) // exceeds inlineOwnerBuckets (8)
		plan := makePlan(12)
		pusher := &zeroAllocRemoteCountPusher{
			failFor: map[uint64]error{
				4: errOwner4,
				9: errOwner9,
			},
		}
		pres := &zeroAllocPresenceStub{routes: routes}
		rt := NewRuntime(RuntimeOptions{
			LocalNodeID:       1,
			Presence:          pres,
			RemoteOwnerPusher: pusher,
			SessionWriter:     &poolContractSessionWriter{},
			Workers:           2,
			OwnerConcurrency:  4,
			RetryMaxAttempts:  1,
		})
		require.NoError(t, rt.Start(context.Background()))
		defer func() { require.NoError(t, rt.Stop(context.Background())) }()

		err := rt.processPlan(context.Background(), plan)
		require.Error(t, err)
		require.ErrorIs(t, err, errOwner4, "firstErr must deterministically report lowest-index failing owner (4 before 9)")
		sample := failureSampleFromError(err, plan)
		require.Equal(t, uint64(4), sample.OwnerNodeID)
		require.Equal(t, "u-3", sample.RecipientUID)

		// Subsequent clean plan must NOT see any stale failure from previous run.
		pusher.mu.Lock()
		pusher.failFor = nil
		pusher.mu.Unlock()
		require.NoError(t, rt.processPlan(context.Background(), plan))
	})

	t.Run("unstarted_fallback_and_concurrent_race_safety", func(t *testing.T) {
		routes := makeRoutes(3)
		plan := makePlan(3)
		pusher := &zeroAllocRemoteCountPusher{}
		pres := &zeroAllocPresenceStub{routes: routes}
		rt := NewRuntime(RuntimeOptions{
			LocalNodeID:       1,
			Presence:          pres,
			RemoteOwnerPusher: pusher,
			SessionWriter:     &poolContractSessionWriter{},
			Workers:           2,
			OwnerConcurrency:  4,
			RetryMaxAttempts:  1,
		})
		// Before Start, ownerPushHelpers is nil; runMultiOwnerBatches must still work.
		require.NoError(t, rt.processPlan(context.Background(), plan))
		require.Equal(t, int64(3), pusher.calls.Load())

		// Concurrent execution after Start under -race.
		require.NoError(t, rt.Start(context.Background()))
		defer func() { require.NoError(t, rt.Stop(context.Background())) }()
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 20; i++ {
					require.NoError(t, rt.processPlan(context.Background(), plan))
				}
			}()
		}
		wg.Wait()
		require.Equal(t, int64(3+8*20*3), pusher.calls.Load())

		// Verify pooled dispatch structs retain no stale references after return.
		if d, ok := boundedRunDispatchPool.Get().(*boundedRunDispatch); ok && d != nil {
			require.Nil(t, d.rt)
			require.Nil(t, d.ctx)
			require.Nil(t, d.resolved)
			require.Nil(t, d.owners)
			require.Nil(t, d.routeBacking)
			require.Nil(t, d.ownerFailures)
			require.Nil(t, d.run)
			boundedRunDispatchPool.Put(d)
		}
		_ = time.Second
	})
}
