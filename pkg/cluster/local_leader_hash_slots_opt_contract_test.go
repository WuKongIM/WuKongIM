package cluster

import (
	"context"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/control"
	"github.com/WuKongIM/WuKongIM/pkg/controller"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/raftlog"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/stretchr/testify/require"
)

type staticLeaderProposer struct {
	leaders map[uint32]bool
}

func (p staticLeaderProposer) Propose(context.Context, uint32, []byte) error { return nil }
func (p staticLeaderProposer) ProposeResult(context.Context, uint32, []byte) ([]byte, error) {
	return nil, nil
}
func (p staticLeaderProposer) IsLocalLeader(slotID uint32) bool { return p.leaders[slotID] }

// TestLocalLeaderHashSlotsNoSnapshotCloneOptContract verifies failure modes for
// reading controlSnapshot.HashSlots directly in LocalLeaderHashSlots:
//  1. Returns the exact sorted HashSlots owned by locally led physical Slots.
//  2. Avoids cloning PresenceState.Generations (256 entries ~18KB) on every call.
//  3. Rejects canceled contexts and unstarted nodes with exact sentinel errors.
func TestLocalLeaderHashSlotsNoSnapshotCloneOptContract(t *testing.T) {
	ctx := context.Background()
	db, err := raftlog.Open(t.TempDir(), raftlog.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	runtime, err := multiraft.New(multiraft.Options{
		NodeID:       1,
		TickInterval: time.Hour,
		Workers:      1,
		Transport:    noopSlotTransport{},
		Raft: multiraft.RaftOptions{
			ElectionTick:  defaultSlotElectionTick,
			HeartbeatTick: defaultSlotHeartbeatTick,
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = runtime.Close() })
	for _, id := range []multiraft.SlotID{1, 2} {
		require.NoError(t, runtime.OpenSlot(ctx, multiraft.SlotOptions{
			ID:           id,
			Storage:      db.ForSlot(uint64(id)),
			StateMachine: noopSlotStateMachine{},
		}))
	}

	table := control.HashSlotTable{
		Count: 256,
		Ranges: []control.HashSlotRange{
			{From: 0, To: 127, SlotID: 1},
			{From: 128, To: 255, SlotID: 2},
		},
	}
	gens := make([]controller.PresenceGeneration, 256)
	for i := range gens {
		gens[i] = controller.PresenceGeneration{
			Fence:      controller.PresenceFence{HashSlot: uint16(i), SlotID: 1, LeaderNodeID: 1, LeaderTerm: 1, ConfigEpoch: 1},
			Generation: uint64(i + 1),
		}
	}
	n := &Node{
		controlSnapshot: control.Snapshot{
			Revision:  10,
			HashSlots: table,
			Slots: []control.SlotAssignment{
				{SlotID: 1, DesiredPeers: []uint64{1, 2, 3}},
				{SlotID: 2, DesiredPeers: []uint64{1, 2, 3}},
			},
			Presence: &controller.PresenceState{
				RosterRevision: 1,
				OwnerSet:       controller.PresenceOwnerSet{Epoch: 1, Owners: []controller.PresenceOwner{{NodeID: 1, Addr: "127.0.0.1:7000"}}},
				Generations:    gens,
			},
		},
		defaultSlotRuntime:  runtime,
		defaultSlotProposer: staticLeaderProposer{leaders: map[uint32]bool{2: true}},
	}
	// Unstarted node must return ErrNotStarted.
	_, err = n.LocalLeaderHashSlots(ctx)
	require.ErrorIs(t, err, ErrNotStarted)
	n.started.Store(true)

	got, err := n.LocalLeaderHashSlots(ctx)
	require.NoError(t, err)
	require.Len(t, got, 128)
	for i, hs := range got {
		require.Equal(t, metadb.HashSlot(128+i), hs)
	}

	// Verify allocation footprint stays far below a full PresenceState.Clone (~18KB).
	res := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			slots, callErr := n.LocalLeaderHashSlots(ctx)
			if callErr != nil || len(slots) != 128 {
				b.Fatalf("LocalLeaderHashSlots = (%d, %v)", len(slots), callErr)
			}
		}
	})
	require.Less(t, res.AllocedBytesPerOp(), int64(4096), "LocalLeaderHashSlots must not clone PresenceState")

	// Canceled context must fail immediately.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = n.LocalLeaderHashSlots(canceled)
	require.ErrorIs(t, err, context.Canceled)
}
