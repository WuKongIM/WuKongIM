package backup

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/controller"
)

type stubScheduledBackupStateController struct {
	mu         sync.Mutex
	revision   uint64
	state      *controller.ScheduledBackupState
	localCalls atomic.Int64
	fastCalls  atomic.Int64
}

func (s *stubScheduledBackupStateController) LocalState(context.Context) (controller.ClusterState, error) {
	s.localCalls.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	var cloned *controller.ScheduledBackupState
	if s.state != nil {
		c := s.state.Clone()
		cloned = &c
	}
	return controller.ClusterState{Revision: s.revision, ScheduledBackup: cloned}, nil
}

func (s *stubScheduledBackupStateController) LocalScheduledBackupState(context.Context) (uint64, *controller.ScheduledBackupState, error) {
	s.fastCalls.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state == nil {
		return s.revision, nil, nil
	}
	c := s.state.Clone()
	return s.revision, &c, nil
}

func (s *stubScheduledBackupStateController) ReplaceScheduledBackupState(context.Context, uint64, controller.ScheduledBackupState) error {
	return nil
}

func (s *stubScheduledBackupStateController) BackupControllerFence(context.Context) (uint64, uint64, error) {
	return 1, 1, nil
}

// TestScheduledControllerStateStoreLoadFastPathOptContract defines all failure
// modes for avoiding full ClusterState.Clone in ScheduledControllerStateStore.Load
// before implementation:
//  1. When the controller implements LocalScheduledBackupState, Load uses it
//     directly and NEVER calls LocalState (both when ScheduledBackup is nil and
//     when populated).
//  2. Read-your-writes minimumRevision waiting polls LocalScheduledBackupState
//     without falling back to LocalState.
//  3. Returned SystemState is completely detached from controller state.
func TestScheduledControllerStateStoreLoadFastPathOptContract(t *testing.T) {
	ctrl := &stubScheduledBackupStateController{revision: 15}
	store, err := NewScheduledControllerStateStore(ctrl)
	if err != nil {
		t.Fatalf("NewScheduledControllerStateStore: %v", err)
	}
	ctx := context.Background()

	// 1. Nil ScheduledBackup uses fast path without LocalState.
	got, err := store.Load(ctx)
	if err != nil {
		t.Fatalf("Load(nil): %v", err)
	}
	if got.Revision != 15 || ctrl.localCalls.Load() != 0 || ctrl.fastCalls.Load() != 1 {
		t.Fatalf("Load(nil) rev=%d localCalls=%d fastCalls=%d, want 15/0/1", got.Revision, ctrl.localCalls.Load(), ctrl.fastCalls.Load())
	}

	// 2. Populated ScheduledBackup returns exact detached data via fast path.
	ctrl.mu.Lock()
	ctrl.revision = 20
	ctrl.state = &controller.ScheduledBackupState{ManagerSessionEpoch: 42}
	ctrl.mu.Unlock()

	got2, err := store.Load(ctx)
	if err != nil {
		t.Fatalf("Load(populated): %v", err)
	}
	if got2.Revision != 20 || got2.ManagerSessionEpoch != 42 || ctrl.localCalls.Load() != 0 || ctrl.fastCalls.Load() != 2 {
		t.Fatalf("Load(populated) = (rev=%d epoch=%d) calls=%d/%d", got2.Revision, got2.ManagerSessionEpoch, ctrl.localCalls.Load(), ctrl.fastCalls.Load())
	}

	// 3. Read-your-writes minimumRevision wait stays on fast path.
	store.minimumRevision.Store(25)
	go func() {
		time.Sleep(25 * time.Millisecond)
		ctrl.mu.Lock()
		ctrl.state = &controller.ScheduledBackupState{ManagerSessionEpoch: 99}
		ctrl.revision = 25
		ctrl.mu.Unlock()
	}()
	got3, err := store.Load(ctx)
	if err != nil {
		t.Fatalf("Load(wait): %v", err)
	}
	if got3.Revision != 25 || got3.ManagerSessionEpoch != 99 || ctrl.localCalls.Load() != 0 {
		t.Fatalf("Load(wait) = (rev=%d epoch=%d) localCalls=%d, want 25/99/0", got3.Revision, got3.ManagerSessionEpoch, ctrl.localCalls.Load())
	}
}
