package transfer

import (
	"context"
	"path/filepath"
	"testing"

	msgdb "github.com/WuKongIM/WuKongIM/pkg/db/message"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
)

func TestAgentGroupOfflineTransferPreservesPolicyMembersAndPublicationMetadata(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const slots = 16

	// 1. Empty AgentGroup store must omit optional AgentGroup JSONL files for legacy bundle parity.
	emptySource, emptySourceOpts := seedVerifyNodeStore(t, slots, verifySeedOptions{})
	closeVerifyNodeStore(t, emptySource)
	emptyInspect := openVerifyInspectStore(t, emptySourceOpts, slots)
	emptyRoot := filepath.Join(t.TempDir(), "empty-bundle")
	if _, err := ExportBundle(ctx, emptyRoot, emptyInspect, ExportOptions{HashSlotCount: slots, PageSize: 2}); err != nil {
		t.Fatalf("ExportBundle(empty) err = %v", err)
	}
	emptyManifest, err := LoadManifest(emptyRoot)
	if err != nil {
		t.Fatalf("LoadManifest(empty) err = %v", err)
	}
	if countManifestKind(emptyManifest, FileKindMetaAgentGroupPolicies) != 0 || countManifestKind(emptyManifest, FileKindMetaAgentGroupMembers) != 0 {
		t.Fatalf("expected empty AgentGroup JSONL files omitted, manifest = %+v", emptyManifest.Files)
	}

	// 2. Populated AgentGroup (12) store exports, validates, imports, and verifies identically.
	source, sourceOpts := seedVerifyNodeStore(t, slots, verifySeedOptions{})
	const chID = "mission-transfer-42"
	hs := testHashSlot(chID, slots)

	if err := source.Meta().HashSlot(hs).UpsertChannel(ctx, metadb.Channel{
		ChannelID:                 chID,
		ChannelType:               metadb.ChannelTypeAgentGroup,
		SubscriberMutationVersion: 4,
	}); err != nil {
		t.Fatalf("UpsertChannel: %v", err)
	}
	batch := source.Meta().NewBatch()
	if err := batch.UpsertAgentGroupPolicy(hs, metadb.AgentGroupPolicy{
		ChannelID:                chID,
		ChannelType:              metadb.ChannelTypeAgentGroup,
		MaxConsecutiveAgentTurns: 12,
		MaxHopDepth:              8,
		PolicyVersion:            3,
		UpdatedAt:                1700000100000,
	}); err != nil {
		t.Fatalf("UpsertAgentGroupPolicy: %v", err)
	}
	members := []metadb.AgentGroupMember{
		{
			ChannelID:   chID,
			ChannelType: metadb.ChannelTypeAgentGroup,
			UID:         "agent:dba",
			ActorKind:   metadb.AgentActorKindAgent,
			WakeMode:    metadb.AgentWakeModeTargeted,
			ReadOnly:    false,
			AttrVersion: 2,
			UpdatedAt:   1700000101000,
		},
		{
			ChannelID:   chID,
			ChannelType: metadb.ChannelTypeAgentGroup,
			UID:         "human:alice",
			ActorKind:   metadb.AgentActorKindHuman,
			WakeMode:    metadb.AgentWakeModeAlways,
			ReadOnly:    true,
			AttrVersion: 1,
			UpdatedAt:   1700000102000,
		},
	}
	for _, m := range members {
		if err := batch.UpsertAgentGroupMember(hs, m); err != nil {
			t.Fatalf("UpsertAgentGroupMember(%s): %v", m.UID, err)
		}
	}
	if err := batch.Commit(ctx); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	batch.Close()
	if err := source.Meta().HashSlot(hs).ImportSubscribers(ctx, chID, metadb.ChannelTypeAgentGroup, []metadb.Subscriber{
		{ChannelID: chID, ChannelType: metadb.ChannelTypeAgentGroup, UID: "agent:dba", Incarnation: 1},
		{ChannelID: chID, ChannelType: metadb.ChannelTypeAgentGroup, UID: "human:alice", Incarnation: 1},
	}); err != nil {
		t.Fatalf("ImportSubscribers: %v", err)
	}

	routingBytes, err := publication.EncodeAgentRouting(publication.AgentRouting{
		WakeUIDs:       []string{"agent:dba"},
		TraceID:        "trace-transfer-1",
		CausationMsgID: 7777,
		HopDepth:       2,
	})
	if err != nil {
		t.Fatalf("EncodeAgentRouting: %v", err)
	}
	chKey := msgdb.ChannelKey(chID + ":12")
	log, err := source.Messages().Channel(chKey, msgdb.ChannelID{ID: chID, Type: uint8(metadb.ChannelTypeAgentGroup)})
	if err != nil {
		t.Fatalf("Channel: %v", err)
	}
	if _, err := log.Append(ctx, []msgdb.Record{{
		ID:                  99001,
		ClientMsgNo:         "ag-msg-1",
		FromUID:             "human:alice",
		Payload:             []byte(`{"content":"check db"}`),
		PublicationMetadata: routingBytes,
		SizeBytes:           len(`{"content":"check db"}`) + len(routingBytes),
		ServerTimestampMS:   1700000200000,
	}}, msgdb.AppendOptions{Mode: msgdb.AppendStrict, BaseSeq: 1}); err != nil {
		t.Fatalf("Append: %v", err)
	}
	if err := log.Close(); err != nil {
		t.Fatalf("log.Close: %v", err)
	}
	closeVerifyNodeStore(t, source)

	original := openVerifyInspectStore(t, sourceOpts, slots)
	root := filepath.Join(t.TempDir(), "ag-bundle")
	if _, err := ExportBundle(ctx, root, original, ExportOptions{HashSlotCount: slots, PageSize: 1}); err != nil {
		t.Fatalf("ExportBundle() err = %v", err)
	}
	manifest, err := LoadManifest(root)
	if err != nil {
		t.Fatalf("LoadManifest() err = %v", err)
	}
	if countManifestKind(manifest, FileKindMetaAgentGroupPolicies) != 1 || countManifestKind(manifest, FileKindMetaAgentGroupMembers) != 1 {
		t.Fatalf("missing AgentGroup manifest files: %+v", manifest.Files)
	}
	if _, err := ValidateBundle(ctx, root, ImportOptions{HashSlotCount: slots}); err != nil {
		t.Fatalf("ValidateBundle() err = %v", err)
	}

	target, targetOpts := openExportNodeStore(t, t.TempDir())
	if _, err := ImportBundle(ctx, root, target, ImportOptions{HashSlotCount: slots, RequireEmpty: true}); err != nil {
		t.Fatalf("ImportBundle() err = %v", err)
	}
	gotState, err := target.Meta().GetAgentGroupState(ctx, hs, chID, metadb.ChannelTypeAgentGroup)
	if err != nil {
		t.Fatalf("GetAgentGroupState() err = %v", err)
	}
	if gotState.Policy.MaxConsecutiveAgentTurns != 12 || gotState.Policy.MaxHopDepth != 8 || gotState.Policy.PolicyVersion != 3 {
		t.Fatalf("restored policy = %+v", gotState.Policy)
	}
	if len(gotState.Members) != 2 {
		t.Fatalf("restored members = %+v, want 2", gotState.Members)
	}
	closeVerifyNodeStore(t, target)

	restored := openVerifyInspectStore(t, targetOpts, slots)
	for _, mode := range []VerifyMode{VerifyModeSummary, VerifyModeFull} {
		report, err := VerifyStores(ctx, original, restored, VerifyOptions{HashSlotCount: slots, Mode: mode})
		if err != nil || !report.Equal {
			t.Fatalf("VerifyStores(%s) = %+v, err = %v", mode, report, err)
		}
	}
}

