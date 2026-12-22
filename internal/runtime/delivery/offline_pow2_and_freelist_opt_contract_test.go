package delivery

import (
	"fmt"
	"runtime"
	"sync"
	"testing"

	channelappendcontract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
)

// TestOfflinePow2AndFreelistOptContract defines all failure modes for Target 5:
//  1. appendOfflineUIDs with reuseScratch=true rounds capacity up to power-of-2
//     (>= 16, capped at maxPooledPlanResults) so growing recipient counts
//     (2 -> 8 -> 16, 17 -> 32) avoid step-reallocations.
//  2. appendOfflineUIDs with reuseScratch=false keeps exact/bounded non-pow2 sizing.
//  3. offlineDedupScratch and ownerPushScratch survive runtime.GC() in bounded
//     GC-surviving freelists with 0 allocs/op, clear state on return, and drop
//     oversized ownerPushScratch slices (> maxPooledOwnerPushRoutes).
//  4. Concurrent acquire/release passes cleanly under -race.
func TestOfflinePow2AndFreelistOptContract(t *testing.T) {
	t.Run("offline_init_cap_pow2_reuse_vs_exact", func(t *testing.T) {
		if got := offlineInitCap(2, 0, true); got != 16 {
			t.Fatalf("offlineInitCap(2, 0, true) = %d, want 16", got)
		}
		if got := offlineInitCap(17, 0, true); got != 32 {
			t.Fatalf("offlineInitCap(17, 0, true) = %d, want 32", got)
		}
		if got := offlineInitCap(maxPooledPlanResults+50, 0, true); got != maxPooledPlanResults {
			t.Fatalf("offlineInitCap(over, 0, true) = %d, want %d", got, maxPooledPlanResults)
		}
		// reuseScratch=false preserves legacy bounded cap behavior.
		if got := offlineInitCap(2, 0, false); got != 2 {
			t.Fatalf("offlineInitCap(2, 0, false) = %d, want 2", got)
		}

		// Verify growing target 2 -> 12 with reused slice does 0 reallocations after first.
		target2 := onlinedelivery.RecipientTargetBatch{
			Recipients: []channelappendcontract.Recipient{{UID: "u1"}, {UID: "u2"}},
		}
		target12 := onlinedelivery.RecipientTargetBatch{Recipients: make([]channelappendcontract.Recipient, 12)}
		for i := range target12.Recipients {
			target12.Recipients[i] = channelappendcontract.Recipient{UID: fmt.Sprintf("u-%02d", i)}
		}
		dedup := acquireOfflineDedupScratch()
		out := appendOfflineUIDs(nil, dedup, target2, nil, 2, "", true)
		putOfflineDedupScratch(dedup)
		if cap(out) != 16 {
			t.Fatalf("initial reused offline cap = %d, want 16", cap(out))
		}
		basePtr := &out[:cap(out)][0]

		dedup = acquireOfflineDedupScratch()
		out = appendOfflineUIDs(out[:0], dedup, target12, nil, 12, "", true)
		putOfflineDedupScratch(dedup)
		if len(out) != 12 {
			t.Fatalf("len(out) = %d, want 12", len(out))
		}
		if &out[:cap(out)][0] != basePtr {
			t.Fatalf("reused offline slice reallocated growing 2 -> 12 inside cap 16")
		}
	})

	t.Run("dedup_and_owner_push_freelists_survive_gc", func(t *testing.T) {
		d := acquireOfflineDedupScratch()
		d.add("u-1", nil)
		putOfflineDedupScratch(d)

		o := getOwnerPushScratch(32)
		o.pendings[0] = PendingRecvAck{UID: "u-stale"}
		putOwnerPushScratch(o)

		runtime.GC()
		runtime.GC()

		d2 := acquireOfflineDedupScratch()
		if len(d2.used) != 0 || d2.overflow != nil {
			t.Fatalf("offlineDedupScratch not reset on release")
		}
		putOfflineDedupScratch(d2)

		o2 := getOwnerPushScratch(32)
		if cap(o2.pendings) < 32 {
			t.Fatalf("ownerPushScratch lost capacity across GC: cap=%d", cap(o2.pendings))
		}
		if o2.pendings[0].UID != "" {
			t.Fatalf("ownerPushScratch.pendings not cleared on release")
		}
		putOwnerPushScratch(o2)

		if !raceEnabled {
			allocs := testing.AllocsPerRun(50, func() {
				ds := acquireOfflineDedupScratch()
				putOfflineDedupScratch(ds)
				os := getOwnerPushScratch(32)
				putOwnerPushScratch(os)
			})
			if allocs != 0 {
				t.Fatalf("steady-state dedup+ownerPush freelist allocs/op = %.2f, want 0", allocs)
			}
		}

		// Oversized ownerPushScratch drops slices > maxPooledOwnerPushRoutes.
		big := getOwnerPushScratch(maxPooledOwnerPushRoutes + 16)
		putOwnerPushScratch(big)
		if big.pendings != nil || big.tokens != nil {
			t.Fatalf("oversized ownerPushScratch slices not dropped on release")
		}
	})

	t.Run("concurrent_freelist_race", func(t *testing.T) {
		var wg sync.WaitGroup
		for g := 0; g < 12; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 64; i++ {
					ds := acquireOfflineDedupScratch()
					ds.add("u-a", nil)
					putOfflineDedupScratch(ds)
					os := getOwnerPushScratch(16)
					os.pendings[0] = PendingRecvAck{UID: "u-b"}
					putOwnerPushScratch(os)
				}
			}()
		}
		wg.Wait()
	})
}
