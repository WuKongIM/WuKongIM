package mqtt

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
)

func testPublishPacket() *Publish {
	return &Publish{
		Topic:    "wk/v1/groups/Z3JvdXAtMDAx/messages",
		QoS:      1,
		PacketID: 42,
		Properties: []Property{
			{ID: PayloadFormatIndicator, Number: 1},
			{ID: MessageExpiryInterval, Number: 60},
			{ID: ContentType, Text: "application/json"},
			{ID: UserProperty, Text: "wk.message_id", Value: "1234567890123456"},
			{ID: UserProperty, Text: "wk.message_seq", Value: "987654"},
			{ID: UserProperty, Text: "wk.from_uid", Value: "alice"},
			{ID: UserProperty, Text: "wk.channel_id", Value: "group-001"},
			{ID: UserProperty, Text: "wk.channel_type", Value: "2"},
			{ID: UserProperty, Text: "wk.client_msg_no", Value: "cmn-0001"},
			{ID: SubscriptionIdentifier, Number: 12},
		},
		Payload: bytes.Repeat([]byte("hello-mqtt-dataplane-payload-"), 8),
	}
}

func TestCodecContractFailureModesAndOwnership(t *testing.T) {
	pub := testPublishPacket()
	encoded, err := Encode(pub, Limits{})
	require.NoError(t, err)

	// Decode must return independently owned payload and property bytes.
	wireCopy := bytes.Clone(encoded)
	decodedAny, n, err := Decode(wireCopy, Limits{})
	require.NoError(t, err)
	require.Equal(t, len(wireCopy), n)
	decoded, ok := decodedAny.(*Publish)
	require.True(t, ok)
	require.Equal(t, pub.Topic, decoded.Topic)
	require.Equal(t, pub.PacketID, decoded.PacketID)
	require.Equal(t, pub.Payload, decoded.Payload)
	require.Equal(t, pub.Properties, decoded.Properties)
	clear(wireCopy)
	require.Equal(t, pub.Payload, decoded.Payload)

	// Truncated frames must return (nil, 0, nil) without error.
	for i := 0; i < len(encoded); i++ {
		pkt, consumed, decErr := Decode(encoded[:i], Limits{})
		require.NoError(t, decErr, "truncated prefix %d", i)
		require.Nil(t, pkt)
		require.Zero(t, consumed)
	}

	// Oversized packet limit must fail closed on both Decode and Encode.
	_, _, err = Decode(encoded, Limits{MaxPacketBytes: len(encoded) - 1})
	require.Error(t, err)
	_, err = Encode(pub, Limits{MaxPacketBytes: len(encoded) - 1})
	require.Error(t, err)

	// Oversized property byte / count limits must fail closed on Encode.
	_, err = Encode(pub, Limits{MaxProperties: len(pub.Properties) - 1})
	require.Error(t, err)
	_, err = Encode(pub, Limits{MaxPropertyBytes: 8})
	require.Error(t, err)

	// Invalid UTF-8 and embedded NUL in strings must be rejected on Encode.
	badText := *pub
	badText.Topic = "wk/v1/users/a\x00b/messages"
	_, err = Encode(&badText, Limits{})
	require.Error(t, err)

	badUTF8 := *pub
	badUTF8.Properties = []Property{{ID: ContentType, Text: string([]byte{0xff, 0xfe})}}
	_, err = Encode(&badUTF8, Limits{})
	require.Error(t, err)

	// Wildcard characters in outbound PUBLISH topic must be rejected.
	for _, topic := range []string{"", "wk/v1/+/messages", "wk/v1/#"} {
		badTopic := *pub
		badTopic.Topic = topic
		_, err = Encode(&badTopic, Limits{})
		require.Error(t, err)
	}

	// Duplicate singleton property must fail closed.
	dupProp := *pub
	dupProp.Properties = []Property{
		{ID: ContentType, Text: "a"},
		{ID: ContentType, Text: "b"},
	}
	_, err = Encode(&dupProp, Limits{})
	require.Error(t, err)

	// Invalid UTF-8 payload when PayloadFormatIndicator=1 must fail closed.
	badPayload := *pub
	badPayload.Payload = []byte{0xff, 0xfe}
	_, err = Encode(&badPayload, Limits{})
	require.Error(t, err)

	// Invalid PUBACK packet ID / reason / property must fail closed.
	for _, bad := range []*Puback{
		nil,
		{PacketID: 0},
		{PacketID: 1, Reason: 0x01},
		{PacketID: 1, Properties: []Property{{ID: TopicAlias, Number: 1}}},
		{PacketID: 1, Properties: []Property{{ID: ReasonString, Text: "bad\x00text"}}},
	} {
		_, err = Encode(bad, Limits{})
		require.Error(t, err)
	}

	// Non-minimal variable integer and bad PINGREQ flags must fail closed.
	_, _, err = Decode([]byte{0xc0, 0x80, 0x00}, Limits{})
	require.Error(t, err)
	_, _, err = Decode([]byte{0xc1, 0x00}, Limits{})
	require.Error(t, err)
	_, _, err = Decode([]byte{0xc0, 0x01, 0x00}, Limits{})
	require.Error(t, err)

	// PINGREQ and PINGRESP round-trip cleanly.
	pingReq, n, err := Decode([]byte{0xc0, 0x00}, Limits{})
	require.NoError(t, err)
	require.Equal(t, 2, n)
	require.IsType(t, &Pingreq{}, pingReq)

	pingRespBytes, err := Encode(&Pingresp{}, Limits{})
	require.NoError(t, err)
	require.Equal(t, []byte{0xd0, 0x00}, pingRespBytes)
	pingResp, n, err := Decode(pingRespBytes, Limits{})
	require.NoError(t, err)
	require.Equal(t, 2, n)
	require.IsType(t, &Pingresp{}, pingResp)
}

