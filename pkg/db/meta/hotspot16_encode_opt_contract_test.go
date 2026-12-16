package meta

import (
	"bytes"
	"testing"
)

// TestHotspot16MetaValueAndKeyEncodeOptContract verifies exact round-trip
// parity and single-allocation encoding for hot MetaDB value and key encoders.
func TestHotspot16MetaValueAndKeyEncodeOptContract(t *testing.T) {
	ch := Channel{
		ChannelID:                     "group-100",
		ChannelType:                   2,
		Ban:                           0,
		Disband:                       0,
		SendBan:                       1,
		SendBanVersion:                7,
		AllowStranger:                 1,
		Large:                         1,
		SubscriberMutationVersion:     99,
		SubscriberCount:               250,
		DirectoryProjectionState:      DirectoryProjectionReady,
		DirectoryProjectionGeneration: 3,
	}
	encodedCh := encodeChannelValue(ch)
	if len(encodedCh) != 80 {
		t.Fatalf("encodeChannelValue len=%d want 80", len(encodedCh))
	}
	decodedCh, err := decodeChannelValue(ch.ChannelID, ch.ChannelType, encodedCh)
	if err != nil || decodedCh != ch {
		t.Fatalf("decodeChannelValue mismatch: got=%+v err=%v want=%+v", decodedCh, err, ch)
	}
	if allocs := testing.AllocsPerRun(200, func() {
		if len(encodeChannelValue(ch)) != 80 {
			t.Fatal("unexpected length")
		}
	}); allocs != 1 {
		t.Fatalf("encodeChannelValue allocs=%.1f, want 1", allocs)
	}

	for _, hiddenSeq := range []uint64{0, 12345} {
		m := UserChannelMembership{
			UID:                          "u-1",
			ChannelID:                    "ch-1",
			ChannelType:                  1,
			JoinSeq:                      1,
			ReadSeq:                      10,
			DeletedToSeq:                 2,
			ActivatedAt:                  1700000000,
			Tombstone:                    true,
			TombstoneAt:                  1700000005,
			SourceVersion:                4,
			UpdatedAt:                    1700000010,
			ConversationHiddenThroughSeq: hiddenSeq,
		}
		wantLen := 57
		if hiddenSeq != 0 {
			wantLen = 65
		}
		enc := encodeUserChannelMembershipValue(m)
		if len(enc) != wantLen {
			t.Fatalf("hiddenSeq=%d len=%d want %d", hiddenSeq, len(enc), wantLen)
		}
		dec, err := decodeUserChannelMembershipValue(m.UID, m.ChannelID, m.ChannelType, enc)
		if err != nil || dec != m {
			t.Fatalf("decodeUserChannelMembershipValue mismatch: got=%+v err=%v want=%+v", dec, err, m)
		}
		if allocs := testing.AllocsPerRun(200, func() {
			if len(encodeUserChannelMembershipValue(m)) != wantLen {
				t.Fatal("unexpected length")
			}
		}); allocs != 1 {
			t.Fatalf("encodeUserChannelMembershipValue(hiddenSeq=%d) allocs=%.1f, want 1", hiddenSeq, allocs)
		}
	}

	parts := KeyParts{String("u-alpha-001"), Int64Ordered(1700000000), String("ch-beta-002"), Uint8(2), Uint64(99)}
	layout := KeyLayout{KeyString, KeyInt64Ordered, KeyString, KeyUint8, KeyUint64}
	encParts, err := encodeKeyParts(nil, parts)
	if err != nil {
		t.Fatalf("encodeKeyParts: %v", err)
	}
	decParts, rest, err := decodeKeyParts(encParts, layout)
	if err != nil || len(rest) != 0 || !decParts.Equal(parts) {
		t.Fatalf("decodeKeyParts mismatch: got=%+v rest=%d err=%v", decParts, len(rest), err)
	}
	if allocs := testing.AllocsPerRun(200, func() {
		out, err := encodeKeyParts(nil, parts)
		if err != nil || !bytes.Equal(out, encParts) {
			t.Fatalf("encodeKeyParts mismatch: err=%v", err)
		}
	}); allocs != 1 {
		t.Fatalf("encodeKeyParts(nil, multi-part) allocs=%.1f, want 1", allocs)
	}
}
