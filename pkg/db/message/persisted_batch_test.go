package message

import (
	"bytes"
	"context"
	"fmt"
	"testing"

	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
)

func TestReadPersistedHeadsBatchParityAndEdgeCases(t *testing.T) {
	eng, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ctx := context.Background()
	const numWarm = 6
	items := make([]PersistedHeadBatchItem, 0, numWarm+2)
	for i := 0; i < numWarm; i++ {
		cid := fmt.Sprintf("batch_chan_%02d", i)
		key := channel.ChannelKey("2:" + cid)
		id := channel.ChannelID{ID: cid, Type: 2}
		st := mustForChannel(t, eng, key, id)
		recs := make([]channel.Record, 5)
		for m := range recs {
			from := "other"
			if m == i%5 {
				from = "u_self"
			}
			recs[m] = buildBenchCompatRecord(channel.Message{
				MessageID:   uint64(10000 + i*100 + m),
				ChannelID:   id.ID,
				ChannelType: id.Type,
				FromUID:     from,
				ClientMsgNo: fmt.Sprintf("cmn_%d_%d", i, m),
				Payload:     []byte(fmt.Sprintf("body_%d_%d", i, m)),
			})
		}
		if _, err := st.Append(recs); err != nil {
			t.Fatalf("Append(%s): %v", cid, err)
		}
		if _, err := st.LoadRetentionState(); err != nil {
			t.Fatalf("LoadRetentionState(%s): %v", cid, err)
		}
		if _, err := st.CountOrdinaryMessages(ctx, 0, uint64(len(recs))); err != nil {
			t.Fatalf("CountOrdinaryMessages(%s): %v", cid, err)
		}
		// Keep even channels active and close odd channels to exercise warm LRU entries.
		if i%2 == 1 {
			_ = st.Close()
		} else {
			defer st.Close()
		}
		var keep *uint64
		if i == 2 {
			v := uint64(2)
			keep = &v
		}
		items = append(items, PersistedHeadBatchItem{
			Key:               []byte(key),
			ID:                id,
			SenderUID:         "u_self",
			MinRetentionSeq:   uint64(i % 2),
			CountAfterSeq:     uint64(i % 3),
			KeepOrdinaryCount: keep,
			MaxMessageBytes:   1 << 20,
		})
	}
	// Add one cold (never opened) channel -> must miss (Hit=false, Err=nil).
	items = append(items, PersistedHeadBatchItem{
		Key:             []byte("2:cold_never_opened"),
		ID:              channel.ChannelID{ID: "cold_never_opened", Type: 2},
		SenderUID:       "u_self",
		MaxMessageBytes: 1 << 20,
	})
	// Add one active ID conflict -> must set per-item Err without failing siblings.
	items = append(items, PersistedHeadBatchItem{
		Key:             []byte("2:batch_chan_00"),
		ID:              channel.ChannelID{ID: "wrong_id", Type: 2},
		SenderUID:       "u_self",
		MaxMessageBytes: 1 << 20,
	})

	out := make([]PersistedHeadBatchOutcome, len(items))
	if err := eng.ReadPersistedHeadsBatch(ctx, items, out); err != nil {
		t.Fatalf("ReadPersistedHeadsBatch: %v", err)
	}

	// Verify warm/active channels match single TryOpenPersistedViewBytes verbatim.
	for i := 0; i < numWarm; i++ {
		got := out[i]
		if got.Err != nil || !got.Hit {
			t.Fatalf("item %d: expected hit without err, got hit=%v err=%v", i, got.Hit, got.Err)
		}
		view, ok, err := eng.TryOpenPersistedViewBytes(items[i].Key, items[i].ID)
		if err != nil || !ok {
			t.Fatalf("item %d single open: ok=%v err=%v", i, ok, err)
		}
		wantLEO := view.LEO()
		wantSender, _, err := view.GetLastSenderMessageSeq(ctx, items[i].SenderUID, wantLEO)
		if err != nil {
			t.Fatalf("item %d single sender: %v", i, err)
		}
		minSeq := items[i].MinRetentionSeq + 1
		wantMsg, wantFound, err := view.ReadLastOrdinaryChannelMessage(ctx, wantLEO, minSeq, 1<<20)
		if err != nil {
			t.Fatalf("item %d single msg: %v", i, err)
		}
		view.Close()

		if got.LEO != wantLEO || got.LastSenderSeq != wantSender || got.Found != wantFound {
			t.Fatalf("item %d mismatch: got=(leo=%d sender=%d found=%v) want=(leo=%d sender=%d found=%v)",
				i, got.LEO, got.LastSenderSeq, got.Found, wantLEO, wantSender, wantFound)
		}
		if !bytes.Equal(got.Message.Payload, wantMsg.Payload) || got.Message.MessageSeq != wantMsg.MessageSeq {
			t.Fatalf("item %d msg mismatch: got=%+v want=%+v", i, got.Message, wantMsg)
		}
	}
	if keepOut := out[2]; !keepOut.BoundaryComputed || keepOut.UnreadBoundary != 3 {
		t.Fatalf("item 2 keep boundary got computed=%v boundary=%d, want true/3", keepOut.BoundaryComputed, keepOut.UnreadBoundary)
	}
	// Cold channel must miss cleanly.
	if cold := out[numWarm]; cold.Hit || cold.Err != nil {
		t.Fatalf("cold item expected miss/nil, got hit=%v err=%v", cold.Hit, cold.Err)
	}
	// Active conflict must report per-item conflict error without failing siblings.
	if conflict := out[numWarm+1]; conflict.Hit || conflict.Err == nil {
		t.Fatalf("conflict item expected error, got hit=%v err=%v", conflict.Hit, conflict.Err)
	}
}

