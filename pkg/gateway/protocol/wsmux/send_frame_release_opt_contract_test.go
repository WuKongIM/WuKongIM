package wsmux_test

import (
	"bytes"
	"testing"

	adapterpkg "github.com/WuKongIM/WuKongIM/pkg/gateway/protocol/wsmux"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/testkit"
	gatewaytypes "github.com/WuKongIM/WuKongIM/pkg/gateway/types"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/codec"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

type wsmuxReleaserDecoder interface {
	DecodeIntoWithReleasers(session.Session, []byte, []frame.Frame, []gatewaytypes.FrameReleaser) ([]frame.Frame, []gatewaytypes.FrameReleaser, int, error)
}

// TestWSMuxDecodeIntoWithReleasersOptContract verifies that wsmux delegates
// wkproto SEND decoding to DecodeIntoWithReleasers so WebSocket wkproto
// sessions recycle pooled SendPacket slabs identically to TCP wkproto.
func TestWSMuxDecodeIntoWithReleasersOptContract(t *testing.T) {
	adapter := adapterpkg.New()
	dec, ok := any(adapter).(wsmuxReleaserDecoder)
	if !ok {
		t.Fatalf("*wsmux.Adapter must implement DecodeIntoWithReleasers")
	}

	c := codec.New()
	payload := bytes.Repeat([]byte("w"), 300)
	wire, err := c.EncodeFrame(&frame.SendPacket{
		Setting:     frame.SettingNoEncrypt,
		ClientSeq:   7,
		ClientMsgNo: "ws-cmn-1",
		ChannelID:   "g1",
		ChannelType: 2,
		Payload:     payload,
	}, frame.LatestVersion)
	if err != nil {
		t.Fatalf("EncodeFrame: %v", err)
	}

	sess := testkit.NewProtocolSession()
	var frameBuf [4]frame.Frame
	var relBuf [4]gatewaytypes.FrameReleaser

	frames, rels, consumed, err := dec.DecodeIntoWithReleasers(sess, wire, frameBuf[:0], relBuf[:0])
	if err != nil || consumed != len(wire) || len(frames) != 1 || len(rels) != 1 || rels[0] == nil {
		t.Fatalf("DecodeIntoWithReleasers = (frames=%d rels=%d consumed=%d err=%v), want 1 frame + non-nil releaser", len(frames), len(rels), consumed, err)
	}
	send, ok := frames[0].(*frame.SendPacket)
	if !ok || !bytes.Equal(send.Payload, payload) {
		t.Fatalf("decoded frame mismatch: %T len=%d", frames[0], len(send.Payload))
	}
	rels[0].ReleaseFrame()
}
