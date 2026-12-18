package meta

import (
	"encoding/binary"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/keycodec"
)

// Span identifies a half-open key range.
type Span struct {
	// Start is the inclusive lower bound.
	Start []byte
	// End is the exclusive upper bound.
	End []byte
}

func readKeyInt64Ordered(src []byte) (int64, []byte, error) {
	if len(src) < 8 {
		return 0, nil, dberrors.ErrCorruptValue
	}
	ordered := binary.BigEndian.Uint64(src[:8])
	return int64(ordered ^ (uint64(1) << 63)), src[8:], nil
}

func validateUID(uid string) error {
	return validateKeyString(uid)
}

func validateChannelKey(key ChannelKey) error {
	return validateKeyString(key.ChannelID)
}

func validatePageLimit(limit int) error {
	if limit <= 0 {
		return dberrors.ErrInvalidArgument
	}
	return nil
}

const (
	metaHashSlotSpacePrefixLen = 5
	metaRowPrefixLen           = 9
	metaIndexPrefixLen         = 11
	metaSystemPrefixLen        = 11
)

func hashSlotPartitionID(hashSlot HashSlot) []byte {
	return keycodec.AppendUint16(nil, uint16(hashSlot))
}

func appendHashSlotSpacePrefix(dst []byte, hashSlot HashSlot, space keycodec.Space) []byte {
	return append(dst,
		byte(keycodec.DomainMeta),
		byte(keycodec.PartitionHashSlot),
		byte(hashSlot>>8),
		byte(hashSlot),
		byte(space),
	)
}

func appendRowPrefix(dst []byte, hashSlot HashSlot, tableID uint32) []byte {
	return append(dst,
		byte(keycodec.DomainMeta),
		byte(keycodec.PartitionHashSlot),
		byte(hashSlot>>8),
		byte(hashSlot),
		byte(keycodec.SpaceRow),
		byte(tableID>>24),
		byte(tableID>>16),
		byte(tableID>>8),
		byte(tableID),
	)
}

func appendIndexPrefix(dst []byte, hashSlot HashSlot, tableID uint32, indexID uint16) []byte {
	return append(dst,
		byte(keycodec.DomainMeta),
		byte(keycodec.PartitionHashSlot),
		byte(hashSlot>>8),
		byte(hashSlot),
		byte(keycodec.SpaceIndex),
		byte(tableID>>24),
		byte(tableID>>16),
		byte(tableID>>8),
		byte(tableID),
		byte(indexID>>8),
		byte(indexID),
	)
}

func appendSystemPrefix(dst []byte, hashSlot HashSlot, systemID uint16) []byte {
	return append(dst,
		byte(keycodec.DomainMeta),
		byte(keycodec.PartitionHashSlot),
		byte(hashSlot>>8),
		byte(hashSlot),
		byte(keycodec.SpaceSystem),
		0, 0, 0, 0,
		byte(systemID>>8),
		byte(systemID),
	)
}

func encodeHashSlotSpacePrefix(hashSlot HashSlot, space keycodec.Space) []byte {
	dst := make([]byte, 0, metaHashSlotSpacePrefixLen)
	return appendHashSlotSpacePrefix(dst, hashSlot, space)
}

func encodeRowPrefix(hashSlot HashSlot, tableID uint32) []byte {
	dst := make([]byte, 0, metaRowPrefixLen)
	return appendRowPrefix(dst, hashSlot, tableID)
}

func encodeIndexPrefix(hashSlot HashSlot, tableID uint32, indexID uint16) []byte {
	dst := make([]byte, 0, metaIndexPrefixLen)
	return appendIndexPrefix(dst, hashSlot, tableID, indexID)
}

func encodeSystemPrefix(hashSlot HashSlot, systemID uint16) []byte {
	dst := make([]byte, 0, metaSystemPrefixLen)
	return appendSystemPrefix(dst, hashSlot, systemID)
}

func appendSlotAppliedIndexKey(dst []byte, slotID uint64) []byte {
	dst = append(dst,
		byte(keycodec.DomainMeta),
		byte(keycodec.PartitionGlobal),
		byte(keycodec.SpaceSystem),
		0, 0, 0, 0,
		byte(systemIDSlotApplied>>8),
		byte(systemIDSlotApplied),
	)
	return keycodec.AppendUint64(dst, slotID)
}

