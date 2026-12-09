package message

import (
	"encoding/binary"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/keycodec"
)

const maxAppendKeyStringLen = 1<<16 - 1

// appendKeyCache stores immutable key prefixes used by append and append validation.
type appendKeyCache struct {
	// prefixArena packs the five immutable per-channel prefix slices in one allocation.
	prefixArena []byte
	// rowPrefix is the primary message row prefix before sequence and family suffixes.
	rowPrefix []byte
	// globalMessageIDIndexPrefix is the canonical message ID index prefix (shared static slice).
	globalMessageIDIndexPrefix []byte
	// clientMsgNoIndexPrefix is the client message number index prefix before client key parts.
	clientMsgNoIndexPrefix []byte
	// idempotencyIndexPrefix is the sender/client-message index prefix before sender key parts.
	idempotencyIndexPrefix []byte
	// senderSeqIndexPrefix is the sender/sequence index prefix before sender key parts.
	senderSeqIndexPrefix []byte
	// catalogKey is the immutable catalog key for this channel.
	catalogKey []byte
	// catalogValue is the immutable catalog value for this channel identity.
	catalogValue []byte
	// systemPrefix is the SpaceSystem table prefix before the 2-byte systemID.
	systemPrefix []byte
}

func newAppendKeyCache(key ChannelKey, id ChannelID) *appendKeyCache {
	if len(key) > maxAppendKeyStringLen {
		// Preserve keycodec rejection semantics for oversized keys.
		_ = encodeMessageRowPrefix(key)
	}
	tablePrefixLen := 4 + len(key) + 5
	indexPrefixLen := tablePrefixLen + 2
	total := tablePrefixLen*2 + indexPrefixLen*3
	arena := make([]byte, 0, total)

	rowStart := len(arena)
	arena = appendMessageTableKey(arena, key, keycodec.SpaceRow)
	rowEnd := len(arena)

	clientStart := len(arena)
	arena = appendMessageTableKey(arena, key, keycodec.SpaceIndex)
	arena = keycodec.AppendUint16(arena, messageIndexIDClientMsgNo)
	clientEnd := len(arena)

	idempStart := len(arena)
	arena = appendMessageTableKey(arena, key, keycodec.SpaceIndex)
	arena = keycodec.AppendUint16(arena, messageIndexIDFromUIDClientMsgNo)
	idempEnd := len(arena)

	senderStart := len(arena)
	arena = appendMessageTableKey(arena, key, keycodec.SpaceIndex)
	arena = keycodec.AppendUint16(arena, messageIndexIDFromUIDMessageSeq)
	senderEnd := len(arena)

	sysStart := len(arena)
	arena = appendMessageTableKey(arena, key, keycodec.SpaceSystem)
	sysEnd := len(arena)

	return &appendKeyCache{
		prefixArena:                arena,
		rowPrefix:                  arena[rowStart:rowEnd:rowEnd],
		globalMessageIDIndexPrefix: globalMessageIDIndexPrefixBytes,
		clientMsgNoIndexPrefix:     arena[clientStart:clientEnd:clientEnd],
		idempotencyIndexPrefix:     arena[idempStart:idempEnd:idempEnd],
		senderSeqIndexPrefix:       arena[senderStart:senderEnd:senderEnd],
		catalogKey:                 encodeCatalogKey(key),
		catalogValue:               encodeCatalogValue(id),
		systemPrefix:               arena[sysStart:sysEnd:sysEnd],
	}
}

func (c *appendKeyCache) appendSystemPrefix(dst []byte, key ChannelKey, systemID uint16) []byte {
	if c != nil && len(c.systemPrefix) > 0 {
		dst = append(dst, c.systemPrefix...)
	} else {
		dst = appendMessageTableKey(dst, key, keycodec.SpaceSystem)
	}
	return keycodec.AppendUint16(dst, systemID)
}

func (c *appendKeyCache) initialized() bool {
	return c != nil && len(c.rowPrefix) > 0
}

// retainedBytes counts backing arrays; struct overhead is separately bounded
// by the registry's entry limit. These arrays are immutable after construction.
func (c *appendKeyCache) retainedBytes() int {
	if c == nil {
		return 0
	}
	return cap(c.prefixArena) + cap(c.catalogKey) + cap(c.catalogValue)
}

func (c *appendKeyCache) messageRowKey(seq uint64, familyID uint16) []byte {
	key := make([]byte, c.messageRowKeyLen())
	c.writeMessageRowKey(key, seq, familyID)
	return key
}

func (c *appendKeyCache) messageRowKeyLen() int {
	return len(c.rowPrefix) + 10
}

