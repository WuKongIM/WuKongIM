package metrics

import (
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

var channelAppendItemBuckets = []float64{1, 2, 4, 8, 16, 32, 64, 128, 256, 512, 1024}

var channelAppendPostCommitResults = [...]string{
	"ok", "mixed", "canceled", "timeout", "backpressured", "channel_busy", "route_not_ready",
	"stale_route", "stale_completion", "not_authority", "not_leader", "channel_not_found",
	"append_result_missing", "append_failed", "commit_failed", "invalid_subscribers", "invalid_cursor",
	"unsupported", "auth_fail", "invalid_request", "system_error", "other",
}

// ChannelAppendMetrics exposes internal channel authority writer metrics.
type ChannelAppendMetrics struct {
	routerTotal              *prometheus.CounterVec
	routerDuration           *prometheus.HistogramVec
	routerItemDuration       *prometheus.HistogramVec
	routerItems              *prometheus.HistogramVec
	routerGroupInflight      *prometheus.GaugeVec
	routerGroupCapacity      *prometheus.GaugeVec
	localAdmissionTotal      *prometheus.CounterVec
	localAdmissionItems      *prometheus.HistogramVec
	writerAdmission          *prometheus.GaugeVec
	writerAdmissionCap       *prometheus.GaugeVec
	writerPoolRunning        *prometheus.GaugeVec
	writerPoolCap            *prometheus.GaugeVec
	writerStateItems         *prometheus.GaugeVec
	postCommitHandoff        *prometheus.GaugeVec
	postCommitHandoffCap     *prometheus.GaugeVec
	postCommitRetryQueue     *prometheus.GaugeVec
	postCommitRetryContended *prometheus.GaugeVec
	effectPoolSubmit         *prometheus.CounterVec
	effectPoolInflight       *prometheus.GaugeVec
	effectPoolCap            *prometheus.GaugeVec
	effectPoolSaturated      *prometheus.GaugeVec
	effectTotal              *prometheus.CounterVec
	effectDuration           *prometheus.HistogramVec
	effectItems              *prometheus.HistogramVec
	idempotencyRecoveryItems *prometheus.CounterVec

	routerPressureOnce       sync.Once
	routerGroupInflightGauge prometheus.Gauge
	routerGroupCapacityGauge prometheus.Gauge

	writerPressureOnce            sync.Once
	writerAdmissionGauge          prometheus.Gauge
	writerAdmissionCapGauge       prometheus.Gauge
	writerPoolRunningGauge        prometheus.Gauge
	writerPoolCapGauge            prometheus.Gauge
	writerStatePendingAppendGauge prometheus.Gauge
	writerStateInflightGauge      prometheus.Gauge
	writerStatePostCommitGauge    prometheus.Gauge
	postCommitHandoffGauge        prometheus.Gauge
	postCommitHandoffCapGauge     prometheus.Gauge
	postCommitRetryQueueGauge     prometheus.Gauge
	postCommitRetryContendedGauge prometheus.Gauge

	hotSeriesMu          sync.RWMutex
	routerSeries         map[[2]string]*channelAppendRouterSeries
	localAdmissionSeries map[string]*channelAppendLocalAdmissionSeries
	effectSeries         map[[2]string]*channelAppendEffectSeries
	effectPoolStage      map[string]*channelAppendEffectPoolStageSeries
	effectPoolSubmitMap  map[[2]string]prometheus.Counter
}

type channelAppendRouterSeries struct {
	total        prometheus.Counter
	duration     prometheus.Observer
	items        prometheus.Observer
	itemDuration prometheus.Observer
}

type channelAppendLocalAdmissionSeries struct {
	total prometheus.Counter
	items prometheus.Observer
}

type channelAppendEffectSeries struct {
	total    prometheus.Counter
	duration prometheus.Observer
	items    prometheus.Observer
}

type channelAppendEffectPoolStageSeries struct {
	inflight  prometheus.Gauge
	cap       prometheus.Gauge
	saturated prometheus.Gauge
}

func newChannelAppendMetrics(registry prometheus.Registerer, labels prometheus.Labels) *ChannelAppendMetrics {
	m := &ChannelAppendMetrics{
		routerTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name:        "wukongim_channelappend_router_total",
			Help:        "Total internal channel append router operations by path and result.",
			ConstLabels: labels,
		}, []string{"path", "result"}),
		routerDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:        "wukongim_channelappend_router_duration_seconds",
			Help:        "Internal channel append router operation latency in seconds.",
			ConstLabels: labels,
			Buckets:     channelRuntimeDurationBuckets,
		}, []string{"path", "result"}),
		routerItemDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:        "wukongim_channelappend_router_item_duration_seconds",
			Help:        "Complete router-batch latency attributed to each input SEND item.",
			ConstLabels: labels,
			Buckets:     channelRuntimeDurationBuckets,
		}, []string{"path", "result"}),
		routerItems: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:        "wukongim_channelappend_router_items",
			Help:        "Number of SEND items in each internal channel append router operation.",
			ConstLabels: labels,
			Buckets:     channelAppendItemBuckets,
		}, []string{"path", "result"}),
		routerGroupInflight: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_channelappend_router_group_inflight",
			Help:        "Current canonical-channel router groups submitted across concurrent SEND batches.",
			ConstLabels: labels,
		}, nil),
		routerGroupCapacity: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_channelappend_router_group_capacity",
			Help:        "Configured node-local concurrent channelappend router group capacity.",
			ConstLabels: labels,
		}, nil),
		localAdmissionTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name:        "wukongim_channelappend_local_admission_total",
			Help:        "Total local channel authority writer admission attempts.",
			ConstLabels: labels,
		}, []string{"result"}),
		localAdmissionItems: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:        "wukongim_channelappend_local_admission_items",
			Help:        "Number of SEND items in each local channel authority writer admission attempt.",
			ConstLabels: labels,
			Buckets:     channelAppendItemBuckets,
		}, []string{"result"}),
		writerAdmission: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_channelappend_writer_admission_depth",
			Help:        "Current admitted-but-incomplete internal channel append items.",
			ConstLabels: labels,
		}, nil),
		writerAdmissionCap: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_channelappend_writer_admission_capacity",
			Help:        "Configured admitted item capacity for the internal channel append group.",
			ConstLabels: labels,
		}, nil),
		writerPoolRunning: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_channelappend_writer_pool_running",
			Help:        "Current running workers in the internal channel append foreground append pool.",
			ConstLabels: labels,
		}, nil),
		writerPoolCap: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_channelappend_writer_pool_capacity",
			Help:        "Configured internal channel append foreground append pool capacity.",
			ConstLabels: labels,
		}, nil),
		writerStateItems: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_channelappend_writer_state_items",
			Help:        "Current channel append state item counts by kind.",
			ConstLabels: labels,
		}, []string{"kind"}),
		postCommitHandoff: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_channelappend_post_commit_handoff_depth",
			Help:        "Current messages owning a channel append reservation across pending append, append execution, and durable post-commit work.",
			ConstLabels: labels,
		}, nil),
		postCommitHandoffCap: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_channelappend_post_commit_handoff_capacity",
			Help:        "Configured message reservation capacity spanning pending append, append execution, and durable post-commit work.",
			ConstLabels: labels,
		}, nil),
		postCommitRetryQueue: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_channelappend_post_commit_retry_queue_depth",
			Help:        "Current de-duplicated channel writers waiting in the post-commit retry FIFO.",
			ConstLabels: labels,
		}, nil),
		postCommitRetryContended: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_channelappend_post_commit_retry_contended",
			Help:        "Whether an older post-commit retry writer is waiting for or owns the retry turn.",
			ConstLabels: labels,
		}, nil),
		effectPoolSubmit: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name:        "wukongim_channelappend_effect_pool_submit_total",
			Help:        "Total internal channel append effect pool submit attempts by stage and result.",
			ConstLabels: labels,
		}, []string{"stage", "result"}),
		effectPoolInflight: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_channelappend_effect_pool_inflight",
			Help:        "Current internal channel append effect pool inflight workers by stage.",
			ConstLabels: labels,
		}, []string{"stage"}),
		effectPoolCap: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_channelappend_effect_pool_capacity",
			Help:        "Configured internal channel append effect pool capacity by stage.",
			ConstLabels: labels,
		}, []string{"stage"}),
		effectPoolSaturated: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_channelappend_effect_pool_saturated",
			Help:        "Whether the internal channel append effect pool is saturated by stage.",
			ConstLabels: labels,
		}, []string{"stage"}),
		effectTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name:        "wukongim_channelappend_effect_total",
			Help:        "Total internal channel append asynchronous effects by stage and result.",
			ConstLabels: labels,
		}, []string{"stage", "result"}),
		effectDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:        "wukongim_channelappend_effect_duration_seconds",
			Help:        "Internal channel append asynchronous effect latency in seconds.",
			ConstLabels: labels,
			Buckets:     channelRuntimeDurationBuckets,
		}, []string{"stage", "result"}),
		effectItems: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:        "wukongim_channelappend_effect_items",
			Help:        "Number of logical items handled by each internal channel append effect.",
			ConstLabels: labels,
			Buckets:     channelAppendItemBuckets,
		}, []string{"stage", "result"}),
		idempotencyRecoveryItems: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name:        "wukongim_channelappend_idempotency_recovery_items_total",
			Help:        "Total channel append items entering durable idempotency recovery by final low-cardinality outcome.",
			ConstLabels: labels,
		}, []string{"result"}),
	}
	// Materialize idle writer-state series so quiescence checks can distinguish zero backlog from a missing metric contract.
	for _, kind := range []string{"pending_append", "append_inflight", "post_commit_backlog"} {
		m.writerStateItems.WithLabelValues(kind).Set(0)
	}
	m.postCommitHandoff.WithLabelValues().Set(0)
	m.postCommitHandoffCap.WithLabelValues().Set(0)
	m.postCommitRetryQueue.WithLabelValues().Set(0)
	m.postCommitRetryContended.WithLabelValues().Set(0)
	m.routerGroupInflight.WithLabelValues().Set(0)
	m.routerGroupCapacity.WithLabelValues().Set(0)
	// Materialize the append/ok histogram without recording a synthetic observation.
	_ = m.effectItems.WithLabelValues("append", "ok")
	// Materialize the closed post-commit terminal partition so a zero failure
	// delta is directly observable at both native baseline boundaries.
	for _, result := range channelAppendPostCommitResults {
		m.effectTotal.WithLabelValues("post_commit", result).Add(0)
	}

	registry.MustRegister(
		m.routerTotal,
		m.routerDuration,
		m.routerItemDuration,
		m.routerItems,
		m.routerGroupInflight,
		m.routerGroupCapacity,
		m.localAdmissionTotal,
		m.localAdmissionItems,
		m.writerAdmission,
		m.writerAdmissionCap,
		m.writerPoolRunning,
		m.writerPoolCap,
		m.writerStateItems,
		m.postCommitHandoff,
		m.postCommitHandoffCap,
		m.postCommitRetryQueue,
		m.postCommitRetryContended,
		m.effectPoolSubmit,
		m.effectPoolInflight,
		m.effectPoolCap,
		m.effectPoolSaturated,
		m.effectTotal,
		m.effectDuration,
		m.effectItems,
		m.idempotencyRecoveryItems,
	)

	return m
}

