package metrics

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

var storageStores = []string{
	"meta",
	"raft",
	"channel_log",
	"controller_meta",
	"controller_raft",
}

var storageCommitRequestDurationBuckets = []float64{0.0005, 0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 15, 30}

const channelLogStorageStore = "channel_log"

type StorageMetrics struct {
	diskUsageBytes                  *prometheus.GaugeVec
	pebbleDiskUsageBytes            *prometheus.GaugeVec
	pebbleReadAmplification         *prometheus.GaugeVec
	pebbleBlockCacheSizeBytes       *prometheus.GaugeVec
	pebbleBlockCacheHits            *prometheus.GaugeVec
	pebbleBlockCacheMisses          *prometheus.GaugeVec
	pebbleMemTableReservedSizeBytes *prometheus.GaugeVec
	pebbleMemTableSizeBytes         *prometheus.GaugeVec
	pebbleMemTableCount             *prometheus.GaugeVec
	pebbleWALFiles                  *prometheus.GaugeVec
	pebbleWALSizeBytes              *prometheus.GaugeVec
	pebbleWALPhysicalSizeBytes      *prometheus.GaugeVec
	pebbleWALBytesIn                *prometheus.GaugeVec
	pebbleWALBytesWritten           *prometheus.GaugeVec
	pebbleSSTableSizeBytes          *prometheus.GaugeVec
	pebbleFlushBytesWritten         *prometheus.GaugeVec
	pebbleCompactionBytesRead       *prometheus.GaugeVec
	pebbleCompactionBytesWritten    *prometheus.GaugeVec
	pebbleFlushCount                *prometheus.GaugeVec
	pebbleFlushesInProgress         *prometheus.GaugeVec
	pebbleCompactionCount           *prometheus.GaugeVec
	pebbleCompactionEstimatedDebt   *prometheus.GaugeVec
	pebbleCompactionInProgressBytes *prometheus.GaugeVec
	pebbleCompactionsInProgress     *prometheus.GaugeVec
	pebbleWriteStalls               *prometheus.GaugeVec
	pebbleWriteStallSeconds         *prometheus.GaugeVec
	pebbleWriteStallMaxSeconds      *prometheus.GaugeVec
	pebbleWriteStallActive          *prometheus.GaugeVec
	pebbleWALFsyncCount             *prometheus.GaugeVec
	pebbleWALFsyncSeconds           *prometheus.GaugeVec
	pebbleWALFsyncSlow              *prometheus.GaugeVec
	pebbleDiskSlowEvents            *prometheus.GaugeVec
	pebbleDiskSlowMaxSeconds        *prometheus.GaugeVec
	messageExactFreshAppends        *prometheus.GaugeVec
	messagePredecessorCacheHits     *prometheus.GaugeVec
	messagePredecessorValidations   *prometheus.GaugeVec
	messageIdempotencyNegativeSkips *prometheus.GaugeVec
	messageIdempotencyPointReads    *prometheus.GaugeVec
	commitQueueDepth                *prometheus.GaugeVec
	commitBatchRecords              *prometheus.HistogramVec
	commitBatchBytes                *prometheus.HistogramVec
	commitBatchRequests             *prometheus.HistogramVec
	commitBatchDuration             *prometheus.HistogramVec
	// commitBatchSnapshot publishes all batch families from one observation cut.
	commitBatchSnapshot      *storageCommitBatchSnapshot
	commitBatchSeries        map[[2]string]*storageCommitBatchSeries
	pebbleSeriesMu           sync.RWMutex
	pebbleSeries             map[string]*storagePebbleSeries
	commitQueueMu            sync.RWMutex
	commitQueueSeries        map[string]prometheus.Gauge
	commitRequestMu          sync.RWMutex
	commitRequestSeries      map[[3]string]prometheus.Observer
	commitRequestDuration    *prometheus.HistogramVec
	channelEntrySnapshot     *storageChannelEntryAtomicSnapshot
	channelEntriesActive     prometheus.GaugeFunc
	channelLeasesOutstanding prometheus.GaugeFunc
	channelBackgroundPins    prometheus.GaugeFunc
	channelAcquiresTotal     prometheus.CounterFunc
	channelReleasesTotal     prometheus.CounterFunc
	channelReclaimsTotal     prometheus.CounterFunc
}

type storageChannelEntryAtomicSnapshot struct {
	activeEntries     atomic.Uint64
	outstandingLeases atomic.Uint64
	backgroundPins    atomic.Uint64
	acquireTotal      atomic.Uint64
	releaseTotal      atomic.Uint64
	reclaimTotal      atomic.Uint64
}

// StorageNativeCommitObservation carries one physical native commit's timings.
// Availability is independent of duration: missing calls must not appear as zeros.
// The timings overlap or nest and must not be added to the coordinator total.
type StorageNativeCommitObservation struct {
	Available                   bool
	TotalDuration               time.Duration
	SemaphoreWaitDuration       time.Duration
	WALQueueWaitDuration        time.Duration
	MemTableWriteStallDuration  time.Duration
	L0ReadAmpWriteStallDuration time.Duration
	WALRotationDuration         time.Duration
	// CommitWaitDuration includes publication ordering and WAL sync completion;
	// it is not a filesystem-fsync measurement.
	CommitWaitDuration time.Duration
}

