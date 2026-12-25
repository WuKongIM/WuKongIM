package meta

import (
	"bytes"
	"context"
	"encoding/binary"
	"strings"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/keycodec"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/schema"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
)

var userChannelMembershipSlicePool = readpool.NewSlicePool[UserChannelMembership](1024)

const (
	channelTypeThread int64 = 13

	userChannelMembershipColumnUID                uint16 = 1
	userChannelMembershipColumnChannelID          uint16 = 2
	userChannelMembershipColumnChannelType        uint16 = 3
	userChannelMembershipColumnJoinSeq            uint16 = 4
	userChannelMembershipColumnReadSeq            uint16 = 5
	userChannelMembershipColumnDeletedSeq         uint16 = 6
	userChannelMembershipColumnActivatedAt        uint16 = 7
	userChannelMembershipColumnTombstone          uint16 = 8
	userChannelMembershipColumnTombstoneAt        uint16 = 9
	userChannelMembershipColumnSourceVer          uint16 = 10
	userChannelMembershipColumnUpdatedAt          uint16 = 11
	userChannelMembershipColumnConversationHidden uint16 = 12
)

// UserChannelMembership stores one UID-owned channel membership row.
type UserChannelMembership struct {
	// UID identifies the user that owns this membership row.
	UID string
	// ChannelID identifies the joined channel.
	ChannelID string
	// ChannelType identifies the channel namespace.
	ChannelType int64
	// JoinSeq is the first channel sequence visible to this membership.
	JoinSeq uint64
	// ReadSeq is a monotonic badge baseline, not a message-read receipt.
	ReadSeq uint64
	// DeletedToSeq hides ordinary messages through this sequence.
	DeletedToSeq uint64
	// ConversationHiddenThroughSeq suppresses only the conversation list until
	// a newer ordinary message exists. Internal recovery barriers do not reveal
	// the list. This field never limits pulls
	// or changes read/delete floors. Explicit activation may reveal the list.
	ConversationHiddenThroughSeq uint64
	// ActivatedAt prioritizes directory synchronization after explicit user activity.
	ActivatedAt int64
	// Tombstone records that the user left or was removed from the channel.
	Tombstone bool
	// TombstoneAt records when the membership was removed.
	TombstoneAt int64
	// SourceVersion fences stale cross-Slot subscriber mutations.
	SourceVersion uint64
	// UpdatedAt records the latest membership mutation timestamp.
	UpdatedAt int64
}

// UserChannelMembershipCursor identifies the last emitted user membership row.
type UserChannelMembershipCursor struct {
	// ActivatedAt is the activation timestamp from the last scanned index row.
	ActivatedAt int64
	// ChannelID is the last emitted channel ID.
	ChannelID string
	// ChannelType is the last emitted channel type.
	ChannelType int64
}

var userChannelMembershipTable = registerMetaTable(TableSpec[UserChannelMembership]{
	ID:   TableIDUserChannelMembership,
	Name: "user_channel_membership",
	Columns: []schema.Column{
		{ID: userChannelMembershipColumnUID, Name: "uid", Type: schema.TypeString, Required: true},
		{ID: userChannelMembershipColumnChannelID, Name: "channel_id", Type: schema.TypeString, Required: true},
		{ID: userChannelMembershipColumnChannelType, Name: "channel_type", Type: schema.TypeInt64, Required: true},
		{ID: userChannelMembershipColumnJoinSeq, Name: "join_seq", Type: schema.TypeUint64},
		{ID: userChannelMembershipColumnReadSeq, Name: "read_seq", Type: schema.TypeUint64},
		{ID: userChannelMembershipColumnDeletedSeq, Name: "deleted_to_seq", Type: schema.TypeUint64},
		{ID: userChannelMembershipColumnActivatedAt, Name: "activated_at", Type: schema.TypeInt64},
		{ID: userChannelMembershipColumnTombstone, Name: "tombstone", Type: schema.TypeBool},
		{ID: userChannelMembershipColumnTombstoneAt, Name: "tombstone_at", Type: schema.TypeInt64},
		{ID: userChannelMembershipColumnSourceVer, Name: "source_version", Type: schema.TypeUint64},
		{ID: userChannelMembershipColumnUpdatedAt, Name: "updated_at", Type: schema.TypeInt64},
		{ID: userChannelMembershipColumnConversationHidden, Name: "conversation_hidden_through_seq", Type: schema.TypeUint64},
	},
	Families: []schema.Family{{ID: userChannelMembershipPrimaryFamilyID, Name: "primary", Columns: []uint16{
		userChannelMembershipColumnJoinSeq,
		userChannelMembershipColumnReadSeq,
		userChannelMembershipColumnDeletedSeq,
		userChannelMembershipColumnActivatedAt,
		userChannelMembershipColumnTombstone,
		userChannelMembershipColumnTombstoneAt,
		userChannelMembershipColumnSourceVer,
		userChannelMembershipColumnUpdatedAt,
		userChannelMembershipColumnConversationHidden,
	}}},
	Primary: PrimarySpec[UserChannelMembership]{
		IndexID:  userChannelMembershipPrimaryIndexID,
		FamilyID: userChannelMembershipPrimaryFamilyID,
		Name:     "pk_user_channel_membership",
		Columns:  []uint16{userChannelMembershipColumnUID, userChannelMembershipColumnChannelID, userChannelMembershipColumnChannelType},
		Layout:   KeyLayout{KeyString, KeyString, KeyInt64Ordered},
		Key: func(membership UserChannelMembership) KeyParts {
			return userChannelMembershipPrimaryKey(membership.UID, membership.ChannelID, membership.ChannelType)
		},
	},
	Indexes: []IndexSpec[UserChannelMembership]{
		{
			ID:      userChannelMembershipActivationIndexID,
			Name:    "idx_user_channel_membership_activation",
			Columns: []uint16{userChannelMembershipColumnUID, userChannelMembershipColumnActivatedAt, userChannelMembershipColumnChannelID, userChannelMembershipColumnChannelType},
			Layout:  KeyLayout{KeyString, KeyInt64Desc, KeyString, KeyInt64Ordered},
			Key: func(membership UserChannelMembership) (KeyParts, bool) {
				return userChannelMembershipActivationKey(membership), true
			},
			PrimaryKeyFromIndexParts: userChannelMembershipPrimaryFromActivationIndex,
			CorruptIndexKeyIsError:   true,
		},
	},
	Validate: validateUserChannelMembership,
	EncodeValue: func(membership UserChannelMembership) ([]byte, error) {
		return encodeUserChannelMembershipValue(membership), nil
	},
	DecodeValue: func(primary KeyParts, value []byte) (UserChannelMembership, error) {
		return decodeUserChannelMembershipValue(primary[0].S, primary[1].S, primary[2].I64, value)
	},
})

