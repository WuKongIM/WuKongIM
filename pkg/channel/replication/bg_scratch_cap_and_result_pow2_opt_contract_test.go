package replication

import (
	"fmt"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/stretchr/testify/require"
)

func makeTestExchangeBatchResult(t *testing.T, n int) ExchangeBatchResult {
	t.Helper()
	items := make([]ExchangeItemResult, n)
	for i := 0; i < n; i++ {
		key := ch.ChannelKey(fmt.Sprintf("2:res-pow2-%03d", i))
		req := testReplicateRequest(t, key, fmt.Sprintf("res-pow2-%03d", i), byte(i+1), []byte("p"))
		items[i] = ExchangeItemResult{
			RequestID: uint64(i + 1),
			Replicate: ReplicateResult{
				Status:     ReplicateDurable,
				LastOffset: req.Manifest.LastOffset,
				Proof:      replicateProofFor(req),
			},
		}
	}
	return ExchangeBatchResult{
		Version: ExchangeVersion,
		Items:   items,
	}
}

// TestReplicationBgScratchCapAndResultPow2OptContract defines Round 28 failure
// modes for quorum replication scratch retention and response slice growth:
//  1. DecodeExchangeBatchResultCompactInto and DecodeExchangeBatchResultInto
//     given a non-nil insufficient dst slice (e.g. cap 4 for 9 items) round up
//     to power-of-2 capacity (16) so subsequent 10..16-item replies reuse the
//     grown slice without per-step reallocations (while nil dst keeps exact cap).
//  2. Background trailing scratch freelists across peerBatcher, ExchangeServer,
//     and storeAdapter retain at least 16 concurrent entries without overflowing
//     or polluting foreground freelists.
func TestReplicationBgScratchCapAndResultPow2OptContract(t *testing.T) {
	t.Run("decode_result_into_grows_non_nil_dst_in_power_of_two_steps", func(t *testing.T) {
		res9 := makeTestExchangeBatchResult(t, 9)
		res12 := makeTestExchangeBatchResult(t, 12)

		compact9, err := EncodeExchangeBatchResultCompact(res9)
		require.NoError(t, err)
		compact12, err := EncodeExchangeBatchResultCompact(res12)
		require.NoError(t, err)

		// Warm channel-key intern table so warm decode measures slice reuse cleanly.
		for i := 0; i < 3; i++ {
			_, err = DecodeExchangeBatchResultCompact(compact12)
			require.NoError(t, err)
		}

		// Nil dst keeps exact capacity (9).
		nilDecoded, err := DecodeExchangeBatchResultCompactInto(compact9, nil)
		require.NoError(t, err)
		require.Equal(t, 9, cap(nilDecoded.Items))

		// Non-nil insufficient dst (cap 4 -> 9 items) rounds up to power-of-2 (16).
		smallDst := make([]ExchangeItemResult, 0, 4)
		grownCompact, err := DecodeExchangeBatchResultCompactInto(compact9, smallDst)
		require.NoError(t, err)
		require.Len(t, grownCompact.Items, 9)
		require.Equal(t, 16, cap(grownCompact.Items),
			"DecodeExchangeBatchResultCompactInto must grow non-nil dst to power-of-2 capacity")

		// Subsequent 12-item decode into grownCompact.Items[:0] reuses the same backing array (0 allocs).
		reusedCompact, err := DecodeExchangeBatchResultCompactInto(compact12, grownCompact.Items[:0])
		require.NoError(t, err)
		require.Len(t, reusedCompact.Items, 12)
		require.Equal(t, 16, cap(reusedCompact.Items))
		allocs := testing.AllocsPerRun(20, func() {
			out, decErr := DecodeExchangeBatchResultCompactInto(compact12, reusedCompact.Items[:0])
			if decErr != nil || len(out.Items) != 12 {
				t.Fatalf("unexpected decode error: %v", decErr)
			}
		})
		require.Equal(t, float64(0), allocs, "warm compact result decode into grown pow2 dst must allocate 0 objects")

		// Legacy DecodeExchangeBatchResultInto obeys the exact same contract.
		legacy9, err := EncodeExchangeBatchResult(res9)
		require.NoError(t, err)
		legacy12, err := EncodeExchangeBatchResult(res12)
		require.NoError(t, err)

		grownLegacy, err := DecodeExchangeBatchResultInto(legacy9, make([]ExchangeItemResult, 0, 4))
		require.NoError(t, err)
		require.Len(t, grownLegacy.Items, 9)
		require.Equal(t, 16, cap(grownLegacy.Items),
			"DecodeExchangeBatchResultInto must grow non-nil dst to power-of-2 capacity")

		reusedLegacy, err := DecodeExchangeBatchResultInto(legacy12, grownLegacy.Items[:0])
		require.NoError(t, err)
		require.Len(t, reusedLegacy.Items, 12)
		require.Equal(t, 16, cap(reusedLegacy.Items))
	})

	t.Run("background_scratch_freelists_retain_16_concurrent_entries", func(t *testing.T) {
		require.GreaterOrEqual(t, maxPooledBgScratchFree, 16)
		require.GreaterOrEqual(t, maxPooledExchangeServerBgFree, 16)
		require.GreaterOrEqual(t, maxPooledStoreSyncBgFree, 16)

		b, cleanup := newAsyncTestPeerBatcher(t, &gatedRecordingPeerLink{}, nil)
		defer cleanup()
		heldPeer := make([]*peerDrainScratch, 16)
		for i := range heldPeer {
			heldPeer[i] = b.borrowDrainScratchFor(peerWorkBackground)
		}
		for _, sc := range heldPeer {
			b.releaseDrainScratchFor(peerWorkBackground, sc)
		}
		b.scratchMu.Lock()
		require.Equal(t, 16, len(b.bgScratchFree))
		require.Equal(t, 0, len(b.scratchFree))
		b.scratchMu.Unlock()

		srv, err := NewExchangeServer(ExchangeServerConfig{
			LocalNode:     2,
			Store:         zeroAllocSyncIntoStore{},
			MaxBatchItems: MaxExchangeBatchItems,
			MaxBatchBytes: MaxExchangeBatchBytes,
		})
		require.NoError(t, err)
		heldSrv := make([]*exchangeServerScratch, 16)
		for i := range heldSrv {
			heldSrv[i] = srv.borrowScratchFor(ExchangePriorityBackground)
		}
		for _, sc := range heldSrv {
			srv.releaseScratchFor(ExchangePriorityBackground, sc)
		}
		srv.scratchMu.Lock()
		require.Equal(t, 16, len(srv.bgScratchFree))
		require.Equal(t, 0, len(srv.scratchFree))
		srv.scratchMu.Unlock()

		rawStore, err := NewStoreAdapter(StoreAdapterConfig{
			Factory:       zeroAllocLeaderBatchFactory{},
			MaxBatchItems: MaxExchangeBatchItems,
			MaxBatchBytes: MaxExchangeBatchBytes,
		})
		require.NoError(t, err)
		adapter := rawStore.(*storeAdapter)
		heldSync := make([]*storeSyncScratch, 16)
		for i := range heldSync {
			heldSync[i] = adapter.borrowStoreSyncScratchFor(true)
		}
		for _, sc := range heldSync {
			adapter.releaseStoreSyncScratchFor(true, sc)
		}
		adapter.syncScratchMu.Lock()
		require.Equal(t, 16, len(adapter.bgSyncScratchFree))
		require.Equal(t, 0, len(adapter.syncScratchFree))
		adapter.syncScratchMu.Unlock()
	})
}
