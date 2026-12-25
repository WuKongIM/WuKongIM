package channelappend

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	contract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
)

// BatchSender retains the existing routed append and item-aligned result contract.
// Implementations must join their routing calls before returning and be concurrency-safe.
// Durable work already admitted below a canceled caller retains its original owner.
type BatchSender interface {
	SendBatch([]SendBatchItem) []SendBatchItemResult
}

type singleBatchSender interface {
	SendOne(SendBatchItem) SendBatchItemResult
}

// OrderedSubmitterOptions bounds asynchronous ownership independently of caller waits.
type OrderedSubmitterOptions struct {
	// Workers is the maximum number of batches executing or publishing completion.
	Workers int
	// Capacity counts all admitted records, including running and callback-owned work.
	Capacity int
	// PayloadCapacity counts borrowed payload bytes through completion callback return.
	// Protocol metadata remains bounded by the caller's frame and record limits.
	PayloadCapacity int
	// BatchMaxRecords and BatchMaxBytes bound coalescing of already-ready jobs.
	// Zero disables coalescing. One admitted job is never split to meet a target.
	// Bytes count immutable payloads, while record capacity bounds descriptors.
	BatchMaxRecords int
	BatchMaxBytes   int
	// SameChannelMaxRecords and SameChannelMaxBytes opt into sealing a queued
	// FIFO prefix of durable jobs for one canonical Channel. Both zero preserve
	// predecessor-by-predecessor execution; positive targets add no admission
	// credits. The sender must preserve mutation order within its accepted batch.
	// An original job larger than a target stays intact and admits no successors.
	SameChannelMaxRecords int
	SameChannelMaxBytes   int
	// CommandChannelSuffix must match the wrapped Router's canonical key codec.
	CommandChannelSuffix string
	// Goroutines attributes fixed worker lifetimes to the channel append runtime.
	Goroutines *goruntimeregistry.Registry
}

const (
	orderedSubmitterMaxFreeJobs         = 256
	orderedSubmitterMaxFreeLanes        = 256
	orderedSubmitterLinearKeyDedupLimit = 8
)

// OrderedSubmitter separates admission from completion without reordering overlapping
// canonical Channel routing calls. Independent batches may execute concurrently. The caller must
// authorize and prepare items in session order before Submit, and retain its own
// outstanding reservation until any buffered results have been published.
type OrderedSubmitter struct {
	sender   BatchSender
	opts     OrderedSubmitterOptions
	channels runtimechannelid.CommandCodec
	mu       sync.Mutex
	ready    *sync.Cond
	// lanes retain only admitted key dependencies; empty keys are removed immediately.
	lanes map[ChannelID]*orderedSubmitLane
	// freeJobs and freeLanes recycle job/lane headers under mu without growing unbounded.
	freeJobs     *orderedSubmitJob
	freeJobCount int
	freeLanes    []*orderedSubmitLane
	// head and tail contain dependency-ready jobs, never a scan of blocked work.
	head, tail *orderedSubmitJob
	// readyJobs counts jobs currently linked in the head..tail ready queue.
	readyJobs int
	// records and payloadBytes include queued, executing and callback-owned inputs.
	records, payloadBytes int
	// queuedRecords and busyTasks keep waiting records distinct from executing batches.
	queuedRecords, busyTasks int
	closed                   bool
	closedDone               bool
	// paused fences maintenance admission without terminating the worker generation.
	paused bool
	// idle is lazily allocated by Pause when records > 0 and closed when records drains to 0.
	idle chan struct{}
	// workers counts live spawned owners (0..opts.Workers); idleWorkers counts
	// live owners currently parked in ready.Wait().
	workers        int
	idleWorkers    int
	done           chan struct{}
	rejected       atomic.Int64
	unregisterPool func()
}

