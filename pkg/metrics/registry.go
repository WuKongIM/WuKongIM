package metrics

import (
	"compress/gzip"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	dto "github.com/prometheus/client_model/go"
)

type Registry struct {
	registry *prometheus.Registry

	Gateway           *GatewayMetrics
	Channel           *ChannelMetrics
	ChannelAppend     *ChannelAppendMetrics
	ChannelRuntime    *ChannelRuntimeMetrics
	Slot              *SlotMetrics
	Controller        *ControllerMetrics
	Transport         *TransportMetrics
	Storage           *StorageMetrics
	Message           *MessageMetrics
	Conversation      *ConversationMetrics
	Delivery          *DeliveryMetrics
	Presence          *PresenceMetrics
	Plugin            *PluginMetrics
	BeforeSendWebhook *BeforeSendWebhookMetrics
	Diagnostics       *DiagnosticsMetrics
	RuntimePressure   *RuntimePressureMetrics
	AntsPool          *AntsPoolMetrics
	NodeResource      *NodeResourceMetrics
	NodeLifecycle     *NodeLifecycleMetrics
	OpsMCP            *OpsMCPMetrics
	MQTT              *MQTTMetrics
	AgentGroup        *AgentGroupMetrics
}

func New(nodeID uint64, nodeName string) *Registry {
	registry := prometheus.NewRegistry()
	// Scheduler runtime metrics add go_sched_latencies_seconds, which separates
	// CPU starvation from storage queueing during soak diagnosis.
	registry.MustRegister(collectors.NewGoCollector(
		collectors.WithGoCollectorRuntimeMetrics(collectors.MetricsScheduler),
	))
	registry.MustRegister(collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))

	labels := prometheus.Labels{
		"node_id":   strconv.FormatUint(nodeID, 10),
		"node_name": nodeName,
	}

	return &Registry{
		registry:          registry,
		Gateway:           newGatewayMetrics(registry, labels),
		Channel:           newChannelMetrics(registry, labels),
		ChannelAppend:     newChannelAppendMetrics(registry, labels),
		ChannelRuntime:    newChannelRuntimeMetrics(registry, labels),
		Slot:              newSlotMetrics(registry, labels),
		Controller:        newControllerMetrics(registry, labels),
		Transport:         newTransportMetrics(registry, labels),
		Storage:           newStorageMetrics(registry, labels),
		Message:           newMessageMetrics(registry, labels),
		Conversation:      newConversationMetrics(registry, labels),
		Delivery:          newDeliveryMetrics(registry, labels),
		Presence:          newPresenceMetrics(registry, labels),
		Plugin:            newPluginMetrics(registry, labels),
		BeforeSendWebhook: newBeforeSendWebhookMetrics(registry, labels),
		Diagnostics:       newDiagnosticsMetrics(registry, labels),
		RuntimePressure:   newRuntimePressureMetrics(registry, labels),
		AntsPool:          newAntsPoolMetrics(registry, labels),
		NodeResource:      newNodeResourceMetrics(registry, labels),
		NodeLifecycle:     newNodeLifecycleMetrics(registry, labels),
		OpsMCP:            newOpsMCPMetrics(registry, labels),
		MQTT:              newMQTTMetrics(registry, labels),
		AgentGroup:        newAgentGroupMetrics(registry, labels),
	}
}

// NewWithLogicalSlots materializes metadata-create zero counters for every
// configured logical Slot Raft Group. Callers must pass validated topology;
// the 256-group bound matches the repository's physical hash-slot fence.
func NewWithLogicalSlots(nodeID uint64, nodeName string, logicalSlotCount uint32) *Registry {
	registry := New(nodeID, nodeName)
	registry.ChannelRuntime.materializeMetaCreateSlots(logicalSlotCount)
	return registry
}

func (r *Registry) Gather() ([]*dto.MetricFamily, error) {
	if r == nil || r.registry == nil {
		return nil, nil
	}
	families, err := r.registry.Gather()
	return appendChannelRuntimePromotedFamilies(families), err
}

func (r *Registry) PrometheusRegistry() *prometheus.Registry {
	if r == nil {
		return nil
	}
	return r.registry
}

