package cluster

import (
	"context"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/tasks"
	"github.com/stretchr/testify/require"
)

// TestPreferredLeaderIntentLazyContextAndSlotShareOptContract defines all
// failure modes for lazy cancel-context materialization and immutable Slot
// assignment sharing across control snapshot publications:
//  1. Advancing snapshot.Revision with unchanged Slots and no Context() caller
//     allocates at most 1 object per publish (eliminating context.WithCancel +
//     []SlotAssignment + []uint64 slab allocations on routine health heartbeats).
//  2. Calling guard.Context() lazily materializes a valid context.Context whose
//     Done() channel closes synchronously when the generation is superseded or
//     invalidated, and calling Context() after invalidation returns an
//     already-canceled context.
//  3. Caller mutation of snapshot.Slots never corrupts published generations,
//     and actual SlotAssignment changes detach a fresh immutable copy.
func TestPreferredLeaderIntentLazyContextAndSlotShareOptContract(t *testing.T) {
	node := &Node{}
	snap := buildLargeControlSnapshot(12)
	snap.Tasks = nil

	node.publishPreferredLeaderIntent(snap)
	defer node.invalidatePreferredLeaderIntent()

	intent := tasks.PreferredLeaderIntent{
		Revision:        snap.Revision,
		SlotID:          4,
		ConfigEpoch:     7,
		PreferredLeader: snap.Slots[3].PreferredLeader,
		DesiredPeers:    []uint64{1, 2, 3},
	}
	guard1, ok := node.preferredLeaderIntentGuard(intent)
	require.True(t, ok)
	ctx1 := guard1.Context()
	require.NotNil(t, ctx1)
	require.NoError(t, ctx1.Err())

	// Mutating caller's input snapshot must not affect guard1 or subsequent shared generations.
	origLeader := snap.Slots[3].PreferredLeader
	snap.Slots[3].DesiredPeers[0] = 777
	snap.Slots[3].PreferredLeader = 888
	require.True(t, guard1.(*preferredLeaderIntentGeneration).matches(intent))
	// Restore snap to canonical 12-slot state for revision-advance benchmark.
	snap.Slots[3].DesiredPeers[0] = 1
	snap.Slots[3].PreferredLeader = origLeader

	// Superseding generation must synchronously close ctx1.Done().
	snap.Revision++
	node.publishPreferredLeaderIntent(snap)
	select {
	case <-ctx1.Done():
	default:
		t.Fatal("ctx1.Done() must be closed synchronously when superseded by newer generation")
	}
	require.ErrorIs(t, ctx1.Err(), context.Canceled)

	// Calling Context() AFTER invalidation must also return an already-canceled context.
	snap.Revision++
	node.publishPreferredLeaderIntent(snap)
	intentLate := intent
	intentLate.Revision = snap.Revision
	guardLate, ok := node.preferredLeaderIntentGuard(intentLate)
	require.True(t, ok)
	node.invalidatePreferredLeaderIntent()
	ctxAfter := guardLate.Context()
	require.NotNil(t, ctxAfter)
	require.ErrorIs(t, ctxAfter.Err(), context.Canceled)

	// Re-seed clean baseline and verify steady-state allocation ceiling across
	// 10 unchanged-Slots control snapshot publications (10 struct allocs total).
	snap.Revision++
	node.publishPreferredLeaderIntent(snap)
	allocsPer10 := testing.AllocsPerRun(30, func() {
		for range 10 {
			snap.Revision++
			node.publishPreferredLeaderIntent(snap)
		}
	})
	if !raceEnabled {
		require.LessOrEqual(t, allocsPer10, 11.0,
			"10 unchanged-Slot publishPreferredLeaderIntent calls allocated %.1f objects, want <= 11 (1 struct/call, 0 context.WithCancel / slice clones)", allocsPer10)
	}

	// Changing a Slot's PreferredLeader must update matching and remain isolated.
	snap.Revision++
	snap.Slots[3].PreferredLeader = 2
	node.publishPreferredLeaderIntent(snap)
	updatedIntent := intent
	updatedIntent.Revision = snap.Revision
	updatedIntent.PreferredLeader = 2
	_, ok = node.preferredLeaderIntentGuard(updatedIntent)
	require.True(t, ok)
	staleLeaderIntent := updatedIntent
	staleLeaderIntent.PreferredLeader = origLeader
	if origLeader != 2 {
		_, ok = node.preferredLeaderIntentGuard(staleLeaderIntent)
		require.False(t, ok)
	}
}
