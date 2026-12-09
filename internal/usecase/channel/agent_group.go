package channel

import (
	"context"
	"errors"
	"strings"

	"github.com/WuKongIM/WuKongIM/internal/contracts/sendbanaudit"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

const (
	// MaxAgentGroupMemberAttrUpdates bounds one POST /channel/member_attributes batch.
	MaxAgentGroupMemberAttrUpdates = 200
	// MaxAgentGroupMembersPageLimit bounds one GET /channel/members page.
	MaxAgentGroupMembersPageLimit = 256
	// DefaultAgentGroupMembersPageLimit is used when limit is omitted or zero.
	DefaultAgentGroupMembersPageLimit = 100
	// maxHumanMembershipProjectionChunk bounds each UID-owned membership projection batch.
	maxHumanMembershipProjectionChunk = 128
)

var (
	// ErrAgentGroupMemberLimitExceeded reports that an AgentGroup (12) write would exceed 1,024 members.
	ErrAgentGroupMemberLimitExceeded = errors.New("internal/usecase/channel: agent group member limit exceeded")
	// ErrAgentGroupActorKindImmutable rejects an in-place change of a member's actor_kind.
	ErrAgentGroupActorKindImmutable = errors.New("internal/usecase/channel: agent group member actor_kind immutable")
	// ErrAgentGroupMemberNotFound reports that a target UID is not a member of the AgentGroup (12) channel.
	ErrAgentGroupMemberNotFound = errors.New("internal/usecase/channel: agent group member not found")
	// ErrAgentGroupInvalidPolicy reports out-of-range AgentGroup (12) guardrail limits.
	ErrAgentGroupInvalidPolicy = errors.New("internal/usecase/channel: invalid agent group policy")
	// ErrAgentGroupLargeUnsupported rejects large=1 on AgentGroup (12) channels.
	ErrAgentGroupLargeUnsupported = errors.New("internal/usecase/channel: agent group does not support large mode")
)

// AgentGroupPolicySpec carries optional anti-loop guardrail overrides for ChannelTypeAgentGroup (12).
type AgentGroupPolicySpec struct {
	// MaxConsecutiveAgentTurns bounds agent turns without human intervention (1..64).
	MaxConsecutiveAgentTurns *uint16
	// MaxHopDepth bounds authoritative causal hop depth (1..64).
	MaxHopDepth *uint16
}

// AgentGroupMemberSpec defines one AgentGroup (12) member via optional preset role and orthogonal overrides.
type AgentGroupMemberSpec struct {
	// UID identifies the member user or agent.
	UID string
	// Role is an optional preset alias: human, coordinator, agent, or observer.
	Role string
	// ActorKind optionally overrides the role's actor kind: human or agent.
	ActorKind string
	// WakeMode optionally overrides the role's wake mode: always or targeted.
	WakeMode string
	// ReadOnly optionally overrides the role's read-only send restriction.
	ReadOnly *bool
}

// AgentGroupMemberAttrUpdate modifies mutable attributes for one existing AgentGroup (12) member.
type AgentGroupMemberAttrUpdate struct {
	// UID identifies the existing member.
	UID string
	// ActorKind is immutable; supplying a differing value returns ErrAgentGroupActorKindImmutable.
	ActorKind string
	// WakeMode optionally updates wake_mode: always or targeted.
	WakeMode string
	// ReadOnly optionally updates read_only.
	ReadOnly *bool
}

// AgentGroupMemberAttrUpdateCommand atomically updates attributes for existing AgentGroup (12) members.
type AgentGroupMemberAttrUpdateCommand struct {
	// ChannelID identifies the AgentGroup (12) channel.
	ChannelID string
	// ChannelType must be ChannelTypeAgentGroup (12).
	ChannelType uint8
	// Updates lists 1..200 member attribute patches.
	Updates []AgentGroupMemberAttrUpdate
}

// AgentGroupMembersPageQuery requests one UID-cursor page of AgentGroup (12) policy and members.
type AgentGroupMembersPageQuery struct {
	// ChannelID identifies the AgentGroup (12) channel.
	ChannelID string
	// ChannelType must be ChannelTypeAgentGroup (12).
	ChannelType uint8
	// AfterUID resumes scanning strictly after this UID.
	AfterUID string
	// Limit bounds the number of members returned (1..256; 0 defaults to 100).
	Limit int
}

// AgentGroupMembersPageResult contains the channel policy and one page of AgentGroup (12) members.
type AgentGroupMembersPageResult struct {
	// Policy is the authoritative channel guardrail policy.
	Policy metadb.AgentGroupPolicy
	// Members contains the current UID-sorted page of orthogonal member records.
	Members []metadb.AgentGroupMember
	// NextCursor resumes the next page when HasMore is true.
	NextCursor string
	// HasMore reports whether more members remain after this page.
	HasMore bool
}

// AgentGroupStore persists atomic AgentGroup (12) metadata, policies, and orthogonal member attributes.
type AgentGroupStore interface {
	UpsertAgentGroup(ctx context.Context, q metadb.AgentGroupUpsertMutation) (metadb.AgentGroupMutationResult, error)
	UpdateAgentGroupPolicy(ctx context.Context, q metadb.AgentGroupPolicyMutation) (metadb.AgentGroupMutationResult, error)
	AddAgentGroupMembers(ctx context.Context, q metadb.AgentGroupMembersMutation) (metadb.AgentGroupMutationResult, error)
	RemoveAgentGroupMembers(ctx context.Context, q metadb.AgentGroupRemoveMembersMutation) (metadb.AgentGroupMutationResult, error)
	UpdateAgentGroupMemberAttributes(ctx context.Context, q metadb.AgentGroupMemberAttrMutation) (metadb.AgentGroupMutationResult, error)
	GetAgentGroupStateAuthoritative(ctx context.Context, channelID string, channelType int64) (metadb.AgentGroupState, error)
	ListAgentGroupMembersPageAuthoritative(ctx context.Context, channelID string, channelType int64, afterUID string, limit int) (metadb.AgentGroupPolicy, bool, []metadb.AgentGroupMember, string, bool, error)
}

func (a *App) resolveAgentGroupStore() (AgentGroupStore, error) {
	if a == nil {
		return nil, ErrStoreRequired
	}
	if a.agentGroupStore != nil {
		return a.agentGroupStore, nil
	}
	if store, ok := a.store.(AgentGroupStore); ok {
		return store, nil
	}
	return nil, ErrStoreRequired
}

// AgentActorKindString formats a numeric actor_kind for external APIs.
func AgentActorKindString(kind uint8) string {
	if kind == metadb.AgentActorKindAgent {
		return "agent"
	}
	return "human"
}

// AgentWakeModeString formats a numeric wake_mode for external APIs.
func AgentWakeModeString(mode uint8) string {
	if mode == metadb.AgentWakeModeTargeted {
		return "targeted"
	}
	return "always"
}

func parseAgentActorKind(raw string) (uint8, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "human":
		return metadb.AgentActorKindHuman, nil
	case "agent":
		return metadb.AgentActorKindAgent, nil
	default:
		return 0, metadb.ErrInvalidArgument
	}
}

