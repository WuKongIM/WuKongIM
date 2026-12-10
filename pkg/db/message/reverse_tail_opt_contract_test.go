package message

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

// TestReverseBoundedScanForwardFastPathContracts exercises all edge cases of
// reverse bounded message scans (ReadReverse and ReadPersistedMessagesBatch*):
// contiguous windows (1, 3, 50, 64, 65), gaps/missing tails, retained prefixes,
// MaxBytes & maxBatchBytes truncation, first-row-exceeds-MaxBytes, deferred
// rawCMN slice isolation, SyncOnce flags, and context cancellation.
func TestReverseBoundedScanForwardFastPathContracts(t *testing.T) {
	eng, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ctx := context.Background()

	// Seed a 70-message channel for Limit=1/3/50/64/65, MaxBytes, and minSeq tests.
	cid := "rev_contract_70"
	key := channel.ChannelKey("2:" + cid)
	id := channel.ChannelID{ID: cid, Type: 2}
	st := mustForChannel(t, eng, key, id)
	recs := make([]channel.Record, 70)
	for i := range recs {
		payload := bytes.Repeat([]byte{byte('a' + (i % 26))}, 512)
		if i == 68 {
			payload = bytes.Repeat([]byte("B"), 4096)
		}
		cmn := fmt.Sprintf("cmn-70-%03d", i+1)
		if i == 67 {
			// Exercise oversized CMN (> 64 bytes) to ensure deferred scratch buffer handles it cleanly.
			cmn = "long-cmn-" + strings.Repeat("q", 220)
		}
		recs[i] = buildBenchCompatRecord(channel.Message{
			MessageID:   uint64(70000 + i + 1),
			ChannelID:   id.ID,
			ChannelType: id.Type,
			FromUID:     fmt.Sprintf("sender-%d", i%3),
			ClientMsgNo: cmn,
			Payload:     payload,
			Framer: frame.Framer{
				SyncOnce: i == 69,
			},
		})
	}
	if _, err := st.Append(recs); err != nil {
		t.Fatalf("Append(70): %v", err)
	}
	if _, err := st.LoadRetentionState(); err != nil {
		t.Fatalf("LoadRetentionState: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Open ChannelLog to verify ReadReverse directly against ascending Read.
	logHandle, err := eng.db.Channel(ChannelKey(key), ChannelID{ID: id.ID, Type: id.Type})
	if err != nil {
		t.Fatalf("ForChannel: %v", err)
	}
	defer logHandle.Close()

	allAsc, err := logHandle.Read(ctx, 1, ReadOptions{Limit: 100})
	if err != nil || len(allAsc) != 70 {
		t.Fatalf("Read(1..70) = (%d, %v)", len(allAsc), err)
	}

	for _, limit := range []int{1, 2, 3, 16, 50, 64, 65, 100} {
		for _, fromSeq := range []uint64{1, 3, 40, 70, 99} {
			got, err := logHandle.ReadReverse(ctx, fromSeq, ReadOptions{Limit: limit, MaxBytes: 1 << 20})
			if err != nil {
				t.Fatalf("ReadReverse(from=%d, limit=%d): %v", fromSeq, limit, err)
			}
			effFrom := fromSeq
			if effFrom > 70 {
				effFrom = 70
			}
			wantCount := int(effFrom)
			if wantCount > limit {
				wantCount = limit
			}
			if len(got) != wantCount {
				t.Fatalf("ReadReverse(from=%d, limit=%d) len=%d, want %d", fromSeq, limit, len(got), wantCount)
			}
			for j, m := range got {
				want := allAsc[int(effFrom)-1-j]
				if m.MessageSeq != want.MessageSeq || m.MessageID != want.MessageID || m.ClientMsgNo != want.ClientMsgNo ||
					m.FromUID != want.FromUID || m.RedDot != want.RedDot || !bytes.Equal(m.Payload, want.Payload) {
					t.Fatalf("ReadReverse(from=%d, limit=%d)[%d] mismatch: got seq=%d cmn=%q want seq=%d cmn=%q",
						fromSeq, limit, j, m.MessageSeq, m.ClientMsgNo, want.MessageSeq, want.ClientMsgNo)
				}
			}
		}
	}

	// MaxBytes truncation: fromSeq=70 (512B), 69 (4096B), 68 (512B).
	// MaxBytes=1000 must return ONLY seq 70 (adding 4096 exceeds 1000).
	gotTrunc, err := logHandle.ReadReverse(ctx, 70, ReadOptions{Limit: 10, MaxBytes: 1000})
	if err != nil || len(gotTrunc) != 1 || gotTrunc[0].MessageSeq != 70 {
		t.Fatalf("ReadReverse MaxBytes=1000 = (%d, %v), want [70]", len(gotTrunc), err)
	}
	// First row exceeds MaxBytes: fromSeq=69 (4096B), MaxBytes=100 must STILL return 1 row (seq 69).
	gotFirstOver, err := logHandle.ReadReverse(ctx, 69, ReadOptions{Limit: 10, MaxBytes: 100})
	if err != nil || len(gotFirstOver) != 1 || gotFirstOver[0].MessageSeq != 69 {
		t.Fatalf("ReadReverse first-over MaxBytes=100 = (%d, %v), want [69]", len(gotFirstOver), err)
	}

	// Verify ReadPersistedMessagesBatchWithCMN across mixed reverse limits, minSeq, MaxBytes, and deferred CMN isolation.
	items := []PersistedMessageBatchItem{
		{Key: []byte(key), ID: id, FromSeq: 70, MinSeq: 1, Limit: 1, MaxBytes: 1 << 20, Reverse: true},
		{Key: []byte(key), ID: id, FromSeq: 70, MinSeq: 68, Limit: 10, MaxBytes: 1 << 20, Reverse: true},
		{Key: []byte(key), ID: id, FromSeq: 70, MinSeq: 1, Limit: 50, MaxBytes: 1 << 20, Reverse: true},
		{Key: []byte(key), ID: id, FromSeq: 70, MinSeq: 1, Limit: 10, MaxBytes: 1000, Reverse: true},
		{Key: []byte(key), ID: id, FromSeq: 69, MinSeq: 1, Limit: 10, MaxBytes: 100, Reverse: true},
		{Key: []byte(key), ID: id, FromSeq: 70, MinSeq: 1, Limit: 65, MaxBytes: 1 << 20, Reverse: true},
		{Key: []byte(key), ID: id, FromSeq: 1, MinSeq: 1, Limit: 5, MaxBytes: 1 << 20, Reverse: true},
	}
	out := make([]PersistedMessageBatchOutcome, len(items))
	gotMsgs := make([][]channel.Message, len(items))
	exceeded, err := eng.ReadPersistedMessagesBatchWithCMN(ctx, items, 8<<20, out, func(idx int, msg channel.Message, rawCMN []byte) {
		if len(rawCMN) > 0 {
			msg.ClientMsgNo = string(rawCMN)
		}
		gotMsgs[idx] = append(gotMsgs[idx], msg)
	})
	if err != nil || exceeded {
		t.Fatalf("ReadPersistedMessagesBatchWithCMN = (%v, %v)", exceeded, err)
	}
	wantCounts := []int{1, 3, 50, 1, 1, 65, 1}
	wantNext := []uint64{69, 67, 20, 69, 68, 5, 0}
	for i := range items {
		if !out[i].Hit || out[i].Err != nil || len(gotMsgs[i]) != wantCounts[i] || out[i].NextSeq != wantNext[i] {
			t.Fatalf("batch[%d]: hit=%v err=%v len=%d(want %d) next=%d(want %d)",
				i, out[i].Hit, out[i].Err, len(gotMsgs[i]), wantCounts[i], out[i].NextSeq, wantNext[i])
		}
		for j, m := range gotMsgs[i] {
			wantSeq := items[i].FromSeq - uint64(j)
			want := allAsc[wantSeq-1]
			if m.MessageSeq != want.MessageSeq || m.ClientMsgNo != want.ClientMsgNo || !bytes.Equal(m.Payload, want.Payload) {
				t.Fatalf("batch[%d][%d]: seq=%d cmn=%q want seq=%d cmn=%q",
					i, j, m.MessageSeq, m.ClientMsgNo, want.MessageSeq, want.ClientMsgNo)
			}
		}
	}

	// Verify maxBatchBytes truncation halts cleanly and reports budgetExceeded=true.
	outBudget := make([]PersistedMessageBatchOutcome, 2)
	exceeded, err = eng.ReadPersistedMessagesBatchWithCMN(ctx, items[:2], 100, outBudget, func(int, channel.Message, []byte) {})
	if err != nil || !exceeded {
		t.Fatalf("ReadPersistedMessagesBatchWithCMN(maxBatchBytes=100) = (%v, %v), want (true, nil)", exceeded, err)
	}

	// Verify physically trimmed prefix (gap before retained rows) returns exact retained rows.
	if _, err := logHandle.TrimPrefixThrough(ctx, 67); err != nil {
		t.Fatalf("TrimPrefixThrough(67): %v", err)
	}
	trimmedGot, err := logHandle.ReadReverse(ctx, 70, ReadOptions{Limit: 10, MaxBytes: 1 << 20})
	if err != nil || len(trimmedGot) != 3 || trimmedGot[0].MessageSeq != 70 || trimmedGot[2].MessageSeq != 68 {
		t.Fatalf("ReadReverse after TrimPrefixThrough(67) = (%d, %v), want seqs [70,69,68]", len(trimmedGot), err)
	}

	// Canceled context must fail promptly.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := logHandle.ReadReverse(canceledCtx, 70, ReadOptions{Limit: 3}); err == nil {
		t.Fatal("ReadReverse(canceled) = nil, want error")
	}
}

func BenchmarkReadPersistedMessagesBatch200x3(b *testing.B) {
	eng, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer eng.Close()

	ctx := context.Background()
	payload := bytes.Repeat([]byte("x"), 256)
	items := make([]PersistedMessageBatchItem, 200)
	for i := 0; i < 200; i++ {
		cid := fmt.Sprintf("qps-0-%d", i)
		key := channel.ChannelKey("2:" + cid)
		id := channel.ChannelID{ID: cid, Type: 2}
		st := mustForChannel(b, eng, key, id)
		recs := make([]channel.Record, 3)
		for m := 0; m < 3; m++ {
			recs[m] = buildBenchCompatRecord(channel.Message{
				MessageID:   uint64(100000 + i*10 + m),
				ChannelID:   id.ID,
				ChannelType: id.Type,
				FromUID:     "qps-sender",
				ClientMsgNo: fmt.Sprintf("%s-%d", cid, m),
				Payload:     payload,
			})
		}
		if _, err := st.Append(recs); err != nil {
			b.Fatal(err)
		}
		if _, err := st.LoadRetentionState(); err != nil {
			b.Fatal(err)
		}
		if err := st.Close(); err != nil {
			b.Fatal(err)
		}
		items[i] = PersistedMessageBatchItem{
			Key:      []byte(key),
			ID:       id,
			FromSeq:  3,
			MinSeq:   1,
			Limit:    3,
			MaxBytes: 1 << 20,
			Reverse:  true,
		}
	}

	out := make([]PersistedMessageBatchOutcome, len(items))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		count := 0
		exceeded, err := eng.ReadPersistedMessagesBatchWithCMN(ctx, items, 8<<20, out, func(_ int, _ channel.Message, _ []byte) {
			count++
		})
		if err != nil || exceeded || count != 600 {
			b.Fatalf("ReadPersistedMessagesBatchWithCMN: count=%d exceeded=%v err=%v", count, exceeded, err)
		}
	}
}

