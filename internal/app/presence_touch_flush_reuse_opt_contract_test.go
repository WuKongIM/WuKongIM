package app

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/runtime/online"
	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	"github.com/stretchr/testify/require"
)

type flushReuseTestLocal struct {
	batch    []online.OwnerRoute
	requeued []online.OwnerRoute
}

func (l *flushReuseTestLocal) DrainTouched(limit int) []online.OwnerRoute {
	if len(l.batch) == 0 {
		return nil
	}
	n := min(limit, len(l.batch))
	out := l.batch[:n]
	l.batch = l.batch[n:]
	return out
}

func (l *flushReuseTestLocal) RequeueTouched(routes []online.OwnerRoute) {
	l.requeued = append(l.requeued, routes...)
}

type flushReuseTestAuthority struct {
	intoCalls      int
	legacyCalls    int
	failHashSlot   uint16
	touchedBatches int
	touchedRoutes  int
}

func (a *flushReuseTestAuthority) ResolveRouteTargets(_ context.Context, uids []string) []presence.RouteTargetResult {
	a.legacyCalls++
	return a.ResolveRouteTargetsInto(context.Background(), uids, nil)
}

func (a *flushReuseTestAuthority) ResolveRouteTargetsInto(_ context.Context, uids []string, dst []presence.RouteTargetResult) []presence.RouteTargetResult {
	a.intoCalls++
	var out []presence.RouteTargetResult
	if cap(dst) >= len(uids) {
		out = dst[:len(uids)]
		clear(out)
	} else {
		out = make([]presence.RouteTargetResult, len(uids))
	}
	for i := range uids {
		hs := uint16(i % 4)
		out[i] = presence.RouteTargetResult{
			Target: presence.RouteTarget{HashSlot: hs, SlotID: uint32(hs + 1), LeaderNodeID: 1, AuthorityEpoch: 1, RouteRevision: 1},
		}
	}
	return out
}

func (a *flushReuseTestAuthority) TouchRoutesTo(_ context.Context, target presence.RouteTarget, routes []presence.Route) error {
	a.touchedBatches++
	if a.failHashSlot != 0 && target.HashSlot == a.failHashSlot {
		return errors.New("touch failed")
	}
	a.touchedRoutes += len(routes)
	return nil
}

// TestPresenceTouchFlushReuseOptContract defines all failure modes for Target 4:
//  1. flushOnce prefers ResolveRouteTargetsInto and reuses flushUIDs,
//     flushResolveResults, flushRouteBacking, and flushOwnerBacking across ticks.
//  2. All scratch slices are cleared to len 0 (with zero retained string/UID
//     references in their backing arrays) immediately after flushOnce returns.
//  3. Failed TouchRoutesTo still requeues exact ownerRoutes without corruption
//     from scratch clearing.
//  4. Oversized scratch slices (> maxPresenceTouchFlushScratchCap) are dropped.
func TestPresenceTouchFlushReuseOptContract(t *testing.T) {
	const nRoutes = 24
	seed := make([]online.OwnerRoute, nRoutes)
	for i := range seed {
		seed[i] = online.OwnerRoute{
			UID:         fmt.Sprintf("u-%02d", i),
			OwnerNodeID: 1,
			SessionID:   uint64(i + 1),
			DeviceID:    "dev-1",
		}
	}
	local := &flushReuseTestLocal{}
	auth := &flushReuseTestAuthority{}
	w := newPresenceTouchWorker(presenceTouchWorkerOptions{
		NodeID:            1,
		Local:             local,
		Authority:         auth,
		BatchSize:         64,
		MaxRoutesPerFlush: 64,
	})

	local.batch = seed
	w.flushOnce(context.Background(), time.Now())
	require.Equal(t, 1, auth.intoCalls, "flushOnce must use ResolveRouteTargetsInto")
	require.Equal(t, 0, auth.legacyCalls, "flushOnce must not fall back to ResolveRouteTargets")
	require.Equal(t, nRoutes, auth.touchedRoutes)
	require.Empty(t, local.requeued)

	// Backing arrays must be retained and cleared.
	require.GreaterOrEqual(t, cap(w.flushUIDs), nRoutes)
	require.GreaterOrEqual(t, cap(w.flushResolveResults), nRoutes)
	require.GreaterOrEqual(t, cap(w.flushRouteBacking), nRoutes)
	require.GreaterOrEqual(t, cap(w.flushOwnerBacking), nRoutes)
	require.Len(t, w.flushUIDs, 0)
	require.Len(t, w.flushRouteBacking, 0)
	require.Empty(t, w.flushUIDs[:cap(w.flushUIDs)][0], "flushUIDs backing must be cleared")
	require.Empty(t, w.flushRouteBacking[:cap(w.flushRouteBacking)][0].UID, "flushRouteBacking must be cleared")
	require.Empty(t, w.flushOwnerBacking[:cap(w.flushOwnerBacking)][0].UID, "flushOwnerBacking must be cleared")

	// Steady-state second flush must reuse backing slices without reallocating them.
	uidPtr := &w.flushUIDs[:cap(w.flushUIDs)][0]
	resPtr := &w.flushResolveResults[:cap(w.flushResolveResults)][0]
	routePtr := &w.flushRouteBacking[:cap(w.flushRouteBacking)][0]
	ownerPtr := &w.flushOwnerBacking[:cap(w.flushOwnerBacking)][0]

	local.batch = seed
	w.flushOnce(context.Background(), time.Now())
	require.Equal(t, uidPtr, &w.flushUIDs[:cap(w.flushUIDs)][0], "flushUIDs reallocated")
	require.Equal(t, resPtr, &w.flushResolveResults[:cap(w.flushResolveResults)][0], "flushResolveResults reallocated")
	require.Equal(t, routePtr, &w.flushRouteBacking[:cap(w.flushRouteBacking)][0], "flushRouteBacking reallocated")
	require.Equal(t, ownerPtr, &w.flushOwnerBacking[:cap(w.flushOwnerBacking)][0], "flushOwnerBacking reallocated")

	// Partial TouchRoutesTo failure must requeue exact routes cleanly despite scratch clearing.
	auth.failHashSlot = 2
	local.batch = seed
	w.flushOnce(context.Background(), time.Now())
	require.Len(t, local.requeued, nRoutes/4)
	for _, rq := range local.requeued {
		require.NotEmpty(t, rq.UID, "requeued OwnerRoute must retain UID after scratch clear")
	}

	// Oversized scratch (> maxPresenceTouchFlushScratchCap) must be dropped on clear.
	w.flushRouteBacking = make([]presence.Route, 0, maxPresenceTouchFlushScratchCap+64)
	w.flushOwnerBacking = make([]online.OwnerRoute, 0, maxPresenceTouchFlushScratchCap+64)
	w.clearFlushScratch()
	require.Nil(t, w.flushRouteBacking)
	require.Nil(t, w.flushOwnerBacking)
}
