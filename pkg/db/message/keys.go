package message

import (
	"bytes"
	"encoding/binary"
	"sync"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/keycodec"
)

const keyScratchBufSize = 256

var keyScratchPool = sync.Pool{
	New: func() any {
		return new([keyScratchBufSize]byte)
	},
}

func borrowKeyScratch() *[keyScratchBufSize]byte {
	return keyScratchPool.Get().(*[keyScratchBufSize]byte)
}

func releaseKeyScratch(buf *[keyScratchBufSize]byte) {
	if buf != nil {
		keyScratchPool.Put(buf)
	}
}

func channelPartitionID(key ChannelKey) []byte {
	return keycodec.AppendString(nil, string(key))
}

// newMessageKey reserves the complete key once while preserving the shared
// domain/partition encoding. The returned bytes belong exclusively to the caller.
func newMessageKey(channelKey ChannelKey, suffixBytes int) []byte {
	if len(channelKey) > int(^uint16(0)) {
		// Preserve the shared codec's rejection before allocating key storage.
		return keycodec.AppendString(nil, string(channelKey))
	}
	key := make([]byte, 0, 4+len(channelKey)+suffixBytes)
	key = append(key, byte(keycodec.DomainMessage), byte(keycodec.PartitionChannel))
	return keycodec.AppendString(key, string(channelKey))
}

// messageTableKey reserves the selected table suffix without temporary builder
// buffers or partition copies. Callers append only the reserved key parts.
func messageTableKey(channelKey ChannelKey, space keycodec.Space, suffixBytes int) []byte {
	key := newMessageKey(channelKey, 5+suffixBytes)
	key = append(key, byte(space))
	return keycodec.AppendUint32(key, TableIDMessage)
}

func encodeMessageChannelPartitionPrefix(channelKey ChannelKey) []byte {
	return newMessageKey(channelKey, 0)
}

func encodeMessageRowPrefix(channelKey ChannelKey) []byte {
	return messageTableKey(channelKey, keycodec.SpaceRow, 0)
}

func appendMessageKey(dst []byte, channelKey ChannelKey) []byte {
	if len(channelKey) > int(^uint16(0)) {
		return keycodec.AppendString(nil, string(channelKey))
	}
	dst = append(dst, byte(keycodec.DomainMessage), byte(keycodec.PartitionChannel))
	return keycodec.AppendString(dst, string(channelKey))
}

func appendMessageTableKey(dst []byte, channelKey ChannelKey, space keycodec.Space) []byte {
	dst = appendMessageKey(dst, channelKey)
	dst = append(dst, byte(space))
	return keycodec.AppendUint32(dst, TableIDMessage)
}

func appendMessageRowKey(dst []byte, channelKey ChannelKey, seq uint64, familyID uint16) []byte {
	dst = appendMessageTableKey(dst, channelKey, keycodec.SpaceRow)
	dst = keycodec.AppendUint64(dst, seq)
	return keycodec.AppendUint16(dst, familyID)
}

func appendMessageSystemKey(dst []byte, channelKey ChannelKey, systemID uint16) []byte {
	dst = appendMessageTableKey(dst, channelKey, keycodec.SpaceSystem)
	return keycodec.AppendUint16(dst, systemID)
}

func appendMessageSenderSeqIndexPrefix(dst []byte, channelKey ChannelKey, fromUID string) []byte {
	dst = appendMessageTableKey(dst, channelKey, keycodec.SpaceIndex)
	dst = keycodec.AppendUint16(dst, messageIndexIDFromUIDMessageSeq)
	return keycodec.AppendString(dst, fromUID)
}

func encodeMessageRowKey(channelKey ChannelKey, seq uint64, familyID uint16) []byte {
	key := messageTableKey(channelKey, keycodec.SpaceRow, 10)
	key = keycodec.AppendUint64(key, seq)
	return keycodec.AppendUint16(key, familyID)
}

func decodeMessageRowKey(channelKey ChannelKey, key []byte) (seq uint64, familyID uint16, ok bool) {
	var prefixBuf [128]byte
	prefix := appendMessageTableKey(prefixBuf[:0], channelKey, keycodec.SpaceRow)
	return decodeMessageRowKeyWithPrefix(prefix, key)
}

