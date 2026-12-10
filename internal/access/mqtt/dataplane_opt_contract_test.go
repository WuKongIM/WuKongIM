package mqtt_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	access "github.com/WuKongIM/WuKongIM/internal/access/mqtt"
	contract "github.com/WuKongIM/WuKongIM/internal/contracts/mqttsession"
	runtime "github.com/WuKongIM/WuKongIM/internal/runtime/mqttsession"
	"github.com/WuKongIM/WuKongIM/internal/usecase/message"
	sessioncase "github.com/WuKongIM/WuKongIM/internal/usecase/mqttsession"
	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	gt "github.com/WuKongIM/WuKongIM/pkg/gateway/types"
	wire "github.com/WuKongIM/WuKongIM/pkg/protocol/mqtt"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
	"github.com/stretchr/testify/require"
)

func TestDataplaneTopicAndMappingFailureModes(t *testing.T) {
	// Canonical round-trip for person and group IDs, including slash/special characters.
	for _, target := range []access.Target{
		{ChannelType: 1, ChannelID: "alice"},
		{ChannelType: 2, ChannelID: "group/with/slashes+and#wildcards"},
		{ChannelType: 2, ChannelID: strings.Repeat("g", 1024)},
	} {
		topic, err := access.FormatTopic(target)
		require.NoError(t, err)
		parsed, err := access.ParseTopic(topic)
		require.NoError(t, err)
		require.Equal(t, target, parsed)
	}

	// Non-canonical, padded, extra-slash, oversized, whitespace, or NUL topics must fail.
	padded := "wk/v1/users/" + base64.URLEncoding.EncodeToString([]byte("a")) + "/messages"
	nonCanonical := "wk/v1/users/" + "Y" + "/messages"
	nulEncoded := "wk/v1/users/" + base64.RawURLEncoding.EncodeToString([]byte("a\x00b")) + "/messages"
	spaceEncoded := "wk/v1/users/" + base64.RawURLEncoding.EncodeToString([]byte("   ")) + "/messages"
	tooLongID := "wk/v1/groups/" + base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte("a"), 1025)) + "/messages"
	badUTF8 := "wk/v1/groups/" + base64.RawURLEncoding.EncodeToString([]byte{0xff, 0xfe}) + "/messages"

	for _, bad := range []string{
		"",
		"wk/v1/users//messages",
		"wk/v1/users/YWxpY2U/messages/",
		"/wk/v1/users/YWxpY2U/messages",
		"wk/v2/users/YWxpY2U/messages",
		"wk/v1/channels/YWxpY2U/messages",
		"wk/v1/users/YWxpY2U/events",
		"wk/v1/users/YWxp/Y2U/messages",
		padded,
		nonCanonical,
		nulEncoded,
		spaceEncoded,
		tooLongID,
		badUTF8,
	} {
		_, err := access.ParseTopic(bad)
		require.Error(t, err, "expected failure for topic %q", bad)
	}

	for _, badTarget := range []access.Target{
		{ChannelType: 0, ChannelID: "alice"},
		{ChannelType: 3, ChannelID: "alice"},
		{ChannelType: 1, ChannelID: ""},
		{ChannelType: 1, ChannelID: "   "},
		{ChannelType: 1, ChannelID: "a\x00b"},
		{ChannelType: 2, ChannelID: strings.Repeat("x", 1025)},
	} {
		_, err := access.FormatTopic(badTarget)
		require.Error(t, err, "expected FormatTopic failure for %+v", badTarget)
	}

	// MapPublish must copy payload and reject invalid/reserved properties.
	topic, err := access.FormatTopic(access.Target{ChannelType: 2, ChannelID: "group-001"})
	require.NoError(t, err)
	payload := []byte("immutable-payload")
	input, err := access.MapPublish(&wire.Publish{
		Topic:    topic,
		QoS:      1,
		PacketID: 1,
		Payload:  payload,
		Properties: []wire.Property{
			{ID: wire.UserProperty, Text: "wk.client_msg_no", Value: "cmn-1"},
		},
	}, "main", "client-1", 1_700_000_000_000)
	require.NoError(t, err)
	payload[0] = 'X'
	require.Equal(t, "immutable-payload", string(input.Payload))
	md, err := publication.Decode(input.Metadata)
	require.NoError(t, err)
	require.Empty(t, md.Properties)

	// Outbound failure modes: mismatched source ID, mismatched content hash,
	// mismatched person UID, invalid PUBACK reason must fail closed.
	f, d := outboundFixture(t, 4, func(context.Context, sessioncase.AcknowledgementCommand) (sessioncase.AcknowledgementResult, error) {
		return sessioncase.AcknowledgementResult{Changed: true}, nil
	})
	badSource := d
	badSource.Exchange.Key.SourceID = "2:other-group"
	require.ErrorIs(t, f.h.SendQoS1(f.gateway, badSource), access.ErrOutboundInvalid)

	badHash := d
	badHash.Exchange.Publication.ContentHash = strings.Repeat("f", 64)
	require.ErrorIs(t, f.h.SendQoS1(f.gateway, badHash), access.ErrOutboundInvalid)

	badPersonTopic := d
	badPersonTopic.Publication.Message.ChannelType = 1
	badPersonTopic.Publication.Message.ChannelID = "alice:bob"
	badPersonTopic.Exchange.Key.SourceID = "1:alice:bob"
	badPersonTopic.Exchange.Topic, err = access.FormatTopic(access.Target{ChannelType: 1, ChannelID: "bob"})
	require.NoError(t, err)
	require.ErrorIs(t, f.h.SendQoS1(f.gateway, badPersonTopic), access.ErrOutboundInvalid)

	// Invalid PUBACK reason must terminate session.
	require.Error(t, f.h.OnPacket(f.gateway, &wire.Puback{PacketID: 1, Reason: 0x01}))
	require.True(t, f.closed)
}

