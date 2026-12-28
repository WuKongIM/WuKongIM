package message

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"testing"
	"time"
)

func TestMessageEngineOptionsEnableValueSeparation(t *testing.T) {
	opts := messageEngineOptions(nil)
	vs := opts.ValueSeparation
	if !vs.Enabled {
		t.Fatalf("message ValueSeparation.Enabled = false, want true")
	}
	if vs.MinimumSize != 512 {
		t.Fatalf("message ValueSeparation.MinimumSize = %d, want 512", vs.MinimumSize)
	}
	if vs.MaxBlobReferenceDepth != 64 {
		t.Fatalf("message ValueSeparation.MaxBlobReferenceDepth = %d, want 64", vs.MaxBlobReferenceDepth)
	}
	if vs.RewriteMinimumAge != 5*time.Minute {
		t.Fatalf("message ValueSeparation.RewriteMinimumAge = %s, want 5m", vs.RewriteMinimumAge)
	}
	if vs.TargetGarbageRatio != 0.25 {
		t.Fatalf("message ValueSeparation.TargetGarbageRatio = %v, want 0.25", vs.TargetGarbageRatio)
	}
}

func TestMessageDBValueSeparationSurvivesReopenAndBackupRoundTrip(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	eng, err := Open(dir)
	if err != nil {
		t.Fatalf("Open(): %v", err)
	}
	chKey := ChannelKey("valsep-ch:1")
	chID := ChannelID{ID: "valsep-ch", Type: 1}
	logHandle, err := eng.db.Channel(chKey, chID)
	if err != nil {
		t.Fatalf("Channel(): %v", err)
	}

	payloads := make([][]byte, 64)
	records := make([]Record, len(payloads))
	for i := range payloads {
		p := make([]byte, 1536)
		_, _ = rand.Read(p)
		payloads[i] = p
		records[i] = Record{
			ID:                uint64(1000 + i),
			ServerTimestampMS: 1700000000000 + int64(i),
			FromUID:           "alice",
			ClientMsgNo:       fmt.Sprintf("valsep-msg-%04d", i),
			Payload:           p,
		}
	}
	if _, err := logHandle.Append(ctx, records, AppendOptions{Mode: AppendStrict}); err != nil {
		t.Fatalf("Append(): %v", err)
	}
	if err := logHandle.StoreCheckpoint(ctx, Checkpoint{Epoch: 1, HW: uint64(len(payloads))}); err != nil {
		t.Fatalf("StoreCheckpoint(): %v", err)
	}
	if err := logHandle.Close(); err != nil {
		t.Fatalf("logHandle.Close(): %v", err)
	}

	reader, err := eng.db.OpenBackupSnapshot(ctx, BackupSnapshotRequest{
		HashSlot: 1,
		Channels: []BackupChannelCut{{
			Key:        chKey,
			ID:         chID,
			Checkpoint: Checkpoint{Epoch: 1, HW: uint64(len(payloads))},
		}},
	})
	if err != nil {
		t.Fatalf("OpenBackupSnapshot(): %v", err)
	}
	snapBytes, err := io.ReadAll(reader)
	if err != nil {
		_ = reader.Close()
		t.Fatalf("ReadAll(snapshot): %v", err)
	}
	if err := reader.Close(); err != nil {
		t.Fatalf("reader.Close(): %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("eng.Close(): %v", err)
	}

	// Reopen original DB and verify all records intact.
	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen Open(): %v", err)
	}
	defer reopened.Close()
	reLog, err := reopened.db.Channel(chKey, chID)
	if err != nil {
		t.Fatalf("reopen Channel(): %v", err)
	}
	defer reLog.Close()
	gotMsgs, err := reLog.Read(ctx, 1, ReadOptions{Limit: len(payloads) + 10})
	if err != nil || len(gotMsgs) != len(payloads) {
		t.Fatalf("reopen Read() len=%d err=%v, want %d", len(gotMsgs), err, len(payloads))
	}
	for i, msg := range gotMsgs {
		if !bytes.Equal(msg.Payload, payloads[i]) {
			t.Fatalf("reopen record %d payload mismatch", i)
		}
	}

	// Import backup snapshot into fresh MessageDB and verify byte-exact parity.
	restored, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("restored Open(): %v", err)
	}
	defer restored.Close()
	stats, err := restored.db.ImportBackupSnapshot(ctx, snapBytes)
	if err != nil || stats.MessageCount != uint64(len(payloads)) {
		t.Fatalf("ImportBackupSnapshot() stats=%+v err=%v", stats, err)
	}
	resLog, err := restored.db.Channel(chKey, chID)
	if err != nil {
		t.Fatalf("restored Channel(): %v", err)
	}
	defer resLog.Close()
	resMsgs, err := resLog.Read(ctx, 1, ReadOptions{Limit: len(payloads) + 10})
	if err != nil || len(resMsgs) != len(payloads) {
		t.Fatalf("restored Read() len=%d err=%v, want %d", len(resMsgs), err, len(payloads))
	}
	for i, msg := range resMsgs {
		if !bytes.Equal(msg.Payload, payloads[i]) {
			t.Fatalf("restored record %d payload mismatch", i)
		}
	}
}
