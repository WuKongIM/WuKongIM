package cluster

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/channels"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/routing"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	slotproxy "github.com/WuKongIM/WuKongIM/pkg/slot/proxy"
	"github.com/stretchr/testify/require"
)

type localBarrierCluster struct{ *Node }

func (localBarrierCluster) ReadSlotBarrier(context.Context, multiraft.SlotID) error { return nil }

func localThreadIDForSlot0(t *testing.T, rootID uint64) string {
	t.Helper()
	for i := 0; i < 100_000; i++ {
		parent := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("g-%d", i)))
		id := fmt.Sprintf("t1/2/%d/%s", rootID, parent)
		if routing.HashSlotForKey(id, 4) == 0 {
			return id
		}
	}
	t.Fatalf("no thread id found for hash slot 0 (root=%d)", rootID)
	return ""
}

func TestNodeReadChannelPersistedThreadSummaries(t *testing.T) {
	ctx := context.Background()
	n, db := newLocalMetadataScanNode(t)
	n.defaultSlotProxy = slotproxy.NewChannelMetadataStore(localBarrierCluster{n}, db)

	factory := channelstore.NewMemoryFactory()
	svc, err := channels.NewService(channels.Config{
		Runtime:   unusedConversationRuntime{},
		LocalNode: 1,
		Store:     factory,
	})
	require.NoError(t, err)
	n.channels = svc
	n.defaultChannels = true

	absentID := ch.ChannelID{ID: localThreadIDForSlot0(t, 100), Type: 13}
	deletedID := ch.ChannelID{ID: localThreadIDForSlot0(t, 101), Type: 13}
	barrierOnlyID := ch.ChannelID{ID: localThreadIDForSlot0(t, 102), Type: 13}
	activeID := ch.ChannelID{ID: localThreadIDForSlot0(t, 103), Type: 13}

	for _, id := range []ch.ChannelID{deletedID, barrierOnlyID, activeID} {
		shard := db.ForHashSlot(n.HashSlotForKey(id.ID))
		status := uint8(2)
		if id == deletedID {
			status = 3
		}
		require.NoError(t, shard.UpsertChannelRuntimeMeta(ctx, metadb.ChannelRuntimeMeta{
			ChannelID:       id.ID,
			ChannelType:     int64(id.Type),
			Leader:          1,
			ChannelEpoch:    1,
			LeaderEpoch:     1,
			RouteGeneration: 1,
			Replicas:        []uint64{1},
			ISR:             []uint64{1},
			MinISR:          1,
			Status:          status,
		}))
	}

	// Barrier-only thread: only a SyncOnce recovery barrier exists.
	barrierStore, err := factory.ChannelStore(ch.ChannelKeyForID(barrierOnlyID), barrierOnlyID)
	require.NoError(t, err)
	_, err = barrierStore.AppendLeader(ctx, channelstore.AppendLeaderRequest{
		Records: []ch.Record{{ID: 9001, SyncOnce: true, Payload: []byte("barrier")}},
	})
	require.NoError(t, err)
	require.NoError(t, barrierStore.Close())

	// Active thread: 2 ordinary replies (from alice) + 1 trailing recovery barrier.
	activeStore, err := factory.ChannelStore(ch.ChannelKeyForID(activeID), activeID)
	require.NoError(t, err)
	_, err = activeStore.AppendLeader(ctx, channelstore.AppendLeaderRequest{
		Records: []ch.Record{
			{ID: 9101, FromUID: "alice", Payload: []byte("reply-1")},
			{ID: 9102, FromUID: "alice", Payload: []byte("reply-2")},
			{ID: 9103, SyncOnce: true, Payload: []byte("barrier")},
		},
	})
	require.NoError(t, err)
	require.NoError(t, activeStore.Close())

	// Add an edit for message 9102 in meta.
	activeSlot := uint16(n.HashSlotForKey(activeID.ID))
	wb := db.NewWriteBatch()
	initRes, err := wb.ApplyMessageUpdate(activeSlot, metadb.MessageUpdateMutation{
		Op: "init", ChannelID: activeID.ID, ChannelType: int64(activeID.Type), Generation: "gen1",
	})
	require.NoError(t, err)
	updRes, err := wb.ApplyMessageUpdate(activeSlot, metadb.MessageUpdateMutation{
		Op: "update", ChannelID: activeID.ID, ChannelType: int64(activeID.Type),
		Generation: "gen1", MessageID: 9102, MessageSeq: 2, ExpectedVersion: 0,
		ExpectedChannelEpoch: 1, ExpectedRouteGeneration: 1,
		RequestID: "req-1", Digest: strings.Repeat("a", 64), Payload: []byte("reply-2-edited"), UpdatedAtMS: 123456,
	})
	require.NoError(t, err)
	require.NoError(t, wb.Commit())
	require.NoError(t, wb.Close())
	require.Equal(t, "ok", initRes.Status)
	require.Equal(t, "ok", updRes.Status)

	ids := []ch.ChannelID{absentID, deletedID, barrierOnlyID, activeID}

	// 1. includeLastReply=false: absent/deleted/barrier-only yield Exists=false, active yields ReplyCount=2, LastReplySeq=2, no message payload.
	got, err := n.ReadChannelPersistedThreadSummaries(ctx, ids, "alice", false)
	require.NoError(t, err)
	require.Len(t, got, 4)
	for i := 0; i < 3; i++ {
		require.NoError(t, got[i].Err, "index %d", i)
		require.False(t, got[i].Exists, "index %d", i)
		require.Zero(t, got[i].ReplyCount, "index %d", i)
	}
	require.NoError(t, got[3].Err)
	require.True(t, got[3].Exists)
	require.Equal(t, uint64(2), got[3].ReplyCount)
	require.Equal(t, uint64(2), got[3].LastReplySeq)
	require.False(t, got[3].Head.Found)
	require.Empty(t, got[3].Head.Message.Payload)

	// 2. includeLastReply=true: returns edited latest ordinary message (seq=2, not trailing barrier seq=3).
	gotWithLast, err := n.ReadChannelPersistedThreadSummaries(ctx, ids, "alice", true)
	require.NoError(t, err)
	require.Len(t, gotWithLast, 4)
	require.NoError(t, gotWithLast[3].Err)
	require.True(t, gotWithLast[3].Exists)
	require.Equal(t, uint64(2), gotWithLast[3].ReplyCount)
	require.Equal(t, uint64(2), gotWithLast[3].LastReplySeq)
	require.True(t, gotWithLast[3].Head.Found)
	require.Equal(t, uint64(9102), gotWithLast[3].Head.Message.MessageID)
	require.Equal(t, []byte("reply-2-edited"), gotWithLast[3].Head.Message.Payload)
}
