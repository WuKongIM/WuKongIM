package publication

import (
	"bytes"
	"encoding/binary"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func sampleMQTTMetadata(withProps bool) Metadata {
	m := Metadata{
		Source:             SourceMQTT,
		QoS:                1,
		AcceptedAtMS:       1_700_000_000_000,
		PublisherNamespace: "main",
		PublisherClientID:  "client-alpha-01",
		OriginalTopic:      "wk/v1/groups/Z3JvdXAtMDAx/messages",
	}
	if withProps {
		m.Properties = []Property{
			{Kind: PayloadFormat, Number: 1},
			{Kind: MessageExpiry, Number: 120},
			{Kind: ContentType, Text: "application/json"},
			{Kind: ResponseTopic, Text: "wk/v1/users/YWxpY2U/messages"},
			{Kind: CorrelationData, Binary: []byte{1, 2, 3, 4, 5, 6}},
			{Kind: UserProperty, Text: "trace", Value: "req-123"},
		}
	}
	return m
}

func sampleWillMetadata(keyed bool) Metadata {
	m := Metadata{
		Source:             SourceWill,
		QoS:                1,
		AcceptedAtMS:       0,
		PublisherNamespace: "main",
		PublisherClientID:  "client-will-01",
		OriginalTopic:      "wk/v1/groups/Z3JvdXAtMDAx/messages",
		Properties: []Property{
			{Kind: MessageExpiry, Number: 30},
			{Kind: UserProperty, Text: "reason", Value: "offline"},
		},
	}
	if keyed {
		m.ServerWillKey = serverWillKeyPrefix + strings.Repeat("a", 64)
	}
	return m
}

func sampleAgentRoutingMetadata() Metadata {
	return Metadata{
		Source: SourceAgentGroup,
		AgentRouting: &AgentRouting{
			WakeUIDs:       []string{"agent-1", "agent-2", "agent-3"},
			WakeAll:        false,
			TraceID:        "trace-abc-123",
			CausationMsgID: 999888777,
			HopDepth:       2,
		},
	}
}

func TestPublicationFailureModesAcrossAllVersions(t *testing.T) {
	v1, err := Encode(sampleMQTTMetadata(true))
	require.NoError(t, err)
	v2, err := Encode(sampleWillMetadata(true))
	require.NoError(t, err)
	v3, err := Encode(sampleAgentRoutingMetadata())
	require.NoError(t, err)

	// Truncation must fail on every version.
	for name, blob := range map[string][]byte{"v1": v1, "v2": v2, "v3": v3} {
		for cut := 0; cut < len(blob); cut++ {
			_, decErr := Decode(blob[:cut])
			require.Error(t, decErr, "%s cut %d", name, cut)
		}
		// Trailing byte must fail.
		withTail := append(bytes.Clone(blob), 0x00)
		_, decErr := Decode(withTail)
		require.Error(t, decErr, "%s trailing", name)
	}

	// Unsupported version and oversized blobs must keep exact error sentinels.
	_, err = Decode([]byte{99, 1, 1})
	require.ErrorIs(t, err, ErrUnsupported)
	_, err = Decode(make([]byte, MaxEncodedBytes+1))
	require.ErrorIs(t, err, ErrTooLarge)

	// Unkeyed Will template fails ValidateSend while keyed Will passes.
	unkeyedWill, err := Encode(sampleWillMetadata(false))
	require.NoError(t, err)
	require.ErrorIs(t, ValidateSend(unkeyedWill), ErrInvalid)
	require.NoError(t, ValidateSend(v2))
	require.NoError(t, ValidateSend(v1))
	require.NoError(t, ValidateSend(v3))
	require.NoError(t, ValidateSend(nil))

	// Expiry arithmetic overflow must fail closed.
	nearMax := sampleMQTTMetadata(true)
	nearMax.AcceptedAtMS = math.MaxInt64 - 500
	nearMaxBlob, err := Encode(nearMax)
	require.NoError(t, err)
	require.ErrorIs(t, ValidateSend(nearMaxBlob), ErrInvalid)

	// Non-canonical mutations (invalid QoS, unknown property kind, duplicate singleton,
	// embedded NUL, invalid topic wildcard, bad v2 ServerWillKey) must fail closed.
	badQoS := bytes.Clone(v1)
	badQoS[2] = 2
	_, err = Decode(badQoS)
	require.ErrorIs(t, err, ErrInvalid)

	badWillKey := bytes.Clone(v2)
	badWillKey[len(badWillKey)-1] = 'Z'
	_, err = Decode(badWillKey)
	require.ErrorIs(t, err, ErrInvalid)

	badPropCount := bytes.Clone(v1)
	// Version 1, SourceMQTT, QoS 1, AcceptedAtMS(8), ns(2+4), client(2+15), topic(2+34) => prop count offset
	propCountOffset := 1 + 1 + 1 + 8 + 2 + 4 + 2 + 15 + 2 + len("wk/v1/groups/Z3JvdXAtMDAx/messages")
	binary.BigEndian.PutUint16(badPropCount[propCountOffset:propCountOffset+2], MaxProperties+1)
	_, err = Decode(badPropCount)
	require.ErrorIs(t, err, ErrTooLarge)

	// SameContent & ContentFingerprint exclude ingress clock for MQTT.
	otherTime := sampleMQTTMetadata(true)
	otherTime.AcceptedAtMS += 5000
	v1Later, err := Encode(otherTime)
	require.NoError(t, err)
	same, err := SameContent(v1, v1Later)
	require.NoError(t, err)
	require.True(t, same)
	fp1, err := ContentFingerprint(v1)
	require.NoError(t, err)
	fp2, err := ContentFingerprint(v1Later)
	require.NoError(t, err)
	require.Equal(t, fp1, fp2)

	// ParseAgentRoutingView returns (false, nil) on valid MQTT metadata.
	var view AgentRoutingView
	ok, err := ParseAgentRoutingView(v1, &view)
	require.NoError(t, err)
	require.False(t, ok)
}

func TestValidateValidateExpiryAndVisitDeliveryParityAndZeroAlloc(t *testing.T) {
	v1Props, err := Encode(sampleMQTTMetadata(true))
	require.NoError(t, err)
	v1NoProps, err := Encode(sampleMQTTMetadata(false))
	require.NoError(t, err)
	v2Keyed, err := Encode(sampleWillMetadata(true))
	require.NoError(t, err)
	v1WillUnkeyed, err := Encode(sampleWillMetadata(false))
	require.NoError(t, err)
	v3Agent, err := Encode(sampleAgentRoutingMetadata())
	require.NoError(t, err)

	nearMax := sampleMQTTMetadata(true)
	nearMax.AcceptedAtMS = math.MaxInt64 - 500
	v1Overflow, err := Encode(nearMax)
	require.NoError(t, err)

	badVersion := []byte{9, 1, 1}
	tooLarge := make([]byte, MaxEncodedBytes+1)
	badQoS := bytes.Clone(v1Props)
	badQoS[2] = 2
	badWillKey := bytes.Clone(v2Keyed)
	badWillKey[len(badWillKey)-1] = 'Z'
	badAgentFlags := bytes.Clone(v3Agent)
	badAgentFlags[2] = 0x80
	badAgentDupUID, err := Encode(sampleAgentRoutingMetadata())
	require.NoError(t, err)
	// Replace "agent-2" with "agent-1" to create duplicate wake UID on wire.
	idx := bytes.Index(badAgentDupUID, []byte("agent-2"))
	require.Greater(t, idx, 0)
	badAgentDupUID[idx+6] = '1'

	cases := []struct {
		name string
		blob []byte
		ts   int64
	}{
		{"empty", nil, 1_700_000_000_000},
		{"v1_props", v1Props, 1_700_000_000_000},
		{"v1_noprops", v1NoProps, 1_700_000_000_000},
		{"v2_keyed_will", v2Keyed, 1_700_000_000_000},
		{"v2_keyed_will_zero_ts", v2Keyed, 0},
		{"v2_keyed_will_overflow_ts", v2Keyed, math.MaxInt64 - 1000},
		{"v1_unkeyed_will", v1WillUnkeyed, 1_700_000_000_000},
		{"v3_agent", v3Agent, 1_700_000_000_000},
		{"v1_overflow", v1Overflow, 1_700_000_000_000},
		{"bad_version", badVersion, 1_700_000_000_000},
		{"too_large", tooLarge, 1_700_000_000_000},
		{"bad_qos", badQoS, 1_700_000_000_000},
		{"bad_will_key", badWillKey, 1_700_000_000_000},
		{"bad_agent_flags", badAgentFlags, 1_700_000_000_000},
		{"bad_agent_dup_uid", badAgentDupUID, 1_700_000_000_000},
		{"truncated_v1", v1Props[:len(v1Props)-3], 1_700_000_000_000},
		{"trailing_v1", append(bytes.Clone(v1Props), 0x01), 1_700_000_000_000},
		{"truncated_v2", v2Keyed[:len(v2Keyed)-3], 1_700_000_000_000},
		{"truncated_v3", v3Agent[:len(v3Agent)-3], 1_700_000_000_000},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dec, decErr := Decode(tc.blob)
			valErr := Validate(tc.blob)
			require.Equal(t, decErr, valErr, "Validate parity mismatch")

			deadline, hasExp, hasWillKey, expErr := ValidateExpiry(tc.blob, tc.ts)
			if decErr != nil {
				require.Equal(t, decErr, expErr)
			} else {
				wantDeadline, wantHasExp, wantExpErr := dec.ExpiryDeadlineMS(tc.ts)
				require.Equal(t, wantExpErr, expErr)
				if wantExpErr == nil {
					require.Equal(t, wantDeadline, deadline)
					require.Equal(t, wantHasExp, hasExp)
					require.Equal(t, dec.ServerWillKey != "", hasWillKey)
				}
			}
		})
	}

	// VisitDelivery parity and ownership isolation.
	for _, blob := range [][]byte{v1Props, v1NoProps, v2Keyed} {
		raw := bytes.Clone(blob)
		dec, err := Decode(raw)
		require.NoError(t, err)
		wantDeadline, wantHasExp, err := dec.ExpiryDeadlineMS(1_700_000_000_000)
		require.NoError(t, err)

		var visited []Property
		info, err := VisitDelivery(raw, 1_700_000_000_000, func(p Property) error {
			visited = append(visited, p)
			return nil
		})
		require.NoError(t, err)
		require.Equal(t, dec.Source, info.Source)
		require.Equal(t, dec.QoS, info.QoS)
		require.Equal(t, dec.AcceptedAtMS, info.AcceptedAtMS)
		require.Equal(t, wantDeadline, info.ExpiryDeadlineMS)
		require.Equal(t, wantHasExp, info.HasExpiry)
		require.Equal(t, len(dec.Properties), info.PropertyCount)
		if len(dec.Properties) == 0 {
			require.Empty(t, visited)
		} else {
			require.Equal(t, dec.Properties, visited)
			// Clearing raw input must not mutate owned visited properties.
			clear(raw)
			require.Equal(t, dec.Properties, visited)
		}
	}

	// Zero-allocation guarantees.
	for name, blob := range map[string][]byte{"v1_props": v1Props, "v2_will": v2Keyed, "v3_agent": v3Agent} {
		allocs := testing.AllocsPerRun(200, func() {
			if err := Validate(blob); err != nil {
				t.Fatalf("Validate(%s) failed: %v", name, err)
			}
		})
		require.Zero(t, allocs, "Validate(%s) allocated", name)

		expAllocs := testing.AllocsPerRun(200, func() {
			if _, _, _, err := ValidateExpiry(blob, 1_700_000_000_000); err != nil {
				t.Fatalf("ValidateExpiry(%s) failed: %v", name, err)
			}
		})
		require.Zero(t, expAllocs, "ValidateExpiry(%s) allocated", name)
	}

	// VisitDelivery on 0-property MQTT metadata must allocate 0 objects.
	visitZeroAllocs := testing.AllocsPerRun(200, func() {
		info, err := VisitDelivery(v1NoProps, 1_700_000_000_000, func(Property) error { return nil })
		if err != nil || info.PropertyCount != 0 {
			t.Fatalf("VisitDelivery failed: info=%+v err=%v", info, err)
		}
	})
	require.Zero(t, visitZeroAllocs)
}

