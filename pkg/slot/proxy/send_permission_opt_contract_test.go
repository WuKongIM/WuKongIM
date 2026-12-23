package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

func sampleSendPermissionRequest() sendPermissionRequest {
	return sendPermissionRequest{
		Format: 1,
		Groups: []sendPermissionGroup{
			{
				Fence: SendPermissionFence{
					SlotID:        7,
					LeaderNodeID:  2,
					LeaderTerm:    11,
					ConfigEpoch:   3,
					RouteRevision: 42,
				},
				Reads: []sendPermissionRead{
					{
						Index:    0,
						HashSlot: 19,
						Read: PermissionMetadataRead{
							Kind:        PermissionMetadataReadUserSendPolicy,
							ChannelID:   "",
							ChannelType: 0,
							UID:         "u-1<&>\"\\\n\t\u2028\u2029",
						},
					},
					{
						Index:    1,
						HashSlot: 20,
						Read: PermissionMetadataRead{
							Kind:        PermissionMetadataReadChannel,
							ChannelID:   "g-alpha/123",
							ChannelType: 2,
							UID:         "",
						},
					},
					{
						Index:    2,
						HashSlot: 20,
						Read: PermissionMetadataRead{
							Kind:        PermissionMetadataReadAgentGroupMember,
							ChannelID:   "ag-12",
							ChannelType: metadb.ChannelTypeAgentGroup,
							UID:         "agent-a",
						},
					},
				},
			},
			{
				Fence: SendPermissionFence{
					SlotID:        8,
					LeaderNodeID:  2,
					LeaderTerm:    12,
					ConfigEpoch:   3,
					RouteRevision: 42,
				},
				Reads: []sendPermissionRead{
					{
						Index:    3,
						HashSlot: 128,
						Read: PermissionMetadataRead{
							Kind:        PermissionMetadataReadSubscriberHasAny,
							ChannelID:   "__wk_internal_memberlist__/allow/2/Zy1hbHBoYQ",
							ChannelType: 2,
							UID:         "",
						},
					},
				},
			},
		},
	}
}

func sampleSendPermissionReply() sendPermissionReply {
	return sendPermissionReply{
		Format: 1,
		Groups: []sendPermissionGroupReply{
			{
				Fence: SendPermissionFence{
					SlotID:        7,
					LeaderNodeID:  2,
					LeaderTerm:    11,
					ConfigEpoch:   3,
					RouteRevision: 42,
				},
				Status: "ok",
				Results: []sendPermissionValue{
					{
						Kind:  PermissionMetadataReadUserSendPolicy,
						Index: 0,
						Fact: metadb.PermissionFact{
							Found: true,
							UserPolicy: metadb.SendBanResult{
								Status:   "ok",
								SendBan:  1,
								Version:  9,
								Previous: &metadb.SendBanPolicy{SendBan: 0, Version: 8},
							},
						},
					},
					{
						Kind:  PermissionMetadataReadChannel,
						Index: 1,
						Fact: metadb.PermissionFact{
							Found: true,
							PersonDirectoryFence: metadb.PersonDirectoryAppendFence{
								ChannelEpoch:        5,
								LeaderEpoch:         6,
								RouteGeneration:     7,
								DirectoryGeneration: 8,
							},
							Channel: metadb.Channel{
								ChannelID:                     "u1@u2<&>\"\\\n\u2028",
								ChannelType:                   1,
								Ban:                           0,
								Disband:                       0,
								SendBan:                       0,
								SendBanVersion:                3,
								AllowStranger:                 1,
								Large:                         0,
								SubscriberMutationVersion:     14,
								SubscriberCount:               2,
								DirectoryProjectionState:      metadb.DirectoryProjectionReady,
								DirectoryProjectionGeneration: 8,
							},
						},
					},
					{
						Kind:  PermissionMetadataReadAgentGroupMember,
						Index: 2,
						Fact: metadb.PermissionFact{
							Found: true,
							AgentMember: metadb.AgentGroupMember{
								ChannelID:   "ag-12",
								ChannelType: metadb.ChannelTypeAgentGroup,
								UID:         "agent-a",
								ActorKind:   1,
								WakeMode:    1,
								ReadOnly:    true,
								AttrVersion: 4,
								UpdatedAt:   1700000000123,
							},
						},
					},
				},
			},
			{
				Fence: SendPermissionFence{
					SlotID:        8,
					LeaderNodeID:  2,
					LeaderTerm:    12,
					ConfigEpoch:   3,
					RouteRevision: 42,
				},
				Status: "ok",
				Results: []sendPermissionValue{
					{
						Kind:  PermissionMetadataReadSubscriberHasAny,
						Index: 3,
						Fact: metadb.PermissionFact{
							Found: true,
							Value: true,
						},
					},
				},
			},
		},
	}
}

