package core

import (
	"testing"
	"time"
)

func TestObserverDrainAggregatesEmptyAndMultiKeyContract(t *testing.T) {
	var delivered []Event
	d := &ObserverDrain{
		target: observerFunc(func(e Event) {
			delivered = append(delivered, e)
		}),
	}

	// Wave 1: two distinct duration keys both hit sequence 1 (sampled, Len == 1).
	d.aggregate(Event{Name: "service_task", ServiceID: 1, Result: "ok", Duration: 10 * time.Millisecond})
	d.aggregate(Event{Name: "service_task", ServiceID: 2, Result: "ok", Duration: 20 * time.Millisecond})
	d.drainAggregates()

	if len(delivered) != 2 {
		t.Fatalf("wave 1 delivered = %d, want 2", len(delivered))
	}
	var wave1S1, wave1S2 Event
	for _, e := range delivered {
		if e.Samples == nil || e.Samples.Len != 1 {
			t.Fatalf("wave 1 event %+v missing sample", e)
		}
		switch e.ServiceID {
		case 1:
			wave1S1 = e
		case 2:
			wave1S2 = e
		}
	}
	if wave1S1.Samples == wave1S2.Samples {
		t.Fatal("distinct keys in wave 1 share the same Samples pointer")
	}

	// Wave 2: sequence 2 (unsampled, Len == 0) must still have non-nil empty Samples.
	delivered = nil
	d.aggregate(Event{Name: "service_task", ServiceID: 1, Result: "ok", Duration: 99 * time.Millisecond})
	d.drainAggregates()
	if len(delivered) != 1 {
		t.Fatalf("wave 2 delivered = %d, want 1", len(delivered))
	}
	if delivered[0].Samples == nil || delivered[0].Samples.Len != 0 || delivered[0].Count != 1 {
		t.Fatalf("wave 2 empty sample event = %+v samples=%+v", delivered[0], delivered[0].Samples)
	}

	// Wave 3: 32 more events hit sequence 33 (sampled, Len == 1); must not mutate wave 1's Samples!
	delivered = nil
	for i := 0; i < 32; i++ {
		d.aggregate(Event{Name: "service_task", ServiceID: 1, Result: "ok", Duration: 77 * time.Millisecond})
	}
	d.drainAggregates()
	if len(delivered) != 1 || delivered[0].Samples == nil || delivered[0].Samples.Len != 1 || delivered[0].Samples.Values[0] != 77*time.Millisecond {
		t.Fatalf("wave 3 event = %+v", delivered)
	}
	if wave1S1.Samples.Values[0] != 10*time.Millisecond || wave1S2.Samples.Values[0] != 20*time.Millisecond {
		t.Fatalf("wave 1 retained samples mutated: s1=%v s2=%v", wave1S1.Samples, wave1S2.Samples)
	}
	if wave1S1.Samples == delivered[0].Samples {
		t.Fatal("wave 1 and wave 3 share Samples pointer")
	}
}

func BenchmarkObserverDrainAggregatesMixedEmptyAndSampled(b *testing.B) {
	d := &ObserverDrain{
		target: observerFunc(func(Event) {}),
	}
	events := []Event{
		{Name: "service_wait", ServiceID: 1, Result: "ok", Duration: time.Millisecond},
		{Name: "service_task", ServiceID: 1, Result: "ok", Duration: 2 * time.Millisecond},
		{Name: "service_wait", ServiceID: 2, Result: "ok", Duration: 3 * time.Millisecond},
		{Name: "service_task", ServiceID: 2, Result: "ok", Duration: 4 * time.Millisecond},
		{Name: "client_rpc", NodeID: 2, ServiceID: 91, Result: "ok", Duration: 5 * time.Millisecond},
		{Name: "scheduler_wait", NodeID: 2, Priority: PriorityRPC, Result: "ok", Duration: time.Microsecond},
	}
	// Warm shard map entries.
	for _, e := range events {
		d.aggregate(e)
	}
	d.drainAggregates()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, e := range events {
			d.aggregate(e)
		}
		d.drainAggregates()
	}
}