type orderedSubmitLane struct{ head, tail *orderedSubmitLink }
type orderedSubmitLink struct {
	key  ChannelID
	job  *orderedSubmitJob
	next *orderedSubmitLink
}
type orderedSubmitJob struct {
	// inlineItem and inlineLink avoid heap slice allocations for the common 1-item submit.
	inlineItem   [1]SendBatchItem
	inlineLink   [1]orderedSubmitLink
	items        []SendBatchItem
	complete     func([]SendBatchItemResult)
	completeOne  func(SendBatchItemResult)
	payloadBytes int
	// admittedAt starts this original job's queue interval after reservation.
	admittedAt time.Time
	// readyAt marks predecessor release or takeover by a sealed execution cohort;
	// immediately ready jobs reuse admittedAt so dependency wait is zero.
	readyAt time.Time
	// selected prevents a cohort member from being queued again when its
	// predecessor releases ownership after the shared routing call has joined.
	selected bool
	// links contain one FIFO dependency per distinct canonical Channel in this batch.
	links   []orderedSubmitLink
	blocked int
	next    *orderedSubmitJob
}

// NewOrderedSubmitter creates a bounded node-owned ordered submitter whose
// worker goroutines scale on demand up to opts.Workers. It does not construct
// routing, storage or product policy implementations.
func NewOrderedSubmitter(opts OrderedSubmitterOptions, sender BatchSender) (*OrderedSubmitter, error) {
	if sender == nil || opts.Workers <= 0 || opts.Capacity <= 0 || opts.PayloadCapacity <= 0 || opts.Workers > opts.Capacity || opts.BatchMaxRecords < 0 || opts.BatchMaxBytes < 0 {
		return nil, errors.New("channelappend: invalid ordered submitter configuration")
	}
	if opts.SameChannelMaxRecords < 0 || opts.SameChannelMaxBytes < 0 || (opts.SameChannelMaxRecords == 0) != (opts.SameChannelMaxBytes == 0) {
		return nil, errors.New("channelappend: invalid same-channel cohort targets")
	}
	s := &OrderedSubmitter{sender: sender, opts: opts, channels: runtimechannelid.CommandCodec{Suffix: opts.CommandChannelSuffix}, lanes: make(map[ChannelID]*orderedSubmitLane), done: make(chan struct{})}
	s.ready = sync.NewCond(&s.mu)
	unregister, err := opts.Goroutines.RegisterPool(goruntimeregistry.TaskChannelAppendWorkerPool, s.poolStats)
	if err != nil {
		return nil, err
	}
	s.unregisterPool = unregister
	return s, nil
}

// ReleasesItemContextsBeforeCallback reports that OrderedSubmitter joins every
// routed SendOne/SendBatch call and clears its admitted SendBatchItem.Context
// references before invoking completion callbacks.
func (s *OrderedSubmitter) ReleasesItemContextsBeforeCallback() bool {
	return s != nil
}

