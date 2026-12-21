package proxy

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/stretchr/testify/require"
)

type derivedTimeoutBarrierCluster struct {
	*sendPermissionTestCluster
}

func (c *derivedTimeoutBarrierCluster) ReadSlotBarrier(ctx context.Context, s multiraft.SlotID) error {
	// Mirror pkg/cluster.Node.ReadSlotBarrier -> withBoundedTimeout(ctx, 5s)
	// when the cohort context carries a longer deadline (30s default), which
	// observes ctx.Done() and spawns Go's context.propagateCancel goroutine.
	childCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return c.sendPermissionTestCluster.ReadSlotBarrier(childCtx, s)
}

// TestSendPermissionCohortExecContextRecycleContract locks down every safety
// and performance invariant of embedded cohortExecContext lifecycle during
// sendPermissionCohort recycling:
//  1. Deriving context.WithTimeout from the cohort execution context inside
//     local barrier reads must never race with cohort recycling or trigger
//     "panic: context: internal error: missing cancel error".
//  2. Once Done() has been observed (active or already terminated), the cohort
//     must retire instead of resetting in place, preserving Err() permanently.
//  3. Once an armed exec timer fires (or fails clean disarm), the cohort must
//     retire instead of resetting in place while timer.fire() may still run.
//  4. When Done() is never observed and an InstallCancelNotify timer is cleanly
//     disarmed by c.cancel(), the cohort still recycles into the pool.
//  5. Once CloseSendPermissionReads marks the pool closed, recycling must not
//     zero the cohort in place or erase c.execCtx.Err().
func TestSendPermissionCohortExecContextRecycleContract(t *testing.T) {
	db, err := metadb.Open(t.TempDir())
	require.NoError(t, err)
	defer db.Close()

	wb := db.NewWriteBatch()
	_, err = wb.ApplySendBan(1, metadb.SendBanMutation{UID: "u", SendBan: 1})
	require.NoError(t, err)
	require.NoError(t, wb.Commit())
	require.NoError(t, wb.Close())

	t.Run("derived_timer_ctx_across_recycle_never_panics_or_races", func(t *testing.T) {
		cluster := &derivedTimeoutBarrierCluster{
			sendPermissionTestCluster: &sendPermissionTestCluster{node: 2},
		}
		store := New(cluster, db)
		store.permissionCohortWindow = time.Millisecond
		defer store.CloseSendPermissionReads()

		reads := []PermissionMetadataRead{
			{Kind: PermissionMetadataReadUserSendPolicy, UID: "u"},
		}
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				var dst [2]PermissionMetadataReadResult
				for i := 0; i < 60; i++ {
					out := store.ReadSendPermissionMetadataBatchInto(context.Background(), reads, dst[:0])
					require.Len(t, out, 1)
					require.NoError(t, out[0].Err)
					require.True(t, out[0].Found)
				}
			}()
		}
		wg.Wait()
	})

	t.Run("retires_cohort_after_done_observed_and_preserves_err", func(t *testing.T) {
		store := &Store{}
		execCtx := &cohortExecContext{store: store}
		c := &sendPermissionCohort{seal: make(chan struct{}, 1), execCtx: execCtx}
		c.execCtx.setDeadline(time.Now().Add(time.Minute))

		doneCh := execCtx.Done()
		require.NotNil(t, doneCh)
		childCtx, childCancel := context.WithTimeout(execCtx, time.Minute)
		defer childCancel()

		store.permissionCohortMu.Lock()
		c.cancel()
		store.recycleSendPermissionCohortLocked(c)
		execPoolLen := len(store.permissionExecCtxPool)
		store.permissionCohortMu.Unlock()

		require.Equal(t, 0, execPoolLen, "execCtx with observed Done() must not be recycled")
		<-doneCh
		<-childCtx.Done()
		require.ErrorIs(t, childCtx.Err(), context.Canceled)
		require.ErrorIs(t, execCtx.Err(), context.Canceled)

		// Even when Done() is first observed after cancel(), recycling must retire
		// the execCtx so late callers never observe a reset Err().
		execCtx2 := &cohortExecContext{store: store}
		c2 := &sendPermissionCohort{seal: make(chan struct{}, 1), execCtx: execCtx2}
		c2.execCtx.setDeadline(time.Now().Add(time.Minute))
		c2.cancel()
		<-execCtx2.Done()

		store.permissionCohortMu.Lock()
		store.recycleSendPermissionCohortLocked(c2)
		execPoolLen2 := len(store.permissionExecCtxPool)
		store.permissionCohortMu.Unlock()

		require.Equal(t, 0, execPoolLen2)
		require.ErrorIs(t, execCtx2.Err(), context.Canceled)
		store.CloseSendPermissionReads()
	})

	t.Run("retires_cohort_when_exec_timer_fires", func(t *testing.T) {
		store := &Store{}
		execCtx := &cohortExecContext{store: store}
		c := &sendPermissionCohort{seal: make(chan struct{}, 1), execCtx: execCtx}
		c.execCtx.setDeadline(time.Now().Add(2 * time.Millisecond))

		fired := make(chan struct{}, 1)
		installed, alreadyDone := execCtx.InstallCancelNotify(func() {
			select {
			case fired <- struct{}{}:
			default:
			}
		})
		require.True(t, installed)
		require.False(t, alreadyDone)

		select {
		case <-fired:
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for cohort exec timer expiry")
		}
		require.ErrorIs(t, execCtx.Err(), context.DeadlineExceeded)

		store.permissionCohortMu.Lock()
		c.cancel()
		store.recycleSendPermissionCohortLocked(c)
		execPoolLen := len(store.permissionExecCtxPool)
		store.permissionCohortMu.Unlock()

		require.Equal(t, 0, execPoolLen, "execCtx whose exec timer fired must retire")
		require.ErrorIs(t, execCtx.Err(), context.DeadlineExceeded)
		store.CloseSendPermissionReads()
	})

	t.Run("recycles_cohort_when_only_install_cancel_notify_used_and_disarmed", func(t *testing.T) {
		store := &Store{}
		execCtx := &cohortExecContext{store: store}
		c := &sendPermissionCohort{seal: make(chan struct{}, 1), execCtx: execCtx}
		c.execCtx.setDeadline(time.Now().Add(time.Minute))

		var woke atomic.Int32
		installed, alreadyDone := execCtx.InstallCancelNotify(func() {
			woke.Add(1)
		})
		require.True(t, installed)
		require.False(t, alreadyDone)
		execCtx.DetachCancelNotify()

		store.permissionCohortMu.Lock()
		c.cancel()
		store.recycleSendPermissionCohortLocked(c)
		poolLen := len(store.permissionCohortPool)
		execPoolLen := len(store.permissionExecCtxPool)
		store.permissionCohortMu.Unlock()

		require.Equal(t, 0, int(woke.Load()))
		require.Equal(t, 1, poolLen, "cohort without Done() and with cleanly disarmed timer must recycle")
		require.Equal(t, 1, execPoolLen, "execCtx without Done() and with cleanly disarmed timer must recycle")
		store.CloseSendPermissionReads()
	})

	t.Run("closed_store_does_not_mutate_cohort_on_recycle", func(t *testing.T) {
		store := &Store{}
		store.CloseSendPermissionReads()

		execCtx := &cohortExecContext{store: store}
		c := &sendPermissionCohort{seal: make(chan struct{}, 1), execCtx: execCtx}
		c.execCtx.setDeadline(time.Now().Add(time.Minute))
		c.cancel()

		store.permissionCohortMu.Lock()
		store.recycleSendPermissionCohortLocked(c)
		poolLen := len(store.permissionCohortPool)
		execPoolLen := len(store.permissionExecCtxPool)
		store.permissionCohortMu.Unlock()

		require.Equal(t, 0, poolLen)
		require.Equal(t, 0, execPoolLen)
		require.ErrorIs(t, execCtx.Err(), context.Canceled)
	})
}
