package store

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	messagedb "github.com/WuKongIM/WuKongIM/pkg/db/message"
	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
	"github.com/WuKongIM/WuKongIM/pkg/wklog"
)

var chMessageSlicePool = readpool.NewSlicePool[ch.Message](2048)

// DefaultCommitShards keeps one group-commit stream per physical message DB.
const DefaultCommitShards = 1

// BackupChannelCut identifies one exact committed channel boundary selected by cluster coordination.
type BackupChannelCut struct {
	// Key is the stable channel storage partition key.
	Key ch.ChannelKey
	// ID is the durable channel identity.
	ID ch.ChannelID
	// Epoch is the durable channel epoch represented by the cut.
	Epoch uint64
	// LogStartOffset is the first retained logical offset.
	LogStartOffset uint64
	// HW is the authoritative committed high watermark.
	HW uint64
}

// BackupSnapshotRequest selects one logical hash-slot message snapshot.
type BackupSnapshotRequest struct {
	// HashSlot identifies the logical partition represented by the stream.
	HashSlot uint16
	// Channels contains exact cluster-selected committed cuts.
	Channels []BackupChannelCut
}

// BackupSnapshotStats summarizes an imported message backup snapshot.
type BackupSnapshotStats = messagedb.BackupSnapshotStats

// MessageDBFactory adapts the shared message DB engine to the channel runtime.
type MessageDBFactory struct {
	// engine owns the compatibility message database runtime.
	engine *messagedb.Engine
	// closed rejects new adapter and batch acquisitions during shutdown.
	closed atomic.Bool
	// leaderBatchScratchMu guards factory-scoped AppendLeaderBatchInto scratch
	// buffers so hot 65..256-item batches survive GC cycles without reallocating.
	// bgLeaderBatchScratchFree isolates AppendClassTrailing batches from
	// foreground/local scratches so larger trailing batches do not bloat them.
	leaderBatchScratchMu     sync.Mutex
	leaderBatchScratchFree   []*appendLeaderBatchScratch
	bgLeaderBatchScratchFree []*appendLeaderBatchScratch
	leaderBatchScratchClosed bool
}

// MessageDBFactoryOptions configures the message DB adapter.
type MessageDBFactoryOptions struct {
	// MQTTStorage supplies aggregate replica escrow before durable publication.
	MQTTStorage messagedb.MQTTStorageOptions
	// CommitFlushWindow is the maximum delay for grouping adjacent channel append commits.
	CommitFlushWindow time.Duration
	// CommitMaxRequests caps logical append requests in one grouped physical commit.
	CommitMaxRequests int
	// CommitMaxRecords caps message records in one grouped physical commit.
	CommitMaxRecords int
	// CommitMaxBytes caps approximate payload bytes in one grouped physical commit.
	CommitMaxBytes int
	// CommitShards routes grouped commit requests across independent message DB coordinators. Zero uses DefaultCommitShards.
	CommitShards int
	// CommitObserver receives message DB group-commit measurements.
	CommitObserver messagedb.CommitCoordinatorObserver
	// Logger receives structured diagnostics from the shared message DB engine.
	Logger wklog.Logger
	// DiskSlowThreshold reports disk operations slower than this duration into
	// slow-disk metrics. Zero keeps Pebble's built-in 5s threshold.
	DiskSlowThreshold time.Duration
}

// RestoreChannelBoundary is one authenticated full cursor installed before a
// restored Channel becomes visible to the runtime.
type RestoreChannelBoundary struct {
	// ID is the durable Channel identity.
	ID ch.ChannelID
	// Epoch, LogStartOffset, and HW are the exact committed cursor.
	Epoch          uint64
	LogStartOffset uint64
	HW             uint64
}

// NewMessageDBFactory opens a message DB engine behind the v2 adapter.
func NewMessageDBFactory(path string) *MessageDBFactory {
	return NewMessageDBFactoryWithOptions(path, MessageDBFactoryOptions{})
}

// NewMessageDBFactoryWithOptions opens a message DB engine behind the v2 adapter.
func NewMessageDBFactoryWithOptions(path string, opts MessageDBFactoryOptions) *MessageDBFactory {
	if opts.CommitShards == 0 {
		opts.CommitShards = DefaultCommitShards
	}
	engine, err := messagedb.OpenWithOptions(path, messagedb.OpenOptions{Logger: opts.Logger, DiskSlowThreshold: opts.DiskSlowThreshold})
	if err != nil {
		return &MessageDBFactory{}
	}
	engine.ConfigureCommitCoordinator(messagedb.CommitCoordinatorConfig{
		FlushWindow: opts.CommitFlushWindow,
		MaxRequests: opts.CommitMaxRequests,
		MaxRecords:  opts.CommitMaxRecords,
		MaxBytes:    opts.CommitMaxBytes,
		Shards:      opts.CommitShards,
		Observer:    opts.CommitObserver,
	})
	engine.ConfigureMQTTStorage(opts.MQTTStorage)
	return &MessageDBFactory{engine: engine}
}

// CommitCoordinatorConfig returns the effective message DB commit coordinator settings.
func (f *MessageDBFactory) CommitCoordinatorConfig() messagedb.CommitCoordinatorConfig {
	if f == nil || f.engine == nil {
		return messagedb.CommitCoordinatorConfig{}
	}
	return f.engine.CommitCoordinatorConfig()
}

// ChannelStore returns an adapter for one message DB channel store.
func (f *MessageDBFactory) ChannelStore(key ch.ChannelKey, id ch.ChannelID) (ChannelStore, error) {
	if err := f.availabilityError(); err != nil {
		return nil, err
	}
	dbStore, err := f.engine.ForChannel(channel.ChannelKey(key), channel.ChannelID{ID: id.ID, Type: id.Type})
	if err != nil {
		return nil, f.mapError(err)
	}
	return &messageDBChannelStoreAdapter{store: dbStore, id: id, owner: f}, nil
}

// ReadPersistedHead reads one warm or active channel's persisted head preview
// without acquiring a mutable ChannelStore lease or allocating intermediate
// message slices. Returns (zero, false, nil) when the caller should fall back
// to ChannelStore (e.g., cold channels or SyncOnce-containing logs).
func (f *MessageDBFactory) ReadPersistedHead(ctx context.Context, req PersistedHeadRequest) (PersistedHeadResult, bool, error) {
	if err := f.availabilityError(); err != nil {
		return PersistedHeadResult{}, false, err
	}
	if err := ctx.Err(); err != nil {
		return PersistedHeadResult{}, false, err
	}
	var keyBuf [128]byte
	key := appendChannelKeyForID(keyBuf[:0], req.ID)
	view, ok, err := f.engine.TryOpenPersistedViewBytes(key, channel.ChannelID{ID: req.ID.ID, Type: req.ID.Type})
	if err != nil {
		return PersistedHeadResult{}, false, f.mapError(err)
	}
	if !ok {
		return PersistedHeadResult{}, false, nil
	}
	defer view.Close()

	leo := view.LEO()
	ret, _ := view.RetentionState()
	retentionThrough := req.MinRetentionSeq
	if ret.LocalRetentionThroughSeq > retentionThrough {
		retentionThrough = ret.LocalRetentionThroughSeq
	}
	res := PersistedHeadResult{
		LEO:                 leo,
		RetentionThroughSeq: retentionThrough,
	}
	if leo == 0 {
		return res, true, nil
	}
	if req.SenderUID != "" {
		seq, found, lookupErr := view.GetLastSenderMessageSeq(ctx, req.SenderUID, leo)
		if lookupErr != nil {
			return PersistedHeadResult{}, false, f.mapError(lookupErr)
		}
		if found {
			res.LastSenderSeq = seq
		}
	}
	floor := req.CountAfterSeq
	if retentionThrough > floor {
		floor = retentionThrough
	}
	if res.LastSenderSeq > floor {
		floor = res.LastSenderSeq
	}
	ordinary, err := view.CountOrdinaryMessages(ctx, floor, leo)
	if err != nil {
		return PersistedHeadResult{}, false, f.mapError(err)
	}
	res.OrdinaryCount = ordinary
	if req.KeepOrdinaryCount != nil {
		low, high := min(floor, leo), leo
		for low < high {
			middle := low + (high-low)/2
			count, countErr := view.CountOrdinaryMessages(ctx, middle, leo)
			if countErr != nil {
				return PersistedHeadResult{}, false, f.mapError(countErr)
			}
			if count > *req.KeepOrdinaryCount {
				low = middle + 1
			} else {
				high = middle
			}
		}
		res.UnreadBoundary = low
		res.BoundaryComputed = true
	}
	if leo > retentionThrough {
		minSeq := retentionThrough
		if minSeq != ^uint64(0) {
			minSeq++
		}
		msg, found, readErr := view.ReadLastOrdinaryChannelMessage(ctx, leo, minSeq, req.MaxMessageBytes)
		if readErr != nil {
			return PersistedHeadResult{}, false, f.mapError(readErr)
		}
		if found {
			res.Message = fromOwnedDBMessage(msg)
			res.Found = true
		}
	}
	return res, true, nil
}

const (
	persistedBatchPoolMaxItems = 256
	persistedBatchPoolMaxKeys  = 16 << 10
)

type persistedHeadBatchScratch struct {
	keyArena []byte
	items    []messagedb.PersistedHeadBatchItem
	outcomes []messagedb.PersistedHeadBatchOutcome
}

var persistedHeadBatchScratchPool = sync.Pool{
	New: func() any { return &persistedHeadBatchScratch{} },
}

func borrowPersistedHeadBatchScratch(n, keyBytes int) *persistedHeadBatchScratch {
	s := persistedHeadBatchScratchPool.Get().(*persistedHeadBatchScratch)
	if cap(s.keyArena) < keyBytes {
		s.keyArena = make([]byte, 0, keyBytes)
	} else {
		s.keyArena = s.keyArena[:0]
	}
	if cap(s.items) < n {
		s.items = make([]messagedb.PersistedHeadBatchItem, n)
	} else {
		s.items = s.items[:n]
	}
	if cap(s.outcomes) < n {
		s.outcomes = make([]messagedb.PersistedHeadBatchOutcome, n)
	} else {
		s.outcomes = s.outcomes[:n]
	}
	return s
}

func releasePersistedHeadBatchScratch(s *persistedHeadBatchScratch) {
	if s == nil {
		return
	}
	if cap(s.items) > persistedBatchPoolMaxItems || cap(s.outcomes) > persistedBatchPoolMaxItems || cap(s.keyArena) > persistedBatchPoolMaxKeys {
		return
	}
	clear(s.items)
	clear(s.outcomes)
	s.keyArena = s.keyArena[:0]
	s.items = s.items[:0]
	s.outcomes = s.outcomes[:0]
	persistedHeadBatchScratchPool.Put(s)
}

type persistedMessageCMNRef struct {
	flatIdx   int
	isFromUID bool
	off       int
	end       int
}

type persistedMessageBatchScratch struct {
	keyArena []byte
	items    []messagedb.PersistedMessageBatchItem
	outcomes []messagedb.PersistedMessageBatchOutcome
	cmnRefs  []persistedMessageCMNRef
}

var persistedMessageBatchScratchPool = sync.Pool{
	New: func() any { return &persistedMessageBatchScratch{} },
}

func borrowPersistedMessageBatchScratch(n, keyBytes int) *persistedMessageBatchScratch {
	s := persistedMessageBatchScratchPool.Get().(*persistedMessageBatchScratch)
	if cap(s.keyArena) < keyBytes {
		s.keyArena = make([]byte, 0, keyBytes)
	} else {
		s.keyArena = s.keyArena[:0]
	}
	if cap(s.items) < n {
		s.items = make([]messagedb.PersistedMessageBatchItem, n)
	} else {
		s.items = s.items[:n]
	}
	if cap(s.outcomes) < n {
		s.outcomes = make([]messagedb.PersistedMessageBatchOutcome, n)
	} else {
		s.outcomes = s.outcomes[:n]
	}
	s.cmnRefs = s.cmnRefs[:0]
	return s
}

func releasePersistedMessageBatchScratch(s *persistedMessageBatchScratch) {
	if s == nil {
		return
	}
	if cap(s.items) > persistedBatchPoolMaxItems || cap(s.outcomes) > persistedBatchPoolMaxItems || cap(s.keyArena) > persistedBatchPoolMaxKeys {
		return
	}
	if cap(s.cmnRefs) > 2048 {
		s.cmnRefs = nil
	} else {
		s.cmnRefs = s.cmnRefs[:0]
	}
	clear(s.items)
	clear(s.outcomes)
	s.keyArena = s.keyArena[:0]
	s.items = s.items[:0]
	s.outcomes = s.outcomes[:0]
	persistedMessageBatchScratchPool.Put(s)
}

