package message

import (
	"context"
	"encoding/binary"
	"fmt"
	"sync"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
)

// Append assigns contiguous sequences and durably writes primary message rows.
func (l *ChannelLog) Append(ctx context.Context, records []Record, opts AppendOptions) (AppendResult, error) {
	if err := l.beginUse(); err != nil {
		return AppendResult{}, err
	}
	defer l.endUse()
	if err := ctx.Err(); err != nil {
		return AppendResult{}, err
	}
	l.appendMu.Lock()
	defer l.appendMu.Unlock()

	batch := l.db.engine.NewBatch()
	defer batch.Close()

	var result AppendResult
	var err error
	if l.db.mqttStorage != nil {
		var rows []messageRow
		rows, result, err = l.prepareAppendRowsLocked(ctx, records, opts)
		if err == nil && result.Count > 0 {
			_, _, err = l.prepareMQTTStorage(ctx, rows, nil)
		}
		if err == nil {
			err = l.stageMessageRows(ctx, batch, rows)
		}
	} else {
		result, err = l.prepareAndStageAppendLocked(ctx, batch, records, opts)
	}
	if err != nil || result.Count == 0 {
		return AppendResult{}, err
	}
	if err := l.stageCatalogForAppend(batch, result.BaseSeq); err != nil {
		return AppendResult{}, err
	}
	batch.MarkTracked()
	if err := batch.Commit(true); err != nil {
		return AppendResult{}, err
	}
	l.publishAppendLocked(result)
	return result, nil
}

func (l *ChannelLog) prepareAndStageAppendLocked(ctx context.Context, batch *engine.Batch, records []Record, opts AppendOptions) (AppendResult, error) {
	stager := nonBusinessStager{entry: l.channelEntry, batch: batch, ctx: ctx}
	return l.walkAppendRowsLocked(ctx, records, opts, func(row messageRow, cache *appendKeyCache) error {
		return stager.stage(row, cache)
	})
}

func (l *ChannelLog) prepareAppendRowsLocked(ctx context.Context, records []Record, opts AppendOptions) ([]messageRow, AppendResult, error) {
	var rows []messageRow
	result, err := l.walkAppendRowsLocked(ctx, records, opts, func(row messageRow, _ *appendKeyCache) error {
		if rows == nil {
			rows = make([]messageRow, 0, len(records))
		}
		rows = append(rows, row)
		return nil
	})
	if err != nil {
		return nil, AppendResult{}, err
	}
	return rows, result, nil
}

func (l *ChannelLog) walkAppendRowsLocked(ctx context.Context, records []Record, opts AppendOptions, onRow func(messageRow, *appendKeyCache) error) (AppendResult, error) {
	if opts.Mode != AppendStrict && opts.Mode != AppendServerAllocatedMessageID && opts.Mode != AppendTrustedContiguous {
		return AppendResult{}, dberrors.ErrInvalidArgument
	}
	leo, err := l.loadLEOLocked(ctx)
	if err != nil {
		return AppendResult{}, err
	}
	expectedBaseSeq := leo + 1
	if opts.BaseSeq != 0 && opts.BaseSeq != expectedBaseSeq {
		return AppendResult{}, fmt.Errorf("%w: base seq %d does not match leo %d", dberrors.ErrConflict, opts.BaseSeq, leo)
	}
	if len(records) == 0 {
		return AppendResult{}, nil
	}
	baseSeq := expectedBaseSeq
	if opts.BaseSeq != 0 {
		baseSeq = opts.BaseSeq
	}
	seen := newAppendValidationSeen(len(records))
	cache := l.appendKeyCache
	scratch := acquireAppendValidationScratch()
	defer releaseAppendValidationScratch(scratch)
	lastSeq := baseSeq - 1
	defaultServerTimestampMS := time.Now().UnixMilli()
	for i, record := range records {
		if err := ctx.Err(); err != nil {
			return AppendResult{}, err
		}
		seq := baseSeq + uint64(i)
		row := normalizeMessageRow(l.recordToRow(seq, record, defaultServerTimestampMS))
		if err := l.validateAppendRow(ctx, row, &seen, opts.Mode, cache, scratch); err != nil {
			return AppendResult{}, err
		}
		if onRow != nil {
			if err := onRow(row, cache); err != nil {
				return AppendResult{}, err
			}
		}
		lastSeq = seq
	}
	return AppendResult{
		BaseSeq: baseSeq,
		LastSeq: lastSeq,
		Count:   len(records),
	}, nil
}

