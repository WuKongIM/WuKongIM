package proxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

func decodeSendPermissionStrictStdlibJSON(raw []byte, out any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return metadb.ErrInvalidArgument
	}
	return nil
}

// TestSendPermissionCompactJSONOptContract defines all failure modes for compact
// zero-field-omitted JSON encoding on RPCNodeSendPermissions before implementation:
//  1. Dual-decoder semantic round-trip parity: compact encoded requests and replies
//     MUST decode identically through BOTH Go stdlib encoding/json (DisallowUnknownFields,
//     matching older nodes during rolling upgrades) and spJSONDecoder across all
//     fact kinds, sparse/empty/full structs, non-nil zero SendBanPolicy pointers,
//     and HTML-escaped characters (<, >, &, ", \, U+2028, U+2029).
//  2. Compactness contract: realistic 6-fact group permission replies MUST shrink
//     to < 35% of verbose json.Marshal bytes (>= 65% wire reduction), while warm
//     decodeSendPermissionReplyJSONInto stays 0 allocs/op.
//  3. Estimator & max-bytes contract: estimateSendPermissionReplyJSONBytes and
//     estimateSendPermissionRequestJSONBytes stay tight without breaking the
//     sendPermissionMaxBytes guard (oversized payloads still return ErrInvalidArgument).
func TestSendPermissionCompactJSONOptContract(t *testing.T) {
	t.Run("dual_decoder_semantic_parity_all_fact_variants", func(t *testing.T) {
		fence := SendPermissionFence{
			SlotID:        7,
			LeaderNodeID:  2,
			LeaderTerm:    11,
			ConfigEpoch:   4,
			RouteRevision: 99,
		}
		specialID := "grp<a&b>\"\\_\u2028_\u2029"
		specialUID := "u<1&2>\"\\_\u2028"
		req := sendPermissionRequest{
			Format: 1,
			Groups: []sendPermissionGroup{
				{
					Fence: fence,
					Reads: []sendPermissionRead{
						{Index: 0, HashSlot: 12, Read: PermissionMetadataRead{Kind: PermissionMetadataReadUserSendPolicy, UID: specialUID}},
						{Index: 1, HashSlot: 34, Read: PermissionMetadataRead{Kind: PermissionMetadataReadChannel, ChannelID: specialID, ChannelType: 2}},
						{Index: 2, HashSlot: 34, Read: PermissionMetadataRead{Kind: PermissionMetadataReadSubscriberHasAny, ChannelID: specialID, ChannelType: 2}},
						{Index: 3, HashSlot: 34, Read: PermissionMetadataRead{Kind: PermissionMetadataReadSubscriberContains, ChannelID: specialID, ChannelType: 2, UID: specialUID}},
						{Index: 4, HashSlot: 34, Read: PermissionMetadataRead{Kind: PermissionMetadataReadAgentGroupMember, ChannelID: "ag-1", ChannelType: metadb.ChannelTypeAgentGroup, UID: "bot-1"}},
					},
				},
			},
		}

		reqRaw, err := encodeSendPermissionRequestJSON(req)
		if err != nil {
			t.Fatalf("encodeSendPermissionRequestJSON: %v", err)
		}
		var stdReq, fastReq sendPermissionRequest
		if err := decodeSendPermissionStrictStdlibJSON(reqRaw, &stdReq); err != nil {
			t.Fatalf("stdlib decode req: %v (wire=%s)", err, reqRaw)
		}
		if err := decodeSendPermissionRequestJSON(reqRaw, &fastReq); err != nil {
			t.Fatalf("fast decode req: %v (wire=%s)", err, reqRaw)
		}
		if !reflect.DeepEqual(stdReq, req) {
			t.Fatalf("stdlib req mismatch:\ngot:  %+v\nwant: %+v", stdReq, req)
		}
		if !reflect.DeepEqual(fastReq, req) {
			t.Fatalf("fast req mismatch:\ngot:  %+v\nwant: %+v", fastReq, req)
		}

		reply := sendPermissionReply{
			Format: 1,
			Groups: []sendPermissionGroupReply{
				{
					Fence:  fence,
					Status: "ok",
					Results: []sendPermissionValue{
						// SubscriberContains: false -> empty Fact {}
						{
							Kind:  PermissionMetadataReadSubscriberContains,
							Index: 0,
							Fact:  metadb.PermissionFact{},
						},
						// SubscriberContains: true -> {"Value":true}
						{
							Kind:  PermissionMetadataReadSubscriberContains,
							Index: 1,
							Fact:  metadb.PermissionFact{Value: true},
						},
						// SubscriberHasAny: true
						{
							Kind:  PermissionMetadataReadSubscriberHasAny,
							Index: 2,
							Fact:  metadb.PermissionFact{Value: true},
						},
						// UserSendPolicy: non-ban, nil Previous
						{
							Kind:  PermissionMetadataReadUserSendPolicy,
							Index: 3,
							Fact: metadb.PermissionFact{
								Found:      true,
								UserPolicy: metadb.SendBanResult{Status: "ok"},
							},
						},
						// UserSendPolicy: non-nil ALL-ZERO Previous pointer MUST survive round-trip as non-nil
						{
							Kind:  PermissionMetadataReadUserSendPolicy,
							Index: 4,
							Fact: metadb.PermissionFact{
								Found: true,
								UserPolicy: metadb.SendBanResult{
									Status:   "ok",
									Previous: &metadb.SendBanPolicy{},
								},
							},
						},
						// UserSendPolicy: non-nil populated Previous
						{
							Kind:  PermissionMetadataReadUserSendPolicy,
							Index: 5,
							Fact: metadb.PermissionFact{
								Found: true,
								UserPolicy: metadb.SendBanResult{
									Status:   "ok",
									SendBan:  1,
									Version:  9,
									Previous: &metadb.SendBanPolicy{SendBan: 1, Version: 8},
								},
							},
						},
						// Channel: sparse non-zero fields without PersonDirectoryFence
						{
							Kind:  PermissionMetadataReadChannel,
							Index: 6,
							Fact: metadb.PermissionFact{
								Found: true,
								Channel: metadb.Channel{
									ChannelID:                 specialID,
									ChannelType:               2,
									SubscriberMutationVersion: 5,
									SubscriberCount:           4,
								},
							},
						},
						// Channel: full fields with PersonDirectoryFence
						{
							Kind:  PermissionMetadataReadChannel,
							Index: 7,
							Fact: metadb.PermissionFact{
								Found: true,
								PersonDirectoryFence: metadb.PersonDirectoryAppendFence{
									ChannelEpoch:        3,
									LeaderEpoch:         4,
									RouteGeneration:     5,
									DirectoryGeneration: 6,
								},
								Channel: metadb.Channel{
									ChannelID:                     "p-1@p-2",
									ChannelType:                   1,
									Ban:                           1,
									Disband:                       1,
									SendBan:                       1,
									SendBanVersion:                7,
									AllowStranger:                 1,
									Large:                         1,
									SubscriberMutationVersion:     8,
									SubscriberCount:               9,
									DirectoryProjectionState:      metadb.DirectoryProjectionReady,
									DirectoryProjectionGeneration: 6,
								},
							},
						},
						// AgentGroupMember: sparse non-zero fields
						{
							Kind:  PermissionMetadataReadAgentGroupMember,
							Index: 8,
							Fact: metadb.PermissionFact{
								Found: true,
								Value: true,
								AgentMember: metadb.AgentGroupMember{
									ChannelID:   "ag-1",
									ChannelType: metadb.ChannelTypeAgentGroup,
									UID:         specialUID,
									ActorKind:   2,
									ReadOnly:    true,
									AttrVersion: 3,
									UpdatedAt:   1700000000,
								},
							},
						},
						// AgentGroupMember: missing (all-zero AgentMember)
						{
							Kind:  PermissionMetadataReadAgentGroupMember,
							Index: 9,
							Fact:  metadb.PermissionFact{},
						},
					},
				},
			},
		}

		repRaw, err := encodeSendPermissionReplyJSON(reply)
		if err != nil {
			t.Fatalf("encodeSendPermissionReplyJSON: %v", err)
		}
		var stdRep, fastRep sendPermissionReply
		if err := decodeSendPermissionStrictStdlibJSON(repRaw, &stdRep); err != nil {
			t.Fatalf("stdlib decode reply: %v (wire=%s)", err, repRaw)
		}
		if _, _, err := decodeSendPermissionReplyJSONInto(repRaw, &fastRep, nil, nil); err != nil {
			t.Fatalf("fast decode reply: %v (wire=%s)", err, repRaw)
		}
		if !reflect.DeepEqual(stdRep, reply) {
			t.Fatalf("stdlib reply mismatch:\ngot:  %+v\nwant: %+v", stdRep, reply)
		}
		if !reflect.DeepEqual(fastRep, reply) {
			t.Fatalf("fast reply mismatch:\ngot:  %+v\nwant: %+v", fastRep, reply)
		}
		if stdRep.Groups[0].Results[4].Fact.UserPolicy.Previous == nil {
			t.Fatal("stdlib decoded non-nil zero Previous as nil")
		}
		if fastRep.Groups[0].Results[4].Fact.UserPolicy.Previous == nil {
			t.Fatal("fast decoded non-nil zero Previous as nil")
		}
	})

	t.Run("compactness_and_zero_alloc_warm_decode", func(t *testing.T) {
		fence := SendPermissionFence{SlotID: 3, LeaderNodeID: 2, LeaderTerm: 5, ConfigEpoch: 2, RouteRevision: 42}
		// Realistic 6-fact group message permission cohort reply:
		// 1 Channel + 1 UserSendPolicy + 4 Subscriber/HasAny facts.
		reply := sendPermissionReply{
			Format: 1,
			Groups: []sendPermissionGroupReply{
				{
					Fence:  fence,
					Status: "ok",
					Results: []sendPermissionValue{
						{
							Kind:  PermissionMetadataReadChannel,
							Index: 0,
							Fact: metadb.PermissionFact{
								Found: true,
								Channel: metadb.Channel{
									ChannelID:                 "group-bench-0042",
									ChannelType:               2,
									SubscriberMutationVersion: 1,
									SubscriberCount:           4,
								},
							},
						},
						{
							Kind:  PermissionMetadataReadUserSendPolicy,
							Index: 1,
							Fact: metadb.PermissionFact{
								Found:      true,
								UserPolicy: metadb.SendBanResult{Status: "ok"},
							},
						},
						{Kind: PermissionMetadataReadSubscriberContains, Index: 2, Fact: metadb.PermissionFact{Value: true}},
						{Kind: PermissionMetadataReadSubscriberContains, Index: 3, Fact: metadb.PermissionFact{Value: false}},
						{Kind: PermissionMetadataReadSubscriberHasAny, Index: 4, Fact: metadb.PermissionFact{Value: false}},
						{Kind: PermissionMetadataReadSubscriberContains, Index: 5, Fact: metadb.PermissionFact{Value: false}},
					},
				},
			},
		}

		verboseRaw, err := json.Marshal(reply)
		if err != nil {
			t.Fatalf("json.Marshal(reply): %v", err)
		}
		compactRaw, err := encodeSendPermissionReplyJSON(reply)
		if err != nil {
			t.Fatalf("encodeSendPermissionReplyJSON(reply): %v", err)
		}
		ratio := float64(len(compactRaw)) / float64(len(verboseRaw))
		if ratio >= 0.35 {
			t.Fatalf("compact reply wire ratio = %.3f (%d / %d bytes), want < 0.35 (>= 65%% reduction)\ncompact=%s",
				ratio, len(compactRaw), len(verboseRaw), compactRaw)
		}

		est := estimateSendPermissionReplyJSONBytes(reply)
		if est < len(compactRaw) {
			t.Fatalf("estimateSendPermissionReplyJSONBytes = %d < actual compact len %d", est, len(compactRaw))
		}
		if est > len(verboseRaw) {
			t.Fatalf("estimateSendPermissionReplyJSONBytes = %d > verbose len %d (not tightened)", est, len(verboseRaw))
		}

		var out sendPermissionReply
		var groupsDst []sendPermissionGroupReply
		var valuesDst []sendPermissionValue
		for i := 0; i < 4; i++ {
			groupsDst, valuesDst, err = decodeSendPermissionReplyJSONInto(compactRaw, &out, groupsDst, valuesDst)
			if err != nil {
				t.Fatalf("warmup decode %d: %v", i, err)
			}
		}
		allocs := testing.AllocsPerRun(50, func() {
			var decErr error
			groupsDst, valuesDst, decErr = decodeSendPermissionReplyJSONInto(compactRaw, &out, groupsDst, valuesDst)
			if decErr != nil {
				t.Fatalf("decodeSendPermissionReplyJSONInto: %v", decErr)
			}
		})
		if allocs != 0 {
			t.Fatalf("warm compact decodeSendPermissionReplyJSONInto allocs/op = %.2f, want 0", allocs)
		}
	})

	t.Run("oversized_payload_still_rejected", func(t *testing.T) {
		huge := sendPermissionReply{
			Format: 1,
			Error:  strings.Repeat("x", sendPermissionMaxBytes+1),
		}
		if _, err := encodeSendPermissionReplyJSON(huge); !errors.Is(err, metadb.ErrInvalidArgument) {
			t.Fatalf("oversized reply err = %v, want ErrInvalidArgument", err)
		}
		hugeReq := sendPermissionRequest{
			Format: 1,
			Groups: []sendPermissionGroup{{
				Reads: []sendPermissionRead{{
					Read: PermissionMetadataRead{
						Kind: PermissionMetadataReadUserSendPolicy,
						UID:  strings.Repeat("u", sendPermissionMaxBytes+1),
					},
				}},
			}},
		}
		if _, err := encodeSendPermissionRequestJSON(hugeReq); !errors.Is(err, metadb.ErrInvalidArgument) {
			t.Fatalf("oversized req err = %v, want ErrInvalidArgument", err)
		}
	})
}
