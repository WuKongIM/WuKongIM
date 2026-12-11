package conversation

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
)

var (
	// ErrLegacySyncBudgetExceeded rejects oversized recent-message payloads without partial success.
	ErrLegacySyncBudgetExceeded = errors.New("internal/usecase/conversation: legacy sync response budget exceeded")
	// ErrLegacyMessageReaderRequired indicates that old sync message hydration is not wired.
	ErrLegacyMessageReaderRequired = errors.New("internal/usecase/conversation: legacy message reader required")
	// ErrLegacyMessageResultMismatch indicates that a batch reader broke positional alignment.
	ErrLegacyMessageResultMismatch = errors.New("internal/usecase/conversation: legacy message result mismatch")
	// ErrLegacyDirectoryDidNotAdvance protects compatibility scans from a broken cursor.
	ErrLegacyDirectoryDidNotAdvance = errors.New("internal/usecase/conversation: legacy directory did not advance")
)

const (
	// channelTypePerson identifies ordinary person conversations without entry-protocol types.
	channelTypePerson                   = 1
	channelTypeThread                   = 13
	legacyConversationSyncMaxCandidates = 1000
	legacyMessageBatchMaxItems          = 200
	legacyRecentMessageBudget           = 10000
	legacyRecentPayloadBudget           = 32 << 20
)

// LegacyConversationCursor is one client-reported channel position from the
// legacy last_msg_seqs request parameter.
type LegacyConversationCursor struct {
	// ChannelID is the canonical internal channel identifier.
	ChannelID string
	// ChannelType identifies the channel namespace.
	ChannelType uint8
	// LastMessageSeq is the exclusive client message floor.
	LastMessageSeq uint64
}

// LegacySyncRequest preserves the public /conversation/sync compatibility
// contract while keeping its transport encoding out of the use case.
type LegacySyncRequest struct {
	// UID owns the membership directory being synchronized.
	UID string
	// Version preserves the old positive-version incremental switch.
	Version int64
	// ClientLastMessageSeqs contains entry-normalized per-channel cursors.
	ClientLastMessageSeqs []LegacyConversationCursor
	// MessageCount bounds recent messages per conversation and may be reduced
	// to share the response's record budget across all selected conversations.
	MessageCount int
	// OnlyUnread enables the old effective-read-floor mode.
	OnlyUnread bool
	// ExcludeChannelTypes contains legacy channel categories to omit unless explicitly known by the client.
	ExcludeChannelTypes []uint8
	// Page is the old one-based page; zero disables page slicing.
	Page int
	// PageSize is normalized to the old default of 100 and maximum of 500 when paging.
	PageSize int
}

// LegacyMessageFlags contains durable header flags exposed to older clients.
type LegacyMessageFlags struct {
	// NoPersist mirrors the legacy message header bit.
	NoPersist bool
	// RedDot mirrors the legacy message header bit.
	RedDot bool
	// SyncOnce mirrors the legacy message header bit.
	SyncOnce bool
}

// LegacyMessageEventMeta is the entry-independent event summary embedded in a
// legacy stream message.
type LegacyMessageEventMeta struct {
	// HasEvents reports whether compact event lanes exist.
	HasEvents bool
	// Completed reports whether the reserved finish lane exists.
	Completed bool
	// EventVersion is the latest compatible event projection version.
	EventVersion uint64
	// LastMsgEventSeq is the greatest sequence among returned event lanes.
	LastMsgEventSeq uint64
	// EventCount is the number of non-finish event lanes.
	EventCount int
	// OpenEventCount is the number of event lanes still open.
	OpenEventCount int
	// Events contains event lanes in stable key order.
	Events []LegacyMessageEventKeyMeta
}

// LegacyMessageEventKeyMeta is one compact legacy stream event lane.
type LegacyMessageEventKeyMeta struct {
	// EventKey identifies the event lane.
	EventKey string
	// Status is the projected lane status.
	Status string
	// LastMsgEventSeq is the latest sequence applied to this lane.
	LastMsgEventSeq uint64
	// EndReason is the legacy terminal reason.
	EndReason uint8
	// Error is the legacy terminal error text.
	Error string
	// Snapshot is the decoded full-mode event state.
	Snapshot any
}