func BenchmarkReadPersistedHeads33Channels(b *testing.B) {
	eng, err := Open(b.TempDir())
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ctx := context.Background()
	const n = 33
	items := make([]PersistedHeadBatchItem, n)
	for i := 0; i < n; i++ {
		cid := fmt.Sprintf("bench_persisted_%03d", i)
		key := channel.ChannelKey("2:" + cid)
		id := channel.ChannelID{ID: cid, Type: 2}
		st := mustForChannel(b, eng, key, id)
		recs := make([]channel.Record, 10)
		for m := range recs {
			from := "peer_u"
			if m == 6 {
				from = "reader_u"
			}
			recs[m] = buildBenchCompatRecord(channel.Message{
				MessageID:   uint64(50000 + i*100 + m),
				ChannelID:   id.ID,
				ChannelType: id.Type,
				FromUID:     from,
				ClientMsgNo: fmt.Sprintf("cmn_%03d_%02d", i, m),
				Payload:     []byte(fmt.Sprintf("bench_payload_%03d_%02d_padding_bytes_0123456789", i, m)),
			})
		}
		if _, err := st.Append(recs); err != nil {
			b.Fatalf("Append: %v", err)
		}
		if _, err := st.LoadRetentionState(); err != nil {
			b.Fatalf("LoadRetentionState: %v", err)
		}
		if _, err := st.CountOrdinaryMessages(ctx, 0, uint64(len(recs))); err != nil {
			b.Fatalf("CountOrdinaryMessages: %v", err)
		}
		_ = st.Close()
		items[i] = PersistedHeadBatchItem{
			Key:             []byte(key),
			ID:              id,
			SenderUID:       "reader_u",
			MaxMessageBytes: 1 << 20,
		}
	}

	b.Run("PerChannelView", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			for k := range items {
				view, ok, err := eng.TryOpenPersistedViewBytes(items[k].Key, items[k].ID)
				if err != nil || !ok {
					b.Fatalf("open: ok=%v err=%v", ok, err)
				}
				leo := view.LEO()
				if _, _, err := view.GetLastSenderMessageSeq(ctx, items[k].SenderUID, leo); err != nil {
					b.Fatalf("sender: %v", err)
				}
				if _, _, err := view.ReadLastOrdinaryChannelMessage(ctx, leo, 1, 1<<20); err != nil {
					b.Fatalf("msg: %v", err)
				}
				view.Close()
			}
		}
	})

	b.Run("BatchSharedIter", func(b *testing.B) {
		out := make([]PersistedHeadBatchOutcome, n)
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if err := eng.ReadPersistedHeadsBatch(ctx, items, out); err != nil {
				b.Fatalf("batch: %v", err)
			}
		}
	})
}

