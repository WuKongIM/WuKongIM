package meta

import (
	"bytes"
	"context"
	"encoding/binary"
	"sort"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/schema"
)

const (
	// ChannelTypeAgentGroup identifies the bounded Multi-Agent workspace channel domain.
	ChannelTypeAgentGroup int64 = 12

	// AgentGroupMaxMembers is the hard per-channel subscriber ceiling for AgentGroup (12).
	AgentGroupMaxMembers = 1024
	// AgentGroupDefaultMaxAgentTurns is the default consecutive-agent-turn soft-freeze cap.
	AgentGroupDefaultMaxAgentTurns uint16 = 16
	// AgentGroupDefaultMaxHopDepth is the default causal hop-depth cap.
	AgentGroupDefaultMaxHopDepth uint16 = 16
	// AgentGroupMaxPolicyLimit is the hard upper bound for both turn and hop policy limits.
	AgentGroupMaxPolicyLimit uint16 = 64

	// AgentActorKindHuman marks a human participant (resets loop guard, projects to UID conversations).
	AgentActorKindHuman uint8 = 0
	// AgentActorKindAgent marks an AI agent participant (counts toward loop guard, skips UID projection).
	AgentActorKindAgent uint8 = 1

	// AgentWakeModeAlways delivers every eligible channel message/stream delta in real time.
	AgentWakeModeAlways uint8 = 0
	// AgentWakeModeTargeted delivers only when targeted by wake_uids / wake_all (and defers streams to finish).
	AgentWakeModeTargeted uint8 = 1

	agentGroupAttrBitActorAgent   uint8 = 1 << 0
	agentGroupAttrBitWakeTargeted uint8 = 1 << 1
	agentGroupAttrBitReadOnly     uint8 = 1 << 2
	agentGroupAttrValidMask       uint8 = agentGroupAttrBitActorAgent | agentGroupAttrBitWakeTargeted | agentGroupAttrBitReadOnly
	agentGroupPolicyValueVersion  uint8 = 1
	agentGroupPolicyValueLen            = 1 + 2 + 2 + 8 + 8
	agentGroupMemberValueVersion  uint8 = 1
	agentGroupMemberValueLen            = 1 + 1 + 8 + 8

	// Deterministic AgentGroup mutation result statuses (returned in applyResult, never as Raft apply errors).
	AgentGroupStatusOK                  = "ok"
	AgentGroupStatusNotFound            = "not_found"
	AgentGroupStatusChannelDisbanded    = "channel_disbanded"
	AgentGroupStatusMemberLimitExceeded = "member_limit_exceeded"
	AgentGroupStatusActorKindImmutable  = "actor_kind_immutable"
	AgentGroupStatusMemberNotFound      = "member_not_found"
	AgentGroupStatusInvalidRequest      = "invalid_request"
)

// AgentGroupPolicy stores per-channel anti-loop guardrail limits for ChannelTypeAgentGroup (12).
type AgentGroupPolicy struct {
	// ChannelID identifies the AgentGroup workspace channel.
	ChannelID string `json:"channel_id"`
	// ChannelType must be ChannelTypeAgentGroup (12).
	ChannelType int64 `json:"channel_type"`
	// MaxConsecutiveAgentTurns bounds agent turns without human intervention (1..64).
	MaxConsecutiveAgentTurns uint16 `json:"max_consecutive_agent_turns"`
	// MaxHopDepth bounds authoritative causal hop depth (1..64).
	MaxHopDepth uint16 `json:"max_hop_depth"`
	// PolicyVersion monotonically advances whenever the policy changes.
	PolicyVersion uint64 `json:"policy_version"`
	// UpdatedAt stores Unix milliseconds of the latest mutation.
	UpdatedAt int64 `json:"updated_at"`
}

// DefaultAgentGroupPolicy returns the default policy for an AgentGroup (12) channel.
func DefaultAgentGroupPolicy(channelID string) AgentGroupPolicy {
	return AgentGroupPolicy{
		ChannelID:                channelID,
		ChannelType:              ChannelTypeAgentGroup,
		MaxConsecutiveAgentTurns: AgentGroupDefaultMaxAgentTurns,
		MaxHopDepth:              AgentGroupDefaultMaxHopDepth,
	}
}

// AgentGroupMember stores orthogonal member attributes co-located in the channel's Hash Slot.
type AgentGroupMember struct {
	// ChannelID identifies the enclosing AgentGroup (12) channel.
	ChannelID string `json:"channel_id"`
	// ChannelType must be ChannelTypeAgentGroup (12).
	ChannelType int64 `json:"channel_type"`
	// UID identifies the member user or agent.
	UID string `json:"uid"`
	// ActorKind distinguishes human (0) from agent (1).
	ActorKind uint8 `json:"actor_kind"`
	// WakeMode distinguishes always (0) from targeted (1).
	WakeMode uint8 `json:"wake_mode"`
	// ReadOnly blocks application sends from this member when true.
	ReadOnly bool `json:"read_only"`
	// AttrVersion monotonically advances on attribute changes.
	AttrVersion uint64 `json:"attr_version"`
	// UpdatedAt stores Unix milliseconds of the latest mutation.
	UpdatedAt int64 `json:"updated_at"`
}

// AgentGroupState is one single-page authoritative snapshot of an AgentGroup (12) channel.
type AgentGroupState struct {
	// ChannelExists reports whether the underlying TableIDChannel row exists.
	ChannelExists bool `json:"channel_exists"`
	// HasPolicy reports whether an explicit TableIDAgentGroupPolicy row exists.
	HasPolicy bool `json:"has_policy"`
	// Policy holds the effective or persisted anti-loop policy for the channel.
	Policy AgentGroupPolicy `json:"policy"`
	// SubscriberMutationVersion is the monotonic channel version bumped on member or policy changes.
	SubscriberMutationVersion uint64 `json:"subscriber_mutation_version"`
	// Members lists all authoritative AgentGroup members sorted by UID (bounded <= 1,024).
	Members []AgentGroupMember `json:"members,omitempty"`
}

// AgentGroupUpsertMutation atomically upserts an AgentGroup (12) channel, optional policy, and members.
type AgentGroupUpsertMutation struct {
	// Channel carries base channel identity and flags (ChannelType must be 12, Large must be 0).
	Channel Channel `json:"channel"`
	// SendBan optionally updates the channel-level send ban policy.
	SendBan *int64 `json:"send_ban,omitempty"`
	// Policy optionally creates or updates the anti-loop policy.
	Policy *AgentGroupPolicy `json:"policy,omitempty"`
	// Reset replaces all existing members with Members when true.
	Reset bool `json:"reset,omitempty"`
	// Members specifies members to add, update, or replace.
	Members []AgentGroupMember `json:"members,omitempty"`
	// UpdatedAt is the unix-nanosecond mutation timestamp stamped on changed rows.
	UpdatedAt int64 `json:"updated_at,omitempty"`
}

// AgentGroupPolicyMutation atomically updates ChannelInfo flags and optional AgentGroupPolicy.
type AgentGroupPolicyMutation struct {
	// Channel carries channel identity and flag/send-ban updates.
	Channel ChannelInfoMutation `json:"channel"`
	// Policy optionally updates the anti-loop policy bounds.
	Policy *AgentGroupPolicy `json:"policy,omitempty"`
	// UpdatedAt is the unix-nanosecond mutation timestamp stamped on changed rows.
	UpdatedAt int64 `json:"updated_at,omitempty"`
}

// AgentGroupMembersMutation atomically adds/updates AgentGroup (12) members.
type AgentGroupMembersMutation struct {
	// ChannelID is the AgentGroup channel identifier.
	ChannelID string `json:"channel_id"`
	// ChannelType must equal ChannelTypeAgentGroup (12).
	ChannelType int64 `json:"channel_type"`
	// Reset replaces all existing members with Members when true.
	Reset bool `json:"reset,omitempty"`
	// Members specifies members to add, update, or replace.
	Members []AgentGroupMember `json:"members,omitempty"`
	// UpdatedAt is the unix-nanosecond mutation timestamp stamped on changed rows.
	UpdatedAt int64 `json:"updated_at,omitempty"`
}

// AgentGroupRemoveMembersMutation atomically removes specific or all AgentGroup (12) members.
type AgentGroupRemoveMembersMutation struct {
	// ChannelID is the AgentGroup channel identifier.
	ChannelID string `json:"channel_id"`
	// ChannelType must equal ChannelTypeAgentGroup (12).
	ChannelType int64 `json:"channel_type"`
	// RemoveAll clears every member from the channel when true.
	RemoveAll bool `json:"remove_all,omitempty"`
	// UIDs lists specific member UIDs to remove when RemoveAll is false.
	UIDs []string `json:"uids,omitempty"`
	// UpdatedAt is the unix-nanosecond mutation timestamp.
	UpdatedAt int64 `json:"updated_at,omitempty"`
}