// LegacyMessageEventSyncHint identifies the fine-grained event sync cursor.
type LegacyMessageEventSyncHint struct {
	// ClientMsgNo identifies the base message.
	ClientMsgNo string
	// FromMsgEventSeq is the first event sequence a client should request.
	FromMsgEventSeq uint64
}

// LegacyRecentMessage is one message embedded in a legacy conversation row.
type LegacyRecentMessage struct {
	// Version and UpdatedAtMS describe the latest payload replacement, independent of conversation ordering.
	Version     uint64
	UpdatedAtMS int64
	// Flags contains legacy frame-header flags.
	Flags LegacyMessageFlags
	// Setting contains legacy message setting bits.
	Setting uint8
	// MessageID is the durable global message identifier.
	MessageID uint64
	// ClientMsgNo is the client idempotency identifier.
	ClientMsgNo string
	// MessageSeq is the committed channel sequence.
	MessageSeq uint64
	// FromUID is the original sender identifier.
	FromUID string
	// ChannelID is the canonical internal channel identifier.
	ChannelID string
	// ChannelType identifies the channel namespace.
	ChannelType uint8
	// Topic is the optional legacy topic.
	Topic string
	// Expire is the legacy expiry value.
	Expire uint32
	// Timestamp is the server append time in Unix seconds.
	Timestamp int32
	// Payload is immutable base-message content owned by this result.
	Payload []byte
	// End is the legacy stream terminal marker.
	End uint8
	// EndReason is the legacy stream terminal reason.
	EndReason uint8
	// Error is the legacy stream terminal error.
	Error string
	// StreamData is the legacy main-lane compact snapshot.
	StreamData []byte
	// EventMeta contains the full legacy stream event summary when present.
	EventMeta *LegacyMessageEventMeta
	// EventHint points to the compatible fine-grained event cursor.
	EventHint *LegacyMessageEventSyncHint
}

// LegacyMessageQuery requests the newest bounded messages after one exclusive
// client or badge position.
type LegacyMessageQuery struct {
	// ChannelID is the canonical channel to read.
	ChannelID string
	// ChannelType identifies the channel namespace.
	ChannelType uint8
	// AfterMessageSeq is an exclusive lower message bound.
	AfterMessageSeq uint64
	// Limit bounds returned recent messages.
	Limit int
}

// LegacyMessageReadResult is aligned with one LegacyMessageQuery.
type LegacyMessageReadResult struct {
	// ChannelID preserves positional query identity.
	ChannelID string
	// ChannelType preserves positional query identity.
	ChannelType uint8
	// Messages are ordered by ascending sequence at this port.
	Messages []LegacyRecentMessage
	// Err is scoped to this channel read.
	Err error
}

// LegacyMessageReader performs one bounded persisted batch read.
type LegacyMessageReader interface {
	// ReadLegacyMessagesBatch returns one aligned result for every query.
	ReadLegacyMessagesBatch(context.Context, string, []LegacyMessageQuery) ([]LegacyMessageReadResult, error)
}

// OwnedLegacyMessageReader is an optional LegacyMessageReader port whose
// returned message slices and payloads are already detached from reader state
// and may be reversed and returned without another defensive clone.
type OwnedLegacyMessageReader interface {
	ReadOwnedLegacyMessagesBatch(context.Context, string, []LegacyMessageQuery) ([]LegacyMessageReadResult, error)
}

// LegacyConversation is the entry-independent form of one old sync response.
type LegacyConversation struct {
	// ChannelID is the canonical internal channel identifier.
	ChannelID string
	// ChannelType identifies the channel namespace.
	ChannelType uint8
	// Unread is the effective unread badge count.
	Unread uint64
	// Timestamp is the newest returned message time in Unix seconds.
	Timestamp int64
	// LastMessageSeq is the newest returned message sequence.
	LastMessageSeq uint64
	// LastClientMsgNo is the newest returned client message identifier.
	LastClientMsgNo string
	// OffsetMessageSeq preserves the retired legacy response field.
	OffsetMessageSeq int64
	// ReadToMessageSeq is the effective badge floor.
	ReadToMessageSeq uint64
	// Version is the newest returned message timestamp in Unix nanoseconds.
	Version int64
	// Recents contains newest-first compatible messages.
	Recents []LegacyRecentMessage
}