// ObserveIdempotencyRecovery records final item outcomes after durable
// idempotency recovery. Zero-valued outcomes do not materialize synthetic
// counter samples.
func (m *ChannelAppendMetrics) ObserveIdempotencyRecovery(recoveredItems int, unresolvedItems int, lookupErrorItems int) {
	if m == nil {
		return
	}
	if recoveredItems > 0 {
		m.idempotencyRecoveryItems.WithLabelValues("recovered").Add(float64(recoveredItems))
	}
	if unresolvedItems > 0 {
		m.idempotencyRecoveryItems.WithLabelValues("unresolved").Add(float64(unresolvedItems))
	}
	if lookupErrorItems > 0 {
		m.idempotencyRecoveryItems.WithLabelValues("lookup_error").Add(float64(lookupErrorItems))
	}
}

// ObserveRouter records one foreground router group.
func (m *ChannelAppendMetrics) ObserveRouter(path, result string, items int, dur time.Duration) {
	if m == nil {
		return
	}
	if items < 0 {
		items = 0
	}
	key := [2]string{path, result}
	needItemHist := path == "batch" && items > 0
	m.hotSeriesMu.RLock()
	s := m.routerSeries[key]
	m.hotSeriesMu.RUnlock()
	if s == nil || (needItemHist && s.itemDuration == nil) {
		m.hotSeriesMu.Lock()
		if m.routerSeries == nil {
			m.routerSeries = make(map[[2]string]*channelAppendRouterSeries, 8)
		}
		s = m.routerSeries[key]
		if s == nil {
			s = &channelAppendRouterSeries{
				total:    m.routerTotal.WithLabelValues(path, result),
				duration: m.routerDuration.WithLabelValues(path, result),
				items:    m.routerItems.WithLabelValues(path, result),
			}
			m.routerSeries[key] = s
		}
		if needItemHist && s.itemDuration == nil {
			s.itemDuration = m.routerItemDuration.WithLabelValues(path, result)
		}
		m.hotSeriesMu.Unlock()
	}
	seconds := dur.Seconds()
	s.total.Inc()
	s.duration.Observe(seconds)
	if needItemHist {
		for range items {
			s.itemDuration.Observe(seconds)
		}
	}
	s.items.Observe(float64(items))
}

