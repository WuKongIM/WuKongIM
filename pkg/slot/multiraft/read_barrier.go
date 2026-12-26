package multiraft

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/observability/rpctrace"
	raft "go.etcd.io/raft/v3"
	"go.etcd.io/raft/v3/raftpb"
)

const (
	maxPendingReadBarriers               = 256
	maxPooledReadBarriers                = 256
	maxPooledReadBarrierBatchesPerBucket = 64
	maxRetainedReadWaveCap               = 64
	inlineReadBarrierBatchKeys           = 8
	// defaultReadBarrierWaveWindow bounds synchronized cross-Slot ReadBarrier
	// wave pacing under sustained concurrency; idle and sequential callers skip
	// it with 0ms delay.
	defaultReadBarrierWaveWindow  = 4 * time.Millisecond
	readBarrierWaveFlushThreshold = 64
	// readWaveIdleGraceMultiplier keeps sustained phase-locked wave coalescing
	// active across upstream cohort windows (e.g., 5ms sendPermissionCohortWindow)
	// before expiring back to the 0ms idle fast path.
	readWaveIdleGraceMultiplier = 3
)

var readBarrierBatchBucketCaps = [3]int{4, 16, 64}

type barrierLocalTimerTokenCancelNotifier interface {
	InstallLocalTimerNotifyToken(notify func()) (parentDone <-chan struct{}, token uint64, installed bool, alreadyDone bool)
	DetachLocalTimerNotifyToken(token uint64)
}

type barrierLocalTimerCancelNotifier interface {
	InstallLocalTimerNotify(notify func()) (parentDone <-chan struct{}, installed bool, alreadyDone bool)
	DetachLocalTimerNotify()
}

type barrierCancelNotifier interface {
	InstallCancelNotify(notify func()) (installed bool, alreadyDone bool)
	DetachCancelNotify()
}

// readBarrierBatch pools a contiguous readBarrierRequest slab, its buffered
// completion index channel, and a reusable cancel-notify channel for multi-Slot
// ReadBarriers, scoped to one Runtime.
type readBarrierBatch struct {
	reqs         []readBarrierRequest
	resp         chan int
	cancelCh     chan struct{}
	cancelWakeFn func()
	ownerRuntime *Runtime
	owners       atomic.Int32
	bucket       int
}

func newReadBarrierBatch(capSize, bucket int) *readBarrierBatch {
	b := &readBarrierBatch{
		reqs:     make([]readBarrierRequest, capSize),
		resp:     make(chan int, capSize),
		cancelCh: make(chan struct{}, 1),
		bucket:   bucket,
	}
	b.cancelWakeFn = func() {
		select {
		case b.cancelCh <- struct{}{}:
		default:
		}
	}
	return b
}

func readBarrierBatchBucket(n int) (int, int, bool) {
	for i, capSize := range readBarrierBatchBucketCaps {
		if n <= capSize {
			return i, capSize, true
		}
	}
	return -1, 0, false
}

func (r *Runtime) acquireReadBarrierBatch(n int) *readBarrierBatch {
	bucket, capSize, poolable := readBarrierBatchBucket(n)
	if !poolable {
		return newReadBarrierBatch(n, -1)
	}
	var batch *readBarrierBatch
	r.readBarrierMu.Lock()
	if !r.readBarriersClosed {
		free := r.readBarrierBatchFree[bucket]
		if k := len(free); k > 0 {
			batch = free[k-1]
			free[k-1] = nil
			r.readBarrierBatchFree[bucket] = free[:k-1]
		}
	}
	closed := r.readBarriersClosed
	r.readBarrierMu.Unlock()
	if closed {
		return newReadBarrierBatch(n, -1)
	}
	if batch == nil {
		batch = newReadBarrierBatch(capSize, bucket)
	}
	batch.ownerRuntime = r
	batch.owners.Store(1)
	return batch
}

func (r *Runtime) putReadBarrierBatch(batch *readBarrierBatch) {
	if r == nil || batch == nil {
		return
	}
	r.readBarrierMu.Lock()
	if !r.readBarriersClosed && len(r.readBarrierBatchFree[batch.bucket]) < maxPooledReadBarrierBatchesPerBucket {
		r.readBarrierBatchFree[batch.bucket] = append(r.readBarrierBatchFree[batch.bucket], batch)
	}
	r.readBarrierMu.Unlock()
}

func (b *readBarrierBatch) addWorker() {
	if b == nil || b.ownerRuntime == nil {
		return
	}
	b.owners.Add(1)
}

func (b *readBarrierBatch) releaseCaller() {
	if b == nil || b.ownerRuntime == nil {
		return
	}
	b.dropOwner()
}

func (b *readBarrierBatch) dropOwner() {
	if b.owners.Add(-1) != 0 {
		return
	}
	rt := b.ownerRuntime
	b.ownerRuntime = nil
	for i := range b.reqs {
		req := &b.reqs[i]
		req.ctx = nil
		req.batchResp = nil
		req.batchIdx = 0
		req.result = nil
		req.done.Store(false)
		req.term = 0
		req.index = 0
		req.key = readBarrierKey{}
		req.batchKeys = nil
		req.isRoundLeader = false
		req.timing.Store(nil)
		req.ownerBatch = nil
		req.workerReleased.Store(false)
	}
	if b.cancelCh != nil {
		select {
		case <-b.cancelCh:
		default:
		}
	}
	for {
		select {
		case <-b.resp:
		default:
			rt.putReadBarrierBatch(b)
			return
		}
	}
}

const maxPooledBatchTransportCap = 128

var batchTransportPool = sync.Pool{
	New: func() any {
		return &batchTransport{envelopes: make([]Envelope, 0, 16)}
	},
}

func borrowBatchTransport() *batchTransport {
	return batchTransportPool.Get().(*batchTransport)
}

func releaseBatchTransport(tx *batchTransport) {
	if tx == nil {
		return
	}
	clear(tx.envelopes)
	if cap(tx.envelopes) <= maxPooledBatchTransportCap {
		tx.envelopes = tx.envelopes[:0]
	} else {
		tx.envelopes = make([]Envelope, 0, 16)
	}
	batchTransportPool.Put(tx)
}

// readBarrierKey is the fixed 16-byte big-endian (term, sequence) identifier
// carried in Raft ReadIndex RequestCtx without heap string/slice allocations.
type readBarrierKey [16]byte

func encodeReadBarrierKey(term, seq uint64) readBarrierKey {
	var key readBarrierKey
	binary.BigEndian.PutUint64(key[:8], term)
	binary.BigEndian.PutUint64(key[8:], seq)
	return key
}

func decodeReadBarrierKey(raw []byte) (readBarrierKey, bool) {
	if len(raw) != len(readBarrierKey{}) {
		return readBarrierKey{}, false
	}
	var key readBarrierKey
	copy(key[:], raw)
	return key, true
}

// readBarrierRequest completes only after ReadIndex quorum confirmation and
// durable local apply. Canceled unconfirmed requests remain counted until Raft
// answers or leadership changes, bounding Raft's own uncancelable read queue.
type readBarrierRequest struct {
	ctx          context.Context
	resp         chan error
	cancelCh     chan struct{}
	cancelWakeFn func()
	batchResp    chan int
	batchIdx     int
	result       error
	done         atomic.Bool
	term         uint64
	index        uint64
	// key stores the 16-byte ReadIndex context inline in the request struct so
	// RawNode.ReadIndex(request.key[:]) avoids per-barrier string/[]byte allocs.
	key readBarrierKey
	// batchKeys names earlier callers admitted in the same control batch before
	// this fresh ReadIndex was issued. mu guards confirmation and release.
	batchKeys       []readBarrierKey
	inlineBatchKeys [inlineReadBarrierBatchKeys]readBarrierKey
	// isRoundLeader marks the single request whose key was submitted to
	// RawNode.ReadIndex for an unconfirmed quorum round. Guarded by slot.mu.
	isRoundLeader bool
	// timing is observation-only; the returning caller detaches it so late Raft
	// confirmation cannot retain or mutate a finished historical group.
	timing atomic.Pointer[readBarrierTiming]
	// ownerRuntime, ownerBatch, owners, and workerReleased coordinate Runtime-scoped
	// pooling across the caller and Raft worker without ever recycling an active channel.
	ownerRuntime   *Runtime
	ownerBatch     *readBarrierBatch
	owners         atomic.Int32
	workerReleased atomic.Bool
}

