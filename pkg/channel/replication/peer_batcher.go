package replication

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
)

var (
	errInvalidExchangeResult = errors.New("channel replication: invalid exchange result")
	errPeerOutcomeUnknown    = errors.New("channel replication: peer outcome unknown")
	errPeerExchangePanic     = errors.New("channel replication: peer exchange panic")
)

// peerExecutor accepts one asynchronous target owner. Submit must not execute
// task inline; a nil result transfers exactly one future invocation.
type peerExecutor interface {
	Submit(task func()) error
}

type peerBatcherConfig struct {
	Link     PeerLink
	Executor peerExecutor
	Observer StageObserver
	// CallbackExecutor accepts terminal tasks independently from network I/O.
	CallbackExecutor peerExecutor
	// CallbackWorkers declares the global bound for callback-owner execution.
	CallbackWorkers int
	// OnChannelIdle runs outside mu after the last admitted item, including its
	// terminal callback, retires. It grants no durability or authority evidence.
	OnChannelIdle func(ch.ChannelKey)
	// OwnerContext and ExchangeTimeout bound accepted work independently from
	// the caller that submitted it.
	OwnerContext    context.Context
	ExchangeTimeout time.Duration

	MaxBatchItems int
	MaxBatchBytes int
	// MaxTargetFlight bounds concurrent batches to one target. Channel keys remain serialized.
	MaxTargetFlight int
	MaxQueuedItems  int
	MaxQueuedBytes  int
	// Per-target bounds prevent one unavailable follower from consuming the
	// entire global ownership budget.
	MaxTargetQueuedItems int
	MaxTargetQueuedBytes int

	// UrgentCoalesceWindow bounds adaptive per-peer micro-coalescing for
	// urgent ExchangeReplicate items while another RPC to that peer is already
	// in flight. Zero disables pacing (preserving synchronous unit-test stepping).
	UrgentCoalesceWindow     time.Duration
	UrgentCoalesceFlushItems int
	UrgentCoalesceFlushBytes int
}

const (
	defaultUrgentCoalesceFlushItems = 24
	defaultUrgentCoalesceFlushBytes = 256 << 10
)

type peerBatcher struct {
	cfg peerBatcherConfig

	mu         sync.Mutex
	targets    map[ch.NodeID]*peerTargetQueue
	targetFree []*peerTargetQueue
	ownedItems int
	ownedBytes int
	// ownedByChannel shares the existing item bound and retains a key only
	// through its last queued, in-flight or callback-owned peer item.
	ownedByChannel map[ch.ChannelKey]int
	nextID         atomic.Uint64
	// callbackReady is a global FIFO of eligible Channel heads. Accepted and
	// executing tasks share callbackOwners until the original callback returns.
	callbackReady     []peerCallbackKey
	callbackReadyHead int
	callbackOwners    int
	// publishKeys reuses the temporary ChannelKey slice across >16-item
	// publishCallbacks batches under b.mu, cleared before returning.
	publishKeys []ch.ChannelKey
	stopping    bool
	progress    chan struct{}
	// scratchMu guards instance-scoped reusable peerDrainScratch buffers so
	// hot peer workers survive GC cycles without repeatedly reallocating large
	// ExchangeItemResult and peerExchangeResult slices. bgScratchFree isolates
	// background trailing workers from foreground workers so larger trailing
	// batches never inflate foreground scratch capacities.
	scratchMu     sync.Mutex
	scratchFree   []*peerDrainScratch
	bgScratchFree []*peerDrainScratch
	scratchClosed bool

	// exchangeTimers pools reusable AfterFunc timers scoped to cfg.OwnerContext.
	exchangeTimers *ownerTimeoutPool

	// paceTimers holds one instance-scoped reusable timer per peer target for
	// adaptive urgent ExchangeReplicate micro-coalescing (never pooled globally).
	paceTimers map[ch.NodeID]*time.Timer
}

var (
	peerCallbackEnvelopePool sync.Pool
	peerCallbackQueuePool    = sync.Pool{
		New: func() any {
			return new(peerCallbackQueue)
		},
	}
)

const (
	// Retain up to 2x MaxExchangeBatchItems on recycled peerTargetQueue slices
	// so power-of-two slice growth on 256-item bursts does not discard and
	// reallocate urgent/deferred queues on every burst.
	maxRetainedPeerQueueCap   = MaxExchangeBatchItems * 2
	maxRetainedPeerTargetFree = 16
)

func borrowPeerCallbackEnvelope() *peerCallbackEnvelope {
	if raw := peerCallbackEnvelopePool.Get(); raw != nil {
		return raw.(*peerCallbackEnvelope)
	}
	env := new(peerCallbackEnvelope)
	env.runFn = env.run
	return env
}

func (b *peerBatcher) borrowTargetLocked() *peerTargetQueue {
	if n := len(b.targetFree); n > 0 {
		q := b.targetFree[n-1]
		b.targetFree[n-1] = nil
		b.targetFree = b.targetFree[:n-1]
		return q
	}
	q := &peerTargetQueue{
		urgent:     make([]queuedPeerItem, 0, 16),
		deferred:   make([]queuedPeerItem, 0, 16),
		background: make([]queuedPeerItem, 0, 8),
		inflight:   make(map[ch.ChannelKey]struct{}, 8),
		callbacks:  make(map[ch.ChannelKey]*peerCallbackQueue, 8),
	}
	q.drainUrgentFn = q.runDrainUrgent
	q.drainBackgroundFn = q.runDrainBackground
	return q
}

func (b *peerBatcher) releaseTargetLocked(node ch.NodeID, target *peerTargetQueue) {
	delete(b.targets, node)
	if target == nil || target.ownedItems != 0 || target.workerCount() != 0 ||
		len(target.urgent) != 0 || len(target.deferred) != 0 || len(target.background) != 0 ||
		len(target.inflight) != 0 || target.probeInflight != 0 || len(target.callbacks) != 0 {
		return
	}
	if cap(target.urgent) > maxRetainedPeerQueueCap {
		target.urgent = nil
	} else {
		target.urgent = target.urgent[:0]
	}
	if cap(target.deferred) > maxRetainedPeerQueueCap {
		target.deferred = nil
	} else {
		target.deferred = target.deferred[:0]
	}
	if cap(target.background) > maxRetainedPeerQueueCap {
		target.background = nil
	} else {
		target.background = target.background[:0]
	}
	target.ownedBytes = 0
	target.urgentBytes = 0
	target.urgentReplicateCount = 0
	target.urgentReplicateBytes = 0
	target.urgentProbeCount = 0
	target.urgentProbeBytes = 0
	target.urgentPendingWorkers = 0
	target.probeInflight = 0
	target.nextUrgentDispatchAt = time.Time{}
	target.nextProbeDispatchAt = time.Time{}
	target.urgentPaceDeadline = time.Time{}
	b.stopUrgentPaceLocked(node, target)
	target.owner = nil
	target.node = 0
	if len(target.blockedScratch) > 0 {
		clear(target.blockedScratch)
	}
	target.blockedScratch = nil
	if len(target.trailingCount) > 0 {
		clear(target.trailingCount)
	}
	target.trailingCount = nil
	if !b.stopping && len(b.targetFree) < maxRetainedPeerTargetFree {
		b.targetFree = append(b.targetFree, target)
	}
}

const maxRetainedPeerBlockedCap = 256

type peerTargetQueue struct {
	owner                *peerBatcher
	node                 ch.NodeID
	drainUrgentFn        func()
	drainBackgroundFn    func()
	urgent               []queuedPeerItem
	urgentBytes          int
	urgentReplicateCount int
	urgentReplicateBytes int
	urgentProbeCount     int
	urgentProbeBytes     int
	deferred             []queuedPeerItem
	background           []queuedPeerItem
	urgentWorkers        int
	urgentPendingWorkers int
	backgroundWorkers    int
	probeInflight        int
	nextUrgentDispatchAt time.Time
	nextProbeDispatchAt  time.Time
	urgentPaceDeadline   time.Time
	urgentPaceArmed      bool
	inflight             map[ch.ChannelKey]struct{}
	// blockedScratch reuses the temporary per-scan blocked-channel set under
	// peerBatcher.mu across ensureTargetWorkersLocked and takeBatchInto.
	blockedScratch map[ch.ChannelKey]struct{}
	// trailingCount tracks how many items for each Channel currently sit in
	// deferred+background so urgent writes check trailing presence in O(1).
	trailingCount map[ch.ChannelKey]int
	ownedItems    int
	ownedBytes    int
	// callbacks retains each exact terminal envelope through callback return.
	callbacks map[ch.ChannelKey]*peerCallbackQueue
}

func (q *peerTargetQueue) runDrainUrgent() {
	q.owner.drainTarget(q.node, peerWorkUrgent)
}

func (q *peerTargetQueue) runDrainBackground() {
	q.owner.drainTarget(q.node, peerWorkBackground)
}

type peerCallbackKey struct {
	node    ch.NodeID
	channel ch.ChannelKey
}

type peerCallbackQueue struct {
	inline  [4]*peerCallbackEnvelope
	items   []*peerCallbackEnvelope
	head    int
	running bool
	ready   bool
}

func (q *peerCallbackQueue) pendingLen() int {
	return len(q.items) - q.head
}

