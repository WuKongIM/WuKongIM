package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	accessapi "github.com/WuKongIM/WuKongIM/internal/access/api"
	clusterinfra "github.com/WuKongIM/WuKongIM/internal/infra/cluster"
	channelruntime "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	pkgcluster "github.com/WuKongIM/WuKongIM/pkg/cluster"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/channels"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/pkg/wklog"
	"github.com/stretchr/testify/require"
)

type threadWiringNode struct {
	*messagePageCluster
}

var _ clusterinfra.ThreadSummaryNode = (*threadWiringNode)(nil)

func (n *threadWiringNode) ReadChannelCommittedBatch(ctx context.Context, reads []channels.CommittedRead) ([]channels.CommittedReadResult, error) {
	out := make([]channels.CommittedReadResult, len(reads))
	for i, r := range reads {
		if r.Request.MessageID != 0 {
			for _, m := range n.messages[metadb.ChannelKey{ChannelID: r.ChannelID.ID, ChannelType: int64(r.ChannelID.Type)}] {
				if m.MessageID == r.Request.MessageID {
					out[i].Read = channelstore.ReadCommittedResult{Messages: []channelruntime.Message{m}}
					break
				}
			}
			continue
		}
		res, err := n.messagePageCluster.ReadChannelCommittedBatch(ctx, []channels.CommittedRead{r})
		if err != nil {
			return nil, err
		}
		out[i] = res[0]
	}
	return out, nil
}

func (n *threadWiringNode) ReadChannelPersistedThreadSummaries(_ context.Context, ids []channelruntime.ChannelID, _ string, includeLast bool) ([]pkgcluster.ThreadSummaryHeadResult, error) {
	out := make([]pkgcluster.ThreadSummaryHeadResult, len(ids))
	for i, id := range ids {
		msgs := n.messages[metadb.ChannelKey{ChannelID: id.ID, ChannelType: int64(id.Type)}]
		if len(msgs) == 0 {
			continue
		}
		last := msgs[len(msgs)-1]
		out[i] = pkgcluster.ThreadSummaryHeadResult{
			Exists:       true,
			ReplyCount:   uint64(len(msgs)),
			LastReplySeq: last.MessageSeq,
		}
		if includeLast {
			out[i].Head = channels.ConversationHead{Found: true, Message: last}
		}
	}
	return out, nil
}

func TestAppWiringSupportsThreadSummariesRoute(t *testing.T) {
	threadID, err := channelid.EncodeThreadChannel(channelid.ThreadChannel{
		ParentChannelID: "g1", ParentChannelType: frame.ChannelTypeGroup, RootMessageID: 15,
	})
	require.NoError(t, err)

	base, _, _ := newMessagePageComposition(1)
	base.messages[metadb.ChannelKey{ChannelID: threadID, ChannelType: int64(frame.ChannelTypeThread)}] = []channelruntime.Message{
		{ChannelID: threadID, ChannelType: frame.ChannelTypeThread, MessageID: 701, MessageSeq: 1, FromUID: "u1", Payload: []byte("reply-1")},
	}
	node := &threadWiringNode{messagePageCluster: base}

	app := &App{cluster: node, logger: wklog.NewNop()}
	app.cfg.API.ListenAddr = "127.0.0.1:0"
	app.wireMessages()
	app.wireAPIMessageFacade()
	app.wireAPI()
	require.NotNil(t, app.api)
	srv, ok := app.api.(*accessapi.Server)
	require.True(t, ok)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/channel/thread/summaries", bytes.NewBufferString(`{"login_uid":"u1","channel_id":"g1","channel_type":2,"root_message_ids":["15"],"include_last_reply":1}`))
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var body struct {
		Summaries []struct {
			RootMessageID   string `json:"root_message_id"`
			ThreadChannelID string `json:"thread_channel_id"`
			ReplyCount      uint64 `json:"reply_count"`
			LastReply       *struct {
				MessageID int64 `json:"message_id"`
			} `json:"last_reply"`
		} `json:"summaries"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Summaries, 1)
	require.Equal(t, "15", body.Summaries[0].RootMessageID)
	require.Equal(t, threadID, body.Summaries[0].ThreadChannelID)
	require.Equal(t, uint64(1), body.Summaries[0].ReplyCount)
	require.NotNil(t, body.Summaries[0].LastReply)
	require.Equal(t, int64(701), body.Summaries[0].LastReply.MessageID)
}
