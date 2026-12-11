package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/codec"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/wkprotoenc"
)

var errStaleRecvSnapshot = errors.New("client: stale recv snapshot")

// Client is one WKProto TCP session.
type Client struct {
	cfg    Config
	proto  codec.Protocol
	crypto *cryptoState
	seq    atomic.Uint64

	// connectMu serializes CONNECT handshakes so session state is published atomically.
	connectMu  sync.Mutex
	sendMu     sync.Mutex
	closeOnce  sync.Once
	writerOnce sync.Once
	mu         sync.Mutex
	conn       net.Conn
	session    *wkprotoenc.SessionCrypto
	// connectFingerprint belongs to conn and is absent unless explicitly enabled.
	connectFingerprint [16]byte
	closed             bool
	writeCh            chan writeRequest
	closeCh            chan struct{}
	// inflight limits SENDs that have been admitted and are waiting for SENDACK.
	inflight chan struct{}
	// releaseInflightFn caches c.releaseInflight once per Client to avoid a
	// method-value closure allocation on every admitted SEND.
	releaseInflightFn func()
	// pending tracks SEND requests waiting for SENDACK frames from the reader loop.
	pending *pendingTracker
	// recvCh backpressures inbound RECV frames for future public receive APIs.
	recvCh chan *frame.RecvPacket
	// recvOwnership follows recvCh across a session and keeps dequeued frames
	// observable until the next owner explicitly releases its handoff lease.
	recvOwnership *inboundOwnership
	// recvNotify closes when the current receive session becomes unavailable.
	recvNotify chan struct{}
	// recvErr records why Recv waiters should stop waiting for the current session.
	recvErr    error
	readerDone chan struct{}
	writerDone chan struct{}
	// terminalFence is terminal for this Client generation. Once quiescing
	// begins, SEND/PING/reconnect admission never reopens.
	terminalFence      terminalFenceState
	terminalFenceEpoch uint64
	terminalFenceNonce frame.TerminalFenceNonce
	terminalFenceDone  chan struct{}
	terminalFenceErr   error
}

// InboundQueueSnapshot is a numeric view of the current bounded RECV queue.
// It never exposes queued packets or mutable queue storage.
type InboundQueueSnapshot struct {
	// Depth is the number of queued RECV packets.
	Depth int
	// Capacity is the fixed RECV queue capacity.
	Capacity int
	// Handoffs counts RECV packets owned by a blocked publisher or a consumer
	// after dequeue and before the next processing stage accepts ownership.
	Handoffs int
}

// FrameLease preserves receive ownership across a queue handoff. Release is
// idempotent and MUST be called after the next processing stage has accepted
// the frame.
type FrameLease interface {
	Release()
}

type inboundOwnership struct {
	recvCh  chan *frame.RecvPacket
	pending atomic.Int64
}

type inboundFrameLease struct {
	once      sync.Once
	ownership *inboundOwnership
}

func (l *inboundFrameLease) Release() {
	if l == nil || l.ownership == nil {
		return
	}
	l.once.Do(func() { l.ownership.pending.Add(-1) })
}

// New creates a WKProto client with normalized configuration defaults.
func New(cfg Config) (*Client, error) {
	cfg, err := normalizeConfig(cfg)
	if err != nil {
		return nil, err
	}
	crypto, err := newCryptoState()
	if err != nil {
		return nil, err
	}
	recvCh := make(chan *frame.RecvPacket, cfg.InboundFrameBufferSize)
	c := &Client{
		cfg:           cfg,
		proto:         codec.New(),
		crypto:        crypto,
		writeCh:       make(chan writeRequest, cfg.SendQueueCapacity),
		closeCh:       make(chan struct{}),
		inflight:      make(chan struct{}, cfg.MaxInflight),
		pending:       newPendingTracker(),
		recvCh:        recvCh,
		recvOwnership: &inboundOwnership{recvCh: recvCh},
	}
	c.recvNotify = closedNotify()
	c.recvErr = ErrNotConnected
	c.releaseInflightFn = c.releaseInflight
	return c, nil
}

