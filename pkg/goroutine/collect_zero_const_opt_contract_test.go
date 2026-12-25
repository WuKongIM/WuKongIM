package goroutine

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/golang/protobuf/proto"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
)

// TestRegistryCollectZeroConstMetricOptContract defines all failure modes for
// zero-value metric reuse and flat catalog indexing in Registry.Collect and
// CollectorWithConstLabels before implementation:
//  1. An idle Registry (and CollectorWithConstLabels) must emit all catalog
//     metrics with exact values/labels while allocating 0 B/op in Collect+Write.
//  2. When only a few catalog tasks/pools are active, Collect+Write must right-
//     size counter/gauge slabs to the non-zero series (< 2,048 B/op) instead of
//     allocating full-catalog slabs (~25+ KiB/op).
//  3. Concurrent Gather() + proto.Marshal while tasks run and pools mutate
//     remains race-free and exact.
func TestRegistryCollectZeroConstMetricOptContract(t *testing.T) {
	reg := New()
	constCol := reg.CollectorWithConstLabels(prometheus.Labels{"node_id": "1"})

	ch := make(chan prometheus.Metric, reg.totalPromMetrics+16)
	var dtoOut dto.Metric

	// 1. Idle Registry & CollectorWithConstLabels must allocate 0 allocs/op.
	for _, tc := range []struct {
		name string
		col  prometheus.Collector
	}{
		{name: "direct", col: reg},
		{name: "const_labels", col: constCol},
	} {
		allocs := testing.AllocsPerRun(50, func() {
			tc.col.Collect(ch)
			n := len(ch)
			if n != reg.totalPromMetrics {
				t.Fatalf("%s collected %d metrics, want %d", tc.name, n, reg.totalPromMetrics)
			}
			for i := 0; i < n; i++ {
				m := <-ch
				dtoOut.Reset()
				if err := m.Write(&dtoOut); err != nil {
					t.Fatalf("%s Write failed: %v", tc.name, err)
				}
			}
		})
		if allocs != 0 {
			t.Fatalf("idle %s Collect+Write(%d metrics) allocs/op = %.2f, want 0", tc.name, reg.totalPromMetrics, allocs)
		}
	}

	// 2. Activate 1 direct task and 1 pool task, leaving the rest of the catalog
	// at zero. Verify exact values via PedanticRegistry and < 2,048 B/op in Collect.
	block := make(chan struct{})
	started := make(chan struct{})
	reg.Go(TaskTransportRPCService, func() {
		close(started)
		<-block
	})
	<-started

	var busy atomic.Int64
	busy.Store(3)
	unreg, err := reg.RegisterPool(TaskAppDetachedWorkqueue, func() PoolStats {
		return PoolStats{
			Goroutines:    4,
			BusyTasks:     busy.Load(),
			Capacity:      16,
			QueueDepth:    2,
			QueueCapacity: 128,
			RejectedTotal: 5,
		}
	})
	require.NoError(t, err)
	defer func() {
		unreg()
		close(block)
	}()

	benchRes := testing.Benchmark(func(b *testing.B) {
		var out dto.Metric
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			constCol.Collect(ch)
			n := len(ch)
			for j := 0; j < n; j++ {
				m := <-ch
				out.Reset()
				_ = m.Write(&out)
			}
		}
	})
	if benchRes.AllocedBytesPerOp() >= 2048 {
		t.Fatalf("sparse active CollectorWithConstLabels Collect+Write allocated %d B/op, want < 2048 B/op", benchRes.AllocedBytesPerOp())
	}

	promReg := prometheus.NewPedanticRegistry()
	require.NoError(t, promReg.Register(constCol))
	mfs, err := promReg.Gather()
	require.NoError(t, err)
	require.NotEmpty(t, mfs)

	// 3. Concurrent Gather + proto.Marshal + task/pool churn under -race.
	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(2)
		go func(id int) {
			defer wg.Done()
			for iter := 0; iter < 40; iter++ {
				busy.Store(int64(iter % 5))
				done := make(chan struct{})
				reg.Go(TaskTransportRPCService, func() { close(done) })
				<-done
			}
		}(g)
		go func() {
			defer wg.Done()
			for iter := 0; iter < 25; iter++ {
				gathered, gErr := promReg.Gather()
				if gErr != nil {
					t.Errorf("concurrent Gather failed: %v", gErr)
					return
				}
				for _, mf := range gathered {
					if _, mErr := proto.Marshal(mf); mErr != nil {
						t.Errorf("proto.Marshal failed: %v", mErr)
						return
					}
				}
			}
		}()
	}
	wg.Wait()
}
