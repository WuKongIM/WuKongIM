// Package publication defines bounded, entry-neutral publication attributes
// that must follow a message through durable replication and recovery.
package publication

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"strings"
	"unicode/utf8"
)

const (
	// MaxEncodedBytes bounds the complete value, including publisher identity.
	MaxEncodedBytes  = 32 << 10
	MaxProperties    = 128
	MaxIdentityBytes = 1024
	MaxTopicBytes    = 2048
	// MaxWillTemplateBytes reserves the sized server identity before CONNECT
	// accepts a Will. Publishing that template must still fit MaxEncodedBytes.
	MaxWillTemplateBytes = MaxEncodedBytes - 2 - len(serverWillKeyPrefix) - 64
	serverWillKeyPrefix  = "mqtt-will-v1:"
)

var (
	ErrInvalid     = errors.New("invalid publication metadata")
	ErrTooLarge    = errors.New("publication metadata limit exceeded")
	ErrUnsupported = errors.New("unsupported publication metadata format")
)

// Source identifies the immutable origin, not the current connection or owner.
type Source byte

const (
	SourceMQTT       Source = 1
	SourceWill       Source = 2
	SourceAgentGroup Source = 3
)

// Kind is a durable semantic property identifier, independent of wire IDs.
type Kind byte

const (
	PayloadFormat   Kind = 1
	MessageExpiry   Kind = 2
	ContentType     Kind = 3
	ResponseTopic   Kind = 4
	CorrelationData Kind = 5
	UserProperty    Kind = 6
)

// Property is one ordered content attribute. Only the fields used by Kind may
// be populated; user properties alone may occur more than once.
type Property struct {
	Kind   Kind
	Number uint32
	Text   string
	Value  string
	Binary []byte
}

// Metadata is immutable publication provenance and content, never an authority
// proof. Native publications omit this optional value entirely.
type Metadata struct {
	Source Source
	// QoS is the original publication QoS, not a recipient's negotiated QoS.
	QoS byte
	// AcceptedAtMS is MQTT ingress time. Will uses zero and starts its expiry
	// clock at the immutable source message's ServerTimestampMS instead.
	AcceptedAtMS int64
	// PublisherNamespace and PublisherClientID identify the stable publisher
	// across reconnects; they do not confer current connection authority.
	PublisherNamespace string
	PublisherClientID  string
	// OriginalTopic is provenance, not necessarily the recipient's output topic.
	OriginalTopic string
	Properties    []Property
	// ServerWillKey binds a published Will to its durable server intent. Empty
	// values retain the v1 template format; only SourceWill may use this domain.
	// The key does not prove execution authority and is never a wire property.
	ServerWillKey string
	// AgentRouting holds bounded selective-wakeup and causal metadata for
	// SourceAgentGroup publications (wire version 3).
	AgentRouting *AgentRouting
}

// DeliveryInfo summarizes validated delivery-relevant fields extracted from
// encoded publication metadata without allocating unused provenance strings.
type DeliveryInfo struct {
	Source           Source
	QoS              byte
	AcceptedAtMS     int64
	ExpiryDeadlineMS int64
	HasExpiry        bool
	PropertyCount    int
}

// ExpiryDeadlineMS preserves the original lifetime without restarting it on a
// retry or replay copy. Will requires the original source append timestamp.
// A present zero interval expires immediately; absence means no message expiry.
// Delivery policy must not abandon an already begun QoS exchange at this time.
func (m Metadata) ExpiryDeadlineMS(serverTimestampMS int64) (int64, bool, error) {
	if m.Source == SourceAgentGroup {
		if m.AgentRouting == nil {
			return 0, false, ErrInvalid
		}
		if _, _, err := validateAndSizeAgentRouting(*m.AgentRouting); err != nil {
			return 0, false, err
		}
		return 0, false, nil
	}
	if _, err := m.encodedSize(); err != nil {
		return 0, false, err
	}
	for _, p := range m.Properties {
		if p.Kind != MessageExpiry {
			continue
		}
		return computeExpiryDeadline(m.Source, m.AcceptedAtMS, serverTimestampMS, p.Number)
	}
	return 0, false, nil
}

