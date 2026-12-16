package replication

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
)

// TestRuntimeRepairUnderConcurrentLeaderTailGrowthAvoidsStaleMetaProbeStorm
// reproduces the 4,000 QPS active-leader repair livelock: when a hot channel
// appends new proposals (advancing LEO/HW) between Load and Fetch, follower
// repair must still succeed in one pass without failing ErrStaleMeta or
// spamming network Probe RPCs via resumeRepairAtVerifiedTail.
func TestRuntimeRepairUnderConcurrentLeaderTailGrowthAvoidsStaleMetaProbeStorm(t *testing.T) {
	factory := channelstore.NewMessageDBFactory(t.TempDir())
	t.Cleanup(func() { _ = factory.Close() })
	adapter, err := NewStoreAdapter(StoreAdapterConfig{
		Factory: factory, MaxBatchItems: 8, MaxBatchBytes: 256 << 10,
	})
	if err != nil {
		t.Fatalf("NewStoreAdapter() error = %v", err)
	}

	key := ch.ChannelKey("2:hot-repair")
	id := ch.ChannelID{ID: "hot-repair", Type: 2}
	auth := Authority{
		Key: key, ChannelID: id,
		ID:     AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 3},
		Leader: 1, Voters: []ch.NodeID{1, 2, 3}, WriteQuorum: 2,
	}

	// Build 3 chained proposals under auth.
	m1, e1 := buildChainedRepairMutation(t, key, id, auth.ID, 1, 0, ch.EntryIdentity{}, []byte("msg-1"))
	m2, e2 := buildChainedRepairMutation(t, key, id, auth.ID, 2, 1, e1, []byte("msg-2"))
	m3, _ := buildChainedRepairMutation(t, key, id, auth.ID, 3, 2, e2, []byte("msg-3"))

	// Leader persists proposals 1 and 2 initially.
	m1.Committed, m2.Committed = 1, 2
	if res := adapter.Sync(context.Background(), []Mutation{m1, m2}); len(res) != 2 || !res[0].Outcome.Durable() || !res[1].Outcome.Durable() {
		t.Fatalf("initial Sync(1..2) = %+v", res)
	}

	// Load frontier at LEO=2 BEFORE proposal 3 arrives.
	loaded, err := adapter.Load(context.Background(), LoadBatch{Items: []LoadRequest{{
		ChannelKey: key, ChannelID: id, ProbeIndexes: []uint64{1},
	}}})
	if err != nil || len(loaded.Items) != 1 || loaded.Items[0].Err != nil || loaded.Items[0].State.LEO != 2 {
		t.Fatalf("Load(LEO=2) = %+v, err=%v", loaded, err)
	}

	// Concurrently append proposal 3 on the hot leader (LEO advances 2 -> 3, HW 2 -> 3).
	m3.Committed = 3
	if res := adapter.Sync(context.Background(), []Mutation{m3}); len(res) != 1 || !res[0].Outcome.Durable() {
		t.Fatalf("concurrent Sync(3) = %+v", res)
	}

	// External donor Store.Fetch MUST remain strict and still return ErrStaleMeta.
	externalFetch := adapter.Fetch(context.Background(), []FetchRange{{
		ChannelKey: key, ChannelID: id, Expected: loaded.Items[0].State,
		From: 2, Through: 2, Previous: loaded.Items[0].Entries[0].Identity, MaxBytes: 64 << 10,
	}})
	if len(externalFetch) != 1 || !errors.Is(externalFetch[0].Err, ch.ErrStaleMeta) {
		t.Fatalf("external donor Fetch after tail growth = %+v, want ErrStaleMeta", externalFetch)
	}

	// Now run runtimeRepairOwner.repairFromFrontier with the stale-LEO LoadResult
	// (simulating the exact race between Load at LEO=2 and concurrent append to LEO=3).
	var probeCalls atomic.Int32
	var replicateCalls atomic.Int32
	link := &probeCountingPeerLink{
		onProbe: func() { probeCalls.Add(1) },
		onReplicate: func(req ReplicateRequest) ReplicateResult {
			replicateCalls.Add(1)
			return ReplicateResult{
				Status: ReplicateDurable, LastOffset: req.Manifest.LastOffset,
				Proof: replicateProofFor(req),
			}
		},
	}
	batcher, err := newPeerBatcher(peerBatcherConfig{
		Link: link, Executor: inlinePeerExecutor{}, CallbackExecutor: inlinePeerExecutor{},
		OwnerContext: context.Background(), ExchangeTimeout: 5 * time.Second,
		MaxBatchItems: 8, MaxBatchBytes: 64 << 10,
		MaxQueuedItems: 32, MaxQueuedBytes: 256 << 10,
		MaxTargetQueuedItems: 16, MaxTargetQueuedBytes: 128 << 10,
		MaxTargetFlight: 4,
	})
	if err != nil {
		t.Fatalf("newPeerBatcher() error = %v", err)
	}
	owner := &runtimeRepairOwner{
		ctx: context.Background(), store: adapter, peers: batcher,
		timeout: 5 * time.Second, maxPageBytes: 64 << 10, retryDelay: 10 * time.Millisecond,
	}
	repair := followerRepair{
		channelKey: key, channelID: id, leader: 1, follower: 2,
		needFrom: 2, manifest: m2.Manifest, committed: 2, writer: auth.ID,
	}
	next, ok := owner.repairFromFrontier(context.Background(), repair, loaded.Items[0])
	if !ok || next != 3 {
		t.Fatalf("repairFromFrontier() under concurrent tail growth = (next=%d, ok=%v), want (3, true)", next, ok)
	}
	if probeCalls.Load() != 0 {
		t.Fatalf("repairFromFrontier() sent %d Probe RPCs during normal tail growth, want 0", probeCalls.Load())
	}
	if replicateCalls.Load() != 1 {
		t.Fatalf("repairFromFrontier() sent %d Replicate RPCs, want 1", replicateCalls.Load())
	}
}

