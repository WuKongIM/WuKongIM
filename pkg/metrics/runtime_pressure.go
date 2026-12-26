package metrics

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

var runtimePressureDurationBuckets = []float64{0.0005, 0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}

// RuntimePressureQueueObservation captures current pressure gauges for a bounded runtime queue.
type RuntimePressureQueueObservation struct {
	// Depth is the current number of queued items.
	Depth int
	// Capacity is the enforced maximum number of queued items, or zero when
	// no item limit is defined. Zero provides no item-utilization denominator.
	Capacity int
	// Bytes is the current number of queued payload bytes.
	Bytes int64
	// BytesCapacity is the configured maximum number of queued payload bytes.
	BytesCapacity int64
}

// RuntimePressureMetrics exposes low-cardinality pressure metrics for bounded runtime pools and queues.
type RuntimePressureMetrics struct {
	poolWorkers        *prometheus.GaugeVec
	poolInflight       *prometheus.GaugeVec
	queueDepth         *prometheus.GaugeVec
	queueCapacity      *prometheus.GaugeVec
	queueBytes         *prometheus.GaugeVec
	queueBytesCapacity *prometheus.GaugeVec
	admissionTotal     *prometheus.CounterVec
	waitDuration       *prometheus.HistogramVec
	taskDuration       *prometheus.HistogramVec

	// seriesMu protects cached Prometheus children after their normalized label sets are bound.
	// The caches mirror MetricVec children and do not introduce additional label combinations.
	seriesMu    sync.RWMutex
	poolSeries  map[runtimePressurePoolKey]runtimePressurePoolSeries
	queueSeries map[runtimePressureQueueKey]*runtimePressureQueueSeries
	// queueEntries holds an immutable copy-on-write snapshot of registered
	// queue series pointers so scrape-time Collect iterates lock-free without allocating.
	queueEntries    atomic.Pointer[[]*runtimePressureQueueSeries]
	admissionSeries map[runtimePressureResultKey]prometheus.Counter
	waitSeries      map[runtimePressureResultKey]prometheus.Observer
	taskSeries      map[runtimePressureTaskKey]prometheus.Observer
}

type runtimePressurePoolKey struct {
	component string
	pool      string
}

type runtimePressureQueueKey struct {
	component string
	pool      string
	queue     string
	priority  string
}

type runtimePressureResultKey struct {
	runtimePressureQueueKey
	result string
}

type runtimePressureTaskKey struct {
	component string
	pool      string
	task      string
	result    string
}

type runtimePressurePoolSeries struct {
	workers             prometheus.Gauge
	inflight            prometheus.Gauge
	inflightPublication *runtimePressurePoolPublication
}

type runtimePressurePoolPublication struct {
	mu       sync.Mutex
	revision uint64
}

type runtimePressureQueueSeries struct {
	depth             prometheus.Gauge
	capacity          prometheus.Gauge
	bytes             prometheus.Gauge
	bytesCapacity     prometheus.Gauge
	depthDesc         *prometheus.Desc
	capacityDesc      *prometheus.Desc
	bytesDesc         *prometheus.Desc
	bytesCapacityDesc *prometheus.Desc
	// promLabels caches the immutable sorted Prometheus label pairs for Collect.
	promLabels        []*dto.LabelPair
	zeroDepth         *runtimePressureConstGauge
	zeroCapacity      *runtimePressureConstGauge
	zeroBytes         *runtimePressureConstGauge
	zeroBytesCapacity *runtimePressureConstGauge
	publication       *runtimePressureQueuePublication
}

type runtimePressureQueuePublication struct {
	// mu joins every setter with construction of immutable scrape metrics.
	mu                 sync.Mutex
	revision           uint64
	depth              float64
	capacity           float64
	bytes              float64
	bytesCapacity      float64
	constCapacity      *runtimePressureConstGauge
	constBytesCapacity *runtimePressureConstGauge
}

