package gnet

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/gateway/transport"
	gnetv2 "github.com/panjf2000/gnet/v2"
)

type loopBatchTestConn struct {
	allocTestGnetConn
	mu              sync.Mutex
	asyncWrites     int
	asyncWriteErr   error
	pendingAsyncCB  []gnetv2.AsyncCallback
	written         [][]byte
	writeErr        error
	onWriteErr      func()
	closeCalls      int
	writeAfterClose bool
}

func (c *loopBatchTestConn) Close() error {
	c.mu.Lock()
	c.closeCalls++
	c.mu.Unlock()
	return nil
}

func (c *loopBatchTestConn) closeCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeCalls
}

func (c *loopBatchTestConn) sawWriteAfterClose() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.writeAfterClose
}

func (c *loopBatchTestConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	if c.closeCalls > 0 {
		c.writeAfterClose = true
		c.mu.Unlock()
		return 0, net.ErrClosed
	}
	if c.writeErr != nil {
		err := c.writeErr
		onErr := c.onWriteErr
		c.mu.Unlock()
		if onErr != nil {
			onErr()
		}
		return 0, err
	}
	cp := append([]byte(nil), p...)
	c.written = append(c.written, cp)
	c.mu.Unlock()
	return len(p), nil
}

func (c *loopBatchTestConn) AsyncWrite(buf []byte, cb gnetv2.AsyncCallback) error {
	c.mu.Lock()
	c.asyncWrites++
	if c.asyncWriteErr != nil {
		err := c.asyncWriteErr
		c.mu.Unlock()
		return err
	}
	cp := append([]byte(nil), buf...)
	c.written = append(c.written, cp)
	if cb != nil {
		c.pendingAsyncCB = append(c.pendingAsyncCB, cb)
	}
	c.mu.Unlock()
	return nil
}

func (c *loopBatchTestConn) flushNextAsyncCB(err error) bool {
	c.mu.Lock()
	if len(c.pendingAsyncCB) == 0 {
		c.mu.Unlock()
		return false
	}
	cb := c.pendingAsyncCB[0]
	c.pendingAsyncCB = c.pendingAsyncCB[1:]
	c.mu.Unlock()
	_ = cb(c, err)
	return true
}

func (c *loopBatchTestConn) asyncWriteCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.asyncWrites
}

func (c *loopBatchTestConn) writtenPayloads() [][]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([][]byte, len(c.written))
	copy(out, c.written)
	return out
}

type countingPayloadReleaser struct {
	count atomic.Int32
}

func (r *countingPayloadReleaser) ReleasePayload() {
	r.count.Add(1)
}

