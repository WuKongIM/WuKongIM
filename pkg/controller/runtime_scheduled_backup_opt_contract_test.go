package controller

import (
	"context"
	"testing"
)

// TestRuntimeLocalScheduledBackupStateOptContract defines all failure modes for
// reading Revision and detached ScheduledBackupState without cloning full
// ClusterState (including 256 PresenceState.Generations) before implementation:
//  1. When ScheduledBackup is nil, returns (revision, nil, nil) with 0 allocs/op.
//  2. When ScheduledBackup is populated, returns a completely detached clone
//     so caller mutations cannot affect Runtime.state.
//  3. Canceled context returns context.Canceled immediately.
func TestRuntimeLocalScheduledBackupStateOptContract(t *testing.T) {
	gens := make([]PresenceGeneration, 256)
	for i := range gens {
		gens[i] = PresenceGeneration{
			Fence:      PresenceFence{HashSlot: uint16(i), SlotID: 1, LeaderNodeID: 1, LeaderTerm: 1, ConfigEpoch: 1},
			Generation: uint64(i + 1),
		}
	}
	rt := &Runtime{
		state: ClusterState{
			Revision: 77,
			Presence: &PresenceState{
				RosterRevision: 1,
				Generations:    gens,
			},
		},
	}

	ctx := context.Background()
	rev, sb, err := rt.LocalScheduledBackupState(ctx)
	if err != nil || rev != 77 || sb != nil {
		t.Fatalf("LocalScheduledBackupState(nil) = (%d, %+v, %v), want (77, nil, nil)", rev, sb, err)
	}

	allocs := testing.AllocsPerRun(50, func() {
		r, s, e := rt.LocalScheduledBackupState(ctx)
		if e != nil || r != 77 || s != nil {
			t.Fatalf("unexpected (%d, %+v, %v)", r, s, e)
		}
	})
	if allocs != 0 {
		t.Fatalf("LocalScheduledBackupState(nil) allocs/op = %.1f, want 0", allocs)
	}

	rt.mu.Lock()
	rt.state.Revision = 88
	rt.state.ScheduledBackup = &ScheduledBackupState{ManagerSessionEpoch: 5}
	rt.mu.Unlock()

	rev, sb, err = rt.LocalScheduledBackupState(ctx)
	if err != nil || rev != 88 || sb == nil || sb.ManagerSessionEpoch != 5 {
		t.Fatalf("LocalScheduledBackupState(populated) = (%d, %+v, %v)", rev, sb, err)
	}
	sb.ManagerSessionEpoch = 999
	rt.mu.RLock()
	still := rt.state.ScheduledBackup.ManagerSessionEpoch
	rt.mu.RUnlock()
	if still != 5 {
		t.Fatalf("caller mutation aliased runtime ScheduledBackup: got %d, want 5", still)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := rt.LocalScheduledBackupState(canceled); err != context.Canceled {
		t.Fatalf("canceled err = %v, want context.Canceled", err)
	}
}
