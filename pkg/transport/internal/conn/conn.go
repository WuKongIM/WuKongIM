// Package conn owns one transport peer connection's read, write, and RPC response loops.
package conn

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/observability/rpctrace"
	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/buffer"
	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/core"
	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/rpc"
	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/sched"
	"github.com/WuKongIM/WuKongIM/pkg/transport/wire"
)

const (
	// adaptiveWriteBurstIdleWindow retains adaptive burst micro-coalescing after
	// a multi-frame batch while sustained traffic continues, then exits back to
	// the 0us immediate path once traffic goes quiet.
	adaptiveWriteBurstIdleWindow = 5 * time.Millisecond
	// adaptiveWriteBurstFlushFrames triggers an immediate flush once this many
	// frames (including the initial dequeued frame) are ready during a burst wait.
	adaptiveWriteBurstFlushFrames = 8
	// adaptiveWriteBurstMaxQuietStreak exits adaptive burst mode after this many
	// consecutive single-frame waits fail to coalesce a sibling frame.
	adaptiveWriteBurstMaxQuietStreak = 2
)

var (
	// writeFramesInto is an optional test hook overriding wire.WriteFramesWithScratch.
	writeFramesInto func(io.Writer, *net.Buffers, []wire.Frame, int) error
	// waitForWriteBatch is an optional test hook overriding Conn.waitForWriteBatchPooled.
	waitForWriteBatch func(context.Context, <-chan struct{}, time.Duration)
)

// Config configures a single connection actor.
type Config struct {
	// Limits bounds frame size, write queue depth, and write batch size.
	Limits core.Limits
	// Observer receives connection pressure events; nil disables observation callbacks.
	Observer core.Observer
	// NodeID identifies the node associated with this connection's pressure events.
	NodeID core.NodeID
	// SourceID identifies this connection for aggregate metrics; zero assigns a process-local ID.
	SourceID uint64
	// ReceiveTracing enables bounded timing only for negotiated sampled frames.
	// False avoids additional receive clocks, identity locks and timing objects.
	ReceiveTracing bool
}

// Outbound is one caller-owned frame queued for connection writes.
type Outbound struct {
	// Trace carries a selected request's bounded observation through the write owner.
	Trace *rpctrace.Trace
	// FinishTrace transfers terminal server sample ownership to this response write.
	FinishTrace bool
	// TraceResult preserves the handler outcome when the response write succeeds.
	TraceResult         rpctrace.Result
	traceQueue          rpctrace.Span
	traceWrite          rpctrace.Span
	traceObserver       core.Observer
	traceNodeID         core.NodeID
	responseObservation *responseObservation
	// Kind identifies the outbound frame behavior; zero defaults to FrameKindData.
	Kind core.FrameKind
	// Priority selects the scheduler lane.
	Priority core.Priority
	// ServiceID identifies the target service.
	ServiceID uint16
	// RequestID correlates RPC requests and responses.
	RequestID uint64
	// Payload is transferred to the connection on successful Send.
	Payload core.OwnedBuffer
	// writeCtx cancels queued RPC writes before they leave the connection.
	writeCtx context.Context
}

// Inbound is one received frame transferred to Dispatch ownership.
type Inbound struct {
	// Trace is attached by the server only after negotiated identity validation.
	Trace *rpctrace.Trace
	// ReceiveTiming is a verified frame's fixed pre-dispatch observation, if any.
	ReceiveTiming *rpc.ReceiveTiming
	// BudgetMillis is the remaining receiver budget of a negotiated request.
	BudgetMillis uint32
	// Kind identifies the inbound frame behavior.
	Kind core.FrameKind
	// Priority is the sender's priority lane.
	Priority core.Priority
	// ServiceID identifies the target service.
	ServiceID uint16
	// RequestID correlates RPC requests and responses.
	RequestID uint64
	// Payload is owned by Dispatch and must be released by it.
	Payload core.OwnedBuffer
	// Conn is the actor that received the frame.
	Conn *Conn
}

// Dispatch receives non-RPC-response inbound frames.
//
// Dispatch must return promptly. It owns and must release inbound payloads.
// Blocking dispatch applies read-loop backpressure and can delay Close because
// the connection invokes Dispatch synchronously from the read loop.
type Dispatch interface {
	Dispatch(context.Context, Inbound)
}

