package metrics

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestHotPathMetricsSeriesCacheZeroAllocAndExactValues(t *testing.T) {
	reg := New(1, "node-1")

	// Warm up each hot-path label combination once so lazy series bind without pre-materializing unused series.
	reg.Delivery.ObservePushRPC("2", "ok", 2*time.Millisecond, 3)
	reg.Delivery.ObserveResolve("group", "ok", time.Millisecond, 1, 4)
	reg.Delivery.ObserveRecipientWorkerAdmission("accepted", time.Millisecond)
	reg.Delivery.ObserveRecipientWorkerProcess("ok", 5, 2*time.Millisecond)
	reg.Gateway.MessageReceived("tcp", 128)
	reg.Gateway.MessageDelivered("tcp", 256)
	reg.Gateway.Sendack("success", "batch_result", "none")
	reg.Gateway.FrameHandled("SEND", time.Millisecond)
	reg.Gateway.TransportWrite("SENDACK", time.Millisecond, nil)
	reg.Gateway.TransportWrite("SENDACK", time.Millisecond, errors.New("write"))
	reg.Gateway.ObserveAsyncSendDispatchWait("wkproto", time.Millisecond)
	reg.Plugin.ObserveHookEnqueue("persist_after", "accepted", time.Millisecond)
	reg.Plugin.ObserveHookInvoke("persist_after", "ok", time.Millisecond)

	checkZeroAlloc := func(name string, fn func()) {
		t.Helper()
		allocs := testing.AllocsPerRun(200, fn)
		if allocs != 0 {
			t.Fatalf("%s allocs/op = %.1f, want 0", name, allocs)
		}
	}

	checkZeroAlloc("Delivery.ObservePushRPC", func() {
		reg.Delivery.ObservePushRPC("2", "ok", 2*time.Millisecond, 3)
	})
	checkZeroAlloc("Delivery.ObserveResolve", func() {
		reg.Delivery.ObserveResolve("group", "ok", time.Millisecond, 1, 4)
	})
	checkZeroAlloc("Delivery.ObserveRecipientWorkerAdmission", func() {
		reg.Delivery.ObserveRecipientWorkerAdmission("accepted", time.Millisecond)
	})
	checkZeroAlloc("Delivery.ObserveRecipientWorkerProcess", func() {
		reg.Delivery.ObserveRecipientWorkerProcess("ok", 5, 2*time.Millisecond)
	})
	checkZeroAlloc("Gateway.MessageReceived", func() {
		reg.Gateway.MessageReceived("tcp", 128)
	})
	checkZeroAlloc("Gateway.MessageDelivered", func() {
		reg.Gateway.MessageDelivered("tcp", 256)
	})
	checkZeroAlloc("Gateway.Sendack", func() {
		reg.Gateway.Sendack("success", "batch_result", "none")
	})
	checkZeroAlloc("Gateway.FrameHandled", func() {
		reg.Gateway.FrameHandled("SEND", time.Millisecond)
	})
	checkZeroAlloc("Gateway.TransportWrite", func() {
		reg.Gateway.TransportWrite("SENDACK", time.Millisecond, nil)
	})
	checkZeroAlloc("Gateway.ObserveAsyncSendDispatchWait", func() {
		reg.Gateway.ObserveAsyncSendDispatchWait("wkproto", time.Millisecond)
	})
	checkZeroAlloc("Plugin.ObserveHookEnqueue", func() {
		reg.Plugin.ObserveHookEnqueue("persist_after", "accepted", time.Millisecond)
	})
	checkZeroAlloc("Plugin.ObserveHookInvoke", func() {
		reg.Plugin.ObserveHookInvoke("persist_after", "ok", time.Millisecond)
	})

	// Verify exact counter values after 1 warmup + 201 AllocsPerRun (1 warmup + 200 runs) = 202 observations.
	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("Gather err = %v", err)
	}
	pushTotal := requireMetricFamily(t, families, "wukongim_delivery_push_rpc_total")
	if got := findMetricByLabels(t, pushTotal, map[string]string{
		"node_id": "1", "node_name": "node-1", "target_node": "2", "result": "ok",
	}).GetCounter().GetValue(); got != 202 {
		t.Fatalf("push_rpc_total = %.0f, want 202", got)
	}
	recvTotal := requireMetricFamily(t, families, "wukongim_gateway_messages_received_total")
	if got := findMetricByLabels(t, recvTotal, map[string]string{
		"node_id": "1", "node_name": "node-1", "protocol": "tcp",
	}).GetCounter().GetValue(); got != 202 {
		t.Fatalf("messages_received_total = %.0f, want 202", got)
	}
	sendackTotal := requireMetricFamily(t, families, "wukongim_gateway_sendacks_total")
	if got := findMetricByLabels(t, sendackTotal, map[string]string{
		"node_id": "1", "node_name": "node-1", "reason": "success", "source": "batch_result", "class": "none",
	}).GetCounter().GetValue(); got != 202 {
		t.Fatalf("sendacks_total = %.0f, want 202", got)
	}
	pluginTotal := requireMetricFamily(t, families, "wukongim_plugin_hook_invoke_total")
	if got := findMetricByLabels(t, pluginTotal, map[string]string{
		"node_id": "1", "node_name": "node-1", "method": "persist_after", "result": "ok",
	}).GetCounter().GetValue(); got != 202 {
		t.Fatalf("plugin_hook_invoke_total = %.0f, want 202", got)
	}
}

