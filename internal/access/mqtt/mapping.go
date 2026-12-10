// Package mqtt maps MQTT application conventions to entry-neutral IM identities.
// Authoritative credentials, membership and session policy remain in use cases.
package mqtt

import (
	"bytes"
	"encoding/base64"
	"strings"
	"unicode/utf8"

	"github.com/WuKongIM/WuKongIM/internal/contracts/protocolmeta"
	wire "github.com/WuKongIM/WuKongIM/pkg/protocol/mqtt"
)

const (
	maxIdentityBytes      = 1024
	maxEncodedIDBytes     = 1368 // ceil(1024 * 4 / 3) = 1366
	maxTokenBytes         = 16 << 10
	deviceFlagProperty    = "wk.device_flag"
	clientMessageProperty = "wk.client_msg_no"
	topicUsersPrefix      = "wk/v1/users/"
	topicGroupsPrefix     = "wk/v1/groups/"
	topicMessagesSuffix   = "/messages"
)

// Target is the client-visible IM destination; person Channel normalization
// still belongs to the existing message use case, using the authenticated UID.
type Target struct {
	ChannelID   string
	ChannelType uint8
}

const smallEncodedIDBytes = 128 // covers raw IDs up to 96 bytes without zeroing 3.7 KiB of stack

// ParseTopic accepts one canonical exact application topic. Decoded IDs may
// contain MQTT separators because base64url keeps them within one topic level.
func ParseTopic(topic string) (Target, error) {
	var target Target
	if len(topic) > 2*maxIdentityBytes || !strings.HasSuffix(topic, topicMessagesSuffix) {
		return target, invalidTopic()
	}
	rest := topic[:len(topic)-len(topicMessagesSuffix)]
	var enc string
	switch {
	case strings.HasPrefix(rest, topicUsersPrefix):
		target.ChannelType = uint8(protocolmeta.ChannelTypePerson)
		enc = rest[len(topicUsersPrefix):]
	case strings.HasPrefix(rest, topicGroupsPrefix):
		target.ChannelType = 2
		enc = rest[len(topicGroupsPrefix):]
	default:
		return Target{}, invalidTopic()
	}
	if len(enc) == 0 || len(enc) > maxEncodedIDBytes || strings.IndexByte(enc, '/') >= 0 {
		return Target{}, invalidTopic()
	}
	var id string
	var ok bool
	if len(enc) <= smallEncodedIDBytes {
		id, ok = decodeCanonicalIDSmall(enc)
	} else {
		id, ok = decodeCanonicalIDLarge(enc)
	}
	if !ok {
		return Target{}, invalidTopic()
	}
	target.ChannelID = id
	return target, nil
}

func decodeCanonicalIDSmall(enc string) (string, bool) {
	var encBuf [smallEncodedIDBytes]byte
	copy(encBuf[:len(enc)], enc)
	var decBuf [smallEncodedIDBytes]byte
	n, err := base64.RawURLEncoding.Strict().Decode(decBuf[:], encBuf[:len(enc)])
	if err != nil || n == 0 || !validIdentityBytes(decBuf[:n]) {
		return "", false
	}
	reencLen := base64.RawURLEncoding.EncodedLen(n)
	if reencLen != len(enc) {
		return "", false
	}
	var reencBuf [smallEncodedIDBytes]byte
	base64.RawURLEncoding.Encode(reencBuf[:reencLen], decBuf[:n])
	if string(reencBuf[:reencLen]) != enc {
		return "", false
	}
	return string(decBuf[:n]), true
}

func decodeCanonicalIDLarge(enc string) (string, bool) {
	var encBuf [maxEncodedIDBytes]byte
	copy(encBuf[:len(enc)], enc)
	var decBuf [maxIdentityBytes + 3]byte
	n, err := base64.RawURLEncoding.Strict().Decode(decBuf[:], encBuf[:len(enc)])
	if err != nil || n == 0 || n > maxIdentityBytes || !validIdentityBytes(decBuf[:n]) {
		return "", false
	}
	reencLen := base64.RawURLEncoding.EncodedLen(n)
	if reencLen != len(enc) {
		return "", false
	}
	var reencBuf [maxEncodedIDBytes]byte
	base64.RawURLEncoding.Encode(reencBuf[:reencLen], decBuf[:n])
	if string(reencBuf[:reencLen]) != enc {
		return "", false
	}
	return string(decBuf[:n]), true
}

// matchesTopic verifies that topic is the canonical MQTT application topic for
// (wantType, wantID) with zero heap allocations.
func matchesTopic(topic string, wantType uint8, wantID string) bool {
	if len(topic) > 2*maxIdentityBytes || !validIdentity(wantID) {
		return false
	}
	var prefix string
	switch wantType {
	case uint8(protocolmeta.ChannelTypePerson):
		prefix = topicUsersPrefix
	case 2:
		prefix = topicGroupsPrefix
	default:
		return false
	}
	if !strings.HasPrefix(topic, prefix) || !strings.HasSuffix(topic, topicMessagesSuffix) {
		return false
	}
	enc := topic[len(prefix) : len(topic)-len(topicMessagesSuffix)]
	encLen := base64.RawURLEncoding.EncodedLen(len(wantID))
	if len(enc) != encLen {
		return false
	}
	if encLen <= smallEncodedIDBytes {
		return matchesEncodedIDSmall(wantID, enc, encLen)
	}
	return matchesEncodedIDLarge(wantID, enc, encLen)
}

func matchesEncodedIDSmall(wantID, enc string, encLen int) bool {
	var srcBuf [smallEncodedIDBytes]byte
	copy(srcBuf[:len(wantID)], wantID)
	var encBuf [smallEncodedIDBytes]byte
	base64.RawURLEncoding.Encode(encBuf[:encLen], srcBuf[:len(wantID)])
	return string(encBuf[:encLen]) == enc
}

