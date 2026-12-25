package reactor

import (
	"sync"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
)

// Priority selects a mailbox queue.
type Priority uint8

const (
	PriorityHigh Priority = iota + 1
	PriorityNormal
	PriorityLow

	// maxConsecutiveHigh preserves completion/control priority while bounding
	// foreground append starvation when high-priority replication stays hot.
	maxConsecutiveHigh = 32

	// defaultMailboxInitialCap bounds the initial ring allocation for high and
	// normal priority queues so idle reactors avoid preallocating full 1024-slot
	// Event arrays.
	defaultMailboxInitialCap = 8
	// defaultMailboxLowInitialCap bounds the initial ring allocation for
	// droppable/coalesced low-priority tick queues.
	defaultMailboxLowInitialCap = 4
	// mailboxShrinkThreshold releases grown ring backing storage once a burst
	// drains completely back to zero.
	mailboxShrinkThreshold = 64
)

// MailboxConfig bounds each priority queue.
type MailboxConfig struct {
	HighSize   int
	NormalSize int
	LowSize    int
}

// mailboxRing is a bounded, dynamically growing circular Event queue.
// Backing storage allocates lazily on first push, grows by 2x up to limit,
// clears popped slots immediately to release pointers, and shrinks after large
// bursts drain back to zero.
type mailboxRing struct {
	buf     []Event
	head    int
	count   int
	limit   int
	initCap int
}

func newMailboxRing(limit, initCap int) mailboxRing {
	if limit <= 0 {
		limit = 1
	}
	if initCap <= 0 {
		initCap = 1
	}
	if initCap > limit {
		initCap = limit
	}
	return mailboxRing{limit: limit, initCap: initCap}
}

func (r *mailboxRing) push(event Event) bool {
	if r.count >= r.limit {
		return false
	}
	if r.count == len(r.buf) {
		nextCap := len(r.buf) * 2
		if nextCap < r.initCap {
			nextCap = r.initCap
		}
		if nextCap > r.limit {
			nextCap = r.limit
		}
		grown := make([]Event, nextCap)
		if r.count > 0 {
			firstLen := min(r.count, len(r.buf)-r.head)
			copy(grown, r.buf[r.head:r.head+firstLen])
			if firstLen < r.count {
				copy(grown[firstLen:], r.buf[:r.count-firstLen])
			}
		}
		r.buf = grown
		r.head = 0
	}
	tail := (r.head + r.count) % len(r.buf)
	r.buf[tail] = event
	r.count++
	return true
}

func (r *mailboxRing) pop() (Event, bool) {
	if r.count == 0 {
		return Event{}, false
	}
	event := r.buf[r.head]
	r.buf[r.head] = Event{}
	r.head++
	if r.head == len(r.buf) {
		r.head = 0
	}
	r.count--
	if r.count == 0 {
		r.head = 0
		if len(r.buf) > mailboxShrinkThreshold {
			r.buf = nil
		}
	}
	return event, true
}

// Mailbox is a bounded priority mailbox backed by lazy dynamic ring buffers.
type Mailbox struct {
	mu              sync.Mutex
	high            mailboxRing
	normal          mailboxRing
	low             mailboxRing
	wake            chan struct{}
	highWait        chan struct{}
	normalWait      chan struct{}
	lowWait         chan struct{}
	consecutiveHigh int
}

type mailboxSubmitResult string

const (
	mailboxSubmitOK        mailboxSubmitResult = "ok"
	mailboxSubmitFull      mailboxSubmitResult = "full"
	mailboxSubmitClosed    mailboxSubmitResult = "closed"
	mailboxSubmitCoalesced mailboxSubmitResult = "coalesced"
)

// NewMailbox creates a bounded mailbox.
func NewMailbox(cfg MailboxConfig) *Mailbox {
	return &Mailbox{
		high:   newMailboxRing(cfg.HighSize, defaultMailboxInitialCap),
		normal: newMailboxRing(cfg.NormalSize, defaultMailboxInitialCap),
		low:    newMailboxRing(cfg.LowSize, defaultMailboxLowInitialCap),
		wake:   make(chan struct{}, 1),
	}
}

// Submit attempts to enqueue an event without unbounded blocking.
func (m *Mailbox) Submit(priority Priority, event Event) error {
	_, err := m.submitWithResult(priority, event)
	return err
}

func (m *Mailbox) submitWithResult(priority Priority, event Event) (mailboxSubmitResult, error) {
	if m == nil {
		return mailboxSubmitClosed, ch.ErrClosed
	}
	m.mu.Lock()
	if m.ringLocked(priority).push(event) {
		m.signalWakeLocked()
		m.mu.Unlock()
		return mailboxSubmitOK, nil
	}
	m.mu.Unlock()
	if priority == PriorityLow {
		// Low-priority tick work is droppable/coalesced; complete futures on drop so direct callers cannot hang.
		if event.Future != nil {
			event.Future.CompleteErr(nil)
		}
		return mailboxSubmitCoalesced, nil
	}
	return mailboxSubmitFull, ch.ErrBackpressured
}

func (m *Mailbox) submitBlockingWithResult(priority Priority, event Event, stop <-chan struct{}) (mailboxSubmitResult, error) {
	if m == nil {
		return mailboxSubmitClosed, ch.ErrClosed
	}
	for {
		m.mu.Lock()
		if m.ringLocked(priority).push(event) {
			m.signalWakeLocked()
			m.mu.Unlock()
			return mailboxSubmitOK, nil
		}
		waitCh := m.spaceWaitLocked(priority)
		m.mu.Unlock()
		select {
		case <-waitCh:
		case <-stop:
			return mailboxSubmitClosed, ch.ErrClosed
		}
	}
}

