package gateway

import (
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/usecase/message"
	coregateway "github.com/WuKongIM/WuKongIM/pkg/gateway"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/stretchr/testify/require"
)

func TestGatewayThreadMappingAndErrorClassification(t *testing.T) {
	sess := newTestSession(t, nil)
	sess.SetValue(coregateway.SessionValueUID, "alice")
	cmd, err := mapSendCommand(&coregateway.Context{Session: sess}, &frame.SendPacket{
		ChannelID:   "t1/1/100/Ym9i",
		ChannelType: frame.ChannelTypeThread,
		Payload:     []byte("hi"),
	})
	require.NoError(t, err)
	require.True(t, cmd.NormalizePersonChannel)
	require.Equal(t, frame.ChannelTypeThread, cmd.ChannelType)

	require.Equal(t, message.ReasonInvalidRequest, reasonForError(channelid.ErrInvalidThreadChannel))
	require.Equal(t, sendackErrorClassInvalidRequest, sendackErrorClassForError(channelid.ErrInvalidThreadChannel))
	require.Equal(t, message.ReasonInvalidRequest, reasonForError(channelid.ErrInvalidPersonChannel))
	require.Equal(t, sendackErrorClassInvalidRequest, sendackErrorClassForError(channelid.ErrInvalidPersonChannel))
}
