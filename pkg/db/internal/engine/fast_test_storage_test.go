package engine

import (
	"path/filepath"
	"runtime"
	"testing"
)

func TestDefaultOptionsPreserveProductionSyncAndBudgets(t *testing.T) {
	if TestFastStorageEnabled() {
		t.Fatal("TestFastStorageEnabled() = true by default, want false")
	}
	opts := mustPebbleOptions(t, Options{})
	opts.EnsureDefaults()
	if opts.CacheSize != 320<<20 {
		t.Fatalf("CacheSize = %d, want %d", opts.CacheSize, 320<<20)
	}
	if opts.MemTableSize != 32<<20 {
		t.Fatalf("MemTableSize = %d, want %d", opts.MemTableSize, 32<<20)
	}
	wantBytesPerSync := 512 << 10
	if runtime.GOOS == "darwin" {
		wantBytesPerSync = darwinBytesPerSync
	}
	if opts.BytesPerSync != wantBytesPerSync {
		t.Fatalf("BytesPerSync = %d, want %d", opts.BytesPerSync, wantBytesPerSync)
	}

	db, err := Open(t.TempDir(), Options{})
	if err != nil {
		t.Fatalf("Open(): %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Fatalf("Close(): %v", err)
		}
	}()
	if db.TestNoSync() {
		t.Fatal("TestNoSync() = true for default Open, want false")
	}
}

func TestDisableSyncPersistsAndReopensOnDisk(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	db, err := Open(dir, Options{
		DisableSync:  true,
		CacheSize:    4 << 20,
		MemTableSize: 1 << 20,
	})
	if err != nil {
		t.Fatalf("Open(): %v", err)
	}
	if !db.TestNoSync() {
		t.Fatal("TestNoSync() = false, want true")
	}

	b := db.NewBatch()
	if err := b.Set([]byte("k1"), []byte("v1")); err != nil {
		t.Fatalf("Set(): %v", err)
	}
	if err := b.Commit(true); err != nil {
		t.Fatalf("Commit(): %v", err)
	}
	if err := b.Close(); err != nil {
		t.Fatalf("Batch.Close(): %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("Close(): %v", err)
	}

	ro, err := Open(dir, Options{ReadOnly: true, DisableSync: true})
	if err != nil {
		t.Fatalf("Open(ReadOnly): %v", err)
	}
	defer func() {
		if err := ro.Close(); err != nil {
			t.Fatalf("ReadOnly Close(): %v", err)
		}
	}()
	got, ok, err := ro.Get([]byte("k1"))
	if err != nil || !ok || string(got) != "v1" {
		t.Fatalf("Get(k1) = (%q, %v, %v), want (%q, true, nil)", got, ok, err, "v1")
	}
}

func TestMemFSReopensAndIsolatesInstances(t *testing.T) {
	fsA := NewMemFS()
	dbA, err := Open("/mem", Options{MemFS: fsA, CacheSize: 4 << 20, MemTableSize: 1 << 20})
	if err != nil {
		t.Fatalf("Open(fsA): %v", err)
	}
	if !dbA.TestNoSync() {
		t.Fatal("TestNoSync() = false for MemFS, want true")
	}
	b := dbA.NewBatch()
	if err := b.Set([]byte("alpha"), []byte("one")); err != nil {
		t.Fatalf("Set(): %v", err)
	}
	if err := b.Commit(true); err != nil {
		t.Fatalf("Commit(): %v", err)
	}
	_ = b.Close()
	if err := dbA.Close(); err != nil {
		t.Fatalf("Close(dbA): %v", err)
	}

	reopened, err := Open("/mem", Options{MemFS: fsA, CacheSize: 4 << 20, MemTableSize: 1 << 20})
	if err != nil {
		t.Fatalf("reopen(fsA): %v", err)
	}
	got, ok, err := reopened.Get([]byte("alpha"))
	if err != nil || !ok || string(got) != "one" {
		t.Fatalf("reopened.Get(alpha) = (%q, %v, %v), want (%q, true, nil)", got, ok, err, "one")
	}
	_ = reopened.Close()

	dbB, err := Open("/mem", Options{MemFS: NewMemFS(), CacheSize: 4 << 20, MemTableSize: 1 << 20})
	if err != nil {
		t.Fatalf("Open(fsB): %v", err)
	}
	defer func() { _ = dbB.Close() }()
	if _, ok, err := dbB.Get([]byte("alpha")); err != nil || ok {
		t.Fatalf("dbB.Get(alpha) = (%v, %v), want (false, nil)", ok, err)
	}
}

func TestFastStorageToggleScopesOpenAndRestoresDefaults(t *testing.T) {
	SetTestFastStorage(true)
	defer SetTestFastStorage(false)
	if !TestFastStorageEnabled() {
		t.Fatal("TestFastStorageEnabled() = false after SetTestFastStorage(true)")
	}

	dir := t.TempDir()
	db, err := Open(dir, Options{})
	if err != nil {
		t.Fatalf("Open() with fast storage: %v", err)
	}
	if !db.TestNoSync() {
		t.Fatal("TestNoSync() = false under SetTestFastStorage(true)")
	}
	b := db.NewBatch()
	if err := b.Set([]byte("t"), []byte("ok")); err != nil {
		t.Fatalf("Set(): %v", err)
	}
	if err := b.Commit(true); err != nil {
		t.Fatalf("Commit(): %v", err)
	}
	_ = b.Close()
	if err := db.Close(); err != nil {
		t.Fatalf("Close(): %v", err)
	}

	SetTestFastStorage(false)
	if TestFastStorageEnabled() {
		t.Fatal("TestFastStorageEnabled() = true after SetTestFastStorage(false)")
	}

	reopened, err := Open(dir, Options{})
	if err != nil {
		t.Fatalf("Open() after reset: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	if reopened.TestNoSync() {
		t.Fatal("TestNoSync() = true after SetTestFastStorage(false)")
	}
	got, ok, err := reopened.Get([]byte("t"))
	if err != nil || !ok || string(got) != "ok" {
		t.Fatalf("reopened.Get(t) = (%q, %v, %v), want (%q, true, nil)", got, ok, err, "ok")
	}
}
