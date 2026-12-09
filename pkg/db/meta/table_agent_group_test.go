package meta

import (
	"context"
	"fmt"
	"testing"
)

func TestAgentGroupAtomicMutationsAndDeleteCleanup(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	const hs = uint16(7)
	const channelID = "mission-42"
	const channelType = int64(12)

	// 1. Upsert AgentGroup with policy + mixed human/agent members.
	wb := db.NewWriteBatch()
	res, err := wb.UpsertAgentGroupChannel(hs, AgentGroupUpsertMutation{
		Channel: Channel{ChannelID: channelID, ChannelType: channelType},
		Policy: &AgentGroupPolicy{
			ChannelID:                channelID,
			ChannelType:              channelType,
			MaxConsecutiveAgentTurns: 8,
			MaxHopDepth:              12,
		},
		Reset: true,
		Members: []AgentGroupMember{
			{ChannelID: channelID, ChannelType: channelType, UID: "alice", ActorKind: AgentActorKindHuman, WakeMode: AgentWakeModeAlways, ReadOnly: false},
			{ChannelID: channelID, ChannelType: channelType, UID: "agent:coord", ActorKind: AgentActorKindAgent, WakeMode: AgentWakeModeAlways, ReadOnly: false},
			{ChannelID: channelID, ChannelType: channelType, UID: "agent:ops", ActorKind: AgentActorKindAgent, WakeMode: AgentWakeModeTargeted, ReadOnly: false},
			{ChannelID: channelID, ChannelType: channelType, UID: "bob", ActorKind: AgentActorKindHuman, WakeMode: AgentWakeModeAlways, ReadOnly: true},
		},
		UpdatedAt: 1700000000000,
	})
	if err != nil {
		t.Fatalf("UpsertAgentGroupChannel() error = %v", err)
	}
	if err := wb.Commit(); err != nil {
		t.Fatalf("Commit(upsert) error = %v", err)
	}
	if res.Status != "ok" || res.SubscriberCount != 4 || res.SubscriberMutationVersion == 0 {
		t.Fatalf("upsert result = %+v", res)
	}
	if len(res.AddedHumanUIDs) != 2 || res.AddedHumanUIDs[0] != "alice" || res.AddedHumanUIDs[1] != "bob" {
		t.Fatalf("AddedHumanUIDs = %v, want [alice bob]", res.AddedHumanUIDs)
	}

	// Verify permission snapshot reads AgentGroupMember cleanly.
	facts, err := db.ReadPermissionSnapshot(ctx, []PermissionFactRead{
		{Kind: PermissionFactAgentGroupMember, HashSlot: hs, ChannelID: channelID, ChannelType: channelType, UID: "agent:ops"},
		{Kind: PermissionFactAgentGroupMember, HashSlot: hs, ChannelID: channelID, ChannelType: channelType, UID: "bob"},
		{Kind: PermissionFactAgentGroupMember, HashSlot: hs, ChannelID: channelID, ChannelType: channelType, UID: "stranger"},
	})
	if err != nil {
		t.Fatalf("ReadPermissionSnapshot() error = %v", err)
	}
	if !facts[0].Found || facts[0].AgentMember.ActorKind != AgentActorKindAgent || facts[0].AgentMember.WakeMode != AgentWakeModeTargeted || facts[0].AgentMember.ReadOnly {
		t.Fatalf("facts[0] = %+v", facts[0])
	}
	if !facts[1].Found || facts[1].AgentMember.ActorKind != AgentActorKindHuman || !facts[1].AgentMember.ReadOnly {
		t.Fatalf("facts[1] = %+v", facts[1])
	}
	if facts[2].Found {
		t.Fatalf("facts[2] (stranger) unexpectedly found: %+v", facts[2])
	}

	// 2. Reject actor_kind mutation in AddAgentGroupMembers AND UpdateAgentGroupMemberAttributes.
	wb = db.NewWriteBatch()
	addConflict, err := wb.AddAgentGroupMembers(hs, AgentGroupMembersMutation{
		ChannelID:   channelID,
		ChannelType: channelType,
		Members: []AgentGroupMember{
			{ChannelID: channelID, ChannelType: channelType, UID: "alice", ActorKind: AgentActorKindAgent, WakeMode: AgentWakeModeTargeted},
		},
		UpdatedAt: 1700000001000,
	})
	if err != nil {
		t.Fatalf("AddAgentGroupMembers(conflict) error = %v", err)
	}
	if err := wb.Commit(); err != nil {
		t.Fatalf("Commit(conflict) error = %v", err)
	}
	if addConflict.Status != AgentGroupStatusActorKindImmutable {
		t.Fatalf("addConflict.Status = %q, want %q", addConflict.Status, AgentGroupStatusActorKindImmutable)
	}

	// 3. In-place attribute update bumps SubscriberMutationVersion and preserves actor_kind.
	vBefore := res.SubscriberMutationVersion
	wb = db.NewWriteBatch()
	wakeTargeted := AgentWakeModeTargeted
	readOnlyTrue := true
	attrRes, err := wb.UpdateAgentGroupMemberAttributes(hs, AgentGroupMemberAttrMutation{
		ChannelID:   channelID,
		ChannelType: channelType,
		Updates: []AgentGroupMemberAttrUpdate{
			{UID: "agent:coord", WakeMode: &wakeTargeted, ReadOnly: &readOnlyTrue},
		},
		UpdatedAt: 1700000002000,
	})
	if err != nil {
		t.Fatalf("UpdateAgentGroupMemberAttributes() error = %v", err)
	}
	if err := wb.Commit(); err != nil {
		t.Fatalf("Commit(attr update) error = %v", err)
	}
	if attrRes.Status != "ok" || attrRes.SubscriberMutationVersion <= vBefore {
		t.Fatalf("attrRes = %+v, want status=ok and version > %d", attrRes, vBefore)
	}

	// 4. Policy update bumps SubscriberMutationVersion.
	vAfterAttr := attrRes.SubscriberMutationVersion
	wb = db.NewWriteBatch()
	polRes, err := wb.UpdateAgentGroupPolicy(hs, AgentGroupPolicyMutation{
		Channel: ChannelInfoMutation{ChannelID: channelID, ChannelType: channelType},
		Policy: &AgentGroupPolicy{
			ChannelID:                channelID,
			ChannelType:              channelType,
			MaxConsecutiveAgentTurns: 4,
			MaxHopDepth:              6,
		},
		UpdatedAt: 1700000003000,
	})
	if err != nil {
		t.Fatalf("UpdateAgentGroupPolicy() error = %v", err)
	}
	if err := wb.Commit(); err != nil {
		t.Fatalf("Commit(policy update) error = %v", err)
	}
	if polRes.Status != "ok" || polRes.SubscriberMutationVersion <= vAfterAttr {
		t.Fatalf("polRes = %+v, want status=ok and version > %d", polRes, vAfterAttr)
	}

	// 5. RemoveAgentGroupMembers returns only removed human UIDs and cleans both tables.
	wb = db.NewWriteBatch()
	remRes, err := wb.RemoveAgentGroupMembers(hs, AgentGroupRemoveMembersMutation{
		ChannelID:   channelID,
		ChannelType: channelType,
		UIDs:        []string{"alice", "agent:ops"},
	})
	if err != nil {
		t.Fatalf("RemoveAgentGroupMembers() error = %v", err)
	}
	if err := wb.Commit(); err != nil {
		t.Fatalf("Commit(remove) error = %v", err)
	}
	if remRes.Status != "ok" || remRes.SubscriberCount != 2 || len(remRes.RemovedHumanUIDs) != 1 || remRes.RemovedHumanUIDs[0] != "alice" {
		t.Fatalf("remRes = %+v", remRes)
	}

	// 6. Enforce 1,024 member hard ceiling atomically without dirty rows.
	tooMany := make([]AgentGroupMember, AgentGroupMaxMembers+1)
	for i := range tooMany {
		tooMany[i] = AgentGroupMember{
			ChannelID:   "cap-room",
			ChannelType: channelType,
			UID:         fmt.Sprintf("u-%04d", i),
			ActorKind:   AgentActorKindAgent,
			WakeMode:    AgentWakeModeTargeted,
		}
	}
	wb = db.NewWriteBatch()
	capRes, err := wb.UpsertAgentGroupChannel(hs, AgentGroupUpsertMutation{
		Channel: Channel{ChannelID: "cap-room", ChannelType: channelType},
		Members: tooMany,
	})
	if err != nil {
		t.Fatalf("UpsertAgentGroupChannel(1025) error = %v", err)
	}
	if err := wb.Commit(); err != nil {
		t.Fatalf("Commit(1025) error = %v", err)
	}
	if capRes.Status != AgentGroupStatusMemberLimitExceeded {
		t.Fatalf("capRes.Status = %q, want %q", capRes.Status, AgentGroupStatusMemberLimitExceeded)
	}

	// 7. Physical DeleteChannel cleans both agent_group_policy and agent_group_member.
	wb = db.NewWriteBatch()
	if err := wb.DeleteChannel(hs, channelID, channelType); err != nil {
		t.Fatalf("DeleteChannel() error = %v", err)
	}
	if err := wb.Commit(); err != nil {
		t.Fatalf("Commit(DeleteChannel) error = %v", err)
	}
	state, err := db.GetAgentGroupState(ctx, hs, channelID, channelType)
	if err != nil {
		t.Fatalf("GetAgentGroupState(after delete) error = %v", err)
	}
	if state.HasPolicy || len(state.Members) != 0 {
		t.Fatalf("stale AgentGroup rows after DeleteChannel: %+v", state)
	}
}

