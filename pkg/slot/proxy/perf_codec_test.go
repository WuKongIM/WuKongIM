package proxy

import (
	"fmt"
	"slices"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
)

func TestRuntimeMetaReadStringMatchAndPackedUint64s(t *testing.T) {
	// String match reuses expected string when identical and allocates when different.
	raw := runtimeMetaAppendString(nil, "group_000123")
	got, next, err := runtimeMetaReadStringMatch(raw, 0, "group_000123")
	if err != nil || next != len(raw) || got != "group_000123" {
		t.Fatalf("runtimeMetaReadStringMatch(same) = (%q, %d, %v)", got, next, err)
	}
	diff, next, err := runtimeMetaReadStringMatch(raw, 0, "group_other")
	if err != nil || next != len(raw) || diff != "group_000123" {
		t.Fatalf("runtimeMetaReadStringMatch(diff) = (%q, %d, %v)", diff, next, err)
	}
	if _, _, err := runtimeMetaReadStringMatch(raw[:len(raw)-2], 0, "group_000123"); err == nil {
		t.Fatal("expected short string error")
	}

	// Packed runtime meta decode preserves full-slice isolation between Replicas and ISR.
	opts := runtimeMetaEncodeOptions{includeWriteFence: true, includeRouteGeneration: true}
	encoded := runtimeMetaAppendMeta(nil, metadb.ChannelRuntimeMeta{
		ChannelID:       "group_000123",
		ChannelType:     2,
		ChannelEpoch:    2,
		LeaderEpoch:     3,
		RouteGeneration: 4,
		Leader:          1,
		Replicas:        []uint64{3, 1, 2},
		ISR:             []uint64{1, 2, 3},
		MinISR:          2,
		Status:          1,
	}, opts)
	decoded, next, err := runtimeMetaReadMetaExpected(encoded, 0, opts, "group_000123")
	if err != nil || next != len(encoded) {
		t.Fatalf("runtimeMetaReadMetaExpected = (%+v, %d, %v)", decoded, next, err)
	}
	if !slices.Equal(decoded.Replicas, []uint64{1, 2, 3}) || !slices.Equal(decoded.ISR, []uint64{1, 2, 3}) {
		t.Fatalf("decoded rosters = %v / %v", decoded.Replicas, decoded.ISR)
	}
	decoded.Replicas[0] = 99
	decoded.Replicas = append(decoded.Replicas, 100)
	if !slices.Equal(decoded.ISR, []uint64{1, 2, 3}) {
		t.Fatalf("mutating/appending decoded Replicas corrupted ISR: %v", decoded.ISR)
	}
}

