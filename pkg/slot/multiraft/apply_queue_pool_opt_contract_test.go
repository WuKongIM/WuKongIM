package multiraft

import (
	"sync"
	"testing"
)

// TestApplyPipelineQueuePoolOptContract defines all failure modes for bounded
// applyPipeline.queueFree recycling of idle *applyQueue structs and task slices:
//  1. Idle->active enqueue cycles reuse *applyQueue and its []applyTask slice
//     from queueFree (same pointer reused, bounded by maxApplyQueueFree, and
//     0 allocs/op on steady idle->active cycles).
//  2. Closed queues (closeSlot sets q.closed=true) are NEVER recycled into
//     queueFree so waitQueueRetired(slotID, q) pointer identity remains exact.
//  3. Oversized q.tasks (> maxRetainedApplyTaskCap) are dropped before pooling.
//  4. applyPipeline.close() drains queueFree cleanly to nil under -race.
func TestApplyPipelineQueuePoolOptContract(t *testing.T) {
	p := &applyPipeline{
		queues: make(map[SlotID]*applyQueue),
	}
	p.cond = sync.NewCond(&p.mu)

	// 1. Acquire, push, pop, retire -> recycles queue and slice.
	p.mu.Lock()
	q1 := p.acquireQueueLocked(1)
	q1.pushTaskLocked(applyTask{})
	_, ok := q1.popTaskLocked()
	if !ok {
		p.mu.Unlock()
		t.Fatal("popTaskLocked returned false")
	}
	p.queues[1] = q1
	p.deleteQueueIfIdleLocked(1, q1)
	if len(p.queueFree) != 1 {
		p.mu.Unlock()
		t.Fatalf("queueFree len = %d, want 1", len(p.queueFree))
	}
	q2 := p.acquireQueueLocked(2)
	if q2 != q1 {
		p.mu.Unlock()
		t.Fatal("expected acquireQueueLocked to reuse idle *applyQueue from queueFree")
	}
	if q2.slotID != 2 || q2.closed || q2.running || q2.taskHead != 0 {
		p.mu.Unlock()
		t.Fatalf("recycled queue had stale state: %+v", q2)
	}
	p.queues[2] = q2
	p.deleteQueueIfIdleLocked(2, q2)
	p.mu.Unlock()

	// 2. Steady-state idle->active cycle is 0 allocs/op.
	if !raceEnabled {
		p.mu.Lock()
		allocs := testing.AllocsPerRun(200, func() {
			q := p.acquireQueueLocked(1)
			p.queues[1] = q
			q.pushTaskLocked(applyTask{})
			_, _ = q.popTaskLocked()
			p.deleteQueueIfIdleLocked(1, q)
		})
		p.mu.Unlock()
		if allocs != 0 {
			t.Fatalf("steady applyQueue acquire/push/pop/retire allocs = %.1f/op, want 0", allocs)
		}
	}

	// 3. Closed queue MUST NOT be recycled into queueFree.
	p.mu.Lock()
	clear(p.queueFree)
	p.queueFree = p.queueFree[:0]
	qClosed := p.acquireQueueLocked(3)
	qClosed.closed = true
	p.queues[3] = qClosed
	p.deleteQueueIfIdleLocked(3, qClosed)
	if len(p.queueFree) != 0 {
		p.mu.Unlock()
		t.Fatalf("closed applyQueue was recycled into queueFree (len=%d)", len(p.queueFree))
	}

	// 4. Oversized tasks slice is dropped before pooling.
	qBig := p.acquireQueueLocked(4)
	qBig.tasks = make([]applyTask, 0, maxRetainedApplyTaskCap+16)
	p.queues[4] = qBig
	p.deleteQueueIfIdleLocked(4, qBig)
	if len(p.queueFree) != 1 || cap(p.queueFree[0].tasks) != 0 {
		p.mu.Unlock()
		t.Fatalf("oversized tasks slice was retained: poolLen=%d cap=%d", len(p.queueFree), cap(p.queueFree[0].tasks))
	}

	// 5. Strict queueFree upper bound.
	for i := SlotID(10); i < SlotID(10+maxApplyQueueFree*2); i++ {
		q := &applyQueue{slotID: i}
		p.queues[i] = q
		p.deleteQueueIfIdleLocked(i, q)
	}
	if len(p.queueFree) != maxApplyQueueFree {
		p.mu.Unlock()
		t.Fatalf("queueFree len = %d, want capped at %d", len(p.queueFree), maxApplyQueueFree)
	}
	p.mu.Unlock()

	// 6. close() drains queueFree cleanly.
	p.close()
	p.mu.Lock()
	remaining := len(p.queueFree)
	p.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("queueFree len = %d after close(), want 0", remaining)
	}
}