// LegacySyncResult contains the old endpoint's array rows.
type LegacySyncResult struct {
	// Items is serialized as the old raw conversation array.
	Items []LegacyConversation
}

// LegacySyncer is implemented by a conversation application with the legacy
// message-read port wired by the composition root.
type LegacySyncer interface {
	SyncLegacy(context.Context, LegacySyncRequest) (LegacySyncResult, error)
}

// SyncLegacy builds the legacy conversation array from the current durable
// membership directory and current-Leader persisted Channel messages.
func (a *App) SyncLegacy(ctx context.Context, req LegacySyncRequest) (LegacySyncResult, error) {
	uid := strings.TrimSpace(req.UID)
	if uid == "" {
		return LegacySyncResult{}, ErrInvalidRequest
	}
	result := LegacySyncResult{Items: make([]LegacyConversation, 0)}
	if req.MessageCount <= 0 {
		return result, nil
	}
	if a == nil || a.legacyMessages == nil {
		return LegacySyncResult{}, ErrLegacyMessageReaderRequired
	}
	if a.directory == nil || a.hydrator == nil {
		return LegacySyncResult{}, ErrStoreRequired
	}
	if err := ctx.Err(); err != nil {
		return LegacySyncResult{}, err
	}
	select {
	case a.listAdmission <- struct{}{}:
		defer func() { <-a.listAdmission }()
	default:
		return LegacySyncResult{}, ErrListBusy
	}
	ctx, cancel := withBoundedTimeout(ctx, listReadTimeout)
	defer cancel()
	lease := readpool.FromContext(ctx)
	items, err := a.listLegacyConversationCandidates(ctx, uid, legacyConversationPrefixLimit(req.Page, req.PageSize))
	if err != nil {
		return LegacySyncResult{}, err
	}
	cursors := legacyConversationCursorMap(req.ClientLastMessageSeqs)
	items = legacyConversationPage(items, req.Page, req.PageSize)
	excludedTypes := legacyExcludedChannelTypes(req.ExcludeChannelTypes)
	var selected []Conversation
	unfiltered := len(excludedTypes) == 0 && !req.OnlyUnread
	if unfiltered {
		selected = items
	} else {
		selected = conversationSlicePool.MakeCap(lease, len(items))
	}
	queries := legacyMessageQuerySlicePool.MakeCap(lease, len(items))
	for i := range items {
		item := &items[i]
		var (
			clientSeq          uint64
			clientKnowsChannel bool
		)
		if len(cursors) > 0 {
			clientSeq, clientKnowsChannel = cursors[ConversationKey{ChannelID: item.ChannelID, ChannelType: item.ChannelType}]
		}
		if !unfiltered {
			if _, excluded := excludedTypes[uint8(item.ChannelType)]; excluded && !clientKnowsChannel {
				continue
			}
			if req.OnlyUnread && item.Unread == 0 && !clientKnowsChannel {
				continue
			}
		}
		afterMessageSeq := clientSeq
		if (!clientKnowsChannel || clientSeq == 0) && (req.OnlyUnread || req.Version > 0) {
			afterMessageSeq = legacyEffectiveReadSeq(*item)
		}
		// An advanced legacy cursor does not prove that an empty-number head
		// was stored successfully: old clients collide on that empty key.
		// Edited heads also need rereading even when the ordinary sequence cursor
		// has caught up; recents is a latest-state upsert for that same identity.
		// Re-read only that latest visible message so its stable read alias can
		// repair the preview. Membership/read/delete positions remain unchanged.
		if last := item.LastMessage; last != nil && last.MessageID != 0 && (last.ClientMsgNo == "" || last.Version > 0) && last.MessageSeq > 0 && afterMessageSeq >= last.MessageSeq {
			afterMessageSeq = last.MessageSeq - 1
		}
		if !unfiltered {
			selected = append(selected, *item)
		}
		queries = append(queries, LegacyMessageQuery{
			ChannelID: item.ChannelID, ChannelType: uint8(item.ChannelType),
			AfterMessageSeq: afterMessageSeq,
			Limit:           req.MessageCount,
		})
	}
	if len(queries) == 0 {
		return result, nil
	}
	// Share the record budget after pagination and filtering, preserving every
	// selected conversation. The candidate cap keeps this per-Channel limit positive.
	messageCount := min(req.MessageCount, legacyRecentMessageBudget/len(queries))
	for index := range queries {
		queries[index].Limit = messageCount
	}
	responseBytes := 0
	ownedReader, ownedMessages := a.legacyMessages.(OwnedLegacyMessageReader)
	var readResults []LegacyMessageReadResult
	if len(queries) > legacyMessageBatchMaxItems {
		readResults = make([]LegacyMessageReadResult, 0, len(queries))
	}
	for start := 0; start < len(queries); start += legacyMessageBatchMaxItems {
		end := min(start+legacyMessageBatchMaxItems, len(queries))
		var (
			batch []LegacyMessageReadResult
			err   error
		)
		if ownedMessages {
			batch, err = ownedReader.ReadOwnedLegacyMessagesBatch(ctx, uid, queries[start:end])
		} else {
			batch, err = a.legacyMessages.ReadLegacyMessagesBatch(ctx, uid, queries[start:end])
		}
		if err != nil {
			return LegacySyncResult{}, err
		}
		if len(batch) != end-start {
			return LegacySyncResult{}, ErrLegacyMessageResultMismatch
		}
		for _, item := range batch {
			if item.Err != nil {
				return LegacySyncResult{}, item.Err
			}
			for _, msg := range item.Messages {
				responseBytes += len(msg.Payload) + len(msg.StreamData)
				if responseBytes > legacyRecentPayloadBudget {
					return LegacySyncResult{}, ErrLegacySyncBudgetExceeded
				}
			}
		}
		if start == 0 && end == len(queries) {
			readResults = batch
		} else {
			readResults = append(readResults, batch...)
		}
	}
	if len(readResults) != len(selected) {
		return LegacySyncResult{}, ErrLegacyMessageResultMismatch
	}
	result.Items = legacyConversationSlicePool.MakeCap(lease, len(selected))
	for index, item := range selected {
		readResult := readResults[index]
		if readResult.ChannelID != item.ChannelID || int64(readResult.ChannelType) != item.ChannelType {
			return LegacySyncResult{}, ErrLegacyMessageResultMismatch
		}
		if readResult.Err != nil {
			return LegacySyncResult{}, readResult.Err
		}
		messages := readResult.Messages
		if !ownedMessages {
			messages = cloneLegacyRecentMessages(readResult.Messages)
		}
		if len(messages) == 0 {
			continue
		}
		reverseLegacyRecentMessages(messages)
		last := messages[0]
		result.Items = append(result.Items, LegacyConversation{
			ChannelID: item.ChannelID, ChannelType: uint8(item.ChannelType), Unread: item.Unread,
			Timestamp: int64(last.Timestamp), LastMessageSeq: last.MessageSeq,
			LastClientMsgNo: last.ClientMsgNo, ReadToMessageSeq: legacyEffectiveReadSeq(item),
			Version: time.Unix(int64(last.Timestamp), 0).UnixNano(), Recents: messages,
		})
	}
	return result, nil
}

