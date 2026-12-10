// Package channelmembers defines the dependency-light, legacy-compatible
// namespace used for internal allowlist, denylist, and temporary member rows.
// It must not import access, app, gateway, cluster, or storage packages.
package channelmembers

import (
	"encoding/base64"
	"strconv"
)

const (
	memberlistPrefix     = "__wk_internal_memberlist__/"
	base64RawURLAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
)

// ChannelKey identifies the logical channel whose member-list namespace is derived.
type ChannelKey struct {
	// ChannelID is the logical channel identifier.
	ChannelID string
	// ChannelType is the legacy WuKong channel type.
	ChannelType uint8
}

// AllowlistChannelID returns the stable legacy-compatible channel ID for allowlist members.
func AllowlistChannelID(key ChannelKey) string {
	return namespacedListChannelID("allow", key)
}

// DenylistChannelID returns the stable legacy-compatible channel ID for denylist members.
func DenylistChannelID(key ChannelKey) string {
	return namespacedListChannelID("deny", key)
}

// TempListChannelID returns the stable legacy-compatible channel ID for temporary members.
func TempListChannelID(channelID string) string {
	return namespacedListChannelID("temp", ChannelKey{ChannelID: channelID, ChannelType: 8})
}

func namespacedListChannelID(kind string, key ChannelKey) string {
	encodedLen := base64.RawURLEncoding.EncodedLen(len(key.ChannelID))
	// Worst-case size: prefix + kind + "/" + 3 digits (uint8 <= 255) + "/" + encodedLen.
	needed := len(memberlistPrefix) + len(kind) + 5 + encodedLen
	var stackBuf [128]byte
	var buf []byte
	if needed <= len(stackBuf) {
		buf = stackBuf[:0]
	} else {
		buf = make([]byte, 0, needed)
	}
	buf = append(buf, memberlistPrefix...)
	buf = append(buf, kind...)
	buf = append(buf, '/')
	buf = strconv.AppendUint(buf, uint64(key.ChannelType), 10)
	buf = append(buf, '/')
	base := len(buf)
	buf = buf[:base+encodedLen]
	encodeBase64RawURLString(buf[base:], key.ChannelID)
	return string(buf)
}

// encodeBase64RawURLString encodes src into dst using RFC 4648 URL-safe base64
// without padding and without allocating an intermediate []byte(src).
func encodeBase64RawURLString(dst []byte, src string) {
	di, si := 0, 0
	n := (len(src) / 3) * 3
	for si < n {
		val := uint(src[si+0])<<16 | uint(src[si+1])<<8 | uint(src[si+2])
		dst[di+0] = base64RawURLAlphabet[val>>18&0x3F]
		dst[di+1] = base64RawURLAlphabet[val>>12&0x3F]
		dst[di+2] = base64RawURLAlphabet[val>>6&0x3F]
		dst[di+3] = base64RawURLAlphabet[val&0x3F]
		si += 3
		di += 4
	}
	remain := len(src) - si
	if remain == 0 {
		return
	}
	val := uint(src[si+0]) << 16
	if remain == 2 {
		val |= uint(src[si+1]) << 8
	}
	dst[di+0] = base64RawURLAlphabet[val>>18&0x3F]
	dst[di+1] = base64RawURLAlphabet[val>>12&0x3F]
	if remain == 2 {
		dst[di+2] = base64RawURLAlphabet[val>>6&0x3F]
	}
}
