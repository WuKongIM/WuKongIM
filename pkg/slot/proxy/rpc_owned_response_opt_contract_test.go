package proxy

import (
	"bytes"
	"fmt"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

// TestSlotProxyRPCDecodersDetachFromWireBuffer verifies that decoding Slot
// membership, permission, runtime-meta, and message-update RPC responses never
// aliases the inbound wire slice, so releasing pooled transport buffers
// immediately after decode is 100% safe.
func TestSlotProxyRPCDecodersDetachFromWireBuffer(t *testing.T) {
	t.Run("membership_list_detached", func(t *testing.T) {
		rows := make([]metadb.UserChannelMembership, 200)
		for i := range rows {
			rows[i] = metadb.UserChannelMembership{
				UID:                          "qps-user-0",
				ChannelID:                    fmt.Sprintf("qps-0-%d", i),
				ChannelType:                  2,
				JoinSeq:                      1,
				ReadSeq:                      2,
				ActivatedAt:                  1765412345 - int64(i),
				ConversationHiddenThroughSeq: uint64(i % 2),
			}
		}
		wire, err := encodeMembershipRPCResponse(membershipRPCResponse{
			Status:         rpcStatusOK,
			Memberships:    rows,
			OrdinaryCursor: metadb.UserChannelMembershipCursor{ActivatedAt: 1765412000, ChannelID: "qps-0-199", ChannelType: 2},
			Done:           false,
		})
		if err != nil {
			t.Fatalf("encodeMembershipRPCResponse: %v", err)
		}
		wireCopy := append([]byte(nil), wire...)
		got, err := decodeMembershipRPCResponseWithHint(wireCopy, "qps-user-0")
		if err != nil {
			t.Fatalf("decodeMembershipRPCResponseWithHint: %v", err)
		}
		for i := range wireCopy {
			wireCopy[i] = 0xfe
		}
		if len(got.Memberships) != len(rows) || got.OrdinaryCursor.ChannelID != "qps-0-199" {
			t.Fatalf("unexpected decoded membership response: len=%d cursor=%+v", len(got.Memberships), got.OrdinaryCursor)
		}
		for i, want := range rows {
			if got.Memberships[i] != want {
				t.Fatalf("membership[%d] = %+v, want %+v", i, got.Memberships[i], want)
			}
		}
	})

	t.Run("node_permission_batch_detached", func(t *testing.T) {
		results := make([]PermissionMetadataReadResult, 64)
		for i := range results {
			rt := metadb.ChannelRuntimeMeta{
				ChannelID:         fmt.Sprintf("qps-0-%d", i),
				ChannelType:       2,
				Leader:            2,
				Replicas:          []uint64{1, 2, 3},
				ISR:               []uint64{1, 2, 3},
				MinISR:            2,
				ChannelEpoch:      7,
				LeaderEpoch:       3,
				WriteFenceToken:   fmt.Sprintf("tok-%d", i),
				WriteFenceVersion: 1,
			}
			results[i] = PermissionMetadataReadResult{
				Found: true,
				Channel: metadb.Channel{
					ChannelID:   rt.ChannelID,
					ChannelType: 2,
				},
				Runtime: &rt,
			}
		}
		wire, err := encodeNodePermissionBatchRPCResponse(nodePermissionBatchRPCResponse{
			Groups: []nodePermissionBatchSlotReply{{
				SlotID:          1,
				Status:          rpcStatusOK,
				RuntimeIncluded: true,
				Results:         results,
			}},
		})
		if err != nil {
			t.Fatalf("encodeNodePermissionBatchRPCResponse: %v", err)
		}
		wireCopy := append([]byte(nil), wire...)
		got, err := decodeNodePermissionBatchRPCResponse(wireCopy)
		if err != nil {
			t.Fatalf("decodeNodePermissionBatchRPCResponse: %v", err)
		}
		for i := range wireCopy {
			wireCopy[i] = 0xfd
		}
		if len(got.Groups) != 1 || len(got.Groups[0].Results) != len(results) {
			t.Fatalf("unexpected permission batch reply: %+v", got)
		}
		for i, want := range results {
			g := got.Groups[0].Results[i]
			if g.Channel.ChannelID != want.Channel.ChannelID || g.Runtime == nil || g.Runtime.ChannelID != want.Runtime.ChannelID || g.Runtime.WriteFenceToken != want.Runtime.WriteFenceToken {
				t.Fatalf("perm[%d] = %+v, want %+v", i, g, want)
			}
		}
	})

	t.Run("node_runtime_meta_batch_detached", func(t *testing.T) {
		metas := make([]*metadb.ChannelRuntimeMeta, 64)
		for i := range metas {
			metas[i] = &metadb.ChannelRuntimeMeta{
				ChannelID:       fmt.Sprintf("qps-0-%d", i),
				ChannelType:     2,
				Leader:          2,
				Replicas:        []uint64{1, 2, 3},
				ISR:             []uint64{1, 2, 3},
				MinISR:          2,
				WriteFenceToken: fmt.Sprintf("fence-%d", i),
			}
		}
		wire, err := encodeNodeRuntimeMetaBatchRPCResponse(nodeRuntimeMetaBatchRPCResponse{
			Groups: []nodeRuntimeMetaBatchSlotReply{{
				SlotID: 2,
				Status: rpcStatusOK,
				Metas:  metas,
			}},
		})
		if err != nil {
			t.Fatalf("encodeNodeRuntimeMetaBatchRPCResponse: %v", err)
		}
		wireCopy := append([]byte(nil), wire...)
		got, err := decodeNodeRuntimeMetaBatchRPCResponse(wireCopy)
		if err != nil {
			t.Fatalf("decodeNodeRuntimeMetaBatchRPCResponse: %v", err)
		}
		for i := range wireCopy {
			wireCopy[i] = 0xfc
		}
		if len(got.Groups) != 1 || len(got.Groups[0].Metas) != len(metas) {
			t.Fatalf("unexpected runtime meta batch reply")
		}
		for i, want := range metas {
			g := got.Groups[0].Metas[i]
			if g == nil || g.ChannelID != want.ChannelID || g.WriteFenceToken != want.WriteFenceToken {
				t.Fatalf("meta[%d] = %+v, want %+v", i, g, want)
			}
		}
	})

	t.Run("node_message_updates_detached", func(t *testing.T) {
		pages := []metadb.MessageUpdatePage{
			{
				Updates: []metadb.MessageUpdate{{
					MessageID:   1001,
					Version:     2,
					UpdatedAtMS: 1765412345678,
					Payload:     bytes.Repeat([]byte("e"), 512),
				}},
			},
			{},
		}
		wire, err := encodeNodeMessageUpdateRPCResponse(nodeMessageUpdateRPCResponse{
			Groups: []nodeMessageUpdateSlotReply{{
				SlotID: 3,
				Status: rpcStatusOK,
				Pages:  pages,
			}},
		})
		if err != nil {
			t.Fatalf("encodeNodeMessageUpdateRPCResponse: %v", err)
		}
		wireCopy := append([]byte(nil), wire...)
		got, err := decodeNodeMessageUpdateRPCResponse(wireCopy)
		if err != nil {
			t.Fatalf("decodeNodeMessageUpdateRPCResponse: %v", err)
		}
		for i := range wireCopy {
			wireCopy[i] = 0xfb
		}
		if len(got.Groups) != 1 || len(got.Groups[0].Pages) != 2 || !bytes.Equal(got.Groups[0].Pages[0].Updates[0].Payload, pages[0].Updates[0].Payload) {
			t.Fatalf("unexpected message update batch reply: %+v", got)
		}
	})
}