// UserChannelMembershipTable describes the UID-owned channel membership table schema.
var UserChannelMembershipTable = userChannelMembershipTable.Schema()

// GetUserChannelMembership returns one UID-owned channel membership row.
func (s *Shard) GetUserChannelMembership(ctx context.Context, uid, channelID string, channelType int64) (UserChannelMembership, bool, error) {
	if err := s.check(ctx); err != nil {
		return UserChannelMembership{}, false, err
	}
	if err := validateUserChannelMembershipIdentity(uid, channelID, channelType); err != nil {
		return UserChannelMembership{}, false, err
	}
	var keyBuf [256]byte
	key := appendRowPrefix(keyBuf[:0], s.hashSlot, TableIDUserChannelMembership)
	key = keycodec.AppendString(key, uid)
	key = keycodec.AppendString(key, channelID)
	key = keycodec.AppendInt64Ordered(key, channelType)
	key = keycodec.AppendUint16(key, userChannelMembershipPrimaryFamilyID)

	var (
		row   UserChannelMembership
		found bool
		err   error
	)
	decode := func(value []byte) error {
		var decErr error
		row, decErr = decodeUserChannelMembershipValue(uid, channelID, channelType, value)
		return decErr
	}
	if s.readSnapshot != nil {
		found, err = s.readSnapshot.View(key, decode)
	} else {
		found, err = s.db.engine.View(key, decode)
	}
	if err != nil || !found {
		return UserChannelMembership{}, false, err
	}
	return row, true, nil
}

// GetUserChannelMemberships reads exact UID-owned channel membership rows under
// one snapshot and reusable key buffer, deduplicating repeated input keys while
// preserving input discovery order for found rows.
func (s *Shard) GetUserChannelMemberships(ctx context.Context, uid string, keys []ChannelKey) ([]UserChannelMembership, error) {
	if err := s.check(ctx); err != nil {
		return nil, err
	}
	if err := validateUID(uid); err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return []UserChannelMembership{}, nil
	}
	for _, key := range keys {
		if key.ChannelType == channelTypeThread {
			return nil, dberrors.ErrInvalidArgument
		}
		if err := validateChannelKey(key); err != nil {
			return nil, err
		}
	}

	snap := s.readSnapshot
	if snap == nil {
		var err error
		snap, err = s.db.engine.NewSnapshot()
		if err != nil {
			return nil, err
		}
		defer snap.Close()
	}

	var lowerBuf [256]byte
	lower := appendRowPrefix(lowerBuf[:0], s.hashSlot, TableIDUserChannelMembership)
	lower = keycodec.AppendString(lower, uid)
	prefixLen := len(lower)

	// Single-key lookup keeps Pebble point-get bloom filter benefits without opening an iterator.
	if len(keys) == 1 {
		key := keys[0]
		fullKey := keycodec.AppendString(lower, key.ChannelID)
		fullKey = keycodec.AppendInt64Ordered(fullKey, key.ChannelType)
		fullKey = keycodec.AppendUint16(fullKey, userChannelMembershipPrimaryFamilyID)
		var row UserChannelMembership
		found, err := snap.View(fullKey, func(value []byte) error {
			var decErr error
			row, decErr = decodeUserChannelMembershipValue(uid, key.ChannelID, key.ChannelType, value)
			return decErr
		})
		if err != nil {
			return nil, err
		}
		if !found {
			return []UserChannelMembership{}, nil
		}
		return []UserChannelMembership{row}, nil
	}

	// All requested memberships share the exact (hashSlot, table, uid) key range.
	// Opening one prefix-bounded iterator amortizes Pebble memtable/range-del
	// iterator construction across the whole batch instead of per-key Snapshot.Get.
	var upperBuf [256]byte
	upper := appendPrefixEnd(upperBuf[:0], lower)
	rowIter, err := snap.NewBorrowedIter(lower, upper)
	if err != nil {
		return nil, err
	}
	closed := false
	defer func() {
		if !closed {
			_ = rowIter.Close()
		}
	}()

	var rowKeyBuf [256]byte
	rowKey := append(rowKeyBuf[:0], lower...)

	rows := userChannelMembershipSlicePool.MakeCap(readpool.FromContext(ctx), len(keys))
	var (
		seenTable [512]uint16
		seenMap   map[ChannelKey]struct{}
	)
	useStackSeen := len(keys) > 8 && len(keys) <= 256
	if len(keys) > 256 {
		seenMap = make(map[ChannelKey]struct{}, len(keys))
	}
	for i, key := range keys {
		if err := contextErr(ctx); err != nil {
			return nil, err
		}
		if useStackSeen {
			h := hashMembershipChannelKey(key) & uint64(len(seenTable)-1)
			dup := false
			for {
				slot := seenTable[h]
				if slot == 0 {
					seenTable[h] = uint16(i + 1)
					break
				}
				if keys[slot-1] == key {
					dup = true
					break
				}
				h = (h + 1) & uint64(len(seenTable)-1)
			}
			if dup {
				continue
			}
		} else if seenMap != nil {
			if _, dup := seenMap[key]; dup {
				continue
			}
			seenMap[key] = struct{}{}
		} else {
			dup := false
			for prev := 0; prev < i; prev++ {
				if keys[prev] == key {
					dup = true
					break
				}
			}
			if dup {
				continue
			}
		}
		fullKey := rowKey[:prefixLen]
		fullKey = keycodec.AppendString(fullKey, key.ChannelID)
		fullKey = keycodec.AppendInt64Ordered(fullKey, key.ChannelType)
		fullKey = keycodec.AppendUint16(fullKey, userChannelMembershipPrimaryFamilyID)
		if !rowIter.SeekGE(fullKey) {
			if err := rowIter.Error(); err != nil {
				return nil, err
			}
			continue
		}
		if !bytes.Equal(rowIter.KeyView(), fullKey) {
			continue
		}
		value, err := rowIter.ValueView()
		if err != nil {
			return nil, err
		}
		row, err := decodeUserChannelMembershipValue(uid, key.ChannelID, key.ChannelType, value)
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	closed = true
	if err := rowIter.Close(); err != nil {
		return nil, err
	}
	return rows, nil
}

