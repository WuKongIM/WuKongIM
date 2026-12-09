package channelid

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestThreadChannelCodecRoundTrip(t *testing.T) {
	cases := []ThreadChannel{
		{ParentChannelID: "group_123", ParentChannelType: 2, RootMessageID: 123456789012345},
		{ParentChannelID: "alice@bob", ParentChannelType: 1, RootMessageID: 1},
		{ParentChannelID: "org/team#general:dev@中文", ParentChannelType: 2, RootMessageID: ^uint64(0)},
		{ParentChannelID: "mission-42", ParentChannelType: 12, RootMessageID: 987654321},
	}
	for _, tc := range cases {
		encoded, err := EncodeThreadChannel(tc)
		require.NoError(t, err)
		require.True(t, IsThreadChannelID(encoded))

		decoded, err := DecodeThreadChannel(encoded)
		require.NoError(t, err)
		require.Equal(t, tc, decoded)
	}
}

func TestThreadChannelCodecRejectsInvalidInputs(t *testing.T) {
	validB64 := base64.RawURLEncoding.EncodeToString([]byte("group_1"))
	invalidIDs := []string{
		"",
		"group_1",
		"t1/2/123",
		"t1/2/123/" + validB64 + "/extra",
		"t2/2/123/" + validB64,
		"t1/13/123/" + validB64, // nested thread forbidden
		"t1/3/123/" + validB64,  // unsupported parent type
		"t1/02/123/" + validB64, // non-canonical parent type
		"t1/2/0/" + validB64,    // zero root message id
		"t1/2/0123/" + validB64, // leading zero root message id
		"t1/2/+123/" + validB64,
		"t1/2/18446744073709551616/" + validB64, // uint64 overflow
		"t1/2/123/",
		"t1/2/123/not+valid+b64=",
		"t1/2/123/" + base64.StdEncoding.EncodeToString([]byte("group_1")),
		"t1/2/123/" + base64.RawURLEncoding.EncodeToString([]byte("g1____cmd")),
		"t1/2/123/" + base64.RawURLEncoding.EncodeToString([]byte("__wk_internal_memberlist__/allow/2/ZzE")),
		"t1/2/123/" + base64.RawURLEncoding.EncodeToString([]byte("bad\x00id")),
		"t1/2/123/" + base64.RawURLEncoding.EncodeToString([]byte{0xff, 0xfe}),
	}
	for _, id := range invalidIDs {
		_, err := DecodeThreadChannel(id)
		require.ErrorIs(t, err, ErrInvalidThreadChannel, "id=%q", id)
	}

	_, err := EncodeThreadChannel(ThreadChannel{ParentChannelID: "g1", ParentChannelType: 13, RootMessageID: 1})
	require.ErrorIs(t, err, ErrInvalidThreadChannel)

	_, err = EncodeThreadChannel(ThreadChannel{ParentChannelID: "g1", ParentChannelType: 2, RootMessageID: 0})
	require.ErrorIs(t, err, ErrInvalidThreadChannel)

	_, err = EncodeThreadChannel(ThreadChannel{ParentChannelID: strings.Repeat("a", 800), ParentChannelType: 2, RootMessageID: 1})
	require.ErrorIs(t, err, ErrInvalidThreadChannel)
}

