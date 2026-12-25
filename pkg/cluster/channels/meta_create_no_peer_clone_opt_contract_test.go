package channels

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/control"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/routing"
)

type countingPeerlessBatchRouter struct {
	*routing.Router
	fullRouteKeyCalls      atomic.Int32
	fullRouteKeysCalls     atomic.Int32
	peerlessRouteKeyCalls  atomic.Int32
	peerlessRouteKeysCalls atomic.Int32
}

func (r *countingPeerlessBatchRouter) RouteKey(key string) (routing.Route, error) {
	r.fullRouteKeyCalls.Add(1)
	return r.Router.RouteKey(key)
}

func (r *countingPeerlessBatchRouter) RouteKeys(keys []string) ([]routing.Route, error) {
	r.fullRouteKeysCalls.Add(1)
	return r.Router.RouteKeys(keys)
}

func (r *countingPeerlessBatchRouter) RouteKeyWithoutPeers(key string) (routing.Route, error) {
	r.peerlessRouteKeyCalls.Add(1)
	return r.Router.RouteKeyWithoutPeers(key)
}

func (r *countingPeerlessBatchRouter) RouteKeysWithoutPeers(keys []string) ([]routing.Route, error) {
	r.peerlessRouteKeysCalls.Add(1)
	return r.Router.RouteKeysWithoutPeers(keys)
}

type peerInspectingPlacementResolver struct {
	sawEmptyPeers atomic.Bool
}

func (p *peerInspectingPlacementResolver) ResolveChannelPlacement(_ context.Context, _ ch.ChannelID) (ChannelPlacement, error) {
	return ChannelPlacement{}, errors.New("unexpected scalar placement call")
}

func (p *peerInspectingPlacementResolver) ResolveChannelPlacementBatch(_ context.Context, ids []ch.ChannelID, routes []routing.Route) ([]ChannelPlacement, error) {
	if len(ids) != len(routes) {
		return nil, ch.ErrInvalidConfig
	}
	out := make([]ChannelPlacement, len(ids))
	for i, r := range routes {
		if len(r.Peers) == 0 {
			p.sawEmptyPeers.Store(true)
			return nil, errors.New("custom placement resolver expected populated Route.Peers")
		}
		replicas := make([]ch.NodeID, len(r.Peers))
		for j, peer := range r.Peers {
			replicas[j] = ch.NodeID(peer)
		}
		out[i] = ChannelPlacement{
			Leader:   ch.NodeID(r.Leader),
			Replicas: replicas,
			MinISR:   len(replicas)/2 + 1,
		}
	}
	return out, nil
}

