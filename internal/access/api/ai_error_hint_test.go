package api

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	messageusecase "github.com/WuKongIM/WuKongIM/internal/usecase/message"
)

func TestSendMessageSelfHealingHintsPreserveExactLegacyJSONBodies(t *testing.T) {
	cases := []struct {
		name         string
		body         string
		sendErr      error
		wantJSONBody string
		wantHintSubs []string
	}{
		{
			name:         "malformed json syntax",
			body:         `{"from_uid":`,
			wantJSONBody: `{"error":"invalid request"}`,
			wantHintSubs: []string{"valid json"},
		},
		{
			name:         "raw json object payload instead of base64 string",
			body:         `{"from_uid":"alice","channel_id":"bob","channel_type":1,"payload":{"type":1,"content":"hello"}}`,
			wantJSONBody: `{"error":"invalid request"}`,
			wantHintSubs: []string{"payload", "base64"},
		},
		{
			name:         "wrong channel_type field type",
			body:         `{"from_uid":"alice","channel_id":"bob","channel_type":"person","payload":"aGk="}`,
			wantJSONBody: `{"error":"invalid request"}`,
			wantHintSubs: []string{"channel_type"},
		},
		{
			name:         "empty payload",
			body:         `{"from_uid":"alice","channel_id":"bob","channel_type":1}`,
			wantJSONBody: `{"error":"invalid request"}`,
			wantHintSubs: []string{"payload", "base64"},
		},
		{
			name:         "invalid base64 payload",
			body:         `{"from_uid":"u1","channel_id":"g1","channel_type":2,"payload":"?"}`,
			wantJSONBody: `{"error":"invalid payload"}`,
			wantHintSubs: []string{"base64"},
		},
		{
			name:         "missing channel_id or channel_type",
			body:         `{"from_uid":"alice","payload":"aGk="}`,
			wantJSONBody: `{"error":"invalid request"}`,
			wantHintSubs: []string{"channel_id", "channel_type"},
		},
		{
			name:         "subscribers combined with channel_id",
			body:         `{"from_uid":"alice","channel_id":"g1","subscribers":["bob"],"sync_once":1,"payload":"aGk="}`,
			wantJSONBody: `{"error":"invalid request"}`,
			wantHintSubs: []string{"channel_id", "subscribers"},
		},
		{
			name:         "thread_root_message_id on unsupported channel_type",
			body:         `{"from_uid":"alice","channel_id":"live-1","channel_type":9,"thread_root_message_id":"123","payload":"aGk="}`,
			wantJSONBody: `{"error":"invalid request"}`,
			wantHintSubs: []string{"thread_root_message_id"},
		},
		{
			name:         "invalid thread_root_message_id decimal string",
			body:         `{"from_uid":"alice","channel_id":"g1","channel_type":2,"thread_root_message_id":"not-a-uint64","payload":"aGk="}`,
			wantJSONBody: `{"error":"invalid request"}`,
			wantHintSubs: []string{"thread_root_message_id", "uint64"},
		},
		{
			name:         "invalid agent_routing causation_msg_id",
			body:         `{"from_uid":"alice","channel_id":"ag1","channel_type":12,"agent_routing":{"causation_msg_id":"bad"},"payload":"aGk="}`,
			wantJSONBody: `{"error":"invalid agent_routing"}`,
			wantHintSubs: []string{"agent_routing"},
		},
		{
			name:         "usecase ErrInvalidCommand mapped to 400",
			body:         `{"from_uid":"alice","channel_id":"bob","channel_type":1,"payload":"aGk="}`,
			sendErr:      messageusecase.ErrInvalidCommand,
			wantJSONBody: `{"error":"invalid request"}`,
			wantHintSubs: []string{"/message/send"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := New(Options{Messages: &recordingMessageUsecase{sendErr: tc.sendErr}})
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/message/send", bytes.NewBufferString(tc.body))
			req.Header.Set("Content-Type", "application/json")
			srv.Handler().ServeHTTP(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status=%d body=%s, want 400", rec.Code, rec.Body.String())
			}
			if !jsonEqual(rec.Body.String(), tc.wantJSONBody) {
				t.Fatalf("body=%s, want exact legacy body %s", rec.Body.String(), tc.wantJSONBody)
			}
			hint := rec.Header().Get("X-WK-Error-Hint")
			if hint == "" {
				t.Fatal("expected non-empty X-WK-Error-Hint header on 400 response")
			}
			for _, sub := range tc.wantHintSubs {
				if !strings.Contains(strings.ToLower(hint), strings.ToLower(sub)) {
					t.Fatalf("X-WK-Error-Hint=%q missing %q", hint, sub)
				}
			}
		})
	}
}