func (l *ChannelLog) publishAppendLocked(result AppendResult) {
	if result.Count == 0 {
		return
	}
	l.leo.Store(result.LastSeq)
	l.loaded.Store(true)
	l.clearDurableProposalTailLocked()
}

func (l *channelEntry) stageMessageRows(ctx context.Context, batch *engine.Batch, rows []messageRow) error {
	cache := l.appendKeyCache
	stager := nonBusinessStager{entry: l, batch: batch, ctx: ctx}
	for _, row := range rows {
		if err := stager.stage(row, cache); err != nil {
			return err
		}
	}
	return nil
}

func (l *channelEntry) stageMessageRow(batch *engine.Batch, row messageRow, cache *appendKeyCache) error {
	identity, err := rowIdempotencyKey(row.FromUID, row.ClientMsgNo, row.PublicationMetadata)
	if err != nil {
		return err
	}
	if err := l.stageMessageHeaderRow(batch, row, cache); err != nil {
		return err
	}
	if err := l.stageGlobalMessageIDIndexRow(batch, row); err != nil {
		return err
	}
	if row.ClientMsgNo != "" && (row.FromUID == "" || identity.ServerWillKey != "") {
		if err := l.stageClientMsgNoIndexRow(batch, row, cache); err != nil {
			return err
		}
	}
	if identity.ServerWillKey != "" {
		if err := l.stageWillReceipt(batch, row, identity); err != nil {
			return err
		}
		value, err := encodeIdempotencyIndexValue(row)
		if err != nil {
			return err
		}
		if err := batch.Set(encodeMessageWillIdempotencyIndexKey(l.key, row.FromUID, identity.ServerWillKey), value); err != nil {
			return err
		}
	} else if row.FromUID != "" && row.ClientMsgNo != "" {
		if err := l.stageIdempotencyIndexRow(batch, row, cache); err != nil {
			return err
		}
	}
	// SyncOnce records belong to CMD discovery and must not affect ordinary
	// conversation badge arithmetic.
	if row.FromUID != "" && row.FramerFlags&4 == 0 {
		if err := l.stageSenderSeqIndexRow(batch, row, cache); err != nil {
			return err
		}
	}
	return nil
}

func (l *channelEntry) stageGlobalMessageIDIndexRow(batch *engine.Batch, row messageRow) error {
	if len(l.key) > maxAppendKeyStringLen {
		return batch.Set(encodeGlobalMessageIDIndexKey(row.MessageID), encodeGlobalMessageIDIndexValue(l.key, row.MessageSeq))
	}
	prefix := globalMessageIDIndexPrefixBytes
	return batch.SetDeferred(len(prefix)+8, 2+len(l.key)+8, func(key, value []byte) error {
		copy(key, prefix)
		binary.BigEndian.PutUint64(key[len(prefix):], row.MessageID)
		binary.BigEndian.PutUint16(value[:2], uint16(len(l.key)))
		copy(value[2:2+len(l.key)], l.key)
		binary.BigEndian.PutUint64(value[2+len(l.key):], row.MessageSeq)
		return nil
	})
}

func (l *channelEntry) stageMessageHeaderRow(batch *engine.Batch, row messageRow, cache *appendKeyCache) error {
	return batch.SetDeferred(cache.messageRowKeyLen(), encodedMessageHeaderLen(row), func(key, value []byte) error {
		cache.writeMessageRowKey(key, row.MessageSeq, messageHeaderFamilyID)
		return encodeMessageHeaderTo(value, key, row)
	})
}

func (l *channelEntry) stageClientMsgNoIndexRow(batch *engine.Batch, row messageRow, cache *appendKeyCache) error {
	return batch.SetDeferred(cache.clientMsgNoIndexKeyLen(row.ClientMsgNo), messageIDIndexValueLen, func(key, value []byte) error {
		cache.writeClientMsgNoIndexKey(key, row.ClientMsgNo, row.MessageSeq)
		writeMessageIDIndexValue(value, row.MessageSeq)
		return nil
	})
}

func (l *channelEntry) stageIdempotencyIndexRow(batch *engine.Batch, row messageRow, cache *appendKeyCache) error {
	return batch.SetDeferred(cache.idempotencyIndexKeyLen(row.FromUID, row.ClientMsgNo), idempotencyIndexValueLen, func(key, value []byte) error {
		cache.writeIdempotencyIndexKey(key, row.FromUID, row.ClientMsgNo)
		return writeIdempotencyIndexValue(value, row)
	})
}

