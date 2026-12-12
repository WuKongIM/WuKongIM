package replication

import (
	"context"
	"sync"
	"time"
)

// cancelHubContext wraps a long-lived parent context (such as a channel worker
// pool shutdown context) with an intrusive doubly-linked list of active
// durableRounds. A single context.AfterFunc on parent fans out cancellation to
// all active rounds with zero per-round allocation or parent-context lock churn.
type cancelHubContext struct {
	parent context.Context

	mu       sync.Mutex
	canceled bool
	head     *durableRound
	tail     *durableRound

	stopOnce  sync.Once
	stopAfter func() bool
}

// NewCancelHubContext wraps parent so durableRound instances can register
// cancellation intrusively without per-round context.AfterFunc allocations.
// Callers MUST invoke stop when the owner closes to detach from parent.
func NewCancelHubContext(parent context.Context) (context.Context, func()) {
	if parent == nil {
		parent = context.Background()
	}
	if parent.Done() == nil {
		return parent, func() {}
	}
	hub := &cancelHubContext{parent: parent}
	hub.stopAfter = context.AfterFunc(parent, hub.cancelAll)
	return hub, hub.stop
}

func (h *cancelHubContext) Deadline() (time.Time, bool) { return h.parent.Deadline() }
func (h *cancelHubContext) Done() <-chan struct{}       { return h.parent.Done() }
func (h *cancelHubContext) Err() error                  { return h.parent.Err() }
func (h *cancelHubContext) Value(key any) any           { return h.parent.Value(key) }

func (h *cancelHubContext) registerRound(r *durableRound) bool {
	h.mu.Lock()
	if h.canceled || h.parent.Err() != nil {
		h.mu.Unlock()
		return false
	}
	r.cancelHub = h
	r.cancelPrev = h.tail
	r.cancelNext = nil
	if h.tail != nil {
		h.tail.cancelNext = r
	} else {
		h.head = r
	}
	h.tail = r
	r.cancelLinked = true
	h.mu.Unlock()
	return true
}

func (h *cancelHubContext) unregisterRound(r *durableRound) bool {
	h.mu.Lock()
	if !r.cancelLinked {
		h.mu.Unlock()
		return false
	}
	if r.cancelPrev != nil {
		r.cancelPrev.cancelNext = r.cancelNext
	} else {
		h.head = r.cancelNext
	}
	if r.cancelNext != nil {
		r.cancelNext.cancelPrev = r.cancelPrev
	} else {
		h.tail = r.cancelPrev
	}
	r.cancelPrev = nil
	r.cancelNext = nil
	r.cancelHub = nil
	r.cancelLinked = false
	h.mu.Unlock()
	return true
}

func (h *cancelHubContext) cancelAll() {
	h.mu.Lock()
	if h.canceled {
		h.mu.Unlock()
		return
	}
	h.canceled = true
	head := h.head
	h.head = nil
	h.tail = nil
	for cur := head; cur != nil; cur = cur.cancelNext {
		cur.cancelLinked = false
		cur.cancelPrev = nil
		cur.cancelHub = nil
	}
	h.mu.Unlock()
	for cur := head; cur != nil; {
		next := cur.cancelNext
		cur.cancelNext = nil
		cur.cancel()
		cur = next
	}
}

func (h *cancelHubContext) stop() {
	h.stopOnce.Do(func() {
		if h.stopAfter != nil {
			h.stopAfter()
		}
	})
}