// ReadPersistedHeads resolves a batch of warm or active channel persisted head
// previews under a single MessageDB registry lookup, Pebble snapshot, and
// reusable iterator.
func (f *MessageDBFactory) ReadPersistedHeads(
	ctx context.Context,
	reqs []PersistedHeadRequest,
	out []PersistedHeadResult,
	hits []bool,
	itemErrs []error,
) error {
	if len(reqs) == 0 {
		return nil
	}
	if len(out) < len(reqs) || len(hits) < len(reqs) || len(itemErrs) < len(reqs) {
		return ch.ErrInvalidConfig
	}
	if err := f.availabilityError(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	totalKeyBytes := 0
	for i := range reqs {
		totalKeyBytes += len(reqs[i].ID.ID) + 5
	}
	scratch := borrowPersistedHeadBatchScratch(len(reqs), totalKeyBytes)
	defer releasePersistedHeadBatchScratch(scratch)
	keyArena := scratch.keyArena
	items := scratch.items
	outcomes := scratch.outcomes

	for i := range reqs {
		req := &reqs[i]
		start := len(keyArena)
		keyArena = appendChannelKeyForID(keyArena, req.ID)
		items[i] = messagedb.PersistedHeadBatchItem{
			Key:               keyArena[start:],
			ID:                channel.ChannelID{ID: req.ID.ID, Type: req.ID.Type},
			SenderUID:         req.SenderUID,
			MinRetentionSeq:   req.MinRetentionSeq,
			CountAfterSeq:     req.CountAfterSeq,
			KeepOrdinaryCount: req.KeepOrdinaryCount,
			MaxMessageBytes:   req.MaxMessageBytes,
		}
	}
	scratch.keyArena = keyArena

	if err := f.engine.ReadPersistedHeadsBatch(ctx, items, outcomes); err != nil {
		return f.mapError(err)
	}
	for i := range outcomes {
		o := &outcomes[i]
		if o.Err != nil {
			itemErrs[i] = f.mapError(o.Err)
			hits[i] = false
			continue
		}
		if !o.Hit {
			hits[i] = false
			continue
		}
		hits[i] = true
		res := PersistedHeadResult{
			LEO:                 o.LEO,
			RetentionThroughSeq: o.RetentionThroughSeq,
			LastSenderSeq:       o.LastSenderSeq,
			OrdinaryCount:       o.OrdinaryCount,
			UnreadBoundary:      o.UnreadBoundary,
			BoundaryComputed:    o.BoundaryComputed,
			Found:               o.Found,
		}
		if o.Found {
			res.Message = fromOwnedDBMessage(o.Message)
		}
		out[i] = res
	}
	return nil
}

// ReadPersistedMessages executes a batch of warm or active channel persisted
// message scans under one MessageDB registry lookup, Pebble snapshot, and
// reusable iterator without acquiring mutable ChannelStore leases.
func (f *MessageDBFactory) ReadPersistedMessages(
	ctx context.Context,
	reqs []PersistedMessageBatchRequest,
	maxBatchBytes int,
	out []ReadCommittedResult,
	hits []bool,
	itemErrs []error,
) (bool, error) {
	if len(reqs) == 0 {
		return false, nil
	}
	if len(out) < len(reqs) || len(hits) < len(reqs) || len(itemErrs) < len(reqs) {
		return false, ch.ErrInvalidConfig
	}
	if err := f.availabilityError(); err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}

	totalKeyBytes := 0
	for i := range reqs {
		totalKeyBytes += len(reqs[i].ID.ID) + 5
	}
	scratch := borrowPersistedMessageBatchScratch(len(reqs), totalKeyBytes)
	defer releasePersistedMessageBatchScratch(scratch)
	keyArena := scratch.keyArena
	items := scratch.items
	outcomes := scratch.outcomes

	for i := range reqs {
		req := &reqs[i]
		start := len(keyArena)
		keyArena = appendChannelKeyForID(keyArena, req.ID)
		items[i] = messagedb.PersistedMessageBatchItem{
			Key:             keyArena[start:],
			ID:              channel.ChannelID{ID: req.ID.ID, Type: req.ID.Type},
			MinRetentionSeq: req.MinRetentionSeq,
			FromSeq:         req.Request.FromSeq,
			MinSeq:          req.Request.MinSeq,
			MaxSeq:          req.Request.MaxSeq,
			Limit:           req.Request.Limit,
			MaxBytes:        req.Request.MaxBytes,
			Reverse:         req.Request.Reverse,
		}
	}
	scratch.keyArena = keyArena

	type itemMsgRange struct {
		start int
		end   int
		set   bool
	}
	var (
		rangesBuf [persistedBatchPoolMaxItems]itemMsgRange
		ranges    []itemMsgRange
		cmnBuf    strings.Builder
		cmnRefs   []persistedMessageCMNRef
	)
	if len(reqs) <= len(rangesBuf) {
		ranges = rangesBuf[:len(reqs)]
	} else {
		ranges = make([]itemMsgRange, len(reqs))
	}
	estMsgs := 0
	for i := range reqs {
		l := reqs[i].Request.Limit
		if l <= 0 {
			l = 4
		} else if l > 16 {
			l = 16
		}
		estMsgs += l
	}
	if estMsgs > 2048 {
		estMsgs = 2048
	}
	if estMsgs < 16 {
		estMsgs = 16
	}
	msgSlab := chMessageSlicePool.MakeCap(readpool.FromContext(ctx), estMsgs)
	if cap(scratch.cmnRefs) < estMsgs*2 {
		scratch.cmnRefs = make([]persistedMessageCMNRef, 0, estMsgs*2)
	}
	cmnRefs = scratch.cmnRefs[:0]
	// Size cmnBuf conservatively to avoid over-reserving when PageReader
	// lookahead exceeds actual persisted messages (e.g. 3 msgs vs limit 16).
	cmnGrow := estMsgs * 12
	if cmnGrow > 4096 {
		cmnGrow = 4096
	}
	cmnBuf.Grow(cmnGrow)
	var (
		lastFromBuf [128]byte
		lastFromLen int
		lastFromOff int
		lastFromEnd int
		hasLastFrom bool
	)

	budgetExceeded, err := f.engine.ReadPersistedMessagesBatchDeferred(ctx, items, maxBatchBytes, outcomes, func(index int, msg channel.Message, rawCMN []byte, rawFrom []byte) {
		flatIdx := len(msgSlab)
		msgSlab = append(msgSlab, fromOwnedDBMessage(msg))
		r := &ranges[index]
		if !r.set {
			r.start = flatIdx
			r.set = true
		}
		r.end = flatIdx + 1
		if len(rawCMN) > 0 {
			off := cmnBuf.Len()
			cmnBuf.Write(rawCMN)
			cmnRefs = append(cmnRefs, persistedMessageCMNRef{flatIdx: flatIdx, off: off, end: cmnBuf.Len()})
		}
		if len(rawFrom) > 0 {
			if hasLastFrom && len(rawFrom) == lastFromLen && bytes.Equal(rawFrom, lastFromBuf[:lastFromLen]) {
				cmnRefs = append(cmnRefs, persistedMessageCMNRef{flatIdx: flatIdx, isFromUID: true, off: lastFromOff, end: lastFromEnd})
			} else {
				off := cmnBuf.Len()
				cmnBuf.Write(rawFrom)
				end := cmnBuf.Len()
				cmnRefs = append(cmnRefs, persistedMessageCMNRef{flatIdx: flatIdx, isFromUID: true, off: off, end: end})
				if len(rawFrom) <= len(lastFromBuf) {
					lastFromLen = copy(lastFromBuf[:], rawFrom)
					lastFromOff = off
					lastFromEnd = end
					hasLastFrom = true
				} else {
					hasLastFrom = false
				}
			}
		}
	})
	scratch.cmnRefs = cmnRefs
	if err != nil {
		return false, f.mapError(err)
	}
	if budgetExceeded {
		return true, nil
	}
	if len(cmnRefs) > 0 {
		cmnPool := cmnBuf.String()
		for _, ref := range cmnRefs {
			if ref.isFromUID {
				msgSlab[ref.flatIdx].FromUID = cmnPool[ref.off:ref.end]
			} else {
				msgSlab[ref.flatIdx].ClientMsgNo = cmnPool[ref.off:ref.end]
			}
		}
	}
	for i := range outcomes {
		o := &outcomes[i]
		if o.Err != nil {
			itemErrs[i] = f.mapError(o.Err)
			out[i] = ReadCommittedResult{}
			hits[i] = false
			continue
		}
		if !o.Hit {
			out[i] = ReadCommittedResult{}
			hits[i] = false
			continue
		}
		hits[i] = true
		if r := ranges[i]; r.set && r.end > r.start {
			// 3-index full-slice expression isolates each channel's Messages from neighbors in msgSlab.
			out[i].Messages = msgSlab[r.start:r.end:r.end]
		} else if o.Scanned {
			out[i].Messages = []ch.Message{}
		}
		out[i].NextSeq = o.NextSeq
	}
	return false, nil
}

func appendChannelKeyForID(dst []byte, id ch.ChannelID) []byte {
	dst = strconv.AppendInt(dst, int64(id.Type), 10)
	dst = append(dst, ':')
	return append(dst, id.ID...)
}

// DiscardRestoreChannels removes partial live Channel state after a failed
// restore attempt. Callers must provide bounded, unique restore boundaries.
func (f *MessageDBFactory) DiscardRestoreChannels(
	ctx context.Context,
	boundaries []RestoreChannelBoundary,
) error {
	if err := f.availabilityError(); err != nil {
		return err
	}
	if len(boundaries) > 4096 {
		return ch.ErrInvalidConfig
	}
	seen := make(map[ch.ChannelID]struct{}, len(boundaries))
	for _, boundary := range boundaries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if boundary.ID.ID == "" || boundary.ID.Type == 0 {
			return ch.ErrInvalidConfig
		}
		if _, exists := seen[boundary.ID]; exists {
			return ch.ErrInvalidConfig
		}
		seen[boundary.ID] = struct{}{}
		store, err := f.engine.ForChannel(
			channel.ChannelKey(ch.ChannelKeyForID(boundary.ID)),
			channel.ChannelID{
				ID: boundary.ID.ID, Type: boundary.ID.Type,
			},
		)
		if err != nil {
			return f.mapError(err)
		}
		discardErr := store.DiscardForRestore(ctx)
		closeErr := store.Close()
		if discardErr != nil || closeErr != nil {
			return f.mapError(errors.Join(discardErr, closeErr))
		}
	}
	return nil
}

// ListChannelsPage returns one ordered page from the local message channel catalog.
func (f *MessageDBFactory) ListChannelsPage(ctx context.Context, after ch.ChannelKey, limit int) ([]ChannelCatalogEntry, ch.ChannelKey, bool, error) {
	if err := f.availabilityError(); err != nil {
		return nil, "", false, err
	}
	entries, cursor, more, err := f.engine.ListChannelsPage(ctx, messagedb.ChannelKey(after), limit)
	if err != nil {
		return nil, "", false, f.mapError(err)
	}
	out := make([]ChannelCatalogEntry, 0, len(entries))
	for _, entry := range entries {
		out = append(out, ChannelCatalogEntry{
			Key: ch.ChannelKey(entry.Key),
			ID:  ch.ChannelID{ID: entry.ID.ID, Type: entry.ID.Type},
		})
	}
	return out, ch.ChannelKey(cursor), more, nil
}

// OpenBackupSnapshot pins and streams exact committed channel cuts.
func (f *MessageDBFactory) OpenBackupSnapshot(ctx context.Context, request BackupSnapshotRequest) (io.ReadCloser, error) {
	if err := f.availabilityError(); err != nil {
		return nil, err
	}
	channels := make([]messagedb.BackupChannelCut, len(request.Channels))
	for index, channelCut := range request.Channels {
		channels[index] = messagedb.BackupChannelCut{
			Key: messagedb.ChannelKey(channelCut.Key),
			ID:  messagedb.ChannelID{ID: channelCut.ID.ID, Type: channelCut.ID.Type},
			Checkpoint: messagedb.Checkpoint{
				Epoch:          channelCut.Epoch,
				LogStartOffset: channelCut.LogStartOffset,
				HW:             channelCut.HW,
			},
		}
	}
	reader, err := f.engine.OpenBackupSnapshot(ctx, messagedb.BackupSnapshotRequest{HashSlot: request.HashSlot, Channels: channels})
	return reader, f.mapError(err)
}

// OpenBackupSnapshotWithStats pins and streams exact committed cuts while
// returning record-count and message-ID evidence from the same read view.
func (f *MessageDBFactory) OpenBackupSnapshotWithStats(ctx context.Context, request BackupSnapshotRequest) (io.ReadCloser, BackupSnapshotStats, error) {
	if err := f.availabilityError(); err != nil {
		return nil, BackupSnapshotStats{}, err
	}
	channels := make([]messagedb.BackupChannelCut, len(request.Channels))
	for index, channelCut := range request.Channels {
		channels[index] = messagedb.BackupChannelCut{
			Key: messagedb.ChannelKey(channelCut.Key),
			ID:  messagedb.ChannelID{ID: channelCut.ID.ID, Type: channelCut.ID.Type},
			Checkpoint: messagedb.Checkpoint{
				Epoch: channelCut.Epoch, LogStartOffset: channelCut.LogStartOffset, HW: channelCut.HW,
			},
		}
	}
	reader, stats, err := f.engine.OpenBackupSnapshotWithStats(ctx, messagedb.BackupSnapshotRequest{HashSlot: request.HashSlot, Channels: channels})
	return reader, stats, f.mapError(err)
}

// ImportBackupSnapshot verifies and installs a portable message snapshot.
func (f *MessageDBFactory) ImportBackupSnapshot(ctx context.Context, data []byte) (BackupSnapshotStats, error) {
	if err := f.availabilityError(); err != nil {
		return BackupSnapshotStats{}, err
	}
	stats, err := f.engine.ImportBackupSnapshot(ctx, data)
	return stats, f.mapError(err)
}

// ImportBackupSnapshotReader validates and installs a seekable message stream
// without loading the complete shard into memory.
func (f *MessageDBFactory) ImportBackupSnapshotReader(ctx context.Context, reader io.ReadSeeker, size int64) (BackupSnapshotStats, error) {
	if err := f.availabilityError(); err != nil {
		return BackupSnapshotStats{}, err
	}
	stats, err := f.engine.ImportBackupSnapshotReader(ctx, reader, size)
	return stats, f.mapError(err)
}

