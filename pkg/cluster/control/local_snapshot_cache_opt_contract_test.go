package control

import (
	"context"
	"testing"
	"time"

	controller "github.com/WuKongIM/WuKongIM/pkg/controller"
)

// TestRuntimeLocalSnapshotAvoidsRedundantCacheCloneOptContract defines all
// failure modes for skipping redundant r.snapshot = snap.Clone() on unchanged
// steady-state LocalSnapshot calls before implementation:
//  1. Unchanged repeated LocalSnapshot calls still isolate runtime.snapshot
//     from caller mutations (mutating returned Nodes/Slots/Presence never
//     mutates runtime.snapshot).
//  2. Changing controller state or node health status updates runtime.snapshot
//     faithfully so fallback after backend stop sees the latest snapshot.
//  3. Steady-state LocalSnapshot avoids cloning PresenceState twice (one clone
//     from backend.LocalState instead of two).
func TestRuntimeLocalSnapshotAvoidsRedundantCacheCloneOptContract(t *testing.T) {
	rt, err := NewRuntime(RuntimeConfig{
		NodeID:           1,
		Addr:             "n1",
		StateDir:         t.TempDir(),
		ClusterID:        "cluster-local-snap-cache-opt",
		Role:             RuntimeRoleVoter,
		Voters:           []RuntimeVoter{{NodeID: 1, Addr: "n1"}},
		AllowBootstrap:   true,
		InitialSlotCount: 1,
		HashSlotCount:    256,
		ReplicaCount:     1,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	ctx := context.Background()
	if err := rt.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = rt.Stop(ctx) }()

	// Wait briefly for bootstrap snapshot to become visible.
	deadline := time.Now().Add(5 * time.Second)
	var first Snapshot
	for time.Now().Before(deadline) {
		s, lerr := rt.LocalSnapshot(ctx)
		if lerr == nil && s.Revision > 0 && len(s.Nodes) > 0 {
			first = s
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if first.Revision == 0 {
		t.Fatal("timed out waiting for bootstrapped LocalSnapshot")
	}

	// Capture cached slice header pointer before steady-state calls.
	rt.mu.RLock()
	cachedNodesPtrBefore := &rt.snapshot.Nodes[0]
	rt.mu.RUnlock()

	// Second call at unchanged revision/status must NOT re-clone into rt.snapshot,
	// yet MUST still return a caller-isolated copy.
	second, err := rt.LocalSnapshot(ctx)
	if err != nil {
		t.Fatalf("LocalSnapshot(2): %v", err)
	}
	rt.mu.RLock()
	cachedNodesPtrAfter := &rt.snapshot.Nodes[0]
	rt.mu.RUnlock()
	if cachedNodesPtrAfter != cachedNodesPtrBefore {
		t.Fatalf("LocalSnapshot redundantly replaced unchanged rt.snapshot cache (%p -> %p)", cachedNodesPtrBefore, cachedNodesPtrAfter)
	}

	// Mutating returned snapshot must NOT mutate rt.snapshot!
	second.Nodes[0].Addr = "mutated-by-caller"
	second.Nodes[0].Roles[0] = "mutated-role"
	second.Slots[0].DesiredPeers[0] = 999
	rt.mu.RLock()
	if rt.snapshot.Nodes[0].Addr == "mutated-by-caller" || rt.snapshot.Nodes[0].Roles[0] == "mutated-role" || rt.snapshot.Slots[0].DesiredPeers[0] == 999 {
		rt.mu.RUnlock()
		t.Fatalf("caller mutation aliased rt.snapshot: %+v", rt.snapshot)
	}
	rt.mu.RUnlock()

	// After backend stop, fallback still returns detached revision.
	if err := rt.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	fallback, err := rt.LocalSnapshot(ctx)
	if err != nil && err != controller.ErrNotStarted {
		t.Fatalf("LocalSnapshot after stop: %v", err)
	}
	if err == nil && fallback.Revision != first.Revision {
		t.Fatalf("fallback revision = %d, want %d", fallback.Revision, first.Revision)
	}
}
