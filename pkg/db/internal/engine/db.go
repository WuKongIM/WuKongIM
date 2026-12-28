package engine

import (
	"errors"
	"io"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/wklog"
	"github.com/cockroachdb/pebble/v2"
	"github.com/cockroachdb/pebble/v2/bloom"
	"github.com/cockroachdb/pebble/v2/sstable"
	"github.com/cockroachdb/pebble/v2/vfs"
)

const (
	defaultCacheSize                = 128 << 20
	defaultMemTableSize             = 32 << 20
	memTableStopWritesThreshold     = 4
	defaultL0CompactionConcurrency  = 6
	defaultCompactionConcurrencyMax = 4
	compactionDebtMemTableCount     = 4
	defaultDiskSlowThreshold        = 5 * time.Second
	maxTargetFileSize               = 128 << 20
	// Darwin implements Pebble's range SyncTo as a full-file fsync. A wider
	// interval avoids turning large SSTable compactions into hundreds of full
	// syncs while retaining bounded dirty-data smoothing.
	darwinBytesPerSync = 16 << 20
)

// ValueSeparationOptions configures Pebble v2 value separation into external
// immutable blob files so large message payloads do not rewrite across LSM
// compactions. Zero-value leaves value separation disabled.
type ValueSeparationOptions struct {
	// Enabled activates Pebble FormatValueSeparation and external blob files.
	Enabled bool
	// MinimumSize sets the minimum value byte length separated into blob files.
	MinimumSize int
	// MaxBlobReferenceDepth bounds distinct overlapping blob files referenced
	// by one output SSTable before compaction rewrites values for locality.
	MaxBlobReferenceDepth int
	// RewriteMinimumAge bounds the minimum blob file age eligible for GC rewrite.
	RewriteMinimumAge time.Duration
	// TargetGarbageRatio sets the unreferenced-value fraction that triggers
	// background blob rewrite compaction (0..1; 1 disables rewrite).
	TargetGarbageRatio float64
}

// Options controls Pebble engine tuning.
type Options struct {
	// CacheSize is the read-cache headroom target. Pebble also charges writable
	// and recycled memtables against this cache, so its combined capacity adds
	// six MemTableSize allowances. This is not a process memory limit or a
	// guaranteed read-cache floor with pinned old memtables, large flushable
	// batches, or read-only WAL replay. Values <= 0 use 128 MiB.
	CacheSize int64
	// MemTableSize configures Pebble memtable bytes.
	MemTableSize int64
	// CompactionDebtConcurrencyBytes configures the compaction-debt bytes that
	// permit each additional compaction. Values <= 0 derive four memtables.
	CompactionDebtConcurrencyBytes int64
	// LBaseMaxBytes configures Pebble's maximum base-level bytes. Values <= 0
	// keep Pebble's default (64 MiB).
	LBaseMaxBytes int64
	// TargetFileSizeBase configures Pebble's L0 target SSTable size; higher
	// levels double up to 128 MiB. Values <= 0 keep Pebble's default (2 MiB).
	TargetFileSizeBase int64
	// FlushSplitBytes configures Pebble's L0 flush-split target interval.
	// Values <= 0 keep Pebble's default.
	FlushSplitBytes int64
	// BlockSize configures Pebble's target uncompressed SSTable data block size
	// across all levels. Values <= 0 keep Pebble's default (4 KiB).
	BlockSize int
	// IndexBlockSize configures Pebble's target uncompressed SSTable index block
	// size across all levels. Values <= 0 keep Pebble's default (matching BlockSize).
	IndexBlockSize int
	// ReadOnly opens the engine without allowing writes or background compactions.
	ReadOnly bool
	// Logger receives structured Pebble diagnostics; routine recovery details are debug-only.
	Logger wklog.Logger
	// DiskSlowThreshold reports disk operations slower than this duration into
	// DiskSlow metrics. Zero keeps Pebble's built-in 5s health-check threshold.
	DiskSlowThreshold time.Duration
	// WALMinSyncInterval configures Pebble's post-sync minimum interval between
	// consecutive WAL fsyncs on durable writable engines. Idle writes incur zero
	// delay; arrivals within this window after a completed fsync continue
	// flushing WAL data blocks immediately and coalesce into the next fsync.
	WALMinSyncInterval time.Duration
	// ValueSeparation separates large values into external immutable blob files
	// on Pebble FormatValueSeparation to cut LSM compaction write amplification.
	ValueSeparation ValueSeparationOptions
	// DisableSync disables durable filesystem syncs. Intended strictly for unit
	// tests; never enable in production or durability integration tests.
	DisableSync bool
	// MemFS backs this engine with an isolated in-memory filesystem. Intended
	// strictly for unit tests.
	MemFS *MemFS
}

