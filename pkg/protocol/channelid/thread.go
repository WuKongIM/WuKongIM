package channelid

import (
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// ThreadChannelPrefix identifies version-1 derived thread channel IDs.
	ThreadChannelPrefix = "t1/"
	// MaxThreadChannelIDBytes bounds encoded derived thread channel IDs.
	MaxThreadChannelIDBytes = 1024

	threadParentTypePerson     uint8 = 1
	threadParentTypeGroup      uint8 = 2
	threadParentTypeAgentGroup uint8 = 12
	internalMemberPrefix             = "__wk_internal_memberlist__/"
)

// ErrInvalidThreadChannel reports a malformed or disallowed thread channel ID.
var ErrInvalidThreadChannel = errors.New("runtime/channelid: invalid thread channel")

// ThreadChannel describes a derived thread channel bound to its parent channel
// and root message identity.
type ThreadChannel struct {
	// ParentChannelID is the raw parent channel identifier (canonical a@b or peer UID for DM).
	ParentChannelID string
	// ParentChannelType identifies the parent channel domain (1=Person, 2=Group, or 12=AgentGroup).
	ParentChannelType uint8
	// RootMessageID is the persistent parent message ID anchoring this thread.
	RootMessageID uint64
}

// ParseStrictPositiveUint64 parses a canonical non-zero decimal uint64 string
// with no leading zeroes, whitespace, or sign prefix.
func ParseStrictPositiveUint64(raw string) (uint64, bool) {
	if raw == "" || raw[0] < '1' || raw[0] > '9' {
		return 0, false
	}
	v, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || v == 0 || strconv.FormatUint(v, 10) != raw {
		return 0, false
	}
	return v, true
}

// IsThreadChannelID reports whether id has the derived thread channel prefix.
func IsThreadChannelID(id string) bool {
	return strings.HasPrefix(id, ThreadChannelPrefix)
}

// EncodeThreadChannel encodes a validated parent channel and root message ID into
// a bijective derived thread channel ID.
func EncodeThreadChannel(t ThreadChannel) (string, error) {
	if err := validateThreadChannel(t); err != nil {
		return "", err
	}
	encodedParent := base64.RawURLEncoding.EncodeToString([]byte(t.ParentChannelID))
	id := ThreadChannelPrefix +
		strconv.FormatUint(uint64(t.ParentChannelType), 10) + "/" +
		strconv.FormatUint(t.RootMessageID, 10) + "/" +
		encodedParent
	if len(id) > MaxThreadChannelIDBytes {
		return "", ErrInvalidThreadChannel
	}
	return id, nil
}

// DecodeThreadChannel parses and strictly validates a derived thread channel ID.
func DecodeThreadChannel(channelID string) (ThreadChannel, error) {
	if len(channelID) == 0 || len(channelID) > MaxThreadChannelIDBytes || !strings.HasPrefix(channelID, ThreadChannelPrefix) {
		return ThreadChannel{}, ErrInvalidThreadChannel
	}
	rest := channelID[len(ThreadChannelPrefix):]
	parentTypeStr, rest, ok := strings.Cut(rest, "/")
	if !ok {
		return ThreadChannel{}, ErrInvalidThreadChannel
	}
	rootIDStr, encodedParent, ok := strings.Cut(rest, "/")
	if !ok || strings.Contains(encodedParent, "/") || encodedParent == "" {
		return ThreadChannel{}, ErrInvalidThreadChannel
	}
	var parentType uint8
	switch parentTypeStr {
	case "1":
		parentType = threadParentTypePerson
	case "2":
		parentType = threadParentTypeGroup
	case "12":
		parentType = threadParentTypeAgentGroup
	default:
		return ThreadChannel{}, ErrInvalidThreadChannel
	}
	rootID, ok := ParseStrictPositiveUint64(rootIDStr)
	if !ok {
		return ThreadChannel{}, ErrInvalidThreadChannel
	}
	rawParent, err := base64.RawURLEncoding.DecodeString(encodedParent)
	if err != nil {
		return ThreadChannel{}, ErrInvalidThreadChannel
	}
	if base64.RawURLEncoding.EncodeToString(rawParent) != encodedParent {
		return ThreadChannel{}, ErrInvalidThreadChannel
	}
	parentID := string(rawParent)
	parsed := ThreadChannel{
		ParentChannelID:   parentID,
		ParentChannelType: parentType,
		RootMessageID:     rootID,
	}
	if err := validateThreadChannel(parsed); err != nil {
		return ThreadChannel{}, err
	}
	return parsed, nil
}