// Connect opens a TCP session and completes the WKProto CONNECT handshake.
func (c *Client) Connect(ctx context.Context, opts ConnectOptions) (*frame.ConnackPacket, error) {
	started := time.Now()
	if opts.Token == "" {
		opts.Token = c.cfg.Token
	}

	c.connectMu.Lock()
	defer c.connectMu.Unlock()

	ctx, cancel := c.withDefaultTimeout(ctx)
	defer cancel()

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		err := ErrClosed
		return nil, c.failConnect(opts, started, "local", err, nil, nil)
	}
	if c.terminalFence != terminalFenceOpen {
		c.mu.Unlock()
		err := ErrTerminalFenceActive
		return nil, c.failConnect(opts, started, "local", err, nil, nil)
	}
	c.mu.Unlock()

	conn, err := c.cfg.Dialer.DialContext(ctx, "tcp", c.cfg.Addr)
	if err != nil {
		return nil, c.failConnect(opts, started, "dial", err, nil, nil)
	}
	if err = ctx.Err(); err != nil {
		_ = conn.Close()
		return nil, c.failConnect(opts, started, "dial", err, nil, nil)
	}

	packet := c.crypto.connectPacket(opts)
	if err = c.writeFrameSync(ctx, conn, packet); err != nil {
		_ = conn.Close()
		return nil, c.failConnect(opts, started, "connect_write", err, packet, nil)
	}

	f, err := c.readFrameSync(ctx, conn)
	if err != nil {
		_ = conn.Close()
		return nil, c.failConnect(opts, started, "connack_read", err, packet, nil)
	}
	ack, ok := f.(*frame.ConnackPacket)
	if !ok {
		_ = conn.Close()
		err = fmt.Errorf("client: expected CONNACK, got %s", f.GetFrameType())
		return nil, c.failConnect(opts, started, "frame", err, packet, nil)
	}
	if ack.ReasonCode != frame.ReasonSuccess {
		_ = conn.Close()
		err = fmt.Errorf("client: connack reason=%s", ack.ReasonCode)
		return nil, c.failConnect(opts, started, "rejected", err, packet, ack)
	}
	if err = c.crypto.applyConnack(ack); err != nil {
		_ = conn.Close()
		return nil, c.failConnect(opts, started, "crypto", err, packet, nil)
	}

	var oldConn net.Conn
	var oldPending *pendingTracker
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		_ = conn.Close()
		err = ErrClosed
		return nil, c.failConnect(opts, started, "local", err, packet, nil)
	}
	if c.terminalFence != terminalFenceOpen {
		c.mu.Unlock()
		_ = conn.Close()
		err = ErrTerminalFenceActive
		return nil, c.failConnect(opts, started, "local", err, packet, nil)
	}
	oldConn = c.conn
	oldPending = c.pending
	oldRecvNotify := c.recvNotify
	oldRecvActive := c.recvErr == nil
	c.conn = conn
	if c.cfg.EnableAttemptLinkDiagnostics {
		c.connectFingerprint = frame.HandshakeFingerprint(packet.ClientKey, packet.ClientTimestamp)
	}
	c.session = c.crypto.currentSession()
	c.pending = newPendingTracker()
	c.recvCh = make(chan *frame.RecvPacket, c.cfg.InboundFrameBufferSize)
	c.recvOwnership = &inboundOwnership{recvCh: c.recvCh}
	c.recvNotify = make(chan struct{})
	c.recvErr = nil
	c.startLoops(conn, c.pending, c.session)
	c.mu.Unlock()

	if oldRecvActive && oldRecvNotify != nil {
		close(oldRecvNotify)
	}
	if oldPending != nil {
		oldPending.close(ErrClosed)
	}
	if oldConn != nil {
		_ = oldConn.Close()
	}

	c.observeConnect(opts, time.Since(started), nil)
	return ack, nil
}

// Close closes the client connection.
func (c *Client) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrClosed
	}
	c.closed = true
	c.failActiveTerminalFenceLocked(ErrClosed)
	conn := c.conn
	c.conn = nil
	c.connectFingerprint = [16]byte{}
	c.session = nil
	c.recvCh = make(chan *frame.RecvPacket, c.cfg.InboundFrameBufferSize)
	c.recvOwnership = &inboundOwnership{recvCh: c.recvCh}
	pending := c.pending
	c.signalRecvUnavailableLocked(ErrClosed)
	c.mu.Unlock()

	c.closeOnce.Do(func() {
		close(c.closeCh)
	})
	if pending != nil {
		pending.close(ErrClosed)
	}
	if conn != nil {
		return conn.Close()
	}
	return nil
}

func (c *Client) startLoops(conn net.Conn, pending *pendingTracker, session *wkprotoenc.SessionCrypto) {
	readerDone := make(chan struct{})
	writerDone := make(chan struct{})
	c.readerDone = readerDone
	c.writerOnce.Do(func() {
		c.writerDone = writerDone
		go func() {
			defer close(writerDone)
			c.writerLoop()
		}()
	})
	go func() {
		defer close(readerDone)
		c.readerLoop(conn, pending, session)
	}()
}

func (c *Client) writerLoop() {
	c.runWriterLoop()
}

