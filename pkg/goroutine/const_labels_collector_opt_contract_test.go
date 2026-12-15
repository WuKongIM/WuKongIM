package goroutine

import (
	"bytes"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
)

// TestCollectorWithConstLabelsOptContract defines all failure modes for
// Registry.CollectorWithConstLabels before implementation:
//  1. Emitted MetricFamilies (names, helps, types, sorted labels, and values)
//     match prometheus.WrapRegistererWith(constLabels, reg).MustRegister(r)
//     identically across both direct tasks and registered pool tasks.
//  2. Mutating the caller's constLabels map after CollectorWithConstLabels
//     returns cannot alter emitted labels.
//  3. Gathering via CollectorWithConstLabels incurs strictly fewer allocations
//     per scrape than prometheus.WrapRegistererWith (eliminating per-scrape
//     wrapDesc / v2.NewDesc and wrappingMetric.Write overhead).
func TestCollectorWithConstLabelsOptContract(t *testing.T) {
	r := New()
	done := make(chan struct{})
	r.Go(TaskClusterRuntimeControlWatch, func() { close(done) })
	<-done
	unregister, err := r.RegisterPool(TaskChannelWorkerPool, func() PoolStats {
		return PoolStats{
			Goroutines:    4,
			BusyTasks:     2,
			Capacity:      8,
			QueueDepth:    3,
			QueueCapacity: 64,
			RejectedTotal: 1,
		}
	})
	if err != nil {
		t.Fatalf("RegisterPool: %v", err)
	}
	defer unregister()

	labels := prometheus.Labels{
		"node_id":   "7",
		"node_name": "node-7",
	}

	wrappedReg := prometheus.NewRegistry()
	prometheus.WrapRegistererWith(prometheus.Labels{
		"node_id":   "7",
		"node_name": "node-7",
	}, wrappedReg).MustRegister(r)

	directReg := prometheus.NewRegistry()
	directCollector := r.CollectorWithConstLabels(labels)
	directReg.MustRegister(directCollector)

	// 2. Mutating caller map after construction must not affect directCollector.
	labels["node_id"] = "mutated"
	labels["extra"] = "bad"

	want, err := wrappedReg.Gather()
	if err != nil {
		t.Fatalf("wrappedReg.Gather: %v", err)
	}
	got, err := directReg.Gather()
	if err != nil {
		t.Fatalf("directReg.Gather: %v", err)
	}
	var wantBuf, gotBuf bytes.Buffer
	encWant := expfmt.NewEncoder(&wantBuf, expfmt.FmtText)
	for _, mf := range want {
		if err := encWant.Encode(mf); err != nil {
			t.Fatalf("encode want: %v", err)
		}
	}
	encGot := expfmt.NewEncoder(&gotBuf, expfmt.FmtText)
	for _, mf := range got {
		if err := encGot.Encode(mf); err != nil {
			t.Fatalf("encode got: %v", err)
		}
	}
	if !bytes.Equal(gotBuf.Bytes(), wantBuf.Bytes()) {
		t.Fatalf("CollectorWithConstLabels text output mismatch vs WrapRegistererWith:\n--- GOT ---\n%s\n--- WANT ---\n%s", gotBuf.String(), wantBuf.String())
	}
	// Verify const labels are actually present on emitted metrics.
	foundNodeID := false
	for _, mf := range got {
		for _, m := range mf.Metric {
			for _, lp := range m.Label {
				if lp.GetName() == "node_id" && lp.GetValue() == "7" {
					foundNodeID = true
				}
				if lp.GetName() == "extra" {
					t.Fatalf("caller map mutation leaked label %q", lp.GetName())
				}
			}
		}
	}
	if !foundNodeID {
		t.Fatalf("expected node_id=7 const label in gathered metrics")
	}

	// 3. Direct const-label collector must allocate strictly fewer objects per Gather.
	var sink []*dto.MetricFamily
	allocsWrapped := testing.AllocsPerRun(5, func() {
		f, e := wrappedReg.Gather()
		if e != nil {
			t.Fatalf("wrapped gather: %v", e)
		}
		sink = f
	})
	allocsDirect := testing.AllocsPerRun(5, func() {
		f, e := directReg.Gather()
		if e != nil {
			t.Fatalf("direct gather: %v", e)
		}
		sink = f
	})
	_ = sink
	if !(allocsDirect < allocsWrapped) {
		t.Fatalf("CollectorWithConstLabels allocs=%.1f not strictly less than WrapRegistererWith allocs=%.1f", allocsDirect, allocsWrapped)
	}
}