func (r *Runtime) acquireReadBarrierRequest(ctx context.Context) *readBarrierRequest {
	var req *readBarrierRequest
	r.readBarrierMu.Lock()
	if n := len(r.readBarrierFree); n > 0 {
		req = r.readBarrierFree[n-1]
		r.readBarrierFree[n-1] = nil
		r.readBarrierFree = r.readBarrierFree[:n-1]
	}
	r.readBarrierMu.Unlock()
	if req == nil {
		req = &readBarrierRequest{
			resp:     make(chan error, 1),
			cancelCh: make(chan struct{}, 1),
		}
		req.cancelWakeFn = func() {
			select {
			case req.cancelCh <- struct{}{}:
			default:
			}
		}
	}
	req.ctx = ctx
	req.ownerRuntime = r
	req.owners.Store(2)
	req.workerReleased.Store(false)
	return req
}

func (r *Runtime) putReadBarrierRequest(req *readBarrierRequest) {
	if r == nil || req == nil {
		return
	}
	r.readBarrierMu.Lock()
	if !r.readBarriersClosed && len(r.readBarrierFree) < maxPooledReadBarriers {
		r.readBarrierFree = append(r.readBarrierFree, req)
	}
	r.readBarrierMu.Unlock()
}

func (r *Runtime) closeReadBarrierPool() {
	if r == nil {
		return
	}
	r.readBarrierMu.Lock()
	r.readBarriersClosed = true
	r.readBarrierFree = nil
	for i := range r.readBarrierBatchFree {
		r.readBarrierBatchFree[i] = nil
	}
	r.readBarrierMu.Unlock()
}

func (r *readBarrierRequest) releaseCaller() {
	if r == nil || r.ownerRuntime == nil {
		return
	}
	r.dropOwner()
}

func (r *readBarrierRequest) releaseWorker() {
	if r == nil || (r.ownerRuntime == nil && r.ownerBatch == nil) {
		return
	}
	if !r.workerReleased.CompareAndSwap(false, true) {
		return
	}
	if r.ownerBatch != nil {
		r.ownerBatch.dropOwner()
		return
	}
	r.dropOwner()
}

func (r *readBarrierRequest) dropOwner() {
	if r.owners.Add(-1) != 0 {
		return
	}
	rt := r.ownerRuntime
	r.ownerRuntime = nil
	r.ctx = nil
	r.batchResp = nil
	r.batchIdx = 0
	r.result = nil
	r.done.Store(false)
	r.term = 0
	r.index = 0
	r.key = readBarrierKey{}
	r.batchKeys = nil
	r.isRoundLeader = false
	r.timing.Store(nil)
	select {
	case <-r.resp:
	default:
	}
	if r.cancelCh != nil {
		select {
		case <-r.cancelCh:
		default:
		}
	}
	rt.putReadBarrierRequest(r)
}

func (r *readBarrierRequest) finish(err error) {
	if r.done.CompareAndSwap(false, true) {
		r.timing.Load().finish(err)
		if r.batchResp != nil {
			r.result = err
			r.batchResp <- r.batchIdx
			return
		}
		r.resp <- err
	}
}

// ReadBarrierObserver optionally receives the caller-visible wait of each
// read barrier with a fixed result label; implementations must not block.
type ReadBarrierObserver interface {
	ObserveSlotReadBarrier(result string, d time.Duration)
}

// observeReadBarrier maps err onto a fixed label set so series stay bounded.
func observeReadBarrier(observer SchedulerObserver, err error, d time.Duration) {
	o, ok := observer.(ReadBarrierObserver)
	if !ok || o == nil {
		return
	}
	if d < 0 {
		d = 0
	}
	result := "error"
	switch {
	case err == nil:
		result = "ok"
	case errors.Is(err, ErrNotLeader):
		result = "not_leader"
	case errors.Is(err, ErrSlotBusy):
		result = "busy"
	case errors.Is(err, context.Canceled):
		result = "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		result = "deadline"
	}
	o.ObserveSlotReadBarrier(result, d)
}

// ReadBarrier obtains a fresh quorum read index from the local leader and waits
// for durable application. It neither forwards nor appends a log entry.
func (r *Runtime) ReadBarrier(ctx context.Context, slotID SlotID) (err error) {
	started := time.Now()
	defer func() { observeReadBarrier(r.opts.Observer, err, time.Since(started)) }()
	return r.readBarrier(ctx, slotID)
}

// batchTransport buffers outbound Ready envelopes produced across multiple idle
// Slots during one ReadBarriers or StepBatch pass so the underlying Transport
// can pack all peer-bound messages into one frame per peer. It intentionally
// does not implement ReadyMessagePayloadOwner because envelopes outlive each
// Slot's individual processReady turn.
type batchTransport struct {
	envelopes []Envelope
}

func (b *batchTransport) Send(_ context.Context, batch []Envelope) error {
	b.envelopes = append(b.envelopes, batch...)
	return nil
}

func (r *readBarrierRequest) setBatchKeys(keys []readBarrierKey) {
	if len(keys) == 0 {
		r.batchKeys = nil
		return
	}
	if len(keys) <= len(r.inlineBatchKeys) {
		copy(r.inlineBatchKeys[:len(keys)], keys)
		r.batchKeys = r.inlineBatchKeys[:len(keys)]
		return
	}
	r.batchKeys = append([]readBarrierKey(nil), keys...)
}

// ReadBarriers obtains a fresh quorum read index for every Slot in slotIDs and
// waits for durable application on each Slot independently. When multiple idle
// local Slots are queried without per-request tracing, their outbound ReadIndex
// heartbeats are collected and flushed through Transport.Send in one batch so
// peer frames coalesce deterministically without artificial delay.
func (r *Runtime) ReadBarriers(ctx context.Context, slotIDs []SlotID) []error {
	return r.ReadBarriersInto(ctx, slotIDs, nil)
}

