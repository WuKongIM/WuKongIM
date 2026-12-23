// Package sched provides byte-aware priority scheduling for transport frames.
package sched

import (
	"context"
	"math"
	"sync"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/core"
)

const (
	defaultMaxBatchFrames = 64
	defaultMaxBatchBytes  = 1 << 20
	schedulerLaneCount    = 4
)

// Config bounds scheduler queue depth and write batch size.
type Config struct {
	// MaxItems is the maximum queued frame count; non-positive means unlimited.
	MaxItems int
	// MaxBytes is the maximum queued byte count; non-positive means unlimited.
	MaxBytes int64
	// MaxBatchFrames is the maximum frame count returned in one batch.
	MaxBatchFrames int
	// MaxBatchBytes is the maximum byte count returned in one batch.
	MaxBatchBytes int
	// Observer receives scheduler pressure events; nil disables observation callbacks.
	Observer core.Observer
	// SourceID identifies the owning connection for aggregate metrics; it is not exported as a metric label.
	SourceID uint64
}

// TypedItem is one schedulable transport frame carrying a typed payload value
// without interface boxing allocations.
type TypedItem[T any] struct {
	// Priority selects the weighted scheduler lane.
	Priority core.Priority
	// Bytes is the logical batch byte size; negative values are treated as zero.
	Bytes int
	// RetainedBytes is the backing allocation cost; zero falls back to Bytes.
	RetainedBytes int
	// Value carries the caller-owned frame payload or metadata.
	Value T
	// enqueuedAt records when the item entered the queue for wait observations.
	enqueuedAt time.Time
}

// Item preserves the untyped scheduler item alias for existing callers and tests.
type Item = TypedItem[any]

type lane[T any] struct {
	priority core.Priority
	weight   int64
	deficit  int64
	queue    []TypedItem[T]
	head     int
	items    int
	bytes    int64
}

// TypedScheduler is a byte-aware weighted priority queue with typed values.
type TypedScheduler[T any] struct {
	mu   sync.Mutex
	cond *sync.Cond
	// urgentReady interrupts optional coalescing when control or Raft work arrives.
	urgentReady chan struct{}
	// burstReady wakes adaptive burst coalescing early once burstFlushItems are queued.
	burstReady      chan struct{}
	burstFlushItems int

	maxItems       int
	maxBytes       int64
	maxBatchFrames int
	maxBatchBytes  int64
	observer       core.Observer
	sourceID       uint64

	lanes         []lane[T]
	nextLane      int
	roundOpen     bool
	roundSeen     int
	roundOutput   bool
	queuedItems   int
	queuedBytes   int64
	waiters       int
	queueRevision uint64
	stopped       bool
	stopErr       error
}

// Scheduler preserves the untyped scheduler alias for existing callers and tests.
type Scheduler = TypedScheduler[any]

// New creates an untyped scheduler with configured queue limits and default batch limits.
func New(cfg Config) *Scheduler {
	return NewTyped[any](cfg)
}

// NewTyped creates a typed scheduler that avoids boxing value payloads into any.
func NewTyped[T any](cfg Config) *TypedScheduler[T] {
	maxBatchFrames := cfg.MaxBatchFrames
	if maxBatchFrames <= 0 {
		maxBatchFrames = defaultMaxBatchFrames
	}
	maxBatchBytes := cfg.MaxBatchBytes
	if maxBatchBytes <= 0 {
		maxBatchBytes = defaultMaxBatchBytes
	}

	s := &TypedScheduler[T]{
		urgentReady:    make(chan struct{}, 1),
		burstReady:     make(chan struct{}, 1),
		maxItems:       cfg.MaxItems,
		maxBytes:       cfg.MaxBytes,
		maxBatchFrames: maxBatchFrames,
		maxBatchBytes:  int64(maxBatchBytes),
		observer:       cfg.Observer,
		sourceID:       cfg.SourceID,
		lanes: []lane[T]{
			{priority: core.PriorityRaft, weight: 8},
			{priority: core.PriorityControl, weight: 6},
			{priority: core.PriorityRPC, weight: 4},
			{priority: core.PriorityBulk, weight: 1},
		},
	}
	s.cond = sync.NewCond(&s.mu)
	return s
}

