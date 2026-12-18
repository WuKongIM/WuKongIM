package message

import (
	"bytes"
	"context"
	"encoding/binary"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/keycodec"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
)

const latestMessageRawScanMultiplier = 16

// LatestMessagePage is one node-local page ordered by global message ID descending.
type LatestMessagePage struct {
	// Messages contains the newest locally persisted messages.
	Messages []Message
	// HasMore reports whether another older local page exists.
	HasMore bool
	// NextBeforeMessageID is the exclusive upper message ID for the next page.
	NextBeforeMessageID uint64
}

// ListLatestMessages returns node-local messages ordered by global message ID descending.
func (db *MessageDB) ListLatestMessages(ctx context.Context, beforeMessageID uint64, limit int) (LatestMessagePage, error) {
	if err := db.beginUse(); err != nil {
		return LatestMessagePage{}, err
	}
	defer db.endUse()
	if err := ctx.Err(); err != nil {
		return LatestMessagePage{}, err
	}
	if limit <= 0 {
		return LatestMessagePage{}, dberrors.ErrInvalidArgument
	}
	ready, err := db.latestIndex.result()
	if err != nil {
		return LatestMessagePage{}, err
	}
	if !ready {
		return LatestMessagePage{}, ErrLatestMessageIndexBuilding
	}

	prefix := encodeGlobalMessageIDIndexPrefix()
	span := keycodec.NewPrefixSpan(prefix)
	if beforeMessageID > 0 {
		span.End = encodeGlobalMessageIDIndexKey(beforeMessageID)
	}
	iter, err := db.engine.NewIter(engine.Span{Start: span.Start, End: span.End}, engine.IterOptions{})
	if err != nil {
		return LatestMessagePage{}, err
	}
	defer iter.Close()

	page := LatestMessagePage{Messages: make([]Message, 0, limit)}
	staleMessageIDs := make([]uint64, 0)
	rawScanBudget := max(512, limit*latestMessageRawScanMultiplier)
	rawScanned := 0
	budgetExhausted := false
	for ok := iter.Last(); ok; ok = iter.Prev() {
		if rawScanned >= rawScanBudget {
			budgetExhausted = true
			break
		}
		if err := ctx.Err(); err != nil {
			return LatestMessagePage{}, err
		}
		messageID, ok := decodeGlobalMessageIDIndexKey(iter.Key())
		if !ok {
			continue
		}
		rawScanned++
		value, err := iter.Value()
		if err != nil {
			return LatestMessagePage{}, err
		}
		channelKey, seq, err := decodeGlobalMessageIDIndexValue(value)
		if err != nil {
			return LatestMessagePage{}, err
		}
		row, ok, err := getMessageRowBySeq(ctx, db, channelKey, seq)
		if err != nil {
			return LatestMessagePage{}, err
		}
		if !ok || row.MessageID != messageID {
			staleMessageIDs = append(staleMessageIDs, messageID)
			continue
		}
		if len(page.Messages) == limit {
			page.HasMore = true
			break
		}
		page.Messages = append(page.Messages, messageFromRow(row))
	}
	if err := iter.Error(); err != nil {
		return LatestMessagePage{}, err
	}
	if len(staleMessageIDs) > 0 {
		if err := db.deleteLatestMessageIndexes(staleMessageIDs); err != nil {
			return LatestMessagePage{}, err
		}
	}
	if budgetExhausted {
		return LatestMessagePage{}, ErrLatestMessageIndexMaintenance
	}
	if page.HasMore && len(page.Messages) > 0 {
		page.NextBeforeMessageID = page.Messages[len(page.Messages)-1].MessageID
	}
	return page, nil
}

func (db *MessageDB) deleteLatestMessageIndexes(messageIDs []uint64) error {
	if len(messageIDs) == 0 {
		return nil
	}
	batch := db.engine.NewBatch()
	defer batch.Close()
	for _, messageID := range messageIDs {
		if messageID == 0 {
			continue
		}
		if err := batch.Delete(encodeGlobalMessageIDIndexKey(messageID)); err != nil {
			return err
		}
	}
	batch.MarkTracked()
	return batch.Commit(false)
}

func encodeGlobalMessageIDIndexValue(channelKey ChannelKey, seq uint64) []byte {
	value := keycodec.AppendString(nil, string(channelKey))
	return binary.BigEndian.AppendUint64(value, seq)
}

func decodeGlobalMessageIDIndexValue(value []byte) (ChannelKey, uint64, error) {
	channelKey, rest, err := keycodec.ReadString(value)
	if err != nil || channelKey == "" || len(rest) != 8 {
		return "", 0, dberrors.ErrCorruptValue
	}
	seq := binary.BigEndian.Uint64(rest)
	if seq == 0 {
		return "", 0, dberrors.ErrCorruptValue
	}
	return ChannelKey(channelKey), seq, nil
}

