package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	accessmanager "github.com/WuKongIM/WuKongIM/internal/access/manager"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
)

const (
	managerMonitorPrometheusQueryTimeout = 5 * time.Second
	managerMonitorPrometheusJobName      = "wukongim"
	managerMonitorQueryConcurrency       = 8
)

var managerMonitorPrometheusMetricSelectorRE = regexp.MustCompile(`\b((?:wukongim|go)_[a-zA-Z0-9_:]+)(\{[^{}]*\})?`)

var managerRealtimeMonitorCommonMetricKeys = map[string]struct{}{
	"activeConnections":               {},
	"channelAppendLatencyP99":         {},
	"channelISRAnomalies":             {},
	"channelPostCommitRetryDepth":     {},
	"conversationDirectoryLatencyP99": {},
	"conversationUnresolved":          {},
	"controllerApplyGap":              {},
	"controllerOldestTaskAge":         {},
	"controllerRaftStepQueueUsage":    {},
	"deliveryLatencyP99":              {},
	"diagnosticsDroppedRate":          {},
	"entryLatencyP99":                 {},
	"nodeCpuPercent":                  {},
	"nodeMemoryRSS":                   {},
	"pathErrorRate":                   {},
	"presenceEndpointLookupErrorRate": {},
	"retryQueueDepth":                 {},
	"rpcSuccessRate":                  {},
	"sendRate":                        {},
	"sendSuccessRate":                 {},
	"slotApplyGap":                    {},
	"slotLeaderStability":             {},
}

type managerPrometheusMonitorOptions struct {
	// Enabled reports whether Prometheus-backed manager monitor queries may run.
	Enabled bool
	// BaseURL is the Prometheus HTTP API base URL.
	BaseURL string
	// NodeID is the local cluster node ID.
	NodeID uint64
	// NodeName is the local cluster node name.
	NodeName string
	// Client is the HTTP client used for Prometheus API calls.
	Client *http.Client
	// Now returns the current time for deterministic tests.
	Now func() time.Time
	// Control reads bounded manager control snapshots for current cluster health values.
	Control managerClusterControlReader
	// Goroutines supervises bounded Prometheus query fanout.
	Goroutines *goruntimeregistry.Registry
}

type managerPrometheusMonitorProvider struct {
	options managerPrometheusMonitorOptions
	client  *http.Client
	now     func() time.Time
}

type managerMonitorCardResult struct {
	card accessmanager.RealtimeMonitorCard
	err  error
}

type monitorMetricDefinition struct {
	key               string
	category          string
	stage             string
	tone              string
	unit              string
	unavailableReason string
	noDataMessage     string
	query             func(rateWindow string) string
	seriesLabelKeys   []string
	maxSeries         int
	summary           monitorSeriesSummary
	clusterScoped     bool
}

type monitorSeriesSummary uint8

const (
	monitorSummaryLatestMax monitorSeriesSummary = iota
	monitorSummaryLatestSum
)

type monitorMetricQueryResult struct {
	series    []accessmanager.RealtimeMonitorPoint
	allSeries []accessmanager.RealtimeMonitorPoint
}

type prometheusQueryRangeResponse struct {
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
	Data   struct {
		ResultType string                    `json:"resultType"`
		Result     []prometheusMatrixElement `json:"result"`
	} `json:"data"`
}

type prometheusMatrixElement struct {
	Metric map[string]string   `json:"metric"`
	Values [][]json.RawMessage `json:"values"`
}

func newManagerPrometheusMonitorProvider(options managerPrometheusMonitorOptions) *managerPrometheusMonitorProvider {
	client := options.Client
	if client == nil {
		client = &http.Client{Timeout: managerMonitorPrometheusQueryTimeout}
	}
	now := options.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &managerPrometheusMonitorProvider{options: options, client: client, now: now}
}

func (p *managerPrometheusMonitorProvider) RealtimeMonitor(ctx context.Context, query accessmanager.RealtimeMonitorQuery) (accessmanager.RealtimeMonitorResponse, error) {
	now := p.now().UTC()
	if p == nil || !p.options.Enabled || strings.TrimSpace(p.options.BaseURL) == "" {
		return p.monitorDisabledResponse(query, now), nil
	}

	started := time.Now()
	businessDefs := filterMonitorMetricDefinitions(managerMonitorMetricDefinitions(), query.Category)
	clusterDefs := filterClusterMonitorMetricDefinitions(managerClusterMonitorMetricDefinitions(), query.Category)
	totalDefs := len(businessDefs) + len(clusterDefs)
	results := make([]managerMonitorCardResult, totalDefs)
	rateWindow := managerMonitorRateWindow(query.Window, query.Step)
	end := now
	start := end.Add(-query.Window)
	semaphore := make(chan struct{}, managerMonitorQueryConcurrency)
	var queries sync.WaitGroup
	for index, def := range businessDefs {
		queries.Add(1)
		goruntimeregistry.SafeGo(p.options.Goroutines, goruntimeregistry.TaskManagerPrometheusQueryFanout, func() {
			defer queries.Done()
			semaphore <- struct{}{}
			defer func() { <-semaphore }()
			results[index] = p.businessMonitorCard(ctx, def, rateWindow, start, end, query.Step, query.NodeID)
		})
	}
	for clusterIndex, def := range clusterDefs {
		index := len(businessDefs) + clusterIndex
		queries.Add(1)
		goruntimeregistry.SafeGo(p.options.Goroutines, goruntimeregistry.TaskManagerPrometheusQueryFanout, func() {
			defer queries.Done()
			semaphore <- struct{}{}
			defer func() { <-semaphore }()
			results[index] = p.clusterMonitorCard(ctx, def, rateWindow, start, end, query.Step, query.NodeID)
		})
	}
	queries.Wait()

	cards := make([]accessmanager.RealtimeMonitorCard, 0, totalDefs)
	var firstErr error
	var available int
	for _, result := range results {
		cards = append(cards, result.card)
		if result.card.Available {
			available++
		}
		if firstErr == nil && result.err != nil {
			firstErr = result.err
		}
	}

	controlSnapshot := managerClusterControlSnapshot{}
	controlSource := accessmanager.RealtimeMonitorSource{Enabled: false}
	if realtimeMonitorCategoryUsesControlSnapshot(query.Category) {
		controlSnapshot, controlSource = p.controlSnapshot(ctx, query.NodeID)
	}

	status := accessmanager.RealtimeMonitorStatusReady
	sourceErr := ""
	if available == 0 {
		status = accessmanager.RealtimeMonitorStatusPrometheusUnavailable
		if firstErr != nil {
			sourceErr = firstErr.Error()
		} else {
			sourceErr = "prometheus returned no monitor series"
		}
	} else if available < totalDefs {
		status = accessmanager.RealtimeMonitorStatusPartial
		if firstErr != nil {
			sourceErr = firstErr.Error()
		}
	}
	if realtimeMonitorCategoryUsesControlSnapshot(query.Category) && !controlSource.Enabled && status == accessmanager.RealtimeMonitorStatusReady {
		status = accessmanager.RealtimeMonitorStatusPartial
	}

	return accessmanager.RealtimeMonitorResponse{
		Status:        status,
		GeneratedAt:   now,
		WindowSeconds: int(query.Window / time.Second),
		StepSeconds:   int(query.Step / time.Second),
		Scope:         p.monitorScope(query.NodeID),
		Sources: accessmanager.RealtimeMonitorSources{
			Prometheus: accessmanager.RealtimeMonitorPrometheusSource{
				Enabled: true,
				BaseURL: strings.TrimRight(strings.TrimSpace(p.options.BaseURL), "/"),
				QueryMS: time.Since(started).Milliseconds(),
				Error:   sourceErr,
			},
			ControlSnapshot: controlSource,
		},
		Categories: realtimeMonitorCategories(),
		Snapshot:   realtimeMonitorSnapshot(cards, controlSnapshot),
		Cards:      cards,
	}, nil
}

