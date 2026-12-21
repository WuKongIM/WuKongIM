package meta

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/commit"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
)

const (
	channelCacheCapacity = 8192
	fastHashSlotCount    = 256

	metaCommitFlushWindow              = 500 * time.Microsecond
	metaCommitAdaptiveBurstFlushWindow = 12 * time.Millisecond
	metaCommitAdaptiveBurstIdleWindow  = 25 * time.Millisecond

	// Per-HashSlot message-update emptiness tracker state bits (low 2 bits;
	// high 62 bits hold a monotonic generation counter).
	msgUpdateSlotStateMask    uint64 = 3
	msgUpdateSlotStateUnknown uint64 = 0
	msgUpdateSlotStateClean   uint64 = 1
	msgUpdateSlotStateDirty   uint64 = 2
	msgUpdateSlotGenStep      uint64 = 4
)

// MetaDB owns hash-slot-scoped metadata storage.
type MetaDB struct {
	engine    *engine.DB
	committer *commit.Coordinator
	// Recovery setup runs once before admission; certificate reads are startup-only.
	recoveryEnabled bool
	recoverySealed  bool
	recoveryDBID    [16]byte

	// fastShards pre-allocates immutable shard handles for standard 0..255 hash
	// slots so hot point reads avoid MetaDB.mu contention and map lookups.
	fastShards [fastHashSlotCount]Shard
	// fastShardLocks pre-allocates per-hash-slot mutation locks for standard
	// 0..255 hash slots so hot writes avoid MetaDB.mu contention and map lookups.
	fastShardLocks [fastHashSlotCount]sync.Mutex

	mu         sync.Mutex
	shards     map[HashSlot]*Shard
	shardLocks map[HashSlot]*sync.Mutex

	channelCache *channelReadCache
	runtimeCache *runtimeReadCache
	permCache    *permissionReadCache
	// msgUpdateSlotState tracks whether standard 0..255 HashSlots are proved
	// empty of message-update rows (head/pending/retention), fenced by
	// monotonic generations across mutations and snapshot/restore imports.
	msgUpdateSlotState [fastHashSlotCount]atomic.Uint64
	// hashSlotMigrationSlotState tracks whether standard 0..255 HashSlots are
	// proved empty of TableIDHashSlotMigration state rows, fenced by monotonic
	// generations across mutations and snapshot/restore imports.
	hashSlotMigrationSlotState [fastHashSlotCount]atomic.Uint64
	// slotMutationWitness advances on every typed HashSlot mutation/import,
	// fencing derived runtime-meta facts such as PersonDirectoryAppendFence.
	slotMutationWitness slotEmptyWitness
	// channelMigrationActiveWitness tracks per-HashSlot emptiness for active
	// TableIDChannelMigration index rows, self-healing after task completion.
	channelMigrationActiveWitness slotEmptyWitness
	// personDirectoryTaskWitness tracks per-HashSlot emptiness for pending
	// TableIDPersonDirectoryTask rows, self-healing after projection completion.
	personDirectoryTaskWitness slotEmptyWitness
	// subscriberWitness fences PermissionFactSubscriber and
	// PermissionFactHasSubscribers read cache entries per HashSlot.
	subscriberWitness slotEmptyWitness
	// channelWitness fences PermissionFactChannel read cache entries per HashSlot.
	channelWitness slotEmptyWitness
	// slotSnapshotSizeHints caches the last encoded entry byte count per standard
	// 0..255 HashSlot so repeated ExportHashSlotSnapshot calls pre-size their
	// payload buffer without slice-doubling reallocations. slotSnapshotAvgBytes
	// tracks a rolling per-HashSlot average for cold first-time slot exports.
	slotSnapshotSizeHints [fastHashSlotCount]atomic.Int64
	slotSnapshotAvgBytes  atomic.Int64
	msgUpdateImportCount  atomic.Int32
	// batchBufMu guards the bounded GC-surviving batch slice-buffer freelist;
	// drained on MetaDB.Close(). Never pools *Batch pointers themselves so
	// closed *Batch handles remain permanently unusable.
	batchBufMu     sync.Mutex
	batchBufClosed bool
	batchBufFree   []*metaBatchBufs
	testLocked     []HashSlot
}

