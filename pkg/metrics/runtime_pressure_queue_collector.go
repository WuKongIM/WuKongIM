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
// immutable label pairs and a snapshotted float64 value, eliminating per-scrape
// gauge.Write and prometheus.NewConstMetric / MakeLabelPairs allocations.
type runtimePressureFrozenGauge struct {
	desc   *prometheus.Desc
	labels []*dto.LabelPair
	value  float64
}

func (m runtimePressureFrozenGauge) Desc() *prometheus.Desc { return m.desc }

func (m runtimePressureFrozenGauge) Write(out *dto.Metric) error {
	out.Label = m.labels
	v := m.value
	out.Gauge = &dto.Gauge{Value: &v}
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
			out <- runtimePressureFrozenGauge{desc: series.depthDesc, labels: labels, value: depth}
		}
		if series.capacityDesc != nil {
			out <- runtimePressureFrozenGauge{desc: series.capacityDesc, labels: labels, value: capacity}
		}
		if series.bytesDesc != nil {
			out <- runtimePressureFrozenGauge{desc: series.bytesDesc, labels: labels, value: bytesVal}
		}
		if series.bytesCapacityDesc != nil {
			out <- runtimePressureFrozenGauge{desc: series.bytesCapacityDesc, labels: labels, value: bytesCapacity}
		}
	}
}