func TestSendPermissionJSONStrictDecodeFailureModes(t *testing.T) {
	t.Parallel()

	badRequests := []struct {
		name string
		raw  string
	}{
		{"empty", ``},
		{"truncated", `{"format":1,"groups":[`},
		{"unknown_top_field", `{"format":1,"groups":[],"extra":1}`},
		{"unknown_group_field", `{"format":1,"groups":[{"Fence":{},"Reads":[],"bogus":true}]}`},
		{"unknown_fence_field", `{"format":1,"groups":[{"Fence":{"SlotID":1,"Nope":2},"Reads":[]}]}`},
		{"unknown_read_field", `{"format":1,"groups":[{"Fence":{},"Reads":[{"Index":0,"HashSlot":1,"Read":{},"X":1}]}]}`},
		{"unknown_meta_read_field", `{"format":1,"groups":[{"Fence":{},"Reads":[{"Index":0,"HashSlot":1,"Read":{"Kind":1,"Extra":"x"}}]}]}`},
		{"trailing_token", `{"format":1,"groups":[]} {"format":1}`},
		{"trailing_garbage", `{"format":1,"groups":[]}x`},
		{"wrong_format_type", `{"format":"1","groups":[]}`},
		{"negative_uint64", `{"format":1,"groups":[{"Fence":{"SlotID":-1},"Reads":[]}]}`},
		{"overflow_uint16", `{"format":1,"groups":[{"Fence":{},"Reads":[{"Index":0,"HashSlot":70000,"Read":{}}]}]}`},
		{"overflow_uint8", `{"format":1,"groups":[{"Fence":{},"Reads":[{"Index":0,"HashSlot":1,"Read":{"Kind":256}}]}]}`},
		{"oversized", `{"format":1,"groups":[]}` + strings.Repeat(" ", sendPermissionMaxBytes)},
	}
	for _, tc := range badRequests {
		t.Run("req_"+tc.name, func(t *testing.T) {
			var q sendPermissionRequest
			err := decodeSendPermissionJSON([]byte(tc.raw), &q)
			if !errors.Is(err, metadb.ErrInvalidArgument) {
				t.Fatalf("expected ErrInvalidArgument for %s, got %v", tc.name, err)
			}
		})
	}

	badReplies := []struct {
		name string
		raw  string
	}{
		{"empty", ``},
		{"unknown_top", `{"format":1,"groups":[],"unknown":1}`},
		{"unknown_group", `{"format":1,"groups":[{"Fence":{},"Status":"ok","Results":[],"unknown":1}]}`},
		{"unknown_value", `{"format":1,"groups":[{"Fence":{},"Status":"ok","Results":[{"Kind":1,"Index":0,"Fact":{},"unknown":1}]}]}`},
		{"unknown_fact", `{"format":1,"groups":[{"Fence":{},"Status":"ok","Results":[{"Kind":1,"Index":0,"Fact":{"Unknown":true}}]}]}`},
		{"unknown_channel", `{"format":1,"groups":[{"Fence":{},"Status":"ok","Results":[{"Kind":1,"Index":0,"Fact":{"Channel":{"Unknown":1}}}]}]}`},
		{"unknown_user_policy", `{"format":1,"groups":[{"Fence":{},"Status":"ok","Results":[{"Kind":1,"Index":0,"Fact":{"UserPolicy":{"unknown":1}}}]}]}`},
		{"unknown_agent_member", `{"format":1,"groups":[{"Fence":{},"Status":"ok","Results":[{"Kind":1,"Index":0,"Fact":{"AgentMember":{"unknown":1}}}]}]}`},
		{"trailing_token", `{"format":1,"groups":[]} 123`},
		{"wrong_bool_type", `{"format":1,"groups":[{"Fence":{},"Status":"ok","Results":[{"Kind":1,"Index":0,"Fact":{"Found":"true"}}]}]}`},
	}
	for _, tc := range badReplies {
		t.Run("reply_"+tc.name, func(t *testing.T) {
			var r sendPermissionReply
			err := decodeSendPermissionJSON([]byte(tc.raw), &r)
			if !errors.Is(err, metadb.ErrInvalidArgument) {
				t.Fatalf("expected ErrInvalidArgument for %s, got %v", tc.name, err)
			}
		})
	}
}