// DB wraps a Pebble database without exposing Pebble types to domain packages.
type DB struct {
	pdb *pebble.DB
	// disableSync skips synchronous WAL fsyncs and coordinator timers in unit tests.
	disableSync bool
	// walMinSyncInterval retains the effective post-sync WAL fsync hold interval
	// configured on durable writable engines (zero when disabled or no-sync).
	walMinSyncInterval time.Duration
	// sealMu serializes sequence-certified writes only when recovery sealing is enabled.
	sealMu sync.Mutex
	seal   *recoverySeal
	// stalls aggregates Pebble write stalls for MetricsSnapshot.
	stalls *stallRecorder
	// disk aggregates Pebble slow-disk reports for MetricsSnapshot.
	disk *diskSlowRecorder
	// syncEpoch advances on every synced commit to fence walFsyncCache reuse.
	syncEpoch atomic.Uint64
	// writeActive counts physical Batch.Commit executions currently in flight.
	writeActive atomic.Int64
	// writeEpoch advances before and after every physical Batch.Commit so
	// quiescent multi-key readers can verify no write overlapped their read.
	writeEpoch atomic.Uint64
	// untrackedWriteGen advances before and after every Batch.Commit whose
	// caller did not call MarkTracked(), fencing domain-level read caches and
	// slot witnesses against direct/raw engine writes (fail-closed by default).
	untrackedWriteGen atomic.Uint64
	// walFsyncCache avoids allocating Prometheus histogram bucket DTOs when
	// MetricsSnapshot polls an idle or unchanged database shard.
	walFsyncCache walFsyncSnapshotCache
	// diskHealth stops the owned health-check FS when a custom threshold is set.
	diskHealth io.Closer
	// bufferedFS drains pooled SSTable write buffers on Close.
	bufferedFS *bufferedTableFS
}

// Open opens a Pebble-backed engine at path.
func Open(path string, opts Options) (*DB, error) {
	if path == "" {
		return nil, dberrors.ErrInvalidArgument
	}
	if testFastStorage.Load() && opts.MemFS == nil && opts.DiskSlowThreshold == 0 {
		opts.DisableSync = true
		if opts.CacheSize <= 0 || opts.CacheSize > testFastCacheSize {
			opts.CacheSize = testFastCacheSize
		}
		if opts.MemTableSize <= 0 || opts.MemTableSize > testFastMemTableSize {
			opts.MemTableSize = testFastMemTableSize
		}
	}
	stalls := newStallRecorder(time.Now)
	disk := newDiskSlowRecorder()
	popts, err := pebbleOptions(opts, stalls)
	if err != nil {
		return nil, err
	}
	popts.EventListener.DiskSlow = disk.observe
	var diskHealth io.Closer
	var bufferedFS *bufferedTableFS
	disableSync := opts.DisableSync || opts.MemFS != nil
	switch {
	case opts.MemFS != nil:
		popts.FS = opts.MemFS.fs
	case opts.DisableSync:
		popts.FS = noSyncFS{FS: vfs.Default}
	default:
		threshold := opts.DiskSlowThreshold
		if threshold <= 0 {
			threshold = defaultDiskSlowThreshold
		}
		// Keep one explicit disk health wrapper so Pebble's default 5s health
		// checks and slow-disk metrics remain active while writable .sst output
		// coalesces above it without inflating per-4KiB health-check overhead.
		healthFS, healthCloser := vfs.WithDiskHealthChecks(vfs.Default, threshold, nil, disk.observe)
		diskHealth = healthCloser
		if opts.ReadOnly {
			popts.FS = healthFS
		} else {
			fs := newBufferedTableFS(healthFS, platformTableWriteBufferBytes())
			bufferedFS, _ = fs.(*bufferedTableFS)
			popts.FS = fs
		}
	}
	pdb, err := pebble.Open(path, popts)
	if err != nil {
		if bufferedFS != nil {
			bufferedFS.Close()
		}
		if diskHealth != nil {
			_ = diskHealth.Close()
		}
		return nil, err
	}
	var walMinSyncInterval time.Duration
	if !disableSync && !opts.ReadOnly && opts.WALMinSyncInterval > 0 {
		walMinSyncInterval = opts.WALMinSyncInterval
	}
	return &DB{
		pdb:                pdb,
		disableSync:        disableSync,
		walMinSyncInterval: walMinSyncInterval,
		stalls:             stalls,
		disk:               disk,
		diskHealth:         diskHealth,
		bufferedFS:         bufferedFS,
	}, nil
}

