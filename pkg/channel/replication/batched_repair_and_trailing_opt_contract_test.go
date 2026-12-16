package replication

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
)

// TestPeerBatcherCoalescesConsecutiveSameChannelReplicatesAndPreservesBarriers
// verifies that peerBatcher coalesces consecutive ExchangeReplicate items for
// the same Channel into a single ExchangeBatch while preserving mixed-kind,
// byte-cap, non-replicate, and inter-flight ordering barriers.
func TestPeerBatcherCoalescesConsecutiveSameChannelReplicatesAndPreservesBarriers(t *testing.T) {
	t.Run("background_same_channel_replicates_coalesce_in_order", func(t *testing.T) {
		executor := &manualPeerExecutor{}
		link := &recordingPeerLink{}
		batcher, err := newManualPeerBatcher(peerBatcherConfig{
			Link: link, Executor: executor,
			OwnerContext: context.Background(), ExchangeTimeout: time.Minute,
			MaxBatchItems: 8, MaxBatchBytes: 64 << 10,
			MaxQueuedItems: 16, MaxQueuedBytes: 128 << 10,
			MaxTargetQueuedItems: 8, MaxTargetQueuedBytes: 64 << 10,
		})
		if err != nil {
			t.Fatalf("newManualPeerBatcher() error = %v", err)
		}

		key := ch.ChannelKey("2:coalesce-bg")
		id := ch.ChannelID{ID: "coalesce-bg", Type: 2}
		auth := AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 3}
		reqs := buildChainedReplicateRequests(t, key, id, auth, 1, 2, 4)

		var gotOffsets []uint64
		for _, req := range reqs {
			req := req
			if err := batcher.submitDeferred(context.Background(), 2, req, func(res ReplicateResult, err error) {
				if err != nil || res.Status != ReplicateDurable {
					t.Errorf("deferred completion(%d) = (%+v, %v)", req.Manifest.LastOffset, res, err)
				}
				gotOffsets = append(gotOffsets, res.LastOffset)
			}); err != nil {
				t.Fatalf("submitDeferred(%d) error = %v", req.Manifest.LastOffset, err)
			}
		}
		if err := batcher.flushDeferred(); err != nil {
			t.Fatalf("flushDeferred() error = %v", err)
		}
		for executor.Len() > 0 {
			executor.RunNext()
		}

		if len(link.batches) != 1 {
			t.Fatalf("background Exchange RPCs = %d, want 1 coalesced batch", len(link.batches))
		}
		if len(link.batches[0].Items) != 4 {
			t.Fatalf("coalesced batch items = %d, want 4", len(link.batches[0].Items))
		}
		if !reflect.DeepEqual(gotOffsets, []uint64{1, 2, 3, 4}) {
			t.Fatalf("callback offsets = %v, want [1 2 3 4]", gotOffsets)
		}
		assertPeerBatcherIdle(t, batcher)
	})

	t.Run("mixed_kind_and_byte_cap_and_probe_barriers_preserved", func(t *testing.T) {
		executor := &manualPeerExecutor{}
		probeID := recoveryIdentity(1, 1)
		probeResult := recoveryReport(2, 1, 1, []EntryProbe{{Index: 1, Present: true, Identity: probeID}}).Result
		link := &recordingPeerLink{probes: map[ch.ChannelKey]ProbeResult{"2:barrier": probeResult}}
		batcher, err := newManualPeerBatcher(peerBatcherConfig{
			Link: link, Executor: executor,
			OwnerContext: context.Background(), ExchangeTimeout: time.Minute,
			MaxBatchItems: 8, MaxBatchBytes: 64 << 10,
			MaxQueuedItems: 16, MaxQueuedBytes: 128 << 10,
			MaxTargetQueuedItems: 8, MaxTargetQueuedBytes: 64 << 10,
		})
		if err != nil {
			t.Fatalf("newManualPeerBatcher() error = %v", err)
		}
		key := ch.ChannelKey("2:barrier")
		id := ch.ChannelID{ID: "barrier", Type: 2}
		auth := AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 3}
		reqs := buildChainedReplicateRequests(t, key, id, auth, 1, 2, 2)
		probe := ProbeRequest{ChannelKey: key, ChannelID: id, Leader: 1, Follower: 2, Indexes: []uint64{1}}

		if err := batcher.submit(context.Background(), 2, reqs[0], func(ReplicateResult, error) {}); err != nil {
			t.Fatal(err)
		}
		if err := batcher.submitProbe(context.Background(), 2, probe, func(ProbeResult, error) {}); err != nil {
			t.Fatal(err)
		}
		if err := batcher.submit(context.Background(), 2, reqs[1], func(ReplicateResult, error) {}); err != nil {
			t.Fatal(err)
		}
		if err := batcher.submitProbe(context.Background(), 2, probe, func(ProbeResult, error) {}); err != nil {
			t.Fatal(err)
		}
		if err := batcher.submitProbe(context.Background(), 2, probe, func(ProbeResult, error) {}); err != nil {
			t.Fatal(err)
		}
		for executor.Len() > 0 {
			executor.RunNext()
		}
		// Must preserve [Replicate(1), Probe(1), Replicate(2), Probe(1), Probe(1)] —
		// never coalescing Replicate across Probe or coalescing two Probes for one channel.
		if got := batchItemCounts(link.batches); !reflect.DeepEqual(got, []int{1, 1, 1, 1, 1}) {
			t.Fatalf("mixed-kind/probe batch counts = %v, want [1 1 1 1 1]", got)
		}
		assertPeerBatcherIdle(t, batcher)
	})

	t.Run("byte_cap_blocks_later_smaller_same_channel_replicate", func(t *testing.T) {
		executor := &manualPeerExecutor{}
		link := &recordingPeerLink{}
		key := ch.ChannelKey("2:bytecap")
		id := ch.ChannelID{ID: "bytecap", Type: 2}
		auth := AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 3}
		reqs := buildChainedReplicateRequestsWithPayloads(t, key, id, auth, 1, 2, [][]byte{
			[]byte("a"),
			make([]byte, 512),
			[]byte("c"),
		})
		smallBytes := estimateReplicateRequestBytes(reqs[0])
		bigBytes := estimateReplicateRequestBytes(reqs[1])
		// MaxBatchBytes fits #1 alone, or #2+#3 together, or #2 alone — but NOT #1+#2.
		// #3 MUST NOT jump ahead of #2 into batch 1!
		maxBatchBytes := bigBytes + smallBytes - 1
		if maxBatchBytes < bigBytes {
			maxBatchBytes = bigBytes
		}
		batcher, err := newManualPeerBatcher(peerBatcherConfig{
			Link: link, Executor: executor,
			OwnerContext: context.Background(), ExchangeTimeout: time.Minute,
			MaxBatchItems: 8, MaxBatchBytes: maxBatchBytes,
			MaxQueuedItems: 16, MaxQueuedBytes: maxBatchBytes * 8,
			MaxTargetQueuedItems: 8, MaxTargetQueuedBytes: maxBatchBytes * 4,
		})
		if err != nil {
			t.Fatalf("newManualPeerBatcher() error = %v", err)
		}
		for _, req := range reqs {
			if err := batcher.submit(context.Background(), 2, req, func(ReplicateResult, error) {}); err != nil {
				t.Fatalf("submit(%d) error = %v", req.Manifest.LastOffset, err)
			}
		}
		for executor.Len() > 0 {
			executor.RunNext()
		}
		if len(link.batches) < 2 {
			t.Fatalf("batches = %d, want >= 2", len(link.batches))
		}
		if len(link.batches[0].Items) != 1 || link.batches[0].Items[0].Replicate.Manifest.LastOffset != 1 {
			t.Fatalf("first batch = %+v, want only offset 1 (offset 3 must not overtake offset 2)", link.batches[0].Items)
		}
		var order []uint64
		for _, b := range link.batches {
			for _, item := range b.Items {
				order = append(order, item.Replicate.Manifest.LastOffset)
			}
		}
		if !reflect.DeepEqual(order, []uint64{1, 2, 3}) {
			t.Fatalf("delivered order = %v, want [1 2 3]", order)
		}
		assertPeerBatcherIdle(t, batcher)
	})
}