func TestMessageEventAndUserTokenSelfHealingHintsPreserveExactLegacyJSONBodies(t *testing.T) {
	t.Run("message event type mismatch keeps legacy body and names field in X-WK-Error-Hint", func(t *testing.T) {
		srv := New(Options{Messages: &recordingMessageUsecase{}})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/message/event", bytes.NewBufferString(`{"channel_id":"g1","channel_type":"group"}`))
		req.Header.Set("Content-Type", "application/json")
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest || !jsonEqual(rec.Body.String(), `{"msg":"数据格式有误！","status":400}`) {
			t.Fatalf("status=%d body=%s, want exact legacy body", rec.Code, rec.Body.String())
		}
		if hint := rec.Header().Get("X-WK-Error-Hint"); !strings.Contains(hint, "channel_type") {
			t.Fatalf("X-WK-Error-Hint=%q, want channel_type guidance", hint)
		}
	})

	t.Run("message event stream base required sets setting=2 hint while keeping body", func(t *testing.T) {
		srv := New(Options{Messages: &recordingMessageUsecase{appendErr: messageusecase.ErrStreamBaseRequired}})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/message/event", bytes.NewBufferString(`{"channel_id":"g1","channel_type":2,"from_uid":"bot","client_msg_no":"m-1","event_id":"m-1:open","event_type":"stream.open","payload":{"kind":"text"}}`))
		req.Header.Set("Content-Type", "application/json")
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest || !jsonEqual(rec.Body.String(), `{"msg":"committed stream base message required","status":400}`) {
			t.Fatalf("status=%d body=%s, want unchanged compatibility body", rec.Code, rec.Body.String())
		}
		if hint := rec.Header().Get("X-WK-Error-Hint"); !strings.Contains(hint, "setting=2") || !strings.Contains(hint, "/message/send") {
			t.Fatalf("X-WK-Error-Hint=%q, want setting=2 and /message/send guidance", hint)
		}
	})

	t.Run("message event channel not found and generic usecase 400 set X-WK-Error-Hint", func(t *testing.T) {
		srvNotFound := New(Options{Messages: &recordingMessageUsecase{appendErr: messageusecase.ErrChannelNotFound}})
		rec1 := httptest.NewRecorder()
		req1 := httptest.NewRequest(http.MethodPost, "/message/event", bytes.NewBufferString(`{"channel_id":"g-missing","channel_type":2,"from_uid":"bot","client_msg_no":"m-1","event_id":"m-1:open","event_type":"stream.open","payload":{"kind":"text"}}`))
		req1.Header.Set("Content-Type", "application/json")
		srvNotFound.Handler().ServeHTTP(rec1, req1)
		if rec1.Code != http.StatusBadRequest || !strings.Contains(rec1.Header().Get("X-WK-Error-Hint"), "/channel") {
			t.Fatalf("status=%d hint=%q, want 400 with /channel guidance", rec1.Code, rec1.Header().Get("X-WK-Error-Hint"))
		}

		srvInvalid := New(Options{Messages: &recordingMessageUsecase{appendErr: messageusecase.ErrInvalidCommand}})
		rec2 := httptest.NewRecorder()
		req2 := httptest.NewRequest(http.MethodPost, "/message/event", bytes.NewBufferString(`{"channel_id":"g1","channel_type":2,"from_uid":"bot","client_msg_no":"m-1","event_id":"m-1:delta","event_type":"stream.delta","wake_uids":["coder"],"payload":{"kind":"text","delta":"x"}}`))
		req2.Header.Set("Content-Type", "application/json")
		srvInvalid.Handler().ServeHTTP(rec2, req2)
		if rec2.Code != http.StatusBadRequest || rec2.Header().Get("X-WK-Error-Hint") == "" {
			t.Fatalf("status=%d hint=%q, want 400 with non-empty X-WK-Error-Hint", rec2.Code, rec2.Header().Get("X-WK-Error-Hint"))
		}
	})

	t.Run("user token type mismatch and usecase validation 400 both set X-WK-Error-Hint while keeping legacy bodies", func(t *testing.T) {
		srv := New(Options{Users: &recordingUserUsecase{err: errors.New("uid is required")}})

		recType := httptest.NewRecorder()
		reqType := httptest.NewRequest(http.MethodPost, "/user/token", bytes.NewBufferString(`{"uid":"alice","token":"secret","device_flag":"web","device_level":1}`))
		reqType.Header.Set("Content-Type", "application/json")
		srv.Handler().ServeHTTP(recType, reqType)
		if recType.Code != http.StatusBadRequest || !jsonEqual(recType.Body.String(), `{"msg":"invalid request","status":400}`) {
			t.Fatalf("status=%d body=%s, want exact legacy body", recType.Code, recType.Body.String())
		}
		if hint := recType.Header().Get("X-WK-Error-Hint"); !strings.Contains(hint, "device_flag") {
			t.Fatalf("X-WK-Error-Hint=%q, want device_flag guidance", hint)
		}

		recUsecase := httptest.NewRecorder()
		reqUsecase := httptest.NewRequest(http.MethodPost, "/user/token", bytes.NewBufferString(`{"uid":"","token":"secret","device_flag":1,"device_level":1}`))
		reqUsecase.Header.Set("Content-Type", "application/json")
		srv.Handler().ServeHTTP(recUsecase, reqUsecase)
		if recUsecase.Code != http.StatusBadRequest || !jsonEqual(recUsecase.Body.String(), `{"msg":"uid is required","status":400}`) {
			t.Fatalf("status=%d body=%s, want exact legacy usecase error body", recUsecase.Code, recUsecase.Body.String())
		}
		if hint := recUsecase.Header().Get("X-WK-Error-Hint"); hint == "" {
			t.Fatal("expected non-empty X-WK-Error-Hint on /user/token usecase 400")
		}
	})
}
