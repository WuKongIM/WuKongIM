package engine

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/cockroachdb/pebble/v2/vfs"
)

func TestPebbleOptionsRejectInvalidValueSeparation(t *testing.T) {
	for _, tc := range []struct {
		name string
		vs   ValueSeparationOptions
	}{
		{name: "zero_min_size", vs: ValueSeparationOptions{Enabled: true, MinimumSize: 0, MaxBlobReferenceDepth: 64}},
		{name: "negative_min_size", vs: ValueSeparationOptions{Enabled: true, MinimumSize: -1, MaxBlobReferenceDepth: 64}},
		{name: "zero_max_depth", vs: ValueSeparationOptions{Enabled: true, MinimumSize: 512, MaxBlobReferenceDepth: 0}},
		{name: "negative_rewrite_age", vs: ValueSeparationOptions{Enabled: true, MinimumSize: 512, MaxBlobReferenceDepth: 64, RewriteMinimumAge: -time.Second}},
		{name: "negative_garbage_ratio", vs: ValueSeparationOptions{Enabled: true, MinimumSize: 512, MaxBlobReferenceDepth: 64, TargetGarbageRatio: -0.1}},
		{name: "over_one_garbage_ratio", vs: ValueSeparationOptions{Enabled: true, MinimumSize: 512, MaxBlobReferenceDepth: 64, TargetGarbageRatio: 1.1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := pebbleOptions(Options{ValueSeparation: tc.vs}, nil); !errors.Is(err, dberrors.ErrInvalidArgument) {
				t.Fatalf("pebbleOptions(%s) err = %v, want ErrInvalidArgument", tc.name, err)
			}
		})
	}
}

func TestBufferedTableFSCoalescesBlobFilesLikeSSTables(t *testing.T) {
	base := newStubFS()
	bfs := newBufferedTableFS(base, 16)
	defer bfs.(*bufferedTableFS).Close()

	blobFile, err := bfs.Create("000042.blob", vfs.WriteCategoryUnspecified)
	if err != nil {
		t.Fatalf("Create(blob): %v", err)
	}
	rf := base.created["000042.blob"]
	var expected bytes.Buffer
	for _, chunk := range []string{"aaaa", "bbbb", "cccc", "dddd", "tail"} {
		n, err := blobFile.Write([]byte(chunk))
		if err != nil || n != len(chunk) {
			t.Fatalf("Write(%q) = %d, %v", chunk, n, err)
		}
		expected.WriteString(chunk)
	}
	if rf.buf.Len() >= expected.Len() {
		t.Fatalf("expected trailing .blob bytes to remain buffered before sync, flushed=%d total=%d", rf.buf.Len(), expected.Len())
	}
	if err := blobFile.SyncData(); err != nil {
		t.Fatalf("SyncData(blob): %v", err)
	}
	if !bytes.Equal(rf.buf.Bytes(), expected.Bytes()) {
		t.Fatalf("flushed .blob bytes = %q, want %q", rf.buf.String(), expected.String())
	}
	if len(rf.writes) > 3 {
		t.Fatalf("expected coalesced .blob writes (<=3), got %d", len(rf.writes))
	}
	if err := blobFile.Close(); err != nil {
		t.Fatalf("Close(blob): %v", err)
	}
}

