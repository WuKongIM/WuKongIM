package metrics

import (
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

var (
	conversationListSizeBuckets = []float64{0, 1, 2, 4, 8, 16, 32, 64, 128, 200, 256}
	conversationResultLabels    = [4]string{"ok", "invalid_request", "not_configured", "error"}
	conversationDoneLabels      = [2]string{"false", "true"}
	membershipDirectoryLabels   = [2]string{"ordinary", "cmd"}
	membershipOperationLabels   = [6]string{"upsert", "tombstone", "read_seq", "hide", "activate", "ack"}
)

type directoryListSeries struct {
	total             prometheus.Counter
	duration          prometheus.Observer
	scannedCandidates prometheus.Observer
	returnedItems     prometheus.Observer
	deletes           prometheus.Observer
	unresolved        prometheus.Observer
}

type hydrationBatchSeries struct {
	total       prometheus.Counter
	duration    prometheus.Observer
	items       prometheus.Observer
	remoteCalls prometheus.Observer
	localReads  prometheus.Observer
}

// ConversationMetrics exposes bounded membership-directory and Channel-head
// hydration costs. Labels deliberately exclude UID and channel identity.
type ConversationMetrics struct {
	stages                 *conversationReadStageMetrics
	persisted              *persistedReadMetrics
	listTotal              *prometheus.CounterVec
	listDuration           *prometheus.HistogramVec
	listScannedCandidates  *prometheus.HistogramVec
	listReturnedItems      *prometheus.HistogramVec
	listDeletes            *prometheus.HistogramVec
	listUnresolved         *prometheus.HistogramVec
	hydrationTotal         *prometheus.CounterVec
	hydrationDuration      *prometheus.HistogramVec
	hydrationItems         *prometheus.HistogramVec
	hydrationRemoteCalls   *prometheus.HistogramVec
	hydrationLocalReads    *prometheus.HistogramVec
	membershipMutationRows *prometheus.CounterVec

	listSeriesBound      [4][2]atomic.Pointer[directoryListSeries]
	hydrationSeriesBound [4]atomic.Pointer[hydrationBatchSeries]
	membershipRowsBound  [2][6]prometheus.Counter
}

func newConversationMetrics(registry prometheus.Registerer, labels prometheus.Labels) *ConversationMetrics {
	m := &ConversationMetrics{
		stages:    newConversationReadStageMetrics(registry, labels),
		persisted: newPersistedReadMetrics(registry, labels),
		listTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "wukongim_conversation_directory_list_total", Help: "Membership-backed conversation directory requests.", ConstLabels: labels,
		}, []string{"result", "done"}),
		listDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "wukongim_conversation_directory_list_duration_seconds", Help: "Membership-backed conversation directory request latency.", ConstLabels: labels, Buckets: gatewayFrameDurationBuckets,
		}, []string{"result", "done"}),
		listScannedCandidates: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "wukongim_conversation_directory_scanned_candidates", Help: "Membership candidates scanned per directory request.", ConstLabels: labels, Buckets: conversationListSizeBuckets,
		}, []string{"result", "done"}),
		listReturnedItems: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "wukongim_conversation_directory_returned_items", Help: "Transient conversations returned per directory request.", ConstLabels: labels, Buckets: conversationListSizeBuckets,
		}, []string{"result", "done"}),
		listDeletes: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "wukongim_conversation_directory_deletes", Help: "Directory deletion keys returned per request.", ConstLabels: labels, Buckets: conversationListSizeBuckets,
		}, []string{"result", "done"}),
		listUnresolved: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "wukongim_conversation_directory_unresolved", Help: "Retryable channel keys returned per directory request.", ConstLabels: labels, Buckets: conversationListSizeBuckets,
		}, []string{"result", "done"}),
		hydrationTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "wukongim_conversation_hydration_batch_total", Help: "Channel-head hydration batches by result.", ConstLabels: labels,
		}, []string{"result"}),
		hydrationDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "wukongim_conversation_hydration_batch_duration_seconds", Help: "Channel-head hydration batch latency.", ConstLabels: labels, Buckets: gatewayFrameDurationBuckets,
		}, []string{"result"}),
		hydrationItems: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "wukongim_conversation_hydration_batch_items", Help: "Channel-head items per hydration batch.", ConstLabels: labels, Buckets: conversationListSizeBuckets,
		}, []string{"result"}),
		hydrationRemoteCalls: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "wukongim_conversation_hydration_remote_batch_calls", Help: "Cross-node calls per origin hydration batch.", ConstLabels: labels, Buckets: conversationListSizeBuckets,
		}, []string{"result"}),
		hydrationLocalReads: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "wukongim_conversation_hydration_local_reads", Help: "Leader-local channel-head reads per hydration batch.", ConstLabels: labels, Buckets: conversationListSizeBuckets,
		}, []string{"result"}),
		membershipMutationRows: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "wukongim_conversation_membership_mutation_rows_total", Help: "Successfully proposed UID-directory mutation rows by directory and operation.", ConstLabels: labels,
		}, []string{"directory", "operation"}),
	}
	// Export bounded zero series so cold-process read gates can distinguish no writes from missing instrumentation.
	for di, directory := range membershipDirectoryLabels {
		for oi, operation := range membershipOperationLabels {
			m.membershipRowsBound[di][oi] = m.membershipMutationRows.WithLabelValues(directory, operation)
		}
	}
	registry.MustRegister(
		m.listTotal, m.listDuration, m.listScannedCandidates, m.listReturnedItems,
		m.listDeletes, m.listUnresolved, m.hydrationTotal, m.hydrationDuration,
		m.hydrationItems, m.hydrationRemoteCalls, m.hydrationLocalReads,
		m.membershipMutationRows,
	)
	return m
}