// Send sends one message and waits for its SENDACK.
func (c *Client) Send(ctx context.Context, msg Message) (SendResult, error) {
	if c == nil {
		return SendResult{}, ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	item, err := c.prepareSend(msg)
	if err != nil {
		return SendResult{}, err
	}
	entry, pending, err := c.admitPreparedSendSync(ctx, item)
	if err != nil {
		return SendResult{}, err
	}
	select {
	case out := <-entry.done:
		if entry.timerStopped && entry.writerDone.Load() {
			pending.releaseSyncEntry(entry)
		}
		return out.result, out.err
	case <-ctx.Done():
		return SendResult{}, ctx.Err()
	}
}

// SendBatch sends messages and returns SENDACK results in input order.
func (c *Client) SendBatch(ctx context.Context, msgs []Message) ([]SendResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(msgs) == 0 {
		return nil, nil
	}

	prepared := make([]preparedSend, len(msgs))
	for i := range msgs {
		item, err := c.prepareSend(msgs[i])
		if err != nil {
			return nil, err
		}
		prepared[i] = item
	}
	waiter := newSendBatchWaiter(len(prepared))
	if err := c.admitPreparedBatch(ctx, prepared, waiter); err != nil {
		return nil, err
	}
	return waiter.wait(ctx)
}

// SendAsync queues one message and returns a future resolved by the matching SENDACK.
func (c *Client) SendAsync(ctx context.Context, msg Message) (*SendFuture, error) {
	if c == nil {
		return nil, ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	item, err := c.prepareSend(msg)
	if err != nil {
		return nil, err
	}
	futures, err := c.admitPreparedSends(ctx, []preparedSend{item})
	if err != nil {
		return nil, err
	}
	return futures[0], nil
}

// TrySendAsync admits one message without waiting for the SEND admission lock,
// writer queue, or inflight capacity. ErrSendQueueFull reports transient local
// pressure; no pending SEND remains when admission is rejected.
func (c *Client) TrySendAsync(msg Message) (*SendFuture, error) {
	if c == nil {
		return nil, ErrClosed
	}
	item, err := c.prepareSend(msg)
	if err != nil {
		return nil, err
	}
	return c.tryAdmitPreparedSend(item)
}

// ReadFrame waits for the next inbound data frame exposed by this client.
func (c *Client) ReadFrame(ctx context.Context) (frame.Frame, error) {
	f, _, err := c.readFrameInternal(ctx, false)
	return f, err
}

// ReadFrameWithLease waits for the next inbound data frame while retaining its
// bounded receive ownership. The caller MUST release a non-nil lease only
// after its next processing stage has made the frame observable.
func (c *Client) ReadFrameWithLease(ctx context.Context) (frame.Frame, FrameLease, error) {
	return c.readFrameInternal(ctx, true)
}

func (c *Client) readFrameInternal(ctx context.Context, needLease bool) (frame.Frame, FrameLease, error) {
	if c == nil {
		return nil, nil, ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}

	for {
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return nil, nil, ErrClosed
		}
		if c.conn == nil {
			err := c.recvErr
			if err == nil {
				err = ErrNotConnected
			}
			c.mu.Unlock()
			return nil, nil, err
		}
		recvCh := c.recvCh
		recvNotify := c.recvNotify
		ownership := c.recvOwnershipLocked()
		c.mu.Unlock()

		f, lease, err := c.readFrameFromSnapshotInternal(ctx, recvCh, recvNotify, ownership, needLease)
		if errors.Is(err, errStaleRecvSnapshot) {
			continue
		}
		return f, lease, err
	}
}

// InboundQueueSnapshot reports current inbound RECV queue occupancy.
func (c *Client) InboundQueueSnapshot() InboundQueueSnapshot {
	if c == nil {
		return InboundQueueSnapshot{}
	}
	c.mu.Lock()
	recvCh := c.recvCh
	ownership := c.recvOwnershipLocked()
	c.mu.Unlock()
	depth := len(recvCh)
	handoffs := int(ownership.pending.Load()) - depth
	if handoffs < 0 {
		handoffs = 0
	}
	return InboundQueueSnapshot{Depth: depth, Capacity: cap(recvCh), Handoffs: handoffs}
}

func (c *Client) readFrameFromSnapshot(ctx context.Context, recvCh <-chan *frame.RecvPacket, recvNotify <-chan struct{}) (frame.Frame, error) {
	c.mu.Lock()
	ownership := c.recvOwnershipLocked()
	c.mu.Unlock()
	f, _, err := c.readFrameFromSnapshotInternal(ctx, recvCh, recvNotify, ownership, false)
	return f, err
}

func (c *Client) readFrameWithLeaseFromSnapshot(ctx context.Context, recvCh <-chan *frame.RecvPacket, recvNotify <-chan struct{}, ownership *inboundOwnership) (frame.Frame, FrameLease, error) {
	return c.readFrameFromSnapshotInternal(ctx, recvCh, recvNotify, ownership, true)
}

func (c *Client) readFrameFromSnapshotInternal(ctx context.Context, recvCh <-chan *frame.RecvPacket, recvNotify <-chan struct{}, ownership *inboundOwnership, needLease bool) (frame.Frame, FrameLease, error) {
	for {
		select {
		case pkt := <-recvCh:
			if pkt == nil {
				return nil, nil, ErrClosed
			}
			return c.completeRecvSnapshotRead(pkt, recvCh, ownership, needLease)
		default:
		}

		select {
		case pkt := <-recvCh:
			if pkt == nil {
				return nil, nil, ErrClosed
			}
			return c.completeRecvSnapshotRead(pkt, recvCh, ownership, needLease)
		case <-recvNotify:
			if !c.isCurrentRecvSnapshot(recvCh) {
				return nil, nil, c.staleRecvSnapshotError()
			}
			return nil, nil, c.recvUnavailableError()
		case <-c.closeCh:
			return nil, nil, ErrClosed
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
}

func (c *Client) completeRecvSnapshotRead(pkt *frame.RecvPacket, recvCh <-chan *frame.RecvPacket, ownership *inboundOwnership, needLease bool) (frame.Frame, FrameLease, error) {
	if !needLease {
		if ownership != nil && ownership.pending.Load() > 0 {
			ownership.pending.Add(-1)
		}
		if !c.isCurrentRecvSnapshot(recvCh) {
			return nil, nil, c.staleRecvSnapshotError()
		}
		return pkt, nil, nil
	}
	lease := newInboundFrameLease(ownership)
	if !c.isCurrentRecvSnapshot(recvCh) {
		if lease != nil {
			lease.Release()
		}
		return nil, nil, c.staleRecvSnapshotError()
	}
	return pkt, lease, nil
}

func newInboundFrameLease(ownership *inboundOwnership) FrameLease {
	if ownership == nil || ownership.pending.Load() <= 0 {
		return nil
	}
	return &inboundFrameLease{ownership: ownership}
}

func (c *Client) recvOwnershipLocked() *inboundOwnership {
	if c.recvOwnership == nil || c.recvOwnership.recvCh != c.recvCh {
		c.recvOwnership = &inboundOwnership{recvCh: c.recvCh}
	}
	return c.recvOwnership
}

func (c *Client) isCurrentRecvSnapshot(recvCh <-chan *frame.RecvPacket) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.closed && sameRecvChannel(c.recvCh, recvCh)
}

func (c *Client) recvUnavailableError() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return ErrClosed
	}
	err := c.recvErr
	if err == nil {
		err = ErrNotConnected
	}
	return err
}