func (l *channelEntry) stageSenderSeqIndexRow(batch *engine.Batch, row messageRow, cache *appendKeyCache) error {
	return batch.SetDeferred(cache.senderSeqIndexKeyLen(row.FromUID), messageIDIndexValueLen, func(key, value []byte) error {
		cache.writeSenderSeqIndexKey(key, row.FromUID, row.MessageSeq)
		writeMessageIDIndexValue(value, row.MessageID)
		return nil
	})
}

// appendValidationSeen tracks in-batch duplicate keys during one append.
// Small batches (<= 8 records per channel) stay completely on the stack without
// map allocations before spilling to hash maps for larger spans.
type appendValidationSeen struct {
	messageIDs          map[uint64]struct{}
	inlineMessageIDs    [8]uint64
	inlineMessageCount  int
	idempotencyKeys     map[IdempotencyKey]struct{}
	inlineIdempKeys     [8]IdempotencyKey
	inlineIdempCount    int
	idempotencyCapacity int
}

func newAppendValidationSeen(recordCount int) appendValidationSeen {
	return appendValidationSeen{
		idempotencyCapacity: recordCount,
	}
}

func (s *appendValidationSeen) rememberMessageID(messageID uint64) bool {
	if s.messageIDs == nil {
		for i := 0; i < s.inlineMessageCount; i++ {
			if s.inlineMessageIDs[i] == messageID {
				return true
			}
		}
		if s.inlineMessageCount < len(s.inlineMessageIDs) {
			s.inlineMessageIDs[s.inlineMessageCount] = messageID
			s.inlineMessageCount++
			return false
		}
		capHint := max(s.idempotencyCapacity, len(s.inlineMessageIDs)*2)
		s.messageIDs = make(map[uint64]struct{}, capHint)
		for i := 0; i < s.inlineMessageCount; i++ {
			s.messageIDs[s.inlineMessageIDs[i]] = struct{}{}
		}
	}
	if _, ok := s.messageIDs[messageID]; ok {
		return true
	}
	s.messageIDs[messageID] = struct{}{}
	return false
}

func (s *appendValidationSeen) rememberIdempotencyKey(key IdempotencyKey) bool {
	if s.idempotencyKeys == nil {
		for i := 0; i < s.inlineIdempCount; i++ {
			if s.inlineIdempKeys[i] == key {
				return true
			}
		}
		if s.inlineIdempCount < len(s.inlineIdempKeys) {
			s.inlineIdempKeys[s.inlineIdempCount] = key
			s.inlineIdempCount++
			return false
		}
		capHint := max(s.idempotencyCapacity, len(s.inlineIdempKeys)*2)
		s.idempotencyKeys = make(map[IdempotencyKey]struct{}, capHint)
		for i := 0; i < s.inlineIdempCount; i++ {
			s.idempotencyKeys[s.inlineIdempKeys[i]] = struct{}{}
		}
	}
	if _, ok := s.idempotencyKeys[key]; ok {
		return true
	}
	s.idempotencyKeys[key] = struct{}{}
	return false
}

const maxPooledValidationKeyCap = 4096

type appendValidationScratch struct {
	globalMessageIDKey  []byte
	idempotencyIndexKey []byte
	globalIDBuf         [32]byte
	idempBuf            [256]byte
}

var appendValidationScratchPool = sync.Pool{
	New: func() any {
		return &appendValidationScratch{}
	},
}

func acquireAppendValidationScratch() *appendValidationScratch {
	s := appendValidationScratchPool.Get().(*appendValidationScratch)
	if s.globalMessageIDKey == nil {
		s.globalMessageIDKey = s.globalIDBuf[:0]
	} else {
		s.globalMessageIDKey = s.globalMessageIDKey[:0]
	}
	if s.idempotencyIndexKey == nil {
		s.idempotencyIndexKey = s.idempBuf[:0]
	} else {
		s.idempotencyIndexKey = s.idempotencyIndexKey[:0]
	}
	return s
}

func releaseAppendValidationScratch(s *appendValidationScratch) {
	if s == nil {
		return
	}
	if cap(s.globalMessageIDKey) > maxPooledValidationKeyCap {
		s.globalMessageIDKey = s.globalIDBuf[:0]
	} else if s.globalMessageIDKey != nil {
		s.globalMessageIDKey = s.globalMessageIDKey[:0]
	}
	if cap(s.idempotencyIndexKey) > maxPooledValidationKeyCap {
		s.idempotencyIndexKey = s.idempBuf[:0]
	} else if s.idempotencyIndexKey != nil {
		s.idempotencyIndexKey = s.idempotencyIndexKey[:0]
	}
	appendValidationScratchPool.Put(s)
}

