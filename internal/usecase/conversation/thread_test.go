package conversation

import (
	"context"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/stretchr/testify/require"
)

type threadTestDir struct {
	rows []metadb.UserChannelMembership
}

func (d *threadTestDir) ListUserChannelMembershipPage(_ context.Context, _ string, _ metadb.UserChannelMembershipCursor, _ int) ([]metadb.UserChannelMembership, metadb.UserChannelMembershipCursor, bool, error) {
	return d.rows, metadb.UserChannelMembershipCursor{}, true, nil
}

type threadTestHydrator struct {
	seen []ConversationKey
}

func (h *threadTestHydrator) HydratePersistedConversationHeads(_ context.Context, _ string, rows []metadb.UserChannelMembership) ([]HydrationResult, error) {
	out := make([]HydrationResult, len(rows))
	for i, r := range rows {
		key := ConversationKey{ChannelID: r.ChannelID, ChannelType: r.ChannelType}
		h.seen = append(h.seen, key)
		out[i] = HydrationResult{
			Key:            key,
			Outcome:        HydrationOK,
			ReadThroughSeq: 1,
			LastMessage:    &LastMessage{MessageID: 10, MessageSeq: 1, Payload: []byte("ok")},
		}
	}
	return out, nil
}

func (h *threadTestHydrator) HydrateConversationHeads(ctx context.Context, uid string, rows []metadb.UserChannelMembership, _ ...uint64) ([]HydrationResult, error) {
	return h.HydratePersistedConversationHeads(ctx, uid, rows)
}

type noopLegacyMsgReaderForThreadTest struct{}

func (noopLegacyMsgReaderForThreadTest) ReadLegacyMessagesBatch(_ context.Context, _ string, qs []LegacyMessageQuery) ([]LegacyMessageReadResult, error) {
	out := make([]LegacyMessageReadResult, len(qs))
	for i, q := range qs {
		out[i] = LegacyMessageReadResult{
			ChannelID:   q.ChannelID,
			ChannelType: q.ChannelType,
			Messages:    []LegacyRecentMessage{{ChannelID: q.ChannelID, ChannelType: q.ChannelType, MessageID: 10, MessageSeq: 1}},
		}
	}
	return out, nil
}

func TestConversationRejectsAndFiltersThreadChannels(t *testing.T) {
	ctx := context.Background()
	dir := &threadTestDir{
		rows: []metadb.UserChannelMembership{
			{ChannelID: "t1/2/100/ZzE", ChannelType: channelTypeThread},
			{ChannelID: "g1", ChannelType: 2},
		},
	}
	hydrator := &threadTestHydrator{}
	app := New(Options{
		Directory:      dir,
		Hydrator:       hydrator,
		LegacyMessages: noopLegacyMsgReaderForThreadTest{},
	})

	// 1. All unread/conversation mutations reject ChannelTypeThread.
	require.Error(t, app.ClearUnread(ctx, ClearUnreadCommand{UID: "u1", ChannelID: "t1/2/100/ZzE", ChannelType: channelTypeThread}))
	require.Error(t, app.SetUnread(ctx, SetUnreadCommand{UID: "u1", ChannelID: "t1/2/100/ZzE", ChannelType: channelTypeThread, Unread: 0}))
	require.Error(t, app.DeleteConversation(ctx, DeleteConversationCommand{UID: "u1", ChannelID: "t1/2/100/ZzE", ChannelType: channelTypeThread}))
	require.Error(t, app.ActivateConversation(ctx, ActivateConversationCommand{UID: "u1", ChannelID: "t1/2/100/ZzE", ChannelType: channelTypeThread}))

	// 2. /conversation/list defensively drops any thread row before hydration.
	listRes, err := app.List(ctx, ListRequest{UID: "u1"})
	require.NoError(t, err)
	require.Len(t, listRes.Items, 1)
	require.Equal(t, "g1", listRes.Items[0].ChannelID)
	require.Len(t, hydrator.seen, 1)

	// 3. /conversation/sync defensively filters thread rows and ignores thread cursors.
	syncRes, err := app.SyncLegacy(ctx, LegacySyncRequest{
		UID:          "u1",
		MessageCount: 5,
		ClientLastMessageSeqs: []LegacyConversationCursor{
			{ChannelID: "t1/2/100/ZzE", ChannelType: channelTypeThread, LastMessageSeq: 1},
		},
	})
	require.NoError(t, err)
	require.Len(t, syncRes.Items, 1)
	require.Equal(t, "g1", syncRes.Items[0].ChannelID)
	require.Contains(t, legacyConversationCursorMap([]LegacyConversationCursor{
		{ChannelID: "g1", ChannelType: 2, LastMessageSeq: 3},
		{ChannelID: "t1/2/100/ZzE", ChannelType: channelTypeThread, LastMessageSeq: 9},
	}), ConversationKey{ChannelID: "g1", ChannelType: 2})
	require.NotContains(t, legacyConversationCursorMap([]LegacyConversationCursor{
		{ChannelID: "t1/2/100/ZzE", ChannelType: channelTypeThread, LastMessageSeq: 9},
	}), ConversationKey{ChannelID: "t1/2/100/ZzE", ChannelType: int64(channelTypeThread)})
}
