package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	messageusecase "github.com/WuKongIM/WuKongIM/internal/usecase/message"
)

func TestSendMessageSelfHealingErrorsPreserveLegacySyntaxAndBase64Contracts(t *testing.T) {
	srv := New(Options{Messages: &recordingMessageUsecase{}})

	// 1. Legacy exact JSON body contracts must remain byte-compatible while exposing X-WK-Error-Hint.
	t.Run("malformed syntax keeps exact legacy body", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/message/send", bytes.NewBufferString(`{"from_uid":`))
		req.Header.Set("Content-Type", "application/json")
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest || !jsonEqual(rec.Body.String(), `{"error":"invalid request"}`) {
			t.Fatalf("status=%d body=%s, want exact legacy invalid request", rec.Code, rec.Body.String())
		}
		if hint := rec.Header().Get("X-WK-Error-Hint"); hint == "" {
			t.Fatal("expected non-empty X-WK-Error-Hint header")
		}
	})

	t.Run("invalid base64 keeps exact legacy body with base64 hint header", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/message/send", bytes.NewBufferString(`{"from_uid":"u1","channel_id":"g1","channel_type":2,"payload":"?"}`))
		req.Header.Set("Content-Type", "application/json")
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest || !jsonEqual(rec.Body.String(), `{"error":"invalid payload"}`) {
			t.Fatalf("status=%d body=%s, want exact legacy invalid payload", rec.Code, rec.Body.String())
		}
		if hint := strings.ToLower(rec.Header().Get("X-WK-Error-Hint")); !strings.Contains(hint, "base64") {
			t.Fatalf("X-WK-Error-Hint = %q, want base64 guidance", hint)
		}
	})

	// 2. High-frequency AI coding mistakes must return specific actionable diagnostics.
	cases := []struct {
		name         string
		body         string
		wantContains []string
	}{
		{
			name:         "raw json object payload instead of base64 string",
			body:         `{"from_uid":"alice","channel_id":"bob","channel_type":1,"payload":{"type":1,"content":"hello"}}`,
			wantContains: []string{"invalid payload", "base64"},
		},
		{
			name:         "wrong channel_type field type",
			body:         `{"from_uid":"alice","channel_id":"bob","channel_type":"person","payload":"aGk="}`,
			wantContains: []string{"invalid request", "channel_type"},
		},
		{
			name:         "empty payload",
			body:         `{"from_uid":"alice","channel_id":"bob","channel_type":1}`,
			wantContains: []string{"invalid request", "payload"},
		},
		{
			name:         "missing channel_id or channel_type",
			body:         `{"from_uid":"alice","payload":"aGk="}`,
			wantContains: []string{"invalid request", "channel_id", "channel_type"},
		},
		{
			name:         "subscribers combined with channel_id",
			body:         `{"from_uid":"alice","channel_id":"g1","subscribers":["bob"],"sync_once":1,"payload":"aGk="}`,
			wantContains: []string{"invalid request", "subscribers", "channel_id"},
		},
		{
			name:         "invalid thread_root_message_id",
			body:         `{"from_uid":"alice","channel_id":"g1","channel_type":2,"thread_root_message_id":"not-a-uint64","payload":"aGk="}`,
			wantContains: []string{"invalid request", "thread_root_message_id"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/message/send", bytes.NewBufferString(tc.body))
			req.Header.Set("Content-Type", "application/json")
			srv.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status=%d body=%s, want 400", rec.Code, rec.Body.String())
			}
			var decoded map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
				t.Fatalf("Unmarshal(%s): %v", rec.Body.String(), err)
			}
			if len(decoded) != 1 {
				t.Fatalf("SendError must contain only {error} key for OpenAPI compliance, got %v", decoded)
			}
			errText, _ := decoded["error"].(string)
			for _, sub := range tc.wantContains {
				if !strings.Contains(strings.ToLower(errText), strings.ToLower(sub)) {
					t.Fatalf("error=%q missing %q", errText, sub)
				}
			}
			if rec.Header().Get("X-WK-Error-Hint") == "" {
				t.Fatal("expected X-WK-Error-Hint header")
			}
		})
	}
}

