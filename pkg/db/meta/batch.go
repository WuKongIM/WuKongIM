package meta

import (
	"bytes"
	"context"
	"errors"
	"slices"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/commit"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
)

// ChannelRuntimeMetaGuard fences a batch on an observed runtime metadata value.
type ChannelRuntimeMetaGuard struct {
	// ChannelID identifies the guarded channel.
	ChannelID string
	// ChannelType identifies the guarded channel namespace.
	ChannelType int64
	// ExpectedChannelEpoch is the channel epoch that must still be current.
	ExpectedChannelEpoch uint64
	// ExpectedLeaderEpoch is the leader epoch that must still be current.
	ExpectedLeaderEpoch uint64
	// ExpectedLeader is the leader that must still be current.
	ExpectedLeader uint64
	// ExpectedRouteGeneration is the route generation that must still be current.
	ExpectedRouteGeneration uint64
	// ExpectedWriteFenceToken is the write fence token that must still be current.
	ExpectedWriteFenceToken string
	// ExpectedWriteFenceVersion is the write fence version that must still be current.
	ExpectedWriteFenceVersion uint64
}

type slotDirtyMask uint8

const (
	dirtyMaskSubscriber slotDirtyMask = 1 << iota
	dirtyMaskChannel
	dirtyMaskChannelMigration
	dirtyMaskPersonDirectoryTask
)

type batchDirtySlot struct {
	slot HashSlot
	mask slotDirtyMask
}

type metaBatchOpKind uint8

const (
	metaBatchOpClosure metaBatchOpKind = iota
	metaBatchOpSlotAppliedIndex
	metaBatchOpRecoveryCheckpoint
	metaBatchOpEnsurePersonDirectoryTask
	metaBatchOpEnsureUserChannelMembership
	metaBatchOpRawTableUpsert
)

type batchRawTableUpsertOp struct {
	keyOff int
	keyLen int
	valOff int
	valLen int
}

type batchSlotAppliedOp struct {
	slotID uint64
	index  uint64
}

type batchRecoveryCheckpointOp struct {
	slotID    uint64
	index     uint64
	epoch     uint64
	proofOff  int
	proofLen  int
	proofHeap []byte
	clear     bool
}

type batchEnsurePersonTaskOp struct {
	hashSlot HashSlot
	task     PersonDirectoryTask
}

type batchEnsureMembershipOp struct {
	hashSlot   HashSlot
	membership UserChannelMembership
}

const (
	maxPooledMetaBatchBufs          = 64
	maxPooledMetaBatchOps           = 256
	maxPooledMetaBatchValueSlab     = 16 << 10
	maxPooledMetaBatchKeyBytes      = 512
	maxPooledMetaBatchRecoveryProof = 4 << 10
)

// batchStagingState houses inline operation/slot arrays, raw upsert slab, and
// rare staging overlay maps inside pooled metaBatchBufs so unpooled *Batch
// allocations stay <= 192 bytes while retaining post-Close ErrClosed fencing.
type batchStagingState struct {
	inlineOps           [4]metaBatchOp
	inlineSlotApplied   [1]batchSlotAppliedOp
	inlineRecovery      [1]batchRecoveryCheckpointOp
	ensurePersonTaskOps []batchEnsurePersonTaskOp
	ensureMembershipOps []batchEnsureMembershipOp
	inlineRawUpserts    [4]batchRawTableUpsertOp
	rawUpsertOps        []batchRawTableUpsertOp
	rawWriteSlab        []byte
	inlineHashSlots     [2]HashSlot
	inlineLocked        [2]HashSlot
	inlineDirtySlots    [4]batchDirtySlot
	dirtySlotLen        int
	hashSlotSeen        map[HashSlot]struct{}
	dirtySlotOverflow   map[HashSlot]slotDirtyMask
	channelOverlay      map[string]Channel
	migrationActive     map[string]struct{}
	messageEventStates  map[string]MessageEventState
	messageEventCursors map[string]MessageEventCursor
	messageEventApplied map[string]MessageEventApplied
}

// metaBatchBufs holds reusable grown slice backing buffers, inline rare-op
// arrays, and commitState scratch for MetaDB Batches. Only metaBatchBufs is
// pooled (never *Batch itself), and Close zeroes all retained references and
// drops oversized buffers before returning bufs to the freelist.
type metaBatchBufs struct {
	ops                     []metaBatchOp
	inlineEnsurePersonTasks [2]batchEnsurePersonTaskOp
	ensurePersonTaskOps     []batchEnsurePersonTaskOp
	inlineEnsureMemberships [2]batchEnsureMembershipOp
	ensureMembershipOps     []batchEnsureMembershipOp
	rawUpsertOps            []batchRawTableUpsertOp
	hashSlots               []HashSlot
	lockedSlots             []HashSlot
	recoveryProofBuf        []byte
	valueSlab               []byte
	keyScratch1             []byte
	keyScratch2             []byte
	indexKeyScratch         []byte
	staging                 batchStagingState
	commitState             batchCommitState
}

func (db *MetaDB) borrowBatchBufs() *metaBatchBufs {
	if db == nil {
		return nil
	}
	db.batchBufMu.Lock()
	if n := len(db.batchBufFree); n > 0 {
		bufs := db.batchBufFree[n-1]
		db.batchBufFree[n-1] = nil
		db.batchBufFree = db.batchBufFree[:n-1]
		db.batchBufMu.Unlock()
		return bufs
	}
	db.batchBufMu.Unlock()
	return &metaBatchBufs{
		keyScratch1:     make([]byte, 0, 192),
		keyScratch2:     make([]byte, 0, 128),
		indexKeyScratch: make([]byte, 0, 192),
		staging: batchStagingState{
			rawWriteSlab: make([]byte, 0, 256),
		},
	}
}

