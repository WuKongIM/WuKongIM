package engine

import (
	"sync/atomic"

	"github.com/cockroachdb/pebble/v2/vfs"
)

const (
	testFastCacheSize    = 4 << 20
	testFastMemTableSize = 1 << 20
)

var testFastStorage atomic.Bool

// SetTestFastStorage toggles unit-test-only fast storage defaults (no fsync
// and small cache/memtable budgets) for subsequent Open calls. Production
// binaries and integration tests MUST leave this false.
func SetTestFastStorage(enabled bool) {
	testFastStorage.Store(enabled)
}

// TestFastStorageEnabled reports whether test-only fast storage mode is enabled.
func TestFastStorageEnabled() bool {
	return testFastStorage.Load()
}

// MemFS wraps an isolated in-memory filesystem for unit-test database instances.
type MemFS struct {
	fs vfs.FS
}

// NewMemFS returns a fresh isolated in-memory filesystem for unit tests.
func NewMemFS() *MemFS {
	return &MemFS{fs: vfs.NewMem()}
}

type noSyncFS struct {
	vfs.FS
}

func (f noSyncFS) Unwrap() vfs.FS { return f.FS }

func (f noSyncFS) Create(name string, category vfs.DiskWriteCategory) (vfs.File, error) {
	file, err := f.FS.Create(name, category)
	if err != nil {
		return nil, err
	}
	return noSyncFile{File: file}, nil
}

func (f noSyncFS) Open(name string, opts ...vfs.OpenOption) (vfs.File, error) {
	file, err := f.FS.Open(name, opts...)
	if err != nil {
		return nil, err
	}
	return noSyncFile{File: file}, nil
}

func (f noSyncFS) OpenReadWrite(name string, category vfs.DiskWriteCategory, opts ...vfs.OpenOption) (vfs.File, error) {
	file, err := f.FS.OpenReadWrite(name, category, opts...)
	if err != nil {
		return nil, err
	}
	return noSyncFile{File: file}, nil
}

func (f noSyncFS) OpenDir(name string) (vfs.File, error) {
	file, err := f.FS.OpenDir(name)
	if err != nil {
		return nil, err
	}
	return noSyncFile{File: file}, nil
}

func (f noSyncFS) ReuseForWrite(oldname, newname string, category vfs.DiskWriteCategory) (vfs.File, error) {
	file, err := f.FS.ReuseForWrite(oldname, newname, category)
	if err != nil {
		return nil, err
	}
	return noSyncFile{File: file}, nil
}

type noSyncFile struct {
	vfs.File
}

func (f noSyncFile) Sync() error                  { return nil }
func (f noSyncFile) SyncData() error              { return nil }
func (f noSyncFile) SyncTo(int64) (bool, error)   { return false, nil }