func (r *Registry) Handler() http.Handler {
	if r == nil || r.registry == nil {
		return promhttp.Handler()
	}
	base := promhttp.HandlerFor(channelRuntimeAliasGatherer{base: r.registry}, promhttp.HandlerOpts{
		DisableCompression: true,
	})
	return pooledGzipMetricsHandler{next: base}
}

const maxPooledMetricsGzipWriters = 4

// metricsGzipWriterPool retains a bounded set of *gzip.Writer instances across
// GC cycles so periodic /metrics scrapes do not allocate a fresh ~800 KiB
// flate.compressor on every scrape after GC evicts promhttp's sync.Pool.
var metricsGzipWriterPool struct {
	mu   sync.Mutex
	free []*gzip.Writer
}

func acquireMetricsGzipWriter(dst io.Writer) *gzip.Writer {
	metricsGzipWriterPool.mu.Lock()
	if n := len(metricsGzipWriterPool.free); n > 0 {
		gw := metricsGzipWriterPool.free[n-1]
		metricsGzipWriterPool.free[n-1] = nil
		metricsGzipWriterPool.free = metricsGzipWriterPool.free[:n-1]
		metricsGzipWriterPool.mu.Unlock()
		gw.Reset(dst)
		return gw
	}
	metricsGzipWriterPool.mu.Unlock()
	return gzip.NewWriter(dst)
}

func releaseMetricsGzipWriter(gw *gzip.Writer) {
	if gw == nil {
		return
	}
	gw.Reset(io.Discard)
	metricsGzipWriterPool.mu.Lock()
	if len(metricsGzipWriterPool.free) < maxPooledMetricsGzipWriters {
		metricsGzipWriterPool.free = append(metricsGzipWriterPool.free, gw)
	}
	metricsGzipWriterPool.mu.Unlock()
}

type pooledGzipMetricsHandler struct {
	next http.Handler
}

func (h pooledGzipMetricsHandler) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if !requestAcceptsGzip(req.Header.Values("Accept-Encoding")) {
		h.next.ServeHTTP(w, req)
		return
	}
	hdr := w.Header()
	hdr.Add("Vary", "Accept-Encoding")
	hdr.Set("Content-Encoding", "gzip")
	hdr.Del("Content-Length")
	gw := acquireMetricsGzipWriter(w)
	rw := &pooledGzipResponseWriter{ResponseWriter: w, gw: gw}
	defer func() {
		_ = gw.Close()
		releaseMetricsGzipWriter(gw)
	}()
	h.next.ServeHTTP(rw, req)
}

type pooledGzipResponseWriter struct {
	http.ResponseWriter
	gw *gzip.Writer
}

func (w *pooledGzipResponseWriter) Write(p []byte) (int, error) {
	return w.gw.Write(p)
}

// requestAcceptsGzip parses RFC 7231 Accept-Encoding values for gzip while
// rejecting explicit q=0 opt-outs.
func requestAcceptsGzip(values []string) bool {
	for _, raw := range values {
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			coding := part
			params := ""
			if idx := strings.IndexByte(part, ';'); idx >= 0 {
				coding = strings.TrimSpace(part[:idx])
				params = part[idx+1:]
			}
			if !strings.EqualFold(coding, "gzip") {
				continue
			}
			accepted := true
			for _, param := range strings.Split(params, ";") {
				param = strings.TrimSpace(param)
				if len(param) >= 2 && (param[0] == 'q' || param[0] == 'Q') && param[1] == '=' {
					if q, err := strconv.ParseFloat(strings.TrimSpace(param[2:]), 64); err == nil && q <= 0 {
						accepted = false
					}
				}
			}
			if accepted {
				return true
			}
		}
	}
	return false
}

func (r *Registry) ChannelExecutionMetrics() *ChannelMetrics {
	if r == nil {
		return nil
	}
	return r.Channel
}

type channelRuntimeAliasGatherer struct {
	base prometheus.Gatherer
}

// Gather exposes promoted Channel runtime metric names at scrape time while reusing the legacy collectors.
func (g channelRuntimeAliasGatherer) Gather() ([]*dto.MetricFamily, error) {
	if g.base == nil {
		return nil, nil
	}
	families, err := g.base.Gather()
	return appendChannelRuntimePromotedFamilies(families), err
}