// Enqueue adds an item unless the context is canceled, the scheduler is stopped, or limits are full.
func (s *TypedScheduler[T]) Enqueue(ctx context.Context, item TypedItem[T]) error {
	if err := ctx.Err(); err != nil {
		if s.observer != nil {
			total, laneSnap := s.snapshotQueuePair(item.Priority)
			s.observeEnqueue("canceled", item, total, laneSnap)
		}
		return err
	}
	if err := item.Priority.Validate(); err != nil {
		if s.observer != nil {
			total, laneSnap := s.snapshotQueuePair(item.Priority)
			s.observeEnqueue("invalid", item, total, laneSnap)
		}
		return err
	}
	if item.Bytes < 0 {
		item.Bytes = 0
	}

	observe := s.observer != nil
	s.mu.Lock()

	if s.stopped {
		var snapshot, laneSnapshot queueSnapshot
		if observe {
			snapshot = s.snapshotQueueLocked()
			laneSnapshot = s.snapshotLaneQueueLocked(item.Priority)
		}
		s.mu.Unlock()
		if observe {
			s.observeEnqueue("stopped", item, snapshot, laneSnapshot)
		}
		return core.ErrStopped
	}
	if err := ctx.Err(); err != nil {
		var snapshot, laneSnapshot queueSnapshot
		if observe {
			snapshot = s.snapshotQueueLocked()
			laneSnapshot = s.snapshotLaneQueueLocked(item.Priority)
		}
		s.mu.Unlock()
		if observe {
			s.observeEnqueue("canceled", item, snapshot, laneSnapshot)
		}
		return err
	}
	if s.maxItems > 0 && s.queuedItems+1 > s.maxItems {
		var snapshot, laneSnapshot queueSnapshot
		if observe {
			snapshot = s.snapshotQueueLocked()
			laneSnapshot = s.snapshotLaneQueueLocked(item.Priority)
		}
		s.mu.Unlock()
		if observe {
			s.observeEnqueue("full", item, snapshot, laneSnapshot)
		}
		return core.ErrQueueFull
	}
	itemQueueBytes := queueBytes(item)
	if s.maxBytes > 0 && s.queuedBytes+itemQueueBytes > s.maxBytes {
		var snapshot, laneSnapshot queueSnapshot
		if observe {
			snapshot = s.snapshotQueueLocked()
			laneSnapshot = s.snapshotLaneQueueLocked(item.Priority)
		}
		s.mu.Unlock()
		if observe {
			s.observeEnqueue("full", item, snapshot, laneSnapshot)
		}
		return core.ErrQueueFull
	}

	for i := range s.lanes {
		if s.lanes[i].priority == item.Priority {
			s.lanes[i].compactQueueIfFull()
			if observe {
				item.enqueuedAt = time.Now()
			}
			s.lanes[i].queue = append(s.lanes[i].queue, item)
			s.lanes[i].items++
			s.lanes[i].bytes += itemQueueBytes
			s.queuedItems++
			s.queuedBytes += itemQueueBytes
			var snapshot, laneSnapshot queueSnapshot
			if observe {
				s.queueRevision = core.NextStateRevision()
				snapshot = s.snapshotQueueLocked()
				laneSnapshot = s.snapshotLaneQueueLocked(item.Priority)
			}
			if s.waiters > 0 {
				s.cond.Signal()
			}
			if item.Priority == core.PriorityControl || item.Priority == core.PriorityRaft {
				select {
				case s.urgentReady <- struct{}{}:
				default:
				}
			}
			if s.burstFlushItems > 0 && s.queuedItems >= s.burstFlushItems {
				select {
				case s.burstReady <- struct{}{}:
				default:
				}
			}
			s.mu.Unlock()
			if observe {
				s.observeEnqueue("ok", item, snapshot, laneSnapshot)
			}
			return nil
		}
	}
	var snapshot, laneSnapshot queueSnapshot
	if observe {
		snapshot = s.snapshotQueueLocked()
		laneSnapshot = s.snapshotLaneQueueLocked(item.Priority)
	}
	s.mu.Unlock()
	if observe {
		s.observeEnqueue("invalid", item, snapshot, laneSnapshot)
	}
	return core.ErrInvalidPriority
}

