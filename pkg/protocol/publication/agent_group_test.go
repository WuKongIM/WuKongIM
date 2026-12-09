package publication

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestAgentRoutingCodecRoundTripAndValidation(t *testing.T) {
	in := AgentRouting{
		WakeUIDs:       []string{"agent:ops", "agent:dba", "agent:ops"},
		WakeAll:        true,
		TraceID:        "tr_01J9XABC",
		CausationMsgID: 987654321,
		HopDepth:       4,
	}
	raw, err := EncodeAgentRouting(in)
	if err != nil {
		t.Fatalf("EncodeAgentRouting() error = %v", err)
	}
	if err := ValidateSend(raw); err != nil {
		t.Fatalf("ValidateSend() error = %v", err)
	}
	if AllowsEmptyPayload(raw) {
		t.Fatal("AllowsEmptyPayload(agent routing) = true, want false")
	}

	meta, err := Decode(raw)
	if err != nil {
		t.Fatalf("Decode() error = %v", err)
	}
	if meta.Source != SourceAgentGroup {
		t.Fatalf("Decode().Source = %d, want %d", meta.Source, SourceAgentGroup)
	}
	if deadline, hasExpiry, err := meta.ExpiryDeadlineMS(1700000000000); err != nil || hasExpiry || deadline != 0 {
		t.Fatalf("ExpiryDeadlineMS() = (%d, %v, %v), want (0, false, nil)", deadline, hasExpiry, err)
	}

	got, ok, err := DecodeAgentRouting(raw)
	if err != nil || !ok {
		t.Fatalf("DecodeAgentRouting() = (%+v, %v, %v)", got, ok, err)
	}
	wantUIDs := []string{"agent:ops", "agent:dba"}
	if len(got.WakeUIDs) != len(wantUIDs) || got.WakeUIDs[0] != wantUIDs[0] || got.WakeUIDs[1] != wantUIDs[1] {
		t.Fatalf("WakeUIDs = %v, want %v", got.WakeUIDs, wantUIDs)
	}
	if !got.WakeAll || got.TraceID != in.TraceID || got.CausationMsgID != in.CausationMsgID || got.HopDepth != in.HopDepth {
		t.Fatalf("decoded = %+v, want %+v", got, in)
	}

	// Non-agent metadata returns ok=false cleanly.
	mqttRaw, err := Encode(Metadata{
		Source:             SourceMQTT,
		QoS:                1,
		AcceptedAtMS:       1700000000000,
		PublisherNamespace: "main",
		PublisherClientID:  "c1",
		OriginalTopic:      "sensors/temp",
	})
	if err != nil {
		t.Fatalf("Encode(MQTT) error = %v", err)
	}
	if !AllowsEmptyPayload(mqttRaw) {
		t.Fatal("AllowsEmptyPayload(MQTT) = false, want true")
	}
	if AllowsEmptyPayload(nil) {
		t.Fatal("AllowsEmptyPayload(nil) = true, want false")
	}
	if _, ok, err := DecodeAgentRouting(mqttRaw); err != nil || ok {
		t.Fatalf("DecodeAgentRouting(MQTT) = (ok=%v, err=%v), want (false, nil)", ok, err)
	}
}

func TestAgentRoutingRejectsInvalidInputs(t *testing.T) {
	tooManyUIDs := make([]string, MaxAgentRoutingWakeUIDs+1)
	for i := range tooManyUIDs {
		tooManyUIDs[i] = fmt.Sprintf("agent-%d", i)
	}
	oversizedUIDs := make([]string, 64)
	for i := range oversizedUIDs {
		oversizedUIDs[i] = fmt.Sprintf("%02d-%s", i, strings.Repeat("u", 77)) // 64 distinct * 82B > 4096 bytes total
	}
	cases := []struct {
		name    string
		in      AgentRouting
		wantErr error
	}{
		{name: "too many wake_uids", in: AgentRouting{WakeUIDs: tooManyUIDs}, wantErr: ErrTooLarge},
		{name: "empty wake_uid", in: AgentRouting{WakeUIDs: []string{""}}, wantErr: ErrInvalid},
		{name: "whitespace wake_uid", in: AgentRouting{WakeUIDs: []string{"   "}}, wantErr: ErrInvalid},
		{name: "nul wake_uid", in: AgentRouting{WakeUIDs: []string{"a\x00b"}}, wantErr: ErrInvalid},
		{name: "invalid utf8 wake_uid", in: AgentRouting{WakeUIDs: []string{string([]byte{0xff})}}, wantErr: ErrInvalid},
		{name: "trace_id too long", in: AgentRouting{TraceID: strings.Repeat("a", MaxAgentRoutingTraceIDBytes+1)}, wantErr: ErrTooLarge},
		{name: "trace_id control char", in: AgentRouting{TraceID: "tr\n1"}, wantErr: ErrInvalid},
		{name: "hop_depth too large", in: AgentRouting{HopDepth: MaxAgentRoutingHopDepth + 1}, wantErr: ErrInvalid},
		{name: "total encoded bytes > 4KiB", in: AgentRouting{WakeUIDs: oversizedUIDs}, wantErr: ErrTooLarge},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := EncodeAgentRouting(tc.in)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("EncodeAgentRouting(%s) error = %v, want %v", tc.name, err, tc.wantErr)
			}
		})
	}

	valid, err := EncodeAgentRouting(AgentRouting{WakeUIDs: []string{"agent:a"}})
	if err != nil {
		t.Fatalf("EncodeAgentRouting() error = %v", err)
	}
	// Trailing bytes fail closed.
	if _, err := Decode(append(bytes.Clone(valid), 0x00)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Decode(trailing) error = %v, want ErrInvalid", err)
	}
	// Truncated bytes fail closed.
	if _, err := Decode(valid[:len(valid)-1]); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Decode(truncated) error = %v, want ErrInvalid", err)
	}
	// Unknown flag bits fail closed.
	badFlags := bytes.Clone(valid)
	badFlags[2] = 0x02
	if _, err := Decode(badFlags); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Decode(bad flags) error = %v, want ErrInvalid", err)
	}
}

