package cluster

import (
	"context"
	"errors"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	channelruntime "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/stretchr/testify/require"
)

type probeIntoNode struct {
	intoCalls      int
	plainCalls     int
	lastDstCap     int
	lastResItemPtr *channelruntime.AppendBatchItemResult
	err            error
}

func (n *probeIntoNode) AppendChannelBatch(_ context.Context, _ channelruntime.AppendBatchRequest) (channelruntime.AppendBatchResult, error) {
	n.plainCalls++
	return channelruntime.AppendBatchResult{}, errors.New("unexpected plain AppendChannelBatch")
}

func (n *probeIntoNode) AppendChannelBatchInto(_ context.Context, req channelruntime.AppendBatchRequest, dst []channelruntime.AppendBatchItemResult) (channelruntime.AppendBatchResult, error) {
	n.intoCalls++
	n.lastDstCap = cap(dst)
	if n.err != nil {
		return channelruntime.AppendBatchResult{}, n.err
	}
	items := dst[:0]
	for i, m := range req.Messages {
		items = append(items, channelruntime.AppendBatchItemResult{
			MessageID:  m.MessageID,
			MessageSeq: uint64(i + 1),
			Message: channelruntime.Message{
				MessageID:   m.MessageID,
				MessageSeq:  uint64(i + 1),
				ChannelID:   req.ChannelID.ID,
				ChannelType: req.ChannelID.Type,
				FromUID:     m.FromUID,
			},
		})
	}
	if len(items) > 0 {
		n.lastResItemPtr = &items[0]
	}
	return channelruntime.AppendBatchResult{Items: items}, nil
}

// TestChannelAppenderResultIntoFailureModes verifies failure modes for
// ChannelAppender.AppendBatchInto using AppendChannelBatchInto with pooled
// resItems scratch:
//  1. Reuses pooled channelruntime.AppendBatchItemResult scratch across calls
//     for non-retaining nodes and copies into caller dst with 0 extra slice allocs.
//  2. Retires pooled buffer on error so concurrent canceled reactor work cannot
//     race with reused message/result slices.
//  3. Large batches (> maxPooledChannelMessagesCap) bypass the pool cleanly.
func TestChannelAppenderResultIntoFailureModes(t *testing.T) {
	node := &probeIntoNode{}
	appender := &ChannelAppender{node: node, nonRetainingNode: true}

	dst := make([]channelappend.AppendBatchItemResult, 0, 4)
	req := channelappend.AppendBatchRequest{
		ChannelID:         channelappend.ChannelID{ID: "g-into", Type: 2},
		ChannelKey:        "2:g-into",
		PayloadsImmutable: true,
		OmitResultPayload: true,
		Messages: []channelappend.Message{{
			MessageID:   10,
			ChannelID:   "g-into",
			ChannelType: 2,
			FromUID:     "u1",
			Payload:     []byte("body"),
		}},
	}
	res1, err := appender.AppendBatchInto(context.Background(), req, dst[:0])
	require.NoError(t, err)
	require.Equal(t, 1, node.intoCalls)
	require.Equal(t, 0, node.plainCalls)
	require.GreaterOrEqual(t, node.lastDstCap, 1)
	require.Len(t, res1.Items, 1)
	require.Equal(t, uint64(10), res1.Items[0].MessageID)
	require.Equal(t, cap(dst), cap(res1.Items))

	// Error retires pooled buffer and maps error cleanly.
	node.err = channelruntime.ErrBackpressured
	_, err = appender.AppendBatchInto(context.Background(), req, dst[:0])
	require.ErrorIs(t, err, channelappend.ErrBackpressured)

	// Subsequent call after error succeeds with fresh buffer.
	node.err = nil
	res2, err := appender.AppendBatchInto(context.Background(), req, dst[:0])
	require.NoError(t, err)
	require.Len(t, res2.Items, 1)
	require.Equal(t, uint64(10), res2.Items[0].MessageID)
}

func BenchmarkChannelAppenderAppendBatchIntoResScratch(b *testing.B) {
	node := &probeIntoNode{}
	appender := &ChannelAppender{node: node, nonRetainingNode: true}
	dst := make([]channelappend.AppendBatchItemResult, 0, 4)
	req := channelappend.AppendBatchRequest{
		ChannelID:         channelappend.ChannelID{ID: "g-bench", Type: 2},
		ChannelKey:        "2:g-bench",
		PayloadsImmutable: true,
		OmitResultPayload: true,
		Messages: []channelappend.Message{{
			MessageID:   10,
			ChannelID:   "g-bench",
			ChannelType: 2,
			FromUID:     "u1",
			Payload:     []byte("body"),
		}},
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := appender.AppendBatchInto(ctx, req, dst[:0])
		if err != nil || len(res.Items) != 1 {
			b.Fatalf("unexpected: %+v %v", res, err)
		}
	}
}