// AgentGroupMemberAttrUpdate updates mutable attributes (wake_mode, read_only) for one member.
type AgentGroupMemberAttrUpdate struct {
	// UID identifies the existing member to update.
	UID string `json:"uid"`
	// ActorKind is rejected if supplied with a value different from the stored actor_kind.
	ActorKind *uint8 `json:"actor_kind,omitempty"`
	// WakeMode optionally updates the member's selective-wakeup mode.
	WakeMode *uint8 `json:"wake_mode,omitempty"`
	// ReadOnly optionally toggles the member's read-only send restriction.
	ReadOnly *bool `json:"read_only,omitempty"`
}

// AgentGroupMemberAttrMutation atomically updates attributes for existing AgentGroup (12) members.
type AgentGroupMemberAttrMutation struct {
	// ChannelID is the AgentGroup channel identifier.
	ChannelID string `json:"channel_id"`
	// ChannelType must equal ChannelTypeAgentGroup (12).
	ChannelType int64 `json:"channel_type"`
	// Updates lists per-member attribute patches (bounded <= 200 per batch).
	Updates []AgentGroupMemberAttrUpdate `json:"updates"`
	// UpdatedAt is the unix-nanosecond mutation timestamp stamped on changed rows.
	UpdatedAt int64 `json:"updated_at,omitempty"`
}

// AgentGroupMutationResult reports the authoritative outcome of one AgentGroup Slot FSM command.
type AgentGroupMutationResult struct {
	// Status is one of AgentGroupStatus* ("ok", "member_limit_exceeded", "actor_kind_immutable", etc.).
	Status string `json:"status"`
	// SendBan is the resulting channel send-ban flag.
	SendBan int64 `json:"send_ban,omitempty"`
	// SendBanVersion is the resulting monotonic send-ban version.
	SendBanVersion uint64 `json:"send_ban_version,omitempty"`
	// PreviousSendBan captures the prior send-ban policy when a send-ban update was attempted.
	PreviousSendBan *SendBanPolicy `json:"previous_send_ban,omitempty"`
	// SubscriberCount is the resulting total member count in the channel.
	SubscriberCount uint64 `json:"subscriber_count,omitempty"`
	// SubscriberMutationVersion is the resulting channel mutation version for cache invalidation.
	SubscriberMutationVersion uint64 `json:"subscriber_mutation_version,omitempty"`
	// RequestedCount is the deduplicated number of members or updates processed.
	RequestedCount int `json:"requested_count,omitempty"`
	// ChangedCount is the number of member rows actually added, removed, or modified.
	ChangedCount int `json:"changed_count,omitempty"`
	// AddedUIDs lists newly inserted member UIDs.
	AddedUIDs []string `json:"added_uids,omitempty"`
	// RemovedUIDs lists deleted member UIDs.
	RemovedUIDs []string `json:"removed_uids,omitempty"`
	// AddedHumanUIDs lists newly inserted human member UIDs requiring UID membership projection.
	AddedHumanUIDs []string `json:"added_human_uids,omitempty"`
	// RemovedHumanUIDs lists deleted human member UIDs requiring UID membership tombstone projection.
	RemovedHumanUIDs []string `json:"removed_human_uids,omitempty"`
	// ConflictUID identifies the offending UID on actor_kind_immutable or member_not_found rejections.
	ConflictUID string `json:"conflict_uid,omitempty"`
	// Policy holds the resulting effective anti-loop policy.
	Policy AgentGroupPolicy `json:"policy,omitzero"`
}

const (
	agentGroupPolicyColChannelID   uint16 = 1
	agentGroupPolicyColChannelType uint16 = 2
	agentGroupPolicyColValue       uint16 = 3

	agentGroupMemberColChannelID   uint16 = 1
	agentGroupMemberColChannelType uint16 = 2
	agentGroupMemberColUID         uint16 = 3
	agentGroupMemberColValue       uint16 = 4
)

var agentGroupPolicyTable = registerMetaTable(TableSpec[AgentGroupPolicy]{
	ID:   TableIDAgentGroupPolicy,
	Name: "agent_group_policy",
	Columns: []schema.Column{
		{ID: agentGroupPolicyColChannelID, Name: "channel_id", Type: schema.TypeString, Required: true},
		{ID: agentGroupPolicyColChannelType, Name: "channel_type", Type: schema.TypeInt64, Required: true},
		{ID: agentGroupPolicyColValue, Name: "value", Type: schema.TypeBytes},
	},
	Families: []schema.Family{{ID: agentGroupPolicyPrimaryFamilyID, Name: "primary", Columns: []uint16{agentGroupPolicyColValue}}},
	Primary: PrimarySpec[AgentGroupPolicy]{
		IndexID:  agentGroupPolicyPrimaryIndexID,
		FamilyID: agentGroupPolicyPrimaryFamilyID,
		Name:     "pk_agent_group_policy",
		Columns:  []uint16{agentGroupPolicyColChannelID, agentGroupPolicyColChannelType},
		Layout:   KeyLayout{KeyString, KeyInt64Ordered},
		Key: func(p AgentGroupPolicy) KeyParts {
			return agentGroupPolicyPrimaryKey(p.ChannelID, p.ChannelType)
		},
	},
	Validate: validateAgentGroupPolicy,
	EncodeValue: func(p AgentGroupPolicy) ([]byte, error) {
		return encodeAgentGroupPolicyValue(p), nil
	},
	DecodeValue: func(primary KeyParts, value []byte) (AgentGroupPolicy, error) {
		return decodeAgentGroupPolicyValue(primary[0].S, primary[1].I64, value)
	},
})

var agentGroupMemberTable = registerMetaTable(TableSpec[AgentGroupMember]{
	ID:   TableIDAgentGroupMember,
	Name: "agent_group_member",
	Columns: []schema.Column{
		{ID: agentGroupMemberColChannelID, Name: "channel_id", Type: schema.TypeString, Required: true},
		{ID: agentGroupMemberColChannelType, Name: "channel_type", Type: schema.TypeInt64, Required: true},
		{ID: agentGroupMemberColUID, Name: "uid", Type: schema.TypeString, Required: true},
		{ID: agentGroupMemberColValue, Name: "value", Type: schema.TypeBytes},
	},
	Families: []schema.Family{{ID: agentGroupMemberPrimaryFamilyID, Name: "primary", Columns: []uint16{agentGroupMemberColValue}}},
	Primary: PrimarySpec[AgentGroupMember]{
		IndexID:  agentGroupMemberPrimaryIndexID,
		FamilyID: agentGroupMemberPrimaryFamilyID,
		Name:     "pk_agent_group_member",
		Columns:  []uint16{agentGroupMemberColChannelID, agentGroupMemberColChannelType, agentGroupMemberColUID},
		Layout:   KeyLayout{KeyString, KeyInt64Ordered, KeyString},
		Key: func(m AgentGroupMember) KeyParts {
			return agentGroupMemberPrimaryKey(m.ChannelID, m.ChannelType, m.UID)
		},
	},
	Validate: validateAgentGroupMember,
	EncodeValue: func(m AgentGroupMember) ([]byte, error) {
		return encodeAgentGroupMemberValue(m), nil
	},
	DecodeValue: func(primary KeyParts, value []byte) (AgentGroupMember, error) {
		return decodeAgentGroupMemberValue(primary[0].S, primary[1].I64, primary[2].S, value)
	},
})

// AgentGroupPolicyTable describes the AgentGroup policy table schema.
var AgentGroupPolicyTable = agentGroupPolicyTable.Schema()

// AgentGroupMemberTable describes the AgentGroup member-attribute table schema.
var AgentGroupMemberTable = agentGroupMemberTable.Schema()

func agentGroupPolicyPrimaryKey(channelID string, channelType int64) KeyParts {
	return KeyParts{String(channelID), Int64Ordered(channelType)}
}

func agentGroupMemberPrimaryKey(channelID string, channelType int64, uid string) KeyParts {
	return KeyParts{String(channelID), Int64Ordered(channelType), String(uid)}
}

// ValidateAgentGroupPolicy checks bounds on one AgentGroupPolicy record.
func ValidateAgentGroupPolicy(p AgentGroupPolicy) error {
	return validateAgentGroupPolicy(p)
}

func validateAgentGroupPolicy(p AgentGroupPolicy) error {
	if err := validateKeyString(p.ChannelID); err != nil {
		return err
	}
	if p.ChannelType != ChannelTypeAgentGroup {
		return dberrors.ErrInvalidArgument
	}
	if p.MaxConsecutiveAgentTurns < 1 || p.MaxConsecutiveAgentTurns > AgentGroupMaxPolicyLimit {
		return dberrors.ErrInvalidArgument
	}
	if p.MaxHopDepth < 1 || p.MaxHopDepth > AgentGroupMaxPolicyLimit {
		return dberrors.ErrInvalidArgument
	}
	return nil
}

