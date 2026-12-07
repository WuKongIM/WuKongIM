package message

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
)

func TestCompatibilityReadIndexesRetentionAndCursorWorkflow(t *testing.T) {
	engine := openCompatEngine(t)
	key := channel.ChannelKey("compat-operational")
	id := channel.ChannelID{ID: "compat-operational", Type: 1}
	store := mustForChannel(t, engine, key, id)
	defer store.Close()
	records := []channel.Record{
		compatOperationalRecord(t, id, 1001, "shared", "u1", 100),
		compatOperationalRecord(t, id, 1002, "shared", "u2", 200),
		compatOperationalRecord(t, id, 1003, "third", "u1", 300),
	}
	if _, err := store.Append(records); err != nil {
		t.Fatalf("Append() error = %v", err)
	}

	forward, err := store.ReadOffsets(0, 2, 1<<20)
	if err != nil || len(forward) != 2 || forward[0].Offset != 0 || forward[1].Offset != 1 {
		t.Fatalf("ReadOffsets() = %#v, %v", forward, err)
	}
	reverse, err := store.ReadOffsetsReverse(math.MaxUint64, 2, 1<<20)
	if err != nil || len(reverse) != 2 || reverse[0].Offset != 2 || reverse[1].Offset != 1 {
		t.Fatalf("ReadOffsetsReverse() = %#v, %v", reverse, err)
	}
	engineForward, err := engine.Read(key, 0, 2, 1<<20)
	if err != nil || len(engineForward) != 2 || engineForward[0].Offset != 0 || engineForward[1].Offset != 1 {
		t.Fatalf("Engine.Read() = %#v, %v", engineForward, err)
	}
	engineReverse, err := engine.ReadReverse(key, math.MaxUint64, 2, 1<<20)
	if err != nil || len(engineReverse) != 2 || engineReverse[0].Offset != 2 || engineReverse[1].Offset != 1 {
		t.Fatalf("Engine.ReadReverse() = %#v, %v", engineReverse, err)
	}
	latest, err := engine.ListLatestMessages(context.Background(), 0, 2)
	if err != nil || len(latest.Messages) != 2 || latest.Messages[0].MessageID != 1003 || latest.Messages[1].MessageID != 1002 || !latest.HasMore {
		t.Fatalf("Engine.ListLatestMessages() = %#v, %v", latest, err)
	}

	message, present, err := store.GetMessageByMessageID(1002)
	if err != nil || !present || message.MessageSeq != 2 || message.FromUID != "u2" {
		t.Fatalf("GetMessageByMessageID() = %#v, present %v, error %v", message, present, err)
	}
	seq, present, err := store.GetLastSenderMessageSeq(context.Background(), "u1", 3)
	if err != nil || !present || seq != 3 {
		t.Fatalf("GetLastSenderMessageSeq() = %d, present %v, error %v", seq, present, err)
	}
	clientPage, nextBefore, hasMore, err := store.ListMessagesByClientMsgNo("shared", 0, 1)
	if err != nil || len(clientPage) != 1 || clientPage[0].MessageSeq != 2 || !hasMore || nextBefore != 2 {
		t.Fatalf("ListMessagesByClientMsgNo(first) = %#v, cursor %d, more %v, error %v", clientPage, nextBefore, hasMore, err)
	}
	clientPage, _, hasMore, err = store.ListMessagesByClientMsgNo("shared", nextBefore, 1)
	if err != nil || len(clientPage) != 1 || clientPage[0].MessageSeq != 1 || hasMore {
		t.Fatalf("ListMessagesByClientMsgNo(second) = %#v, more %v, error %v", clientPage, hasMore, err)
	}

	idempotencyKey := channel.IdempotencyKey{ChannelID: id, FromUID: "u3", ClientMsgNo: "manual"}
	idempotencyEntry := channel.IdempotencyEntry{MessageID: 1999, MessageSeq: 4, Offset: 3}
	if err := store.PutIdempotency(idempotencyKey, idempotencyEntry); err != nil {
		t.Fatalf("PutIdempotency() error = %v", err)
	}
	gotEntry, present, err := store.GetIdempotency(idempotencyKey)
	if err != nil || !present || gotEntry != idempotencyEntry {
		t.Fatalf("GetIdempotency() = %#v, present %v, error %v", gotEntry, present, err)
	}

	expired, err := store.ScanExpiredMessagePrefix(0, time.Unix(250, 0), 10)
	if err != nil || expired.FromSeq != 1 || expired.ThroughSeq != 2 || expired.Count != 2 {
		t.Fatalf("ScanExpiredMessagePrefix() = %#v, %v", expired, err)
	}
	if err := store.StoreCommittedDispatchCursor("delivery", 2); err != nil {
		t.Fatalf("StoreCommittedDispatchCursor() error = %v", err)
	}
	if err := store.StoreCommittedDispatchCursor("delivery", 1); err != nil {
		t.Fatalf("StoreCommittedDispatchCursor(regression no-op) error = %v", err)
	}
	if durable, err := store.ConfirmCommittedDispatchCursorDurable("delivery", 2); err != nil || durable != 2 {
		t.Fatalf("ConfirmCommittedDispatchCursorDurable() = %d, %v", durable, err)
	}
	if _, err := store.ConfirmCommittedDispatchCursorDurable("delivery", 3); !errors.Is(err, channel.ErrCorruptState) {
		t.Fatalf("ConfirmCommittedDispatchCursorDurable(ahead) error = %v", err)
	}
	if err := store.AdvanceCommittedDispatchCursorDurable("delivery", 3); err != nil {
		t.Fatalf("AdvanceCommittedDispatchCursorDurable() error = %v", err)
	}
	if err := store.AdvanceCommittedDispatchCursorDurable("delivery", 2); !errors.Is(err, channel.ErrCorruptState) {
		t.Fatalf("AdvanceCommittedDispatchCursorDurable(regression) error = %v", err)
	}
	if cursor, present, err := store.LoadCommittedDispatchCursor("delivery"); err != nil || !present || cursor != 3 {
		t.Fatalf("LoadCommittedDispatchCursor() = %d, present %v, error %v", cursor, present, err)
	}
}