// ListLatestMessages returns one newest-first page from the node-local shared message database.
func (f *MessageDBFactory) ListLatestMessages(ctx context.Context, beforeMessageID uint64, limit int) ([]ch.Message, bool, uint64, error) {
	if err := f.availabilityError(); err != nil {
		return nil, false, 0, err
	}
	page, err := f.engine.ListLatestMessages(ctx, beforeMessageID, limit)
	if err != nil {
		return nil, false, 0, f.mapError(err)
	}
	out := make([]ch.Message, 0, len(page.Messages))
	for _, msg := range page.Messages {
		out = append(out, ch.Message{
			MessageID:           msg.MessageID,
			MessageSeq:          msg.MessageSeq,
			ChannelID:           msg.ChannelID,
			ChannelType:         msg.ChannelType,
			FromUID:             msg.FromUID,
			ClientMsgNo:         msg.ClientMsgNo,
			Payload:             cloneBytes(msg.Payload),
			PublicationMetadata: cloneBytes(msg.PublicationMetadata),
			ServerTimestampMS:   msg.ServerTimestampMS,
			RedDot:              msg.RedDot,
			Expire:              msg.Expire,
		})
	}
	return out, page.HasMore, page.NextBeforeMessageID, nil
}

// AppendLeaderBatch appends leader records for multiple channels through one message DB batch request when possible.
func (f *MessageDBFactory) AppendLeaderBatch(ctx context.Context, items []AppendLeaderBatchItem) []AppendLeaderBatchResult {
	return f.AppendLeaderBatchInto(ctx, items, nil)
}

const (
	// Align retained batch scratch capacity with replication's 256-item quorum
	// batch ceiling and freelist bound with peak peer+local worker concurrency (64).
	maxPooledLeaderBatchCap        = 256
	maxPooledLeaderBatchRecordsCap = 1024
	maxPooledLeaderBatchFree       = 64
	maxPooledLeaderBatchBgFree     = 16
)

func nextPooledLeaderBatchCap(want, maxCap int) int {
	n := 16
	if maxCap > maxPooledLeaderBatchCap {
		n = 32
	}
	for n < want {
		n *= 2
	}
	if want <= maxCap && n > maxCap {
		return maxCap
	}
	return n
}

type appendLeaderBatchScratch struct {
	keyItems   []messagedb.AppendBatchKeyItem
	itemIndex  []int
	msgRecords []messagedb.AppendMessageRecord
	dbResults  []messagedb.AppendBatchResult
}

func (f *MessageDBFactory) borrowAppendLeaderBatchScratch() *appendLeaderBatchScratch {
	return f.borrowAppendLeaderBatchScratchFor(false)
}

func (f *MessageDBFactory) borrowAppendLeaderBatchScratchFor(trailing bool) *appendLeaderBatchScratch {
	if f != nil {
		f.leaderBatchScratchMu.Lock()
		if trailing {
			if n := len(f.bgLeaderBatchScratchFree); n > 0 {
				s := f.bgLeaderBatchScratchFree[n-1]
				f.bgLeaderBatchScratchFree[n-1] = nil
				f.bgLeaderBatchScratchFree = f.bgLeaderBatchScratchFree[:n-1]
				f.leaderBatchScratchMu.Unlock()
				return s
			}
			f.leaderBatchScratchMu.Unlock()
			return &appendLeaderBatchScratch{}
		}
		if n := len(f.leaderBatchScratchFree); n > 0 {
			s := f.leaderBatchScratchFree[n-1]
			f.leaderBatchScratchFree[n-1] = nil
			f.leaderBatchScratchFree = f.leaderBatchScratchFree[:n-1]
			f.leaderBatchScratchMu.Unlock()
			return s
		}
		f.leaderBatchScratchMu.Unlock()
	}
	return &appendLeaderBatchScratch{}
}

func (f *MessageDBFactory) releaseAppendLeaderBatchScratch(s *appendLeaderBatchScratch) {
	f.releaseAppendLeaderBatchScratchFor(false, s)
}

func (f *MessageDBFactory) releaseAppendLeaderBatchScratchFor(trailing bool, s *appendLeaderBatchScratch) {
	if s == nil {
		return
	}
	clear(s.keyItems)
	if cap(s.keyItems) <= maxPooledLeaderBatchCap {
		s.keyItems = s.keyItems[:0]
	} else {
		s.keyItems = nil
	}
	if cap(s.itemIndex) <= maxPooledLeaderBatchCap {
		s.itemIndex = s.itemIndex[:0]
	} else {
		s.itemIndex = nil
	}
	clear(s.msgRecords)
	if cap(s.msgRecords) <= maxPooledLeaderBatchRecordsCap {
		s.msgRecords = s.msgRecords[:0]
	} else {
		s.msgRecords = nil
	}
	clear(s.dbResults)
	if cap(s.dbResults) <= maxPooledLeaderBatchCap {
		s.dbResults = s.dbResults[:0]
	} else {
		s.dbResults = nil
	}
	if f == nil {
		return
	}
	f.leaderBatchScratchMu.Lock()
	if !f.leaderBatchScratchClosed {
		if trailing {
			if len(f.bgLeaderBatchScratchFree) < maxPooledLeaderBatchBgFree {
				f.bgLeaderBatchScratchFree = append(f.bgLeaderBatchScratchFree, s)
			}
		} else if len(f.leaderBatchScratchFree) < maxPooledLeaderBatchFree {
			f.leaderBatchScratchFree = append(f.leaderBatchScratchFree, s)
		}
	}
	f.leaderBatchScratchMu.Unlock()
}

func hasPublicationMetadata(records []ch.Record) bool {
	for i := range records {
		if len(records[i].PublicationMetadata) != 0 {
			return true
		}
	}
	return false
}

// SupportsBorrowedSyncPayloads reports that MessageDBFactory synchronously
// serializes record Payload and PublicationMetadata bytes into durable storage
// write batches before returning from AppendLeaderBatchInto, AppendLeader, or
// PrepareMQTTStorage and never retains caller-owned payload or record slices.
func (f *MessageDBFactory) SupportsBorrowedSyncPayloads() bool {
	return f != nil
}

// AppendLeaderBatchInto appends leader records for multiple channels into
// resultsDst when it has sufficient capacity, routing native records directly
// through structured AppendMessageRecord entries without intermediate binary
// encode/decode round-trips.
func (f *MessageDBFactory) AppendLeaderBatchInto(ctx context.Context, items []AppendLeaderBatchItem, resultsDst []AppendLeaderBatchResult) []AppendLeaderBatchResult {
	var results []AppendLeaderBatchResult
	if cap(resultsDst) >= len(items) {
		results = resultsDst[:len(items)]
		clear(results)
	} else {
		allocCap := len(items)
		if resultsDst != nil && allocCap <= maxPooledLeaderBatchCap {
			allocCap = nextPooledLeaderBatchCap(allocCap, maxPooledLeaderBatchCap)
		}
		results = make([]AppendLeaderBatchResult, len(items), allocCap)
	}
	if len(items) == 0 {
		return results
	}
	if err := f.availabilityError(); err != nil {
		for i := range results {
			results[i].Err = err
			results[i].Outcome = AppendOutcomeDefinitelyNotWritten
		}
		return results
	}
	trailing := items[0].Request.Class == AppendClassTrailing
	scratch := f.borrowAppendLeaderBatchScratchFor(trailing)
	nItems := len(items)
	if cap(scratch.keyItems) < nItems {
		allocCap := nItems
		if allocCap <= maxPooledLeaderBatchCap {
			allocCap = nextPooledLeaderBatchCap(allocCap, maxPooledLeaderBatchCap)
		}
		scratch.keyItems = make([]messagedb.AppendBatchKeyItem, 0, allocCap)
	}
	if cap(scratch.itemIndex) < nItems {
		allocCap := nItems
		if allocCap <= maxPooledLeaderBatchCap {
			allocCap = nextPooledLeaderBatchCap(allocCap, maxPooledLeaderBatchCap)
		}
		scratch.itemIndex = make([]int, 0, allocCap)
	}
	totalRecords := 0
	for i := range items {
		totalRecords += len(items[i].Request.Records)
	}
	if cap(scratch.msgRecords) < totalRecords {
		allocCap := totalRecords
		if allocCap <= maxPooledLeaderBatchRecordsCap {
			allocCap = nextPooledLeaderBatchCap(allocCap, maxPooledLeaderBatchRecordsCap)
		}
		scratch.msgRecords = make([]messagedb.AppendMessageRecord, 0, allocCap)
	}
	keyItems := scratch.keyItems[:0]
	itemIndex := scratch.itemIndex[:0]
	msgRecords := scratch.msgRecords[:0]
	defer func() {
		scratch.keyItems = keyItems
		scratch.itemIndex = itemIndex
		scratch.msgRecords = msgRecords
		f.releaseAppendLeaderBatchScratchFor(trailing, scratch)
	}()
	for i, item := range items {
		if !item.Request.Class.Valid() {
			results[i].Err = ch.ErrInvalidConfig
			results[i].Outcome = AppendOutcomeDefinitelyNotWritten
			continue
		}
		var (
			records  []channel.Record
			messages []messagedb.AppendMessageRecord
			err      error
		)
		if len(item.Request.Records) > 0 {
			if hasPublicationMetadata(item.Request.Records) {
				records, err = encodeRecordsForMessageDB(item.ChannelID, item.Request.Records)
				if err != nil {
					results[i].Err = err
					results[i].Outcome = AppendOutcomeDefinitelyNotWritten
					continue
				}
			} else {
				recStart := len(msgRecords)
				for j := range item.Request.Records {
					record := &item.Request.Records[j]
					msgRecords = append(msgRecords, messagedb.AppendMessageRecord{
						Message: channel.Message{
							MessageID:         record.ID,
							MessageSeq:        record.Index,
							Framer:            frame.Framer{SyncOnce: record.SyncOnce, RedDot: record.RedDot},
							Setting:           frame.Setting(record.Setting),
							Expire:            record.Expire,
							ChannelID:         item.ChannelID.ID,
							ChannelType:       item.ChannelID.Type,
							FromUID:           record.FromUID,
							ClientMsgNo:       record.ClientMsgNo,
							ServerTimestampMS: record.ServerTimestampMS,
							Payload:           record.Payload,
						},
						Epoch:     record.Epoch,
						SizeBytes: dbCompatibleMessageEncodedSize(item.ChannelID.ID, record),
					})
				}
				recEnd := len(msgRecords)
				messages = msgRecords[recStart:recEnd:recEnd]
			}
		}
		var (
			writerVal    messagedb.AuthorityPromise
			hasWriterVal bool
		)
		if w := item.Request.WriterAuthority; w != nil {
			writerVal = messagedb.AuthorityPromise{
				ChannelEpoch: w.ChannelEpoch,
				LeaderTerm:   w.LeaderTerm,
				FenceVersion: w.FenceVersion,
			}
			hasWriterVal = true
		}
		keyItems = append(keyItems, messagedb.AppendBatchKeyItem{
			CommitObservation:         item.Request.CommitObservation,
			ChannelKey:                channel.ChannelKey(item.ChannelKey),
			ChannelID:                 channel.ChannelID{ID: item.ChannelID.ID, Type: item.ChannelID.Type},
			Records:                   records,
			Messages:                  messages,
			Class:                     messageDBAppendBatchClass(item.Request.Class),
			Committed:                 item.Request.Committed,
			ServerAllocatedMessageIDs: item.Request.ServerAllocatedMessageIDs,
			ExactBaseOffset:           item.Request.ExactBaseOffset,
			ExpectedBaseOffset:        item.Request.ExpectedBaseOffset,
			Proposal:                  item.Request.Proposal,
			WriterAuthorityValue:      writerVal,
			HasWriterAuthorityValue:   hasWriterVal,
		})
		itemIndex = append(itemIndex, i)
	}
	if len(keyItems) == 0 {
		return results
	}
	dbResults := f.engine.StoreAppendBatchByKeyInto(ctx, keyItems, scratch.dbResults[:0])
	scratch.dbResults = dbResults
	if len(dbResults) != len(itemIndex) {
		for _, idx := range itemIndex {
			results[idx].Err = ch.ErrInvalidConfig
			results[idx].Outcome = AppendOutcomeUnknown
		}
		return results
	}
	for i, origIdx := range itemIndex {
		dbResult := dbResults[i]
		err := f.mapError(dbResult.Err)
		if len(items[origIdx].Request.Records) == 0 {
			results[origIdx] = AppendLeaderBatchResult{BaseOffset: dbResult.BaseOffset + 1, LastOffset: dbResult.BaseOffset, Outcome: dbResult.Outcome, Err: err}
			continue
		}
		results[origIdx] = AppendLeaderBatchResult{BaseOffset: dbResult.BaseOffset + 1, LastOffset: dbResult.LastOffset, Outcome: dbResult.Outcome, Err: err}
		results[origIdx].NeedFrom = dbResult.NeedFrom
	}
	return results
}