// ValidateAgentGroupMember checks bounds on one AgentGroupMember record.
func ValidateAgentGroupMember(m AgentGroupMember) error {
	return validateAgentGroupMember(m)
}

func validateAgentGroupMember(m AgentGroupMember) error {
	if err := validateKeyString(m.ChannelID); err != nil {
		return err
	}
	if m.ChannelType != ChannelTypeAgentGroup {
		return dberrors.ErrInvalidArgument
	}
	if err := validateKeyString(m.UID); err != nil {
		return err
	}
	if m.ActorKind != AgentActorKindHuman && m.ActorKind != AgentActorKindAgent {
		return dberrors.ErrInvalidArgument
	}
	if m.WakeMode != AgentWakeModeAlways && m.WakeMode != AgentWakeModeTargeted {
		return dberrors.ErrInvalidArgument
	}
	return nil
}

func encodeAgentGroupPolicyValue(p AgentGroupPolicy) []byte {
	b := make([]byte, agentGroupPolicyValueLen)
	b[0] = agentGroupPolicyValueVersion
	binary.BigEndian.PutUint16(b[1:3], p.MaxConsecutiveAgentTurns)
	binary.BigEndian.PutUint16(b[3:5], p.MaxHopDepth)
	binary.BigEndian.PutUint64(b[5:13], p.PolicyVersion)
	binary.BigEndian.PutUint64(b[13:21], uint64(p.UpdatedAt))
	return b
}

func decodeAgentGroupPolicyValue(channelID string, channelType int64, value []byte) (AgentGroupPolicy, error) {
	if len(value) != agentGroupPolicyValueLen {
		return AgentGroupPolicy{}, dberrors.ErrCorruptValue
	}
	if value[0] != agentGroupPolicyValueVersion {
		return AgentGroupPolicy{}, dberrors.ErrCorruptValue
	}
	p := AgentGroupPolicy{
		ChannelID:                channelID,
		ChannelType:              channelType,
		MaxConsecutiveAgentTurns: binary.BigEndian.Uint16(value[1:3]),
		MaxHopDepth:              binary.BigEndian.Uint16(value[3:5]),
		PolicyVersion:            binary.BigEndian.Uint64(value[5:13]),
		UpdatedAt:                int64(binary.BigEndian.Uint64(value[13:21])),
	}
	if err := validateAgentGroupPolicy(p); err != nil {
		return AgentGroupPolicy{}, dberrors.ErrCorruptValue
	}
	return p, nil
}

func encodeAgentGroupMemberValue(m AgentGroupMember) []byte {
	var flags uint8
	if m.ActorKind == AgentActorKindAgent {
		flags |= agentGroupAttrBitActorAgent
	}
	if m.WakeMode == AgentWakeModeTargeted {
		flags |= agentGroupAttrBitWakeTargeted
	}
	if m.ReadOnly {
		flags |= agentGroupAttrBitReadOnly
	}
	b := make([]byte, agentGroupMemberValueLen)
	b[0] = agentGroupMemberValueVersion
	b[1] = flags
	binary.BigEndian.PutUint64(b[2:10], m.AttrVersion)
	binary.BigEndian.PutUint64(b[10:18], uint64(m.UpdatedAt))
	return b
}

func decodeAgentGroupMemberValue(channelID string, channelType int64, uid string, value []byte) (AgentGroupMember, error) {
	if len(value) != agentGroupMemberValueLen {
		return AgentGroupMember{}, dberrors.ErrCorruptValue
	}
	if value[0] != agentGroupMemberValueVersion {
		return AgentGroupMember{}, dberrors.ErrCorruptValue
	}
	flags := value[1]
	if flags&^agentGroupAttrValidMask != 0 {
		return AgentGroupMember{}, dberrors.ErrCorruptValue
	}
	m := AgentGroupMember{
		ChannelID:   channelID,
		ChannelType: channelType,
		UID:         uid,
		ActorKind:   AgentActorKindHuman,
		WakeMode:    AgentWakeModeAlways,
		ReadOnly:    flags&agentGroupAttrBitReadOnly != 0,
		AttrVersion: binary.BigEndian.Uint64(value[2:10]),
		UpdatedAt:   int64(binary.BigEndian.Uint64(value[10:18])),
	}
	if flags&agentGroupAttrBitActorAgent != 0 {
		m.ActorKind = AgentActorKindAgent
	}
	if flags&agentGroupAttrBitWakeTargeted != 0 {
		m.WakeMode = AgentWakeModeTargeted
	}
	if err := validateAgentGroupMember(m); err != nil {
		return AgentGroupMember{}, dberrors.ErrCorruptValue
	}
	return m, nil
}

// ValidateAgentGroupUpsertMutation validates input bounds before Raft proposal.
func ValidateAgentGroupUpsertMutation(q AgentGroupUpsertMutation) error {
	if err := validateKeyString(q.Channel.ChannelID); err != nil {
		return err
	}
	if q.Channel.ChannelType != ChannelTypeAgentGroup {
		return ErrInvalidArgument
	}
	if q.Channel.Large != 0 {
		return ErrInvalidArgument
	}
	for _, v := range []int64{q.Channel.Ban, q.Channel.Disband, q.Channel.AllowStranger} {
		if v != 0 && v != 1 {
			return ErrInvalidArgument
		}
	}
	if q.SendBan != nil && *q.SendBan != 0 && *q.SendBan != 1 {
		return ErrInvalidArgument
	}
	if q.Policy != nil {
		p := *q.Policy
		if p.ChannelID == "" {
			p.ChannelID = q.Channel.ChannelID
		}
		if p.ChannelType == 0 {
			p.ChannelType = ChannelTypeAgentGroup
		}
		if p.ChannelID != q.Channel.ChannelID || p.ChannelType != ChannelTypeAgentGroup {
			return ErrInvalidArgument
		}
		if err := validateAgentGroupPolicy(p); err != nil {
			return err
		}
	}
	if len(q.Members) > AgentGroupMaxMembers+1 {
		// Allow up to MaxMembers+1 so explicit 1025-member requests can be rejected deterministically;
		// reject unbounded oversized proposals early.
		if len(q.Members) > AgentGroupMaxMembers*2 {
			return ErrInvalidArgument
		}
	}
	seen := make(map[string]struct{}, len(q.Members))
	for _, m := range q.Members {
		if m.ChannelID == "" {
			m.ChannelID = q.Channel.ChannelID
		}
		if m.ChannelType == 0 {
			m.ChannelType = ChannelTypeAgentGroup
		}
		if m.ChannelID != q.Channel.ChannelID || m.ChannelType != ChannelTypeAgentGroup {
			return ErrInvalidArgument
		}
		if err := validateAgentGroupMember(m); err != nil {
			return err
		}
		if _, dup := seen[m.UID]; dup {
			return ErrInvalidArgument
		}
		seen[m.UID] = struct{}{}
	}
	return nil
}

// ValidateAgentGroupPolicyMutation validates policy + channel info update bounds.
func ValidateAgentGroupPolicyMutation(q AgentGroupPolicyMutation) error {
	if err := ValidateChannelInfoMutation(q.Channel); err != nil {
		return err
	}
	if q.Channel.ChannelType != ChannelTypeAgentGroup || q.Channel.Large != 0 {
		return ErrInvalidArgument
	}
	if q.Policy != nil {
		p := *q.Policy
		if p.ChannelID == "" {
			p.ChannelID = q.Channel.ChannelID
		}
		if p.ChannelType == 0 {
			p.ChannelType = ChannelTypeAgentGroup
		}
		if p.ChannelID != q.Channel.ChannelID || p.ChannelType != ChannelTypeAgentGroup {
			return ErrInvalidArgument
		}
		if err := validateAgentGroupPolicy(p); err != nil {
			return err
		}
	}
	return nil
}

// ValidateAgentGroupMembersMutation validates member add/reset bounds.
func ValidateAgentGroupMembersMutation(q AgentGroupMembersMutation) error {
	if err := validateKeyString(q.ChannelID); err != nil {
		return err
	}
	if q.ChannelType != ChannelTypeAgentGroup {
		return ErrInvalidArgument
	}
	if len(q.Members) > AgentGroupMaxMembers*2 {
		return ErrInvalidArgument
	}
	seen := make(map[string]struct{}, len(q.Members))
	for _, m := range q.Members {
		if m.ChannelID == "" {
			m.ChannelID = q.ChannelID
		}
		if m.ChannelType == 0 {
			m.ChannelType = ChannelTypeAgentGroup
		}
		if m.ChannelID != q.ChannelID || m.ChannelType != ChannelTypeAgentGroup {
			return ErrInvalidArgument
		}
		if err := validateAgentGroupMember(m); err != nil {
			return err
		}
		if _, dup := seen[m.UID]; dup {
			return ErrInvalidArgument
		}
		seen[m.UID] = struct{}{}
	}
	return nil
}

