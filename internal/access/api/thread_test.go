package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	messageusecase "github.com/WuKongIM/WuKongIM/internal/usecase/message"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/stretchr/testify/require"
)

type recordingThreadMessageUsecase struct {
	*recordingMessageUsecase
	summaryQueries []messageusecase.ListThreadSummariesQuery
	summaryResult  messageusecase.ListThreadSummariesResult
	summaryErr     error
	updateErr      error
}

func (r *recordingThreadMessageUsecase) ListThreadSummaries(_ context.Context, q messageusecase.ListThreadSummariesQuery) (messageusecase.ListThreadSummariesResult, error) {
	r.summaryQueries = append(r.summaryQueries, q)
	return r.summaryResult, r.summaryErr
}

func (r *recordingThreadMessageUsecase) UpdateMessage(context.Context, messageusecase.UpdateMessageCommand) (messageusecase.UpdateMessageResult, error) {
	return messageusecase.UpdateMessageResult{}, r.updateErr
}

func (r *recordingThreadMessageUsecase) MessageUpdates(context.Context, messageusecase.MessageUpdatesQuery) (messageusecase.MessageUpdatesResult, error) {
	return messageusecase.MessageUpdatesResult{}, r.updateErr
}

func TestAPIThreadSendSugarErrorsAndSummaries(t *testing.T) {
	canonicalDM := channelid.EncodePersonChannel("alice", "bob")
	canonicalDMThread, err := channelid.EncodeThreadChannel(channelid.ThreadChannel{
		ParentChannelID: canonicalDM, ParentChannelType: frame.ChannelTypePerson, RootMessageID: 555,
	})
	require.NoError(t, err)
	groupThread, err := channelid.EncodeThreadChannel(channelid.ThreadChannel{
		ParentChannelID: "g1", ParentChannelType: frame.ChannelTypeGroup, RootMessageID: 123,
	})
	require.NoError(t, err)

	base := &recordingMessageUsecase{
		sendResult: messageusecase.SendResult{MessageID: 888, MessageSeq: 1, Reason: messageusecase.ReasonSuccess},
	}
	msgs := &recordingThreadMessageUsecase{
		recordingMessageUsecase: base,
		summaryResult: messageusecase.ListThreadSummariesResult{
			Items: []messageusecase.ThreadSummaryItem{{
				RootMessageID:   555,
				ThreadChannelID: canonicalDMThread,
				ReplyCount:      2,
				LastReplySeq:    2,
				LastReply: &messageusecase.SyncedMessage{
					MessageID: 888, MessageSeq: 2, ChannelID: canonicalDMThread, ChannelType: frame.ChannelTypeThread, FromUID: "bob", Payload: []byte("yo"),
				},
			}},
		},
	}
	srv := New(Options{
		Messages:     msgs,
		ContentEpoch: func(context.Context) (uint64, error) { return 9, nil },
	})

	// 1. /message/send sugar for DM encodes DM thread and projects thread_channel_id for alice.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/message/send", bytes.NewBufferString(`{"from_uid":"alice","channel_id":"bob","channel_type":1,"thread_root_message_id":"555","payload":"aGk="}`))
	req.Header.Set("Content-Type", "application/json")
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, base.sendCalls, 1)
	require.Equal(t, frame.ChannelTypeThread, base.sendCalls[0].ChannelType)
	require.True(t, base.sendCalls[0].NormalizePersonChannel)
	var sendResp sendMessageResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &sendResp))
	require.Equal(t, frame.ChannelTypeThread, sendResp.ThreadChannelType)
	require.Equal(t, channelid.ProjectThreadChannelForUser("alice", canonicalDMThread), sendResp.ThreadChannelID)

	// 2. Native channel_type=13 sets NormalizePersonChannel and returns thread_channel_id.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/message/send", bytes.NewBufferString(`{"from_uid":"alice","channel_id":"`+groupThread+`","channel_type":13,"payload":"aGk="}`))
	req.Header.Set("Content-Type", "application/json")
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, base.sendCalls, 2)
	require.True(t, base.sendCalls[1].NormalizePersonChannel)

	// 3. Reject conflicting sugar inputs with 400.
	for _, body := range []string{
		`{"from_uid":"alice","channel_id":"` + groupThread + `","channel_type":13,"thread_root_message_id":"123","payload":"aGk="}`,
		`{"from_uid":"alice","channel_id":"g1","channel_type":2,"thread_root_message_id":"0","payload":"aGk="}`,
		`{"from_uid":"alice","channel_id":"g1","channel_type":2,"thread_root_message_id":"012","payload":"aGk="}`,
		`{"from_uid":"alice","channel_id":"g1","channel_type":2,"thread_root_message_id":"123","sync_once":1,"payload":"aGk="}`,
		`{"from_uid":"alice","channel_id":"g1","channel_type":6,"thread_root_message_id":"123","payload":"aGk="}`,
		`{"from_uid":"alice","subscribers":["bob"],"thread_root_message_id":"123","payload":"aGk="}`,
	} {
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodPost, "/message/send", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		srv.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusBadRequest, rec.Code, body)
	}

	// 4. ErrInvalidThreadChannel maps to 400.
	base.sendErr = channelid.ErrInvalidThreadChannel
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/message/send", bytes.NewBufferString(`{"from_uid":"alice","channel_id":"bad","channel_type":13,"payload":"aGk="}`))
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	base.sendErr = nil

	// 5. POST /channel/thread/summaries returns projected thread_channel_id & last_reply and X-WK-Content-Epoch.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/channel/thread/summaries", bytes.NewBufferString(`{"login_uid":"alice","channel_id":"bob","channel_type":1,"root_message_ids":["555"],"include_last_reply":1}`))
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "9", rec.Header().Get("X-WK-Content-Epoch"))
	var sumBody struct {
		Summaries []struct {
			RootMessageID     string             `json:"root_message_id"`
			ThreadChannelID   string             `json:"thread_channel_id"`
			ThreadChannelType uint8              `json:"thread_channel_type"`
			ReplyCount        uint64             `json:"reply_count"`
			LastReplySeq      uint64             `json:"last_reply_seq"`
			LastReply         *legacyMessageResp `json:"last_reply"`
		} `json:"summaries"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &sumBody))
	require.Len(t, sumBody.Summaries, 1)
	require.Equal(t, "555", sumBody.Summaries[0].RootMessageID)
	require.Equal(t, channelid.ProjectThreadChannelForUser("alice", canonicalDMThread), sumBody.Summaries[0].ThreadChannelID)
	require.Equal(t, frame.ChannelTypeThread, sumBody.Summaries[0].ThreadChannelType)
	require.Equal(t, uint64(2), sumBody.Summaries[0].ReplyCount)
	require.NotNil(t, sumBody.Summaries[0].LastReply)
	require.Equal(t, channelid.ProjectThreadChannelForUser("alice", canonicalDMThread), sumBody.Summaries[0].LastReply.ChannelID)

	// 6. Transient read error returns 503 unavailable; membership denied returns 403.
	msgs.summaryErr = messageusecase.ErrRouteNotReady
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/channel/thread/summaries", bytes.NewBufferString(`{"login_uid":"alice","channel_id":"bob","channel_type":1,"root_message_ids":["555"]}`))
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)

	msgs.summaryErr = messageusecase.ErrSyncMembershipRequired
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/channel/thread/summaries", bytes.NewBufferString(`{"login_uid":"alice","channel_id":"bob","channel_type":1,"root_message_ids":["555"]}`))
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusForbidden, rec.Code)

	// 7. Whitespace-only thread_root_message_id is rejected (400), never sent to parent channel.
	sentBefore := len(base.sendCalls)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/message/send", bytes.NewBufferString(`{"from_uid":"alice","channel_id":"g1","channel_type":2,"thread_root_message_id":"   ","payload":"aGk="}`))
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Len(t, base.sendCalls, sentBefore)

	// 8. ErrInvalidThreadChannel & ErrInvalidPersonChannel map to 400 invalid_request on /channel/messageupdates.
	msgs.updateErr = channelid.ErrInvalidThreadChannel
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/channel/messageupdates", bytes.NewBufferString(`{"login_uid":"alice","channel_id":"bad","channel_type":13}`))
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), `"invalid_request"`)
}
