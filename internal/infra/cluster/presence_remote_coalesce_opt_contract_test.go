package cluster

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
	"github.com/stretchr/testify/require"
)

type interceptPresenceNode struct {
	*optContractMultiLeaderNode

	mu         sync.Mutex
	onCall     func(ctx context.Context, nodeID uint64, payload []byte) error
	calls      map[uint64]int
	maxPayload map[uint64]int
}

func newInterceptPresenceNode(base *optContractMultiLeaderNode) *interceptPresenceNode {
	return &interceptPresenceNode{
		optContractMultiLeaderNode: base,
		calls:                      make(map[uint64]int),
		maxPayload:                 make(map[uint64]int),
	}
}

func (n *interceptPresenceNode) setHook(fn func(ctx context.Context, nodeID uint64, payload []byte) error) {
	n.mu.Lock()
	n.onCall = fn
	n.mu.Unlock()
}

func (n *interceptPresenceNode) callCount(nodeID uint64) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.calls[nodeID]
}

func (n *interceptPresenceNode) resetCounts() {
	n.mu.Lock()
	clear(n.calls)
	clear(n.maxPayload)
	n.mu.Unlock()
}

func (n *interceptPresenceNode) recordAndHook(ctx context.Context, nodeID uint64, payload []byte) error {
	n.mu.Lock()
	n.calls[nodeID]++
	if len(payload) > n.maxPayload[nodeID] {
		n.maxPayload[nodeID] = len(payload)
	}
	hook := n.onCall
	n.mu.Unlock()
	if hook != nil {
		return hook(ctx, nodeID, payload)
	}
	return nil
}

func (n *interceptPresenceNode) CallRPC(ctx context.Context, nodeID uint64, svc uint8, payload []byte) ([]byte, error) {
	if err := n.recordAndHook(ctx, nodeID, payload); err != nil {
		return nil, err
	}
	return n.optContractMultiLeaderNode.CallRPC(ctx, nodeID, svc, payload)
}

func (n *interceptPresenceNode) CallRPCOwnedBuffer(ctx context.Context, nodeID uint64, svc uint8, payload transport.OwnedBuffer) (transport.OwnedBuffer, error) {
	raw := append([]byte(nil), payload.Bytes()...)
	if err := n.recordAndHook(ctx, nodeID, raw); err != nil {
		payload.Release()
		return transport.OwnedBuffer{}, err
	}
	return n.optContractMultiLeaderNode.CallRPCOwnedBuffer(ctx, nodeID, svc, payload)
}