// ApplyFollowerBatch applies follower records for multiple channels through one message DB batch request when possible.
func (f *MessageDBFactory) ApplyFollowerBatch(ctx context.Context, items []ApplyFollowerBatchItem) []ApplyFollowerBatchResult {
	results := make([]ApplyFollowerBatchResult, len(items))
	if len(items) == 0 {
		return results
	}
	if err := f.availabilityError(); err != nil {
		for i := range results {
			results[i].Err = err
		}
		return results
	}
	var (
		dbItemsStack       [8]messagedb.ApplyFetchBatchItem
		acquiredStack      [8]batchAcquiredStore
		checkpointHWsStack [8]uint64
		dbItems            []messagedb.ApplyFetchBatchItem
		acquired           []batchAcquiredStore
		checkpointHWs      []uint64
	)
	if len(items) <= len(dbItemsStack) {
		dbItems = dbItemsStack[:0]
		acquired = acquiredStack[:0]
		checkpointHWs = checkpointHWsStack[:0]
	} else {
		dbItems = make([]messagedb.ApplyFetchBatchItem, 0, len(items))
		acquired = make([]batchAcquiredStore, 0, len(items))
		checkpointHWs = make([]uint64, 0, len(items))
	}
	defer func() {
		for _, item := range acquired {
			if err := mapMessageDBAdapterError(item.store.Close()); err != nil && results[item.index].Err == nil {
				results[item.index].Err = err
			}
		}
	}()
	for i, item := range items {
		records, err := encodeRecordsForMessageDB(item.ChannelID, item.Request.Records)
		if err != nil {
			results[i].Err = err
			continue
		}
		dbStore, err := f.engine.ForChannel(channel.ChannelKey(item.ChannelKey), channel.ChannelID{ID: item.ChannelID.ID, Type: item.ChannelID.Type})
		if err != nil {
			results[i].Err = f.mapError(err)
			continue
		}
		checkpointHW := followerApplyCheckpointHW(records, item.Request.LeaderHW)
		dbItems = append(dbItems, messagedb.ApplyFetchBatchItem{
			Store: dbStore,
			Request: channel.ApplyFetchStoreRequest{
				Records:      records,
				CheckpointHW: checkpointHW,
			},
		})
		acquired = append(acquired, batchAcquiredStore{index: i, store: dbStore})
		checkpointHWs = append(checkpointHWs, checkpointHWValue(checkpointHW))
	}
	dbResults := messagedb.StoreApplyFetchTrustedBatch(ctx, dbItems)
	if len(dbResults) != len(acquired) {
		for _, item := range acquired {
			results[item.index].Err = ch.ErrInvalidConfig
		}
		return results
	}
	for i, acquiredItem := range acquired {
		results[acquiredItem.index] = ApplyFollowerBatchResult{
			LEO:          dbResults[i].LEO,
			CheckpointHW: checkpointHWs[i],
			Err:          f.mapError(dbResults[i].Err),
		}
	}
	return results
}

// StoreCheckpointBatch persists monotonic checkpoint HW updates without taking foreground append locks.
func (f *MessageDBFactory) StoreCheckpointBatch(ctx context.Context, items []StoreCheckpointBatchItem) []StoreCheckpointBatchResult {
	results := make([]StoreCheckpointBatchResult, len(items))
	if len(items) == 0 {
		return results
	}
	if err := f.availabilityError(); err != nil {
		for i := range results {
			results[i].Err = err
		}
		return results
	}
	var stackItems [8]messagedb.CheckpointHWByKeyItem
	var dbItems []messagedb.CheckpointHWByKeyItem
	if len(items) <= len(stackItems) {
		dbItems = stackItems[:len(items)]
	} else {
		dbItems = make([]messagedb.CheckpointHWByKeyItem, len(items))
	}
	for i, item := range items {
		dbItems[i] = messagedb.CheckpointHWByKeyItem{
			Key: channel.ChannelKey(item.ChannelKey),
			ID:  channel.ChannelID{ID: item.ChannelID.ID, Type: item.ChannelID.Type},
			HW:  item.Checkpoint.HW,
		}
	}
	dbResults := f.engine.StoreCheckpointHWMonotonicBatchByKey(ctx, dbItems)
	if len(dbResults) != len(items) {
		for i := range results {
			results[i].Err = ch.ErrInvalidConfig
		}
		return results
	}
	for i := range dbResults {
		results[i].Err = f.mapError(dbResults[i].Err)
	}
	return results
}

// PromiseAuthorityBatch combines admitted promises without adding a collection
// window or changing their durability, cancellation, or per-item error contract.
func (f *MessageDBFactory) PromiseAuthorityBatch(ctx context.Context, items []AuthorityPromiseBatchItem) []error {
	results := make([]error, len(items))
	if len(items) == 0 {
		return results
	}
	if err := f.availabilityError(); err != nil {
		for i := range results {
			results[i] = err
		}
		return results
	}
	var stackItems [8]messagedb.AuthorityPromiseByKeyItem
	var dbItems []messagedb.AuthorityPromiseByKeyItem
	if len(items) <= len(stackItems) {
		dbItems = stackItems[:len(items)]
	} else {
		dbItems = make([]messagedb.AuthorityPromiseByKeyItem, len(items))
	}
	for i, item := range items {
		dbItems[i] = messagedb.AuthorityPromiseByKeyItem{
			Key: channel.ChannelKey(item.ChannelKey),
			ID:  channel.ChannelID{ID: item.ChannelID.ID, Type: item.ChannelID.Type},
			Promise: messagedb.AuthorityPromise{
				ChannelEpoch: item.Promise.ChannelEpoch,
				LeaderTerm:   item.Promise.LeaderTerm,
				FenceVersion: item.Promise.FenceVersion,
			},
		}
	}
	dbResults := f.engine.PromiseAuthorityBatchByKey(ctx, dbItems)
	for i, err := range dbResults {
		results[i] = f.mapError(err)
	}
	return results
}

// Close closes the wrapped message DB engine.
func (f *MessageDBFactory) Close() error {
	if f == nil || f.engine == nil {
		return nil
	}
	f.closed.Store(true)
	f.leaderBatchScratchMu.Lock()
	f.leaderBatchScratchClosed = true
	f.leaderBatchScratchFree = nil
	f.bgLeaderBatchScratchFree = nil
	f.leaderBatchScratchMu.Unlock()
	return mapMessageDBAdapterError(f.engine.Close())
}

func (f *MessageDBFactory) availabilityError() error {
	if f == nil || f.engine == nil {
		return ch.ErrInvalidConfig
	}
	if f.closed.Load() {
		return ch.ErrClosed
	}
	return nil
}

func (f *MessageDBFactory) mapError(err error) error {
	mapped := mapMessageDBAdapterError(err)
	if mapped == nil || f == nil || !f.closed.Load() {
		return mapped
	}
	if errors.Is(mapped, context.Canceled) || errors.Is(mapped, context.DeadlineExceeded) {
		return mapped
	}
	return ch.ErrClosed
}

type batchAcquiredStore struct {
	// index preserves alignment with the caller's batch item.
	index int
	// store is the acquired lease that must close before batch return.
	store *messagedb.ChannelStore
}

func mapMessageDBAdapterError(err error) error {
	if errors.Is(err, channel.ErrClosed) {
		return ch.ErrClosed
	}
	if errors.Is(err, channel.ErrBackpressured) {
		return ch.ErrBackpressured
	}
	if errors.Is(err, channel.ErrCorruptState) {
		return ch.ErrLogConflict
	}
	if errors.Is(err, channel.ErrStaleAuthority) {
		// A lower writer than the replica's durable authority promise; the
		// exchange maps this definitely-unwritten result to ReplicateStaleFence.
		return ch.ErrStaleMeta
	}
	return err
}

type messageDBChannelStoreAdapter struct {
	// store is the compatibility lease owned by this adapter.
	store *messagedb.ChannelStore
	// id is the logical channel identity used by record encoding and lookups.
	id ch.ChannelID
	// owner exposes factory shutdown without probing the physical store.
	owner *MessageDBFactory

	// closed provides a lock-free rejection path for post-close operations.
	closed atomic.Bool
	// closeOnce releases store exactly once.
	closeOnce sync.Once
	// closeErr preserves the terminal lease release result.
	closeErr error
}

func (a *messageDBChannelStoreAdapter) ensureOpen() error {
	if a == nil || a.store == nil || a.owner == nil {
		return ch.ErrInvalidConfig
	}
	if a.closed.Load() || a.owner.closed.Load() {
		return ch.ErrClosed
	}
	return nil
}

func (a *messageDBChannelStoreAdapter) mapError(err error) error {
	return mapMessageDBAdapterError(err)
}

func (a *messageDBChannelStoreAdapter) Load(ctx context.Context) (InitialState, error) {
	if err := a.ensureOpen(); err != nil {
		return InitialState{}, err
	}
	if err := ctx.Err(); err != nil {
		return InitialState{}, err
	}
	leo, err := a.store.LEOWithError()
	if err != nil {
		return InitialState{}, a.mapError(err)
	}
	checkpoint, err := a.store.LoadCheckpoint()
	if err != nil && !errors.Is(err, channel.ErrEmptyState) {
		return InitialState{}, a.mapError(err)
	}
	hw := minUint64(checkpoint.HW, leo)
	return InitialState{LEO: leo, HW: hw, CheckpointHW: hw}, nil
}

// LoadPersistedFrontier avoids decoding an unused checkpoint for a disk-only
// preview. The canonical MessageDB lease still owns LEO recovery and admission.
func (a *messageDBChannelStoreAdapter) LoadPersistedFrontier(ctx context.Context) (uint64, error) {
	if err := a.ensureOpen(); err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	leo, err := a.store.LEOWithError()
	return leo, a.mapError(err)
}

// LoadExactState returns one append/checkpoint-consistent exact durable
// frontier from the underlying MessageDB store.
func (a *messageDBChannelStoreAdapter) LoadExactState(ctx context.Context) (ExactState, error) {
	if err := a.ensureOpen(); err != nil {
		return ExactState{}, err
	}
	frontier, err := a.store.LoadDurableFrontier(ctx)
	if err != nil {
		return ExactState{}, a.mapError(err)
	}
	return ExactState{
		InitialState: InitialState{
			LEO: frontier.LEO, HW: frontier.Committed, CheckpointHW: frontier.Committed,
		},
		Manifest: frontier.Manifest, TailIdentity: frontier.TailIdentity,
	}, nil
}

// LoadExactRecoveryState returns one append/checkpoint-consistent frontier and
// the requested exact entry identities from MessageDB.
func (a *messageDBChannelStoreAdapter) LoadExactRecoveryState(ctx context.Context, indexes []uint64) (ExactRecoveryState, error) {
	if err := a.ensureOpen(); err != nil {
		return ExactRecoveryState{}, err
	}
	recovery, err := a.store.LoadDurableRecovery(ctx, indexes)
	if err != nil {
		return ExactRecoveryState{}, a.mapError(err)
	}
	result := ExactRecoveryState{
		ExactState: ExactState{
			InitialState: InitialState{
				LEO: recovery.LEO, HW: recovery.Committed, CheckpointHW: recovery.Committed,
			},
			Manifest: recovery.Manifest, TailIdentity: recovery.TailIdentity,
		},
		Entries: make([]ExactEntryProbe, len(recovery.Entries)),
	}
	for index, entry := range recovery.Entries {
		result.Entries[index] = ExactEntryProbe{
			Index: entry.Index, Present: entry.Present, Identity: entry.Identity,
		}
	}
	return result, nil
}

// LoadExactProposal maps one MessageDB command-index hit back to shared
// semantic Channel records.
func (a *messageDBChannelStoreAdapter) LoadExactProposal(ctx context.Context, req ExactProposalRequest) (ExactProposal, bool, error) {
	if err := a.ensureOpen(); err != nil {
		return ExactProposal{}, false, err
	}
	proposal, present, err := a.store.LoadDurableProposal(ctx, req.CommandID, req.MaxRecords, req.MaxBytes)
	if err != nil || !present {
		return ExactProposal{}, present, a.mapError(err)
	}
	records := make([]ch.Record, len(proposal.Records))
	for index, record := range proposal.Records {
		records[index] = fromDBRecord(record)
	}
	return ExactProposal{Manifest: proposal.Manifest, Records: records}, true, nil
}

// ReplaceRecoverySuffix maps the recovery-only exact replacement to one
// atomic MessageDB mutation.
func (a *messageDBChannelStoreAdapter) ReplaceRecoverySuffix(ctx context.Context, req ReplaceRecoverySuffixRequest) (ReplaceRecoverySuffixResult, error) {
	if err := a.ensureOpen(); err != nil {
		return replaceRecoverySuffixErrorResult(err), err
	}
	if err := ctx.Err(); err != nil {
		return replaceRecoverySuffixErrorResult(err), err
	}
	proposals := make([]messagedb.RecoveryProposal, len(req.Proposals))
	for index, proposal := range req.Proposals {
		records, err := a.encodeRecords(proposal.Records)
		if err != nil {
			return replaceRecoverySuffixErrorResult(err), err
		}
		proposals[index] = messagedb.RecoveryProposal{
			Manifest: proposal.Manifest,
			Records:  records,
		}
	}
	result, err := a.store.ReplaceRecoverySuffix(ctx, messagedb.ReplaceRecoverySuffixRequest{
		Expected: messagedb.DurableFrontier{
			LEO: req.Expected.LEO, Committed: req.Expected.HW,
			Manifest: req.Expected.Manifest, TailIdentity: req.Expected.TailIdentity,
		},
		KeepThrough: req.KeepThrough,
		Proposals:   proposals,
		Committed:   req.Committed,
	})
	err = a.mapError(err)
	return ReplaceRecoverySuffixResult{LastOffset: result.LastOffset, Outcome: result.Outcome}, err
}