func legacyEffectiveReadSeq(item Conversation) uint64 {
	if item.effectiveReadKnown {
		return maxMembershipFloor(item.ReadSeq, item.effectiveReadSeq)
	}
	readSeq := item.ReadSeq
	if item.LastMessage == nil || item.LastMessage.MessageSeq < item.Unread {
		return readSeq
	}
	effective := item.LastMessage.MessageSeq - item.Unread
	if effective > readSeq {
		return effective
	}
	return readSeq
}

// listLegacyConversationCandidates retains at most 1,000 memberships, preferring
// persons among zero-activation rows before applying that bound. The unchanged
// directory index can put those persons after arbitrarily many groups, so the
// metadata-only walk shares the request deadline rather than a raw-row limit.
func (a *App) listLegacyConversationCandidates(ctx context.Context, uid string, target int) ([]Conversation, error) {
	var (
		preferred []metadb.UserChannelMembership
		fallback  []metadb.UserChannelMembership
		rows      []metadb.UserChannelMembership
	)
	cursor := metadb.UserChannelMembershipCursor{}
	firstPage := true
	for len(preferred) < legacyConversationSyncMaxCandidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		limit := min(maxListLimit, legacyConversationSyncMaxCandidates-len(preferred))
		page, next, done, err := a.directory.ListUserChannelMembershipPage(ctx, uid, cursor, limit)
		if err != nil {
			return nil, err
		}
		if firstPage && done {
			// Single-page common case: borrow the page slice read-only without copying
			// when every row is a preferred non-thread already in legacy sort order.
			allPreferred := true
			for i := range page {
				if page[i].ChannelType == channelTypeThread || (page[i].ActivatedAt <= 0 && page[i].ChannelType != channelTypePerson) {
					allPreferred = false
					break
				}
			}
			if allPreferred && legacyMembershipRowsSorted(page) {
				rows = page
				break
			}
		}
		firstPage = false
		if preferred == nil && len(page) > 0 {
			preferred = make([]metadb.UserChannelMembership, 0, len(page))
		}
		for _, row := range page {
			if row.ChannelType == channelTypeThread {
				continue
			}
			if row.ActivatedAt > 0 || row.ChannelType == channelTypePerson {
				preferred = append(preferred, row)
				if len(fallback) > 0 {
					fallback = fallback[:min(len(fallback), legacyConversationSyncMaxCandidates-len(preferred))]
				}
			} else if len(preferred)+len(fallback) < legacyConversationSyncMaxCandidates {
				if fallback == nil {
					fallback = make([]metadb.UserChannelMembership, 0, min(maxListLimit, len(page)))
				}
				fallback = append(fallback, row)
			}
		}
		if done {
			break
		}
		if next.ChannelID == "" || next == cursor {
			return nil, ErrLegacyDirectoryDidNotAdvance
		}
		cursor = next
	}
	if rows == nil {
		rows = preferred
		if len(fallback) > 0 {
			rows = append(rows, fallback...)
		}
		if !legacyMembershipRowsSorted(rows) {
			sort.SliceStable(rows, func(i, j int) bool {
				return legacyMembershipRowLess(rows[i], rows[j])
			})
		}
	}
	lease := readpool.FromContext(ctx)
	var items []Conversation
	for offset := 0; offset < len(rows) && len(items) < target; {
		limit := min(maxListLimit, len(rows)-offset, target-len(items))
		page, err := a.hydrateMembershipDirectory(ctx, uid, rows[offset:offset+limit], ListResult{
			Items: conversationSlicePool.MakeCap(lease, limit),
		})
		if err != nil {
			return nil, err
		}
		if offset == 0 && (offset+limit >= len(rows) || len(page.Items) >= target) {
			items = page.Items
			break
		}
		if items == nil {
			items = make([]Conversation, 0, min(len(rows), target))
		}
		items = append(items, page.Items...)
		offset += limit
	}
	sortLegacyConversations(items)
	return items, nil
}

