package delivery

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	channelappendcontract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

const (
	defaultRuntimeQueueSize       = 1024
	defaultRuntimeWorkers         = 1
	defaultRuntimePlanTimeout     = 5 * time.Second
	defaultRuntimePlanRecipients  = 512
	defaultRuntimePushBatchSize   = 256
	defaultRuntimeOwnerWorkers    = 4
	defaultRuntimeRetryAttempts   = 3
	defaultRuntimeRetryBackoff    = 5 * time.Millisecond
	defaultRuntimeRetryMaxBackoff = 100 * time.Millisecond
	runtimeAckExpiryInterval      = time.Second

	inlineOwnerBuckets       = 8
	inlineOfflineDedupLimit  = 512
	inlineOfflineDedupSlots  = 1024
	inlineOwnerPushDupLimit  = 256
	inlineOwnerPushDupSlots  = 512
	maxPooledOwnerPushRoutes = 512
	maxPooledPlanResults     = 1024
	maxPooledPlanRoutes      = 2048
	maxPooledPlanScratchFree = 256
	deliveryScratchFreelist  = 32
)

func nextDeliveryPow2Cap(want, minCap, maxCap int) int {
	if want <= 0 {
		return 0
	}
	if want > maxCap {
		return want
	}
	n := minCap
	if n < 1 {
		n = 1
	}
	for n < want {
		n *= 2
	}
	if n > maxCap {
		return maxCap
	}
	return n
}

type ownerRouteBucket struct {
	nodeID uint64
	count  int
	offset int
}

type planProcessScratch struct {
	results        []TargetPresenceResult
	presenceRoutes []onlinedelivery.Route
	ownerRoutes    []onlinedelivery.Route
	owners         []ownerRouteBucket
	offlineUIDs    []string
}

func resetPlanProcessScratch(s *planProcessScratch) {
	if cap(s.results) > maxPooledPlanResults {
		s.results = nil
	} else {
		clear(s.results)
		s.results = s.results[:0]
	}
	if cap(s.presenceRoutes) > maxPooledPlanRoutes {
		s.presenceRoutes = nil
	} else {
		clear(s.presenceRoutes)
		s.presenceRoutes = s.presenceRoutes[:0]
	}
	if cap(s.ownerRoutes) > maxPooledPlanRoutes {
		s.ownerRoutes = nil
	} else {
		clear(s.ownerRoutes)
		s.ownerRoutes = s.ownerRoutes[:0]
	}
	if cap(s.owners) > maxPooledPlanResults {
		s.owners = nil
	} else {
		clear(s.owners)
		s.owners = s.owners[:0]
	}
	if cap(s.offlineUIDs) > maxPooledPlanResults {
		s.offlineUIDs = nil
	} else {
		clear(s.offlineUIDs)
		s.offlineUIDs = s.offlineUIDs[:0]
	}
}

func (r *Runtime) borrowPlanProcessScratch() *planProcessScratch {
	if r != nil {
		r.planScratchMu.Lock()
		if n := len(r.planScratchFree); n > 0 {
			s := r.planScratchFree[n-1]
			r.planScratchFree[n-1] = nil
			r.planScratchFree = r.planScratchFree[:n-1]
			r.planScratchMu.Unlock()
			return s
		}
		r.planScratchMu.Unlock()
	}
	return &planProcessScratch{}
}

func (r *Runtime) releasePlanProcessScratch(s *planProcessScratch) {
	if s == nil {
		return
	}
	resetPlanProcessScratch(s)
	if r == nil {
		return
	}
	r.planScratchMu.Lock()
	if len(r.planScratchFree) < maxPooledPlanScratchFree {
		r.planScratchFree = append(r.planScratchFree, s)
	}
	r.planScratchMu.Unlock()
}

var offlineDedupFreelist struct {
	mu    sync.Mutex
	items [deliveryScratchFreelist]*offlineDedupScratch
	count int
}

func acquireOfflineDedupScratch() *offlineDedupScratch {
	offlineDedupFreelist.mu.Lock()
	if offlineDedupFreelist.count > 0 {
		offlineDedupFreelist.count--
		s := offlineDedupFreelist.items[offlineDedupFreelist.count]
		offlineDedupFreelist.items[offlineDedupFreelist.count] = nil
		offlineDedupFreelist.mu.Unlock()
		return s
	}
	offlineDedupFreelist.mu.Unlock()
	return offlineDedupPool.Get().(*offlineDedupScratch)
}

func putOfflineDedupScratch(s *offlineDedupScratch) {
	if s == nil {
		return
	}
	s.reset()
	offlineDedupFreelist.mu.Lock()
	if offlineDedupFreelist.count < deliveryScratchFreelist {
		offlineDedupFreelist.items[offlineDedupFreelist.count] = s
		offlineDedupFreelist.count++
		offlineDedupFreelist.mu.Unlock()
		return
	}
	offlineDedupFreelist.mu.Unlock()
	offlineDedupPool.Put(s)
}

type offlineDedupScratch struct {
	hashes   [inlineOfflineDedupSlots]uint64
	slots    [inlineOfflineDedupSlots]uint16
	used     []uint16
	overflow map[string]struct{}
}

var offlineDedupPool = sync.Pool{
	New: func() any {
		return &offlineDedupScratch{used: make([]uint16, 0, 64)}
	},
}

func (s *offlineDedupScratch) reset() {
	for _, pos := range s.used {
		s.slots[pos] = 0
	}
	s.used = s.used[:0]
	if s.overflow != nil {
		clear(s.overflow)
		s.overflow = nil
	}
}

func (s *offlineDedupScratch) add(uid string, offline []string) bool {
	if s.overflow != nil {
		if _, exists := s.overflow[uid]; exists {
			return false
		}
		s.overflow[uid] = struct{}{}
		return true
	}
	if len(offline) >= inlineOfflineDedupLimit {
		overflow := make(map[string]struct{}, len(offline)+16)
		for _, existing := range offline {
			overflow[existing] = struct{}{}
		}
		s.overflow = overflow
		if _, exists := overflow[uid]; exists {
			return false
		}
		overflow[uid] = struct{}{}
		return true
	}
	hash := hashDeliveryString64(uid)
	pos := uint16(hash & (inlineOfflineDedupSlots - 1))
	for {
		entry := s.slots[pos]
		if entry == 0 {
			s.hashes[pos] = hash
			s.slots[pos] = uint16(len(offline) + 1)
			s.used = append(s.used, pos)
			return true
		}
		if s.hashes[pos] == hash && offline[entry-1] == uid {
			return false
		}
		pos = (pos + 1) & (inlineOfflineDedupSlots - 1)
	}
}

type ownerPushScratch struct {
	pendings        []PendingRecvAck
	duplicates      []bool
	acceptedIndexes []int
	tokens          []AckBindToken
	dupSlots        [inlineOwnerPushDupSlots]uint16
	dupUsed         []uint16
}

var ownerPushScratchPool = sync.Pool{
	New: func() any {
		return &ownerPushScratch{
			dupUsed: make([]uint16, 0, 64),
		}
	},
}

var ownerPushScratchFreelist struct {
	mu    sync.Mutex
	items [deliveryScratchFreelist]*ownerPushScratch
	count int
}

func getOwnerPushScratch(n int) *ownerPushScratch {
	var s *ownerPushScratch
	ownerPushScratchFreelist.mu.Lock()
	if ownerPushScratchFreelist.count > 0 {
		ownerPushScratchFreelist.count--
		s = ownerPushScratchFreelist.items[ownerPushScratchFreelist.count]
		ownerPushScratchFreelist.items[ownerPushScratchFreelist.count] = nil
	}
	ownerPushScratchFreelist.mu.Unlock()
	if s == nil {
		s = ownerPushScratchPool.Get().(*ownerPushScratch)
	}
	if cap(s.pendings) < n {
		allocCap := nextDeliveryPow2Cap(n, 16, maxPooledOwnerPushRoutes)
		s.pendings = make([]PendingRecvAck, n, allocCap)
	} else {
		s.pendings = s.pendings[:n]
	}
	if cap(s.duplicates) < n {
		allocCap := nextDeliveryPow2Cap(n, 16, maxPooledOwnerPushRoutes)
		s.duplicates = make([]bool, n, allocCap)
	} else {
		s.duplicates = s.duplicates[:n]
	}
	if cap(s.tokens) < n {
		allocCap := nextDeliveryPow2Cap(n, 16, maxPooledOwnerPushRoutes)
		s.tokens = make([]AckBindToken, n, allocCap)
	} else {
		s.tokens = s.tokens[:n]
	}
	if cap(s.acceptedIndexes) < n {
		allocCap := nextDeliveryPow2Cap(n, 16, maxPooledOwnerPushRoutes)
		s.acceptedIndexes = make([]int, 0, allocCap)
	} else {
		s.acceptedIndexes = s.acceptedIndexes[:0]
	}
	return s
}

func putOwnerPushScratch(s *ownerPushScratch) {
	if s == nil {
		return
	}
	for _, pos := range s.dupUsed {
		s.dupSlots[pos] = 0
	}
	s.dupUsed = s.dupUsed[:0]
	if cap(s.pendings) > maxPooledOwnerPushRoutes {
		s.pendings = nil
		s.duplicates = nil
		s.acceptedIndexes = nil
		s.tokens = nil
	} else {
		clear(s.pendings)
		clear(s.duplicates)
		clear(s.tokens)
		s.pendings = s.pendings[:0]
		s.duplicates = s.duplicates[:0]
		s.acceptedIndexes = s.acceptedIndexes[:0]
		s.tokens = s.tokens[:0]
	}
	ownerPushScratchFreelist.mu.Lock()
	if ownerPushScratchFreelist.count < deliveryScratchFreelist {
		ownerPushScratchFreelist.items[ownerPushScratchFreelist.count] = s
		ownerPushScratchFreelist.count++
		ownerPushScratchFreelist.mu.Unlock()
		return
	}
	ownerPushScratchFreelist.mu.Unlock()
	ownerPushScratchPool.Put(s)
}

