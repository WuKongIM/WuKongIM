package message

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/commit"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/keycodec"
	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
	"github.com/WuKongIM/WuKongIM/pkg/observability/rpctrace"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/pkg/quorumlog"
	"github.com/WuKongIM/WuKongIM/pkg/wklog"
)

const (
	// Keep the compatibility surface aligned with the measured node-store and
	// physical coordinator default.
	defaultCommitCoordinatorFlushWindow = 500 * time.Microsecond
	defaultCommitCoordinatorQueueSize   = 1024
	batchLockRetryMinInterval           = 50 * time.Microsecond
	batchLockRetryMaxInterval           = 2 * time.Millisecond

	commitLaneLeaderAppend      = "leader_append"
	commitLaneReplicaForeground = "replica_foreground"
	commitLaneReplicaTrailing   = "replica_trailing"
	commitLaneFollowerApply     = "follower_apply"
	commitLaneMessageAppend     = "message_append"
)

// AppendBatchClass distinguishes leader-critical, quorum-follower, and
// post-quorum writes without changing their synchronous durability contract.
type AppendBatchClass uint8

const (
	// AppendBatchClassLeaderQuorum is the default class and keeps leader-local
	// durability ahead of redundant follower work.
	AppendBatchClassLeaderQuorum AppendBatchClass = iota
	// AppendBatchClassFollowerQuorum is a synchronous follower vote. It may
	// share a physical commit with leader work but does not overtake it.
	AppendBatchClassFollowerQuorum
	// AppendBatchClassTrailing is post-quorum replica convergence.
	AppendBatchClassTrailing
)

func (c AppendBatchClass) valid() bool {
	return c == AppendBatchClassLeaderQuorum || c == AppendBatchClassFollowerQuorum || c == AppendBatchClassTrailing
}

// CommitCoordinatorConfig keeps the legacy channel-store tuning surface.
type CommitCoordinatorConfig struct {
	// FlushWindow bounds waiting for additional commit arrivals. At expiry one
	// bounded snapshot of already queued requests may join without further waiting.
	FlushWindow time.Duration
	// QueueSize bounds waiting commit requests before callers apply backpressure.
	QueueSize int
	// Shards routes commit requests across independent coordinators by channel partition. One keeps serial behavior.
	Shards int
	// MaxRequests caps logical requests per physical commit when positive.
	MaxRequests int
	// MaxRecords caps logical records per physical commit when positive.
	MaxRecords int
	// MaxBytes caps approximate payload bytes per physical commit when positive.
	MaxBytes int
	// Observer receives cross-channel group-commit queue and batch measurements.
	Observer CommitCoordinatorObserver
}

// NativeCommitStats is an owned, engine-neutral physical commit observation.
// Durations can overlap or nest; they are not an additive timeline.
type NativeCommitStats struct {
	// Available requires non-empty native commit work to have completed successfully.
	// Later publication or recovery-seal verification failure retains that observation.
	Available bool
	// TotalDuration covers native commit work and internal waits.
	TotalDuration time.Duration
	// SemaphoreWaitDuration covers native commit admission.
	SemaphoreWaitDuration time.Duration
	// WALQueueWaitDuration covers native WAL buffer admission; zero can be an available sample.
	WALQueueWaitDuration time.Duration
	// MemTableWriteStallDuration covers memtable pressure stalls.
	MemTableWriteStallDuration time.Duration
	// L0ReadAmpWriteStallDuration covers L0 read-amplification stalls.
	L0ReadAmpWriteStallDuration time.Duration
	// WALRotationDuration covers replacing the WAL, including old-WAL sync/close.
	WALRotationDuration time.Duration
	// CommitWaitDuration combines sequence publication and WAL sync completion,
	// not pure filesystem sync or device latency.
	CommitWaitDuration time.Duration
}

// CommitCoordinatorBatchEvent describes one physical message DB commit attempt.
type CommitCoordinatorBatchEvent struct {
	// CohortRef is optional local observation identity, never durable authority.
	CohortRef *rpctrace.CommitCohortRef `json:"cohort_ref,omitempty"`
	// Requests is the number of logical channel append requests in the commit.
	Requests int
	// Records is the total logical message record count in the commit.
	Records int
	// Bytes is the approximate payload byte count in the commit.
	Bytes int
	// CollectDuration is the time spent collecting adjacent requests.
	CollectDuration time.Duration
	// BuildDuration is the time spent staging all request mutations into the batch.
	BuildDuration time.Duration
	// CommitDuration is the time spent in the physical storage commit.
	CommitDuration time.Duration
	// PublishDuration is the time spent publishing committed state to callers.
	PublishDuration time.Duration
	// TotalDuration is the sum of collect, build, commit, and publish durations.
	TotalDuration time.Duration
	// Native carries optional physical-engine timings, separate from coordinator phases.
	Native NativeCommitStats
	// Err is set when build, commit, publish, or close failed the batch.
	Err error
}

// CommitCoordinatorRequestEvent describes one caller-visible commit request wait.
type CommitCoordinatorRequestEvent struct {
	// Lane is the low-cardinality logical commit lane name.
	Lane string
	// Records is the logical message record count carried by the request.
	Records int
	// Bytes is the approximate payload byte count carried by the request.
	Bytes int
	// Duration is the caller-visible time spent inside the commit coordinator.
	Duration time.Duration
	// Result is a low-cardinality classification of the Submit result.
	Result string
}

// CommitCoordinatorObserver receives low-cardinality message DB group-commit measurements.
type CommitCoordinatorObserver interface {
	// SetCommitCoordinatorQueueDepth reports the current logical commit queue depth.
	SetCommitCoordinatorQueueDepth(depth int)
	// ObserveCommitCoordinatorBatch reports one grouped physical commit attempt.
	ObserveCommitCoordinatorBatch(event CommitCoordinatorBatchEvent)
}

// CommitCoordinatorQueueObserver receives commit queue depth with its configured capacity.
type CommitCoordinatorQueueObserver interface {
	// SetCommitCoordinatorQueue reports the current logical commit queue depth and capacity.
	SetCommitCoordinatorQueue(depth int, capacity int)
}

// CommitCoordinatorRequestObserver receives optional logical request wait measurements.
type CommitCoordinatorRequestObserver interface {
	// ObserveCommitCoordinatorRequest reports one Submit call without changing commit behavior.
	ObserveCommitCoordinatorRequest(event CommitCoordinatorRequestEvent)
}

// Engine is the compatibility entry point used by existing channel callers.
type Engine struct {
	// mu serializes coordinator replacement with engine shutdown.
	mu sync.Mutex
	// db owns the one canonical channel registry for this physical engine.
	db *MessageDB
	// engine is the physical message store while the compatibility engine is open.
	engine *engine.DB
	// closing prevents coordinator creation after shutdown admission closes.
	closing bool
	// commitCfg is the effective coordinator configuration.
	commitCfg CommitCoordinatorConfig
	// committer owns admitted asynchronous commit requests.
	committer *commit.Coordinator
	// closeOnce makes compatibility shutdown idempotent.
	closeOnce sync.Once
	// closeErr preserves the first shutdown result.
	closeErr error
	// byKeyScratchMu guards engine-scoped StoreAppendBatchByKeyInto scratch
	// buffers so hot 65..256-item batches survive GC cycles without reallocating.
	// bgByKeyScratchFree isolates AppendBatchClassTrailing batches from
	// foreground/local scratches so larger trailing batches do not bloat them.
	byKeyScratchMu     sync.Mutex
	byKeyScratchFree   []*byKeyAppendScratch
	bgByKeyScratchFree []*byKeyAppendScratch
	byKeyScratchClosed bool
}

// ChannelStore adapts the new typed ChannelLog to the legacy channel store API.
type ChannelStore struct {
	// engine selects the coordinator and physical commit domain.
	engine *Engine
	// log is this store's distinct lease over a canonical channel entry.
	log *ChannelLog
	// key is the compatibility channel partition key.
	key channel.ChannelKey
	// id is the logical compatibility channel identity.
	id channel.ChannelID
}

// DurableFrontier is one append/checkpoint-consistent exact log snapshot.
// Manifest and TailIdentity are zero only when LEO is zero.
type DurableFrontier struct {
	LEO          uint64
	Committed    uint64
	Manifest     DurableProposalManifest
	TailIdentity quorumlog.EntryIdentity
}

// DurableEntryProbe is one position-aligned exact identity lookup used by
// bounded quorum recovery.
type DurableEntryProbe struct {
	Index    uint64
	Present  bool
	Identity quorumlog.EntryIdentity
}

// DurableRecoveryState is one append/checkpoint-consistent frontier and entry
// identity view.
type DurableRecoveryState struct {
	DurableFrontier
	Entries []DurableEntryProbe
}

// DurableProposal is one complete immutable proposal loaded by command
// identity for exact retry reconciliation.
type DurableProposal struct {
	Manifest DurableProposalManifest
	Records  []channel.Record
}

// AppendMessageRecord carries a pre-parsed channel message directly to
// StoreAppendBatch without an intermediate binary compatibility round-trip.
type AppendMessageRecord struct {
	// Message holds the structured fields to persist; Payload and
	// PublicationMetadata must remain immutable until StoreAppendBatch completes
	// (or through asynchronous commit publication on caller cancellation).
	Message channel.Message
	// Epoch is the durable channel epoch bound to this entry's proposal identity.
	Epoch uint64
	// SizeBytes is the persisted PayloadSize recorded on the row when positive.
	SizeBytes int
}

// AppendBatchItem is one channel append request in a cross-channel batch.
type AppendBatchItem struct {
	// CommitObservation carries sampled owners only, without caller context.
	CommitObservation rpctrace.CommitObservation `json:"-"`
	// Store is the channel-scoped store that owns Records or Messages.
	Store *ChannelStore
	// Records contains encoded compatibility records to append to Store.
	// Mutually exclusive with Messages.
	Records []channel.Record
	// Messages contains pre-parsed structured messages to append to Store
	// without intermediate compatibility binary encoding/decoding.
	// Mutually exclusive with Records.
	Messages []AppendMessageRecord
	// Committed is the monotonic HW persisted atomically with an exact append.
	Committed uint64
	// Class controls commit selection only; every class remains synchronous.
	Class AppendBatchClass
	// ServerAllocatedMessageIDs proves globally unique allocator-issued IDs. A
	// fresh exact extension may also omit redundant future-key absence reads;
	// replay, predecessor, and recovery validation remain durable.
	ServerAllocatedMessageIDs bool
	// ExactBaseOffset requires Records to occupy the range immediately after
	// ExpectedBaseOffset. It also permits an exact durable replay of that range.
	ExactBaseOffset bool
	// ExpectedBaseOffset is the zero-based durable frontier preceding an exact append.
	ExpectedBaseOffset uint64
	// Proposal is the immutable durable identity required by exact appends.
	Proposal DurableProposalManifest
	// WriterAuthority, when set, is the authority of the leader issuing this
	// exact append. It is fenced against the replica's durable promise: a lower
	// writer is rejected with ErrStaleAuthority, and a higher writer raises the
	// promise atomically with the append. It binds the writer, not Proposal's
	// own authority, so the current leader may repair old-authority entries.
	// Nil fences the append by Proposal's own authority without ever raising
	// the promise: a stale barrier-mode leader stays fenced after activation,
	// and no promise is created before activation.
	WriterAuthority *AuthorityPromise
}

// AppendBatchResult is the per-item result returned by StoreAppendBatch.
type AppendBatchResult struct {
	// BaseOffset is the previous zero-based log end offset returned by Append.
	BaseOffset uint64
	// LastOffset is the durable last offset after appending this item.
	LastOffset uint64
	// NeedFrom is the exact next offset when an exact append has a gap.
	NeedFrom uint64
	// Err is the item-specific append error.
	Err error
	// Outcome is the closed proof of what this call did to durable state.
	Outcome quorumlog.AppendOutcome
}

// ApplyFetchBatchItem is one channel apply request in a cross-channel batch.
type ApplyFetchBatchItem struct {
	// Store is the channel-scoped store that owns Request.
	Store *ChannelStore
	// Request carries the fetched records and optional system state to apply.
	Request channel.ApplyFetchStoreRequest
}

// ApplyFetchBatchResult is the per-item result returned by StoreApplyFetchTrustedBatch.
type ApplyFetchBatchResult struct {
	// LEO is the store log end offset after applying this item.
	LEO uint64
	// Err is the item-specific apply error.
	Err error
}

// CheckpointHWBatchItem is one monotonic checkpoint high-watermark update.
type CheckpointHWBatchItem struct {
	// Store owns the channel checkpoint updated by HW.
	Store *ChannelStore
	// HW is the durable high watermark to advance monotonically.
	HW uint64
}

// CheckpointHWBatchResult is the per-item checkpoint batch result.
type CheckpointHWBatchResult struct {
	// Err is the item-specific checkpoint update error.
	Err error
}

type batchOwnerGroup struct {
	// owner is the only physical Engine whose locks a group may hold.
	owner *Engine
	// class keeps leader, quorum-follower, and trailing requests in distinct
	// logical commit lanes while preserving one shared physical coordinator.
	class AppendBatchClass
	// indexes preserve the request order for items owned by owner.
	indexes []int
}

// LogRecord is an offset-addressed compatibility log record.
type LogRecord struct {
	Offset  uint64
	Payload []byte
}

// RetentionScanResult describes the continuous expired prefix found by a scan.
type RetentionScanResult struct {
	// FromSeq is the normalized sequence where the scan started.
	FromSeq uint64
	// ThroughSeq is the highest continuous expired sequence found.
	ThroughSeq uint64
	// Count is the number of expired rows included in the continuous prefix.
	Count int
}

// Open opens a message DB at path.
func Open(path string) (*Engine, error) {
	return OpenWithLogger(path, nil)
}

const (
	messageEngineMemTableSize = 64 << 20
	// Scale compaction-debt concurrency step to 2x LBaseMaxBytes (512 MiB) so
	// normal single-LBase compaction debt (~250-500 MiB at healthy L0 read amp)
	// runs smoothly on the baseline slot instead of bursting 3-4 concurrent
	// L5/L6 compactions across all replicas simultaneously, while still scaling
	// up to 4 slots whenever L0 depth (6/12/18) or genuine debt backlog grows.
	messageEngineCompactionDebtStep = 512 << 20
	messageEngineLBaseMaxBytes      = 256 << 20
	messageEngineTargetFileSizeBase = 16 << 20
	messageEngineFlushSplitBytes    = 32 << 20
	// Align message SSTable data blocks (32 KiB) and index blocks (256 KiB) with
	// ~1-2 KiB message records and 16-128 MiB SSTables so flushes and compactions
	// do not churn millions of 4 KiB blocks or two-level index partitions.
	messageEngineBlockSize      = 32 << 10
	messageEngineIndexBlockSize = 256 << 10
	// A 1ms post-sync WALMinSyncInterval covers the 500µs coordinator FlushWindow
	// plus ~125µs batch Build so all 4 shards join the same upcoming WAL fsync
	// wave while keeping idle writes at zero pre-sync delay.
	messageEngineWALMinSyncInterval = 1 * time.Millisecond
	// Separate >= 512B message rows into external Pebble v2 blob files so high-
	// entropy payloads write once on flush instead of rewriting across L0->L5->L6
	// compactions. All WuKongIM v3 releases ship pebble/v2 v2.1.4 and read/write
	// FormatValueSeparation cleanly across in-place upgrades and rollbacks.
	messageEngineValueSepMinSizeBytes       = 512
	messageEngineValueSepMaxBlobRefDepth    = 64
	messageEngineValueSepRewriteMinAge      = 5 * time.Minute
	messageEngineValueSepTargetGarbageRatio = 0.25
)

// OpenOptions configures a message DB engine opened by OpenWithOptions.
type OpenOptions struct {
	// Logger receives structured Pebble diagnostics.
	Logger wklog.Logger
	// DiskSlowThreshold reports disk operations slower than this duration into
	// slow-disk metrics. Zero keeps Pebble's built-in 5s threshold.
	DiskSlowThreshold time.Duration
}

func messageEngineOptions(logger wklog.Logger) engine.Options {
	return engine.Options{
		// Message appends are the sustained high-write workload. Align LBase,
		// SSTable target sizes, and flush splitting with the 64 MiB memtable so
		// flushes and compactions do not fragment into hundreds of tiny 2-8 MiB
		// files or trigger premature L1 cascades under sustained throughput.
		MemTableSize:                   messageEngineMemTableSize,
		CompactionDebtConcurrencyBytes: messageEngineCompactionDebtStep,
		LBaseMaxBytes:                  messageEngineLBaseMaxBytes,
		TargetFileSizeBase:             messageEngineTargetFileSizeBase,
		FlushSplitBytes:                messageEngineFlushSplitBytes,
		BlockSize:                      messageEngineBlockSize,
		IndexBlockSize:                 messageEngineIndexBlockSize,
		WALMinSyncInterval:             messageEngineWALMinSyncInterval,
		ValueSeparation: engine.ValueSeparationOptions{
			Enabled:               true,
			MinimumSize:           messageEngineValueSepMinSizeBytes,
			MaxBlobReferenceDepth: messageEngineValueSepMaxBlobRefDepth,
			RewriteMinimumAge:     messageEngineValueSepRewriteMinAge,
			TargetGarbageRatio:    messageEngineValueSepTargetGarbageRatio,
		},
		Logger: logger,
	}
}

// OpenWithLogger opens a message DB and routes Pebble diagnostics through logger.
func OpenWithLogger(path string, logger wklog.Logger) (*Engine, error) {
	return OpenWithOptions(path, OpenOptions{Logger: logger})
}

// OpenWithOptions opens a message DB with engine diagnostics options.
func OpenWithOptions(path string, opts OpenOptions) (*Engine, error) {
	engineOpts := messageEngineOptions(opts.Logger)
	engineOpts.DiskSlowThreshold = opts.DiskSlowThreshold
	eng, err := engine.Open(path, engineOpts)
	if err != nil {
		return nil, err
	}
	cfg := effectiveCommitCoordinatorConfig(CommitCoordinatorConfig{})
	return &Engine{
		db:        NewDB(eng),
		engine:    eng,
		commitCfg: cfg,
		committer: commit.NewCoordinator(eng, commitCoordinatorConfig(cfg)),
	}, nil
}

// ConfigureCommitCoordinator stores cross-channel commit tuning for legacy callers.
func (e *Engine) ConfigureCommitCoordinator(cfg CommitCoordinatorConfig) {
	if e == nil {
		return
	}
	cfg = effectiveCommitCoordinatorConfig(cfg)
	e.mu.Lock()
	old := e.committer
	e.commitCfg = cfg
	if e.engine != nil && !e.closing {
		e.committer = commit.NewCoordinator(e.engine, commitCoordinatorConfig(cfg))
	} else {
		e.committer = nil
	}
	e.mu.Unlock()
	if old != nil {
		old.Close()
	}
}

// CommitCoordinatorConfig returns the effective legacy commit coordinator settings.
func (e *Engine) CommitCoordinatorConfig() CommitCoordinatorConfig {
	if e == nil {
		return effectiveCommitCoordinatorConfig(CommitCoordinatorConfig{})
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return effectiveCommitCoordinatorConfig(e.commitCfg)
}

// Close closes the compatibility engine.
func (e *Engine) Close() error {
	if e == nil {
		return nil
	}
	e.closeOnce.Do(func() {
		e.mu.Lock()
		db := e.db
		committer := e.committer
		e.closing = true
		if db != nil && db.registry != nil {
			db.registry.beginClose()
		}
		e.committer = nil
		e.mu.Unlock()

		e.byKeyScratchMu.Lock()
		e.byKeyScratchClosed = true
		e.byKeyScratchFree = nil
		e.bgByKeyScratchFree = nil
		e.byKeyScratchMu.Unlock()

		if committer != nil {
			committer.Close()
		}
		if db == nil {
			e.mu.Lock()
			e.engine = nil
			e.mu.Unlock()
			return
		}
		e.closeErr = db.closeWithBeforeEngineClose(func() {
			e.mu.Lock()
			if e.db == db {
				e.db = nil
				e.engine = nil
			}
			e.mu.Unlock()
		})
	})
	return e.closeErr
}

// ForChannel returns the channel-scoped compatibility store.
func (e *Engine) ForChannel(key channel.ChannelKey, id channel.ChannelID) (*ChannelStore, error) {
	if e == nil || key == "" {
		return nil, channel.ErrInvalidArgument
	}
	e.mu.Lock()
	db := e.db
	e.mu.Unlock()
	if db == nil {
		return nil, channel.ErrClosed
	}
	log, err := db.Channel(ChannelKey(key), ChannelID{ID: id.ID, Type: id.Type})
	if err != nil {
		return nil, toChannelError(err)
	}
	return &ChannelStore{engine: e, log: log, key: key, id: id}, nil
}

// ListChannelsPage returns one ordered catalog page after the exclusive cursor.
func (e *Engine) ListChannelsPage(ctx context.Context, after ChannelKey, limit int) ([]ChannelCatalogEntry, ChannelKey, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", false, err
	}
	if e == nil {
		return nil, "", false, channel.ErrClosed
	}
	e.mu.Lock()
	db := e.db
	e.mu.Unlock()
	if db == nil {
		return nil, "", false, channel.ErrClosed
	}
	entries, cursor, more, err := db.ListChannelsPage(ctx, after, limit)
	return entries, cursor, more, toChannelError(err)
}

// OpenBackupSnapshot pins and streams exact committed channel cuts for cluster backup.
func (e *Engine) OpenBackupSnapshot(ctx context.Context, request BackupSnapshotRequest) (io.ReadCloser, error) {
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	if e == nil {
		return nil, channel.ErrClosed
	}
	e.mu.Lock()
	db := e.db
	e.mu.Unlock()
	if db == nil {
		return nil, channel.ErrClosed
	}
	reader, err := db.OpenBackupSnapshot(ctx, request)
	return reader, toChannelError(err)
}

// OpenBackupSnapshotWithStats pins and streams exact committed cuts with
// record-count and allocator-fence evidence from the same database view.
func (e *Engine) OpenBackupSnapshotWithStats(ctx context.Context, request BackupSnapshotRequest) (io.ReadCloser, BackupSnapshotStats, error) {
	if err := ctxErr(ctx); err != nil {
		return nil, BackupSnapshotStats{}, err
	}
	if e == nil {
		return nil, BackupSnapshotStats{}, channel.ErrClosed
	}
	e.mu.Lock()
	db := e.db
	e.mu.Unlock()
	if db == nil {
		return nil, BackupSnapshotStats{}, channel.ErrClosed
	}
	reader, stats, err := db.OpenBackupSnapshotWithStats(ctx, request)
	return reader, stats, toChannelError(err)
}

// ImportBackupSnapshot verifies and installs a portable message backup snapshot.
func (e *Engine) ImportBackupSnapshot(ctx context.Context, data []byte) (BackupSnapshotStats, error) {
	if err := ctxErr(ctx); err != nil {
		return BackupSnapshotStats{}, err
	}
	if e == nil {
		return BackupSnapshotStats{}, channel.ErrClosed
	}
	e.mu.Lock()
	db := e.db
	e.mu.Unlock()
	if db == nil {
		return BackupSnapshotStats{}, channel.ErrClosed
	}
	stats, err := db.ImportBackupSnapshot(ctx, data)
	return stats, toChannelError(err)
}

// ImportBackupSnapshotReader validates and installs a seekable portable stream
// with bounded memory.
func (e *Engine) ImportBackupSnapshotReader(ctx context.Context, reader io.ReadSeeker, size int64) (BackupSnapshotStats, error) {
	if err := ctxErr(ctx); err != nil {
		return BackupSnapshotStats{}, err
	}
	if e == nil {
		return BackupSnapshotStats{}, channel.ErrClosed
	}
	e.mu.Lock()
	db := e.db
	e.mu.Unlock()
	if db == nil {
		return BackupSnapshotStats{}, channel.ErrClosed
	}
	stats, err := db.ImportBackupSnapshotReader(ctx, reader, size)
	return stats, toChannelError(err)
}

// ListLatestMessages returns one node-local newest-first message page.
func (e *Engine) ListLatestMessages(ctx context.Context, beforeMessageID uint64, limit int) (LatestMessagePage, error) {
	if err := ctx.Err(); err != nil {
		return LatestMessagePage{}, err
	}
	if e == nil {
		return LatestMessagePage{}, channel.ErrClosed
	}
	e.mu.Lock()
	db := e.db
	e.mu.Unlock()
	if db == nil {
		return LatestMessagePage{}, channel.ErrClosed
	}
	page, err := db.ListLatestMessages(ctx, beforeMessageID, limit)
	return page, toChannelError(err)
}

// ListChannelKeys returns persisted channels with message or system state.
func (e *Engine) ListChannelKeys() ([]channel.ChannelKey, error) {
	if e == nil {
		return nil, channel.ErrInvalidArgument
	}
	e.mu.Lock()
	db := e.db
	e.mu.Unlock()
	if db == nil {
		return nil, channel.ErrClosed
	}
	entries, err := db.ListChannels(context.Background())
	if err != nil {
		return nil, toChannelError(err)
	}
	keys := make([]channel.ChannelKey, 0, len(entries))
	for _, entry := range entries {
		keys = append(keys, channel.ChannelKey(entry.Key))
	}
	return keys, nil
}

// Read returns offset-addressed records for channelKey in ascending order.
func (e *Engine) Read(channelKey channel.ChannelKey, fromOffset uint64, limit int, maxBytes int) ([]LogRecord, error) {
	if e == nil || channelKey == "" {
		return nil, channel.ErrInvalidArgument
	}
	e.mu.Lock()
	db := e.db
	e.mu.Unlock()
	if db == nil {
		return nil, channel.ErrClosed
	}
	if err := db.beginUse(); err != nil {
		return nil, toChannelError(err)
	}
	defer db.endUse()
	return readOffsetRecordsRaw(db, ChannelKey(channelKey), fromOffset, limit, maxBytes, false)
}

// ReadReverse returns offset-addressed records for channelKey in descending order.
func (e *Engine) ReadReverse(channelKey channel.ChannelKey, fromOffset uint64, limit int, maxBytes int) ([]LogRecord, error) {
	if e == nil || channelKey == "" {
		return nil, channel.ErrInvalidArgument
	}
	e.mu.Lock()
	db := e.db
	e.mu.Unlock()
	if db == nil {
		return nil, channel.ErrClosed
	}
	if err := db.beginUse(); err != nil {
		return nil, toChannelError(err)
	}
	defer db.endUse()
	return readOffsetRecordsRaw(db, ChannelKey(channelKey), fromOffset, limit, maxBytes, true)
}

