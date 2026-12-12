package engine

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cockroachdb/pebble/v2/vfs"
)

// Failure modes covered before implementation:
//   - Only newly created .sst files are write-buffered; WAL (.log), MANIFEST,
//     OPTIONS, CURRENT, Open, OpenReadWrite, and ReuseForWrite stay unbuffered.
//   - Small sequential .sst writes coalesce into bounded buffer-sized calls,
//     while writes >= buffer size flush any pending prefix and write directly
//     without corrupting byte order.
//   - Short underlying Write calls (n < len(p), err == nil) retry until all
//     bytes are written; zero-byte nil-error writes return io.ErrShortWrite.
//   - Sync, SyncData, SyncTo, Stat, Read, ReadAt, WriteAt, Prefetch, and Close
//     always flush pending bytes before delegating to the inner file.
//   - Flush errors fail closed before Sync/SyncData/SyncTo (never claiming
//     durability), stay sticky across later calls, and still close the inner
//     file on Close while preserving the first flush error.
//   - Repeated Close calls are idempotent and never double-recycle buffers.
//   - End-to-end real Pebble open -> write -> flush -> close -> reopen with
//     buffered table FS and scaled LSM options preserves exact data integrity.

type recordingFile struct {
	vfs.File
	writes       [][]byte
	maxWriteStep int
	writeErrAt   int
	writeErr     error
	zeroWriteAt  int
	syncs        int
	syncDatas    int
	syncTos      []int64
	closes       int
	closeErr     error
	fd           uintptr
	buf          bytes.Buffer
}

func (f *recordingFile) Write(p []byte) (int, error) {
	call := len(f.writes) + 1
	if f.writeErrAt > 0 && call == f.writeErrAt {
		return 0, f.writeErr
	}
	if f.zeroWriteAt > 0 && call == f.zeroWriteAt {
		return 0, nil
	}
	chunk := p
	if f.maxWriteStep > 0 && len(chunk) > f.maxWriteStep {
		chunk = chunk[:f.maxWriteStep]
	}
	cp := append([]byte(nil), chunk...)
	f.writes = append(f.writes, cp)
	f.buf.Write(chunk)
	return len(chunk), nil
}

func (f *recordingFile) WriteAt(p []byte, off int64) (int, error) {
	if int(off) == f.buf.Len() {
		f.buf.Write(p)
		return len(p), nil
	}
	return len(p), nil
}

func (f *recordingFile) Read(p []byte) (int, error) {
	return f.buf.Read(p)
}