func TestAgentGroupTransferValidationRejectsMalformedRows(t *testing.T) {
	t.Parallel()
	badPolicies := []string{
		`{"hash_slot":0,"channel_id":"","channel_type":12,"max_consecutive_agent_turns":8,"max_hop_depth":6}`,
		`{"hash_slot":0,"channel_id":"ag1","channel_type":2,"max_consecutive_agent_turns":8,"max_hop_depth":6}`,
		`{"hash_slot":0,"channel_id":"ag1","channel_type":12,"max_consecutive_agent_turns":0,"max_hop_depth":6}`,
		`{"hash_slot":0,"channel_id":"ag1","channel_type":12,"max_consecutive_agent_turns":65,"max_hop_depth":6}`,
		`{"hash_slot":0,"channel_id":"ag1","channel_type":12,"max_consecutive_agent_turns":8,"max_hop_depth":65}`,
	}
	for _, raw := range badPolicies {
		if _, err := decodeRecord(FileKindMetaAgentGroupPolicies, []byte(raw)); err == nil {
			t.Fatalf("decodeRecord(policy) unexpectedly accepted %s", raw)
		}
	}
	badMembers := []string{
		`{"hash_slot":0,"channel_id":"","channel_type":12,"uid":"u1","actor_kind":0,"wake_mode":0}`,
		`{"hash_slot":0,"channel_id":"ag1","channel_type":12,"uid":"","actor_kind":0,"wake_mode":0}`,
		`{"hash_slot":0,"channel_id":"ag1","channel_type":2,"uid":"u1","actor_kind":0,"wake_mode":0}`,
		`{"hash_slot":0,"channel_id":"ag1","channel_type":12,"uid":"u1","actor_kind":2,"wake_mode":0}`,
		`{"hash_slot":0,"channel_id":"ag1","channel_type":12,"uid":"u1","actor_kind":0,"wake_mode":2}`,
	}
	for _, raw := range badMembers {
		if _, err := decodeRecord(FileKindMetaAgentGroupMembers, []byte(raw)); err == nil {
			t.Fatalf("decodeRecord(member) unexpectedly accepted %s", raw)
		}
	}
}
