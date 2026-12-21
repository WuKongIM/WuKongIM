package metrics

import (
	"fmt"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

// TestScrapeAllocRuntimePressureAndAliasOptContract defines all failure modes
// for steady-state Prometheus scrape allocation reduction:
//  1. runtimePressureQueueCollector.Collect + Write across 32 registered queues
//     must pack frozen gauges into a single contiguous slab with embedded
//     dto.Gauge instead of allocating 3 objects per gauge (<= 16 allocs total
//     for 128 gauges instead of ~384+).
//  2. appendChannelRuntimePromotedFamilies must produce exact sorted promoted
//     alias families (skipping duplicates) without allocating a map or
//     re-concatenating alias names on every scrape.
func TestScrapeAllocRuntimePressureAndAliasOptContract(t *testing.T) {
	reg := prometheus.NewRegistry()
	rp := newRuntimePressureMetrics(reg, nil)
	for i := 0; i < 32; i++ {
		rp.SetQueue("channel", fmt.Sprintf("pool-%d", i), "append", "normal", RuntimePressureQueueObservation{
			Depth:         i + 1,
			Capacity:      1024,
			Bytes:         int64((i + 1) * 100),
			BytesCapacity: 65536,
		})
	}
	collector := runtimePressureQueueCollector{metrics: rp}
	ch := make(chan prometheus.Metric, 256)
	var outMetric dto.Metric

	// Verify exact values on first collect.
	collector.Collect(ch)
	if len(ch) != 32*4 {
		t.Fatalf("collected metrics = %d, want %d", len(ch), 32*4)
	}
	for len(ch) > 0 {
		m := <-ch
		outMetric.Reset()
		if err := m.Write(&outMetric); err != nil {
			t.Fatalf("Write: %v", err)
		}
		if outMetric.Gauge == nil || outMetric.Gauge.Value == nil {
			t.Fatalf("missing Gauge value in %v", m.Desc())
		}
	}

	// Steady-state Collect + Write alloc budget for 128 frozen gauges:
	// 1 slab allocation (instead of 128 interface boxes + 128 dto.Gauge + 128 float64 = 384).
	allocsCollect := testing.AllocsPerRun(50, func() {
		collector.Collect(ch)
		for len(ch) > 0 {
			m := <-ch
			outMetric.Reset()
			_ = m.Write(&outMetric)
		}
	})
	if allocsCollect > 8 {
		t.Fatalf("runtimePressureQueueCollector Collect+Write(128 gauges) allocs/op = %.2f, want <= 8", allocsCollect)
	}

	// 2. appendChannelRuntimePromotedFamilies exactness + low allocs.
	n1, n2, n3, n4 := "wukongim_aaa_metric", "wukongim_channel_existing", "wukongim_channelv2_append_total", "wukongim_channelv2_existing"
	n5 := "wukongim_zzz_metric"
	tCounter := dto.MetricType_COUNTER
	input := []*dto.MetricFamily{
		{Name: &n1, Type: &tCounter},
		{Name: &n2, Type: &tCounter},
		{Name: &n3, Type: &tCounter},
		{Name: &n4, Type: &tCounter},
		{Name: &n5, Type: &tCounter},
	}
	got := appendChannelRuntimePromotedFamilies(input)
	wantNames := []string{
		"wukongim_aaa_metric",
		"wukongim_channel_append_total",
		"wukongim_channel_existing",
		"wukongim_channelv2_append_total",
		"wukongim_channelv2_existing",
		"wukongim_zzz_metric",
	}
	if len(got) != len(wantNames) {
		t.Fatalf("alias families len = %d, want %d", len(got), len(wantNames))
	}
	for i, w := range wantNames {
		if got[i].GetName() != w {
			t.Fatalf("alias[%d] = %q, want %q", i, got[i].GetName(), w)
		}
	}
	// Warm promoted name cache, then check allocs: <= 2 allocs (output slice + alias slab, no map/sort/string concat).
	_ = appendChannelRuntimePromotedFamilies(input)
	allocsAlias := testing.AllocsPerRun(200, func() {
		res := appendChannelRuntimePromotedFamilies(input)
		if len(res) != len(wantNames) {
			t.Fatalf("unexpected len %d", len(res))
		}
	})
	if allocsAlias > 2 {
		t.Fatalf("appendChannelRuntimePromotedFamilies allocs/op = %.2f, want <= 2", allocsAlias)
	}
}