func TestAgentRoutingSameContentFingerprintAndHopDepth(t *testing.T) {
	// Default empty routing with server-assigned hop_depth must be content-equivalent to nil.
	defaultHop0, err := EncodeAgentRouting(AgentRouting{})
	if err != nil {
		t.Fatalf("EncodeAgentRouting(default) error = %v", err)
	}
	defaultHop5, err := WithAgentRoutingHopDepth(nil, 5)
	if err != nil {
		t.Fatalf("WithAgentRoutingHopDepth(nil, 5) error = %v", err)
	}
	if fp, err := ContentFingerprint(defaultHop0); err != nil || fp != 0 {
		t.Fatalf("ContentFingerprint(defaultHop0) = (%d, %v), want (0, nil)", fp, err)
	}
	if fp, err := ContentFingerprint(defaultHop5); err != nil || fp != 0 {
		t.Fatalf("ContentFingerprint(defaultHop5) = (%d, %v), want (0, nil)", fp, err)
	}
	for _, pair := range [][2][]byte{{nil, defaultHop5}, {defaultHop5, nil}, {defaultHop0, defaultHop5}, {nil, defaultHop0}} {
		same, err := SameContent(pair[0], pair[1])
		if err != nil || !same {
			t.Fatalf("SameContent(%v, %v) = (%v, %v), want (true, nil)", len(pair[0]), len(pair[1]), same, err)
		}
	}

	// Non-default routing ignores only hop_depth on retry, while rejecting wake_uids/wake_all diffs.
	r0, err := EncodeAgentRouting(AgentRouting{WakeUIDs: []string{"agent:ops"}, TraceID: "tr-1", CausationMsgID: 77, HopDepth: 0})
	if err != nil {
		t.Fatalf("EncodeAgentRouting(r0) error = %v", err)
	}
	r4, err := WithAgentRoutingHopDepth(r0, 4)
	if err != nil {
		t.Fatalf("WithAgentRoutingHopDepth(r0, 4) error = %v", err)
	}
	rDiff, err := EncodeAgentRouting(AgentRouting{WakeUIDs: []string{"agent:dba"}, TraceID: "tr-1", CausationMsgID: 77, HopDepth: 4})
	if err != nil {
		t.Fatalf("EncodeAgentRouting(rDiff) error = %v", err)
	}

	fp0, err := ContentFingerprint(r0)
	if err != nil || fp0 == 0 {
		t.Fatalf("ContentFingerprint(r0) = (%d, %v), want non-zero", fp0, err)
	}
	fp4, err := ContentFingerprint(r4)
	if err != nil || fp4 != fp0 {
		t.Fatalf("ContentFingerprint(r4) = (%d, %v), want %d", fp4, err, fp0)
	}
	if same, err := SameContent(r0, r4); err != nil || !same {
		t.Fatalf("SameContent(r0, r4) = (%v, %v), want (true, nil)", same, err)
	}
	if same, err := SameContent(r0, rDiff); err != nil || same {
		t.Fatalf("SameContent(r0, rDiff) = (%v, %v), want (false, nil)", same, err)
	}
	if same, err := SameContent(nil, r0); err != nil || same {
		t.Fatalf("SameContent(nil, r0) = (%v, %v), want (false, nil)", same, err)
	}
}
