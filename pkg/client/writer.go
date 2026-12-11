package client

import (
	"bytes"
	"context"
	"net"
	"reflect"
	"sync"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/codec"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/wkprotoenc"
)

type writeKind uint8

const (
	writeKindSend writeKind = iota + 1
	writeKindFrame
	writeKindRecvack
	writeKindClose
)

const maxPooledWriteBufferCapacity = 1 << 20

var (
	writeBufferPool = sync.Pool{
		New: func() any {
			return new(bytes.Buffer)
		},
	}
	controlResultChanPool = sync.Pool{
		New: func() any {
			return make(chan error, 1)
		},
	}
	deadlineCancelChanPool = sync.Pool{
		New: func() any {
			return make(chan struct{})
		},
	}
)

// writeRequest is one item accepted by the single socket writer pump.
type writeRequest struct {
	// kind selects whether this request is a SEND, control frame, inline RECVACK, or close marker.
	kind writeKind
	// msg carries the high-level SEND payload before it is encoded as a frame.
	msg Message
	// pkt is the immutable SEND packet captured when the request was admitted.
	pkt *frame.SendPacket
	// frame carries non-SEND control frames such as PING.
	frame frame.Frame
	// recvack carries inline RECVACK fields to avoid per-ACK heap allocation.
	recvack frame.RecvackPacket
	// entry tracks the pending SENDACK future for SEND requests.
	entry *pendingEntry
	// result receives the terminal write result for synchronous control requests.
	result chan error
	// ctx bounds waiting and socket writes for this request.
	ctx context.Context
	// conn is the TCP stream captured when the request was admitted.
	conn net.Conn
	// pending is the tracker that owns entry for this request's session.
	pending *pendingTracker
	// session is the crypto snapshot for this request's session.
	session *wkprotoenc.SessionCrypto
}

// batchLimits bounds how many ready writer requests can be coalesced.
type batchLimits struct {
	// maxRecords caps the number of SEND records in one writer batch.
	maxRecords int
	// maxBytes caps the approximate payload bytes in one writer batch.
	maxBytes int
	// maxWait bounds collection time in the writer pump.
	maxWait time.Duration
}

// writeBatchCollector builds contiguous SEND batches without crossing control frames.
type writeBatchCollector struct {
	limits batchLimits
}

func newWriteBatchCollector(limits batchLimits) *writeBatchCollector {
	return &writeBatchCollector{limits: limits}
}

func (c *writeBatchCollector) collect(reqs []writeRequest) ([]writeRequest, []writeRequest) {
	if len(reqs) == 0 {
		return nil, nil
	}

	first := reqs[0]
	if first.kind != writeKindSend {
		return reqs[:1], reqs[1:]
	}

	maxRecords := c.limits.maxRecords
	if maxRecords <= 0 {
		maxRecords = 1
	}

	var totalBytes int
	for i, req := range reqs {
		if req.kind != writeKindSend {
			return reqs[:i], reqs[i:]
		}
		if i > 0 && req.conn != first.conn {
			return reqs[:i], reqs[i:]
		}
		if i >= maxRecords {
			return reqs[:i], reqs[i:]
		}

		nextBytes := requestPayloadBytes(req)
		if c.limits.maxBytes > 0 && i > 0 && totalBytes+nextBytes > c.limits.maxBytes {
			return reqs[:i], reqs[i:]
		}
		totalBytes += nextBytes
	}

	return reqs, nil
}

func requestPayloadBytes(req writeRequest) int {
	if req.kind != writeKindSend {
		return 0
	}
	if req.pkt != nil {
		return len(req.pkt.Payload)
	}
	if len(req.msg.Payload) > 0 {
		return len(req.msg.Payload)
	}
	send, ok := req.frame.(*frame.SendPacket)
	if !ok || send == nil {
		return 0
	}
	return len(send.Payload)
}

// writerCancelGuard reuses one context.AfterFunc registration across
// consecutive writes on the single writer goroutine when they share the same
// non-deadline cancel context and net.Conn.
type writerCancelGuard struct {
	conn       net.Conn
	doneCh     <-chan struct{}
	stop       func() bool
	doneWait   chan struct{}
	fastWriter tcpFastWriter

	mu       sync.Mutex
	writing  bool
	canceled bool
}