// TestLoopOutboundBatchOptContract defines all failure modes for EventLoop-coalesced
// TCP outbound write batching:
//  1. Concurrent/back-to-back TCP writes sharing one loopOutboundQueue coalesce
//     into a single AsyncWrite trigger, preserving strict per-connection FIFO
//     order, OwnedPayloadReleaser release, and Observed completion callbacks.
//  2. Closing one connection (state.loopClosed = true) before coalesced drain
//     skips raw.Write, finishes with net.ErrClosed, releases its payload, and
//     does not disrupt sibling open connections on the same event loop.
//  3. An anchor AsyncWrite failure fences the failing connection AND re-anchors
//     queued sibling items (or resets q.scheduled when empty) so siblings never stall.
//  4. Draining > maxLoopOutboundDrainPerTurn (256) items yields via re-anchor
//     while still delivering every frame in exact FIFO order.
//  5. Real loopback TCP engineGroup burst writes pass cleanly under -race with
//     exact byte order and clean CloseAndWait/Stop.
//  6. Steady-state coalesced submissions perform 0 extra AsyncWrite calls and
//     0 heap allocations on the enqueue fast path.
func TestLoopOutboundBatchOptContract(t *testing.T) {
	t.Run("coalesce_fifo_and_callbacks", func(t *testing.T) {
		q := &loopOutboundQueue{}
		rawA := &loopBatchTestConn{}
		rawB := &loopBatchTestConn{}
		stateA := &connState{raw: rawA, mode: connModeTCP, loopOutbound: q}
		stateB := &connState{raw: rawB, mode: connModeTCP, loopOutbound: q}
		rawA.ctx = stateA
		rawB.ctx = stateB
		connA := &stateConn{state: stateA}
		connB := &stateConn{state: stateB}

		var relA, relB countingPayloadReleaser
		var doneA, doneB []error
		var cbMu sync.Mutex

		recordA := func(err error) { cbMu.Lock(); doneA = append(doneA, err); cbMu.Unlock() }
		recordB := func(err error) { cbMu.Lock(); doneB = append(doneB, err); cbMu.Unlock() }

		// First write claims the single anchor AsyncWrite; remaining writes coalesce.
		if err := connA.WriteOwnedObserved([]byte("a1"), "sendack", &relA, recordA); err != nil {
			t.Fatalf("a1: %v", err)
		}
		if err := connB.WriteOwnedObserved([]byte("b1"), "recv", &relB, recordB); err != nil {
			t.Fatalf("b1: %v", err)
		}
		if err := connA.WriteOwnedObserved([]byte("a2"), "sendack", &relA, recordA); err != nil {
			t.Fatalf("a2: %v", err)
		}
		if err := connB.WriteOwnedObserved([]byte("b2"), "recv", &relB, recordB); err != nil {
			t.Fatalf("b2: %v", err)
		}

		if got := rawA.asyncWriteCount(); got != 1 {
			t.Fatalf("rawA AsyncWrite count = %d, want 1", got)
		}
		if got := rawB.asyncWriteCount(); got != 0 {
			t.Fatalf("rawB AsyncWrite count = %d, want 0 (coalesced)", got)
		}

		if !rawA.flushNextAsyncCB(nil) {
			t.Fatal("expected pending anchor callback on rawA")
		}

		wantA := [][]byte{[]byte("a1"), []byte("a2")}
		wantB := [][]byte{[]byte("b1"), []byte("b2")}
		gotA := rawA.writtenPayloads()
		gotB := rawB.writtenPayloads()
		if len(gotA) != len(wantA) || !bytes.Equal(gotA[0], wantA[0]) || !bytes.Equal(gotA[1], wantA[1]) {
			t.Fatalf("rawA written = %q, want %q", gotA, wantA)
		}
		if len(gotB) != len(wantB) || !bytes.Equal(gotB[0], wantB[0]) || !bytes.Equal(gotB[1], wantB[1]) {
			t.Fatalf("rawB written = %q, want %q", gotB, wantB)
		}
		if relA.count.Load() != 2 || relB.count.Load() != 2 {
			t.Fatalf("releaser counts = (%d, %d), want (2, 2)", relA.count.Load(), relB.count.Load())
		}
		if len(doneA) != 2 || len(doneB) != 2 || doneA[0] != nil || doneA[1] != nil || doneB[0] != nil || doneB[1] != nil {
			t.Fatalf("completions = (%v, %v), want nil x2 each", doneA, doneB)
		}
	})

	t.Run("closed_conn_skips_write_and_preserves_siblings", func(t *testing.T) {
		q := &loopOutboundQueue{}
		rawA := &loopBatchTestConn{}
		rawClosed := &loopBatchTestConn{}
		rawB := &loopBatchTestConn{}
		stateA := &connState{raw: rawA, mode: connModeTCP, loopOutbound: q}
		stateClosed := &connState{raw: rawClosed, mode: connModeTCP, loopOutbound: q}
		stateB := &connState{raw: rawB, mode: connModeTCP, loopOutbound: q}
		rawA.ctx = stateA
		rawClosed.ctx = stateClosed
		rawB.ctx = stateB
		connA := &stateConn{state: stateA}
		connClosed := &stateConn{state: stateClosed}
		connB := &stateConn{state: stateB}

		var relClosed, relB countingPayloadReleaser
		var closedErr, bErr error
		if err := connA.WriteOwned([]byte("anchor"), nil); err != nil {
			t.Fatalf("anchor: %v", err)
		}
		if err := connClosed.WriteOwnedObserved([]byte("drop-me"), "recv", &relClosed, func(err error) { closedErr = err }); err != nil {
			t.Fatalf("connClosed write: %v", err)
		}
		if err := connB.WriteOwnedObserved([]byte("keep-me"), "recv", &relB, func(err error) { bErr = err }); err != nil {
			t.Fatalf("connB write: %v", err)
		}

		// Simulate OnClose on eventloop before drain runs.
		stateClosed.loopClosed = true
		if !rawA.flushNextAsyncCB(nil) {
			t.Fatal("expected anchor callback")
		}

		if len(rawClosed.writtenPayloads()) != 0 {
			t.Fatalf("closed conn raw.Write was called: %q", rawClosed.writtenPayloads())
		}
		if !errors.Is(closedErr, net.ErrClosed) {
			t.Fatalf("closedErr = %v, want net.ErrClosed", closedErr)
		}
		if relClosed.count.Load() != 1 {
			t.Fatalf("closed releaser = %d, want 1", relClosed.count.Load())
		}
		if bErr != nil || relB.count.Load() != 1 || len(rawB.writtenPayloads()) != 1 || !bytes.Equal(rawB.writtenPayloads()[0], []byte("keep-me")) {
			t.Fatalf("sibling connB failed: err=%v rel=%d written=%q", bErr, relB.count.Load(), rawB.writtenPayloads())
		}
	})

	t.Run("closed_anchor_cleared_context_drains_siblings", func(t *testing.T) {
		t.Run("tracked_anchor", func(t *testing.T) {
			q := &loopOutboundQueue{}
			rawAnchor := &loopBatchTestConn{}
			rawSibling := &loopBatchTestConn{}
			stateAnchor := &connState{raw: rawAnchor, mode: connModeTCP, loopOutbound: q}
			stateSibling := &connState{raw: rawSibling, mode: connModeTCP, loopOutbound: q}
			rawAnchor.SetContext(stateAnchor)
			rawSibling.SetContext(stateSibling)
			connAnchor := &stateConn{state: stateAnchor}
			connSibling := &stateConn{state: stateSibling}

			var relAnchor, relSibling countingPayloadReleaser
			var anchorErr, siblingErr error
			if err := connAnchor.WriteOwnedObserved([]byte("closing-anchor"), "sendack", &relAnchor, func(err error) { anchorErr = err }); err != nil {
				t.Fatalf("connAnchor write: %v", err)
			}
			if err := connSibling.WriteOwnedObserved([]byte("live-sibling"), "sendack", &relSibling, func(err error) { siblingErr = err }); err != nil {
				t.Fatalf("connSibling write: %v", err)
			}

			// Simulate gnet/v2 conn.release() clearing conn.ctx = nil on close
			// or write error before asyncWrite's defer invokes the callback.
			stateAnchor.loopClosed = true
			rawAnchor.SetContext(nil)

			if !rawAnchor.flushNextAsyncCB(net.ErrClosed) {
				t.Fatal("expected anchor callback on rawAnchor")
			}

			if !errors.Is(anchorErr, net.ErrClosed) {
				t.Fatalf("anchorErr = %v, want net.ErrClosed", anchorErr)
			}
			if relAnchor.count.Load() != 1 {
				t.Fatalf("relAnchor = %d, want 1", relAnchor.count.Load())
			}
			if siblingErr != nil || relSibling.count.Load() != 1 {
				t.Fatalf("sibling completion failed: err=%v rel=%d", siblingErr, relSibling.count.Load())
			}
			if got := rawSibling.writtenPayloads(); len(got) != 1 || !bytes.Equal(got[0], []byte("live-sibling")) {
				t.Fatalf("rawSibling written = %q, want [live-sibling]", got)
			}
			q.mu.Lock()
			stuckScheduled := q.scheduled
			stuckAnchor := q.anchorInFlight
			q.mu.Unlock()
			if stuckScheduled || stuckAnchor {
				t.Fatalf("queue wedged after cleared-context anchor callback: scheduled=%v anchorInFlight=%v", stuckScheduled, stuckAnchor)
			}

			// A follow-up write on connSibling must claim a fresh anchor and deliver normally.
			var relFollowup countingPayloadReleaser
			if err := connSibling.WriteOwned([]byte("after-close"), &relFollowup); err != nil {
				t.Fatalf("connSibling follow-up write: %v", err)
			}
			if got := rawSibling.asyncWriteCount(); got != 1 {
				t.Fatalf("rawSibling AsyncWrite count = %d, want 1", got)
			}
			if !rawSibling.flushNextAsyncCB(nil) {
				t.Fatal("expected follow-up anchor callback on rawSibling")
			}
			if relFollowup.count.Load() != 1 {
				t.Fatalf("relFollowup = %d, want 1", relFollowup.count.Load())
			}
		})

		t.Run("untracked_anchor", func(t *testing.T) {
			q := &loopOutboundQueue{}
			rawAnchor := &loopBatchTestConn{}
			rawSibling := &loopBatchTestConn{}
			stateAnchor := &connState{raw: rawAnchor, mode: connModeTCP, loopOutbound: q}
			stateSibling := &connState{raw: rawSibling, mode: connModeTCP, loopOutbound: q}
			rawAnchor.SetContext(stateAnchor)
			rawSibling.SetContext(stateSibling)
			connAnchor := &stateConn{state: stateAnchor}
			connSibling := &stateConn{state: stateSibling}

			var relSibling countingPayloadReleaser
			if err := connAnchor.WriteOwned([]byte("untracked-anchor"), nil); err != nil {
				t.Fatalf("connAnchor write: %v", err)
			}
			if err := connSibling.WriteOwned([]byte("untracked-sibling"), &relSibling); err != nil {
				t.Fatalf("connSibling write: %v", err)
			}

			stateAnchor.loopClosed = true
			rawAnchor.SetContext(nil)

			if !rawAnchor.flushNextAsyncCB(net.ErrClosed) {
				t.Fatal("expected untracked anchor callback on rawAnchor")
			}
			if relSibling.count.Load() != 1 {
				t.Fatalf("relSibling = %d, want 1", relSibling.count.Load())
			}
			if got := rawSibling.writtenPayloads(); len(got) != 1 || !bytes.Equal(got[0], []byte("untracked-sibling")) {
				t.Fatalf("rawSibling written = %q, want [untracked-sibling]", got)
			}
			q.mu.Lock()
			stuckScheduled := q.scheduled
			stuckAnchor := q.anchorInFlight
			q.mu.Unlock()
			if stuckScheduled || stuckAnchor {
				t.Fatalf("queue wedged after cleared-context untracked anchor: scheduled=%v anchorInFlight=%v", stuckScheduled, stuckAnchor)
			}
		})
	})

	t.Run("anchor_error_recovers_siblings", func(t *testing.T) {
		q := &loopOutboundQueue{}
		triggerErr := errors.New("poller trigger failed")
		rawFail := &loopBatchTestConn{asyncWriteErr: triggerErr}
		rawOK := &loopBatchTestConn{}
		stateFail := &connState{raw: rawFail, mode: connModeTCP, loopOutbound: q}
		stateOK := &connState{raw: rawOK, mode: connModeTCP, loopOutbound: q}
		rawFail.ctx = stateFail
		rawOK.ctx = stateOK
		connFail := &stateConn{state: stateFail}
		connOK := &stateConn{state: stateOK}

		// Pre-stage a sibling item racing right after anchor claim by failing
		// connFail's anchor while connOK is queued, then verifying recovery.
		if err := connFail.WriteOwned([]byte("fail-anchor"), nil); !errors.Is(err, triggerErr) {
			t.Fatalf("connFail err = %v, want %v", err, triggerErr)
		}
		// Queue must not be stuck scheduled=true after empty anchor failure.
		var relOK countingPayloadReleaser
		if err := connOK.WriteOwned([]byte("after-fail"), &relOK); err != nil {
			t.Fatalf("connOK write after anchor failure: %v", err)
		}
		if rawOK.asyncWriteCount() != 1 {
			t.Fatalf("rawOK AsyncWrite count = %d, want 1 (queue must recover scheduled=false)", rawOK.asyncWriteCount())
		}
		if !rawOK.flushNextAsyncCB(nil) {
			t.Fatal("expected rawOK callback")
		}
		if relOK.count.Load() != 1 {
			t.Fatalf("relOK = %d, want 1", relOK.count.Load())
		}

		// Now test sibling already in q.pending when anchor fails via recoverAfterAnchorError.
		q.mu.Lock()
		q.scheduled = true
		q.pending = append(q.pending, loopOutboundItem{state: stateOK, data: []byte("rescued"), tracked: true})
		q.mu.Unlock()
		_, _ = stateOK.beginOutboundWriteWithReleaser(len("rescued"), nil, &relOK, nil)
		q.recoverAfterAnchorError()
		if rawOK.asyncWriteCount() != 2 {
			t.Fatalf("rawOK AsyncWrite count = %d, want 2 (rescued as new anchor)", rawOK.asyncWriteCount())
		}
		if !rawOK.flushNextAsyncCB(nil) {
			t.Fatal("expected rescued rawOK callback")
		}
		if relOK.count.Load() != 2 {
			t.Fatalf("relOK = %d, want 2", relOK.count.Load())
		}
	})

	t.Run("fairness_cap_reanchors_remainder", func(t *testing.T) {
		q := &loopOutboundQueue{}
		raw := &loopBatchTestConn{}
		state := &connState{raw: raw, mode: connModeTCP, loopOutbound: q}
		raw.ctx = state
		conn := &stateConn{state: state}

		const total = maxLoopOutboundDrainPerTurn + 40
		var rel countingPayloadReleaser
		for i := 0; i < total; i++ {
			msg := []byte(fmt.Sprintf("m-%04d", i))
			if err := conn.WriteOwned(msg, &rel); err != nil {
				t.Fatalf("write %d: %v", i, err)
			}
		}
		if raw.asyncWriteCount() != 1 {
			t.Fatalf("initial AsyncWrite count = %d, want 1", raw.asyncWriteCount())
		}
		// First callback drains up to maxLoopOutboundDrainPerTurn and re-anchors remainder.
		if !raw.flushNextAsyncCB(nil) {
			t.Fatal("expected first anchor callback")
		}
		if raw.asyncWriteCount() != 2 {
			t.Fatalf("AsyncWrite count after first turn = %d, want 2 (re-anchored)", raw.asyncWriteCount())
		}
		if !raw.flushNextAsyncCB(nil) {
			t.Fatal("expected re-anchored callback")
		}
		written := raw.writtenPayloads()
		if len(written) != total {
			t.Fatalf("written count = %d, want %d", len(written), total)
		}
		for i := 0; i < total; i++ {
			want := fmt.Sprintf("m-%04d", i)
			if string(written[i]) != want {
				t.Fatalf("written[%d] = %q, want %q", i, string(written[i]), want)
			}
		}
		if int(rel.count.Load()) != total {
			t.Fatalf("releaser count = %d, want %d", rel.count.Load(), total)
		}
	})

	t.Run("coalesced_enqueue_zero_alloc", func(t *testing.T) {
		if raceEnabled {
			t.Skip("skip alloc assertion under -race")
		}
		q := &loopOutboundQueue{
			scheduled: true,
			pending:   make([]loopOutboundItem, 0, 128),
		}
		raw := &loopBatchTestConn{}
		state := &connState{
			raw:            raw,
			mode:           connModeTCP,
			loopOutbound:   q,
			outboundWrites: make([]outboundWrite, 0, 128),
		}
		raw.ctx = state
		conn := &stateConn{state: state}
		payload := []byte("steady-frame")
		rel := &countingPayloadReleaser{}

		allocs := testing.AllocsPerRun(100, func() {
			if err := conn.WriteOwned(payload, rel); err != nil {
				t.Fatalf("WriteOwned: %v", err)
			}
			q.mu.Lock()
			q.pending = q.pending[:0]
			q.mu.Unlock()
			state.outboundMu.Lock()
			state.outboundWrites = state.outboundWrites[:0]
			state.outboundMu.Unlock()
		})
		if allocs != 0 {
			t.Fatalf("coalesced WriteOwned allocs/op = %.2f, want 0", allocs)
		}
	})

	t.Run("anchor_callback_selection_zero_alloc", func(t *testing.T) {
		if raceEnabled {
			t.Skip("skip alloc assertion under -race")
		}
		q := &loopOutboundQueue{}
		raw := &loopBatchTestConn{}
		state := &connState{raw: raw, mode: connModeTCP, loopOutbound: q}
		// Warm sync.Once initialization once.
		if state.loopOutboundAnchorCallback(true) == nil || state.loopOutboundAnchorCallback(false) == nil {
			t.Fatal("expected non-nil anchor callbacks")
		}
		allocs := testing.AllocsPerRun(100, func() {
			_ = state.loopOutboundAnchorCallback(true)
			_ = state.loopOutboundAnchorCallback(false)
		})
		if allocs != 0 {
			t.Fatalf("loopOutboundAnchorCallback allocs/op = %.2f, want 0", allocs)
		}
	})

	t.Run("real_tcp_engine_loopback_burst", func(t *testing.T) {
		var openedMu sync.Mutex
		var serverConns []transport.Conn
		openedCh := make(chan transport.Conn, 8)
		handler := &callbackConnHandler{
			onOpen: func(c transport.Conn) error {
				openedMu.Lock()
				serverConns = append(serverConns, c)
				openedMu.Unlock()
				openedCh <- c
				return nil
			},
		}
		group := newEngineGroupWithOptions([]transport.ListenerSpec{{
			Options: transport.ListenerOptions{
				Name:             "tcp-batch-test",
				Network:          "tcp",
				Address:          "127.0.0.1:0",
				MaxOutboundBytes: 4 << 20,
			},
			Handler: handler,
		}}, Options{})
		rt := group.runtimes[0]
		if err := group.start(rt); err != nil {
			t.Fatalf("group.start: %v", err)
		}
		defer func() { _ = group.stop(rt) }()

		addr := rt.addr()
		const clientCount = 4
		const msgsPerClient = 64
		clients := make([]net.Conn, clientCount)
		for i := 0; i < clientCount; i++ {
			c, err := net.DialTimeout("tcp", addr, 2*time.Second)
			if err != nil {
				t.Fatalf("dial %d: %v", i, err)
			}
			defer c.Close()
			// Send a non-PROXY preface byte so proxyHandshake completes and invokes OnOpen.
			if _, err := c.Write([]byte("X")); err != nil {
				t.Fatalf("client %d preface write: %v", i, err)
			}
			clients[i] = c
		}

		srvConns := make([]transport.Conn, clientCount)
		for i := 0; i < clientCount; i++ {
			select {
			case sc := <-openedCh:
				srvConns[i] = sc
			case <-time.After(3 * time.Second):
				t.Fatalf("timed out waiting for server conn %d", i)
			}
		}

		var rel countingPayloadReleaser
		var sendWG sync.WaitGroup
		for i := 0; i < clientCount; i++ {
			sc := srvConns[i].(*stateConn)
			if sc.state.loopOutbound == nil {
				t.Fatalf("server conn %d did not attach loopOutbound", i)
			}
			sendWG.Add(1)
			go func(idx int, conn *stateConn) {
				defer sendWG.Done()
				for m := 0; m < msgsPerClient; m++ {
					line := []byte(fmt.Sprintf("c%02d-m%03d\n", idx, m))
					if err := conn.WriteOwned(line, &rel); err != nil {
						t.Errorf("write conn %d msg %d: %v", idx, m, err)
						return
					}
				}
			}(i, sc)
		}
		sendWG.Wait()

		wantPerClient := msgsPerClient * len("c00-m000\n")
		for i := 0; i < clientCount; i++ {
			_ = clients[i].SetReadDeadline(time.Now().Add(3 * time.Second))
			buf := make([]byte, wantPerClient)
			if _, err := io.ReadFull(clients[i], buf); err != nil {
				t.Fatalf("client %d ReadFull: %v", i, err)
			}
			// Verify each line matches exact order for one server conn.
			lines := bytes.Split(bytes.TrimSuffix(buf, []byte("\n")), []byte("\n"))
			if len(lines) != msgsPerClient {
				t.Fatalf("client %d got %d lines, want %d", i, len(lines), msgsPerClient)
			}
			prefix := lines[0][:4]
			for m := 0; m < msgsPerClient; m++ {
				want := fmt.Sprintf("%sm%03d", string(prefix), m)
				if string(lines[m]) != want {
					t.Fatalf("client %d line %d = %q, want %q", i, m, string(lines[m]), want)
				}
			}
		}

		deadline := time.Now().Add(2 * time.Second)
		for int(rel.count.Load()) < clientCount*msgsPerClient && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if got, want := int(rel.count.Load()), clientCount*msgsPerClient; got != want {
			t.Fatalf("releaser count = %d, want %d", got, want)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := srvConns[0].(transport.CloseWaiter).CloseAndWait(ctx); err != nil {
			t.Fatalf("CloseAndWait: %v", err)
		}
	})
}

func TestLoopOutboundCloseFlushesPendingTerminalWrites(t *testing.T) {
	t.Run("burst_timer_armed_close_flushes_before_close", func(t *testing.T) {
		q := &loopOutboundQueue{enableBurstCoalescing: true}
		defer q.close()

		rawWarm := &loopBatchTestConn{}
		stateWarm := &connState{raw: rawWarm, mode: connModeTCP, loopOutbound: q}
		rawWarm.SetContext(stateWarm)
		scWarm := &stateConn{state: stateWarm}

		for i := range loopOutboundBurstMinStreak {
			if err := scWarm.WriteOwned([]byte(fmt.Sprintf("warm-%d", i)), nil); err != nil {
				t.Fatalf("warm %d: %v", i, err)
			}
			if !rawWarm.flushNextAsyncCB(nil) {
				t.Fatalf("warm %d missing callback", i)
			}
		}

		rawAuthFail := &loopBatchTestConn{}
		stateAuthFail := &connState{raw: rawAuthFail, mode: connModeTCP, loopOutbound: q}
		rawAuthFail.SetContext(stateAuthFail)
		scAuthFail := &stateConn{state: stateAuthFail}

		rel := &countingPayloadReleaser{}
		if err := scAuthFail.WriteOwned([]byte("CONNACK-AUTH-FAIL"), rel); err != nil {
			t.Fatalf("WriteOwned CONNACK: %v", err)
		}
		if rawAuthFail.asyncWriteCount() != 0 || !q.hasTimerPending.Load() {
			t.Fatalf("expected CONNACK queued behind burst timer: async=%d timer=%v", rawAuthFail.asyncWriteCount(), q.hasTimerPending.Load())
		}

		// Immediately closing the connection must flush the pending CONNACK anchor
		// FIRST and defer raw.Close() until the anchor/drain completes.
		if err := scAuthFail.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		if rawAuthFail.closeCount() != 0 {
			t.Fatalf("raw.Close() fired prematurely (%d) before pending anchor callback completed", rawAuthFail.closeCount())
		}
		if rawAuthFail.asyncWriteCount() != 1 {
			t.Fatalf("Close() must cancel burst timer and trigger anchor immediately: async=%d, want 1", rawAuthFail.asyncWriteCount())
		}
		if !rawAuthFail.flushNextAsyncCB(nil) {
			t.Fatal("expected anchor callback on rawAuthFail")
		}
		if rawAuthFail.sawWriteAfterClose() {
			t.Fatal("write occurred after raw.Close()")
		}
		if got := rawAuthFail.writtenPayloads(); len(got) != 1 || string(got[0]) != "CONNACK-AUTH-FAIL" {
			t.Fatalf("written = %q, want [CONNACK-AUTH-FAIL]", got)
		}
		if rel.count.Load() != 1 {
			t.Fatalf("releaser = %d, want 1", rel.count.Load())
		}
		if rawAuthFail.closeCount() != 1 {
			t.Fatalf("raw.Close() count after drain = %d, want 1", rawAuthFail.closeCount())
		}
	})

	t.Run("sibling_anchor_inflight_close_flushes_before_close", func(t *testing.T) {
		q := &loopOutboundQueue{enableBurstCoalescing: true}
		defer q.close()

		rawSibling := &loopBatchTestConn{}
		rawClosing := &loopBatchTestConn{}
		stateSibling := &connState{raw: rawSibling, mode: connModeTCP, loopOutbound: q}
		stateClosing := &connState{raw: rawClosing, mode: connModeTCP, loopOutbound: q}
		rawSibling.SetContext(stateSibling)
		rawClosing.SetContext(stateClosing)
		scSibling := &stateConn{state: stateSibling}
		scClosing := &stateConn{state: stateClosing}

		// Sibling claims the in-flight anchor.
		if err := scSibling.WriteOwned([]byte("sibling-anchor"), nil); err != nil {
			t.Fatalf("sibling write: %v", err)
		}
		rel := &countingPayloadReleaser{}
		if err := scClosing.WriteOwned([]byte("closing-disconnect"), rel); err != nil {
			t.Fatalf("closing write: %v", err)
		}
		if err := scClosing.Close(); err != nil {
			t.Fatalf("closing Close: %v", err)
		}
		if rawClosing.closeCount() != 0 {
			t.Fatalf("rawClosing.Close() fired before sibling anchor drained pending frame")
		}
		if !rawSibling.flushNextAsyncCB(nil) {
			t.Fatal("expected sibling anchor callback")
		}
		if rawClosing.sawWriteAfterClose() {
			t.Fatal("write occurred after rawClosing.Close()")
		}
		if got := rawClosing.writtenPayloads(); len(got) != 1 || string(got[0]) != "closing-disconnect" {
			t.Fatalf("rawClosing written = %q, want [closing-disconnect]", got)
		}
		if rel.count.Load() != 1 || rawClosing.closeCount() != 1 || rawSibling.closeCount() != 0 {
			t.Fatalf("post-drain state: rel=%d closingCloses=%d siblingCloses=%d", rel.count.Load(), rawClosing.closeCount(), rawSibling.closeCount())
		}
	})

	t.Run("real_tcp_engine_burst_write_then_immediate_close", func(t *testing.T) {
		var warmConn atomic.Pointer[stateConn]
		warmReady := make(chan struct{})
		handler := &callbackConnHandler{
			onOpen: func(c transport.Conn) error {
				sc := c.(*stateConn)
				if warmConn.CompareAndSwap(nil, sc) {
					close(warmReady)
				}
				return nil
			},
			onData: func(c transport.Conn, data []byte) error {
				if bytes.Equal(data, []byte("REJECT")) {
					rel := &countingPayloadReleaser{}
					if err := c.(*stateConn).WriteOwned([]byte("CONNACK_AUTH_FAIL!"), rel); err != nil {
						return err
					}
					_ = c.Close()
				}
				return nil
			},
		}
		group := newEngineGroupWithOptions([]transport.ListenerSpec{{
			Options: transport.ListenerOptions{
				Name:             "tcp-close-flush-test",
				Network:          "tcp",
				Address:          "127.0.0.1:0",
				MaxOutboundBytes: 4 << 20,
			},
			Handler: handler,
		}}, Options{NumEventLoop: 1})
		rt := group.runtimes[0]
		if err := group.start(rt); err != nil {
			t.Fatalf("group.start: %v", err)
		}
		defer func() { _ = group.stop(rt) }()

		addr := rt.addr()
		warmClient, err := net.DialTimeout("tcp", addr, 2*time.Second)
		if err != nil {
			t.Fatalf("dial warmClient: %v", err)
		}
		defer warmClient.Close()
		if _, err := warmClient.Write([]byte("W")); err != nil {
			t.Fatalf("warmClient write: %v", err)
		}
		select {
		case <-warmReady:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for warmConn")
		}
		go func() { _, _ = io.Copy(io.Discard, warmClient) }()

		scWarm := warmConn.Load()
		for round := 0; round < 24; round++ {
			// Build sustained burst streak (< 10ms) on the single EventLoop right before client REJECT.
			for k := 0; k < 4; k++ {
				_ = scWarm.WriteOwned([]byte("burst-kick\n"), nil)
				time.Sleep(300 * time.Microsecond)
			}
			cli, err := net.DialTimeout("tcp", addr, 2*time.Second)
			if err != nil {
				t.Fatalf("round %d dial: %v", round, err)
			}
			_ = cli.SetDeadline(time.Now().Add(2 * time.Second))
			if _, err := cli.Write([]byte("REJECT")); err != nil {
				_ = cli.Close()
				t.Fatalf("round %d write REJECT: %v", round, err)
			}
			got, err := io.ReadAll(cli)
			_ = cli.Close()
			if err != nil {
				t.Fatalf("round %d ReadAll error: %v", round, err)
			}
			if string(got) != "CONNACK_AUTH_FAIL!" {
				t.Fatalf("round %d client read %q before EOF, want %q", round, string(got), "CONNACK_AUTH_FAIL!")
			}
		}
	})
}

type callbackConnHandler struct {
	onOpen  func(transport.Conn) error
	onData  func(transport.Conn, []byte) error
	onClose func(transport.Conn, error)
}

func (h *callbackConnHandler) OnOpen(c transport.Conn) error {
	if h.onOpen != nil {
		return h.onOpen(c)
	}
	return nil
}

func (h *callbackConnHandler) OnData(c transport.Conn, data []byte) error {
	if h.onData != nil {
		return h.onData(c, data)
	}
	return nil
}

func (h *callbackConnHandler) OnClose(c transport.Conn, err error) {
	if h.onClose != nil {
		h.onClose(c, err)
	}
}