func encodeSlotAppliedIndexKey(slotID uint64) []byte {
	return appendSlotAppliedIndexKey(make([]byte, 0, 17), slotID)
}

func appendSlotRestorePendingKey(dst []byte, slotID uint64) []byte {
	dst = append(dst,
		byte(keycodec.DomainMeta),
		byte(keycodec.PartitionGlobal),
		byte(keycodec.SpaceSystem),
		0, 0, 0, 0,
		byte(systemIDSlotRestorePending>>8),
		byte(systemIDSlotRestorePending),
	)
	return keycodec.AppendUint64(dst, slotID)
}

func appendSubscriberSequenceKey(dst []byte, slot HashSlot) []byte {
	return append(dst,
		byte(keycodec.DomainMeta),
		byte(keycodec.PartitionHashSlot),
		byte(slot>>8),
		byte(slot),
		byte(keycodec.SpaceSystem),
		byte(TableIDSubscriber>>24),
		byte(TableIDSubscriber>>16),
		byte(TableIDSubscriber>>8),
		byte(TableIDSubscriber),
		0, 1,
	)
}

func appendUserRowKey(dst []byte, hashSlot HashSlot, uid string, familyID uint16) []byte {
	dst = appendRowPrefix(dst, hashSlot, TableIDUser)
	dst = keycodec.AppendString(dst, uid)
	return keycodec.AppendUint16(dst, familyID)
}

func encodeUserRowKey(hashSlot HashSlot, uid string, familyID uint16) []byte {
	key := make([]byte, 0, metaRowPrefixLen+2+len(uid)+2)
	return appendUserRowKey(key, hashSlot, uid, familyID)
}

func appendChannelRowKey(dst []byte, hashSlot HashSlot, channelID string, channelType int64, familyID uint16) []byte {
	dst = appendRowPrefix(dst, hashSlot, TableIDChannel)
	dst = keycodec.AppendString(dst, channelID)
	dst = keycodec.AppendInt64Ordered(dst, channelType)
	return keycodec.AppendUint16(dst, familyID)
}

func encodeChannelRowKey(hashSlot HashSlot, channelID string, channelType int64, familyID uint16) []byte {
	key := make([]byte, 0, metaRowPrefixLen+2+len(channelID)+8+2)
	return appendChannelRowKey(key, hashSlot, channelID, channelType, familyID)
}

func encodeChannelRuntimeMetaRowPrefix(hashSlot HashSlot) []byte {
	return encodeRowPrefix(hashSlot, TableIDChannelRuntimeMeta)
}

func appendChannelRuntimeMetaRowKey(dst []byte, hashSlot HashSlot, channelID string, channelType int64, familyID uint16) []byte {
	dst = appendRowPrefix(dst, hashSlot, TableIDChannelRuntimeMeta)
	dst = keycodec.AppendString(dst, channelID)
	dst = keycodec.AppendInt64Ordered(dst, channelType)
	return keycodec.AppendUint16(dst, familyID)
}

func encodeChannelRuntimeMetaRowKey(hashSlot HashSlot, channelID string, channelType int64, familyID uint16) []byte {
	key := make([]byte, 0, metaRowPrefixLen+2+len(channelID)+8+2)
	return appendChannelRuntimeMetaRowKey(key, hashSlot, channelID, channelType, familyID)
}

func appendSubscriberRowPrefix(dst []byte, hashSlot HashSlot, channelID string, channelType int64) []byte {
	dst = appendRowPrefix(dst, hashSlot, TableIDSubscriber)
	dst = keycodec.AppendString(dst, channelID)
	return keycodec.AppendInt64Ordered(dst, channelType)
}

func encodeSubscriberRowPrefix(hashSlot HashSlot, channelID string, channelType int64) []byte {
	key := make([]byte, 0, metaRowPrefixLen+2+len(channelID)+8)
	return appendSubscriberRowPrefix(key, hashSlot, channelID, channelType)
}