// StorageCommitBatchObservation describes one grouped storage commit attempt.
type StorageCommitBatchObservation struct {
	Requests        int
	Records         int
	Bytes           int
	CollectDuration time.Duration
	BuildDuration   time.Duration
	CommitDuration  time.Duration
	PublishDuration time.Duration
	TotalDuration   time.Duration
	// Native is observed only when the physical engine supplied a completed sample.
	Native StorageNativeCommitObservation
}

// StorageCommitRequestObservation describes one logical storage commit request wait.
type StorageCommitRequestObservation struct {
	Records  int
	Bytes    int
	Duration time.Duration
}

// StoragePebbleObservation describes one Pebble-backed storage engine snapshot.
type StoragePebbleObservation struct {
	// SequencedExactFreshAppends is the number of allocator-proven fresh exact appends.
	SequencedExactFreshAppends uint64
	// DurablePredecessorCacheHits is the number of exact predecessor checks served from memory.
	DurablePredecessorCacheHits uint64
	// DurablePredecessorValidations is the number of complete durable predecessor proofs after cache misses.
	DurablePredecessorValidations uint64
	// IdempotencyNegativeFilterSkips is the number of durable negative point reads avoided.
	IdempotencyNegativeFilterSkips uint64
	// IdempotencyPointReads is the number of possible filter hits verified durably.
	IdempotencyPointReads uint64
	// BlockCacheSizeBytes is the current retained block-cache bytes, not its capacity.
	BlockCacheSizeBytes int64
	// BlockCacheHits counts block reads served from the cache since this store opened.
	BlockCacheHits int64
	// BlockCacheMisses counts block reads that missed the cache since this store opened.
	BlockCacheMisses int64
	// MemTableReservedSizeBytes is cache accounting for active, recycled and reader-pinned
	// memtable arenas. It excludes flushable-batch backing and is not total cache reservations or RSS.
	MemTableReservedSizeBytes uint64
	// DiskSpaceUsageBytes is the engine's local disk usage, including live and obsolete files.
	DiskSpaceUsageBytes uint64
	// ReadAmplification is the current LSM read amplification estimate.
	ReadAmplification int
	// MemTableSizeBytes is the bytes allocated by active memtables and flushable batches.
	MemTableSizeBytes uint64
	// MemTableCount is the number of active memtables.
	MemTableCount int64
	// WALFiles is the number of live WAL files.
	WALFiles int64
	// WALSizeBytes is the live logical size of WAL files.
	WALSizeBytes uint64
	// WALPhysicalSizeBytes is the physical on-disk size of WAL files.
	WALPhysicalSizeBytes uint64
	// WALBytesIn is the logical bytes written to the WAL.
	WALBytesIn uint64
	// WALBytesWritten is the physical bytes written to the WAL.
	WALBytesWritten uint64
	// SSTableSizeBytes is the current physical size of live SSTables across all levels.
	SSTableSizeBytes uint64
	// FlushBytesWritten is the cumulative bytes written to SSTables by flushes.
	FlushBytesWritten uint64
	// CompactionBytesRead is the cumulative SSTable bytes read by compactions.
	CompactionBytesRead uint64
	// CompactionBytesWritten is the cumulative SSTable bytes written by compactions.
	CompactionBytesWritten uint64
	// FlushCount is the number of completed flushes since the engine opened.
	FlushCount int64
	// FlushesInProgress is the current number of flushes in progress.
	FlushesInProgress int64
	// CompactionCount is the number of completed compactions since the engine opened.
	CompactionCount int64
	// CompactionEstimatedDebtBytes is Pebble's estimate of bytes that need compaction.
	CompactionEstimatedDebtBytes uint64
	// CompactionInProgressBytes is the bytes being written by in-progress compactions.
	CompactionInProgressBytes int64
	// CompactionsInProgress is the current number of compactions in progress.
	CompactionsInProgress int64
	// WriteStallMemTableCount counts Pebble write stalls caused by the memtable stop-writes threshold.
	WriteStallMemTableCount int64
	// WriteStallL0Count counts Pebble write stalls caused by the L0 stop-writes threshold.
	WriteStallL0Count int64
	// WriteStallOtherCount counts Pebble write stalls with any other reason.
	WriteStallOtherCount int64
	// WriteStallTotalNanos is the cumulative write-stall duration, including an open stall.
	WriteStallTotalNanos int64
	// WriteStallMaxNanos is the longest single write stall, including an open stall.
	WriteStallMaxNanos int64
	// WriteStallActive reports whether writes are stalled at snapshot time.
	WriteStallActive bool
	// WALFsyncCount is the number of WAL fsyncs observed since the store opened.
	WALFsyncCount uint64
	// WALFsyncSumNanos is the cumulative WAL fsync duration.
	WALFsyncSumNanos int64
	// WALFsyncOver100ms counts WAL fsyncs slower than 100ms at histogram bucket resolution.
	WALFsyncOver100ms uint64
	// WALFsyncOver1s counts WAL fsyncs slower than 1s at histogram bucket resolution.
	WALFsyncOver1s uint64
	// WALFsyncOver5s counts WAL fsyncs slower than 5s at histogram bucket resolution.
	WALFsyncOver5s uint64
	// DiskSlowWALEvents counts slow-disk reports on WAL files.
	DiskSlowWALEvents int64
	// DiskSlowWALMaxNanos is the longest reported WAL disk operation.
	DiskSlowWALMaxNanos int64
	// DiskSlowOtherEvents counts slow-disk reports on SST, manifest and other files.
	DiskSlowOtherEvents int64
	// DiskSlowOtherMaxNanos is the longest reported non-WAL disk operation.
	DiskSlowOtherMaxNanos int64
}