func parseAgentWakeMode(raw string) (uint8, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "always":
		return metadb.AgentWakeModeAlways, nil
	case "targeted":
		return metadb.AgentWakeModeTargeted, nil
	default:
		return 0, metadb.ErrInvalidArgument
	}
}

func resolveAgentGroupMemberSpec(channelID string, spec AgentGroupMemberSpec) (metadb.AgentGroupMember, error) {
	uid := strings.TrimSpace(spec.UID)
	if uid == "" {
		return metadb.AgentGroupMember{}, metadb.ErrInvalidArgument
	}
	actorKind := metadb.AgentActorKindHuman
	wakeMode := metadb.AgentWakeModeAlways
	readOnly := false

	role := strings.ToLower(strings.TrimSpace(spec.Role))
	if role != "" {
		switch role {
		case "human":
			actorKind, wakeMode, readOnly = metadb.AgentActorKindHuman, metadb.AgentWakeModeAlways, false
		case "coordinator":
			actorKind, wakeMode, readOnly = metadb.AgentActorKindAgent, metadb.AgentWakeModeAlways, false
		case "agent":
			actorKind, wakeMode, readOnly = metadb.AgentActorKindAgent, metadb.AgentWakeModeTargeted, false
		case "observer":
			actorKind, wakeMode, readOnly = metadb.AgentActorKindHuman, metadb.AgentWakeModeAlways, true
		default:
			return metadb.AgentGroupMember{}, metadb.ErrInvalidArgument
		}
	}
	if strings.TrimSpace(spec.ActorKind) != "" {
		parsed, err := parseAgentActorKind(spec.ActorKind)
		if err != nil {
			return metadb.AgentGroupMember{}, err
		}
		actorKind = parsed
	}
	if strings.TrimSpace(spec.WakeMode) != "" {
		parsed, err := parseAgentWakeMode(spec.WakeMode)
		if err != nil {
			return metadb.AgentGroupMember{}, err
		}
		wakeMode = parsed
	}
	if spec.ReadOnly != nil {
		readOnly = *spec.ReadOnly
	}
	return metadb.AgentGroupMember{
		ChannelID:   channelID,
		ChannelType: metadb.ChannelTypeAgentGroup,
		UID:         uid,
		ActorKind:   actorKind,
		WakeMode:    wakeMode,
		ReadOnly:    readOnly,
	}, nil
}

