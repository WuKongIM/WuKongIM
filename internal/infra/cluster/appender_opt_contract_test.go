package cluster

import (
	"context"
	"errors"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	channelruntime "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/stretchr/testify/require"
)

type retainingAllRequestsNode struct {
	reqs   []channelruntime.AppendBatchRequest
	result channelruntime.AppendBatchResult
	err    error
}

func (n *retainingAllRequestsNode) AppendChannelBatch(_ context.Context, req channelruntime.AppendBatchRequest) (channelruntime.AppendBatchResult, error) {
	n.reqs = append(n.reqs, req)
	if n.err != nil {
		return channelruntime.AppendBatchResult{}, n.err
	}
	return n.result, nil
}

type nonRetainingProbeNode struct {
	lastPayloadsImmutable bool
	lastMsgPtr            *channelruntime.Message
	lastPayloadPtr        *byte
	lastMetaPtr           *byte
	result                channelruntime.AppendBatchResult
	err                   error
}

func (n *nonRetainingProbeNode) AppendChannelBatch(_ context.Context, req channelruntime.AppendBatchRequest) (channelruntime.AppendBatchResult, error) {
	n.lastPayloadsImmutable = req.PayloadsImmutable
	if len(req.Messages) > 0 {
		n.lastMsgPtr = &req.Messages[0]
		if len(req.Messages[0].Payload) > 0 {
			n.lastPayloadPtr = &req.Messages[0].Payload[0]
		}
		if len(req.Messages[0].PublicationMetadata) > 0 {
			n.lastMetaPtr = &req.Messages[0].PublicationMetadata[0]
		}
	}
	if n.err != nil {
		return channelruntime.AppendBatchResult{}, n.err
	}
	return n.result, nil
}