// TestNoSync reports whether this engine instance skips durable filesystem syncs.
func (e *DB) TestNoSync() bool {
	return e != nil && e.disableSync
}

// WALMinSyncInterval reports the effective post-sync minimum interval between
// consecutive WAL fsyncs on durable writable engines, or zero when disabled.
func (e *DB) WALMinSyncInterval() time.Duration {
	if e == nil {
		return 0
	}
	return e.walMinSyncInterval
}

// Close closes the underlying engine.
func (e *DB) Close() error {
	if e == nil || e.pdb == nil {
		return nil
	}
	pdb := e.pdb
	e.pdb = nil
	err := pdb.Close()
	if e.bufferedFS != nil {
		e.bufferedFS.Close()
		e.bufferedFS = nil
	}
	if e.diskHealth != nil {
		err = errors.Join(err, e.diskHealth.Close())
		e.diskHealth = nil
	}
	return err
}

// IsClosed reports whether this handle can still serve storage reads. Like the
// other engine methods, its caller owns the surrounding lifecycle fence.
func (e *DB) IsClosed() bool {
	return e == nil || e.pdb == nil
}

// QuiescentWriteEpoch returns the current physical write epoch when no
// Batch.Commit is currently executing. Two matching quiescent samples prove
// no physical write overlapped the interval between them.
func (e *DB) QuiescentWriteEpoch() (uint64, bool) {
	if e == nil || e.pdb == nil {
		return 0, false
	}
	if e.writeActive.Load() != 0 {
		return 0, false
	}
	epoch := e.writeEpoch.Load()
	if e.writeActive.Load() != 0 {
		return 0, false
	}
	return epoch, true
}

// UntrackedWriteGen returns the monotonic generation advanced before and after
// every physical Batch.Commit that did not call MarkTracked().
func (e *DB) UntrackedWriteGen() uint64 {
	if e == nil {
		return 0
	}
	return e.untrackedWriteGen.Load()
}