// ReadBarriersInto behaves identically to ReadBarriers while reusing caller dst
// capacity when large enough to avoid per-call []error slice allocations.
func (r *Runtime) ReadBarriersInto(ctx context.Context, slotIDs []SlotID, dst []error) []error {
	if len(slotIDs) == 0 {
		return nil
	}
	var errs []error
	if cap(dst) >= len(slotIDs) {
		errs = dst[:len(slotIDs)]
		clear(errs)
	} else {
		errs = make([]error, len(slotIDs))
	}
	if len(slotIDs) == 1 {
		errs[0] = r.ReadBarrier(ctx, slotIDs[0])
		return errs
	}
	if ctx == nil {
		ctx = context.Background()
	}
	started := time.Now()
	if err := ctx.Err(); err != nil {
		for i := range errs {
			errs[i] = err
			observeReadBarrier(r.opts.Observer, err, time.Since(started))
		}
		return errs
	}
	trace := rpctrace.From(ctx)
	tracing := r.opts.ReadBarrierTracing && trace != nil

	var slotStack [16]*slot
	var slots []*slot
	if len(slotIDs) <= len(slotStack) {
		slots = slotStack[:len(slotIDs)]
	} else {
		slots = make([]*slot, len(slotIDs))
	}
	r.mu.RLock()
	if r.closed {
		r.mu.RUnlock()
		for i := range errs {
			errs[i] = ErrRuntimeClosed
			observeReadBarrier(r.opts.Observer, ErrRuntimeClosed, time.Since(started))
		}
		return errs
	}
	for i, id := range slotIDs {
		slots[i] = r.slots[id]
	}
	r.mu.RUnlock()

	// Reuse a Runtime-scoped readBarrierBatch (request slab + buffered channel)
	// when len(slotIDs) <= 64, reducing per-call allocations while preserving
	// exact per-Slot alignment, cancellation, and synctest bubble isolation.
	batch := r.acquireReadBarrierBatch(len(slotIDs))
	defer batch.releaseCaller()
	reqSlab := batch.reqs[:len(slotIDs)]
	batchResp := batch.resp
	var (
		submittedBuf [32]int
		submitted    []int
		timings      []*readBarrierTiming
	)
	if len(slotIDs) <= len(submittedBuf) {
		submitted = submittedBuf[:0]
	} else {
		submitted = make([]int, 0, len(slotIDs))
	}
	if tracing {
		timings = make([]*readBarrierTiming, len(slotIDs))
	}
	var batchTx *batchTransport
	if !tracing {
		batchTx = borrowBatchTransport()
		defer releaseBatchTransport(batchTx)
	}

	remaining := 0
	allowPacedWave := !tracing && r.shouldParkIntoReadWave(started)
	for i, id := range slotIDs {
		g := slots[i]
		if g == nil {
			errs[i] = ErrSlotNotFound
			observeReadBarrier(r.opts.Observer, ErrSlotNotFound, time.Since(started))
			continue
		}
		req := &reqSlab[i]
		req.ctx = ctx
		req.batchResp = batchResp
		req.batchIdx = i
		if batch.ownerRuntime != nil {
			req.ownerBatch = batch
			req.workerReleased.Store(false)
			batch.addWorker()
		}
		var timing *readBarrierTiming
		if tracing && g.readBarrierTracing {
			t := &readBarrierTiming{}
			t.points[0] = time.Now()
			if g.registerReadTiming(t) {
				req.timing.Store(t)
				timing = t
				timings[i] = t
			} else {
				trace.DropBarrierGroup()
			}
		}
		if !tracing {
			if parked, waveLen := g.tryParkReadBarrierNextWaveWithPacing(req, allowPacedWave, started); parked {
				r.registerReadWaveSlot(g, started, waveLen)
				submitted = append(submitted, i)
				remaining++
				continue
			}
			if r.tryInlineReadBarrier(g, req, batchTx) {
				submitted = append(submitted, i)
				remaining++
				continue
			}
		}
		if err := g.enqueueControl(controlAction{kind: controlReadBarrier, readBarrier: req}); err != nil {
			if timing != nil {
				req.timing.Store(nil)
				timing.finish(err)
				g.unregisterReadTiming(timing)
				timing.publish(trace)
				timings[i] = nil
			}
			req.releaseWorker()
			errs[i] = err
			observeReadBarrier(r.opts.Observer, err, time.Since(started))
			continue
		}
		r.scheduler.enqueue(id)
		submitted = append(submitted, i)
		remaining++
	}

	if batchTx != nil && len(batchTx.envelopes) > 0 {
		_ = r.opts.Transport.Send(context.Background(), batchTx.envelopes)
	}

	canceled := false
	var (
		cancelCh       <-chan struct{}
		parentCancelCh <-chan struct{}
	)
	if remaining > 0 {
		notifyInstalled := false
		if lttn, ok := ctx.(barrierLocalTimerTokenCancelNotifier); ok && batch.cancelCh != nil {
			select {
			case <-batch.cancelCh:
			default:
			}
			parentDone, token, installed, alreadyDone := lttn.InstallLocalTimerNotifyToken(batch.cancelWakeFn)
			if alreadyDone {
				canceled = true
				ctxErr := ctx.Err()
				if ctxErr == nil {
					ctxErr = context.Canceled
				}
				for _, sIdx := range submitted {
					reqSlab[sIdx].finish(ctxErr)
				}
				notifyInstalled = true
			} else if installed {
				cancelCh = batch.cancelCh
				parentCancelCh = parentDone
				// LIFO defer ensures DetachLocalTimerNotifyToken completes before batch.releaseCaller.
				defer lttn.DetachLocalTimerNotifyToken(token)
				notifyInstalled = true
			}
		}
		if !notifyInstalled {
			if ltn, ok := ctx.(barrierLocalTimerCancelNotifier); ok && batch.cancelCh != nil {
				select {
				case <-batch.cancelCh:
				default:
				}
				parentDone, installed, alreadyDone := ltn.InstallLocalTimerNotify(batch.cancelWakeFn)
				if alreadyDone {
					canceled = true
					ctxErr := ctx.Err()
					if ctxErr == nil {
						ctxErr = context.Canceled
					}
					for _, sIdx := range submitted {
						reqSlab[sIdx].finish(ctxErr)
					}
					notifyInstalled = true
				} else if installed {
					cancelCh = batch.cancelCh
					parentCancelCh = parentDone
					// LIFO defer ensures DetachLocalTimerNotify completes before batch.releaseCaller.
					defer ltn.DetachLocalTimerNotify()
					notifyInstalled = true
				}
			}
		}
		if !notifyInstalled {
			if cn, ok := ctx.(barrierCancelNotifier); ok && batch.cancelCh != nil {
				select {
				case <-batch.cancelCh:
				default:
				}
				installed, alreadyDone := cn.InstallCancelNotify(batch.cancelWakeFn)
				if alreadyDone {
					canceled = true
					ctxErr := ctx.Err()
					if ctxErr == nil {
						ctxErr = context.Canceled
					}
					for _, sIdx := range submitted {
						reqSlab[sIdx].finish(ctxErr)
					}
				} else if installed {
					cancelCh = batch.cancelCh
					// LIFO defer ensures DetachCancelNotify completes before batch.releaseCaller.
					defer cn.DetachCancelNotify()
				} else {
					cancelCh = ctx.Done()
				}
			} else {
				cancelCh = ctx.Done()
			}
		}
	}
	for remaining > 0 {
		var idx int
		if !canceled {
			select {
			case idx = <-batchResp:
			case <-cancelCh:
				canceled = true
				ctxErr := ctx.Err()
				for _, sIdx := range submitted {
					reqSlab[sIdx].finish(ctxErr)
				}
				idx = <-batchResp
			case <-parentCancelCh:
				canceled = true
				ctxErr := ctx.Err()
				for _, sIdx := range submitted {
					reqSlab[sIdx].finish(ctxErr)
				}
				idx = <-batchResp
			}
		} else {
			idx = <-batchResp
		}
		remaining--
		err := reqSlab[idx].result
		if timings != nil && timings[idx] != nil {
			t := timings[idx]
			reqSlab[idx].timing.Store(nil)
			t.finish(err)
			slots[idx].unregisterReadTiming(t)
			t.publish(trace)
		}
		errs[idx] = err
		observeReadBarrier(r.opts.Observer, err, time.Since(started))
	}
	return errs
}

// StepBatch delivers a transport batch of Raft envelopes to their local Slots.
// Pure in-memory heartbeats (MsgHeartbeat and MsgHeartbeatResp) targeting idle
// Slots at the current term without commit advancement are stepped inline and
// their outbound replies are flushed through Transport.Send in one batch. All
// other messages and busy Slots use the standard queued worker pipeline.
// Missing or closed Slots are ignored so one removed Slot cannot drop Raft
// traffic for sibling Slots in the same transport frame.
func (r *Runtime) StepBatch(ctx context.Context, envelopes []Envelope) error {
	return r.stepBatch(ctx, envelopes, false)
}

// StepBatchBorrowed steps envelopes whose Message.Context slices may borrow a
// caller-owned wire buffer that is only valid until StepBatchBorrowed returns.
// Synchronous inline heartbeat handling consumes Context before returning when
// Transport owns Ready payloads; any queued, traced, or non-owning fallback
// clones Message.Context before enqueueing.
func (r *Runtime) StepBatchBorrowed(ctx context.Context, envelopes []Envelope) error {
	return r.stepBatch(ctx, envelopes, true)
}

