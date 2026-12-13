package replication

import (
	"context"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
)

type recordingFenceBatchFactory struct {
	observed []channelstore.AppendLeaderBatchItem
	fences   []*channelstore.AuthorityFence
	values   []channelstore.AuthorityFence
	hasVal   []bool
}

func (f *recordingFenceBatchFactory) ChannelStore(ch.ChannelKey, ch.ChannelID) (channelstore.ChannelStore, error) {
	return nil, ch.ErrInvalidConfig
}

func (f *recordingFenceBatchFactory) AppendLeaderBatch(ctx context.Context, items []channelstore.AppendLeaderBatchItem) []channelstore.AppendLeaderBatchResult {
	return f.AppendLeaderBatchInto(ctx, items, nil)
}

func (f *recordingFenceBatchFactory) AppendLeaderBatchInto(_ context.Context, items []channelstore.AppendLeaderBatchItem, dst []channelstore.AppendLeaderBatchResult) []channelstore.AppendLeaderBatchResult {
	f.observed = append(f.observed[:0], items...)
	f.fences = f.fences[:0]
	f.values = f.values[:0]
	f.hasVal = f.hasVal[:0]
	var out []channelstore.AppendLeaderBatchResult
	if cap(dst) >= len(items) {
		out = dst[:len(items)]
	} else {
		out = make([]channelstore.AppendLeaderBatchResult, len(items))
	}
	for i := range items {
		w := items[i].Request.WriterAuthority
		f.fences = append(f.fences, w)
		if w != nil {
			f.values = append(f.values, *w)
			f.hasVal = append(f.hasVal, true)
		} else {
			f.values = append(f.values, channelstore.AuthorityFence{})
			f.hasVal = append(f.hasVal, false)
		}
		out[i] = channelstore.AppendLeaderBatchResult{
			Outcome:    ch.AppendOutcomeDurable,
			LastOffset: items[i].Request.Proposal.LastOffset,
		}
	}
	return out
}

func makeContractMutation(key string, id string, epoch, term, fence uint64, writer AuthorityID) Mutation {
	rec := ch.Record{
		ID:                100 + epoch,
		Epoch:             epoch,
		FromUID:           "u1",
		ClientMsgNo:       "m1",
		Payload:           []byte("hello"),
		SizeBytes:         5,
		ServerTimestampMS: 1000,
	}
	manifest, _, ok := ch.SealProposalManifestTail(ch.ProposalManifest{
		Version:      1,
		ChannelEpoch: epoch,
		LeaderTerm:   term,
		FenceVersion: fence,
		CommandID:    ch.CommandID{byte(epoch), byte(term)},
		BaseOffset:   0,
		LastOffset:   1,
	}, []ch.Record{rec})
	if !ok {
		panic("seal contract mutation failed")
	}
	return Mutation{
		ChannelKey: ch.ChannelKey(key),
		ChannelID:  ch.ChannelID{ID: id, Type: 2},
		Manifest:   manifest,
		Records:    []ch.Record{rec},
		Writer:     writer,
	}
}

func TestStoreAdapterSyncIntoWriterFenceIsolationAndZeroAlloc(t *testing.T) {
	factory := &recordingFenceBatchFactory{}
	rawAdapter, err := NewStoreAdapter(StoreAdapterConfig{
		Factory:       factory,
		MaxBatchItems: maxPooledStoreSyncCap + 8,
		MaxBatchBytes: 1 << 20,
	})
	if err != nil {
		t.Fatalf("NewStoreAdapter() error = %v", err)
	}
	adapter := rawAdapter.(*storeAdapter)

	m1 := makeContractMutation("2:ch-1", "ch-1", 1, 2, 3, AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 3})
	m2 := makeContractMutation("2:ch-2", "ch-2", 2, 3, 4, AuthorityID{})
	m3 := makeContractMutation("2:ch-3", "ch-3", 3, 4, 5, AuthorityID{ChannelEpoch: 9, LeaderTerm: 10, FenceVersion: 11})

	var resDst [4]MutationResult
	res := adapter.SyncInto(context.Background(), []Mutation{m1, m2, m3}, resDst[:0])
	if len(res) != 3 {
		t.Fatalf("len(res) = %d, want 3", len(res))
	}
	for i := range res {
		if res[i].Err != nil || res[i].Outcome != ch.AppendOutcomeDurable {
			t.Fatalf("res[%d] = %+v, want durable nil err", i, res[i])
		}
	}
	if !factory.hasVal[0] || factory.values[0] != (channelstore.AuthorityFence{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 3}) {
		t.Fatalf("fence[0] = (%v, %+v), want (true, {1 2 3})", factory.hasVal[0], factory.values[0])
	}
	if factory.hasVal[1] {
		t.Fatalf("fence[1] = (%v, %+v), want nil", factory.hasVal[1], factory.values[1])
	}
	if !factory.hasVal[2] || factory.values[2] != (channelstore.AuthorityFence{ChannelEpoch: 9, LeaderTerm: 10, FenceVersion: 11}) {
		t.Fatalf("fence[2] = (%v, %+v), want (true, {9 10 11})", factory.hasVal[2], factory.values[2])
	}
	if factory.fences[0] == factory.fences[2] {
		t.Fatalf("distinct items aliased the same *AuthorityFence pointer %p", factory.fences[0])
	}

	// Oversized batch above maxPooledStoreSyncCap must still preserve distinct fences without panic.
	big := make([]Mutation, maxPooledStoreSyncCap+4)
	for i := range big {
		big[i] = makeContractMutation("2:big", "big", uint64(i+1), 1, 1, AuthorityID{ChannelEpoch: uint64(i + 1), LeaderTerm: 2, FenceVersion: 3})
	}
	bigRes := adapter.SyncInto(context.Background(), big, nil)
	if len(bigRes) != len(big) {
		t.Fatalf("bigRes len = %d, want %d", len(bigRes), len(big))
	}
	for i := range big {
		if !factory.hasVal[i] || factory.values[i].ChannelEpoch != uint64(i+1) {
			t.Fatalf("big fence[%d] = (%v, %+v), want epoch=%d", i, factory.hasVal[i], factory.values[i], i+1)
		}
	}

	// Steady-state SyncInto with non-zero Writer must perform 0 heap allocations.
	single := []Mutation{m1}
	ctx := context.Background()
	_ = adapter.SyncInto(ctx, single, resDst[:0])
	allocs := testing.AllocsPerRun(100, func() {
		out := adapter.SyncInto(ctx, single, resDst[:0])
		if len(out) != 1 || out[0].Err != nil {
			t.Fatalf("SyncInto failed: %+v", out)
		}
	})
	if allocs != 0 {
		t.Fatalf("SyncInto(with explicit Writer) allocs = %.1f, want 0", allocs)
	}
}

