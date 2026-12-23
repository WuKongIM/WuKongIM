package node

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	runtimedelivery "github.com/WuKongIM/WuKongIM/internal/runtime/delivery"
	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

const (
	defaultDeliveryPushCoalesceWindow           = 2 * time.Millisecond
	defaultDeliveryPushBatchMaxItems            = 16
	defaultDeliveryPushBatchMaxBytes            = 64 << 10
	defaultDeliveryPushBatchMaxRoutes           = 512
	defaultDeliveryPushUnsupportedRetryInterval = 30 * time.Second

	deliveryPushBurstIdleGraceMultiplier = 3
	maxDeliveryPeerFreeTimers            = 4
	maxDeliveryPeerFreeBatches           = 8
	maxDeliveryBatchCtxFree              = 64
	maxPooledDeliveryBatchItemsBufBytes  = 64 << 10
	maxDeliveryBatchPoolWorkers          = 16
	deliveryBatchWorkerIdleTTL           = 5 * time.Second
)

var errDeliveryPushBatchPanic = errors.New("internal/access/node: delivery push batch panicked")

type deliveryLocalTimerTokenNotifier interface {
	InstallLocalTimerNotifyToken(notify func()) (parentDone <-chan struct{}, token uint64, installed bool, alreadyDone bool)
	DetachLocalTimerNotifyToken(token uint64)
}

type deliveryLocalTimerNotifier interface {
	InstallLocalTimerNotify(notify func()) (parentDone <-chan struct{}, installed bool, alreadyDone bool)
	DetachLocalTimerNotify()
}

type deliveryCancelNotifier interface {
	InstallCancelNotify(notify func()) (installed bool, alreadyDone bool)
	DetachCancelNotify()
}

// DeliveryPushBatchOptions configures adaptive cross-message coalescing for
// remote PushOwnerCounts RPCs.
type DeliveryPushBatchOptions struct {
	// CoalesceWindow is the burst collection window per owner node.
	// Zero uses the default (2 ms); negative values disable coalescing.
	CoalesceWindow time.Duration
	// MaxItems bounds the number of OwnerPush messages coalesced into one batch.
	MaxItems int
	// MaxBytes bounds the total serialized item bytes coalesced into one batch.
	MaxBytes int
	// MaxRoutes bounds the total recipient routes coalesced into one batch.
	MaxRoutes int
	// UnsupportedRetryInterval is how long a peer returning ErrServiceNotFound
	// stays on the single-RPC fast path before probing batch support again.
	UnsupportedRetryInterval time.Duration
	// Goroutines optionally tracks coalesced batch dispatch goroutines under
	// the node goroutine registry.
	Goroutines *goruntimeregistry.Registry
}

// DeliveryPushBatchClient wraps a cluster RPC client with adaptive per-peer
// micro-coalescing for PushOwnerCounts onto RPCDeliveryPushBatch (115),
// preserving a 0 us idle/sequential fast path and rolling-upgrade fallback to
// single RPCDeliveryPush (15) on clusternet.ErrServiceNotFound.
type DeliveryPushBatchClient struct {
	client     *Client
	node       PresenceRPCNode
	goroutines *goruntimeregistry.Registry

	window                   time.Duration
	maxItems                 int
	maxBytes                 int
	maxRoutes                int
	unsupportedRetryInterval time.Duration

	peersMu      sync.Mutex
	closed       bool
	peers        map[uint64]*deliveryPeerCoalescer
	batchCtxFree []*deliveryBatchContext
	batchWG      sync.WaitGroup

	workerTaskChPtr atomic.Pointer[chan *deliveryPushCoalesceBatch]
	workerClosed    atomic.Bool
	workerActive    atomic.Int32
	workerSpawns    atomic.Int64
	workerMu        sync.Mutex
	workerStopCh    chan struct{}
	workerWG        sync.WaitGroup
}

var (
	_ runtimedelivery.RemoteOwnerPusher      = (*DeliveryPushBatchClient)(nil)
	_ runtimedelivery.RemoteOwnerCountPusher = (*DeliveryPushBatchClient)(nil)
)

// NewDeliveryPushBatchClient constructs a coalescing remote delivery pusher.
func NewDeliveryPushBatchClient(node PresenceRPCNode, opts DeliveryPushBatchOptions) *DeliveryPushBatchClient {
	window := opts.CoalesceWindow
	if window == 0 {
		window = defaultDeliveryPushCoalesceWindow
	} else if window < 0 {
		window = 0
	}
	maxItems := opts.MaxItems
	if maxItems <= 0 {
		maxItems = defaultDeliveryPushBatchMaxItems
	}
	if maxItems > maxDeliveryPushBatchItems {
		maxItems = maxDeliveryPushBatchItems
	}
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultDeliveryPushBatchMaxBytes
	}
	if maxBytes > maxDeliveryPushBatchBytes-64 {
		maxBytes = maxDeliveryPushBatchBytes - 64
	}
	maxRoutes := opts.MaxRoutes
	if maxRoutes <= 0 {
		maxRoutes = defaultDeliveryPushBatchMaxRoutes
	}
	if maxRoutes > maxDeliveryPushBatchTotalRoutes {
		maxRoutes = maxDeliveryPushBatchTotalRoutes
	}
	retryInterval := opts.UnsupportedRetryInterval
	if retryInterval <= 0 {
		retryInterval = defaultDeliveryPushUnsupportedRetryInterval
	}
	return &DeliveryPushBatchClient{
		client:                   NewClient(node),
		node:                     node,
		goroutines:               opts.Goroutines,
		window:                   window,
		maxItems:                 maxItems,
		maxBytes:                 maxBytes,
		maxRoutes:                maxRoutes,
		unsupportedRetryInterval: retryInterval,
	}
}