// TestMetaCreateNoPeerCloneOptContract verifies the Round 25 contract that:
//  1. routing.Router exposes RouteKeyWithoutPeers (0 allocs/op) and
//     RouteKeysWithoutPeers (1 result-slice alloc/op, 0 Peers slice clones)
//     preserving PreferredLeader, Revision, ConfigEpoch, Leader, and LeaderTerm.
//  2. SlotMetaSource + metaCreateBatcher automatically use peerless routing
//     when Placement is nil (DefaultReplicas) or *SlotPlacementResolver,
//     avoiding per-channel Peers slice clones on cold channel creation bursts.
//  3. Custom external ChannelPlacementBatchResolver implementations continue to
//     receive full Route.Peers slices via RouteKeys.
func TestMetaCreateNoPeerCloneOptContract(t *testing.T) {
	newReadyRouter := func(t *testing.T) *routing.Router {
		t.Helper()
		r := routing.NewRouter()
		snap := control.Snapshot{
			Revision:     15,
			ControllerID: 1,
			Nodes: []control.Node{
				{NodeID: 1, Addr: "127.0.0.1:1001", Roles: []control.Role{control.RoleData}, Status: control.NodeAlive},
				{NodeID: 2, Addr: "127.0.0.1:1002", Roles: []control.Role{control.RoleData}, Status: control.NodeAlive},
				{NodeID: 3, Addr: "127.0.0.1:1003", Roles: []control.Role{control.RoleData}, Status: control.NodeAlive},
			},
			Slots: []control.SlotAssignment{
				{SlotID: 1, ConfigEpoch: 4, PreferredLeader: 2, DesiredPeers: []uint64{1, 2, 3}},
			},
			HashSlots: control.HashSlotTable{
				Revision: 15,
				Count:    256,
				Ranges:   []control.HashSlotRange{{From: 0, To: 255, SlotID: 1}},
			},
		}
		if err := r.UpdateControlSnapshot(snap); err != nil {
			t.Fatalf("UpdateControlSnapshot: %v", err)
		}
		r.UpdateSlotLeaders([]routing.SlotStatus{{SlotID: 1, Leader: 1, LeaderTerm: 9}})
		return r
	}

	t.Run("router_without_peers_allocation_budget_and_field_parity", func(t *testing.T) {
		r := newReadyRouter(t)
		full, err := r.RouteKey("cold-ch-1")
		if err != nil {
			t.Fatalf("RouteKey: %v", err)
		}
		lite, err := r.RouteKeyWithoutPeers("cold-ch-1")
		if err != nil {
			t.Fatalf("RouteKeyWithoutPeers: %v", err)
		}
		if lite.HashSlot != full.HashSlot || lite.SlotID != full.SlotID || lite.Leader != full.Leader ||
			lite.LeaderTerm != full.LeaderTerm || lite.ConfigEpoch != full.ConfigEpoch ||
			lite.PreferredLeader != full.PreferredLeader || lite.Revision != full.Revision || lite.Peers != nil {
			t.Fatalf("RouteKeyWithoutPeers = %+v, want scalar parity with %+v and nil Peers", lite, full)
		}

		allocsSingle := testing.AllocsPerRun(100, func() {
			got, rErr := r.RouteKeyWithoutPeers("cold-ch-1")
			if rErr != nil || got.PreferredLeader != 2 {
				t.Fatalf("RouteKeyWithoutPeers: %+v %v", got, rErr)
			}
		})
		if allocsSingle != 0 {
			t.Fatalf("RouteKeyWithoutPeers allocs = %.2f, want 0", allocsSingle)
		}

		keys := make([]string, 32)
		for i := range keys {
			keys[i] = fmt.Sprintf("cold-ch-%d", i)
		}
		allocsBatch := testing.AllocsPerRun(100, func() {
			got, rErr := r.RouteKeysWithoutPeers(keys)
			if rErr != nil || len(got) != len(keys) {
				t.Fatalf("RouteKeysWithoutPeers: len=%d err=%v", len(got), rErr)
			}
		})
		if allocsBatch > 1 {
			t.Fatalf("RouteKeysWithoutPeers(32 keys) allocs = %.2f, want <= 1 (single result slice, zero peer clones)", allocsBatch)
		}
	})

	t.Run("slot_meta_source_with_slot_placement_resolver_skips_peer_clones", func(t *testing.T) {
		baseRouter := newReadyRouter(t)
		router := &countingPeerlessBatchRouter{Router: baseRouter}
		store := newDelayedRuntimeMetaBatchStore(0)
		placement := NewSlotPlacementResolver(baseRouter, fakeDataNodeProvider{
			revision: 15,
			nodes:    []uint64{1, 2, 3},
		}, 3)
		source := NewSlotMetaSource(store, SlotMetaSourceOptions{
			Router:     router,
			BatchStore: store,
			Placement:  placement,
		})
		t.Cleanup(func() { _ = source.Close() })

		meta, err := source.EnsureChannelMeta(context.Background(), ch.ChannelID{ID: "cold-group-1", Type: 2})
		if err != nil {
			t.Fatalf("EnsureChannelMeta: %v", err)
		}
		if meta.Leader != 2 || len(meta.Replicas) != 3 {
			t.Fatalf("EnsureChannelMeta = %+v, want PreferredLeader=2 with 3 replicas", meta)
		}
		if router.fullRouteKeyCalls.Load() != 0 || router.fullRouteKeysCalls.Load() != 0 {
			t.Fatalf("SlotPlacementResolver path called peer-cloning RouteKey=%d RouteKeys=%d, want 0/0",
				router.fullRouteKeyCalls.Load(), router.fullRouteKeysCalls.Load())
		}
		if router.peerlessRouteKeyCalls.Load() == 0 || router.peerlessRouteKeysCalls.Load() == 0 {
			t.Fatalf("SlotPlacementResolver path did not use peerless routes: key=%d keys=%d",
				router.peerlessRouteKeyCalls.Load(), router.peerlessRouteKeysCalls.Load())
		}
	})

	t.Run("custom_placement_resolver_still_receives_populated_route_peers", func(t *testing.T) {
		baseRouter := newReadyRouter(t)
		router := &countingPeerlessBatchRouter{Router: baseRouter}
		store := newDelayedRuntimeMetaBatchStore(0)
		customPlacement := &peerInspectingPlacementResolver{}
		source := NewSlotMetaSource(store, SlotMetaSourceOptions{
			Router:     router,
			BatchStore: store,
			Placement:  customPlacement,
		})
		t.Cleanup(func() { _ = source.Close() })

		meta, err := source.EnsureChannelMeta(context.Background(), ch.ChannelID{ID: "custom-group-1", Type: 2})
		if err != nil {
			t.Fatalf("EnsureChannelMeta with custom placement: %v", err)
		}
		if customPlacement.sawEmptyPeers.Load() || len(meta.Replicas) != 3 {
			t.Fatalf("custom placement resolver did not receive Route.Peers: meta=%+v", meta)
		}
	})
}
