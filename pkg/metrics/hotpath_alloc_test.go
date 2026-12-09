package metrics

import (
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
)

func TestChannelRuntimeSetReactorMailboxDepthZeroAllocsAfterWarmup(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := newChannelRuntimeMetrics(reg, prometheus.Labels{"node_id": "1"})
	m.SetReactorMailboxDepth(0, "normal", 3)
	m.SetReactorMailboxDepth(0, "high", 1)

	allocs := testing.AllocsPerRun(100, func() {
		m.SetReactorMailboxDepth(0, "normal", 7)
		m.SetReactorMailboxDepth(0, "high", 2)
	})
	require.Zero(t, allocs, "SetReactorMailboxDepth must not allocate after series warmup")

	families, err := reg.Gather()
	require.NoError(t, err)
	var foundNormal, foundHigh bool
	for _, mf := range families {
		if mf.GetName() != "wukongim_channelv2_reactor_mailbox_depth" {
			continue
		}
		for _, metric := range mf.GetMetric() {
			var rid, prio string
			for _, lp := range metric.GetLabel() {
				switch lp.GetName() {
				case "reactor_id":
					rid = lp.GetValue()
				case "priority":
					prio = lp.GetValue()
				}
			}
			if rid == "0" && prio == "normal" {
				require.Equal(t, float64(7), metric.GetGauge().GetValue())
				foundNormal = true
			}
			if rid == "0" && prio == "high" {
				require.Equal(t, float64(2), metric.GetGauge().GetValue())
				foundHigh = true
			}
		}
	}
	require.True(t, foundNormal && foundHigh)
}

func TestChannelAppendSetWriterPressureZeroAllocsAfterWarmup(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := newChannelAppendMetrics(reg, prometheus.Labels{"node_id": "1"})
	m.SetWriterPressure(1, 10, 2, 8, 3, 4, 5, 6, 12, 7, false)
	m.SetRouterGroupPressure(2, 16)

	allocs := testing.AllocsPerRun(100, func() {
		m.SetWriterPressure(2, 10, 3, 8, 4, 5, 6, 7, 12, 8, true)
		m.SetRouterGroupPressure(3, 16)
	})
	require.Zero(t, allocs, "SetWriterPressure and SetRouterGroupPressure must not allocate after warmup")

	families, err := reg.Gather()
	require.NoError(t, err)
	byName := make(map[string]*dto.MetricFamily, len(families))
	for _, mf := range families {
		byName[mf.GetName()] = mf
	}
	require.Equal(t, float64(2), byName["wukongim_channelappend_writer_admission_depth"].GetMetric()[0].GetGauge().GetValue())
	require.Equal(t, float64(1), byName["wukongim_channelappend_post_commit_retry_contended"].GetMetric()[0].GetGauge().GetValue())
	require.Equal(t, float64(3), byName["wukongim_channelappend_router_group_inflight"].GetMetric()[0].GetGauge().GetValue())
}

func TestAntsPoolSlotAndSendPermissionMetricsZeroAllocsAfterWarmup(t *testing.T) {
	reg := prometheus.NewRegistry()
	labels := prometheus.Labels{"node_id": "1"}
	antsM := newAntsPoolMetrics(reg, labels)
	slotM := newSlotMetrics(reg, labels)
	msgM := newMessageMetrics(reg, labels)

	// Warm series once (preserving lazy series creation semantics).
	antsM.SetUsage("transport", "rpc", 1, 16, 0)
	slotM.SetApplyGap(1, 0)
	slotM.ObserveReadBarrier("ok", 1_000_000)
	msgM.ObserveSendPermissionCount("messages", 1)
	msgM.ObserveSendPermissionStage("barrier", "ok", 1_000_000)
	msgM.ObserveSendPermissionCohortOwned("calls", 1)

	allocs := testing.AllocsPerRun(100, func() {
		antsM.SetUsage("transport", "rpc", 4, 16, 1)
		slotM.SetApplyGap(1, 2)
		slotM.ObserveReadBarrier("ok", 500_000)
		msgM.ObserveSendPermissionCount("messages", 2)
		msgM.ObserveSendPermissionStage("barrier", "ok", 500_000)
		msgM.ObserveSendPermissionCohortOwned("calls", 1)
	})
	require.Zero(t, allocs, "warmed ants, slot, and send-permission hot-path metrics must not allocate")
}

