package replication

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/observability/rpctrace"
	"github.com/WuKongIM/WuKongIM/pkg/workqueue"
)

const (
	defaultRuntimeBatchItems           = MaxExchangeBatchItems
	defaultRuntimeBatchBytes           = 4 << 20
	defaultRuntimeQueueItems           = 8192
	defaultRuntimeQueueBytes           = 256 << 20
	defaultRuntimeTargetQueueItems     = 2048
	defaultRuntimeTargetQueueBytes     = 64 << 20
	defaultRuntimeLocalWorkers         = 32
	defaultRuntimePeerWorkers          = 32
	defaultRuntimePeerTargetFlight     = 16
	defaultRuntimeReplicaHedge         = 25 * time.Millisecond
	defaultRuntimeTrailingFlush        = 100 * time.Millisecond
	defaultRuntimeUrgentCoalesceWindow = 4 * time.Millisecond
	defaultRuntimeRepairWorkers        = 8
	defaultRuntimeRepairRetry          = 10 * time.Millisecond
	maxRuntimeRepairRetryDelay         = 250 * time.Millisecond
	defaultRuntimeMaxChannels          = 100_000
	defaultRuntimeMaxVoters            = 3
	defaultRuntimeRetainedCommands     = 64
)

// RuntimeConfig provides the node-local store and peer exchange seam. Numeric
// limits use production-safe bounded defaults when zero.
type RuntimeConfig struct {
	LocalNode  ch.NodeID
	Store      ReplicaStore
	Link       PeerLink
	Goroutines *goruntimeregistry.Registry
	// Observer receives low-cardinality latency stages for quorum diagnosis.
	Observer StageObserver

	LocalWorkers int
	PeerWorkers  int
	// PeerTargetFlight bounds concurrent follower exchanges for independent
	// Channels to one target. The peer batcher reserves at most one flight for
	// trailing convergence, leaving the remaining flight for quorum traffic.
	PeerTargetFlight int
	// ReplicaHedgeDelay bounds how long a foreground quorum waits for its
	// preferred follower before admitting the other voter as a hedge.
	ReplicaHedgeDelay time.Duration
	// TrailingFlushInterval bounds how long a non-quorum follower write waits
	// for cross-channel batching before transport admission.
	TrailingFlushInterval time.Duration
	// UrgentCoalesceWindow bounds adaptive per-peer micro-coalescing for urgent
	// follower writes while an exchange to that peer is already in flight.
	// Zero uses the default (4 ms); negative values disable pacing.
	UrgentCoalesceWindow time.Duration
	RepairWorkers        int
	// MaxVoters bounds one installed Channel authority and therefore the
	// runtime-owned follower-repair ledger. One additional replica slot permits
	// a replacement learner while the original voter membership is retained.
	MaxVoters   int
	QueueItems  int
	QueueBytes  int
	TargetItems int
	TargetBytes int
	BatchItems  int
	BatchBytes  int
	// RecoveryPageBytes bounds donor payload independently from request envelope bytes.
	RecoveryPageBytes int

	ExchangeTimeout time.Duration
	LocalTimeout    time.Duration
	RecoveryTimeout time.Duration
	CloseTimeout    time.Duration

	MaxChannels         int
	MaxRetainedCommands int
	// PromiseActive reports committed one-way Controller activation of
	// authority promises; see quorumLogConfig.PromiseActive. Nil keeps barriers.
	PromiseActive func() bool
}

// Runtime owns all bounded local durability, peer exchange, recovery, and
// follower-repair execution used by one node's DurableQuorumLog.
type Runtime struct {
	ctx    context.Context
	cancel context.CancelFunc

	log    *quorumLog
	server *ExchangeServer

	localPool      *workqueue.BoundedBatchPool[localDurabilityItem]
	localProbePool *workqueue.BoundedBatchPool[localRecoveryProbeItem]
	peerPool       *workqueue.BoundedPool[func()]
	// callbackPool owns terminal execution independently from peer network I/O.
	callbackPool *workqueue.BoundedPool[func()]
	local        *runtimeLocalDurability
	repairs      *runtimeRepairOwner
	peers        *peerBatcher
	localTimers  *ownerTimeoutPool
	// deferredFlushDone joins the one runtime-scoped trailing-follower timer.
	deferredFlushDone chan struct{}

	closeTimeout time.Duration
	// cleanupDone publishes the one cleanup owner's final result; caller
	// deadlines only stop waiting and cannot cancel accepted durability owners.
	cleanupDone  chan struct{}
	cleanupRetry time.Duration
	goroutines   *goruntimeregistry.Registry
	closed       atomic.Bool
	closeOnce    sync.Once
	closeErr     error
}

type localDurabilityItem struct {
	proposal    *durableProposal
	round       *durableRound
	complete    func(durabilityCompletion)
	submittedAt time.Time
	// Observation follows only this admitted proposal, never its caller context.
	observation rpctrace.AppendPhaseObserver
	queuePhase  rpctrace.AppendPhaseEnd
	syncPhase   rpctrace.AppendPhaseEnd
}

type runtimeLocalDurability struct {
	runtime  *Runtime
	store    ReplicaStore
	timeout  time.Duration
	observer StageObserver
	timers   *ownerTimeoutPool

	scratchMu     sync.Mutex
	scratchFree   []*localDurabilityScratch
	scratchClosed bool
}

type runtimePeerExecutor struct {
	pool *workqueue.BoundedPool[func()]
}

func (e runtimePeerExecutor) Submit(task func()) error {
	if e.pool == nil || task == nil {
		return ch.ErrInvalidConfig
	}
	return e.pool.Submit(context.Background(), task)
}

type runtimeRepairOwner struct {
	ctx          context.Context
	store        ReplicaStore
	peers        *peerBatcher
	goroutines   *goruntimeregistry.Registry
	maxWorkers   int
	timeout      time.Duration
	maxPageBytes int
	retryDelay   time.Duration
	maxPending   int
	onProof      func(key ch.ChannelKey, authority AuthorityID, voter ch.NodeID, durableThrough, committedThrough uint64)

	mu          sync.Mutex
	pending     map[runtimeRepairKey]*runtimeRepairEntry
	authorities map[ch.ChannelKey]runtimeRepairAuthority
	ready       []runtimeRepairKey
	running     int
	spawned     int
	notify      chan struct{}
	wg          sync.WaitGroup
	workers     atomic.Int32
}

type runtimeRepairKey struct {
	channel  ch.ChannelKey
	follower ch.NodeID
}

type runtimeRepairEntry struct {
	repair  followerRepair
	version uint64
	// gapVersion fences page progress after a repeated or earlier gap; tail growth keeps it valid.
	gapVersion          uint64
	consecutiveFailures uint8
	queued              bool
	running             bool
	ctx                 context.Context
	cancel              context.CancelFunc
}

type runtimeRepairAuthority struct {
	channelID ch.ChannelID
	id        AuthorityID
	replicas  []ch.NodeID
	// released retires resident ownership only after admitted peer callbacks
	// and follower repairs have completed; neither can lose its authority early.
	released bool
}

type followerRepairAuthorityOwner interface {
	RecordFollowerRepair(followerRepair)
	InstallAuthority(Authority)
	ReleaseAuthority(ch.ChannelKey, AuthorityID)
}

