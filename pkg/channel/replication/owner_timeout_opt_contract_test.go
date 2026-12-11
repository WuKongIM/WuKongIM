package replication

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestOwnerTimeoutPoolAndQuorumFrontierOptContract(t *testing.T) {
	t.Run("quorum_frontier_parity_all_sizes", func(t *testing.T) {
		cases := []struct {
			values []uint64
			quorum int
			want   uint64
		}{
			{[]uint64{42}, 1, 42},
			{[]uint64{10, 20}, 2, 10},
			{[]uint64{10, 30, 20}, 2, 20},
			{[]uint64{5, 5, 5}, 2, 5},
			{[]uint64{1, 9, 3, 7, 5}, 3, 5},
			{[]uint64{9, 8, 7, 6, 5, 4, 3, 2, 1, 10}, 4, 7},
		}
		for _, tc := range cases {
			orig := append([]uint64(nil), tc.values...)
			require.Equal(t, tc.want, quorumFrontier(tc.values, tc.quorum))
			require.Equal(t, orig, tc.values, "input slice must not be mutated")
		}
	})

	t.Run("fast_cancel_deadline_value_and_synctest_isolation", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			type ctxKey struct{}
			ownerCtx, ownerCancel := context.WithCancel(context.WithValue(context.Background(), ctxKey{}, "owner-val"))
			defer ownerCancel()
			pool := newOwnerTimeoutPool(ownerCtx, 8)
			defer pool.close()

			ctx := pool.acquire(5 * time.Second)
			require.Equal(t, "owner-val", ctx.Value(ctxKey{}))
			deadline, ok := ctx.Deadline()
			require.True(t, ok)
			require.WithinDuration(t, time.Now().Add(5*time.Second), deadline, time.Millisecond)
			require.NoError(t, ctx.Err())

			ctx.cancel()
			require.ErrorIs(t, ctx.Err(), context.Canceled)
			select {
			case <-ctx.Done():
			default:
				t.Fatal("canceled context Done() must be closed")
			}
			// Repeated cancel is idempotent and retained ctx stays canceled even after reuse.
			ctx.cancel()

			ctx2 := pool.acquire(5 * time.Second)
			require.NoError(t, ctx2.Err())
			require.ErrorIs(t, ctx.Err(), context.Canceled)
			ctx2.cancel()
		})
	})

	t.Run("timeout_expiry_closes_done_and_reports_deadline_exceeded", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ownerCtx, ownerCancel := context.WithCancel(context.Background())
			defer ownerCancel()
			pool := newOwnerTimeoutPool(ownerCtx, 8)
			defer pool.close()

			ctx := pool.acquire(20 * time.Millisecond)
			defer ctx.cancel()

			doneCh := ctx.Done()
			select {
			case <-doneCh:
				t.Fatal("must not expire early")
			default:
			}

			time.Sleep(25 * time.Millisecond)
			synctest.Wait()

			select {
			case <-doneCh:
			default:
				t.Fatal("expired context Done() must be closed")
			}
			require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
		})
	})

	t.Run("owner_cancellation_propagates_to_active_armed_and_unarmed_children", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ownerCtx, ownerCancel := context.WithCancel(context.Background())
			pool := newOwnerTimeoutPool(ownerCtx, 8)
			defer pool.close()

			armedCtx := pool.acquire(5 * time.Second)
			defer armedCtx.cancel()
			armedDone := armedCtx.Done()

			unarmedCtx := pool.acquire(5 * time.Second)
			defer unarmedCtx.cancel()

			ownerCancel()
			synctest.Wait()

			select {
			case <-armedDone:
			default:
				t.Fatal("armed child Done() must close on owner cancel")
			}
			require.ErrorIs(t, armedCtx.Err(), context.Canceled)
			require.ErrorIs(t, unarmedCtx.Err(), context.Canceled)
			select {
			case <-unarmedCtx.Done():
			default:
				t.Fatal("unarmed child Done() must be closed after owner cancel")
			}

			// Acquiring after owner cancel fails immediately as canceled.
			lateCtx := pool.acquire(5 * time.Second)
			defer lateCtx.cancel()
			require.ErrorIs(t, lateCtx.Err(), context.Canceled)
			select {
			case <-lateCtx.Done():
			default:
				t.Fatal("late child Done() must already be closed")
			}
		})
	})

	t.Run("concurrent_acquire_done_cancel_and_owner_cancel_race_free", func(t *testing.T) {
		ownerCtx, ownerCancel := context.WithCancel(context.Background())
		pool := newOwnerTimeoutPool(ownerCtx, 16)
		defer pool.close()

		var wg sync.WaitGroup
		for worker := range 8 {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for i := range 200 {
					timeout := 50 * time.Millisecond
					if i%23 == 0 {
						timeout = time.Microsecond
					}
					ctx := pool.acquire(timeout)
					if (id+i)%2 == 0 {
						_ = ctx.Done()
					}
					_ = ctx.Err()
					ctx.cancel()
					require.Error(t, ctx.Err())
				}
			}(worker)
		}
		time.Sleep(2 * time.Millisecond)
		ownerCancel()
		wg.Wait()
	})
}

func BenchmarkOwnerTimeoutPoolAcquireCancel(b *testing.B) {
	ownerCtx, ownerCancel := context.WithCancel(context.Background())
	defer ownerCancel()
	pool := newOwnerTimeoutPool(ownerCtx, 16)
	defer pool.close()

	b.Run("pooled_unarmed", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			ctx := pool.acquire(5 * time.Second)
			_ = ctx.Err()
			ctx.cancel()
		}
	})

	b.Run("pooled_armed", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			ctx := pool.acquire(5 * time.Second)
			_ = ctx.Done()
			ctx.cancel()
		}
	})

	b.Run("stdlib_with_timeout", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			ctx, cancel := context.WithTimeout(ownerCtx, 5*time.Second)
			_ = ctx.Done()
			cancel()
		}
	})
}

func BenchmarkQuorumFrontier3(b *testing.B) {
	vals := []uint64{101, 105, 103}
	b.ReportAllocs()
	for range b.N {
		if got := quorumFrontier(vals, 2); got != 103 {
			b.Fatalf("got %d", got)
		}
	}
}
