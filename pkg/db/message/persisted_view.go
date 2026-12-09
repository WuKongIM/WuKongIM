package message

import (
	"context"
	"math"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
)

// PersistedChannelView is a stack-allocated, read-only storage view borrowed
// from warm or active channel metadata under db.beginUse(). It never creates
// or revives a mutable channelEntry or caller lease. Callers must call Close.
type PersistedChannelView struct {
	db            *MessageDB
	key           ChannelKey
	keyCache      *appendKeyCache
	leo           uint64
	retention     RetentionState
	hasRetention  bool
	ordinaryEmpty bool
	active        bool
}

// TryOpenPersistedViewBytes borrows a read-only storage view for a warm or
// active channel without acquiring a mutable lease. Returns (zero, false, nil)
// when the channel is cold, retention cache is stale, or non-business rows
// require the full synchronized lease path.
func (db *MessageDB) TryOpenPersistedViewBytes(key []byte, id ChannelID) (PersistedChannelView, bool, error) {
	if db == nil || db.registry == nil {
		return PersistedChannelView{}, false, dberrors.ErrClosed
	}
	if len(key) == 0 {
		return PersistedChannelView{}, false, dberrors.ErrInvalidArgument
	}
	if err := db.beginUse(); err != nil {
		return PersistedChannelView{}, false, err
	}
	retGen, retCacheable := db.retentionReadGeneration()
	ordEpoch := db.ordinaryIndexEpoch.Load()
	r := db.registry
	r.mu.Lock()
	if r.closed || r.closing.Load() || db.engine == nil {
		r.mu.Unlock()
		db.endUse()
		return PersistedChannelView{}, false, dberrors.ErrClosed
	}
	var (
		chanKey       ChannelKey
		keyCache      *appendKeyCache
		loaded        bool
		leo           uint64
		ret           *retentionReadState
		ordinaryEpoch uint64
	)
	if entry := r.entries[ChannelKey(key)]; entry != nil {
		if entry.id != id {
			r.mu.Unlock()
			db.endUse()
			return PersistedChannelView{}, false, dberrors.ErrConflict
		}
		chanKey = entry.key
		keyCache = entry.appendKeyCache
		// Load order pairs with writers: loadLEOLocked stores leo before loaded;
		// nonBusinessStager clears ordinaryIndexProofEpoch before committing leo.
		loaded = entry.loaded.Load()
		leo = entry.leo.Load()
		ordinaryEpoch = entry.ordinaryIndexProofEpoch.Load()
		ret = entry.retentionRead.Load()
	} else if warm := r.warmEntries[ChannelKey(key)]; warm != nil {
		if warm.state.id != id {
			r.removeWarmLocked(warm)
			r.mu.Unlock()
			db.endUse()
			return PersistedChannelView{}, false, nil
		}
		r.warmOrder.moveToBack(warm)
		chanKey = warm.state.key
		keyCache = warm.state.appendKeyCache
		loaded = warm.state.loaded
		leo = warm.state.leo
		ordinaryEpoch = warm.state.ordinaryIndexProofEpoch
		ret = warm.state.retentionRead
	}
	r.mu.Unlock()

	if !loaded || keyCache == nil || !retCacheable || ret == nil || ret.generation != retGen {
		db.endUse()
		return PersistedChannelView{}, false, nil
	}
	if curGen, idle := db.retentionReadGeneration(); !idle || curGen != retGen {
		db.endUse()
		return PersistedChannelView{}, false, nil
	}
	ordinaryEmpty := ordEpoch != 0 && ordinaryEpoch == ordEpoch && db.ordinaryIndexEpoch.Load() == ordEpoch
	if leo > 0 && !ordinaryEmpty {
		db.endUse()
		return PersistedChannelView{}, false, nil
	}
	return PersistedChannelView{
		db:            db,
		key:           chanKey,
		keyCache:      keyCache,
		leo:           leo,
		retention:     ret.state,
		hasRetention:  ret.present,
		ordinaryEmpty: ordinaryEmpty,
		active:        true,
	}, true, nil
}

// Close releases the database operation guard acquired when opening this view.
func (v *PersistedChannelView) Close() {
	if v == nil || !v.active {
		return
	}
	v.active = false
	v.db.endUse()
}

// LEO returns the cached durable log end offset observed when the view opened.
func (v *PersistedChannelView) LEO() uint64 {
	if v == nil || !v.active {
		return 0
	}
	return v.leo
}

// RetentionState returns the cached durable local retention state.
func (v *PersistedChannelView) RetentionState() (RetentionState, bool) {
	if v == nil || !v.active {
		return RetentionState{}, false
	}
	return v.retention, v.hasRetention
}

// GetLastSenderMessageSeq returns the latest indexed sender sequence through throughSeq.
func (v *PersistedChannelView) GetLastSenderMessageSeq(ctx context.Context, fromUID string, throughSeq uint64) (uint64, bool, error) {
	if v == nil || !v.active {
		return 0, false, dberrors.ErrClosed
	}
	var senderSeqPrefix []byte
	if v.keyCache != nil {
		senderSeqPrefix = v.keyCache.senderSeqIndexPrefix
	}
	return getLastSenderMessageSeqWithPrefix(ctx, v.db, v.key, senderSeqPrefix, fromUID, throughSeq)
}