// NormalizeCommitCoordinatorConfig exposes the pure defaults used when opening a message database.
func NormalizeCommitCoordinatorConfig(cfg CommitCoordinatorConfig) CommitCoordinatorConfig {
	return effectiveCommitCoordinatorConfig(cfg)
}

func effectiveCommitCoordinatorConfig(cfg CommitCoordinatorConfig) CommitCoordinatorConfig {
	if cfg.FlushWindow == 0 {
		cfg.FlushWindow = defaultCommitCoordinatorFlushWindow
	}
	if cfg.QueueSize <= 0 {
		cfg.QueueSize = defaultCommitCoordinatorQueueSize
	}
	if cfg.Shards <= 0 {
		cfg.Shards = 1
	}
	return cfg
}

func commitCoordinatorConfig(cfg CommitCoordinatorConfig) commit.Config {
	cfg = effectiveCommitCoordinatorConfig(cfg)
	return commit.Config{
		FlushWindow: cfg.FlushWindow,
		QueueSize:   cfg.QueueSize,
		Shards:      cfg.Shards,
		MaxRequests: cfg.MaxRequests,
		MaxRecords:  cfg.MaxRecords,
		MaxBytes:    cfg.MaxBytes,
		Observer:    commitCoordinatorObserver(cfg.Observer, cfg.QueueSize*cfg.Shards),
	}
}

func commitCoordinatorObserver(observer CommitCoordinatorObserver, queueSize int) commit.Observer {
	if observer == nil {
		return nil
	}
	return commitObserverAdapter{observer: observer, queueSize: queueSize}
}

type commitObserverAdapter struct {
	observer  CommitCoordinatorObserver
	queueSize int
}

func (a commitObserverAdapter) SetQueueDepth(depth int) {
	if a.observer == nil {
		return
	}
	if observer, ok := a.observer.(CommitCoordinatorQueueObserver); ok {
		observer.SetCommitCoordinatorQueue(depth, a.queueSize)
		return
	}
	a.observer.SetCommitCoordinatorQueueDepth(depth)
}

func (a commitObserverAdapter) ObserveBatch(event commit.BatchEvent) {
	if a.observer == nil {
		return
	}
	a.observer.ObserveCommitCoordinatorBatch(CommitCoordinatorBatchEvent{
		CohortRef:       copyCommitCohortRef(event.CohortRef),
		Requests:        event.Requests,
		Records:         event.Records,
		Bytes:           event.Bytes,
		CollectDuration: event.CollectDuration,
		BuildDuration:   event.BuildDuration,
		CommitDuration:  event.CommitDuration,
		PublishDuration: event.PublishDuration,
		TotalDuration:   event.TotalDuration,
		Native: NativeCommitStats{
			Available:                   event.Native.Available,
			TotalDuration:               event.Native.TotalDuration,
			SemaphoreWaitDuration:       event.Native.SemaphoreWaitDuration,
			WALQueueWaitDuration:        event.Native.WALQueueWaitDuration,
			MemTableWriteStallDuration:  event.Native.MemTableWriteStallDuration,
			L0ReadAmpWriteStallDuration: event.Native.L0ReadAmpWriteStallDuration,
			WALRotationDuration:         event.Native.WALRotationDuration,
			CommitWaitDuration:          event.Native.CommitWaitDuration,
		},
		Err: event.Err,
	})
}

func (a commitObserverAdapter) ObserveRequest(event commit.RequestEvent) {
	if a.observer == nil {
		return
	}
	observer, ok := a.observer.(CommitCoordinatorRequestObserver)
	if !ok {
		return
	}
	observer.ObserveCommitCoordinatorRequest(CommitCoordinatorRequestEvent{
		Lane:     commitCoordinatorLaneName(event.Lane),
		Records:  event.Records,
		Bytes:    event.Bytes,
		Duration: event.Duration,
		Result:   commitCoordinatorRequestResult(event.Err),
	})
}

func commitCoordinatorLaneName(lane commit.Lane) string {
	if lane.Name == "" {
		return "default"
	}
	return lane.Name
}

func commitCoordinatorRequestResult(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, commit.ErrClosed):
		return "closed"
	case errors.Is(err, dberrors.ErrInvalidArgument):
		return "invalid"
	default:
		return "err"
	}
}

func (s *ChannelStore) validate() error {
	if s == nil || s.engine == nil || s.log == nil || s.key == "" {
		return channel.ErrInvalidArgument
	}
	if err := s.log.validateLease(); err != nil {
		return toChannelError(err)
	}
	return nil
}

func (s *ChannelStore) beginUse() error {
	if err := s.validate(); err != nil {
		return err
	}
	if err := s.log.beginUse(); err != nil {
		return toChannelError(err)
	}
	return nil
}

func (s *ChannelStore) endUse() {
	if s != nil && s.log != nil {
		s.log.endUse()
	}
}

// Close releases this compatibility lease without closing the shared engine.
func (s *ChannelStore) Close() error {
	if s == nil || s.log == nil {
		return nil
	}
	return s.log.Close()
}

// Append appends compatibility records and returns the previous zero-based log end offset.
func (s *ChannelStore) Append(records []channel.Record) (uint64, error) {
	return s.appendRecords(context.Background(), records, AppendStrict)
}

// AppendTrusted appends caller-validated contiguous records.
func (s *ChannelStore) AppendTrusted(records []channel.Record) (uint64, error) {
	return s.appendRecords(context.Background(), records, AppendTrustedContiguous)
}

// AppendServerAllocated appends records whose message IDs were issued by the server allocator.
// Existing idempotency keys remain strictly validated.
func (s *ChannelStore) AppendServerAllocated(records []channel.Record) (uint64, error) {
	return s.appendRecords(context.Background(), records, AppendServerAllocatedMessageID)
}

func (s *ChannelStore) appendRecords(ctx context.Context, records []channel.Record, mode AppendMode) (uint64, error) {
	if err := s.beginUse(); err != nil {
		return 0, err
	}
	defer s.endUse()
	if err := ctxErr(ctx); err != nil {
		return 0, err
	}
	s.log.appendMu.Lock()

	prepared, err := s.prepareAppendRecordsLocked(ctx, records, mode)
	if err != nil {
		s.log.appendMu.Unlock()
		return 0, err
	}
	if !prepared.hasWrites() {
		s.log.appendMu.Unlock()
		return prepared.baseOffset, nil
	}
	if err := s.commitPreparedRowsBatch(ctx, []preparedCommitRows{prepared}, commitLaneLeaderAppend); err != nil {
		return 0, err
	}
	return prepared.baseOffset, nil
}

func (item *AppendBatchItem) recordCount() int {
	if len(item.Messages) > 0 {
		return len(item.Messages)
	}
	return len(item.Records)
}

func (item *AppendBatchItem) hasAmbiguousPayloads() bool {
	return len(item.Records) > 0 && len(item.Messages) > 0
}

// AppendBatchKeyItem describes one channel append in Engine.StoreAppendBatchByKeyInto
// without requiring callers to allocate intermediate ChannelStore/ChannelLog leases.
type AppendBatchKeyItem struct {
	// CommitObservation optionally binds one sampled storage owner into the shared physical commit.
	CommitObservation rpctrace.CommitObservation
	// ChannelKey is the canonical channel key.
	ChannelKey channel.ChannelKey
	// ChannelID is the durable channel identity.
	ChannelID channel.ChannelID
	// Records carries pre-encoded compatibility records; mutually exclusive with Messages.
	Records []channel.Record
	// Messages carries structured records without binary encode/decode round-trips.
	Messages []AppendMessageRecord
	// Class selects the commit lane.
	Class AppendBatchClass
	// Committed optionally advances the durable checkpoint watermark in the same commit.
	Committed uint64
	// ServerAllocatedMessageIDs indicates fresh unique IDs that can skip pre-existing ID reads.
	ServerAllocatedMessageIDs bool
	// ExactBaseOffset requires LEO to match ExpectedBaseOffset.
	ExactBaseOffset bool
	// ExpectedBaseOffset is the required pre-append LEO when ExactBaseOffset is true.
	ExpectedBaseOffset uint64
	// Proposal optionally carries exact quorum proposal metadata.
	Proposal DurableProposalManifest
	// WriterAuthority optionally enforces/advances the durable authority promise.
	WriterAuthority *AuthorityPromise
	// WriterAuthorityValue optionally carries the same promise by value to avoid
	// a per-item heap allocation when WriterAuthority is nil.
	WriterAuthorityValue AuthorityPromise
	// HasWriterAuthorityValue enables WriterAuthorityValue when WriterAuthority is nil.
	HasWriterAuthorityValue bool
}

const (
	// Align retained by-key append scratch capacity with maxPooledAppendBatchSlab
	// (256) and freelist bound with peak peer+local worker concurrency (64).
	maxPooledByKeyAppendCap    = 256
	maxPooledByKeyAppendFree   = 64
	maxPooledByKeyAppendBgFree = 16
)

func nextPooledByKeyCap(want int) int {
	n := 2
	for n < want {
		n *= 2
	}
	if want <= maxPooledByKeyAppendCap && n > maxPooledByKeyAppendCap {
		return maxPooledByKeyAppendCap
	}
	return n
}

type byKeyAppendScratch struct {
	entries    []*channelEntry
	logs       []ChannelLog
	stores     []ChannelStore
	batchItems []AppendBatchItem
	itemIndex  []int
	subResults []AppendBatchResult
}

func (e *Engine) borrowByKeyAppendScratch() *byKeyAppendScratch {
	return e.borrowByKeyAppendScratchFor(false)
}

func (e *Engine) borrowByKeyAppendScratchFor(trailing bool) *byKeyAppendScratch {
	if e != nil {
		e.byKeyScratchMu.Lock()
		if trailing {
			if n := len(e.bgByKeyScratchFree); n > 0 {
				s := e.bgByKeyScratchFree[n-1]
				e.bgByKeyScratchFree[n-1] = nil
				e.bgByKeyScratchFree = e.bgByKeyScratchFree[:n-1]
				e.byKeyScratchMu.Unlock()
				return s
			}
			e.byKeyScratchMu.Unlock()
			return &byKeyAppendScratch{}
		}
		if n := len(e.byKeyScratchFree); n > 0 {
			s := e.byKeyScratchFree[n-1]
			e.byKeyScratchFree[n-1] = nil
			e.byKeyScratchFree = e.byKeyScratchFree[:n-1]
			e.byKeyScratchMu.Unlock()
			return s
		}
		e.byKeyScratchMu.Unlock()
	}
	return &byKeyAppendScratch{}
}

func (e *Engine) releaseByKeyAppendScratch(s *byKeyAppendScratch) {
	e.releaseByKeyAppendScratchFor(false, s)
}

func (e *Engine) releaseByKeyAppendScratchFor(trailing bool, s *byKeyAppendScratch) {
	if s == nil {
		return
	}
	clear(s.entries)
	if cap(s.entries) <= maxPooledByKeyAppendCap {
		s.entries = s.entries[:0]
	} else {
		s.entries = nil
	}
	for i := range s.logs {
		s.logs[i].channelEntry = nil
		s.logs[i].registry = nil
	}
	if cap(s.logs) > maxPooledByKeyAppendCap {
		s.logs = nil
	} else {
		s.logs = s.logs[:0]
	}
	clear(s.stores)
	if cap(s.stores) <= maxPooledByKeyAppendCap {
		s.stores = s.stores[:0]
	} else {
		s.stores = nil
	}
	clear(s.batchItems)
	if cap(s.batchItems) <= maxPooledByKeyAppendCap {
		s.batchItems = s.batchItems[:0]
	} else {
		s.batchItems = nil
	}
	if cap(s.itemIndex) <= maxPooledByKeyAppendCap {
		s.itemIndex = s.itemIndex[:0]
	} else {
		s.itemIndex = nil
	}
	clear(s.subResults)
	if cap(s.subResults) <= maxPooledByKeyAppendCap {
		s.subResults = s.subResults[:0]
	} else {
		s.subResults = nil
	}
	if e == nil {
		return
	}
	e.byKeyScratchMu.Lock()
	if !e.byKeyScratchClosed {
		if trailing {
			if len(e.bgByKeyScratchFree) < maxPooledByKeyAppendBgFree {
				e.bgByKeyScratchFree = append(e.bgByKeyScratchFree, s)
			}
		} else if len(e.byKeyScratchFree) < maxPooledByKeyAppendFree {
			e.byKeyScratchFree = append(e.byKeyScratchFree, s)
		}
	}
	e.byKeyScratchMu.Unlock()
}