// ValidateAgentGroupRemoveMembersMutation validates member removal bounds.
func ValidateAgentGroupRemoveMembersMutation(q AgentGroupRemoveMembersMutation) error {
	if err := validateKeyString(q.ChannelID); err != nil {
		return err
	}
	if q.ChannelType != ChannelTypeAgentGroup {
		return ErrInvalidArgument
	}
	if !q.RemoveAll {
		if len(q.UIDs) == 0 || len(q.UIDs) > AgentGroupMaxMembers*2 {
			return ErrInvalidArgument
		}
		for _, uid := range q.UIDs {
			if err := validateKeyString(uid); err != nil {
				return err
			}
		}
	}
	return nil
}

// ValidateAgentGroupMemberAttrMutation validates in-place member attribute updates.
func ValidateAgentGroupMemberAttrMutation(q AgentGroupMemberAttrMutation) error {
	if err := validateKeyString(q.ChannelID); err != nil {
		return err
	}
	if q.ChannelType != ChannelTypeAgentGroup {
		return ErrInvalidArgument
	}
	if len(q.Updates) == 0 || len(q.Updates) > 200 {
		return ErrInvalidArgument
	}
	seen := make(map[string]struct{}, len(q.Updates))
	for _, u := range q.Updates {
		if err := validateKeyString(u.UID); err != nil {
			return err
		}
		if _, dup := seen[u.UID]; dup {
			return ErrInvalidArgument
		}
		seen[u.UID] = struct{}{}
		if u.ActorKind != nil && *u.ActorKind != AgentActorKindHuman && *u.ActorKind != AgentActorKindAgent {
			return ErrInvalidArgument
		}
		if u.WakeMode != nil && *u.WakeMode != AgentWakeModeAlways && *u.WakeMode != AgentWakeModeTargeted {
			return ErrInvalidArgument
		}
		if u.WakeMode == nil && u.ReadOnly == nil && u.ActorKind == nil {
			return ErrInvalidArgument
		}
	}
	return nil
}

func agentGroupMemberPrefix(hashSlot HashSlot, channelID string, channelType int64) ([]byte, []byte, error) {
	basePrefix := encodeRowPrefix(hashSlot, TableIDAgentGroupMember)
	scanPrefix, err := encodeKeyParts(append([]byte(nil), basePrefix...), KeyParts{String(channelID), Int64Ordered(channelType)})
	if err != nil {
		return nil, nil, err
	}
	return basePrefix, scanPrefix, nil
}

func deleteChannelAgentGroupState(state *batchCommitState, engineBatch *engine.Batch, hashSlot HashSlot, channelID string, channelType int64) error {
	if channelType != ChannelTypeAgentGroup {
		return nil
	}
	policyKey, err := agentGroupPolicyTable.primaryRowKey(hashSlot, agentGroupPolicyPrimaryKey(channelID, channelType))
	if err != nil {
		return err
	}
	if err := engineBatch.Delete(policyKey); err != nil {
		return err
	}
	state.setTableRow(string(policyKey), tableRowOverlay{exists: false})

	_, memberPrefix, err := agentGroupMemberPrefix(hashSlot, channelID, channelType)
	if err != nil {
		return err
	}
	span := prefixSpan(memberPrefix)
	state.tableDeletes = append(state.tableDeletes, engine.Span{Start: span.Start, End: span.End})
	for key := range state.tableRows {
		if bytes.HasPrefix([]byte(key), memberPrefix) {
			delete(state.tableRows, key)
		}
	}
	return engineBatch.DeleteRange(engine.Span{Start: span.Start, End: span.End})
}

func loadAllAgentGroupMembersInBatch(ctx context.Context, state *batchCommitState, hashSlot HashSlot, channelID string) (map[string]AgentGroupMember, error) {
	basePrefix, prefix, err := agentGroupMemberPrefix(hashSlot, channelID, ChannelTypeAgentGroup)
	if err != nil {
		return nil, err
	}
	span := prefixSpan(prefix)
	out := make(map[string]AgentGroupMember)
	iter, err := state.db.engine.NewIter(engine.Span{Start: span.Start, End: span.End}, engine.IterOptions{})
	if err != nil {
		return nil, err
	}
	defer func() { _ = iter.Close() }()
	for valid := iter.First(); valid; valid = iter.Next() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rawKey := iter.Key()
		if state.isTableKeyDeleted(rawKey) {
			continue
		}
		if _, overlaid := state.tableRows[string(rawKey)]; overlaid {
			continue
		}
		primary, ok := agentGroupMemberTable.decodePrimaryRowKey(basePrefix, rawKey)
		if !ok {
			return nil, dberrors.ErrCorruptValue
		}
		rawVal, err := iter.Value()
		if err != nil {
			return nil, err
		}
		member, err := decodeAgentGroupMemberValue(primary[0].S, primary[1].I64, primary[2].S, rawVal)
		if err != nil {
			return nil, err
		}
		out[member.UID] = member
	}
	if err := iter.Error(); err != nil {
		return nil, err
	}
	for rawKeyStr, overlay := range state.tableRows {
		rawKey := []byte(rawKeyStr)
		if !bytes.HasPrefix(rawKey, prefix) {
			continue
		}
		primary, ok := agentGroupMemberTable.decodePrimaryRowKey(basePrefix, rawKey)
		if !ok {
			return nil, dberrors.ErrCorruptValue
		}
		if !overlay.exists {
			delete(out, primary[2].S)
			continue
		}
		member, err := decodeAgentGroupMemberValue(primary[0].S, primary[1].I64, primary[2].S, overlay.value)
		if err != nil {
			return nil, err
		}
		out[member.UID] = member
	}
	return out, nil
}

func sortedNormalizedMembers(channelID string, members []AgentGroupMember) []AgentGroupMember {
	if len(members) == 0 {
		return nil
	}
	out := make([]AgentGroupMember, len(members))
	for i, m := range members {
		m.ChannelID = channelID
		m.ChannelType = ChannelTypeAgentGroup
		out[i] = m
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UID < out[j].UID })
	return out
}

func (b *WriteBatch) stageAgentGroupMembersApply(
	ctx context.Context,
	state *batchCommitState,
	batch *engine.Batch,
	hs HashSlot,
	channelID string,
	ch *Channel,
	reset bool,
	incoming []AgentGroupMember,
	updatedAt int64,
	out *AgentGroupMutationResult,
) (bool, error) {
	existing, err := loadAllAgentGroupMembersInBatch(ctx, state, hs, channelID)
	if err != nil {
		return false, err
	}
	// When reset is false, compute final set and reject violations before mutating anything.
	if reset {
		if len(incoming) > AgentGroupMaxMembers {
			out.Status = AgentGroupStatusMemberLimitExceeded
			return false, nil
		}
		incomingByUID := make(map[string]AgentGroupMember, len(incoming))
		for _, m := range incoming {
			incomingByUID[m.UID] = m
		}
		// Detect actor_kind change for retained UIDs during reset as well (reset removes
		// removed UIDs and preserves retained ones; changing actor_kind requires explicit
		// remove then re-add, OR wait: reset replaces full snapshot; still keep actor_kind
		// clean by tombstoning removed humans and adding added humans cleanly).
		removedUIDs := make([]string, 0)
		removedHumanUIDs := make([]string, 0)
		for uid, prev := range existing {
			nextM, kept := incomingByUID[uid]
			if !kept {
				removedUIDs = append(removedUIDs, uid)
				if prev.ActorKind == AgentActorKindHuman {
					removedHumanUIDs = append(removedHumanUIDs, uid)
				}
			} else if prev.ActorKind != nextM.ActorKind {
				out.Status = AgentGroupStatusActorKindImmutable
				out.ConflictUID = uid
				return false, nil
			}
		}
		sort.Strings(removedUIDs)
		sort.Strings(removedHumanUIDs)

		// Delete removed rows from both subscriber and agent_group_member tables.
		for _, uid := range removedUIDs {
			subKey, err := subscriberRowKey(hs, channelID, ChannelTypeAgentGroup, uid)
			if err != nil {
				return false, err
			}
			if err := batch.Delete(subKey); err != nil {
				return false, err
			}
			if state.hasLaterSubscriberReaderFor(hs, channelID, ChannelTypeAgentGroup) {
				state.setSubscriberRow(subKey, false)
			}

			memKey, err := agentGroupMemberTable.primaryRowKey(hs, agentGroupMemberPrimaryKey(channelID, ChannelTypeAgentGroup, uid))
			if err != nil {
				return false, err
			}
			if err := batch.Delete(memKey); err != nil {
				return false, err
			}
			state.setTableRow(string(memKey), tableRowOverlay{exists: false})
		}

		addedUIDs, addedHumanUIDs, upserted, err := stageAgentGroupMemberUpserts(state, batch, hs, channelID, existing, incoming, updatedAt)
		if err != nil {
			return false, err
		}
		changed := len(removedUIDs) + upserted
		ch.SubscriberCount = uint64(len(incoming))
		if changed > 0 || ch.SubscriberMutationVersion == 0 {
			ch.SubscriberMutationVersion++
		}
		out.RequestedCount = len(incoming)
		out.ChangedCount = changed
		out.AddedUIDs = addedUIDs
		out.RemovedUIDs = removedUIDs
		out.AddedHumanUIDs = addedHumanUIDs
		out.RemovedHumanUIDs = removedHumanUIDs
		return true, nil
	}

	// Non-reset additive path: validate actor_kind immutability and total member cap BEFORE writing.
	newCount := 0
	for _, m := range incoming {
		if prev, existed := existing[m.UID]; existed {
			if prev.ActorKind != m.ActorKind {
				out.Status = AgentGroupStatusActorKindImmutable
				out.ConflictUID = m.UID
				return false, nil
			}
		} else {
			newCount++
		}
	}
	if len(existing)+newCount > AgentGroupMaxMembers {
		out.Status = AgentGroupStatusMemberLimitExceeded
		return false, nil
	}

	addedUIDs, addedHumanUIDs, changed, err := stageAgentGroupMemberUpserts(state, batch, hs, channelID, existing, incoming, updatedAt)
	if err != nil {
		return false, err
	}
	ch.SubscriberCount = uint64(len(existing) + newCount)
	if changed > 0 || ch.SubscriberMutationVersion == 0 {
		ch.SubscriberMutationVersion++
	}
	out.RequestedCount = len(incoming)
	out.ChangedCount = changed
	out.AddedUIDs = addedUIDs
	out.AddedHumanUIDs = addedHumanUIDs
	return true, nil
}

