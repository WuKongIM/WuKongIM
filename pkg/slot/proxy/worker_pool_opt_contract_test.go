package proxy

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/stretchr/testify/require"
)

// TestSlotProxyWorkerPoolsOptContract defines all failure modes for bounded
// persistent worker pools replacing per-batch/per-cohort SafeGo spawns in
// slot/proxy before implementation:
//  1. Store.runSlotMetadataBatchWorkers executes multiple groups in true
//     parallel (proven with a 2-party barrier that deadlocks if serialized)
//     and covers every index exactly once.
//  2. Steady-state bursts through Store.runSlotMetadataBatchWorkers reuse warm
//     workers (bounded spawns << total dispatches) with minimal allocations.
//  3. A panic in one batch task does not leak wg or poison subsequent batches.
//  4. Store.startSendPermissionCohort reuses warm cohort workers across
//     repeated cohorts (bounded spawns << total cohorts).
//  5. Explicit CloseSendPermissionReads() drains all batch and cohort workers
//     cleanly under testing/synctest and is idempotent; idle workers also exit
//     cleanly on idle timeout under testing/synctest when Close is not called.
func TestSlotProxyWorkerPoolsOptContract(t *testing.T) {
	t.Run("batch_workers_parallel_barrier_reuse_and_panic_isolation", func(t *testing.T) {
		store := &Store{}
		defer store.CloseSendPermissionReads()

		// 1. 2-party synchronization barrier proves true concurrent execution.
		gate := make(chan struct{})
		var arrived atomic.Int32
		var seen [2]atomic.Int32
		store.runSlotMetadataBatchWorkers(goruntimeregistry.TaskSlotPermissionBatch, 2, func(i int) {
			seen[i].Add(1)
			if arrived.Add(1) == 2 {
				close(gate)
			}
			select {
			case <-gate:
			case <-time.After(3 * time.Second):
				t.Errorf("batch worker %d timed out waiting for sibling", i)
			}
		})
		require.Equal(t, int32(1), seen[0].Load())
		require.Equal(t, int32(1), seen[1].Load())

		// 2. Steady-state 80 batches must reuse warm workers, not spawn per batch.
		for iter := range 80 {
			var count atomic.Int32
			n := (iter % 4) + 2
			store.runSlotMetadataBatchWorkers(goruntimeregistry.TaskSlotPermissionBatch, n, func(int) {
				count.Add(1)
			})
			require.Equal(t, int32(n), count.Load())
		}
		spawns := store.permissionBatchWorkers.spawns.Load()
		require.GreaterOrEqual(t, spawns, int64(1))
		// Allow a tiny scheduler-preemption margin between d.wg.Done() and the
		// helper re-entering <-taskCh while still proving strong warm reuse across
		// ~200 helper dispatches.
		require.LessOrEqual(t, spawns, int64(2*(permissionBatchSlotWorkers-1)),
			"steady-state sequential multi-group batches must reuse warm helpers, got %d spawns", spawns)

		// Also verify RuntimeMetaBatch uses its own dedicated pool cleanly.
		for range 30 {
			var count atomic.Int32
			store.runSlotMetadataBatchWorkers(goruntimeregistry.TaskSlotRuntimeMetaBatch, 3, func(int) {
				count.Add(1)
			})
			require.Equal(t, int32(3), count.Load())
		}
		rmSpawns := store.runtimeMetaBatchWorkers.spawns.Load()
		require.GreaterOrEqual(t, rmSpawns, int64(1))
		require.LessOrEqual(t, rmSpawns, int64(2*(permissionBatchSlotWorkers-1)))

		// 3. Panic in helper index does not wedge wg or poison later batches.
		var postPanic atomic.Int32
		func() {
			defer func() { _ = recover() }()
			store.runSlotMetadataBatchWorkers(goruntimeregistry.TaskSlotPermissionBatch, 3, func(i int) {
				if i == 1 {
					panic("synthetic batch worker panic")
				}
			})
		}()
		store.runSlotMetadataBatchWorkers(goruntimeregistry.TaskSlotPermissionBatch, 3, func(int) {
			postPanic.Add(1)
		})
		require.Equal(t, int32(3), postPanic.Load())
	})

	t.Run("cohort_workers_reuse_and_synctest_clean_close", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			db, err := metadb.Open(t.TempDir())
			require.NoError(t, err)
			defer func() { _ = db.Close() }()

			store := New(&sendPermissionTestCluster{node: 2}, db)
			store.permissionCohortWindow = 0

			reads := []PermissionMetadataRead{
				{Kind: PermissionMetadataReadUserSendPolicy, UID: "u1"},
				{Kind: PermissionMetadataReadUserSendPolicy, UID: "u2"},
				{Kind: PermissionMetadataReadUserSendPolicy, UID: "u3"},
			}
			var dst [3]PermissionMetadataReadResult
			for range 40 {
				res := store.ReadSendPermissionMetadataBatchInto(context.Background(), reads, dst[:0])
				require.Len(t, res, 3)
				for i := range res {
					require.NoError(t, res[i].Err)
				}
			}
			spawns := store.permissionCohortWorkers.spawns.Load()
			require.GreaterOrEqual(t, spawns, int64(1))
			require.LessOrEqual(t, spawns, int64(4),
				"40 sequential cohorts must reuse warm cohort workers, got %d spawns", spawns)

			// Idempotent close drains all workers cleanly inside synctest bubble.
			store.CloseSendPermissionReads()
			store.CloseSendPermissionReads()
			synctest.Wait()
		})
	})

	t.Run("idle_batch_workers_exit_without_close_under_synctest", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			store := &Store{}
			var wg sync.WaitGroup
			for range 4 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					var sum atomic.Int32
					store.runSlotMetadataBatchWorkers(goruntimeregistry.TaskSlotPermissionBatch, 3, func(int) {
						sum.Add(1)
					})
					require.Equal(t, int32(3), sum.Load())
				}()
			}
			wg.Wait()
			require.GreaterOrEqual(t, store.permissionBatchWorkers.spawns.Load(), int64(1))
			// Advance virtual time past idle TTL without calling CloseSendPermissionReads;
			// all idle workers must exit so synctest.Test succeeds cleanly.
			time.Sleep(slotProxyWorkerIdleTTL + time.Second)
			synctest.Wait()
		})
	})
}