// StorageChannelEntryObservation describes aggregate ownership for the channel_log registry.
type StorageChannelEntryObservation struct {
	// ActiveEntries is the number of canonical channel entries currently retained.
	ActiveEntries uint64
	// OutstandingLeases is the number of caller-owned channel store handles.
	OutstandingLeases uint64
	// BackgroundPins is the number of commit-owned channel entry references.
	BackgroundPins uint64
	// AcquireTotal is the cumulative number of successful channel store acquisitions.
	AcquireTotal uint64
	// ReleaseTotal is the cumulative number of terminal channel store releases.
	ReleaseTotal uint64
	// ReclaimTotal is the cumulative number of zero-reference channel entries reclaimed.
	ReclaimTotal uint64
}

func newStorageMetrics(registry prometheus.Registerer, labels prometheus.Labels) *StorageMetrics {
	channelLabels := make(prometheus.Labels, len(labels)+1)
	for name, value := range labels {
		channelLabels[name] = value
	}
	channelLabels["store"] = channelLogStorageStore
	channelEntries := &storageChannelEntryAtomicSnapshot{}
	m := &StorageMetrics{
		diskUsageBytes: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_disk_usage_bytes",
			Help:        "Disk usage by storage subsystem in bytes.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleDiskUsageBytes: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_disk_usage_bytes",
			Help:        "Pebble local disk usage by storage subsystem in bytes.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleBlockCacheSizeBytes: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_block_cache_size_bytes",
			Help:        "Current retained Pebble block-cache bytes by storage subsystem; not cache capacity.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleBlockCacheHits: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_block_cache_hits",
			Help:        "Pebble block-cache hits since the store opened by storage subsystem.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleBlockCacheMisses: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_block_cache_misses",
			Help:        "Pebble block-cache misses since the store opened by storage subsystem.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleMemTableReservedSizeBytes: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_memtable_reserved_size_bytes",
			Help:        "Pebble memtable arena reservations (active, recycled and reader-pinned) by storage subsystem in bytes; excludes flushable-batch backing and is not RSS.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleReadAmplification: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_read_amplification",
			Help:        "Pebble LSM read amplification by storage subsystem.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleMemTableSizeBytes: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_memtable_size_bytes",
			Help:        "Pebble memtable and flushable batch memory by storage subsystem in bytes.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleMemTableCount: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_memtable_count",
			Help:        "Pebble active memtable count by storage subsystem.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleWALFiles: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_wal_files",
			Help:        "Pebble live WAL file count by storage subsystem.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleWALSizeBytes: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_wal_size_bytes",
			Help:        "Pebble live logical WAL size by storage subsystem in bytes.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleWALPhysicalSizeBytes: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_wal_physical_size_bytes",
			Help:        "Pebble physical WAL size by storage subsystem in bytes.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleWALBytesIn: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_wal_bytes_in",
			Help:        "Pebble logical bytes written to the WAL by storage subsystem.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleWALBytesWritten: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_wal_bytes_written",
			Help:        "Pebble physical bytes written to the WAL by storage subsystem.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleSSTableSizeBytes: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_sstable_size_bytes",
			Help:        "Pebble live SSTable size across all levels by storage subsystem.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleFlushBytesWritten: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_flush_bytes_written",
			Help:        "Pebble cumulative bytes written to SSTables by flushes since engine open.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleCompactionBytesRead: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_compaction_bytes_read",
			Help:        "Pebble cumulative SSTable bytes read by compactions since engine open.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleCompactionBytesWritten: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_compaction_bytes_written",
			Help:        "Pebble cumulative bytes written to SSTables by compactions since engine open.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleFlushCount: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_flush_count",
			Help:        "Pebble completed flush count by storage subsystem since engine open.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleFlushesInProgress: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_flushes_in_progress",
			Help:        "Pebble flushes currently in progress by storage subsystem.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleCompactionCount: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_compaction_count",
			Help:        "Pebble completed compaction count by storage subsystem since engine open.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleCompactionEstimatedDebt: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_compaction_estimated_debt_bytes",
			Help:        "Pebble estimated compaction debt by storage subsystem in bytes.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleCompactionInProgressBytes: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_compaction_in_progress_bytes",
			Help:        "Pebble bytes being written by in-progress compactions by storage subsystem.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleCompactionsInProgress: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_compactions_in_progress",
			Help:        "Pebble compactions currently in progress by storage subsystem.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleWriteStalls: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_write_stalls",
			Help:        "Pebble write stalls since the store opened by storage subsystem and reason (memtable, l0, other).",
			ConstLabels: labels,
		}, []string{"store", "reason"}),
		pebbleWriteStallSeconds: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_write_stall_seconds",
			Help:        "Cumulative Pebble write-stall seconds since the store opened, including an open stall.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleWriteStallMaxSeconds: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_write_stall_max_seconds",
			Help:        "Longest single Pebble write stall since the store opened, including an open stall.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleWriteStallActive: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_write_stall_active",
			Help:        "1 when Pebble writes are stalled at sample time by storage subsystem.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleWALFsyncCount: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_wal_fsync_count",
			Help:        "Pebble WAL fsyncs since the store opened by storage subsystem.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleWALFsyncSeconds: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_wal_fsync_seconds",
			Help:        "Cumulative Pebble WAL fsync seconds since the store opened.",
			ConstLabels: labels,
		}, []string{"store"}),
		pebbleWALFsyncSlow: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_wal_fsync_slow",
			Help:        "Pebble WAL fsyncs slower than threshold (100ms, 1s, 5s) since the store opened, at histogram bucket resolution.",
			ConstLabels: labels,
		}, []string{"store", "threshold"}),
		pebbleDiskSlowEvents: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_disk_slow_events",
			Help:        "Pebble slow-disk reports since the store opened by file class (wal, other); one slow operation may be reported on several health ticks.",
			ConstLabels: labels,
		}, []string{"store", "file"}),
		pebbleDiskSlowMaxSeconds: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_pebble_disk_slow_max_seconds",
			Help:        "Longest reported Pebble slow-disk operation since the store opened by file class (wal, other).",
			ConstLabels: labels,
		}, []string{"store", "file"}),
		messageExactFreshAppends: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_message_exact_fresh_appends",
			Help:        "Allocator-proven fresh exact message appends since the message store opened.",
			ConstLabels: labels,
		}, []string{"store"}),
		messagePredecessorCacheHits: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_message_predecessor_cache_hits",
			Help:        "Exact predecessor validations served from committed canonical or warm state.",
			ConstLabels: labels,
		}, []string{"store"}),
		messagePredecessorValidations: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_message_predecessor_durable_validations",
			Help:        "Complete durable exact predecessor proofs performed after cache misses.",
			ConstLabels: labels,
		}, []string{"store"}),
		messageIdempotencyNegativeSkips: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_message_idempotency_negative_filter_skips",
			Help:        "Durable idempotency negative point reads avoided by the bounded membership filter.",
			ConstLabels: labels,
		}, []string{"store"}),
		messageIdempotencyPointReads: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_message_idempotency_point_reads",
			Help:        "Possible idempotency membership hits verified through durable point reads.",
			ConstLabels: labels,
		}, []string{"store"}),
		commitQueueDepth: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_storage_commit_queue_depth",
			Help:        "Number of logical requests waiting in a grouped storage commit queue.",
			ConstLabels: labels,
		}, []string{"store"}),
		commitBatchRequests: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:        "wukongim_storage_commit_batch_requests",
			Help:        "Number of logical requests collected into each grouped storage commit.",
			ConstLabels: labels,
			Buckets:     gatewayAsyncSendBatchRecordBuckets,
		}, []string{"store"}),
		commitBatchRecords: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:        "wukongim_storage_commit_batch_records",
			Help:        "Number of logical records collected into each grouped storage commit.",
			ConstLabels: labels,
			Buckets:     gatewayAsyncSendBatchRecordBuckets,
		}, []string{"store"}),
		commitBatchBytes: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:        "wukongim_storage_commit_batch_bytes",
			Help:        "Approximate payload bytes collected into each grouped storage commit.",
			ConstLabels: labels,
			Buckets:     gatewayAsyncSendBatchByteBuckets,
		}, []string{"store"}),
		commitBatchDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:        "wukongim_storage_commit_batch_duration_seconds",
			Help:        "Grouped storage commit stage latency in seconds.",
			ConstLabels: labels,
			Buckets:     gatewayFrameDurationBuckets,
		}, []string{"store", "stage", "result"}),
		commitRequestDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:        "wukongim_storage_commit_request_duration_seconds",
			Help:        "Caller-visible logical storage commit request latency in seconds.",
			ConstLabels: labels,
			Buckets:     storageCommitRequestDurationBuckets,
		}, []string{"store", "lane", "result"}),
		channelEntrySnapshot: channelEntries,
		channelEntriesActive: prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name:        "wukongim_storage_channel_entries_active",
			Help:        "Canonical channel entries currently retained by the local message store.",
			ConstLabels: channelLabels,
		}, func() float64 {
			return float64(channelEntries.activeEntries.Load())
		}),
		channelLeasesOutstanding: prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name:        "wukongim_storage_channel_leases_outstanding",
			Help:        "Caller-owned channel store leases currently retained by the local message store.",
			ConstLabels: channelLabels,
		}, func() float64 {
			return float64(channelEntries.outstandingLeases.Load())
		}),
		channelBackgroundPins: prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name:        "wukongim_storage_channel_background_pins",
			Help:        "Commit-owned channel entry references currently retained by the local message store.",
			ConstLabels: channelLabels,
		}, func() float64 {
			return float64(channelEntries.backgroundPins.Load())
		}),
		channelAcquiresTotal: prometheus.NewCounterFunc(prometheus.CounterOpts{
			Name:        "wukongim_storage_channel_acquires_total",
			Help:        "Successful channel store acquisitions reported by the local message store.",
			ConstLabels: channelLabels,
		}, func() float64 {
			return float64(channelEntries.acquireTotal.Load())
		}),
		channelReleasesTotal: prometheus.NewCounterFunc(prometheus.CounterOpts{
			Name:        "wukongim_storage_channel_releases_total",
			Help:        "Terminal channel store lease releases reported by the local message store.",
			ConstLabels: channelLabels,
		}, func() float64 {
			return float64(channelEntries.releaseTotal.Load())
		}),
		channelReclaimsTotal: prometheus.NewCounterFunc(prometheus.CounterOpts{
			Name:        "wukongim_storage_channel_reclaims_total",
			Help:        "Zero-reference canonical channel entries reclaimed by the local message store.",
			ConstLabels: channelLabels,
		}, func() float64 {
			return float64(channelEntries.reclaimTotal.Load())
		}),
	}

	m.commitBatchSnapshot = newStorageCommitBatchSnapshot(map[string]*prometheus.HistogramVec{
		"wukongim_storage_commit_batch_requests":         m.commitBatchRequests,
		"wukongim_storage_commit_batch_records":          m.commitBatchRecords,
		"wukongim_storage_commit_batch_bytes":            m.commitBatchBytes,
		"wukongim_storage_commit_batch_duration_seconds": m.commitBatchDuration,
	})
	registry.MustRegister(
		m.diskUsageBytes,
		m.pebbleDiskUsageBytes,
		m.pebbleReadAmplification,
		m.pebbleBlockCacheSizeBytes,
		m.pebbleBlockCacheHits,
		m.pebbleBlockCacheMisses,
		m.pebbleMemTableReservedSizeBytes,
		m.pebbleMemTableSizeBytes,
		m.pebbleMemTableCount,
		m.pebbleWALFiles,
		m.pebbleWALSizeBytes,
		m.pebbleWALPhysicalSizeBytes,
		m.pebbleWALBytesIn,
		m.pebbleWALBytesWritten,
		m.pebbleSSTableSizeBytes,
		m.pebbleFlushBytesWritten,
		m.pebbleCompactionBytesRead,
		m.pebbleCompactionBytesWritten,
		m.pebbleFlushCount,
		m.pebbleFlushesInProgress,
		m.pebbleCompactionCount,
		m.pebbleCompactionEstimatedDebt,
		m.pebbleCompactionInProgressBytes,
		m.pebbleCompactionsInProgress,
		m.pebbleWriteStalls,
		m.pebbleWriteStallSeconds,
		m.pebbleWriteStallMaxSeconds,
		m.pebbleWriteStallActive,
		m.pebbleWALFsyncCount,
		m.pebbleWALFsyncSeconds,
		m.pebbleWALFsyncSlow,
		m.pebbleDiskSlowEvents,
		m.pebbleDiskSlowMaxSeconds,
		m.messageExactFreshAppends,
		m.messagePredecessorCacheHits,
		m.messagePredecessorValidations,
		m.messageIdempotencyNegativeSkips,
		m.messageIdempotencyPointReads,
		m.commitQueueDepth,
		m.commitBatchSnapshot,
		m.commitRequestDuration,
		m.channelEntriesActive,
		m.channelLeasesOutstanding,
		m.channelBackgroundPins,
		m.channelAcquiresTotal,
		m.channelReleasesTotal,
		m.channelReclaimsTotal,
	)

	for _, store := range storageStores {
		m.diskUsageBytes.WithLabelValues(store).Set(0)
		m.SetPebbleMetrics(store, StoragePebbleObservation{})
	}

	return m
}

