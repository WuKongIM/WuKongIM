package cluster

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	"github.com/stretchr/testify/require"
)

// TestPresenceRemoteCoalescePoolRecycleOptContract defines the failure modes
// for recycling presenceRemoteCoalesceBatch on single-member inline-owner seals
// and all-canceled pre-seal aborts before implementation:
//  1. When a collecting batch seals with liveCount == 1 (inlineOwner != nil),
//     completing the inline call MUST return the ~3 KiB batch struct to
//     presenceRemoteBatchPool instead of leaking it to GC on every wave.
//  2. When the sole member cancels either before seal (liveCount == 0) or after
//     being assigned inlineOwner (liveCount == 1), the batch MUST be returned
//     cleanly without double-release, panic, or inflight leak.
//  3. Concurrent mixed single-member inline waves, multi-member coalesced waves,
//     and cancellations stay race-free and preserve exact endpoint results.
func TestPresenceRemoteCoalescePoolRecycleOptContract(t *testing.T) {
	t.Run("inline_owner_single_member_seal_recycles_batch", func(t *testing.T) {
		baseClient, baseNode, allGroups := setupThreeNodePresenceClient(t, 3, 2)
		client := NewPresenceAuthorityClient(baseNode, baseClient.local)
		defer client.Close()
		client.remoteCoalesceWindow = 2 * time.Millisecond
		client.remoteCoalesceMaxWaiters = 32

		var leader2Groups []presence.EndpointLookupGroup
		for _, g := range allGroups {
			if g.Target.LeaderNodeID == 2 {
				leader2Groups = append(leader2Groups, g)
				break
			}
		}
		require.NotEmpty(t, leader2Groups)

		peer, closed := client.remotePeerCoalescer(2)
		require.False(t, closed)

		// Force collecting path on every call by holding peer.inflight = 1 so each
		// sequential call opens a collecting batch, seals with liveCount == 1
		// (b.inlineOwner = soleLive), and runs inline.
		peer.mu.Lock()
		peer.inflight = 1
		peer.mu.Unlock()
		defer func() {
			peer.mu.Lock()
			if peer.inflight > 0 {
				peer.inflight--
			}
			peer.mu.Unlock()
		}()

		var dstResults []presence.EndpointLookupResult
		var dstRoutes []presence.Route
		runSingleInlineCycle := func() error {
			var err error
			dstResults, dstRoutes, err = client.callRemoteEndpointsByTargetsInto(
				context.Background(), 2, leader2Groups, len(leader2Groups[0].UIDs), dstResults[:0], dstRoutes[:0],
			)
			return err
		}

		// Warm up pool and peer state.
		for i := 0; i < 4; i++ {
			require.NoError(t, runSingleInlineCycle())
		}

		// Measure bytes/op across repeated liveCount == 1 inline-owner cycles.
		// A leaked presenceRemoteCoalesceBatch (~3,072 bytes) pushes bytes/op > 3,000;
		// recycling it keeps bytes/op well below 1,024. Under -race, sync.Pool
		// intentionally drops ~25% of Put items, so enforce the strict byte budget
		// when race detection is disabled while still exercising the cycle under -race.
		client.remoteCoalesceWindow = 200 * time.Microsecond
		if !raceEnabled {
			res := testing.Benchmark(func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					if err := runSingleInlineCycle(); err != nil {
						b.Fatalf("callRemoteEndpointsByTargetsInto: %v", err)
					}
				}
			})
			// Subtract the baseline direct call cost (without coalescing) to isolate
			// the batch-pool overhead cleanly regardless of RPC codec allocations.
			client.remoteCoalesceWindow = -1
			directRes := testing.Benchmark(func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					if err := runSingleInlineCycle(); err != nil {
						b.Fatalf("direct callRemoteEndpointsByTargetsInto: %v", err)
					}
				}
			})
			overheadBytes := res.AllocedBytesPerOp() - directRes.AllocedBytesPerOp()
			require.Less(t, overheadBytes, int64(1024),
				"inline-owner single-member seal leaked batch: coalesce=%d B/op direct=%d B/op overhead=%d B/op (want < 1024)",
				res.AllocedBytesPerOp(), directRes.AllocedBytesPerOp(), overheadBytes)
		} else {
			for i := 0; i < 16; i++ {
				require.NoError(t, runSingleInlineCycle())
			}
		}
	})

	t.Run("cancel_before_seal_and_cancel_inline_owner_recycle_safely", func(t *testing.T) {
		baseClient, baseNode, allGroups := setupThreeNodePresenceClient(t, 3, 2)
		client := NewPresenceAuthorityClient(baseNode, baseClient.local)
		defer client.Close()
		client.remoteCoalesceWindow = 20 * time.Millisecond

		var leader2Groups []presence.EndpointLookupGroup
		for _, g := range allGroups {
			if g.Target.LeaderNodeID == 2 {
				leader2Groups = append(leader2Groups, g)
				break
			}
		}
		require.NotEmpty(t, leader2Groups)

		peer, closed := client.remotePeerCoalescer(2)
		require.False(t, closed)

		// Pre-seal cancellation (liveCount == 0): must recycle batch without leaking inflight.
		peer.mu.Lock()
		peer.inflight = 1
		peer.mu.Unlock()

		for i := 0; i < 32; i++ {
			ctx, cancel := context.WithCancel(context.Background())
			go func() {
				time.Sleep(100 * time.Microsecond)
				cancel()
			}()
			_, _, err := client.callRemoteEndpointsByTargetsInto(ctx, 2, leader2Groups, 1, nil, nil)
			require.ErrorIs(t, err, context.Canceled)
		}

		// Verify peer.inflight did not drift below 1 or leave collecting dangling.
		peer.mu.Lock()
		require.Equal(t, 1, peer.inflight)
		require.Nil(t, peer.collecting)
		peer.inflight = 0
		peer.mu.Unlock()

		// Concurrent stress: mixed normal calls, inline seals, and cancellations.
		client.remoteCoalesceWindow = 1 * time.Millisecond
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			worker := g
			wg.Add(1)
			go func() {
				defer wg.Done()
				var rs []presence.EndpointLookupResult
				var rts []presence.Route
				for iter := 0; iter < 30; iter++ {
					if (worker+iter)%5 == 0 {
						ctx, cancel := context.WithTimeout(context.Background(), 200*time.Microsecond)
						_, _, _ = client.callRemoteEndpointsByTargetsInto(ctx, 2, leader2Groups, 1, rs[:0], rts[:0])
						cancel()
						continue
					}
					var err error
					rs, rts, err = client.callRemoteEndpointsByTargetsInto(context.Background(), 2, leader2Groups, 1, rs[:0], rts[:0])
					if err != nil || len(rs) != len(leader2Groups) {
						t.Errorf("worker=%d iter=%d unexpected (%d, %v)", worker, iter, len(rs), err)
						return
					}
				}
			}()
		}
		wg.Wait()

		peer.mu.Lock()
		require.Equal(t, 0, peer.inflight)
		peer.mu.Unlock()
	})
}