// DispatchFunc adapts a function into Dispatch.
type DispatchFunc func(context.Context, Inbound)

// Dispatch calls f(ctx, inbound).
func (f DispatchFunc) Dispatch(ctx context.Context, inbound Inbound) {
	f(ctx, inbound)
}

// Conn is a connection actor with one reader, one writer, and an RPC pending table.
type Conn struct {
	raw         net.Conn
	cfg         Config
	dispatch    Dispatch
	scheduler   *sched.TypedScheduler[Outbound]
	pending     *rpc.PendingTable
	completions *rpc.CompletionPool
	// capability serializes one version-1 negotiation per connection generation.
	capability      atomic.Uint32
	capabilityMu    sync.Mutex
	capabilityReady chan struct{}
	// inboundMu owns cancellation handles and the Conn-local budget timer and
	// context free lists until each admitted request finishes.
	inboundMu          sync.Mutex
	inboundRequests    map[uint64]inboundRequestEntry
	budgetTimersClosed bool
	budgetTimerPool    []*connBudgetTimer
	budgetCtxPool      []*budgetedInboundContext
	queueCtxPool       []*inboundQueueContext
	// pendingObservationMu orders absolute pending-RPC snapshots after concurrent
	// pending-table mutations so downstream revision-aware gauges cannot regress.
	pendingObservationMu sync.Mutex

	// traceMu owns the independent once-per-connection trace capability and token.
	traceMu       sync.Mutex
	traceState    uint8
	traceToken    [16]byte
	traceErr      error
	traceReady    chan struct{}
	nextRequestID atomic.Uint64
	readHeader    [wire.HeaderSize]byte
	writeHeaders  [][wire.HeaderSize]byte
	writeFlatBuf  []byte
	// Write-loop exclusive state for zero-alloc adaptive burst micro-coalescing.
	writeBatchTimer       *time.Timer
	writeBurstWarm        bool
	writeBurstQuietStreak uint8
	writeBurstExpireAt    time.Time

	ctx    context.Context
	cancel context.CancelFunc

	startOnce sync.Once
	started   atomic.Bool
	closeOnce sync.Once

	readDone  chan struct{}
	writeDone chan struct{}
}

var nextSourceID atomic.Uint64

// New creates a connection actor over raw.
func New(raw net.Conn, cfg Config, dispatch Dispatch) *Conn {
	ctx, cancel := context.WithCancel(context.Background())
	if cfg.SourceID == 0 {
		cfg.SourceID = nextSourceID.Add(1)
	}
	c := &Conn{
		raw:      raw,
		cfg:      cfg,
		dispatch: dispatch,
		scheduler: sched.NewTyped[Outbound](sched.Config{
			MaxItems:       cfg.Limits.MaxQueuedItemsPerConn,
			MaxBytes:       cfg.Limits.MaxQueuedBytesPerConn,
			MaxBatchFrames: cfg.Limits.MaxBatchFrames,
			MaxBatchBytes:  cfg.Limits.MaxBatchBytes,
			Observer:       cfg.Observer,
			SourceID:       cfg.SourceID,
		}),
		pending:     rpc.NewPendingTable(16),
		completions: rpc.NewCompletionPool(128),
		ctx:         ctx,
		cancel:      cancel,
		readDone:    make(chan struct{}),
		writeDone:   make(chan struct{}),
	}
	if cfg.Limits.WriteBatchMaxWait == 0 && cfg.Limits.AdaptiveWriteBurstMaxWait > 0 {
		c.scheduler.SetBurstNotifyThreshold(adaptiveWriteBurstFlushFrames - 1)
	}
	return c
}

// Start launches the single read and write loops. Repeated calls are ignored.
func (c *Conn) Start() {
	c.startOnce.Do(func() {
		c.started.Store(true)
		goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskTransportConnRead, c.readLoop)
		goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskTransportConnWrite, c.writeLoop)
	})
}

// Done returns a channel closed when the connection actor begins shutdown.
func (c *Conn) Done() <-chan struct{} {
	return c.ctx.Done()
}

