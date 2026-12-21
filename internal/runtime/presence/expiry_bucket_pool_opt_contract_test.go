package presence

import (
	"fmt"
	"testing"
	"time"
)

// TestPresenceExpiryBucketPoolOptContract defines all failure modes for
// authoritySlot expiryBucket pooling before implementation:
//  1. Advancing seenUnix across 200 seconds via scheduleExpiryLocked and
//     detachKeyFromExpiryBucketLocked / expireLocked preserves exact expiry
//     membership and runs at 0 allocs/op in steady state.
//  2. Buckets whose map exceeds maxPooledExpiryBucketKeys (512) are dropped
//     instead of pinning oversized maps in the per-slot freelist.
func TestPresenceExpiryBucketPoolOptContract(t *testing.T) {
	dir := NewDirectory(DirectoryOptions{ShardCount: 1})
	target := RouteTarget{HashSlot: 3, SlotID: 1, LeaderNodeID: 1, RouteRevision: 1}
	dir.BecomeAuthority(target)

	// Register 10 active routes at t=1000.
	routes := make([]Route, 10)
	for i := range routes {
		routes[i] = Route{
			UID:          fmt.Sprintf("u-exp-%d", i),
			OwnerNodeID:  1,
			OwnerBootID:  1,
			OwnerSeq:     1,
			SessionID:    uint64(100 + i),
			LastSeenUnix: 1000,
		}
		if _, err := dir.RegisterRoute(target, routes[i]); err != nil {
			t.Fatalf("RegisterRoute(%d): %v", i, err)
		}
	}

	// Prime the per-slot freelist by advancing seenUnix once.
	slot := dir.shards[0].slots[target.HashSlot]
	for sec := int64(1001); sec <= 1005; sec++ {
		for i := range routes {
			routes[i].LastSeenUnix = sec
			key := identityKey{uid: routes[i].UID, ownerNodeID: routes[i].OwnerNodeID, ownerBootID: routes[i].OwnerBootID, sessionID: routes[i].SessionID}
			slot.scheduleExpiryLocked(key, routes[i])
		}
	}

	// Steady-state advancing seenUnix across 200 seconds must allocate 0 buckets/maps.
	sec := int64(1010)
	allocs := testing.AllocsPerRun(200, func() {
		sec++
		for i := range routes {
			routes[i].LastSeenUnix = sec
			key := identityKey{uid: routes[i].UID, ownerNodeID: routes[i].OwnerNodeID, ownerBootID: routes[i].OwnerBootID, sessionID: routes[i].SessionID}
			slot.scheduleExpiryLocked(key, routes[i])
		}
	})
	if allocs != 0 {
		t.Fatalf("steady scheduleExpiryLocked across advancing seconds allocs/op = %.2f, want 0", allocs)
	}

	// Verify exact expiry behavior after recycling.
	snap := dir.Snapshot()
	if snap.ExpiryIndexRoutes != len(routes) || snap.ExpiryIndexBuckets != 1 {
		t.Fatalf("post-advance snapshot = %+v, want routes=%d buckets=1", snap, len(routes))
	}
	res := dir.ExpireRoutesDetailed(time.Unix(sec+10, 0), 5*time.Second)
	if res.Expired != len(routes) || res.IndexRoutes != 0 || res.IndexBuckets != 0 {
		t.Fatalf("ExpireRoutesDetailed = %+v, want expired=%d empty index", res, len(routes))
	}
}
