package message

import (
	"context"
	"fmt"
	"math"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/keycodec"
)

// GetBySeq returns one message by its durable channel sequence.
func (l *ChannelLog) GetBySeq(ctx context.Context, seq uint64) (Message, bool, error) {
	if err := l.beginUse(); err != nil {
		return Message{}, false, err
	}
	defer l.endUse()
	row, ok, err := l.getRowBySeq(ctx, seq)
	if err != nil || !ok {
		return Message{}, ok, err
	}
	return messageFromRow(row), true, nil
}

// Read returns messages in ascending sequence order starting at fromSeq.
func (l *ChannelLog) Read(ctx context.Context, fromSeq uint64, opts ReadOptions) ([]Message, error) {
	if err := l.beginUse(); err != nil {
		return nil, err
	}
	defer l.endUse()
	if fromSeq == 0 {
		fromSeq = 1
	}
	return l.readForward(ctx, fromSeq, 0, opts)
}

// ReadReverse returns messages in descending sequence order starting at fromSeq.
func (l *ChannelLog) ReadReverse(ctx context.Context, fromSeq uint64, opts ReadOptions) ([]Message, error) {
	if err := l.beginUse(); err != nil {
		return nil, err
	}
	defer l.endUse()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if fromSeq == 0 {
		l.appendMu.Lock()
		leo, err := l.loadLEOLocked(ctx)
		l.appendMu.Unlock()
		if err != nil {
			return nil, err
		}
		fromSeq = leo
	}
	rows, err := readMessageRowsReverseRaw(ctx, l.db, l.key, fromSeq, opts)
	if err != nil {
		return nil, err
	}
	messages := make([]Message, len(rows))
	for i, row := range rows {
		messages[i] = messageFromRow(row)
	}
	return messages, nil
}

func readMessageRowsReverseRaw(ctx context.Context, db *MessageDB, channelKey ChannelKey, fromSeq uint64, opts ReadOptions) ([]messageRow, error) {
	rows := make([]messageRow, 0, boundedCapacity(16, opts.Limit))
	if err := scanMessageRowsReverseRaw(ctx, db, channelKey, nil, "", fromSeq, 0, opts, func(row messageRow) bool {
		rows = append(rows, row)
		return true
	}); err != nil {
		return nil, err
	}
	return rows, nil
}

// scanMessageRowsReverseRaw streams reverse-ordered message rows using zero-copy
// Pebble iterator key/value views and pooled scratch bounds without building an
// intermediate []messageRow slice.
func scanMessageRowsReverseRaw(
	ctx context.Context,
	db *MessageDB,
	channelKey ChannelKey,
	cachedRowPrefix []byte,
	expectedChannelID string,
	fromSeq uint64,
	minSeq uint64,
	opts ReadOptions,
	emit func(messageRow) bool,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if db == nil || db.engine == nil {
		return dberrors.ErrClosed
	}
	if minSeq > 0 && fromSeq < minSeq {
		return nil
	}
	// A persisted preview already knows its selected sequence. Read that exact
	// row without a range iterator; a missing bound still needs predecessor
	// lookup. Decode/corruption and I/O errors must never fall back to older data.
	if opts.Limit == 1 && fromSeq > 0 && fromSeq < math.MaxUint64 {
		row, found, err := getMessageRowBySeqWithPrefixExpected(ctx, db, channelKey, cachedRowPrefix, expectedChannelID, fromSeq)
		if err != nil {
			return err
		}
		if found {
			// As with range reads, the first record is returned even when its
			// payload exceeds MaxBytes; callers enforce their response budget.
			emit(row)
			return nil
		}
	}
	prefixScratch := borrowKeyScratch()
	defer releaseKeyScratch(prefixScratch)
	var prefix []byte
	if len(cachedRowPrefix) > 0 {
		prefix = cachedRowPrefix
	} else {
		prefix = appendMessageTableKey(prefixScratch[:0], channelKey, keycodec.SpaceRow)
	}
	endScratch := borrowKeyScratch()
	defer releaseKeyScratch(endScratch)
	var end []byte
	if fromSeq < math.MaxUint64 {
		end = append(endScratch[:0], prefix...)
		end = keycodec.AppendUint64(end, fromSeq+1)
		end = keycodec.AppendUint16(end, messageHeaderFamilyID)
	} else {
		end = appendPrefixEnd(endScratch[:0], prefix)
	}
	start := prefix
	var startScratch *[keyScratchBufSize]byte
	if minSeq > 0 {
		startScratch = borrowKeyScratch()
		defer releaseKeyScratch(startScratch)
		start = append(startScratch[:0], prefix...)
		start = keycodec.AppendUint64(start, minSeq)
		start = keycodec.AppendUint16(start, messageHeaderFamilyID)
	}
	return db.engine.ViewIter(start, end, func(iter *engine.Iter) error {
		return scanMessageRowsReverseWithIter(ctx, iter, prefix, expectedChannelID, nil, fromSeq, minSeq, opts, emit)
	})
}

