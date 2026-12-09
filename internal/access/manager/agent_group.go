package manager

import (
	"net/http"
	"strings"

	managementusecase "github.com/WuKongIM/WuKongIM/internal/usecase/management"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/gin-gonic/gin"
)

// AgentGroupPolicyDTO describes an AgentGroup (12) anti-loop guardrail policy.
type AgentGroupPolicyDTO struct {
	MaxConsecutiveAgentTurns uint16 `json:"max_consecutive_agent_turns"`
	MaxHopDepth              uint16 `json:"max_hop_depth"`
	PolicyVersion            uint64 `json:"policy_version"`
	UpdatedAt                int64  `json:"updated_at"`
}

// AgentGroupGuardDTO reports the non-activating tail-reconstructed anti-loop Chain Guard status.
type AgentGroupGuardDTO struct {
	ConsecutiveAgentTurns uint16 `json:"consecutive_agent_turns"`
	LastHumanSeq          uint64 `json:"last_human_seq"`
	SoftFrozen            bool   `json:"soft_frozen"`
	RemainingAgentTurns   uint16 `json:"remaining_agent_turns"`
	TailScannedRecords    int    `json:"tail_scanned_records"`
	TailTruncated         bool   `json:"tail_truncated"`
}

// AgentGroupSummaryDTO summarizes orthogonal member counts inside an AgentGroup (12).
type AgentGroupSummaryDTO struct {
	TotalMembers  int `json:"total_members"`
	HumanCount    int `json:"human_count"`
	AgentCount    int `json:"agent_count"`
	AlwaysCount   int `json:"always_count"`
	TargetedCount int `json:"targeted_count"`
	ReadOnlyCount int `json:"read_only_count"`
}

// AgentGroupMemberDTO represents one member's orthogonal attributes in an AgentGroup (12).
type AgentGroupMemberDTO struct {
	UID         string `json:"uid"`
	ActorKind   string `json:"actor_kind"`
	WakeMode    string `json:"wake_mode"`
	ReadOnly    bool   `json:"read_only"`
	AttrVersion uint64 `json:"attr_version"`
	UpdatedAt   int64  `json:"updated_at"`
}

// AgentGroupInspectionResponseDTO is returned by GET /manager/channels/12/:channel_id/agent-group.
type AgentGroupInspectionResponseDTO struct {
	ChannelID         string                `json:"channel_id"`
	ChannelType       int64                 `json:"channel_type"`
	TargetChannelID   string                `json:"target_channel_id"`
	TargetChannelType int64                 `json:"target_channel_type"`
	Policy            AgentGroupPolicyDTO   `json:"policy"`
	Guard             AgentGroupGuardDTO    `json:"guard"`
	Summary           AgentGroupSummaryDTO  `json:"summary"`
	Members           []AgentGroupMemberDTO `json:"members"`
}

// UpdateAgentGroupPolicyRequestDTO is the body for PATCH /manager/channels/12/:channel_id/agent-group/policy.
type UpdateAgentGroupPolicyRequestDTO struct {
	MaxConsecutiveAgentTurns *int `json:"max_consecutive_agent_turns,omitempty"`
	MaxHopDepth              *int `json:"max_hop_depth,omitempty"`
}

// AgentGroupMemberAttrPatchDTO patches one existing member's mutable attributes.
type AgentGroupMemberAttrPatchDTO struct {
	UID       string `json:"uid"`
	ActorKind string `json:"actor_kind,omitempty"`
	WakeMode  string `json:"wake_mode,omitempty"`
	ReadOnly  *bool  `json:"read_only,omitempty"`
}

// UpdateAgentGroupMemberAttrsRequestDTO is the body for POST /manager/channels/12/:channel_id/agent-group/member-attributes.
type UpdateAgentGroupMemberAttrsRequestDTO struct {
	Updates []AgentGroupMemberAttrPatchDTO `json:"updates"`
}

