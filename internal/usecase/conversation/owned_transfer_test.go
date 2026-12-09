package conversation

import (
	"context"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

type ownedHydratorStub struct {
	lastPayloadPtr *byte
}

func (h *ownedHydratorStub) HydrateConversationHeads(context.Context, string, []metadb.UserChannelMembership, ...uint64) ([]HydrationResult, error) {
	return nil, nil
}

func (h *ownedHydratorStub) HydratePersistedConversationHeads(ctx context.Context, uid string, rows []metadb.UserChannelMembership) ([]HydrationResult, error) {
	return h.HydrateOwnedPersistedConversationHeads(ctx, uid, rows)
}

func (h *ownedHydratorStub) HydrateOwnedPersistedConversationHeads(_ context.Context, _ string, rows []metadb.UserChannelMembership) ([]HydrationResult, error) {
	out := make([]HydrationResult, len(rows))
	for i, row := range rows {
		payload := []byte("owned-head-payload")
		if i == 0 {
			h.lastPayloadPtr = &payload[0]
		}
		out[i] = HydrationResult{
			Key:            ConversationKey{ChannelID: row.ChannelID, ChannelType: row.ChannelType},
			Outcome:        HydrationOK,
			ReadThroughSeq: 10,
			LastMessage:    &LastMessage{MessageID: 10, MessageSeq: 10, Payload: payload},
		}
	}
	return out, nil
}

type ownedLegacyReaderStub struct {
	lastPayloadPtr *byte
}

func (r *ownedLegacyReaderStub) ReadLegacyMessagesBatch(ctx context.Context, uid string, queries []LegacyMessageQuery) ([]LegacyMessageReadResult, error) {
	return r.ReadOwnedLegacyMessagesBatch(ctx, uid, queries)
}

func (r *ownedLegacyReaderStub) ReadOwnedLegacyMessagesBatch(_ context.Context, _ string, queries []LegacyMessageQuery) ([]LegacyMessageReadResult, error) {
	out := make([]LegacyMessageReadResult, len(queries))
	for i, q := range queries {
		payload := []byte("owned-recent-payload")
		if i == 0 {
			r.lastPayloadPtr = &payload[0]
		}
		out[i] = LegacyMessageReadResult{
			ChannelID:   q.ChannelID,
			ChannelType: q.ChannelType,
			Messages: []LegacyRecentMessage{{
				MessageID:   10,
				MessageSeq:  10,
				ChannelID:   q.ChannelID,
				ChannelType: q.ChannelType,
				Timestamp:   1700000000,
				Payload:     payload,
			}},
		}
	}
	return out, nil
}

func TestOwnedHeadHydratorAndLegacyReaderTransferPayloadsWithoutExtraCopy(t *testing.T) {
	dir := &membershipDirectoryStore{
		rows: []metadb.UserChannelMembership{
			{UID: "u1", ChannelID: "g1", ChannelType: 2, JoinSeq: 1, ActivatedAt: 100},
		},
		done: true,
	}
	hydrator := &ownedHydratorStub{}
	reader := &ownedLegacyReaderStub{}
	app := New(Options{Directory: dir, Hydrator: hydrator, LegacyMessages: reader})

	listRes, err := app.List(context.Background(), ListRequest{UID: "u1", Limit: 10})
	if err != nil {
		t.Fatalf("List(): %v", err)
	}
	if len(listRes.Items) != 1 || listRes.Items[0].LastMessage == nil {
		t.Fatalf("unexpected list result: %+v", listRes)
	}
	if &listRes.Items[0].LastMessage.Payload[0] != hydrator.lastPayloadPtr {
		t.Fatal("List() unnecessarily cloned payload returned by OwnedHeadHydrator")
	}

	syncRes, err := app.SyncLegacy(context.Background(), LegacySyncRequest{UID: "u1", MessageCount: 1})
	if err != nil {
		t.Fatalf("SyncLegacy(): %v", err)
	}
	if len(syncRes.Items) != 1 || len(syncRes.Items[0].Recents) != 1 {
		t.Fatalf("unexpected sync result: %+v", syncRes)
	}
	if &syncRes.Items[0].Recents[0].Payload[0] != reader.lastPayloadPtr {
		t.Fatal("SyncLegacy() unnecessarily cloned payload returned by OwnedLegacyMessageReader")
	}
}