// StoreAppendBatchByKeyInto appends records for one or more channels identified
// by (ChannelKey, ChannelID), acquiring and releasing canonical registry entries
// directly without per-item ChannelStore/ChannelLog heap allocations.
func (e *Engine) StoreAppendBatchByKeyInto(ctx context.Context, items []AppendBatchKeyItem, resultsDst []AppendBatchResult) []AppendBatchResult {
	var results []AppendBatchResult
	if cap(resultsDst) >= len(items) {
		results = resultsDst[:len(items)]
		clear(results)
	} else {
		allocCap := len(items)
		if resultsDst != nil && allocCap <= maxPooledByKeyAppendCap {
			allocCap = nextPooledByKeyCap(allocCap)
		}
		results = make([]AppendBatchResult, len(items), allocCap)
	}
	if len(items) == 0 {
		return results
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctxErr(ctx); err != nil {
		for i := range results {
			results[i].Err = err
			results[i].Outcome = quorumlog.AppendOutcomeDefinitelyNotWritten
		}
		return results
	}
	if e == nil {
		for i := range results {
			results[i].Err = channel.ErrClosed
			results[i].Outcome = quorumlog.AppendOutcomeDefinitelyNotWritten
		}
		return results
	}
	e.mu.Lock()
	db := e.db
	e.mu.Unlock()
	if db == nil {
		for i := range results {
			results[i].Err = channel.ErrClosed
			results[i].Outcome = quorumlog.AppendOutcomeDefinitelyNotWritten
		}
		return results
	}

	trailing := items[0].Class == AppendBatchClassTrailing
	scratch := e.borrowByKeyAppendScratchFor(trailing)
	n := len(items)
	allocCap := n
	if n <= maxPooledByKeyAppendCap {
		allocCap = nextPooledByKeyCap(n)
	}
	if cap(scratch.entries) < n {
		scratch.entries = make([]*channelEntry, 0, allocCap)
	}
	if cap(scratch.logs) < n {
		scratch.logs = make([]ChannelLog, n, allocCap)
	} else {
		scratch.logs = scratch.logs[:n]
	}
	if cap(scratch.stores) < n {
		scratch.stores = make([]ChannelStore, n, allocCap)
	} else {
		scratch.stores = scratch.stores[:n]
	}
	if cap(scratch.batchItems) < n {
		scratch.batchItems = make([]AppendBatchItem, 0, allocCap)
	}
	if cap(scratch.itemIndex) < n {
		scratch.itemIndex = make([]int, 0, allocCap)
	}
	entries := scratch.entries[:0]
	batchItems := scratch.batchItems[:0]
	itemIndex := scratch.itemIndex[:0]
	defer func() {
		for _, entry := range entries {
			db.registry.releaseLease(entry)
		}
		scratch.entries = entries
		scratch.batchItems = batchItems
		scratch.itemIndex = itemIndex
		e.releaseByKeyAppendScratchFor(trailing, scratch)
	}()

	for i := range items {
		item := &items[i]
		if item.ChannelKey == "" {
			results[i].Err = channel.ErrInvalidArgument
			results[i].Outcome = quorumlog.AppendOutcomeDefinitelyNotWritten
			continue
		}
		entry, err := db.registry.acquireEntry(db, ChannelKey(item.ChannelKey), ChannelID{ID: item.ChannelID.ID, Type: item.ChannelID.Type})
		if err != nil {
			mapped := toChannelError(err)
			results[i].Err = mapped
			results[i].Outcome = appendOutcomeForPreCommitError(mapped)
			continue
		}
		k := len(entries)
		entries = append(entries, entry)
		logHandle := &scratch.logs[k]
		logHandle.channelEntry = entry
		logHandle.registry = db.registry
		logHandle.closed.Store(false)
		logHandle.inflight.Store(0)
		logHandle.useCond.L = &logHandle.useMu
		storeHandle := &scratch.stores[k]
		storeHandle.engine = e
		storeHandle.log = logHandle
		storeHandle.key = item.ChannelKey
		storeHandle.id = item.ChannelID
		writerAuthority := item.WriterAuthority
		if writerAuthority == nil && item.HasWriterAuthorityValue {
			writerAuthority = &item.WriterAuthorityValue
		}
		batchItems = append(batchItems, AppendBatchItem{
			CommitObservation:         item.CommitObservation,
			Store:                     storeHandle,
			Records:                   item.Records,
			Messages:                  item.Messages,
			Class:                     item.Class,
			Committed:                 item.Committed,
			ServerAllocatedMessageIDs: item.ServerAllocatedMessageIDs,
			ExactBaseOffset:           item.ExactBaseOffset,
			ExpectedBaseOffset:        item.ExpectedBaseOffset,
			Proposal:                  item.Proposal,
			WriterAuthority:           writerAuthority,
		})
		itemIndex = append(itemIndex, i)
	}
	if len(batchItems) == 0 {
		return results
	}
	if len(batchItems) == len(items) {
		return StoreAppendBatchInto(ctx, batchItems, results)
	}
	subResults := StoreAppendBatchInto(ctx, batchItems, scratch.subResults[:0])
	scratch.subResults = subResults
	for k, origIdx := range itemIndex {
		results[origIdx] = subResults[k]
	}
	return results
}

// StoreAppendBatch appends records for multiple channels in one leader_append commit request when possible.
func StoreAppendBatch(ctx context.Context, items []AppendBatchItem) []AppendBatchResult {
	return StoreAppendBatchInto(ctx, items, nil)
}

// StoreAppendBatchInto appends records for multiple channels, reusing resultsDst
// when it has sufficient capacity.
func StoreAppendBatchInto(ctx context.Context, items []AppendBatchItem, resultsDst []AppendBatchResult) []AppendBatchResult {
	var results []AppendBatchResult
	if cap(resultsDst) >= len(items) {
		results = resultsDst[:len(items)]
		clear(results)
	} else {
		allocCap := len(items)
		if resultsDst != nil && allocCap <= maxPooledByKeyAppendCap {
			allocCap = nextPooledByKeyCap(allocCap)
		}
		results = make([]AppendBatchResult, len(items), allocCap)
	}
	if len(items) == 0 {
		return results
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctxErr(ctx); err != nil {
		for i := range results {
			results[i].Err = err
			results[i].Outcome = quorumlog.AppendOutcomeDefinitelyNotWritten
		}
		return results
	}
	if len(items) == 1 {
		item := &items[0]
		if item.Store == nil || item.Store.log == nil || item.Store.log.channelEntry == nil || item.hasAmbiguousPayloads() {
			results[0].Err = channel.ErrInvalidArgument
			results[0].Outcome = quorumlog.AppendOutcomeDefinitelyNotWritten
			return results
		}
		if err := item.Store.validate(); err != nil {
			results[0].Err = err
			results[0].Outcome = appendOutcomeForPreCommitError(err)
			return results
		}
		if err := item.Store.log.beginUse(); err != nil {
			results[0].Err = toChannelError(err)
			results[0].Outcome = appendOutcomeForPreCommitError(results[0].Err)
			return results
		}
		defer item.Store.log.endUse()
		if !item.Class.valid() {
			results[0].Err = channel.ErrInvalidArgument
			results[0].Outcome = quorumlog.AppendOutcomeDefinitelyNotWritten
			return results
		}
		storeAppendSingleOwner(ctx, item.Store.engine, items, 0, results, commitLaneForAppendBatchClass(item.Class))
		return results
	}
	trailing := items[0].Class == AppendBatchClassTrailing
	scratch := acquireAppendBatchScratchFor(trailing)
	var (
		activeStoreList []*ChannelStore
		activeStoreSet  map[*ChannelStore]struct{}
	)
	if cap(scratch.activeStoreList) >= len(items) {
		activeStoreList = scratch.activeStoreList[:0]
	} else {
		activeStoreList = make([]*ChannelStore, 0, nextPooledAppendSlabCap(len(items), maxPooledAppendBatchSlab))
	}
	if len(items) > 16 {
		if scratch.activeStoreSet == nil {
			scratch.activeStoreSet = make(map[*ChannelStore]struct{}, len(items))
		}
		activeStoreSet = scratch.activeStoreSet
	}
	defer func() {
		for _, store := range activeStoreList {
			store.log.endUse()
		}
		scratch.activeStoreList = activeStoreList
		releaseAppendBatchScratch(scratch)
	}()
	hasNonExact := false
	for i := range items {
		item := &items[i]
		if item.Store == nil || item.Store.log == nil || item.Store.log.channelEntry == nil || item.hasAmbiguousPayloads() {
			results[i].Err = channel.ErrInvalidArgument
			results[i].Outcome = quorumlog.AppendOutcomeDefinitelyNotWritten
			continue
		}
		if !item.ExactBaseOffset {
			hasNonExact = true
		}
	}
	if hasNonExact {
		indexesByEntry := make(map[*channelEntry][]int, len(items))
		for i := range items {
			if results[i].Err != nil {
				continue
			}
			entry := items[i].Store.log.channelEntry
			indexesByEntry[entry] = append(indexesByEntry[entry], i)
		}
		for _, indexes := range indexesByEntry {
			if len(indexes) <= 1 {
				continue
			}
			for _, index := range indexes {
				if !items[index].ExactBaseOffset {
					for _, duplicateIndex := range indexes {
						results[duplicateIndex].Err = channel.ErrInvalidArgument
						results[duplicateIndex].Outcome = quorumlog.AppendOutcomeDefinitelyNotWritten
					}
					break
				}
			}
		}
	}
	var (
		firstOwner       *Engine
		firstClass       AppendBatchClass
		singleOwnerClass = true
		validCount       = 0
	)
	for i := range items {
		if results[i].Err != nil {
			continue
		}
		item := &items[i]
		if err := item.Store.validate(); err != nil {
			results[i].Err = err
			results[i].Outcome = appendOutcomeForPreCommitError(err)
			continue
		}
		if !item.Class.valid() {
			results[i].Err = channel.ErrInvalidArgument
			results[i].Outcome = quorumlog.AppendOutcomeDefinitelyNotWritten
			continue
		}
		seenStore := false
		if activeStoreSet != nil {
			_, seenStore = activeStoreSet[item.Store]
		} else {
			seenStore = slices.Contains(activeStoreList, item.Store)
		}
		if !seenStore {
			if err := item.Store.log.beginUse(); err != nil {
				results[i].Err = toChannelError(err)
				results[i].Outcome = appendOutcomeForPreCommitError(results[i].Err)
				continue
			}
			activeStoreList = append(activeStoreList, item.Store)
			if activeStoreSet != nil {
				activeStoreSet[item.Store] = struct{}{}
			}
		}
		if validCount == 0 {
			firstOwner = item.Store.engine
			firstClass = item.Class
		} else if item.Store.engine != firstOwner || item.Class != firstClass {
			singleOwnerClass = false
		}
		validCount++
	}
	if validCount == 0 {
		return results
	}
	if singleOwnerClass {
		if err := ctxErr(ctx); err != nil {
			for i := range items {
				if results[i].Err == nil {
					results[i].Err = err
					results[i].Outcome = quorumlog.AppendOutcomeDefinitelyNotWritten
				}
			}
			return results
		}
		var groupIndexes []int
		if cap(scratch.groupIndexes) >= validCount {
			groupIndexes = scratch.groupIndexes[:0]
		} else {
			groupIndexes = make([]int, 0, nextPooledAppendSlabCap(validCount, maxPooledAppendBatchSlab))
		}
		for i := range items {
			if results[i].Err == nil {
				groupIndexes = append(groupIndexes, i)
			}
		}
		scratch.groupIndexes = groupIndexes
		storeAppendBatchOwner(ctx, firstOwner, items, groupIndexes, results, commitLaneForAppendBatchClass(firstClass), scratch)
		return results
	}
	type batchOwnerClass struct {
		owner *Engine
		class AppendBatchClass
	}
	groups := make([]batchOwnerGroup, 0, 2)
	groupByOwnerClass := make(map[batchOwnerClass]int, 2)
	for index := range items {
		if results[index].Err != nil {
			continue
		}
		item := &items[index]
		owner := item.Store.engine
		key := batchOwnerClass{owner: owner, class: item.Class}
		groupIndex, ok := groupByOwnerClass[key]
		if !ok {
			groupIndex = len(groups)
			groupByOwnerClass[key] = groupIndex
			groups = append(groups, batchOwnerGroup{owner: owner, class: item.Class})
		}
		groups[groupIndex].indexes = append(groups[groupIndex].indexes, index)
	}
	for _, group := range groups {
		if err := ctxErr(ctx); err != nil {
			for _, index := range group.indexes {
				results[index].Err = err
				results[index].Outcome = quorumlog.AppendOutcomeDefinitelyNotWritten
			}
			continue
		}
		lane := commitLaneForAppendBatchClass(group.class)
		storeAppendBatchOwner(ctx, group.owner, items, group.indexes, results, lane, scratch)
		scratch.resetOwnerSlices()
	}
	return results
}

func commitLaneForAppendBatchClass(class AppendBatchClass) string {
	switch class {
	case AppendBatchClassFollowerQuorum:
		return commitLaneReplicaForeground
	case AppendBatchClassTrailing:
		return commitLaneReplicaTrailing
	default:
		return commitLaneLeaderAppend
	}
}

func storeAppendBatchOwner(ctx context.Context, owner *Engine, items []AppendBatchItem, indexes []int, results []AppendBatchResult, lane string, scratch *appendBatchScratch) {
	if err := ctxErr(ctx); err != nil {
		for _, index := range indexes {
			results[index].Err = err
			results[index].Outcome = quorumlog.AppendOutcomeDefinitelyNotWritten
		}
		return
	}
	if len(indexes) == 1 {
		storeAppendSingleOwner(ctx, owner, items, indexes[0], results, lane)
		return
	}
	trailing := lane == commitLaneReplicaTrailing
	if scratch == nil {
		scratch = acquireAppendBatchScratchFor(trailing)
		defer releaseAppendBatchScratch(scratch)
	}
	// Group items by canonical entry in sorted key order using pooled scratch
	// slices instead of per-batch heap allocations.
	var pairs []appendBatchEntryPair
	if cap(scratch.pairs) >= len(indexes) {
		pairs = scratch.pairs[:len(indexes)]
	} else {
		pairs = make([]appendBatchEntryPair, len(indexes), nextPooledAppendSlabCap(len(indexes), maxPooledAppendBatchSlab))
	}
	scratch.pairs = pairs
	// Preparation ownership includes all admitted group items. Actual cohort
	// ownership below still selects only prepared writers/dependent replays.
	var groupObservation rpctrace.CommitObservation
	totalBatchRecords := 0
	for pos, index := range indexes {
		item := &items[index]
		groupObservation = rpctrace.CombineCommitObservations(groupObservation, item.CommitObservation)
		totalBatchRecords += item.recordCount()
		pairs[pos] = appendBatchEntryPair{
			entry: item.Store.log.channelEntry,
			index: index,
			pos:   pos,
		}
	}
	slices.SortFunc(pairs, func(a, b appendBatchEntryPair) int {
		if c := cmp.Compare(a.entry.key, b.entry.key); c != 0 {
			return c
		}
		return cmp.Compare(a.pos, b.pos)
	})
	var spans []appendBatchEntrySpan
	if cap(scratch.spans) >= len(pairs) {
		spans = scratch.spans[:0]
	} else {
		spans = make([]appendBatchEntrySpan, 0, nextPooledAppendSlabCap(len(pairs), maxPooledAppendBatchSlab))
	}
	checkpointCount := 0
	for i := 0; i < len(pairs); {
		e := pairs[i].entry
		start := i
		needCP := false
		for i < len(pairs) && pairs[i].entry == e {
			item := &items[pairs[i].index]
			if item.Committed > 0 || item.Proposal.Version == quorumlog.MQTTSourceProposalManifestVersion {
				needCP = true
			}
			i++
		}
		if needCP {
			checkpointCount++
		}
		spans = append(spans, appendBatchEntrySpan{entry: e, start: start, end: i, needCheckpoint: needCP})
	}
	scratch.spans = spans
	var entries []*channelEntry
	if cap(scratch.entries) >= len(spans) {
		entries = scratch.entries[:len(spans)]
	} else {
		entries = make([]*channelEntry, len(spans), nextPooledAppendSlabCap(len(spans), maxPooledAppendEntrySlices))
	}
	scratch.entries = entries
	var checkpointEntries []*channelEntry
	if checkpointCount > 0 {
		if cap(scratch.checkpointEntries) >= checkpointCount {
			checkpointEntries = scratch.checkpointEntries[:0]
		} else {
			checkpointEntries = make([]*channelEntry, 0, nextPooledAppendSlabCap(checkpointCount, maxPooledAppendEntrySlices))
		}
	}
	for i := range spans {
		entries[i] = spans[i].entry
		if spans[i].needCheckpoint {
			checkpointEntries = append(checkpointEntries, spans[i].entry)
		}
	}
	if checkpointCount > 0 {
		scratch.checkpointEntries = checkpointEntries
	}
	// This wall interval includes lock retries and scheduling, not just blocking.
	locksPhase := groupObservation.BeginStage(rpctrace.StageStoreAppendLocks, nil)
	// Waiting for a busy Channel must not retain an unrelated earlier lock.
	if err := lockCommitEntriesWithoutHoldAndWait(ctx, entries, checkpointEntries); err != nil {
		locksPhase.End(rpctrace.ResultFor(err))
		for _, index := range indexes {
			results[index].Err = err
			results[index].Outcome = quorumlog.AppendOutcomeDefinitelyNotWritten
		}
		return
	}
	locksPhase.End(rpctrace.ResultOK)
	preparePhase := groupObservation.BeginStage(rpctrace.StageStoreAppendPrepare, nil)
	prepareDetail := preparePhase.StorePrepareDetail()
	var lockedFlags []bool
	var lockedCPFlags []bool
	if cap(scratch.lockedFlags) >= len(spans) {
		lockedFlags = scratch.lockedFlags[:len(spans)]
	} else {
		lockedFlags = make([]bool, len(spans), nextPooledAppendSlabCap(len(spans), maxPooledAppendEntrySlices))
	}
	if cap(scratch.lockedCPFlags) >= len(spans) {
		lockedCPFlags = scratch.lockedCPFlags[:len(spans)]
	} else {
		lockedCPFlags = make([]bool, len(spans), nextPooledAppendSlabCap(len(spans), maxPooledAppendEntrySlices))
	}
	scratch.lockedFlags = lockedFlags
	scratch.lockedCPFlags = lockedCPFlags
	for i := range spans {
		lockedFlags[i] = true
		lockedCPFlags[i] = spans[i].needCheckpoint
	}
	defer func() {
		for i := len(spans) - 1; i >= 0; i-- {
			if lockedCPFlags[i] {
				spans[i].entry.checkpointMu.Unlock()
			}
			if lockedFlags[i] {
				spans[i].entry.appendMu.Unlock()
			}
		}
	}()

	// Pack rows, proposals, entry identities, and prepared rows into a pooled
	// batch slab whose ownership transfers into commitOwnership.finalize() so
	// canceled callers never alias an in-flight background commit.
	batchSlab := acquireAppendBatchSlabFor(trailing, totalBatchRecords, len(indexes), len(spans))
	rowSlab := batchSlab.rows
	proposalSlab := batchSlab.proposals
	entrySlab := batchSlab.entries
	preparedRows := batchSlab.preparedRows
	defer func() {
		if batchSlab != nil {
			batchSlab.rows = rowSlab
			batchSlab.proposals = proposalSlab
			batchSlab.entries = entrySlab
			batchSlab.preparedRows = preparedRows
			releaseAppendBatchSlab(batchSlab)
		}
	}()
	var pendingResults []appendBatchPendingResult
	if cap(scratch.pendingResults) >= len(indexes) {
		pendingResults = scratch.pendingResults[:0]
	} else {
		pendingResults = make([]appendBatchPendingResult, 0, nextPooledAppendSlabCap(len(indexes), maxPooledAppendBatchSlab))
	}
	var commitObservation rpctrace.CommitObservation
	for spanIdx := range spans {
		span := &spans[spanIdx]
		entry := span.entry
		groupPairs := pairs[span.start:span.end]
		if err := ctxErr(ctx); err != nil {
			for _, p := range groupPairs {
				results[p.index].Err = err
				results[p.index].Outcome = quorumlog.AppendOutcomeDefinitelyNotWritten
			}
			if lockedCPFlags[spanIdx] {
				entry.checkpointMu.Unlock()
				lockedCPFlags[spanIdx] = false
			}
			entry.appendMu.Unlock()
			lockedFlags[spanIdx] = false
			continue
		}
		frontierDetail := prepareDetail.BeginFrontier()
		physicalLEO, err := items[groupPairs[0].index].Store.log.loadLEOLocked(ctx)
		frontierDetail.End()
		if err != nil {
			err = toChannelError(err)
			for _, p := range groupPairs {
				results[p.index].Err = err
				results[p.index].Outcome = appendOutcomeForPreCommitError(err)
			}
			if lockedCPFlags[spanIdx] {
				entry.checkpointMu.Unlock()
				lockedCPFlags[spanIdx] = false
			}
			entry.appendMu.Unlock()
			lockedFlags[spanIdx] = false
			continue
		}
		virtualLEO := physicalLEO
		totalRecords := 0
		for _, p := range groupPairs {
			totalRecords += items[p.index].recordCount()
		}
		seen := newAppendValidationSeen(totalRecords)
		var stagedCommands map[quorumlog.CommandID]durableProposalRecord
		var stagedLast map[uint64]durableProposalRecord
		var stagedEntries map[uint64]quorumlog.EntryIdentity
		// Small multi-item same-channel spans (<= smallAppendSpanMapThreshold)
		// scan combined.proposals / combined.entries linearly with zero map
		// bucket or indirect value-box allocations; larger spans use pooled maps.
		useStagedMaps := len(groupPairs) > smallAppendSpanMapThreshold
		if useStagedMaps {
			if scratch.stagedCommands == nil {
				scratch.stagedCommands = make(map[quorumlog.CommandID]durableProposalRecord, max(len(groupPairs), 4))
			} else {
				clear(scratch.stagedCommands)
			}
			if scratch.stagedLast == nil {
				scratch.stagedLast = make(map[uint64]durableProposalRecord, max(len(groupPairs), 4))
			} else {
				clear(scratch.stagedLast)
			}
			if scratch.stagedEntries == nil {
				scratch.stagedEntries = make(map[uint64]quorumlog.EntryIdentity, max(totalRecords, 4))
			} else {
				clear(scratch.stagedEntries)
			}
			stagedCommands = scratch.stagedCommands
			stagedLast = scratch.stagedLast
			stagedEntries = scratch.stagedEntries
		}
		spanRowStart := len(rowSlab)
		spanPropStart := len(proposalSlab)
		spanEntryStart := len(entrySlab)
		spanUsesRowSlab := totalRecords > 0 && cap(rowSlab)-spanRowStart >= totalRecords
		spanUsesPropSlab := cap(proposalSlab)-spanPropStart >= len(groupPairs)
		spanUsesEntrySlab := totalRecords > 0 && cap(entrySlab)-spanEntryStart >= totalRecords
		var previousStaged quorumlog.EntryIdentity
		var combined preparedCommitRows
		var (
			promiseLoaded  bool
			promisePresent bool
			promiseErr     error
			promise        AuthorityPromise
			stagedPromise  *AuthorityPromise
		)
		for pos, p := range groupPairs {
			index := p.index
			item := items[index]
			if item.ExactBaseOffset && !promiseLoaded {
				promise, promisePresent, promiseErr = entry.loadAuthorityPromiseLocked()
				promiseLoaded = true
			}
			mode := AppendStrict
			if item.ServerAllocatedMessageIDs {
				mode = AppendServerAllocatedMessageID
			}
			var prepared preparedCommitRows
			var prepareErr error
			var rowsDst []messageRow
			var propsDst []durableProposalRecord
			var entriesDst []quorumlog.EntryIdentity
			itemRecCount := item.recordCount()
			if itemRecCount > 0 {
				if spanUsesRowSlab && cap(rowSlab)-len(rowSlab) >= itemRecCount {
					s := len(rowSlab)
					rowsDst = rowSlab[s : s : s+itemRecCount]
				}
				if spanUsesPropSlab && cap(proposalSlab)-len(proposalSlab) >= 1 {
					s := len(proposalSlab)
					propsDst = proposalSlab[s : s : s+1]
				}
				if spanUsesEntrySlab && cap(entrySlab)-len(entrySlab) >= itemRecCount {
					s := len(entrySlab)
					entriesDst = entrySlab[s : s : s+itemRecCount]
				}
			}
			itemDetail := prepareDetail.BeginItemPrepare()
			writerFence := authorityWriterFence(item, promise, promisePresent, promiseErr)
			if writerFence != nil {
				prepareErr = writerFence
			} else if item.ExactBaseOffset {
				switch {
				case item.ExpectedBaseOffset > virtualLEO:
					prepareErr = &exactAppendGapError{needFrom: virtualLEO + 1}
				case virtualLEO > physicalLEO && item.ExpectedBaseOffset >= physicalLEO && item.ExpectedBaseOffset < virtualLEO:
					prepared, prepareErr = item.Store.prepareStagedExactReplayLocked(
						ctx, item, virtualLEO, stagedCommands, stagedLast, stagedEntries, combined.proposals, combined.entries,
					)
				case item.ExpectedBaseOffset > physicalLEO:
					prepared, prepareErr = item.Store.prepareAdjacentExactAppendLocked(
						ctx, item, previousStaged, mode, &seen, stagedCommands, stagedLast, stagedEntries, combined.proposals, combined.entries,
						rowsDst, propsDst, entriesDst,
					)
				default:
					if len(item.Messages) > 0 {
						prepared, prepareErr = item.Store.prepareExactAppendMessagesInto(
							ctx, item.ExpectedBaseOffset, item.Messages, item.Proposal, item.Committed, mode, &seen,
							rowsDst, propsDst, entriesDst,
						)
					} else {
						prepared, prepareErr = item.Store.prepareExactAppendRecordsInto(
							ctx, item.ExpectedBaseOffset, item.Records, item.Proposal, item.Committed, mode, &seen,
							rowsDst, propsDst, entriesDst,
						)
					}
				}
			} else {
				if item.Committed != 0 {
					prepareErr = channel.ErrInvalidArgument
				} else {
					if len(item.Messages) > 0 {
						prepared, prepareErr = item.Store.prepareAppendMessagesInto(ctx, item.Messages, mode, rowsDst)
					} else {
						prepared, prepareErr = item.Store.prepareAppendRecordsInto(ctx, item.Records, mode, rowsDst)
					}
				}
			}
			itemDetail.End()
			if prepareErr != nil {
				clear(rowsDst[:cap(rowsDst)])
				clear(propsDst[:cap(propsDst)])
				clear(entriesDst[:cap(entriesDst)])
				results[index].Err = prepareErr
				results[index].Outcome = appendOutcomeForPreCommitError(prepareErr)
				var gap *exactAppendGapError
				if errors.As(prepareErr, &gap) {
					results[index].NeedFrom = gap.needFrom
				}
				continue
			}
			rowAdv := false
			propAdv := false
			entryAdv := false
			if len(prepared.rows) > 0 {
				if spanUsesRowSlab && cap(rowsDst) >= len(prepared.rows) && cap(rowSlab)-len(rowSlab) >= len(prepared.rows) &&
					&prepared.rows[0] == &rowSlab[len(rowSlab) : len(rowSlab)+1][0] {
					rowSlab = rowSlab[:len(rowSlab)+len(prepared.rows)]
					rowAdv = true
				}
				if spanUsesPropSlab && len(prepared.proposals) > 0 && cap(propsDst) >= len(prepared.proposals) && cap(proposalSlab)-len(proposalSlab) >= len(prepared.proposals) &&
					&prepared.proposals[0] == &proposalSlab[len(proposalSlab) : len(proposalSlab)+1][0] {
					proposalSlab = proposalSlab[:len(proposalSlab)+len(prepared.proposals)]
					propAdv = true
				}
				if spanUsesEntrySlab && len(prepared.entries) > 0 && cap(entriesDst) >= len(prepared.entries) && cap(entrySlab)-len(entrySlab) >= len(prepared.entries) &&
					&prepared.entries[0] == &entrySlab[len(entrySlab) : len(entrySlab)+1][0] {
					entrySlab = entrySlab[:len(entrySlab)+len(prepared.entries)]
					entryAdv = true
				}
			}
			if !rowAdv && cap(rowsDst) > 0 {
				clear(rowsDst[:cap(rowsDst)])
			}
			if !propAdv && cap(propsDst) > 0 {
				clear(propsDst[:cap(propsDst)])
			}
			if !entryAdv && cap(entriesDst) > 0 {
				clear(entriesDst[:cap(entriesDst)])
			}
			prepared.index = index
			results[index].BaseOffset = prepared.baseOffset
			results[index].LastOffset = prepared.nextLEO
			successOutcome := quorumlog.AppendOutcomeDurable
			if prepared.alreadyDurable {
				successOutcome = quorumlog.AppendOutcomeAlreadyDurable
			}
			if !prepared.hasWrites() && !prepared.dependsOnCommit {
				results[index].Outcome = successOutcome
				continue
			}
			if prepared.hasWrites() {
				if rowAdv && len(combined.rows) > 0 && &combined.rows[0] == &rowSlab[spanRowStart : spanRowStart+1][0] {
					// Contiguous in rowSlab: extend in O(1) without copying.
					combined.rows = rowSlab[spanRowStart:len(rowSlab):len(rowSlab)]
					prepared.rows = nil
				}
				if propAdv && len(combined.proposals) > 0 && &combined.proposals[0] == &proposalSlab[spanPropStart : spanPropStart+1][0] {
					combined.proposals = proposalSlab[spanPropStart:len(proposalSlab):len(proposalSlab)]
					prepared.proposals = nil
				}
				if entryAdv && len(combined.entries) > 0 && &combined.entries[0] == &entrySlab[spanEntryStart : spanEntryStart+1][0] {
					combined.entries = entrySlab[spanEntryStart:len(entrySlab):len(entrySlab)]
					prepared.entries = nil
				}
				if err := mergePreparedCommitRows(&combined, prepared); err != nil {
					results[index] = AppendBatchResult{Outcome: quorumlog.AppendOutcomeDefinitelyNotWritten, Err: err}
					continue
				}
				if writer := item.WriterAuthority; writer != nil && (!promisePresent || writer.Compare(promise) > 0) {
					raised := *writer
					promise, promisePresent, stagedPromise = raised, true, &raised
				}
			}
			pendingResults = append(pendingResults, appendBatchPendingResult{index: index, successOutcome: successOutcome})
			commitObservation = rpctrace.CombineCommitObservations(commitObservation, item.CommitObservation)
			if itemRecCount > 0 && !prepared.alreadyDurable {
				virtualLEO = prepared.nextLEO
				if pos+1 < len(groupPairs) {
					// Register newly staged proposals & entries from combined's tail.
					if useStagedMaps && len(combined.proposals) > 0 {
						lastProp := combined.proposals[len(combined.proposals)-1]
						stagedCommands[lastProp.manifest.CommandID] = lastProp
						stagedLast[lastProp.manifest.LastOffset] = lastProp
					}
					if len(combined.entries) >= itemRecCount {
						tailEntries := combined.entries[len(combined.entries)-itemRecCount:]
						if useStagedMaps {
							for _, stagedEntry := range tailEntries {
								stagedEntries[stagedEntry.Index] = stagedEntry
							}
						}
						previousStaged = tailEntries[len(tailEntries)-1]
					}
				}
			}
		}
		if len(groupPairs) > 1 {
			clear(stagedCommands)
			clear(stagedLast)
			clear(stagedEntries)
		}
		if combined.hasWrites() {
			combined.promise = stagedPromise
			if lockedCPFlags[spanIdx] {
				combined.checkpointLocked = true
			}
			preparedRows = append(preparedRows, combined)
			lockedFlags[spanIdx] = false
			lockedCPFlags[spanIdx] = false
			continue
		}
		if lockedCPFlags[spanIdx] {
			entry.checkpointMu.Unlock()
			lockedCPFlags[spanIdx] = false
		}
		entry.appendMu.Unlock()
		lockedFlags[spanIdx] = false
	}
	// End before ownership/pin/MQTT preparation and Submit. This group-wide
	// result describes preparation, not the business result of every owner.
	if !groupObservation.Empty() {
		prepareResult := rpctrace.ResultOK
		for _, index := range indexes {
			if results[index].Err != nil {
				prepareResult = rpctrace.ResultFor(results[index].Err)
				break
			}
		}
		preparePhase.End(prepareResult)
	}
	scratch.pendingResults = pendingResults
	if len(preparedRows) > 0 {
		batchSlab.rows = rowSlab
		batchSlab.proposals = proposalSlab
		batchSlab.entries = entrySlab
		batchSlab.preparedRows = preparedRows
		handoffSlab := batchSlab
		batchSlab = nil
		commitResult := commitPreparedRowsBatchResultWithSlabs(ctx, owner, preparedRows, lane, nil, handoffSlab, commitObservation)
		commitOutcome := appendOutcomeForCommitResult(commitResult)
		commitErr := toChannelError(commitResult.Err)
		for _, pending := range pendingResults {
			if commitResult.Outcome == commit.OutcomeCommitted {
				results[pending.index].Outcome = pending.successOutcome
				results[pending.index].Err = nil
				continue
			}
			results[pending.index].BaseOffset = 0
			results[pending.index].LastOffset = 0
			results[pending.index].Outcome = commitOutcome
			results[pending.index].Err = commitErr
		}
	}
}

func storeAppendSingleOwner(ctx context.Context, owner *Engine, items []AppendBatchItem, index int, results []AppendBatchResult, lane string) {
	item := items[index]
	entry := item.Store.log.channelEntry
	needCheckpoint := item.Committed > 0 || item.Proposal.Version == quorumlog.MQTTSourceProposalManifestVersion
	var entryBuf [1]*channelEntry
	entryBuf[0] = entry
	var checkpointEntries []*channelEntry
	var checkpointBuf [1]*channelEntry
	if needCheckpoint {
		checkpointBuf[0] = entry
		checkpointEntries = checkpointBuf[:]
	}
	locksPhase := item.CommitObservation.BeginStage(rpctrace.StageStoreAppendLocks, nil)
	if err := lockCommitEntriesWithoutHoldAndWait(ctx, entryBuf[:], checkpointEntries); err != nil {
		locksPhase.End(rpctrace.ResultFor(err))
		results[index].Err = err
		results[index].Outcome = quorumlog.AppendOutcomeDefinitelyNotWritten
		return
	}
	locksPhase.End(rpctrace.ResultOK)
	preparePhase := item.CommitObservation.BeginStage(rpctrace.StageStoreAppendPrepare, nil)
	prepareDetail := preparePhase.StorePrepareDetail()
	lockedAppend := true
	lockedCheckpoint := needCheckpoint
	defer func() {
		if lockedCheckpoint {
			entry.checkpointMu.Unlock()
		}
		if lockedAppend {
			entry.appendMu.Unlock()
		}
	}()

	var prepared preparedCommitRows
	var successOutcome quorumlog.AppendOutcome
	var hasPending bool
	var singleBuf *singleExactAppendBuf
	defer func() {
		releaseSingleExactAppendBuf(singleBuf)
	}()
	if err := ctxErr(ctx); err != nil {
		results[index].Err = err
		results[index].Outcome = quorumlog.AppendOutcomeDefinitelyNotWritten
	} else {
		frontierDetail := prepareDetail.BeginFrontier()
		physicalLEO, err := item.Store.log.loadLEOLocked(ctx)
		frontierDetail.End()
		if err != nil {
			err = toChannelError(err)
			results[index].Err = err
			results[index].Outcome = appendOutcomeForPreCommitError(err)
		} else {
			itemRecCount := item.recordCount()
			seen := newAppendValidationSeen(itemRecCount)
			var (
				promisePresent bool
				promiseErr     error
				promise        AuthorityPromise
			)
			if item.ExactBaseOffset {
				promise, promisePresent, promiseErr = entry.loadAuthorityPromiseLocked()
			}
			mode := AppendStrict
			if item.ServerAllocatedMessageIDs {
				mode = AppendServerAllocatedMessageID
			}
			var prepareErr error
			itemDetail := prepareDetail.BeginItemPrepare()
			writerFence := authorityWriterFence(item, promise, promisePresent, promiseErr)
			if writerFence != nil {
				prepareErr = writerFence
			} else if item.ExactBaseOffset {
				if item.ExpectedBaseOffset > physicalLEO {
					prepareErr = &exactAppendGapError{needFrom: physicalLEO + 1}
				} else if itemRecCount == 1 {
					// Pack single-record rows, proposal, and entry into one pooled struct
					// released only after commitOwnership.finalize() completes.
					singleBuf = acquireSingleExactAppendBuf()
					if len(item.Messages) > 0 {
						prepared, prepareErr = item.Store.prepareExactAppendMessagesInto(
							ctx, item.ExpectedBaseOffset, item.Messages, item.Proposal, item.Committed, mode, &seen,
							singleBuf.rows[:0:1], singleBuf.proposals[:0:1], singleBuf.entries[:0:1],
						)
					} else {
						prepared, prepareErr = item.Store.prepareExactAppendRecordsInto(
							ctx, item.ExpectedBaseOffset, item.Records, item.Proposal, item.Committed, mode, &seen,
							singleBuf.rows[:0:1], singleBuf.proposals[:0:1], singleBuf.entries[:0:1],
						)
					}
				} else if len(item.Messages) > 0 {
					prepared, prepareErr = item.Store.prepareExactAppendMessagesInto(
						ctx, item.ExpectedBaseOffset, item.Messages, item.Proposal, item.Committed, mode, &seen,
						nil, nil, nil,
					)
				} else {
					prepared, prepareErr = item.Store.prepareExactAppendRecordsLocked(
						ctx, item.ExpectedBaseOffset, item.Records, item.Proposal, item.Committed, mode, &seen,
					)
				}
			} else {
				if item.Committed != 0 {
					prepareErr = channel.ErrInvalidArgument
				} else if itemRecCount == 1 {
					singleBuf = acquireSingleExactAppendBuf()
					if len(item.Messages) > 0 {
						prepared, prepareErr = item.Store.prepareAppendMessagesInto(ctx, item.Messages, mode, singleBuf.rows[:0:1])
					} else {
						prepared, prepareErr = item.Store.prepareAppendRecordsInto(ctx, item.Records, mode, singleBuf.rows[:0:1])
					}
				} else if len(item.Messages) > 0 {
					prepared, prepareErr = item.Store.prepareAppendMessagesInto(ctx, item.Messages, mode, nil)
				} else {
					prepared, prepareErr = item.Store.prepareAppendRecordsLocked(ctx, item.Records, mode)
				}
			}
			itemDetail.End()
			if prepareErr != nil {
				results[index].Err = prepareErr
				results[index].Outcome = appendOutcomeForPreCommitError(prepareErr)
				var gap *exactAppendGapError
				if errors.As(prepareErr, &gap) {
					results[index].NeedFrom = gap.needFrom
				}
			} else {
				prepared.index = index
				results[index].BaseOffset = prepared.baseOffset
				results[index].LastOffset = prepared.nextLEO
				successOutcome = quorumlog.AppendOutcomeDurable
				if prepared.alreadyDurable {
					successOutcome = quorumlog.AppendOutcomeAlreadyDurable
				}
				if !prepared.hasWrites() && !prepared.dependsOnCommit {
					results[index].Outcome = successOutcome
				} else {
					if prepared.hasWrites() {
						if writer := item.WriterAuthority; writer != nil && (!promisePresent || writer.Compare(promise) > 0) {
							raised := *writer
							prepared.promise = &raised
						}
						prepared.checkpointLocked = lockedCheckpoint
						lockedAppend = false
						lockedCheckpoint = false
					}
					hasPending = true
				}
			}
		}
	}
	if !item.CommitObservation.Empty() {
		prepareResult := rpctrace.ResultOK
		if results[index].Err != nil {
			prepareResult = rpctrace.ResultFor(results[index].Err)
		}
		preparePhase.End(prepareResult)
	}
	if !hasPending || !prepared.hasWrites() {
		return
	}
	var preparedBuf [1]preparedCommitRows
	preparedBuf[0] = prepared
	handoffSingle := singleBuf
	singleBuf = nil
	commitResult := commitPreparedRowsBatchResultWithSlabs(ctx, owner, preparedBuf[:], lane, handoffSingle, nil, item.CommitObservation)
	if commitResult.Outcome == commit.OutcomeCommitted {
		results[index].Outcome = successOutcome
		results[index].Err = nil
		return
	}
	results[index].BaseOffset = 0
	results[index].LastOffset = 0
	results[index].Outcome = appendOutcomeForCommitResult(commitResult)
	results[index].Err = toChannelError(commitResult.Err)
}

func mergePreparedCommitRows(target *preparedCommitRows, item preparedCommitRows) error {
	if target == nil || item.store == nil {
		return channel.ErrInvalidArgument
	}
	if target.store == nil {
		target.store = item.store
		target.baseOffset = item.baseOffset
	}
	if target.store.log == nil || item.store.log == nil ||
		target.store.log.channelEntry != item.store.log.channelEntry {
		return channel.ErrInvalidArgument
	}
	if len(target.rows) == 0 {
		target.rows = item.rows
	} else {
		target.rows = append(target.rows, item.rows...)
	}
	if len(target.proposals) == 0 {
		target.proposals = item.proposals
	} else {
		target.proposals = append(target.proposals, item.proposals...)
	}
	if len(target.entries) == 0 {
		target.entries = item.entries
	} else {
		target.entries = append(target.entries, item.entries...)
	}
	target.checkpointLocked = target.checkpointLocked || item.checkpointLocked
	if item.hasCheckpoint && (!target.hasCheckpoint || item.checkpoint.HW > target.checkpoint.HW) {
		target.checkpoint = item.checkpoint
		target.hasCheckpoint = true
	}
	target.nextLEO = max(target.nextLEO, item.nextLEO)
	return nil
}

func appendOutcomeForPreCommitError(err error) quorumlog.AppendOutcome {
	if errors.Is(err, channel.ErrCorruptState) || errors.Is(err, dberrors.ErrCorruptState) || errors.Is(err, dberrors.ErrConflict) {
		return quorumlog.AppendOutcomeConflict
	}
	return quorumlog.AppendOutcomeDefinitelyNotWritten
}

func appendOutcomeForCommitResult(result commit.SubmitResult) quorumlog.AppendOutcome {
	switch result.Outcome {
	case commit.OutcomeCommitted:
		return quorumlog.AppendOutcomeDurable
	case commit.OutcomeDefinitelyNotCommitted:
		return appendOutcomeForPreCommitError(result.Err)
	default:
		return quorumlog.AppendOutcomeUnknown
	}
}

// Read returns compatibility records after from offset.
func (s *ChannelStore) Read(from uint64, maxBytes int) ([]channel.Record, error) {
	if err := s.beginUse(); err != nil {
		return nil, err
	}
	defer s.endUse()
	if maxBytes <= 0 || from == math.MaxUint64 {
		return nil, nil
	}
	rows, err := s.log.readRows(context.Background(), from+1, 0, ReadOptions{MaxBytes: maxBytes})
	if err != nil {
		return nil, toChannelError(err)
	}
	return recordsFromRows(rows)
}

// ReadOffsets returns offset-addressed records in ascending order.
func (s *ChannelStore) ReadOffsets(fromOffset uint64, limit int, maxBytes int) ([]LogRecord, error) {
	if err := s.beginUse(); err != nil {
		return nil, err
	}
	defer s.endUse()
	return readOffsetRecords(s.log, fromOffset, limit, maxBytes, false)
}

// ReadOffsetsReverse returns offset-addressed records in descending order.
func (s *ChannelStore) ReadOffsetsReverse(fromOffset uint64, limit int, maxBytes int) ([]LogRecord, error) {
	if err := s.beginUse(); err != nil {
		return nil, err
	}
	defer s.endUse()
	return readOffsetRecords(s.log, fromOffset, limit, maxBytes, true)
}

func readOffsetRecords(log *ChannelLog, fromOffset uint64, limit int, maxBytes int, reverse bool) ([]LogRecord, error) {
	if limit <= 0 || maxBytes <= 0 || (!reverse && fromOffset == math.MaxUint64) {
		return nil, nil
	}
	var (
		rows []messageRow
		err  error
	)
	if reverse {
		fromSeq := uint64(0)
		if fromOffset < math.MaxUint64 {
			fromSeq = fromOffset + 1
		}
		rows, err = log.readRowsReverse(context.Background(), fromSeq, ReadOptions{Limit: limit, MaxBytes: maxBytes})
	} else {
		rows, err = log.readRows(context.Background(), fromOffset+1, 0, ReadOptions{Limit: limit, MaxBytes: maxBytes})
	}
	if err != nil {
		return nil, toChannelError(err)
	}
	records := make([]LogRecord, 0, len(rows))
	for _, row := range rows {
		record, err := compatibilityRecordFromRow(row)
		if err != nil {
			return nil, err
		}
		records = append(records, LogRecord{Offset: row.MessageSeq - 1, Payload: record.Payload})
	}
	return records, nil
}

func readOffsetRecordsRaw(db *MessageDB, key ChannelKey, fromOffset uint64, limit int, maxBytes int, reverse bool) ([]LogRecord, error) {
	if limit <= 0 || maxBytes <= 0 || (!reverse && fromOffset == math.MaxUint64) {
		return nil, nil
	}
	var (
		rows []messageRow
		err  error
	)
	if reverse {
		maxSeq := uint64(0)
		if fromOffset < math.MaxUint64 {
			maxSeq = fromOffset + 1
		}
		all, readErr := readRowsRaw(context.Background(), db, key, 1, maxSeq, ReadOptions{})
		if readErr != nil {
			return nil, toChannelError(readErr)
		}
		rows = make([]messageRow, 0, boundedCapacity(len(all), limit))
		totalBytes := 0
		for i := len(all) - 1; i >= 0; i-- {
			row := all[i]
			if len(rows) > 0 && totalBytes+len(row.Payload)+len(row.PublicationMetadata) > maxBytes {
				break
			}
			rows = append(rows, row)
			totalBytes += len(row.Payload) + len(row.PublicationMetadata)
			if len(rows) == limit {
				break
			}
		}
	} else {
		rows, err = readRowsRaw(context.Background(), db, key, fromOffset+1, 0, ReadOptions{Limit: limit, MaxBytes: maxBytes})
		if err != nil {
			return nil, toChannelError(err)
		}
	}
	records := make([]LogRecord, 0, len(rows))
	for _, row := range rows {
		record, err := compatibilityRecordFromRow(row)
		if err != nil {
			return nil, err
		}
		records = append(records, LogRecord{Offset: row.MessageSeq - 1, Payload: record.Payload})
	}
	return records, nil
}

// LEO returns the durable log end offset.
func (s *ChannelStore) LEO() uint64 {
	leo, err := s.LEOWithError()
	if err != nil {
		return 0
	}
	return leo
}

// LEOWithError returns the durable log end offset and surfaces corrupt state.
func (s *ChannelStore) LEOWithError() (uint64, error) {
	if err := s.beginUse(); err != nil {
		return 0, err
	}
	defer s.endUse()
	leo, err := s.log.loadLEO(context.Background())
	if err != nil {
		return 0, toChannelError(err)
	}
	return leo, nil
}

// LoadDurableFrontier reads the exact proposal and entry identity at the
// durable local tail under the canonical append/checkpoint locks.
func (s *ChannelStore) LoadDurableFrontier(ctx context.Context) (DurableFrontier, error) {
	recovery, err := s.LoadDurableRecovery(ctx, nil)
	return recovery.DurableFrontier, err
}

// LoadDurableRecovery reads one exact frontier plus requested entry identities
// under the canonical append/checkpoint locks.
func (s *ChannelStore) LoadDurableRecovery(ctx context.Context, indexes []uint64) (DurableRecoveryState, error) {
	if ctx == nil {
		return DurableRecoveryState{}, channel.ErrInvalidArgument
	}
	if err := s.beginUse(); err != nil {
		return DurableRecoveryState{}, err
	}
	defer s.endUse()
	if err := ctx.Err(); err != nil {
		return DurableRecoveryState{}, err
	}
	s.log.appendMu.Lock()
	defer s.log.appendMu.Unlock()
	s.log.checkpointMu.Lock()
	defer s.log.checkpointMu.Unlock()

	leo, err := s.log.loadLEOLocked(ctx)
	if err != nil {
		return DurableRecoveryState{}, toChannelError(err)
	}
	result := DurableRecoveryState{
		DurableFrontier: DurableFrontier{LEO: leo},
		Entries:         make([]DurableEntryProbe, len(indexes)),
	}
	checkpoint, present, err := s.log.loadCheckpoint(ctx)
	if err != nil {
		return DurableRecoveryState{}, toChannelError(err)
	}
	if present {
		if checkpoint.HW > leo {
			return DurableRecoveryState{}, channel.ErrCorruptState
		}
		result.Committed = checkpoint.HW
	}
	if leo > 0 {
		proposal, present, err := loadDurableProposalPairByLast(s.log.db.engine, s.log.key, leo)
		if err != nil {
			return DurableRecoveryState{}, toChannelError(err)
		}
		if !present {
			return DurableRecoveryState{}, channel.ErrCorruptState
		}
		entry, present, err := loadDurableEntryIdentityFrom(s.log.db.engine, s.log.key, leo)
		if err != nil {
			return DurableRecoveryState{}, toChannelError(err)
		}
		manifest := proposal.manifest
		if !present || manifest.LastOffset != leo || manifest.Digest != entry.Digest ||
			manifest.ChannelEpoch != entry.ChannelEpoch || manifest.LeaderTerm != entry.LeaderTerm ||
			manifest.FenceVersion != entry.FenceVersion || manifest.CommandID != entry.CommandID {
			return DurableRecoveryState{}, channel.ErrCorruptState
		}
		result.Manifest = manifest
		result.TailIdentity = entry
	}
	for position, index := range indexes {
		if index == 0 {
			return DurableRecoveryState{}, channel.ErrInvalidArgument
		}
		probe := DurableEntryProbe{Index: index}
		if index <= leo {
			identity, present, err := loadDurableEntryIdentityFrom(s.log.db.engine, s.log.key, index)
			if err != nil {
				return DurableRecoveryState{}, toChannelError(err)
			}
			if !present || identity.Index != index {
				return DurableRecoveryState{}, channel.ErrCorruptState
			}
			probe.Present = true
			probe.Identity = identity
		}
		result.Entries[position] = probe
	}
	return result, nil
}

// Truncate removes message rows after to while preserving retention state.
func (s *ChannelStore) Truncate(to uint64) error {
	if err := s.beginUse(); err != nil {
		return err
	}
	defer s.endUse()
	return s.truncateLocked(context.Background(), to, false)
}

// Sync preserves the legacy fsync hook. Mutations already commit durably.
func (s *ChannelStore) Sync() error {
	if err := s.beginUse(); err != nil {
		return err
	}
	s.endUse()
	return nil
}

// GetMessageBySeq loads one message by sequence.
func (s *ChannelStore) GetMessageBySeq(seq uint64) (channel.Message, bool, error) {
	if err := s.beginUse(); err != nil {
		return channel.Message{}, false, err
	}
	defer s.endUse()
	row, ok, err := s.log.getRowBySeq(context.Background(), seq)
	if err != nil || !ok {
		return channel.Message{}, ok, toChannelError(err)
	}
	return channelMessageFromRow(row), true, nil
}

// GetMessageByMessageID loads one message through the message_id index.
func (s *ChannelStore) GetMessageByMessageID(messageID uint64) (channel.Message, bool, error) {
	if err := s.beginUse(); err != nil {
		return channel.Message{}, false, err
	}
	defer s.endUse()
	seq, ok, err := s.log.lookupMessageIDSeq(context.Background(), messageID)
	if err != nil || !ok {
		return channel.Message{}, ok, toChannelError(err)
	}
	row, ok, err := s.log.getRowBySeq(context.Background(), seq)
	if err != nil || !ok {
		return channel.Message{}, ok, toChannelError(err)
	}
	if row.MessageID != messageID {
		return channel.Message{}, false, channel.ErrCorruptState
	}
	return channelMessageFromRow(row), true, nil
}

// CountOrdinaryMessages counts committed positions excluding SyncOnce records.
func (s *ChannelStore) CountOrdinaryMessages(ctx context.Context, after, through uint64) (uint64, error) {
	if err := s.beginUse(); err != nil {
		return 0, err
	}
	defer s.endUse()
	count, err := s.log.CountOrdinaryMessages(ctx, after, through)
	return count, toChannelError(err)
}

// GetLastSenderMessageSeq returns the latest indexed sender sequence through
// the caller's committed high-water boundary.
func (s *ChannelStore) GetLastSenderMessageSeq(ctx context.Context, fromUID string, throughSeq uint64) (uint64, bool, error) {
	if s == nil || s.log == nil {
		return 0, false, channel.ErrInvalidArgument
	}
	seq, ok, err := s.log.GetLastSenderMessageSeq(ctx, fromUID, throughSeq)
	return seq, ok, toChannelError(err)
}

// ListMessagesBySeq scans persisted messages by sequence while preserving caller cancellation.
func (s *ChannelStore) ListMessagesBySeq(ctx context.Context, fromSeq uint64, limit int, maxBytes int, reverse bool) ([]channel.Message, error) {
	messages := make([]channel.Message, 0, boundedCapacity(16, limit))
	if err := s.VisitMessagesBySeq(ctx, fromSeq, 0, 0, limit, maxBytes, reverse, func(msg channel.Message) bool {
		messages = append(messages, msg)
		return true
	}); err != nil {
		return nil, err
	}
	return messages, nil
}

// VisitMessagesBySeq streams persisted messages directly into visit without
// allocating intermediate []messageRow or []channel.Message slices.
func (s *ChannelStore) VisitMessagesBySeq(
	ctx context.Context,
	fromSeq uint64,
	minSeq uint64,
	maxSeq uint64,
	limit int,
	maxBytes int,
	reverse bool,
	visit func(channel.Message) bool,
) error {
	if err := s.beginUse(); err != nil {
		return err
	}
	defer s.endUse()
	var rowPrefix []byte
	if s.log.appendKeyCache != nil {
		rowPrefix = s.log.appendKeyCache.rowPrefix
	}
	opts := ReadOptions{Limit: limit, MaxBytes: maxBytes}
	if reverse {
		if fromSeq == 0 {
			s.log.appendMu.Lock()
			leo, err := s.log.loadLEOLocked(ctx)
			s.log.appendMu.Unlock()
			if err != nil {
				return toChannelError(err)
			}
			fromSeq = leo
		}
		err := scanMessageRowsReverseRaw(ctx, s.log.db, s.log.key, rowPrefix, s.id.ID, fromSeq, minSeq, opts, func(row messageRow) bool {
			return visit(channelMessageFromOwnedRow(row))
		})
		return toChannelError(err)
	}
	if fromSeq == 0 {
		fromSeq = 1
	}
	if minSeq > 0 && fromSeq < minSeq {
		fromSeq = minSeq
	}
	err := scanMessageRowsForwardRaw(ctx, s.log.db, s.log.key, rowPrefix, s.id.ID, fromSeq, maxSeq, opts, func(row messageRow) bool {
		return visit(channelMessageFromOwnedRow(row))
	})
	return toChannelError(err)
}

// VisitMessagesBySeqWithCMN streams persisted messages with deferred raw
// ClientMsgNo bytes (valid only during the callback) so slice-building callers
// can pack ClientMsgNo strings into one immutable string chunk.
func (s *ChannelStore) VisitMessagesBySeqWithCMN(
	ctx context.Context,
	fromSeq uint64,
	minSeq uint64,
	maxSeq uint64,
	limit int,
	maxBytes int,
	reverse bool,
	visit func(channel.Message, []byte) bool,
) error {
	if err := s.beginUse(); err != nil {
		return err
	}
	defer s.endUse()
	var rowPrefix []byte
	if s.log.appendKeyCache != nil {
		rowPrefix = s.log.appendKeyCache.rowPrefix
	}
	opts := ReadOptions{Limit: limit, MaxBytes: maxBytes}
	if reverse {
		if fromSeq == 0 {
			s.log.appendMu.Lock()
			leo, err := s.log.loadLEOLocked(ctx)
			s.log.appendMu.Unlock()
			if err != nil {
				return toChannelError(err)
			}
			fromSeq = leo
		}
		err := scanMessageRowsReverseRawDeferred(ctx, s.log.db, s.log.key, rowPrefix, s.id.ID, fromSeq, minSeq, opts, false, func(row messageRow, def deferredRowStrings) bool {
			return visit(channelMessageFromOwnedRow(row), def.clientMsgNo)
		})
		return toChannelError(err)
	}
	if fromSeq == 0 {
		fromSeq = 1
	}
	if minSeq > 0 && fromSeq < minSeq {
		fromSeq = minSeq
	}
	err := scanMessageRowsForwardRawDeferred(ctx, s.log.db, s.log.key, rowPrefix, s.id.ID, fromSeq, maxSeq, opts, false, func(row messageRow, def deferredRowStrings) bool {
		return visit(channelMessageFromOwnedRow(row), def.clientMsgNo)
	})
	return toChannelError(err)
}

// VisitMessagesBySeqDeferred streams persisted messages with deferred raw
// ClientMsgNo and unmatched FromUID bytes (valid only during the callback) so
// slice-building callers can pack both fields into one immutable string chunk.
func (s *ChannelStore) VisitMessagesBySeqDeferred(
	ctx context.Context,
	fromSeq uint64,
	minSeq uint64,
	maxSeq uint64,
	limit int,
	maxBytes int,
	reverse bool,
	visit func(channel.Message, []byte, []byte) bool,
) error {
	if err := s.beginUse(); err != nil {
		return err
	}
	defer s.endUse()
	var rowPrefix []byte
	if s.log.appendKeyCache != nil {
		rowPrefix = s.log.appendKeyCache.rowPrefix
	}
	opts := ReadOptions{Limit: limit, MaxBytes: maxBytes}
	if reverse {
		if fromSeq == 0 {
			s.log.appendMu.Lock()
			leo, err := s.log.loadLEOLocked(ctx)
			s.log.appendMu.Unlock()
			if err != nil {
				return toChannelError(err)
			}
			fromSeq = leo
		}
		err := scanMessageRowsReverseRawDeferred(ctx, s.log.db, s.log.key, rowPrefix, s.id.ID, fromSeq, minSeq, opts, true, func(row messageRow, def deferredRowStrings) bool {
			return visit(channelMessageFromOwnedRow(row), def.clientMsgNo, def.fromUID)
		})
		return toChannelError(err)
	}
	if fromSeq == 0 {
		fromSeq = 1
	}
	if minSeq > 0 && fromSeq < minSeq {
		fromSeq = minSeq
	}
	err := scanMessageRowsForwardRawDeferred(ctx, s.log.db, s.log.key, rowPrefix, s.id.ID, fromSeq, maxSeq, opts, true, func(row messageRow, def deferredRowStrings) bool {
		return visit(channelMessageFromOwnedRow(row), def.clientMsgNo, def.fromUID)
	})
	return toChannelError(err)
}

// ListMessagesByClientMsgNo scans one client_msg_no page in descending sequence order.
func (s *ChannelStore) ListMessagesByClientMsgNo(clientMsgNo string, beforeSeq uint64, limit int) ([]channel.Message, uint64, bool, error) {
	if err := s.beginUse(); err != nil {
		return nil, 0, false, err
	}
	defer s.endUse()
	page, err := s.log.listByClientMsgNo(context.Background(), clientMsgNo, beforeSeq, limit)
	if err != nil {
		return nil, 0, false, toChannelError(err)
	}
	messages := make([]channel.Message, 0, len(page.Messages))
	for _, msg := range page.Messages {
		row, ok, err := s.log.getRowBySeq(context.Background(), msg.MessageSeq)
		if err != nil || !ok {
			return nil, 0, false, toChannelError(err)
		}
		messages = append(messages, channelMessageFromRow(row))
	}
	return messages, page.NextBeforeSeq, page.HasMore, nil
}

// LookupIdempotency loads a durable idempotency hit.
func (s *ChannelStore) LookupIdempotency(key channel.IdempotencyKey) (channel.IdempotencyEntry, uint64, bool, error) {
	if err := s.beginUse(); err != nil {
		return channel.IdempotencyEntry{}, 0, false, err
	}
	defer s.endUse()
	if err := validateCompatIdempotencyKey(s.id, key); err != nil {
		return channel.IdempotencyEntry{}, 0, false, err
	}
	hit, ok, err := s.log.lookupIdempotency(context.Background(), IdempotencyKey{FromUID: key.FromUID, ClientMsgNo: key.ClientMsgNo})
	if err != nil || !ok {
		return channel.IdempotencyEntry{}, 0, ok, toChannelError(err)
	}
	return channel.IdempotencyEntry{MessageID: hit.MessageID, MessageSeq: hit.MessageSeq, Offset: hit.Offset}, hit.PayloadHash, true, nil
}

// LookupWillIdempotency verifies a server-domain identity against its original
// row. Legacy row-free reservation APIs cannot create entries in this domain.
func (s *ChannelStore) LookupWillIdempotency(ctx context.Context, fromUID, serverKey string) (channel.IdempotencyEntry, uint64, bool, error) {
	if err := s.beginUse(); err != nil {
		return channel.IdempotencyEntry{}, 0, false, err
	}
	defer s.endUse()
	hit, ok, err := s.log.lookupIdempotency(ctx, IdempotencyKey{FromUID: fromUID, ServerWillKey: serverKey})
	if err != nil || !ok {
		return channel.IdempotencyEntry{}, 0, ok, toChannelError(err)
	}
	return channel.IdempotencyEntry{MessageID: hit.MessageID, MessageSeq: hit.MessageSeq, Offset: hit.Offset}, hit.PayloadHash, true, nil
}

// LoadDurableProposal returns one exact proposal while holding the canonical
// Channel append lock so its manifest and rows form one stable view.
func (s *ChannelStore) LoadDurableProposal(ctx context.Context, commandID quorumlog.CommandID, maxRecords int, maxBytes int) (DurableProposal, bool, error) {
	if ctx == nil || commandID == (quorumlog.CommandID{}) || maxRecords <= 0 || maxBytes <= 0 {
		return DurableProposal{}, false, channel.ErrInvalidArgument
	}
	if err := s.beginUse(); err != nil {
		return DurableProposal{}, false, err
	}
	defer s.endUse()
	if err := ctx.Err(); err != nil {
		return DurableProposal{}, false, err
	}
	s.log.appendMu.Lock()
	defer s.log.appendMu.Unlock()
	proposal, present, err := s.loadDurableProposalByCommand(commandID)
	if err != nil || !present {
		return DurableProposal{}, present, toChannelError(err)
	}
	count := proposal.manifest.LastOffset - proposal.manifest.BaseOffset
	if count > uint64(maxRecords) {
		return DurableProposal{}, false, channel.ErrBackpressured
	}
	rows := make([]messageRow, 0, count)
	used := 0
	for index := proposal.manifest.BaseOffset + 1; index <= proposal.manifest.LastOffset; index++ {
		row, ok, loadErr := s.log.getRowBySeq(ctx, index)
		if loadErr != nil {
			return DurableProposal{}, false, toChannelError(loadErr)
		}
		if !ok {
			return DurableProposal{}, false, channel.ErrCorruptState
		}
		identity, identityPresent, identityErr := loadDurableEntryIdentityFrom(s.log.db.engine, s.log.key, index)
		if identityErr != nil {
			return DurableProposal{}, false, toChannelError(identityErr)
		}
		if !identityPresent || identity.CommandID != commandID || identity.Index != index {
			return DurableProposal{}, false, channel.ErrCorruptState
		}
		rowBytes := 96 + len(row.FromUID) + len(row.ClientMsgNo) + len(row.Payload) + len(row.PublicationMetadata)
		if rowBytes > maxBytes-used {
			return DurableProposal{}, false, channel.ErrBackpressured
		}
		used += rowBytes
		rows = append(rows, row)
	}
	records, err := recordsFromRows(rows)
	if err != nil {
		return DurableProposal{}, false, err
	}
	for index := range records {
		records[index].Epoch = proposal.manifest.ChannelEpoch
	}
	return DurableProposal{Manifest: proposal.manifest, Records: records}, true, nil
}

// PutIdempotency stores a legacy idempotency entry without requiring a message row.
func (s *ChannelStore) PutIdempotency(key channel.IdempotencyKey, entry channel.IdempotencyEntry) error {
	if err := s.beginUse(); err != nil {
		return err
	}
	defer s.endUse()
	if err := validateCompatIdempotencyKey(s.id, key); err != nil {
		return err
	}
	s.log.appendMu.Lock()
	defer s.log.appendMu.Unlock()
	value, err := encodeIdempotencyIndexValue(messageRow{
		MessageSeq:  entry.MessageSeq,
		MessageID:   entry.MessageID,
		FromUID:     key.FromUID,
		ClientMsgNo: key.ClientMsgNo,
	})
	if err != nil {
		return toChannelError(err)
	}
	storageKey := encodeMessageIdempotencyIndexKey(s.log.key, key.FromUID, key.ClientMsgNo)
	if s.log.idempotencyMembershipLoaded {
		// Adding before commit can only create a false positive if commit fails.
		s.log.idempotencyMembership.add(storageKey)
	}
	batch := s.log.db.engine.NewBatch()
	defer batch.Close()
	if err := batch.Set(storageKey, value); err != nil {
		return toChannelError(err)
	}
	if err := s.log.stageCatalog(batch); err != nil {
		return toChannelError(err)
	}
	return toChannelError(batch.Commit(true))
}

// GetIdempotency loads a legacy idempotency entry without materializing the row.
func (s *ChannelStore) GetIdempotency(key channel.IdempotencyKey) (channel.IdempotencyEntry, bool, error) {
	if err := s.beginUse(); err != nil {
		return channel.IdempotencyEntry{}, false, err
	}
	defer s.endUse()
	if err := validateCompatIdempotencyKey(s.id, key); err != nil {
		return channel.IdempotencyEntry{}, false, err
	}
	value, ok, err := s.log.db.engine.Get(encodeMessageIdempotencyIndexKey(s.log.key, key.FromUID, key.ClientMsgNo))
	if err != nil || !ok {
		return channel.IdempotencyEntry{}, ok, toChannelError(err)
	}
	hit, err := decodeIdempotencyIndexValue(value)
	if err != nil {
		return channel.IdempotencyEntry{}, false, toChannelError(err)
	}
	return channel.IdempotencyEntry{MessageID: hit.MessageID, MessageSeq: hit.MessageSeq, Offset: hit.Offset}, true, nil
}

func validateCompatIdempotencyKey(id channel.ChannelID, key channel.IdempotencyKey) error {
	if key.ChannelID != id || key.FromUID == "" || key.ClientMsgNo == "" {
		return channel.ErrInvalidArgument
	}
	return nil
}

// StoreApplyFetch stores fetched records and optional checkpoint.
func (s *ChannelStore) StoreApplyFetch(req channel.ApplyFetchStoreRequest) (uint64, error) {
	return s.applyFetchedRecords(context.Background(), req, nil, AppendStrict)
}

// StoreApplyFetchWithEpoch stores fetched records, checkpoint, and epoch history together.
func (s *ChannelStore) StoreApplyFetchWithEpoch(req channel.ApplyFetchStoreRequest, epochPoint *channel.EpochPoint) (uint64, error) {
	return s.applyFetchedRecords(context.Background(), req, epochPoint, AppendStrict)
}

// StoreApplyFetchTrusted stores fetched records without existing-index reads.
func (s *ChannelStore) StoreApplyFetchTrusted(req channel.ApplyFetchStoreRequest) (uint64, error) {
	return s.applyFetchedRecords(context.Background(), req, nil, AppendTrustedContiguous)
}

// StoreApplyFetchTrustedWithEpoch is the trusted epoch-aware apply variant.
func (s *ChannelStore) StoreApplyFetchTrustedWithEpoch(req channel.ApplyFetchStoreRequest, epochPoint *channel.EpochPoint) (uint64, error) {
	return s.applyFetchedRecords(context.Background(), req, epochPoint, AppendTrustedContiguous)
}

func (s *ChannelStore) applyFetchedRecords(ctx context.Context, req channel.ApplyFetchStoreRequest, epochPoint *channel.EpochPoint, mode AppendMode) (uint64, error) {
	if err := s.beginUse(); err != nil {
		return 0, err
	}
	defer s.endUse()
	if err := ctxErr(ctx); err != nil {
		return 0, err
	}
	s.log.appendMu.Lock()
	checkpointLocked := req.Checkpoint != nil || req.CheckpointHW != nil
	if checkpointLocked {
		s.log.checkpointMu.Lock()
	}

	prepared, err := s.prepareApplyFetchedRecordsLocked(ctx, req, epochPoint, mode)
	if err != nil {
		if checkpointLocked {
			s.log.checkpointMu.Unlock()
		}
		s.log.appendMu.Unlock()
		return 0, err
	}
	if !prepared.hasWrites() {
		if checkpointLocked {
			s.log.checkpointMu.Unlock()
		}
		s.log.appendMu.Unlock()
		return prepared.nextLEO, nil
	}
	if err := s.commitPreparedRowsBatch(ctx, []preparedCommitRows{prepared}, commitLaneFollowerApply); err != nil {
		return 0, err
	}
	return prepared.nextLEO, nil
}

// StoreApplyFetchTrustedBatch applies caller-validated follower records for multiple channels in one commit request when possible.
func StoreApplyFetchTrustedBatch(ctx context.Context, items []ApplyFetchBatchItem) []ApplyFetchBatchResult {
	results := make([]ApplyFetchBatchResult, len(items))
	if len(items) == 0 {
		return results
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctxErr(ctx); err != nil {
		for i := range results {
			results[i].Err = err
		}
		return results
	}
	activeStores := make(map[*ChannelStore]struct{}, len(items))
	defer func() {
		for store := range activeStores {
			store.log.endUse()
		}
	}()
	indexesByEntry := make(map[*channelEntry][]int, len(items))
	for i, item := range items {
		if item.Store == nil || item.Store.log == nil || item.Store.log.channelEntry == nil {
			results[i].Err = channel.ErrInvalidArgument
			continue
		}
		indexesByEntry[item.Store.log.channelEntry] = append(indexesByEntry[item.Store.log.channelEntry], i)
	}
	for _, indexes := range indexesByEntry {
		if len(indexes) <= 1 {
			continue
		}
		for _, index := range indexes {
			results[index].Err = channel.ErrInvalidArgument
		}
	}
	for i, item := range items {
		if results[i].Err != nil {
			continue
		}
		if err := item.Store.validate(); err != nil {
			results[i].Err = err
			continue
		}
		if _, ok := activeStores[item.Store]; !ok {
			if err := item.Store.log.beginUse(); err != nil {
				results[i].Err = toChannelError(err)
				continue
			}
			activeStores[item.Store] = struct{}{}
		}
	}
	groups := make([]batchOwnerGroup, 0)
	groupByOwner := make(map[*Engine]int)
	for index, item := range items {
		if results[index].Err != nil {
			continue
		}
		owner := item.Store.engine
		groupIndex, ok := groupByOwner[owner]
		if !ok {
			groupIndex = len(groups)
			groupByOwner[owner] = groupIndex
			groups = append(groups, batchOwnerGroup{owner: owner})
		}
		groups[groupIndex].indexes = append(groups[groupIndex].indexes, index)
	}
	if len(groups) == 0 {
		return results
	}
	for _, group := range groups {
		if err := ctxErr(ctx); err != nil {
			for _, index := range group.indexes {
				results[index].Err = err
			}
			continue
		}
		storeApplyFetchBatchOwner(ctx, group.owner, items, group.indexes, results)
	}
	return results
}

// StoreCheckpointHWMonotonicBatch advances checkpoint high watermarks without taking foreground append locks.
func StoreCheckpointHWMonotonicBatch(ctx context.Context, items []CheckpointHWBatchItem) []CheckpointHWBatchResult {
	results := make([]CheckpointHWBatchResult, len(items))
	if len(items) == 0 {
		return results
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctxErr(ctx); err != nil {
		for i := range results {
			results[i].Err = err
		}
		return results
	}
	activeStores := make(map[*ChannelStore]struct{}, len(items))
	defer func() {
		for store := range activeStores {
			store.log.endUse()
		}
	}()
	indexesByEntry := make(map[*channelEntry][]int, len(items))
	for i, item := range items {
		if item.Store == nil || item.Store.log == nil || item.Store.log.channelEntry == nil {
			results[i].Err = channel.ErrInvalidArgument
			continue
		}
		indexesByEntry[item.Store.log.channelEntry] = append(indexesByEntry[item.Store.log.channelEntry], i)
	}
	for _, indexes := range indexesByEntry {
		if len(indexes) <= 1 {
			continue
		}
		for _, index := range indexes {
			results[index].Err = channel.ErrInvalidArgument
		}
	}
	for i, item := range items {
		if results[i].Err != nil {
			continue
		}
		if err := item.Store.validate(); err != nil {
			results[i].Err = err
			continue
		}
		if _, ok := activeStores[item.Store]; !ok {
			if err := item.Store.log.beginUse(); err != nil {
				results[i].Err = toChannelError(err)
				continue
			}
			activeStores[item.Store] = struct{}{}
		}
	}
	groups := make([]batchOwnerGroup, 0)
	groupByOwner := make(map[*Engine]int)
	for index, item := range items {
		if results[index].Err != nil {
			continue
		}
		owner := item.Store.engine
		groupIndex, ok := groupByOwner[owner]
		if !ok {
			groupIndex = len(groups)
			groupByOwner[owner] = groupIndex
			groups = append(groups, batchOwnerGroup{owner: owner})
		}
		groups[groupIndex].indexes = append(groups[groupIndex].indexes, index)
	}
	for _, group := range groups {
		if err := ctxErr(ctx); err != nil {
			for _, index := range group.indexes {
				results[index].Err = err
			}
			continue
		}
		storeCheckpointHWBatchOwner(ctx, group.owner, items, group.indexes, results)
	}
	return results
}

// CheckpointHWByKeyItem stages one monotonic checkpoint HW update directly
// against an Engine by key/identity without allocating a *ChannelStore wrapper.
type CheckpointHWByKeyItem struct {
	Key channel.ChannelKey
	ID  channel.ChannelID
	HW  uint64
}

// StoreCheckpointHWMonotonicBatchByKey persists monotonic checkpoint HW updates
// directly against Engine's canonical channel entries, preserving duplicate
// rejection, cancellation, and monotonic durability semantics.
func (e *Engine) StoreCheckpointHWMonotonicBatchByKey(ctx context.Context, items []CheckpointHWByKeyItem) []CheckpointHWBatchResult {
	results := make([]CheckpointHWBatchResult, len(items))
	if len(items) == 0 {
		return results
	}
	if e == nil {
		for i := range results {
			results[i].Err = channel.ErrInvalidArgument
		}
		return results
	}
	e.mu.Lock()
	db := e.db
	e.mu.Unlock()
	if db == nil {
		for i := range results {
			results[i].Err = channel.ErrClosed
		}
		return results
	}
	if err := ctxErr(ctx); err != nil {
		for i := range results {
			results[i].Err = err
		}
		return results
	}

	var (
		acquiredStack [8]*channelEntry
		itemEntryBuf  [8]*channelEntry
		hwBuf         [8]uint64
		indexesStack  [8]int
		dupStack      [8]bool
	)
	acquired := acquiredStack[:0]
	var itemEntries []*channelEntry
	var hws []uint64
	var indexes []int
	var isDup []bool
	if len(items) <= len(itemEntryBuf) {
		itemEntries = itemEntryBuf[:len(items)]
		hws = hwBuf[:len(items)]
		indexes = indexesStack[:0]
		isDup = dupStack[:len(items)]
	} else {
		acquired = make([]*channelEntry, 0, len(items))
		itemEntries = make([]*channelEntry, len(items))
		hws = make([]uint64, len(items))
		indexes = make([]int, 0, len(items))
		isDup = make([]bool, len(items))
	}
	defer func() {
		for _, entry := range acquired {
			db.registry.releaseLease(entry)
		}
	}()

	// Acquire entries and detect duplicate channels in the batch (preserving exact
	// StoreCheckpointHWMonotonicBatch contract: duplicates fail with ErrInvalidArgument).
	var firstIdxByEntry map[*channelEntry]int
	if len(items) > len(itemEntryBuf) {
		firstIdxByEntry = make(map[*channelEntry]int, len(items))
	}
	for i, item := range items {
		if item.Key == "" {
			results[i].Err = channel.ErrInvalidArgument
			continue
		}
		entry, err := db.registry.acquireEntry(db, ChannelKey(item.Key), ChannelID{ID: item.ID.ID, Type: item.ID.Type})
		if err != nil {
			results[i].Err = toChannelError(err)
			continue
		}
		acquired = append(acquired, entry)
		itemEntries[i] = entry
		hws[i] = item.HW
		if firstIdxByEntry != nil {
			if prev, exists := firstIdxByEntry[entry]; exists {
				isDup[prev] = true
				isDup[i] = true
			} else {
				firstIdxByEntry[entry] = i
			}
		} else {
			for j := 0; j < i; j++ {
				if itemEntries[j] == entry {
					isDup[j] = true
					isDup[i] = true
				}
			}
		}
	}
	for i := range items {
		if isDup[i] {
			results[i].Err = channel.ErrInvalidArgument
			continue
		}
		if results[i].Err == nil && itemEntries[i] != nil {
			indexes = append(indexes, i)
		}
	}
	if len(indexes) == 0 {
		return results
	}
	storeCheckpointHWEntries(ctx, e, itemEntries, hws, indexes, results)
	return results
}

type preparedCheckpointHW struct {
	index      int
	store      *ChannelStore
	entry      *channelEntry
	checkpoint Checkpoint
}

func (p preparedCheckpointHW) channelEntry() *channelEntry {
	if p.entry != nil {
		return p.entry
	}
	if p.store != nil && p.store.log != nil {
		return p.store.log.channelEntry
	}
	return nil
}

func storeCheckpointHWBatchOwner(ctx context.Context, owner *Engine, items []CheckpointHWBatchItem, indexes []int, results []CheckpointHWBatchResult) {
	itemEntries := make([]*channelEntry, len(items))
	hws := make([]uint64, len(items))
	for _, index := range indexes {
		itemEntries[index] = items[index].Store.log.channelEntry
		hws[index] = items[index].HW
	}
	storeCheckpointHWEntries(ctx, owner, itemEntries, hws, indexes, results)
}

func storeCheckpointHWEntries(ctx context.Context, owner *Engine, itemEntries []*channelEntry, hws []uint64, indexes []int, results []CheckpointHWBatchResult) {
	var (
		entriesStack [8]*channelEntry
		itemIdxStack [8]int
		lockedStack  [8]bool
		prepStack    [8]preparedCheckpointHW
		cpEntStack   [8]*channelEntry
	)
	entries := entriesStack[:0]
	itemIdx := itemIdxStack[:0]
	var lockedFlags []bool
	if len(indexes) > len(entriesStack) {
		entries = make([]*channelEntry, 0, len(indexes))
		itemIdx = make([]int, 0, len(indexes))
		lockedFlags = make([]bool, len(indexes))
	} else {
		lockedFlags = lockedStack[:len(indexes)]
	}
	for _, index := range indexes {
		entries = append(entries, itemEntries[index])
		itemIdx = append(itemIdx, index)
	}
	// Sort entries and parallel itemIdx together by channel key to avoid deadlock.
	if len(entries) > 1 {
		for i := 1; i < len(entries); i++ {
			e := entries[i]
			idx := itemIdx[i]
			j := i - 1
			for j >= 0 && entries[j].key > e.key {
				entries[j+1] = entries[j]
				itemIdx[j+1] = itemIdx[j]
				j--
			}
			entries[j+1] = e
			itemIdx[j+1] = idx
		}
	}
	if err := lockCommitEntriesWithoutHoldAndWait(ctx, nil, entries); err != nil {
		for _, index := range indexes {
			results[index].Err = err
		}
		return
	}
	for i := range entries {
		lockedFlags[i] = true
	}
	defer func() {
		for i := len(entries) - 1; i >= 0; i-- {
			if lockedFlags[i] {
				entries[i].checkpointMu.Unlock()
			}
		}
	}()

	prepared := prepStack[:0]
	if len(entries) > len(prepStack) {
		prepared = make([]preparedCheckpointHW, 0, len(entries))
	}
	for i, entry := range entries {
		index := itemIdx[i]
		if err := ctxErr(ctx); err != nil {
			results[index].Err = err
			entry.checkpointMu.Unlock()
			lockedFlags[i] = false
			continue
		}
		current, ok, err := entry.loadCheckpointLocked(ctx)
		if err != nil {
			results[index].Err = toChannelError(err)
			entry.checkpointMu.Unlock()
			lockedFlags[i] = false
			continue
		}
		if !ok {
			current = Checkpoint{}
		}
		if ok && hws[index] <= current.HW {
			entry.checkpointMu.Unlock()
			lockedFlags[i] = false
			continue
		}
		current.HW = hws[index]
		prepared = append(prepared, preparedCheckpointHW{index: index, entry: entry, checkpoint: current})
		lockedFlags[i] = false
	}
	if len(prepared) == 0 {
		return
	}
	checkpointEntries := cpEntStack[:0]
	if len(prepared) > len(cpEntStack) {
		checkpointEntries = make([]*channelEntry, 0, len(prepared))
	}
	for _, item := range prepared {
		checkpointEntries = append(checkpointEntries, item.entry)
	}
	if err := commitPreparedCheckpointHWBatch(ctx, owner, prepared, checkpointEntries); err != nil {
		err = toChannelError(err)
		for _, item := range prepared {
			results[item.index].Err = err
		}
	}
}

func commitPreparedCheckpointHWBatch(ctx context.Context, owner *Engine, prepared []preparedCheckpointHW, checkpointEntries []*channelEntry) error {
	if len(prepared) == 0 {
		return nil
	}
	if err := ctxErr(ctx); err != nil {
		unlockCheckpointEntries(checkpointEntries)
		return err
	}
	if owner == nil {
		unlockCheckpointEntries(checkpointEntries)
		return channel.ErrInvalidArgument
	}
	owner.mu.Lock()
	physical := owner.engine
	committer := owner.committer
	owner.mu.Unlock()
	if physical == nil {
		unlockCheckpointEntries(checkpointEntries)
		return channel.ErrClosed
	}
	ownership, err := newCheckpointCommitOwnership(checkpointEntries[0].db.registry, checkpointEntries)
	if err != nil {
		return toChannelError(err)
	}
	request := commit.Request{
		Lane:      commit.Lane{Name: commitRowsLaneName(commitLaneFollowerApply), Priority: commit.PriorityNormal},
		Partition: string(prepared[0].channelEntry().key) + ":checkpoint_hw",
		Build: func(batch *engine.Batch) error {
			for _, item := range prepared {
				entry := item.channelEntry()
				entry.invalidateCheckpointLocked()
				checkpoint := item.checkpoint
				finishMQTT, err := entry.stageCommitRows(batch, nil, &checkpoint, nil, nil, nil, ^uint64(0))
				if err != nil {
					return err
				}
				ownership.addMQTTMutationFinish(finishMQTT)
			}
			return nil
		},
		Publish: func() error {
			for _, item := range prepared {
				item.channelEntry().publishCheckpointLocked(item.checkpoint)
			}
			return nil
		},
		Finalize: ownership.finalizeFn,
	}
	if committer != nil {
		return toChannelError(committer.Submit(ctx, request))
	}
	defer ownership.finalize()
	batch := physical.NewBatch()
	batch.MarkTracked()
	defer batch.Close()
	if err := request.Build(batch); err != nil {
		return err
	}
	if err := batch.Commit(true); err != nil {
		return toChannelError(err)
	}
	return toChannelError(request.Publish())
}

func unlockCheckpointEntries(entries []*channelEntry) {
	for i := len(entries) - 1; i >= 0; i-- {
		entries[i].checkpointMu.Unlock()
	}
}

func storeApplyFetchBatchOwner(ctx context.Context, owner *Engine, items []ApplyFetchBatchItem, indexes []int, results []ApplyFetchBatchResult) {
	if err := ctxErr(ctx); err != nil {
		for _, index := range indexes {
			results[index].Err = err
		}
		return
	}
	entries := make([]*channelEntry, 0, len(indexes))
	checkpointEntries := make([]*channelEntry, 0, len(indexes))
	checkpointSet := make(map[*channelEntry]struct{}, len(indexes))
	for _, index := range indexes {
		entry := items[index].Store.log.channelEntry
		entries = append(entries, entry)
		if items[index].Request.Checkpoint != nil || items[index].Request.CheckpointHW != nil {
			checkpointEntries = append(checkpointEntries, entry)
			checkpointSet[entry] = struct{}{}
		}
	}
	slices.SortFunc(entries, func(a, b *channelEntry) int { return cmp.Compare(a.key, b.key) })
	slices.SortFunc(checkpointEntries, func(a, b *channelEntry) int { return cmp.Compare(a.key, b.key) })
	if err := lockCommitEntriesWithoutHoldAndWait(ctx, entries, checkpointEntries); err != nil {
		for _, index := range indexes {
			results[index].Err = err
		}
		return
	}
	locked := make(map[*channelEntry]struct{}, len(entries))
	for _, entry := range entries {
		locked[entry] = struct{}{}
	}
	defer func() {
		for entry := range locked {
			if _, ok := checkpointSet[entry]; ok {
				entry.checkpointMu.Unlock()
			}
			entry.appendMu.Unlock()
		}
	}()

	preparedRows := make([]preparedCommitRows, 0, len(indexes))
	for _, index := range indexes {
		item := items[index]
		entry := item.Store.log.channelEntry
		if err := ctxErr(ctx); err != nil {
			results[index].Err = err
			if _, ok := checkpointSet[entry]; ok {
				entry.checkpointMu.Unlock()
			}
			entry.appendMu.Unlock()
			delete(locked, entry)
			continue
		}
		prepared, err := item.Store.prepareApplyFetchedRecordsLocked(ctx, item.Request, nil, AppendTrustedContiguous)
		if err != nil {
			results[index].Err = err
			if _, ok := checkpointSet[entry]; ok {
				entry.checkpointMu.Unlock()
			}
			entry.appendMu.Unlock()
			delete(locked, entry)
			continue
		}
		prepared.index = index
		results[index].LEO = prepared.nextLEO
		if !prepared.hasWrites() {
			if _, ok := checkpointSet[entry]; ok {
				entry.checkpointMu.Unlock()
			}
			entry.appendMu.Unlock()
			delete(locked, entry)
			continue
		}
		preparedRows = append(preparedRows, prepared)
	}
	if len(preparedRows) > 0 {
		for _, item := range preparedRows {
			delete(locked, item.store.log.channelEntry)
		}
		if err := commitPreparedRowsBatch(ctx, owner, preparedRows, commitLaneFollowerApply); err != nil {
			err = toChannelError(err)
			for _, item := range preparedRows {
				results[item.index].Err = err
			}
		}
	}
}

func lockCommitEntriesWithoutHoldAndWait(ctx context.Context, appendEntries, checkpointEntries []*channelEntry) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var retryTimer *time.Timer
	retryDelay := batchLockRetryMinInterval
	jitterState := uint64(time.Now().UnixNano()) ^ uint64(len(appendEntries))<<32 ^ uint64(len(checkpointEntries))
	defer func() {
		if retryTimer != nil {
			retryTimer.Stop()
		}
	}()
	for {
		lockedAppend := 0
		for lockedAppend < len(appendEntries) && appendEntries[lockedAppend].appendMu.TryLock() {
			lockedAppend++
		}
		lockedCheckpoint := 0
		if lockedAppend == len(appendEntries) {
			for lockedCheckpoint < len(checkpointEntries) && checkpointEntries[lockedCheckpoint].checkpointMu.TryLock() {
				lockedCheckpoint++
			}
		}
		if lockedAppend == len(appendEntries) && lockedCheckpoint == len(checkpointEntries) {
			return nil
		}
		for i := lockedCheckpoint - 1; i >= 0; i-- {
			checkpointEntries[i].checkpointMu.Unlock()
		}
		for i := lockedAppend - 1; i >= 0; i-- {
			appendEntries[i].appendMu.Unlock()
		}
		jitterState ^= jitterState << 13
		jitterState ^= jitterState >> 7
		jitterState ^= jitterState << 17
		retryWait := retryDelay
		if jitterWindow := retryDelay / 2; jitterWindow > 0 {
			retryWait += time.Duration(jitterState % uint64(jitterWindow))
		}
		if retryTimer == nil {
			retryTimer = time.NewTimer(retryWait)
		} else {
			retryTimer.Reset(retryWait)
		}
		select {
		case <-ctx.Done():
			if !retryTimer.Stop() {
				select {
				case <-retryTimer.C:
				default:
				}
			}
			return ctx.Err()
		case <-retryTimer.C:
		}
		retryDelay = min(retryDelay*2, batchLockRetryMaxInterval)
	}
}

type preparedCommitRows struct {
	index int
	store *ChannelStore
	rows  []messageRow
	// checkpointLocked transfers the caller's checkpoint mutex even when the checkpoint mutation is a no-op.
	checkpointLocked bool
	hasCheckpoint    bool
	checkpoint       Checkpoint
	point            *EpochPoint
	proposals        []durableProposalRecord
	entries          []quorumlog.EntryIdentity
	baseOffset       uint64
	nextLEO          uint64
	alreadyDurable   bool
	dependsOnCommit  bool
	// promise is a raised authority promise committed with these rows.
	promise *AuthorityPromise
}

type exactAppendGapError struct {
	needFrom uint64
}

func (e *exactAppendGapError) Error() string { return "message: exact append gap" }

func (e *exactAppendGapError) Unwrap() error { return channel.ErrCorruptState }

type preparedCommitMutation struct {
	// entry is the canonical state pinned for asynchronous commit work.
	entry         *channelEntry
	rows          []messageRow
	hasCheckpoint bool
	checkpoint    Checkpoint
	point         *EpochPoint
	proposals     []durableProposalRecord
	entries       []quorumlog.EntryIdentity
	nextLEO       uint64
	// promise is a raised authority promise staged with these rows.
	promise *AuthorityPromise
}

func (p preparedCommitRows) hasWrites() bool {
	return len(p.rows) > 0 || p.hasCheckpoint || p.point != nil || len(p.proposals) > 0 || len(p.entries) > 0
}

func (s *ChannelStore) prepareAppendRecordsLocked(ctx context.Context, records []channel.Record, mode AppendMode) (preparedCommitRows, error) {
	return s.prepareAppendRecordsInto(ctx, records, mode, nil)
}

func (s *ChannelStore) prepareAppendRecordsInto(ctx context.Context, records []channel.Record, mode AppendMode, rowsDst []messageRow) (preparedCommitRows, error) {
	base, err := s.log.loadLEOLocked(ctx)
	if err != nil {
		return preparedCommitRows{}, toChannelError(err)
	}
	prepared := preparedCommitRows{store: s, baseOffset: base, nextLEO: base + uint64(len(records))}
	if len(records) == 0 {
		return prepared, nil
	}
	rows, err := compatibilityRowsFromRecordsInto(rowsDst, base+1, records, "")
	if err != nil {
		return preparedCommitRows{}, err
	}
	defaultMissingServerTimestampMS(rows, time.Now().UnixMilli())
	if err := s.validateRowsForAppend(ctx, rows, mode); err != nil {
		return preparedCommitRows{}, err
	}
	prepared.rows = rows
	return prepared, nil
}

type singleExactAppendBuf struct {
	rows      [1]messageRow
	proposals [1]durableProposalRecord
	entries   [1]quorumlog.EntryIdentity
}

func (s *ChannelStore) prepareExactAppendRecordsLocked(ctx context.Context, expectedBaseOffset uint64, records []channel.Record, manifest DurableProposalManifest, committed uint64, mode AppendMode, seen *appendValidationSeen) (preparedCommitRows, error) {
	return s.prepareExactAppendRecordsInto(ctx, expectedBaseOffset, records, manifest, committed, mode, seen, nil, nil, nil)
}

func (s *ChannelStore) prepareAppendMessagesInto(ctx context.Context, messages []AppendMessageRecord, mode AppendMode, rowsDst []messageRow) (preparedCommitRows, error) {
	base, err := s.log.loadLEOLocked(ctx)
	if err != nil {
		return preparedCommitRows{}, toChannelError(err)
	}
	prepared := preparedCommitRows{store: s, baseOffset: base, nextLEO: base + uint64(len(messages))}
	if len(messages) == 0 {
		return prepared, nil
	}
	rows, err := compatibilityRowsFromMessagesInto(rowsDst, base+1, messages)
	if err != nil {
		return preparedCommitRows{}, err
	}
	defaultMissingServerTimestampMS(rows, time.Now().UnixMilli())
	if err := s.validateRowsForAppend(ctx, rows, mode); err != nil {
		return preparedCommitRows{}, err
	}
	prepared.rows = rows
	return prepared, nil
}

func (s *ChannelStore) prepareExactAppendMessagesInto(
	ctx context.Context,
	expectedBaseOffset uint64,
	messages []AppendMessageRecord,
	manifest DurableProposalManifest,
	committed uint64,
	mode AppendMode,
	seen *appendValidationSeen,
	rowsDst []messageRow,
	proposalsDst []durableProposalRecord,
	entriesDst []quorumlog.EntryIdentity,
) (preparedCommitRows, error) {
	if err := validateDurableProposalManifest(manifest, expectedBaseOffset, len(messages)); err != nil {
		return preparedCommitRows{}, err
	}
	rows, err := compatibilityRowsFromMessagesInto(rowsDst, expectedBaseOffset+1, messages)
	if err != nil {
		return preparedCommitRows{}, err
	}
	entries, ok := deriveDurableProposalEntriesForMessagesInto(entriesDst, manifest, messages, rows)
	if !ok {
		return preparedCommitRows{}, channel.ErrInvalidArgument
	}
	return s.finishPrepareExactAppendLocked(ctx, expectedBaseOffset, rows, entries, manifest, committed, mode, seen, proposalsDst)
}

func (s *ChannelStore) prepareExactAppendRecordsInto(
	ctx context.Context,
	expectedBaseOffset uint64,
	records []channel.Record,
	manifest DurableProposalManifest,
	committed uint64,
	mode AppendMode,
	seen *appendValidationSeen,
	rowsDst []messageRow,
	proposalsDst []durableProposalRecord,
	entriesDst []quorumlog.EntryIdentity,
) (preparedCommitRows, error) {
	if err := validateDurableProposalManifest(manifest, expectedBaseOffset, len(records)); err != nil {
		return preparedCommitRows{}, err
	}
	rows, err := compatibilityRowsFromRecordsInto(rowsDst, expectedBaseOffset+1, records, s.log.id.ID)
	if err != nil {
		return preparedCommitRows{}, err
	}
	entries, ok := deriveDurableProposalEntriesInto(entriesDst, manifest, records, rows)
	if !ok {
		return preparedCommitRows{}, channel.ErrInvalidArgument
	}
	return s.finishPrepareExactAppendLocked(ctx, expectedBaseOffset, rows, entries, manifest, committed, mode, seen, proposalsDst)
}

func (s *ChannelStore) finishPrepareExactAppendLocked(
	ctx context.Context,
	expectedBaseOffset uint64,
	rows []messageRow,
	entries []quorumlog.EntryIdentity,
	manifest DurableProposalManifest,
	committed uint64,
	mode AppendMode,
	seen *appendValidationSeen,
	proposalsDst []durableProposalRecord,
) (preparedCommitRows, error) {
	if entries[len(entries)-1].Digest != manifest.Digest {
		return preparedCommitRows{}, channel.ErrCorruptState
	}
	base, err := s.log.loadLEOLocked(ctx)
	if err != nil {
		return preparedCommitRows{}, toChannelError(err)
	}
	if expectedBaseOffset > base {
		return preparedCommitRows{}, &exactAppendGapError{needFrom: base + 1}
	}
	proposal := durableProposalRecord{manifest: manifest}
	sequencedFresh := mode == AppendServerAllocatedMessageID && expectedBaseOffset == base
	if err := s.validateDurableProposalPredecessor(manifest, sequencedFresh); err != nil {
		return preparedCommitRows{}, toChannelError(err)
	}
	proposalDisposition := durableProposalFresh
	if sequencedFresh {
		// A current-frontier extension cannot have a durable last-offset or
		// entry identity above LEO. Allocator-issued globally unique message IDs
		// also make the content-derived command identity fresh. The predecessor
		// remains durably verified above, while replay and recovery retain the
		// complete paired-index validation below.
		s.log.db.sequencedExactFreshAppends.Add(1)
	} else {
		proposalDisposition, err = inspectDurableProposal(s.log.db.engine, s.log.key, proposal, entries)
		if err != nil {
			return preparedCommitRows{}, toChannelError(err)
		}
	}
	if len(rows) == 0 {
		return preparedCommitRows{}, channel.ErrInvalidArgument
	}
	if uint64(len(rows)) > math.MaxUint64-expectedBaseOffset {
		return preparedCommitRows{}, channel.ErrInvalidArgument
	}
	nextLEO := expectedBaseOffset + uint64(len(rows))
	prepared := preparedCommitRows{store: s, baseOffset: expectedBaseOffset, nextLEO: nextLEO}
	if err := s.prepareExactCheckpointLocked(ctx, committed, nextLEO, max(base, nextLEO), manifest.Version == quorumlog.MQTTSourceProposalManifestVersion, &prepared); err != nil {
		return preparedCommitRows{}, err
	}
	if proposalDisposition == durableProposalAlreadyPresent {
		if base < nextLEO {
			return preparedCommitRows{}, channel.ErrCorruptState
		}
		prepared.alreadyDurable = true
		return prepared, nil
	}
	if base < expectedBaseOffset || (base > expectedBaseOffset && base < nextLEO) {
		return preparedCommitRows{}, channel.ErrCorruptState
	}
	if base >= nextLEO {
		return preparedCommitRows{}, channel.ErrCorruptState
	}

	if err := s.validateRowsForAppendSeen(ctx, rows, mode, seen); err != nil {
		return preparedCommitRows{}, err
	}
	prepared.rows = rows
	prepared.proposals = append(proposalsDst, proposal)
	prepared.entries = entries
	return prepared, nil
}

func (s *ChannelStore) prepareExactCheckpointLocked(ctx context.Context, committed, proposalLEO, visibleLEO uint64, activation bool, prepared *preparedCommitRows) error {
	if prepared == nil || committed > proposalLEO {
		return channel.ErrInvalidArgument
	}
	if committed == 0 && !activation {
		return nil
	}
	prepared.checkpointLocked = true
	checkpoint, present, err := s.log.loadCheckpointLocked(ctx)
	if err != nil {
		return toChannelError(err)
	}
	if !present {
		checkpoint = Checkpoint{}
	}
	if checkpoint.HW > visibleLEO {
		return channel.ErrCorruptState
	}
	if committed > checkpoint.HW || activation {
		checkpoint.HW = max(committed, checkpoint.HW)
		prepared.checkpoint = checkpoint
		prepared.hasCheckpoint = true
	}
	return nil
}

const smallAppendSpanMapThreshold = 8

func lookupStagedCommand(m map[quorumlog.CommandID]durableProposalRecord, proposals []durableProposalRecord, cmdID quorumlog.CommandID) (durableProposalRecord, bool) {
	if m != nil {
		rec, ok := m[cmdID]
		return rec, ok
	}
	for i := len(proposals) - 1; i >= 0; i-- {
		if proposals[i].manifest.CommandID == cmdID {
			return proposals[i], true
		}
	}
	return durableProposalRecord{}, false
}

func lookupStagedLast(m map[uint64]durableProposalRecord, proposals []durableProposalRecord, lastOffset uint64) (durableProposalRecord, bool) {
	if m != nil {
		rec, ok := m[lastOffset]
		return rec, ok
	}
	for i := len(proposals) - 1; i >= 0; i-- {
		if proposals[i].manifest.LastOffset == lastOffset {
			return proposals[i], true
		}
	}
	return durableProposalRecord{}, false
}

func lookupStagedEntry(m map[uint64]quorumlog.EntryIdentity, entries []quorumlog.EntryIdentity, index uint64) (quorumlog.EntryIdentity, bool) {
	if m != nil {
		e, ok := m[index]
		return e, ok
	}
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].Index == index {
			return entries[i], true
		}
	}
	return quorumlog.EntryIdentity{}, false
}

func (s *ChannelStore) prepareStagedExactReplayLocked(
	ctx context.Context,
	item AppendBatchItem,
	visibleLEO uint64,
	stagedCommands map[quorumlog.CommandID]durableProposalRecord,
	stagedLast map[uint64]durableProposalRecord,
	stagedEntries map[uint64]quorumlog.EntryIdentity,
	stagedProposals []durableProposalRecord,
	stagedEntrySlice []quorumlog.EntryIdentity,
) (preparedCommitRows, error) {
	manifest := item.Proposal
	if err := validateDurableProposalManifest(manifest, item.ExpectedBaseOffset, item.recordCount()); err != nil {
		return preparedCommitRows{}, err
	}
	var (
		rows    []messageRow
		entries []quorumlog.EntryIdentity
		err     error
		ok      bool
	)
	if len(item.Messages) > 0 {
		rows, err = compatibilityRowsFromMessagesInto(nil, item.ExpectedBaseOffset+1, item.Messages)
		if err != nil {
			return preparedCommitRows{}, err
		}
		entries, ok = deriveDurableProposalEntriesForMessagesInto(nil, manifest, item.Messages, rows)
	} else {
		rows, err = compatibilityRowsFromRecords(item.ExpectedBaseOffset+1, item.Records)
		if err != nil {
			return preparedCommitRows{}, err
		}
		entries, ok = deriveDurableProposalEntries(manifest, item.Records, rows)
	}
	if !ok || entries[len(entries)-1].Digest != manifest.Digest {
		return preparedCommitRows{}, channel.ErrCorruptState
	}
	proposal := durableProposalRecord{manifest: manifest}
	byCommand, commandPresent := lookupStagedCommand(stagedCommands, stagedProposals, manifest.CommandID)
	byLast, lastPresent := lookupStagedLast(stagedLast, stagedProposals, manifest.LastOffset)
	if !commandPresent || !lastPresent || !sameDurableProposal(byCommand, proposal) || !sameDurableProposal(byLast, proposal) {
		return preparedCommitRows{}, channel.ErrCorruptState
	}
	for _, entry := range entries {
		if persisted, present := lookupStagedEntry(stagedEntries, stagedEntrySlice, entry.Index); !present || persisted != entry {
			return preparedCommitRows{}, channel.ErrCorruptState
		}
	}
	prepared := preparedCommitRows{
		store: item.Store, baseOffset: item.ExpectedBaseOffset, nextLEO: manifest.LastOffset,
		alreadyDurable: true, dependsOnCommit: true,
	}
	if err := s.prepareExactCheckpointLocked(ctx, item.Committed, manifest.LastOffset, visibleLEO, manifest.Version == quorumlog.MQTTSourceProposalManifestVersion, &prepared); err != nil {
		return preparedCommitRows{}, err
	}
	return prepared, nil
}

func (s *ChannelStore) prepareAdjacentExactAppendLocked(
	ctx context.Context,
	item AppendBatchItem,
	previous quorumlog.EntryIdentity,
	mode AppendMode,
	seen *appendValidationSeen,
	stagedCommands map[quorumlog.CommandID]durableProposalRecord,
	stagedLast map[uint64]durableProposalRecord,
	stagedEntries map[uint64]quorumlog.EntryIdentity,
	stagedProposals []durableProposalRecord,
	stagedEntrySlice []quorumlog.EntryIdentity,
	rowsDst []messageRow,
	proposalsDst []durableProposalRecord,
	entriesDst []quorumlog.EntryIdentity,
) (preparedCommitRows, error) {
	manifest := item.Proposal
	if err := validateDurableProposalManifest(manifest, item.ExpectedBaseOffset, item.recordCount()); err != nil {
		return preparedCommitRows{}, err
	}
	if previous.Index != item.ExpectedBaseOffset || manifest.PreviousIndex != previous.Index ||
		manifest.PreviousTerm != previous.LeaderTerm || manifest.PreviousDigest != previous.Digest {
		return preparedCommitRows{}, channel.ErrCorruptState
	}
	var (
		rows    []messageRow
		entries []quorumlog.EntryIdentity
		err     error
		ok      bool
	)
	if len(item.Messages) > 0 {
		rows, err = compatibilityRowsFromMessagesInto(rowsDst, item.ExpectedBaseOffset+1, item.Messages)
		if err != nil {
			return preparedCommitRows{}, err
		}
		entries, ok = deriveDurableProposalEntriesForMessagesInto(entriesDst, manifest, item.Messages, rows)
	} else {
		rows, err = compatibilityRowsFromRecordsInto(rowsDst, item.ExpectedBaseOffset+1, item.Records, "")
		if err != nil {
			return preparedCommitRows{}, err
		}
		entries, ok = deriveDurableProposalEntriesInto(entriesDst, manifest, item.Records, rows)
	}
	if !ok || entries[len(entries)-1].Digest != manifest.Digest {
		return preparedCommitRows{}, channel.ErrCorruptState
	}
	if _, exists := lookupStagedCommand(stagedCommands, stagedProposals, manifest.CommandID); exists {
		return preparedCommitRows{}, channel.ErrCorruptState
	}
	if _, exists := lookupStagedLast(stagedLast, stagedProposals, manifest.LastOffset); exists {
		return preparedCommitRows{}, channel.ErrCorruptState
	}
	if _, present, err := s.loadDurableProposalByCommand(manifest.CommandID); err != nil || present {
		if err != nil {
			return preparedCommitRows{}, toChannelError(err)
		}
		return preparedCommitRows{}, channel.ErrCorruptState
	}
	if _, present, err := s.loadDurableProposalByLast(manifest.LastOffset); err != nil || present {
		if err != nil {
			return preparedCommitRows{}, toChannelError(err)
		}
		return preparedCommitRows{}, channel.ErrCorruptState
	}
	for _, entry := range entries {
		if _, exists := lookupStagedEntry(stagedEntries, stagedEntrySlice, entry.Index); exists {
			return preparedCommitRows{}, channel.ErrCorruptState
		}
		if _, present, err := loadDurableEntryIdentityFrom(s.log.db.engine, s.log.key, entry.Index); err != nil || present {
			if err != nil {
				return preparedCommitRows{}, toChannelError(err)
			}
			return preparedCommitRows{}, channel.ErrCorruptState
		}
	}
	if err := s.validateRowsForAppendSeen(ctx, rows, mode, seen); err != nil {
		return preparedCommitRows{}, err
	}
	proposal := durableProposalRecord{manifest: manifest}
	prepared := preparedCommitRows{
		store: s, baseOffset: item.ExpectedBaseOffset, nextLEO: manifest.LastOffset,
		rows: rows, proposals: append(proposalsDst, proposal), entries: entries,
	}
	if err := s.prepareExactCheckpointLocked(ctx, item.Committed, manifest.LastOffset, manifest.LastOffset, manifest.Version == quorumlog.MQTTSourceProposalManifestVersion, &prepared); err != nil {
		return preparedCommitRows{}, err
	}
	if stagedCommands != nil {
		stagedCommands[manifest.CommandID] = proposal
		stagedLast[manifest.LastOffset] = proposal
		for _, entry := range entries {
			stagedEntries[entry.Index] = entry
		}
	}
	return prepared, nil
}

func (s *ChannelStore) prepareApplyFetchedRecordsLocked(ctx context.Context, req channel.ApplyFetchStoreRequest, epochPoint *channel.EpochPoint, mode AppendMode) (preparedCommitRows, error) {
	base, err := s.log.loadLEOLocked(ctx)
	if err != nil {
		return preparedCommitRows{}, toChannelError(err)
	}
	nextLEO := base + uint64(len(req.Records))
	prepared := preparedCommitRows{
		store:            s,
		baseOffset:       base,
		nextLEO:          nextLEO,
		checkpointLocked: req.Checkpoint != nil || req.CheckpointHW != nil,
	}
	if req.Checkpoint != nil && req.CheckpointHW != nil {
		return preparedCommitRows{}, channel.ErrInvalidArgument
	}
	if req.Checkpoint != nil {
		if err := validateChannelCheckpoint(*req.Checkpoint); err != nil {
			return preparedCommitRows{}, err
		}
		if req.Checkpoint.HW < req.PreviousCommittedHW || req.Checkpoint.HW > nextLEO {
			return preparedCommitRows{}, channel.ErrCorruptState
		}
		if err := s.log.validateCheckpointMonotonicLocked(ctx, checkpointFromChannel(*req.Checkpoint), nextLEO, nextLEO); err != nil {
			return preparedCommitRows{}, toChannelError(err)
		}
		prepared.checkpoint = checkpointFromChannel(*req.Checkpoint)
		prepared.hasCheckpoint = true
	} else if req.CheckpointHW != nil {
		if *req.CheckpointHW > nextLEO {
			return preparedCommitRows{}, channel.ErrCorruptState
		}
		current, ok, err := s.log.loadCheckpointLocked(ctx)
		if err != nil {
			return preparedCommitRows{}, toChannelError(err)
		}
		if !ok {
			current = Checkpoint{}
		}
		if *req.CheckpointHW > current.HW {
			current.HW = *req.CheckpointHW
			if err := s.log.validateCheckpointMonotonicLocked(ctx, current, nextLEO, nextLEO); err != nil {
				return preparedCommitRows{}, toChannelError(err)
			}
			prepared.checkpoint = current
			prepared.hasCheckpoint = true
		}
	}
	if epochPoint != nil {
		if epochPoint.StartOffset != base {
			return preparedCommitRows{}, channel.ErrCorruptState
		}
		shouldWrite, err := s.shouldAppendEpochPoint(ctx, *epochPoint)
		if err != nil {
			return preparedCommitRows{}, err
		}
		if shouldWrite {
			converted := epochPointFromChannel(*epochPoint)
			prepared.point = &converted
		}
	}
	if len(req.Records) == 0 && req.Checkpoint == nil && req.CheckpointHW == nil && prepared.point == nil {
		return prepared, nil
	}
	rows, err := compatibilityRowsFromRecords(base+1, req.Records)
	if err != nil {
		return preparedCommitRows{}, err
	}
	if err := s.validateRowsForAppend(ctx, rows, mode); err != nil {
		return preparedCommitRows{}, err
	}
	prepared.rows = rows
	return prepared, nil
}

// LoadCheckpoint loads the durable checkpoint.
func (s *ChannelStore) LoadCheckpoint() (channel.Checkpoint, error) {
	if err := s.beginUse(); err != nil {
		return channel.Checkpoint{}, err
	}
	defer s.endUse()
	checkpoint, ok, err := s.log.loadCheckpoint(context.Background())
	if err != nil {
		return channel.Checkpoint{}, toChannelError(err)
	}
	if !ok {
		return channel.Checkpoint{}, channel.ErrEmptyState
	}
	return checkpointToChannel(checkpoint), nil
}

// StoreCheckpoint keeps the legacy raw setter except that protected MQTT
// source checkpoints must remain intact and cannot regress committed HW.
func (s *ChannelStore) StoreCheckpoint(checkpoint channel.Checkpoint) error {
	if err := s.beginUse(); err != nil {
		return err
	}
	defer s.endUse()
	s.log.checkpointMu.Lock()
	defer s.log.checkpointMu.Unlock()
	if err := s.log.storeCheckpointLocked(context.Background(), checkpointFromChannel(checkpoint)); err != nil {
		return toChannelError(err)
	}
	return nil
}

// StoreCheckpointMonotonic stores checkpoint after durable monotonic validation.
func (s *ChannelStore) StoreCheckpointMonotonic(ctx context.Context, checkpoint channel.Checkpoint, visibleHW uint64, leo uint64) error {
	if err := s.beginUse(); err != nil {
		return err
	}
	defer s.endUse()
	s.log.checkpointMu.Lock()
	defer s.log.checkpointMu.Unlock()
	converted := checkpointFromChannel(checkpoint)
	if err := s.log.validateCheckpointMonotonicLocked(ctx, converted, visibleHW, leo); err != nil {
		return toChannelError(err)
	}
	if err := s.log.storeCheckpointLocked(ctx, converted); err != nil {
		return toChannelError(err)
	}
	return nil
}

// StoreCheckpointHWMonotonic advances only the high watermark under the canonical checkpoint lock.
func (s *ChannelStore) StoreCheckpointHWMonotonic(ctx context.Context, hw uint64) error {
	if err := s.beginUse(); err != nil {
		return err
	}
	defer s.endUse()
	s.log.checkpointMu.Lock()
	defer s.log.checkpointMu.Unlock()
	current, ok, err := s.log.loadCheckpointLocked(ctx)
	if err != nil {
		return toChannelError(err)
	}
	if !ok {
		current = Checkpoint{}
	}
	if ok && hw <= current.HW {
		return nil
	}
	current.HW = hw
	return s.storeCheckpointHWMonotonicCommitLocked(ctx, current)
}

// storeCheckpointHWMonotonicCommitLocked runs out-of-line so the common
// monotonic no-op path (hw <= current.HW) does not heap-escape current via the
// commit.Request Build/Publish closures.
//
//go:noinline
func (s *ChannelStore) storeCheckpointHWMonotonicCommitLocked(ctx context.Context, current Checkpoint) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if err := validateCheckpoint(current); err != nil {
		return toChannelError(err)
	}
	if err := s.log.channelEntry.validateMQTTSourceTruncation(ctx, current.HW); err != nil {
		return toChannelError(err)
	}
	_, committer, err := resolveCommitTargets(s.engine, s.log.db)
	if err != nil {
		return toChannelError(err)
	}
	if committer != nil {
		var finishMQTT func()
		request := commit.Request{
			Lane:      commit.Lane{Name: commitRowsLaneName(commitLaneFollowerApply), Priority: commit.PriorityNormal},
			Partition: string(s.key) + ":checkpoint_hw",
			Build: func(batch *engine.Batch) error {
				s.log.channelEntry.invalidateCheckpointLocked()
				var buildErr error
				finishMQTT, buildErr = s.log.channelEntry.stageCommitRows(batch, nil, &current, nil, nil, nil, ^uint64(0))
				return buildErr
			},
			Publish: func() error {
				s.log.channelEntry.publishCheckpointLocked(current)
				return nil
			},
			Finalize: func() {
				if finishMQTT != nil {
					finishMQTT()
					finishMQTT = nil
				}
			},
		}
		return toChannelError(committer.Submit(context.WithoutCancel(ctx), request))
	}
	return toChannelError(s.log.storeCheckpointLocked(ctx, current))
}

