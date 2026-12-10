package app

import (
	"context"
	"testing"

	conversationusecase "github.com/WuKongIM/WuKongIM/internal/usecase/conversation"
	messageusecase "github.com/WuKongIM/WuKongIM/internal/usecase/message"
)

func TestConversationLegacyMessageReaderMultiChannelSliceIsolation(t *testing.T) {
	source := legacyConversationMessageBatchReader{messages: []messageusecase.SyncedMessage{
		{MessageID: 1, MessageSeq: 1, ChannelID: "g1", ChannelType: 2, ClientMsgNo: "c1", Payload: []byte("p1")},
		{MessageID: 2, MessageSeq: 2, ChannelID: "g1", ChannelType: 2, ClientMsgNo: "c2", Payload: []byte("p2")},
	}}
	reader := conversationLegacyMessageReader{messages: messageusecase.New(messageusecase.Options{
		Reader: source, PersistedReader: source, Memberships: legacyConversationMembership{},
	})}
	queries := []conversationusecase.LegacyMessageQuery{
		{ChannelID: "g1", ChannelType: 2, Limit: 2},
		{ChannelID: "g2", ChannelType: 2, Limit: 2},
		{ChannelID: "g3", ChannelType: 2, Limit: 2},
	}
	got, err := reader.ReadOwnedLegacyMessagesBatch(context.Background(), "u1", queries)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || len(got[0].Messages) != 2 || len(got[1].Messages) != 2 || len(got[2].Messages) != 2 {
		t.Fatalf("unexpected batch lengths: %+v", got)
	}
	// Prove 3-index isolation across contiguous slab slices.
	got[0].Messages = append(got[0].Messages, conversationusecase.LegacyRecentMessage{MessageID: 999, ClientMsgNo: "clobber"})
	if got[1].Messages[0].MessageID != 1 || got[1].Messages[0].ClientMsgNo != "c1" {
		t.Fatalf("append on channel 0 corrupted channel 1: %+v", got[1].Messages[0])
	}
}