// Send queues an outbound frame and transfers payload ownership on success.
func (c *Conn) Send(ctx context.Context, outbound Outbound) error {
	if outbound.Kind == 0 {
		outbound.Kind = core.FrameKindData
	}
	if outbound.Trace != nil {
		stage := rpctrace.StageClientQueue
		if outbound.Kind == core.FrameKindRPCResponse {
			stage = rpctrace.StageResponseQueue
		}
		outbound.traceQueue = outbound.Trace.Begin(stage)
		outbound.traceObserver = c.cfg.Observer
		outbound.traceNodeID = c.cfg.NodeID
	}
	if outbound.Payload.Len() > c.cfg.Limits.MaxFrameBodyBytes {
		outbound.Payload.Release()
		outbound.finishTraceWrite(core.ErrMsgTooLarge)
		return core.ErrMsgTooLarge
	}

	// Admission charges backing storage while batch limits continue to count wire body bytes.
	err := c.scheduler.Enqueue(ctx, sched.TypedItem[Outbound]{
		Priority:      outbound.Priority,
		Bytes:         outbound.Payload.Len(),
		RetainedBytes: outbound.Payload.RetainedBytes(),
		Value:         outbound,
	})
	if err != nil {
		outbound.Payload.Release()
		outbound.finishTraceWrite(err)
		return err
	}
	return nil
}

// Call sends an RPC request and waits for its response or terminal cancellation.
func (c *Conn) Call(ctx context.Context, outbound Outbound) ([]byte, error) {
	resp, err := c.callInternal(ctx, outbound, false)
	return resp.Payload, err
}

// CallOwnedResponse sends an RPC request and transfers pooled response
// ownership to the caller, who must call Release on the returned OwnedBuffer.
func (c *Conn) CallOwnedResponse(ctx context.Context, outbound Outbound) (core.OwnedBuffer, error) {
	resp, err := c.callInternal(ctx, outbound, true)
	if err != nil {
		resp.OwnedPayload.Release()
		return core.OwnedBuffer{}, err
	}
	return resp.OwnedPayload, nil
}

// localTimerTokenNotifyContext is an optional multi-waiter zero-allocation
// wakeup hook that allows concurrent RPCs sharing one deadline context (such as
// parallel presence or delivery pushes under a plan deadline) to share its
// pooled local timer without materializing Done() or context.AfterFunc.
type localTimerTokenNotifyContext interface {
	InstallLocalTimerNotifyToken(notify func()) (parentDone <-chan struct{}, token uint64, installed bool, alreadyDone bool)
	DetachLocalTimerNotifyToken(token uint64)
}

// localTimerCancelNotifyContext is an optional zero-allocation wakeup hook that
// arms only a local pooled timer and returns parentDone directly so callInternal
// avoids both ctx.Done() and context.AfterFunc allocations.
type localTimerCancelNotifyContext interface {
	InstallLocalTimerNotify(notify func()) (parentDone <-chan struct{}, installed bool, alreadyDone bool)
	DetachLocalTimerNotify()
}

// cancelNotifyContext is an optional zero-allocation wakeup hook implemented by
// custom request/timeout contexts so callInternal can wake via a pooled
// Completion channel instead of materializing a per-call ctx.Done() channel.
type cancelNotifyContext interface {
	InstallCancelNotify(notify func()) (installed bool, alreadyDone bool)
	DetachCancelNotify()
}