func TestMessageEventAndUserTokenSelfHealingErrors(t *testing.T) {
	t.Run("message event rejects nested agent_routing with top-level wake_uids guidance", func(t *testing.T) {
		messages := &recordingMessageUsecase{}
		srv := New(Options{Messages: messages})

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/message/event", bytes.NewBufferString(`{
			"channel_id":"swarm-1",
			"channel_type":12,
			"from_uid":"agent-planner",
			"client_msg_no":"m-1",
			"event_id":"m-1:finish",
			"event_type":"stream.finish",
			"payload":{"snapshot":{"kind":"text","text":"done"}},
			"agent_routing":{"wake_uids":["agent-coder"]}
		}`))
		req.Header.Set("Content-Type", "application/json")
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status=%d body=%s, want 400", rec.Code, rec.Body.String())
		}
		if len(messages.appendCalls) != 0 {
			t.Fatalf("appendCalls=%d, want 0 when nested agent_routing is rejected", len(messages.appendCalls))
		}
		body := rec.Body.String()
		if !strings.Contains(body, "agent_routing") || !strings.Contains(body, "wake_uids") {
			t.Fatalf("body=%s, want agent_routing -> top-level wake_uids guidance", body)
		}
	})

	t.Run("message event stream base required sets actionable X-WK-Error-Hint while keeping body", func(t *testing.T) {
		messages := &recordingMessageUsecase{appendErr: messageusecase.ErrStreamBaseRequired}
		srv := New(Options{Messages: messages})

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/message/event", bytes.NewBufferString(`{
			"channel_id":"g1",
			"channel_type":2,
			"from_uid":"bot",
			"client_msg_no":"m-1",
			"event_id":"m-1:open",
			"event_type":"stream.open",
			"payload":{"kind":"text"}
		}`))
		req.Header.Set("Content-Type", "application/json")
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest || !jsonEqual(rec.Body.String(), `{"msg":"committed stream base message required","status":400}`) {
			t.Fatalf("status=%d body=%s, want unchanged compatibility body", rec.Code, rec.Body.String())
		}
		hint := rec.Header().Get("X-WK-Error-Hint")
		if !strings.Contains(hint, "setting=2") || !strings.Contains(hint, "/message/send") {
			t.Fatalf("X-WK-Error-Hint=%q, want setting=2 and /message/send guidance", hint)
		}
	})

	t.Run("message event channel not found sets POST /channel creation X-WK-Error-Hint", func(t *testing.T) {
		messages := &recordingMessageUsecase{appendErr: messageusecase.ErrChannelNotFound}
		srv := New(Options{Messages: messages})

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/message/event", bytes.NewBufferString(`{
			"channel_id":"g-missing",
			"channel_type":2,
			"from_uid":"bot",
			"client_msg_no":"m-1",
			"event_id":"m-1:open",
			"event_type":"stream.open",
			"payload":{"kind":"text"}
		}`))
		req.Header.Set("Content-Type", "application/json")
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status=%d body=%s, want 400", rec.Code, rec.Body.String())
		}
		hint := rec.Header().Get("X-WK-Error-Hint")
		if !strings.Contains(hint, "/channel") {
			t.Fatalf("X-WK-Error-Hint=%q, want POST /channel guidance", hint)
		}
	})

	t.Run("type mismatch on message event and user token names offending field", func(t *testing.T) {
		srv := New(Options{
			Messages: &recordingMessageUsecase{},
			Users:    &recordingUserUsecase{},
		})

		recEvent := httptest.NewRecorder()
		reqEvent := httptest.NewRequest(http.MethodPost, "/message/event", bytes.NewBufferString(`{"channel_id":"g1","channel_type":"group"}`))
		reqEvent.Header.Set("Content-Type", "application/json")
		srv.Handler().ServeHTTP(recEvent, reqEvent)
		if recEvent.Code != http.StatusBadRequest || !strings.Contains(recEvent.Body.String(), "channel_type") {
			t.Fatalf("event type mismatch: status=%d body=%s", recEvent.Code, recEvent.Body.String())
		}

		recToken := httptest.NewRecorder()
		reqToken := httptest.NewRequest(http.MethodPost, "/user/token", bytes.NewBufferString(`{"uid":"alice","token":"secret","device_flag":"web","device_level":1}`))
		reqToken.Header.Set("Content-Type", "application/json")
		srv.Handler().ServeHTTP(recToken, reqToken)
		if recToken.Code != http.StatusBadRequest || !strings.Contains(recToken.Body.String(), "device_flag") {
			t.Fatalf("token type mismatch: status=%d body=%s", recToken.Code, recToken.Body.String())
		}
	})
}