// UrgentReady wakes an optional writer delay; a stale signal may only shorten it.
func (s *TypedScheduler[T]) UrgentReady() <-chan struct{} { return s.urgentReady }

// SetBurstNotifyThreshold configures the queued-item threshold that wakes
// BurstReady during adaptive burst coalescing; non-positive values disable it.
func (s *TypedScheduler[T]) SetBurstNotifyThreshold(items int) {
	s.mu.Lock()
	s.burstFlushItems = items
	s.mu.Unlock()
}

// BurstReady wakes an adaptive burst coalescing wait once enough queued items
// have accumulated to flush immediately.
func (s *TypedScheduler[T]) BurstReady() <-chan struct{} { return s.burstReady }

func (s *TypedScheduler[T]) drainBurstReadyIfEmptyLocked() {
	if s.queuedItems == 0 {
		select {
		case <-s.burstReady:
		default:
		}
	}
}

// NextBatch returns the next weighted batch without blocking.
func (s *TypedScheduler[T]) NextBatch() []TypedItem[T] {
	s.mu.Lock()

	if s.queuedItems == 0 {
		s.drainBurstReadyIfEmptyLocked()
		s.mu.Unlock()
		return nil
	}
	batch, observation := s.nextBatchLocked(nil, s.observer != nil)
	s.drainBurstReadyIfEmptyLocked()
	s.mu.Unlock()
	s.observeBatch(batch, observation)
	return batch
}

// NextBatchInto returns the next available batch without blocking and reuses dst storage.
func (s *TypedScheduler[T]) NextBatchInto(dst []TypedItem[T]) []TypedItem[T] {
	s.mu.Lock()

	if s.queuedItems == 0 {
		s.drainBurstReadyIfEmptyLocked()
		s.mu.Unlock()
		return dst[:0]
	}
	batch, observation := s.nextBatchLocked(dst, s.observer != nil)
	s.drainBurstReadyIfEmptyLocked()
	s.mu.Unlock()
	s.observeBatch(batch, observation)
	return batch
}

// WaitBatch blocks until a batch is available or the scheduler is stopped.
func (s *TypedScheduler[T]) WaitBatch() ([]TypedItem[T], error) {
	s.mu.Lock()

	for s.queuedItems == 0 && !s.stopped {
		s.waiters++
		s.cond.Wait()
		s.waiters--
	}
	if s.stopped {
		s.mu.Unlock()
		return nil, s.stopErr
	}
	batch, observation := s.nextBatchLocked(nil, s.observer != nil)
	s.drainBurstReadyIfEmptyLocked()
	s.mu.Unlock()
	s.observeBatch(batch, observation)
	return batch, nil
}

// WaitBatchInto blocks until a batch is available or the scheduler is stopped.
//
// It appends the returned items into dst[:0], allowing hot callers to reuse
// batch storage across write-loop iterations.
func (s *TypedScheduler[T]) WaitBatchInto(dst []TypedItem[T]) ([]TypedItem[T], error) {
	batch, _, err := s.WaitBatchIntoStatus(dst)
	return batch, err
}