func TestCompatibilityCheckpointHistoryAndSnapshotWorkflow(t *testing.T) {
	engine := openCompatEngine(t)
	id := channel.ChannelID{ID: "compat-state", Type: 1}
	store := mustForChannel(t, engine, "compat-state", id)
	defer store.Close()
	if _, err := store.Append([]channel.Record{
		compatOperationalRecord(t, id, 2001, "state-1", "u1", 100),
		compatOperationalRecord(t, id, 2002, "state-2", "u1", 200),
		compatOperationalRecord(t, id, 2003, "state-3", "u1", 300),
	}); err != nil {
		t.Fatalf("Append() error = %v", err)
	}
	if err := store.StoreCheckpoint(channel.Checkpoint{Epoch: 1, LogStartOffset: 0, HW: 1}); err != nil {
		t.Fatalf("StoreCheckpoint() error = %v", err)
	}
	if err := store.StoreCheckpointHWMonotonic(context.Background(), 2); err != nil {
		t.Fatalf("StoreCheckpointHWMonotonic() error = %v", err)
	}
	if err := store.StoreCheckpointHWMonotonic(context.Background(), 1); err != nil {
		t.Fatalf("StoreCheckpointHWMonotonic(no-op) error = %v", err)
	}
	if err := store.StoreCheckpointMonotonic(context.Background(), channel.Checkpoint{Epoch: 1, LogStartOffset: 0, HW: 3}, 3, 3); err != nil {
		t.Fatalf("StoreCheckpointMonotonic() error = %v", err)
	}
	checkpoint, err := store.LoadCheckpoint()
	if err != nil || checkpoint != (channel.Checkpoint{Epoch: 1, HW: 3}) {
		t.Fatalf("LoadCheckpoint() = %#v, %v", checkpoint, err)
	}

	point := channel.EpochPoint{Epoch: 2, StartOffset: 3}
	if err := store.BeginEpoch(context.Background(), point, 3); err != nil {
		t.Fatalf("BeginEpoch() error = %v", err)
	}
	if err := store.BeginEpoch(context.Background(), point, 3); err != nil {
		t.Fatalf("BeginEpoch(idempotent) error = %v", err)
	}
	if err := store.AppendHistory(channel.EpochPoint{Epoch: 3, StartOffset: 4}); err != nil {
		t.Fatalf("AppendHistory() error = %v", err)
	}
	history, err := store.LoadHistory()
	if err != nil || len(history) != 2 || history[0] != point || history[1] != (channel.EpochPoint{Epoch: 3, StartOffset: 4}) {
		t.Fatalf("LoadHistory() = %#v, %v", history, err)
	}
	if err := store.TruncateHistoryTo(3); err != nil {
		t.Fatalf("TruncateHistoryTo() error = %v", err)
	}
	history, err = store.LoadHistory()
	if err != nil || len(history) != 1 || history[0] != point {
		t.Fatalf("LoadHistory(after truncate) = %#v, %v", history, err)
	}

	if err := store.StoreSnapshotPayload([]byte("compat-snapshot-before")); err != nil {
		t.Fatalf("StoreSnapshotPayload() error = %v", err)
	}
	if payload, err := store.LoadSnapshotPayload(); err != nil || string(payload) != "compat-snapshot-before" {
		t.Fatalf("LoadSnapshotPayload() = %q, %v", payload, err)
	}
	leo, err := store.InstallSnapshotAtomically(context.Background(), channel.Snapshot{
		ChannelKey: "compat-state", Epoch: 2, EndOffset: 3, Payload: []byte("compat-snapshot-after"),
	}, channel.Checkpoint{Epoch: 2, LogStartOffset: 3, HW: 3}, point)
	if err != nil || leo != 3 {
		t.Fatalf("InstallSnapshotAtomically() = %d, %v", leo, err)
	}
	if payload, err := store.LoadSnapshotPayload(); err != nil || string(payload) != "compat-snapshot-after" {
		t.Fatalf("LoadSnapshotPayload(after install) = %q, %v", payload, err)
	}
	checkpoint, err = store.LoadCheckpoint()
	if err != nil || checkpoint != (channel.Checkpoint{Epoch: 2, LogStartOffset: 3, HW: 3}) {
		t.Fatalf("snapshot checkpoint = %#v, %v", checkpoint, err)
	}
}

