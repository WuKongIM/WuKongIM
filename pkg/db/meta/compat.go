package meta

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/keycodec"
	"github.com/WuKongIM/WuKongIM/pkg/wklog"
)

var (
	// ErrInvalidArgument reports invalid caller input.
	ErrInvalidArgument = dberrors.ErrInvalidArgument
	// ErrNotFound reports missing metadata rows.
	ErrNotFound = dberrors.ErrNotFound
	// ErrAlreadyExists reports create-only conflicts.
	ErrAlreadyExists = dberrors.ErrAlreadyExists
	// ErrChecksumMismatch reports snapshot or value checksum mismatches.
	ErrChecksumMismatch = dberrors.ErrChecksumMismatch
	// ErrCorruptValue reports malformed encoded metadata.
	ErrCorruptValue = dberrors.ErrCorruptValue
	// ErrStaleMeta reports stale metadata guards and monotonic conflicts.
	ErrStaleMeta = dberrors.ErrConflict
)

// UserCursor identifies the last emitted user in a shard page scan.
type UserCursor struct {
	UID string
}

// ChannelCursor identifies the last emitted channel in a shard page scan.
type ChannelCursor struct {
	ChannelID   string
	ChannelType int64
}

// Subscriber stores one durable channel subscriber.
type Subscriber struct {
	// Incarnation changes only on a new join; 1 identifies legacy empty rows.
	Incarnation uint64
	ChannelID   string
	ChannelType int64
	UID         string
}

// DB is the compatibility handle used by slot FSM and proxy callers.
type DB struct {
	meta   *MetaDB
	engine *engine.DB
	// fastShards caches immutable ShardStore handles for standard 0..255 hash slots
	// so ForHashSlot avoids per-call heap allocations on hot metadata read loops.
	fastShards [fastHashSlotCount]ShardStore
}

func (db *DB) initFastShards() {
	if db == nil || db.meta == nil {
		return
	}
	for i := range db.fastShards {
		hs := HashSlot(i)
		db.fastShards[i] = ShardStore{db: db, shard: db.meta.HashSlot(hs), hashSlot: hs}
	}
}

// Open opens a metadata DB at path.
func Open(path string) (*DB, error) {
	return OpenWithLogger(path, nil)
}

// OpenWithLogger opens a metadata DB and routes Pebble diagnostics through logger.
func OpenWithLogger(path string, logger wklog.Logger) (*DB, error) {
	eng, err := engine.Open(path, engine.Options{Logger: logger})
	if err != nil {
		return nil, err
	}
	db := &DB{meta: NewDB(eng), engine: eng}
	db.initFastShards()
	return db, nil
}

// Close closes the metadata DB.
func (db *DB) Close() error {
	if db == nil || db.engine == nil {
		return nil
	}
	eng := db.engine
	if db.meta != nil {
		db.meta.close()
	}
	db.engine = nil
	db.meta = nil
	return eng.Close()
}

// MetaDB returns the typed metadata handle.
func (db *DB) MetaDB() *MetaDB {
	if db == nil {
		return nil
	}
	return db.meta
}

// ForSlot returns a shard handle for legacy single-slot callers.
func (db *DB) ForSlot(slot uint64) *ShardStore {
	if slot > math.MaxUint16 {
		return &ShardStore{err: ErrInvalidArgument}
	}
	return db.ForHashSlot(uint16(slot))
}

// ForHashSlot returns a shard handle for hashSlot.
func (db *DB) ForHashSlot(hashSlot uint16) *ShardStore {
	if db == nil || db.meta == nil {
		return &ShardStore{err: dberrors.ErrClosed}
	}
	if int(hashSlot) < len(db.fastShards) && db.fastShards[hashSlot].shard != nil {
		return &db.fastShards[hashSlot]
	}
	return &ShardStore{db: db, shard: db.meta.HashSlot(HashSlot(hashSlot)), hashSlot: HashSlot(hashSlot)}
}

// ForHashSlots returns shard handles for hashSlots.
func (db *DB) ForHashSlots(hashSlots []uint16) []*ShardStore {
	shards := make([]*ShardStore, 0, len(hashSlots))
	for _, hashSlot := range hashSlots {
		shards = append(shards, db.ForHashSlot(hashSlot))
	}
	return shards
}

// NewWriteBatch creates a compatibility write batch.
func (db *DB) NewWriteBatch() *WriteBatch {
	if db == nil || db.meta == nil {
		return &WriteBatch{err: dberrors.ErrClosed}
	}
	return &WriteBatch{db: db, batch: db.meta.NewBatch()}
}

// SlotAppliedIndex returns the atomic state-machine watermark for slotID.
func (db *DB) SlotAppliedIndex(ctx context.Context, slotID uint64) (uint64, error) {
	if db == nil || db.meta == nil {
		return 0, dberrors.ErrClosed
	}
	return db.meta.SlotAppliedIndex(ctx, slotID)
}

// DeleteSlotData removes all data for a legacy single-slot hash slot.
func (db *DB) DeleteSlotData(ctx context.Context, slotID uint64) error {
	if slotID > math.MaxUint16 {
		return ErrInvalidArgument
	}
	if db == nil || db.meta == nil {
		return dberrors.ErrClosed
	}
	return db.meta.deleteLegacySlotData(ctx, slotID)
}

// DeleteHashSlotData removes all data for hashSlot.
func (db *DB) DeleteHashSlotData(ctx context.Context, hashSlot uint16) error {
	if db == nil || db.meta == nil {
		return dberrors.ErrClosed
	}
	return db.meta.DeleteHashSlotData(ctx, hashSlot)
}

// ExportHashSlotSnapshot exports selected hash slots.
func (db *DB) ExportHashSlotSnapshot(ctx context.Context, hashSlots []uint16) (SlotSnapshot, error) {
	if db == nil || db.meta == nil {
		return SlotSnapshot{}, dberrors.ErrClosed
	}
	return db.meta.ExportHashSlotSnapshot(ctx, hashSlots)
}

// PinHashSlotSnapshot captures a point-in-time engine view for selected hash
// slots without holding hash-slot locks across payload materialization.
func (db *DB) PinHashSlotSnapshot(ctx context.Context, hashSlots []uint16) (*PinnedHashSlotSnapshot, error) {
	if db == nil || db.meta == nil {
		return nil, dberrors.ErrClosed
	}
	return db.meta.PinHashSlotSnapshot(ctx, hashSlots)
}

// ExportHashSlotSnapshotWithPrefix exports selected hash slots with prefixLen
// leading zero bytes reserved for an outer caller header.
func (db *DB) ExportHashSlotSnapshotWithPrefix(ctx context.Context, hashSlots []uint16, prefixLen int) (SlotSnapshot, error) {
	if db == nil || db.meta == nil {
		return SlotSnapshot{}, dberrors.ErrClosed
	}
	return db.meta.ExportHashSlotSnapshotWithPrefix(ctx, hashSlots, prefixLen)
}

// ExportHashSlotSnapshotWithPrefixInto exports selected hash slots into dst
// when cap(dst) is sufficient, reserving prefixLen zeroed leading bytes.
func (db *DB) ExportHashSlotSnapshotWithPrefixInto(ctx context.Context, hashSlots []uint16, prefixLen int, dst []byte) (SlotSnapshot, error) {
	if db == nil || db.meta == nil {
		return SlotSnapshot{}, dberrors.ErrClosed
	}
	return db.meta.ExportHashSlotSnapshotWithPrefixInto(ctx, hashSlots, prefixLen, dst)
}

// OpenHashSlotSnapshot opens a pinned streaming snapshot for selected hash slots.
func (db *DB) OpenHashSlotSnapshot(ctx context.Context, hashSlots []uint16) (io.ReadCloser, error) {
	if db == nil || db.meta == nil {
		return nil, dberrors.ErrClosed
	}
	return db.meta.OpenHashSlotSnapshot(ctx, hashSlots)
}

// OpenBackupHashSlotSnapshot opens a pinned semantic backup snapshot.
func (db *DB) OpenBackupHashSlotSnapshot(ctx context.Context, hashSlots []uint16) (io.ReadCloser, error) {
	if db == nil || db.meta == nil {
		return nil, dberrors.ErrClosed
	}
	return db.meta.OpenBackupHashSlotSnapshot(ctx, hashSlots)
}

// HasBackupBusinessData reports whether selected hash slots contain semantic
// rows that make a restore target non-empty.
func (db *DB) HasBackupBusinessData(ctx context.Context, hashSlots []uint16) (bool, error) {
	if db == nil || db.meta == nil {
		return false, dberrors.ErrClosed
	}
	return db.meta.HasBackupBusinessData(ctx, hashSlots)
}

// ImportHashSlotSnapshotReaderPreservingMigrationMeta installs a seekable
// semantic snapshot with bounded memory while retaining target-local migration rows.
func (db *DB) ImportHashSlotSnapshotReaderPreservingMigrationMeta(ctx context.Context, hashSlots []uint16, reader io.ReadSeeker, size int64) error {
	if db == nil || db.meta == nil {
		return dberrors.ErrClosed
	}
	return db.meta.ImportHashSlotSnapshotReaderPreservingMigrationMeta(ctx, hashSlots, reader, size)
}

// ImportHashSlotSnapshotReaderForRestore installs semantic metadata with
// bounded memory and optional authentication-token invalidation.
func (db *DB) ImportHashSlotSnapshotReaderForRestore(ctx context.Context, hashSlots []uint16, reader io.ReadSeeker, size int64, invalidateTokens bool) error {
	if db == nil || db.meta == nil {
		return dberrors.ErrClosed
	}
	return db.meta.ImportHashSlotSnapshotReaderForRestore(ctx, hashSlots, reader, size, invalidateTokens)
}

// ImportHashSlotSnapshotReaderForRestoreWithStats installs semantic metadata
// and returns the authenticated portable record count.
func (db *DB) ImportHashSlotSnapshotReaderForRestoreWithStats(ctx context.Context, hashSlots []uint16, reader io.ReadSeeker, size int64, invalidateTokens bool) (BackupSnapshotStats, error) {
	if db == nil || db.meta == nil {
		return BackupSnapshotStats{}, dberrors.ErrClosed
	}
	return db.meta.ImportHashSlotSnapshotReaderForRestoreWithStats(ctx, hashSlots, reader, size, invalidateTokens)
}

// ImportHashSlotSnapshot imports selected hash slots.
func (db *DB) ImportHashSlotSnapshot(ctx context.Context, snap SlotSnapshot) error {
	if db == nil || db.meta == nil {
		return dberrors.ErrClosed
	}
	return db.meta.ImportHashSlotSnapshot(ctx, snap)
}

// ImportHashSlotSnapshotPreservingMigrationMeta imports while preserving local migration rows.
func (db *DB) ImportHashSlotSnapshotPreservingMigrationMeta(ctx context.Context, snap SlotSnapshot) error {
	if db == nil || db.meta == nil {
		return dberrors.ErrClosed
	}
	return db.meta.ImportHashSlotSnapshotPreservingMigrationMeta(ctx, snap)
}

// ShardStore is the compatibility hash-slot scoped API.
type ShardStore struct {
	db       *DB
	shard    *Shard
	hashSlot HashSlot
	err      error
}

func (s *ShardStore) validate() error {
	if s == nil {
		return dberrors.ErrClosed
	}
	if s.err != nil {
		return s.err
	}
	if s.shard == nil {
		return dberrors.ErrClosed
	}
	return nil
}

// HashSlot returns the shard hash slot.
func (s *ShardStore) HashSlot() uint16 {
	if s == nil {
		return 0
	}
	return uint16(s.hashSlot)
}

func (s *ShardStore) CreateUser(ctx context.Context, user User) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.CreateUser(ctx, user)
}

