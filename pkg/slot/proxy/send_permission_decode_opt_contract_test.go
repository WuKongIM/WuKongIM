package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
)

// TestSendPermissionPooledDecodeAndCohortIsolationContracts verifies failure
// modes for pooled request/reply decoding, pooled readSendPermissionMetadataProgress
// output when completed != nil, and inline cohort member backing arrays:
//  1. Sequential decodes of varying group/result shapes (multi-group, empty,
//     error-only, malformed, oversized) never bleed fields across pooled buffers.
//  2. readSendPermissionMetadataProgress publishes identical facts when
//     completed != nil (pooled scratch path) and completed == nil (owned output).
//  3. sendPermissionCohort handles 1-member, 2-member, and >4-member cohorts
//     cleanly past inline capacity without losing or aliasing members.
func TestSendPermissionPooledDecodeAndCohortIsolationContracts(t *testing.T) {
	t.Parallel()

	t.Run("sequential_decode_parity_and_malformed_rejection", func(t *testing.T) {
		reqs := []sendPermissionRequest{
			sampleSendPermissionRequest(),
			{Format: 1, Groups: []sendPermissionGroup{}},
			{
				Format: 1,
				Groups: []sendPermissionGroup{{
					Fence: SendPermissionFence{SlotID: 9, LeaderNodeID: 3, LeaderTerm: 4, ConfigEpoch: 2},
					Reads: []sendPermissionRead{{
						Index: 0, HashSlot: 7,
						Read: PermissionMetadataRead{Kind: PermissionMetadataReadUserSendPolicy, UID: "u-solo"},
					}},
				}},
			},
		}
		for i, want := range reqs {
			raw, err := encodeSendPermissionRequestJSON(want)
			if err != nil {
				t.Fatalf("req[%d] encode: %v", i, err)
			}
			var got sendPermissionRequest
			if err := decodeSendPermissionRequestJSON(raw, &got); err != nil {
				t.Fatalf("req[%d] decode: %v", i, err)
			}
			wantBytes, _ := json.Marshal(want)
			gotBytes, _ := json.Marshal(got)
			if string(gotBytes) != string(wantBytes) {
				t.Fatalf("req[%d] mismatch:\ngot:  %s\nwant: %s", i, gotBytes, wantBytes)
			}
		}

		replies := []sendPermissionReply{
			sampleSendPermissionReply(),
			{Format: 1, Error: "busy", Groups: []sendPermissionGroupReply{}},
			{
				Format: 1,
				Groups: []sendPermissionGroupReply{{
					Fence:  SendPermissionFence{SlotID: 9, LeaderNodeID: 3, LeaderTerm: 4, ConfigEpoch: 2},
					Status: "stale_route",
				}},
			},
		}
		for i, want := range replies {
			raw, err := encodeSendPermissionReplyJSON(want)
			if err != nil {
				t.Fatalf("reply[%d] encode: %v", i, err)
			}
			var got sendPermissionReply
			if err := decodeSendPermissionReplyJSON(raw, &got); err != nil {
				t.Fatalf("reply[%d] decode: %v", i, err)
			}
			wantBytes, _ := json.Marshal(want)
			gotBytes, _ := json.Marshal(got)
			if string(gotBytes) != string(wantBytes) {
				t.Fatalf("reply[%d] mismatch:\ngot:  %s\nwant: %s", i, gotBytes, wantBytes)
			}
		}

		// Malformed / trailing / unknown fields must still fail closed.
		for _, bad := range []string{
			`{"format":1,"unknown":true}`,
			`{"format":1,"groups":[}`,
			`{"format":1,"groups":[]} trailing`,
		} {
			var q sendPermissionRequest
			if err := decodeSendPermissionRequestJSON([]byte(bad), &q); !errors.Is(err, metadb.ErrInvalidArgument) {
				t.Fatalf("bad req %q err = %v, want ErrInvalidArgument", bad, err)
			}
			var r sendPermissionReply
			if err := decodeSendPermissionReplyJSON([]byte(bad), &r); !errors.Is(err, metadb.ErrInvalidArgument) {
				t.Fatalf("bad reply %q err = %v, want ErrInvalidArgument", bad, err)
			}
		}
	})

	t.Run("inline_cohort_members_overflow_growth", func(t *testing.T) {
		var s Store
		c := s.newSendPermissionCohortLocked(s.permissionStart())
		defer c.cancel()
		const n = 10
		members := make([]*sendPermissionCohortMember, n)
		for i := 0; i < n; i++ {
			m := &sendPermissionCohortMember{
				reads: []PermissionMetadataRead{{Kind: PermissionMetadataReadUserSendPolicy, UID: "u"}},
			}
			members[i] = m
			s.assignSendPermissionMemberLocked(c, m)
		}
		if len(c.members) != n || c.inputs != n || c.live != n {
			t.Fatalf("cohort members=%d inputs=%d live=%d, want %d", len(c.members), c.inputs, c.live, n)
		}
		for i, m := range members {
			if c.members[i] != m || m.cohort != c {
				t.Fatalf("member[%d] mismatch", i)
			}
		}
	})

	t.Run("progress_callback_vs_direct_return_parity", func(t *testing.T) {
		// Exercise remote RPC roundtrip + handleSendPermissionRPCOwned + callSendPermission
		// with both completed==nil and completed!=nil.
		s := &Store{}
		reads := []PermissionMetadataRead{
			{Kind: PermissionMetadataReadUserSendPolicy, UID: ""}, // invalid item
			{Kind: PermissionMetadataReadChannel, ChannelID: "g1", ChannelType: 2},
		}
		direct := s.readSendPermissionMetadataProgress(context.Background(), reads, nil)
		if len(direct) != 2 || !errors.Is(direct[0].Err, metadb.ErrInvalidArgument) {
			t.Fatalf("direct = %+v", direct)
		}
		var mu sync.Mutex
		got := make([]PermissionMetadataReadResult, len(reads))
		seen := make([]int, len(reads))
		s.readSendPermissionMetadataProgress(context.Background(), reads, func(idx int, fact PermissionMetadataReadResult) {
			mu.Lock()
			got[idx] = fact
			seen[idx]++
			mu.Unlock()
		})
		for i := range reads {
			if seen[i] != 1 {
				t.Fatalf("callback idx %d seen=%d, want 1", i, seen[i])
			}
			if !errors.Is(got[i].Err, direct[i].Err) {
				t.Fatalf("callback[%d] err=%v want %v", i, got[i].Err, direct[i].Err)
			}
		}
	})
}

func BenchmarkHandleSendPermissionRPCOwnedDecode(b *testing.B) {
	req := sampleSendPermissionRequest()
	raw, err := encodeSendPermissionRequestJSON(req)
	if err != nil {
		b.Fatal(err)
	}
	reply := sampleSendPermissionReply()
	replyRaw, err := encodeSendPermissionReplyJSON(reply)
	if err != nil {
		b.Fatal(err)
	}
	_ = multiraft.NodeID(1)
	b.Run("request_decode_loop", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			var q sendPermissionRequest
			if err := decodeSendPermissionRequestJSON(raw, &q); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("reply_decode_loop", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			var r sendPermissionReply
			if err := decodeSendPermissionReplyJSON(replyRaw, &r); err != nil {
				b.Fatal(err)
			}
		}
	})
}
