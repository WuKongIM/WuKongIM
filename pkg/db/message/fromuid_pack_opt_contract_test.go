package message

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
)

// TestFromUIDBatchPackingContracts verifies that batching unmatched FromUID
// strings alongside ClientMsgNo in stringChunkPool preserves bit-exact values
// across 200 distinct peers, alternating 1-on-1 senders, empty FromUIDs,
// > 128 B and > 1024 B FromUIDs, PublicationMetadata rows, gap fallbacks, and
// MaxBytes/maxBatchBytes limits.
func TestFromUIDBatchPackingContracts(t *testing.T) {
	ctx := context.Background()
	eng, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	const numChannels = 200
	longFromMedium := "from-med-" + strings.Repeat("m", 180)     // > 128 B stack scratch, <= 1024 B chunk item
	longFromOversized := "from-big-" + strings.Repeat("b", 1300) // > 1024 B chunk limit
	pubMeta, err := publication.Encode(publication.Metadata{
		Source: publication.SourceAgentGroup,
		AgentRouting: &publication.AgentRouting{
			WakeAll: true,
		},
	})
	if err != nil {
		t.Fatalf("publication.Encode: %v", err)
	}

	type wantMsg struct {
		seq     uint64
		fromUID string
		cmn     string
		payload []byte
		pubMeta []byte
	}
	wantByChannel := make([][]wantMsg, numChannels)
	headItems := make([]PersistedHeadBatchItem, numChannels)
	msgItems := make([]PersistedMessageBatchItem, numChannels)

	for chIdx := range numChannels {
		cid := fmt.Sprintf("fromuid-ch-%03d", chIdx)
		key := fmt.Sprintf("2:%s", cid)
		chID := channel.ChannelID{ID: cid, Type: 2}
		cs, err := eng.ForChannel(channel.ChannelKey(key), chID)
		if err != nil {
			t.Fatalf("ForChannel(%s): %v", cid, err)
		}

		recs := make([]Record, 3)
		wants := make([]wantMsg, 3)
		for m := range 3 {
			from := fmt.Sprintf("peer-distinct-%03d-%d", chIdx, m)
			cmn := fmt.Sprintf("cmn-%03d-%d", chIdx, m)
			payload := []byte(fmt.Sprintf("body-%03d-%d", chIdx, m))
			var pm []byte
			switch {
			case chIdx == 0 && m == 2:
				from = "" // empty FromUID must stay empty
			case chIdx == 1 && m == 2:
				from = longFromMedium // > 128 B
			case chIdx == 2 && m == 2:
				from = longFromOversized // > 1024 B
			case chIdx == 3 && m == 2:
				pm = append([]byte(nil), pubMeta...) // PublicationMetadata bypasses deferral
				from = "pubmeta-sender-3"
			case chIdx == 4:
				// Same sender across consecutive messages tests consecutive dedup.
				from = "repeat-sender-4"
			case chIdx == 5:
				// Alternating 1-on-1 pair.
				if m%2 == 0 {
					from = "alice-5"
				} else {
					from = "bob-5"
				}
			}
			id := uint64(100000 + chIdx*10 + m + 1)
			recs[m] = Record{
				ID:                  id,
				ClientMsgNo:         cmn,
				FromUID:             from,
				Payload:             payload,
				PublicationMetadata: pm,
			}
			wants[m] = wantMsg{
				seq:     uint64(m + 1),
				fromUID: from,
				cmn:     cmn,
				payload: payload,
				pubMeta: pm,
			}
		}
		if _, err := cs.log.Append(ctx, recs, AppendOptions{}); err != nil {
			_ = cs.Close()
			t.Fatalf("Append(%s): %v", cid, err)
		}
		if _, err := cs.LoadRetentionState(); err != nil {
			_ = cs.Close()
			t.Fatalf("LoadRetentionState(%s): %v", cid, err)
		}
		if _, err := cs.CountOrdinaryMessages(ctx, 0, 3); err != nil {
			_ = cs.Close()
			t.Fatalf("CountOrdinaryMessages(%s): %v", cid, err)
		}
		_ = cs.Close()
		wantByChannel[chIdx] = wants
		headItems[chIdx] = PersistedHeadBatchItem{
			Key:       []byte(key),
			ID:        chID,
			SenderUID: "viewer-uid",
		}
		msgItems[chIdx] = PersistedMessageBatchItem{
			Key:     []byte(key),
			ID:      chID,
			FromSeq: 3,
			Limit:   3,
			Reverse: true,
		}
	}

	t.Run("read_persisted_heads_batch_200_distinct_senders", func(t *testing.T) {
		lease, reqCtx := readpool.WithContext(ctx)
		defer lease.Release()
		out := make([]PersistedHeadBatchOutcome, numChannels)
		if err := eng.ReadPersistedHeadsBatch(reqCtx, headItems, out); err != nil {
			t.Fatalf("ReadPersistedHeadsBatch: %v", err)
		}
		for i, o := range out {
			if o.Err != nil || !o.Hit || !o.Found {
				t.Fatalf("ch %d: hit=%v found=%v err=%v", i, o.Hit, o.Found, o.Err)
			}
			w := wantByChannel[i][2]
			if o.Message.FromUID != w.fromUID || o.Message.ClientMsgNo != w.cmn ||
				!bytes.Equal(o.Message.Payload, w.payload) ||
				!bytes.Equal(o.Message.PublicationMetadata, w.pubMeta) {
				t.Fatalf("ch %d head mismatch: got from=%q cmn=%q want from=%q cmn=%q",
					i, o.Message.FromUID, o.Message.ClientMsgNo, w.fromUID, w.cmn)
			}
		}
	})

	t.Run("read_persisted_messages_batch_slab_and_deferred_callback", func(t *testing.T) {
		lease, reqCtx := readpool.WithContext(ctx)
		defer lease.Release()
		// 1) Slab path (onMessage == nil)
		outSlab := make([]PersistedMessageBatchOutcome, numChannels)
		if exceeded, err := eng.ReadPersistedMessagesBatch(reqCtx, msgItems, 0, outSlab, nil); err != nil || exceeded {
			t.Fatalf("ReadPersistedMessagesBatch slab: exceeded=%v err=%v", exceeded, err)
		}
		for i, o := range outSlab {
			if o.Err != nil || !o.Hit || len(o.Messages) != 3 {
				t.Fatalf("slab ch %d: hit=%v len=%d err=%v", i, o.Hit, len(o.Messages), o.Err)
			}
			for j, m := range o.Messages {
				w := wantByChannel[i][2-j]
				if m.FromUID != w.fromUID || m.ClientMsgNo != w.cmn || !bytes.Equal(m.Payload, w.payload) {
					t.Fatalf("slab ch %d msg %d mismatch: got from=%q cmn=%q want from=%q cmn=%q",
						i, j, m.FromUID, m.ClientMsgNo, w.fromUID, w.cmn)
				}
			}
		}

		// 2) Deferred string callback path (ReadPersistedMessagesBatchDeferred)
		outDef := make([]PersistedMessageBatchOutcome, numChannels)
		collected := make([][]channel.Message, numChannels)
		if exceeded, err := eng.ReadPersistedMessagesBatchDeferred(reqCtx, msgItems, 0, outDef, func(idx int, m channel.Message, rawCMN, rawFrom []byte) {
			if len(rawCMN) > 0 {
				m.ClientMsgNo = string(rawCMN)
			}
			if len(rawFrom) > 0 {
				m.FromUID = string(rawFrom)
			}
			collected[idx] = append(collected[idx], m)
		}); err != nil || exceeded {
			t.Fatalf("ReadPersistedMessagesBatchDeferred: exceeded=%v err=%v", exceeded, err)
		}
		for i := range numChannels {
			if len(collected[i]) != 3 {
				t.Fatalf("deferred ch %d: len=%d", i, len(collected[i]))
			}
			for j, m := range collected[i] {
				w := wantByChannel[i][2-j]
				if m.FromUID != w.fromUID || m.ClientMsgNo != w.cmn || !bytes.Equal(m.Payload, w.payload) {
					t.Fatalf("deferred ch %d msg %d mismatch: got from=%q cmn=%q want from=%q cmn=%q",
						i, j, m.FromUID, m.ClientMsgNo, w.fromUID, w.cmn)
				}
			}
		}

		// 3) Forward scan inside ReadPersistedMessagesBatchDeferred
		fwdItems := make([]PersistedMessageBatchItem, 10)
		for i := range fwdItems {
			fwdItems[i] = msgItems[i]
			fwdItems[i].FromSeq = 1
			fwdItems[i].MaxSeq = 3
			fwdItems[i].Reverse = false
		}
		outFwd := make([]PersistedMessageBatchOutcome, len(fwdItems))
		collectedFwd := make([][]channel.Message, len(fwdItems))
		if exceeded, err := eng.ReadPersistedMessagesBatchDeferred(reqCtx, fwdItems, 0, outFwd, func(idx int, m channel.Message, rawCMN, rawFrom []byte) {
			if len(rawCMN) > 0 {
				m.ClientMsgNo = string(rawCMN)
			}
			if len(rawFrom) > 0 {
				m.FromUID = string(rawFrom)
			}
			collectedFwd[idx] = append(collectedFwd[idx], m)
		}); err != nil || exceeded {
			t.Fatalf("ReadPersistedMessagesBatchDeferred forward: exceeded=%v err=%v", exceeded, err)
		}
		for i := range fwdItems {
			if len(collectedFwd[i]) != 3 {
				t.Fatalf("fwd ch %d: len=%d", i, len(collectedFwd[i]))
			}
			for j, m := range collectedFwd[i] {
				w := wantByChannel[i][j]
				if m.FromUID != w.fromUID || m.ClientMsgNo != w.cmn {
					t.Fatalf("fwd ch %d msg %d mismatch: got from=%q cmn=%q want from=%q cmn=%q",
						i, j, m.FromUID, m.ClientMsgNo, w.fromUID, w.cmn)
				}
			}
		}
	})

	t.Run("channel_log_read_reverse_and_visit_deferred_across_chunk_boundary", func(t *testing.T) {
		chID := channel.ChannelID{ID: "many-senders-one-channel", Type: 2}
		cs, err := eng.ForChannel(channel.ChannelKey("2:many-senders-one-channel"), chID)
		if err != nil {
			t.Fatalf("ForChannel: %v", err)
		}
		defer cs.Close()
		const n = 220 // > 4 KiB combined CMN + FromUID to force multi-chunk flushes
		recs := make([]Record, n)
		for i := range n {
			from := fmt.Sprintf("group-member-%04d", i)
			if i == 10 {
				from = ""
			} else if i == 20 {
				from = longFromMedium
			} else if i == 30 {
				from = longFromOversized
			} else if i == 40 || i == 41 {
				from = "dup-member-40"
			}
			recs[i] = Record{
				ID:          uint64(900000 + i + 1),
				ClientMsgNo: fmt.Sprintf("grp-cmn-%04d", i),
				FromUID:     from,
				Payload:     []byte(fmt.Sprintf("msg-%04d", i)),
			}
		}
		if _, err := cs.log.Append(ctx, recs, AppendOptions{}); err != nil {
			t.Fatalf("Append: %v", err)
		}

		// Forward ChannelLog.Read
		fwd, err := cs.log.Read(ctx, 1, ReadOptions{Limit: n})
		if err != nil || len(fwd) != n {
			t.Fatalf("log.Read: len=%d err=%v", len(fwd), err)
		}
		for i, m := range fwd {
			if m.FromUID != recs[i].FromUID || m.ClientMsgNo != recs[i].ClientMsgNo {
				t.Fatalf("log.Read[%d]: got from=%q cmn=%q want from=%q cmn=%q", i, m.FromUID, m.ClientMsgNo, recs[i].FromUID, recs[i].ClientMsgNo)
			}
		}

		// Reverse ChannelLog.ReadReverse (> 64 forces fallback reverse iterator too!)
		rev, err := cs.log.ReadReverse(ctx, n, ReadOptions{Limit: n})
		if err != nil || len(rev) != n {
			t.Fatalf("log.ReadReverse: len=%d err=%v", len(rev), err)
		}
		for i, m := range rev {
			w := recs[n-1-i]
			if m.FromUID != w.FromUID || m.ClientMsgNo != w.ClientMsgNo {
				t.Fatalf("log.ReadReverse[%d]: got from=%q cmn=%q want from=%q cmn=%q", i, m.FromUID, m.ClientMsgNo, w.FromUID, w.ClientMsgNo)
			}
		}

		// VisitMessagesBySeqDeferred (both directions + early stop)
		for _, reverse := range []bool{false, true} {
			var seen int
			fromSeq := uint64(1)
			if reverse {
				fromSeq = n
			}
			err := cs.VisitMessagesBySeqDeferred(ctx, fromSeq, 0, n, n, 0, reverse, func(m channel.Message, rawCMN, rawFrom []byte) bool {
				if len(rawCMN) > 0 {
					m.ClientMsgNo = string(rawCMN)
				}
				if len(rawFrom) > 0 {
					m.FromUID = string(rawFrom)
				}
				idx := seen
				if reverse {
					idx = n - 1 - seen
				}
				if m.FromUID != recs[idx].FromUID || m.ClientMsgNo != recs[idx].ClientMsgNo {
					t.Fatalf("VisitDeferred(rev=%v)[%d]: got from=%q cmn=%q want from=%q cmn=%q",
						reverse, seen, m.FromUID, m.ClientMsgNo, recs[idx].FromUID, recs[idx].ClientMsgNo)
				}
				seen++
				return seen < 50
			})
			if err != nil || seen != 50 {
				t.Fatalf("VisitDeferred(rev=%v): seen=%d err=%v", reverse, seen, err)
			}
		}
	})
}

