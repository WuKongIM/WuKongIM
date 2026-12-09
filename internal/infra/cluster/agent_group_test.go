package cluster

import (
	"bytes"
	"context"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/usecase/message"
	channelruntime "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
)

func TestChannelIdempotencyStoreChecksPayloadWhenStoredHasAgentRoutingAndQueryNil(t *testing.T) {
	storedMeta, err := publication.EncodeAgentRouting(publication.AgentRouting{HopDepth: 3})
	if err != nil {
		t.Fatal(err)
	}
	node := &recordingIdempotencyNode{
		hit: channelstore.IdempotencyHit{
			Message: channelruntime.Message{
				MessageID:           77,
				MessageSeq:          9,
				FromUID:             "agent:1",
				ClientMsgNo:         "c-retry-1",
				Payload:             []byte("original-payload"),
				PublicationMetadata: storedMeta,
			},
			PayloadHash: idempotencyTestHash([]byte("original-payload")),
		},
		ok: true,
	}
	store := NewChannelIdempotencyStore(node)

	// Query with nil PublicationMetadata and DIFFERENT payload (forcing same hash=0 to isolate exact payload check):
	// must NOT hit when stored record carries PublicationMetadata!
	_, ok, err := store.LookupSend(context.Background(), channelappend.IdempotencyQuery{
		FromUID:     "agent:1",
		ClientMsgNo: "c-retry-1",
		ChannelID:   "mission-1",
		ChannelType: 12,
		PayloadHash: 0,
		Payload:     []byte("tampered-payload"),
	})
	if err != nil {
		t.Fatalf("LookupSend(tampered) error = %v", err)
	}
	if ok {
		t.Fatal("LookupSend(tampered with nil query meta vs stored SourceAgentGroup) hit=true, want false")
	}

	// Query with nil PublicationMetadata and MATCHING payload MUST hit!
	res, ok, err := store.LookupSend(context.Background(), channelappend.IdempotencyQuery{
		FromUID:     "agent:1",
		ClientMsgNo: "c-retry-1",
		ChannelID:   "mission-1",
		ChannelType: 12,
		PayloadHash: idempotencyTestHash([]byte("original-payload")),
		Payload:     []byte("original-payload"),
	})
	if err != nil || !ok || res.MessageID != 77 || res.MessageSeq != 9 {
		t.Fatalf("LookupSend(matching nil query meta) = (%+v, %v, %v), want hit 77/9", res, ok, err)
	}
}

func TestMessageReaderAndEventStorePropagateAgentGroupFields(t *testing.T) {
	metaBytes, err := publication.EncodeAgentRouting(publication.AgentRouting{WakeUIDs: []string{"agent:2"}, HopDepth: 2})
	if err != nil {
		t.Fatal(err)
	}
	copied := committedMessagesFromChannel([]channelruntime.Message{{
		MessageID: 1, MessageSeq: 1, ChannelID: "m1", ChannelType: 12,
		Payload: []byte("hi"), PublicationMetadata: metaBytes,
	}})
	if !bytes.Equal(copied[0].PublicationMetadata, metaBytes) {
		t.Fatalf("committedMessagesFromChannel lost PublicationMetadata: %x", copied[0].PublicationMetadata)
	}
	owned := ownedMessagesFromChannel([]channelruntime.Message{{
		MessageID: 1, MessageSeq: 1, ChannelID: "m1", ChannelType: 12,
		Payload: []byte("hi"), PublicationMetadata: metaBytes,
	}})
	if !bytes.Equal(owned[0].PublicationMetadata, metaBytes) {
		t.Fatalf("ownedMessagesFromChannel lost PublicationMetadata: %x", owned[0].PublicationMetadata)
	}

	ev := messageEventAppendResultFromMeta(metadb.MessageEventAppendResult{
		EventID: "fin-1", EventKey: metadb.EventKeyFinish, Mutated: true,
	})
	if !ev.Mutated {
		t.Fatal("messageEventAppendResultFromMeta lost Mutated=true")
	}
	if _, ok := permissionReadKindToProxy(message.PermissionReadAgentGroupMember); !ok {
		t.Fatal("permissionReadKindToProxy(PermissionReadAgentGroupMember) ok=false, want true")
	}
}