func (r *Runtime) stepBatch(ctx context.Context, envelopes []Envelope, borrowedContext bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(envelopes) == 0 {
		return nil
	}
	if r.opts.ReadBarrierTracing {
		for _, env := range envelopes {
			if borrowedContext && len(env.Message.Context) > 0 {
				env.Message.Context = bytes.Clone(env.Message.Context)
			}
			err := r.Step(ctx, env)
			if errors.Is(err, ErrSlotNotFound) || errors.Is(err, ErrSlotClosed) {
				continue
			}
			if err != nil {
				return err
			}
		}
		return nil
	}

	var slotStack [16]*slot
	var slots []*slot
	if len(envelopes) <= len(slotStack) {
		slots = slotStack[:len(envelopes)]
	} else {
		slots = make([]*slot, len(envelopes))
	}
	r.mu.RLock()
	if r.closed {
		r.mu.RUnlock()
		return ErrRuntimeClosed
	}
	for i := range envelopes {
		slots[i] = r.slots[envelopes[i].SlotID]
	}
	r.mu.RUnlock()

	allowBorrowedInline := !borrowedContext || transportOwnsReadyMessagePayloads(r.opts.Transport)
	batchTx := borrowBatchTransport()
	defer releaseBatchTransport(batchTx)
	for i := range envelopes {
		g := slots[i]
		if g == nil {
			continue
		}
		env := envelopes[i]
		if allowBorrowedInline &&
			(env.Message.Type == raftpb.MsgHeartbeat || env.Message.Type == raftpb.MsgHeartbeatResp) &&
			r.tryInlineStep(g, env.Message, batchTx) {
			continue
		}
		if borrowedContext && len(env.Message.Context) > 0 {
			env.Message.Context = bytes.Clone(env.Message.Context)
		}
		if err := g.enqueueRequest(env.Message); err != nil {
			if errors.Is(err, ErrSlotClosed) {
				continue
			}
			if len(batchTx.envelopes) > 0 {
				_ = r.opts.Transport.Send(context.Background(), batchTx.envelopes)
			}
			return err
		}
		r.scheduler.enqueue(env.SlotID)
	}
	if len(batchTx.envelopes) > 0 {
		_ = r.opts.Transport.Send(context.Background(), batchTx.envelopes)
	}
	return nil
}

func (g *slot) hasPendingInlineBlocker() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.requests) > 0 ||
		len(g.controls) > 0 ||
		g.tickPending ||
		len(g.storageCompletions) > 0 ||
		g.compactionPending ||
		g.compactionDone != nil
}

func (r *Runtime) tryInlineReadBarrier(g *slot, req *readBarrierRequest, batchTx *batchTransport) bool {
	if !r.scheduler.tryBegin(g.id) {
		return false
	}
	if !g.beginProcessing() {
		r.scheduler.finish(g.id, false)
		return false
	}
	if g.storageCountPaused || g.hasPendingInlineBlocker() || g.rawNode.HasReady() {
		g.finishProcessing()
		r.scheduler.finish(g.id, false)
		return false
	}
	g.statusRefreshedInPass = false
	g.issueReadBarrier(req)
	requeue := false
	if g.rawNode.HasReady() {
		_, requeue = g.processReadyWithBatch(context.Background(), r.opts.Transport, batchTx)
	}
	if g.shouldProcess() {
		st := g.rawNode.BasicStatus()
		if st != g.lastRefreshedBasic || g.needsFullStatusRefresh() {
			g.refreshStatus()
		}
	}
	g.finishProcessing()
	r.scheduler.finish(g.id, requeue)
	return true
}

func (r *Runtime) tryInlineStep(g *slot, msg raftpb.Message, batchTx *batchTransport) bool {
	if !r.scheduler.tryBegin(g.id) {
		return false
	}
	if !g.beginProcessing() {
		r.scheduler.finish(g.id, false)
		return false
	}
	if g.storageCountPaused || g.hasPendingInlineBlocker() || g.rawNode.HasReady() {
		g.finishProcessing()
		r.scheduler.finish(g.id, false)
		return false
	}
	st := g.rawNode.BasicStatus()
	canStep := false
	switch msg.Type {
	case raftpb.MsgHeartbeat:
		// Only same-term follower heartbeats without commit advancement are
		// guaranteed pure in-memory (no HardState/entry/apply storage work).
		canStep = st.RaftState == raft.StateFollower &&
			msg.Term == st.Term &&
			msg.From == st.Lead &&
			msg.Commit <= st.Commit
	case raftpb.MsgHeartbeatResp:
		// Same-term leader heartbeat responses never produce HardState or log
		// writes; any ReadStates complete immediately and any lag catch-up
		// MsgApp is routed out through batchTx.
		canStep = st.RaftState == raft.StateLeader && msg.Term == st.Term
	}
	if !canStep {
		g.finishProcessing()
		r.scheduler.finish(g.id, false)
		return false
	}
	g.statusRefreshedInPass = false
	_ = g.rawNode.Step(msg)
	requeue := false
	for pass := 0; pass < 2 && g.rawNode.HasReady(); pass++ {
		_, requeue = g.processReadyWithBatch(context.Background(), r.opts.Transport, batchTx)
		if !requeue || g.storageCountPaused {
			break
		}
	}
	if g.shouldProcess() {
		after := g.rawNode.BasicStatus()
		if after != g.lastRefreshedBasic || g.needsFullStatusRefresh() {
			g.refreshStatus()
		}
	}
	g.finishProcessing()
	r.scheduler.finish(g.id, requeue)
	return true
}

func (r *Runtime) readBarrier(ctx context.Context, slotID SlotID) (err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.RLock()
	if r.closed {
		r.mu.RUnlock()
		return ErrRuntimeClosed
	}
	g, ok := r.slots[slotID]
	r.mu.RUnlock()
	if !ok {
		return ErrSlotNotFound
	}
	request := r.acquireReadBarrierRequest(ctx)
	// LIFO defer order ensures tracing detaches request.timing before releaseCaller
	// can recycle request into r.readBarrierFree.
	defer request.releaseCaller()
	if g.readBarrierTracing {
		if trace := rpctrace.From(ctx); trace != nil {
			timing := &readBarrierTiming{}
			timing.points[0] = time.Now()
			if g.registerReadTiming(timing) {
				request.timing.Store(timing)
				defer func() {
					request.timing.Store(nil)
					timing.finish(err)
					g.unregisterReadTiming(timing)
					timing.publish(trace)
				}()
			} else {
				trace.DropBarrierGroup()
			}
		}
	}
	if !g.readBarrierTracing {
		now := time.Now()
		allowPacedWave := r.shouldJoinArmedReadWave(now)
		if parked, waveLen := g.tryParkReadBarrierNextWaveWithPacing(request, allowPacedWave, now); parked {
			// Parked into the active next-wave queue; register on the Runtime wave
			// list when joining an already-armed synchronized wave, while pure
			// in-flight single-Slot piggybacks flush immediately on round confirm.
			if allowPacedWave {
				r.registerReadWaveSlot(g, now, waveLen)
			}
		} else if g.isMultiVoterLeader() && r.tryInlineReadBarrier(g, request, nil) {
			// Issued inline on an idle multi-voter leader without waking a worker.
		} else {
			if err := g.enqueueControl(controlAction{kind: controlReadBarrier, readBarrier: request}); err != nil {
				request.releaseWorker()
				return err
			}
			r.scheduler.enqueue(slotID)
		}
	} else {
		if err := g.enqueueControl(controlAction{kind: controlReadBarrier, readBarrier: request}); err != nil {
			request.releaseWorker()
			return err
		}
		r.scheduler.enqueue(slotID)
	}
	select {
	case err := <-request.resp:
		return err
	default:
	}
	if lttn, ok := ctx.(barrierLocalTimerTokenCancelNotifier); ok && request.cancelCh != nil {
		select {
		case <-request.cancelCh:
		default:
		}
		parentDone, token, installed, alreadyDone := lttn.InstallLocalTimerNotifyToken(request.cancelWakeFn)
		if alreadyDone {
			ctxErr := ctx.Err()
			if ctxErr == nil {
				ctxErr = context.Canceled
			}
			request.finish(ctxErr)
			return <-request.resp
		}
		if installed {
			defer lttn.DetachLocalTimerNotifyToken(token)
			select {
			case err := <-request.resp:
				return err
			case <-request.cancelCh:
				request.finish(ctx.Err())
				return <-request.resp
			case <-parentDone:
				request.finish(ctx.Err())
				return <-request.resp
			}
		}
	}
	if ltn, ok := ctx.(barrierLocalTimerCancelNotifier); ok && request.cancelCh != nil {
		select {
		case <-request.cancelCh:
		default:
		}
		parentDone, installed, alreadyDone := ltn.InstallLocalTimerNotify(request.cancelWakeFn)
		if alreadyDone {
			ctxErr := ctx.Err()
			if ctxErr == nil {
				ctxErr = context.Canceled
			}
			request.finish(ctxErr)
			return <-request.resp
		}
		if installed {
			defer ltn.DetachLocalTimerNotify()
			select {
			case err := <-request.resp:
				return err
			case <-request.cancelCh:
				request.finish(ctx.Err())
				return <-request.resp
			case <-parentDone:
				request.finish(ctx.Err())
				return <-request.resp
			}
		}
	}
	if cn, ok := ctx.(barrierCancelNotifier); ok && request.cancelCh != nil {
		select {
		case <-request.cancelCh:
		default:
		}
		installed, alreadyDone := cn.InstallCancelNotify(request.cancelWakeFn)
		if alreadyDone {
			ctxErr := ctx.Err()
			if ctxErr == nil {
				ctxErr = context.Canceled
			}
			request.finish(ctxErr)
			return <-request.resp
		}
		if installed {
			defer cn.DetachCancelNotify()
			select {
			case err := <-request.resp:
				return err
			case <-request.cancelCh:
				request.finish(ctx.Err())
				return <-request.resp
			}
		}
	}
	select {
	case err := <-request.resp:
		return err
	case <-ctx.Done():
		request.finish(ctx.Err())
		return <-request.resp
	}
}