func TestThreadChannelNormalizeAndProjectForUser(t *testing.T) {
	canonicalPerson := EncodePersonChannel("alice", "bob")
	canonicalThread, err := EncodeThreadChannel(ThreadChannel{
		ParentChannelID:   canonicalPerson,
		ParentChannelType: 1,
		RootMessageID:     9001,
	})
	require.NoError(t, err)

	// Alice sending to peer Bob view normalizes to canonical thread ID.
	alicePeerView, err := EncodeThreadChannel(ThreadChannel{
		ParentChannelID:   "bob",
		ParentChannelType: 1,
		RootMessageID:     9001,
	})
	require.NoError(t, err)
	gotCanonical, parsed, err := NormalizeThreadChannelForUser("alice", alicePeerView)
	require.NoError(t, err)
	require.Equal(t, canonicalThread, gotCanonical)
	require.Equal(t, canonicalPerson, parsed.ParentChannelID)
	require.Equal(t, uint8(1), parsed.ParentChannelType)
	require.Equal(t, uint64(9001), parsed.RootMessageID)

	// Self-chat is valid for Alice.
	selfView, err := EncodeThreadChannel(ThreadChannel{
		ParentChannelID:   "alice",
		ParentChannelType: 1,
		RootMessageID:     9002,
	})
	require.NoError(t, err)
	gotSelf, _, err := NormalizeThreadChannelForUser("alice", selfView)
	require.NoError(t, err)
	expectedSelf, err := EncodeThreadChannel(ThreadChannel{
		ParentChannelID:   "alice@alice",
		ParentChannelType: 1,
		RootMessageID:     9002,
	})
	require.NoError(t, err)
	require.Equal(t, expectedSelf, gotSelf)

	// Non-participant Charlie cannot send/sync using Alice+Bob's canonical person channel.
	_, _, err = NormalizeThreadChannelForUser("charlie", canonicalThread)
	require.Error(t, err)

	// Empty UID is rejected for person threads.
	_, _, err = NormalizeThreadChannelForUser("", canonicalThread)
	require.Error(t, err)

	// Projection returns peer view for each participant and canonical for group.
	require.Equal(t, alicePeerView, ProjectThreadChannelForUser("alice", canonicalThread))
	bobPeerView, err := EncodeThreadChannel(ThreadChannel{
		ParentChannelID:   "alice",
		ParentChannelType: 1,
		RootMessageID:     9001,
	})
	require.NoError(t, err)
	require.Equal(t, bobPeerView, ProjectThreadChannelForUser("bob", canonicalThread))

	groupThread, err := EncodeThreadChannel(ThreadChannel{
		ParentChannelID:   "group_1",
		ParentChannelType: 2,
		RootMessageID:     9001,
	})
	require.NoError(t, err)
	normGroup, _, err := NormalizeThreadChannelForUser("alice", groupThread)
	require.NoError(t, err)
	require.Equal(t, groupThread, normGroup)
	require.Equal(t, groupThread, ProjectThreadChannelForUser("alice", groupThread))
}

func TestParseStrictPositiveUint64AndCanonicalizeThreadChannel(t *testing.T) {
	v, ok := ParseStrictPositiveUint64("42")
	require.True(t, ok)
	require.Equal(t, uint64(42), v)
	for _, bad := range []string{"", "0", "01", "+42", " 42", "42 ", "18446744073709551616"} {
		_, ok := ParseStrictPositiveUint64(bad)
		require.False(t, ok, "input=%q", bad)
	}

	canonical := EncodePersonChannel("alice", "bob")
	nonCanonical := "alice@bob"
	if canonical == nonCanonical {
		nonCanonical = "bob@alice"
	}
	unsortedDM, err := EncodeThreadChannel(ThreadChannel{
		ParentChannelID:   nonCanonical,
		ParentChannelType: 1,
		RootMessageID:     77,
	})
	require.NoError(t, err)
	wantDM, err := EncodeThreadChannel(ThreadChannel{
		ParentChannelID:   canonical,
		ParentChannelType: 1,
		RootMessageID:     77,
	})
	require.NoError(t, err)
	gotDM, parsedDM, err := CanonicalizeThreadChannel(unsortedDM)
	require.NoError(t, err)
	require.Equal(t, wantDM, gotDM)
	require.Equal(t, canonical, parsedDM.ParentChannelID)

	groupThread, err := EncodeThreadChannel(ThreadChannel{
		ParentChannelID:   "room-9",
		ParentChannelType: 2,
		RootMessageID:     88,
	})
	require.NoError(t, err)
	gotGroup, parsedGroup, err := CanonicalizeThreadChannel(groupThread)
	require.NoError(t, err)
	require.Equal(t, groupThread, gotGroup)
	require.Equal(t, "room-9", parsedGroup.ParentChannelID)

	_, _, err = CanonicalizeThreadChannel("bad")
	require.ErrorIs(t, err, ErrInvalidThreadChannel)
}
