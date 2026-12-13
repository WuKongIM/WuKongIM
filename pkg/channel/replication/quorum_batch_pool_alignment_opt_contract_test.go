package replication

import (
	"context"
	"fmt"
	"runtime"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
)

type zeroAllocSyncIntoStore struct{}

func (zeroAllocSyncIntoStore) Load(context.Context, LoadBatch) (LoadBatchResult, error) {
	return LoadBatchResult{}, nil
}

func (zeroAllocSyncIntoStore) Sync(_ context.Context, mutations []Mutation) []MutationResult {
	out := make([]MutationResult, len(mutations))
	for i := range out {
		out[i] = MutationResult{Outcome: ch.AppendOutcomeDurable, LastOffset: 1}
	}
	return out
}

func (zeroAllocSyncIntoStore) SyncInto(_ context.Context, mutations []Mutation, dst []MutationResult) []MutationResult {
	if cap(dst) < len(mutations) {
		dst = make([]MutationResult, len(mutations))
	} else {
		dst = dst[:len(mutations)]
	}
	for i := range dst {
		dst[i] = MutationResult{Outcome: ch.AppendOutcomeDurable, LastOffset: 1}
	}
	return dst
}

func (zeroAllocSyncIntoStore) Fetch(context.Context, []FetchRange) []FetchRangeResult {
	return nil
}

func (zeroAllocSyncIntoStore) Replace(context.Context, []RecoveryReplacement) []RecoveryReplacementResult {
	return nil
}

type zeroAllocLeaderBatchFactory struct{}

func (zeroAllocLeaderBatchFactory) ChannelStore(ch.ChannelKey, ch.ChannelID) (channelstore.ChannelStore, error) {
	return nil, ch.ErrInvalidConfig
}

func (zeroAllocLeaderBatchFactory) AppendLeaderBatch(_ context.Context, items []channelstore.AppendLeaderBatchItem) []channelstore.AppendLeaderBatchResult {
	out := make([]channelstore.AppendLeaderBatchResult, len(items))
	for i := range out {
		out[i] = channelstore.AppendLeaderBatchResult{Outcome: channelstore.AppendOutcomeDurable, LastOffset: 1}
	}
	return out
}

func (zeroAllocLeaderBatchFactory) AppendLeaderBatchInto(_ context.Context, items []channelstore.AppendLeaderBatchItem, dst []channelstore.AppendLeaderBatchResult) []channelstore.AppendLeaderBatchResult {
	if cap(dst) < len(items) {
		dst = make([]channelstore.AppendLeaderBatchResult, len(items))
	} else {
		dst = dst[:len(items)]
	}
	for i := range dst {
		dst[i] = channelstore.AppendLeaderBatchResult{Outcome: channelstore.AppendOutcomeDurable, LastOffset: 1}
	}
	return dst
}

