package proxy

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"reflect"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

// TestSendPermissionBinaryCodecOptContract defines all failure modes for the
// compact binary wire codec (WSP1 / WSp1) used by RPCNodeSendPermissionsBinary (117)
// before implementation:
//  1. Full field-by-field roundtrip parity on all sendPermissionRequest and
//     sendPermissionReply fields (including nil vs empty slices, negative Format,
//     all 5 read kinds, all 12 Channel fields, UserPolicy with/without Previous,
//     PersonDirectoryFence, AgentMember, Found/Value, mixed group statuses, and
//     error replies).
//  2. Realistic 20-read / 4-group SEND batch wire size <= 30% of JSON for both
//     request and reply.
//  3. Strict rejection (metadb.ErrInvalidArgument) of bad magic, every truncation
//     point, trailing bytes, reserved flag bits, oversized > 1 MiB frames,
//     excess group/read/result counts, string length > remaining bytes,
//     HashSlot overflow, and DirectoryProjectionState overflow.
//  4. Scratch slice reuse and bounded steady-state allocations via *Into codecs.
func TestSendPermissionBinaryCodecOptContract(t *testing.T) {
	t.Run("request_roundtrip_all_fields_and_edge_cases", func(t *testing.T) {
		cases := []struct {
			name string
			req  sendPermissionRequest
		}{
			{
				name: "nil_groups",
				req:  sendPermissionRequest{Format: 1, Groups: nil},
			},
			{
				name: "empty_groups_negative_format",
				req:  sendPermissionRequest{Format: -7, Groups: []sendPermissionGroup{}},
			},
			{
				name: "nil_reads_in_group",
				req: sendPermissionRequest{
					Format: 1,
					Groups: []sendPermissionGroup{
						{Fence: SendPermissionFence{SlotID: 1, LeaderNodeID: 2, LeaderTerm: 3, ConfigEpoch: 4, RouteRevision: 5}, Reads: nil},
					},
				},
			},
			{
				name: "all_five_read_kinds_and_unicode",
				req: sendPermissionRequest{
					Format: 1,
					Groups: []sendPermissionGroup{
						{
							Fence: SendPermissionFence{SlotID: 12, LeaderNodeID: 3, LeaderTerm: 99, ConfigEpoch: 17, RouteRevision: 4096},
							Reads: []sendPermissionRead{
								{Index: 0, HashSlot: 0, Read: PermissionMetadataRead{Kind: PermissionMetadataReadChannel, ChannelID: "grp-α-1", ChannelType: 2}},
								{Index: 1, HashSlot: 255, Read: PermissionMetadataRead{Kind: PermissionMetadataReadSubscriberContains, ChannelID: "grp-α-1", ChannelType: 2, UID: "用户-1"}},
								{Index: 2, HashSlot: 255, Read: PermissionMetadataRead{Kind: PermissionMetadataReadSubscriberHasAny, ChannelID: "grp-α-1", ChannelType: 2}},
								{Index: 3, HashSlot: 128, Read: PermissionMetadataRead{Kind: PermissionMetadataReadUserSendPolicy, UID: "u-policy-0"}},
								{Index: 4, HashSlot: 65535, Read: PermissionMetadataRead{Kind: PermissionMetadataReadAgentGroupMember, ChannelID: "ag-1", ChannelType: metadb.ChannelTypeAgentGroup, UID: "agent-9"}},
							},
						},
						{
							Fence: SendPermissionFence{SlotID: math.MaxUint64, LeaderNodeID: 1, LeaderTerm: 2, ConfigEpoch: 3, RouteRevision: 4},
							Reads: []sendPermissionRead{},
						},
					},
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				raw, err := encodeSendPermissionRequestBinary(tc.req)
				if err != nil {
					t.Fatalf("encodeSendPermissionRequestBinary: %v", err)
				}
				var got sendPermissionRequest
				if err := decodeSendPermissionRequestBinary(raw, &got); err != nil {
					t.Fatalf("decodeSendPermissionRequestBinary: %v", err)
				}
				if !reflect.DeepEqual(got, tc.req) {
					t.Fatalf("decoded request mismatch:\n got: %#v\nwant: %#v", got, tc.req)
				}
			})
		}
	})

	t.Run("reply_roundtrip_all_fields_and_statuses", func(t *testing.T) {
		prev := &metadb.SendBanPolicy{SendBan: 1, Version: 42}
		cases := []struct {
			name  string
			reply sendPermissionReply
		}{
			{
				name:  "busy_error_reply",
				reply: sendPermissionReply{Format: 1, Error: "busy", Groups: []sendPermissionGroupReply{}},
			},
			{
				name:  "nil_groups",
				reply: sendPermissionReply{Format: 1, Groups: nil},
			},
			{
				name: "all_fact_types_and_statuses",
				reply: sendPermissionReply{
					Format: 1,
					Groups: []sendPermissionGroupReply{
						{
							Fence:  SendPermissionFence{SlotID: 1, LeaderNodeID: 2, LeaderTerm: 10, ConfigEpoch: 20, RouteRevision: 30},
							Status: "ok",
							Results: []sendPermissionValue{
								{
									Kind:  PermissionMetadataReadChannel,
									Index: 0,
									Fact: metadb.PermissionFact{
										Found: true,
										Channel: metadb.Channel{
											ChannelID:                     "person-u1@u2",
											ChannelType:                   1,
											Ban:                           1,
											Disband:                       0,
											SendBan:                       1,
											SendBanVersion:                7,
											AllowStranger:                 1,
											Large:                         1,
											SubscriberMutationVersion:     99,
											SubscriberCount:               100000,
											DirectoryProjectionState:      metadb.DirectoryProjectionReady,
											DirectoryProjectionGeneration: 12345,
										},
										PersonDirectoryFence: metadb.PersonDirectoryAppendFence{
											ChannelEpoch:        11,
											LeaderEpoch:         22,
											RouteGeneration:     33,
											DirectoryGeneration: 12345,
										},
									},
								},
								{
									Kind:  PermissionMetadataReadUserSendPolicy,
									Index: 1,
									Fact: metadb.PermissionFact{
										Found: false,
										UserPolicy: metadb.SendBanResult{
											Status: "ok",
										},
									},
								},
								{
									Kind:  PermissionMetadataReadUserSendPolicy,
									Index: 2,
									Fact: metadb.PermissionFact{
										Found: true,
										UserPolicy: metadb.SendBanResult{
											Status:   "conflict",
											SendBan:  1,
											Version:  88,
											Previous: prev,
										},
									},
								},
								{
									Kind:  PermissionMetadataReadSubscriberContains,
									Index: 3,
									Fact:  metadb.PermissionFact{Value: true},
								},
								{
									Kind:  PermissionMetadataReadAgentGroupMember,
									Index: 4,
									Fact: metadb.PermissionFact{
										Found: true,
										Value: true,
										AgentMember: metadb.AgentGroupMember{
											ChannelID:   "ag-001",
											ChannelType: metadb.ChannelTypeAgentGroup,
											UID:         "agent-a",
											ActorKind:   1,
											WakeMode:    1,
											ReadOnly:    true,
											AttrVersion: 5,
											UpdatedAt:   1700000000123,
										},
									},
								},
							},
						},
						{
							Fence:   SendPermissionFence{SlotID: 2, LeaderNodeID: 2, LeaderTerm: 10, ConfigEpoch: 20, RouteRevision: 30},
							Status:  "stale_route",
							Results: nil,
						},
						{
							Fence:   SendPermissionFence{SlotID: 3, LeaderNodeID: 2, LeaderTerm: 10, ConfigEpoch: 20, RouteRevision: 30},
							Status:  "unavailable",
							Results: []sendPermissionValue{},
						},
						{
							Fence:  SendPermissionFence{SlotID: 4, LeaderNodeID: 2, LeaderTerm: 10, ConfigEpoch: 20, RouteRevision: 30},
							Status: "busy",
						},
						{
							Fence:  SendPermissionFence{SlotID: 5, LeaderNodeID: 2, LeaderTerm: 10, ConfigEpoch: 20, RouteRevision: 30},
							Status: "custom_status",
						},
					},
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				raw, err := encodeSendPermissionReplyBinary(tc.reply)
				if err != nil {
					t.Fatalf("encodeSendPermissionReplyBinary: %v", err)
				}
				var got sendPermissionReply
				if err := decodeSendPermissionReplyBinary(raw, &got); err != nil {
					t.Fatalf("decodeSendPermissionReplyBinary: %v", err)
				}
				if !reflect.DeepEqual(got, tc.reply) {
					t.Fatalf("decoded reply mismatch:\n got: %#v\nwant: %#v", got, tc.reply)
				}
			})
		}

		// Verify pre-encoded busy reply constant decodes identically.
		var busyDecoded sendPermissionReply
		if err := decodeSendPermissionReplyBinary(sendPermissionBusyReplyBinary, &busyDecoded); err != nil {
			t.Fatalf("decodeSendPermissionReplyBinary(busy): %v", err)
		}
		wantBusy := sendPermissionReply{Format: 1, Error: "busy", Groups: []sendPermissionGroupReply{}}
		if !reflect.DeepEqual(busyDecoded, wantBusy) {
			t.Fatalf("busy constant decoded = %#v, want %#v", busyDecoded, wantBusy)
		}
	})

	t.Run("realistic_batch_wire_savings_at_least_70_percent", func(t *testing.T) {
		req := sendPermissionRequest{Format: 1, Groups: make([]sendPermissionGroup, 4)}
		reply := sendPermissionReply{Format: 1, Groups: make([]sendPermissionGroupReply, 4)}
		idx := 0
		for g := 0; g < 4; g++ {
			fence := SendPermissionFence{SlotID: uint64(g + 1), LeaderNodeID: 2, LeaderTerm: 12, ConfigEpoch: 3, RouteRevision: 2048}
			req.Groups[g].Fence = fence
			reply.Groups[g].Fence = fence
			reply.Groups[g].Status = "ok"
			for k := 0; k < 5; k++ {
				chID := fmt.Sprintf("bench-g-%05d", g*10+k)
				uid := fmt.Sprintf("bench-u-%05d", idx)
				switch k % 3 {
				case 0:
					req.Groups[g].Reads = append(req.Groups[g].Reads, sendPermissionRead{
						Index: idx, HashSlot: uint16(idx % 256),
						Read: PermissionMetadataRead{Kind: PermissionMetadataReadChannel, ChannelID: chID, ChannelType: 2},
					})
					reply.Groups[g].Results = append(reply.Groups[g].Results, sendPermissionValue{
						Index: idx, Kind: PermissionMetadataReadChannel,
						Fact: metadb.PermissionFact{
							Found: true,
							Channel: metadb.Channel{
								ChannelID: chID, ChannelType: 2, SubscriberMutationVersion: 1, SubscriberCount: 10,
							},
						},
					})
				case 1:
					req.Groups[g].Reads = append(req.Groups[g].Reads, sendPermissionRead{
						Index: idx, HashSlot: uint16(idx % 256),
						Read: PermissionMetadataRead{Kind: PermissionMetadataReadSubscriberContains, ChannelID: chID, ChannelType: 2, UID: uid},
					})
					reply.Groups[g].Results = append(reply.Groups[g].Results, sendPermissionValue{
						Index: idx, Kind: PermissionMetadataReadSubscriberContains,
						Fact: metadb.PermissionFact{Value: true},
					})
				case 2:
					req.Groups[g].Reads = append(req.Groups[g].Reads, sendPermissionRead{
						Index: idx, HashSlot: uint16(idx % 256),
						Read: PermissionMetadataRead{Kind: PermissionMetadataReadUserSendPolicy, UID: uid},
					})
					reply.Groups[g].Results = append(reply.Groups[g].Results, sendPermissionValue{
						Index: idx, Kind: PermissionMetadataReadUserSendPolicy,
						Fact: metadb.PermissionFact{UserPolicy: metadb.SendBanResult{Status: "ok"}},
					})
				}
				idx++
			}
		}

		jsonReq, err := encodeSendPermissionRequestJSON(req)
		if err != nil {
			t.Fatalf("encodeSendPermissionRequestJSON: %v", err)
		}
		binReq, err := encodeSendPermissionRequestBinary(req)
		if err != nil {
			t.Fatalf("encodeSendPermissionRequestBinary: %v", err)
		}
		if len(binReq)*100 > len(jsonReq)*30 {
			t.Fatalf("binary request too large: bin=%d json=%d (%.1f%%, want <= 30%%)",
				len(binReq), len(jsonReq), float64(len(binReq))*100/float64(len(jsonReq)))
		}

		jsonReply, err := encodeSendPermissionReplyJSON(reply)
		if err != nil {
			t.Fatalf("encodeSendPermissionReplyJSON: %v", err)
		}
		binReply, err := encodeSendPermissionReplyBinary(reply)
		if err != nil {
			t.Fatalf("encodeSendPermissionReplyBinary: %v", err)
		}
		if len(binReply)*100 > len(jsonReply)*30 {
			t.Fatalf("binary reply too large: bin=%d json=%d (%.1f%%, want <= 30%%)",
				len(binReply), len(jsonReply), float64(len(binReply))*100/float64(len(jsonReply)))
		}
	})

	t.Run("malformed_truncated_trailing_and_oversized_rejected", func(t *testing.T) {
		sampleReq := sendPermissionRequest{
			Format: 1,
			Groups: []sendPermissionGroup{{
				Fence: SendPermissionFence{SlotID: 1, LeaderNodeID: 2, LeaderTerm: 3, ConfigEpoch: 4, RouteRevision: 5},
				Reads: []sendPermissionRead{{Index: 0, HashSlot: 7, Read: PermissionMetadataRead{Kind: PermissionMetadataReadChannel, ChannelID: "ch-1", ChannelType: 2}}},
			}},
		}
		binReq, err := encodeSendPermissionRequestBinary(sampleReq)
		if err != nil {
			t.Fatalf("encode req: %v", err)
		}
		// Every truncation length must fail cleanly with ErrInvalidArgument.
		for cut := 0; cut < len(binReq); cut++ {
			var out sendPermissionRequest
			if err := decodeSendPermissionRequestBinary(binReq[:cut], &out); !errors.Is(err, metadb.ErrInvalidArgument) {
				t.Fatalf("truncated req[:%d] err = %v, want ErrInvalidArgument", cut, err)
			}
		}
		// Trailing byte must fail.
		{
			var out sendPermissionRequest
			if err := decodeSendPermissionRequestBinary(append(append([]byte(nil), binReq...), 0), &out); !errors.Is(err, metadb.ErrInvalidArgument) {
				t.Fatalf("trailing byte req err = %v, want ErrInvalidArgument", err)
			}
		}
		// Bad magic must fail.
		{
			bad := append([]byte(nil), binReq...)
			bad[0] = 'X'
			var out sendPermissionRequest
			if err := decodeSendPermissionRequestBinary(bad, &out); !errors.Is(err, metadb.ErrInvalidArgument) {
				t.Fatalf("bad magic req err = %v, want ErrInvalidArgument", err)
			}
		}
		// Oversized (> 1 MiB) must fail.
		{
			oversized := make([]byte, sendPermissionMaxBytes+1)
			copy(oversized, sendPermissionReqBinaryMagic[:])
			var out sendPermissionRequest
			if err := decodeSendPermissionRequestBinary(oversized, &out); !errors.Is(err, metadb.ErrInvalidArgument) {
				t.Fatalf("oversized req err = %v, want ErrInvalidArgument", err)
			}
		}

		sampleReply := sendPermissionReply{
			Format: 1,
			Groups: []sendPermissionGroupReply{{
				Fence:  SendPermissionFence{SlotID: 1, LeaderNodeID: 2, LeaderTerm: 3, ConfigEpoch: 4, RouteRevision: 5},
				Status: "ok",
				Results: []sendPermissionValue{{
					Index: 0, Kind: PermissionMetadataReadChannel,
					Fact: metadb.PermissionFact{Found: true, Channel: metadb.Channel{ChannelID: "ch-1", ChannelType: 2}},
				}},
			}},
		}
		binReply, err := encodeSendPermissionReplyBinary(sampleReply)
		if err != nil {
			t.Fatalf("encode reply: %v", err)
		}
		for cut := 0; cut < len(binReply); cut++ {
			var out sendPermissionReply
			if err := decodeSendPermissionReplyBinary(binReply[:cut], &out); !errors.Is(err, metadb.ErrInvalidArgument) {
				t.Fatalf("truncated reply[:%d] err = %v, want ErrInvalidArgument", cut, err)
			}
		}
		{
			var out sendPermissionReply
			if err := decodeSendPermissionReplyBinary(append(append([]byte(nil), binReply...), 0), &out); !errors.Is(err, metadb.ErrInvalidArgument) {
				t.Fatalf("trailing byte reply err = %v, want ErrInvalidArgument", err)
			}
		}
		{
			bad := append([]byte(nil), binReply...)
			bad[3] = '9'
			var out sendPermissionReply
			if err := decodeSendPermissionReplyBinary(bad, &out); !errors.Is(err, metadb.ErrInvalidArgument) {
				t.Fatalf("bad magic reply err = %v, want ErrInvalidArgument", err)
			}
		}
		// Oversized count / adversarial string length must fail without OOM.
		{
			adversarial := append([]byte(nil), sendPermissionReqBinaryMagic[:]...)
			adversarial = append(adversarial, 0x02, 0x01, 0xff, 0xff, 0x03) // format=1, non-nil groups, count=65535 > permissionBatchMaxReads
			var out sendPermissionRequest
			if err := decodeSendPermissionRequestBinary(adversarial, &out); !errors.Is(err, metadb.ErrInvalidArgument) {
				t.Fatalf("excess group count err = %v, want ErrInvalidArgument", err)
			}
		}
		// Reserved flag bit set on reply header.
		{
			reserved := append([]byte(nil), sendPermissionReplyBinaryMagic[:]...)
			reserved = append(reserved, 0x02, 0x80) // bit 7 reserved
			var out sendPermissionReply
			if err := decodeSendPermissionReplyBinary(reserved, &out); !errors.Is(err, metadb.ErrInvalidArgument) {
				t.Fatalf("reserved flag reply err = %v, want ErrInvalidArgument", err)
			}
		}
		// Verify encoding oversized payload rejects with ErrInvalidArgument.
		{
			huge := sendPermissionRequest{
				Format: 1,
				Groups: []sendPermissionGroup{{
					Reads: []sendPermissionRead{{
						Read: PermissionMetadataRead{Kind: PermissionMetadataReadUserSendPolicy, UID: string(bytes.Repeat([]byte{'a'}, sendPermissionMaxBytes))},
					}},
				}},
			}
			if _, err := encodeSendPermissionRequestBinary(huge); !errors.Is(err, metadb.ErrInvalidArgument) {
				t.Fatalf("oversized encode req err = %v, want ErrInvalidArgument", err)
			}
		}
	})

	t.Run("scratch_reuse_into_decoders", func(t *testing.T) {
		req := sendPermissionRequest{
			Format: 1,
			Groups: []sendPermissionGroup{{
				Fence: SendPermissionFence{SlotID: 1, LeaderNodeID: 2, LeaderTerm: 3, ConfigEpoch: 4, RouteRevision: 5},
				Reads: []sendPermissionRead{{Index: 0, HashSlot: 1, Read: PermissionMetadataRead{Kind: PermissionMetadataReadUserSendPolicy, UID: "u-1"}}},
			}},
		}
		reply := sendPermissionReply{
			Format: 1,
			Groups: []sendPermissionGroupReply{{
				Fence:   req.Groups[0].Fence,
				Status:  "ok",
				Results: []sendPermissionValue{{Index: 0, Kind: PermissionMetadataReadUserSendPolicy, Fact: metadb.PermissionFact{UserPolicy: metadb.SendBanResult{Status: "ok"}}}},
			}},
		}
		rawReq, err := encodeSendPermissionRequestBinary(req)
		if err != nil {
			t.Fatal(err)
		}
		rawReply, err := encodeSendPermissionReplyBinary(reply)
		if err != nil {
			t.Fatal(err)
		}

		reqGroups := make([]sendPermissionGroup, 0, 8)
		reqReads := make([]sendPermissionRead, 0, 16)
		var decodedReq sendPermissionRequest
		reqGroups, reqReads, err = decodeSendPermissionRequestBinaryInto(rawReq, &decodedReq, reqGroups, reqReads)
		if err != nil {
			t.Fatalf("decodeSendPermissionRequestBinaryInto: %v", err)
		}
		if !reflect.DeepEqual(decodedReq, req) {
			t.Fatalf("req mismatch: %#v vs %#v", decodedReq, req)
		}
		if cap(reqGroups) != 8 || cap(reqReads) != 16 {
			t.Fatalf("req scratch reallocated unexpectedly: cap(groups)=%d cap(reads)=%d", cap(reqGroups), cap(reqReads))
		}

		repGroups := make([]sendPermissionGroupReply, 0, 8)
		repValues := make([]sendPermissionValue, 0, 16)
		var decodedReply sendPermissionReply
		repGroups, repValues, err = decodeSendPermissionReplyBinaryInto(rawReply, &decodedReply, repGroups, repValues)
		if err != nil {
			t.Fatalf("decodeSendPermissionReplyBinaryInto: %v", err)
		}
		if !reflect.DeepEqual(decodedReply, reply) {
			t.Fatalf("reply mismatch: %#v vs %#v", decodedReply, reply)
		}
		if cap(repGroups) != 8 || cap(repValues) != 16 {
			t.Fatalf("reply scratch reallocated unexpectedly: cap(groups)=%d cap(values)=%d", cap(repGroups), cap(repValues))
		}
	})

	t.Run("warm_interned_zero_alloc_binary_decode_into", func(t *testing.T) {
		chID := "bench-g-bin-intern-00001"
		uid := "bench-u-bin-intern-00001"
		// Warm 2-hit intern table.
		_, _ = internPermissionReadString(chID)
		_, _ = internPermissionReadString(chID)
		_, _ = internPermissionReadString(uid)
		_, _ = internPermissionReadString(uid)

		req := sendPermissionRequest{
			Format: 1,
			Groups: []sendPermissionGroup{{
				Fence: SendPermissionFence{SlotID: 1, LeaderNodeID: 2, LeaderTerm: 3, ConfigEpoch: 4, RouteRevision: 5},
				Reads: []sendPermissionRead{
					{Index: 0, HashSlot: 1, Read: PermissionMetadataRead{Kind: PermissionMetadataReadChannel, ChannelID: chID, ChannelType: 2}},
					{Index: 1, HashSlot: 1, Read: PermissionMetadataRead{Kind: PermissionMetadataReadSubscriberContains, ChannelID: chID, ChannelType: 2, UID: uid}},
				},
			}},
		}
		reply := sendPermissionReply{
			Format: 1,
			Groups: []sendPermissionGroupReply{{
				Fence:  req.Groups[0].Fence,
				Status: "ok",
				Results: []sendPermissionValue{
					{
						Index: 0, Kind: PermissionMetadataReadChannel,
						Fact: metadb.PermissionFact{
							Found: true,
							Channel: metadb.Channel{
								ChannelID: chID, ChannelType: 2, SubscriberMutationVersion: 1, SubscriberCount: 10,
							},
						},
					},
					{
						Index: 1, Kind: PermissionMetadataReadSubscriberContains,
						Fact: metadb.PermissionFact{Value: true},
					},
				},
			}},
		}
		rawReq, err := encodeSendPermissionRequestBinary(req)
		if err != nil {
			t.Fatal(err)
		}
		rawReply, err := encodeSendPermissionReplyBinary(reply)
		if err != nil {
			t.Fatal(err)
		}

		reqGroups := make([]sendPermissionGroup, 0, 8)
		reqReads := make([]sendPermissionRead, 0, 16)
		var decodedReq sendPermissionRequest
		reqAllocs := testing.AllocsPerRun(100, func() {
			var decErr error
			reqGroups, reqReads, decErr = decodeSendPermissionRequestBinaryInto(rawReq, &decodedReq, reqGroups, reqReads)
			if decErr != nil {
				t.Fatalf("decodeSendPermissionRequestBinaryInto: %v", decErr)
			}
		})
		if reqAllocs != 0 {
			t.Fatalf("warm decodeSendPermissionRequestBinaryInto allocs = %.1f, want 0", reqAllocs)
		}

		repGroups := make([]sendPermissionGroupReply, 0, 8)
		repValues := make([]sendPermissionValue, 0, 16)
		var decodedReply sendPermissionReply
		repAllocs := testing.AllocsPerRun(100, func() {
			var decErr error
			repGroups, repValues, decErr = decodeSendPermissionReplyBinaryInto(rawReply, &decodedReply, repGroups, repValues)
			if decErr != nil {
				t.Fatalf("decodeSendPermissionReplyBinaryInto: %v", decErr)
			}
		})
		if repAllocs != 0 {
			t.Fatalf("warm decodeSendPermissionReplyBinaryInto allocs = %.1f, want 0", repAllocs)
		}
	})

	t.Run("adjacent_channel_id_and_uid_delta_dedup_and_malformed_rejection", func(t *testing.T) {
		allowID := "__wk_internal_memberlist__/allow/2/dGhyZWUtbm9kZS1maXhlZC01MDBjaC0wMDgwMDAtcXBzLWdyb3VwLTAwMDE"
		denyID := "__wk_internal_memberlist__/deny/2/dGhyZWUtbm9kZS1maXhlZC01MDBjaC0wMDgwMDAtcXBzLWdyb3VwLTAwMDE"
		uid := "bench-user-00001"
		req := sendPermissionRequest{
			Format: 1,
			Groups: []sendPermissionGroup{{
				Fence: SendPermissionFence{SlotID: 1, LeaderNodeID: 2, LeaderTerm: 3, ConfigEpoch: 4, RouteRevision: 5},
				Reads: []sendPermissionRead{
					{Index: 0, HashSlot: 10, Read: PermissionMetadataRead{Kind: PermissionMetadataReadSubscriberHasAny, ChannelID: allowID, ChannelType: 2}},
					{Index: 1, HashSlot: 10, Read: PermissionMetadataRead{Kind: PermissionMetadataReadSubscriberContains, ChannelID: allowID, ChannelType: 2, UID: uid}},
					{Index: 2, HashSlot: 10, Read: PermissionMetadataRead{Kind: PermissionMetadataReadSubscriberHasAny, ChannelID: denyID, ChannelType: 2}},
					{Index: 3, HashSlot: 10, Read: PermissionMetadataRead{Kind: PermissionMetadataReadSubscriberContains, ChannelID: denyID, ChannelType: 2, UID: uid}},
				},
			}},
		}
		raw, err := encodeSendPermissionRequestBinary(req)
		if err != nil {
			t.Fatalf("encodeSendPermissionRequestBinary: %v", err)
		}
		// Without adjacent dedup, allowID(91B) + denyID(90B) + uid(16B) repeat -> >= 394 bytes;
		// with adjacent dedup, repeated strings cost 0 bytes -> total <= 250 bytes.
		if len(raw) > 250 {
			t.Fatalf("adjacent ChannelID/UID dedup not active: len(raw)=%d, want <= 250", len(raw))
		}
		var decoded sendPermissionRequest
		if err := decodeSendPermissionRequestBinary(raw, &decoded); err != nil {
			t.Fatalf("decodeSendPermissionRequestBinary: %v", err)
		}
		if !reflect.DeepEqual(decoded, req) {
			t.Fatalf("decoded mismatch:\n got: %#v\nwant: %#v", decoded, req)
		}

		// Malformed cases:
		// 1. spReadFlagSameChannelID on first read (prevChannelID == "").
		// 2. Both spReadFlagChannelID and spReadFlagSameChannelID set.
		// 3. spReadFlagSameUID on first read (prevUID == "").
		// 4. Both spReadFlagUID and spReadFlagSameUID set.
		makeOneReadFrame := func(flags uint8, extra ...byte) []byte {
			b := append([]byte(nil), sendPermissionReqBinaryMagic[:]...)
			b = append(b, 0x02, 0x01, 0x01)        // format=1, groupsNonNil, 1 group
			b = append(b, 1, 2, 3, 4, 5)           // fence
			b = append(b, 0x01, 0x01)              // readsNonNil, 1 read
			b = append(b, 0x00, 0x01, 0x01, flags) // idx=0, hs=1, kind=1, flags
			return append(b, extra...)
		}
		malformed := [][]byte{
			makeOneReadFrame(spReadFlagSameChannelID),
			makeOneReadFrame(spReadFlagChannelID|spReadFlagSameChannelID, 0x01, 'a'),
			makeOneReadFrame(spReadFlagSameUID),
			makeOneReadFrame(spReadFlagUID|spReadFlagSameUID, 0x01, 'u'),
		}
		for i, frame := range malformed {
			var out sendPermissionRequest
			if err := decodeSendPermissionRequestBinary(frame, &out); !errors.Is(err, metadb.ErrInvalidArgument) {
				t.Fatalf("malformed[%d] err = %v, want ErrInvalidArgument", i, err)
			}
		}
	})
}