// SetChannelEntryMetrics replaces the latest absolute channel_log registry snapshot.
// Counter functions expose the source totals directly, so repeated polling does not double count.
func (m *StorageMetrics) SetChannelEntryMetrics(obs StorageChannelEntryObservation) {
	if m == nil || m.channelEntrySnapshot == nil {
		return
	}
	m.channelEntrySnapshot.activeEntries.Store(obs.ActiveEntries)
	m.channelEntrySnapshot.outstandingLeases.Store(obs.OutstandingLeases)
	m.channelEntrySnapshot.backgroundPins.Store(obs.BackgroundPins)
	m.channelEntrySnapshot.acquireTotal.Store(obs.AcquireTotal)
	m.channelEntrySnapshot.releaseTotal.Store(obs.ReleaseTotal)
	m.channelEntrySnapshot.reclaimTotal.Store(obs.ReclaimTotal)
}

func (m *StorageMetrics) SetDiskUsage(usageByStore map[string]int64) {
	if m == nil {
		return
	}

	known := make(map[string]struct{}, len(storageStores))
	for _, store := range storageStores {
		known[store] = struct{}{}
		m.diskUsageBytes.WithLabelValues(store).Set(float64(usageByStore[store]))
	}
	for store, size := range usageByStore {
		if _, ok := known[store]; ok {
			continue
		}
		m.diskUsageBytes.WithLabelValues(store).Set(float64(size))
	}
}

