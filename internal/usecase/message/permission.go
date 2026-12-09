package message

import (
	"context"
	"errors"

	channelmembers "github.com/WuKongIM/WuKongIM/internal/contracts/channelmembers"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
)

// GatewaySendOrderKey identifies the source Channel within one WK connection.
// Person targets reduce to their peer UID. Authorization still runs in Send.
func (a *App) GatewaySendOrderKey(fromUID, id string, kind uint8) ChannelID {
	source, _ := a.commandChannels.FromCommandChannel(id)
	if source == "" || kind == 0 {
		return ChannelID{}
	}
	if kind == channelTypePerson {
		peer, err := runtimechannelid.PersonChannelPeer(fromUID, source)
		if err != nil {
			return ChannelID{}
		}
		source = peer
	} else if kind == channelTypeThread {
		canonical, _, err := runtimechannelid.NormalizeThreadChannelForUser(fromUID, source)
		if err != nil {
			return ChannelID{}
		}
		source = canonical
	}
	return ChannelID{ID: source, Type: kind}
}

// resolveThreadSendPermissionTarget validates a thread target, checks for
// disallowed CMD or nesting suffixes, canonicalizes or normalizes its DM parent,
// and returns the canonical thread ChannelID along with a parent SendCommand.
func (a *App) resolveThreadSendPermissionTarget(cmd SendCommand) (string, SendCommand, error) {
	if cmd.SyncOnce || cmd.RequestScoped || (len(cmd.MessageScopedUIDs) > 0 && cmd.ChannelID == "") {
		return "", SendCommand{}, ErrInvalidCommand
	}
	var channels runtimechannelid.CommandCodec
	if a != nil {
		channels = a.commandChannels
	}
	sourceID, alreadyCommandChannel := channels.FromCommandChannel(cmd.ChannelID)
	if alreadyCommandChannel || sourceID == "" {
		return "", SendCommand{}, ErrInvalidCommand
	}
	isSystem := a.isThreadSystemSender(cmd)
	var (
		canonicalThreadID string
		parsed            runtimechannelid.ThreadChannel
		err               error
	)
	if isSystem && !cmd.NormalizePersonChannel {
		canonicalThreadID, parsed, err = runtimechannelid.CanonicalizeThreadChannel(sourceID)
	} else {
		canonicalThreadID, parsed, err = runtimechannelid.NormalizeThreadChannelForUser(cmd.FromUID, sourceID)
	}
	if err != nil {
		return "", SendCommand{}, err
	}
	if channels.IsCommandChannel(parsed.ParentChannelID) {
		return "", SendCommand{}, ErrInvalidCommand
	}
	parent := cmd
	parent.ChannelID = parsed.ParentChannelID
	parent.ChannelType = parsed.ParentChannelType
	parent.NormalizePersonChannel = false
	return canonicalThreadID, parent, nil
}

