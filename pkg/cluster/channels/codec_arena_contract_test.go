package channels

import (
	"bytes"
	"fmt"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
)

// TestChannelRPCResponseArenaDecodeFailureModesAndIsolation verifies wire
// truncation safety, wire-buffer immutability isolation, per-message payload
// append cap isolation across >4 KiB slabs, and alternating-sender fidelity.
func TestChannelRPCResponseArenaDecodeFailureModesAndIsolation(t *testing.T) {
	const numChannels = 40
	const msgsPerChannel = 6
	senders := []string{"alice", "bob", "charlie", "dave", "eve"}

	reqs := make([]CommittedReadRequest, numChannels)
	resp := CommittedReadsResponse{Items: make([]CommittedReadResult, numChannels)}
	headReqs := make([]ConversationHeadRequest, numChannels)
	headResp := ConversationHeadsResponse{Items: make([]ConversationHeadResult, numChannels)}

	for i := 0; i < numChannels; i++ {
		cid := fmt.Sprintf("group_%04d", i)
		ckey := fmt.Sprintf("2:%s", cid)
		reqs[i] = CommittedReadRequest{CommittedRead: CommittedRead{ChannelID: ch.ChannelID{ID: cid, Type: 2}}}
		headReqs[i] = ConversationHeadRequest{ChannelID: ch.ChannelID{ID: cid, Type: 2}}
		if i%10 == 9 {
			resp.Items[i] = CommittedReadResult{Err: ch.ErrNotLeader}
			headResp.Items[i] = ConversationHeadResult{Err: ch.ErrNotLeader}
			continue
		}
		msgs := make([]ch.Message, msgsPerChannel)
		for j := 0; j < msgsPerChannel; j++ {
			var payload []byte
			switch {
			case j == 0 && i%5 == 0:
				payload = nil
			case j == 1 && i%10 == 0:
				payload = bytes.Repeat([]byte{'X'}, 2048)
			default:
				payload = []byte(fmt.Sprintf(`{"ch":%d,"seq":%d,"msg":"body-%04d-%d"}`, i, j+1, i, j))
			}
			msgs[j] = ch.Message{
				MessageID:         uint64(i*100 + j + 1),
				MessageSeq:        uint64(j + 1),
				ChannelID:         cid,
				ChannelType:       2,
				FromUID:           senders[(i+j)%len(senders)],
				ClientMsgNo:       fmt.Sprintf("cmn-%04d-%d", i, j),
				ServerTimestampMS: int64(1700000000000 + i*10 + j),
				ChannelKey:        ckey,
				Payload:           payload,
				RedDot:            j%2 == 0,
			}
		}
		resp.Items[i] = CommittedReadResult{Read: channelstore.ReadCommittedResult{Messages: msgs, NextSeq: uint64(msgsPerChannel + 1)}}
		headResp.Items[i] = ConversationHeadResult{Head: ConversationHead{
			Found:          true,
			Message:        msgs[msgsPerChannel-1],
			ReadThroughSeq: uint64(msgsPerChannel),
		}}
	}

	readsWire, err := encodeRPCResult(kindCommittedReadsResponse, resp, nil)
	if err != nil {
		t.Fatalf("encodeRPCResult(reads): %v", err)
	}
	headsWire, err := encodeConversationHeadsResponse(headResp)
	if err != nil {
		t.Fatalf("encodeConversationHeadsResponse: %v", err)
	}

	// Failure mode: every truncated prefix must return an error without panic.
	for cut := 0; cut < len(readsWire); cut += 19 {
		if _, err := decodeCommittedReadsResponseWithHints(readsWire[:cut], reqs); err == nil {
			t.Fatalf("decodeCommittedReadsResponseWithHints(len=%d/%d) succeeded, want error", cut, len(readsWire))
		}
	}
	for cut := 0; cut < len(headsWire); cut += 17 {
		if _, err := decodeConversationHeadsResponseWithHints(headsWire[:cut], headReqs); err == nil {
			t.Fatalf("decodeConversationHeadsResponseWithHints(len=%d/%d) succeeded, want error", cut, len(headsWire))
		}
	}

	// Decode from mutable copies, then scrub wire copies to guarantee zero aliasing.
	readsCopy := append([]byte(nil), readsWire...)
	gotReads, err := decodeCommittedReadsResponseWithHints(readsCopy, reqs)
	if err != nil {
		t.Fatalf("decodeCommittedReadsResponseWithHints: %v", err)
	}
	clear(readsCopy)

	headsCopy := append([]byte(nil), headsWire...)
	gotHeads, err := decodeConversationHeadsResponseWithHints(headsCopy, headReqs)
	if err != nil {
		t.Fatalf("decodeConversationHeadsResponseWithHints: %v", err)
	}
	clear(headsCopy)

	// Verify exact field parity.
	for i := 0; i < numChannels; i++ {
		if (gotReads.Items[i].Err == nil) != (resp.Items[i].Err == nil) {
			t.Fatalf("reads item %d err mismatch: %v vs %v", i, gotReads.Items[i].Err, resp.Items[i].Err)
		}
		if resp.Items[i].Err != nil {
			continue
		}
		wantMsgs := resp.Items[i].Read.Messages
		gotMsgs := gotReads.Items[i].Read.Messages
		if len(gotMsgs) != len(wantMsgs) {
			t.Fatalf("reads item %d len = %d, want %d", i, len(gotMsgs), len(wantMsgs))
		}
		for j := range wantMsgs {
			g, w := gotMsgs[j], wantMsgs[j]
			if g.MessageID != w.MessageID || g.MessageSeq != w.MessageSeq ||
				g.ChannelID != w.ChannelID || g.ChannelKey != w.ChannelKey ||
				g.FromUID != w.FromUID || g.ClientMsgNo != w.ClientMsgNo ||
				!bytes.Equal(g.Payload, w.Payload) {
				t.Fatalf("reads[%d][%d] mismatch:\ngot:  %+v\nwant: %+v", i, j, g, w)
			}
		}
		gh, wh := gotHeads.Items[i].Head.Message, headResp.Items[i].Head.Message
		if gh.ChannelID != wh.ChannelID || gh.ChannelKey != wh.ChannelKey ||
			gh.FromUID != wh.FromUID || gh.ClientMsgNo != wh.ClientMsgNo ||
			!bytes.Equal(gh.Payload, wh.Payload) {
			t.Fatalf("heads[%d] mismatch:\ngot:  %+v\nwant: %+v", i, gh, wh)
		}
	}

	// Mutating/appending even payloads must never affect odd payloads.
	for i := 0; i < numChannels; i++ {
		if resp.Items[i].Err != nil {
			continue
		}
		msgs := gotReads.Items[i].Read.Messages
		for j := 0; j < len(msgs); j += 2 {
			if len(msgs[j].Payload) > 0 {
				msgs[j].Payload[0] ^= 0xff
			}
			msgs[j].Payload = append(msgs[j].Payload, "MUTATED-SLICE-CAP-CHECK"...)
		}
		for j := 1; j < len(msgs); j += 2 {
			if !bytes.Equal(msgs[j].Payload, resp.Items[i].Read.Messages[j].Payload) {
				t.Fatalf("reads[%d][%d].Payload corrupted by neighbor mutation/append", i, j)
			}
		}
		if i%2 == 0 {
			gotHeads.Items[i].Head.Message.Payload = append(gotHeads.Items[i].Head.Message.Payload, "MUTATED"...)
		}
	}
	for i := 1; i < numChannels; i += 2 {
		if headResp.Items[i].Err != nil {
			continue
		}
		if !bytes.Equal(gotHeads.Items[i].Head.Message.Payload, headResp.Items[i].Head.Message.Payload) {
			t.Fatalf("heads[%d].Payload corrupted by neighbor mutation/append", i)
		}
	}
}