// LoadHistory loads epoch history points.
func (s *ChannelStore) LoadHistory() ([]channel.EpochPoint, error) {
	if err := s.beginUse(); err != nil {
		return nil, err
	}
	defer s.endUse()
	points, ok, err := s.log.loadHistory(context.Background())
	if err != nil {
		return nil, toChannelError(err)
	}
	if !ok {
		return nil, channel.ErrEmptyState
	}
	out := make([]channel.EpochPoint, 0, len(points))
	for _, point := range points {
		out = append(out, epochPointToChannel(point))
	}
	return out, nil
}

// AppendHistory appends an epoch history point.
func (s *ChannelStore) AppendHistory(point channel.EpochPoint) error {
	if err := s.beginUse(); err != nil {
		return err
	}
	defer s.endUse()
	if err := s.log.appendHistory(context.Background(), epochPointFromChannel(point)); err != nil {
		return toChannelError(err)
	}
	return nil
}

// TruncateHistoryTo removes history points after leo.
func (s *ChannelStore) TruncateHistoryTo(leo uint64) error {
	if err := s.beginUse(); err != nil {
		return err
	}
	defer s.endUse()
	if err := s.log.truncateHistoryTo(context.Background(), leo); err != nil {
		return toChannelError(err)
	}
	return nil
}