func (p *managerPrometheusMonitorProvider) businessMonitorCard(ctx context.Context, def monitorMetricDefinition, rateWindow string, start, end time.Time, step time.Duration, nodeID uint64) managerMonitorCardResult {
	card := accessmanager.RealtimeMonitorCard{
		Key:      def.key,
		Category: def.category,
		Stage:    def.stage,
		Source:   accessmanager.RealtimeMonitorSourcePrometheus,
		Tone:     def.tone,
		Unit:     def.unit,
	}
	if def.clusterScoped && nodeID != 0 {
		card.Error = "metric is cluster-scoped and unavailable in node view"
		card.UnavailableReason = "cluster_scoped_metric"
		return managerMonitorCardResult{card: card}
	}
	promQL := prometheusFilterNodeID(def.query(rateWindow), nodeID)
	queryResult, err := p.queryRangeForDefinition(ctx, def, promQL, start, end, step)
	card.Series = queryResult.series
	card.Available = len(queryResult.allSeries) > 0 && err == nil
	if err != nil {
		card.Error = err.Error()
		card.UnavailableReason = "prometheus_query_error"
		return managerMonitorCardResult{card: card, err: err}
	}
	if len(queryResult.allSeries) == 0 {
		card.Error = monitorNoDataMessage(def.noDataMessage)
		card.UnavailableReason = monitorUnavailableReason(def.unavailableReason, "prometheus_no_data")
		return managerMonitorCardResult{card: card, err: fmt.Errorf("%s: %s", def.key, card.Error)}
	}
	card.Value = monitorSeriesSummaryValue(queryResult.allSeries, def.summary)
	// Only observed zero errors are healthy; unavailable cards retain their source state.
	if def.key == "runtimePoolAdmissionErrorRate" && card.Value == 0 {
		card.Tone = accessmanager.RealtimeMonitorToneNormal
	}
	card.Stats = monitorCardStats(queryResult.allSeries, step, def.unit)
	return managerMonitorCardResult{card: card}
}

func (p *managerPrometheusMonitorProvider) monitorDisabledResponse(query accessmanager.RealtimeMonitorQuery, now time.Time) accessmanager.RealtimeMonitorResponse {
	return accessmanager.RealtimeMonitorResponse{
		Status:        accessmanager.RealtimeMonitorStatusPrometheusDisabled,
		GeneratedAt:   now,
		WindowSeconds: int(query.Window / time.Second),
		StepSeconds:   int(query.Step / time.Second),
		Scope:         p.monitorScope(query.NodeID),
		Sources: accessmanager.RealtimeMonitorSources{
			Prometheus: accessmanager.RealtimeMonitorPrometheusSource{
				Enabled: false,
				BaseURL: strings.TrimRight(strings.TrimSpace(p.options.BaseURL), "/"),
				Error:   "prometheus is disabled; set WK_METRICS_ENABLE=true and either WK_PROMETHEUS_QUERY_BASE_URL or WK_PROMETHEUS_ENABLE=true",
			},
			ControlSnapshot: accessmanager.RealtimeMonitorSource{Enabled: false},
		},
		Categories: realtimeMonitorCategories(),
		Snapshot:   []accessmanager.RealtimeMonitorSnapshotEntry{},
		Cards:      []accessmanager.RealtimeMonitorCard{},
	}
}

func (p *managerPrometheusMonitorProvider) monitorScope(queryNodeID uint64) accessmanager.RealtimeMonitorScope {
	scope := accessmanager.RealtimeMonitorScope{View: accessmanager.RealtimeMonitorScopeUnified}
	if queryNodeID != 0 {
		scope.NodeID = queryNodeID
		return scope
	}
	if p != nil {
		scope.NodeID = p.options.NodeID
	}
	return scope
}

func (p *managerPrometheusMonitorProvider) queryRange(ctx context.Context, promQL string, start, end time.Time, step time.Duration) ([]accessmanager.RealtimeMonitorPoint, error) {
	return managerMonitorQueryRange(ctx, p.client, p.options.BaseURL, promQL, start, end, step)
}

func (p *managerPrometheusMonitorProvider) queryRangeForDefinition(ctx context.Context, def monitorMetricDefinition, promQL string, start, end time.Time, step time.Duration) (monitorMetricQueryResult, error) {
	var series []accessmanager.RealtimeMonitorPoint
	var err error
	if len(def.seriesLabelKeys) == 0 {
		series, err = p.queryRange(ctx, promQL, start, end, step)
	} else {
		series, err = managerMonitorQueryRangeWithLabels(ctx, p.client, p.options.BaseURL, promQL, start, end, step, def.seriesLabelKeys)
	}
	if err != nil {
		return monitorMetricQueryResult{}, err
	}
	return monitorMetricQueryResult{
		series:    limitMonitorSeries(series, def.maxSeries),
		allSeries: series,
	}, nil
}

func filterMonitorMetricDefinitions(defs []monitorMetricDefinition, category string) []monitorMetricDefinition {
	out := make([]monitorMetricDefinition, 0, len(defs))
	for _, def := range defs {
		if realtimeMonitorDefinitionMatchesCategory(def.key, def.category, category) {
			out = append(out, def)
		}
	}
	return out
}

func filterClusterMonitorMetricDefinitions(defs []clusterMonitorMetricDefinition, category string) []clusterMonitorMetricDefinition {
	out := make([]clusterMonitorMetricDefinition, 0, len(defs))
	for _, def := range defs {
		if realtimeMonitorDefinitionMatchesCategory(def.key, def.category, category) {
			out = append(out, def)
		}
	}
	return out
}

func realtimeMonitorDefinitionMatchesCategory(key string, defCategory string, category string) bool {
	if category == "" || category == accessmanager.RealtimeMonitorCategoryCommon {
		return isCommonRealtimeMonitorMetricKey(key)
	}
	return defCategory == category
}

func isCommonRealtimeMonitorMetricKey(key string) bool {
	_, ok := managerRealtimeMonitorCommonMetricKeys[key]
	return ok
}

func realtimeMonitorCategories() []accessmanager.RealtimeMonitorCategory {
	counts := map[string]int{}
	common := 0
	for _, def := range managerMonitorMetricDefinitions() {
		counts[def.category]++
		if isCommonRealtimeMonitorMetricKey(def.key) {
			common++
		}
	}
	for _, def := range managerClusterMonitorMetricDefinitions() {
		counts[def.category]++
		if isCommonRealtimeMonitorMetricKey(def.key) {
			common++
		}
	}
	return []accessmanager.RealtimeMonitorCategory{
		{Key: accessmanager.RealtimeMonitorCategoryCommon, Count: common},
		{Key: accessmanager.RealtimeMonitorCategoryGateway, Count: counts[accessmanager.RealtimeMonitorCategoryGateway]},
		{Key: accessmanager.RealtimeMonitorCategoryInternal, Count: counts[accessmanager.RealtimeMonitorCategoryInternal]},
		{Key: accessmanager.RealtimeMonitorCategoryMessage, Count: counts[accessmanager.RealtimeMonitorCategoryMessage]},
		{Key: accessmanager.RealtimeMonitorCategoryConversation, Count: counts[accessmanager.RealtimeMonitorCategoryConversation]},
		{Key: accessmanager.RealtimeMonitorCategoryChannel, Count: counts[accessmanager.RealtimeMonitorCategoryChannel]},
		{Key: accessmanager.RealtimeMonitorCategoryDatabase, Count: counts[accessmanager.RealtimeMonitorCategoryDatabase]},
		{Key: accessmanager.RealtimeMonitorCategoryControl, Count: counts[accessmanager.RealtimeMonitorCategoryControl]},
		{Key: accessmanager.RealtimeMonitorCategorySlot, Count: counts[accessmanager.RealtimeMonitorCategorySlot]},
		{Key: accessmanager.RealtimeMonitorCategoryNode, Count: counts[accessmanager.RealtimeMonitorCategoryNode]},
		{Key: accessmanager.RealtimeMonitorCategoryGoroutines, Count: counts[accessmanager.RealtimeMonitorCategoryGoroutines]},
	}
}