// WaitBatchIntoStatus blocks until a batch is available or the scheduler is
// stopped, reusing dst[:0] and reporting whether additional items remained
// queued when the lock was released so callers with zero coalescing delay can
// skip a redundant NextBatchInto lock acquisition.
func (s *TypedScheduler[T]) WaitBatchIntoStatus(dst []TypedItem[T]) ([]TypedItem[T], bool, error) {
	s.mu.Lock()

	for s.queuedItems == 0 && !s.stopped {
		s.waiters++
		s.cond.Wait()
		s.waiters--
	}
	if s.stopped {
		s.mu.Unlock()
		return nil, false, s.stopErr
	}
	batch, observation := s.nextBatchLocked(dst, s.observer != nil)
	hasMore := s.queuedItems > 0
	s.drainBurstReadyIfEmptyLocked()
	s.mu.Unlock()
	s.observeBatch(batch, observation)
	return batch, hasMore, nil
}

// Stop marks the scheduler stopped, drains queued items back to caller ownership, and wakes all waiters.
func (s *TypedScheduler[T]) Stop(err error) []TypedItem[T] {
	s.mu.Lock()

	if s.stopped {
		s.cond.Broadcast()
		s.mu.Unlock()
		return nil
	}
	if err == nil {
		err = core.ErrStopped
	}
	s.stopped = true
	s.stopErr = err
	drained := s.drainLocked()
	var events []core.Event
	if s.observer != nil {
		s.queueRevision = core.NextStateRevision()
		events = s.stoppedQueueEventsLocked()
	}
	s.cond.Broadcast()
	s.mu.Unlock()

	s.observeAll(events)
	return drained
}

func (s *TypedScheduler[T]) nextBatchLocked(dst []TypedItem[T], observe bool) ([]TypedItem[T], batchObservation) {
	batch := dst[:0]
	if batch == nil {
		batchCap := s.maxBatchFrames
		if s.queuedItems < batchCap {
			batchCap = s.queuedItems
		}
		batch = make([]TypedItem[T], 0, batchCap)
	}
	observation := batchObservation{enabled: observe}
	var batchBytes int64

	for len(batch) < s.maxBatchFrames && s.queuedItems > 0 {
		s.openRoundLocked()

		laneIndex := s.nextLane
		l := &s.lanes[s.nextLane]
		if l.items == 0 {
			s.finishLaneLocked()
			continue
		}

		item := l.front()
		itemCost := scheduleCost(item)
		itemBytes := queueBytes(item)
		if itemCost > l.deficit {
			s.finishLaneLocked()
			continue
		}
		if batchBytes+int64(item.Bytes) > s.maxBatchBytes && len(batch) > 0 {
			break
		}

		l.popFront()
		l.items--
		l.bytes -= itemBytes
		l.deficit -= itemCost
		s.queuedItems--
		s.queuedBytes -= itemBytes
		batch = append(batch, item)
		if observe {
			observation.touchedMask |= 1 << uint(laneIndex)
		}
		batchBytes += int64(item.Bytes)
		s.roundOutput = true

		if len(batch) >= s.maxBatchFrames || batchBytes >= s.maxBatchBytes {
			break
		}
		if l.items == 0 {
			s.finishLaneLocked()
		}
	}
	if observe && len(batch) > 0 {
		s.queueRevision = core.NextStateRevision()
	}

	if observe {
		observation.observedAt = time.Now()
		observation.queuedItems = s.queuedItems
		for i := range s.lanes {
			if observation.touchedMask&(1<<uint(i)) == 0 {
				continue
			}
			observation.laneSnapshots[i] = s.snapshotLaneQueueLocked(s.lanes[i].priority)
		}
	}

	return batch, observation
}

func (s *TypedScheduler[T]) openRoundLocked() {
	if s.roundOpen {
		return
	}
	for i := range s.lanes {
		if s.lanes[i].items > 0 {
			s.lanes[i].deficit += s.lanes[i].weight
		}
	}
	s.roundOpen = true
	s.roundSeen = 0
	s.roundOutput = false
}