func (c *appendKeyCache) writeMessageRowKey(dst []byte, seq uint64, familyID uint16) {
	copy(dst, c.rowPrefix)
	offset := len(c.rowPrefix)
	binary.BigEndian.PutUint64(dst[offset:offset+8], seq)
	binary.BigEndian.PutUint16(dst[offset+8:offset+10], familyID)
}

func (c *appendKeyCache) globalMessageIDIndexKeyTo(dst []byte, messageID uint64) []byte {
	keyLen := len(c.globalMessageIDIndexPrefix) + 8
	if cap(dst) < keyLen {
		dst = make([]byte, keyLen)
	} else {
		dst = dst[:keyLen]
	}
	copy(dst, c.globalMessageIDIndexPrefix)
	binary.BigEndian.PutUint64(dst[len(c.globalMessageIDIndexPrefix):], messageID)
	return dst
}

func (c *appendKeyCache) clientMsgNoIndexKey(clientMsgNo string, seq uint64) []byte {
	key := make([]byte, 0, len(c.clientMsgNoIndexPrefix)+2+len(clientMsgNo)+8)
	key = append(key, c.clientMsgNoIndexPrefix...)
	key = keycodec.AppendString(key, clientMsgNo)
	return keycodec.AppendUint64(key, seq)
}

func (c *appendKeyCache) clientMsgNoIndexKeyLen(clientMsgNo string) int {
	validateAppendKeyStringLen(clientMsgNo)
	return len(c.clientMsgNoIndexPrefix) + 2 + len(clientMsgNo) + 8
}

func (c *appendKeyCache) writeClientMsgNoIndexKey(dst []byte, clientMsgNo string, seq uint64) {
	copy(dst, c.clientMsgNoIndexPrefix)
	offset := len(c.clientMsgNoIndexPrefix)
	offset = writeAppendKeyString(dst, offset, clientMsgNo)
	binary.BigEndian.PutUint64(dst[offset:], seq)
}

func (c *appendKeyCache) idempotencyIndexKey(fromUID string, clientMsgNo string) []byte {
	key := make([]byte, 0, len(c.idempotencyIndexPrefix)+4+len(fromUID)+len(clientMsgNo))
	key = append(key, c.idempotencyIndexPrefix...)
	key = keycodec.AppendString(key, clientMsgNo)
	return keycodec.AppendString(key, fromUID)
}

func (c *appendKeyCache) idempotencyIndexKeyLen(fromUID string, clientMsgNo string) int {
	validateAppendKeyStringLen(fromUID)
	validateAppendKeyStringLen(clientMsgNo)
	return len(c.idempotencyIndexPrefix) + 4 + len(fromUID) + len(clientMsgNo)
}

func (c *appendKeyCache) idempotencyIndexKeyTo(dst []byte, fromUID string, clientMsgNo string) []byte {
	keyLen := c.idempotencyIndexKeyLen(fromUID, clientMsgNo)
	if cap(dst) < keyLen {
		dst = make([]byte, keyLen)
	} else {
		dst = dst[:keyLen]
	}
	c.writeIdempotencyIndexKey(dst, fromUID, clientMsgNo)
	return dst
}

func (c *appendKeyCache) writeIdempotencyIndexKey(dst []byte, fromUID string, clientMsgNo string) {
	copy(dst, c.idempotencyIndexPrefix)
	offset := len(c.idempotencyIndexPrefix)
	offset = writeAppendKeyString(dst, offset, clientMsgNo)
	writeAppendKeyString(dst, offset, fromUID)
}

func (c *appendKeyCache) senderSeqIndexKeyLen(fromUID string) int {
	validateAppendKeyStringLen(fromUID)
	return len(c.senderSeqIndexPrefix) + 2 + len(fromUID) + 8
}

func (c *appendKeyCache) writeSenderSeqIndexKey(dst []byte, fromUID string, seq uint64) {
	copy(dst, c.senderSeqIndexPrefix)
	offset := writeAppendKeyString(dst, len(c.senderSeqIndexPrefix), fromUID)
	binary.BigEndian.PutUint64(dst[offset:], seq)
}

func writeAppendKeyString(dst []byte, offset int, value string) int {
	validateAppendKeyStringLen(value)
	binary.BigEndian.PutUint16(dst[offset:offset+2], uint16(len(value)))
	copy(dst[offset+2:], value)
	return offset + 2 + len(value)
}

func validateAppendKeyStringLen(value string) {
	if len(value) > maxAppendKeyStringLen {
		panic("message: string key part too long")
	}
}
