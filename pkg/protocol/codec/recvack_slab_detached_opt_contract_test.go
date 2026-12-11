package codec

import (
	"bytes"
	"errors"
	"sync"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

func TestRecvackSlabAndDetachedDecodeFailureModes(t *testing.T) {
	proto := New()

	t.Run("recvack_slab_distinct_immutable_addresses_across_rollovers", func(t *testing.T) {
		const total = 200
		seenPtrs := make(map[*frame.RecvackPacket]struct{}, total)
		retained := make([]*frame.RecvackPacket, 0, total)

		for i := 1; i <= total; i++ {
			want := &frame.RecvackPacket{
				MessageID:  int64(10_000 + i),
				MessageSeq: uint64(20_000 + i),
			}
			wire, err := proto.EncodeFrame(want, frame.LatestVersion)
			if err != nil {
				t.Fatalf("EncodeFrame(%d): %v", i, err)
			}
			f, n, err := proto.DecodeFrame(wire, frame.LatestVersion)
			if err != nil {
				t.Fatalf("DecodeFrame(%d): %v", i, err)
			}
			if n != len(wire) {
				t.Fatalf("DecodeFrame(%d) consumed=%d want=%d", i, n, len(wire))
			}
			got, ok := f.(*frame.RecvackPacket)
			if !ok {
				t.Fatalf("DecodeFrame(%d) type=%T want *frame.RecvackPacket", i, f)
			}
			if _, dup := seenPtrs[got]; dup {
				t.Fatalf("DecodeFrame(%d) reused previously returned *frame.RecvackPacket address %p", i, got)
			}
			seenPtrs[got] = struct{}{}
			retained = append(retained, got)
		}

		// Verify earlier retained packets were never overwritten by later decodes.
		for i, got := range retained {
			wantID := int64(10_000 + i + 1)
			wantSeq := uint64(20_000 + i + 1)
			if got.MessageID != wantID || got.MessageSeq != wantSeq {
				t.Fatalf("retained[%d] = (%d, %d), want (%d, %d)", i, got.MessageID, got.MessageSeq, wantID, wantSeq)
			}
		}
	})

	t.Run("recvack_slab_concurrent_decode_and_truncated_input", func(t *testing.T) {
		wire, err := proto.EncodeFrame(&frame.RecvackPacket{
			MessageID:  4242,
			MessageSeq: 8484,
		}, frame.LatestVersion)
		if err != nil {
			t.Fatalf("EncodeFrame: %v", err)
		}

		// Truncated RECVACK body with valid header must fail without poisoning pool.
		corrupt := append([]byte(nil), wire...)
		corrupt[1] = 4 // RemainingLength = 4 (too short for int64 MessageID)
		corrupt = corrupt[:6]
		if _, _, err := proto.DecodeFrame(corrupt, frame.LatestVersion); err == nil {
			t.Fatal("DecodeFrame(corrupt recvack) = nil, want error")
		}

		var wg sync.WaitGroup
		errCh := make(chan error, 8)
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for i := 0; i < 128; i++ {
					wantID := int64(id*1000 + i + 1)
					wantSeq := uint64(id*1000 + i + 100)
					raw, err := proto.EncodeFrame(&frame.RecvackPacket{
						MessageID:  wantID,
						MessageSeq: wantSeq,
					}, frame.LatestVersion)
					if err != nil {
						errCh <- err
						return
					}
					f, _, err := proto.DecodeFrame(raw, frame.LatestVersion)
					if err != nil {
						errCh <- err
						return
					}
					pkt := f.(*frame.RecvackPacket)
					if pkt.MessageID != wantID || pkt.MessageSeq != wantSeq {
						errCh <- errors.New("recvack fields corrupted under concurrent decode")
						return
					}
				}
			}(g)
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("concurrent recvack decode error: %v", err)
		}
	})

	t.Run("decode_frame_detached_isolates_payload_across_tiers_and_versions", func(t *testing.T) {
		sizes := []int{0, 1, 32, 33, 128, 129, 256, 257, 512, 513, 1024, 1025, 4096}
		versions := []uint8{3, 4, 5, frame.LatestVersion}

		for _, ver := range versions {
			for _, size := range sizes {
				payload := bytes.Repeat([]byte{byte(size%251 + 1)}, size)

				recvWant := &frame.RecvPacket{
					Setting:     frame.SettingNoEncrypt | frame.SettingTopic,
					MsgKey:      "mk-detached",
					FromUID:     "sender-1",
					ChannelID:   "chan-1",
					ChannelType: 2,
					Expire:      60,
					ClientMsgNo: "cmn-recv",
					MessageID:   9001,
					MessageSeq:  77,
					Timestamp:   1700000000,
					Topic:       "topic-a",
					Payload:     payload,
				}
				wireRecv, err := proto.EncodeFrame(recvWant, ver)
				if err != nil {
					t.Fatalf("EncodeFrame(RECV v=%d size=%d): %v", ver, size, err)
				}
				wireCopy := append([]byte(nil), wireRecv...)
				f, n, err := proto.DecodeFrameDetached(wireCopy, ver)
				if err != nil || n != len(wireCopy) {
					t.Fatalf("DecodeFrameDetached(RECV v=%d size=%d) n=%d err=%v", ver, size, n, err)
				}
				// Overwrite wireCopy immediately to verify complete payload detachment.
				for i := range wireCopy {
					wireCopy[i] = 0xAA
				}
				recvGot := f.(*frame.RecvPacket)
				if !bytes.Equal(recvGot.Payload, payload) {
					t.Fatalf("RECV v=%d size=%d payload corrupted after source mutation", ver, size)
				}
				if cap(recvGot.Payload) != len(recvGot.Payload) {
					t.Fatalf("RECV v=%d size=%d cap(Payload)=%d want %d", ver, size, cap(recvGot.Payload), len(recvGot.Payload))
				}
				if recvGot.FromUID != recvWant.FromUID || recvGot.ChannelID != recvWant.ChannelID ||
					recvGot.ClientMsgNo != recvWant.ClientMsgNo || recvGot.Topic != recvWant.Topic ||
					recvGot.MessageID != recvWant.MessageID || recvGot.MessageSeq != recvWant.MessageSeq {
					t.Fatalf("RECV v=%d size=%d metadata mismatch: got %+v", ver, size, recvGot)
				}

				sendWant := &frame.SendPacket{
					Setting:     frame.SettingNoEncrypt | frame.SettingTopic,
					ClientSeq:   123,
					ClientMsgNo: "cmn-send",
					ChannelID:   "chan-2",
					ChannelType: 1,
					Expire:      120,
					MsgKey:      "mk-send",
					Topic:       "topic-b",
					Payload:     payload,
				}
				wireSend, err := proto.EncodeFrame(sendWant, ver)
				if err != nil {
					t.Fatalf("EncodeFrame(SEND v=%d size=%d): %v", ver, size, err)
				}
				wireSendCopy := append([]byte(nil), wireSend...)
				sf, sn, err := proto.DecodeFrameDetached(wireSendCopy, ver)
				if err != nil || sn != len(wireSendCopy) {
					t.Fatalf("DecodeFrameDetached(SEND v=%d size=%d) n=%d err=%v", ver, size, sn, err)
				}
				for i := range wireSendCopy {
					wireSendCopy[i] = 0x55
				}
				sendGot := sf.(*frame.SendPacket)
				if !bytes.Equal(sendGot.Payload, payload) {
					t.Fatalf("SEND v=%d size=%d payload corrupted after source mutation", ver, size)
				}
				if cap(sendGot.Payload) != len(sendGot.Payload) {
					t.Fatalf("SEND v=%d size=%d cap(Payload)=%d want %d", ver, size, cap(sendGot.Payload), len(sendGot.Payload))
				}
				if sendGot.ClientSeq != sendWant.ClientSeq || sendGot.ClientMsgNo != sendWant.ClientMsgNo ||
					sendGot.ChannelID != sendWant.ChannelID || sendGot.Topic != sendWant.Topic {
					t.Fatalf("SEND v=%d size=%d metadata mismatch: got %+v", ver, size, sendGot)
				}
			}
		}
	})

	t.Run("decode_sendack_into_resets_stale_fields_and_handles_incomplete", func(t *testing.T) {
		ack1 := &frame.SendackPacket{
			MessageID:   1001,
			ClientSeq:   7,
			MessageSeq:  9,
			ReasonCode:  frame.ReasonSuccess,
			ClientMsgNo: "msg-with-no",
		}
		wire1, err := proto.EncodeFrame(ack1, frame.LatestVersion)
		if err != nil {
			t.Fatalf("EncodeFrame(ack1): %v", err)
		}
		var dst frame.SendackPacket
		n, matched, err := proto.DecodeSendackInto(&dst, wire1[:len(wire1)-1], frame.LatestVersion)
		if err != nil || n != 0 || !matched {
			t.Fatalf("incomplete SENDACK: n=%d matched=%v err=%v", n, matched, err)
		}
		n, matched, err = proto.DecodeSendackInto(&dst, wire1, frame.LatestVersion)
		if err != nil || n != len(wire1) || !matched {
			t.Fatalf("ack1: n=%d matched=%v err=%v", n, matched, err)
		}
		if dst.MessageID != 1001 || dst.ClientSeq != 7 || dst.MessageSeq != 9 || dst.ClientMsgNo != "msg-with-no" {
			t.Fatalf("ack1 mismatch: %+v", dst)
		}

		// Decode a second SENDACK with empty ClientMsgNo into the same struct; stale ClientMsgNo must be cleared.
		ack2 := &frame.SendackPacket{
			MessageID:  2002,
			ClientSeq:  8,
			MessageSeq: 10,
			ReasonCode: frame.ReasonSystemBusy,
		}
		wire2, err := proto.EncodeFrame(ack2, frame.LatestVersion)
		if err != nil {
			t.Fatalf("EncodeFrame(ack2): %v", err)
		}
		n, matched, err = proto.DecodeSendackInto(&dst, wire2, frame.LatestVersion)
		if err != nil || n != len(wire2) || !matched {
			t.Fatalf("ack2: n=%d matched=%v err=%v", n, matched, err)
		}
		if dst.ClientMsgNo != "" || dst.MessageID != 2002 || dst.ReasonCode != frame.ReasonSystemBusy {
			t.Fatalf("ack2 stale field retained: %+v", dst)
		}

		// Non-SENDACK frame must report matched=false without error.
		pingWire, err := proto.EncodeFrame(&frame.PingPacket{}, frame.LatestVersion)
		if err != nil {
			t.Fatalf("EncodeFrame(ping): %v", err)
		}
		n, matched, err = proto.DecodeSendackInto(&dst, pingWire, frame.LatestVersion)
		if err != nil || n != 0 || matched {
			t.Fatalf("non-SENDACK: n=%d matched=%v err=%v", n, matched, err)
		}
	})

	t.Run("write_send_packet_matches_write_frame_exactly", func(t *testing.T) {
		pkt := &frame.SendPacket{
			Setting:     frame.SettingNoEncrypt | frame.SettingTopic,
			ClientSeq:   55,
			ClientMsgNo: "cmn-write",
			ChannelID:   "ch-write",
			ChannelType: 2,
			Expire:      300,
			MsgKey:      "mk",
			Topic:       "news",
			Payload:     []byte("hello-world"),
		}
		for _, ver := range []uint8{3, 4, 5, frame.LatestVersion} {
			var wantBuf, gotBuf bytes.Buffer
			if err := proto.WriteFrame(&wantBuf, pkt, ver); err != nil {
				t.Fatalf("WriteFrame(v=%d): %v", ver, err)
			}
			if err := proto.WriteSendPacket(&gotBuf, pkt, ver); err != nil {
				t.Fatalf("WriteSendPacket(v=%d): %v", ver, err)
			}
			if !bytes.Equal(gotBuf.Bytes(), wantBuf.Bytes()) {
				t.Fatalf("WriteSendPacket(v=%d) bytes mismatch", ver)
			}
		}

		// Oversized payload must return the exact same error as WriteFrame.
		tooBig := &frame.SendPacket{Payload: make([]byte, PayloadMaxSize+1)}
		var buf bytes.Buffer
		if err := proto.WriteSendPacket(&buf, tooBig, frame.LatestVersion); err == nil {
			t.Fatal("WriteSendPacket(oversized) = nil, want error")
		}
	})
}