func hashMembershipChannelKey(key ChannelKey) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64) ^ uint64(key.ChannelType)
	h *= prime64
	for i := 0; i < len(key.ChannelID); i++ {
		h ^= uint64(key.ChannelID[i])
		h *= prime64
	}
	return h
}

// UpsertUserChannelMembership stores one membership with monotonic join metadata.
func (s *Shard) UpsertUserChannelMembership(ctx context.Context, membership UserChannelMembership) error {
	if err := s.check(ctx); err != nil {
		return err
	}
	if err := validateUserChannelMembership(membership); err != nil {
		return err
	}
	unlock := s.lock()
	defer unlock()

	primaryKey, err := userChannelMembershipRowKey(s.hashSlot, membership.UID, membership.ChannelID, membership.ChannelType)
	if err != nil {
		return err
	}
	existing, exists, err := userChannelMembershipTable.getByPrimaryKey(s.db, s.hashSlot, userChannelMembershipPrimaryKey(membership.UID, membership.ChannelID, membership.ChannelType))
	if err != nil {
		return err
	}
	next := resolveUserChannelMembership(existing, exists, membership)
	batch := s.db.engine.NewBatch()
	defer batch.Close()
	if existing == next && exists {
		return nil
	}
	if err := stageUserChannelMembership(batch, s.hashSlot, primaryKey, existing, exists, next); err != nil {
		return err
	}
	return s.db.commitTrackedBatch(batch, true)
}

// EnsureUserChannelMembership creates one membership when absent and advances
// only its source-generation fence when a newer directory incarnation arrives.
// Structural and user-owned state, including tombstones, is never overwritten.
func (s *Shard) EnsureUserChannelMembership(ctx context.Context, membership UserChannelMembership) error {
	if err := s.check(ctx); err != nil {
		return err
	}
	if err := validateUserChannelMembership(membership); err != nil {
		return err
	}
	unlock := s.lock()
	defer unlock()

	primaryKey, err := userChannelMembershipRowKey(s.hashSlot, membership.UID, membership.ChannelID, membership.ChannelType)
	if err != nil {
		return err
	}
	existing, exists, err := userChannelMembershipTable.getByPrimaryKey(s.db, s.hashSlot, userChannelMembershipPrimaryKey(membership.UID, membership.ChannelID, membership.ChannelType))
	if err != nil {
		return err
	}
	next := resolveEnsuredUserChannelMembership(existing, exists, membership)
	if exists && next == existing {
		return nil
	}
	batch := s.db.engine.NewBatch()
	defer batch.Close()
	if err := stageUserChannelMembership(batch, s.hashSlot, primaryKey, existing, exists, next); err != nil {
		return err
	}
	return s.db.commitTrackedBatch(batch, true)
}

// SetUserChannelMembershipActivatedAt changes directory priority for a live
// membership. A tombstone ignores personal-state commands.
func (s *Shard) SetUserChannelMembershipActivatedAt(ctx context.Context, uid string, key ChannelKey, activatedAt, updatedAt int64) error {
	if activatedAt < 0 || updatedAt < 0 {
		return dberrors.ErrInvalidArgument
	}
	return s.mutateUserChannelMembership(ctx, uid, key, func(row *UserChannelMembership) {
		if activatedAt > row.ActivatedAt {
			row.ActivatedAt = activatedAt
			if updatedAt > row.UpdatedAt {
				row.UpdatedAt = updatedAt
			}
		}
	})
}

// AdvanceUserChannelMembershipReadSeq monotonically advances the badge floor.
func (s *Shard) AdvanceUserChannelMembershipReadSeq(ctx context.Context, uid string, key ChannelKey, readSeq uint64, updatedAt int64) error {
	if updatedAt < 0 {
		return dberrors.ErrInvalidArgument
	}
	return s.mutateUserChannelMembership(ctx, uid, key, func(row *UserChannelMembership) {
		if readSeq > row.ReadSeq {
			row.ReadSeq = readSeq
			if updatedAt > row.UpdatedAt {
				row.UpdatedAt = updatedAt
			}
		}
	})
}