func decodeMessageRowKeyWithPrefix(prefix []byte, key []byte) (seq uint64, familyID uint16, ok bool) {
	if !bytes.HasPrefix(key, prefix) {
		return 0, 0, false
	}
	rest := key[len(prefix):]
	if len(rest) != 10 {
		return 0, 0, false
	}
	return binary.BigEndian.Uint64(rest[:8]), binary.BigEndian.Uint16(rest[8:]), true
}

// appendPrefixEnd appends the exclusive upper bound for prefix into dst without
// allocating when dst has sufficient capacity, matching keycodec.PrefixEnd.
func appendPrefixEnd(dst []byte, prefix []byte) []byte {
	for i := len(prefix) - 1; i >= 0; i-- {
		if prefix[i] < 0xff {
			dst = append(dst, prefix[:i+1]...)
			dst[len(dst)-1]++
			return dst
		}
	}
	return nil
}

func encodeMessageIndexPrefix(channelKey ChannelKey, indexID uint16) []byte {
	key := messageTableKey(channelKey, keycodec.SpaceIndex, 2)
	return keycodec.AppendUint16(key, indexID)
}

func encodeMessageIDIndexKey(channelKey ChannelKey, messageID uint64) []byte {
	key := encodeMessageIndexPrefix(channelKey, messageIndexIDMessageID)
	return keycodec.AppendUint64(key, messageID)
}

func encodeMessageClientMsgNoIndexPrefix(channelKey ChannelKey, clientMsgNo string) []byte {
	key := encodeMessageIndexPrefix(channelKey, messageIndexIDClientMsgNo)
	return keycodec.AppendString(key, clientMsgNo)
}

func encodeMessageClientMsgNoIndexKey(channelKey ChannelKey, clientMsgNo string, seq uint64) []byte {
	key := encodeMessageClientMsgNoIndexPrefix(channelKey, clientMsgNo)
	return keycodec.AppendUint64(key, seq)
}

func decodeMessageClientMsgNoIndexSeq(channelKey ChannelKey, clientMsgNo string, key []byte) (uint64, bool) {
	prefix := encodeMessageClientMsgNoIndexPrefix(channelKey, clientMsgNo)
	if !bytes.HasPrefix(key, prefix) {
		return 0, false
	}
	rest := key[len(prefix):]
	if len(rest) != 8 {
		return 0, false
	}
	return binary.BigEndian.Uint64(rest), true
}

func encodeMessageIdempotencyIndexKey(channelKey ChannelKey, fromUID string, clientMsgNo string) []byte {
	key := encodeMessageClientLookupIndexPrefix(channelKey, clientMsgNo)
	return keycodec.AppendString(key, fromUID)
}

func encodeMessageWillIdempotencyIndexKey(channelKey ChannelKey, fromUID, serverKey string) []byte {
	key := encodeMessageIndexPrefix(channelKey, messageIndexIDServerWill)
	key = keycodec.AppendString(key, serverKey)
	return keycodec.AppendString(key, fromUID)
}

func encodeMessageClientLookupIndexPrefix(channelKey ChannelKey, clientMsgNo string) []byte {
	key := encodeMessageIndexPrefix(channelKey, messageIndexIDFromUIDClientMsgNo)
	return keycodec.AppendString(key, clientMsgNo)
}

func encodeMessageSenderSeqIndexPrefix(channelKey ChannelKey, fromUID string) []byte {
	key := encodeMessageIndexPrefix(channelKey, messageIndexIDFromUIDMessageSeq)
	return keycodec.AppendString(key, fromUID)
}

func encodeMessageSenderSeqIndexKey(channelKey ChannelKey, fromUID string, seq uint64) []byte {
	return keycodec.AppendUint64(encodeMessageSenderSeqIndexPrefix(channelKey, fromUID), seq)
}

func decodeMessageSenderSeqIndexSeq(channelKey ChannelKey, fromUID string, key []byte) (uint64, bool) {
	prefix := encodeMessageSenderSeqIndexPrefix(channelKey, fromUID)
	if !bytes.HasPrefix(key, prefix) || len(key) != len(prefix)+8 {
		return 0, false
	}
	return binary.BigEndian.Uint64(key[len(prefix):]), true
}

