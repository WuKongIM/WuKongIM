package cluster

import (
	"context"
	"testing"

	conversationusecase "github.com/WuKongIM/WuKongIM/internal/usecase/conversation"
	channelruntime "github.com/WuKongIM/WuKongIM/pkg/channel"
	clusterchannels "github.com/WuKongIM/WuKongIM/pkg/cluster/channels"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/stretchr/testify/require"
)

func TestConversationStoreImplementsOwnedHeadHydratorAndIsolatesFakeNode(t *testing.T) {
	node := &conversationNodeFake{
		heads: []clusterchannels.ConversationHeadResult{
			{Head: clusterchannels.ConversationHead{
				ReadThroughSeq: 5, Found: true,
				Message: channelruntime.Message{MessageID: 5, MessageSeq: 5, Payload: []byte("fake-buf")},
			}},
			{Head: clusterchannels.ConversationHead{
				ReadThroughSeq: 6, Found: true,
				Message: channelruntime.Message{MessageID: 6, MessageSeq: 6, Payload: []byte("fake-buf-2")},
			}},
		},
	}
	store := NewConversationStore(node)
	owned, ok := any(store).(conversationusecase.OwnedHeadHydrator)
	require.True(t, ok, "ConversationStore must implement OwnedHeadHydrator")

	rows := []metadb.UserChannelMembership{
		{UID: "u1", ChannelID: "g1", ChannelType: 2},
		{UID: "u1", ChannelID: "g2", ChannelType: 2},
	}
	res, err := owned.HydrateOwnedPersistedConversationHeads(context.Background(), "u1", rows)
	require.NoError(t, err)
	require.Len(t, res, 2)
	require.Equal(t, []byte("fake-buf"), res[0].LastMessage.Payload)
	// Fake nodes are not *pkgcluster.Node, so defensive copy still protects fake backing slices.
	res[0].LastMessage.Payload[0] = 'Z'
	require.Equal(t, []byte("fake-buf"), node.heads[0].Head.Message.Payload)
}