type storagePebbleSeries struct {
	diskUsageBytes            prometheus.Gauge
	readAmplification         prometheus.Gauge
	blockCacheSizeBytes       prometheus.Gauge
	blockCacheHits            prometheus.Gauge
	blockCacheMisses          prometheus.Gauge
	memTableReservedSizeBytes prometheus.Gauge
	memTableSizeBytes         prometheus.Gauge
	memTableCount             prometheus.Gauge
	walFiles                  prometheus.Gauge
	walSizeBytes              prometheus.Gauge
	walPhysicalSizeBytes      prometheus.Gauge
	walBytesIn                prometheus.Gauge
	walBytesWritten           prometheus.Gauge
	ssTableSizeBytes          prometheus.Gauge
	flushBytesWritten         prometheus.Gauge
	compactionBytesRead       prometheus.Gauge
	compactionBytesWritten    prometheus.Gauge
	flushCount                prometheus.Gauge
	flushesInProgress         prometheus.Gauge
	compactionCount           prometheus.Gauge
	compactionEstimatedDebt   prometheus.Gauge
	compactionInProgressBytes prometheus.Gauge
	compactionsInProgress     prometheus.Gauge
	writeStallMemTable        prometheus.Gauge
	writeStallL0              prometheus.Gauge
	writeStallOther           prometheus.Gauge
	writeStallSeconds         prometheus.Gauge
	writeStallMaxSeconds      prometheus.Gauge
	writeStallActive          prometheus.Gauge
	walFsyncCount             prometheus.Gauge
	walFsyncSeconds           prometheus.Gauge
	walFsyncSlow100ms         prometheus.Gauge
	walFsyncSlow1s            prometheus.Gauge
	walFsyncSlow5s            prometheus.Gauge
	diskSlowWALEvents         prometheus.Gauge
	diskSlowOtherEvents       prometheus.Gauge
	diskSlowWALMaxSeconds     prometheus.Gauge
	diskSlowOtherMaxSeconds   prometheus.Gauge
	exactFreshAppends         prometheus.Gauge
	predecessorCacheHits      prometheus.Gauge
	predecessorValidations    prometheus.Gauge
	idempotencyNegativeSkips  prometheus.Gauge
	idempotencyPointReads     prometheus.Gauge
}