func (db *MetaDB) releaseBatchBufs(bufs *metaBatchBufs) {
	if db == nil || bufs == nil {
		return
	}
	db.batchBufMu.Lock()
	if !db.batchBufClosed && len(db.batchBufFree) < maxPooledMetaBatchBufs {
		db.batchBufFree = append(db.batchBufFree, bufs)
	}
	db.batchBufMu.Unlock()
}

// Batch stages metadata mutations across one or more hash slots.
type Batch struct {
	db               *MetaDB
	pooledBufs       *metaBatchBufs
	staging          *batchStagingState
	commitState      *batchCommitState
	ops              []metaBatchOp
	slotAppliedOps   []batchSlotAppliedOp
	recoveryOps      []batchRecoveryCheckpointOp
	recoveryProofBuf []byte
	hashSlots        []HashSlot
	lockedSlots      []HashSlot
	// lastSubscriberReadOp1 is the 1-based index of the final staged operation
	// that reads batchCommitState.subscriberRows (0 when no operation does).
	lastSubscriberReadOp1 int
	// lastTableRowReadOp1 is the 1-based index of the final staged operation
	// that may read batchCommitState.tableRows (0 when no operation does).
	lastTableRowReadOp1 int32
	closed              bool
	// recoveryScoped means the FSM explicitly classified this request's owner.
	recoveryScoped bool
}

type metaBatchOp struct {
	hashSlot              HashSlot
	kind                  metaBatchOpKind
	argIdx                int
	subscriberReadChannel string
	subscriberReadType    int64
	readsSubscriberRows   bool
	apply                 func(context.Context, *batchCommitState, *engine.Batch) error
}

type batchCommitState struct {
	db        *MetaDB
	tableRows map[string]tableRowOverlay
	// tableDeletes masks disk rows after bounded range deletion in this apply batch.
	tableDeletes   []engine.Span
	tableCreates   map[string]struct{}
	runtimeMeta    map[string]runtimeMetaOverlay
	migrationTasks map[string]migrationTaskOverlay
	subscriberRows map[string]bool
	// ops, currentOpIdx, and lastSubscriberReadOp1 allow subscriber mutations
	// to skip populating subscriberRows when no later staged operation in the
	// same Batch reads subscriber overlays for the same channel.
	ops                   []metaBatchOp
	currentOpIdx          int
	lastSubscriberReadOp1 int
	lastTableRowReadOp1   int
	// subscriberDeletes bounds range tombstones to channels touched by this batch.
	subscriberDeletes      [][]byte
	subscriberSequences    map[HashSlot]uint64
	channelPublishes       map[string]Channel
	channelDeletes         map[string]struct{}
	deviceCredentialGroups map[deviceCredentialGroupKey]map[string]DeviceCredential
	// Single-goroutine Commit scratch buffers reused across staged ops to avoid
	// per-op stack escapes in applyEnsurePersonDirectoryTaskOp and
	// applyEnsureUserChannelMembershipOp.
	pkScratch       [4]KeyPart
	idxPKScratch    [4]KeyPart
	keyScratch1     []byte
	keyScratch2     []byte
	indexKeyScratch []byte
	valueSlab       []byte
}

type tableRowOverlay struct {
	value  []byte
	exists bool
}

type runtimeMetaOverlay struct {
	meta   ChannelRuntimeMeta
	exists bool
}

type migrationTaskOverlay struct {
	task   ChannelMigrationTask
	exists bool
}

// NewBatch creates an atomic metadata batch.
func (db *MetaDB) NewBatch() *Batch {
	bufs := db.borrowBatchBufs()
	b := &Batch{db: db, pooledBufs: bufs}
	if bufs != nil {
		b.staging = &bufs.staging
		b.commitState = &bufs.commitState
		if bufs.ops != nil {
			b.ops = bufs.ops[:0]
		}
		if bufs.ensurePersonTaskOps != nil {
			bufs.staging.ensurePersonTaskOps = bufs.ensurePersonTaskOps[:0]
		}
		if bufs.ensureMembershipOps != nil {
			bufs.staging.ensureMembershipOps = bufs.ensureMembershipOps[:0]
		}
		if bufs.rawUpsertOps != nil {
			bufs.staging.rawUpsertOps = bufs.rawUpsertOps[:0]
		}
		if bufs.hashSlots != nil {
			b.hashSlots = bufs.hashSlots[:0]
		}
		if bufs.recoveryProofBuf != nil {
			b.recoveryProofBuf = bufs.recoveryProofBuf[:0]
		}
	}
	return b
}

func (b *Batch) ensureStaging() *batchStagingState {
	if b.staging == nil {
		if b.pooledBufs != nil {
			b.staging = &b.pooledBufs.staging
		} else {
			b.staging = &batchStagingState{}
		}
	}
	return b.staging
}

func (b *Batch) resetStagedForReuseTest() {
	b.ops = b.ops[:0]
	b.slotAppliedOps = b.slotAppliedOps[:0]
	b.recoveryOps = b.recoveryOps[:0]
	b.recoveryProofBuf = b.recoveryProofBuf[:0]
	b.hashSlots = b.hashSlots[:0]
	b.lockedSlots = b.lockedSlots[:0]
	b.lastSubscriberReadOp1 = 0
	b.lastTableRowReadOp1 = 0
	if st := b.staging; st != nil {
		st.ensurePersonTaskOps = st.ensurePersonTaskOps[:0]
		st.ensureMembershipOps = st.ensureMembershipOps[:0]
		st.rawUpsertOps = st.rawUpsertOps[:0]
		st.rawWriteSlab = st.rawWriteSlab[:0]
		st.dirtySlotLen = 0
		clear(st.hashSlotSeen)
		clear(st.dirtySlotOverflow)
	}
}

