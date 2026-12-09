package fsm

import (
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

func TestMessageEventResultMutatedTLVPreserved(t *testing.T) {
	in := metadb.MessageEventAppendResult{
		ChannelID:   "mission-42",
		ChannelType: 12,
		ClientMsgNo: "msg-1",
		EventID:     "evt-finish-1",
		EventKey:    metadb.EventKeyFinish,
		MsgEventSeq: 3,
		Status:      metadb.EventStatusClosed,
		Mutated:     true,
		State: metadb.MessageEventState{
			ChannelID:       "mission-42",
			ChannelType:     12,
			ClientMsgNo:     "msg-1",
			EventKey:        metadb.EventKeyFinish,
			Status:          metadb.EventStatusClosed,
			LastMsgEventSeq: 3,
			LastEventID:     "evt-finish-1",
			LastEventType:   metadb.EventTypeStreamFinish,
			LastVisibility:  metadb.VisibilityPublic,
			SnapshotPayload: []byte(`{"snapshot":{"kind":"text","text":"ok"}}`),
		},
	}

	rawSingle := EncodeAppendMessageEventResult(in)
	gotSingle, err := DecodeAppendMessageEventResult(rawSingle)
	if err != nil {
		t.Fatalf("DecodeAppendMessageEventResult() error = %v", err)
	}
	if !gotSingle.Mutated {
		t.Fatal("single decoded Mutated = false, want true")
	}

	dup := in
	dup.Mutated = false
	rawBatch := EncodeAppendMessageEventResults([]metadb.MessageEventAppendResult{in, dup})
	gotBatch, err := DecodeAppendMessageEventResults(rawBatch)
	if err != nil {
		t.Fatalf("DecodeAppendMessageEventResults() error = %v", err)
	}
	if len(gotBatch) != 2 || !gotBatch[0].Mutated || gotBatch[1].Mutated {
		t.Fatalf("batch decoded Mutated = [%v, %v], want [true, false]", gotBatch[0].Mutated, gotBatch[1].Mutated)
	}
}

func TestAgentGroupFSMCommandsRoundTripAndRejectUnknownFields(t *testing.T) {
	rawUpsert, err := EncodeUpsertAgentGroupCommand(metadb.AgentGroupUpsertMutation{
		Channel: metadb.Channel{ChannelID: "mission-42", ChannelType: 12},
		Policy: &metadb.AgentGroupPolicy{
			ChannelID:                "mission-42",
			ChannelType:              12,
			MaxConsecutiveAgentTurns: 16,
			MaxHopDepth:              16,
		},
		Members: []metadb.AgentGroupMember{
			{ChannelID: "mission-42", ChannelType: 12, UID: "alice", ActorKind: metadb.AgentActorKindHuman},
		},
	})
	if err != nil {
		t.Fatalf("EncodeUpsertAgentGroupCommand() error = %v", err)
	}
	if _, err := decodeCommand(rawUpsert); err != nil {
		t.Fatalf("decodeCommand(upsert) error = %v", err)
	}

	// Reject unknown JSON fields in strict decoder.
	bad := append([]byte{commandVersion, cmdTypeUpsertAgentGroup}, []byte(`{"channel":{"ChannelID":"m1","ChannelType":12},"unknown_field":1}`)...)
	if _, err := decodeCommand(bad); err == nil {
		t.Fatal("decodeCommand(unknown field) = nil, want error")
	}
}