func stageAgentGroupMemberUpserts(
	state *batchCommitState,
	batch *engine.Batch,
	hs HashSlot,
	channelID string,
	existing map[string]AgentGroupMember,
	incoming []AgentGroupMember,
	updatedAt int64,
) (addedUIDs []string, addedHumanUIDs []string, changed int, err error) {
	incarnationAllocated := false
	for _, m := range incoming {
		prev, existed := existing[m.UID]
		if !existed {
			subKey, keyErr := subscriberRowKey(hs, channelID, ChannelTypeAgentGroup, m.UID)
			if keyErr != nil {
				return nil, nil, 0, keyErr
			}
			incarnation, incErr := allocateSubscriberIncarnation(state, hs)
			if incErr != nil {
				return nil, nil, 0, incErr
			}
			incarnationAllocated = true
			subVal, encErr := encodeSubscriberValue(subKey, Subscriber{Incarnation: incarnation})
			if encErr != nil {
				return nil, nil, 0, encErr
			}
			if setErr := batch.Set(subKey, subVal); setErr != nil {
				return nil, nil, 0, setErr
			}
			if state.hasLaterSubscriberReaderFor(hs, channelID, ChannelTypeAgentGroup) {
				state.setSubscriberRow(subKey, true)
			}

			m.AttrVersion = 1
			m.UpdatedAt = updatedAt
			memKey, memKeyErr := agentGroupMemberTable.primaryRowKey(hs, agentGroupMemberPrimaryKey(channelID, ChannelTypeAgentGroup, m.UID))
			if memKeyErr != nil {
				return nil, nil, 0, memKeyErr
			}
			memVal := encodeAgentGroupMemberValue(m)
			if setErr := batch.Set(memKey, memVal); setErr != nil {
				return nil, nil, 0, setErr
			}
			state.setTableRow(string(memKey), tableRowOverlay{value: append([]byte(nil), memVal...), exists: true})
			addedUIDs = append(addedUIDs, m.UID)
			if m.ActorKind == AgentActorKindHuman {
				addedHumanUIDs = append(addedHumanUIDs, m.UID)
			}
			changed++
			continue
		}
		if prev.WakeMode != m.WakeMode || prev.ReadOnly != m.ReadOnly {
			nextM := prev
			nextM.WakeMode = m.WakeMode
			nextM.ReadOnly = m.ReadOnly
			nextM.AttrVersion++
			nextM.UpdatedAt = updatedAt
			memKey, memKeyErr := agentGroupMemberTable.primaryRowKey(hs, agentGroupMemberPrimaryKey(channelID, ChannelTypeAgentGroup, m.UID))
			if memKeyErr != nil {
				return nil, nil, 0, memKeyErr
			}
			memVal := encodeAgentGroupMemberValue(nextM)
			if setErr := batch.Set(memKey, memVal); setErr != nil {
				return nil, nil, 0, setErr
			}
			state.setTableRow(string(memKey), tableRowOverlay{value: append([]byte(nil), memVal...), exists: true})
			changed++
		}
	}
	if incarnationAllocated {
		if flushErr := flushSubscriberSequence(state, batch, hs); flushErr != nil {
			return nil, nil, 0, flushErr
		}
	}
	return addedUIDs, addedHumanUIDs, changed, nil
}

func applyAgentGroupSendBan(ch *Channel, sendBan *int64, out *AgentGroupMutationResult) bool {
	if sendBan == nil {
		out.SendBan, out.SendBanVersion = ch.SendBan, ch.SendBanVersion
		return true
	}
	out.PreviousSendBan = &SendBanPolicy{SendBan: ch.SendBan, Version: ch.SendBanVersion}
	if ch.Disband != 0 {
		out.Status = AgentGroupStatusChannelDisbanded
		return false
	}
	sbRes := nextSendBan(SendBanResult{Status: "ok", SendBan: ch.SendBan, Version: ch.SendBanVersion}, *sendBan, nil)
	if sbRes.Status != "ok" {
		out.Status = sbRes.Status
		return false
	}
	ch.SendBan, ch.SendBanVersion = sbRes.SendBan, sbRes.Version
	out.SendBan, out.SendBanVersion = ch.SendBan, ch.SendBanVersion
	return true
}

func resolveNextAgentGroupPolicy(channelID string, curPolicy AgentGroupPolicy, policyExists bool, policyCopy *AgentGroupPolicy, updatedAt int64) (AgentGroupPolicy, bool) {
	if policyCopy != nil {
		if !policyExists {
			next := *policyCopy
			next.PolicyVersion = 1
			next.UpdatedAt = updatedAt
			return next, true
		}
		if curPolicy.MaxConsecutiveAgentTurns != policyCopy.MaxConsecutiveAgentTurns || curPolicy.MaxHopDepth != policyCopy.MaxHopDepth {
			next := *policyCopy
			next.PolicyVersion = curPolicy.PolicyVersion + 1
			next.UpdatedAt = updatedAt
			return next, true
		}
		return curPolicy, false
	}
	if !policyExists {
		next := DefaultAgentGroupPolicy(channelID)
		next.PolicyVersion = 1
		next.UpdatedAt = updatedAt
		return next, true
	}
	return curPolicy, false
}

// UpsertAgentGroupChannel atomically creates/updates an AgentGroup (12) channel,
// its guardrail policy, subscriber table rows, and orthogonal member attributes.
func (b *WriteBatch) UpsertAgentGroupChannel(hashSlot uint16, q AgentGroupUpsertMutation) (*AgentGroupMutationResult, error) {
	if err := b.ensure(); err != nil {
		return nil, err
	}
	if err := ValidateAgentGroupUpsertMutation(q); err != nil {
		return nil, err
	}
	if q.SendBan != nil {
		v := *q.SendBan
		q.SendBan = &v
	}
	var policyCopy *AgentGroupPolicy
	if q.Policy != nil {
		p := *q.Policy
		p.ChannelID = q.Channel.ChannelID
		p.ChannelType = ChannelTypeAgentGroup
		policyCopy = &p
	}
	incoming := sortedNormalizedMembers(q.Channel.ChannelID, q.Members)
	out := &AgentGroupMutationResult{}
	hs := HashSlot(hashSlot)
	chKey := encodeChannelRowKey(hs, q.Channel.ChannelID, ChannelTypeAgentGroup, channelPrimaryFamilyID)
	policyPK := agentGroupPolicyPrimaryKey(q.Channel.ChannelID, ChannelTypeAgentGroup)
	policyKey, err := agentGroupPolicyTable.primaryRowKey(hs, policyPK)
	if err != nil {
		return nil, err
	}

	b.batch.markSlotDirty(hs, dirtyMaskChannel|dirtyMaskSubscriber)
	b.batch.addOp(hs, func(ctx context.Context, state *batchCommitState, batch *engine.Batch) error {
		*out = AgentGroupMutationResult{Status: AgentGroupStatusOK}
		ch, exists, err := state.loadChannel(ctx, chKey, q.Channel.ChannelID, ChannelTypeAgentGroup)
		if err != nil {
			return err
		}
		if !exists {
			ch = Channel{ChannelID: q.Channel.ChannelID, ChannelType: ChannelTypeAgentGroup}
		}
		if !applyAgentGroupSendBan(&ch, q.SendBan, out) {
			return nil
		}

		ch.Ban = q.Channel.Ban
		if q.Channel.Disband != 0 {
			ch.Disband = 1
		}
		ch.AllowStranger = q.Channel.AllowStranger
		ch.Large = 0

		// Load existing policy to preserve omitted policy updates.
		curPolicy, policyExists, err := agentGroupPolicyTable.loadBatchRow(state, hs, policyPK, policyKey)
		if err != nil {
			return err
		}
		nextPolicy, policyChanged := resolveNextAgentGroupPolicy(q.Channel.ChannelID, curPolicy, policyExists, policyCopy, q.UpdatedAt)

		// Validate & stage members first so any 1024/actor_kind rejection leaves the batch untouched.
		prevMutVer := ch.SubscriberMutationVersion
		if q.Reset || len(incoming) > 0 {
			ok, err := b.stageAgentGroupMembersApply(ctx, state, batch, hs, q.Channel.ChannelID, &ch, q.Reset, incoming, q.UpdatedAt, out)
			if err != nil || !ok {
				return err
			}
		}

		if policyChanged {
			polVal := encodeAgentGroupPolicyValue(nextPolicy)
			if err := batch.Set(policyKey, polVal); err != nil {
				return err
			}
			state.setTableRow(string(policyKey), tableRowOverlay{value: append([]byte(nil), polVal...), exists: true})
			if ch.SubscriberMutationVersion == prevMutVer {
				ch.SubscriberMutationVersion++
			}
		}
		if ch.SubscriberMutationVersion == 0 {
			ch.SubscriberMutationVersion = 1
		}

		shard := &Shard{db: state.db, hashSlot: hs}
		if err := shard.stageChannel(batch, chKey, ch); err != nil {
			return err
		}
		state.publishChannel(chKey, ch)

		out.SubscriberCount = ch.SubscriberCount
		out.SubscriberMutationVersion = ch.SubscriberMutationVersion
		out.Policy = nextPolicy
		return nil
	})
	return out, nil
}