// TestPeerBatcherPromotesEarlierTrailingReplicatesBeforeUrgentHedge verifies
// that when an urgent ReplicateRequest (e.g. a follower hedge) arrives while
// earlier contiguous same-authority ReplicateRequests for the SAME channel are
// sitting in deferred/background queues, peerBatcher promotes those earlier
// writes ahead of the urgent write so the follower commits the full sequence
// in one atomic ExchangeBatch with zero NeedFrom errors.
func TestPeerBatcherPromotesEarlierTrailingReplicatesBeforeUrgentHedge(t *testing.T) {
	t.Run("promotes_background_and_deferred_to_real_pebble_follower_zero_needfrom", func(t *testing.T) {
		factory := channelstore.NewMessageDBFactory(t.TempDir())
		t.Cleanup(func() { _ = factory.Close() })
		followerStore, err := NewStoreAdapter(StoreAdapterConfig{
			Factory: factory, MaxBatchItems: 16, MaxBatchBytes: 256 << 10,
		})
		if err != nil {
			t.Fatal(err)
		}
		server, err := NewExchangeServer(ExchangeServerConfig{
			LocalNode: 2, Store: followerStore, MaxBatchItems: 16, MaxBatchBytes: 256 << 10,
		})
		if err != nil {
			t.Fatal(err)
		}
		var rpcCount atomic.Int32
		var needFromCount atomic.Int32
		link := exchangeServerCountingLink{
			from: 1, server: server,
			onResponse: func(resp ExchangeBatchResult) {
				rpcCount.Add(1)
				for _, item := range resp.Items {
					if item.Replicate.Status == ReplicateNeedFrom {
						needFromCount.Add(1)
					}
				}
			},
		}
		executor := &manualPeerExecutor{}
		batcher, err := newManualPeerBatcher(peerBatcherConfig{
			Link: link, Executor: executor,
			OwnerContext: context.Background(), ExchangeTimeout: 5 * time.Second,
			MaxBatchItems: 16, MaxBatchBytes: 256 << 10,
			MaxQueuedItems: 64, MaxQueuedBytes: 1 << 20,
			MaxTargetQueuedItems: 32, MaxTargetQueuedBytes: 512 << 10,
		})
		if err != nil {
			t.Fatal(err)
		}

		key := ch.ChannelKey("2:hedge-promote")
		id := ch.ChannelID{ID: "hedge-promote", Type: 2}
		auth := AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 3}
		reqs := buildChainedReplicateRequests(t, key, id, auth, 1, 2, 4)

		otherKey := ch.ChannelKey("2:unrelated-deferred")
		otherID := ch.ChannelID{ID: "unrelated-deferred", Type: 2}
		otherReqs := buildChainedReplicateRequests(t, otherKey, otherID, auth, 1, 2, 1)

		var results [4]ReplicateResult
		// #1 promoted into target.background via flushDeferred (not yet drained because executor is manual).
		if err := batcher.submitDeferred(context.Background(), 2, reqs[0], func(r ReplicateResult, err error) {
			if err != nil {
				t.Errorf("#1 err = %v", err)
			}
			results[0] = r
		}); err != nil {
			t.Fatal(err)
		}
		if err := batcher.flushDeferred(); err != nil {
			t.Fatal(err)
		}
		// #2 and #3 plus unrelated channel D:#1 sit in target.deferred waiting for next flush.
		for idx := 1; idx <= 2; idx++ {
			idx := idx
			if err := batcher.submitDeferred(context.Background(), 2, reqs[idx], func(r ReplicateResult, err error) {
				if err != nil {
					t.Errorf("#%d err = %v", idx+1, err)
				}
				results[idx] = r
			}); err != nil {
				t.Fatal(err)
			}
		}
		var otherDone atomic.Bool
		if err := batcher.submitDeferred(context.Background(), 2, otherReqs[0], func(r ReplicateResult, err error) {
			if err != nil || !r.Status.Durable() {
				t.Errorf("other err=%v status=%v", err, r.Status)
			}
			otherDone.Store(true)
		}); err != nil {
			t.Fatal(err)
		}

		// Urgent hedge #4 arrives! Must promote #1 (background) and #2, #3 (deferred)
		// ahead of #4 into target.urgent while leaving unrelated D:#1 in deferred.
		if err := batcher.submit(context.Background(), 2, reqs[3], func(r ReplicateResult, err error) {
			if err != nil {
				t.Errorf("#4 err = %v", err)
			}
			results[3] = r
		}); err != nil {
			t.Fatal(err)
		}

		// Drain scheduled tasks (the background task queued by flushDeferred finds
		// empty background queue and exits; the urgent task sends [#1,#2,#3,#4] in 1 RPC).
		for executor.Len() > 0 {
			executor.RunNext()
		}

		if otherDone.Load() {
			t.Fatal("unrelated deferred channel was promoted early before flushDeferred")
		}
		if got := rpcCount.Load(); got != 1 {
			t.Fatalf("RPC count for promoted hedge batch = %d, want 1", got)
		}
		if got := needFromCount.Load(); got != 0 {
			t.Fatalf("NeedFrom count = %d, want 0", got)
		}
		for i, res := range results {
			if !res.Status.Durable() || res.LastOffset != uint64(i+1) {
				t.Fatalf("result[%d] = %+v, want durable offset %d", i, res, i+1)
			}
		}
		// Flush remaining unrelated channel and assert clean idle state.
		if err := batcher.flushDeferred(); err != nil {
			t.Fatal(err)
		}
		for executor.Len() > 0 {
			executor.RunNext()
		}
		if !otherDone.Load() {
			t.Fatal("unrelated deferred channel did not complete after flushDeferred")
		}
		assertPeerBatcherIdle(t, batcher)
	})

	t.Run("does_not_promote_newer_or_different_authority_deferred_items", func(t *testing.T) {
		executor := &manualPeerExecutor{}
		link := &recordingPeerLink{}
		batcher, err := newManualPeerBatcher(peerBatcherConfig{
			Link: link, Executor: executor,
			OwnerContext: context.Background(), ExchangeTimeout: time.Minute,
			MaxBatchItems: 8, MaxBatchBytes: 64 << 10,
			MaxQueuedItems: 16, MaxQueuedBytes: 128 << 10,
			MaxTargetQueuedItems: 8, MaxTargetQueuedBytes: 64 << 10,
		})
		if err != nil {
			t.Fatal(err)
		}

		key := ch.ChannelKey("2:no-reorder")
		id := ch.ChannelID{ID: "no-reorder", Type: 2}
		authOld := AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 3}
		authNew := AuthorityID{ChannelEpoch: 1, LeaderTerm: 3, FenceVersion: 3}
		reqs := buildChainedReplicateRequests(t, key, id, authOld, 1, 2, 3)
		newAuthReqs := buildChainedReplicateRequests(t, key, id, authNew, 1, 2, 2)

		// Queue #3 (Base=2, Last=3) under authOld in deferred, then submit urgent #1 (Base=0, Last=1).
		// #3 is NEWER than #1 so MUST NOT be promoted ahead of #1!
		if err := batcher.submitDeferred(context.Background(), 2, reqs[2], func(ReplicateResult, error) {}); err != nil {
			t.Fatal(err)
		}
		if err := batcher.submit(context.Background(), 2, reqs[0], func(ReplicateResult, error) {}); err != nil {
			t.Fatal(err)
		}
		for executor.Len() > 0 {
			executor.RunNext()
		}
		if len(link.batches) != 1 || len(link.batches[0].Items) != 1 || link.batches[0].Items[0].Replicate.Manifest.LastOffset != 1 {
			t.Fatalf("urgent #1 batches = %+v, want only #1 (newer deferred #3 must stay deferred)", link.batches)
		}
		// Now queue authOld #1 in deferred, and submit urgent authNew #2:
		// authority differs, so authOld #1 MUST NOT be promoted ahead of authNew #2.
		link.batches = nil
		if err := batcher.submitDeferred(context.Background(), 2, reqs[0], func(ReplicateResult, error) {}); err != nil {
			t.Fatal(err)
		}
		if err := batcher.submit(context.Background(), 2, newAuthReqs[1], func(ReplicateResult, error) {}); err != nil {
			t.Fatal(err)
		}
		for executor.Len() > 0 {
			executor.RunNext()
		}
		if len(link.batches) != 1 || len(link.batches[0].Items) != 1 || link.batches[0].Items[0].Replicate.Manifest.LeaderTerm != 3 {
			t.Fatalf("different-authority batches = %+v, want only authNew #2", link.batches)
		}
		if err := batcher.flushDeferred(); err != nil {
			t.Fatal(err)
		}
		for executor.Len() > 0 {
			executor.RunNext()
		}
		assertPeerBatcherIdle(t, batcher)
	})

	t.Run("executor_submit_rollback_preserves_promoted_trailing_items_and_counts", func(t *testing.T) {
		var failNext atomic.Bool
		innerExec := &manualPeerExecutor{}
		exec := &failablePeerExecutor{inner: innerExec, failNext: &failNext}
		link := &recordingPeerLink{}
		batcher, err := newManualPeerBatcher(peerBatcherConfig{
			Link: link, Executor: exec, CallbackExecutor: &manualPeerCallbackExecutor{},
			OwnerContext: context.Background(), ExchangeTimeout: time.Minute,
			MaxBatchItems: 8, MaxBatchBytes: 64 << 10,
			MaxQueuedItems: 16, MaxQueuedBytes: 128 << 10,
			MaxTargetQueuedItems: 8, MaxTargetQueuedBytes: 64 << 10,
		})
		if err != nil {
			t.Fatal(err)
		}
		key := ch.ChannelKey("2:rollback")
		id := ch.ChannelID{ID: "rollback", Type: 2}
		auth := AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 3}
		reqs := buildChainedReplicateRequests(t, key, id, auth, 1, 2, 3)

		var completed [2]atomic.Bool
		for i := 0; i < 2; i++ {
			i := i
			if err := batcher.submitDeferred(context.Background(), 2, reqs[i], func(ReplicateResult, error) {
				completed[i].Store(true)
			}); err != nil {
				t.Fatal(err)
			}
		}
		// Force Executor.Submit to fail during urgent submit(#3).
		failNext.Store(true)
		if err := batcher.submit(context.Background(), 2, reqs[2], func(ReplicateResult, error) {
			t.Error("rolled-back urgent callback must not run")
		}); !errors.Is(err, ch.ErrBackpressured) {
			t.Fatalf("submit(#3) under executor failure err = %v, want ErrBackpressured", err)
		}
		// #1 and #2 must still be owned, ordered [1, 2], and drain cleanly on flushDeferred.
		failNext.Store(false)
		if err := batcher.flushDeferred(); err != nil {
			t.Fatal(err)
		}
		for innerExec.Len() > 0 {
			innerExec.RunNext()
		}
		batcher.cfg.CallbackExecutor.(*manualPeerCallbackExecutor).pump()
		if !completed[0].Load() || !completed[1].Load() {
			t.Fatal("deferred #1/#2 lost after urgent rollback")
		}
		if len(link.batches) != 1 || len(link.batches[0].Items) != 2 ||
			link.batches[0].Items[0].Replicate.Manifest.LastOffset != 1 ||
			link.batches[0].Items[1].Replicate.Manifest.LastOffset != 2 {
			t.Fatalf("post-rollback batches = %+v, want [1 2]", link.batches)
		}
		assertPeerBatcherIdle(t, batcher)
	})
}