// promotedChannelNameCache memoizes the fixed set of promoted channel metric
// alias name pointers so scrapes never allocate strings or string pointers.
var promotedChannelNameCache sync.Map

func cachedPromotedChannelMetricName(v2Name string) *string {
	if cached, ok := promotedChannelNameCache.Load(v2Name); ok {
		return cached.(*string)
	}
	promoted := "wukongim_channel_" + strings.TrimPrefix(v2Name, "wukongim_channelv2_")
	actual, _ := promotedChannelNameCache.LoadOrStore(v2Name, &promoted)
	return actual.(*string)
}

// appendChannelRuntimePromotedFamilies clones legacy Channel runtime families with promoted names.
func appendChannelRuntimePromotedFamilies(families []*dto.MetricFamily) []*dto.MetricFamily {
	if len(families) == 0 {
		return families
	}
	sortedInput := true
	v2Count := 0
	prevName := ""
	for i, family := range families {
		name := ""
		if family != nil {
			name = family.GetName()
		}
		if i > 0 && name < prevName {
			sortedInput = false
		}
		prevName = name
		if strings.HasPrefix(name, "wukongim_channelv2_") {
			v2Count++
		}
	}
	if v2Count == 0 {
		return families
	}
	if !sortedInput {
		// Fallback for arbitrary unsorted inputs (standard Registry.Gather is sorted).
		names := make(map[string]struct{}, len(families))
		for _, family := range families {
			if family != nil {
				names[family.GetName()] = struct{}{}
			}
		}
		aliasSlab := make([]dto.MetricFamily, 0, v2Count)
		out := make([]*dto.MetricFamily, 0, len(families)+v2Count)
		out = append(out, families...)
		for _, family := range families {
			if family == nil {
				continue
			}
			name := family.GetName()
			if !strings.HasPrefix(name, "wukongim_channelv2_") {
				continue
			}
			aliasNamePtr := cachedPromotedChannelMetricName(name)
			if _, exists := names[*aliasNamePtr]; exists {
				continue
			}
			idx := len(aliasSlab)
			aliasSlab = append(aliasSlab, dto.MetricFamily{
				Name:   aliasNamePtr,
				Help:   family.Help,
				Type:   family.Type,
				Metric: family.Metric,
			})
			out = append(out, &aliasSlab[idx])
			names[*aliasNamePtr] = struct{}{}
		}
		sort.Slice(out, func(i, j int) bool {
			return out[i].GetName() < out[j].GetName()
		})
		return out
	}

	// Fast path for sorted Registry.Gather output: binary search skips existing
	// promoted names without allocating a map, pack aliases into one contiguous
	// slab (preserving sorted order since wukongim_channelv2_* order matches
	// wukongim_channel_* order), and linear-merge into the output slice.
	aliasSlab := make([]dto.MetricFamily, 0, v2Count)
	lastAlias := ""
	for _, family := range families {
		if family == nil {
			continue
		}
		name := family.GetName()
		if !strings.HasPrefix(name, "wukongim_channelv2_") {
			continue
		}
		aliasNamePtr := cachedPromotedChannelMetricName(name)
		promoted := *aliasNamePtr
		if promoted == lastAlias {
			continue
		}
		pos := sort.Search(len(families), func(i int) bool {
			if families[i] == nil {
				return false
			}
			return families[i].GetName() >= promoted
		})
		if pos < len(families) && families[pos] != nil && families[pos].GetName() == promoted {
			continue
		}
		aliasSlab = append(aliasSlab, dto.MetricFamily{
			Name:   aliasNamePtr,
			Help:   family.Help,
			Type:   family.Type,
			Metric: family.Metric,
		})
		lastAlias = promoted
	}
	if len(aliasSlab) == 0 {
		return families
	}
	out := make([]*dto.MetricFamily, 0, len(families)+len(aliasSlab))
	i, j := 0, 0
	for i < len(families) && j < len(aliasSlab) {
		if families[i] == nil || families[i].GetName() <= aliasSlab[j].GetName() {
			out = append(out, families[i])
			i++
		} else {
			out = append(out, &aliasSlab[j])
			j++
		}
	}
	for ; i < len(families); i++ {
		out = append(out, families[i])
	}
	for ; j < len(aliasSlab); j++ {
		out = append(out, &aliasSlab[j])
	}
	return out
}
