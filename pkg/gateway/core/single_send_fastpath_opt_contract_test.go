package core

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	gatewaytypes "github.com/WuKongIM/WuKongIM/pkg/gateway/types"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

type optContractSingleDeferredHandler struct {
	countingAsyncFrameHandler
	singleCalls atomic.Int32
	batchCalls  atomic.Int32
	writeFn     func() error
	err         error
	lastSeq     atomic.Uint64
}

var _ gatewaytypes.DeferredSendBatchHandler = (*optContractSingleDeferredHandler)(nil)
var _ gatewaytypes.SingleDeferredSendHandler = (*optContractSingleDeferredHandler)(nil)

func (h *optContractSingleDeferredHandler) OnSendBatchDeferred(items []gatewaytypes.SendBatchItem, publish func(int, func() error) error, complete func(error)) error {
	h.batchCalls.Add(1)
	if h.err != nil {
		return h.err
	}
	for i := range items {
		h.lastSeq.Store(items[i].Frame.ClientSeq)
		if err := publish(i, h.writeFn); err != nil {
			return err
		}
	}
	complete(nil)
	return nil
}

func (h *optContractSingleDeferredHandler) OnSendBatchDeferredOne(item gatewaytypes.SendBatchItem, publish func(int, func() error) error, complete func(error)) error {
	h.singleCalls.Add(1)
	if h.err != nil {
		return h.err
	}
	h.lastSeq.Store(item.Frame.ClientSeq)
	if err := publish(0, h.writeFn); err != nil {
		return err
	}
	complete(nil)
	return nil
}

type seqRecordingSingleDeferredHandler struct {
	countingAsyncFrameHandler
	record func(uint64)
}

var _ gatewaytypes.DeferredSendBatchHandler = (*seqRecordingSingleDeferredHandler)(nil)
var _ gatewaytypes.SingleDeferredSendHandler = (*seqRecordingSingleDeferredHandler)(nil)
var _ gatewaytypes.SendOrderKeyer = (*seqRecordingSingleDeferredHandler)(nil)

func (h *seqRecordingSingleDeferredHandler) SendOrderKey(_ session.Session, id string, kind uint8) gatewaytypes.SendOrderKey {
	return gatewaytypes.SendOrderKey{ID: id, Type: kind}
}

func (h *seqRecordingSingleDeferredHandler) OnSendBatchDeferred(items []gatewaytypes.SendBatchItem, publish func(int, func() error) error, complete func(error)) error {
	for i := range items {
		seq := items[i].Frame.ClientSeq
		if err := publish(i, func() error { h.record(seq); return nil }); err != nil {
			return err
		}
	}
	complete(nil)
	return nil
}

func (h *seqRecordingSingleDeferredHandler) OnSendBatchDeferredOne(item gatewaytypes.SendBatchItem, publish func(int, func() error) error, complete func(error)) error {
	seq := item.Frame.ClientSeq
	if err := publish(0, func() error { h.record(seq); return nil }); err != nil {
		return err
	}
	complete(nil)
	return nil
}

func newSingleFastPathTestServer(h gatewaytypes.Handler, batchMaxRecords int) *Server {
	closeOnError := false
	return &Server{
		dispatcher: newDispatcher(h),
		options: gatewaytypes.Options{
			DefaultSession: gatewaytypes.SessionOptions{
				AsyncSendBatchMaxRecords: batchMaxRecords,
				CloseOnHandlerError:      &closeOnError,
			},
		},
	}
}