// NewRuntime creates the complete bounded durable replication owner for one
// node. It starts no goroutine or timer per Channel.
func NewRuntime(cfg RuntimeConfig) (*Runtime, error) {
	cfg = normalizeRuntimeConfig(cfg)
	if cfg.LocalNode == 0 || cfg.Store == nil || cfg.Link == nil ||
		cfg.LocalWorkers <= 0 || cfg.PeerWorkers <= 0 || cfg.PeerTargetFlight <= 0 || cfg.PeerTargetFlight > cfg.PeerWorkers ||
		cfg.RepairWorkers <= 0 || cfg.MaxVoters <= 0 || cfg.MaxVoters > 256 || cfg.MaxChannels > int(^uint(0)>>1)/(cfg.MaxVoters+1) ||
		cfg.QueueItems < cfg.BatchItems || cfg.QueueBytes < cfg.BatchBytes ||
		cfg.TargetItems < cfg.BatchItems || cfg.TargetItems > cfg.QueueItems-cfg.BatchItems ||
		cfg.TargetBytes < cfg.BatchBytes || cfg.TargetBytes > cfg.QueueBytes-cfg.BatchBytes ||
		cfg.BatchItems <= 0 || cfg.BatchItems > MaxExchangeBatchItems || cfg.BatchBytes <= 0 || cfg.BatchBytes > MaxExchangeBatchBytes ||
		cfg.RecoveryPageBytes <= 0 || cfg.RecoveryPageBytes >= cfg.BatchBytes ||
		cfg.ExchangeTimeout <= 0 || cfg.LocalTimeout <= 0 ||
		cfg.ReplicaHedgeDelay <= 0 || cfg.TrailingFlushInterval <= 0 || cfg.RecoveryTimeout <= 0 || cfg.CloseTimeout <= 0 || cfg.MaxChannels <= 0 || cfg.MaxRetainedCommands <= 0 {
		return nil, ch.ErrInvalidConfig
	}
	ctx, cancel := context.WithCancel(context.Background())
	runtime := &Runtime{
		ctx: ctx, cancel: cancel, closeTimeout: cfg.CloseTimeout,
		cleanupDone: make(chan struct{}), cleanupRetry: cfg.TrailingFlushInterval, goroutines: cfg.Goroutines,
	}

	peerPool, err := workqueue.NewBoundedPool(workqueue.BoundedPoolConfig{
		Name: "channel_quorum_peer", Goroutines: cfg.Goroutines, Task: goruntimeregistry.TaskChannelQuorumOwner,
		Workers: cfg.PeerWorkers, QueueSize: cfg.QueueItems, ReleaseTimeout: cfg.CloseTimeout,
	}, func(_ context.Context, task func()) error {
		task()
		return nil
	})
	if err != nil {
		cancel()
		return nil, err
	}
	runtime.peerPool = peerPool
	callbackPool, err := workqueue.NewBoundedPool(workqueue.BoundedPoolConfig{
		Name: "channel_quorum_callback", Goroutines: cfg.Goroutines, Task: goruntimeregistry.TaskChannelQuorumOwner,
		Workers: cfg.PeerWorkers, QueueSize: cfg.QueueItems, ReleaseTimeout: cfg.CloseTimeout,
	}, func(_ context.Context, task func()) error {
		task()
		return nil
	})
	if err != nil {
		cancel()
		_ = peerPool.Close(context.Background())
		return nil, err
	}
	runtime.callbackPool = callbackPool
	executor := runtimePeerExecutor{pool: peerPool}
	stageObserver := newSampledStageObserver(cfg.Observer, defaultRuntimeStageSampleEvery)
	peers, err := newPeerBatcher(peerBatcherConfig{
		Link: cfg.Link, Executor: executor, OwnerContext: ctx, ExchangeTimeout: cfg.ExchangeTimeout, Observer: stageObserver,
		CallbackExecutor: runtimePeerExecutor{pool: callbackPool}, CallbackWorkers: cfg.PeerWorkers,
		OnChannelIdle:   func(key ch.ChannelKey) { runtime.repairs.retireReleasedAuthority(key) },
		MaxTargetFlight: cfg.PeerTargetFlight,
		MaxBatchItems:   cfg.BatchItems,
		MaxBatchBytes:   cfg.BatchBytes,
		MaxQueuedItems:  cfg.QueueItems, MaxQueuedBytes: cfg.QueueBytes,
		MaxTargetQueuedItems: cfg.TargetItems, MaxTargetQueuedBytes: cfg.TargetBytes,
		UrgentCoalesceWindow: cfg.UrgentCoalesceWindow,
	})
	if err != nil {
		cancel()
		_ = callbackPool.Close(context.Background())
		_ = peerPool.Close(context.Background())
		return nil, err
	}

	var logPtr atomic.Pointer[quorumLog]
	repairs, err := newRuntimeRepairOwner(runtimeRepairOwnerConfig{
		Context: ctx, Store: cfg.Store, Peers: peers, Goroutines: cfg.Goroutines,
		Workers: cfg.RepairWorkers, Timeout: cfg.RecoveryTimeout, RetryDelay: defaultRuntimeRepairRetry,
		MaxPageBytes: cfg.RecoveryPageBytes, MaxPending: cfg.MaxChannels * (cfg.MaxVoters + 1),
		OnProof: func(key ch.ChannelKey, authority AuthorityID, voter ch.NodeID, durableThrough, committedThrough uint64) {
			if log := logPtr.Load(); log != nil {
				log.recordDurableProof(key, authority, voter, durableThrough, committedThrough)
			}
		},
	})
	if err != nil {
		cancel()
		peers.closeTimers()
		_ = callbackPool.Close(context.Background())
		_ = peerPool.Close(context.Background())
		return nil, err
	}
	runtime.repairs = repairs

	localTimers := newOwnerTimeoutPool(ctx, max(16, cfg.LocalWorkers*4))
	runtime.localTimers = localTimers
	local := &runtimeLocalDurability{runtime: runtime, store: cfg.Store, timeout: cfg.LocalTimeout, observer: stageObserver, timers: localTimers}
	runtime.local = local
	localPool, err := workqueue.NewBoundedBatchPool(workqueue.BoundedBatchPoolConfig[localDurabilityItem]{
		Name: "channel_quorum_local", Goroutines: cfg.Goroutines, Task: goruntimeregistry.TaskChannelQuorumOwner,
		Workers: cfg.LocalWorkers, QueueSize: cfg.QueueItems, ReleaseTimeout: cfg.CloseTimeout,
		Policy: func(localDurabilityItem) workqueue.BatchOptions {
			return workqueue.BatchOptions{MaxItems: cfg.BatchItems, MaxWait: 50 * time.Microsecond}
		},
		CancelAcceptedOnClose: true,
		CancelAccepted: func(item localDurabilityItem, err error) {
			item.queuePhase.End(rpctrace.ResultFor(err))
			completeLocalDurabilityItem(item, durabilityCompletion{outcome: ch.AppendOutcomeDefinitelyNotWritten, err: err})
		},
		CancelRunningOnClose: true,
		ReuseBatchSlice:      true,
	}, local.runBatch)
	if err != nil {
		cancel()
		localTimers.close()
		peers.closeTimers()
		_ = repairs.Close(context.Background())
		_ = callbackPool.Close(context.Background())
		_ = peerPool.Close(context.Background())
		return nil, err
	}
	runtime.localPool = localPool

	dispatcher := &batchingDurabilityDispatcher{
		ownerContext: ctx, local: local, peers: peers, repairs: repairs, hedgeDelay: cfg.ReplicaHedgeDelay,
	}
	recovery := &batchingRecoveryProbeDispatcher{
		local: cfg.LocalNode, ownerContext: ctx, localTimeout: cfg.LocalTimeout,
		store: cfg.Store, peers: peers, executor: executor,
		maxBatchBytes: cfg.BatchBytes, timers: localTimers,
	}
	localProbeWorkers := min(16, cfg.LocalWorkers)
	localProbePool, err := workqueue.NewBoundedBatchPool(workqueue.BoundedBatchPoolConfig[localRecoveryProbeItem]{
		Name: "channel_quorum_local_probe", Goroutines: cfg.Goroutines, Task: goruntimeregistry.TaskChannelQuorumOwner,
		Workers: localProbeWorkers, QueueSize: cfg.QueueItems, ReleaseTimeout: cfg.CloseTimeout,
		Policy: func(localRecoveryProbeItem) workqueue.BatchOptions {
			return workqueue.BatchOptions{MaxItems: cfg.BatchItems, MaxWait: 50 * time.Microsecond}
		},
		CancelAcceptedOnClose: true,
		CancelAccepted: func(item localRecoveryProbeItem, err error) {
			if item.complete != nil {
				item.complete(ProbeResult{}, err)
			}
		},
		CancelRunningOnClose: true,
		ReuseBatchSlice:      true,
	}, recovery.runLocalRecoveryProbeBatch)
	if err != nil {
		cancel()
		localTimers.close()
		peers.closeTimers()
		_ = localPool.Close(context.Background())
		_ = repairs.Close(context.Background())
		_ = callbackPool.Close(context.Background())
		_ = peerPool.Close(context.Background())
		return nil, err
	}
	recovery.localProbes = localProbePool
	runtime.localProbePool = localProbePool
	var funding storageFundingDispatcher
	if port, ok := cfg.Store.(storageFundingStore); ok {
		funding = &runtimeStorageFunding{store: port, peers: peers, timeout: cfg.RecoveryTimeout, repairs: repairs}
	}
	log, err := newQuorumLog(quorumLogConfig{
		Local: cfg.LocalNode, Store: cfg.Store, Recovery: recovery, Durability: dispatcher, Funding: funding,
		RepairAuthorities: repairs,
		RecoveryTimeout:   cfg.RecoveryTimeout, RecoveryPageBytes: cfg.RecoveryPageBytes,
		MaxChannels: cfg.MaxChannels, MaxVoters: cfg.MaxVoters, MaxProposalRecords: cfg.BatchItems,
		MaxProposalBytes: cfg.BatchBytes, MaxRetainedCommands: cfg.MaxRetainedCommands,
		PromiseActive: cfg.PromiseActive,
	})
	if err != nil {
		cancel()
		_ = localProbePool.Close(context.Background())
		_ = localPool.Close(context.Background())
		localTimers.close()
		peers.closeTimers()
		_ = repairs.Close(context.Background())
		_ = callbackPool.Close(context.Background())
		_ = peerPool.Close(context.Background())
		return nil, err
	}
	server, err := NewExchangeServer(ExchangeServerConfig{
		LocalNode: cfg.LocalNode, Store: cfg.Store, Observer: stageObserver, MaxBatchItems: cfg.BatchItems, MaxBatchBytes: cfg.BatchBytes,
	})
	if err != nil {
		cancel()
		_ = localProbePool.Close(context.Background())
		_ = localPool.Close(context.Background())
		localTimers.close()
		peers.closeTimers()
		_ = repairs.Close(context.Background())
		_ = callbackPool.Close(context.Background())
		_ = peerPool.Close(context.Background())
		return nil, err
	}
	runtime.log = log
	logPtr.Store(log)
	runtime.server = server
	runtime.peers = peers
	runtime.deferredFlushDone = make(chan struct{})
	goruntimeregistry.SafeGo(cfg.Goroutines, goruntimeregistry.TaskChannelQuorumOwner, func() {
		defer close(runtime.deferredFlushDone)
		peers.runDeferredFlusher(cfg.TrailingFlushInterval)
	})
	return runtime, nil
}