func TestSendPermissionJSONRoundTripParity(t *testing.T) {
	t.Parallel()

	req := sampleSendPermissionRequest()
	rawReq, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("json.Marshal(req): %v", err)
	}
	fastReq, err := encodeSendPermissionRequestJSON(req)
	if err != nil {
		t.Fatalf("encodeSendPermissionRequestJSON: %v", err)
	}
	var stdReq sendPermissionRequest
	if err := decodeSendPermissionStrictStdlibJSON(fastReq, &stdReq); err != nil {
		t.Fatalf("stdlib decode req: %v", err)
	}
	rawStdReq, err := json.Marshal(stdReq)
	if err != nil {
		t.Fatalf("json.Marshal(stdReq): %v", err)
	}
	if !bytes.Equal(rawReq, rawStdReq) {
		t.Fatalf("stdlib request roundtrip mismatch:\ngot:  %s\nwant: %s", rawStdReq, rawReq)
	}
	var gotReq sendPermissionRequest
	if err := decodeSendPermissionJSON(fastReq, &gotReq); err != nil {
		t.Fatalf("decode req: %v", err)
	}
	rawReq2, err := json.Marshal(gotReq)
	if err != nil {
		t.Fatalf("json.Marshal(gotReq): %v", err)
	}
	if !bytes.Equal(rawReq, rawReq2) {
		t.Fatalf("request roundtrip mismatch:\ngot:  %s\nwant: %s", rawReq2, rawReq)
	}

	// Test both full reply and empty/error reply with omitted zero structs.
	for _, reply := range []sendPermissionReply{
		sampleSendPermissionReply(),
		{Format: 1, Error: "busy", Groups: []sendPermissionGroupReply{}},
		{Format: 1, Groups: nil},
	} {
		rawReply, err := json.Marshal(reply)
		if err != nil {
			t.Fatalf("json.Marshal(reply): %v", err)
		}
		fastReply, err := encodeSendPermissionReplyJSON(reply)
		if err != nil {
			t.Fatalf("encodeSendPermissionReplyJSON: %v", err)
		}
		var stdReply sendPermissionReply
		if err := decodeSendPermissionStrictStdlibJSON(fastReply, &stdReply); err != nil {
			t.Fatalf("stdlib decode reply: %v", err)
		}
		rawStdReply, err := json.Marshal(stdReply)
		if err != nil {
			t.Fatalf("json.Marshal(stdReply): %v", err)
		}
		if !bytes.Equal(rawReply, rawStdReply) {
			t.Fatalf("stdlib reply roundtrip mismatch:\ngot:  %s\nwant: %s", rawStdReply, rawReply)
		}
		var gotReply sendPermissionReply
		if err := decodeSendPermissionJSON(fastReply, &gotReply); err != nil {
			t.Fatalf("decode reply: %v", err)
		}
		rawReply2, err := json.Marshal(gotReply)
		if err != nil {
			t.Fatalf("json.Marshal(gotReply): %v", err)
		}
		if !bytes.Equal(rawReply, rawReply2) {
			t.Fatalf("reply roundtrip mismatch:\ngot:  %s\nwant: %s", rawReply2, rawReply)
		}
	}
}

func TestReadSendPermissionMetadataProgressInvalidMixedAndMultiGroup(t *testing.T) {
	t.Parallel()

	store := &Store{}
	reads := []PermissionMetadataRead{
		{Kind: PermissionMetadataReadUserSendPolicy, UID: ""}, // invalid
		{Kind: PermissionMetadataReadChannel, ChannelID: "c1", ChannelType: 2},
	}
	res := store.readSendPermissionMetadataProgress(context.Background(), reads, nil)
	if len(res) != 2 || !errors.Is(res[0].Err, metadb.ErrInvalidArgument) {
		t.Fatalf("unexpected nil-cluster results: %+v", res)
	}
}

func BenchmarkSendPermissionJSONCodec(b *testing.B) {
	req := sampleSendPermissionRequest()
	reply := sampleSendPermissionReply()
	reqBytes, err := json.Marshal(req)
	if err != nil {
		b.Fatal(err)
	}
	replyBytes, err := json.Marshal(reply)
	if err != nil {
		b.Fatal(err)
	}

	b.Run("req_encode", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			raw, err := encodeSendPermissionRequestJSON(req)
			if err != nil || len(raw) == 0 {
				b.Fatal(err)
			}
		}
	})
	b.Run("req_decode", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			var q sendPermissionRequest
			if err := decodeSendPermissionJSON(reqBytes, &q); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("reply_encode", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			raw, err := encodeSendPermissionReplyJSON(reply)
			if err != nil || len(raw) == 0 {
				b.Fatal(err)
			}
		}
	})
	b.Run("reply_decode", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			var r sendPermissionReply
			if err := decodeSendPermissionJSON(replyBytes, &r); err != nil {
				b.Fatal(err)
			}
		}
	})
}
