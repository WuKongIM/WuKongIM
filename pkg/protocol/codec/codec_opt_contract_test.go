package codec

import (
	"bytes"
	"strings"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

func TestDecodeRecvAndSendStringIsolationAndVersions(t *testing.T) {
	t.Parallel()

	p := New()
	versions := []uint8{1, 2, 3, 4, frame.LatestVersion}

	t.Run("recv_all_fields_versions_and_buffer_mutation", func(t *testing.T) {
		for _, ver := range versions {
			for _, largeStrings := range []bool{false, true} {
				prefix := "small-"
				if largeStrings {
					prefix = strings.Repeat("L", 120)
				}
				want := &frame.RecvPacket{
					Setting:     frame.SettingNoEncrypt | frame.SettingTopic | frame.SettingStream,
					MsgKey:      prefix + "msgkey",
					FromUID:     prefix + "from",
					ChannelID:   prefix + "chan",
					ChannelType: 2,
					Expire:      3600,
					ClientMsgNo: prefix + "cmn",
					StreamFlag:  frame.StreamFlagIng,
					StreamNo:    prefix + "stream",
					StreamId:    42,
					MessageID:   123456789,
					MessageSeq:  9876,
					Timestamp:   1700000000,
					Topic:       prefix + "topic",
					Payload:     []byte("hello-\x00-payload"),
				}
				raw, err := p.EncodeFrame(want, ver)
				if err != nil {
					t.Fatalf("v%d EncodeFrame: %v", ver, err)
				}
				gotFrame, consumed, err := p.DecodeFrame(raw, ver)
				if err != nil || consumed != len(raw) {
					t.Fatalf("v%d DecodeFrame = %v, consumed=%d/%d", ver, err, consumed, len(raw))
				}
				got := gotFrame.(*frame.RecvPacket)
				// Overwrite raw buffer completely to prove all decoded strings are independent copies.
				for i := range raw {
					raw[i] = 0xFF
				}
				if got.MsgKey != want.MsgKey || got.FromUID != want.FromUID || got.ChannelID != want.ChannelID || got.ClientMsgNo != want.ClientMsgNo || got.Topic != want.Topic {
					t.Fatalf("v%d string mismatch after raw clobber: got=%+v want=%+v", ver, got, want)
				}
				if ver >= 2 && ver < 5 && got.StreamNo != want.StreamNo {
					t.Fatalf("v%d StreamNo=%q want %q", ver, got.StreamNo, want.StreamNo)
				}
			}
		}
	})

	t.Run("send_all_fields_versions_and_buffer_mutation", func(t *testing.T) {
		for _, ver := range versions {
			for _, largeStrings := range []bool{false, true} {
				prefix := "s-"
				if largeStrings {
					prefix = strings.Repeat("S", 120)
				}
				want := &frame.SendPacket{
					Setting:     frame.SettingNoEncrypt | frame.SettingTopic | frame.SettingStream,
					ClientSeq:   1234,
					ClientMsgNo: prefix + "cmn",
					StreamNo:    prefix + "stream",
					ChannelID:   prefix + "chan",
					ChannelType: 1,
					Expire:      60,
					MsgKey:      prefix + "msgkey",
					Topic:       prefix + "topic",
					Payload:     []byte("send-payload"),
				}
				raw, err := p.EncodeFrame(want, ver)
				if err != nil {
					t.Fatalf("v%d EncodeFrame: %v", ver, err)
				}
				gotFrame, consumed, err := p.DecodeFrame(raw, ver)
				if err != nil || consumed != len(raw) {
					t.Fatalf("v%d DecodeFrame = %v, consumed=%d/%d", ver, err, consumed, len(raw))
				}
				got := gotFrame.(*frame.SendPacket)
				for i := range raw {
					raw[i] = 0xEE
				}
				if got.ClientMsgNo != want.ClientMsgNo || got.ChannelID != want.ChannelID || got.MsgKey != want.MsgKey || got.Topic != want.Topic {
					t.Fatalf("v%d string mismatch after raw clobber: got=%+v want=%+v", ver, got, want)
				}
				if ver >= 2 && ver < 5 && got.StreamNo != want.StreamNo {
					t.Fatalf("v%d StreamNo=%q want %q", ver, got.StreamNo, want.StreamNo)
				}
			}
		}
	})

	t.Run("empty_strings_and_truncated_errors", func(t *testing.T) {
		recvEmpty := &frame.RecvPacket{Setting: frame.SettingNoEncrypt, ChannelType: 1, MessageID: 1, MessageSeq: 1}
		raw, err := p.EncodeFrame(recvEmpty, frame.LatestVersion)
		if err != nil {
			t.Fatalf("EncodeFrame empty recv: %v", err)
		}
		got, _, err := p.DecodeFrame(raw, frame.LatestVersion)
		if err != nil {
			t.Fatalf("DecodeFrame empty recv: %v", err)
		}
		rp := got.(*frame.RecvPacket)
		if rp.MsgKey != "" || rp.FromUID != "" || rp.ChannelID != "" || rp.ClientMsgNo != "" {
			t.Fatalf("expected empty strings, got %+v", rp)
		}
		// Truncated bodies must fail cleanly without panicking.
		body := raw[2:]
		for cut := 0; cut < len(body); cut++ {
			_, err := decodeRecvFramer(frame.Framer{FrameType: frame.RECV}, body[:cut], frame.LatestVersion)
			if err == nil {
				t.Fatalf("expected error for truncated recv body len=%d/%d", cut, len(body))
			}
		}
		sendEmpty := &frame.SendPacket{Setting: frame.SettingNoEncrypt, ClientSeq: 1, ChannelType: 1}
		sraw, err := p.EncodeFrame(sendEmpty, frame.LatestVersion)
		if err != nil {
			t.Fatalf("EncodeFrame empty send: %v", err)
		}
		sbody := sraw[2:]
		for cut := 0; cut < len(sbody); cut++ {
			_, err := decodeSendFramer(frame.Framer{FrameType: frame.SEND}, sbody[:cut], frame.LatestVersion)
			if err == nil {
				t.Fatalf("expected error for truncated send body len=%d/%d", cut, len(sbody))
			}
		}
	})
}

func BenchmarkDecodeRecvFrame(b *testing.B) {
	p := New()
	pkt := &frame.RecvPacket{
		Setting:     frame.SettingNoEncrypt,
		MsgKey:      "a1b2c3d4e5f6g7h8",
		FromUID:     "paced-user-0123",
		ChannelID:   "paced-recv-channel-0456",
		ChannelType: 1,
		ClientMsgNo: "paced-recv-987654",
		MessageID:   987654,
		MessageSeq:  987654,
		Timestamp:   1700000000,
		Payload:     bytes.Repeat([]byte{'p'}, 1024),
	}
	raw, err := p.EncodeFrame(pkt, frame.LatestVersion)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := p.DecodeFrame(raw, frame.LatestVersion); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDecodeSendFrame(b *testing.B) {
	p := New()
	pkt := &frame.SendPacket{
		Setting:     frame.SettingNoEncrypt,
		ClientSeq:   42,
		ClientMsgNo: "paced-tcp-424242",
		ChannelID:   "person-1234",
		ChannelType: 1,
		MsgKey:      "a1b2c3d4e5f6g7h8",
		Payload:     bytes.Repeat([]byte{'s'}, 1024),
	}
	raw, err := p.EncodeFrame(pkt, frame.LatestVersion)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := p.DecodeFrame(raw, frame.LatestVersion); err != nil {
			b.Fatal(err)
		}
	}
}
