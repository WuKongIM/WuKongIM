package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"time"
)

// persistedReadMetrics reports node-local batches, never per-Channel series.
// There is no serving-node waiting queue; occupancy samples include all callers.
type persistedReadMetrics struct {
	admission      *prometheus.CounterVec
	inflight       *prometheus.GaugeVec
	limit          prometheus.Gauge
	occupancy      *prometheus.HistogramVec
	duration       *prometheus.HistogramVec
	items          *prometheus.HistogramVec
	admissionBound [3][2]prometheus.Counter
	inflightBound  [3]prometheus.Gauge
	occupancyBound [3][2]prometheus.Observer
	durationBound  [3][3]prometheus.Observer
	itemsBound     [3]prometheus.Observer
}

var (
	persistedReadKinds           = [3]string{"heads", "recents", "other"}
	persistedReadAdmissionLabels = [2]string{"accepted", "rejected"}
	persistedReadDurationLabels  = [3]string{"ok", "error", "byte_budget"}
)

func newPersistedReadMetrics(reg prometheus.Registerer, labels prometheus.Labels) *persistedReadMetrics {
	m := &persistedReadMetrics{
		admission: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "wukongim_conversation_persisted_admission_total", Help: "Serving-node persisted read admissions and immediate refusals.", ConstLabels: labels}, []string{"kind", "result"}),
		inflight:  prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "wukongim_conversation_persisted_inflight", Help: "Currently admitted persisted read batches by kind.", ConstLabels: labels}, []string{"kind"}),
		limit:     prometheus.NewGauge(prometheus.GaugeOpts{Name: "wukongim_conversation_persisted_limit", Help: "Shared serving-node persisted read batch limit, observed at admission.", ConstLabels: labels}),
		occupancy: prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "wukongim_conversation_persisted_occupancy", Help: "Shared occupied batch slots sampled at each admission attempt; concurrent completions can change the sample.", ConstLabels: labels, Buckets: []float64{0, 1, 2, 4, 8, 12, 14, 15, 16}}, []string{"kind", "result"}),
		duration:  prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "wukongim_conversation_persisted_hold_seconds", Help: "Wall time holding a serving-node persisted read slot; excludes pre-admission routing and RPC.", ConstLabels: labels, Buckets: gatewayFrameDurationBuckets}, []string{"kind", "result"}),
		items:     prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "wukongim_conversation_persisted_batch_items", Help: "Requested items in each admitted persisted read batch.", ConstLabels: labels, Buckets: conversationListSizeBuckets}, []string{"kind"}),
	}
	for ki, kind := range persistedReadKinds {
		m.inflightBound[ki] = m.inflight.WithLabelValues(kind)
		m.itemsBound[ki] = m.items.WithLabelValues(kind)
		for ri, result := range persistedReadAdmissionLabels {
			m.admissionBound[ki][ri] = m.admission.WithLabelValues(kind, result)
			m.occupancyBound[ki][ri] = m.occupancy.WithLabelValues(kind, result)
		}
		for ri, result := range persistedReadDurationLabels {
			m.durationBound[ki][ri] = m.duration.WithLabelValues(kind, result)
		}
	}
	reg.MustRegister(m.admission, m.inflight, m.limit, m.occupancy, m.duration, m.items)
	return m
}

func persistedReadKindIndex(kind string) int {
	switch kind {
	case "heads":
		return 0
	case "recents":
		return 1
	default:
		return 2
	}
}

// ObservePersistedReadAdmission records the exact admission decision, not an inferred queue overflow.
func (m *ConversationMetrics) ObservePersistedReadAdmission(kind string, accepted bool, inUse, limit int) {
	if m == nil || m.persisted == nil {
		return
	}
	ki := persistedReadKindIndex(kind)
	ri := 1 // rejected
	if accepted {
		ri = 0 // accepted
		m.persisted.inflightBound[ki].Inc()
	}
	m.persisted.admissionBound[ki][ri].Inc()
	m.persisted.occupancyBound[ki][ri].Observe(float64(nonNegative(inUse)))
	m.persisted.limit.Set(float64(nonNegative(limit)))
}

// ObservePersistedReadCompletion must be called exactly once for each accepted batch.
func (m *ConversationMetrics) ObservePersistedReadCompletion(kind, result string, items int, duration time.Duration) {
	if m == nil || m.persisted == nil {
		return
	}
	ki := persistedReadKindIndex(kind)
	ri := 1 // error
	switch result {
	case "ok":
		ri = 0
	case "byte_budget":
		ri = 2
	}
	m.persisted.inflightBound[ki].Dec()
	m.persisted.durationBound[ki][ri].Observe(nonNegativeConversationDuration(duration).Seconds())
	m.persisted.itemsBound[ki].Observe(float64(nonNegative(items)))
}
