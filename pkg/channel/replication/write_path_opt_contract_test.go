package replication

import (
	"context"
	"sync"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/stretchr/testify/require"
)

func sampleValidMutation(seq uint64) Mutation {
	rec := ch.Record{
		ID:                5000 + seq,
		Index:             seq,
		Epoch:             1,
		FromUID:           "u1",
		ClientMsgNo:       "cmn-valid-mut",
		ServerTimestampMS: 1700000000000 + int64(seq),
		Payload:           []byte("mutation-payload-bytes"),
		SizeBytes:         len("mutation-payload-bytes"),
	}
	var prevTerm uint64
	var prevDigest ch.EntryDigest
	if seq > 1 {
		prevTerm = 2
		prevDigest = ch.EntryDigest{9}
	}
	manifest, _, ok := ch.SealProposalManifest(ch.ProposalManifest{
		Version:        ch.ProposalManifestVersion,
		ChannelEpoch:   1,
		LeaderTerm:     2,
		FenceVersion:   1,
		CommandID:      ch.CommandID{byte(seq), byte(seq >> 8), 7},
		BaseOffset:     seq - 1,
		LastOffset:     seq,
		PreviousIndex:  seq - 1,
		PreviousTerm:   prevTerm,
		PreviousDigest: prevDigest,
	}, []ch.Record{rec})
	if !ok {
		panic("SealProposalManifest failed")
	}
	return Mutation{
		ChannelKey: ch.ChannelKey("2:group-mut"),
		ChannelID:  ch.ChannelID{ID: "group-mut", Type: 2},
		Manifest:   manifest,
		Records:    []ch.Record{rec},
		Committed:  seq - 1,
		Class:      MutationClassLeaderQuorum,
	}
}

// TestValidMutationAndSealProposalParityContracts verifies that zero-alloc
// verification and tail-identity sealing match SealProposalManifest across valid
// and corrupted mutations.
func TestValidMutationAndSealProposalParityContracts(t *testing.T) {
	t.Parallel()

	m := sampleValidMutation(10)
	require.True(t, validMutation(m))

	badDigest := m
	badDigest.Manifest.Digest[0] ^= 0xff
	require.False(t, validMutation(badDigest))

	badBase := m
	badBase.Manifest.BaseOffset = 100
	require.False(t, validMutation(badBase))

	badPayload := m
	badPayload.Records = append([]ch.Record(nil), m.Records...)
	badPayload.Records[0].Payload = []byte("tampered")
	badPayload.Records[0].SizeBytes = len("tampered")
	require.False(t, validMutation(badPayload))
}

type inlineExec struct{}

func (inlineExec) Submit(task func()) error {
	go task()
	return nil
}

type noopBatchLink struct{}

func (noopBatchLink) Exchange(_ context.Context, _ ch.NodeID, batch ExchangeBatch) (ExchangeBatchResult, error) {
	return noopBatchLink{}.ExchangeInto(context.Background(), 0, batch, nil)
}

func (noopBatchLink) ExchangeInto(_ context.Context, _ ch.NodeID, batch ExchangeBatch, dst []ExchangeItemResult) (ExchangeBatchResult, error) {
	var items []ExchangeItemResult
	if cap(dst) >= len(batch.Items) {
		items = dst[:len(batch.Items)]
		clear(items)
	} else {
		items = make([]ExchangeItemResult, len(batch.Items))
	}
	for i, item := range batch.Items {
		items[i] = ExchangeItemResult{
			RequestID: item.RequestID,
			Replicate: ReplicateResult{
				Status:     ReplicateDurable,
				LastOffset: item.Replicate.Manifest.LastOffset,
				Proof: ReplicateProof{
					ChannelKey: item.Replicate.ChannelKey,
					ChannelID:  item.Replicate.ChannelID,
					Leader:     item.Replicate.Leader,
					Follower:   item.Replicate.Follower,
					Manifest:   item.Replicate.Manifest,
				},
			},
		}
	}
	return ExchangeBatchResult{Version: ExchangeVersion, Items: items}, nil
}

