package store

import (
	"context"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/stretchr/testify/require"
)

func TestMessageDBFactoryReadPersistedHeadParityAndFallback(t *testing.T) {
	ctx := context.Background()
	factory := NewMessageDBFactory(t.TempDir())
	t.Cleanup(func() { require.NoError(t, factory.Close()) })

	reader, ok := any(factory).(PersistedHeadReader)
	require.True(t, ok, "MessageDBFactory must implement PersistedHeadReader")

	// Empty channel: cold miss -> warm via ChannelStore -> hit.
	emptyID := ch.ChannelID{ID: "empty-head", Type: 2}
	_, hit, err := reader.ReadPersistedHead(ctx, PersistedHeadRequest{ID: emptyID, SenderUID: "u1", MaxMessageBytes: 1 << 20})
	require.NoError(t, err)
	require.False(t, hit)

	s, err := factory.ChannelStore(ch.ChannelKeyForID(emptyID), emptyID)
	require.NoError(t, err)
	_, err = s.(PersistedFrontierLoader).LoadPersistedFrontier(ctx)
	require.NoError(t, err)
	_, err = s.LoadRetentionState(ctx)
	require.NoError(t, err)
	require.NoError(t, s.Close())

	res, hit, err := reader.ReadPersistedHead(ctx, PersistedHeadRequest{ID: emptyID, SenderUID: "u1", MinRetentionSeq: 3, MaxMessageBytes: 1 << 20})
	require.NoError(t, err)
	require.True(t, hit)
	require.Zero(t, res.LEO)
	require.Equal(t, uint64(3), res.RetentionThroughSeq)
	require.False(t, res.Found)

	// Ordinary channel with sender match, KeepOrdinaryCount, and thread mode (empty SenderUID).
	id := ch.ChannelID{ID: "ordinary-head", Type: 2}
	s, err = factory.ChannelStore(ch.ChannelKeyForID(id), id)
	require.NoError(t, err)
	_, err = s.AppendLeader(ctx, AppendLeaderRequest{Records: []ch.Record{
		{ID: 101, FromUID: "u1", ClientMsgNo: "m1", Payload: []byte("first")},
		{ID: 102, FromUID: "u2", ClientMsgNo: "m2", Payload: []byte("second")},
		{ID: 103, FromUID: "u2", ClientMsgNo: "m3", Payload: []byte("third")},
	}})
	require.NoError(t, err)
	_, err = s.LoadRetentionState(ctx)
	require.NoError(t, err)
	_, err = s.(OrdinaryMessageCounter).CountOrdinaryMessages(ctx, 0, 3)
	require.NoError(t, err)
	require.NoError(t, s.Close())

	keepOne := uint64(1)
	res, hit, err = reader.ReadPersistedHead(ctx, PersistedHeadRequest{
		ID: id, SenderUID: "u1", MinRetentionSeq: 0, CountAfterSeq: 0, KeepOrdinaryCount: &keepOne, MaxMessageBytes: 1 << 20,
	})
	require.NoError(t, err)
	require.True(t, hit)
	require.Equal(t, uint64(3), res.LEO)
	require.Equal(t, uint64(1), res.LastSenderSeq)
	require.Equal(t, uint64(2), res.OrdinaryCount)
	require.True(t, res.BoundaryComputed)
	require.Equal(t, uint64(2), res.UnreadBoundary)
	require.True(t, res.Found)
	require.Equal(t, uint64(3), res.Message.MessageSeq)
	require.Equal(t, []byte("third"), res.Message.Payload)

	// Empty SenderUID skips sender lookup (used by thread channels).
	resNoSender, hit, err := reader.ReadPersistedHead(ctx, PersistedHeadRequest{
		ID: id, SenderUID: "", MaxMessageBytes: 1 << 20,
	})
	require.NoError(t, err)
	require.True(t, hit)
	require.Zero(t, resNoSender.LastSenderSeq)
	require.Equal(t, uint64(3), resNoSender.OrdinaryCount)

	// SyncOnce tail falls back cleanly (hit == false).
	syncID := ch.ChannelID{ID: "synconce-head", Type: 2}
	s, err = factory.ChannelStore(ch.ChannelKeyForID(syncID), syncID)
	require.NoError(t, err)
	_, err = s.AppendLeader(ctx, AppendLeaderRequest{Records: []ch.Record{
		{ID: 201, FromUID: "u1", ClientMsgNo: "s1", Payload: []byte("ord")},
		{ID: 202, FromUID: "sys", ClientMsgNo: "s2", SyncOnce: true, Payload: []byte("barrier")},
	}})
	require.NoError(t, err)
	_, err = s.LoadRetentionState(ctx)
	require.NoError(t, err)
	_, err = s.(OrdinaryMessageCounter).CountOrdinaryMessages(ctx, 0, 2)
	require.NoError(t, err)
	require.NoError(t, s.Close())
	_, hit, err = reader.ReadPersistedHead(ctx, PersistedHeadRequest{ID: syncID, SenderUID: "u1", MaxMessageBytes: 1 << 20})
	require.NoError(t, err)
	require.False(t, hit)

	// Canceled context fails closed.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, _, err = reader.ReadPersistedHead(canceled, PersistedHeadRequest{ID: id, SenderUID: "u1", MaxMessageBytes: 1 << 20})
	require.ErrorIs(t, err, context.Canceled)

	// Closed factory rejects.
	require.NoError(t, factory.Close())
	_, _, err = reader.ReadPersistedHead(ctx, PersistedHeadRequest{ID: id, SenderUID: "u1", MaxMessageBytes: 1 << 20})
	require.ErrorIs(t, err, ch.ErrClosed)
}