func BenchmarkMQTTParseTopic(b *testing.B) {
	topic, err := access.FormatTopic(access.Target{ChannelType: 2, ChannelID: "group-dataplane-001"})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		target, err := access.ParseTopic(topic)
		if err != nil || target.ChannelType != 2 {
			b.Fatalf("parse failed: %v", err)
		}
	}
}

func BenchmarkMQTTFormatTopic(b *testing.B) {
	target := access.Target{ChannelType: 2, ChannelID: "group-dataplane-001"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		topic, err := access.FormatTopic(target)
		if err != nil || len(topic) == 0 {
			b.Fatalf("format failed: %v", err)
		}
	}
}

func BenchmarkMQTTMapPublishCommon(b *testing.B) {
	topic, err := access.FormatTopic(access.Target{ChannelType: 2, ChannelID: "group-dataplane-001"})
	if err != nil {
		b.Fatal(err)
	}
	pkt := &wire.Publish{
		Topic:    topic,
		QoS:      1,
		PacketID: 10,
		Payload:  bytes.Repeat([]byte("body"), 32),
		Properties: []wire.Property{
			{ID: wire.UserProperty, Text: "wk.client_msg_no", Value: "cmn-123456"},
		},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		input, err := access.MapPublish(pkt, "main", "client-alpha", 1_700_000_000_000)
		if err != nil || len(input.Metadata) == 0 {
			b.Fatalf("map publish failed: %v", err)
		}
	}
}

