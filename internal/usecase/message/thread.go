package message

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
)

const (
	// MaxThreadSummaryRootIDs bounds a single POST /channel/thread/summaries batch.
	MaxThreadSummaryRootIDs = 200

	threadRootCacheCapacity = 32768
	threadRootSendCacheTTL  = 30 * time.Second
)

var (
	// ErrThreadSummaryUnavailable reports that thread summary reads are not configured.
	ErrThreadSummaryUnavailable = errors.New("internal/message: thread summary reader unavailable")
	// ErrThreadSummaryQueryInvalid reports invalid parent channel or root_message_ids input.
	ErrThreadSummaryQueryInvalid = errors.New("internal/message: invalid thread summary query")
)

// ThreadSummaryRecord is one cluster-backed thread summary entry.
type ThreadSummaryRecord struct {
	// Exists reports whether the thread channel has active durable messages.
	Exists bool
	// ReplyCount is the non-system persistent reply count above retention.
	ReplyCount uint64
	// LastReplySeq is the thread message sequence of the latest ordinary reply.
	LastReplySeq uint64
	// LastReply holds the optional latest reply payload hydrated with edits.
	LastReply *SyncedMessage
	// Err preserves any per-thread storage or routing failure.
	Err error
}

// ThreadSummaryStore reads persisted thread summaries without activating cold channels.
type ThreadSummaryStore interface {
	ReadThreadSummaries(ctx context.Context, ids []ChannelID, uid string, includeLastReply bool) ([]ThreadSummaryRecord, error)
}

// ListThreadSummariesQuery requests batched summaries for parent-channel root messages.
type ListThreadSummariesQuery struct {
	// LoginUID is the caller requesting thread summaries.
	LoginUID string
	// ParentChannelID identifies the enclosing DM peer/pair or Group channel.
	ParentChannelID string
	// ParentChannelType selects Person (1) or Group (2) parent semantics.
	ParentChannelType uint8
	// RootMessageIDs lists parent root message IDs to summarize (max 200).
	RootMessageIDs []uint64
	// IncludeLastReply requests hydrating the latest reply on each active summary.
	IncludeLastReply bool
}

// ThreadSummaryItem describes one active, caller-visible thread summary.
type ThreadSummaryItem struct {
	// RootMessageID identifies the parent message anchoring this thread.
	RootMessageID uint64
	// ThreadChannelID is the canonical derived thread channel identifier.
	ThreadChannelID string
	// ReplyCount is the caller-visible reply count for the thread.
	ReplyCount uint64
	// LastReplySeq is the sequence number of the latest reply in the thread.
	LastReplySeq uint64
	// LastReply is present when IncludeLastReply was requested and available.
	LastReply *SyncedMessage
}

// ListThreadSummariesResult contains filtered summaries visible to the caller.
type ListThreadSummariesResult struct {
	// Items holds visible non-empty thread summaries in request order.
	Items []ThreadSummaryItem
}

type threadRootCacheKey struct {
	parentID      string
	parentType    uint8
	rootMessageID uint64
}

type threadRootCacheEntry struct {
	rootSeq     uint64
	validatedAt time.Time
	epoch       uint64
}

// threadRootCache bounds validated root message existence and committed sequence
// proofs across threads without unbounded memory growth.
type threadRootCache struct {
	mu      sync.RWMutex
	entries map[threadRootCacheKey]threadRootCacheEntry
	ring    []threadRootCacheKey
	cursor  int
	epoch   uint64
}

func newThreadRootCache() *threadRootCache {
	return &threadRootCache{
		entries: make(map[threadRootCacheKey]threadRootCacheEntry, 256),
		ring:    make([]threadRootCacheKey, 0, 256),
	}
}

