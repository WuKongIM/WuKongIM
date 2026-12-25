package proxy

import (
	"context"
	"runtime"
	"strconv"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/stretchr/testify/require"
)

// TestSendPermissionScratchPow2AndCohortFreelistOptContract defines all failure
// modes for Round 23 power-of-2 scratch slice growth and Store-owned GC-surviving
// sendPermCohortRunScratch pooling:
//  1. readSendPermissionMetadataProgressInto grows route scratch slices
//     (results, published, keys, pending, routed, readsSlab) to power-of-2
//     capacities instead of exact len(reads), so stepping from 17 to 32 reads
//     never reallocates backing arrays on every +1 size increase.
//  2. Store-owned permissionCohortRunScratchFree retains multi-member cohort
//     scratches (including indexes map buckets and pow2 slices) across forced
//     runtime.GC() cycles up to sendPermissionCohortMaxActive, and drains
//     cleanly on CloseSendPermissionReads.
func TestSendPermissionScratchPow2AndCohortFreelistOptContract(t *testing.T) {
	db, err := metadb.Open(t.TempDir())
	require.NoError(t, err)
	defer db.Close()

	wb := db.NewWriteBatch()
	for i := 0; i < 40; i++ {
		uid := "u-" + strconv.Itoa(i)
		_, err = wb.ApplySendBan(1, metadb.SendBanMutation{UID: uid, SendBan: 0})
		require.NoError(t, err)
	}
	require.NoError(t, wb.Commit())
	require.NoError(t, wb.Close())

	store := New(&sendPermissionTestCluster{node: 2}, db)
	defer store.CloseSendPermissionReads()

	reads := make([]PermissionMetadataRead, 32)
	for i := range reads {
		reads[i] = PermissionMetadataRead{
			Kind: PermissionMetadataReadUserSendPolicy,
			UID:  "u-" + strconv.Itoa(i),
		}
	}

	// 17 reads (> initial cap 16) must jump straight to pow2 cap >= 32.
	var got [32]PermissionMetadataReadResult
	store.readSendPermissionMetadataProgressInto(context.Background(), reads[:17], nil, func(idx int, r PermissionMetadataReadResult) {
		got[idx] = r
	})
	for i := 0; i < 17; i++ {
		require.NoError(t, got[i].Err)
	}

	store.permissionRouteScratchMu.Lock()
	require.Len(t, store.permissionRouteScratchFree, 1)
	sc := store.permissionRouteScratchFree[0]
	resultsCap := cap(sc.results)
	publishedCap := cap(sc.published)
	keysCap := cap(sc.keys)
	pendingCap := cap(sc.pending)
	routedCap := cap(sc.routed)
	readsSlabCap := cap(sc.readsSlab)
	store.permissionRouteScratchMu.Unlock()

	require.GreaterOrEqual(t, resultsCap, 32, "results must grow to pow2 >= 32 on 17 reads")
	require.GreaterOrEqual(t, publishedCap, 32, "published must grow to pow2 >= 32 on 17 reads")
	require.GreaterOrEqual(t, keysCap, 32, "keys must grow to pow2 >= 32 on 17 reads")
	require.GreaterOrEqual(t, pendingCap, 32, "pending must grow to pow2 >= 32 on 17 reads")
	require.GreaterOrEqual(t, routedCap, 32, "routed must grow to pow2 >= 32 on 17 reads")
	require.GreaterOrEqual(t, readsSlabCap, 32, "readsSlab must grow to pow2 >= 32 on 17 reads")

	// Cohort-run scratch freelist must size to pow2, survive GC, bound at
	// sendPermissionCohortMaxActive, and drain on CloseSendPermissionReads.
	runSc := store.borrowSendPermCohortRunScratch(33, 17)
	require.GreaterOrEqual(t, cap(runSc.unique), 64)
	require.GreaterOrEqual(t, cap(runSc.destNodes), 64)
	require.GreaterOrEqual(t, cap(runSc.destHeads), 64)
	require.GreaterOrEqual(t, cap(runSc.results), 32)
	runSc.indexes[reads[0]] = 0
	store.releaseSendPermCohortRunScratch(runSc)

	runtime.GC()
	store.permissionRouteScratchMu.Lock()
	cohortFreeAfterGC := len(store.permissionCohortRunScratchFree)
	store.permissionRouteScratchMu.Unlock()
	require.Equal(t, 1, cohortFreeAfterGC, "cohort-run scratch freelist must survive runtime.GC()")

	reused := store.borrowSendPermCohortRunScratch(40, 20)
	require.Same(t, runSc, reused, "Store must reuse GC-surviving cohort-run scratch")
	require.Empty(t, reused.indexes, "released cohort-run scratch must clear indexes map")
	store.releaseSendPermCohortRunScratch(reused)

	// Overflow check.
	held := make([]*sendPermCohortRunScratch, sendPermissionCohortMaxActive+4)
	for i := range held {
		held[i] = store.borrowSendPermCohortRunScratch(8, 4)
	}
	for _, h := range held {
		store.releaseSendPermCohortRunScratch(h)
	}
	store.permissionRouteScratchMu.Lock()
	cappedLen := len(store.permissionCohortRunScratchFree)
	store.permissionRouteScratchMu.Unlock()
	require.Equal(t, sendPermissionCohortMaxActive, cappedLen)

	store.CloseSendPermissionReads()
	store.permissionRouteScratchMu.Lock()
	afterClose := len(store.permissionCohortRunScratchFree)
	store.permissionRouteScratchMu.Unlock()
	require.Equal(t, 0, afterClose, "CloseSendPermissionReads must drain cohort-run scratch freelist")
}
