package publication

import (
	"bytes"
	"encoding/binary"
	"unicode/utf8"
)

const (
	// agentGroupWireVersion identifies compact durable AgentGroup routing metadata.
	agentGroupWireVersion byte = 3
	// agentGroupFlagWakeAll marks explicit channel-wide wakeup in flags byte.
	agentGroupFlagWakeAll byte = 1 << 0
	// agentGroupHeaderBytes is [version:1][source:1][flags:1][hop_depth:2][causation_msg_id:8][trace_len:2][wake_count:1].
	agentGroupHeaderBytes = 16

	// MaxAgentGroupEncodedBytes caps complete durable AgentGroup routing metadata at 4 KiB.
	MaxAgentGroupEncodedBytes = 4 << 10
	// MaxAgentRoutingWakeUIDs bounds distinct targeted wakeup UIDs per message.
	MaxAgentRoutingWakeUIDs = 64
	// MaxAgentRoutingTraceIDBytes bounds optional trace_id strings.
	MaxAgentRoutingTraceIDBytes = 128
	// MaxAgentRoutingHopDepth bounds the maximum permitted causal hop depth.
	MaxAgentRoutingHopDepth uint16 = 64
)

// AgentRouting stores bounded selective-wakeup and causal-guardrail metadata
// persisted alongside AgentGroup (12) and derived Thread (t1/12/...) messages.
type AgentRouting struct {
	// WakeUIDs lists deduplicated target member UIDs requested for wakeup (<= 64).
	WakeUIDs []string
	// WakeAll requests waking every channel member (subject to sender authorization).
	WakeAll bool
	// TraceID carries an optional multi-turn correlation identifier (<= 128 bytes).
	TraceID string
	// CausationMsgID optionally links to the triggering parent message ID.
	CausationMsgID uint64
	// HopDepth stores the server-authoritative causal hop depth (<= 64).
	HopDepth uint16
}

// EncodeAgentRouting validates and encodes bounded AgentGroup routing metadata
// into the version-3 publication wire format.
func EncodeAgentRouting(r AgentRouting) ([]byte, error) {
	wakeUIDs, size, err := validateAndSizeAgentRouting(r)
	if err != nil {
		return nil, err
	}
	b := make([]byte, 0, size)
	var flags byte
	if r.WakeAll {
		flags |= agentGroupFlagWakeAll
	}
	b = append(b, agentGroupWireVersion, byte(SourceAgentGroup), flags)
	b = binary.BigEndian.AppendUint16(b, r.HopDepth)
	b = binary.BigEndian.AppendUint64(b, r.CausationMsgID)
	b = appendString(b, r.TraceID)
	b = append(b, byte(len(wakeUIDs)))
	for _, uid := range wakeUIDs {
		b = appendString(b, uid)
	}
	return b, nil
}

// DecodeAgentRouting decodes AgentGroup routing metadata when b holds a
// SourceAgentGroup publication payload. For empty or non-AgentGroup valid
// publication metadata (such as MQTT/Will), it returns (zero, false, nil).
func DecodeAgentRouting(b []byte) (AgentRouting, bool, error) {
	if len(b) == 0 {
		return AgentRouting{}, false, nil
	}
	if b[0] != agentGroupWireVersion {
		if err := Validate(b); err != nil {
			return AgentRouting{}, false, err
		}
		return AgentRouting{}, false, nil
	}
	r, err := decodeAgentRoutingRaw(b)
	if err != nil {
		return AgentRouting{}, false, err
	}
	return r, true, nil
}

// AgentRoutingView holds validated borrowed slices into a version-3
// SourceAgentGroup publication blob without heap allocation. Its byte slices
// alias the input slice and must not be mutated or retained past the input.
type AgentRoutingView struct {
	HopDepth       uint16
	CausationMsgID uint64
	WakeAll        bool
	TraceID        []byte
	WakeUIDCount   int
	WakeUIDs       [MaxAgentRoutingWakeUIDs][]byte
}

