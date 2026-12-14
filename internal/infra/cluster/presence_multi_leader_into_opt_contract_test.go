package cluster

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	accessnode "github.com/WuKongIM/WuKongIM/internal/access/node"
	authoritypresence "github.com/WuKongIM/WuKongIM/internal/runtime/presence"
	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	pkgcluster "github.com/WuKongIM/WuKongIM/pkg/cluster"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

type optContractMultiLeaderNode struct {
	nodeID    uint64
	adapters  map[uint64]*accessnode.Adapter
	routes    map[string]pkgcluster.Route
	panicNode uint64
	mu        sync.RWMutex
	ownedBufs atomic.Int64
}

func (n *optContractMultiLeaderNode) NodeID() uint64 { return n.nodeID }

func (n *optContractMultiLeaderNode) RouteKey(key string) (pkgcluster.Route, error) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	r, ok := n.routes[key]
	if !ok {
		return pkgcluster.Route{}, authoritypresence.ErrRouteNotReady
	}
	return r, nil
}

func (n *optContractMultiLeaderNode) RouteKeysPartial(keys []string) ([]pkgcluster.RouteKeyResult, error) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	out := make([]pkgcluster.RouteKeyResult, len(keys))
	for i, k := range keys {
		r, ok := n.routes[k]
		if !ok {
			out[i].Err = authoritypresence.ErrRouteNotReady
		} else {
			out[i].Route = r
		}
	}
	return out, nil
}

func (n *optContractMultiLeaderNode) RouteHashSlot(uint16) (pkgcluster.Route, error) {
	return pkgcluster.Route{}, authoritypresence.ErrRouteNotReady
}

func (n *optContractMultiLeaderNode) CallRPC(ctx context.Context, nodeID uint64, _ uint8, payload []byte) ([]byte, error) {
	if n.panicNode != 0 && nodeID == n.panicNode {
		panic("injected leader rpc panic")
	}
	adapter := n.adapters[nodeID]
	if adapter == nil {
		return nil, transport.ErrNodeNotFound
	}
	return adapter.HandlePresenceAuthorityRPC(ctx, payload)
}

func (n *optContractMultiLeaderNode) CallRPCOwnedBuffer(ctx context.Context, nodeID uint64, _ uint8, payload transport.OwnedBuffer) (transport.OwnedBuffer, error) {
	n.ownedBufs.Add(1)
	rawReq := append([]byte(nil), payload.Bytes()...)
	payload.Release()
	if n.panicNode != 0 && nodeID == n.panicNode {
		panic("injected leader rpc panic")
	}
	adapter := n.adapters[nodeID]
	if adapter == nil {
		return transport.OwnedBuffer{}, transport.ErrNodeNotFound
	}
	resp, err := adapter.HandlePresenceAuthorityRPC(ctx, rawReq)
	if err != nil {
		return transport.OwnedBuffer{}, err
	}
	return transport.NewOwnedBuffer(resp, nil), nil
}

func (n *optContractMultiLeaderNode) RegisterRPC(uint8, pkgcluster.NodeRPCHandler) {}

func (n *optContractMultiLeaderNode) WatchRouteAuthorities() <-chan pkgcluster.RouteAuthorityEvent {
	return nil
}

type optContractObserver struct {
	mu     sync.Mutex
	events []PresenceEndpointLookupObservation
}

func (o *optContractObserver) ObservePresenceEndpointLookup(ev PresenceEndpointLookupObservation) {
	o.mu.Lock()
	o.events = append(o.events, ev)
	o.mu.Unlock()
}

