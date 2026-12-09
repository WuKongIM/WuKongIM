package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	conversationusecase "github.com/WuKongIM/WuKongIM/internal/usecase/conversation"
	userusecase "github.com/WuKongIM/WuKongIM/internal/usecase/user"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

func TestConversationListJSONByteForByteParity(t *testing.T) {
	cases := []struct {
		name   string
		uid    string
		result conversationusecase.ListResult
	}{
		{
			name:   "empty_done",
			uid:    "u1",
			result: conversationusecase.ListResult{Done: true, Coverage: 42},
		},
		{
			name: "rich_special_chars_and_edge_fields",
			uid:  "u1",
			result: conversationusecase.ListResult{
				Items: []conversationusecase.Conversation{
					{
						ChannelID:    runtimechannelid.EncodePersonChannel("u1", "peer<>&\"'"),
						ChannelType:  int64(frame.ChannelTypePerson),
						ActiveAt:     1234567890,
						ReadSeq:      3,
						DeletedToSeq: 2,
						Unread:       7,
						LastMessage: &conversationusecase.LastMessage{
							Version:           99,
							UpdatedAtMS:       1700000001234,
							MessageID:         9007199254740993,
							MessageSeq:        10,
							FromUID:           "sender\n\t\r\x00\x1f\"\\<>&\u2028\u2029中文😀\xff\xfe",
							ClientMsgNo:       "cli-\"1\"<tag>",
							ServerTimestampMS: 1700000000123,
							Payload:           []byte("hello binary \x00\xff payload"),
						},
					},
					{
						ChannelID:   "empty-payload-chan",
						ChannelType: int64(frame.ChannelTypeGroup),
						LastMessage: &conversationusecase.LastMessage{
							MessageID: 101, MessageSeq: 1, FromUID: "u2", ClientMsgNo: "c2",
							Payload: []byte{},
						},
					},
					{
						ChannelID:   "nil-payload-chan",
						ChannelType: int64(frame.ChannelTypeGroup),
						LastMessage: &conversationusecase.LastMessage{
							MessageID: 102, MessageSeq: 2, FromUID: "u3", ClientMsgNo: "c3",
							Payload: nil,
						},
					},
					{
						ChannelID:   "no-last-msg",
						ChannelType: int64(frame.ChannelTypeGroup),
						ActiveAt:    555,
					},
				},
				Deletes: []conversationusecase.ConversationKey{
					{ChannelID: "del-1", ChannelType: int64(frame.ChannelTypeGroup)},
					{ChannelID: runtimechannelid.EncodePersonChannel("u1", "u-del"), ChannelType: int64(frame.ChannelTypePerson)},
				},
				NextCursor: conversationusecase.Cursor{
					ActiveAt: 1234, ChannelID: "g-next", ChannelType: int64(frame.ChannelTypeGroup),
				},
				Done:                    false,
				Coverage:                9999,
				TombstonesRetainedSince: 8888,
				ResetRequired:           true,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want, err := json.Marshal(newConversationListResponse(tc.uid, tc.result))
			if err != nil {
				t.Fatalf("json.Marshal reference: %v", err)
			}
			got := appendConversationListJSON(nil, tc.uid, tc.result)
			if !bytes.Equal(got, want) {
				t.Fatalf("byte-for-byte mismatch:\ngot:  %s\nwant: %s", got, want)
			}
		})
	}
}

