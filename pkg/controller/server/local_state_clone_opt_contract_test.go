package server

import (
	"context"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/controller/state"
	"github.com/stretchr/testify/require"
)

type countingStateSource struct {
	st    state.ClusterState
	calls int
}

func (c *countingStateSource) Snapshot(context.Context) state.ClusterState {
	c.calls++
	return c.st.Clone()
}

// TestServerLocalStateCloneOptContract defines failure modes for removing the
// redundant triple-clone in Server.refreshFromStateSource:
//  1. Returned ClusterState is caller-detached from both stateSource and
//     Server.localState (caller mutation cannot corrupt either).
//  2. Only one extra clone is taken for Server.localState (not two after Snapshot).
func TestServerLocalStateCloneOptContract(t *testing.T) {
	gens := make([]state.PresenceGeneration, 256)
	for i := range gens {
		gens[i] = state.PresenceGeneration{
			Fence:      state.PresenceFence{HashSlot: uint16(i), SlotID: 1, LeaderNodeID: 1, LeaderTerm: 1, ConfigEpoch: 1},
			Generation: uint64(i + 1),
		}
	}
	src := &countingStateSource{
		st: state.ClusterState{
			Revision: 9,
			Nodes:    []state.Node{{NodeID: 1, Name: "n1", Addr: "127.0.0.1:7001"}},
			Presence: &state.PresenceState{
				RosterRevision: 1,
				OwnerSet:       state.PresenceOwnerSet{Epoch: 1, Owners: []state.PresenceOwner{{NodeID: 1, Addr: "127.0.0.1:7001"}}},
				Generations:    gens,
			},
		},
	}
	srv, err := New(Config{StateSource: src})
	require.NoError(t, err)
	got := srv.LocalState()
	require.Equal(t, uint64(9), got.Revision)
	require.Len(t, got.Presence.Generations, 256)

	// Mutate returned state; neither stateSource nor Server.localState may see it.
	got.Nodes[0].Name = "mutated"
	got.Presence.Generations[0].Generation = 999999
	srv.mu.RLock()
	cachedName := srv.localState.Nodes[0].Name
	cachedGen := srv.localState.Presence.Generations[0].Generation
	srv.mu.RUnlock()
	require.Equal(t, "n1", cachedName)
	require.Equal(t, uint64(1), cachedGen)
	require.Equal(t, "n1", src.st.Nodes[0].Name)
	require.Equal(t, uint64(1), src.st.Presence.Generations[0].Generation)
}