func (q *peerCallbackQueue) push(envelope *peerCallbackEnvelope) {
	if q.items == nil {
		q.items = q.inline[:0]
	}
	q.items = append(q.items, envelope)
}

func (q *peerCallbackQueue) popHead() *peerCallbackEnvelope {
	envelope := q.items[q.head]
	q.items[q.head] = nil
	q.head++
	if q.head == len(q.items) {
		q.items = q.inline[:0]
		q.head = 0
	}
	return envelope
}

// peerCallbackEnvelope owns only one returned item, never its sibling batch.
type peerCallbackEnvelope struct {
	batcher *peerBatcher
	key     peerCallbackKey
	runFn   func()
	item    queuedPeerItem
	result  peerExchangeResult
	err     error
}

func (e *peerCallbackEnvelope) run() {
	e.batcher.runCallback(e.key, e)
}

type peerWorkClass uint8

const (
	peerWorkUrgent peerWorkClass = iota + 1
	peerWorkBackground
)

func (q *peerTargetQueue) workerCount() int {
	if q == nil {
		return 0
	}
	return q.urgentWorkers + q.backgroundWorkers
}

// replicateBatchReceiver receives per-item terminal outcomes for a batched
// ExchangeReplicate submission without per-item channel or closure allocations.
type replicateBatchReceiver interface {
	CompleteReplicate(index int, result ReplicateResult, err error)
}

type queuedPeerItem struct {
	requestID         uint64
	fundingNonce      uint64
	completeFunding   func(StorageFundingResult, error)
	kind              ExchangeKind
	replicate         ReplicateRequest
	probe             *ProbeRequest
	fetch             *FetchRequest
	bytes             int
	completeReplicate func(ReplicateResult, error)
	replicateReceiver replicateBatchReceiver
	callbackIndex     int
	completeProbe     func(ProbeResult, error)
	completeFetch     func(FetchResult, error)
	queuedAt          time.Time
}

func (i *queuedPeerItem) channelKey() ch.ChannelKey {
	switch i.kind {
	case ExchangeReplicate, ExchangeStoragePrepare, ExchangeStorageCancel:
		return i.replicate.ChannelKey
	case ExchangeProbe:
		if i.probe == nil {
			return ""
		}
		return i.probe.ChannelKey
	case ExchangeFetch:
		if i.fetch == nil {
			return ""
		}
		return i.fetch.ChannelKey
	default:
		return ""
	}
}

type peerExchangeResult struct {
	replicate ReplicateResult
	funding   *StorageFundingResult
	probe     *ProbeResult
	fetch     *FetchResult
}

func newPeerBatcher(cfg peerBatcherConfig) (*peerBatcher, error) {
	if cfg.MaxTargetFlight == 0 {
		cfg.MaxTargetFlight = defaultRuntimePeerTargetFlight
	}
	if cfg.CallbackExecutor == nil {
		cfg.CallbackExecutor = cfg.Executor
	}
	if cfg.CallbackWorkers == 0 {
		cfg.CallbackWorkers = defaultRuntimePeerWorkers
	}
	if cfg.Link == nil || cfg.Executor == nil || cfg.OwnerContext == nil || cfg.OwnerContext.Err() != nil || cfg.ExchangeTimeout <= 0 ||
		cfg.MaxTargetFlight <= 0 || cfg.CallbackExecutor == nil || cfg.CallbackWorkers <= 0 ||
		cfg.MaxBatchItems <= 0 || cfg.MaxBatchBytes <= 0 ||
		cfg.MaxQueuedItems < cfg.MaxBatchItems || cfg.MaxQueuedBytes < cfg.MaxBatchBytes ||
		cfg.MaxTargetQueuedItems < cfg.MaxBatchItems || cfg.MaxTargetQueuedItems > cfg.MaxQueuedItems-cfg.MaxBatchItems ||
		cfg.MaxTargetQueuedBytes < cfg.MaxBatchBytes || cfg.MaxTargetQueuedBytes > cfg.MaxQueuedBytes-cfg.MaxBatchBytes {
		return nil, ch.ErrInvalidConfig
	}
	return &peerBatcher{
		cfg:            cfg,
		targets:        make(map[ch.NodeID]*peerTargetQueue),
		ownedByChannel: make(map[ch.ChannelKey]int),
		progress:       make(chan struct{}, 1),
		exchangeTimers: newOwnerTimeoutPool(cfg.OwnerContext, max(16, cfg.MaxTargetFlight*8)),
	}, nil
}

// submit admits one immutable follower write. A nil result transfers exactly
// one completion callback to the target owner; caller cancellation after this
// boundary does not revoke durability ownership.
func (b *peerBatcher) submit(ctx context.Context, node ch.NodeID, request ReplicateRequest, complete func(ReplicateResult, error)) error {
	if b == nil || ctx == nil || node == 0 || complete == nil || !request.Valid() || request.Follower != node {
		return ch.ErrInvalidConfig
	}
	return b.enqueue(ctx, node, queuedPeerItem{
		kind: ExchangeReplicate, replicate: request,
		bytes: estimateReplicateRequestBytes(request), completeReplicate: complete,
	}, false)
}

// submitDeferred admits one trailing follower write without immediately
// scheduling transport. The runtime's single bounded flusher promotes all
// accepted trailing writes as one batching wave.
func (b *peerBatcher) submitDeferred(ctx context.Context, node ch.NodeID, request ReplicateRequest, complete func(ReplicateResult, error)) error {
	if b == nil || ctx == nil || node == 0 || complete == nil || !request.Valid() || request.Follower != node {
		return ch.ErrInvalidConfig
	}
	return b.enqueue(ctx, node, queuedPeerItem{
		kind: ExchangeReplicate, replicate: request,
		bytes: estimateReplicateRequestBytes(request), completeReplicate: complete,
	}, true)
}

// submitProbe admits one immutable read-only recovery probe under the same
// per-target and global ownership bounds as data-bearing replication.
func (b *peerBatcher) submitProbe(ctx context.Context, node ch.NodeID, request ProbeRequest, complete func(ProbeResult, error)) error {
	if b == nil || ctx == nil || node == 0 || complete == nil || !request.Valid() || request.Follower != node {
		return ch.ErrInvalidConfig
	}
	request.Indexes = append([]uint64(nil), request.Indexes...)
	reqCopy := request
	return b.enqueue(ctx, node, queuedPeerItem{
		kind: ExchangeProbe, probe: &reqCopy,
		bytes: estimateProbeRequestBytes(request), completeProbe: complete,
	}, false)
}

// submitFetch admits one immutable recovery donor read under the same bounded
// per-target ownership as replication and probes.
func (b *peerBatcher) submitFetch(ctx context.Context, node ch.NodeID, request FetchRequest, complete func(FetchResult, error)) error {
	if b == nil || ctx == nil || node == 0 || complete == nil || !request.Valid() || request.Follower != node {
		return ch.ErrInvalidConfig
	}
	reqCopy := request
	return b.enqueue(ctx, node, queuedPeerItem{
		kind: ExchangeFetch, fetch: &reqCopy,
		bytes: estimateFetchRequestBytes(request), completeFetch: complete,
	}, false)
}

