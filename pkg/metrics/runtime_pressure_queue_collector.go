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

// runtimePressureFrozenGauge implements prometheus.Metric using pre-built
// immutable label pairs, an embedded dto.Gauge, and a snapshotted float64
// value inside a single per-scrape contiguous slab, eliminating per-gauge
// interface boxing, dto.Gauge, and float64 heap allocations.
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

func (c runtimePressureQueueCollector) Collect(out chan<- prometheus.Metric) {
	m := c.metrics
	// Read the immutable copy-on-write queue slice without acquiring seriesMu
	// so Collect neither allocates nor inverts the publisher's lock order.
	entriesPtr := m.queueEntries.Load()
	if entriesPtr == nil {
		return
	}
	entries := *entriesPtr
	if len(entries) == 0 {
		return
	}

	slab := make([]runtimePressureFrozenGauge, 0, len(entries)*4)
	emit := func(desc *prometheus.Desc, labels []*dto.LabelPair, value float64) {
		idx := len(slab)
		slab = append(slab, runtimePressureFrozenGauge{
			desc:   desc,
			labels: labels,
			value:  value,
		})
		out <- &slab[idx]
	}

	for i := range entries {
		series := &entries[i].series
		series.publication.mu.Lock()
		depth := series.publication.depth
		capacity := series.publication.capacity
		bytesVal := series.publication.bytes
		bytesCapacity := series.publication.bytesCapacity
		series.publication.mu.Unlock()

		// Registry writes happen later; immutable metrics retain this observation
		// without holding the publication lock while the consumer drains output.
		labels := series.promLabels
		if series.depthDesc != nil {
			emit(series.depthDesc, labels, depth)
		}
		if series.capacityDesc != nil {
			emit(series.capacityDesc, labels, capacity)
		}
		if series.bytesDesc != nil {
			emit(series.bytesDesc, labels, bytesVal)
		}
		if series.bytesCapacityDesc != nil {
			emit(series.bytesCapacityDesc, labels, bytesCapacity)
		}
	}
}
