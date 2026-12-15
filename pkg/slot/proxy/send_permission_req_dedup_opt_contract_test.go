package proxy

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestDecodeSendPermissionRequestStringDedupOptContract defines failure modes
// for deduplicating repeated UID/ChannelID strings in spJSONDecoder.strBuf
// before implementation:
//  1. Decoded fields match exact original values across repeated UIDs/channels,
//     escaped JSON strings, and requests with >16 distinct strings.
//  2. Decoded strings are detached from the input raw JSON buffer (mutating raw
//     never alters decoded strings).
//  3. Repeated UID/ChannelID strings within one request share the same packed
//     backing substring so d.strBuf stays strictly smaller than the sum of all
//     string field lengths.
func TestDecodeSendPermissionRequestStringDedupOptContract(t *testing.T) {
	// Build a multi-group request where sender UID and group channel IDs repeat
	// across 24 reads (typical cohort pattern).
	reads := make([]sendPermissionRead, 0, 24)
	for i := 0; i < 6; i++ {
		uid := fmt.Sprintf("user-sender-%02d", i%2)
		chID := fmt.Sprintf("group-hot-%02d", i%2)
		reads = append(reads,
			sendPermissionRead{Index: i*4 + 0, HashSlot: 1, Read: PermissionMetadataRead{Kind: PermissionMetadataReadUserSendPolicy, UID: uid}},
			sendPermissionRead{Index: i*4 + 1, HashSlot: 1, Read: PermissionMetadataRead{Kind: PermissionMetadataReadChannel, ChannelID: chID, ChannelType: 2}},
			sendPermissionRead{Index: i*4 + 2, HashSlot: 1, Read: PermissionMetadataRead{Kind: PermissionMetadataReadSubscriberContains, ChannelID: chID, ChannelType: 2, UID: uid}},
			sendPermissionRead{Index: i*4 + 3, HashSlot: 1, Read: PermissionMetadataRead{Kind: PermissionMetadataReadSubscriberContains, ChannelID: "deny/" + chID, ChannelType: 2, UID: uid}},
		)
	}
	req := sendPermissionRequest{
		Format: 1,
		Groups: []sendPermissionGroup{
			{Fence: SendPermissionFence{SlotID: 1, LeaderNodeID: 1, LeaderTerm: 1, ConfigEpoch: 1}, Reads: reads},
		},
	}
	raw, err := encodeSendPermissionRequestJSON(req)
	require.NoError(t, err)

	// Measure total raw string bytes across all fields.
	totalStrBytes := 0
	for _, r := range reads {
		totalStrBytes += len(r.Read.UID) + len(r.Read.ChannelID)
	}

	// Verify decoder strBuf deduplicates repeated strings cleanly.
	d := borrowSPJSONDecoder(raw)
	defer releaseSPJSONDecoder(d)
	var outGroups []sendPermissionGroup
	var outReads []sendPermissionRead
	var out sendPermissionRequest
	outGroups, outReads, err = decodeSendPermissionRequestJSONIntoWithDecoder(d, raw, &out, outGroups, outReads)
	require.NoError(t, err)
	require.Equal(t, req, out)
	require.Less(t, len(d.strBuf), totalStrBytes/3,
		"expected deduplicated strBuf (%d B) to be well under raw sum (%d B)", len(d.strBuf), totalStrBytes)

	// Mutating raw buffer after decode must not corrupt decoded strings.
	rawCopy := append([]byte(nil), raw...)
	var out2 sendPermissionRequest
	_, _, err = decodeSendPermissionRequestJSONInto(rawCopy, &out2, nil, nil)
	require.NoError(t, err)
	for i := range rawCopy {
		rawCopy[i] = 'Z'
	}
	require.Equal(t, req, out2)

	// Verify escaped strings and >16 unique strings still decode identically.
	manyReads := make([]sendPermissionRead, 0, 24)
	for i := 0; i < 24; i++ {
		manyReads = append(manyReads, sendPermissionRead{
			Index:    i,
			HashSlot: 2,
			Read: PermissionMetadataRead{
				Kind:        PermissionMetadataReadSubscriberContains,
				UID:         fmt.Sprintf("u\"esc\\%02d", i),
				ChannelID:   fmt.Sprintf("ch/esc/%02d", i),
				ChannelType: 2,
			},
		})
	}
	manyReq := sendPermissionRequest{
		Format: 1,
		Groups: []sendPermissionGroup{
			{Fence: SendPermissionFence{SlotID: 2, LeaderNodeID: 1, LeaderTerm: 1, ConfigEpoch: 1}, Reads: manyReads},
		},
	}
	manyRaw, err := encodeSendPermissionRequestJSON(manyReq)
	require.NoError(t, err)
	var manyOut sendPermissionRequest
	_, _, err = decodeSendPermissionRequestJSONInto(manyRaw, &manyOut, nil, nil)
	require.NoError(t, err)
	require.Equal(t, manyReq, manyOut)
}