// HideUserChannelMembership advances the local visibility floor and clears
// directory activation without removing channel membership.
func (s *Shard) HideUserChannelMembership(ctx context.Context, uid string, key ChannelKey, deletedToSeq uint64, updatedAt int64) error {
	if updatedAt < 0 {
		return dberrors.ErrInvalidArgument
	}
	return s.mutateUserChannelMembership(ctx, uid, key, func(row *UserChannelMembership) {
		changed := false
		if deletedToSeq > row.DeletedToSeq {
			row.DeletedToSeq = deletedToSeq
			changed = true
		}
		if row.ActivatedAt != 0 {
			row.ActivatedAt = 0
			changed = true
		}
		if changed && updatedAt > row.UpdatedAt {
			row.UpdatedAt = updatedAt
		}
	})
}

func (s *Shard) mutateUserChannelMembership(ctx context.Context, uid string, key ChannelKey, mutate func(*UserChannelMembership)) error {
	if err := s.check(ctx); err != nil {
		return err
	}
	if err := validateUserChannelMembershipIdentity(uid, key.ChannelID, key.ChannelType); err != nil {
		return err
	}
	unlock := s.lock()
	defer unlock()
	pk := userChannelMembershipPrimaryKey(uid, key.ChannelID, key.ChannelType)
	primaryKey, err := userChannelMembershipTable.primaryRowKey(s.hashSlot, pk)
	if err != nil {
		return err
	}
	existing, exists, err := userChannelMembershipTable.getByPrimaryKey(s.db, s.hashSlot, pk)
	if err != nil {
		return err
	}
	if !exists {
		return dberrors.ErrNotFound
	}
	if existing.Tombstone {
		return nil
	}
	next := existing
	mutate(&next)
	if next == existing {
		return nil
	}
	batch := s.db.engine.NewBatch()
	defer batch.Close()
	if err := stageUserChannelMembership(batch, s.hashSlot, primaryKey, existing, true, next); err != nil {
		return err
	}
	return s.db.commitTrackedBatch(batch, true)
}

// DeleteUserChannelMembership removes one UID-owned channel membership row.
func (s *Shard) DeleteUserChannelMembership(ctx context.Context, uid string, key ChannelKey) error {
	if err := validateUserChannelMembershipIdentity(uid, key.ChannelID, key.ChannelType); err != nil {
		return err
	}
	return userChannelMembershipTable.Delete(ctx, s, userChannelMembershipPrimaryKey(uid, key.ChannelID, key.ChannelType))
}

