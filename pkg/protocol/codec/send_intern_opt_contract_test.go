package codec

import (
	"bytes"
	"fmt"
	"sync"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

// TestPopulateSendPacketInternOptContract defines all failure modes for
// bounded 4-way 2-hit string interning of ChannelID and Topic in
// RawSendFrame.PopulateSendPacket before implementation:
//  1. All SendPacket fields (ClientMsgNo, StreamNo, ChannelID, MsgKey, Topic,
//     Payload, Setting, Expire, ClientSeq, ChannelType, Framer) are preserved
//     identically across normal, empty, and oversized (>96B) inputs.
//  2. Mutating raw wire slices after PopulateSendPacket never mutates any
//     string field on dst.
//  3. Warm repeated ChannelID + Topic allocate 0 objects when no unique string
//     fields (ClientMsgNo/StreamNo/MsgKey) are present.
//  4. Realistic encrypted SEND (32B ClientMsgNo + 32B MsgKey + 24B ChannelID +
//     12B Topic) shrinks arena allocation from >=96 B/op down to <=64 B/op once
//     ChannelID and Topic are warm in the intern table.
//  5. Concurrent calls under -race are data-race-free.
func TestPopulateSendPacketInternOptContract(t *testing.T) {
	// 1 & 2. Full field parity and wire buffer detachment.
	clientMsgNo := []byte("0123456789abcdef0123456789abcdef")
	streamNo := []byte("stream-1")
	channelID := []byte("u-000101@u-000202-hotch")
	msgKey := []byte("fedcba9876543210fedcba9876543210")
	topic := []byte("chat.general")
	payload := []byte("hello-payload")

	raw := RawSendFrame{
		Framer:         frame.Framer{FrameType: frame.SEND, RedDot: true, SyncOnce: true},
		Setting:        frame.SettingTopic,
		ClientSeq:      42,
		ChannelType:    1,
		Expire:         300,
		ClientMsgNoRaw: append([]byte(nil), clientMsgNo...),
		StreamNoRaw:    append([]byte(nil), streamNo...),
		ChannelIDRaw:   append([]byte(nil), channelID...),
		MsgKeyRaw:      append([]byte(nil), msgKey...),
		TopicRaw:       append([]byte(nil), topic...),
	}
	var dst frame.SendPacket
	raw.PopulateSendPacket(&dst, payload)

	// Scrub all raw slices to verify detachment.
	clear(raw.ClientMsgNoRaw)
	clear(raw.StreamNoRaw)
	clear(raw.ChannelIDRaw)
	clear(raw.MsgKeyRaw)
	clear(raw.TopicRaw)

	if dst.ClientMsgNo != string(clientMsgNo) ||
		dst.StreamNo != string(streamNo) ||
		dst.ChannelID != string(channelID) ||
		dst.MsgKey != string(msgKey) ||
		dst.Topic != string(topic) ||
		!bytes.Equal(dst.Payload, payload) ||
		dst.ClientSeq != 42 || dst.ChannelType != 1 || dst.Expire != 300 || !dst.RedDot || !dst.SyncOnce {
		t.Fatalf("PopulateSendPacket mismatch: %+v", dst)
	}

	// Oversized (>96B) ChannelID & Topic bypass interning cleanly.
	longCh := bytes.Repeat([]byte("c"), 120)
	longTopic := bytes.Repeat([]byte("t"), 110)
	rawLong := RawSendFrame{ChannelIDRaw: append([]byte(nil), longCh...), TopicRaw: append([]byte(nil), longTopic...)}
	var dstLong frame.SendPacket
	rawLong.PopulateSendPacket(&dstLong, nil)
	clear(rawLong.ChannelIDRaw)
	clear(rawLong.TopicRaw)
	if dstLong.ChannelID != string(longCh) || dstLong.Topic != string(longTopic) {
		t.Fatalf("oversized PopulateSendPacket mismatch: len(ch)=%d len(topic)=%d", len(dstLong.ChannelID), len(dstLong.Topic))
	}

	// 3 & 4. Warm allocation budgets.
	if !raceEnabled {
		rawOnlyInternable := RawSendFrame{
			ChannelIDRaw: channelID,
			TopicRaw:     topic,
		}
		var warmDst frame.SendPacket
		for i := 0; i < 4; i++ {
			rawOnlyInternable.PopulateSendPacket(&warmDst, payload)
		}
		zeroAllocs := testing.AllocsPerRun(100, func() {
			rawOnlyInternable.PopulateSendPacket(&warmDst, payload)
		})
		if zeroAllocs != 0 {
			t.Fatalf("warm intern-only PopulateSendPacket allocs = %.1f/op, want 0", zeroAllocs)
		}

		// Realistic encrypted SEND: 32B ClientMsgNo + 32B MsgKey (=64B) + warm 23B ChannelID + 12B Topic.
		rawEnc := RawSendFrame{
			ClientMsgNoRaw: clientMsgNo,
			MsgKeyRaw:      msgKey,
			ChannelIDRaw:   channelID,
			TopicRaw:       topic,
		}
		for i := 0; i < 4; i++ {
			rawEnc.PopulateSendPacket(&warmDst, payload)
		}
		res := testing.Benchmark(func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				rawEnc.PopulateSendPacket(&warmDst, payload)
			}
		})
		if gotBytes := res.AllocedBytesPerOp(); gotBytes > 64 {
			t.Fatalf("warm encrypted PopulateSendPacket AllocedBytesPerOp = %d B/op, want <= 64 B/op (ClientMsgNo+MsgKey only)", gotBytes)
		}
	}

	// 5. Concurrent -race stress.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(gid int) {
			defer wg.Done()
			var local frame.SendPacket
			for i := 0; i < 200; i++ {
				ch := fmt.Sprintf("u-%04d@u-%04d", gid%4, i%32)
				tp := fmt.Sprintf("topic-%d", i%8)
				r := RawSendFrame{
					ClientMsgNoRaw: clientMsgNo,
					MsgKeyRaw:      msgKey,
					ChannelIDRaw:   []byte(ch),
					TopicRaw:       []byte(tp),
				}
				r.PopulateSendPacket(&local, payload)
				if local.ChannelID != ch || local.Topic != tp || local.MsgKey != string(msgKey) {
					t.Errorf("race mismatch: got ch=%q topic=%q", local.ChannelID, local.Topic)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}