// SubmitOne atomically admits one send item or returns an error without
// invoking complete. When paired with a SendOne-capable sender (such as Router),
// single-item submissions bypass []SendBatchItemResult slice allocations.
func (s *OrderedSubmitter) SubmitOne(item SendBatchItem, complete func(SendBatchItemResult)) error {
	if s == nil {
		return ErrRouteNotReady
	}
	if complete == nil {
		return errors.New("channelappend: invalid ordered submission")
	}
	if 1 > s.opts.Capacity {
		s.rejected.Add(1)
		return ErrBackpressured
	}
	payloadBytes := len(item.Command.Payload)
	if payloadBytes > s.opts.PayloadCapacity {
		s.rejected.Add(1)
		return ErrBackpressured
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.paused {
		return ErrRouteNotReady
	}
	if 1 > s.opts.Capacity-s.records || payloadBytes > s.opts.PayloadCapacity-s.payloadBytes {
		s.rejected.Add(1)
		return ErrBackpressured
	}
	job := s.acquireJobLocked()
	job.complete = nil
	job.completeOne = complete
	job.payloadBytes = payloadBytes
	job.inlineItem[0] = item
	if len(job.inlineItem[0].Command.MessageScopedUIDs) > 0 {
		job.inlineItem[0].Command.MessageScopedUIDs = append([]string(nil), job.inlineItem[0].Command.MessageScopedUIDs...)
	}
	job.items = job.inlineItem[:1]
	key, _, terminal := preRouteChannel(job.inlineItem[0].Command, s.channels)
	if !terminal {
		job.inlineLink[0] = orderedSubmitLink{key: key, job: job}
		job.links = job.inlineLink[:1]
		lane := s.lanes[key]
		if lane == nil {
			lane = s.acquireLaneLocked()
			s.lanes[key] = lane
		}
		if lane.tail == nil {
			lane.head = &job.links[0]
		} else {
			lane.tail.next = &job.links[0]
			job.blocked++
		}
		lane.tail = &job.links[0]
	}
	s.records++
	s.queuedRecords++
	s.payloadBytes += payloadBytes
	job.admittedAt = time.Now()
	if job.blocked == 0 {
		job.readyAt = job.admittedAt
		s.enqueueReady(job)
	}
	return nil
}

// Submit atomically admits a batch or returns an error without invoking complete.
// Nil error transfers exactly one completion to this owner; it may run before
// Submit returns. Descriptors and recipient slices are copied, payload bytes must
// remain immutable. Completion must not synchronously call Close on this owner.
func (s *OrderedSubmitter) Submit(items []SendBatchItem, complete func([]SendBatchItemResult)) error {
	if s == nil {
		return ErrRouteNotReady
	}
	if len(items) == 0 || complete == nil {
		return errors.New("channelappend: invalid ordered submission")
	}
	if len(items) > s.opts.Capacity {
		s.rejected.Add(1)
		return ErrBackpressured
	}
	payloadBytes := 0
	for _, item := range items {
		if len(item.Command.Payload) > s.opts.PayloadCapacity-payloadBytes {
			s.rejected.Add(1)
			return ErrBackpressured
		}
		payloadBytes += len(item.Command.Payload)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.paused {
		return ErrRouteNotReady
	}
	if len(items) > s.opts.Capacity-s.records || payloadBytes > s.opts.PayloadCapacity-s.payloadBytes {
		s.rejected.Add(1)
		return ErrBackpressured
	}
	job := s.acquireJobLocked()
	job.complete = complete
	job.completeOne = nil
	job.payloadBytes = payloadBytes
	if len(items) == 1 {
		job.inlineItem[0] = items[0]
		if len(job.inlineItem[0].Command.MessageScopedUIDs) > 0 {
			job.inlineItem[0].Command.MessageScopedUIDs = append([]string(nil), job.inlineItem[0].Command.MessageScopedUIDs...)
		}
		job.items = job.inlineItem[:1]
		key, _, terminal := preRouteChannel(job.inlineItem[0].Command, s.channels)
		if !terminal {
			job.inlineLink[0] = orderedSubmitLink{key: key, job: job}
			job.links = job.inlineLink[:1]
		}
	} else {
		job.items = append([]SendBatchItem(nil), items...)
		if len(items) <= orderedSubmitterLinearKeyDedupLimit {
			for i := range job.items {
				if len(job.items[i].Command.MessageScopedUIDs) > 0 {
					job.items[i].Command.MessageScopedUIDs = append([]string(nil), job.items[i].Command.MessageScopedUIDs...)
				}
				key, _, terminal := preRouteChannel(job.items[i].Command, s.channels)
				if terminal {
					continue
				}
				dup := false
				for j := range job.links {
					if job.links[j].key == key {
						dup = true
						break
					}
				}
				if !dup {
					if job.links == nil {
						job.links = make([]orderedSubmitLink, 0, len(items))
					}
					job.links = append(job.links, orderedSubmitLink{key: key, job: job})
				}
			}
		} else {
			keys := make(map[ChannelID]struct{}, len(items))
			for i := range job.items {
				if len(job.items[i].Command.MessageScopedUIDs) > 0 {
					job.items[i].Command.MessageScopedUIDs = append([]string(nil), job.items[i].Command.MessageScopedUIDs...)
				}
				key, _, terminal := preRouteChannel(job.items[i].Command, s.channels)
				if !terminal {
					keys[key] = struct{}{}
				}
			}
			if len(keys) > 0 {
				job.links = make([]orderedSubmitLink, 0, len(keys))
				for key := range keys {
					job.links = append(job.links, orderedSubmitLink{key: key, job: job})
				}
			}
		}
	}
	for i := range job.links {
		link := &job.links[i]
		lane := s.lanes[link.key]
		if lane == nil {
			lane = s.acquireLaneLocked()
			s.lanes[link.key] = lane
		}
		if lane.tail == nil {
			lane.head = link
		} else {
			lane.tail.next = link
			job.blocked++
		}
		lane.tail = link
	}
	s.records += len(items)
	s.queuedRecords += len(items)
	s.payloadBytes += payloadBytes
	job.admittedAt = time.Now()
	if job.blocked == 0 {
		job.readyAt = job.admittedAt
		s.enqueueReady(job)
	}
	return nil
}

func (s *OrderedSubmitter) acquireJobLocked() *orderedSubmitJob {
	if s.freeJobs != nil {
		job := s.freeJobs
		s.freeJobs = job.next
		job.next = nil
		s.freeJobCount--
		return job
	}
	return &orderedSubmitJob{}
}

func (s *OrderedSubmitter) acquireLaneLocked() *orderedSubmitLane {
	if n := len(s.freeLanes); n > 0 {
		lane := s.freeLanes[n-1]
		s.freeLanes[n-1] = nil
		s.freeLanes = s.freeLanes[:n-1]
		return lane
	}
	return &orderedSubmitLane{}
}

func (s *OrderedSubmitter) tryFinalizeCloseLocked() func() {
	if !s.closed || s.records != 0 || s.workers != 0 || s.closedDone {
		return nil
	}
	s.closedDone = true
	s.freeJobs = nil
	s.freeJobCount = 0
	s.freeLanes = nil
	unreg := s.unregisterPool
	s.unregisterPool = nil
	return func() {
		if unreg != nil {
			unreg()
		}
		close(s.done)
	}
}

// Close fences new admission and joins every accepted execution and callback.
// A caller timeout never cancels accepted work; later callers join the same drain.
// It does not replace the append Group's drain for writes that outlive a caller result.
func (s *OrderedSubmitter) Close(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	s.closed = true
	s.ready.Broadcast()
	finalize := s.tryFinalizeCloseLocked()
	s.mu.Unlock()
	if finalize != nil {
		finalize()
	}
	select {
	case <-s.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// enqueueReady requires mu and schedules only the dependency-ready edge,
// spawning a new worker up to opts.Workers whenever ready work exceeds idle
// parked workers.
func (s *OrderedSubmitter) enqueueReady(job *orderedSubmitJob) {
	if s.tail == nil {
		s.head = job
	} else {
		s.tail.next = job
	}
	s.tail = job
	s.readyJobs++
	if s.readyJobs > s.idleWorkers && s.workers < s.opts.Workers {
		s.workers++
		goruntimeregistry.SafeGo(s.opts.Goroutines, goruntimeregistry.TaskChannelAppendWorkerPool, s.run)
		return
	}
	s.ready.Signal()
}

func (s *OrderedSubmitter) run() {
	for {
		s.mu.Lock()
		for s.head == nil && !(s.closed && s.records == 0) {
			s.idleWorkers++
			s.ready.Wait()
			s.idleWorkers--
		}
		if s.head == nil {
			s.workers--
			finalize := s.tryFinalizeCloseLocked()
			s.mu.Unlock()
			if finalize != nil {
				finalize()
			}
			return
		}
		first, last := s.head, s.head
		poppedReady := 1
		records, payloadBytes := len(first.items), first.payloadBytes
		nextReady := first.next
		// Seal only an already-admitted same-Channel prefix. Its members keep
		// their individual callback ownership while sharing one ordered route.
		if s.opts.SameChannelMaxRecords > 0 && sameChannelCohortEligible(first) {
			for link := first.links[0].next; link != nil; link = link.next {
				next := link.job
				if next.selected || next.blocked != 1 || !sameChannelCohortEligible(next) ||
					len(next.items) > s.opts.SameChannelMaxRecords-records || next.payloadBytes > s.opts.SameChannelMaxBytes-payloadBytes {
					break
				}
				last.next = next
				last = next
				records += len(next.items)
				payloadBytes += next.payloadBytes
			}
		}
		// Ready jobs have no unresolved Channel predecessor, including one another.
		// Merge only an already-queued prefix; never wait to fill a batch or split a job.
		if first == last && s.opts.BatchMaxRecords > 0 && s.opts.BatchMaxBytes > 0 {
			for next := last.next; next != nil; next = last.next {
				if len(next.items) > s.opts.BatchMaxRecords-records || next.payloadBytes > s.opts.BatchMaxBytes-payloadBytes {
					break
				}
				records += len(next.items)
				payloadBytes += next.payloadBytes
				last = next
				poppedReady++
			}
			nextReady = last.next
		}
		s.head = nextReady
		last.next = nil
		if s.head == nil {
			s.tail = nil
		}
		s.readyJobs -= poppedReady
		s.queuedRecords -= records
		s.busyTasks++
		selectedAt := time.Now()
		for job := first; job != nil; job = job.next {
			job.selected = true
			if job.readyAt.IsZero() {
				// A sealed successor never entered the independent ready queue.
				job.readyAt = selectedAt
			}
		}
		s.mu.Unlock()
		if first == last && first.completeOne != nil {
			if singleSender, ok := s.sender.(singleBatchSender); ok {
				routeStartedAt := time.Now()
				res := singleSender.SendOne(first.items[0])
				routeReturnedAt := time.Now()
				if errors.Is(res.Err, context.DeadlineExceeded) {
					diagnostics := contract.SubmissionFailureDiagnostics{
						Queue: selectedAt.Sub(first.admittedAt), Route: routeReturnedAt.Sub(routeStartedAt),
						Dependency: first.readyAt.Sub(first.admittedAt), Ready: selectedAt.Sub(first.readyAt),
						PreCallback: time.Since(routeReturnedAt),
					}
					res.Err = &orderedSubmissionFailureError{cause: res.Err, diagnostics: diagnostics}
				}
				first.items[0].Context = nil
				first.completeOne(res)
				first.items[0] = SendBatchItem{}
				first.next = nil
				s.finish(first, true)
				continue
			}
		}
		items := first.items
		if first != last {
			items = make([]SendBatchItem, 0, records)
			for job := first; job != nil; job = job.next {
				items = append(items, job.items...)
			}
		}
		// Preserve the registry's critical Router panic policy. Never invent successful
		// results or a completed drain after a routing or publication panic.
		routeStartedAt := time.Now()
		routed := s.sender.SendBatch(items)
		routeReturnedAt := time.Now()
		results := normalizeRouterGroupResults(records, routed)
		offset := 0
		for job := first; job != nil; {
			next, count := job.next, len(job.items)
			// Freeze one value per original job before its callback. Later sibling
			// callbacks cannot mutate previously published timing or release ownership.
			diagnostics := contract.SubmissionFailureDiagnostics{
				Queue: selectedAt.Sub(job.admittedAt), Route: routeReturnedAt.Sub(routeStartedAt),
				Dependency: job.readyAt.Sub(job.admittedAt), Ready: selectedAt.Sub(job.readyAt),
				PreCallback: time.Since(routeReturnedAt),
			}
			for i := offset; i < offset+count; i++ {
				if errors.Is(results[i].Err, context.DeadlineExceeded) {
					results[i].Err = &orderedSubmissionFailureError{cause: results[i].Err, diagnostics: diagnostics}
				}
			}
			for i := offset; i < offset+count; i++ {
				items[i].Context = nil
			}
			for i := range job.items {
				job.items[i].Context = nil
			}
			if job.completeOne != nil {
				job.completeOne(results[offset])
			} else {
				job.complete(results[offset : offset+count : offset+count])
			}
			// Release borrowed payload references before returning this job's budget,
			// even if a later callback in the merged execution blocks.
			clear(items[offset : offset+count])
			offset += count
			job.next = nil
			s.finish(job, next == nil)
			job = next
		}
	}
}

// sameChannelCohortEligible excludes multi-key fences and operations whose
// per-job admission or realtime ordering cannot be moved into a shared call.
func sameChannelCohortEligible(job *orderedSubmitJob) bool {
	if len(job.links) != 1 {
		return false
	}
	for _, item := range job.items {
		if item.AppendAdmission != nil || item.Command.NoPersist {
			return false
		}
	}
	return true
}

// orderedSubmissionFailureError adds bounded facts without changing the cause,
// text or submission-proof classification of a terminal timeout.
type orderedSubmissionFailureError struct {
	cause       error
	diagnostics contract.SubmissionFailureDiagnostics
}

func (e *orderedSubmissionFailureError) Error() string { return e.cause.Error() }
func (e *orderedSubmissionFailureError) Unwrap() error { return e.cause }
func (e *orderedSubmissionFailureError) SubmissionFailureDiagnostics() contract.SubmissionFailureDiagnostics {
	return e.diagnostics
}

// finish releases exactly this job's ownership and wakes each newly ready successor.
// Linked dependencies are bounded by admitted records, with no historical key cache.
func (s *OrderedSubmitter) finish(job *orderedSubmitJob, batchDone bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range job.links {
		link := &job.links[i]
		lane := s.lanes[link.key]
		if lane == nil || lane.head != link {
			panic("channelappend: ordered submitter dependency mismatch")
		}
		lane.head = link.next
		if lane.head == nil {
			delete(s.lanes, link.key)
			*lane = orderedSubmitLane{}
			if !s.closed && len(s.freeLanes) < orderedSubmitterMaxFreeLanes {
				s.freeLanes = append(s.freeLanes, lane)
			}
		} else {
			next := lane.head.job
			next.blocked--
			if next.blocked == 0 && !next.selected {
				next.readyAt = time.Now()
				s.enqueueReady(next)
			}
		}
		*link = orderedSubmitLink{}
	}
	s.records -= len(job.items)
	if batchDone {
		s.busyTasks--
	}
	s.payloadBytes -= job.payloadBytes
	clear(job.items)
	job.inlineItem[0] = SendBatchItem{}
	job.inlineLink[0] = orderedSubmitLink{}
	job.items = nil
	job.links = nil
	job.complete = nil
	job.completeOne = nil
	job.payloadBytes = 0
	job.admittedAt = time.Time{}
	job.readyAt = time.Time{}
	job.selected = false
	job.blocked = 0
	job.next = nil
	if !s.closed && s.freeJobCount < orderedSubmitterMaxFreeJobs {
		job.next = s.freeJobs
		s.freeJobs = job
		s.freeJobCount++
	}
	if s.records == 0 && s.idle != nil {
		close(s.idle)
		s.idle = nil
	}
	if s.closed && s.records == 0 {
		s.freeJobs = nil
		s.freeJobCount = 0
		s.freeLanes = nil
		s.ready.Broadcast()
	}
}

// poolStats reports records waiting separately from batches executing. SafeGo
// accounts for the direct worker goroutines, so they must not be counted twice.
func (s *OrderedSubmitter) poolStats() goruntimeregistry.PoolStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return goruntimeregistry.PoolStats{
		BusyTasks: int64(s.busyTasks), Capacity: int64(s.opts.Workers),
		QueueDepth: int64(s.queuedRecords), QueueCapacity: int64(s.opts.Capacity),
		RejectedTotal: s.rejected.Load(),
	}
}

// Pause fences new submissions and joins the same accepted routing/callback work.
// Timeout affects only this caller. Group still owns storage effects that outlive
// a caller result and must be drained separately before data replacement.
func (s *OrderedSubmitter) Pause(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	s.paused = true
	if s.records == 0 {
		s.mu.Unlock()
		return nil
	}
	if s.idle == nil {
		s.idle = make(chan struct{})
	}
	idle := s.idle
	s.mu.Unlock()
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Resume reopens a fully joined maintenance fence, never a terminal Close.
// Composition must resume append/storage dependencies before calling it.
func (s *OrderedSubmitter) Resume() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrRouteNotReady
	}
	if s.records != 0 {
		return ErrBackpressured
	}
	s.paused = false
	return nil
}