func (b *Batch) ensureCommitState() *batchCommitState {
	if b.commitState == nil {
		if b.pooledBufs != nil {
			b.commitState = &b.pooledBufs.commitState
		} else {
			b.commitState = &batchCommitState{}
		}
	}
	return b.commitState
}

// Close marks the batch unusable and releases staged operations.
func (b *Batch) Close() error {
	if b == nil {
		return nil
	}
	b.closed = true
	if bufs := b.pooledBufs; bufs != nil {
		b.pooledBufs = nil
		st := &bufs.staging
		if cap(b.ops) > len(st.inlineOps) && cap(b.ops) <= maxPooledMetaBatchOps {
			clear(b.ops)
			bufs.ops = b.ops[:0]
		} else {
			bufs.ops = nil
		}
		if cap(st.ensurePersonTaskOps) > len(bufs.inlineEnsurePersonTasks) && cap(st.ensurePersonTaskOps) <= maxPooledMetaBatchOps {
			clear(st.ensurePersonTaskOps)
			bufs.ensurePersonTaskOps = st.ensurePersonTaskOps[:0]
		} else {
			bufs.ensurePersonTaskOps = nil
		}
		bufs.inlineEnsurePersonTasks = [2]batchEnsurePersonTaskOp{}
		if cap(st.ensureMembershipOps) > len(bufs.inlineEnsureMemberships) && cap(st.ensureMembershipOps) <= maxPooledMetaBatchOps {
			clear(st.ensureMembershipOps)
			bufs.ensureMembershipOps = st.ensureMembershipOps[:0]
		} else {
			bufs.ensureMembershipOps = nil
		}
		bufs.inlineEnsureMemberships = [2]batchEnsureMembershipOp{}
		if cap(st.rawUpsertOps) > len(st.inlineRawUpserts) && cap(st.rawUpsertOps) <= maxPooledMetaBatchOps {
			clear(st.rawUpsertOps)
			bufs.rawUpsertOps = st.rawUpsertOps[:0]
		} else {
			bufs.rawUpsertOps = nil
		}
		var savedRawWriteSlab []byte
		if cap(st.rawWriteSlab) > 0 && cap(st.rawWriteSlab) <= maxPooledMetaBatchValueSlab {
			savedRawWriteSlab = st.rawWriteSlab[:0]
		}
		if cap(b.hashSlots) > len(st.inlineHashSlots) && cap(b.hashSlots) <= maxPooledMetaBatchOps {
			bufs.hashSlots = b.hashSlots[:0]
		} else {
			bufs.hashSlots = nil
		}
		if cap(b.lockedSlots) > len(st.inlineLocked) && cap(b.lockedSlots) <= maxPooledMetaBatchOps {
			bufs.lockedSlots = b.lockedSlots[:0]
		} else {
			bufs.lockedSlots = nil
		}
		if cap(b.recoveryProofBuf) > 0 {
			if cap(b.recoveryProofBuf) <= maxPooledMetaBatchRecoveryProof {
				bufs.recoveryProofBuf = b.recoveryProofBuf[:0]
			} else {
				bufs.recoveryProofBuf = nil
			}
		}
		if state := b.commitState; state != nil {
			if cap(state.valueSlab) > 0 {
				if cap(state.valueSlab) <= maxPooledMetaBatchValueSlab {
					bufs.valueSlab = state.valueSlab[:0]
				} else {
					bufs.valueSlab = nil
				}
			}
			if cap(state.keyScratch1) > 0 {
				if cap(state.keyScratch1) <= maxPooledMetaBatchKeyBytes {
					bufs.keyScratch1 = state.keyScratch1[:0]
				} else {
					bufs.keyScratch1 = nil
				}
			}
			if cap(state.keyScratch2) > 0 {
				if cap(state.keyScratch2) <= maxPooledMetaBatchKeyBytes {
					bufs.keyScratch2 = state.keyScratch2[:0]
				} else {
					bufs.keyScratch2 = nil
				}
			}
			if cap(state.indexKeyScratch) > 0 {
				if cap(state.indexKeyScratch) <= maxPooledMetaBatchKeyBytes {
					bufs.indexKeyScratch = state.indexKeyScratch[:0]
				} else {
					bufs.indexKeyScratch = nil
				}
			}
		}
		bufs.staging = batchStagingState{rawWriteSlab: savedRawWriteSlab}
		bufs.commitState = batchCommitState{}
		b.db.releaseBatchBufs(bufs)
	}
	b.staging = nil
	b.ops = nil
	b.slotAppliedOps = nil
	b.recoveryOps = nil
	b.recoveryProofBuf = nil
	b.lastSubscriberReadOp1 = 0
	b.lastTableRowReadOp1 = 0
	b.commitState = nil
	b.hashSlots = nil
	b.lockedSlots = nil
	return nil
}

// CreateUser stages a unique user insert.
func (b *Batch) CreateUser(hashSlot HashSlot, user User) error {
	return userTable.StageCreate(b, hashSlot, user)
}

// UpsertUser stages a user upsert.
func (b *Batch) UpsertUser(hashSlot HashSlot, user User) error {
	if err := b.ensureOpen(); err != nil {
		return err
	}
	if err := validateKeyString(user.UID); err != nil {
		return err
	}
	key := encodeUserRowKey(hashSlot, user.UID, userPrimaryFamilyID)
	b.addOp(hashSlot, func(ctx context.Context, state *batchCommitState, batch *engine.Batch) error {
		next := user
		old, exists, err := state.loadUser(key, user.UID)
		if err != nil {
			return err
		}
		if exists {
			next.SendBan, next.SendBanVersion = old.SendBan, old.SendBanVersion
		}
		value := encodeUserValue(next)
		if err := batch.Set(key, value); err != nil {
			return err
		}
		state.setTableRow(string(key), tableRowOverlay{value: value, exists: true})
		return nil
	})
	return nil
}

