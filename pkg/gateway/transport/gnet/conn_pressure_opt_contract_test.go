package gnet

import (
	"sync/atomic"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/gateway/transport"
	gatewaytypes "github.com/WuKongIM/WuKongIM/pkg/gateway/types"
)

type pressureStubObserver struct {
	count atomic.Int64
	last  gatewaytypes.TransportPressureEvent
}

func (o *pressureStubObserver) OnTransportPressure(event gatewaytypes.TransportPressureEvent) {
	o.count.Add(1)
	o.last = event
}

func TestConnPressureSourceCachedZeroAlloc(t *testing.T) {
	obs := &pressureStubObserver{}
	rt := &listenerRuntime{opts: transport.ListenerOptions{Network: "tcp", Observer: obs}}
	raw := &allocTestGnetConn{}
	state := newConnState(123456, raw, rt)

	snap := transportPressureSnapshot{
		name:          "inbound_pending",
		queue:         "inbound",
		depth:         1,
		bytes:         64,
		bytesCapacity: 4096,
		result:        "ok",
		revision:      1,
	}
	// Warm up aggregator map entry once.
	state.observeTransportSnapshot(snap)
	if obs.count.Load() != 1 || obs.last.Depth != 1 {
		t.Fatalf("warmup pressure event = (%d, %+v)", obs.count.Load(), obs.last)
	}

	// Failure mode 1: steady-state observeTransportSnapshot must not format conn_<id> on every call.
	allocs := testing.AllocsPerRun(200, func() {
		snap.revision++
		state.observeTransportSnapshot(snap)
	})
	if allocs != 0 {
		t.Fatalf("observeTransportSnapshot allocs/op = %.1f, want 0 (connPressureSource still allocating)", allocs)
	}

	// Failure mode 2: closeTransportPressure must clear the exact conn_<id> aggregator entry.
	state.closeTransportPressure()
	pressure := rt.transportPressureAggregator()
	pressure.mu.Lock()
	remaining := len(pressure.bySource)
	pressure.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("bySource entries after close = %d, want 0", remaining)
	}

	// Failure mode 3: synthetic connState constructed without newConnState still caches and clears cleanly.
	synthetic := &connState{id: 42, runtime: rt}
	synthetic.observeTransportSnapshot(transportPressureSnapshot{
		name: "outbound_pending", queue: "outbound", depth: 2, bytes: 128, result: "ok", revision: 1,
	})
	pressure.mu.Lock()
	_, found := pressure.bySource[transportPressureSourceKey{source: "conn_42", name: "outbound_pending", queue: "outbound"}]
	pressure.mu.Unlock()
	if !found {
		t.Fatal("synthetic connState missing conn_42 pressure key")
	}
	synthetic.closeTransportPressure()
	pressure.mu.Lock()
	remaining = len(pressure.bySource)
	pressure.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("synthetic bySource entries after close = %d, want 0", remaining)
	}
}
