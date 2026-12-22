package channelappend

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"testing"
)

type staticSingleChannelResolver struct {
	target AuthorityTarget
	err    error
}

func (s *staticSingleChannelResolver) ResolveAppendAuthority(_ context.Context, _ ChannelID) (AuthorityTarget, error) {
	return s.target, s.err
}

// TestRouterResolveSingleChannelAndLargeBackingOptContract defines all failure
// modes for the Router.resolvePending single-channel fast path and expanded
// medium/large recipientPlanBacking pooling before implementation:
//  1. Single-channel multi-item resolvePending skips map/channelOrder/resolved
//     allocations while preserving exact error, retry, ErrAppendNotSubmitted,
//     and multi-channel deterministic grouping semantics.
//  2. mediumPlanBackingFreelist retains 128 concurrent medium backings across GC.
//  3. largePlanBackingFreelist retains 16 concurrent large backings across GC
//     and spills bursts > 16 into largePlanBackingPool cleanly under -race.
func TestRouterResolveSingleChannelAndLargeBackingOptContract(t *testing.T) {
	t.Run("resolve_pending_single_channel_fast_path", func(t *testing.T) {
		target := AuthorityTarget{
			ChannelID:    ChannelID{ID: "grp-single", Type: 2},
			ChannelKey:   "2:grp-single",
			LeaderNodeID: 1,
			LeaderEpoch:  3,
			Epoch:        2,
		}
		r := NewRouter(RouterOptions{
			LocalNodeID: 1,
			Resolver:    &staticSingleChannelResolver{target: target},
		})

		const n = 4
		items := make([]SendBatchItem, n)
		routeChannels := make([]ChannelID, n)
		pending := make([]int, n)
		for i := range n {
			items[i] = SendBatchItem{
				Context: context.Background(),
				Command: SendCommand{
					ChannelID:   "grp-single",
					ChannelType: 2,
					Payload:     []byte("hi"),
				},
			}
			routeChannels[i] = target.ChannelID
			pending[i] = i
		}
		results := make([]SendBatchItemResult, n)
		attempts := make([]int, n)

		groups, nextPending := r.resolvePending(items, routeChannels, results, pending, attempts)
		if len(nextPending) != 0 || len(groups) != 1 || len(groups[0].indexes) != n || len(groups[0].items) != n {
			t.Fatalf("unexpected resolvePending result: groups=%+v nextPending=%v", groups, nextPending)
		}

		// Single-channel batch must avoid indexesByChannel map + channelOrder +
		// resolved + append-growth allocations (<= 3 allocs for groups/indexes/items).
		if !raceEnabled {
			allocs := testing.AllocsPerRun(200, func() {
				clear(attempts)
				clear(results)
				g, np := r.resolvePending(items, routeChannels, results, pending, attempts)
				if len(g) != 1 || len(np) != 0 {
					t.Fatalf("unexpected g=%d np=%d", len(g), len(np))
				}
			})
			if allocs > 4 {
				t.Fatalf("single-channel resolvePending(%d items) allocs = %.1f/op, want <= 4 (no map/channelOrder/resolved)", n, allocs)
			}
		}

		// Verify ErrAppendNotSubmitted retry error path on single-channel fast path.
		retryErr := errors.Join(ErrAppendNotSubmitted, ErrRouteNotReady)
		rFail := NewRouter(RouterOptions{
			LocalNodeID:      1,
			Resolver:         &staticSingleChannelResolver{err: retryErr},
			MaxRouteAttempts: 2,
		})
		clear(attempts)
		clear(results)
		gFail, npFail := rFail.resolvePending(items, routeChannels, results, pending, attempts)
		if len(gFail) != 0 || len(npFail) != n {
			t.Fatalf("retryable single-channel resolve got groups=%d nextPending=%d, want 0 and %d", len(gFail), len(npFail), n)
		}
	})

	t.Run("expanded_medium_and_large_plan_backing_pools", func(t *testing.T) {
		if mediumPlanBackingSlots < 128 {
			t.Fatalf("mediumPlanBackingSlots = %d, want >= 128", mediumPlanBackingSlots)
		}
		if largePlanBackingSlots < 16 {
			t.Fatalf("largePlanBackingSlots = %d, want >= 16", largePlanBackingSlots)
		}

		// 128 concurrent medium backings survive GC.
		med := make([]*recipientPlanBacking, 128)
		for i := range med {
			med[i] = acquireRecipientPlanBacking(64)
			med[i].refs.Store(1)
		}
		for _, b := range med {
			b.Release()
		}
		runtime.GC()
		mediumPlanBackingFreelist.mu.Lock()
		medCount := mediumPlanBackingFreelist.count
		mediumPlanBackingFreelist.mu.Unlock()
		if medCount < 128 {
			t.Fatalf("mediumPlanBackingFreelist.count after GC = %d, want 128", medCount)
		}

		// 16 concurrent large backings survive GC, and a burst of 24 reuses the
		// overflow sync.Pool cleanly under -race.
		large := make([]*recipientPlanBacking, 24)
		for i := range large {
			large[i] = acquireRecipientPlanBacking(2048)
			if !large[i].largeTier || len(large[i].recipients) != 2048 {
				t.Fatalf("large[%d] invalid: largeTier=%v len=%d", i, large[i].largeTier, len(large[i].recipients))
			}
			large[i].refs.Store(1)
		}
		for _, b := range large {
			b.Release()
		}
		runtime.GC()
		largePlanBackingFreelist.mu.Lock()
		largeCount := largePlanBackingFreelist.count
		largePlanBackingFreelist.mu.Unlock()
		if largeCount < 16 {
			t.Fatalf("largePlanBackingFreelist.count after GC = %d, want 16", largeCount)
		}

		// Concurrent burst > 16 large plans under -race.
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range 10 {
					b := acquireRecipientPlanBacking(1500)
					b.refs.Store(1)
					b.Release()
				}
			}()
		}
		wg.Wait()
	})
}