// Get returns a copied value for key.
func (e *DB) Get(key []byte) ([]byte, bool, error) {
	if e == nil || e.pdb == nil {
		return nil, false, dberrors.ErrClosed
	}
	value, closer, err := e.pdb.Get(key)
	if err != nil {
		if errors.Is(err, pebble.ErrNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	defer closer.Close()
	return append([]byte(nil), value...), true, nil
}

// GetInto reads key into dst[:0], growing dst only when its capacity is
// smaller than the stored value, and releases Pebble's closer before returning.
func (e *DB) GetInto(key, dst []byte) ([]byte, bool, error) {
	if e == nil || e.pdb == nil {
		return dst[:0], false, dberrors.ErrClosed
	}
	value, closer, err := e.pdb.Get(key)
	if err != nil {
		if errors.Is(err, pebble.ErrNotFound) {
			return dst[:0], false, nil
		}
		return dst[:0], false, err
	}
	out := append(dst[:0], value...)
	if err := closer.Close(); err != nil {
		return dst[:0], false, err
	}
	return out, true, nil
}

// View passes Pebble's borrowed value slice to fn while its closer is pinned.
// Callers must copy any bytes retained after fn returns.
func (e *DB) View(key []byte, fn func(value []byte) error) (bool, error) {
	if e == nil || e.pdb == nil {
		return false, dberrors.ErrClosed
	}
	value, closer, err := e.pdb.Get(key)
	if err != nil {
		if errors.Is(err, pebble.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	fnErr := fn(value)
	closeErr := closer.Close()
	if fnErr != nil {
		return true, fnErr
	}
	return true, closeErr
}

// ViewKeyValue passes key and Pebble's borrowed value slice to fn while its
// closer is pinned, letting callers pass top-level validators without capturing
// key in a closure.
func (e *DB) ViewKeyValue(key []byte, fn func(key, value []byte) error) (bool, error) {
	if e == nil || e.pdb == nil {
		return false, dberrors.ErrClosed
	}
	value, closer, err := e.pdb.Get(key)
	if err != nil {
		if errors.Is(err, pebble.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	fnErr := fn(key, value)
	closeErr := closer.Close()
	if fnErr != nil {
		return true, fnErr
	}
	return true, closeErr
}

// Exists reports whether key is present without copying its value bytes.
func (e *DB) Exists(key []byte) (bool, error) {
	if e == nil || e.pdb == nil {
		return false, dberrors.ErrClosed
	}
	_, closer, err := e.pdb.Get(key)
	if err != nil {
		if errors.Is(err, pebble.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	return true, closer.Close()
}

// ViewLastKey invokes fn with the largest key in [start, end) without cloning
// caller-pinned bounds or returning a long-lived iterator wrapper.
// Callers must not mutate start/end during the call or retain key after fn returns.
func (e *DB) ViewLastKey(start, end []byte, fn func(key []byte) error) (bool, error) {
	if e == nil || e.pdb == nil {
		return false, dberrors.ErrClosed
	}
	opts := pebble.IterOptions{LowerBound: start, UpperBound: end}
	iter, err := e.pdb.NewIter(&opts)
	if err != nil {
		return false, err
	}
	if !iter.Last() {
		iterErr := iter.Error()
		closeErr := iter.Close()
		if iterErr != nil {
			return false, iterErr
		}
		return false, closeErr
	}
	fnErr := fn(iter.Key())
	closeErr := iter.Close()
	if fnErr != nil {
		return true, fnErr
	}
	return true, closeErr
}

// AcquireViewIter opens an iterator over caller-pinned bounds [start, end)
// using a pooled *Iter wrapper without requiring a closure callback. Callers
// must keep start/end immutable until ReleaseViewIter(iter) returns.
func (e *DB) AcquireViewIter(start, end []byte) (*Iter, error) {
	if e == nil || e.pdb == nil {
		return nil, dberrors.ErrClosed
	}
	opts := pebble.IterOptions{LowerBound: start, UpperBound: end}
	iter, err := e.pdb.NewIter(&opts)
	if err != nil {
		return nil, err
	}
	return acquireViewIter(iter), nil
}

// ViewIter opens an iterator over caller-pinned bounds [start, end) without
// cloning bound slices or allocating heap IterOptions, closing it before return.
// Callers must not mutate start/end or retain the iterator after fn returns.
func (e *DB) ViewIter(start, end []byte, fn func(*Iter) error) error {
	if e == nil || e.pdb == nil {
		return dberrors.ErrClosed
	}
	opts := pebble.IterOptions{LowerBound: start, UpperBound: end}
	iter, err := e.pdb.NewIter(&opts)
	if err != nil {
		return err
	}
	return runViewIter(iter, fn)
}

// NewBatch creates a write batch. The caller must close it.
func (e *DB) NewBatch() *Batch {
	if e == nil || e.pdb == nil {
		return &Batch{}
	}
	return &Batch{batch: e.pdb.NewBatch(), db: e}
}

// NewBatchWithSize reserves a bounded encoded write buffer, avoiding repeated
// growth while installing large snapshots. Size is an allocation hint only.
func (e *DB) NewBatchWithSize(size int) *Batch {
	if e == nil || e.pdb == nil {
		return &Batch{}
	}
	if size <= 0 {
		return e.NewBatch()
	}
	return &Batch{batch: e.pdb.NewBatchWithSize(size), db: e}
}

// NewIter creates an iterator over span.
func (e *DB) NewIter(span Span, opts IterOptions) (*Iter, error) {
	if e == nil || e.pdb == nil {
		return nil, dberrors.ErrClosed
	}
	iterOpts := pebbleIterOptions(span, opts)
	iter, err := e.pdb.NewIter(&iterOpts)
	if err != nil {
		return nil, err
	}
	return &Iter{iter: iter}, nil
}

func pebbleIterOptions(span Span, _ IterOptions) pebble.IterOptions {
	var options pebble.IterOptions
	startLen, endLen := len(span.Start), len(span.End)
	if startLen > 0 && endLen > 0 {
		buf := make([]byte, startLen+endLen)
		copy(buf, span.Start)
		copy(buf[startLen:], span.End)
		options.LowerBound = buf[:startLen:startLen]
		options.UpperBound = buf[startLen:]
		return options
	}
	if startLen > 0 {
		options.LowerBound = append([]byte(nil), span.Start...)
	}
	if endLen > 0 {
		options.UpperBound = append([]byte(nil), span.End...)
	}
	return options
}

func pebbleOptions(opts Options, stalls *stallRecorder) (*pebble.Options, error) {
	if opts.CacheSize <= 0 {
		opts.CacheSize = defaultCacheSize
	}
	if opts.MemTableSize <= 0 {
		opts.MemTableSize = defaultMemTableSize
	}
	// Pebble reserves arena bytes even while retaining a recycled memtable.
	// Its stall check precedes rotation: mixed-size active tables may overshoot
	// the threshold by one table, and one more may be recycled. Budget those
	// ordinary reservations separately from useful read-cache headroom. Old
	// iterator pins and large flushable batches remain additional pressure.
	const memtableAllowances = memTableStopWritesThreshold + 2
	maxInt := int64(^uint(0) >> 1)
	if opts.CacheSize > maxInt || opts.MemTableSize > (maxInt-opts.CacheSize)/memtableAllowances {
		return nil, dberrors.ErrInvalidArgument
	}
	if opts.BlockSize > sstable.MaximumRestartOffset || opts.IndexBlockSize > sstable.MaximumRestartOffset {
		return nil, dberrors.ErrInvalidArgument
	}
	if vs := opts.ValueSeparation; vs.Enabled {
		if vs.MinimumSize <= 0 || vs.MaxBlobReferenceDepth <= 0 ||
			vs.RewriteMinimumAge < 0 || vs.TargetGarbageRatio < 0 || vs.TargetGarbageRatio > 1 {
			return nil, dberrors.ErrInvalidArgument
		}
	}
	cacheBudget := opts.CacheSize + memtableAllowances*opts.MemTableSize
	if opts.CompactionDebtConcurrencyBytes <= 0 {
		opts.CompactionDebtConcurrencyBytes = opts.MemTableSize * compactionDebtMemTableCount
	}
	popts := &pebble.Options{
		CacheSize:                   cacheBudget,
		MemTableSize:                uint64(opts.MemTableSize),
		MemTableStopWritesThreshold: memTableStopWritesThreshold,
		L0CompactionThreshold:       8,
		L0StopWritesThreshold:       24,
		// Keep one baseline compaction and let Pebble add up to three more only as
		// L0 read amplification or compaction debt crosses successive pressure
		// thresholds. This preserves idle efficiency while preventing sustained
		// message writes from reaching the L0 write-stop boundary.
		CompactionConcurrencyRange: func() (int, int) {
			return 1, defaultCompactionConcurrencyMax
		},
		ReadOnly:     opts.ReadOnly,
		BytesPerSync: platformBytesPerSync(),
	}
	// Permit extra compactions at L0 depths 6, 12, and 18 so the fourth slot has
	// six sublevels of recovery headroom before the write-stop depth of 24. Also
	// open one slot per configured compaction-debt step (four memtables by
	// default). The upper bound keeps this recovery capacity finite.
	popts.Experimental.L0CompactionConcurrency = defaultL0CompactionConcurrency
	popts.Experimental.CompactionDebtConcurrency =
		uint64(opts.CompactionDebtConcurrencyBytes)
	if opts.LBaseMaxBytes > 0 {
		popts.LBaseMaxBytes = opts.LBaseMaxBytes
	}
	if opts.TargetFileSizeBase > 0 {
		size := opts.TargetFileSizeBase
		for i := range popts.TargetFileSizes {
			popts.TargetFileSizes[i] = size
			if size < maxTargetFileSize {
				size = min(size*2, maxTargetFileSize)
			}
		}
	}
	if opts.FlushSplitBytes > 0 {
		popts.FlushSplitBytes = opts.FlushSplitBytes
	}
	if opts.WALMinSyncInterval > 0 && !opts.DisableSync && opts.MemFS == nil && !opts.ReadOnly {
		interval := opts.WALMinSyncInterval
		popts.WALMinSyncInterval = func() time.Duration { return interval }
	}
	if vs := opts.ValueSeparation; vs.Enabled {
		if !opts.ReadOnly {
			popts.FormatMajorVersion = pebble.FormatValueSeparation
		}
		policy := pebble.ValueSeparationPolicy{
			Enabled:               true,
			MinimumSize:           vs.MinimumSize,
			MaxBlobReferenceDepth: vs.MaxBlobReferenceDepth,
			RewriteMinimumAge:     vs.RewriteMinimumAge,
			TargetGarbageRatio:    vs.TargetGarbageRatio,
		}
		popts.Experimental.ValueSeparationPolicy = func() pebble.ValueSeparationPolicy {
			return policy
		}
	}
	if stalls != nil {
		popts.EventListener = &pebble.EventListener{
			WriteStallBegin: stalls.begin,
			WriteStallEnd:   stalls.end,
		}
	}
	if opts.Logger != nil {
		popts.Logger = wklog.NewDependencyLogger(opts.Logger, "pebble")
	}
	for i := range popts.Levels {
		popts.Levels[i].FilterPolicy = bloom.FilterPolicy(10)
		if opts.BlockSize > 0 {
			popts.Levels[i].BlockSize = opts.BlockSize
		}
		if opts.IndexBlockSize > 0 {
			popts.Levels[i].IndexBlockSize = opts.IndexBlockSize
		}
	}
	return popts, nil
}

func platformBytesPerSync() int {
	if runtime.GOOS == "darwin" {
		return darwinBytesPerSync
	}
	// Zero lets Pebble retain its platform-appropriate upstream default.
	return 0
}
