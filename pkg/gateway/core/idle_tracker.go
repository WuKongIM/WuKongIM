package core

import (
	"sync"
	"time"
)

// idleTracker tracks session read deadlines without scanning every session on every tick.
// Heap positions are stored intrusively on sessionState.idleHeapIdxPlusOne under mu.
type idleTracker struct {
	mu      sync.Mutex
	timeout time.Duration
	heap    idleDeadlineHeap
	// wake interrupts the shared monitor when a new earlier deadline is added.
	wake chan struct{}
}

// idleDeadline is one scheduled read deadline for a session state.
type idleDeadline struct {
	deadline time.Time
	state    *sessionState
}

func newIdleTracker(timeout time.Duration) *idleTracker {
	return &idleTracker{timeout: timeout, wake: make(chan struct{}, 1)}
}

// touch records a new read deadline by updating the state's existing heap entry.
func (t *idleTracker) touch(state *sessionState, now time.Time) {
	if t != nil {
		t.touchWithTimeout(state, now, t.timeout)
	}
}

func (t *idleTracker) touchWithTimeout(state *sessionState, now time.Time, timeout time.Duration) {
	if t == nil || state == nil {
		return
	}
	if timeout <= 0 {
		t.remove(state)
		return
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	deadline := now.Add(timeout)
	if len(t.heap) == 0 || deadline.Before(t.heap[0].deadline) {
		select {
		case t.wake <- struct{}{}:
		default:
		}
	}
	if idx := int(state.idleHeapIdxPlusOne) - 1; idx >= 0 && idx < len(t.heap) && t.heap[idx].state == state {
		t.heap[idx].deadline = deadline
		t.heap.fix(idx)
		return
	}
	t.heap.push(idleDeadline{
		deadline: deadline,
		state:    state,
	})
}

// remove deletes the tracked deadline for the state.
func (t *idleTracker) remove(state *sessionState) {
	if t == nil || state == nil {
		return
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if idx := int(state.idleHeapIdxPlusOne) - 1; idx >= 0 && idx < len(t.heap) && t.heap[idx].state == state {
		t.heap.removeAt(idx)
	}
}

func (t *idleTracker) removeRootLocked() idleDeadline {
	return t.heap.removeAt(0)
}

// nextWait returns how long the monitor should wait before checking the next deadline.
func (t *idleTracker) nextWait(now time.Time) time.Duration {
	if t == nil {
		return 0
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	t.pruneStaleLocked()
	if len(t.heap) == 0 {
		if t.timeout <= 0 {
			return time.Hour // New protocol deadlines wake the monitor immediately.
		}
		return t.timeout
	}
	wait := t.heap[0].deadline.Sub(now)
	if wait < 0 {
		return 0
	}
	return wait
}

// popExpired returns states whose latest read deadline has expired.
func (t *idleTracker) popExpired(now time.Time) []*sessionState {
	if t == nil {
		return nil
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	var expired []*sessionState
	for len(t.heap) > 0 {
		entry := t.heap[0]
		if t.entryIsStaleLocked(entry) {
			t.removeRootLocked()
			continue
		}
		if !entry.deadline.After(now) {
			t.removeRootLocked()
			expired = append(expired, entry.state)
			continue
		}
		break
	}
	return expired
}

func (t *idleTracker) len() int {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.heap)
}

func (t *idleTracker) pruneStaleLocked() {
	for len(t.heap) > 0 && t.entryIsStaleLocked(t.heap[0]) {
		t.removeRootLocked()
	}
}

func (t *idleTracker) entryIsStaleLocked(entry idleDeadline) bool {
	if entry.state == nil || entry.state.isClosed() {
		return true
	}
	idx := int(entry.state.idleHeapIdxPlusOne) - 1
	return idx < 0 || idx >= len(t.heap) || t.heap[idx].state != entry.state || !t.heap[idx].deadline.Equal(entry.deadline)
}

type idleDeadlineHeap []idleDeadline

func (h *idleDeadlineHeap) push(entry idleDeadline) {
	*h = append(*h, entry)
	idx := len(*h) - 1
	if entry.state != nil {
		entry.state.idleHeapIdxPlusOne = int32(idx + 1)
	}
	h.up(idx)
}

func (h *idleDeadlineHeap) removeAt(index int) idleDeadline {
	old := *h
	n := len(old)
	if index < 0 || index >= n {
		return idleDeadline{}
	}
	entry := old[index]
	last := old[n-1]
	old[n-1] = idleDeadline{}
	if entry.state != nil && entry.state.idleHeapIdxPlusOne == int32(index+1) {
		entry.state.idleHeapIdxPlusOne = 0
	}
	if index == n-1 {
		*h = old[:n-1]
		return entry
	}
	old[index] = last
	*h = old[:n-1]
	if last.state != nil {
		last.state.idleHeapIdxPlusOne = int32(index + 1)
	}
	h.fix(index)
	return entry
}

func (h idleDeadlineHeap) fix(index int) {
	if index < 0 || index >= len(h) {
		return
	}
	if !h.down(index) {
		h.up(index)
	}
}

func (h idleDeadlineHeap) up(child int) {
	for child > 0 {
		parent := (child - 1) / 2
		if !h[child].deadline.Before(h[parent].deadline) {
			return
		}
		h.swap(child, parent)
		child = parent
	}
}

func (h idleDeadlineHeap) down(parent int) bool {
	n := len(h)
	moved := false
	for {
		left := parent*2 + 1
		if left >= n {
			return moved
		}
		smallest := left
		if right := left + 1; right < n && h[right].deadline.Before(h[left].deadline) {
			smallest = right
		}
		if !h[smallest].deadline.Before(h[parent].deadline) {
			return moved
		}
		h.swap(parent, smallest)
		parent = smallest
		moved = true
	}
}

func (h idleDeadlineHeap) swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	if h[i].state != nil {
		h[i].state.idleHeapIdxPlusOne = int32(i + 1)
	}
	if h[j].state != nil {
		h[j].state.idleHeapIdxPlusOne = int32(j + 1)
	}
}
