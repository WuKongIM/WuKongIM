package message

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
	"github.com/WuKongIM/WuKongIM/pkg/quorumlog"
)

func TestCompatibilityDecodeStringsIndependenceAndVariants(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		row  messageRow
	}{
		{
			name: "all_six_strings_populated",
			row: messageRow{
				MessageID:         101,
				MessageSeq:        1,
				ChannelType:       2,
				MsgKey:            "mk-101",
				ClientMsgNo:       "cmn-101-abcdef",
				StreamNo:          "stream-101",
				ChannelID:         "group-alpha-01",
				Topic:             "topic-events",
				FromUID:           "uid-sender-42",
				Payload:           []byte("hello-world-payload"),
				ServerTimestampMS: 1730000001234,
			},
		},
		{
			name: "only_client_channel_from",
			row: messageRow{
				MessageID:         102,
				MessageSeq:        2,
				ChannelType:       1,
				ClientMsgNo:       "cmn-102",
				ChannelID:         "u1@u2",
				FromUID:           "u1",
				Payload:           []byte("p2"),
				ServerTimestampMS: 1730000002000,
			},
		},
		{
			name: "single_nonempty_string",
			row: messageRow{
				MessageID:         103,
				MessageSeq:        3,
				ChannelType:       2,
				ChannelID:         "only-chan",
				Payload:           []byte("p3"),
				ServerTimestampMS: 1730000003000,
			},
		},
		{
			name: "all_empty_strings",
			row: messageRow{
				MessageID:         104,
				MessageSeq:        4,
				ChannelType:       2,
				Payload:           []byte("p4"),
				ServerTimestampMS: 1730000004000,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec, err := compatibilityRecordFromRow(tc.row)
			if err != nil {
				t.Fatalf("compatibilityRecordFromRow: %v", err)
			}
			bufCopy := append([]byte(nil), rec.Payload...)
			got, err := decodeCompatibilityRecordPayloadBorrowed(bufCopy)
			if err != nil {
				t.Fatalf("decodeCompatibilityRecordPayloadBorrowed: %v", err)
			}
			if got.MsgKey != tc.row.MsgKey || got.ClientMsgNo != tc.row.ClientMsgNo ||
				got.StreamNo != tc.row.StreamNo || got.ChannelID != tc.row.ChannelID ||
				got.Topic != tc.row.Topic || got.FromUID != tc.row.FromUID ||
				!bytes.Equal(got.Payload, tc.row.Payload) || got.ServerTimestampMS != tc.row.ServerTimestampMS {
				t.Fatalf("decoded row mismatch: got=%+v want=%+v", got, tc.row)
			}
			// Mutating the wire buffer must not corrupt decoded immutable strings.
			for i := range bufCopy {
				bufCopy[i] = 'X'
			}
			if got.MsgKey != tc.row.MsgKey || got.ClientMsgNo != tc.row.ClientMsgNo ||
				got.StreamNo != tc.row.StreamNo || got.ChannelID != tc.row.ChannelID ||
				got.Topic != tc.row.Topic || got.FromUID != tc.row.FromUID {
				t.Fatalf("decoded strings aliased mutable input buffer: got=%+v want=%+v", got, tc.row)
			}
		})
	}
}

