package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	conversationusecase "github.com/WuKongIM/WuKongIM/internal/usecase/conversation"
	messageusecase "github.com/WuKongIM/WuKongIM/internal/usecase/message"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

func buildConversationQPSListFixture(n int, payloadBytes int) conversationusecase.ListResult {
	items := make([]conversationusecase.Conversation, n)
	payload := bytes.Repeat([]byte("x"), payloadBytes)
	for i := range items {
		cid := fmt.Sprintf("qps-0-%d", i)
		items[i] = conversationusecase.Conversation{
			ChannelID:    cid,
			ChannelType:  2,
			ActiveAt:     1765412345678 - int64(i),
			ReadSeq:      0,
			DeletedToSeq: 0,
			Unread:       3,
			LastMessage: &conversationusecase.LastMessage{
				MessageID:         uint64(1_000_000_000_000 + i),
				MessageSeq:        3,
				FromUID:           "qps-sender",
				ClientMsgNo:       fmt.Sprintf("%s-2", cid),
				ServerTimestampMS: 1765412345678,
				Payload:           payload,
			},
		}
	}
	return conversationusecase.ListResult{
		Items: items,
		NextCursor: conversationusecase.Cursor{
			ActiveAt:    1765412345678 - int64(n),
			ChannelID:   fmt.Sprintf("qps-0-%d", n-1),
			ChannelType: 2,
		},
		Done:     false,
		Coverage: 1765412345678,
	}
}

func buildConversationQPSSyncFixture(n int, msgsPerChan int, payloadBytes int) conversationusecase.LegacySyncResult {
	items := make([]conversationusecase.LegacyConversation, n)
	payload := bytes.Repeat([]byte("x"), payloadBytes)
	for i := range items {
		cid := fmt.Sprintf("qps-0-%d", i)
		recents := make([]conversationusecase.LegacyRecentMessage, msgsPerChan)
		for j := 0; j < msgsPerChan; j++ {
			seq := uint64(msgsPerChan - j)
			recents[j] = conversationusecase.LegacyRecentMessage{
				Flags:       conversationusecase.LegacyMessageFlags{RedDot: true},
				MessageID:   uint64(2_000_000_000_000 + i*100 + j),
				MessageSeq:  seq,
				FromUID:     "qps-sender",
				ChannelID:   cid,
				ChannelType: 2,
				ClientMsgNo: fmt.Sprintf("%s-%d", cid, seq-1),
				Timestamp:   1765412345,
				Payload:     payload,
			}
		}
		items[i] = conversationusecase.LegacyConversation{
			ChannelID:        cid,
			ChannelType:      2,
			Unread:           uint64(msgsPerChan),
			Timestamp:        1765412345,
			LastMessageSeq:   uint64(msgsPerChan),
			LastClientMsgNo:  recents[0].ClientMsgNo,
			ReadToMessageSeq: 0,
			Version:          1765412345000000000,
			Recents:          recents,
		}
	}
	return conversationusecase.LegacySyncResult{Items: items}
}

