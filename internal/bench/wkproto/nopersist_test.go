package wkproto

import (
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

func TestClientMessagePropagatesNoPersist(t *testing.T) {
	pkt := &frame.SendPacket{
		Framer:      frame.Framer{NoPersist: true},
		ClientSeq:   1,
		ClientMsgNo: "msg-1",
		ChannelID:   "ch-1",
		ChannelType: frame.ChannelTypePerson,
		Payload:     []byte("hi"),
	}
	got := clientMessage(pkt)
	if !got.NoPersist {
		t.Fatalf("clientMessage().NoPersist = false, want true")
	}

	pkt.Framer.NoPersist = false
	got = clientMessage(pkt)
	if got.NoPersist {
		t.Fatalf("clientMessage().NoPersist = true, want false")
	}
}