func (s *ownerPushScratch) markDuplicate(index int, uid string, sessionID uint64, pendings []PendingRecvAck) bool {
	hash := hashDeliverySessionUID64(sessionID, uid)
	pos := uint16(hash & (inlineOwnerPushDupSlots - 1))
	for {
		entry := s.dupSlots[pos]
		if entry == 0 {
			s.dupSlots[pos] = uint16(index + 1)
			s.dupUsed = append(s.dupUsed, pos)
			return false
		}
		existing := pendings[entry-1]
		if existing.SessionID == sessionID && existing.UID == uid {
			return true
		}
		pos = (pos + 1) & (inlineOwnerPushDupSlots - 1)
	}
}

func hashDeliveryString64(value string) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	hash := uint64(offset64)
	for i := 0; i < len(value); i++ {
		hash ^= uint64(value[i])
		hash *= prime64
	}
	return hash
}

func hashDeliverySessionUID64(sessionID uint64, uid string) uint64 {
	const prime64 = 1099511628211
	hash := hashDeliveryString64(uid)
	hash ^= sessionID
	hash *= prime64
	return hash ^ (hash >> 32)
}

var (
	// ErrRuntimeClosed reports that Online Delivery is not accepting work.
	ErrRuntimeClosed = errors.New("internal/runtime/delivery: runtime closed")
	// ErrInvalidPlan reports an unusable Recipient Delivery Plan.
	ErrInvalidPlan = errors.New("internal/runtime/delivery: invalid recipient delivery plan")
	// ErrPlanTooLarge reports a plan exceeding the configured recipient bound.
	ErrPlanTooLarge = errors.New("internal/runtime/delivery: recipient delivery plan too large")
	// ErrPresenceResultMissing reports an unaligned exact-target presence result.
	ErrPresenceResultMissing = errors.New("internal/runtime/delivery: target presence result missing")
	// ErrPresenceResolverUnavailable reports plan execution without a presence adapter.
	ErrPresenceResolverUnavailable = errors.New("internal/runtime/delivery: presence resolver unavailable")
	// ErrOwnerPushNotLocal reports an owner-local push addressed to another node.
	ErrOwnerPushNotLocal = errors.New("internal/runtime/delivery: owner push is not local")
	// ErrOwnerPushRetryExhausted reports routes still retryable after the final attempt.
	ErrOwnerPushRetryExhausted = errors.New("internal/runtime/delivery: owner push retry exhausted")
	// ErrOwnerPushPanic reports a recovered owner adapter panic.
	ErrOwnerPushPanic = errors.New("internal/runtime/delivery: owner push panic")
	// ErrPlanPanic reports an isolated unexpected plan-processing panic.
	ErrPlanPanic = errors.New("internal/runtime/delivery: plan processing panic")
	// ErrSessionWriterUnavailable reports owner-local execution without a session adapter.
	ErrSessionWriterUnavailable = errors.New("internal/runtime/delivery: local session writer unavailable")
)

type runtimeState uint8

const (
	runtimeClosed runtimeState = iota
	runtimeOpen
	runtimeClosing
)

// RuntimeOptions configures the authoritative Online Delivery runtime.
type RuntimeOptions struct {
	// LocalNodeID identifies the owner node executed in process.
	LocalNodeID uint64
	// Presence resolves exact recipient-authority target groups.
	Presence PlanPresenceResolver
	// RemoteOwnerPusher forwards grouped routes to non-local owner nodes.
	RemoteOwnerPusher RemoteOwnerPusher
	// SessionWriter performs final exact owner-local session writes.
	SessionWriter LocalSessionWriter
	// OfflineRecipientsObserver receives durable-only offline batches.
	OfflineRecipientsObserver OfflineRecipientsObserver
	// QueueSize bounds accepted Recipient Delivery Plans.
	QueueSize int
	// Workers bounds concurrent plans across independently ordered Channels.
	Workers int
	// PlanTimeout bounds one accepted plan's total processing time.
	PlanTimeout time.Duration
	// MaxPlanRecipients rejects plans above this recipient count.
	MaxPlanRecipients int
	// OwnerPushBatchSize bounds routes in one owner-node push.
	OwnerPushBatchSize int
	// OwnerConcurrency bounds concurrent distinct-owner processing per plan.
	OwnerConcurrency int
	// RetryMaxAttempts bounds attempts for retryable exact routes.
	RetryMaxAttempts int
	// RetryInitialBackoff is the first retry delay.
	RetryInitialBackoff time.Duration
	// RetryMaxBackoff caps exponential retry delay.
	RetryMaxBackoff time.Duration
	// PendingAckTTL expires stale owner-local feedback state during push activity.
	PendingAckTTL time.Duration
	// Acks optionally supplies the owner-local tracker.
	Acks *AckTracker
	// AckObserver receives exact pending-count changes.
	AckObserver AckObserver
	// AckBatchObserver receives aggregate reservation transaction stages.
	AckBatchObserver AckBatchObserver
	// Observer receives plan, pressure, and owner-push observations.
	Observer RuntimeObserver
	// Goroutines tracks long-lived runtime tasks.
	Goroutines *goruntimeregistry.Registry
}

// Runtime owns plan processing, owner-local writes, retry, and pending ACK state.
type Runtime struct {
	// localNodeID selects the owner-local execution path.
	localNodeID uint64
	// presence resolves already-fenced recipient target groups.
	presence PlanPresenceResolver
	// remoteOwnerPusher transports exact owner groups to peer runtimes.
	remoteOwnerPusher RemoteOwnerPusher
	// sessionWriter owns final exact-session validation and physical writes.
	sessionWriter LocalSessionWriter
	// offlineRecipientsObserver receives durable-only auxiliary effects.
	offlineRecipientsObserver OfflineRecipientsObserver
	// queue is the globally bounded, per-Channel ordered ownership-transfer module.
	queue *orderedPlanQueue
	// workers bounds simultaneous plans across distinct Channels.
	workers int
	// planTimeout bounds the complete processing lifetime of one accepted plan.
	planTimeout time.Duration
	// maxPlanRecipients rejects plans larger than channel append's packing bound.
	maxPlanRecipients int
	// ownerPushBatchSize bounds one owner command.
	ownerPushBatchSize int
	// ownerConcurrency bounds distinct owners executing for one plan.
	ownerConcurrency int
	// retryMaxAttempts bounds exact-route owner push attempts.
	retryMaxAttempts int
	// retryInitialBackoff is the first inline narrowed-retry delay.
	retryInitialBackoff time.Duration
	// retryMaxBackoff caps inline narrowed-retry delay.
	retryMaxBackoff time.Duration
	// pendingAckTTL bounds committed pending feedback state.
	pendingAckTTL time.Duration
	// acks owns sharded owner-local pending feedback identities.
	acks *AckTracker
	// ackObserver receives serialized identity-count mutations.
	ackObserver AckObserver
	// ackBatchObserver receives aggregate reservation transaction stages.
	ackBatchObserver AckBatchObserver
	// observer receives bounded plan and owner-push outcomes.
	observer RuntimeObserver
	// goroutines accounts all runtime lifecycle and bounded burst tasks.
	goroutines *goruntimeregistry.Registry

	// mu protects lifecycle generation state and admission wait-group gates.
	mu sync.Mutex
	// state prevents overlap between runtime generations.
	state runtimeState
	// acceptDone closes before shutdown waits for in-flight admission senders.
	acceptDone chan struct{}
	// stopReady closes only after new work and external owner pushes quiesce.
	stopReady chan struct{}
	// runCancel cancels accepted plan processing for the current generation.
	runCancel context.CancelFunc
	// done closes after every current-generation plan worker exits.
	done chan struct{}
	// quiescing keeps the generation's ACK tracker intact until every accepted
	// RECVACK clears. It distinguishes terminal evidence drain from ordinary
	// Stop, which finalizes and resets transient state.
	quiescing bool
	// quiesceDone closes only after accepted plans, owner pushes, and pending
	// owner-local RECVACK identities have all reached their terminal cut.
	quiesceDone chan struct{}
	// quiesceOnce starts the detached terminal drain once for this generation.
	quiesceOnce sync.Once
	// admissionSenders accounts calls that passed the lifecycle admission gate.
	admissionSenders sync.WaitGroup
	// ownerPushes accounts synchronous RPC owner pushes during shutdown.
	ownerPushes sync.WaitGroup
	// activeGates tracks live admissionSenders + ownerPushes so an idle Stop
	// can finalize synchronously without spawning a lifecycle waiter goroutine.
	activeGates atomic.Int64
	// workerGen coordinates on-demand plan workers for the current generation.
	workerGen *deliveryWorkerGen
	// ackMu serializes tracker mutation observations with recipient feedback.
	ackMu sync.Mutex
	// inflight publishes the number of executing plan workers.
	inflight atomic.Int64
	// pressureMu serializes pressure callbacks from concurrent workers.
	pressureMu sync.Mutex
	// pendingAckExpiryNext rate-limits opportunistic TTL scans.
	pendingAckExpiryNext atomic.Int64
	// planDeadlines recycles per-plan timeout timers scoped to this Runtime.
	planDeadlines planDeadlinePool
	// planScratchMu guards the bounded GC-surviving processPlan scratch freelist.
	planScratchMu   sync.Mutex
	planScratchFree []*planProcessScratch
	// ownerPushHelpers reuses bounded pre-labeled helper goroutines for multi-
	// owner plan fanout within the current Start/Stop generation.
	ownerPushHelpers atomic.Pointer[ownerPushWorkerPool]
}