func (s *ShardStore) UpsertUser(ctx context.Context, user User) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.UpsertUser(ctx, user)
}

func (s *ShardStore) UpdateUser(ctx context.Context, user User) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.UpdateUser(ctx, user)
}

func (s *ShardStore) DeleteUser(ctx context.Context, uid string) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.DeleteUser(ctx, uid)
}

func (s *ShardStore) GetUser(ctx context.Context, uid string) (User, error) {
	if err := s.validate(); err != nil {
		return User{}, err
	}
	user, ok, err := s.shard.GetUser(ctx, uid)
	return user, foundError(ok, err)
}

func (s *ShardStore) ListUsersPage(ctx context.Context, after UserCursor, limit int) ([]User, UserCursor, bool, error) {
	if err := s.validate(); err != nil {
		return nil, UserCursor{}, false, err
	}
	users, cursor, done, err := s.shard.ListUsersPage(ctx, after.UID, limit)
	return users, UserCursor{UID: cursor}, done, err
}

func (s *ShardStore) CreateChannel(ctx context.Context, channel Channel) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.CreateChannel(ctx, channel)
}

func (s *ShardStore) UpsertChannel(ctx context.Context, channel Channel) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.UpsertChannel(ctx, channel)
}

func (s *ShardStore) UpdateChannel(ctx context.Context, channel Channel) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.UpdateChannel(ctx, channel)
}

func (s *ShardStore) DeleteChannel(ctx context.Context, channelID string, channelType int64) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.DeleteChannel(ctx, channelID, channelType)
}

func (s *ShardStore) GetChannel(ctx context.Context, channelID string, channelType int64) (Channel, error) {
	if err := s.validate(); err != nil {
		return Channel{}, err
	}
	channel, ok, err := s.shard.GetChannel(ctx, channelID, channelType)
	return channel, foundError(ok, err)
}

func (s *ShardStore) ListChannelsByChannelID(ctx context.Context, channelID string) ([]Channel, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	return s.shard.ListChannelsByChannelID(ctx, channelID)
}

func (s *ShardStore) ListChannelsPage(ctx context.Context, after ChannelCursor, limit int) ([]Channel, ChannelCursor, bool, error) {
	if err := s.validate(); err != nil {
		return nil, ChannelCursor{}, false, err
	}
	return s.shard.listChannelsPage(ctx, after, limit)
}

func (s *ShardStore) UpsertDevice(ctx context.Context, device Device) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.UpsertDevice(ctx, device)
}

func (s *ShardStore) GetDevice(ctx context.Context, uid string, deviceFlag int64) (Device, error) {
	if err := s.validate(); err != nil {
		return Device{}, err
	}
	device, ok, err := s.shard.GetDevice(ctx, uid, deviceFlag)
	return device, foundError(ok, err)
}

func (s *ShardStore) UpsertDeviceCredential(ctx context.Context, cred DeviceCredential) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.UpsertDeviceCredential(ctx, cred)
}

func (s *ShardStore) GetDeviceCredential(ctx context.Context, uid string, deviceFlag int64, deviceID string) (DeviceCredential, error) {
	if err := s.validate(); err != nil {
		return DeviceCredential{}, err
	}
	cred, ok, err := s.shard.GetDeviceCredential(ctx, uid, deviceFlag, deviceID)
	return cred, foundError(ok, err)
}

func (s *ShardStore) ListDeviceCredentials(ctx context.Context, uid string, deviceFlag int64) ([]DeviceCredential, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	return s.shard.ListDeviceCredentials(ctx, uid, deviceFlag)
}

func (s *ShardStore) ClearDeviceCredentials(ctx context.Context, uid string, deviceFlag int64) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.ClearDeviceCredentials(ctx, uid, deviceFlag)
}

func (s *ShardStore) UpsertChannelRuntimeMeta(ctx context.Context, meta ChannelRuntimeMeta) error {
	if err := s.validate(); err != nil {
		return err
	}
	_, err := s.shard.UpsertChannelRuntimeMeta(ctx, meta)
	return err
}

func (s *ShardStore) GetChannelRuntimeMeta(ctx context.Context, channelID string, channelType int64) (ChannelRuntimeMeta, error) {
	if err := s.validate(); err != nil {
		return ChannelRuntimeMeta{}, err
	}
	meta, ok, err := s.shard.GetChannelRuntimeMeta(ctx, channelID, channelType)
	return meta, foundError(ok, err)
}

// GetChannelRuntimeMetaReadOnly returns one runtime metadata row without cloning
// cached immutable Replicas/ISR slices on cache hits. Callers must not mutate
// the returned Replicas or ISR slices.
func (s *ShardStore) GetChannelRuntimeMetaReadOnly(ctx context.Context, channelID string, channelType int64) (ChannelRuntimeMeta, error) {
	if err := s.validate(); err != nil {
		return ChannelRuntimeMeta{}, err
	}
	meta, ok, err := s.shard.GetChannelRuntimeMetaReadOnly(ctx, channelID, channelType)
	return meta, foundError(ok, err)
}

func (s *ShardStore) DeleteChannelRuntimeMeta(ctx context.Context, channelID string, channelType int64) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.DeleteChannelRuntimeMeta(ctx, channelID, channelType)
}

func (s *ShardStore) AdvanceChannelRetentionThroughSeq(ctx context.Context, req ChannelRetentionAdvance) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.AdvanceChannelRetentionThroughSeq(ctx, req)
}

func (s *ShardStore) ListChannelRuntimeMetaPage(ctx context.Context, after ChannelRuntimeMetaCursor, limit int) ([]ChannelRuntimeMeta, ChannelRuntimeMetaCursor, bool, error) {
	if err := s.validate(); err != nil {
		return nil, ChannelRuntimeMetaCursor{}, false, err
	}
	return s.shard.ListChannelRuntimeMetaPage(ctx, after, limit)
}

// ListChannelRuntimeMetaPageInto reads one runtime metadata page while reusing dst capacity.
func (s *ShardStore) ListChannelRuntimeMetaPageInto(ctx context.Context, after ChannelRuntimeMetaCursor, limit int, dst []ChannelRuntimeMeta) ([]ChannelRuntimeMeta, ChannelRuntimeMetaCursor, bool, error) {
	if err := s.validate(); err != nil {
		return nil, ChannelRuntimeMetaCursor{}, false, err
	}
	return s.shard.ListChannelRuntimeMetaPageInto(ctx, after, limit, dst)
}

// ListChannelRuntimeMetaPageWithBackingInto reads one runtime metadata page while
// reusing both dst and u64Dst (backing slice for Replicas/ISR slices).
func (s *ShardStore) ListChannelRuntimeMetaPageWithBackingInto(ctx context.Context, after ChannelRuntimeMetaCursor, limit int, dst []ChannelRuntimeMeta, u64Dst []uint64) ([]ChannelRuntimeMeta, ChannelRuntimeMetaCursor, bool, []uint64, error) {
	if err := s.validate(); err != nil {
		return nil, ChannelRuntimeMetaCursor{}, false, u64Dst, err
	}
	return s.shard.ListChannelRuntimeMetaPageWithBackingInto(ctx, after, limit, dst, u64Dst)
}

func (s *ShardStore) AddSubscribers(ctx context.Context, channelID string, channelType int64, uids []string, mutationVersion ...uint64) error {
	if err := s.validate(); err != nil {
		return err
	}
	wb := s.db.NewWriteBatch()
	defer wb.Close()
	if err := wb.AddSubscribers(uint16(s.hashSlot), channelID, channelType, uids, mutationVersion...); err != nil {
		return err
	}
	return wb.Commit()
}

func (s *ShardStore) RemoveSubscribers(ctx context.Context, channelID string, channelType int64, uids []string, mutationVersion ...uint64) error {
	if err := s.validate(); err != nil {
		return err
	}
	wb := s.db.NewWriteBatch()
	defer wb.Close()
	if err := wb.RemoveSubscribers(uint16(s.hashSlot), channelID, channelType, uids, mutationVersion...); err != nil {
		return err
	}
	return wb.Commit()
}

func (s *ShardStore) ListSubscribersPage(ctx context.Context, channelID string, channelType int64, afterUID string, limit int) ([]string, string, bool, error) {
	if err := s.validate(); err != nil {
		return nil, "", false, err
	}
	return s.shard.ListSubscribersPage(ctx, channelID, channelType, afterUID, limit)
}

func (s *ShardStore) ListSubscribersSnapshot(ctx context.Context, channelID string, channelType int64) ([]string, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	return s.shard.SnapshotSubscribers(ctx, channelID, channelType)
}

func (s *ShardStore) ContainsSubscriber(ctx context.Context, channelID string, channelType int64, uid string) (bool, error) {
	if err := s.validate(); err != nil {
		return false, err
	}
	return s.shard.ContainsSubscriber(ctx, channelID, channelType, uid)
}

func (s *ShardStore) HasSubscribers(ctx context.Context, channelID string, channelType int64) (bool, error) {
	if err := s.validate(); err != nil {
		return false, err
	}
	return s.shard.HasSubscribers(ctx, channelID, channelType)
}

func (s *ShardStore) GetUserChannelMembership(ctx context.Context, uid, channelID string, channelType int64) (UserChannelMembership, error) {
	if err := s.validate(); err != nil {
		return UserChannelMembership{}, err
	}
	membership, ok, err := s.shard.GetUserChannelMembership(ctx, uid, channelID, channelType)
	return membership, foundError(ok, err)
}

func (s *ShardStore) UpsertUserChannelMembership(ctx context.Context, membership UserChannelMembership) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.UpsertUserChannelMembership(ctx, membership)
}

func (s *ShardStore) DeleteUserChannelMembership(ctx context.Context, uid string, key ChannelKey) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.DeleteUserChannelMembership(ctx, uid, key)
}

func (s *ShardStore) ListUserChannelMembershipPage(ctx context.Context, uid string, after UserChannelMembershipCursor, limit int) ([]UserChannelMembership, UserChannelMembershipCursor, bool, error) {
	if err := s.validate(); err != nil {
		return nil, UserChannelMembershipCursor{}, false, err
	}
	return s.shard.ListUserChannelMembershipPage(ctx, uid, after, limit)
}

// GetPersonDirectoryTask returns one durable pending person-directory task.
func (s *ShardStore) GetPersonDirectoryTask(ctx context.Context, channelID string, channelType int64) (PersonDirectoryTask, bool, error) {
	if err := s.validate(); err != nil {
		return PersonDirectoryTask{}, false, err
	}
	return s.shard.GetPersonDirectoryTask(ctx, channelID, channelType)
}

// ListPersonDirectoryTaskPage scans pending person-directory tasks in key order.
func (s *ShardStore) ListPersonDirectoryTaskPage(ctx context.Context, after PersonDirectoryTaskCursor, limit int) ([]PersonDirectoryTask, PersonDirectoryTaskCursor, bool, error) {
	if err := s.validate(); err != nil {
		return nil, PersonDirectoryTaskCursor{}, false, err
	}
	return s.shard.ListPersonDirectoryTaskPage(ctx, after, limit)
}

// ListPersonDirectoryTaskPageInto appends pending person-directory tasks into
// dst[:0] so callers can reuse one slice across scans.
func (s *ShardStore) ListPersonDirectoryTaskPageInto(ctx context.Context, after PersonDirectoryTaskCursor, limit int, dst []PersonDirectoryTask) ([]PersonDirectoryTask, PersonDirectoryTaskCursor, bool, error) {
	if err := s.validate(); err != nil {
		return nil, PersonDirectoryTaskCursor{}, false, err
	}
	return s.shard.ListPersonDirectoryTaskPageInto(ctx, after, limit, dst)
}