// NewDB creates a MetaDB backed by engine.
func NewDB(engine *engine.DB) *MetaDB {
	db := &MetaDB{
		engine:       engine,
		shards:       make(map[HashSlot]*Shard),
		shardLocks:   make(map[HashSlot]*sync.Mutex),
		channelCache: newChannelReadCache(channelCacheCapacity),
		runtimeCache: newRuntimeReadCache(),
		permCache:    &permissionReadCache{},
	}
	for i := range db.fastShards {
		db.fastShards[i] = Shard{db: db, hashSlot: HashSlot(i)}
	}
	if engine != nil {
		db.committer = commit.NewCoordinator(engine, commit.Config{
			FlushWindow:              metaCommitFlushWindow,
			AdaptiveBurstFlushWindow: metaCommitAdaptiveBurstFlushWindow,
			AdaptiveBurstIdleWindow:  metaCommitAdaptiveBurstIdleWindow,
			QueueSize:                1024,
			MaxRequests:              128,
		})
	}
	return db
}

// Close stops the commit coordinator without closing the caller-owned engine.
func (db *MetaDB) Close() {
	db.close()
}

func (db *MetaDB) close() {
	if db == nil {
		return
	}
	db.batchBufMu.Lock()
	db.batchBufClosed = true
	clear(db.batchBufFree)
	db.batchBufFree = nil
	db.batchBufMu.Unlock()
	if db.committer == nil {
		return
	}
	db.committer.Close()
	db.committer = nil
}