func (l *ChannelLog) validateAppendRow(ctx context.Context, row messageRow, seen *appendValidationSeen, mode AppendMode, cache *appendKeyCache, scratch *appendValidationScratch) error {
	if err := row.validate(); err != nil {
		return err
	}
	if seen.rememberMessageID(row.MessageID) {
		return fmt.Errorf("%w: duplicate message id %d", dberrors.ErrConflict, row.MessageID)
	}
	if mode == AppendStrict {
		if scratch.globalMessageIDKey == nil {
			scratch.globalMessageIDKey = scratch.globalIDBuf[:0]
		}
		scratch.globalMessageIDKey = cache.globalMessageIDIndexKeyTo(scratch.globalMessageIDKey, row.MessageID)
		channelKey, existingSeq, ok, err := l.lookupGlobalMessageIDByKey(ctx, scratch.globalMessageIDKey)
		if err != nil {
			return err
		}
		if ok && (channelKey != l.key || existingSeq != row.MessageSeq) {
			return fmt.Errorf("%w: message id %d already stored at seq %d", dberrors.ErrConflict, row.MessageID, existingSeq)
		}
	}
	if row.FromUID == "" || row.ClientMsgNo == "" {
		return nil
	}
	key, err := rowIdempotencyKey(row.FromUID, row.ClientMsgNo, row.PublicationMetadata)
	if err != nil {
		return err
	}
	if seen.rememberIdempotencyKey(key) {
		return fmt.Errorf("%w: duplicate idempotency key", dberrors.ErrConflict)
	}
	if key.ServerWillKey != "" {
		// Wills use durable point proofs even on followers. They never enter the
		// native negative filter, so reopening cannot mistake them for absent.
		l.db.idempotencyPointReads.Add(1)
		receipt, present, err := loadWillReceipt(l.db.engine, l.key, key)
		if err != nil {
			return err
		}
		if present {
			expected, err := willReceiptFromRow(row)
			if err != nil || receipt != expected {
				return dberrors.ErrConflict
			}
		}
		hit, ok, err := l.lookupIdempotencyByKey(ctx, key, l.idempotencyStorageKey(key))
		if err != nil {
			return err
		}
		if ok && hit.MessageSeq != row.MessageSeq {
			return fmt.Errorf("%w: Will identity already stored at seq %d", dberrors.ErrConflict, hit.MessageSeq)
		}
		return nil
	}
	if scratch.idempotencyIndexKey == nil {
		scratch.idempotencyIndexKey = scratch.idempBuf[:0]
	}
	scratch.idempotencyIndexKey = cache.idempotencyIndexKeyTo(scratch.idempotencyIndexKey, key.FromUID, key.ClientMsgNo)
	if mode == AppendTrustedContiguous {
		// A follower may later become leader without its canonical entry being
		// reclaimed. Keep an already-loaded filter current; adding before the
		// physical commit is safe because false positives only cause a point read.
		if l.idempotencyMembershipLoaded {
			l.idempotencyMembership.add(scratch.idempotencyIndexKey)
		}
		return nil
	}
	if err := l.ensureIdempotencyMembershipLoaded(ctx); err != nil {
		return err
	}
	if !l.idempotencyMembership.checkAndAdd(scratch.idempotencyIndexKey) {
		l.db.idempotencyNegativeFilterSkips.Add(1)
		return nil
	}
	l.db.idempotencyPointReads.Add(1)
	hit, ok, err := l.lookupIdempotencyByKey(ctx, key, scratch.idempotencyIndexKey)
	if err != nil {
		return err
	}
	if ok && hit.MessageSeq != row.MessageSeq {
		return fmt.Errorf("%w: idempotency key already stored at seq %d", dberrors.ErrConflict, hit.MessageSeq)
	}
	return nil
}

func (l *ChannelLog) recordToRow(seq uint64, record Record, defaultServerTimestampMS int64) messageRow {
	serverTimestampMS := record.ServerTimestampMS
	if serverTimestampMS == 0 {
		serverTimestampMS = defaultServerTimestampMS
	}
	row := messageRow{
		MessageSeq:          seq,
		MessageID:           record.ID,
		ClientMsgNo:         record.ClientMsgNo,
		FromUID:             record.FromUID,
		ChannelID:           l.id.ID,
		ChannelType:         l.id.Type,
		Payload:             record.Payload,
		PublicationMetadata: record.PublicationMetadata,
		ServerTimestampMS:   serverTimestampMS,
	}
	if record.SizeBytes > 0 {
		row.PayloadSize = uint64(record.SizeBytes)
	}
	return row
}