func (c *Conn) callInternal(ctx context.Context, outbound Outbound, wantOwned bool) (_ rpc.Response, err error) {
	var requestID uint64
	for {
		previous := c.nextRequestID.Load()
		if previous >= rpcTraceSampleBit-1 {
			outbound.Payload.Release()
			return rpc.Response{}, core.ErrInvalidFrame
		}
		requestID = previous + 1
		if c.nextRequestID.CompareAndSwap(previous, requestID) {
			break
		}
	}
	if outbound.ServiceID != wire.CapabilityServiceID && outbound.ServiceID != wire.TraceCapabilityServiceID {
		if trace := rpctrace.From(ctx); trace != nil {
			if token, ok := c.TraceIdentity(requestID | rpcTraceSampleBit); ok && trace.Bind(token, requestID|rpcTraceSampleBit) {
				requestID |= rpcTraceSampleBit
				outbound.Trace = trace
				outbound.responseObservation = &responseObservation{trace: trace}
				defer func() { outbound.responseObservation.finish(core.RPCTraceResult(err)) }()
			}
		}
	}
	outbound.Kind = core.FrameKindRPCRequest
	if c.capability.Load() == 2 && outbound.ServiceID != wire.CapabilityServiceID && outbound.ServiceID != wire.TraceCapabilityServiceID {
		outbound.Kind = core.FrameKindRPCBudgetRequest
	}
	outbound.RequestID = requestID
	outbound.writeCtx = ctx

	completion := c.completions.Acquire(ctx, wantOwned)
	defer completion.Release()
	c.pending.Store(requestID, completion)
	c.observePendingRPC("ok")
	if sendErr := c.Send(ctx, outbound); sendErr != nil {
		if errors.Is(sendErr, context.Canceled) {
			sendErr = core.ErrCanceled
		}
		completion.SendResult(sendErr)
		c.pending.DeleteOwner(requestID, completion)
		c.observePendingRPC("ok")
		return rpc.Response{}, sendErr
	}
	completion.SendResult(nil)
	var (
		localTokenNotifyCtx  localTimerTokenNotifyContext
		localToken           uint64
		localNotifyCtx       localTimerCancelNotifyContext
		localNotifyInstalled bool
		localParentDone      <-chan struct{}
		notifyCtx            cancelNotifyContext
		notifyInstalled      bool
		notifyProbed         bool
	)
	defer func() {
		if localTokenNotifyCtx != nil {
			localTokenNotifyCtx.DetachLocalTimerNotifyToken(localToken)
		} else if localNotifyInstalled {
			localNotifyCtx.DetachLocalTimerNotify()
		} else if notifyInstalled {
			notifyCtx.DetachCancelNotify()
		}
	}()
	for {
		var connectionErr error
		if c.ctx.Err() != nil {
			connectionErr = core.ErrStopped
		}
		if result, ready := completion.Resolve(connectionErr); ready {
			if result.LocalContext && outbound.Kind == core.FrameKindRPCBudgetRequest {
				// Best effort: the propagated budget still bounds queued receiver work
				// if a full or failed connection cannot deliver cancellation.
				_ = c.Send(c.ctx, Outbound{Kind: core.FrameKindRPCCancel, Priority: core.PriorityControl, ServiceID: outbound.ServiceID, RequestID: requestID})
			}
			if c.pending.DeleteOwner(requestID, completion) {
				c.observePendingRPC("ok")
			}
			recordResponseReceive(&outbound, &result.Response)
			return result.Response, result.Response.Err
		}
		if !notifyProbed {
			notifyProbed = true
			if wakeFn := completion.PoolWakeFunc(); wakeFn != nil {
				if lttn, ok := ctx.(localTimerTokenNotifyContext); ok {
					parentDone, token, installed, alreadyDone := lttn.InstallLocalTimerNotifyToken(wakeFn)
					if alreadyDone {
						continue
					}
					if installed {
						localTokenNotifyCtx = lttn
						localToken = token
						localNotifyInstalled = true
						localParentDone = parentDone
					}
				}
				if !localNotifyInstalled {
					if ltn, ok := ctx.(localTimerCancelNotifyContext); ok {
						parentDone, installed, alreadyDone := ltn.InstallLocalTimerNotify(wakeFn)
						if alreadyDone {
							continue
						}
						if installed {
							localNotifyCtx = ltn
							localNotifyInstalled = true
							localParentDone = parentDone
						}
					}
				}
				if !localNotifyInstalled {
					if cn, ok := ctx.(cancelNotifyContext); ok {
						notifyCtx = cn
						installed, alreadyDone := cn.InstallCancelNotify(wakeFn)
						if alreadyDone {
							continue
						}
						notifyInstalled = installed
					}
				}
			}
		}
		// Wakeups carry no terminal precedence: the owner decides every path.
		if localNotifyInstalled {
			select {
			case <-completion.Done():
			case <-localParentDone:
			case <-c.ctx.Done():
			}
		} else if notifyInstalled {
			select {
			case <-completion.Done():
			case <-c.ctx.Done():
			}
		} else {
			select {
			case <-completion.Done():
			case <-ctx.Done():
			case <-c.ctx.Done():
			}
		}
	}
}

// Close terminates the connection actor and releases all connection-owned resources.
func (c *Conn) Close(err error) {
	c.shutdown(err)
	if c.started.Load() {
		<-c.readDone
		<-c.writeDone
	}
}

