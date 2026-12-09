package channels

import (
	"bytes"
	"fmt"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
)

func TestChannelRPCResponseDecodeWithHintsMatchesStandalone(t *testing.T) {
	// ConversationHeadsResponse parity (including matching, mismatched, empty, and error items).
	headReqs := []ConversationHeadRequest{
		{ChannelID: ch.ChannelID{ID: "group_001", Type: 2}},
		{ChannelID: ch.ChannelID{ID: "group_002", Type: 2}},
		{ChannelID: ch.ChannelID{ID: "group_003", Type: 2}},
	}
	headResp := ConversationHeadsResponse{
		Items: []ConversationHeadResult{
			{Head: ConversationHead{
				Found: true,
				Message: ch.Message{
					MessageID:         101,
					MessageSeq:        10,
					ChannelID:         "group_001",
					ChannelType:       2,
					FromUID:           "u_alice",
					ClientMsgNo:       "cmn_101",
					ServerTimestampMS: 1700000001,
					ChannelKey:        "2:group_001",
					Payload:           []byte(`{"content":"hi"}`),
					RedDot:            true,
				},
				ReadThroughSeq:         10,
				RetentionThroughSeq:    1,
				CurrentUserLastSendSeq: 8,
				NonBusinessUnread:      0,
				UnreadBoundary:         9,
				BoundaryComputed:       true,
			}},
			{Head: ConversationHead{
				Found: true,
				// Deliberately differ from request hint to verify fallback allocation.
				Message: ch.Message{
					MessageID:   102,
					MessageSeq:  11,
					ChannelID:   "group_other",
					ChannelType: 2,
					FromUID:     "u_bob",
					ClientMsgNo: "cmn_102",
					ChannelKey:  "2:group_other",
					Payload:     []byte{},
				},
			}},
			{Err: ch.ErrNotLeader},
		},
	}
	headWire, err := encodeConversationHeadsResponse(headResp)
	if err != nil {
		t.Fatalf("encodeConversationHeadsResponse: %v", err)
	}
	plainHeads, err := decodeConversationHeadsResponse(headWire)
	if err != nil {
		t.Fatalf("decodeConversationHeadsResponse: %v", err)
	}
	hintedHeads, err := decodeConversationHeadsResponseWithHints(headWire, headReqs)
	if err != nil {
		t.Fatalf("decodeConversationHeadsResponseWithHints: %v", err)
	}
	if len(plainHeads.Items) != len(hintedHeads.Items) {
		t.Fatalf("head count mismatch: %d vs %d", len(plainHeads.Items), len(hintedHeads.Items))
	}
	for i := range plainHeads.Items {
		a, b := plainHeads.Items[i], hintedHeads.Items[i]
		if (a.Err == nil) != (b.Err == nil) || a.Head.Found != b.Head.Found || a.Head.Message.ChannelID != b.Head.Message.ChannelID || a.Head.Message.ChannelKey != b.Head.Message.ChannelKey || a.Head.Message.FromUID != b.Head.Message.FromUID || !bytes.Equal(a.Head.Message.Payload, b.Head.Message.Payload) {
			t.Fatalf("head item %d mismatch:\nplain=%+v\nhint =%+v", i, a, b)
		}
	}

	// CommittedReadsResponse parity with repeated messages sharing ChannelID, ChannelKey, and FromUID.
	readReqs := []CommittedReadRequest{
		{CommittedRead: CommittedRead{ChannelID: ch.ChannelID{ID: "group_010", Type: 2}}},
		{CommittedRead: CommittedRead{ChannelID: ch.ChannelID{ID: "group_011", Type: 2}}},
	}
	msgs := make([]ch.Message, 5)
	for i := range msgs {
		msgs[i] = ch.Message{
			MessageID:         uint64(200 + i),
			MessageSeq:        uint64(1 + i),
			ChannelID:         "group_010",
			ChannelType:       2,
			FromUID:           "u_alice",
			ClientMsgNo:       fmt.Sprintf("cmn_%d", i),
			ServerTimestampMS: int64(1700000100 + i),
			ChannelKey:        "2:group_010",
			Payload:           []byte(fmt.Sprintf("body_%d", i)),
		}
	}
	readsResp := CommittedReadsResponse{
		Items: []CommittedReadResult{
			{Read: channelstore.ReadCommittedResult{Messages: msgs, NextSeq: 6}},
			{Read: channelstore.ReadCommittedResult{Messages: nil, NextSeq: 1}},
		},
	}
	readsWire, err := encodeRPCResult(kindCommittedReadsResponse, readsResp, nil)
	if err != nil {
		t.Fatalf("encodeCommittedReadsResponse: %v", err)
	}
	plainReads, err := decodeCommittedReadsResponse(readsWire)
	if err != nil {
		t.Fatalf("decodeCommittedReadsResponse: %v", err)
	}
	hintedReads, err := decodeCommittedReadsResponseWithHints(readsWire, readReqs)
	if err != nil {
		t.Fatalf("decodeCommittedReadsResponseWithHints: %v", err)
	}
	if len(plainReads.Items) != len(hintedReads.Items) || len(plainReads.Items[0].Read.Messages) != len(hintedReads.Items[0].Read.Messages) {
		t.Fatalf("reads count mismatch")
	}
	for i := range plainReads.Items[0].Read.Messages {
		a := plainReads.Items[0].Read.Messages[i]
		b := hintedReads.Items[0].Read.Messages[i]
		if a.ChannelID != b.ChannelID || a.ChannelKey != b.ChannelKey || a.FromUID != b.FromUID || a.ClientMsgNo != b.ClientMsgNo || !bytes.Equal(a.Payload, b.Payload) {
			t.Fatalf("message %d mismatch: %+v vs %+v", i, a, b)
		}
	}

	// Verify request encoders produce valid decodable frames.
	convReq := ConversationHeadsRequest{Persisted: true, UID: "u_alice", Items: headReqs}
	convReqWire, err := encodeConversationHeadsRequestVersion(convReq, codecVersion)
	if err != nil {
		t.Fatalf("encodeConversationHeadsRequestVersion: %v", err)
	}
	convReqDec, err := decodeConversationHeadsRequest(convReqWire)
	if err != nil || !convReqDec.Persisted || convReqDec.UID != "u_alice" || len(convReqDec.Items) != len(headReqs) {
		t.Fatalf("decodeConversationHeadsRequest = (%+v, %v)", convReqDec, err)
	}

	commReq := CommittedReadsRequest{Persisted: true, Items: readReqs}
	commReqWire, err := encodeCommittedReadsRequestVersion(commReq, codecVersion)
	if err != nil {
		t.Fatalf("encodeCommittedReadsRequestVersion: %v", err)
	}
	commReqDec, err := decodeCommittedReadsRequest(commReqWire)
	if err != nil || !commReqDec.Persisted || len(commReqDec.Items) != len(readReqs) {
		t.Fatalf("decodeCommittedReadsRequest = (%+v, %v)", commReqDec, err)
	}
}