// ParseAgentRoutingView validates and populates out with borrowed views into a
// version-3 SourceAgentGroup publication blob with zero heap allocations. For
// empty or valid non-AgentGroup publication metadata (such as MQTT/Will), it
// returns (false, nil).
func ParseAgentRoutingView(b []byte, out *AgentRoutingView) (bool, error) {
	if out == nil {
		return false, ErrInvalid
	}
	*out = AgentRoutingView{}
	if len(b) == 0 {
		return false, nil
	}
	if b[0] != agentGroupWireVersion {
		if err := Validate(b); err != nil {
			return false, err
		}
		return false, nil
	}
	if len(b) > MaxAgentGroupEncodedBytes {
		return false, ErrTooLarge
	}
	if len(b) < agentGroupHeaderBytes {
		return false, ErrInvalid
	}
	if Source(b[1]) != SourceAgentGroup {
		return false, ErrInvalid
	}
	flags := b[2]
	if flags&^agentGroupFlagWakeAll != 0 {
		return false, ErrInvalid
	}
	hopDepth := binary.BigEndian.Uint16(b[3:5])
	if hopDepth > MaxAgentRoutingHopDepth {
		return false, ErrInvalid
	}
	causation := binary.BigEndian.Uint64(b[5:13])
	traceLen := int(binary.BigEndian.Uint16(b[13:15]))
	pos := 15
	if pos+traceLen+1 > len(b) {
		return false, ErrInvalid
	}
	traceID := b[pos : pos+traceLen]
	pos += traceLen
	if len(traceID) > MaxAgentRoutingTraceIDBytes {
		return false, ErrTooLarge
	}
	if len(traceID) > 0 && !validTraceIDBytes(traceID) {
		return false, ErrInvalid
	}
	count := int(b[pos])
	pos++
	if count > MaxAgentRoutingWakeUIDs {
		return false, ErrTooLarge
	}
	for i := 0; i < count; i++ {
		if pos+2 > len(b) {
			return false, ErrInvalid
		}
		n := int(binary.BigEndian.Uint16(b[pos : pos+2]))
		pos += 2
		if pos+n > len(b) {
			return false, ErrInvalid
		}
		uid := b[pos : pos+n]
		pos += n
		if !validIdentityBytes(uid) {
			return false, ErrInvalid
		}
		for j := 0; j < i; j++ {
			if bytes.Equal(out.WakeUIDs[j], uid) {
				return false, ErrInvalid
			}
		}
		out.WakeUIDs[i] = uid
	}
	if pos != len(b) {
		return false, ErrInvalid
	}
	out.HopDepth = hopDepth
	out.CausationMsgID = causation
	out.WakeAll = flags&agentGroupFlagWakeAll != 0
	out.TraceID = traceID
	out.WakeUIDCount = count
	return true, nil
}

func validTraceIDBytes(b []byte) bool {
	if !utf8.Valid(b) {
		return false
	}
	for _, c := range b {
		if c < 0x20 || c == 0x7f {
			return false
		}
	}
	return true
}

func validIdentityBytes(b []byte) bool {
	return len(b) <= MaxIdentityBytes && len(bytes.TrimSpace(b)) > 0 && utf8.Valid(b) && bytes.IndexByte(b, 0) < 0
}

// WithAgentRoutingHopDepth returns encoded SourceAgentGroup metadata carrying
// the server-authoritative hopDepth while preserving all caller routing fields.
// A nil or empty input encodes a default AgentRouting carrying only hopDepth.
func WithAgentRoutingHopDepth(b []byte, hopDepth uint16) ([]byte, error) {
	if hopDepth > MaxAgentRoutingHopDepth {
		return nil, ErrInvalid
	}
	if len(b) == 0 {
		return EncodeAgentRouting(AgentRouting{HopDepth: hopDepth})
	}
	r, ok, err := DecodeAgentRouting(b)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrInvalid
	}
	r.HopDepth = hopDepth
	return EncodeAgentRouting(r)
}

// AllowsEmptyPayload reports whether b carries a publication metadata domain
// that permits empty message bodies (MQTT and MQTT Will only).
func AllowsEmptyPayload(b []byte) bool {
	if len(b) < 2 {
		return false
	}
	return (b[0] == 1 || b[0] == 2) && (Source(b[1]) == SourceMQTT || Source(b[1]) == SourceWill)
}

func validateAgentRoutingRaw(b []byte) error {
	if len(b) > MaxAgentGroupEncodedBytes {
		return ErrTooLarge
	}
	if len(b) < agentGroupHeaderBytes {
		return ErrInvalid
	}
	if b[0] != agentGroupWireVersion {
		return ErrUnsupported
	}
	if Source(b[1]) != SourceAgentGroup {
		return ErrInvalid
	}
	flags := b[2]
	if flags&^agentGroupFlagWakeAll != 0 {
		return ErrInvalid
	}
	d := decoder{b: b[3:]}
	hopDepth := uint16(d.number(2))
	_ = d.number(8)
	traceRaw := d.sized()
	count := int(d.number(1))
	if d.failed {
		return ErrInvalid
	}
	if count > MaxAgentRoutingWakeUIDs {
		return ErrTooLarge
	}
	var uids [MaxAgentRoutingWakeUIDs][]byte
	for i := 0; i < count && !d.failed; i++ {
		uids[i] = d.sized()
	}
	if d.failed || len(d.b) != 0 {
		return ErrInvalid
	}
	if hopDepth > MaxAgentRoutingHopDepth {
		return ErrInvalid
	}
	if len(traceRaw) > MaxAgentRoutingTraceIDBytes {
		return ErrTooLarge
	}
	if len(traceRaw) > 0 && !validTraceIDBytes(traceRaw) {
		return ErrInvalid
	}
	for i := 0; i < count; i++ {
		uid := uids[i]
		if !validIdentityBytes(uid) {
			return ErrInvalid
		}
		for j := 0; j < i; j++ {
			if bytes.Equal(uids[j], uid) {
				return ErrInvalid
			}
		}
	}
	return nil
}