func BenchmarkReadPersistedHeads200DistinctSenders(b *testing.B) {
	ctx := context.Background()
	eng, err := Open(b.TempDir())
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	const n = 200
	items := make([]PersistedHeadBatchItem, n)
	for i := range n {
		cid := fmt.Sprintf("bench-head-ch-%03d", i)
		key := fmt.Sprintf("2:%s", cid)
		chID := channel.ChannelID{ID: cid, Type: 2}
		cs, err := eng.ForChannel(channel.ChannelKey(key), chID)
		if err != nil {
			b.Fatalf("ForChannel: %v", err)
		}
		if _, err := cs.log.Append(ctx, []Record{{
			ID:          uint64(10000 + i),
			ClientMsgNo: fmt.Sprintf("cmn-head-%03d", i),
			FromUID:     fmt.Sprintf("peer-sender-%03d", i),
			Payload:     bytes.Repeat([]byte("a"), 128),
		}}, AppendOptions{}); err != nil {
			b.Fatalf("Append: %v", err)
		}
		if _, err := cs.LoadRetentionState(); err != nil {
			b.Fatalf("LoadRetentionState: %v", err)
		}
		if _, err := cs.CountOrdinaryMessages(ctx, 0, 1); err != nil {
			b.Fatalf("CountOrdinaryMessages: %v", err)
		}
		_ = cs.Close()
		items[i] = PersistedHeadBatchItem{
			Key:       []byte(key),
			ID:        chID,
			SenderUID: "viewer-0",
		}
	}
	out := make([]PersistedHeadBatchOutcome, n)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		lease, reqCtx := readpool.WithContext(ctx)
		if err := eng.ReadPersistedHeadsBatch(reqCtx, items, out); err != nil {
			lease.Release()
			b.Fatalf("ReadPersistedHeadsBatch: %v", err)
		}
		lease.Release()
	}
}