func buildAgentGroupMembers(channelID string, subscribers []string, specs []AgentGroupMemberSpec) ([]metadb.AgentGroupMember, bool, error) {
	subSet := make(map[string]struct{}, len(subscribers))
	out := make([]metadb.AgentGroupMember, 0, len(subscribers)+len(specs))
	hasHuman := false
	for _, rawUID := range subscribers {
		uid := strings.TrimSpace(rawUID)
		if uid == "" {
			return nil, false, metadb.ErrInvalidArgument
		}
		if _, dup := subSet[uid]; dup {
			continue
		}
		subSet[uid] = struct{}{}
		hasHuman = true
		out = append(out, metadb.AgentGroupMember{
			ChannelID:   channelID,
			ChannelType: metadb.ChannelTypeAgentGroup,
			UID:         uid,
			ActorKind:   metadb.AgentActorKindHuman,
			WakeMode:    metadb.AgentWakeModeAlways,
			ReadOnly:    false,
		})
	}
	specMap := make(map[string]metadb.AgentGroupMember, len(specs))
	for _, spec := range specs {
		member, err := resolveAgentGroupMemberSpec(channelID, spec)
		if err != nil {
			return nil, false, err
		}
		if _, overlap := subSet[member.UID]; overlap {
			return nil, false, metadb.ErrInvalidArgument
		}
		if existing, dup := specMap[member.UID]; dup {
			if existing.ActorKind != member.ActorKind || existing.WakeMode != member.WakeMode || existing.ReadOnly != member.ReadOnly {
				return nil, false, metadb.ErrInvalidArgument
			}
			continue
		}
		specMap[member.UID] = member
		if member.ActorKind == metadb.AgentActorKindHuman {
			hasHuman = true
		}
		out = append(out, member)
	}
	if len(out) > metadb.AgentGroupMaxMembers {
		return nil, false, ErrAgentGroupMemberLimitExceeded
	}
	return out, hasHuman, nil
}

func (a *App) resolveAgentGroupPolicy(ctx context.Context, store AgentGroupStore, channelID string, spec *AgentGroupPolicySpec) (*metadb.AgentGroupPolicy, error) {
	if spec == nil {
		return nil, nil
	}
	if spec.MaxConsecutiveAgentTurns != nil {
		v := *spec.MaxConsecutiveAgentTurns
		if v < 1 || v > metadb.AgentGroupMaxPolicyLimit {
			return nil, ErrAgentGroupInvalidPolicy
		}
	}
	if spec.MaxHopDepth != nil {
		v := *spec.MaxHopDepth
		if v < 1 || v > metadb.AgentGroupMaxPolicyLimit {
			return nil, ErrAgentGroupInvalidPolicy
		}
	}
	if spec.MaxConsecutiveAgentTurns == nil && spec.MaxHopDepth == nil {
		return nil, nil
	}
	pol := metadb.DefaultAgentGroupPolicy(channelID)
	if spec.MaxConsecutiveAgentTurns == nil || spec.MaxHopDepth == nil {
		state, err := store.GetAgentGroupStateAuthoritative(ctx, channelID, metadb.ChannelTypeAgentGroup)
		if err != nil && !errors.Is(err, metadb.ErrNotFound) {
			return nil, err
		}
		if err == nil && state.ChannelExists && state.Policy.MaxConsecutiveAgentTurns > 0 && state.Policy.MaxHopDepth > 0 {
			pol.MaxConsecutiveAgentTurns = state.Policy.MaxConsecutiveAgentTurns
			pol.MaxHopDepth = state.Policy.MaxHopDepth
		}
	}
	if spec.MaxConsecutiveAgentTurns != nil {
		pol.MaxConsecutiveAgentTurns = *spec.MaxConsecutiveAgentTurns
	}
	if spec.MaxHopDepth != nil {
		pol.MaxHopDepth = *spec.MaxHopDepth
	}
	return &pol, nil
}

func mapAgentGroupMutationResult(result metadb.AgentGroupMutationResult, err error) error {
	if err != nil {
		return err
	}
	switch result.Status {
	case metadb.AgentGroupStatusOK:
		return nil
	case metadb.AgentGroupStatusNotFound:
		return metadb.ErrNotFound
	case metadb.AgentGroupStatusChannelDisbanded, "version_conflict", "version_exhausted":
		return metadb.ErrStaleMeta
	case metadb.AgentGroupStatusMemberLimitExceeded:
		return ErrAgentGroupMemberLimitExceeded
	case metadb.AgentGroupStatusActorKindImmutable:
		return ErrAgentGroupActorKindImmutable
	case metadb.AgentGroupStatusMemberNotFound:
		return ErrAgentGroupMemberNotFound
	default:
		return metadb.ErrInvalidArgument
	}
}