// SetRouterGroupPressure sets shared router group submission pressure.
func (m *ChannelAppendMetrics) SetRouterGroupPressure(inflight int, capacity int) {
	if m == nil {
		return
	}
	if inflight < 0 {
		inflight = 0
	}
	if capacity < 0 {
		capacity = 0
	}
	m.routerPressureOnce.Do(func() {
		m.routerGroupInflightGauge = m.routerGroupInflight.WithLabelValues()
		m.routerGroupCapacityGauge = m.routerGroupCapacity.WithLabelValues()
	})
	m.routerGroupInflightGauge.Set(float64(inflight))
	m.routerGroupCapacityGauge.Set(float64(capacity))
}

// ObserveLocalAdmission records one local writer admission attempt.
func (m *ChannelAppendMetrics) ObserveLocalAdmission(result string, items int) {
	if m == nil {
		return
	}
	if items < 0 {
		items = 0
	}
	m.hotSeriesMu.RLock()
	s := m.localAdmissionSeries[result]
	m.hotSeriesMu.RUnlock()
	if s == nil {
		m.hotSeriesMu.Lock()
		if m.localAdmissionSeries == nil {
			m.localAdmissionSeries = make(map[string]*channelAppendLocalAdmissionSeries, 8)
		}
		s = m.localAdmissionSeries[result]
		if s == nil {
			s = &channelAppendLocalAdmissionSeries{
				total: m.localAdmissionTotal.WithLabelValues(result),
				items: m.localAdmissionItems.WithLabelValues(result),
			}
			m.localAdmissionSeries[result] = s
		}
		m.hotSeriesMu.Unlock()
	}
	s.total.Inc()
	s.items.Observe(float64(items))
}