func (m *StorageMetrics) getPebbleSeries(store string) *storagePebbleSeries {
	m.pebbleSeriesMu.RLock()
	s := m.pebbleSeries[store]
	m.pebbleSeriesMu.RUnlock()
	if s != nil {
		return s
	}
	m.pebbleSeriesMu.Lock()
	defer m.pebbleSeriesMu.Unlock()
	if m.pebbleSeries == nil {
		m.pebbleSeries = make(map[string]*storagePebbleSeries, 8)
	}
	if s = m.pebbleSeries[store]; s != nil {
		return s
	}
	s = &storagePebbleSeries{
		diskUsageBytes:            m.pebbleDiskUsageBytes.WithLabelValues(store),
		readAmplification:         m.pebbleReadAmplification.WithLabelValues(store),
		blockCacheSizeBytes:       m.pebbleBlockCacheSizeBytes.WithLabelValues(store),
		blockCacheHits:            m.pebbleBlockCacheHits.WithLabelValues(store),
		blockCacheMisses:          m.pebbleBlockCacheMisses.WithLabelValues(store),
		memTableReservedSizeBytes: m.pebbleMemTableReservedSizeBytes.WithLabelValues(store),
		memTableSizeBytes:         m.pebbleMemTableSizeBytes.WithLabelValues(store),
		memTableCount:             m.pebbleMemTableCount.WithLabelValues(store),
		walFiles:                  m.pebbleWALFiles.WithLabelValues(store),
		walSizeBytes:              m.pebbleWALSizeBytes.WithLabelValues(store),
		walPhysicalSizeBytes:      m.pebbleWALPhysicalSizeBytes.WithLabelValues(store),
		walBytesIn:                m.pebbleWALBytesIn.WithLabelValues(store),
		walBytesWritten:           m.pebbleWALBytesWritten.WithLabelValues(store),
		ssTableSizeBytes:          m.pebbleSSTableSizeBytes.WithLabelValues(store),
		flushBytesWritten:         m.pebbleFlushBytesWritten.WithLabelValues(store),
		compactionBytesRead:       m.pebbleCompactionBytesRead.WithLabelValues(store),
		compactionBytesWritten:    m.pebbleCompactionBytesWritten.WithLabelValues(store),
		flushCount:                m.pebbleFlushCount.WithLabelValues(store),
		flushesInProgress:         m.pebbleFlushesInProgress.WithLabelValues(store),
		compactionCount:           m.pebbleCompactionCount.WithLabelValues(store),
		compactionEstimatedDebt:   m.pebbleCompactionEstimatedDebt.WithLabelValues(store),
		compactionInProgressBytes: m.pebbleCompactionInProgressBytes.WithLabelValues(store),
		compactionsInProgress:     m.pebbleCompactionsInProgress.WithLabelValues(store),
		writeStallMemTable:        m.pebbleWriteStalls.WithLabelValues(store, "memtable"),
		writeStallL0:              m.pebbleWriteStalls.WithLabelValues(store, "l0"),
		writeStallOther:           m.pebbleWriteStalls.WithLabelValues(store, "other"),
		writeStallSeconds:         m.pebbleWriteStallSeconds.WithLabelValues(store),
		writeStallMaxSeconds:      m.pebbleWriteStallMaxSeconds.WithLabelValues(store),
		writeStallActive:          m.pebbleWriteStallActive.WithLabelValues(store),
		walFsyncCount:             m.pebbleWALFsyncCount.WithLabelValues(store),
		walFsyncSeconds:           m.pebbleWALFsyncSeconds.WithLabelValues(store),
		walFsyncSlow100ms:         m.pebbleWALFsyncSlow.WithLabelValues(store, "100ms"),
		walFsyncSlow1s:            m.pebbleWALFsyncSlow.WithLabelValues(store, "1s"),
		walFsyncSlow5s:            m.pebbleWALFsyncSlow.WithLabelValues(store, "5s"),
		diskSlowWALEvents:         m.pebbleDiskSlowEvents.WithLabelValues(store, "wal"),
		diskSlowOtherEvents:       m.pebbleDiskSlowEvents.WithLabelValues(store, "other"),
		diskSlowWALMaxSeconds:     m.pebbleDiskSlowMaxSeconds.WithLabelValues(store, "wal"),
		diskSlowOtherMaxSeconds:   m.pebbleDiskSlowMaxSeconds.WithLabelValues(store, "other"),
		exactFreshAppends:         m.messageExactFreshAppends.WithLabelValues(store),
		predecessorCacheHits:      m.messagePredecessorCacheHits.WithLabelValues(store),
		predecessorValidations:    m.messagePredecessorValidations.WithLabelValues(store),
		idempotencyNegativeSkips:  m.messageIdempotencyNegativeSkips.WithLabelValues(store),
		idempotencyPointReads:     m.messageIdempotencyPointReads.WithLabelValues(store),
	}
	m.pebbleSeries[store] = s
	return s
}

