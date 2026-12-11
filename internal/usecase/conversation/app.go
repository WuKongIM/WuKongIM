package conversation

import (
	"context"
	"errors"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
)

var (
	conversationSlicePool       = readpool.NewSlicePool[Conversation](256)
	legacyConversationSlicePool = readpool.NewSlicePool[LegacyConversation](256)
	legacyMessageQuerySlicePool = readpool.NewSlicePool[LegacyMessageQuery](256)
)

func noopCancel() {}

func withBoundedTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if ctx != nil {
		if deadline, ok := ctx.Deadline(); ok && !deadline.After(time.Now().Add(timeout)) {
			return ctx, noopCancel
		}
	}
	return context.WithTimeout(ctx, timeout)
}

const (
	defaultListLimit       = 50
	maxListLimit           = 200
	maxConcurrentListPages = 16
	listReadTimeout        = 5 * time.Second
)

var (
	// ErrStoreRequired indicates that the conversation usecase has no storage backend.
	ErrStoreRequired = errors.New("internal/usecase/conversation: store required")
	// ErrInvalidRequest indicates that a list request is malformed.
	ErrInvalidRequest = errors.New("internal/usecase/conversation: invalid request")
	// ErrListBusy rejects excess concurrent pages before scanning memberships.
	ErrListBusy = errors.New("internal/usecase/conversation: list capacity exceeded")
)

// DirectoryStore pages UID-owned ordinary membership rows.
// Pages preserve the durable activation index and return at most the requested
// number of candidates. Encoded string order is not Go string comparison order.
type DirectoryStore interface {
	ListUserChannelMembershipPage(ctx context.Context, uid string, after metadb.UserChannelMembershipCursor, limit int) ([]metadb.UserChannelMembership, metadb.UserChannelMembershipCursor, bool, error)
}

// HydrationOutcome classifies one aligned channel-head result.
type HydrationOutcome uint8

const (
	HydrationOK HydrationOutcome = iota + 1
	HydrationNoVisibleMessage
	HydrationDelete
	HydrationRetryable
)

// HydrationResult contains bounded Channel-Leader data for one membership.
// ReadThroughSeq is disk LEO for list previews and committed HW for commands.
type HydrationResult struct {
	// NonBusinessUnread excludes recovery and SyncOnce records from badge math.
	NonBusinessUnread uint64
	// UnreadBoundary is a leader-selected ordinary-message boundary.
	UnreadBoundary         uint64
	BoundaryComputed       bool
	Key                    ConversationKey
	Outcome                HydrationOutcome
	ReadThroughSeq         uint64
	RetentionThroughSeq    uint64
	CurrentUserLastSendSeq uint64
	LastMessage            *LastMessage
}

// HeadHydrator separates persisted list previews from committed mutation reads.
type HeadHydrator interface {
	// HydratePersistedConversationHeads reads disk-only previews and fails the batch on any unavailable item.
	HydratePersistedConversationHeads(context.Context, string, []metadb.UserChannelMembership) ([]HydrationResult, error)
	HydrateConversationHeads(ctx context.Context, uid string, memberships []metadb.UserChannelMembership, keepUnread ...uint64) ([]HydrationResult, error)
}

// OwnedHeadHydrator is an optional HeadHydrator port whose persisted head
// results transfer freshly detached LastMessage and Payload ownership, avoiding
// a second defensive clone inside hydrateMembershipDirectory.
type OwnedHeadHydrator interface {
	HydrateOwnedPersistedConversationHeads(context.Context, string, []metadb.UserChannelMembership) ([]HydrationResult, error)
}

// MembershipMutationStore reads and mutates UID-owned personal membership
// state. It is the durable source for badge, hide, and activation commands.
type MembershipMutationStore interface {
	GetUserChannelMembership(ctx context.Context, uid, channelID string, channelType int64) (metadb.UserChannelMembership, bool, error)
	AdvanceUserChannelMembershipReadSeq(ctx context.Context, uid, channelID string, channelType int64, readSeq uint64, updatedAt int64) error
	HideUserChannelMembership(ctx context.Context, uid, channelID string, channelType int64, deletedToSeq uint64, updatedAt int64) error
	ActivateUserChannelMembership(ctx context.Context, uid, channelID string, channelType int64, activatedAt, updatedAt int64) error
}

// Options contains dependencies and read bounds for the conversation usecase.
type Options struct {
	// Directory reads UID-owned membership pages.
	Directory DirectoryStore
	// Hydrator performs bounded channel-head reads for one membership page.
	Hydrator HeadHydrator
	// MembershipMutations owns ordinary per-user badge, hide, and activation state.
	MembershipMutations MembershipMutationStore
	// LegacyMessages reads bounded persisted message tails for /conversation/sync compatibility.
	LegacyMessages LegacyMessageReader
	// Now returns the current time for mutation timestamps.
	Now func() time.Time
	// TombstonesRetainedSince reports the oldest deletion coverage still guaranteed.
	// Zero means tombstones have not been expired.
	TombstonesRetainedSince func() int64
}