// ReadExactRecoveryPage maps one MessageDB donor page into shared Channel
// records while preserving the exact frontier and entry identities.
func (a *messageDBChannelStoreAdapter) ReadExactRecoveryPage(ctx context.Context, req ExactRecoveryPageRequest) (ExactRecoveryPage, error) {
	if err := a.ensureOpen(); err != nil {
		return ExactRecoveryPage{}, err
	}
	page, err := a.store.ReadDurableRecoveryPage(ctx, messagedb.DurableRecoveryPageRequest{
		From: req.From, Through: req.Through, MaxBytes: req.MaxBytes,
	})
	if err != nil {
		return ExactRecoveryPage{}, a.mapError(err)
	}
	result := ExactRecoveryPage{
		ExactState: ExactState{
			InitialState: InitialState{
				LEO: page.LEO, HW: page.Committed, CheckpointHW: page.Committed,
			},
			Manifest: page.Manifest, TailIdentity: page.TailIdentity,
		},
		Records: make([]ch.Record, len(page.Records)),
		Entries: make([]ExactEntryProbe, len(page.Entries)),
	}
	for index, record := range page.Records {
		result.Records[index] = fromDBRecord(record)
	}
	for index, entry := range page.Entries {
		result.Entries[index] = ExactEntryProbe{Index: entry.Index, Present: entry.Present, Identity: entry.Identity}
	}
	return result, nil
}

func (a *messageDBChannelStoreAdapter) AppendLeader(ctx context.Context, req AppendLeaderRequest) (AppendLeaderResult, error) {
	if err := a.ensureOpen(); err != nil {
		return appendLeaderErrorResult(err), err
	}
	if !req.Class.Valid() {
		return appendLeaderErrorResult(ch.ErrInvalidConfig), ch.ErrInvalidConfig
	}
	if err := ctx.Err(); err != nil {
		return appendLeaderErrorResult(err), err
	}
	records, err := a.encodeRecords(req.Records)
	if err != nil {
		return appendLeaderErrorResult(err), err
	}
	results := messagedb.StoreAppendBatch(ctx, []messagedb.AppendBatchItem{{
		CommitObservation:         req.CommitObservation,
		Store:                     a.store,
		Records:                   records,
		Class:                     messageDBAppendBatchClass(req.Class),
		Committed:                 req.Committed,
		ServerAllocatedMessageIDs: req.ServerAllocatedMessageIDs,
		ExactBaseOffset:           req.ExactBaseOffset,
		ExpectedBaseOffset:        req.ExpectedBaseOffset,
		Proposal:                  req.Proposal,
		WriterAuthority:           messageDBWriterAuthority(req.WriterAuthority),
	}})
	if len(results) != 1 {
		return AppendLeaderResult{Outcome: AppendOutcomeUnknown}, ch.ErrInvalidConfig
	}
	result := results[0]
	err = a.mapError(result.Err)
	lastOffset := result.LastOffset
	if len(records) == 0 {
		lastOffset = result.BaseOffset
	}
	return AppendLeaderResult{BaseOffset: result.BaseOffset + 1, LastOffset: lastOffset, NeedFrom: result.NeedFrom, Outcome: result.Outcome}, err
}

func messageDBAppendBatchClass(class AppendClass) messagedb.AppendBatchClass {
	switch class {
	case AppendClassFollowerQuorum:
		return messagedb.AppendBatchClassFollowerQuorum
	case AppendClassTrailing:
		return messagedb.AppendBatchClassTrailing
	default:
		return messagedb.AppendBatchClassLeaderQuorum
	}
}

func (a *messageDBChannelStoreAdapter) ApplyFollower(ctx context.Context, req ApplyFollowerRequest) (ApplyFollowerResult, error) {
	if err := a.ensureOpen(); err != nil {
		return ApplyFollowerResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return ApplyFollowerResult{}, err
	}
	records, err := encodeRecordsForMessageDB(a.id, req.Records)
	if err != nil {
		return ApplyFollowerResult{}, err
	}
	checkpointHW := followerApplyCheckpointHW(records, req.LeaderHW)
	leo, err := storeApplyFetchRecords(a.store, channel.ApplyFetchStoreRequest{
		Records:      records,
		CheckpointHW: checkpointHW,
	})
	if err != nil {
		return ApplyFollowerResult{}, a.mapError(err)
	}
	return ApplyFollowerResult{LEO: leo, CheckpointHW: checkpointHWValue(checkpointHW)}, nil
}

func followerApplyCheckpointHW(records []channel.Record, leaderHW uint64) *uint64 {
	if leaderHW == 0 || len(records) == 0 {
		return nil
	}
	hw := minUint64(leaderHW, records[len(records)-1].Index)
	if hw == 0 {
		return nil
	}
	return &hw
}

func checkpointHWValue(hw *uint64) uint64 {
	if hw == nil {
		return 0
	}
	return *hw
}

func (a *messageDBChannelStoreAdapter) ReadCommitted(ctx context.Context, req ReadCommittedRequest) (ReadCommittedResult, error) {
	if err := a.ensureOpen(); err != nil {
		return ReadCommittedResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return ReadCommittedResult{}, err
	}
	if req.MessageID != 0 || req.ClientMsgNo != "" {
		return a.readIndexedCommitted(ctx, req)
	}
	readFrom := req.FromSeq
	if !req.Reverse && req.MinSeq > 0 && readFrom < req.MinSeq {
		readFrom = req.MinSeq
	}
	if req.Reverse && req.MinSeq > 0 && readFrom < req.MinSeq {
		return ReadCommittedResult{NextSeq: readFrom}, nil
	}
	if !req.Reverse && req.MaxSeq > 0 && req.MinSeq > 0 && req.MaxSeq < req.MinSeq {
		return ReadCommittedResult{NextSeq: readFrom}, nil
	}
	capHint := 16
	if req.Limit > 0 {
		capHint = req.Limit
		if capHint > 256 {
			capHint = 256
		}
	}
	out := chMessageSlicePool.MakeCap(readpool.FromContext(ctx), capHint)
	next := readFrom
	var (
		cmnBuf       strings.Builder
		cmnRefsStack [64]persistedMessageCMNRef
		cmnRefs      = cmnRefsStack[:0]
		lastFromBuf  [128]byte
		lastFromLen  int
		lastFromOff  int
		lastFromEnd  int
		hasLastFrom  bool
	)
	// Stream messages directly into out without intermediate []messageRow or
	// []channel.Message slices while packing deferred ClientMsgNo and FromUID
	// strings into one immutable chunk and preserving exact NextSeq semantics.
	err := a.store.VisitMessagesBySeqDeferred(ctx, readFrom, 0, req.MaxSeq, req.Limit, req.MaxBytes, req.Reverse, func(msg channel.Message, rawCMN []byte, rawFrom []byte) bool {
		if req.MinSeq > 0 && msg.MessageSeq < req.MinSeq {
			if req.Reverse {
				next = req.MinSeq - 1
				return false
			}
			return true
		}
		if req.MaxSeq > 0 && msg.MessageSeq > req.MaxSeq {
			if req.Reverse {
				return true
			}
			return false
		}
		flatIdx := len(out)
		out = append(out, fromOwnedDBMessage(msg))
		if len(rawCMN) > 0 {
			if cmnBuf.Len() == 0 && capHint > 1 {
				cmnBuf.Grow(min(capHint*32, 4096))
			}
			off := cmnBuf.Len()
			cmnBuf.Write(rawCMN)
			cmnRefs = append(cmnRefs, persistedMessageCMNRef{flatIdx: flatIdx, off: off, end: cmnBuf.Len()})
		}
		if len(rawFrom) > 0 {
			if hasLastFrom && len(rawFrom) == lastFromLen && bytes.Equal(rawFrom, lastFromBuf[:lastFromLen]) {
				cmnRefs = append(cmnRefs, persistedMessageCMNRef{flatIdx: flatIdx, isFromUID: true, off: lastFromOff, end: lastFromEnd})
			} else {
				if cmnBuf.Len() == 0 && capHint > 1 {
					cmnBuf.Grow(min(capHint*32, 4096))
				}
				off := cmnBuf.Len()
				cmnBuf.Write(rawFrom)
				end := cmnBuf.Len()
				cmnRefs = append(cmnRefs, persistedMessageCMNRef{flatIdx: flatIdx, isFromUID: true, off: off, end: end})
				if len(rawFrom) <= len(lastFromBuf) {
					lastFromLen = copy(lastFromBuf[:], rawFrom)
					lastFromOff = off
					lastFromEnd = end
					hasLastFrom = true
				} else {
					hasLastFrom = false
				}
			}
		}
		if req.Reverse {
			if msg.MessageSeq == 0 {
				next = 0
			} else {
				next = msg.MessageSeq - 1
			}
		} else {
			next = msg.MessageSeq + 1
		}
		return true
	})
	if err != nil {
		return ReadCommittedResult{}, a.mapError(err)
	}
	if len(cmnRefs) > 0 {
		cmnPool := cmnBuf.String()
		for _, ref := range cmnRefs {
			if ref.isFromUID {
				out[ref.flatIdx].FromUID = cmnPool[ref.off:ref.end]
			} else {
				out[ref.flatIdx].ClientMsgNo = cmnPool[ref.off:ref.end]
			}
		}
	}
	return ReadCommittedResult{Messages: out, NextSeq: next}, nil
}

func (a *messageDBChannelStoreAdapter) LookupMessageByID(ctx context.Context, messageID uint64) (ch.Message, bool, error) {
	if err := a.ensureOpen(); err != nil {
		return ch.Message{}, false, err
	}
	if err := ctx.Err(); err != nil {
		return ch.Message{}, false, err
	}
	if messageID == 0 {
		return ch.Message{}, false, nil
	}
	msg, ok, err := a.store.GetMessageByMessageID(messageID)
	if err != nil || !ok {
		return ch.Message{}, ok, a.mapError(err)
	}
	return fromOwnedDBMessage(msg), true, nil
}

func (a *messageDBChannelStoreAdapter) LookupIdempotency(ctx context.Context, fromUID string, clientMsgNo string) (IdempotencyHit, bool, error) {
	if err := a.ensureOpen(); err != nil {
		return IdempotencyHit{}, false, err
	}
	if err := ctx.Err(); err != nil {
		return IdempotencyHit{}, false, err
	}
	if fromUID == "" || clientMsgNo == "" {
		return IdempotencyHit{}, false, nil
	}
	entry, payloadHash, ok, err := a.store.LookupIdempotency(channel.IdempotencyKey{
		ChannelID:   channel.ChannelID{ID: a.id.ID, Type: a.id.Type},
		FromUID:     fromUID,
		ClientMsgNo: clientMsgNo,
	})
	if err != nil || !ok {
		return IdempotencyHit{}, ok, a.mapError(err)
	}
	msg, ok, err := a.store.GetMessageBySeq(entry.MessageSeq)
	if err != nil || !ok {
		return IdempotencyHit{}, ok, a.mapError(err)
	}
	msg.MessageSeq = entry.MessageSeq
	msg.MessageID = entry.MessageID
	return IdempotencyHit{Message: fromOwnedDBMessage(msg), PayloadHash: payloadHash}, true, nil
}

// LookupWillIdempotency retains the stored client number as content while
// resolving a separately indexed immutable server intent.
func (a *messageDBChannelStoreAdapter) LookupWillIdempotency(ctx context.Context, fromUID, serverKey string) (IdempotencyHit, bool, error) {
	if err := a.ensureOpen(); err != nil {
		return IdempotencyHit{}, false, err
	}
	if err := ctx.Err(); err != nil {
		return IdempotencyHit{}, false, err
	}
	entry, payloadHash, ok, err := a.store.LookupWillIdempotency(ctx, fromUID, serverKey)
	if err != nil || !ok {
		return IdempotencyHit{}, ok, a.mapError(err)
	}
	msg, ok, err := a.store.GetMessageBySeq(entry.MessageSeq)
	if err != nil || !ok {
		return IdempotencyHit{}, ok, a.mapError(err)
	}
	if msg.MessageID != entry.MessageID {
		return IdempotencyHit{}, false, ch.ErrLogConflict
	}
	return IdempotencyHit{Message: fromOwnedDBMessage(msg), PayloadHash: payloadHash}, true, nil
}

// LookupWillReceipt preserves compact publication proof after ordinary body
// cleanup without weakening the local checkpoint/evidence checks in storage.
func (a *messageDBChannelStoreAdapter) LookupWillReceipt(ctx context.Context, fromUID, serverKey string) (ch.WillReceipt, bool, error) {
	if err := a.ensureOpen(); err != nil {
		return ch.WillReceipt{}, false, err
	}
	if ctx == nil {
		return ch.WillReceipt{}, false, ch.ErrInvalidConfig
	}
	receipt, found, err := a.store.LookupWillReceipt(ctx, fromUID, serverKey)
	if err != nil {
		if errors.Is(err, channel.ErrInvalidArgument) {
			return ch.WillReceipt{}, false, ch.ErrInvalidConfig
		}
		if errors.Is(err, channel.ErrCorruptValue) {
			return ch.WillReceipt{}, false, ch.ErrLogConflict
		}
		return ch.WillReceipt{}, false, a.mapError(err)
	}
	if !found {
		return ch.WillReceipt{}, false, nil
	}
	out := ch.WillReceipt{MessageID: receipt.MessageID, MessageSeq: receipt.MessageSeq,
		ServerTimestampMS: receipt.ServerTimestampMS, ContentHash: receipt.ContentHash}
	if !out.Valid() {
		return ch.WillReceipt{}, false, ch.ErrLogConflict
	}
	return out, true, nil
}

// CountOrdinaryMessages preserves the caller's authoritative committed range.
func (a *messageDBChannelStoreAdapter) CountOrdinaryMessages(ctx context.Context, after, through uint64) (uint64, error) {
	if err := a.ensureOpen(); err != nil {
		return 0, err
	}
	count, err := a.store.CountOrdinaryMessages(ctx, after, through)
	return count, a.mapError(err)
}

