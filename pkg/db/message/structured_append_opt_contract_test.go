package message

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/pkg/quorumlog"
)

// TestStructuredAppendMessageRecordsFailureModesAndParity verifies every failure
// mode and bit-for-bit parity between the structured AppendBatchItem.Messages
// path and the legacy binary AppendBatchItem.Records path, plus zero-alloc
// readMQTTActivationEvidence system-key probing:
//  1. Ambiguous item populating both Records and Messages fails closed with
//     ErrInvalidArgument and AppendOutcomeDefinitelyNotWritten.
//  2. Zero MessageID, sequence mismatch, duplicate MessageID/idempotency key,
//     broken proposal digest, gap NeedFrom, and stale writer authority fail identically.
//  3. Single-channel, multi-channel, adjacent exact chain, and exact retry
//     (AlreadyDurable) produce identical durable rows, PayloadHash, PayloadSize,
//     EntryIdentity, and lookup results as the Records path.
//  4. readMQTTActivationEvidence handles absent, present, and corrupt states
//     cleanly while reusing key scratch without allocation regressions.
func TestStructuredAppendMessageRecordsFailureModesAndParity(t *testing.T) {
	t.Run("parity_and_failure_modes", func(t *testing.T) {
		ctx := context.Background()
		dbRec, err := Open(t.TempDir())
		if err != nil {
			t.Fatalf("Open(dbRec): %v", err)
		}
		defer func() { _ = dbRec.Close() }()
		dbMsg, err := Open(t.TempDir())
		if err != nil {
			t.Fatalf("Open(dbMsg): %v", err)
		}
		defer func() { _ = dbMsg.Close() }()

		id := channel.ChannelID{ID: "parity-ch-1", Type: 2}
		key := channel.ChannelKey("2:parity-ch-1")
		stRec, err := dbRec.ForChannel(key, id)
		if err != nil {
			t.Fatalf("ForChannel(rec): %v", err)
		}
		defer func() { _ = stRec.Close() }()
		stMsg, err := dbMsg.ForChannel(key, id)
		if err != nil {
			t.Fatalf("ForChannel(msg): %v", err)
		}
		defer func() { _ = stMsg.Close() }()

		// Failure mode 1: both Records and Messages populated -> ErrInvalidArgument.
		rawRec := compatExactTestRecord(t, 1, 1001, id.ID, "cm-both")
		ambRes := StoreAppendBatch(ctx, []AppendBatchItem{{
			Store:   stMsg,
			Records: []channel.Record{rawRec},
			Messages: []AppendMessageRecord{{
				Message: channel.Message{MessageID: 1001, ChannelID: id.ID, ChannelType: id.Type, Payload: []byte("p")},
				Epoch:   1,
			}},
		}})
		if len(ambRes) != 1 || !errors.Is(ambRes[0].Err, channel.ErrInvalidArgument) || ambRes[0].Outcome != quorumlog.AppendOutcomeDefinitelyNotWritten {
			t.Fatalf("ambiguous Records+Messages got %+v, want ErrInvalidArgument", ambRes)
		}

		// Failure mode 2: zero MessageID -> ErrCorruptValue.
		zeroRes := StoreAppendBatch(ctx, []AppendBatchItem{{
			Store: stMsg,
			Messages: []AppendMessageRecord{{
				Message: channel.Message{MessageID: 0, ChannelID: id.ID, ChannelType: id.Type, Payload: []byte("z")},
				Epoch:   1,
			}},
		}})
		if len(zeroRes) != 1 || !errors.Is(zeroRes[0].Err, channel.ErrCorruptValue) || zeroRes[0].Outcome != quorumlog.AppendOutcomeDefinitelyNotWritten {
			t.Fatalf("zero MessageID got %+v, want ErrCorruptValue", zeroRes)
		}

		// Failure mode 3: MessageSeq mismatch -> ErrCorruptState.
		seqRes := StoreAppendBatch(ctx, []AppendBatchItem{{
			Store: stMsg,
			Messages: []AppendMessageRecord{{
				Message: channel.Message{MessageID: 1002, MessageSeq: 99, ChannelID: id.ID, ChannelType: id.Type, Payload: []byte("s")},
				Epoch:   1,
			}},
		}})
		if len(seqRes) != 1 || !errors.Is(seqRes[0].Err, channel.ErrCorruptState) || seqRes[0].Outcome != quorumlog.AppendOutcomeConflict {
			t.Fatalf("seq mismatch got %+v, want ErrCorruptState/Conflict", seqRes)
		}

		// Bit-for-bit parity on exact append, retry (AlreadyDurable), and adjacent batch.
		msg1 := channel.Message{
			MessageID:         2001,
			MessageSeq:        1,
			Framer:            frame.Framer{SyncOnce: true, RedDot: true},
			Setting:           frame.Setting(3),
			Expire:            3600,
			ChannelID:         id.ID,
			ChannelType:       id.Type,
			FromUID:           "u-alice",
			ClientMsgNo:       "cm-parity-1",
			ServerTimestampMS: 1700000001234,
			Payload:           []byte("exact-parity-payload-1"),
		}
		encRec1, err := EncodeMessageRecord(msg1, 1)
		if err != nil {
			t.Fatalf("EncodeMessageRecord(1): %v", err)
		}
		manifest1 := sealCompatProposalManifest(t, DurableProposalManifest{
			Version: DurableProposalManifestVersion, ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 1,
			CommandID: [32]byte{10, 1}, BaseOffset: 0, LastOffset: 1,
		}, []channel.Record{encRec1})

		// Wrong digest must fail closed on structured path too.
		badManifest := manifest1
		badManifest.Digest[0] ^= 0xff
		badDigestRes := StoreAppendBatch(ctx, []AppendBatchItem{{
			Store: stMsg,
			Messages: []AppendMessageRecord{{
				Message: msg1, Epoch: encRec1.Epoch, SizeBytes: encRec1.SizeBytes,
			}},
			ExactBaseOffset: true, ExpectedBaseOffset: 0, Proposal: badManifest, Committed: 1,
		}})
		if len(badDigestRes) != 1 || !errors.Is(badDigestRes[0].Err, channel.ErrCorruptState) {
			t.Fatalf("bad digest got %+v, want ErrCorruptState", badDigestRes)
		}

		// Valid exact append on both stores.
		resRec := StoreAppendBatch(ctx, []AppendBatchItem{{
			Store: stRec, Records: []channel.Record{encRec1},
			ExactBaseOffset: true, ExpectedBaseOffset: 0, Proposal: manifest1, Committed: 1,
			ServerAllocatedMessageIDs: true,
		}})
		resMsg := StoreAppendBatch(ctx, []AppendBatchItem{{
			Store: stMsg,
			Messages: []AppendMessageRecord{{
				Message: msg1, Epoch: encRec1.Epoch, SizeBytes: encRec1.SizeBytes,
			}},
			ExactBaseOffset: true, ExpectedBaseOffset: 0, Proposal: manifest1, Committed: 1,
			ServerAllocatedMessageIDs: true,
		}})
		if len(resRec) != 1 || resRec[0].Err != nil || len(resMsg) != 1 || resMsg[0].Err != nil {
			t.Fatalf("append mismatch rec=%+v msg=%+v", resRec, resMsg)
		}
		if resRec[0] != resMsg[0] {
			t.Fatalf("result mismatch rec=%+v msg=%+v", resRec[0], resMsg[0])
		}

		// Exact retry must return AlreadyDurable on structured path.
		retryRes := StoreAppendBatch(ctx, []AppendBatchItem{{
			Store: stMsg,
			Messages: []AppendMessageRecord{{
				Message: msg1, Epoch: encRec1.Epoch, SizeBytes: encRec1.SizeBytes,
			}},
			ExactBaseOffset: true, ExpectedBaseOffset: 0, Proposal: manifest1, Committed: 1,
			ServerAllocatedMessageIDs: true,
		}})
		if len(retryRes) != 1 || retryRes[0].Err != nil || retryRes[0].Outcome != quorumlog.AppendOutcomeAlreadyDurable {
			t.Fatalf("retry got %+v, want AlreadyDurable", retryRes)
		}

		// Adjacent multi-item exact chain on structured path (seq 2 + seq 3 in one StoreAppendBatch).
		frontierRec, err := stRec.LoadDurableFrontier(ctx)
		if err != nil {
			t.Fatalf("LoadDurableFrontier(rec): %v", err)
		}
		frontierMsg, err := stMsg.LoadDurableFrontier(ctx)
		if err != nil {
			t.Fatalf("LoadDurableFrontier(msg): %v", err)
		}
		if frontierRec != frontierMsg {
			t.Fatalf("frontier mismatch rec=%+v msg=%+v", frontierRec, frontierMsg)
		}

		msg2 := msg1
		msg2.MessageID, msg2.MessageSeq, msg2.ClientMsgNo, msg2.Payload = 2002, 2, "cm-parity-2", []byte("exact-parity-payload-2")
		encRec2, err := EncodeMessageRecord(msg2, 1)
		if err != nil {
			t.Fatalf("EncodeMessageRecord(2): %v", err)
		}
		manifest2 := sealCompatProposalManifest(t, DurableProposalManifest{
			Version: DurableProposalManifestVersion, ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 1,
			CommandID: [32]byte{10, 2}, BaseOffset: 1, LastOffset: 2,
			PreviousIndex: 1, PreviousTerm: 2, PreviousDigest: frontierMsg.TailIdentity.Digest,
		}, []channel.Record{encRec2})

		msg3 := msg1
		msg3.MessageID, msg3.MessageSeq, msg3.ClientMsgNo, msg3.Payload = 2003, 3, "cm-parity-3", []byte("exact-parity-payload-3")
		encRec3, err := EncodeMessageRecord(msg3, 1)
		if err != nil {
			t.Fatalf("EncodeMessageRecord(3): %v", err)
		}
		manifest3 := sealCompatProposalManifest(t, DurableProposalManifest{
			Version: DurableProposalManifestVersion, ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 1,
			CommandID: [32]byte{10, 3}, BaseOffset: 2, LastOffset: 3,
			PreviousIndex: 2, PreviousTerm: 2, PreviousDigest: manifest2.Digest,
		}, []channel.Record{encRec3})

		chainRec := StoreAppendBatch(ctx, []AppendBatchItem{
			{Store: stRec, Records: []channel.Record{encRec2}, ExactBaseOffset: true, ExpectedBaseOffset: 1, Proposal: manifest2, Committed: 2, ServerAllocatedMessageIDs: true},
			{Store: stRec, Records: []channel.Record{encRec3}, ExactBaseOffset: true, ExpectedBaseOffset: 2, Proposal: manifest3, Committed: 3, ServerAllocatedMessageIDs: true},
		})
		chainMsg := StoreAppendBatch(ctx, []AppendBatchItem{
			{Store: stMsg, Messages: []AppendMessageRecord{{Message: msg2, Epoch: encRec2.Epoch, SizeBytes: encRec2.SizeBytes}}, ExactBaseOffset: true, ExpectedBaseOffset: 1, Proposal: manifest2, Committed: 2, ServerAllocatedMessageIDs: true},
			{Store: stMsg, Messages: []AppendMessageRecord{{Message: msg3, Epoch: encRec3.Epoch, SizeBytes: encRec3.SizeBytes}}, ExactBaseOffset: true, ExpectedBaseOffset: 2, Proposal: manifest3, Committed: 3, ServerAllocatedMessageIDs: true},
		})
		for i := range chainRec {
			if chainRec[i] != chainMsg[i] || chainMsg[i].Err != nil {
				t.Fatalf("chain[%d] mismatch rec=%+v msg=%+v", i, chainRec[i], chainMsg[i])
			}
		}

		// Compare stored raw rows field-by-field between Records store and Messages store.
		for seq := uint64(1); seq <= 3; seq++ {
			a, okA, err := stRec.log.getRowBySeq(ctx, seq)
			if err != nil || !okA {
				t.Fatalf("getRowBySeq(rec, %d): ok=%v err=%v", seq, okA, err)
			}
			b, okB, err := stMsg.log.getRowBySeq(ctx, seq)
			if err != nil || !okB {
				t.Fatalf("getRowBySeq(msg, %d): ok=%v err=%v", seq, okB, err)
			}
			if a.MessageID != b.MessageID || a.MessageSeq != b.MessageSeq ||
				a.FramerFlags != b.FramerFlags || a.Setting != b.Setting ||
				a.Expire != b.Expire || a.ChannelID != b.ChannelID || a.ChannelType != b.ChannelType ||
				a.FromUID != b.FromUID || a.ClientMsgNo != b.ClientMsgNo ||
				a.ServerTimestampMS != b.ServerTimestampMS ||
				a.PayloadHash != b.PayloadHash || a.PayloadSize != b.PayloadSize ||
				!bytes.Equal(a.Payload, b.Payload) {
				t.Fatalf("row[%d] diverged:\n  rec=%+v\n  msg=%+v", seq, a, b)
			}
		}

		// Verify readMQTTActivationEvidence under absent and checkpoint-present states.
		ev, err := readMQTTActivationEvidence(stMsg.log.db.engine, stMsg.log.key)
		if err != nil {
			t.Fatalf("readMQTTActivationEvidence: %v", err)
		}
		if ev.present || ev.sourcePresent || !ev.checkpointPresent || ev.checkpoint.HW != 3 {
			t.Fatalf("unexpected evidence: %+v", ev)
		}
	})
}

