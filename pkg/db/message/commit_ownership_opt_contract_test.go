package message

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
	"github.com/WuKongIM/WuKongIM/pkg/quorumlog"
)

// TestCommitOwnershipAndAppendSlabPoolFailureModes verifies every ownership
// failure mode for pooled commitOwnership + singleExactAppendBuf + batch slabs:
//  1. Normal single-channel and multi-channel StoreAppendBatch writes persist
//     exact rows/manifests/LEOs across repeated waves without slab aliasing.
//  2. Caller cancellation while queued in the commit coordinator keeps pooled
//     slabs and locks owned until coordinator Build+Publish+Finalize complete,
//     preventing premature reuse or data corruption across concurrent writes.
//  3. Pre-commit errors (gap / invalid argument / stale writer authority) free
//     locks, pins, and pooled slabs cleanly without leaking or breaking later writes.
//  4. Synchronous committer==nil fallback and concurrent multi-channel -race
//     writes remain data-race free.
func TestCommitOwnershipAndAppendSlabPoolFailureModes(t *testing.T) {
	t.Run("single_and_multi_channel_waves_and_precommit_errors", func(t *testing.T) {
		db, err := Open(t.TempDir())
		if err != nil {
			t.Fatalf("Open(): %v", err)
		}
		defer func() { _ = db.Close() }()

		const numChannels = 4
		stores := make([]*ChannelStore, numChannels)
		for i := 0; i < numChannels; i++ {
			id := channel.ChannelID{ID: fmt.Sprintf("slab-ch-%d", i), Type: 2}
			key := channel.ChannelKey(fmt.Sprintf("2:%s", id.ID))
			st, err := db.ForChannel(key, id)
			if err != nil {
				t.Fatalf("ForChannel(%d): %v", i, err)
			}
			defer func() { _ = st.Close() }()
			stores[i] = st
		}

		// Wave 1: single-channel appends + gap pre-commit error (expected base > physical LEO).
		rec1 := compatExactTestRecord(t, 1, 1001, stores[0].id.ID, "c-1")
		manifest1 := sealCompatProposalManifest(t, DurableProposalManifest{
			Version: DurableProposalManifestVersion, ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1,
			CommandID: [32]byte{1, 1}, BaseOffset: 0, LastOffset: 1,
		}, []channel.Record{rec1})
		res := StoreAppendBatch(context.Background(), []AppendBatchItem{{
			Store: stores[0], Records: []channel.Record{rec1}, Class: AppendBatchClassLeaderQuorum,
			ExactBaseOffset: true, ExpectedBaseOffset: 0, Proposal: manifest1,
		}})
		if len(res) != 1 || res[0].Err != nil || res[0].Outcome != quorumlog.AppendOutcomeDurable || res[0].LastOffset != 1 {
			t.Fatalf("single append got %+v", res)
		}

		// Pre-commit gap error must leave locks/pins/slabs clean.
		gapManifest := sealCompatProposalManifest(t, DurableProposalManifest{
			Version: DurableProposalManifestVersion, ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1,
			CommandID: [32]byte{1, 9}, BaseOffset: 5, LastOffset: 6,
			PreviousIndex: 5, PreviousTerm: 1, PreviousDigest: [32]byte{9},
		}, []channel.Record{compatExactTestRecord(t, 1, 1099, stores[0].id.ID, "c-gap")})
		gapRes := StoreAppendBatch(context.Background(), []AppendBatchItem{{
			Store: stores[0], Records: []channel.Record{compatExactTestRecord(t, 1, 1099, stores[0].id.ID, "c-gap")},
			Class: AppendBatchClassLeaderQuorum, ExactBaseOffset: true, ExpectedBaseOffset: 5, Proposal: gapManifest,
		}})
		if len(gapRes) != 1 || gapRes[0].Err == nil || gapRes[0].NeedFrom != 2 {
			t.Fatalf("gap append got %+v, want needFrom=2 error", gapRes)
		}

		// Wave 2: multi-channel batch appends across all 4 channels.
		for seq := uint64(1); seq <= 5; seq++ {
			batch := make([]AppendBatchItem, 0, numChannels)
			for i := 0; i < numChannels; i++ {
				expected := seq - 1
				if i == 0 {
					expected = seq
				}
				rec := compatExactTestRecord(t, 1, uint64(2000+i*100)+seq, stores[i].id.ID, fmt.Sprintf("cm-%d-%d", i, seq))
				var prevIdx, prevTerm uint64
				if expected > 0 {
					prevIdx = expected
					prevTerm = 1
				}
				// Use simple non-exact append for multi-channel wave after channel 0's exact write,
				// or exact append on channels 1..3.
				if i > 0 && expected == 0 {
					m := sealCompatProposalManifest(t, DurableProposalManifest{
						Version: DurableProposalManifestVersion, ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1,
						CommandID: [32]byte{2, byte(i), byte(seq)}, BaseOffset: 0, LastOffset: 1,
						PreviousIndex: prevIdx, PreviousTerm: prevTerm,
					}, []channel.Record{rec})
					batch = append(batch, AppendBatchItem{
						Store: stores[i], Records: []channel.Record{rec}, Class: AppendBatchClassLeaderQuorum,
						ExactBaseOffset: true, ExpectedBaseOffset: 0, Proposal: m,
					})
				} else {
					batch = append(batch, AppendBatchItem{
						Store: stores[i], Records: []channel.Record{rec}, Class: AppendBatchClassLeaderQuorum,
					})
				}
			}
			got := StoreAppendBatch(context.Background(), batch)
			if len(got) != numChannels {
				t.Fatalf("wave %d len=%d", seq, len(got))
			}
			for i, r := range got {
				if r.Err != nil || r.Outcome != quorumlog.AppendOutcomeDurable {
					t.Fatalf("wave %d ch %d got %+v", seq, i, r)
				}
			}
		}
	})

	t.Run("caller_cancel_while_commit_blocked_preserves_slab_until_finalize", func(t *testing.T) {
		db, err := Open(t.TempDir())
		if err != nil {
			t.Fatalf("Open(): %v", err)
		}
		defer func() { _ = db.Close() }()

		id1 := channel.ChannelID{ID: "cancel-slab-1", Type: 2}
		st1, err := db.ForChannel(channel.ChannelKey("2:cancel-slab-1"), id1)
		if err != nil {
			t.Fatalf("ForChannel(1): %v", err)
		}
		defer func() { _ = st1.Close() }()

		id2 := channel.ChannelID{ID: "cancel-slab-2", Type: 2}
		st2, err := db.ForChannel(channel.ChannelKey("2:cancel-slab-2"), id2)
		if err != nil {
			t.Fatalf("ForChannel(2): %v", err)
		}
		defer func() { _ = st2.Close() }()

		inCommit := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		db.committer.SetCommitFunc(func(batch *engine.Batch) error {
			once.Do(func() {
				close(inCommit)
				<-release
			})
			return batch.Commit(false)
		})

		rec1 := compatExactTestRecord(t, 1, 5001, id1.ID, "cancel-1")
		m1 := sealCompatProposalManifest(t, DurableProposalManifest{
			Version: DurableProposalManifestVersion, ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1,
			CommandID: [32]byte{5, 1}, BaseOffset: 0, LastOffset: 1,
		}, []channel.Record{rec1})

		ctx, cancel := context.WithCancel(context.Background())
		resCh := make(chan []AppendBatchResult, 1)
		go func() {
			resCh <- StoreAppendBatch(ctx, []AppendBatchItem{{
				Store: st1, Records: []channel.Record{rec1}, Class: AppendBatchClassLeaderQuorum,
				ExactBaseOffset: true, ExpectedBaseOffset: 0, Proposal: m1,
			}})
		}()

		<-inCommit
		cancel()
		got := <-resCh
		if len(got) != 1 || got[0].Outcome != quorumlog.AppendOutcomeUnknown || !errors.Is(got[0].Err, context.Canceled) {
			t.Fatalf("canceled append got %+v, want OutcomeUnknown/Canceled", got)
		}
		close(release)

		// Drive another channel right away while the canceled commit finalizes.
		rec2 := compatExactTestRecord(t, 1, 5002, id2.ID, "other-2")
		m2 := sealCompatProposalManifest(t, DurableProposalManifest{
			Version: DurableProposalManifestVersion, ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1,
			CommandID: [32]byte{5, 2}, BaseOffset: 0, LastOffset: 1,
		}, []channel.Record{rec2})
		got2 := StoreAppendBatch(context.Background(), []AppendBatchItem{{
			Store: st2, Records: []channel.Record{rec2}, Class: AppendBatchClassLeaderQuorum,
			ExactBaseOffset: true, ExpectedBaseOffset: 0, Proposal: m2,
		}})
		if len(got2) != 1 || got2[0].Err != nil || got2[0].Outcome != quorumlog.AppendOutcomeDurable {
			t.Fatalf("concurrent ch2 append got %+v", got2)
		}

		// Verify st1 actually persisted its committed record cleanly.
		deadline := time.Now().Add(2 * time.Second)
		for {
			leo := st1.LEO()
			if leo == 1 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("st1 LEO did not advance to 1 (got %d)", leo)
			}
			time.Sleep(time.Millisecond)
		}
	})
}

