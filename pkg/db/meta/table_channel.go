package meta

import (
	"bytes"
	"context"
	"errors"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/schema"
)

// DirectoryProjectionState records whether a person channel has admitted and
// completed its UID-owned directory projection.
type DirectoryProjectionState uint8

const (
	// DirectoryProjectionNone means no durable projection task is admitted.
	DirectoryProjectionNone DirectoryProjectionState = iota
	// DirectoryProjectionPending means a durable task exists; it is not a
	// readiness proof for an ordinary persistent person SEND.
	DirectoryProjectionPending
	// DirectoryProjectionReady means both UID memberships exist and the task is gone.
	DirectoryProjectionReady
)

// Channel stores durable channel flags and subscriber metadata version.
type Channel struct {
	// ChannelID identifies the logical channel.
	ChannelID string
	// ChannelType separates namespaces for the same channel id.
	ChannelType int64
	// Ban marks the channel as banned for sends.
	Ban int64
	// Disband marks the channel as disbanded.
	Disband int64
	// SendBan blocks every sender into this source Channel.
	SendBan int64
	// SendBanVersion advances only when the sending restriction changes.
	SendBanVersion uint64
	// AllowStranger records whether non-subscribers may access the channel.
	AllowStranger int64
	// Large marks the channel as a large-group channel.
	Large int64
	// SubscriberMutationVersion tracks subscriber list mutation ordering.
	SubscriberMutationVersion uint64
	// SubscriberCount stores the durable number of ordinary subscriber rows.
	SubscriberCount uint64
	// DirectoryProjectionState advances from none to pending to ready for a live
	// person-channel projection. Runtime retirement withdraws readiness atomically.
	DirectoryProjectionState DirectoryProjectionState
	// DirectoryProjectionGeneration is the exact durable incarnation whose
	// pending task or completed UID projection the state describes.
	DirectoryProjectionGeneration uint64
}

// ChannelBusinessFlags contains the Manager-editable channel flags.
type ChannelBusinessFlags struct {
	// PreserveSendBan makes unrelated mutations retain the apply-time policy.
	PreserveSendBan bool
	Ban             int64
	Disband         int64
	SendBan         int64
}

// ChannelConditionalMutationResult is populated after a conditional batch commit.
type ChannelConditionalMutationResult struct {
	Applied bool
}

var channelTable = registerMetaTable(TableSpec[Channel]{
	ID:   TableIDChannel,
	Name: "channel",
	Columns: []schema.Column{
		{ID: columnIDStringKey, Name: "channel_id", Type: schema.TypeString, Required: true},
		{ID: columnIDIntKey, Name: "channel_type", Type: schema.TypeInt64, Required: true},
		{ID: columnIDValue, Name: "value", Type: schema.TypeBytes},
		{ID: columnIDUpdatedAt, Name: "updated_at", Type: schema.TypeInt64},
	},
	Families: []schema.Family{{ID: channelPrimaryFamilyID, Name: "primary", Columns: []uint16{columnIDValue, columnIDUpdatedAt}}},
	Primary: PrimarySpec[Channel]{
		IndexID:  channelPrimaryIndexID,
		FamilyID: channelPrimaryFamilyID,
		Name:     "pk_channel",
		Columns:  []uint16{columnIDStringKey, columnIDIntKey},
		Layout:   KeyLayout{KeyString, KeyInt64Ordered},
		Key: func(channel Channel) KeyParts {
			return KeyParts{String(channel.ChannelID), Int64Ordered(channel.ChannelType)}
		},
	},
	Indexes: []IndexSpec[Channel]{
		{
			ID:      channelIDIndexID,
			Name:    "idx_channel_id",
			Columns: []uint16{columnIDStringKey, columnIDIntKey},
			Layout:  KeyLayout{KeyString, KeyInt64Ordered},
			// Keep the pre-runtime durable index key as (channel_id, channel_type).
			PrimaryFromIndex: true,
			// Keep channel bytes in index values for old channel-index readers.
			StorePrimaryValue: true,
			Key: func(channel Channel) (KeyParts, bool) {
				return KeyParts{String(channel.ChannelID), Int64Ordered(channel.ChannelType)}, true
			},
		},
		{
			ID:             channelActiveIndexID,
			Name:           "idx_channel_active",
			Columns:        []uint16{columnIDUpdatedAt, columnIDStringKey},
			Layout:         KeyLayout{KeyInt64Ordered, KeyString},
			DescriptorOnly: true,
		},
	},
	Validate: validateChannel,
	EncodeValue: func(channel Channel) ([]byte, error) {
		return encodeChannelValue(channel), nil
	},
	DecodeValue: func(primary KeyParts, value []byte) (Channel, error) {
		return decodeChannelValue(primary[0].S, primary[1].I64, value)
	},
})