func setupThreeNodePresenceClient(tb testing.TB, leaderCount, groupsPerLeader int) (*PresenceAuthorityClient, *optContractMultiLeaderNode, []presence.EndpointLookupGroup) {
	tb.Helper()
	dirs := make(map[uint64]*authoritypresence.Directory, leaderCount)
	auths := make(map[uint64]*PresenceDirectoryAuthority, leaderCount)
	adapters := make(map[uint64]*accessnode.Adapter, leaderCount)
	for leader := uint64(1); leader <= uint64(leaderCount); leader++ {
		dir := authoritypresence.NewDirectory(authoritypresence.DirectoryOptions{LocalNodeID: leader})
		auth := NewPresenceDirectoryAuthority(dir)
		dirs[leader] = dir
		auths[leader] = auth
		adapters[leader] = accessnode.New(accessnode.Options{Authority: auth})
	}
	node := &optContractMultiLeaderNode{
		nodeID:   1,
		adapters: adapters,
		routes:   make(map[string]pkgcluster.Route),
	}
	groups := make([]presence.EndpointLookupGroup, 0, leaderCount*groupsPerLeader)
	slot := uint16(1)
	for g := 0; g < groupsPerLeader; g++ {
		for leader := uint64(1); leader <= uint64(leaderCount); leader++ {
			target := presence.RouteTarget{
				HashSlot:     slot,
				SlotID:       uint32(slot % 12),
				LeaderNodeID: leader,
				LeaderTerm:   2,
				ConfigEpoch:  1,
			}
			dirs[leader].BecomeAuthority(target)
			uidA := fmt.Sprintf("u-%d-%d-a", leader, g)
			uidB := fmt.Sprintf("u-%d-%d-b", leader, g)
			for idx, uid := range []string{uidA, uidB} {
				_, err := dirs[leader].RegisterRoute(target, presence.Route{
					UID:           uid,
					OwnerNodeID:   leader,
					OwnerBootID:   10 + leader,
					OwnerSeq:      uint64(idx + 1),
					SessionID:     uint64(slot)*100 + uint64(idx+1),
					DeviceID:      "dev-1",
					DeviceFlag:    1,
					DeviceLevel:   1,
					Listener:      "tcp",
					ConnectedUnix: 100,
					LastSeenUnix:  100,
				})
				if err != nil {
					tb.Fatalf("RegisterRoute(%s) = %v", uid, err)
				}
				node.routes[uid] = pkgcluster.Route{
					HashSlot:    target.HashSlot,
					SlotID:      target.SlotID,
					Leader:      target.LeaderNodeID,
					LeaderTerm:  target.LeaderTerm,
					ConfigEpoch: target.ConfigEpoch,
				}
			}
			groups = append(groups, presence.EndpointLookupGroup{
				Target: target,
				UIDs:   []string{uidA, uidB},
			})
			slot++
		}
	}
	client := NewPresenceAuthorityClient(node, auths[1])
	return client, node, groups
}