// TestPeerBatcherTargetRecycleIdleContracts verifies that pooling idle
// peerTargetQueue instances preserves len(b.targets)==0 when idle and delivers
// every deferred/urgent callback cleanly across repeated idle/active cycles.
func TestPeerBatcherTargetRecycleIdleContracts(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	batcher, err := newPeerBatcher(peerBatcherConfig{
		Link:                 noopBatchLink{},
		Executor:             inlineExec{},
		CallbackExecutor:     inlineExec{},
		CallbackWorkers:      4,
		OwnerContext:         ctx,
		ExchangeTimeout:      2 * time.Second,
		MaxBatchItems:        16,
		MaxBatchBytes:        1 << 20,
		MaxTargetFlight:      2,
		MaxQueuedItems:       128,
		MaxQueuedBytes:       8 << 20,
		MaxTargetQueuedItems: 64,
		MaxTargetQueuedBytes: 4 << 20,
	})
	require.NoError(t, err)

	m := sampleValidMutation(1)
	for round := range 20 {
		var wg sync.WaitGroup
		wg.Add(4)
		for j := range 4 {
			key := ch.ChannelKey("2:group-recycle-" + string(rune('a'+j)))
			req := ReplicateRequest{
				ChannelKey: key,
				ChannelID:  ch.ChannelID{ID: string(key), Type: 2},
				Leader:     1,
				Follower:   2,
				Manifest:   m.Manifest,
				Records:    m.Records,
			}
			deferred := round%2 == 0
			item := queuedPeerItem{
				kind:      ExchangeReplicate,
				replicate: req,
				bytes:     256,
				completeReplicate: func(_ ReplicateResult, cbErr error) {
					if cbErr != nil {
						t.Errorf("round %d item %d cbErr = %v", round, j, cbErr)
					}
					wg.Done()
				},
			}
			require.NoError(t, batcher.enqueue(ctx, 2, item, deferred))
		}
		if round%2 == 0 {
			require.NoError(t, batcher.flushDeferred())
		}
		wg.Wait()
		// Wait until idle ownership completes and verify targets map shrinks to 0.
		deadline := time.Now().Add(2 * time.Second)
		for !batcher.drainAccepted() && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		require.True(t, batcher.drainAccepted())
		batcher.mu.Lock()
		targetLen := len(batcher.targets)
		batcher.mu.Unlock()
		require.Zero(t, targetLen, "round %d left idle peerTargetQueue in b.targets", round)
	}
}

type noopLocalStore struct{}

func (noopLocalStore) Sync(_ context.Context, mutations []Mutation) []MutationResult {
	return noopLocalStore{}.SyncInto(context.Background(), mutations, nil)
}

func (noopLocalStore) SyncInto(_ context.Context, mutations []Mutation, dst []MutationResult) []MutationResult {
	var out []MutationResult
	if cap(dst) >= len(mutations) {
		out = dst[:len(mutations)]
	} else {
		out = make([]MutationResult, len(mutations))
	}
	for i, m := range mutations {
		out[i] = MutationResult{
			Outcome:    ch.AppendOutcomeDurable,
			LastOffset: m.Manifest.LastOffset,
		}
	}
	return out
}

func (noopLocalStore) Load(context.Context, LoadBatch) (LoadBatchResult, error) {
	return LoadBatchResult{}, nil
}
func (noopLocalStore) Replace(context.Context, []RecoveryReplacement) []RecoveryReplacementResult {
	return nil
}
func (noopLocalStore) Fetch(context.Context, []FetchRange) []FetchRangeResult {
	return nil
}

func BenchmarkValidMutationSingleRecord(b *testing.B) {
	m := sampleValidMutation(10)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if !validMutation(m) {
			b.Fatal("validMutation returned false")
		}
	}
}

func BenchmarkRuntimeLocalDurabilityRunBatch4(b *testing.B) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt := &Runtime{ctx: ctx}
	local := &runtimeLocalDurability{
		runtime: rt,
		store:   noopLocalStore{},
		timeout: time.Second,
	}
	m := sampleValidMutation(1)
	items := make([]localDurabilityItem, 4)
	for i := range items {
		items[i] = localDurabilityItem{
			proposal: &durableProposal{
				first:      1,
				last:       1,
				channelKey: m.ChannelKey,
				channelID:  m.ChannelID,
				manifest:   m.Manifest,
				records:    m.Records,
			},
			complete: func(durabilityCompletion) {},
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if err := local.runBatch(ctx, items); err != nil {
			b.Fatalf("runBatch: %v", err)
		}
	}
}