func scanMessageRowsReverseWithSharedIter(
	ctx context.Context,
	iter *engine.Iter,
	channelKey ChannelKey,
	cachedRowPrefix []byte,
	expectedChannelID string,
	prevFromUID *string,
	fromSeq uint64,
	minSeq uint64,
	opts ReadOptions,
	startBuf *[keyScratchBufSize]byte,
	endBuf *[keyScratchBufSize]byte,
	emit func(messageRow) bool,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if fromSeq == 0 || (minSeq > 0 && fromSeq < minSeq) {
		return nil
	}
	var prefix []byte
	if len(cachedRowPrefix) > 0 {
		prefix = cachedRowPrefix
	} else {
		prefixScratch := borrowKeyScratch()
		defer releaseKeyScratch(prefixScratch)
		prefix = appendMessageTableKey(prefixScratch[:0], channelKey, keycodec.SpaceRow)
	}
	var end []byte
	if fromSeq < math.MaxUint64 {
		end = append(endBuf[:0], prefix...)
		end = keycodec.AppendUint64(end, fromSeq+1)
		end = keycodec.AppendUint16(end, messageHeaderFamilyID)
	} else {
		end = appendPrefixEnd(endBuf[:0], prefix)
	}
	start := prefix
	if minSeq > 0 {
		start = append(startBuf[:0], prefix...)
		start = keycodec.AppendUint64(start, minSeq)
		start = keycodec.AppendUint16(start, messageHeaderFamilyID)
	}
	iter.SetBounds(start, end)
	return scanMessageRowsReverseWithIter(ctx, iter, prefix, expectedChannelID, prevFromUID, fromSeq, minSeq, opts, emit)
}

func scanMessageRowsReverseWithIter(
	ctx context.Context,
	iter *engine.Iter,
	prefix []byte,
	expectedChannelID string,
	prevFromUID *string,
	fromSeq uint64,
	minSeq uint64,
	opts ReadOptions,
	emit func(messageRow) bool,
) error {
	var (
		emitted    int
		totalBytes int
		localFrom  string
	)
	if prevFromUID != nil {
		localFrom = *prevFromUID
	}
	for ok := iter.Last(); ok; ok = iter.Prev() {
		if err := ctx.Err(); err != nil {
			return err
		}
		key := iter.KeyView()
		seq, familyID, ok := decodeMessageRowKeyWithPrefix(prefix, key)
		if !ok || seq > fromSeq || familyID != messageHeaderFamilyID {
			continue
		}
		if minSeq > 0 && seq < minSeq {
			break
		}
		value, err := iter.ValueView()
		if err != nil {
			return err
		}
		row := messageRow{MessageSeq: seq}
		if err := decodeMessageHeaderExpected(key, value, &row, expectedChannelID, localFrom); err != nil {
			return err
		}
		if row.FromUID != "" {
			localFrom = row.FromUID
		}
		if err := validateMaterializedMessageRow(row); err != nil {
			return err
		}
		if opts.MaxBytes > 0 && emitted > 0 && totalBytes+len(row.Payload)+len(row.PublicationMetadata) > opts.MaxBytes {
			break
		}
		emitted++
		totalBytes += len(row.Payload) + len(row.PublicationMetadata)
		if !emit(row) {
			break
		}
		if opts.Limit > 0 && emitted >= opts.Limit {
			break
		}
	}
	if prevFromUID != nil && localFrom != "" {
		*prevFromUID = localFrom
	}
	return iter.Error()
}