// BeginEpoch durably appends an epoch boundary at expectedLEO.
func (s *ChannelStore) BeginEpoch(ctx context.Context, point channel.EpochPoint, expectedLEO uint64) error {
	if err := s.beginUse(); err != nil {
		return err
	}
	defer s.endUse()
	if err := ctxErr(ctx); err != nil {
		return err
	}
	s.log.appendMu.Lock()
	defer s.log.appendMu.Unlock()
	leo, err := s.log.loadLEOLocked(ctx)
	if err != nil {
		return toChannelError(err)
	}
	if point.StartOffset != expectedLEO || leo != expectedLEO {
		return fmt.Errorf("%w: epoch start %d expected leo %d actual leo %d", channel.ErrCorruptState, point.StartOffset, expectedLEO, leo)
	}
	shouldWrite, err := s.shouldAppendEpochPoint(ctx, point)
	if err != nil || !shouldWrite {
		return err
	}
	batch := s.log.db.engine.NewBatch()
	defer batch.Close()
	if err := s.log.writeHistoryPoint(batch, epochPointFromChannel(point)); err != nil {
		return toChannelError(err)
	}
	if err := s.log.stageCatalog(batch); err != nil {
		return toChannelError(err)
	}
	if err := batch.Commit(true); err != nil {
		return toChannelError(err)
	}
	return nil
}

