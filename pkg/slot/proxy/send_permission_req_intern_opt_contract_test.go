package proxy

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestSendPermissionRequestInternOptContract defines the failure modes for
// reusing sendPermStringInternTable during decodeSendPermissionRequestJSONIntoWithDecoder:
//  1. Decoding warm repeated ChannelID/UID requests with a pooled scratch and
//     spJSONDecoder MUST incur 0 allocs/op (no per-request string(d.strBuf) arena).
//  2. Mutating the wire JSON buffer after decode MUST NOT mutate any decoded
//     ChannelID or UID (both on intern hit and on cold/oversized miss).
//  3. Escaped JSON strings, empty strings, oversized strings (>96B), unknown
//     keys, and malformed JSON preserve exact parity and fail closed.
//  4. Concurrent request decodes mixed with cold churn remain race-free and do
//     not evict hot interned strings.
func TestSendPermissionRequestInternOptContract(t *testing.T) {
	req := sendPermissionRequest{
		Format: 1,
		Groups: []sendPermissionGroup{
			{
				Fence: SendPermissionFence{
					SlotID:        7,
					LeaderNodeID:  1,
					LeaderTerm:    3,
					ConfigEpoch:   5,
					RouteRevision: 11,
				},
				Reads: []sendPermissionRead{
					{
						Index:    0,
						HashSlot: 42,
						Read: PermissionMetadataRead{
							Kind:        PermissionMetadataReadChannel,
							ChannelID:   "g-req-intern-00001",
							ChannelType: 2,
							UID:         "u-req-intern-00001",
						},
					},
					{
						Index:    1,
						HashSlot: 42,
						Read: PermissionMetadataRead{
							Kind:        PermissionMetadataReadUserSendPolicy,
							ChannelID:   "g-req-intern-00001",
							ChannelType: 2,
							UID:         "u-req-intern-00002",
						},
					},
				},
			},
			{
				Fence: SendPermissionFence{
					SlotID:        19,
					LeaderNodeID:  1,
					LeaderTerm:    4,
					ConfigEpoch:   5,
					RouteRevision: 12,
				},
				Reads: []sendPermissionRead{
					{
						Index:    2,
						HashSlot: 109,
						Read: PermissionMetadataRead{
							Kind:        PermissionMetadataReadUserSendPolicy,
							ChannelID:   "u-req-intern-00003@u-req-intern-00004",
							ChannelType: 1,
							UID:         "u-req-intern-00003",
						},
					},
				},
			},
		},
	}

	raw, err := encodeSendPermissionRequestJSON(req)
	require.NoError(t, err)

	sc := borrowSendPermReqDecodeScratch()
	defer releaseSendPermReqDecodeScratch(sc)

	// Warm 2-hit admission across all identities in req.
	var decoded sendPermissionRequest
	for pass := 0; pass < 3; pass++ {
		d := borrowSPJSONDecoder(raw)
		sc.groups, sc.reads, err = decodeSendPermissionRequestJSONIntoWithDecoder(d, raw, &decoded, sc.groups[:0], sc.reads[:0])
		releaseSPJSONDecoder(d)
		require.NoError(t, err)
		require.Equal(t, req, decoded)
	}

	// 1. Warm repeated decode MUST allocate 0 objects/op (outside -race, where
	// sync.Pool randomly drops pooled decoders).
	if !raceEnabled {
		allocs := testing.AllocsPerRun(200, func() {
			d := borrowSPJSONDecoder(raw)
			var out sendPermissionRequest
			var decErr error
			sc.groups, sc.reads, decErr = decodeSendPermissionRequestJSONIntoWithDecoder(d, raw, &out, sc.groups[:0], sc.reads[:0])
			releaseSPJSONDecoder(d)
			if decErr != nil || len(out.Groups) != 2 || out.Groups[0].Reads[0].Read.ChannelID != "g-req-intern-00001" {
				t.Fatalf("unexpected decode result: (%+v, %v)", out, decErr)
			}
		})
		if allocs != 0 {
			t.Fatalf("warm decodeSendPermissionRequestJSONIntoWithDecoder allocs = %.1f/op, want 0", allocs)
		}
	}

	// 2. Detachment: mutating raw buffer after decode MUST NOT mutate decoded strings.
	rawCopy := append([]byte(nil), raw...)
	d := borrowSPJSONDecoder(rawCopy)
	var detached sendPermissionRequest
	sc.groups, sc.reads, err = decodeSendPermissionRequestJSONIntoWithDecoder(d, rawCopy, &detached, sc.groups[:0], sc.reads[:0])
	releaseSPJSONDecoder(d)
	require.NoError(t, err)
	for i := range rawCopy {
		rawCopy[i] = 'X'
	}
	require.Equal(t, req, detached)

	// 3. Escaped, empty, and oversized (>96B) strings decode identically and stay detached.
	longID := "g-oversized-" + strings.Repeat("z", sendPermStringInternMaxBytes+16)
	edgeReq := sendPermissionRequest{
		Format: 1,
		Groups: []sendPermissionGroup{
			{
				Fence: SendPermissionFence{SlotID: 1, LeaderNodeID: 1, LeaderTerm: 1},
				Reads: []sendPermissionRead{
					{
						Index:    0,
						HashSlot: 1,
						Read: PermissionMetadataRead{
							Kind:        PermissionMetadataReadChannel,
							ChannelID:   longID,
							ChannelType: 2,
							UID:         "",
						},
					},
					{
						Index:    1,
						HashSlot: 1,
						Read: PermissionMetadataRead{
							Kind:        PermissionMetadataReadUserSendPolicy,
							ChannelID:   "g-esc-\"quote\"\\slash",
							ChannelType: 2,
							UID:         "u-esc-\t-tab",
						},
					},
				},
			},
		},
	}
	edgeRaw, err := encodeSendPermissionRequestJSON(edgeReq)
	require.NoError(t, err)
	edgeCopy := append([]byte(nil), edgeRaw...)
	var edgeOut sendPermissionRequest
	require.NoError(t, decodeSendPermissionRequestJSON(edgeCopy, &edgeOut))
	for i := range edgeCopy {
		edgeCopy[i] = 'Y'
	}
	require.Equal(t, edgeReq, edgeOut)

	// Truncated JSON fails closed.
	var badOut sendPermissionRequest
	require.Error(t, decodeSendPermissionRequestJSON(raw[:len(raw)-5], &badOut))

	// 4. Concurrent decode stress with mixed warm + cold requests stays race-free.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		worker := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			localSC := borrowSendPermReqDecodeScratch()
			defer releaseSendPermReqDecodeScratch(localSC)
			for iter := 0; iter < 100; iter++ {
				wire := raw
				want := req
				if (worker+iter)%4 == 0 {
					cold := req
					cold.Groups = []sendPermissionGroup{
						{
							Fence: req.Groups[0].Fence,
							Reads: []sendPermissionRead{
								{
									Index:    0,
									HashSlot: 42,
									Read: PermissionMetadataRead{
										Kind:        PermissionMetadataReadUserSendPolicy,
										ChannelID:   fmt.Sprintf("g-cold-%d-%d", worker, iter),
										ChannelType: 2,
										UID:         fmt.Sprintf("u-cold-%d-%d", worker, iter),
									},
								},
							},
						},
					}
					var encErr error
					wire, encErr = encodeSendPermissionRequestJSON(cold)
					if encErr != nil {
						t.Errorf("encode cold: %v", encErr)
						return
					}
					want = cold
				}
				var got sendPermissionRequest
				var decErr error
				dec := borrowSPJSONDecoder(wire)
				localSC.groups, localSC.reads, decErr = decodeSendPermissionRequestJSONIntoWithDecoder(dec, wire, &got, localSC.groups[:0], localSC.reads[:0])
				releaseSPJSONDecoder(dec)
				if decErr != nil || len(got.Groups) != len(want.Groups) || got.Groups[0].Reads[0].Read.ChannelID != want.Groups[0].Reads[0].Read.ChannelID {
					t.Errorf("worker=%d iter=%d mismatch: got=%+v err=%v", worker, iter, got, decErr)
					return
				}
			}
		}()
	}
	wg.Wait()
}
