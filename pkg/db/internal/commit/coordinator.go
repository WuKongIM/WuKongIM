package commit

import (
	"context"
	"errors"
	"hash/fnv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/observability/rpctrace"
)

const (
	// A 500-microsecond collection window is the measured local optimum for the
	// durable single-shard coordinator; 1 millisecond and wider windows add more
	// request wait than batching benefit.
	defaultFlushWindow             = 500 * time.Microsecond
	defaultAdaptiveBurstIdleWindow = 25 * time.Millisecond
	defaultInFlightCoalesceWindow  = 12 * time.Millisecond
	maxInFlightCoalesceWindow      = 48 * time.Millisecond
	defaultQueueSize               = 1024
	maxConsecutiveHigh             = 8
)

// ErrClosed reports submissions after the coordinator stops accepting work.
var ErrClosed = errors.New("commit: closed")

// Priority describes the relative importance of a commit lane.
type Priority uint8

const (
	// PriorityNormal is the default lane priority.
	PriorityNormal Priority = iota
	// PriorityHigh is reserved for hot-path append lanes.
	PriorityHigh
)

// Lane identifies a logical commit stream.
type Lane struct {
	// Name is a low-cardinality lane name for metrics and debugging.
	Name string
	// Priority controls bounded owner-side selection when multiple requests are queued.
	Priority Priority
}

// BatchEvent describes one physical commit attempt produced by the coordinator.
type BatchEvent struct {
	// CohortRef is optional selected-observation identity for this actual Build.
	CohortRef *rpctrace.CommitCohortRef `json:"cohort_ref,omitempty"`
	// Requests is the number of logical requests grouped into the physical commit.
	Requests int
	// Records is the total logical record count in the grouped requests.
	Records int
	// Bytes is the approximate payload byte count in the grouped requests.
	Bytes int
	// CollectDuration is the time spent collecting adjacent requests.
	CollectDuration time.Duration
	// BuildDuration is the time spent staging all request mutations into the batch.
	BuildDuration time.Duration
	// CommitDuration is the time spent in the physical engine commit.
	CommitDuration time.Duration
	// PublishDuration is the time spent publishing committed state to callers.
	PublishDuration time.Duration
	// TotalDuration is the sum of collect, build, commit, and publish durations.
	TotalDuration time.Duration
	// Native is available only when this physical batch completed native commit work.
	// Its nested durations do not extend TotalDuration or form RPC spans.
	Native engine.NativeCommitStats
	// Err is set when build, commit, publish, or close failed the batch.
	Err error
}

// RequestEvent describes one logical commit request as observed by the caller.
type RequestEvent struct {
	// Lane identifies the logical commit lane.
	Lane Lane
	// Records is the logical record count carried by the request.
	Records int
	// Bytes is the approximate payload byte count carried by the request.
	Bytes int
	// Duration is the caller-visible time spent inside Submit.
	Duration time.Duration
	// Err is the Submit result observed by the caller.
	Err error
}

// Observer receives low-cardinality coordinator runtime measurements.
type Observer interface {
	// SetQueueDepth reports the current logical commit queue depth.
	SetQueueDepth(depth int)
	// ObserveBatch reports one grouped physical commit attempt.
	ObserveBatch(event BatchEvent)
}

// RequestObserver receives caller-visible logical request measurements.
type RequestObserver interface {
	// ObserveRequest reports one Submit call without changing commit behavior.
	ObserveRequest(event RequestEvent)
}

// Config controls group commit behavior.
type Config struct {
	// FlushWindow bounds waiting for additional arrivals. After it expires, one
	// bounded snapshot of already queued requests may join the batch without waiting.
	FlushWindow time.Duration
	// AdaptiveBurstFlushWindow optionally widens FlushWindow during sustained
	// multi-request bursts (when a new arrival follows the previous commit within
	// AdaptiveBurstIdleWindow) while keeping cold/idle writes at FlushWindow.
	// Zero disables burst widening.
	AdaptiveBurstFlushWindow time.Duration
	// AdaptiveBurstIdleWindow bounds how long after a physical commit completes
	// the next arrival still counts as part of an active burst when
	// AdaptiveBurstFlushWindow is enabled. Zero defaults to 25 ms.
	AdaptiveBurstIdleWindow time.Duration
	// PostSyncJoinWindow bounds how briefly after a completed sibling physical
	// commit a returning shard skips in-flight deferral (and clamps wider
	// FlushWindow timers) so it can build and join Pebble's post-sync
	// WALMinSyncInterval wave. Zero derives 85% of db.WALMinSyncInterval() when positive.
	PostSyncJoinWindow time.Duration
	// QueueSize bounds waiting requests.
	QueueSize int
	// Shards routes logical requests across independent coordinators by partition. One keeps serial behavior.
	Shards int
	// MaxRequests caps requests per physical commit when positive.
	MaxRequests int
	// MaxRecords caps logical records per physical commit when positive.
	MaxRecords int
	// MaxBytes caps approximate payload bytes per physical commit when positive.
	MaxBytes int
	// Observer receives grouped commit batch and queue-depth measurements.
	Observer Observer
}

// Request is one logical durable mutation.
type Request struct {
	// CommitObservation carries sampled owners only, never cancellation or payload.
	CommitObservation rpctrace.CommitObservation `json:"-"`
	// Lane identifies the logical commit lane.
	Lane Lane
	// Partition identifies the logical partition affected by the request.
	Partition string
	// Records is the logical record count used for batch limits.
	Records int
	// Bytes is the approximate payload byte count used for batch limits.
	Bytes int
	// Build stages writes into the physical batch.
	Build func(batch *engine.Batch) error
	// RebuildOnGroupAbort allows one isolated rebuild when another request
	// rejects the shared batch before physical commit. Build must reset all
	// staged overlays and have no external side effects; resources remain owned
	// until the single terminal Finalize. Physical commit errors are never retried.
	RebuildOnGroupAbort bool
	// Publish runs after the physical commit succeeds.
	Publish func() error
	// Finalize releases request-scoped resources after the request reaches one terminal state.
	Finalize func()
}