func realtimeMonitorCategoryUsesControlSnapshot(category string) bool {
	switch category {
	case "", accessmanager.RealtimeMonitorCategoryCommon, accessmanager.RealtimeMonitorCategoryControl, accessmanager.RealtimeMonitorCategorySlot:
		return true
	default:
		return false
	}
}

func realtimeMonitorSnapshot(cards []accessmanager.RealtimeMonitorCard, control managerClusterControlSnapshot) []accessmanager.RealtimeMonitorSnapshotEntry {
	out := monitorSnapshotFromCards(cards)
	out = append(out, clusterMonitorSnapshot(cards, control)...)
	return out
}

func managerMonitorQueryRange(ctx context.Context, client *http.Client, baseURL, promQL string, start, end time.Time, step time.Duration) ([]accessmanager.RealtimeMonitorPoint, error) {
	results, err := managerMonitorQueryRangeResults(ctx, client, baseURL, promQL, start, end, step)
	if err != nil {
		return nil, err
	}
	return parsePrometheusMatrix(results)
}

func managerMonitorQueryRangeWithLabels(ctx context.Context, client *http.Client, baseURL, promQL string, start, end time.Time, step time.Duration, labelKeys []string) ([]accessmanager.RealtimeMonitorPoint, error) {
	results, err := managerMonitorQueryRangeResults(ctx, client, baseURL, promQL, start, end, step)
	if err != nil {
		return nil, err
	}
	return parsePrometheusMatrixWithLabels(results, labelKeys)
}

