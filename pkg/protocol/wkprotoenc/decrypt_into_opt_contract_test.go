package wkprotoenc_test

import (
	"bytes"
	"encoding/base64"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/wkprotoenc"
	"github.com/stretchr/testify/require"
)

// TestDecryptIntoAndRawValidateOptContract defines failure modes for
// DecryptPayloadWithCryptoInto and ValidateRawSendWithCrypto before
// implementation:
//  1. DecryptPayloadWithCryptoInto matches DecryptPayloadWithCrypto bit-for-bit
//     across empty, unaligned, block-aligned, 600B, and 4 KiB payloads, returns
//     a capacity-capped slice, and runs at 0 allocs/op when dst has sufficient
//     capacity.
//  2. Invalid crypto, corrupt base64, non-block ciphertext, and bad PKCS7
//     padding all fail closed without panicking.
//  3. ValidateRawSendWithCrypto matches ValidateSendPacketWithCrypto bit-for-bit
//     (accepts exact keys, rejects tampered fields / wrong key length / nil
//     crypto) at 0 allocs/op.
func TestDecryptIntoAndRawValidateOptContract(t *testing.T) {
	keys := wkprotoenc.SessionKeys{
		AESKey: []byte("1234567890abcdef"),
		AESIV:  []byte("abcdef1234567890"),
	}
	sc, err := wkprotoenc.NewSessionCrypto(keys)
	require.NoError(t, err)

	sizes := []int{0, 1, 15, 16, 17, 128, 600, 1024, 4096}
	for _, sz := range sizes {
		plain := bytes.Repeat([]byte("aB3$"), (sz/4)+1)[:sz]
		enc, err := wkprotoenc.EncryptPayloadWithCrypto(plain, sc)
		require.NoError(t, err)

		want, err := wkprotoenc.DecryptPayloadWithCrypto(enc, sc)
		require.NoError(t, err)

		// Caller-supplied dst with sufficient capacity.
		dst := make([]byte, base64.StdEncoding.DecodedLen(len(enc)))
		got, err := wkprotoenc.DecryptPayloadWithCryptoInto(dst, enc, sc)
		require.NoError(t, err)
		require.Equal(t, want, got)
		if len(got) > 0 {
			require.Equal(t, len(got), cap(got), "returned slice capacity must be capped to len(plain)")
			require.Equal(t, &dst[0], &got[0], "must decrypt directly into caller dst")
		}

		// Nil or undersized dst allocates cleanly and preserves parity.
		gotNil, err := wkprotoenc.DecryptPayloadWithCryptoInto(nil, enc, sc)
		require.NoError(t, err)
		require.Equal(t, want, gotNil)

		smallDst := make([]byte, 1)
		gotSmall, err := wkprotoenc.DecryptPayloadWithCryptoInto(smallDst, enc, sc)
		require.NoError(t, err)
		require.Equal(t, want, gotSmall)
	}

	// Failure modes: fail closed.
	_, err = wkprotoenc.DecryptPayloadWithCryptoInto(make([]byte, 64), []byte("AAAA"), nil)
	require.ErrorIs(t, err, wkprotoenc.ErrMissingSessionKey)
	_, err = wkprotoenc.DecryptPayloadWithCryptoInto(make([]byte, 64), []byte("!!!not-base64!!!"), sc)
	require.Error(t, err)
	_, err = wkprotoenc.DecryptPayloadWithCryptoInto(make([]byte, 64), []byte(base64.StdEncoding.EncodeToString([]byte("short"))), sc)
	require.ErrorIs(t, err, wkprotoenc.ErrMissingSessionKey)
	badBlock := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0xff}, 16))
	_, err = wkprotoenc.DecryptPayloadWithCryptoInto(make([]byte, 64), []byte(badBlock), sc)
	require.Error(t, err)

	// ValidateRawSendWithCrypto parity & failure modes.
	payloadPlain := bytes.Repeat([]byte("hello-raw-send-"), 40)
	encPayload, err := wkprotoenc.EncryptPayloadWithCrypto(payloadPlain, sc)
	require.NoError(t, err)
	pkt := &frame.SendPacket{
		ClientSeq:   42,
		ClientMsgNo: "cmn-raw-001",
		ChannelID:   "g-raw-001",
		ChannelType: frame.ChannelTypeGroup,
		Payload:     encPayload,
	}
	msgKey, err := wkprotoenc.SendMsgKeyWithCrypto(pkt, sc)
	require.NoError(t, err)
	pkt.MsgKey = msgKey
	require.NoError(t, wkprotoenc.ValidateSendPacketWithCrypto(pkt, sc))

	require.NoError(t, wkprotoenc.ValidateRawSendWithCrypto(
		pkt.ClientSeq,
		[]byte(pkt.ClientMsgNo),
		[]byte(pkt.ChannelID),
		pkt.ChannelType,
		pkt.Payload,
		[]byte(pkt.MsgKey),
		sc,
	))
	require.ErrorIs(t, wkprotoenc.ValidateRawSendWithCrypto(
		pkt.ClientSeq+1, []byte(pkt.ClientMsgNo), []byte(pkt.ChannelID), pkt.ChannelType, pkt.Payload, []byte(pkt.MsgKey), sc,
	), wkprotoenc.ErrMsgKeyMismatch)
	require.ErrorIs(t, wkprotoenc.ValidateRawSendWithCrypto(
		pkt.ClientSeq, []byte(pkt.ClientMsgNo), []byte(pkt.ChannelID), pkt.ChannelType, pkt.Payload, []byte("short"), sc,
	), wkprotoenc.ErrMsgKeyMismatch)
	require.ErrorIs(t, wkprotoenc.ValidateRawSendWithCrypto(
		pkt.ClientSeq, []byte(pkt.ClientMsgNo), []byte(pkt.ChannelID), pkt.ChannelType, pkt.Payload, []byte(pkt.MsgKey), nil,
	), wkprotoenc.ErrMissingSessionKey)

	if !raceEnabled {
		dst := make([]byte, base64.StdEncoding.DecodedLen(len(encPayload)))
		decAllocs := testing.AllocsPerRun(200, func() {
			out, err := wkprotoenc.DecryptPayloadWithCryptoInto(dst, encPayload, sc)
			if err != nil || len(out) != len(payloadPlain) {
				t.Fatalf("unexpected (%d, %v)", len(out), err)
			}
		})
		require.Zero(t, decAllocs, "DecryptPayloadWithCryptoInto with sized dst must allocate 0")

		cmnBytes := []byte(pkt.ClientMsgNo)
		chBytes := []byte(pkt.ChannelID)
		mkBytes := []byte(pkt.MsgKey)
		valAllocs := testing.AllocsPerRun(200, func() {
			if err := wkprotoenc.ValidateRawSendWithCrypto(pkt.ClientSeq, cmnBytes, chBytes, pkt.ChannelType, encPayload, mkBytes, sc); err != nil {
				t.Fatalf("ValidateRawSendWithCrypto err = %v", err)
			}
		})
		require.Zero(t, valAllocs, "ValidateRawSendWithCrypto must allocate 0")
	}
}
