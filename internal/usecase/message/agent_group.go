package message

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	channelmembers "github.com/WuKongIM/WuKongIM/internal/contracts/channelmembers"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
)

// AgentGroupReader reads authoritative AgentGroup (12) policy and orthogonal member attributes.
type AgentGroupReader interface {
	GetAgentGroupStateAuthoritative(ctx context.Context, channelID string, channelType int64) (metadb.AgentGroupState, error)
	GetAgentGroupMemberAuthoritative(ctx context.Context, channelID string, channelType int64, uid string) (metadb.AgentGroupMember, bool, error)
}

// agentGroupMemberReader narrows single-member lookup so batch permissionFacts can satisfy it directly.
type agentGroupMemberReader interface {
	GetAgentGroupMemberAuthoritative(ctx context.Context, channelID string, channelType int64, uid string) (metadb.AgentGroupMember, bool, error)
}

// StreamFinishOfflineMessage describes one confirmed-offline AgentGroup stream.finish wakeup.
type StreamFinishOfflineMessage struct {
	// Base is the committed stream base message.
	Base SyncedMessage
	// FinishEventID is the idempotency key of the stream.finish event.
	FinishEventID string
	// FinishPayload is the complete merged finish payload (with snapshot and final wake targets).
	FinishPayload []byte
	// OfflineUIDs lists Presence-confirmed offline newly-woken member UIDs.
	OfflineUIDs []string
}

// StreamFinishOfflineDispatcher delivers confirmed-offline AgentGroup stream.finish wakeups (e.g. msg.offline webhook).
type StreamFinishOfflineDispatcher interface {
	DispatchStreamFinishOffline(ctx context.Context, msg StreamFinishOfflineMessage)
}

// EventNotificationRouteSender extends EventNotificationSender by reporting which requested
// target UIDs had zero active Presence routes (empty route set with nil Presence error).
// Business offline classification, deduplication, and webhook dispatch remain in usecase/message.
type EventNotificationRouteSender interface {
	SendMessageEventWithUnrouted(ctx context.Context, uids []string, notification MessageEventNotification) (unroutedUIDs []string, err error)
}

func (a *App) resolveAgentGroupMemberReader() agentGroupMemberReader {
	if a == nil {
		return nil
	}
	if a.agentGroupMemberReader != nil {
		return a.agentGroupMemberReader
	}
	if a.agentGroupReader != nil {
		return a.agentGroupReader
	}
	return nil
}

// resolveChannelReadMembership reads UID-owned membership and falls back to authoritative
// AgentGroup (12) member attributes when an active agent lacks a UID projection or carries
// an older human Tombstone after removal and re-addition as an agent.
func (a *App) resolveChannelReadMembership(ctx context.Context, uid string, target ChannelID) (metadb.UserChannelMembership, bool, error) {
	membership, found, err := a.memberships.GetUserChannelMembership(ctx, uid, target.ID, int64(target.Type))
	if err != nil {
		return metadb.UserChannelMembership{}, false, err
	}
	return a.fallbackAgentGroupReadMembership(ctx, uid, target, membership, found)
}

func (a *App) fallbackAgentGroupReadMembership(ctx context.Context, uid string, target ChannelID, membership metadb.UserChannelMembership, found bool) (metadb.UserChannelMembership, bool, error) {
	if target.Type != channelTypeAgentGroup || (found && !membership.Tombstone) {
		return membership, found, nil
	}
	reader := a.resolveAgentGroupMemberReader()
	if reader == nil {
		return membership, found, nil
	}
	member, memberFound, err := reader.GetAgentGroupMemberAuthoritative(ctx, target.ID, metadb.ChannelTypeAgentGroup, uid)
	if err != nil {
		return metadb.UserChannelMembership{}, false, err
	}
	if !memberFound || member.ActorKind != metadb.AgentActorKindAgent {
		return membership, found, nil
	}
	return metadb.UserChannelMembership{
		UID:           uid,
		ChannelID:     target.ID,
		ChannelType:   metadb.ChannelTypeAgentGroup,
		JoinSeq:       0,
		DeletedToSeq:  0,
		SourceVersion: member.AttrVersion,
		Tombstone:     false,
		UpdatedAt:     member.UpdatedAt,
	}, true, nil
}