func TestHotPathMetricsCacheDoesNotPreMaterializeAndRespectsBoundAndConcurrency(t *testing.T) {
	reg := New(1, "node-1")

	// Fresh registry must not pre-materialize push_rpc or sendacks series.
	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("Gather err = %v", err)
	}
	for _, mf := range families {
		switch mf.GetName() {
		case "wukongim_delivery_push_rpc_total", "wukongim_gateway_sendacks_total", "wukongim_plugin_hook_enqueue_total":
			if len(mf.GetMetric()) != 0 {
				t.Fatalf("metric %s unexpectedly pre-materialized %d series", mf.GetName(), len(mf.GetMetric()))
			}
		}
	}

	// Concurrent updates across distinct and shared labels must be race-free and bounded.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				node := fmt.Sprintf("node-%d", (id*200+i)%1100)
				reg.Delivery.ObservePushRPC(node, "ok", time.Millisecond, 1)
				reg.Gateway.MessageDelivered("tcp", 64)
				reg.Plugin.ObserveHookInvoke("receive", "ok", time.Millisecond)
			}
		}(g)
	}
	wg.Wait()

	// Verify cache cap stayed bounded even when >1024 dynamic keys were passed.
	if n := reg.Delivery.pushRPCSeries.len(); n > defaultSeriesCacheMaxEntries {
		t.Fatalf("pushRPCSeries.len() = %d, exceeds bound %d", n, defaultSeriesCacheMaxEntries)
	}
}

func BenchmarkHotPathMetrics(b *testing.B) {
	reg := New(1, "node-1")
	reg.Delivery.ObservePushRPC("2", "ok", time.Millisecond, 3)
	reg.Gateway.MessageDelivered("tcp", 256)
	reg.Gateway.Sendack("success", "batch_result", "none")
	reg.Plugin.ObserveHookInvoke("persist_after", "ok", time.Millisecond)

	b.Run("DeliveryPushRPC", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			reg.Delivery.ObservePushRPC("2", "ok", time.Millisecond, 3)
		}
	})
	b.Run("GatewayMessageDelivered", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			reg.Gateway.MessageDelivered("tcp", 256)
		}
	})
	b.Run("GatewaySendack", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			reg.Gateway.Sendack("success", "batch_result", "none")
		}
	})
	b.Run("PluginHookInvoke", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			reg.Plugin.ObserveHookInvoke("persist_after", "ok", time.Millisecond)
		}
	})
}