// TestPresenceRemoteCoalesceOptContract defines every failure mode for per-peer
// adaptive remote micro-coalescing in PresenceAuthorityClient before implementation:
//  1. Concurrent remote lookups to the same leader coalesce into dramatically
//     fewer wire RPCs while preserving exact per-caller result alignment,
//     3-index route slice isolation, and per-caller observer events.
//  2. Idle and single-goroutine sequential lookups take the 0 ms fast path
//     instead of waiting for the coalescing window.
//  3. Per-group errors (including stale routes) stay isolated to their owning
//     caller and stale-route retries recover without affecting healthy siblings.
//  4. Mid-collect and mid-flight caller cancellation wakes the canceled caller
//     immediately without canceling live siblings or racing on recycled caller
//     slices, while canceling all joined callers immediately aborts the shared RPC.
//  5. Group/UID/waiter batch caps trigger immediate early flush and oversized
//     single callers bypass collection cleanly.
//  6. Remote panics are contained per batch without poisoning subsequent waves,
//     and timers/workers exit cleanly under testing/synctest without Close().
func TestPresenceRemoteCoalesceOptContract(t *testing.T) {
	t.Run("concurrent_remote_lookups_coalesce_with_exact_alignment_and_non_aliasing", func(t *testing.T) {
		baseClient, baseNode, allGroups := setupThreeNodePresenceClient(t, 2, 16)
		node := newInterceptPresenceNode(baseNode)
		client := NewPresenceAuthorityClient(node, baseClient.local)
		defer client.Close()
		client.remoteCoalesceWindow = 8 * time.Millisecond

		obs := &optContractObserver{}
		client.SetEndpointLookupObserver(obs)

		remoteGroups := make([]presence.EndpointLookupGroup, 0, 16)
		for _, g := range allGroups {
			if g.Target.LeaderNodeID == 2 {
				remoteGroups = append(remoteGroups, g)
			}
		}
		require.Len(t, remoteGroups, 16)

		firstStarted := make(chan struct{})
		releaseFirst := make(chan struct{})
		var releaseFirstOnce sync.Once
		closeReleaseFirst := func() { releaseFirstOnce.Do(func() { close(releaseFirst) }) }
		defer closeReleaseFirst()

		var firstOnce sync.Once
		node.setHook(func(ctx context.Context, nodeID uint64, _ []byte) error {
			if nodeID == 2 {
				entered := false
				firstOnce.Do(func() {
					entered = true
					close(firstStarted)
				})
				if entered {
					select {
					case <-releaseFirst:
					case <-ctx.Done():
						return ctx.Err()
					}
				}
			}
			return nil
		})

		const callers = 16
		const rounds = 4
		var wg sync.WaitGroup
		errCh := make(chan error, callers)

		wg.Add(1)
		go func() {
			defer wg.Done()
			var resBuf []presence.EndpointLookupResult
			var rtBuf []presence.Route
			for r := 0; r < rounds; r++ {
				g := remoteGroups[0:1]
				resBuf, rtBuf = client.EndpointsByTargetsInto(context.Background(), g, resBuf[:0], rtBuf[:0])
				if len(resBuf) != 1 || resBuf[0].Err != nil || len(resBuf[0].Routes) != 2 || resBuf[0].Routes[0].UID != g[0].UIDs[0] {
					errCh <- fmt.Errorf("caller 0 round %d mismatch: %+v", r, resBuf)
					return
				}
				if cap(resBuf[0].Routes) != len(resBuf[0].Routes) {
					errCh <- fmt.Errorf("caller 0 route slice cap=%d len=%d (not 3-index capped)", cap(resBuf[0].Routes), len(resBuf[0].Routes))
					return
				}
			}
		}()

		select {
		case <-firstStarted:
		case <-time.After(2 * time.Second):
			t.Fatal("first remote RPC did not start")
		}

		for c := 1; c < callers; c++ {
			callerID := c
			wg.Add(1)
			go func() {
				defer wg.Done()
				var resBuf []presence.EndpointLookupResult
				var rtBuf []presence.Route
				for r := 0; r < rounds; r++ {
					g := remoteGroups[callerID : callerID+1]
					resBuf, rtBuf = client.EndpointsByTargetsInto(context.Background(), g, resBuf[:0], rtBuf[:0])
					if len(resBuf) != 1 || resBuf[0].Err != nil || len(resBuf[0].Routes) != 2 {
						errCh <- fmt.Errorf("caller %d round %d mismatch: %+v", callerID, r, resBuf)
						return
					}
					if resBuf[0].Routes[0].UID != g[0].UIDs[0] || resBuf[0].Routes[1].UID != g[0].UIDs[1] {
						errCh <- fmt.Errorf("caller %d round %d UID mismatch: got %q,%q want %q,%q",
							callerID, r, resBuf[0].Routes[0].UID, resBuf[0].Routes[1].UID, g[0].UIDs[0], g[0].UIDs[1])
						return
					}
					if cap(resBuf[0].Routes) != len(resBuf[0].Routes) {
						errCh <- fmt.Errorf("caller %d route slice cap=%d len=%d (not 3-index capped)", callerID, cap(resBuf[0].Routes), len(resBuf[0].Routes))
						return
					}
					_ = append(resBuf[0].Routes, presence.Route{UID: "mutated"})
				}
			}()
		}

		time.Sleep(3 * time.Millisecond)
		closeReleaseFirst()
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatal(err)
		}

		totalCallerLookups := callers * rounds
		rpcCalls := node.callCount(2)
		require.LessOrEqual(t, rpcCalls, totalCallerLookups/3,
			"expected concurrent lookups (%d) to coalesce into <= %d remote RPCs, got %d",
			totalCallerLookups, totalCallerLookups/3, rpcCalls)

		obs.mu.Lock()
		eventCount := len(obs.events)
		obs.mu.Unlock()
		require.Equal(t, totalCallerLookups, eventCount,
			"observer must record one event per caller lookup stage even when wire RPCs coalesce")
	})

	t.Run("idle_and_sequential_fast_path_incurs_zero_coalesce_delay", func(t *testing.T) {
		baseClient, baseNode, allGroups := setupThreeNodePresenceClient(t, 2, 2)
		node := newInterceptPresenceNode(baseNode)
		client := NewPresenceAuthorityClient(node, baseClient.local)
		defer client.Close()
		client.remoteCoalesceWindow = 250 * time.Millisecond

		remoteOnly := []presence.EndpointLookupGroup{allGroups[1]}
		start := time.Now()
		var resBuf []presence.EndpointLookupResult
		var rtBuf []presence.Route
		for i := 0; i < 10; i++ {
			resBuf, rtBuf = client.EndpointsByTargetsInto(context.Background(), remoteOnly, resBuf[:0], rtBuf[:0])
			require.Len(t, resBuf, 1)
			require.NoError(t, resBuf[0].Err)
			require.Len(t, resBuf[0].Routes, 2)
		}
		elapsed := time.Since(start)
		require.Less(t, elapsed, 80*time.Millisecond,
			"sequential idle lookups waited on coalesce window: elapsed=%v window=%v", elapsed, client.remoteCoalesceWindow)
		require.Equal(t, 10, node.callCount(2))
	})

	t.Run("partial_group_error_isolation_and_stale_retry", func(t *testing.T) {
		baseClient, baseNode, allGroups := setupThreeNodePresenceClient(t, 2, 4)
		node := newInterceptPresenceNode(baseNode)
		client := NewPresenceAuthorityClient(node, baseClient.local)
		defer client.Close()
		client.remoteCoalesceWindow = 10 * time.Millisecond

		var remoteGroups []presence.EndpointLookupGroup
		for _, g := range allGroups {
			if g.Target.LeaderNodeID == 2 {
				remoteGroups = append(remoteGroups, g)
			}
		}
		require.Len(t, remoteGroups, 4)

		firstStarted := make(chan struct{})
		releaseFirst := make(chan struct{})
		var releaseFirstOnce sync.Once
		closeReleaseFirst := func() { releaseFirstOnce.Do(func() { close(releaseFirst) }) }
		defer closeReleaseFirst()

		var firstOnce sync.Once
		node.setHook(func(ctx context.Context, nodeID uint64, _ []byte) error {
			if nodeID == 2 {
				entered := false
				firstOnce.Do(func() {
					entered = true
					close(firstStarted)
				})
				if entered {
					select {
					case <-releaseFirst:
					case <-ctx.Done():
						return ctx.Err()
					}
				}
			}
			return nil
		})

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, _ := client.EndpointsByTargetsInto(context.Background(), remoteGroups[0:1], nil, nil)
			require.Len(t, res, 1)
			require.NoError(t, res[0].Err)
		}()
		<-firstStarted

		staleGroup := remoteGroups[1]
		staleGroup.Target.LeaderTerm = 1
		healthyGroup := remoteGroups[2]

		staleResCh := make(chan []presence.EndpointLookupResult, 1)
		healthyResCh := make(chan []presence.EndpointLookupResult, 1)
		wg.Add(2)
		go func() {
			defer wg.Done()
			res, _ := client.EndpointsByTargetsInto(context.Background(), []presence.EndpointLookupGroup{staleGroup}, nil, nil)
			staleResCh <- res
		}()
		go func() {
			defer wg.Done()
			res, _ := client.EndpointsByTargetsInto(context.Background(), []presence.EndpointLookupGroup{healthyGroup}, nil, nil)
			healthyResCh <- res
		}()

		time.Sleep(3 * time.Millisecond)
		closeReleaseFirst()
		wg.Wait()

		healthyRes := <-healthyResCh
		require.Len(t, healthyRes, 1)
		require.NoError(t, healthyRes[0].Err)
		require.Equal(t, healthyGroup.UIDs[0], healthyRes[0].Routes[0].UID)

		staleRes := <-staleResCh
		require.Len(t, staleRes, 1)
		require.NoError(t, staleRes[0].Err, "stale caller must refresh cleanly after coalesced stale error")
		require.Equal(t, staleGroup.UIDs[0], staleRes[0].Routes[0].UID)
	})

	t.Run("mid_collect_and_mid_flight_cancellation_and_all_cancel", func(t *testing.T) {
		baseClient, baseNode, allGroups := setupThreeNodePresenceClient(t, 2, 4)
		node := newInterceptPresenceNode(baseNode)
		client := NewPresenceAuthorityClient(node, baseClient.local)
		defer client.Close()
		client.remoteCoalesceWindow = 250 * time.Millisecond

		var remoteGroups []presence.EndpointLookupGroup
		for _, g := range allGroups {
			if g.Target.LeaderNodeID == 2 {
				remoteGroups = append(remoteGroups, g)
			}
		}

		// Sub-case A: mid-collect all-cancel drops collecting batch with zero extra RPC.
		firstStarted := make(chan struct{})
		releaseFirst := make(chan struct{})
		var releaseFirstOnce sync.Once
		closeReleaseFirst := func() { releaseFirstOnce.Do(func() { close(releaseFirst) }) }
		defer closeReleaseFirst()

		var firstOnce sync.Once
		node.setHook(func(ctx context.Context, nodeID uint64, _ []byte) error {
			entered := false
			firstOnce.Do(func() {
				entered = true
				close(firstStarted)
			})
			if entered {
				select {
				case <-releaseFirst:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		})

		doneFirst := make(chan struct{})
		go func() {
			defer close(doneFirst)
			res, _ := client.EndpointsByTargetsInto(context.Background(), remoteGroups[0:1], nil, nil)
			require.Len(t, res, 1)
			require.NoError(t, res[0].Err)
		}()
		<-firstStarted

		cancelCtx, cancelFn := context.WithCancel(context.Background())
		canceledDone := make(chan []presence.EndpointLookupResult, 1)
		go func() {
			res, _ := client.EndpointsByTargetsInto(cancelCtx, remoteGroups[1:2], nil, nil)
			canceledDone <- res
		}()
		time.Sleep(5 * time.Millisecond)
		cancelStart := time.Now()
		cancelFn()
		select {
		case res := <-canceledDone:
			require.Less(t, time.Since(cancelStart), 80*time.Millisecond)
			require.Len(t, res, 1)
			require.ErrorIs(t, res[0].Err, context.Canceled)
		case <-time.After(1 * time.Second):
			t.Fatal("mid-collect canceled caller did not wake promptly")
		}
		closeReleaseFirst()
		<-doneFirst
		require.Equal(t, 1, node.callCount(2), "aborted all-canceled collecting batch must not dispatch an RPC")

		// Sub-case B: mid-flight partial cancel wakes canceled caller immediately,
		// allows caller to overwrite/recycle its input/output buffers with zero race,
		// while live sibling succeeds; then Sub-case C: all-cancel aborts shared RPC.
		client.remoteCoalesceWindow = 10 * time.Millisecond
		client.remoteCoalesceMaxWaiters = 2
		node.resetCounts()

		var callSeq atomic.Int32
		blockFirst := make(chan struct{})
		firstEntered := make(chan struct{})
		blockBatch := make(chan struct{})
		batchEntered := make(chan struct{})
		batchCtxCanceled := make(chan struct{})
		blockAllCancelBatch := make(chan struct{})
		allCancelEntered := make(chan struct{})

		var (
			blockFirstOnce     sync.Once
			blockBatchOnce     sync.Once
			blockAllCancelOnce sync.Once
		)
		closeBlockFirst := func() { blockFirstOnce.Do(func() { close(blockFirst) }) }
		closeBlockBatch := func() { blockBatchOnce.Do(func() { close(blockBatch) }) }
		closeBlockAllCancel := func() { blockAllCancelOnce.Do(func() { close(blockAllCancelBatch) }) }
		defer closeBlockFirst()
		defer closeBlockBatch()
		defer closeBlockAllCancel()

		node.setHook(func(ctx context.Context, nodeID uint64, _ []byte) error {
			seq := callSeq.Add(1)
			switch seq {
			case 1:
				close(firstEntered)
				select {
				case <-blockFirst:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			case 2:
				close(batchEntered)
				select {
				case <-blockBatch:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			case 3:
				close(allCancelEntered)
				select {
				case <-blockAllCancelBatch:
					return nil
				case <-ctx.Done():
					close(batchCtxCanceled)
					return ctx.Err()
				}
			}
			return nil
		})

		done1 := make(chan struct{})
		go func() {
			defer close(done1)
			res, _ := client.EndpointsByTargetsInto(context.Background(), remoteGroups[0:1], nil, nil)
			require.Len(t, res, 1)
			require.NoError(t, res[0].Err)
		}()
		<-firstEntered

		// Caller A and Caller B hit remoteCoalesceMaxWaiters=2 and flush immediately into call #2.
		ctxA, cancelA := context.WithCancel(context.Background())
		groupA := []presence.EndpointLookupGroup{{
			Target: remoteGroups[1].Target,
			UIDs:   append([]string(nil), remoteGroups[1].UIDs...),
		}}
		dstResA := make([]presence.EndpointLookupResult, 0, 1)
		dstRtA := make([]presence.Route, 0, 2)
		doneA := make(chan error, 1)
		go func() {
			res, _ := client.EndpointsByTargetsInto(ctxA, groupA, dstResA, dstRtA)
			var gotErr error
			if len(res) == 1 {
				gotErr = res[0].Err
			}
			// Mutate input & output buffers immediately after cancel return to expose any race.
			groupA[0].UIDs[0] = "recycled-uid"
			dstResA = append(dstResA[:0], presence.EndpointLookupResult{Err: errors.New("recycled")})
			dstRtA = append(dstRtA[:0], presence.Route{UID: "recycled"})
			doneA <- gotErr
		}()

		doneB := make(chan []presence.EndpointLookupResult, 1)
		go func() {
			res, _ := client.EndpointsByTargetsInto(context.Background(), remoteGroups[2:3], nil, nil)
			doneB <- res
		}()

		select {
		case <-batchEntered:
		case <-time.After(2 * time.Second):
			t.Fatal("coalesced batch #2 did not enter CallRPC")
		}

		// Cancel Caller A mid-flight: must wake immediately without canceling Caller B.
		cancelAStart := time.Now()
		cancelA()
		select {
		case errA := <-doneA:
			require.Less(t, time.Since(cancelAStart), 80*time.Millisecond)
			require.ErrorIs(t, errA, context.Canceled)
		case <-time.After(1 * time.Second):
			t.Fatal("mid-flight canceled caller A did not wake promptly")
		}

		// Unblock batch #2 and confirm live sibling B succeeds.
		closeBlockBatch()
		select {
		case resB := <-doneB:
			require.Len(t, resB, 1)
			require.NoError(t, resB[0].Err)
			require.Equal(t, remoteGroups[2].UIDs[0], resB[0].Routes[0].UID)
		case <-time.After(2 * time.Second):
			t.Fatal("live sibling B did not complete")
		}

		// Sub-case C: while call #1 is still in flight, join 2 new callers into call #3
		// and cancel BOTH mid-flight -> shared batchCtx must cancel immediately.
		ctxC, cancelC := context.WithCancel(context.Background())
		ctxD, cancelD := context.WithCancel(context.Background())
		doneC := make(chan []presence.EndpointLookupResult, 1)
		doneD := make(chan []presence.EndpointLookupResult, 1)
		go func() {
			res, _ := client.EndpointsByTargetsInto(ctxC, remoteGroups[1:2], nil, nil)
			doneC <- res
		}()
		go func() {
			res, _ := client.EndpointsByTargetsInto(ctxD, remoteGroups[3:4], nil, nil)
			doneD <- res
		}()
		select {
		case <-allCancelEntered:
		case <-time.After(2 * time.Second):
			t.Fatal("coalesced batch #3 did not enter CallRPC")
		}

		cancelC()
		cancelD()
		select {
		case <-batchCtxCanceled:
		case <-time.After(500 * time.Millisecond):
			t.Fatal("shared batchCtx was not canceled when all joined callers canceled")
		}
		resC := <-doneC
		resD := <-doneD
		require.ErrorIs(t, resC[0].Err, context.Canceled)
		require.ErrorIs(t, resD[0].Err, context.Canceled)

		closeBlockFirst()
		<-done1
	})

	t.Run("early_flush_on_caps_and_oversized_solo_bypass", func(t *testing.T) {
		baseClient, baseNode, allGroups := setupThreeNodePresenceClient(t, 2, 6)
		node := newInterceptPresenceNode(baseNode)
		client := NewPresenceAuthorityClient(node, baseClient.local)
		defer client.Close()
		client.remoteCoalesceWindow = 500 * time.Millisecond
		client.remoteCoalesceMaxGroups = 3
		client.remoteCoalesceMaxUIDs = 6
		client.remoteCoalesceMaxWaiters = 3

		var remoteGroups []presence.EndpointLookupGroup
		for _, g := range allGroups {
			if g.Target.LeaderNodeID == 2 {
				remoteGroups = append(remoteGroups, g)
			}
		}

		firstStarted := make(chan struct{})
		releaseFirst := make(chan struct{})
		var releaseFirstOnce sync.Once
		closeReleaseFirst := func() { releaseFirstOnce.Do(func() { close(releaseFirst) }) }
		defer closeReleaseFirst()

		var firstOnce sync.Once
		node.setHook(func(ctx context.Context, nodeID uint64, _ []byte) error {
			entered := false
			firstOnce.Do(func() {
				entered = true
				close(firstStarted)
			})
			if entered {
				select {
				case <-releaseFirst:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		})

		doneFirst := make(chan struct{})
		go func() {
			defer close(doneFirst)
			res, _ := client.EndpointsByTargetsInto(context.Background(), remoteGroups[0:1], nil, nil)
			require.NoError(t, res[0].Err)
		}()
		<-firstStarted

		earlyStart := time.Now()
		var wg sync.WaitGroup
		for i := 1; i <= 3; i++ {
			idx := i
			wg.Add(1)
			go func() {
				defer wg.Done()
				res, _ := client.EndpointsByTargetsInto(context.Background(), remoteGroups[idx:idx+1], nil, nil)
				require.Len(t, res, 1)
				require.NoError(t, res[0].Err)
				require.Equal(t, remoteGroups[idx].UIDs[0], res[0].Routes[0].UID)
			}()
		}
		wg.Wait()
		require.Less(t, time.Since(earlyStart), 150*time.Millisecond,
			"reaching maxWaiters/maxGroups must flush immediately without waiting for coalesce window")

		oversizeStart := time.Now()
		res, _ := client.EndpointsByTargetsInto(context.Background(), remoteGroups[0:4], nil, nil)
		require.Less(t, time.Since(oversizeStart), 150*time.Millisecond,
			"oversized single caller must bypass collecting window immediately")
		require.Len(t, res, 4)
		for i := range res {
			require.NoError(t, res[i].Err)
		}

		closeReleaseFirst()
		<-doneFirst
	})

	t.Run("panic_containment_and_zero_leaks_under_synctest_without_close", func(t *testing.T) {
		baseClient, baseNode, allGroups := setupThreeNodePresenceClient(t, 2, 4)
		node := newInterceptPresenceNode(baseNode)
		client := NewPresenceAuthorityClient(node, baseClient.local)
		defer client.Close()
		client.remoteCoalesceWindow = 10 * time.Millisecond
		client.remoteCoalesceMaxWaiters = 2

		var remoteGroups []presence.EndpointLookupGroup
		for _, g := range allGroups {
			if g.Target.LeaderNodeID == 2 {
				remoteGroups = append(remoteGroups, g)
			}
		}

		firstStarted := make(chan struct{})
		releaseFirst := make(chan struct{})
		var releaseFirstOnce sync.Once
		closeReleaseFirst := func() { releaseFirstOnce.Do(func() { close(releaseFirst) }) }
		defer closeReleaseFirst()

		var firstOnce sync.Once
		node.setHook(func(ctx context.Context, nodeID uint64, _ []byte) error {
			entered := false
			firstOnce.Do(func() {
				entered = true
				close(firstStarted)
			})
			if entered {
				select {
				case <-releaseFirst:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		})
		doneFirst := make(chan struct{})
		go func() {
			defer close(doneFirst)
			_, _ = client.EndpointsByTargetsInto(context.Background(), remoteGroups[0:1], nil, nil)
		}()
		<-firstStarted

		baseNode.panicNode = 2
		var wg sync.WaitGroup
		res1Ch := make(chan []presence.EndpointLookupResult, 1)
		res2Ch := make(chan []presence.EndpointLookupResult, 1)
		wg.Add(2)
		go func() {
			defer wg.Done()
			res, _ := client.EndpointsByTargetsInto(context.Background(), remoteGroups[1:2], nil, nil)
			res1Ch <- res
		}()
		go func() {
			defer wg.Done()
			res, _ := client.EndpointsByTargetsInto(context.Background(), remoteGroups[2:3], nil, nil)
			res2Ch <- res
		}()
		wg.Wait()
		res1 := <-res1Ch
		res2 := <-res2Ch
		require.ErrorIs(t, res1[0].Err, errPresenceEndpointLookupPanic)
		require.ErrorIs(t, res2[0].Err, errPresenceEndpointLookupPanic)

		baseNode.panicNode = 0
		closeReleaseFirst()
		<-doneFirst

		okRes, _ := client.EndpointsByTargetsInto(context.Background(), remoteGroups[1:2], nil, nil)
		require.Len(t, okRes, 1)
		require.NoError(t, okRes[0].Err)

		// Leak check under testing/synctest WITHOUT calling client.Close().
		synctest.Test(t, func(t *testing.T) {
			stClient, stNode, stGroups := setupThreeNodePresenceClient(t, 2, 4)
			stIntercept := newInterceptPresenceNode(stNode)
			c := NewPresenceAuthorityClient(stIntercept, stClient.local)
			c.remoteCoalesceWindow = 4 * time.Millisecond

			var stRemote []presence.EndpointLookupGroup
			for _, g := range stGroups {
				if g.Target.LeaderNodeID == 2 {
					stRemote = append(stRemote, g)
				}
			}

			gateStarted := make(chan struct{})
			gateRelease := make(chan struct{})
			var gateOnce sync.Once
			stIntercept.setHook(func(ctx context.Context, nodeID uint64, _ []byte) error {
				entered := false
				gateOnce.Do(func() {
					entered = true
					close(gateStarted)
				})
				if entered {
					select {
					case <-gateRelease:
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				return nil
			})

			var swg sync.WaitGroup
			swg.Add(1)
			go func() {
				defer swg.Done()
				res, _ := c.EndpointsByTargetsInto(context.Background(), stRemote[0:1], nil, nil)
				require.NoError(t, res[0].Err)
			}()
			<-gateStarted

			swg.Add(2)
			for i := 1; i <= 2; i++ {
				idx := i
				go func() {
					defer swg.Done()
					res, _ := c.EndpointsByTargetsInto(context.Background(), stRemote[idx:idx+1], nil, nil)
					require.NoError(t, res[0].Err)
				}()
			}

			synctest.Wait()
			time.Sleep(10 * time.Millisecond)
			close(gateRelease)
			swg.Wait()

			// Advance past worker idle TTL without calling Close(); synctest requires zero leaked goroutines/timers.
			time.Sleep(presenceBucketWorkerIdleTTL + time.Second)
			synctest.Wait()
			require.Equal(t, int32(0), c.bucketWorkerActive.Load())
		})
	})
}
