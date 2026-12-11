package controller

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/controller/fsm"
	"github.com/WuKongIM/WuKongIM/pkg/controller/server"
	cv2state "github.com/WuKongIM/WuKongIM/pkg/controller/state"
	"github.com/WuKongIM/WuKongIM/pkg/controller/statefile"
	"github.com/stretchr/testify/require"
)

func idleControlTickState256(revision uint64, name string) ClusterState {
	gens := make([]cv2state.PresenceGeneration, 256)
	for i := range gens {
		gens[i] = cv2state.PresenceGeneration{
			Fence: cv2state.PresenceFence{
				HashSlot:     uint16(i),
				SlotID:       uint32(1 + i/64),
				LeaderNodeID: 1,
				LeaderTerm:   2,
				ConfigEpoch:  1,
			},
			OwnerSetEpoch:    1,
			ServingBoot:      100,
			Generation:       uint64(i + 10),
			AppliedRaftIndex: uint64(i + 10),
		}
	}
	st := ClusterState{
		SchemaVersion:    CurrentSchemaVersion,
		ClusterID:        "wk-control-tick",
		Revision:         revision,
		AppliedRaftIndex: revision,
		UpdatedAt:        time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
		Config: ClusterConfig{
			SlotCount:             4,
			HashSlotCount:         256,
			ReplicaCount:          1,
			DefaultCapacityWeight: 1,
		},
		Controllers: []ControllerVoter{{NodeID: 1, Addr: "n1", Role: ControllerRoleVoter}},
		Nodes: []Node{{
			NodeID:         1,
			Name:           name,
			Addr:           "n1",
			Roles:          []NodeRole{NodeRoleControllerVoter, NodeRoleData},
			JoinState:      NodeJoinStateActive,
			Status:         NodeStatusAlive,
			CapacityWeight: 1,
		}},
		Slots: []SlotAssignment{
			{SlotID: 1, ConfigEpoch: 1, DesiredPeers: []uint64{1}, PreferredLeader: 1},
			{SlotID: 2, ConfigEpoch: 1, DesiredPeers: []uint64{1}, PreferredLeader: 1},
			{SlotID: 3, ConfigEpoch: 1, DesiredPeers: []uint64{1}, PreferredLeader: 1},
			{SlotID: 4, ConfigEpoch: 1, DesiredPeers: []uint64{1}, PreferredLeader: 1},
		},
		HashSlots: HashSlotTable{
			Version:   CurrentHashSlotTableVersion,
			SlotCount: 256,
			Ranges: []HashSlotRange{
				{From: 0, To: 63, SlotID: 1},
				{From: 64, To: 127, SlotID: 2},
				{From: 128, To: 191, SlotID: 3},
				{From: 192, To: 255, SlotID: 4},
			},
		},
		Tasks: []ReconcileTask{},
		Presence: &cv2state.PresenceState{
			RosterRevision: 1,
			OwnerSet: cv2state.PresenceOwnerSet{
				Epoch: 1,
				Owners: []cv2state.PresenceOwner{{
					NodeID:               1,
					Addr:                 "n1",
					JoinState:            NodeJoinStateActive,
					CapabilityGeneration: 101,
				}},
			},
			Generations: gens,
		},
	}
	st.Normalize()
	sum, err := cv2state.Checksum(st)
	if err != nil {
		panic(err)
	}
	st.Checksum = sum
	return st
}

// TestControlTickIdleAndChangeDetectionContracts verifies that controlTick
// publishes both revision changes and same-revision checksum updates while
// remaining a no-op when durable and visible state match.
func TestControlTickIdleAndChangeDetectionContracts(t *testing.T) {
	ctx := context.Background()
	st1 := idleControlTickState256(7, "v1")
	sm, err := fsm.New(statefile.New(filepath.Join(t.TempDir(), "cluster-state.json")))
	require.NoError(t, err)
	require.NoError(t, sm.Restore(ctx, st1))

	rt := &Runtime{
		cfg:    RuntimeConfig{InitialSlotCount: 4},
		state:  st1.Clone(),
		sm:     sm,
		server: &server.Server{},
		watch:  make(chan StateEvent, 2),
	}

	// Idle tick must not publish any watch event.
	require.NoError(t, rt.controlTick(ctx))
	select {
	case ev := <-rt.watch:
		t.Fatalf("unexpected watch event on idle controlTick: rev=%d", ev.State.Revision)
	default:
	}

	// Same-revision checksum update (e.g., node health report) must be published.
	st1b := idleControlTickState256(7, "v1-health-changed")
	require.NoError(t, sm.Restore(ctx, st1b))
	require.NoError(t, rt.controlTick(ctx))
	select {
	case ev := <-rt.watch:
		require.Equal(t, st1b.Checksum, ev.State.Checksum)
		require.Equal(t, "v1-health-changed", ev.State.Nodes[0].Name)
	default:
		t.Fatal("expected watch event on same-revision checksum change")
	}

	// Revision advance must also be published.
	st2 := idleControlTickState256(8, "v2")
	require.NoError(t, sm.Restore(ctx, st2))
	require.NoError(t, rt.controlTick(ctx))
	select {
	case ev := <-rt.watch:
		require.Equal(t, uint64(8), ev.State.Revision)
		require.Equal(t, st2.Checksum, ev.State.Checksum)
	default:
		t.Fatal("expected watch event on revision change")
	}
}

func BenchmarkControlTickIdle256Presence(b *testing.B) {
	ctx := context.Background()
	st := idleControlTickState256(7, "steady")
	sm, err := fsm.New(statefile.New(filepath.Join(b.TempDir(), "cluster-state.json")))
	if err != nil {
		b.Fatalf("fsm.New: %v", err)
	}
	if err := sm.Restore(ctx, st); err != nil {
		b.Fatalf("sm.Restore: %v", err)
	}
	rt := &Runtime{
		cfg:    RuntimeConfig{InitialSlotCount: 4},
		state:  st.Clone(),
		sm:     sm,
		server: &server.Server{},
		watch:  make(chan StateEvent, 1),
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if err := rt.controlTick(ctx); err != nil {
			b.Fatalf("controlTick: %v", err)
		}
	}
}