// Outcome classifies whether one atomic commit request can have changed disk.
type Outcome uint8

const (
	OutcomeUnspecified Outcome = iota
	// OutcomeDefinitelyNotCommitted proves the request never reached a physical commit.
	OutcomeDefinitelyNotCommitted
	// OutcomeCommitted proves the physical commit completed successfully.
	OutcomeCommitted
	// OutcomeUnknown means commit admission occurred but its durable result is ambiguous.
	OutcomeUnknown
)

// SubmitResult is the exact terminal evidence returned by SubmitWithOutcome.
type SubmitResult struct {
	Outcome Outcome
	Err     error
}

// Coordinator batches logical requests into fewer physical commits.
type Coordinator struct {
	db *engine.DB

	shards []coordinatorShard

	mu              sync.Mutex
	cfg             Config
	commitFunc      func(batch *engine.Batch) error
	pendingHigh     []pendingRequest
	pendingNormal   []pendingRequest
	consecutiveHigh int
	// queueObservationMu linearizes absolute queue-depth publications without
	// holding the physical queue state lock across the external observer.
	queueObservationMu sync.Mutex

	requests chan pendingRequest
	// queueSlots bounds requests across both the intake channel and owner-local
	// priority queues. A slot is released only when a request enters a physical
	// batch or reaches a terminal state without doing so.
	queueSlots chan struct{}
	stopCh     chan struct{}
	doneCh     chan struct{}

	closeOnce sync.Once
	acceptMu  sync.RWMutex
	closed    bool

	// collectBuf, flushTimer, lastCommitFinishedAt, and reusableBatch are owned exclusively by the single run() loop.
	collectBuf             []pendingRequest
	flushTimer             *time.Timer
	lastCommitFinishedAt   time.Time
	reusableBatch          *engine.Batch
	commitGate             *shardCommitGate
	inFlightCoalesceWindow time.Duration

	// pendingMu guards coordinator-scoped reusable pendingRequestState instances
	// (including their buffered done channels). Keeping channels scoped to each
	// Coordinator preserves testing/synctest bubbles and avoids GC pool churn.
	pendingMu     sync.Mutex
	pendingFree   []*pendingRequestState
	pendingClosed bool
}

const maxPooledPendingStates = 64

type cancelNotifyContext interface {
	InstallCancelNotify(notify func()) (installed bool, alreadyDone bool)
	DetachCancelNotify()
}

// pendingRequestState consolidates per-submission synchronization state and the
// buffered result channel into one coordinator-scoped reusable allocation owned
// jointly by the submitter and the single terminal complete() transition (refs = 2).
type pendingRequestState struct {
	owner        *Coordinator
	done         chan SubmitResult
	cancelWake   chan struct{}
	cancelWakeFn func()
	queueSlots   chan struct{}
	finalized    atomic.Bool
	slotFreed    atomic.Bool
	refs         atomic.Int32
}

func (s *pendingRequestState) wakeCancel() {
	select {
	case s.cancelWake <- struct{}{}:
	default:
	}
}

func (c *Coordinator) acquirePendingRequestState() *pendingRequestState {
	var s *pendingRequestState
	if c != nil {
		c.pendingMu.Lock()
		if n := len(c.pendingFree); n > 0 {
			s = c.pendingFree[n-1]
			c.pendingFree[n-1] = nil
			c.pendingFree = c.pendingFree[:n-1]
		}
		c.pendingMu.Unlock()
	}
	if s == nil {
		s = &pendingRequestState{
			owner:      c,
			done:       make(chan SubmitResult, 1),
			cancelWake: make(chan struct{}, 1),
		}
		s.cancelWakeFn = s.wakeCancel
	}
	select {
	case <-s.cancelWake:
	default:
	}
	s.owner = c
	s.queueSlots = nil
	s.finalized.Store(false)
	s.slotFreed.Store(false)
	s.refs.Store(2)
	return s
}

func releasePendingRequestState(s *pendingRequestState) {
	if s == nil || s.owner == nil {
		return
	}
	if s.refs.Add(-1) == 0 {
		select {
		case <-s.done:
		default:
		}
		select {
		case <-s.cancelWake:
		default:
		}
		owner := s.owner
		s.queueSlots = nil
		owner.pendingMu.Lock()
		if !owner.pendingClosed && len(owner.pendingFree) < maxPooledPendingStates {
			owner.pendingFree = append(owner.pendingFree, s)
		}
		owner.pendingMu.Unlock()
	}
}

type pendingRequest struct {
	Request
	done             chan SubmitResult
	state            *pendingRequestState
	releaseQueueSlot func()
	// trace is optional fixed observation state shared by every copy of this receipt.
	trace *requestTrace
}

type coordinatorShard struct {
	coordinator *Coordinator
}

// shardCommitGate tracks whether any shard of a multi-shard Coordinator is
// currently executing physical commitFunc on the shared engine.DB, allowing
// sibling collector loops to keep coalescing incoming arrivals while the WAL
// flusher is busy, wake immediately on every completed physical commit without
// chain-locking behind overlapping flushes, and join Pebble's post-sync
// WALMinSyncInterval launch window together.
type shardCommitGate struct {
	mu                 sync.Mutex
	inFlight           int
	wakeCh             chan struct{}
	lastDoneAt         time.Time
	lastCommitDuration time.Duration
	postSyncJoinWindow time.Duration
}