// TestRuntimeRepairErrStaleMetaFallbackDoesNotSpamProbe verifies that even when
// a custom ReplicaStore returns ErrStaleMeta from Fetch, repairFromFrontier
// returns retryable failure directly without invoking resumeRepairAtVerifiedTail
// (whose unchanged-frontier check is guaranteed to fail when expected is stale).
func TestRuntimeRepairErrStaleMetaFallbackDoesNotSpamProbe(t *testing.T) {
	var probeCalls atomic.Int32
	link := &probeCountingPeerLink{
		onProbe: func() { probeCalls.Add(1) },
	}
	batcher, err := newPeerBatcher(peerBatcherConfig{
		Link: link, Executor: inlinePeerExecutor{}, CallbackExecutor: inlinePeerExecutor{},
		OwnerContext: context.Background(), ExchangeTimeout: 5 * time.Second,
		MaxBatchItems: 8, MaxBatchBytes: 64 << 10,
		MaxQueuedItems: 32, MaxQueuedBytes: 256 << 10,
		MaxTargetQueuedItems: 16, MaxTargetQueuedBytes: 128 << 10,
		MaxTargetFlight: 4,
	})
	if err != nil {
		t.Fatalf("newPeerBatcher() error = %v", err)
	}
	store := &recordingReplicaStore{
		fetchResults: []FetchRangeResult{{Err: ch.ErrStaleMeta}},
	}
	owner := &runtimeRepairOwner{
		ctx: context.Background(), store: store, peers: batcher,
		timeout: 5 * time.Second, maxPageBytes: 64 << 10, retryDelay: 10 * time.Millisecond,
	}
	key := ch.ChannelKey("2:stale-fallback")
	id := ch.ChannelID{ID: "stale-fallback", Type: 2}
	manifest := ch.ProposalManifest{
		Version: ch.ProposalManifestVersion, ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1,
		CommandID: ch.CommandID{31: 1}, BaseOffset: 0, LastOffset: 1,
	}
	repair := followerRepair{
		channelKey: key, channelID: id, leader: 1, follower: 2,
		needFrom: 1, manifest: manifest, committed: 1,
	}
	next, ok := owner.repairFromFrontier(context.Background(), repair, LoadResult{
		State: ReplicaState{LEO: 1, Committed: 1, Manifest: manifest},
	})
	if ok || next != 1 {
		t.Fatalf("repairFromFrontier(ErrStaleMeta) = (%d, %v), want (1, false)", next, ok)
	}
	if probeCalls.Load() != 0 {
		t.Fatalf("ErrStaleMeta triggered %d useless Probe RPCs, want 0", probeCalls.Load())
	}
}

