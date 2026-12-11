package core

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/transport"
	gatewaytypes "github.com/WuKongIM/WuKongIM/pkg/gateway/types"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

type ownedObservedRecordingConn struct {
	recordingWriteConn
	mu            sync.Mutex
	ownedObsCalls int
	releasers     []transport.OwnedPayloadReleaser
	completes     []func(error)
	writeErr      error
	rejectBefore  bool
}

func (c *ownedObservedRecordingConn) WriteOwned(data []byte, releaser transport.OwnedPayloadReleaser) error {
	if releaser != nil {
		releaser.ReleasePayload()
	}
	return c.Write(data)
}

func (c *ownedObservedRecordingConn) WriteOwnedObserved(data []byte, frameType string, releaser transport.OwnedPayloadReleaser, complete func(error)) error {
	c.mu.Lock()
	c.ownedObsCalls++
	c.observedFrameType = frameType
	c.writePayload = append([]byte(nil), data...)
	if c.rejectBefore {
		c.mu.Unlock()
		if releaser != nil {
			releaser.ReleasePayload()
		}
		return c.writeErr
	}
	c.releasers = append(c.releasers, releaser)
	c.completes = append(c.completes, complete)
	err := c.writeErr
	c.mu.Unlock()
	return err
}

func (c *ownedObservedRecordingConn) finishAll(err error) {
	c.mu.Lock()
	rels := c.releasers
	comps := c.completes
	c.releasers = nil
	c.completes = nil
	c.mu.Unlock()
	for i := range rels {
		if rels[i] != nil {
			rels[i].ReleasePayload()
		}
		if comps[i] != nil {
			comps[i](err)
		}
	}
}

type ownedStaticEncodeAdapter struct {
	staticEncodeAdapter
	releases atomic.Int64
}

type countingPayloadReleaser struct {
	counter *atomic.Int64
}

func (r countingPayloadReleaser) ReleasePayload() {
	r.counter.Add(1)
}

func (a *ownedStaticEncodeAdapter) EncodeOwned(_ session.Session, _ frame.Frame, _ session.OutboundMeta) ([]byte, transport.OwnedPayloadReleaser, error) {
	return a.encoded, countingPayloadReleaser{counter: &a.releases}, nil
}

func TestOwnedObservedSendackAndOwnedSendAdoptFailureModes(t *testing.T) {
	t.Run("sendack_uses_owned_observed_writer_and_pools_observer_callbacks_safely", func(t *testing.T) {
		obs := &recordingTransportWriteObserver{}
		adapter := &ownedStaticEncodeAdapter{staticEncodeAdapter: staticEncodeAdapter{encoded: []byte("sendack")}}
		conn := &ownedObservedRecordingConn{}
		srv := &Server{
			options: gatewaytypes.Options{Observer: obs},
		}
		state := &sessionState{
			server:  srv,
			conn:    conn,
			session: session.New(session.Config{ID: 7}),
			listener: &listenerRuntime{
				options: gatewaytypes.ListenerOptions{Name: "tcp-wk", Network: "tcp"},
				adapter: adapter,
			},
			closedCh: make(chan struct{}),
		}

		for i := 0; i < 32; i++ {
			if err := srv.encodeAndWrite(state, &frame.SendackPacket{
				ClientSeq:   uint64(i + 1),
				ClientMsgNo: "cmn",
				ReasonCode:  frame.ReasonSuccess,
			}, session.OutboundMeta{}); err != nil {
				t.Fatalf("encodeAndWrite(%d): %v", i, err)
			}
		}
		conn.finishAll(nil)

		if conn.ownedObsCalls != 32 {
			t.Fatalf("ownedObsCalls = %d, want 32", conn.ownedObsCalls)
		}
		if adapter.releases.Load() != 32 {
			t.Fatalf("releases = %d, want 32", adapter.releases.Load())
		}
		events := obs.snapshot()
		if len(events) != 32 {
			t.Fatalf("transport write events = %d, want 32", len(events))
		}
		for i, ev := range events {
			if ev.FrameType != "SENDACK" || ev.Err != nil {
				t.Fatalf("event[%d] = %+v, want SENDACK nil err", i, ev)
			}
		}
	})

	t.Run("sendack_pre_submission_rejection_releases_payload_and_skips_observer", func(t *testing.T) {
		obs := &recordingTransportWriteObserver{}
		adapter := &ownedStaticEncodeAdapter{staticEncodeAdapter: staticEncodeAdapter{encoded: []byte("sendack")}}
		conn := &ownedObservedRecordingConn{
			rejectBefore: true,
			writeErr:     transport.ErrOutboundBytesExceeded,
		}
		srv := &Server{options: gatewaytypes.Options{Observer: obs}}
		state := &sessionState{
			server:  srv,
			conn:    conn,
			session: session.New(session.Config{ID: 8}),
			listener: &listenerRuntime{
				options: gatewaytypes.ListenerOptions{Name: "tcp-wk", Network: "tcp"},
				adapter: adapter,
			},
			closedCh: make(chan struct{}),
		}

		err := srv.encodeAndWrite(state, &frame.SendackPacket{ClientSeq: 1}, session.OutboundMeta{})
		if !errors.Is(err, transport.ErrOutboundBytesExceeded) {
			t.Fatalf("err = %v, want ErrOutboundBytesExceeded", err)
		}
		if adapter.releases.Load() != 1 {
			t.Fatalf("releases = %d, want 1", adapter.releases.Load())
		}
		if len(obs.snapshot()) != 0 {
			t.Fatalf("unexpected observer event on pre-submission rejection")
		}
	})

	t.Run("dispatchSendFrameAsync_adopts_owned_send_struct_and_caps_payload", func(t *testing.T) {
		handler := newBlockingRecordingAsyncSendBatchHandler()
		srv := &Server{
			dispatcher: newDispatcher(handler),
			options: gatewaytypes.Options{
				DefaultSession: gatewaytypes.SessionOptions{
					AsyncSendBatchMaxRecords: 1,
					AsyncSendBatchMaxBytes:   1024,
				},
				Runtime: gatewaytypes.RuntimeOptions{
					AsyncSendWorkers:        1,
					AsyncSendQueueCapacity:  4,
					AsyncPoolReleaseTimeout: time.Second,
				},
			},
		}
		rt, err := newAsyncRuntime(srv)
		if err != nil {
			t.Fatalf("newAsyncRuntime: %v", err)
		}
		srv.async.Store(rt)
		defer func() {
			handler.releaseAll()
			rt.stop()
		}()

		backing := make([]byte, 4, 16)
		copy(backing, "ping")
		send := &frame.SendPacket{
			ClientSeq:   9,
			ClientMsgNo: "owned-send",
			ChannelID:   "ch-1",
			ChannelType: 1,
			Payload:     backing,
		}
		state := asyncSendTestState(srv, 11)
		state.listener.ownsDecodedFrames = true

		srv.dispatchSendFrameAsync(state, "", send)
		handler.releaseAll()

		queued := handler.onlySend(t)
		if queued != send {
			t.Fatalf("expected dispatchSendFrameAsync to adopt owned *frame.SendPacket without extra struct clone")
		}
		if cap(queued.Payload) != len(queued.Payload) {
			t.Fatalf("cap(queued.Payload) = %d, want %d", cap(queued.Payload), len(queued.Payload))
		}
	})
}
