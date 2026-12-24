package replication

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/stretchr/testify/require"
)

func makeTestExchangeItems(t *testing.T, prefix string, n int) []ExchangeItem {
	t.Helper()
	items := make([]ExchangeItem, n)
	for i := 0; i < n; i++ {
		key := ch.ChannelKey(fmt.Sprintf("2:%s-%03d", prefix, i))
		req := testReplicateRequest(t, key, fmt.Sprintf("%s-%03d", prefix, i), byte(i+1), []byte("payload"))
		items[i] = ExchangeItem{
			RequestID: uint64(i + 1),
			Kind:      ExchangeReplicate,
			Replicate: &req,
		}
	}
	return items
}

func makeTestMutations(t *testing.T, prefix string, n int, class MutationClass) []Mutation {
	t.Helper()
	muts := make([]Mutation, n)
	for i := 0; i < n; i++ {
		key := ch.ChannelKey(fmt.Sprintf("2:%s-%03d", prefix, i))
		req := testReplicateRequest(t, key, fmt.Sprintf("%s-%03d", prefix, i), byte(i+1), []byte("payload"))
		muts[i] = Mutation{
			ChannelKey: req.ChannelKey,
			ChannelID:  req.ChannelID,
			Manifest:   req.Manifest,
			Records:    req.Records,
			Committed:  req.Committed,
			Class:      class,
		}
	}
	return muts
}