// NewRuntime creates one Online Delivery implementation.
func NewRuntime(opts RuntimeOptions) *Runtime {
	queueSize := boundedRuntimePositive(opts.QueueSize, defaultRuntimeQueueSize)
	workers := boundedRuntimePositive(opts.Workers, defaultRuntimeWorkers)
	planTimeout := opts.PlanTimeout
	if planTimeout <= 0 {
		planTimeout = defaultRuntimePlanTimeout
	}
	maxPlanRecipients := boundedRuntimePositive(opts.MaxPlanRecipients, defaultRuntimePlanRecipients)
	ownerPushBatchSize := boundedRuntimePositive(opts.OwnerPushBatchSize, defaultRuntimePushBatchSize)
	ownerConcurrency := boundedRuntimePositive(opts.OwnerConcurrency, defaultRuntimeOwnerWorkers)
	retryMaxAttempts := boundedRuntimePositive(opts.RetryMaxAttempts, defaultRuntimeRetryAttempts)
	retryInitialBackoff := opts.RetryInitialBackoff
	if retryInitialBackoff <= 0 {
		retryInitialBackoff = defaultRuntimeRetryBackoff
	}
	retryMaxBackoff := opts.RetryMaxBackoff
	if retryMaxBackoff <= 0 {
		retryMaxBackoff = defaultRuntimeRetryMaxBackoff
	}
	acks := opts.Acks
	if acks == nil {
		acks = NewAckTracker(AckTrackerOptions{})
	}
	return &Runtime{
		localNodeID:               opts.LocalNodeID,
		presence:                  opts.Presence,
		remoteOwnerPusher:         opts.RemoteOwnerPusher,
		sessionWriter:             opts.SessionWriter,
		offlineRecipientsObserver: opts.OfflineRecipientsObserver,
		queue:                     newOrderedPlanQueue(queueSize),
		workers:                   workers,
		planTimeout:               planTimeout,
		maxPlanRecipients:         maxPlanRecipients,
		ownerPushBatchSize:        ownerPushBatchSize,
		ownerConcurrency:          ownerConcurrency,
		retryMaxAttempts:          retryMaxAttempts,
		retryInitialBackoff:       retryInitialBackoff,
		retryMaxBackoff:           retryMaxBackoff,
		pendingAckTTL:             opts.PendingAckTTL,
		acks:                      acks,
		ackObserver:               opts.AckObserver,
		ackBatchObserver:          opts.AckBatchObserver,
		observer:                  opts.Observer,
		goroutines:                opts.Goroutines,
		state:                     runtimeClosed,
	}
}

// WorkerCapacity returns the maximum number of concurrently executing plans.
func (r *Runtime) WorkerCapacity() int {
	if r == nil {
		return 0
	}
	return r.workers
}

// Start opens all caller-specific Online Delivery interfaces.
func (r *Runtime) Start(context.Context) error {
	if r == nil {
		return nil
	}
	resetRemoved := -1
	r.mu.Lock()
	switch r.state {
	case runtimeOpen:
		r.mu.Unlock()
		return nil
	case runtimeClosing:
		if r.quiescing {
			r.mu.Unlock()
			return ErrRuntimeClosed
		}
		closed, removed := r.finishClosedIfDoneLocked()
		if !closed {
			r.mu.Unlock()
			return ErrRuntimeClosed
		}
		resetRemoved = removed
	}
	acceptDone := make(chan struct{})
	stopReady := make(chan struct{})
	runCtx, runCancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	maxHelpers := max(1, min(r.workers*max(1, r.ownerConcurrency-1), maxOwnerPushPoolWorkers))
	ownerHelpers := newOwnerPushWorkerPool(r.goroutines, maxHelpers)
	r.ownerPushHelpers.Store(ownerHelpers)
	gen := &deliveryWorkerGen{
		runtime:      r,
		runCtx:       runCtx,
		stopReady:    stopReady,
		done:         done,
		ownerHelpers: ownerHelpers,
	}
	r.acceptDone = acceptDone
	r.stopReady = stopReady
	r.runCancel = runCancel
	r.done = done
	r.workerGen = gen
	r.state = runtimeOpen
	r.mu.Unlock()
	if qDepth := r.queue.Depth(); qDepth > 0 {
		gen.ensureWorkers(qDepth)
	}
	if resetRemoved >= 0 {
		r.observeAckReset(resetRemoved)
	}
	r.observePressure()
	return nil
}

// Stop quiesces accepted work, resets transient ACK state, and remains
// restartable only after the current generation exits completely.
func (r *Runtime) Stop(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	r.mu.Lock()
	switch r.state {
	case runtimeClosed:
		r.mu.Unlock()
		return nil
	case runtimeClosing:
		done := r.done
		quiescing := r.quiescing
		quiesceDone := r.quiesceDone
		r.mu.Unlock()
		if quiescing {
			return r.waitQuiescedThenStop(ctx, quiesceDone, done)
		}
		return r.waitClosed(ctx, done)
	}
	acceptDone := r.acceptDone
	stopReady := r.stopReady
	runCancel := r.runCancel
	done := r.done
	gen := r.workerGen
	r.state = runtimeClosing
	close(acceptDone)
	noActiveGates := r.activeGates.Load() == 0
	r.mu.Unlock()
	if noActiveGates {
		r.admissionSenders.Wait()
		r.ownerPushes.Wait()
		close(stopReady)
		gen.onStopReady()
	} else {
		goruntimeregistry.SafeGo(r.goroutines, goruntimeregistry.TaskOnlineDeliveryLifecycle, func() {
			r.admissionSenders.Wait()
			r.ownerPushes.Wait()
			close(stopReady)
			gen.onStopReady()
		})
	}
	err := r.waitClosed(ctx, done)
	if err != nil && runCancel != nil {
		// A failed graceful drain releases cooperative adapters while the
		// generation remains closing until every handler actually exits.
		runCancel()
	}
	return err
}

// Quiesce closes Recipient Delivery Plan admission and waits for every
// accepted plan, owner push, and pending owner-local RECVACK to finish. It
// never resets the ACK tracker. Caller cancellation only stops waiting; the
// same generation keeps draining and a later Quiesce call joins it.
func (r *Runtime) Quiesce(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	r.mu.Lock()
	switch r.state {
	case runtimeClosed:
		r.mu.Unlock()
		return ErrRuntimeClosed
	case runtimeClosing:
		if !r.quiescing {
			r.mu.Unlock()
			return ErrRuntimeClosed
		}
		done := r.quiesceDone
		r.mu.Unlock()
		return waitRuntimeDone(ctx, done)
	}
	acceptDone := r.acceptDone
	stopReady := r.stopReady
	done := r.done
	gen := r.workerGen
	r.state = runtimeClosing
	r.quiescing = true
	r.quiesceDone = make(chan struct{})
	quiesceDone := r.quiesceDone
	close(acceptDone)
	r.mu.Unlock()
	r.quiesceOnce.Do(func() {
		goruntimeregistry.SafeGo(r.goroutines, goruntimeregistry.TaskOnlineDeliveryLifecycle, func() {
			r.admissionSenders.Wait()
			r.ownerPushes.Wait()
			close(stopReady)
			gen.onStopReady()
			<-done
			r.waitPendingAcks()
			close(quiesceDone)
		})
	})
	return waitRuntimeDone(ctx, quiesceDone)
}

// waitPendingAcks keeps the terminal drain independent from any caller's
// deadline. RECVACK continues to mutate the tracker while plan admission is
// closed, so this wait must happen before ordinary Stop resets the tracker.
func (r *Runtime) waitPendingAcks() {
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for r.PendingAckCount() > 0 {
		<-ticker.C
	}
}

