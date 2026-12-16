package message

import "testing"

// TestHotspot16MessageSystemKeyEncodeOptContract verifies exact round-trip
// parity and single-allocation encoding for message system keys with fixed
// suffixes.
func TestHotspot16MessageSystemKeyEncodeOptContract(t *testing.T) {
	key := ChannelKey("1:userA@userB")
	var cmdID [32]byte
	for i := range cmdID {
		cmdID[i] = byte(i + 1)
	}

	gotProp := encodeProposalByLastKey(key, 42)
	if off, ok := decodeProposalByLastKey(key, gotProp); !ok || off != 42 {
		t.Fatalf("decodeProposalByLastKey = (%d, %v)", off, ok)
	}
	gotEntry := encodeEntryIdentityKey(key, 99)
	if idx, ok := decodeEntryIdentityKey(key, gotEntry); !ok || idx != 99 {
		t.Fatalf("decodeEntryIdentityKey = (%d, %v)", idx, ok)
	}
	gotCmd := encodeProposalByCommandKey(key, cmdID)
	if decCmd, ok := decodeProposalByCommandKey(key, gotCmd); !ok || decCmd != cmdID {
		t.Fatalf("decodeProposalByCommandKey = (%x, %v)", decCmd, ok)
	}

	checks := []struct {
		name string
		fn   func() []byte
	}{
		{"proposal_by_last", func() []byte { return encodeProposalByLastKey(key, 42) }},
		{"entry_identity", func() []byte { return encodeEntryIdentityKey(key, 99) }},
		{"history_offset", func() []byte { return encodeHistoryOffsetKey(key, 10) }},
		{"history_point", func() []byte { return encodeHistoryPointKey(key, EpochPoint{StartOffset: 10, Epoch: 2}) }},
		{"proposal_by_cmd", func() []byte { return encodeProposalByCommandKey(key, cmdID) }},
		{"committed_cursor", func() []byte { return encodeCommittedCursorKey(key, "sub-1") }},
	}
	for _, tc := range checks {
		allocs := testing.AllocsPerRun(200, func() {
			if len(tc.fn()) == 0 {
				t.Fatal("empty key")
			}
		})
		if allocs != 1 {
			t.Fatalf("%s allocs=%.1f, want 1", tc.name, allocs)
		}
	}
}