// TestPeerBatcherSubmitReplicateBatchAtomicityAndBounds verifies atomic batch
// admission, single-RPC delivery, strict queue/byte bounds, and rollback safety
// for peerBatcher.submitReplicateBatch.
func TestPeerBatcherSubmitReplicateBatchAtomicityAndBounds(t *testing.T) {
	executor := &manualPeerExecutor{}
	link := &recordingPeerLink{}
	batcher, err := newManualPeerBatcher(peerBatcherConfig{
		Link: link, Executor: executor,
		OwnerContext: context.Background(), ExchangeTimeout: time.Minute,
		MaxBatchItems: 4, MaxBatchBytes: 16 << 10,
		MaxQueuedItems: 8, MaxQueuedBytes: 64 << 10,
		MaxTargetQueuedItems: 4, MaxTargetQueuedBytes: 32 << 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	key := ch.ChannelKey("2:batch-submit")
	id := ch.ChannelID{ID: "batch-submit", Type: 2}
	auth := AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 3}
	reqs := buildChainedReplicateRequests(t, key, id, auth, 1, 2, 5)

	// Invalid / over-bound submissions must fail cleanly with zero leaked state.
	rec := newRepairBatchCollector(4)
	if err := batcher.submitReplicateBatch(context.Background(), 2, nil, rec); !errors.Is(err, ch.ErrInvalidConfig) {
		t.Fatalf("empty submitReplicateBatch err = %v, want ErrInvalidConfig", err)
	}
	if err := batcher.submitReplicateBatch(context.Background(), 2, reqs[:5], rec); !errors.Is(err, ch.ErrBackpressured) {
		t.Fatalf("over-MaxBatchItems submitReplicateBatch err = %v, want ErrBackpressured", err)
	}
	assertPeerBatcherIdle(t, batcher)

	// Valid 4-item batch delivers in 1 ExchangeBatch RPC and invokes CompleteReplicate for all 4.
	if err := batcher.submitReplicateBatch(context.Background(), 2, reqs[:4], rec); err != nil {
		t.Fatalf("submitReplicateBatch(4) err = %v", err)
	}
	if executor.Len() != 1 {
		t.Fatalf("scheduled drains = %d, want 1", executor.Len())
	}
	for executor.Len() > 0 {
		executor.RunNext()
	}
	select {
	case <-rec.done:
	default:
		t.Fatal("repairBatchCollector did not complete all 4 items")
	}
	if len(link.batches) != 1 || len(link.batches[0].Items) != 4 {
		t.Fatalf("RPC batches = %d items=%d, want 1 batch of 4", len(link.batches), len(link.batches[0].Items))
	}
	for i := 0; i < 4; i++ {
		if rec.errs[i] != nil || !rec.results[i].Status.Durable() || rec.results[i].LastOffset != uint64(i+1) {
			t.Fatalf("rec[%d] = (%+v, %v), want durable offset %d", i, rec.results[i], rec.errs[i], i+1)
		}
	}
	assertPeerBatcherIdle(t, batcher)
}

// TestRuntimeRepairBatchesMultiProposalPageAndHandlesFailureModes verifies
// end-to-end batched repair against real Pebble stores and failure scenarios:
//   - multi-proposal page repaired in 1 ExchangeBatch RPC
//   - mid-batch partial failure preserves durable prefix proofs & cursor
//   - MaxBatchItems chunking splits cleanly across RPCs
//   - follower ReplicateNeedFrom < from rewinds needFrom instead of livelocking
//   - forward progress skips retryDelay sleep between consecutive pages
func TestRuntimeRepairBatchesMultiProposalPageAndHandlesFailureModes(t *testing.T) {
	t.Run("real_pebble_16_proposals_repaired_in_single_rpc", func(t *testing.T) {
		leaderFactory := channelstore.NewMessageDBFactory(t.TempDir())
		t.Cleanup(func() { _ = leaderFactory.Close() })
		followerFactory := channelstore.NewMessageDBFactory(t.TempDir())
		t.Cleanup(func() { _ = followerFactory.Close() })

		leaderStore, err := NewStoreAdapter(StoreAdapterConfig{
			Factory: leaderFactory, MaxBatchItems: 32, MaxBatchBytes: 1 << 20,
		})
		if err != nil {
			t.Fatal(err)
		}
		followerStore, err := NewStoreAdapter(StoreAdapterConfig{
			Factory: followerFactory, MaxBatchItems: 32, MaxBatchBytes: 1 << 20,
		})
		if err != nil {
			t.Fatal(err)
		}
		server, err := NewExchangeServer(ExchangeServerConfig{
			LocalNode: 2, Store: followerStore, MaxBatchItems: 32, MaxBatchBytes: 1 << 20,
		})
		if err != nil {
			t.Fatal(err)
		}

		key := ch.ChannelKey("2:batch-repair-16")
		id := ch.ChannelID{ID: "batch-repair-16", Type: 2}
		auth := Authority{
			Key: key, ChannelID: id,
			ID:     AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 3},
			Leader: 1, Voters: []ch.NodeID{1, 2, 3}, WriteQuorum: 2,
		}
		muts := buildChainedRepairMutations(t, key, id, auth.ID, 16)
		if res := leaderStore.Sync(context.Background(), muts); len(res) != 16 || !res[15].Outcome.Durable() {
			t.Fatalf("leader Sync(16) failed: %+v", res)
		}

		var rpcCount atomic.Int32
		link := exchangeServerCountingLink{
			from: 1, server: server,
			onResponse: func(ExchangeBatchResult) { rpcCount.Add(1) },
		}
		batcher, err := newPeerBatcher(peerBatcherConfig{
			Link: link, Executor: inlinePeerExecutor{}, CallbackExecutor: inlinePeerExecutor{},
			OwnerContext: context.Background(), ExchangeTimeout: 5 * time.Second,
			MaxBatchItems: 32, MaxBatchBytes: 1 << 20,
			MaxQueuedItems: 64, MaxQueuedBytes: 4 << 20,
			MaxTargetQueuedItems: 32, MaxTargetQueuedBytes: 2 << 20,
			MaxTargetFlight: 4,
		})
		if err != nil {
			t.Fatal(err)
		}
		var maxProof atomic.Uint64
		owner := &runtimeRepairOwner{
			ctx: context.Background(), store: leaderStore, peers: batcher,
			timeout: 5 * time.Second, maxPageBytes: 512 << 10, retryDelay: 10 * time.Millisecond,
			onProof: func(_ ch.ChannelKey, _ AuthorityID, _ ch.NodeID, durableThrough, _ uint64) {
				maxProof.Store(durableThrough)
			},
		}
		repair := followerRepair{
			channelKey: key, channelID: id, leader: 1, follower: 2,
			needFrom: 1, manifest: muts[15].Manifest, committed: 16, writer: auth.ID,
		}
		outcome := owner.repairOutcome(context.Background(), repair)
		if !outcome.succeeded || outcome.next != 17 {
			t.Fatalf("repairOutcome(16) = %+v, want succeeded=true next=17", outcome)
		}
		if got := rpcCount.Load(); got != 1 {
			t.Fatalf("Exchange RPCs for 16-proposal page = %d, want 1", got)
		}
		if got := maxProof.Load(); got != 16 {
			t.Fatalf("recorded durable proof = %d, want 16", got)
		}
		loaded, err := followerStore.Load(context.Background(), LoadBatch{Items: []LoadRequest{{ChannelKey: key, ChannelID: id}}})
		if err != nil || len(loaded.Items) != 1 || loaded.Items[0].State.LEO != 16 || loaded.Items[0].State.Committed != 16 {
			t.Fatalf("follower state after repair = %+v, err=%v; want LEO=16 HW=16", loaded, err)
		}
	})

	t.Run("mid_batch_partial_failure_retains_durable_prefix_and_proofs", func(t *testing.T) {
		leaderFactory := channelstore.NewMemoryFactory()
		leaderStore, err := NewStoreAdapter(StoreAdapterConfig{
			Factory: leaderFactory, MaxBatchItems: 16, MaxBatchBytes: 256 << 10,
		})
		if err != nil {
			t.Fatal(err)
		}
		key := ch.ChannelKey("2:partial-fail")
		id := ch.ChannelID{ID: "partial-fail", Type: 2}
		auth := AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 3}
		muts := buildChainedRepairMutations(t, key, id, auth, 6)
		if res := leaderStore.Sync(context.Background(), muts); len(res) != 6 || !res[5].Outcome.Durable() {
			t.Fatalf("leader Sync(6) failed: %+v", res)
		}

		// Link accepts offsets 1..3 as Durable and rejects 4..6 as Backpressured.
		link := &probeCountingPeerLink{
			onReplicate: func(req ReplicateRequest) ReplicateResult {
				if req.Manifest.LastOffset <= 3 {
					return ReplicateResult{
						Status: ReplicateDurable, LastOffset: req.Manifest.LastOffset,
						Proof: replicateProofFor(req),
					}
				}
				return ReplicateResult{Status: ReplicateBackpressured}
			},
		}
		batcher, err := newPeerBatcher(peerBatcherConfig{
			Link: link, Executor: inlinePeerExecutor{}, CallbackExecutor: inlinePeerExecutor{},
			OwnerContext: context.Background(), ExchangeTimeout: 5 * time.Second,
			MaxBatchItems: 16, MaxBatchBytes: 256 << 10,
			MaxQueuedItems: 64, MaxQueuedBytes: 1 << 20,
			MaxTargetQueuedItems: 32, MaxTargetQueuedBytes: 512 << 10,
			MaxTargetFlight: 4,
		})
		if err != nil {
			t.Fatal(err)
		}
		var proofOffsets []uint64
		owner := &runtimeRepairOwner{
			ctx: context.Background(), store: leaderStore, peers: batcher,
			timeout: 5 * time.Second, maxPageBytes: 128 << 10, retryDelay: 10 * time.Millisecond,
			onProof: func(_ ch.ChannelKey, _ AuthorityID, _ ch.NodeID, durableThrough, _ uint64) {
				proofOffsets = append(proofOffsets, durableThrough)
			},
		}
		repair := followerRepair{
			channelKey: key, channelID: id, leader: 1, follower: 2,
			needFrom: 1, manifest: muts[5].Manifest, committed: 6, writer: auth,
		}
		outcome := owner.repairOutcome(context.Background(), repair)
		if outcome.succeeded || outcome.next != 4 {
			t.Fatalf("partial repairOutcome = %+v, want succeeded=false next=4", outcome)
		}
		if !reflect.DeepEqual(proofOffsets, []uint64{1, 2, 3}) {
			t.Fatalf("recorded proofs = %v, want [1 2 3] only", proofOffsets)
		}
	})

	t.Run("chunks_by_max_batch_items", func(t *testing.T) {
		leaderStore, err := NewStoreAdapter(StoreAdapterConfig{
			Factory: channelstore.NewMemoryFactory(), MaxBatchItems: 16, MaxBatchBytes: 256 << 10,
		})
		if err != nil {
			t.Fatal(err)
		}
		key := ch.ChannelKey("2:chunked")
		id := ch.ChannelID{ID: "chunked", Type: 2}
		auth := AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 3}
		muts := buildChainedRepairMutations(t, key, id, auth, 8)
		if res := leaderStore.Sync(context.Background(), muts); len(res) != 8 || !res[7].Outcome.Durable() {
			t.Fatalf("leader Sync(8) failed: %+v", res)
		}
		var mu sync.Mutex
		var batchSizes []int
		link := readinessPeerLinkFunc(func(_ context.Context, _ ch.NodeID, batch ExchangeBatch) (ExchangeBatchResult, error) {
			mu.Lock()
			batchSizes = append(batchSizes, len(batch.Items))
			mu.Unlock()
			out := ExchangeBatchResult{Version: ExchangeVersion, Items: make([]ExchangeItemResult, len(batch.Items))}
			for i, item := range batch.Items {
				out.Items[i] = durableExchangeResult(item)
			}
			return out, nil
		})
		batcher, err := newPeerBatcher(peerBatcherConfig{
			Link: link, Executor: inlinePeerExecutor{}, CallbackExecutor: inlinePeerExecutor{},
			OwnerContext: context.Background(), ExchangeTimeout: 5 * time.Second,
			MaxBatchItems: 3, MaxBatchBytes: 256 << 10,
			MaxQueuedItems: 16, MaxQueuedBytes: 1 << 20,
			MaxTargetQueuedItems: 8, MaxTargetQueuedBytes: 512 << 10,
			MaxTargetFlight: 4,
		})
		if err != nil {
			t.Fatal(err)
		}
		owner := &runtimeRepairOwner{
			ctx: context.Background(), store: leaderStore, peers: batcher,
			timeout: 5 * time.Second, maxPageBytes: 128 << 10, retryDelay: 10 * time.Millisecond,
		}
		repair := followerRepair{
			channelKey: key, channelID: id, leader: 1, follower: 2,
			needFrom: 1, manifest: muts[7].Manifest, committed: 8, writer: auth,
		}
		outcome := owner.repairOutcome(context.Background(), repair)
		if !outcome.succeeded || outcome.next != 9 {
			t.Fatalf("chunked repairOutcome = %+v, want succeeded=true next=9", outcome)
		}
		if !reflect.DeepEqual(batchSizes, []int{3, 3, 2}) {
			t.Fatalf("chunk batch sizes = %v, want [3 3 2]", batchSizes)
		}
	})

	t.Run("rewinds_needFrom_when_follower_reports_earlier_gap_instead_of_livelocking", func(t *testing.T) {
		leaderStore, err := NewStoreAdapter(StoreAdapterConfig{
			Factory: channelstore.NewMemoryFactory(), MaxBatchItems: 16, MaxBatchBytes: 256 << 10,
		})
		if err != nil {
			t.Fatal(err)
		}
		followerStore, err := NewStoreAdapter(StoreAdapterConfig{
			Factory: channelstore.NewMemoryFactory(), MaxBatchItems: 16, MaxBatchBytes: 256 << 10,
		})
		if err != nil {
			t.Fatal(err)
		}
		server, err := NewExchangeServer(ExchangeServerConfig{
			LocalNode: 2, Store: followerStore, MaxBatchItems: 16, MaxBatchBytes: 256 << 10,
		})
		if err != nil {
			t.Fatal(err)
		}
		key := ch.ChannelKey("2:rewind-gap")
		id := ch.ChannelID{ID: "rewind-gap", Type: 2}
		auth := Authority{
			Key: key, ChannelID: id,
			ID:     AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 3},
			Leader: 1, Voters: []ch.NodeID{1, 2, 3}, WriteQuorum: 2,
		}
		muts := buildChainedRepairMutations(t, key, id, auth.ID, 6)
		if res := leaderStore.Sync(context.Background(), muts); len(res) != 6 || !res[5].Outcome.Durable() {
			t.Fatalf("leader Sync(6) failed: %+v", res)
		}
		// Follower only has proposal #1 (LEO=1), NOT #2..#4!
		if res := followerStore.Sync(context.Background(), muts[:1]); len(res) != 1 || !res[0].Outcome.Durable() {
			t.Fatalf("follower Sync(1) failed: %+v", res)
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		batcher, err := newPeerBatcher(peerBatcherConfig{
			Link:     exchangeServerCountingLink{from: 1, server: server},
			Executor: inlinePeerExecutor{}, CallbackExecutor: inlinePeerExecutor{},
			OwnerContext: ctx, ExchangeTimeout: 5 * time.Second,
			MaxBatchItems: 16, MaxBatchBytes: 256 << 10,
			MaxQueuedItems: 64, MaxQueuedBytes: 1 << 20,
			MaxTargetQueuedItems: 32, MaxTargetQueuedBytes: 512 << 10,
			MaxTargetFlight: 4,
		})
		if err != nil {
			t.Fatal(err)
		}
		owner, err := newRuntimeRepairOwner(runtimeRepairOwnerConfig{
			Context: ctx, Store: leaderStore, Peers: batcher,
			Workers: 1, Timeout: 5 * time.Second, RetryDelay: 500 * time.Millisecond,
			MaxPageBytes: 128 << 10, MaxPending: 16,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			cancel()
			_ = owner.Close(context.Background())
		}()
		owner.InstallAuthority(auth)

		// Record repair starting at needFrom=5 (e.g. from timeout or committed refresh)
		// even though follower is at LEO=1 (actual needFrom=2).
		start := time.Now()
		owner.RecordFollowerRepair(followerRepair{
			channelKey: key, channelID: id, leader: 1, follower: 2,
			needFrom: 5, manifest: muts[5].Manifest, committed: 6, writer: auth.ID,
		})

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if owner.pendingCount() == 0 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if owner.pendingCount() != 0 {
			t.Fatalf("repair livelocked with needFrom > follower.LEO+1 (pending=%d)", owner.pendingCount())
		}
		// Because rewind resets failures=0 and skips retryDelay (500ms), recovery
		// should complete well under 300ms instead of sleeping 500ms.
		if elapsed := time.Since(start); elapsed >= 350*time.Millisecond {
			t.Fatalf("rewind repair slept retryDelay: elapsed=%v, want < 350ms", elapsed)
		}
		loaded, err := followerStore.Load(context.Background(), LoadBatch{Items: []LoadRequest{{ChannelKey: key, ChannelID: id}}})
		if err != nil || len(loaded.Items) != 1 || loaded.Items[0].State.LEO != 6 {
			t.Fatalf("follower state after rewind repair = %+v, err=%v; want LEO=6", loaded, err)
		}
	})

	t.Run("zero_sleep_between_pages_when_making_forward_progress", func(t *testing.T) {
		leaderStore, err := NewStoreAdapter(StoreAdapterConfig{
			Factory: channelstore.NewMemoryFactory(), MaxBatchItems: 256, MaxBatchBytes: 4 << 20,
		})
		if err != nil {
			t.Fatal(err)
		}
		followerStore, err := NewStoreAdapter(StoreAdapterConfig{
			Factory: channelstore.NewMemoryFactory(), MaxBatchItems: 256, MaxBatchBytes: 4 << 20,
		})
		if err != nil {
			t.Fatal(err)
		}
		server, err := NewExchangeServer(ExchangeServerConfig{
			LocalNode: 2, Store: followerStore, MaxBatchItems: 256, MaxBatchBytes: 4 << 20,
		})
		if err != nil {
			t.Fatal(err)
		}
		key := ch.ChannelKey("2:multi-page-nosleep")
		id := ch.ChannelID{ID: "multi-page-nosleep", Type: 2}
		auth := Authority{
			Key: key, ChannelID: id,
			ID:     AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 3},
			Leader: 1, Voters: []ch.NodeID{1, 2, 3}, WriteQuorum: 2,
		}
		// 270 proposals -> spans 2 recovery pages (256 + 14).
		muts := buildChainedRepairMutations(t, key, id, auth.ID, 270)
		for off := 0; off < len(muts); off += 64 {
			end := min(off+64, len(muts))
			res := leaderStore.Sync(context.Background(), muts[off:end])
			if len(res) != end-off || !res[len(res)-1].Outcome.Durable() {
				t.Fatalf("leader Sync(%d..%d) failed", off, end)
			}
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		batcher, err := newPeerBatcher(peerBatcherConfig{
			Link:     exchangeServerCountingLink{from: 1, server: server},
			Executor: inlinePeerExecutor{}, CallbackExecutor: inlinePeerExecutor{},
			OwnerContext: ctx, ExchangeTimeout: 5 * time.Second,
			MaxBatchItems: 256, MaxBatchBytes: 4 << 20,
			MaxQueuedItems: 512, MaxQueuedBytes: 8 << 20,
			MaxTargetQueuedItems: 256, MaxTargetQueuedBytes: 4 << 20,
			MaxTargetFlight: 4,
		})
		if err != nil {
			t.Fatal(err)
		}
		// Huge RetryDelay (500ms) makes any unwanted sleep between pages immediately obvious.
		owner, err := newRuntimeRepairOwner(runtimeRepairOwnerConfig{
			Context: ctx, Store: leaderStore, Peers: batcher,
			Workers: 1, Timeout: 5 * time.Second, RetryDelay: 500 * time.Millisecond,
			MaxPageBytes: 1 << 20, MaxPending: 16,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			cancel()
			_ = owner.Close(context.Background())
		}()
		owner.InstallAuthority(auth)

		start := time.Now()
		owner.RecordFollowerRepair(followerRepair{
			channelKey: key, channelID: id, leader: 1, follower: 2,
			needFrom: 1, manifest: muts[len(muts)-1].Manifest, committed: 270, writer: auth.ID,
		})
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if owner.pendingCount() == 0 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if owner.pendingCount() != 0 {
			t.Fatalf("multi-page repair did not finish (pending=%d)", owner.pendingCount())
		}
		if elapsed := time.Since(start); elapsed >= 350*time.Millisecond {
			t.Fatalf("multi-page repair with forward progress slept RetryDelay: elapsed=%v, want < 350ms", elapsed)
		}
		loaded, err := followerStore.Load(context.Background(), LoadBatch{Items: []LoadRequest{{ChannelKey: key, ChannelID: id}}})
		if err != nil || len(loaded.Items) != 1 || loaded.Items[0].State.LEO != 270 {
			t.Fatalf("follower state after 270-proposal repair = %+v, err=%v; want LEO=270", loaded, err)
		}
	})

	t.Run("halves_chunk_when_remote_follower_store_has_smaller_max_batch_items", func(t *testing.T) {
		leaderStore, err := NewStoreAdapter(StoreAdapterConfig{
			Factory: channelstore.NewMemoryFactory(), MaxBatchItems: 16, MaxBatchBytes: 256 << 10,
		})
		if err != nil {
			t.Fatal(err)
		}
		// Remote follower store only accepts MaxBatchItems=4 while leader peerBatcher allows 16.
		followerStore, err := NewStoreAdapter(StoreAdapterConfig{
			Factory: channelstore.NewMemoryFactory(), MaxBatchItems: 4, MaxBatchBytes: 256 << 10,
		})
		if err != nil {
			t.Fatal(err)
		}
		server, err := NewExchangeServer(ExchangeServerConfig{
			LocalNode: 2, Store: followerStore, MaxBatchItems: 16, MaxBatchBytes: 256 << 10,
		})
		if err != nil {
			t.Fatal(err)
		}
		key := ch.ChannelKey("2:smaller-remote-batch")
		id := ch.ChannelID{ID: "smaller-remote-batch", Type: 2}
		auth := AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 3}
		muts := buildChainedRepairMutations(t, key, id, auth, 10)
		if res := leaderStore.Sync(context.Background(), muts); len(res) != 10 || !res[9].Outcome.Durable() {
			t.Fatalf("leader Sync(10) failed")
		}
		batcher, err := newPeerBatcher(peerBatcherConfig{
			Link:     exchangeServerCountingLink{from: 1, server: server},
			Executor: inlinePeerExecutor{}, CallbackExecutor: inlinePeerExecutor{},
			OwnerContext: context.Background(), ExchangeTimeout: 5 * time.Second,
			MaxBatchItems: 16, MaxBatchBytes: 256 << 10,
			MaxQueuedItems: 64, MaxQueuedBytes: 1 << 20,
			MaxTargetQueuedItems: 32, MaxTargetQueuedBytes: 512 << 10,
			MaxTargetFlight: 4,
		})
		if err != nil {
			t.Fatal(err)
		}
		owner := &runtimeRepairOwner{
			ctx: context.Background(), store: leaderStore, peers: batcher,
			timeout: 5 * time.Second, maxPageBytes: 128 << 10, retryDelay: 10 * time.Millisecond,
		}
		repair := followerRepair{
			channelKey: key, channelID: id, leader: 1, follower: 2,
			needFrom: 1, manifest: muts[9].Manifest, committed: 10, writer: auth,
		}
		outcome := owner.repairOutcome(context.Background(), repair)
		if !outcome.succeeded || outcome.next != 11 {
			t.Fatalf("repairOutcome(smaller remote MaxBatchItems) = %+v, want succeeded=true next=11", outcome)
		}
		loaded, err := followerStore.Load(context.Background(), LoadBatch{Items: []LoadRequest{{ChannelKey: key, ChannelID: id}}})
		if err != nil || len(loaded.Items) != 1 || loaded.Items[0].State.LEO != 10 {
			t.Fatalf("follower state = %+v, err=%v; want LEO=10", loaded, err)
		}
	})
}