func TestConversationSyncLegacyJSONByteForByteParity(t *testing.T) {
	systemUID := userusecase.DefaultSystemUID
	result := conversationusecase.LegacySyncResult{
		Items: []conversationusecase.LegacyConversation{
			{
				ChannelID:   runtimechannelid.EncodePersonChannel("u1", systemUID),
				ChannelType: frame.ChannelTypePerson,
				Recents:     []conversationusecase.LegacyRecentMessage{{MessageSeq: 1}},
			},
			{
				ChannelID:        runtimechannelid.EncodePersonChannel("u1", "u2<>&"),
				ChannelType:      frame.ChannelTypePerson,
				Unread:           4,
				Timestamp:        1700000000,
				LastMessageSeq:   9,
				LastClientMsgNo:  "",
				OffsetMessageSeq: 1,
				ReadToMessageSeq: 5,
				Version:          1700000000000000000,
				Recents: []conversationusecase.LegacyRecentMessage{
					{
						Flags:       conversationusecase.LegacyMessageFlags{NoPersist: true, RedDot: true, SyncOnce: false},
						Setting:     3,
						MessageID:   99,
						Version:     12,
						UpdatedAtMS: 1700000000555,
						ClientMsgNo: "",
						MessageSeq:  9,
						FromUID:     systemUID,
						ChannelID:   runtimechannelid.EncodePersonChannel("u1", "u2<>&"),
						ChannelType: frame.ChannelTypePerson,
						Topic:       "topic\"<>&",
						Expire:      60,
						Timestamp:   1700000000,
						Payload:     []byte("hello\x00world"),
						End:         1,
						EndReason:   3,
						Error:       "err\nmsg\u2028",
						StreamData:  []byte("stream"),
						EventMeta: &conversationusecase.LegacyMessageEventMeta{
							HasEvents: true, Completed: true, EventVersion: 2, LastMsgEventSeq: 2,
							EventCount: 1, OpenEventCount: 0,
							Events: []conversationusecase.LegacyMessageEventKeyMeta{{
								EventKey: "main", Status: "closed", LastMsgEventSeq: 2,
								EndReason: 3, Snapshot: map[string]any{"text": "done<>&"},
							}},
						},
						EventHint: &conversationusecase.LegacyMessageEventSyncHint{ClientMsgNo: "hint-1", FromMsgEventSeq: 4},
					},
					{
						MessageID:   98,
						ClientMsgNo: "c-98",
						MessageSeq:  8,
						FromUID:     "u2<>&",
						ChannelID:   runtimechannelid.EncodePersonChannel("u1", "u2<>&"),
						ChannelType: frame.ChannelTypePerson,
						Timestamp:   1699999999,
						Payload:     []byte{},
						StreamData:  []byte{},
					},
					{
						MessageID:   97,
						ClientMsgNo: "c-97",
						MessageSeq:  7,
						FromUID:     "u1",
						ChannelID:   runtimechannelid.EncodePersonChannel("u1", "u2<>&"),
						ChannelType: frame.ChannelTypePerson,
						Timestamp:   1699999998,
						Payload:     nil,
					},
				},
			},
			{
				ChannelID:       "g-empty-recents",
				ChannelType:     frame.ChannelTypeGroup,
				LastClientMsgNo: "existing",
				Recents:         nil,
			},
		},
	}

	wantRows := buildConversationSyncLegacyResponse("u1", systemUID, result)
	want, err := json.Marshal(wantRows)
	if err != nil {
		t.Fatalf("json.Marshal reference: %v", err)
	}
	got, err := appendConversationSyncLegacyJSON(nil, "u1", systemUID, result)
	if err != nil {
		t.Fatalf("appendConversationSyncLegacyJSON: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("byte-for-byte mismatch:\ngot:  %s\nwant: %s", got, want)
	}

	// Empty array case.
	emptyGot, err := appendConversationSyncLegacyJSON(nil, "u1", systemUID, conversationusecase.LegacySyncResult{})
	if err != nil {
		t.Fatalf("empty appendConversationSyncLegacyJSON: %v", err)
	}
	if string(emptyGot) != "[]" {
		t.Fatalf("empty sync json = %q, want []", emptyGot)
	}

	// Interleaving small /conversation/list (~40 KiB) and large /conversation/sync (~400 KiB)
	// responses must stay 0-alloc without size-class thrashing.
	t.Run("interleaved_small_and_large_pool_no_thrash", func(t *testing.T) {
		smallList := conversationusecase.ListResult{Items: make([]conversationusecase.Conversation, 100)}
		for i := range smallList.Items {
			smallList.Items[i] = conversationusecase.Conversation{
				ChannelID:   fmt.Sprintf("ch-%03d", i),
				ChannelType: 2,
				LastMessage: &conversationusecase.LastMessage{
					MessageID: uint64(i + 1), MessageSeq: 1, FromUID: "u2", ClientMsgNo: "c1",
					Payload: bytes.Repeat([]byte("a"), 128),
				},
			}
		}
		largeSync := conversationusecase.LegacySyncResult{Items: make([]conversationusecase.LegacyConversation, 200)}
		for i := range largeSync.Items {
			largeSync.Items[i] = conversationusecase.LegacyConversation{
				ChannelID: fmt.Sprintf("ch-%03d", i), ChannelType: 2,
				Recents: []conversationusecase.LegacyRecentMessage{{
					MessageID: uint64(i + 1), MessageSeq: 1, ChannelID: fmt.Sprintf("ch-%03d", i), ChannelType: 2,
					FromUID: "u2", ClientMsgNo: "c1", Payload: bytes.Repeat([]byte("b"), 1024),
				}},
			}
		}
		// Verify size estimates cover full encoded output (no growBytes reallocations)
		// and small/large responses land in separate bounded size classes.
		smallHint := estimateConversationListJSONSize(smallList)
		bpS := borrowConversationJSONBuf(smallHint)
		*bpS = appendConversationListJSON((*bpS)[:0], "u1", smallList)
		if len(*bpS) > smallHint {
			t.Fatalf("smallList encoded len %d exceeded estimate %d", len(*bpS), smallHint)
		}
		if cap(*bpS) > conversationJSONSmallCap {
			t.Fatalf("smallList buffer cap %d exceeded small pool cap %d", cap(*bpS), conversationJSONSmallCap)
		}
		releaseConversationJSONBuf(bpS)

		largeHint := estimateConversationSyncLegacyJSONSize(largeSync)
		bpL := borrowConversationJSONBuf(largeHint)
		enc, err := appendConversationSyncLegacyJSON((*bpL)[:0], "u1", systemUID, largeSync)
		if err != nil {
			t.Fatal(err)
		}
		*bpL = enc
		if len(*bpL) > largeHint {
			t.Fatalf("largeSync encoded len %d exceeded estimate %d", len(*bpL), largeHint)
		}
		if cap(*bpL) <= conversationJSONSmallCap || cap(*bpL) > conversationJSONLargeCap {
			t.Fatalf("largeSync buffer cap %d outside large pool range (%d, %d]", cap(*bpL), conversationJSONSmallCap, conversationJSONLargeCap)
		}
		releaseConversationJSONBuf(bpL)
	})
}

func TestConversationJSONPreservesContentEpochRestoreFence(t *testing.T) {
	fence := uint64(1)
	conversations := &recordingLegacyConversationSync{
		recordingConversationUsecase: recordingConversationUsecase{
			result: conversationusecase.ListResult{
				Items: []conversationusecase.Conversation{{ChannelID: "g1", ChannelType: 2, ActiveAt: 100}},
				Done:  true,
			},
		},
		result: conversationusecase.LegacySyncResult{
			Items: []conversationusecase.LegacyConversation{{ChannelID: "g1", ChannelType: 2}},
		},
	}
	// Advance fence during usecase execution so contentEpochWriter must reject with 503.
	advancing := &advancingFenceConversationUsecase{
		recordingLegacyConversationSync: conversations,
		onCall:                          func() { fence++ },
	}
	srv := New(Options{
		Conversations: advancing,
		ContentEpoch:  func(context.Context) (uint64, error) { return 7, nil },
		ContentReadFence: func() (uint64, bool) {
			return fence, false
		},
	})
	for _, path := range []string{"/conversation/list", "/conversation/sync"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(`{"uid":"u1","limit":10,"msg_count":1}`))
		req.Header.Set("Content-Type", "application/json")
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s status = %d body = %s, want 503", path, rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("X-WK-Content-Epoch"); got != "" {
			t.Fatalf("%s leaked X-WK-Content-Epoch = %q on 503", path, got)
		}
	}
}

