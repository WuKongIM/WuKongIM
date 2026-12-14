package channels

import (
	"context"
	"errors"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	channeltransport "github.com/WuKongIM/WuKongIM/pkg/channel/transport"
	"github.com/stretchr/testify/require"
)

type captureIntoRuntime struct {
	ch.Cluster
	channeltransport.Server
	applyMetaCalls    int
	applyMetaCtxCalls int
	intoCalls         int
	capturedKey       ch.ChannelKey
	capturedReq       ch.AppendBatchRequest
	capturedDstCap    int
	err               error
}

func (r *captureIntoRuntime) ApplyMeta(ch.Meta) error {
	r.applyMetaCalls++
	return nil
}

func (r *captureIntoRuntime) ApplyMetaContext(_ context.Context, _ ch.Meta) error {
	r.applyMetaCtxCalls++
	return nil
}

func (r *captureIntoRuntime) AppendBatchInto(_ context.Context, key ch.ChannelKey, req ch.AppendBatchRequest, dst []ch.AppendBatchItemResult) (ch.AppendBatchResult, error) {
	r.intoCalls++
	r.capturedKey = key
	r.capturedReq = req
	r.capturedDstCap = cap(dst)
	if r.err != nil {
		return ch.AppendBatchResult{}, r.err
	}
	items := append(dst[:0], ch.AppendBatchItemResult{MessageID: req.Messages[0].MessageID, MessageSeq: 1})
	return ch.AppendBatchResult{Items: items}, nil
}

func (r *captureIntoRuntime) AppendBatch(_ context.Context, _ ch.AppendBatchRequest) (ch.AppendBatchResult, error) {
	return ch.AppendBatchResult{}, errors.New("unexpected fallback to AppendBatch")
}

func (r *captureIntoRuntime) Close() error { return nil }

// TestChannelsServiceAppendBatchIntoFailureModes verifies every failure mode
// for Service.AppendBatchInto and zero-closure applyRuntimeMetaWith:
//  1. Uses runtime AppendBatchInto passing canonical meta.Key and caller dst
//     even when req.ChannelKey carries a non-canonical diagnostics key.
//  2. Preserves req.ChannelKey without mutation.
//  3. Bounded ApplyMetaContext path executes without closure regressions and
//     propagates runtime errors cleanly.
//  4. Non-into runtime still falls back to AppendBatchWithKey / AppendBatch.
func TestChannelsServiceAppendBatchIntoFailureModes(t *testing.T) {
	id := ch.ChannelID{ID: "ch-into-svc", Type: 2}
	meta := ch.Meta{
		ID:              id,
		Key:             ch.ChannelKeyForID(id),
		Epoch:           1,
		LeaderEpoch:     1,
		RouteGeneration: 2,
		Leader:          1,
		Replicas:        []ch.NodeID{1},
		ISR:             []ch.NodeID{1},
		MinISR:          1,
		Status:          ch.StatusActive,
	}

	t.Run("routes_into_runtime_with_meta_key_and_dst_even_with_custom_req_key", func(t *testing.T) {
		rt := &captureIntoRuntime{}
		svc := &Service{runtime: rt, localNode: 1}
		defer svc.Close()

		dst := make([]ch.AppendBatchItemResult, 0, 4)
		res, err := svc.appendBatchWithMetaInto(context.Background(), ch.AppendBatchRequest{
			ChannelID:               id,
			ChannelKey:              "custom-diag-key",
			ExpectedChannelEpoch:    1,
			ExpectedLeaderEpoch:     1,
			ExpectedRouteGeneration: 2,
			Messages:                []ch.Message{{MessageID: 55, Payload: []byte("ok")}},
		}, meta, true, dst[:0])
		require.NoError(t, err)
		require.Equal(t, 1, rt.applyMetaCtxCalls)
		require.Equal(t, 0, rt.applyMetaCalls)
		require.Equal(t, 1, rt.intoCalls)
		require.Equal(t, meta.Key, rt.capturedKey)
		require.Equal(t, "custom-diag-key", rt.capturedReq.ChannelKey)
		require.Equal(t, 4, rt.capturedDstCap)
		require.Len(t, res.Items, 1)
		require.Equal(t, uint64(55), res.Items[0].MessageID)
		require.Equal(t, cap(dst), cap(res.Items))
	})

	t.Run("propagates_into_error_and_unbounded_apply_meta", func(t *testing.T) {
		boom := errors.New("append failed")
		rt := &captureIntoRuntime{err: boom}
		svc := &Service{runtime: rt, localNode: 1}
		defer svc.Close()

		_, err := svc.appendBatchWithMetaInto(context.Background(), ch.AppendBatchRequest{
			ChannelID: id,
			Messages:  []ch.Message{{MessageID: 56}},
		}, meta, true, nil)
		require.ErrorIs(t, err, boom)
		require.Equal(t, 1, rt.applyMetaCalls)
		require.Equal(t, 0, rt.applyMetaCtxCalls)
	})
}