func (a *App) checkSendPermission(ctx context.Context, cmd SendCommand) (SendCommand, Reason, error) {
	if a != nil && a.permissionBatch != nil {
		out := a.checkSendPermissionsBatch(ctx, []SendBatchItem{{Command: cmd, Context: ctx}}, []sendBatchPermissionGroup{{representative: 0}}, []int{0})[0]
		cmd.ChannelID = out.channelID
		return cmd, out.reason, out.err
	}
	if cmd.ChannelType == channelTypeThread {
		canonicalThreadID, parentCmd, err := a.resolveThreadSendPermissionTarget(cmd)
		if err != nil {
			return cmd, 0, err
		}
		routing, hasRouting, routingReason, routingErr := validateAgentRoutingScope(cmd, false, true, parentCmd.ChannelType)
		if routingErr != nil || routingReason != ReasonSuccess {
			return cmd, routingReason, routingErr
		}
		if a != nil && a.permissions != nil {
			if reason, err := a.checkSenderSendPermission(ctx, cmd.FromUID); reason != ReasonSuccess || err != nil {
				return cmd, reason, err
			}
		}
		cmd.ChannelID = canonicalThreadID
		if a == nil || a.permissions == nil {
			return cmd, ReasonSuccess, nil
		}
		if (a.systemUIDs != nil && a.systemUIDs.IsSystemUID(cmd.FromUID)) || (a.systemDeviceID != "" && cmd.DeviceID == a.systemDeviceID) {
			reason, err := a.checkTerminalChannelPermission(ctx, parentCmd)
			return cmd, reason, err
		}
		var (
			reason  Reason
			permErr error
		)
		switch parentCmd.ChannelType {
		case channelTypePerson:
			if reason, permErr = a.checkTerminalChannelPermission(ctx, parentCmd); permErr == nil && reason == ReasonSuccess {
				reason, permErr = a.checkPersonSendPermission(ctx, parentCmd)
			}
		case channelTypeGroup:
			reason, permErr = a.checkGroupSendPermission(ctx, parentCmd)
		case channelTypeAgentGroup:
			reason, permErr = a.checkAgentGroupSendPermission(ctx, parentCmd, hasRouting, routing)
		default:
			return cmd, ReasonInvalidRequest, ErrInvalidCommand
		}
		return cmd, reason, permErr
	}
	if cmd.RequestScoped || (len(cmd.MessageScopedUIDs) > 0 && cmd.ChannelID == "") {
		if _, _, routingReason, routingErr := validateAgentRoutingScope(cmd, false, false, 0); routingErr != nil || routingReason != ReasonSuccess {
			return cmd, routingReason, routingErr
		}
		if a != nil && a.permissions != nil {
			if reason, err := a.checkSenderSendPermission(ctx, cmd.FromUID); reason != ReasonSuccess || err != nil {
				return cmd, reason, err
			}
		}
		return cmd, ReasonSuccess, nil
	}

	var channels runtimechannelid.CommandCodec
	if a != nil {
		channels = a.commandChannels
	}
	sourceChannelID, alreadyCommandChannel := channels.FromCommandChannel(cmd.ChannelID)
	routing, hasRouting, routingReason, routingErr := validateAgentRoutingScope(cmd, alreadyCommandChannel, false, 0)
	if routingErr != nil || routingReason != ReasonSuccess {
		return cmd, routingReason, routingErr
	}
	if a != nil && a.permissions != nil {
		if reason, err := a.checkSenderSendPermission(ctx, cmd.FromUID); reason != ReasonSuccess || err != nil {
			return cmd, reason, err
		}
	}
	cmd.ChannelID = sourceChannelID
	if cmd.ChannelType == channelTypePerson && cmd.NormalizePersonChannel {
		channelID, err := runtimechannelid.NormalizePersonChannel(cmd.FromUID, cmd.ChannelID)
		if err != nil {
			return cmd, 0, err
		}
		cmd.ChannelID = channelID
	}
	reapplyCommandChannel := func(next SendCommand) SendCommand {
		if alreadyCommandChannel {
			next.ChannelID = channels.ToCommandChannel(next.ChannelID)
		}
		return next
	}

	if a == nil || a.permissions == nil {
		return reapplyCommandChannel(cmd), ReasonSuccess, nil
	}
	if a.systemUIDs != nil && a.systemUIDs.IsSystemUID(cmd.FromUID) {
		reason, err := a.checkTerminalChannelPermission(ctx, cmd)
		return reapplyCommandChannel(cmd), reason, err
	}

	if a.systemDeviceID != "" && cmd.DeviceID == a.systemDeviceID {
		reason, err := a.checkTerminalChannelPermission(ctx, cmd)
		return reapplyCommandChannel(cmd), reason, err
	}

	var (
		reason Reason
		err    error
	)
	switch cmd.ChannelType {
	case channelTypePerson:
		if reason, err = a.checkTerminalChannelPermission(ctx, cmd); err != nil || reason != ReasonSuccess {
			break
		}
		reason, err = a.checkPersonSendPermission(ctx, cmd)
	case channelTypeGroup:
		reason, err = a.checkGroupSendPermission(ctx, cmd)
	case channelTypeAgentGroup:
		reason, err = a.checkAgentGroupSendPermission(ctx, cmd, hasRouting, routing)
	case channelTypeInfo, channelTypeCustomerService:
		reason, err = a.checkTerminalChannelPermission(ctx, cmd)
	case channelTypeAgent:
		if reason, err = a.checkTerminalChannelPermission(ctx, cmd); err == nil && reason == ReasonSuccess {
			reason, err = a.checkAgentSendPermission(cmd)
		}
	case channelTypeVisitors:
		if reason, err = a.checkTerminalChannelPermission(ctx, cmd); err == nil && reason == ReasonSuccess {
			reason, err = a.checkVisitorsSendPermission(ctx, cmd)
		}
	default:
		reason, err = a.checkTerminalChannelPermission(ctx, cmd)
	}
	if err != nil || reason != ReasonSuccess {
		return cmd, reason, err
	}
	return reapplyCommandChannel(cmd), ReasonSuccess, nil
}

// checkTerminalChannelPermission keeps trusted permission bypasses from
// bypassing the source channel's irreversible disband state.
func (a *App) checkTerminalChannelPermission(ctx context.Context, cmd SendCommand) (Reason, error) {
	channel, err := a.permissionAuthority.GetChannelForPermission(ctx, cmd.ChannelID, int64(cmd.ChannelType))
	if errors.Is(err, metadb.ErrNotFound) {
		return ReasonSuccess, nil
	}
	if err != nil {
		return ReasonSystemError, err
	}
	if channel.Disband != 0 {
		return ReasonDisband, nil
	}
	if channel.SendBan != 0 {
		a.observeSendBan("channel", 1)
		return ReasonSendBan, nil
	}
	return ReasonSuccess, nil
}

