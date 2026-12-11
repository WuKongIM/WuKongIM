package cluster

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestAcquireWriteAdmissionPreboundFailureModes verifies:
//  1. A constructed Node returns a pre-bound release closure with zero
//     per-call allocations while enforcing maintenance exclusion.
//  2. A zero-value &Node{} safely falls back to releasing maintenanceAdmissionMu
//     without panicking.
//  3. A nil *Node fails closed with ErrNotStarted.
func TestAcquireWriteAdmissionPreboundFailureModes(t *testing.T) {
	t.Run("nil_node_fails_closed", func(t *testing.T) {
		var n *Node
		rel, err := n.acquireWriteAdmission()
		require.Nil(t, rel)
		require.ErrorIs(t, err, ErrNotStarted)
	})

	t.Run("zero_value_node_falls_back_safely_and_enforces_maintenance", func(t *testing.T) {
		n := &Node{}
		rel, err := n.acquireWriteAdmission()
		require.NoError(t, err)
		require.NotNil(t, rel)
		rel()

		n.maintenance.Store(true)
		rel, err = n.acquireWriteAdmission()
		require.Nil(t, rel)
		require.ErrorIs(t, err, ErrMaintenance)
	})

	t.Run("constructed_node_zero_allocs_per_acquire_release", func(t *testing.T) {
		n := &Node{}
		n.releaseWriteAdmissionFn = n.maintenanceAdmissionMu.RUnlock
		allocs := testing.AllocsPerRun(100, func() {
			rel, err := n.acquireWriteAdmission()
			if err != nil {
				t.Fatalf("acquireWriteAdmission: %v", err)
			}
			rel()
		})
		require.Zero(t, allocs, "pre-bound acquireWriteAdmission must allocate 0 objects")
	})
}