func (g *writerCancelGuard) attach(ctx context.Context, conn net.Conn) {
	doneCh := ctx.Done()
	if g.doneCh == doneCh && g.conn == conn {
		return
	}
	g.detach()
	g.mu.Lock()
	g.writing = false
	g.canceled = false
	g.mu.Unlock()
	g.conn = conn
	g.doneCh = doneCh
	doneWait := deadlineCancelChanPool.Get().(chan struct{})
	g.doneWait = doneWait
	g.stop = context.AfterFunc(ctx, func() {
		g.mu.Lock()
		g.canceled = true
		if g.writing {
			_ = conn.SetWriteDeadline(time.Now())
		}
		g.mu.Unlock()
		close(doneWait)
	})
}

func (g *writerCancelGuard) beginWrite(conn net.Conn) {
	g.mu.Lock()
	if g.canceled {
		g.mu.Unlock()
		_ = conn.SetWriteDeadline(time.Now())
		return
	}
	g.writing = true
	g.mu.Unlock()
}

func (g *writerCancelGuard) endWrite() bool {
	g.mu.Lock()
	g.writing = false
	canceled := g.canceled
	g.mu.Unlock()
	return canceled
}

func (g *writerCancelGuard) detach() {
	g.fastWriter.reset()
	if g.stop == nil {
		return
	}
	if g.stop() {
		deadlineCancelChanPool.Put(g.doneWait)
	} else {
		<-g.doneWait
	}
	g.stop = nil
	g.doneWait = nil
	g.conn = nil
	g.doneCh = nil
}

func (c *Client) runWriterLoop() {
	maxRecords := c.cfg.BatchMaxRecords
	if c.cfg.MaxInflight > 0 && c.cfg.MaxInflight < maxRecords {
		maxRecords = c.cfg.MaxInflight
	}
	collector := newWriteBatchCollector(batchLimits{
		maxRecords: maxRecords,
		maxBytes:   c.cfg.BatchMaxBytes,
		maxWait:    c.cfg.BatchMaxWait,
	})
	var cancelGuard writerCancelGuard
	defer cancelGuard.detach()
	var batchTimer *time.Timer
	defer func() {
		if batchTimer != nil {
			batchTimer.Stop()
		}
	}()

	var backlog []writeRequest
	for {
		if len(backlog) == 0 {
			select {
			case req := <-c.writeCh:
				if req.kind == writeKindClose {
					return
				}
				backlog = append(backlog, req)
			case <-c.closeCh:
				return
			}
		}

		backlog = c.collectWriterBacklog(backlog, collector, &batchTimer)
		batch, rest := collector.collect(backlog)
		if len(batch) == 0 {
			backlog = rest
			continue
		}
		if batch[0].kind == writeKindClose {
			return
		}
		select {
		case <-c.closeCh:
			c.finishWriteBatch(batch, ErrClosed)
			return
		default:
		}

		started := time.Now()
		ready := c.filterCanceledBatch(batch)
		if len(ready) > 0 {
			bytesWritten, err := c.writeBatchWithGuard(ready, &cancelGuard)
			c.finishWriteBatch(ready, err)
			c.observeSendBatch(countSendRequests(ready), bytesWritten, time.Since(started), err)
		}
		// Encoding, writes and completions no longer borrow the consumed prefix.
		// Keep the backing array for the next batch without retaining old requests.
		remaining := copy(backlog, rest)
		clear(backlog[remaining:])
		backlog = backlog[:remaining]
	}
}