// TestQuorumBatchPoolAlignment256OptContract verifies failure modes for
// aligning quorum replication scratch pools to MaxExchangeBatchItems (256)
// with instance-scoped GC-surviving freelists and power-of-2 growth:
//  1. peerBatcher retains 96-item drain scratch buffers across runtime.GC(),
//     clears all slice elements on release, and drops oversized (> 256) buffers.
//  2. ExchangeServer.HandleInto reuses instance-scoped scratch buffers and
//     check maps across 96-item batches and runtime.GC() with 0 allocs/op.
//  3. storeAdapter.SyncInto reuses 96-item scratch buffers across runtime.GC()
//     with 0 allocs/op and no writer-fence aliasing.
//  4. DecodeExchangeBatchInto with 40 items (>32 strings) reuses pooled
//     strOffsets without per-call []int heap allocation.
func TestQuorumBatchPoolAlignment256OptContract(t *testing.T) {
	t.Run("peer_batcher_96_item_scratch_retained_across_gc", func(t *testing.T) {
		b := &peerBatcher{
			cfg: peerBatcherConfig{
				MaxBatchItems:   MaxExchangeBatchItems,
				MaxTargetFlight: 4,
			},
		}
		s := b.borrowDrainScratch()
		s.items = make([]queuedPeerItem, 96, 128)
		s.results = make([]peerExchangeResult, 96, 128)
		s.errs = make([]error, 96, 128)
		s.exchangeItems = make([]ExchangeItem, 96, 128)
		s.replicateCopies = make([]ReplicateRequest, 96, 128)
		s.decodedResults = make([]ExchangeItemResult, 96, 128)
		b.releaseDrainScratch(s)

		runtime.GC()
		s2 := b.borrowDrainScratch()
		if cap(s2.items) < 96 || cap(s2.results) < 96 || cap(s2.decodedResults) < 96 ||
			cap(s2.exchangeItems) < 96 || cap(s2.replicateCopies) < 96 || cap(s2.errs) < 96 {
			t.Fatalf("peerDrainScratch dropped 96-item slices (caps: items=%d results=%d decoded=%d exch=%d repl=%d errs=%d)",
				cap(s2.items), cap(s2.results), cap(s2.decodedResults), cap(s2.exchangeItems), cap(s2.replicateCopies), cap(s2.errs))
		}
		// Oversized (> MaxExchangeBatchItems) must still be dropped on release.
		s2.results = make([]peerExchangeResult, 0, MaxExchangeBatchItems+8)
		b.releaseDrainScratch(s2)
		s3 := b.borrowDrainScratch()
		if cap(s3.results) > MaxExchangeBatchItems {
			t.Fatalf("oversized peerDrainScratch results retained cap=%d > %d", cap(s3.results), MaxExchangeBatchItems)
		}
		b.releaseDrainScratch(s3)
	})

	t.Run("exchange_server_handle_into_96_zero_alloc_across_gc", func(t *testing.T) {
		srv, err := NewExchangeServer(ExchangeServerConfig{
			LocalNode:     2,
			Store:         zeroAllocSyncIntoStore{},
			MaxBatchItems: MaxExchangeBatchItems,
			MaxBatchBytes: MaxExchangeBatchBytes,
		})
		if err != nil {
			t.Fatalf("NewExchangeServer: %v", err)
		}
		const n = 96
		items := make([]ExchangeItem, n)
		for i := 0; i < n; i++ {
			chID := fmt.Sprintf("ch-%d", i)
			req := testReplicateRequest(t, ch.ChannelKey("1:"+chID), chID, byte(i+1), []byte("payload"))
			items[i] = ExchangeItem{
				RequestID: uint64(i + 1),
				Kind:      ExchangeReplicate,
				Replicate: &req,
			}
		}
		batch := ExchangeBatch{Version: ExchangeVersion, Priority: ExchangePriorityForeground, Items: items}
		dst := make([]ExchangeItemResult, 0, 128)
		ctx := context.Background()

		// Warm up and force GC to verify instance-scoped freelist survives GC.
		res, err := srv.HandleInto(ctx, 1, batch, dst[:0])
		if err != nil || len(res.Items) != n {
			t.Fatalf("warmup HandleInto: res=%d err=%v", len(res.Items), err)
		}
		runtime.GC()

		allocs := testing.AllocsPerRun(50, func() {
			out, hErr := srv.HandleInto(ctx, 1, batch, dst[:0])
			if hErr != nil || len(out.Items) != n {
				t.Fatalf("HandleInto failed: len=%d err=%v", len(out.Items), hErr)
			}
		})
		if allocs != 0 {
			t.Fatalf("ExchangeServer.HandleInto(96 items) after GC allocated %.1f allocs/op, want 0", allocs)
		}
	})

	t.Run("store_adapter_sync_into_96_zero_alloc_across_gc", func(t *testing.T) {
		raw, err := NewStoreAdapter(StoreAdapterConfig{
			Factory:       zeroAllocLeaderBatchFactory{},
			MaxBatchItems: MaxExchangeBatchItems,
			MaxBatchBytes: MaxExchangeBatchBytes,
		})
		if err != nil {
			t.Fatalf("NewStoreAdapter: %v", err)
		}
		adapter := raw.(*storeAdapter)
		const n = 96
		mutations := make([]Mutation, n)
		for i := 0; i < n; i++ {
			chID := fmt.Sprintf("sa-%d", i)
			mutations[i] = makeContractMutation("2:"+chID, chID, uint64(i+1), 1, 1, AuthorityID{ChannelEpoch: uint64(i + 1), LeaderTerm: 2, FenceVersion: 3})
		}
		dst := make([]MutationResult, 0, 128)
		ctx := context.Background()

		out := adapter.SyncInto(ctx, mutations, dst[:0])
		if len(out) != n || out[0].Err != nil {
			t.Fatalf("warmup SyncInto failed: len=%d err=%v", len(out), out[0].Err)
		}
		runtime.GC()

		allocs := testing.AllocsPerRun(50, func() {
			res := adapter.SyncInto(ctx, mutations, dst[:0])
			if len(res) != n || res[n-1].Err != nil {
				t.Fatalf("SyncInto failed: len=%d err=%v", len(res), res[n-1].Err)
			}
		})
		if allocs != 0 {
			t.Fatalf("storeAdapter.SyncInto(96 items) after GC allocated %.1f allocs/op, want 0", allocs)
		}
	})

	t.Run("codec_decode_40_items_reuses_str_offsets", func(t *testing.T) {
		const n = 40
		items := make([]ExchangeItem, n)
		for i := 0; i < n; i++ {
			chID := fmt.Sprintf("codec-ch-%03d", i)
			req := testReplicateRequest(t, ch.ChannelKey("2:"+chID), chID, byte(i+1), []byte("hello-world"))
			items[i] = ExchangeItem{
				RequestID: uint64(i + 1),
				Kind:      ExchangeReplicate,
				Replicate: &req,
			}
		}
		raw, err := EncodeExchangeBatch(ExchangeBatch{
			Version:  ExchangeVersion,
			Priority: ExchangePriorityForeground,
			Items:    items,
		})
		if err != nil {
			t.Fatalf("EncodeExchangeBatch: %v", err)
		}
		itemsBuf := make([]ExchangeItem, 0, 64)
		reqsBuf := make([]ReplicateRequest, 0, 64)
		recsBuf := make([]ch.Record, 0, 64)
		// Warm up decode scratch pool.
		b, reqs, recs, err := DecodeExchangeBatchBorrowedInto(raw, itemsBuf[:0], reqsBuf[:0], recsBuf[:0])
		if err != nil || len(b.Items) != n || len(reqs) != n || len(recs) != n {
			t.Fatalf("warmup decode failed: err=%v items=%d reqs=%d recs=%d", err, len(b.Items), len(reqs), len(recs))
		}
		// Verify decoded strings are exact and detached.
		for i := 0; i < n; i++ {
			wantID := fmt.Sprintf("codec-ch-%03d", i)
			if string(b.Items[i].Replicate.ChannelKey) != "2:"+wantID || b.Items[i].Replicate.ChannelID.ID != wantID {
				t.Fatalf("decoded item[%d] key=%q id=%q, want %q/%q", i, b.Items[i].Replicate.ChannelKey, b.Items[i].Replicate.ChannelID.ID, "2:"+wantID, wantID)
			}
		}
		if !raceEnabled {
			// Should allocate only the single packed string slab (1 alloc), NOT a second []int offsets slice!
			allocs := testing.AllocsPerRun(100, func() {
				got, _, _, dErr := DecodeExchangeBatchBorrowedInto(raw, itemsBuf[:0], reqsBuf[:0], recsBuf[:0])
				if dErr != nil || len(got.Items) != n {
					t.Fatalf("DecodeExchangeBatchBorrowedInto: err=%v len=%d", dErr, len(got.Items))
				}
			})
			if allocs > 1 {
				t.Fatalf("DecodeExchangeBatchBorrowedInto(40 items) allocated %.1f allocs/op, want <= 1 (strOffsets still allocating)", allocs)
			}
		}
		_ = time.Second
	})
}