// UpsertChannel stages a channel upsert and publishes the channel cache after commit.
func (b *Batch) UpsertChannel(hashSlot HashSlot, channel Channel) error {
	if err := b.ensureOpen(); err != nil {
		return err
	}
	if err := validateKeyString(channel.ChannelID); err != nil {
		return err
	}
	primaryKey := encodeChannelRowKey(hashSlot, channel.ChannelID, channel.ChannelType, channelPrimaryFamilyID)
	st := b.ensureStaging()
	if st.channelOverlay == nil {
		st.channelOverlay = make(map[string]Channel)
	}
	st.channelOverlay[string(primaryKey)] = channel
	b.markSlotDirty(hashSlot, dirtyMaskChannel)
	b.addOp(hashSlot, func(ctx context.Context, state *batchCommitState, batch *engine.Batch) error {
		next := channel
		existing, exists, err := state.loadChannel(ctx, primaryKey, channel.ChannelID, channel.ChannelType)
		if err != nil && !errors.Is(err, dberrors.ErrCorruptValue) {
			return err
		}
		if err == nil && exists {
			next.SendBan, next.SendBanVersion = existing.SendBan, existing.SendBanVersion
			if existing.Disband != 0 {
				next.Disband = 1
			}
			next.SubscriberMutationVersion = max(next.SubscriberMutationVersion, existing.SubscriberMutationVersion)
			next.SubscriberCount = existing.SubscriberCount
			if existing.DirectoryProjectionState > next.DirectoryProjectionState {
				next.DirectoryProjectionState = existing.DirectoryProjectionState
			}
			if existing.DirectoryProjectionGeneration > next.DirectoryProjectionGeneration {
				next.DirectoryProjectionGeneration = existing.DirectoryProjectionGeneration
			}
		}
		shard := &Shard{db: state.db, hashSlot: hashSlot}
		if err := shard.stageChannel(batch, primaryKey, next); err != nil {
			return err
		}
		state.publishChannel(primaryKey, next)
		return nil
	})
	return nil
}

// GetChannel reads a staged channel before falling back to committed storage.
func (b *Batch) GetChannel(ctx context.Context, hashSlot HashSlot, channelID string, channelType int64) (Channel, bool, error) {
	if err := b.ensureOpen(); err != nil {
		return Channel{}, false, err
	}
	if err := validateKeyString(channelID); err != nil {
		return Channel{}, false, err
	}
	primaryKey := encodeChannelRowKey(hashSlot, channelID, channelType, channelPrimaryFamilyID)
	if b.staging != nil {
		if channel, ok := b.staging.channelOverlay[string(primaryKey)]; ok {
			return channel, true, nil
		}
	}
	return b.db.HashSlot(hashSlot).GetChannel(ctx, channelID, channelType)
}

// GuardChannelRuntimeMeta stages a runtime metadata equality guard.
func (b *Batch) GuardChannelRuntimeMeta(hashSlot HashSlot, guard ChannelRuntimeMetaGuard) error {
	if err := b.ensureOpen(); err != nil {
		return err
	}
	if err := validateKeyString(guard.ChannelID); err != nil {
		return err
	}
	key := encodeChannelRuntimeMetaRowKey(hashSlot, guard.ChannelID, guard.ChannelType, channelRuntimeMetaPrimaryFamilyID)
	b.addOp(hashSlot, func(ctx context.Context, state *batchCommitState, batch *engine.Batch) error {
		meta, exists, err := state.loadRuntimeMeta(ctx, hashSlot, key, guard.ChannelID, guard.ChannelType)
		if err != nil {
			return err
		}
		if !exists {
			return dberrors.ErrNotFound
		}
		if !guard.matches(meta) {
			return dberrors.ErrConflict
		}
		return nil
	})
	return nil
}

// UpsertChannelRuntimeMeta stages a monotonic runtime metadata upsert.
func (b *Batch) UpsertChannelRuntimeMeta(hashSlot HashSlot, meta ChannelRuntimeMeta) (MonotonicResult, error) {
	if err := b.ensureOpen(); err != nil {
		return 0, err
	}
	if err := validateChannelRuntimeMeta(meta); err != nil {
		return 0, err
	}
	key := encodeChannelRuntimeMetaRowKey(hashSlot, meta.ChannelID, meta.ChannelType, channelRuntimeMetaPrimaryFamilyID)
	b.addOp(hashSlot, func(ctx context.Context, state *batchCommitState, batch *engine.Batch) error {
		existing, exists, err := state.loadRuntimeMeta(ctx, hashSlot, key, meta.ChannelID, meta.ChannelType)
		if err != nil {
			return err
		}
		if !exists {
			if err := rejectRetiredRuntimeUpsert(state, hashSlot, meta); err != nil {
				return err
			}
		}
		next, result := resolveMonotonicChannelRuntimeMeta(existing, exists, meta)
		switch result {
		case MonotonicIgnoredStale:
			return nil
		case MonotonicConflict:
			return dberrors.ErrConflict
		}
		value, err := channelRuntimeMetaTable.encodeValue(key, next)
		if err != nil {
			return err
		}
		if err := batch.Set(key, value); err != nil {
			return err
		}
		state.setRuntimeMeta(key, runtimeMetaOverlay{meta: next, exists: true})
		return nil
	})
	return MonotonicApplied, nil
}

