package tasks

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/control"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
)

type summaryAwarePreferredLeaderRuntime struct {
	*recordingPreferredLeaderRuntime
	summaryCalls atomic.Int64
	statusCalls  atomic.Int64
	summaryErr   error
}

func (r *summaryAwarePreferredLeaderRuntime) LeaderSummary(slotID multiraft.SlotID) (multiraft.LeaderSummary, error) {
	r.summaryCalls.Add(1)
	if r.summaryErr != nil {
		return multiraft.LeaderSummary{}, r.summaryErr
	}
	st, err := r.recordingPreferredLeaderRuntime.Status(slotID)
	if err != nil {
		return multiraft.LeaderSummary{}, err
	}
	return multiraft.LeaderSummary{
		SlotID:   st.SlotID,
		NodeID:   st.NodeID,
		LeaderID: st.LeaderID,
		Term:     st.Term,
		Role:     st.Role,
	}, nil
}

func (r *summaryAwarePreferredLeaderRuntime) Status(slotID multiraft.SlotID) (multiraft.Status, error) {
	r.statusCalls.Add(1)
	return r.recordingPreferredLeaderRuntime.Status(slotID)
}

// TestPreferredLeaderReconcilerSummaryFastPathOptContract defines all failure
// modes for avoiding Status() snapshot allocations on steady-state slots and
// skipping pruneAttempts map allocation when attempts is empty:
//  1. Steady-state matched preferred-leader slots and follower slots use
//     LeaderSummary with 0 Status() calls and 0 allocs/op.
//  2. Non-preferred local-leader slots fall through to Status() for voter
//     verification and leadership transfer.
//  3. LeaderSummary errors propagate identically to Status() errors.
//  4. pruneAttempts still removes stale slot cooldowns when r.attempts is non-empty.
func TestPreferredLeaderReconcilerSummaryFastPathOptContract(t *testing.T) {
	steadySnapshot := control.Snapshot{
		Revision: 5,
		Slots: []control.SlotAssignment{
			{SlotID: 1, DesiredPeers: []uint64{1, 2, 3}, ConfigEpoch: 2, PreferredLeader: 1},
			{SlotID: 2, DesiredPeers: []uint64{1, 2, 3}, ConfigEpoch: 2, PreferredLeader: 2},
			{SlotID: 3, DesiredPeers: []uint64{1, 2, 3}, ConfigEpoch: 2, PreferredLeader: 3},
		},
	}
	rt := &summaryAwarePreferredLeaderRuntime{
		recordingPreferredLeaderRuntime: &recordingPreferredLeaderRuntime{
			statuses: map[multiraft.SlotID]multiraft.Status{
				1: preferredLeaderStatus(1, 9, 1, 2, 3),
				2: preferredLeaderStatus(2, 9, 1, 2, 3),
				3: preferredLeaderStatus(3, 9, 1, 2, 3),
			},
		},
	}
	reconciler := NewPreferredLeaderReconciler(PreferredLeaderReconcilerConfig{
		LocalNode:   1,
		Runtime:     rt,
		Cooldown:    time.Minute,
		IntentGuard: currentPreferredLeaderIntent,
	})

	ctx := context.Background()
	if err := reconciler.Reconcile(ctx, steadySnapshot); err != nil {
		t.Fatalf("steady Reconcile(): %v", err)
	}
	if rt.summaryCalls.Load() != 3 {
		t.Fatalf("summaryCalls = %d, want 3", rt.summaryCalls.Load())
	}
	if rt.statusCalls.Load() != 0 {
		t.Fatalf("statusCalls = %d, want 0 on steady-state matched/follower slots", rt.statusCalls.Load())
	}

	if !raceEnabled {
		allocs := testing.AllocsPerRun(200, func() {
			if err := reconciler.Reconcile(ctx, steadySnapshot); err != nil {
				t.Fatalf("Reconcile(): %v", err)
			}
		})
		if allocs != 0 {
			t.Fatalf("steady-state Reconcile() allocs = %.1f/op, want 0", allocs)
		}
	}

	// Non-preferred local leader must still fall through to Status() + transfer.
	mismatchRT := &summaryAwarePreferredLeaderRuntime{
		recordingPreferredLeaderRuntime: &recordingPreferredLeaderRuntime{
			statuses: map[multiraft.SlotID]multiraft.Status{
				1: preferredLeaderStatus(1, 7, 1, 2, 3),
			},
			decision: multiraft.PreferredLeaderTransferStarted,
		},
	}
	mismatchRec := NewPreferredLeaderReconciler(PreferredLeaderReconcilerConfig{
		LocalNode:   1,
		Runtime:     mismatchRT,
		Cooldown:    time.Minute,
		IntentGuard: currentPreferredLeaderIntent,
	})
	if err := mismatchRec.Reconcile(ctx, preferredLeaderSnapshot()); err != nil {
		t.Fatalf("mismatch Reconcile(): %v", err)
	}
	if mismatchRT.summaryCalls.Load() != 1 || mismatchRT.statusCalls.Load() != 1 {
		t.Fatalf("mismatch calls: summary=%d status=%d, want 1 and 1", mismatchRT.summaryCalls.Load(), mismatchRT.statusCalls.Load())
	}
	if len(mismatchRT.Calls()) != 1 {
		t.Fatalf("expected 1 transfer call, got %d", len(mismatchRT.Calls()))
	}

	// pruneAttempts must still drop stale slot IDs when attempts map is non-empty.
	mismatchRec.mu.Lock()
	mismatchRec.attempts[999] = preferredLeaderAttempt{at: time.Now()}
	mismatchRec.mu.Unlock()
	mismatchRec.pruneAttempts(steadySnapshot.Slots)
	mismatchRec.mu.Lock()
	_, staleExists := mismatchRec.attempts[999]
	mismatchRec.mu.Unlock()
	if staleExists {
		t.Fatal("pruneAttempts failed to delete stale slot 999")
	}

	// LeaderSummary error propagates identically.
	wantErr := errors.New("summary failed")
	rt.summaryErr = wantErr
	if err := reconciler.Reconcile(ctx, steadySnapshot); !errors.Is(err, wantErr) {
		t.Fatalf("Reconcile() error = %v, want %v", err, wantErr)
	}
}