func managerMonitorQueryRangeResults(ctx context.Context, client *http.Client, baseURL, promQL string, start, end time.Time, step time.Duration) ([]prometheusMatrixElement, error) {
	base, err := url.Parse(strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/api/v1/query_range")
	if err != nil {
		return nil, fmt.Errorf("prometheus base url invalid: %w", err)
	}
	values := base.Query()
	values.Set("query", promQL)
	values.Set("start", strconv.FormatInt(start.Unix(), 10))
	values.Set("end", strconv.FormatInt(end.Unix(), 10))
	values.Set("step", strconv.FormatInt(int64(step/time.Second), 10))
	base.RawQuery = values.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("create prometheus query request: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("query prometheus: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("read prometheus response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("prometheus query_range returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var decoded prometheusQueryRangeResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return nil, fmt.Errorf("decode prometheus response: %w", err)
	}
	if decoded.Status != "success" {
		if decoded.Error != "" {
			return nil, fmt.Errorf("prometheus query_range failed: %s", decoded.Error)
		}
		return nil, fmt.Errorf("prometheus query_range failed: %s", decoded.Status)
	}
	return decoded.Data.Result, nil
}

func prometheusFilterNodeID(promQL string, nodeID uint64) string {
	return managerMonitorPrometheusMetricSelectorRE.ReplaceAllStringFunc(promQL, func(selector string) string {
		matches := managerMonitorPrometheusMetricSelectorRE.FindStringSubmatch(selector)
		if len(matches) < 3 {
			return selector
		}
		metric := matches[1]
		labels := matches[2]
		injected := make([]string, 0, 2)
		if !prometheusSelectorHasLabel(labels, "job") {
			injected = append(injected, fmt.Sprintf(`job="%s"`, managerMonitorPrometheusJobName))
		}
		if nodeID != 0 && !prometheusSelectorHasLabel(labels, "node_id") {
			injected = append(injected, fmt.Sprintf(`node_id="%d"`, nodeID))
		}
		if len(injected) == 0 {
			return selector
		}
		prefix := strings.Join(injected, ",")
		if labels == "" {
			return metric + "{" + prefix + "}"
		}
		return metric + "{" + prefix + "," + strings.TrimPrefix(labels, "{")
	})
}

func prometheusSelectorHasLabel(labels string, name string) bool {
	return strings.Contains(labels, name+"=")
}

func managerMonitorMetricDefinitions() []monitorMetricDefinition {
	definitions := []monitorMetricDefinition{
		{
			key:             "goroutineProcessHistory",
			category:        accessmanager.RealtimeMonitorCategoryGoroutines,
			stage:           accessmanager.RealtimeMonitorStageRuntimePressure,
			tone:            accessmanager.RealtimeMonitorToneWarning,
			unit:            "goroutines",
			seriesLabelKeys: []string{"node_id", "node_name"},
			maxSeries:       8,
			query: func(string) string {
				return "sum by (node_id, node_name) (wukongim_node_goroutines)"
			},
		},
		{
			key:             "goroutineModuleHistory",
			category:        accessmanager.RealtimeMonitorCategoryGoroutines,
			stage:           accessmanager.RealtimeMonitorStageRuntimePressure,
			tone:            accessmanager.RealtimeMonitorToneNormal,
			unit:            "goroutines",
			seriesLabelKeys: []string{"node_id", "node_name", "module"},
			maxSeries:       8,
			query: func(string) string {
				return "sum by (node_id, node_name, module) (wukongim_goroutines_active)"
			},
		},
		{
			key:   "sendRate",
			stage: accessmanager.RealtimeMonitorStageSendEntry,
			tone:  accessmanager.RealtimeMonitorToneNormal,
			unit:  "msg/s",
			query: func(rateWindow string) string {
				return prometheusZeroFallback("sum(rate(wukongim_gateway_messages_received_total[" + rateWindow + "]))")
			},
		},
		{
			key:   "sendSuccessRate",
			stage: accessmanager.RealtimeMonitorStageSendEntry,
			tone:  accessmanager.RealtimeMonitorToneNormal,
			unit:  "%",
			query: func(rateWindow string) string {
				success := prometheusZeroFallback("sum(rate(wukongim_gateway_sendacks_total{reason=\"success\"}[" + rateWindow + "]))")
				total := prometheusZeroFallback("sum(rate(wukongim_gateway_sendacks_total[" + rateWindow + "]))")
				return "(" + success + " / clamp_min(" + total + ", 1)) * 100"
			},
		},
		{
			key:               "entryLatencyP99",
			stage:             accessmanager.RealtimeMonitorStageSendEntry,
			tone:              accessmanager.RealtimeMonitorToneWarning,
			unit:              "ms",
			unavailableReason: "no_entry_latency_samples",
			noDataMessage:     "no entry latency samples in selected window",
			query: func(rateWindow string) string {
				return "histogram_quantile(0.99, sum(rate(wukongim_gateway_async_send_dispatch_wait_duration_seconds_bucket[" + rateWindow + "])) by (le)) * 1000"
			},
		},
		{
			key:      "messageSendRate",
			category: accessmanager.RealtimeMonitorCategoryMessage,
			stage:    accessmanager.RealtimeMonitorStageSendEntry,
			tone:     accessmanager.RealtimeMonitorToneNormal,
			unit:     "msg/s",
			query: func(rateWindow string) string {
				return prometheusZeroFallback("sum(rate(wukongim_gateway_messages_received_total[" + rateWindow + "]))")
			},
		},
		{
			key:      "messageSendackErrorRate",
			category: accessmanager.RealtimeMonitorCategoryMessage,
			stage:    accessmanager.RealtimeMonitorStageErrorClosure,
			tone:     accessmanager.RealtimeMonitorToneCritical,
			unit:     "%",
			query: func(rateWindow string) string {
				errors := prometheusZeroWhenPresent(
					"sum(rate(wukongim_gateway_sendacks_total{reason!=\"success\"}["+rateWindow+"]))",
					"sum(rate(wukongim_gateway_sendacks_total["+rateWindow+"]))",
				)
				total := prometheusZeroFallback("sum(rate(wukongim_gateway_sendacks_total[" + rateWindow + "]))")
				return "(" + errors + " / clamp_min(" + total + ", 1)) * 100"
			},
		},
		{
			key:   "commitRate",
			stage: accessmanager.RealtimeMonitorStageAppendCommit,
			tone:  accessmanager.RealtimeMonitorToneNormal,
			unit:  "msg/s",
			query: func(rateWindow string) string {
				return prometheusZeroFallback("sum(rate(wukongim_message_append_total{result=\"ok\"}[" + rateWindow + "]))")
			},
		},
		{
			key:   "messageAppendErrorRate",
			stage: accessmanager.RealtimeMonitorStageAppendCommit,
			tone:  accessmanager.RealtimeMonitorToneCritical,
			unit:  "%",
			query: func(rateWindow string) string {
				errors := prometheusZeroWhenPresent(
					"sum(rate(wukongim_message_append_total{result!=\"ok\"}["+rateWindow+"]))",
					"sum(rate(wukongim_message_append_total["+rateWindow+"]))",
				)
				total := prometheusZeroFallback("sum(rate(wukongim_message_append_total[" + rateWindow + "]))")
				return "(" + errors + " / clamp_min(" + total + ", 1)) * 100"
			},
		},
		{
			key:               "messageAppendLatencyP95",
			stage:             accessmanager.RealtimeMonitorStageAppendCommit,
			tone:              accessmanager.RealtimeMonitorToneWarning,
			unit:              "ms",
			unavailableReason: "no_message_append_latency_samples",
			noDataMessage:     "no message append latency samples in selected window",
			query: func(rateWindow string) string {
				return "histogram_quantile(0.95, sum(rate(wukongim_message_append_duration_seconds_bucket{result=\"ok\"}[" + rateWindow + "])) by (le)) * 1000"
			},
		},
		{
			key:               "commitLatencyP99",
			stage:             accessmanager.RealtimeMonitorStageAppendCommit,
			tone:              accessmanager.RealtimeMonitorToneNormal,
			unit:              "ms",
			unavailableReason: "no_commit_latency_samples",
			noDataMessage:     "no commit latency samples in selected window",
			query: func(rateWindow string) string {
				return "histogram_quantile(0.99, sum(rate(wukongim_message_append_duration_seconds_bucket{result=\"ok\"}[" + rateWindow + "])) by (le)) * 1000"
			},
		},
		{
			key:   "pendingCommitBacklog",
			stage: accessmanager.RealtimeMonitorStageAppendCommit,
			tone:  accessmanager.RealtimeMonitorToneWarning,
			unit:  "",
			query: func(string) string {
				v2Backlog := "sum(wukongim_channelappend_writer_state_items{kind=~\"pending_append|append_inflight\"})"
				legacyBacklog := "sum(wukongim_message_committed_dispatch_queue_depth)"
				return prometheusFirstAvailable(v2Backlog, legacyBacklog, "vector(0)")
			},
		},
		{
			key:   "messageDispatchEnqueueRate",
			stage: accessmanager.RealtimeMonitorStageAppendCommit,
			tone:  accessmanager.RealtimeMonitorToneNormal,
			unit:  "msg/s",
			query: func(rateWindow string) string {
				return prometheusZeroFallback("sum(rate(wukongim_message_committed_dispatch_enqueue_total{result=\"ok\"}[" + rateWindow + "]))")
			},
		},
		{
			key:   "messageDispatchOverflowRate",
			stage: accessmanager.RealtimeMonitorStageAppendCommit,
			tone:  accessmanager.RealtimeMonitorToneCritical,
			unit:  "events/s",
			query: func(rateWindow string) string {
				return prometheusZeroFallback("sum(rate(wukongim_message_committed_dispatch_overflow_total[" + rateWindow + "]))")
			},
		},
		{
			key:               "conversationDirectoryRate",
			stage:             accessmanager.RealtimeMonitorStageConversationSync,
			tone:              accessmanager.RealtimeMonitorToneNormal,
			unit:              "req/s",
			unavailableReason: "no_conversation_directory_samples",
			noDataMessage:     "no conversation directory samples in the selected window",
			query: func(rateWindow string) string {
				return "sum(rate(wukongim_conversation_directory_list_total[" + rateWindow + "]))"
			},
		},
		{
			key:               "conversationDirectoryLatencyP99",
			stage:             accessmanager.RealtimeMonitorStageConversationSync,
			tone:              accessmanager.RealtimeMonitorToneWarning,
			unit:              "ms",
			unavailableReason: "no_conversation_directory_latency_samples",
			noDataMessage:     "no conversation directory latency samples in the selected window",
			query: func(rateWindow string) string {
				return "histogram_quantile(0.99, sum(rate(wukongim_conversation_directory_list_duration_seconds_bucket[" + rateWindow + "])) by (le)) * 1000"
			},
		},
		{
			key:   "conversationDirectoryErrorRate",
			stage: accessmanager.RealtimeMonitorStageConversationSync,
			tone:  accessmanager.RealtimeMonitorToneCritical,
			unit:  "%",
			query: func(rateWindow string) string {
				errors := "sum(rate(wukongim_conversation_directory_list_total{result!=\"ok\"}[" + rateWindow + "]))"
				total := "sum(rate(wukongim_conversation_directory_list_total[" + rateWindow + "]))"
				return "(" + prometheusZeroWhenPresent(errors, total) + " / clamp_min(" + total + ", 1)) * 100"
			},
		},
		{
			key:   "conversationScannedCandidates",
			stage: accessmanager.RealtimeMonitorStageConversationSync,
			tone:  accessmanager.RealtimeMonitorToneNormal,
			unit:  "items",
			query: func(rateWindow string) string {
				return prometheusHistogramAverage("wukongim_conversation_directory_scanned_candidates", rateWindow)
			},
		},
		{
			key:   "conversationReturnedItems",
			stage: accessmanager.RealtimeMonitorStageConversationSync,
			tone:  accessmanager.RealtimeMonitorToneNormal,
			unit:  "items",
			query: func(rateWindow string) string {
				return prometheusHistogramAverage("wukongim_conversation_directory_returned_items", rateWindow)
			},
		},
		{
			key:   "conversationDeletes",
			stage: accessmanager.RealtimeMonitorStageConversationSync,
			tone:  accessmanager.RealtimeMonitorToneNormal,
			unit:  "items",
			query: func(rateWindow string) string {
				return prometheusHistogramAverage("wukongim_conversation_directory_deletes", rateWindow)
			},
		},
		{
			key:   "conversationUnresolved",
			stage: accessmanager.RealtimeMonitorStageConversationSync,
			tone:  accessmanager.RealtimeMonitorToneWarning,
			unit:  "items",
			query: func(rateWindow string) string {
				return prometheusHistogramAverage("wukongim_conversation_directory_unresolved", rateWindow)
			},
		},
		{
			key:               "conversationHydrationLatencyP99",
			stage:             accessmanager.RealtimeMonitorStageConversationSync,
			tone:              accessmanager.RealtimeMonitorToneWarning,
			unit:              "ms",
			unavailableReason: "no_conversation_hydration_samples",
			noDataMessage:     "no conversation hydration samples in the selected window",
			query: func(rateWindow string) string {
				return "histogram_quantile(0.99, sum(rate(wukongim_conversation_hydration_batch_duration_seconds_bucket[" + rateWindow + "])) by (le)) * 1000"
			},
		},
		{
			key:   "conversationHydrationRemoteBatches",
			stage: accessmanager.RealtimeMonitorStageConversationSync,
			tone:  accessmanager.RealtimeMonitorToneWarning,
			unit:  "batches",
			query: func(rateWindow string) string {
				return prometheusHistogramAverage("wukongim_conversation_hydration_remote_batch_calls", rateWindow)
			},
		},
		{
			key:   "conversationHydrationLocalReads",
			stage: accessmanager.RealtimeMonitorStageConversationSync,
			tone:  accessmanager.RealtimeMonitorToneWarning,
			unit:  "reads",
			query: func(rateWindow string) string {
				return prometheusHistogramAverage("wukongim_conversation_hydration_local_reads", rateWindow)
			},
		},
		{
			key:   "deliveryRate",
			stage: accessmanager.RealtimeMonitorStageOnlineDelivery,
			tone:  accessmanager.RealtimeMonitorToneNormal,
			unit:  "msg/s",
			query: func(rateWindow string) string {
				recipientWorkerRate := "sum(rate(wukongim_delivery_recipient_worker_process_recipients_sum{result=\"ok\"}[" + rateWindow + "]))"
				pushRPCRate := "sum(rate(wukongim_delivery_push_rpc_routes_total{result=\"ok\"}[" + rateWindow + "]))"
				return prometheusFirstAvailable(recipientWorkerRate, pushRPCRate, "vector(0)")
			},
		},
		{
			key:               "deliveryLatencyP99",
			stage:             accessmanager.RealtimeMonitorStageOnlineDelivery,
			tone:              accessmanager.RealtimeMonitorToneWarning,
			unit:              "ms",
			seriesLabelKeys:   []string{"stage"},
			maxSeries:         8,
			summary:           monitorSummaryLatestMax,
			unavailableReason: "no_delivery_latency_samples",
			noDataMessage:     "no delivery latency samples in selected window",
			query: func(rateWindow string) string {
				return prometheusAnySeries(
					`label_replace(histogram_quantile(0.99, sum by (le) (rate(wukongim_delivery_resolve_duration_seconds_bucket{result="ok"}[`+rateWindow+`]))) * 1000, "stage", "route_resolution", "__name__", ".*")`,
					`label_replace(histogram_quantile(0.99, sum by (le) (rate(wukongim_delivery_recipient_authority_resolve_duration_seconds_bucket{result="ok"}[`+rateWindow+`]))) * 1000, "stage", "recipient_authority", "__name__", ".*")`,
					`label_replace(histogram_quantile(0.99, sum by (le) (rate(wukongim_delivery_recipient_worker_process_duration_seconds_bucket{result="ok"}[`+rateWindow+`]))) * 1000, "stage", "recipient_worker", "__name__", ".*")`,
					`label_replace(histogram_quantile(0.99, sum by (le) (rate(wukongim_delivery_push_rpc_duration_seconds_bucket{result="ok"}[`+rateWindow+`]))) * 1000, "stage", "push_rpc", "__name__", ".*")`,
					`label_replace(histogram_quantile(0.99, sum by (le) (rate(wukongim_delivery_ack_batch_duration_seconds_bucket{outcome="ok"}[`+rateWindow+`]))) * 1000, "stage", "ack_batch", "__name__", ".*")`,
				)
			},
		},
		{
			key:   "fanOutRatio",
			stage: accessmanager.RealtimeMonitorStageOnlineDelivery,
			tone:  accessmanager.RealtimeMonitorToneNormal,
			unit:  "x",
			query: func(rateWindow string) string {
				delivered := prometheusFirstAvailable(
					"sum(rate(wukongim_delivery_recipient_worker_process_recipients_sum{result=\"ok\"}["+rateWindow+"]))",
					"sum(rate(wukongim_delivery_resolve_routes_total{result=\"ok\"}["+rateWindow+"]))",
					"vector(0)",
				)
				sent := prometheusZeroFallback("sum(rate(wukongim_gateway_messages_received_total[" + rateWindow + "]))")
				return delivered + " / clamp_min(" + sent + ", 1)"
			},
		},
		{
			key:   "deliveryEnqueueRate",
			stage: accessmanager.RealtimeMonitorStageOnlineDelivery,
			tone:  accessmanager.RealtimeMonitorToneNormal,
			unit:  "msg/s",
			query: func(rateWindow string) string {
				return prometheusZeroFallback("sum(rate(wukongim_delivery_event_queue_total{result=\"ok\"}[" + rateWindow + "]))")
			},
		},
		{
			key:   "deliveryQueueUsage",
			stage: accessmanager.RealtimeMonitorStageOnlineDelivery,
			tone:  accessmanager.RealtimeMonitorToneWarning,
			unit:  "%",
			query: func(string) string {
				depth := "sum(wukongim_delivery_recipient_worker_queue_depth)"
				capacity := "sum(wukongim_delivery_recipient_worker_queue_capacity)"
				return prometheusZeroFallback("(" + depth + " / clamp_min(" + capacity + ", 1)) * 100")
			},
		},
		{
			key:   "deliveryRetryRate",
			stage: accessmanager.RealtimeMonitorStageOfflineRetry,
			tone:  accessmanager.RealtimeMonitorToneWarning,
			unit:  "events/s",
			query: func(rateWindow string) string {
				return prometheusZeroFallback("sum(rate(wukongim_delivery_retry_total{event=\"enqueue\"}[" + rateWindow + "]))")
			},
		},
		{
			key:   "deliveryAdmissionErrorRate",
			stage: accessmanager.RealtimeMonitorStageOnlineDelivery,
			tone:  accessmanager.RealtimeMonitorToneCritical,
			unit:  "%",
			query: func(rateWindow string) string {
				errors := prometheusZeroWhenPresent(
					"sum(rate(wukongim_delivery_recipient_worker_admission_total{result!~\"ok|accepted\"}["+rateWindow+"]))",
					"sum(rate(wukongim_delivery_recipient_worker_admission_total["+rateWindow+"]))",
				)
				total := prometheusZeroFallback("sum(rate(wukongim_delivery_recipient_worker_admission_total[" + rateWindow + "]))")
				return "(" + errors + " / clamp_min(" + total + ", 1)) * 100"
			},
		},
		{
			key:   "deliveryRouteExpireRate",
			stage: accessmanager.RealtimeMonitorStageErrorClosure,
			tone:  accessmanager.RealtimeMonitorToneCritical,
			unit:  "events/s",
			query: func(rateWindow string) string {
				return prometheusZeroFallback("sum(rate(wukongim_delivery_route_expired_total[" + rateWindow + "]))")
			},
		},
		{
			key:   "retryQueueDepth",
			stage: accessmanager.RealtimeMonitorStageOfflineRetry,
			tone:  accessmanager.RealtimeMonitorToneWarning,
			unit:  "",
			query: func(string) string {
				return prometheusZeroFallback("sum(wukongim_delivery_retry_queue_depth)")
			},
		},
		{
			key:   "pathErrorRate",
			stage: accessmanager.RealtimeMonitorStageErrorClosure,
			tone:  accessmanager.RealtimeMonitorToneCritical,
			unit:  "%",
			query: func(rateWindow string) string {
				gatewayErrors := prometheusZeroFallback("sum(rate(wukongim_gateway_sendacks_total{reason!=\"success\"}[" + rateWindow + "]))")
				pushRPCErrors := prometheusZeroFallback("sum(rate(wukongim_delivery_push_rpc_total{result!=\"ok\"}[" + rateWindow + "]))")
				recipientWorkerErrors := prometheusZeroFallback("sum(rate(wukongim_delivery_recipient_worker_process_total{result!=\"ok\"}[" + rateWindow + "]))")
				gatewayTotal := prometheusZeroFallback("sum(rate(wukongim_gateway_sendacks_total[" + rateWindow + "]))")
				pushRPCTotal := prometheusZeroFallback("sum(rate(wukongim_delivery_push_rpc_total[" + rateWindow + "]))")
				recipientWorkerTotal := prometheusZeroFallback("sum(rate(wukongim_delivery_recipient_worker_process_total[" + rateWindow + "]))")
				errors := "(" + gatewayErrors + " + " + pushRPCErrors + " + " + recipientWorkerErrors + ")"
				total := "(" + gatewayTotal + " + " + pushRPCTotal + " + " + recipientWorkerTotal + ")"
				return "(" + errors + " / clamp_min(" + total + ", 1)) * 100"
			},
		},
		{
			key:   "activeConnections",
			stage: accessmanager.RealtimeMonitorStageSendEntry,
			tone:  accessmanager.RealtimeMonitorToneNormal,
			unit:  "",
			query: func(string) string {
				return prometheusZeroFallback("sum(wukongim_gateway_connections_active)")
			},
		},
		{
			key:      "sendQueueUsage",
			category: accessmanager.RealtimeMonitorCategoryGateway,
			stage:    accessmanager.RealtimeMonitorStageSendEntry,
			tone:     accessmanager.RealtimeMonitorToneWarning,
			unit:     "%",
			query: func(string) string {
				return prometheusZeroFallback("(sum(wukongim_gateway_async_send_queue_depth) / clamp_min(sum(wukongim_gateway_async_send_queue_capacity), 1)) * 100")
			},
		},
		{
			key:      "connectionOpenRate",
			category: accessmanager.RealtimeMonitorCategoryGateway,
			stage:    accessmanager.RealtimeMonitorStageSendEntry,
			tone:     accessmanager.RealtimeMonitorToneNormal,
			unit:     "conn/s",
			query: func(rateWindow string) string {
				return prometheusZeroFallback("sum(rate(wukongim_gateway_connections_total{event=\"open\"}[" + rateWindow + "]))")
			},
		},
		{
			key:      "connectionCloseRate",
			category: accessmanager.RealtimeMonitorCategoryGateway,
			stage:    accessmanager.RealtimeMonitorStageSendEntry,
			tone:     accessmanager.RealtimeMonitorToneWarning,
			unit:     "conn/s",
			query: func(rateWindow string) string {
				return prometheusZeroFallback("sum(rate(wukongim_gateway_connections_total{event=\"close\"}[" + rateWindow + "]))")
			},
		},
		{
			key:             "connectionCloseReasonRate",
			category:        accessmanager.RealtimeMonitorCategoryGateway,
			stage:           accessmanager.RealtimeMonitorStageIncidentClosure,
			tone:            accessmanager.RealtimeMonitorToneWarning,
			unit:            "conn/s",
			seriesLabelKeys: []string{"reason"},
			maxSeries:       8,
			summary:         monitorSummaryLatestSum,
			query: func(rateWindow string) string {
				return prometheusZeroFallback("sum by (reason) (rate(wukongim_gateway_connection_closes_total[" + rateWindow + "]))")
			},
		},
		{
			key:      "authSuccessRate",
			category: accessmanager.RealtimeMonitorCategoryGateway,
			stage:    accessmanager.RealtimeMonitorStageSendEntry,
			tone:     accessmanager.RealtimeMonitorToneNormal,
			unit:     "%",
			query: func(rateWindow string) string {
				success := prometheusZeroFallback("sum(rate(wukongim_gateway_auth_total{status=\"ok\"}[" + rateWindow + "]))")
				total := prometheusZeroFallback("sum(rate(wukongim_gateway_auth_total[" + rateWindow + "]))")
				return "(" + success + " / clamp_min(" + total + ", 1)) * 100"
			},
		},
		{
			key:               "authLatencyP99",
			category:          accessmanager.RealtimeMonitorCategoryGateway,
			stage:             accessmanager.RealtimeMonitorStageSendEntry,
			tone:              accessmanager.RealtimeMonitorToneWarning,
			unit:              "ms",
			unavailableReason: "no_auth_latency_samples",
			noDataMessage:     "no gateway auth latency samples in selected window",
			query: func(rateWindow string) string {
				return "histogram_quantile(0.99, sum(rate(wukongim_gateway_auth_duration_seconds_bucket[" + rateWindow + "])) by (le)) * 1000"
			},
		},
		{
			key:      "sendackErrorRate",
			category: accessmanager.RealtimeMonitorCategoryGateway,
			stage:    accessmanager.RealtimeMonitorStageIncidentClosure,
			tone:     accessmanager.RealtimeMonitorToneCritical,
			unit:     "%",
			query: func(rateWindow string) string {
				errors := prometheusZeroFallback("sum(rate(wukongim_gateway_sendacks_total{reason!=\"success\"}[" + rateWindow + "]))")
				total := prometheusZeroFallback("sum(rate(wukongim_gateway_sendacks_total[" + rateWindow + "]))")
				return "(" + errors + " / clamp_min(" + total + ", 1)) * 100"
			},
		},
		{
			key:      "gatewayInboundTraffic",
			category: accessmanager.RealtimeMonitorCategoryGateway,
			stage:    accessmanager.RealtimeMonitorStageSendEntry,
			tone:     accessmanager.RealtimeMonitorToneNormal,
			unit:     "B/s",
			query: func(rateWindow string) string {
				return prometheusZeroFallback("sum(rate(wukongim_gateway_messages_received_bytes_total[" + rateWindow + "]))")
			},
		},
		{
			key:      "gatewayOutboundTraffic",
			category: accessmanager.RealtimeMonitorCategoryGateway,
			stage:    accessmanager.RealtimeMonitorStageSendEntry,
			tone:     accessmanager.RealtimeMonitorToneNormal,
			unit:     "B/s",
			query: func(rateWindow string) string {
				return prometheusZeroFallback("sum(rate(wukongim_gateway_messages_delivered_bytes_total[" + rateWindow + "]))")
			},
		},
		{
			key:               "frameHandleLatencyP99",
			category:          accessmanager.RealtimeMonitorCategoryGateway,
			stage:             accessmanager.RealtimeMonitorStageSendEntry,
			tone:              accessmanager.RealtimeMonitorToneWarning,
			unit:              "ms",
			unavailableReason: "no_gateway_frame_latency_samples",
			noDataMessage:     "no gateway frame latency samples in selected window",
			seriesLabelKeys:   []string{"frame_type"},
			query: func(rateWindow string) string {
				return "histogram_quantile(0.99, sum by (le, frame_type) (rate(wukongim_gateway_frame_handle_duration_seconds_bucket[" + rateWindow + "]))) * 1000"
			},
		},
		{
			key:               "asyncBatchWaitP99",
			category:          accessmanager.RealtimeMonitorCategoryGateway,
			stage:             accessmanager.RealtimeMonitorStageSendEntry,
			tone:              accessmanager.RealtimeMonitorToneWarning,
			unit:              "ms",
			unavailableReason: "no_gateway_async_batch_wait_samples",
			noDataMessage:     "no gateway async batch wait samples in selected window",
			query: func(rateWindow string) string {
				return "histogram_quantile(0.99, sum(rate(wukongim_gateway_async_send_batch_wait_duration_seconds_bucket[" + rateWindow + "])) by (le)) * 1000"
			},
		},
		{
			key:               "asyncBatchRecordsP95",
			category:          accessmanager.RealtimeMonitorCategoryGateway,
			stage:             accessmanager.RealtimeMonitorStageSendEntry,
			tone:              accessmanager.RealtimeMonitorToneNormal,
			unit:              "records",
			unavailableReason: "no_gateway_async_batch_records_samples",
			noDataMessage:     "no gateway async batch records samples in selected window",
			query: func(rateWindow string) string {
				return "histogram_quantile(0.95, sum(rate(wukongim_gateway_async_send_batch_records_bucket[" + rateWindow + "])) by (le))"
			},
		},
		{
			key:               "asyncBatchBytesP95",
			category:          accessmanager.RealtimeMonitorCategoryGateway,
			stage:             accessmanager.RealtimeMonitorStageSendEntry,
			tone:              accessmanager.RealtimeMonitorToneNormal,
			unit:              "B",
			unavailableReason: "no_gateway_async_batch_bytes_samples",
			noDataMessage:     "no gateway async batch bytes samples in selected window",
			query: func(rateWindow string) string {
				return "histogram_quantile(0.95, sum(rate(wukongim_gateway_async_send_batch_bytes_bucket[" + rateWindow + "])) by (le))"
			},
		},
		{
			key:      "authQueueUsage",
			category: accessmanager.RealtimeMonitorCategoryGateway,
			stage:    accessmanager.RealtimeMonitorStageRuntimePressure,
			tone:     accessmanager.RealtimeMonitorToneWarning,
			unit:     "%",
			query: func(string) string {
				depth := `sum(wukongim_runtime_pool_queue_depth{component="gateway",pool="async_auth",queue="auth"})`
				capacity := `sum(wukongim_runtime_pool_queue_capacity{component="gateway",pool="async_auth",queue="auth"})`
				return prometheusZeroFallback("(" + depth + " / clamp_min(" + capacity + ", 1)) * 100")
			},
		},
		{
			key:      "transportQueueUsage",
			category: accessmanager.RealtimeMonitorCategoryGateway,
			stage:    accessmanager.RealtimeMonitorStageRuntimePressure,
			tone:     accessmanager.RealtimeMonitorToneWarning,
			unit:     "%",
			query: func(string) string {
				depth := `wukongim_runtime_pool_queue_depth{component="gateway",pool!~"async_send|async_auth"}`
				capacity := `wukongim_runtime_pool_queue_capacity{component="gateway",pool!~"async_send|async_auth"}`
				return prometheusZeroFallback("max((" + depth + " / (" + capacity + " > 0)) * 100)")
			},
		},
		{
			key:      "transportBytesUsage",
			category: accessmanager.RealtimeMonitorCategoryGateway,
			stage:    accessmanager.RealtimeMonitorStageRuntimePressure,
			tone:     accessmanager.RealtimeMonitorToneWarning,
			unit:     "%",
			query: func(string) string {
				bytes := `wukongim_runtime_pool_queue_bytes{component="gateway",pool!~"async_send|async_auth"}`
				capacity := `wukongim_runtime_pool_queue_bytes_capacity{component="gateway",pool!~"async_send|async_auth"}`
				return prometheusZeroFallback("max((" + bytes + " / (" + capacity + " > 0)) * 100)")
			},
		},
	}
	definitions = append(definitions, managerAdditionalMonitorMetricDefinitions()...)
	return withMonitorCategories(definitions)
}

func withMonitorCategories(defs []monitorMetricDefinition) []monitorMetricDefinition {
	for i := range defs {
		if defs[i].category != "" {
			continue
		}
		defs[i].category = realtimeMonitorCategoryForStage(defs[i].stage)
	}
	return defs
}

func realtimeMonitorCategoryForStage(stage string) string {
	switch stage {
	case accessmanager.RealtimeMonitorStageSendEntry:
		return accessmanager.RealtimeMonitorCategoryGateway
	case accessmanager.RealtimeMonitorStageConversationSync:
		return accessmanager.RealtimeMonitorCategoryConversation
	case accessmanager.RealtimeMonitorStageAppendCommit,
		accessmanager.RealtimeMonitorStageOnlineDelivery,
		accessmanager.RealtimeMonitorStageOfflineRetry,
		accessmanager.RealtimeMonitorStageErrorClosure:
		return accessmanager.RealtimeMonitorCategoryMessage
	default:
		return accessmanager.RealtimeMonitorCategoryMessage
	}
}

func prometheusZeroFallback(expr string) string {
	return "((" + expr + ") or vector(0))"
}

func prometheusHistogramAverage(name, rateWindow string) string {
	return "sum(rate(" + name + "_sum{result=\"ok\"}[" + rateWindow + "])) / clamp_min(sum(rate(" + name + "_count{result=\"ok\"}[" + rateWindow + "])), 1)"
}

func prometheusFirstAvailable(exprs ...string) string {
	if len(exprs) == 0 {
		return "vector(0)"
	}
	out := "(" + exprs[0] + ")"
	for _, expr := range exprs[1:] {
		out += " or (" + expr + ")"
	}
	return "(" + out + ")"
}

func managerMonitorRateWindow(window, step time.Duration) string {
	rateWindow := step * 3
	if rateWindow < 30*time.Second {
		rateWindow = 30 * time.Second
	}
	if rateWindow > window {
		rateWindow = window
	}
	return prometheusDuration(rateWindow)
}

func monitorUnavailableReason(configured, fallback string) string {
	if reason := strings.TrimSpace(configured); reason != "" {
		return reason
	}
	return fallback
}

func monitorNoDataMessage(configured string) string {
	if message := strings.TrimSpace(configured); message != "" {
		return message
	}
	return "prometheus returned no data"
}

func prometheusZeroWhenPresent(query, presence string) string {
	return prometheusZeroWhenPresentBy(query, presence)
}

func prometheusZeroWhenPresentBy(query, presence string, matchLabels ...string) string {
	matcher := "on()"
	if len(matchLabels) > 0 {
		matcher = "on(" + strings.Join(matchLabels, ", ") + ")"
	}
	return "((" + query + ") or " + matcher + " ((" + presence + ") * 0))"
}

func prometheusAnySeries(queries ...string) string {
	clean := make([]string, 0, len(queries))
	for _, query := range queries {
		if query = strings.TrimSpace(query); query != "" {
			clean = append(clean, query)
		}
	}
	if len(clean) == 0 {
		return ""
	}
	return "(" + strings.Join(clean, ") or (") + ")"
}

func parsePrometheusMatrix(results []prometheusMatrixElement) ([]accessmanager.RealtimeMonitorPoint, error) {
	byTimestamp := make(map[int64]float64)
	for _, result := range results {
		points, err := parsePrometheusMatrixValues(result.Values)
		if err != nil {
			return nil, err
		}
		for _, point := range points {
			byTimestamp[point.Timestamp] += point.Value
		}
	}
	timestamps := make([]int64, 0, len(byTimestamp))
	for timestamp := range byTimestamp {
		timestamps = append(timestamps, timestamp)
	}
	sort.Slice(timestamps, func(i, j int) bool { return timestamps[i] < timestamps[j] })
	points := make([]accessmanager.RealtimeMonitorPoint, 0, len(timestamps))
	for _, timestamp := range timestamps {
		points = append(points, accessmanager.RealtimeMonitorPoint{
			Timestamp: timestamp,
			Value:     byTimestamp[timestamp],
		})
	}
	return points, nil
}

func parsePrometheusMatrixWithLabels(results []prometheusMatrixElement, labelKeys []string) ([]accessmanager.RealtimeMonitorPoint, error) {
	type pointKey struct {
		timestamp int64
		seriesKey string
	}
	byKey := make(map[pointKey]accessmanager.RealtimeMonitorPoint)
	for _, result := range results {
		label, seriesKey := prometheusMonitorSeriesIdentity(result.Metric, labelKeys)
		points, err := parsePrometheusMatrixValues(result.Values)
		if err != nil {
			return nil, err
		}
		for _, point := range points {
			key := pointKey{timestamp: point.Timestamp, seriesKey: seriesKey}
			current := byKey[key]
			current.Timestamp = point.Timestamp
			current.Label = label
			current.SeriesKey = seriesKey
			current.Value += point.Value
			byKey[key] = current
		}
	}
	points := make([]accessmanager.RealtimeMonitorPoint, 0, len(byKey))
	for _, point := range byKey {
		points = append(points, point)
	}
	sort.Slice(points, func(i, j int) bool {
		if points[i].Timestamp != points[j].Timestamp {
			return points[i].Timestamp < points[j].Timestamp
		}
		if points[i].SeriesKey != points[j].SeriesKey {
			return points[i].SeriesKey < points[j].SeriesKey
		}
		return points[i].Label < points[j].Label
	})
	return points, nil
}

func prometheusMonitorSeriesIdentity(metric map[string]string, labelKeys []string) (string, string) {
	if len(metric) == 0 || len(labelKeys) == 0 {
		return "", ""
	}
	labels := make([]string, 0, len(labelKeys))
	keys := make([]string, 0, len(labelKeys))
	for _, key := range labelKeys {
		value := strings.TrimSpace(metric[key])
		if value == "" {
			continue
		}
		labels = append(labels, value)
		keys = append(keys, key+"="+value)
	}
	if len(labels) == 0 {
		return "", ""
	}
	return strings.Join(labels, " / "), strings.Join(keys, ",")
}

func parsePrometheusMatrixValues(values [][]json.RawMessage) ([]accessmanager.RealtimeMonitorPoint, error) {
	points := make([]accessmanager.RealtimeMonitorPoint, 0, len(values))
	for _, raw := range values {
		if len(raw) != 2 {
			return nil, fmt.Errorf("prometheus matrix value must contain timestamp and value")
		}
		timestamp, err := parsePrometheusTimestamp(raw[0])
		if err != nil {
			return nil, err
		}
		value, err := parsePrometheusSample(raw[1])
		if err != nil {
			return nil, err
		}
		if math.IsNaN(value) || math.IsInf(value, 0) {
			continue
		}
		points = append(points, accessmanager.RealtimeMonitorPoint{
			Timestamp: timestamp,
			Value:     value,
		})
	}
	return points, nil
}

func parsePrometheusTimestamp(raw json.RawMessage) (int64, error) {
	var seconds float64
	if err := json.Unmarshal(raw, &seconds); err != nil {
		return 0, fmt.Errorf("decode prometheus timestamp: %w", err)
	}
	return int64(seconds * 1000), nil
}

func parsePrometheusSample(raw json.RawMessage) (float64, error) {
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		value, parseErr := strconv.ParseFloat(text, 64)
		if parseErr != nil {
			return 0, fmt.Errorf("decode prometheus sample %q: %w", text, parseErr)
		}
		return value, nil
	}
	var value float64
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0, fmt.Errorf("decode prometheus sample: %w", err)
	}
	return value, nil
}

