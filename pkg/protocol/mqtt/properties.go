package mqtt

import (
	"bytes"
	"strings"
	"unicode/utf8"
)

// PropertyID is the MQTT 5 wire property identifier.
type PropertyID byte

const (
	PayloadFormatIndicator          PropertyID = 0x01
	MessageExpiryInterval           PropertyID = 0x02
	ContentType                     PropertyID = 0x03
	ResponseTopic                   PropertyID = 0x08
	CorrelationData                 PropertyID = 0x09
	SubscriptionIdentifier          PropertyID = 0x0b
	SessionExpiryInterval           PropertyID = 0x11
	AssignedClientIdentifier        PropertyID = 0x12
	ServerKeepAlive                 PropertyID = 0x13
	AuthenticationMethod            PropertyID = 0x15
	AuthenticationData              PropertyID = 0x16
	RequestProblemInformation       PropertyID = 0x17
	WillDelayInterval               PropertyID = 0x18
	RequestResponseInformation      PropertyID = 0x19
	ResponseInformation             PropertyID = 0x1a
	ServerReference                 PropertyID = 0x1c
	ReasonString                    PropertyID = 0x1f
	ReceiveMaximum                  PropertyID = 0x21
	TopicAliasMaximum               PropertyID = 0x22
	TopicAlias                      PropertyID = 0x23
	MaximumQoS                      PropertyID = 0x24
	RetainAvailable                 PropertyID = 0x25
	UserProperty                    PropertyID = 0x26
	MaximumPacketSize               PropertyID = 0x27
	WildcardSubscriptionAvailable   PropertyID = 0x28
	SubscriptionIdentifierAvailable PropertyID = 0x29
	SharedSubscriptionAvailable     PropertyID = 0x2a
)

// Property stores exactly the value shape selected by ID. Number is used for
// integer properties, Text for UTF-8 strings, Data for binary, and Text/Value
// for User Property pairs. A slice preserves order and duplicate user keys.
type Property struct {
	ID     PropertyID
	Number uint32
	Text   string
	Value  string
	Data   []byte
}

type propertyKind byte

const (
	propertyByte propertyKind = iota + 1
	propertyUint16
	propertyUint32
	propertyVBI
	propertyText
	propertyBinary
	propertyPair
)

// willProperties is a property context, never a control packet type.
const willProperties Type = 0

func propertyShape(id PropertyID, context Type) propertyKind {
	var kind propertyKind
	var mask uint16
	switch id {
	case PayloadFormatIndicator:
		kind, mask = propertyByte, 1<<PUBLISH|1<<willProperties
	case MessageExpiryInterval:
		kind, mask = propertyUint32, 1<<PUBLISH|1<<willProperties
	case ContentType, ResponseTopic:
		kind, mask = propertyText, 1<<PUBLISH|1<<willProperties
	case CorrelationData:
		kind, mask = propertyBinary, 1<<PUBLISH|1<<willProperties
	case SubscriptionIdentifier:
		kind, mask = propertyVBI, 1<<PUBLISH|1<<SUBSCRIBE
	case SessionExpiryInterval:
		kind, mask = propertyUint32, 1<<CONNECT|1<<CONNACK|1<<DISCONNECT
	case AssignedClientIdentifier, ResponseInformation:
		kind, mask = propertyText, 1<<CONNACK
	case ServerKeepAlive:
		kind, mask = propertyUint16, 1<<CONNACK
	case AuthenticationMethod:
		kind, mask = propertyText, 1<<CONNECT|1<<CONNACK|1<<15
	case AuthenticationData:
		kind, mask = propertyBinary, 1<<CONNECT|1<<CONNACK|1<<15
	case RequestProblemInformation, RequestResponseInformation:
		kind, mask = propertyByte, 1<<CONNECT
	case WillDelayInterval:
		kind, mask = propertyUint32, 1<<willProperties
	case ServerReference:
		kind, mask = propertyText, 1<<CONNACK|1<<DISCONNECT
	case ReasonString:
		kind, mask = propertyText, 1<<CONNACK|1<<PUBACK|1<<5|1<<6|1<<7|1<<SUBACK|1<<UNSUBACK|1<<DISCONNECT|1<<15
	case ReceiveMaximum, TopicAliasMaximum:
		kind, mask = propertyUint16, 1<<CONNECT|1<<CONNACK
	case TopicAlias:
		kind, mask = propertyUint16, 1<<PUBLISH
	case MaximumQoS, RetainAvailable, WildcardSubscriptionAvailable, SubscriptionIdentifierAvailable, SharedSubscriptionAvailable:
		kind, mask = propertyByte, 1<<CONNACK
	case MaximumPacketSize:
		kind, mask = propertyUint32, 1<<CONNECT|1<<CONNACK
	case UserProperty:
		kind, mask = propertyPair, 0xcfff // all property contexts except PINGREQ/PINGRESP
	}
	if context > 15 || mask&(1<<context) == 0 {
		return 0
	}
	return kind
}

type rawPropertySpan struct {
	id       PropertyID
	kind     propertyKind
	num      uint32
	textRaw  []byte
	valueRaw []byte
	dataRaw  []byte
}

func decodeProperties(r *reader, context Type, limits Limits) []Property {
	_, props, _ := decodePropertiesWithTopic(r, context, limits, nil)
	return props
}