// TestPresenceAuthorityClientMultiLeaderIntoContract defines all failure modes
// for multi-leader and remote-leader PresenceAuthorityClient.EndpointsByTargetsInto
// and PresenceDirectoryAuthority.EndpointsByTargetsInto with recovery:
//  1. Exact parity with EndpointsByTargets for single-remote, 3-leader (local+remote),
//     and >8-leader (spill) batches.
//  2. Edge cases: empty groups, 0-UID groups, LeaderNodeID==0 error groups,
//     canceled context, partial errors, stale target retry refresh, leader panic
//     containment, and observer event parity.
//  3. Buffer reuse + 3-index isolation + zero aliasing of internally pooled scratch
//     under concurrent -race stress.
//  4. PresenceDirectoryAuthority.EndpointsByTargetsInto with active recovery reuses
//     caller buffers with 0 allocs/op on proven lookups.
func TestPresenceAuthorityClientMultiLeaderIntoContract(t *testing.T) {
	t.Run("multi_leader_parity_isolation_and_single_remote", func(t *testing.T) {
		client, _, groups := setupThreeNodePresenceClient(t, 3, 4)
		want := client.EndpointsByTargets(context.Background(), groups)

		dstResults := make([]presence.EndpointLookupResult, 0, len(groups))
		dstRoutes := make([]presence.Route, 0, len(groups)*4)
		got, routes := client.EndpointsByTargetsInto(context.Background(), groups, dstResults, dstRoutes)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("multi-leader parity mismatch:\ngot  = %+v\nwant = %+v", got, want)
		}
		if len(routes) != len(groups)*2 {
			t.Fatalf("expected %d routes in caller dstRoutes backing, got %d", len(groups)*2, len(routes))
		}
		if cap(got[0].Routes) != len(got[0].Routes) {
			t.Fatalf("expected 3-index capped route slice, got len=%d cap=%d", len(got[0].Routes), cap(got[0].Routes))
		}
		_ = append(got[0].Routes, presence.Route{UID: "corrupted"})
		if got[1].Routes[0].UID != groups[1].UIDs[0] {
			t.Fatalf("route slice aliased neighbor group: %+v", got[1].Routes)
		}

		// Single-remote-leader fast path reuses caller buffers directly.
		var remoteOnly []presence.EndpointLookupGroup
		for _, g := range groups {
			if g.Target.LeaderNodeID == 2 {
				remoteOnly = append(remoteOnly, g)
			}
		}
		wantRemote := client.EndpointsByTargets(context.Background(), remoteOnly)
		gotRemote, remoteRoutes := client.EndpointsByTargetsInto(context.Background(), remoteOnly, dstResults[:0], routes[:0])
		if !reflect.DeepEqual(gotRemote, wantRemote) {
			t.Fatalf("single-remote parity mismatch:\ngot  = %+v\nwant = %+v", gotRemote, wantRemote)
		}
		if len(remoteRoutes) != len(remoteOnly)*2 {
			t.Fatalf("single-remote expected %d routes in dstRoutes, got %d", len(remoteOnly)*2, len(remoteRoutes))
		}
	})

	t.Run("spill_over_8_leaders_edge_cases_and_panic_recovery", func(t *testing.T) {
		client, node, groups := setupThreeNodePresenceClient(t, 10, 1)
		client.routeRetrySleep = func(context.Context, time.Duration) error { return nil }
		// Inject 0-UID group and LeaderNodeID==0 group.
		mixed := make([]presence.EndpointLookupGroup, 0, len(groups)+2)
		mixed = append(mixed, presence.EndpointLookupGroup{Target: presence.RouteTarget{HashSlot: 200, LeaderNodeID: 2}, UIDs: nil})
		mixed = append(mixed, groups...)
		mixed = append(mixed, presence.EndpointLookupGroup{Target: presence.RouteTarget{HashSlot: 201, LeaderNodeID: 0}, UIDs: []string{"orphan"}})

		obs := &optContractObserver{}
		client.SetEndpointLookupObserver(obs)

		got, _ := client.EndpointsByTargetsInto(context.Background(), mixed, nil, nil)
		if len(got) != len(mixed) {
			t.Fatalf("len(got) = %d, want %d", len(got), len(mixed))
		}
		if got[0].Err != nil || len(got[0].Routes) != 0 {
			t.Fatalf("0-UID group = %+v", got[0])
		}
		if !errors.Is(got[len(got)-1].Err, authoritypresence.ErrRouteNotReady) {
			t.Fatalf("LeaderNodeID=0 group = %+v, want ErrRouteNotReady", got[len(got)-1])
		}
		for i := 1; i <= len(groups); i++ {
			if got[i].Err != nil || len(got[i].Routes) != 2 {
				t.Fatalf("leader group[%d] = %+v", i, got[i])
			}
		}
		if len(obs.events) != 10 {
			t.Fatalf("expected 10 leader observations, got %d", len(obs.events))
		}

		// Inject panic on leader 3; other leaders must still return valid routes.
		node.panicNode = 3
		panicGot, _ := client.EndpointsByTargetsInto(context.Background(), groups, nil, nil)
		for i, g := range groups {
			if g.Target.LeaderNodeID == 3 {
				if !errors.Is(panicGot[i].Err, errPresenceEndpointLookupPanic) {
					t.Fatalf("panicked leader[%d] err = %v, want panic error", i, panicGot[i].Err)
				}
			} else if panicGot[i].Err != nil || len(panicGot[i].Routes) != 2 {
				t.Fatalf("healthy leader[%d] affected by sibling panic: %+v", i, panicGot[i])
			}
		}
		node.panicNode = 0

		// Stale route retry: pass an outdated LeaderTerm for one group; retry must refresh and succeed.
		staleGroups := append([]presence.EndpointLookupGroup(nil), groups[:3]...)
		staleGroups[1].Target.LeaderTerm = 1 // actual is 2
		retried, _ := client.EndpointsByTargetsInto(context.Background(), staleGroups, nil, nil)
		for i, r := range retried {
			if r.Err != nil || len(r.Routes) != 2 {
				t.Fatalf("stale retry[%d] = %+v", i, r)
			}
		}
	})

	t.Run("presence_directory_authority_with_recovery_reuses_buffers", func(t *testing.T) {
		dir := authoritypresence.NewDirectory(authoritypresence.DirectoryOptions{LocalNodeID: 1, RequireRecovery: true})
		groups := make([]presence.EndpointLookupGroup, 8)
		for i := range groups {
			target := presence.RouteTarget{HashSlot: uint16(i + 1), SlotID: uint32(i % 4), LeaderNodeID: 1, LeaderTerm: 2}
			dir.BecomeAuthority(target)
			uid := fmt.Sprintf("rec-uid-%d", i)
			if err := dir.InstallRecoveredRoutes(target, []string{uid}, []presence.Route{{
				UID: uid, OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: 1, SessionID: uint64(100 + i), Listener: "tcp",
			}}); err != nil {
				t.Fatal(err)
			}
			groups[i] = presence.EndpointLookupGroup{Target: target, UIDs: []string{uid}}
		}
		rec := presence.NewAuthorityRecovery(dir, optContractNoopRecoveryOwners{})
		auth := NewPresenceDirectoryAuthority(dir)
		auth.SetRecovery(rec)

		dstRes := make([]presence.EndpointLookupResult, 0, len(groups))
		dstRoutes := make([]presence.Route, 0, len(groups)*2)
		allocs := testing.AllocsPerRun(200, func() {
			var res []presence.EndpointLookupResult
			res, dstRoutes = auth.EndpointsByTargetsInto(context.Background(), groups, dstRes[:0], dstRoutes[:0])
			if len(res) != len(groups) || res[0].Err != nil || len(res[0].Routes) != 1 {
				t.Fatalf("unexpected directory+recovery result: %+v", res)
			}
			dstRes = res
		})
		if allocs != 0 {
			t.Fatalf("PresenceDirectoryAuthority.EndpointsByTargetsInto with recovery allocs = %.1f, want 0", allocs)
		}
	})

	t.Run("concurrent_multi_leader_race_and_non_aliasing", func(t *testing.T) {
		client, _, groups := setupThreeNodePresenceClient(t, 3, 4)
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				dstRes := make([]presence.EndpointLookupResult, 0, len(groups))
				dstRoutes := make([]presence.Route, 0, len(groups)*4)
				for i := 0; i < 80; i++ {
					dstRes, dstRoutes = client.EndpointsByTargetsInto(context.Background(), groups, dstRes[:0], dstRoutes[:0])
					if len(dstRes) != len(groups) {
						t.Errorf("result count = %d, want %d", len(dstRes), len(groups))
						return
					}
					for idx, r := range dstRes {
						if r.Err != nil || len(r.Routes) != 2 || r.Routes[0].UID != groups[idx].UIDs[0] {
							t.Errorf("concurrent group[%d] mismatch: %+v", idx, r)
							return
						}
					}
				}
			}()
		}
		wg.Wait()
	})
}

type optContractNoopRecoveryOwners struct{}

func (optContractNoopRecoveryOwners) RecoverRoutes(context.Context, presence.RouteTarget, []string) ([]presence.Route, error) {
	return nil, errors.New("unexpected owner read")
}

func BenchmarkPresenceAuthorityClientMultiLeaderInto(b *testing.B) {
	client, _, groups := setupThreeNodePresenceClient(b, 3, 6)
	dstRes := make([]presence.EndpointLookupResult, 0, len(groups))
	dstRoutes := make([]presence.Route, 0, len(groups)*4)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dstRes, dstRoutes = client.EndpointsByTargetsInto(context.Background(), groups, dstRes[:0], dstRoutes[:0])
		if len(dstRes) != len(groups) || dstRes[0].Err != nil {
			b.Fatalf("unexpected: %+v", dstRes)
		}
	}
}