// TestServerBgScratchIsolationOptContract verifies Round 21 server-side
// background scratch isolation and power-of-2 resultsDst growth in
// ExchangeServer and storeAdapter:
//  1. ExchangeServer isolates ExchangePriorityBackground scratches into
//     bgScratchFree (<= maxPooledExchangeServerBgFree) without populating
//     foreground scratchFree.
//  2. storeAdapter.SyncInto isolates MutationClassTrailing scratches into
//     bgSyncScratchFree (<= maxPooledStoreSyncBgFree) without populating
//     syncScratchFree, and grows non-nil resultsDst in power-of-2 steps.
//  3. Default NewRuntime + Close leaves zero leaked goroutines/timers under
//     testing/synctest.
func TestServerBgScratchIsolationOptContract(t *testing.T) {
	t.Run("exchange_server_bg_scratch_isolation", func(t *testing.T) {
		srv, err := NewExchangeServer(ExchangeServerConfig{
			LocalNode:     2,
			Store:         zeroAllocSyncIntoStore{},
			MaxBatchItems: MaxExchangeBatchItems,
			MaxBatchBytes: MaxExchangeBatchBytes,
		})
		require.NoError(t, err)

		bgItems := makeTestExchangeItems(t, "es-bg", 128)
		var bgDst [128]ExchangeItemResult
		res, err := srv.HandleInto(context.Background(), 1, ExchangeBatch{
			Version:  ExchangeVersion,
			Priority: ExchangePriorityBackground,
			Items:    bgItems,
		}, bgDst[:0])
		require.NoError(t, err)
		require.Len(t, res.Items, 128)

		srv.scratchMu.Lock()
		fgFree := len(srv.scratchFree)
		bgFree := len(srv.bgScratchFree)
		var bgPtr *exchangeServerScratch
		if bgFree > 0 {
			bgPtr = srv.bgScratchFree[bgFree-1]
		}
		srv.scratchMu.Unlock()
		require.Equal(t, 0, fgFree, "background HandleInto must not populate foreground scratchFree")
		require.Equal(t, 1, bgFree)
		require.GreaterOrEqual(t, cap(bgPtr.mutations), 128)

		fgItems := makeTestExchangeItems(t, "es-fg", 8)
		var fgDst [16]ExchangeItemResult
		res2, err := srv.HandleInto(context.Background(), 1, ExchangeBatch{
			Version:  ExchangeVersion,
			Priority: ExchangePriorityForeground,
			Items:    fgItems,
		}, fgDst[:0])
		require.NoError(t, err)
		require.Len(t, res2.Items, 8)

		srv.scratchMu.Lock()
		fgFreeAfter := len(srv.scratchFree)
		bgFreeAfter := len(srv.bgScratchFree)
		var fgPtr *exchangeServerScratch
		if fgFreeAfter > 0 {
			fgPtr = srv.scratchFree[fgFreeAfter-1]
		}
		srv.scratchMu.Unlock()
		require.Equal(t, 1, fgFreeAfter)
		require.Equal(t, 1, bgFreeAfter)
		require.NotSame(t, bgPtr, fgPtr)
		require.Less(t, cap(fgPtr.mutations), 128, "foreground scratch must not inherit 128-item background capacity")

		for i := 0; i < maxPooledExchangeServerBgFree+4; i++ {
			srv.releaseScratchFor(ExchangePriorityBackground, &exchangeServerScratch{})
		}
		srv.scratchMu.Lock()
		bgBounded := len(srv.bgScratchFree)
		srv.scratchMu.Unlock()
		require.Equal(t, maxPooledExchangeServerBgFree, bgBounded)
	})

	t.Run("store_adapter_bg_scratch_isolation_and_pow2_results", func(t *testing.T) {
		rawStore, err := NewStoreAdapter(StoreAdapterConfig{
			Factory:       zeroAllocLeaderBatchFactory{},
			MaxBatchItems: MaxExchangeBatchItems,
			MaxBatchBytes: MaxExchangeBatchBytes,
		})
		require.NoError(t, err)
		adapter := rawStore.(*storeAdapter)

		bgMuts := makeTestMutations(t, "sa-bg", 128, MutationClassTrailing)
		bgRes := adapter.SyncInto(context.Background(), bgMuts, make([]MutationResult, 0, 4))
		require.Len(t, bgRes, 128)

		adapter.syncScratchMu.Lock()
		fgFree := len(adapter.syncScratchFree)
		bgFree := len(adapter.bgSyncScratchFree)
		var bgPtr *storeSyncScratch
		if bgFree > 0 {
			bgPtr = adapter.bgSyncScratchFree[bgFree-1]
		}
		adapter.syncScratchMu.Unlock()
		require.Equal(t, 0, fgFree, "trailing SyncInto must not populate foreground syncScratchFree")
		require.Equal(t, 1, bgFree)
		require.GreaterOrEqual(t, cap(bgPtr.items), 128)

		// Growing non-nil resultsDst (cap 4 -> len 9) must allocate power-of-2 cap (16).
		fgMuts := makeTestMutations(t, "sa-fg", 9, MutationClassFollowerQuorum)
		fgRes := adapter.SyncInto(context.Background(), fgMuts, make([]MutationResult, 0, 4))
		require.Len(t, fgRes, 9)
		require.Equal(t, 16, cap(fgRes), "non-nil resultsDst growth must round up to power-of-2 capacity")

		adapter.syncScratchMu.Lock()
		fgFreeAfter := len(adapter.syncScratchFree)
		bgFreeAfter := len(adapter.bgSyncScratchFree)
		var fgPtr *storeSyncScratch
		if fgFreeAfter > 0 {
			fgPtr = adapter.syncScratchFree[fgFreeAfter-1]
		}
		adapter.syncScratchMu.Unlock()
		require.Equal(t, 1, fgFreeAfter)
		require.Equal(t, 1, bgFreeAfter)
		require.NotSame(t, bgPtr, fgPtr)
		require.Less(t, cap(fgPtr.items), 128)

		for i := 0; i < maxPooledStoreSyncBgFree+4; i++ {
			adapter.releaseStoreSyncScratchFor(true, &storeSyncScratch{})
		}
		adapter.syncScratchMu.Lock()
		bgBounded := len(adapter.bgSyncScratchFree)
		adapter.syncScratchMu.Unlock()
		require.Equal(t, maxPooledStoreSyncBgFree, bgBounded)
	})

	t.Run("runtime_synctest_zero_leaks", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			store, err := NewStoreAdapter(StoreAdapterConfig{
				Factory:       channelstore.NewMemoryFactory(),
				MaxBatchItems: MaxExchangeBatchItems,
				MaxBatchBytes: MaxExchangeBatchBytes,
			})
			require.NoError(t, err)
			rt, err := NewRuntime(RuntimeConfig{
				LocalNode:  1,
				Store:      store,
				Link:       &gatedRecordingPeerLink{},
				Goroutines: goruntimeregistry.New(),
			})
			require.NoError(t, err)
			require.NoError(t, rt.Close(context.Background()))
		})
	})
}