func (s *TypedScheduler[T]) finishLaneLocked() {
	s.nextLane = (s.nextLane + 1) % len(s.lanes)
	s.roundSeen++
	if s.roundSeen < len(s.lanes) {
		return
	}
	noOutput := !s.roundOutput
	s.roundOpen = false
	s.roundSeen = 0
	s.roundOutput = false
	if noOutput && s.queuedItems > 0 {
		s.fastForwardRoundLocked()
	}
}

func (s *TypedScheduler[T]) fastForwardRoundLocked() {
	rounds := int64(math.MaxInt64)
	for i := range s.lanes {
		l := &s.lanes[i]
		if l.items == 0 {
			continue
		}
		need := scheduleCost(l.front()) - l.deficit
		if need <= 0 {
			rounds = 0
			break
		}
		laneRounds := (need + l.weight - 1) / l.weight
		if laneRounds < rounds {
			rounds = laneRounds
		}
	}
	if rounds == int64(math.MaxInt64) || rounds <= 0 {
		return
	}
	for i := range s.lanes {
		if s.lanes[i].items > 0 {
			s.lanes[i].deficit += rounds * s.lanes[i].weight
		}
	}
	s.roundOpen = true
}

func (l *lane[T]) front() TypedItem[T] {
	return l.queue[l.head]
}

func (l *lane[T]) popFront() {
	var zero TypedItem[T]
	l.queue[l.head] = zero
	l.head++
	if l.head == len(l.queue) {
		l.queue = l.queue[:0]
		l.head = 0
	}
}

func (l *lane[T]) compactQueueIfFull() {
	if l.items == 0 {
		l.queue = l.queue[:0]
		l.head = 0
		return
	}
	if l.head == 0 || len(l.queue) < cap(l.queue) {
		return
	}
	copy(l.queue, l.queue[l.head:])
	var zero TypedItem[T]
	for i := l.items; i < len(l.queue); i++ {
		l.queue[i] = zero
	}
	l.queue = l.queue[:l.items]
	l.head = 0
}

func queueBytes[T any](item TypedItem[T]) int64 {
	if item.RetainedBytes > item.Bytes {
		return int64(item.RetainedBytes)
	}
	if item.Bytes <= 0 {
		return 0
	}
	return int64(item.Bytes)
}

func scheduleCost[T any](item TypedItem[T]) int64 {
	if item.Bytes <= 0 {
		return 1
	}
	return int64(item.Bytes)
}

type queueSnapshot struct {
	items         int
	capacity      int
	bytes         int64
	bytesCapacity int64
	revision      uint64
}

// batchObservation preserves dequeue-time pressure state without allocating
// one core.Event per item while the scheduler lock is held.
type batchObservation struct {
	enabled       bool
	observedAt    time.Time
	queuedItems   int
	touchedMask   uint8
	laneSnapshots [schedulerLaneCount]queueSnapshot
}

func (s *TypedScheduler[T]) snapshotQueue() queueSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotQueueLocked()
}

func (s *TypedScheduler[T]) snapshotQueuePair(priority core.Priority) (queueSnapshot, queueSnapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotQueueLocked(), s.snapshotLaneQueueLocked(priority)
}

func (s *TypedScheduler[T]) snapshotQueueLocked() queueSnapshot {
	return queueSnapshot{
		items:         s.queuedItems,
		capacity:      s.maxItems,
		bytes:         s.queuedBytes,
		bytesCapacity: s.maxBytes,
		revision:      s.queueRevision,
	}
}

func (s *TypedScheduler[T]) snapshotLaneQueueLocked(priority core.Priority) queueSnapshot {
	snapshot := queueSnapshot{
		capacity:      s.maxItems,
		bytesCapacity: s.maxBytes,
		revision:      s.queueRevision,
	}
	for i := range s.lanes {
		if s.lanes[i].priority != priority {
			continue
		}
		snapshot.items = s.lanes[i].items
		snapshot.bytes = s.lanes[i].bytes
		return snapshot
	}
	return snapshot
}