func newRuntimePressureMetrics(registry prometheus.Registerer, labels prometheus.Labels) *RuntimePressureMetrics {
	m := &RuntimePressureMetrics{
		poolWorkers: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_runtime_pool_workers",
			Help:        "Configured worker count for bounded runtime pools.",
			ConstLabels: labels,
		}, []string{"component", "pool"}),
		poolInflight: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_runtime_pool_inflight",
			Help:        "Currently running work in bounded runtime pools.",
			ConstLabels: labels,
		}, []string{"component", "pool"}),
		queueDepth: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_runtime_pool_queue_depth",
			Help:        "Queued item count for bounded runtime queues.",
			ConstLabels: labels,
		}, []string{"component", "pool", "queue", "priority"}),
		queueCapacity: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_runtime_pool_queue_capacity",
			Help:        "Configured queued item capacity for bounded runtime queues.",
			ConstLabels: labels,
		}, []string{"component", "pool", "queue", "priority"}),
		queueBytes: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_runtime_pool_queue_bytes",
			Help:        "Queued payload bytes for bounded runtime queues.",
			ConstLabels: labels,
		}, []string{"component", "pool", "queue", "priority"}),
		queueBytesCapacity: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_runtime_pool_queue_bytes_capacity",
			Help:        "Configured queued payload byte capacity for bounded runtime queues.",
			ConstLabels: labels,
		}, []string{"component", "pool", "queue", "priority"}),
		admissionTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name:        "wukongim_runtime_pool_admission_total",
			Help:        "Total bounded runtime queue admission outcomes.",
			ConstLabels: labels,
		}, []string{"component", "pool", "queue", "priority", "result"}),
		waitDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:        "wukongim_runtime_pool_wait_duration_seconds",
			Help:        "Time accepted work waits before execution or write.",
			ConstLabels: labels,
			Buckets:     runtimePressureDurationBuckets,
		}, []string{"component", "pool", "queue", "priority", "result"}),
		taskDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:        "wukongim_runtime_pool_task_duration_seconds",
			Help:        "Execution duration for bounded runtime pool work.",
			ConstLabels: labels,
			Buckets:     runtimePressureDurationBuckets,
		}, []string{"component", "pool", "task", "result"}),
	}

	registry.MustRegister(
		m.poolWorkers,
		m.poolInflight,
		runtimePressureQueueCollector{metrics: m},
		m.admissionTotal,
		m.waitDuration,
		m.taskDuration,
	)

	return m
}

func (m *RuntimePressureMetrics) SetPoolWorkers(component, pool string, workers int) {
	if m == nil || m.poolWorkers == nil {
		return
	}
	series := m.boundPoolSeries(component, pool)
	series.workers.Set(float64(clampRuntimePressureInt(workers)))
}

func (m *RuntimePressureMetrics) SetPoolInflight(component, pool string, inflight int) {
	if m == nil || m.poolInflight == nil {
		return
	}
	series := m.boundPoolSeries(component, pool)
	series.inflight.Set(float64(clampRuntimePressureInt(inflight)))
}

// SetPoolInflightRevisioned applies an absolute inflight observation only when
// revision is newer than the last revision retained for the same normalized
// pool. A zero revision preserves the unconditional SetPoolInflight behavior.
func (m *RuntimePressureMetrics) SetPoolInflightRevisioned(component, pool string, revision uint64, inflight int) {
	if revision == 0 {
		m.SetPoolInflight(component, pool, inflight)
		return
	}
	if m == nil || m.poolInflight == nil {
		return
	}
	series := m.boundPoolSeries(component, pool)
	if series.inflightPublication == nil {
		return
	}
	series.inflightPublication.mu.Lock()
	defer series.inflightPublication.mu.Unlock()
	if revision <= series.inflightPublication.revision {
		return
	}
	series.inflight.Set(float64(clampRuntimePressureInt(inflight)))
	series.inflightPublication.revision = revision
}

func (m *RuntimePressureMetrics) SetQueue(component, pool, queue, priority string, obs RuntimePressureQueueObservation) {
	if m == nil {
		return
	}
	series := m.boundQueueSeries(component, pool, queue, priority)
	series.publication.mu.Lock()
	defer series.publication.mu.Unlock()
	if series.depth != nil {
		v := float64(clampRuntimePressureInt(obs.Depth))
		series.publication.depth = v
		series.depth.Set(v)
	}
	if series.capacity != nil {
		v := float64(clampRuntimePressureInt(obs.Capacity))
		series.publication.capacity = v
		series.capacity.Set(v)
	}
	if series.bytes != nil {
		v := float64(clampRuntimePressureInt64(obs.Bytes))
		series.publication.bytes = v
		series.bytes.Set(v)
	}
	if series.bytesCapacity != nil {
		v := float64(clampRuntimePressureInt64(obs.BytesCapacity))
		series.publication.bytesCapacity = v
		series.bytesCapacity.Set(v)
	}
}