func decodeSendAgentRouting(meta []byte) (publication.AgentRouting, bool, error) {
	return publication.DecodeAgentRouting(meta)
}

func validateAgentRoutingScope(cmd SendCommand, alreadyCommandChannel bool, isThread bool, parentType uint8) (publication.AgentRouting, bool, Reason, error) {
	routing, hasRouting, err := decodeSendAgentRouting(cmd.PublicationMetadata)
	if err != nil {
		return publication.AgentRouting{}, true, ReasonInvalidRequest, ErrInvalidCommand
	}
	if !hasRouting {
		return publication.AgentRouting{}, false, ReasonSuccess, nil
	}
	if cmd.SyncOnce || cmd.RequestScoped || (len(cmd.MessageScopedUIDs) > 0 && cmd.ChannelID == "") || alreadyCommandChannel {
		return publication.AgentRouting{}, true, ReasonInvalidRequest, ErrInvalidCommand
	}
	if isThread {
		if parentType != channelTypeAgentGroup {
			return publication.AgentRouting{}, true, ReasonInvalidRequest, ErrInvalidCommand
		}
		return routing, true, ReasonSuccess, nil
	}
	if cmd.ChannelType != channelTypeAgentGroup {
		return publication.AgentRouting{}, true, ReasonInvalidRequest, ErrInvalidCommand
	}
	return routing, true, ReasonSuccess, nil
}

func (a *App) checkAgentGroupSendPermission(ctx context.Context, cmd SendCommand, hasRouting bool, routing publication.AgentRouting) (Reason, error) {
	ch, err := a.permissionAuthority.GetChannelForPermission(ctx, cmd.ChannelID, metadb.ChannelTypeAgentGroup)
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
	reason, err := a.checkCommonMemberPermission(ctx, channelmembers.ChannelKey{
		ChannelID:   cmd.ChannelID,
		ChannelType: channelTypeAgentGroup,
	}, cmd.FromUID)
	if err != nil || reason != ReasonSuccess {
		return reason, err
	}
	reader := a.resolveAgentGroupMemberReader()
	if reader == nil {
		return ReasonSystemError, ErrRouteNotReady
	}
	member, found, err := reader.GetAgentGroupMemberAuthoritative(ctx, cmd.ChannelID, metadb.ChannelTypeAgentGroup, cmd.FromUID)
	if err != nil {
		return ReasonSystemError, err
	}
	if !found {
		return ReasonSubscriberNotExist, nil
	}
	if member.ReadOnly {
		return ReasonNotAllowSend, nil
	}
	if hasRouting && routing.WakeAll && cmd.EntryTrust == EntryTrustClient && member.ActorKind == metadb.AgentActorKindAgent {
		return ReasonNotAllowSend, nil
	}
	return ReasonSuccess, nil
}

func agentGroupScopeForChannel(channelID string, channelType int64) (parentID string, isThread bool, ok bool, err error) {
	switch channelType {
	case metadb.ChannelTypeAgentGroup:
		return channelID, false, true, nil
	case int64(channelTypeThread):
		parsed, decErr := runtimechannelid.DecodeThreadChannel(channelID)
		if decErr != nil {
			return "", true, false, decErr
		}
		if parsed.ParentChannelType == channelTypeAgentGroup {
			return parsed.ParentChannelID, true, true, nil
		}
		return "", true, false, nil
	default:
		return "", false, false, nil
	}
}

