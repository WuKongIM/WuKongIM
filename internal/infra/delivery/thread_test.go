package delivery

import (
	"context"
	"encoding/json"
	"testing"

	channelappendcontract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	runtimedelivery "github.com/WuKongIM/WuKongIM/internal/runtime/delivery"
	"github.com/WuKongIM/WuKongIM/internal/runtime/online"
	"github.com/WuKongIM/WuKongIM/internal/usecase/message"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/stretchr/testify/require"
)

func TestDeliveryProjectsDMThreadChannelAcrossRecvHintsAndStreamEvents(t *testing.T) {
	ctx := context.Background()
	canonicalDM := channelid.EncodePersonChannel("alice", "bob")
	canonicalDMThread, err := channelid.EncodeThreadChannel(channelid.ThreadChannel{
		ParentChannelID: canonicalDM, ParentChannelType: 1, RootMessageID: 500,
	})
	require.NoError(t, err)
	aliceExpectedView := channelid.ProjectThreadChannelForUser("alice", canonicalDMThread)
	bobExpectedView := channelid.ProjectThreadChannelForUser("bob", canonicalDMThread)
	require.NotEqual(t, aliceExpectedView, bobExpectedView)

	registry := online.NewRegistry(online.RegistryOptions{ShardCount: 1})

	// 1. RECV packet via LocalSessionWriter projects for alice & bob.
	recvSessAlice := &localSessionWriterTestSession{}
	recvSessBob := &localSessionWriterTestSession{}
	routeAlice := registerLocalSessionWriterTestSession(t, registry, 1, "alice", 10, recvSessAlice)
	routeBob := registerLocalSessionWriterTestSession(t, registry, 1, "bob", 11, recvSessBob)

	writer := NewLocalSessionWriter(LocalSessionWriterOptions{Online: registry})
	for _, tc := range []struct {
		route onlinedelivery.Route
		sess  *localSessionWriterTestSession
		want  string
	}{
		{routeAlice, recvSessAlice, aliceExpectedView},
		{routeBob, recvSessBob, bobExpectedView},
	} {
		res := writer.WriteSession(ctx, runtimedelivery.LocalSessionWrite{
			Route: tc.route,
			Event: channelappendcontract.CommittedEnvelope{
				MessageID: 1, MessageSeq: 2, ChannelID: canonicalDMThread, ChannelType: frame.ChannelTypeThread, FromUID: "alice", Payload: []byte("hi"),
			},
		})
		require.Equal(t, runtimedelivery.SessionWriteAccepted, res.Disposition)
		pkt := tc.sess.last.Load()
		require.NotNil(t, pkt)
		require.Equal(t, frame.ChannelTypeThread, pkt.ChannelType)
		require.Equal(t, tc.want, pkt.ChannelID)
	}

	// 2. MessageUpdateHints projects for alice & bob.
	hintSessAlice := &hintSession{}
	hintRoute := registerLocalSessionWriterTestSession(t, registry, 1, "alice", 20, hintSessAlice)
	require.NoError(t, registry.EnableMessageUpdates("alice", 20, true))
	hintWriter := &MessageUpdateHints{Online: registry, NodeID: 1}
	require.NoError(t, hintWriter.WriteMessageUpdateHints(ctx, []onlinedelivery.Route{hintRoute}, message.MessageUpdateHint{
		ChannelID: canonicalDMThread, ChannelType: frame.ChannelTypeThread, MessageID: 1, MessageSeq: 2, Version: 2,
	}))
	require.Len(t, hintSessAlice.events, 1)
	var hintBody message.MessageUpdateHint
	require.NoError(t, json.Unmarshal(hintSessAlice.events[0].Data, &hintBody))
	require.Equal(t, aliceExpectedView, hintBody.ChannelID)
	require.Equal(t, frame.ChannelTypeThread, hintBody.ChannelType)

	// 3. Stream MessageEvents projects for bob.
	evtSessBob := &hintSession{}
	evtRoute := registerLocalSessionWriterTestSession(t, registry, 1, "bob", 21, evtSessBob)
	evtWriter := &MessageEvents{Online: registry, NodeID: 1}
	require.NoError(t, evtWriter.WriteMessageEvents(ctx, []onlinedelivery.Route{evtRoute}, message.MessageEventNotification{
		ChannelID: canonicalDMThread, ChannelType: frame.ChannelTypeThread, MessageID: 1, MessageSeq: 2, EventID: "e1", EventType: "stream.delta", Payload: json.RawMessage(`{"kind":"text","delta":"a"}`),
	}))
	require.Len(t, evtSessBob.events, 1)
	var evtBody message.MessageEventNotification
	require.NoError(t, json.Unmarshal(evtSessBob.events[0].Data, &evtBody))
	require.Equal(t, bobExpectedView, evtBody.ChannelID)
	require.Equal(t, frame.ChannelTypeThread, evtBody.ChannelType)
}