func buildChainedRepairMutations(t *testing.T, key ch.ChannelKey, id ch.ChannelID, auth AuthorityID, count int) []Mutation {
	t.Helper()
	out := make([]Mutation, 0, count)
	var prev ch.EntryIdentity
	for i := 1; i <= count; i++ {
		idx := uint64(i)
		payload := []byte(fmt.Sprintf("msg-%d", i))
		rec := ch.Record{
			ID: 50000 + idx, Epoch: auth.ChannelEpoch, FromUID: "sender",
			ClientMsgNo: fmt.Sprintf("c-%d", i), Payload: payload, SizeBytes: len(payload), ServerTimestampMS: int64(i),
		}
		var cmd ch.CommandID
		binary.BigEndian.PutUint64(cmd[24:], idx)
		manifest, entries, ok := ch.SealProposalManifest(ch.ProposalManifest{
			Version: ch.ProposalManifestVersion, ChannelEpoch: auth.ChannelEpoch,
			LeaderTerm: auth.LeaderTerm, FenceVersion: auth.FenceVersion,
			CommandID: cmd, BaseOffset: idx - 1, LastOffset: idx,
			PreviousTerm: prev.LeaderTerm, PreviousIndex: prev.Index, PreviousDigest: prev.Digest,
		}, []ch.Record{rec})
		if !ok || len(entries) != 1 {
			t.Fatalf("SealProposalManifest(%d) failed", i)
		}
		out = append(out, Mutation{
			ChannelKey: key, ChannelID: id, Manifest: manifest, Records: []ch.Record{rec},
			Committed: idx, Writer: auth,
		})
		prev = entries[0]
	}
	return out
}

