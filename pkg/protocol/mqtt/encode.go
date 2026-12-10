package mqtt

import (
	"encoding/binary"
	"strings"
	"unicode/utf8"
)

// Encode produces one owned server packet, subject to negotiated packet limits.
// It refuses invalid values instead of truncating fields or serializing a packet
// whose declared lengths differ from its content. It does not write the socket.
func Encode(packet Packet, limits Limits) ([]byte, error) {
	return EncodeInto(nil, packet, limits)
}

// EncodeInto appends one validated server packet onto dst, growing dst at most
// once to the exact encoded size. It preserves any existing bytes in dst and
// performs zero heap allocations when dst has sufficient spare capacity.
func EncodeInto(dst []byte, packet Packet, limits Limits) ([]byte, error) {
	maxPacket := limits.packetBytes()
	var (
		typ     Type
		flags   byte
		propLen int
		bodyLen int
		err     error
	)

	switch p := packet.(type) {
	case *Connack:
		if p == nil {
			return nil, malformed("nil packet")
		}
		typ = CONNACK
		if !validReason(typ, p.Reason) || (p.SessionPresent && p.Reason != 0) {
			return nil, malformed("invalid CONNACK")
		}
		propLen, err = measureProperties(p.Properties, typ, limits, maxPacket)
		if err != nil {
			return nil, err
		}
		bodyLen = 2 + variableIntLen(uint32(propLen)) + propLen
	case *Publish:
		if p == nil {
			return nil, malformed("nil packet")
		}
		typ = PUBLISH
		if !validTopicName(p.Topic) || p.QoS > 2 || (p.QoS == 0 && (p.Dup || p.PacketID != 0)) {
			return nil, malformed("invalid outbound PUBLISH")
		}
		if len(p.Topic) > 65535 || !validTextString(p.Topic) {
			return nil, malformed("invalid outbound UTF-8 string")
		}
		if p.QoS > 0 && p.PacketID == 0 {
			return nil, malformed("zero packet identifier")
		}
		flags = p.QoS << 1
		if p.Dup {
			flags |= 8
		}
		if p.Retain {
			flags |= 1
		}
		propLen, err = measureProperties(p.Properties, typ, limits, maxPacket)
		if err != nil {
			return nil, err
		}
		if err := validatePayload(p.Payload, p.Properties); err != nil {
			return nil, err
		}
		bodyLen = 2 + len(p.Topic) + variableIntLen(uint32(propLen)) + propLen
		if p.QoS > 0 {
			bodyLen += 2
		}
		if len(p.Payload) > maxPacket-bodyLen {
			return nil, &Error{Reason: PacketTooLarge, Detail: "outbound byte limit exceeded"}
		}
		bodyLen += len(p.Payload)
	case *Puback:
		typ = PUBACK
		propLen, bodyLen, err = measurePuback(p, limits, maxPacket)
		if err != nil {
			return nil, err
		}
	case *Suback:
		if p == nil {
			return nil, malformed("nil packet")
		}
		typ = SUBACK
		propLen, bodyLen, err = measureAck(p.PacketID, p.Properties, p.Reasons, typ, limits, maxPacket)
		if err != nil {
			return nil, err
		}
	case *Unsuback:
		if p == nil {
			return nil, malformed("nil packet")
		}
		typ = UNSUBACK
		propLen, bodyLen, err = measureAck(p.PacketID, p.Properties, p.Reasons, typ, limits, maxPacket)
		if err != nil {
			return nil, err
		}
	case *Pingresp:
		if p == nil {
			return nil, malformed("nil packet")
		}
		typ = PINGRESP
	case *Disconnect:
		if p == nil {
			return nil, malformed("nil packet")
		}
		typ = DISCONNECT
		if !validReason(typ, p.Reason) {
			return nil, malformed("invalid DISCONNECT reason")
		}
		// Include even the normal reason for clients whose decoders reject the
		// legal zero-length DISCONNECT form (including Paho v0.23.0).
		bodyLen = 1
		if len(p.Properties) > 0 {
			propLen, err = measureProperties(p.Properties, typ, limits, maxPacket)
			if err != nil {
				return nil, err
			}
			bodyLen += variableIntLen(uint32(propLen)) + propLen
		}
	default:
		return nil, malformed("unsupported outbound packet")
	}

	if bodyLen > 268435455 {
		return nil, malformed("variable integer overflow")
	}
	headerLen := 1 + variableIntLen(uint32(bodyLen))
	if bodyLen > maxPacket || headerLen > maxPacket-bodyLen {
		return nil, &Error{Reason: PacketTooLarge, Detail: "outbound packet limit exceeded"}
	}
	totalLen := headerLen + bodyLen
	if cap(dst)-len(dst) < totalLen {
		grown := make([]byte, len(dst), len(dst)+totalLen)
		copy(grown, dst)
		dst = grown
	}

	dst = append(dst, byte(typ)<<4|flags)
	dst = appendVariableInt(dst, uint32(bodyLen))

	switch p := packet.(type) {
	case *Connack:
		if p.SessionPresent {
			dst = append(dst, 1)
		} else {
			dst = append(dst, 0)
		}
		dst = append(dst, p.Reason)
		dst = appendProperties(dst, p.Properties, typ, propLen)
	case *Publish:
		dst = appendText(dst, p.Topic)
		if p.QoS > 0 {
			dst = binary.BigEndian.AppendUint16(dst, p.PacketID)
		}
		dst = appendProperties(dst, p.Properties, typ, propLen)
		dst = append(dst, p.Payload...)
	case *Puback:
		dst = binary.BigEndian.AppendUint16(dst, p.PacketID)
		if p.Reason != 0 || len(p.Properties) > 0 {
			dst = append(dst, p.Reason)
		}
		if len(p.Properties) > 0 {
			dst = appendProperties(dst, p.Properties, typ, propLen)
		}
	case *Suback:
		dst = binary.BigEndian.AppendUint16(dst, p.PacketID)
		dst = appendProperties(dst, p.Properties, typ, propLen)
		dst = append(dst, p.Reasons...)
	case *Unsuback:
		dst = binary.BigEndian.AppendUint16(dst, p.PacketID)
		dst = appendProperties(dst, p.Properties, typ, propLen)
		dst = append(dst, p.Reasons...)
	case *Pingresp:
		// Empty body.
	case *Disconnect:
		dst = append(dst, p.Reason)
		if len(p.Properties) > 0 {
			dst = appendProperties(dst, p.Properties, typ, propLen)
		}
	}
	return dst, nil
}

