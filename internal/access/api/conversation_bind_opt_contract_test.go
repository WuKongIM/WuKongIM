package api

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	conversationusecase "github.com/WuKongIM/WuKongIM/internal/usecase/conversation"
)

type bindOptConversationStub struct {
	ConversationUsecase
	mu            sync.Mutex
	lastListReq   conversationusecase.ListRequest
	lastLegacyReq conversationusecase.LegacySyncRequest
	listResult    conversationusecase.ListResult
	legacyResult  conversationusecase.LegacySyncResult
}

func (s *bindOptConversationStub) List(_ context.Context, req conversationusecase.ListRequest) (conversationusecase.ListResult, error) {
	s.mu.Lock()
	s.lastListReq = req
	res := s.listResult
	s.mu.Unlock()
	return res, nil
}

func (s *bindOptConversationStub) SyncLegacy(_ context.Context, req conversationusecase.LegacySyncRequest) (conversationusecase.LegacySyncResult, error) {
	s.mu.Lock()
	s.lastLegacyReq = req
	res := s.legacyResult
	s.mu.Unlock()
	return res, nil
}

func TestConversationRequestBindEdgeCasesParity(t *testing.T) {
	listCases := []struct {
		name         string
		body         string
		wantStatus   int
		wantUID      string
		wantLimit    int
		wantCoverage int64
	}{
		{name: "standard", body: `{"uid":"u1","limit":100,"completed_coverage":42}`, wantStatus: http.StatusOK, wantUID: "u1", wantLimit: 100, wantCoverage: 42},
		{name: "whitespace_reordered", body: " \n\t{ \"completed_coverage\" : 99 , \"limit\" : 25 , \"uid\" : \"u2\" }\r\n", wantStatus: http.StatusOK, wantUID: "u2", wantLimit: 25, wantCoverage: 99},
		{name: "case_insensitive_key", body: `{"UID":"u3","LIMIT":10}`, wantStatus: http.StatusOK, wantUID: "u3", wantLimit: 10},
		{name: "escaped_uid", body: `{"uid":"u\u0034\"x","limit":5}`, wantStatus: http.StatusOK, wantUID: `u4"x`, wantLimit: 5},
		{name: "unknown_extra_field", body: `{"uid":"u5","extra":{"nested":[1,2,3]},"limit":15}`, wantStatus: http.StatusOK, wantUID: "u5", wantLimit: 15},
		{name: "negative_limit_passes_bind", body: `{"uid":"u6","limit":-1}`, wantStatus: http.StatusOK, wantUID: "u6", wantLimit: -1},
		{name: "empty_body_400", body: ``, wantStatus: http.StatusBadRequest},
		{name: "malformed_json_400", body: `{"uid":"u1",`, wantStatus: http.StatusBadRequest},
		{name: "wrong_type_limit_400", body: `{"uid":"u1","limit":"bad"}`, wantStatus: http.StatusBadRequest},
		{name: "null_limit_defaults_zero", body: `{"uid":"u7","limit":null}`, wantStatus: http.StatusOK, wantUID: "u7", wantLimit: 0},
	}

	for _, tc := range listCases {
		t.Run("list/"+tc.name, func(t *testing.T) {
			conv := &bindOptConversationStub{}
			srv := New(Options{Conversations: conv})
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/conversation/list", bytes.NewBufferString(tc.body))
			req.Header.Set("Content-Type", "application/json")
			srv.Handler().ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d body=%s, want %d", rec.Code, rec.Body.String(), tc.wantStatus)
			}
			if tc.wantStatus == http.StatusOK {
				if conv.lastListReq.UID != tc.wantUID || conv.lastListReq.Limit != tc.wantLimit || conv.lastListReq.CompletedCoverage != tc.wantCoverage {
					t.Fatalf("req = %+v, want uid=%q limit=%d cov=%d", conv.lastListReq, tc.wantUID, tc.wantLimit, tc.wantCoverage)
				}
			}
		})
	}

	// Sync request binding parity including exclude_channel_types, escapes, >64KiB last_msg_seqs, and errors.
	largeSeqs := strings.Repeat("ch1:2:1|", 9000) + "ch2:2:9" // > 72 KiB
	syncCases := []struct {
		name       string
		body       string
		wantStatus int
		wantUID    string
		wantCount  int
		wantPage   int
		wantSize   int
		wantUnread bool
	}{
		{name: "standard", body: `{"uid":"u1","version":0,"msg_count":3,"page":1,"page_size":100}`, wantStatus: http.StatusOK, wantUID: "u1", wantCount: 3, wantPage: 1, wantSize: 100},
		{name: "with_filters", body: `{"uid":"u2","version":123,"last_msg_seqs":"g1:2:5","msg_count":10,"only_unread":1,"exclude_channel_types":[1,2],"page":2,"page_size":50}`, wantStatus: http.StatusOK, wantUID: "u2", wantCount: 10, wantPage: 2, wantSize: 50, wantUnread: true},
		{name: "case_insensitive", body: `{"UID":"u3","MSG_COUNT":4,"PAGE":1,"PAGE_SIZE":25}`, wantStatus: http.StatusOK, wantUID: "u3", wantCount: 4, wantPage: 1, wantSize: 25},
		{name: "large_last_msg_seqs", body: fmt.Sprintf(`{"uid":"u4","last_msg_seqs":%q,"msg_count":2}`, largeSeqs), wantStatus: http.StatusOK, wantUID: "u4", wantCount: 2},
		{name: "empty_body_400", body: ``, wantStatus: http.StatusBadRequest},
		{name: "wrong_type_400", body: `{"uid":"u1","msg_count":"x"}`, wantStatus: http.StatusBadRequest},
	}

	for _, tc := range syncCases {
		t.Run("sync/"+tc.name, func(t *testing.T) {
			conv := &bindOptConversationStub{
				legacyResult: conversationusecase.LegacySyncResult{Items: []conversationusecase.LegacyConversation{}},
			}
			srv := New(Options{Conversations: conv})
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/conversation/sync", bytes.NewBufferString(tc.body))
			req.Header.Set("Content-Type", "application/json")
			srv.Handler().ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d body=%s, want %d", rec.Code, rec.Body.String(), tc.wantStatus)
			}
			if tc.wantStatus == http.StatusOK {
				if conv.lastLegacyReq.UID != tc.wantUID || conv.lastLegacyReq.MessageCount != tc.wantCount || conv.lastLegacyReq.Page != tc.wantPage || conv.lastLegacyReq.PageSize != tc.wantSize || conv.lastLegacyReq.OnlyUnread != tc.wantUnread {
					t.Fatalf("sync req = %+v", conv.lastLegacyReq)
				}
			}
		})
	}

	// Concurrent -race pool safety check across /conversation/list and /conversation/sync.
	srv := New(Options{Conversations: &bindOptConversationStub{
		legacyResult: conversationusecase.LegacySyncResult{Items: []conversationusecase.LegacyConversation{}},
	}})
	h := srv.Handler()
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 32; i++ {
				rec := httptest.NewRecorder()
				body := fmt.Sprintf(`{"uid":"user-%d-%d","limit":%d}`, id, i, (i%50)+1)
				req := httptest.NewRequest(http.MethodPost, "/conversation/list", bytes.NewBufferString(body))
				req.Header.Set("Content-Type", "application/json")
				h.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Errorf("concurrent list status=%d", rec.Code)
				}
				rec2 := httptest.NewRecorder()
				body2 := fmt.Sprintf(`{"uid":"user-%d-%d","msg_count":3,"page":1,"page_size":25}`, id, i)
				req2 := httptest.NewRequest(http.MethodPost, "/conversation/sync", bytes.NewBufferString(body2))
				req2.Header.Set("Content-Type", "application/json")
				h.ServeHTTP(rec2, req2)
				if rec2.Code != http.StatusOK {
					t.Errorf("concurrent sync status=%d", rec2.Code)
				}
			}
		}(g)
	}
	wg.Wait()
}