func TestSendWritePathMetricsZeroAllocsAfterWarmup(t *testing.T) {
	reg := prometheus.NewRegistry()
	labels := prometheus.Labels{"node_id": "1"}
	ctrlM := newControllerMetrics(reg, labels)
	msgM := newMessageMetrics(reg, labels)
	storageM := newStorageMetrics(reg, labels)
	appendM := newChannelAppendMetrics(reg, labels)
	rtM := newChannelRuntimeMetrics(reg, labels)

	batchObs := StorageCommitBatchObservation{
		Requests:        2,
		Records:         4,
		Bytes:           512,
		CollectDuration: time.Millisecond,
		BuildDuration:   time.Millisecond,
		CommitDuration:  2 * time.Millisecond,
		PublishDuration: time.Millisecond,
		TotalDuration:   5 * time.Millisecond,
		Native: StorageNativeCommitObservation{
			Available:                   true,
			TotalDuration:               2 * time.Millisecond,
			SemaphoreWaitDuration:       time.Microsecond,
			WALQueueWaitDuration:        time.Microsecond,
			MemTableWriteStallDuration:  time.Microsecond,
			L0ReadAmpWriteStallDuration: time.Microsecond,
			WALRotationDuration:         time.Microsecond,
			CommitWaitDuration:          time.Millisecond,
		},
	}

	reqObs := StorageCommitRequestObservation{Records: 1, Bytes: 64, Duration: time.Millisecond}
	// Warm series once (preserving lazy Prometheus series materialization).
	ctrlM.SetApplyGap(1)
	msgM.ObserveAppend("batch", "ok", time.Millisecond)
	msgM.ObserveSendBatchStage("permission", "ok", 2, time.Millisecond)
	msgM.ObserveSendBatchStage("submitter", "ok", 2, time.Millisecond)
	storageM.ObserveCommitBatch("channel_log", "ok", batchObs)
	storageM.SetCommitQueueDepth("channel_log", 3)
	storageM.ObserveCommitRequest("channel_log", "sync", "ok", reqObs)
	appendM.ObserveRouter("batch", "ok", 2, time.Millisecond)
	appendM.ObserveLocalAdmission("admitted", 2)
	appendM.ObserveEffectPool("append", "submitted", 1, 8, false)
	appendM.ObserveEffectPool("append", "released", 0, 8, false)
	appendM.ObserveEffect("append", "ok", 2, time.Millisecond)
	rtM.SetWorkerQueueDepth("storage", 1)
	rtM.SetWorkerInflight("storage", 1)
	rtM.SetWorkerInflightPeak("storage", 2)
	rtM.ObserveAppendLatency("quorum", time.Millisecond)
	rtM.ObserveAppendStage("admit", "ok", time.Millisecond)
	rtM.ObserveAppendWaitStage("storage", "quorum", "ok", time.Millisecond)
	rtM.ObserveReplicationStage("apply", "ok", time.Millisecond)
	rtM.ObserveWorkerResult("storage_append", "ok", time.Millisecond)
	rtM.ObserveWorkerAdmission("storage", "storage_append", "enqueued")
	rtM.ObserveWorkerBatch("storage_append", "ok", 2)

	allocs := testing.AllocsPerRun(100, func() {
		ctrlM.SetApplyGap(0)
		msgM.ObserveAppend("batch", "ok", time.Millisecond)
		msgM.ObserveSendBatchStage("permission", "ok", 2, time.Millisecond)
		msgM.ObserveSendBatchStage("submitter", "ok", 2, time.Millisecond)
		storageM.ObserveCommitBatch("channel_log", "ok", batchObs)
		storageM.SetCommitQueueDepth("channel_log", 2)
		storageM.ObserveCommitRequest("channel_log", "sync", "ok", reqObs)
		appendM.ObserveRouter("batch", "ok", 2, time.Millisecond)
		appendM.ObserveLocalAdmission("admitted", 2)
		appendM.ObserveEffectPool("append", "submitted", 1, 8, false)
		appendM.ObserveEffectPool("append", "released", 0, 8, false)
		appendM.ObserveEffect("append", "ok", 2, time.Millisecond)
		rtM.SetWorkerQueueDepth("storage", 0)
		rtM.SetWorkerInflight("storage", 1)
		rtM.SetWorkerInflightPeak("storage", 2)
		rtM.ObserveAppendLatency("quorum", time.Millisecond)
		rtM.ObserveAppendStage("admit", "ok", time.Millisecond)
		rtM.ObserveAppendWaitStage("storage", "quorum", "ok", time.Millisecond)
		rtM.ObserveReplicationStage("apply", "ok", time.Millisecond)
		rtM.ObserveWorkerResult("storage_append", "ok", time.Millisecond)
		rtM.ObserveWorkerAdmission("storage", "storage_append", "enqueued")
		rtM.ObserveWorkerBatch("storage_append", "ok", 2)
	})
	require.Zero(t, allocs, "warmed SEND write-path metrics must not allocate")
}