// GetUserCMDChannelMembership returns one UID-owned CMD directory row.
func (s *ShardStore) GetUserCMDChannelMembership(ctx context.Context, uid, commandChannelID string, channelType int64) (UserCMDChannelMembership, bool, error) {
	if err := s.validate(); err != nil {
		return UserCMDChannelMembership{}, false, err
	}
	return s.shard.GetUserCMDChannelMembership(ctx, uid, commandChannelID, channelType)
}

// ListUserCMDChannelMembershipPage returns CMD directory rows in stable key order.
func (s *ShardStore) ListUserCMDChannelMembershipPage(ctx context.Context, uid string, after UserCMDChannelMembershipCursor, limit int) ([]UserCMDChannelMembership, UserCMDChannelMembershipCursor, bool, error) {
	if err := s.validate(); err != nil {
		return nil, UserCMDChannelMembershipCursor{}, false, err
	}
	return s.shard.ListUserCMDChannelMembershipPage(ctx, uid, after, limit)
}

func (s *ShardStore) GetChannelLatest(ctx context.Context, channelID string, channelType int64) (ChannelLatest, error) {
	if err := s.validate(); err != nil {
		return ChannelLatest{}, err
	}
	latest, ok, err := s.shard.GetChannelLatest(ctx, channelID, channelType)
	return latest, foundError(ok, err)
}

func (s *ShardStore) UpsertChannelLatest(ctx context.Context, latest ChannelLatest) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.UpsertChannelLatest(ctx, latest)
}

func (s *ShardStore) AppendMessageEvent(ctx context.Context, event MessageEventAppend) (MessageEventAppendResult, error) {
	if err := s.validate(); err != nil {
		return MessageEventAppendResult{}, err
	}
	return s.shard.AppendMessageEvent(ctx, event)
}

func (s *ShardStore) GetMessageEventState(ctx context.Context, channelID string, channelType int64, clientMsgNo string, eventKey string) (MessageEventState, error) {
	if err := s.validate(); err != nil {
		return MessageEventState{}, err
	}
	state, ok, err := s.shard.GetMessageEventState(ctx, channelID, channelType, clientMsgNo, eventKey)
	return state, foundError(ok, err)
}

func (s *ShardStore) ListMessageEventStates(ctx context.Context, channelID string, channelType int64, clientMsgNo string, limit int) ([]MessageEventState, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	return s.shard.ListMessageEventStates(ctx, channelID, channelType, clientMsgNo, limit)
}

func (s *ShardStore) BindPluginUser(ctx context.Context, binding PluginUserBinding) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.BindPluginUser(ctx, binding)
}

func (s *ShardStore) UnbindPluginUser(ctx context.Context, uid, pluginNo string) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.UnbindPluginUser(ctx, uid, pluginNo)
}

func (s *ShardStore) ListPluginBindingsByUID(ctx context.Context, uid string) ([]PluginUserBinding, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	return s.shard.ListPluginBindingsByUID(ctx, uid)
}

func (s *ShardStore) ScanPluginBindingsByPluginNo(ctx context.Context, pluginNo string, after PluginUserBindingCursor, limit int) ([]PluginUserBinding, PluginUserBindingCursor, bool, error) {
	if err := s.validate(); err != nil {
		return nil, PluginUserBindingCursor{}, false, err
	}
	bindings, cursor, done, err := s.shard.ScanPluginBindingsByPluginNo(ctx, pluginNo, after, limit)
	return bindings, cursor, !done, err
}

func (s *ShardStore) ExistPluginBindingByUID(ctx context.Context, uid string) (bool, error) {
	if err := s.validate(); err != nil {
		return false, err
	}
	return s.shard.ExistPluginBindingByUID(ctx, uid)
}

func foundError(ok bool, err error) error {
	if err != nil {
		return err
	}
	if !ok {
		return dberrors.ErrNotFound
	}
	return nil
}

func optionalVersion(values []uint64) uint64 {
	if len(values) == 0 {
		return 0
	}
	return values[0]
}

func (s *Shard) listChannelsPage(ctx context.Context, after ChannelCursor, limit int) ([]Channel, ChannelCursor, bool, error) {
	if err := s.check(ctx); err != nil {
		return nil, ChannelCursor{}, false, err
	}
	if limit <= 0 {
		return nil, ChannelCursor{}, false, dberrors.ErrInvalidArgument
	}
	prefix := encodeRowPrefix(s.hashSlot, TableIDChannel)
	span := keycodec.NewPrefixSpan(prefix)
	if after.ChannelID != "" {
		span.Start = keycodec.PrefixEnd(encodeChannelRowKey(s.hashSlot, after.ChannelID, after.ChannelType, channelPrimaryFamilyID))
	}
	iter, err := s.db.engine.NewIter(engine.Span{Start: span.Start, End: span.End}, engine.IterOptions{})
	if err != nil {
		return nil, ChannelCursor{}, false, err
	}
	defer iter.Close()
	channels := make([]Channel, 0, limit)
	for ok := iter.First(); ok; ok = iter.Next() {
		if err := ctx.Err(); err != nil {
			return nil, ChannelCursor{}, false, err
		}
		channelID, channelType, familyID, ok := decodeChannelRowKey(prefix, iter.Key())
		if !ok {
			return nil, ChannelCursor{}, false, dberrors.ErrCorruptValue
		}
		if familyID != channelPrimaryFamilyID {
			continue
		}
		value, err := iter.Value()
		if err != nil {
			return nil, ChannelCursor{}, false, err
		}
		channel, err := decodeChannelValue(channelID, channelType, value)
		if err != nil {
			return nil, ChannelCursor{}, false, err
		}
		channels = append(channels, channel)
		if len(channels) == limit {
			return channels, ChannelCursor{ChannelID: channel.ChannelID, ChannelType: channel.ChannelType}, false, nil
		}
	}
	if err := iter.Error(); err != nil {
		return nil, ChannelCursor{}, false, err
	}
	return channels, ChannelCursor{}, true, nil
}

func decodeChannelRowKey(prefix []byte, key []byte) (string, int64, uint16, bool) {
	if !bytesHasPrefix(key, prefix) {
		return "", 0, 0, false
	}
	channelID, rest, err := keycodec.ReadString(key[len(prefix):])
	if err != nil {
		return "", 0, 0, false
	}
	channelType, rest, err := readKeyInt64Ordered(rest)
	if err != nil || len(rest) != 2 {
		return "", 0, 0, false
	}
	return channelID, channelType, binary.BigEndian.Uint16(rest), true
}

func isMetaRowKeyForTable(key []byte, tableID uint32) (HashSlot, bool) {
	if len(key) < 9 || key[0] != byte(keycodec.DomainMeta) || key[1] != byte(keycodec.PartitionHashSlot) || key[4] != byte(keycodec.SpaceRow) {
		return 0, false
	}
	if binary.BigEndian.Uint32(key[5:9]) != tableID {
		return 0, false
	}
	return HashSlot(binary.BigEndian.Uint16(key[2:4])), true
}

// ListChannelRuntimeMeta scans all runtime metadata rows.
func (db *DB) ListChannelRuntimeMeta(ctx context.Context) ([]ChannelRuntimeMeta, error) {
	if db == nil || db.meta == nil || db.meta.engine == nil {
		return nil, dberrors.ErrClosed
	}
	iter, err := db.meta.engine.NewIter(engine.Span{}, engine.IterOptions{})
	if err != nil {
		return nil, err
	}
	defer iter.Close()
	var out []ChannelRuntimeMeta
	for ok := iter.First(); ok; ok = iter.Next() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		key := iter.Key()
		hashSlot, ok := isMetaRowKeyForTable(key, TableIDChannelRuntimeMeta)
		if !ok {
			continue
		}
		prefix := encodeChannelRuntimeMetaRowPrefix(hashSlot)
		channelID, channelType, familyID, ok := decodeChannelRuntimeMetaRowKey(prefix, key)
		if !ok || familyID != channelRuntimeMetaPrimaryFamilyID {
			continue
		}
		value, err := iter.Value()
		if err != nil {
			return nil, err
		}
		meta, err := channelRuntimeMetaTable.decodeValue(key, channelRuntimeMetaPrimaryKey(channelID, channelType), value)
		if err != nil {
			return nil, err
		}
		out = append(out, meta)
	}
	return out, iter.Error()
}

// Hash-slot migration DB-level compatibility helpers.
func (db *DB) UpsertHashSlotMigrationState(ctx context.Context, state HashSlotMigrationState) error {
	return db.ForHashSlot(uint16(state.HashSlot)).UpsertHashSlotMigrationState(ctx, state)
}

func (db *DB) LoadHashSlotMigrationState(ctx context.Context, hashSlot uint16) (HashSlotMigrationState, error) {
	return db.ForHashSlot(hashSlot).LoadHashSlotMigrationState(ctx)
}

func (db *DB) DeleteHashSlotMigrationState(ctx context.Context, hashSlot uint16) error {
	return db.ForHashSlot(hashSlot).DeleteHashSlotMigrationState(ctx)
}

func (db *DB) MarkAppliedHashSlotDelta(ctx context.Context, delta AppliedHashSlotDelta) error {
	return db.ForHashSlot(uint16(delta.HashSlot)).MarkAppliedHashSlotDelta(ctx, delta)
}

func (db *DB) HasAppliedHashSlotDelta(ctx context.Context, delta AppliedHashSlotDelta) (bool, error) {
	return db.ForHashSlot(uint16(delta.HashSlot)).HasAppliedHashSlotDelta(ctx, delta)
}

func (db *DB) ListAppliedHashSlotDeltas(ctx context.Context, hashSlot uint16) ([]AppliedHashSlotDelta, error) {
	return db.ForHashSlot(hashSlot).ListAppliedHashSlotDeltas(ctx)
}

func (db *DB) DeleteAppliedHashSlotDelta(ctx context.Context, delta AppliedHashSlotDelta) error {
	return db.ForHashSlot(uint16(delta.HashSlot)).DeleteAppliedHashSlotDelta(ctx, delta)
}

func (db *DB) UpsertHashSlotMigrationOutbox(ctx context.Context, row HashSlotMigrationOutboxRow) error {
	return db.ForHashSlot(uint16(row.HashSlot)).UpsertHashSlotMigrationOutbox(ctx, row)
}

func (db *DB) LoadHashSlotMigrationOutbox(ctx context.Context, hashSlot uint16, sourceSlot, targetSlot, sourceIndex uint64) (HashSlotMigrationOutboxRow, error) {
	return db.ForHashSlot(hashSlot).LoadHashSlotMigrationOutbox(ctx, sourceSlot, targetSlot, sourceIndex)
}

func (db *DB) ListHashSlotMigrationOutbox(ctx context.Context, hashSlot uint16, sourceSlot, targetSlot, afterSourceIndex uint64, limit int) ([]HashSlotMigrationOutboxRow, error) {
	return db.ForHashSlot(hashSlot).ListHashSlotMigrationOutbox(ctx, sourceSlot, targetSlot, afterSourceIndex, limit)
}

func (db *DB) DeleteHashSlotMigrationOutbox(ctx context.Context, hashSlot uint16, sourceSlot, targetSlot, sourceIndex uint64) error {
	return db.ForHashSlot(hashSlot).DeleteHashSlotMigrationOutbox(ctx, sourceSlot, targetSlot, sourceIndex)
}

func (db *DB) DeleteAllHashSlotMigrationOutbox(ctx context.Context, hashSlot uint16) error {
	return db.ForHashSlot(hashSlot).DeleteAllHashSlotMigrationOutbox(ctx)
}

