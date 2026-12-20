package multiraft

import (
	"testing"
)

// TestStoragePipelineQueueReuseOptContract verifies that storagePipeline
// recycles per-slot Ready queue slices via a bounded free-list and compacts
// partially drained tails in-place so steady-state enqueue/drain cycles incur
// zero slice allocations while preserving strict FIFO ordering and clean Close.
func TestStoragePipelineQueueReuseOptContract(t *testing.T) {
	budget, err := newStorageBudget(4, 2)
	if err != nil {
		t.Fatalf("newStorageBudget: %v", err)
	}
	p := &storagePipeline{
		queues: make(map[*slot][]*storageWork),
		ready:  make(chan *slot, 4),
		stop:   make(chan struct{}),
		budget: budget,
	}
	g := &slot{id: 1}
	w1 := &storageWork{slot: g}
	w2 := &storageWork{slot: g}
	w3 := &storageWork{slot: g}

	// Warm up one enqueue + full drain cycle so one slice enters queueFree.
	if err := p.enqueue(w1); err != nil {
		t.Fatalf("warm enqueue: %v", err)
	}
	<-p.ready
	p.mu.Lock()
	p.finishQueuePrefixLocked(g, 1)
	freeAfterWarm := len(p.queueFree)
	p.mu.Unlock()
	if freeAfterWarm != 1 {
		t.Fatalf("queueFree len after drain = %d, want 1", freeAfterWarm)
	}

	// Steady-state enqueue + full drain MUST allocate 0 times.
	allocs := testing.AllocsPerRun(200, func() {
		if err := p.enqueue(w1); err != nil {
			t.Fatalf("enqueue: %v", err)
		}
		<-p.ready
		p.mu.Lock()
		p.finishQueuePrefixLocked(g, 1)
		p.mu.Unlock()
	})
	if allocs != 0 {
		t.Fatalf("steady-state enqueue+drain allocs/op = %.1f, want 0", allocs)
	}

	// Partial drain MUST compact in-place preserving exact FIFO order and clearing tail pointers.
	for _, w := range []*storageWork{w1, w2, w3} {
		if err := p.enqueue(w); err != nil {
			t.Fatalf("enqueue partial: %v", err)
		}
	}
	<-p.ready
	p.mu.Lock()
	p.finishQueuePrefixLocked(g, 1)
	rem := p.queues[g]
	if len(rem) != 2 || rem[0] != w2 || rem[1] != w3 {
		p.mu.Unlock()
		t.Fatalf("remaining after partial drain = %v, want [w2 w3]", rem)
	}
	// Underlying backing slot after len(rem) must be cleared (nil) so GC can collect completed work.
	if cap(rem) >= 3 && rem[:3][2] != nil {
		p.mu.Unlock()
		t.Fatal("stale pointer retained past compacted tail")
	}
	p.finishQueuePrefixLocked(g, 2)
	p.mu.Unlock()
	<-p.ready

	// Close MUST clear queueFree without leaking references.
	p.close()
	p.mu.Lock()
	if len(p.queueFree) != 0 {
		p.mu.Unlock()
		t.Fatalf("queueFree after close = %d, want 0", len(p.queueFree))
	}
	p.mu.Unlock()
}
