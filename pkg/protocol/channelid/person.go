package channelid

import (
	"errors"
	"hash/crc32"
	"strings"
	"sync/atomic"
)

// ErrInvalidPersonChannel reports malformed person channel input.
var ErrInvalidPersonChannel = errors.New("runtime/channelid: invalid person channel")

const (
	personChannelCacheSize      = 16384
	personChannelCacheMaxUIDLen = 128
)

type personChannelCacheEntry struct {
	left    string
	right   string
	encoded string
}

type personChannelCacheSet struct {
	ways   [2]atomic.Pointer[personChannelCacheEntry]
	victim atomic.Uint32
}

// personChannelCache is a fixed-size, lock-free 2-way set-associative cache
// that avoids repeated "left@right" allocations and birthday-collision
// thrashing for hot person channels.
var personChannelCache [personChannelCacheSize]personChannelCacheSet

func crc32String(s string) uint32 {
	tbl := crc32.IEEETable
	crc := ^uint32(0)
	for i := 0; i < len(s); i++ {
		crc = tbl[byte(crc)^s[i]] ^ (crc >> 8)
	}
	return ^crc
}

func isCanonicalPersonPair(leftUID, rightUID string) bool {
	leftHash := crc32String(leftUID)
	rightHash := crc32String(rightUID)
	return leftHash > rightHash || (leftHash == rightHash && leftUID > rightUID)
}

func encodeOrderedPersonChannel(first, second string, firstHash, secondHash uint32) string {
	if len(first) <= personChannelCacheMaxUIDLen && len(second) <= personChannelCacheMaxUIDLen {
		idx := (firstHash*2654435761 ^ secondHash) & (personChannelCacheSize - 1)
		set := &personChannelCache[idx]
		e0 := set.ways[0].Load()
		if e0 != nil && e0.left == first && e0.right == second {
			return e0.encoded
		}
		e1 := set.ways[1].Load()
		if e1 != nil && e1.left == first && e1.right == second {
			return e1.encoded
		}
		encoded := first + "@" + second
		entry := &personChannelCacheEntry{
			left:    encoded[:len(first)],
			right:   encoded[len(first)+1:],
			encoded: encoded,
		}
		if e0 == nil {
			set.ways[0].Store(entry)
		} else if e1 == nil {
			set.ways[1].Store(entry)
		} else {
			set.ways[set.victim.Add(1)&1].Store(entry)
		}
		return encoded
	}
	return first + "@" + second
}

// EncodePersonChannel returns the deterministic channel ID for two person UIDs.
func EncodePersonChannel(leftUID, rightUID string) string {
	leftHash := crc32String(leftUID)
	rightHash := crc32String(rightUID)
	if leftHash > rightHash || (leftHash == rightHash && leftUID > rightUID) {
		return encodeOrderedPersonChannel(leftUID, rightUID, leftHash, rightHash)
	}
	return encodeOrderedPersonChannel(rightUID, leftUID, rightHash, leftHash)
}

// DecodePersonChannel splits a person channel ID into its two UID parts.
func DecodePersonChannel(channelID string) (string, string, error) {
	left, right, pair := strings.Cut(channelID, "@")
	if !pair || left == "" || right == "" || strings.Contains(right, "@") {
		return "", "", ErrInvalidPersonChannel
	}
	return left, right, nil
}

// NormalizePersonChannel returns the canonical person channel ID for sender input.
func NormalizePersonChannel(senderUID, channelID string) (string, error) {
	if senderUID == "" || channelID == "" {
		return "", ErrInvalidPersonChannel
	}
	if !strings.Contains(channelID, "@") {
		return EncodePersonChannel(senderUID, channelID), nil
	}
	left, right, err := DecodePersonChannel(channelID)
	if err != nil {
		return "", err
	}
	if left != senderUID && right != senderUID {
		return "", ErrInvalidPersonChannel
	}
	leftHash := crc32String(left)
	rightHash := crc32String(right)
	if leftHash > rightHash || (leftHash == rightHash && left > right) {
		return channelID, nil
	}
	return encodeOrderedPersonChannel(right, left, rightHash, leftHash), nil
}

// PersonChannelPeer resolves the other UID without constructing a Channel ID.
// A peer alone identifies a Person Channel only within one sender's scope.
func PersonChannelPeer(senderUID, channelID string) (string, error) {
	if senderUID == "" || channelID == "" {
		return "", ErrInvalidPersonChannel
	}
	if !strings.Contains(channelID, "@") {
		return channelID, nil
	}
	left, right, err := DecodePersonChannel(channelID)
	if err != nil {
		return "", err
	}
	if left == senderUID {
		return right, nil
	}
	if right == senderUID {
		return left, nil
	}
	return "", ErrInvalidPersonChannel
}