func buildChainedReplicateRequests(t *testing.T, key ch.ChannelKey, id ch.ChannelID, auth AuthorityID, leader, follower ch.NodeID, count int) []ReplicateRequest {
	t.Helper()
	payloads := make([][]byte, count)
	for i := range payloads {
		payloads[i] = []byte(fmt.Sprintf("p-%d", i+1))
	}
	return buildChainedReplicateRequestsWithPayloads(t, key, id, auth, leader, follower, payloads)
}

var batchedRepairTestMsgID atomic.Uint64

func buildChainedReplicateRequestsWithPayloads(t *testing.T, key ch.ChannelKey, id ch.ChannelID, auth AuthorityID, leader, follower ch.NodeID, payloads [][]byte) []ReplicateRequest {
	t.Helper()
	out := make([]ReplicateRequest, 0, len(payloads))
	var prev ch.EntryIdentity
	for i, payload := range payloads {
		idx := uint64(i + 1)
		msgID := 70000 + batchedRepairTestMsgID.Add(1)
		rec := ch.Record{
			ID: msgID, Epoch: auth.ChannelEpoch, FromUID: "sender",
			ClientMsgNo: fmt.Sprintf("r-%s-%d-%d", id.ID, auth.LeaderTerm, i+1), Payload: append([]byte(nil), payload...),
			SizeBytes: len(payload), ServerTimestampMS: int64(i + 1),
		}
		var cmd ch.CommandID
		binary.BigEndian.PutUint64(cmd[16:24], auth.LeaderTerm)
		binary.BigEndian.PutUint64(cmd[24:], idx)
		manifest, entries, ok := ch.SealProposalManifest(ch.ProposalManifest{
			Version: ch.ProposalManifestVersion, ChannelEpoch: auth.ChannelEpoch,
			LeaderTerm: auth.LeaderTerm, FenceVersion: auth.FenceVersion,
			CommandID: cmd, BaseOffset: idx - 1, LastOffset: idx,
			PreviousTerm: prev.LeaderTerm, PreviousIndex: prev.Index, PreviousDigest: prev.Digest,
		}, []ch.Record{rec})
		if !ok || len(entries) != 1 {
			t.Fatalf("SealProposalManifest(%d) failed", i+1)
		}
		out = append(out, ReplicateRequest{
			ChannelKey: key, ChannelID: id, Leader: leader, Follower: follower,
			Manifest: manifest, Records: []ch.Record{rec}, Committed: idx, Writer: auth,
		})
		prev = entries[0]
	}
	return out
}