// CreateChannelRuntimeMeta stages an insert that succeeds without replacing an existing row.
// Staging owns a canonical copy, so later caller mutations cannot affect Commit.
func (b *Batch) CreateChannelRuntimeMeta(hashSlot HashSlot, meta ChannelRuntimeMeta) (*ChannelRuntimeMetaCreateResult, error) {
	if err := b.ensureOpen(); err != nil {
		return nil, err
	}
	staged := normalizeChannelRuntimeMeta(meta)
	if err := validateChannelRuntimeMeta(staged); err != nil {
		return nil, err
	}
	key := encodeChannelRuntimeMetaRowKey(hashSlot, staged.ChannelID, staged.ChannelType, channelRuntimeMetaPrimaryFamilyID)
	result := &ChannelRuntimeMetaCreateResult{}
	b.addOp(hashSlot, func(ctx context.Context, state *batchCommitState, batch *engine.Batch) error {
		_, exists, err := state.loadRuntimeMeta(ctx, hashSlot, key, staged.ChannelID, staged.ChannelType)
		if err != nil {
			return err
		}
		if exists {
			return nil
		}
		next, err := newRuntimeIncarnation(state, hashSlot, staged)
		if err != nil {
			return err
		}
		value, err := channelRuntimeMetaTable.encodeValue(key, next)
		if err != nil {
			return err
		}
		if err := batch.Set(key, value); err != nil {
			return err
		}
		state.setRuntimeMeta(key, runtimeMetaOverlay{meta: next, exists: true})
		result.Created = true
		return nil
	})
	return result, nil
}

// CreateChannelMigrationTask stages a migration task create with active uniqueness.
func (b *Batch) CreateChannelMigrationTask(hashSlot HashSlot, task ChannelMigrationTask) error {
	if err := b.ensureOpen(); err != nil {
		return err
	}
	if err := validateChannelMigrationTask(task); err != nil {
		return err
	}
	activeKey := encodeChannelMigrationActiveIndexKey(hashSlot, task.ChannelID, task.ChannelType)
	if task.IsActive() {
		st := b.ensureStaging()
		if st.migrationActive == nil {
			st.migrationActive = make(map[string]struct{})
		}
		if _, ok := st.migrationActive[string(activeKey)]; ok {
			return dberrors.ErrAlreadyExists
		}
		st.migrationActive[string(activeKey)] = struct{}{}
	}
	b.markSlotDirty(hashSlot, dirtyMaskChannelMigration)
	b.addOp(hashSlot, func(ctx context.Context, state *batchCommitState, batch *engine.Batch) error {
		shard := &Shard{db: state.db, hashSlot: hashSlot}
		if err := shard.stageCreateChannelMigrationTask(ctx, batch, task); err != nil {
			return err
		}
		key, err := channelMigrationTaskRowKey(hashSlot, task.ChannelID, task.ChannelType, task.TaskID)
		if err != nil {
			return err
		}
		state.setMigrationTask(key, migrationTaskOverlay{task: task, exists: true})
		return nil
	})
	return nil
}

// CreateChannelMigrationTaskWithRuntimeGuard stages a guarded migration task create.
func (b *Batch) CreateChannelMigrationTaskWithRuntimeGuard(hashSlot HashSlot, req ChannelMigrationTaskCreate) error {
	if err := b.ensureOpen(); err != nil {
		return err
	}
	if err := validateChannelMigrationTask(req.Task); err != nil {
		return err
	}
	if err := validateChannelMigrationRuntimeGuard(req.RuntimeGuard); err != nil {
		return err
	}
	key := encodeChannelRuntimeMetaRowKey(hashSlot, req.RuntimeGuard.ChannelID, req.RuntimeGuard.ChannelType, channelRuntimeMetaPrimaryFamilyID)
	b.addOp(hashSlot, func(ctx context.Context, state *batchCommitState, batch *engine.Batch) error {
		meta, exists, err := state.loadRuntimeMeta(ctx, hashSlot, key, req.RuntimeGuard.ChannelID, req.RuntimeGuard.ChannelType)
		if err != nil {
			return err
		}
		if !exists {
			return dberrors.ErrNotFound
		}
		if !req.RuntimeGuard.matches(meta) {
			return dberrors.ErrConflict
		}
		return nil
	})
	return b.CreateChannelMigrationTask(hashSlot, req.Task)
}