func computeExpiryDeadline(source Source, acceptedAtMS, serverTimestampMS int64, expirySec uint32) (int64, bool, error) {
	basis := acceptedAtMS
	if source == SourceWill {
		basis = serverTimestampMS
	}
	durationMS := int64(expirySec) * 1000
	if basis <= 0 || basis > math.MaxInt64-durationMS {
		return 0, false, ErrInvalid
	}
	return basis + durationMS, true, nil
}

// Encode returns an owned canonical value: v2 for a keyed Will, otherwise v1.
// The full allocation, including the server identity, is bounded.
func Encode(m Metadata) ([]byte, error) {
	if m.Source == SourceAgentGroup {
		if m.AgentRouting == nil {
			return nil, ErrInvalid
		}
		return EncodeAgentRouting(*m.AgentRouting)
	}
	n, err := m.encodedSize()
	if err != nil {
		return nil, err
	}
	b := make([]byte, 3, n)
	b[0], b[1], b[2] = 1, byte(m.Source), m.QoS
	if m.ServerWillKey != "" {
		b[0] = 2
	}
	b = binary.BigEndian.AppendUint64(b, uint64(m.AcceptedAtMS))
	b = appendString(b, m.PublisherNamespace)
	b = appendString(b, m.PublisherClientID)
	b = appendString(b, m.OriginalTopic)
	b = binary.BigEndian.AppendUint16(b, uint16(len(m.Properties)))
	for _, p := range m.Properties {
		b = append(b, byte(p.Kind))
		switch p.Kind {
		case PayloadFormat:
			b = append(b, byte(p.Number))
		case MessageExpiry:
			b = binary.BigEndian.AppendUint32(b, p.Number)
		case ContentType, ResponseTopic:
			b = appendString(b, p.Text)
		case CorrelationData:
			b = binary.BigEndian.AppendUint16(b, uint16(len(p.Binary)))
			b = append(b, p.Binary...)
		case UserProperty:
			b = appendString(b, p.Text)
			b = appendString(b, p.Value)
		}
	}
	if m.ServerWillKey != "" {
		b = appendString(b, m.ServerWillKey)
	}
	return b, nil
}

func appendString(b []byte, s string) []byte {
	b = binary.BigEndian.AppendUint16(b, uint16(len(s)))
	return append(b, s...)
}

type parsedMetadata struct {
	version       byte
	source        Source
	qos           byte
	acceptedAtMS  int64
	nsRaw         []byte
	clientRaw     []byte
	topicRaw      []byte
	willKeyRaw    []byte
	propBytes     []byte
	propCount     int
	propTextBytes int
	hasExpiry     bool
	expirySec     uint32
}

// Validate checks complete wire and semantic validity of encoded publication
// metadata (v1 MQTT, v2 keyed Will, or v3 AgentGroup) with zero heap allocations.
// Its error classification matches Decode identically.
func Validate(b []byte) error {
	_, err := parseAndValidateEncoded(b)
	return err
}

// ValidateExpiry validates encoded publication metadata and verifies its expiry
// deadline arithmetic against serverTimestampMS with zero heap allocations.
// It also reports whether the metadata carries a v2 server Will key.
func ValidateExpiry(b []byte, serverTimestampMS int64) (deadlineMS int64, hasExpiry bool, hasServerWillKey bool, err error) {
	parsed, err := parseAndValidateEncoded(b)
	if err != nil {
		return 0, false, false, err
	}
	if parsed.source == SourceAgentGroup {
		return 0, false, false, nil
	}
	if parsed.hasExpiry {
		deadlineMS, hasExpiry, err = computeExpiryDeadline(parsed.source, parsed.acceptedAtMS, serverTimestampMS, parsed.expirySec)
		if err != nil {
			return 0, false, false, err
		}
	}
	return deadlineMS, hasExpiry, len(parsed.willKeyRaw) > 0, nil
}