func BenchmarkChannelLogReadReverseLarge128K(b *testing.B) {
	eng, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer eng.Close()

	ctx := context.Background()
	key := channel.ChannelKey("1:perf-00@viewer")
	id := channel.ChannelID{ID: "perf-00@viewer", Type: 1}
	st := mustForChannel(b, eng, key, id)
	recs := make([]channel.Record, 4)
	for m := 0; m < 4; m++ {
		recs[m] = buildBenchCompatRecord(channel.Message{
			MessageID:   uint64(500000 + m),
			ChannelID:   id.ID,
			ChannelType: id.Type,
			FromUID:     "perf-00",
			ClientMsgNo: fmt.Sprintf("fixture-0-%d", m),
			Payload:     bytes.Repeat([]byte("L"), 128<<10),
		})
	}
	if _, err := st.Append(recs); err != nil {
		b.Fatal(err)
	}
	if err := st.Close(); err != nil {
		b.Fatal(err)
	}

	logHandle, err := eng.db.Channel(ChannelKey(key), ChannelID{ID: id.ID, Type: id.Type})
	if err != nil {
		b.Fatal(err)
	}
	defer logHandle.Close()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		msgs, err := logHandle.ReadReverse(ctx, 4, ReadOptions{Limit: 50, MaxBytes: 1 << 20})
		if err != nil || len(msgs) != 4 {
			b.Fatalf("ReadReverse: len=%d err=%v", len(msgs), err)
		}
	}
}
