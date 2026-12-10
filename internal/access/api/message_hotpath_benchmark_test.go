package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	messageusecase "github.com/WuKongIM/WuKongIM/internal/usecase/message"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
	"github.com/gin-gonic/gin"
)

type benchmarkMessageSyncStub struct {
	syncResult      messageusecase.SyncChannelMessagesResult
	syncBatchResult messageusecase.SyncChannelMessagesBatchResult
	sendResult      messageusecase.SendResult
}

func (s *benchmarkMessageSyncStub) Send(_ context.Context, _ messageusecase.SendCommand) (messageusecase.SendResult, error) {
	return s.sendResult, nil
}
func (s *benchmarkMessageSyncStub) SyncChannelMessages(_ context.Context, _ messageusecase.SyncChannelMessagesQuery) (messageusecase.SyncChannelMessagesResult, error) {
	return s.syncResult, nil
}
func (s *benchmarkMessageSyncStub) SyncChannelMessagesBatch(_ context.Context, _ messageusecase.SyncChannelMessagesBatchQuery) (messageusecase.SyncChannelMessagesBatchResult, error) {
	return s.syncBatchResult, nil
}
func (s *benchmarkMessageSyncStub) AppendMessageEvent(_ context.Context, _ messageusecase.MessageEventAppend) (messageusecase.MessageEventAppendResult, error) {
	return messageusecase.MessageEventAppendResult{}, nil
}

func testRichSyncedMessages(n int) []messageusecase.SyncedMessage {
	pubMeta, err := publication.EncodeAgentRouting(publication.AgentRouting{
		WakeUIDs:       []string{"agent-a", "agent-b<>&"},
		WakeAll:        true,
		TraceID:        "trace-sync-1",
		CausationMsgID: 100200300400,
		HopDepth:       2,
	})
	if err != nil {
		panic(err)
	}
	msgs := make([]messageusecase.SyncedMessage, n)
	for i := range msgs {
		m := messageusecase.SyncedMessage{
			MessageID:   uint64(1000000 + i),
			MessageSeq:  uint64(i + 1),
			ClientMsgNo: "cmn-" + strconv.Itoa(i),
			FromUID:     "sender-" + strconv.Itoa(i%10),
			ChannelID:   "group-sync-1",
			ChannelType: frame.ChannelTypeGroup,
			Setting:     uint8(frame.SettingReceiptEnabled),
			Expire:      3600,
			Timestamp:   1700000000 + int32(i),
			Payload:     []byte(`{"type":1,"content":"message payload <test>&hello"}`),
			Flags:       messageusecase.MessageFlags{RedDot: true},
		}
		switch i % 5 {
		case 0:
			m.Version = 3
			m.UpdatedAtMS = 1700000005123
			m.PublicationMetadata = pubMeta
		case 1:
			m.ChannelID = "alice@bob"
			m.ChannelType = frame.ChannelTypePerson
			m.ClientMsgNo = ""
		case 2:
			m.End = 1
			m.EndReason = 2
			m.Error = "stream err <1>"
			m.StreamData = []byte("stream-bytes")
			m.Topic = "topic-1"
			m.EventMeta = &messageusecase.MessageEventMeta{
				HasEvents:       true,
				Completed:       true,
				EventVersion:    4,
				LastMsgEventSeq: 9,
				EventCount:      2,
				FinishWakeUIDs:  []string{"agent-a"},
				FinishWakeAll:   false,
				Events: []messageusecase.MessageEventKeyMeta{{
					EventKey:        "main",
					Status:          "closed",
					LastMsgEventSeq: 9,
					Snapshot:        map[string]any{"text": "done"},
				}},
			}
			m.EventHint = &messageusecase.MessageEventSyncHint{
				ClientMsgNo:     m.ClientMsgNo,
				FromMsgEventSeq: 1,
			}
		case 3:
			m.Payload = nil
		}
		msgs[i] = m
	}
	return msgs
}