func (m *StorageMetrics) SetPebbleMetrics(store string, obs StoragePebbleObservation) {
	if m == nil {
		return
	}
	if store == "" {
		store = "unknown"
	}
	s := m.getPebbleSeries(store)
	s.diskUsageBytes.Set(float64(obs.DiskSpaceUsageBytes))
	s.readAmplification.Set(float64(obs.ReadAmplification))
	s.blockCacheSizeBytes.Set(float64(obs.BlockCacheSizeBytes))
	s.blockCacheHits.Set(float64(obs.BlockCacheHits))
	s.blockCacheMisses.Set(float64(obs.BlockCacheMisses))
	s.memTableReservedSizeBytes.Set(float64(obs.MemTableReservedSizeBytes))
	s.memTableSizeBytes.Set(float64(obs.MemTableSizeBytes))
	s.memTableCount.Set(float64(obs.MemTableCount))
	s.walFiles.Set(float64(obs.WALFiles))
	s.walSizeBytes.Set(float64(obs.WALSizeBytes))
	s.walPhysicalSizeBytes.Set(float64(obs.WALPhysicalSizeBytes))
	s.walBytesIn.Set(float64(obs.WALBytesIn))
	s.walBytesWritten.Set(float64(obs.WALBytesWritten))
	s.ssTableSizeBytes.Set(float64(obs.SSTableSizeBytes))
	s.flushBytesWritten.Set(float64(obs.FlushBytesWritten))
	s.compactionBytesRead.Set(float64(obs.CompactionBytesRead))
	s.compactionBytesWritten.Set(float64(obs.CompactionBytesWritten))
	s.flushCount.Set(float64(obs.FlushCount))
	s.flushesInProgress.Set(float64(obs.FlushesInProgress))
	s.compactionCount.Set(float64(obs.CompactionCount))
	s.compactionEstimatedDebt.Set(float64(obs.CompactionEstimatedDebtBytes))
	s.compactionInProgressBytes.Set(float64(obs.CompactionInProgressBytes))
	s.compactionsInProgress.Set(float64(obs.CompactionsInProgress))
	s.writeStallMemTable.Set(float64(obs.WriteStallMemTableCount))
	s.writeStallL0.Set(float64(obs.WriteStallL0Count))
	s.writeStallOther.Set(float64(obs.WriteStallOtherCount))
	s.writeStallSeconds.Set(float64(obs.WriteStallTotalNanos) / 1e9)
	s.writeStallMaxSeconds.Set(float64(obs.WriteStallMaxNanos) / 1e9)
	stallActive := 0.0
	if obs.WriteStallActive {
		stallActive = 1
	}
	s.writeStallActive.Set(stallActive)
	s.walFsyncCount.Set(float64(obs.WALFsyncCount))
	s.walFsyncSeconds.Set(float64(obs.WALFsyncSumNanos) / 1e9)
	s.walFsyncSlow100ms.Set(float64(obs.WALFsyncOver100ms))
	s.walFsyncSlow1s.Set(float64(obs.WALFsyncOver1s))
	s.walFsyncSlow5s.Set(float64(obs.WALFsyncOver5s))
	s.diskSlowWALEvents.Set(float64(obs.DiskSlowWALEvents))
	s.diskSlowOtherEvents.Set(float64(obs.DiskSlowOtherEvents))
	s.diskSlowWALMaxSeconds.Set(float64(obs.DiskSlowWALMaxNanos) / 1e9)
	s.diskSlowOtherMaxSeconds.Set(float64(obs.DiskSlowOtherMaxNanos) / 1e9)
	s.exactFreshAppends.Set(float64(obs.SequencedExactFreshAppends))
	s.predecessorCacheHits.Set(float64(obs.DurablePredecessorCacheHits))
	s.predecessorValidations.Set(float64(obs.DurablePredecessorValidations))
	s.idempotencyNegativeSkips.Set(float64(obs.IdempotencyNegativeFilterSkips))
	s.idempotencyPointReads.Set(float64(obs.IdempotencyPointReads))
}

type storageCommitBatchSeries struct {
	requests          prometheus.Observer
	records           prometheus.Observer
	bytes             prometheus.Observer
	collect           prometheus.Observer
	build             prometheus.Observer
	commit            prometheus.Observer
	publish           prometheus.Observer
	total             prometheus.Observer
	nativeReady       bool
	nativeTotal       prometheus.Observer
	nativeSemWait     prometheus.Observer
	nativeWALQueue    prometheus.Observer
	nativeMemTable    prometheus.Observer
	nativeL0ReadAmp   prometheus.Observer
	nativeWALRotation prometheus.Observer
	nativeCommitWait  prometheus.Observer
}

