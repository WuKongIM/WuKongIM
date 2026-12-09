package backup

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/controller"
)

type stubEpochController struct {
	revision   atomic.Uint64
	epoch      atomic.Uint64
	localCalls atomic.Int64
	fastCalls  atomic.Int64
}

func (s *stubEpochController) LocalState(context.Context) (controller.ClusterState, error) {
	s.localCalls.Add(1)
	return controller.ClusterState{
		Revision:        s.revision.Load(),
		ScheduledBackup: &controller.ScheduledBackupState{ManagerSessionEpoch: s.epoch.Load()},
	}, nil
}

func (s *stubEpochController) LocalBackupSessionEpoch(context.Context) (uint64, uint64, error) {
	s.fastCalls.Add(1)
	return s.revision.Load(), s.epoch.Load(), nil
}

func (s *stubEpochController) ReplaceScheduledBackupState(context.Context, uint64, controller.ScheduledBackupState) error {
	return nil
}

func (s *stubEpochController) BackupControllerFence(context.Context) (uint64, uint64, error) {
	return 1, 1, nil
}

func TestScheduledControllerStateStoreManagerSessionEpochFastPathAndReadYourWrites(t *testing.T) {
	ctrl := &stubEpochController{}
	ctrl.revision.Store(10)
	ctrl.epoch.Store(7)

	store, err := NewScheduledControllerStateStore(ctrl)
	if err != nil {
		t.Fatalf("NewScheduledControllerStateStore: %v", err)
	}
	ctx := context.Background()

	epoch, err := store.ManagerSessionEpoch(ctx)
	if err != nil {
		t.Fatalf("ManagerSessionEpoch: %v", err)
	}
	if epoch != 7 || ctrl.localCalls.Load() != 0 || ctrl.fastCalls.Load() != 1 {
		t.Fatalf("got epoch=%d localCalls=%d fastCalls=%d, want 7/0/1", epoch, ctrl.localCalls.Load(), ctrl.fastCalls.Load())
	}

	// Verify read-your-writes minimumRevision wait on the fast path.
	store.minimumRevision.Store(12)
	go func() {
		time.Sleep(25 * time.Millisecond)
		ctrl.epoch.Store(9)
		ctrl.revision.Store(12)
	}()
	epoch, err = store.ManagerSessionEpoch(ctx)
	if err != nil {
		t.Fatalf("ManagerSessionEpoch(wait): %v", err)
	}
	if epoch != 9 || ctrl.localCalls.Load() != 0 {
		t.Fatalf("after wait got epoch=%d localCalls=%d, want 9/0", epoch, ctrl.localCalls.Load())
	}
}