func TestEncodeIntoAndValidatePubackContracts(t *testing.T) {
	packets := []Packet{
		&Connack{SessionPresent: true, Reason: 0, Properties: []Property{{ID: ReceiveMaximum, Number: 64}, {ID: UserProperty, Text: "k", Value: "v"}}},
		testPublishPacket(),
		&Publish{Topic: "wk/v1/users/YWxpY2U/messages", QoS: 0, Payload: []byte("qos0")},
		&Puback{PacketID: 7},
		&Puback{PacketID: 8, Reason: 0x87, Properties: []Property{{ID: ReasonString, Text: "denied"}, {ID: UserProperty, Text: "a", Value: "b"}}},
		&Suback{PacketID: 9, Reasons: []byte{0, 1, 0x80}, Properties: []Property{{ID: ReasonString, Text: "ok"}}},
		&Unsuback{PacketID: 10, Reasons: []byte{0, 0x11}},
		&Pingresp{},
		&Disconnect{Reason: 0},
		&Disconnect{Reason: 0x8e, Properties: []Property{{ID: SessionExpiryInterval, Number: 60}}},
	}

	prefix := []byte{0xaa, 0xbb}
	buf := make([]byte, 0, 2048)
	for _, pkt := range packets {
		want, err := Encode(pkt, Limits{})
		require.NoError(t, err)
		got, err := EncodeInto(buf[:0], pkt, Limits{})
		require.NoError(t, err)
		require.Equal(t, want, got)

		// Must preserve existing prefix in dst.
		withPrefix, err := EncodeInto(append(buf[:0], prefix...), pkt, Limits{})
		require.NoError(t, err)
		require.Equal(t, append(bytes.Clone(prefix), want...), withPrefix)
	}

	// Oversized limit must fail closed without truncating.
	pub := testPublishPacket()
	wantPub, err := Encode(pub, Limits{})
	require.NoError(t, err)
	_, err = EncodeInto(buf[:0], pub, Limits{MaxPacketBytes: len(wantPub) - 1})
	require.Error(t, err)

	// ValidatePuback must match Encode error behavior across valid and invalid inputs.
	pubacks := []*Puback{
		nil,
		{PacketID: 0},
		{PacketID: 1},
		{PacketID: 2, Reason: 0x10},
		{PacketID: 3, Reason: 0x01},
		{PacketID: 4, Reason: 0x87, Properties: []Property{{ID: ReasonString, Text: "no"}}},
		{PacketID: 5, Properties: []Property{{ID: TopicAlias, Number: 1}}},
		{PacketID: 6, Properties: []Property{{ID: ReasonString, Text: "a"}, {ID: ReasonString, Text: "b"}}},
		{PacketID: 7, Properties: []Property{{ID: ReasonString, Text: "bad\x00nul"}}},
		{PacketID: 8, Properties: []Property{{ID: UserProperty, Text: "k", Value: string([]byte{0xff})}}},
	}
	for _, ack := range pubacks {
		_, encErr := Encode(ack, Limits{MaxPacketBytes: 64, MaxPropertyBytes: 16, MaxProperties: 2})
		valErr := ValidatePuback(ack, Limits{MaxPacketBytes: 64, MaxPropertyBytes: 16, MaxProperties: 2})
		if encErr == nil {
			require.NoError(t, valErr)
		} else {
			require.Error(t, valErr)
		}
	}

	// Zero-alloc checks for EncodeInto (reused buffer) and ValidatePuback.
	reused := make([]byte, 0, 2048)
	encAllocs := testing.AllocsPerRun(200, func() {
		out, err := EncodeInto(reused[:0], pub, Limits{})
		if err != nil || len(out) != len(wantPub) {
			t.Fatalf("EncodeInto failed: len=%d err=%v", len(out), err)
		}
	})
	require.Zero(t, encAllocs)

	validAck := &Puback{PacketID: 99, Reason: 0x87, Properties: []Property{{ID: ReasonString, Text: "not authorized"}}}
	valAllocs := testing.AllocsPerRun(200, func() {
		if err := ValidatePuback(validAck, Limits{}); err != nil {
			t.Fatalf("ValidatePuback failed: %v", err)
		}
	})
	require.Zero(t, valAllocs)
}