func (c *Client) collectWriterBacklog(backlog []writeRequest, collector *writeBatchCollector, batchTimer **time.Timer) []writeRequest {
	if len(backlog) == 0 {
		return backlog
	}
	first := backlog[0]
	if first.kind != writeKindSend {
		return backlog
	}

	maxWait := collector.limits.maxWait
	if maxWait <= 0 {
		for {
			batch, rest := collector.collect(backlog)
			if len(rest) > 0 {
				return backlog
			}
			select {
			case req := <-c.writeCh:
				backlog = append(backlog, req)
			default:
				_ = batch
				return backlog
			}
		}
	}

	if batch, rest := collector.collect(backlog); len(rest) > 0 || len(batch) >= effectiveMaxRecords(collector.limits.maxRecords) {
		return backlog
	}
	var timer *time.Timer
	if batchTimer != nil && *batchTimer != nil {
		timer = *batchTimer
		timer.Reset(maxWait)
	} else {
		timer = time.NewTimer(maxWait)
		if batchTimer != nil {
			*batchTimer = timer
		}
	}
	defer timer.Stop()
	for {
		select {
		case req := <-c.writeCh:
			backlog = append(backlog, req)
			batch, rest := collector.collect(backlog)
			if len(rest) > 0 || len(batch) >= effectiveMaxRecords(collector.limits.maxRecords) {
				return backlog
			}
		case <-c.closeCh:
			return backlog
		case <-timer.C:
			return backlog
		}
	}
}

func effectiveMaxRecords(maxRecords int) int {
	if maxRecords <= 0 {
		return 1
	}
	return maxRecords
}

func (c *Client) writeBatch(batch []writeRequest) (int, error) {
	return c.writeBatchWithGuard(batch, nil)
}

func (c *Client) writeBatchWithGuard(batch []writeRequest, cancelGuard *writerCancelGuard) (int, error) {
	if len(batch) == 0 {
		return 0, nil
	}

	conn := batch[0].conn
	if conn == nil {
		var err error
		conn, err = c.currentConn()
		if err != nil {
			return 0, err
		}
	}

	buf := acquireWriteBuffer(writeBatchSizeHint(batch))
	defer releaseWriteBuffer(buf)
	wkProto, _ := c.proto.(*codec.WKProto)
	for i := range batch {
		req := &batch[i]
		switch req.kind {
		case writeKindSend:
			if wkProto != nil {
				pkt := req.pkt
				var stackPkt frame.SendPacket
				if pkt == nil {
					if err := populateSendPacket(&stackPkt, req.msg, req.msg.ClientSeq); err != nil {
						return buf.Len(), err
					}
					pkt = &stackPkt
				}
				var sealedStack frame.SendPacket
				sealed, err := sealSendWithSessionInto(&sealedStack, pkt, req.session)
				if err != nil {
					return buf.Len(), err
				}
				if err := wkProto.WriteSendPacket(buf, sealed, frame.LatestVersion); err != nil {
					return buf.Len(), err
				}
			} else {
				pkt := req.pkt
				if pkt == nil {
					var err error
					pkt, err = buildSendPacket(req.msg, req.msg.ClientSeq)
					if err != nil {
						return buf.Len(), err
					}
				}
				sealed, err := sealSendWithSession(pkt, req.session)
				if err != nil {
					return buf.Len(), err
				}
				if err := c.proto.WriteFrame(buf, sealed, frame.LatestVersion); err != nil {
					return buf.Len(), err
				}
			}
		case writeKindFrame:
			if req.frame == nil {
				return buf.Len(), ErrInvalidMessage
			}
			if err := c.proto.WriteFrame(buf, req.frame, frame.LatestVersion); err != nil {
				return buf.Len(), err
			}
		case writeKindRecvack:
			if wkProto != nil {
				if err := wkProto.WriteRecvackPacket(buf, &req.recvack, frame.LatestVersion); err != nil {
					return buf.Len(), err
				}
			} else if err := c.proto.WriteFrame(buf, &req.recvack, frame.LatestVersion); err != nil {
				return buf.Len(), err
			}
		case writeKindClose:
			return buf.Len(), ErrClosed
		}
	}

	data := buf.Bytes()
	bytesWritten := buf.Len()
	writeStartedAt := time.Now()
	for _, req := range batch {
		if req.kind == writeKindSend && req.pending != nil {
			req.pending.markWriteStarted(req.entry, writeStartedAt)
		}
	}
	writeCtx, cancel := writeContextForBatch(batch)
	defer cancel()
	err := c.writeDataWithDeadlineWithGuard(writeCtx, conn, data, cancelGuard)
	if err != nil {
		return bytesWritten, err
	}
	return bytesWritten, nil
}

func noopClientCancel() {}