// ListUserChannelMembershipPage returns UID memberships in activation-priority order.
func (s *Shard) ListUserChannelMembershipPage(ctx context.Context, uid string, cursor UserChannelMembershipCursor, limit int) ([]UserChannelMembership, UserChannelMembershipCursor, bool, error) {
	if err := s.check(ctx); err != nil {
		return nil, UserChannelMembershipCursor{}, false, err
	}
	if err := validateUID(uid); err != nil {
		return nil, UserChannelMembershipCursor{}, false, err
	}
	if err := validateUserChannelMembershipCursor(cursor); err != nil {
		return nil, UserChannelMembershipCursor{}, false, err
	}
	if err := validatePageLimit(limit); err != nil {
		return nil, UserChannelMembershipCursor{}, false, err
	}

	// Build scan bounds on stack buffers to avoid KeyParts and prefix slice churn.
	var baseBuf [metaIndexPrefixLen]byte
	basePrefix := appendIndexPrefix(baseBuf[:0], s.hashSlot, TableIDUserChannelMembership, userChannelMembershipActivationIndexID)

	var scanPrefixBuf [128]byte
	scanPrefix := append(scanPrefixBuf[:0], basePrefix...)
	scanPrefix = keycodec.AppendString(scanPrefix, uid)
	span := keycodec.NewPrefixSpan(scanPrefix)
	if cursor != (UserChannelMembershipCursor{}) {
		var afterBuf [256]byte
		afterKey := append(afterBuf[:0], scanPrefix...)
		afterKey = keycodec.AppendInt64Desc(afterKey, cursor.ActivatedAt)
		afterKey = keycodec.AppendString(afterKey, cursor.ChannelID)
		afterKey = keycodec.AppendInt64Ordered(afterKey, cursor.ChannelType)
		span.Start = keycodec.PrefixEnd(afterKey)
	}

	snap := s.readSnapshot
	if snap == nil {
		var snapErr error
		snap, snapErr = s.db.engine.NewSnapshot()
		if snapErr != nil {
			return nil, UserChannelMembershipCursor{}, false, snapErr
		}
		defer snap.Close()
	}

	iter, err := snap.NewIter(engine.Span{Start: span.Start, End: span.End}, engine.IterOptions{})
	if err != nil {
		return nil, UserChannelMembershipCursor{}, false, err
	}
	defer iter.Close()

	// Pre-build constant primary-key prefix: rowPrefix + KeyString(uid).
	var rowKeyStack [256]byte
	rowKeyPrefix := appendRowPrefix(rowKeyStack[:0], s.hashSlot, TableIDUserChannelMembership)
	rowKeyPrefix = keycodec.AppendString(rowKeyPrefix, uid)
	rowKeyPrefixLen := len(rowKeyPrefix)
	rowKeyBuf := rowKeyPrefix

	var (
		rowIter     *engine.Iter
		idBuilder   strings.Builder
		idLensStack [128]uint16
		idLens      []uint16
	)
	defer func() {
		if rowIter != nil {
			_ = rowIter.Close()
		}
	}()
	idLens = idLensStack[:0]

	lease := readpool.FromContext(ctx)
	initCap := limit
	if lease != nil {
		if initCap > 256 {
			initCap = 256
		}
	} else if initCap > 200 {
		initCap = 200
	}
	rows := userChannelMembershipSlicePool.MakeCap(lease, initCap)
	done := true
	for ok := iter.First(); ok; ok = iter.Next() {
		if err := contextErr(ctx); err != nil {
			return nil, UserChannelMembershipCursor{}, false, err
		}
		rawKey := iter.KeyView()
		if !bytes.HasPrefix(rawKey, basePrefix) {
			continue
		}
		rest := rawKey[len(basePrefix):]
		rawUID, rest, ok := readRawKeyString(rest)
		if !ok || len(rest) < 8 {
			return nil, UserChannelMembershipCursor{}, false, dberrors.ErrCorruptValue
		}
		idxActivatedAt := int64((^binary.BigEndian.Uint64(rest[:8])) ^ (uint64(1) << 63))
		rest = rest[8:]
		rawChannelID, rest, ok := readRawKeyString(rest)
		if !ok || len(rest) != 8 {
			return nil, UserChannelMembershipCursor{}, false, dberrors.ErrCorruptValue
		}
		rawChannelType := rest[:8]
		idxChannelType := int64(binary.BigEndian.Uint64(rawChannelType) ^ (uint64(1) << 63))
		if len(rawUID) == 0 || len(rawUID) > maxKeyStringLen || len(rawChannelID) == 0 || len(rawChannelID) > maxKeyStringLen {
			return nil, UserChannelMembershipCursor{}, false, dberrors.ErrCorruptValue
		}
		if string(rawUID) != uid {
			continue
		}

		// Assemble primary key into reusable scratch buffer without heap allocations.
		rowKeyBuf = rowKeyBuf[:rowKeyPrefixLen]
		rowKeyBuf = binary.BigEndian.AppendUint16(rowKeyBuf, uint16(len(rawChannelID)))
		rowKeyBuf = append(rowKeyBuf, rawChannelID...)
		rowKeyBuf = append(rowKeyBuf, rawChannelType...)
		rowKeyBuf = binary.BigEndian.AppendUint16(rowKeyBuf, userChannelMembershipPrimaryFamilyID)

		if rowIter == nil {
			rowIter, err = snap.NewIter(engine.Span{
				Start: rowKeyBuf[:rowKeyPrefixLen],
				End:   keycodec.PrefixEnd(rowKeyBuf[:rowKeyPrefixLen]),
			}, engine.IterOptions{})
			if err != nil {
				return nil, UserChannelMembershipCursor{}, false, err
			}
		}
		if !rowIter.SeekGE(rowKeyBuf) {
			if err := rowIter.Error(); err != nil {
				return nil, UserChannelMembershipCursor{}, false, err
			}
			continue
		}
		if !bytes.Equal(rowIter.KeyView(), rowKeyBuf) {
			continue
		}
		value, err := rowIter.ValueView()
		if err != nil {
			return nil, UserChannelMembershipCursor{}, false, err
		}
		row, err := decodeUserChannelMembershipValue(uid, "", idxChannelType, value)
		if err != nil {
			return nil, UserChannelMembershipCursor{}, false, err
		}
		if row.ActivatedAt != idxActivatedAt || row.ChannelType != idxChannelType {
			continue
		}
		if len(rows) == limit {
			done = false
			break
		}
		if len(rows) == 0 {
			growCap := limit
			if growCap > 200 {
				growCap = 64
			}
			idBuilder.Grow(growCap * 32)
		}
		idBuilder.Write(rawChannelID)
		idLens = append(idLens, uint16(len(rawChannelID)))
		rows = append(rows, row)
	}
	if err := iter.Error(); err != nil {
		return nil, UserChannelMembershipCursor{}, false, err
	}
	if len(rows) > 0 {
		idPool := idBuilder.String()
		pos := 0
		for i, n := range idLens {
			end := pos + int(n)
			rows[i].ChannelID = idPool[pos:end]
			pos = end
		}
	}
	nextCursor := cursor
	if len(rows) > 0 {
		last := rows[len(rows)-1]
		nextCursor = UserChannelMembershipCursor{
			ActivatedAt: last.ActivatedAt,
			ChannelID:   last.ChannelID,
			ChannelType: last.ChannelType,
		}
	}
	return rows, nextCursor, done, nil
}

func readRawKeyString(src []byte) ([]byte, []byte, bool) {
	if len(src) < 2 {
		return nil, nil, false
	}
	n := int(binary.BigEndian.Uint16(src[:2]))
	src = src[2:]
	if len(src) < n {
		return nil, nil, false
	}
	return src[:n], src[n:], true
}

func (b *Batch) UpsertUserChannelMembership(hashSlot HashSlot, membership UserChannelMembership) error {
	if err := b.ensureOpen(); err != nil {
		return err
	}
	if err := validateUserChannelMembership(membership); err != nil {
		return err
	}
	pk := userChannelMembershipPrimaryKey(membership.UID, membership.ChannelID, membership.ChannelType)
	primaryKey, err := userChannelMembershipTable.primaryRowKey(hashSlot, pk)
	if err != nil {
		return err
	}
	b.addOp(hashSlot, func(ctx context.Context, state *batchCommitState, batch *engine.Batch) error {
		existing, exists, err := userChannelMembershipTable.loadBatchRow(state, hashSlot, pk, primaryKey)
		if err != nil {
			return err
		}
		next := resolveUserChannelMembership(existing, exists, membership)
		if existing == next && exists {
			return nil
		}
		value, err := stageUserChannelMembershipWithPK(batch, hashSlot, pk, primaryKey, existing, exists, next)
		if err != nil {
			return err
		}
		state.setTableRow(string(primaryKey), tableRowOverlay{value: value, exists: true})
		return nil
	})
	return nil
}