// SetQueueRevisioned applies an absolute queue observation only when revision is
// newer than the last revision retained for the same normalized series. A zero
// revision preserves the unconditional SetQueue behavior for unversioned callers.
func (m *RuntimePressureMetrics) SetQueueRevisioned(component, pool, queue, priority string, revision uint64, obs RuntimePressureQueueObservation) {
	if revision == 0 {
		m.SetQueue(component, pool, queue, priority, obs)
		return
	}
	if m == nil {
		return
	}
	series := m.boundQueueSeries(component, pool, queue, priority)
	if series.publication == nil {
		return
	}
	series.publication.mu.Lock()
	defer series.publication.mu.Unlock()
	if revision <= series.publication.revision {
		return
	}
	if series.depth != nil {
		v := float64(clampRuntimePressureInt(obs.Depth))
		series.publication.depth = v
		series.depth.Set(v)
	}
	if series.capacity != nil {
		v := float64(clampRuntimePressureInt(obs.Capacity))
		series.publication.capacity = v
		series.capacity.Set(v)
	}
	if series.bytes != nil {
		v := float64(clampRuntimePressureInt64(obs.Bytes))
		series.publication.bytes = v
		series.bytes.Set(v)
	}
	if series.bytesCapacity != nil {
		v := float64(clampRuntimePressureInt64(obs.BytesCapacity))
		series.publication.bytesCapacity = v
		series.bytesCapacity.Set(v)
	}
	series.publication.revision = revision
}

func (m *RuntimePressureMetrics) SetQueueDepth(component, pool, queue, priority string, depth int) {
	if m == nil || m.queueDepth == nil {
		return
	}
	series := m.boundQueueSeries(component, pool, queue, priority)
	series.publication.mu.Lock()
	defer series.publication.mu.Unlock()
	v := float64(clampRuntimePressureInt(depth))
	series.publication.depth = v
	series.depth.Set(v)
}

func (m *RuntimePressureMetrics) SetQueueCapacity(component, pool, queue, priority string, capacity int) {
	if m == nil || m.queueCapacity == nil {
		return
	}
	series := m.boundQueueSeries(component, pool, queue, priority)
	series.publication.mu.Lock()
	defer series.publication.mu.Unlock()
	v := float64(clampRuntimePressureInt(capacity))
	series.publication.capacity = v
	series.capacity.Set(v)
}

func (m *RuntimePressureMetrics) SetQueueBytes(component, pool, queue, priority string, bytes int64) {
	if m == nil || m.queueBytes == nil {
		return
	}
	series := m.boundQueueSeries(component, pool, queue, priority)
	series.publication.mu.Lock()
	defer series.publication.mu.Unlock()
	v := float64(clampRuntimePressureInt64(bytes))
	series.publication.bytes = v
	series.bytes.Set(v)
}

func (m *RuntimePressureMetrics) SetQueueBytesCapacity(component, pool, queue, priority string, capacity int64) {
	if m == nil || m.queueBytesCapacity == nil {
		return
	}
	series := m.boundQueueSeries(component, pool, queue, priority)
	series.publication.mu.Lock()
	defer series.publication.mu.Unlock()
	v := float64(clampRuntimePressureInt64(capacity))
	series.publication.bytesCapacity = v
	series.bytesCapacity.Set(v)
}

// ObserveAdmissions publishes an exact batch of admission outcomes.
func (m *RuntimePressureMetrics) ObserveAdmissions(component, pool, queue, priority, result string, count uint64) {
	if m == nil || m.admissionTotal == nil {
		return
	}
	m.boundAdmissionCounter(component, pool, queue, priority, result).Add(float64(count))
}

func (m *RuntimePressureMetrics) ObserveAdmission(component, pool, queue, priority, result string) {
	if m == nil || m.admissionTotal == nil {
		return
	}
	m.boundAdmissionCounter(component, pool, queue, priority, result).Inc()
}

func (m *RuntimePressureMetrics) ObserveQueueWait(component, pool, queue, priority, result string, d time.Duration) {
	if m == nil || m.waitDuration == nil {
		return
	}
	m.boundWaitObserver(component, pool, queue, priority, result).Observe(clampRuntimePressureDuration(d).Seconds())
}

func (m *RuntimePressureMetrics) ObserveTaskDuration(component, pool, task, result string, d time.Duration) {
	if m == nil || m.taskDuration == nil {
		return
	}
	m.boundTaskObserver(component, pool, task, result).Observe(clampRuntimePressureDuration(d).Seconds())
}

