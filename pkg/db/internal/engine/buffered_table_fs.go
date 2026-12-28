package engine

import (
	"io"
	"runtime"
	"strings"
	"sync"

	"github.com/cockroachdb/pebble/v2/vfs"
)

const (
	// Pebble's objstorageprovider wraps newly created SSTables in a default
	// 4 KiB bufio.Writer. On Darwin APFS (and under concurrent synced WAL
	// commits), each small write() syscall stalls on filesystem metadata/barrier
	// contention regardless of payload size. Coalescing sequential .sst writes
	// into 1 MiB chunks on Darwin (1/16th of darwinBytesPerSync) and 256 KiB
	// chunks elsewhere (below Linux's 512 KiB BytesPerSync) eliminates >98% of
	// SSTable write syscalls while keeping WAL and MANIFEST writes unbuffered.
	darwinTableWriteBufferBytes  = 1 << 20
	defaultTableWriteBufferBytes = 256 << 10
	// maxBufferedTableFreeBufs bounds the GC-surviving write-buffer freelist
	// per bufferedTableFS instance (at most 8 MiB on Darwin, 2 MiB elsewhere).
	maxBufferedTableFreeBufs = 8
)

func platformTableWriteBufferBytes() int {
	if runtime.GOOS == "darwin" {
		return darwinTableWriteBufferBytes
	}
	return defaultTableWriteBufferBytes
}

// bufferedTableFS wraps a vfs.FS to coalesce sequential writes to newly created
// immutable .sst and .blob files. WAL (.log), MANIFEST, OPTIONS, CURRENT, lock
// files, directories, reads, and reused files pass straight through without buffering.
type bufferedTableFS struct {
	vfs.FS
	bufSize int
	// bufPoolMu guards the bounded GC-surviving write-buffer freelist; drained on Close().
	bufPoolMu     sync.Mutex
	bufPoolClosed bool
	bufFree       []*[]byte
}

var _ vfs.FS = (*bufferedTableFS)(nil)

func newBufferedTableFS(base vfs.FS, bufSize int) vfs.FS {
	if base == nil || bufSize <= 0 {
		return base
	}
	return &bufferedTableFS{FS: base, bufSize: bufSize}
}

// Close drains all pooled SSTable write buffers and prevents later file closes
// from repopulating the freelist.
func (fs *bufferedTableFS) Close() {
	if fs == nil {
		return
	}
	fs.bufPoolMu.Lock()
	fs.bufPoolClosed = true
	clear(fs.bufFree)
	fs.bufFree = nil
	fs.bufPoolMu.Unlock()
}

func (fs *bufferedTableFS) acquireBuf() *[]byte {
	if fs == nil {
		buf := make([]byte, platformTableWriteBufferBytes())
		return &buf
	}
	fs.bufPoolMu.Lock()
	if n := len(fs.bufFree); n > 0 {
		p := fs.bufFree[n-1]
		fs.bufFree[n-1] = nil
		fs.bufFree = fs.bufFree[:n-1]
		fs.bufPoolMu.Unlock()
		return p
	}
	fs.bufPoolMu.Unlock()
	buf := make([]byte, fs.bufSize)
	return &buf
}

func (fs *bufferedTableFS) releaseBuf(p *[]byte) {
	if fs == nil || p == nil || len(*p) != fs.bufSize {
		return
	}
	fs.bufPoolMu.Lock()
	if !fs.bufPoolClosed && len(fs.bufFree) < maxBufferedTableFreeBufs {
		fs.bufFree = append(fs.bufFree, p)
	}
	fs.bufPoolMu.Unlock()
}

func (fs *bufferedTableFS) Create(name string, category vfs.DiskWriteCategory) (vfs.File, error) {
	file, err := fs.FS.Create(name, category)
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(name, ".sst") && !strings.HasSuffix(name, ".blob") {
		return file, nil
	}
	return newBufferedTableFile(fs, file, fs.bufSize), nil
}