// ValidatePuback validates a PUBACK packet against limits without encoding or
// allocating wire bytes. Its acceptance criteria match Encode identically.
func ValidatePuback(p *Puback, limits Limits) error {
	maxPacket := limits.packetBytes()
	_, bodyLen, err := measurePuback(p, limits, maxPacket)
	if err != nil {
		return err
	}
	if bodyLen > 268435455 {
		return malformed("variable integer overflow")
	}
	headerLen := 1 + variableIntLen(uint32(bodyLen))
	if bodyLen > maxPacket || headerLen > maxPacket-bodyLen {
		return &Error{Reason: PacketTooLarge, Detail: "outbound packet limit exceeded"}
	}
	return nil
}

func measurePuback(p *Puback, limits Limits, maxPacket int) (propLen int, bodyLen int, err error) {
	if p == nil {
		return 0, 0, malformed("nil packet")
	}
	if p.PacketID == 0 {
		return 0, 0, malformed("zero packet identifier")
	}
	if !validReason(PUBACK, p.Reason) {
		return 0, 0, malformed("invalid PUBACK reason")
	}
	bodyLen = 2
	if p.Reason != 0 || len(p.Properties) > 0 {
		bodyLen = 3
	}
	if len(p.Properties) > 0 {
		propLen, err = measureProperties(p.Properties, PUBACK, limits, maxPacket)
		if err != nil {
			return 0, 0, err
		}
		bodyLen += variableIntLen(uint32(propLen)) + propLen
	}
	return propLen, bodyLen, nil
}

func measureAck(id uint16, properties []Property, reasons []byte, typ Type, limits Limits, maxPacket int) (int, int, error) {
	if len(reasons) == 0 || len(reasons) > limits.subscriptions() {
		return 0, 0, malformed("invalid ACK reason count")
	}
	for _, reason := range reasons {
		if !validReason(typ, reason) {
			return 0, 0, malformed("invalid ACK reason")
		}
	}
	if id == 0 {
		return 0, 0, malformed("zero packet identifier")
	}
	propLen, err := measureProperties(properties, typ, limits, maxPacket)
	if err != nil {
		return 0, 0, err
	}
	bodyLen := 2 + variableIntLen(uint32(propLen)) + propLen
	if len(reasons) > maxPacket-bodyLen {
		return 0, 0, &Error{Reason: PacketTooLarge, Detail: "outbound byte limit exceeded"}
	}
	return propLen, bodyLen + len(reasons), nil
}