func (c *threadRootCache) lookup(key threadRootCacheKey, epoch uint64, now time.Time, maxAge time.Duration) (uint64, bool) {
	if c == nil {
		return 0, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if epoch != c.epoch {
		return 0, false
	}
	entry, ok := c.entries[key]
	if !ok || entry.epoch != epoch {
		return 0, false
	}
	if maxAge > 0 && now.Sub(entry.validatedAt) > maxAge {
		return 0, false
	}
	return entry.rootSeq, true
}

func (c *threadRootCache) store(key threadRootCacheKey, rootSeq, epoch uint64, now time.Time) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if epoch != c.epoch {
		c.entries = make(map[threadRootCacheKey]threadRootCacheEntry, 256)
		clear(c.ring)
		c.ring = c.ring[:0]
		c.cursor = 0
		c.epoch = epoch
	}
	_, exists := c.entries[key]
	c.entries[key] = threadRootCacheEntry{
		rootSeq:     rootSeq,
		validatedAt: now,
		epoch:       epoch,
	}
	if exists {
		return
	}
	if len(c.ring) < threadRootCacheCapacity {
		c.ring = append(c.ring, key)
		return
	}
	evict := c.ring[c.cursor]
	delete(c.entries, evict)
	c.ring[c.cursor] = key
	c.cursor = (c.cursor + 1) % threadRootCacheCapacity
}

func (a *App) currentContentEpoch(ctx context.Context) (uint64, error) {
	if a == nil || a.contentEpoch == nil {
		return 0, nil
	}
	return a.contentEpoch(ctx)
}

func (a *App) isThreadSystemSender(cmd SendCommand) bool {
	if a == nil {
		return false
	}
	return (a.systemUIDs != nil && a.systemUIDs.IsSystemUID(cmd.FromUID)) ||
		(a.systemDeviceID != "" && cmd.DeviceID == a.systemDeviceID)
}