func BenchmarkDecodeCommittedReadsResponse30x5(b *testing.B) {
	reqs := make([]CommittedReadRequest, 30)
	resp := CommittedReadsResponse{Items: make([]CommittedReadResult, 30)}
	for i := range reqs {
		cid := fmt.Sprintf("group_%06d", i)
		ckey := fmt.Sprintf("2:%s", cid)
		reqs[i] = CommittedReadRequest{CommittedRead: CommittedRead{ChannelID: ch.ChannelID{ID: cid, Type: 2}}}
		msgs := make([]ch.Message, 5)
		for j := range msgs {
			msgs[j] = ch.Message{
				MessageID:         uint64(i*100 + j + 1),
				MessageSeq:        uint64(j + 1),
				ChannelID:         cid,
				ChannelType:       2,
				FromUID:           "u_sender_0001",
				ClientMsgNo:       fmt.Sprintf("cmn_%04d_%02d", i, j),
				ServerTimestampMS: 1700000000,
				ChannelKey:        ckey,
				Payload:           []byte(`{"type":1,"content":"hello world payload"}`),
			}
		}
		resp.Items[i] = CommittedReadResult{Read: channelstore.ReadCommittedResult{Messages: msgs, NextSeq: 6}}
	}
	wire, err := encodeRPCResult(kindCommittedReadsResponse, resp, nil)
	if err != nil {
		b.Fatal(err)
	}
	b.Run("Standalone", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := decodeCommittedReadsResponse(wire); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("WithHints", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := decodeCommittedReadsResponseWithHints(wire, reqs); err != nil {
				b.Fatal(err)
			}
		}
	})
}