// EnsureUserChannelMembership stages a create-or-fence-advance projection.
// A newer directory incarnation replaces all source-derived sequence floors
// while preserving activation and tombstone state owned by the user-facing
// directory. Exact replacement prevents a delayed older projector from
// poisoning a delete/recreate incarnation with its prior tail.
func (b *Batch) EnsureUserChannelMembership(hashSlot HashSlot, membership UserChannelMembership) error {
	if err := b.ensureOpen(); err != nil {
		return err
	}
	if err := validateUserChannelMembership(membership); err != nil {
		return err
	}
	b.registerHashSlot(hashSlot)
	st := b.ensureStaging()
	if st.ensureMembershipOps == nil && b.pooledBufs != nil {
		st.ensureMembershipOps = b.pooledBufs.inlineEnsureMemberships[:0]
	}
	argIdx := len(st.ensureMembershipOps)
	st.ensureMembershipOps = append(st.ensureMembershipOps, batchEnsureMembershipOp{
		hashSlot:   hashSlot,
		membership: membership,
	})
	b.appendOp(metaBatchOp{
		hashSlot: hashSlot,
		kind:     metaBatchOpEnsureUserChannelMembership,
		argIdx:   argIdx,
	})
	b.lastTableRowReadOp1 = int32(len(b.ops))
	return nil
}

func applyEnsureUserChannelMembershipOp(state *batchCommitState, batch *engine.Batch, op *batchEnsureMembershipOp) error {
	hashSlot := op.hashSlot
	membership := op.membership
	state.pkScratch[0] = String(membership.UID)
	state.pkScratch[1] = String(membership.ChannelID)
	state.pkScratch[2] = Int64Ordered(membership.ChannelType)
	pk := state.pkScratch[:3]
	defer clear(pk)
	primaryKey, err := appendTablePrimaryRowKey(state.keyScratch1[:0], hashSlot, userChannelMembershipTable.spec.ID, pk, userChannelMembershipTable.spec.Primary.FamilyID, userChannelMembershipTable.spec.Primary.OmitFamilySuffix)
	if err != nil {
		return err
	}
	state.keyScratch1 = primaryKey
	existing, exists, err := userChannelMembershipTable.loadBatchRow(state, hashSlot, pk, primaryKey)
	if err != nil {
		return err
	}
	next := resolveEnsuredUserChannelMembership(existing, exists, membership)
	if exists && next == existing {
		return nil
	}
	value, err := stageUserChannelMembershipWithState(batch, state, hashSlot, pk, primaryKey, existing, exists, next)
	if err != nil {
		return err
	}
	state.setTableRow(string(primaryKey), tableRowOverlay{value: value, exists: true})
	return nil
}

func resolveEnsuredUserChannelMembership(existing UserChannelMembership, exists bool, incoming UserChannelMembership) UserChannelMembership {
	if !exists {
		return incoming
	}
	if incoming.SourceVersion <= existing.SourceVersion {
		return existing
	}
	existing.JoinSeq = incoming.JoinSeq
	// A new subscriber generation replaces an imported list-only marker.
	existing.ConversationHiddenThroughSeq = incoming.ConversationHiddenThroughSeq
	if existing.SourceVersion == 0 {
		// An unfenced row may contain user-owned floors established before the
		// first source projection; importing generation one must not regress it.
		if incoming.ReadSeq > existing.ReadSeq {
			existing.ReadSeq = incoming.ReadSeq
		}
		if incoming.DeletedToSeq > existing.DeletedToSeq {
			existing.DeletedToSeq = incoming.DeletedToSeq
		}
	} else {
		// A later source generation is a true delete/recreate boundary.
		existing.ReadSeq = incoming.ReadSeq
		existing.DeletedToSeq = incoming.DeletedToSeq
	}
	existing.SourceVersion = incoming.SourceVersion
	if incoming.UpdatedAt > existing.UpdatedAt {
		existing.UpdatedAt = incoming.UpdatedAt
	}
	return existing
}

// AdvanceUserChannelMembershipReadSeq stages one monotonic badge-floor update.
func (b *Batch) AdvanceUserChannelMembershipReadSeq(hashSlot HashSlot, uid string, key ChannelKey, readSeq uint64, updatedAt int64) error {
	if updatedAt < 0 {
		return dberrors.ErrInvalidArgument
	}
	return b.mutateUserChannelMembership(hashSlot, uid, key, func(row *UserChannelMembership) {
		if readSeq > row.ReadSeq {
			row.ReadSeq = readSeq
			if updatedAt > row.UpdatedAt {
				row.UpdatedAt = updatedAt
			}
		}
	})
}

// ActivateUserChannelMembership stages one monotonic directory-priority update.
func (b *Batch) ActivateUserChannelMembership(hashSlot HashSlot, uid string, key ChannelKey, activatedAt, updatedAt int64) error {
	if activatedAt <= 0 || updatedAt < 0 {
		return dberrors.ErrInvalidArgument
	}
	return b.mutateUserChannelMembership(hashSlot, uid, key, func(row *UserChannelMembership) {
		if activatedAt > row.ActivatedAt {
			row.ActivatedAt = activatedAt
			if updatedAt > row.UpdatedAt {
				row.UpdatedAt = updatedAt
			}
		}
	})
}

// HideUserChannelMembership stages a monotonic visibility floor and clears
// activation without deleting channel membership.
func (b *Batch) HideUserChannelMembership(hashSlot HashSlot, uid string, key ChannelKey, deletedToSeq uint64, updatedAt int64) error {
	if updatedAt < 0 {
		return dberrors.ErrInvalidArgument
	}
	return b.mutateUserChannelMembership(hashSlot, uid, key, func(row *UserChannelMembership) {
		changed := false
		if deletedToSeq > row.DeletedToSeq {
			row.DeletedToSeq = deletedToSeq
			changed = true
		}
		if row.ActivatedAt != 0 {
			row.ActivatedAt = 0
			changed = true
		}
		if changed && updatedAt > row.UpdatedAt {
			row.UpdatedAt = updatedAt
		}
	})
}