// TruncateLogAndHistory truncates message rows and future epoch history together.
func (s *ChannelStore) TruncateLogAndHistory(ctx context.Context, to uint64) error {
	if err := s.beginUse(); err != nil {
		return err
	}
	defer s.endUse()
	return s.truncateLocked(ctx, to, true)
}

// DiscardForRestore removes every row, secondary index, and durable system
// record for this Channel. It is intentionally limited to explicit restore
// failure cleanup before the cluster is activated.
func (s *ChannelStore) DiscardForRestore(ctx context.Context) error {
	const (
		restoreDiscardBatchMessages = 1024
		restoreDiscardBatchBytes    = 8 << 20
	)
	if err := s.beginUse(); err != nil {
		return err
	}
	defer s.endUse()
	if err := ctxErr(ctx); err != nil {
		return err
	}
	finishRetention := s.log.db.beginRetentionMutation()
	defer finishRetention()
	s.log.appendMu.Lock()
	defer s.log.appendMu.Unlock()
	nextSeq := uint64(1)
	s.log.ordinaryIndexProofEpoch.Store(0)
	for {
		rows, err := s.log.readRows(ctx, nextSeq, 0, ReadOptions{
			Limit: restoreDiscardBatchMessages, MaxBytes: restoreDiscardBatchBytes,
		})
		if err != nil {
			return toChannelError(err)
		}
		if len(rows) == 0 {
			break
		}
		batch := s.log.db.engine.NewBatch()
		for _, row := range rows {
			if err := s.log.stageDeleteMessage(
				batch, messageFromRow(row),
			); err != nil {
				_ = batch.Close()
				return toChannelError(err)
			}
		}
		commitErr := batch.Commit(true)
		closeErr := batch.Close()
		if commitErr != nil || closeErr != nil {
			return toChannelError(errors.Join(commitErr, closeErr))
		}
		lastSeq := rows[len(rows)-1].MessageSeq
		if lastSeq < nextSeq {
			return toChannelError(dberrors.ErrCorruptState)
		}
		if lastSeq == ^uint64(0) {
			break
		}
		nextSeq = lastSeq + 1
	}
	batch := s.log.db.engine.NewBatch()
	defer batch.Close()
	prefix := encodeMessageChannelPartitionPrefix(s.log.key)
	span := keycodec.NewPrefixSpan(prefix)
	if err := batch.DeleteRange(engine.Span{
		Start: span.Start, End: span.End,
	}); err != nil {
		return toChannelError(err)
	}
	if err := batch.Delete(encodeCatalogKey(s.log.key)); err != nil {
		return toChannelError(err)
	}
	if err := batch.Commit(true); err != nil {
		return toChannelError(err)
	}
	s.log.leo.Store(0)
	s.log.loaded.Store(false)
	s.log.clearDurableProposalTailLocked()
	return nil
}