// App coordinates entry-agnostic conversation list reads.
type App struct {
	// listAdmission bounds all concurrent pages and rejects overflow without queuing.
	listAdmission           chan struct{}
	directory               DirectoryStore
	hydrator                HeadHydrator
	memberships             MembershipMutationStore
	legacyMessages          LegacyMessageReader
	now                     func() time.Time
	tombstonesRetainedSince func() int64
}

// New creates a conversation usecase.
func New(opts Options) *App {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.TombstonesRetainedSince == nil {
		opts.TombstonesRetainedSince = func() int64 { return 0 }
	}
	return &App{
		listAdmission:           make(chan struct{}, maxConcurrentListPages),
		directory:               opts.Directory,
		hydrator:                opts.Hydrator,
		memberships:             opts.MembershipMutations,
		legacyMessages:          opts.LegacyMessages,
		now:                     opts.Now,
		tombstonesRetainedSince: opts.TombstonesRetainedSince,
	}
}

// List returns one active-index conversation page for uid.
func (a *App) List(ctx context.Context, req ListRequest) (ListResult, error) {
	if a == nil || a.directory == nil || a.hydrator == nil {
		return ListResult{}, ErrStoreRequired
	}
	if err := ctx.Err(); err != nil {
		return ListResult{}, err
	}
	select {
	case a.listAdmission <- struct{}{}:
		defer func() { <-a.listAdmission }()
	default:
		return ListResult{}, ErrListBusy
	}
	ctx, cancel := withBoundedTimeout(ctx, listReadTimeout)
	defer cancel()
	return a.listMembershipDirectory(ctx, req)
}

func (a *App) listMembershipDirectory(ctx context.Context, req ListRequest) (ListResult, error) {
	if err := validateListRequest(req); err != nil {
		return ListResult{}, err
	}
	limit := normalizeListLimit(req.Limit)
	rows, next, done, err := a.directory.ListUserChannelMembershipPage(ctx, req.UID, req.Cursor.toMembershipMeta(), limit)
	if err != nil {
		return ListResult{}, err
	}
	result := ListResult{
		ScannedCandidates: len(rows),
		Items:             conversationSlicePool.MakeCap(readpool.FromContext(ctx), len(rows)),
		Deletes:           make([]ConversationKey, 0),
		Done:              done,
		HasMore:           !done,
		Coverage:          a.now().UnixNano(),
	}
	result.TombstonesRetainedSince = a.tombstonesRetainedSince()
	result.ResetRequired = req.CompletedCoverage > 0 && result.TombstonesRetainedSince > 0 && req.CompletedCoverage < result.TombstonesRetainedSince
	if !done || len(rows) > 0 {
		result.NextCursor = cursorFromMembershipMeta(next)
	}
	return a.hydrateMembershipDirectory(ctx, req.UID, rows, result)
}

// hydrateMembershipDirectory shares aligned persisted hydration and visibility
// rules between canonical directory pages and sorted legacy candidates.
func (a *App) hydrateMembershipDirectory(ctx context.Context, uid string, rows []metadb.UserChannelMembership, result ListResult) (ListResult, error) {
	allLive := true
	for _, row := range rows {
		if row.ChannelType == int64(channelTypeThread) || row.Tombstone {
			allLive = false
			break
		}
	}
	var live []metadb.UserChannelMembership
	if allLive {
		live = rows
	} else {
		live = make([]metadb.UserChannelMembership, 0, len(rows))
		for _, row := range rows {
			if row.ChannelType == int64(channelTypeThread) {
				continue
			}
			if row.Tombstone {
				result.Deletes = append(result.Deletes, ConversationKey{ChannelID: row.ChannelID, ChannelType: row.ChannelType})
				continue
			}
			live = append(live, row)
		}
	}
	if len(live) == 0 {
		return result, nil
	}
	var (
		hydrated []HydrationResult
		err      error
		owned    bool
	)
	if ownedHydrator, ok := a.hydrator.(OwnedHeadHydrator); ok {
		hydrated, err = ownedHydrator.HydrateOwnedPersistedConversationHeads(ctx, uid, live)
		owned = true
	} else {
		hydrated, err = a.hydrator.HydratePersistedConversationHeads(ctx, uid, live)
	}
	if err != nil {
		return ListResult{}, err
	}
	if len(hydrated) != len(live) {
		return ListResult{}, errors.New("internal/usecase/conversation: misaligned hydration result")
	}
	for i, row := range live {
		head := hydrated[i]
		key := ConversationKey{ChannelID: row.ChannelID, ChannelType: row.ChannelType}
		if head.Key != key {
			return ListResult{}, errors.New("internal/usecase/conversation: misaligned hydration key")
		}
		switch head.Outcome {
		case HydrationDelete:
			result.Deletes = append(result.Deletes, key)
		case HydrationRetryable:
			return ListResult{}, ErrRouteNotReady
		case HydrationOK, HydrationNoVisibleMessage:
			if item, ok := conversationFromMembershipOwned(row, head, owned); ok {
				result.Items = append(result.Items, item)
			}
		default:
			return ListResult{}, errors.New("internal/usecase/conversation: invalid hydration outcome")
		}
	}
	return result, nil
}

