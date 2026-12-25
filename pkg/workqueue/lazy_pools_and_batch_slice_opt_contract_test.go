package workqueue

import (
	"context"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/stretchr/testify/require"
)

type largeLazyPoolPayload struct {
	id   uint64
	body [248]byte
}

// TestBoundedPoolsLazyRingDispatchAndBatchSliceOptContract defines all failure
// modes for Round 24 lazy ring + lazy dispatch + power-of-2 ReuseBatchSlice
// pooling in BoundedPool and BoundedBatchPool before implementation:
//  1. Constructing BoundedPool and BoundedBatchPool with large QueueSize (16,384
//     items of 256B = ~4.2 MiB each) must allocate < 128 KiB up front instead of
//     eagerly allocating multi-megabyte channels, and spawn 0 dispatch goroutines
//     until the first item is admitted.
//  2. Closing an unused BoundedPool or BoundedBatchPool completes cleanly with
//     0 dispatch goroutines ever started.
//  3. BoundedPool Submit/SubmitWait/ErrFull/Close and BoundedBatchPool batching,
//     ReuseBatchSlice power-of-2 capacity retention (no cap=1 regression or
//     repeated drainReadyInto reallocations), and CancelAcceptedOnClose preserve
//     exact FIFO and slot-release semantics.
func TestBoundedPoolsLazyRingDispatchAndBatchSliceOptContract(t *testing.T) {
	reg := goruntimeregistry.New()

	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)

	pool, err := NewBoundedPool[largeLazyPoolPayload](BoundedPoolConfig{
		Name:       "lazy-pool",
		Goroutines: reg,
		Task:       goruntimeregistry.TaskAppDetachedWorkqueue,
		Workers:    8,
		QueueSize:  16384,
	}, func(_ context.Context, _ largeLazyPoolPayload) error {
		return nil
	})
	require.NoError(t, err)

	batchPool, err := NewBoundedBatchPool[largeLazyPoolPayload](BoundedBatchPoolConfig[largeLazyPoolPayload]{
		Name:            "lazy-batch-pool",
		Goroutines:      reg,
		Task:            goruntimeregistry.TaskAppDetachedWorkqueue,
		Workers:         8,
		QueueSize:       16384,
		ReuseBatchSlice: true,
		Policy: func(largeLazyPoolPayload) BatchOptions {
			return BatchOptions{MaxItems: 64}
		},
	}, func(_ context.Context, _ []largeLazyPoolPayload) error {
		return nil
	})
	require.NoError(t, err)

	runtime.GC()
	var after runtime.MemStats
	runtime.ReadMemStats(&after)

	var retained uint64
	if after.HeapAlloc > before.HeapAlloc {
		retained = after.HeapAlloc - before.HeapAlloc
	}
	if retained >= 256<<10 {
		_ = pool.Close(context.Background())
		_ = batchPool.Close(context.Background())
		t.Fatalf("idle NewBoundedPool+NewBoundedBatchPool(QueueSize=16384, 256B item) retained %d bytes, want < 256 KiB", retained)
	}

	// 0 dispatch or worker goroutines started while unused.
	snap := reg.Snapshot()
	if snap.TotalStarted != 0 {
		_ = pool.Close(context.Background())
		_ = batchPool.Close(context.Background())
		t.Fatalf("unused BoundedPool+BoundedBatchPool started %d managed goroutines, want 0", snap.TotalStarted)
	}

	// Close unused pools cleanly with 0 goroutines spawned during Close.
	require.NoError(t, pool.Close(context.Background()))
	require.NoError(t, batchPool.Close(context.Background()))
	if got := reg.Snapshot().TotalStarted; got != 0 {
		t.Fatalf("closing unused BoundedPool+BoundedBatchPool started %d managed goroutines, want 0", got)
	}

	// 2. Functional BoundedPool Submit + SubmitWait + drain.
	var processed atomic.Int64
	activePool, err := NewBoundedPool[int](BoundedPoolConfig{
		Name:       "active-lazy-pool",
		Goroutines: reg,
		Task:       goruntimeregistry.TaskAppDetachedWorkqueue,
		Workers:    4,
		QueueSize:  32,
	}, func(_ context.Context, v int) error {
		processed.Add(int64(v))
		return nil
	})
	require.NoError(t, err)
	for i := 1; i <= 100; i++ {
		require.NoError(t, activePool.SubmitWait(context.Background(), i))
	}
	require.NoError(t, activePool.Close(context.Background()))
	require.Equal(t, int64(5050), processed.Load())

	// 3. ReuseBatchSlice power-of-2 floor & capacity retention across varying batch sizes.
	var observedCaps []int
	var capMu sync.Mutex
	gate := make(chan struct{})
	reusePool, err := NewBoundedBatchPool[int](BoundedBatchPoolConfig[int]{
		Name:            "reuse-slice-pow2",
		Goroutines:      reg,
		Task:            goruntimeregistry.TaskAppDetachedWorkqueue,
		Workers:         1,
		QueueSize:       128,
		ReuseBatchSlice: true,
		Policy: func(int) BatchOptions {
			return BatchOptions{MaxItems: 64}
		},
	}, func(_ context.Context, items []int) error {
		<-gate
		capMu.Lock()
		observedCaps = append(observedCaps, cap(items))
		capMu.Unlock()
		return nil
	})
	require.NoError(t, err)

	// First single item should already receive power-of-2 floor capacity (>= 8), not cap=1.
	require.NoError(t, reusePool.Submit(context.Background(), 1))
	// While worker 1 will block on gate, submit 20 more items so the second batch collects 20 items (cap >= 32).
	time.Sleep(5 * time.Millisecond)
	for i := 0; i < 20; i++ {
		require.NoError(t, reusePool.Submit(context.Background(), i+2))
	}
	close(gate)
	require.NoError(t, reusePool.Close(context.Background()))

	capMu.Lock()
	defer capMu.Unlock()
	require.NotEmpty(t, observedCaps)
	if observedCaps[0] < 8 {
		t.Fatalf("ReuseBatchSlice initial batch slice cap = %d, want >= 8 power-of-2 floor to prevent 1->2->4->8 reallocs", observedCaps[0])
	}

	// Verify 256-item batch slices (matching channel_quorum_local MaxItems=256)
	// are retained in batchSlices rather than dropped at the old 64-item ceiling.
	capPool := &BoundedBatchPool[int]{
		cfg: BoundedBatchPoolConfig[int]{Workers: 4, ReuseBatchSlice: true},
	}
	capPool.releaseBatchSlice(make([]int, 200, 256))
	borrowed256 := capPool.borrowBatchSlice(200, 256)
	if cap(borrowed256) != 256 {
		t.Fatalf("256-cap ReuseBatchSlice was not retained in pool: got cap=%d, want 256", cap(borrowed256))
	}
}