func (g *shardCommitGate) begin() {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.inFlight++
	if g.wakeCh == nil {
		g.wakeCh = make(chan struct{})
	}
	g.mu.Unlock()
}

func (g *shardCommitGate) end(now time.Time, commitDuration time.Duration) {
	if g == nil {
		return
	}
	g.mu.Lock()
	if g.inFlight > 0 {
		g.inFlight--
	}
	if !now.IsZero() {
		g.lastDoneAt = now
	}
	if commitDuration > 0 {
		decayed := g.lastCommitDuration * 3 / 4
		if commitDuration >= decayed {
			g.lastCommitDuration = commitDuration
		} else {
			g.lastCommitDuration = decayed
		}
	}
	if g.wakeCh != nil {
		close(g.wakeCh)
		if g.inFlight > 0 {
			g.wakeCh = make(chan struct{})
		} else {
			g.wakeCh = nil
		}
	}
	g.mu.Unlock()
}

func (g *shardCommitGate) remainingPostSyncCollectWindow(now time.Time) (time.Duration, bool) {
	if g == nil || g.postSyncJoinWindow <= 0 {
		return 0, false
	}
	g.mu.Lock()
	lastDone := g.lastDoneAt
	g.mu.Unlock()
	if lastDone.IsZero() {
		return 0, false
	}
	target := g.postSyncJoinWindow * 7 / 8
	if target <= 0 {
		target = g.postSyncJoinWindow
	}
	elapsed := now.Sub(lastDone)
	if elapsed < 0 || elapsed >= target {
		return 0, false
	}
	return target - elapsed, true
}

func (g *shardCommitGate) waitState(now time.Time, baseCeiling time.Duration) (<-chan struct{}, time.Duration, bool) {
	if g == nil {
		return nil, 0, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.inFlight <= 0 || g.wakeCh == nil {
		return nil, 0, false
	}
	if g.postSyncJoinWindow > 0 && !g.lastDoneAt.IsZero() && now.Sub(g.lastDoneAt) <= g.postSyncJoinWindow {
		return nil, 0, false
	}
	ceiling := baseCeiling
	if g.lastCommitDuration > 0 {
		adaptive := min(g.lastCommitDuration*2, maxInFlightCoalesceWindow)
		if adaptive > ceiling {
			ceiling = adaptive
		}
	}
	return g.wakeCh, ceiling, true
}

// NewCoordinator starts a commit coordinator for db.
func NewCoordinator(db *engine.DB, cfg Config) *Coordinator {
	cfg = effectiveConfig(cfg)
	if db != nil && db.TestNoSync() && cfg.FlushWindow == defaultFlushWindow {
		cfg.FlushWindow = -1
		cfg.AdaptiveBurstFlushWindow = 0
	}
	if cfg.Shards > 1 {
		c := &Coordinator{db: db, cfg: cfg}
		observer := newShardedObserver(cfg.Observer, cfg.Shards)
		var gate *shardCommitGate
		var coalesceWindow time.Duration
		if cfg.FlushWindow > 0 {
			joinWindow := cfg.PostSyncJoinWindow
			if joinWindow <= 0 && db != nil {
				if minSync := db.WALMinSyncInterval(); minSync > 0 {
					joinWindow = minSync * 17 / 20
				}
			}
			gate = &shardCommitGate{postSyncJoinWindow: joinWindow}
			coalesceWindow = max(cfg.FlushWindow, defaultInFlightCoalesceWindow)
		}
		c.shards = make([]coordinatorShard, cfg.Shards)
		for i := range c.shards {
			shardCfg := cfg
			shardCfg.Shards = 1
			if observer != nil {
				shardCfg.Observer = observer.shard(i)
			}
			c.shards[i].coordinator = newSingleCoordinator(db, shardCfg, gate, coalesceWindow)
		}
		return c
	}
	return newSingleCoordinator(db, cfg, nil, 0)
}

func newSingleCoordinator(db *engine.DB, cfg Config, gate *shardCommitGate, coalesceWindow time.Duration) *Coordinator {
	c := &Coordinator{
		db:                     db,
		cfg:                    cfg,
		requests:               make(chan pendingRequest, cfg.QueueSize),
		queueSlots:             make(chan struct{}, cfg.QueueSize),
		stopCh:                 make(chan struct{}),
		doneCh:                 make(chan struct{}),
		commitGate:             gate,
		inFlightCoalesceWindow: coalesceWindow,
	}
	c.commitFunc = func(batch *engine.Batch) error { return batch.Commit(true) }
	goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskDatabaseCommitCoordinator, c.run)
	return c
}