func (s *TypedScheduler[T]) observeBatch(batch []TypedItem[T], observation batchObservation) {
	if s.observer == nil || !observation.enabled {
		return
	}
	for i, item := range batch {
		duration := time.Duration(0)
		if !item.enqueuedAt.IsZero() {
			duration = observation.observedAt.Sub(item.enqueuedAt)
			if duration < 0 {
				duration = 0
			}
		}
		s.observer.ObserveTransport(core.Event{
			Name:          "scheduler_wait",
			SourceID:      s.sourceID,
			Priority:      item.Priority,
			Result:        "ok",
			Items:         observation.queuedItems + len(batch) - i - 1,
			Capacity:      s.maxItems,
			Bytes:         int(queueBytes(item)),
			BytesCapacity: s.maxBytes,
			Duration:      duration,
		})
	}
	for i := range s.lanes {
		if observation.touchedMask&(1<<uint(i)) == 0 {
			continue
		}
		snapshot := observation.laneSnapshots[i]
		s.observer.ObserveTransport(core.Event{
			Name:          "scheduler_queue",
			SourceID:      s.sourceID,
			Priority:      s.lanes[i].priority,
			Result:        "ok",
			Revision:      snapshot.revision,
			Items:         snapshot.items,
			Capacity:      snapshot.capacity,
			Bytes:         int(snapshot.bytes),
			BytesCapacity: snapshot.bytesCapacity,
		})
	}
}

func (s *TypedScheduler[T]) observeEnqueue(result string, item TypedItem[T], snapshot queueSnapshot, laneSnapshot queueSnapshot) {
	if s.observer == nil {
		return
	}
	s.observer.ObserveTransport(core.Event{
		Name:          "scheduler_admission",
		SourceID:      s.sourceID,
		Priority:      item.Priority,
		Result:        result,
		Items:         snapshot.items,
		Capacity:      snapshot.capacity,
		Bytes:         item.Bytes,
		BytesCapacity: snapshot.bytesCapacity,
	})
	s.observer.ObserveTransport(core.Event{
		Name:          "scheduler_queue",
		SourceID:      s.sourceID,
		Priority:      item.Priority,
		Result:        result,
		Revision:      laneSnapshot.revision,
		Items:         laneSnapshot.items,
		Capacity:      laneSnapshot.capacity,
		Bytes:         int(laneSnapshot.bytes),
		BytesCapacity: snapshot.bytesCapacity,
	})
}

func (s *TypedScheduler[T]) stoppedQueueEventsLocked() []core.Event {
	events := make([]core.Event, 0, len(s.lanes))
	for _, l := range s.lanes {
		events = append(events, core.Event{
			Name:          "scheduler_queue",
			SourceID:      s.sourceID,
			Priority:      l.priority,
			Result:        "stopped",
			Revision:      s.queueRevision,
			Capacity:      s.maxItems,
			BytesCapacity: s.maxBytes,
		})
	}
	return events
}

func (s *TypedScheduler[T]) observeAll(events []core.Event) {
	if s.observer == nil {
		return
	}
	for _, event := range events {
		s.observer.ObserveTransport(event)
	}
}

func (s *TypedScheduler[T]) drainLocked() []TypedItem[T] {
	if s.queuedItems == 0 {
		return nil
	}
	drained := make([]TypedItem[T], 0, s.queuedItems)
	var zero TypedItem[T]
	for i := range s.lanes {
		l := &s.lanes[i]
		drained = append(drained, l.queue[l.head:]...)
		for j := range l.queue {
			l.queue[j] = zero
		}
		l.queue = nil
		l.head = 0
		l.deficit = 0
		l.items = 0
		l.bytes = 0
	}
	s.queuedItems = 0
	s.queuedBytes = 0
	return drained
}
