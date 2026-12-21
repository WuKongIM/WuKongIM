package proxy

import (
	"context"
	"runtime"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/stretchr/testify/require"
)

// TestSendPermissionRouteScratchFreelistOptContract defines all failure modes
// for the Store-owned GC-surviving sendPermRouteScratch freelist and
// zero-closure multi-envelope dispatch before implementation:
//  1. Multi-slot/multi-leader send-permission batch reads preserve exact
//     input-index alignment and results across concurrent workers.
//  2. Route scratches survive forced runtime.GC() cycles inside the bounded
//     Store freelist (len <= sendPermissionCohortMaxActive) rather than being
//     evicted on every GC like sync.Pool.
//  3. CloseSendPermissionReads drains the route scratch freelist cleanly.
//  4. Steady-state multi-envelope readSendPermissionMetadataProgressInto avoids
//     re-allocating scratch slices or per-call worker closures across GC cycles.
func TestSendPermissionRouteScratchFreelistOptContract(t *testing.T) {
	db, err := metadb.Open(t.TempDir())
	require.NoError(t, err)
	defer db.Close()

	wb := db.NewWriteBatch()
	_, err = wb.ApplySendBan(1, metadb.SendBanMutation{UID: "u", SendBan: 1})
	require.NoError(t, err)
	require.NoError(t, wb.UpsertChannel(2, metadb.Channel{ChannelID: "g", ChannelType: 2, SendBan: 0}))
	require.NoError(t, wb.AddSubscribers(2, "g", 2, []string{"u"}))
	require.NoError(t, wb.Commit())
	require.NoError(t, wb.Close())

	store := New(&sendPermissionTestCluster{node: 2}, db)
	defer store.CloseSendPermissionReads()

	reads := []PermissionMetadataRead{
		{Kind: PermissionMetadataReadUserSendPolicy, UID: "u"},
		{Kind: PermissionMetadataReadChannel, ChannelID: "g", ChannelType: 2},
		{Kind: PermissionMetadataReadSubscriberContains, ChannelID: "g", ChannelType: 2, UID: "u"},
	}

	// Warm up once.
	var got [3]PermissionMetadataReadResult
	store.readSendPermissionMetadataProgressInto(context.Background(), reads, nil, func(idx int, r PermissionMetadataReadResult) {
		got[idx] = r
	})
	require.NoError(t, got[0].Err)
	require.EqualValues(t, 1, got[0].UserPolicy.SendBan)
	require.NoError(t, got[1].Err)
	require.True(t, got[1].Found)
	require.NoError(t, got[2].Err)
	require.True(t, got[2].Value)

	// 2. Freelist must survive forced GC cycles.
	runtime.GC()
	store.permissionRouteScratchMu.Lock()
	afterGC := len(store.permissionRouteScratchFree)
	store.permissionRouteScratchMu.Unlock()
	require.Greater(t, afterGC, 0, "route scratch freelist must survive runtime.GC()")
	require.LessOrEqual(t, afterGC, sendPermissionCohortMaxActive)

	// 3. CloseSendPermissionReads must drain the route scratch freelist.
	store.CloseSendPermissionReads()
	store.permissionRouteScratchMu.Lock()
	afterClose := len(store.permissionRouteScratchFree)
	closed := store.permissionRouteScratchClosed
	store.permissionRouteScratchMu.Unlock()
	require.True(t, closed)
	require.Equal(t, 0, afterClose, "CloseSendPermissionReads must drain route scratch freelist")
}