// ChannelTable describes the channel table schema.
var ChannelTable = channelTable.Schema()

// CreateChannel inserts a channel and rejects duplicates.
func (s *Shard) CreateChannel(ctx context.Context, channel Channel) error {
	primaryKey, err := s.writeChannel(ctx, channel, tableWriteCreate)
	if err != nil {
		return err
	}
	s.db.forgetChannel(primaryKey)
	return nil
}

// UpsertChannel stores a channel regardless of prior existence.
func (s *Shard) UpsertChannel(ctx context.Context, channel Channel) error {
	primaryKey, err := s.writeChannel(ctx, channel, tableWriteUpsert)
	if err != nil {
		return err
	}
	s.db.forgetChannel(primaryKey)
	return nil
}

// UpdateChannel updates an existing channel.
func (s *Shard) UpdateChannel(ctx context.Context, channel Channel) error {
	primaryKey, err := s.writeChannel(ctx, channel, tableWriteUpdate)
	if err != nil {
		return err
	}
	s.db.forgetChannel(primaryKey)
	return nil
}

// GetChannel returns one channel by ID and type.
func (s *Shard) GetChannel(ctx context.Context, channelID string, channelType int64) (Channel, bool, error) {
	if err := s.check(ctx); err != nil {
		return Channel{}, false, err
	}
	if err := validateKeyString(channelID); err != nil {
		return Channel{}, false, err
	}
	var keyBuf [128]byte
	primaryKey := appendChannelRowKey(keyBuf[:0], s.hashSlot, channelID, channelType, channelPrimaryFamilyID)
	if channel, ok := s.db.cachedChannel(primaryKey); ok {
		return channel, true, nil
	}
	channel, ok, err := channelTable.Get(ctx, s, KeyParts{String(channelID), Int64Ordered(channelType)})
	if err != nil || !ok {
		return Channel{}, ok, err
	}
	s.db.rememberChannel(primaryKey, channel)
	return channel, true, nil
}

// DeleteChannel removes one channel and its channel-id index entry.
func (s *Shard) DeleteChannel(ctx context.Context, channelID string, channelType int64) error {
	if err := s.check(ctx); err != nil {
		return err
	}
	batch := s.db.NewBatch()
	defer batch.Close()
	if err := batch.DeleteChannel(s.hashSlot, channelID, channelType); err != nil {
		return err
	}
	return batch.Commit(ctx)
}