func waitRuntimeDone(ctx context.Context, done <-chan struct{}) error {
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ReleasesDeliveryPlans reports that Runtime invokes plan.Release() once every
// accepted RecipientDeliveryPlan finishes processing and queue completion.
func (r *Runtime) ReleasesDeliveryPlans() bool {
	return r != nil
}

// ReleasesDeliveryPayloads reports whether Runtime guarantees that every
// configured consumer of plan.Event.Payload (local session writer, remote owner
// pusher, and offline recipient observer) finishes using or clones Payload
// before plan.Release() runs.
func (r *Runtime) ReleasesDeliveryPayloads() bool {
	if r == nil {
		return false
	}
	if r.sessionWriter != nil {
		borrowed, ok := r.sessionWriter.(BorrowedPayloadSessionWriter)
		if !ok || !borrowed.SupportsBorrowedPayload() {
			return false
		}
	}
	if r.remoteOwnerPusher != nil {
		nonRetaining, ok := r.remoteOwnerPusher.(NonRetainingRemoteOwnerPusher)
		if !ok || !nonRetaining.DoesNotRetainDeliveryPayload() {
			return false
		}
	}
	if r.offlineRecipientsObserver != nil {
		nonRetaining, ok := r.offlineRecipientsObserver.(NonRetainingOfflinePayloadObserver)
		if !ok || !nonRetaining.ClonesOfflinePayload() {
			return false
		}
	}
	return true
}

// EnqueueRecipientDeliveryPlan transfers ownership of one valid bounded plan.
func (r *Runtime) EnqueueRecipientDeliveryPlan(ctx context.Context, plan onlinedelivery.RecipientDeliveryPlan) error {
	started := time.Now()
	result := ObservationResultAccepted
	defer func() {
		if r != nil {
			r.observePlanAdmission(PlanAdmissionEvent{
				Result: result, QueueDepth: r.queue.Depth(), QueueCapacity: r.queue.Capacity(), Duration: positiveRuntimeDuration(time.Since(started)),
			})
		}
	}()
	if r == nil {
		result = ObservationResultClosed
		return ErrRuntimeClosed
	}
	if err := r.validatePlan(plan); err != nil {
		result = ObservationResultInvalid
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		result = runtimeResultForContext(err)
		return err
	}
	r.mu.Lock()
	if r.state != runtimeOpen {
		r.mu.Unlock()
		result = ObservationResultClosed
		return ErrRuntimeClosed
	}
	acceptDone := r.acceptDone
	gen := r.workerGen
	r.activeGates.Add(1)
	r.admissionSenders.Add(1)
	r.mu.Unlock()
	defer func() {
		r.activeGates.Add(-1)
		r.admissionSenders.Done()
	}()

	neededWorkers, err := r.queue.enqueueWithNeededWorkers(ctx, acceptDone, plan)
	if err == nil {
		gen.ensureWorkers(neededWorkers)
		r.observePressure()
		return nil
	} else if errors.Is(err, ErrRuntimeClosed) {
		result = ObservationResultClosed
	} else {
		result = runtimeResultForContext(err)
	}
	return err
}

func (r *Runtime) validatePlan(plan onlinedelivery.RecipientDeliveryPlan) error {
	if !plan.Mode.Valid() || plan.Event.MessageID == 0 || len(plan.Targets) == 0 {
		return ErrInvalidPlan
	}
	if plan.RecipientCount() > r.maxPlanRecipients {
		return ErrPlanTooLarge
	}
	for _, target := range plan.Targets {
		if target.Target.Validate() != nil || len(target.Recipients) == 0 {
			return ErrInvalidPlan
		}
		for _, recipient := range target.Recipients {
			if recipient.UID == "" {
				return ErrInvalidPlan
			}
		}
	}
	return nil
}

type deliveryWorkerGen struct {
	runtime      *Runtime
	runCtx       context.Context
	stopReady    chan struct{}
	done         chan struct{}
	ownerHelpers *ownerPushWorkerPool

	mu          sync.Mutex
	liveWorkers int
	stopping    bool
	doneClosed  bool
}

func (g *deliveryWorkerGen) ensureWorkers(needed int) {
	if g == nil || needed <= 0 {
		return
	}
	target := min(needed, g.runtime.workers)
	toSpawn := 0
	g.mu.Lock()
	if !g.stopping && g.liveWorkers < target {
		toSpawn = target - g.liveWorkers
		g.liveWorkers = target
	}
	g.mu.Unlock()
	for i := 0; i < toSpawn; i++ {
		goruntimeregistry.SafeGo(g.runtime.goroutines, goruntimeregistry.TaskOnlineDeliveryWorker, g.runWorker)
	}
}

func (g *deliveryWorkerGen) onStopReady() {
	if g == nil {
		return
	}
	spawnDrain := false
	finalizeNow := false
	g.mu.Lock()
	if g.liveWorkers == 0 && g.runtime.queue.Depth() > 0 && !g.doneClosed {
		g.liveWorkers = 1
		g.stopping = true
		spawnDrain = true
	} else {
		g.stopping = true
		if g.liveWorkers == 0 && !g.doneClosed {
			g.doneClosed = true
			finalizeNow = true
		}
	}
	g.mu.Unlock()
	if spawnDrain {
		goruntimeregistry.SafeGo(g.runtime.goroutines, goruntimeregistry.TaskOnlineDeliveryWorker, g.runWorker)
		return
	}
	if finalizeNow {
		g.ownerHelpers.close()
		close(g.done)
	}
}

func (g *deliveryWorkerGen) onWorkerExit() {
	finalizeNow := false
	g.mu.Lock()
	g.liveWorkers--
	if g.stopping && g.liveWorkers == 0 && !g.doneClosed {
		g.doneClosed = true
		finalizeNow = true
	}
	g.mu.Unlock()
	if finalizeNow {
		g.ownerHelpers.close()
		close(g.done)
	}
}

// runWorker drains ownership-transferred plans after admission closes. The
// generation context is canceled only when the caller's graceful-stop budget
// expires, so a successful Stop never discards accepted delivery work.
func (g *deliveryWorkerGen) runWorker() {
	defer g.onWorkerExit()
	r := g.runtime
	for {
		plan, ok := r.queue.dequeue(g.stopReady)
		if !ok {
			return
		}
		r.runPlan(g.runCtx, plan)
		if neededAfter := r.queue.completeWithNeededWorkers(plan); neededAfter > 0 {
			g.ensureWorkers(neededAfter)
		}
		plan.Release()
	}
}

// runPlan isolates one plan panic, applies the per-plan execution deadline,
// and emits exactly one terminal observation for every accepted plan.
func (r *Runtime) runPlan(runCtx context.Context, plan onlinedelivery.RecipientDeliveryPlan) {
	r.inflight.Add(1)
	r.observePressure()
	started := time.Now()
	result := ObservationResultOK
	var failure PlanFailureSample
	defer func() {
		if recovered := recover(); recovered != nil {
			result = ObservationResultPanic
			failure = planFailureSample(PlanFailurePhasePanic, plan, 0, ErrPlanPanic)
		}
		r.inflight.Add(-1)
		r.observePressure()
		r.observePlanTerminal(PlanTerminalEvent{
			MessageID: plan.Event.MessageID, MessageSeq: plan.Event.MessageSeq,
			Result: result, Mode: plan.Mode, Recipients: plan.RecipientCount(),
			Duration: positiveRuntimeDuration(time.Since(started)), Failure: failure,
		})
	}()
	ctx := r.planDeadlines.acquire(runCtx, r.planTimeout)
	defer ctx.releaseIfClean()
	if err := r.processPlan(ctx, plan); err != nil {
		result = runtimeResultForError(err)
		failure = failureSampleFromError(err, plan)
	} else {
		ctx.markClean()
	}
}

// processPlan resolves every exact authority target, preserves sibling
// progress, and owns all bounded owner grouping and retry for one accepted plan.
func (r *Runtime) processPlan(ctx context.Context, plan onlinedelivery.RecipientDeliveryPlan) error {
	if err := ctx.Err(); err != nil {
		return newPlanFailure(PlanFailurePhaseContext, plan, 0, 0, err)
	}
	if r.presence == nil {
		return newPlanFailure(PlanFailurePhasePresence, plan, 0, 0, ErrPresenceResolverUnavailable)
	}
	planScratch := r.borrowPlanProcessScratch()
	panicked := true
	defer func() {
		if !panicked {
			r.releasePlanProcessScratch(planScratch)
		}
	}()
	var resolved []TargetPresenceResult
	if buffered, ok := r.presence.(TargetPresenceBufferResolver); ok {
		resolved, planScratch.presenceRoutes = buffered.EndpointsByTargetsInto(ctx, plan.Targets, planScratch.results[:0], planScratch.presenceRoutes[:0])
		planScratch.results = resolved
	} else {
		resolved = r.presence.EndpointsByTargets(ctx, plan.Targets)
	}
	var inlineOwners [inlineOwnerBuckets]ownerRouteBucket
	inlineOwnerCount := 0
	var overflowOwners []ownerRouteBucket
	var ownerOverflow map[uint64]int
	totalRoutes := 0
	var firstErr error
	var offline []string
	var offlineDedup *offlineDedupScratch
	var offlineSelfSuppressUID string
	reuseOfflineScratch := false
	if plan.Mode == onlinedelivery.ModeDurable && r.offlineRecipientsObserver != nil {
		offlineDedup = acquireOfflineDedupScratch()
		offlineSelfSuppressUID = agentGroupOfflineSelfSuppressUID(plan)
		defer putOfflineDedupScratch(offlineDedup)
		if nonRetaining, ok := r.offlineRecipientsObserver.(NonRetainingOfflineRecipientsObserver); ok && nonRetaining.ClonesOfflineRecipientUIDs() {
			reuseOfflineScratch = true
			if planScratch.offlineUIDs != nil {
				offline = planScratch.offlineUIDs[:0]
			}
		}
	}
	for i, target := range plan.Targets {
		if i >= len(resolved) {
			if firstErr == nil {
				firstErr = newPlanFailure(PlanFailurePhasePresence, plan, i, 0, ErrPresenceResultMissing)
			}
			continue
		}
		if resolved[i].Err != nil {
			if firstErr == nil {
				firstErr = newPlanFailure(PlanFailurePhasePresence, plan, i, 0, resolved[i].Err)
			}
			continue
		}
		routes := resolved[i].Routes
		if offlineDedup != nil {
			offline = appendOfflineUIDs(offline, offlineDedup, target, routes, plan.RecipientCount(), offlineSelfSuppressUID, reuseOfflineScratch)
		}
		for _, route := range routes {
			if route.OwnerNodeID == 0 || suppressSenderRoute(plan, route) {
				continue
			}
			totalRoutes++
			if ownerOverflow != nil {
				if idx, ok := ownerOverflow[route.OwnerNodeID]; ok {
					overflowOwners[idx].count++
					continue
				}
				ownerOverflow[route.OwnerNodeID] = len(overflowOwners)
				overflowOwners = append(overflowOwners, ownerRouteBucket{nodeID: route.OwnerNodeID, count: 1})
				continue
			}
			ownerIdx := -1
			for idx := 0; idx < inlineOwnerCount; idx++ {
				if inlineOwners[idx].nodeID == route.OwnerNodeID {
					ownerIdx = idx
					break
				}
			}
			if ownerIdx >= 0 {
				inlineOwners[ownerIdx].count++
				continue
			}
			if inlineOwnerCount < len(inlineOwners) {
				inlineOwners[inlineOwnerCount] = ownerRouteBucket{nodeID: route.OwnerNodeID, count: 1}
				inlineOwnerCount++
				continue
			}
			overflowOwners = make([]ownerRouteBucket, inlineOwnerCount+1, inlineOwnerCount*2)
			copy(overflowOwners, inlineOwners[:inlineOwnerCount])
			overflowOwners[inlineOwnerCount] = ownerRouteBucket{nodeID: route.OwnerNodeID, count: 1}
			ownerOverflow = make(map[uint64]int, len(overflowOwners)*2)
			for idx := range overflowOwners {
				ownerOverflow[overflowOwners[idx].nodeID] = idx
			}
		}
	}
	if reuseOfflineScratch && offline != nil {
		planScratch.offlineUIDs = offline
	}
	r.notifyOfflineSafely(ctx, plan, offline)
	if totalRoutes == 0 {
		panicked = false
		return firstErr
	}

	if ownerOverflow == nil && inlineOwnerCount == 1 {
		bucket := inlineOwners[0]
		var routes []onlinedelivery.Route
		if len(plan.Targets) == 1 && len(resolved) > 0 && resolved[0].Err == nil && totalRoutes == len(resolved[0].Routes) {
			routes = resolved[0].Routes[:totalRoutes:totalRoutes]
		} else {
			if cap(planScratch.ownerRoutes) >= totalRoutes {
				routes = planScratch.ownerRoutes[:0]
			} else {
				routes = make([]onlinedelivery.Route, 0, totalRoutes)
			}
			for i := range plan.Targets {
				if i >= len(resolved) || resolved[i].Err != nil {
					continue
				}
				for _, route := range resolved[i].Routes {
					if route.OwnerNodeID == 0 || suppressSenderRoute(plan, route) {
						continue
					}
					routes = append(routes, route)
				}
			}
			planScratch.ownerRoutes = routes
		}
		if sample := r.runOwnerBatches(ctx, plan, resolved, bucket.nodeID, routes); sample.Err != nil && firstErr == nil {
			firstErr = &planFailureError{sample: sample}
		}
		panicked = false
		return firstErr
	}

	var multiOwners []ownerRouteBucket
	if ownerOverflow != nil {
		multiOwners = overflowOwners
	} else {
		if cap(planScratch.owners) >= inlineOwnerCount {
			multiOwners = planScratch.owners[:inlineOwnerCount]
		} else {
			multiOwners = make([]ownerRouteBucket, inlineOwnerCount, nextDeliveryPow2Cap(inlineOwnerCount, 16, maxPooledPlanResults))
		}
		planScratch.owners = multiOwners
		copy(multiOwners, inlineOwners[:inlineOwnerCount])
	}
	var routeBacking []onlinedelivery.Route
	if cap(planScratch.ownerRoutes) >= totalRoutes {
		routeBacking = planScratch.ownerRoutes[:totalRoutes]
	} else {
		routeBacking = make([]onlinedelivery.Route, totalRoutes, nextDeliveryPow2Cap(totalRoutes, 16, maxPooledPlanRoutes))
	}
	planScratch.ownerRoutes = routeBacking
	nextOffset := 0
	for idx := range multiOwners {
		multiOwners[idx].offset = nextOffset
		nextOffset += multiOwners[idx].count
	}
	var cursorStack [inlineOwnerBuckets]int
	var cursors []int
	if len(multiOwners) <= len(cursorStack) {
		cursors = cursorStack[:len(multiOwners)]
	} else {
		cursors = make([]int, len(multiOwners))
	}
	for idx := range multiOwners {
		cursors[idx] = multiOwners[idx].offset
	}
	for i := range plan.Targets {
		if i >= len(resolved) || resolved[i].Err != nil {
			continue
		}
		for _, route := range resolved[i].Routes {
			if route.OwnerNodeID == 0 || suppressSenderRoute(plan, route) {
				continue
			}
			ownerIdx := 0
			if ownerOverflow != nil {
				ownerIdx = ownerOverflow[route.OwnerNodeID]
			} else {
				for idx := range multiOwners {
					if multiOwners[idx].nodeID == route.OwnerNodeID {
						ownerIdx = idx
						break
					}
				}
			}
			pos := cursors[ownerIdx]
			routeBacking[pos] = route
			cursors[ownerIdx] = pos + 1
		}
	}
	err := r.runMultiOwnerBatches(ctx, plan, resolved, multiOwners, routeBacking, firstErr)
	panicked = false
	return err
}

func (r *Runtime) runMultiOwnerBatches(
	ctx context.Context,
	plan onlinedelivery.RecipientDeliveryPlan,
	resolved []TargetPresenceResult,
	owners []ownerRouteBucket,
	routeBacking []onlinedelivery.Route,
	firstErr error,
) error {
	count := len(owners)
	if count == 0 {
		return firstErr
	}
	if r.ownerConcurrency <= 1 || count == 1 {
		for index := range owners {
			bucket := owners[index]
			routes := routeBacking[bucket.offset : bucket.offset+bucket.count]
			if sample := r.runOwnerBatches(ctx, plan, resolved, bucket.nodeID, routes); sample.Err != nil && firstErr == nil {
				firstErr = &planFailureError{sample: sample}
			}
		}
		return firstErr
	}
	d := boundedRunDispatchPool.Get().(*boundedRunDispatch)
	d.next.Store(0)
	d.count = count
	d.run = nil
	d.rt = r
	d.ctx = ctx
	d.plan = plan
	d.resolved = resolved
	d.owners = owners
	d.routeBacking = routeBacking
	if count <= len(d.failureStack) {
		clear(d.failureStack[:count])
		d.ownerFailures = d.failureStack[:count]
	} else {
		d.ownerFailures = make([]PlanFailureSample, count)
	}
	concurrency := r.ownerConcurrency
	if concurrency > count {
		concurrency = count
	}
	panicked := true
	d.wg.Add(concurrency - 1)
	defer func() {
		d.wg.Wait()
		if !panicked {
			d.clearMultiOwnerState()
			boundedRunDispatchPool.Put(d)
		}
	}()
	if pool := r.ownerPushHelpers.Load(); pool != nil {
		for i := 1; i < concurrency; i++ {
			pool.dispatch(d)
		}
	} else {
		for i := 1; i < concurrency; i++ {
			goruntimeregistry.SafeGo(r.goroutines, goruntimeregistry.TaskOnlineDeliveryOwnerPush, d.workerFn)
		}
	}
	d.runLoop()
	d.wg.Wait()
	for _, sample := range d.ownerFailures {
		if sample.Err != nil && firstErr == nil {
			firstErr = &planFailureError{sample: sample}
			break
		}
	}
	panicked = false
	return firstErr
}

func (r *Runtime) runOwnerBatches(
	ctx context.Context,
	plan onlinedelivery.RecipientDeliveryPlan,
	resolved []TargetPresenceResult,
	ownerNodeID uint64,
	routes []onlinedelivery.Route,
) PlanFailureSample {
	var firstFailure PlanFailureSample
	for start := 0; start < len(routes); start += r.ownerPushBatchSize {
		end := start + r.ownerPushBatchSize
		if end > len(routes) {
			end = len(routes)
		}
		batch := routes[start:end]
		failedRoute, err := r.pushWithRetry(ctx, onlinedelivery.OwnerPush{
			OwnerNodeID: ownerNodeID,
			Event:       plan.Event,
			Routes:      batch,
		})
		if err != nil && firstFailure.Err == nil {
			firstFailure = buildOwnerPushFailureSample(plan, resolved, ownerNodeID, start, batch, failedRoute, err)
		}
		if err != nil && ctx.Err() != nil {
			return firstFailure
		}
	}
	return firstFailure
}

// buildOwnerPushFailureSample reconstructs the exact PlanFailureSample lazily
// on error, avoiding per-route PlanFailureSample allocation on the happy path.
func buildOwnerPushFailureSample(
	plan onlinedelivery.RecipientDeliveryPlan,
	resolved []TargetPresenceResult,
	ownerNodeID uint64,
	batchStart int,
	batch []onlinedelivery.Route,
	failedRoute onlinedelivery.Route,
	err error,
) PlanFailureSample {
	failedOffset := 0
	for offset, route := range batch {
		if route == failedRoute {
			failedOffset = offset
			break
		}
	}
	targetOccurrence := batchStart + failedOffset
	occurrence := 0
	for i, target := range plan.Targets {
		if i >= len(resolved) || resolved[i].Err != nil {
			continue
		}
		for _, route := range resolved[i].Routes {
			if route.OwnerNodeID == 0 || suppressSenderRoute(plan, route) {
				continue
			}
			if route.OwnerNodeID != ownerNodeID {
				continue
			}
			if occurrence == targetOccurrence {
				return PlanFailureSample{
					Phase:        PlanFailurePhaseOwnerPush,
					RecipientUID: route.UID,
					Target:       target.Target,
					OwnerNodeID:  route.OwnerNodeID,
					Err:          err,
				}
			}
			occurrence++
		}
	}
	sample := PlanFailureSample{
		Phase:       PlanFailurePhaseOwnerPush,
		OwnerNodeID: ownerNodeID,
		Err:         err,
	}
	if len(batch) > 0 {
		sample.RecipientUID = batch[failedOffset].UID
	}
	return sample
}

type planFailureError struct {
	sample PlanFailureSample
}

func (e *planFailureError) Error() string {
	if e == nil || e.sample.Err == nil {
		return "internal/runtime/delivery: plan processing failed"
	}
	return e.sample.Err.Error()
}

func (e *planFailureError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.sample.Err
}

func newPlanFailure(
	phase PlanFailurePhase,
	plan onlinedelivery.RecipientDeliveryPlan,
	targetIndex int,
	ownerNodeID uint64,
	err error,
) error {
	sample := planFailureSample(phase, plan, targetIndex, err)
	sample.OwnerNodeID = ownerNodeID
	return &planFailureError{sample: sample}
}

func planFailureSample(
	phase PlanFailurePhase,
	plan onlinedelivery.RecipientDeliveryPlan,
	targetIndex int,
	err error,
) PlanFailureSample {
	sample := PlanFailureSample{Phase: phase, Err: err}
	if targetIndex < 0 || targetIndex >= len(plan.Targets) {
		return sample
	}
	target := plan.Targets[targetIndex]
	sample.Target = target.Target
	if len(target.Recipients) > 0 {
		sample.RecipientUID = target.Recipients[0].UID
	}
	return sample
}

func failureSampleFromError(err error, plan onlinedelivery.RecipientDeliveryPlan) PlanFailureSample {
	var failure *planFailureError
	if errors.As(err, &failure) {
		return failure.sample
	}
	return planFailureSample(PlanFailurePhaseOwnerPush, plan, 0, err)
}

// pushWithRetry retries only the exact routes classified as retryable. It
// returns one bounded failed-route sample after the configured attempt limit.
func (r *Runtime) pushWithRetry(ctx context.Context, push onlinedelivery.OwnerPush) (onlinedelivery.Route, error) {
	backoff := r.retryInitialBackoff
	for attempt := 1; attempt <= r.retryMaxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return firstOwnerPushRoute(push), err
		}
		result, err := r.routeOwnerPush(ctx, push)
		if err == nil {
			if len(result.Retryable) == 0 {
				return onlinedelivery.Route{}, nil
			}
			push.Routes = result.Retryable
		}
		if attempt == r.retryMaxAttempts {
			if err != nil {
				return firstOwnerPushRoute(push), errors.Join(ErrOwnerPushRetryExhausted, err)
			}
			return firstOwnerPushRoute(push), ErrOwnerPushRetryExhausted
		}
		timer := time.NewTimer(backoff)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return firstOwnerPushRoute(push), ctx.Err()
		}
		backoff *= 2
		if backoff > r.retryMaxBackoff {
			backoff = r.retryMaxBackoff
		}
	}
	return onlinedelivery.Route{}, nil
}