func legacyMembershipRowLess(left, right metadb.UserChannelMembership) bool {
	if left.ActivatedAt != right.ActivatedAt {
		return left.ActivatedAt > right.ActivatedAt
	}
	if left.ActivatedAt == 0 {
		leftPerson := left.ChannelType == channelTypePerson
		rightPerson := right.ChannelType == channelTypePerson
		if leftPerson != rightPerson {
			return leftPerson
		}
	}
	if left.ChannelID != right.ChannelID {
		return left.ChannelID < right.ChannelID
	}
	return left.ChannelType < right.ChannelType
}

func legacyMembershipRowsSorted(rows []metadb.UserChannelMembership) bool {
	for i := 1; i < len(rows); i++ {
		if legacyMembershipRowLess(rows[i], rows[i-1]) {
			return false
		}
	}
	return true
}

func legacyConversationLess(left, right *Conversation) bool {
	if left.ActiveAt != right.ActiveAt {
		return left.ActiveAt > right.ActiveAt
	}
	if left.ActiveAt == 0 {
		leftPerson := left.ChannelType == channelTypePerson
		rightPerson := right.ChannelType == channelTypePerson
		if leftPerson != rightPerson {
			return leftPerson
		}
	}
	if left.ChannelID != right.ChannelID {
		return left.ChannelID < right.ChannelID
	}
	return left.ChannelType < right.ChannelType
}