func conversationFromMembership(row metadb.UserChannelMembership, head HydrationResult) (Conversation, bool) {
	return conversationFromMembershipOwned(row, head, false)
}

func conversationFromMembershipOwned(row metadb.UserChannelMembership, head HydrationResult, owned bool) (Conversation, bool) {
	// Recovery barriers advance the log frontier without adding a business message.
	if row.ConversationHiddenThroughSeq > 0 && row.ActivatedAt <= 0 && (head.LastMessage == nil || head.LastMessage.MessageSeq <= row.ConversationHiddenThroughSeq) {
		return Conversation{}, false
	}
	visibleMessage := head.LastMessage != nil && head.LastMessage.MessageSeq >= row.JoinSeq && head.LastMessage.MessageSeq > row.DeletedToSeq && head.LastMessage.MessageSeq > head.RetentionThroughSeq
	if !visibleMessage && row.ActivatedAt <= 0 {
		return Conversation{}, false
	}
	visibilityFloor := maxMembershipFloor(joinVisibilityFloor(row.JoinSeq), row.DeletedToSeq, head.RetentionThroughSeq)
	effectiveRead := maxMembershipFloor(visibilityFloor, row.ReadSeq, head.CurrentUserLastSendSeq)
	unread := uint64(0)
	if head.ReadThroughSeq > effectiveRead {
		unread = head.ReadThroughSeq - effectiveRead
		unread -= min(unread, head.NonBusinessUnread)
	}
	var last *LastMessage
	if visibleMessage && head.LastMessage != nil && head.LastMessage.MessageSeq > visibilityFloor {
		if owned {
			last = head.LastMessage
		} else {
			cloned := *head.LastMessage
			cloned.Payload = append([]byte(nil), cloned.Payload...)
			last = &cloned
		}
	}
	return Conversation{
		effectiveReadSeq: effectiveRead, effectiveReadKnown: true,
		ChannelID: row.ChannelID, ChannelType: row.ChannelType, JoinSeq: row.JoinSeq,
		ActiveAt: row.ActivatedAt, ReadSeq: row.ReadSeq, DeletedToSeq: row.DeletedToSeq,
		UpdatedAt: row.UpdatedAt, LastMessage: last, Unread: unread,
	}, true
}

func joinVisibilityFloor(joinSeq uint64) uint64 {
	if joinSeq == 0 {
		return 0
	}
	return joinSeq - 1
}

func maxMembershipFloor(values ...uint64) uint64 {
	var out uint64
	for _, value := range values {
		if value > out {
			out = value
		}
	}
	return out
}

func validateListRequest(req ListRequest) error {
	if req.UID == "" {
		return ErrInvalidRequest
	}
	if req.CompletedCoverage < 0 {
		return ErrInvalidRequest
	}
	if req.Limit < 0 || req.Limit > maxListLimit {
		return ErrInvalidRequest
	}
	if req.Cursor != (Cursor{}) && (req.Cursor.ActiveAt < 0 || req.Cursor.ChannelID == "" || req.Cursor.ChannelType == 0) {
		return ErrInvalidRequest
	}
	return nil
}

func (c Cursor) toMembershipMeta() metadb.UserChannelMembershipCursor {
	if c == (Cursor{}) {
		return metadb.UserChannelMembershipCursor{}
	}
	return metadb.UserChannelMembershipCursor{ActivatedAt: c.ActiveAt, ChannelID: c.ChannelID, ChannelType: c.ChannelType}
}

func cursorFromMembershipMeta(cursor metadb.UserChannelMembershipCursor) Cursor {
	return Cursor{ActiveAt: cursor.ActivatedAt, ChannelID: cursor.ChannelID, ChannelType: cursor.ChannelType}
}

func normalizeListLimit(limit int) int {
	if limit <= 0 {
		return defaultListLimit
	}
	return limit
}
