package channels

import (
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/stretchr/testify/require"
)

// TestReplicaRepairPlannerHealthyZeroAllocOptContract defines all failure modes
// for zero-alloc healthy-channel planning in ReplicaRepairPlanner.Plan before
// implementation:
//  1. Healthy non-degraded canonical channels produce the exact decision
//     (Action=None, Degraded=false, Writable=true, SourceNode=0) with
//     0 allocs/op (no NormalizeChannelRuntimeMeta clone, no map allocations).
//  2. Every non-healthy / degraded / leader-suspect / minISR-blocked /
//     active-task / replacement-selected / non-canonical replica case keeps
//     exact existing decisions.
func TestReplicaRepairPlannerHealthyZeroAllocOptContract(t *testing.T) {
	planner := NewReplicaRepairPlanner()
	nodes := repairPlannerNodes([]uint64{1, 2, 3, 4}, nil)
	healthyMeta := metadb.ChannelRuntimeMeta{
		ChannelID:       "g-healthy",
		ChannelType:     2,
		ChannelEpoch:    1,
		LeaderEpoch:     1,
		RouteGeneration: 1,
		Replicas:        []uint64{1, 2, 3},
		ISR:             []uint64{1, 2, 3},
		Leader:          1,
		MinISR:          2,
		Status:          uint8(ch.StatusActive),
	}

	got := planner.Plan(ReplicaRepairPlanInput{Meta: healthyMeta, Nodes: nodes})
	require.Equal(t, ReplicaRepairDecision{Action: ReplicaRepairActionNone, Degraded: false, Writable: true}, got)

	if !raceEnabled {
		allocs := testing.AllocsPerRun(100, func() {
			d := planner.Plan(ReplicaRepairPlanInput{Meta: healthyMeta, Nodes: nodes})
			if d.Action != ReplicaRepairActionNone || d.Degraded || !d.Writable {
				t.Fatalf("unexpected healthy decision: %+v", d)
			}
		})
		if allocs != 0 {
			t.Fatalf("ReplicaRepairPlanner.Plan(healthy canonical) allocs=%.1f/op, want 0", allocs)
		}
	}

	// Degraded ISR (ISR < Replicas) even when all nodes are healthy must report Degraded=true.
	degradedMeta := healthyMeta
	degradedMeta.ISR = []uint64{1, 2}
	gotDeg := planner.Plan(ReplicaRepairPlanInput{Meta: degradedMeta, Nodes: nodes})
	require.Equal(t, ReplicaRepairDecision{Action: ReplicaRepairActionNone, Degraded: true, Writable: true}, gotDeg)

	// Unhealthy non-leader replica must choose replacement node 4.
	unhealthyNodes := repairPlannerNodes([]uint64{1, 2, 4}, []uint64{3})
	gotRep := planner.Plan(ReplicaRepairPlanInput{Meta: healthyMeta, Nodes: unhealthyNodes})
	require.Equal(t, ReplicaRepairActionCreateReplicaReplace, gotRep.Action)
	require.Equal(t, uint64(3), gotRep.SourceNode)
	require.Equal(t, uint64(4), gotRep.TargetNode)
	require.True(t, gotRep.Degraded)
	require.True(t, gotRep.Writable)

	// ActiveTask must block even when healthy.
	gotActive := planner.Plan(ReplicaRepairPlanInput{Meta: healthyMeta, Nodes: nodes, ActiveTask: true})
	require.Equal(t, ReplicaRepairActionBlocked, gotActive.Action)
	require.Equal(t, replicaRepairBlockActiveMigration, gotActive.BlockReason)

	// Non-canonical duplicate replicas/ISR must still behave identically.
	dupMeta := healthyMeta
	dupMeta.Replicas = []uint64{3, 1, 2, 1}
	dupMeta.ISR = []uint64{2, 1, 3}
	gotDup := planner.Plan(ReplicaRepairPlanInput{Meta: dupMeta, Nodes: nodes})
	require.Equal(t, ReplicaRepairDecision{Action: ReplicaRepairActionNone, Degraded: false, Writable: true}, gotDup)
}