func TestValueSeparationUpgradeMetricsAndV342RollbackContract(t *testing.T) {
	dir := t.TempDir()
	valSepOpts := ValueSeparationOptions{
		Enabled:               true,
		MinimumSize:           512,
		MaxBlobReferenceDepth: 64,
		RewriteMinimumAge:     5 * time.Minute,
		TargetGarbageRatio:    0.25,
	}

	makePayload := func(seed byte, n int) []byte {
		buf := make([]byte, n)
		_, _ = rand.Read(buf)
		buf[0] = seed
		return buf
	}

	// 1. Seed a legacy v3.4.2-style database (FormatDefault, no value separation).
	legacyDB, err := Open(dir, Options{MemTableSize: 512 << 10})
	if err != nil {
		t.Fatalf("Open(legacy): %v", err)
	}
	preUpgrade := make(map[string][]byte, 200)
	for i := 0; i < 200; i++ {
		k := fmt.Sprintf("pre-%04d", i)
		v := makePayload(byte(i), 2048)
		preUpgrade[k] = v
		b := legacyDB.NewBatch()
		if err := b.Set([]byte(k), v); err != nil {
			t.Fatalf("legacy Set: %v", err)
		}
		if err := b.Commit(false); err != nil {
			t.Fatalf("legacy Commit: %v", err)
		}
		b.Close()
	}
	if err := legacyDB.pdb.Flush(); err != nil {
		t.Fatalf("legacy Flush: %v", err)
	}
	if err := legacyDB.Close(); err != nil {
		t.Fatalf("legacy Close: %v", err)
	}

	// 2. Upgrade in-place with ValueSeparation enabled and flush new >= 512B values to .blob files.
	upDB, err := Open(dir, Options{MemTableSize: 512 << 10, ValueSeparation: valSepOpts})
	if err != nil {
		t.Fatalf("Open(upgraded): %v", err)
	}
	for k, want := range preUpgrade {
		got, ok, err := upDB.Get([]byte(k))
		if err != nil || !ok || !bytes.Equal(got, want) {
			t.Fatalf("pre-upgrade key %s mismatch: ok=%v err=%v", k, ok, err)
		}
	}
	postUpgrade := make(map[string][]byte, 250)
	for i := 0; i < 250; i++ {
		k := fmt.Sprintf("post-%04d", i)
		v := makePayload(byte(i+17), 2048)
		postUpgrade[k] = v
		b := upDB.NewBatch()
		if err := b.Set([]byte(k), v); err != nil {
			t.Fatalf("upgraded Set: %v", err)
		}
		if err := b.Commit(false); err != nil {
			t.Fatalf("upgraded Commit: %v", err)
		}
		b.Close()
	}
	if err := upDB.pdb.Flush(); err != nil {
		t.Fatalf("upgraded Flush: %v", err)
	}
	// Delete a subset to exercise tombstones against blob-backed keys.
	delBatch := upDB.NewBatch()
	for i := 0; i < 20; i++ {
		if err := delBatch.Delete([]byte(fmt.Sprintf("post-%04d", i))); err != nil {
			t.Fatalf("upgraded Delete: %v", err)
		}
		delete(postUpgrade, fmt.Sprintf("post-%04d", i))
	}
	if err := delBatch.Commit(true); err != nil {
		t.Fatalf("upgraded Delete Commit: %v", err)
	}
	delBatch.Close()

	// Verify .blob files were created and FlushBytesWritten accounts for blob flush bytes (>500 KiB).
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	blobFiles := 0
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".blob" {
			blobFiles++
		}
	}
	if blobFiles == 0 {
		t.Fatalf("expected >= 1 .blob file in %s after flushing >= 512B values", dir)
	}
	snap := upDB.MetricsSnapshot()
	if snap.FlushBytesWritten < 400<<10 {
		t.Fatalf("FlushBytesWritten = %d, want >= %d (must include BlobBytesFlushed)", snap.FlushBytesWritten, 400<<10)
	}
	if snap.CompactionCount == 0 && snap.CompactionBytesWritten != 0 {
		t.Fatalf("CompactionBytesWritten = %d with 0 compactions (double-counted flush blobs)", snap.CompactionBytesWritten)
	}
	if err := upDB.Close(); err != nil {
		t.Fatalf("upgraded Close: %v", err)
	}

	// 3. Direct rollback to v3.4.2 ReadOnly (FormatDefault, ValueSeparation disabled — e.g. wkcli db inspect).
	roDB, err := Open(dir, Options{ReadOnly: true})
	if err != nil {
		t.Fatalf("Open(v3.4.2 ReadOnly rollback): %v", err)
	}
	for k, want := range postUpgrade {
		got, ok, err := roDB.Get([]byte(k))
		if err != nil || !ok || !bytes.Equal(got, want) {
			t.Fatalf("ReadOnly rollback key %s mismatch: ok=%v err=%v", k, ok, err)
		}
	}
	if _, ok, err := roDB.Get([]byte("post-0000")); err != nil || ok {
		t.Fatalf("deleted key post-0000 visible after ReadOnly rollback: ok=%v err=%v", ok, err)
	}
	if err := roDB.Close(); err != nil {
		t.Fatalf("ReadOnly rollback Close: %v", err)
	}

	// 4. Direct rollback to v3.4.2 ReadWrite (FormatDefault, ValueSeparation disabled), write + flush + verify.
	rwDB, err := Open(dir, Options{MemTableSize: 512 << 10})
	if err != nil {
		t.Fatalf("Open(v3.4.2 RW rollback): %v", err)
	}
	rbVal := makePayload(99, 2048)
	rbBatch := rwDB.NewBatch()
	if err := rbBatch.Set([]byte("rb-after"), rbVal); err != nil {
		t.Fatalf("rollback Set: %v", err)
	}
	if err := rbBatch.Commit(true); err != nil {
		t.Fatalf("rollback Commit: %v", err)
	}
	rbBatch.Close()
	if err := rwDB.pdb.Flush(); err != nil {
		t.Fatalf("rollback Flush: %v", err)
	}
	got, ok, err := rwDB.Get([]byte("rb-after"))
	if err != nil || !ok || !bytes.Equal(got, rbVal) {
		t.Fatalf("rollback new key mismatch: ok=%v err=%v", ok, err)
	}
	for k, want := range preUpgrade {
		got, ok, err := rwDB.Get([]byte(k))
		if err != nil || !ok || !bytes.Equal(got, want) {
			t.Fatalf("RW rollback pre-upgrade key %s mismatch: ok=%v err=%v", k, ok, err)
		}
	}
	if err := rwDB.Close(); err != nil {
		t.Fatalf("RW rollback Close: %v", err)
	}
}