func (g *slot) isMultiVoterLeader() bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	ok := g.status.Role == RoleLeader && len(g.status.CurrentVoters) > 1
	g.mu.Unlock()
	return ok
}

func (g *slot) nextReadWaveLen() int {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	n := len(g.nextReadWave)
	g.mu.Unlock()
	return n
}

// shouldParkIntoReadWave reports whether callers arriving now should join the
// Runtime's active or phase-locked cross-Slot ReadBarrier wave window.
// Idle and sequential single-caller workloads return false for 0ms dispatch.
func (r *Runtime) shouldParkIntoReadWave(now time.Time) bool {
	if r == nil {
		return false
	}
	r.readWaveMu.Lock()
	defer r.readWaveMu.Unlock()
	if r.readWaveWindow <= 0 || r.readWaveClosed {
		return false
	}
	if r.readWaveArmed && !r.readWaveFlushEarly && now.Before(r.readWaveDeadline) {
		return true
	}
	return r.isReadWavePhaseLockedLocked(now)
}

// shouldJoinArmedReadWave reports whether an already-armed synchronized
// cross-Slot ReadBarrier wave is currently open. Single-Slot point ReadBarrier
// calls join an open wave when one is already armed, but never re-arm a fresh
// wave from idle phase-lock grace on their own so sequential single-Slot loops
// cannot trap into N * readWaveWindow latency amplification.
func (r *Runtime) shouldJoinArmedReadWave(now time.Time) bool {
	if r == nil {
		return false
	}
	r.readWaveMu.Lock()
	ok := r.readWaveWindow > 0 && !r.readWaveClosed &&
		r.readWaveArmed && !r.readWaveFlushEarly && now.Before(r.readWaveDeadline)
	r.readWaveMu.Unlock()
	return ok
}

func (r *Runtime) isReadWavePhaseLockedLocked(now time.Time) bool {
	if !r.readWaveLastCoalesced {
		return false
	}
	return now.Before(r.readWaveIdleExpireAt) || now.Before(r.readWaveNextEligibleAt)
}

// nextReadWaveDeadlineLocked computes the next synchronized wave deadline under
// r.readWaveMu. When re-arming close to readWaveNextEligibleAt, it enforces a
// half-window minimum collection floor so late arrivals do not arm a sub-ms
// stub wave that flushes solo and breaks phase-locking.
func (r *Runtime) nextReadWaveDeadlineLocked(now time.Time) time.Time {
	deadline := now.Add(r.readWaveWindow)
	if r.readWaveLastCoalesced && now.Before(r.readWaveNextEligibleAt) && r.readWaveNextEligibleAt.Before(deadline) {
		minDeadline := now.Add(r.readWaveWindow / 2)
		if r.readWaveNextEligibleAt.After(minDeadline) {
			deadline = r.readWaveNextEligibleAt
		} else {
			deadline = minDeadline
		}
	}
	return deadline
}

// registerReadWaveSlot records g on the Runtime's synchronized wave list and
// arms the lazy ticker-owned wave timer (or triggers immediate early flush once
// readBarrierWaveFlushThreshold is reached).
func (r *Runtime) registerReadWaveSlot(g *slot, now time.Time, waveLen int) {
	if r == nil || g == nil {
		return
	}
	wake := false
	flushNow := false
	r.readWaveMu.Lock()
	if r.readWaveWindow > 0 && !r.readWaveClosed {
		found := false
		for _, existing := range r.readWaveSlots {
			if existing == g {
				found = true
				break
			}
		}
		if !found {
			r.readWaveSlots = append(r.readWaveSlots, g)
		}
		if !r.readWaveArmed {
			r.readWaveArmed = true
			r.readWaveDeadline = r.nextReadWaveDeadlineLocked(now)
			wake = true
		}
		if waveLen >= readBarrierWaveFlushThreshold && !r.readWaveFlushEarly {
			r.readWaveFlushEarly = true
			flushNow = true
			wake = true
		}
	}
	r.readWaveMu.Unlock()
	if flushNow {
		r.signalReadWaveFlush()
	}
	if wake {
		r.signalReadWaveWake()
	}
}

// shouldHoldReadWave reports whether g's parked nextReadWave should wait for
// the Runtime's open or phase-locked synchronized cross-Slot wave deadline
// instead of emitting an isolated single-Slot ReadIndex round immediately.
func (r *Runtime) shouldHoldReadWave(g *slot, waveLen int, parkedSince time.Time) bool {
	return r.shouldHoldReadWaveWithRearm(g, waveLen, parkedSince, true)
}

func (r *Runtime) shouldHoldReadWaveWithRearm(g *slot, waveLen int, parkedSince time.Time, allowRearm bool) bool {
	if r == nil || g == nil || waveLen >= readBarrierWaveFlushThreshold {
		return false
	}
	now := time.Now()
	wake := false
	held := false
	r.readWaveMu.Lock()
	if r.readWaveWindow > 0 && !r.readWaveClosed &&
		(parkedSince.IsZero() || now.Sub(parkedSince) < r.readWaveWindow) {
		if r.readWaveArmed {
			if !r.readWaveFlushEarly && now.Before(r.readWaveDeadline) {
				held = true
			}
		} else if allowRearm && r.isReadWavePhaseLockedLocked(now) {
			r.readWaveArmed = true
			r.readWaveDeadline = r.nextReadWaveDeadlineLocked(now)
			wake = true
			held = true
		}
		if held {
			found := false
			for _, existing := range r.readWaveSlots {
				if existing == g {
					found = true
					break
				}
			}
			if !found {
				r.readWaveSlots = append(r.readWaveSlots, g)
			}
		}
	}
	r.readWaveMu.Unlock()
	if wake {
		r.signalReadWaveWake()
	}
	return held
}

func (r *Runtime) readWaveTimerState() (armed, flushEarly bool, deadline time.Time) {
	r.readWaveMu.Lock()
	armed = r.readWaveArmed && !r.readWaveClosed
	flushEarly = r.readWaveFlushEarly
	deadline = r.readWaveDeadline
	r.readWaveMu.Unlock()
	return armed, flushEarly, deadline
}