func decodeAgentRoutingRaw(b []byte) (AgentRouting, error) {
	if len(b) > MaxAgentGroupEncodedBytes {
		return AgentRouting{}, ErrTooLarge
	}
	if len(b) < agentGroupHeaderBytes {
		return AgentRouting{}, ErrInvalid
	}
	if b[0] != agentGroupWireVersion {
		return AgentRouting{}, ErrUnsupported
	}
	if Source(b[1]) != SourceAgentGroup {
		return AgentRouting{}, ErrInvalid
	}
	flags := b[2]
	if flags&^agentGroupFlagWakeAll != 0 {
		return AgentRouting{}, ErrInvalid
	}
	d := decoder{b: b[3:]}
	hopDepth := uint16(d.number(2))
	causation := d.number(8)
	traceID := string(d.sized())
	count := int(d.number(1))
	if d.failed {
		return AgentRouting{}, ErrInvalid
	}
	if count > MaxAgentRoutingWakeUIDs {
		return AgentRouting{}, ErrTooLarge
	}
	var wakeUIDs []string
	if count > 0 {
		wakeUIDs = make([]string, 0, count)
		for i := 0; i < count && !d.failed; i++ {
			wakeUIDs = append(wakeUIDs, string(d.sized()))
		}
	}
	if d.failed || len(d.b) != 0 {
		return AgentRouting{}, ErrInvalid
	}
	r := AgentRouting{
		WakeUIDs:       wakeUIDs,
		WakeAll:        flags&agentGroupFlagWakeAll != 0,
		TraceID:        traceID,
		CausationMsgID: causation,
		HopDepth:       hopDepth,
	}
	deduped, _, err := validateAndSizeAgentRouting(r)
	if err != nil {
		return AgentRouting{}, err
	}
	if len(deduped) != len(wakeUIDs) {
		return AgentRouting{}, ErrInvalid
	}
	return r, nil
}

func validateAndSizeAgentRouting(r AgentRouting) ([]string, int, error) {
	if r.HopDepth > MaxAgentRoutingHopDepth {
		return nil, 0, ErrInvalid
	}
	if len(r.TraceID) > MaxAgentRoutingTraceIDBytes {
		return nil, 0, ErrTooLarge
	}
	if r.TraceID != "" && !validTraceID(r.TraceID) {
		return nil, 0, ErrInvalid
	}
	size := agentGroupHeaderBytes + len(r.TraceID)
	var wakeUIDs []string
	if len(r.WakeUIDs) > 0 {
		seen := make(map[string]struct{}, min(len(r.WakeUIDs), MaxAgentRoutingWakeUIDs))
		wakeUIDs = make([]string, 0, min(len(r.WakeUIDs), MaxAgentRoutingWakeUIDs))
		for _, uid := range r.WakeUIDs {
			if !validIdentity(uid) {
				return nil, 0, ErrInvalid
			}
			if _, ok := seen[uid]; ok {
				continue
			}
			seen[uid] = struct{}{}
			if len(wakeUIDs) >= MaxAgentRoutingWakeUIDs {
				return nil, 0, ErrTooLarge
			}
			wakeUIDs = append(wakeUIDs, uid)
			size += 2 + len(uid)
			if size > MaxAgentGroupEncodedBytes {
				return nil, 0, ErrTooLarge
			}
		}
	}
	if size > MaxAgentGroupEncodedBytes {
		return nil, 0, ErrTooLarge
	}
	return wakeUIDs, size, nil
}

func validTraceID(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// isDefaultAgentGroupMetadata reports whether a validated version-3 AgentGroup
// blob carries only server-derived hop_depth with all caller routing fields
// empty/default, making its application content equivalent to absent metadata.
func isDefaultAgentGroupMetadata(b []byte) bool {
	if len(b) != agentGroupHeaderBytes || b[0] != agentGroupWireVersion || Source(b[1]) != SourceAgentGroup {
		return false
	}
	if b[2] != 0 { // WakeAll
		return false
	}
	// Bytes [5:16] are causation_msg_id(8), trace_id_len(2), wake_uid_count(1).
	for _, v := range b[5:16] {
		if v != 0 {
			return false
		}
	}
	return true
}

func sameAgentGroupContent(left, right []byte) bool {
	leftDefault := len(left) == 0 || isDefaultAgentGroupMetadata(left)
	rightDefault := len(right) == 0 || isDefaultAgentGroupMetadata(right)
	if leftDefault || rightDefault {
		return leftDefault && rightDefault
	}
	if len(left) < agentGroupHeaderBytes || len(right) < agentGroupHeaderBytes {
		return false
	}
	if left[0] != agentGroupWireVersion || right[0] != agentGroupWireVersion {
		return false
	}
	// Exclude only server-authoritative hop_depth at bytes [3:5].
	return bytes.Equal(left[:3], right[:3]) && bytes.Equal(left[5:], right[5:])
}

func agentGroupContentFingerprint(value []byte) uint64 {
	if len(value) == 0 || isDefaultAgentGroupMetadata(value) {
		return 0
	}
	hash := uint64(14695981039346656037)
	for _, part := range [][]byte{value[:3], value[5:]} {
		for _, b := range part {
			hash ^= uint64(b)
			hash *= 1099511628211
		}
	}
	return hash
}
