package cluster

import (
	"errors"
	"sync/atomic"
	"testing"

	authoritypresence "github.com/WuKongIM/WuKongIM/internal/runtime/presence"
	pkgcluster "github.com/WuKongIM/WuKongIM/pkg/cluster"
	"github.com/stretchr/testify/require"
)

type singleAuthorityPresenceNode struct {
	*fakePresenceCluster
	routeAuthorityCalls atomic.Int32
	routeKeyCalls       atomic.Int32
	authority           pkgcluster.RouteAuthority
	err                 error
}

func (n *singleAuthorityPresenceNode) RouteKey(uid string) (pkgcluster.Route, error) {
	n.routeKeyCalls.Add(1)
	return n.fakePresenceCluster.RouteKey(uid)
}

func (n *singleAuthorityPresenceNode) RouteAuthority(string) (pkgcluster.RouteAuthority, error) {
	n.routeAuthorityCalls.Add(1)
	if n.err != nil {
		return pkgcluster.RouteAuthority{}, n.err
	}
	return n.authority, nil
}

// TestPresenceResolveRouteTargetZeroAllocOptContract verifies that
// PresenceAuthorityClient.ResolveRouteTarget prefers single-key RouteAuthority
// over RouteKey to avoid per-call Peers slice allocations while preserving
// zero-leader fail-closed semantics, error mapping, and RouteKey fallback.
func TestPresenceResolveRouteTargetZeroAllocOptContract(t *testing.T) {
	t.Run("prefers_route_authority_with_zero_allocs", func(t *testing.T) {
		node := &singleAuthorityPresenceNode{
			fakePresenceCluster: &fakePresenceCluster{nodeID: 1},
			authority: pkgcluster.RouteAuthority{
				HashSlot:       42,
				SlotID:         3,
				LeaderNodeID:   2,
				LeaderTerm:     11,
				ConfigEpoch:    5,
				RouteRevision:  17,
				AuthorityEpoch: 29,
			},
		}
		client := NewPresenceAuthorityClient(node, nil)

		target, err := client.ResolveRouteTarget("uid-42")
		require.NoError(t, err)
		require.Equal(t, int32(1), node.routeAuthorityCalls.Load(), "ResolveRouteTarget must prefer RouteAuthority")
		require.Equal(t, int32(0), node.routeKeyCalls.Load(), "ResolveRouteTarget must not call RouteKey when RouteAuthority is supported")
		require.Equal(t, uint16(42), target.HashSlot)
		require.Equal(t, uint32(3), target.SlotID)
		require.Equal(t, uint64(2), target.LeaderNodeID)
		require.Equal(t, uint64(11), target.LeaderTerm)
		require.Equal(t, uint64(5), target.ConfigEpoch)
		require.Equal(t, uint64(17), target.RouteRevision)
		require.Equal(t, uint64(29), target.AuthorityEpoch)

		allocs := testing.AllocsPerRun(100, func() {
			got, rErr := client.ResolveRouteTarget("uid-42")
			if rErr != nil || got.LeaderNodeID != 2 {
				t.Fatalf("ResolveRouteTarget: got=%+v err=%v", got, rErr)
			}
		})
		require.Equal(t, 0.0, allocs, "warm ResolveRouteTarget must allocate 0 objects")
	})

	t.Run("zero_leader_and_route_errors_fail_closed", func(t *testing.T) {
		zeroLeaderNode := &singleAuthorityPresenceNode{
			fakePresenceCluster: &fakePresenceCluster{nodeID: 1},
			authority: pkgcluster.RouteAuthority{
				HashSlot:     7,
				SlotID:       1,
				LeaderNodeID: 0,
			},
		}
		client := NewPresenceAuthorityClient(zeroLeaderNode, nil)
		_, err := client.ResolveRouteTarget("uid-zero")
		require.ErrorIs(t, err, authoritypresence.ErrRouteNotReady)

		errNode := &singleAuthorityPresenceNode{
			fakePresenceCluster: &fakePresenceCluster{nodeID: 1},
			err:                 pkgcluster.ErrNoSlotLeader,
		}
		errClient := NewPresenceAuthorityClient(errNode, nil)
		_, err = errClient.ResolveRouteTarget("uid-noleader")
		require.ErrorIs(t, err, authoritypresence.ErrRouteNotReady)
		require.True(t, errors.Is(err, authoritypresence.ErrRouteNotReady))
	})

	t.Run("legacy_route_key_fallback_remains_supported", func(t *testing.T) {
		legacy := &fakePresenceCluster{
			nodeID: 1,
			route: pkgcluster.Route{
				HashSlot:       9,
				SlotID:         2,
				Leader:         1,
				LeaderTerm:     4,
				ConfigEpoch:    2,
				Revision:       8,
				AuthorityEpoch: 13,
				Peers:          []uint64{1, 2, 3},
			},
		}
		client := NewPresenceAuthorityClient(legacy, nil)
		got, err := client.ResolveRouteTarget("uid-legacy")
		require.NoError(t, err)
		require.Equal(t, uint16(9), got.HashSlot)
		require.Equal(t, uint32(2), got.SlotID)
		require.Equal(t, uint64(1), got.LeaderNodeID)
		require.Equal(t, uint64(13), got.AuthorityEpoch)
	})
}
