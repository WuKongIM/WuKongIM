package control

import (
	"context"
	"testing"

	controller "github.com/WuKongIM/WuKongIM/pkg/controller"
	"github.com/stretchr/testify/require"
)

// TestControllerAdapterPreservesHashSlotsRevisionOnUnrelatedRefresh verifies
// that ControllerAdapter.Refresh keeps HashSlots.Revision constant when only
// unrelated Controller state (such as Presence or OpsMCP) advances global
// Revision, and advances HashSlots.Revision when HashSlots.Count or Ranges
// actually changes (including A -> B -> A across refreshes).
func TestControllerAdapterPreservesHashSlotsRevisionOnUnrelatedRefresh(t *testing.T) {
	ctx := context.Background()
	st := controllerState()
	st.Revision = 7
	st.Config.SlotCount = 2
	st.Slots = []controller.SlotAssignment{
		{SlotID: 1, DesiredPeers: []uint64{1, 2, 3}, ConfigEpoch: 2, PreferredLeader: 1},
		{SlotID: 2, DesiredPeers: []uint64{1, 2, 3}, ConfigEpoch: 2, PreferredLeader: 2},
	}
	st.HashSlots = controller.HashSlotTable{
		Version:   controller.CurrentHashSlotTableVersion,
		SlotCount: 4,
		Ranges: []controller.HashSlotRange{
			{From: 0, To: 1, SlotID: 1},
			{From: 2, To: 3, SlotID: 2},
		},
	}
	source := &fakeStateSource{state: st}
	adapter := NewControllerAdapter(ControllerConfig{Source: source})
	require.NoError(t, adapter.Start(ctx))

	initial, err := adapter.LocalSnapshot(ctx)
	require.NoError(t, err)
	require.Equal(t, uint64(7), initial.Revision)
	require.Equal(t, uint64(7), initial.HashSlots.Revision)

	// Unrelated revision bump (e.g. OpsMCP / Presence / task progress):
	// Snapshot.Revision advances, but HashSlots.Revision stays 7.
	next := st.Clone()
	next.Revision = 8
	next.OpsMCP = &controller.OpsMCPState{Enabled: false, OwnerNodeID: 1}
	source.state = next
	require.NoError(t, adapter.Refresh(ctx))

	afterUnrelated, err := adapter.LocalSnapshot(ctx)
	require.NoError(t, err)
	require.Equal(t, uint64(8), afterUnrelated.Revision)
	require.Equal(t, uint64(7), afterUnrelated.HashSlots.Revision, "unrelated Controller revision bump must not advance HashSlots.Revision")

	// Actual HashSlots range change advances HashSlots.Revision.
	moved := next.Clone()
	moved.Revision = 9
	moved.HashSlots.Ranges = []controller.HashSlotRange{
		{From: 0, To: 2, SlotID: 1},
		{From: 3, To: 3, SlotID: 2},
	}
	source.state = moved
	require.NoError(t, adapter.Refresh(ctx))

	afterMove, err := adapter.LocalSnapshot(ctx)
	require.NoError(t, err)
	require.Equal(t, uint64(9), afterMove.Revision)
	require.Equal(t, uint64(9), afterMove.HashSlots.Revision, "HashSlots range change must advance HashSlots.Revision")

	// Moving back to original ranges (A -> B -> A) advances HashSlots.Revision again.
	restored := moved.Clone()
	restored.Revision = 10
	restored.HashSlots.Ranges = []controller.HashSlotRange{
		{From: 0, To: 1, SlotID: 1},
		{From: 2, To: 3, SlotID: 2},
	}
	source.state = restored
	require.NoError(t, adapter.Refresh(ctx))

	afterRestore, err := adapter.LocalSnapshot(ctx)
	require.NoError(t, err)
	require.Equal(t, uint64(10), afterRestore.Revision)
	require.Equal(t, uint64(10), afterRestore.HashSlots.Revision, "A->B->A HashSlots range change must advance HashSlots.Revision")
}

// TestControlRuntimeStabilizesHashSlotsRevision verifies the core state
// machine inside control.Runtime:
//  1. Unrelated global Revision bumps with the same hashSlotsSeq and ranges
//     preserve HashSlots.Revision.
//  2. Advancing hashSlotsSeq (even with identical ranges after an A -> B -> A
//     FSM transition) advances HashSlots.Revision strictly monotonically.
//  3. A stale concurrent read with an older hashSlotsSeq cannot regress
//     Runtime's cached HashSlots.Revision or alias the newer revision.
func TestControlRuntimeStabilizesHashSlotsRevision(t *testing.T) {
	r := &Runtime{}
	rangesA := []HashSlotRange{{From: 0, To: 1, SlotID: 1}, {From: 2, To: 3, SlotID: 2}}
	rangesB := []HashSlotRange{{From: 0, To: 2, SlotID: 1}, {From: 3, To: 3, SlotID: 2}}

	snap1 := Snapshot{Revision: 5, HashSlots: HashSlotTable{Revision: 5, Count: 4, Ranges: rangesA}}
	r.stabilizeHashSlotRevisionLocked(&snap1, 1)
	require.Equal(t, uint64(5), snap1.HashSlots.Revision)

	// Unrelated revision bumps (6, 7) with same hashSlotsSeq=1 keep Revision=5.
	snap2 := Snapshot{Revision: 6, HashSlots: HashSlotTable{Revision: 6, Count: 4, Ranges: rangesA}}
	r.stabilizeHashSlotRevisionLocked(&snap2, 1)
	require.Equal(t, uint64(5), snap2.HashSlots.Revision)

	snap3 := Snapshot{Revision: 7, HashSlots: HashSlotTable{Revision: 7, Count: 4, Ranges: rangesA}}
	r.stabilizeHashSlotRevisionLocked(&snap3, 1)
	require.Equal(t, uint64(5), snap3.HashSlots.Revision)

	// Actual HashSlots change (hashSlotsSeq=2, rangesB) advances Revision to 8.
	snap4 := Snapshot{Revision: 8, HashSlots: HashSlotTable{Revision: 8, Count: 4, Ranges: rangesB}}
	r.stabilizeHashSlotRevisionLocked(&snap4, 2)
	require.Equal(t, uint64(8), snap4.HashSlots.Revision)

	// A -> B -> A where final ranges equal rangesB again but hashSlotsSeq jumped to 3.
	snap5 := Snapshot{Revision: 10, HashSlots: HashSlotTable{Revision: 10, Count: 4, Ranges: rangesB}}
	r.stabilizeHashSlotRevisionLocked(&snap5, 3)
	require.Equal(t, uint64(10), snap5.HashSlots.Revision)

	// Stale concurrent read (hashSlotsSeq=1 < 3) must not regress cached revision or alias 10.
	stale := Snapshot{Revision: 10, HashSlots: HashSlotTable{Revision: 10, Count: 4, Ranges: rangesA}}
	r.stabilizeHashSlotRevisionLocked(&stale, 1)
	require.NotEqual(t, uint64(10), stale.HashSlots.Revision)

	// Subsequent steady-state read with hashSlotsSeq=3 still sees 10.
	snap6 := Snapshot{Revision: 11, HashSlots: HashSlotTable{Revision: 11, Count: 4, Ranges: rangesB}}
	r.stabilizeHashSlotRevisionLocked(&snap6, 3)
	require.Equal(t, uint64(10), snap6.HashSlots.Revision)
}
