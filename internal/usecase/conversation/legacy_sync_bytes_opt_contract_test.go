package conversation

import (
	"context"
	"fmt"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

// TestLegacySyncSinglePageNoMutationAndFilteringContracts verifies that
// zero-copy candidate/selection fast paths never mutate directory-owned slices
// and preserve exact filtering, cursor override, and multi-page behavior.
func TestLegacySyncSinglePageNoMutationAndFilteringContracts(t *testing.T) {
	t.Run("sorted_single_page_all_preferred_does_not_mutate_store_slice", func(t *testing.T) {
		rows := make([]metadb.UserChannelMembership, 200)
		heads := make(map[ConversationKey]HydrationResult, 200)
		for i := range rows {
			cid := fmt.Sprintf("g-%04d", i)
			rows[i] = metadb.UserChannelMembership{
				UID: "u1", ChannelID: cid, ChannelType: 2, ActivatedAt: int64(5000 - i),
			}
			heads[ConversationKey{ChannelID: cid, ChannelType: 2}] = HydrationResult{
				Outcome:     HydrationOK,
				LastMessage: &LastMessage{MessageID: uint64(i + 1), MessageSeq: 3, ServerTimestampMS: int64(5000-i) * 1000},
			}
		}
		origSnapshot := append([]metadb.UserChannelMembership(nil), rows...)
		app := New(Options{
			Directory:      &staticDirectoryStore{rows: rows},
			Hydrator:       &staticHeadHydrator{heads: heads},
			LegacyMessages: &staticLegacyMessageReader{},
		})

		res, err := app.SyncLegacy(context.Background(), LegacySyncRequest{
			UID: "u1", MessageCount: 3, Page: 1, PageSize: 200,
		})
		if err != nil {
			t.Fatalf("SyncLegacy: %v", err)
		}
		if len(res.Items) != 200 {
			t.Fatalf("len(Items) = %d, want 200", len(res.Items))
		}
		for i := range rows {
			if rows[i] != origSnapshot[i] {
				t.Fatalf("store row[%d] mutated: got=%+v want=%+v", i, rows[i], origSnapshot[i])
			}
		}
	})

	t.Run("unsorted_single_page_does_not_mutate_store_slice", func(t *testing.T) {
		rows := []metadb.UserChannelMembership{
			{UID: "u1", ChannelID: "g-b", ChannelType: 2, ActivatedAt: 10},
			{UID: "u1", ChannelID: "g-a", ChannelType: 2, ActivatedAt: 20},
		}
		origSnapshot := append([]metadb.UserChannelMembership(nil), rows...)
		heads := map[ConversationKey]HydrationResult{
			{ChannelID: "g-a", ChannelType: 2}: {Outcome: HydrationOK, LastMessage: &LastMessage{MessageID: 1, MessageSeq: 1, ServerTimestampMS: 20_000}},
			{ChannelID: "g-b", ChannelType: 2}: {Outcome: HydrationOK, LastMessage: &LastMessage{MessageID: 2, MessageSeq: 1, ServerTimestampMS: 10_000}},
		}
		app := New(Options{
			Directory:      &staticDirectoryStore{rows: rows},
			Hydrator:       &staticHeadHydrator{heads: heads},
			LegacyMessages: &staticLegacyMessageReader{},
		})
		res, err := app.SyncLegacy(context.Background(), LegacySyncRequest{
			UID: "u1", MessageCount: 3,
		})
		if err != nil {
			t.Fatalf("SyncLegacy: %v", err)
		}
		if len(res.Items) != 2 || res.Items[0].ChannelID != "g-a" || res.Items[1].ChannelID != "g-b" {
			t.Fatalf("unexpected order: %+v", res.Items)
		}
		for i := range rows {
			if rows[i] != origSnapshot[i] {
				t.Fatalf("unsorted store row[%d] mutated: got=%+v want=%+v", i, rows[i], origSnapshot[i])
			}
		}
	})

	t.Run("exclude_types_and_only_unread_with_client_cursor_override", func(t *testing.T) {
		rows := []metadb.UserChannelMembership{
			{UID: "u1", ChannelID: "g-excl", ChannelType: 2, ActivatedAt: 30, ReadSeq: 5},
			{UID: "u1", ChannelID: "g-override", ChannelType: 2, ActivatedAt: 20, ReadSeq: 5},
			{UID: "u1", ChannelID: "p-unread", ChannelType: 1, ActivatedAt: 10, ReadSeq: 1},
		}
		heads := map[ConversationKey]HydrationResult{
			{ChannelID: "g-excl", ChannelType: 2}:     {Outcome: HydrationOK, ReadThroughSeq: 5, LastMessage: &LastMessage{MessageID: 1, MessageSeq: 5, ServerTimestampMS: 30_000}},
			{ChannelID: "g-override", ChannelType: 2}: {Outcome: HydrationOK, ReadThroughSeq: 5, LastMessage: &LastMessage{MessageID: 2, MessageSeq: 5, ServerTimestampMS: 20_000}},
			{ChannelID: "p-unread", ChannelType: 1}:   {Outcome: HydrationOK, ReadThroughSeq: 3, LastMessage: &LastMessage{MessageID: 3, MessageSeq: 3, ServerTimestampMS: 10_000}},
		}
		app := New(Options{
			Directory:      &staticDirectoryStore{rows: rows},
			Hydrator:       &staticHeadHydrator{heads: heads},
			LegacyMessages: &staticLegacyMessageReader{},
		})
		res, err := app.SyncLegacy(context.Background(), LegacySyncRequest{
			UID:                 "u1",
			MessageCount:        3,
			OnlyUnread:          true,
			ExcludeChannelTypes: []uint8{2},
			ClientLastMessageSeqs: []LegacyConversationCursor{
				{ChannelID: "g-override", ChannelType: 2, LastMessageSeq: 2},
			},
		})
		if err != nil {
			t.Fatalf("SyncLegacy: %v", err)
		}
		if len(res.Items) != 2 || res.Items[0].ChannelID != "g-override" || res.Items[1].ChannelID != "p-unread" {
			t.Fatalf("filtered items = %+v, want [g-override, p-unread]", res.Items)
		}
	})
}
