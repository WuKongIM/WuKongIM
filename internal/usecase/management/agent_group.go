package management

import (
	"context"
	"strings"

	"github.com/WuKongIM/WuKongIM/internal/runtime/channelappend"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

// AgentGroupMemberAddSpec describes one member added to an AgentGroup (12) via Manager.
type AgentGroupMemberAddSpec struct {
	// UID identifies the member to add.
	UID string
	// Role optionally selects a preset: human, coordinator, agent, or observer.
	Role string
	// ActorKind optionally overrides actor_kind: human or agent.
	ActorKind string
	// WakeMode optionally overrides wake_mode: always or targeted.
	WakeMode string
	// ReadOnly optionally overrides read_only.
	ReadOnly *bool
}

// AgentGroupMemberAttrPatch modifies mutable orthogonal attributes for one existing AgentGroup (12) member.
type AgentGroupMemberAttrPatch struct {
	// UID identifies the existing member.
	UID string
	// ActorKind is immutable; supplying a differing value returns actor_kind_immutable.
	ActorKind string
	// WakeMode optionally updates wake_mode: always or targeted.
	WakeMode string
	// ReadOnly optionally updates read_only.
	ReadOnly *bool
}

// UpdateAgentGroupPolicyRequest patches the anti-loop guardrail policy of an AgentGroup (12).
type UpdateAgentGroupPolicyRequest struct {
	// MaxConsecutiveAgentTurns optionally updates max_consecutive_agent_turns (1..64).
	MaxConsecutiveAgentTurns *int
	// MaxHopDepth optionally updates max_hop_depth (1..64).
	MaxHopDepth *int
}

// AgentGroupOperator isolates AgentGroup (12) authoritative Slot metadata operations from concrete channel usecases.
type AgentGroupOperator interface {
	// GetAgentGroupState returns the single-snapshot authoritative policy and member list.
	GetAgentGroupState(ctx context.Context, channelID string) (metadb.AgentGroupState, error)
	// UpdateAgentGroupPolicy atomically patches policy bounds on an existing AgentGroup (12).
	UpdateAgentGroupPolicy(ctx context.Context, channelID string, req UpdateAgentGroupPolicyRequest) (metadb.AgentGroupPolicy, error)
	// UpdateAgentGroupMemberAttributes atomically patches wake_mode / read_only for existing members.
	UpdateAgentGroupMemberAttributes(ctx context.Context, channelID string, updates []AgentGroupMemberAttrPatch) error
	// AddAgentGroupMembers adds one or more members with role/attribute specs to an existing AgentGroup (12).
	AddAgentGroupMembers(ctx context.Context, channelID string, specs []AgentGroupMemberAddSpec) (metadb.SubscriberMutationResult, error)
}

// AgentGroupPolicyInfo is the manager-facing AgentGroup anti-loop policy view.
type AgentGroupPolicyInfo struct {
	MaxConsecutiveAgentTurns uint16
	MaxHopDepth              uint16
	PolicyVersion            uint64
	UpdatedAt                int64
}

// AgentGroupGuardInfo reports the non-activating tail-reconstructed anti-loop Chain Guard status.
type AgentGroupGuardInfo struct {
	ConsecutiveAgentTurns uint16
	LastHumanSeq          uint64
	SoftFrozen            bool
	RemainingAgentTurns   uint16
	TailScannedRecords    int
	TailTruncated         bool
}

// AgentGroupSummaryInfo aggregates orthogonal member counts for one AgentGroup (12).
type AgentGroupSummaryInfo struct {
	TotalMembers  int
	HumanCount    int
	AgentCount    int
	AlwaysCount   int
	TargetedCount int
	ReadOnlyCount int
}

// AgentGroupMemberInfo is one orthogonal member record inside an AgentGroup (12).
type AgentGroupMemberInfo struct {
	UID         string
	ActorKind   string
	WakeMode    string
	ReadOnly    bool
	AttrVersion uint64
	UpdatedAt   int64
}

// AgentGroupInspection is the authoritative Manager observability view for an AgentGroup (12) or derived Thread.
type AgentGroupInspection struct {
	ChannelID         string
	ChannelType       int64
	TargetChannelID   string
	TargetChannelType int64
	Policy            AgentGroupPolicyInfo
	Guard             AgentGroupGuardInfo
	Summary           AgentGroupSummaryInfo
	Members           []AgentGroupMemberInfo
}

// InspectAgentGroup returns authoritative policy, orthogonal member roster, summary counts,
// and non-activating tail-reconstructed anti-loop Chain Guard status for channelID (or a derived Thread).
func (a *App) InspectAgentGroup(ctx context.Context, channelID string, threadRootMsgID string) (AgentGroupInspection, error) {
	if a == nil || a.agentGroupOperator == nil {
		return AgentGroupInspection{}, ErrBusinessChannelOperatorUnavailable
	}
	cid := strings.TrimSpace(channelID)
	if cid == "" {
		return AgentGroupInspection{}, metadb.ErrInvalidArgument
	}
	targetID := cid
	targetType := int64(frame.ChannelTypeAgentGroup)
	if rootRaw := strings.TrimSpace(threadRootMsgID); rootRaw != "" {
		rootID, ok := runtimechannelid.ParseStrictPositiveUint64(rootRaw)
		if !ok {
			return AgentGroupInspection{}, metadb.ErrInvalidArgument
		}
		encoded, err := runtimechannelid.EncodeThreadChannel(runtimechannelid.ThreadChannel{
			ParentChannelType: frame.ChannelTypeAgentGroup,
			ParentChannelID:   cid,
			RootMessageID:     rootID,
		})
		if err != nil {
			return AgentGroupInspection{}, metadb.ErrInvalidArgument
		}
		targetID = encoded
		targetType = int64(frame.ChannelTypeThread)
	}

	state, err := a.agentGroupOperator.GetAgentGroupState(ctx, cid)
	if err != nil {
		return AgentGroupInspection{}, err
	}

	actorByUID := make(map[string]uint8, len(state.Members))
	members := make([]AgentGroupMemberInfo, 0, len(state.Members))
	var summary AgentGroupSummaryInfo
	summary.TotalMembers = len(state.Members)
	for _, m := range state.Members {
		actorByUID[m.UID] = m.ActorKind
		actorStr := "human"
		if m.ActorKind == metadb.AgentActorKindAgent {
			actorStr = "agent"
			summary.AgentCount++
		} else {
			summary.HumanCount++
		}
		wakeStr := "always"
		if m.WakeMode == metadb.AgentWakeModeTargeted {
			wakeStr = "targeted"
			summary.TargetedCount++
		} else {
			summary.AlwaysCount++
		}
		if m.ReadOnly {
			summary.ReadOnlyCount++
		}
		members = append(members, AgentGroupMemberInfo{
			UID:         m.UID,
			ActorKind:   actorStr,
			WakeMode:    wakeStr,
			ReadOnly:    m.ReadOnly,
			AttrVersion: m.AttrVersion,
			UpdatedAt:   m.UpdatedAt,
		})
	}

	guardState, err := channelappend.InspectAgentLoopGuardFromTail(
		ctx,
		channelappend.ChannelID{ID: targetID, Type: uint8(targetType)},
		state.Policy,
		actorByUID,
		a.agentGroupTail,
		a.agentGroupSystemUIDs,
	)
	if err != nil {
		return AgentGroupInspection{}, err
	}

	return AgentGroupInspection{
		ChannelID:         cid,
		ChannelType:       int64(frame.ChannelTypeAgentGroup),
		TargetChannelID:   targetID,
		TargetChannelType: targetType,
		Policy: AgentGroupPolicyInfo{
			MaxConsecutiveAgentTurns: state.Policy.MaxConsecutiveAgentTurns,
			MaxHopDepth:              state.Policy.MaxHopDepth,
			PolicyVersion:            state.Policy.PolicyVersion,
			UpdatedAt:                state.Policy.UpdatedAt,
		},
		Guard: AgentGroupGuardInfo{
			ConsecutiveAgentTurns: guardState.ConsecutiveAgentTurns,
			LastHumanSeq:          guardState.LastHumanSeq,
			SoftFrozen:            guardState.SoftFrozen,
			RemainingAgentTurns:   guardState.RemainingAgentTurns,
			TailScannedRecords:    guardState.ScannedRecords,
			TailTruncated:         guardState.Truncated,
		},
		Summary: summary,
		Members: members,
	}, nil
}

// UpdateAgentGroupPolicy patches the anti-loop guardrail policy for an existing AgentGroup (12).
func (a *App) UpdateAgentGroupPolicy(ctx context.Context, channelID string, req UpdateAgentGroupPolicyRequest) (AgentGroupPolicyInfo, error) {
	if a == nil || a.agentGroupOperator == nil {
		return AgentGroupPolicyInfo{}, ErrBusinessChannelOperatorUnavailable
	}
	cid := strings.TrimSpace(channelID)
	if cid == "" {
		return AgentGroupPolicyInfo{}, metadb.ErrInvalidArgument
	}
	policy, err := a.agentGroupOperator.UpdateAgentGroupPolicy(ctx, cid, req)
	if err != nil {
		return AgentGroupPolicyInfo{}, err
	}
	return AgentGroupPolicyInfo{
		MaxConsecutiveAgentTurns: policy.MaxConsecutiveAgentTurns,
		MaxHopDepth:              policy.MaxHopDepth,
		PolicyVersion:            policy.PolicyVersion,
		UpdatedAt:                policy.UpdatedAt,
	}, nil
}

// UpdateAgentGroupMemberAttributes atomically updates wake_mode / read_only for existing AgentGroup (12) members.
func (a *App) UpdateAgentGroupMemberAttributes(ctx context.Context, channelID string, updates []AgentGroupMemberAttrPatch) error {
	if a == nil || a.agentGroupOperator == nil {
		return ErrBusinessChannelOperatorUnavailable
	}
	cid := strings.TrimSpace(channelID)
	if cid == "" || len(updates) == 0 {
		return metadb.ErrInvalidArgument
	}
	return a.agentGroupOperator.UpdateAgentGroupMemberAttributes(ctx, cid, updates)
}

// AddAgentGroupMembers adds members with role presets or orthogonal attributes to an existing AgentGroup (12).
func (a *App) AddAgentGroupMembers(ctx context.Context, channelID string, specs []AgentGroupMemberAddSpec) (MutateBusinessChannelMembersResponse, error) {
	if a == nil || a.agentGroupOperator == nil {
		return MutateBusinessChannelMembersResponse{}, ErrBusinessChannelOperatorUnavailable
	}
	cid := strings.TrimSpace(channelID)
	if cid == "" || len(specs) == 0 {
		return MutateBusinessChannelMembersResponse{}, metadb.ErrInvalidArgument
	}
	res, err := a.agentGroupOperator.AddAgentGroupMembers(ctx, cid, specs)
	if err != nil {
		return MutateBusinessChannelMembersResponse{}, err
	}
	return MutateBusinessChannelMembersResponse{
		ChannelID:      cid,
		ChannelType:    int64(frame.ChannelTypeAgentGroup),
		ListKind:       businessMemberListSubscribers,
		RequestedCount: res.RequestedCount,
		ChangedCount:   res.ChangedCount,
	}, nil
}