var globalMessageIDIndexPrefixBytes = func() []byte {
	var builder keycodec.Builder
	return builder.Reset().
		Domain(keycodec.DomainMessage).
		Partition(keycodec.PartitionGlobal, nil).
		Index(TableIDMessage, messageIndexIDGlobalMessageID).
		Key()
}()

func encodeGlobalMessageIDIndexPrefix() []byte {
	return append([]byte(nil), globalMessageIDIndexPrefixBytes...)
}

func encodeGlobalMessageIDIndexKey(messageID uint64) []byte {
	key := make([]byte, len(globalMessageIDIndexPrefixBytes)+8)
	copy(key, globalMessageIDIndexPrefixBytes)
	binary.BigEndian.PutUint64(key[len(globalMessageIDIndexPrefixBytes):], messageID)
	return key
}

func decodeGlobalMessageIDIndexKey(key []byte) (uint64, bool) {
	if !bytes.HasPrefix(key, globalMessageIDIndexPrefixBytes) || len(key) != len(globalMessageIDIndexPrefixBytes)+8 {
		return 0, false
	}
	return binary.BigEndian.Uint64(key[len(globalMessageIDIndexPrefixBytes):]), true
}

func decodeMessageIDIndexKey(channelKey ChannelKey, key []byte) (uint64, bool) {
	prefix := encodeMessageIndexPrefix(channelKey, messageIndexIDMessageID)
	if !bytes.HasPrefix(key, prefix) || len(key) != len(prefix)+8 {
		return 0, false
	}
	return binary.BigEndian.Uint64(key[len(prefix):]), true
}

func encodeGlobalLatestIndexStateKey() []byte {
	var builder keycodec.Builder
	return builder.Reset().
		Domain(keycodec.DomainMessage).
		Partition(keycodec.PartitionGlobal, nil).
		System(TableIDMessage, messageSystemIDLatestIndex).
		Key()
}

func encodeGlobalLatestIndexProgressKey() []byte {
	var builder keycodec.Builder
	return builder.Reset().
		Domain(keycodec.DomainMessage).
		Partition(keycodec.PartitionGlobal, nil).
		System(TableIDMessage, messageSystemIDLatestIndexProgress).
		Key()
}

func encodeMessageSystemPrefix(channelKey ChannelKey, systemID uint16) []byte {
	return encodeMessageSystemPrefixWithCap(channelKey, systemID, 0)
}

func encodeMessageSystemPrefixWithCap(channelKey ChannelKey, systemID uint16, extraSuffixBytes int) []byte {
	key := messageTableKey(channelKey, keycodec.SpaceSystem, 2+extraSuffixBytes)
	return keycodec.AppendUint16(key, systemID)
}

func encodeRetentionStateKey(channelKey ChannelKey) []byte {
	return encodeMessageSystemPrefix(channelKey, messageSystemIDRetention)
}

func encodeCommittedCursorKey(channelKey ChannelKey, name string) []byte {
	key := encodeMessageSystemPrefixWithCap(channelKey, messageSystemIDCursor, 4+len(name))
	return keycodec.AppendString(key, name)
}

func encodeAuthorityPromiseKey(channelKey ChannelKey) []byte {
	return encodeMessageSystemPrefix(channelKey, messageSystemIDAuthorityPromise)
}

func encodeCheckpointKey(channelKey ChannelKey) []byte {
	return encodeMessageSystemPrefix(channelKey, messageSystemIDCheckpoint)
}

func encodeHistoryPrefix(channelKey ChannelKey) []byte {
	return encodeMessageSystemPrefix(channelKey, messageSystemIDHistory)
}

func encodeHistoryOffsetKey(channelKey ChannelKey, startOffset uint64) []byte {
	key := encodeMessageSystemPrefixWithCap(channelKey, messageSystemIDHistory, 8)
	return keycodec.AppendUint64(key, startOffset)
}

func encodeHistoryPointKey(channelKey ChannelKey, point EpochPoint) []byte {
	key := encodeMessageSystemPrefixWithCap(channelKey, messageSystemIDHistory, 16)
	key = keycodec.AppendUint64(key, point.StartOffset)
	return keycodec.AppendUint64(key, point.Epoch)
}

func encodeSnapshotKey(channelKey ChannelKey) []byte {
	return encodeMessageSystemPrefix(channelKey, messageSystemIDSnapshot)
}

