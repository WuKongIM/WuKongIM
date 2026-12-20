package cluster

import (
	"reflect"
	"sync"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/control"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/routing"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
)

// TestNodePeersForSlotCacheOptContract defines failure modes for cached
// (*Node).PeersForSlot reads before implementation:
//  1. Nil node, uninitialized router table, and missing slots return empty results.
//  2. Steady-state PeersForSlot returns exact peers with full-slice capacity
//     isolation (cap == len) so caller append cannot mutate cached backing memory.
//  3. Steady-state PeersForSlot allocates 0 objects/op.
//  4. Control snapshot updates, leader updates, and revision advances immediately
//     reflect updated peers without stale cache hits, and concurrent reads +
//     topology updates remain race-free under -race.
func TestNodePeersForSlotCacheOptContract(t *testing.T) {
	var nilNode *Node
	if got := nilNode.PeersForSlot(1); len(got) != 0 {
		t.Fatalf("nilNode.PeersForSlot(1) = %v, want empty", got)
	}

	node := newStartedSlotProxyPortNode(t, &recordingProposer{})
	got1 := node.PeersForSlot(1)
	if !reflect.DeepEqual(got1, []multiraft.NodeID{1, 2}) {
		t.Fatalf("PeersForSlot(1) = %#v, want [1 2]", got1)
	}
	if cap(got1) != len(got1) {
		t.Fatalf("PeersForSlot(1) cap=%d != len=%d; full-slice capacity isolation required", cap(got1), len(got1))
	}
	// Caller append must not alias cached backing array.
	appended := append(got1, 99)
	if len(appended) != 3 || !reflect.DeepEqual(node.PeersForSlot(1), []multiraft.NodeID{1, 2}) {
		t.Fatalf("append mutated cached PeersForSlot(1): %#v", node.PeersForSlot(1))
	}
	if gotMissing := node.PeersForSlot(999); len(gotMissing) != 0 {
		t.Fatalf("PeersForSlot(999) = %#v, want empty", gotMissing)
	}

	// Steady-state reads must allocate 0 objects/op.
	if !raceEnabled {
		allocs := testing.AllocsPerRun(200, func() {
			p := node.PeersForSlot(2)
			if len(p) != 2 || p[0] != 1 || p[1] != 2 {
				t.Fatalf("PeersForSlot(2) = %#v", p)
			}
		})
		if allocs != 0 {
			t.Fatalf("steady PeersForSlot allocs = %.1f/op, want 0", allocs)
		}
	}

	// Topology update must be visible immediately.
	updated := control.Snapshot{
		Revision:     8,
		ControllerID: 1,
		Nodes: []control.Node{
			{NodeID: 1, Addr: "127.0.0.1:1001", Roles: []control.Role{control.RoleData}, Status: control.NodeAlive},
			{NodeID: 2, Addr: "127.0.0.1:1002", Roles: []control.Role{control.RoleData}, Status: control.NodeAlive},
			{NodeID: 3, Addr: "127.0.0.1:1003", Roles: []control.Role{control.RoleData}, Status: control.NodeAlive},
		},
		Slots: []control.SlotAssignment{
			{SlotID: 1, DesiredPeers: []uint64{1, 2, 3}, ConfigEpoch: 2, PreferredLeader: 1},
			{SlotID: 2, DesiredPeers: []uint64{2, 3}, ConfigEpoch: 2, PreferredLeader: 2},
		},
		HashSlots: control.HashSlotTable{Revision: 10, Count: 4, Ranges: []control.HashSlotRange{
			{From: 0, To: 1, SlotID: 1},
			{From: 2, To: 3, SlotID: 2},
		}},
	}
	if err := node.router.UpdateControlSnapshot(updated); err != nil {
		t.Fatalf("UpdateControlSnapshot(): %v", err)
	}
	if got := node.PeersForSlot(1); !reflect.DeepEqual(got, []multiraft.NodeID{1, 2, 3}) {
		t.Fatalf("updated PeersForSlot(1) = %#v, want [1 2 3]", got)
	}
	if got := node.PeersForSlot(2); !reflect.DeepEqual(got, []multiraft.NodeID{2, 3}) {
		t.Fatalf("updated PeersForSlot(2) = %#v, want [2 3]", got)
	}

	// Concurrent readers + topology/leader/revision writers under -race.
	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 300; i++ {
				p := node.PeersForSlot(1)
				if len(p) != 2 && len(p) != 3 {
					t.Errorf("unexpected peers len %d", len(p))
					return
				}
				if cap(p) != len(p) {
					t.Errorf("cap %d != len %d", cap(p), len(p))
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 80; i++ {
			rev := uint64(20 + i)
			node.router.AdvanceRevision(rev)
			node.router.UpdateSlotLeaders([]routing.SlotStatus{{SlotID: 1, Leader: uint64(1 + i%2), LeaderTerm: rev}})
		}
	}()
	wg.Wait()
}
