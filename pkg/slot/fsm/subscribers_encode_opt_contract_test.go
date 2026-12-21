package fsm

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func refEncodeStringSet(values []string) []byte {
	if len(values) == 0 {
		return nil
	}
	sorted := append([]string(nil), values...)
	sort.Strings(sorted)
	n := 1
	for i := 1; i < len(sorted); i++ {
		if sorted[i] == sorted[n-1] {
			continue
		}
		sorted[n] = sorted[i]
		n++
	}
	return []byte(strings.Join(sorted[:n], "\x00"))
}

func refEncodeSubscribersCommand(cmdType uint8, channelID string, channelType int64, uids []string, ver ...uint64) []byte {
	var buf []byte
	buf = append(buf, commandVersion, cmdType)
	buf = appendStringTLVField(buf, tagSubscriberChannelID, channelID)
	buf = appendInt64TLVField(buf, tagSubscriberChannelType, channelType)
	if len(ver) > 0 && ver[0] > 0 {
		buf = appendUint64TLVField(buf, tagSubscriberMutationVersion, ver[0])
	}
	buf = appendBytesTLVField(buf, tagSubscriberUIDs, refEncodeStringSet(uids))
	return buf
}

// TestSubscribersEncodeStringSetOptContract defines failure modes for direct
// single-buffer encodeStringSet and encodeSubscribersCommand before implementation:
//  1. Wire bytes are bit-for-bit identical for empty, single, sorted-unique,
//     unsorted, duplicate, and versioned inputs without mutating caller slices.
//  2. encodeStringSet allocates <= 1 object for sorted-unique inputs and <= 2
//     for unsorted inputs (eliminating intermediate strings.Join string alloc).
//  3. EncodeAddSubscribersCommand / EncodeRemoveSubscribersCommand allocate
//     <= 1 object for sorted-unique UIDs and <= 2 for unsorted UIDs (eliminating
//     intermediate string set + buffer growth).
func TestSubscribersEncodeStringSetOptContract(t *testing.T) {
	sorted64 := make([]string, 64)
	for i := range sorted64 {
		sorted64[i] = fmt.Sprintf("user-%04d-member", i)
	}
	unsorted64 := make([]string, 64)
	for i := range unsorted64 {
		unsorted64[i] = fmt.Sprintf("user-%04d-member", (63-i)/2) // unsorted + duplicates
	}
	unsortedCopy := append([]string(nil), unsorted64...)

	cases := []struct {
		name string
		uids []string
		ver  uint64
	}{
		{"empty", nil, 0},
		{"single", []string{"only-one"}, 0},
		{"single_ver", []string{"only-one"}, 9},
		{"sorted_64", sorted64, 0},
		{"sorted_64_ver", sorted64, 42},
		{"unsorted_dup_64", unsorted64, 17},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, refEncodeStringSet(tc.uids), encodeStringSet(tc.uids))
			if tc.ver > 0 {
				require.Equal(t, refEncodeSubscribersCommand(cmdTypeAddSubscribers, "grp-1", 2, tc.uids, tc.ver),
					EncodeAddSubscribersCommand("grp-1", 2, tc.uids, tc.ver))
				require.Equal(t, refEncodeSubscribersCommand(cmdTypeRemoveSubscribers, "grp-1", 2, tc.uids, tc.ver),
					EncodeRemoveSubscribersCommand("grp-1", 2, tc.uids, tc.ver))
			} else {
				require.Equal(t, refEncodeSubscribersCommand(cmdTypeAddSubscribers, "grp-1", 2, tc.uids),
					EncodeAddSubscribersCommand("grp-1", 2, tc.uids))
				require.Equal(t, refEncodeSubscribersCommand(cmdTypeRemoveSubscribers, "grp-1", 2, tc.uids),
					EncodeRemoveSubscribersCommand("grp-1", 2, tc.uids))
			}
		})
	}
	require.Equal(t, unsortedCopy, unsorted64, "encoding must never mutate caller uids slice")

	if !raceEnabled {
		setSortedAllocs := testing.AllocsPerRun(100, func() {
			b := encodeStringSet(sorted64)
			if len(b) == 0 {
				t.Fatal("empty")
			}
		})
		require.LessOrEqual(t, setSortedAllocs, 1.0, "encodeStringSet(sorted64) allocs=%.1f, want <= 1", setSortedAllocs)

		setUnsortedAllocs := testing.AllocsPerRun(100, func() {
			b := encodeStringSet(unsorted64)
			if len(b) == 0 {
				t.Fatal("empty")
			}
		})
		require.LessOrEqual(t, setUnsortedAllocs, 2.0, "encodeStringSet(unsorted64) allocs=%.1f, want <= 2", setUnsortedAllocs)

		cmdSortedAllocs := testing.AllocsPerRun(100, func() {
			b := EncodeAddSubscribersCommand("grp-bench-64", 2, sorted64, 7)
			if len(b) == 0 {
				t.Fatal("empty")
			}
		})
		require.LessOrEqual(t, cmdSortedAllocs, 1.0, "EncodeAddSubscribersCommand(sorted64) allocs=%.1f, want <= 1", cmdSortedAllocs)

		cmdUnsortedAllocs := testing.AllocsPerRun(100, func() {
			b := EncodeAddSubscribersCommand("grp-bench-64", 2, unsorted64, 7)
			if len(b) == 0 {
				t.Fatal("empty")
			}
		})
		require.LessOrEqual(t, cmdUnsortedAllocs, 2.0, "EncodeAddSubscribersCommand(unsorted64) allocs=%.1f, want <= 2", cmdUnsortedAllocs)
	}
}
