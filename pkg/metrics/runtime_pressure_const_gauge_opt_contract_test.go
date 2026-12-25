package metrics

import (
	"bytes"
	"fmt"
	"sync"
	"testing"

	"github.com/golang/protobuf/proto"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/stretchr/testify/require"
)

// TestRuntimePressureCollectorZeroAndConstGaugeOptContract defines all failure
// modes for zero/constant gauge reuse in runtimePressureQueueCollector before
// implementation:
//  1. Idle queues (depth=0, bytes=0) with constant capacities must emit exact
//     values and labels across Gather() while allocating 0 B/op in Collect+Write.
//  2. Partially active scrapes (e.g. 2 active queues out of 32) must right-size
//     the dynamic frozen slab instead of allocating for all 128 gauges.
//  3. Dynamic capacity updates (SetQueue, SetQueueRevisioned, SetQueueCapacity,
//     SetQueueBytesCapacity) must publish fresh immutable const gauges without
//     mutating any in-flight scraped dto.Gauge under concurrent Gather()+Marshal.
func TestRuntimePressureCollectorZeroAndConstGaugeOptContract(t *testing.T) {
	reg := prometheus.NewPedanticRegistry()
	rp := newRuntimePressureMetrics(reg, prometheus.Labels{"node_id": "1"})

	const numQueues = 32
	for i := 0; i < numQueues; i++ {
		rp.SetQueue("channel", fmt.Sprintf("reactor_%d", i), "mailbox", "high", RuntimePressureQueueObservation{
			Depth:         0,
			Capacity:      1024,
			Bytes:         0,
			BytesCapacity: 1 << 20,
		})
	}

	collector := runtimePressureQueueCollector{metrics: rp}
	ch := make(chan prometheus.Metric, numQueues*4+8)

	// 1. Idle queues: 0 allocs/op for Collect + Write across all 128 gauges.
	var dtoOut dto.Metric
	idleAllocs := testing.AllocsPerRun(50, func() {
		collector.Collect(ch)
		n := len(ch)
		if n != numQueues*4 {
			t.Fatalf("collected %d metrics, want %d", n, numQueues*4)
		}
		for i := 0; i < n; i++ {
			m := <-ch
			dtoOut.Reset()
			if err := m.Write(&dtoOut); err != nil {
				t.Fatalf("Write failed: %v", err)
			}
		}
	})
	if idleAllocs != 0 {
		t.Fatalf("idle runtimePressureQueueCollector Collect+Write(128 gauges) allocs/op = %.2f, want 0", idleAllocs)
	}

	// 2. Partially active queues (only 2 queues non-zero => 4 dynamic gauges out of 128):
	// Collect + Write must allocate <= 1 slab (<= 512 B) rather than 128 gauges (~10 KiB).
	rp.SetQueueDepth("channel", "reactor_0", "mailbox", "high", 7)
	rp.SetQueueBytes("channel", "reactor_0", "mailbox", "high", 4096)
	rp.SetQueueDepth("channel", "reactor_1", "mailbox", "high", 3)
	rp.SetQueueBytes("channel", "reactor_1", "mailbox", "high", 2048)

	benchRes := testing.Benchmark(func(b *testing.B) {
		var out dto.Metric
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			collector.Collect(ch)
			n := len(ch)
			for j := 0; j < n; j++ {
				m := <-ch
				out.Reset()
				_ = m.Write(&out)
			}
		}
	})
	if benchRes.AllocsPerOp() > 1 || benchRes.AllocedBytesPerOp() > 512 {
		t.Fatalf("sparse active Collect+Write(4/128 non-zero gauges) = %d allocs/op, %d B/op; want <= 1 alloc/op and <= 512 B/op",
			benchRes.AllocsPerOp(), benchRes.AllocedBytesPerOp())
	}

	// Return queues to zero and update capacities via all setter paths; verify exact values.
	rp.SetQueue("channel", "reactor_0", "mailbox", "high", RuntimePressureQueueObservation{
		Depth:         0,
		Capacity:      2048,
		Bytes:         0,
		BytesCapacity: 2 << 20,
	})
	rp.SetQueueRevisioned("channel", "reactor_1", "mailbox", "high", 2, RuntimePressureQueueObservation{
		Depth:         0,
		Capacity:      4096,
		Bytes:         0,
		BytesCapacity: 4 << 20,
	})
	rp.SetQueueCapacity("channel", "reactor_2", "mailbox", "high", 8192)
	rp.SetQueueBytesCapacity("channel", "reactor_2", "mailbox", "high", 8<<20)

	families, err := reg.Gather()
	require.NoError(t, err)
	gotCap := map[string]float64{}
	gotBytesCap := map[string]float64{}
	gotDepth := map[string]float64{}
	for _, mf := range families {
		for _, m := range mf.Metric {
			var poolLabel string
			for _, lp := range m.Label {
				if lp.GetName() == "pool" {
					poolLabel = lp.GetValue()
					break
				}
			}
			switch mf.GetName() {
			case "wukongim_runtime_pool_queue_capacity":
				gotCap[poolLabel] = m.GetGauge().GetValue()
			case "wukongim_runtime_pool_queue_bytes_capacity":
				gotBytesCap[poolLabel] = m.GetGauge().GetValue()
			case "wukongim_runtime_pool_queue_depth":
				gotDepth[poolLabel] = m.GetGauge().GetValue()
			}
		}
	}
	require.Equal(t, float64(2048), gotCap["reactor_0"])
	require.Equal(t, float64(2<<20), gotBytesCap["reactor_0"])
	require.Equal(t, float64(4096), gotCap["reactor_1"])
	require.Equal(t, float64(4<<20), gotBytesCap["reactor_1"])
	require.Equal(t, float64(8192), gotCap["reactor_2"])
	require.Equal(t, float64(8<<20), gotBytesCap["reactor_2"])
	require.Equal(t, float64(0), gotDepth["reactor_0"])
	require.Equal(t, float64(0), gotDepth["reactor_1"])

	// 3. Concurrent Gather + expfmt text + protobuf binary Marshal while writers
	// mutate depth, bytes, capacity, and bytesCapacity must be 100% race-free.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(2)
		go func(id int) {
			defer wg.Done()
			pool := fmt.Sprintf("reactor_%d", id%numQueues)
			for iter := 0; iter < 60; iter++ {
				rp.SetQueue("channel", pool, "mailbox", "high", RuntimePressureQueueObservation{
					Depth:         iter % 4,
					Capacity:      1024 + (iter%3)*512,
					Bytes:         int64((iter % 4) * 256),
					BytesCapacity: int64(1<<20 + (iter%2)*(1<<20)),
				})
				rp.SetQueueCapacity("channel", pool, "mailbox", "high", 1024+(iter%2)*1024)
				rp.SetQueueBytesCapacity("channel", pool, "mailbox", "high", int64(1<<20+(iter%3)*512))
			}
		}(g)
		go func() {
			defer wg.Done()
			var buf bytes.Buffer
			for iter := 0; iter < 25; iter++ {
				mfs, gErr := reg.Gather()
				if gErr != nil {
					t.Errorf("concurrent Gather failed: %v", gErr)
					return
				}
				buf.Reset()
				for _, mf := range mfs {
					if _, wErr := expfmt.MetricFamilyToText(&buf, mf); wErr != nil {
						t.Errorf("MetricFamilyToText failed: %v", wErr)
						return
					}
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
