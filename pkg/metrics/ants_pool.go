package metrics

import (
	"sync"

	"github.com/prometheus/client_golang/prometheus"
)

type antsPoolKey struct {
	component string
	pool      string
}

type antsPoolSeries struct {
	running     prometheus.Gauge
	capacity    prometheus.Gauge
	waiting     prometheus.Gauge
	utilization prometheus.Gauge
}

// AntsPoolMetrics exposes occupancy gauges for pools backed by github.com/panjf2000/ants/v2.
type AntsPoolMetrics struct {
	running     *prometheus.GaugeVec
	capacity    *prometheus.GaugeVec
	waiting     *prometheus.GaugeVec
	utilization *prometheus.GaugeVec

	seriesMu sync.RWMutex
	series   map[antsPoolKey]antsPoolSeries
}

func newAntsPoolMetrics(registry prometheus.Registerer, labels prometheus.Labels) *AntsPoolMetrics {
	m := &AntsPoolMetrics{
		running: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_ants_pool_running",
			Help:        "Current running workers in ants/v2 pools.",
			ConstLabels: labels,
		}, []string{"component", "pool"}),
		capacity: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_ants_pool_capacity",
			Help:        "Configured worker capacity for ants/v2 pools.",
			ConstLabels: labels,
		}, []string{"component", "pool"}),
		waiting: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_ants_pool_waiting",
			Help:        "Current blocked submissions waiting on ants/v2 pools.",
			ConstLabels: labels,
		}, []string{"component", "pool"}),
		utilization: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_ants_pool_utilization",
			Help:        "Current running-to-capacity ratio for ants/v2 pools.",
			ConstLabels: labels,
		}, []string{"component", "pool"}),
	}

	registry.MustRegister(
		m.running,
		m.capacity,
		m.waiting,
		m.utilization,
	)

	return m
}

// SetUsage records current ants/v2 pool occupancy.
func (m *AntsPoolMetrics) SetUsage(component, pool string, running int, capacity int, waiting int) {
	if m == nil {
		return
	}
	running = clampRuntimePressureInt(running)
	capacity = clampRuntimePressureInt(capacity)
	waiting = clampRuntimePressureInt(waiting)
	utilization := 0.0
	if capacity > 0 {
		utilization = float64(running) / float64(capacity)
	}
	key := antsPoolKey{
		component: normalizeRuntimePressureLabel(component),
		pool:      normalizeRuntimePressureLabel(pool),
	}
	m.seriesMu.RLock()
	series, ok := m.series[key]
	m.seriesMu.RUnlock()
	if !ok {
		m.seriesMu.Lock()
		if m.series == nil {
			m.series = make(map[antsPoolKey]antsPoolSeries)
		}
		series, ok = m.series[key]
		if !ok {
			series = antsPoolSeries{
				running:     m.running.WithLabelValues(key.component, key.pool),
				capacity:    m.capacity.WithLabelValues(key.component, key.pool),
				waiting:     m.waiting.WithLabelValues(key.component, key.pool),
				utilization: m.utilization.WithLabelValues(key.component, key.pool),
			}
			m.series[key] = series
		}
		m.seriesMu.Unlock()
	}
	series.running.Set(float64(running))
	series.capacity.Set(float64(capacity))
	series.waiting.Set(float64(waiting))
	series.utilization.Set(utilization)
}