func compatOperationalRecord(t *testing.T, id channel.ChannelID, messageID uint64, clientMsgNo, fromUID string, timestamp int32) channel.Record {
	t.Helper()
	message := channel.Message{
		MessageID: messageID, ClientMsgNo: clientMsgNo, FromUID: fromUID, Timestamp: timestamp,
		ChannelID: id.ID, ChannelType: id.Type, Payload: []byte(clientMsgNo),
	}
	payload := encodeCompatTestMessage(t, message)
	return channel.Record{ID: messageID, Payload: payload, SizeBytes: len(payload)}
}

func compatOperationalRecordWithTimes(t *testing.T, id channel.ChannelID, messageID uint64, clientMsgNo, fromUID string, timestamp int32, serverTimestampMS int64) channel.Record {
	t.Helper()
	message := channel.Message{
		MessageID: messageID, ClientMsgNo: clientMsgNo, FromUID: fromUID, Timestamp: timestamp, ServerTimestampMS: serverTimestampMS,
		ChannelID: id.ID, ChannelType: id.Type, Payload: []byte(clientMsgNo),
	}
	record, err := EncodeMessageRecord(message, 0)
	if err != nil {
		t.Fatalf("EncodeMessageRecord() error = %v", err)
	}
	return record
}

func TestScanExpiredMessagePrefixUsesServerTimestampMSAndLegacyFallback(t *testing.T) {
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	t.Run("server_timestamp_ms_prefix_boundary_limit_and_resume", func(t *testing.T) {
		engine := openCompatEngine(t)
		id := channel.ChannelID{ID: "expired-ms", Type: 1}
		store := mustForChannel(t, engine, channel.ChannelKey("expired-ms"), id)
		defer store.Close()

		_, err := store.Append([]channel.Record{
			compatOperationalRecordWithTimes(t, id, 3001, "m1", "u1", 0, base.Add(-2*time.Hour).UnixMilli()),
			compatOperationalRecordWithTimes(t, id, 3002, "m2", "u1", 0, base.Add(-time.Hour).UnixMilli()),
			compatOperationalRecordWithTimes(t, id, 3003, "m3", "u1", 0, base.Add(-time.Hour+time.Millisecond).UnixMilli()),
		})
		if err != nil {
			t.Fatalf("Append() error = %v", err)
		}

		// Exact cutoff inclusive: seq 1 and 2 expire, seq 3 (+1ms) stops the prefix scan.
		cutoff := base.Add(-time.Hour)
		got, err := store.ScanExpiredMessagePrefix(1, cutoff, 10)
		if err != nil || got.FromSeq != 1 || got.ThroughSeq != 2 || got.Count != 2 {
			t.Fatalf("ScanExpiredMessagePrefix(1, cutoff, 10) = %#v, %v; want FromSeq=1 ThroughSeq=2 Count=2", got, err)
		}

		// Limit caps the scanned count even when more rows are expired.
		limited, err := store.ScanExpiredMessagePrefix(1, cutoff, 1)
		if err != nil || limited.FromSeq != 1 || limited.ThroughSeq != 1 || limited.Count != 1 {
			t.Fatalf("ScanExpiredMessagePrefix(1, cutoff, 1) = %#v, %v; want FromSeq=1 ThroughSeq=1 Count=1", limited, err)
		}

		// Resuming from seq 2 scans only seq 2.
		resumed, err := store.ScanExpiredMessagePrefix(2, cutoff, 10)
		if err != nil || resumed.FromSeq != 2 || resumed.ThroughSeq != 2 || resumed.Count != 1 {
			t.Fatalf("ScanExpiredMessagePrefix(2, cutoff, 10) = %#v, %v; want FromSeq=2 ThroughSeq=2 Count=1", resumed, err)
		}

		// Full-channel expiry when cutoff passes seq 3.
		all, err := store.ScanExpiredMessagePrefix(3, base, 10)
		if err != nil || all.FromSeq != 3 || all.ThroughSeq != 3 || all.Count != 1 {
			t.Fatalf("ScanExpiredMessagePrefix(3, base, 10) = %#v, %v; want FromSeq=3 ThroughSeq=3 Count=1", all, err)
		}

		// Past LEO returns zero ThroughSeq cleanly.
		past, err := store.ScanExpiredMessagePrefix(4, base, 10)
		if err != nil || past.FromSeq != 4 || past.ThroughSeq != 0 || past.Count != 0 {
			t.Fatalf("ScanExpiredMessagePrefix(4, base, 10) = %#v, %v; want empty", past, err)
		}
	})

	t.Run("stops_conservatively_on_zero_timestamp_and_supports_legacy_timestamp", func(t *testing.T) {
		if _, ok := messageRowTime(messageRow{}); ok {
			t.Fatal("messageRowTime(zero) ok = true, want false")
		}

		engine := openCompatEngine(t)
		id := channel.ChannelID{ID: "expired-mixed", Type: 1}
		store := mustForChannel(t, engine, channel.ChannelKey("expired-mixed"), id)
		defer store.Close()

		_, err := store.Append([]channel.Record{
			// Legacy Timestamp only (expired even after Append fills default ServerTimestampMS=now).
			compatOperationalRecordWithTimes(t, id, 4001, "legacy", "u1", int32(base.Add(-2*time.Hour).Unix()), 0),
			// Fresh v3 row stops the prefix scan even though seq 3 has an expired timestamp.
			compatOperationalRecordWithTimes(t, id, 4002, "fresh", "u1", 0, base.Add(-10*time.Minute).UnixMilli()),
			compatOperationalRecordWithTimes(t, id, 4003, "after-fresh", "u1", 0, base.Add(-2*time.Hour).UnixMilli()),
		})
		if err != nil {
			t.Fatalf("Append() error = %v", err)
		}

		got, err := store.ScanExpiredMessagePrefix(1, base.Add(-time.Hour), 10)
		if err != nil || got.ThroughSeq != 1 || got.Count != 1 {
			t.Fatalf("ScanExpiredMessagePrefix(mixed) = %#v, %v; want ThroughSeq=1 Count=1", got, err)
		}

		// Write an untimestamped row (Timestamp=0, ServerTimestampMS=0) directly to verify conservative stop.
		zeroKey := encodeMessageRowKey(store.log.key, 1, messageHeaderFamilyID)
		zeroVal, err := encodeMessageHeader(zeroKey, messageRow{MessageSeq: 1, MessageID: 4001})
		if err != nil {
			t.Fatalf("encodeMessageHeader() error = %v", err)
		}
		batch := store.log.db.engine.NewBatch()
		defer batch.Close()
		if err := batch.Set(zeroKey, zeroVal); err != nil {
			t.Fatalf("batch.Set(zero header) error = %v", err)
		}
		if err := batch.Commit(true); err != nil {
			t.Fatalf("batch.Commit(zero header) error = %v", err)
		}
		stopped, err := store.ScanExpiredMessagePrefix(1, base, 10)
		if err != nil || stopped.ThroughSeq != 0 || stopped.Count != 0 {
			t.Fatalf("ScanExpiredMessagePrefix(zero header) = %#v, %v; want ThroughSeq=0 Count=0", stopped, err)
		}

		// Migrated row with matching Timestamp + ServerTimestampMS preserves sub-second precision.
		id2 := channel.ChannelID{ID: "expired-migrated", Type: 1}
		store2 := mustForChannel(t, engine, channel.ChannelKey("expired-migrated"), id2)
		defer store2.Close()
		migratedSec := base.Add(-time.Hour)
		_, err = store2.Append([]channel.Record{
			compatOperationalRecordWithTimes(t, id2, 4004, "migrated-subsec", "u1", int32(migratedSec.Unix()), migratedSec.Add(500*time.Millisecond).UnixMilli()),
		})
		if err != nil {
			t.Fatalf("Append(migrated) error = %v", err)
		}
		beforeHalf, err := store2.ScanExpiredMessagePrefix(1, migratedSec.Add(200*time.Millisecond), 10)
		if err != nil || beforeHalf.ThroughSeq != 0 || beforeHalf.Count != 0 {
			t.Fatalf("ScanExpiredMessagePrefix(migrated before +500ms) = %#v, %v; want ThroughSeq=0 Count=0", beforeHalf, err)
		}
		atHalf, err := store2.ScanExpiredMessagePrefix(1, migratedSec.Add(500*time.Millisecond), 10)
		if err != nil || atHalf.ThroughSeq != 1 || atHalf.Count != 1 {
			t.Fatalf("ScanExpiredMessagePrefix(migrated at +500ms) = %#v, %v; want ThroughSeq=1 Count=1", atHalf, err)
		}
	})
}