func TestConversationJSONPoolAndEstimateParityFailureModes(t *testing.T) {
	const uid = "qps-user-0"
	const systemUID = "system"

	t.Run("list_200_exact_parity_with_special_chars_and_cursor", func(t *testing.T) {
		res := buildConversationQPSListFixture(200, 256)
		res.Items[0].ChannelID = "group-<&>\"\\\n\t\u2028\u2029-中"
		res.Items[0].LastMessage.Version = 7
		res.Items[0].LastMessage.UpdatedAtMS = 1765412999000
		res.Deletes = []conversationusecase.ConversationKey{
			{ChannelID: "deleted-<1>", ChannelType: 2},
			{ChannelID: "u1@qps-user-0", ChannelType: int64(frame.ChannelTypePerson)},
		}

		want, err := json.Marshal(newConversationListResponse(uid, res))
		if err != nil {
			t.Fatalf("json.Marshal(list): %v", err)
		}
		hint := estimateConversationListJSONSize(res)
		bp := borrowConversationJSONBuf(hint)
		defer releaseConversationJSONBuf(bp)
		*bp = appendConversationListJSON((*bp)[:0], uid, res)
		if !bytes.Equal(*bp, want) {
			t.Fatalf("appendConversationListJSON mismatch: got len=%d want len=%d", len(*bp), len(want))
		}
	})

	t.Run("sync_200x3_exact_parity", func(t *testing.T) {
		res := buildConversationQPSSyncFixture(200, 3, 256)
		res.Items[1].Recents[0].Version = 3
		res.Items[1].Recents[0].UpdatedAtMS = 1765412999111
		res.Items[2].Recents[0].Topic = "topic-<&>"

		want, err := json.Marshal(buildConversationSyncLegacyResponse(uid, systemUID, res))
		if err != nil {
			t.Fatalf("json.Marshal(sync): %v", err)
		}
		hint := estimateConversationSyncLegacyJSONSize(res)
		bp := borrowConversationJSONBuf(hint)
		defer releaseConversationJSONBuf(bp)
		enc, err := appendConversationSyncLegacyJSON((*bp)[:0], uid, systemUID, res)
		if err != nil {
			t.Fatalf("appendConversationSyncLegacyJSON: %v", err)
		}
		*bp = enc
		if !bytes.Equal(*bp, want) {
			t.Fatalf("appendConversationSyncLegacyJSON mismatch: got len=%d want len=%d", len(*bp), len(want))
		}
	})

	t.Run("history_large_and_oversized_above_pool_cap", func(t *testing.T) {
		msgs := make([]messageusecase.SyncedMessage, 4)
		for i := range msgs {
			msgs[i] = messageusecase.SyncedMessage{
				MessageID:   uint64(100 + i),
				MessageSeq:  uint64(i + 1),
				ChannelID:   "perf-00",
				ChannelType: 2,
				FromUID:     "perf-00",
				ClientMsgNo: fmt.Sprintf("fixture-0-%d", i),
				Timestamp:   1765412345,
				Payload:     bytes.Repeat([]byte("L"), 128<<10),
			}
		}
		syncRes := messageusecase.SyncChannelMessagesResult{More: false, Messages: msgs}
		wantMsgs := make([]legacyMessageResp, 0, len(syncRes.Messages))
		for _, m := range syncRes.Messages {
			wantMsgs = append(wantMsgs, newLegacyMessageResp(uid, m))
		}
		want, err := json.Marshal(syncChannelMessagesResponse{
			StartMessageSeq: 0,
			EndMessageSeq:   0,
			More:            0,
			Messages:        wantMsgs,
		})
		if err != nil {
			t.Fatalf("json.Marshal(history): %v", err)
		}
		bp := borrowConversationJSONBuf(estimateChannelMessageSyncJSONSize(syncRes.Messages))
		enc, err := appendChannelMessageSyncJSON((*bp)[:0], uid, 0, 0, syncRes)
		if err != nil {
			releaseConversationJSONBuf(bp)
			t.Fatalf("appendChannelMessageSyncJSON: %v", err)
		}
		*bp = enc
		if !bytes.Equal(*bp, want) {
			releaseConversationJSONBuf(bp)
			t.Fatalf("appendChannelMessageSyncJSON mismatch: got len=%d want len=%d", len(*bp), len(want))
		}
		releaseConversationJSONBuf(bp)

		// Oversized > 2 MiB must work without truncation and release cleanly.
		oversized := buildConversationQPSSyncFixture(20, 4, 32<<10) // ~3.5 MiB base64 JSON
		wantOver, err := json.Marshal(buildConversationSyncLegacyResponse(uid, systemUID, oversized))
		if err != nil {
			t.Fatalf("json.Marshal(oversized): %v", err)
		}
		bpOver := borrowConversationJSONBuf(estimateConversationSyncLegacyJSONSize(oversized))
		encOver, err := appendConversationSyncLegacyJSON((*bpOver)[:0], uid, systemUID, oversized)
		if err != nil {
			releaseConversationJSONBuf(bpOver)
			t.Fatalf("appendConversationSyncLegacyJSON(oversized): %v", err)
		}
		*bpOver = encOver
		if !bytes.Equal(*bpOver, wantOver) {
			releaseConversationJSONBuf(bpOver)
			t.Fatalf("oversized mismatch: got len=%d want len=%d", len(*bpOver), len(wantOver))
		}
		releaseConversationJSONBuf(bpOver)
	})

	t.Run("concurrent_mixed_sizes_zero_aliasing", func(t *testing.T) {
		list25 := buildConversationQPSListFixture(25, 256)
		list100 := buildConversationQPSListFixture(100, 256)
		list200 := buildConversationQPSListFixture(200, 256)
		sync200 := buildConversationQPSSyncFixture(200, 3, 256)

		wantL25, _ := json.Marshal(newConversationListResponse(uid, list25))
		wantL100, _ := json.Marshal(newConversationListResponse(uid, list100))
		wantL200, _ := json.Marshal(newConversationListResponse(uid, list200))
		wantS200, _ := json.Marshal(buildConversationSyncLegacyResponse(uid, systemUID, sync200))

		var wg sync.WaitGroup
		errCh := make(chan error, 8)
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for iter := 0; iter < 16; iter++ {
					switch (id + iter) % 4 {
					case 0:
						bp := borrowConversationJSONBuf(estimateConversationListJSONSize(list25))
						*bp = appendConversationListJSON((*bp)[:0], uid, list25)
						ok := bytes.Equal(*bp, wantL25)
						releaseConversationJSONBuf(bp)
						if !ok {
							errCh <- fmt.Errorf("list25 mismatch")
							return
						}
					case 1:
						bp := borrowConversationJSONBuf(estimateConversationListJSONSize(list100))
						*bp = appendConversationListJSON((*bp)[:0], uid, list100)
						ok := bytes.Equal(*bp, wantL100)
						releaseConversationJSONBuf(bp)
						if !ok {
							errCh <- fmt.Errorf("list100 mismatch")
							return
						}
					case 2:
						bp := borrowConversationJSONBuf(estimateConversationListJSONSize(list200))
						*bp = appendConversationListJSON((*bp)[:0], uid, list200)
						ok := bytes.Equal(*bp, wantL200)
						releaseConversationJSONBuf(bp)
						if !ok {
							errCh <- fmt.Errorf("list200 mismatch")
							return
						}
					case 3:
						bp := borrowConversationJSONBuf(estimateConversationSyncLegacyJSONSize(sync200))
						enc, err := appendConversationSyncLegacyJSON((*bp)[:0], uid, systemUID, sync200)
						if err != nil {
							releaseConversationJSONBuf(bp)
							errCh <- err
							return
						}
						*bp = enc
						ok := bytes.Equal(*bp, wantS200)
						releaseConversationJSONBuf(bp)
						if !ok {
							errCh <- fmt.Errorf("sync200 mismatch")
							return
						}
					}
				}
			}(g)
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatal(err)
		}
	})
}