// CountOrdinaryMessages counts ordinary positions in (after, through] using the
// empty-SyncOnce absence proof validated when the view opened.
func (v *PersistedChannelView) CountOrdinaryMessages(ctx context.Context, after, through uint64) (uint64, error) {
	if v == nil || !v.active {
		return 0, dberrors.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if through <= after {
		return 0, nil
	}
	if v.db.engine.IsClosed() {
		return 0, dberrors.ErrClosed
	}
	if !v.ordinaryEmpty {
		return 0, dberrors.ErrInvalidArgument
	}
	return through - after, nil
}

// ReadLastOrdinaryMessage returns the newest ordinary (non-SyncOnce) message in
// [minSeq, fromSeq], transferring owned payload bytes without intermediate slices.
func (v *PersistedChannelView) ReadLastOrdinaryMessage(ctx context.Context, fromSeq, minSeq uint64, maxBytes int) (Message, bool, error) {
	row, found, err := v.readLastOrdinaryRow(ctx, fromSeq, minSeq, maxBytes)
	if err != nil || !found {
		return Message{}, found, err
	}
	return ownedMessageFromRow(row), true, nil
}

// ReadLastOrdinaryChannelMessage returns the newest ordinary compatibility
// message in [minSeq, fromSeq] without intermediate slice allocations.
func (v *PersistedChannelView) ReadLastOrdinaryChannelMessage(ctx context.Context, fromSeq, minSeq uint64, maxBytes int) (channel.Message, bool, error) {
	row, found, err := v.readLastOrdinaryRow(ctx, fromSeq, minSeq, maxBytes)
	if err != nil || !found {
		return channel.Message{}, found, err
	}
	return channelMessageFromOwnedRow(row), true, nil
}

func (v *PersistedChannelView) readLastOrdinaryRow(ctx context.Context, fromSeq, minSeq uint64, maxBytes int) (messageRow, bool, error) {
	if v == nil || !v.active {
		return messageRow{}, false, dberrors.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return messageRow{}, false, err
	}
	if fromSeq == 0 || (minSeq > 0 && fromSeq < minSeq) {
		return messageRow{}, false, nil
	}
	var rowPrefix []byte
	if v.keyCache != nil {
		rowPrefix = v.keyCache.rowPrefix
	}
	// Fast path: check exact tail row first via zero-copy point read.
	if fromSeq < math.MaxUint64 {
		row, found, err := getMessageRowBySeqWithPrefix(ctx, v.db, v.key, rowPrefix, fromSeq)
		if err != nil {
			return messageRow{}, false, err
		}
		if found {
			if row.FramerFlags&4 == 0 {
				return row, true, nil
			}
			if fromSeq <= minSeq || fromSeq == 1 {
				return messageRow{}, false, nil
			}
			fromSeq--
		}
	}
	// Missing bound or SyncOnce tail: fall back to bounded reverse batches.
	for fromSeq > 0 && (minSeq == 0 || fromSeq >= minSeq) {
		rows, err := readMessageRowsReverseRaw(ctx, v.db, v.key, fromSeq, ReadOptions{Limit: 64, MaxBytes: maxBytes})
		if err != nil {
			return messageRow{}, false, err
		}
		if len(rows) == 0 {
			return messageRow{}, false, nil
		}
		var nextSeq uint64
		for _, row := range rows {
			if minSeq > 0 && row.MessageSeq < minSeq {
				return messageRow{}, false, nil
			}
			if row.FramerFlags&4 == 0 {
				return row, true, nil
			}
			if row.MessageSeq == 0 {
				return messageRow{}, false, nil
			}
			nextSeq = row.MessageSeq - 1
		}
		if nextSeq == 0 || nextSeq >= fromSeq || (minSeq > 0 && nextSeq < minSeq) {
			return messageRow{}, false, nil
		}
		fromSeq = nextSeq
	}
	return messageRow{}, false, nil
}

// ownedMessageFromRow transfers a freshly decoded row's owned payload bytes
// without duplicating them a second time.
func ownedMessageFromRow(row messageRow) Message {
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
		Payload:             row.Payload,
		PublicationMetadata: row.PublicationMetadata,
		ServerTimestampMS:   row.ServerTimestampMS,
	}
}

// TryOpenPersistedViewBytes exposes the read-only warm/active view on the
// compatibility Engine without allocating a mutable ChannelStore lease.
func (e *Engine) TryOpenPersistedViewBytes(key []byte, id channel.ChannelID) (PersistedChannelView, bool, error) {
	if e == nil {
		return PersistedChannelView{}, false, channel.ErrClosed
	}
	if len(key) == 0 {
		return PersistedChannelView{}, false, channel.ErrInvalidArgument
	}
	e.mu.Lock()
	db := e.db
	e.mu.Unlock()
	if db == nil {
		return PersistedChannelView{}, false, channel.ErrClosed
	}
	view, ok, err := db.TryOpenPersistedViewBytes(key, ChannelID{ID: id.ID, Type: id.Type})
	if err != nil {
		return PersistedChannelView{}, false, toChannelError(err)
	}
	return view, ok, nil
}
