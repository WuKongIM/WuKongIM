package conversation

import (
	"context"
	"errors"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

// ClearUnread marks a conversation as read through the latest known message and
// refreshes directory activation even when the badge is already current.
// An absent membership or deleted Channel is already read and needs no write.
func (a *App) ClearUnread(ctx context.Context, cmd ClearUnreadCommand) error {
	if a == nil {
		return ErrStoreRequired
	}
	if err := validateUnreadTarget(cmd.UID, cmd.ChannelID, cmd.ChannelType); err != nil {
		return err
	}
	if a.memberships == nil || a.hydrator == nil {
		return ErrStoreRequired
	}
	row, head, found, err := a.membershipMutationHead(ctx, cmd.UID, cmd.ChannelID, cmd.ChannelType)
	if err != nil || !found {
		return err
	}
	now := a.now().UnixNano()
	if head.ReadThroughSeq > row.ReadSeq {
		if err := a.memberships.AdvanceUserChannelMembershipReadSeq(ctx, cmd.UID, cmd.ChannelID, int64(cmd.ChannelType), head.ReadThroughSeq, now); err != nil {
			return err
		}
	}
	// Reuse existing cluster commands in order. If activation fails after the
	// badge commits, an unchanged-badge retry must still complete activation.
	return a.memberships.ActivateUserChannelMembership(ctx, cmd.UID, cmd.ChannelID, int64(cmd.ChannelType), now, now)
}

// SetUnread marks enough messages as read so at most cmd.Unread messages remain
// unread, and refreshes activation even when no read-position advance is needed.
// An absent membership or deleted Channel needs no write; this never creates membership.
func (a *App) SetUnread(ctx context.Context, cmd SetUnreadCommand) error {
	if a == nil {
		return ErrStoreRequired
	}
	if err := validateUnreadTarget(cmd.UID, cmd.ChannelID, cmd.ChannelType); err != nil {
		return err
	}
	if cmd.Unread < 0 {
		return errors.New("unread cannot be negative")
	}
	if a.memberships == nil || a.hydrator == nil {
		return ErrStoreRequired
	}
	row, head, found, err := a.membershipMutationHead(ctx, cmd.UID, cmd.ChannelID, cmd.ChannelType, uint64(cmd.Unread))
	if err != nil || !found {
		return err
	}
	visibilityFloor := maxMembershipFloor(joinVisibilityFloor(row.JoinSeq), row.DeletedToSeq, head.RetentionThroughSeq)
	target := visibilityFloor
	if uint64(cmd.Unread) < head.ReadThroughSeq {
		target = maxMembershipFloor(target, head.ReadThroughSeq-uint64(cmd.Unread))
	}
	if head.BoundaryComputed {
		target = maxMembershipFloor(visibilityFloor, head.UnreadBoundary)
	}
	now := a.now().UnixNano()
	if target > row.ReadSeq {
		if err := a.memberships.AdvanceUserChannelMembershipReadSeq(ctx, cmd.UID, cmd.ChannelID, int64(cmd.ChannelType), target, now); err != nil {
			return err
		}
	}
	return a.memberships.ActivateUserChannelMembership(ctx, cmd.UID, cmd.ChannelID, int64(cmd.ChannelType), now, now)
}

// DeleteConversation durably hides a conversation through the latest known message.
func (a *App) DeleteConversation(ctx context.Context, cmd DeleteConversationCommand) error {
	if a == nil {
		return ErrStoreRequired
	}
	if err := validateUnreadTarget(cmd.UID, cmd.ChannelID, cmd.ChannelType); err != nil {
		return err
	}
	if a.memberships == nil || a.hydrator == nil {
		return ErrStoreRequired
	}
	_, head, found, err := a.membershipMutationHead(ctx, cmd.UID, cmd.ChannelID, cmd.ChannelType)
	if err != nil {
		return err
	}
	if !found {
		return metadb.ErrNotFound
	}
	return a.memberships.HideUserChannelMembership(ctx, cmd.UID, cmd.ChannelID, int64(cmd.ChannelType), head.ReadThroughSeq, a.now().UnixNano())
}

// ActivateConversation records an explicit user navigation action. Message
// send, receive, delivery, and pull paths do not call this method.
func (a *App) ActivateConversation(ctx context.Context, cmd ActivateConversationCommand) error {
	if a == nil || a.memberships == nil {
		return ErrStoreRequired
	}
	if err := validateUnreadTarget(cmd.UID, cmd.ChannelID, cmd.ChannelType); err != nil {
		return err
	}
	now := a.now().UnixNano()
	return a.memberships.ActivateUserChannelMembership(ctx, cmd.UID, cmd.ChannelID, int64(cmd.ChannelType), now, now)
}

// membershipMutationHead distinguishes authoritative absence from failed reads.
// Callers decide whether a missing conversation is an idempotent success.
func (a *App) membershipMutationHead(ctx context.Context, uid, channelID string, channelType uint8, keepUnread ...uint64) (metadb.UserChannelMembership, HydrationResult, bool, error) {
	row, ok, err := a.memberships.GetUserChannelMembership(ctx, uid, channelID, int64(channelType))
	if err != nil {
		return metadb.UserChannelMembership{}, HydrationResult{}, false, err
	}
	if !ok || row.Tombstone {
		return metadb.UserChannelMembership{}, HydrationResult{}, false, nil
	}
	heads, err := a.hydrator.HydrateConversationHeads(ctx, uid, []metadb.UserChannelMembership{row}, keepUnread...)
	if err != nil {
		return metadb.UserChannelMembership{}, HydrationResult{}, false, err
	}
	if len(heads) != 1 {
		return metadb.UserChannelMembership{}, HydrationResult{}, false, errors.New("conversation: misaligned mutation hydration")
	}
	switch heads[0].Outcome {
	case HydrationOK, HydrationNoVisibleMessage:
		return row, heads[0], true, nil
	case HydrationDelete:
		return metadb.UserChannelMembership{}, HydrationResult{}, false, nil
	case HydrationRetryable:
		return metadb.UserChannelMembership{}, HydrationResult{}, false, ErrRouteNotReady
	default:
		return metadb.UserChannelMembership{}, HydrationResult{}, false, errors.New("conversation: invalid mutation hydration outcome")
	}
}

func validateUnreadTarget(uid, channelID string, channelType uint8) error {
	if uid == "" {
		return errors.New("uid cannot be empty")
	}
	if channelID == "" || channelType == 0 {
		return errors.New("channel_id or channel_type cannot be empty")
	}
	if channelType == channelTypeThread {
		return errors.New("thread channels do not support conversation state")
	}
	return nil
}