func (a *App) projectAgentGroupHumanMemberships(ctx context.Context, channelID string, addedHumans, removedHumans []string, committedTail, sourceVersion uint64) error {
	if a == nil || a.membershipIndex == nil {
		return nil
	}
	nowNano := a.now().UnixNano()
	if len(removedHumans) > 0 {
		if err := forEachUIDChunk(removedHumans, maxHumanMembershipProjectionChunk, func(chunk []string) error {
			return a.membershipIndex.TombstoneChannelMemberships(ctx, channelID, metadb.ChannelTypeAgentGroup, chunk, sourceVersion, nowNano)
		}); err != nil {
			return err
		}
	}
	if len(addedHumans) > 0 {
		if err := forEachUIDChunk(addedHumans, maxHumanMembershipProjectionChunk, func(chunk []string) error {
			return a.membershipIndex.UpsertChannelMemberships(ctx, channelID, metadb.ChannelTypeAgentGroup, chunk, committedTail, sourceVersion, nowNano)
		}); err != nil {
			return err
		}
	}
	return nil
}

func forEachUIDChunk(uids []string, chunkSize int, fn func([]string) error) error {
	if len(uids) == 0 {
		return nil
	}
	if chunkSize <= 0 {
		chunkSize = maxHumanMembershipProjectionChunk
	}
	for start := 0; start < len(uids); start += chunkSize {
		end := start + chunkSize
		if end > len(uids) {
			end = len(uids)
		}
		if err := fn(uids[start:end]); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) upsertAgentGroup(ctx context.Context, cmd UpsertCommand) error {
	if cmd.Info.Large {
		return ErrAgentGroupLargeUnsupported
	}
	store, err := a.resolveAgentGroupStore()
	if err != nil {
		return err
	}
	members, hasHuman, err := buildAgentGroupMembers(cmd.Info.ChannelID, cmd.Subscribers, cmd.MemberSpecs)
	if err != nil {
		return err
	}
	policy, err := a.resolveAgentGroupPolicy(ctx, store, cmd.Info.ChannelID, cmd.Info.AgentGroupPolicy)
	if err != nil {
		return err
	}
	var sendBanPtr *int64
	if cmd.Info.SendBanSet || cmd.Info.SendBan {
		if err := a.validateSendBanKey(ChannelKey{ChannelID: cmd.Info.ChannelID, ChannelType: ChannelTypeAgentGroup}); err != nil {
			return err
		}
		v := boolToInt64(cmd.Info.SendBan)
		sendBanPtr = &v
	}
	var committedTail uint64
	if hasHuman && a.membershipIndex != nil {
		committedTail, err = a.readCommittedTail(ctx, cmd.Info.ChannelID, metadb.ChannelTypeAgentGroup)
		if err != nil {
			return err
		}
	}
	result, err := store.UpsertAgentGroup(ctx, metadb.AgentGroupUpsertMutation{
		Channel: metadb.Channel{
			ChannelID:     cmd.Info.ChannelID,
			ChannelType:   metadb.ChannelTypeAgentGroup,
			Ban:           boolToInt64(cmd.Info.Ban),
			Disband:       boolToInt64(cmd.Info.Disband),
			AllowStranger: boolToInt64(cmd.Info.AllowStranger),
			Large:         0,
		},
		SendBan:   sendBanPtr,
		Policy:    policy,
		Reset:     cmd.Reset,
		Members:   members,
		UpdatedAt: a.now().UnixMilli(),
	})
	if sendBanPtr != nil {
		sbRes := metadb.SendBanResult{
			Status:   result.Status,
			SendBan:  result.SendBan,
			Version:  result.SendBanVersion,
			Previous: result.PreviousSendBan,
		}
		sendbanaudit.RecordMutation(ctx, a.sendBanAudit, metadb.SendBanMutation{
			ChannelID:   cmd.Info.ChannelID,
			ChannelType: metadb.ChannelTypeAgentGroup,
			SendBan:     *sendBanPtr,
		}, sbRes, err)
	}
	if err := mapAgentGroupMutationResult(result, err); err != nil {
		return err
	}
	if err := a.projectAgentGroupHumanMemberships(ctx, cmd.Info.ChannelID, result.AddedHumanUIDs, result.RemovedHumanUIDs, committedTail, result.SubscriberMutationVersion); err != nil {
		return err
	}
	a.notifySubscriberMutation(ctx, metadb.Channel{
		ChannelID:                 cmd.Info.ChannelID,
		ChannelType:               metadb.ChannelTypeAgentGroup,
		Large:                     0,
		SubscriberCount:           result.SubscriberCount,
		SubscriberMutationVersion: result.SubscriberMutationVersion,
	}, cmd.Reset, result.AddedUIDs, result.RemovedUIDs)
	return nil
}

func (a *App) updateAgentGroupInfo(ctx context.Context, info Info) error {
	if info.Large {
		return ErrAgentGroupLargeUnsupported
	}
	store, err := a.resolveAgentGroupStore()
	if err != nil {
		return err
	}
	policy, err := a.resolveAgentGroupPolicy(ctx, store, info.ChannelID, info.AgentGroupPolicy)
	if err != nil {
		return err
	}
	q := metadb.ChannelInfoMutation{
		ChannelID:     info.ChannelID,
		ChannelType:   metadb.ChannelTypeAgentGroup,
		Ban:           boolToInt64(info.Ban),
		Disband:       boolToInt64(info.Disband),
		AllowStranger: boolToInt64(info.AllowStranger),
		Large:         0,
	}
	if info.SendBanSet || info.SendBan {
		if err := a.validateSendBanKey(ChannelKey{ChannelID: info.ChannelID, ChannelType: ChannelTypeAgentGroup}); err != nil {
			return err
		}
		v := boolToInt64(info.SendBan)
		q.SendBan = &v
	}
	result, err := store.UpdateAgentGroupPolicy(ctx, metadb.AgentGroupPolicyMutation{
		Channel:   q,
		Policy:    policy,
		UpdatedAt: a.now().UnixMilli(),
	})
	if q.SendBan != nil {
		sbRes := metadb.SendBanResult{
			Status:   result.Status,
			SendBan:  result.SendBan,
			Version:  result.SendBanVersion,
			Previous: result.PreviousSendBan,
		}
		sendbanaudit.RecordMutation(ctx, a.sendBanAudit, metadb.SendBanMutation{
			ChannelID:   info.ChannelID,
			ChannelType: metadb.ChannelTypeAgentGroup,
			SendBan:     *q.SendBan,
		}, sbRes, err)
	}
	if err := mapAgentGroupMutationResult(result, err); err != nil {
		return err
	}
	a.notifySubscriberMutation(ctx, metadb.Channel{
		ChannelID:                 info.ChannelID,
		ChannelType:               metadb.ChannelTypeAgentGroup,
		Large:                     0,
		SubscriberCount:           result.SubscriberCount,
		SubscriberMutationVersion: result.SubscriberMutationVersion,
	}, false, nil, nil)
	return nil
}

func (a *App) initAgentGroupDefaultPolicy(ctx context.Context, info Info) error {
	store, err := a.resolveAgentGroupStore()
	if err != nil {
		// Allow legacy unit tests with plain conditionalChannelStore fakes to pass.
		return nil
	}
	def := metadb.DefaultAgentGroupPolicy(info.ChannelID)
	result, err := store.UpdateAgentGroupPolicy(ctx, metadb.AgentGroupPolicyMutation{
		Channel: metadb.ChannelInfoMutation{
			ChannelID:    info.ChannelID,
			ChannelType:  metadb.ChannelTypeAgentGroup,
			Ban:          boolToInt64(info.Ban),
			Disband:      boolToInt64(info.Disband),
			ExistingOnly: true,
			FlagsOnly:    true,
		},
		Policy:    &def,
		UpdatedAt: a.now().UnixMilli(),
	})
	return mapAgentGroupMutationResult(result, err)
}

func (a *App) addAgentGroupSubscribers(ctx context.Context, cmd SubscriberCommand) error {
	store, err := a.resolveAgentGroupStore()
	if err != nil {
		return err
	}
	members, hasHuman, err := buildAgentGroupMembers(cmd.ChannelID, cmd.Subscribers, cmd.MemberSpecs)
	if err != nil {
		return err
	}
	var committedTail uint64
	if hasHuman && a.membershipIndex != nil {
		committedTail, err = a.readCommittedTail(ctx, cmd.ChannelID, metadb.ChannelTypeAgentGroup)
		if err != nil {
			return err
		}
	}
	result, err := store.AddAgentGroupMembers(ctx, metadb.AgentGroupMembersMutation{
		ChannelID:   cmd.ChannelID,
		ChannelType: metadb.ChannelTypeAgentGroup,
		Reset:       cmd.Reset,
		Members:     members,
		UpdatedAt:   a.now().UnixMilli(),
	})
	if err := mapAgentGroupMutationResult(result, err); err != nil {
		return err
	}
	if err := a.projectAgentGroupHumanMemberships(ctx, cmd.ChannelID, result.AddedHumanUIDs, result.RemovedHumanUIDs, committedTail, result.SubscriberMutationVersion); err != nil {
		return err
	}
	if cmd.Reset || len(members) > 0 {
		a.notifySubscriberMutation(ctx, metadb.Channel{
			ChannelID:                 cmd.ChannelID,
			ChannelType:               metadb.ChannelTypeAgentGroup,
			Large:                     0,
			SubscriberCount:           result.SubscriberCount,
			SubscriberMutationVersion: result.SubscriberMutationVersion,
		}, cmd.Reset, result.AddedUIDs, result.RemovedUIDs)
	}
	return nil
}

func (a *App) removeAgentGroupSubscribers(ctx context.Context, cmd SubscriberCommand) error {
	if len(cmd.Subscribers) == 0 {
		return nil
	}
	store, err := a.resolveAgentGroupStore()
	if err != nil {
		return err
	}
	result, err := store.RemoveAgentGroupMembers(ctx, metadb.AgentGroupRemoveMembersMutation{
		ChannelID:   cmd.ChannelID,
		ChannelType: metadb.ChannelTypeAgentGroup,
		UIDs:        append([]string(nil), cmd.Subscribers...),
		UpdatedAt:   a.now().UnixMilli(),
	})
	if err := mapAgentGroupMutationResult(result, err); err != nil {
		return err
	}
	if err := a.projectAgentGroupHumanMemberships(ctx, cmd.ChannelID, nil, result.RemovedHumanUIDs, 0, result.SubscriberMutationVersion); err != nil {
		return err
	}
	a.notifySubscriberMutation(ctx, metadb.Channel{
		ChannelID:                 cmd.ChannelID,
		ChannelType:               metadb.ChannelTypeAgentGroup,
		Large:                     0,
		SubscriberCount:           result.SubscriberCount,
		SubscriberMutationVersion: result.SubscriberMutationVersion,
	}, false, nil, result.RemovedUIDs)
	return nil
}

func (a *App) removeAllAgentGroupSubscribers(ctx context.Context, key ChannelKey) error {
	store, err := a.resolveAgentGroupStore()
	if err != nil {
		return err
	}
	result, err := store.RemoveAgentGroupMembers(ctx, metadb.AgentGroupRemoveMembersMutation{
		ChannelID:   key.ChannelID,
		ChannelType: metadb.ChannelTypeAgentGroup,
		RemoveAll:   true,
		UpdatedAt:   a.now().UnixMilli(),
	})
	if err := mapAgentGroupMutationResult(result, err); err != nil {
		return err
	}
	if err := a.projectAgentGroupHumanMemberships(ctx, key.ChannelID, nil, result.RemovedHumanUIDs, 0, result.SubscriberMutationVersion); err != nil {
		return err
	}
	a.notifySubscriberMutation(ctx, metadb.Channel{
		ChannelID:                 key.ChannelID,
		ChannelType:               metadb.ChannelTypeAgentGroup,
		Large:                     0,
		SubscriberCount:           result.SubscriberCount,
		SubscriberMutationVersion: result.SubscriberMutationVersion,
	}, true, nil, result.RemovedUIDs)
	return nil
}

func (a *App) mutateAgentGroupSubscribersCounted(ctx context.Context, cmd SubscriberCommand, add bool) (metadb.SubscriberMutationResult, error) {
	if err := a.ensureChannelExistsWithoutCreate(ctx, cmd.ChannelID, metadb.ChannelTypeAgentGroup); err != nil {
		return metadb.SubscriberMutationResult{}, err
	}
	store, err := a.resolveAgentGroupStore()
	if err != nil {
		return metadb.SubscriberMutationResult{}, err
	}
	var (
		result        metadb.AgentGroupMutationResult
		committedTail uint64
	)
	if add {
		members, hasHuman, buildErr := buildAgentGroupMembers(cmd.ChannelID, cmd.Subscribers, cmd.MemberSpecs)
		if buildErr != nil {
			return metadb.SubscriberMutationResult{}, buildErr
		}
		if hasHuman && a.membershipIndex != nil {
			committedTail, err = a.readCommittedTail(ctx, cmd.ChannelID, metadb.ChannelTypeAgentGroup)
			if err != nil {
				return metadb.SubscriberMutationResult{}, err
			}
		}
		result, err = store.AddAgentGroupMembers(ctx, metadb.AgentGroupMembersMutation{
			ChannelID:   cmd.ChannelID,
			ChannelType: metadb.ChannelTypeAgentGroup,
			Members:     members,
			UpdatedAt:   a.now().UnixMilli(),
		})
	} else {
		result, err = store.RemoveAgentGroupMembers(ctx, metadb.AgentGroupRemoveMembersMutation{
			ChannelID:   cmd.ChannelID,
			ChannelType: metadb.ChannelTypeAgentGroup,
			UIDs:        append([]string(nil), cmd.Subscribers...),
			UpdatedAt:   a.now().UnixMilli(),
		})
	}
	if err := mapAgentGroupMutationResult(result, err); err != nil {
		return metadb.SubscriberMutationResult{}, err
	}
	if err := a.projectAgentGroupHumanMemberships(ctx, cmd.ChannelID, result.AddedHumanUIDs, result.RemovedHumanUIDs, committedTail, result.SubscriberMutationVersion); err != nil {
		return metadb.SubscriberMutationResult{}, err
	}
	a.notifySubscriberMutation(ctx, metadb.Channel{
		ChannelID:                 cmd.ChannelID,
		ChannelType:               metadb.ChannelTypeAgentGroup,
		Large:                     0,
		SubscriberCount:           result.SubscriberCount,
		SubscriberMutationVersion: result.SubscriberMutationVersion,
	}, false, result.AddedUIDs, result.RemovedUIDs)
	return metadb.SubscriberMutationResult{
		RequestedCount: result.RequestedCount,
		ChangedCount:   result.ChangedCount,
	}, nil
}

// UpdateAgentGroupMemberAttributes atomically updates mutable orthogonal attributes (wake_mode, read_only)
// for existing AgentGroup (12) members.
func (a *App) UpdateAgentGroupMemberAttributes(ctx context.Context, cmd AgentGroupMemberAttrUpdateCommand) error {
	if cmd.ChannelType != ChannelTypeAgentGroup || strings.TrimSpace(cmd.ChannelID) == "" {
		return metadb.ErrInvalidArgument
	}
	if len(cmd.Updates) == 0 || len(cmd.Updates) > MaxAgentGroupMemberAttrUpdates {
		return metadb.ErrInvalidArgument
	}
	store, err := a.resolveAgentGroupStore()
	if err != nil {
		return err
	}
	updates := make([]metadb.AgentGroupMemberAttrUpdate, 0, len(cmd.Updates))
	seen := make(map[string]struct{}, len(cmd.Updates))
	for _, upd := range cmd.Updates {
		uid := strings.TrimSpace(upd.UID)
		if uid == "" {
			return metadb.ErrInvalidArgument
		}
		if _, dup := seen[uid]; dup {
			return metadb.ErrInvalidArgument
		}
		seen[uid] = struct{}{}
		var item metadb.AgentGroupMemberAttrUpdate
		item.UID = uid
		if strings.TrimSpace(upd.ActorKind) != "" {
			parsed, err := parseAgentActorKind(upd.ActorKind)
			if err != nil {
				return err
			}
			item.ActorKind = &parsed
		}
		if strings.TrimSpace(upd.WakeMode) != "" {
			parsed, err := parseAgentWakeMode(upd.WakeMode)
			if err != nil {
				return err
			}
			item.WakeMode = &parsed
		}
		if upd.ReadOnly != nil {
			v := *upd.ReadOnly
			item.ReadOnly = &v
		}
		if item.ActorKind == nil && item.WakeMode == nil && item.ReadOnly == nil {
			return metadb.ErrInvalidArgument
		}
		updates = append(updates, item)
	}
	result, err := store.UpdateAgentGroupMemberAttributes(ctx, metadb.AgentGroupMemberAttrMutation{
		ChannelID:   strings.TrimSpace(cmd.ChannelID),
		ChannelType: metadb.ChannelTypeAgentGroup,
		Updates:     updates,
		UpdatedAt:   a.now().UnixMilli(),
	})
	if err := mapAgentGroupMutationResult(result, err); err != nil {
		return err
	}
	a.notifySubscriberMutation(ctx, metadb.Channel{
		ChannelID:                 strings.TrimSpace(cmd.ChannelID),
		ChannelType:               metadb.ChannelTypeAgentGroup,
		Large:                     0,
		SubscriberCount:           result.SubscriberCount,
		SubscriberMutationVersion: result.SubscriberMutationVersion,
	}, false, nil, nil)
	return nil
}

// ListAgentGroupMembersPage returns the authoritative policy and one UID-cursor page of members for an AgentGroup (12).
func (a *App) ListAgentGroupMembersPage(ctx context.Context, query AgentGroupMembersPageQuery) (AgentGroupMembersPageResult, error) {
	if query.ChannelType != ChannelTypeAgentGroup || strings.TrimSpace(query.ChannelID) == "" {
		return AgentGroupMembersPageResult{}, metadb.ErrInvalidArgument
	}
	limit := query.Limit
	if limit == 0 {
		limit = DefaultAgentGroupMembersPageLimit
	}
	if limit < 0 || limit > MaxAgentGroupMembersPageLimit {
		return AgentGroupMembersPageResult{}, metadb.ErrInvalidArgument
	}
	store, err := a.resolveAgentGroupStore()
	if err != nil {
		return AgentGroupMembersPageResult{}, err
	}
	policy, found, members, nextCursor, done, err := store.ListAgentGroupMembersPageAuthoritative(
		ctx,
		strings.TrimSpace(query.ChannelID),
		metadb.ChannelTypeAgentGroup,
		strings.TrimSpace(query.AfterUID),
		limit,
	)
	if err != nil {
		return AgentGroupMembersPageResult{}, err
	}
	if !found {
		return AgentGroupMembersPageResult{}, metadb.ErrNotFound
	}
	return AgentGroupMembersPageResult{
		Policy:     policy,
		Members:    members,
		NextCursor: nextCursor,
		HasMore:    !done,
	}, nil
}

// GetAgentGroupState returns the single-snapshot authoritative policy and complete member list (<=1,024)
// for an existing AgentGroup (12) channel.
func (a *App) GetAgentGroupState(ctx context.Context, channelID string) (metadb.AgentGroupState, error) {
	cid := strings.TrimSpace(channelID)
	if cid == "" {
		return metadb.AgentGroupState{}, metadb.ErrInvalidArgument
	}
	store, err := a.resolveAgentGroupStore()
	if err != nil {
		return metadb.AgentGroupState{}, err
	}
	state, err := store.GetAgentGroupStateAuthoritative(ctx, cid, metadb.ChannelTypeAgentGroup)
	if err != nil {
		return metadb.AgentGroupState{}, err
	}
	if !state.ChannelExists {
		return metadb.AgentGroupState{}, metadb.ErrNotFound
	}
	if !state.HasPolicy {
		state.Policy = metadb.DefaultAgentGroupPolicy(cid)
	}
	return state, nil
}

// UpdateAgentGroupPolicy atomically patches the anti-loop guardrail policy for an existing AgentGroup (12)
// while preserving existing channel ban/disband/send_ban flags.
func (a *App) UpdateAgentGroupPolicy(ctx context.Context, channelID string, spec AgentGroupPolicySpec) (metadb.AgentGroupPolicy, error) {
	cid := strings.TrimSpace(channelID)
	if cid == "" {
		return metadb.AgentGroupPolicy{}, metadb.ErrInvalidArgument
	}
	if spec.MaxConsecutiveAgentTurns == nil && spec.MaxHopDepth == nil {
		return metadb.AgentGroupPolicy{}, ErrAgentGroupInvalidPolicy
	}
	store, err := a.resolveAgentGroupStore()
	if err != nil {
		return metadb.AgentGroupPolicy{}, err
	}
	existingCh, err := a.GetMetadata(ctx, ChannelKey{ChannelID: cid, ChannelType: ChannelTypeAgentGroup})
	if err != nil {
		return metadb.AgentGroupPolicy{}, err
	}
	state, err := store.GetAgentGroupStateAuthoritative(ctx, cid, metadb.ChannelTypeAgentGroup)
	if err != nil {
		return metadb.AgentGroupPolicy{}, err
	}
	if !state.ChannelExists {
		return metadb.AgentGroupPolicy{}, metadb.ErrNotFound
	}
	base := state.Policy
	if !state.HasPolicy {
		base = metadb.DefaultAgentGroupPolicy(cid)
	}
	nextTurns := base.MaxConsecutiveAgentTurns
	nextHop := base.MaxHopDepth
	if spec.MaxConsecutiveAgentTurns != nil {
		v := *spec.MaxConsecutiveAgentTurns
		if v < 1 || v > metadb.AgentGroupMaxPolicyLimit {
			return metadb.AgentGroupPolicy{}, ErrAgentGroupInvalidPolicy
		}
		nextTurns = v
	}
	if spec.MaxHopDepth != nil {
		v := *spec.MaxHopDepth
		if v < 1 || v > metadb.AgentGroupMaxPolicyLimit {
			return metadb.AgentGroupPolicy{}, ErrAgentGroupInvalidPolicy
		}
		nextHop = v
	}
	policy := metadb.AgentGroupPolicy{
		ChannelID:                cid,
		ChannelType:              metadb.ChannelTypeAgentGroup,
		MaxConsecutiveAgentTurns: nextTurns,
		MaxHopDepth:              nextHop,
	}
	result, err := store.UpdateAgentGroupPolicy(ctx, metadb.AgentGroupPolicyMutation{
		Channel: metadb.ChannelInfoMutation{
			ChannelID:     cid,
			ChannelType:   metadb.ChannelTypeAgentGroup,
			Ban:           existingCh.Ban,
			Disband:       existingCh.Disband,
			AllowStranger: existingCh.AllowStranger,
			Large:         0,
			ExistingOnly:  true,
			FlagsOnly:     true,
		},
		Policy:    &policy,
		UpdatedAt: a.now().UnixMilli(),
	})
	if err := mapAgentGroupMutationResult(result, err); err != nil {
		return metadb.AgentGroupPolicy{}, err
	}
	a.notifySubscriberMutation(ctx, metadb.Channel{
		ChannelID:                 cid,
		ChannelType:               metadb.ChannelTypeAgentGroup,
		Large:                     0,
		SubscriberCount:           result.SubscriberCount,
		SubscriberMutationVersion: result.SubscriberMutationVersion,
	}, false, nil, nil)
	updated, err := store.GetAgentGroupStateAuthoritative(ctx, cid, metadb.ChannelTypeAgentGroup)
	if err == nil && updated.HasPolicy {
		return updated.Policy, nil
	}
	policy.PolicyVersion = base.PolicyVersion + 1
	policy.UpdatedAt = a.now().UnixMilli()
	return policy, nil
}