func normalizeAgentWakeUIDs(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, item := range raw {
		uid := strings.TrimSpace(item)
		if uid == "" {
			return nil, ErrInvalidCommand
		}
		if _, dup := seen[uid]; dup {
			continue
		}
		seen[uid] = struct{}{}
		out = append(out, uid)
	}
	if len(out) > publication.MaxAgentRoutingWakeUIDs {
		return nil, ErrInvalidCommand
	}
	return out, nil
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func hasAbortedStreamLane(states []MessageEventState) bool {
	for _, state := range states {
		if state.EventKey == EventKeyFinish {
			continue
		}
		if state.Status == EventStatusError || state.Status == EventStatusCancelled {
			return true
		}
	}
	return false
}

func (a *App) prepareAgentGroupStreamFinish(
	ctx context.Context,
	parentID string,
	base SyncedMessage,
	event MessageEventAppend,
	existingStates []MessageEventState,
) (MessageEventAppend, bool, error) {
	effectiveFromUID := firstNonEmptyString(event.FromUID, base.FromUID)
	isSystem := (a.systemUIDs != nil && a.systemUIDs.IsSystemUID(effectiveFromUID))
	if event.WakeAll && event.EntryTrust == EntryTrustClient && !isSystem {
		reader := a.resolveAgentGroupMemberReader()
		if reader == nil {
			return MessageEventAppend{}, false, ErrRouteNotReady
		}
		member, found, err := reader.GetAgentGroupMemberAuthoritative(ctx, parentID, metadb.ChannelTypeAgentGroup, effectiveFromUID)
		if err != nil {
			return MessageEventAppend{}, false, err
		}
		if !found || member.ActorKind == metadb.AgentActorKindAgent {
			return MessageEventAppend{}, false, ErrMessageEventNotAllowed
		}
	}

	var baseRouting publication.AgentRouting
	if len(base.PublicationMetadata) > 0 {
		decoded, ok, err := publication.DecodeAgentRouting(base.PublicationMetadata)
		if err != nil {
			return MessageEventAppend{}, false, ErrInvalidCommand
		}
		if ok {
			baseRouting = decoded
		}
	}

	aborted := hasAbortedStreamLane(existingStates)
	var mergedWakeUIDs []string
	var effectiveWakeAll bool
	if aborted {
		mergedWakeUIDs = append([]string(nil), event.WakeUIDs...)
		effectiveWakeAll = event.WakeAll
	} else {
		seen := make(map[string]struct{}, len(baseRouting.WakeUIDs)+len(event.WakeUIDs))
		for _, uid := range baseRouting.WakeUIDs {
			if _, ok := seen[uid]; !ok {
				seen[uid] = struct{}{}
				mergedWakeUIDs = append(mergedWakeUIDs, uid)
			}
		}
		for _, uid := range event.WakeUIDs {
			if _, ok := seen[uid]; !ok {
				seen[uid] = struct{}{}
				mergedWakeUIDs = append(mergedWakeUIDs, uid)
			}
		}
		effectiveWakeAll = baseRouting.WakeAll || event.WakeAll
	}
	if len(mergedWakeUIDs) > publication.MaxAgentRoutingWakeUIDs {
		return MessageEventAppend{}, false, ErrInvalidCommand
	}
	if _, err := publication.EncodeAgentRouting(publication.AgentRouting{
		WakeUIDs:       mergedWakeUIDs,
		WakeAll:        effectiveWakeAll,
		TraceID:        baseRouting.TraceID,
		CausationMsgID: baseRouting.CausationMsgID,
		HopDepth:       baseRouting.HopDepth,
	}); err != nil {
		return MessageEventAppend{}, false, ErrInvalidCommand
	}

	updatedPayload, err := embedFinishWakeRouting(event.Payload, mergedWakeUIDs, effectiveWakeAll)
	if err != nil {
		return MessageEventAppend{}, false, ErrInvalidCommand
	}
	event.Payload = updatedPayload
	return event, aborted, nil
}

func embedFinishWakeRouting(payload []byte, wakeUIDs []string, wakeAll bool) ([]byte, error) {
	body := map[string]json.RawMessage{}
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &body); err != nil {
			return nil, err
		}
	}
	if len(wakeUIDs) > 0 {
		raw, err := json.Marshal(wakeUIDs)
		if err != nil {
			return nil, err
		}
		body["wake_uids"] = raw
	} else {
		delete(body, "wake_uids")
	}
	if wakeAll {
		body["wake_all"] = json.RawMessage("true")
	} else {
		delete(body, "wake_all")
	}
	if len(body) == 0 && len(payload) == 0 {
		return nil, nil
	}
	return json.Marshal(body)
}