func (b *Batch) mutateUserChannelMembership(hashSlot HashSlot, uid string, key ChannelKey, mutate func(*UserChannelMembership)) error {
	if err := b.ensureOpen(); err != nil {
		return err
	}
	if err := validateUserChannelMembershipIdentity(uid, key.ChannelID, key.ChannelType); err != nil {
		return err
	}
	pk := userChannelMembershipPrimaryKey(uid, key.ChannelID, key.ChannelType)
	primaryKey, err := userChannelMembershipTable.primaryRowKey(hashSlot, pk)
	if err != nil {
		return err
	}
	b.addOp(hashSlot, func(_ context.Context, state *batchCommitState, batch *engine.Batch) error {
		existing, exists, err := userChannelMembershipTable.loadBatchRow(state, hashSlot, pk, primaryKey)
		if err != nil {
			return err
		}
		if !exists {
			return dberrors.ErrNotFound
		}
		if existing.Tombstone {
			return nil
		}
		next := existing
		mutate(&next)
		if next == existing {
			return nil
		}
		value, err := stageUserChannelMembershipWithPK(batch, hashSlot, pk, primaryKey, existing, true, next)
		if err != nil {
			return err
		}
		state.setTableRow(string(primaryKey), tableRowOverlay{value: value, exists: true})
		return nil
	})
	return nil
}

func (b *Batch) DeleteUserChannelMembership(hashSlot HashSlot, uid string, key ChannelKey) error {
	if err := b.ensureOpen(); err != nil {
		return err
	}
	if err := validateUserChannelMembershipIdentity(uid, key.ChannelID, key.ChannelType); err != nil {
		return err
	}
	return userChannelMembershipTable.StageDelete(b, hashSlot, userChannelMembershipPrimaryKey(uid, key.ChannelID, key.ChannelType))
}

func stageUserChannelMembership(batch *engine.Batch, hashSlot HashSlot, primaryKey []byte, existing UserChannelMembership, exists bool, membership UserChannelMembership) error {
	pk := userChannelMembershipPrimaryKey(membership.UID, membership.ChannelID, membership.ChannelType)
	_, err := stageUserChannelMembershipWithPK(batch, hashSlot, pk, primaryKey, existing, exists, membership)
	return err
}

func stageUserChannelMembershipWithState(batch *engine.Batch, state *batchCommitState, hashSlot HashSlot, pk KeyParts, primaryKey []byte, existing UserChannelMembership, exists bool, membership UserChannelMembership) ([]byte, error) {
	if state == nil {
		return stageUserChannelMembershipWithPK(batch, hashSlot, pk, primaryKey, existing, exists, membership)
	}
	if exists && existing.ActivatedAt != membership.ActivatedAt {
		state.idxPKScratch[0] = String(existing.UID)
		state.idxPKScratch[1] = Int64Desc(existing.ActivatedAt)
		state.idxPKScratch[2] = String(existing.ChannelID)
		state.idxPKScratch[3] = Int64Ordered(existing.ChannelType)
		oldParts := state.idxPKScratch[:4]
		oldKey, err := appendTableIndexScanPrefix(state.indexKeyScratch[:0], hashSlot, TableIDUserChannelMembership, userChannelMembershipActivationIndexID, oldParts)
		clear(oldParts)
		if err != nil {
			return nil, err
		}
		state.indexKeyScratch = oldKey[:0]
		if err := batch.Delete(oldKey); err != nil {
			return nil, err
		}
	}
	value := encodeUserChannelMembershipValue(membership)
	if err := batch.Set(primaryKey, value); err != nil {
		return nil, err
	}
	state.idxPKScratch[0] = String(membership.UID)
	state.idxPKScratch[1] = Int64Desc(membership.ActivatedAt)
	state.idxPKScratch[2] = String(membership.ChannelID)
	state.idxPKScratch[3] = Int64Ordered(membership.ChannelType)
	newParts := state.idxPKScratch[:4]
	newKey, err := appendTableIndexScanPrefix(state.indexKeyScratch[:0], hashSlot, TableIDUserChannelMembership, userChannelMembershipActivationIndexID, newParts)
	clear(newParts)
	if err != nil {
		return nil, err
	}
	state.indexKeyScratch = newKey[:0]
	if err := batch.Set(newKey, nil); err != nil {
		return nil, err
	}
	return value, nil
}

func stageUserChannelMembershipWithPK(batch *engine.Batch, hashSlot HashSlot, pk KeyParts, primaryKey []byte, existing UserChannelMembership, exists bool, membership UserChannelMembership) ([]byte, error) {
	if exists {
		if err := userChannelMembershipTable.stageDeleteIndexEntries(batch, hashSlot, existing, pk); err != nil {
			return nil, err
		}
	}
	value := encodeUserChannelMembershipValue(membership)
	if err := batch.Set(primaryKey, value); err != nil {
		return nil, err
	}
	if err := userChannelMembershipTable.stagePutIndexEntries(batch, hashSlot, membership, pk, value); err != nil {
		return nil, err
	}
	return value, nil
}

