package cluster

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"

	authoritypresence "github.com/WuKongIM/WuKongIM/internal/runtime/presence"
	pkgcluster "github.com/WuKongIM/WuKongIM/pkg/cluster"
	"github.com/stretchr/testify/require"
)

type authorityIntoPresenceNode struct {
	*fakePresenceCluster
	routeAuthoritiesCalls atomic.Int32
	routeKeysPartialCalls atomic.Int32
	results               []pkgcluster.RouteAuthorityResult
	batchErr              error
}

func (n *authorityIntoPresenceNode) RouteKeysPartial(uids []string) ([]pkgcluster.RouteKeyResult, error) {
	n.routeKeysPartialCalls.Add(1)
	return n.fakePresenceCluster.RouteKeysPartial(uids)
}

func (n *authorityIntoPresenceNode) RouteAuthoritiesPartialInto(uids []string, dst []pkgcluster.RouteAuthorityResult) ([]pkgcluster.RouteAuthorityResult, error) {
	n.routeAuthoritiesCalls.Add(1)
	if n.batchErr != nil {
		return nil, n.batchErr
	}
	if len(n.results) > 0 {
		out := dst[:0]
		if cap(out) < len(n.results) {
			out = make([]pkgcluster.RouteAuthorityResult, len(n.results))
		} else {
			out = out[:len(n.results)]
		}
		copy(out, n.results)
		return out, nil
	}
	out := dst[:0]
	if cap(out) < len(uids) {
		out = make([]pkgcluster.RouteAuthorityResult, len(uids))
	} else {
		out = out[:len(uids)]
	}
	for i := range uids {
		out[i] = pkgcluster.RouteAuthorityResult{
			Authority: pkgcluster.RouteAuthority{
				HashSlot:       uint16(i % 256),
				SlotID:         uint32(1 + (i % 4)),
				LeaderNodeID:   uint64(1 + (i % 3)),
				LeaderTerm:     7,
				ConfigEpoch:    3,
				RouteRevision:  11,
				AuthorityEpoch: 19,
			},
		}
	}
	return out, nil
}

// TestPresenceRouteAuthorityIntoOptContract verifies that
// PresenceAuthorityClient.ResolveRouteTargets prefers
// RouteAuthoritiesPartialInto when available, avoiding RouteKeysPartial
// placement clones while preserving exact alignment, errors, AuthorityEpoch,
// and legacy RouteKeysPartial fallback.
func TestPresenceRouteAuthorityIntoOptContract(t *testing.T) {
	t.Run("prefers_route_authorities_partial_into_with_exact_semantics", func(t *testing.T) {
		itemErr := errors.New("slot missing")
		node := &authorityIntoPresenceNode{
			fakePresenceCluster: &fakePresenceCluster{nodeID: 1},
			results: []pkgcluster.RouteAuthorityResult{
				{
					Authority: pkgcluster.RouteAuthority{
						HashSlot:       5,
						SlotID:         2,
						LeaderNodeID:   3,
						LeaderTerm:     9,
						ConfigEpoch:    4,
						RouteRevision:  12,
						AuthorityEpoch: 21,
					},
				},
				{Err: itemErr},
				{
					Authority: pkgcluster.RouteAuthority{
						HashSlot:     6,
						SlotID:       2,
						LeaderNodeID: 0, // leader unknown -> ErrRouteNotReady
					},
				},
			},
		}
		client := NewPresenceAuthorityClient(node, nil)
		got := client.ResolveRouteTargets(context.Background(), []string{"u1", "u2", "u3"})

		require.Equal(t, int32(1), node.routeAuthoritiesCalls.Load(), "must call RouteAuthoritiesPartialInto")
		require.Equal(t, int32(0), node.routeKeysPartialCalls.Load(), "must not call RouteKeysPartial when RouteAuthoritiesPartialInto is available")
		require.Len(t, got, 3)

		require.NoError(t, got[0].Err)
		require.Equal(t, uint16(5), got[0].Target.HashSlot)
		require.Equal(t, uint32(2), got[0].Target.SlotID)
		require.Equal(t, uint64(3), got[0].Target.LeaderNodeID)
		require.Equal(t, uint64(9), got[0].Target.LeaderTerm)
		require.Equal(t, uint64(4), got[0].Target.ConfigEpoch)
		require.Equal(t, uint64(12), got[0].Target.RouteRevision)
		require.Equal(t, uint64(21), got[0].Target.AuthorityEpoch)

		require.ErrorIs(t, got[1].Err, itemErr)
		require.ErrorIs(t, got[2].Err, authoritypresence.ErrRouteNotReady)
	})

	t.Run("batch_error_and_canceled_context", func(t *testing.T) {
		node := &authorityIntoPresenceNode{
			fakePresenceCluster: &fakePresenceCluster{nodeID: 1},
			batchErr:            pkgcluster.ErrRouteNotReady,
		}
		client := NewPresenceAuthorityClient(node, nil)
		got := client.ResolveRouteTargets(context.Background(), []string{"u1", "u2"})
		require.Len(t, got, 2)
		require.ErrorIs(t, got[0].Err, authoritypresence.ErrRouteNotReady)
		require.ErrorIs(t, got[1].Err, authoritypresence.ErrRouteNotReady)

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		gotCanceled := client.ResolveRouteTargets(ctx, []string{"u1"})
		require.Len(t, gotCanceled, 1)
		require.ErrorIs(t, gotCanceled[0].Err, context.Canceled)
	})

	t.Run("steady_state_small_and_large_allocs", func(t *testing.T) {
		node := &authorityIntoPresenceNode{
			fakePresenceCluster: &fakePresenceCluster{nodeID: 1},
		}
		client := NewPresenceAuthorityClient(node, nil)
		smallUIDs := []string{"u1", "u2", "u3", "u4"}
		largeUIDs := make([]string, 64)
		for i := range largeUIDs {
			largeUIDs[i] = fmt.Sprintf("uid-%03d", i)
		}
		// Warm pool.
		_ = client.ResolveRouteTargets(context.Background(), smallUIDs)
		_ = client.ResolveRouteTargets(context.Background(), largeUIDs)

		// Only the returned []presence.RouteTargetResult slice (1 alloc) should allocate.
		allocsSmall := testing.AllocsPerRun(100, func() {
			res := client.ResolveRouteTargets(context.Background(), smallUIDs)
			if len(res) != len(smallUIDs) || res[0].Err != nil {
				t.Fatalf("unexpected small result: %+v", res)
			}
		})
		require.LessOrEqual(t, allocsSmall, 1.0, "small ResolveRouteTargets should use stack auth scratch (1 alloc for return slice)")

		allocsLarge := testing.AllocsPerRun(100, func() {
			res := client.ResolveRouteTargets(context.Background(), largeUIDs)
			if len(res) != len(largeUIDs) || res[0].Err != nil {
				t.Fatalf("unexpected large result: %+v", res)
			}
		})
		require.LessOrEqual(t, allocsLarge, 1.0, "large ResolveRouteTargets should reuse pooled auth scratch (1 alloc for return slice)")
	})
}
