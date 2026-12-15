package cluster

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/channels"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/control"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/routing"
	"github.com/stretchr/testify/require"
)

type wakeAndFastControlStub struct {
	*control.StaticController

	mu                       sync.Mutex
	presenceSeq              uint64
	wake                     chan struct{}
	watchCalls               atomic.Int64
	watchWakeCalls           atomic.Int64
	localSnapshotCalls       atomic.Int64
	ifPresenceUnchangedCalls atomic.Int64
	withoutPresenceCalls     atomic.Int64
	hasLocalTasksCalls       atomic.Int64
}

func newWakeAndFastControlStub(initial control.Snapshot) *wakeAndFastControlStub {
	return &wakeAndFastControlStub{
		StaticController: control.NewStaticController(initial),
		presenceSeq:      1,
		wake:             make(chan struct{}, 1),
	}
}

func (s *wakeAndFastControlStub) Watch() <-chan control.SnapshotEvent {
	s.watchCalls.Add(1)
	return s.StaticController.Watch()
}

func (s *wakeAndFastControlStub) WatchWake() <-chan struct{} {
	s.watchWakeCalls.Add(1)
	return s.wake
}

func (s *wakeAndFastControlStub) LocalSnapshot(ctx context.Context) (control.Snapshot, error) {
	s.localSnapshotCalls.Add(1)
	return s.StaticController.LocalSnapshot(ctx)
}

func (s *wakeAndFastControlStub) HasLocalTasks(ctx context.Context) (bool, error) {
	s.hasLocalTasksCalls.Add(1)
	snap, err := s.StaticController.LocalSnapshot(ctx)
	if err != nil {
		return false, err
	}
	return len(snap.Tasks) > 0, nil
}

func (s *wakeAndFastControlStub) LocalSnapshotWithoutPresence(ctx context.Context) (control.Snapshot, error) {
	s.withoutPresenceCalls.Add(1)
	snap, err := s.StaticController.LocalSnapshot(ctx)
	if err != nil {
		return control.Snapshot{}, err
	}
	snap.Presence = nil
	snap.PresenceRosterCurrent = false
	return snap, nil
}

func (s *wakeAndFastControlStub) LocalSnapshotIfPresenceUnchanged(ctx context.Context, lastPresenceSeq uint64) (control.Snapshot, uint64, bool, error) {
	s.ifPresenceUnchangedCalls.Add(1)
	s.mu.Lock()
	seq := s.presenceSeq
	s.mu.Unlock()
	snap, err := s.StaticController.LocalSnapshot(ctx)
	if err != nil {
		return control.Snapshot{}, 0, false, err
	}
	if lastPresenceSeq != 0 && lastPresenceSeq == seq {
		snap.Presence = nil
		snap.PresenceRosterCurrent = false
		return snap, seq, true, nil
	}
	return snap, seq, false, nil
}

