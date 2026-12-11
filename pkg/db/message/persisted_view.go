package message

import (
	"context"
	"math"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
)

// PersistedChannelView is a stack-allocated, read-only storage view borrowed
// from warm or active channel metadata under db.beginUse(). It never creates
// or revives a mutable channelEntry or caller lease. Callers must call Close.
type PersistedChannelView struct {
	db            *MessageDB
	key           ChannelKey
	channelID     string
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
		channelID:     id.ID,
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
		row, found, err := getMessageRowBySeqWithPrefixExpected(ctx, v.db, v.key, rowPrefix, v.channelID, fromSeq)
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
	// Missing bound or SyncOnce tail: fall back to bounded reverse scan without intermediate slices.
	var (
		foundRow messageRow
		found    bool
	)
	err := scanMessageRowsReverseRaw(ctx, v.db, v.key, rowPrefix, v.channelID, fromSeq, minSeq, ReadOptions{MaxBytes: maxBytes}, func(row messageRow) bool {
		if row.FramerFlags&4 == 0 {
			foundRow = row
			found = true
			return false
		}
		return true
	})
	if err != nil || !found {
		return messageRow{}, false, err
	}
	return foundRow, true, nil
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

// PersistedHeadBatchItem describes one warm/active channel lookup inside
// ReadPersistedHeadsBatch.
type PersistedHeadBatchItem struct {
	Key               []byte
	ID                channel.ChannelID
	SenderUID         string
	MinRetentionSeq   uint64
	CountAfterSeq     uint64
	KeepOrdinaryCount *uint64
	MaxMessageBytes   int
}

// PersistedHeadBatchOutcome holds the resolved persisted preview for one batch
// item. When Hit is false and Err is nil, the caller falls back to ChannelStore.
type PersistedHeadBatchOutcome struct {
	LEO                 uint64
	RetentionThroughSeq uint64
	LastSenderSeq       uint64
	OrdinaryCount       uint64
	UnreadBoundary      uint64
	BoundaryComputed    bool
	Message             channel.Message
	Found               bool
	Hit                 bool
	Err                 error
}

type persistedBatchResolved struct {
	key           ChannelKey
	channelID     string
	keyCache      *appendKeyCache
	leo           uint64
	retention     RetentionState
	ordinaryEpoch uint64
	eligible      bool
}

// ReadPersistedHeadsBatch resolves a batch of warm/active persisted channel
// previews under one registry lock acquisition, one Pebble snapshot, and at
// most one reusable Pebble iterator via SetBounds.
func (db *MessageDB) ReadPersistedHeadsBatch(ctx context.Context, items []PersistedHeadBatchItem, out []PersistedHeadBatchOutcome) error {
	if len(items) == 0 {
		return nil
	}
	if len(out) < len(items) {
		return dberrors.ErrInvalidArgument
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if db == nil || db.registry == nil {
		return dberrors.ErrClosed
	}
	if err := db.beginUse(); err != nil {
		return err
	}
	defer db.endUse()

	retGen, retCacheable := db.retentionReadGeneration()
	if !retCacheable {
		return nil
	}
	ordEpoch := db.ordinaryIndexEpoch.Load()

	var resolvedBuf [64]persistedBatchResolved
	var resolved []persistedBatchResolved
	if len(items) <= len(resolvedBuf) {
		resolved = resolvedBuf[:len(items)]
	} else {
		bp, pooled := borrowPersistedBatchResolved(len(items))
		defer releasePersistedBatchResolved(bp)
		resolved = pooled
	}

	r := db.registry
	r.mu.Lock()
	if r.closed || r.closing.Load() || db.engine == nil {
		r.mu.Unlock()
		return dberrors.ErrClosed
	}
	anyEligible := false
	for i := range items {
		item := &items[i]
		if len(item.Key) == 0 {
			out[i].Err = dberrors.ErrInvalidArgument
			continue
		}
		targetID := ChannelID{ID: item.ID.ID, Type: item.ID.Type}
		var (
			chanKey       ChannelKey
			keyCache      *appendKeyCache
			loaded        bool
			leo           uint64
			ret           *retentionReadState
			ordinaryEpoch uint64
		)
		if entry := r.entries[ChannelKey(item.Key)]; entry != nil {
			if entry.id != targetID {
				out[i].Err = dberrors.ErrConflict
				continue
			}
			chanKey = entry.key
			keyCache = entry.appendKeyCache
			loaded = entry.loaded.Load()
			leo = entry.leo.Load()
			ordinaryEpoch = entry.ordinaryIndexProofEpoch.Load()
			ret = entry.retentionRead.Load()
		} else if warm := r.warmEntries[ChannelKey(item.Key)]; warm != nil {
			if warm.state.id != targetID {
				r.removeWarmLocked(warm)
				continue
			}
			r.warmOrder.moveToBack(warm)
			chanKey = warm.state.key
			keyCache = warm.state.appendKeyCache
			loaded = warm.state.loaded
			leo = warm.state.leo
			ordinaryEpoch = warm.state.ordinaryIndexProofEpoch
			ret = warm.state.retentionRead
		}
		if !loaded || keyCache == nil || ret == nil || ret.generation != retGen {
			continue
		}
		resolved[i] = persistedBatchResolved{
			key:           chanKey,
			channelID:     item.ID.ID,
			keyCache:      keyCache,
			leo:           leo,
			retention:     ret.state,
			ordinaryEpoch: ordinaryEpoch,
			eligible:      true,
		}
		anyEligible = true
	}
	r.mu.Unlock()

	if !anyEligible {
		return nil
	}
	if curGen, idle := db.retentionReadGeneration(); !idle || curGen != retGen {
		return nil
	}
	curOrdEpoch := db.ordinaryIndexEpoch.Load()

	needSnapshot := false
	for i := range resolved {
		if !resolved[i].eligible {
			continue
		}
		ordinaryEmpty := ordEpoch != 0 && resolved[i].ordinaryEpoch == ordEpoch && curOrdEpoch == ordEpoch
		if resolved[i].leo > 0 && !ordinaryEmpty {
			resolved[i].eligible = false
			continue
		}
		if resolved[i].leo > 0 {
			needSnapshot = true
		}
	}

	var (
		snap       *engine.Snapshot
		sharedIter *engine.Iter
		keyBuf     *[keyScratchBufSize]byte
		endBuf     *[keyScratchBufSize]byte
	)
	if needSnapshot {
		var err error
		// Snapshot is opened strictly after reading all cached LEOs so every
		// channel's committed writes through LEO are visible in snap.
		snap, err = db.engine.NewSnapshot()
		if err != nil {
			return err
		}
		defer snap.Close()
		keyBuf = borrowKeyScratch()
		defer releaseKeyScratch(keyBuf)
		endBuf = borrowKeyScratch()
		defer releaseKeyScratch(endBuf)
		defer func() {
			if sharedIter != nil {
				_ = sharedIter.Close()
			}
		}()
	}

	ensureSharedIter := func() (*engine.Iter, error) {
		if sharedIter != nil {
			return sharedIter, nil
		}
		iter, err := snap.NewIter(engine.Span{}, engine.IterOptions{})
		if err != nil {
			return nil, err
		}
		sharedIter = iter
		return sharedIter, nil
	}

	// Pass 1: resolve sender-last-send sequences using bounded SetBounds+Last
	// on the shared iterator, and compute unread counts / boundaries.
	anyTailRead := false
	for i := range items {
		if !resolved[i].eligible {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		item := &items[i]
		resEntry := &resolved[i]
		leo := resEntry.leo
		retentionThrough := item.MinRetentionSeq
		if resEntry.retention.LocalRetentionThroughSeq > retentionThrough {
			retentionThrough = resEntry.retention.LocalRetentionThroughSeq
		}
		outcome := PersistedHeadBatchOutcome{
			LEO:                 leo,
			RetentionThroughSeq: retentionThrough,
			Hit:                 true,
		}
		if leo == 0 {
			out[i] = outcome
			continue
		}
		if item.SenderUID != "" {
			iter, err := ensureSharedIter()
			if err != nil {
				out[i] = PersistedHeadBatchOutcome{Err: err}
				resolved[i].eligible = false
				continue
			}
			var senderSeqPrefix []byte
			if resEntry.keyCache != nil {
				senderSeqPrefix = resEntry.keyCache.senderSeqIndexPrefix
			}
			seq, found, lookupErr := getLastSenderMessageSeqWithIter(ctx, iter, resEntry.key, senderSeqPrefix, item.SenderUID, leo, keyBuf, endBuf)
			if lookupErr != nil {
				out[i] = PersistedHeadBatchOutcome{Err: lookupErr}
				resolved[i].eligible = false
				continue
			}
			if found {
				outcome.LastSenderSeq = seq
			}
		}
		floor := item.CountAfterSeq
		if retentionThrough > floor {
			floor = retentionThrough
		}
		if outcome.LastSenderSeq > floor {
			floor = outcome.LastSenderSeq
		}
		if leo > floor {
			outcome.OrdinaryCount = leo - floor
		}
		if item.KeepOrdinaryCount != nil {
			low := min(floor, leo)
			keep := *item.KeepOrdinaryCount
			if leo-low > keep {
				low = leo - keep
			}
			outcome.UnreadBoundary = low
			outcome.BoundaryComputed = true
		}
		out[i] = outcome
		if leo > retentionThrough {
			anyTailRead = true
		}
	}

	if !anyTailRead {
		return nil
	}

	// Pass 2: clear iterator bounds once and read exact tail message rows via
	// SeekGE on the shared iterator (avoiding per-channel Pebble Get/keyspan
	// allocation), falling back to bounded reverse scan only on missing/SyncOnce tails.
	iter, err := ensureSharedIter()
	if err != nil {
		return err
	}
	boundsUnbounded := false
	var (
		senders   senderCache
		byteArena = newReadByteArena(ctx, min(messageReadByteSlabSize, max(messageReadByteSlabInitSize, len(items)*48)))
		strPool   = stringChunkPool{initCap: min(messageReadStringChunkSize, max(256, len(items)*36))}
	)
	assignHeadStr := func(idx int, field uint8, s string) {
		if field == stringChunkFieldFromUID {
			out[idx].Message.FromUID = s
			return
		}
		out[idx].Message.ClientMsgNo = s
	}
	for i := range items {
		if !resolved[i].eligible || out[i].Err != nil || !out[i].Hit {
			continue
		}
		resEntry := &resolved[i]
		leo := resEntry.leo
		retentionThrough := out[i].RetentionThroughSeq
		if leo <= retentionThrough {
			continue
		}
		if err := ctx.Err(); err != nil {
			strPool.flush(&senders, assignHeadStr)
			return err
		}
		minSeq := retentionThrough
		if minSeq != ^uint64(0) {
			minSeq++
		}
		var rowPrefix []byte
		if resEntry.keyCache != nil {
			rowPrefix = resEntry.keyCache.rowPrefix
		}
		var (
			row      messageRow
			deferred deferredRowStrings
			foundRow bool
			readErr  error
		)
		fromSeq := leo
		expectedFromUID := items[i].SenderUID
		if fromSeq < math.MaxUint64 {
			if !boundsUnbounded {
				iter.SetBounds(nil, nil)
				boundsUnbounded = true
			}
			row, deferred, foundRow, readErr = getMessageRowBySeqWithIterExpected(ctx, iter, resEntry.key, rowPrefix, resEntry.channelID, expectedFromUID, &senders, &byteArena, true, true, fromSeq, keyBuf)
			if readErr != nil {
				out[i] = PersistedHeadBatchOutcome{Err: readErr}
				continue
			}
			if foundRow && row.FramerFlags&4 != 0 {
				foundRow = false
				deferred = deferredRowStrings{}
				if fromSeq <= minSeq || fromSeq == 1 {
					fromSeq = 0
				} else {
					fromSeq--
				}
			}
		}
		if !foundRow && fromSeq > 0 && (minSeq == 0 || fromSeq >= minSeq) {
			boundsUnbounded = false
			readErr = scanMessageRowsReverseWithSharedIter(ctx, iter, resEntry.key, rowPrefix, resEntry.channelID, &senders, &byteArena, fromSeq, minSeq, ReadOptions{MaxBytes: items[i].MaxMessageBytes}, keyBuf, endBuf, false, false, func(candidate messageRow, _ deferredRowStrings) bool {
				if candidate.FramerFlags&4 == 0 {
					row = candidate
					foundRow = true
					return false
				}
				return true
			})
			if readErr != nil {
				out[i] = PersistedHeadBatchOutcome{Err: readErr}
				continue
			}
		}
		if foundRow {
			out[i].Message = channelMessageFromOwnedRow(row)
			out[i].Found = true
			if len(deferred.clientMsgNo) > 0 {
				strPool.addClientMsgNo(i, deferred.clientMsgNo, &senders, assignHeadStr)
			}
			if len(deferred.fromUID) > 0 {
				strPool.addFromUID(i, deferred.fromUID, &senders, assignHeadStr)
			}
		}
	}
	strPool.flush(&senders, assignHeadStr)
	return nil
}

// ReadPersistedHeadsBatch exposes the batched shared-snapshot/iterator persisted
// head reader on the compatibility Engine.
func (e *Engine) ReadPersistedHeadsBatch(ctx context.Context, items []PersistedHeadBatchItem, out []PersistedHeadBatchOutcome) error {
	if e == nil {
		return channel.ErrClosed
	}
	e.mu.Lock()
	db := e.db
	e.mu.Unlock()
	if db == nil {
		return channel.ErrClosed
	}
	if err := db.ReadPersistedHeadsBatch(ctx, items, out); err != nil {
		return toChannelError(err)
	}
	for i := range out {
		if out[i].Err != nil {
			out[i].Err = toChannelError(out[i].Err)
		}
	}
	return nil
}

// PersistedMessageBatchItem describes one warm/active channel persisted message
// range scan inside ReadPersistedMessagesBatch.
type PersistedMessageBatchItem struct {
	Key             []byte
	ID              channel.ChannelID
	MinRetentionSeq uint64
	FromSeq         uint64
	MinSeq          uint64
	MaxSeq          uint64
	Limit           int
	MaxBytes        int
	Reverse         bool
}

// PersistedMessageBatchOutcome holds one channel's persisted scan result.
// When Hit is false and Err is nil, the caller falls back to ChannelStore.
type PersistedMessageBatchOutcome struct {
	Messages []channel.Message
	NextSeq  uint64
	Hit      bool
	Scanned  bool
	Err      error
}

// ReadPersistedMessagesBatch executes a batch of warm/active persisted message
// scans under one registry lock, one Pebble snapshot, and at most one reusable
// Pebble iterator via SetBounds. When maxBatchBytes > 0 and cumulative returned
// payload+publication bytes exceed maxBatchBytes, scanning stops immediately
// and returns (true, nil). When onMessage is non-nil, emitted messages are
// streamed directly to onMessage(itemIndex, msg) without allocating an
// intermediate []channel.Message slice in out[itemIndex].Messages.
func (db *MessageDB) ReadPersistedMessagesBatch(
	ctx context.Context,
	items []PersistedMessageBatchItem,
	maxBatchBytes int,
	out []PersistedMessageBatchOutcome,
	onMessage func(index int, msg channel.Message),
) (bool, error) {
	return db.readPersistedMessagesBatch(ctx, items, maxBatchBytes, out, onMessage, nil, nil)
}

// ReadPersistedMessagesBatchWithCMN matches ReadPersistedMessagesBatch while
// deferring ClientMsgNo string materialization to onMessage(index, msg, rawCMN).
// rawCMN is borrowed only for the duration of the callback; when empty,
// msg.ClientMsgNo already holds any oversized or empty value.
func (db *MessageDB) ReadPersistedMessagesBatchWithCMN(
	ctx context.Context,
	items []PersistedMessageBatchItem,
	maxBatchBytes int,
	out []PersistedMessageBatchOutcome,
	onMessage func(index int, msg channel.Message, rawCMN []byte),
) (bool, error) {
	return db.readPersistedMessagesBatch(ctx, items, maxBatchBytes, out, nil, onMessage, nil)
}

// ReadPersistedMessagesBatchDeferred matches ReadPersistedMessagesBatch while
// deferring both ClientMsgNo and unmatched FromUID string materialization to
// onMessage(index, msg, rawCMN, rawFromUID). Both slices are borrowed only for
// the duration of the callback.
func (db *MessageDB) ReadPersistedMessagesBatchDeferred(
	ctx context.Context,
	items []PersistedMessageBatchItem,
	maxBatchBytes int,
	out []PersistedMessageBatchOutcome,
	onMessage func(index int, msg channel.Message, rawCMN []byte, rawFromUID []byte),
) (bool, error) {
	return db.readPersistedMessagesBatch(ctx, items, maxBatchBytes, out, nil, nil, onMessage)
}

func (db *MessageDB) readPersistedMessagesBatch(
	ctx context.Context,
	items []PersistedMessageBatchItem,
	maxBatchBytes int,
	out []PersistedMessageBatchOutcome,
	onMessage func(index int, msg channel.Message),
	onMessageRaw func(index int, msg channel.Message, rawCMN []byte),
	onMessageDeferred func(index int, msg channel.Message, rawCMN []byte, rawFromUID []byte),
) (bool, error) {
	if len(items) == 0 {
		return false, nil
	}
	if len(out) < len(items) {
		return false, dberrors.ErrInvalidArgument
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if db == nil || db.registry == nil {
		return false, dberrors.ErrClosed
	}
	if err := db.beginUse(); err != nil {
		return false, err
	}
	defer db.endUse()

	retGen, retCacheable := db.retentionReadGeneration()
	if !retCacheable {
		return false, nil
	}

	var resolvedBuf [64]persistedBatchResolved
	var resolved []persistedBatchResolved
	if len(items) <= len(resolvedBuf) {
		resolved = resolvedBuf[:len(items)]
	} else {
		bp, pooled := borrowPersistedBatchResolved(len(items))
		defer releasePersistedBatchResolved(bp)
		resolved = pooled
	}

	r := db.registry
	r.mu.Lock()
	if r.closed || r.closing.Load() || db.engine == nil {
		r.mu.Unlock()
		return false, dberrors.ErrClosed
	}
	anyEligible := false
	for i := range items {
		item := &items[i]
		if len(item.Key) == 0 {
			out[i].Err = dberrors.ErrInvalidArgument
			continue
		}
		targetID := ChannelID{ID: item.ID.ID, Type: item.ID.Type}
		var (
			chanKey  ChannelKey
			keyCache *appendKeyCache
			loaded   bool
			leo      uint64
			ret      *retentionReadState
		)
		if entry := r.entries[ChannelKey(item.Key)]; entry != nil {
			if entry.id != targetID {
				out[i].Err = dberrors.ErrConflict
				continue
			}
			chanKey = entry.key
			keyCache = entry.appendKeyCache
			loaded = entry.loaded.Load()
			leo = entry.leo.Load()
			ret = entry.retentionRead.Load()
		} else if warm := r.warmEntries[ChannelKey(item.Key)]; warm != nil {
			if warm.state.id != targetID {
				r.removeWarmLocked(warm)
				continue
			}
			r.warmOrder.moveToBack(warm)
			chanKey = warm.state.key
			keyCache = warm.state.appendKeyCache
			loaded = warm.state.loaded
			leo = warm.state.leo
			ret = warm.state.retentionRead
		}
		if !loaded || keyCache == nil || ret == nil || ret.generation != retGen {
			continue
		}
		resolved[i] = persistedBatchResolved{
			key:       chanKey,
			channelID: item.ID.ID,
			keyCache:  keyCache,
			leo:       leo,
			retention: ret.state,
			eligible:  true,
		}
		anyEligible = true
	}
	r.mu.Unlock()

	if !anyEligible {
		return false, nil
	}
	if curGen, idle := db.retentionReadGeneration(); !idle || curGen != retGen {
		return false, nil
	}

	needSnapshot := false
	for i := range resolved {
		if resolved[i].eligible && resolved[i].leo > 0 {
			needSnapshot = true
			break
		}
	}

	var (
		snap       *engine.Snapshot
		sharedIter *engine.Iter
		keyBuf     *[keyScratchBufSize]byte
		endBuf     *[keyScratchBufSize]byte
	)
	if needSnapshot {
		var err error
		snap, err = db.engine.NewSnapshot()
		if err != nil {
			return false, err
		}
		defer snap.Close()
		keyBuf = borrowKeyScratch()
		defer releaseKeyScratch(keyBuf)
		endBuf = borrowKeyScratch()
		defer releaseKeyScratch(endBuf)
		defer func() {
			if sharedIter != nil {
				_ = sharedIter.Close()
			}
		}()
	}

	ensureSharedIter := func() (*engine.Iter, error) {
		if sharedIter != nil {
			return sharedIter, nil
		}
		iter, err := snap.NewIter(engine.Span{}, engine.IterOptions{})
		if err != nil {
			return nil, err
		}
		sharedIter = iter
		return sharedIter, nil
	}

	batchUsedBytes := 0
	var (
		senders   senderCache
		byteArena = newReadByteArena(ctx, min(messageReadByteSlabSize, max(messageReadByteSlabInitSize, len(items)*48)))
		strPool   = stringChunkPool{initCap: min(messageReadStringChunkSize, max(256, len(items)*36))}
	)
	useSlab := onMessage == nil && onMessageRaw == nil && onMessageDeferred == nil
	type itemMsgRange struct {
		start int
		end   int
		valid bool
	}
	var (
		msgSlab   []channel.Message
		rangesBuf [64]itemMsgRange
		ranges    []itemMsgRange
	)
	if useSlab {
		est := 0
		for i := range items {
			l := items[i].Limit
			if l <= 0 {
				l = 4
			} else if l > 16 {
				l = 16
			}
			est += l
		}
		if est > 2048 {
			est = 2048
		}
		if est < 16 {
			est = 16
		}
		msgSlab = channelMessageSlabPool.MakeCap(readpool.FromContext(ctx), est)
		if len(items) <= len(rangesBuf) {
			ranges = rangesBuf[:len(items)]
		} else {
			ranges = make([]itemMsgRange, len(items))
		}
	}
	assignSlabStr := func(idx int, field uint8, s string) {
		if field == stringChunkFieldFromUID {
			msgSlab[idx].FromUID = s
			return
		}
		msgSlab[idx].ClientMsgNo = s
	}
	deferCMN := useSlab || onMessageRaw != nil || onMessageDeferred != nil
	deferFromUID := useSlab || onMessageDeferred != nil
	boundsUnbounded := false
	var revFwdScratch *reverseForwardScratch
	defer func() {
		if revFwdScratch != nil {
			releaseReverseForwardScratch(revFwdScratch)
		}
	}()

	for i := range items {
		if !resolved[i].eligible {
			continue
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		item := &items[i]
		resEntry := &resolved[i]
		committed := resEntry.leo

		retentionThrough := item.MinRetentionSeq
		if resEntry.retention.LocalRetentionThroughSeq > retentionThrough {
			retentionThrough = resEntry.retention.LocalRetentionThroughSeq
		}
		nextRet := retentionThrough
		if nextRet != ^uint64(0) {
			nextRet++
		}
		minSeq := item.MinSeq
		if nextRet > minSeq {
			minSeq = nextRet
		}
		maxSeq := item.MaxSeq
		if maxSeq == 0 || maxSeq > committed {
			maxSeq = committed
		}
		fromSeq := item.FromSeq
		if !item.Reverse && fromSeq > committed {
			out[i] = PersistedMessageBatchOutcome{NextSeq: fromSeq, Hit: true}
			continue
		}
		if item.Reverse && fromSeq > committed {
			fromSeq = committed
		}
		if committed == 0 {
			out[i] = PersistedMessageBatchOutcome{NextSeq: fromSeq, Hit: true}
			continue
		}
		readFrom := fromSeq
		if !item.Reverse && minSeq > 0 && readFrom < minSeq {
			readFrom = minSeq
		}
		if item.Reverse && minSeq > 0 && readFrom < minSeq {
			out[i] = PersistedMessageBatchOutcome{NextSeq: readFrom, Hit: true}
			continue
		}
		if !item.Reverse && maxSeq > 0 && minSeq > 0 && maxSeq < minSeq {
			out[i] = PersistedMessageBatchOutcome{NextSeq: readFrom, Hit: true}
			continue
		}

		iter, err := ensureSharedIter()
		if err != nil {
			return false, err
		}
		itemStart := len(msgSlab)
		next := readFrom
		budgetExceeded := false
		var rowPrefix []byte
		if resEntry.keyCache != nil {
			rowPrefix = resEntry.keyCache.rowPrefix
		}
		opts := ReadOptions{Limit: item.Limit, MaxBytes: item.MaxBytes}
		emit := func(row messageRow, def deferredRowStrings) bool {
			msg := channelMessageFromOwnedRow(row)
			if minSeq > 0 && msg.MessageSeq < minSeq {
				if item.Reverse {
					next = minSeq - 1
					return false
				}
				return true
			}
			if maxSeq > 0 && msg.MessageSeq > maxSeq {
				if item.Reverse {
					return true
				}
				return false
			}
			if maxBatchBytes > 0 {
				batchUsedBytes += len(msg.Payload) + len(msg.PublicationMetadata)
				if batchUsedBytes > maxBatchBytes {
					budgetExceeded = true
					return false
				}
			}
			switch {
			case onMessageDeferred != nil:
				onMessageDeferred(i, msg, def.clientMsgNo, def.fromUID)
			case onMessageRaw != nil:
				onMessageRaw(i, msg, def.clientMsgNo)
			case onMessage != nil:
				onMessage(i, msg)
			default:
				idx := len(msgSlab)
				msgSlab = append(msgSlab, msg)
				if len(def.clientMsgNo) > 0 {
					strPool.addClientMsgNo(idx, def.clientMsgNo, &senders, assignSlabStr)
				}
				if len(def.fromUID) > 0 {
					strPool.addFromUID(idx, def.fromUID, &senders, assignSlabStr)
				}
			}
			if item.Reverse {
				if msg.MessageSeq == 0 {
					next = 0
				} else {
					next = msg.MessageSeq - 1
				}
			} else {
				next = msg.MessageSeq + 1
			}
			return true
		}

		var scanErr error
		if item.Reverse {
			scanFrom := readFrom
			if scanFrom == 0 {
				scanFrom = committed
			}
			handled := false
			if len(rowPrefix) > 0 && opts.Limit > 0 && opts.Limit <= reverseForwardFastPathMaxLimit && scanFrom > 0 && scanFrom < math.MaxUint64 && (maxBatchBytes <= 0 || batchUsedBytes < maxBatchBytes) {
				if !boundsUnbounded {
					iter.SetBounds(nil, nil)
					boundsUnbounded = true
				}
				remBatch := 0
				if maxBatchBytes > 0 {
					remBatch = maxBatchBytes - batchUsedBytes
				}
				if revFwdScratch == nil && opts.Limit > 1 {
					revFwdScratch = borrowReverseForwardScratch(opts.Limit)
				}
				handled, scanErr = tryScanMessageRowsReverseForward(ctx, iter, rowPrefix, resEntry.channelID, &senders, &byteArena, scanFrom, minSeq, opts, remBatch, keyBuf, revFwdScratch, deferCMN, deferFromUID, emit)
			}
			if !handled {
				boundsUnbounded = false
				scanErr = scanMessageRowsReverseWithSharedIter(ctx, iter, resEntry.key, rowPrefix, resEntry.channelID, &senders, &byteArena, scanFrom, 0, opts, keyBuf, endBuf, deferCMN, deferFromUID, emit)
			}
		} else {
			boundsUnbounded = false
			scanFrom := readFrom
			if scanFrom == 0 {
				scanFrom = 1
			}
			scanErr = scanMessageRowsForwardWithSharedIter(ctx, iter, resEntry.key, rowPrefix, resEntry.channelID, &senders, &byteArena, scanFrom, maxSeq, opts, keyBuf, endBuf, deferCMN, deferFromUID, emit)
		}
		if budgetExceeded {
			return true, nil
		}
		if scanErr != nil {
			out[i] = PersistedMessageBatchOutcome{Err: scanErr}
			continue
		}
		if useSlab {
			ranges[i] = itemMsgRange{start: itemStart, end: len(msgSlab), valid: true}
		}
		out[i] = PersistedMessageBatchOutcome{
			NextSeq: next,
			Hit:     true,
			Scanned: true,
		}
	}
	if useSlab {
		strPool.flush(&senders, assignSlabStr)
		for i, r := range ranges {
			if !r.valid {
				continue
			}
			if r.start == r.end {
				out[i].Messages = []channel.Message{}
			} else {
				// 3-index full-slice expression prevents appends on one channel from aliasing neighbors.
				out[i].Messages = msgSlab[r.start:r.end:r.end]
			}
		}
	}
	return false, nil
}

// ReadPersistedMessagesBatch exposes the shared-snapshot/iterator persisted
// message batch reader on the compatibility Engine.
func (e *Engine) ReadPersistedMessagesBatch(
	ctx context.Context,
	items []PersistedMessageBatchItem,
	maxBatchBytes int,
	out []PersistedMessageBatchOutcome,
	onMessage func(index int, msg channel.Message),
) (bool, error) {
	if e == nil {
		return false, channel.ErrClosed
	}
	e.mu.Lock()
	db := e.db
	e.mu.Unlock()
	if db == nil {
		return false, channel.ErrClosed
	}
	budgetExceeded, err := db.ReadPersistedMessagesBatch(ctx, items, maxBatchBytes, out, onMessage)
	if err != nil {
		return false, toChannelError(err)
	}
	for i := range out {
		if out[i].Err != nil {
			out[i].Err = toChannelError(out[i].Err)
		}
	}
	return budgetExceeded, nil
}

// ReadPersistedMessagesBatchWithCMN exposes the deferred-ClientMsgNo batch
// persisted scan on the compatibility Engine.
func (e *Engine) ReadPersistedMessagesBatchWithCMN(
	ctx context.Context,
	items []PersistedMessageBatchItem,
	maxBatchBytes int,
	out []PersistedMessageBatchOutcome,
	onMessage func(index int, msg channel.Message, rawCMN []byte),
) (bool, error) {
	if e == nil {
		return false, channel.ErrClosed
	}
	e.mu.Lock()
	db := e.db
	e.mu.Unlock()
	if db == nil {
		return false, channel.ErrClosed
	}
	budgetExceeded, err := db.ReadPersistedMessagesBatchWithCMN(ctx, items, maxBatchBytes, out, onMessage)
	if err != nil {
		return false, toChannelError(err)
	}
	for i := range out {
		if out[i].Err != nil {
			out[i].Err = toChannelError(out[i].Err)
		}
	}
	return budgetExceeded, nil
}

// ReadPersistedMessagesBatchDeferred exposes the deferred-ClientMsgNo/FromUID
// batch persisted scan on the compatibility Engine.
func (e *Engine) ReadPersistedMessagesBatchDeferred(
	ctx context.Context,
	items []PersistedMessageBatchItem,
	maxBatchBytes int,
	out []PersistedMessageBatchOutcome,
	onMessage func(index int, msg channel.Message, rawCMN []byte, rawFromUID []byte),
) (bool, error) {
	if e == nil {
		return false, channel.ErrClosed
	}
	e.mu.Lock()
	db := e.db
	e.mu.Unlock()
	if db == nil {
		return false, channel.ErrClosed
	}
	budgetExceeded, err := db.ReadPersistedMessagesBatchDeferred(ctx, items, maxBatchBytes, out, onMessage)
	if err != nil {
		return false, toChannelError(err)
	}
	for i := range out {
		if out[i].Err != nil {
			out[i].Err = toChannelError(out[i].Err)
		}
	}
	return budgetExceeded, nil
}