// AgentGroupMemberSpecDTO describes one member added via Manager with preset role or orthogonal attributes.
type AgentGroupMemberSpecDTO struct {
	UID       string `json:"uid"`
	Role      string `json:"role,omitempty"`
	ActorKind string `json:"actor_kind,omitempty"`
	WakeMode  string `json:"wake_mode,omitempty"`
	ReadOnly  *bool  `json:"read_only,omitempty"`
}

// AddAgentGroupMembersRequestDTO is the body for POST /manager/channels/12/:channel_id/agent-group/members/add.
type AddAgentGroupMembersRequestDTO struct {
	MemberSpecs []AgentGroupMemberSpecDTO `json:"member_specs"`
}

func parseAgentGroupPath(c *gin.Context) (string, bool) {
	channelType, ok := parseBusinessChannelTypeParamForRequest(c)
	if !ok {
		return "", false
	}
	channelID, ok := parseBusinessChannelIDParamForRequest(c)
	if !ok {
		return "", false
	}
	if channelType != int64(frame.ChannelTypeAgentGroup) {
		jsonError(c, http.StatusBadRequest, "bad_request", "agent-group endpoints require channel_type=12")
		return "", false
	}
	return channelID, true
}

func (s *Server) handleAgentGroupInspect(c *gin.Context) {
	if s.management == nil {
		jsonError(c, http.StatusServiceUnavailable, "service_unavailable", "management not configured")
		return
	}
	channelID, ok := parseAgentGroupPath(c)
	if !ok {
		return
	}
	threadRoot := strings.TrimSpace(c.Query("thread_root_message_id"))
	if threadRoot != "" {
		if _, valid := runtimechannelid.ParseStrictPositiveUint64(threadRoot); !valid {
			jsonError(c, http.StatusBadRequest, "bad_request", "invalid thread_root_message_id")
			return
		}
	}
	resp, err := s.management.InspectAgentGroup(c.Request.Context(), channelID, threadRoot)
	if err != nil {
		writeBusinessChannelError(c, err)
		return
	}
	members := make([]AgentGroupMemberDTO, 0, len(resp.Members))
	for _, m := range resp.Members {
		members = append(members, AgentGroupMemberDTO{
			UID:         m.UID,
			ActorKind:   m.ActorKind,
			WakeMode:    m.WakeMode,
			ReadOnly:    m.ReadOnly,
			AttrVersion: m.AttrVersion,
			UpdatedAt:   m.UpdatedAt,
		})
	}
	c.JSON(http.StatusOK, AgentGroupInspectionResponseDTO{
		ChannelID:         resp.ChannelID,
		ChannelType:       resp.ChannelType,
		TargetChannelID:   resp.TargetChannelID,
		TargetChannelType: resp.TargetChannelType,
		Policy: AgentGroupPolicyDTO{
			MaxConsecutiveAgentTurns: resp.Policy.MaxConsecutiveAgentTurns,
			MaxHopDepth:              resp.Policy.MaxHopDepth,
			PolicyVersion:            resp.Policy.PolicyVersion,
			UpdatedAt:                resp.Policy.UpdatedAt,
		},
		Guard: AgentGroupGuardDTO{
			ConsecutiveAgentTurns: resp.Guard.ConsecutiveAgentTurns,
			LastHumanSeq:          resp.Guard.LastHumanSeq,
			SoftFrozen:            resp.Guard.SoftFrozen,
			RemainingAgentTurns:   resp.Guard.RemainingAgentTurns,
			TailScannedRecords:    resp.Guard.TailScannedRecords,
			TailTruncated:         resp.Guard.TailTruncated,
		},
		Summary: AgentGroupSummaryDTO{
			TotalMembers:  resp.Summary.TotalMembers,
			HumanCount:    resp.Summary.HumanCount,
			AgentCount:    resp.Summary.AgentCount,
			AlwaysCount:   resp.Summary.AlwaysCount,
			TargetedCount: resp.Summary.TargetedCount,
			ReadOnlyCount: resp.Summary.ReadOnlyCount,
		},
		Members: members,
	})
}

