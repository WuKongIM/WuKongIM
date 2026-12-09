package channelid

import (
	"errors"
	"hash/crc32"
	"strings"
)

// ErrInvalidPersonChannel reports malformed person channel input.
var ErrInvalidPersonChannel = errors.New("runtime/channelid: invalid person channel")

func crc32String(s string) uint32 {
	var buf [64]byte
	if len(s) <= len(buf) {
		n := copy(buf[:], s)
		return crc32.ChecksumIEEE(buf[:n])
	}
	return crc32.ChecksumIEEE([]byte(s))
}

func isCanonicalPersonPair(leftUID, rightUID string) bool {
	leftHash := crc32String(leftUID)
	rightHash := crc32String(rightUID)
	return leftHash > rightHash || (leftHash == rightHash && leftUID > rightUID)
}

// EncodePersonChannel returns the deterministic channel ID for two person UIDs.
func EncodePersonChannel(leftUID, rightUID string) string {
	if isCanonicalPersonPair(leftUID, rightUID) {
		return leftUID + "@" + rightUID
	}
	return rightUID + "@" + leftUID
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
	if isCanonicalPersonPair(left, right) {
		return channelID, nil
	}
	return right + "@" + left, nil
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