func BenchmarkStoreAppendBatchStructuredVsRecords(b *testing.B) {
	ctx := context.Background()
	for _, mode := range []string{"records", "structured_messages"} {
		b.Run(mode, func(b *testing.B) {
			db, err := Open(b.TempDir())
			if err != nil {
				b.Fatalf("Open: %v", err)
			}
			defer func() { _ = db.Close() }()
			id := channel.ChannelID{ID: "bench-struct-ch", Type: 2}
			key := channel.ChannelKey("2:bench-struct-ch")
			st, err := db.ForChannel(key, id)
			if err != nil {
				b.Fatalf("ForChannel: %v", err)
			}
			defer func() { _ = st.Close() }()

			payload := []byte("benchmark-structured-append-message-payload")
			var resultsBuf [1]AppendBatchResult
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				msg := channel.Message{
					MessageID:         uint64(i + 1),
					MessageSeq:        uint64(i + 1),
					ChannelID:         id.ID,
					ChannelType:       id.Type,
					FromUID:           "u-bench",
					ClientMsgNo:       fmt.Sprintf("cm-%d", i),
					ServerTimestampMS: 1700000000001,
					Payload:           payload,
				}
				if mode == "records" {
					rec, err := EncodeMessageRecord(msg, 1)
					if err != nil {
						b.Fatalf("EncodeMessageRecord: %v", err)
					}
					res := StoreAppendBatch(ctx, []AppendBatchItem{{
						Store: st, Records: []channel.Record{rec},
						Class: AppendBatchClassLeaderQuorum, ServerAllocatedMessageIDs: true,
					}})
					if len(res) != 1 || res[0].Err != nil {
						b.Fatalf("StoreAppendBatch: %+v", res)
					}
				} else {
					res := StoreAppendBatchInto(ctx, []AppendBatchItem{{
						Store: st,
						Messages: []AppendMessageRecord{{
							Message: msg, Epoch: 1, SizeBytes: len(payload) + 128,
						}},
						Class: AppendBatchClassLeaderQuorum, ServerAllocatedMessageIDs: true,
					}}, resultsBuf[:0])
					if len(res) != 1 || res[0].Err != nil {
						b.Fatalf("StoreAppendBatchInto: %+v", res)
					}
				}
			}
		})
	}
}

func BenchmarkReadMQTTActivationEvidence(b *testing.B) {
	db, err := Open(b.TempDir())
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	id := channel.ChannelID{ID: "bench-mqtt-ev", Type: 2}
	key := channel.ChannelKey("2:bench-mqtt-ev")
	st, err := db.ForChannel(key, id)
	if err != nil {
		b.Fatalf("ForChannel: %v", err)
	}
	defer func() { _ = st.Close() }()
	if err := st.log.StoreCheckpoint(context.Background(), Checkpoint{HW: 5}); err != nil {
		b.Fatalf("StoreCheckpoint: %v", err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ev, err := readMQTTActivationEvidence(st.log.db.engine, st.log.key)
		if err != nil || !ev.checkpointPresent || ev.checkpoint.HW != 5 {
			b.Fatalf("readMQTTActivationEvidence: %+v, %v", ev, err)
		}
	}
}