// Commit validates and writes all staged operations atomically.
func (b *Batch) Commit(ctx context.Context) error {
	if err := b.ensureOpen(); err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.db == nil || b.db.engine == nil || b.db.committer == nil {
		return dberrors.ErrClosed
	}
	b.lockSlotsForCommit()
	if err := ctx.Err(); err != nil {
		b.unlockSlotsAfterCommit()
		return err
	}
	// Once the mutation owns its hash-slot locks, it must retain its staged
	// operations until the coordinator reports one durable terminal outcome.
	// Callers commonly defer Batch.Close, so returning an ambiguous cancellation
	// here would otherwise allow Close to clear operations still queued for Build.
	commitCtx := ctx
	if ctx.Done() != nil {
		commitCtx = context.WithoutCancel(ctx)
	}
	return b.db.committer.Submit(commitCtx, commit.Request{
		Lane:                commit.Lane{Name: "meta"},
		RebuildOnGroupAbort: true,
		Records:             len(b.ops),
		Build: func(engineBatch *engine.Batch) error {
			if !b.recoveryScoped {
				engineBatch.InvalidateRecoveryCertificates()
			}
			var keyScratch1, keyScratch2, indexKeyScratch, valueSlab []byte
			if b.pooledBufs != nil {
				keyScratch1 = b.pooledBufs.keyScratch1[:0]
				keyScratch2 = b.pooledBufs.keyScratch2[:0]
				indexKeyScratch = b.pooledBufs.indexKeyScratch[:0]
				valueSlab = b.pooledBufs.valueSlab[:0]
			}
			state := b.ensureCommitState()
			*state = batchCommitState{
				db:                    b.db,
				ops:                   b.ops,
				lastSubscriberReadOp1: b.lastSubscriberReadOp1,
				lastTableRowReadOp1:   int(b.lastTableRowReadOp1),
				keyScratch1:           keyScratch1,
				keyScratch2:           keyScratch2,
				indexKeyScratch:       indexKeyScratch,
				valueSlab:             valueSlab,
			}
			for i, op := range b.ops {
				state.currentOpIdx = i
				if err := b.executeOp(commitCtx, state, engineBatch, op); err != nil {
					return err
				}
			}
			return nil
		},
		Publish: func() error {
			if state := b.commitState; state != nil {
				for cacheKey, channel := range state.channelPublishes {
					b.db.rememberChannel([]byte(cacheKey), channel)
				}
				for cacheKey := range state.channelDeletes {
					b.db.forgetChannel([]byte(cacheKey))
				}
			}
			b.closed = true
			return nil
		},
		Finalize: b.unlockSlotsAfterCommit,
	})
}

func (b *Batch) lockSlotsForCommit() {
	switch len(b.hashSlots) {
	case 0:
		b.lockedSlots = nil
	case 1:
		st := b.ensureStaging()
		st.inlineLocked[0] = b.hashSlots[0]
		b.lockedSlots = st.inlineLocked[:1]
	case 2:
		st := b.ensureStaging()
		s0, s1 := b.hashSlots[0], b.hashSlots[1]
		if s0 > s1 {
			s0, s1 = s1, s0
		}
		st.inlineLocked[0] = s0
		st.inlineLocked[1] = s1
		b.lockedSlots = st.inlineLocked[:2]
	default:
		var ordered []HashSlot
		if b.pooledBufs != nil && cap(b.pooledBufs.lockedSlots) >= len(b.hashSlots) {
			ordered = b.pooledBufs.lockedSlots[:len(b.hashSlots)]
		} else {
			ordered = make([]HashSlot, len(b.hashSlots))
		}
		copy(ordered, b.hashSlots)
		slices.Sort(ordered)
		b.lockedSlots = ordered
	}
	for _, hashSlot := range b.lockedSlots {
		b.db.lockForHashSlot(hashSlot).Lock()
	}
	b.db.runtimeCache.startMutation(b.lockedSlots)
	b.db.slotMutationWitness.beginBulk(b.lockedSlots)
	b.beginDirtySlotWrites()
}

func (b *Batch) unlockSlotsAfterCommit() {
	// All typed mutations own these locks. Advance read generations even on
	// errors, including uncertain durable outcomes.
	b.endDirtySlotWrites()
	b.db.slotMutationWitness.endBulk(b.lockedSlots)
	b.db.runtimeCache.finishMutation(b.lockedSlots)
	for i := len(b.lockedSlots) - 1; i >= 0; i-- {
		b.db.lockForHashSlot(b.lockedSlots[i]).Unlock()
	}
}

func (b *Batch) markSlotDirty(hs HashSlot, mask slotDirtyMask) {
	if b == nil || mask == 0 {
		return
	}
	st := b.ensureStaging()
	if st.dirtySlotOverflow != nil {
		st.dirtySlotOverflow[hs] |= mask
		return
	}
	for i := 0; i < st.dirtySlotLen; i++ {
		if st.inlineDirtySlots[i].slot == hs {
			st.inlineDirtySlots[i].mask |= mask
			return
		}
	}
	if st.dirtySlotLen < len(st.inlineDirtySlots) {
		st.inlineDirtySlots[st.dirtySlotLen] = batchDirtySlot{slot: hs, mask: mask}
		st.dirtySlotLen++
		return
	}
	st.dirtySlotOverflow = make(map[HashSlot]slotDirtyMask, len(st.inlineDirtySlots)*2)
	for i := 0; i < st.dirtySlotLen; i++ {
		st.dirtySlotOverflow[st.inlineDirtySlots[i].slot] = st.inlineDirtySlots[i].mask
	}
	st.dirtySlotOverflow[hs] |= mask
}

func (b *Batch) beginDirtySlotWrites() {
	if b == nil || b.db == nil || b.staging == nil {
		return
	}
	st := b.staging
	apply := func(hs HashSlot, mask slotDirtyMask) {
		if mask&dirtyMaskSubscriber != 0 {
			b.db.subscriberWitness.beginWrite(hs)
		}
		if mask&dirtyMaskChannel != 0 {
			b.db.channelWitness.beginWrite(hs)
		}
		if mask&dirtyMaskChannelMigration != 0 {
			b.db.channelMigrationActiveWitness.beginWrite(hs)
		}
		if mask&dirtyMaskPersonDirectoryTask != 0 {
			b.db.personDirectoryTaskWitness.beginWrite(hs)
		}
	}
	if st.dirtySlotOverflow != nil {
		for hs, mask := range st.dirtySlotOverflow {
			apply(hs, mask)
		}
		return
	}
	for i := 0; i < st.dirtySlotLen; i++ {
		apply(st.inlineDirtySlots[i].slot, st.inlineDirtySlots[i].mask)
	}
}

