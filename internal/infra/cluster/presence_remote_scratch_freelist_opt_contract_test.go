package cluster

import (
	"runtime"
	"sync"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
)

// TestPresenceRemoteScratchFreelistOptContract defines all failure modes for Target 6:
//  1. presenceRemoteBatchScratch survives runtime.GC() in a bounded GC-surviving
//     freelist with 0 allocs/op on steady acquire/release.
//  2. sealRemoteCoalesceBatchLocked grows scratch.groups and scratch.uids in
//     power-of-2 buckets (<= maxPooledRemoteBatch*) instead of exact lengths so
//     varying coalesced wave sizes (65 -> 90 -> 120) avoid step-reallocations.
//  3. Oversized slices (> maxPooledRemoteBatch*) are dropped on release and
//     retained slices have all references cleared.
//  4. Concurrent borrow/release passes cleanly under -race.
func TestPresenceRemoteScratchFreelistOptContract(t *testing.T) {
	t.Run("freelist_survives_gc_and_clears", func(t *testing.T) {
		sc := getPresenceRemoteBatchScratch()
		sc.groups = append(make([]presence.EndpointLookupGroup, 0, 64), presence.EndpointLookupGroup{UIDs: []string{"u"}})
		sc.uids = append(make([]string, 0, 256), "u-stale")
		putPresenceRemoteBatchScratch(sc)

		runtime.GC()
		runtime.GC()

		sc2 := getPresenceRemoteBatchScratch()
		if cap(sc2.uids) < 256 || cap(sc2.groups) < 64 {
			t.Fatalf("presenceRemoteBatchScratch lost capacity across GC: groupsCap=%d uidsCap=%d", cap(sc2.groups), cap(sc2.uids))
		}
		if sc2.uids[:cap(sc2.uids)][0] != "" {
			t.Fatalf("presenceRemoteBatchScratch.uids not cleared on release")
		}
		if len(sc2.groups[:cap(sc2.groups)][0].UIDs) != 0 {
			t.Fatalf("presenceRemoteBatchScratch.groups not cleared on release")
		}
		putPresenceRemoteBatchScratch(sc2)

		if !raceEnabled {
			allocs := testing.AllocsPerRun(50, func() {
				s := getPresenceRemoteBatchScratch()
				putPresenceRemoteBatchScratch(s)
			})
			if allocs != 0 {
				t.Fatalf("steady presenceRemoteBatchScratch allocs/op = %.2f, want 0", allocs)
			}
		}
	})

	t.Run("pow2_cap_helper_and_oversized_drop", func(t *testing.T) {
		if got := presenceRemoteScratchCap(65, 64, maxPooledRemoteBatchUIDs); got != 128 {
			t.Fatalf("presenceRemoteScratchCap(65) = %d, want 128", got)
		}
		if got := presenceRemoteScratchCap(129, 64, maxPooledRemoteBatchUIDs); got != 256 {
			t.Fatalf("presenceRemoteScratchCap(129) = %d, want 256", got)
		}
		if got := presenceRemoteScratchCap(maxPooledRemoteBatchUIDs+10, 64, maxPooledRemoteBatchUIDs); got != maxPooledRemoteBatchUIDs+10 {
			t.Fatalf("presenceRemoteScratchCap(over) = %d, want %d", got, maxPooledRemoteBatchUIDs+10)
		}

		big := getPresenceRemoteBatchScratch()
		big.uids = make([]string, 0, maxPooledRemoteBatchUIDs+16)
		big.groups = make([]presence.EndpointLookupGroup, 0, maxPooledRemoteBatchGroups+16)
		putPresenceRemoteBatchScratch(big)
		if big.uids != nil || big.groups != nil {
			t.Fatalf("oversized slices not dropped on release")
		}
	})

	t.Run("concurrent_freelist_race", func(t *testing.T) {
		var wg sync.WaitGroup
		for g := 0; g < 12; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 64; i++ {
					s := getPresenceRemoteBatchScratch()
					s.uids = append(s.uids, "u")
					putPresenceRemoteBatchScratch(s)
				}
			}()
		}
		wg.Wait()
	})
}