func TestChannelMessageSyncJSONParityWithLegacyDTO(t *testing.T) {
	gin.SetMode(gin.TestMode)
	msgs := testRichSyncedMessages(10)
	stub := &benchmarkMessageSyncStub{
		syncResult: messageusecase.SyncChannelMessagesResult{
			More:     true,
			Messages: msgs,
		},
		syncBatchResult: messageusecase.SyncChannelMessagesBatchResult{
			Items: []messageusecase.SyncChannelMessagesBatchItem{
				{
					ChannelID:   "group-sync-1",
					ChannelType: frame.ChannelTypeGroup,
					Result: messageusecase.SyncChannelMessagesResult{
						More:     true,
						Messages: msgs[:5],
					},
				},
				{
					ChannelID:   "group-err",
					ChannelType: frame.ChannelTypeGroup,
					Err:         errors.New("channel <unavailable>&retry"),
				},
			},
		},
	}
	srv := New(Options{Messages: stub})

	// Single /channel/messagesync parity.
	body := `{"login_uid":"alice","channel_id":"group-sync-1","channel_type":2,"start_message_seq":1,"end_message_seq":10,"limit":10}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/channel/messagesync", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	srv.engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/channel/messagesync status = %d body=%s", rec.Code, rec.Body.String())
	}
	wantSingleDTO := syncChannelMessagesResponse{
		StartMessageSeq: 1,
		EndMessageSeq:   10,
		More:            1,
		Messages:        make([]legacyMessageResp, 0, len(msgs)),
	}
	for _, msg := range msgs {
		wantSingleDTO.Messages = append(wantSingleDTO.Messages, newLegacyMessageResp("alice", msg))
	}
	wantSingle, err := json.Marshal(wantSingleDTO)
	if err != nil {
		t.Fatalf("json.Marshal single error = %v", err)
	}
	if !bytes.Equal(rec.Body.Bytes(), wantSingle) {
		t.Fatalf("/channel/messagesync JSON mismatch:\ngot:  %s\nwant: %s", rec.Body.String(), wantSingle)
	}

	// Batch /channel/messagesyncbatch parity.
	batchBody := `{"login_uid":"alice","items":[{"channel_id":"group-sync-1","channel_type":2,"start_message_seq":1,"end_message_seq":5,"limit":5},{"channel_id":"group-err","channel_type":2,"start_message_seq":0,"end_message_seq":0,"limit":5}]}`
	recBatch := httptest.NewRecorder()
	reqBatch := httptest.NewRequest(http.MethodPost, "/channel/messagesyncbatch", bytes.NewBufferString(batchBody))
	reqBatch.Header.Set("Content-Type", "application/json")
	srv.engine.ServeHTTP(recBatch, reqBatch)
	if recBatch.Code != http.StatusOK {
		t.Fatalf("/channel/messagesyncbatch status = %d body=%s", recBatch.Code, recBatch.Body.String())
	}
	wantBatchDTO := syncChannelMessagesBatchResponse{
		Items: []syncChannelMessagesBatchItemResponse{
			{
				ChannelID:       "group-sync-1",
				ChannelType:     frame.ChannelTypeGroup,
				StartMessageSeq: 1,
				EndMessageSeq:   5,
				More:            1,
				Messages:        wantSingleDTO.Messages[:5],
			},
			{
				ChannelID:   "group-err",
				ChannelType: frame.ChannelTypeGroup,
				Messages:    []legacyMessageResp{},
				Error:       "channel <unavailable>&retry",
			},
		},
	}
	wantBatch, err := json.Marshal(wantBatchDTO)
	if err != nil {
		t.Fatalf("json.Marshal batch error = %v", err)
	}
	if !bytes.Equal(recBatch.Body.Bytes(), wantBatch) {
		t.Fatalf("/channel/messagesyncbatch JSON mismatch:\ngot:  %s\nwant: %s", recBatch.Body.String(), wantBatch)
	}
}

func TestHandleSendMessageResponseParityAndGeneratedClientMsgNo(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stub := &benchmarkMessageSyncStub{
		sendResult: messageusecase.SendResult{
			MessageID:  999000111222,
			MessageSeq: 88,
			Reason:     messageusecase.ReasonSuccess,
		},
	}
	srv := New(Options{Messages: stub})

	// Explicit ClientMsgNo parity.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/message/send", bytes.NewBufferString(`{"from_uid":"u1","channel_id":"g1","channel_type":2,"client_msg_no":"cmn-<1>&\"x\"","payload":"aGVsbG8="}`))
	req.Header.Set("Content-Type", "application/json")
	srv.engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/message/send status = %d body=%s", rec.Code, rec.Body.String())
	}
	want, _ := json.Marshal(sendMessageResponse{
		ClientMsgNo: `cmn-<1>&"x"`,
		MessageID:   999000111222,
		MessageSeq:  88,
		Reason:      uint8(frame.ReasonSuccess),
	})
	if !bytes.Equal(rec.Body.Bytes(), want) {
		t.Fatalf("/message/send JSON mismatch:\ngot:  %s\nwant: %s", rec.Body.String(), want)
	}

	// Omitted ClientMsgNo generates 33-char lowercase hex ending with '0'.
	recGen := httptest.NewRecorder()
	reqGen := httptest.NewRequest(http.MethodPost, "/message/send", bytes.NewBufferString(`{"from_uid":"u1","channel_id":"g1","channel_type":2,"payload":"aGVsbG8="}`))
	reqGen.Header.Set("Content-Type", "application/json")
	srv.engine.ServeHTTP(recGen, reqGen)
	if recGen.Code != http.StatusOK {
		t.Fatalf("/message/send generated status = %d body=%s", recGen.Code, recGen.Body.String())
	}
	var gotResp sendMessageResponse
	if err := json.Unmarshal(recGen.Body.Bytes(), &gotResp); err != nil {
		t.Fatalf("unmarshal generated response: %v", err)
	}
	if len(gotResp.ClientMsgNo) != 33 || gotResp.ClientMsgNo[32] != '0' {
		t.Fatalf("generated ClientMsgNo = %q, want 33 hex chars ending in '0'", gotResp.ClientMsgNo)
	}
	for i := 0; i < 32; i++ {
		c := gotResp.ClientMsgNo[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			t.Fatalf("generated ClientMsgNo[%d] = %q, want lowercase hex", i, c)
		}
	}
}

func BenchmarkHandleChannelMessageSync100(b *testing.B) {
	gin.SetMode(gin.ReleaseMode)
	msgs := testRichSyncedMessages(100)
	stub := &benchmarkMessageSyncStub{
		syncResult: messageusecase.SyncChannelMessagesResult{
			More:     true,
			Messages: msgs,
		},
	}
	srv := New(Options{Messages: stub})
	bodyBytes := []byte(`{"login_uid":"alice","channel_id":"group-sync-1","channel_type":2,"start_message_seq":1,"end_message_seq":100,"limit":100}`)
	w := httptest.NewRecorder()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		w.Body.Reset()
		w.Header().Del("Content-Type")
		req := httptest.NewRequest(http.MethodPost, "/channel/messagesync", bytes.NewReader(bodyBytes))
		req.Header.Set("Content-Type", "application/json")
		srv.engine.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			b.Fatalf("status = %d", w.Code)
		}
	}
}

func BenchmarkHandleSendMessageHTTP(b *testing.B) {
	gin.SetMode(gin.ReleaseMode)
	stub := &benchmarkMessageSyncStub{
		sendResult: messageusecase.SendResult{
			MessageID:  999000111222,
			MessageSeq: 88,
			Reason:     messageusecase.ReasonSuccess,
		},
	}
	srv := New(Options{Messages: stub})
	bodyBytes := []byte(`{"from_uid":"u1","channel_id":"g1","channel_type":2,"payload":"eyJ0eXBlIjoxLCJjb250ZW50IjoiaGVsbG8gd29ybGQifQ=="}`)
	w := httptest.NewRecorder()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		w.Body.Reset()
		w.Header().Del("Content-Type")
		req := httptest.NewRequest(http.MethodPost, "/message/send", bytes.NewReader(bodyBytes))
		req.Header.Set("Content-Type", "application/json")
		srv.engine.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			b.Fatalf("status = %d", w.Code)
		}
	}
}