// scanMessageRowsForwardRaw streams ascending-ordered message rows using
// zero-copy Pebble iterator key/value views and pooled scratch bounds.
func scanMessageRowsForwardRaw(
	ctx context.Context,
	db *MessageDB,
	channelKey ChannelKey,
	cachedRowPrefix []byte,
	expectedChannelID string,
	fromSeq uint64,
	maxSeq uint64,
	opts ReadOptions,
	emit func(messageRow) bool,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if db == nil || db.engine == nil {
		return dberrors.ErrClosed
	}
	if fromSeq == 0 {
		fromSeq = 1
	}
	if maxSeq > 0 && fromSeq > maxSeq {
		return nil
	}
	prefixScratch := borrowKeyScratch()
	defer releaseKeyScratch(prefixScratch)
	var prefix []byte
	if len(cachedRowPrefix) > 0 {
		prefix = cachedRowPrefix
	} else {
		prefix = appendMessageTableKey(prefixScratch[:0], channelKey, keycodec.SpaceRow)
	}
	startScratch := borrowKeyScratch()
	defer releaseKeyScratch(startScratch)
	start := append(startScratch[:0], prefix...)
	start = keycodec.AppendUint64(start, fromSeq)
	start = keycodec.AppendUint16(start, messageHeaderFamilyID)

	endScratch := borrowKeyScratch()
	defer releaseKeyScratch(endScratch)
	var end []byte
	if maxSeq > 0 && maxSeq < math.MaxUint64 {
		end = append(endScratch[:0], prefix...)
		end = keycodec.AppendUint64(end, maxSeq+1)
		end = keycodec.AppendUint16(end, messageHeaderFamilyID)
	} else {
		end = appendPrefixEnd(endScratch[:0], prefix)
	}
	return db.engine.ViewIter(start, end, func(iter *engine.Iter) error {
		return scanMessageRowsForwardWithIter(ctx, iter, prefix, expectedChannelID, nil, maxSeq, opts, emit)
	})
}

func scanMessageRowsForwardWithSharedIter(
	ctx context.Context,
	iter *engine.Iter,
	channelKey ChannelKey,
	cachedRowPrefix []byte,
	expectedChannelID string,
	prevFromUID *string,
	fromSeq uint64,
	maxSeq uint64,
	opts ReadOptions,
	startBuf *[keyScratchBufSize]byte,
	endBuf *[keyScratchBufSize]byte,
	emit func(messageRow) bool,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if fromSeq == 0 {
		fromSeq = 1
	}
	if maxSeq > 0 && fromSeq > maxSeq {
		return nil
	}
	var prefix []byte
	if len(cachedRowPrefix) > 0 {
		prefix = cachedRowPrefix
	} else {
		prefixScratch := borrowKeyScratch()
		defer releaseKeyScratch(prefixScratch)
		prefix = appendMessageTableKey(prefixScratch[:0], channelKey, keycodec.SpaceRow)
	}
	start := append(startBuf[:0], prefix...)
	start = keycodec.AppendUint64(start, fromSeq)
	start = keycodec.AppendUint16(start, messageHeaderFamilyID)

	var end []byte
	if maxSeq > 0 && maxSeq < math.MaxUint64 {
		end = append(endBuf[:0], prefix...)
		end = keycodec.AppendUint64(end, maxSeq+1)
		end = keycodec.AppendUint16(end, messageHeaderFamilyID)
	} else {
		end = appendPrefixEnd(endBuf[:0], prefix)
	}
	iter.SetBounds(start, end)
	return scanMessageRowsForwardWithIter(ctx, iter, prefix, expectedChannelID, prevFromUID, maxSeq, opts, emit)
}