func monitorCardStats(series []accessmanager.RealtimeMonitorPoint, step time.Duration, unit string) []accessmanager.RealtimeMonitorStat {
	if len(series) == 0 {
		return nil
	}
	var sum float64
	peak := series[0].Value
	for _, point := range series {
		sum += point.Value
		if point.Value > peak {
			peak = point.Value
		}
	}
	stats := []accessmanager.RealtimeMonitorStat{
		{Key: "avg", Value: sum / float64(len(series)), Unit: unit},
		{Key: "peak", Value: peak, Unit: unit},
	}
	if integratedUnit, ok := monitorIntegratedUnit(unit); ok {
		stats = append(stats, accessmanager.RealtimeMonitorStat{Key: "total", Value: sum * step.Seconds(), Unit: integratedUnit})
	}
	return stats
}

// monitorIntegratedUnit returns the count unit produced by integrating a per-second rate.
func monitorIntegratedUnit(unit string) (string, bool) {
	if !strings.HasSuffix(unit, "/s") {
		return "", false
	}
	integrated := strings.TrimSuffix(unit, "/s")
	if integrated == "" {
		return "", false
	}
	return integrated, true
}

func monitorSeriesSummaryValue(series []accessmanager.RealtimeMonitorPoint, summary monitorSeriesSummary) float64 {
	if summary != monitorSummaryLatestSum {
		return clusterMonitorLatestValue(series)
	}
	if len(series) == 0 {
		return 0
	}
	latest := series[0].Timestamp
	for _, point := range series[1:] {
		if point.Timestamp > latest {
			latest = point.Timestamp
		}
	}
	var value float64
	for _, point := range series {
		if point.Timestamp == latest {
			value += point.Value
		}
	}
	return value
}

