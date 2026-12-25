package cluster

import (
	"errors"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/routing"
)

var nodeSingleRouteAuthoritySink RouteAuthority

// TestNodeRouteAuthoritySingleZeroAllocOptContract verifies the Round 25
// single-key Node.RouteAuthority contract:
//  1. RouteAuthority(key) returns identical authority fields and local
//     AuthorityEpoch to RouteKey(key) / RouteAuthorities([]string{key})[0]
//     with 0 heap allocations per call (no Peers slice clone or result slice).
//  2. RouteAuthority fails closed across all lifecycle and incomplete-route
//     states (ErrNotStarted, ErrRouteNotReady, ErrNoSlotLeader, ErrMaintenance,
//     ErrStopping).
func TestNodeRouteAuthoritySingleZeroAllocOptContract(t *testing.T) {
	t.Run("fail_closed_lifecycle_and_missing_leader", func(t *testing.T) {
		node := &Node{
			cfg:                  Config{NodeID: 1},
			router:               routing.NewRouter(),
			routeAuthorityEpochs: make(map[uint16]uint64),
		}
		if _, err := node.RouteAuthority("u1"); !errors.Is(err, ErrNotStarted) {
			t.Fatalf("RouteAuthority(before Start) error = %v, want ErrNotStarted", err)
		}
		node.started.Store(true)
		if _, err := node.RouteAuthority("u1"); !errors.Is(err, ErrRouteNotReady) {
			t.Fatalf("RouteAuthority(without table) error = %v, want ErrRouteNotReady", err)
		}
		if err := node.updateRouteAuthorityTable(func() error {
			return node.router.UpdateControlSnapshot(nodeControlSnapshot())
		}); err != nil {
			t.Fatalf("UpdateControlSnapshot() error = %v", err)
		}
		if _, err := node.RouteAuthority("u1"); !errors.Is(err, ErrNoSlotLeader) {
			t.Fatalf("RouteAuthority(without observed leader) error = %v, want ErrNoSlotLeader", err)
		}
		node.maintenance.Store(true)
		if _, err := node.RouteAuthority("u1"); !errors.Is(err, ErrMaintenance) {
			t.Fatalf("RouteAuthority(during maintenance) error = %v, want ErrMaintenance", err)
		}
		node.stopping.Store(true)
		if _, err := node.RouteAuthority("u1"); !errors.Is(err, ErrStopping) {
			t.Fatalf("RouteAuthority(during Stop) error = %v, want ErrStopping", err)
		}
	})

	t.Run("zero_alloc_and_exact_field_parity_with_route_key", func(t *testing.T) {
		node := &Node{
			cfg:                  Config{NodeID: 1},
			router:               routing.NewRouter(),
			routeAuthorityEpochs: map[uint16]uint64{0: 7, 1: 11},
		}
		if err := node.updateRouteAuthorityTable(func() error {
			if err := node.router.UpdateControlSnapshot(routeAuthoritySnapshot(10)); err != nil {
				return err
			}
			node.router.UpdateSlotLeaders([]routing.SlotStatus{{SlotID: 1, Leader: 2, LeaderTerm: 9}})
			return nil
		}); err != nil {
			t.Fatalf("updateRouteAuthorityTable() error = %v", err)
		}
		node.started.Store(true)

		const key = "presence-hot-uid-0042"
		wantRoute, err := node.RouteKey(key)
		if err != nil {
			t.Fatalf("RouteKey() error = %v", err)
		}
		got, err := node.RouteAuthority(key)
		if err != nil {
			t.Fatalf("RouteAuthority() error = %v", err)
		}
		if got.HashSlot != wantRoute.HashSlot ||
			got.SlotID != wantRoute.SlotID ||
			got.LeaderNodeID != wantRoute.Leader ||
			got.LeaderTerm != wantRoute.LeaderTerm ||
			got.ConfigEpoch != wantRoute.ConfigEpoch ||
			got.RouteRevision != wantRoute.Revision ||
			got.AuthorityEpoch != wantRoute.AuthorityEpoch {
			t.Fatalf("RouteAuthority() = %+v, does not match RouteKey() = %+v", got, wantRoute)
		}

		allocs := testing.AllocsPerRun(100, func() {
			var rErr error
			nodeSingleRouteAuthoritySink, rErr = node.RouteAuthority(key)
			if rErr != nil {
				t.Fatalf("RouteAuthority() error = %v", rErr)
			}
		})
		if allocs != 0 {
			t.Fatalf("Node.RouteAuthority() allocations = %.2f, want 0", allocs)
		}
	})
}
