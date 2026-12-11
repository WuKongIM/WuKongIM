package message

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"sync"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/keycodec"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
)

const (
	reverseForwardFastPathSmallLimit = 8
	reverseForwardFastPathMaxLimit   = 64
)

// reverseForwardScratch holds bounded reusable state for the contiguous forward
// tail fast path so wide 200-channel batches avoid per-channel stack zeroing
// and sync.Pool churn. Two size classes keep small tail scans (<= 8 rows)
// L1-resident (~1.8 KiB) while supporting up to 64-row scans.
type reverseForwardScratch struct {
	rows      []messageRow
	cmnStarts []int
	cmnEnds   []int
	cmnBuf    []byte
	large     bool
}

var (
	reverseForwardSmallScratchPool = sync.Pool{
		New: func() any {
			return &reverseForwardScratch{
				rows:      make([]messageRow, reverseForwardFastPathSmallLimit),
				cmnStarts: make([]int, reverseForwardFastPathSmallLimit),
				cmnEnds:   make([]int, reverseForwardFastPathSmallLimit),
				cmnBuf:    make([]byte, 0, 512),
			}
		},
	}
	reverseForwardLargeScratchPool = sync.Pool{
		New: func() any {
			return &reverseForwardScratch{
				rows:      make([]messageRow, reverseForwardFastPathMaxLimit),
				cmnStarts: make([]int, reverseForwardFastPathMaxLimit),
				cmnEnds:   make([]int, reverseForwardFastPathMaxLimit),
				cmnBuf:    make([]byte, 0, 2048),
				large:     true,
			}
		},
	}
)

func borrowReverseForwardScratch(spanCount int) *reverseForwardScratch {
	var s *reverseForwardScratch
	if spanCount <= reverseForwardFastPathSmallLimit {
		s = reverseForwardSmallScratchPool.Get().(*reverseForwardScratch)
	} else {
		s = reverseForwardLargeScratchPool.Get().(*reverseForwardScratch)
	}
	s.cmnBuf = s.cmnBuf[:0]
	return s
}