func resolveUserChannelMembership(existing UserChannelMembership, exists bool, next UserChannelMembership) UserChannelMembership {
	if !exists {
		return next
	}
	if next.SourceVersion < existing.SourceVersion {
		return existing
	}
	if next.SourceVersion == existing.SourceVersion {
		if !existing.Tombstone && next.Tombstone {
			return existing
		}
		if existing.Tombstone && !next.Tombstone {
			existing.Tombstone = false
			existing.TombstoneAt = 0
			if next.UpdatedAt > existing.UpdatedAt {
				existing.UpdatedAt = next.UpdatedAt
			}
		}
		return existing
	}
	if next.Tombstone {
		existing.Tombstone = true
		existing.TombstoneAt = next.TombstoneAt
		existing.SourceVersion = next.SourceVersion
		if next.UpdatedAt > existing.UpdatedAt {
			existing.UpdatedAt = next.UpdatedAt
		}
		return existing
	}
	if existing.Tombstone {
		return next
	}
	existing.SourceVersion = next.SourceVersion
	if next.UpdatedAt > existing.UpdatedAt {
		existing.UpdatedAt = next.UpdatedAt
	}
	return existing
}

func userChannelMembershipActivationKey(membership UserChannelMembership) KeyParts {
	return KeyParts{String(membership.UID), Int64Desc(membership.ActivatedAt), String(membership.ChannelID), Int64Ordered(membership.ChannelType)}
}

func userChannelMembershipPrimaryFromActivationIndex(parts KeyParts) (KeyParts, bool) {
	if len(parts) != 4 {
		return nil, false
	}
	return KeyParts{parts[0], parts[2], parts[3]}, true
}

func userChannelMembershipPrimaryKey(uid, channelID string, channelType int64) KeyParts {
	return KeyParts{String(uid), String(channelID), Int64Ordered(channelType)}
}

func userChannelMembershipRowKey(hashSlot HashSlot, uid, channelID string, channelType int64) ([]byte, error) {
	return userChannelMembershipTable.primaryRowKey(hashSlot, userChannelMembershipPrimaryKey(uid, channelID, channelType))
}

func validateUserChannelMembership(membership UserChannelMembership) error {
	return validateUserChannelMembershipIdentity(membership.UID, membership.ChannelID, membership.ChannelType)
}

func validateUserChannelMembershipIdentity(uid, channelID string, channelType int64) error {
	if err := validateUID(uid); err != nil {
		return err
	}
	if channelType == channelTypeThread {
		return dberrors.ErrInvalidArgument
	}
	return validateChannelKey(ChannelKey{ChannelID: channelID, ChannelType: channelType})
}

func validateUserChannelMembershipCursor(cursor UserChannelMembershipCursor) error {
	if cursor == (UserChannelMembershipCursor{}) {
		return nil
	}
	if cursor.ChannelID == "" {
		return dberrors.ErrInvalidArgument
	}
	if cursor.ActivatedAt < 0 {
		return dberrors.ErrInvalidArgument
	}
	return validateChannelKey(ChannelKey{ChannelID: cursor.ChannelID, ChannelType: cursor.ChannelType})
}

func encodeUserChannelMembershipValue(membership UserChannelMembership) []byte {
	size := 57
	if membership.ConversationHiddenThroughSeq != 0 {
		size = 65
	}
	value := make([]byte, 0, size)
	value = appendValueUint64(value, membership.JoinSeq)
	value = appendValueUint64(value, membership.ReadSeq)
	value = appendValueUint64(value, membership.DeletedToSeq)
	value = appendValueInt64(value, membership.ActivatedAt)
	if membership.Tombstone {
		value = append(value, 1)
	} else {
		value = append(value, 0)
	}
	value = appendValueInt64(value, membership.TombstoneAt)
	value = appendValueUint64(value, membership.SourceVersion)
	value = appendValueInt64(value, membership.UpdatedAt)
	// Preserve legacy bytes when no imported visibility marker is present.
	if membership.ConversationHiddenThroughSeq != 0 {
		value = appendValueUint64(value, membership.ConversationHiddenThroughSeq)
	}
	return value
}

func decodeUserChannelMembershipValue(uid, channelID string, channelType int64, value []byte) (UserChannelMembership, error) {
	joinSeq, rest, err := readValueUint64(value)
	if err != nil {
		return UserChannelMembership{}, err
	}
	readSeq, rest, err := readValueUint64(rest)
	if err != nil {
		return UserChannelMembership{}, err
	}
	deletedToSeq, rest, err := readValueUint64(rest)
	if err != nil {
		return UserChannelMembership{}, err
	}
	activatedAt, rest, err := readValueInt64(rest)
	if err != nil || len(rest) < 1 || rest[0] > 1 {
		return UserChannelMembership{}, dberrors.ErrCorruptValue
	}
	tombstone := rest[0] == 1
	rest = rest[1:]
	tombstoneAt, rest, err := readValueInt64(rest)
	if err != nil {
		return UserChannelMembership{}, err
	}
	sourceVersion, rest, err := readValueUint64(rest)
	if err != nil {
		return UserChannelMembership{}, err
	}
	updatedAt, rest, err := readValueInt64(rest)
	if err != nil {
		return UserChannelMembership{}, err
	}
	var conversationHiddenThroughSeq uint64
	if len(rest) == 8 {
		conversationHiddenThroughSeq, rest, err = readValueUint64(rest)
		if err != nil {
			return UserChannelMembership{}, err
		}
	}
	if len(rest) != 0 {
		return UserChannelMembership{}, dberrors.ErrCorruptValue
	}
	return UserChannelMembership{
		UID:                          uid,
		ChannelID:                    channelID,
		ChannelType:                  channelType,
		JoinSeq:                      joinSeq,
		ReadSeq:                      readSeq,
		DeletedToSeq:                 deletedToSeq,
		ConversationHiddenThroughSeq: conversationHiddenThroughSeq,
		ActivatedAt:                  activatedAt,
		Tombstone:                    tombstone,
		TombstoneAt:                  tombstoneAt,
		SourceVersion:                sourceVersion,
		UpdatedAt:                    updatedAt,
	}, nil
}
