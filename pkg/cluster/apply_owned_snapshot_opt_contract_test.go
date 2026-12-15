package cluster

import (
	"context"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/control"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/routing"
	controller "github.com/WuKongIM/WuKongIM/pkg/controller"
	"github.com/stretchr/testify/require"
)

type mutatingSnapshotObserver struct {
	calls int
}

func (o *mutatingSnapshotObserver) ObserveControlSnapshot(snap control.Snapshot) {
	o.calls++
	if len(snap.Nodes) > 0 {
		snap.Nodes[0].Addr = "mutated-by-observer"
	}
	if snap.Presence != nil && len(snap.Presence.Generations) > 0 {
		snap.Presence.Generations[0].Generation = 999999
	}
}

// TestApplyOwnedSnapshotIsolationOptContract verifies failure modes for
// Node.applyOwnedSnapshot (used by refreshControlSnapshot which owns a freshly
// cloned Snapshot from control.LocalSnapshot):
//  1. Observer mutations cannot corrupt Node.controlSnapshot.
//  2. LocalControlSnapshot() returns a caller-isolated copy.
//  3. Rejecting stale revisions leaves the newer Node.controlSnapshot intact.
func TestApplyOwnedSnapshotIsolationOptContract(t *testing.T) {
	obs := &mutatingSnapshotObserver{}
	snap := nodeControlSnapshot()
	snap.Revision = 10
	snap.HashSlots.Count = 256
	snap.HashSlots.Ranges[0].To = 255
	gens := make([]controller.PresenceGeneration, 256)
	for i := range gens {
		gens[i] = controller.PresenceGeneration{
			Fence:      controller.PresenceFence{HashSlot: uint16(i), SlotID: 1, LeaderNodeID: 1, LeaderTerm: 1, ConfigEpoch: 1},
			Generation: uint64(i + 1),
		}
	}
	snap.Presence = &controller.PresenceState{
		RosterRevision: 1,
		OwnerSet:       controller.PresenceOwnerSet{Epoch: 1, Owners: []controller.PresenceOwner{{NodeID: 1, Addr: "127.0.0.1:7001"}}},
		Generations:    gens,
	}

	origAddr := snap.Nodes[0].Addr
	node := &Node{
		cfg:    Config{NodeID: 1, Control: ControlConfig{SnapshotObserver: obs}},
		router: routing.NewRouter(),
	}
	node.started.Store(true)

	require.NoError(t, node.applyOwnedSnapshot(context.Background(), snap.Clone()))
	require.Equal(t, 1, obs.calls)

	got, err := node.LocalControlSnapshot(context.Background())
	require.NoError(t, err)
	require.Equal(t, origAddr, got.Nodes[0].Addr, "observer mutation aliased Node.controlSnapshot")
	require.Equal(t, uint64(1), got.Presence.Generations[0].Generation, "observer mutation aliased Presence.Generations")

	// Mutating LocalControlSnapshot return must not corrupt internal state.
	got.Presence.Generations[0].Generation = 777777
	got2, err := node.LocalControlSnapshot(context.Background())
	require.NoError(t, err)
	require.Equal(t, uint64(1), got2.Presence.Generations[0].Generation)

	// Stale revision must be ignored cleanly.
	older := snap.Clone()
	older.Revision = 9
	require.NoError(t, node.applyOwnedSnapshot(context.Background(), older))
	got3, err := node.LocalControlSnapshot(context.Background())
	require.NoError(t, err)
	require.Equal(t, uint64(10), got3.Revision)
}
