package inspect

import (
	"context"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	"github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/hashslot"
)

func seedInspectAgentGroup(t *testing.T, hashSlotCount uint16, channelID string, policy meta.AgentGroupPolicy, members []meta.AgentGroupMember) string {
	t.Helper()
	dir := t.TempDir()
	eng, err := engine.Open(dir, engine.Options{})
	if err != nil {
		t.Fatalf("engine.Open() err = %v", err)
	}
	metaDB := meta.NewDB(eng)
	slot := meta.HashSlot(hashslot.HashSlotForKey(channelID, hashSlotCount))
	batch := metaDB.NewBatch()
	if err := batch.UpsertAgentGroupPolicy(slot, policy); err != nil {
		t.Fatalf("UpsertAgentGroupPolicy() err = %v", err)
	}
	for _, m := range members {
		if err := batch.UpsertAgentGroupMember(slot, m); err != nil {
			t.Fatalf("UpsertAgentGroupMember() err = %v", err)
		}
	}
	if err := batch.Commit(context.Background()); err != nil {
		t.Fatalf("Commit() err = %v", err)
	}
	batch.Close()
	if err := eng.Close(); err != nil {
		t.Fatalf("eng.Close() err = %v", err)
	}
	return dir
}

func TestStoreInspectAgentGroupPolicyAndMembers(t *testing.T) {
	const slots = 16
	const channelID = "mission-inspect-1"
	policy := meta.AgentGroupPolicy{
		ChannelID:                channelID,
		ChannelType:              meta.ChannelTypeAgentGroup,
		MaxConsecutiveAgentTurns: 12,
		MaxHopDepth:              9,
		PolicyVersion:            3,
		UpdatedAt:                1700000001000,
	}
	members := []meta.AgentGroupMember{
		{
			ChannelID:   channelID,
			ChannelType: meta.ChannelTypeAgentGroup,
			UID:         "agent:coord",
			ActorKind:   meta.AgentActorKindAgent,
			WakeMode:    meta.AgentWakeModeAlways,
			ReadOnly:    false,
			AttrVersion: 2,
			UpdatedAt:   1700000002000,
		},
		{
			ChannelID:   channelID,
			ChannelType: meta.ChannelTypeAgentGroup,
			UID:         "human:alice",
			ActorKind:   meta.AgentActorKindHuman,
			WakeMode:    meta.AgentWakeModeAlways,
			ReadOnly:    true,
			AttrVersion: 1,
			UpdatedAt:   1700000003000,
		},
	}

	path := seedInspectAgentGroup(t, slots, channelID, policy, members)
	store, err := OpenStore(Options{MetaPath: path, HashSlotCount: slots})
	if err != nil {
		t.Fatalf("OpenStore() err = %v", err)
	}
	defer store.Close()

	tables, err := store.Query(context.Background(), "show tables")
	if err != nil {
		t.Fatalf("show tables err = %v", err)
	}
	if !resultHasRowValue(tables, "table", "meta.agent_group_policy") {
		t.Fatalf("show tables missing meta.agent_group_policy: %+v", tables.Rows)
	}
	if !resultHasRowValue(tables, "table", "meta.agent_group_member") {
		t.Fatalf("show tables missing meta.agent_group_member: %+v", tables.Rows)
	}

	polDesc, err := store.Query(context.Background(), "describe meta.agent_group_policy")
	if err != nil {
		t.Fatalf("describe meta.agent_group_policy err = %v", err)
	}
	if !resultHasRow(polDesc, Row{"column": "max_consecutive_agent_turns", "type": "uint16"}) {
		t.Fatalf("describe meta.agent_group_policy rows = %+v", polDesc.Rows)
	}

	memDesc, err := store.Query(context.Background(), "describe meta.agent_group_member")
	if err != nil {
		t.Fatalf("describe meta.agent_group_member err = %v", err)
	}
	if !resultHasRow(memDesc, Row{"column": "read_only", "type": "bool"}) {
		t.Fatalf("describe meta.agent_group_member rows = %+v", memDesc.Rows)
	}

	polRes, err := store.Query(context.Background(), "select channel_id, max_consecutive_agent_turns, max_hop_depth, policy_version from meta.agent_group_policy where channel_id='mission-inspect-1' limit 10")
	if err != nil {
		t.Fatalf("select policy err = %v", err)
	}
	if polRes.Stats.ScanMode != scanModePointPartition {
		t.Fatalf("policy ScanMode = %q, want %q", polRes.Stats.ScanMode, scanModePointPartition)
	}
	if len(polRes.Rows) != 1 || polRes.Rows[0]["max_consecutive_agent_turns"] != uint16(12) || polRes.Rows[0]["max_hop_depth"] != uint16(9) {
		t.Fatalf("policy rows = %+v", polRes.Rows)
	}

	memRes, err := store.Query(context.Background(), "select uid, actor_kind, wake_mode, read_only from meta.agent_group_member where channel_id='mission-inspect-1' limit 10")
	if err != nil {
		t.Fatalf("select members err = %v", err)
	}
	if memRes.Stats.ScanMode != scanModePointPartition {
		t.Fatalf("member ScanMode = %q, want %q", memRes.Stats.ScanMode, scanModePointPartition)
	}
	if len(memRes.Rows) != 2 {
		t.Fatalf("member rows = %+v, want 2", memRes.Rows)
	}
}