func measureProperties(properties []Property, context Type, limits Limits, maxPacket int) (int, error) {
	if len(properties) == 0 {
		return 0, nil
	}
	if len(properties) > limits.properties() {
		return 0, &Error{Reason: 0x97, Detail: "property count limit exceeded"}
	}
	maxPropBytes := min(limits.propertyBytes(), maxPacket)
	var seen uint64
	n := 0
	for _, p := range properties {
		kind := propertyShape(p.ID, context)
		if kind == 0 {
			return 0, malformed("property not allowed on packet")
		}
		if seen&(uint64(1)<<p.ID) != 0 && p.ID != UserProperty && !(p.ID == SubscriptionIdentifier && context == PUBLISH) {
			return 0, malformed("duplicate singleton property")
		}
		seen |= uint64(1) << p.ID
		if err := validateProperty(p, kind); err != nil {
			return 0, err
		}
		if (kind == propertyUint16 && p.Number > 65535) || (kind == propertyVBI && p.Number > 268435455) {
			return 0, malformed("integer property overflow")
		}
		var add int
		switch kind {
		case propertyByte:
			add = 2
		case propertyUint16:
			add = 3
		case propertyUint32:
			add = 5
		case propertyVBI:
			add = 1 + variableIntLen(p.Number)
		case propertyText:
			if len(p.Text) > 65535 || !validTextString(p.Text) {
				return 0, malformed("invalid outbound UTF-8 string")
			}
			add = 3 + len(p.Text)
		case propertyBinary:
			if len(p.Data) > 65535 {
				return 0, malformed("binary field overflow")
			}
			add = 3 + len(p.Data)
		case propertyPair:
			if len(p.Text) > 65535 || !validTextString(p.Text) || len(p.Value) > 65535 || !validTextString(p.Value) {
				return 0, malformed("invalid outbound UTF-8 string")
			}
			add = 5 + len(p.Text) + len(p.Value)
		}
		if add > maxPropBytes-n {
			return 0, &Error{Reason: PacketTooLarge, Detail: "outbound byte limit exceeded"}
		}
		n += add
	}
	if n > 268435455 {
		return 0, malformed("variable integer overflow")
	}
	return n, nil
}

func appendProperties(dst []byte, properties []Property, context Type, propLen int) []byte {
	dst = appendVariableInt(dst, uint32(propLen))
	for _, p := range properties {
		kind := propertyShape(p.ID, context)
		dst = append(dst, byte(p.ID))
		switch kind {
		case propertyByte:
			dst = append(dst, byte(p.Number))
		case propertyUint16:
			dst = binary.BigEndian.AppendUint16(dst, uint16(p.Number))
		case propertyUint32:
			dst = binary.BigEndian.AppendUint32(dst, p.Number)
		case propertyVBI:
			dst = appendVariableInt(dst, p.Number)
		case propertyText:
			dst = appendText(dst, p.Text)
		case propertyBinary:
			dst = binary.BigEndian.AppendUint16(dst, uint16(len(p.Data)))
			dst = append(dst, p.Data...)
		case propertyPair:
			dst = appendText(dst, p.Text)
			dst = appendText(dst, p.Value)
		}
	}
	return dst
}

func appendText(dst []byte, s string) []byte {
	dst = binary.BigEndian.AppendUint16(dst, uint16(len(s)))
	return append(dst, s...)
}

func variableIntLen(v uint32) int {
	if v < 128 {
		return 1
	}
	if v < 16384 {
		return 2
	}
	if v < 2097152 {
		return 3
	}
	return 4
}

func appendVariableInt(dst []byte, v uint32) []byte {
	if v < 128 {
		return append(dst, byte(v))
	}
	for {
		b := byte(v & 127)
		v >>= 7
		if v != 0 {
			b |= 128
		}
		dst = append(dst, b)
		if v == 0 {
			return dst
		}
	}
}

func validTextString(s string) bool {
	return utf8.ValidString(s) && strings.IndexByte(s, 0) < 0
}