type advancingFenceConversationUsecase struct {
	*recordingLegacyConversationSync
	onCall func()
}

func (a *advancingFenceConversationUsecase) List(ctx context.Context, req conversationusecase.ListRequest) (conversationusecase.ListResult, error) {
	a.onCall()
	return a.recordingLegacyConversationSync.List(ctx, req)
}

func (a *advancingFenceConversationUsecase) SyncLegacy(ctx context.Context, req conversationusecase.LegacySyncRequest) (conversationusecase.LegacySyncResult, error) {
	a.onCall()
	return a.recordingLegacyConversationSync.SyncLegacy(ctx, req)
}

func BenchmarkHandleConversationList100(b *testing.B) {
	items := make([]conversationusecase.Conversation, 100)
	for i := range items {
		items[i] = conversationusecase.Conversation{
			ChannelID:    fmt.Sprintf("conversation-qps-cohort-0-channel-%03d", i),
			ChannelType:  2,
			ActiveAt:     1700000000000 + int64(i),
			ReadSeq:      10,
			DeletedToSeq: 0,
			Unread:       2,
			LastMessage: &conversationusecase.LastMessage{
				MessageID:         uint64(100000 + i),
				MessageSeq:        12,
				FromUID:           "u2",
				ClientMsgNo:       fmt.Sprintf("client-msg-%03d", i),
				ServerTimestampMS: 1700000000123 + int64(i),
				Payload:           []byte(`{"type":1,"content":"latest conversation preview payload for benchmark"}`),
			},
		}
	}
	uc := &staticListUsecase{
		result: conversationusecase.ListResult{
			Items:      items,
			NextCursor: conversationusecase.Cursor{ActiveAt: 1700000000099, ChannelID: "conversation-qps-cohort-0-channel-099", ChannelType: 2},
			Coverage:   1700000000999,
		},
	}
	srv := New(Options{Conversations: uc})
	handler := srv.Handler()
	body := []byte(`{"uid":"u1","limit":100}`)
	b.Run("FastJSON", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			bp := borrowConversationJSONBuf(len(uc.result.Items)*280 + 128)
			*bp = appendConversationListJSON((*bp)[:0], "u1", uc.result)
			releaseConversationJSONBuf(bp)
		}
	})
	b.Run("LegacyStdJSON", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			raw, err := json.Marshal(newConversationListResponse("u1", uc.result))
			if err != nil || len(raw) == 0 {
				b.Fatal(err)
			}
		}
	})
	b.Run("HTTPHandler", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/conversation/list", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				b.Fatalf("status=%d", rec.Code)
			}
		}
	})
}

