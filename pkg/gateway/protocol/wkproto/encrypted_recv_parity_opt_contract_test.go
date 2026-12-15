package wkproto_test

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/gateway"
	adapterpkg "github.com/WuKongIM/WuKongIM/pkg/gateway/protocol/wkproto"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/testkit"
	codec "github.com/WuKongIM/WuKongIM/pkg/protocol/codec"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/wkprotoenc"
)

// TestHotspot14EncryptedRecvWireParityContract verifies that zero-alloc hex
// MsgKey sealing + EncodeRecvWithMsgKeyInto produces wire-identical bytes to
// SealRecvPacket + EncodeFrame across protocol versions and packet flags
// without mutating the caller's RecvPacket.
func TestHotspot14EncryptedRecvWireParityContract(t *testing.T) {
	adapter := adapterpkg.New()
	proto := codec.New()

	keys := wkprotoenc.SessionKeys{
		AESKey: []byte("1234567890abcdef"),
		AESIV:  []byte("abcdef1234567890"),
	}
	sessionCrypto, err := wkprotoenc.NewSessionCrypto(keys)
	if err != nil {
		t.Fatalf("NewSessionCrypto() error = %v", err)
	}

	versions := []uint8{1, 2, 3, 4, 5, uint8(frame.LatestVersion)}
	packets := []*frame.RecvPacket{
		{
			MessageID:   42,
			MessageSeq:  9,
			ClientMsgNo: "cmsg-basic",
			Timestamp:   1700000000,
			FromUID:     "sender-1",
			ChannelID:   "group-1",
			ChannelType: frame.ChannelTypeGroup,
			Payload:     []byte("hello-encrypted-world"),
		},
		{
			Framer:      frame.Framer{RedDot: true},
			Setting:     frame.SettingTopic,
			Topic:       "topic-alpha",
			Expire:      3600,
			MessageID:   1001,
			MessageSeq:  77,
			ClientMsgNo: "cmsg-topic",
			Timestamp:   1700000123,
			FromUID:     "sender-2",
			ChannelID:   "u1@u2",
			ChannelType: frame.ChannelTypePerson,
			Payload:     nil,
		},
		{
			Setting:     frame.SettingStream,
			StreamFlag:  frame.StreamFlagIng,
			StreamNo:    "stream-1",
			StreamId:    99,
			MessageID:   2002,
			MessageSeq:  105,
			ClientMsgNo: "cmsg-stream",
			Timestamp:   1700000456,
			FromUID:     "sender-3",
			ChannelID:   "group-stream",
			ChannelType: frame.ChannelTypeGroup,
			Payload:     []byte("chunk-payload-bytes"),
		},
	}

	for _, version := range versions {
		encSess := testkit.NewProtocolSession()
		encSess.SetValue(gateway.SessionValueProtocolVersion, version)
		encSess.SetValue(gateway.SessionValueEncryptionEnabled, true)
		encSess.SetValue(gateway.SessionValueAESKey, keys.AESKey)
		encSess.SetValue(gateway.SessionValueAESIV, keys.AESIV)
		encSess.SetValue(gateway.SessionValueCrypto, sessionCrypto)

		for idx, orig := range packets {
			t.Run(fmt.Sprintf("v%d_case%d", version, idx), func(t *testing.T) {
				origPayloadCopy := append([]byte(nil), orig.Payload...)
				origMsgKey := orig.MsgKey

				refSealed, err := wkprotoenc.SealRecvPacket(orig, keys)
				if err != nil {
					t.Fatalf("SealRecvPacket: %v", err)
				}
				wantWire, err := proto.EncodeFrame(refSealed, version)
				if err != nil {
					t.Fatalf("reference EncodeFrame: %v", err)
				}

				gotEncode, err := adapter.Encode(encSess, orig, session.OutboundMeta{})
				if err != nil {
					t.Fatalf("Adapter.Encode: %v", err)
				}
				if !bytes.Equal(gotEncode, wantWire) {
					t.Fatalf("Adapter.Encode wire mismatch (got %dB, want %dB)", len(gotEncode), len(wantWire))
				}

				gotOwned, rel, err := adapter.EncodeOwned(encSess, orig, session.OutboundMeta{})
				if err != nil {
					t.Fatalf("Adapter.EncodeOwned: %v", err)
				}
				ownedCopy := append([]byte(nil), gotOwned...)
				rel.ReleasePayload()
				if !bytes.Equal(ownedCopy, wantWire) {
					t.Fatalf("Adapter.EncodeOwned wire mismatch (got %dB, want %dB)", len(ownedCopy), len(wantWire))
				}

				// Caller RecvPacket must remain untouched.
				if orig.MsgKey != origMsgKey || !bytes.Equal(orig.Payload, origPayloadCopy) {
					t.Fatalf("caller RecvPacket mutated: msgKey=%q payload=%q", orig.MsgKey, orig.Payload)
				}
			})
		}
	}
}