// submitReplicateBatch atomically admits one bounded sequence of immutable
// follower writes for urgent delivery so consecutive same-Channel repair
// proposals travel in a single ExchangeBatch RPC and commit in one follower sync.
func (b *peerBatcher) submitReplicateBatch(ctx context.Context, node ch.NodeID, requests []ReplicateRequest, receiver replicateBatchReceiver) error {
	if b == nil || ctx == nil || node == 0 || receiver == nil || len(requests) == 0 {
		return ch.ErrInvalidConfig
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.cfg.OwnerContext.Err() != nil {
		return ch.ErrClosed
	}
	n := len(requests)
	if n > b.cfg.MaxBatchItems || n > b.cfg.MaxQueuedItems || n > b.cfg.MaxTargetQueuedItems {
		return ch.ErrBackpressured
	}
	var bytesStack [16]int
	itemBytes := bytesStack[:0]
	if n > len(bytesStack) {
		itemBytes = make([]int, 0, n)
	}
	totalBytes := 0
	for i := range requests {
		req := requests[i]
		if !req.Valid() || req.Follower != node {
			return ch.ErrInvalidConfig
		}
		sz := estimateReplicateRequestBytes(req)
		if sz > b.cfg.MaxBatchBytes || totalBytes > b.cfg.MaxBatchBytes-sz || totalBytes > b.cfg.MaxQueuedBytes-sz {
			return ch.ErrBackpressured
		}
		itemBytes = append(itemBytes, sz)
		totalBytes += sz
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.cfg.OwnerContext.Err() != nil || b.stopping {
		return ch.ErrClosed
	}
	if b.ownedItems > b.cfg.MaxQueuedItems-n || b.ownedBytes > b.cfg.MaxQueuedBytes-totalBytes {
		return ch.ErrBackpressured
	}
	target := b.targets[node]
	if target != nil && (target.ownedItems > b.cfg.MaxTargetQueuedItems-n || target.ownedBytes > b.cfg.MaxTargetQueuedBytes-totalBytes) {
		return ch.ErrBackpressured
	}
	if target == nil {
		if totalBytes > b.cfg.MaxTargetQueuedBytes {
			return ch.ErrBackpressured
		}
		target = b.borrowTargetLocked()
		target.owner = b
		target.node = node
		b.targets[node] = target
	}
	baseID := b.nextID.Add(uint64(n)) - uint64(n)
	now := time.Now()
	startIdx := len(target.urgent)
	for i := range requests {
		req := requests[i]
		target.urgent = append(target.urgent, queuedPeerItem{
			requestID:         baseID + uint64(i) + 1,
			kind:              ExchangeReplicate,
			replicate:         req,
			bytes:             itemBytes[i],
			replicateReceiver: receiver,
			callbackIndex:     i,
			queuedAt:          now,
		})
		b.ownedByChannel[req.ChannelKey]++
	}
	target.addUrgentStatsLocked(ExchangeReplicate, n, totalBytes)
	target.ownedItems += n
	target.ownedBytes += totalBytes
	b.ownedItems += n
	b.ownedBytes += totalBytes
	if err := b.ensureTargetWorkersLocked(node, target); err != nil {
		if target.urgentWorkers > 0 {
			return nil
		}
		clear(target.urgent[startIdx:])
		target.urgent = target.urgent[:startIdx]
		target.subUrgentStatsLocked(ExchangeReplicate, n, totalBytes)
		target.ownedItems -= n
		target.ownedBytes -= totalBytes
		b.ownedItems -= n
		b.ownedBytes -= totalBytes
		for i := range requests {
			b.releaseChannelItemLocked(requests[i].ChannelKey)
		}
		if target.ownedItems == 0 {
			b.releaseTargetLocked(node, target)
		}
		return err
	}
	return nil
}

func (q *peerTargetQueue) addUrgentStatsLocked(kind ExchangeKind, count, bytes int) {
	q.urgentBytes += bytes
	switch kind {
	case ExchangeReplicate:
		q.urgentReplicateCount += count
		q.urgentReplicateBytes += bytes
	case ExchangeProbe:
		q.urgentProbeCount += count
		q.urgentProbeBytes += bytes
	}
}

func (q *peerTargetQueue) subUrgentStatsLocked(kind ExchangeKind, count, bytes int) {
	q.urgentBytes -= bytes
	if q.urgentBytes < 0 || len(q.urgent) == 0 {
		q.urgentBytes = 0
	}
	switch kind {
	case ExchangeReplicate:
		q.urgentReplicateCount -= count
		q.urgentReplicateBytes -= bytes
		if q.urgentReplicateCount <= 0 || len(q.urgent) == 0 {
			q.urgentReplicateCount = 0
			q.urgentReplicateBytes = 0
		} else if q.urgentReplicateBytes < 0 {
			q.urgentReplicateBytes = 0
		}
	case ExchangeProbe:
		q.urgentProbeCount -= count
		q.urgentProbeBytes -= bytes
		if q.urgentProbeCount <= 0 || len(q.urgent) == 0 {
			q.urgentProbeCount = 0
			q.urgentProbeBytes = 0
		} else if q.urgentProbeBytes < 0 {
			q.urgentProbeBytes = 0
		}
	}
}

func (q *peerTargetQueue) incTrailingCountLocked(key ch.ChannelKey, n int) {
	if n <= 0 {
		return
	}
	if q.trailingCount == nil {
		q.trailingCount = make(map[ch.ChannelKey]int, 8)
	}
	q.trailingCount[key] += n
}

func (q *peerTargetQueue) decTrailingCountLocked(key ch.ChannelKey, n int) {
	if n <= 0 || q.trailingCount == nil {
		return
	}
	if rem := q.trailingCount[key] - n; rem <= 0 {
		delete(q.trailingCount, key)
	} else {
		q.trailingCount[key] = rem
	}
}

func sameReplicateAuthority(earlier, incoming ReplicateRequest) bool {
	return earlier.Writer == incoming.Writer &&
		earlier.Manifest.ChannelEpoch == incoming.Manifest.ChannelEpoch &&
		earlier.Manifest.LeaderTerm == incoming.Manifest.LeaderTerm &&
		earlier.Manifest.FenceVersion == incoming.Manifest.FenceVersion
}

// promoteTrailingForChannelLocked moves earlier contiguous same-authority
// trailing writes for key from background then deferred onto target.urgent so
// an urgent hedge does not overtake queued trailing proposals and trigger a
// follower NeedFrom gap. Ownership counts remain unchanged.
func (q *peerTargetQueue) promoteTrailingForChannelLocked(key ch.ChannelKey, incoming ReplicateRequest) (int, int) {
	if q.trailingCount == nil || q.trailingCount[key] == 0 {
		return 0, 0
	}
	promoted := 0
	promotedBytes := 0
	extract := func(src []queuedPeerItem) []queuedPeerItem {
		if len(src) == 0 {
			return src
		}
		kept := src[:0]
		for i := range src {
			candidate := src[i]
			if candidate.kind == ExchangeReplicate &&
				candidate.channelKey() == key &&
				sameReplicateAuthority(candidate.replicate, incoming) &&
				candidate.replicate.Manifest.LastOffset <= incoming.Manifest.BaseOffset {
				q.urgent = append(q.urgent, candidate)
				promoted++
				promotedBytes += candidate.bytes
				continue
			}
			kept = append(kept, candidate)
		}
		clear(src[len(kept):])
		return kept
	}
	q.background = extract(q.background)
	q.deferred = extract(q.deferred)
	if promoted > 0 {
		q.addUrgentStatsLocked(ExchangeReplicate, promoted, promotedBytes)
		q.decTrailingCountLocked(key, promoted)
	}
	return promoted, promotedBytes
}

func (b *peerBatcher) enqueue(ctx context.Context, node ch.NodeID, item queuedPeerItem, deferred bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.cfg.OwnerContext.Err() != nil {
		return ch.ErrClosed
	}
	if item.bytes > b.cfg.MaxBatchBytes || item.bytes > b.cfg.MaxQueuedBytes {
		return ch.ErrBackpressured
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.cfg.OwnerContext.Err() != nil || b.stopping {
		return ch.ErrClosed
	}
	if b.ownedItems >= b.cfg.MaxQueuedItems || b.ownedBytes+item.bytes > b.cfg.MaxQueuedBytes {
		return ch.ErrBackpressured
	}
	target := b.targets[node]
	if target != nil && (target.ownedItems >= b.cfg.MaxTargetQueuedItems || target.ownedBytes+item.bytes > b.cfg.MaxTargetQueuedBytes) {
		return ch.ErrBackpressured
	}
	if target == nil {
		if item.bytes > b.cfg.MaxTargetQueuedBytes {
			return ch.ErrBackpressured
		}
		target = b.borrowTargetLocked()
		target.owner = b
		target.node = node
		b.targets[node] = target
	}
	item.requestID = b.nextID.Add(1)
	item.queuedAt = time.Now()
	key := item.channelKey()
	promotedCount := 0
	promotedBytes := 0
	if deferred {
		target.deferred = append(target.deferred, item)
		target.incTrailingCountLocked(key, 1)
	} else {
		if item.kind == ExchangeReplicate {
			promotedCount, promotedBytes = target.promoteTrailingForChannelLocked(key, item.replicate)
		}
		target.urgent = append(target.urgent, item)
		target.addUrgentStatsLocked(item.kind, 1, item.bytes)
	}
	target.ownedItems++
	target.ownedBytes += item.bytes
	b.ownedItems++
	b.ownedBytes += item.bytes
	b.ownedByChannel[key]++
	if deferred {
		return nil
	}
	if err := b.ensureTargetWorkersLocked(node, target); err != nil {
		if target.urgentWorkers > 0 {
			return nil
		}
		last := len(target.urgent) - 1
		target.urgent[last] = queuedPeerItem{}
		target.urgent = target.urgent[:last]
		target.subUrgentStatsLocked(item.kind, 1, item.bytes)
		if promotedCount > 0 {
			// Restore promoted trailing writes ahead of any later background items
			// for the same Channel so rollback preserves exact FIFO order.
			promotedStart := len(target.urgent) - promotedCount
			restored := make([]queuedPeerItem, promotedCount+len(target.background))
			copy(restored, target.urgent[promotedStart:])
			copy(restored[promotedCount:], target.background)
			clear(target.urgent[promotedStart:])
			target.urgent = target.urgent[:promotedStart]
			target.background = restored
			target.subUrgentStatsLocked(ExchangeReplicate, promotedCount, promotedBytes)
			target.incTrailingCountLocked(key, promotedCount)
		}
		target.ownedItems--
		target.ownedBytes -= item.bytes
		b.ownedItems--
		b.ownedBytes -= item.bytes
		b.releaseChannelItemLocked(key)
		if target.ownedItems == 0 {
			b.releaseTargetLocked(node, target)
		}
		return err
	}
	return nil
}

// flushDeferred promotes every accepted trailing write and schedules bounded
// per-target owners. A scheduling failure leaves promoted work owned so a
// later flush can retry without losing callbacks.
func (b *peerBatcher) flushDeferred() error {
	if b == nil {
		return ch.ErrInvalidConfig
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cfg.OwnerContext.Err() != nil {
		return ch.ErrClosed
	}
	return b.progressPendingLocked()
}

// progressPendingLocked retries only already-accepted work. The cleanup owner
// may use it after I/O cancellation while both executors are still open.
func (b *peerBatcher) progressPendingLocked() error {
	var flushErr error
	for node, target := range b.targets {
		if len(target.deferred) > 0 {
			target.background = append(target.background, target.deferred...)
			clear(target.deferred)
			if cap(target.deferred) <= maxRetainedPeerQueueCap {
				target.deferred = target.deferred[:0]
			} else {
				target.deferred = nil
			}
		}
		if err := b.ensureTargetWorkersLocked(node, target); err != nil {
			flushErr = errors.Join(flushErr, err)
		}
	}
	if err := b.scheduleCallbacksLocked(); err != nil {
		flushErr = errors.Join(flushErr, err)
	}
	return flushErr
}

func (b *peerBatcher) stopAdmission() {
	b.mu.Lock()
	b.stopping = true
	for node, target := range b.targets {
		b.stopUrgentPaceLocked(node, target)
	}
	_ = b.progressPendingLocked()
	b.mu.Unlock()
}

// drainAccepted keeps the original cleanup owner until every accepted I/O and
// terminal task has returned. Executor refusal retains debt for the next retry.
func (b *peerBatcher) drainAccepted() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	_ = b.progressPendingLocked()
	if b.ownedItems != 0 || b.ownedBytes != 0 || b.callbackOwners != 0 {
		return false
	}
	for _, target := range b.targets {
		if target.workerCount() != 0 || len(target.inflight) != 0 {
			return false
		}
	}
	if b.stopping {
		clear(b.targetFree)
		b.targetFree = nil
		b.scratchMu.Lock()
		b.scratchClosed = true
		b.scratchFree = nil
		b.bgScratchFree = nil
		b.scratchMu.Unlock()
		b.closePaceTimersLocked()
		if b.exchangeTimers != nil {
			b.exchangeTimers.close()
		}
	}
	return true
}

func (b *peerBatcher) closePaceTimersLocked() {
	for node, timer := range b.paceTimers {
		if timer != nil {
			timer.Stop()
		}
		if target := b.targets[node]; target != nil {
			target.urgentPaceArmed = false
			target.urgentPaceDeadline = time.Time{}
		}
	}
	b.paceTimers = nil
}

func (b *peerBatcher) closeTimers() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.closePaceTimersLocked()
	clear(b.publishKeys)
	b.publishKeys = nil
	b.mu.Unlock()
	if b.exchangeTimers != nil {
		b.exchangeTimers.close()
	}
}

func (b *peerBatcher) urgentFlushItems() int {
	if b.cfg.UrgentCoalesceFlushItems > 0 {
		return b.cfg.UrgentCoalesceFlushItems
	}
	return defaultUrgentCoalesceFlushItems
}

func (b *peerBatcher) urgentFlushBytes() int {
	if b.cfg.UrgentCoalesceFlushBytes > 0 {
		return b.cfg.UrgentCoalesceFlushBytes
	}
	return defaultUrgentCoalesceFlushBytes
}

// urgentKindPaceDeadlineLocked returns the active micro-coalesce deadline for
// kind on target, or ok=false when kind must dispatch immediately (0ms).
// ExchangeReplicate paces behind any in-flight exchange; ExchangeProbe
// dispatches immediately when no probe batch is in flight (0ms cold install)
// and paces only when another ExchangeProbe batch is already in flight.
func (b *peerBatcher) urgentKindPaceDeadlineLocked(target *peerTargetQueue, kind ExchangeKind) (time.Time, bool) {
	if b.cfg.UrgentCoalesceWindow <= 0 || b.stopping || target == nil {
		return time.Time{}, false
	}
	switch kind {
	case ExchangeReplicate:
		if len(target.inflight) == 0 {
			return time.Time{}, false
		}
		return target.nextUrgentDispatchAt, true
	case ExchangeProbe:
		if target.probeInflight == 0 {
			return time.Time{}, false
		}
		return target.nextProbeDispatchAt, true
	default:
		return time.Time{}, false
	}
}

// isUrgentKindDispatchableNowLocked reports whether kind may dispatch right now
// using strictly per-kind flush counts/bytes so ExchangeReplicate bursts never
// falsely trigger premature 1-item ExchangeProbe flushes (and vice versa).
func (b *peerBatcher) isUrgentKindDispatchableNowLocked(target *peerTargetQueue, kind ExchangeKind, now time.Time) bool {
	deadline, paced := b.urgentKindPaceDeadlineLocked(target, kind)
	if !paced {
		return true
	}
	switch kind {
	case ExchangeReplicate:
		if target.urgentReplicateCount >= b.urgentFlushItems() || target.urgentReplicateBytes >= b.urgentFlushBytes() {
			return true
		}
	case ExchangeProbe:
		if target.urgentProbeCount >= b.urgentFlushItems() || target.urgentProbeBytes >= b.urgentFlushBytes() {
			return true
		}
	}
	return !now.Before(deadline)
}

// selectUrgentDispatchKindLocked chooses the first structurally ready and
// currently dispatchable kind in target.urgent without allowing a paced kind
// at target.urgent[0] to head-of-line block an independent ready kind behind
// it, while strictly preserving same-Channel FIFO ordering across kinds.
// When no ready kind is dispatchable yet, nextDeadline is the earliest active
// pace deadline among structurally ready kinds.
func (b *peerBatcher) selectUrgentDispatchKindLocked(target *peerTargetQueue, now time.Time) (ExchangeKind, bool, time.Time) {
	if target == nil || len(target.urgent) == 0 {
		return 0, false, time.Time{}
	}
	if b.cfg.UrgentCoalesceWindow <= 0 || b.stopping {
		if peerQueueHasReadyItemWithScratch(target.urgent, target.inflight, &target.blockedScratch) {
			return target.urgent[0].kind, true, time.Time{}
		}
		return 0, false, time.Time{}
	}
	var (
		seenChannels map[ch.ChannelKey]struct{}
		nextDeadline time.Time
	)
	defer func() {
		if seenChannels != nil {
			if len(seenChannels) > maxRetainedPeerBlockedCap {
				target.blockedScratch = nil
			} else {
				clear(seenChannels)
			}
		}
	}()
	for i := range target.urgent {
		item := target.urgent[i]
		key := item.channelKey()
		if _, busy := target.inflight[key]; busy {
			continue
		}
		if _, seen := seenChannels[key]; seen {
			continue
		}
		if b.isUrgentKindDispatchableNowLocked(target, item.kind, now) {
			return item.kind, true, time.Time{}
		}
		if d, ok := b.urgentKindPaceDeadlineLocked(target, item.kind); ok {
			if nextDeadline.IsZero() || d.Before(nextDeadline) {
				nextDeadline = d
			}
		}
		seenChannels = blockPeerChannel(&target.blockedScratch, seenChannels, key)
	}
	return 0, false, nextDeadline
}

func (b *peerBatcher) armUrgentPaceLocked(node ch.NodeID, target *peerTargetQueue, now time.Time, deadline time.Time) {
	if target == nil || deadline.IsZero() || b.cfg.UrgentCoalesceWindow <= 0 || b.stopping {
		return
	}
	if target.urgentPaceArmed && !deadline.Before(target.urgentPaceDeadline) {
		return
	}
	delay := deadline.Sub(now)
	if delay <= 0 {
		delay = time.Nanosecond
	}
	target.urgentPaceArmed = true
	target.urgentPaceDeadline = deadline
	if b.paceTimers == nil {
		b.paceTimers = make(map[ch.NodeID]*time.Timer, 4)
	}
	if timer := b.paceTimers[node]; timer != nil {
		timer.Reset(delay)
		return
	}
	peerNode := node
	b.paceTimers[node] = time.AfterFunc(delay, func() {
		b.onUrgentPaceTimer(peerNode)
	})
}

func (b *peerBatcher) stopUrgentPaceLocked(node ch.NodeID, target *peerTargetQueue) {
	if target != nil {
		target.urgentPaceArmed = false
		target.urgentPaceDeadline = time.Time{}
	}
	if b.paceTimers != nil {
		if timer := b.paceTimers[node]; timer != nil {
			timer.Stop()
		}
	}
}

func (b *peerBatcher) onUrgentPaceTimer(node ch.NodeID) {
	b.mu.Lock()
	if b.cfg.OwnerContext.Err() != nil {
		b.mu.Unlock()
		return
	}
	target := b.targets[node]
	if target == nil || !target.urgentPaceArmed {
		b.mu.Unlock()
		return
	}
	if !b.stopping && b.cfg.UrgentCoalesceWindow > 0 && len(target.urgent) > 0 {
		now := time.Now()
		if _, ready, nextDeadline := b.selectUrgentDispatchKindLocked(target, now); !ready && !nextDeadline.IsZero() {
			if rem := nextDeadline.Sub(now); rem > 0 {
				target.urgentPaceDeadline = nextDeadline
				if timer := b.paceTimers[node]; timer != nil {
					timer.Reset(rem)
				}
				b.mu.Unlock()
				return
			}
		}
	}
	target.urgentPaceArmed = false
	target.urgentPaceDeadline = time.Time{}
	_ = b.ensureTargetWorkersLocked(node, target)
	b.mu.Unlock()
}

func (b *peerBatcher) signalProgress() {
	select {
	case b.progress <- struct{}{}:
	default:
	}
}

func (b *peerBatcher) runDeferredFlusher(interval time.Duration) {
	if b == nil || interval <= 0 {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-b.cfg.OwnerContext.Done():
			return
		case <-ticker.C:
			_ = b.flushDeferred()
		}
	}
}

func (b *peerBatcher) scheduleTargetLocked(node ch.NodeID, target *peerTargetQueue, class peerWorkClass) error {
	if target == nil || target.workerCount() >= b.cfg.MaxTargetFlight {
		return nil
	}
	drainFn := target.drainUrgentFn
	if class == peerWorkBackground {
		drainFn = target.drainBackgroundFn
	}
	if drainFn == nil {
		drainFn = func() { b.drainTarget(node, class) }
	}
	if err := b.cfg.Executor.Submit(drainFn); err != nil {
		return err
	}
	switch class {
	case peerWorkUrgent:
		target.urgentWorkers++
		target.urgentPendingWorkers++
	case peerWorkBackground:
		target.backgroundWorkers++
	}
	return nil
}

// ensureTargetWorkersLocked reserves one target flight for flushed trailing
// replicas while keeping every remaining flight available to quorum, probe,
// and recovery traffic. It must be called with b.mu held.
func (b *peerBatcher) ensureTargetWorkersLocked(node ch.NodeID, target *peerTargetQueue) error {
	if target == nil || target.workerCount() >= b.cfg.MaxTargetFlight {
		return nil
	}
	var scheduleErr error
	urgentWasScheduled := target.urgentWorkers > 0
	urgentReady := false
	if len(target.urgent) > 0 {
		if b.cfg.UrgentCoalesceWindow > 0 && !b.stopping {
			now := time.Now()
			_, ready, nextDeadline := b.selectUrgentDispatchKindLocked(target, now)
			if !ready {
				if !nextDeadline.IsZero() {
					b.armUrgentPaceLocked(node, target, now, nextDeadline)
				}
			} else if target.urgentPendingWorkers > 0 && len(target.urgent) <= target.urgentPendingWorkers*b.cfg.MaxBatchItems {
				// An urgent worker is already scheduled and will scoop up ready work.
			} else {
				b.stopUrgentPaceLocked(node, target)
				urgentReady = true
			}
		} else {
			urgentReady = peerQueueHasReadyItemWithScratch(target.urgent, target.inflight, &target.blockedScratch)
		}
	}
	backgroundReady := len(target.background) > 0 && target.backgroundWorkers == 0 && peerQueueHasReadyItemWithScratch(target.background, target.inflight, &target.blockedScratch)
	if urgentReady && target.urgentWorkers == 0 && target.workerCount() < b.cfg.MaxTargetFlight {
		if err := b.scheduleTargetLocked(node, target, peerWorkUrgent); err != nil {
			scheduleErr = errors.Join(scheduleErr, err)
		}
	}
	if b.cfg.MaxTargetFlight > 1 && backgroundReady && target.backgroundWorkers == 0 && target.workerCount() < b.cfg.MaxTargetFlight {
		if err := b.scheduleTargetLocked(node, target, peerWorkBackground); err != nil {
			scheduleErr = errors.Join(scheduleErr, err)
		}
	}
	if b.cfg.MaxTargetFlight == 1 && len(target.urgent) == 0 && backgroundReady && target.backgroundWorkers == 0 && target.workerCount() == 0 {
		if err := b.scheduleTargetLocked(node, target, peerWorkBackground); err != nil {
			scheduleErr = errors.Join(scheduleErr, err)
		}
	}
	urgentLimit := b.cfg.MaxTargetFlight
	if target.backgroundWorkers > 0 || len(target.background) > 0 {
		urgentLimit--
	}
	if urgentWasScheduled && urgentReady && len(target.inflight) > 0 &&
		target.urgentWorkers < urgentLimit && target.workerCount() < b.cfg.MaxTargetFlight {
		if err := b.scheduleTargetLocked(node, target, peerWorkUrgent); err != nil {
			scheduleErr = errors.Join(scheduleErr, err)
		}
	}
	return scheduleErr
}

type peerExchangeIntoLink interface {
	ExchangeInto(context.Context, ch.NodeID, ExchangeBatch, []ExchangeItemResult) (ExchangeBatchResult, error)
}

const (
	initialPooledPeerDrainCap = 16
	// Align retained drain scratch capacity with MaxExchangeBatchItems (256) so
	// coalesced 65..256-item quorum batches do not churn large slices every turn.
	maxPooledPeerDrainCap  = MaxExchangeBatchItems
	maxPooledBgScratchFree = 4
)

func nextPooledDrainCap(want int) int {
	n := initialPooledPeerDrainCap
	for n < want {
		n *= 2
	}
	return n
}

// nextPooledResultCap grows large ExchangeItemResult slices starting at 16 so
// steady-state exchanges avoid 2->4->8->16 reallocation ladders while staying bounded.
func nextPooledResultCap(want int) int {
	n := 16
	for n < want {
		n *= 2
	}
	if want <= maxPooledPeerDrainCap && n > maxPooledPeerDrainCap {
		return maxPooledPeerDrainCap
	}
	return n
}

type peerDrainScratch struct {
	items           []queuedPeerItem
	results         []peerExchangeResult
	errs            []error
	exchangeItems   []ExchangeItem
	replicateCopies []ReplicateRequest
	probeCopies     []ProbeRequest
	decodedResults  []ExchangeItemResult
}

func (b *peerBatcher) borrowDrainScratch() *peerDrainScratch {
	return b.borrowDrainScratchFor(peerWorkUrgent)
}

func (b *peerBatcher) borrowDrainScratchFor(class peerWorkClass) *peerDrainScratch {
	b.scratchMu.Lock()
	if class == peerWorkBackground {
		if n := len(b.bgScratchFree); n > 0 {
			s := b.bgScratchFree[n-1]
			b.bgScratchFree[n-1] = nil
			b.bgScratchFree = b.bgScratchFree[:n-1]
			b.scratchMu.Unlock()
			return s
		}
		b.scratchMu.Unlock()
		return &peerDrainScratch{}
	}
	if n := len(b.scratchFree); n > 0 {
		s := b.scratchFree[n-1]
		b.scratchFree[n-1] = nil
		b.scratchFree = b.scratchFree[:n-1]
		b.scratchMu.Unlock()
		return s
	}
	b.scratchMu.Unlock()
	return &peerDrainScratch{}
}

func (b *peerBatcher) releaseDrainScratch(s *peerDrainScratch) {
	b.releaseDrainScratchFor(peerWorkUrgent, s)
}

func (b *peerBatcher) releaseDrainScratchFor(class peerWorkClass, s *peerDrainScratch) {
	if s == nil {
		return
	}
	clear(s.items)
	if cap(s.items) <= maxPooledPeerDrainCap {
		s.items = s.items[:0]
	} else {
		s.items = nil
	}
	clear(s.results)
	if cap(s.results) <= maxPooledPeerDrainCap {
		s.results = s.results[:0]
	} else {
		s.results = nil
	}
	clear(s.errs)
	if cap(s.errs) <= maxPooledPeerDrainCap {
		s.errs = s.errs[:0]
	} else {
		s.errs = nil
	}
	clear(s.exchangeItems)
	if cap(s.exchangeItems) <= maxPooledPeerDrainCap {
		s.exchangeItems = s.exchangeItems[:0]
	} else {
		s.exchangeItems = nil
	}
	clear(s.replicateCopies)
	if cap(s.replicateCopies) <= maxPooledPeerDrainCap {
		s.replicateCopies = s.replicateCopies[:0]
	} else {
		s.replicateCopies = nil
	}
	clear(s.probeCopies)
	if cap(s.probeCopies) <= maxPooledPeerDrainCap {
		s.probeCopies = s.probeCopies[:0]
	} else {
		s.probeCopies = nil
	}
	clear(s.decodedResults)
	if cap(s.decodedResults) <= maxPooledPeerDrainCap {
		s.decodedResults = s.decodedResults[:0]
	} else {
		s.decodedResults = nil
	}
	b.scratchMu.Lock()
	if !b.scratchClosed {
		if class == peerWorkBackground {
			if len(b.bgScratchFree) < maxPooledBgScratchFree {
				b.bgScratchFree = append(b.bgScratchFree, s)
			}
		} else {
			maxFree := max(16, b.cfg.MaxTargetFlight*8)
			if len(b.scratchFree) < maxFree {
				b.scratchFree = append(b.scratchFree, s)
			}
		}
	}
	b.scratchMu.Unlock()
}

func (b *peerBatcher) drainTarget(node ch.NodeID, class peerWorkClass) {
	defer b.finishTargetWorker(node, class)
	scratch := b.borrowDrainScratchFor(class)
	defer b.releaseDrainScratchFor(class, scratch)
	firstTurn := true
	for {
		items := b.takeBatchIntoTurn(scratch.items[:0], node, class, firstTurn)
		firstTurn = false
		if len(items) == 0 {
			return
		}
		scratch.items = items
		queueStage, exchangeStage, endToEndStage := peerStageNames(class)
		exchangeStarted := time.Now()
		for index := range items {
			observeReplicationStage(b.cfg.Observer, queueStage, nil, exchangeStarted.Sub(items[index].queuedAt))
		}
		results, errs := b.exchangeIntoScratch(scratch, node, class, items)
		scratch.results, scratch.errs = results, errs
		exchangeFinished := time.Now()
		var exchangeErr error
		for index := range errs {
			if errs[index] != nil {
				exchangeErr = errs[index]
				break
			}
		}
		observeReplicationStage(b.cfg.Observer, exchangeStage, exchangeErr, exchangeFinished.Sub(exchangeStarted))
		for index := range items {
			observeReplicationStage(b.cfg.Observer, endToEndStage, errs[index], exchangeFinished.Sub(items[index].queuedAt))
		}
		b.publishCallbacks(node, items, results, errs)
	}
}

func (b *peerBatcher) finishTargetWorker(node ch.NodeID, class peerWorkClass) {
	b.mu.Lock()
	defer b.mu.Unlock()
	target := b.targets[node]
	if target == nil {
		return
	}
	switch class {
	case peerWorkUrgent:
		if target.urgentWorkers > 0 {
			target.urgentWorkers--
		}
		if target.urgentWorkers == 0 {
			target.urgentPendingWorkers = 0
		}
	case peerWorkBackground:
		if target.backgroundWorkers > 0 {
			target.backgroundWorkers--
		}
	}
	_ = b.ensureTargetWorkersLocked(node, target)
	if target.workerCount() == 0 && target.ownedItems == 0 {
		b.releaseTargetLocked(node, target)
	}
	b.signalProgress()
}

// peerQueueHasReadyItem mirrors takeBatch's first-item kind and per-Channel
// ordering barriers. Callers hold b.mu, so in-flight ownership cannot change
// during the scan. A same-kind queue blocked only by in-flight work allocates
// nothing and must await release instead of continuously rescheduling owners.
func peerQueueHasReadyItem(queue []queuedPeerItem, inflight map[ch.ChannelKey]struct{}) bool {
	return peerQueueHasReadyItemWithScratch(queue, inflight, nil)
}

func peerQueueHasReadyItemWithScratch(queue []queuedPeerItem, inflight map[ch.ChannelKey]struct{}, scratch *map[ch.ChannelKey]struct{}) bool {
	if len(queue) == 0 {
		return false
	}
	kind := queue[0].kind
	var blocked map[ch.ChannelKey]struct{}
	usedScratch := false
	defer func() {
		if usedScratch && scratch != nil && *scratch != nil {
			if len(*scratch) > maxRetainedPeerBlockedCap {
				*scratch = nil
			} else {
				clear(*scratch)
			}
		}
	}()
	for _, item := range queue {
		key := item.channelKey()
		if _, busy := inflight[key]; busy {
			continue
		}
		if item.kind != kind {
			if blocked == nil {
				if scratch != nil {
					if *scratch == nil {
						*scratch = make(map[ch.ChannelKey]struct{}, 8)
					} else if len(*scratch) > 0 {
						clear(*scratch)
					}
					blocked = *scratch
					usedScratch = true
				} else {
					blocked = make(map[ch.ChannelKey]struct{})
				}
			}
			blocked[key] = struct{}{}
			continue
		}
		if _, earlierKind := blocked[key]; !earlierKind {
			return true
		}
	}
	return false
}

func (b *peerBatcher) takeBatch(node ch.NodeID, class peerWorkClass) []queuedPeerItem {
	return b.takeBatchInto(nil, node, class)
}

func blockPeerChannel(scratch *map[ch.ChannelKey]struct{}, blocked map[ch.ChannelKey]struct{}, key ch.ChannelKey) map[ch.ChannelKey]struct{} {
	if blocked == nil {
		if *scratch == nil {
			*scratch = make(map[ch.ChannelKey]struct{}, 8)
		} else if len(*scratch) > 0 {
			clear(*scratch)
		}
		blocked = *scratch
	}
	blocked[key] = struct{}{}
	return blocked
}

func (b *peerBatcher) takeBatchInto(dst []queuedPeerItem, node ch.NodeID, class peerWorkClass) []queuedPeerItem {
	return b.takeBatchIntoTurn(dst, node, class, false)
}

func (b *peerBatcher) takeBatchIntoTurn(dst []queuedPeerItem, node ch.NodeID, class peerWorkClass, firstTurn bool) []queuedPeerItem {
	b.mu.Lock()
	defer b.mu.Unlock()
	target := b.targets[node]
	if target == nil {
		return nil
	}
	if firstTurn && class == peerWorkUrgent && target.urgentPendingWorkers > 0 {
		target.urgentPendingWorkers--
	}
	var (
		queue   []queuedPeerItem
		kind    ExchangeKind
		takeNow time.Time
	)
	if class == peerWorkBackground {
		queue = target.background
		if !peerQueueHasReadyItemWithScratch(queue, target.inflight, &target.blockedScratch) {
			return nil
		}
		kind = queue[0].kind
	} else {
		queue = target.urgent
		if len(queue) == 0 {
			return nil
		}
		if b.cfg.UrgentCoalesceWindow > 0 && !b.stopping {
			takeNow = time.Now()
			var (
				ready        bool
				nextDeadline time.Time
			)
			kind, ready, nextDeadline = b.selectUrgentDispatchKindLocked(target, takeNow)
			if !ready {
				if !nextDeadline.IsZero() {
					b.armUrgentPaceLocked(node, target, takeNow, nextDeadline)
				}
				return nil
			}
			b.stopUrgentPaceLocked(node, target)
		} else {
			if !peerQueueHasReadyItemWithScratch(queue, target.inflight, &target.blockedScratch) {
				return nil
			}
			kind = queue[0].kind
		}
	}
	wantCap := min(len(queue), b.cfg.MaxBatchItems)
	items := dst[:0]
	if cap(items) < wantCap {
		allocCap := wantCap
		if wantCap <= maxPooledPeerDrainCap {
			allocCap = min(nextPooledDrainCap(wantCap), maxPooledPeerDrainCap)
		}
		items = make([]queuedPeerItem, 0, allocCap)
	}
	remaining := queue[:0]
	batchBytes := 0
	var blockedChannels map[ch.ChannelKey]struct{}
	for index := range queue {
		item := queue[index]
		channelKey := item.channelKey()
		if _, busy := target.inflight[channelKey]; busy {
			remaining = append(remaining, item)
			continue
		}
		if len(items) >= b.cfg.MaxBatchItems {
			remaining = append(remaining, item)
			continue
		}
		if item.kind != kind {
			blockedChannels = blockPeerChannel(&target.blockedScratch, blockedChannels, channelKey)
			remaining = append(remaining, item)
			continue
		}
		if _, blocked := blockedChannels[channelKey]; blocked {
			remaining = append(remaining, item)
			continue
		}
		if len(items) > 0 && batchBytes+item.bytes > b.cfg.MaxBatchBytes {
			blockedChannels = blockPeerChannel(&target.blockedScratch, blockedChannels, channelKey)
			remaining = append(remaining, item)
			continue
		}
		batchBytes += item.bytes
		items = append(items, item)
		// Consecutive ExchangeReplicate items for the same Channel safely
		// coalesce in FIFO order into one ExchangeBatch (and one atomic
		// follower sync), while target.inflight still serializes concurrent
		// flights. Non-replicate operations remain one-per-Channel per batch.
		if item.kind != ExchangeReplicate {
			blockedChannels = blockPeerChannel(&target.blockedScratch, blockedChannels, channelKey)
		}
	}
	if len(items) > 0 {
		if target.inflight == nil {
			target.inflight = make(map[ch.ChannelKey]struct{}, len(items))
		}
		for index := range items {
			key := items[index].channelKey()
			target.inflight[key] = struct{}{}
			if class == peerWorkBackground {
				target.decTrailingCountLocked(key, 1)
			}
		}
		if kind == ExchangeProbe {
			target.probeInflight++
		}
	}
	if blockedChannels != nil {
		if len(blockedChannels) > maxRetainedPeerBlockedCap {
			target.blockedScratch = nil
		} else {
			clear(blockedChannels)
		}
	}
	if class == peerWorkBackground {
		clear(queue[len(remaining):])
		target.background = remaining
	} else {
		clear(queue[len(remaining):])
		target.urgent = remaining
		target.subUrgentStatsLocked(kind, len(items), batchBytes)
		if len(items) > 0 && b.cfg.UrgentCoalesceWindow > 0 {
			switch kind {
			case ExchangeReplicate:
				target.nextUrgentDispatchAt = takeNow.Add(b.cfg.UrgentCoalesceWindow)
			case ExchangeProbe:
				target.nextProbeDispatchAt = takeNow.Add(b.cfg.UrgentCoalesceWindow)
			}
		}
		if b.cfg.UrgentCoalesceWindow > 0 && len(target.urgent) > 0 {
			_ = b.ensureTargetWorkersLocked(node, target)
		}
	}
	return items
}

func (b *peerBatcher) exchangeInto(resultsDst []peerExchangeResult, errsDst []error, node ch.NodeID, class peerWorkClass, items []queuedPeerItem) ([]peerExchangeResult, []error) {
	scratch := peerDrainScratch{results: resultsDst, errs: errsDst}
	return b.exchangeIntoScratch(&scratch, node, class, items)
}

func (b *peerBatcher) exchangeIntoScratch(scratch *peerDrainScratch, node ch.NodeID, class peerWorkClass, items []queuedPeerItem) ([]peerExchangeResult, []error) {
	var results []peerExchangeResult
	if cap(scratch.results) >= len(items) {
		results = scratch.results[:len(items)]
		clear(results)
	} else {
		results = make([]peerExchangeResult, len(items), nextPooledDrainCap(len(items)))
	}
	var errs []error
	if cap(scratch.errs) >= len(items) {
		errs = scratch.errs[:len(items)]
		clear(errs)
	} else {
		errs = make([]error, len(items), nextPooledDrainCap(len(items)))
	}
	priority := ExchangePriorityForeground
	if class == peerWorkBackground {
		priority = ExchangePriorityBackground
	}
	_, borrowScratch := b.cfg.Link.(peerExchangeIntoLink)
	var exchangeItems []ExchangeItem
	if borrowScratch {
		if cap(scratch.exchangeItems) >= len(items) {
			exchangeItems = scratch.exchangeItems[:len(items)]
			clear(exchangeItems)
		} else {
			exchangeItems = make([]ExchangeItem, len(items), nextPooledDrainCap(len(items)))
		}
		scratch.exchangeItems = exchangeItems
	} else {
		exchangeItems = make([]ExchangeItem, len(items))
	}
	batch := ExchangeBatch{Version: ExchangeVersion, Priority: priority, Items: exchangeItems}
	var replicateCopies []ReplicateRequest
	var probeCopies []ProbeRequest
	switch items[0].kind {
	case ExchangeReplicate, ExchangeStoragePrepare, ExchangeStorageCancel:
		if borrowScratch {
			if cap(scratch.replicateCopies) >= len(items) {
				replicateCopies = scratch.replicateCopies[:len(items)]
				clear(replicateCopies)
			} else {
				replicateCopies = make([]ReplicateRequest, len(items), nextPooledDrainCap(len(items)))
			}
			scratch.replicateCopies = replicateCopies
		} else {
			replicateCopies = make([]ReplicateRequest, len(items))
		}
	case ExchangeProbe:
		if borrowScratch {
			if cap(scratch.probeCopies) >= len(items) {
				probeCopies = scratch.probeCopies[:len(items)]
				clear(probeCopies)
			} else {
				probeCopies = make([]ProbeRequest, len(items), nextPooledDrainCap(len(items)))
			}
			scratch.probeCopies = probeCopies
		}
	}
	if borrowScratch && cap(scratch.decodedResults) < len(items) {
		scratch.decodedResults = make([]ExchangeItemResult, 0, nextPooledResultCap(len(items)))
	}
	for index := range items {
		item := &items[index]
		switch item.kind {
		case ExchangeReplicate, ExchangeStoragePrepare, ExchangeStorageCancel:
			var reqPtr *ReplicateRequest
			if replicateCopies != nil {
				replicateCopies[index] = item.replicate
				reqPtr = &replicateCopies[index]
			} else {
				request := item.replicate
				reqPtr = &request
			}
			batch.Items[index] = ExchangeItem{RequestID: item.requestID, Kind: item.kind, FundingNonce: item.fundingNonce, Replicate: reqPtr}
		case ExchangeProbe:
			var reqPtr *ProbeRequest
			if probeCopies != nil {
				probeCopies[index] = *item.probe
				reqPtr = &probeCopies[index]
			} else {
				request := *item.probe
				reqPtr = &request
			}
			batch.Items[index] = ExchangeItem{RequestID: item.requestID, Kind: ExchangeProbe, Probe: reqPtr}
		case ExchangeFetch:
			request := *item.fetch
			batch.Items[index] = ExchangeItem{RequestID: item.requestID, Kind: ExchangeFetch, Fetch: &request}
		}
	}
	var (
		response      ExchangeBatchResult
		ownedResponse bool
		err           error
	)
	if b.exchangeTimers != nil {
		ownedCtx := b.exchangeTimers.acquire(b.cfg.ExchangeTimeout)
		response, ownedResponse, err = callPeerExchangeInto(ownedCtx, b.cfg.Link, node, batch, scratch.decodedResults)
		if borrowScratch && err == nil {
			ownedCtx.release()
		} else {
			ownedCtx.cancel()
		}
	} else {
		ctx, cancel := context.WithTimeout(b.cfg.OwnerContext, b.cfg.ExchangeTimeout)
		response, ownedResponse, err = callPeerExchangeInto(ctx, b.cfg.Link, node, batch, scratch.decodedResults)
		cancel()
	}
	if ownedResponse && cap(response.Items) > cap(scratch.decodedResults) && cap(response.Items) <= maxPooledPeerDrainCap {
		scratch.decodedResults = response.Items
	}
	if err != nil {
		for index := range items {
			if items[index].kind == ExchangeReplicate {
				results[index].replicate = ReplicateResult{Status: ReplicateOutcomeUnknown}
			}
			errs[index] = errors.Join(errPeerOutcomeUnknown, err)
		}
		return results, errs
	}
	if response.Version != ExchangeVersion || len(response.Items) != len(items) {
		return invalidExchangeResults(items, results, errs)
	}
	aligned := true
	for index := range items {
		if response.Items[index].RequestID == 0 || response.Items[index].RequestID != items[index].requestID {
			aligned = false
			break
		}
	}
	var byID map[uint64]int
	if !aligned {
		byID = make(map[uint64]int, len(response.Items))
		for index := range response.Items {
			reqID := response.Items[index].RequestID
			if reqID == 0 {
				return invalidExchangeResults(items, results, errs)
			}
			if _, exists := byID[reqID]; exists {
				return invalidExchangeResults(items, results, errs)
			}
			byID[reqID] = index
		}
	}
	for index := range items {
		item := &items[index]
		resIdx := index
		if !aligned {
			var ok bool
			resIdx, ok = byID[item.requestID]
			if !ok {
				return invalidExchangeResults(items, results, errs)
			}
		}
		result := &response.Items[resIdx]
		switch item.kind {
		case ExchangeReplicate, ExchangeStoragePrepare, ExchangeStorageCancel:
			if item.kind != ExchangeReplicate {
				if result.Replicate != (ReplicateResult{}) || !zeroProbeResult(result.Probe) || !zeroFetchResult(result.Fetch) || !validStorageFundingResult(item.replicate, item.fundingNonce, result.Funding) {
					return invalidExchangeResults(items, results, errs)
				}
				funding := result.Funding
				results[index].funding = &funding
				continue
			}
			if result.Funding != (StorageFundingResult{}) || !zeroProbeResult(result.Probe) || !zeroFetchResult(result.Fetch) || !validReplicateResult(item.replicate, result.Replicate) {
				return invalidExchangeResults(items, results, errs)
			}
			results[index].replicate = result.Replicate
		case ExchangeProbe:
			if promiseProbeStale(*item.probe, *result) {
				errs[index] = ch.ErrStaleMeta
				continue
			}
			if result.Funding != (StorageFundingResult{}) || result.Replicate != (ReplicateResult{}) || !zeroFetchResult(result.Fetch) || !validPeerProbeResult(*item.probe, result.Probe) {
				return invalidExchangeResults(items, results, errs)
			}
			probe := result.Probe
			results[index].probe = &probe
		case ExchangeFetch:
			if result.Funding != (StorageFundingResult{}) || result.Replicate != (ReplicateResult{}) || !zeroProbeResult(result.Probe) || !validPeerFetchResult(*item.fetch, result.Fetch) {
				return invalidExchangeResults(items, results, errs)
			}
			fetch := result.Fetch
			results[index].fetch = &fetch
		default:
			return invalidExchangeResults(items, results, errs)
		}
	}
	return results, errs
}

func callPeerExchangeInto(ctx context.Context, link PeerLink, node ch.NodeID, batch ExchangeBatch, dst []ExchangeItemResult) (response ExchangeBatchResult, owned bool, err error) {
	defer func() {
		if recover() != nil {
			response = ExchangeBatchResult{}
			owned = false
			err = errPeerExchangePanic
		}
	}()
	if into, ok := link.(peerExchangeIntoLink); ok {
		resp, callErr := into.ExchangeInto(ctx, node, batch, dst)
		return resp, true, callErr
	}
	resp, callErr := link.Exchange(ctx, node, batch)
	return resp, false, callErr
}

func validReplicateResult(request ReplicateRequest, result ReplicateResult) bool {
	switch result.Status {
	case ReplicateDurable, ReplicateAlreadyDurable:
		return result.LastOffset == request.Manifest.LastOffset && result.NeedFrom == 0 && result.Proof == replicateProofFor(request)
	case ReplicateNeedFrom:
		return result.LastOffset == 0 && result.Proof == (ReplicateProof{}) && result.NeedFrom > 0 && result.NeedFrom <= request.Manifest.LastOffset
	default:
		return result.LastOffset == 0 && result.NeedFrom == 0 && result.Proof == (ReplicateProof{})
	}
}

func validPeerProbeResult(request ProbeRequest, result ProbeResult) bool {
	return sameProbeProof(result.Proof, probeProofFor(request)) && validRecoveryProbeResult(result) &&
		sameRecoveryProbeIndexes(request.Indexes, result.Entries)
}

func validPeerFetchResult(request FetchRequest, result FetchResult) bool {
	return result.Proof == fetchProofFor(request) && result.State == request.Expected &&
		validRecoveryProposals(request, result.Proposals)
}

func zeroProbeResult(result ProbeResult) bool {
	return zeroProbeProof(result.Proof) && result.State == (ReplicaState{}) && len(result.Entries) == 0
}

func zeroFetchResult(result FetchResult) bool {
	return result.Proof == (FetchProof{}) && result.State == (ReplicaState{}) && len(result.Proposals) == 0
}

func invalidExchangeResults(items []queuedPeerItem, results []peerExchangeResult, errs []error) ([]peerExchangeResult, []error) {
	for index := range results {
		results[index] = peerExchangeResult{}
		if items[index].kind == ExchangeReplicate {
			results[index].replicate = ReplicateResult{Status: ReplicateOutcomeUnknown}
		}
		errs[index] = errInvalidExchangeResult
	}
	return results, errs
}

// publishCallbacks transfers each terminal envelope before releasing any I/O
// fence. Later same-Channel exchanges cannot publish ahead of this batch.
func (b *peerBatcher) publishCallbacks(node ch.NodeID, items []queuedPeerItem, results []peerExchangeResult, errs []error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	target := b.targets[node]
	if target == nil {
		panic("channel replication: terminal result has no retained target")
	}
	if target.callbacks == nil {
		target.callbacks = make(map[ch.ChannelKey]*peerCallbackQueue)
	}
	var keyStack [16]ch.ChannelKey
	var keys []ch.ChannelKey
	reusingPublishKeys := false
	if len(items) <= len(keyStack) {
		keys = keyStack[:len(items)]
	} else {
		if cap(b.publishKeys) < len(items) {
			b.publishKeys = make([]ch.ChannelKey, len(items))
		} else {
			b.publishKeys = b.publishKeys[:len(items)]
		}
		keys = b.publishKeys
		reusingPublishKeys = true
	}
	isProbeBatch := len(items) > 0 && items[0].kind == ExchangeProbe
	for i := range items {
		key := items[i].channelKey()
		keys[i] = key
		queue := target.callbacks[key]
		if queue == nil {
			queue = peerCallbackQueuePool.Get().(*peerCallbackQueue)
			queue.items = queue.inline[:0]
			queue.head = 0
			queue.running = false
			queue.ready = false
			target.callbacks[key] = queue
		}
		envelope := borrowPeerCallbackEnvelope()
		envelope.item = items[i]
		envelope.result = results[i]
		envelope.err = errs[i]
		queue.push(envelope)
		items[i] = queuedPeerItem{}
		results[i] = peerExchangeResult{}
		errs[i] = nil
		b.readyCallbackLocked(peerCallbackKey{node: node, channel: key}, queue)
	}
	for _, key := range keys {
		delete(target.inflight, key)
	}
	if reusingPublishKeys {
		clear(keys)
		if cap(b.publishKeys) > 1024 {
			b.publishKeys = nil
		} else {
			b.publishKeys = b.publishKeys[:0]
		}
	}
	if isProbeBatch && target.probeInflight > 0 {
		target.probeInflight--
	}
	_ = b.ensureTargetWorkersLocked(node, target)
	_ = b.scheduleCallbacksLocked()
	b.signalProgress()
}

func (b *peerBatcher) readyCallbackLocked(key peerCallbackKey, queue *peerCallbackQueue) {
	if queue.running || queue.ready || queue.pendingLen() == 0 {
		return
	}
	queue.ready = true
	b.callbackReady = append(b.callbackReady, key)
}

// scheduleCallbacksLocked counts queued and executing tasks alike. Refusal
// restores the exact FIFO head; the supervised retry never loses ownership.
func (b *peerBatcher) scheduleCallbacksLocked() error {
	for b.callbackOwners < b.cfg.CallbackWorkers && b.callbackReadyHead < len(b.callbackReady) {
		key := b.callbackReady[b.callbackReadyHead]
		target := b.targets[key.node]
		var queue *peerCallbackQueue
		if target != nil {
			queue = target.callbacks[key.channel]
		}
		if queue == nil || !queue.ready || queue.running || queue.pendingLen() == 0 {
			b.popReadyCallbackLocked()
			continue
		}
		envelope := queue.items[queue.head]
		envelope.batcher = b
		envelope.key = key
		queue.running, queue.ready = true, false
		b.callbackOwners++
		if err := b.cfg.CallbackExecutor.Submit(envelope.runFn); err != nil {
			b.callbackOwners--
			envelope.batcher = nil
			envelope.key = peerCallbackKey{}
			queue.running, queue.ready = false, true
			return err
		}
		_ = queue.popHead()
		b.popReadyCallbackLocked()
	}
	return nil
}

func (b *peerBatcher) popReadyCallbackLocked() {
	b.callbackReady[b.callbackReadyHead] = peerCallbackKey{}
	b.callbackReadyHead++
	if b.callbackReadyHead == len(b.callbackReady) {
		if cap(b.callbackReady) > 1024 {
			b.callbackReady = nil
		} else {
			b.callbackReady = b.callbackReady[:0]
		}
		b.callbackReadyHead = 0
	}
}

// runCallback executes one envelope, never a hot Channel's entire tail. The
// initial lock waits for its admission transaction before invoking user code.
// Callbacks must not synchronously await a later callback on this target+Channel.
func (b *peerBatcher) runCallback(key peerCallbackKey, envelope *peerCallbackEnvelope) {
	b.mu.Lock()
	b.mu.Unlock()
	defer b.finishCallback(key, envelope)
	switch envelope.item.kind {
	case ExchangeReplicate:
		if envelope.item.replicateReceiver != nil {
			envelope.item.replicateReceiver.CompleteReplicate(envelope.item.callbackIndex, envelope.result.replicate, envelope.err)
		} else {
			envelope.item.completeReplicate(envelope.result.replicate, envelope.err)
		}
	case ExchangeStoragePrepare, ExchangeStorageCancel:
		var funding StorageFundingResult
		if envelope.result.funding != nil {
			funding = *envelope.result.funding
		}
		envelope.item.completeFunding(funding, envelope.err)
	case ExchangeProbe:
		var probe ProbeResult
		if envelope.result.probe != nil {
			probe = *envelope.result.probe
		}
		envelope.item.completeProbe(probe, envelope.err)
	case ExchangeFetch:
		var fetch FetchResult
		if envelope.result.fetch != nil {
			fetch = *envelope.result.fetch
		}
		envelope.item.completeFetch(fetch, envelope.err)
	}
}

// finishCallback releases retained bytes only after the callback returns,
// including panic unwinding, then puts this Channel's next head behind cold keys.
func (b *peerBatcher) finishCallback(key peerCallbackKey, envelope *peerCallbackEnvelope) {
	b.mu.Lock()
	idle := false
	defer func() {
		b.mu.Unlock()
		if idle && b.cfg.OnChannelIdle != nil {
			b.cfg.OnChannelIdle(key.channel)
		}
	}()
	bytes := envelope.item.bytes
	envelope.batcher = nil
	envelope.key = peerCallbackKey{}
	envelope.item = queuedPeerItem{}
	envelope.result = peerExchangeResult{}
	envelope.err = nil
	peerCallbackEnvelopePool.Put(envelope)
	b.callbackOwners--
	b.ownedItems--
	b.ownedBytes -= bytes
	idle = b.releaseChannelItemLocked(key.channel)
	if target := b.targets[key.node]; target != nil {
		target.ownedItems--
		target.ownedBytes -= bytes
		if queue := target.callbacks[key.channel]; queue != nil {
			queue.running = false
			if queue.pendingLen() == 0 {
				delete(target.callbacks, key.channel)
				*queue = peerCallbackQueue{}
				peerCallbackQueuePool.Put(queue)
			} else {
				b.readyCallbackLocked(key, queue)
			}
		}
		if target.ownedItems == 0 && target.workerCount() == 0 {
			b.releaseTargetLocked(key.node, target)
		}
	}
	_ = b.scheduleCallbacksLocked()
	b.signalProgress()
}

func (b *peerBatcher) releaseChannelItemLocked(key ch.ChannelKey) bool {
	if b.ownedByChannel[key] <= 1 {
		delete(b.ownedByChannel, key)
		return true
	}
	b.ownedByChannel[key]--
	return false
}

// hasChannelWork includes terminal callbacks, unlike the network flight fence.
func (b *peerBatcher) hasChannelWork(key ch.ChannelKey) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.ownedByChannel[key] != 0
}

func (b *peerBatcher) submitFunding(ctx context.Context, node ch.NodeID, request ReplicateRequest, nonce uint64, cancel bool, complete func(StorageFundingResult, error)) error {
	if b == nil || ctx == nil || node == 0 || nonce == 0 || complete == nil || !request.Valid() || request.Follower != node {
		return ch.ErrInvalidConfig
	}
	kind := ExchangeStoragePrepare
	if cancel {
		kind = ExchangeStorageCancel
	}
	return b.enqueue(ctx, node, queuedPeerItem{kind: kind, replicate: request, fundingNonce: nonce, bytes: estimateReplicateRequestBytes(request) + 16, completeFunding: complete}, false)
}
func validStorageFundingResult(q ReplicateRequest, nonce uint64, r StorageFundingResult) bool {
	if r.Nonce != nonce || r.Prepared && r.Canceled {
		return false
	}
	if r.Prepared || r.Canceled {
		return r.NeedFrom == 0 && r.Proof == replicateProofFor(q)
	}
	return r.Proof == (ReplicateProof{}) && r.NeedFrom <= q.Manifest.LastOffset
}