func (a *App) checkSenderSendPermission(ctx context.Context, fromUID string) (Reason, error) {
	store, ok := a.permissionAuthority.(interface {
		GetUserSendPolicy(context.Context, string) (metadb.SendBanResult, error)
	})
	if !ok {
		return ReasonSystemError, ErrRouteNotReady
	}
	policy, err := store.GetUserSendPolicy(ctx, fromUID)
	if err != nil {
		return ReasonSystemError, err
	}
	if policy.SendBan != 0 {
		a.observeSendBan("user", 1)
		return ReasonSendBan, nil
	}
	return ReasonSuccess, nil
}

func (a *App) checkGroupSendPermission(ctx context.Context, cmd SendCommand) (Reason, error) {
	ch, err := a.permissionAuthority.GetChannelForPermission(ctx, cmd.ChannelID, int64(cmd.ChannelType))
	if errors.Is(err, metadb.ErrNotFound) {
		return ReasonChannelNotExist, nil
	}
	if err != nil {
		return ReasonSystemError, err
	}
	if ch.Disband != 0 {
		return ReasonDisband, nil
	}
	if ch.SendBan != 0 {
		a.observeSendBan("channel", 1)
		return ReasonSendBan, nil
	}
	if ch.Ban != 0 {
		return ReasonBan, nil
	}
	return a.checkCommonMemberPermission(ctx, channelmembers.ChannelKey{ChannelID: cmd.ChannelID, ChannelType: cmd.ChannelType}, cmd.FromUID)
}

func (a *App) checkCommonMemberPermission(ctx context.Context, key channelmembers.ChannelKey, fromUID string) (Reason, error) {
	channelType := int64(key.ChannelType)
	denied, err := a.permissions.ContainsChannelSubscriber(ctx, channelmembers.DenylistChannelID(key), channelType, fromUID)
	if err != nil {
		return ReasonSystemError, err
	}
	if denied {
		return ReasonInBlacklist, nil
	}

	subscriber, err := a.permissions.ContainsChannelSubscriber(ctx, key.ChannelID, channelType, fromUID)
	if err != nil {
		return ReasonSystemError, err
	}
	if !subscriber {
		return ReasonSubscriberNotExist, nil
	}

	allowID := channelmembers.AllowlistChannelID(key)
	hasAllowlist, err := a.permissions.HasChannelSubscribers(ctx, allowID, channelType)
	if err != nil {
		return ReasonSystemError, err
	}
	if !hasAllowlist {
		return ReasonSuccess, nil
	}
	allowed, err := a.permissions.ContainsChannelSubscriber(ctx, allowID, channelType, fromUID)
	if err != nil {
		return ReasonSystemError, err
	}
	if !allowed {
		return ReasonNotInWhitelist, nil
	}
	return ReasonSuccess, nil
}

func (a *App) checkAgentSendPermission(cmd SendCommand) (Reason, error) {
	uid, agentUID, err := runtimechannelid.DecodeAgentChannel(cmd.ChannelID)
	if err != nil {
		return 0, err
	}
	if cmd.FromUID == uid || cmd.FromUID == agentUID {
		return ReasonSuccess, nil
	}
	return ReasonNotAllowSend, nil
}

func (a *App) checkVisitorsSendPermission(ctx context.Context, cmd SendCommand) (Reason, error) {
	if cmd.FromUID == cmd.ChannelID {
		return ReasonSuccess, nil
	}
	key := channelmembers.ChannelKey{ChannelID: cmd.ChannelID, ChannelType: channelTypeCustomerService}
	return a.checkCommonMemberPermission(ctx, key, cmd.FromUID)
}

func (a *App) checkPersonSendPermission(ctx context.Context, cmd SendCommand) (Reason, error) {
	left, right, err := runtimechannelid.DecodePersonChannel(cmd.ChannelID)
	if err != nil {
		return 0, err
	}
	receiver := right
	if cmd.FromUID == right {
		receiver = left
	}
	if a.systemUIDs != nil && a.systemUIDs.IsSystemUID(receiver) {
		return ReasonSuccess, nil
	}
	key := channelmembers.ChannelKey{ChannelID: receiver, ChannelType: channelTypePerson}
	denied, err := a.permissions.ContainsChannelSubscriber(ctx, channelmembers.DenylistChannelID(key), int64(channelTypePerson), cmd.FromUID)
	if err != nil {
		return ReasonSystemError, err
	}
	if denied {
		return ReasonInBlacklist, nil
	}
	if !a.personWhitelistEnabled {
		return ReasonSuccess, nil
	}
	allowed, err := a.permissions.ContainsChannelSubscriber(ctx, channelmembers.AllowlistChannelID(key), int64(channelTypePerson), cmd.FromUID)
	if err != nil {
		return ReasonSystemError, err
	}
	if allowed {
		return ReasonSuccess, nil
	}

	ch, err := a.permissions.GetChannelForPermission(ctx, receiver, int64(channelTypePerson))
	if errors.Is(err, metadb.ErrNotFound) {
		return ReasonNotInWhitelist, nil
	}
	if err != nil {
		return ReasonSystemError, err
	}
	if ch.AllowStranger != 0 {
		return ReasonSuccess, nil
	}
	return ReasonNotInWhitelist, nil
}