func extractFinishWakeRouting(snapshotPayload []byte) ([]string, bool) {
	if len(snapshotPayload) == 0 {
		return nil, false
	}
	var parsed struct {
		WakeUIDs []string `json:"wake_uids"`
		WakeAll  bool     `json:"wake_all"`
	}
	if err := json.Unmarshal(snapshotPayload, &parsed); err != nil {
		return nil, false
	}
	if len(parsed.WakeUIDs) == 0 && !parsed.WakeAll {
		return nil, false
	}
	uids, err := normalizeAgentWakeUIDs(parsed.WakeUIDs)
	if err != nil {
		return nil, parsed.WakeAll
	}
	return uids, parsed.WakeAll
}

func (a *App) observeStreamFinishWakeup(outcome string, count int) {
	if a != nil && a.streamFinishObserver != nil && count > 0 {
		a.streamFinishObserver(outcome, count)
	}
}

func (a *App) notifyAgentGroupStreamEvent(
	ctx context.Context,
	base SyncedMessage,
	event MessageEventAppend,
	result MessageEventAppendResult,
	notification MessageEventNotification,
	parentID string,
	isThread bool,
	aborted bool,
) error {
	if a.agentGroupReader == nil {
		return ErrRouteNotReady
	}
	// Stage 3 stream.finish strict single-wakeup gate: only the exact winning mutation wakes downstream agents.
	if event.EventType == EventTypeStreamFinish {
		if !result.Mutated || result.State.LastEventID != event.EventID {
			return nil
		}
	}

	state, err := a.agentGroupReader.GetAgentGroupStateAuthoritative(ctx, parentID, metadb.ChannelTypeAgentGroup)
	if err != nil {
		return err
	}
	if !state.ChannelExists || len(state.Members) == 0 {
		return nil
	}

	effectiveFromUID := firstNonEmptyString(base.FromUID, event.FromUID)
	isSystem := a.systemUIDs != nil && a.systemUIDs.IsSystemUID(effectiveFromUID)
	senderIsAgent := false
	if !isSystem {
		for _, m := range state.Members {
			if m.UID == effectiveFromUID {
				senderIsAgent = m.ActorKind == metadb.AgentActorKindAgent
				break
			}
		}
	}

	liveObservers := make([]string, 0, len(state.Members))
	liveSet := make(map[string]struct{}, len(state.Members))
	for _, m := range state.Members {
		if senderIsAgent && m.UID == effectiveFromUID {
			continue
		}
		if m.WakeMode != metadb.AgentWakeModeAlways {
			continue
		}
		if isThread && m.ActorKind == metadb.AgentActorKindAgent && !m.ReadOnly {
			continue
		}
		liveObservers = append(liveObservers, m.UID)
		liveSet[m.UID] = struct{}{}
	}

	// Stage 1/2: stream.open / delta / snapshot / close / error / cancel only notify live observers.
	if event.EventType != EventTypeStreamFinish {
		return a.sendStreamEventChunked(ctx, liveObservers, notification)
	}

	// Stage 3: stream.finish uses the complete merged snapshot payload from result.State.SnapshotPayload.
	finishPayload := cloneBytes(result.State.SnapshotPayload)
	if len(finishPayload) == 0 {
		finishPayload = cloneBytes(event.Payload)
	}
	wakeUIDs, wakeAll := extractFinishWakeRouting(finishPayload)
	var baseRouting publication.AgentRouting
	if len(base.PublicationMetadata) > 0 {
		if decoded, ok, decErr := publication.DecodeAgentRouting(base.PublicationMetadata); decErr == nil && ok {
			baseRouting = decoded
		}
	}
	notification.Payload = finishPayload
	if len(wakeUIDs) > 0 || wakeAll || baseRouting.TraceID != "" || baseRouting.CausationMsgID != 0 || baseRouting.HopDepth != 0 {
		routingOut := &MessageEventAgentRouting{
			WakeUIDs: append([]string(nil), wakeUIDs...),
			WakeAll:  wakeAll,
			TraceID:  baseRouting.TraceID,
			HopDepth: baseRouting.HopDepth,
		}
		if baseRouting.CausationMsgID != 0 {
			routingOut.CausationMsgID = strconv.FormatUint(baseRouting.CausationMsgID, 10)
		}
		notification.AgentRouting = routingOut
	}

	// Step 1: Notify live observers.
	if err := a.sendStreamEventChunked(ctx, liveObservers, notification); err != nil {
		return err
	}

	// Step 2: Determine newly woken members (silent filter for non-members & self-agent exclusion).
	wakeSet := make(map[string]struct{}, len(wakeUIDs))
	for _, uid := range wakeUIDs {
		wakeSet[uid] = struct{}{}
	}
	newlyWoken := make([]string, 0, len(wakeUIDs))
	for _, m := range state.Members {
		if senderIsAgent && m.UID == effectiveFromUID {
			continue
		}
		if _, alreadyLive := liveSet[m.UID]; alreadyLive {
			continue
		}
		if wakeAll {
			newlyWoken = append(newlyWoken, m.UID)
			continue
		}
		if _, targeted := wakeSet[m.UID]; targeted {
			newlyWoken = append(newlyWoken, m.UID)
		}
	}
	if len(newlyWoken) == 0 {
		if aborted && (len(baseRouting.WakeUIDs) > 0 || baseRouting.WakeAll) {
			a.observeStreamFinishWakeup("skipped_error_cancel", 1)
		}
		return nil
	}

	var confirmedOffline []string
	seenOffline := make(map[string]struct{}, len(newlyWoken))
	routeSender, supportsUnrouted := a.eventNotifications.(EventNotificationRouteSender)
	for start := 0; start < len(newlyWoken); start += 128 {
		end := min(start+128, len(newlyWoken))
		chunk := newlyWoken[start:end]
		if supportsUnrouted {
			unroutedChunk, sendErr := routeSender.SendMessageEventWithUnrouted(ctx, chunk, notification)
			if sendErr != nil {
				return sendErr
			}
			unroutedSet := make(map[string]struct{}, len(unroutedChunk))
			for _, uid := range unroutedChunk {
				unroutedSet[uid] = struct{}{}
			}
			onlineCount := 0
			for _, uid := range chunk {
				if _, unrouted := unroutedSet[uid]; !unrouted {
					onlineCount++
					continue
				}
				// Human self-sent messages must not trigger msg.offline back to the sender.
				if uid == effectiveFromUID {
					continue
				}
				if _, dup := seenOffline[uid]; dup {
					continue
				}
				seenOffline[uid] = struct{}{}
				confirmedOffline = append(confirmedOffline, uid)
			}
			a.observeStreamFinishWakeup("online", onlineCount)
		} else {
			if sendErr := a.eventNotifications.SendMessageEvent(ctx, chunk, notification); sendErr != nil {
				return sendErr
			}
			a.observeStreamFinishWakeup("online", len(chunk))
		}
	}

	if len(confirmedOffline) > 0 {
		a.observeStreamFinishWakeup("offline", len(confirmedOffline))
		if a.streamFinishOffline != nil {
			a.streamFinishOffline.DispatchStreamFinishOffline(ctx, StreamFinishOfflineMessage{
				Base:          base,
				FinishEventID: event.EventID,
				FinishPayload: cloneBytes(finishPayload),
				OfflineUIDs:   confirmedOffline,
			})
		}
	}
	return nil
}

func (a *App) sendStreamEventChunked(ctx context.Context, uids []string, notification MessageEventNotification) error {
	for start := 0; start < len(uids); start += 128 {
		end := min(start+128, len(uids))
		if err := a.eventNotifications.SendMessageEvent(ctx, uids[start:end], notification); err != nil {
			return err
		}
	}
	return nil
}
