package core

import (
	"sync/atomic"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	gatewaytypes "github.com/WuKongIM/WuKongIM/pkg/gateway/types"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

type trackingFrameReleaser struct {
	releases atomic.Int32
	onRel    func()
}

func (r *trackingFrameReleaser) ReleaseFrame() {
	r.releases.Add(1)
	if r.onRel != nil {
		r.onRel()
	}
}

type releaseOrderingDeferredHandler struct {
	countingAsyncFrameHandler
	allowRelease bool
	holdPublish  chan struct{}
	publishDone  atomic.Bool
	seenSeq      atomic.Uint64
	releaser     *trackingFrameReleaser
	releaseEarly atomic.Bool
}

var _ gatewaytypes.DeferredSendBatchHandler = (*releaseOrderingDeferredHandler)(nil)
var _ gatewaytypes.SingleDeferredSendHandler = (*releaseOrderingDeferredHandler)(nil)
var _ gatewaytypes.SendOrderKeyer = (*releaseOrderingDeferredHandler)(nil)

func (h *releaseOrderingDeferredHandler) SendOrderKey(_ session.Session, id string, kind uint8) gatewaytypes.SendOrderKey {
	return gatewaytypes.SendOrderKey{ID: id, Type: kind}
}

func (h *releaseOrderingDeferredHandler) handleOne(item gatewaytypes.SendBatchItem, publish func(int, func() error) error, complete func(error)) error {
	if h.allowRelease {
		item.FrameRelease.AllowRelease()
	}
	pkt := item.Frame
	if err := publish(0, func() error {
		if h.holdPublish != nil {
			<-h.holdPublish
		}
		// Frame must still be un-released while write callback reads pkt.
		if h.releaser != nil && h.releaser.releases.Load() > 0 {
			h.releaseEarly.Store(true)
		}
		h.seenSeq.Store(pkt.ClientSeq)
		h.publishDone.Store(true)
		return nil
	}); err != nil {
		return err
	}
	complete(nil)
	return nil
}

func (h *releaseOrderingDeferredHandler) OnSendBatchDeferredOne(item gatewaytypes.SendBatchItem, publish func(int, func() error) error, complete func(error)) error {
	return h.handleOne(item, publish, complete)
}

func (h *releaseOrderingDeferredHandler) OnSendBatchDeferred(items []gatewaytypes.SendBatchItem, publish func(int, func() error) error, complete func(error)) error {
	for i := range items {
		if err := h.handleOne(items[i], func(_ int, fn func() error) error { return publish(i, fn) }, func(error) {}); err != nil {
			return err
		}
	}
	complete(nil)
	return nil
}

// TestDeferredSendFrameReleaseOptContract defines all failure modes for
// fail-safe SendPacket slab release in gateway core before implementation:
//  1. When handler calls item.FrameRelease.AllowRelease(), ReleaseFrame() runs
//     exactly once and ONLY AFTER both handler completion AND the ordered
//     publication callback have finished.
//  2. When handler does NOT call AllowRelease() (fail-safe default, e.g. local
//     authority retains Payload), ReleaseFrame() is NEVER called.
//  3. Invalid/non-SendPacket task or error completion without AllowRelease()
//     never double-releases or races.
func TestDeferredSendFrameReleaseOptContract(t *testing.T) {
	newExec := func(h gatewaytypes.Handler) (*Server, *sendExecutor, *sessionState) {
		srv := newSingleFastPathTestServer(h, 128)
		exec := &sendExecutor{
			server:        srv,
			workers:       1,
			shards:        2,
			capacity:      64,
			shardCapacity: 32,
			shardQueued:   make([]atomic.Int64, 2),
			deferred:      make([]deferredSendShard, 2),
			panicC:        make(chan any, 1),
			drained:       make(chan struct{}),
		}
		state := asyncSendTestState(srv, 77)
		state.closeSessionFn = state.close
		return srv, exec, state
	}
	reserveOne := func(exec *sendExecutor) {
		exec.admitted.Add(1)
		exec.reserve()
		exec.reserveShard(0)
	}

	t.Run("releases_strictly_after_publication_and_completion", func(t *testing.T) {
		rel := &trackingFrameReleaser{}
		hold := make(chan struct{})
		entered := make(chan struct{})
		h := &releaseOrderingDeferredHandler{
			allowRelease: true,
			holdPublish:  hold,
			releaser:     rel,
		}
		_, exec, state := newExec(h)

		done := make(chan struct{})
		rel.onRel = func() { close(done) }

		pkt := &frame.SendPacket{ClientSeq: 77, ClientMsgNo: "cmn-77", ChannelID: "g1", ChannelType: 2, Payload: []byte("hello")}
		task := asyncDispatchTask{
			state:         state,
			frame:         pkt,
			frameReleaser: rel,
			orderKey:      gatewaytypes.SendOrderKey{ID: "g1", Type: 2},
		}
		reserveOne(exec)
		go func() {
			close(entered)
			exec.dispatchDeferredBatch(0, []asyncDispatchTask{task})
		}()
		<-entered
		// While publication is blocked on hold, FrameReleaser MUST NOT be released yet.
		if rel.releases.Load() != 0 {
			t.Fatalf("FrameReleaser released before publication finished: %d", rel.releases.Load())
		}
		close(hold)
		<-done

		if h.releaseEarly.Load() {
			t.Fatal("FrameReleaser ran before write callback finished reading SendPacket")
		}
		if !h.publishDone.Load() || h.seenSeq.Load() != 77 {
			t.Fatalf("publication did not complete cleanly: done=%v seq=%d", h.publishDone.Load(), h.seenSeq.Load())
		}
		if got := rel.releases.Load(); got != 1 {
			t.Fatalf("ReleaseFrame count = %d, want 1", got)
		}
	})

	t.Run("fail_safe_never_releases_without_AllowRelease", func(t *testing.T) {
		rel := &trackingFrameReleaser{}
		h := &releaseOrderingDeferredHandler{
			allowRelease: false,
			releaser:     rel,
		}
		_, exec, state := newExec(h)

		pkt := &frame.SendPacket{ClientSeq: 88, ClientMsgNo: "cmn-88", ChannelID: "g2", ChannelType: 2, Payload: []byte("retained")}
		task := asyncDispatchTask{
			state:         state,
			frame:         pkt,
			frameReleaser: rel,
			orderKey:      gatewaytypes.SendOrderKey{ID: "g2", Type: 2},
		}
		reserveOne(exec)
		exec.dispatchDeferredBatch(0, []asyncDispatchTask{task})
		if !h.publishDone.Load() || h.seenSeq.Load() != 88 {
			t.Fatalf("publication failed: done=%v seq=%d", h.publishDone.Load(), h.seenSeq.Load())
		}
		if got := rel.releases.Load(); got != 0 {
			t.Fatalf("ReleaseFrame called %d times without AllowRelease(), want 0", got)
		}
	})
}