func scanMessageRowsForwardWithIter(
	ctx context.Context,
	iter *engine.Iter,
	prefix []byte,
	expectedChannelID string,
	prevFromUID *string,
	maxSeq uint64,
	opts ReadOptions,
	emit func(messageRow) bool,
) error {
	var (
		emitted    int
		totalBytes int
		current    messageRow
		currentSeq uint64
		haveRow    bool
		haveHeader bool
		localFrom  string
	)
	if prevFromUID != nil {
		localFrom = *prevFromUID
	}
	flush := func() (bool, error) {
		if !haveRow {
			return false, nil
		}
		if !haveHeader {
			return false, fmt.Errorf("%w: incomplete message row at seq %d", dberrors.ErrCorruptState, currentSeq)
		}
		if err := validateMaterializedMessageRow(current); err != nil {
			return false, err
		}
		payloadBytes := len(current.Payload) + len(current.PublicationMetadata)
		if opts.MaxBytes > 0 && emitted > 0 && totalBytes+payloadBytes > opts.MaxBytes {
			return true, nil
		}
		emitted++
		totalBytes += payloadBytes
		row := current
		haveRow = false
		haveHeader = false
		current = messageRow{}
		currentSeq = 0
		if !emit(row) {
			return true, nil
		}
		if opts.Limit > 0 && emitted >= opts.Limit {
			return true, nil
		}
		return false, nil
	}

	for ok := iter.First(); ok; ok = iter.Next() {
		if err := ctx.Err(); err != nil {
			return err
		}
		storageKey := iter.KeyView()
		seq, familyID, ok := decodeMessageRowKeyWithPrefix(prefix, storageKey)
		if !ok {
			continue
		}
		if maxSeq > 0 && seq > maxSeq {
			break
		}
		if !haveRow || seq != currentSeq {
			stop, err := flush()
			if err != nil || stop {
				return err
			}
			current = messageRow{MessageSeq: seq}
			currentSeq = seq
			haveRow = true
		}
		value, err := iter.ValueView()
		if err != nil {
			return err
		}
		switch familyID {
		case messageHeaderFamilyID:
			if err := decodeMessageHeaderExpected(storageKey, value, &current, expectedChannelID, localFrom); err != nil {
				return err
			}
			if current.FromUID != "" {
				localFrom = current.FromUID
			}
			haveHeader = true
		}
	}
	if prevFromUID != nil && localFrom != "" {
		*prevFromUID = localFrom
	}
	if err := iter.Error(); err != nil {
		return err
	}
	_, err := flush()
	return err
}

// GetLastVisibleMessage returns the newest message whose sequence is greater than visibleAfterSeq.
func (l *ChannelLog) GetLastVisibleMessage(ctx context.Context, visibleAfterSeq uint64) (Message, bool, error) {
	if err := l.beginUse(); err != nil {
		return Message{}, false, err
	}
	defer l.endUse()
	if err := ctx.Err(); err != nil {
		return Message{}, false, err
	}
	prefixScratch := borrowKeyScratch()
	defer releaseKeyScratch(prefixScratch)
	var prefix []byte
	if l.appendKeyCache != nil && len(l.appendKeyCache.rowPrefix) > 0 {
		prefix = l.appendKeyCache.rowPrefix
	} else {
		prefix = appendMessageTableKey(prefixScratch[:0], l.key, keycodec.SpaceRow)
	}
	endScratch := borrowKeyScratch()
	defer releaseKeyScratch(endScratch)
	end := appendPrefixEnd(endScratch[:0], prefix)
	var (
		foundMsg Message
		found    bool
	)
	err := l.db.engine.ViewIter(prefix, end, func(iter *engine.Iter) error {
		for ok := iter.Last(); ok; ok = iter.Prev() {
			if err := ctx.Err(); err != nil {
				return err
			}
			seq, familyID, ok := decodeMessageRowKeyWithPrefix(prefix, iter.KeyView())
			if !ok {
				continue
			}
			if seq <= visibleAfterSeq {
				return nil
			}
			if familyID != messageHeaderFamilyID {
				continue
			}
			row, ok, err := l.getRowBySeq(ctx, seq)
			if err != nil {
				return err
			}
			if ok {
				foundMsg = messageFromRow(row)
				found = true
				return nil
			}
		}
		return iter.Error()
	})
	if err != nil {
		return Message{}, false, err
	}
	return foundMsg, found, nil
}