func normalizeRuntimeConfig(cfg RuntimeConfig) RuntimeConfig {
	if cfg.Goroutines == nil {
		cfg.Goroutines = goruntimeregistry.Default()
	}
	if cfg.LocalWorkers == 0 {
		cfg.LocalWorkers = defaultRuntimeLocalWorkers
	}
	if cfg.PeerWorkers == 0 {
		cfg.PeerWorkers = defaultRuntimePeerWorkers
	}
	if cfg.PeerTargetFlight == 0 {
		cfg.PeerTargetFlight = defaultRuntimePeerTargetFlight
	}
	if cfg.ReplicaHedgeDelay == 0 {
		cfg.ReplicaHedgeDelay = defaultRuntimeReplicaHedge
	}
	if cfg.TrailingFlushInterval == 0 {
		cfg.TrailingFlushInterval = defaultRuntimeTrailingFlush
	}
	if cfg.UrgentCoalesceWindow == 0 {
		cfg.UrgentCoalesceWindow = defaultRuntimeUrgentCoalesceWindow
	} else if cfg.UrgentCoalesceWindow < 0 {
		cfg.UrgentCoalesceWindow = 0
	}
	if cfg.RepairWorkers == 0 {
		cfg.RepairWorkers = defaultRuntimeRepairWorkers
	}
	if cfg.MaxVoters == 0 {
		cfg.MaxVoters = defaultRuntimeMaxVoters
	}
	if cfg.QueueItems == 0 {
		cfg.QueueItems = defaultRuntimeQueueItems
	}
	if cfg.QueueBytes == 0 {
		cfg.QueueBytes = defaultRuntimeQueueBytes
	}
	if cfg.TargetItems == 0 {
		cfg.TargetItems = defaultRuntimeTargetQueueItems
	}
	if cfg.TargetBytes == 0 {
		cfg.TargetBytes = defaultRuntimeTargetQueueBytes
	}
	if cfg.BatchItems == 0 {
		cfg.BatchItems = defaultRuntimeBatchItems
	}
	if cfg.BatchBytes == 0 {
		cfg.BatchBytes = defaultRuntimeBatchBytes
	}
	if cfg.RecoveryPageBytes == 0 {
		cfg.RecoveryPageBytes = 1 << 20
	}
	if cfg.ExchangeTimeout == 0 {
		cfg.ExchangeTimeout = 5 * time.Second
	}
	if cfg.LocalTimeout == 0 {
		cfg.LocalTimeout = 5 * time.Second
	}
	if cfg.RecoveryTimeout == 0 {
		cfg.RecoveryTimeout = 15 * time.Second
	}
	if cfg.CloseTimeout == 0 {
		cfg.CloseTimeout = 5 * time.Second
	}
	if cfg.MaxChannels == 0 {
		cfg.MaxChannels = defaultRuntimeMaxChannels
	}
	if cfg.MaxRetainedCommands == 0 {
		cfg.MaxRetainedCommands = defaultRuntimeRetainedCommands
	}
	return cfg
}

// Log returns the runtime-owned durable quorum sequencing surface.
func (r *Runtime) Log() DurableQuorumLog {
	if r == nil {
		return nil
	}
	return r.log
}