// VisitDelivery validates encoded publication metadata, verifies expiry against
// serverTimestampMS, and invokes visit in wire order for each semantic property
// with independently owned strings and binary slices. When no properties are
// present, VisitDelivery performs zero heap allocations.
func VisitDelivery(b []byte, serverTimestampMS int64, visit func(Property) error) (DeliveryInfo, error) {
	parsed, err := parseAndValidateEncoded(b)
	if err != nil {
		return DeliveryInfo{}, err
	}
	info := DeliveryInfo{
		Source:        parsed.source,
		QoS:           parsed.qos,
		AcceptedAtMS:  parsed.acceptedAtMS,
		PropertyCount: parsed.propCount,
	}
	if parsed.source == SourceAgentGroup {
		return info, nil
	}
	if parsed.hasExpiry {
		info.ExpiryDeadlineMS, info.HasExpiry, err = computeExpiryDeadline(parsed.source, parsed.acceptedAtMS, serverTimestampMS, parsed.expirySec)
		if err != nil {
			return DeliveryInfo{}, err
		}
	}
	if visit == nil || parsed.propCount == 0 {
		return info, nil
	}
	var arena string
	if parsed.propTextBytes > 0 {
		var sb strings.Builder
		sb.Grow(parsed.propTextBytes)
		pd := decoder{b: parsed.propBytes}
		for i := 0; i < parsed.propCount; i++ {
			switch Kind(pd.number(1)) {
			case PayloadFormat:
				pd.number(1)
			case MessageExpiry:
				pd.number(4)
			case ContentType, ResponseTopic:
				sb.Write(pd.sized())
			case CorrelationData:
				pd.sized()
			case UserProperty:
				sb.Write(pd.sized())
				sb.Write(pd.sized())
			}
		}
		arena = sb.String()
	}
	pd := decoder{b: parsed.propBytes}
	pos := 0
	for i := 0; i < parsed.propCount; i++ {
		p := Property{Kind: Kind(pd.number(1))}
		switch p.Kind {
		case PayloadFormat:
			p.Number = uint32(pd.number(1))
		case MessageExpiry:
			p.Number = uint32(pd.number(4))
		case ContentType, ResponseTopic:
			raw := pd.sized()
			if len(raw) > 0 {
				p.Text = arena[pos : pos+len(raw)]
				pos += len(raw)
			}
		case CorrelationData:
			p.Binary = bytes.Clone(pd.sized())
		case UserProperty:
			kRaw := pd.sized()
			if len(kRaw) > 0 {
				p.Text = arena[pos : pos+len(kRaw)]
				pos += len(kRaw)
			}
			vRaw := pd.sized()
			if len(vRaw) > 0 {
				p.Value = arena[pos : pos+len(vRaw)]
				pos += len(vRaw)
			}
		}
		if err := visit(p); err != nil {
			return DeliveryInfo{}, err
		}
	}
	return info, nil
}

func parseAndValidateEncoded(b []byte) (parsedMetadata, error) {
	var parsed parsedMetadata
	if len(b) > MaxEncodedBytes {
		return parsed, ErrTooLarge
	}
	if len(b) == 0 {
		return parsed, ErrInvalid
	}
	if b[0] == agentGroupWireVersion {
		if err := validateAgentRoutingRaw(b); err != nil {
			return parsed, err
		}
		parsed.version = agentGroupWireVersion
		parsed.source = SourceAgentGroup
		return parsed, nil
	}
	if b[0] != 1 && b[0] != 2 {
		return parsed, ErrUnsupported
	}
	parsed.version = b[0]
	d := decoder{b: b[1:]}
	parsed.source = Source(d.number(1))
	parsed.qos = byte(d.number(1))
	parsed.acceptedAtMS = int64(d.number(8))
	parsed.nsRaw = d.sized()
	parsed.clientRaw = d.sized()
	parsed.topicRaw = d.sized()
	count := d.number(2)
	if count > MaxProperties {
		return parsed, ErrTooLarge
	}
	parsed.propCount = int(count)
	propStart := d.b
	for i := uint64(0); i < count && !d.failed; i++ {
		switch Kind(d.number(1)) {
		case PayloadFormat:
			d.number(1)
		case MessageExpiry:
			d.number(4)
		case ContentType, ResponseTopic:
			d.sized()
		case CorrelationData:
			d.sized()
		case UserProperty:
			d.sized()
			d.sized()
		default:
			return parsed, ErrUnsupported
		}
	}
	propLen := len(propStart) - len(d.b)
	parsed.propBytes = propStart[:propLen]
	if b[0] == 2 {
		parsed.willKeyRaw = d.sized()
		if len(parsed.willKeyRaw) == 0 {
			return parsed, ErrInvalid
		}
	}
	if d.failed || len(d.b) != 0 {
		return parsed, ErrInvalid
	}
	if parsed.source != SourceMQTT && parsed.source != SourceWill || parsed.qos > 1 ||
		parsed.source == SourceMQTT && parsed.acceptedAtMS <= 0 || parsed.source == SourceWill && parsed.acceptedAtMS != 0 ||
		!validIdentityBytes(parsed.nsRaw) || !validIdentityBytes(parsed.clientRaw) ||
		len(parsed.topicRaw) > MaxTopicBytes || !validTopicBytes(parsed.topicRaw) {
		return parsed, ErrInvalid
	}
	if len(parsed.willKeyRaw) > 0 {
		if parsed.source != SourceWill || !validServerWillKeyBytes(parsed.willKeyRaw) {
			return parsed, ErrInvalid
		}
	}
	var seen uint8
	pd := decoder{b: parsed.propBytes}
	for i := 0; i < parsed.propCount; i++ {
		kind := Kind(pd.number(1))
		if kind != UserProperty && seen&(1<<kind) != 0 {
			return parsed, ErrInvalid
		}
		seen |= 1 << kind
		switch kind {
		case PayloadFormat:
			if pd.number(1) > 1 {
				return parsed, ErrInvalid
			}
		case MessageExpiry:
			parsed.expirySec = uint32(pd.number(4))
			parsed.hasExpiry = true
		case ContentType:
			raw := pd.sized()
			if !validBytes(raw) {
				return parsed, ErrInvalid
			}
			parsed.propTextBytes += len(raw)
		case ResponseTopic:
			raw := pd.sized()
			if !validTopicBytes(raw) {
				return parsed, ErrInvalid
			}
			parsed.propTextBytes += len(raw)
		case CorrelationData:
			pd.sized()
		case UserProperty:
			kRaw := pd.sized()
			vRaw := pd.sized()
			if !validBytes(kRaw) || !validBytes(vRaw) {
				return parsed, ErrInvalid
			}
			parsed.propTextBytes += len(kRaw) + len(vRaw)
		}
	}
	return parsed, nil
}