func TestReadPersistedMessagesBatchParityAndEdgeCases(t *testing.T) {
	eng, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ctx := context.Background()
	const numWarm = 6
	items := make([]PersistedMessageBatchItem, 0, numWarm+3)
	for i := 0; i < numWarm; i++ {
		cid := fmt.Sprintf("msg_batch_chan_%02d", i)
		key := channel.ChannelKey("2:" + cid)
		id := channel.ChannelID{ID: cid, Type: 2}
		st := mustForChannel(t, eng, key, id)
		recs := make([]channel.Record, 8)
		for m := range recs {
			from := "peer_shared"
			if m%3 == 0 {
				from = "u_self"
			}
			recs[m] = buildBenchCompatRecord(channel.Message{
				MessageID:   uint64(20000 + i*100 + m),
				ChannelID:   id.ID,
				ChannelType: id.Type,
				FromUID:     from,
				ClientMsgNo: fmt.Sprintf("mcmn_%d_%d", i, m),
				Payload:     []byte(fmt.Sprintf("msg_body_%d_%d_0123456789", i, m)),
			})
		}
		if _, err := st.Append(recs); err != nil {
			t.Fatalf("Append(%s): %v", cid, err)
		}
		if _, err := st.LoadRetentionState(); err != nil {
			t.Fatalf("LoadRetentionState(%s): %v", cid, err)
		}
		if i%2 == 1 {
			_ = st.Close()
		} else {
			defer st.Close()
		}
		reverse := i%2 == 0
		fromSeq := uint64(2)
		minSeq := uint64(0)
		maxSeq := uint64(0)
		if reverse {
			fromSeq = 100 // > committed, should clamp to LEO
			minSeq = uint64(i)
		} else {
			minSeq = 2
			maxSeq = 7
		}
		items = append(items, PersistedMessageBatchItem{
			Key:             []byte(key),
			ID:              id,
			MinRetentionSeq: uint64(i % 2),
			FromSeq:         fromSeq,
			MinSeq:          minSeq,
			MaxSeq:          maxSeq,
			Limit:           5,
			MaxBytes:        1 << 20,
			Reverse:         reverse,
		})
	}
	// Empty channel (LEO == 0) warmed in LRU.
	{
		cid := "msg_batch_empty"
		key := channel.ChannelKey("2:" + cid)
		id := channel.ChannelID{ID: cid, Type: 2}
		st := mustForChannel(t, eng, key, id)
		if _, err := st.LEOWithError(); err != nil {
			t.Fatalf("LEOWithError(empty): %v", err)
		}
		if _, err := st.LoadRetentionState(); err != nil {
			t.Fatalf("LoadRetentionState(empty): %v", err)
		}
		_ = st.Close()
		items = append(items, PersistedMessageBatchItem{
			Key:      []byte(key),
			ID:       id,
			FromSeq:  10,
			Limit:    5,
			MaxBytes: 1 << 20,
			Reverse:  true,
		})
	}
	// Cold channel -> must miss (Hit=false, Err=nil).
	items = append(items, PersistedMessageBatchItem{
		Key:      []byte("2:cold_msg_chan"),
		ID:       channel.ChannelID{ID: "cold_msg_chan", Type: 2},
		FromSeq:  10,
		Limit:    5,
		MaxBytes: 1 << 20,
		Reverse:  true,
	})
	// Active ID conflict -> per-item error without failing siblings.
	items = append(items, PersistedMessageBatchItem{
		Key:      []byte("2:msg_batch_chan_00"),
		ID:       channel.ChannelID{ID: "wrong_msg_id", Type: 2},
		FromSeq:  10,
		Limit:    5,
		MaxBytes: 1 << 20,
		Reverse:  true,
	})

	out := make([]PersistedMessageBatchOutcome, len(items))
	exceeded, err := eng.ReadPersistedMessagesBatch(ctx, items, 8<<20, out, nil)
	if err != nil || exceeded {
		t.Fatalf("ReadPersistedMessagesBatch: exceeded=%v err=%v", exceeded, err)
	}

	// Verify warm/active channels match VisitMessagesBySeq verbatim.
	for i := 0; i < numWarm; i++ {
		got := out[i]
		if got.Err != nil || !got.Hit {
			t.Fatalf("item %d: expected hit without err, got hit=%v err=%v", i, got.Hit, got.Err)
		}
		item := items[i]
		st := mustForChannel(t, eng, channel.ChannelKey(item.Key), item.ID)
		committed, err := st.LEOWithError()
		if err != nil {
			t.Fatalf("item %d frontier: %v", i, err)
		}
		ret, err := st.LoadRetentionState()
		if err != nil {
			t.Fatalf("item %d retention: %v", i, err)
		}
		retThrough := item.MinRetentionSeq
		if ret.LocalRetentionThroughSeq > retThrough {
			retThrough = ret.LocalRetentionThroughSeq
		}
		minSeq := item.MinSeq
		if retThrough+1 > minSeq {
			minSeq = retThrough + 1
		}
		maxSeq := item.MaxSeq
		if maxSeq == 0 || maxSeq > committed {
			maxSeq = committed
		}
		fromSeq := item.FromSeq
		if item.Reverse && fromSeq > committed {
			fromSeq = committed
		}
		readFrom := fromSeq
		if !item.Reverse && minSeq > 0 && readFrom < minSeq {
			readFrom = minSeq
		}
		var wantMsgs []channel.Message
		wantNext := readFrom
		err = st.VisitMessagesBySeq(ctx, readFrom, 0, maxSeq, item.Limit, item.MaxBytes, item.Reverse, func(msg channel.Message) bool {
			if minSeq > 0 && msg.MessageSeq < minSeq {
				if item.Reverse {
					wantNext = minSeq - 1
					return false
				}
				return true
			}
			if maxSeq > 0 && msg.MessageSeq > maxSeq {
				if item.Reverse {
					return true
				}
				return false
			}
			wantMsgs = append(wantMsgs, msg)
			if item.Reverse {
				wantNext = msg.MessageSeq - 1
			} else {
				wantNext = msg.MessageSeq + 1
			}
			return true
		})
		_ = st.Close()
		if err != nil {
			t.Fatalf("item %d VisitMessagesBySeq: %v", i, err)
		}
		if got.NextSeq != wantNext || len(got.Messages) != len(wantMsgs) {
			t.Fatalf("item %d mismatch: got=(len=%d next=%d) want=(len=%d next=%d)",
				i, len(got.Messages), got.NextSeq, len(wantMsgs), wantNext)
		}
		for j := range wantMsgs {
			if got.Messages[j].MessageSeq != wantMsgs[j].MessageSeq ||
				got.Messages[j].FromUID != wantMsgs[j].FromUID ||
				!bytes.Equal(got.Messages[j].Payload, wantMsgs[j].Payload) {
				t.Fatalf("item %d msg %d mismatch: got=%+v want=%+v", i, j, got.Messages[j], wantMsgs[j])
			}
		}
	}
	// Empty warmed channel must hit with 0 messages and NextSeq == 0 (clamped to committed).
	if emptyOut := out[numWarm]; !emptyOut.Hit || emptyOut.Err != nil || len(emptyOut.Messages) != 0 || emptyOut.NextSeq != 0 {
		t.Fatalf("empty channel unexpected outcome: %+v", emptyOut)
	}
	// Cold channel must miss cleanly.
	if coldOut := out[numWarm+1]; coldOut.Hit || coldOut.Err != nil {
		t.Fatalf("cold item expected miss/nil, got hit=%v err=%v", coldOut.Hit, coldOut.Err)
	}
	// Active conflict must report per-item error.
	if conflictOut := out[numWarm+2]; conflictOut.Hit || conflictOut.Err == nil {
		t.Fatalf("conflict item expected error, got hit=%v err=%v", conflictOut.Hit, conflictOut.Err)
	}

	// Verify maxBatchBytes stops immediately and signals budgetExceeded.
	outSmall := make([]PersistedMessageBatchOutcome, numWarm)
	exceeded, err = eng.ReadPersistedMessagesBatch(ctx, items[:numWarm], 50, outSmall, nil)
	if err != nil || !exceeded {
		t.Fatalf("small byte budget expected exceeded=true err=nil, got exceeded=%v err=%v", exceeded, err)
	}
}