func (c *Client) staleRecvSnapshotError() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return ErrClosed
	}
	return errStaleRecvSnapshot
}

func sameRecvChannel(a chan *frame.RecvPacket, b <-chan *frame.RecvPacket) bool {
	return (<-chan *frame.RecvPacket)(a) == b
}

// Recv waits for the next inbound RECV packet.
func (c *Client) Recv(ctx context.Context) (*frame.RecvPacket, error) {
	f, err := c.ReadFrame(ctx)
	if err != nil {
		return nil, err
	}
	recv, ok := f.(*frame.RecvPacket)
	if !ok {
		return nil, fmt.Errorf("client: expected *frame.RecvPacket, got %T", f)
	}
	return recv, nil
}

// RecvAck sends a RECVACK control frame for one received message.
func (c *Client) RecvAck(ctx context.Context, messageID int64, messageSeq uint64) error {
	if c == nil {
		return ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrClosed
	}
	conn := c.conn
	if conn == nil {
		c.mu.Unlock()
		return ErrNotConnected
	}
	c.mu.Unlock()
	return c.writeRecvAckToConn(ctx, messageID, messageSeq, conn, true)
}

// Ping sends a PING control frame.
func (c *Client) Ping(ctx context.Context) error {
	if c == nil {
		return ErrClosed
	}
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	c.mu.Lock()
	active := c.terminalFence != terminalFenceOpen
	c.mu.Unlock()
	if active {
		return ErrTerminalFenceActive
	}
	return c.writeControl(ctx, &frame.PingPacket{})
}

func (c *Client) writeControl(ctx context.Context, f frame.Frame) error {
	if c == nil {
		return ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrClosed
	}
	conn := c.conn
	if conn == nil {
		c.mu.Unlock()
		return ErrNotConnected
	}
	c.mu.Unlock()

	return c.writeControlToConn(ctx, f, conn, true)
}