func TestExchangeCodecMaterializeSuffixDedupAndDetachment(t *testing.T) {
	t.Run("single item suffix pair detaches from wire bytes", func(t *testing.T) {
		orig := ExchangeBatchResult{
			Version: ExchangeVersion,
			Items: []ExchangeItemResult{
				{
					RequestID: 42,
					Replicate: ReplicateResult{
						Status:     ReplicateDurable,
						LastOffset: 7,
						Proof: ReplicateProof{
							ChannelKey: "2:group-alpha-001",
							ChannelID:  ch.ChannelID{ID: "group-alpha-001", Type: 2},
							Leader:     1,
							Follower:   2,
						},
					},
				},
			},
		}
		wire, err := EncodeExchangeBatchResult(orig)
		if err != nil {
			t.Fatalf("EncodeExchangeBatchResult() error = %v", err)
		}
		var dst [1]ExchangeItemResult
		got, err := DecodeExchangeBatchResultInto(wire, dst[:0])
		if err != nil {
			t.Fatalf("DecodeExchangeBatchResultInto() error = %v", err)
		}
		for i := range wire {
			wire[i] = 'Z'
		}
		if got.Items[0].Replicate.Proof.ChannelKey != "2:group-alpha-001" || got.Items[0].Replicate.Proof.ChannelID.ID != "group-alpha-001" {
			t.Fatalf("decoded strings corrupted after wire mutation: %+v", got.Items[0].Replicate.Proof)
		}
	})

	t.Run("multi-item mixed suffix, repeated, and >32 patches detach cleanly", func(t *testing.T) {
		items := make([]ExchangeItemResult, 24)
		for i := range items {
			id := "chan-shared"
			key := ch.ChannelKey("2:chan-shared")
			if i%3 == 1 {
				id = "chan-unique-non-suffix"
				key = "custom-prefix-mismatch"
			} else if i%3 == 2 {
				id = "ch-tail"
				key = "1:ch-tail"
			}
			items[i] = ExchangeItemResult{
				RequestID: uint64(i + 1),
				Replicate: ReplicateResult{
					Status:     ReplicateDurable,
					LastOffset: uint64(i + 10),
					Proof: ReplicateProof{
						ChannelKey: key,
						ChannelID:  ch.ChannelID{ID: id, Type: 2},
						Leader:     1,
						Follower:   2,
					},
				},
			}
		}
		orig := ExchangeBatchResult{Version: ExchangeVersion, Items: items}
		wire, err := EncodeExchangeBatchResult(orig)
		if err != nil {
			t.Fatalf("EncodeExchangeBatchResult() error = %v", err)
		}
		got, err := DecodeExchangeBatchResultInto(wire, make([]ExchangeItemResult, 0, len(items)))
		if err != nil {
			t.Fatalf("DecodeExchangeBatchResultInto() error = %v", err)
		}
		for i := range wire {
			wire[i] = 'Q'
		}
		for i := range items {
			wantP := items[i].Replicate.Proof
			gotP := got.Items[i].Replicate.Proof
			if gotP.ChannelKey != wantP.ChannelKey || gotP.ChannelID != wantP.ChannelID {
				t.Fatalf("item[%d] proof = %+v, want %+v", i, gotP, wantP)
			}
		}
	})
}