func appendSubscriberRowKey(dst []byte, hashSlot HashSlot, channelID string, channelType int64, uid string, familyID uint16) []byte {
	dst = appendSubscriberRowPrefix(dst, hashSlot, channelID, channelType)
	dst = keycodec.AppendString(dst, uid)
	return keycodec.AppendUint16(dst, familyID)
}

func encodeSubscriberRowKey(hashSlot HashSlot, channelID string, channelType int64, uid string, familyID uint16) []byte {
	key := make([]byte, 0, metaRowPrefixLen+2+len(channelID)+8+2+len(uid)+2)
	return appendSubscriberRowKey(key, hashSlot, channelID, channelType, uid, familyID)
}

// appendPrefixEnd appends the exclusive upper bound for prefix into dst, matching
// keycodec.PrefixEnd without allocating when dst has sufficient capacity.
func appendPrefixEnd(dst, prefix []byte) []byte {
	for i := len(prefix) - 1; i >= 0; i-- {
		if prefix[i] < 0xff {
			dst = append(dst, prefix[:i+1]...)
			dst[len(dst)-1]++
			return dst
		}
	}
	return nil
}

func encodePluginBindingRowPrefix(hashSlot HashSlot, uid string) []byte {
	key := encodeRowPrefix(hashSlot, TableIDPluginBinding)
	return keycodec.AppendString(key, uid)
}

func encodePluginBindingRowKey(hashSlot HashSlot, uid, pluginNo string, familyID uint16) []byte {
	key := encodePluginBindingRowPrefix(hashSlot, uid)
	key = keycodec.AppendString(key, pluginNo)
	return keycodec.AppendUint16(key, familyID)
}

func encodePluginBindingPluginIndexPrefix(hashSlot HashSlot, pluginNo string) []byte {
	key := encodeIndexPrefix(hashSlot, TableIDPluginBinding, pluginBindingPluginIndexID)
	return keycodec.AppendString(key, pluginNo)
}

func encodePluginBindingPluginIndexKey(hashSlot HashSlot, pluginNo string, uid string) []byte {
	key := encodePluginBindingPluginIndexPrefix(hashSlot, pluginNo)
	return keycodec.AppendString(key, uid)
}

func encodeHashSlotMigrationRowPrefix(hashSlot HashSlot) []byte {
	return encodeRowPrefix(hashSlot, TableIDHashSlotMigration)
}

func encodeHashSlotMigrationStateKey(hashSlot HashSlot) []byte {
	key := encodeHashSlotMigrationRowPrefix(hashSlot)
	return append(key, hashSlotMigrationRecordState)
}

func encodeAppliedHashSlotDeltaPrefix(hashSlot HashSlot) []byte {
	key := encodeHashSlotMigrationRowPrefix(hashSlot)
	return append(key, hashSlotMigrationRecordAppliedDelta)
}

func encodeAppliedHashSlotDeltaKey(delta AppliedHashSlotDelta) []byte {
	key := encodeAppliedHashSlotDeltaPrefix(delta.HashSlot)
	key = keycodec.AppendUint64(key, delta.SourceSlot)
	return keycodec.AppendUint64(key, delta.SourceIndex)
}

func encodeHashSlotMigrationOutboxHashSlotPrefix(hashSlot HashSlot) []byte {
	key := encodeHashSlotMigrationRowPrefix(hashSlot)
	return append(key, hashSlotMigrationRecordOutbox)
}

func encodeHashSlotMigrationOutboxPrefix(hashSlot HashSlot, sourceSlot uint64, targetSlot uint64) []byte {
	key := encodeHashSlotMigrationOutboxHashSlotPrefix(hashSlot)
	key = keycodec.AppendUint64(key, sourceSlot)
	return keycodec.AppendUint64(key, targetSlot)
}

func encodeHashSlotMigrationOutboxKey(hashSlot HashSlot, sourceSlot uint64, targetSlot uint64, sourceIndex uint64) []byte {
	key := encodeHashSlotMigrationOutboxPrefix(hashSlot, sourceSlot, targetSlot)
	return keycodec.AppendUint64(key, sourceIndex)
}