// UpdateAgentGroupPolicy atomically updates ChannelInfo flags and optional AgentGroupPolicy,
// bumping SubscriberMutationVersion when policy changes so active Writers refresh immediately.
func (b *WriteBatch) UpdateAgentGroupPolicy(hashSlot uint16, q AgentGroupPolicyMutation) (*AgentGroupMutationResult, error) {
	if err := b.ensure(); err != nil {
		return nil, err
	}
	if err := ValidateAgentGroupPolicyMutation(q); err != nil {
		return nil, err
	}
	if q.Channel.SendBan != nil {
		v := *q.Channel.SendBan
		q.Channel.SendBan = &v
	}
	var policyCopy *AgentGroupPolicy
	if q.Policy != nil {
		p := *q.Policy
		p.ChannelID = q.Channel.ChannelID
		p.ChannelType = ChannelTypeAgentGroup
		policyCopy = &p
	}
	out := &AgentGroupMutationResult{}
	hs := HashSlot(hashSlot)
	chKey := encodeChannelRowKey(hs, q.Channel.ChannelID, ChannelTypeAgentGroup, channelPrimaryFamilyID)
	policyPK := agentGroupPolicyPrimaryKey(q.Channel.ChannelID, ChannelTypeAgentGroup)
	policyKey, err := agentGroupPolicyTable.primaryRowKey(hs, policyPK)
	if err != nil {
		return nil, err
	}

	b.batch.markSlotDirty(hs, dirtyMaskChannel)
	b.batch.addOp(hs, func(ctx context.Context, state *batchCommitState, batch *engine.Batch) error {
		*out = AgentGroupMutationResult{Status: AgentGroupStatusOK}
		ch, exists, err := state.loadChannel(ctx, chKey, q.Channel.ChannelID, ChannelTypeAgentGroup)
		if err != nil {
			return err
		}
		if !exists && q.Channel.ExistingOnly {
			out.Status = AgentGroupStatusNotFound
			return nil
		}
		if !exists {
			ch = Channel{ChannelID: q.Channel.ChannelID, ChannelType: ChannelTypeAgentGroup}
		}
		if !applyAgentGroupSendBan(&ch, q.Channel.SendBan, out) {
			return nil
		}
		ch.Ban = q.Channel.Ban
		if q.Channel.Disband != 0 {
			ch.Disband = 1
		}
		if !q.Channel.FlagsOnly {
			ch.AllowStranger = q.Channel.AllowStranger
		}
		ch.Large = 0

		curPolicy, policyExists, err := agentGroupPolicyTable.loadBatchRow(state, hs, policyPK, policyKey)
		if err != nil {
			return err
		}
		nextPolicy, policyChanged := resolveNextAgentGroupPolicy(q.Channel.ChannelID, curPolicy, policyExists, policyCopy, q.UpdatedAt)

		if policyChanged {
			polVal := encodeAgentGroupPolicyValue(nextPolicy)
			if err := batch.Set(policyKey, polVal); err != nil {
				return err
			}
			state.setTableRow(string(policyKey), tableRowOverlay{value: append([]byte(nil), polVal...), exists: true})
			ch.SubscriberMutationVersion++
		}
		shard := &Shard{db: state.db, hashSlot: hs}
		if err := shard.stageChannel(batch, chKey, ch); err != nil {
			return err
		}
		state.publishChannel(chKey, ch)

		out.SubscriberCount = ch.SubscriberCount
		out.SubscriberMutationVersion = ch.SubscriberMutationVersion
		out.Policy = nextPolicy
		return nil
	})
	return out, nil
}

// AddAgentGroupMembers atomically adds or resets AgentGroup (12) members with
// 1,024-cap and actor_kind immutability enforcement.
func (b *WriteBatch) AddAgentGroupMembers(hashSlot uint16, q AgentGroupMembersMutation) (*AgentGroupMutationResult, error) {
	if err := b.ensure(); err != nil {
		return nil, err
	}
	if err := ValidateAgentGroupMembersMutation(q); err != nil {
		return nil, err
	}
	incoming := sortedNormalizedMembers(q.ChannelID, q.Members)
	out := &AgentGroupMutationResult{}
	hs := HashSlot(hashSlot)
	chKey := encodeChannelRowKey(hs, q.ChannelID, ChannelTypeAgentGroup, channelPrimaryFamilyID)
	policyPK := agentGroupPolicyPrimaryKey(q.ChannelID, ChannelTypeAgentGroup)
	policyKey, err := agentGroupPolicyTable.primaryRowKey(hs, policyPK)
	if err != nil {
		return nil, err
	}

	b.batch.markSlotDirty(hs, dirtyMaskChannel|dirtyMaskSubscriber)
	b.batch.addOp(hs, func(ctx context.Context, state *batchCommitState, batch *engine.Batch) error {
		*out = AgentGroupMutationResult{Status: AgentGroupStatusOK}
		ch, exists, err := state.loadChannel(ctx, chKey, q.ChannelID, ChannelTypeAgentGroup)
		if err != nil {
			return err
		}
		if !exists {
			ch = Channel{ChannelID: q.ChannelID, ChannelType: ChannelTypeAgentGroup}
		}
		ch.Large = 0
		ok, err := b.stageAgentGroupMembersApply(ctx, state, batch, hs, q.ChannelID, &ch, q.Reset, incoming, q.UpdatedAt, out)
		if err != nil || !ok {
			return err
		}
		// Ensure default policy row exists if channel was lazily created via subscriber_add.
		_, policyExists, err := agentGroupPolicyTable.loadBatchRow(state, hs, policyPK, policyKey)
		if err != nil {
			return err
		}
		if !policyExists {
			def := DefaultAgentGroupPolicy(q.ChannelID)
			def.PolicyVersion = 1
			def.UpdatedAt = q.UpdatedAt
			polVal := encodeAgentGroupPolicyValue(def)
			if err := batch.Set(policyKey, polVal); err != nil {
				return err
			}
			state.setTableRow(string(policyKey), tableRowOverlay{value: append([]byte(nil), polVal...), exists: true})
		}
		shard := &Shard{db: state.db, hashSlot: hs}
		if err := shard.stageChannel(batch, chKey, ch); err != nil {
			return err
		}
		state.publishChannel(chKey, ch)
		out.SubscriberCount = ch.SubscriberCount
		out.SubscriberMutationVersion = ch.SubscriberMutationVersion
		return nil
	})
	return out, nil
}