// DeleteChannel stages the complete Channel-owned deletion boundary. For a
// person Channel, deleting a live incarnation also advances the runtime
// directory and append-route generations before removing its pending task.
func (b *Batch) DeleteChannel(hashSlot HashSlot, channelID string, channelType int64) error {
	if err := b.ensureOpen(); err != nil {
		return err
	}
	if err := validateKeyString(channelID); err != nil {
		return err
	}
	pk := KeyParts{String(channelID), Int64Ordered(channelType)}
	primaryKey := encodeChannelRowKey(hashSlot, channelID, channelType, channelPrimaryFamilyID)
	var directoryTaskKey []byte
	if channelType == 1 {
		var err error
		directoryTaskKey, err = personDirectoryTaskTable.primaryRowKey(hashSlot, personDirectoryTaskPrimaryKey(channelID, channelType))
		if err != nil {
			return err
		}
	}
	b.markSlotDirty(hashSlot, dirtyMaskChannel|dirtyMaskSubscriber|dirtyMaskPersonDirectoryTask)
	b.addOp(hashSlot, func(ctx context.Context, state *batchCommitState, engineBatch *engine.Batch) error {
		existing, exists, err := state.loadChannel(ctx, primaryKey, channelID, channelType)
		decodedExisting := err == nil
		if err != nil && !errors.Is(err, dberrors.ErrCorruptValue) {
			return err
		}
		// Physical deletion must remain possible for a corrupt primary. Its raw
		// presence still advances a person-directory generation, while decoded
		// secondary indexes are removed only when their source row was readable.
		if errors.Is(err, dberrors.ErrCorruptValue) {
			exists = true
		}
		if err := channelTable.stageDeletePrimaryFromIndexEntries(engineBatch, hashSlot, pk); err != nil {
			return err
		}
		if exists && decodedExisting && channelTable.hasDecodedIndexEntries() {
			if err := channelTable.stageDeleteIndexEntries(engineBatch, hashSlot, existing, pk); err != nil {
				return err
			}
		}
		if err := engineBatch.Delete(primaryKey); err != nil {
			return err
		}
		if err := deleteChannelMessageUpdates(state, engineBatch, hashSlot, channelID, channelType); err != nil {
			return err
		}
		if err := deleteChannelAgentGroupState(state, engineBatch, hashSlot, channelID, channelType); err != nil {
			return err
		}
		state.deleteChannel(primaryKey)
		if len(directoryTaskKey) != 0 {
			if err := engineBatch.Delete(directoryTaskKey); err != nil {
				return err
			}
			state.setTableRow(string(directoryTaskKey), tableRowOverlay{exists: false})
			if exists {
				runtimeKey := encodeChannelRuntimeMetaRowKey(hashSlot, channelID, channelType, channelRuntimeMetaPrimaryFamilyID)
				runtimeMeta, runtimeExists, err := state.loadRuntimeMeta(ctx, hashSlot, runtimeKey, channelID, channelType)
				if err != nil {
					return err
				}
				if runtimeExists {
					if runtimeMeta.DirectoryGeneration == ^uint64(0) || runtimeMeta.RouteGeneration == ^uint64(0) {
						return dberrors.ErrConflict
					}
					runtimeMeta.DirectoryGeneration++
					runtimeMeta.RouteGeneration++
					runtimeValue, err := channelRuntimeMetaTable.encodeValue(runtimeKey, runtimeMeta)
					if err != nil {
						return err
					}
					if err := engineBatch.Set(runtimeKey, runtimeValue); err != nil {
						return err
					}
					state.setRuntimeMeta(runtimeKey, runtimeMetaOverlay{meta: runtimeMeta, exists: true})
				}
			}
		}
		subscriberPrefix := encodeSubscriberRowPrefix(hashSlot, channelID, channelType)
		// Hide disk rows and earlier point overlays from subsequent commands.
		state.subscriberDeletes = append(state.subscriberDeletes, subscriberPrefix)
		for key := range state.subscriberRows {
			if bytes.HasPrefix([]byte(key), subscriberPrefix) {
				delete(state.subscriberRows, key)
			}
		}
		subscriberSpan := prefixSpan(subscriberPrefix)
		return engineBatch.DeleteRange(engine.Span{Start: subscriberSpan.Start, End: subscriberSpan.End})
	})
	return nil
}

// ListChannelsByChannelID returns channels with channelID ordered by type.
func (s *Shard) ListChannelsByChannelID(ctx context.Context, channelID string) ([]Channel, error) {
	if err := s.check(ctx); err != nil {
		return nil, err
	}
	if err := validateKeyString(channelID); err != nil {
		return nil, err
	}
	return channelTable.ScanIndexAll(ctx, s, channelIDIndexID, KeyParts{String(channelID)})
}

func (s *Shard) stageChannel(batch *engine.Batch, primaryKey []byte, channel Channel) error {
	return s.stageChannelWithState(batch, nil, primaryKey, channel)
}

func (s *Shard) stageChannelWithState(batch *engine.Batch, state *batchCommitState, primaryKey []byte, channel Channel) error {
	if err := validateChannel(channel); err != nil {
		return err
	}
	value := encodeChannelValue(channel)
	if err := batch.Set(primaryKey, value); err != nil {
		return err
	}
	if state != nil {
		state.idxPKScratch[0] = String(channel.ChannelID)
		state.idxPKScratch[1] = Int64Ordered(channel.ChannelType)
		idxParts := state.idxPKScratch[:2]
		idxKey, err := appendTableIndexScanPrefix(state.indexKeyScratch[:0], s.hashSlot, TableIDChannel, channelIDIndexID, idxParts)
		clear(idxParts)
		if err != nil {
			return err
		}
		state.indexKeyScratch = idxKey[:0]
		return batch.Set(idxKey, value)
	}
	pk, err := channelTable.primaryKey(channel)
	if err != nil {
		return err
	}
	return channelTable.stagePutIndexEntries(batch, s.hashSlot, channel, pk, value)
}