func benchHandlerFixture(b *testing.B, withMetaProps bool) (*access.Handler, gt.Context, access.OutboundDelivery, func()) {
	b.Helper()
	now := time.Now()
	owners, err := runtime.NewOwners(runtime.OwnerOptions{
		NodeID: 7, BootID: "bench-boot", Capacity: 4, MaxOperations: 8,
		PendingTimeout: time.Second, MaxLease: time.Minute, CloseRetry: time.Second,
		Now: func() time.Time { return now },
	})
	if err != nil {
		b.Fatal(err)
	}
	owner, err := owners.Reserve(runtime.Claim{
		Key: contract.Key{Namespace: "main", ClientID: "SYSTEM"}, UID: "alice",
		SessionGeneration: 2, OwnerGeneration: 3,
	}, func(context.Context) error { return nil })
	if err != nil {
		b.Fatal(err)
	}
	if err := owners.Activate(owner, 1, now.Add(time.Minute)); err != nil {
		b.Fatal(err)
	}
	conn := sessioncase.Connection{
		Owner: owner, UID: "alice", DeviceFlag: 1, SessionExpirySec: 60,
		Lease: sessioncase.Lease{Revision: 1, Until: now.Add(time.Minute)},
	}
	publisher, err := access.NewPublisher(access.PublisherOptions{
		Owners: owners,
		Messages: &publishMessages{send: func(context.Context, message.SendCommand) (message.SendResult, error) {
			return message.SendResult{MessageID: 100, MessageSeq: 7}, nil
		}},
		Now: func() time.Time { return now },
	})
	if err != nil {
		b.Fatal(err)
	}
	h, err := access.NewHandler(access.HandlerOptions{
		Namespace: "main",
		Sessions: handlerSessions{
			connect:    func(context.Context, sessioncase.ConnectCommand) (sessioncase.Connection, error) { return conn, nil },
			disconnect: func(ctx context.Context, c sessioncase.DisconnectCommand) error { return owners.Quiesce(ctx, c.Owner) },
		},
		Connections: &handlerConnections{},
		Owners:      owners,
		Publisher:   publisher,
		Acknowledgements: outboundAcks(func(context.Context, sessioncase.AcknowledgementCommand) (sessioncase.AcknowledgementResult, error) {
			return sessioncase.AcknowledgementResult{Changed: true}, nil
		}),
		Now: func() time.Time { return now },
	})
	if err != nil {
		b.Fatal(err)
	}
	reqCtx, cancelReq := context.WithCancel(context.Background())
	gw := gt.Context{
		RequestContext:  reqCtx,
		TransportCloser: handlerCloser{},
		Session: session.New(session.Config{
			ID:            42,
			WritePacketFn: func(any, session.OutboundMeta) error { return nil },
		}),
		CloseSessionFn: func(gt.CloseReason, error) {},
	}
	connectPkt := handlerConnect()
	connectPkt.Properties = append(connectPkt.Properties, wire.Property{ID: wire.ReceiveMaximum, Number: 64})
	res, err := h.OnConnect(gw, connectPkt)
	if err != nil || !res.Accepted {
		b.Fatalf("OnConnect failed: accepted=%v err=%v", res.Accepted, err)
	}
	for k, v := range res.SessionValues {
		gw.Session.SetValue(k, v)
	}
	if err := h.OnSessionOpen(gw); err != nil {
		b.Fatal(err)
	}

	topic, err := access.FormatTopic(access.Target{ChannelType: 2, ChannelID: "group-001"})
	if err != nil {
		b.Fatal(err)
	}
	md := publication.Metadata{
		Source: publication.SourceMQTT, QoS: 1, AcceptedAtMS: now.Add(-time.Second).UnixMilli(),
		PublisherNamespace: "main", PublisherClientID: "origin", OriginalTopic: topic,
	}
	if withMetaProps {
		md.Properties = []publication.Property{
			{Kind: publication.PayloadFormat, Number: 1},
			{Kind: publication.MessageExpiry, Number: 60},
			{Kind: publication.ContentType, Text: "application/json"},
			{Kind: publication.UserProperty, Text: "trace", Value: "t-1"},
		}
	}
	mdBytes, err := publication.Encode(md)
	if err != nil {
		b.Fatal(err)
	}
	var hash [32]byte
	hash[0] = 7
	payload := bytes.Repeat([]byte("mqtt-body-"), 12)
	accounted := uint64(len(payload) + len(mdBytes))
	msg := ch.Message{
		MessageID: 1001, MessageSeq: 42, ChannelID: "group-001", ChannelType: 2,
		FromUID: "bob", ClientMsgNo: "cmn-42", Payload: payload,
		PublicationMetadata: mdBytes, ServerTimestampMS: now.UnixMilli(),
	}
	exchange := meta.MQTTInflight{
		Key: meta.MQTTDeliveryCursorKey{
			Namespace: "main", ClientID: "SYSTEM", SessionGeneration: 2,
			SubscriptionGeneration: 1, SourceKind: meta.MQTTSourceChannel,
			SourceID: "2:group-001", SourceGeneration: "src",
		},
		Direction: meta.MQTTOutbound, PacketID: 1, DeliveryOrder: 1,
		Publication: meta.MQTTInflightPublication{
			Position: 42, MessageID: 1001, MessageSeq: 42, ContentVersion: 1,
			ContentHash: hex.EncodeToString(hash[:]), Bytes: accounted, SubscriptionIdentifier: 12,
		},
		QoS: 1, Stage: meta.MQTTInflightAwaitPUBACK, Topic: topic, UpdatedAtMS: now.UnixMilli(),
	}
	delivery := access.OutboundDelivery{
		Owner:       owner,
		Exchange:    exchange,
		Publication: ch.MQTTReplayPublication{Message: msg, ContentVersion: 1, ContentHash: hash, AccountedBytes: accounted},
	}
	cleanup := func() {
		cancelReq()
		_ = owners.Close(context.Background())
	}
	return h, gw, delivery, cleanup
}

func BenchmarkHandlerSendQoS1AndAckNoProps(b *testing.B) {
	h, gw, delivery, cleanup := benchHandlerFixture(b, false)
	defer cleanup()
	ack := &wire.Puback{PacketID: 1}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		delivery.Exchange.DeliveryOrder = uint64(i + 1)
		if err := h.SendQoS1(gw, delivery); err != nil {
			b.Fatal(err)
		}
		if err := h.OnPacket(gw, ack); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkHandlerSendQoS1AndAckWithProps(b *testing.B) {
	h, gw, delivery, cleanup := benchHandlerFixture(b, true)
	defer cleanup()
	ack := &wire.Puback{PacketID: 1}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		delivery.Exchange.DeliveryOrder = uint64(i + 1)
		if err := h.SendQoS1(gw, delivery); err != nil {
			b.Fatal(err)
		}
		if err := h.OnPacket(gw, ack); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkHandlerPingreq(b *testing.B) {
	h, gw, _, cleanup := benchHandlerFixture(b, false)
	defer cleanup()
	ping := &wire.Pingreq{}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := h.OnPacket(gw, ping); err != nil {
			b.Fatal(err)
		}
	}
}
