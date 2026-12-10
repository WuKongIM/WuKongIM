package proxy

import (
	"bytes"
	"fmt"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/stretchr/testify/require"
)

func TestProxyBinaryCodecsNormalizationOwnershipAndFailureModes(t *testing.T) {
	t.Run("runtimeMeta marshal normalizes unsorted/duplicate/zero replicas without mutating caller", func(t *testing.T) {
		origReplicas := []uint64{3, 0, 1, 3, 2}
		origISR := []uint64{2, 2, 0, 1}
		input := runtimeMetaRPCResponse{
			Status:   rpcStatusOK,
			LeaderID: 1,
			Metas: []metadb.ChannelRuntimeMeta{
				{
					ChannelID:       "group-unsorted",
					ChannelType:     2,
					ChannelEpoch:    5,
					LeaderEpoch:     2,
					Replicas:        append([]uint64(nil), origReplicas...),
					ISR:             append([]uint64(nil), origISR...),
					Leader:          1,
					MinISR:          2,
					Status:          1,
					WriteFenceToken: "fence-1",
				},
				{
					ChannelID:    "group-large",
					ChannelType:  2,
					ChannelEpoch: 6,
					LeaderEpoch:  3,
					Replicas:     []uint64{10, 9, 8, 7, 6, 5, 4, 3, 2, 1, 10},
					ISR:          []uint64{9, 7, 5, 3, 1, 0, 5},
					Leader:       1,
					MinISR:       3,
					Status:       1,
				},
			},
		}

		encoded, err := encodeRuntimeMetaRPCResponseBinary(input)
		require.NoError(t, err)
		// Caller slices must never be mutated in place during encoding.
		require.Equal(t, origReplicas, input.Metas[0].Replicas)
		require.Equal(t, origISR, input.Metas[0].ISR)

		wireCopy := bytes.Clone(encoded)
		decoded, err := decodeRuntimeMetaRPCResponseBinary(wireCopy)
		require.NoError(t, err)
		clear(wireCopy)

		require.Equal(t, rpcStatusOK, decoded.Status)
		require.Len(t, decoded.Metas, 2)
		require.Equal(t, []uint64{0, 1, 2, 3}, decoded.Metas[0].Replicas)
		require.Equal(t, []uint64{0, 1, 2}, decoded.Metas[0].ISR)
		require.Equal(t, uint64(5), decoded.Metas[0].RouteGeneration)
		require.Equal(t, []uint64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}, decoded.Metas[1].Replicas)
		require.Equal(t, []uint64{0, 1, 3, 5, 7, 9}, decoded.Metas[1].ISR)

		// Capacity isolation: appending to Replicas must not overwrite ISR or next meta's slices.
		_ = append(decoded.Metas[0].Replicas, 999)
		require.Equal(t, []uint64{0, 1, 2}, decoded.Metas[0].ISR)
		_ = append(decoded.Metas[0].ISR, 888)
		require.Equal(t, []uint64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}, decoded.Metas[1].Replicas)

		// Truncated and trailing-byte payloads must fail closed.
		for cut := 0; cut < len(encoded); cut++ {
			_, decErr := decodeRuntimeMetaRPCResponseBinary(encoded[:cut])
			require.Error(t, decErr, "cut %d", cut)
		}
		_, decErr := decodeRuntimeMetaRPCResponseBinary(append(bytes.Clone(encoded), 0x00))
		require.Error(t, decErr)
	})

	t.Run("subscriber response binary codec ownership and failure modes", func(t *testing.T) {
		uids := make([]string, 64)
		for i := range uids {
			uids[i] = fmt.Sprintf("user-%04d", i)
		}
		resp := subscriberRPCResponse{
			Status:     rpcStatusOK,
			LeaderID:   2,
			UIDs:       uids,
			NextCursor: "user-0063",
			Done:       false,
			Contains:   true,
			HasAny:     true,
		}
		encoded, err := encodeSubscriberRPCResponseBinary(resp)
		require.NoError(t, err)
		wireCopy := bytes.Clone(encoded)
		decoded, err := decodeSubscriberRPCResponseBinary(wireCopy)
		require.NoError(t, err)
		clear(wireCopy)
		require.Equal(t, resp, decoded)

		for cut := 0; cut < len(encoded); cut += max(1, len(encoded)/23) {
			_, decErr := decodeSubscriberRPCResponseBinary(encoded[:cut])
			require.Error(t, decErr, "cut %d", cut)
		}
		_, decErr := decodeSubscriberRPCResponseBinary(append(bytes.Clone(encoded), 0x01))
		require.Error(t, decErr)
	})

	t.Run("node permission batch response slice isolation and failure modes", func(t *testing.T) {
		rt1 := metadb.ChannelRuntimeMeta{
			ChannelID:       "ch-1",
			ChannelType:     2,
			ChannelEpoch:    4,
			LeaderEpoch:     2,
			Replicas:        []uint64{1, 2, 3},
			ISR:             []uint64{1, 2, 3},
			Leader:          1,
			MinISR:          2,
			Status:          1,
			RouteGeneration: 4,
		}
		rt2 := metadb.ChannelRuntimeMeta{
			ChannelID:       "ch-2",
			ChannelType:     2,
			ChannelEpoch:    5,
			LeaderEpoch:     2,
			Replicas:        []uint64{2, 3, 4},
			ISR:             []uint64{2, 3},
			Leader:          2,
			MinISR:          2,
			Status:          1,
			RouteGeneration: 5,
		}
		resp := nodePermissionBatchRPCResponse{
			Groups: []nodePermissionBatchSlotReply{
				{
					SlotID:          1,
					Status:          rpcStatusOK,
					RuntimeIncluded: true,
					Results: []PermissionMetadataReadResult{
						{Found: true, Channel: metadb.Channel{ChannelID: "ch-1", ChannelType: 2}, Runtime: &rt1},
						{Found: true, Channel: metadb.Channel{ChannelID: "ch-2", ChannelType: 2}, Runtime: &rt2},
					},
				},
			},
		}
		encoded, err := encodeNodePermissionBatchRPCResponse(resp)
		require.NoError(t, err)
		wireCopy := bytes.Clone(encoded)
		decoded, err := decodeNodePermissionBatchRPCResponse(wireCopy)
		require.NoError(t, err)
		clear(wireCopy)

		require.Len(t, decoded.Groups, 1)
		require.Len(t, decoded.Groups[0].Results, 2)
		got1 := decoded.Groups[0].Results[0].Runtime
		got2 := decoded.Groups[0].Results[1].Runtime
		require.NotNil(t, got1)
		require.NotNil(t, got2)
		require.Equal(t, []uint64{1, 2, 3}, got1.Replicas)
		require.Equal(t, []uint64{2, 3, 4}, got2.Replicas)

		// Full-slice capacity isolation across packed uint64 slices.
		_ = append(got1.Replicas, 777)
		require.Equal(t, []uint64{1, 2, 3}, got1.ISR)
		_ = append(got1.ISR, 666)
		require.Equal(t, []uint64{2, 3, 4}, got2.Replicas)

		for cut := 0; cut < len(encoded); cut += max(1, len(encoded)/19) {
			_, decErr := decodeNodePermissionBatchRPCResponse(encoded[:cut])
			require.Error(t, decErr, "cut %d", cut)
		}
		_, decErr := decodeNodePermissionBatchRPCResponse(append(bytes.Clone(encoded), 0x01))
		require.Error(t, decErr)
	})
}