// SetCommitFunc overrides the physical commit function. It is intended for tests.
func (c *Coordinator) SetCommitFunc(fn func(batch *engine.Batch) error) {
	if c == nil || fn == nil {
		return
	}
	if c.isSharded() {
		for _, shard := range c.shards {
			shard.coordinator.SetCommitFunc(fn)
		}
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.commitFunc = fn
}

// Submit queues one logical request and waits for its result.
func (c *Coordinator) Submit(ctx context.Context, req Request) (err error) {
	return c.SubmitWithOutcome(ctx, req).Err
}

// SubmitWithOutcome queues one logical mutation and preserves whether an error was
// known before physical commit admission or became ambiguous afterward.
func (c *Coordinator) SubmitWithOutcome(ctx context.Context, req Request) (result SubmitResult) {
	if c == nil || c.db == nil || req.Build == nil {
		pending := newPendingRequest(req)
		pending.trace = newRequestTrace(ctx, req.CommitObservation)
		defer pending.trace.finishSubmit()
		result = SubmitResult{Outcome: OutcomeDefinitelyNotCommitted, Err: dberrors.ErrInvalidArgument}
		pending.complete(result)
		return result
	}
	if c.isSharded() {
		c.acceptMu.RLock()
		if c.closed {
			c.acceptMu.RUnlock()
			pending := newPendingRequest(req)
			pending.trace = newRequestTrace(ctx, req.CommitObservation)
			defer pending.trace.finishSubmit()
			result = SubmitResult{Outcome: OutcomeDefinitelyNotCommitted, Err: ErrClosed}
			pending.complete(result)
			return result
		}
		shard := c.shardFor(req.Partition)
		c.acceptMu.RUnlock()
		if shard == nil {
			pending := newPendingRequest(req)
			pending.trace = newRequestTrace(ctx, req.CommitObservation)
			defer pending.trace.finishSubmit()
			result = SubmitResult{Outcome: OutcomeDefinitelyNotCommitted, Err: ErrClosed}
			pending.complete(result)
			return result
		}
		return shard.SubmitWithOutcome(ctx, req)
	}
	pending := c.acquirePendingRequest(req)
	defer releasePendingRequestState(pending.state)
	pending.trace = newRequestTrace(ctx, req.CommitObservation)
	defer pending.trace.finishSubmit()
	return c.submitResult(ctx, pending)
}

func (c *Coordinator) submitResult(ctx context.Context, pending pendingRequest) (result SubmitResult) {
	req := pending.Request
	if ctx == nil {
		ctx = context.Background()
	}
	startedAt := time.Now()
	defer func() {
		c.observeRequest(RequestEvent{
			Lane:     req.Lane,
			Records:  req.Records,
			Bytes:    req.Bytes,
			Duration: time.Since(startedAt),
			Err:      result.Err,
		})
	}()
	c.acceptMu.RLock()
	if c.closed {
		c.acceptMu.RUnlock()
		result = SubmitResult{Outcome: OutcomeDefinitelyNotCommitted, Err: ErrClosed}
		pending.complete(result)
		return result
	}
	if err := ctx.Err(); err != nil {
		c.acceptMu.RUnlock()
		result = SubmitResult{Outcome: OutcomeDefinitelyNotCommitted, Err: err}
		pending.complete(result)
		return result
	}
	select {
	case c.queueSlots <- struct{}{}:
		pending.state.queueSlots = c.queueSlots
	default:
		select {
		case c.queueSlots <- struct{}{}:
			pending.state.queueSlots = c.queueSlots
		case <-ctx.Done():
			c.acceptMu.RUnlock()
			result = SubmitResult{Outcome: OutcomeDefinitelyNotCommitted, Err: ctx.Err()}
			pending.complete(result)
			return result
		case <-c.stopCh:
			c.acceptMu.RUnlock()
			result = SubmitResult{Outcome: OutcomeDefinitelyNotCommitted, Err: ErrClosed}
			pending.complete(result)
			return result
		}
	}
	// Admission measures queue-credit acquisition; queue time includes reserved
	// credit before intake handoff and all owner-local priority-buffer residence.
	pending.trace.advance(rpctrace.StageCommitQueue, rpctrace.ResultOK)
	select {
	case c.requests <- pending:
		c.acceptMu.RUnlock()
		c.observeQueueDepth()
	default:
		select {
		case c.requests <- pending:
			c.acceptMu.RUnlock()
			c.observeQueueDepth()
		case <-ctx.Done():
			c.acceptMu.RUnlock()
			result = SubmitResult{Outcome: OutcomeDefinitelyNotCommitted, Err: ctx.Err()}
			pending.complete(result)
			return result
		case <-c.stopCh:
			c.acceptMu.RUnlock()
			result = SubmitResult{Outcome: OutcomeDefinitelyNotCommitted, Err: ErrClosed}
			pending.complete(result)
			return result
		}
	}

	select {
	case result = <-pending.done:
		return result
	default:
	}
	if pending.state != nil && pending.state.cancelWakeFn != nil {
		if cn, ok := ctx.(cancelNotifyContext); ok {
			installed, alreadyDone := cn.InstallCancelNotify(pending.state.cancelWakeFn)
			if alreadyDone {
				select {
				case result = <-pending.done:
					return result
				default:
					return SubmitResult{Outcome: OutcomeUnknown, Err: ctx.Err()}
				}
			}
			if installed {
				defer cn.DetachCancelNotify()
				select {
				case result = <-pending.done:
					return result
				case <-pending.state.cancelWake:
					select {
					case result = <-pending.done:
						return result
					default:
						return SubmitResult{Outcome: OutcomeUnknown, Err: ctx.Err()}
					}
				case <-c.doneCh:
					select {
					case result = <-pending.done:
						return result
					default:
						pending.complete(SubmitResult{Outcome: OutcomeDefinitelyNotCommitted, Err: ErrClosed})
						return <-pending.done
					}
				}
			}
		}
	}
	select {
	case result = <-pending.done:
		return result
	case <-ctx.Done():
		return SubmitResult{Outcome: OutcomeUnknown, Err: ctx.Err()}
	case <-c.doneCh:
		select {
		case result = <-pending.done:
			return result
		default:
			pending.complete(SubmitResult{Outcome: OutcomeDefinitelyNotCommitted, Err: ErrClosed})
			return <-pending.done
		}
	}
}

func (c *Coordinator) acquirePendingRequest(req Request) pendingRequest {
	state := c.acquirePendingRequestState()
	return pendingRequest{
		Request: req,
		done:    state.done,
		state:   state,
	}
}

func newPendingRequest(req Request) pendingRequest {
	return pendingRequest{
		Request: req,
		done:    make(chan SubmitResult, 1),
		state:   &pendingRequestState{},
	}
}

func (r pendingRequest) complete(result SubmitResult) {
	if r.state != nil && !r.state.finalized.CompareAndSwap(false, true) {
		return
	}
	r.trace.finish(commitTraceResult(result.Err))
	r.releaseQueued()
	if attempt, observed := r.trace.currentCohort(); observed {
		if r.Finalize != nil {
			attempt.StartFinalize(time.Now())
			r.Finalize()
			attempt.EndFinalize(time.Now())
		} else {
			attempt.EndTerminalWithoutFinalize(time.Now())
		}
	} else if r.Finalize != nil {
		r.Finalize()
	}
	r.done <- result
	if r.state != nil && r.state.owner != nil {
		releasePendingRequestState(r.state)
	}
}

func (r pendingRequest) releaseQueued() {
	if r.state == nil {
		return
	}
	if r.state.queueSlots == nil && r.releaseQueueSlot == nil {
		return
	}
	if r.state.slotFreed.CompareAndSwap(false, true) {
		if r.state.queueSlots != nil {
			<-r.state.queueSlots
		} else if r.releaseQueueSlot != nil {
			r.releaseQueueSlot()
		}
	}
}

// Close stops the coordinator and fails work that was not committed.
func (c *Coordinator) Close() {
	if c == nil {
		return
	}
	if c.isSharded() {
		c.closeOnce.Do(func() {
			c.acceptMu.Lock()
			c.closed = true
			c.acceptMu.Unlock()
			for _, shard := range c.shards {
				shard.coordinator.Close()
			}
		})
		return
	}
	c.closeOnce.Do(func() {
		c.acceptMu.Lock()
		c.closed = true
		c.acceptMu.Unlock()
		close(c.stopCh)
		<-c.doneCh
	})
}

func (c *Coordinator) run() {
	defer func() {
		if c.flushTimer != nil {
			c.flushTimer.Stop()
		}
		if c.reusableBatch != nil {
			_ = c.reusableBatch.Close()
			c.reusableBatch = nil
		}
		clear(c.collectBuf)
		c.collectBuf = nil
		c.pendingMu.Lock()
		c.pendingClosed = true
		c.pendingFree = nil
		c.pendingMu.Unlock()
		close(c.doneCh)
	}()
	for {
		req, ok := c.nextRequest()
		if !ok {
			return
		}
		collectStarted := time.Now()
		batch := c.collectAt(req, collectStarted)
		// collect may drain additional requests directly from the channel. Publish
		// the remaining physical queue after that drain so the last grouped batch
		// cannot leave its pre-collection depth as the terminal gauge.
		c.observeQueueDepth()
		c.commit(batch, time.Since(collectStarted))
		if c.cfg.AdaptiveBurstFlushWindow > c.cfg.FlushWindow {
			c.lastCommitFinishedAt = time.Now()
		}
		clear(batch.requests)
		maxRetained := 512
		if c.cfg.MaxRequests > 0 {
			maxRetained = max(512, min(c.cfg.MaxRequests*2, 4096))
		}
		if cap(batch.requests) <= maxRetained {
			c.collectBuf = batch.requests[:0]
		} else {
			c.collectBuf = nil
		}
	}
}

func (c *Coordinator) nextRequest() (pendingRequest, bool) {
	select {
	case <-c.stopCh:
		c.failQueued()
		return pendingRequest{}, false
	default:
	}
	c.drainIncoming()
	if req, ok := c.popPending(true); ok {
		req.enterBatch()
		c.observeQueueDepth()
		return req, true
	}

	select {
	case <-c.stopCh:
		c.failQueued()
		return pendingRequest{}, false
	case req := <-c.requests:
		c.enqueuePending(req)
		c.drainIncoming()
		req, ok := c.popPending(true)
		if !ok {
			return pendingRequest{}, false
		}
		req.enterBatch()
		c.observeQueueDepth()
		return req, true
	}
}

func (c *Coordinator) flushWindowFor(now time.Time) time.Duration {
	window := c.cfg.FlushWindow
	if c.cfg.AdaptiveBurstFlushWindow > c.cfg.FlushWindow &&
		!c.lastCommitFinishedAt.IsZero() &&
		now.Sub(c.lastCommitFinishedAt) <= c.cfg.AdaptiveBurstIdleWindow {
		window = c.cfg.AdaptiveBurstFlushWindow
	}
	if window > 0 && c.commitGate != nil {
		if rem, ok := c.commitGate.remainingPostSyncCollectWindow(now); ok && rem < window {
			return rem
		}
	}
	return window
}

func (c *Coordinator) collect(first pendingRequest) requestBatch {
	return c.collectAt(first, time.Now())
}

func (c *Coordinator) collectAt(first pendingRequest, now time.Time) requestBatch {
	batch := requestBatch{requests: append(c.collectBuf[:0], first)}
	if c.limitReached(batch) {
		return batch
	}

	window := c.flushWindowFor(now)
	if window <= 0 {
		for {
			if c.stopped() {
				batch.closed = true
				return batch
			}
			c.drainIncoming()
			req, ok := c.popPending(false)
			if !ok {
				return batch
			}
			if c.wouldExceed(batch, req) {
				c.requeueFront(req)
				return batch
			}
			req.enterBatch()
			batch.requests = append(batch.requests, req)
			if c.limitReached(batch) {
				return batch
			}
		}
	}

	timer := c.flushTimer
	if timer == nil {
		timer = time.NewTimer(window)
		c.flushTimer = timer
	} else {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(window)
	}
	stopFlush := func() {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}
	for {
		select {
		case <-timer.C:
			return c.coalesceWhileSiblingInFlight(batch, now, window, timer, stopFlush)
		case <-c.stopCh:
			stopFlush()
			batch.closed = true
			return batch
		default:
		}
		c.drainIncoming()
		if req, ok := c.popPending(false); ok {
			if c.wouldExceed(batch, req) {
				stopFlush()
				c.requeueFront(req)
				return batch
			}
			req.enterBatch()
			batch.requests = append(batch.requests, req)
			if c.limitReached(batch) {
				stopFlush()
				return batch
			}
			continue
		}
		select {
		case req := <-c.requests:
			c.enqueuePending(req)
		case <-timer.C:
			return c.coalesceWhileSiblingInFlight(batch, now, window, timer, stopFlush)
		case <-c.stopCh:
			stopFlush()
			batch.closed = true
			return batch
		}
	}
}

func (c *Coordinator) coalesceWhileSiblingInFlight(
	batch requestBatch,
	collectStarted time.Time,
	baseWindow time.Duration,
	timer *time.Timer,
	stopFlush func(),
) requestBatch {
	batch = c.collectQueuedSnapshot(batch)
	if batch.closed || c.limitReached(batch) || c.commitGate == nil || c.inFlightCoalesceWindow <= baseWindow {
		return batch
	}
	now := time.Now()
	inFlightDone, ceiling, active := c.commitGate.waitState(now, c.inFlightCoalesceWindow)
	if !active || ceiling <= baseWindow {
		return batch
	}
	remaining := ceiling - now.Sub(collectStarted)
	if remaining <= 0 {
		return batch
	}
	timer.Reset(remaining)
	for {
		select {
		case <-inFlightDone:
			stopFlush()
			return c.collectQueuedSnapshot(batch)
		case <-timer.C:
			return c.collectQueuedSnapshot(batch)
		case <-c.stopCh:
			stopFlush()
			batch.closed = true
			return batch
		default:
		}
		c.drainIncoming()
		if req, ok := c.popPending(false); ok {
			if c.wouldExceed(batch, req) {
				stopFlush()
				c.requeueFront(req)
				return batch
			}
			req.enterBatch()
			batch.requests = append(batch.requests, req)
			if c.limitReached(batch) {
				stopFlush()
				return batch
			}
			continue
		}
		select {
		case req := <-c.requests:
			c.enqueuePending(req)
		case <-inFlightDone:
			stopFlush()
			return c.collectQueuedSnapshot(batch)
		case <-timer.C:
			return c.collectQueuedSnapshot(batch)
		case <-c.stopCh:
			stopFlush()
			batch.closed = true
			return batch
		}
	}
}

// collectQueuedSnapshot admits only the queue observed after the wait window.
// Releasing credits may admit new submissions; those stay in intake for the
// next cohort, so arrivals cannot prolong this drain even without size limits.
func (c *Coordinator) collectQueuedSnapshot(batch requestBatch) requestBatch {
	if c.stopped() {
		batch.closed = true
		return batch
	}
	incoming := len(c.requests)
	for i := 0; i < incoming; i++ {
		c.enqueuePending(<-c.requests)
	}
	c.mu.Lock()
	remaining := len(c.pendingHigh) + len(c.pendingNormal)
	c.mu.Unlock()
	for i := 0; i < remaining; i++ {
		if c.stopped() {
			batch.closed = true
			return batch
		}
		req, ok := c.popPending(false)
		if !ok {
			return batch
		}
		if c.wouldExceed(batch, req) {
			c.requeueFront(req)
			return batch
		}
		req.enterBatch()
		batch.requests = append(batch.requests, req)
		if c.limitReached(batch) {
			return batch
		}
	}
	return batch
}

func (c *Coordinator) commit(reqs requestBatch, collectDuration time.Duration) {
	requests, records, bytes := reqs.stats()
	if reqs.closed {
		c.observeBatch(BatchEvent{
			Requests:        requests,
			Records:         records,
			Bytes:           bytes,
			CollectDuration: collectDuration,
			TotalDuration:   collectDuration,
			Err:             ErrClosed,
		})
		reqs.completeAll(SubmitResult{Outcome: OutcomeDefinitelyNotCommitted, Err: ErrClosed})
		return
	}
	cohortRef := reqs.beginCohort()
	reqs.traceStage(rpctrace.StageCommitBuild, rpctrace.ResultOK)
	batch := c.reusableBatch
	c.reusableBatch = nil
	if batch == nil || batch.IsClosed() {
		batch = c.db.NewBatch()
	}
	batch.MarkTracked()
	recycleBatch := false
	defer func() {
		if recycleBatch && !batch.IsClosed() && c.reusableBatch == nil && batch.Reset() == nil {
			c.reusableBatch = batch
			return
		}
		_ = batch.Close()
	}()
	buildStarted := time.Now()
	reqs.phaseStart(rpctrace.CommitPhaseBuild, buildStarted)
	for index, req := range reqs.requests {
		if err := req.Build(batch); err != nil {
			buildEnded := time.Now()
			buildDuration := buildEnded.Sub(buildStarted)
			reqs.phaseEnd(rpctrace.CommitPhaseBuild, buildEnded)
			for position, candidate := range reqs.requests {
				rebuilding := position != index && candidate.RebuildOnGroupAbort && len(reqs.requests) > 1
				candidate.trace.physicalEnd(buildEnded, buildDuration, engine.NativeCommitStats{}, OutcomeDefinitelyNotCommitted, !rebuilding)
			}
			reqs.finishTrace(commitTraceResult(err))
			c.observeBatch(BatchEvent{
				CohortRef:       cohortRef,
				Requests:        requests,
				Records:         records,
				Bytes:           bytes,
				CollectDuration: collectDuration,
				BuildDuration:   buildDuration,
				TotalDuration:   collectDuration + buildDuration,
				Err:             err,
			})
			// Discard every staged write before rebuilding any independent
			// request. A logical rejection must never be attributed to a
			// different request that opted into isolated reconstruction.
			_ = batch.Close()
			for position, candidate := range reqs.requests {
				if position != index && candidate.RebuildOnGroupAbort && len(reqs.requests) > 1 {
					c.commit(requestBatch{requests: []pendingRequest{candidate}, closed: c.stopped()}, 0)
				} else {
					candidate.complete(SubmitResult{Outcome: OutcomeDefinitelyNotCommitted, Err: err})
				}
			}
			return
		}
	}
	buildEnded := time.Now()
	buildDuration := buildEnded.Sub(buildStarted)
	reqs.phaseEnd(rpctrace.CommitPhaseBuild, buildEnded)
	c.mu.Lock()
	commitFunc := c.commitFunc
	c.mu.Unlock()
	commitStarted := time.Now()
	reqs.phaseStart(rpctrace.CommitPhaseDurable, commitStarted)
	reqs.traceStage(rpctrace.StageCommitDurable, rpctrace.ResultOK)
	gateEnded := false
	c.commitGate.begin()
	defer func() {
		if !gateEnded {
			c.commitGate.end(time.Now(), 0)
		}
	}()
	commitErr := commitFunc(batch)
	commitEnded := time.Now()
	commitDuration := commitEnded.Sub(commitStarted)
	gateEnded = true
	c.commitGate.end(commitEnded, commitDuration)
	if commitErr != nil {
		err := commitErr
		reqs.phaseEnd(rpctrace.CommitPhaseDurable, commitEnded)
		native := batch.CommitStats()
		reqs.physicalEnd(commitEnded, buildDuration+commitDuration, native, OutcomeUnknown)
		reqs.finishTrace(commitTraceResult(err))
		c.observeBatch(BatchEvent{
			CohortRef:       cohortRef,
			Requests:        requests,
			Records:         records,
			Bytes:           bytes,
			CollectDuration: collectDuration,
			BuildDuration:   buildDuration,
			CommitDuration:  commitDuration,
			Native:          native,
			TotalDuration:   collectDuration + buildDuration + commitDuration,
			Err:             err,
		})
		_ = batch.Close()
		reqs.completeAll(SubmitResult{Outcome: OutcomeUnknown, Err: err})
		return
	}
	reqs.phaseEnd(rpctrace.CommitPhaseDurable, commitEnded)
	native := batch.CommitStats()
	recycleBatch = true
	reqs.traceStage(rpctrace.StageCommitPublish, rpctrace.ResultOK)
	publishStarted := time.Now()
	reqs.phaseStart(rpctrace.CommitPhasePublish, publishStarted)
	var publishErr error
	var publishResultsStack [32]error
	var publishResults []error
	if len(reqs.requests) <= len(publishResultsStack) {
		publishResults = publishResultsStack[:len(reqs.requests)]
	} else {
		publishResults = make([]error, len(reqs.requests))
	}
	for i, req := range reqs.requests {
		if req.Publish != nil {
			if err := req.Publish(); err != nil {
				if publishErr == nil {
					publishErr = err
				}
				publishResults[i] = err
			}
		}
	}
	publishEnded := time.Now()
	publishDuration := publishEnded.Sub(publishStarted)
	reqs.phaseEnd(rpctrace.CommitPhasePublish, publishEnded)
	reqs.physicalEnd(publishEnded, buildDuration+commitDuration+publishDuration, native, OutcomeCommitted)
	// Publication spans cover every group callback, excluding the later Finalize
	// resource release and observer callbacks; their results stay request-aligned.
	for i, req := range reqs.requests {
		req.trace.finish(commitTraceResult(publishResults[i]))
	}
	c.observeBatch(BatchEvent{
		CohortRef:       cohortRef,
		Requests:        requests,
		Records:         records,
		Bytes:           bytes,
		CollectDuration: collectDuration,
		BuildDuration:   buildDuration,
		CommitDuration:  commitDuration,
		PublishDuration: publishDuration,
		Native:          native,
		TotalDuration:   collectDuration + buildDuration + commitDuration + publishDuration,
		Err:             publishErr,
	})
	for i, req := range reqs.requests {
		req.complete(SubmitResult{Outcome: OutcomeCommitted, Err: publishResults[i]})
	}
}

func (c *Coordinator) enqueuePending(req pendingRequest) {
	c.mu.Lock()
	if req.Lane.Priority == PriorityHigh {
		c.pendingHigh = append(c.pendingHigh, req)
	} else {
		c.pendingNormal = append(c.pendingNormal, req)
	}
	c.mu.Unlock()
}

func (c *Coordinator) requeueFront(req pendingRequest) {
	c.mu.Lock()
	if req.Lane.Priority == PriorityHigh {
		c.pendingHigh = append(c.pendingHigh, pendingRequest{})
		copy(c.pendingHigh[1:], c.pendingHigh[:len(c.pendingHigh)-1])
		c.pendingHigh[0] = req
	} else {
		c.pendingNormal = append(c.pendingNormal, pendingRequest{})
		copy(c.pendingNormal[1:], c.pendingNormal[:len(c.pendingNormal)-1])
		c.pendingNormal[0] = req
	}
	c.mu.Unlock()
}

func (c *Coordinator) drainIncoming() {
	for {
		select {
		case req := <-c.requests:
			c.enqueuePending(req)
		default:
			return
		}
	}
}

func (c *Coordinator) popPending(fair bool) (pendingRequest, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	preferHigh := len(c.pendingHigh) > 0
	if fair && len(c.pendingNormal) > 0 && c.consecutiveHigh >= maxConsecutiveHigh {
		preferHigh = false
	}
	if preferHigh {
		req := c.pendingHigh[0]
		copy(c.pendingHigh, c.pendingHigh[1:])
		c.pendingHigh[len(c.pendingHigh)-1] = pendingRequest{}
		c.pendingHigh = c.pendingHigh[:len(c.pendingHigh)-1]
		if fair {
			c.consecutiveHigh++
		}
		return req, true
	}
	if len(c.pendingNormal) > 0 {
		req := c.pendingNormal[0]
		copy(c.pendingNormal, c.pendingNormal[1:])
		c.pendingNormal[len(c.pendingNormal)-1] = pendingRequest{}
		c.pendingNormal = c.pendingNormal[:len(c.pendingNormal)-1]
		if fair {
			c.consecutiveHigh = 0
		}
		return req, true
	}
	return pendingRequest{}, false
}

func (c *Coordinator) stopped() bool {
	select {
	case <-c.stopCh:
		return true
	default:
		return false
	}
}

func (c *Coordinator) failQueued() {
	c.mu.Lock()
	pending := append([]pendingRequest(nil), c.pendingHigh...)
	pending = append(pending, c.pendingNormal...)
	c.pendingHigh = nil
	c.pendingNormal = nil
	c.mu.Unlock()
	for _, req := range pending {
		req.complete(SubmitResult{Outcome: OutcomeDefinitelyNotCommitted, Err: ErrClosed})
	}
	for {
		select {
		case req := <-c.requests:
			req.complete(SubmitResult{Outcome: OutcomeDefinitelyNotCommitted, Err: ErrClosed})
		default:
			c.observeQueueDepth()
			return
		}
	}
}

func (c *Coordinator) observeQueueDepth() {
	if c == nil || c.cfg.Observer == nil {
		return
	}
	c.queueObservationMu.Lock()
	defer c.queueObservationMu.Unlock()
	c.cfg.Observer.SetQueueDepth(len(c.queueSlots))
}

func (c *Coordinator) observeBatch(event BatchEvent) {
	if c == nil || c.cfg.Observer == nil {
		return
	}
	c.cfg.Observer.ObserveBatch(event)
}

func (c *Coordinator) observeRequest(event RequestEvent) {
	if c == nil || c.cfg.Observer == nil {
		return
	}
	observer, ok := c.cfg.Observer.(RequestObserver)
	if !ok {
		return
	}
	observer.ObserveRequest(event)
}

func (c *Coordinator) wouldExceed(batch requestBatch, req pendingRequest) bool {
	requests, records, bytes := batch.stats()
	return (c.cfg.MaxRequests > 0 && requests+1 > c.cfg.MaxRequests) ||
		(c.cfg.MaxRecords > 0 && records+req.Records > c.cfg.MaxRecords) ||
		(c.cfg.MaxBytes > 0 && bytes+req.Bytes > c.cfg.MaxBytes)
}

func (c *Coordinator) limitReached(batch requestBatch) bool {
	requests, records, bytes := batch.stats()
	return (c.cfg.MaxRequests > 0 && requests >= c.cfg.MaxRequests) ||
		(c.cfg.MaxRecords > 0 && records >= c.cfg.MaxRecords) ||
		(c.cfg.MaxBytes > 0 && bytes >= c.cfg.MaxBytes)
}

func effectiveConfig(cfg Config) Config {
	if cfg.FlushWindow == 0 {
		cfg.FlushWindow = defaultFlushWindow
	}
	if cfg.AdaptiveBurstFlushWindow > 0 && cfg.AdaptiveBurstIdleWindow <= 0 {
		cfg.AdaptiveBurstIdleWindow = defaultAdaptiveBurstIdleWindow
	}
	if cfg.QueueSize <= 0 {
		cfg.QueueSize = defaultQueueSize
	}
	if cfg.Shards <= 0 {
		cfg.Shards = 1
	}
	return cfg
}

func (c *Coordinator) isSharded() bool {
	return c != nil && len(c.shards) > 0
}

func (c *Coordinator) shardFor(partition string) *Coordinator {
	if !c.isSharded() {
		return c
	}
	index := partitionShard(partition, len(c.shards))
	return c.shards[index].coordinator
}

func partitionShard(partition string, shards int) int {
	if shards <= 1 {
		return 0
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(partition))
	return int(h.Sum32() % uint32(shards))
}

type shardedObserver struct {
	observer      Observer
	mu            sync.Mutex
	depths        []int
	publicationMu sync.Mutex
}

type shardObserver struct {
	parent *shardedObserver
	index  int
}

func newShardedObserver(observer Observer, shards int) *shardedObserver {
	if observer == nil || shards <= 1 {
		return nil
	}
	return &shardedObserver{observer: observer, depths: make([]int, shards)}
}

func (o *shardedObserver) shard(index int) shardObserver {
	return shardObserver{parent: o, index: index}
}

func (o shardObserver) SetQueueDepth(depth int) {
	if o.parent == nil || o.parent.observer == nil {
		return
	}
	o.parent.mu.Lock()
	if o.index >= 0 && o.index < len(o.parent.depths) {
		o.parent.depths[o.index] = depth
	}
	o.parent.mu.Unlock()

	// Serialize absolute aggregate publications, then refresh the total after
	// acquiring the publication lock. A delayed shard callback must publish the
	// newest aggregate rather than overwrite a later zero with a stale total.
	o.parent.publicationMu.Lock()
	defer o.parent.publicationMu.Unlock()
	o.parent.mu.Lock()
	total := 0
	for _, value := range o.parent.depths {
		total += value
	}
	o.parent.mu.Unlock()
	o.parent.observer.SetQueueDepth(total)
}

func (o shardObserver) ObserveBatch(event BatchEvent) {
	if o.parent == nil || o.parent.observer == nil {
		return
	}
	o.parent.observer.ObserveBatch(event)
}

func (o shardObserver) ObserveRequest(event RequestEvent) {
	if o.parent == nil || o.parent.observer == nil {
		return
	}
	observer, ok := o.parent.observer.(RequestObserver)
	if !ok {
		return
	}
	observer.ObserveRequest(event)
}
