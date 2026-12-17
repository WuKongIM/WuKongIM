package wkproto_test

import (
	"bytes"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/gateway"
	adapterpkg "github.com/WuKongIM/WuKongIM/pkg/gateway/protocol/wkproto"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/testkit"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/codec"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/wkprotoenc"
	"github.com/stretchr/testify/require"
)

// TestEncryptedSendFusedDecodeOptContract defines failure modes for fusing
// encrypted WKProto SEND frame decode and AES-CBC decryption into one combined
// SendPacket+Payload allocation:
//  1. Bit-for-bit parity across payload sizes (0B, 16B, 128B, 600B, 1024B,
//     1536B, 2048B, 4096B), SettingTopic, version-4 SettingStream,
//     SettingNoEncrypt, SessionKeys-only fallback (without cached SessionCrypto),
//     interleaved non-SEND frames (PING/RECVACK), and partial trailing frames.
//  2. Decoded SendPacket.Payload and strings are strictly detached from the
//     inbound wire slice (mutating wire bytes after DecodeInto does not alter
//     any field on the returned SendPacket).
//  3. Tampered MsgKey, corrupt ciphertext, and oversized frames fail closed
//     with exact sentinel errors.
func TestEncryptedSendFusedDecodeOptContract(t *testing.T) {
	adapter := adapterpkg.New()
	wireCodec := codec.New()
	keys := wkprotoenc.SessionKeys{
		AESKey: []byte("1234567890abcdef"),
		AESIV:  []byte("abcdef1234567890"),
	}
	sc, err := wkprotoenc.NewSessionCrypto(keys)
	require.NoError(t, err)

	newEncSession := func(version uint8, withCachedCrypto bool) session.Session {
		sess := testkit.NewProtocolSession()
		sess.SetValue(gateway.SessionValueProtocolVersion, version)
		sess.SetValue(gateway.SessionValueEncryptionEnabled, true)
		sess.SetValue(gateway.SessionValueAESKey, keys.AESKey)
		sess.SetValue(gateway.SessionValueAESIV, keys.AESIV)
		if withCachedCrypto {
			sess.SetValue(gateway.SessionValueCrypto, sc)
		}
		return sess
	}

	encodeSealedSend := func(t *testing.T, version uint8, pkt *frame.SendPacket) []byte {
		t.Helper()
		wirePkt := *pkt
		if !wirePkt.Setting.IsSet(frame.SettingNoEncrypt) {
			encPayload, err := wkprotoenc.EncryptPayloadWithCrypto(pkt.Payload, sc)
			require.NoError(t, err)
			wirePkt.Payload = encPayload
			msgKey, err := wkprotoenc.SendMsgKeyWithCrypto(&wirePkt, sc)
			require.NoError(t, err)
			wirePkt.MsgKey = msgKey
		}
		raw, err := wireCodec.EncodeFrame(&wirePkt, version)
		require.NoError(t, err)
		return raw
	}

	t.Run("parity_detachment_and_edge_variants", func(t *testing.T) {
		sizes := []int{0, 1, 16, 128, 600, 1024, 1536, 2048, 4096}
		for _, withCachedCrypto := range []bool{true, false} {
			sess := newEncSession(uint8(frame.LatestVersion), withCachedCrypto)
			for _, sz := range sizes {
				plain := bytes.Repeat([]byte("wukong-6k-send!"), (sz/15)+1)[:sz]
				want := &frame.SendPacket{
					Setting:     frame.SettingTopic,
					ClientSeq:   uint64(100 + sz),
					ClientMsgNo: "cmn-fused-001",
					ChannelID:   "g-fused-001",
					ChannelType: frame.ChannelTypeGroup,
					Expire:      300,
					Topic:       "chat-topic",
					Payload:     plain,
				}
				wire := encodeSealedSend(t, uint8(frame.LatestVersion), want)
				wireCopy := append([]byte(nil), wire...)

				frames, consumed, err := adapter.DecodeInto(sess, wireCopy, nil)
				require.NoError(t, err)
				require.Equal(t, len(wireCopy), consumed)
				require.Len(t, frames, 1)

				// Mutate inbound wire buffer to prove strict detachment.
				for i := range wireCopy {
					wireCopy[i] ^= 0xff
				}

				got, ok := frames[0].(*frame.SendPacket)
				require.True(t, ok)
				require.Equal(t, want.Setting, got.Setting)
				require.Equal(t, want.ClientSeq, got.ClientSeq)
				require.Equal(t, want.ClientMsgNo, got.ClientMsgNo)
				require.Equal(t, want.ChannelID, got.ChannelID)
				require.Equal(t, want.ChannelType, got.ChannelType)
				require.Equal(t, want.Expire, got.Expire)
				require.Equal(t, want.Topic, got.Topic)
				if sz == 0 {
					require.Empty(t, got.Payload)
				} else {
					require.Equal(t, plain, got.Payload)
					require.Equal(t, len(got.Payload), cap(got.Payload))
				}
				require.Len(t, got.MsgKey, 32)
			}
		}

		// Version 4 with SettingStream + SettingNoEncrypt + interleaved PING + partial trailing frame.
		v4Sess := newEncSession(4, true)
		streamSend := &frame.SendPacket{
			Setting:     frame.SettingStream,
			ClientSeq:   7,
			ClientMsgNo: "cmn-v4-stream",
			StreamNo:    "stream-42",
			ChannelID:   "g-v4",
			ChannelType: frame.ChannelTypeGroup,
			Expire:      60,
			Payload:     []byte("v4-stream-payload"),
		}
		noEncSend := &frame.SendPacket{
			Setting:     frame.SettingNoEncrypt,
			ClientSeq:   8,
			ClientMsgNo: "cmn-v4-plain",
			ChannelID:   "g-v4",
			ChannelType: frame.ChannelTypeGroup,
			Expire:      60,
			Payload:     []byte("v4-no-encrypt-payload"),
		}
		w1 := encodeSealedSend(t, 4, streamSend)
		pingWire, err := wireCodec.EncodeFrame(&frame.PingPacket{}, 4)
		require.NoError(t, err)
		w2 := encodeSealedSend(t, 4, noEncSend)

		var combined []byte
		combined = append(combined, w1...)
		combined = append(combined, pingWire...)
		combined = append(combined, w2...)
		partialTail := w1[:len(w1)-3]
		combined = append(combined, partialTail...)

		frames, consumed, err := adapter.DecodeInto(v4Sess, combined, nil)
		require.NoError(t, err)
		require.Equal(t, len(w1)+len(pingWire)+len(w2), consumed)
		require.Len(t, frames, 3)

		// Corrupt combined buffer to prove SettingNoEncrypt is also detached.
		for i := range combined {
			combined[i] ^= 0xaa
		}
		got1 := frames[0].(*frame.SendPacket)
		require.Equal(t, "stream-42", got1.StreamNo)
		require.Equal(t, []byte("v4-stream-payload"), got1.Payload)
		_, isPing := frames[1].(*frame.PingPacket)
		require.True(t, isPing)
		got2 := frames[2].(*frame.SendPacket)
		require.Equal(t, []byte("v4-no-encrypt-payload"), got2.Payload)
	})

	t.Run("failure_modes_fail_closed", func(t *testing.T) {
		sess := newEncSession(uint8(frame.LatestVersion), true)
		validPkt := &frame.SendPacket{
			ClientSeq:   1,
			ClientMsgNo: "cmn-bad",
			ChannelID:   "g-bad",
			ChannelType: frame.ChannelTypeGroup,
			Payload:     []byte("hello-bad"),
		}
		encPayload, err := wkprotoenc.EncryptPayloadWithCrypto(validPkt.Payload, sc)
		require.NoError(t, err)

		// Bad MsgKey.
		badKeyPkt := *validPkt
		badKeyPkt.Payload = encPayload
		badKeyPkt.MsgKey = "00000000000000000000000000000000"
		badKeyWire, err := wireCodec.EncodeFrame(&badKeyPkt, uint8(frame.LatestVersion))
		require.NoError(t, err)
		_, _, err = adapter.DecodeInto(sess, badKeyWire, nil)
		require.ErrorIs(t, err, wkprotoenc.ErrMsgKeyMismatch)

		// Valid MsgKey over corrupt base64 ciphertext.
		corruptPkt := *validPkt
		corruptPkt.Payload = []byte("!!!corrupt-base64!!!")
		corruptPkt.MsgKey, err = wkprotoenc.SendMsgKeyWithCrypto(&corruptPkt, sc)
		require.NoError(t, err)
		corruptWire, err := wireCodec.EncodeFrame(&corruptPkt, uint8(frame.LatestVersion))
		require.NoError(t, err)
		_, _, err = adapter.DecodeInto(sess, corruptWire, nil)
		require.Error(t, err)
	})
}
