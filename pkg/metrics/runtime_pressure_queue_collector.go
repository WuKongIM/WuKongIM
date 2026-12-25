package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

// runtimePressureQueueCollector freezes each logical queue's four gauges before
// the registry serializes them. Collecting live Gauge references would allow
// depth and capacity to come from different valid publication revisions.
type runtimePressureQueueCollector struct {
	metrics *RuntimePressureMetrics
}

type runtimePressureQueueEntry struct {
	key    runtimePressureQueueKey
	series runtimePressureQueueSeries
}

// runtimePressureConstGauge is an immutable prometheus.Metric whose dto.Gauge
// Value pointer is wired once at construction and never mutated, allowing
// scrapes to emit zero depth/bytes and stable capacity series with 0 allocs.
type runtimePressureConstGauge struct {
	desc   *prometheus.Desc
	labels []*dto.LabelPair
	value  float64
	gauge  dto.Gauge
}

func newRuntimePressureConstGauge(desc *prometheus.Desc, labels []*dto.LabelPair, value float64) *runtimePressureConstGauge {
	if desc == nil {
		return nil
	}
	g := &runtimePressureConstGauge{
		desc:   desc,
		labels: labels,
		value:  value,
	}
	g.gauge.Value = &g.value
	return g
}

func (m *runtimePressureConstGauge) Desc() *prometheus.Desc { return m.desc }

func (m *runtimePressureConstGauge) Write(out *dto.Metric) error {
	out.Label = m.labels
	out.Gauge = &m.gauge
	return nil
}

// runtimePressureFrozenGauge implements prometheus.Metric using pre-built
// immutable label pairs, an embedded dto.Gauge, and a snapshotted float64
// value inside a single right-sized per-scrape slab for non-zero dynamic gauges.
type runtimePressureFrozenGauge struct {
	desc   *prometheus.Desc
	labels []*dto.LabelPair
	value  float64
	gauge  dto.Gauge
}

func (m *runtimePressureFrozenGauge) Desc() *prometheus.Desc { return m.desc }

func (m *runtimePressureFrozenGauge) Write(out *dto.Metric) error {
	out.Label = m.labels
	m.gauge.Value = &m.value
	out.Gauge = &m.gauge
	return nil
}

func (c runtimePressureQueueCollector) Describe(out chan<- *prometheus.Desc) {
	for _, vector := range [...]*prometheus.GaugeVec{
		c.metrics.queueDepth, c.metrics.queueCapacity,
		c.metrics.queueBytes, c.metrics.queueBytesCapacity,
	} {
		if vector != nil {
			vector.Describe(out)
		}
	}
}

type runtimePressureQueueScrapeSnap struct {
	depth         float64
	bytes         float64
	constCap      *runtimePressureConstGauge
	constBytesCap *runtimePressureConstGauge
}

func (c runtimePressureQueueCollector) Collect(out chan<- prometheus.Metric) {
	m := c.metrics
	// Read the immutable copy-on-write queue slice without acquiring seriesMu
	// so Collect neither allocates nor inverts the publisher's lock order.
	entriesPtr := m.queueEntries.Load()
	if entriesPtr == nil {
		return
	}
	entries := *entriesPtr
	n := len(entries)
	if n == 0 {
		return
	}

	var stackSnaps [256]runtimePressureQueueScrapeSnap
	var snaps []runtimePressureQueueScrapeSnap
	if n <= len(stackSnaps) {
		snaps = stackSnaps[:n]
	} else {
		snaps = make([]runtimePressureQueueScrapeSnap, n)
	}

	dynamicCount := 0
	for i := range entries {
		series := &entries[i].series
		pub := series.publication
		pub.mu.Lock()
		depth := pub.depth
		capVal := pub.capacity
		bytesVal := pub.bytes
		bytesCapVal := pub.bytesCapacity
		var constCap *runtimePressureConstGauge
		if series.capacityDesc != nil {
			if capVal == 0 {
				constCap = series.zeroCapacity
			} else if pub.constCapacity != nil && pub.constCapacity.value == capVal {
				constCap = pub.constCapacity
			} else {
				constCap = newRuntimePressureConstGauge(series.capacityDesc, series.promLabels, capVal)
				pub.constCapacity = constCap
			}
		}
		var constBytesCap *runtimePressureConstGauge
		if series.bytesCapacityDesc != nil {
			if bytesCapVal == 0 {
				constBytesCap = series.zeroBytesCapacity
			} else if pub.constBytesCapacity != nil && pub.constBytesCapacity.value == bytesCapVal {
				constBytesCap = pub.constBytesCapacity
			} else {
				constBytesCap = newRuntimePressureConstGauge(series.bytesCapacityDesc, series.promLabels, bytesCapVal)
				pub.constBytesCapacity = constBytesCap
			}
		}
		pub.mu.Unlock()

		snaps[i] = runtimePressureQueueScrapeSnap{
			depth:         depth,
			bytes:         bytesVal,
			constCap:      constCap,
			constBytesCap: constBytesCap,
		}
		if series.depthDesc != nil && depth != 0 {
			dynamicCount++
		}
		if series.bytesDesc != nil && bytesVal != 0 {
			dynamicCount++
		}
		if series.capacityDesc != nil && constCap == nil {
			dynamicCount++
		}
		if series.bytesCapacityDesc != nil && constBytesCap == nil {
			dynamicCount++
		}
	}

	var slab []runtimePressureFrozenGauge
	if dynamicCount > 0 {
		slab = make([]runtimePressureFrozenGauge, dynamicCount)
	}
	slabIdx := 0
	emitDynamic := func(desc *prometheus.Desc, labels []*dto.LabelPair, value float64) {
		slab[slabIdx] = runtimePressureFrozenGauge{
			desc:   desc,
			labels: labels,
			value:  value,
		}
		out <- &slab[slabIdx]
		slabIdx++
	}

	for i := range entries {
		series := &entries[i].series
		snap := &snaps[i]
		labels := series.promLabels

		// Registry writes happen later; immutable metrics retain this observation
		// without holding the publication lock while the consumer drains output.
		if series.depthDesc != nil {
			if snap.depth == 0 && series.zeroDepth != nil {
				out <- series.zeroDepth
			} else {
				emitDynamic(series.depthDesc, labels, snap.depth)
			}
		}
		if series.capacityDesc != nil {
			if snap.constCap != nil {
				out <- snap.constCap
			} else {
				emitDynamic(series.capacityDesc, labels, 0)
			}
		}
		if series.bytesDesc != nil {
			if snap.bytes == 0 && series.zeroBytes != nil {
				out <- series.zeroBytes
			} else {
				emitDynamic(series.bytesDesc, labels, snap.bytes)
			}
		}
		if series.bytesCapacityDesc != nil {
			if snap.constBytesCap != nil {
				out <- snap.constBytesCap
			} else {
				emitDynamic(series.bytesCapacityDesc, labels, 0)
			}
		}
	}
}