func firstOwnerPushRoute(push onlinedelivery.OwnerPush) onlinedelivery.Route {
	if len(push.Routes) == 0 {
		return onlinedelivery.Route{}
	}
	return push.Routes[0]
}

// routeOwnerPush keeps single-node cluster and multi-node delivery on the same
// owner seam while containing remote adapter panics as retryable failures.
func (r *Runtime) routeOwnerPush(ctx context.Context, push onlinedelivery.OwnerPush) (result onlinedelivery.OwnerPushResult, err error) {
	if push.OwnerNodeID == r.localNodeID {
		return r.pushOwnerLocal(ctx, push, false)
	}
	return r.pushOwnerRemote(ctx, push)
}

func (r *Runtime) pushOwnerRemote(ctx context.Context, push onlinedelivery.OwnerPush) (result onlinedelivery.OwnerPushResult, err error) {
	started := time.Now()
	var failure OwnerPushFailureSample
	acceptedCount := 0
	droppedCount := 0
	defer func() {
		if recover() != nil {
			result = onlinedelivery.OwnerPushResult{Retryable: append([]onlinedelivery.Route(nil), push.Routes...)}
			err = ErrOwnerPushPanic
			acceptedCount = 0
			droppedCount = 0
		}
		if err != nil && len(push.Routes) > 0 {
			failure = OwnerPushFailureSample{Err: err, Route: push.Routes[0]}
		}
		r.observeOwnerPushCounts(push, acceptedCount, len(result.Retryable), droppedCount, err, failure, started)
	}()
	if r.remoteOwnerPusher == nil {
		return onlinedelivery.OwnerPushResult{Retryable: append([]onlinedelivery.Route(nil), push.Routes...)}, nil
	}
	if counter, ok := r.remoteOwnerPusher.(RemoteOwnerCountPusher); ok {
		counts, pushErr := counter.PushOwnerCounts(ctx, push)
		if pushErr != nil {
			return onlinedelivery.OwnerPushResult{}, pushErr
		}
		acceptedCount = counts.Accepted
		droppedCount = counts.Dropped
		return onlinedelivery.OwnerPushResult{Retryable: counts.Retryable}, nil
	}
	result, err = r.remoteOwnerPusher.PushOwner(ctx, push)
	if err == nil {
		acceptedCount = len(result.Accepted)
		droppedCount = len(result.Dropped)
	}
	return result, err
}