func limitMonitorSeries(series []accessmanager.RealtimeMonitorPoint, maxSeries int) []accessmanager.RealtimeMonitorPoint {
	if maxSeries <= 0 || len(series) == 0 {
		return series
	}
	type score struct {
		key       string
		latestAt  int64
		latestVal float64
	}
	byKey := make(map[string]score)
	for _, point := range series {
		key := point.SeriesKey
		if key == "" {
			key = point.Label
		}
		if key == "" {
			return series
		}
		current, ok := byKey[key]
		if !ok || point.Timestamp > current.latestAt || point.Timestamp == current.latestAt && point.Value > current.latestVal {
			byKey[key] = score{key: key, latestAt: point.Timestamp, latestVal: point.Value}
		}
	}
	if len(byKey) <= maxSeries {
		return series
	}
	ranked := make([]score, 0, len(byKey))
	for _, item := range byKey {
		ranked = append(ranked, item)
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].latestVal != ranked[j].latestVal {
			return ranked[i].latestVal > ranked[j].latestVal
		}
		return ranked[i].key < ranked[j].key
	})
	selected := make(map[string]struct{}, maxSeries)
	for _, item := range ranked[:maxSeries] {
		selected[item.key] = struct{}{}
	}
	out := make([]accessmanager.RealtimeMonitorPoint, 0, len(series))
	for _, point := range series {
		key := point.SeriesKey
		if key == "" {
			key = point.Label
		}
		if _, ok := selected[key]; ok {
			out = append(out, point)
		}
	}
	return out
}

