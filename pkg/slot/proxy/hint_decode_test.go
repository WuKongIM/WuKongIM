package proxy

import (
	"reflect"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

func TestDecodeWithHintsParity(t *testing.T) {
	// 1. Permission node batch request UID reuse parity.
	permReq := nodePermissionBatchRPCRequest{
		Groups: []nodePermissionBatchSlotRequest{
			{
				SlotID: 1,
				Reads: []PermissionMetadataRead{
					{Kind: PermissionMetadataReadSubscriberContains, ChannelID: "c1", ChannelType: 2, UID: "user_shared_001"},
					{Kind: PermissionMetadataReadSubscriberContains, ChannelID: "c2", ChannelType: 2, UID: "user_shared_001"},
				},
			},
			{
				SlotID: 2,
				Reads: []PermissionMetadataRead{
					{Kind: PermissionMetadataReadSubscriberContains, ChannelID: "c3", ChannelType: 2, UID: "user_shared_001"},
					{Kind: PermissionMetadataReadSubscriberContains, ChannelID: "c4", ChannelType: 2, UID: "user_other_002"},
				},
			},
		},
	}
	permBody, err := encodeNodePermissionBatchRPCRequest(permReq)
	if err != nil {
		t.Fatalf("encodeNodePermissionBatchRPCRequest: %v", err)
	}
	gotPermReq, err := decodeNodePermissionBatchRPCRequest(permBody)
	if err != nil {
		t.Fatalf("decodeNodePermissionBatchRPCRequest: %v", err)
	}
	if !reflect.DeepEqual(gotPermReq, permReq) {
		t.Fatalf("perm req mismatch:\ngot:  %+v\nwant: %+v", gotPermReq, permReq)
	}

	// 2. Message update node RPC response hint decode parity.
	updReqGroups := []nodeMessageUpdateSlotRequest{
		{
			SlotID: 7,
			Reads: []metadb.MessageUpdateRead{
				{ChannelID: "chan_a", ChannelType: 2},
				{ChannelID: "chan_b", ChannelType: 2},
			},
		},
	}
	updResp := nodeMessageUpdateRPCResponse{
		Groups: []nodeMessageUpdateSlotReply{
			{
				SlotID: 7,
				Status: rpcStatusOK,
				Pages: []metadb.MessageUpdatePage{
					{
						Head: metadb.MessageUpdateHead{
							ChannelID:   "chan_a",
							ChannelType: 2,
							Generation:  "gen_1",
							ReplicaSet:  "1,2,3",
							UpdateSeq:   5,
						},
						Updates: []metadb.MessageUpdate{
							{
								ChannelID:       "chan_a",
								ChannelType:     2,
								MessageID:       101,
								MessageSeq:      1,
								Version:         1,
								UpdateSeq:       5,
								Payload:         []byte("edited"),
								UpdatedAtMS:     123456,
								Pending:         1,
								PendingAfterUID: "u1",
							},
						},
						Through: 5,
					},
					{
						Head: metadb.MessageUpdateHead{
							ChannelID:   "chan_b",
							ChannelType: 2,
							Generation:  "gen_1",
							ReplicaSet:  "1,2,3",
							UpdateSeq:   2,
						},
						Through: 2,
					},
				},
			},
		},
	}
	updBody, err := encodeNodeMessageUpdateRPCResponse(updResp)
	if err != nil {
		t.Fatalf("encodeNodeMessageUpdateRPCResponse: %v", err)
	}
	gotUpdPlain, err := decodeNodeMessageUpdateRPCResponse(updBody)
	if err != nil {
		t.Fatalf("decodeNodeMessageUpdateRPCResponse: %v", err)
	}
	gotUpdHint, err := decodeNodeMessageUpdateRPCResponseWithHints(updBody, updReqGroups)
	if err != nil {
		t.Fatalf("decodeNodeMessageUpdateRPCResponseWithHints: %v", err)
	}
	if !reflect.DeepEqual(gotUpdHint, gotUpdPlain) || !reflect.DeepEqual(gotUpdHint, updResp) {
		t.Fatalf("message update hint decode mismatch:\ngot:  %+v\nwant: %+v", gotUpdHint, updResp)
	}

	// 3. Membership response UID + cursor ChannelID hint decode parity.
	memResp := membershipRPCResponse{
		Status: rpcStatusOK,
		Memberships: []metadb.UserChannelMembership{
			{UID: "u_page_1", ChannelID: "c_01", ChannelType: 2, ActivatedAt: 100},
			{UID: "u_page_1", ChannelID: "c_02", ChannelType: 2, ActivatedAt: 90},
		},
		OrdinaryCursor: metadb.UserChannelMembershipCursor{
			ActivatedAt: 90,
			ChannelID:   "c_02",
			ChannelType: 2,
		},
		Done: false,
	}
	memBody, err := encodeMembershipRPCResponse(memResp)
	if err != nil {
		t.Fatalf("encodeMembershipRPCResponse: %v", err)
	}
	gotMemPlain, err := decodeMembershipRPCResponse(memBody)
	if err != nil {
		t.Fatalf("decodeMembershipRPCResponse: %v", err)
	}
	gotMemHint, err := decodeMembershipRPCResponseWithHint(memBody, "u_page_1")
	if err != nil {
		t.Fatalf("decodeMembershipRPCResponseWithHint: %v", err)
	}
	if !reflect.DeepEqual(gotMemHint, gotMemPlain) {
		t.Fatalf("membership hint decode mismatch:\ngot:  %+v\nwant: %+v", gotMemHint, gotMemPlain)
	}
}