func TestStoreAppendBatchDistinctAndMultiRecordAndLongIdempotencyKeys(t *testing.T) {
	t.Parallel()

	engine, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = engine.Close() }()

	ctx := context.Background()
	const chanCount = 6
	stores := make([]*ChannelStore, chanCount)
	for i := range stores {
		chName := fmt.Sprintf("ch-opt-%02d", i)
		id := channel.ChannelID{ID: chName, Type: 2}
		st, err := engine.ForChannel(channel.ChannelKey("2:"+chName), id)
		if err != nil {
			t.Fatalf("ForChannel(%d): %v", i, err)
		}
		defer func(s *ChannelStore) { _ = s.Close() }(st)
		stores[i] = st
	}

	makeExactItem := func(st *ChannelStore, chID string, seq, msgID uint64, fromUID, cmn string, prevTerm, prevIdx uint64, prevDigest quorumlog.EntryDigest) (AppendBatchItem, quorumlog.EntryDigest) {
		row := messageRow{
			MessageID:         msgID,
			MessageSeq:        seq,
			ChannelType:       2,
			ChannelID:         chID,
			FromUID:           fromUID,
			ClientMsgNo:       cmn,
			Payload:           []byte("payload-" + cmn),
			ServerTimestampMS: 1730000010000 + int64(msgID),
		}
		rec, err := compatibilityRecordFromRow(row)
		if err != nil {
			t.Fatalf("compatibilityRecordFromRow: %v", err)
		}
		rec.Epoch = 1
		var cmdID quorumlog.CommandID
		cmdID[0] = byte(msgID)
		cmdID[1] = byte(msgID >> 8)
		manifest := quorumlog.ProposalManifest{
			Version:        quorumlog.ProposalManifestVersion,
			ChannelEpoch:   1,
			LeaderTerm:     1,
			FenceVersion:   1,
			CommandID:      cmdID,
			BaseOffset:     seq - 1,
			LastOffset:     seq,
			PreviousTerm:   prevTerm,
			PreviousIndex:  prevIdx,
			PreviousDigest: prevDigest,
		}
		entries, ok := quorumlog.DeriveProposalEntries(manifest, 1, func(int) quorumlog.Record {
			return quorumlog.Record{
				ID:                row.MessageID,
				Index:             seq,
				Epoch:             1,
				FromUID:           row.FromUID,
				ClientMsgNo:       row.ClientMsgNo,
				ServerTimestampMS: row.ServerTimestampMS,
				Payload:           row.Payload,
			}
		})
		if !ok || len(entries) != 1 {
			t.Fatalf("DeriveProposalEntries failed")
		}
		manifest.Digest = entries[0].Digest
		return AppendBatchItem{
			Store:                     st,
			Records:                   []channel.Record{rec},
			ExactBaseOffset:           true,
			ExpectedBaseOffset:        seq - 1,
			Proposal:                  manifest,
			Committed:                 seq,
			ServerAllocatedMessageIDs: true,
			Class:                     AppendBatchClassLeaderQuorum,
		}, entries[0].Digest
	}

	// 1. Multi-channel distinct batch including an oversized (>256B) idempotency key to test scratch overflow.
	longUID := strings.Repeat("u", 180)
	longCMN := strings.Repeat("c", 180)
	items := make([]AppendBatchItem, chanCount)
	digests := make([]quorumlog.EntryDigest, chanCount)
	for i := range stores {
		fromUID := fmt.Sprintf("u-%d", i)
		cmn := fmt.Sprintf("cmn-%d-1", i)
		if i == chanCount-1 {
			fromUID = longUID
			cmn = longCMN
		}
		items[i], digests[i] = makeExactItem(stores[i], fmt.Sprintf("ch-opt-%02d", i), 1, uint64(1000+i), fromUID, cmn, 0, 0, quorumlog.EntryDigest{})
	}
	res := StoreAppendBatch(ctx, items)
	for i, r := range res {
		if r.Err != nil || r.Outcome != quorumlog.AppendOutcomeDurable || r.LastOffset != 1 {
			t.Fatalf("distinct batch item %d failed: %+v", i, r)
		}
	}

	// 2. Duplicate idempotency key on the oversized-key channel must be rejected cleanly.
	dupItem, _ := makeExactItem(stores[chanCount-1], fmt.Sprintf("ch-opt-%02d", chanCount-1), 2, 9999, longUID, longCMN, 1, 1, digests[chanCount-1])
	dupRes := StoreAppendBatch(ctx, []AppendBatchItem{dupItem})
	if !errors.Is(dupRes[0].Err, channel.ErrCorruptState) && !errors.Is(dupRes[0].Err, dberrors.ErrConflict) {
		t.Fatalf("expected conflict for duplicate long idempotency key, got %+v", dupRes[0])
	}

	// 3. Same-channel adjacent exact appends in a single StoreAppendBatch (2 consecutive proposals on ch 0 + 1 on ch 1).
	item0Seq2, d0Seq2 := makeExactItem(stores[0], "ch-opt-00", 2, 2001, "u-0", "cmn-0-2", 1, 1, digests[0])
	item0Seq3, _ := makeExactItem(stores[0], "ch-opt-00", 3, 2002, "u-0", "cmn-0-3", 1, 2, d0Seq2)
	item1Seq2, _ := makeExactItem(stores[1], "ch-opt-01", 2, 2003, "u-1", "cmn-1-2", 1, 1, digests[1])
	res2 := StoreAppendBatch(ctx, []AppendBatchItem{item0Seq2, item1Seq2, item0Seq3})
	for i, r := range res2 {
		if r.Err != nil || r.Outcome != quorumlog.AppendOutcomeDurable {
			t.Fatalf("adjacent batch item %d failed: %+v", i, r)
		}
	}
	if res2[0].LastOffset != 2 || res2[1].LastOffset != 2 || res2[2].LastOffset != 3 {
		t.Fatalf("unexpected offsets: %+v", res2)
	}

	// 4. Replay of already-durable exact proposal returns AppendOutcomeAlreadyDurable.
	replayRes := StoreAppendBatch(ctx, []AppendBatchItem{items[0]})
	if replayRes[0].Err != nil || replayRes[0].Outcome != quorumlog.AppendOutcomeAlreadyDurable {
		t.Fatalf("expected AlreadyDurable on exact replay, got %+v", replayRes[0])
	}
}