func (m *RuntimePressureMetrics) boundPoolSeries(component, pool string) runtimePressurePoolSeries {
	key := runtimePressurePoolKey{
		component: normalizeRuntimePressureLabel(component),
		pool:      normalizeRuntimePressureLabel(pool),
	}
	m.seriesMu.RLock()
	series, ok := m.poolSeries[key]
	m.seriesMu.RUnlock()
	if ok {
		return series
	}

	m.seriesMu.Lock()
	defer m.seriesMu.Unlock()
	if series, ok = m.poolSeries[key]; ok {
		return series
	}
	if m.poolWorkers != nil {
		series.workers = m.poolWorkers.WithLabelValues(key.component, key.pool)
	}
	if m.poolInflight != nil {
		series.inflight = m.poolInflight.WithLabelValues(key.component, key.pool)
	}
	series.inflightPublication = &runtimePressurePoolPublication{}
	if m.poolSeries == nil {
		m.poolSeries = make(map[runtimePressurePoolKey]runtimePressurePoolSeries)
	}
	m.poolSeries[key] = series
	return series
}

func (m *RuntimePressureMetrics) boundQueueSeries(component, pool, queue, priority string) *runtimePressureQueueSeries {
	key := runtimePressureQueueKey{
		component: normalizeRuntimePressureLabel(component),
		pool:      normalizeRuntimePressureLabel(pool),
		queue:     normalizeRuntimePressureLabel(queue),
		priority:  normalizeRuntimePressurePriority(priority),
	}
	m.seriesMu.RLock()
	series, ok := m.queueSeries[key]
	m.seriesMu.RUnlock()
	if ok {
		return series
	}

	m.seriesMu.Lock()
	defer m.seriesMu.Unlock()
	if series, ok = m.queueSeries[key]; ok {
		return series
	}
	series = &runtimePressureQueueSeries{}
	var sampleDesc *prometheus.Desc
	if m.queueDepth != nil {
		series.depth = m.queueDepth.WithLabelValues(key.component, key.pool, key.queue, key.priority)
		series.depthDesc = series.depth.Desc()
		sampleDesc = series.depthDesc
	}
	if m.queueCapacity != nil {
		series.capacity = m.queueCapacity.WithLabelValues(key.component, key.pool, key.queue, key.priority)
		series.capacityDesc = series.capacity.Desc()
		if sampleDesc == nil {
			sampleDesc = series.capacityDesc
		}
	}
	if m.queueBytes != nil {
		series.bytes = m.queueBytes.WithLabelValues(key.component, key.pool, key.queue, key.priority)
		series.bytesDesc = series.bytes.Desc()
		if sampleDesc == nil {
			sampleDesc = series.bytesDesc
		}
	}
	if m.queueBytesCapacity != nil {
		series.bytesCapacity = m.queueBytesCapacity.WithLabelValues(key.component, key.pool, key.queue, key.priority)
		series.bytesCapacityDesc = series.bytesCapacity.Desc()
		if sampleDesc == nil {
			sampleDesc = series.bytesCapacityDesc
		}
	}
	if sampleDesc != nil {
		series.promLabels = prometheus.MakeLabelPairs(sampleDesc, []string{key.component, key.pool, key.queue, key.priority})
	}
	series.zeroDepth = newRuntimePressureConstGauge(series.depthDesc, series.promLabels, 0)
	series.zeroCapacity = newRuntimePressureConstGauge(series.capacityDesc, series.promLabels, 0)
	series.zeroBytes = newRuntimePressureConstGauge(series.bytesDesc, series.promLabels, 0)
	series.zeroBytesCapacity = newRuntimePressureConstGauge(series.bytesCapacityDesc, series.promLabels, 0)
	series.publication = &runtimePressureQueuePublication{
		constCapacity:      series.zeroCapacity,
		constBytesCapacity: series.zeroBytesCapacity,
	}
	if m.queueSeries == nil {
		m.queueSeries = make(map[runtimePressureQueueKey]*runtimePressureQueueSeries)
	}
	m.queueSeries[key] = series
	var prev []*runtimePressureQueueSeries
	if prevPtr := m.queueEntries.Load(); prevPtr != nil {
		prev = *prevPtr
	}
	entries := make([]*runtimePressureQueueSeries, len(prev)+1)
	copy(entries, prev)
	entries[len(prev)] = series
	m.queueEntries.Store(&entries)
	return series
}