func (b *Batch) endDirtySlotWrites() {
	if b == nil || b.db == nil || b.staging == nil {
		return
	}
	st := b.staging
	apply := func(hs HashSlot, mask slotDirtyMask) {
		if mask&dirtyMaskPersonDirectoryTask != 0 {
			b.db.personDirectoryTaskWitness.endWrite(hs)
		}
		if mask&dirtyMaskChannelMigration != 0 {
			b.db.channelMigrationActiveWitness.endWrite(hs)
		}
		if mask&dirtyMaskChannel != 0 {
			b.db.channelWitness.endWrite(hs)
		}
		if mask&dirtyMaskSubscriber != 0 {
			b.db.subscriberWitness.endWrite(hs)
		}
	}
	if st.dirtySlotOverflow != nil {
		for hs, mask := range st.dirtySlotOverflow {
			apply(hs, mask)
		}
		return
	}
	for i := st.dirtySlotLen - 1; i >= 0; i-- {
		apply(st.inlineDirtySlots[i].slot, st.inlineDirtySlots[i].mask)
	}
}

func (b *Batch) ensureOpen() error {
	if b == nil || b.closed || b.db == nil {
		return dberrors.ErrClosed
	}
	return nil
}

func (b *Batch) executeOp(ctx context.Context, state *batchCommitState, engineBatch *engine.Batch, op metaBatchOp) error {
	switch op.kind {
	case metaBatchOpSlotAppliedIndex:
		return applySlotAppliedIndexOp(engineBatch, &b.slotAppliedOps[op.argIdx])
	case metaBatchOpRecoveryCheckpoint:
		return applyRecoveryCheckpointOp(b.db, state, engineBatch, &b.recoveryOps[op.argIdx], b.recoveryProofBuf)
	case metaBatchOpEnsurePersonDirectoryTask:
		return applyEnsurePersonDirectoryTaskOp(ctx, state, engineBatch, &b.staging.ensurePersonTaskOps[op.argIdx])
	case metaBatchOpEnsureUserChannelMembership:
		return applyEnsureUserChannelMembershipOp(state, engineBatch, &b.staging.ensureMembershipOps[op.argIdx])
	case metaBatchOpRawTableUpsert:
		return b.applyRawTableUpsertOp(state, engineBatch, &b.staging.rawUpsertOps[op.argIdx])
	default:
		return op.apply(ctx, state, engineBatch)
	}
}

func (b *Batch) stageRawTableUpsert(hashSlot HashSlot, keyOff, keyLen, valOff, valLen int) {
	b.registerHashSlot(hashSlot)
	st := b.ensureStaging()
	if st.rawUpsertOps == nil {
		st.rawUpsertOps = st.inlineRawUpserts[:0]
	}
	argIdx := len(st.rawUpsertOps)
	st.rawUpsertOps = append(st.rawUpsertOps, batchRawTableUpsertOp{
		keyOff: keyOff,
		keyLen: keyLen,
		valOff: valOff,
		valLen: valLen,
	})
	b.appendOp(metaBatchOp{
		hashSlot: hashSlot,
		kind:     metaBatchOpRawTableUpsert,
		argIdx:   argIdx,
	})
}

func (b *Batch) applyRawTableUpsertOp(state *batchCommitState, engineBatch *engine.Batch, op *batchRawTableUpsertOp) error {
	slab := b.staging.rawWriteSlab
	key := slab[op.keyOff : op.keyOff+op.keyLen]
	val := slab[op.valOff : op.valOff+op.valLen]
	if err := engineBatch.Set(key, val); err != nil {
		return err
	}
	if state.currentOpIdx+1 < state.lastTableRowReadOp1 {
		state.setTableRow(string(key), tableRowOverlay{value: val, exists: true})
	}
	return nil
}

func (b *Batch) registerHashSlot(hashSlot HashSlot) {
	st := b.ensureStaging()
	if st.hashSlotSeen != nil {
		if _, ok := st.hashSlotSeen[hashSlot]; !ok {
			st.hashSlotSeen[hashSlot] = struct{}{}
			b.hashSlots = append(b.hashSlots, hashSlot)
		}
		return
	}
	for _, existing := range b.hashSlots {
		if existing == hashSlot {
			return
		}
	}
	if b.hashSlots == nil {
		b.hashSlots = st.inlineHashSlots[:0]
	}
	b.hashSlots = append(b.hashSlots, hashSlot)
	if len(b.hashSlots) >= 4 {
		st.hashSlotSeen = make(map[HashSlot]struct{}, len(b.hashSlots)*2)
		for _, hs := range b.hashSlots {
			st.hashSlotSeen[hs] = struct{}{}
		}
	}
}

func (b *Batch) appendOp(op metaBatchOp) {
	if b.ops == nil {
		b.ops = b.ensureStaging().inlineOps[:0]
	}
	b.ops = append(b.ops, op)
}

func (b *Batch) addOp(hashSlot HashSlot, apply func(context.Context, *batchCommitState, *engine.Batch) error) {
	b.registerHashSlot(hashSlot)
	b.appendOp(metaBatchOp{hashSlot: hashSlot, apply: apply})
	b.lastTableRowReadOp1 = int32(len(b.ops))
}

func (b *Batch) addSubscriberReadOp(hashSlot HashSlot, channelID string, channelType int64, apply func(context.Context, *batchCommitState, *engine.Batch) error) {
	b.addOp(hashSlot, apply)
	idx := len(b.ops) - 1
	b.ops[idx].subscriberReadChannel = channelID
	b.ops[idx].subscriberReadType = channelType
	b.ops[idx].readsSubscriberRows = true
	b.lastSubscriberReadOp1 = idx + 1
}