func BenchmarkConversationList200JSON(b *testing.B) {
	res := buildConversationQPSListFixture(200, 256)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		bp := borrowConversationJSONBuf(estimateConversationListJSONSize(res))
		*bp = appendConversationListJSON((*bp)[:0], "qps-user-0", res)
		if len(*bp) == 0 {
			b.Fatal("empty")
		}
		releaseConversationJSONBuf(bp)
	}
}

func BenchmarkConversationSyncLegacy200JSON(b *testing.B) {
	res := buildConversationQPSSyncFixture(200, 3, 256)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		bp := borrowConversationJSONBuf(estimateConversationSyncLegacyJSONSize(res))
		enc, err := appendConversationSyncLegacyJSON((*bp)[:0], "qps-user-0", "system", res)
		if err != nil || len(enc) == 0 {
			b.Fatalf("encode: %v", err)
		}
		*bp = enc
		releaseConversationJSONBuf(bp)
	}
}

func BenchmarkConversationMixedListSyncJSON(b *testing.B) {
	list200 := buildConversationQPSListFixture(200, 256)
	sync200 := buildConversationQPSSyncFixture(200, 3, 256)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		bpL := borrowConversationJSONBuf(estimateConversationListJSONSize(list200))
		*bpL = appendConversationListJSON((*bpL)[:0], "qps-user-0", list200)
		releaseConversationJSONBuf(bpL)

		bpS := borrowConversationJSONBuf(estimateConversationSyncLegacyJSONSize(sync200))
		enc, err := appendConversationSyncLegacyJSON((*bpS)[:0], "qps-user-0", "system", sync200)
		if err != nil {
			b.Fatal(err)
		}
		*bpS = enc
		releaseConversationJSONBuf(bpS)
	}
}
