package meta

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMessageUpdateSupportsDerivedThreadChannelWithoutChannelRow(t *testing.T) {
	db, err := Open(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	ctx := context.Background()
	const slot uint16 = 7
	const threadID = "t1/2/103/ZzE"
	shard := db.ForHashSlot(slot)

	// Without TableIDChannel or TableIDChannelRuntimeMeta, init returns message_not_found.
	wb0 := db.NewWriteBatch()
	initMissing, err := wb0.ApplyMessageUpdate(slot, MessageUpdateMutation{
		Op: "init", ChannelID: threadID, ChannelType: channelTypeThread, Generation: "gen0",
	})
	require.NoError(t, err)
	require.NoError(t, wb0.Commit())
	require.NoError(t, wb0.Close())
	require.Equal(t, "message_not_found", initMissing.Status)

	// Create runtime metadata without a TableIDChannel row (as derived threads operate).
	require.NoError(t, shard.UpsertChannelRuntimeMeta(ctx, ChannelRuntimeMeta{
		ChannelID:       threadID,
		ChannelType:     channelTypeThread,
		ChannelEpoch:    1,
		LeaderEpoch:     1,
		RouteGeneration: 1,
		Leader:          1,
		MinISR:          1,
		Replicas:        []uint64{1},
		ISR:             []uint64{1},
		Status:          2,
	}))

	// init + update + progress + ack must succeed without a TableIDChannel row.
	wb1 := db.NewWriteBatch()
	initRes, err := wb1.ApplyMessageUpdate(slot, MessageUpdateMutation{
		Op: "init", ChannelID: threadID, ChannelType: channelTypeThread, Generation: "gen1", ReplicaSet: "1",
	})
	require.NoError(t, err)
	updRes, err := wb1.ApplyMessageUpdate(slot, MessageUpdateMutation{
		Op: "update", ChannelID: threadID, ChannelType: channelTypeThread,
		Generation: "gen1", ReplicaSet: "1",
		MessageID: 9102, MessageSeq: 2, ExpectedVersion: 0,
		ExpectedChannelEpoch: 1, ExpectedRouteGeneration: 1,
		RequestID: "req-1", Digest: strings.Repeat("a", 64), Payload: []byte("reply-2-edited"), UpdatedAtMS: 123456,
	})
	require.NoError(t, err)
	require.NoError(t, wb1.Commit())
	require.NoError(t, wb1.Close())
	require.Equal(t, "ok", initRes.Status)
	require.Equal(t, "ok", updRes.Status)

	// ReadMessageUpdates & ReadMessageUpdatesBatch must return the edit.
	page, err := shard.ReadMessageUpdates(ctx, MessageUpdateRead{
		ChannelID: threadID, ChannelType: channelTypeThread, IDs: []uint64{9102},
	})
	require.NoError(t, err)
	require.Len(t, page.Updates, 1)
	require.Equal(t, []byte("reply-2-edited"), page.Updates[0].Payload)

	pages, err := db.ReadMessageUpdatesBatch(ctx, []uint16{slot}, []MessageUpdateRead{{
		ChannelID: threadID, ChannelType: channelTypeThread, IDs: []uint64{9102},
	}})
	require.NoError(t, err)
	require.Len(t, pages, 1)
	require.Len(t, pages[0].Updates, 1)
	require.Equal(t, []byte("reply-2-edited"), pages[0].Updates[0].Payload)

	// Progress + ack must succeed without a TableIDChannel row.
	wb2 := db.NewWriteBatch()
	progRes, err := wb2.ApplyMessageUpdate(slot, MessageUpdateMutation{
		Op: "progress", ChannelID: threadID, ChannelType: channelTypeThread,
		Generation: "gen1", ReplicaSet: "1",
		MessageID: 9102, ExpectedVersion: 1, AfterUID: "u1", PreviousUID: "",
	})
	require.NoError(t, err)
	ackRes, err := wb2.ApplyMessageUpdate(slot, MessageUpdateMutation{
		Op: "ack", ChannelID: threadID, ChannelType: channelTypeThread,
		Generation: "gen1", ReplicaSet: "1",
		MessageID: 9102, ExpectedVersion: 1,
	})
	require.NoError(t, err)
	require.NoError(t, wb2.Commit())
	require.NoError(t, wb2.Close())
	require.Equal(t, "ok", progRes.Status)
	require.Equal(t, "ok", ackRes.Status)

	// Advance retention past seq 2 and prune.
	require.NoError(t, shard.UpsertChannelRuntimeMeta(ctx, ChannelRuntimeMeta{
		ChannelID:           threadID,
		ChannelType:         channelTypeThread,
		ChannelEpoch:        1,
		LeaderEpoch:         1,
		RouteGeneration:     2,
		Leader:              1,
		MinISR:              1,
		Replicas:            []uint64{1},
		ISR:                 []uint64{1},
		Status:              2,
		RetentionThroughSeq: 2,
	}))
	wb3 := db.NewWriteBatch()
	pruneRes, err := wb3.ApplyMessageUpdate(slot, MessageUpdateMutation{
		Op: "prune", ChannelID: threadID, ChannelType: channelTypeThread,
		Generation: "gen1", ReplicaSet: "1", MessageID: 9102,
	})
	require.NoError(t, err)
	require.NoError(t, wb3.Commit())
	require.NoError(t, wb3.Close())
	require.Equal(t, "ok", pruneRes.Status)

	afterPrune, err := shard.ReadMessageUpdates(ctx, MessageUpdateRead{
		ChannelID: threadID, ChannelType: channelTypeThread, IDs: []uint64{9102},
	})
	require.NoError(t, err)
	require.Empty(t, afterPrune.Updates)

	// Deleting runtime meta on a derived thread cleans up message_update_head and remaining spans.
	require.NoError(t, shard.DeleteChannelRuntimeMeta(ctx, threadID, channelTypeThread))
	afterDelete, err := shard.ReadMessageUpdates(ctx, MessageUpdateRead{
		ChannelID: threadID, ChannelType: channelTypeThread, Limit: 10,
	})
	require.NoError(t, err)
	require.Empty(t, afterDelete.Head.Generation)
	require.Empty(t, afterDelete.Updates)
}