// hasLaterSubscriberReaderFor reports whether any subsequent operation in the
// current Batch reads subscriberRows for (hashSlot, channelID, channelType).
func (state *batchCommitState) hasLaterSubscriberReaderFor(hashSlot HashSlot, channelID string, channelType int64) bool {
	next := state.currentOpIdx + 1
	if next >= state.lastSubscriberReadOp1 {
		return false
	}
	limit := state.lastSubscriberReadOp1
	if limit > len(state.ops) {
		limit = len(state.ops)
	}
	for j := next; j < limit; j++ {
		op := &state.ops[j]
		if op.readsSubscriberRows && op.hashSlot == hashSlot && op.subscriberReadType == channelType && op.subscriberReadChannel == channelID {
			return true
		}
	}
	return false
}

func (b *Batch) lockedOrderForTest() []HashSlot {
	return append([]HashSlot(nil), b.lockedSlots...)
}

func (state *batchCommitState) setTableRow(key string, overlay tableRowOverlay) {
	if state.tableRows == nil {
		state.tableRows = make(map[string]tableRowOverlay, 4)
	}
	state.tableRows[key] = overlay
}

func (state *batchCommitState) markTableCreate(key []byte) {
	if state.tableCreates == nil {
		state.tableCreates = make(map[string]struct{}, 2)
	}
	state.tableCreates[string(key)] = struct{}{}
}

func (state *batchCommitState) setRuntimeMeta(key []byte, overlay runtimeMetaOverlay) {
	if state.runtimeMeta == nil {
		state.runtimeMeta = make(map[string]runtimeMetaOverlay, 2)
	}
	state.runtimeMeta[string(key)] = overlay
}

func (state *batchCommitState) setMigrationTask(key []byte, overlay migrationTaskOverlay) {
	if state.migrationTasks == nil {
		state.migrationTasks = make(map[string]migrationTaskOverlay, 2)
	}
	state.migrationTasks[string(key)] = overlay
}

func (state *batchCommitState) ensureSubscriberRowsCap(n int) {
	if state.subscriberRows == nil && n > 0 {
		state.subscriberRows = make(map[string]bool, max(4, n))
	}
}

func (state *batchCommitState) setSubscriberRow(key []byte, exists bool) {
	if state.subscriberRows == nil {
		state.subscriberRows = make(map[string]bool, 4)
	}
	state.subscriberRows[string(key)] = exists
}

func (state *batchCommitState) publishChannel(key []byte, channel Channel) {
	if state.channelPublishes == nil {
		state.channelPublishes = make(map[string]Channel, 2)
	}
	k := string(key)
	state.channelPublishes[k] = channel
	delete(state.channelDeletes, k)
}

func (state *batchCommitState) deleteChannel(key []byte) {
	if state.channelDeletes == nil {
		state.channelDeletes = make(map[string]struct{}, 2)
	}
	k := string(key)
	delete(state.channelPublishes, k)
	state.channelDeletes[k] = struct{}{}
}

func (state *batchCommitState) loadRuntimeMeta(ctx context.Context, hashSlot HashSlot, key []byte, channelID string, channelType int64) (ChannelRuntimeMeta, bool, error) {
	if entry, ok := state.runtimeMeta[string(key)]; ok {
		return entry.meta, entry.exists, nil
	}
	shard := &Shard{db: state.db, hashSlot: hashSlot}
	meta, exists, err := shard.getChannelRuntimeMetaByKey(ctx, key, channelID, channelType)
	if err != nil {
		return ChannelRuntimeMeta{}, false, err
	}
	state.setRuntimeMeta(key, runtimeMetaOverlay{meta: meta, exists: exists})
	return meta, exists, nil
}

func (state *batchCommitState) loadChannel(ctx context.Context, key []byte, channelID string, channelType int64) (Channel, bool, error) {
	if err := contextErr(ctx); err != nil {
		return Channel{}, false, err
	}
	if _, deleted := state.channelDeletes[string(key)]; deleted {
		return Channel{}, false, nil
	}
	if channel, ok := state.channelPublishes[string(key)]; ok {
		return channel, true, nil
	}
	value, exists, err := state.db.get(key)
	if err != nil || !exists {
		return Channel{}, exists, err
	}
	channel, err := decodeChannelValue(channelID, channelType, value)
	return channel, true, err
}

func (state *batchCommitState) loadSubscriberExists(key []byte) (bool, error) {
	if exists, ok := state.subscriberRows[string(key)]; ok {
		return exists, nil
	}
	for _, prefix := range state.subscriberDeletes {
		if bytes.HasPrefix(key, prefix) {
			return false, nil
		}
	}
	return state.db.engine.Exists(key)
}

func (state *batchCommitState) loadChannelMigrationTask(ctx context.Context, hashSlot HashSlot, key []byte, channelID string, channelType int64, taskID string) (ChannelMigrationTask, bool, error) {
	if entry, ok := state.migrationTasks[string(key)]; ok {
		return entry.task, entry.exists, nil
	}
	shard := &Shard{db: state.db, hashSlot: hashSlot}
	task, exists, err := shard.getChannelMigrationTaskByKey(ctx, key, channelID, channelType, taskID)
	if err != nil {
		return ChannelMigrationTask{}, false, err
	}
	state.setMigrationTask(key, migrationTaskOverlay{task: task, exists: exists})
	return task, exists, nil
}

func (guard ChannelRuntimeMetaGuard) matches(meta ChannelRuntimeMeta) bool {
	return meta.ChannelEpoch == guard.ExpectedChannelEpoch &&
		meta.LeaderEpoch == guard.ExpectedLeaderEpoch &&
		meta.Leader == guard.ExpectedLeader &&
		meta.RouteGeneration == guard.ExpectedRouteGeneration &&
		meta.WriteFenceToken == guard.ExpectedWriteFenceToken &&
		meta.WriteFenceVersion == guard.ExpectedWriteFenceVersion
}
