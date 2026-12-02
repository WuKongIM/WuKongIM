package cluster

import (
	"context"
	"errors"

	"github.com/WuKongIM/WuKongIM/internal/usecase/message"
	channelruntime "github.com/WuKongIM/WuKongIM/pkg/channel"
	pkgcluster "github.com/WuKongIM/WuKongIM/pkg/cluster"
)

// ThreadSummaryNode exposes non-activating persisted thread summary reads on cluster.Node.
type ThreadSummaryNode interface {
	ReadChannelPersistedThreadSummaries(ctx context.Context, ids []channelruntime.ChannelID, uid string, includeLastReply bool) ([]pkgcluster.ThreadSummaryHeadResult, error)
}

// ThreadSummaryReader adapts cluster thread summary reads to message.ThreadSummaryStore.
type ThreadSummaryReader struct {
	node ThreadSummaryNode
}

var _ message.ThreadSummaryStore = (*ThreadSummaryReader)(nil)

// NewThreadSummaryReader creates the cluster adapter for batch thread summaries.
func NewThreadSummaryReader(node ThreadSummaryNode) *ThreadSummaryReader {
	return &ThreadSummaryReader{node: node}
}

// ReadThreadSummaries delegates non-activating summary reads to cluster.Node.
func (r *ThreadSummaryReader) ReadThreadSummaries(ctx context.Context, ids []message.ChannelID, uid string, includeLastReply bool) ([]message.ThreadSummaryRecord, error) {
	if r == nil || r.node == nil {
		return nil, message.ErrThreadSummaryUnavailable
	}
	if len(ids) == 0 {
		return []message.ThreadSummaryRecord{}, nil
	}
	targets := make([]channelruntime.ChannelID, len(ids))
	for i, id := range ids {
		targets[i] = channelruntime.ChannelID{ID: id.ID, Type: id.Type}
	}
	raw, err := r.node.ReadChannelPersistedThreadSummaries(ctx, targets, uid, includeLastReply)
	if err != nil {
		return nil, mapAppendError(err)
	}
	if len(raw) != len(ids) {
		return nil, message.ErrSyncBatchResultMismatch
	}
	out := make([]message.ThreadSummaryRecord, len(raw))
	for i, item := range raw {
		if item.Err != nil {
			mapped := mapAppendError(item.Err)
			if errors.Is(mapped, message.ErrChannelNotFound) {
				continue
			}
			out[i].Err = mapped
			continue
		}
		if !item.Exists || item.ReplyCount == 0 {
			continue
		}
		var lastReply *message.SyncedMessage
		if includeLastReply && item.Head.Found {
			converted := committedMessagesFromChannel([]channelruntime.Message{item.Head.Message})
			if len(converted) == 1 {
				lastReply = &converted[0]
			}
		}
		out[i] = message.ThreadSummaryRecord{
			Exists:       true,
			ReplyCount:   item.ReplyCount,
			LastReplySeq: item.LastReplySeq,
			LastReply:    lastReply,
		}
	}
	return out, nil
}