func (a *messageDBChannelStoreAdapter) GetLastSenderMessageSeq(ctx context.Context, fromUID string, throughSeq uint64) (uint64, bool, error) {
	if err := a.ensureOpen(); err != nil {
		return 0, false, err
	}
	if err := ctx.Err(); err != nil {
		return 0, false, err
	}
	seq, ok, err := a.store.GetLastSenderMessageSeq(ctx, fromUID, throughSeq)
	return seq, ok, a.mapError(err)
}

func (a *messageDBChannelStoreAdapter) ReadLog(ctx context.Context, req ReadLogRequest) (ReadLogResult, error) {
	if err := a.ensureOpen(); err != nil {
		return ReadLogResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return ReadLogResult{}, err
	}
	fromZeroBased := uint64(0)
	if req.FromOffset > 0 {
		fromZeroBased = req.FromOffset - 1
	}
	records, err := a.store.Read(fromZeroBased, req.MaxBytes)
	if err != nil {
		return ReadLogResult{}, a.mapError(err)
	}
	out := make([]ch.Record, 0, len(records))
	for _, record := range records {
		if req.MaxOffset > 0 && record.Index > req.MaxOffset {
			break
		}
		out = append(out, fromDBRecord(record))
	}
	return ReadLogResult{Records: out}, nil
}

func (a *messageDBChannelStoreAdapter) LoadRetentionState(ctx context.Context) (RetentionState, error) {
	if err := a.ensureOpen(); err != nil {
		return RetentionState{}, err
	}
	if err := ctx.Err(); err != nil {
		return RetentionState{}, err
	}
	state, err := a.store.LoadRetentionState()
	if err != nil {
		return RetentionState{}, a.mapError(err)
	}
	return RetentionState{
		LocalRetentionThroughSeq:    state.LocalRetentionThroughSeq,
		PhysicalRetentionThroughSeq: state.PhysicalRetentionThroughSeq,
		RetainedMaxSeq:              state.RetainedMaxSeq,
	}, nil
}

func (a *messageDBChannelStoreAdapter) AdoptRetentionBoundary(ctx context.Context, throughSeq uint64, cursorName string) (uint64, error) {
	if err := a.ensureOpen(); err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := a.store.AdoptRetentionBoundary(ctx, throughSeq, cursorName); err != nil {
		return 0, a.mapError(err)
	}
	state, err := a.LoadRetentionState(ctx)
	if err != nil {
		return 0, err
	}
	return state.RetainedMaxSeq, nil
}

func (a *messageDBChannelStoreAdapter) TrimMessagesThrough(ctx context.Context, throughSeq uint64, opts RetentionTrimOptions) (RetentionTrimResult, error) {
	if err := a.ensureOpen(); err != nil {
		return RetentionTrimResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return RetentionTrimResult{}, err
	}
	result, err := a.store.TrimMessagesThroughLimit(ctx, throughSeq, messagedb.RetentionTrimOptions{
		MaxMessages: opts.MaxMessages,
		MaxBytes:    opts.MaxBytes,
	})
	if err != nil {
		return RetentionTrimResult{}, a.mapError(err)
	}
	return RetentionTrimResult{
		DeletedThroughSeq: result.DeletedThroughSeq,
		Deleted:           result.Deleted,
		More:              result.More,
	}, nil
}

func (a *messageDBChannelStoreAdapter) ScanExpiredMessagePrefix(ctx context.Context, fromSeq uint64, cutoff time.Time, limit int) (ExpiredPrefixScanResult, error) {
	if err := a.ensureOpen(); err != nil {
		return ExpiredPrefixScanResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return ExpiredPrefixScanResult{}, err
	}
	result, err := a.store.ScanExpiredMessagePrefix(fromSeq, cutoff, limit)
	if err != nil {
		return ExpiredPrefixScanResult{}, a.mapError(err)
	}
	return ExpiredPrefixScanResult{
		FromSeq:    result.FromSeq,
		ThroughSeq: result.ThroughSeq,
		Count:      result.Count,
	}, nil
}

