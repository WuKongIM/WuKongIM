//go:build e2e

package suite

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	wkclient "github.com/WuKongIM/WuKongIM/pkg/client"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/stretchr/testify/require"
)

type stubClientSender struct {
	results []struct {
		res wkclient.SendResult
		err error
	}
	seen []wkclient.Message
}

func (s *stubClientSender) Send(_ context.Context, msg wkclient.Message) (wkclient.SendResult, error) {
	s.seen = append(s.seen, msg)
	idx := len(s.seen) - 1
	if idx >= len(s.results) {
		idx = len(s.results) - 1
	}
	return s.results[idx].res, s.results[idx].err
}

func TestSendClientWithRetryRetriesTransientReasonsAndPreservesMessageIdentity(t *testing.T) {
	sender := &stubClientSender{
		results: []struct {
			res wkclient.SendResult
			err error
		}{
			{
				res: wkclient.SendResult{ClientSeq: 7, ClientMsgNo: "msg-1", ReasonCode: frame.ReasonSystemError},
				err: wkclient.SendError{ClientSeq: 7, ClientMsgNo: "msg-1", ReasonCode: frame.ReasonSystemError},
			},
			{
				res: wkclient.SendResult{ClientSeq: 7, ClientMsgNo: "msg-1", ReasonCode: frame.ReasonNodeNotMatch},
				err: wkclient.SendError{ClientSeq: 7, ClientMsgNo: "msg-1", ReasonCode: frame.ReasonNodeNotMatch},
			},
			{
				res: wkclient.SendResult{ClientSeq: 7, ClientMsgNo: "msg-1", MessageID: 42, MessageSeq: 3, ReasonCode: frame.ReasonSuccess},
				err: nil,
			},
		},
	}

	msg := wkclient.Message{
		ClientSeq:   7,
		ClientMsgNo: "msg-1",
		ChannelID:   "alice",
		ChannelType: frame.ChannelTypePerson,
		Payload:     []byte("hello"),
	}
	ack, retries, err := sendClientWithRetry(context.Background(), sender, msg, 5, time.Millisecond)
	require.NoError(t, err)
	require.Equal(t, 2, retries)
	require.Equal(t, frame.ReasonSuccess, ack.ReasonCode)
	require.Equal(t, int64(42), ack.MessageID)
	require.Equal(t, uint64(3), ack.MessageSeq)
	require.Len(t, sender.seen, 3)
	for _, attempt := range sender.seen {
		require.Equal(t, uint64(7), attempt.ClientSeq)
		require.Equal(t, "msg-1", attempt.ClientMsgNo)
	}
}

func TestSendClientWithRetryDoesNotRetryRejectionsOrTransportErrors(t *testing.T) {
	t.Run("non-retryable sendack", func(t *testing.T) {
		wantErr := wkclient.SendError{ClientSeq: 1, ClientMsgNo: "denied", ReasonCode: frame.ReasonSendBan}
		sender := &stubClientSender{
			results: []struct {
				res wkclient.SendResult
				err error
			}{
				{res: wkclient.SendResult{ClientSeq: 1, ClientMsgNo: "denied", ReasonCode: frame.ReasonSendBan}, err: wantErr},
			},
		}

		ack, retries, err := sendClientWithRetry(context.Background(), sender, wkclient.Message{ClientSeq: 1, ClientMsgNo: "denied"}, 5, time.Millisecond)
		require.Error(t, err)
		var gotErr wkclient.SendError
		require.ErrorAs(t, err, &gotErr)
		require.Equal(t, frame.ReasonSendBan, gotErr.ReasonCode)
		require.Equal(t, frame.ReasonSendBan, ack.ReasonCode)
		require.Equal(t, 0, retries)
		require.Len(t, sender.seen, 1)
	})

	t.Run("transport error", func(t *testing.T) {
		sender := &stubClientSender{
			results: []struct {
				res wkclient.SendResult
				err error
			}{
				{err: io.EOF},
			},
		}

		_, retries, err := sendClientWithRetry(context.Background(), sender, wkclient.Message{ClientSeq: 1, ClientMsgNo: "eof"}, 5, time.Millisecond)
		require.ErrorIs(t, err, io.EOF)
		require.Equal(t, 0, retries)
		require.Len(t, sender.seen, 1)
	})
}

func TestSendClientWithRetryStopsAtMaxAttemptsAndRespectsContext(t *testing.T) {
	t.Run("exhausts attempts", func(t *testing.T) {
		sender := &stubClientSender{
			results: []struct {
				res wkclient.SendResult
				err error
			}{
				{
					res: wkclient.SendResult{ClientSeq: 1, ClientMsgNo: "retry-limit", ReasonCode: frame.ReasonSystemError},
					err: wkclient.SendError{ClientSeq: 1, ClientMsgNo: "retry-limit", ReasonCode: frame.ReasonSystemError},
				},
			},
		}

		ack, retries, err := sendClientWithRetry(context.Background(), sender, wkclient.Message{ClientSeq: 1, ClientMsgNo: "retry-limit"}, 3, time.Millisecond)
		require.Error(t, err)
		var gotErr wkclient.SendError
		require.ErrorAs(t, err, &gotErr)
		require.Equal(t, frame.ReasonSystemError, gotErr.ReasonCode)
		require.Equal(t, frame.ReasonSystemError, ack.ReasonCode)
		require.Equal(t, 2, retries)
		require.Len(t, sender.seen, 3)
	})

	t.Run("cancels during backoff", func(t *testing.T) {
		sender := &stubClientSender{
			results: []struct {
				res wkclient.SendResult
				err error
			}{
				{
					res: wkclient.SendResult{ClientSeq: 1, ClientMsgNo: "canceled", ReasonCode: frame.ReasonSystemBusy},
					err: wkclient.SendError{ClientSeq: 1, ClientMsgNo: "canceled", ReasonCode: frame.ReasonSystemBusy},
				},
			},
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()

		started := time.Now()
		_, retries, err := sendClientWithRetry(ctx, sender, wkclient.Message{ClientSeq: 1, ClientMsgNo: "canceled"}, 5, time.Second)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Less(t, time.Since(started), 500*time.Millisecond)
		require.Equal(t, 0, retries)
		require.Len(t, sender.seen, 1)
	})

	t.Run("nil client", func(t *testing.T) {
		_, retries, err := SendClientWithRetry(context.Background(), nil, wkclient.Message{ClientMsgNo: "nil"})
		require.Error(t, err)
		require.Equal(t, 0, retries)
	})
}

func TestSendClientWithRetryRejectsNonPositiveAttempts(t *testing.T) {
	sender := &stubClientSender{
		results: []struct {
			res wkclient.SendResult
			err error
		}{
			{res: wkclient.SendResult{ReasonCode: frame.ReasonSuccess}},
		},
	}

	ack, retries, err := sendClientWithRetry(context.Background(), sender, wkclient.Message{ClientMsgNo: "one"}, 0, time.Millisecond)
	require.NoError(t, err)
	require.Equal(t, frame.ReasonSuccess, ack.ReasonCode)
	require.Equal(t, 0, retries)
	require.Len(t, sender.seen, 1)
	require.False(t, errors.Is(err, context.Canceled))
}