// ObserveMembershipMutation records actual successful UID-directory proposal rows.
func (m *ConversationMetrics) ObserveMembershipMutation(directory, operation string, rows int) {
	if m == nil || rows <= 0 {
		return
	}
	if di, okDir := membershipDirectoryIndex(directory); okDir {
		if oi, okOp := membershipOperationIndex(operation); okOp {
			m.membershipRowsBound[di][oi].Add(float64(rows))
			return
		}
	}
	m.membershipMutationRows.WithLabelValues(boundedMembershipDirectory(directory), boundedMembershipOperation(operation)).Add(float64(rows))
}

func membershipDirectoryIndex(directory string) (int, bool) {
	switch directory {
	case "ordinary":
		return 0, true
	case "cmd":
		return 1, true
	default:
		return 0, false
	}
}

func membershipOperationIndex(operation string) (int, bool) {
	switch operation {
	case "upsert":
		return 0, true
	case "tombstone":
		return 1, true
	case "read_seq":
		return 2, true
	case "hide":
		return 3, true
	case "activate":
		return 4, true
	case "ack":
		return 5, true
	default:
		return 0, false
	}
}

func boundedMembershipDirectory(directory string) string {
	switch directory {
	case "ordinary", "cmd":
		return directory
	default:
		return "unknown"
	}
}

func boundedMembershipOperation(operation string) string {
	switch operation {
	case "upsert", "tombstone", "read_seq", "hide", "activate", "ack":
		return operation
	default:
		return "unknown"
	}
}

func (m *ConversationMetrics) directoryListHandles(resultIdx, doneIdx int) *directoryListSeries {
	slot := &m.listSeriesBound[resultIdx][doneIdx]
	if h := slot.Load(); h != nil {
		return h
	}
	result := conversationResultLabels[resultIdx]
	doneLabel := conversationDoneLabels[doneIdx]
	h := &directoryListSeries{
		total:             m.listTotal.WithLabelValues(result, doneLabel),
		duration:          m.listDuration.WithLabelValues(result, doneLabel),
		scannedCandidates: m.listScannedCandidates.WithLabelValues(result, doneLabel),
		returnedItems:     m.listReturnedItems.WithLabelValues(result, doneLabel),
		deletes:           m.listDeletes.WithLabelValues(result, doneLabel),
		unresolved:        m.listUnresolved.WithLabelValues(result, doneLabel),
	}
	slot.Store(h)
	return h
}

func (m *ConversationMetrics) hydrationBatchHandles(resultIdx int) *hydrationBatchSeries {
	slot := &m.hydrationSeriesBound[resultIdx]
	if h := slot.Load(); h != nil {
		return h
	}
	result := conversationResultLabels[resultIdx]
	h := &hydrationBatchSeries{
		total:       m.hydrationTotal.WithLabelValues(result),
		duration:    m.hydrationDuration.WithLabelValues(result),
		items:       m.hydrationItems.WithLabelValues(result),
		remoteCalls: m.hydrationRemoteCalls.WithLabelValues(result),
		localReads:  m.hydrationLocalReads.WithLabelValues(result),
	}
	slot.Store(h)
	return h
}

// ObserveDirectoryList records one membership page and its client-visible outcomes.
func (m *ConversationMetrics) ObserveDirectoryList(result string, done bool, duration time.Duration, scanned, returned, deletes, unresolved int) {
	if m == nil {
		return
	}
	doneIdx := 0
	if done {
		doneIdx = 1
	}
	h := m.directoryListHandles(boundedConversationResultIndex(result), doneIdx)
	h.total.Inc()
	h.duration.Observe(nonNegativeConversationDuration(duration).Seconds())
	h.scannedCandidates.Observe(float64(nonNegativeConversationCount(scanned)))
	h.returnedItems.Observe(float64(nonNegativeConversationCount(returned)))
	h.deletes.Observe(float64(nonNegativeConversationCount(deletes)))
	h.unresolved.Observe(float64(nonNegativeConversationCount(unresolved)))
}

// ObserveHydrationBatch records route grouping and local read amplification.
func (m *ConversationMetrics) ObserveHydrationBatch(result string, duration time.Duration, items, remoteCalls, localReads int) {
	if m == nil {
		return
	}
	h := m.hydrationBatchHandles(boundedConversationResultIndex(result))
	h.total.Inc()
	h.duration.Observe(nonNegativeConversationDuration(duration).Seconds())
	h.items.Observe(float64(nonNegativeConversationCount(items)))
	h.remoteCalls.Observe(float64(nonNegativeConversationCount(remoteCalls)))
	h.localReads.Observe(float64(nonNegativeConversationCount(localReads)))
}

func boundedConversationResultIndex(result string) int {
	switch result {
	case "ok":
		return 0
	case "invalid_request":
		return 1
	case "not_configured":
		return 2
	default:
		return 3
	}
}

func nonNegativeConversationDuration(duration time.Duration) time.Duration {
	if duration < 0 {
		return 0
	}
	return duration
}

func nonNegativeConversationCount(value int) int {
	if value < 0 {
		return 0
	}
	return value
}

func nonNegative(value int) int {
	return nonNegativeConversationCount(value)
}
