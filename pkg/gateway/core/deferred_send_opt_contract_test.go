package core

import (
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	gatewaytypes "github.com/WuKongIM/WuKongIM/pkg/gateway/types"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

type inlineZeroAllocDeferredHandler struct {
	countingAsyncFrameHandler
	writeFn    func() error
	errCalls   atomic.Int64
	onDispatch func(items []gatewaytypes.SendBatchItem, publish func(int, func() error) error, complete func(error)) error
}

var _ gatewaytypes.DeferredSendBatchHandler = (*inlineZeroAllocDeferredHandler)(nil)

func (h *inlineZeroAllocDeferredHandler) OnSessionError(ctx gatewaytypes.Context, err error) {
	h.errCalls.Add(1)
	h.countingAsyncFrameHandler.OnSessionError(ctx, err)
}

func (h *inlineZeroAllocDeferredHandler) OnSendBatchDeferred(items []gatewaytypes.SendBatchItem, publish func(int, func() error) error, complete func(error)) error {
	if h.onDispatch != nil {
		return h.onDispatch(items, publish, complete)
	}
	for i := range items {
		if err := publish(i, h.writeFn); err != nil {
			return err
		}
	}
	complete(nil)
	return nil
}

func newDirectDeferredTestExecutor(h *inlineZeroAllocDeferredHandler) (*sendExecutor, *Server) {
	closeOnError := false
	s := &Server{
		dispatcher: newDispatcher(h),
		options: gatewaytypes.Options{
			DefaultSession: gatewaytypes.SessionOptions{
				AsyncSendBatchMaxRecords: 128,
				CloseOnHandlerError:      &closeOnError,
			},
		},
	}
	e := &sendExecutor{
		server:        s,
		workers:       1,
		shards:        2,
		capacity:      64,
		shardCapacity: 32,
		shardQueued:   make([]atomic.Int64, 2),
		deferred:      make([]deferredSendShard, 2),
		panicC:        make(chan any, 1),
		drained:       make(chan struct{}),
	}
	return e, s
}

func TestDispatchDeferredBatchPoolReuseAndFailureModes(t *testing.T) {
	// Failure mode 1: out-of-order cross-batch publication on the same lane where b1
	// recycles while runLane continues directly to b2 on the same lane.
	t.Run("cross_batch_runlane_after_first_job_recycles", func(t *testing.T) {
		type heldCall struct {
			publish  func(int, func() error) error
			complete func(error)
		}
		var calls []heldCall
		h := &inlineZeroAllocDeferredHandler{
			onDispatch: func(_ []gatewaytypes.SendBatchItem, publish func(int, func() error) error, complete func(error)) error {
				calls = append(calls, heldCall{publish: publish, complete: complete})
				return nil
			},
		}
		e, s := newDirectDeferredTestExecutor(h)
		state := asyncSendTestState(s, 1)
		state.closeSessionFn = state.close

		pkt1 := &frame.SendPacket{ClientMsgNo: "b1"}
		pkt2 := &frame.SendPacket{ClientMsgNo: "b2"}
		for _, pkt := range []*frame.SendPacket{pkt1, pkt2} {
			e.admitted.Add(1)
			e.reserve()
			e.reserveShard(0)
			e.dispatchDeferredBatch(0, []asyncDispatchTask{{state: state, frame: pkt}})
		}
		if len(calls) != 2 {
			t.Fatalf("calls = %d, want 2", len(calls))
		}
		var order []string
		// Complete b2 first (buffered behind b1 on the same lane).
		if err := calls[1].publish(0, func() error { order = append(order, "b2"); return nil }); err != nil {
			t.Fatalf("publish b2: %v", err)
		}
		calls[1].complete(nil)
		if len(order) != 0 {
			t.Fatalf("b2 escaped before b1: %v", order)
		}
		// Now publish+complete b1: b1 finishes & recycles while runLane continues to b2!
		if err := calls[0].publish(0, func() error { order = append(order, "b1"); return nil }); err != nil {
			t.Fatalf("publish b1: %v", err)
		}
		calls[0].complete(nil)
		if !reflect.DeepEqual(order, []string{"b1", "b2"}) {
			t.Fatalf("order = %v, want [b1 b2]", order)
		}
		if e.depth() != 0 || e.shardQueued[0].Load() != 0 {
			t.Fatalf("credits leaked: depth=%d shard=%d", e.depth(), e.shardQueued[0].Load())
		}
		e.deferred[0].mu.Lock()
		activeLanes := len(e.deferred[0].lanes)
		e.deferred[0].mu.Unlock()
		if activeLanes != 0 {
			t.Fatalf("active lanes after drain = %d, want 0", activeLanes)
		}
	})

	// Failure mode 2: multi-item batch where item 0 publishes before finish(err) runs;
	// finish(err) must report session error once without dereferencing cleared record.lane.
	t.Run("finish_error_after_partial_publish", func(t *testing.T) {
		sentinel := errors.New("partial fail")
		h := &inlineZeroAllocDeferredHandler{
			onDispatch: func(_ []gatewaytypes.SendBatchItem, publish func(int, func() error) error, complete func(error)) error {
				if err := publish(0, func() error { return nil }); err != nil {
					return err
				}
				complete(sentinel)
				return nil
			},
		}
		e, s := newDirectDeferredTestExecutor(h)
		state := asyncSendTestState(s, 1)
		state.closeSessionFn = state.close
		e.admitted.Add(2)
		e.reserve()
		e.reserve()
		e.reserveShard(0)
		e.reserveShard(0)
		e.dispatchDeferredBatch(0, []asyncDispatchTask{
			{state: state, frame: &frame.SendPacket{ClientMsgNo: "p1"}},
			{state: state, frame: &frame.SendPacket{ClientMsgNo: "p2"}},
		})
		if e.depth() != 0 || e.shardQueued[0].Load() != 0 {
			t.Fatalf("credits leaked after partial error: depth=%d shard=%d", e.depth(), e.shardQueued[0].Load())
		}
		if got := h.errCalls.Load(); got != 1 {
			t.Fatalf("session error calls = %d, want 1", got)
		}
	})

	// Failure mode 3: panic inside handler or write recovers cleanly and preserves pool usability.
	t.Run("panic_recovery_and_subsequent_reuse", func(t *testing.T) {
		h := &inlineZeroAllocDeferredHandler{
			writeFn: func() error { return nil },
			onDispatch: func(_ []gatewaytypes.SendBatchItem, _ func(int, func() error) error, _ func(error)) error {
				panic("handler panic")
			},
		}
		e, s := newDirectDeferredTestExecutor(h)
		state := asyncSendTestState(s, 1)
		state.closeSessionFn = state.close

		e.admitted.Add(1)
		e.reserve()
		e.reserveShard(0)
		e.dispatchDeferredBatch(0, []asyncDispatchTask{{state: state, frame: &frame.SendPacket{ClientMsgNo: "boom"}}})
		if e.depth() != 0 || e.shardQueued[0].Load() != 0 {
			t.Fatalf("credits leaked after panic: depth=%d shard=%d", e.depth(), e.shardQueued[0].Load())
		}

		// Subsequent normal dispatch must succeed cleanly.
		h.onDispatch = nil
		e.admitted.Add(1)
		e.reserve()
		e.reserveShard(0)
		e.dispatchDeferredBatch(0, []asyncDispatchTask{{state: state, frame: &frame.SendPacket{ClientMsgNo: "ok"}}})
		if e.depth() != 0 || e.shardQueued[0].Load() != 0 {
			t.Fatalf("credits leaked after recovery: depth=%d shard=%d", e.depth(), e.shardQueued[0].Load())
		}
	})

	// Failure mode 4: steady-state single-item dispatchDeferredBatch allocates only
	// the immutable SendBatchItem slice handed to DeferredSendBatchHandler (<= 1 alloc/op, vs 6 before).
	t.Run("single_item_bounded_alloc", func(t *testing.T) {
		h := &inlineZeroAllocDeferredHandler{writeFn: func() error { return nil }}
		e, s := newDirectDeferredTestExecutor(h)
		state := asyncSendTestState(s, 1)
		state.closeSessionFn = state.close
		tasks := [1]asyncDispatchTask{{
			state: state,
			frame: &frame.SendPacket{ClientMsgNo: "hot", ChannelID: "g1", ChannelType: frame.ChannelTypeGroup},
		}}
		// Warm up pools & shard map once.
		for range 4 {
			e.admitted.Add(1)
			e.reserve()
			e.reserveShard(0)
			e.dispatchDeferredBatch(0, tasks[:])
		}
		if !raceEnabled {
			allocs := testing.AllocsPerRun(200, func() {
				e.admitted.Add(1)
				e.reserve()
				e.reserveShard(0)
				e.dispatchDeferredBatch(0, tasks[:])
			})
			if allocs > 1 {
				t.Fatalf("dispatchDeferredBatch(1) allocs/op = %.1f, want <= 1", allocs)
			}
		}
	})

	// Failure mode 5: concurrent -race stress across two shards and multiple sessions.
	t.Run("concurrent_race_stress", func(t *testing.T) {
		h := &inlineZeroAllocDeferredHandler{writeFn: func() error { return nil }}
		e, s := newDirectDeferredTestExecutor(h)
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(gid int) {
				defer wg.Done()
				shard := gid % 2
				state := asyncSendTestState(s, uint64(gid+1))
				state.closeSessionFn = state.close
				tasks := [1]asyncDispatchTask{{
					state: state,
					frame: &frame.SendPacket{ClientMsgNo: "m"},
				}}
				for i := 0; i < 50; i++ {
					e.admitted.Add(1)
					for !e.reserve() {
					}
					for !e.reserveShard(shard) {
					}
					e.dispatchDeferredBatch(shard, tasks[:])
				}
			}(g)
		}
		wg.Wait()
		if e.depth() != 0 {
			t.Fatalf("depth after stress = %d, want 0", e.depth())
		}
	})
}

func BenchmarkDispatchDeferredBatchSingleItem(b *testing.B) {
	h := &inlineZeroAllocDeferredHandler{writeFn: func() error { return nil }}
	e, s := newDirectDeferredTestExecutor(h)
	state := asyncSendTestState(s, 1)
	state.closeSessionFn = state.close
	tasks := [1]asyncDispatchTask{{
		state: state,
		frame: &frame.SendPacket{ClientMsgNo: "bench", ChannelID: "g1", ChannelType: frame.ChannelTypeGroup},
	}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		e.admitted.Add(1)
		e.reserve()
		e.reserveShard(0)
		e.dispatchDeferredBatch(0, tasks[:])
	}
}