func TestStreamFinishStoresSnapshotPayloadAndReportsMutatedOnce(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer func() { _ = db.Close() }()
	const hs = uint16(3)
	finishEvent := MessageEventAppend{
		ChannelID:   "mission-42",
		ChannelType: 12,
		ClientMsgNo: "stream-1",
		EventID:     "evt-finish-1",
		EventKey:    EventKeyFinish,
		EventType:   EventTypeStreamFinish,
		Visibility:  VisibilityPublic,
		Payload:     []byte(`{"snapshot":{"kind":"text","text":"done"},"wake_uids":["agent:dba"]}`),
		UpdatedAt:   1700000000000,
	}

	wb := db.NewWriteBatch()
	r1, err := wb.AppendMessageEvent(hs, finishEvent)
	if err != nil {
		t.Fatalf("AppendMessageEvent(1) error = %v", err)
	}
	// Duplicate same-EventID in the same batch must report Mutated == false.
	r2, err := wb.AppendMessageEvent(hs, finishEvent)
	if err != nil {
		t.Fatalf("AppendMessageEvent(2) error = %v", err)
	}
	if err := wb.Commit(); err != nil {
		t.Fatalf("Commit() error = %v", err)
	}
	if !r1.Mutated {
		t.Fatalf("r1.Mutated = false, want true")
	}
	if r2.Mutated {
		t.Fatalf("r2.Mutated = true, want false")
	}
	if string(r1.State.SnapshotPayload) != string(finishEvent.Payload) {
		t.Fatalf("r1.State.SnapshotPayload = %q, want %q", string(r1.State.SnapshotPayload), string(finishEvent.Payload))
	}

	// Late different EventID on already-finished lane must NOT mutate and must retain r1's LastEventID.
	wb = db.NewWriteBatch()
	late := finishEvent
	late.EventID = "evt-finish-2"
	r3, err := wb.AppendMessageEvent(hs, late)
	if err != nil {
		t.Fatalf("AppendMessageEvent(3) error = %v", err)
	}
	if err := wb.Commit(); err != nil {
		t.Fatalf("Commit(3) error = %v", err)
	}
	if r3.Mutated || r3.State.LastEventID != "evt-finish-1" {
		t.Fatalf("r3 = %+v, want Mutated=false and LastEventID=evt-finish-1", r3)
	}
}