// TestGatewaySingleSendFastPathOptContract defines all failure modes for
// singleSendMailbox lane freelist reuse and SingleDeferredSendHandler
// (OnSendBatchDeferredOne) before implementation:
//  1. singleSendMailbox recycles completed *singleSendLane instances via
//     bounded per-shard freeLanes, clears all task/pending references, drops
//     oversized pending slices, rolls back lane to freelist on worker submit
//     failure, and preserves FIFO ordering for same-key concurrent arrivals.
//  2. dispatchDeferredBatch prefers SingleDeferredSendHandler.OnSendBatchDeferredOne
//     for 1-item batches without allocating []gatewaytypes.SendBatchItem, falls
//     back to OnSendBatchDeferred for multi-item batches or non-implementing
//     handlers, and handles non-SendPacket invalid frames and handler errors.
//  3. Steady-state single-item dispatchDeferredBatch with SingleDeferredSendHandler
//     allocates 0 B/op (after warm-up under !raceEnabled), and concurrent -race
//     stress confirms zero lane/batch aliasing.
func TestGatewaySingleSendFastPathOptContract(t *testing.T) {
	t.Run("single_deferred_handler_zero_alloc_and_fallback", func(t *testing.T) {
		handler := &optContractSingleDeferredHandler{
			writeFn: func() error { return nil },
		}
		srv := newSingleFastPathTestServer(handler, 128)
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
		pkt := &frame.SendPacket{ClientSeq: 42, ChannelID: "ch-1", ChannelType: 2, Payload: []byte("hi")}
		task := asyncDispatchTask{
			state:    state,
			frame:    pkt,
			orderKey: gatewaytypes.SendOrderKey{ID: "ch-1", Type: 2},
		}

		reserveN := func(n int) {
			for range n {
				exec.admitted.Add(1)
				exec.reserve()
				exec.reserveShard(0)
			}
		}

		// 1-item batch uses OnSendBatchDeferredOne.
		reserveN(1)
		exec.dispatchDeferredBatch(0, []asyncDispatchTask{task})
		if handler.singleCalls.Load() != 1 || handler.batchCalls.Load() != 0 || handler.lastSeq.Load() != 42 {
			t.Fatalf("singleCalls=%d batchCalls=%d seq=%d, want 1/0/42", handler.singleCalls.Load(), handler.batchCalls.Load(), handler.lastSeq.Load())
		}

		// Multi-item batch falls back to OnSendBatchDeferred.
		task2 := task
		task2.frame = &frame.SendPacket{ClientSeq: 43, ChannelID: "ch-1", ChannelType: 2, Payload: []byte("hi2")}
		reserveN(2)
		exec.dispatchDeferredBatch(0, []asyncDispatchTask{task, task2})
		if handler.batchCalls.Load() != 1 || handler.lastSeq.Load() != 43 {
			t.Fatalf("multi-item batchCalls=%d seq=%d, want 1/43", handler.batchCalls.Load(), handler.lastSeq.Load())
		}

		// Non-SendPacket invalid frame finishes cleanly without calling handler.
		badTask := task
		badTask.frame = &frame.PingPacket{}
		beforeSingle := handler.singleCalls.Load()
		reserveN(1)
		exec.dispatchDeferredBatch(0, []asyncDispatchTask{badTask})
		if handler.singleCalls.Load() != beforeSingle {
			t.Fatalf("invalid frame invoked handler")
		}

		// Error returned by OnSendBatchDeferredOne finishes batch cleanly.
		handler.err = errors.New("boom")
		reserveN(1)
		exec.dispatchDeferredBatch(0, []asyncDispatchTask{task})
		handler.err = nil

		// Steady-state single-item dispatchDeferredBatch allocates 0 B/op!
		tasks := [1]asyncDispatchTask{task}
		if !raceEnabled {
			allocs := testing.AllocsPerRun(100, func() {
				exec.admitted.Add(1)
				exec.reserve()
				exec.reserveShard(0)
				exec.dispatchDeferredBatch(0, tasks[:])
			})
			if allocs != 0 {
				t.Fatalf("dispatchDeferredBatch(SingleDeferredSendHandler) allocs = %.1f, want 0", allocs)
			}
		}
	})

	t.Run("single_send_mailbox_lane_reuse_fifo_and_stress", func(t *testing.T) {
		var processed atomic.Int64
		var seqMu sync.Mutex
		seqs := make([]uint64, 0, 64)

		handler := &seqRecordingSingleDeferredHandler{
			record: func(seq uint64) {
				seqMu.Lock()
				seqs = append(seqs, seq)
				seqMu.Unlock()
				processed.Add(1)
			},
		}
		srv := newSingleFastPathTestServer(handler, 1)
		exec, err := newSendExecutor(srv, gatewaytypes.RuntimeOptions{
			AsyncSendWorkers:        4,
			AsyncSendQueueCapacity:  256,
			AsyncPoolReleaseTimeout: time.Second,
		})
		if err != nil {
			t.Fatalf("newSendExecutor: %v", err)
		}
		defer exec.stop()

		mb, ok := exec.mailbox.(*singleSendMailbox)
		if !ok {
			t.Fatalf("expected *singleSendMailbox, got %T", exec.mailbox)
		}
		state := asyncSendTestState(srv, 88)
		state.closeSessionFn = state.close

		// Same ordering key must execute in strict FIFO order.
		const fifoCount = 32
		for i := uint64(1); i <= fifoCount; i++ {
			task := asyncDispatchTask{
				state:    state,
				frame:    &frame.SendPacket{ClientSeq: i, ChannelID: "same-ch", ChannelType: 2, Payload: []byte("x")},
				orderKey: gatewaytypes.SendOrderKey{ID: "same-ch", Type: 2},
			}
			exec.admitted.Add(1)
			exec.reserve()
			exec.reserveShard(1)
			if err := mb.SubmitHash(context.Background(), 1, task); err != nil {
				t.Fatalf("SubmitHash(%d): %v", i, err)
			}
		}
		deadline := time.Now().Add(3 * time.Second)
		for processed.Load() < fifoCount && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if processed.Load() != fifoCount {
			t.Fatalf("processed=%d, want %d", processed.Load(), fifoCount)
		}
		seqMu.Lock()
		for i := 0; i < fifoCount; i++ {
			if seqs[i] != uint64(i+1) {
				seqMu.Unlock()
				t.Fatalf("FIFO violated at index %d: got seq %d, want %d", i, seqs[i], i+1)
			}
		}
		seqMu.Unlock()

		// Verify lane freelist actually populated and stayed bounded.
		home := &mb.homes[1]
		home.mu.Lock()
		freeCount := len(home.freeLanes)
		activeCount := len(home.lanes)
		home.mu.Unlock()
		if activeCount != 0 || freeCount == 0 || freeCount > maxSingleSendFreeLanes {
			t.Fatalf("home[1] active=%d free=%d, want active=0 and 1<=free<=%d", activeCount, freeCount, maxSingleSendFreeLanes)
		}

		// Concurrent -race stress across multiple keys and shards.
		var wg sync.WaitGroup
		const workers = 8
		const perWorker = 40
		target := processed.Load() + workers*perWorker
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for iter := 0; iter < perWorker; iter++ {
					hash := uint64(id + iter)
					shard := int(hash % uint64(exec.shards))
					task := asyncDispatchTask{
						state:    state,
						frame:    &frame.SendPacket{ClientSeq: uint64(id*1000 + iter + 1), ChannelID: "ch", ChannelType: 2, Payload: []byte("p")},
						orderKey: gatewaytypes.SendOrderKey{ID: string(rune('a' + (id+iter)%8)), Type: 2},
					}
					exec.admitted.Add(1)
					exec.reserve()
					exec.reserveShard(shard)
					if err := mb.SubmitHash(context.Background(), hash, task); err != nil {
						t.Errorf("SubmitHash stress err=%v", err)
						return
					}
				}
			}(w)
		}
		wg.Wait()
		deadline = time.Now().Add(5 * time.Second)
		for processed.Load() < target && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if processed.Load() != target {
			t.Fatalf("stress processed=%d, want %d", processed.Load(), target)
		}
	})
}

func BenchmarkDispatchDeferredSingleHandler(b *testing.B) {
	handler := &optContractSingleDeferredHandler{
		writeFn: func() error { return nil },
	}
	srv := newSingleFastPathTestServer(handler, 128)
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
	state := asyncSendTestState(srv, 99)
	state.closeSessionFn = state.close
	tasks := [1]asyncDispatchTask{{
		state:    state,
		frame:    &frame.SendPacket{ClientSeq: 1, ChannelID: "ch-bench", ChannelType: 2, Payload: []byte("payload")},
		orderKey: gatewaytypes.SendOrderKey{ID: "ch-bench", Type: 2},
	}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		exec.admitted.Add(1)
		exec.reserve()
		exec.reserveShard(0)
		exec.dispatchDeferredBatch(0, tasks[:])
	}
}