func assertPeerBatcherIdle(t *testing.T, b *peerBatcher) {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ownedItems != 0 || b.ownedBytes != 0 || len(b.ownedByChannel) != 0 {
		t.Fatalf("peerBatcher leaked ownership: items=%d bytes=%d channels=%v", b.ownedItems, b.ownedBytes, b.ownedByChannel)
	}
	for node, target := range b.targets {
		if target.ownedItems != 0 || target.ownedBytes != 0 || len(target.inflight) != 0 || len(target.trailingCount) != 0 {
			t.Fatalf("target %d leaked state: items=%d bytes=%d inflight=%v trailing=%v", node, target.ownedItems, target.ownedBytes, target.inflight, target.trailingCount)
		}
	}
}

type exchangeServerCountingLink struct {
	from       ch.NodeID
	server     *ExchangeServer
	onResponse func(ExchangeBatchResult)
}

func (l exchangeServerCountingLink) Exchange(ctx context.Context, _ ch.NodeID, batch ExchangeBatch) (ExchangeBatchResult, error) {
	resp, err := l.server.Handle(ctx, l.from, batch)
	if err == nil && l.onResponse != nil {
		l.onResponse(resp)
	}
	return resp, err
}

type failablePeerExecutor struct {
	inner    *manualPeerExecutor
	failNext *atomic.Bool
}

func (e *failablePeerExecutor) Submit(task func()) error {
	if e.failNext.Load() {
		return ch.ErrBackpressured
	}
	return e.inner.Submit(task)
}
