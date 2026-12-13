package pluginhost

import (
	"sync"
	"testing"
)

func TestRegistryHasObservedMethodTracksUpsertReplaceRemoveAndConcurrency(t *testing.T) {
	reg := NewRegistry()

	for _, method := range []Method{MethodSend, MethodPersistAfter, MethodReceive, MethodConfigUpdate} {
		if reg.HasObservedMethod(method) {
			t.Fatalf("empty registry HasObservedMethod(%q) = true, want false", method)
		}
	}
	if reg.HasObservedMethod(Method("unknown")) {
		t.Fatal("unknown method should return false")
	}

	reg.Upsert(ObservedPlugin{
		No:      "p1",
		Methods: []Method{MethodPersistAfter, MethodSend},
		Status:  StatusRunning,
		Enabled: true,
	})
	if !reg.HasObservedMethod(MethodPersistAfter) || !reg.HasObservedMethod(MethodSend) {
		t.Fatal("expected PersistAfter and Send to be present after Upsert")
	}
	if reg.HasObservedMethod(MethodReceive) || reg.HasObservedMethod(MethodConfigUpdate) {
		t.Fatal("unexpected Receive or ConfigUpdate before any plugin advertises them")
	}

	// Second plugin shares PersistAfter and adds Receive.
	reg.Upsert(ObservedPlugin{
		No:      "p2",
		Methods: []Method{MethodPersistAfter, MethodReceive},
		Status:  StatusRunning,
		Enabled: true,
	})
	if !reg.HasObservedMethod(MethodReceive) {
		t.Fatal("expected Receive to be present after p2 Upsert")
	}

	// Removing p1 clears Send but preserves PersistAfter (still advertised by p2).
	reg.Remove("p1")
	if reg.HasObservedMethod(MethodSend) {
		t.Fatal("expected Send to clear after removing p1")
	}
	if !reg.HasObservedMethod(MethodPersistAfter) || !reg.HasObservedMethod(MethodReceive) {
		t.Fatal("expected PersistAfter and Receive to remain via p2")
	}

	// Replacing p2 with empty methods clears remaining flags.
	reg.Upsert(ObservedPlugin{
		No:      "p2",
		Methods: nil,
		Status:  StatusRunning,
		Enabled: true,
	})
	if reg.HasObservedMethod(MethodPersistAfter) || reg.HasObservedMethod(MethodReceive) {
		t.Fatal("expected methods to clear when p2 no longer advertises them")
	}

	// Concurrent Upsert/Remove/HasObservedMethod must be race-free.
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				if id%2 == 0 {
					reg.Upsert(ObservedPlugin{No: "concurrent", Methods: []Method{MethodReceive}})
					reg.Remove("concurrent")
				} else {
					_ = reg.HasObservedMethod(MethodReceive)
					_ = reg.HasObservedMethod(MethodPersistAfter)
				}
			}
		}(g)
	}
	wg.Wait()
}

func BenchmarkRegistryHasObservedMethod(b *testing.B) {
	reg := NewRegistry()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if reg.HasObservedMethod(MethodPersistAfter) {
			b.Fatal("unexpected observed method")
		}
	}
}