func appendMessageSystemPrefix(dst []byte, channelKey ChannelKey, systemID uint16) []byte {
	dst = appendMessageTableKey(dst, channelKey, keycodec.SpaceSystem)
	return keycodec.AppendUint16(dst, systemID)
}

func appendProposalByLastKey(dst []byte, channelKey ChannelKey, lastOffset uint64) []byte {
	dst = appendMessageSystemPrefix(dst, channelKey, messageSystemIDProposalByLast)
	return keycodec.AppendUint64(dst, lastOffset)
}

func appendProposalByCommandKey(dst []byte, channelKey ChannelKey, commandID [32]byte) []byte {
	dst = appendMessageSystemPrefix(dst, channelKey, messageSystemIDProposalByCommand)
	return append(dst, commandID[:]...)
}

func appendEntryIdentityKey(dst []byte, channelKey ChannelKey, index uint64) []byte {
	dst = appendMessageSystemPrefix(dst, channelKey, messageSystemIDEntryIdentity)
	return keycodec.AppendUint64(dst, index)
}

func encodeProposalByLastKey(channelKey ChannelKey, lastOffset uint64) []byte {
	key := encodeMessageSystemPrefixWithCap(channelKey, messageSystemIDProposalByLast, 8)
	return keycodec.AppendUint64(key, lastOffset)
}

func encodeProposalByLastPrefix(channelKey ChannelKey) []byte {
	return encodeMessageSystemPrefix(channelKey, messageSystemIDProposalByLast)
}

func decodeProposalByLastKey(channelKey ChannelKey, key []byte) (uint64, bool) {
	prefix := encodeProposalByLastPrefix(channelKey)
	if !bytes.HasPrefix(key, prefix) || len(key) != len(prefix)+8 {
		return 0, false
	}
	return binary.BigEndian.Uint64(key[len(prefix):]), true
}

func encodeProposalByCommandKey(channelKey ChannelKey, commandID [32]byte) []byte {
	key := encodeMessageSystemPrefixWithCap(channelKey, messageSystemIDProposalByCommand, len(commandID))
	return append(key, commandID[:]...)
}

func encodeProposalByCommandPrefix(channelKey ChannelKey) []byte {
	return encodeMessageSystemPrefix(channelKey, messageSystemIDProposalByCommand)
}

func decodeProposalByCommandKey(channelKey ChannelKey, key []byte) ([32]byte, bool) {
	prefix := encodeProposalByCommandPrefix(channelKey)
	if !bytes.HasPrefix(key, prefix) || len(key) != len(prefix)+32 {
		return [32]byte{}, false
	}
	var commandID [32]byte
	copy(commandID[:], key[len(prefix):])
	return commandID, true
}

func encodeEntryIdentityPrefix(channelKey ChannelKey) []byte {
	return encodeMessageSystemPrefix(channelKey, messageSystemIDEntryIdentity)
}

func encodeEntryIdentityKey(channelKey ChannelKey, index uint64) []byte {
	key := encodeMessageSystemPrefixWithCap(channelKey, messageSystemIDEntryIdentity, 8)
	return keycodec.AppendUint64(key, index)
}

func decodeEntryIdentityKey(channelKey ChannelKey, key []byte) (uint64, bool) {
	prefix := encodeEntryIdentityPrefix(channelKey)
	if !bytes.HasPrefix(key, prefix) || len(key) != len(prefix)+8 {
		return 0, false
	}
	return binary.BigEndian.Uint64(key[len(prefix):]), true
}

func encodeCatalogPrefix() []byte {
	var builder keycodec.Builder
	return builder.Reset().
		Domain(keycodec.DomainMessage).
		Partition(keycodec.PartitionGlobal, nil).
		Catalog().
		Key()
}

func encodeCatalogKey(channelKey ChannelKey) []byte {
	key := encodeCatalogPrefix()
	return keycodec.AppendString(key, string(channelKey))
}

func decodeCatalogKey(key []byte) (ChannelKey, bool) {
	prefix := encodeCatalogPrefix()
	if !bytes.HasPrefix(key, prefix) {
		return "", false
	}
	value, rest, err := keycodec.ReadString(key[len(prefix):])
	if err != nil || len(rest) != 0 {
		return "", false
	}
	return ChannelKey(value), true
}