func BenchmarkPublicationValidateMQTT(b *testing.B) {
	blob, err := Encode(sampleMQTTMetadata(true))
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := Validate(blob); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPublicationValidateExpiryMQTT(b *testing.B) {
	blob, err := Encode(sampleMQTTMetadata(true))
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, _, err := ValidateExpiry(blob, 1_700_000_000_000); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPublicationEncodeMQTT(b *testing.B) {
	m := sampleMQTTMetadata(true)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := Encode(m)
		if err != nil || len(out) == 0 {
			b.Fatalf("encode failed: %v", err)
		}
	}
}

func BenchmarkPublicationDecodeMQTTWithProps(b *testing.B) {
	blob, err := Encode(sampleMQTTMetadata(true))
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Decode(blob); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPublicationDecodeMQTTNoProps(b *testing.B) {
	blob, err := Encode(sampleMQTTMetadata(false))
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Decode(blob); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPublicationValidateSendMQTT(b *testing.B) {
	blob, err := Encode(sampleMQTTMetadata(true))
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := ValidateSend(blob); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPublicationSameContentMQTT(b *testing.B) {
	m1 := sampleMQTTMetadata(true)
	m2 := m1
	m2.AcceptedAtMS += 1000
	b1, err := Encode(m1)
	if err != nil {
		b.Fatal(err)
	}
	b2, err := Encode(m2)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		same, err := SameContent(b1, b2)
		if err != nil || !same {
			b.Fatalf("same=%v err=%v", same, err)
		}
	}
}

func BenchmarkPublicationContentFingerprintMQTT(b *testing.B) {
	blob, err := Encode(sampleMQTTMetadata(true))
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ContentFingerprint(blob); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPublicationParseAgentRoutingViewOnMQTT(b *testing.B) {
	blob, err := Encode(sampleMQTTMetadata(true))
	if err != nil {
		b.Fatal(err)
	}
	var view AgentRoutingView
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ok, err := ParseAgentRoutingView(blob, &view)
		if err != nil || ok {
			b.Fatalf("ok=%v err=%v", ok, err)
		}
	}
}