func writeContextForBatch(batch []writeRequest) (context.Context, context.CancelFunc) {
	if len(batch) == 1 {
		if batch[0].ctx == nil {
			return context.Background(), noopClientCancel
		}
		return batch[0].ctx, noopClientCancel
	}
	var earliest time.Time
	var hasDeadline bool
	var doneChans []<-chan struct{}
	for _, req := range batch {
		if req.ctx == nil {
			continue
		}
		if deadline, ok := req.ctx.Deadline(); ok && (!hasDeadline || deadline.Before(earliest)) {
			earliest = deadline
			hasDeadline = true
		}
		done := req.ctx.Done()
		if done != nil {
			doneChans = appendUniqueDone(doneChans, done)
		}
	}
	if !hasDeadline && len(doneChans) == 0 {
		return context.Background(), func() {}
	}

	var ctx context.Context
	var cancel context.CancelFunc
	if hasDeadline {
		ctx, cancel = context.WithDeadline(context.Background(), earliest)
	} else {
		ctx, cancel = context.WithCancel(context.Background())
	}
	switch len(doneChans) {
	case 0:
	case 1:
		done := doneChans[0]
		go func() {
			select {
			case <-done:
				cancel()
			case <-ctx.Done():
			}
		}()
	default:
		go func() {
			waitAnyDone(doneChans, ctx.Done())
			cancel()
		}()
	}
	return ctx, cancel
}

func (c *Client) finishWriteBatch(batch []writeRequest, err error) {
	for _, req := range batch {
		c.finishWriteRequest(req, err)
	}
}

func (c *Client) finishWriteRequest(req writeRequest, err error) {
	if req.kind == writeKindSend && err != nil {
		if req.pending != nil {
			req.pending.fail(req.entry, err)
		}
	}
	if req.entry != nil {
		req.entry.writerDone.Store(true)
	}
	if req.result != nil {
		select {
		case req.result <- err:
		default:
		}
	}
}

func (c *Client) filterCanceledBatch(batch []writeRequest) []writeRequest {
	ready := batch[:0]
	for _, req := range batch {
		if req.ctx != nil {
			if err := req.ctx.Err(); err != nil {
				c.finishWriteRequest(req, err)
				continue
			}
		}
		ready = append(ready, req)
	}
	return ready
}

func acquireWriteBuffer(hint int) *bytes.Buffer {
	buf := writeBufferPool.Get().(*bytes.Buffer)
	buf.Reset()
	if hint > 0 {
		buf.Grow(hint)
	}
	return buf
}

func releaseWriteBuffer(buf *bytes.Buffer) {
	if buf == nil {
		return
	}
	if buf.Cap() > maxPooledWriteBufferCapacity {
		return
	}
	buf.Reset()
	writeBufferPool.Put(buf)
}

func writeBatchSizeHint(batch []writeRequest) int {
	var total int
	for _, req := range batch {
		total += writeRequestEncodedSizeHint(req)
	}
	return total
}

func writeRequestEncodedSizeHint(req writeRequest) int {
	switch req.kind {
	case writeKindSend:
		pkt := req.pkt
		if pkt == nil {
			return 64 + len(req.msg.Payload) + len(req.msg.ClientMsgNo) + len(req.msg.ChannelID) + len(req.msg.Topic)
		}
		return 64 + len(pkt.Payload) + len(pkt.ClientMsgNo) + len(pkt.ChannelID) + len(pkt.MsgKey) + len(pkt.Topic) + len(pkt.StreamNo)
	case writeKindFrame, writeKindRecvack:
		return 64
	default:
		return 0
	}
}

func appendUniqueDone(doneChans []<-chan struct{}, done <-chan struct{}) []<-chan struct{} {
	for _, existing := range doneChans {
		if existing == done {
			return doneChans
		}
	}
	return append(doneChans, done)
}

func waitAnyDone(doneChans []<-chan struct{}, stop <-chan struct{}) {
	cases := make([]reflect.SelectCase, 0, len(doneChans)+1)
	for _, done := range doneChans {
		cases = append(cases, reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(done)})
	}
	cases = append(cases, reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(stop)})
	reflect.Select(cases)
}

func countSendRequests(batch []writeRequest) int {
	var n int
	for _, req := range batch {
		if req.kind == writeKindSend {
			n++
		}
	}
	return n
}
