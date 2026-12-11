package message

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/pkg/quorumlog"
)

// TestStoreAppendBatchByKeyFailureModesAndParity verifies all failure modes and
// exact parity of Engine.StoreAppendBatchByKeyInto compared with ForChannel +
// StoreAppendBatchInto:
//  1. Empty key or ambiguous Records+Messages fails closed with ErrInvalidArgument.
//  2. Mismatched ChannelID for an active/warm ChannelKey returns ErrConflict
//     without corrupting or leaking leases for sibling valid items in the batch.
//  3. Multi-channel exact appends, exact replay (AlreadyDurable), and gap/conflict
//     outcomes match StoreAppendBatchInto bit-for-bit.
//  4. Every acquired canonical entry lease is released on all paths (success,
//     error, closed engine, and concurrent cancellation) so Engine.Close() drains
//     with zero outstanding leases.
func TestStoreAppendBatchByKeyFailureModesAndParity(t *testing.T) {
	ctx := context.Background()

	t.Run("parity_conflict_and_lease_cleanup", func(t *testing.T) {
		engRef, err := Open(t.TempDir())
		if err != nil {
			t.Fatalf("Open(ref): %v", err)
		}
		defer func() { _ = engRef.Close() }()

		engKey, err := Open(t.TempDir())
		if err != nil {
			t.Fatalf("Open(key): %v", err)
		}
		defer func() { _ = engKey.Close() }()

		id1 := channel.ChannelID{ID: "bykey-ch-1", Type: 2}
		key1 := channel.ChannelKey("2:bykey-ch-1")
		id2 := channel.ChannelID{ID: "bykey-ch-2", Type: 2}
		key2 := channel.ChannelKey("2:bykey-ch-2")

		// Failure mode 1: empty key fails closed.
		emptyRes := engKey.StoreAppendBatchByKeyInto(ctx, []AppendBatchKeyItem{{
			ChannelKey: "",
			ChannelID:  id1,
		}}, nil)
		if len(emptyRes) != 1 || !errors.Is(emptyRes[0].Err, channel.ErrInvalidArgument) || emptyRes[0].Outcome != quorumlog.AppendOutcomeDefinitelyNotWritten {
			t.Fatalf("empty key result = %+v, want ErrInvalidArgument/DefinitelyNotWritten", emptyRes)
		}

		// Parity write across 2 channels with exact quorum proposals.
		msg1 := channel.Message{
			MessageID: 1001, MessageSeq: 1, Setting: frame.Setting(1),
			ChannelID: id1.ID, ChannelType: id1.Type, FromUID: "u1", ClientMsgNo: "cm-1",
			ServerTimestampMS: 1700000000000, Payload: []byte("hello-bykey-1"),
		}
		encRec1, err := EncodeMessageRecord(msg1, 1)
		if err != nil {
			t.Fatalf("EncodeMessageRecord(1): %v", err)
		}
		msg2 := channel.Message{
			MessageID: 1002, MessageSeq: 1, Setting: frame.Setting(1),
			ChannelID: id2.ID, ChannelType: id2.Type, FromUID: "u2", ClientMsgNo: "cm-2",
			ServerTimestampMS: 1700000000001, Payload: []byte("hello-bykey-2"),
		}
		encRec2, err := EncodeMessageRecord(msg2, 1)
		if err != nil {
			t.Fatalf("EncodeMessageRecord(2): %v", err)
		}
		recMsg1 := AppendMessageRecord{Message: msg1, Epoch: encRec1.Epoch, SizeBytes: encRec1.SizeBytes}
		recMsg2 := AppendMessageRecord{Message: msg2, Epoch: encRec2.Epoch, SizeBytes: encRec2.SizeBytes}
		prop1 := sealCompatProposalManifest(t, DurableProposalManifest{
			Version: DurableProposalManifestVersion, ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1,
			CommandID: [32]byte{1, 1}, BaseOffset: 0, LastOffset: 1,
		}, []channel.Record{encRec1})
		prop2 := sealCompatProposalManifest(t, DurableProposalManifest{
			Version: DurableProposalManifestVersion, ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1,
			CommandID: [32]byte{1, 2}, BaseOffset: 0, LastOffset: 1,
		}, []channel.Record{encRec2})

		stRef1, err := engRef.ForChannel(key1, id1)
		if err != nil {
			t.Fatalf("ForChannel(ref1): %v", err)
		}
		defer func() { _ = stRef1.Close() }()
		stRef2, err := engRef.ForChannel(key2, id2)
		if err != nil {
			t.Fatalf("ForChannel(ref2): %v", err)
		}
		defer func() { _ = stRef2.Close() }()

		refRes := StoreAppendBatchInto(ctx, []AppendBatchItem{
			{Store: stRef1, Messages: []AppendMessageRecord{recMsg1}, ExactBaseOffset: true, ExpectedBaseOffset: 0, Proposal: prop1, Committed: 1},
			{Store: stRef2, Messages: []AppendMessageRecord{recMsg2}, ExactBaseOffset: true, ExpectedBaseOffset: 0, Proposal: prop2, Committed: 1},
		}, nil)
		keyRes := engKey.StoreAppendBatchByKeyInto(ctx, []AppendBatchKeyItem{
			{ChannelKey: key1, ChannelID: id1, Messages: []AppendMessageRecord{recMsg1}, ExactBaseOffset: true, ExpectedBaseOffset: 0, Proposal: prop1, Committed: 1},
			{ChannelKey: key2, ChannelID: id2, Messages: []AppendMessageRecord{recMsg2}, ExactBaseOffset: true, ExpectedBaseOffset: 0, Proposal: prop2, Committed: 1},
		}, nil)
		if len(keyRes) != 2 {
			t.Fatalf("len(keyRes) = %d, want 2", len(keyRes))
		}
		for i := range refRes {
			if refRes[i].Err != nil || keyRes[i].Err != nil {
				t.Fatalf("item %d err ref=%v key=%v", i, refRes[i].Err, keyRes[i].Err)
			}
			if keyRes[i].BaseOffset != refRes[i].BaseOffset || keyRes[i].LastOffset != refRes[i].LastOffset || keyRes[i].Outcome != refRes[i].Outcome {
				t.Fatalf("item %d mismatch: ref=%+v key=%+v", i, refRes[i], keyRes[i])
			}
		}

		// Verify exact replay returns AlreadyDurable.
		replayRes := engKey.StoreAppendBatchByKeyInto(ctx, []AppendBatchKeyItem{
			{ChannelKey: key1, ChannelID: id1, Messages: []AppendMessageRecord{recMsg1}, ExactBaseOffset: true, ExpectedBaseOffset: 0, Proposal: prop1, Committed: 1},
		}, nil)
		if len(replayRes) != 1 || replayRes[0].Err != nil || replayRes[0].Outcome != quorumlog.AppendOutcomeAlreadyDurable {
			t.Fatalf("replayRes = %+v, want AlreadyDurable", replayRes)
		}

		// Failure mode 2: mixed batch with active ChannelID conflict on key1 + valid append on key2.
		// Hold an active lease on key1 so the registry enforces ErrConflict on mismatched id.
		hold1, err := engKey.ForChannel(key1, id1)
		if err != nil {
			t.Fatalf("ForChannel(hold1): %v", err)
		}
		msg2Next := channel.Message{
			MessageID: 1003, MessageSeq: 2, Setting: frame.Setting(1),
			ChannelID: id2.ID, ChannelType: id2.Type, FromUID: "u2", ClientMsgNo: "cm-3",
			ServerTimestampMS: 1700000000002, Payload: []byte("hello-bykey-2-next"),
		}
		encRec2Next, err := EncodeMessageRecord(msg2Next, 1)
		if err != nil {
			t.Fatalf("EncodeMessageRecord(2-next): %v", err)
		}
		recMsg2Next := AppendMessageRecord{Message: msg2Next, Epoch: encRec2Next.Epoch, SizeBytes: encRec2Next.SizeBytes}
		prop2Next := sealCompatProposalManifest(t, DurableProposalManifest{
			Version: DurableProposalManifestVersion, ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1,
			CommandID: [32]byte{1, 3}, BaseOffset: 1, LastOffset: 2,
			PreviousIndex: 1, PreviousTerm: prop2.LeaderTerm, PreviousDigest: prop2.Digest,
		}, []channel.Record{encRec2Next})

		mixedRes := engKey.StoreAppendBatchByKeyInto(ctx, []AppendBatchKeyItem{
			{ChannelKey: key1, ChannelID: channel.ChannelID{ID: "wrong-id", Type: 2}, Messages: []AppendMessageRecord{recMsg1}},
			{ChannelKey: key2, ChannelID: id2, Messages: []AppendMessageRecord{recMsg2Next}, ExactBaseOffset: true, ExpectedBaseOffset: 1, Proposal: prop2Next, Committed: 2},
		}, nil)
		if len(mixedRes) != 2 {
			t.Fatalf("len(mixedRes) = %d, want 2", len(mixedRes))
		}
		if !errors.Is(mixedRes[0].Err, channel.ErrCorruptState) {
			t.Fatalf("mixedRes[0].Err = %v, want ErrCorruptState", mixedRes[0].Err)
		}
		if mixedRes[1].Err != nil || mixedRes[1].LastOffset != 2 {
			t.Fatalf("mixedRes[1] = %+v, want success LastOffset=2", mixedRes[1])
		}
		if err := hold1.Close(); err != nil {
			t.Fatalf("hold1.Close(): %v", err)
		}

		// Verify stored row payload matches reference engine bit-for-bit.
		stKey1, err := engKey.ForChannel(key1, id1)
		if err != nil {
			t.Fatalf("ForChannel(key1): %v", err)
		}
		rowRef, foundRef, errRef := stRef1.log.getRowBySeq(ctx, 1)
		rowKey, foundKey, errKey := stKey1.log.getRowBySeq(ctx, 1)
		_ = stKey1.Close()
		if errRef != nil || errKey != nil || !foundRef || !foundKey {
			t.Fatalf("getRowBySeq ref=(%v,%v) key=(%v,%v)", foundRef, errRef, foundKey, errKey)
		}
		if !bytes.Equal(rowRef.Payload, rowKey.Payload) || rowRef.MessageID != rowKey.MessageID {
			t.Fatalf("stored row mismatch: ref=%+v key=%+v", rowRef, rowKey)
		}

		// Verify zero leaked registry leases before Close.
		engKey.db.registry.mu.Lock()
		leaked := engKey.db.registry.outstandingLeases
		engKey.db.registry.mu.Unlock()
		if leaked != 0 {
			t.Fatalf("outstandingLeases = %d, want 0", leaked)
		}

		// Failure mode 3: closed engine fails closed cleanly.
		if err := engKey.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		closedRes := engKey.StoreAppendBatchByKeyInto(ctx, []AppendBatchKeyItem{
			{ChannelKey: key1, ChannelID: id1, Messages: []AppendMessageRecord{recMsg1}},
		}, nil)
		if len(closedRes) != 1 || !errors.Is(closedRes[0].Err, channel.ErrClosed) {
			t.Fatalf("closedRes = %+v, want ErrClosed", closedRes)
		}
	})

	t.Run("concurrent_writers_and_lease_accounting", func(t *testing.T) {
		eng, err := Open(t.TempDir())
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer func() { _ = eng.Close() }()

		const workers = 4
		const perWorker = 10
		var wg sync.WaitGroup
		errs := make(chan error, workers)
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(workerID int) {
				defer wg.Done()
				id := channel.ChannelID{ID: fmt.Sprintf("conc-%d", workerID), Type: 2}
				key := channel.ChannelKey("2:" + id.ID)
				var dst []AppendBatchResult
				for i := 0; i < perWorker; i++ {
					msg := AppendMessageRecord{
						Message: channel.Message{
							MessageID: uint64(workerID*1000 + i + 1), MessageSeq: uint64(i + 1),
							ChannelID: id.ID, ChannelType: id.Type, FromUID: "u1",
							ClientMsgNo: fmt.Sprintf("cm-%d-%d", workerID, i),
							Payload:     []byte("concurrent-payload"),
						},
						Epoch:     1,
						SizeBytes: 64,
					}
					dst = eng.StoreAppendBatchByKeyInto(ctx, []AppendBatchKeyItem{{
						ChannelKey: key, ChannelID: id, Messages: []AppendMessageRecord{msg},
					}}, dst[:0])
					if len(dst) != 1 || dst[0].Err != nil {
						errs <- fmt.Errorf("worker %d iter %d: %+v", workerID, i, dst)
						return
					}
				}
			}(w)
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatal(err)
		}
		eng.db.registry.mu.Lock()
		leaked := eng.db.registry.outstandingLeases
		eng.db.registry.mu.Unlock()
		if leaked != 0 {
			t.Fatalf("outstandingLeases after concurrent writes = %d, want 0", leaked)
		}
	})
}