func (c *Client) writeControlToConn(ctx context.Context, f frame.Frame, conn net.Conn, wait bool) error {
	return c.writeControlRequestToConn(ctx, writeRequest{
		kind:  writeKindFrame,
		frame: f,
	}, conn, wait)
}

func (c *Client) writeRecvAckToConn(ctx context.Context, messageID int64, messageSeq uint64, conn net.Conn, wait bool) error {
	return c.writeControlRequestToConn(ctx, writeRequest{
		kind: writeKindRecvack,
		recvack: frame.RecvackPacket{
			MessageID:  messageID,
			MessageSeq: messageSeq,
		},
	}, conn, wait)
}

func (c *Client) writeControlRequestToConn(ctx context.Context, req writeRequest, conn net.Conn, wait bool) error {
	if conn == nil {
		return ErrNotConnected
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	var result chan error
	if wait {
		result = controlResultChanPool.Get().(chan error)
	}
	req.result = result
	req.ctx = ctx
	req.conn = conn
	if !wait {
		select {
		case c.writeCh <- req:
			return nil
		case <-c.closeCh:
			return ErrClosed
		case <-ctx.Done():
			return ctx.Err()
		default:
			return ErrSendQueueFull
		}
	}

	select {
	case c.writeCh <- req:
	case <-c.closeCh:
		controlResultChanPool.Put(result)
		return ErrClosed
	case <-ctx.Done():
		controlResultChanPool.Put(result)
		return ctx.Err()
	}
	select {
	case err := <-result:
		controlResultChanPool.Put(result)
		return err
	case <-c.closeCh:
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

func closedNotify() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}

func (c *Client) signalRecvUnavailableLocked(err error) {
	if err == nil {
		err = net.ErrClosed
	}
	if c.recvErr != nil {
		return
	}
	c.recvErr = err
	close(c.recvNotify)
}

type preparedSend struct {
	msg Message
	pkt frame.SendPacket
	key pendingKey
}

func (c *Client) prepareSend(msg Message) (preparedSend, error) {
	assignedSeq, err := c.nextClientSeq(msg.ClientSeq)
	if err != nil {
		return preparedSend{}, err
	}
	msg.ClientSeq = assignedSeq
	if c.cfg.GenerateClientMsgNo && msg.ClientMsgNo == "" {
		msg.ClientMsgNo = generatedClientMsgNo(assignedSeq)
	}
	if err := validateSendMessage(msg, assignedSeq); err != nil {
		return preparedSend{}, err
	}
	if len(msg.Payload) > 0 {
		msg.Payload = append([]byte(nil), msg.Payload...)
	} else {
		msg.Payload = nil
	}
	var pkt frame.SendPacket
	_ = populateSendPacket(&pkt, msg, assignedSeq)
	return preparedSend{
		msg: msg,
		pkt: pkt,
		key: pendingKey{ClientSeq: assignedSeq, ClientMsgNo: msg.ClientMsgNo},
	}, nil
}

func (c *Client) admitPreparedSends(ctx context.Context, prepared []preparedSend) ([]*SendFuture, error) {
	if len(prepared) == 0 {
		return nil, nil
	}

	c.sendMu.Lock()
	defer c.sendMu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, ErrClosed
	}
	if c.terminalFence != terminalFenceOpen {
		c.mu.Unlock()
		return nil, ErrTerminalFenceActive
	}
	conn := c.conn
	pending := c.pending
	session := c.session
	if conn == nil || pending == nil {
		c.mu.Unlock()
		return nil, ErrNotConnected
	}
	c.mu.Unlock()

	if len(c.writeCh)+len(prepared) > cap(c.writeCh) {
		c.observeSendQueue("full")
		return nil, ErrSendQueueFull
	}
	reserved, err := c.reserveInflight(ctx, len(prepared))
	if err != nil {
		c.releaseInflightN(reserved)
		if err == ErrSendQueueFull {
			c.observeSendQueue("full")
		}
		return nil, err
	}

	futures := make([]*SendFuture, len(prepared))
	var (
		reqsStack [4]writeRequest
		reqs      []writeRequest
	)
	if len(prepared) <= len(reqsStack) {
		reqs = reqsStack[:len(prepared)]
	} else {
		reqs = make([]writeRequest, len(prepared))
	}
	onFinish := c.inflightReleaser()
	for i, item := range prepared {
		entry, err := pending.addWithFinish(item.key, c.cfg.AckTimeout, onFinish)
		if err != nil {
			for _, req := range reqs[:i] {
				pending.fail(req.entry, err)
			}
			c.releaseInflightN(len(prepared) - i)
			return nil, err
		}
		reqs[i] = writeRequest{
			kind:    writeKindSend,
			msg:     item.msg,
			entry:   entry,
			ctx:     ctx,
			conn:    conn,
			pending: pending,
			session: session,
		}
		futures[i] = &SendFuture{done: entry.done}
	}

	if err := ctx.Err(); err != nil {
		for _, req := range reqs {
			pending.fail(req.entry, err)
		}
		return nil, err
	}

	for _, req := range reqs {
		select {
		case c.writeCh <- req:
		case <-c.closeCh:
			for _, failed := range reqs {
				pending.fail(failed.entry, ErrClosed)
			}
			return nil, ErrClosed
		case <-ctx.Done():
			for _, failed := range reqs {
				pending.fail(failed.entry, ctx.Err())
			}
			return nil, ctx.Err()
		}
	}
	for range reqs {
		c.observeSendQueue("accepted")
	}
	return futures, nil
}

func (c *Client) tryAdmitPreparedSend(item preparedSend) (*SendFuture, error) {
	if !c.sendMu.TryLock() {
		c.mu.Lock()
		active := c.terminalFence != terminalFenceOpen
		c.mu.Unlock()
		if active {
			return nil, ErrTerminalFenceActive
		}
		c.observeSendQueue("full")
		return nil, ErrSendQueueFull
	}
	defer c.sendMu.Unlock()

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, ErrClosed
	}
	if c.terminalFence != terminalFenceOpen {
		c.mu.Unlock()
		return nil, ErrTerminalFenceActive
	}
	conn := c.conn
	pending := c.pending
	session := c.session
	if conn == nil || pending == nil {
		c.mu.Unlock()
		return nil, ErrNotConnected
	}
	c.mu.Unlock()

	if len(c.writeCh) >= cap(c.writeCh) {
		c.observeSendQueue("full")
		return nil, ErrSendQueueFull
	}
	select {
	case c.inflight <- struct{}{}:
	default:
		c.observeSendQueue("full")
		return nil, ErrSendQueueFull
	}

	entry, err := pending.addWithFinish(item.key, c.cfg.AckTimeout, c.inflightReleaser())
	if err != nil {
		c.releaseInflight()
		return nil, err
	}
	req := writeRequest{
		kind:    writeKindSend,
		msg:     item.msg,
		entry:   entry,
		conn:    conn,
		pending: pending,
		session: session,
	}
	select {
	case c.writeCh <- req:
		c.observeSendQueue("accepted")
		return &SendFuture{done: entry.done}, nil
	case <-c.closeCh:
		pending.fail(entry, ErrClosed)
		return nil, ErrClosed
	default:
		pending.fail(entry, ErrSendQueueFull)
		c.observeSendQueue("full")
		return nil, ErrSendQueueFull
	}
}