// TestChannelAppenderWritePathOptContract verifies every failure mode for
// PayloadsImmutable ownership transfer, AppendBatchInto buffer reuse, and
// non-retaining []channelruntime.Message pooling:
//  1. PayloadsImmutable == false (default) defensively clones Payload and
//     PublicationMetadata so subsequent caller mutations never corrupt node data.
//  2. PayloadsImmutable == true transfers Payload and PublicationMetadata
//     without extra byte-slice copies while setting PayloadsImmutable on the
//     downstream channelruntime.AppendBatchRequest.
//  3. AppendBatchInto reuses caller dst when cap(dst) >= len(res.Items), grows
//     cleanly when dst is small, preserves item error mapping, and returns an
//     empty result on batch error.
//  4. Retaining mock ChannelAppendNode instances never receive pooled
//     []channelruntime.Message slices (all prior recorded requests stay intact),
//     whereas non-retaining nodes reuse pooled message slices on success and
//     retire them on error so concurrent canceled reactor ops cannot race.
func TestChannelAppenderWritePathOptContract(t *testing.T) {
	t.Run("default_payloads_immutable_false_defensively_clones", func(t *testing.T) {
		node := &recordingNode{
			result: channelruntime.AppendBatchResult{
				Items: []channelruntime.AppendBatchItemResult{{MessageID: 11, MessageSeq: 1}},
			},
		}
		appender := NewChannelAppender(node)

		payload := []byte("original-payload")
		meta := []byte("original-meta")
		_, err := appender.AppendBatchInto(context.Background(), channelappend.AppendBatchRequest{
			ChannelID:     channelappend.ChannelID{ID: "ch-1", Type: 2},
			ExpectedEpoch: 1,
			Messages: []channelappend.Message{{
				MessageID:           11,
				ChannelID:           "ch-1",
				ChannelType:         2,
				FromUID:             "u1",
				Payload:             payload,
				PublicationMetadata: meta,
			}},
			OmitResultPayload: true,
		}, nil)
		require.NoError(t, err)
		require.True(t, node.last.PayloadsImmutable)
		require.Len(t, node.last.Messages, 1)

		// Mutate caller buffers after AppendBatchInto returns.
		payload[0] = 'X'
		meta[0] = 'Y'
		require.Equal(t, "original-payload", string(node.last.Messages[0].Payload))
		require.Equal(t, "original-meta", string(node.last.Messages[0].PublicationMetadata))
	})

	t.Run("payloads_immutable_true_transfers_without_cloning", func(t *testing.T) {
		node := &nonRetainingProbeNode{
			result: channelruntime.AppendBatchResult{
				Items: []channelruntime.AppendBatchItemResult{{MessageID: 22, MessageSeq: 2}},
			},
		}
		appender := NewChannelAppender(node)
		appender.nonRetainingNode = true

		payload := []byte("immutable-payload")
		meta := []byte("immutable-meta")
		var dst [4]channelappend.AppendBatchItemResult
		res, err := appender.AppendBatchInto(context.Background(), channelappend.AppendBatchRequest{
			ChannelID:         channelappend.ChannelID{ID: "ch-2", Type: 2},
			ExpectedEpoch:     1,
			PayloadsImmutable: true,
			OmitResultPayload: true,
			Messages: []channelappend.Message{{
				MessageID:           22,
				ChannelID:           "ch-2",
				ChannelType:         2,
				FromUID:             "u2",
				Payload:             payload,
				PublicationMetadata: meta,
			}},
		}, dst[:0])
		require.NoError(t, err)
		require.True(t, node.lastPayloadsImmutable)
		require.Same(t, &payload[0], node.lastPayloadPtr, "PayloadsImmutable=true must transfer Payload without cloning")
		require.Same(t, &meta[0], node.lastMetaPtr, "PayloadsImmutable=true must transfer PublicationMetadata without cloning")
		require.Len(t, res.Items, 1)
		require.Same(t, &dst[0], &res.Items[0], "AppendBatchInto must reuse caller dst backing array")
		require.EqualValues(t, 22, res.Items[0].MessageID)
		require.EqualValues(t, 2, res.Items[0].MessageSeq)
	})

	t.Run("append_batch_into_grows_dst_and_maps_errors", func(t *testing.T) {
		node := &recordingNode{
			result: channelruntime.AppendBatchResult{
				Items: []channelruntime.AppendBatchItemResult{
					{MessageID: 1, MessageSeq: 10},
					{MessageID: 2, Err: channelruntime.ErrBackpressured},
				},
			},
		}
		appender := NewChannelAppender(node)

		smallDst := make([]channelappend.AppendBatchItemResult, 0, 1)
		res, err := appender.AppendBatchInto(context.Background(), channelappend.AppendBatchRequest{
			ChannelID: channelappend.ChannelID{ID: "ch-3", Type: 2},
			Messages:  []channelappend.Message{{MessageID: 1}, {MessageID: 2}},
		}, smallDst)
		require.NoError(t, err)
		require.Len(t, res.Items, 2)
		require.EqualValues(t, 10, res.Items[0].MessageSeq)
		require.ErrorIs(t, res.Items[1].Err, channelappend.ErrBackpressured)

		node.err = channelruntime.ErrNotLeader
		errRes, err := appender.AppendBatchInto(context.Background(), channelappend.AppendBatchRequest{
			ChannelID: channelappend.ChannelID{ID: "ch-3", Type: 2},
			Messages:  []channelappend.Message{{MessageID: 1}},
		}, smallDst)
		require.ErrorIs(t, err, channelappend.ErrNotLeader)
		require.Empty(t, errRes.Items)
	})

	t.Run("retaining_mock_never_aliases_and_error_retires_pooled_slice", func(t *testing.T) {
		retaining := &retainingAllRequestsNode{
			result: channelruntime.AppendBatchResult{
				Items: []channelruntime.AppendBatchItemResult{{MessageID: 1, MessageSeq: 1}},
			},
		}
		appender := NewChannelAppender(retaining)
		require.False(t, appender.nonRetainingNode)

		for i := uint64(1); i <= 4; i++ {
			_, err := appender.AppendBatchInto(context.Background(), channelappend.AppendBatchRequest{
				ChannelID:         channelappend.ChannelID{ID: "ch-mock", Type: 2},
				PayloadsImmutable: true,
				Messages:          []channelappend.Message{{MessageID: i, Payload: []byte("body")}},
			}, nil)
			require.NoError(t, err)
		}
		require.Len(t, retaining.reqs, 4)
		for i := uint64(1); i <= 4; i++ {
			require.Len(t, retaining.reqs[i-1].Messages, 1)
			require.EqualValues(t, i, retaining.reqs[i-1].Messages[0].MessageID)
		}

		// When a non-retaining node fails (e.g. context canceled while reactor still
		// holds req.Messages), the slice must be retired (not cleared or reused).
		errRetaining := &retainingAllRequestsNode{err: errors.New("canceled")}
		nonRetAppender := NewChannelAppender(errRetaining)
		nonRetAppender.nonRetainingNode = true
		_, err := nonRetAppender.AppendBatchInto(context.Background(), channelappend.AppendBatchRequest{
			ChannelID:         channelappend.ChannelID{ID: "ch-err", Type: 2},
			PayloadsImmutable: true,
			Messages:          []channelappend.Message{{MessageID: 99, Payload: []byte("keep-alive")}},
		}, nil)
		require.Error(t, err)
		require.Len(t, errRetaining.reqs, 1)
		require.EqualValues(t, 99, errRetaining.reqs[0].Messages[0].MessageID)
		require.Equal(t, "keep-alive", string(errRetaining.reqs[0].Messages[0].Payload))
	})

	t.Run("zero_alloc_hot_path_for_non_retaining_node", func(t *testing.T) {
		if raceEnabled {
			t.Skip("sync.Pool drops entries under -race")
		}
		node := &nonRetainingProbeNode{
			result: channelruntime.AppendBatchResult{
				Items: []channelruntime.AppendBatchItemResult{{MessageID: 1, MessageSeq: 1}},
			},
		}
		appender := NewChannelAppender(node)
		appender.nonRetainingNode = true
		req := channelappend.AppendBatchRequest{
			ChannelID:         channelappend.ChannelID{ID: "ch-bench", Type: 2},
			ExpectedEpoch:     1,
			PayloadsImmutable: true,
			OmitResultPayload: true,
			Messages: []channelappend.Message{{
				MessageID: 1,
				ChannelID: "ch-bench",
				FromUID:   "u1",
				Payload:   []byte("hello-world-256b-payload"),
			}},
		}
		var dst [4]channelappend.AppendBatchItemResult
		allocs := testing.AllocsPerRun(200, func() {
			res, err := appender.AppendBatchInto(context.Background(), req, dst[:0])
			if err != nil || len(res.Items) != 1 {
				t.Fatalf("unexpected result: %v, %v", res, err)
			}
		})
		require.Zero(t, allocs, "AppendBatchInto with PayloadsImmutable on non-retaining node must allocate 0")
	})
}

func BenchmarkChannelAppenderBatchInto(b *testing.B) {
	node := &nonRetainingProbeNode{
		result: channelruntime.AppendBatchResult{
			Items: []channelruntime.AppendBatchItemResult{{MessageID: 1, MessageSeq: 1}},
		},
	}
	appender := NewChannelAppender(node)
	appender.nonRetainingNode = true
	payload := make([]byte, 256)
	req := channelappend.AppendBatchRequest{
		ChannelID:         channelappend.ChannelID{ID: "ch-bench", Type: 2},
		ExpectedEpoch:     1,
		PayloadsImmutable: true,
		OmitResultPayload: true,
		Messages: []channelappend.Message{{
			MessageID: 1,
			ChannelID: "ch-bench",
			FromUID:   "u1",
			Payload:   payload,
		}},
	}
	var dst [4]channelappend.AppendBatchItemResult
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := appender.AppendBatchInto(context.Background(), req, dst[:0]); err != nil {
			b.Fatal(err)
		}
	}
}
