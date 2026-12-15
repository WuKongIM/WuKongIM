package control

import (
	"context"
	"testing"
	"time"

	controller "github.com/WuKongIM/WuKongIM/pkg/controller"
)

// TestRuntimeWakeAndPresenceReuseOptContract verifies failure modes for
// control.Runtime.WatchWake, HasLocalTasks, LocalSnapshotWithoutPresence,
// and LocalSnapshotIfPresenceUnchanged before implementation:
//  1. Wake-only mode (WatchWake called, Watch not called) signals WatchWake on
//     health reports without populating/cloning SnapshotEvent into rt.watch.
//  2. Legacy Watch() mode continues to deliver detached SnapshotEvents.
//  3. LocalSnapshotIfPresenceUnchanged returns reused == true across health
//     reports while preserving rt.snapshot.Presence for post-Stop fallback.
//  4. HasLocalTasks returns (false, nil) with 0 allocs when idle.
//  5. LocalSnapshotWithoutPresence omits Presence while preserving fresh health.
func TestRuntimeWakeAndPresenceReuseOptContract(t *testing.T) {
	rt, err := NewRuntime(RuntimeConfig{
		NodeID:           1,
		Addr:             "n1",
		StateDir:         t.TempDir(),
		ClusterID:        "cluster-wake-presence-reuse",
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
	wake := rt.WatchWake()
	if err := rt.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = rt.Stop(ctx) }()

	// Wait for bootstrap snapshot to become visible.
	deadline := time.Now().Add(5 * time.Second)
	var snap1 Snapshot
	var seq1 uint64
	for time.Now().Before(deadline) {
		s, seq, reused, lerr := rt.LocalSnapshotIfPresenceUnchanged(ctx, 0)
		if lerr == nil && s.Revision > 0 && len(s.Nodes) > 0 {
			if reused {
				t.Fatalf("initial call with lastSeq=0 must not report reused=true")
			}
			snap1, seq1 = s, seq
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if snap1.Revision == 0 || seq1 == 0 {
		t.Fatalf("timed out waiting for bootstrap snapshot (rev=%d, seq=%d)", snap1.Revision, seq1)
	}

	// Drain any startup wake or startup watch event.
	for {
		select {
		case <-wake:
		case <-rt.watch:
		default:
			goto drained
		}
	}
drained:

	// Report node health: must signal WatchWake without pushing into rt.watch!
	if err := rt.ReportNode(ctx, NodeReport{
		NodeID:                  1,
		Status:                  NodeAlive,
		RuntimeReady:            true,
		ObservedControlRevision: snap1.Revision,
		ReportSeq:               42,
	}); err != nil {
		t.Fatalf("ReportNode: %v", err)
	}
	select {
	case <-wake:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for WatchWake after ReportNode")
	}
	if got := len(rt.watch); got != 0 {
		t.Fatalf("wake-only mode populated rt.watch with %d events, want 0", got)
	}

	// LocalSnapshotIfPresenceUnchanged with seq1 must report reused == true and fresh ReportSeq.
	snap2, seq2, reused2, err := rt.LocalSnapshotIfPresenceUnchanged(ctx, seq1)
	if err != nil {
		t.Fatalf("LocalSnapshotIfPresenceUnchanged: %v", err)
	}
	if !reused2 || seq2 != seq1 {
		t.Fatalf("expected reused=true seq=%d, got reused=%v seq=%d", seq1, reused2, seq2)
	}
	if snap2.Presence != nil {
		t.Fatalf("reused snapshot must omit Presence, got %+v", snap2.Presence)
	}
	if snap2.Nodes[0].Health.ReportSeq != 42 {
		t.Fatalf("ReportSeq = %d, want 42", snap2.Nodes[0].Health.ReportSeq)
	}

	// LocalSnapshotWithoutPresence must return fresh health and Presence == nil.
	noPres, err := rt.LocalSnapshotWithoutPresence(ctx)
	if err != nil {
		t.Fatalf("LocalSnapshotWithoutPresence: %v", err)
	}
	if noPres.Presence != nil || noPres.Nodes[0].Health.ReportSeq != 42 {
		t.Fatalf("LocalSnapshotWithoutPresence = %+v", noPres)
	}

	// HasLocalTasks must match snap1.Tasks and allocate 0 times.
	hasTasks, err := rt.HasLocalTasks(ctx)
	if err != nil {
		t.Fatalf("HasLocalTasks: %v", err)
	}
	if hasTasks != (len(snap1.Tasks) > 0) {
		t.Fatalf("HasLocalTasks() = %v, want %v (tasks=%d)", hasTasks, len(snap1.Tasks) > 0, len(snap1.Tasks))
	}
	allocs := testing.AllocsPerRun(20, func() {
		_, _ = rt.HasLocalTasks(ctx)
	})
	if allocs != 0 {
		t.Fatalf("HasLocalTasks allocs/op = %.1f, want 0", allocs)
	}
	for _, task := range snap1.Tasks {
		if err := rt.ReportTaskProgress(ctx, TaskProgress{
			TaskID:            task.TaskID,
			SlotID:            task.SlotID,
			TaskKind:          controller.TaskKind(task.Kind),
			ConfigEpoch:       task.ConfigEpoch,
			TaskAttempt:       task.Attempt,
			ParticipantNodeID: 1,
			Status:            controller.TaskParticipantStatusDone,
		}); err != nil {
			t.Fatalf("ReportTaskProgress(%s): %v", task.TaskID, err)
		}
		if err := rt.CompleteTask(ctx, TaskResult{
			TaskID:      task.TaskID,
			SlotID:      task.SlotID,
			TaskKind:    controller.TaskKind(task.Kind),
			ConfigEpoch: task.ConfigEpoch,
			Attempt:     task.Attempt,
		}); err != nil {
			t.Fatalf("CompleteTask(%s): %v", task.TaskID, err)
		}
	}
	taskDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(taskDeadline) {
		hasTasksAfterComplete, err := rt.HasLocalTasks(ctx)
		if err != nil {
			t.Fatalf("HasLocalTasks(after complete): %v", err)
		}
		if !hasTasksAfterComplete {
			goto tasksCleared
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("expected HasLocalTasks() == false after completing bootstrap tasks")
tasksCleared:

	// Calling Watch() re-enables full SnapshotEvent delivery on subsequent ReportNode.
	watchCh := rt.Watch()
	if err := rt.ReportNode(ctx, NodeReport{
		NodeID:                  1,
		Status:                  NodeAlive,
		RuntimeReady:            true,
		ObservedControlRevision: snap1.Revision,
		ReportSeq:               43,
	}); err != nil {
		t.Fatalf("ReportNode(2): %v", err)
	}
	select {
	case ev := <-watchCh:
		if ev.Snapshot.Nodes[0].Health.ReportSeq != 43 {
			t.Fatalf("Watch event ReportSeq = %d, want 43", ev.Snapshot.Nodes[0].Health.ReportSeq)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SnapshotEvent after calling Watch()")
	}

	// After Stop(), fallback LocalSnapshot still returns the latest ReportSeq.
	if err := rt.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	fb, err := rt.LocalSnapshot(ctx)
	if err != nil && err != controller.ErrNotStarted {
		t.Fatalf("LocalSnapshot after stop: %v", err)
	}
	if err == nil && fb.Nodes[0].Health.ReportSeq != 43 {
		t.Fatalf("post-stop fallback ReportSeq = %d, want 43", fb.Nodes[0].Health.ReportSeq)
	}
}