func (c *Client) admitPreparedSendSync(ctx context.Context, item preparedSend) (*pendingEntry, *pendingTracker, error) {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, nil, ErrClosed
	}
	if c.terminalFence != terminalFenceOpen {
		c.mu.Unlock()
		return nil, nil, ErrTerminalFenceActive
	}
	conn := c.conn
	pending := c.pending
	session := c.session
	if conn == nil || pending == nil {
		c.mu.Unlock()
		return nil, nil, ErrNotConnected
	}
	c.mu.Unlock()

	if len(c.writeCh)+1 > cap(c.writeCh) {
		c.observeSendQueue("full")
		return nil, nil, ErrSendQueueFull
	}
	reserved, err := c.reserveInflight(ctx, 1)
	if err != nil {
		c.releaseInflightN(reserved)
		if err == ErrSendQueueFull {
			c.observeSendQueue("full")
		}
		return nil, nil, err
	}

	entry, err := pending.addSyncSend(item.key, c.cfg.AckTimeout, c.inflightReleaser())
	if err != nil {
		c.releaseInflight()
		return nil, nil, err
	}
	req := writeRequest{
		kind:    writeKindSend,
		msg:     item.msg,
		entry:   entry,
		ctx:     ctx,
		conn:    conn,
		pending: pending,
		session: session,
	}
	if err := ctx.Err(); err != nil {
		pending.fail(entry, err)
		return nil, nil, err
	}
	select {
	case c.writeCh <- req:
	case <-c.closeCh:
		pending.fail(entry, ErrClosed)
		return nil, nil, ErrClosed
	case <-ctx.Done():
		pending.fail(entry, ctx.Err())
		return nil, nil, ctx.Err()
	}
	c.observeSendQueue("accepted")
	return entry, pending, nil
}

func (c *Client) admitPreparedSendOne(ctx context.Context, item preparedSend) (<-chan sendOutcome, error) {
	entry, _, err := c.admitPreparedSendSync(ctx, item)
	if err != nil {
		return nil, err
	}
	return entry.done, nil
}

