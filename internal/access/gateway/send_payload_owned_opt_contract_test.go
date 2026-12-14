package gateway

import (
	"testing"

	coregateway "github.com/WuKongIM/WuKongIM/pkg/gateway"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/stretchr/testify/require"
)

// TestMapSendCommandPayloadOwnedOptContract verifies that mapSendCommandWithPayload
// marks PayloadOwned=true only for synchronous-encoding real gateway sessions
// (where WKProto Decode guarantees detached/decrypted frame payloads) while
// preserving PayloadOwned=false for mock/direct sessions.
func TestMapSendCommandPayloadOwnedOptContract(t *testing.T) {
	pkt := &frame.SendPacket{
		ClientSeq:   1,
		ClientMsgNo: "cmn-1",
		ChannelID:   "bob",
		ChannelType: frame.ChannelTypePerson,
		Payload:     []byte("hello-world"),
	}

	mockSess := session.New(session.Config{
		ID:           1,
		WriteFrameFn: func(frame.Frame, session.OutboundMeta) error { return nil },
	})
	mockSess.SetValue(coregateway.SessionValueUID, "alice")
	mockCmd, err := mapSendCommandWithPayload(&coregateway.Context{Session: mockSess}, pkt, 1, nil)
	require.NoError(t, err)
	require.False(t, mockCmd.PayloadOwned, "mock session without SynchronousFrameEncode must keep PayloadOwned=false")

	realSess := session.New(session.Config{
		ID:                     2,
		SynchronousFrameEncode: true,
		WriteFrameFn:           func(frame.Frame, session.OutboundMeta) error { return nil },
	})
	realSess.SetValue(coregateway.SessionValueUID, "alice")
	realCmd, err := mapSendCommandWithPayload(&coregateway.Context{Session: realSess}, pkt, 1, nil)
	require.NoError(t, err)
	require.True(t, realCmd.PayloadOwned, "real gateway session with SynchronousFrameEncode must mark PayloadOwned=true")
	require.Equal(t, []byte("hello-world"), realCmd.Payload)
}
