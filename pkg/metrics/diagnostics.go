package metrics

import (
	"sync"
	"sync/atomic"

	"github.com/prometheus/client_golang/prometheus"
)

// DiagnosticsMetrics exposes low-cardinality counters and gauges for diagnostics events.
type DiagnosticsMetrics struct {
	eventsRecorded *prometheus.CounterVec
	eventsDropped  *prometheus.CounterVec
	bufferUsage    prometheus.Gauge

	// Lazily populated hot-path series caches avoid WithLabelValues slice
	// allocations while preserving exact zero-observation Prometheus semantics.
	sampledOutDropped atomic.Pointer[prometheus.Counter]
	hotMu             sync.RWMutex
	droppedSeries     map[string]prometheus.Counter
	recordedSeries    map[[2]string]prometheus.Counter
}

func newDiagnosticsMetrics(registry prometheus.Registerer, labels prometheus.Labels) *DiagnosticsMetrics {
	m := &DiagnosticsMetrics{
		eventsRecorded: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name:        "wukongim_diagnostics_events_recorded_total",
			Help:        "Total number of diagnostics events recorded by stage and result.",
			ConstLabels: labels,
		}, []string{"stage", "result"}),
		eventsDropped: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name:        "wukongim_diagnostics_events_dropped_total",
			Help:        "Total number of diagnostics events dropped by low-cardinality reason.",
			ConstLabels: labels,
		}, []string{"reason"}),
		bufferUsage: prometheus.NewGauge(prometheus.GaugeOpts{
			Name:        "wukongim_diagnostics_buffer_usage_ratio",
			Help:        "Current diagnostics ring buffer usage ratio from 0 to 1.",
			ConstLabels: labels,
		}),
	}

	registry.MustRegister(m.eventsRecorded, m.eventsDropped, m.bufferUsage)
	return m
}

// RecordEvent increments the diagnostics event counter for a stable stage and result.
func (m *DiagnosticsMetrics) RecordEvent(stage, result string) {
	if m == nil {
		return
	}
	key := [2]string{stage, result}
	m.hotMu.RLock()
	c := m.recordedSeries[key]
	m.hotMu.RUnlock()
	if c == nil {
		m.hotMu.Lock()
		if m.recordedSeries == nil {
			m.recordedSeries = make(map[[2]string]prometheus.Counter, 8)
		}
		c = m.recordedSeries[key]
		if c == nil {
			c = m.eventsRecorded.WithLabelValues(stage, result)
			m.recordedSeries[key] = c
		}
		m.hotMu.Unlock()
	}
	c.Inc()
}

// RecordDropped increments the diagnostics drop counter for a low-cardinality reason.
func (m *DiagnosticsMetrics) RecordDropped(reason string) {
	if m == nil {
		return
	}
	if reason == "sampled_out" {
		if ptr := m.sampledOutDropped.Load(); ptr != nil {
			(*ptr).Inc()
			return
		}
		m.hotMu.Lock()
		if ptr := m.sampledOutDropped.Load(); ptr != nil {
			m.hotMu.Unlock()
			(*ptr).Inc()
			return
		}
		c := m.eventsDropped.WithLabelValues(reason)
		if m.droppedSeries == nil {
			m.droppedSeries = make(map[string]prometheus.Counter, 4)
		}
		m.droppedSeries[reason] = c
		m.sampledOutDropped.Store(&c)
		m.hotMu.Unlock()
		c.Inc()
		return
	}
	m.hotMu.RLock()
	c := m.droppedSeries[reason]
	m.hotMu.RUnlock()
	if c == nil {
		m.hotMu.Lock()
		if m.droppedSeries == nil {
			m.droppedSeries = make(map[string]prometheus.Counter, 4)
		}
		c = m.droppedSeries[reason]
		if c == nil {
			c = m.eventsDropped.WithLabelValues(reason)
			m.droppedSeries[reason] = c
		}
		m.hotMu.Unlock()
	}
	c.Inc()
}

// SetBufferUsageRatio sets the current diagnostics ring buffer usage ratio.
func (m *DiagnosticsMetrics) SetBufferUsageRatio(v float64) {
	if m == nil {
		return
	}
	m.bufferUsage.Set(v)
}