func BenchmarkMQTTCodecEncodeIntoPublish(b *testing.B) {
	pub := testPublishPacket()
	buf := make([]byte, 0, 2048)
	out, err := EncodeInto(buf[:0], pub, Limits{})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.SetBytes(int64(len(out)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		got, err := EncodeInto(buf[:0], pub, Limits{})
		if err != nil || len(got) != len(out) {
			b.Fatalf("EncodeInto failed: len=%d err=%v", len(got), err)
		}
	}
}

func BenchmarkMQTTCodecDecodePublish(b *testing.B) {
	encoded, err := Encode(testPublishPacket(), Limits{})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.SetBytes(int64(len(encoded)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p, n, err := Decode(encoded, Limits{})
		if err != nil || n != len(encoded) || p == nil {
			b.Fatalf("decode failed: n=%d err=%v", n, err)
		}
	}
}

func BenchmarkMQTTCodecEncodePublish(b *testing.B) {
	pub := testPublishPacket()
	encoded, err := Encode(pub, Limits{})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.SetBytes(int64(len(encoded)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := Encode(pub, Limits{})
		if err != nil || len(out) != len(encoded) {
			b.Fatalf("encode failed: len=%d err=%v", len(out), err)
		}
	}
}

func BenchmarkMQTTCodecPubackRoundTrip(b *testing.B) {
	ack := &Puback{PacketID: 77}
	encoded, err := Encode(ack, Limits{})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := Encode(ack, Limits{})
		if err != nil || len(out) != len(encoded) {
			b.Fatalf("encode failed: %v", err)
		}
		p, n, err := Decode(out, Limits{})
		if err != nil || n != len(out) || p == nil {
			b.Fatalf("decode failed: %v", err)
		}
	}
}

func BenchmarkMQTTCodecPingRoundTrip(b *testing.B) {
	reqBytes := []byte{0xc0, 0x00}
	resp := &Pingresp{}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p, n, err := Decode(reqBytes, Limits{})
		if err != nil || n != 2 || p == nil {
			b.Fatalf("decode failed: %v", err)
		}
		out, err := Encode(resp, Limits{})
		if err != nil || len(out) != 2 {
			b.Fatalf("encode failed: %v", err)
		}
	}
}
