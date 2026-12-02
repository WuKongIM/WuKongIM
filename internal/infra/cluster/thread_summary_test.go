package cluster

import (
	"context"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/usecase/message"
	channelruntime "github.com/WuKongIM/WuKongIM/pkg/channel"
	pkgcluster "github.com/WuKongIM/WuKongIM/pkg/cluster"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/channels"
	"github.com/stretchr/testify/require"
)

type stubThreadSummaryNode struct {
	gotIDs  []channelruntime.ChannelID
	gotUID  string
	gotLast bool
	out     []pkgcluster.ThreadSummaryHeadResult
	err     error
}

func (s *stubThreadSummaryNode) ReadChannelPersistedThreadSummaries(_ context.Context, ids []channelruntime.ChannelID, uid string, includeLast bool) ([]pkgcluster.ThreadSummaryHeadResult, error) {
	s.gotIDs = append([]channelruntime.ChannelID(nil), ids...)
	s.gotUID = uid
	s.gotLast = includeLast
	return s.out, s.err
}

func TestThreadSummaryReaderMapsMessagesAndErrors(t *testing.T) {
	node := &stubThreadSummaryNode{
		out: []pkgcluster.ThreadSummaryHeadResult{
			{Exists: false},
			{
				Exists:       true,
				ReplyCount:   3,
				LastReplySeq: 4,
				Head: channels.ConversationHead{
					Found: true,
					Message: channelruntime.Message{
						ChannelID:   "t1/2/101/ZzE",
						ChannelType: 13,
						MessageID:   9901,
						MessageSeq:  4,
						FromUID:     "alice",
						Payload:     []byte("hi"),
					},
				},
			},
		},
	}
	reader := NewThreadSummaryReader(node)
	got, err := reader.ReadThreadSummaries(context.Background(), []message.ChannelID{
		{ID: "t1/2/100/ZzE", Type: 13},
		{ID: "t1/2/101/ZzE", Type: 13},
	}, "alice", true)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.False(t, got[0].Exists)
	require.True(t, got[1].Exists)
	require.Equal(t, uint64(3), got[1].ReplyCount)
	require.Equal(t, uint64(4), got[1].LastReplySeq)
	require.NotNil(t, got[1].LastReply)
	require.Equal(t, uint64(9901), got[1].LastReply.MessageID)
	require.Equal(t, []byte("hi"), got[1].LastReply.Payload)
}