func BenchmarkReadPersistedMessages33Channels(b *testing.B) {
	eng, err := Open(b.TempDir())
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ctx := context.Background()
	const n = 33
	items := make([]PersistedMessageBatchItem, n)
	for i := 0; i < n; i++ {
		cid := fmt.Sprintf("bench_sync_msg_%03d", i)
		key := channel.ChannelKey("2:" + cid)
		id := channel.ChannelID{ID: cid, Type: 2}
		st := mustForChannel(b, eng, key, id)
		recs := make([]channel.Record, 10)
		for m := range recs {
			recs[m] = buildBenchCompatRecord(channel.Message{
				MessageID:   uint64(70000 + i*100 + m),
				ChannelID:   id.ID,
				ChannelType: id.Type,
				FromUID:     "peer_shared",
				ClientMsgNo: fmt.Sprintf("scmn_%03d_%02d", i, m),
				Payload:     []byte(fmt.Sprintf("sync_payload_%03d_%02d_padding_bytes_0123456789", i, m)),
			})
		}
		if _, err := st.Append(recs); err != nil {
			b.Fatalf("Append: %v", err)
		}
		if _, err := st.LoadRetentionState(); err != nil {
			b.Fatalf("LoadRetentionState: %v", err)
		}
		_ = st.Close()
		items[i] = PersistedMessageBatchItem{
			Key:      []byte(key),
			ID:       id,
			FromSeq:  10,
			Limit:    5,
			MaxBytes: 1 << 20,
			Reverse:  true,
		}
	}

	b.Run("PerChannelStore", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			for k := range items {
				st, err := eng.ForChannel(channel.ChannelKey(items[k].Key), items[k].ID)
				if err != nil {
					b.Fatalf("ForChannel: %v", err)
				}
				leo, err := st.LEOWithError()
				if err != nil {
					b.Fatalf("frontier: %v", err)
				}
				if _, err := st.LoadRetentionState(); err != nil {
					b.Fatalf("retention: %v", err)
				}
				var count int
				if err := st.VisitMessagesBySeq(ctx, leo, 0, leo, 5, 1<<20, true, func(msg channel.Message) bool {
					count++
					return true
				}); err != nil || count != 5 {
					b.Fatalf("visit: count=%d err=%v", count, err)
				}
				_ = st.Close()
			}
		}
	})

	b.Run("BatchSharedIter", func(b *testing.B) {
		out := make([]PersistedMessageBatchOutcome, n)
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			var count int
			exceeded, err := eng.ReadPersistedMessagesBatch(ctx, items, 8<<20, out, func(_ int, _ channel.Message) {
				count++
			})
			if err != nil || exceeded || count != n*5 {
				b.Fatalf("batch: count=%d exceeded=%v err=%v", count, exceeded, err)
			}
		}
	})
}