func (s *wakeAndFastControlStub) publishHealth(next control.Snapshot) error {
	if err := s.StaticController.Publish(next); err != nil {
		return err
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return nil
}

func (s *wakeAndFastControlStub) publishPresenceChange(next control.Snapshot) error {
	s.mu.Lock()
	s.presenceSeq++
	s.mu.Unlock()
	if err := s.StaticController.Publish(next); err != nil {
		return err
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return nil
}

// TestNodeControlWakeAndPresenceReuseOptContract verifies failure modes for
// Node's WatchWake, LocalSnapshotIfPresenceUnchanged, HasLocalTasks, and
// ControlSnapshotWithoutPresence wiring before implementation:
//  1. startWatchLoop uses WatchWake() instead of Watch() when supported.
//  2. refreshControlSnapshot reuses Node.controlSnapshot.Presence &
//     PresenceRosterCurrent across equal-presenceSeq health refreshes while
//     preserving LocalControlSnapshot and SnapshotObserver mutation isolation.
//  3. Advancing presenceSeq refreshes Node.controlSnapshot.Presence faithfully.
//  4. applySnapshot (external/non-seq) resets controlPresenceSeq so a stale
//     reused snapshot cannot reattach old Presence.
//  5. startTaskReconcileLoop short-circuits idle ticks via HasLocalTasks without
//     calling LocalSnapshot.
//  6. ControlSnapshotWithoutPresence serves RepairScanner without cloning Presence.
func TestNodeControlWakeAndPresenceReuseOptContract(t *testing.T) {
	initial := buildLargeControlSnapshot(16)
	initial.Nodes = append(initial.Nodes, control.Node{
		NodeID:         3,
		Addr:           "127.0.0.1:7003",
		Roles:          []control.Role{control.RoleData},
		Status:         control.NodeAlive,
		JoinState:      control.NodeJoinStateActive,
		CapacityWeight: 100,
		Health:         initial.Nodes[1].Health,
	})
	initial.Tasks = nil
	initial.PresenceRosterCurrent = true
	stub := newWakeAndFastControlStub(initial)
	obs := &mutatingSnapshotObserver{}
	node := &Node{
		cfg: Config{
			NodeID: 1,
			Control: ControlConfig{
				SnapshotObserver: obs,
			},
			Slots: SlotConfig{TickInterval: 5 * time.Millisecond},
		},
		control: stub,
		router:  routing.NewRouter(),
		tasks:   &recordingTaskExecutor{},
	}
	node.started.Store(true)

	// 1. Initial refresh loads full Presence and records presenceSeq=1.
	require.NoError(t, node.refreshControlSnapshot(context.Background()))
	require.Equal(t, int64(1), stub.ifPresenceUnchangedCalls.Load())
	require.Zero(t, stub.localSnapshotCalls.Load())
	got1, err := node.LocalControlSnapshot(context.Background())
	require.NoError(t, err)
	require.NotNil(t, got1.Presence)
	require.True(t, got1.PresenceRosterCurrent)
	require.Equal(t, uint64(200), got1.Presence.Generations[0].Generation)

	// Capture internal Presence pointer before health-only refresh.
	node.mu.RLock()
	presPtrBefore := node.controlSnapshot.Presence
	node.mu.RUnlock()
	require.NotNil(t, presPtrBefore)

	// 2. Start watch loop: must use WatchWake(), NOT Watch().
	node.startWatchLoop()
	defer node.stopWatchLoop()
	require.Equal(t, int64(1), stub.watchWakeCalls.Load())
	require.Zero(t, stub.watchCalls.Load())

	// Publish health-only update (same presenceSeq=1): watch loop wakes and reuses Presence pointer.
	healthUpdate := initial.Clone()
	healthUpdate.Nodes[0].Health.ReportSeq = 777
	require.NoError(t, stub.publishHealth(healthUpdate))
	waitUntil(t, func() bool {
		snap, err := node.LocalControlSnapshot(context.Background())
		return err == nil && snap.Nodes[0].Health.ReportSeq == 777
	})
	node.mu.RLock()
	presPtrAfter := node.controlSnapshot.Presence
	rosterAfter := node.controlSnapshot.PresenceRosterCurrent
	node.mu.RUnlock()
	require.Same(t, presPtrBefore, presPtrAfter, "health-only refresh must carry forward detached Presence pointer")
	require.True(t, rosterAfter, "health-only refresh must preserve PresenceRosterCurrent")
	require.Equal(t, uint64(200), presPtrAfter.Generations[0].Generation, "mutating observer must not alias reused Presence")

	// 3. Publish Presence change (presenceSeq=2): must install new Presence.
	presUpdate := healthUpdate.Clone()
	presUpdate.Revision++
	presUpdate.Presence.Generations[0].Generation = 555
	require.NoError(t, stub.publishPresenceChange(presUpdate))
	waitUntil(t, func() bool {
		snap, err := node.LocalControlSnapshot(context.Background())
		return err == nil && snap.Revision == presUpdate.Revision && snap.Presence != nil && snap.Presence.Generations[0].Generation == 555
	})

	// 4. applySnapshot resets controlPresenceSeq so reusing an older seq is impossible.
	manual := presUpdate.Clone()
	manual.Revision++
	manual.Presence.Generations[0].Generation = 666
	require.NoError(t, node.applySnapshot(context.Background(), manual))
	node.mu.RLock()
	require.Zero(t, node.controlPresenceSeq)
	node.mu.RUnlock()

	// 5. Task reconcile loop uses HasLocalTasks when idle without calling LocalSnapshot.
	localBefore := stub.localSnapshotCalls.Load()
	node.startTaskReconcileLoop()
	defer node.stopTaskReconcileLoop()
	node.requestTaskReconcile()
	waitUntil(t, func() bool { return stub.hasLocalTasksCalls.Load() > 0 })
	require.Equal(t, localBefore, stub.localSnapshotCalls.Load(), "idle task reconcile must not call full LocalSnapshot")

	// 6. ControlSnapshotWithoutPresence delegates to LocalSnapshotWithoutPresence and works for RepairScanner.
	noPresSnap, err := node.ControlSnapshotWithoutPresence(context.Background())
	require.NoError(t, err)
	require.Nil(t, noPresSnap.Presence)
	require.Equal(t, uint64(777), noPresSnap.Nodes[0].Health.ReportSeq)
	require.Equal(t, int64(1), stub.withoutPresenceCalls.Load())
	var _ channels.RepairScannerSource = node
}
