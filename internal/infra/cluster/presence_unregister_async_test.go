package cluster

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	accessnode "github.com/WuKongIM/WuKongIM/internal/access/node"
	authoritypresence "github.com/WuKongIM/WuKongIM/internal/runtime/presence"
	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	"github.com/WuKongIM/WuKongIM/pkg/cluster"
	"github.com/WuKongIM/WuKongIM/pkg/controller"
)

type asyncUnregisterGenerationAuthority struct {
	mu            sync.Mutex
	unregisterFn  func(context.Context, presence.GenerationClaim, presence.RouteIdentity, uint64) error
	unregisterSeq []uint64
	calls         atomic.Int64
	inFlight      atomic.Int64
	maxInFlight   atomic.Int64
}

func (a *asyncUnregisterGenerationAuthority) RegisterRoute(context.Context, presence.RouteTarget, presence.Route) (presence.RegisterResult, error) {
	return presence.RegisterResult{}, nil
}

func (a *asyncUnregisterGenerationAuthority) CommitRouteWithReceipt(context.Context, presence.GenerationClaim, presence.PendingRouteToken) (presence.ActivationReceipt, error) {
	return presence.ActivationReceipt{}, nil
}

func (a *asyncUnregisterGenerationAuthority) AbortRouteWithClaim(context.Context, presence.GenerationClaim, presence.PendingRouteToken) error {
	return nil
}

func (a *asyncUnregisterGenerationAuthority) TouchRoutes(context.Context, presence.GenerationClaim, []presence.Route) error {
	return nil
}

func (a *asyncUnregisterGenerationAuthority) UnregisterRoute(ctx context.Context, claim presence.GenerationClaim, id presence.RouteIdentity, seq uint64) error {
	cur := a.inFlight.Add(1)
	for {
		prev := a.maxInFlight.Load()
		if cur <= prev || a.maxInFlight.CompareAndSwap(prev, cur) {
			break
		}
	}
	defer a.inFlight.Add(-1)

	a.calls.Add(1)
	a.mu.Lock()
	a.unregisterSeq = append(a.unregisterSeq, seq)
	fn := a.unregisterFn
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx, claim, id, seq)
	}
	return nil
}

type asyncUnregisterClusterNode struct {
	nodeID        uint64
	route         cluster.Route
	claim         controller.PresenceGeneration
	ownerSetEpoch uint64
	adapter       *accessnode.Adapter
}

func (n *asyncUnregisterClusterNode) NodeID() uint64 { return n.nodeID }
func (n *asyncUnregisterClusterNode) RouteKey(string) (cluster.Route, error) {
	return n.route, nil
}
func (n *asyncUnregisterClusterNode) RouteKeysPartial(keys []string) ([]cluster.RouteKeyResult, error) {
	out := make([]cluster.RouteKeyResult, len(keys))
	for i := range out {
		out[i].Route = n.route
	}
	return out, nil
}
func (n *asyncUnregisterClusterNode) RouteHashSlot(uint16) (cluster.Route, error) {
	return n.route, nil
}
func (n *asyncUnregisterClusterNode) CallRPC(ctx context.Context, _ uint64, _ uint8, payload []byte) ([]byte, error) {
	if n.adapter == nil {
		return nil, cluster.ErrRouteNotReady
	}
	return n.adapter.HandlePresenceAuthorityRPC(ctx, payload)
}
func (n *asyncUnregisterClusterNode) RegisterRPC(uint8, cluster.NodeRPCHandler) {}
func (n *asyncUnregisterClusterNode) WatchRouteAuthorities() <-chan cluster.RouteAuthorityEvent {
	return nil
}
func (n *asyncUnregisterClusterNode) GetLocalPresenceGenerationClaim(uint16) (controller.PresenceGeneration, uint64, error) {
	return n.claim, n.ownerSetEpoch, nil
}

func newRemoteGenerationUnregisterFixture(remoteAuth *asyncUnregisterGenerationAuthority) (*PresenceAuthorityClient, *asyncUnregisterClusterNode) {
	route := cluster.Route{
		HashSlot:       7,
		SlotID:         11,
		Leader:         2,
		LeaderTerm:     3,
		ConfigEpoch:    4,
		Revision:       5,
		AuthorityEpoch: 6,
	}
	claim := controller.PresenceGeneration{
		Fence: controller.PresenceFence{
			HashSlot:     route.HashSlot,
			SlotID:       route.SlotID,
			LeaderNodeID: route.Leader,
			LeaderTerm:   route.LeaderTerm,
			ConfigEpoch:  route.ConfigEpoch,
		},
		OwnerSetEpoch:    9,
		ServingBoot:      22,
		Generation:       1,
		AppliedRaftIndex: 100,
	}
	adapter := accessnode.New(accessnode.Options{GenerationAuthority: remoteAuth})
	node := &asyncUnregisterClusterNode{
		nodeID:        1,
		route:         route,
		claim:         claim,
		ownerSetEpoch: 9,
		adapter:       adapter,
	}
	localAuth := &asyncUnregisterGenerationAuthority{}
	client := NewPresenceAuthorityClient(node, &fakePresenceAuthority{})
	client.SetGenerationAuthority(localAuth)
	client.routeRetryBackoff = time.Millisecond
	return client, node
}