func (s *Server) handleAgentGroupPolicyUpdate(c *gin.Context) {
	if s.management == nil {
		jsonError(c, http.StatusServiceUnavailable, "service_unavailable", "management not configured")
		return
	}
	channelID, ok := parseAgentGroupPath(c)
	if !ok {
		return
	}
	var req UpdateAgentGroupPolicyRequestDTO
	if err := bindStrictUTF8JSON(c, &req); err != nil {
		jsonError(c, http.StatusBadRequest, "bad_request", "invalid agent-group policy request body")
		return
	}
	policy, err := s.management.UpdateAgentGroupPolicy(c.Request.Context(), channelID, managementusecase.UpdateAgentGroupPolicyRequest{
		MaxConsecutiveAgentTurns: req.MaxConsecutiveAgentTurns,
		MaxHopDepth:              req.MaxHopDepth,
	})
	if err != nil {
		writeBusinessChannelError(c, err)
		return
	}
	c.JSON(http.StatusOK, AgentGroupPolicyDTO{
		MaxConsecutiveAgentTurns: policy.MaxConsecutiveAgentTurns,
		MaxHopDepth:              policy.MaxHopDepth,
		PolicyVersion:            policy.PolicyVersion,
		UpdatedAt:                policy.UpdatedAt,
	})
}

func (s *Server) handleAgentGroupMemberAttributesUpdate(c *gin.Context) {
	if s.management == nil {
		jsonError(c, http.StatusServiceUnavailable, "service_unavailable", "management not configured")
		return
	}
	channelID, ok := parseAgentGroupPath(c)
	if !ok {
		return
	}
	var req UpdateAgentGroupMemberAttrsRequestDTO
	if err := bindStrictUTF8JSON(c, &req); err != nil {
		jsonError(c, http.StatusBadRequest, "bad_request", "invalid agent-group member attributes body")
		return
	}
	updates := make([]managementusecase.AgentGroupMemberAttrPatch, 0, len(req.Updates))
	for _, u := range req.Updates {
		updates = append(updates, managementusecase.AgentGroupMemberAttrPatch{
			UID:       u.UID,
			ActorKind: u.ActorKind,
			WakeMode:  u.WakeMode,
			ReadOnly:  u.ReadOnly,
		})
	}
	if err := s.management.UpdateAgentGroupMemberAttributes(c.Request.Context(), channelID, updates); err != nil {
		writeBusinessChannelError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Server) handleAgentGroupMembersAdd(c *gin.Context) {
	if s.management == nil {
		jsonError(c, http.StatusServiceUnavailable, "service_unavailable", "management not configured")
		return
	}
	channelID, ok := parseAgentGroupPath(c)
	if !ok {
		return
	}
	var req AddAgentGroupMembersRequestDTO
	if err := bindStrictUTF8JSON(c, &req); err != nil {
		jsonError(c, http.StatusBadRequest, "bad_request", "invalid agent-group members request body")
		return
	}
	specs := make([]managementusecase.AgentGroupMemberAddSpec, 0, len(req.MemberSpecs))
	for _, spec := range req.MemberSpecs {
		specs = append(specs, managementusecase.AgentGroupMemberAddSpec{
			UID:       spec.UID,
			Role:      spec.Role,
			ActorKind: spec.ActorKind,
			WakeMode:  spec.WakeMode,
			ReadOnly:  spec.ReadOnly,
		})
	}
	res, err := s.management.AddAgentGroupMembers(c.Request.Context(), channelID, specs)
	if err != nil {
		writeBusinessChannelError(c, err)
		return
	}
	c.JSON(http.StatusOK, MutateBusinessChannelMembersResponseDTO{
		ChannelID:      res.ChannelID,
		ChannelType:    res.ChannelType,
		ListKind:       res.ListKind,
		RequestedCount: res.RequestedCount,
		ChangedCount:   res.ChangedCount,
	})
}