// SetWriterPressure sets current local writer-group pressure gauges.
func (m *ChannelAppendMetrics) SetWriterPressure(admissionDepth int, admissionCapacity int, workerRunning int, workerCapacity int, pendingAppendItems int, appendInflightItems int, postCommitBacklog int, postCommitHandoffDepth int, postCommitHandoffCapacity int, postCommitRetryQueueDepth int, postCommitRetryContended bool) {
	if m == nil {
		return
	}
	m.writerPressureOnce.Do(func() {
		m.writerAdmissionGauge = m.writerAdmission.WithLabelValues()
		m.writerAdmissionCapGauge = m.writerAdmissionCap.WithLabelValues()
		m.writerPoolRunningGauge = m.writerPoolRunning.WithLabelValues()
		m.writerPoolCapGauge = m.writerPoolCap.WithLabelValues()
		m.writerStatePendingAppendGauge = m.writerStateItems.WithLabelValues("pending_append")
		m.writerStateInflightGauge = m.writerStateItems.WithLabelValues("append_inflight")
		m.writerStatePostCommitGauge = m.writerStateItems.WithLabelValues("post_commit_backlog")
		m.postCommitHandoffGauge = m.postCommitHandoff.WithLabelValues()
		m.postCommitHandoffCapGauge = m.postCommitHandoffCap.WithLabelValues()
		m.postCommitRetryQueueGauge = m.postCommitRetryQueue.WithLabelValues()
		m.postCommitRetryContendedGauge = m.postCommitRetryContended.WithLabelValues()
	})
	m.writerAdmissionGauge.Set(float64(admissionDepth))
	m.writerAdmissionCapGauge.Set(float64(admissionCapacity))
	m.writerPoolRunningGauge.Set(float64(workerRunning))
	m.writerPoolCapGauge.Set(float64(workerCapacity))
	m.writerStatePendingAppendGauge.Set(float64(pendingAppendItems))
	m.writerStateInflightGauge.Set(float64(appendInflightItems))
	m.writerStatePostCommitGauge.Set(float64(postCommitBacklog))
	m.postCommitHandoffGauge.Set(float64(postCommitHandoffDepth))
	m.postCommitHandoffCapGauge.Set(float64(postCommitHandoffCapacity))
	m.postCommitRetryQueueGauge.Set(float64(postCommitRetryQueueDepth))
	if postCommitRetryContended {
		m.postCommitRetryContendedGauge.Set(1)
		return
	}
	m.postCommitRetryContendedGauge.Set(0)
}

