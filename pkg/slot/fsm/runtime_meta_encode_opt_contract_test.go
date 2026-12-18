package fsm

import (
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/stretchr/testify/require"
)

// TestRuntimeMetaEncodeAvoidsRedundantCloneOptContract defines failure modes
// for canonical runtime-meta FSM command encoding and decoding before
// implementation:
//  1. EncodeUpsertChannelRuntimeMetaCommand + Decode round-trip preserves exact
//     canonical output for canonical AND non-canonical inputs without mutating
//     caller slices.
//  2. Encoding a canonical ChannelRuntimeMeta does not perform redundant
//     Replicas/ISR slice clones (and Decode does not clone freshly decoded
//     slices a second time).
func TestRuntimeMetaEncodeAvoidsRedundantCloneOptContract(t *testing.T) {
	canon := metadb.ChannelRuntimeMeta{
		ChannelID:           "g-fsm-canon",
		ChannelType:         2,
		ChannelEpoch:        2,
		LeaderEpoch:         3,
		RouteGeneration:     4,
		Replicas:            []uint64{1, 2, 3},
		ISR:                 []uint64{1, 2, 3},
		Leader:              1,
		MinISR:              2,
		Status:              1,
		LeaseUntilMS:        1000,
		DirectoryGeneration: 0,
	}
	encoded := EncodeUpsertChannelRuntimeMetaCommand(canon)
	cmd, err := decodeCommand(encoded)
	require.NoError(t, err)
	upsert, ok := cmd.(*upsertChannelRuntimeMetaCmd)
	require.True(t, ok)
	require.Equal(t, metadb.NormalizeChannelRuntimeMeta(canon), upsert.meta)

	// Non-canonical input must still encode canonically without mutating input.
	unsortedReplicas := []uint64{3, 1, 2, 1}
	unsortedISR := []uint64{2, 1}
	nonCanon := canon
	nonCanon.Replicas = unsortedReplicas
	nonCanon.ISR = unsortedISR
	nonCanon.RouteGeneration = 0
	encodedNonCanon := EncodeUpsertChannelRuntimeMetaCommand(nonCanon)
	require.Equal(t, []uint64{3, 1, 2, 1}, unsortedReplicas, "Encode must not mutate caller Replicas")
	require.Equal(t, []uint64{2, 1}, unsortedISR, "Encode must not mutate caller ISR")
	cmd2, err := decodeCommand(encodedNonCanon)
	require.NoError(t, err)
	require.Equal(t, metadb.NormalizeChannelRuntimeMeta(nonCanon), cmd2.(*upsertChannelRuntimeMetaCmd).meta)

	if !raceEnabled {
		// EncodeUpsertChannelRuntimeMetaCommand baseline allocates 3 allocs/op
		// (buf + cloneUint64SlicePair + encodeUint64Slice) and
		// EncodeAdmitPersonDirectoryTaskBatchCommandChecked allocates even more.
		// Eliminating the redundant cloneUint64SlicePair + stack-encoding small
		// uint64 replica/ISR slices drops EncodeUpsertChannelRuntimeMetaCommand
		// to <= 1 alloc/op (just the returned command byte slice)!
		encAllocs := testing.AllocsPerRun(100, func() {
			b := EncodeUpsertChannelRuntimeMetaCommand(canon)
			if len(b) == 0 {
				t.Fatal("empty encoded command")
			}
		})
		if encAllocs > 1 {
			t.Fatalf("EncodeUpsertChannelRuntimeMetaCommand(canonical) allocs=%.1f/op, want <= 1", encAllocs)
		}
	}
}