func (m *RuntimePressureMetrics) boundAdmissionCounter(component, pool, queue, priority, result string) prometheus.Counter {
	key := runtimePressureResultKey{
		runtimePressureQueueKey: runtimePressureQueueKey{
			component: normalizeRuntimePressureLabel(component),
			pool:      normalizeRuntimePressureLabel(pool),
			queue:     normalizeRuntimePressureLabel(queue),
			priority:  normalizeRuntimePressurePriority(priority),
		},
		result: NormalizeRuntimePressureResult(result),
	}
	m.seriesMu.RLock()
	series, ok := m.admissionSeries[key]
	m.seriesMu.RUnlock()
	if ok {
		return series
	}

	m.seriesMu.Lock()
	defer m.seriesMu.Unlock()
	if series, ok = m.admissionSeries[key]; ok {
		return series
	}
	series = m.admissionTotal.WithLabelValues(key.component, key.pool, key.queue, key.priority, key.result)
	if m.admissionSeries == nil {
		m.admissionSeries = make(map[runtimePressureResultKey]prometheus.Counter)
	}
	m.admissionSeries[key] = series
	return series
}

func (m *RuntimePressureMetrics) boundWaitObserver(component, pool, queue, priority, result string) prometheus.Observer {
	key := runtimePressureResultKey{
		runtimePressureQueueKey: runtimePressureQueueKey{
			component: normalizeRuntimePressureLabel(component),
			pool:      normalizeRuntimePressureLabel(pool),
			queue:     normalizeRuntimePressureLabel(queue),
			priority:  normalizeRuntimePressurePriority(priority),
		},
		result: NormalizeRuntimePressureResult(result),
	}
	m.seriesMu.RLock()
	series, ok := m.waitSeries[key]
	m.seriesMu.RUnlock()
	if ok {
		return series
	}

	m.seriesMu.Lock()
	defer m.seriesMu.Unlock()
	if series, ok = m.waitSeries[key]; ok {
		return series
	}
	series = m.waitDuration.WithLabelValues(key.component, key.pool, key.queue, key.priority, key.result)
	if m.waitSeries == nil {
		m.waitSeries = make(map[runtimePressureResultKey]prometheus.Observer)
	}
	m.waitSeries[key] = series
	return series
}

func (m *RuntimePressureMetrics) boundTaskObserver(component, pool, task, result string) prometheus.Observer {
	key := runtimePressureTaskKey{
		component: normalizeRuntimePressureLabel(component),
		pool:      normalizeRuntimePressureLabel(pool),
		task:      normalizeRuntimePressureLabel(task),
		result:    NormalizeRuntimePressureResult(result),
	}
	m.seriesMu.RLock()
	series, ok := m.taskSeries[key]
	m.seriesMu.RUnlock()
	if ok {
		return series
	}

	m.seriesMu.Lock()
	defer m.seriesMu.Unlock()
	if series, ok = m.taskSeries[key]; ok {
		return series
	}
	series = m.taskDuration.WithLabelValues(key.component, key.pool, key.task, key.result)
	if m.taskSeries == nil {
		m.taskSeries = make(map[runtimePressureTaskKey]prometheus.Observer)
	}
	m.taskSeries[key] = series
	return series
}

// NormalizeRuntimePressureResult maps raw outcomes into the stable runtime pressure result label set.
func NormalizeRuntimePressureResult(result string) string {
	switch result {
	case "ok",
		"full",
		"busy",
		"closed",
		"canceled",
		"timeout",
		"too_large",
		"invalid",
		"dropped",
		"coalesced",
		"stopped",
		"dirty",
		"requeued",
		"err":
		return result
	default:
		return "other"
	}
}

func normalizeRuntimePressureLabel(value string) string {
	if value == "" {
		return "unknown"
	}
	return value
}

func normalizeRuntimePressurePriority(priority string) string {
	if priority == "" {
		return "none"
	}
	return priority
}

func clampRuntimePressureInt(value int) int {
	if value < 0 {
		return 0
	}
	return value
}

func clampRuntimePressureInt64(value int64) int64 {
	if value < 0 {
		return 0
	}
	return value
}

func clampRuntimePressureDuration(d time.Duration) time.Duration {
	if d < 0 {
		return 0
	}
	return d
}
