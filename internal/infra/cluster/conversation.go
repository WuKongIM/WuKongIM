package cluster

import (
	"context"
	"errors"

	conversationusecase "github.com/WuKongIM/WuKongIM/internal/usecase/conversation"
	channelruntime "github.com/WuKongIM/WuKongIM/pkg/channel"
	pkgcluster "github.com/WuKongIM/WuKongIM/pkg/cluster"
	clusterchannels "github.com/WuKongIM/WuKongIM/pkg/cluster/channels"
	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

var (
	infraHydrationResultSlicePool = readpool.NewSlicePool[conversationusecase.HydrationResult](256)
	infraLastMessageSlicePool     = readpool.NewSlicePool[conversationusecase.LastMessage](256)
	infraChannelIDSlicePool       = readpool.NewSlicePool[channelruntime.ChannelID](256)
	infraBadgeQuerySlicePool      = readpool.NewSlicePool[clusterchannels.ConversationBadgeQuery](256)
)

// MembershipConversationNode exposes the UID directory and Channel-leader
// head-read surfaces used to construct transient conversations.
type MembershipConversationNode interface {
	ReadChannelPersistedConversationHeads(context.Context, []channelruntime.ChannelID, string, ...clusterchannels.ConversationBadgeQuery) ([]clusterchannels.ConversationHeadResult, error)
	ListUserChannelMembershipPage(context.Context, string, metadb.UserChannelMembershipCursor, int) ([]metadb.UserChannelMembership, metadb.UserChannelMembershipCursor, bool, error)
	ReadChannelConversationHeads(context.Context, []channelruntime.ChannelID, string, ...clusterchannels.ConversationBadgeQuery) ([]clusterchannels.ConversationHeadResult, error)
}

// MembershipMutationNode exposes UID-owned personal membership state.
type MembershipMutationNode interface {
	GetUserChannelMembership(context.Context, string, string, int64) (metadb.UserChannelMembership, bool, error)
	AdvanceUserChannelMembershipReadSeq(context.Context, string, string, int64, uint64, int64) error
	HideUserChannelMembership(context.Context, string, string, int64, uint64, int64) error
	ActivateUserChannelMembership(context.Context, string, string, int64, int64, int64) error
}

// ConversationNode is the complete cluster facade needed by the
// membership-backed conversation use case.
type ConversationNode interface {
	MembershipConversationNode
	MembershipMutationNode
}

// ConversationStore adapts cluster operations to conversation use-case ports.
type ConversationStore struct {
	node ConversationNode
}

var _ conversationusecase.DirectoryStore = (*ConversationStore)(nil)
var _ conversationusecase.HeadHydrator = (*ConversationStore)(nil)
var _ conversationusecase.OwnedHeadHydrator = (*ConversationStore)(nil)
var _ conversationusecase.MembershipMutationStore = (*ConversationStore)(nil)

// ownsNodeReadPayloads reports whether the backing cluster node guarantees
// freshly allocated caller-owned read slices and payload bytes per pkg/cluster/FLOW.md.
func (s *ConversationStore) ownsNodeReadPayloads() bool {
	if s == nil {
		return false
	}
	_, ok := s.node.(*pkgcluster.Node)
	return ok
}

// NewConversationStore creates a cluster-backed membership directory.
func NewConversationStore(node ConversationNode) *ConversationStore {
	return &ConversationStore{node: node}
}

// SupportsMembershipDirectory reports whether the complete facade is present.
func (s *ConversationStore) SupportsMembershipDirectory() bool {
	return s != nil && s.node != nil
}

// ListUserChannelMembershipPage reads one stable UID directory page.
func (s *ConversationStore) ListUserChannelMembershipPage(ctx context.Context, uid string, after metadb.UserChannelMembershipCursor, limit int) ([]metadb.UserChannelMembership, metadb.UserChannelMembershipCursor, bool, error) {
	if s == nil || s.node == nil {
		return nil, metadb.UserChannelMembershipCursor{}, false, metadb.ErrNotFound
	}
	rows, cursor, done, err := s.node.ListUserChannelMembershipPage(ctx, uid, after, limit)
	if err != nil {
		return nil, metadb.UserChannelMembershipCursor{}, false, err
	}
	if s.ownsNodeReadPayloads() {
		return rows, cursor, done, nil
	}
	return append([]metadb.UserChannelMembership(nil), rows...), cursor, done, nil
}

// HydrateConversationHeads performs one cluster-facade batch. The cluster
// facade groups channel reads by exact Channel Leader and preserves alignment.
func (s *ConversationStore) HydrateConversationHeads(ctx context.Context, uid string, memberships []metadb.UserChannelMembership, keepUnread ...uint64) ([]conversationusecase.HydrationResult, error) {
	return s.hydrateHeads(ctx, uid, memberships, false, keepUnread...)
}

// HydratePersistedConversationHeads constructs list previews without Channel activation.
func (s *ConversationStore) HydratePersistedConversationHeads(ctx context.Context, uid string, memberships []metadb.UserChannelMembership) ([]conversationusecase.HydrationResult, error) {
	return s.hydrateHeads(ctx, uid, memberships, true)
}

// HydrateOwnedPersistedConversationHeads returns freshly detached persisted
// head results whose ownership transfers directly to the conversation use case.
func (s *ConversationStore) HydrateOwnedPersistedConversationHeads(ctx context.Context, uid string, memberships []metadb.UserChannelMembership) ([]conversationusecase.HydrationResult, error) {
	return s.hydrateHeads(ctx, uid, memberships, true)
}

func (s *ConversationStore) hydrateHeads(ctx context.Context, uid string, memberships []metadb.UserChannelMembership, persisted bool, keepUnread ...uint64) ([]conversationusecase.HydrationResult, error) {
	lease := readpool.FromContext(ctx)
	results := infraHydrationResultSlicePool.MakeLen(lease, len(memberships))
	if len(memberships) == 0 {
		return results, nil
	}
	if s == nil || s.node == nil {
		return nil, metadb.ErrNotFound
	}
	ids := infraChannelIDSlicePool.MakeLen(lease, len(memberships))
	badges := infraBadgeQuerySlicePool.MakeLen(lease, len(memberships))
	for index, row := range memberships {
		results[index].Key = conversationusecase.ConversationKey{ChannelID: row.ChannelID, ChannelType: row.ChannelType}
		if row.ChannelID == "" || row.ChannelType <= 0 || row.ChannelType > 255 {
			return nil, conversationusecase.ErrInvalidRequest
		}
		joinFloor := uint64(0)
		if row.JoinSeq > 0 {
			joinFloor = row.JoinSeq - 1
		}
		badges[index].AfterSeq = max(joinFloor, row.ReadSeq, row.DeletedToSeq)
		if len(keepUnread) != 0 {
			badges[index].KeepUnread = &keepUnread[0]
		}
		ids[index] = channelruntime.ChannelID{ID: row.ChannelID, Type: uint8(row.ChannelType)}
	}
	read := s.node.ReadChannelConversationHeads
	if persisted {
		read = s.node.ReadChannelPersistedConversationHeads
	}
	heads, err := read(ctx, ids, uid, badges...)
	if err != nil {
		return nil, err
	}
	if len(heads) != len(memberships) {
		return nil, channelruntime.ErrInvalidConfig
	}
	ownedNode := s.ownsNodeReadPayloads()
	var lastMessages []conversationusecase.LastMessage
	for index, item := range heads {
		if item.Err != nil {
			switch {
			case errors.Is(item.Err, channelruntime.ErrChannelNotFound):
				results[index].Outcome = conversationusecase.HydrationDelete
			case persisted && retryableConversationHeadError(item.Err):
				return nil, errors.Join(conversationusecase.ErrRouteNotReady, item.Err)
			case !persisted && retryableConversationHeadError(item.Err):
				results[index].Outcome = conversationusecase.HydrationRetryable
			default:
				return nil, item.Err
			}
			continue
		}
		head := item.Head
		results[index].NonBusinessUnread = head.NonBusinessUnread
		results[index].UnreadBoundary = head.UnreadBoundary
		results[index].BoundaryComputed = head.BoundaryComputed
		results[index].ReadThroughSeq = head.ReadThroughSeq
		results[index].RetentionThroughSeq = head.RetentionThroughSeq
		results[index].CurrentUserLastSendSeq = head.CurrentUserLastSendSeq
		if head.Found {
			if lastMessages == nil {
				lastMessages = infraLastMessageSlicePool.MakeLen(lease, len(heads))
			}
			if ownedNode {
				lastMessages[index] = ownedLastMessageFromChannel(head.Message)
			} else {
				lastMessages[index] = lastMessageFromChannel(head.Message)
			}
			results[index].LastMessage = &lastMessages[index]
			results[index].Outcome = conversationusecase.HydrationOK
		} else {
			results[index].Outcome = conversationusecase.HydrationNoVisibleMessage
		}
	}
	return results, nil
}

// GetUserChannelMembership reads one ordinary membership row.
func (s *ConversationStore) GetUserChannelMembership(ctx context.Context, uid, channelID string, channelType int64) (metadb.UserChannelMembership, bool, error) {
	if s == nil || s.node == nil {
		return metadb.UserChannelMembership{}, false, metadb.ErrNotFound
	}
	return s.node.GetUserChannelMembership(ctx, uid, channelID, channelType)
}

func (s *ConversationStore) AdvanceUserChannelMembershipReadSeq(ctx context.Context, uid, channelID string, channelType int64, readSeq uint64, updatedAt int64) error {
	if s == nil || s.node == nil {
		return metadb.ErrNotFound
	}
	return s.node.AdvanceUserChannelMembershipReadSeq(ctx, uid, channelID, channelType, readSeq, updatedAt)
}

func (s *ConversationStore) HideUserChannelMembership(ctx context.Context, uid, channelID string, channelType int64, deletedToSeq uint64, updatedAt int64) error {
	if s == nil || s.node == nil {
		return metadb.ErrNotFound
	}
	return s.node.HideUserChannelMembership(ctx, uid, channelID, channelType, deletedToSeq, updatedAt)
}

func (s *ConversationStore) ActivateUserChannelMembership(ctx context.Context, uid, channelID string, channelType int64, activatedAt, updatedAt int64) error {
	if s == nil || s.node == nil {
		return metadb.ErrNotFound
	}
	return s.node.ActivateUserChannelMembership(ctx, uid, channelID, channelType, activatedAt, updatedAt)
}

func retryableConversationHeadError(err error) bool {
	return errors.Is(err, channelruntime.ErrNotReady) ||
		errors.Is(err, channelruntime.ErrNotLeader) ||
		errors.Is(err, channelruntime.ErrStaleMeta) ||
		errors.Is(err, channelruntime.ErrBackpressured) ||
		errors.Is(err, pkgcluster.ErrRouteNotReady) ||
		errors.Is(err, pkgcluster.ErrNoSlotLeader) ||
		errors.Is(err, pkgcluster.ErrNotLeader) ||
		errors.Is(err, pkgcluster.ErrNotStarted) ||
		errors.Is(err, pkgcluster.ErrStopping) ||
		errors.Is(err, pkgcluster.ErrBackpressured) ||
		errors.Is(err, clusternet.ErrNodeNotFound) ||
		errors.Is(err, clusternet.ErrServiceNotFound) ||
		errors.Is(err, transport.ErrStopped) ||
		errors.Is(err, transport.ErrTimeout) ||
		errors.Is(err, transport.ErrNodeNotFound) ||
		errors.Is(err, transport.ErrQueueFull) ||
		errors.Is(err, transport.ErrDialFailed) ||
		errors.Is(err, transport.ErrBusy) ||
		errors.Is(err, context.DeadlineExceeded)
}

func lastMessageFromChannel(msg channelruntime.Message) conversationusecase.LastMessage {
	return conversationusecase.LastMessage{
		MessageID: msg.MessageID, Version: msg.Version, UpdatedAtMS: msg.UpdatedAtMS, MessageSeq: msg.MessageSeq, FromUID: msg.FromUID,
		ClientMsgNo: msg.ClientMsgNo, ServerTimestampMS: msg.ServerTimestampMS,
		Payload: append([]byte(nil), msg.Payload...),
	}
}

func ownedLastMessageFromChannel(msg channelruntime.Message) conversationusecase.LastMessage {
	return conversationusecase.LastMessage{
		MessageID: msg.MessageID, Version: msg.Version, UpdatedAtMS: msg.UpdatedAtMS, MessageSeq: msg.MessageSeq, FromUID: msg.FromUID,
		ClientMsgNo: msg.ClientMsgNo, ServerTimestampMS: msg.ServerTimestampMS,
		Payload: msg.Payload,
	}
}