func (r *Runtime) hasDueReadWave(now time.Time) bool {
	r.readWaveMu.Lock()
	due := !r.readWaveClosed && r.readWaveArmed && (r.readWaveFlushEarly || !now.Before(r.readWaveDeadline))
	r.readWaveMu.Unlock()
	return due
}

func (r *Runtime) signalReadWaveWake() {
	if r == nil || r.readWaveWake == nil {
		return
	}
	select {
	case r.readWaveWake <- struct{}{}:
	default:
	}
}

func (r *Runtime) signalReadWaveFlush() {
	if r == nil || r.readWaveFlushCh == nil {
		return
	}
	select {
	case r.readWaveFlushCh <- struct{}{}:
	default:
	}
}

func (r *Runtime) closeReadWaves() {
	if r == nil {
		return
	}
	r.readWaveMu.Lock()
	r.readWaveClosed = true
	r.readWaveArmed = false
	r.readWaveFlushEarly = false
	r.readWaveLastCoalesced = false
	r.readWaveQuietStreak = 0
	r.readWaveIdleExpireAt = time.Time{}
	clear(r.readWaveSlots)
	r.readWaveSlots = nil
	r.readWaveMu.Unlock()
}

// recordReadWaveFlushOutcome updates adaptive wave pacing after one scheduled
// flush. Once sustained concurrency enters coalesced mode, a single Poisson
// 1-envelope dip stays phase-locked; two consecutive non-coalesced flushes
// exit paced mode so idle/sequential callers return to the 0ms fast path.
func (r *Runtime) recordReadWaveFlushOutcome(coalesced bool, now time.Time) {
	if r == nil {
		return
	}
	r.readWaveMu.Lock()
	if coalesced {
		r.readWaveLastCoalesced = true
		r.readWaveQuietStreak = 0
	} else if r.readWaveLastCoalesced && r.readWaveQuietStreak == 0 {
		r.readWaveQuietStreak = 1
	} else {
		r.readWaveLastCoalesced = false
		r.readWaveQuietStreak = 0
		r.readWaveIdleExpireAt = time.Time{}
	}
	if r.readWaveWindow > 0 && !now.IsZero() {
		nextEligible := now.Add(r.readWaveWindow)
		if nextEligible.After(r.readWaveNextEligibleAt) {
			r.readWaveNextEligibleAt = nextEligible
		}
		if r.readWaveLastCoalesced {
			idleExpire := now.Add(readWaveIdleGraceMultiplier * r.readWaveWindow)
			if idleExpire.After(r.readWaveIdleExpireAt) {
				r.readWaveIdleExpireAt = idleExpire
			}
		}
	}
	r.readWaveMu.Unlock()
}

type readWaveFlushStats struct {
	maxSlotWave     int
	singleOrigins   int
	batchOrigins    int
	firstBatch      *readBarrierBatch
	busyFallbackOps int
}

func (s *readWaveFlushStats) recordWave(wave []*readBarrierRequest) {
	if len(wave) > s.maxSlotWave {
		s.maxSlotWave = len(wave)
	}
	for _, req := range wave {
		if req == nil {
			continue
		}
		if req.ownerBatch == nil {
			s.singleOrigins++
		} else if s.firstBatch == nil {
			s.firstBatch = req.ownerBatch
			s.batchOrigins++
		} else if req.ownerBatch != s.firstBatch {
			s.batchOrigins++
		}
	}
}

func (s *readWaveFlushStats) coalesced() bool {
	return s.maxSlotWave >= 2 || s.singleOrigins+s.batchOrigins >= 2 || s.busyFallbackOps >= 2
}

// flushScheduledReadWaves drains all due cross-Slot parked ReadBarrier waves on
// one worker turn, packing every idle Slot's fresh ReadIndex heartbeats into
// one Transport.Send batch and falling back to scheduler enqueue for busy Slots.
func (r *Runtime) flushScheduledReadWaves() {
	for {
		if !r.readWaveFlushMu.TryLock() {
			return
		}
		r.flushScheduledReadWavesLocked()
		r.readWaveFlushMu.Unlock()
		if !r.hasDueReadWave(time.Now()) {
			return
		}
	}
}

func (r *Runtime) flushScheduledReadWavesLocked() {
	now := time.Now()
	r.readWaveMu.Lock()
	if r.readWaveClosed || !r.readWaveArmed {
		r.readWaveMu.Unlock()
		return
	}
	if !r.readWaveFlushEarly && now.Before(r.readWaveDeadline) {
		r.readWaveMu.Unlock()
		r.signalReadWaveWake()
		return
	}
	var slotStack [16]*slot
	slots := append(slotStack[:0], r.readWaveSlots...)
	clear(r.readWaveSlots)
	r.readWaveSlots = r.readWaveSlots[:0]
	r.readWaveArmed = false
	r.readWaveFlushEarly = false
	r.readWaveLastFlushAt = now
	r.readWaveNextEligibleAt = now.Add(r.readWaveWindow)
	if r.readWaveLastCoalesced {
		idleExpire := now.Add(readWaveIdleGraceMultiplier * r.readWaveWindow)
		if idleExpire.After(r.readWaveIdleExpireAt) {
			r.readWaveIdleExpireAt = idleExpire
		}
	}
	r.readWaveMu.Unlock()

	if len(slots) == 0 {
		return
	}
	batchTx := borrowBatchTransport()
	defer releaseBatchTransport(batchTx)

	var stats readWaveFlushStats
	for _, g := range slots {
		r.tryInlineFlushReadWave(g, batchTx, &stats)
	}
	if len(batchTx.envelopes) > 0 {
		_ = r.opts.Transport.Send(context.Background(), batchTx.envelopes)
	}
	coalesced := stats.coalesced()
	r.recordReadWaveFlushOutcome(coalesced, now)
}

func (r *Runtime) tryInlineFlushReadWave(g *slot, batchTx *batchTransport, stats *readWaveFlushStats) {
	if g == nil {
		return
	}
	g.mu.Lock()
	if g.admissionErrLocked() != nil || g.unconfirmedReadRounds > 0 || len(g.nextReadWave) == 0 {
		g.mu.Unlock()
		return
	}
	g.mu.Unlock()

	if !r.scheduler.tryBegin(g.id) {
		stats.busyFallbackOps += g.nextReadWaveLen()
		r.scheduler.enqueue(g.id)
		return
	}
	if !g.beginProcessing() {
		r.scheduler.finish(g.id, false)
		stats.busyFallbackOps += g.nextReadWaveLen()
		r.scheduler.enqueue(g.id)
		return
	}
	if g.storageCountPaused || g.hasPendingInlineBlocker() || g.rawNode.HasReady() {
		g.finishProcessing()
		r.scheduler.finish(g.id, false)
		stats.busyFallbackOps += g.nextReadWaveLen()
		r.scheduler.enqueue(g.id)
		return
	}
	g.mu.Lock()
	if g.unconfirmedReadRounds > 0 || len(g.nextReadWave) == 0 {
		g.mu.Unlock()
		g.finishProcessing()
		r.scheduler.finish(g.id, false)
		return
	}
	wave := g.takeNextReadWaveLocked()
	g.mu.Unlock()

	stats.recordWave(wave)
	g.statusRefreshedInPass = false
	g.issueReadBarrierWave(wave)
	g.returnNextReadWave(wave)
	requeue := false
	if g.rawNode.HasReady() {
		_, requeue = g.processReadyWithBatch(context.Background(), r.opts.Transport, batchTx)
	}
	if g.shouldProcess() {
		st := g.rawNode.BasicStatus()
		if st != g.lastRefreshedBasic || g.needsFullStatusRefresh() {
			g.refreshStatus()
		}
	}
	g.finishProcessing()
	r.scheduler.finish(g.id, requeue)
}

func (r *Runtime) setReadBarrierWaveWindowForTest(d time.Duration) {
	r.readWaveMu.Lock()
	r.readWaveWindow = d
	r.readWaveMu.Unlock()
}

func (r *Runtime) armReadWaveForTest(deadline time.Time) {
	r.readWaveMu.Lock()
	r.readWaveArmed = true
	r.readWaveFlushEarly = false
	r.readWaveDeadline = deadline
	r.readWaveMu.Unlock()
	r.signalReadWaveWake()
}