// ExchangeServer returns the bounded peer endpoint owned by this runtime.
func (r *Runtime) ExchangeServer() *ExchangeServer {
	if r == nil {
		return nil
	}
	return r.server
}

// Close closes admission once and joins the same cleanup owner on every call.
// A caller deadline does not revoke accepted I/O or terminal callback ownership.
func (r *Runtime) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	r.closeOnce.Do(func() {
		r.closed.Store(true)
		if r.peers != nil {
			r.peers.stopAdmission()
			_ = r.peers.flushDeferred()
		}
		r.cancel()
		if r.log != nil {
			if dispatcher, ok := r.log.cfg.Durability.(*batchingDurabilityDispatcher); ok {
				dispatcher.closeHedgeTimers()
			}
		}
		goruntimeregistry.SafeGo(r.goroutines, goruntimeregistry.TaskChannelQuorumOwner, r.cleanup)
	})
	select {
	case <-r.cleanupDone:
		return r.closeErr
	default:
	}
	select {
	case <-r.cleanupDone:
		return r.closeErr
	case <-ctx.Done():
		select {
		case <-r.cleanupDone:
			return r.closeErr
		default:
			return &runtimeStopIncompleteError{cause: ctx.Err()}
		}
	}
}

// runtimeStopIncompleteError distinguishes an expired waiter from a completed
// cleanup with diagnostics, so callers retain dependencies until a later join.
type runtimeStopIncompleteError struct{ cause error }

func (e *runtimeStopIncompleteError) Error() string {
	return "channel replication: stop incomplete: " + e.cause.Error()
}

func (e *runtimeStopIncompleteError) Unwrap() error        { return e.cause }
func (e *runtimeStopIncompleteError) StopIncomplete() bool { return true }

// cleanup is the sole owner of executor shutdown. It never uses a Close
// caller's context, and keeps retrying retained terminal debt before closing
// either pool's admission. One fixed ticker replaces the stopped flusher.
func (r *Runtime) cleanup() {
	if r.deferredFlushDone != nil {
		<-r.deferredFlushDone
	}
	if r.peers != nil {
		interval := r.cleanupRetry
		if interval <= 0 {
			interval = defaultRuntimeTrailingFlush
		}
		ticker := time.NewTicker(interval)
		for !r.peers.drainAccepted() {
			select {
			case <-r.peers.progress:
			case <-ticker.C:
			}
		}
		ticker.Stop()
	}
	ctx := context.Background()
	var errs []error
	if err := r.repairs.Close(ctx); err != nil {
		errs = append(errs, err)
	}
	if err := r.peerPool.Close(ctx); err != nil {
		errs = append(errs, err)
	}
	if err := r.callbackPool.Close(ctx); err != nil {
		errs = append(errs, err)
	}
	if err := r.localProbePool.Close(ctx); err != nil {
		errs = append(errs, err)
	}
	if err := r.localPool.Close(ctx); err != nil {
		errs = append(errs, err)
	}
	if r.local != nil {
		r.local.closeScratch()
	}
	if r.localTimers != nil {
		r.localTimers.close()
	}
	r.closeErr = errors.Join(errs...)
	close(r.cleanupDone)
}

func (l *runtimeLocalDurability) submitLocal(ctx context.Context, proposal durableProposal, complete func(durabilityCompletion)) error {
	if l == nil || l.runtime == nil || l.runtime.localPool == nil || ctx == nil || complete == nil {
		return ch.ErrInvalidConfig
	}
	frozen := proposal.freeze()
	return l.submitLocalItem(ctx, &frozen, nil, complete)
}

func (l *runtimeLocalDurability) submitLocalRound(ctx context.Context, proposal *durableProposal, round *durableRound) error {
	if l == nil || l.runtime == nil || l.runtime.localPool == nil || ctx == nil || proposal == nil || round == nil {
		return ch.ErrInvalidConfig
	}
	return l.submitLocalItem(ctx, proposal, round, nil)
}

func (l *runtimeLocalDurability) submitLocalItem(ctx context.Context, proposal *durableProposal, round *durableRound, complete func(durabilityCompletion)) error {
	if l.runtime.closed.Load() {
		return ch.ErrClosed
	}
	observation := rpctrace.AppendPhaseObserverFrom(ctx)
	var queuePhase rpctrace.AppendPhaseEnd
	if observation != nil {
		queuePhase = observation.BeginAppendPhase(rpctrace.StageChannelLocalQueue)
	}
	err := l.runtime.localPool.Submit(ctx, localDurabilityItem{
		proposal: proposal, round: round, complete: complete,
		submittedAt: time.Now(), observation: observation, queuePhase: queuePhase,
	})
	if err != nil {
		queuePhase.End(rpctrace.ResultFor(err))
	}
	return err
}

type syncIntoStore interface {
	SyncInto(context.Context, []Mutation, []MutationResult) []MutationResult
}

const (
	// Align local durability scratch capacity with MaxExchangeBatchItems (256)
	// and retain an instance-scoped freelist across GC cycles.
	maxPooledLocalDurabilityCap  = MaxExchangeBatchItems
	maxPooledLocalDurabilityFree = 64
)

type localDurabilityScratch struct {
	mutations []Mutation
	results   []MutationResult
}

func (l *runtimeLocalDurability) borrowScratch() *localDurabilityScratch {
	if l != nil {
		l.scratchMu.Lock()
		if n := len(l.scratchFree); n > 0 {
			s := l.scratchFree[n-1]
			l.scratchFree[n-1] = nil
			l.scratchFree = l.scratchFree[:n-1]
			l.scratchMu.Unlock()
			return s
		}
		l.scratchMu.Unlock()
	}
	return &localDurabilityScratch{}
}

func (l *runtimeLocalDurability) releaseScratch(s *localDurabilityScratch) {
	if s == nil {
		return
	}
	clear(s.mutations)
	if cap(s.mutations) <= maxPooledLocalDurabilityCap {
		s.mutations = s.mutations[:0]
	} else {
		s.mutations = nil
	}
	clear(s.results)
	if cap(s.results) <= maxPooledLocalDurabilityCap {
		s.results = s.results[:0]
	} else {
		s.results = nil
	}
	if l == nil {
		return
	}
	l.scratchMu.Lock()
	if !l.scratchClosed && len(l.scratchFree) < maxPooledLocalDurabilityFree {
		l.scratchFree = append(l.scratchFree, s)
	}
	l.scratchMu.Unlock()
}

func (l *runtimeLocalDurability) closeScratch() {
	if l == nil {
		return
	}
	l.scratchMu.Lock()
	l.scratchClosed = true
	clear(l.scratchFree)
	l.scratchFree = nil
	l.scratchMu.Unlock()
}