func encodeChannelMigrationRowPrefix(hashSlot HashSlot) []byte {
	return encodeRowPrefix(hashSlot, TableIDChannelMigration)
}

func encodeChannelMigrationTaskRowKey(hashSlot HashSlot, channelID string, channelType int64, taskID string, familyID uint16) []byte {
	key := encodeChannelMigrationRowPrefix(hashSlot)
	key = keycodec.AppendString(key, channelID)
	key = keycodec.AppendInt64Ordered(key, int64(channelType))
	key = keycodec.AppendString(key, taskID)
	return keycodec.AppendUint16(key, familyID)
}

func appendChannelMigrationActiveIndexPrefix(dst []byte, hashSlot HashSlot) []byte {
	return appendIndexPrefix(dst, hashSlot, TableIDChannelMigration, channelMigrationActiveIndexID)
}

func appendChannelMigrationActiveIndexKey(dst []byte, hashSlot HashSlot, channelID string, channelType int64) []byte {
	dst = appendChannelMigrationActiveIndexPrefix(dst, hashSlot)
	dst = keycodec.AppendString(dst, channelID)
	return keycodec.AppendInt64Ordered(dst, int64(channelType))
}

func encodeChannelMigrationActiveIndexKey(hashSlot HashSlot, channelID string, channelType int64) []byte {
	key := encodeChannelMigrationActiveIndexPrefix(hashSlot)
	key = keycodec.AppendString(key, channelID)
	return keycodec.AppendInt64Ordered(key, int64(channelType))
}

func encodeChannelMigrationActiveIndexPrefix(hashSlot HashSlot) []byte {
	return encodeIndexPrefix(hashSlot, TableIDChannelMigration, channelMigrationActiveIndexID)
}

func encodeChannelMigrationTerminalIndexPrefix(hashSlot HashSlot) []byte {
	return encodeIndexPrefix(hashSlot, TableIDChannelMigration, channelMigrationTerminalIndexID)
}

func encodeChannelMigrationTerminalIndexKey(hashSlot HashSlot, completedAtMS int64, channelID string, channelType int64, taskID string) []byte {
	key := encodeChannelMigrationTerminalIndexPrefix(hashSlot)
	key = keycodec.AppendInt64Ordered(key, completedAtMS)
	key = keycodec.AppendString(key, channelID)
	key = keycodec.AppendInt64Ordered(key, int64(channelType))
	return keycodec.AppendString(key, taskID)
}

func encodeChannelIDIndexPrefix(hashSlot HashSlot, channelID string) []byte {
	key := encodeIndexPrefix(hashSlot, TableIDChannel, channelIDIndexID)
	return keycodec.AppendString(key, channelID)
}

func encodeChannelIDIndexKey(hashSlot HashSlot, channelID string, channelType int64) []byte {
	key := encodeChannelIDIndexPrefix(hashSlot, channelID)
	return keycodec.AppendInt64Ordered(key, channelType)
}

func encodeActiveIndexKey(hashSlot HashSlot, tableID uint32, indexID uint16, activeAt int64, parts ...string) []byte {
	key := encodeIndexPrefix(hashSlot, tableID, indexID)
	key = keycodec.AppendInt64Desc(key, activeAt)
	for _, part := range parts {
		key = keycodec.AppendString(key, part)
	}
	return key
}

func encodeHashSlotSystemKey(hashSlot HashSlot, systemID uint16) []byte {
	return encodeSystemPrefix(hashSlot, systemID)
}

func hashSlotRowSpan(hashSlot HashSlot) Span {
	return prefixSpan(encodeHashSlotSpacePrefix(hashSlot, keycodec.SpaceRow))
}

func hashSlotIndexSpan(hashSlot HashSlot) Span {
	return prefixSpan(encodeHashSlotSpacePrefix(hashSlot, keycodec.SpaceIndex))
}

func hashSlotSystemSpan(hashSlot HashSlot) Span {
	return prefixSpan(encodeHashSlotSpacePrefix(hashSlot, keycodec.SpaceSystem))
}

func prefixSpan(prefix []byte) Span {
	span := keycodec.NewPrefixSpan(prefix)
	return Span{Start: span.Start, End: span.End}
}