// WaitContext joins actual reader/writer completion without restarting shutdown.
// Done only signals shutdown admission; a retiring writer can still own buffers.
func (c *Conn) WaitContext(ctx context.Context) error {
	if !c.started.Load() {
		return nil
	}
	for _, done := range []<-chan struct{}{c.readDone, c.writeDone} {
		select {
		case <-done:
			continue
		default:
		}
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// connReadBufferBytes sizes the per-connection read buffer so ReadFrameInto
// consumes frame headers, small bodies, and pipelined bursts from a single
// underlying socket Read without double-copying frames larger than 64 KiB.
const connReadBufferBytes = 64 * 1024

func (c *Conn) readLoop() {
	defer close(c.readDone)
	reader := bufio.NewReaderSize(c.raw, connReadBufferBytes)
	for {
		frame, err := wire.ReadFrameInto(reader, &c.readHeader, c.cfg.Limits.MaxFrameBodyBytes)
		if err != nil {
			c.shutdown(err)
			return
		}
		timing := c.startReceiveTiming(frame.Header)
		c.observeBytes("received_bytes", frame.Header.Kind, frame.Header.Priority, frame.Body.Len())
		if timing != nil {
			timing.ObserverDone = time.Now()
		}
		if frame.Header.Kind == core.FrameKindRPCResponse {
			c.handleRPCResponseWithTiming(frame, timing)
			continue
		}
		if c.dispatch == nil {
			frame.Body.Release()
			continue
		}
		c.dispatch.Dispatch(c.ctx, Inbound{
			ReceiveTiming: timing,
			BudgetMillis:  frame.Header.BudgetMillis,
			Kind:          frame.Header.Kind,
			Priority:      frame.Header.Priority,
			ServiceID:     frame.Header.ServiceID,
			RequestID:     frame.Header.RequestID,
			Payload:       frame.Body,
			Conn:          c,
		})
	}
}

func (c *Conn) writeLoop() {
	defer func() {
		if c.writeBatchTimer != nil {
			c.writeBatchTimer.Stop()
			c.writeBatchTimer = nil
		}
		close(c.writeDone)
	}()
	var (
		batch     []sched.TypedItem[Outbound]
		available []sched.TypedItem[Outbound]
		outbounds []Outbound
		frames    []wire.Frame
		buffers   net.Buffers
	)
	for {
		var (
			hasMore bool
			err     error
		)
		batch, hasMore, err = c.scheduler.WaitBatchIntoStatus(batch)
		if err != nil {
			return
		}
		waitDelay, adaptive := c.writeBatchWaitDelay(batch)
		waitedAdaptive := false
		if hasMore || waitDelay > 0 {
			batch, available, waitedAdaptive = c.collectAvailableWriteItemsWithDelay(batch, available, waitDelay, adaptive)
		}
		c.recordWriteBatchOutcome(len(batch), waitedAdaptive)
		var werr error
		outbounds, frames, werr = c.writeOutboundBatch(batch, outbounds, frames, &buffers)
		clear(batch)
		if len(available) > 0 {
			clear(available)
			available = available[:0]
		}
		if werr != nil {
			c.shutdown(werr)
			return
		}
	}
}

func (c *Conn) collectAvailableWriteItems(batch, scratch []sched.TypedItem[Outbound]) ([]sched.TypedItem[Outbound], []sched.TypedItem[Outbound]) {
	waitDelay, adaptive := c.writeBatchWaitDelay(batch)
	outBatch, outScratch, _ := c.collectAvailableWriteItemsWithDelay(batch, scratch, waitDelay, adaptive)
	return outBatch, outScratch
}

func (c *Conn) collectAvailableWriteItemsWithDelay(batch, scratch []sched.TypedItem[Outbound], waitDelay time.Duration, adaptive bool) ([]sched.TypedItem[Outbound], []sched.TypedItem[Outbound], bool) {
	if len(batch) >= c.cfg.Limits.MaxBatchFrames {
		return batch, scratch[:0], false
	}
	scratch = c.scheduler.NextBatchInto(scratch)
	if len(scratch) > 0 {
		return append(batch, scratch...), scratch, false
	}
	if waitDelay <= 0 {
		return batch, scratch, false
	}
	if waitForWriteBatch != nil {
		waitForWriteBatch(c.ctx, c.scheduler.UrgentReady(), waitDelay)
	} else {
		c.waitForWriteBatchPooled(waitDelay, adaptive)
	}
	scratch = c.scheduler.NextBatchInto(scratch)
	return append(batch, scratch...), scratch, adaptive
}

// waitForWriteBatchPooled waits up to delay using a Conn-owned reusable
// time.Timer (0 allocs/op after initial arm) while waking immediately on
// shutdown, urgent Raft/control work, or (in adaptive burst mode) reaching the
// early burst flush threshold.
func (c *Conn) waitForWriteBatchPooled(delay time.Duration, allowBurstWake bool) {
	if c.writeBatchTimer == nil {
		c.writeBatchTimer = time.NewTimer(delay)
	} else {
		c.writeBatchTimer.Reset(delay)
	}
	var burstCh <-chan struct{}
	if allowBurstWake {
		burstCh = c.scheduler.BurstReady()
	}
	select {
	case <-c.ctx.Done():
	case <-c.scheduler.UrgentReady():
	case <-burstCh:
	case <-c.writeBatchTimer.C:
	}
	c.writeBatchTimer.Stop()
}

// waitForBatch never delays urgent traffic or connection shutdown for coalescing.
func waitForBatch(ctx context.Context, urgent <-chan struct{}, delay time.Duration) {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-urgent:
	case <-timer.C:
	}
}

func (c *Conn) writeBatchWaitDelay(batch []sched.TypedItem[Outbound]) (time.Duration, bool) {
	if c == nil || len(batch) != 1 {
		return 0, false
	}
	switch batch[0].Priority {
	case core.PriorityRPC, core.PriorityBulk:
	default:
		return 0, false
	}
	if c.cfg.Limits.WriteBatchMaxWait > 0 {
		return c.cfg.Limits.WriteBatchMaxWait, false
	}
	if c.cfg.Limits.AdaptiveWriteBurstMaxWait > 0 && c.writeBurstWarm {
		if !time.Now().Before(c.writeBurstExpireAt) {
			c.writeBurstWarm = false
			c.writeBurstQuietStreak = 0
			c.writeBurstExpireAt = time.Time{}
			return 0, false
		}
		return c.cfg.Limits.AdaptiveWriteBurstMaxWait, true
	}
	return 0, false
}

func (c *Conn) recordWriteBatchOutcome(batchFrames int, waitedAdaptive bool) {
	if c == nil || c.cfg.Limits.WriteBatchMaxWait > 0 || c.cfg.Limits.AdaptiveWriteBurstMaxWait <= 0 {
		return
	}
	if batchFrames >= 2 {
		c.writeBurstWarm = true
		c.writeBurstQuietStreak = 0
		c.writeBurstExpireAt = time.Now().Add(adaptiveWriteBurstIdleWindow)
		return
	}
	if waitedAdaptive {
		c.writeBurstQuietStreak++
		if c.writeBurstQuietStreak >= adaptiveWriteBurstMaxQuietStreak {
			c.writeBurstWarm = false
			c.writeBurstQuietStreak = 0
			c.writeBurstExpireAt = time.Time{}
		} else {
			c.writeBurstExpireAt = time.Now().Add(adaptiveWriteBurstIdleWindow)
		}
	}
}

func (c *Conn) shouldWaitForWriteBatch(batch []sched.TypedItem[Outbound]) bool {
	delay, _ := c.writeBatchWaitDelay(batch)
	return delay > 0
}

func (c *Conn) writeOutbound(outbound Outbound) error {
	if timeout := c.cfg.Limits.WriteTimeout; timeout > 0 {
		if err := c.raw.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
			return err
		}
	}
	if err := wire.WriteFrame(c.raw, outbound.toFrame(), c.cfg.Limits.MaxFrameBodyBytes); err != nil {
		return err
	}
	c.observeBytes("sent_bytes", outbound.Kind, outbound.Priority, outbound.Payload.Len())
	return nil
}