func releaseReverseForwardScratch(s *reverseForwardScratch) {
	if s == nil {
		return
	}
	if s.large {
		if cap(s.cmnBuf) > 16<<10 {
			s.cmnBuf = make([]byte, 0, 2048)
		} else {
			s.cmnBuf = s.cmnBuf[:0]
		}
		reverseForwardLargeScratchPool.Put(s)
		return
	}
	if cap(s.cmnBuf) > 4<<10 {
		s.cmnBuf = make([]byte, 0, 512)
	} else {
		s.cmnBuf = s.cmnBuf[:0]
	}
	reverseForwardSmallScratchPool.Put(s)
}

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
	return ownedMessageFromRow(row), true, nil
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
	var rowPrefix []byte
	if l.appendKeyCache != nil {
		rowPrefix = l.appendKeyCache.rowPrefix
	}
	messages := make([]Message, 0, boundedCapacity(16, opts.Limit))
	var (
		strPool stringChunkPool
	)
	assignCMN := func(idx int, s string) {
		messages[idx].ClientMsgNo = s
	}
	err := scanMessageRowsReverseRawDeferred(ctx, l.db, l.key, rowPrefix, l.id.ID, fromSeq, 0, opts, func(row messageRow, rawCMN []byte) bool {
		idx := len(messages)
		messages = append(messages, ownedMessageFromRow(row))
		if len(rawCMN) > 0 {
			strPool.add(idx, rawCMN, assignCMN)
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	strPool.flush(assignCMN)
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

func scanMessageRowsReverseRawDeferred(
	ctx context.Context,
	db *MessageDB,
	channelKey ChannelKey,
	cachedRowPrefix []byte,
	expectedChannelID string,
	fromSeq uint64,
	minSeq uint64,
	opts ReadOptions,
	emit func(messageRow, []byte) bool,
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
	if opts.Limit == 1 && fromSeq > 0 && fromSeq < math.MaxUint64 {
		row, found, err := getMessageRowBySeqWithPrefixExpected(ctx, db, channelKey, cachedRowPrefix, expectedChannelID, fromSeq)
		if err != nil {
			return err
		}
		if found {
			emit(row, nil)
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
	lease := readpool.FromContext(ctx)
	var (
		senders   senderCache
		byteArena = readByteArena{Arena: readpool.NewArena(lease, 0)}
	)
	var arenaPtr *readByteArena
	if opts.Limit != 1 || lease != nil {
		arenaPtr = &byteArena
	}
	return db.engine.ViewIter(start, end, func(iter *engine.Iter) error {
		return scanMessageRowsReverseWithIterArena(ctx, iter, prefix, expectedChannelID, &senders, arenaPtr, fromSeq, minSeq, opts, true, emit)
	})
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
	lease := readpool.FromContext(ctx)
	var (
		senders   senderCache
		byteArena = readByteArena{Arena: readpool.NewArena(lease, 0)}
	)
	var arenaPtr *readByteArena
	if opts.Limit != 1 || lease != nil {
		arenaPtr = &byteArena
	}
	return db.engine.ViewIter(start, end, func(iter *engine.Iter) error {
		return scanMessageRowsReverseWithIterArena(ctx, iter, prefix, expectedChannelID, &senders, arenaPtr, fromSeq, minSeq, opts, false, func(row messageRow, _ []byte) bool {
			return emit(row)
		})
	})
}

func scanMessageRowsReverseWithSharedIter(
	ctx context.Context,
	iter *engine.Iter,
	channelKey ChannelKey,
	cachedRowPrefix []byte,
	expectedChannelID string,
	senders *senderCache,
	byteArena *readByteArena,
	fromSeq uint64,
	minSeq uint64,
	opts ReadOptions,
	startBuf *[keyScratchBufSize]byte,
	endBuf *[keyScratchBufSize]byte,
	deferCMN bool,
	emit func(messageRow, []byte) bool,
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
	return scanMessageRowsReverseWithIterArena(ctx, iter, prefix, expectedChannelID, senders, byteArena, fromSeq, minSeq, opts, deferCMN, emit)
}

func scanMessageRowsReverseWithIterArena(
	ctx context.Context,
	iter *engine.Iter,
	prefix []byte,
	expectedChannelID string,
	senders *senderCache,
	byteArena *readByteArena,
	fromSeq uint64,
	minSeq uint64,
	opts ReadOptions,
	deferCMN bool,
	emit func(messageRow, []byte) bool,
) error {
	if handled, err := tryScanMessageRowsReverseForward(ctx, iter, prefix, expectedChannelID, senders, byteArena, fromSeq, minSeq, opts, 0, nil, nil, deferCMN, emit); handled {
		return err
	}
	var (
		emitted    int
		totalBytes int
	)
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
		rawCMN, err := decodeMessageHeaderFast(key, value, &row, expectedChannelID, "", senders, byteArena, deferCMN)
		if err != nil {
			return err
		}
		if err := validateMaterializedMessageRow(row); err != nil {
			return err
		}
		if opts.MaxBytes > 0 && emitted > 0 && totalBytes+len(row.Payload)+len(row.PublicationMetadata) > opts.MaxBytes {
			break
		}
		emitted++
		totalBytes += len(row.Payload) + len(row.PublicationMetadata)
		if !emit(row, rawCMN) {
			break
		}
		if opts.Limit > 0 && emitted >= opts.Limit {
			break
		}
	}
	return iter.Error()
}

// tryScanMessageRowsReverseForward serves bounded reverse scans (Limit <= 64)
// using forward SeekGE/Next over the contiguous tail [probeStart..fromSeq] to
// avoid Pebble's reverse-iterator findPrevEntry/LazyValue.Clone copies. Whenever
// a gap, byte-limit cutoff, or corruption precedence ambiguity is encountered it
// returns (false, nil) before emitting anything so the caller falls back to
// exact reverse iteration with identical semantics.
func tryScanMessageRowsReverseForward(
	ctx context.Context,
	iter *engine.Iter,
	prefix []byte,
	expectedChannelID string,
	senders *senderCache,
	byteArena *readByteArena,
	fromSeq uint64,
	minSeq uint64,
	opts ReadOptions,
	maxBatchRemaining int,
	seekBuf *[keyScratchBufSize]byte,
	scratch *reverseForwardScratch,
	deferCMN bool,
	emit func(messageRow, []byte) bool,
) (bool, error) {
	if opts.Limit <= 0 || opts.Limit > reverseForwardFastPathMaxLimit || fromSeq == 0 || fromSeq == math.MaxUint64 {
		return false, nil
	}
	if minSeq > 0 && fromSeq < minSeq {
		return false, nil
	}
	effectiveMin := uint64(1)
	if minSeq > effectiveMin {
		effectiveMin = minSeq
	}
	probeStart := effectiveMin
	if fromSeq >= uint64(opts.Limit) {
		if cand := fromSeq - uint64(opts.Limit) + 1; cand > probeStart {
			probeStart = cand
		}
	}
	spanCount := int(fromSeq - probeStart + 1)
	if spanCount <= 0 || spanCount > reverseForwardFastPathMaxLimit {
		return false, nil
	}

	if seekBuf == nil {
		seekBuf = borrowKeyScratch()
		defer releaseKeyScratch(seekBuf)
	}
	seekKey := append(seekBuf[:0], prefix...)
	seekKey = keycodec.AppendUint64(seekKey, probeStart)
	seekKey = keycodec.AppendUint16(seekKey, messageHeaderFamilyID)

	if spanCount == 1 {
		if err := ctx.Err(); err != nil {
			return true, err
		}
		if !iter.SeekGE(seekKey) {
			if err := iter.Error(); err != nil {
				return true, err
			}
			if probeStart <= effectiveMin && minSeq == 0 {
				return true, nil
			}
			return false, nil
		}
		key := iter.KeyView()
		if !bytes.Equal(key, seekKey) {
			if probeStart <= effectiveMin && minSeq == 0 {
				return true, nil
			}
			return false, nil
		}
		value, err := iter.ValueView()
		if err != nil {
			return true, err
		}
		if maxBatchRemaining > 0 && len(value) > maxBatchRemaining {
			return false, nil
		}
		row := messageRow{MessageSeq: fromSeq}
		rawCMN, err := decodeMessageHeaderFast(key, value, &row, expectedChannelID, "", senders, byteArena, deferCMN)
		if err != nil {
			return true, err
		}
		if err := validateMaterializedMessageRow(row); err != nil {
			return true, err
		}
		emit(row, rawCMN)
		return true, nil
	}

	ownScratch := false
	if scratch == nil || len(scratch.rows) < spanCount {
		scratch = borrowReverseForwardScratch(spanCount)
		ownScratch = true
	}
	var (
		count        int
		totalRawVal  int
		totalPayload int
	)
	cmnBuf := scratch.cmnBuf[:0]
	cleanup := func() {
		clear(scratch.rows[:count])
		scratch.cmnBuf = cmnBuf[:0]
		if ownScratch {
			releaseReverseForwardScratch(scratch)
		}
	}
	for ok := iter.SeekGE(seekKey); ok; ok = iter.Next() {
		if err := ctx.Err(); err != nil {
			cleanup()
			return true, err
		}
		key := iter.KeyView()
		seq, familyID, matched := decodeMessageRowKeyWithPrefix(prefix, key)
		if !matched || seq > fromSeq {
			break
		}
		if familyID != messageHeaderFamilyID {
			continue
		}
		if count >= spanCount {
			cleanup()
			return false, nil
		}
		value, err := iter.ValueView()
		if err != nil {
			cleanup()
			return true, err
		}
		if (opts.MaxBytes > 0 && totalRawVal+len(value) > opts.MaxBytes) ||
			(maxBatchRemaining > 0 && totalRawVal+len(value) > maxBatchRemaining) {
			cleanup()
			return false, nil
		}
		totalRawVal += len(value)
		row := messageRow{MessageSeq: seq}
		rawCMN, err := decodeMessageHeaderFast(key, value, &row, expectedChannelID, "", senders, byteArena, deferCMN)
		if err != nil {
			cleanup()
			if opts.MaxBytes > 0 || maxBatchRemaining > 0 {
				return false, nil
			}
			return true, err
		}
		if err := validateMaterializedMessageRow(row); err != nil {
			cleanup()
			if opts.MaxBytes > 0 || maxBatchRemaining > 0 {
				return false, nil
			}
			return true, err
		}
		totalPayload += len(row.Payload) + len(row.PublicationMetadata)
		if (opts.MaxBytes > 0 && count > 0 && totalPayload > opts.MaxBytes) ||
			(maxBatchRemaining > 0 && totalPayload > maxBatchRemaining) {
			cleanup()
			return false, nil
		}
		scratch.rows[count] = row
		if deferCMN && len(rawCMN) > 0 {
			scratch.cmnStarts[count] = len(cmnBuf)
			cmnBuf = append(cmnBuf, rawCMN...)
			scratch.cmnEnds[count] = len(cmnBuf)
		} else {
			scratch.cmnStarts[count] = 0
			scratch.cmnEnds[count] = 0
		}
		count++
		// Reached the exact upper bound; stop immediately without an extra iter.Next().
		if seq == fromSeq {
			break
		}
	}
	if err := iter.Error(); err != nil {
		cleanup()
		return true, err
	}
	if count == 0 && minSeq > 0 {
		// Preserve exact NextSeq fallback when rows below minSeq exist.
		cleanup()
		return false, nil
	}
	if count != spanCount && probeStart > effectiveMin {
		// Gap inside [probeStart..fromSeq] with possible older rows below probeStart.
		cleanup()
		return false, nil
	}
	for k := count - 1; k >= 0; k-- {
		var cmn []byte
		if deferCMN && scratch.cmnEnds[k] > scratch.cmnStarts[k] {
			cmn = cmnBuf[scratch.cmnStarts[k]:scratch.cmnEnds[k]]
		}
		if !emit(scratch.rows[k], cmn) {
			break
		}
	}
	cleanup()
	return true, nil
}

// scanMessageRowsForwardRawDeferred streams ascending-ordered message rows and
// returns deferred raw ClientMsgNo bytes so callers building a message slice
// can pack ClientMsgNo strings into a single immutable string chunk.
func scanMessageRowsForwardRawDeferred(
	ctx context.Context,
	db *MessageDB,
	channelKey ChannelKey,
	cachedRowPrefix []byte,
	expectedChannelID string,
	fromSeq uint64,
	maxSeq uint64,
	opts ReadOptions,
	emit func(messageRow, []byte) bool,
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
	lease := readpool.FromContext(ctx)
	var (
		senders   senderCache
		byteArena = readByteArena{Arena: readpool.NewArena(lease, 0)}
	)
	var arenaPtr *readByteArena
	if opts.Limit != 1 || lease != nil {
		arenaPtr = &byteArena
	}
	return db.engine.ViewIter(start, end, func(iter *engine.Iter) error {
		return scanMessageRowsForwardWithIterArena(ctx, iter, prefix, expectedChannelID, &senders, arenaPtr, maxSeq, opts, true, emit)
	})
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
	lease := readpool.FromContext(ctx)
	var (
		senders   senderCache
		byteArena = readByteArena{Arena: readpool.NewArena(lease, 0)}
	)
	var arenaPtr *readByteArena
	if opts.Limit != 1 || lease != nil {
		arenaPtr = &byteArena
	}
	return db.engine.ViewIter(start, end, func(iter *engine.Iter) error {
		return scanMessageRowsForwardWithIterArena(ctx, iter, prefix, expectedChannelID, &senders, arenaPtr, maxSeq, opts, false, func(row messageRow, _ []byte) bool {
			return emit(row)
		})
	})
}

func scanMessageRowsForwardWithSharedIter(
	ctx context.Context,
	iter *engine.Iter,
	channelKey ChannelKey,
	cachedRowPrefix []byte,
	expectedChannelID string,
	senders *senderCache,
	byteArena *readByteArena,
	fromSeq uint64,
	maxSeq uint64,
	opts ReadOptions,
	startBuf *[keyScratchBufSize]byte,
	endBuf *[keyScratchBufSize]byte,
	deferCMN bool,
	emit func(messageRow, []byte) bool,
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
	return scanMessageRowsForwardWithIterArena(ctx, iter, prefix, expectedChannelID, senders, byteArena, maxSeq, opts, deferCMN, emit)
}

func scanMessageRowsForwardWithIterArena(
	ctx context.Context,
	iter *engine.Iter,
	prefix []byte,
	expectedChannelID string,
	senders *senderCache,
	byteArena *readByteArena,
	maxSeq uint64,
	opts ReadOptions,
	deferCMN bool,
	emit func(messageRow, []byte) bool,
) error {
	var (
		emitted    int
		totalBytes int
		current    messageRow
		currentCMN []byte
		cmnScratch [128]byte
		currentSeq uint64
		haveRow    bool
		haveHeader bool
	)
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
		rawCMN := currentCMN
		haveRow = false
		haveHeader = false
		current = messageRow{}
		currentCMN = nil
		currentSeq = 0
		if !emit(row, rawCMN) {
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
			rawCMN, err := decodeMessageHeaderFast(storageKey, value, &current, expectedChannelID, "", senders, byteArena, deferCMN)
			if err != nil {
				return err
			}
			// Copy deferred ClientMsgNo into stack scratch because flush happens
			// after iter advances to the next key (invalidating ValueView).
			if len(rawCMN) > 0 {
				if len(rawCMN) <= len(cmnScratch) {
					currentCMN = append(cmnScratch[:0], rawCMN...)
				} else {
					current.ClientMsgNo = string(rawCMN)
					currentCMN = nil
				}
			}
			haveHeader = true
		}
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
	lease := readpool.FromContext(ctx)
	var (
		foundMsg  Message
		found     bool
		byteArena = readByteArena{Arena: readpool.NewArena(lease, 0)}
	)
	var arenaPtr *readByteArena
	if lease != nil {
		arenaPtr = &byteArena
	}
	err := l.db.engine.ViewIter(prefix, end, func(iter *engine.Iter) error {
		for ok := iter.Last(); ok; ok = iter.Prev() {
			if err := ctx.Err(); err != nil {
				return err
			}
			key := iter.KeyView()
			seq, familyID, ok := decodeMessageRowKeyWithPrefix(prefix, key)
			if !ok {
				continue
			}
			if seq <= visibleAfterSeq {
				return nil
			}
			if familyID != messageHeaderFamilyID {
				continue
			}
			value, err := iter.ValueView()
			if err != nil {
				return err
			}
			row := messageRow{MessageSeq: seq}
			if _, err := decodeMessageHeaderFast(key, value, &row, l.id.ID, "", nil, arenaPtr, false); err != nil {
				return err
			}
			if err := validateMaterializedMessageRow(row); err != nil {
				return err
			}
			foundMsg = ownedMessageFromRow(row)
			found = true
			return nil
		}
		return iter.Error()
	})
	if err != nil {
		return Message{}, false, err
	}
	return foundMsg, found, nil
}

func (l *ChannelLog) readForward(ctx context.Context, fromSeq uint64, maxSeq uint64, opts ReadOptions) ([]Message, error) {
	var rowPrefix []byte
	if l.appendKeyCache != nil {
		rowPrefix = l.appendKeyCache.rowPrefix
	}
	return readMessagesRawWithHints(ctx, l.db, l.key, rowPrefix, l.id.ID, fromSeq, maxSeq, opts)
}

func readMessagesRaw(ctx context.Context, db *MessageDB, channelKey ChannelKey, fromSeq uint64, maxSeq uint64, opts ReadOptions) ([]Message, error) {
	return readMessagesRawWithHints(ctx, db, channelKey, nil, "", fromSeq, maxSeq, opts)
}

func readMessagesRawWithHints(ctx context.Context, db *MessageDB, channelKey ChannelKey, cachedRowPrefix []byte, expectedChannelID string, fromSeq uint64, maxSeq uint64, opts ReadOptions) ([]Message, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if db == nil || db.engine == nil {
		return nil, dberrors.ErrClosed
	}
	if fromSeq == 0 {
		fromSeq = 1
	}
	if maxSeq > 0 && fromSeq > maxSeq {
		return []Message{}, nil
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

	messages := make([]Message, 0, boundedCapacity(16, opts.Limit))
	var (
		senders   senderCache
		byteArena = newReadByteArena(ctx, 0)
		strPool   stringChunkPool
	)
	assignCMN := func(idx int, s string) {
		messages[idx].ClientMsgNo = s
	}
	if err := db.engine.ViewIter(start, end, func(iter *engine.Iter) error {
		return scanMessageRowsForwardWithIterArena(ctx, iter, prefix, expectedChannelID, &senders, &byteArena, maxSeq, opts, true, func(row messageRow, rawCMN []byte) bool {
			idx := len(messages)
			messages = append(messages, ownedMessageFromRow(row))
			if len(rawCMN) > 0 {
				strPool.add(idx, rawCMN, assignCMN)
			}
			return true
		})
	}); err != nil {
		return nil, err
	}
	strPool.flush(assignCMN)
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
	if limit > 0 {
		if limit > 256 {
			return 256
		}
		return limit
	}
	return defaultCapacity
}
