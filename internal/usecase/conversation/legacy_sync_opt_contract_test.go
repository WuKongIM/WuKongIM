package conversation

import (
	"context"
	"fmt"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

// TestLegacySyncCandidateSortingAndEmptyMaps verifies lazy fallback/map paths
// preserve exact activation, zero-activation person-priority, and tie-break order.
func TestLegacySyncCandidateSortingAndEmptyMaps(t *testing.T) {
	// Mix of pre-sorted active rows, out-of-order active rows, zero-activation groups,
	// and zero-activation persons (which must precede zero-activation groups).
	rows := []metadb.UserChannelMembership{
		{UID: "u1", ChannelID: "g-zero-b", ChannelType: 2, ActivatedAt: 0},
		{UID: "u1", ChannelID: "g-active-10", ChannelType: 2, ActivatedAt: 10},
		{UID: "u1", ChannelID: "p-zero-b", ChannelType: 1, ActivatedAt: 0},
		{UID: "u1", ChannelID: "g-active-20", ChannelType: 2, ActivatedAt: 20},
		{UID: "u1", ChannelID: "p-zero-a", ChannelType: 1, ActivatedAt: 0},
		{UID: "u1", ChannelID: "g-zero-a", ChannelType: 2, ActivatedAt: 0},
		{UID: "u1", ChannelID: "thread-skip", ChannelType: channelTypeThread, ActivatedAt: 999},
	}
	dir := &staticDirectoryStore{rows: rows}
	hyd := &staticHeadHydrator{heads: map[ConversationKey]HydrationResult{
		{ChannelID: "g-active-20", ChannelType: 2}: {Outcome: HydrationOK, LastMessage: &LastMessage{MessageID: 1, MessageSeq: 5, ServerTimestampMS: 20_000}},
		{ChannelID: "g-active-10", ChannelType: 2}: {Outcome: HydrationOK, LastMessage: &LastMessage{MessageID: 2, MessageSeq: 4, ServerTimestampMS: 10_000}},
		{ChannelID: "p-zero-a", ChannelType: 1}:    {Outcome: HydrationOK, LastMessage: &LastMessage{MessageID: 3, MessageSeq: 1, ServerTimestampMS: 1_000}},
		{ChannelID: "p-zero-b", ChannelType: 1}:    {Outcome: HydrationOK, LastMessage: &LastMessage{MessageID: 4, MessageSeq: 1, ServerTimestampMS: 1_000}},
		{ChannelID: "g-zero-a", ChannelType: 2}:    {Outcome: HydrationOK, LastMessage: &LastMessage{MessageID: 5, MessageSeq: 1, ServerTimestampMS: 1_000}},
		{ChannelID: "g-zero-b", ChannelType: 2}:    {Outcome: HydrationOK, LastMessage: &LastMessage{MessageID: 6, MessageSeq: 1, ServerTimestampMS: 1_000}},
	}}
	legacyReader := &staticLegacyMessageReader{}
	app := New(Options{Directory: dir, Hydrator: hyd, LegacyMessages: legacyReader})

	// Empty ClientLastMessageSeqs & ExcludeChannelTypes must not panic or skip items.
	res, err := app.SyncLegacy(context.Background(), LegacySyncRequest{
		UID:          "u1",
		MessageCount: 5,
	})
	if err != nil {
		t.Fatalf("SyncLegacy: %v", err)
	}
	wantOrder := []string{"g-active-20", "g-active-10", "p-zero-a", "p-zero-b", "g-zero-a", "g-zero-b"}
	if len(res.Items) != len(wantOrder) {
		t.Fatalf("len(Items) = %d, want %d", len(res.Items), len(wantOrder))
	}
	for i, wantID := range wantOrder {
		if res.Items[i].ChannelID != wantID {
			t.Fatalf("item[%d] = %q, want %q", i, res.Items[i].ChannelID, wantID)
		}
	}
}

type staticDirectoryStore struct {
	rows []metadb.UserChannelMembership
}

func (s *staticDirectoryStore) SupportsMembershipDirectory() bool { return true }

func (s *staticDirectoryStore) ListUserChannelMembershipPage(_ context.Context, _ string, _ metadb.UserChannelMembershipCursor, limit int) ([]metadb.UserChannelMembership, metadb.UserChannelMembershipCursor, bool, error) {
	if limit > len(s.rows) {
		limit = len(s.rows)
	}
	return s.rows[:limit], metadb.UserChannelMembershipCursor{}, true, nil
}

type staticHeadHydrator struct {
	heads map[ConversationKey]HydrationResult
}

func (s *staticHeadHydrator) HydrateConversationHeads(_ context.Context, _ string, memberships []metadb.UserChannelMembership, _ ...uint64) ([]HydrationResult, error) {
	out := make([]HydrationResult, len(memberships))
	for i, m := range memberships {
		k := ConversationKey{ChannelID: m.ChannelID, ChannelType: m.ChannelType}
		h := s.heads[k]
		h.Key = k
		out[i] = h
	}
	return out, nil
}

func (s *staticHeadHydrator) HydratePersistedConversationHeads(ctx context.Context, uid string, memberships []metadb.UserChannelMembership) ([]HydrationResult, error) {
	return s.HydrateConversationHeads(ctx, uid, memberships)
}

type staticLegacyMessageReader struct{}

func (s *staticLegacyMessageReader) ReadLegacyMessagesBatch(_ context.Context, _ string, queries []LegacyMessageQuery) ([]LegacyMessageReadResult, error) {
	out := make([]LegacyMessageReadResult, len(queries))
	for i, q := range queries {
		out[i] = LegacyMessageReadResult{
			ChannelID:   q.ChannelID,
			ChannelType: q.ChannelType,
			Messages: []LegacyRecentMessage{{
				MessageID:   uint64(i + 1),
				MessageSeq:  1,
				ChannelID:   q.ChannelID,
				ChannelType: q.ChannelType,
				ClientMsgNo: fmt.Sprintf("cmn-%d", i+1),
				Timestamp:   1700000000,
				Payload:     []byte("hi"),
			}},
		}
	}
	return out, nil
}

func BenchmarkLegacySync100ActiveCandidates(b *testing.B) {
	rows := make([]metadb.UserChannelMembership, 100)
	heads := make(map[ConversationKey]HydrationResult, 100)
	for i := 0; i < 100; i++ {
		cid := fmt.Sprintf("g-%04d", i)
		rows[i] = metadb.UserChannelMembership{
			UID: "u1", ChannelID: cid, ChannelType: 2, ActivatedAt: int64(10000 - i),
		}
		heads[ConversationKey{ChannelID: cid, ChannelType: 2}] = HydrationResult{
			Outcome: HydrationOK,
			LastMessage: &LastMessage{
				MessageID: uint64(i + 1), MessageSeq: 10, ServerTimestampMS: int64(1700000000000 - i*1000),
			},
		}
	}
	app := New(Options{
		Directory:      &staticDirectoryStore{rows: rows},
		Hydrator:       &staticHeadHydrator{heads: heads},
		LegacyMessages: &staticLegacyMessageReader{},
	})
	req := LegacySyncRequest{UID: "u1", MessageCount: 5}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := app.SyncLegacy(context.Background(), req)
		if err != nil || len(res.Items) != 100 {
			b.Fatalf("SyncLegacy = (%d, %v)", len(res.Items), err)
		}
	}
}
