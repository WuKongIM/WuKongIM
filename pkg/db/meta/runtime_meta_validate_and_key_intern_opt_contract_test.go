package meta

import (
	"bytes"
	"fmt"
	"sync"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/stretchr/testify/require"
)

// TestRuntimeMetaValidateAndKeyInternOptContract defines all failure modes for
// zero-alloc validateChannelRuntimeMeta and bounded key-string interning in
// decodeKeyPartsInto before implementation:
//  1. validateChannelRuntimeMeta preserves exact acceptance/rejection across
//     sorted, unsorted, duplicate (e.g. [1,1,2] with MinISR=3), empty, >16
//     replicas, invalid MinISR, ISR not subset of Replicas, Leader not in
//     Replicas or ISR, write-fence invariants, and invalid ChannelID.
//  2. validateChannelRuntimeMeta allocates 0 objects/bytes on valid <=16
//     replica sets (both sorted and unsorted).
//  3. decodeKeyPartsInto preserves exact value decoding for all KeyPart kinds,
//     rejects truncated strings/ints, detaches returned strings from mutable
//     input buffers, bypasses interning for >96 B strings, achieves 0 allocs/op
//     on warm repeated keys with reused dst, and is concurrency-safe under -race.
func TestRuntimeMetaValidateAndKeyInternOptContract(t *testing.T) {
	// Failure mode 1: validation parity across edge cases.
	validCases := []ChannelRuntimeMeta{
		{ChannelID: "g-1", ChannelType: 2, Replicas: []uint64{1, 2, 3}, ISR: []uint64{1, 2, 3}, Leader: 2, MinISR: 2},
		{ChannelID: "g-unsorted", ChannelType: 2, Replicas: []uint64{3, 1, 2, 2}, ISR: []uint64{2, 3}, Leader: 3, MinISR: 3},
		{ChannelID: "g-no-leader", ChannelType: 2, Replicas: []uint64{5, 1}, ISR: []uint64{1}, Leader: 0, MinISR: 1},
		{
			ChannelID: "g-fenced", ChannelType: 2, Replicas: []uint64{1, 2}, ISR: []uint64{1, 2}, Leader: 1, MinISR: 2,
			WriteFenceToken: "tok", WriteFenceVersion: 1, WriteFenceReason: 2, WriteFenceUntilMS: 1000,
		},
		// >16 replicas exercises fallback path.
		{
			ChannelID: "g-wide", ChannelType: 2,
			Replicas: []uint64{20, 19, 18, 17, 16, 15, 14, 13, 12, 11, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1, 1},
			ISR:      []uint64{1, 10, 20}, Leader: 10, MinISR: 20,
		},
	}
	for _, tc := range validCases {
		require.NoError(t, validateChannelRuntimeMeta(tc), "expected valid: %+v", tc)
	}

	invalidCases := []ChannelRuntimeMeta{
		{ChannelID: "", ChannelType: 2, Replicas: []uint64{1}, ISR: []uint64{1}, Leader: 1, MinISR: 1},
		{ChannelID: "g-empty", ChannelType: 2, Replicas: nil, ISR: nil, MinISR: 1},
		{ChannelID: "g-minisr-0", ChannelType: 2, Replicas: []uint64{1, 2}, ISR: []uint64{1}, MinISR: 0},
		// Duplicate replicas: [1, 1, 2] has only 2 unique replicas, so MinISR=3 must fail!
		{ChannelID: "g-dup-minisr", ChannelType: 2, Replicas: []uint64{1, 1, 2}, ISR: []uint64{1, 2}, Leader: 1, MinISR: 3},
		{ChannelID: "g-isr-outside", ChannelType: 2, Replicas: []uint64{1, 2}, ISR: []uint64{1, 3}, Leader: 1, MinISR: 1},
		{ChannelID: "g-leader-not-rep", ChannelType: 2, Replicas: []uint64{1, 2}, ISR: []uint64{1, 2}, Leader: 3, MinISR: 1},
		{ChannelID: "g-leader-not-isr", ChannelType: 2, Replicas: []uint64{1, 2, 3}, ISR: []uint64{1, 2}, Leader: 3, MinISR: 1},
		{ChannelID: "g-fence-empty-tok", ChannelType: 2, Replicas: []uint64{1}, ISR: []uint64{1}, Leader: 1, MinISR: 1, WriteFenceReason: 1},
		{ChannelID: "g-fence-bad-ver", ChannelType: 2, Replicas: []uint64{1}, ISR: []uint64{1}, Leader: 1, MinISR: 1, WriteFenceToken: "tok", WriteFenceReason: 1, WriteFenceUntilMS: 10},
		{ChannelID: "g-fence-bad-until", ChannelType: 2, Replicas: []uint64{1}, ISR: []uint64{1}, Leader: 1, MinISR: 1, WriteFenceToken: "tok", WriteFenceVersion: 1, WriteFenceReason: 1, WriteFenceUntilMS: 0},
		// >16 duplicate replicas with MinISR exceeding unique count.
		{
			ChannelID: "g-wide-dup", ChannelType: 2,
			Replicas: []uint64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 17},
			ISR:      []uint64{1}, Leader: 1, MinISR: 18,
		},
	}
	for _, tc := range invalidCases {
		require.ErrorIs(t, validateChannelRuntimeMeta(tc), dberrors.ErrInvalidArgument, "expected invalid: %+v", tc)
	}

	// Failure mode 2: 0 allocs/op for valid <=16 replicas (sorted & unsorted).
	if !raceEnabled {
		sortedMeta := ChannelRuntimeMeta{ChannelID: "g-hot", ChannelType: 2, Replicas: []uint64{1, 2, 3}, ISR: []uint64{1, 2, 3}, Leader: 1, MinISR: 2}
		if allocs := testing.AllocsPerRun(100, func() {
			if err := validateChannelRuntimeMeta(sortedMeta); err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
		}); allocs != 0 {
			t.Fatalf("validateChannelRuntimeMeta(sorted) allocs = %.1f/op, want 0", allocs)
		}

		unsortedMeta := ChannelRuntimeMeta{ChannelID: "g-hot", ChannelType: 2, Replicas: []uint64{3, 1, 2, 1}, ISR: []uint64{2, 3}, Leader: 3, MinISR: 2}
		if allocs := testing.AllocsPerRun(100, func() {
			if err := validateChannelRuntimeMeta(unsortedMeta); err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
		}); allocs != 0 {
			t.Fatalf("validateChannelRuntimeMeta(unsorted) allocs = %.1f/op, want 0", allocs)
		}
	}

	// Failure mode 3: decodeKeyPartsInto parity, detachment, >96B bypass, 0 allocs, -race.
	layout := KeyLayout{KeyString, KeyInt64Ordered, KeyInt64Desc, KeyUint64, KeyUint8}
	wantParts := KeyParts{String("u-alpha@u-beta"), Int64Ordered(1), Int64Desc(-42), Uint64(999), Uint8(7)}
	encoded, err := encodeKeyParts(nil, wantParts)
	require.NoError(t, err)

	// Truncation rejection.
	_, _, err = decodeKeyPartsInto(encoded[:1], layout, nil)
	require.ErrorIs(t, err, dberrors.ErrCorruptValue)
	_, _, err = decodeKeyPartsInto(encoded[:len(encoded)-1], layout, nil)
	require.ErrorIs(t, err, dberrors.ErrCorruptValue)

	// Detachment: mutating source buffer must not affect decoded string.
	mutable := append([]byte(nil), encoded...)
	gotParts, rest, err := decodeKeyPartsInto(mutable, layout, nil)
	require.NoError(t, err)
	require.Empty(t, rest)
	require.Equal(t, wantParts, gotParts)
	for i := range mutable {
		mutable[i] = 'X'
	}
	require.Equal(t, "u-alpha@u-beta", gotParts[0].S)

	// Oversized (>96B) string bypasses intern table cleanly.
	longID := string(bytes.Repeat([]byte("z"), 120))
	longEnc, err := encodeKeyParts(nil, KeyParts{String(longID), Int64Ordered(2)})
	require.NoError(t, err)
	longGot, _, err := decodeKeyPartsInto(longEnc, KeyLayout{KeyString, KeyInt64Ordered}, nil)
	require.NoError(t, err)
	require.Equal(t, longID, longGot[0].S)

	// Warm repeated key decode allocates 0 objects with reused dst.
	if !raceEnabled {
		hotLayout := KeyLayout{KeyString, KeyInt64Ordered}
		hotEnc, err := encodeKeyParts(nil, KeyParts{String("channel-hot-key-0001"), Int64Ordered(1)})
		require.NoError(t, err)
		dst := make(KeyParts, 0, len(hotLayout))
		for i := 0; i < 4; i++ {
			dst, _, err = decodeKeyPartsInto(hotEnc, hotLayout, dst[:0])
			require.NoError(t, err)
		}
		allocs := testing.AllocsPerRun(100, func() {
			var derr error
			dst, _, derr = decodeKeyPartsInto(hotEnc, hotLayout, dst[:0])
			if derr != nil || dst[0].S != "channel-hot-key-0001" {
				t.Fatalf("decodeKeyPartsInto failed: %v %+v", derr, dst)
			}
		})
		if allocs != 0 {
			t.Fatalf("warm decodeKeyPartsInto allocs = %.1f/op, want 0", allocs)
		}
	}

	// Concurrent -race stress across multiple goroutines.
	var wg sync.WaitGroup
	hotLayout := KeyLayout{KeyString, KeyInt64Ordered}
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(gid int) {
			defer wg.Done()
			dst := make(KeyParts, 0, 2)
			for i := 0; i < 200; i++ {
				id := fmt.Sprintf("ch-race-%d-%d", gid%2, i%32)
				enc, eerr := encodeKeyParts(nil, KeyParts{String(id), Int64Ordered(1)})
				if eerr != nil {
					t.Errorf("encode: %v", eerr)
					return
				}
				var derr error
				dst, _, derr = decodeKeyPartsInto(enc, hotLayout, dst[:0])
				if derr != nil || dst[0].S != id {
					t.Errorf("got %q want %q err=%v", dst[0].S, id, derr)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}
