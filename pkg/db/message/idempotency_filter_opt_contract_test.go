package message

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestIdempotencyMembershipFilterSparsePresizeOptContract verifies failure modes
// for pre-sizing the sparse hash-pair slice on first insert in
// idempotencyMembershipFilter.add:
//  1. Adding all 8 sparse keys allocates at most 1 backing slice (no 0->2->4->8->16 churn).
//  2. Every inserted key reports mayContain == true before and after Bloom promotion
//     at the 9th key and overflow promotion past primary capacity.
//  3. Re-adding duplicate keys is an idempotent no-op.
func TestIdempotencyMembershipFilterSparsePresizeOptContract(t *testing.T) {
	keys := make([][]byte, idempotencyMembershipPrimaryCapacity+32)
	for i := range keys {
		keys[i] = []byte(fmt.Sprintf("uid-%d:msg-%d", i%7, i))
	}

	// 1. First 8 sparse keys must incur at most 1 slice allocation total.
	allocs := testing.AllocsPerRun(200, func() {
		var f idempotencyMembershipFilter
		for i := 0; i < idempotencyMembershipSparseKeys; i++ {
			f.add(keys[i])
		}
		// Duplicate insert must allocate 0.
		f.add(keys[0])
	})
	require.LessOrEqual(t, allocs, float64(1))

	// 2. Promotion from sparse -> primary Bloom -> overflow retains all inserted keys.
	var f idempotencyMembershipFilter
	for i := 0; i < idempotencyMembershipSparseKeys; i++ {
		f.add(keys[i])
	}
	require.Len(t, f.primary, idempotencyMembershipSparseKeys*2)
	for i := 0; i < idempotencyMembershipSparseKeys; i++ {
		require.True(t, f.mayContain(keys[i]))
	}
	// 9th key promotes to primary Bloom layer.
	f.add(keys[idempotencyMembershipSparseKeys])
	require.Len(t, f.primary, idempotencyMembershipPrimaryWords)
	for i := 0; i <= idempotencyMembershipSparseKeys; i++ {
		require.True(t, f.mayContain(keys[i]))
	}
	// Fill past primary capacity into overflow layer.
	for i := idempotencyMembershipSparseKeys + 1; i < len(keys); i++ {
		f.add(keys[i])
	}
	require.Len(t, f.overflowBits, idempotencyMembershipOverflowWords)
	for i := range keys {
		require.True(t, f.mayContain(keys[i]))
	}
}