// HashSlot returns a stable shard handle for hashSlot.
func (db *MetaDB) HashSlot(hashSlot HashSlot) *Shard {
	if db == nil {
		return nil
	}
	if int(hashSlot) < len(db.fastShards) && db.fastShards[hashSlot].db == db {
		return &db.fastShards[hashSlot]
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.shards == nil {
		db.shards = make(map[HashSlot]*Shard)
	}
	if shard := db.shards[hashSlot]; shard != nil {
		return shard
	}
	shard := &Shard{db: db, hashSlot: hashSlot}
	db.shards[hashSlot] = shard
	return shard
}

func (db *MetaDB) lockHashSlots(hashSlots []HashSlot) func() {
	ordered := orderedHashSlots(hashSlots)
	locks := make([]*sync.Mutex, 0, len(ordered))
	for _, hashSlot := range ordered {
		lock := db.lockForHashSlot(hashSlot)
		lock.Lock()
		locks = append(locks, lock)
		db.mu.Lock()
		db.testLocked = append(db.testLocked, hashSlot)
		db.mu.Unlock()
	}
	db.runtimeCache.startMutation(ordered)
	db.slotMutationWitness.beginBulk(ordered)
	return func() {
		// All typed mutations and snapshot replacement own these locks. Advance
		// read generations even on errors, including uncertain durable outcomes.
		db.slotMutationWitness.endBulk(ordered)
		db.runtimeCache.finishMutation(ordered)
		for i := len(locks) - 1; i >= 0; i-- {
			locks[i].Unlock()
		}
		db.mu.Lock()
		db.testLocked = nil
		db.mu.Unlock()
	}
}

func (db *MetaDB) lockForHashSlot(hashSlot HashSlot) *sync.Mutex {
	if int(hashSlot) < len(db.fastShardLocks) {
		return &db.fastShardLocks[hashSlot]
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.shardLocks == nil {
		db.shardLocks = make(map[HashSlot]*sync.Mutex)
	}
	if lock := db.shardLocks[hashSlot]; lock != nil {
		return lock
	}
	lock := &sync.Mutex{}
	db.shardLocks[hashSlot] = lock
	return lock
}

func (db *MetaDB) testLockedOrder() []HashSlot {
	db.mu.Lock()
	defer db.mu.Unlock()
	return append([]HashSlot(nil), db.testLocked...)
}

func (db *MetaDB) rememberChannel(cacheKey []byte, channel Channel) {
	if db == nil || db.channelCache == nil {
		return
	}
	db.channelCache.put(string(cacheKey), channel)
}

func (db *MetaDB) cachedChannel(cacheKey []byte) (Channel, bool) {
	if db == nil || db.channelCache == nil {
		return Channel{}, false
	}
	return db.channelCache.getBytes(cacheKey)
}

func (db *MetaDB) forgetChannel(cacheKey []byte) {
	if db == nil || db.channelCache == nil {
		return
	}
	db.channelCache.remove(string(cacheKey))
}

func (db *MetaDB) clearChannelCache() {
	if db == nil || db.channelCache == nil {
		return
	}
	db.channelCache.clear()
}

func (db *MetaDB) channelCacheSize() int {
	if db == nil || db.channelCache == nil {
		return 0
	}
	return db.channelCache.size()
}

// markMessageUpdateDirty atomically advances hashSlot's message-update
// generation and marks it dirty before any message-update write commits.
func (db *MetaDB) markMessageUpdateDirty(hashSlot HashSlot) {
	if db == nil || int(hashSlot) >= len(db.msgUpdateSlotState) {
		return
	}
	slot := &db.msgUpdateSlotState[hashSlot]
	for {
		old := slot.Load()
		next := ((old &^ msgUpdateSlotStateMask) + msgUpdateSlotGenStep) | msgUpdateSlotStateDirty
		if slot.CompareAndSwap(old, next) {
			return
		}
	}
}

// resetMessageUpdateStates advances the generation and resets state to unknown
// for hashSlots (or all standard slots when empty) so the next read re-probes.
func (db *MetaDB) resetMessageUpdateStates(hashSlots []HashSlot) {
	if db == nil {
		return
	}
	resetOne := func(hs HashSlot) {
		if int(hs) >= len(db.msgUpdateSlotState) {
			return
		}
		slot := &db.msgUpdateSlotState[hs]
		for {
			old := slot.Load()
			next := ((old &^ msgUpdateSlotStateMask) + msgUpdateSlotGenStep) | msgUpdateSlotStateUnknown
			if slot.CompareAndSwap(old, next) {
				return
			}
		}
	}
	if len(hashSlots) == 0 {
		for i := 0; i < len(db.msgUpdateSlotState); i++ {
			resetOne(HashSlot(i))
		}
		return
	}
	for _, hs := range hashSlots {
		resetOne(hs)
	}
}

// beginMessageUpdateImport fences concurrent empty-slot probes and read caches
// across snapshot installation, restore, or hash-slot deletion, resetting state
// on entry and exit.
func (db *MetaDB) beginMessageUpdateImport(hashSlots []HashSlot) func() {
	if db == nil {
		return func() {}
	}
	db.msgUpdateImportCount.Add(1)
	db.resetMessageUpdateStates(hashSlots)
	db.resetHashSlotMigrationStates(hashSlots)
	db.slotMutationWitness.beginBulk(hashSlots)
	db.channelMigrationActiveWitness.beginBulk(hashSlots)
	db.personDirectoryTaskWitness.beginBulk(hashSlots)
	db.subscriberWitness.beginBulk(hashSlots)
	db.channelWitness.beginBulk(hashSlots)
	return func() {
		db.channelWitness.endBulk(hashSlots)
		db.subscriberWitness.endBulk(hashSlots)
		db.personDirectoryTaskWitness.endBulk(hashSlots)
		db.channelMigrationActiveWitness.endBulk(hashSlots)
		db.slotMutationWitness.endBulk(hashSlots)
		db.resetMessageUpdateStates(hashSlots)
		db.resetHashSlotMigrationStates(hashSlots)
		db.msgUpdateImportCount.Add(-1)
	}
}

// commitTrackedBatch commits a MetaDB-owned engine batch after marking it
// tracked so domain caches and witnesses remain valid for untouched tables
// while raw untracked engine writes still fail closed.
func (db *MetaDB) commitTrackedBatch(batch *engine.Batch, sync bool) error {
	batch.MarkTracked()
	return batch.Commit(sync)
}

// markHashSlotMigrationDirty atomically advances hashSlot's migration-state
// generation and marks it dirty before any migration-state write commits.
func (db *MetaDB) markHashSlotMigrationDirty(hashSlot HashSlot) {
	if db == nil || int(hashSlot) >= len(db.hashSlotMigrationSlotState) {
		return
	}
	slot := &db.hashSlotMigrationSlotState[hashSlot]
	for {
		old := slot.Load()
		next := ((old &^ msgUpdateSlotStateMask) + msgUpdateSlotGenStep) | msgUpdateSlotStateDirty
		if slot.CompareAndSwap(old, next) {
			return
		}
	}
}

// resetHashSlotMigrationStates advances the generation and resets migration
// absence state to unknown for hashSlots (or all standard slots when empty).
func (db *MetaDB) resetHashSlotMigrationStates(hashSlots []HashSlot) {
	if db == nil {
		return
	}
	resetOne := func(hs HashSlot) {
		if int(hs) >= len(db.hashSlotMigrationSlotState) {
			return
		}
		slot := &db.hashSlotMigrationSlotState[hs]
		for {
			old := slot.Load()
			next := ((old &^ msgUpdateSlotStateMask) + msgUpdateSlotGenStep) | msgUpdateSlotStateUnknown
			if slot.CompareAndSwap(old, next) {
				return
			}
		}
	}
	if len(hashSlots) == 0 {
		for i := 0; i < len(db.hashSlotMigrationSlotState); i++ {
			resetOne(HashSlot(i))
		}
		return
	}
	for _, hs := range hashSlots {
		resetOne(hs)
	}
}