func getMessageRowBySeq(ctx context.Context, db *MessageDB, channelKey ChannelKey, seq uint64) (messageRow, bool, error) {
	return getMessageRowBySeqWithPrefixExpected(ctx, db, channelKey, nil, "", seq)
}

func getMessageRowBySeqWithPrefix(ctx context.Context, db *MessageDB, channelKey ChannelKey, rowPrefix []byte, seq uint64) (messageRow, bool, error) {
	return getMessageRowBySeqWithPrefixExpected(ctx, db, channelKey, rowPrefix, "", seq)
}

func getMessageRowBySeqWithPrefixExpected(ctx context.Context, db *MessageDB, channelKey ChannelKey, rowPrefix []byte, expectedChannelID string, seq uint64) (messageRow, bool, error) {
	if err := ctx.Err(); err != nil {
		return messageRow{}, false, err
	}
	if db == nil || db.engine == nil {
		return messageRow{}, false, dberrors.ErrClosed
	}
	keyBuf := borrowKeyScratch()
	defer releaseKeyScratch(keyBuf)
	var headerKey []byte
	if len(rowPrefix) > 0 {
		headerKey = append(keyBuf[:0], rowPrefix...)
		headerKey = keycodec.AppendUint64(headerKey, seq)
		headerKey = keycodec.AppendUint16(headerKey, messageHeaderFamilyID)
	} else {
		headerKey = appendMessageRowKey(keyBuf[:0], channelKey, seq, messageHeaderFamilyID)
	}
	row := messageRow{MessageSeq: seq}
	lease := readpool.FromContext(ctx)
	var byteArena readByteArena
	var arenaPtr *readByteArena
	if lease != nil {
		byteArena = readByteArena{Arena: readpool.NewArena(lease, 0)}
		arenaPtr = &byteArena
	}
	okHeader, err := db.engine.View(headerKey, func(headerValue []byte) error {
		_, err := decodeMessageHeaderFast(headerKey, headerValue, &row, expectedChannelID, "", nil, arenaPtr, false, false)
		return err
	})
	if err != nil {
		return messageRow{}, false, err
	}
	if !okHeader {
		return messageRow{}, false, nil
	}
	if err := validateMaterializedMessageRow(row); err != nil {
		return messageRow{}, false, err
	}
	return row, true, nil
}

// getMessageRowBySeqWithIterExpected looks up one exact message header row
// using an unbounded shared iterator, avoiding per-channel Pebble Get/keyspan
// setup and callback closure escapes during batched persisted head reads.
func getMessageRowBySeqWithIterExpected(
	ctx context.Context,
	iter *engine.Iter,
	channelKey ChannelKey,
	rowPrefix []byte,
	expectedChannelID string,
	expectedFromUID string,
	senders *senderCache,
	byteArena *readByteArena,
	deferCMN bool,
	deferFromUID bool,
	seq uint64,
	keyBuf *[keyScratchBufSize]byte,
) (messageRow, deferredRowStrings, bool, error) {
	if err := ctx.Err(); err != nil {
		return messageRow{}, deferredRowStrings{}, false, err
	}
	var headerKey []byte
	if len(rowPrefix) > 0 {
		headerKey = append(keyBuf[:0], rowPrefix...)
		headerKey = keycodec.AppendUint64(headerKey, seq)
		headerKey = keycodec.AppendUint16(headerKey, messageHeaderFamilyID)
	} else {
		headerKey = appendMessageRowKey(keyBuf[:0], channelKey, seq, messageHeaderFamilyID)
	}
	if !iter.SeekGE(headerKey) {
		return messageRow{}, deferredRowStrings{}, false, iter.Error()
	}
	foundKey := iter.KeyView()
	if !bytes.Equal(foundKey, headerKey) {
		return messageRow{}, deferredRowStrings{}, false, nil
	}
	headerValue, err := iter.ValueView()
	if err != nil {
		return messageRow{}, deferredRowStrings{}, false, err
	}
	row := messageRow{MessageSeq: seq}
	deferred, err := decodeMessageHeaderFast(foundKey, headerValue, &row, expectedChannelID, expectedFromUID, senders, byteArena, deferCMN, deferFromUID)
	if err != nil {
		return messageRow{}, deferredRowStrings{}, false, err
	}
	if err := validateMaterializedMessageRow(row); err != nil {
		return messageRow{}, deferredRowStrings{}, false, err
	}
	return row, deferred, true, nil
}
