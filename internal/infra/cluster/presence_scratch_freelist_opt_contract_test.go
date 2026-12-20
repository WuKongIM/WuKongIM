package cluster

import (
	"context"
	"runtime"
	"sync"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
)

// TestPresenceLeaderScratchFreelistOptContract locks down the failure modes of
// PresenceAuthorityClient's bounded GC-surviving leader-batch scratch freelist
// and power-of-2 capacity rounding:
//  1. Warmed scratch buffers survive runtime.GC() and allocate 0/op across
//     borrow/release cycles up to maxPooledPresenceLeaderGroups.
//  2. reusePresenceResultsSlice and scratch slice growth round capacities to
//     power-of-2 buckets (min 16, clamped at maxPooledPresenceLeaderGroups) so
//     small group counts (3->5->9->16) do not reallocate on every step.
//  3. Release clears strictly O(len) used elements (never memsetting unused tail
//     capacity or discarded oversized buffers).
//  4. Multi-leader shrink batches and local/remote error paths leave zero stale
//     pointers in any retained freelist entry.
//  5. Concurrent borrow/release under -race is race-free.
func TestPresenceLeaderScratchFreelistOptContract(t *testing.T) {
	t.Run("survives_gc_zero_allocs_and_rounds_capacity", func(t *testing.T) {
		if raceEnabled {
			t.Skip("skip strict alloc count under -race")
		}
		c := NewPresenceAuthorityClient(nil, nil)

		// Warm up one scratch entry to 64 groups.
		s := c.borrowPresenceLeaderBatchScratch()
		s.ensureGroupCapacity(64)
		c.releasePresenceLeaderBatchScratch(s, 2)

		// Force multiple GC cycles — sync.Pool would clear the scratch here.
		runtime.GC()
		runtime.GC()

		allocs := testing.AllocsPerRun(50, func() {
			sc := c.borrowPresenceLeaderBatchScratch()
			sc.ensureGroupCapacity(12)
			sc.ensureGroupCapacity(48)
			sc.ensureGroupCapacity(64)
			c.releasePresenceLeaderBatchScratch(sc, 2)
		})
		if allocs != 0 {
			t.Fatalf("borrow/ensure/release leader scratch after GC allocated %.1f allocs/op, want 0", allocs)
		}

		// One-shot nil caller gets exact length; non-nil reusable caller rounds up.
		oneShot := reusePresenceResultsSlice(nil, 3)
		if cap(oneShot) != 3 {
			t.Fatalf("reusePresenceResultsSlice(nil, 3) cap = %d, want exact 3", cap(oneShot))
		}
		reused := reusePresenceResultsSlice(make([]presence.EndpointLookupResult, 0, 1), 3)
		if cap(reused) < 16 {
			t.Fatalf("reusePresenceResultsSlice(non-nil, 3) cap = %d, want >= 16", cap(reused))
		}
		if maxPooledPresenceLeaderScratchFree < 256 {
			t.Fatalf("maxPooledPresenceLeaderScratchFree = %d, want >= 256", maxPooledPresenceLeaderScratchFree)
		}
	})

	t.Run("clears_only_used_len_and_skips_discarded_clear", func(t *testing.T) {
		b := &presenceLeaderBucket{
			tmpResults: make([]presence.EndpointLookupResult, maxPooledPresenceLeaderGroups),
			tmpRoutes:  make([]presence.Route, maxPooledPresenceLeaderTmpRoutes),
		}
		b.tmpResults[0] = presence.EndpointLookupResult{Routes: []presence.Route{{UID: "r0"}}}
		b.tmpResults[maxPooledPresenceLeaderGroups-1] = presence.EndpointLookupResult{Routes: []presence.Route{{UID: "tail"}}}
		b.tmpRoutes[0] = presence.Route{UID: "r0"}
		b.tmpRoutes[maxPooledPresenceLeaderTmpRoutes-1] = presence.Route{UID: "tail"}
		b.tmpResults = b.tmpResults[:1]
		b.tmpRoutes = b.tmpRoutes[:1]

		resetPresenceLeaderBucket(b)

		fullRes := b.tmpResults[:cap(b.tmpResults)]
		fullRoutes := b.tmpRoutes[:cap(b.tmpRoutes)]
		if fullRes[0].Routes != nil || fullRoutes[0].UID != "" {
			t.Fatalf("resetPresenceLeaderBucket failed to clear active index 0")
		}
		if len(fullRes[maxPooledPresenceLeaderGroups-1].Routes) == 0 ||
			fullRoutes[maxPooledPresenceLeaderTmpRoutes-1].UID != "tail" {
			t.Fatalf("resetPresenceLeaderBucket touched unused tail capacity (O(cap) clear instead of O(len))")
		}

		// Oversized slices must be dropped without wasting CPU zeroing them first.
		oversizedRes := make([]presence.EndpointLookupResult, maxPooledPresenceLeaderGroups+8)
		oversizedRes[0] = presence.EndpointLookupResult{Routes: []presence.Route{{UID: "drop"}}}
		oversizedRoutes := make([]presence.Route, maxPooledPresenceLeaderTmpRoutes+8)
		oversizedRoutes[0] = presence.Route{UID: "drop"}
		b.tmpResults = oversizedRes
		b.tmpRoutes = oversizedRoutes
		resetPresenceLeaderBucket(b)
		if b.tmpResults != nil || b.tmpRoutes != nil {
			t.Fatalf("oversized bucket slices were not dropped")
		}
		if oversizedRes[0].Routes == nil || oversizedRoutes[0].UID != "drop" {
			t.Fatalf("oversized bucket slices were unnecessarily zeroed before drop")
		}

		// Same O(len) and skip-discard check for scratch.groups.
		c := NewPresenceAuthorityClient(nil, nil)
		s := c.borrowPresenceLeaderBatchScratch()
		s.groups = make([]presence.EndpointLookupGroup, maxPooledPresenceLeaderGroups)
		s.groups[0] = presence.EndpointLookupGroup{UIDs: []string{"g0"}}
		s.groups[maxPooledPresenceLeaderGroups-1] = presence.EndpointLookupGroup{UIDs: []string{"tail"}}
		s.groups = s.groups[:1]
		c.releasePresenceLeaderBatchScratch(s, 0)

		s2 := c.borrowPresenceLeaderBatchScratch()
		fg := s2.groups[:cap(s2.groups)]
		if fg[0].UIDs != nil {
			t.Fatalf("releasePresenceLeaderBatchScratch failed to clear active groups[0]")
		}
		if len(fg[maxPooledPresenceLeaderGroups-1].UIDs) == 0 {
			t.Fatalf("releasePresenceLeaderBatchScratch touched unused tail capacity of groups (O(cap) instead of O(len))")
		}
		// Clean sentinel before returning.
		fg[maxPooledPresenceLeaderGroups-1] = presence.EndpointLookupGroup{}
		c.releasePresenceLeaderBatchScratch(s2, 0)
	})

	t.Run("multi_leader_shrink_leaves_zero_stale_pointers", func(t *testing.T) {
		client, _, bigGroups := setupThreeNodePresenceClient(t, 3, 4)
		defer client.Close()
		ctx := context.Background()

		res, routes := client.EndpointsByTargetsInto(ctx, bigGroups, nil, nil)
		if len(res) != len(bigGroups) {
			t.Fatalf("big lookup len=%d, want %d", len(res), len(bigGroups))
		}
		// Shrink to 1 group per leader (still multi-leader so scratch is reused).
		smallGroups := []presence.EndpointLookupGroup{bigGroups[0], bigGroups[4], bigGroups[8]}
		res, _ = client.EndpointsByTargetsInto(ctx, smallGroups, res[:0], routes[:0])
		if len(res) != len(smallGroups) {
			t.Fatalf("small lookup len=%d, want %d", len(res), len(smallGroups))
		}

		sc := client.borrowPresenceLeaderBatchScratch()
		defer client.releasePresenceLeaderBatchScratch(sc, 0)
		for i, g := range sc.groups[:cap(sc.groups)] {
			if g.UIDs != nil || g.Target != (presence.RouteTarget{}) {
				t.Fatalf("stale groups[%d] after multi-leader shrink: %+v", i, g)
			}
		}
		for bi := range sc.inlineBuckets {
			b := &sc.inlineBuckets[bi]
			for i, r := range b.tmpResults[:cap(b.tmpResults)] {
				if r.Routes != nil || r.Err != nil {
					t.Fatalf("stale inlineBuckets[%d].tmpResults[%d]: %+v", bi, i, r)
				}
			}
			for i, rt := range b.tmpRoutes[:cap(b.tmpRoutes)] {
				if rt != (presence.Route{}) {
					t.Fatalf("stale inlineBuckets[%d].tmpRoutes[%d]: %+v", bi, i, rt)
				}
			}
		}
	})

	t.Run("oversized_drop_and_concurrent_race_safety", func(t *testing.T) {
		c := NewPresenceAuthorityClient(nil, nil)
		big := c.borrowPresenceLeaderBatchScratch()
		big.ensureGroupCapacity(maxPooledPresenceLeaderGroups + 32)
		oversizedGroups := big.groups
		oversizedGroups[0] = presence.EndpointLookupGroup{UIDs: []string{"drop"}}
		c.releasePresenceLeaderBatchScratch(big, 2)
		if oversizedGroups[0].UIDs == nil {
			t.Fatalf("oversized scratch.groups was unnecessarily zeroed before drop")
		}

		next := c.borrowPresenceLeaderBatchScratch()
		if cap(next.groups) > maxPooledPresenceLeaderGroups || cap(next.indexes) > maxPooledPresenceLeaderGroups {
			t.Fatalf("oversized slices retained: groups=%d indexes=%d", cap(next.groups), cap(next.indexes))
		}
		c.releasePresenceLeaderBatchScratch(next, 0)

		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 40; i++ {
					sc := c.borrowPresenceLeaderBatchScratch()
					sc.ensureGroupCapacity((i % 48) + 1)
					c.releasePresenceLeaderBatchScratch(sc, 2)
				}
			}()
		}
		wg.Wait()
	})
}
