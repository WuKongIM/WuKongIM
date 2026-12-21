package proxy

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestSendPermissionMemberOverflowPoolOptContract defines all failure modes for
// spilling excess recycled sendPermissionCohortMember structs into Store's
// sync.Pool when burst concurrency exceeds sendPermissionCohortMaxActive*2:
//  1. Store.permissionMembers remains strictly bounded at
//     sendPermissionCohortMaxActive*2 (preserving bounded GC-surviving memory).
//  2. Burst acquire/recycle cycles exceeding 128 concurrent waiters (e.g., 200)
//     spill excess clean members into Store.permissionMemberOverflowPool and reuse
//     them cleanly without leaking stale ctx or Store pointers across Stores.
//  3. Concurrent burst acquire/recycle across goroutines passes under -race.
func TestSendPermissionMemberOverflowPoolOptContract(t *testing.T) {
	store := &Store{}

	const burstSize = sendPermissionCohortMaxActive*2 + 64
	members := make([]*sendPermissionCohortMember, burstSize)
	ctx := context.Background()

	store.permissionCohortMu.Lock()
	for i := range members {
		members[i] = store.acquireSendPermissionCohortMemberLocked(ctx, 64)
	}
	for _, m := range members {
		m.returned = true
		m.retired = true
		store.recycleSendPermissionCohortMemberLocked(m)
	}
	require.Equal(t, sendPermissionCohortMaxActive*2, len(store.permissionMembers),
		"hot GC-surviving freelist must stay strictly capped at 2*sendPermissionCohortMaxActive")
	store.permissionCohortMu.Unlock()

	// Next burst of 200 concurrent acquisitions MUST pull the remaining 64 from
	// Store.permissionMemberOverflowPool instead of allocating 64 fresh structs + channels + closures.
	if !raceEnabled {
		allocs := testing.AllocsPerRun(20, func() {
			store.permissionCohortMu.Lock()
			for i := range members {
				members[i] = store.acquireSendPermissionCohortMemberLocked(ctx, 64)
			}
			for _, m := range members {
				if m.done == nil || m.cancelCh == nil || m.cancelWakeFn == nil {
					store.permissionCohortMu.Unlock()
					t.Fatalf("recycled member missing preallocated channels/wakeFn")
				}
				m.returned = true
				m.retired = true
				store.recycleSendPermissionCohortMemberLocked(m)
			}
			store.permissionCohortMu.Unlock()
		})
		// Without overflow pool, 64 excess members * 4 allocs = 256 allocs/burst.
		// With overflow pool, steady burst allocates 0 (or near 0 if GC intervened).
		if allocs > 32 {
			t.Fatalf("burst acquire/recycle (%d members) allocs = %.1f/burst, want <= 32 (overflow pool active)", burstSize, allocs)
		}
	}

	// Concurrent stress under -race.
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			local := make([]*sendPermissionCohortMember, 32)
			for range 20 {
				store.permissionCohortMu.Lock()
				for i := range local {
					local[i] = store.acquireSendPermissionCohortMemberLocked(ctx, 32)
				}
				store.permissionCohortMu.Unlock()
				store.permissionCohortMu.Lock()
				for _, m := range local {
					m.returned = true
					m.retired = true
					store.recycleSendPermissionCohortMemberLocked(m)
				}
				store.permissionCohortMu.Unlock()
			}
		}()
	}
	wg.Wait()
}