// SupportsBorrowedPayload reports whether PushOwnerInto can safely consume
// borrowed Event.Payload and Event.PublicationMetadata byte slices without
// retaining them after returning.
func (r *Runtime) SupportsBorrowedPayload() bool {
	if r == nil || r.sessionWriter == nil {
		return false
	}
	bw, ok := r.sessionWriter.(BorrowedPayloadSessionWriter)
	return ok && bw.SupportsBorrowedPayload()
}

// PushOwner enters the same owner-local execution used by local plan processing.
func (r *Runtime) PushOwner(ctx context.Context, push onlinedelivery.OwnerPush) (onlinedelivery.OwnerPushResult, error) {
	if r == nil {
		return onlinedelivery.OwnerPushResult{}, ErrRuntimeClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	r.mu.Lock()
	if r.state != runtimeOpen {
		r.mu.Unlock()
		return onlinedelivery.OwnerPushResult{}, ErrRuntimeClosed
	}
	r.activeGates.Add(1)
	r.ownerPushes.Add(1)
	r.mu.Unlock()
	defer func() {
		r.activeGates.Add(-1)
		r.ownerPushes.Done()
	}()
	return r.pushOwnerLocalInto(ctx, push, true, nil)
}

// PushOwnerInto executes one owner-local push while reusing caller-provided
// result slices in dst when non-nil. Runtime never retains push.Routes after
// returning, and never retains Event.Payload/PublicationMetadata when
// SupportsBorrowedPayload returns true.
func (r *Runtime) PushOwnerInto(ctx context.Context, push onlinedelivery.OwnerPush, dst *onlinedelivery.OwnerPushResult) error {
	if dst != nil {
		dst.Accepted = dst.Accepted[:0]
		dst.Retryable = dst.Retryable[:0]
		dst.Dropped = dst.Dropped[:0]
	}
	if r == nil {
		return ErrRuntimeClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	r.mu.Lock()
	if r.state != runtimeOpen {
		r.mu.Unlock()
		return ErrRuntimeClosed
	}
	r.activeGates.Add(1)
	r.ownerPushes.Add(1)
	r.mu.Unlock()
	defer func() {
		r.activeGates.Add(-1)
		r.ownerPushes.Done()
	}()
	res, err := r.pushOwnerLocalInto(ctx, push, true, dst)
	if dst != nil {
		*dst = res
	}
	return err
}

// pushOwnerLocal owns the complete reserve-write-finish-or-rollback ACK
// transaction and never exposes reservation tokens to the session adapter.
// When collectOutcomeRoutes is false (internal local plan execution), accepted
// and dropped route slices are omitted while exact counts remain observed.
func (r *Runtime) pushOwnerLocal(ctx context.Context, push onlinedelivery.OwnerPush, collectOutcomeRoutes bool) (onlinedelivery.OwnerPushResult, error) {
	return r.pushOwnerLocalInto(ctx, push, collectOutcomeRoutes, nil)
}

func (r *Runtime) pushOwnerLocalInto(ctx context.Context, push onlinedelivery.OwnerPush, collectOutcomeRoutes bool, dst *onlinedelivery.OwnerPushResult) (result onlinedelivery.OwnerPushResult, err error) {
	started := time.Now()
	if dst != nil {
		result.Accepted = dst.Accepted[:0]
		result.Retryable = dst.Retryable[:0]
		result.Dropped = dst.Dropped[:0]
	}
	var recoveryPending []PendingRecvAck
	var recoveryTokens []AckBindToken
	var failure OwnerPushFailureSample
	var scratch *ownerPushScratch
	var preparedWriter PreparedEventSessionWriter
	acceptedCount := 0
	droppedCount := 0
	defer func() {
		if recovered := recover(); recovered != nil {
			for i := range recoveryPending {
				if i < len(recoveryTokens) {
					r.rollbackPendingAck(recoveryPending[i], recoveryTokens[i])
				}
			}
			result.Accepted = result.Accepted[:0]
			result.Dropped = result.Dropped[:0]
			result.Retryable = append(result.Retryable[:0], push.Routes...)
			err = ErrOwnerPushPanic
			acceptedCount = 0
			droppedCount = 0
			if len(push.Routes) > 0 {
				failure = OwnerPushFailureSample{Err: err, Route: push.Routes[0]}
			}
		}
		releasePreparedEventSafely(preparedWriter)
		putOwnerPushScratch(scratch)
		r.observeOwnerPushCounts(push, acceptedCount, len(result.Retryable), droppedCount, err, failure, started)
	}()
	if r.localNodeID == 0 || push.OwnerNodeID == 0 || push.OwnerNodeID != r.localNodeID {
		return result, ErrOwnerPushNotLocal
	}
	r.expirePendingAcksIfDue()
	routeCount := len(push.Routes)
	scratch = getOwnerPushScratch(routeCount)
	pendings := scratch.pendings
	duplicates := scratch.duplicates
	var seenOverflow map[ackMessageKey]struct{}
	if routeCount > inlineOwnerPushDupLimit {
		seenOverflow = make(map[ackMessageKey]struct{}, routeCount)
	}
	for i, route := range push.Routes {
		if route.UID == "" || route.SessionID == 0 || route.OwnerNodeID != push.OwnerNodeID || push.Event.MessageID == 0 {
			continue
		}
		pendings[i] = PendingRecvAck{
			UID: route.UID, SessionID: route.SessionID,
			MessageID: push.Event.MessageID, MessageSeq: push.Event.MessageSeq,
			ChannelID: push.Event.ChannelID, ChannelType: push.Event.ChannelType,
		}
		if routeCount <= 1 {
			continue
		}
		if seenOverflow != nil {
			key := ackMessageKey{uid: route.UID, sessionID: route.SessionID, messageID: push.Event.MessageID}
			_, duplicates[i] = seenOverflow[key]
			seenOverflow[key] = struct{}{}
		} else {
			duplicates[i] = scratch.markDuplicate(i, route.UID, route.SessionID, pendings)
		}
	}
	bind := r.bindPendingAckBatchInto(pendings, scratch.tokens)
	recoveryPending = pendings
	recoveryTokens = bind.Tokens
	acceptedIndexes := scratch.acceptedIndexes
	if collectOutcomeRoutes && bind.Bound > 0 {
		if cap(result.Accepted) < bind.Bound {
			result.Accepted = make([]onlinedelivery.Route, 0, bind.Bound)
		} else {
			result.Accepted = result.Accepted[:0]
		}
	}
	if r.sessionWriter != nil && routeCount > 1 && bind.Bound > 0 {
		if preparer, ok := r.sessionWriter.(PreparedSessionWriter); ok {
			preparedWriter = prepareEventSafely(preparer, push.Event)
		}
	}
	rollbackCount := 0
	for i, route := range push.Routes {
		if err := ctx.Err(); err != nil {
			if i < len(bind.Tokens) && r.rollbackPendingAck(pendings[i], bind.Tokens[i]) {
				rollbackCount++
			}
			result.Retryable = append(result.Retryable, route)
			setOwnerPushFailure(&failure, route, err)
			continue
		}
		pending := pendings[i]
		if pending.UID == "" || i >= len(bind.Tokens) || !bind.Tokens[i].Valid() {
			droppedCount++
			if collectOutcomeRoutes {
				result.Dropped = append(result.Dropped, route)
			}
			setOwnerPushFailure(&failure, route, ErrInvalidPlan)
			continue
		}
		token := bind.Tokens[i]
		// Duplicate rows intentionally produce duplicate writes, but they share
		// one protocol-visible recvack identity. Refresh later reservations just
		// before their write so a fast ACK from an earlier duplicate cannot
		// consume the later write's pending state.
		if duplicates[i] {
			if r.rollbackPendingAck(pending, token) {
				rollbackCount++
			}
			refreshed := r.bindPendingAckResult(pending)
			if !refreshed.Bound {
				droppedCount++
				if collectOutcomeRoutes {
					result.Dropped = append(result.Dropped, route)
				}
				setOwnerPushFailure(&failure, route, ErrInvalidPlan)
				continue
			}
			token = refreshed.Token
			bind.Tokens[i] = token
		}
		writeResult := SessionWriteResult{Disposition: SessionWriteRetryable, Err: ErrSessionWriterUnavailable}
		if preparedWriter != nil {
			writeResult = writePreparedSessionSafely(ctx, preparedWriter, route)
		} else if r.sessionWriter != nil {
			writeResult = r.writeSessionSafely(ctx, LocalSessionWrite{Event: push.Event, Route: route})
		}
		switch writeResult.Disposition {
		case SessionWriteAccepted:
			acceptedIndexes = append(acceptedIndexes, i)
			acceptedCount++
			if collectOutcomeRoutes {
				result.Accepted = append(result.Accepted, route)
			}
		case SessionWriteRetryable:
			if r.rollbackPendingAck(pending, token) {
				rollbackCount++
			}
			result.Retryable = append(result.Retryable, route)
			setOwnerPushFailure(&failure, route, writeResult.Err)
		default:
			if r.rollbackPendingAck(pending, token) {
				rollbackCount++
			}
			droppedCount++
			if collectOutcomeRoutes {
				result.Dropped = append(result.Dropped, route)
			}
			setOwnerPushFailure(&failure, route, writeResult.Err)
		}
	}
	r.finishPendingAckBatch(pendings, bind.Tokens, acceptedIndexes, rollbackCount)
	recoveryPending = nil
	recoveryTokens = nil
	return result, nil
}

func (r *Runtime) observeOwnerPushCounts(
	push onlinedelivery.OwnerPush,
	accepted int,
	retryable int,
	dropped int,
	err error,
	failure OwnerPushFailureSample,
	started time.Time,
) {
	label := ObservationResultOK
	if err != nil {
		label = ObservationResultError
		retryable = len(push.Routes)
	} else if retryable > 0 {
		label = ObservationResultRetryable
	} else if dropped > 0 {
		label = ObservationResultDropped
	}
	r.observeOwnerPush(OwnerPushEvent{
		OwnerNodeID: push.OwnerNodeID,
		Result:      label,
		Routes:      len(push.Routes),
		Accepted:    accepted,
		Retryable:   retryable,
		Dropped:     dropped,
		Duration:    positiveRuntimeDuration(time.Since(started)),
		Failure:     failure,
	})
}

func setOwnerPushFailure(sample *OwnerPushFailureSample, route onlinedelivery.Route, err error) {
	if sample == nil || sample.Route.UID != "" || sample.Route.SessionID != 0 || sample.Err != nil {
		return
	}
	sample.Route = route
	sample.Err = err
}

func (r *Runtime) writeSessionSafely(ctx context.Context, write LocalSessionWrite) (result SessionWriteResult) {
	defer func() {
		if recover() != nil {
			result = SessionWriteResult{Disposition: SessionWriteRetryable, Err: ErrOwnerPushPanic}
		}
	}()
	return r.sessionWriter.WriteSession(ctx, write)
}

func prepareEventSafely(preparer PreparedSessionWriter, event channelappendcontract.CommittedEnvelope) (writer PreparedEventSessionWriter) {
	defer func() {
		if recover() != nil {
			writer = nil
		}
	}()
	return preparer.PrepareEvent(event)
}

func writePreparedSessionSafely(ctx context.Context, writer PreparedEventSessionWriter, route onlinedelivery.Route) (result SessionWriteResult) {
	defer func() {
		if recover() != nil {
			result = SessionWriteResult{Disposition: SessionWriteRetryable, Err: ErrOwnerPushPanic}
		}
	}()
	return writer.WriteRoute(ctx, route)
}

func releasePreparedEventSafely(writer PreparedEventSessionWriter) {
	if writer == nil {
		return
	}
	releasable, ok := writer.(ReleasablePreparedEventSessionWriter)
	if !ok {
		return
	}
	defer func() {
		_ = recover()
	}()
	releasable.Release()
}

// Recvack clears one exact pending identity and ignores unknown feedback.
func (r *Runtime) Recvack(_ context.Context, cmd Recvack) error {
	if r == nil || r.acks == nil {
		return nil
	}
	_, ok := r.acks.Ack(cmd)
	if r.ackObserver != nil {
		result := DeliveryAckResultMiss
		changed := 0
		if ok {
			result = DeliveryAckResultOK
			changed = 1
		}
		r.observeAckLocked(DeliveryAckActionAck, result, changed)
	}
	return nil
}

// SessionClosed clears all pending identities for one exact local session.
func (r *Runtime) SessionClosed(_ context.Context, cmd SessionClosed) error {
	if r == nil || r.acks == nil {
		return nil
	}
	removed := r.acks.SessionClosed(cmd.UID, cmd.SessionID)
	if r.ackObserver != nil {
		result := DeliveryAckResultNoop
		if len(removed) > 0 {
			result = DeliveryAckResultOK
		}
		r.observeAckLocked(DeliveryAckActionSessionClosed, result, len(removed))
	}
	return nil
}

func (r *Runtime) bindPendingAckResult(pending PendingRecvAck) AckBindResult {
	result := r.acks.BindResult(pending)
	if r.ackObserver != nil {
		label := DeliveryAckResultRejected
		changed := 0
		if result.Bound {
			label = DeliveryAckResultOK
			if result.Added {
				changed = 1
			}
		}
		r.observeAckLocked(DeliveryAckActionBind, label, changed)
	}
	return result
}

func (r *Runtime) bindPendingAckBatchInto(pending []PendingRecvAck, tokens []AckBindToken) AckBindBatchResult {
	started := time.Now()
	result := r.acks.bindBatchInto(pending, tokens)
	if r.ackObserver != nil {
		label := DeliveryAckResultRejected
		if result.Bound > 0 {
			label = DeliveryAckResultOK
		}
		r.observeAckLocked(DeliveryAckActionBind, label, result.Added)
	}
	rejected := len(pending) - result.Bound
	r.observeAckBatch(AckBatchEvent{
		Phase: DeliveryAckBatchPhaseBind, Outcome: bindAckBatchOutcome(result.Bound, rejected),
		Items: len(pending), Shards: result.Shards, Rejected: rejected,
		Duration: positiveRuntimeDuration(time.Since(started)),
	})
	return result
}

func (r *Runtime) rollbackPendingAck(pending PendingRecvAck, token AckBindToken) bool {
	result := r.acks.CancelBind(pending, token)
	if r.ackObserver != nil {
		label := DeliveryAckResultMiss
		changed := 0
		if result.Canceled {
			label = DeliveryAckResultOK
			if result.Removed {
				changed = 1
			}
		}
		r.observeAckLocked(DeliveryAckActionRollback, label, changed)
	}
	return result.Canceled
}

func (r *Runtime) finishPendingAckBatch(pending []PendingRecvAck, tokens []AckBindToken, indexes []int, rollback int) int {
	started := time.Now()
	finished, shards, selected := r.acks.finishBindBatch(pending, tokens, indexes)
	bound := countBoundAckTokens(pending, tokens)
	rejected := len(pending) - bound
	r.observeAckBatch(AckBatchEvent{
		Phase: DeliveryAckBatchPhaseFinish, Outcome: finishAckBatchOutcome(finished, selected, rejected, rollback),
		Items: len(pending), Shards: shards, Rejected: rejected, Rollback: rollback,
		Duration: positiveRuntimeDuration(time.Since(started)),
	})
	return finished
}

func countBoundAckTokens(pending []PendingRecvAck, tokens []AckBindToken) int {
	limit := len(pending)
	if len(tokens) < limit {
		limit = len(tokens)
	}
	bound := 0
	for i := 0; i < limit; i++ {
		if validPendingRecvAck(pending[i]) && tokens[i].Valid() {
			bound++
		}
	}
	return bound
}

func bindAckBatchOutcome(bound, rejected int) string {
	switch {
	case bound == 0:
		return DeliveryAckBatchOutcomeRejected
	case rejected > 0:
		return DeliveryAckBatchOutcomePartial
	default:
		return DeliveryAckBatchOutcomeOK
	}
}

func finishAckBatchOutcome(finished, selected, rejected, rollback int) string {
	switch {
	case finished == selected && selected > 0 && rejected == 0 && rollback == 0:
		return DeliveryAckBatchOutcomeOK
	case finished > 0:
		return DeliveryAckBatchOutcomePartial
	case rollback > 0:
		return DeliveryAckBatchOutcomeRolledBack
	case rejected > 0 && selected == 0:
		return DeliveryAckBatchOutcomeRejected
	default:
		return DeliveryAckBatchOutcomeMiss
	}
}

func (r *Runtime) expirePendingAcks() []PendingRecvAck {
	removed := r.acks.Expire(r.pendingAckTTL)
	if r.ackObserver != nil {
		label := DeliveryAckResultNoop
		if len(removed) > 0 {
			label = DeliveryAckResultOK
		}
		r.observeAckLocked(DeliveryAckActionExpire, label, len(removed))
	}
	return removed
}

func (r *Runtime) expirePendingAcksIfDue() {
	if r.pendingAckTTL <= 0 {
		return
	}
	now := time.Now()
	for {
		next := r.pendingAckExpiryNext.Load()
		if now.UnixNano() < next {
			return
		}
		if r.pendingAckExpiryNext.CompareAndSwap(next, now.Add(runtimeAckExpiryInterval).UnixNano()) {
			break
		}
	}
	r.expirePendingAcks()
}

// PendingAckCount returns owner-local pending feedback state for diagnostics.
func (r *Runtime) PendingAckCount() int {
	if r == nil || r.acks == nil {
		return 0
	}
	return r.acks.PendingCount()
}

func (r *Runtime) observeAckLocked(action, result string, changed int) {
	if r.ackObserver == nil {
		return
	}
	r.ackMu.Lock()
	r.observeAck(action, result, changed)
	r.ackMu.Unlock()
}

func (r *Runtime) observeAck(action, result string, changed int) {
	r.observeAckEvent(AckEvent{
		Action: action, Result: result, Changed: changed, PendingCount: r.acks.PendingCount(),
	})
}

func (r *Runtime) observeAckEvent(event AckEvent) {
	if r.ackObserver == nil {
		return
	}
	defer func() {
		_ = recover()
	}()
	r.ackObserver.ObserveAck(event)
}

func (r *Runtime) observeAckBatch(event AckBatchEvent) {
	if r.ackBatchObserver == nil {
		return
	}
	defer func() {
		_ = recover()
	}()
	r.ackBatchObserver.ObserveAckBatch(event)
}

func (r *Runtime) notifyOfflineSafely(ctx context.Context, plan onlinedelivery.RecipientDeliveryPlan, uids []string) {
	if plan.Mode != onlinedelivery.ModeDurable || r.offlineRecipientsObserver == nil || len(uids) == 0 {
		return
	}
	defer func() {
		_ = recover()
	}()
	r.offlineRecipientsObserver.ObserveOfflineRecipients(ctx, OfflineRecipientsEvent{
		Event: plan.Event,
		UIDs:  uids[:len(uids):len(uids)],
	})
}

func agentGroupOfflineSelfSuppressUID(plan onlinedelivery.RecipientDeliveryPlan) string {
	event := plan.Event
	if event.FromUID == "" {
		return ""
	}
	if event.ChannelType == frame.ChannelTypeAgentGroup {
		return event.FromUID
	}
	if event.ChannelType == frame.ChannelTypeThread {
		if parsed, err := runtimechannelid.DecodeThreadChannel(event.ChannelID); err == nil && parsed.ParentChannelType == frame.ChannelTypeAgentGroup {
			return event.FromUID
		}
	}
	return ""
}

func offlineInitCap(maxOffline, guaranteedTargetOffline int, reuseScratch bool) int {
	if maxOffline <= 0 {
		return 1
	}
	if reuseScratch {
		return nextDeliveryPow2Cap(min(maxOffline, maxPooledPlanResults), 16, maxPooledPlanResults)
	}
	limit := 64
	if guaranteedTargetOffline > limit {
		limit = min(guaranteedTargetOffline, maxPooledPlanResults)
	}
	return min(maxOffline, limit)
}

func appendOfflineUIDs(out []string, seen *offlineDedupScratch, target onlinedelivery.RecipientTargetBatch, routes []onlinedelivery.Route, maxOffline int, suppressFromUID string, reuseScratch bool) []string {
	guaranteedTargetOffline := 0
	if len(routes) == 0 {
		guaranteedTargetOffline = len(target.Recipients)
		if suppressFromUID != "" && guaranteedTargetOffline > 0 {
			guaranteedTargetOffline--
		}
	}
	allocCap := offlineInitCap(maxOffline, guaranteedTargetOffline, reuseScratch)
	if len(routes) == 0 {
		for _, recipient := range target.Recipients {
			if suppressFromUID != "" && recipient.UID == suppressFromUID {
				continue
			}
			if seen.add(recipient.UID, out) {
				if len(out) == 0 && cap(out) < allocCap {
					out = make([]string, 0, allocCap)
				}
				out = append(out, recipient.UID)
			}
		}
		return out
	}
	if len(routes) <= 8 {
		for _, recipient := range target.Recipients {
			if suppressFromUID != "" && recipient.UID == suppressFromUID {
				continue
			}
			isOnline := false
			for _, route := range routes {
				if route.UID == recipient.UID {
					isOnline = true
					break
				}
			}
			if isOnline {
				continue
			}
			if seen.add(recipient.UID, out) {
				if len(out) == 0 && cap(out) < allocCap {
					out = make([]string, 0, allocCap)
				}
				out = append(out, recipient.UID)
			}
		}
		return out
	}
	online := make(map[string]struct{}, len(routes))
	for _, route := range routes {
		online[route.UID] = struct{}{}
	}
	for _, recipient := range target.Recipients {
		if suppressFromUID != "" && recipient.UID == suppressFromUID {
			continue
		}
		if _, ok := online[recipient.UID]; ok {
			continue
		}
		if seen.add(recipient.UID, out) {
			if len(out) == 0 && cap(out) < allocCap {
				out = make([]string, 0, allocCap)
			}
			out = append(out, recipient.UID)
		}
	}
	return out
}

func suppressSenderRoute(plan onlinedelivery.RecipientDeliveryPlan, route onlinedelivery.Route) bool {
	return plan.Event.FromUID != "" &&
		plan.Event.SenderNodeID != 0 &&
		plan.Event.SenderSessionID != 0 &&
		route.UID == plan.Event.FromUID &&
		route.OwnerNodeID == plan.Event.SenderNodeID &&
		route.SessionID == plan.Event.SenderSessionID
}

func (r *Runtime) runBoundedOwnerPushes(count, concurrency int, run func(int)) {
	if count == 0 {
		return
	}
	if concurrency <= 1 || count == 1 {
		for i := 0; i < count; i++ {
			run(i)
		}
		return
	}
	pool := r.ownerPushHelpers.Load()
	if pool == nil {
		runBoundedRuntime(r.goroutines, count, concurrency, run)
		return
	}
	if concurrency > count {
		concurrency = count
	}
	d := boundedRunDispatchPool.Get().(*boundedRunDispatch)
	d.next.Store(0)
	d.count = count
	d.run = run
	d.wg.Add(concurrency - 1)
	defer func() {
		d.wg.Wait()
		d.run = nil
		d.count = 0
		boundedRunDispatchPool.Put(d)
	}()
	for i := 1; i < concurrency; i++ {
		pool.dispatch(d)
	}
	d.runLoop()
}

// runBoundedRuntime executes fixed indexed work with a caller-owned worker and
// at most concurrency-1 cataloged burst goroutines.
func runBoundedRuntime(registry *goruntimeregistry.Registry, count, concurrency int, run func(int)) {
	if count == 0 {
		return
	}
	if concurrency <= 1 || count == 1 {
		for i := 0; i < count; i++ {
			run(i)
		}
		return
	}
	if concurrency > count {
		concurrency = count
	}
	var next atomic.Int64
	var workers sync.WaitGroup
	worker := func() {
		for {
			index := int(next.Add(1) - 1)
			if index >= count {
				return
			}
			run(index)
		}
	}
	workers.Add(concurrency - 1)
	for i := 1; i < concurrency; i++ {
		goruntimeregistry.SafeGo(registry, goruntimeregistry.TaskOnlineDeliveryOwnerPush, func() {
			defer workers.Done()
			worker()
		})
	}
	worker()
	workers.Wait()
}

func (r *Runtime) observePressure() {
	if r == nil || r.observer == nil {
		return
	}
	r.pressureMu.Lock()
	defer r.pressureMu.Unlock()
	defer func() {
		_ = recover()
	}()
	r.observer.SetRuntimePressure(RuntimePressureEvent{
		QueueDepth: r.queue.Depth(), QueueCapacity: r.queue.Capacity(),
		Inflight: int(r.inflight.Load()), Workers: r.workers,
	})
}

func (r *Runtime) observePlanAdmission(event PlanAdmissionEvent) {
	if r == nil || r.observer == nil {
		return
	}
	defer func() {
		_ = recover()
	}()
	r.observer.ObservePlanAdmission(event)
}

func (r *Runtime) observePlanTerminal(event PlanTerminalEvent) {
	if r == nil || r.observer == nil {
		return
	}
	defer func() {
		_ = recover()
	}()
	r.observer.ObservePlanTerminal(event)
}

func (r *Runtime) observeOwnerPush(event OwnerPushEvent) {
	if r == nil || r.observer == nil {
		return
	}
	defer func() {
		_ = recover()
	}()
	r.observer.ObserveOwnerPush(event)
}

// waitClosed completes the exact generation observed by the Stop caller.
func (r *Runtime) waitClosed(ctx context.Context, done <-chan struct{}) error {
	select {
	case <-done:
		r.finishClosedForDone(done)
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Runtime) waitQuiescedThenStop(ctx context.Context, quiesceDone <-chan struct{}, done <-chan struct{}) error {
	if err := waitRuntimeDone(ctx, quiesceDone); err != nil {
		return err
	}
	r.finishClosedForDone(done)
	return nil
}

// finishClosedForDone finalizes only the generation owning done, preventing a
// late lifecycle goroutine from resetting a subsequently restarted runtime.
func (r *Runtime) finishClosedForDone(done <-chan struct{}) {
	r.mu.Lock()
	resetRemoved := -1
	if r.state == runtimeClosing && r.done == done {
		resetRemoved = r.finishClosedLocked()
	}
	r.mu.Unlock()
	if resetRemoved >= 0 {
		r.observeAckReset(resetRemoved)
		r.observePressure()
	}
}

// finishClosedIfDoneLocked lets Start or Stop finalize a generation whose
// workers exited before that lifecycle call acquired the runtime lock.
func (r *Runtime) finishClosedIfDoneLocked() (bool, int) {
	if r.done == nil {
		return true, r.finishClosedLocked()
	}
	select {
	case <-r.done:
		return true, r.finishClosedLocked()
	default:
		return false, 0
	}
}

// finishClosedLocked clears generation handles and transient ACK state after
// all work that could mutate the current generation has exited.
func (r *Runtime) finishClosedLocked() int {
	r.state = runtimeClosed
	r.acceptDone = nil
	r.stopReady = nil
	if r.runCancel != nil {
		r.runCancel()
		r.runCancel = nil
	}
	r.done = nil
	r.workerGen = nil
	r.quiescing = false
	r.quiesceDone = nil
	r.quiesceOnce = sync.Once{}
	r.pendingAckExpiryNext.Store(0)
	r.planDeadlines.drain()
	r.planScratchMu.Lock()
	clear(r.planScratchFree)
	r.planScratchFree = nil
	r.planScratchMu.Unlock()
	r.ackMu.Lock()
	removed := r.acks.PendingCount()
	r.acks.Reset()
	r.ackMu.Unlock()
	return removed
}

func (r *Runtime) observeAckReset(removed int) {
	result := DeliveryAckResultNoop
	if removed > 0 {
		result = DeliveryAckResultOK
	}
	r.observeAckEvent(AckEvent{
		Action: DeliveryAckActionReset, Result: result, Changed: removed, PendingCount: 0,
	})
}

func boundedRuntimePositive(value, fallback int) int {
	if value <= 0 {
		return fallback
	}
	return value
}

func positiveRuntimeDuration(value time.Duration) time.Duration {
	if value <= 0 {
		return time.Nanosecond
	}
	return value
}

func runtimeResultForContext(err error) ObservationResult {
	if errors.Is(err, context.DeadlineExceeded) {
		return ObservationResultTimeout
	}
	if errors.Is(err, context.Canceled) {
		return ObservationResultCanceled
	}
	return ObservationResultError
}

func runtimeResultForError(err error) ObservationResult {
	if err == nil {
		return ObservationResultOK
	}
	if errors.Is(err, ErrOwnerPushRetryExhausted) {
		return ObservationResultRetryExhausted
	}
	return runtimeResultForContext(err)
}