func (c *Client) admitPreparedBatch(ctx context.Context, prepared []preparedSend, waiter *sendBatchWaiter) error {
	if len(prepared) == 0 {
		return nil
	}

	c.sendMu.Lock()
	defer c.sendMu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrClosed
	}
	if c.terminalFence != terminalFenceOpen {
		c.mu.Unlock()
		return ErrTerminalFenceActive
	}
	conn := c.conn
	pending := c.pending
	session := c.session
	if conn == nil || pending == nil {
		c.mu.Unlock()
		return ErrNotConnected
	}
	c.mu.Unlock()

	if len(c.writeCh)+len(prepared) > cap(c.writeCh) {
		c.observeSendQueue("full")
		return ErrSendQueueFull
	}
	reserved, err := c.reserveInflight(ctx, len(prepared))
	if err != nil {
		c.releaseInflightN(reserved)
		if err == ErrSendQueueFull {
			c.observeSendQueue("full")
		}
		return err
	}

	var (
		reqsStack [4]writeRequest
		reqs      []writeRequest
	)
	if len(prepared) <= len(reqsStack) {
		reqs = reqsStack[:len(prepared)]
	} else {
		reqs = make([]writeRequest, len(prepared))
	}
	onFinish := c.inflightReleaser()
	for i, item := range prepared {
		entry, err := pending.addBatch(item.key, c.cfg.AckTimeout, waiter, i, onFinish)
		if err != nil {
			for _, req := range reqs[:i] {
				pending.fail(req.entry, err)
			}
			c.releaseInflightN(len(prepared) - i)
			return err
		}
		reqs[i] = writeRequest{
			kind:    writeKindSend,
			msg:     item.msg,
			entry:   entry,
			ctx:     ctx,
			conn:    conn,
			pending: pending,
			session: session,
		}
	}

	if err := ctx.Err(); err != nil {
		for _, req := range reqs {
			pending.fail(req.entry, err)
		}
		return err
	}

	for _, req := range reqs {
		select {
		case c.writeCh <- req:
		case <-c.closeCh:
			for _, failed := range reqs {
				pending.fail(failed.entry, ErrClosed)
			}
			return ErrClosed
		case <-ctx.Done():
			for _, failed := range reqs {
				pending.fail(failed.entry, ctx.Err())
			}
			return ctx.Err()
		}
	}
	for range reqs {
		c.observeSendQueue("accepted")
	}
	return nil
}

func (c *Client) reserveInflight(ctx context.Context, n int) (int, error) {
	if n == 0 {
		return 0, nil
	}
	if n > cap(c.inflight) {
		return 0, ErrSendQueueFull
	}

	acquired := 0
	for acquired < n {
		select {
		case c.inflight <- struct{}{}:
			acquired++
		case <-c.closeCh:
			return acquired, ErrClosed
		case <-ctx.Done():
			return acquired, ctx.Err()
		}
	}
	return acquired, nil
}

func (c *Client) inflightReleaser() func() {
	if c.releaseInflightFn != nil {
		return c.releaseInflightFn
	}
	return c.releaseInflight
}

func (c *Client) releaseInflight() {
	select {
	case <-c.inflight:
	default:
	}
}

func (c *Client) releaseInflightN(n int) {
	for i := 0; i < n; i++ {
		c.releaseInflight()
	}
}

func (c *Client) nextClientSeq(explicit uint64) (uint64, error) {
	if explicit != 0 {
		if explicit > math.MaxUint32 {
			return 0, ErrClientSeqExhausted
		}
		return explicit, nil
	}
	next := c.seq.Add(1)
	if next > math.MaxUint32 {
		return 0, ErrClientSeqExhausted
	}
	return next, nil
}

func generatedClientMsgNo(seq uint64) string {
	return "wkclient-" + strconv.FormatUint(seq, 10)
}

func (c *Client) withDefaultTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, c.cfg.OperationTimeout)
}

func (c *Client) currentConn() (net.Conn, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, ErrClosed
	}
	if c.conn == nil {
		return nil, ErrNotConnected
	}
	return c.conn, nil
}

func (c *Client) writeFrameSync(ctx context.Context, conn net.Conn, f frame.Frame) error {
	data, err := c.proto.EncodeFrame(f, frame.LatestVersion)
	if err != nil {
		return err
	}
	return c.withDeadline(ctx, conn.SetWriteDeadline, func() error {
		for len(data) > 0 {
			n, err := conn.Write(data)
			if err != nil {
				return err
			}
			if n == 0 {
				return io.ErrShortWrite
			}
			data = data[n:]
		}
		return nil
	})
}