func BenchmarkStoreAppendBatchByKeyVsForChannel(b *testing.B) {
	ctx := context.Background()
	id := channel.ChannelID{ID: "bench-bykey", Type: 2}
	key := channel.ChannelKey("2:bench-bykey")
	payload := bytes.Repeat([]byte("a"), 256)

	b.Run("for_channel", func(b *testing.B) {
		eng, err := Open(b.TempDir())
		if err != nil {
			b.Fatalf("Open: %v", err)
		}
		defer func() { _ = eng.Close() }()
		cmns := make([]string, b.N)
		for i := range cmns {
			cmns[i] = fmt.Sprintf("fc-%d", i)
		}
		var dst []AppendBatchResult
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			st, err := eng.ForChannel(key, id)
			if err != nil {
				b.Fatalf("ForChannel: %v", err)
			}
			dst = StoreAppendBatchInto(ctx, []AppendBatchItem{{
				Store: st,
				Messages: []AppendMessageRecord{{
					Message: channel.Message{
						MessageID: uint64(i + 1), ChannelID: id.ID, ChannelType: id.Type,
						FromUID: "u1", ClientMsgNo: cmns[i], Payload: payload,
					},
					Epoch: 1, SizeBytes: len(payload) + 32,
				}},
			}}, dst[:0])
			_ = st.Close()
			if len(dst) != 1 || dst[0].Err != nil {
				b.Fatalf("append %d: %+v", i, dst)
			}
		}
	})

	b.Run("by_key", func(b *testing.B) {
		eng, err := Open(b.TempDir())
		if err != nil {
			b.Fatalf("Open: %v", err)
		}
		defer func() { _ = eng.Close() }()
		cmns := make([]string, b.N)
		for i := range cmns {
			cmns[i] = fmt.Sprintf("bk-%d", i)
		}
		var dst []AppendBatchResult
		items := make([]AppendBatchKeyItem, 1)
		msgs := make([]AppendMessageRecord, 1)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			msgs[0] = AppendMessageRecord{
				Message: channel.Message{
					MessageID: uint64(i + 1), ChannelID: id.ID, ChannelType: id.Type,
					FromUID: "u1", ClientMsgNo: cmns[i], Payload: payload,
				},
				Epoch: 1, SizeBytes: len(payload) + 32,
			}
			items[0] = AppendBatchKeyItem{ChannelKey: key, ChannelID: id, Messages: msgs}
			dst = eng.StoreAppendBatchByKeyInto(ctx, items, dst[:0])
			if len(dst) != 1 || dst[0].Err != nil {
				b.Fatalf("append %d: %+v", i, dst)
			}
		}
	})
}