func (db *DB) ListHashSlotMigrationStates(ctx context.Context) ([]HashSlotMigrationState, error) {
	if db == nil || db.meta == nil || db.meta.engine == nil {
		return nil, dberrors.ErrClosed
	}
	iter, err := db.meta.engine.NewIter(engine.Span{}, engine.IterOptions{})
	if err != nil {
		return nil, err
	}
	defer iter.Close()
	var out []HashSlotMigrationState
	for ok := iter.First(); ok; ok = iter.Next() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		key := iter.Key()
		hashSlot, ok := isMetaRowKeyForTable(key, TableIDHashSlotMigration)
		if !ok || !bytesHasPrefix(key, encodeHashSlotMigrationStateKey(hashSlot)) {
			continue
		}
		value, err := iter.Value()
		if err != nil {
			return nil, err
		}
		state, err := decodeHashSlotMigrationStateValue(hashSlot, value)
		if err != nil {
			return nil, err
		}
		out = append(out, state)
	}
	return out, iter.Error()
}

func (s *ShardStore) UpsertHashSlotMigrationState(ctx context.Context, state HashSlotMigrationState) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.UpsertHashSlotMigrationState(ctx, state)
}

func (s *ShardStore) LoadHashSlotMigrationState(ctx context.Context) (HashSlotMigrationState, error) {
	if err := s.validate(); err != nil {
		return HashSlotMigrationState{}, err
	}
	state, ok, err := s.shard.LoadHashSlotMigrationState(ctx)
	return state, foundError(ok, err)
}

func (s *ShardStore) DeleteHashSlotMigrationState(ctx context.Context) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.DeleteHashSlotMigrationState(ctx)
}

func (s *ShardStore) MarkAppliedHashSlotDelta(ctx context.Context, delta AppliedHashSlotDelta) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.MarkAppliedHashSlotDelta(ctx, delta)
}

func (s *ShardStore) HasAppliedHashSlotDelta(ctx context.Context, delta AppliedHashSlotDelta) (bool, error) {
	if err := s.validate(); err != nil {
		return false, err
	}
	return s.shard.HasAppliedHashSlotDelta(ctx, delta)
}

func (s *ShardStore) ListAppliedHashSlotDeltas(ctx context.Context) ([]AppliedHashSlotDelta, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	return s.shard.ListAppliedHashSlotDeltas(ctx)
}

func (s *ShardStore) DeleteAppliedHashSlotDelta(ctx context.Context, delta AppliedHashSlotDelta) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.DeleteAppliedHashSlotDelta(ctx, delta)
}

func (s *ShardStore) UpsertHashSlotMigrationOutbox(ctx context.Context, row HashSlotMigrationOutboxRow) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.UpsertHashSlotMigrationOutbox(ctx, row)
}

func (s *ShardStore) LoadHashSlotMigrationOutbox(ctx context.Context, sourceSlot, targetSlot, sourceIndex uint64) (HashSlotMigrationOutboxRow, error) {
	if err := s.validate(); err != nil {
		return HashSlotMigrationOutboxRow{}, err
	}
	row, ok, err := s.shard.LoadHashSlotMigrationOutbox(ctx, sourceSlot, targetSlot, sourceIndex)
	return row, foundError(ok, err)
}

func (s *ShardStore) ListHashSlotMigrationOutbox(ctx context.Context, sourceSlot, targetSlot, afterSourceIndex uint64, limit int) ([]HashSlotMigrationOutboxRow, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	return s.shard.ListHashSlotMigrationOutbox(ctx, sourceSlot, targetSlot, afterSourceIndex, limit)
}

func (s *ShardStore) DeleteHashSlotMigrationOutbox(ctx context.Context, sourceSlot, targetSlot, sourceIndex uint64) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.DeleteHashSlotMigrationOutbox(ctx, sourceSlot, targetSlot, sourceIndex)
}

func (s *ShardStore) DeleteHashSlotMigrationOutboxThrough(ctx context.Context, sourceSlot, targetSlot, sourceIndex uint64) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.DeleteHashSlotMigrationOutboxThrough(ctx, sourceSlot, targetSlot, sourceIndex)
}

func (s *ShardStore) DeleteAllHashSlotMigrationOutbox(ctx context.Context) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.DeleteAllHashSlotMigrationOutbox(ctx)
}

// WriteBatch accumulates compatibility mutations and commits them atomically.
type WriteBatch struct {
	db               *DB
	batch            *Batch
	err              error
	migrationCreates map[string]ChannelMigrationTask
}

func (b *WriteBatch) Close() error {
	if b == nil || b.batch == nil {
		return nil
	}
	return b.batch.Close()
}

func (b *WriteBatch) Commit() error {
	if b == nil {
		return dberrors.ErrClosed
	}
	if b.err != nil {
		return b.err
	}
	return b.batch.Commit(context.Background())
}

func (b *WriteBatch) ensure() error {
	if b == nil || b.batch == nil || b.db == nil || b.db.meta == nil {
		return dberrors.ErrClosed
	}
	if b.err != nil {
		return b.err
	}
	return nil
}

// SetSlotAppliedIndex stages the physical Slot watermark with this mutation batch.
func (b *WriteBatch) SetSlotAppliedIndex(slotID uint64, index uint64) error {
	if err := b.ensure(); err != nil {
		return err
	}
	return b.batch.SetSlotAppliedIndex(slotID, index)
}

func (b *WriteBatch) CreateUser(hashSlot uint16, user User) error {
	if err := b.ensure(); err != nil {
		return err
	}
	key := encodeUserRowKey(HashSlot(hashSlot), user.UID, userPrimaryFamilyID)
	b.batch.addOp(HashSlot(hashSlot), func(ctx context.Context, state *batchCommitState, batch *engine.Batch) error {
		if overlay, ok := state.tableRows[string(key)]; ok && overlay.exists {
			return nil
		}
		if _, ok, err := state.db.get(key); err != nil || ok {
			return err
		}
		value := encodeUserValue(user)
		if err := batch.Set(key, value); err != nil {
			return err
		}
		state.setTableRow(string(key), tableRowOverlay{value: append([]byte(nil), value...), exists: true})
		return nil
	})
	return nil
}

func (b *WriteBatch) UpsertUser(hashSlot uint16, user User) error {
	if err := b.ensure(); err != nil {
		return err
	}
	return b.batch.UpsertUser(HashSlot(hashSlot), user)
}

func (b *WriteBatch) UpsertDevice(hashSlot uint16, device Device) error {
	if err := b.ensure(); err != nil {
		return err
	}
	return deviceTable.StageUpsert(b.batch, HashSlot(hashSlot), device)
}

func (b *WriteBatch) UpsertDeviceCredential(hashSlot uint16, cred DeviceCredential) error {
	if err := b.ensure(); err != nil {
		return err
	}
	return stageUpsertDeviceCredential(b.batch, HashSlot(hashSlot), cred)
}

func (b *WriteBatch) ClearDeviceCredentials(hashSlot uint16, uid string, deviceFlag int64) error {
	if err := b.ensure(); err != nil {
		return err
	}
	return stageClearDeviceCredentials(b.batch, HashSlot(hashSlot), uid, deviceFlag)
}

func (b *WriteBatch) UpsertChannel(hashSlot uint16, channel Channel) error {
	if err := b.ensure(); err != nil {
		return err
	}
	return b.batch.UpsertChannel(HashSlot(hashSlot), channel)
}

// CreateChannelConditionally stages a create-only channel mutation.
func (b *WriteBatch) CreateChannelConditionally(hashSlot uint16, channel Channel) (*ChannelConditionalMutationResult, error) {
	if err := b.ensure(); err != nil {
		return nil, err
	}
	if err := validateChannel(channel); err != nil {
		return nil, err
	}
	hs := HashSlot(hashSlot)
	primaryKey := encodeChannelRowKey(hs, channel.ChannelID, channel.ChannelType, channelPrimaryFamilyID)
	result := &ChannelConditionalMutationResult{}
	b.batch.markSlotDirty(hs, dirtyMaskChannel)
	b.batch.addOp(hs, func(ctx context.Context, state *batchCommitState, batch *engine.Batch) error {
		_, exists, err := state.loadChannel(ctx, primaryKey, channel.ChannelID, channel.ChannelType)
		if err != nil {
			return err
		}
		if exists {
			return nil
		}
		shard := &Shard{db: state.db, hashSlot: hs}
		if err := shard.stageChannel(batch, primaryKey, channel); err != nil {
			return err
		}
		state.publishChannel(primaryKey, channel)
		result.Applied = true
		return nil
	})
	return result, nil
}

// PatchChannelBusinessFlags stages an existing-only partial flag update.
func (b *WriteBatch) PatchChannelBusinessFlags(hashSlot uint16, channelID string, channelType int64, flags ChannelBusinessFlags) (*ChannelConditionalMutationResult, error) {
	if err := b.ensure(); err != nil {
		return nil, err
	}
	if err := validateKeyString(channelID); err != nil {
		return nil, err
	}
	hs := HashSlot(hashSlot)
	primaryKey := encodeChannelRowKey(hs, channelID, channelType, channelPrimaryFamilyID)
	result := &ChannelConditionalMutationResult{}
	b.batch.markSlotDirty(hs, dirtyMaskChannel)
	b.batch.addOp(hs, func(ctx context.Context, state *batchCommitState, batch *engine.Batch) error {
		channel, exists, err := state.loadChannel(ctx, primaryKey, channelID, channelType)
		if err != nil {
			return err
		}
		if !exists {
			return nil
		}
		wasDisbanded := channel.Disband != 0
		channel.Ban = flags.Ban
		if flags.Disband != 0 {
			channel.Disband = 1
		}
		if !flags.PreserveSendBan {
			if flags.SendBan != 0 && flags.SendBan != 1 {
				return ErrInvalidArgument
			}
			if wasDisbanded && channel.SendBan != flags.SendBan {
				return ErrStaleMeta
			}
			r := nextSendBan(SendBanResult{Status: "ok", SendBan: channel.SendBan, Version: channel.SendBanVersion}, flags.SendBan, nil)
			if r.Status != "ok" {
				return ErrStaleMeta
			}
			channel.SendBan, channel.SendBanVersion = r.SendBan, r.Version
		}
		shard := &Shard{db: state.db, hashSlot: hs}
		if err := shard.stageChannel(batch, primaryKey, channel); err != nil {
			return err
		}
		state.publishChannel(primaryKey, channel)
		result.Applied = true
		return nil
	})
	return result, nil
}

func (b *WriteBatch) DeleteChannel(hashSlot uint16, channelID string, channelType int64) error {
	if err := b.ensure(); err != nil {
		return err
	}
	return b.batch.DeleteChannel(HashSlot(hashSlot), channelID, channelType)
}

func (b *WriteBatch) UpsertChannelRuntimeMeta(hashSlot uint16, meta ChannelRuntimeMeta) error {
	if err := b.ensure(); err != nil {
		return err
	}
	_, err := b.batch.UpsertChannelRuntimeMeta(HashSlot(hashSlot), meta)
	return err
}

// CreateChannelRuntimeMeta stages a create-only runtime metadata mutation.
func (b *WriteBatch) CreateChannelRuntimeMeta(hashSlot uint16, meta ChannelRuntimeMeta) (*ChannelRuntimeMetaCreateResult, error) {
	if err := b.ensure(); err != nil {
		return nil, err
	}
	return b.batch.CreateChannelRuntimeMeta(HashSlot(hashSlot), meta)
}

func (b *WriteBatch) DeleteChannelRuntimeMeta(hashSlot uint16, channelID string, channelType int64) error {
	if err := b.ensure(); err != nil {
		return err
	}
	return b.batch.deleteChannelRuntimeMeta(HashSlot(hashSlot), channelID, channelType, false)
}