func (l *runtimeLocalDurability) runBatch(_ context.Context, items []localDurabilityItem) error {
	batchStartedAt := time.Now()
	for _, item := range items {
		item.queuePhase.End(rpctrace.ResultOK)
		observeReplicationStage(l.observer, stageQuorumLocalQueue, nil, batchStartedAt.Sub(item.submittedAt))
	}
	scratch := l.borrowScratch()
	defer l.releaseScratch(scratch)
	var mutations []Mutation
	if cap(scratch.mutations) >= len(items) {
		mutations = scratch.mutations[:len(items)]
	} else {
		allocCap := len(items)
		if allocCap <= maxPooledLocalDurabilityCap {
			allocCap = min(nextPooledDrainCap(allocCap), maxPooledLocalDurabilityCap)
		}
		mutations = make([]Mutation, len(items), allocCap)
	}
	scratch.mutations = mutations
	for index, item := range items {
		proposal := item.proposal
		mutations[index] = Mutation{
			CommitObservation: rpctrace.CommitObservationForAppend(item.observation),
			ChannelKey:        proposal.channelKey, ChannelID: proposal.channelID,
			Manifest: proposal.manifest, Records: proposal.records, Committed: proposal.committed, Class: MutationClassLeaderQuorum,
			ServerAllocatedMessageIDs: proposal.serverAllocatedMessageIDs,
			Writer:                    proposal.writer,
		}
	}
	storeStartedAt := time.Now()
	for i := range items {
		if items[i].observation != nil {
			items[i].syncPhase = items[i].observation.BeginAppendPhase(rpctrace.StageChannelLocalSync)
		}
	}
	var results []MutationResult
	if l.timers != nil {
		ownedCtx := l.timers.acquire(l.timeout)
		if into, ok := l.store.(syncIntoStore); ok {
			results = into.SyncInto(ownedCtx, mutations, scratch.results[:0])
			scratch.results = results
			ownedCtx.release()
		} else {
			results = l.store.Sync(ownedCtx, mutations)
			ownedCtx.cancel()
		}
	} else {
		ctx, cancel := context.WithTimeout(l.runtime.ctx, l.timeout)
		if into, ok := l.store.(syncIntoStore); ok {
			results = into.SyncInto(ctx, mutations, scratch.results[:0])
			scratch.results = results
		} else {
			results = l.store.Sync(ctx, mutations)
		}
		cancel()
	}
	var storeErr error
	if len(results) != len(items) {
		storeErr = errInvalidExchangeResult
	} else {
		for index, result := range results {
			if result.Err != nil {
				storeErr = result.Err
				break
			}
			if !validLocalDurabilityResult(*items[index].proposal, result) {
				storeErr = errInvalidExchangeResult
				break
			}
		}
	}
	observeReplicationStage(l.observer, stageQuorumLocalStore, storeErr, time.Since(storeStartedAt))
	if len(results) != len(items) {
		for _, item := range items {
			item.syncPhase.End(rpctrace.ResultUnfinished)
		}
		for _, item := range items {
			completeLocalDurabilityItem(item, durabilityCompletion{outcome: ch.AppendOutcomeUnknown, err: errInvalidExchangeResult})
		}
		return nil
	}
	// Sync returned for every item. Close all of its observations before any
	// completion can block on quorum, publication, or another downstream owner.
	for index, item := range items {
		if item.syncPhase != nil {
			completion := normalizeLocalDurabilityCompletion(*item.proposal, results[index])
			item.syncPhase.End(rpctrace.ResultFor(completion.err))
		}
	}
	for index, item := range items {
		completion := normalizeLocalDurabilityCompletion(*item.proposal, results[index])
		observeReplicationStage(l.observer, stageQuorumLocalEndToEnd, completion.err, time.Since(item.submittedAt))
		completeLocalDurabilityItem(item, completion)
	}
	return nil
}

func completeLocalDurabilityItem(item localDurabilityItem, completion durabilityCompletion) {
	if item.round != nil {
		item.round.onResult(item.round.local, completion)
		return
	}
	if item.complete != nil {
		item.complete(completion)
	}
}

// normalizeLocalDurabilityCompletion preserves the original item-aligned
// durability result for both observation and the ordered completion callback.
func normalizeLocalDurabilityCompletion(proposal durableProposal, result MutationResult) durabilityCompletion {
	if !validLocalDurabilityResult(proposal, result) {
		return durabilityCompletion{outcome: ch.AppendOutcomeUnknown, err: errInvalidExchangeResult}
	}
	return durabilityCompletion{outcome: result.Outcome, err: result.Err}
}

func validLocalDurabilityResult(proposal durableProposal, result MutationResult) bool {
	if !result.Outcome.Valid() {
		return false
	}
	if result.Outcome.Durable() {
		return result.Err == nil && result.LastOffset == proposal.last && result.NeedFrom == 0
	}
	return result.Err != nil && result.LastOffset == 0
}

type runtimeRepairOwnerConfig struct {
	Context      context.Context
	Store        ReplicaStore
	Peers        *peerBatcher
	Goroutines   *goruntimeregistry.Registry
	Workers      int
	Timeout      time.Duration
	RetryDelay   time.Duration
	MaxPageBytes int
	MaxPending   int
	OnProof      func(key ch.ChannelKey, authority AuthorityID, voter ch.NodeID, durableThrough, committedThrough uint64)
}

func newRuntimeRepairOwner(cfg runtimeRepairOwnerConfig) (*runtimeRepairOwner, error) {
	if cfg.Context == nil || cfg.Store == nil || cfg.Peers == nil || cfg.Workers <= 0 ||
		cfg.Timeout <= 0 || cfg.RetryDelay <= 0 || cfg.MaxPageBytes <= 0 || cfg.MaxPending <= 0 {
		return nil, ch.ErrInvalidConfig
	}
	owner := &runtimeRepairOwner{
		ctx: cfg.Context, store: cfg.Store, peers: cfg.Peers,
		goroutines: cfg.Goroutines, maxWorkers: cfg.Workers,
		timeout: cfg.Timeout, maxPageBytes: cfg.MaxPageBytes, retryDelay: cfg.RetryDelay,
		maxPending: cfg.MaxPending, onProof: cfg.OnProof,
		pending: make(map[runtimeRepairKey]*runtimeRepairEntry), authorities: make(map[ch.ChannelKey]runtimeRepairAuthority),
		notify: make(chan struct{}, 1),
	}
	return owner, nil
}

func (o *runtimeRepairOwner) ensureWorkersLocked() {
	if o.ctx.Err() != nil {
		return
	}
	need := o.running + len(o.ready)
	if need > o.maxWorkers {
		need = o.maxWorkers
	}
	for o.spawned < need {
		o.spawned++
		o.workers.Add(1)
		o.wg.Add(1)
		goruntimeregistry.SafeGo(o.goroutines, goruntimeregistry.TaskChannelQuorumOwner, func() {
			defer func() {
				o.workers.Add(-1)
				o.wg.Done()
			}()
			o.runWorker()
		})
	}
}

// RecordFollowerRepair retains exact evidence until a fixed worker proves the
// follower durable. The ledger bound is derived from MaxChannels*(MaxVoters+1);
// reaching it with a new valid key is therefore an internal invariant breach.
func (o *runtimeRepairOwner) RecordFollowerRepair(repair followerRepair) {
	if o == nil || o.ctx.Err() != nil || !validFollowerRepair(repair) {
		return
	}
	key := runtimeRepairKey{channel: repair.channelKey, follower: repair.follower}
	o.mu.Lock()
	authority, known := o.authorities[repair.channelKey]
	if !known || authority.channelID != repair.channelID || authority.id != repairAuthorityID(repair) ||
		!repairAuthorityHasReplica(authority, repair.follower) {
		o.mu.Unlock()
		return
	}
	entry := o.pending[key]
	if entry == nil {
		if len(o.pending) >= o.maxPending {
			o.mu.Unlock()
			panic("channel replication: follower repair ownership bound exceeded")
		}
		entryCtx, cancel := context.WithCancel(o.ctx)
		entry = &runtimeRepairEntry{repair: repair, version: 1, queued: true, ctx: entryCtx, cancel: cancel}
		o.pending[key] = entry
		o.ready = append(o.ready, key)
		o.ensureWorkersLocked()
	} else if merged, changed := mergeFollowerRepair(entry.repair, repair); changed || repair.needFrom <= entry.repair.needFrom {
		invalidatesProgress := repair.needFrom <= entry.repair.needFrom
		entry.repair = merged
		entry.version++
		entry.consecutiveFailures = 0
		if invalidatesProgress {
			entry.gapVersion = entry.version
		}
		if !entry.running && !entry.queued {
			entry.queued = true
			o.ready = append(o.ready, key)
			o.ensureWorkersLocked()
		}
	}
	o.mu.Unlock()
	o.signal()
}