// RemoveAgentGroupMembers atomically removes specific or all AgentGroup (12) members
// from both TableIDSubscriber and TableIDAgentGroupMember, returning removed human UIDs.
func (b *WriteBatch) RemoveAgentGroupMembers(hashSlot uint16, q AgentGroupRemoveMembersMutation) (*AgentGroupMutationResult, error) {
	if err := b.ensure(); err != nil {
		return nil, err
	}
	if err := ValidateAgentGroupRemoveMembersMutation(q); err != nil {
		return nil, err
	}
	normalizedUIDs, err := normalizeSubscriberUIDs(q.UIDs)
	if err != nil {
		return nil, err
	}
	out := &AgentGroupMutationResult{}
	hs := HashSlot(hashSlot)
	chKey := encodeChannelRowKey(hs, q.ChannelID, ChannelTypeAgentGroup, channelPrimaryFamilyID)

	b.batch.markSlotDirty(hs, dirtyMaskChannel|dirtyMaskSubscriber)
	b.batch.addOp(hs, func(ctx context.Context, state *batchCommitState, batch *engine.Batch) error {
		*out = AgentGroupMutationResult{Status: AgentGroupStatusOK, RequestedCount: len(normalizedUIDs)}
		ch, exists, err := state.loadChannel(ctx, chKey, q.ChannelID, ChannelTypeAgentGroup)
		if err != nil {
			return err
		}
		existing, err := loadAllAgentGroupMembersInBatch(ctx, state, hs, q.ChannelID)
		if err != nil {
			return err
		}
		targets := normalizedUIDs
		if q.RemoveAll {
			targets = make([]string, 0, len(existing))
			for uid := range existing {
				targets = append(targets, uid)
			}
			sort.Strings(targets)
			out.RequestedCount = len(targets)
		}
		removedUIDs := make([]string, 0, len(targets))
		removedHumanUIDs := make([]string, 0, len(targets))
		for _, uid := range targets {
			prev, present := existing[uid]
			subKey, err := subscriberRowKey(hs, q.ChannelID, ChannelTypeAgentGroup, uid)
			if err != nil {
				return err
			}
			if err := batch.Delete(subKey); err != nil {
				return err
			}
			if state.hasLaterSubscriberReaderFor(hs, q.ChannelID, ChannelTypeAgentGroup) {
				state.setSubscriberRow(subKey, false)
			}

			memKey, err := agentGroupMemberTable.primaryRowKey(hs, agentGroupMemberPrimaryKey(q.ChannelID, ChannelTypeAgentGroup, uid))
			if err != nil {
				return err
			}
			if err := batch.Delete(memKey); err != nil {
				return err
			}
			state.setTableRow(string(memKey), tableRowOverlay{exists: false})

			if present {
				removedUIDs = append(removedUIDs, uid)
				if prev.ActorKind == AgentActorKindHuman {
					removedHumanUIDs = append(removedHumanUIDs, uid)
				}
				delete(existing, uid)
			}
		}
		if exists {
			ch.SubscriberCount = uint64(len(existing))
			ch.Large = 0
			if len(removedUIDs) > 0 {
				ch.SubscriberMutationVersion++
			}
			shard := &Shard{db: state.db, hashSlot: hs}
			if err := shard.stageChannel(batch, chKey, ch); err != nil {
				return err
			}
			state.publishChannel(chKey, ch)
		}
		out.ChangedCount = len(removedUIDs)
		out.RemovedUIDs = removedUIDs
		out.RemovedHumanUIDs = removedHumanUIDs
		out.SubscriberCount = uint64(len(existing))
		out.SubscriberMutationVersion = ch.SubscriberMutationVersion
		return nil
	})
	return out, nil
}

// UpdateAgentGroupMemberAttributes atomically updates wake_mode and/or read_only
// for existing AgentGroup (12) members and bumps SubscriberMutationVersion on change.
func (b *WriteBatch) UpdateAgentGroupMemberAttributes(hashSlot uint16, q AgentGroupMemberAttrMutation) (*AgentGroupMutationResult, error) {
	if err := b.ensure(); err != nil {
		return nil, err
	}
	if err := ValidateAgentGroupMemberAttrMutation(q); err != nil {
		return nil, err
	}
	updates := append([]AgentGroupMemberAttrUpdate(nil), q.Updates...)
	sort.Slice(updates, func(i, j int) bool { return updates[i].UID < updates[j].UID })
	out := &AgentGroupMutationResult{}
	hs := HashSlot(hashSlot)
	chKey := encodeChannelRowKey(hs, q.ChannelID, ChannelTypeAgentGroup, channelPrimaryFamilyID)

	b.batch.addOp(hs, func(ctx context.Context, state *batchCommitState, batch *engine.Batch) error {
		*out = AgentGroupMutationResult{Status: AgentGroupStatusOK, RequestedCount: len(updates)}
		ch, exists, err := state.loadChannel(ctx, chKey, q.ChannelID, ChannelTypeAgentGroup)
		if err != nil {
			return err
		}
		if !exists {
			out.Status = AgentGroupStatusNotFound
			return nil
		}
		if ch.Disband != 0 {
			out.Status = AgentGroupStatusChannelDisbanded
			return nil
		}

		// Validate all updates before writing any row.
		resolved := make([]AgentGroupMember, len(updates))
		for i, u := range updates {
			pk := agentGroupMemberPrimaryKey(q.ChannelID, ChannelTypeAgentGroup, u.UID)
			key, err := agentGroupMemberTable.primaryRowKey(hs, pk)
			if err != nil {
				return err
			}
			cur, found, err := agentGroupMemberTable.loadBatchRow(state, hs, pk, key)
			if err != nil {
				return err
			}
			if !found {
				out.Status = AgentGroupStatusMemberNotFound
				out.ConflictUID = u.UID
				return nil
			}
			if u.ActorKind != nil && *u.ActorKind != cur.ActorKind {
				out.Status = AgentGroupStatusActorKindImmutable
				out.ConflictUID = u.UID
				return nil
			}
			resolved[i] = cur
		}

		changed := 0
		for i, u := range updates {
			cur := resolved[i]
			next := cur
			if u.WakeMode != nil {
				next.WakeMode = *u.WakeMode
			}
			if u.ReadOnly != nil {
				next.ReadOnly = *u.ReadOnly
			}
			if next.WakeMode == cur.WakeMode && next.ReadOnly == cur.ReadOnly {
				continue
			}
			next.AttrVersion++
			next.UpdatedAt = q.UpdatedAt
			pk := agentGroupMemberPrimaryKey(q.ChannelID, ChannelTypeAgentGroup, u.UID)
			key, err := agentGroupMemberTable.primaryRowKey(hs, pk)
			if err != nil {
				return err
			}
			val := encodeAgentGroupMemberValue(next)
			if err := batch.Set(key, val); err != nil {
				return err
			}
			state.setTableRow(string(key), tableRowOverlay{value: append([]byte(nil), val...), exists: true})
			changed++
		}
		if changed > 0 {
			ch.SubscriberMutationVersion++
			shard := &Shard{db: state.db, hashSlot: hs}
			if err := shard.stageChannel(batch, chKey, ch); err != nil {
				return err
			}
			state.publishChannel(chKey, ch)
		}
		out.ChangedCount = changed
		out.SubscriberCount = ch.SubscriberCount
		out.SubscriberMutationVersion = ch.SubscriberMutationVersion
		return nil
	})
	return out, nil
}

// UpsertAgentGroupPolicy stages one direct policy upsert on a MetaDB batch (used by offline transfer import).
func (b *Batch) UpsertAgentGroupPolicy(hashSlot HashSlot, policy AgentGroupPolicy) error {
	return agentGroupPolicyTable.StageUpsert(b, hashSlot, policy)
}

// UpsertAgentGroupMember stages one direct member-attribute upsert on a MetaDB batch (used by offline transfer import).
func (b *Batch) UpsertAgentGroupMember(hashSlot HashSlot, member AgentGroupMember) error {
	return agentGroupMemberTable.StageUpsert(b, hashSlot, member)
}

// UpsertAgentGroupPolicy stages one direct policy upsert (used by offline transfer import).
func (b *WriteBatch) UpsertAgentGroupPolicy(hashSlot uint16, policy AgentGroupPolicy) error {
	if err := b.ensure(); err != nil {
		return err
	}
	return b.batch.UpsertAgentGroupPolicy(HashSlot(hashSlot), policy)
}

// UpsertAgentGroupMember stages one direct member-attribute upsert (used by offline transfer import).
func (b *WriteBatch) UpsertAgentGroupMember(hashSlot uint16, member AgentGroupMember) error {
	if err := b.ensure(); err != nil {
		return err
	}
	return b.batch.UpsertAgentGroupMember(HashSlot(hashSlot), member)
}