// Drain removes up to max events with bounded high-priority preference.
func (m *Mailbox) Drain(max int) []Event {
	if max <= 0 {
		return nil
	}
	return m.DrainInto(make([]Event, 0, max), max)
}

// DrainInto removes up to max events into dst. High priority is preferred, but
// one waiting normal event is admitted after a bounded high-priority burst.
func (m *Mailbox) DrainInto(dst []Event, max int) []Event {
	if m == nil || max <= 0 {
		return dst[:0]
	}
	events := dst[:0]
	var poppedHigh, poppedNormal, poppedLow bool
	m.mu.Lock()
	avail := m.high.count + m.normal.count + m.low.count
	if avail == 0 {
		m.mu.Unlock()
		return events
	}
	need := avail
	if need > max {
		need = max
	}
	if cap(events) < need {
		nextCap := cap(events) * 2
		if nextCap < defaultMailboxInitialCap {
			nextCap = defaultMailboxInitialCap
		}
		for nextCap < need {
			nextCap *= 2
		}
		if nextCap > max {
			nextCap = max
		}
		events = make([]Event, 0, nextCap)
	}
	for len(events) < max {
		if m.consecutiveHigh >= maxConsecutiveHigh {
			if event, ok := m.normal.pop(); ok {
				m.recordDequeue(PriorityNormal)
				poppedNormal = true
				events = append(events, event)
				continue
			}
		}
		if event, ok := m.high.pop(); ok {
			m.recordDequeue(PriorityHigh)
			poppedHigh = true
			events = append(events, event)
			continue
		}
		if event, ok := m.normal.pop(); ok {
			m.recordDequeue(PriorityNormal)
			poppedNormal = true
			events = append(events, event)
			continue
		}
		if event, ok := m.low.pop(); ok {
			poppedLow = true
			events = append(events, event)
			continue
		}
		break
	}
	if poppedHigh {
		m.notifySpaceLocked(PriorityHigh)
	}
	if poppedNormal {
		m.notifySpaceLocked(PriorityNormal)
	}
	if poppedLow {
		m.notifySpaceLocked(PriorityLow)
	}
	m.mu.Unlock()
	return events
}

// WaitOne blocks until one event, stop, or timer is ready.
func (m *Mailbox) WaitOne(stop <-chan struct{}, timer <-chan time.Time) (Event, bool) {
	if m == nil {
		return Event{}, false
	}
	for {
		if event, ok := m.tryDequeueOne(); ok {
			return event, true
		}
		select {
		case <-m.wake:
		case <-stop:
			return Event{}, false
		case <-timer:
			return Event{}, false
		}
	}
}

func (m *Mailbox) tryDequeueOne() (Event, bool) {
	m.mu.Lock()
	if m.consecutiveHigh >= maxConsecutiveHigh {
		if event, ok := m.normal.pop(); ok {
			m.recordDequeue(PriorityNormal)
			m.notifySpaceLocked(PriorityNormal)
			m.mu.Unlock()
			return event, true
		}
	}
	if event, ok := m.high.pop(); ok {
		m.recordDequeue(PriorityHigh)
		m.notifySpaceLocked(PriorityHigh)
		m.mu.Unlock()
		return event, true
	}
	if event, ok := m.normal.pop(); ok {
		m.recordDequeue(PriorityNormal)
		m.notifySpaceLocked(PriorityNormal)
		m.mu.Unlock()
		return event, true
	}
	if event, ok := m.low.pop(); ok {
		m.notifySpaceLocked(PriorityLow)
		m.mu.Unlock()
		return event, true
	}
	m.mu.Unlock()
	return Event{}, false
}

func (m *Mailbox) recordDequeue(priority Priority) {
	if priority == PriorityNormal {
		m.consecutiveHigh = 0
		return
	}
	if priority == PriorityHigh && m.consecutiveHigh < maxConsecutiveHigh {
		m.consecutiveHigh++
	}
}

// Depth returns the current queued event count for one priority.
func (m *Mailbox) Depth(priority Priority) int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	depth := m.ringLocked(priority).count
	m.mu.Unlock()
	return depth
}

// Capacity returns the configured capacity for one priority queue.
func (m *Mailbox) Capacity(priority Priority) int {
	if m == nil {
		return 0
	}
	return m.ringLocked(priority).limit
}

func (m *Mailbox) ringLocked(priority Priority) *mailboxRing {
	switch priority {
	case PriorityHigh:
		return &m.high
	case PriorityLow:
		return &m.low
	default:
		return &m.normal
	}
}

func (m *Mailbox) signalWakeLocked() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *Mailbox) spaceWaitLocked(priority Priority) <-chan struct{} {
	switch priority {
	case PriorityHigh:
		if m.highWait == nil {
			m.highWait = make(chan struct{})
		}
		return m.highWait
	case PriorityLow:
		if m.lowWait == nil {
			m.lowWait = make(chan struct{})
		}
		return m.lowWait
	default:
		if m.normalWait == nil {
			m.normalWait = make(chan struct{})
		}
		return m.normalWait
	}
}

func (m *Mailbox) notifySpaceLocked(priority Priority) {
	switch priority {
	case PriorityHigh:
		if m.highWait != nil {
			close(m.highWait)
			m.highWait = nil
		}
	case PriorityLow:
		if m.lowWait != nil {
			close(m.lowWait)
			m.lowWait = nil
		}
	default:
		if m.normalWait != nil {
			close(m.normalWait)
			m.normalWait = nil
		}
	}
}