// tryParkReadBarrierNextWave parks a non-traced ReadBarrier caller onto the
// Slot's next-wave batch while an earlier ReadIndex quorum round is already in
// flight on the wire, preventing MsgHeartbeat amplification while preserving
// strict linearizability (the parked wave receives a fresh ReadIndex round
// started strictly after all parked callers arrived).
func (g *slot) tryParkReadBarrierNextWave(request *readBarrierRequest) bool {
	parked, _ := g.tryParkReadBarrierNextWaveWithPacing(request, false, time.Time{})
	return parked
}

func (g *slot) tryParkReadBarrierNextWaveWithPacing(request *readBarrierRequest, allowPacedWave bool, now time.Time) (bool, int) {
	if g == nil || request == nil || g.readBarrierTracing {
		return false, 0
	}
	if request.done.Load() || request.ctx.Err() != nil {
		return false, 0
	}
	g.mu.Lock()
	if g.admissionErrLocked() != nil || g.status.Role != RoleLeader {
		g.mu.Unlock()
		return false, 0
	}
	inflight := g.unconfirmedReadRounds > 0 && g.unconfirmedRoundLeader != nil && !g.unconfirmedRoundLeader.done.Load()
	if !inflight && !allowPacedWave {
		g.mu.Unlock()
		return false, 0
	}
	if len(g.pendingReads)+len(g.nextReadWave) >= maxPendingReadBarriers {
		g.mu.Unlock()
		return false, 0
	}
	if len(g.nextReadWave) == 0 {
		g.nextReadWaveTerm = g.status.Term
		g.nextReadWaveSince = now
		g.nextReadWavePaced = false
	} else if g.nextReadWaveTerm != g.status.Term {
		g.mu.Unlock()
		return false, 0
	}
	if allowPacedWave {
		g.nextReadWavePaced = true
	}
	g.nextReadWave = append(g.nextReadWave, request)
	waveLen := len(g.nextReadWave)
	g.mu.Unlock()
	return true, waveLen
}

// takeNextReadWaveLocked swaps out the parked next-wave slice under g.mu while
// rotating in the retained scratch slice so steady-state parking avoids
// reallocating a fresh slice after every wave flush.
func (g *slot) takeNextReadWaveLocked() []*readBarrierRequest {
	wave := g.nextReadWave
	g.nextReadWaveSince = time.Time{}
	g.nextReadWavePaced = false
	if g.nextReadWaveScratch != nil {
		g.nextReadWave = g.nextReadWaveScratch[:0]
		g.nextReadWaveScratch = nil
	} else {
		g.nextReadWave = nil
	}
	return wave
}

func (g *slot) returnNextReadWave(wave []*readBarrierRequest) {
	if wave == nil {
		return
	}
	clear(wave)
	if cap(wave) > maxRetainedReadWaveCap {
		return
	}
	g.mu.Lock()
	if g.nextReadWaveScratch == nil {
		g.nextReadWaveScratch = wave[:0]
	}
	g.mu.Unlock()
}

// flushNextReadWaveIfIdle pops and issues all parked next-wave callers as one
// fresh ReadIndex round once no prior quorum round remains unconfirmed (unless
// held for an open synchronized cross-Slot wave deadline).
func (g *slot) flushNextReadWaveIfIdle() bool {
	g.mu.Lock()
	if g.unconfirmedReadRounds > 0 || len(g.nextReadWave) == 0 {
		g.mu.Unlock()
		return false
	}
	waveLen := len(g.nextReadWave)
	parkedSince := g.nextReadWaveSince
	paced := g.nextReadWavePaced
	g.mu.Unlock()
	if g.runtime != nil && g.runtime.shouldHoldReadWaveWithRearm(g, waveLen, parkedSince, paced) {
		return false
	}
	g.mu.Lock()
	if g.unconfirmedReadRounds > 0 || len(g.nextReadWave) == 0 {
		g.mu.Unlock()
		return false
	}
	wave := g.takeNextReadWaveLocked()
	g.mu.Unlock()
	g.issueReadBarrierWave(wave)
	g.returnNextReadWave(wave)
	return true
}

// flushNextReadWaveForTick rescues parked next-wave callers on periodic ticks
// when a prior heartbeat may have dropped or no synchronized cross-Slot wave
// holds them, without shattering an active, non-stalled synchronized wave.
func (g *slot) flushNextReadWaveForTick() bool {
	g.mu.Lock()
	if len(g.nextReadWave) == 0 {
		g.mu.Unlock()
		return false
	}
	waveLen := len(g.nextReadWave)
	parkedSince := g.nextReadWaveSince
	paced := g.nextReadWavePaced
	unconfirmed := g.unconfirmedReadRounds
	g.mu.Unlock()
	if g.runtime != nil && (unconfirmed == 0 || !parkedSince.IsZero()) &&
		g.runtime.shouldHoldReadWaveWithRearm(g, waveLen, parkedSince, paced) {
		return false
	}
	return g.flushNextReadWave()
}

// flushNextReadWave unconditionally pops and issues any parked next-wave
// callers as one fresh ReadIndex round (used on Tick fallback so a dropped
// earlier heartbeat cannot stall parked callers).
func (g *slot) flushNextReadWave() bool {
	g.mu.Lock()
	if len(g.nextReadWave) == 0 {
		g.mu.Unlock()
		return false
	}
	wave := g.takeNextReadWaveLocked()
	g.mu.Unlock()
	g.issueReadBarrierWave(wave)
	g.returnNextReadWave(wave)
	return true
}

func (g *slot) issueReadBarrierWave(wave []*readBarrierRequest) {
	if len(wave) == 0 {
		return
	}
	if len(wave) == 1 {
		g.issueReadBarrier(wave[0])
		return
	}
	var keyStack [16]readBarrierKey
	var keys []readBarrierKey
	if len(wave) <= len(keyStack) {
		keys = keyStack[:0]
	} else {
		keys = make([]readBarrierKey, 0, min(len(wave), maxPendingReadBarriers))
	}
	var last *readBarrierRequest
	for _, req := range wave {
		if key, ok := g.admitReadBarrier(req); ok {
			keys = append(keys, key)
			last = req
		}
	}
	if len(keys) == 0 {
		return
	}
	g.mu.Lock()
	if len(keys) > 1 {
		last.setBatchKeys(keys[:len(keys)-1])
	}
	last.isRoundLeader = true
	g.unconfirmedReadRounds++
	g.unconfirmedRoundLeader = last
	if g.readBarrierTracing {
		at := time.Now()
		for _, key := range keys {
			if request := g.pendingReads[key]; request != nil {
				request.timing.Load().mark(2, at)
			}
		}
	}
	g.mu.Unlock()
	g.rawNode.ReadIndex(last.key[:])
}

// issueReadBarrier runs exclusively on the owning Raft worker.
func (g *slot) issueReadBarrier(request *readBarrierRequest) {
	// If any callers were parked in nextReadWave (e.g., behind an earlier round
	// whose leader later canceled), fold them into this fresh quorum round.
	g.mu.Lock()
	var wave []*readBarrierRequest
	if len(g.nextReadWave) > 0 {
		wave = g.takeNextReadWaveLocked()
	}
	g.mu.Unlock()
	if len(wave) > 0 {
		wave = append(wave, request)
		g.issueReadBarrierWave(wave)
		g.returnNextReadWave(wave)
		return
	}
	if _, ok := g.admitReadBarrier(request); ok {
		g.mu.Lock()
		request.isRoundLeader = true
		g.unconfirmedReadRounds++
		g.unconfirmedRoundLeader = request
		g.mu.Unlock()
		if g.readBarrierTracing {
			if timing := request.timing.Load(); timing != nil {
				timing.mark(2, time.Now())
			}
		}
		g.rawNode.ReadIndex(request.key[:])
	}
}