// TestPeerBatcherMixedKindQueueScanZeroAllocContract verifies that mixed-kind
// queues (e.g. blocked Replicate head + Probe items + ready Replicate tail)
// preserve per-channel ordering barriers while allocating 0 times in steady state.
func TestPeerBatcherMixedKindQueueScanZeroAllocContract(t *testing.T) {
	link := &probeCountingPeerLink{}
	batcher, err := newManualPeerBatcher(peerBatcherConfig{
		Link: link, Executor: &manualPeerExecutor{submitted: make(chan struct{}, 8)},
		OwnerContext: context.Background(), ExchangeTimeout: 5 * time.Second,
		MaxBatchItems: 8, MaxBatchBytes: 64 << 10,
		MaxQueuedItems: 64, MaxQueuedBytes: 256 << 10,
		MaxTargetQueuedItems: 32, MaxTargetQueuedBytes: 128 << 10,
		MaxTargetFlight: 4,
	})
	if err != nil {
		t.Fatalf("newPeerBatcher() error = %v", err)
	}
	target := &peerTargetQueue{
		owner: batcher, node: 2,
		inflight: map[ch.ChannelKey]struct{}{"1:busy": {}},
	}
	batcher.targets[2] = target

	busyRep := queuedPeerItem{kind: ExchangeReplicate, replicate: ReplicateRequest{ChannelKey: "1:busy"}, bytes: 64}
	probeChA := queuedPeerItem{kind: ExchangeProbe, probe: &ProbeRequest{ChannelKey: "1:ch-a"}, bytes: 32}
	repChA := queuedPeerItem{kind: ExchangeReplicate, replicate: ReplicateRequest{ChannelKey: "1:ch-a"}, bytes: 64}
	probeChB := queuedPeerItem{kind: ExchangeProbe, probe: &ProbeRequest{ChannelKey: "1:ch-b"}, bytes: 32}
	readyChC := queuedPeerItem{kind: ExchangeReplicate, replicate: ReplicateRequest{ChannelKey: "1:ch-c"}, bytes: 64}

	// Verify ordering barrier: ch-a has an earlier Probe, so repChA MUST stay blocked;
	// only readyChC may be taken in the Replicate batch.
	target.urgent = []queuedPeerItem{busyRep, probeChA, repChA, probeChB, readyChC}
	dst := make([]queuedPeerItem, 0, 8)
	taken := batcher.takeBatchInto(dst, 2, peerWorkUrgent)
	if len(taken) != 1 || taken[0].channelKey() != "1:ch-c" {
		t.Fatalf("takeBatchInto(mixed-kind) = %+v, want only 1:ch-c (ch-a blocked by earlier probe)", taken)
	}
	delete(target.inflight, "1:ch-c")

	// Steady-state mixed-kind takeBatchInto MUST allocate 0 times (no per-scan blocked maps).
	template := []queuedPeerItem{busyRep, probeChA, repChA, probeChB, readyChC}
	buf := make([]queuedPeerItem, len(template))
	allocs := testing.AllocsPerRun(200, func() {
		copy(buf, template)
		target.urgent = buf
		got := batcher.takeBatchInto(dst, 2, peerWorkUrgent)
		if len(got) != 1 || got[0].channelKey() != "1:ch-c" {
			t.Fatalf("steady takeBatchInto mismatch: len=%d", len(got))
		}
		delete(target.inflight, "1:ch-c")
	})
	if allocs != 0 {
		t.Fatalf("steady mixed-kind takeBatchInto allocs = %.1f, want 0", allocs)
	}
}

// TestLocalRepairStateCompatibleSafetyBounds verifies every accept/reject edge
// of localRepairStateCompatible so active-leader repair accepts monotonic tail
// and HW growth while strictly rejecting rollbacks, same-LEO rewrites, and
// authority regressions or supersessions.
func TestLocalRepairStateCompatibleSafetyBounds(t *testing.T) {
	baseManifest := ch.ProposalManifest{
		Version: ch.ProposalManifestVersion, ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 3,
		CommandID: ch.CommandID{31: 1}, BaseOffset: 0, LastOffset: 5,
	}
	baseTail := ch.EntryIdentity{Index: 5, ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 3}
	expected := ReplicaState{LEO: 5, Committed: 4, Manifest: baseManifest, TailIdentity: baseTail}
	maxAuth := AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 3}

	// Exact match -> accept.
	if !localRepairStateCompatible(expected, expected, maxAuth) {
		t.Fatal("exact match rejected")
	}
	// HW advance at unchanged LEO -> accept.
	hwAdvanced := expected
	hwAdvanced.Committed = 5
	if !localRepairStateCompatible(expected, hwAdvanced, maxAuth) {
		t.Fatal("HW-only advance at same LEO rejected")
	}
	// Tail rewrite at unchanged LEO -> reject.
	rewrittenTail := expected
	rewrittenTail.TailIdentity.Digest[0] ^= 0xff
	if localRepairStateCompatible(expected, rewrittenTail, maxAuth) {
		t.Fatal("tail rewrite at same LEO accepted")
	}
	// Monotonic append-only growth under same authority -> accept.
	grown := expected
	grown.LEO = 8
	grown.Committed = 8
	grown.Manifest.LastOffset = 8
	grown.TailIdentity.Index = 8
	if !localRepairStateCompatible(expected, grown, maxAuth) {
		t.Fatal("append-only growth under same authority rejected")
	}
	// Promise-mode tail growth from older tail authority up to maxAuth -> accept.
	promiseExpected := expected
	promiseExpected.Manifest.LeaderTerm = 1
	if !localRepairStateCompatible(promiseExpected, grown, maxAuth) {
		t.Fatal("promise-mode growth up to active writer authority rejected")
	}
	// Truncation / LEO regression -> reject.
	truncated := expected
	truncated.LEO = 4
	if localRepairStateCompatible(expected, truncated, maxAuth) {
		t.Fatal("LEO regression accepted")
	}
	// HW regression -> reject.
	hwRegressed := expected
	hwRegressed.Committed = 3
	if localRepairStateCompatible(expected, hwRegressed, maxAuth) {
		t.Fatal("HW regression accepted")
	}
	// Authority rollback on higher LEO -> reject.
	authRolledBack := grown
	authRolledBack.Manifest.LeaderTerm = 1
	if localRepairStateCompatible(expected, authRolledBack, maxAuth) {
		t.Fatal("authority rollback accepted")
	}
	// Superseded authority exceeding maxAuthority -> reject.
	superseded := grown
	superseded.Manifest.LeaderTerm = 3
	if localRepairStateCompatible(expected, superseded, maxAuth) {
		t.Fatal("superseded authority exceeding maxAuthority accepted")
	}
}