// validateThreadRootForSend verifies that cmd's parent root message exists, is
// persistent, and sits above the sender's parent visibility floor.
func (a *App) validateThreadRootForSend(ctx context.Context, cmd SendCommand) (Reason, error) {
	parsed, err := runtimechannelid.DecodeThreadChannel(cmd.ChannelID)
	if err != nil {
		return ReasonInvalidRequest, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var floor uint64
	if !a.isThreadSystemSender(cmd) && a != nil && a.memberships != nil {
		membership, found, mErr := a.resolveChannelReadMembership(ctx, cmd.FromUID, ChannelID{ID: parsed.ParentChannelID, Type: parsed.ParentChannelType})
		if mErr != nil {
			return reasonForThreadRootLookupError(mErr), mErr
		}
		if found {
			if membership.Tombstone {
				return ReasonSubscriberNotExist, nil
			}
			floor = visibilityFloorFromMembership(membership)
		}
	}
	key := threadRootCacheKey{
		parentID:      parsed.ParentChannelID,
		parentType:    parsed.ParentChannelType,
		rootMessageID: parsed.RootMessageID,
	}
	seqs, foundList, errs := a.resolveThreadRootSeqBatch(ctx, []threadRootCacheKey{key}, threadRootSendCacheTTL)
	if errs[0] != nil {
		return reasonForThreadRootLookupError(errs[0]), errs[0]
	}
	if !foundList[0] || (floor > 0 && seqs[0] <= floor) {
		return ReasonChannelNotExist, nil
	}
	return ReasonSuccess, nil
}

// validateThreadRootsForBatch verifies thread root visibility and existence for all
// allowed thread items in a batch using deduplicated membership and root lookups.
func (a *App) validateThreadRootsForBatch(
	items []SendBatchItem,
	prepared []SendBatchItem,
	contexts []context.Context,
	allowedItems []bool,
	results []SendBatchItemResult,
) {
	type threadMembershipKey struct {
		uid        string
		parentID   string
		parentType uint8
		done       <-chan struct{}
		deadline   time.Time
		hasDL      bool
	}
	type threadMembershipResult struct {
		reason Reason
		floor  uint64
		err    error
	}
	type threadBatchItemMeta struct {
		index int
		ctx   context.Context
		key   threadRootCacheKey
		floor uint64
	}
	memberCache := make(map[threadMembershipKey]threadMembershipResult)
	var batchMetas []threadBatchItemMeta
	for i := range items {
		if !allowedItems[i] || prepared[i].Command.ChannelType != channelTypeThread {
			continue
		}
		cmd := prepared[i].Command
		parsed, err := runtimechannelid.DecodeThreadChannel(cmd.ChannelID)
		if err != nil {
			results[i] = SendBatchItemResult{Result: SendResult{Reason: ReasonInvalidRequest}, Err: err}
			allowedItems[i] = false
			continue
		}
		ctx := contexts[i]
		if ctx == nil {
			ctx = context.Background()
		}
		var floor uint64
		if !a.isThreadSystemSender(cmd) && a != nil && a.memberships != nil {
			mKey := threadMembershipKey{
				uid:        cmd.FromUID,
				parentID:   parsed.ParentChannelID,
				parentType: parsed.ParentChannelType,
				done:       ctx.Done(),
			}
			if dl, ok := ctx.Deadline(); ok {
				mKey.deadline = dl.Round(0).UTC()
				mKey.hasDL = true
			}
			mRes, seen := memberCache[mKey]
			if !seen {
				m, found, mErr := a.resolveChannelReadMembership(ctx, cmd.FromUID, ChannelID{ID: parsed.ParentChannelID, Type: parsed.ParentChannelType})
				if mErr != nil {
					mRes = threadMembershipResult{reason: reasonForThreadRootLookupError(mErr), err: mErr}
				} else if found && m.Tombstone {
					mRes = threadMembershipResult{reason: ReasonSubscriberNotExist}
				} else {
					var f uint64
					if found {
						f = visibilityFloorFromMembership(m)
					}
					mRes = threadMembershipResult{reason: ReasonSuccess, floor: f}
				}
				memberCache[mKey] = mRes
			}
			if mRes.err != nil || mRes.reason != ReasonSuccess {
				results[i] = SendBatchItemResult{Result: SendResult{Reason: mRes.reason}, Err: mRes.err}
				allowedItems[i] = false
				continue
			}
			floor = mRes.floor
		}
		batchMetas = append(batchMetas, threadBatchItemMeta{
			index: i,
			ctx:   ctx,
			key: threadRootCacheKey{
				parentID:      parsed.ParentChannelID,
				parentType:    parsed.ParentChannelType,
				rootMessageID: parsed.RootMessageID,
			},
			floor: floor,
		})
	}
	if len(batchMetas) == 0 {
		return
	}

	// Group root reads by context lifetime so shared requests coalesce into one
	// batched lookup without leaking cancellation across distinct callers.
	type rootContextKey struct {
		done  <-chan struct{}
		dl    time.Time
		hasDL bool
	}
	grouped := make(map[rootContextKey][]threadBatchItemMeta)
	var groupOrder []rootContextKey
	for _, meta := range batchMetas {
		rk := rootContextKey{done: meta.ctx.Done()}
		if dl, ok := meta.ctx.Deadline(); ok {
			rk.dl = dl.Round(0).UTC()
			rk.hasDL = true
		}
		if _, exists := grouped[rk]; !exists {
			groupOrder = append(groupOrder, rk)
		}
		grouped[rk] = append(grouped[rk], meta)
	}
	for _, rk := range groupOrder {
		group := grouped[rk]
		keys := make([]threadRootCacheKey, len(group))
		for j, meta := range group {
			keys[j] = meta.key
		}
		seqs, foundList, errs := a.resolveThreadRootSeqBatch(group[0].ctx, keys, threadRootSendCacheTTL)
		for j, meta := range group {
			if errs[j] != nil {
				results[meta.index] = SendBatchItemResult{
					Result: SendResult{Reason: reasonForThreadRootLookupError(errs[j])},
					Err:    errs[j],
				}
				allowedItems[meta.index] = false
				continue
			}
			if !foundList[j] || (meta.floor > 0 && seqs[j] <= meta.floor) {
				results[meta.index] = SendBatchItemResult{Result: SendResult{Reason: ReasonChannelNotExist}}
				allowedItems[meta.index] = false
			}
		}
	}
}

// resolveThreadRootSeq returns the committed parent sequence for a persistent
// thread root message, consulting threadRootCache before reading authority.
func (a *App) resolveThreadRootSeq(ctx context.Context, parentID string, parentType uint8, rootMessageID uint64) (uint64, bool, error) {
	seqs, foundList, errs := a.resolveThreadRootSeqBatch(ctx, []threadRootCacheKey{{
		parentID:      parentID,
		parentType:    parentType,
		rootMessageID: rootMessageID,
	}}, 0)
	return seqs[0], foundList[0], errs[0]
}

// resolveThreadRootSeqBatch resolves committed sequences for a slice of parent
// root messages using threadRootCache hits and a single batched lookup for misses.
func (a *App) resolveThreadRootSeqBatch(ctx context.Context, keys []threadRootCacheKey, maxAge time.Duration) ([]uint64, []bool, []error) {
	n := len(keys)
	seqs := make([]uint64, n)
	foundList := make([]bool, n)
	errs := make([]error, n)
	if n == 0 {
		return seqs, foundList, errs
	}
	if ctx == nil {
		ctx = context.Background()
	}
	epoch, err := a.currentContentEpoch(ctx)
	if err != nil {
		for i := range errs {
			errs[i] = err
		}
		return seqs, foundList, errs
	}
	now := time.Now()
	if a != nil && a.now != nil {
		now = a.now()
	}

	var (
		missQueries []MessageScanQuery
		missKeys    []threadRootCacheKey
		missIndexBy = make(map[threadRootCacheKey]int, n)
		itemToMiss  = make([]int, n)
	)
	for i, key := range keys {
		itemToMiss[i] = -1
		if a != nil && a.threadRoots != nil {
			if seq, ok := a.threadRoots.lookup(key, epoch, now, maxAge); ok {
				seqs[i] = seq
				foundList[i] = true
				continue
			}
		}
		if missIdx, seen := missIndexBy[key]; seen {
			itemToMiss[i] = missIdx
			continue
		}
		missIdx := len(missKeys)
		missIndexBy[key] = missIdx
		itemToMiss[i] = missIdx
		missKeys = append(missKeys, key)
		missQueries = append(missQueries, MessageScanQuery{
			ChannelID: ChannelID{ID: key.parentID, Type: key.parentType},
			MessageID: key.rootMessageID,
			MinSeq:    1,
			Limit:     1,
			MaxBytes:  1 << 20,
		})
	}
	if len(missQueries) == 0 {
		return seqs, foundList, errs
	}
	if a == nil || a.lookupReader == nil {
		for i, missIdx := range itemToMiss {
			if missIdx >= 0 {
				errs[i] = ErrRouteNotReady
			}
		}
		return seqs, foundList, errs
	}

	missSeqs := make([]uint64, len(missKeys))
	missFound := make([]bool, len(missKeys))
	missErrs := make([]error, len(missKeys))
	for start := 0; start < len(missQueries); start += maxSyncMessagesBatchItems {
		end := min(start+maxSyncMessagesBatchItems, len(missQueries))
		got, readErr := a.lookupReader.ReadCommittedMessages(ctx, missQueries[start:end])
		if readErr != nil {
			notFound := errors.Is(readErr, ErrChannelNotFound) || errors.Is(readErr, metadb.ErrNotFound)
			for mIdx := start; mIdx < end; mIdx++ {
				if !notFound {
					missErrs[mIdx] = readErr
				}
			}
			continue
		}
		if len(got) != end-start {
			for mIdx := start; mIdx < end; mIdx++ {
				missErrs[mIdx] = ErrSyncBatchResultMismatch
			}
			continue
		}
		for offset, res := range got {
			mIdx := start + offset
			key := missKeys[mIdx]
			if res.Err != nil {
				if !errors.Is(res.Err, ErrChannelNotFound) && !errors.Is(res.Err, metadb.ErrNotFound) {
					missErrs[mIdx] = res.Err
				}
				continue
			}
			if len(res.Messages) != 1 {
				continue
			}
			msg := res.Messages[0]
			if msg.ChannelID != key.parentID || msg.ChannelType != key.parentType || msg.MessageID != key.rootMessageID || msg.MessageSeq == 0 {
				continue
			}
			if msg.Flags.SyncOnce || msg.Flags.NoPersist {
				continue
			}
			missSeqs[mIdx] = msg.MessageSeq
			missFound[mIdx] = true
			if a.threadRoots != nil {
				a.threadRoots.store(key, msg.MessageSeq, epoch, now)
			}
		}
	}
	for i, missIdx := range itemToMiss {
		if missIdx < 0 {
			continue
		}
		seqs[i] = missSeqs[missIdx]
		foundList[i] = missFound[missIdx]
		errs[i] = missErrs[missIdx]
	}
	return seqs, foundList, errs
}

func reasonForThreadRootLookupError(err error) Reason {
	switch {
	case err == nil:
		return ReasonSuccess
	case errors.Is(err, ErrBackpressured), errors.Is(err, ErrChannelBusy):
		return ReasonSystemBusy
	case errors.Is(err, ErrNotLeader), errors.Is(err, ErrNotChannelAuthority), errors.Is(err, ErrStaleRoute), errors.Is(err, ErrRouteNotReady), errors.Is(err, context.DeadlineExceeded):
		return ReasonNodeNotMatch
	default:
		return ReasonSystemError
	}
}

func threadParentTarget(channelID string, channelType uint8) (ChannelID, uint64, bool, error) {
	if channelType != channelTypeThread {
		return ChannelID{ID: channelID, Type: channelType}, 0, false, nil
	}
	parsed, err := runtimechannelid.DecodeThreadChannel(channelID)
	if err != nil {
		return ChannelID{}, 0, true, err
	}
	return ChannelID{ID: parsed.ParentChannelID, Type: parsed.ParentChannelType}, parsed.RootMessageID, true, nil
}

func visibilityFloorFromMembership(membership metadb.UserChannelMembership) uint64 {
	floor := membership.DeletedToSeq
	if membership.JoinSeq > 0 && membership.JoinSeq-1 > floor {
		floor = membership.JoinSeq - 1
	}
	return floor
}

func (a *App) normalizeThreadIDForUser(uid, channelID string, requireUser bool) (string, error) {
	var codec runtimechannelid.CommandCodec
	if a != nil {
		codec = a.commandChannels
	}
	if codec.IsCommandChannel(channelID) {
		return "", runtimechannelid.ErrInvalidThreadChannel
	}
	var (
		normalized string
		parsed     runtimechannelid.ThreadChannel
		err        error
	)
	if requireUser || strings.TrimSpace(uid) != "" {
		normalized, parsed, err = runtimechannelid.NormalizeThreadChannelForUser(uid, channelID)
	} else {
		normalized, parsed, err = runtimechannelid.CanonicalizeThreadChannel(channelID)
	}
	if err != nil {
		return "", err
	}
	if codec.IsCommandChannel(parsed.ParentChannelID) {
		return "", runtimechannelid.ErrInvalidThreadChannel
	}
	return normalized, nil
}

// ListThreadSummaries returns caller-visible non-empty thread summaries for a
// batch of root messages within one Person or Group parent channel.
func (a *App) ListThreadSummaries(ctx context.Context, q ListThreadSummariesQuery) (ListThreadSummariesResult, error) {
	var out ListThreadSummariesResult
	if a == nil || a.threadSummaries == nil {
		return out, ErrThreadSummaryUnavailable
	}
	if a.memberships == nil {
		return out, ErrSyncMembershipRequired
	}
	if q.ParentChannelType != channelTypePerson && q.ParentChannelType != channelTypeGroup && q.ParentChannelType != channelTypeAgentGroup {
		return out, ErrThreadSummaryQueryInvalid
	}
	if len(q.RootMessageIDs) == 0 || len(q.RootMessageIDs) > MaxThreadSummaryRootIDs {
		return out, ErrThreadSummaryQueryInvalid
	}
	dedupRootIDs := make([]uint64, 0, len(q.RootMessageIDs))
	seen := make(map[uint64]struct{}, len(q.RootMessageIDs))
	for _, id := range q.RootMessageIDs {
		if id == 0 {
			return out, ErrThreadSummaryQueryInvalid
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		dedupRootIDs = append(dedupRootIDs, id)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	out.Items = []ThreadSummaryItem{}

	normalizedParent, err := a.normalizeParentChannelForSummaries(q.LoginUID, q.ParentChannelID, q.ParentChannelType)
	if err != nil {
		return out, err
	}
	loginUID := normalizedParent.LoginUID
	parentID := normalizedParent.ChannelID
	parentType := normalizedParent.ChannelType

	membership, ok, err := a.resolveChannelReadMembership(ctx, loginUID, ChannelID{ID: parentID, Type: parentType})
	if err != nil {
		return out, err
	}
	if !ok && parentType == channelTypePerson {
		return out, nil
	}
	if !ok || membership.Tombstone {
		return out, ErrSyncMembershipRequired
	}
	if a.channelState != nil {
		channel, err := a.channelState.GetChannelForMessagePull(ctx, parentID, int64(parentType))
		if err := validateSyncChannelState(channel, err); err != nil {
			return out, err
		}
	}

	threadIDs := make([]ChannelID, len(dedupRootIDs))
	for i, rootID := range dedupRootIDs {
		encoded, err := runtimechannelid.EncodeThreadChannel(runtimechannelid.ThreadChannel{
			ParentChannelID:   parentID,
			ParentChannelType: parentType,
			RootMessageID:     rootID,
		})
		if err != nil {
			return out, err
		}
		threadIDs[i] = ChannelID{ID: encoded, Type: channelTypeThread}
	}

	records, err := a.threadSummaries.ReadThreadSummaries(ctx, threadIDs, loginUID, q.IncludeLastReply)
	if err != nil {
		return out, err
	}
	if len(records) != len(threadIDs) {
		return out, ErrSyncBatchResultMismatch
	}

	type summaryCandidate struct {
		rootID   uint64
		threadID string
		rec      ThreadSummaryRecord
	}
	candidates := make([]summaryCandidate, 0, len(records))
	for i, rec := range records {
		if rec.Err != nil {
			if errors.Is(rec.Err, ErrChannelNotFound) || errors.Is(rec.Err, metadb.ErrNotFound) {
				continue
			}
			return out, rec.Err
		}
		if !rec.Exists || rec.ReplyCount == 0 {
			continue
		}
		candidates = append(candidates, summaryCandidate{
			rootID:   dedupRootIDs[i],
			threadID: threadIDs[i].ID,
			rec:      rec,
		})
	}
	if len(candidates) == 0 {
		return out, nil
	}

	floor := visibilityFloorFromMembership(membership)
	visibleCandidates := candidates
	if floor > 0 {
		rootKeys := make([]threadRootCacheKey, len(candidates))
		for i, c := range candidates {
			rootKeys[i] = threadRootCacheKey{
				parentID:      parentID,
				parentType:    parentType,
				rootMessageID: c.rootID,
			}
		}
		seqs, visibleList, rootErrs := a.resolveThreadRootSeqBatch(ctx, rootKeys, 0)
		visibleCandidates = make([]summaryCandidate, 0, len(candidates))
		for i, c := range candidates {
			if rootErrs[i] != nil {
				return out, rootErrs[i]
			}
			if !visibleList[i] || seqs[i] <= floor {
				continue
			}
			visibleCandidates = append(visibleCandidates, c)
		}
	}
	if len(visibleCandidates) == 0 {
		return out, nil
	}

	out.Items = make([]ThreadSummaryItem, len(visibleCandidates))
	var (
		replyMessages []SyncedMessage
		replyIndexes  []int
	)
	for i, c := range visibleCandidates {
		out.Items[i] = ThreadSummaryItem{
			RootMessageID:   c.rootID,
			ThreadChannelID: c.threadID,
			ReplyCount:      c.rec.ReplyCount,
			LastReplySeq:    c.rec.LastReplySeq,
		}
		if q.IncludeLastReply && c.rec.LastReply != nil {
			cloned := cloneSyncedMessages([]SyncedMessage{*c.rec.LastReply})
			replyMessages = append(replyMessages, cloned[0])
			replyIndexes = append(replyIndexes, i)
		}
	}
	if len(replyMessages) > 0 {
		if err := a.enrichSyncedMessagesWithEvents(ctx, "full", replyMessages); err != nil {
			return out, err
		}
		for rIdx, itemIdx := range replyIndexes {
			msg := replyMessages[rIdx]
			out.Items[itemIdx].LastReply = &msg
		}
	}
	return out, nil
}

func (a *App) normalizeParentChannelForSummaries(loginUID, channelID string, channelType uint8) (SyncChannelMessagesQuery, error) {
	loginUID = strings.TrimSpace(loginUID)
	channelID = strings.TrimSpace(channelID)
	if loginUID == "" {
		return SyncChannelMessagesQuery{}, ErrSyncLoginUIDRequired
	}
	if channelID == "" {
		return SyncChannelMessagesQuery{}, ErrSyncChannelIDRequired
	}
	if a != nil && a.commandChannels.IsCommandChannel(channelID) {
		return SyncChannelMessagesQuery{}, ErrThreadSummaryQueryInvalid
	}
	if channelType == channelTypePerson {
		normalized, err := runtimechannelid.NormalizePersonChannel(loginUID, channelID)
		if err != nil {
			return SyncChannelMessagesQuery{}, err
		}
		channelID = normalized
	}
	return SyncChannelMessagesQuery{
		LoginUID:    loginUID,
		ChannelID:   channelID,
		ChannelType: channelType,
	}, nil
}