// Decode returns owned strings and binary values, rejecting partial or future
// data instead of dropping attributes that affect delivery after recovery.
func Decode(b []byte) (Metadata, error) {
	if len(b) > MaxEncodedBytes {
		return Metadata{}, ErrTooLarge
	}
	if len(b) == 0 {
		return Metadata{}, ErrInvalid
	}
	if b[0] == agentGroupWireVersion {
		routing, err := decodeAgentRoutingRaw(b)
		if err != nil {
			return Metadata{}, err
		}
		return Metadata{
			Source:       SourceAgentGroup,
			AgentRouting: &routing,
		}, nil
	}
	parsed, err := parseAndValidateEncoded(b)
	if err != nil {
		return Metadata{}, err
	}
	totalText := len(parsed.nsRaw) + len(parsed.clientRaw) + len(parsed.topicRaw) + len(parsed.willKeyRaw) + parsed.propTextBytes
	var sb strings.Builder
	sb.Grow(totalText)
	sb.Write(parsed.nsRaw)
	sb.Write(parsed.clientRaw)
	sb.Write(parsed.topicRaw)
	if len(parsed.willKeyRaw) > 0 {
		sb.Write(parsed.willKeyRaw)
	}
	if parsed.propTextBytes > 0 {
		pd := decoder{b: parsed.propBytes}
		for i := 0; i < parsed.propCount; i++ {
			switch Kind(pd.number(1)) {
			case PayloadFormat:
				pd.number(1)
			case MessageExpiry:
				pd.number(4)
			case ContentType, ResponseTopic:
				sb.Write(pd.sized())
			case CorrelationData:
				pd.sized()
			case UserProperty:
				sb.Write(pd.sized())
				sb.Write(pd.sized())
			}
		}
	}
	arena := sb.String()
	pos := 0
	ns := arena[pos : pos+len(parsed.nsRaw)]
	pos += len(parsed.nsRaw)
	clientID := arena[pos : pos+len(parsed.clientRaw)]
	pos += len(parsed.clientRaw)
	origTopic := arena[pos : pos+len(parsed.topicRaw)]
	pos += len(parsed.topicRaw)
	var willKey string
	if len(parsed.willKeyRaw) > 0 {
		willKey = arena[pos : pos+len(parsed.willKeyRaw)]
		pos += len(parsed.willKeyRaw)
	}
	m := Metadata{
		Source:             parsed.source,
		QoS:                parsed.qos,
		AcceptedAtMS:       parsed.acceptedAtMS,
		PublisherNamespace: ns,
		PublisherClientID:  clientID,
		OriginalTopic:      origTopic,
		ServerWillKey:      willKey,
	}
	if parsed.propCount > 0 {
		m.Properties = make([]Property, parsed.propCount)
		pd := decoder{b: parsed.propBytes}
		for i := 0; i < parsed.propCount; i++ {
			p := Property{Kind: Kind(pd.number(1))}
			switch p.Kind {
			case PayloadFormat:
				p.Number = uint32(pd.number(1))
			case MessageExpiry:
				p.Number = uint32(pd.number(4))
			case ContentType, ResponseTopic:
				raw := pd.sized()
				if len(raw) > 0 {
					p.Text = arena[pos : pos+len(raw)]
					pos += len(raw)
				}
			case CorrelationData:
				p.Binary = bytes.Clone(pd.sized())
			case UserProperty:
				kRaw := pd.sized()
				if len(kRaw) > 0 {
					p.Text = arena[pos : pos+len(kRaw)]
					pos += len(kRaw)
				}
				vRaw := pd.sized()
				if len(vRaw) > 0 {
					p.Value = arena[pos : pos+len(vRaw)]
					pos += len(vRaw)
				}
			}
			m.Properties[i] = p
		}
	}
	return m, nil
}

