//go:build !race

package wkproto_test

import (
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/gateway"
	adapterpkg "github.com/WuKongIM/WuKongIM/pkg/gateway/protocol/wkproto"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/testkit"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/wkprotoenc"
)

func TestAdapterEncodeOwnedAllocationBudgets(t *testing.T) {
	adapter := adapterpkg.New()

	plainSess := testkit.NewProtocolSession()
	plainSess.SetValue(gateway.SessionValueProtocolVersion, uint8(frame.LatestVersion))

	recv := &frame.RecvPacket{
		MessageID:   42,
		MessageSeq:  9,
		ClientMsgNo: "cmsg-plain",
		Timestamp:   1700000000,
		FromUID:     "sender-1",
		ChannelID:   "group-1",
		ChannelType: frame.ChannelTypeGroup,
		Payload:     []byte("hello-plain-recv-payload"),
	}
	sendack := &frame.SendackPacket{
		MessageID:   42,
		MessageSeq:  9,
		ClientSeq:   7,
		ClientMsgNo: "cmsg-plain",
		ReasonCode:  frame.ReasonSuccess,
	}

	// Warm up pools.
	for _, f := range []frame.Frame{recv, sendack} {
		_, rel, err := adapter.EncodeOwned(plainSess, f, session.OutboundMeta{})
		if err != nil {
			t.Fatalf("warmup EncodeOwned(%T) error = %v", f, err)
		}
		rel.ReleasePayload()
	}

	plainRecvAllocs := testing.AllocsPerRun(500, func() {
		_, rel, err := adapter.EncodeOwned(plainSess, recv, session.OutboundMeta{})
		if err != nil {
			panic(err)
		}
		rel.ReleasePayload()
	})
	if plainRecvAllocs != 0 {
		t.Fatalf("unencrypted RecvPacket EncodeOwned allocs = %.1f/op, want 0", plainRecvAllocs)
	}

	sendackAllocs := testing.AllocsPerRun(500, func() {
		_, rel, err := adapter.EncodeOwned(plainSess, sendack, session.OutboundMeta{})
		if err != nil {
			panic(err)
		}
		rel.ReleasePayload()
	})
	if sendackAllocs != 0 {
		t.Fatalf("SendackPacket EncodeOwned allocs = %.1f/op, want 0", sendackAllocs)
	}

	encSess := testkit.NewProtocolSession()
	keys := wkprotoenc.SessionKeys{
		AESKey: []byte("1234567890abcdef"),
		AESIV:  []byte("abcdef1234567890"),
	}
	sessionCrypto, err := wkprotoenc.NewSessionCrypto(keys)
	if err != nil {
		t.Fatalf("NewSessionCrypto() error = %v", err)
	}
	encSess.SetValue(gateway.SessionValueProtocolVersion, uint8(frame.LatestVersion))
	encSess.SetValue(gateway.SessionValueEncryptionEnabled, true)
	encSess.SetValue(gateway.SessionValueAESKey, keys.AESKey)
	encSess.SetValue(gateway.SessionValueAESIV, keys.AESIV)
	encSess.SetValue(gateway.SessionValueCrypto, sessionCrypto)

	// Warm up encrypted seal + encode pools.
	_, rel, err := adapter.EncodeOwned(encSess, recv, session.OutboundMeta{})
	if err != nil {
		t.Fatalf("warmup encrypted EncodeOwned error = %v", err)
	}
	rel.ReleasePayload()

	encRecvAllocs := testing.AllocsPerRun(500, func() {
		_, rel, err := adapter.EncodeOwned(encSess, recv, session.OutboundMeta{})
		if err != nil {
			panic(err)
		}
		rel.ReleasePayload()
	})
	if encRecvAllocs > 1 {
		t.Fatalf("encrypted RecvPacket EncodeOwned allocs = %.1f/op, want <= 1", encRecvAllocs)
	}
}