// InstallAuthority replaces the complete replica repair generation for one
// Channel. Older ready and running repairs are canceled before a newer
// authority can publish repair evidence, so membership rotation cannot grow
// the bounded ledger across generations.
func (o *runtimeRepairOwner) InstallAuthority(authority Authority) {
	if o == nil || o.ctx.Err() != nil || !validAuthority(authority) {
		return
	}
	next := runtimeRepairAuthority{
		channelID: authority.ChannelID, id: authority.ID, replicas: append(append([]ch.NodeID(nil), authority.Voters...), authority.Learners...),
	}
	o.mu.Lock()
	if o.authorities == nil {
		o.authorities = make(map[ch.ChannelKey]runtimeRepairAuthority)
	}
	if current, ok := o.authorities[authority.Key]; ok {
		comparison := compareAuthorityID(authority.ID, current.id)
		if comparison < 0 {
			o.mu.Unlock()
			return
		}
		if comparison == 0 && current.channelID == authority.ChannelID {
			current.released = false
			o.authorities[authority.Key] = current
			o.mu.Unlock()
			return
		}
	}
	o.authorities[authority.Key] = next
	for key, entry := range o.pending {
		if key.channel != authority.Key {
			continue
		}
		entry.cancel()
		delete(o.pending, key)
	}
	kept := o.ready[:0]
	for _, key := range o.ready {
		if key.channel != authority.Key {
			kept = append(kept, key)
		}
	}
	clear(o.ready[len(kept):])
	o.ready = kept
	o.mu.Unlock()
	o.signal()
}

// ReleaseAuthority retires only the exact quiesced resident authority. Accepted
// peer callbacks may still discover repair debt after a quorum receipt, so the
// record survives until both peer ownership and every follower repair retire.
func (o *runtimeRepairOwner) ReleaseAuthority(key ch.ChannelKey, expected AuthorityID) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	current, ok := o.authorities[key]
	if !ok || current.id != expected {
		return
	}
	current.released = true
	o.authorities[key] = current
	o.retireReleasedAuthorityLocked(key)
}

func (o *runtimeRepairOwner) retireReleasedAuthority(key ch.ChannelKey) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.retireReleasedAuthorityLocked(key)
}

// Lock order is repair owner then peer owner. Peer idle notifications invoke
// this only after releasing the peer lock. Membership bounds the pending scan.
func (o *runtimeRepairOwner) retireReleasedAuthorityLocked(key ch.ChannelKey) {
	current, ok := o.authorities[key]
	if !ok || !current.released || o.peers.hasChannelWork(key) {
		return
	}
	for _, follower := range current.replicas {
		if o.pending[runtimeRepairKey{channel: key, follower: follower}] != nil {
			return
		}
	}
	delete(o.authorities, key)
}

// repairAuthorityID is the authority that owns a repair: its explicit writer
// once promises are active (a promise-mode leader may repair an older
// authority's tail, since no barrier is written), otherwise the manifest's.
func repairAuthorityID(repair followerRepair) AuthorityID {
	if repair.writer != (AuthorityID{}) {
		return repair.writer
	}
	return AuthorityID{
		ChannelEpoch: repair.manifest.ChannelEpoch,
		LeaderTerm:   repair.manifest.LeaderTerm,
		FenceVersion: repair.manifest.FenceVersion,
	}
}

func repairAuthorityHasReplica(authority runtimeRepairAuthority, replica ch.NodeID) bool {
	for _, candidate := range authority.replicas {
		if candidate == replica {
			return true
		}
	}
	return false
}

func validFollowerRepair(repair followerRepair) bool {
	return repair.channelKey != "" && repair.channelID.ID != "" && repair.leader != 0 && repair.follower != 0 &&
		repair.follower != repair.leader && repair.needFrom > 0 && repair.manifest.LastOffset >= repair.needFrom && repair.committed <= repair.manifest.LastOffset &&
		repair.manifest.ChannelEpoch > 0 && repair.manifest.LeaderTerm > 0 && repair.manifest.FenceVersion > 0
}

func mergeFollowerRepair(current, incoming followerRepair) (followerRepair, bool) {
	comparison := compareAuthorityID(repairAuthorityID(incoming), repairAuthorityID(current))
	if comparison < 0 {
		return current, false
	}
	if comparison > 0 {
		return incoming, true
	}
	merged := current
	merged.committed = max(current.committed, incoming.committed)
	if incoming.needFrom < merged.needFrom {
		merged.needFrom = incoming.needFrom
	}
	if incoming.manifest.LastOffset > merged.manifest.LastOffset {
		merged.writer = incoming.writer
		merged.channelID = incoming.channelID
		merged.leader = incoming.leader
		merged.manifest = incoming.manifest
	}
	return merged, merged != current
}

func (o *runtimeRepairOwner) signal() {
	select {
	case o.notify <- struct{}{}:
	default:
	}
}

func repairRetryBackoff(base time.Duration, consecutiveFailures uint8) time.Duration {
	if base <= 0 {
		return 0
	}
	capDelay := max(base, maxRuntimeRepairRetryDelay)
	delay := base
	for i := uint8(1); i < consecutiveFailures && delay < capDelay; i++ {
		if delay > capDelay/2 {
			return capDelay
		}
		delay *= 2
	}
	return min(delay, capDelay)
}

func (o *runtimeRepairOwner) runWorker() {
	var retryTimer *time.Timer
	defer func() {
		if retryTimer != nil {
			retryTimer.Stop()
		}
	}()
	for {
		key, repair, entry, version, ok := o.take()
		if !ok {
			select {
			case <-o.ctx.Done():
				return
			case <-o.notify:
				continue
			}
		}
		outcome := o.repairOutcome(entry.ctx, repair)
		failures := o.retainOutcomeAndCountFailures(key, entry, version, outcome)
		if !outcome.succeeded && failures > 0 && entry.ctx.Err() == nil {
			delay := repairRetryBackoff(o.retryDelay, failures)
			if retryTimer == nil {
				retryTimer = time.NewTimer(delay)
			} else {
				retryTimer.Reset(delay)
			}
			select {
			case <-o.ctx.Done():
				if !retryTimer.Stop() {
					select {
					case <-retryTimer.C:
					default:
					}
				}
				o.finish(key, entry, version, false)
				return
			case <-entry.ctx.Done():
				if !retryTimer.Stop() {
					select {
					case <-retryTimer.C:
					default:
					}
				}
			case <-retryTimer.C:
			}
		}
		o.finish(key, entry, version, outcome.succeeded)
	}
}

