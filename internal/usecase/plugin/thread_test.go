package plugin

import (
	"testing"

	pluginevents "github.com/WuKongIM/WuKongIM/internal/contracts/pluginevents"
	"github.com/WuKongIM/WuKongIM/internal/contracts/protocolmeta"
	"github.com/WuKongIM/WuKongIM/pkg/plugin/pluginproto"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/stretchr/testify/require"
)

func TestPluginSendMappingAndReceiveThreadProjection(t *testing.T) {
	canonicalDM := channelid.EncodePersonChannel("alice", "bob")
	canonicalThread, err := channelid.EncodeThreadChannel(channelid.ThreadChannel{
		ParentChannelID: canonicalDM, ParentChannelType: 1, RootMessageID: 99,
	})
	require.NoError(t, err)

	cmd, err := sendCommandFromPluginReq(&pluginproto.SendReq{
		FromUid: "alice", ChannelId: canonicalThread, ChannelType: uint32(protocolmeta.ChannelTypeThread), Payload: []byte("hi"),
	}, "")
	require.NoError(t, err)
	require.True(t, cmd.NormalizePersonChannel)

	app := &App{}
	projectedAlice := app.receiveChannelIDForRecipient(pluginevents.ReceiveOffline{
		UID: "alice", FromUID: "bob", ChannelID: canonicalThread, ChannelType: uint8(protocolmeta.ChannelTypeThread),
	})
	require.Equal(t, channelid.ProjectThreadChannelForUser("alice", canonicalThread), projectedAlice)
}