func (a *messageDBChannelStoreAdapter) StoreCheckpoint(ctx context.Context, checkpoint ch.Checkpoint) error {
	if err := a.ensureOpen(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return a.mapError(a.store.StoreCheckpointHWMonotonic(ctx, checkpoint.HW))
}

func (a *messageDBChannelStoreAdapter) LoadCommittedMQTTSource(ctx context.Context, through uint64) (ch.MQTTSourceSnapshot, bool, error) {
	if err := a.ensureOpen(); err != nil {
		return ch.MQTTSourceSnapshot{}, false, err
	}
	source, found, err := a.store.LoadCommittedMQTTSourceState(ctx, through)
	if err != nil || !found {
		return ch.MQTTSourceSnapshot{}, false, a.mapError(err)
	}
	return ch.MQTTSourceSnapshot{Generation: source.Generation, StartAfter: source.StartAfter, CommittedThrough: through}, true, nil
}

func (a *messageDBChannelStoreAdapter) ReadMQTTReplayReadiness(ctx context.Context, through uint64) (ch.MQTTReplayReadiness, error) {
	if err := a.ensureOpen(); err != nil {
		return ch.MQTTReplayReadiness{}, err
	}
	r, err := a.store.ReadMQTTReplayReadiness(ctx, through)
	if err != nil {
		return ch.MQTTReplayReadiness{}, a.mapError(err)
	}
	return ch.MQTTReplayReadiness{CommittedThrough: r.CommittedThrough, AnchorPosition: r.AnchorPosition, RequiredThrough: r.RequiredThrough, Covered: r.Covered}, nil
}

// ReleaseMQTTSourceAtAnchor keeps generation and position as the only inputs;
// the message store derives the watermark and receipt from its durable proof.
func (a *messageDBChannelStoreAdapter) ReleaseMQTTSourceAtAnchor(ctx context.Context, generation string, position uint64) error {
	if err := a.ensureOpen(); err != nil {
		return err
	}
	_, err := a.store.ReleaseMQTTSourceAtAnchor(ctx, generation, position)
	return a.mapError(err)
}

// PrepareMQTTReplay translates storage-owned envelopes without another body
// clone; their lifetime is independent of this temporary store lease.
func (a *messageDBChannelStoreAdapter) PrepareMQTTReplay(ctx context.Context, req ch.MQTTReplayRange) (ch.MQTTReplayPage, error) {
	if err := a.ensureOpen(); err != nil {
		return ch.MQTTReplayPage{}, err
	}
	if !req.Valid() {
		return ch.MQTTReplayPage{}, ch.ErrInvalidConfig
	}
	page, err := a.store.PrepareMQTTReplay(ctx, req.Generation, req.From, req.Through, messagedb.ReadOptions{Limit: req.Limit, MaxBytes: req.MaxBytes})
	if err != nil {
		return ch.MQTTReplayPage{}, a.mapError(err)
	}
	return fromDBMQTTReplayPage(page), nil
}

func fromDBMQTTReplayPrefix(p messagedb.MQTTReplayState) ch.MQTTReplayPrefix {
	return ch.MQTTReplayPrefix{Generation: p.Generation, StartAfter: p.StartAfter, Through: p.Through, TotalBytes: p.TotalBytes, TotalStoredBytes: p.TotalStoredBytes, Digest: p.Digest}
}

func fromDBMQTTReplayPage(page messagedb.MQTTReplayTransfer) ch.MQTTReplayPage {
	out := ch.MQTTReplayPage{Before: fromDBMQTTReplayPrefix(page.Before), After: fromDBMQTTReplayPrefix(page.After), Records: make([]ch.MQTTReplayRecord, len(page.Records))}
	for i, r := range page.Records {
		out.Records[i] = ch.MQTTReplayRecord{Position: r.Position, ContentVersion: r.ContentVersion, MessageID: r.MessageID,
			AccountedBytes: r.AccountedBytes, TotalBytes: r.TotalBytes, TotalStoredBytes: r.TotalStoredBytes, ContentHash: r.ContentHash, Digest: r.Digest, Content: r.Content}
	}
	return out
}

func (a *messageDBChannelStoreAdapter) Close() error {
	if a == nil {
		return nil
	}
	a.closeOnce.Do(func() {
		a.closed.Store(true)
		if a.store != nil {
			a.closeErr = mapMessageDBAdapterError(a.store.Close())
		}
	})
	return a.closeErr
}

func (a *messageDBChannelStoreAdapter) encodeRecords(records []ch.Record) ([]channel.Record, error) {
	return encodeRecordsForMessageDB(a.id, records)
}

func estimateBatchMessageDBEncoding(items []AppendLeaderBatchItem) (totalRecords, totalPayload int) {
	for i := range items {
		if !items[i].Request.Class.Valid() {
			continue
		}
		recs := items[i].Request.Records
		totalRecords += len(recs)
		for j := range recs {
			if len(recs[j].PublicationMetadata) == 0 {
				totalPayload += dbCompatibleMessageEncodedSize(items[i].ChannelID.ID, &recs[j])
			}
		}
	}
	return totalRecords, totalPayload
}

func encodeRecordsForMessageDBIntoSlab(id ch.ChannelID, records []ch.Record, recordsSlab []channel.Record, payloadSlab []byte) ([]channel.Record, []channel.Record, []byte, error) {
	if len(records) == 0 {
		return []channel.Record{}, recordsSlab, payloadSlab, nil
	}
	recStart := len(recordsSlab)
	for i := range records {
		record := &records[i]
		msg := channel.Message{
			MessageID:           record.ID,
			MessageSeq:          record.Index,
			Framer:              frame.Framer{SyncOnce: record.SyncOnce, RedDot: record.RedDot},
			Setting:             frame.Setting(record.Setting),
			Expire:              record.Expire,
			ChannelID:           id.ID,
			ChannelType:         id.Type,
			FromUID:             record.FromUID,
			ClientMsgNo:         record.ClientMsgNo,
			ServerTimestampMS:   record.ServerTimestampMS,
			Payload:             record.Payload,
			PublicationMetadata: record.PublicationMetadata,
		}
		var (
			payload []byte
			err     error
		)
		if payloadSlab != nil && len(record.PublicationMetadata) == 0 {
			start := len(payloadSlab)
			payloadSlab = appendDBCompatibleMessage(payloadSlab, msg)
			end := len(payloadSlab)
			payload = payloadSlab[start:end:end]
		} else {
			payload, err = encodeDBCompatibleMessage(msg)
			if err != nil {
				return nil, recordsSlab[:recStart], payloadSlab, ch.ErrInvalidConfig
			}
		}
		recordsSlab = append(recordsSlab, channel.Record{ID: record.ID, Index: record.Index, Epoch: record.Epoch, Payload: payload, SizeBytes: len(payload)})
	}
	recEnd := len(recordsSlab)
	return recordsSlab[recStart:recEnd:recEnd], recordsSlab, payloadSlab, nil
}

func encodeRecordsForMessageDB(id ch.ChannelID, records []ch.Record) ([]channel.Record, error) {
	out := make([]channel.Record, len(records))
	var slab []byte
	if len(records) > 1 {
		total := 0
		for i := range records {
			if len(records[i].PublicationMetadata) == 0 {
				total += dbCompatibleMessageEncodedSize(id.ID, &records[i])
			}
		}
		if total > 0 {
			slab = make([]byte, 0, total)
		}
	}
	for i := range records {
		record := &records[i]
		msg := channel.Message{
			MessageID:           record.ID,
			MessageSeq:          record.Index,
			Framer:              frame.Framer{SyncOnce: record.SyncOnce, RedDot: record.RedDot},
			Setting:             frame.Setting(record.Setting),
			Expire:              record.Expire,
			ChannelID:           id.ID,
			ChannelType:         id.Type,
			FromUID:             record.FromUID,
			ClientMsgNo:         record.ClientMsgNo,
			ServerTimestampMS:   record.ServerTimestampMS,
			Payload:             record.Payload,
			PublicationMetadata: record.PublicationMetadata,
		}
		var (
			payload []byte
			err     error
		)
		if slab != nil && len(record.PublicationMetadata) == 0 {
			start := len(slab)
			slab = appendDBCompatibleMessage(slab, msg)
			end := len(slab)
			payload = slab[start:end:end]
		} else {
			payload, err = encodeDBCompatibleMessage(msg)
			if err != nil {
				return nil, ch.ErrInvalidConfig
			}
		}
		out[i] = channel.Record{ID: record.ID, Index: record.Index, Epoch: record.Epoch, Payload: payload, SizeBytes: len(payload)}
	}
	return out, nil
}

func dbCompatibleMessageEncodedSize(channelID string, record *ch.Record) int {
	size := durableMessageHeaderSize + 4 + 4 + len(record.ClientMsgNo) + 4 + 4 + len(channelID) + 4 + 4 + len(record.FromUID) + 4 + len(record.Payload)
	if record.ServerTimestampMS != 0 {
		size += durableServerTimestampSize
	}
	return size
}

type applyFetchStore interface {
	StoreApplyFetch(channel.ApplyFetchStoreRequest) (uint64, error)
}

type trustedApplyFetchStore interface {
	StoreApplyFetchTrusted(channel.ApplyFetchStoreRequest) (uint64, error)
}

func storeApplyFetchRecords(store applyFetchStore, req channel.ApplyFetchStoreRequest) (uint64, error) {
	if trusted, ok := store.(trustedApplyFetchStore); ok {
		return trusted.StoreApplyFetchTrusted(req)
	}
	return store.StoreApplyFetch(req)
}

func fromDBRecord(record channel.Record) ch.Record {
	msg, err := decodeDBCompatibleMessage(record.Payload)
	if err == nil {
		return ch.Record{
			ID:                  msg.MessageID,
			Index:               record.Index,
			Epoch:               record.Epoch,
			FromUID:             msg.FromUID,
			ClientMsgNo:         msg.ClientMsgNo,
			Setting:             uint8(msg.Setting),
			Payload:             cloneBytes(msg.Payload),
			PublicationMetadata: cloneBytes(msg.PublicationMetadata),
			SizeBytes:           len(msg.Payload) + len(msg.PublicationMetadata),
			ServerTimestampMS:   msg.ServerTimestampMS,
			SyncOnce:            msg.Framer.SyncOnce,
			RedDot:              msg.Framer.RedDot,
			Expire:              msg.Expire,
		}
	}
	return ch.Record{ID: record.ID, Index: record.Index, Epoch: record.Epoch, Payload: cloneBytes(record.Payload), SizeBytes: record.SizeBytes}
}

// fromOwnedDBMessage transfers a MessageDB read result to the Channel caller.
// MessageDB returns independent payloads; the source must not be reused.
func fromOwnedDBMessage(msg channel.Message) ch.Message {
	return ch.Message{MessageID: msg.MessageID, MessageSeq: msg.MessageSeq, ChannelID: msg.ChannelID, ChannelType: msg.ChannelType, Setting: uint8(msg.Setting), FromUID: msg.FromUID, ClientMsgNo: msg.ClientMsgNo, Payload: msg.Payload, PublicationMetadata: msg.PublicationMetadata, ServerTimestampMS: msg.ServerTimestampMS, SyncOnce: msg.Framer.SyncOnce, RedDot: msg.Framer.RedDot, Expire: msg.Expire}
}

const durableMessageHeaderSize = 45

var durableServerTimestampMagic = [...]byte{'w', 'k', 't', 's'}

const durableServerTimestampSize = 12

func encodeDBCompatibleMessage(message channel.Message) ([]byte, error) {
	// Publication records share the canonical storage codec rather than a
	// second layout that could discard fields during Channel recovery.
	if len(message.PublicationMetadata) != 0 {
		record, err := messagedb.EncodeMessageRecord(message, 0)
		return record.Payload, err
	}
	size := durableMessageHeaderSize + 4 + len(message.MsgKey) + 4 + len(message.ClientMsgNo) + 4 + len(message.StreamNo) + 4 + len(message.ChannelID) + 4 + len(message.Topic) + 4 + len(message.FromUID) + 4 + len(message.Payload)
	if message.ServerTimestampMS != 0 {
		size += durableServerTimestampSize
	}
	return appendDBCompatibleMessage(make([]byte, 0, size), message), nil
}

func appendDBCompatibleMessage(dst []byte, message channel.Message) []byte {
	payloadHash := hashPayload(message.Payload)
	dst = append(dst, channel.DurableMessageCodecVersion)
	dst = binary.BigEndian.AppendUint64(dst, message.MessageID)
	dst = append(dst, encodeDBCompatibleFramerFlags(message.Framer), byte(message.Setting), byte(message.StreamFlag), message.ChannelType)
	dst = binary.BigEndian.AppendUint32(dst, message.Expire)
	dst = binary.BigEndian.AppendUint64(dst, message.ClientSeq)
	dst = binary.BigEndian.AppendUint64(dst, message.StreamID)
	dst = binary.BigEndian.AppendUint32(dst, uint32(message.Timestamp))
	dst = binary.BigEndian.AppendUint64(dst, payloadHash)
	dst = appendSizedString(dst, message.MsgKey)
	dst = appendSizedString(dst, message.ClientMsgNo)
	dst = appendSizedString(dst, message.StreamNo)
	dst = appendSizedString(dst, message.ChannelID)
	dst = appendSizedString(dst, message.Topic)
	dst = appendSizedString(dst, message.FromUID)
	dst = appendSizedBytes(dst, message.Payload)
	dst = appendServerTimestamp(dst, message.ServerTimestampMS)
	return dst
}

func decodeDBCompatibleMessage(payload []byte) (channel.Message, error) {
	if len(payload) < durableMessageHeaderSize {
		return channel.Message{}, io.ErrUnexpectedEOF
	}
	if payload[0] == channel.PublicationMessageCodecVersion {
		return messagedb.DecodeMessageRecord(channel.Record{ID: binary.BigEndian.Uint64(payload[1:9]), Payload: payload})
	}
	if payload[0] != channel.DurableMessageCodecVersion {
		return channel.Message{}, ch.ErrInvalidConfig
	}
	msg := channel.Message{
		MessageID:   binary.BigEndian.Uint64(payload[1:9]),
		Framer:      decodeDBCompatibleFramerFlags(payload[9]),
		Setting:     frame.Setting(payload[10]),
		StreamFlag:  frame.StreamFlag(payload[11]),
		ChannelType: payload[12],
		Expire:      binary.BigEndian.Uint32(payload[13:17]),
		ClientSeq:   binary.BigEndian.Uint64(payload[17:25]),
		StreamID:    binary.BigEndian.Uint64(payload[25:33]),
		Timestamp:   int32(binary.BigEndian.Uint32(payload[33:37])),
	}
	pos := durableMessageHeaderSize
	var b []byte
	var err error
	if b, pos, err = readSizedBytes(payload, pos); err != nil {
		return channel.Message{}, err
	}
	msg.MsgKey = string(b)
	if b, pos, err = readSizedBytes(payload, pos); err != nil {
		return channel.Message{}, err
	}
	msg.ClientMsgNo = string(b)
	if b, pos, err = readSizedBytes(payload, pos); err != nil {
		return channel.Message{}, err
	}
	msg.StreamNo = string(b)
	if b, pos, err = readSizedBytes(payload, pos); err != nil {
		return channel.Message{}, err
	}
	msg.ChannelID = string(b)
	if b, pos, err = readSizedBytes(payload, pos); err != nil {
		return channel.Message{}, err
	}
	msg.Topic = string(b)
	if b, pos, err = readSizedBytes(payload, pos); err != nil {
		return channel.Message{}, err
	}
	msg.FromUID = string(b)
	if b, pos, err = readSizedBytes(payload, pos); err != nil {
		return channel.Message{}, err
	}
	msg.Payload = cloneBytes(b)
	if serverTimestampMS, ok := decodeServerTimestamp(payload, pos); ok {
		msg.ServerTimestampMS = serverTimestampMS
	}
	return msg, nil
}

func encodeDBCompatibleFramerFlags(framer frame.Framer) uint8 {
	var flags uint8
	if framer.NoPersist {
		flags |= 1
	}
	if framer.RedDot {
		flags |= 2
	}
	if framer.SyncOnce {
		flags |= 4
	}
	if framer.DUP {
		flags |= 8
	}
	if framer.HasServerVersion {
		flags |= 16
	}
	if framer.End {
		flags |= 32
	}
	return flags
}

func decodeDBCompatibleFramerFlags(flags uint8) frame.Framer {
	return frame.Framer{
		NoPersist:        flags&1 != 0,
		RedDot:           flags&2 != 0,
		SyncOnce:         flags&4 != 0,
		DUP:              flags&8 != 0,
		HasServerVersion: flags&16 != 0,
		End:              flags&32 != 0,
	}
}

func appendSizedString(dst []byte, value string) []byte {
	dst = binary.BigEndian.AppendUint32(dst, uint32(len(value)))
	return append(dst, value...)
}

func appendSizedBytes(dst []byte, value []byte) []byte {
	dst = binary.BigEndian.AppendUint32(dst, uint32(len(value)))
	return append(dst, value...)
}

func appendServerTimestamp(dst []byte, serverTimestampMS int64) []byte {
	if serverTimestampMS == 0 {
		return dst
	}
	dst = append(dst, durableServerTimestampMagic[:]...)
	return binary.BigEndian.AppendUint64(dst, uint64(serverTimestampMS))
}

func decodeServerTimestamp(payload []byte, pos int) (int64, bool) {
	if len(payload)-pos < durableServerTimestampSize {
		return 0, false
	}
	if string(payload[pos:pos+len(durableServerTimestampMagic)]) != string(durableServerTimestampMagic[:]) {
		return 0, false
	}
	return int64(binary.BigEndian.Uint64(payload[pos+len(durableServerTimestampMagic) : pos+durableServerTimestampSize])), true
}

func readSizedBytes(payload []byte, pos int) ([]byte, int, error) {
	if len(payload)-pos < 4 {
		return nil, pos, io.ErrUnexpectedEOF
	}
	size := int(binary.BigEndian.Uint32(payload[pos : pos+4]))
	pos += 4
	if len(payload)-pos < size {
		return nil, pos, io.ErrUnexpectedEOF
	}
	return payload[pos : pos+size], pos + size, nil
}

const (
	fnv64aOffset uint64 = 14695981039346656037
	fnv64aPrime  uint64 = 1099511628211
)

func hashPayload(payload []byte) uint64 {
	hash := fnv64aOffset
	i := 0
	for n := len(payload) - 7; i < n; i += 8 {
		_ = payload[i+7]
		hash = (hash ^ uint64(payload[i])) * fnv64aPrime
		hash = (hash ^ uint64(payload[i+1])) * fnv64aPrime
		hash = (hash ^ uint64(payload[i+2])) * fnv64aPrime
		hash = (hash ^ uint64(payload[i+3])) * fnv64aPrime
		hash = (hash ^ uint64(payload[i+4])) * fnv64aPrime
		hash = (hash ^ uint64(payload[i+5])) * fnv64aPrime
		hash = (hash ^ uint64(payload[i+6])) * fnv64aPrime
		hash = (hash ^ uint64(payload[i+7])) * fnv64aPrime
	}
	for ; i < len(payload); i++ {
		hash ^= uint64(payload[i])
		hash *= fnv64aPrime
	}
	return hash
}

// readIndexedCommitted preserves the caller's committed and retention bounds.
func (a *messageDBChannelStoreAdapter) readIndexedCommitted(ctx context.Context, req ReadCommittedRequest) (ReadCommittedResult, error) {
	if req.MessageID != 0 && req.ClientMsgNo != "" || req.Limit <= 0 || req.Limit > 1024 || req.MaxBytes <= 0 || req.MaxBytes > 16<<20 || len(req.ClientMsgNo) > 1024 {
		return ReadCommittedResult{}, ch.ErrInvalidConfig
	}
	if req.MaxSeq == 0 || req.MinSeq > req.MaxSeq {
		return ReadCommittedResult{}, nil
	}
	var messages []channel.Message
	if req.MessageID != 0 {
		m, ok, err := a.store.GetMessageByMessageID(req.MessageID)
		if err != nil {
			return ReadCommittedResult{}, a.mapError(err)
		}
		if ok {
			messages = []channel.Message{m}
		}
	} else {
		var err error
		messages, err = a.store.LookupMessagesByClientMsgNo(ctx, req.ClientMsgNo, req.MinSeq, req.MaxSeq, req.Limit, req.MaxBytes)
		if err != nil {
			return ReadCommittedResult{}, a.mapError(err)
		}
	}
	out := ReadCommittedResult{}
	used := 0
	for _, m := range messages {
		if m.MessageSeq < req.MinSeq || m.MessageSeq > req.MaxSeq {
			continue
		}
		used += len(m.Payload) + len(m.PublicationMetadata)
		if used > req.MaxBytes {
			return ReadCommittedResult{}, ch.ErrInvalidConfig
		}
		out.Messages = append(out.Messages, fromOwnedDBMessage(m))
	}
	return out, ctx.Err()
}

// SupportsMQTTSourceActivation advertises the message store's atomic control
// projection and retention guards, not a quorum or rollout proof.
func (f *MessageDBFactory) SupportsMQTTSourceActivation() bool { return f != nil && f.engine != nil }

// SupportsMQTTReplayAnchors advertises atomic format-5 control journal support.
func (f *MessageDBFactory) SupportsMQTTReplayAnchors() bool { return f != nil && f.engine != nil }

// SupportsMQTTReplayRetirements advertises journal persistence, not physical GC.
func (f *MessageDBFactory) SupportsMQTTReplayRetirements() bool { return f != nil && f.engine != nil }

func (a *messageDBChannelStoreAdapter) LoadMQTTReplayRetirement(ctx context.Context, position uint64) (ch.MQTTReplayRetirementProof, bool, error) {
	if err := a.ensureOpen(); err != nil {
		return ch.MQTTReplayRetirementProof{}, false, err
	}
	proof, found, err := a.store.LoadMQTTReplayRetirement(ctx, position)
	if err != nil || !found {
		return ch.MQTTReplayRetirementProof{}, found, a.mapError(err)
	}
	return ch.MQTTReplayRetirementProof{Retirement: proof.Retirement, Manifest: proof.Manifest}, true, nil
}

func (a *messageDBChannelStoreAdapter) LoadLatestMQTTReplayRetirement(ctx context.Context, generation string) (ch.MQTTReplayRetirementProof, bool, error) {
	if err := a.ensureOpen(); err != nil {
		return ch.MQTTReplayRetirementProof{}, false, err
	}
	proof, found, err := a.store.LoadLatestMQTTReplayRetirement(ctx, generation)
	if err != nil || !found {
		return ch.MQTTReplayRetirementProof{}, false, a.mapError(err)
	}
	return ch.MQTTReplayRetirementProof{Retirement: proof.Retirement, Manifest: proof.Manifest}, true, nil
}

func (a *messageDBChannelStoreAdapter) RetireMQTTReplay(ctx context.Context, generation string, position uint64, limit int) (ch.MQTTReplayRetirementResult, error) {
	if err := a.ensureOpen(); err != nil {
		return ch.MQTTReplayRetirementResult{}, err
	}
	if position == 0 || limit < 1 || limit > 256 {
		return ch.MQTTReplayRetirementResult{}, ch.ErrInvalidConfig
	}
	r, err := a.store.RetireMQTTReplay(ctx, generation, position, limit)
	if err != nil {
		return ch.MQTTReplayRetirementResult{}, a.mapError(err)
	}
	return ch.MQTTReplayRetirementResult{RetirementPosition: r.RetirementPosition, Retired: fromDBMQTTReplayPrefix(r.Retired), DeletedThrough: r.DeletedThrough, Deleted: r.Deleted, Done: r.Done}, nil
}

func (a *messageDBChannelStoreAdapter) SelectMQTTReplayRetirementAnchor(ctx context.Context, q ch.MQTTReplayRetirementScan) (ch.MQTTReplayRetirementSelection, error) {
	if err := a.ensureOpen(); err != nil {
		return ch.MQTTReplayRetirementSelection{}, err
	}
	if !q.Valid() {
		return ch.MQTTReplayRetirementSelection{}, ch.ErrInvalidConfig
	}
	p, err := a.store.SelectMQTTReplayRetirementAnchor(ctx, q.Generation, q.CapturedAnchor, q.Through, q.BeforeAnchor, q.Limit)
	if err != nil {
		return ch.MQTTReplayRetirementSelection{}, a.mapError(err)
	}
	out := ch.MQTTReplayRetirementSelection{
		Captured: ch.MQTTReplayAnchorProof{Anchor: p.Captured.Anchor, Manifest: p.Captured.Manifest}, Candidate: ch.MQTTReplayAnchorProof{Anchor: p.Candidate.Anchor, Manifest: p.Candidate.Manifest},
		HasCandidate: p.HasCandidate, Done: p.Done, BeforeAnchor: p.BeforeAnchor,
	}
	if !out.ValidFor(q) {
		return ch.MQTTReplayRetirementSelection{}, ch.ErrLogConflict
	}
	return out, nil
}

func (a *messageDBChannelStoreAdapter) LoadMQTTReplayAnchor(ctx context.Context, position uint64) (ch.MQTTReplayAnchorProof, bool, error) {
	if err := a.ensureOpen(); err != nil {
		return ch.MQTTReplayAnchorProof{}, false, err
	}
	proof, found, err := a.store.LoadMQTTReplayAnchor(ctx, position)
	if err != nil || !found {
		return ch.MQTTReplayAnchorProof{}, found, a.mapError(err)
	}
	return ch.MQTTReplayAnchorProof{Anchor: proof.Anchor, Manifest: proof.Manifest}, true, nil
}

func (a *messageDBChannelStoreAdapter) ReadMQTTReplayAnchors(ctx context.Context, through uint64, command ch.CommandID) (ch.MQTTReplayAnchorState, error) {
	if err := a.ensureOpen(); err != nil {
		return ch.MQTTReplayAnchorState{}, err
	}
	state, err := a.store.ReadMQTTReplayAnchors(ctx, through, command)
	if err != nil {
		return ch.MQTTReplayAnchorState{}, a.mapError(err)
	}
	proof := func(p messagedb.MQTTReplayAnchorProof) ch.MQTTReplayAnchorProof {
		return ch.MQTTReplayAnchorProof{Anchor: p.Anchor, Manifest: p.Manifest}
	}
	return ch.MQTTReplayAnchorState{Source: ch.MQTTSourceSnapshot{Generation: state.Source.Generation, StartAfter: state.Source.StartAfter, CommittedThrough: state.CommittedThrough}, Latest: proof(state.Latest), Requested: proof(state.Requested), HasLatest: state.HasLatest, HasRequested: state.HasRequested, MaintenanceOnly: state.MaintenanceOnly}, nil
}

func (a *messageDBChannelStoreAdapter) ExportMQTTReplayAnchor(ctx context.Context, position uint64, req ch.MQTTReplayRange) (ch.MQTTReplayPage, error) {
	if err := a.ensureOpen(); err != nil {
		return ch.MQTTReplayPage{}, err
	}
	if !req.Valid() || position <= req.Through {
		return ch.MQTTReplayPage{}, ch.ErrInvalidConfig
	}
	page, err := a.store.ExportMQTTReplayAnchor(ctx, position, req.From, messagedb.ReadOptions{Limit: req.Limit, MaxBytes: req.MaxBytes})
	if err != nil {
		return ch.MQTTReplayPage{}, a.mapError(err)
	}
	if page.After.Generation != req.Generation || page.After.Through != req.Through {
		return ch.MQTTReplayPage{}, ch.ErrLogConflict
	}
	return fromDBMQTTReplayPage(page), nil
}

// ReadMQTTReplayAnchor preserves storage's independently committed coverage and
// short-page bounds without falling back to ordinary history.
func (a *messageDBChannelStoreAdapter) ReadMQTTReplayAnchor(ctx context.Context, position uint64, req ch.MQTTReplayRange) (ch.MQTTReplayConsumerPage, error) {
	if err := a.ensureOpen(); err != nil {
		return ch.MQTTReplayConsumerPage{}, err
	}
	if !req.Valid() || position == 0 || req.Through >= position {
		return ch.MQTTReplayConsumerPage{}, ch.ErrInvalidConfig
	}
	page, err := a.store.ReadMQTTReplayMessages(ctx, req.Generation, position, req.From, req.Through, messagedb.ReadOptions{Limit: req.Limit, MaxBytes: req.MaxBytes})
	if err != nil {
		return ch.MQTTReplayConsumerPage{}, a.mapError(err)
	}
	out := ch.MQTTReplayConsumerPage{Before: fromDBMQTTReplayPrefix(page.Before), After: fromDBMQTTReplayPrefix(page.After), Records: make([]ch.MQTTReplayPublication, len(page.Records))}
	for i, r := range page.Records {
		out.Records[i] = ch.MQTTReplayPublication{Message: fromOwnedDBMessage(r.Message), Internal: r.Internal, ContentVersion: r.ContentVersion, AccountedBytes: r.AccountedBytes, TotalBytes: r.TotalBytes, TotalStoredBytes: r.TotalStoredBytes, ContentHash: r.ContentHash, Digest: r.Digest}
	}
	if !out.ValidFor(a.id, req) {
		return ch.MQTTReplayConsumerPage{}, ch.ErrLogConflict
	}
	return out, nil
}

func (a *messageDBChannelStoreAdapter) ImportMQTTReplayAnchor(ctx context.Context, position uint64, page ch.MQTTReplayPage) (ch.MQTTReplayPrefix, error) {
	if err := a.ensureOpen(); err != nil {
		return ch.MQTTReplayPrefix{}, err
	}
	rangeReq := ch.MQTTReplayRange{Generation: page.After.Generation, From: page.Before.Through + 1, Through: page.After.Through, Limit: 256, MaxBytes: 16 << 20}
	if position <= page.After.Through || !page.ValidFor(rangeReq) {
		return ch.MQTTReplayPrefix{}, ch.ErrInvalidConfig
	}
	prefix := func(p ch.MQTTReplayPrefix) messagedb.MQTTReplayState {
		return messagedb.MQTTReplayState{Generation: p.Generation, StartAfter: p.StartAfter, Through: p.Through, TotalBytes: p.TotalBytes, TotalStoredBytes: p.TotalStoredBytes, Digest: p.Digest}
	}
	in := messagedb.MQTTReplayTransfer{Before: prefix(page.Before), After: prefix(page.After), Records: make([]messagedb.MQTTReplayRecord, len(page.Records))}
	for i, r := range page.Records {
		in.Records[i] = messagedb.MQTTReplayRecord{Position: r.Position, ContentVersion: r.ContentVersion, MessageID: r.MessageID,
			AccountedBytes: r.AccountedBytes, TotalBytes: r.TotalBytes, TotalStoredBytes: r.TotalStoredBytes, ContentHash: r.ContentHash, Digest: r.Digest, Content: r.Content}
	}
	result, err := a.store.ImportMQTTReplayAnchor(ctx, position, in)
	if err != nil {
		return ch.MQTTReplayPrefix{}, a.mapError(err)
	}
	return fromDBMQTTReplayPrefix(result), nil
}

func (a *messageDBChannelStoreAdapter) PlanMQTTReplayRepair(ctx context.Context, q ch.MQTTReplayRepairScan) (ch.MQTTReplayRepairPlan, error) {
	if err := a.ensureOpen(); err != nil {
		return ch.MQTTReplayRepairPlan{}, err
	}
	if !q.Valid() {
		return ch.MQTTReplayRepairPlan{}, ch.ErrInvalidConfig
	}
	p, err := a.store.PlanMQTTReplayRepair(ctx, q.Generation, q.TargetAnchor, q.AfterAnchor, q.Limit)
	if err != nil {
		return ch.MQTTReplayRepairPlan{}, a.mapError(err)
	}
	out := ch.MQTTReplayRepairPlan{Current: fromDBMQTTReplayPrefix(p.Current), Target: ch.MQTTReplayAnchorProof{Anchor: p.Target.Anchor, Manifest: p.Target.Manifest}, Next: ch.MQTTReplayAnchorProof{Anchor: p.Next.Anchor, Manifest: p.Next.Manifest}, HasNext: p.HasNext, Complete: p.Complete, ScanAfter: p.ScanAfter}
	if !out.ValidFor(q) {
		return ch.MQTTReplayRepairPlan{}, ch.ErrLogConflict
	}
	return out, nil
}

// MQTTStorageEnabled advertises finite product storage admission.
func (f *MessageDBFactory) MQTTStorageEnabled() bool {
	return f != nil && f.engine.MQTTStorageEnabled()
}

// MQTTStorageProtection reads exact local MQTT storage protection evidence
// directly by channel key without opening/closing a ChannelStore handle.
func (f *MessageDBFactory) MQTTStorageProtection(ctx context.Context, key ch.ChannelKey, _ ch.ChannelID) (bool, error) {
	if err := f.availabilityError(); err != nil {
		return false, err
	}
	found, err := f.engine.MQTTStorageProtectionByKey(ctx, channel.ChannelKey(key))
	return found, f.mapError(err)
}
func (a *messageDBChannelStoreAdapter) PrepareMQTTStorage(ctx context.Context, manifest ch.ProposalManifest, records []ch.Record, committed, nonce uint64, cancel bool) (MQTTStoragePreparation, error) {
	if err := a.ensureOpen(); err != nil {
		return MQTTStoragePreparation{}, err
	}
	converted, err := a.encodeRecords(records)
	if err != nil {
		return MQTTStoragePreparation{}, err
	}
	out, err := a.store.PrepareMQTTStorage(ctx, manifest, converted, committed, nonce, cancel)
	return MQTTStoragePreparation{Nonce: out.Nonce, Prepared: out.Prepared, Canceled: out.Canceled, NeedFrom: out.NeedFrom}, a.mapError(err)
}
func (a *messageDBChannelStoreAdapter) MQTTStorageProtection(ctx context.Context) (bool, error) {
	if err := a.ensureOpen(); err != nil {
		return false, err
	}
	found, err := a.store.MQTTStorageProtection(ctx)
	return found, a.mapError(err)
}

// RegisterMQTTStorage publishes reconstructed debt before node write readiness.
func (f *MessageDBFactory) RegisterMQTTStorage(ctx context.Context) error {
	if f == nil || f.engine == nil {
		return nil
	}
	return f.engine.RegisterMQTTStorage(ctx)
}

// MaintainMQTTStorage is driven by the existing cluster periodic owner.
func (f *MessageDBFactory) MaintainMQTTStorage(ctx context.Context) error {
	if f == nil || f.engine == nil {
		return nil
	}
	return f.engine.MaintainMQTTStorage(ctx)
}

// messageDBWriterAuthority converts an explicit writer authority to the
// message DB promise type; nil keeps manifest-authority fencing.
func messageDBWriterAuthority(writer *AuthorityFence) *messagedb.AuthorityPromise {
	if writer == nil {
		return nil
	}
	return &messagedb.AuthorityPromise{ChannelEpoch: writer.ChannelEpoch, LeaderTerm: writer.LeaderTerm, FenceVersion: writer.FenceVersion}
}

// PromiseAuthority durably records one authority promise; see AuthorityPromiser.
func (a *messageDBChannelStoreAdapter) PromiseAuthority(ctx context.Context, promise AuthorityFence) error {
	if err := a.ensureOpen(); err != nil {
		return err
	}
	return a.mapError(a.store.PromiseAuthority(ctx, messagedb.AuthorityPromise{
		ChannelEpoch: promise.ChannelEpoch, LeaderTerm: promise.LeaderTerm, FenceVersion: promise.FenceVersion,
	}))
}

// AuthorityPromise returns the durable authority promise; see AuthorityPromiser.
func (a *messageDBChannelStoreAdapter) AuthorityPromise(ctx context.Context) (AuthorityFence, bool, error) {
	if err := a.ensureOpen(); err != nil {
		return AuthorityFence{}, false, err
	}
	promise, ok, err := a.store.AuthorityPromise(ctx)
	if err != nil {
		return AuthorityFence{}, false, a.mapError(err)
	}
	return AuthorityFence{ChannelEpoch: promise.ChannelEpoch, LeaderTerm: promise.LeaderTerm, FenceVersion: promise.FenceVersion}, ok, nil
}