// GetAgentGroupState reads the complete bounded state (policy + <= 1,024 members)
// of one AgentGroup (12) channel from one pinned database snapshot.
func (db *MetaDB) GetAgentGroupState(ctx context.Context, hashSlot HashSlot, channelID string, channelType int64) (AgentGroupState, error) {
	if db == nil || db.engine == nil {
		return AgentGroupState{}, dberrors.ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := validateKeyString(channelID); err != nil {
		return AgentGroupState{}, err
	}
	if channelType != ChannelTypeAgentGroup {
		return AgentGroupState{}, ErrInvalidArgument
	}
	snap, err := db.engine.NewSnapshot()
	if err != nil {
		return AgentGroupState{}, err
	}
	defer snap.Close()

	var out AgentGroupState
	ch, chExists, err := snapshotUpdateRow(snap, channelTable, hashSlot, KeyParts{String(channelID), Int64Ordered(channelType)})
	if err != nil {
		return AgentGroupState{}, err
	}
	out.ChannelExists = chExists
	out.SubscriberMutationVersion = ch.SubscriberMutationVersion

	pol, polExists, err := snapshotUpdateRow(snap, agentGroupPolicyTable, hashSlot, agentGroupPolicyPrimaryKey(channelID, channelType))
	if err != nil {
		return AgentGroupState{}, err
	}
	out.HasPolicy = polExists
	if polExists {
		out.Policy = pol
	} else if chExists {
		out.Policy = DefaultAgentGroupPolicy(channelID)
	}

	basePrefix, prefix, err := agentGroupMemberPrefix(hashSlot, channelID, channelType)
	if err != nil {
		return AgentGroupState{}, err
	}
	span := prefixSpan(prefix)
	iter, err := snap.NewIter(engine.Span{Start: span.Start, End: span.End}, engine.IterOptions{})
	if err != nil {
		return AgentGroupState{}, err
	}
	defer func() { _ = iter.Close() }()
	for valid := iter.First(); valid; valid = iter.Next() {
		if err := ctx.Err(); err != nil {
			return AgentGroupState{}, err
		}
		primary, ok := agentGroupMemberTable.decodePrimaryRowKey(basePrefix, iter.Key())
		if !ok {
			return AgentGroupState{}, dberrors.ErrCorruptValue
		}
		rawVal, err := iter.Value()
		if err != nil {
			return AgentGroupState{}, err
		}
		member, err := decodeAgentGroupMemberValue(primary[0].S, primary[1].I64, primary[2].S, rawVal)
		if err != nil {
			return AgentGroupState{}, err
		}
		out.Members = append(out.Members, member)
	}
	if err := iter.Error(); err != nil {
		return AgentGroupState{}, err
	}
	return out, nil
}

// GetAgentGroupMember reads one member's orthogonal attributes from a pinned snapshot.
func (db *MetaDB) GetAgentGroupMember(ctx context.Context, hashSlot HashSlot, channelID string, channelType int64, uid string) (AgentGroupMember, bool, error) {
	if db == nil || db.engine == nil {
		return AgentGroupMember{}, false, dberrors.ErrClosed
	}
	if err := validateKeyString(channelID); err != nil {
		return AgentGroupMember{}, false, err
	}
	if channelType != ChannelTypeAgentGroup {
		return AgentGroupMember{}, false, ErrInvalidArgument
	}
	if err := validateKeyString(uid); err != nil {
		return AgentGroupMember{}, false, err
	}
	snap, err := db.engine.NewSnapshot()
	if err != nil {
		return AgentGroupMember{}, false, err
	}
	defer snap.Close()
	return snapshotUpdateRow(snap, agentGroupMemberTable, hashSlot, agentGroupMemberPrimaryKey(channelID, channelType, uid))
}

// ListAgentGroupMembersPage scans a bounded UID-cursor page of AgentGroup (12) members.
func (db *MetaDB) ListAgentGroupMembersPage(ctx context.Context, hashSlot HashSlot, channelID string, channelType int64, afterUID string, limit int) (AgentGroupPolicy, bool, []AgentGroupMember, string, bool, error) {
	if db == nil || db.engine == nil {
		return AgentGroupPolicy{}, false, nil, "", false, dberrors.ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := validateKeyString(channelID); err != nil {
		return AgentGroupPolicy{}, false, nil, "", false, err
	}
	if channelType != ChannelTypeAgentGroup {
		return AgentGroupPolicy{}, false, nil, "", false, ErrInvalidArgument
	}
	if afterUID != "" {
		if err := validateKeyString(afterUID); err != nil {
			return AgentGroupPolicy{}, false, nil, "", false, err
		}
	}
	if limit <= 0 {
		limit = 100
	}
	if limit > 256 {
		limit = 256
	}
	snap, err := db.engine.NewSnapshot()
	if err != nil {
		return AgentGroupPolicy{}, false, nil, "", false, err
	}
	defer snap.Close()

	ch, chExists, err := snapshotUpdateRow(snap, channelTable, hashSlot, KeyParts{String(channelID), Int64Ordered(channelType)})
	if err != nil {
		return AgentGroupPolicy{}, false, nil, "", false, err
	}
	if !chExists {
		return AgentGroupPolicy{}, false, nil, "", true, nil
	}
	_ = ch
	pol, polExists, err := snapshotUpdateRow(snap, agentGroupPolicyTable, hashSlot, agentGroupPolicyPrimaryKey(channelID, channelType))
	if err != nil {
		return AgentGroupPolicy{}, false, nil, "", false, err
	}
	if !polExists {
		pol = DefaultAgentGroupPolicy(channelID)
	}

	basePrefix, prefix, err := agentGroupMemberPrefix(hashSlot, channelID, channelType)
	if err != nil {
		return AgentGroupPolicy{}, false, nil, "", false, err
	}
	span := prefixSpan(prefix)
	start := span.Start
	if afterUID != "" {
		afterKey, err := agentGroupMemberTable.primaryRowKey(hashSlot, agentGroupMemberPrimaryKey(channelID, channelType, afterUID))
		if err != nil {
			return AgentGroupPolicy{}, false, nil, "", false, err
		}
		start = nextBytesKey(afterKey)
	}
	if bytes.Compare(start, span.End) >= 0 {
		return pol, true, nil, "", true, nil
	}
	iter, err := snap.NewIter(engine.Span{Start: start, End: span.End}, engine.IterOptions{})
	if err != nil {
		return AgentGroupPolicy{}, false, nil, "", false, err
	}
	defer func() { _ = iter.Close() }()
	members := make([]AgentGroupMember, 0, min(limit, 64))
	hasMore := false
	for valid := iter.First(); valid; valid = iter.Next() {
		if err := ctx.Err(); err != nil {
			return AgentGroupPolicy{}, false, nil, "", false, err
		}
		if len(members) == limit {
			hasMore = true
			break
		}
		primary, ok := agentGroupMemberTable.decodePrimaryRowKey(basePrefix, iter.Key())
		if !ok {
			return AgentGroupPolicy{}, false, nil, "", false, dberrors.ErrCorruptValue
		}
		rawVal, err := iter.Value()
		if err != nil {
			return AgentGroupPolicy{}, false, nil, "", false, err
		}
		member, err := decodeAgentGroupMemberValue(primary[0].S, primary[1].I64, primary[2].S, rawVal)
		if err != nil {
			return AgentGroupPolicy{}, false, nil, "", false, err
		}
		members = append(members, member)
	}
	if err := iter.Error(); err != nil {
		return AgentGroupPolicy{}, false, nil, "", false, err
	}
	nextCursor := ""
	if hasMore && len(members) > 0 {
		nextCursor = members[len(members)-1].UID
	}
	return pol, true, members, nextCursor, !hasMore, nil
}

func nextBytesKey(key []byte) []byte {
	out := make([]byte, len(key)+1)
	copy(out, key)
	return out
}

func (s *batchCommitState) isTableKeyDeleted(key []byte) bool {
	for _, span := range s.tableDeletes {
		if bytes.Compare(key, span.Start) >= 0 && bytes.Compare(key, span.End) < 0 {
			return true
		}
	}
	return false
}

// GetAgentGroupState reads the complete bounded state of one AgentGroup (12) channel.
func (db *DB) GetAgentGroupState(ctx context.Context, hashSlot uint16, channelID string, channelType int64) (AgentGroupState, error) {
	if db == nil || db.meta == nil {
		return AgentGroupState{}, dberrors.ErrClosed
	}
	return db.meta.GetAgentGroupState(ctx, HashSlot(hashSlot), channelID, channelType)
}

// GetAgentGroupMember reads one member's orthogonal attributes from a pinned snapshot.
func (db *DB) GetAgentGroupMember(ctx context.Context, hashSlot uint16, channelID string, channelType int64, uid string) (AgentGroupMember, bool, error) {
	if db == nil || db.meta == nil {
		return AgentGroupMember{}, false, dberrors.ErrClosed
	}
	return db.meta.GetAgentGroupMember(ctx, HashSlot(hashSlot), channelID, channelType, uid)
}

// ListAgentGroupMembersPage scans a bounded UID-cursor page of AgentGroup (12) members.
func (db *DB) ListAgentGroupMembersPage(ctx context.Context, hashSlot uint16, channelID string, channelType int64, afterUID string, limit int) (AgentGroupPolicy, bool, []AgentGroupMember, string, bool, error) {
	if db == nil || db.meta == nil {
		return AgentGroupPolicy{}, false, nil, "", false, dberrors.ErrClosed
	}
	return db.meta.ListAgentGroupMembersPage(ctx, HashSlot(hashSlot), channelID, channelType, afterUID, limit)
}