func (m *StorageMetrics) SetCommitQueueDepth(store string, depth int) {
	if m == nil {
		return
	}
	if store == "" {
		store = "unknown"
	}
	m.commitQueueMu.RLock()
	g := m.commitQueueSeries[store]
	m.commitQueueMu.RUnlock()
	if g == nil {
		m.commitQueueMu.Lock()
		if m.commitQueueSeries == nil {
			m.commitQueueSeries = make(map[string]prometheus.Gauge, 8)
		}
		g = m.commitQueueSeries[store]
		if g == nil {
			g = m.commitQueueDepth.WithLabelValues(store)
			m.commitQueueSeries[store] = g
		}
		m.commitQueueMu.Unlock()
	}
	g.Set(float64(depth))
}

func (m *StorageMetrics) ObserveCommitBatch(store string, result string, obs StorageCommitBatchObservation) {
	if m == nil {
		return
	}
	if store == "" {
		store = "unknown"
	}
	if result == "" {
		result = "unknown"
	}
	m.commitBatchSnapshot.mu.Lock()
	defer m.commitBatchSnapshot.mu.Unlock()
	if m.commitBatchSeries == nil {
		m.commitBatchSeries = make(map[[2]string]*storageCommitBatchSeries, 8)
	}
	key := [2]string{store, result}
	s := m.commitBatchSeries[key]
	if s == nil {
		s = &storageCommitBatchSeries{
			requests: m.commitBatchRequests.WithLabelValues(store),
			records:  m.commitBatchRecords.WithLabelValues(store),
			bytes:    m.commitBatchBytes.WithLabelValues(store),
			collect:  m.commitBatchDuration.WithLabelValues(store, "collect", result),
			build:    m.commitBatchDuration.WithLabelValues(store, "build", result),
			commit:   m.commitBatchDuration.WithLabelValues(store, "commit", result),
			publish:  m.commitBatchDuration.WithLabelValues(store, "publish", result),
			total:    m.commitBatchDuration.WithLabelValues(store, "total", result),
		}
		m.commitBatchSeries[key] = s
	}
	s.requests.Observe(float64(obs.Requests))
	s.records.Observe(float64(obs.Records))
	s.bytes.Observe(float64(obs.Bytes))
	s.collect.Observe(obs.CollectDuration.Seconds())
	s.build.Observe(obs.BuildDuration.Seconds())
	s.commit.Observe(obs.CommitDuration.Seconds())
	s.publish.Observe(obs.PublishDuration.Seconds())
	s.total.Observe(obs.TotalDuration.Seconds())
	// Keep all native and coordinator observations within the existing atomic scrape cut.
	if obs.Native.Available {
		if !s.nativeReady {
			s.nativeTotal = m.commitBatchDuration.WithLabelValues(store, "native_total", result)
			s.nativeSemWait = m.commitBatchDuration.WithLabelValues(store, "native_semaphore_wait", result)
			s.nativeWALQueue = m.commitBatchDuration.WithLabelValues(store, "native_wal_queue_wait", result)
			s.nativeMemTable = m.commitBatchDuration.WithLabelValues(store, "native_memtable_write_stall", result)
			s.nativeL0ReadAmp = m.commitBatchDuration.WithLabelValues(store, "native_l0_read_amp_write_stall", result)
			s.nativeWALRotation = m.commitBatchDuration.WithLabelValues(store, "native_wal_rotation", result)
			s.nativeCommitWait = m.commitBatchDuration.WithLabelValues(store, "native_commit_wait", result)
			s.nativeReady = true
		}
		s.nativeTotal.Observe(obs.Native.TotalDuration.Seconds())
		s.nativeSemWait.Observe(obs.Native.SemaphoreWaitDuration.Seconds())
		s.nativeWALQueue.Observe(obs.Native.WALQueueWaitDuration.Seconds())
		s.nativeMemTable.Observe(obs.Native.MemTableWriteStallDuration.Seconds())
		s.nativeL0ReadAmp.Observe(obs.Native.L0ReadAmpWriteStallDuration.Seconds())
		s.nativeWALRotation.Observe(obs.Native.WALRotationDuration.Seconds())
		s.nativeCommitWait.Observe(obs.Native.CommitWaitDuration.Seconds())
	}
}

func (m *StorageMetrics) ObserveCommitRequest(store string, lane string, result string, obs StorageCommitRequestObservation) {
	if m == nil {
		return
	}
	if store == "" {
		store = "unknown"
	}
	if lane == "" {
		lane = "default"
	}
	if result == "" {
		result = "unknown"
	}
	key := [3]string{store, lane, result}
	m.commitRequestMu.RLock()
	h := m.commitRequestSeries[key]
	m.commitRequestMu.RUnlock()
	if h == nil {
		m.commitRequestMu.Lock()
		if m.commitRequestSeries == nil {
			m.commitRequestSeries = make(map[[3]string]prometheus.Observer, 16)
		}
		h = m.commitRequestSeries[key]
		if h == nil {
			h = m.commitRequestDuration.WithLabelValues(store, lane, result)
			m.commitRequestSeries[key] = h
		}
		m.commitRequestMu.Unlock()
	}
	h.Observe(obs.Duration.Seconds())
}