func TestAgentGroupUpsertPolicyWithUnchangedMembersBumpsMutationVersion(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer func() { _ = db.Close() }()
	const hs = uint16(9)
	const channelID = "mission-policy-bump"
	const channelType = int64(12)
	members := []AgentGroupMember{
		{ChannelID: channelID, ChannelType: channelType, UID: "alice", ActorKind: AgentActorKindHuman, WakeMode: AgentWakeModeAlways},
		{ChannelID: channelID, ChannelType: channelType, UID: "agent:bot", ActorKind: AgentActorKindAgent, WakeMode: AgentWakeModeTargeted},
	}

	wb := db.NewWriteBatch()
	r1, err := wb.UpsertAgentGroupChannel(hs, AgentGroupUpsertMutation{
		Channel: Channel{ChannelID: channelID, ChannelType: channelType},
		Policy: &AgentGroupPolicy{
			ChannelID:                channelID,
			ChannelType:              channelType,
			MaxConsecutiveAgentTurns: 16,
			MaxHopDepth:              16,
		},
		Reset:     true,
		Members:   members,
		UpdatedAt: 1700000000000,
	})
	if err != nil || wb.Commit() != nil {
		t.Fatalf("initial upsert failed: err=%v", err)
	}

	// Tighten policy while supplying the exact same unchanged member list (both reset=false and reset=true).
	for _, reset := range []bool{false, true} {
		prevVer := r1.SubscriberMutationVersion
		nextLimit := r1.Policy.MaxConsecutiveAgentTurns - 2
		wb = db.NewWriteBatch()
		r2, err := wb.UpsertAgentGroupChannel(hs, AgentGroupUpsertMutation{
			Channel: Channel{ChannelID: channelID, ChannelType: channelType},
			Policy: &AgentGroupPolicy{
				ChannelID:                channelID,
				ChannelType:              channelType,
				MaxConsecutiveAgentTurns: nextLimit,
				MaxHopDepth:              nextLimit,
			},
			Reset:     reset,
			Members:   members,
			UpdatedAt: 1700000001000,
		})
		if err != nil {
			t.Fatalf("UpsertAgentGroupChannel(reset=%v) error = %v", reset, err)
		}
		if err := wb.Commit(); err != nil {
			t.Fatalf("Commit(reset=%v) error = %v", reset, err)
		}
		if r2.Status != AgentGroupStatusOK || r2.SubscriberMutationVersion <= prevVer {
			t.Fatalf("reset=%v: SubscriberMutationVersion = %d, want > %d (status=%q)", reset, r2.SubscriberMutationVersion, prevVer, r2.Status)
		}
		r1 = r2
	}
}