func BenchmarkHandleConversationSyncLegacy100(b *testing.B) {
	items := make([]conversationusecase.LegacyConversation, 100)
	for i := range items {
		chID := fmt.Sprintf("conversation-qps-cohort-0-channel-%03d", i)
		items[i] = conversationusecase.LegacyConversation{
			ChannelID:        chID,
			ChannelType:      2,
			Unread:           2,
			Timestamp:        1700000000 + int64(i),
			LastMessageSeq:   12,
			LastClientMsgNo:  fmt.Sprintf("client-msg-%03d", i),
			ReadToMessageSeq: 10,
			Version:          1700000000000000000 + int64(i),
			Recents: []conversationusecase.LegacyRecentMessage{{
				Flags:       conversationusecase.LegacyMessageFlags{RedDot: true},
				MessageID:   uint64(100000 + i),
				MessageSeq:  12,
				ChannelID:   chID,
				ChannelType: 2,
				FromUID:     "u2",
				ClientMsgNo: fmt.Sprintf("client-msg-%03d", i),
				Timestamp:   1700000000 + int32(i),
				Payload:     []byte(`{"type":1,"content":"latest conversation preview payload for benchmark"}`),
			}},
		}
	}
	uc := &staticLegacySyncUsecase{result: conversationusecase.LegacySyncResult{Items: items}}
	srv := New(Options{Conversations: uc})
	handler := srv.Handler()
	body := []byte(`{"uid":"u1","msg_count":1}`)
	b.Run("FastJSON", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			bp := borrowConversationJSONBuf(len(uc.result.Items)*512 + 128)
			enc, err := appendConversationSyncLegacyJSON((*bp)[:0], "u1", userusecase.DefaultSystemUID, uc.result)
			if err != nil {
				b.Fatal(err)
			}
			*bp = enc
			releaseConversationJSONBuf(bp)
		}
	})
	b.Run("LegacyStdJSON", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			raw, err := json.Marshal(buildConversationSyncLegacyResponse("u1", userusecase.DefaultSystemUID, uc.result))
			if err != nil || len(raw) == 0 {
				b.Fatal(err)
			}
		}
	})
	b.Run("HTTPHandler", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/conversation/sync", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				b.Fatalf("status=%d", rec.Code)
			}
		}
	})
}

type staticListUsecase struct {
	recordingConversationUsecase
	result conversationusecase.ListResult
}

func (s *staticListUsecase) List(context.Context, conversationusecase.ListRequest) (conversationusecase.ListResult, error) {
	return s.result, nil
}

type staticLegacySyncUsecase struct {
	recordingConversationUsecase
	result conversationusecase.LegacySyncResult
}

func (s *staticLegacySyncUsecase) SyncLegacy(context.Context, conversationusecase.LegacySyncRequest) (conversationusecase.LegacySyncResult, error) {
	return s.result, nil
}