func (c *Conn) writeOutboundBatch(items []sched.TypedItem[Outbound], outbounds []Outbound, frames []wire.Frame, buffers *net.Buffers) ([]Outbound, []wire.Frame, error) {
	outbounds = outbounds[:0]
	frames = frames[:0]
	batchBytes := 0

	flush := func() error {
		if len(outbounds) == 0 {
			return nil
		}
		if timeout := c.cfg.Limits.WriteTimeout; timeout > 0 {
			if err := c.raw.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
				finishOutbounds(outbounds, err)
				return err
			}
		}
		for i := range outbounds {
			outbounds[i].traceQueue.End(rpctrace.ResultOK)
			stage := rpctrace.StageRequestWrite
			if outbounds[i].Kind == core.FrameKindRPCResponse {
				stage = rpctrace.StageResponseWrite
			}
			outbounds[i].traceWrite = outbounds[i].Trace.Begin(stage)
		}
		var err error
		if writeFramesInto != nil {
			err = writeFramesInto(c.raw, buffers, frames, c.cfg.Limits.MaxFrameBodyBytes)
		} else {
			err = wire.WriteFramesWithScratchAndBuffer(c.raw, buffers, &c.writeHeaders, &c.writeFlatBuf, frames, c.cfg.Limits.MaxFrameBodyBytes)
		}
		if err != nil {
			finishOutbounds(outbounds, err)
			return err
		}
		var sentBytesByKind [core.FrameKindRPCCancel + 1][core.PriorityBulk + 1]int
		for _, outbound := range outbounds {
			outbound.finishTraceWrite(nil)
			sentBytesByKind[outbound.Kind][outbound.Priority] += outbound.Payload.Len()
			outbound.Payload.Release()
		}
		c.observeWriteBatch(len(outbounds), batchBytes)
		for kind := core.FrameKindData; kind <= core.FrameKindRPCCancel; kind++ {
			for priority := core.Priority(0); priority <= core.PriorityBulk; priority++ {
				c.observeBytes("sent_bytes", kind, priority, sentBytesByKind[kind][priority])
			}
		}
		outbounds = outbounds[:0]
		frames = frames[:0]
		batchBytes = 0
		return nil
	}

	for i, item := range items {
		outbound := item.Value
		if outbound.writeCtx != nil && outbound.writeCtx.Err() != nil {
			outbound.Payload.Release()
			outbound.finishTraceWrite(outbound.writeCtx.Err())
			c.pending.Delete(outbound.RequestID)
			c.observePendingRPC("ok")
			continue
		}
		if c.outboundBatchWouldExceed(len(outbounds), batchBytes, outbound) {
			if err := flush(); err != nil {
				finishSchedItems(items[i:], err)
				return outbounds, frames, err
			}
		}
		outbounds = append(outbounds, outbound)
		frames = append(frames, outbound.toFrame())
		batchBytes += outbound.Payload.Len()
	}

	return outbounds, frames, flush()
}

