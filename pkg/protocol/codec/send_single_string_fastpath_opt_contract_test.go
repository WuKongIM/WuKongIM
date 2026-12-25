package codec

import (
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/stretchr/testify/require"
)

// TestPopulateSendPacketSingleDynamicStringFastPathContract verifies that when
// ChannelID (and optional Topic) hit the bounded intern table and MsgKey/StreamNo
// are omitted on the warm gateway SEND fast path, populateSendPacket converts
// ClientMsgNoRaw directly in <= 1 allocation without mutating or aliasing the
// inbound wire buffer.
func TestPopulateSendPacketSingleDynamicStringFastPathContract(t *testing.T) {
	chRaw := []byte("group-fastpath-ch-01")
	msgNoRaw := []byte("c4a760a8-dbcf-4e14-9f39-6f781b2199ab")
	msgKeyRaw := []byte("0123456789abcdef0123456789abcdef")
	payload := []byte("hello")

	raw := RawSendFrame{
		Setting:        frame.Setting(0),
		ClientSeq:      42,
		ChannelType:    2,
		ClientMsgNoRaw: msgNoRaw,
		ChannelIDRaw:   chRaw,
		MsgKeyRaw:      msgKeyRaw,
		PayloadRaw:     payload,
	}

	// Warm 2-hit interner for ChannelID.
	var dst frame.SendPacket
	raw.PopulateSendPacketWithoutMsgKey(&dst, payload)
	raw.PopulateSendPacketWithoutMsgKey(&dst, payload)

	allocs := testing.AllocsPerRun(50, func() {
		raw.PopulateSendPacketWithoutMsgKey(&dst, payload)
	})
	require.LessOrEqual(t, allocs, 1.0)
	require.Equal(t, "group-fastpath-ch-01", dst.ChannelID)
	require.Equal(t, "c4a760a8-dbcf-4e14-9f39-6f781b2199ab", dst.ClientMsgNo)
	require.Empty(t, dst.MsgKey)

	// Mutating wire ClientMsgNoRaw after populateSendPacket must never mutate dst.ClientMsgNo.
	msgNoRaw[0] = 'X'
	require.Equal(t, "c4a760a8-dbcf-4e14-9f39-6f781b2199ab", dst.ClientMsgNo)
}