type decoder struct {
	b      []byte
	failed bool
}

func (d *decoder) number(n int) uint64 {
	if len(d.b) < n {
		d.failed = true
		return 0
	}
	var v uint64
	switch n {
	case 1:
		v = uint64(d.b[0])
	case 2:
		v = uint64(binary.BigEndian.Uint16(d.b[:2]))
	case 4:
		v = uint64(binary.BigEndian.Uint32(d.b[:4]))
	case 8:
		v = binary.BigEndian.Uint64(d.b[:8])
	default:
		for _, b := range d.b[:n] {
			v = v<<8 | uint64(b)
		}
	}
	d.b = d.b[n:]
	return v
}
func (d *decoder) sized() []byte {
	n := int(d.number(2))
	if d.failed || len(d.b) < n {
		d.failed = true
		return nil
	}
	b := d.b[:n]
	d.b = d.b[n:]
	return b
}

// encodedSize validates all semantic fields before either allocation or use.
func (m Metadata) encodedSize() (int, error) {
	if m.Source != SourceMQTT && m.Source != SourceWill || m.QoS > 1 ||
		m.Source == SourceMQTT && m.AcceptedAtMS <= 0 || m.Source == SourceWill && m.AcceptedAtMS != 0 ||
		!validIdentity(m.PublisherNamespace) || !validIdentity(m.PublisherClientID) ||
		len(m.OriginalTopic) > MaxTopicBytes || !validTopic(m.OriginalTopic) {
		return 0, ErrInvalid
	}
	if len(m.Properties) > MaxProperties {
		return 0, ErrTooLarge
	}
	n := 19 + len(m.PublisherNamespace) + len(m.PublisherClientID) + len(m.OriginalTopic)
	if m.ServerWillKey != "" {
		if m.Source != SourceWill || !ValidServerWillKey(m.ServerWillKey) {
			return 0, ErrInvalid
		}
		n += 2 + len(m.ServerWillKey)
	}
	var seen uint8
	for _, p := range m.Properties {
		if p.Kind < PayloadFormat || p.Kind > UserProperty {
			return 0, ErrUnsupported
		}
		if p.Kind != UserProperty && seen&(1<<p.Kind) != 0 {
			return 0, ErrInvalid
		}
		seen |= 1 << p.Kind
		if len(p.Text) > MaxEncodedBytes || len(p.Value) > MaxEncodedBytes || len(p.Binary) > MaxEncodedBytes {
			return 0, ErrTooLarge
		}
		if !validString(p.Text) || !validString(p.Value) {
			return 0, ErrInvalid
		}
		n++
		switch p.Kind {
		case PayloadFormat, MessageExpiry:
			if p.Text != "" || p.Value != "" || len(p.Binary) != 0 || p.Kind == PayloadFormat && p.Number > 1 {
				return 0, ErrInvalid
			}
			if p.Kind == PayloadFormat {
				n++
			} else {
				n += 4
			}
		case ContentType, ResponseTopic:
			if p.Number != 0 || p.Value != "" || len(p.Binary) != 0 || p.Kind == ResponseTopic && !validTopic(p.Text) {
				return 0, ErrInvalid
			}
			n += 2 + len(p.Text)
		case CorrelationData:
			if p.Number != 0 || p.Text != "" || p.Value != "" {
				return 0, ErrInvalid
			}
			n += 2 + len(p.Binary)
		case UserProperty:
			if p.Number != 0 || len(p.Binary) != 0 {
				return 0, ErrInvalid
			}
			n += 4 + len(p.Text) + len(p.Value)
		}
		if n > MaxEncodedBytes {
			return 0, ErrTooLarge
		}
	}
	return n, nil
}

