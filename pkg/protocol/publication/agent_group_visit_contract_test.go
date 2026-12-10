package publication

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"testing"
)

// TestParseAgentRoutingViewMatchesDecodeAndFailureModes verifies zero-alloc
// ParseAgentRoutingView matches DecodeAgentRouting across valid and malformed blobs.
func TestParseAgentRoutingViewMatchesDecodeAndFailureModes(t *testing.T) {
	validCases := []AgentRouting{
		{HopDepth: 0},
		{HopDepth: 3, WakeAll: true, TraceID: "trace-abc-123", CausationMsgID: 987654321},
		{HopDepth: 2, WakeUIDs: []string{"agent-1", "agent-2<>&"}, TraceID: "t1"},
		func() AgentRouting {
			uids := make([]string, 12)
			for i := range uids {
				uids[i] = fmt.Sprintf("agent-%02d", i)
			}
			return AgentRouting{HopDepth: 5, WakeUIDs: uids, WakeAll: true, TraceID: "trace-12", CausationMsgID: 42}
		}(),
		func() AgentRouting {
			uids := make([]string, MaxAgentRoutingWakeUIDs)
			for i := range uids {
				uids[i] = fmt.Sprintf("u%02d", i)
			}
			return AgentRouting{HopDepth: MaxAgentRoutingHopDepth, WakeUIDs: uids}
		}(),
	}

	for idx, tc := range validCases {
		raw, err := EncodeAgentRouting(tc)
		if err != nil {
			t.Fatalf("case %d EncodeAgentRouting: %v", idx, err)
		}
		want, wantOK, wantErr := DecodeAgentRouting(raw)
		if wantErr != nil || !wantOK {
			t.Fatalf("case %d DecodeAgentRouting = (%v, %v)", idx, wantOK, wantErr)
		}
		var view AgentRoutingView
		gotOK, gotErr := ParseAgentRoutingView(raw, &view)
		if gotErr != nil || !gotOK {
			t.Fatalf("case %d ParseAgentRoutingView = (ok=%v err=%v)", idx, gotOK, gotErr)
		}
		if view.HopDepth != want.HopDepth || view.CausationMsgID != want.CausationMsgID ||
			view.WakeAll != want.WakeAll || string(view.TraceID) != want.TraceID || view.WakeUIDCount != len(want.WakeUIDs) {
			t.Fatalf("case %d mismatch:\ngot:  %+v\nwant: %+v", idx, view, want)
		}
		for i := range want.WakeUIDs {
			if string(view.WakeUIDs[i]) != want.WakeUIDs[i] {
				t.Fatalf("case %d wakeUID[%d] = %q, want %q", idx, i, view.WakeUIDs[i], want.WakeUIDs[i])
			}
		}
	}

	// Non-AgentGroup valid MQTT publication metadata must return (false, nil).
	mqttMeta, err := Encode(Metadata{Source: SourceMQTT, AcceptedAtMS: 1700000000000, PublisherNamespace: "default", PublisherClientID: "c1", OriginalTopic: "sensors/1"})
	if err != nil {
		t.Fatalf("Encode(MQTT): %v", err)
	}
	var view AgentRoutingView
	ok, err := ParseAgentRoutingView(mqttMeta, &view)
	if err != nil || ok {
		t.Fatalf("ParseAgentRoutingView(MQTT) = (ok=%v err=%v), want (false, nil)", ok, err)
	}

	// Empty metadata -> (false, nil); nil destination -> ErrInvalid.
	ok, err = ParseAgentRoutingView(nil, &view)
	if err != nil || ok {
		t.Fatalf("ParseAgentRoutingView(nil) = (ok=%v err=%v), want (false, nil)", ok, err)
	}
	if _, err := ParseAgentRoutingView(mqttMeta, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ParseAgentRoutingView(nil out) = %v, want ErrInvalid", err)
	}

	// Failure modes: duplicate wake UIDs (<= 8 and > 8), bad flags, bad source, trailing bytes,
	// bad hop depth, invalid UTF-8 trace, control char trace, truncated, > MaxAgentGroupEncodedBytes.
	buildRaw := func(source Source, flags byte, hop uint16, trace string, uids []string, trail []byte) []byte {
		b := []byte{agentGroupWireVersion, byte(source), flags}
		b = binary.BigEndian.AppendUint16(b, hop)
		b = binary.BigEndian.AppendUint64(b, 0)
		b = binary.BigEndian.AppendUint16(b, uint16(len(trace)))
		b = append(b, trace...)
		b = append(b, byte(len(uids)))
		for _, u := range uids {
			b = binary.BigEndian.AppendUint16(b, uint16(len(u)))
			b = append(b, u...)
		}
		return append(b, trail...)
	}
	dup10 := make([]string, 10)
	for i := range dup10 {
		dup10[i] = fmt.Sprintf("u%d", i)
	}
	dup10[9] = dup10[2]

	badCases := []struct {
		name string
		raw  []byte
		err  error
	}{
		{name: "too_short", raw: []byte{agentGroupWireVersion, byte(SourceAgentGroup), 0}, err: ErrInvalid},
		{name: "too_large", raw: bytes.Repeat([]byte{agentGroupWireVersion}, MaxAgentGroupEncodedBytes+1), err: ErrTooLarge},
		{name: "bad_source", raw: buildRaw(SourceMQTT, 0, 0, "", nil, nil), err: ErrInvalid},
		{name: "bad_flags", raw: buildRaw(SourceAgentGroup, 0x02, 0, "", nil, nil), err: ErrInvalid},
		{name: "hop_overflow", raw: buildRaw(SourceAgentGroup, 0, MaxAgentRoutingHopDepth+1, "", nil, nil), err: ErrInvalid},
		{name: "trace_ctrl_char", raw: buildRaw(SourceAgentGroup, 0, 0, "bad\ntrace", nil, nil), err: ErrInvalid},
		{name: "trace_invalid_utf8", raw: buildRaw(SourceAgentGroup, 0, 0, string([]byte{0xff, 0xfe}), nil, nil), err: ErrInvalid},
		{name: "dup_uids_small", raw: buildRaw(SourceAgentGroup, 0, 0, "", []string{"a", "b", "a"}, nil), err: ErrInvalid},
		{name: "dup_uids_large", raw: buildRaw(SourceAgentGroup, 0, 0, "", dup10, nil), err: ErrInvalid},
		{name: "invalid_uid_empty", raw: buildRaw(SourceAgentGroup, 0, 0, "", []string{""}, nil), err: ErrInvalid},
		{name: "trailing_byte", raw: buildRaw(SourceAgentGroup, 0, 0, "", []string{"a"}, []byte{0}), err: ErrInvalid},
		{name: "invalid_non_v3", raw: []byte{99, 1, 2}, err: ErrUnsupported},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			var v AgentRoutingView
			ok, err := ParseAgentRoutingView(tc.raw, &v)
			if ok || !errors.Is(err, tc.err) {
				t.Fatalf("ParseAgentRoutingView(%s) = (ok=%v err=%v), want (false, %v)", tc.name, ok, err, tc.err)
			}
			// Must match DecodeAgentRouting error class as well.
			_, decOK, decErr := DecodeAgentRouting(tc.raw)
			if decOK || !errors.Is(decErr, tc.err) {
				t.Fatalf("DecodeAgentRouting(%s) = (ok=%v err=%v), want (false, %v)", tc.name, decOK, decErr, tc.err)
			}
		})
	}

	// Verify 0 heap allocations on ParseAgentRoutingView hot path.
	sample, _ := EncodeAgentRouting(AgentRouting{
		WakeUIDs:       []string{"agent-a", "agent-b"},
		WakeAll:        true,
		TraceID:        "trace-1",
		CausationMsgID: 12345,
		HopDepth:       2,
	})
	allocs := testing.AllocsPerRun(100, func() {
		var v AgentRoutingView
		ok, err := ParseAgentRoutingView(sample, &v)
		if err != nil || !ok || v.HopDepth != 2 || v.CausationMsgID != 12345 || !v.WakeAll || len(v.TraceID) != 7 || v.WakeUIDCount != 2 {
			t.Fatalf("ParseAgentRoutingView = (%v, %v, %+v)", ok, err, v)
		}
	})
	if allocs != 0 {
		t.Fatalf("ParseAgentRoutingView allocs = %v, want 0", allocs)
	}
}