func monitorSnapshotFromCards(cards []accessmanager.RealtimeMonitorCard) []accessmanager.RealtimeMonitorSnapshotEntry {
	byKey := make(map[string]accessmanager.RealtimeMonitorCard, len(cards))
	for _, card := range cards {
		if card.Available {
			byKey[card.Key] = card
		}
	}
	specs := []struct {
		key       string
		metricKey string
		unit      string
		tone      string
	}{
		{key: "send", metricKey: "sendRate", unit: "msg/s", tone: accessmanager.RealtimeMonitorToneNormal},
		{key: "delivery", metricKey: "deliveryRate", unit: "msg/s", tone: accessmanager.RealtimeMonitorToneNormal},
		{key: "entryP99", metricKey: "entryLatencyP99", unit: "ms", tone: accessmanager.RealtimeMonitorToneWarning},
		{key: "conversationDirectoryP99", metricKey: "conversationDirectoryLatencyP99", unit: "ms", tone: accessmanager.RealtimeMonitorToneWarning},
		{key: "conversationDirectoryErrors", metricKey: "conversationDirectoryErrorRate", unit: "%", tone: accessmanager.RealtimeMonitorToneCritical},
		{key: "conversationUnresolved", metricKey: "conversationUnresolved", unit: "items", tone: accessmanager.RealtimeMonitorToneWarning},
		{key: "conversationHydrationP99", metricKey: "conversationHydrationLatencyP99", unit: "ms", tone: accessmanager.RealtimeMonitorToneWarning},
		{key: "deliveryP99", metricKey: "deliveryLatencyP99", unit: "ms", tone: accessmanager.RealtimeMonitorToneWarning},
		{key: "errors", metricKey: "pathErrorRate", unit: "%", tone: accessmanager.RealtimeMonitorToneCritical},
		{key: "retryDepth", metricKey: "retryQueueDepth", tone: accessmanager.RealtimeMonitorToneWarning},
		{key: "online", metricKey: "activeConnections", tone: accessmanager.RealtimeMonitorToneNormal},
	}
	out := make([]accessmanager.RealtimeMonitorSnapshotEntry, 0, len(specs))
	for _, spec := range specs {
		card, ok := byKey[spec.metricKey]
		if !ok {
			continue
		}
		out = append(out, accessmanager.RealtimeMonitorSnapshotEntry{
			Key:       spec.key,
			MetricKey: spec.metricKey,
			Value:     card.Value,
			Unit:      spec.unit,
			Tone:      spec.tone,
		})
	}
	return out
}