func sortLegacyConversations(items []Conversation) {
	sorted := true
	for i := 1; i < len(items); i++ {
		if legacyConversationLess(&items[i], &items[i-1]) {
			sorted = false
			break
		}
	}
	if sorted {
		return
	}
	sort.SliceStable(items, func(left, right int) bool {
		return legacyConversationLess(&items[left], &items[right])
	})
}

// legacyConversationPrefixLimit bounds hydration before post-page filters.
// Unpaged requests and out-of-range pages retain the 1,000-candidate scan cap.
func legacyConversationPrefixLimit(page, pageSize int) int {
	pageSize = normalizeLegacyPageSize(pageSize)
	if page <= 0 || page > legacyConversationSyncMaxCandidates/pageSize {
		return legacyConversationSyncMaxCandidates
	}
	return page * pageSize
}

func normalizeLegacyPageSize(pageSize int) int {
	if pageSize <= 0 {
		return 100
	}
	return min(pageSize, 500)
}

func legacyConversationPage(items []Conversation, page, pageSize int) []Conversation {
	if page <= 0 {
		return items
	}
	pageSize = normalizeLegacyPageSize(pageSize)
	// Check the quotient first so a huge page cannot overflow into an earlier page.
	if len(items) == 0 || page-1 > (len(items)-1)/pageSize {
		return nil
	}
	start := (page - 1) * pageSize
	return items[start : start+min(pageSize, len(items)-start)]
}

func legacyExcludedChannelTypes(types []uint8) map[uint8]struct{} {
	if len(types) == 0 {
		return nil
	}
	result := make(map[uint8]struct{}, len(types))
	for _, channelType := range types {
		result[channelType] = struct{}{}
	}
	return result
}

func legacyConversationCursorMap(cursors []LegacyConversationCursor) map[ConversationKey]uint64 {
	if len(cursors) == 0 {
		return nil
	}
	result := make(map[ConversationKey]uint64, len(cursors))
	for _, cursor := range cursors {
		channelID := strings.TrimSpace(cursor.ChannelID)
		if channelID == "" || cursor.ChannelType == 0 || cursor.ChannelType == channelTypeThread {
			continue
		}
		result[ConversationKey{ChannelID: channelID, ChannelType: int64(cursor.ChannelType)}] = cursor.LastMessageSeq
	}
	return result
}

func cloneLegacyRecentMessages(messages []LegacyRecentMessage) []LegacyRecentMessage {
	result := make([]LegacyRecentMessage, len(messages))
	copy(result, messages)
	for index := range result {
		result[index].Payload = append([]byte(nil), messages[index].Payload...)
		result[index].StreamData = append([]byte(nil), messages[index].StreamData...)
		result[index].EventMeta = cloneLegacyMessageEventMeta(messages[index].EventMeta)
		if messages[index].EventHint != nil {
			hint := *messages[index].EventHint
			result[index].EventHint = &hint
		}
	}
	return result
}

func cloneLegacyMessageEventMeta(meta *LegacyMessageEventMeta) *LegacyMessageEventMeta {
	if meta == nil {
		return nil
	}
	result := *meta
	result.Events = append([]LegacyMessageEventKeyMeta(nil), meta.Events...)
	return &result
}

func reverseLegacyRecentMessages(messages []LegacyRecentMessage) {
	for left, right := 0, len(messages)-1; left < right; left, right = left+1, right-1 {
		messages[left], messages[right] = messages[right], messages[left]
	}
}