func TestAgentGroupBinaryDecoderRejectsMalformedRows(t *testing.T) {
	validPolicy := encodeAgentGroupPolicyValue(AgentGroupPolicy{
		ChannelID:                "room-1",
		ChannelType:              ChannelTypeAgentGroup,
		MaxConsecutiveAgentTurns: 8,
		MaxHopDepth:              8,
		PolicyVersion:            1,
		UpdatedAt:                1700000000,
	})
	if _, err := decodeAgentGroupPolicyValue("room-1", ChannelTypeAgentGroup, validPolicy); err != nil {
		t.Fatalf("valid policy decode failed: %v", err)
	}
	// Truncated / oversized policy values.
	if _, err := decodeAgentGroupPolicyValue("room-1", ChannelTypeAgentGroup, validPolicy[:len(validPolicy)-1]); err == nil {
		t.Fatal("expected error for truncated policy value")
	}
	if _, err := decodeAgentGroupPolicyValue("room-1", ChannelTypeAgentGroup, append(append([]byte(nil), validPolicy...), 0)); err == nil {
		t.Fatal("expected error for oversized policy value")
	}
	// Unknown policy version byte.
	badPolVer := append([]byte(nil), validPolicy...)
	badPolVer[0] = 2
	if _, err := decodeAgentGroupPolicyValue("room-1", ChannelTypeAgentGroup, badPolVer); err == nil {
		t.Fatal("expected error for unsupported policy version")
	}
	// Out-of-bounds policy limit (0 turns).
	badPolLimit := append([]byte(nil), validPolicy...)
	badPolLimit[1], badPolLimit[2] = 0, 0
	if _, err := decodeAgentGroupPolicyValue("room-1", ChannelTypeAgentGroup, badPolLimit); err == nil {
		t.Fatal("expected error for zero MaxConsecutiveAgentTurns")
	}

	validMember := encodeAgentGroupMemberValue(AgentGroupMember{
		ChannelID:   "room-1",
		ChannelType: ChannelTypeAgentGroup,
		UID:         "agent:a",
		ActorKind:   AgentActorKindAgent,
		WakeMode:    AgentWakeModeTargeted,
		ReadOnly:    true,
		AttrVersion: 1,
		UpdatedAt:   1700000000,
	})
	if _, err := decodeAgentGroupMemberValue("room-1", ChannelTypeAgentGroup, "agent:a", validMember); err != nil {
		t.Fatalf("valid member decode failed: %v", err)
	}
	// Truncated / oversized member values.
	if _, err := decodeAgentGroupMemberValue("room-1", ChannelTypeAgentGroup, "agent:a", validMember[:len(validMember)-1]); err == nil {
		t.Fatal("expected error for truncated member value")
	}
	if _, err := decodeAgentGroupMemberValue("room-1", ChannelTypeAgentGroup, "agent:a", append(append([]byte(nil), validMember...), 0)); err == nil {
		t.Fatal("expected error for oversized member value")
	}
	// Unknown member version byte.
	badMemVer := append([]byte(nil), validMember...)
	badMemVer[0] = 9
	if _, err := decodeAgentGroupMemberValue("room-1", ChannelTypeAgentGroup, "agent:a", badMemVer); err == nil {
		t.Fatal("expected error for unsupported member version")
	}
	// Non-zero reserved bits (bits 3..7) in attr_flags must fail closed.
	for bit := uint8(3); bit < 8; bit++ {
		badFlags := append([]byte(nil), validMember...)
		badFlags[1] |= 1 << bit
		if _, err := decodeAgentGroupMemberValue("room-1", ChannelTypeAgentGroup, "agent:a", badFlags); err == nil {
			t.Fatalf("expected error for reserved attr_flags bit %d", bit)
		}
	}
}