func decodePropertiesWithTopic(r *reader, context Type, limits Limits, topicRaw []byte) (string, []Property, bool) {
	n := r.variable()
	if r.err != nil {
		return "", nil, false
	}
	if n > uint32(limits.propertyBytes()) {
		r.err = &Error{Reason: PacketTooLarge, Detail: "property byte limit exceeded"}
		return "", nil, false
	}
	data := r.take(int(n))
	if r.err != nil {
		return "", nil, false
	}
	if len(data) == 0 {
		if len(topicRaw) == 0 {
			return "", nil, false
		}
		return string(topicRaw), nil, false
	}
	pr := reader{b: data}
	var stack [12]rawPropertySpan
	spans := stack[:0]
	var seen uint64
	maxProps := limits.properties()
	totalTextBytes := len(topicRaw)
	hasAlias := false
	for len(pr.b) > 0 && pr.err == nil {
		if len(spans) >= maxProps {
			pr.err = &Error{Reason: 0x97, Detail: "property count limit exceeded"}
			break
		}
		id := pr.variable()
		if pr.err != nil {
			break
		}
		if id > 0x2a {
			pr.err = malformed("unknown property")
			break
		}
		span := rawPropertySpan{id: PropertyID(id)}
		kind := propertyShape(span.id, context)
		if kind == 0 {
			pr.err = malformed("property not allowed on packet")
			break
		}
		span.kind = kind
		if seen&(1<<id) != 0 && span.id != UserProperty && !(span.id == SubscriptionIdentifier && context == PUBLISH) {
			pr.err = &Error{Reason: ProtocolError, Detail: "duplicate singleton property"}
			break
		}
		seen |= 1 << id
		if span.id == TopicAlias {
			hasAlias = true
		}
		switch kind {
		case propertyByte:
			span.num = uint32(pr.byte())
		case propertyUint16:
			span.num = uint32(pr.uint16())
		case propertyUint32:
			span.num = pr.uint32()
		case propertyVBI:
			span.num = pr.variable()
		case propertyText:
			span.textRaw = pr.textBytes()
			totalTextBytes += len(span.textRaw)
		case propertyBinary:
			span.dataRaw = pr.binaryRaw()
		case propertyPair:
			span.textRaw = pr.textBytes()
			span.valueRaw = pr.textBytes()
			totalTextBytes += len(span.textRaw) + len(span.valueRaw)
		}
		if pr.err == nil {
			pr.err = validateRawProperty(span)
		}
		spans = append(spans, span)
	}
	if pr.err != nil {
		r.err = pr.err
		return "", nil, false
	}

	var arena string
	if totalTextBytes > 0 {
		var sb strings.Builder
		sb.Grow(totalTextBytes)
		if len(topicRaw) > 0 {
			sb.Write(topicRaw)
		}
		for i := range spans {
			if len(spans[i].textRaw) > 0 {
				sb.Write(spans[i].textRaw)
			}
			if len(spans[i].valueRaw) > 0 {
				sb.Write(spans[i].valueRaw)
			}
		}
		arena = sb.String()
	}

	pos := 0
	var topic string
	if len(topicRaw) > 0 {
		topic = arena[:len(topicRaw)]
		pos = len(topicRaw)
	}
	result := make([]Property, len(spans))
	for i := range spans {
		s := spans[i]
		p := Property{ID: s.id, Number: s.num}
		if len(s.textRaw) > 0 {
			p.Text = arena[pos : pos+len(s.textRaw)]
			pos += len(s.textRaw)
		}
		if len(s.valueRaw) > 0 {
			p.Value = arena[pos : pos+len(s.valueRaw)]
			pos += len(s.valueRaw)
		}
		if len(s.dataRaw) > 0 {
			p.Data = append([]byte(nil), s.dataRaw...)
		}
		result[i] = p
	}
	return topic, result, hasAlias
}

func validateRawProperty(span rawPropertySpan) error {
	if span.kind == propertyByte && span.num > 1 {
		return &Error{Reason: ProtocolError, Detail: "invalid boolean property"}
	}
	switch span.id {
	case ReceiveMaximum, MaximumPacketSize, SubscriptionIdentifier, TopicAlias:
		if span.num == 0 {
			return &Error{Reason: ProtocolError, Detail: "zero property value"}
		}
	case ResponseTopic:
		if !validTopicNameBytes(span.textRaw) {
			return &Error{Reason: ProtocolError, Detail: "invalid response topic"}
		}
	}
	return nil
}

func validTopicNameBytes(b []byte) bool {
	return len(b) > 0 && bytes.IndexByte(b, '+') < 0 && bytes.IndexByte(b, '#') < 0
}

func validateProperty(p Property, kind propertyKind) error {
	if kind == propertyByte && p.Number > 1 {
		return &Error{Reason: ProtocolError, Detail: "invalid boolean property"}
	}
	switch p.ID {
	case ReceiveMaximum, MaximumPacketSize, SubscriptionIdentifier, TopicAlias:
		if p.Number == 0 {
			return &Error{Reason: ProtocolError, Detail: "zero property value"}
		}
	case ResponseTopic:
		if !validTopicName(p.Text) {
			return &Error{Reason: ProtocolError, Detail: "invalid response topic"}
		}
	}
	return nil
}

func validTopicName(s string) bool {
	return s != "" && strings.IndexByte(s, '+') < 0 && strings.IndexByte(s, '#') < 0
}

func validatePayload(payload []byte, properties []Property) error {
	for _, p := range properties {
		if p.ID == PayloadFormatIndicator && p.Number == 1 && !utf8.Valid(payload) {
			return &Error{Reason: 0x99, Detail: "payload is not valid UTF-8"}
		}
	}
	return nil
}