// bufferedTableFile coalesces sequential Write calls on a single-writer .sst
// file handle and flushes before any sync, read, stat, or close barrier.
type bufferedTableFile struct {
	owner     *bufferedTableFS
	inner     vfs.File
	pooledBuf *[]byte
	buf       []byte
	n         int
	stickyErr error
	closed    bool
}

var _ vfs.File = (*bufferedTableFile)(nil)

func newBufferedTableFile(owner *bufferedTableFS, inner vfs.File, bufSize int) *bufferedTableFile {
	var pooled *[]byte
	var buf []byte
	if owner != nil {
		pooled = owner.acquireBuf()
		buf = *pooled
	} else {
		buf = make([]byte, bufSize)
	}
	return &bufferedTableFile{
		owner:     owner,
		inner:     inner,
		pooledBuf: pooled,
		buf:       buf,
	}
}

func writeAll(w io.Writer, p []byte) error {
	for len(p) > 0 {
		n, err := w.Write(p)
		if err != nil {
			return err
		}
		if n <= 0 {
			return io.ErrShortWrite
		}
		p = p[n:]
	}
	return nil
}

func (f *bufferedTableFile) flushLocked() error {
	if f.stickyErr != nil {
		return f.stickyErr
	}
	if f.n == 0 {
		return nil
	}
	err := writeAll(f.inner, f.buf[:f.n])
	f.n = 0
	if err != nil {
		f.stickyErr = err
		return err
	}
	return nil
}

func (f *bufferedTableFile) Write(p []byte) (int, error) {
	if f.stickyErr != nil {
		return 0, f.stickyErr
	}
	total := len(p)
	for len(p) > 0 {
		if f.n == 0 && len(p) >= len(f.buf) {
			if err := writeAll(f.inner, p); err != nil {
				f.stickyErr = err
				return 0, err
			}
			return total, nil
		}
		copied := copy(f.buf[f.n:], p)
		f.n += copied
		p = p[copied:]
		if f.n == len(f.buf) {
			if err := f.flushLocked(); err != nil {
				return 0, err
			}
		}
	}
	return total, nil
}

func (f *bufferedTableFile) WriteAt(p []byte, off int64) (int, error) {
	if err := f.flushLocked(); err != nil {
		return 0, err
	}
	return f.inner.WriteAt(p, off)
}

func (f *bufferedTableFile) Read(p []byte) (int, error) {
	if err := f.flushLocked(); err != nil {
		return 0, err
	}
	return f.inner.Read(p)
}

func (f *bufferedTableFile) ReadAt(p []byte, off int64) (int, error) {
	if err := f.flushLocked(); err != nil {
		return 0, err
	}
	return f.inner.ReadAt(p, off)
}

func (f *bufferedTableFile) Stat() (vfs.FileInfo, error) {
	if err := f.flushLocked(); err != nil {
		return nil, err
	}
	return f.inner.Stat()
}

func (f *bufferedTableFile) Sync() error {
	if err := f.flushLocked(); err != nil {
		return err
	}
	return f.inner.Sync()
}

func (f *bufferedTableFile) SyncData() error {
	if err := f.flushLocked(); err != nil {
		return err
	}
	return f.inner.SyncData()
}

func (f *bufferedTableFile) SyncTo(length int64) (bool, error) {
	if err := f.flushLocked(); err != nil {
		return false, err
	}
	return f.inner.SyncTo(length)
}

func (f *bufferedTableFile) Preallocate(offset, length int64) error {
	return f.inner.Preallocate(offset, length)
}

func (f *bufferedTableFile) Prefetch(offset, length int64) error {
	if err := f.flushLocked(); err != nil {
		return err
	}
	return f.inner.Prefetch(offset, length)
}

func (f *bufferedTableFile) Fd() uintptr {
	return f.inner.Fd()
}

func (f *bufferedTableFile) Close() error {
	if f.closed {
		return f.stickyErr
	}
	f.closed = true
	flushErr := f.flushLocked()
	closeErr := f.inner.Close()
	if f.pooledBuf != nil {
		f.owner.releaseBuf(f.pooledBuf)
		f.pooledBuf = nil
	}
	f.owner = nil
	f.buf = nil
	if flushErr != nil {
		return flushErr
	}
	return closeErr
}