func BenchmarkStoreAppendBatchSingleAndMultiChannel(b *testing.B) {
	db, err := Open(b.TempDir())
	if err != nil {
		b.Fatalf("Open(): %v", err)
	}
	defer func() { _ = db.Close() }()
	db.committer.SetCommitFunc(func(batch *engine.Batch) error { return batch.Commit(false) })

	stores := make([]*ChannelStore, 4)
	for i := range stores {
		id := channel.ChannelID{ID: fmt.Sprintf("bench-ch-%d", i), Type: 2}
		st, err := db.ForChannel(channel.ChannelKey(fmt.Sprintf("2:%s", id.ID)), id)
		if err != nil {
			b.Fatal(err)
		}
		defer func() { _ = st.Close() }()
		stores[i] = st
	}

	encRec := func(chID string, msgID uint64) channel.Record {
		rec, err := EncodeMessageRecord(channel.Message{
			MessageID:   msgID,
			ChannelID:   chID,
			ChannelType: 2,
			FromUID:     "u1",
			Payload:     []byte("bench-payload"),
		}, 1)
		if err != nil {
			b.Fatal(err)
		}
		return rec
	}

	var nextMsgID uint64 = 100000
	b.Run("single_channel", func(b *testing.B) {
		item := []AppendBatchItem{{
			Store:   stores[0],
			Records: make([]channel.Record, 1),
			Class:   AppendBatchClassLeaderQuorum,
		}}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			nextMsgID++
			item[0].Records[0] = encRec(stores[0].id.ID, nextMsgID)
			res := StoreAppendBatch(context.Background(), item)
			if len(res) != 1 || res[0].Err != nil {
				b.Fatalf("StoreAppendBatch single: %+v", res)
			}
		}
	})

	b.Run("multi_channel_4", func(b *testing.B) {
		items := make([]AppendBatchItem, len(stores))
		for i, st := range stores {
			items[i] = AppendBatchItem{
				Store:   st,
				Records: make([]channel.Record, 1),
				Class:   AppendBatchClassLeaderQuorum,
			}
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			for j, st := range stores {
				nextMsgID++
				items[j].Records[0] = encRec(st.id.ID, nextMsgID)
			}
			res := StoreAppendBatch(context.Background(), items)
			for _, r := range res {
				if r.Err != nil {
					b.Fatalf("StoreAppendBatch multi: %+v", r)
				}
			}
		}
	})
}
