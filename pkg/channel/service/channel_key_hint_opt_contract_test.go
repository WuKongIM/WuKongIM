package service

import (
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/stretchr/testify/require"
)

// TestChannelKeyForAppendHintOptContract verifies failure modes for reusing a
// canonical AppendBatchRequest.ChannelKey hint instead of allocating via
// ChannelKeyForID on every append:
//  1. Matching canonical "<type>:<id>" hint returns exact ChannelKey with 0 allocs.
//  2. Empty, custom diagnostics keys ("channel/key-1"), wrong type prefix,
//     truncated/extended strings, and type >= 32 ALWAYS derive canonical ChannelKeyForID.
func TestChannelKeyForAppendHintOptContract(t *testing.T) {
	cases := []struct {
		name string
		id   ch.ChannelID
		hint string
	}{
		{name: "matching_person", id: ch.ChannelID{ID: "u1@u2", Type: 1}, hint: "1:u1@u2"},
		{name: "matching_group", id: ch.ChannelID{ID: "group-42", Type: 2}, hint: "2:group-42"},
		{name: "matching_thread", id: ch.ChannelID{ID: "t1/12/g1/m1", Type: 13}, hint: "13:t1/12/g1/m1"},
		{name: "empty_hint", id: ch.ChannelID{ID: "group-42", Type: 2}, hint: ""},
		{name: "custom_diagnostics_hint", id: ch.ChannelID{ID: "group-42", Type: 2}, hint: "channel/key-1"},
		{name: "wrong_type_hint", id: ch.ChannelID{ID: "group-42", Type: 2}, hint: "1:group-42"},
		{name: "wrong_id_hint", id: ch.ChannelID{ID: "group-42", Type: 2}, hint: "2:group-43"},
		{name: "prefix_only_hint", id: ch.ChannelID{ID: "group-42", Type: 2}, hint: "2:"},
		{name: "extra_suffix_hint", id: ch.ChannelID{ID: "group-42", Type: 2}, hint: "2:group-42x"},
		{name: "high_type_matching", id: ch.ChannelID{ID: "custom", Type: 99}, hint: "99:custom"},
		{name: "high_type_mismatch", id: ch.ChannelID{ID: "custom", Type: 99}, hint: "100:custom"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := ch.ChannelKeyForID(tc.id)
			got := channelKeyForAppend(tc.id, tc.hint)
			require.Equal(t, want, got)
		})
	}

	id := ch.ChannelID{ID: "group-bench-hot-channel", Type: 2}
	hint := "2:group-bench-hot-channel"
	allocs := testing.AllocsPerRun(1000, func() {
		if got := channelKeyForAppend(id, hint); len(got) == 0 {
			t.Fatal("empty key")
		}
	})
	require.Equal(t, 0.0, allocs, "canonical hint must avoid string allocation")
}