func (s *Shard) writeChannel(ctx context.Context, channel Channel, mode tableWriteMode) ([]byte, error) {
	if err := s.check(ctx); err != nil {
		return nil, err
	}
	if err := validateChannel(channel); err != nil {
		return nil, err
	}
	pk, err := channelTable.primaryKey(channel)
	if err != nil {
		return nil, err
	}
	unlock := s.lock()
	defer unlock()

	primaryKey, err := channelTable.primaryRowKey(s.hashSlot, pk)
	if err != nil {
		return nil, err
	}
	existingValue, exists, err := s.db.get(primaryKey)
	if err != nil {
		return nil, err
	}
	switch mode {
	case tableWriteCreate:
		if exists {
			return nil, dberrors.ErrAlreadyExists
		}
	case tableWriteUpdate:
		if !exists {
			return nil, dberrors.ErrNotFound
		}
	}
	if exists && mode != tableWriteCreate {
		existing, err := decodeChannelValue(channel.ChannelID, channel.ChannelType, existingValue)
		if err != nil && !errors.Is(err, dberrors.ErrCorruptValue) {
			return nil, err
		}
		if err == nil {
			channel.SubscriberCount = existing.SubscriberCount
			if existing.Disband != 0 {
				channel.Disband = 1
			}
			if existing.DirectoryProjectionState > channel.DirectoryProjectionState {
				channel.DirectoryProjectionState = existing.DirectoryProjectionState
			}
			if existing.DirectoryProjectionGeneration > channel.DirectoryProjectionGeneration {
				channel.DirectoryProjectionGeneration = existing.DirectoryProjectionGeneration
			}
		}
	}

	s.db.channelWitness.beginWrite(s.hashSlot)
	defer s.db.channelWitness.endWrite(s.hashSlot)
	batch := s.db.engine.NewBatch()
	defer batch.Close()
	if err := s.stageChannel(batch, primaryKey, channel); err != nil {
		return nil, err
	}
	if err := s.db.commitTrackedBatch(batch, true); err != nil {
		return nil, err
	}
	return primaryKey, nil
}

func validateChannel(channel Channel) error {
	if channel.DirectoryProjectionState > DirectoryProjectionReady {
		return dberrors.ErrInvalidArgument
	}
	if (channel.DirectoryProjectionState == DirectoryProjectionNone) != (channel.DirectoryProjectionGeneration == 0) {
		return dberrors.ErrInvalidArgument
	}
	return validateKeyString(channel.ChannelID)
}

func encodeChannelValue(channel Channel) []byte {
	value := make([]byte, 0, 80)
	value = appendValueInt64(value, channel.Ban)
	value = appendValueInt64(value, channel.Disband)
	value = appendValueInt64(value, channel.SendBan)
	value = appendValueInt64(value, channel.AllowStranger)
	value = appendValueUint64(value, channel.SubscriberMutationVersion)
	value = appendValueUint64(value, channel.SubscriberCount)
	value = appendValueInt64(value, channel.Large)
	value = appendValueInt64(value, int64(channel.DirectoryProjectionState))
	value = appendValueUint64(value, channel.DirectoryProjectionGeneration)
	return appendValueUint64(value, channel.SendBanVersion)
}

func decodeChannelValue(channelID string, channelType int64, value []byte) (Channel, error) {
	ban, rest, err := readValueInt64(value)
	if err != nil {
		return Channel{}, err
	}
	disband, rest, err := readValueInt64(rest)
	if err != nil {
		return Channel{}, err
	}
	sendBan, rest, err := readValueInt64(rest)
	if err != nil {
		return Channel{}, err
	}
	allowStranger, rest, err := readValueInt64(rest)
	if err != nil {
		return Channel{}, err
	}
	version, rest, err := readValueUint64(rest)
	if err != nil {
		return Channel{}, err
	}
	subscriberCount, rest, err := readValueUint64(rest)
	if err != nil {
		return Channel{}, err
	}
	large, rest, err := readValueInt64(rest)
	if err != nil {
		return Channel{}, err
	}
	directoryState, rest, err := readValueInt64(rest)
	if err != nil {
		return Channel{}, err
	}
	directoryGeneration, rest, err := readValueUint64(rest)
	if err != nil {
		return Channel{}, err
	}
	sendBanVersion, rest, err := readValueUint64(rest)
	if err != nil || (sendBan != 0 && sendBan != 1) || len(rest) != 0 || directoryState < int64(DirectoryProjectionNone) || directoryState > int64(DirectoryProjectionReady) ||
		(directoryState == int64(DirectoryProjectionNone)) != (directoryGeneration == 0) {
		return Channel{}, dberrors.ErrCorruptValue
	}
	return Channel{
		ChannelID:                     channelID,
		ChannelType:                   channelType,
		Ban:                           ban,
		Disband:                       disband,
		SendBan:                       sendBan,
		SendBanVersion:                sendBanVersion,
		AllowStranger:                 allowStranger,
		Large:                         large,
		SubscriberMutationVersion:     version,
		SubscriberCount:               subscriberCount,
		DirectoryProjectionState:      DirectoryProjectionState(directoryState),
		DirectoryProjectionGeneration: directoryGeneration,
	}, nil
}