func (c *Client) readFrameSync(ctx context.Context, conn net.Conn) (frame.Frame, error) {
	var f frame.Frame
	err := c.withDeadline(ctx, conn.SetReadDeadline, func() error {
		var err error
		f, err = codec.New().DecodePacketWithConn(conn, frame.LatestVersion)
		return err
	})
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (c *Client) operationDeadline(ctx context.Context) time.Time {
	deadline := time.Now().Add(c.cfg.OperationTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		return ctxDeadline
	}
	return deadline
}

func (c *Client) withDeadline(ctx context.Context, setDeadline func(time.Time) error, op func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := setDeadline(c.operationDeadline(ctx)); err != nil {
		return err
	}

	var canceled chan struct{}
	var stopCancellation func() bool
	if ctx.Done() != nil {
		canceled = deadlineCancelChanPool.Get().(chan struct{})
		stopCancellation = context.AfterFunc(ctx, func() {
			_ = setDeadline(time.Now())
			close(canceled)
		})
	}

	err := op()
	if stopCancellation != nil {
		if stopCancellation() {
			deadlineCancelChanPool.Put(canceled)
		} else {
			<-canceled
		}
	}
	_ = setDeadline(time.Time{})
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
	}
	return err
}

func (c *Client) writeDataWithDeadline(ctx context.Context, conn net.Conn, data []byte) error {
	return c.writeDataWithDeadlineWithGuard(ctx, conn, data, nil)
}

func (c *Client) writeDataWithDeadlineWithGuard(ctx context.Context, conn net.Conn, data []byte, guard *writerCancelGuard) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ctxDeadline, hasDeadline := ctx.Deadline()
	if guard != nil && c.cfg.OperationTimeout > 0 && (!hasDeadline || time.Now().Before(ctxDeadline)) {
		written, done := guard.fastWriter.tryWrite(conn, data)
		if done {
			return nil
		}
		if written > 0 {
			data = data[written:]
		}
	}
	if err := conn.SetWriteDeadline(c.operationDeadline(ctx)); err != nil {
		return err
	}

	var canceled chan struct{}
	var stopCancellation func() bool
	// Keep writerCancelGuard sticky for long-lived non-deadline contexts (such as
	// RECVACK drain loops) so interleaved deadline-bearing SEND writes do not
	// evict and re-register the long-lived context.AfterFunc on every SEND.
	useGuard := guard != nil && !hasDeadline && ctx.Done() != nil
	if useGuard {
		guard.attach(ctx, conn)
		guard.beginWrite(conn)
	} else if ctx.Done() != nil {
		canceled = deadlineCancelChanPool.Get().(chan struct{})
		stopCancellation = context.AfterFunc(ctx, func() {
			_ = conn.SetWriteDeadline(time.Now())
			close(canceled)
		})
	}

	var err error
	for len(data) > 0 {
		var n int
		n, err = conn.Write(data)
		if err != nil {
			break
		}
		if n == 0 {
			err = io.ErrShortWrite
			break
		}
		data = data[n:]
	}
	if useGuard {
		guardCanceled := guard.endWrite()
		if guardCanceled {
			guard.detach()
		} else if _, hasDeadline := ctx.Deadline(); hasDeadline {
			guard.detach()
		}
	} else if stopCancellation != nil {
		if stopCancellation() {
			deadlineCancelChanPool.Put(canceled)
		} else {
			<-canceled
		}
	}
	_ = conn.SetWriteDeadline(time.Time{})
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
	}
	return err
}

func (c *Client) observeConnect(opts ConnectOptions, elapsed time.Duration, err error) {
	if c.cfg.Observer == nil {
		return
	}
	c.cfg.Observer.OnConnect(ConnectEvent{
		Addr:    c.cfg.Addr,
		UID:     opts.UID,
		Elapsed: elapsed,
		Err:     err,
	})
}

func (c *Client) observeSendQueue(result string) {
	if c.cfg.Observer == nil {
		return
	}
	c.cfg.Observer.OnSendQueue(SendQueueEvent{
		Depth:    len(c.writeCh),
		Capacity: cap(c.writeCh),
		Result:   result,
	})
}

func (c *Client) observeSendBatch(records int, bytes int, elapsed time.Duration, err error) {
	if c.cfg.Observer == nil {
		return
	}
	c.cfg.Observer.OnSendBatch(SendBatchEvent{
		Records: records,
		Bytes:   bytes,
		Elapsed: elapsed,
		Err:     err,
	})
}

// ConnectFingerprint returns only the currently published opt-in connection
// tuple digest. Repeated tuples are not a global uniqueness guarantee.
func (c *Client) ConnectFingerprint() [16]byte {
	if c == nil || !c.cfg.EnableAttemptLinkDiagnostics {
		return [16]byte{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.conn == nil {
		return [16]byte{}
	}
	return c.connectFingerprint
}