func (b *WriteBatch) AdvanceChannelRetentionThroughSeq(hashSlot uint16, req ChannelRetentionAdvance) error {
	if err := b.ensure(); err != nil {
		return err
	}
	b.batch.addOp(HashSlot(hashSlot), func(ctx context.Context, state *batchCommitState, batch *engine.Batch) error {
		key := encodeChannelRuntimeMetaRowKey(HashSlot(hashSlot), req.ChannelID, req.ChannelType, channelRuntimeMetaPrimaryFamilyID)
		existing, exists, err := state.loadRuntimeMeta(ctx, HashSlot(hashSlot), key, req.ChannelID, req.ChannelType)
		if err != nil {
			return err
		}
		if !exists {
			return dberrors.ErrNotFound
		}
		if existing.ChannelEpoch != req.ExpectedChannelEpoch ||
			existing.LeaderEpoch != req.ExpectedLeaderEpoch ||
			existing.Leader != req.ExpectedLeader ||
			existing.LeaseUntilMS != req.ExpectedLeaseUntilMS {
			return dberrors.ErrConflict
		}
		if req.RetentionThroughSeq <= existing.RetentionThroughSeq {
			return nil
		}
		next := existing
		next.RetentionThroughSeq = req.RetentionThroughSeq
		next.RetentionUpdatedAtMS = req.RetentionUpdatedAtMS
		next.RouteGeneration = nextChannelRouteGeneration(existing.RouteGeneration)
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
	return nil
}

func (b *WriteBatch) AddSubscribers(hashSlot uint16, channelID string, channelType int64, uids []string, mutationVersion ...uint64) error {
	_, err := b.stageSubscribers(hashSlot, channelID, channelType, uids, optionalVersion(mutationVersion), true)
	return err
}

func (b *WriteBatch) RemoveSubscribers(hashSlot uint16, channelID string, channelType int64, uids []string, mutationVersion ...uint64) error {
	_, err := b.stageSubscribers(hashSlot, channelID, channelType, uids, optionalVersion(mutationVersion), false)
	return err
}

// AddSubscribersCounted stages a set add and returns a result populated by Commit.
func (b *WriteBatch) AddSubscribersCounted(hashSlot uint16, channelID string, channelType int64, uids []string, mutationVersion ...uint64) (*SubscriberMutationResult, error) {
	return b.stageSubscribers(hashSlot, channelID, channelType, uids, optionalVersion(mutationVersion), true)
}

// RemoveSubscribersCounted stages a set removal and returns a result populated by Commit.
func (b *WriteBatch) RemoveSubscribersCounted(hashSlot uint16, channelID string, channelType int64, uids []string, mutationVersion ...uint64) (*SubscriberMutationResult, error) {
	return b.stageSubscribers(hashSlot, channelID, channelType, uids, optionalVersion(mutationVersion), false)
}

func (b *WriteBatch) UpsertUserChannelMembership(hashSlot uint16, membership UserChannelMembership) error {
	if err := b.ensure(); err != nil {
		return err
	}
	return b.batch.UpsertUserChannelMembership(HashSlot(hashSlot), membership)
}

// EnsureUserChannelMembership stages a create-if-absent UID membership.
func (b *WriteBatch) EnsureUserChannelMembership(hashSlot uint16, membership UserChannelMembership) error {
	if err := b.ensure(); err != nil {
		return err
	}
	return b.batch.EnsureUserChannelMembership(HashSlot(hashSlot), membership)
}

// EnsurePersonDirectoryTask stages atomic pending-state task admission.
func (b *WriteBatch) EnsurePersonDirectoryTask(hashSlot uint16, task PersonDirectoryTask) error {
	if err := b.ensure(); err != nil {
		return err
	}
	return b.batch.EnsurePersonDirectoryTask(HashSlot(hashSlot), task)
}

// CompletePersonDirectoryTask stages atomic task removal and ready transition.
func (b *WriteBatch) CompletePersonDirectoryTask(hashSlot uint16, location PersonDirectoryTaskLocation) error {
	if err := b.ensure(); err != nil {
		return err
	}
	return b.batch.CompletePersonDirectoryTask(HashSlot(hashSlot), location)
}

func (b *WriteBatch) AdvanceUserChannelMembershipReadSeq(hashSlot uint16, uid string, key ChannelKey, readSeq uint64, updatedAt int64) error {
	if err := b.ensure(); err != nil {
		return err
	}
	return b.batch.AdvanceUserChannelMembershipReadSeq(HashSlot(hashSlot), uid, key, readSeq, updatedAt)
}

func (b *WriteBatch) ActivateUserChannelMembership(hashSlot uint16, uid string, key ChannelKey, activatedAt, updatedAt int64) error {
	if err := b.ensure(); err != nil {
		return err
	}
	return b.batch.ActivateUserChannelMembership(HashSlot(hashSlot), uid, key, activatedAt, updatedAt)
}

func (b *WriteBatch) HideUserChannelMembership(hashSlot uint16, uid string, key ChannelKey, deletedToSeq uint64, updatedAt int64) error {
	if err := b.ensure(); err != nil {
		return err
	}
	return b.batch.HideUserChannelMembership(HashSlot(hashSlot), uid, key, deletedToSeq, updatedAt)
}

func (b *WriteBatch) DeleteUserChannelMembership(hashSlot uint16, uid string, key ChannelKey) error {
	if err := b.ensure(); err != nil {
		return err
	}
	return b.batch.DeleteUserChannelMembership(HashSlot(hashSlot), uid, key)
}

// UpsertUserCMDChannelMembership stages one CMD directory binding.
func (b *WriteBatch) UpsertUserCMDChannelMembership(hashSlot uint16, membership UserCMDChannelMembership) error {
	if err := b.ensure(); err != nil {
		return err
	}
	return b.batch.UpsertUserCMDChannelMembership(HashSlot(hashSlot), membership)
}

// AdvanceUserCMDChannelMembershipAckSeq stages one monotonic CMD acknowledgement.
func (b *WriteBatch) AdvanceUserCMDChannelMembershipAckSeq(hashSlot uint16, membership UserCMDChannelMembership) error {
	if err := b.ensure(); err != nil {
		return err
	}
	return b.batch.AdvanceUserCMDChannelMembershipAckSeq(HashSlot(hashSlot), membership)
}

// TombstoneUserCMDChannelMembership stages one CMD directory unbind.
func (b *WriteBatch) TombstoneUserCMDChannelMembership(hashSlot uint16, membership UserCMDChannelMembership) error {
	if err := b.ensure(); err != nil {
		return err
	}
	return b.batch.TombstoneUserCMDChannelMembership(HashSlot(hashSlot), membership)
}

func (b *WriteBatch) UpsertChannelLatest(hashSlot uint16, latest ChannelLatest) error {
	if err := b.ensure(); err != nil {
		return err
	}
	return b.batch.UpsertChannelLatest(HashSlot(hashSlot), latest)
}

func (b *WriteBatch) AppendMessageEvent(hashSlot uint16, event MessageEventAppend) (MessageEventAppendResult, error) {
	if err := b.ensure(); err != nil {
		return MessageEventAppendResult{}, err
	}
	return b.batch.AppendMessageEvent(HashSlot(hashSlot), event)
}

func (b *WriteBatch) stageSubscribers(hashSlot uint16, channelID string, channelType int64, uids []string, mutationVersion uint64, add bool) (*SubscriberMutationResult, error) {
	if err := b.ensure(); err != nil {
		return nil, err
	}
	if channelType == channelTypeThread {
		return nil, dberrors.ErrInvalidArgument
	}
	if err := validateKeyString(channelID); err != nil {
		return nil, err
	}
	normalized, err := normalizeSubscriberUIDs(uids)
	if err != nil {
		return nil, err
	}
	result := &SubscriberMutationResult{RequestedCount: len(normalized)}
	hs := HashSlot(hashSlot)
	b.batch.markSlotDirty(hs, dirtyMaskSubscriber|dirtyMaskChannel)
	b.batch.addSubscriberReadOp(hs, channelID, channelType, func(ctx context.Context, state *batchCommitState, batch *engine.Batch) error {
		result.ChangedCount = 0 // Commit group rebuilds start from fresh durable state.
		primaryKey := encodeChannelRowKey(hs, channelID, channelType, channelPrimaryFamilyID)
		channel, channelExists, err := state.loadChannel(ctx, primaryKey, channelID, channelType)
		if err != nil {
			return err
		}
		if !channelExists {
			channel = Channel{ChannelID: channelID, ChannelType: channelType}
		}
		if mutationVersion > 0 {
			if channelExists && channel.SubscriberMutationVersion > mutationVersion {
				return dberrors.ErrConflict
			}
			channel.SubscriberMutationVersion = mutationVersion
		}
		var keyBuf [128]byte
		var valBuf [32]byte
		keyPrefix := appendSubscriberRowPrefix(keyBuf[:0], hs, channelID, channelType)
		prefixLen := len(keyPrefix)
		trackOverlay := state.hasLaterSubscriberReaderFor(hs, channelID, channelType)
		if trackOverlay && len(normalized) > 4 {
			state.ensureSubscriberRowsCap(len(normalized))
		}
		for _, uid := range normalized {
			key := keycodec.AppendString(keyPrefix[:prefixLen], uid)
			key = keycodec.AppendUint16(key, subscriberPrimaryFamilyID)
			exists, err := state.loadSubscriberExists(key)
			if err != nil {
				return err
			}
			if add {
				if !exists {
					incarnation, err := allocateSubscriberIncarnation(state, hs)
					if err != nil {
						return err
					}
					value, err := encodeSubscriberValueInto(valBuf[:0], key, incarnation)
					if err != nil {
						return err
					}
					if err = batch.Set(key, value); err != nil {
						return err
					}
					channel.SubscriberCount++
					result.ChangedCount++
					if trackOverlay {
						state.setSubscriberRow(key, true)
					}
				}
			} else {
				if exists && channel.SubscriberCount > 0 {
					channel.SubscriberCount--
				}
				if exists {
					result.ChangedCount++
					if trackOverlay {
						state.setSubscriberRow(key, false)
					}
				}
				if err := batch.Delete(key); err != nil {
					return err
				}
			}
		}
		if add && result.ChangedCount > 0 {
			if err := flushSubscriberSequence(state, batch, hs); err != nil {
				return err
			}
		}
		if channelExists || mutationVersion > 0 {
			if err := (&Shard{db: state.db, hashSlot: hs}).stageChannel(batch, primaryKey, channel); err != nil {
				return err
			}
			state.publishChannel(primaryKey, channel)
		}
		return nil
	})
	return result, nil
}

func (b *WriteBatch) BindPluginUser(hashSlot uint16, binding PluginUserBinding) error {
	if err := b.ensure(); err != nil {
		return err
	}
	return pluginBindingTable.StageUpsert(b.batch, HashSlot(hashSlot), binding)
}

func (b *WriteBatch) UnbindPluginUser(hashSlot uint16, uid, pluginNo string) error {
	if err := b.ensure(); err != nil {
		return err
	}
	return pluginBindingTable.StageDelete(b.batch, HashSlot(hashSlot), KeyParts{String(uid), String(pluginNo)})
}

func (b *WriteBatch) UpsertHashSlotMigrationState(state HashSlotMigrationState) error {
	if err := b.ensure(); err != nil {
		return err
	}
	hs := state.HashSlot
	b.batch.db.markHashSlotMigrationDirty(hs)
	b.batch.addOp(hs, func(_ context.Context, st *batchCommitState, _ *engine.Batch) error {
		st.db.markHashSlotMigrationDirty(hs)
		return nil
	})
	return hashSlotMigrationTable.StageUpsert(b.batch, hs, state)
}

func (b *WriteBatch) DeleteHashSlotMigrationState(hashSlot uint16) error {
	if err := b.ensure(); err != nil {
		return err
	}
	hs := HashSlot(hashSlot)
	b.batch.db.markHashSlotMigrationDirty(hs)
	b.batch.addOp(hs, func(_ context.Context, st *batchCommitState, _ *engine.Batch) error {
		st.db.markHashSlotMigrationDirty(hs)
		return nil
	})
	return hashSlotMigrationTable.StageDelete(b.batch, hs, hashSlotMigrationStatePrimaryKey())
}

func (b *WriteBatch) MarkAppliedHashSlotDelta(delta AppliedHashSlotDelta) error {
	if err := b.ensure(); err != nil {
		return err
	}
	b.batch.addOp(delta.HashSlot, func(ctx context.Context, st *batchCommitState, batch *engine.Batch) error {
		return batch.Set(encodeAppliedHashSlotDeltaKey(delta), nil)
	})
	return nil
}

func (b *WriteBatch) DeleteAppliedHashSlotDelta(delta AppliedHashSlotDelta) error {
	if err := b.ensure(); err != nil {
		return err
	}
	b.batch.addOp(delta.HashSlot, func(ctx context.Context, st *batchCommitState, batch *engine.Batch) error {
		return batch.Delete(encodeAppliedHashSlotDeltaKey(delta))
	})
	return nil
}

func (b *WriteBatch) UpsertHashSlotMigrationOutbox(row HashSlotMigrationOutboxRow) error {
	if err := b.ensure(); err != nil {
		return err
	}
	b.batch.addOp(row.HashSlot, func(ctx context.Context, st *batchCommitState, batch *engine.Batch) error {
		return batch.Set(encodeHashSlotMigrationOutboxKey(row.HashSlot, row.SourceSlot, row.TargetSlot, row.SourceIndex), encodeHashSlotMigrationOutboxValue(row))
	})
	return nil
}

func (b *WriteBatch) DeleteHashSlotMigrationOutbox(hashSlot uint16, sourceSlot, targetSlot, sourceIndex uint64) error {
	if err := b.ensure(); err != nil {
		return err
	}
	b.batch.addOp(HashSlot(hashSlot), func(ctx context.Context, st *batchCommitState, batch *engine.Batch) error {
		return batch.Delete(encodeHashSlotMigrationOutboxKey(HashSlot(hashSlot), sourceSlot, targetSlot, sourceIndex))
	})
	return nil
}

func (b *WriteBatch) DeleteHashSlotMigrationOutboxForPair(hashSlot uint16, sourceSlot, targetSlot uint64) error {
	if err := b.ensure(); err != nil {
		return err
	}
	prefix := encodeHashSlotMigrationOutboxPrefix(HashSlot(hashSlot), sourceSlot, targetSlot)
	b.batch.addOp(HashSlot(hashSlot), func(ctx context.Context, st *batchCommitState, batch *engine.Batch) error {
		return batch.DeleteRange(engine.Span{Start: prefix, End: keycodec.PrefixEnd(prefix)})
	})
	return nil
}

func (b *WriteBatch) DeleteHashSlotMigrationOutboxThrough(hashSlot uint16, sourceSlot, targetSlot, sourceIndex uint64) error {
	if err := b.ensure(); err != nil {
		return err
	}
	start := encodeHashSlotMigrationOutboxPrefix(HashSlot(hashSlot), sourceSlot, targetSlot)
	end := keycodec.PrefixEnd(encodeHashSlotMigrationOutboxKey(HashSlot(hashSlot), sourceSlot, targetSlot, sourceIndex))
	b.batch.addOp(HashSlot(hashSlot), func(ctx context.Context, st *batchCommitState, batch *engine.Batch) error {
		return batch.DeleteRange(engine.Span{Start: start, End: end})
	})
	return nil
}

func (b *WriteBatch) DeleteAllHashSlotMigrationOutbox(hashSlot uint16) error {
	if err := b.ensure(); err != nil {
		return err
	}
	prefix := encodeHashSlotMigrationOutboxHashSlotPrefix(HashSlot(hashSlot))
	b.batch.addOp(HashSlot(hashSlot), func(ctx context.Context, st *batchCommitState, batch *engine.Batch) error {
		return batch.DeleteRange(engine.Span{Start: prefix, End: keycodec.PrefixEnd(prefix)})
	})
	return nil
}

func (b *WriteBatch) CreateChannelMigrationTask(hashSlot uint16, task ChannelMigrationTask) error {
	if err := b.ensure(); err != nil {
		return err
	}
	if err := validateChannelMigrationTask(task); err != nil {
		return err
	}
	hs := HashSlot(hashSlot)
	primaryKey, err := channelMigrationTaskRowKey(hs, task.ChannelID, task.ChannelType, task.TaskID)
	if err != nil {
		return err
	}
	if existing, ok := b.migrationCreates[string(primaryKey)]; ok {
		if existing == task {
			return nil
		}
		return dberrors.ErrAlreadyExists
	}
	if task.IsActive() {
		activeKey := encodeChannelMigrationActiveIndexKey(hs, task.ChannelID, task.ChannelType)
		staging := b.batch.ensureStaging()
		if staging.migrationActive == nil {
			staging.migrationActive = make(map[string]struct{})
		}
		if _, ok := staging.migrationActive[string(activeKey)]; ok {
			return dberrors.ErrAlreadyExists
		}
		staging.migrationActive[string(activeKey)] = struct{}{}
	}
	if b.migrationCreates == nil {
		b.migrationCreates = make(map[string]ChannelMigrationTask)
	}
	b.migrationCreates[string(primaryKey)] = task
	b.batch.markSlotDirty(hs, dirtyMaskChannelMigration)
	b.batch.addOp(hs, func(ctx context.Context, st *batchCommitState, batch *engine.Batch) error {
		shard := &Shard{db: st.db, hashSlot: hs}
		existing, exists, err := st.loadChannelMigrationTask(ctx, hs, primaryKey, task.ChannelID, task.ChannelType, task.TaskID)
		if err != nil {
			return err
		}
		if exists {
			if existing == task {
				return nil
			}
			return dberrors.ErrAlreadyExists
		}
		if err := shard.stageUpsertChannelMigrationTask(ctx, batch, task); err != nil {
			return err
		}
		st.setMigrationTask(primaryKey, migrationTaskOverlay{task: task, exists: true})
		return nil
	})
	return nil
}

func (b *WriteBatch) CreateChannelMigrationTaskWithRuntimeGuard(hashSlot uint16, req ChannelMigrationTaskCreate) error {
	if err := b.ensure(); err != nil {
		return err
	}
	if err := validateChannelMigrationTaskCreate(req); err != nil {
		return err
	}
	hs := HashSlot(hashSlot)
	b.batch.addOp(hs, func(ctx context.Context, st *batchCommitState, batch *engine.Batch) error {
		primaryKey, err := channelMigrationTaskRowKey(hs, req.Task.ChannelID, req.Task.ChannelType, req.Task.TaskID)
		if err != nil {
			return err
		}
		existing, exists, err := st.loadChannelMigrationTask(ctx, hs, primaryKey, req.Task.ChannelID, req.Task.ChannelType, req.Task.TaskID)
		if err != nil {
			return err
		}
		if exists {
			if existing == req.Task {
				return nil
			}
			return dberrors.ErrAlreadyExists
		}
		metaKey := encodeChannelRuntimeMetaRowKey(hs, req.RuntimeGuard.ChannelID, req.RuntimeGuard.ChannelType, channelRuntimeMetaPrimaryFamilyID)
		meta, ok, err := st.loadRuntimeMeta(ctx, hs, metaKey, req.RuntimeGuard.ChannelID, req.RuntimeGuard.ChannelType)
		if err != nil {
			return err
		}
		if !ok {
			return dberrors.ErrNotFound
		}
		if !req.RuntimeGuard.matches(meta) {
			return dberrors.ErrConflict
		}
		return nil
	})
	return b.CreateChannelMigrationTask(hashSlot, req.Task)
}

func (b *WriteBatch) ClaimChannelMigrationTask(hashSlot uint16, req ChannelMigrationTaskClaim) error {
	if err := validateChannelMigrationTaskClaim(req); err != nil {
		return err
	}
	return b.stageChannelMigrationTask(hashSlot, req.Guard, func(task ChannelMigrationTask) (ChannelMigrationTask, error) {
		if !canClaimChannelMigrationTask(task, req) {
			return ChannelMigrationTask{}, dberrors.ErrConflict
		}
		task.Status = req.Status
		task.Phase = req.Phase
		task.OwnerNodeID = req.OwnerNodeID
		task.OwnerLeaseUntilMS = req.OwnerLeaseUntilMS
		task.UpdatedAtMS = req.UpdatedAtMS
		return task, nil
	})
}

func (b *WriteBatch) AdvanceChannelMigrationTask(hashSlot uint16, req ChannelMigrationTaskAdvance) error {
	return b.stageChannelMigrationTask(hashSlot, req.Guard, func(task ChannelMigrationTask) (ChannelMigrationTask, error) {
		task.Status = req.Status
		task.Phase = req.Phase
		task.Attempt = req.Attempt
		task.NextRunAtMS = req.NextRunAtMS
		task.BlockerCode = req.BlockerCode
		task.BlockerMessage = req.BlockerMessage
		task.LastError = req.LastError
		task.UpdatedAtMS = req.UpdatedAtMS
		task.CompletedAtMS = req.CompletedAtMS
		task.Progress = req.Progress
		if req.CutoverProof != (ChannelMigrationCutoverProof{}) {
			task.CutoverLEO = req.CutoverProof.CutoverLEO
			task.CutoverHW = req.CutoverProof.CutoverHW
			task.DrainedLeaderNode = req.CutoverProof.DrainedLeaderNode
			task.DrainedRuntimeGeneration = req.CutoverProof.DrainedRuntimeGeneration
			task.DrainedChannelEpoch = req.CutoverProof.DrainedChannelEpoch
			task.DrainedLeaderEpoch = req.CutoverProof.DrainedLeaderEpoch
			task.DrainedFenceVersion = req.CutoverProof.DrainedFenceVersion
		}
		if req.EmbeddedDesiredLeader != 0 {
			task.EmbeddedLeaderTransfer = true
			task.EmbeddedDesiredLeader = req.EmbeddedDesiredLeader
		}
		return task, nil
	})
}

func (b *WriteBatch) stageChannelMigrationTask(hashSlot uint16, guard ChannelMigrationTaskGuard, mutate func(ChannelMigrationTask) (ChannelMigrationTask, error)) error {
	if err := b.ensure(); err != nil {
		return err
	}
	hs := HashSlot(hashSlot)
	b.batch.markSlotDirty(hs, dirtyMaskChannelMigration)
	b.batch.addOp(hs, func(ctx context.Context, st *batchCommitState, batch *engine.Batch) error {
		shard := &Shard{db: st.db, hashSlot: hs}
		taskKey, err := channelMigrationTaskRowKey(hs, guard.ChannelID, guard.ChannelType, guard.TaskID)
		if err != nil {
			return err
		}
		task, ok, err := st.loadChannelMigrationTask(ctx, hs, taskKey, guard.ChannelID, guard.ChannelType, guard.TaskID)
		if err != nil {
			return err
		}
		if !ok {
			return dberrors.ErrNotFound
		}
		if !guard.matches(task) {
			return dberrors.ErrConflict
		}
		next, err := mutate(task)
		if err != nil {
			return err
		}
		if err := shard.stageUpsertChannelMigrationTask(ctx, batch, next); err != nil {
			return err
		}
		st.setMigrationTask(taskKey, migrationTaskOverlay{task: next, exists: true})
		return nil
	})
	return nil
}

func (b *WriteBatch) SetChannelWriteFence(hashSlot uint16, req ChannelMigrationFenceRequest) error {
	if err := validateChannelMigrationFenceRequest(req); err != nil {
		return err
	}
	return b.stageChannelMigrationTaskAndMeta(hashSlot, req.Guard, req.RuntimeGuard, func(task ChannelMigrationTask, meta ChannelRuntimeMeta) (ChannelMigrationTask, ChannelRuntimeMeta, error) {
		if err := requireChannelMigrationSetFenceTransition(task, req); err != nil {
			return ChannelMigrationTask{}, ChannelRuntimeMeta{}, err
		}
		if err := requireNoForeignChannelMigrationFence(task, meta); err != nil {
			return ChannelMigrationTask{}, ChannelRuntimeMeta{}, err
		}
		nextTask := clearChannelMigrationTaskProof(task)
		nextTask.Status = req.Status
		nextTask.Phase = req.Phase
		nextTask.FenceToken = task.TaskID
		nextTask.FenceVersion = meta.WriteFenceVersion + 1
		nextTask.FenceUntilMS = req.FenceUntilMS
		nextTask.UpdatedAtMS = req.UpdatedAtMS

		nextMeta := meta
		nextMeta.WriteFenceToken = task.TaskID
		nextMeta.WriteFenceVersion = meta.WriteFenceVersion + 1
		nextMeta.WriteFenceReason = req.FenceReason
		nextMeta.WriteFenceUntilMS = req.FenceUntilMS
		return nextTask, nextMeta, nil
	})
}

func (b *WriteBatch) ResetChannelWriteFenceToPreCutover(hashSlot uint16, req ChannelMigrationResetFenceRequest) error {
	if err := validateChannelMigrationResetFenceRequest(req); err != nil {
		return err
	}
	return b.stageChannelMigrationTaskAndMeta(hashSlot, req.Guard, req.RuntimeGuard, func(task ChannelMigrationTask, meta ChannelRuntimeMeta) (ChannelMigrationTask, ChannelRuntimeMeta, error) {
		if err := requireChannelMigrationResetFenceTransition(task, req); err != nil {
			return ChannelMigrationTask{}, ChannelRuntimeMeta{}, err
		}
		if err := requireActiveChannelMigrationTaskFence(task, meta, req.RuntimeGuard.ExpectedFenceVersion); err != nil {
			return ChannelMigrationTask{}, ChannelRuntimeMeta{}, err
		}
		if err := requireMatchingFence(meta, req.RuntimeGuard.ExpectedFenceToken, req.RuntimeGuard.ExpectedFenceVersion, 0, true); err != nil {
			return ChannelMigrationTask{}, ChannelRuntimeMeta{}, err
		}
		if req.NowMS <= meta.WriteFenceUntilMS {
			return ChannelMigrationTask{}, ChannelRuntimeMeta{}, dberrors.ErrConflict
		}
		nextTask := clearChannelMigrationTaskFenceAndProof(task)
		nextTask.Status = req.Status
		nextTask.Phase = req.Phase
		nextTask.UpdatedAtMS = req.UpdatedAtMS

		nextMeta := clearChannelRuntimeMetaFence(meta)
		return nextTask, nextMeta, nil
	})
}

func (b *WriteBatch) CommitChannelLeaderTransfer(hashSlot uint16, req ChannelMigrationLeaderTransferRequest) error {
	if err := validateChannelMigrationLeaderTransferRequest(req); err != nil {
		return err
	}
	return b.stageChannelMigrationTaskAndMeta(hashSlot, req.Guard, req.RuntimeGuard, func(task ChannelMigrationTask, meta ChannelRuntimeMeta) (ChannelMigrationTask, ChannelRuntimeMeta, error) {
		if err := requireChannelMigrationLeaderTransferTransition(task, req); err != nil {
			return ChannelMigrationTask{}, ChannelRuntimeMeta{}, err
		}
		if err := requireMatchingFence(meta, req.RuntimeGuard.ExpectedFenceToken, req.RuntimeGuard.ExpectedFenceVersion, req.NowMS, false); err != nil {
			return ChannelMigrationTask{}, ChannelRuntimeMeta{}, err
		}
		if err := requireActiveChannelMigrationTaskFence(task, meta, req.RuntimeGuard.ExpectedFenceVersion); err != nil {
			return ChannelMigrationTask{}, ChannelRuntimeMeta{}, err
		}
		if err := requireChannelMigrationCutoverProof(task, meta, req.RuntimeGuard.ExpectedFenceVersion); err != nil {
			return ChannelMigrationTask{}, ChannelRuntimeMeta{}, err
		}
		if req.DesiredLeader != channelMigrationTaskDesiredLeader(task) || !containsUint64(meta.ISR, req.DesiredLeader) || req.NextLeaderEpoch <= meta.LeaderEpoch {
			return ChannelMigrationTask{}, ChannelRuntimeMeta{}, dberrors.ErrConflict
		}
		nextTask := task
		nextTask.Status = req.Status
		nextTask.Phase = req.Phase
		nextTask.UpdatedAtMS = req.UpdatedAtMS

		nextMeta := meta
		nextMeta.Leader = req.DesiredLeader
		nextMeta.LeaderEpoch = req.NextLeaderEpoch
		nextMeta.LeaseUntilMS = req.LeaseUntilMS
		return nextTask, nextMeta, nil
	})
}

func (b *WriteBatch) AddChannelLearner(hashSlot uint16, req ChannelMigrationAddLearnerRequest) error {
	if err := validateChannelMigrationAddLearnerRequest(req); err != nil {
		return err
	}
	return b.stageChannelMigrationTaskAndMeta(hashSlot, req.Guard, req.RuntimeGuard, func(task ChannelMigrationTask, meta ChannelRuntimeMeta) (ChannelMigrationTask, ChannelRuntimeMeta, error) {
		if err := requireChannelMigrationAddLearnerTransition(task, req); err != nil {
			return ChannelMigrationTask{}, ChannelRuntimeMeta{}, err
		}
		sourceInISR := containsUint64(meta.ISR, task.SourceNode)
		if req.TargetNode != task.TargetNode ||
			meta.Leader == task.SourceNode ||
			!containsUint64(meta.Replicas, task.SourceNode) ||
			(!sourceInISR && int64(len(meta.ISR)) < meta.MinISR) ||
			containsUint64(meta.Replicas, req.TargetNode) ||
			containsUint64(meta.ISR, req.TargetNode) {
			return ChannelMigrationTask{}, ChannelRuntimeMeta{}, dberrors.ErrConflict
		}
		nextTask := task
		nextTask.Status = req.Status
		nextTask.Phase = req.Phase
		nextTask.UpdatedAtMS = req.UpdatedAtMS

		nextMeta := meta
		if !containsUint64(nextMeta.Replicas, req.TargetNode) {
			nextMeta.Replicas = append(nextMeta.Replicas, req.TargetNode)
			nextMeta.ChannelEpoch++
		}
		return nextTask, nextMeta, nil
	})
}

func (b *WriteBatch) PromoteLearnerAndRemoveReplica(hashSlot uint16, req ChannelMigrationPromoteLearnerRequest) error {
	if err := validateChannelMigrationPromoteLearnerRequest(req); err != nil {
		return err
	}
	return b.stageChannelMigrationTaskAndMeta(hashSlot, req.Guard, req.RuntimeGuard, func(task ChannelMigrationTask, meta ChannelRuntimeMeta) (ChannelMigrationTask, ChannelRuntimeMeta, error) {
		if err := requireChannelMigrationPromoteLearnerTransition(task, req); err != nil {
			return ChannelMigrationTask{}, ChannelRuntimeMeta{}, err
		}
		if err := requireMatchingFence(meta, req.RuntimeGuard.ExpectedFenceToken, req.RuntimeGuard.ExpectedFenceVersion, req.NowMS, false); err != nil {
			return ChannelMigrationTask{}, ChannelRuntimeMeta{}, err
		}
		if err := requireActiveChannelMigrationTaskFence(task, meta, req.RuntimeGuard.ExpectedFenceVersion); err != nil {
			return ChannelMigrationTask{}, ChannelRuntimeMeta{}, err
		}
		if err := requireChannelMigrationCutoverProof(task, meta, req.RuntimeGuard.ExpectedFenceVersion); err != nil {
			return ChannelMigrationTask{}, ChannelRuntimeMeta{}, err
		}
		sourceInISR := containsUint64(meta.ISR, req.SourceNode)
		if req.SourceNode != task.SourceNode ||
			req.TargetNode != task.TargetNode ||
			meta.Leader == req.SourceNode ||
			!containsUint64(meta.Replicas, req.SourceNode) ||
			!containsUint64(meta.Replicas, req.TargetNode) ||
			(!sourceInISR && int64(len(meta.ISR)) < meta.MinISR) ||
			containsUint64(meta.ISR, req.TargetNode) {
			return ChannelMigrationTask{}, ChannelRuntimeMeta{}, dberrors.ErrConflict
		}
		nextTask := task
		nextTask.Status = req.Status
		nextTask.Phase = req.Phase
		nextTask.UpdatedAtMS = req.UpdatedAtMS

		nextMeta := meta
		nextMeta.Replicas = replaceUint64Member(nextMeta.Replicas, req.SourceNode, req.TargetNode)
		if sourceInISR {
			nextMeta.ISR = replaceUint64Member(nextMeta.ISR, req.SourceNode, req.TargetNode)
		} else {
			nextMeta.ISR = normalizeUint64Set(append(nextMeta.ISR, req.TargetNode))
		}
		nextMeta.ChannelEpoch++
		return nextTask, nextMeta, nil
	})
}

func (b *WriteBatch) ClearChannelWriteFence(hashSlot uint16, req ChannelMigrationClearFenceRequest) error {
	if err := validateChannelMigrationClearFenceRequest(req); err != nil {
		return err
	}
	return b.stageChannelMigrationTaskAndMeta(hashSlot, req.Guard, req.RuntimeGuard, func(task ChannelMigrationTask, meta ChannelRuntimeMeta) (ChannelMigrationTask, ChannelRuntimeMeta, error) {
		if err := requireChannelMigrationClearFenceTransition(task, req); err != nil {
			return ChannelMigrationTask{}, ChannelRuntimeMeta{}, err
		}
		if isChannelMigrationClearFenceIdempotent(task, meta, req) {
			return task, meta, nil
		}
		if err := requireActiveChannelMigrationTaskFence(task, meta, req.RuntimeGuard.ExpectedFenceVersion); err != nil {
			return ChannelMigrationTask{}, ChannelRuntimeMeta{}, err
		}
		if err := requireMatchingFence(meta, req.RuntimeGuard.ExpectedFenceToken, req.RuntimeGuard.ExpectedFenceVersion, 0, true); err != nil {
			return ChannelMigrationTask{}, ChannelRuntimeMeta{}, err
		}
		nextTask := clearChannelMigrationTaskFenceAndProof(task)
		nextTask.Status = req.Status
		nextTask.Phase = req.Phase
		nextTask.UpdatedAtMS = req.UpdatedAtMS
		nextTask.CompletedAtMS = req.CompletedAtMS
		if task.Kind == ChannelMigrationKindReplicaReplace &&
			task.EmbeddedLeaderTransfer &&
			task.Phase == ChannelMigrationPhaseVerifyNewLeader &&
			req.Status == ChannelMigrationStatusRunning &&
			req.Phase == ChannelMigrationPhaseAddLearner {
			nextTask.EmbeddedLeaderTransfer = false
			nextTask.EmbeddedDesiredLeader = 0
		}

		nextMeta := clearChannelRuntimeMetaFence(meta)
		return nextTask, nextMeta, nil
	})
}

func (b *WriteBatch) AbortChannelMigration(hashSlot uint16, req ChannelMigrationAbortRequest) error {
	if err := validateChannelMigrationAbortRequest(req); err != nil {
		return err
	}
	return b.stageChannelMigrationTaskAndMeta(hashSlot, req.Guard, req.RuntimeGuard, func(task ChannelMigrationTask, meta ChannelRuntimeMeta) (ChannelMigrationTask, ChannelRuntimeMeta, error) {
		if task.IsTerminal() {
			return ChannelMigrationTask{}, ChannelRuntimeMeta{}, dberrors.ErrConflict
		}
		if err := requireChannelMigrationAbortTransition(task); err != nil {
			return ChannelMigrationTask{}, ChannelRuntimeMeta{}, err
		}
		nextTask := clearChannelMigrationTaskFenceAndProof(task)
		nextTask.Status = req.Status
		nextTask.Phase = req.Phase
		nextTask.UpdatedAtMS = req.UpdatedAtMS
		nextTask.CompletedAtMS = req.CompletedAtMS
		nextTask.LastError = req.LastError

		nextMeta := meta
		if meta.WriteFenceToken != "" {
			if err := requireActiveChannelMigrationTaskFence(task, meta, req.RuntimeGuard.ExpectedFenceVersion); err != nil {
				return ChannelMigrationTask{}, ChannelRuntimeMeta{}, err
			}
			if err := requireMatchingFence(meta, req.RuntimeGuard.ExpectedFenceToken, req.RuntimeGuard.ExpectedFenceVersion, 0, true); err != nil {
				return ChannelMigrationTask{}, ChannelRuntimeMeta{}, err
			}
			nextMeta = clearChannelRuntimeMetaFence(nextMeta)
		} else if task.FenceToken != "" || task.FenceVersion != 0 || task.FenceUntilMS != 0 {
			return ChannelMigrationTask{}, ChannelRuntimeMeta{}, dberrors.ErrConflict
		}
		if task.Kind == ChannelMigrationKindReplicaReplace &&
			canAbortRemoveUnpromotedChannelMigrationLearner(task) &&
			containsUint64(nextMeta.Replicas, task.TargetNode) &&
			!containsUint64(nextMeta.ISR, task.TargetNode) {
			nextMeta.Replicas = removeUint64Member(nextMeta.Replicas, task.TargetNode)
			nextMeta.ChannelEpoch++
		}
		return nextTask, nextMeta, nil
	})
}

type channelMigrationTaskMetaMutator func(ChannelMigrationTask, ChannelRuntimeMeta) (ChannelMigrationTask, ChannelRuntimeMeta, error)

func (b *WriteBatch) stageChannelMigrationTaskAndMeta(hashSlot uint16, guard ChannelMigrationTaskGuard, runtimeGuard ChannelMigrationRuntimeGuard, mutate channelMigrationTaskMetaMutator) error {
	if err := b.ensure(); err != nil {
		return err
	}
	hs := HashSlot(hashSlot)
	b.batch.markSlotDirty(hs, dirtyMaskChannelMigration)
	b.batch.addOp(hs, func(ctx context.Context, st *batchCommitState, batch *engine.Batch) error {
		shard := &Shard{db: st.db, hashSlot: hs}
		taskKey, err := channelMigrationTaskRowKey(hs, guard.ChannelID, guard.ChannelType, guard.TaskID)
		if err != nil {
			return err
		}
		task, ok, err := st.loadChannelMigrationTask(ctx, hs, taskKey, guard.ChannelID, guard.ChannelType, guard.TaskID)
		if err != nil {
			return err
		}
		if !ok {
			return dberrors.ErrNotFound
		}
		metaKey := encodeChannelRuntimeMetaRowKey(hs, runtimeGuard.ChannelID, runtimeGuard.ChannelType, channelRuntimeMetaPrimaryFamilyID)
		meta, exists, err := st.loadRuntimeMeta(ctx, hs, metaKey, runtimeGuard.ChannelID, runtimeGuard.ChannelType)
		if err != nil {
			return err
		}
		if !exists {
			return dberrors.ErrNotFound
		}
		nextTask, nextMeta, err := mutate(task, meta)
		if err != nil {
			return err
		}
		nextMeta = normalizeChannelRuntimeMeta(nextMeta)
		// Migration mutations bypass the ordinary runtime-meta upsert path, so
		// advance the complete-route generation whenever the projected route,
		// authority, membership, retention, or write-fence state changes.
		var routeResult MonotonicResult
		nextMeta, routeResult = bumpRuntimeRoute(meta, nextMeta, true)
		if routeResult == MonotonicConflict {
			return dberrors.ErrConflict
		}
		if !guard.matches(task) || !runtimeGuard.matches(meta) {
			if task == nextTask && channelRuntimeMetaEqual(meta, nextMeta) {
				return nil
			}
			return dberrors.ErrConflict
		}
		if task.IsTerminal() && task != nextTask {
			return dberrors.ErrConflict
		}
		if err := validateChannelMigrationTask(nextTask); err != nil {
			return err
		}
		if err := validateChannelRuntimeMeta(nextMeta); err != nil {
			return err
		}
		if err := shard.stageUpsertChannelMigrationTask(ctx, batch, nextTask); err != nil {
			return err
		}
		value, err := channelRuntimeMetaTable.encodeValue(metaKey, nextMeta)
		if err != nil {
			return err
		}
		if err := batch.Set(metaKey, value); err != nil {
			return err
		}
		st.setMigrationTask(taskKey, migrationTaskOverlay{task: nextTask, exists: true})
		st.setRuntimeMeta(metaKey, runtimeMetaOverlay{meta: nextMeta, exists: true})
		return nil
	})
	return nil
}

func clearRuntimeFence(meta ChannelRuntimeMeta) ChannelRuntimeMeta {
	meta.WriteFenceToken = ""
	meta.WriteFenceVersion++
	meta.WriteFenceReason = 0
	meta.WriteFenceUntilMS = 0
	return meta
}

func replaceUint64(values []uint64, oldValue, newValue uint64) []uint64 {
	out := append([]uint64(nil), values...)
	for i, value := range out {
		if value == oldValue {
			out[i] = newValue
			return out
		}
	}
	return out
}

func (b *WriteBatch) DeleteTerminalChannelMigrationTasksBefore(hashSlot uint16, req ChannelMigrationTaskGCRequest) (int, error) {
	if err := b.ensure(); err != nil {
		return 0, err
	}
	if err := validateChannelMigrationTaskGCRequest(req); err != nil {
		return 0, err
	}
	hs := HashSlot(hashSlot)
	planned, err := b.db.ForHashSlot(hashSlot).shard.CountTerminalChannelMigrationTasksBefore(context.Background(), req.BeforeMS, req.Limit)
	if err != nil {
		return 0, err
	}
	b.batch.markSlotDirty(hs, dirtyMaskChannelMigration)
	b.batch.addOp(hs, func(ctx context.Context, st *batchCommitState, batch *engine.Batch) error {
		shard := &Shard{db: st.db, hashSlot: hs}
		tasks, err := shard.ListChannelMigrationTasks(ctx)
		if err != nil {
			return err
		}
		deleted := 0
		for _, task := range tasks {
			if deleted >= req.Limit {
				break
			}
			if !task.IsTerminal() || task.CompletedAtMS >= req.BeforeMS {
				continue
			}
			taskKey, err := channelMigrationTaskRowKey(hs, task.ChannelID, task.ChannelType, task.TaskID)
			if err != nil {
				return err
			}
			if err := batch.Delete(taskKey); err != nil {
				return err
			}
			if err := batch.Delete(encodeChannelMigrationTerminalIndexKey(hs, task.CompletedAtMS, task.ChannelID, task.ChannelType, task.TaskID)); err != nil {
				return err
			}
			deleted++
		}
		return nil
	})
	return planned, nil
}

func (s *ShardStore) PlanTerminalChannelMigrationTaskGC(ctx context.Context, beforeMS int64, limit int) (ChannelMigrationTaskGCPlan, error) {
	if err := s.validate(); err != nil {
		return ChannelMigrationTaskGCPlan{}, err
	}
	count, err := s.shard.CountTerminalChannelMigrationTasksBefore(ctx, beforeMS, limit)
	return ChannelMigrationTaskGCPlan{TaskCount: count, EntryCount: count}, err
}

func (s *ShardStore) DeleteTerminalChannelMigrationTasksBefore(ctx context.Context, beforeMS int64, limit int) (int, error) {
	if err := s.validate(); err != nil {
		return 0, err
	}
	wb := s.db.NewWriteBatch()
	defer wb.Close()
	deleted, err := wb.DeleteTerminalChannelMigrationTasksBefore(uint16(s.hashSlot), ChannelMigrationTaskGCRequest{BeforeMS: beforeMS, Limit: limit})
	if err != nil {
		return 0, err
	}
	if err := wb.Commit(); err != nil {
		return 0, err
	}
	return deleted, nil
}

func (s *ShardStore) CreateChannelMigrationTask(ctx context.Context, task ChannelMigrationTask) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.CreateChannelMigrationTask(ctx, task)
}

func (s *ShardStore) CreateChannelMigrationTaskWithRuntimeGuard(ctx context.Context, req ChannelMigrationTaskCreate) error {
	if err := s.validate(); err != nil {
		return err
	}
	batch := s.db.meta.NewBatch()
	if err := batch.CreateChannelMigrationTaskWithRuntimeGuard(s.hashSlot, req); err != nil {
		return err
	}
	return batch.Commit(ctx)
}

func (s *ShardStore) GetChannelMigrationTask(ctx context.Context, channelID string, channelType int64, taskID string) (ChannelMigrationTask, error) {
	if err := s.validate(); err != nil {
		return ChannelMigrationTask{}, err
	}
	task, ok, err := s.shard.GetChannelMigrationTask(ctx, channelID, channelType, taskID)
	return task, foundError(ok, err)
}

func (s *ShardStore) GetActiveChannelMigrationTask(ctx context.Context, channelID string, channelType int64) (ChannelMigrationTask, bool, error) {
	if err := s.validate(); err != nil {
		return ChannelMigrationTask{}, false, err
	}
	return s.shard.GetActiveChannelMigrationTask(ctx, channelID, channelType)
}

func (s *ShardStore) ListActiveChannelMigrationTasks(ctx context.Context, limit int) ([]ChannelMigrationTask, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	return s.shard.ListActiveChannelMigrationTasks(ctx, limit)
}

// ListActiveChannelMigrationTaskPage resumes a bounded active-index scan.
func (s *ShardStore) ListActiveChannelMigrationTaskPage(ctx context.Context, after ChannelMigrationTaskCursor, limit int) ([]ChannelMigrationTask, ChannelMigrationTaskCursor, bool, error) {
	if err := s.validate(); err != nil {
		return nil, after, false, err
	}
	return s.shard.ListActiveChannelMigrationTaskPage(ctx, after, limit)
}

func (s *ShardStore) ListChannelMigrationTasks(ctx context.Context) ([]ChannelMigrationTask, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	return s.shard.ListChannelMigrationTasks(ctx)
}

func (s *ShardStore) ClaimChannelMigrationTask(ctx context.Context, req ChannelMigrationTaskClaim) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.ClaimChannelMigrationTask(ctx, req)
}

func (s *ShardStore) AdvanceChannelMigrationTask(ctx context.Context, req ChannelMigrationTaskAdvance) error {
	if err := s.validate(); err != nil {
		return err
	}
	return s.shard.AdvanceChannelMigrationTask(ctx, req)
}

func normalizeCompatError(err error) error {
	if errors.Is(err, dberrors.ErrConflict) {
		return ErrStaleMeta
	}
	return err
}