// ObserveEffectPool records effect pool admission and pressure.
func (m *ChannelAppendMetrics) ObserveEffectPool(stage, result string, inflight int, capacity int, saturated bool) {
	if m == nil {
		return
	}
	if stage == "" {
		stage = "unknown"
	}
	if result == "" {
		result = "unknown"
	}
	if inflight < 0 {
		inflight = 0
	}
	if capacity < 0 {
		capacity = 0
	}
	needSubmit := result != "released"
	submitKey := [2]string{stage, result}
	m.hotSeriesMu.RLock()
	ps := m.effectPoolStage[stage]
	var submitCounter prometheus.Counter
	if needSubmit {
		submitCounter = m.effectPoolSubmitMap[submitKey]
	}
	m.hotSeriesMu.RUnlock()
	if ps == nil || (needSubmit && submitCounter == nil) {
		m.hotSeriesMu.Lock()
		if m.effectPoolStage == nil {
			m.effectPoolStage = make(map[string]*channelAppendEffectPoolStageSeries, 4)
		}
		ps = m.effectPoolStage[stage]
		if ps == nil {
			ps = &channelAppendEffectPoolStageSeries{
				inflight:  m.effectPoolInflight.WithLabelValues(stage),
				cap:       m.effectPoolCap.WithLabelValues(stage),
				saturated: m.effectPoolSaturated.WithLabelValues(stage),
			}
			m.effectPoolStage[stage] = ps
		}
		if needSubmit {
			if m.effectPoolSubmitMap == nil {
				m.effectPoolSubmitMap = make(map[[2]string]prometheus.Counter, 8)
			}
			submitCounter = m.effectPoolSubmitMap[submitKey]
			if submitCounter == nil {
				submitCounter = m.effectPoolSubmit.WithLabelValues(stage, result)
				m.effectPoolSubmitMap[submitKey] = submitCounter
			}
		}
		m.hotSeriesMu.Unlock()
	}
	if needSubmit {
		submitCounter.Inc()
	}
	ps.inflight.Set(float64(inflight))
	ps.cap.Set(float64(capacity))
	if saturated {
		ps.saturated.Set(1)
		return
	}
	ps.saturated.Set(0)
}

// ObserveEffect records one asynchronous channel append effect.
func (m *ChannelAppendMetrics) ObserveEffect(stage, result string, items int, dur time.Duration) {
	if m == nil {
		return
	}
	if items < 0 {
		items = 0
	}
	if stage == "post_commit" {
		result = normalizeChannelAppendPostCommitResult(result)
	}
	key := [2]string{stage, result}
	m.hotSeriesMu.RLock()
	s := m.effectSeries[key]
	m.hotSeriesMu.RUnlock()
	if s == nil {
		m.hotSeriesMu.Lock()
		if m.effectSeries == nil {
			m.effectSeries = make(map[[2]string]*channelAppendEffectSeries, 16)
		}
		s = m.effectSeries[key]
		if s == nil {
			s = &channelAppendEffectSeries{
				total:    m.effectTotal.WithLabelValues(stage, result),
				duration: m.effectDuration.WithLabelValues(stage, result),
				items:    m.effectItems.WithLabelValues(stage, result),
			}
			m.effectSeries[key] = s
		}
		m.hotSeriesMu.Unlock()
	}
	s.total.Inc()
	s.duration.Observe(dur.Seconds())
	s.items.Observe(float64(items))
}

func normalizeChannelAppendPostCommitResult(result string) string {
	switch result {
	case "ok", "mixed", "canceled", "timeout", "backpressured", "channel_busy", "route_not_ready",
		"stale_route", "stale_completion", "not_authority", "not_leader", "channel_not_found",
		"append_result_missing", "append_failed", "commit_failed", "invalid_subscribers", "invalid_cursor",
		"unsupported", "auth_fail", "invalid_request", "system_error", "other":
		return result
	default:
		return "other"
	}
}
