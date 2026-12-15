package metrics

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
)

type spyCollector struct {
	desc  *prometheus.Desc
	calls atomic.Int64
}

func (s *spyCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- s.desc
}

func (s *spyCollector) Collect(ch chan<- prometheus.Metric) {
	s.calls.Add(1)
	ch <- prometheus.MustNewConstMetric(s.desc, prometheus.GaugeValue, 1)
}

// TestDashboardAndAliasOptContract locks the direct-collector sampling and
// shallow promoted-family alias invariants:
//  1. DashboardCollector.sample() matches full-Gather values exactly across
//     multiple labels/errors/p99 buckets and empty registries.
//  2. DashboardCollector.sample() NEVER invokes unrelated Prometheus collectors
//     registered on the main registry (no full-registry Gather every second).
//  3. appendChannelRuntimePromotedFamilies preserves exact sorted family names,
//     help, type, and metrics without deep proto.Clone allocations.
func TestDashboardAndAliasOptContract(t *testing.T) {
	t.Run("dashboard_sample_matches_gather_without_full_registry_gather", func(t *testing.T) {
		reg := New(1, "node-1")
		spy := &spyCollector{
			desc: prometheus.NewDesc("wukongim_test_unrelated_collector_probe", "probe", nil, nil),
		}
		reg.PrometheusRegistry().MustRegister(spy)

		c := NewDashboardCollector(reg)

		// Empty registry sample must return all zeroes and never invoke spy.
		emptySample := c.sample()
		require.Equal(t, float64(0), emptySample.SendCount)
		require.Equal(t, float64(0), emptySample.DeliverCount)
		require.Equal(t, float64(0), emptySample.SendLatencyP99)
		require.Equal(t, float64(0), emptySample.DeliveryLatencyP99)
		require.Equal(t, int64(0), spy.calls.Load(), "DashboardCollector.sample must not call full registry Gather")

		// Populate multi-label traffic across all 7 sampled collectors.
		reg.Gateway.MessageReceived("tcp", 100)
		reg.Gateway.MessageReceived("ws", 200)
		reg.Gateway.MessageDelivered("tcp", 150)
		reg.Gateway.MessageDelivered("ws", 50)
		reg.Gateway.ConnectionOpened("tcp")
		reg.Gateway.ConnectionOpened("ws")
		reg.Channel.SetActiveChannels(17)
		reg.Message.SetCommittedDispatchQueueDepth("s0", 4)
		reg.Message.SetCommittedDispatchQueueDepth("s1", 9)

		for i := 0; i < 95; i++ {
			reg.Message.ObserveAppend("local", "ok", 5*time.Millisecond)
			reg.Delivery.ObservePushRPC("node-2", "ok", 10*time.Millisecond, 3)
		}
		for i := 0; i < 5; i++ {
			reg.Message.ObserveAppend("forward", "error", 200*time.Millisecond)
			reg.Delivery.ObservePushRPC("node-3", "error", 500*time.Millisecond, 0)
		}
		reg.Delivery.ObserveResolve("person", "ok", 2*time.Millisecond, 1, 10)
		reg.Delivery.ObserveResolve("group", "ok", 4*time.Millisecond, 2, 40)

		got := c.sample()
		require.Equal(t, int64(0), spy.calls.Load(), "DashboardCollector.sample must never trigger unrelated collectors")

		// Compare every single field against full registry Gather().
		families, err := reg.Gather()
		require.NoError(t, err)
		require.Equal(t, int64(1), spy.calls.Load(), "full reg.Gather must invoke spy")

		require.Equal(t, sumCounterFamily(families, "wukongim_gateway_messages_received_total"), got.SendCount)
		require.Equal(t, sumCounterFamily(families, "wukongim_gateway_messages_delivered_total"), got.DeliverCount)
		require.Equal(t, sumCounterFamily(families, "wukongim_message_append_total"), got.SendTotalCount)
		require.Equal(t, sumCounterFamilyWithLabel(families, "wukongim_message_append_total", "result", "error"), got.SendFailCount)
		require.Equal(t, sumCounterFamily(families, "wukongim_delivery_push_rpc_total"), got.DeliverTotalCount)
		require.Equal(t, sumCounterFamilyWithLabel(families, "wukongim_delivery_push_rpc_total", "result", "error"), got.DeliverFailCount)
		require.Equal(t, sumCounterFamily(families, "wukongim_delivery_resolve_routes_total"), got.ResolveRoutesCount)
		require.Equal(t, histogramP99(families, "wukongim_message_append_duration_seconds"), got.SendLatencyP99)
		require.Equal(t, histogramP99(families, "wukongim_delivery_push_rpc_duration_seconds"), got.DeliveryLatencyP99)
		require.Equal(t, int64(2), got.Connections)
		require.Equal(t, int64(17), got.ActiveChannels)
		require.Equal(t, int64(13), got.RetryQueueDepth)
	})

	t.Run("promoted_aliases_avoid_deep_proto_clone", func(t *testing.T) {
		reg := New(1, "node-1")
		reg.ChannelRuntime.ObserveMetaCache("hit")
		reg.ChannelRuntime.ObservePullHint("append", "err", "stale_meta")

		baseFamilies, err := reg.PrometheusRegistry().Gather()
		require.NoError(t, err)

		// Verify alias equivalence and shallow Metric sharing (no deep proto.Clone).
		out := appendChannelRuntimePromotedFamilies(baseFamilies)
		byName := make(map[string]*dto.MetricFamily, len(out))
		for i, f := range out {
			byName[f.GetName()] = f
			if i > 0 {
				require.LessOrEqual(t, out[i-1].GetName(), f.GetName(), "output families must stay sorted")
			}
		}
		legacy := byName["wukongim_channelv2_meta_cache_total"]
		promoted := byName["wukongim_channel_meta_cache_total"]
		require.NotNil(t, legacy)
		require.NotNil(t, promoted)
		require.Equal(t, legacy.GetHelp(), promoted.GetHelp())
		require.Equal(t, legacy.GetType(), promoted.GetType())
		require.Equal(t, len(legacy.GetMetric()), len(promoted.GetMetric()))
		// Shallow alias reuses the already-freshly-gathered Metric slice rather than proto.Clone.
		if len(legacy.Metric) > 0 {
			require.Same(t, legacy.Metric[0], promoted.Metric[0], "promoted alias should share freshly gathered read-only Metric DTOs")
		}
	})
}