// Failure-first contract for #1349: mass disconnect calls EnqueueUnregister from
// gateway actor shards and idle monitors. Slow remote RPCs or stale/revoked
// generations must never block callers, must bound retries per item, and Close
// must cancel in-flight work cleanly.
func TestPresenceClientEnqueueUnregisterIsNonBlockingUnderSlowRemoteAndStaleGeneration(t *testing.T) {
	t.Run("remote slow RPC does not block callers and drains asynchronously", func(t *testing.T) {
		const total = 64
		var done atomic.Int64
		remoteAuth := &asyncUnregisterGenerationAuthority{
			unregisterFn: func(ctx context.Context, _ presence.GenerationClaim, _ presence.RouteIdentity, _ uint64) error {
				select {
				case <-time.After(15 * time.Millisecond):
					done.Add(1)
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			},
		}
		client, _ := newRemoteGenerationUnregisterFixture(remoteAuth)
		defer client.Close()

		start := time.Now()
		for i := 1; i <= total; i++ {
			id := presence.RouteIdentity{UID: "u-slow", OwnerNodeID: 1, OwnerBootID: 11, SessionID: uint64(i)}
			client.EnqueueUnregister(context.Background(), id, uint64(i))
		}
		if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
			t.Fatalf("EnqueueUnregister blocked caller for %v across %d remote unregisters, want non-blocking <100ms", elapsed, total)
		}

		deadline := time.Now().Add(2 * time.Second)
		for done.Load() < total && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if got := done.Load(); got != total {
			t.Fatalf("async remote unregisters completed = %d, want %d", got, total)
		}
	})

	t.Run("stale generation bounds per-item retries instead of 100x storm", func(t *testing.T) {
		remoteAuth := &asyncUnregisterGenerationAuthority{
			unregisterFn: func(context.Context, presence.GenerationClaim, presence.RouteIdentity, uint64) error {
				return authoritypresence.ErrStaleGeneration
			},
		}
		client, _ := newRemoteGenerationUnregisterFixture(remoteAuth)
		defer client.Close()

		start := time.Now()
		id := presence.RouteIdentity{UID: "u-stale", OwnerNodeID: 1, OwnerBootID: 11, SessionID: 42}
		client.EnqueueUnregister(context.Background(), id, 42)
		if elapsed := time.Since(start); elapsed > 20*time.Millisecond {
			t.Fatalf("EnqueueUnregister blocked caller for %v on stale generation", elapsed)
		}

		time.Sleep(80 * time.Millisecond)
		if got := remoteAuth.calls.Load(); got == 0 || got > 5 {
			t.Fatalf("stale generation unregister attempts = %d, want bounded 1..5 (not 100x retry storm)", got)
		}
	})

	t.Run("local retryable failure hands off without sleeping caller", func(t *testing.T) {
		var attempts atomic.Int64
		localAuth := &asyncUnregisterGenerationAuthority{
			unregisterFn: func(context.Context, presence.GenerationClaim, presence.RouteIdentity, uint64) error {
				if attempts.Add(1) == 1 {
					return authoritypresence.ErrStaleGeneration
				}
				return nil
			},
		}
		route := cluster.Route{HashSlot: 7, SlotID: 11, Leader: 1, LeaderTerm: 3, ConfigEpoch: 4, Revision: 5, AuthorityEpoch: 6}
		claim := controller.PresenceGeneration{
			Fence: controller.PresenceFence{
				HashSlot: route.HashSlot, SlotID: route.SlotID, LeaderNodeID: route.Leader,
				LeaderTerm: route.LeaderTerm, ConfigEpoch: route.ConfigEpoch,
			},
			OwnerSetEpoch: 9, ServingBoot: 22, Generation: 1, AppliedRaftIndex: 100,
		}
		node := &asyncUnregisterClusterNode{nodeID: 1, route: route, claim: claim, ownerSetEpoch: 9}
		client := NewPresenceAuthorityClient(node, &fakePresenceAuthority{})
		client.SetGenerationAuthority(localAuth)
		client.routeRetryBackoff = 40 * time.Millisecond
		defer client.Close()

		start := time.Now()
		id := presence.RouteIdentity{UID: "u-local-retry", OwnerNodeID: 1, OwnerBootID: 11, SessionID: 99}
		client.EnqueueUnregister(context.Background(), id, 99)
		if elapsed := time.Since(start); elapsed > 20*time.Millisecond {
			t.Fatalf("local retryable EnqueueUnregister slept caller for %v, want immediate async handoff", elapsed)
		}

		deadline := time.Now().Add(time.Second)
		for attempts.Load() < 2 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if got := attempts.Load(); got < 2 {
			t.Fatalf("local async retry attempts = %d, want >= 2", got)
		}
	})

	t.Run("Close cancels in-flight remote unregisters promptly", func(t *testing.T) {
		started := make(chan struct{}, 1)
		remoteAuth := &asyncUnregisterGenerationAuthority{
			unregisterFn: func(ctx context.Context, _ presence.GenerationClaim, _ presence.RouteIdentity, _ uint64) error {
				select {
				case started <- struct{}{}:
				default:
				}
				<-ctx.Done()
				return ctx.Err()
			},
		}
		client, _ := newRemoteGenerationUnregisterFixture(remoteAuth)
		for i := 1; i <= 16; i++ {
			id := presence.RouteIdentity{UID: "u-close", OwnerNodeID: 1, OwnerBootID: 11, SessionID: uint64(i)}
			client.EnqueueUnregister(context.Background(), id, uint64(i))
		}
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("background unregister worker never started remote RPC")
		}

		closeStart := time.Now()
		client.Close()
		if elapsed := time.Since(closeStart); elapsed > 300*time.Millisecond {
			t.Fatalf("Close() waited %v for blocked remote unregister RPCs, want prompt cancellation", elapsed)
		}
	})
}