func (c *Conn) outboundBatchWouldExceed(frames int, bytes int, next Outbound) bool {
	if frames == 0 {
		return false
	}
	limits := c.cfg.Limits
	if frames+1 > limits.MaxBatchFrames {
		return true
	}
	return bytes+next.Payload.Len() > limits.MaxBatchBytes
}

func (c *Conn) shutdown(err error) {
	if err == nil {
		err = core.ErrStopped
	}
	c.closeOnce.Do(func() {
		c.cancel()
		c.cancelInboundRequests()
		_ = c.raw.Close()
		drained := c.scheduler.Stop(err)
		finishSchedItems(drained, err)
		c.pending.FailAll(err)
		c.completions.Close()
		c.observePendingRPC("stopped")
	})
}

func (c *Conn) handleRPCResponse(frame wire.Frame) {
	c.handleRPCResponseWithTiming(frame, nil)
}

// handleRPCResponseWithTiming transfers an optional completed receive interval
// through the request completion owner. Late frames retain no receive evidence.
func (c *Conn) handleRPCResponseWithTiming(frame wire.Frame, timing *rpc.ReceiveTiming) {
	defer frame.Body.Release()

	completion := c.pending.Acquire(frame.Header.RequestID)
	if completion == nil {
		return
	}
	defer completion.Release()
	defer c.observePendingRPC("ok")
	body := frame.Body.Bytes()
	response := rpc.Response{}
	if len(body) > 0 {
		status := body[0]
		if status != wire.ResponseOK {
			code := core.RemoteErrorCodeGeneric
			switch status {
			case wire.ResponseServiceNotFound:
				code = core.RemoteErrorCodeServiceNotFound
			case wire.ResponseTimeout:
				code = core.RemoteErrorCodeTimeout
			case wire.ResponseCanceled:
				code = core.RemoteErrorCodeCanceled
			case wire.ResponseBusy:
				code = core.RemoteErrorCodeBusy
			case wire.ResponseStopped:
				code = core.RemoteErrorCodeStopped
			}
			response.Err = core.RemoteError{Code: code, Message: string(body[1:])}
		} else if completion.WantOwned() {
			if len(body) > 1 {
				response.OwnedPayload = frame.Body.TakeSlice(1, len(body))
			}
		} else {
			response.Payload = append([]byte(nil), body[1:]...)
		}
	}
	response.ReceiveTiming = timing
	// Copy/decode is complete before the owner commits against its deadline.
	if !completion.Publish(response) {
		response.OwnedPayload.Release()
	}
	c.pending.DeleteOwner(frame.Header.RequestID, completion)
}