func (s *ChannelStore) truncateLocked(ctx context.Context, to uint64, truncateHistory bool) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	finishRetention := s.log.db.beginRetentionMutation()
	defer finishRetention()
	s.log.appendMu.Lock()
	defer s.log.appendMu.Unlock()
	s.log.checkpointMu.Lock()
	defer s.log.checkpointMu.Unlock()
	leo, err := s.log.loadLEOLocked(ctx)
	if err != nil {
		return toChannelError(err)
	}
	if to > leo {
		return fmt.Errorf("%w: truncate target %d > leo %d", channel.ErrCorruptState, to, leo)
	}
	if to == leo && !truncateHistory {
		return nil
	}
	nextRetention, writeRetention, err := s.retentionStateAfterTruncate(ctx, to)
	if err != nil {
		return err
	}
	rows, err := s.log.readRows(ctx, to+1, 0, ReadOptions{})
	if err != nil {
		return toChannelError(err)
	}
	batch := s.log.db.engine.NewBatch()
	defer batch.Close()
	if err := s.log.channelEntry.stageTruncateDurableProposals(ctx, batch, to); err != nil {
		return toChannelError(err)
	}
	for _, row := range rows {
		if err := s.log.stageDeleteMessage(batch, messageFromRow(row)); err != nil {
			return toChannelError(err)
		}
	}
	if writeRetention {
		if err := batch.Set(encodeRetentionStateKey(s.log.key), encodeRetentionState(nextRetention)); err != nil {
			return toChannelError(err)
		}
	}
	if truncateHistory {
		prefix := encodeHistoryPrefix(s.log.key)
		span := keycodec.NewPrefixSpan(prefix)
		if err := batch.DeleteRange(engine.Span{Start: encodeHistoryOffsetKey(s.log.key, to+1), End: span.End}); err != nil {
			return toChannelError(err)
		}
	}
	if err := s.log.stageCatalog(batch); err != nil {
		return toChannelError(err)
	}
	storageChange, err := s.log.channelEntry.stageMQTTStorageReplacement(ctx, batch, to, nil, nil)
	if err != nil {
		return toChannelError(err)
	}
	defer storageChange.cancel()
	storageChange.submitted = true
	if err := batch.Commit(true); err != nil {
		return toChannelError(err)
	}
	if to < leo {
		s.log.leo.Store(to)
		s.log.loaded.Store(true)
		s.log.clearDurableProposalTailLocked()
	}
	return toChannelError(storageChange.finish(ctx))
}

// StoreSnapshotPayload stores snapshot payload bytes.
func (s *ChannelStore) StoreSnapshotPayload(payload []byte) error {
	if err := s.beginUse(); err != nil {
		return err
	}
	defer s.endUse()
	if err := s.log.storeSnapshotPayload(context.Background(), payload); err != nil {
		return toChannelError(err)
	}
	return nil
}

// LoadSnapshotPayload loads snapshot payload bytes, returning nil when missing.
func (s *ChannelStore) LoadSnapshotPayload() ([]byte, error) {
	if err := s.beginUse(); err != nil {
		return nil, err
	}
	defer s.endUse()
	payload, _, err := s.log.loadSnapshotPayload(context.Background())
	if err != nil {
		return nil, toChannelError(err)
	}
	return payload, nil
}

// InstallSnapshotAtomically stores snapshot payload, checkpoint, and history together.
func (s *ChannelStore) InstallSnapshotAtomically(ctx context.Context, snap channel.Snapshot, checkpoint channel.Checkpoint, epochPoint channel.EpochPoint) (uint64, error) {
	if err := s.beginUse(); err != nil {
		return 0, err
	}
	defer s.endUse()
	s.log.appendMu.Lock()
	defer s.log.appendMu.Unlock()
	s.log.checkpointMu.Lock()
	defer s.log.checkpointMu.Unlock()
	leo, err := s.log.loadLEOLocked(ctx)
	if err != nil {
		return 0, toChannelError(err)
	}
	_, err = s.log.installSnapshotLocked(ctx, Snapshot{Epoch: snap.Epoch, EndOffset: snap.EndOffset, Payload: snap.Payload}, checkpointFromChannel(checkpoint), epochPointFromChannel(epochPoint), leo)
	if err != nil {
		return 0, toChannelError(err)
	}
	return leo, nil
}

// LoadRetentionState loads durable local retention progress.
func (s *ChannelStore) LoadRetentionState() (channel.RetentionState, error) {
	if err := s.beginUse(); err != nil {
		return channel.RetentionState{}, err
	}
	defer s.endUse()
	state, ok, err := s.log.loadRetentionState(context.Background())
	if err != nil {
		return channel.RetentionState{}, toChannelError(err)
	}
	if !ok {
		return channel.RetentionState{}, nil
	}
	return retentionStateToChannel(state), nil
}

// ScanExpiredMessagePrefix scans the continuous local message prefix whose timestamps have expired.
func (s *ChannelStore) ScanExpiredMessagePrefix(fromSeq uint64, cutoff time.Time, limit int) (RetentionScanResult, error) {
	if err := s.beginUse(); err != nil {
		return RetentionScanResult{}, err
	}
	defer s.endUse()
	if fromSeq == 0 {
		fromSeq = 1
	}
	result := RetentionScanResult{FromSeq: fromSeq}
	if limit <= 0 {
		return result, nil
	}
	prefix := encodeMessageRowPrefix(s.log.key)
	span := keycodec.NewPrefixSpan(prefix)
	iter, err := s.log.db.engine.NewIter(engine.Span{Start: encodeMessageRowKey(s.log.key, fromSeq, messageHeaderFamilyID), End: span.End}, engine.IterOptions{})
	if err != nil {
		return RetentionScanResult{}, toChannelError(err)
	}
	defer iter.Close()
	expectedSeq := fromSeq
	for ok := iter.First(); ok && result.Count < limit; ok = iter.Next() {
		key := iter.Key()
		seq, familyID, ok := decodeMessageRowKey(s.log.key, key)
		if !ok {
			continue
		}
		if seq < expectedSeq {
			continue
		}
		if seq > expectedSeq {
			break
		}
		if familyID != messageHeaderFamilyID {
			return RetentionScanResult{}, channel.ErrCorruptState
		}
		value, err := iter.Value()
		if err != nil {
			return RetentionScanResult{}, toChannelError(err)
		}
		row := messageRow{MessageSeq: seq}
		if err := decodeMessageHeader(key, value, &row); err != nil {
			return RetentionScanResult{}, toChannelError(err)
		}
		msgTime, ok := messageRowTime(row)
		if !ok || msgTime.After(cutoff) {
			break
		}
		result.ThroughSeq = seq
		result.Count++
		expectedSeq = seq + 1
	}
	if err := iter.Error(); err != nil {
		return RetentionScanResult{}, toChannelError(err)
	}
	return result, nil
}

// messageRowTime returns the authoritative server timestamp for retention aging.
// Production v3 rows leave legacy Timestamp at 0 and store Unix-millisecond ServerTimestampMS.
// Legacy rows with an explicit Unix-second Timestamp keep that timestamp (using ServerTimestampMS
// for sub-second precision when both agree, such as v2-to-v3 migrated rows).
func messageRowTime(row messageRow) (time.Time, bool) {
	if row.Timestamp > 0 {
		if row.ServerTimestampMS > 0 && row.ServerTimestampMS/1000 == int64(row.Timestamp) {
			return time.UnixMilli(row.ServerTimestampMS), true
		}
		return time.Unix(int64(row.Timestamp), 0), true
	}
	if row.ServerTimestampMS > 0 {
		return time.UnixMilli(row.ServerTimestampMS), true
	}
	return time.Time{}, false
}

// AdoptRetentionBoundary records a local retention boundary and advances replay cursor.
func (s *ChannelStore) AdoptRetentionBoundary(ctx context.Context, throughSeq uint64, cursorName string) error {
	if err := s.beginUse(); err != nil {
		return err
	}
	defer s.endUse()
	if throughSeq == 0 {
		return channel.ErrInvalidArgument
	}
	if err := validateCursorName(cursorName); err != nil {
		return err
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	finishRetention := s.log.db.beginRetentionMutation()
	defer finishRetention()
	s.log.appendMu.Lock()
	defer s.log.appendMu.Unlock()
	leo, err := s.log.loadLEOLocked(ctx)
	if err != nil {
		return toChannelError(err)
	}
	state, err := s.loadRetentionState(ctx)
	if err != nil {
		return err
	}
	next := state
	next.LocalRetentionThroughSeq = maxUint64(next.LocalRetentionThroughSeq, throughSeq)
	next.RetainedMaxSeq = maxUint64(next.RetainedMaxSeq, maxUint64(leo, throughSeq))

	cursor, ok, err := s.loadCommittedDispatchCursor(cursorName)
	if err != nil {
		return err
	}
	nextCursor := cursor
	if !ok || cursor < next.LocalRetentionThroughSeq {
		nextCursor = next.LocalRetentionThroughSeq
	}
	if next == state && ok && cursor >= next.LocalRetentionThroughSeq {
		return nil
	}
	batch := s.log.db.engine.NewBatch()
	defer batch.Close()
	if next != state {
		if err := batch.Set(encodeRetentionStateKey(s.log.key), encodeRetentionState(next)); err != nil {
			return toChannelError(err)
		}
	}
	if !ok || cursor < next.LocalRetentionThroughSeq {
		if err := batch.Set(encodeCommittedCursorKey(s.log.key, cursorName), encodeUint64(nextCursor)); err != nil {
			return toChannelError(err)
		}
	}
	if err := s.log.stageCatalog(batch); err != nil {
		return toChannelError(err)
	}
	if err := batch.Commit(true); err != nil {
		return toChannelError(err)
	}
	if next.RetainedMaxSeq > s.log.leo.Load() {
		s.log.leo.Store(next.RetainedMaxSeq)
		s.log.loaded.Store(true)
		s.log.clearDurableProposalTailLocked()
	}
	return nil
}

// TrimMessagesThrough removes rows through an already-adopted retention boundary.
func (s *ChannelStore) TrimMessagesThrough(ctx context.Context, throughSeq uint64) error {
	_, err := s.TrimMessagesThroughLimit(ctx, throughSeq, RetentionTrimOptions{})
	return err
}

// TrimMessagesThroughLimit removes a bounded prefix through an already-adopted retention boundary.
func (s *ChannelStore) TrimMessagesThroughLimit(ctx context.Context, throughSeq uint64, opts RetentionTrimOptions) (RetentionTrimResult, error) {
	if throughSeq == 0 {
		return RetentionTrimResult{}, channel.ErrInvalidArgument
	}
	if err := s.beginUse(); err != nil {
		return RetentionTrimResult{}, err
	}
	defer s.endUse()
	if err := ctxErr(ctx); err != nil {
		return RetentionTrimResult{}, err
	}
	result, err := s.log.trimPrefixThroughLimit(ctx, throughSeq, opts, false)
	return result, toChannelError(err)
}

// LoadCommittedDispatchCursor loads the last dispatched sequence for a replay lane.
func (s *ChannelStore) LoadCommittedDispatchCursor(name string) (uint64, bool, error) {
	if err := s.beginUse(); err != nil {
		return 0, false, err
	}
	defer s.endUse()
	if err := validateCursorName(name); err != nil {
		return 0, false, err
	}
	return s.loadCommittedDispatchCursor(name)
}

// StoreCommittedDispatchCursor persists replay progress for a lane.
func (s *ChannelStore) StoreCommittedDispatchCursor(name string, seq uint64) error {
	if err := s.beginUse(); err != nil {
		return err
	}
	defer s.endUse()
	if err := validateCursorName(name); err != nil {
		return err
	}
	current, ok, err := s.loadCommittedDispatchCursor(name)
	if err != nil {
		return err
	}
	if ok && current >= seq {
		return nil
	}
	return s.storeCommittedDispatchCursor(name, seq, false)
}

// ConfirmCommittedDispatchCursorDurable syncs an existing cursor when it is at least minSeq.
func (s *ChannelStore) ConfirmCommittedDispatchCursorDurable(name string, minSeq uint64) (uint64, error) {
	if err := s.beginUse(); err != nil {
		return 0, err
	}
	defer s.endUse()
	if err := validateCursorName(name); err != nil {
		return 0, err
	}
	seq, ok, err := s.loadCommittedDispatchCursor(name)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, channel.ErrEmptyState
	}
	if seq < minSeq {
		return 0, channel.ErrCorruptState
	}
	if err := s.storeCommittedDispatchCursor(name, seq, true); err != nil {
		return 0, err
	}
	return seq, nil
}

// AdvanceCommittedDispatchCursorDurable durably moves a replay cursor forward.
func (s *ChannelStore) AdvanceCommittedDispatchCursorDurable(name string, seq uint64) error {
	if err := s.beginUse(); err != nil {
		return err
	}
	defer s.endUse()
	if err := validateCursorName(name); err != nil {
		return err
	}
	current, ok, err := s.loadCommittedDispatchCursor(name)
	if err != nil {
		return err
	}
	if ok && current > seq {
		return channel.ErrCorruptState
	}
	return s.storeCommittedDispatchCursor(name, seq, true)
}

func validateCursorName(name string) error {
	if name == "" {
		return channel.ErrInvalidArgument
	}
	return nil
}

func (s *ChannelStore) loadCommittedDispatchCursor(name string) (uint64, bool, error) {
	value, ok, err := s.log.db.engine.Get(encodeCommittedCursorKey(s.log.key, name))
	if err != nil || !ok {
		return 0, ok, toChannelError(err)
	}
	if len(value) != 8 {
		return 0, false, channel.ErrCorruptValue
	}
	return binary.BigEndian.Uint64(value), true, nil
}

func (s *ChannelStore) storeCommittedDispatchCursor(name string, seq uint64, sync bool) error {
	batch := s.log.db.engine.NewBatch()
	defer batch.Close()
	if err := batch.Set(encodeCommittedCursorKey(s.log.key, name), encodeUint64(seq)); err != nil {
		return toChannelError(err)
	}
	if err := s.log.stageCatalog(batch); err != nil {
		return toChannelError(err)
	}
	if err := batch.Commit(sync); err != nil {
		return toChannelError(err)
	}
	return nil
}

func (s *ChannelStore) validateRowsForAppend(ctx context.Context, rows []messageRow, mode AppendMode) error {
	seen := newAppendValidationSeen(len(rows))
	return s.validateRowsForAppendSeen(ctx, rows, mode, &seen)
}

func (s *ChannelStore) validateRowsForAppendSeen(ctx context.Context, rows []messageRow, mode AppendMode, seen *appendValidationSeen) error {
	if seen == nil {
		return channel.ErrInvalidArgument
	}
	cache := s.log.appendKeyCache
	scratch := acquireAppendValidationScratch()
	defer releaseAppendValidationScratch(scratch)
	for _, row := range rows {
		if err := s.log.validateAppendRow(ctx, row, seen, mode, cache, scratch); err != nil {
			return toChannelError(err)
		}
	}
	return nil
}

func (s *ChannelStore) commitPreparedRowsBatch(ctx context.Context, prepared []preparedCommitRows, lane string) error {
	return commitPreparedRowsBatchResult(ctx, s.engine, prepared, lane).Err
}

func commitPreparedRowsBatch(ctx context.Context, owner *Engine, prepared []preparedCommitRows, lane string) error {
	return commitPreparedRowsBatchResult(ctx, owner, prepared, lane).Err
}

func commitPreparedRowsBatchResult(ctx context.Context, owner *Engine, prepared []preparedCommitRows, lane string, observations ...rpctrace.CommitObservation) commit.SubmitResult {
	return commitPreparedRowsBatchResultWithSlabs(ctx, owner, prepared, lane, nil, nil, observations...)
}

func commitPreparedRowsBatchResultWithSlabs(ctx context.Context, owner *Engine, prepared []preparedCommitRows, lane string, singleBuf *singleExactAppendBuf, batchSlab *appendBatchSlab, observations ...rpctrace.CommitObservation) commit.SubmitResult {
	defer func() {
		releaseSingleExactAppendBuf(singleBuf)
		releaseAppendBatchSlab(batchSlab)
	}()
	if len(prepared) == 0 {
		return commit.SubmitResult{Outcome: commit.OutcomeDefinitelyNotCommitted}
	}
	var (
		singleEntry       *channelEntry
		singleCPLocked    bool
		appendEntries     []*channelEntry
		checkpointEntries []*channelEntry
		duplicate         bool
		registry          *channelRegistry
	)
	if len(prepared) == 1 {
		item := &prepared[0]
		if item.store == nil || item.store.log == nil || item.store.log.channelEntry == nil {
			return commit.SubmitResult{Outcome: commit.OutcomeDefinitelyNotCommitted, Err: channel.ErrInvalidArgument}
		}
		singleEntry = item.store.log.channelEntry
		singleCPLocked = item.checkpointLocked || item.hasCheckpoint
		registry = singleEntry.db.registry
	} else {
		var appendDst, cpDst []*channelEntry
		if batchSlab != nil {
			appendDst = batchSlab.appendEntries
			cpDst = batchSlab.checkpointEntries
		}
		appendEntries, checkpointEntries, duplicate = preparedCommitEntriesInto(prepared, appendDst, cpDst)
		if batchSlab != nil {
			if appendEntries != nil {
				batchSlab.appendEntries = appendEntries
			}
			if checkpointEntries != nil {
				batchSlab.checkpointEntries = checkpointEntries
			}
		}
		if len(appendEntries) == 0 {
			return commit.SubmitResult{Outcome: commit.OutcomeDefinitelyNotCommitted, Err: channel.ErrInvalidArgument}
		}
		if duplicate {
			unlockCommitEntries(appendEntries, checkpointEntries)
			return commit.SubmitResult{Outcome: commit.OutcomeDefinitelyNotCommitted, Err: channel.ErrInvalidArgument}
		}
		registry = appendEntries[0].db.registry
	}
	unlockAll := func() {
		if singleEntry != nil {
			if singleCPLocked {
				singleEntry.checkpointMu.Unlock()
			}
			singleEntry.appendMu.Unlock()
			return
		}
		unlockCommitEntries(appendEntries, checkpointEntries)
	}
	if err := ctxErr(ctx); err != nil {
		unlockAll()
		return commit.SubmitResult{Outcome: commit.OutcomeDefinitelyNotCommitted, Err: err}
	}
	if owner == nil {
		unlockAll()
		return commit.SubmitResult{Outcome: commit.OutcomeDefinitelyNotCommitted, Err: channel.ErrInvalidArgument}
	}
	owner.mu.Lock()
	physical := owner.engine
	committer := owner.committer
	owner.mu.Unlock()
	if physical == nil {
		unlockAll()
		return commit.SubmitResult{Outcome: commit.OutcomeDefinitelyNotCommitted, Err: channel.ErrClosed}
	}
	var reservations []commitStorageReservation
	for _, item := range prepared {
		e := item.store.log.channelEntry
		charges, n, err := e.prepareMQTTStorage(ctx, item.rows, item.proposals)
		if err != nil {
			for _, r := range reservations {
				r.entry.db.mqttStorage.cancelReservation(r.bytes)
			}
			unlockAll()
			return commit.SubmitResult{Outcome: commit.OutcomeDefinitelyNotCommitted, Err: toChannelError(err)}
		}
		if len(charges) > 0 || n > 0 {
			reservations = append(reservations, commitStorageReservation{entry: e, charges: charges, bytes: n})
		}
	}
	var ownership *commitOwnership
	var err error
	if singleEntry != nil {
		ownership, err = newSingleCommitOwnership(registry, singleEntry, singleCPLocked)
	} else {
		ownership, err = newCommitOwnership(registry, appendEntries, checkpointEntries)
	}
	if err != nil {
		for _, r := range reservations {
			r.entry.db.mqttStorage.cancelReservation(r.bytes)
		}
		return commit.SubmitResult{Outcome: commit.OutcomeDefinitelyNotCommitted, Err: toChannelError(err)}
	}
	ownership.singleBuf = singleBuf
	ownership.batchSlab = batchSlab
	singleBuf = nil
	batchSlab = nil
	if len(prepared) == 1 {
		ownership.mutations = ownership.singleMutation[:1]
	} else if cap(ownership.mutationsBuf) >= len(prepared) {
		ownership.mutations = ownership.mutationsBuf[:len(prepared)]
	} else {
		allocCap := nextPooledAppendSlabCap(len(prepared), maxPooledCommitMutations)
		ownership.mutationsBuf = make([]preparedCommitMutation, len(prepared), allocCap)
		ownership.mutations = ownership.mutationsBuf
	}
	for i := range prepared {
		item := &prepared[i]
		ownership.mutations[i] = preparedCommitMutation{
			entry:         item.store.log.channelEntry,
			rows:          item.rows,
			hasCheckpoint: item.hasCheckpoint,
			checkpoint:    item.checkpoint,
			point:         item.point,
			proposals:     item.proposals,
			entries:       item.entries,
			nextLEO:       item.nextLEO,
			promise:       item.promise,
		}
	}
	ownership.reservations = reservations
	var commitObservation rpctrace.CommitObservation
	for _, observation := range observations {
		commitObservation = rpctrace.CombineCommitObservations(commitObservation, observation)
	}
	request := commit.Request{
		CommitObservation: commitObservation,
		Lane:              commit.Lane{Name: commitRowsLaneName(lane), Priority: commitRowsPriority(lane)},
		Partition:         preparedRowsPartition(prepared, lane),
		Records:           preparedRowsRecordCount(prepared),
		Bytes:             preparedRowsBytes(prepared),
		Build:             ownership.buildFn,
		Publish:           ownership.publishFn,
		Finalize:          ownership.finalizeFn,
	}
	if committer != nil {
		result := committer.SubmitWithOutcome(ctx, request)
		if result.Outcome == commit.OutcomeDefinitelyNotCommitted {
			for _, r := range reservations {
				r.entry.db.mqttStorage.cancelReservation(r.bytes)
			}
		}
		result.Err = toChannelError(result.Err)
		return result
	}
	defer ownership.finalize()
	batch := physical.NewBatch()
	batch.MarkTracked()
	defer batch.Close()
	if err := request.Build(batch); err != nil {
		for _, r := range reservations {
			r.entry.db.mqttStorage.cancelReservation(r.bytes)
		}
		return commit.SubmitResult{Outcome: commit.OutcomeDefinitelyNotCommitted, Err: err}
	}
	if err := batch.Commit(true); err != nil {
		return commit.SubmitResult{Outcome: commit.OutcomeUnknown, Err: toChannelError(err)}
	}
	return commit.SubmitResult{Outcome: commit.OutcomeCommitted, Err: request.Publish()}
}

func preparedRowsRecordCount(prepared []preparedCommitRows) int {
	total := 0
	for _, item := range prepared {
		total += len(item.rows)
	}
	return total
}

func preparedRowsBytes(prepared []preparedCommitRows) int {
	total := 0
	for _, item := range prepared {
		total += messageRowsBytes(item.rows)
		total += len(item.proposals) * 2 * durableProposalRecordSize
		total += len(item.entries) * durableEntryIdentitySize
	}
	return total
}

func preparedRowsPartition(prepared []preparedCommitRows, lane string) string {
	for _, item := range prepared {
		if item.store != nil && item.store.key != "" {
			return string(item.store.key)
		}
	}
	return commitRowsLaneName(lane) + ":batch"
}

func commitRowsLaneName(lane string) string {
	if lane == "" {
		return commitLaneMessageAppend
	}
	return lane
}

func commitRowsPriority(lane string) commit.Priority {
	switch lane {
	case commitLaneFollowerApply, commitLaneReplicaForeground, commitLaneReplicaTrailing:
		return commit.PriorityNormal
	default:
		return commit.PriorityHigh
	}
}