// issueReadBarrierBatch shares one new quorum round only among contiguous
// controls already taken by this worker (plus any parked nextReadWave callers).
// Later arrivals require a new ReadIndex; every caller still owns its
// cancellation and one of the 256 pending positions.
func (g *slot) issueReadBarrierBatch(controls []controlAction) {
	if len(controls) == 1 {
		g.issueReadBarrier(controls[0].readBarrier)
		return
	}
	g.mu.Lock()
	var wave []*readBarrierRequest
	if len(g.nextReadWave) > 0 {
		wave = g.takeNextReadWaveLocked()
	}
	g.mu.Unlock()
	defer g.returnNextReadWave(wave)
	total := len(wave) + len(controls)
	var keyStack [16]readBarrierKey
	var keys []readBarrierKey
	if total <= len(keyStack) {
		keys = keyStack[:0]
	} else {
		keys = make([]readBarrierKey, 0, min(total, maxPendingReadBarriers))
	}
	var last *readBarrierRequest
	for _, req := range wave {
		if key, ok := g.admitReadBarrier(req); ok {
			keys = append(keys, key)
			last = req
		}
	}
	for _, action := range controls {
		if key, ok := g.admitReadBarrier(action.readBarrier); ok {
			keys = append(keys, key)
			last = action.readBarrier
		}
	}
	if len(keys) == 0 {
		return
	}
	g.mu.Lock()
	if len(keys) > 1 {
		last.setBatchKeys(keys[:len(keys)-1])
	}
	last.isRoundLeader = true
	g.unconfirmedReadRounds++
	g.unconfirmedRoundLeader = last
	if g.readBarrierTracing {
		at := time.Now()
		for _, key := range keys {
			if request := g.pendingReads[key]; request != nil {
				request.timing.Load().mark(2, at)
			}
		}
	}
	g.mu.Unlock()
	g.rawNode.ReadIndex(last.key[:])
}

// admitReadBarrier retains one caller under the existing leadership, durable
// current-term and pending-count fences before the worker issues a quorum round.
func (g *slot) admitReadBarrier(request *readBarrierRequest) (readBarrierKey, bool) {
	if g.readBarrierTracing && request != nil {
		if timing := request.timing.Load(); timing != nil {
			timing.mark(1, time.Now())
		}
	}
	if request == nil {
		return readBarrierKey{}, false
	}
	if request.done.Load() {
		request.releaseWorker()
		return readBarrierKey{}, false
	}
	if err := request.ctx.Err(); err != nil {
		request.finish(err)
		request.releaseWorker()
		return readBarrierKey{}, false
	}
	if err := g.currentErr(); err != nil {
		request.finish(err)
		request.releaseWorker()
		return readBarrierKey{}, false
	}
	st := g.rawNode.BasicStatus()
	if st.RaftState != raft.StateLeader {
		request.finish(ErrNotLeader)
		request.releaseWorker()
		return readBarrierKey{}, false
	}
	// etcd queues pre-current-term reads separately and does not clear that
	// queue on every term reset. Admit only after a durable current-term commit,
	// so the bounded requests live exclusively in Raft's resettable readOnly queue.
	// A remote majority can advance Commit beyond the local append in flight.
	// Its earlier durable committed prefix proves eligibility; ReadIndex still
	// selects the fresh index whose durable application gates completion.
	durableLast, lastErr := g.storageView.memory.LastIndex()
	committedTerm, termErr := g.storageView.memory.Term(min(st.Commit, durableLast))
	if lastErr != nil || termErr != nil || committedTerm != st.Term {
		request.finish(ErrSlotBusy)
		request.releaseWorker()
		return readBarrierKey{}, false
	}
	g.mu.Lock()
	if err := g.admissionErrLocked(); err != nil {
		g.mu.Unlock()
		request.finish(err)
		request.releaseWorker()
		return readBarrierKey{}, false
	}
	if len(g.pendingReads)+len(g.nextReadWave) >= maxPendingReadBarriers || g.readSequence == ^uint64(0) {
		g.mu.Unlock()
		request.finish(ErrSlotBusy)
		request.releaseWorker()
		return readBarrierKey{}, false
	}
	g.readSequence++
	key := encodeReadBarrierKey(st.Term, g.readSequence)
	request.term = st.Term
	request.key = key
	if g.pendingReads == nil {
		g.pendingReads = make(map[readBarrierKey]*readBarrierRequest)
	}
	g.pendingReads[key] = request
	g.mu.Unlock()
	return key, true
}
func (g *slot) acceptReadStates(states []raft.ReadState) {
	g.mu.Lock()
	defer g.mu.Unlock()
	var at time.Time
	if g.readBarrierTracing && len(states) > 0 {
		at = time.Now()
	}
	for _, state := range states {
		key, ok := decodeReadBarrierKey(state.RequestCtx)
		if !ok {
			continue
		}
		if request := g.pendingReads[key]; request != nil {
			if g.readBarrierTracing {
				request.timing.Load().mark(4, at)
				if g.durableAppliedIndex >= state.Index {
					request.timing.Load().mark(5, at)
				}
			}
			if request.isRoundLeader {
				request.isRoundLeader = false
				if g.unconfirmedReadRounds > 0 {
					g.unconfirmedReadRounds--
				}
				if g.unconfirmedRoundLeader == request {
					g.unconfirmedRoundLeader = nil
				}
			}
			request.index = state.Index
			for _, key := range request.batchKeys {
				if sibling := g.pendingReads[key]; sibling != nil {
					if g.readBarrierTracing {
						sibling.timing.Load().mark(4, at)
						if g.durableAppliedIndex >= state.Index {
							sibling.timing.Load().mark(5, at)
						}
					}
					sibling.index = state.Index
				}
			}
			request.batchKeys = nil
		}
	}
	g.completeReadBarriersLocked()
}
func (g *slot) completeReadBarriersLocked() {
	for key, request := range g.pendingReads {
		if g.status.Role != RoleLeader || request.term != g.status.Term {
			if request.isRoundLeader {
				request.isRoundLeader = false
				if g.unconfirmedReadRounds > 0 {
					g.unconfirmedReadRounds--
				}
				if g.unconfirmedRoundLeader == request {
					g.unconfirmedRoundLeader = nil
				}
			}
			request.finish(ErrNotLeader)
			delete(g.pendingReads, key)
			request.releaseWorker()
			continue
		}
		if err := request.ctx.Err(); err != nil {
			request.finish(err)
		}
		if request.index > 0 && (request.done.Load() || g.durableAppliedIndex >= request.index) {
			request.finish(nil)
			delete(g.pendingReads, key)
			request.releaseWorker()
		}
	}
	if len(g.nextReadWave) > 0 && (g.status.Role != RoleLeader || g.status.Term != g.nextReadWaveTerm) {
		g.failNextReadWaveLocked(ErrNotLeader)
	}
}
func (g *slot) failNextReadWaveLocked(err error) {
	if len(g.nextReadWave) == 0 {
		return
	}
	wave := g.nextReadWave
	for _, request := range wave {
		if request == nil {
			continue
		}
		request.finish(err)
		request.releaseWorker()
	}
	clear(wave)
	g.nextReadWaveSince = time.Time{}
	g.nextReadWavePaced = false
	if cap(wave) <= maxRetainedReadWaveCap {
		g.nextReadWave = wave[:0]
	} else {
		g.nextReadWave = nil
	}
}
func (g *slot) failReadBarriersLocked(err error) {
	g.unconfirmedReadRounds = 0
	g.unconfirmedRoundLeader = nil
	for key, request := range g.pendingReads {
		request.isRoundLeader = false
		request.finish(err)
		delete(g.pendingReads, key)
		request.releaseWorker()
	}
	g.failNextReadWaveLocked(err)
}

// failUnconfirmedReadCallersLocked releases callers after a transient Ready
// failure while retaining the count of requests still owned by live RawNode.
func (g *slot) failUnconfirmedReadCallersLocked(err error) {
	for key, request := range g.pendingReads {
		request.finish(err)
		if request.index > 0 {
			delete(g.pendingReads, key)
			request.releaseWorker()
		}
	}
	g.failNextReadWaveLocked(err)
}
