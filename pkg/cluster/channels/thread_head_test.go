package channels

import (
	"context"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/stretchr/testify/require"
)

func TestPersistedThreadHeadSkipsSenderLookupToPreserveRecoveryBarrierCounts(t *testing.T) {
	id := ch.ChannelID{ID: "t1/2/10/ZzE", Type: 13}
	factory := channelstore.NewMemoryFactory()
	store, err := factory.ChannelStore(ch.ChannelKeyForID(id), id)
	require.NoError(t, err)
	_, err = store.AppendLeader(context.Background(), channelstore.AppendLeaderRequest{
		Records: []ch.Record{
			{ID: 101, FromUID: "alice", Payload: []byte("reply-1")},
			{ID: 102, FromUID: "", SyncOnce: true, Payload: []byte("barrier")},
			{ID: 103, FromUID: "alice", Payload: []byte("reply-2")},
		},
	})
	require.NoError(t, err)
	require.NoError(t, store.Close())

	meta := ch.Meta{
		ID:          id,
		Epoch:       1,
		LeaderEpoch: 1,
		Leader:      1,
		Replicas:    []ch.NodeID{1},
		ISR:         []ch.NodeID{1},
		MinISR:      1,
		Status:      ch.StatusActive,
	}
	svc, err := NewService(Config{
		Runtime:    &fakeRuntime{},
		LocalNode:  1,
		MetaSource: NewStaticMetaSource([]ch.Meta{meta}),
		Store:      factory,
	})
	require.NoError(t, err)

	heads, err := svc.ReadPersistedConversationHeads(context.Background(), []ch.ChannelID{id}, "alice")
	require.NoError(t, err)
	require.Len(t, heads, 1)
	require.NoError(t, heads[0].Err)
	require.Equal(t, uint64(3), heads[0].Head.ReadThroughSeq)
	require.Equal(t, uint64(0), heads[0].Head.CurrentUserLastSendSeq)
	require.Equal(t, uint64(1), heads[0].Head.NonBusinessUnread)
	require.True(t, heads[0].Head.Found)
	require.Equal(t, uint64(3), heads[0].Head.Message.MessageSeq)
}