func (e *channelEntry) stageCommitRows(batch *engine.Batch, rows []messageRow, checkpoint *Checkpoint, point *EpochPoint, proposals []durableProposalRecord, entries []quorumlog.EntryIdentity, keepThrough uint64) (func(), error) {
	finishMQTT, err := e.stageMQTTActivation(batch, checkpoint, proposals, keepThrough)
	if err != nil {
		return nil, toChannelError(err)
	}
	succeeded := false
	defer func() {
		if !succeeded && finishMQTT != nil {
			finishMQTT()
		}
	}()
	if err := e.stageMQTTReplayAnchors(batch, rows, checkpoint, proposals, keepThrough); err != nil {
		return nil, toChannelError(err)
	}
	if err := e.stageMQTTReplayRetirements(batch, rows, checkpoint, proposals, keepThrough); err != nil {
		return nil, toChannelError(err)
	}
	if err := e.stageMessageRows(context.Background(), batch, rows); err != nil {
		return nil, toChannelError(err)
	}
	var keyScratch *[keyScratchBufSize]byte
	if checkpoint != nil || len(proposals) > 0 || len(entries) > 0 {
		keyScratch = borrowKeyScratch()
		defer releaseKeyScratch(keyScratch)
	}
	if checkpoint != nil {
		cpKey := e.appendKeyCache.appendSystemPrefix(keyScratch[:0], e.key, messageSystemIDCheckpoint)
		var cpVal [24]byte
		if err := batch.Set(cpKey, putCheckpoint(&cpVal, *checkpoint)); err != nil {
			return nil, toChannelError(err)
		}
	}
	if point != nil {
		if err := e.writeHistoryPoint(batch, *point); err != nil {
			return nil, toChannelError(err)
		}
	}
	for _, proposal := range proposals {
		var propVal [durableProposalRecordSize]byte
		value := putDurableProposalRecord(&propVal, proposal)
		lastKey := e.appendKeyCache.appendSystemPrefix(keyScratch[:0], e.key, messageSystemIDProposalByLast)
		lastKey = keycodec.AppendUint64(lastKey, proposal.manifest.LastOffset)
		if err := batch.Set(lastKey, value); err != nil {
			return nil, toChannelError(err)
		}
		cmdKey := e.appendKeyCache.appendSystemPrefix(keyScratch[:0], e.key, messageSystemIDProposalByCommand)
		cmdKey = append(cmdKey, proposal.manifest.CommandID[:]...)
		if err := batch.Set(cmdKey, value); err != nil {
			return nil, toChannelError(err)
		}
	}
	if len(entries) > 0 {
		if len(entries) != len(rows) {
			return nil, channel.ErrCorruptState
		}
		var entryVal [durableEntryIdentitySize]byte
		for index, entry := range entries {
			if entry.Index != rows[index].MessageSeq {
				return nil, channel.ErrCorruptState
			}
			entryKey := e.appendKeyCache.appendSystemPrefix(keyScratch[:0], e.key, messageSystemIDEntryIdentity)
			entryKey = keycodec.AppendUint64(entryKey, entry.Index)
			if err := batch.Set(entryKey, putDurableEntryIdentity(&entryVal, entry)); err != nil {
				return nil, toChannelError(err)
			}
		}
	}
	if len(rows) > 0 {
		if err := e.stageCatalogForAppend(batch, rows[0].MessageSeq); err != nil {
			return nil, toChannelError(err)
		}
	} else if err := e.stageCatalog(batch); err != nil {
		return nil, toChannelError(err)
	}
	succeeded = true
	return finishMQTT, nil
}

func (e *channelEntry) publishCommittedRows(rows []messageRow, nextLEO uint64, proposals []durableProposalRecord, entries []quorumlog.EntryIdentity) {
	if len(rows) > 0 {
		e.leo.Store(nextLEO)
		e.loaded.Store(true)
		e.publishDurableProposalTailLocked(proposals, entries, nextLEO)
	}
}

func messageRowsBytes(rows []messageRow) int {
	total := 0
	for _, row := range rows {
		total += len(row.Payload) + len(row.PublicationMetadata)
	}
	return total
}

func (s *ChannelStore) shouldAppendEpochPoint(ctx context.Context, point channel.EpochPoint) (bool, error) {
	points, ok, err := s.log.loadHistory(ctx)
	if err != nil {
		return false, toChannelError(err)
	}
	if !ok {
		points = nil
	}
	shouldWrite, err := shouldAppendHistoryPoint(points, epochPointFromChannel(point))
	if err != nil {
		return false, toChannelError(err)
	}
	return shouldWrite, nil
}

func (s *ChannelStore) loadRetentionState(ctx context.Context) (RetentionState, error) {
	state, ok, err := s.log.loadRetentionState(ctx)
	if err != nil {
		return RetentionState{}, toChannelError(err)
	}
	if !ok {
		return RetentionState{}, nil
	}
	return state, nil
}

func (s *ChannelStore) retentionStateAfterTruncate(ctx context.Context, to uint64) (RetentionState, bool, error) {
	state, ok, err := s.log.loadRetentionState(ctx)
	if err != nil || !ok {
		return RetentionState{}, false, toChannelError(err)
	}
	if to < state.LocalRetentionThroughSeq {
		return RetentionState{}, false, channel.ErrCorruptState
	}
	next := state
	if next.RetainedMaxSeq > to {
		next.RetainedMaxSeq = to
	}
	if next == state {
		return RetentionState{}, false, nil
	}
	return next, true, nil
}

func (l *ChannelLog) readRows(ctx context.Context, fromSeq uint64, maxSeq uint64, opts ReadOptions) ([]messageRow, error) {
	return readRowsRaw(ctx, l.db, l.key, fromSeq, maxSeq, opts)
}

func readRowsRaw(ctx context.Context, db *MessageDB, channelKey ChannelKey, fromSeq uint64, maxSeq uint64, opts ReadOptions) ([]messageRow, error) {
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	rows := make([]messageRow, 0, boundedCapacity(16, opts.Limit))
	if err := scanMessageRowsForwardRaw(ctx, db, channelKey, nil, "", fromSeq, maxSeq, opts, func(row messageRow) bool {
		rows = append(rows, row)
		return true
	}); err != nil {
		return nil, err
	}
	return rows, nil
}

func (l *ChannelLog) readRowsReverse(ctx context.Context, fromSeq uint64, opts ReadOptions) ([]messageRow, error) {
	if fromSeq == 0 {
		l.appendMu.Lock()
		leo, err := l.loadLEOLocked(ctx)
		l.appendMu.Unlock()
		if err != nil {
			return nil, err
		}
		fromSeq = leo
	}
	return readMessageRowsReverseRaw(ctx, l.db, l.key, fromSeq, opts)
}

func compatibilityRowsFromMessagesInto(dst []messageRow, startSeq uint64, messages []AppendMessageRecord) ([]messageRow, error) {
	if len(messages) == 0 {
		return nil, nil
	}
	if startSeq == 0 {
		return nil, channel.ErrInvalidArgument
	}
	var rows []messageRow
	if cap(dst) >= len(messages) {
		rows = dst[:0]
	} else {
		rows = make([]messageRow, 0, len(messages))
	}
	for i := range messages {
		rec := &messages[i]
		msg := &rec.Message
		expectedSeq := startSeq + uint64(i)
		if msg.MessageSeq != 0 && msg.MessageSeq != expectedSeq {
			return nil, channel.ErrCorruptState
		}
		if msg.MessageID == 0 {
			return nil, channel.ErrCorruptValue
		}
		payload := msg.Payload
		if len(payload) > 0 {
			payload = payload[:len(payload):len(payload)]
		}
		pubMeta := msg.PublicationMetadata
		if len(pubMeta) > 0 {
			pubMeta = pubMeta[:len(pubMeta):len(pubMeta)]
		}
		row := messageRow{
			MessageSeq:          expectedSeq,
			MessageID:           msg.MessageID,
			FramerFlags:         messageFramerFlags(msg.Framer),
			Setting:             byte(msg.Setting),
			StreamFlag:          byte(msg.StreamFlag),
			MsgKey:              msg.MsgKey,
			Expire:              uint64(msg.Expire),
			ClientSeq:           msg.ClientSeq,
			ClientMsgNo:         msg.ClientMsgNo,
			StreamNo:            msg.StreamNo,
			StreamID:            msg.StreamID,
			Timestamp:           int64(msg.Timestamp),
			ServerTimestampMS:   msg.ServerTimestampMS,
			ChannelID:           msg.ChannelID,
			ChannelType:         msg.ChannelType,
			Topic:               msg.Topic,
			FromUID:             msg.FromUID,
			Payload:             payload,
			PayloadHash:         hashPayload(payload),
			PublicationMetadata: pubMeta,
		}
		if rec.SizeBytes > 0 {
			row.PayloadSize = uint64(rec.SizeBytes)
		}
		if len(pubMeta) > 0 {
			if err := row.validate(); err != nil {
				return nil, channel.ErrCorruptValue
			}
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func compatibilityRowsFromRecords(startSeq uint64, records []channel.Record) ([]messageRow, error) {
	return compatibilityRowsFromRecordsInto(nil, startSeq, records, "")
}

func compatibilityRowsFromRecordsInto(dst []messageRow, startSeq uint64, records []channel.Record, expectedChannelID string) ([]messageRow, error) {
	if len(records) == 0 {
		return nil, nil
	}
	if startSeq == 0 {
		return nil, channel.ErrInvalidArgument
	}
	var rows []messageRow
	if cap(dst) >= len(records) {
		rows = dst[:0]
	} else {
		rows = make([]messageRow, 0, len(records))
	}
	for i := range records {
		record := &records[i]
		expectedSeq := startSeq + uint64(i)
		if record.Index != 0 && record.Index != expectedSeq {
			return nil, channel.ErrCorruptState
		}
		row, err := decodeCompatibilityRecordPayloadWithOwnership(record.Payload, false, expectedChannelID)
		if err != nil {
			return nil, err
		}
		if record.ID != 0 && record.ID != row.MessageID {
			return nil, channel.ErrCorruptState
		}
		row.MessageSeq = expectedSeq
		if record.SizeBytes > 0 {
			row.PayloadSize = uint64(record.SizeBytes)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func decodeCompatibilityRecordPayload(payload []byte) (messageRow, error) {
	return decodeCompatibilityRecordPayloadWithOwnership(payload, true, "")
}

// decodeCompatibilityRecordPayloadBorrowed decodes an immutable record payload
// without copying Payload or PublicationMetadata bytes when the caller keeps
// the input slice alive through synchronous commit staging.
func decodeCompatibilityRecordPayloadBorrowed(payload []byte) (messageRow, error) {
	return decodeCompatibilityRecordPayloadWithOwnership(payload, false, "")
}

func decodeCompatibilityRecordPayloadWithOwnership(payload []byte, cloneBytes bool, expectedChannelID string) (messageRow, error) {
	if len(payload) < channel.DurableMessageHeaderSize {
		return messageRow{}, io.ErrUnexpectedEOF
	}
	if payload[0] != channel.DurableMessageCodecVersion && payload[0] != channel.PublicationMessageCodecVersion {
		return messageRow{}, channel.ErrCorruptValue
	}
	row := messageRow{
		MessageID:   binary.BigEndian.Uint64(payload[1:9]),
		FramerFlags: payload[9],
		Setting:     payload[10],
		StreamFlag:  payload[11],
		ChannelType: payload[12],
		Expire:      uint64(binary.BigEndian.Uint32(payload[13:17])),
		ClientSeq:   binary.BigEndian.Uint64(payload[17:25]),
		StreamID:    binary.BigEndian.Uint64(payload[25:33]),
		Timestamp:   int64(int32(binary.BigEndian.Uint32(payload[33:37]))),
		PayloadHash: binary.BigEndian.Uint64(payload[37:45]),
	}
	if row.MessageID == 0 {
		return messageRow{}, channel.ErrCorruptValue
	}
	pos := channel.DurableMessageHeaderSize
	var (
		rawStrings [6][]byte
		err        error
	)
	for i := range rawStrings {
		rawStrings[i], pos, err = readCompatibilityBytes(payload, pos)
		if err != nil {
			return messageRow{}, err
		}
	}
	// Reuse expectedChannelID without allocation when it matches verbatim, and
	// pack all remaining non-empty string fields into a single pure-Go arena.
	if len(expectedChannelID) > 0 && len(rawStrings[3]) == len(expectedChannelID) && string(rawStrings[3]) == expectedChannelID {
		row.ChannelID = expectedChannelID
		rawStrings[3] = nil
	}
	nonEmpty := 0
	totalStrBytes := 0
	lastIdx := -1
	for i, raw := range rawStrings {
		if len(raw) > 0 {
			nonEmpty++
			totalStrBytes += len(raw)
			lastIdx = i
		}
	}
	switch nonEmpty {
	case 0:
	case 1:
		s := string(rawStrings[lastIdx])
		switch lastIdx {
		case 0:
			row.MsgKey = s
		case 1:
			row.ClientMsgNo = s
		case 2:
			row.StreamNo = s
		case 3:
			row.ChannelID = s
		case 4:
			row.Topic = s
		case 5:
			row.FromUID = s
		}
	default:
		var sb strings.Builder
		sb.Grow(totalStrBytes)
		for _, raw := range rawStrings {
			if len(raw) > 0 {
				sb.Write(raw)
			}
		}
		packed := sb.String()
		cur := 0
		if n := len(rawStrings[0]); n > 0 {
			row.MsgKey = packed[cur : cur+n]
			cur += n
		}
		if n := len(rawStrings[1]); n > 0 {
			row.ClientMsgNo = packed[cur : cur+n]
			cur += n
		}
		if n := len(rawStrings[2]); n > 0 {
			row.StreamNo = packed[cur : cur+n]
			cur += n
		}
		if n := len(rawStrings[3]); n > 0 {
			row.ChannelID = packed[cur : cur+n]
			cur += n
		}
		if n := len(rawStrings[4]); n > 0 {
			row.Topic = packed[cur : cur+n]
			cur += n
		}
		if n := len(rawStrings[5]); n > 0 {
			row.FromUID = packed[cur : cur+n]
		}
	}
	row.Payload, pos, err = readCompatibilityBytes(payload, pos)
	if err != nil {
		return messageRow{}, err
	}
	if cloneBytes {
		row.Payload = append([]byte(nil), row.Payload...)
	} else {
		row.Payload = row.Payload[:len(row.Payload):len(row.Payload)]
	}
	if payload[0] == channel.PublicationMessageCodecVersion {
		if len(payload)-pos < 8 {
			return messageRow{}, channel.ErrCorruptValue
		}
		row.ServerTimestampMS = int64(binary.BigEndian.Uint64(payload[pos : pos+8]))
		pos += 8
		row.PublicationMetadata, pos, err = readCompatibilityBytes(payload, pos)
		if err != nil || pos != len(payload) || len(row.PublicationMetadata) == 0 {
			return messageRow{}, channel.ErrCorruptValue
		}
		if err := row.validate(); err != nil {
			return messageRow{}, channel.ErrCorruptValue
		}
		if cloneBytes {
			row.PublicationMetadata = bytes.Clone(row.PublicationMetadata)
		} else {
			row.PublicationMetadata = row.PublicationMetadata[:len(row.PublicationMetadata):len(row.PublicationMetadata)]
		}
	} else if serverTimestampMS, ok := decodeCompatibilityServerTimestamp(payload, pos); ok {
		row.ServerTimestampMS = serverTimestampMS
	}
	row.PayloadSize = uint64(len(row.Payload))
	if row.PayloadHash == 0 {
		row.PayloadHash = hashPayload(row.Payload)
	}
	return row, nil
}

func compatibilityRecordFromRow(row messageRow) (channel.Record, error) {
	if err := row.validate(); err != nil {
		return channel.Record{}, toChannelError(err)
	}
	payloadHash := row.PayloadHash
	if payloadHash == 0 {
		payloadHash = hashPayload(row.Payload)
	}
	size := channel.DurableMessageHeaderSize
	for _, fieldSize := range []int{len(row.MsgKey), len(row.ClientMsgNo), len(row.StreamNo), len(row.ChannelID), len(row.Topic), len(row.FromUID), len(row.Payload)} {
		if fieldSize > math.MaxUint32 {
			return channel.Record{}, channel.ErrInvalidArgument
		}
		size += 4 + fieldSize
	}
	version := channel.DurableMessageCodecVersion
	if len(row.PublicationMetadata) != 0 {
		version = channel.PublicationMessageCodecVersion
		size += 8 + 4 + len(row.PublicationMetadata)
	} else if row.ServerTimestampMS != 0 {
		size += compatibilityServerTimestampSize
	}
	payload := make([]byte, 0, size)
	payload = append(payload, version)
	payload = binary.BigEndian.AppendUint64(payload, row.MessageID)
	payload = append(payload, row.FramerFlags, row.Setting, row.StreamFlag, row.ChannelType)
	payload = binary.BigEndian.AppendUint32(payload, uint32(row.Expire))
	payload = binary.BigEndian.AppendUint64(payload, row.ClientSeq)
	payload = binary.BigEndian.AppendUint64(payload, row.StreamID)
	payload = binary.BigEndian.AppendUint32(payload, uint32(row.Timestamp))
	payload = binary.BigEndian.AppendUint64(payload, payloadHash)
	payload = appendCompatibilityString(payload, row.MsgKey)
	payload = appendCompatibilityString(payload, row.ClientMsgNo)
	payload = appendCompatibilityString(payload, row.StreamNo)
	payload = appendCompatibilityString(payload, row.ChannelID)
	payload = appendCompatibilityString(payload, row.Topic)
	payload = appendCompatibilityString(payload, row.FromUID)
	payload = appendCompatibilityBytes(payload, row.Payload)
	if version == channel.PublicationMessageCodecVersion {
		payload = binary.BigEndian.AppendUint64(payload, uint64(row.ServerTimestampMS))
		payload = appendCompatibilityBytes(payload, row.PublicationMetadata)
	} else {
		payload = appendCompatibilityServerTimestamp(payload, row.ServerTimestampMS)
	}
	return channel.Record{ID: row.MessageID, Index: row.MessageSeq, Payload: payload, SizeBytes: len(payload)}, nil
}

func defaultMissingServerTimestampMS(rows []messageRow, serverTimestampMS int64) {
	if serverTimestampMS == 0 {
		serverTimestampMS = time.Now().UnixMilli()
	}
	for i := range rows {
		if rows[i].ServerTimestampMS == 0 {
			rows[i].ServerTimestampMS = serverTimestampMS
		}
	}
}

func recordsFromRows(rows []messageRow) ([]channel.Record, error) {
	records := make([]channel.Record, 0, len(rows))
	for _, row := range rows {
		record, err := compatibilityRecordFromRow(row)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, nil
}

func readCompatibilityString(payload []byte, pos int) (string, int, error) {
	value, next, err := readCompatibilityBytes(payload, pos)
	if err != nil {
		return "", pos, err
	}
	return string(value), next, nil
}

func readCompatibilityBytes(payload []byte, pos int) ([]byte, int, error) {
	if len(payload)-pos < 4 {
		return nil, pos, io.ErrUnexpectedEOF
	}
	size := int(binary.BigEndian.Uint32(payload[pos : pos+4]))
	pos += 4
	if len(payload)-pos < size {
		return nil, pos, io.ErrUnexpectedEOF
	}
	return payload[pos : pos+size], pos + size, nil
}

func appendCompatibilityString(dst []byte, value string) []byte {
	dst = binary.BigEndian.AppendUint32(dst, uint32(len(value)))
	return append(dst, value...)
}

func appendCompatibilityBytes(dst []byte, value []byte) []byte {
	dst = binary.BigEndian.AppendUint32(dst, uint32(len(value)))
	return append(dst, value...)
}

var compatibilityServerTimestampMagic = [...]byte{'w', 'k', 't', 's'}

const compatibilityServerTimestampSize = 12

func appendCompatibilityServerTimestamp(dst []byte, serverTimestampMS int64) []byte {
	if serverTimestampMS == 0 {
		return dst
	}
	dst = append(dst, compatibilityServerTimestampMagic[:]...)
	return binary.BigEndian.AppendUint64(dst, uint64(serverTimestampMS))
}

func decodeCompatibilityServerTimestamp(payload []byte, pos int) (int64, bool) {
	if len(payload)-pos < compatibilityServerTimestampSize {
		return 0, false
	}
	if !bytes.Equal(payload[pos:pos+len(compatibilityServerTimestampMagic)], compatibilityServerTimestampMagic[:]) {
		return 0, false
	}
	return int64(binary.BigEndian.Uint64(payload[pos+len(compatibilityServerTimestampMagic) : pos+compatibilityServerTimestampSize])), true
}

func channelMessageFromRow(row messageRow) channel.Message {
	row.Payload = append([]byte(nil), row.Payload...)
	row.PublicationMetadata = bytes.Clone(row.PublicationMetadata)
	return channelMessageFromOwnedRow(row)
}

// channelMessageFromOwnedRow transfers a decoded row's independent payload.
// The caller must discard the row after conversion, never pass shared data.
func channelMessageFromOwnedRow(row messageRow) channel.Message {
	return channel.Message{
		MessageID:           row.MessageID,
		MessageSeq:          row.MessageSeq,
		Framer:              decodeMessageRowFramerFlags(row.FramerFlags),
		Setting:             frame.Setting(row.Setting),
		MsgKey:              row.MsgKey,
		Expire:              uint32(row.Expire),
		ClientSeq:           row.ClientSeq,
		ClientMsgNo:         row.ClientMsgNo,
		StreamNo:            row.StreamNo,
		StreamID:            row.StreamID,
		StreamFlag:          frame.StreamFlag(row.StreamFlag),
		Timestamp:           int32(row.Timestamp),
		ChannelID:           row.ChannelID,
		ChannelType:         row.ChannelType,
		Topic:               row.Topic,
		FromUID:             row.FromUID,
		ServerTimestampMS:   row.ServerTimestampMS,
		Payload:             row.Payload,
		PublicationMetadata: row.PublicationMetadata,
	}
}

func decodeMessageRowFramerFlags(flags uint8) frame.Framer {
	return frame.Framer{
		NoPersist:        flags&1 != 0,
		RedDot:           flags&2 != 0,
		SyncOnce:         flags&4 != 0,
		DUP:              flags&8 != 0,
		HasServerVersion: flags&16 != 0,
		End:              flags&32 != 0,
	}
}

func checkpointFromChannel(checkpoint channel.Checkpoint) Checkpoint {
	return Checkpoint{Epoch: checkpoint.Epoch, LogStartOffset: checkpoint.LogStartOffset, HW: checkpoint.HW}
}

func checkpointToChannel(checkpoint Checkpoint) channel.Checkpoint {
	return channel.Checkpoint{Epoch: checkpoint.Epoch, LogStartOffset: checkpoint.LogStartOffset, HW: checkpoint.HW}
}

func epochPointFromChannel(point channel.EpochPoint) EpochPoint {
	return EpochPoint{Epoch: point.Epoch, StartOffset: point.StartOffset}
}

func epochPointToChannel(point EpochPoint) channel.EpochPoint {
	return channel.EpochPoint{Epoch: point.Epoch, StartOffset: point.StartOffset}
}

func retentionStateToChannel(state RetentionState) channel.RetentionState {
	return channel.RetentionState{
		LocalRetentionThroughSeq:    state.LocalRetentionThroughSeq,
		PhysicalRetentionThroughSeq: state.PhysicalRetentionThroughSeq,
		RetainedMaxSeq:              state.RetainedMaxSeq,
	}
}

func validateChannelCheckpoint(checkpoint channel.Checkpoint) error {
	if checkpoint.LogStartOffset > checkpoint.HW {
		return channel.ErrCorruptState
	}
	return nil
}

func encodeUint64(value uint64) []byte {
	return binary.BigEndian.AppendUint64(nil, value)
}

func maxUint64(a, b uint64) uint64 {
	if a > b {
		return a
	}
	return b
}

func ctxErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

func toChannelError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, dberrors.ErrClosed) {
		return fmt.Errorf("%w: %v", channel.ErrClosed, err)
	}
	if errors.Is(err, dberrors.ErrInvalidArgument) {
		return fmt.Errorf("%w: %v", channel.ErrInvalidArgument, err)
	}
	if errors.Is(err, dberrors.ErrCorruptValue) || errors.Is(err, dberrors.ErrChecksumMismatch) {
		return fmt.Errorf("%w: %v", channel.ErrCorruptValue, err)
	}
	if errors.Is(err, dberrors.ErrCorruptState) || errors.Is(err, dberrors.ErrConflict) {
		return fmt.Errorf("%w: %v", channel.ErrCorruptState, err)
	}
	return err
}

// LookupMessagesByClientMsgNo reads a bounded identity-index result within the
// authority-selected visibility interval. No range scan or partial success is used.
func (s *ChannelStore) LookupMessagesByClientMsgNo(ctx context.Context, key string, minSeq, maxSeq uint64, limit, maxBytes int) ([]channel.Message, error) {
	if err := s.beginUse(); err != nil {
		return nil, err
	}
	defer s.endUse()
	before := maxSeq + 1
	page, err := s.log.listByClientMsgNoBounded(ctx, key, before, limit, minSeq, 4096, maxBytes)
	if err != nil {
		return nil, toChannelError(err)
	}
	if page.HasMore {
		return nil, channel.ErrInvalidArgument
	}
	out := make([]channel.Message, 0, len(page.Messages))
	for _, m := range page.Messages {
		row, ok, err := s.log.getRowBySeq(ctx, m.MessageSeq)
		if err != nil {
			return nil, toChannelError(err)
		}
		if !ok {
			return nil, channel.ErrCorruptState
		}
		out = append(out, channelMessageFromRow(row))
	}
	return out, nil
}

// copyCommitCohortRef detaches optional observation metadata from its producer.
func copyCommitCohortRef(ref *rpctrace.CommitCohortRef) *rpctrace.CommitCohortRef {
	if ref == nil {
		return nil
	}
	copy := *ref
	return &copy
}

// authorityWriterFence rejects an exact append whose writer authority is lower
// than the replica's durable promise. An item without an explicit writer is
// fenced by its proposal's own authority. Non-exact appends are not replicated
// log writes and are unaffected.
func authorityWriterFence(item AppendBatchItem, promise AuthorityPromise, present bool, loadErr error) error {
	writer := item.WriterAuthority
	if !item.ExactBaseOffset {
		if writer != nil {
			return channel.ErrInvalidArgument
		}
		return nil
	}
	if writer == nil {
		writer = &AuthorityPromise{
			ChannelEpoch: item.Proposal.ChannelEpoch, LeaderTerm: item.Proposal.LeaderTerm, FenceVersion: item.Proposal.FenceVersion,
		}
	} else if writer.IsZero() {
		return channel.ErrInvalidArgument
	}
	if loadErr != nil {
		return toChannelError(loadErr)
	}
	if present && writer.Compare(promise) < 0 {
		return channel.ErrStaleAuthority
	}
	return nil
}