// CanonicalizeThreadChannel validates a thread channel ID and canonicalizes
// sorted person-parent pairs without binding a caller UID. Group threads are
// returned as decoded.
func CanonicalizeThreadChannel(channelID string) (string, ThreadChannel, error) {
	parsed, err := DecodeThreadChannel(channelID)
	if err != nil {
		return "", ThreadChannel{}, err
	}
	if parsed.ParentChannelType == threadParentTypePerson {
		left, right, decErr := DecodePersonChannel(parsed.ParentChannelID)
		if decErr != nil {
			return "", ThreadChannel{}, decErr
		}
		parsed.ParentChannelID = EncodePersonChannel(left, right)
		canonical, encErr := EncodeThreadChannel(parsed)
		if encErr != nil {
			return "", ThreadChannel{}, encErr
		}
		return canonical, parsed, nil
	}
	return channelID, parsed, nil
}

// NormalizeThreadChannelForUser validates a thread channel ID and normalizes
// person-parent channel IDs to the canonical sorted pair for uid.
func NormalizeThreadChannelForUser(uid, channelID string) (string, ThreadChannel, error) {
	parsed, err := DecodeThreadChannel(channelID)
	if err != nil {
		return "", ThreadChannel{}, err
	}
	if parsed.ParentChannelType == threadParentTypePerson {
		normalizedParent, err := NormalizePersonChannel(uid, parsed.ParentChannelID)
		if err != nil {
			return "", ThreadChannel{}, err
		}
		parsed.ParentChannelID = normalizedParent
		canonical, err := EncodeThreadChannel(parsed)
		if err != nil {
			return "", ThreadChannel{}, err
		}
		return canonical, parsed, nil
	}
	return channelID, parsed, nil
}

// ProjectThreadChannelForUser projects a canonical person-parent thread channel ID
// into uid's peer-facing view. Group threads and invalid inputs are returned unchanged.
func ProjectThreadChannelForUser(uid, channelID string) string {
	parsed, err := DecodeThreadChannel(channelID)
	if err != nil || parsed.ParentChannelType != threadParentTypePerson || uid == "" {
		return channelID
	}
	peer, err := PersonChannelPeer(uid, parsed.ParentChannelID)
	if err != nil {
		return channelID
	}
	parsed.ParentChannelID = peer
	projected, err := EncodeThreadChannel(parsed)
	if err != nil {
		return channelID
	}
	return projected
}

func validateThreadChannel(t ThreadChannel) error {
	if t.RootMessageID == 0 {
		return ErrInvalidThreadChannel
	}
	if t.ParentChannelType != threadParentTypePerson && t.ParentChannelType != threadParentTypeGroup && t.ParentChannelType != threadParentTypeAgentGroup {
		return ErrInvalidThreadChannel
	}
	if t.ParentChannelID == "" || !utf8.ValidString(t.ParentChannelID) || strings.ContainsRune(t.ParentChannelID, 0) {
		return ErrInvalidThreadChannel
	}
	if IsCommandChannel(t.ParentChannelID) || strings.HasPrefix(t.ParentChannelID, internalMemberPrefix) || IsThreadChannelID(t.ParentChannelID) {
		return ErrInvalidThreadChannel
	}
	return nil
}