func TestRepairRetryBackoffBounds(t *testing.T) {
	if got := repairRetryBackoff(10*time.Millisecond, 1); got != 10*time.Millisecond {
		t.Fatalf("failures=1 backoff = %v, want 10ms", got)
	}
	if got := repairRetryBackoff(10*time.Millisecond, 2); got != 20*time.Millisecond {
		t.Fatalf("failures=2 backoff = %v, want 20ms", got)
	}
	if got := repairRetryBackoff(10*time.Millisecond, 3); got != 40*time.Millisecond {
		t.Fatalf("failures=3 backoff = %v, want 40ms", got)
	}
	if got := repairRetryBackoff(10*time.Millisecond, 10); got != 250*time.Millisecond {
		t.Fatalf("failures=10 backoff = %v, want 250ms cap", got)
	}
	if got := repairRetryBackoff(500*time.Millisecond, 3); got != 500*time.Millisecond {
		t.Fatalf("large base backoff = %v, want 500ms", got)
	}
}

func buildChainedRepairMutation(t *testing.T, key ch.ChannelKey, id ch.ChannelID, auth AuthorityID, index uint64, prevIndex uint64, prev ch.EntryIdentity, payload []byte) (Mutation, ch.EntryIdentity) {
	t.Helper()
	rec := ch.Record{
		ID: 9000 + index, Epoch: auth.ChannelEpoch, FromUID: "sender",
		ClientMsgNo: string(payload), Payload: payload, SizeBytes: len(payload), ServerTimestampMS: int64(index),
	}
	var cmd ch.CommandID
	cmd[31] = byte(index)
	manifest, entries, ok := ch.SealProposalManifest(ch.ProposalManifest{
		Version: ch.ProposalManifestVersion, ChannelEpoch: auth.ChannelEpoch,
		LeaderTerm: auth.LeaderTerm, FenceVersion: auth.FenceVersion,
		CommandID: cmd, BaseOffset: prevIndex, LastOffset: index,
		PreviousTerm: prev.LeaderTerm, PreviousIndex: prev.Index, PreviousDigest: prev.Digest,
	}, []ch.Record{rec})
	if !ok || len(entries) != 1 {
		t.Fatalf("SealProposalManifest(%d) failed", index)
	}
	return Mutation{
		ChannelKey: key, ChannelID: id, Manifest: manifest, Records: []ch.Record{rec},
	}, entries[0]
}

type inlinePeerExecutor struct{}

func (inlinePeerExecutor) Submit(task func()) error {
	go task()
	return nil
}

type probeCountingPeerLink struct {
	mu          sync.Mutex
	onProbe     func()
	onReplicate func(ReplicateRequest) ReplicateResult
}

func (l *probeCountingPeerLink) Exchange(_ context.Context, _ ch.NodeID, batch ExchangeBatch) (ExchangeBatchResult, error) {
	items := make([]ExchangeItemResult, len(batch.Items))
	for i, item := range batch.Items {
		items[i].RequestID = item.RequestID
		switch item.Kind {
		case ExchangeProbe:
			if l.onProbe != nil {
				l.onProbe()
			}
			items[i].Probe = ProbeResult{Proof: probeProofFor(*item.Probe)}
		case ExchangeReplicate:
			if l.onReplicate != nil {
				items[i].Replicate = l.onReplicate(*item.Replicate)
			} else {
				items[i].Replicate = ReplicateResult{Status: ReplicateDurable, LastOffset: item.Replicate.Manifest.LastOffset}
			}
		}
	}
	return ExchangeBatchResult{Version: ExchangeVersion, Items: items}, nil
}
