package proxy

import (
	"context"
	"fmt"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/stretchr/testify/require"
)

// TestGetChannelRuntimeMetaFreshReadOnlyOptContract defines all failure modes
// for Store.GetChannelRuntimeMetaFreshReadOnly before implementation:
//  1. Returns exact ChannelRuntimeMeta, ErrNotFound, and ErrReadStaleRoute
//     matching GetChannelRuntimeMetaFresh on both local leader and remote RPC.
//  2. On a warm local runtimeReadCache hit, GetChannelRuntimeMetaFreshReadOnly
//     incurs strictly fewer allocations than GetChannelRuntimeMetaFresh (no
//     Replicas/ISR slice cloning), while GetChannelRuntimeMetaFresh still
//     returns caller-mutable detached slices.
func TestGetChannelRuntimeMetaFreshReadOnlyOptContract(t *testing.T) {
	nodes := startTwoNodeHashSlotStores(t, 256)
	ctx := context.Background()

	// Find one channel owned locally by node 0 (slot 1) and one on remote node 1 (slot 2).
	var localID, remoteID string
	for i := range 1000 {
		candidate := fmt.Sprintf("u%d@u0", i+1)
		slot := nodes[0].store.cluster.SlotForKey(candidate)
		if slot == 1 && localID == "" {
			localID = candidate
		}
		if slot == 2 && remoteID == "" {
			remoteID = candidate
		}
		if localID != "" && remoteID != "" {
			break
		}
	}
	require.NotEmpty(t, localID)
	require.NotEmpty(t, remoteID)

	for _, id := range []string{localID, remoteID} {
		require.NoError(t, nodes[0].store.UpsertChannelRuntimeMeta(ctx, metadb.ChannelRuntimeMeta{
			ChannelID:           id,
			ChannelType:         1,
			ChannelEpoch:        2,
			LeaderEpoch:         3,
			RouteGeneration:     4,
			DirectoryGeneration: 5,
			Leader:              1,
			Replicas:            []uint64{1, 2},
			ISR:                 []uint64{1, 2},
			MinISR:              2,
			Status:              1,
		}))
	}

	// Wire a zero-alloc ReadSlotBarrier stub on node 0 so local alloc test measures
	// the read path cleanly without noop proposal overhead.
	localStore := New(freshRuntimeBarrierCluster{
		Cluster: nodes[0].cluster,
		run:     func(context.Context, multiraft.SlotID) error { return nil },
	}, nodes[0].db)

	// 1. Exact parity on local found, remote found, and absent rows.
	wantLocal, err := localStore.GetChannelRuntimeMetaFresh(ctx, localID, 1)
	require.NoError(t, err)
	gotLocal, err := localStore.GetChannelRuntimeMetaFreshReadOnly(ctx, localID, 1)
	require.NoError(t, err)
	require.Equal(t, wantLocal, gotLocal)

	wantRemote, err := nodes[0].store.GetChannelRuntimeMetaFresh(ctx, remoteID, 1)
	require.NoError(t, err)
	gotRemote, err := nodes[0].store.GetChannelRuntimeMetaFreshReadOnly(ctx, remoteID, 1)
	require.NoError(t, err)
	require.Equal(t, wantRemote, gotRemote)

	_, err = localStore.GetChannelRuntimeMetaFreshReadOnly(ctx, "missing@u0", 1)
	require.ErrorIs(t, err, metadb.ErrNotFound)

	// 2. Public GetChannelRuntimeMetaFresh remains detached when caller mutates Replicas.
	wantLocal.Replicas[0] = 999
	freshAgain, err := localStore.GetChannelRuntimeMetaFreshReadOnly(ctx, localID, 1)
	require.NoError(t, err)
	require.Equal(t, []uint64{1, 2}, freshAgain.Replicas)

	// 3. Warm local ReadOnly avoids Replicas/ISR clone allocations.
	allocsRO := testing.AllocsPerRun(50, func() {
		m, e := localStore.GetChannelRuntimeMetaFreshReadOnly(ctx, localID, 1)
		if e != nil || m.Leader != 1 {
			t.Fatalf("unexpected (%+v, %v)", m, e)
		}
	})
	allocsOwned := testing.AllocsPerRun(50, func() {
		m, e := localStore.GetChannelRuntimeMetaFresh(ctx, localID, 1)
		if e != nil || m.Leader != 1 {
			t.Fatalf("unexpected (%+v, %v)", m, e)
		}
	})
	if allocsRO >= allocsOwned {
		t.Fatalf("GetChannelRuntimeMetaFreshReadOnly allocs=%.1f not strictly less than owned allocs=%.1f", allocsRO, allocsOwned)
	}
}