func TestNodePermissionBatchDecodeWithHintsMatchesStandalone(t *testing.T) {
	const groups = 8
	const perGroup = 10
	reads := make([]PermissionMetadataRead, 0, groups*perGroup)
	slots := make([]permissionSlotSlice, groups)
	resp := nodePermissionBatchRPCResponse{Groups: make([]nodePermissionBatchSlotReply, groups)}
	for g := 0; g < groups; g++ {
		idxs := make([]int, perGroup)
		slotRes := make([]PermissionMetadataReadResult, perGroup)
		for j := 0; j < perGroup; j++ {
			cid := fmt.Sprintf("group_%03d_%02d", g, j)
			idx := len(reads)
			reads = append(reads, PermissionMetadataRead{
				Kind:        PermissionMetadataReadConversation,
				ChannelID:   cid,
				ChannelType: 2,
			})
			idxs[j] = idx
			rm := metadb.NormalizeChannelRuntimeMeta(metadb.ChannelRuntimeMeta{
				ChannelID:       cid,
				ChannelType:     2,
				ChannelEpoch:    1,
				LeaderEpoch:     2,
				RouteGeneration: 3,
				Leader:          1,
				Replicas:        []uint64{1, 2, 3},
				ISR:             []uint64{1, 2, 3},
				MinISR:          2,
				Status:          1,
			})
			slotRes[j] = PermissionMetadataReadResult{
				Found:   true,
				Channel: metadb.Channel{ChannelID: cid, ChannelType: 2, Large: 1},
				Runtime: &rm,
			}
		}
		slots[g] = permissionSlotSlice{slotID: multiraft.SlotID(g + 1), indices: idxs}
		resp.Groups[g] = nodePermissionBatchSlotReply{
			SlotID:          uint64(g + 1),
			Status:          rpcStatusOK,
			RuntimeIncluded: true,
			Results:         slotRes,
		}
	}

	wire, err := encodeNodePermissionBatchRPCResponse(resp)
	if err != nil {
		t.Fatalf("encodeNodePermissionBatchRPCResponse: %v", err)
	}
	plain, err := decodeNodePermissionBatchRPCResponse(wire)
	if err != nil {
		t.Fatalf("decodeNodePermissionBatchRPCResponse: %v", err)
	}
	hinted, err := decodeNodePermissionBatchRPCResponseWithHints(wire, reads, slots)
	if err != nil {
		t.Fatalf("decodeNodePermissionBatchRPCResponseWithHints: %v", err)
	}
	if len(plain.Groups) != len(hinted.Groups) {
		t.Fatalf("group count mismatch: %d vs %d", len(plain.Groups), len(hinted.Groups))
	}
	for g := range plain.Groups {
		if len(plain.Groups[g].Results) != len(hinted.Groups[g].Results) {
			t.Fatalf("group %d len mismatch", g)
		}
		for j := range plain.Groups[g].Results {
			a, b := plain.Groups[g].Results[j], hinted.Groups[g].Results[j]
			if a.Found != b.Found || a.Channel != b.Channel || a.Value != b.Value || (a.Runtime == nil) != (b.Runtime == nil) {
				t.Fatalf("group %d item %d mismatch: %+v vs %+v", g, j, a, b)
			}
			if a.Runtime != nil && (!slices.Equal(a.Runtime.Replicas, b.Runtime.Replicas) || !slices.Equal(a.Runtime.ISR, b.Runtime.ISR) || a.Runtime.ChannelID != b.Runtime.ChannelID) {
				t.Fatalf("group %d item %d runtime mismatch: %+v vs %+v", g, j, *a.Runtime, *b.Runtime)
			}
		}
	}
}

func BenchmarkDecodeNodePermissionBatchRPCResponse80(b *testing.B) {
	const groups = 8
	const perGroup = 10
	reads := make([]PermissionMetadataRead, 0, groups*perGroup)
	slots := make([]permissionSlotSlice, groups)
	resp := nodePermissionBatchRPCResponse{Groups: make([]nodePermissionBatchSlotReply, groups)}
	for g := 0; g < groups; g++ {
		idxs := make([]int, perGroup)
		slotRes := make([]PermissionMetadataReadResult, perGroup)
		for j := 0; j < perGroup; j++ {
			cid := fmt.Sprintf("group_%03d_%02d", g, j)
			idx := len(reads)
			reads = append(reads, PermissionMetadataRead{
				Kind:        PermissionMetadataReadConversation,
				ChannelID:   cid,
				ChannelType: 2,
			})
			idxs[j] = idx
			rm := metadb.NormalizeChannelRuntimeMeta(metadb.ChannelRuntimeMeta{
				ChannelID:       cid,
				ChannelType:     2,
				ChannelEpoch:    1,
				LeaderEpoch:     2,
				RouteGeneration: 3,
				Leader:          1,
				Replicas:        []uint64{1, 2, 3},
				ISR:             []uint64{1, 2, 3},
				MinISR:          2,
				Status:          1,
			})
			slotRes[j] = PermissionMetadataReadResult{
				Found:   true,
				Channel: metadb.Channel{ChannelID: cid, ChannelType: 2},
				Runtime: &rm,
			}
		}
		slots[g] = permissionSlotSlice{slotID: multiraft.SlotID(g + 1), indices: idxs}
		resp.Groups[g] = nodePermissionBatchSlotReply{
			SlotID:          uint64(g + 1),
			Status:          rpcStatusOK,
			RuntimeIncluded: true,
			Results:         slotRes,
		}
	}
	wire, err := encodeNodePermissionBatchRPCResponse(resp)
	if err != nil {
		b.Fatal(err)
	}
	b.Run("Standalone", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := decodeNodePermissionBatchRPCResponse(wire); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("WithHints", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := decodeNodePermissionBatchRPCResponseWithHints(wire, reads, slots); err != nil {
				b.Fatal(err)
			}
		}
	})
}