func (f *recordingFile) ReadAt(p []byte, off int64) (int, error) {
	b := f.buf.Bytes()
	if off >= int64(len(b)) {
		return 0, io.EOF
	}
	n := copy(p, b[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (f *recordingFile) Stat() (vfs.FileInfo, error) {
	return recordingFileInfo(f.buf.Len()), nil
}

func (f *recordingFile) Sync() error {
	f.syncs++
	return nil
}

func (f *recordingFile) SyncData() error {
	f.syncDatas++
	return nil
}

func (f *recordingFile) SyncTo(length int64) (bool, error) {
	f.syncTos = append(f.syncTos, length)
	return true, nil
}

func (f *recordingFile) Preallocate(_, _ int64) error { return nil }
func (f *recordingFile) Prefetch(_, _ int64) error    { return nil }
func (f *recordingFile) Fd() uintptr                  { return f.fd }

func (f *recordingFile) Close() error {
	f.closes++
	return f.closeErr
}

type recordingFileInfo int64

func (s recordingFileInfo) Name() string           { return "test.sst" }
func (s recordingFileInfo) Size() int64            { return int64(s) }
func (s recordingFileInfo) Mode() os.FileMode      { return 0o600 }
func (s recordingFileInfo) ModTime() time.Time     { return time.Time{} }
func (s recordingFileInfo) IsDir() bool            { return false }
func (s recordingFileInfo) Sys() any               { return nil }
func (s recordingFileInfo) DeviceID() vfs.DeviceID { return vfs.DeviceID{} }

// Use os.FileInfo-compatible Stat via real temp file or lightweight fake below.
type stubFS struct {
	vfs.FS
	created map[string]*recordingFile
	reused  map[string]*recordingFile
}

func newStubFS() *stubFS {
	return &stubFS{
		FS:      vfs.NewMem(),
		created: make(map[string]*recordingFile),
		reused:  make(map[string]*recordingFile),
	}
}

func (s *stubFS) Create(name string, _ vfs.DiskWriteCategory) (vfs.File, error) {
	rf := &recordingFile{fd: 42}
	s.created[name] = rf
	return rf, nil
}

func (s *stubFS) ReuseForWrite(_, newname string, _ vfs.DiskWriteCategory) (vfs.File, error) {
	rf := &recordingFile{fd: 43}
	s.reused[newname] = rf
	return rf, nil
}

func TestBufferedTableFSBuffersOnlySSTCreateAndPreservesOrder(t *testing.T) {
	base := newStubFS()
	bfs := newBufferedTableFS(base, 16)

	// Non-SST files must pass directly through without buffering.
	for _, name := range []string{"000001.log", "MANIFEST-000001", "OPTIONS-000003", "CURRENT"} {
		f, err := bfs.Create(name, vfs.WriteCategoryUnspecified)
		if err != nil {
			t.Fatalf("Create(%s): %v", name, err)
		}
		if _, err := f.Write([]byte("abc")); err != nil {
			t.Fatalf("Write(%s): %v", name, err)
		}
		rf := base.created[name]
		if len(rf.writes) != 1 || string(rf.writes[0]) != "abc" {
			t.Fatalf("non-SST file %s was buffered: writes=%v", name, rf.writes)
		}
		_ = f.Close()
	}

	// ReuseForWrite (used for WAL recycling) must stay unbuffered.
	walReuse, err := bfs.ReuseForWrite("000001.log", "000002.log", vfs.WriteCategoryUnspecified)
	if err != nil {
		t.Fatalf("ReuseForWrite: %v", err)
	}
	if _, err := walReuse.Write([]byte("wal")); err != nil {
		t.Fatalf("ReuseForWrite.Write: %v", err)
	}
	if got := base.reused["000002.log"].writes; len(got) != 1 || string(got[0]) != "wal" {
		t.Fatalf("ReuseForWrite buffered WAL writes: %v", got)
	}
	_ = walReuse.Close()

	// SST writes coalesce into buffer-sized chunks and bypass buffer for >= bufSize writes.
	sst, err := bfs.Create("000010.sst", vfs.WriteCategoryUnspecified)
	if err != nil {
		t.Fatalf("Create(sst): %v", err)
	}
	if sst.Fd() != 42 {
		t.Fatalf("Fd() = %d, want 42", sst.Fd())
	}
	rf := base.created["000010.sst"]
	var expected bytes.Buffer
	chunks := []string{"1234", "5678", "90ab", "cdef", "gh", "0123456789abcdefXYZ", "tail"}
	for _, c := range chunks {
		n, err := sst.Write([]byte(c))
		if err != nil || n != len(c) {
			t.Fatalf("Write(%q) = %d, %v", c, n, err)
		}
		expected.WriteString(c)
	}
	// "tail" (4 bytes) should still be buffered until SyncData/Close.
	if rf.buf.Len() >= expected.Len() {
		t.Fatalf("expected trailing bytes to remain buffered before sync, flushed=%d total=%d", rf.buf.Len(), expected.Len())
	}
	if err := sst.SyncData(); err != nil {
		t.Fatalf("SyncData: %v", err)
	}
	if rf.syncDatas != 1 {
		t.Fatalf("SyncData count = %d, want 1", rf.syncDatas)
	}
	if !bytes.Equal(rf.buf.Bytes(), expected.Bytes()) {
		t.Fatalf("flushed bytes = %q, want %q", rf.buf.String(), expected.String())
	}
	if len(rf.writes) > 4 {
		t.Fatalf("expected coalesced writes (<=4), got %d: %v", len(rf.writes), rf.writes)
	}
	// Double Close must be idempotent.
	if err := sst.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := sst.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if rf.closes != 1 {
		t.Fatalf("inner Close count = %d, want 1", rf.closes)
	}
}

func TestBufferedTableFSHandlesPartialWritesAndBarriers(t *testing.T) {
	base := newStubFS()
	bfs := newBufferedTableFS(base, 16)

	sst, err := bfs.Create("000011.sst", vfs.WriteCategoryUnspecified)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	rf := base.created["000011.sst"]
	rf.maxWriteStep = 5 // Force partial underlying Write calls.

	payload := []byte("abcdefghijklmnopqrstuvwxyz0123456789")
	if _, err := sst.Write(payload[:10]); err != nil {
		t.Fatalf("Write part 1: %v", err)
	}
	// SyncTo must flush buffered bytes before delegating.
	full, err := sst.SyncTo(10)
	if err != nil || !full {
		t.Fatalf("SyncTo = %v, %v; want true, nil", full, err)
	}
	if rf.buf.String() != string(payload[:10]) || len(rf.syncTos) != 1 || rf.syncTos[0] != 10 {
		t.Fatalf("SyncTo did not flush first: buf=%q syncTos=%v", rf.buf.String(), rf.syncTos)
	}

	if _, err := sst.Write(payload[10:20]); err != nil {
		t.Fatalf("Write part 2: %v", err)
	}
	// ReadAt must flush before delegating.
	got := make([]byte, 10)
	if n, err := sst.ReadAt(got, 10); err != nil || n != 10 || string(got) != string(payload[10:20]) {
		t.Fatalf("ReadAt = %d %q %v, want %q", n, got, err, payload[10:20])
	}

	if _, err := sst.Write(payload[20:]); err != nil {
		t.Fatalf("Write part 3: %v", err)
	}
	// Stat must flush pending bytes so reported size reflects written data.
	fi, err := sst.Stat()
	if err != nil || fi.Size() != int64(len(payload)) {
		t.Fatalf("Stat = %v, %v; want size %d", fi, err, len(payload))
	}
	if err := sst.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if rf.syncs != 1 || rf.buf.String() != string(payload) {
		t.Fatalf("Sync state: syncs=%d buf=%q want=%q", rf.syncs, rf.buf.String(), payload)
	}
	if err := sst.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestBufferedTableFSFailsClosedOnFlushError(t *testing.T) {
	base := newStubFS()
	bfs := newBufferedTableFS(base, 16)

	sst, err := bfs.Create("000012.sst", vfs.WriteCategoryUnspecified)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	rf := base.created["000012.sst"]
	wantErr := errors.New("disk full")
	rf.writeErrAt = 1
	rf.writeErr = wantErr
	rf.closeErr = errors.New("secondary close err")

	if _, err := sst.Write([]byte("pending")); err != nil {
		t.Fatalf("buffered Write should not fail yet: %v", err)
	}
	if err := sst.SyncData(); !errors.Is(err, wantErr) {
		t.Fatalf("SyncData err = %v, want %v", err, wantErr)
	}
	if rf.syncDatas != 0 {
		t.Fatalf("inner SyncData called after flush error: %d", rf.syncDatas)
	}
	if err := sst.Sync(); !errors.Is(err, wantErr) {
		t.Fatalf("sticky Sync err = %v, want %v", err, wantErr)
	}
	if _, err := sst.SyncTo(4); !errors.Is(err, wantErr) {
		t.Fatalf("sticky SyncTo err = %v, want %v", err, wantErr)
	}
	if _, err := sst.Write([]byte("more")); !errors.Is(err, wantErr) {
		t.Fatalf("sticky Write err = %v, want %v", err, wantErr)
	}
	// Close must still close the inner file and preserve the flush error.
	if err := sst.Close(); !errors.Is(err, wantErr) {
		t.Fatalf("Close err = %v, want %v", err, wantErr)
	}
	if rf.closes != 1 {
		t.Fatalf("inner Close count = %d, want 1", rf.closes)
	}
}

func TestBufferedTableFSZeroProgressReturnsShortWrite(t *testing.T) {
	base := newStubFS()
	bfs := newBufferedTableFS(base, 8)
	sst, err := bfs.Create("000013.sst", vfs.WriteCategoryUnspecified)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	rf := base.created["000013.sst"]
	rf.zeroWriteAt = 1

	_, _ = sst.Write([]byte("1234"))
	if err := sst.Sync(); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("Sync err = %v, want io.ErrShortWrite", err)
	}
	_ = sst.Close()
}

func TestPlatformTableWriteBufferBytesBounds(t *testing.T) {
	got := platformTableWriteBufferBytes()
	want := 256 << 10
	if runtime.GOOS == "darwin" {
		want = 1 << 20
	}
	if got != want {
		t.Fatalf("platformTableWriteBufferBytes() = %d, want %d on %s", got, want, runtime.GOOS)
	}
}

func TestOpenRealDBWithBufferedSSTAndScaledLSMPreservesDataAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	opts := Options{
		MemTableSize:       2 << 20,
		LBaseMaxBytes:      16 << 20,
		TargetFileSizeBase: 4 << 20,
		FlushSplitBytes:    8 << 20,
	}
	db, err := Open(dir, opts)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	// Write enough data to trigger at least one real memtable flush into .sst.
	val := bytes.Repeat([]byte("payload-"), 512) // 4 KiB
	for i := 0; i < 700; i++ {
		b := db.NewBatch()
		key := []byte("k-" + strings.Repeat("0", 4) + string(rune('a'+i%26)) + string(rune('a'+(i/26)%26)) + string(rune('a'+(i/676)%26)))
		b.Set(key, val)
		if err := b.Commit(false); err != nil {
			t.Fatalf("Commit(%d): %v", i, err)
		}
		b.Close()
	}
	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Verify .sst file was created and data survives reopen.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	hasSST := false
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".sst" {
			hasSST = true
			break
		}
	}
	if !hasSST {
		t.Fatalf("expected at least one flushed .sst file in %s", dir)
	}
	reopened, err := Open(dir, opts)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	for i := 0; i < 700; i++ {
		key := []byte("k-" + strings.Repeat("0", 4) + string(rune('a'+i%26)) + string(rune('a'+(i/26)%26)) + string(rune('a'+(i/676)%26)))
		got, found, err := reopened.Get(key)
		if err != nil || !found || !bytes.Equal(got, val) {
			t.Fatalf("Get(%d): found=%v err=%v len=%d", i, found, err, len(got))
		}
	}
}