func (l *ChannelLog) readForward(ctx context.Context, fromSeq uint64, maxSeq uint64, opts ReadOptions) ([]Message, error) {
	return readMessagesRaw(ctx, l.db, l.key, fromSeq, maxSeq, opts)
}

func readMessagesRaw(ctx context.Context, db *MessageDB, channelKey ChannelKey, fromSeq uint64, maxSeq uint64, opts ReadOptions) ([]Message, error) {
	messages := make([]Message, 0, boundedCapacity(16, opts.Limit))
	if err := scanMessageRowsForwardRaw(ctx, db, channelKey, nil, "", fromSeq, maxSeq, opts, func(row messageRow) bool {
		messages = append(messages, ownedMessageFromRow(row))
		return true
	}); err != nil {
		return nil, err
	}
	return messages, nil
}

func (l *ChannelLog) getRowBySeq(ctx context.Context, seq uint64) (messageRow, bool, error) {
	if err := ctx.Err(); err != nil {
		return messageRow{}, false, err
	}
	if l == nil || l.db == nil || l.db.engine == nil {
		return messageRow{}, false, dberrors.ErrClosed
	}
	if seq == 0 {
		return messageRow{}, false, dberrors.ErrInvalidArgument
	}
	var rowPrefix []byte
	if l.appendKeyCache != nil {
		rowPrefix = l.appendKeyCache.rowPrefix
	}
	return getMessageRowBySeqWithPrefix(ctx, l.db, l.key, rowPrefix, seq)
}

func appendReadMessage(messages []Message, totalBytes int, msg Message, opts ReadOptions) ([]Message, int, bool) {
	payloadBytes := len(msg.Payload) + len(msg.PublicationMetadata)
	if opts.MaxBytes > 0 && len(messages) > 0 && totalBytes+payloadBytes > opts.MaxBytes {
		return messages, totalBytes, true
	}
	messages = append(messages, msg)
	totalBytes += payloadBytes
	if opts.Limit > 0 && len(messages) >= opts.Limit {
		return messages, totalBytes, true
	}
	return messages, totalBytes, false
}

func messageFromRow(row messageRow) Message {
	return Message{
		RedDot:              row.FramerFlags&2 != 0,
		Expire:              uint32(row.Expire),
		MessageSeq:          row.MessageSeq,
		MessageID:           row.MessageID,
		ChannelID:           row.ChannelID,
		ChannelType:         row.ChannelType,
		ClientMsgNo:         row.ClientMsgNo,
		FromUID:             row.FromUID,
		PayloadHash:         row.PayloadHash,
		Payload:             append([]byte(nil), row.Payload...),
		PublicationMetadata: append([]byte(nil), row.PublicationMetadata...),
		ServerTimestampMS:   row.ServerTimestampMS,
	}
}

func validateMaterializedMessageRow(row messageRow) error {
	if row.MessageID == 0 {
		return dberrors.ErrCorruptValue
	}
	if row.PayloadHash != hashPayload(row.Payload) {
		return fmt.Errorf("%w: payload hash mismatch at seq %d", dberrors.ErrCorruptState, row.MessageSeq)
	}
	return nil
}

func boundedCapacity(defaultCapacity int, limit int) int {
	if limit > 0 && limit < defaultCapacity {
		return limit
	}
	return defaultCapacity
}
