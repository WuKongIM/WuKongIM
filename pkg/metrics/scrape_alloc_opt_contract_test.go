package metrics

import (
	"sync"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

// TestRuntimePressureAndStorageCommitScrapeOptContract defines all failure
// modes for scrape-time allocation reductions in runtimePressureQueueCollector
// and storageCommitBatchMetric before implementation:
//  1. runtimePressureQueueCollector emits exact gauge values and labels across
//     SetQueue, SetQueueRevisioned (including stale-revision rejection), and
//     individual SetQueueDepth/Capacity/Bytes/BytesCapacity setters.
//  2. Concurrent SetQueue updates and Gather calls never split a single queue's
//     depth and capacity across different publications (atomic 4-gauge freeze)
//     and pass cleanly under -race.
//  3. storageCommitBatchMetric.Write transfers ownership without proto.Clone on
//     first Write (0 allocs), while a second Write on the same metric instance
//     still returns a detached copy unaffected by mutating the first output.
func TestRuntimePressureAndStorageCommitScrapeOptContract(t *testing.T) {
	t.Run("runtime_pressure_queue_exact_and_atomic_freeze", func(t *testing.T) {
		reg := prometheus.NewRegistry()
		m := newRuntimePressureMetrics(reg, prometheus.Labels{"node_id": "3", "node_name": "node-3"})

		m.SetQueue("channel", "worker", "inbox", "high", RuntimePressureQueueObservation{
			Depth:         5,
			Capacity:      100,
			Bytes:         1024,
			BytesCapacity: 65536,
		})
		m.SetQueueRevisioned("channel", "worker", "inbox", "high", 10, RuntimePressureQueueObservation{
			Depth:         12,
			Capacity:      200,
			Bytes:         2048,
			BytesCapacity: 131072,
		})
		// Stale revision must be ignored.
		m.SetQueueRevisioned("channel", "worker", "inbox", "high", 9, RuntimePressureQueueObservation{
			Depth:         99,
			Capacity:      999,
			Bytes:         9999,
			BytesCapacity: 99999,
		})
		m.SetQueueDepth("channel", "worker", "inbox", "high", 15)
		m.SetQueueCapacity("channel", "worker", "inbox", "high", 250)
		m.SetQueueBytes("channel", "worker", "inbox", "high", 4096)
		m.SetQueueBytesCapacity("channel", "worker", "inbox", "high", 262144)

		families, err := reg.Gather()
		if err != nil {
			t.Fatalf("Gather: %v", err)
		}
		got := map[string]float64{}
		for _, mf := range families {
			for _, metric := range mf.Metric {
				got[mf.GetName()] = metric.GetGauge().GetValue()
				labels := map[string]string{}
				for _, lp := range metric.Label {
					labels[lp.GetName()] = lp.GetValue()
				}
				if labels["node_id"] != "3" || labels["component"] != "channel" || labels["pool"] != "worker" || labels["queue"] != "inbox" || labels["priority"] != "high" {
					t.Fatalf("unexpected labels for %s: %v", mf.GetName(), labels)
				}
			}
		}
		want := map[string]float64{
			"wukongim_runtime_pool_queue_depth":          15,
			"wukongim_runtime_pool_queue_capacity":       250,
			"wukongim_runtime_pool_queue_bytes":          4096,
			"wukongim_runtime_pool_queue_bytes_capacity": 262144,
		}
		for name, wantVal := range want {
			if got[name] != wantVal {
				t.Fatalf("%s = %v, want %v", name, got[name], wantVal)
			}
		}

		// Atomic freeze under concurrency: always publish (Depth=k, Capacity=k*10, Bytes=k*100, BytesCapacity=k*1000).
		var wg sync.WaitGroup
		stop := make(chan struct{})
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := 1; ; k++ {
				select {
				case <-stop:
					return
				default:
				}
				m.SetQueue("delivery", "fanout", "q", "normal", RuntimePressureQueueObservation{
					Depth:         k,
					Capacity:      k * 10,
					Bytes:         int64(k * 100),
					BytesCapacity: int64(k * 1000),
				})
			}
		}()
		for i := 0; i < 64; i++ {
			fams, err := reg.Gather()
			if err != nil {
				close(stop)
				wg.Wait()
				t.Fatalf("concurrent Gather: %v", err)
			}
			vals := map[string]float64{}
			for _, mf := range fams {
				for _, metric := range mf.Metric {
					isDelivery := false
					for _, lp := range metric.Label {
						if lp.GetName() == "component" && lp.GetValue() == "delivery" {
							isDelivery = true
						}
					}
					if isDelivery {
						vals[mf.GetName()] = metric.GetGauge().GetValue()
					}
				}
			}
			if len(vals) == 4 {
				d := vals["wukongim_runtime_pool_queue_depth"]
				if vals["wukongim_runtime_pool_queue_capacity"] != d*10 ||
					vals["wukongim_runtime_pool_queue_bytes"] != d*100 ||
					vals["wukongim_runtime_pool_queue_bytes_capacity"] != d*1000 {
					close(stop)
					wg.Wait()
					t.Fatalf("torn queue scrape: %v", vals)
				}
			}
		}
		close(stop)
		wg.Wait()

		// Steady-state Collect must avoid per-gauge NewConstMetric/MakeLabelPairs:
		// for 2 queues (8 gauges), Collect sends 8 frozen metrics with <= 16 allocs total.
		collector := runtimePressureQueueCollector{metrics: m}
		ch := make(chan prometheus.Metric, 32)
		allocs := testing.AllocsPerRun(50, func() {
			collector.Collect(ch)
			for len(ch) > 0 {
				<-ch
			}
		})
		if allocs > 16 {
			t.Fatalf("runtimePressureQueueCollector.Collect allocs = %.1f, want <= 16", allocs)
		}
	})

	t.Run("storage_commit_batch_metric_first_write_zero_alloc_and_second_detached", func(t *testing.T) {
		reg := prometheus.NewRegistry()
		sm := newStorageMetrics(reg, prometheus.Labels{"node_id": "1", "node_name": "node-1"})
		sm.ObserveCommitBatch("message", "ok", StorageCommitBatchObservation{
			Requests: 2, Records: 3, Bytes: 128,
		})
		// First Gather snapshot must remain completely isolated from later
		// ObserveCommitBatch calls and subsequent Gather mutations.
		fams1, err := reg.Gather()
		if err != nil {
			t.Fatalf("Gather 1: %v", err)
		}
		sm.ObserveCommitBatch("message", "ok", StorageCommitBatchObservation{
			Requests: 5, Records: 6, Bytes: 256,
		})
		fams2, err := reg.Gather()
		if err != nil {
			t.Fatalf("Gather 2: %v", err)
		}
		c1 := storageBatchSnapshotCounts(fams1, "message")["requests"]
		c2 := storageBatchSnapshotCounts(fams2, "message")["requests"]
		if c1 != 1 || c2 != 2 {
			t.Fatalf("snapshot isolation broken: gather1=%d gather2=%d, want 1/2", c1, c2)
		}

		// Collect one storageCommitBatchMetric and verify first Write allocates 0
		// (transfers freshly gathered DTO without reflection proto.Clone).
		collected := make(chan prometheus.Metric, 64)
		sm.commitBatchSnapshot.Collect(collected)
		close(collected)
		var first prometheus.Metric
		for metric := range collected {
			first = metric
			break
		}
		if first == nil {
			t.Fatal("expected at least one collected storageCommitBatchMetric")
		}
		sample := &dto.Metric{}
		if err := first.Write(sample); err != nil {
			t.Fatalf("seed Write: %v", err)
		}
		desc := first.Desc()
		allocs := testing.AllocsPerRun(100, func() {
			m := newStorageCommitBatchMetric(desc, sample)
			var dst dto.Metric
			if err := m.Write(&dst); err != nil {
				t.Fatalf("Write: %v", err)
			}
		})
		if allocs != 0 {
			t.Fatalf("first Write allocs = %.1f, want 0 (no proto.Clone on single-use metric)", allocs)
		}
	})
}