func validString(s string) bool { return utf8.ValidString(s) && strings.IndexByte(s, 0) < 0 }
func validIdentity(s string) bool {
	return len(s) <= MaxIdentityBytes && strings.TrimSpace(s) != "" && validString(s)
}
func validTopic(s string) bool {
	return s != "" && validString(s) && strings.IndexByte(s, '#') < 0 && strings.IndexByte(s, '+') < 0
}

func validBytes(b []byte) bool { return utf8.Valid(b) && bytes.IndexByte(b, 0) < 0 }
func validTopicBytes(b []byte) bool {
	return len(b) > 0 && validBytes(b) && bytes.IndexByte(b, '#') < 0 && bytes.IndexByte(b, '+') < 0
}

// ValidServerWillKey checks the canonical durable Will intent identity. It
// validates syntax only; authority comes from the fenced Will lifecycle.
func ValidServerWillKey(key string) bool {
	if len(key) != len(serverWillKeyPrefix)+64 || !strings.HasPrefix(key, serverWillKeyPrefix) {
		return false
	}
	for i := len(serverWillKeyPrefix); i < len(key); i++ {
		b := key[i]
		if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f') {
			return false
		}
	}
	return true
}

func validServerWillKeyBytes(key []byte) bool {
	if len(key) != len(serverWillKeyPrefix)+64 || string(key[:len(serverWillKeyPrefix)]) != serverWillKeyPrefix {
		return false
	}
	for _, b := range key[len(serverWillKeyPrefix):] {
		if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f') {
			return false
		}
	}
	return true
}

// SameContent compares canonical publication content for an application-key
// retry. It validates both optional values and excludes only the server-assigned
// ingress clock. Callers must retain the original record/clock on a match and
// compare the body separately. This is not an MQTT packet-exchange identity.
func SameContent(left, right []byte) (bool, error) {
	if len(left) != 0 {
		if err := Validate(left); err != nil {
			return false, err
		}
	}
	if len(right) != 0 {
		if err := Validate(right); err != nil {
			return false, err
		}
	}
	if len(left) == 0 && len(right) == 0 {
		return true, nil
	}
	if (len(left) > 0 && left[0] == agentGroupWireVersion) || (len(right) > 0 && right[0] == agentGroupWireVersion) {
		return sameAgentGroupContent(left, right), nil
	}
	if len(left) == 0 || len(right) == 0 {
		return false, nil
	}
	// Both versions have version/source/QoS, then the eight-byte ingress clock.
	return bytes.Equal(left[:3], right[:3]) && bytes.Equal(left[11:], right[11:]), nil
}

// ContentFingerprint returns a bounded lookup hash that excludes the ingress
// clock (for MQTT/Will) or server-authoritative hop_depth (for AgentGroup). It
// validates optional metadata and returns zero for native messages and default
// AgentGroup routing metadata. Collisions remain possible: callers must confirm
// matches with SameContent.
func ContentFingerprint(value []byte) (uint64, error) {
	if len(value) == 0 {
		return 0, nil
	}
	if err := Validate(value); err != nil {
		return 0, err
	}
	if value[0] == agentGroupWireVersion {
		return agentGroupContentFingerprint(value), nil
	}
	hash := uint64(14695981039346656037)
	for _, b := range value[:3] {
		hash ^= uint64(b)
		hash *= 1099511628211
	}
	for _, b := range value[11:] {
		hash ^= uint64(b)
		hash *= 1099511628211
	}
	return hash, nil
}