// DoesNotRetainDeliveryPayload reports that DeliveryPushBatchClient always
// serializes OwnerPush payloads into detached wire buffers before waiting or
// returning, allowing callers to recycle PayloadLease buffers immediately.
func (c *DeliveryPushBatchClient) DoesNotRetainDeliveryPayload() bool {
	return c != nil
}

// PushOwner delegates full-result owner pushes directly to single RPCDeliveryPush.
func (c *DeliveryPushBatchClient) PushOwner(ctx context.Context, cmd onlinedelivery.OwnerPush) (onlinedelivery.OwnerPushResult, error) {
	if c == nil || c.client == nil {
		return onlinedelivery.OwnerPushResult{}, fmt.Errorf("internal/access/node: delivery rpc client not configured")
	}
	return c.client.PushOwner(ctx, cmd)
}

// PushOwnerCounts forwards one canonical owner push, using a 0 us fast path
// when the destination peer is idle and adaptively coalescing concurrent bursts
// onto RPCDeliveryPushBatch.
func (c *DeliveryPushBatchClient) PushOwnerCounts(ctx context.Context, cmd onlinedelivery.OwnerPush) (runtimedelivery.OwnerPushCountResult, error) {
	if c == nil || c.client == nil || c.node == nil {
		return runtimedelivery.OwnerPushCountResult{}, fmt.Errorf("internal/access/node: delivery rpc client not configured")
	}
	magic, itemSize, err := onlineDeliveryPushRequestMagicAndSize(cmd)
	if err != nil {
		return runtimedelivery.OwnerPushCountResult{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if cmd.OwnerNodeID == 0 || c.window <= 0 || itemSize > c.maxBytes || len(cmd.Routes) > c.maxRoutes {
		return c.client.pushOwnerCountsSingleEncoded(ctx, cmd, magic, itemSize)
	}
	peer, closed := c.peerCoalescer(cmd.OwnerNodeID)
	if closed || peer == nil {
		return c.client.pushOwnerCountsSingleEncoded(ctx, cmd, magic, itemSize)
	}
	now := time.Now()
	if until := peer.batchUnsupportedUntil.Load(); until != 0 && now.UnixNano() < until {
		return c.client.pushOwnerCountsSingleEncoded(ctx, cmd, magic, itemSize)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return runtimedelivery.OwnerPushCountResult{}, ctxErr
	}

	var (
		dispatchPrev *deliveryPushCoalesceBatch
		batch        *deliveryPushCoalesceBatch
		member       *deliveryPushCoalesceMember
		isCollector  bool
		runFastPath  bool
	)

	peer.mu.Lock()
	if peer.closed {
		peer.mu.Unlock()
		return c.client.pushOwnerCountsSingleEncoded(ctx, cmd, magic, itemSize)
	}
	if b := peer.collecting; b != nil && !b.sealed {
		if len(b.members) >= c.maxItems || b.totalBytes+itemSize > c.maxBytes || b.totalRoutes+len(cmd.Routes) > c.maxRoutes {
			dispatchPrev, _ = c.sealDeliveryBatchLocked(peer, b, now, nil)
		} else {
			member = b.appendMember(ctx, cmd, magic, itemSize)
			batch = b
			if b.liveCount >= c.maxItems || b.totalBytes >= c.maxBytes || b.totalRoutes >= c.maxRoutes {
				select {
				case b.sealEarlyCh <- struct{}{}:
				default:
				}
			}
		}
	}
	if batch == nil {
		if dispatchPrev == nil && peer.inflight == 0 && !(peer.lastBatchCoalesced && now.Before(peer.burstExpireAt)) {
			peer.inflight++
			runFastPath = true
		} else {
			b := peer.acquireBatch(cmd.OwnerNodeID)
			member = b.appendMember(ctx, cmd, magic, itemSize)
			b.collector = member
			b.collectDeadline = now.Add(c.window)
			peer.collecting = b
			batch = b
			isCollector = true
		}
	}
	peer.mu.Unlock()

	if dispatchPrev != nil {
		c.dispatchDeliveryPushBatch(dispatchPrev)
	}
	if runFastPath {
		res, callErr := c.client.pushOwnerCountsSingleEncoded(ctx, cmd, magic, itemSize)
		peer.mu.Lock()
		if peer.inflight > 0 {
			peer.inflight--
		}
		peer.mu.Unlock()
		return res, callErr
	}
	if isCollector {
		return c.collectDeliveryBatch(peer, batch, member, ctx)
	}
	return c.waitDeliveryBatchMember(peer, batch, member, ctx)
}

// Close flushes any active collecting wave, stops pooled timers, and joins all
// in-flight batched RPC executions. Calls after Close safely fall back to
// direct single-RPC delivery.
func (c *DeliveryPushBatchClient) Close() {
	if c == nil {
		return
	}
	c.peersMu.Lock()
	if c.closed {
		c.peersMu.Unlock()
		c.batchWG.Wait()
		c.workerWG.Wait()
		return
	}
	c.closed = true
	peers := make([]*deliveryPeerCoalescer, 0, len(c.peers))
	for _, p := range c.peers {
		peers = append(peers, p)
	}
	freeCtxs := c.batchCtxFree
	c.batchCtxFree = nil
	c.peersMu.Unlock()

	c.workerMu.Lock()
	if !c.workerClosed.Swap(true) && c.workerStopCh != nil {
		close(c.workerStopCh)
	}
	c.workerMu.Unlock()

	for _, bc := range freeCtxs {
		if bc == nil {
			continue
		}
		bc.mu.Lock()
		if bc.timer != nil {
			bc.timer.Stop()
			bc.timerArmed = false
		}
		bc.mu.Unlock()
	}

	now := time.Now()
	for _, peer := range peers {
		peer.mu.Lock()
		peer.closed = true
		for i, t := range peer.freeTimers {
			if t != nil {
				t.Stop()
				peer.freeTimers[i] = nil
			}
		}
		peer.freeTimers = nil
		clear(peer.freeBatches)
		peer.freeBatches = nil
		var dispatch *deliveryPushCoalesceBatch
		if b := peer.collecting; b != nil && !b.sealed {
			select {
			case b.sealEarlyCh <- struct{}{}:
			default:
			}
			dispatch, _ = c.sealDeliveryBatchLocked(peer, b, now, nil)
		}
		peer.mu.Unlock()
		if dispatch != nil {
			c.dispatchDeliveryPushBatch(dispatch)
		}
	}

	c.batchWG.Wait()
	c.workerWG.Wait()
}

func (c *DeliveryPushBatchClient) peerCoalescer(ownerNodeID uint64) (*deliveryPeerCoalescer, bool) {
	c.peersMu.Lock()
	defer c.peersMu.Unlock()
	if c.closed {
		return nil, true
	}
	if c.peers == nil {
		c.peers = make(map[uint64]*deliveryPeerCoalescer, 4)
	}
	peer := c.peers[ownerNodeID]
	if peer == nil {
		peer = &deliveryPeerCoalescer{ownerNodeID: ownerNodeID}
		c.peers[ownerNodeID] = peer
	}
	return peer, false
}

func (c *DeliveryPushBatchClient) collectDeliveryBatch(
	peer *deliveryPeerCoalescer,
	b *deliveryPushCoalesceBatch,
	m *deliveryPushCoalesceMember,
	ctx context.Context,
) (runtimedelivery.OwnerPushCountResult, error) {
	if remaining := time.Until(b.collectDeadline); remaining > 0 {
		t := peer.acquireTimer(remaining)
		canceled := waitDeliveryCollectorOrCancel(ctx, m, t.C, b.sealEarlyCh)
		peer.releaseTimer(t)
		if canceled {
			return c.handleMemberCancel(peer, b, m, ctx.Err())
		}
	}

	peer.mu.Lock()
	if !b.sealed {
		dispatch, runInline := c.sealDeliveryBatchLocked(peer, b, time.Now(), m)
		peer.mu.Unlock()
		if runInline {
			return c.runInlineSingleMember(peer, b, m, ctx)
		}
		if dispatch != nil {
			c.dispatchDeliveryPushBatch(dispatch)
		}
		return c.waitDeliveryBatchMember(peer, b, m, ctx)
	}
	if b.inlineOwner == m {
		peer.mu.Unlock()
		return c.runInlineSingleMember(peer, b, m, ctx)
	}
	peer.mu.Unlock()
	return c.waitDeliveryBatchMember(peer, b, m, ctx)
}

func (c *DeliveryPushBatchClient) waitDeliveryBatchMember(
	peer *deliveryPeerCoalescer,
	b *deliveryPushCoalesceBatch,
	m *deliveryPushCoalesceMember,
	ctx context.Context,
) (runtimedelivery.OwnerPushCountResult, error) {
	for {
		canceled := waitDeliveryMemberOrCancel(ctx, m)
		if canceled {
			return c.handleMemberCancel(peer, b, m, ctx.Err())
		}
		peer.mu.Lock()
		if !b.sealed {
			if b.collector == m {
				peer.mu.Unlock()
				return c.collectDeliveryBatch(peer, b, m, ctx)
			}
			peer.mu.Unlock()
			continue
		}
		if b.inlineOwner == m {
			peer.mu.Unlock()
			return c.runInlineSingleMember(peer, b, m, ctx)
		}
		if b.finished {
			peer.mu.Unlock()
			res, err := b.resultForMember(m)
			b.releaseRef()
			return res, err
		}
		peer.mu.Unlock()
	}
}

func (c *DeliveryPushBatchClient) runInlineSingleMember(
	peer *deliveryPeerCoalescer,
	b *deliveryPushCoalesceBatch,
	m *deliveryPushCoalesceMember,
	ctx context.Context,
) (runtimedelivery.OwnerPushCountResult, error) {
	res, err := c.client.callSingleDeliveryPushPreEncoded(ctx, b.ownerNodeID, b.itemsBuf[m.itemStart:m.itemEnd])
	peer.mu.Lock()
	if peer.inflight > 0 {
		peer.inflight--
	}
	peer.mu.Unlock()
	b.releaseRef()
	return res, err
}

func (c *DeliveryPushBatchClient) handleMemberCancel(
	peer *deliveryPeerCoalescer,
	b *deliveryPushCoalesceBatch,
	m *deliveryPushCoalesceMember,
	ctxErr error,
) (runtimedelivery.OwnerPushCountResult, error) {
	if ctxErr == nil {
		ctxErr = context.Canceled
	}
	var (
		cancelBatchCtx *deliveryBatchContext
		releaseRef     bool
	)
	peer.mu.Lock()
	if !b.sealed {
		if !m.canceled {
			m.canceled = true
			b.liveCount--
			b.totalBytes -= m.itemLen
			b.totalRoutes -= m.routeCount
		}
		if b.liveCount <= 0 {
			if peer.collecting == b {
				peer.collecting = nil
			}
			b.sealed = true
			b.finished = true
			b.refs.Store(1)
			releaseRef = true
		} else if b.collector == m {
			// Promote the first remaining live follower to take over collection.
			for _, cand := range b.members {
				if !cand.canceled {
					b.collector = cand
					select {
					case cand.done <- struct{}{}:
					default:
					}
					break
				}
			}
		}
	} else if b.inlineOwner == m {
		m.canceled = true
		if peer.inflight > 0 {
			peer.inflight--
		}
		releaseRef = true
	} else {
		if !m.canceled {
			m.canceled = true
			b.liveCount--
		}
		if b.liveCount <= 0 && !b.finished {
			b.allCanceled = true
			cancelBatchCtx = b.batchCtx
		}
		releaseRef = true
	}
	peer.mu.Unlock()

	if cancelBatchCtx != nil {
		cancelBatchCtx.cancel(context.Canceled)
	}
	if releaseRef {
		b.releaseRef()
	}
	return runtimedelivery.OwnerPushCountResult{}, ctxErr
}

// sealDeliveryBatchLocked seals b under peer.mu. If a multi-item batch is ready
// to dispatch, it increments c.batchWG before returning dispatch so Close()
// always joins it. If the sole live survivor is inlineCaller, runInline is true.
func (c *DeliveryPushBatchClient) sealDeliveryBatchLocked(
	peer *deliveryPeerCoalescer,
	b *deliveryPushCoalesceBatch,
	now time.Time,
	inlineCaller *deliveryPushCoalesceMember,
) (dispatch *deliveryPushCoalesceBatch, runInline bool) {
	if b.sealed {
		return nil, false
	}
	b.sealed = true
	if peer.collecting == b {
		peer.collecting = nil
	}

	liveCount := 0
	var soleLive *deliveryPushCoalesceMember
	var (
		hasDeadline bool
		noDeadline  bool
		maxDeadline time.Time
	)
	for _, m := range b.members {
		if m.canceled {
			continue
		}
		m.batchIdx = liveCount
		liveCount++
		soleLive = m
		if dl, ok := m.ctx.Deadline(); ok {
			if !hasDeadline || dl.After(maxDeadline) {
				maxDeadline = dl
				hasDeadline = true
			}
		} else {
			noDeadline = true
		}
	}
	if liveCount == 0 {
		b.finished = true
		b.refs.Store(1)
		b.releaseRef()
		return nil, false
	}
	if liveCount == 1 {
		b.inlineOwner = soleLive
		b.refs.Store(1)
		peer.inflight++
		peer.lastBatchCoalesced = false
		if soleLive == inlineCaller {
			return nil, true
		}
		select {
		case soleLive.done <- struct{}{}:
		default:
		}
		return nil, false
	}

	batchHasDeadline := !noDeadline && hasDeadline
	if !batchHasDeadline {
		maxDeadline = time.Time{}
	}
	b.batchCtx = c.acquireDeliveryBatchCtx(batchHasDeadline, maxDeadline)
	b.liveCount = liveCount
	b.liveItemCount = liveCount
	b.refs.Store(int32(liveCount + 1))

	peer.inflight++
	peer.lastBatchCoalesced = true
	peer.burstExpireAt = now.Add(deliveryPushBurstIdleGraceMultiplier * c.window)
	c.batchWG.Add(1)
	return b, false
}

func (c *DeliveryPushBatchClient) dispatchDeliveryPushBatch(b *deliveryPushCoalesceBatch) {
	if !c.workerClosed.Load() {
		if chPtr := c.workerTaskChPtr.Load(); chPtr != nil {
			select {
			case *chPtr <- b:
				return
			default:
			}
		}
	}

	c.workerMu.Lock()
	if c.workerClosed.Load() {
		c.workerMu.Unlock()
		goruntimeregistry.SafeGo(c.goroutines, goruntimeregistry.TaskOnlineDeliveryOwnerPush, func() {
			c.executeDeliveryPushBatch(b)
		})
		return
	}
	chPtr := c.workerTaskChPtr.Load()
	if chPtr == nil {
		ch := make(chan *deliveryPushCoalesceBatch)
		chPtr = &ch
		c.workerStopCh = make(chan struct{})
		c.workerTaskChPtr.Store(chPtr)
	}
	if c.workerActive.Load() < maxDeliveryBatchPoolWorkers {
		c.workerActive.Add(1)
		c.workerWG.Add(1)
		c.workerSpawns.Add(1)
		taskCh := *chPtr
		stopCh := c.workerStopCh
		c.workerMu.Unlock()
		goruntimeregistry.SafeGo(c.goroutines, goruntimeregistry.TaskOnlineDeliveryOwnerPush, func() {
			c.runDeliveryBatchWorker(taskCh, stopCh, b)
		})
		return
	}
	c.workerMu.Unlock()
	goruntimeregistry.SafeGo(c.goroutines, goruntimeregistry.TaskOnlineDeliveryOwnerPush, func() {
		c.executeDeliveryPushBatch(b)
	})
}

func (c *DeliveryPushBatchClient) runDeliveryBatchWorker(
	taskCh chan *deliveryPushCoalesceBatch,
	stopCh chan struct{},
	first *deliveryPushCoalesceBatch,
) {
	defer func() {
		c.workerActive.Add(-1)
		c.workerWG.Done()
	}()
	c.executeDeliveryPushBatch(first)
	timer := time.NewTimer(deliveryBatchWorkerIdleTTL)
	defer timer.Stop()
	for {
		select {
		case b := <-taskCh:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			c.executeDeliveryPushBatch(b)
			timer.Reset(deliveryBatchWorkerIdleTTL)
		case <-stopCh:
			return
		case <-timer.C:
			return
		}
	}
}

func (c *DeliveryPushBatchClient) executeDeliveryPushBatch(b *deliveryPushCoalesceBatch) {
	defer func() {
		if recover() != nil {
			b.err = errDeliveryPushBatchPanic
		}
		b.peer.mu.Lock()
		b.finished = true
		retired := b.allCanceled
		bc := b.batchCtx
		b.batchCtx = nil
		if b.peer.inflight > 0 {
			b.peer.inflight--
		}
		for _, m := range b.members {
			if !m.canceled {
				select {
				case m.done <- struct{}{}:
				default:
				}
			}
		}
		b.peer.mu.Unlock()
		c.releaseDeliveryBatchCtx(bc, retired)
		b.releaseRef()
		c.batchWG.Done()
	}()

	// Compute exact WKVB1 wire size from live pre-encoded items.
	liveCount := b.liveItemCount
	totalSize := len(deliveryPushBatchRequestMagic) + uvarintLen(uint64(liveCount))
	for _, m := range b.members {
		if m.batchIdx < 0 {
			continue
		}
		totalSize += uvarintLen(uint64(m.itemLen)) + m.itemLen
	}

	var (
		outcomes []deliveryBatchCountOutcome
		callErr  error
		decErr   error
	)
	if ownedBufNode, ok := c.node.(ownedBufferRPCNode); ok {
		rb, dst := transport.AcquireRPCRequestBuffer(totalSize)
		dst = appendDeliveryPushBatchFrameFromMembers(dst, b.itemsBuf, b.members, liveCount)
		reqBuf := rb.Finalize(dst)
		respBuf, err := ownedBufNode.CallRPCOwnedBuffer(b.batchCtx, b.ownerNodeID, DeliveryPushBatchRPCServiceID, reqBuf)
		if err != nil {
			callErr = err
		} else {
			outcomes, decErr = decodeOnlineDeliveryPushBatchResponse(respBuf.Bytes(), liveCount, b.outcomes[:0])
			respBuf.Release()
		}
	} else if ownedNode, ok := c.node.(ownedResponseRPCNode); ok {
		body := appendDeliveryPushBatchFrameFromMembers(make([]byte, 0, totalSize), b.itemsBuf, b.members, liveCount)
		respBuf, err := ownedNode.CallRPCOwned(b.batchCtx, b.ownerNodeID, DeliveryPushBatchRPCServiceID, body)
		if err != nil {
			callErr = err
		} else {
			outcomes, decErr = decodeOnlineDeliveryPushBatchResponse(respBuf.Bytes(), liveCount, b.outcomes[:0])
			respBuf.Release()
		}
	} else {
		body := appendDeliveryPushBatchFrameFromMembers(make([]byte, 0, totalSize), b.itemsBuf, b.members, liveCount)
		respBody, err := c.node.CallRPC(b.batchCtx, b.ownerNodeID, DeliveryPushBatchRPCServiceID, body)
		if err != nil {
			callErr = err
		} else {
			outcomes, decErr = decodeOnlineDeliveryPushBatchResponse(respBody, liveCount, b.outcomes[:0])
		}
	}

	if callErr != nil {
		if errors.Is(callErr, clusternet.ErrServiceNotFound) {
			// Rolling-upgrade fallback: remember peer lacks RPCDeliveryPushBatch
			// and replay every live item transparently using its pre-encoded
			// WKVD1/WKVD2 bytes on DeliveryPushRPCServiceID.
			b.peer.batchUnsupportedUntil.Store(time.Now().Add(c.unsupportedRetryInterval).UnixNano())
			c.replayBatchItemsSingle(b)
			return
		}
		b.err = callErr
		return
	}
	if decErr != nil {
		b.err = decErr
		return
	}
	b.outcomes = outcomes
}

func (c *DeliveryPushBatchClient) replayBatchItemsSingle(b *deliveryPushCoalesceBatch) {
	n := b.liveItemCount
	if cap(b.outcomes) < n {
		b.outcomes = make([]deliveryBatchCountOutcome, n)
	} else {
		b.outcomes = b.outcomes[:n]
		clear(b.outcomes)
	}
	if cap(b.itemErrs) < n {
		b.itemErrs = make([]error, n)
	} else {
		b.itemErrs = b.itemErrs[:n]
		clear(b.itemErrs)
	}
	for _, m := range b.members {
		if m.batchIdx < 0 {
			continue
		}
		res, err := c.client.callSingleDeliveryPushPreEncoded(b.batchCtx, b.ownerNodeID, b.itemsBuf[m.itemStart:m.itemEnd])
		if err != nil {
			b.itemErrs[m.batchIdx] = err
			continue
		}
		b.outcomes[m.batchIdx] = deliveryBatchCountOutcome{
			status:    deliveryBatchStatusOK,
			accepted:  res.Accepted,
			dropped:   res.Dropped,
			retryable: res.Retryable,
		}
	}
}

func appendDeliveryPushBatchFrameFromMembers(
	dst []byte,
	itemsBuf []byte,
	members []*deliveryPushCoalesceMember,
	liveCount int,
) []byte {
	dst = append(dst, deliveryPushBatchRequestMagic[:]...)
	dst = appendUvarint(dst, uint64(liveCount))
	for _, m := range members {
		if m.batchIdx < 0 {
			continue
		}
		dst = appendUvarint(dst, uint64(m.itemLen))
		dst = append(dst, itemsBuf[m.itemStart:m.itemEnd]...)
	}
	return dst
}

type deliveryPeerCoalescer struct {
	ownerNodeID           uint64
	batchUnsupportedUntil atomic.Int64

	// batchPool is instance-scoped per peer so pooled channels remain inside the
	// owning DeliveryPushBatchClient and any testing/synctest bubble.
	batchPool sync.Pool

	mu                 sync.Mutex
	closed             bool
	inflight           int
	lastBatchCoalesced bool
	burstExpireAt      time.Time
	collecting         *deliveryPushCoalesceBatch
	freeTimers         []*time.Timer
	// freeBatches is a bounded GC-surviving L1 freelist of reset batches
	// protected by mu, avoiding repeated 65-channel batch rebuilds across GC cycles.
	freeBatches []*deliveryPushCoalesceBatch
}

// acquireBatch borrows a reset batch for ownerNodeID. Callers MUST hold p.mu.
func (p *deliveryPeerCoalescer) acquireBatch(ownerNodeID uint64) *deliveryPushCoalesceBatch {
	var b *deliveryPushCoalesceBatch
	if n := len(p.freeBatches); n > 0 {
		b = p.freeBatches[n-1]
		p.freeBatches[n-1] = nil
		p.freeBatches = p.freeBatches[:n-1]
	} else if raw := p.batchPool.Get(); raw != nil {
		b = raw.(*deliveryPushCoalesceBatch)
	} else {
		b = &deliveryPushCoalesceBatch{
			sealEarlyCh: make(chan struct{}, 1),
			itemsBuf:    make([]byte, 0, 2048),
			members:     make([]*deliveryPushCoalesceMember, 0, defaultDeliveryPushBatchMaxItems),
		}
		for i := range b.inlineMembers {
			m := &b.inlineMembers[i]
			m.done = make(chan struct{}, 1)
			m.cancelCh = make(chan struct{}, 1)
			m.cancelNotifyFn = func() {
				select {
				case m.cancelCh <- struct{}{}:
				default:
				}
			}
		}
	}
	b.peer = p
	b.ownerNodeID = ownerNodeID
	b.sealed = false
	b.finished = false
	b.allCanceled = false
	b.collectDeadline = time.Time{}
	b.collector = nil
	b.inlineOwner = nil
	b.itemsBuf = b.itemsBuf[:0]
	b.totalBytes = 0
	b.totalRoutes = 0
	b.liveCount = 0
	b.liveItemCount = 0
	b.members = b.members[:0]
	b.batchCtx = nil
	b.err = nil
	b.outcomes = b.outcomes[:0]
	b.itemErrs = b.itemErrs[:0]
	b.refs.Store(0)
	select {
	case <-b.sealEarlyCh:
	default:
	}
	return b
}

func (p *deliveryPeerCoalescer) acquireTimer(d time.Duration) *time.Timer {
	p.mu.Lock()
	if n := len(p.freeTimers); n > 0 {
		t := p.freeTimers[n-1]
		p.freeTimers[n-1] = nil
		p.freeTimers = p.freeTimers[:n-1]
		p.mu.Unlock()
		t.Reset(d)
		return t
	}
	p.mu.Unlock()
	return time.NewTimer(d)
}

func (p *deliveryPeerCoalescer) releaseTimer(t *time.Timer) {
	if t == nil {
		return
	}
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
	p.mu.Lock()
	if !p.closed && len(p.freeTimers) < maxDeliveryPeerFreeTimers {
		p.freeTimers = append(p.freeTimers, t)
	}
	p.mu.Unlock()
}

type deliveryPushCoalesceMember struct {
	ctx            context.Context
	itemStart      int
	itemEnd        int
	itemLen        int
	routeCount     int
	batchIdx       int
	canceled       bool
	done           chan struct{}
	cancelCh       chan struct{}
	cancelNotifyFn func()
}

type deliveryPushCoalesceBatch struct {
	peer        *deliveryPeerCoalescer
	ownerNodeID uint64

	sealed          bool
	finished        bool
	allCanceled     bool
	collectDeadline time.Time
	collector       *deliveryPushCoalesceMember
	inlineOwner     *deliveryPushCoalesceMember
	sealEarlyCh     chan struct{}

	itemsBuf      []byte
	totalBytes    int
	totalRoutes   int
	liveCount     int
	liveItemCount int
	inlineMembers [maxDeliveryPushBatchItems]deliveryPushCoalesceMember
	members       []*deliveryPushCoalesceMember

	batchCtx *deliveryBatchContext
	err      error
	outcomes []deliveryBatchCountOutcome
	itemErrs []error

	refs atomic.Int32
}

func (b *deliveryPushCoalesceBatch) appendMember(
	ctx context.Context,
	cmd onlinedelivery.OwnerPush,
	magic [5]byte,
	itemSize int,
) *deliveryPushCoalesceMember {
	idx := len(b.members)
	m := &b.inlineMembers[idx]
	start := len(b.itemsBuf)
	b.itemsBuf = appendOnlineDeliveryPushRequest(b.itemsBuf, cmd, magic)
	end := len(b.itemsBuf)
	m.ctx = ctx
	m.itemStart = start
	m.itemEnd = end
	m.itemLen = end - start
	m.routeCount = len(cmd.Routes)
	m.batchIdx = -1
	m.canceled = false
	select {
	case <-m.done:
	default:
	}
	select {
	case <-m.cancelCh:
	default:
	}
	b.members = append(b.members, m)
	b.liveCount++
	b.totalBytes += itemSize
	b.totalRoutes += len(cmd.Routes)
	return m
}

func (b *deliveryPushCoalesceBatch) resultForMember(m *deliveryPushCoalesceMember) (runtimedelivery.OwnerPushCountResult, error) {
	if b.err != nil {
		return runtimedelivery.OwnerPushCountResult{}, b.err
	}
	idx := m.batchIdx
	if idx < 0 || idx >= len(b.outcomes) {
		return runtimedelivery.OwnerPushCountResult{}, fmt.Errorf("internal/access/node: delivery push batch outcome missing for item %d", idx)
	}
	if idx < len(b.itemErrs) && b.itemErrs[idx] != nil {
		return runtimedelivery.OwnerPushCountResult{}, b.itemErrs[idx]
	}
	out := b.outcomes[idx]
	switch out.status {
	case deliveryBatchStatusOK:
		return runtimedelivery.OwnerPushCountResult{
			Accepted:  out.accepted,
			Retryable: out.retryable,
			Dropped:   out.dropped,
		}, nil
	case deliveryBatchStatusRejected:
		return runtimedelivery.OwnerPushCountResult{}, fmt.Errorf("internal/access/node: delivery rpc rejected")
	default:
		return runtimedelivery.OwnerPushCountResult{}, fmt.Errorf("internal/access/node: unknown delivery push batch status %d", out.status)
	}
}

func (b *deliveryPushCoalesceBatch) releaseRef() {
	if b.refs.Add(-1) != 0 {
		return
	}
	peer := b.peer
	for _, m := range b.members {
		m.ctx = nil
		select {
		case <-m.done:
		default:
		}
		select {
		case <-m.cancelCh:
		default:
		}
	}
	clear(b.members)
	b.members = b.members[:0]
	b.collector = nil
	b.inlineOwner = nil
	b.batchCtx = nil
	b.err = nil
	clear(b.outcomes)
	b.outcomes = b.outcomes[:0]
	clear(b.itemErrs)
	b.itemErrs = b.itemErrs[:0]
	if cap(b.itemsBuf) > maxPooledDeliveryBatchItemsBufBytes {
		b.itemsBuf = make([]byte, 0, 2048)
	} else {
		b.itemsBuf = b.itemsBuf[:0]
	}
	b.peer = nil
	if peer != nil {
		peer.mu.Lock()
		if !peer.closed && len(peer.freeBatches) < maxDeliveryPeerFreeBatches {
			peer.freeBatches = append(peer.freeBatches, b)
			peer.mu.Unlock()
			return
		}
		peer.mu.Unlock()
		peer.batchPool.Put(b)
	}
}

func waitDeliveryCollectorOrCancel(
	ctx context.Context,
	m *deliveryPushCoalesceMember,
	timerCh <-chan time.Time,
	sealEarlyCh <-chan struct{},
) (canceled bool) {
	if ctx == nil || ctx == context.Background() || ctx == context.TODO() {
		select {
		case <-timerCh:
			return false
		case <-sealEarlyCh:
			return false
		}
	}
	select {
	case <-sealEarlyCh:
		return false
	case <-timerCh:
		return false
	default:
	}
	if ctx.Err() != nil {
		return true
	}

	if tn, ok := ctx.(deliveryLocalTimerTokenNotifier); ok {
		parentDone, tok, installed, alreadyDone := tn.InstallLocalTimerNotifyToken(m.cancelNotifyFn)
		if alreadyDone {
			return true
		}
		if installed {
			defer tn.DetachLocalTimerNotifyToken(tok)
			select {
			case <-timerCh:
				return false
			case <-sealEarlyCh:
				return false
			case <-m.cancelCh:
				return true
			case <-parentDone:
				return true
			}
		}
	} else if ltn, ok := ctx.(deliveryLocalTimerNotifier); ok {
		parentDone, installed, alreadyDone := ltn.InstallLocalTimerNotify(m.cancelNotifyFn)
		if alreadyDone {
			return true
		}
		if installed {
			defer ltn.DetachLocalTimerNotify()
			select {
			case <-timerCh:
				return false
			case <-sealEarlyCh:
				return false
			case <-m.cancelCh:
				return true
			case <-parentDone:
				return true
			}
		}
	} else if cn, ok := ctx.(deliveryCancelNotifier); ok {
		installed, alreadyDone := cn.InstallCancelNotify(m.cancelNotifyFn)
		if alreadyDone {
			return true
		}
		if installed {
			defer cn.DetachCancelNotify()
			select {
			case <-timerCh:
				return false
			case <-sealEarlyCh:
				return false
			case <-m.cancelCh:
				return true
			}
		}
	}

	select {
	case <-timerCh:
		return false
	case <-sealEarlyCh:
		return false
	case <-ctx.Done():
		return true
	}
}

func waitDeliveryMemberOrCancel(ctx context.Context, m *deliveryPushCoalesceMember) (canceled bool) {
	select {
	case <-m.done:
		return false
	default:
	}
	if ctx == nil || ctx == context.Background() || ctx == context.TODO() {
		<-m.done
		return false
	}
	if ctx.Err() != nil {
		return true
	}

	if tn, ok := ctx.(deliveryLocalTimerTokenNotifier); ok {
		parentDone, tok, installed, alreadyDone := tn.InstallLocalTimerNotifyToken(m.cancelNotifyFn)
		if alreadyDone {
			return true
		}
		if installed {
			defer tn.DetachLocalTimerNotifyToken(tok)
			select {
			case <-m.done:
				return false
			case <-m.cancelCh:
				return true
			case <-parentDone:
				return true
			}
		}
	} else if ltn, ok := ctx.(deliveryLocalTimerNotifier); ok {
		parentDone, installed, alreadyDone := ltn.InstallLocalTimerNotify(m.cancelNotifyFn)
		if alreadyDone {
			return true
		}
		if installed {
			defer ltn.DetachLocalTimerNotify()
			select {
			case <-m.done:
				return false
			case <-m.cancelCh:
				return true
			case <-parentDone:
				return true
			}
		}
	} else if cn, ok := ctx.(deliveryCancelNotifier); ok {
		installed, alreadyDone := cn.InstallCancelNotify(m.cancelNotifyFn)
		if alreadyDone {
			return true
		}
		if installed {
			defer cn.DetachCancelNotify()
			select {
			case <-m.done:
				return false
			case <-m.cancelCh:
				return true
			}
		}
	}

	select {
	case <-m.done:
		return false
	case <-ctx.Done():
		return true
	}
}

type deliveryBatchCtxNotifySlot struct {
	tok uint64
	fn  func()
}

// deliveryBatchContext is a pooled, allocation-free context for one coalesced
// RPCDeliveryPushBatch execution. It avoids creating a Done() channel unless
// explicitly observed and supports InstallLocalTimerNotifyToken for transport.
type deliveryBatchContext struct {
	mu           sync.Mutex
	hasDeadline  bool
	deadline     time.Time
	err          error
	done         chan struct{}
	doneObserved bool
	timer        *time.Timer
	timerArmed   bool
	nextTok      uint64
	slots        [2]deliveryBatchCtxNotifySlot
}

func (c *deliveryBatchContext) Deadline() (time.Time, bool) {
	c.mu.Lock()
	has, dl := c.hasDeadline, c.deadline
	c.mu.Unlock()
	return dl, has
}

func (c *deliveryBatchContext) Done() <-chan struct{} {
	c.mu.Lock()
	c.doneObserved = true
	if c.done == nil {
		c.done = make(chan struct{})
		if c.err != nil {
			close(c.done)
		} else if c.hasDeadline {
			c.ensureTimerLocked()
		}
	}
	ch := c.done
	c.mu.Unlock()
	return ch
}

func (c *deliveryBatchContext) Err() error {
	c.mu.Lock()
	err := c.err
	if err == nil && c.hasDeadline && !time.Now().Before(c.deadline) {
		fns, n := c.finishLocked(context.DeadlineExceeded)
		c.mu.Unlock()
		for i := 0; i < n; i++ {
			fns[i]()
		}
		return context.DeadlineExceeded
	}
	c.mu.Unlock()
	return err
}

func (c *deliveryBatchContext) Value(any) any { return nil }

func (c *deliveryBatchContext) InstallLocalTimerNotifyToken(notify func()) (<-chan struct{}, uint64, bool, bool) {
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return nil, 0, false, true
	}
	if c.hasDeadline && !time.Now().Before(c.deadline) {
		fns, n := c.finishLocked(context.DeadlineExceeded)
		c.mu.Unlock()
		for i := 0; i < n; i++ {
			fns[i]()
		}
		return nil, 0, false, true
	}
	for i := range c.slots {
		if c.slots[i].tok == 0 {
			c.nextTok++
			tok := c.nextTok
			c.slots[i].tok = tok
			c.slots[i].fn = notify
			if c.hasDeadline {
				c.ensureTimerLocked()
			}
			if c.err != nil {
				c.slots[i].tok = 0
				c.slots[i].fn = nil
				c.mu.Unlock()
				return nil, 0, false, true
			}
			c.mu.Unlock()
			return nil, tok, true, false
		}
	}
	c.mu.Unlock()
	return nil, 0, false, false
}

func (c *deliveryBatchContext) DetachLocalTimerNotifyToken(tok uint64) {
	if tok == 0 {
		return
	}
	c.mu.Lock()
	for i := range c.slots {
		if c.slots[i].tok == tok {
			c.slots[i].tok = 0
			c.slots[i].fn = nil
			break
		}
	}
	c.mu.Unlock()
}

func (c *deliveryBatchContext) ensureTimerLocked() {
	if c.timerArmed || !c.hasDeadline || c.err != nil {
		return
	}
	rem := time.Until(c.deadline)
	if rem <= 0 {
		c.finishLocked(context.DeadlineExceeded)
		return
	}
	c.timerArmed = true
	if c.timer == nil {
		c.timer = time.AfterFunc(rem, c.onTimer)
	} else {
		c.timer.Reset(rem)
	}
}

func (c *deliveryBatchContext) onTimer() {
	c.mu.Lock()
	if c.err != nil || !c.timerArmed || !c.hasDeadline {
		c.mu.Unlock()
		return
	}
	if rem := time.Until(c.deadline); rem > 0 {
		c.timer.Reset(rem)
		c.mu.Unlock()
		return
	}
	c.timerArmed = false
	fns, n := c.finishLocked(context.DeadlineExceeded)
	c.mu.Unlock()
	for i := 0; i < n; i++ {
		fns[i]()
	}
}

func (c *deliveryBatchContext) finishLocked(err error) ([2]func(), int) {
	var fns [2]func()
	if c.err != nil {
		return fns, 0
	}
	c.err = err
	if c.timerArmed && c.timer != nil {
		c.timer.Stop()
		c.timerArmed = false
	}
	n := 0
	for i := range c.slots {
		if c.slots[i].fn != nil {
			fns[n] = c.slots[i].fn
			n++
			c.slots[i].fn = nil
			c.slots[i].tok = 0
		}
	}
	if c.done != nil {
		close(c.done)
	}
	return fns, n
}

func (c *deliveryBatchContext) cancel(err error) {
	c.mu.Lock()
	fns, n := c.finishLocked(err)
	c.mu.Unlock()
	for i := 0; i < n; i++ {
		fns[i]()
	}
}

func (c *DeliveryPushBatchClient) acquireDeliveryBatchCtx(hasDeadline bool, deadline time.Time) *deliveryBatchContext {
	var bc *deliveryBatchContext
	c.peersMu.Lock()
	if n := len(c.batchCtxFree); n > 0 {
		bc = c.batchCtxFree[n-1]
		c.batchCtxFree[n-1] = nil
		c.batchCtxFree = c.batchCtxFree[:n-1]
	}
	c.peersMu.Unlock()
	if bc == nil {
		bc = &deliveryBatchContext{}
	}
	bc.hasDeadline = hasDeadline
	bc.deadline = deadline
	bc.err = nil
	bc.doneObserved = false
	bc.timerArmed = false
	return bc
}

func (c *DeliveryPushBatchClient) releaseDeliveryBatchCtx(bc *deliveryBatchContext, retired bool) {
	if bc == nil {
		return
	}
	bc.mu.Lock()
	timerStoppedCleanly := true
	if bc.timerArmed && bc.timer != nil {
		timerStoppedCleanly = bc.timer.Stop()
		bc.timerArmed = false
	}
	recyclable := !retired &&
		timerStoppedCleanly &&
		!bc.doneObserved &&
		bc.err == nil &&
		bc.slots[0].tok == 0 &&
		bc.slots[1].tok == 0
	if recyclable {
		bc.hasDeadline = false
		bc.deadline = time.Time{}
	}
	bc.mu.Unlock()
	if !recyclable {
		return
	}
	c.peersMu.Lock()
	if !c.closed && len(c.batchCtxFree) < maxDeliveryBatchCtxFree {
		c.batchCtxFree = append(c.batchCtxFree, bc)
	}
	c.peersMu.Unlock()
}