func (o *runtimeRepairOwner) take() (runtimeRepairKey, followerRepair, *runtimeRepairEntry, uint64, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for len(o.ready) > 0 {
		key := o.ready[0]
		o.ready[0] = runtimeRepairKey{}
		o.ready = o.ready[1:]
		entry := o.pending[key]
		if entry == nil || !entry.queued || entry.running {
			continue
		}
		entry.queued = false
		entry.running = true
		o.running++
		return key, entry.repair, entry, entry.version, true
	}
	return runtimeRepairKey{}, followerRepair{}, nil, 0, false
}

type repairAttemptOutcome struct {
	next      uint64
	rewindTo  uint64
	succeeded bool
}

// repairBatchCollector aggregates per-item ExchangeReplicate outcomes for one
// batched repair chunk without allocating per-proposal channels or closures.
type repairBatchCollector struct {
	results   []ReplicateResult
	errs      []error
	remaining atomic.Int32
	done      chan struct{}
}

func newRepairBatchCollector(n int) *repairBatchCollector {
	c := &repairBatchCollector{
		results: make([]ReplicateResult, n),
		errs:    make([]error, n),
		done:    make(chan struct{}),
	}
	c.remaining.Store(int32(n))
	return c
}

func (c *repairBatchCollector) CompleteReplicate(index int, result ReplicateResult, err error) {
	c.results[index] = result
	c.errs[index] = err
	if c.remaining.Add(-1) == 0 {
		close(c.done)
	}
}

// retainProgress resumes a bounded repair page only within the exact work
// generation that proved it. Tail growth preserves progress; new gap evidence
// or authority replacement wins. Completion still requires the full version.
func (o *runtimeRepairOwner) retainProgress(key runtimeRepairKey, completed *runtimeRepairEntry, version uint64, next uint64) {
	o.retainOutcomeAndCountFailures(key, completed, version, repairAttemptOutcome{next: next})
}

func (o *runtimeRepairOwner) retainOutcomeAndCountFailures(key runtimeRepairKey, completed *runtimeRepairEntry, version uint64, outcome repairAttemptOutcome) uint8 {
	o.mu.Lock()
	defer o.mu.Unlock()
	entry := o.pending[key]
	if entry != completed || entry == nil {
		return 1
	}
	progressed := false
	if outcome.rewindTo > 0 && outcome.rewindTo < entry.repair.needFrom {
		entry.repair.needFrom = outcome.rewindTo
		progressed = true
	} else if entry.gapVersion <= version &&
		outcome.next > entry.repair.needFrom && outcome.next <= entry.repair.manifest.LastOffset {
		entry.repair.needFrom = outcome.next
		progressed = true
	}
	if outcome.succeeded || progressed {
		entry.consecutiveFailures = 0
		return 0
	}
	if entry.consecutiveFailures < 16 {
		entry.consecutiveFailures++
	}
	return entry.consecutiveFailures
}

func (o *runtimeRepairOwner) finish(key runtimeRepairKey, completed *runtimeRepairEntry, version uint64, succeeded bool) {
	o.mu.Lock()
	if o.running > 0 {
		o.running--
	}
	entry := o.pending[key]
	if entry != nil && entry == completed {
		entry.running = false
		switch {
		case o.ctx.Err() != nil:
			entry.cancel()
			delete(o.pending, key)
		case succeeded && entry.version == version:
			entry.cancel()
			delete(o.pending, key)
		default:
			entry.queued = true
			o.ready = append(o.ready, key)
			o.ensureWorkersLocked()
		}
		o.retireReleasedAuthorityLocked(key.channel)
	}
	o.mu.Unlock()
	o.signal()
}

func (o *runtimeRepairOwner) pendingCount() int {
	if o == nil {
		return 0
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.pending)
}

func (o *runtimeRepairOwner) Close(ctx context.Context) error {
	if o == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	o.mu.Lock()
	spawned := o.spawned
	o.mu.Unlock()
	if spawned == 0 {
		return nil
	}
	if ctx.Done() == nil {
		o.wg.Wait()
		return nil
	}
	done := make(chan struct{})
	goruntimeregistry.SafeGo(o.goroutines, goruntimeregistry.TaskChannelQuorumOwner, func() {
		o.wg.Wait()
		close(done)
	})
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (o *runtimeRepairOwner) repair(parent context.Context, repair followerRepair) (uint64, bool) {
	out := o.repairOutcome(parent, repair)
	return out.next, out.succeeded
}

func (o *runtimeRepairOwner) repairOutcome(parent context.Context, repair followerRepair) repairAttemptOutcome {
	ctx, cancel := context.WithTimeout(parent, o.timeout)
	defer cancel()
	loaded, ok := o.waitForRepairFrontier(ctx, repair)
	if !ok {
		return repairAttemptOutcome{next: repair.needFrom}
	}
	return o.repairFromFrontierOutcome(ctx, repair, loaded)
}

func (o *runtimeRepairOwner) waitForRepairFrontier(ctx context.Context, repair followerRepair) (LoadResult, bool) {
	indexes := []uint64(nil)
	if repair.needFrom > 1 {
		indexes = []uint64{repair.needFrom - 1}
	}
	batch := LoadBatch{Items: []LoadRequest{{
		ChannelKey: repair.channelKey, ChannelID: repair.channelID, ProbeIndexes: indexes,
	}}}
	loaded, err := o.store.Load(ctx, batch)
	if err == nil && len(loaded.Items) == 1 && loaded.Items[0].Err == nil &&
		loaded.Items[0].State.LEO >= repair.manifest.LastOffset && loaded.Items[0].State.LEO >= repair.needFrom {
		return loaded.Items[0], true
	}
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return LoadResult{}, false
		case <-ticker.C:
		}
		loaded, err = o.store.Load(ctx, batch)
		if err == nil && len(loaded.Items) == 1 && loaded.Items[0].Err == nil &&
			loaded.Items[0].State.LEO >= repair.manifest.LastOffset && loaded.Items[0].State.LEO >= repair.needFrom {
			return loaded.Items[0], true
		}
	}
}

func (o *runtimeRepairOwner) repairFromFrontier(ctx context.Context, repair followerRepair, loaded LoadResult) (uint64, bool) {
	out := o.repairFromFrontierOutcome(ctx, repair, loaded)
	return out.next, out.succeeded
}