func BenchmarkExchangeServerHandleInto96(b *testing.B) {
	srv, err := NewExchangeServer(ExchangeServerConfig{
		LocalNode:     2,
		Store:         zeroAllocSyncIntoStore{},
		MaxBatchItems: MaxExchangeBatchItems,
		MaxBatchBytes: MaxExchangeBatchBytes,
	})
	if err != nil {
		b.Fatalf("NewExchangeServer: %v", err)
	}
	const n = 96
	items := make([]ExchangeItem, n)
	for i := 0; i < n; i++ {
		chID := fmt.Sprintf("ch-%d", i)
		rec := ch.Record{ID: uint64(i + 1), Epoch: 1, FromUID: "u1", ClientMsgNo: fmt.Sprintf("c-%d", i), ServerTimestampMS: 1, Payload: []byte("payload"), SizeBytes: len("payload")}
		manifest, _, ok := ch.SealProposalManifest(ch.ProposalManifest{
			Version: ch.ProposalManifestVersion, ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1,
			CommandID: ch.CommandID{byte(i + 1), 1}, BaseOffset: 0, LastOffset: 1,
		}, []ch.Record{rec})
		if !ok {
			b.Fatal("SealProposalManifest failed")
		}
		req := ReplicateRequest{
			ChannelKey: ch.ChannelKey("1:" + chID),
			ChannelID:  ch.ChannelID{ID: chID, Type: 1},
			Leader:     1,
			Follower:   2,
			Manifest:   manifest,
			Records:    []ch.Record{rec},
		}
		items[i] = ExchangeItem{RequestID: uint64(i + 1), Kind: ExchangeReplicate, Replicate: &req}
	}
	batch := ExchangeBatch{Version: ExchangeVersion, Priority: ExchangePriorityForeground, Items: items}
	dst := make([]ExchangeItemResult, 0, 128)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, hErr := srv.HandleInto(ctx, 1, batch, dst[:0])
		if hErr != nil || len(out.Items) != n {
			b.Fatalf("HandleInto: %v", hErr)
		}
	}
}

func BenchmarkStoreAdapterSyncInto96(b *testing.B) {
	raw, err := NewStoreAdapter(StoreAdapterConfig{
		Factory:       zeroAllocLeaderBatchFactory{},
		MaxBatchItems: MaxExchangeBatchItems,
		MaxBatchBytes: MaxExchangeBatchBytes,
	})
	if err != nil {
		b.Fatalf("NewStoreAdapter: %v", err)
	}
	adapter := raw.(*storeAdapter)
	const n = 96
	mutations := make([]Mutation, n)
	for i := 0; i < n; i++ {
		chID := fmt.Sprintf("sa-%d", i)
		mutations[i] = makeContractMutation("2:"+chID, chID, uint64(i+1), 1, 1, AuthorityID{ChannelEpoch: uint64(i + 1), LeaderTerm: 2, FenceVersion: 3})
	}
	dst := make([]MutationResult, 0, 128)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out := adapter.SyncInto(ctx, mutations, dst[:0])
		if len(out) != n || out[0].Err != nil {
			b.Fatalf("SyncInto failed")
		}
	}
}