func matchesEncodedIDLarge(wantID, enc string, encLen int) bool {
	var srcBuf [maxIdentityBytes]byte
	copy(srcBuf[:len(wantID)], wantID)
	var encBuf [maxEncodedIDBytes]byte
	base64.RawURLEncoding.Encode(encBuf[:encLen], srcBuf[:len(wantID)])
	return string(encBuf[:encLen]) == enc
}

// FormatTopic is the inverse canonical encoding used for outbound publications.
func FormatTopic(target Target) (string, error) {
	if !validIdentity(target.ChannelID) {
		return "", invalidTopic()
	}
	var prefix string
	switch target.ChannelType {
	case 1:
		prefix = topicUsersPrefix
	case 2:
		prefix = topicGroupsPrefix
	default:
		return "", invalidTopic()
	}
	encLen := base64.RawURLEncoding.EncodedLen(len(target.ChannelID))
	if encLen <= smallEncodedIDBytes {
		return formatTopicSmall(prefix, target.ChannelID, encLen), nil
	}
	return formatTopicLarge(prefix, target.ChannelID, encLen), nil
}

func formatTopicSmall(prefix, channelID string, encLen int) string {
	var srcBuf [smallEncodedIDBytes]byte
	copy(srcBuf[:len(channelID)], channelID)
	var outBuf [len(topicGroupsPrefix) + smallEncodedIDBytes + len(topicMessagesSuffix)]byte
	pos := copy(outBuf[:], prefix)
	base64.RawURLEncoding.Encode(outBuf[pos:pos+encLen], srcBuf[:len(channelID)])
	pos += encLen
	pos += copy(outBuf[pos:], topicMessagesSuffix)
	return string(outBuf[:pos])
}

func formatTopicLarge(prefix, channelID string, encLen int) string {
	var srcBuf [maxIdentityBytes]byte
	copy(srcBuf[:len(channelID)], channelID)
	var outBuf [len(topicGroupsPrefix) + maxEncodedIDBytes + len(topicMessagesSuffix)]byte
	pos := copy(outBuf[:], prefix)
	base64.RawURLEncoding.Encode(outBuf[pos:pos+encLen], srcBuf[:len(channelID)])
	pos += encLen
	pos += copy(outBuf[pos:], topicMessagesSuffix)
	return string(outBuf[:pos])
}

// Identity is unverified CONNECT input. The token verifier must succeed before
// this identity can acquire a session or invoke any IM operation.
type Identity struct {
	UID        string
	ClientID   string
	DeviceFlag protocolmeta.DeviceFlag
	Token      string
}

// Credentials validates the application handshake without changing credential
// category or device level. MQTT ClientID ownership is acquired after verification.
func Credentials(c *wire.Connect) (Identity, error) {
	var identity Identity
	if c == nil || !validIdentity(c.ClientID) {
		return identity, &wire.Error{Reason: 0x85, Detail: "invalid client identifier"}
	}
	if !c.UsernameFlag || !validIdentity(c.Username) || !c.PasswordFlag || len(c.Password) == 0 || len(c.Password) > maxTokenBytes {
		return identity, &wire.Error{Reason: 0x86, Detail: "invalid credential fields"}
	}
	for _, p := range c.Properties {
		if p.ID == wire.AuthenticationMethod || p.ID == wire.AuthenticationData {
			return identity, &wire.Error{Reason: 0x8c, Detail: "enhanced authentication not supported"}
		}
	}
	flag, err := reservedProperty(c.Properties, deviceFlagProperty, 0x86)
	if err != nil {
		return identity, err
	}
	switch flag {
	case "0":
		identity.DeviceFlag = protocolmeta.DeviceFlagApp
	case "1":
		identity.DeviceFlag = protocolmeta.DeviceFlagWeb
	case "2":
		identity.DeviceFlag = protocolmeta.DeviceFlagPC
	default:
		return Identity{}, &wire.Error{Reason: 0x86, Detail: "invalid credential category"}
	}
	identity.UID, identity.ClientID, identity.Token = c.Username, c.ClientID, string(c.Password)
	return identity, nil
}

// ClientMessageNumber extracts a stable application retry key. It does not
// derive idempotency from a 16-bit Packet Identifier or the current connection.
func ClientMessageNumber(properties []wire.Property) (string, error) {
	return reservedProperty(properties, clientMessageProperty, 0x83)
}

func reservedProperty(properties []wire.Property, name string, invalidReason byte) (string, error) {
	var value string
	found := false
	for _, p := range properties {
		if p.ID != wire.UserProperty || !strings.HasPrefix(p.Text, "wk.") {
			continue
		}
		if p.Text != name {
			return "", &wire.Error{Reason: 0x87, Detail: "reserved application property"}
		}
		if found || !validIdentity(p.Value) {
			return "", &wire.Error{Reason: invalidReason, Detail: "invalid application property"}
		}
		value, found = p.Value, true
	}
	if !found {
		return "", &wire.Error{Reason: invalidReason, Detail: "required application property missing"}
	}
	return value, nil
}

func validIdentity(s string) bool {
	return len(s) <= maxIdentityBytes && strings.TrimSpace(s) != "" && utf8.ValidString(s) && strings.IndexByte(s, 0) < 0
}
func validIdentityBytes(b []byte) bool {
	return len(b) <= maxIdentityBytes && len(bytes.TrimSpace(b)) > 0 && utf8.Valid(b) && bytes.IndexByte(b, 0) < 0
}
func invalidTopic() error { return &wire.Error{Reason: 0x90, Detail: "invalid application topic"} }