func (o *runtimeRepairOwner) repairFromFrontierOutcome(ctx context.Context, repair followerRepair, loaded LoadResult) repairAttemptOutcome {
	from := repair.needFrom
	state := loaded.State
	previous := ch.EntryIdentity{}
	if repair.needFrom > 1 {
		if len(loaded.Entries) != 1 || !loaded.Entries[0].Present {
			return repairAttemptOutcome{next: from}
		}
		previous = loaded.Entries[0].Identity
	}
	through := repair.manifest.LastOffset
	localFetcher, hasLocalFetcher := o.store.(localRepairFetcher)
	maxAuthority := repairAuthorityID(repair)
	for from <= through {
		pageThrough := through
		if pageThrough-from >= maxRecoveryProbeIndexes {
			pageThrough = from + maxRecoveryProbeIndexes - 1
		}
		fetchReq := FetchRange{
			ChannelKey: repair.channelKey, ChannelID: repair.channelID, Expected: state,
			From: from, Through: pageThrough, Previous: previous, MaxBytes: o.maxPageBytes,
		}
		var page FetchRangeResult
		var hasPage bool
		if hasLocalFetcher {
			page = localFetcher.FetchForLocalRepair(ctx, fetchReq, maxAuthority)
			hasPage = true
		} else {
			pages := o.store.Fetch(ctx, []FetchRange{fetchReq})
			if len(pages) == 1 {
				page = pages[0]
				hasPage = true
			}
		}
		if !hasPage || page.Err != nil || len(page.Proposals) == 0 {
			// ErrStaleMeta proves expected is already behind the live store frontier;
			// resumeRepairAtVerifiedTail checks local.State != expected and would
			// only waste a network Probe RPC before failing. Retry with a fresh Load.
			if hasPage && errors.Is(page.Err, ch.ErrStaleMeta) {
				return repairAttemptOutcome{next: from}
			}
			next, ok := o.resumeRepairAtVerifiedTail(ctx, repair, state)
			return repairAttemptOutcome{next: next, succeeded: ok}
		}
		if page.State.LEO >= state.LEO && page.State.Committed >= state.Committed {
			state = page.State
		}
		maxChunkItems := min(o.peers.cfg.MaxBatchItems, o.peers.cfg.MaxTargetQueuedItems)
		if sa, ok := o.store.(*storeAdapter); ok && sa.cfg.MaxBatchItems > 0 && sa.cfg.MaxBatchItems < maxChunkItems {
			maxChunkItems = sa.cfg.MaxBatchItems
		}
		if maxChunkItems < 1 {
			maxChunkItems = 1
		}
		maxChunkBytes := min(o.peers.cfg.MaxBatchBytes, o.peers.cfg.MaxTargetQueuedBytes)
		if sa, ok := o.store.(*storeAdapter); ok && sa.cfg.MaxBatchBytes > 0 && sa.cfg.MaxBatchBytes < maxChunkBytes {
			maxChunkBytes = sa.cfg.MaxBatchBytes
		}
		committedCeiling := max(state.Committed, repair.committed)
		requests := make([]ReplicateRequest, 0, min(len(page.Proposals), maxChunkItems))
		for idx := 0; idx < len(page.Proposals); {
			requests = requests[:0]
			chunkBytes := 0
			for j := idx; j < len(page.Proposals) && len(requests) < maxChunkItems; j++ {
				proposal := page.Proposals[j]
				req := ReplicateRequest{
					ChannelKey: repair.channelKey, ChannelID: repair.channelID,
					Leader: repair.leader, Follower: repair.follower,
					Manifest: proposal.Manifest, Records: proposal.Records,
					Committed: minUint64(committedCeiling, proposal.Manifest.LastOffset),
					Writer:    repair.writer,
				}
				reqBytes := estimateReplicateRequestBytes(req)
				if len(requests) > 0 && chunkBytes+reqBytes > maxChunkBytes {
					break
				}
				requests = append(requests, req)
				chunkBytes += reqBytes
			}
			var collector *repairBatchCollector
			submitted := false
			for len(requests) > 0 {
				collector = newRepairBatchCollector(len(requests))
				err := o.peers.submitReplicateBatch(ctx, repair.follower, requests, collector)
				if err == nil {
					submitted = true
					break
				}
				if errors.Is(err, ch.ErrBackpressured) && len(requests) > 1 {
					requests = requests[:max(1, len(requests)/2)]
					continue
				}
				return repairAttemptOutcome{next: from}
			}
			if !submitted {
				return repairAttemptOutcome{next: from}
			}
			select {
			case <-ctx.Done():
				return repairAttemptOutcome{next: from}
			case <-collector.done:
			}
			if len(requests) > 1 && ctx.Err() == nil &&
				(collector.errs[0] != nil || collector.results[0].Status == ReplicateOutcomeUnknown || collector.results[0].Status == ReplicateBackpressured) {
				// A remote follower or store may enforce a tighter MaxBatchItems
				// or MaxBatchBytes limit than this leader; halve the chunk size
				// and retry in-place so heterogeneous limits still converge.
				maxChunkItems = max(1, len(requests)/2)
				continue
			}
			for i := range requests {
				if collector.errs[i] != nil {
					return repairAttemptOutcome{next: from}
				}
				result := collector.results[i]
				if !result.Status.Durable() {
					if i == 0 && result.Status == ReplicateNeedFrom && result.NeedFrom > 0 && result.NeedFrom < from {
						return repairAttemptOutcome{next: from, rewindTo: result.NeedFrom}
					}
					return repairAttemptOutcome{next: from}
				}
				proposal := page.Proposals[idx+i]
				o.recordProof(repair.channelKey, repairAuthorityID(repair), repair.follower, proposal.Manifest.LastOffset, requests[i].Committed)
				from = proposal.Manifest.LastOffset + 1
			}
			idx += len(requests)
		}
		return repairAttemptOutcome{next: from, succeeded: from > through}
	}
	return repairAttemptOutcome{next: from, succeeded: true}
}

// resumeRepairAtVerifiedTail handles an unavailable original prefix without
// weakening exact replication. A matching durable tail proves only that this
// follower already has the prefix; it supplies neither authority nor a vote.
// One peer probe and one local identity read bound this fallback turn.
func (o *runtimeRepairOwner) resumeRepairAtVerifiedTail(ctx context.Context, repair followerRepair, expected ReplicaState) (uint64, bool) {
	from := repair.needFrom
	request := ProbeRequest{ChannelKey: repair.channelKey, ChannelID: repair.channelID, Leader: repair.leader, Follower: repair.follower}
	completion := make(chan recoveryProbeCompletion, 1)
	if err := o.peers.submitProbe(ctx, repair.follower, request, func(result ProbeResult, err error) {
		completion <- recoveryProbeCompletion{result: result, err: err}
	}); err != nil {
		return from, false
	}
	var follower ReplicaState
	select {
	case <-ctx.Done():
		return from, false
	case done := <-completion:
		if done.err != nil || !validPeerProbeResult(request, done.result) {
			return from, false
		}
		follower = done.result.State
	}
	through := repair.manifest.LastOffset
	if follower.LEO < from || follower.LEO > through {
		return from, false
	}
	local, err := loadRecoveryReplicaState(ctx, o.store, repair.channelKey, repair.channelID, []uint64{follower.LEO})
	if err != nil || ctx.Err() != nil || local.State != expected || len(local.Entries) != 1 ||
		!local.Entries[0].Present || local.Entries[0].Identity != follower.TailIdentity {
		return from, false
	}
	o.recordProof(repair.channelKey, repairAuthorityID(repair), repair.follower, follower.LEO, minUint64(follower.Committed, follower.LEO))
	if follower.LEO < through {
		return follower.LEO + 1, false
	}
	if follower.Committed >= minUint64(max(expected.Committed, repair.committed), through) {
		return from, true
	}
	// The bytes may be durable before their commit checkpoint. Replay the final
	// exact proposal to carry HW; LEO alone cannot complete that obligation.
	return max(from, repair.manifest.BaseOffset+1), false
}

func (o *runtimeRepairOwner) recordProof(key ch.ChannelKey, authority AuthorityID, voter ch.NodeID, durableThrough, committedThrough uint64) {
	if o == nil || o.onProof == nil {
		return
	}
	o.onProof(key, authority, voter, durableThrough, committedThrough)
}

func minUint64(left, right uint64) uint64 {
	if left < right {
		return left
	}
	return right
}