func (c *Conn) observePendingRPC(result string) {
	if c.cfg.Observer == nil {
		return
	}
	c.pendingObservationMu.Lock()
	defer c.pendingObservationMu.Unlock()
	if result == "" {
		result = "ok"
	}
	c.cfg.Observer.ObserveTransport(core.Event{
		Name:     "pending_rpc",
		NodeID:   c.cfg.NodeID,
		SourceID: c.cfg.SourceID,
		Result:   result,
		Revision: core.NextStateRevision(),
		Inflight: c.pending.Len(),
	})
}

func (c *Conn) observeBytes(name string, kind core.FrameKind, priority core.Priority, bytes int) {
	if c.cfg.Observer == nil || bytes <= 0 {
		return
	}
	c.cfg.Observer.ObserveTransport(core.Event{
		Name:     name,
		NodeID:   c.cfg.NodeID,
		SourceID: c.cfg.SourceID,
		Kind:     kind,
		Priority: priority,
		Bytes:    bytes,
	})
}

func (c *Conn) observeWriteBatch(frames, bytes int) {
	if c.cfg.Observer == nil || frames <= 0 {
		return
	}
	c.cfg.Observer.ObserveTransport(core.Event{
		Name:          "write_batch",
		NodeID:        c.cfg.NodeID,
		SourceID:      c.cfg.SourceID,
		Result:        "ok",
		Items:         frames,
		Capacity:      c.cfg.Limits.MaxBatchFrames,
		Bytes:         bytes,
		BytesCapacity: int64(c.cfg.Limits.MaxBatchBytes),
	})
}

func (o Outbound) toFrame() wire.Frame {
	var budget uint32
	if o.Kind == core.FrameKindRPCBudgetRequest && o.writeCtx != nil {
		if deadline, ok := o.writeCtx.Deadline(); ok {
			remaining := time.Until(deadline)
			millis := max(int64(1), (int64(remaining)+int64(time.Millisecond)-1)/int64(time.Millisecond))
			budget = uint32(min(millis, int64(^uint32(0))))
		}
	}
	return wire.Frame{
		Header: wire.Header{
			BudgetMillis: budget,
			Kind:         o.Kind,
			Priority:     o.Priority,
			ServiceID:    o.ServiceID,
			RequestID:    o.RequestID,
		},
		Body: o.Payload,
	}
}

func releaseSchedItems(items []sched.TypedItem[Outbound]) { finishSchedItems(items, core.ErrStopped) }
func finishSchedItems(items []sched.TypedItem[Outbound], err error) {
	for _, item := range items {
		outbound := item.Value
		outbound.Payload.Release()
		outbound.finishTraceWrite(err)
	}
}

func releaseOutbounds(outbounds []Outbound) { finishOutbounds(outbounds, core.ErrStopped) }
func finishOutbounds(outbounds []Outbound, err error) {
	for _, outbound := range outbounds {
		outbound.Payload.Release()
		outbound.finishTraceWrite(err)
	}
}

// EncodeRPCResponse returns an owned RPC response body containing status then payload.
func EncodeRPCResponse(status uint8, payload []byte) core.OwnedBuffer {
	buf := buffer.DefaultSlabPool.Get(1 + len(payload))
	body := buf.Bytes()
	body[0] = status
	copy(body[1:], payload)
	return buf
}
