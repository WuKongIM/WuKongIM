package gateway

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/usecase/message"
	coregateway "github.com/WuKongIM/WuKongIM/pkg/gateway"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

type inlineDeferredMessagesStub struct {
	result      message.SendBatchItemResult
	reject      error
	mode        string // "", "missing", "duplicate", "oob"
	hold        bool
	savedItems  []message.SendBatchItem
	savedEmit   func(int, message.SendBatchItemResult) error
	savedDone   func(error)
	submitCalls atomic.Int64
}

func (s *inlineDeferredMessagesStub) SubmitBatchEach(items []message.SendBatchItem, emit func(int, message.SendBatchItemResult) error, complete func(error)) error {
	s.submitCalls.Add(1)
	if s.reject != nil {
		return s.reject
	}
	if s.hold {
		s.savedItems = items
		s.savedEmit = emit
		s.savedDone = complete
		return nil
	}
	switch s.mode {
	case "missing":
		complete(nil)
	case "duplicate":
		_ = emit(0, s.result)
		complete(emit(0, s.result))
	case "oob":
		complete(emit(2, s.result))
	default:
		complete(emit(0, s.result))
	}
	return nil
}

func TestOnSendBatchDeferredSingleItemOptContract(t *testing.T) {
	// Failure mode 1: single-item precheck failures (unauthenticated & missing RequestContext)
	// bypass SubmitBatchEach and emit exact SENDACK reasons.
	t.Run("single_precheck_failures", func(t *testing.T) {
		for _, kind := range []string{"unauth", "missing_req_ctx"} {
			t.Run(kind, func(t *testing.T) {
				stub := &inlineDeferredMessagesStub{}
				var writes []frame.Frame
				sess := newTestSession(t, &writes)
				reqCtx := context.Background()
				if kind == "missing_req_ctx" {
					sess.SetValue(coregateway.SessionValueUID, "alice")
					reqCtx = nil
				}
				entry := New(Options{OwnerNodeID: 1}).WithDeferredSends(stub).(coregateway.DeferredSendBatchHandler)
				var pubWrite func() error
				var doneErr error
				var doneCalled bool
				items := []coregateway.SendBatchItem{{
					Context: coregateway.Context{Session: sess, RequestContext: reqCtx},
					Frame:   &frame.SendPacket{ClientMsgNo: "p1", ClientSeq: 5},
				}}
				if err := entry.OnSendBatchDeferred(items, func(i int, f func() error) error {
					if i != 0 {
						t.Fatalf("publish index = %d, want 0", i)
					}
					pubWrite = f
					return nil
				}, func(err error) {
					doneCalled = true
					doneErr = err
				}); err != nil {
					t.Fatalf("OnSendBatchDeferred: %v", err)
				}
				if stub.submitCalls.Load() != 0 || !doneCalled || doneErr != nil || pubWrite == nil {
					t.Fatalf("precheck mismatch: submits=%d done=%v err=%v write=%v", stub.submitCalls.Load(), doneCalled, doneErr, pubWrite != nil)
				}
				if err := pubWrite(); err != nil {
					t.Fatalf("pubWrite: %v", err)
				}
				ack := requireSendack(t, writes, 0)
				wantReason := mapReason(message.ReasonAuthFail)
				if kind == "missing_req_ctx" {
					wantReason = mapReason(message.ReasonSystemError)
				}
				if ack.ReasonCode != wantReason || ack.ClientMsgNo != "p1" || ack.ClientSeq != 5 {
					t.Fatalf("ack = %+v, want reason=%v", ack, wantReason)
				}
			})
		}
	})

	// Failure mode 2: malformed emissions (missing, duplicate, oob) and admission rejection.
	t.Run("malformed_emissions_and_rejection", func(t *testing.T) {
		for _, mode := range []string{"missing", "duplicate", "oob", "rejected", "publish_err"} {
			t.Run(mode, func(t *testing.T) {
				sentinel := errors.New("boom")
				stub := &inlineDeferredMessagesStub{mode: mode}
				if mode == "rejected" {
					stub.reject = sentinel
				}
				if mode == "publish_err" {
					stub.mode = ""
				}
				var writes []frame.Frame
				sess := newTestSession(t, &writes)
				sess.SetValue(coregateway.SessionValueUID, "alice")
				entry := New(Options{OwnerNodeID: 2}).WithDeferredSends(stub).(coregateway.DeferredSendBatchHandler)
				pubCalls := 0
				doneCalled := false
				var doneErr error
				err := entry.OnSendBatchDeferred([]coregateway.SendBatchItem{{
					Context: coregateway.Context{Session: sess, RequestContext: context.Background()},
					Frame:   &frame.SendPacket{ClientMsgNo: "m", ChannelID: "g1", ChannelType: frame.ChannelTypeGroup},
				}}, func(int, func() error) error {
					pubCalls++
					if mode == "publish_err" {
						return sentinel
					}
					return nil
				}, func(err error) {
					doneCalled = true
					doneErr = err
				})
				switch mode {
				case "rejected":
					if !errors.Is(err, sentinel) || doneCalled {
						t.Fatalf("rejected: err=%v doneCalled=%v", err, doneCalled)
					}
				case "publish_err":
					if err != nil || !doneCalled || !errors.Is(doneErr, sentinel) {
						t.Fatalf("publish_err: err=%v done=%v doneErr=%v", err, doneCalled, doneErr)
					}
				default:
					if err != nil || !doneCalled || !errors.Is(doneErr, ErrSendBatchResultCountMismatch) || pubCalls > 1 {
						t.Fatalf("%s: err=%v done=%v doneErr=%v pubCalls=%d", mode, err, doneCalled, doneErr, pubCalls)
					}
				}
			})
		}
	})

	// Failure mode 3: retained write callback outlives done(nil) AND another batch runs
	// on the same pools before the first write callback executes.
	t.Run("retained_write_isolated_across_pool_reuse", func(t *testing.T) {
		stub := &inlineDeferredMessagesStub{hold: true}
		var writes []frame.Frame
		var metas []session.OutboundMeta
		sess := newTestSessionWithMeta(t, &writes, &metas)
		sess.SetValue(coregateway.SessionValueUID, "alice")
		entry := New(Options{OwnerNodeID: 3, SendTimeout: time.Minute}).WithDeferredSends(stub).(coregateway.DeferredSendBatchHandler)

		var write1, write2 func() error
		if err := entry.OnSendBatchDeferred([]coregateway.SendBatchItem{{
			Context:    coregateway.Context{Session: sess, RequestContext: context.Background()},
			ReplyToken: "tok-1",
			Frame:      &frame.SendPacket{ClientMsgNo: "first", ClientSeq: 1, ChannelID: "g1", ChannelType: frame.ChannelTypeGroup},
		}}, func(_ int, f func() error) error { write1 = f; return nil }, func(error) {}); err != nil {
			t.Fatalf("first: %v", err)
		}
		// Ensure probe can inspect held item before complete runs.
		if len(stub.savedItems) != 1 || stub.savedItems[0].Command.ClientMsgNo != "first" {
			t.Fatalf("savedItems = %+v", stub.savedItems)
		}
		if err := stub.savedEmit(0, message.SendBatchItemResult{Result: message.SendResult{Reason: message.ReasonSuccess, MessageID: 11, MessageSeq: 21}}); err != nil {
			t.Fatalf("emit first: %v", err)
		}
		stub.savedDone(nil)

		// Run a second batch through the same pools while write1 is still held by core.
		stub.hold = false
		stub.result = message.SendBatchItemResult{Result: message.SendResult{Reason: message.ReasonSuccess, MessageID: 22, MessageSeq: 32}}
		if err := entry.OnSendBatchDeferred([]coregateway.SendBatchItem{{
			Context:    coregateway.Context{Session: sess, RequestContext: context.Background()},
			ReplyToken: "tok-2",
			Frame:      &frame.SendPacket{ClientMsgNo: "second", ClientSeq: 2, ChannelID: "g2", ChannelType: frame.ChannelTypeGroup},
		}}, func(_ int, f func() error) error { write2 = f; return nil }, func(error) {}); err != nil {
			t.Fatalf("second: %v", err)
		}
		if err := write2(); err != nil {
			t.Fatalf("write2: %v", err)
		}
		if err := write1(); err != nil {
			t.Fatalf("write1: %v", err)
		}
		ack2 := requireSendack(t, writes, 0)
		ack1 := requireSendack(t, writes, 1)
		if ack2.ClientMsgNo != "second" || ack2.MessageID != 22 || metas[0].ReplyToken != "tok-2" {
			t.Fatalf("ack2 mismatch: %+v meta=%+v", ack2, metas[0])
		}
		if ack1.ClientMsgNo != "first" || ack1.MessageID != 11 || metas[1].ReplyToken != "tok-1" {
			t.Fatalf("ack1 clobbered by pool reuse: %+v meta=%+v", ack1, metas[1])
		}
	})

	// Failure mode 4: multi-item prepareSendBatch skips precheck slices when all items are valid,
	// and still handles mixed precheck+valid batches cleanly.
	t.Run("prepare_send_batch_lazy_precheck_slices", func(t *testing.T) {
		var writes []frame.Frame
		authSess := newTestSession(t, &writes)
		authSess.SetValue(coregateway.SessionValueUID, "alice")
		anonSess := newTestSession(t, &writes)
		h := New(Options{OwnerNodeID: 1})

		validBatch, err := h.prepareSendBatch([]coregateway.SendBatchItem{
			{Context: coregateway.Context{Session: authSess, RequestContext: context.Background()}, Frame: &frame.SendPacket{ClientMsgNo: "v1"}},
			{Context: coregateway.Context{Session: authSess, RequestContext: context.Background()}, Frame: &frame.SendPacket{ClientMsgNo: "v2"}},
		})
		if err != nil {
			t.Fatalf("prepareSendBatch(valid): %v", err)
		}
		if validBatch.prechecked != nil || len(validBatch.validItems) != 2 {
			t.Fatalf("all-valid batch should keep prechecked nil, got prechecked=%v valid=%d", validBatch.prechecked != nil, len(validBatch.validItems))
		}

		mixedBatch, err := h.prepareSendBatch([]coregateway.SendBatchItem{
			{Context: coregateway.Context{Session: authSess, RequestContext: context.Background()}, Frame: &frame.SendPacket{ClientMsgNo: "v1"}},
			{Context: coregateway.Context{Session: anonSess, RequestContext: context.Background()}, Frame: &frame.SendPacket{ClientMsgNo: "bad"}},
		})
		if err != nil {
			t.Fatalf("prepareSendBatch(mixed): %v", err)
		}
		if len(mixedBatch.prechecked) != 2 || !mixedBatch.prechecked[1] || mixedBatch.precheckResults[1].Reason != message.ReasonAuthFail || len(mixedBatch.validItems) != 1 {
			t.Fatalf("mixed batch mismatch: prechecked=%v valid=%d", mixedBatch.prechecked, len(mixedBatch.validItems))
		}
	})

	// Failure mode 5: single-item OnSendBatchDeferred hot-path must allocate 0 objects
	// up through publish+done (excluding SendackPacket written inside write()).
	t.Run("hot_path_zero_alloc_before_write_sendack", func(t *testing.T) {
		stub := &inlineDeferredMessagesStub{
			result: message.SendBatchItemResult{Result: message.SendResult{Reason: message.ReasonSuccess, MessageID: 7, MessageSeq: 9}},
		}
		sess := session.New(session.Config{
			ID: 1,
			WriteFrameFn: func(frame.Frame, session.OutboundMeta) error {
				return nil
			},
		})
		sess.SetValue(coregateway.SessionValueUID, "alice")
		sess.SetValue(coregateway.SessionValueProtocolVersion, uint8(frame.LatestVersion))
		entry := New(Options{OwnerNodeID: 1, SendTimeout: time.Minute}).WithDeferredSends(stub).(coregateway.DeferredSendBatchHandler)

		items := [1]coregateway.SendBatchItem{{
			Context: coregateway.Context{Session: sess, RequestContext: context.Background()},
			Frame:   &frame.SendPacket{ClientMsgNo: "hot", ClientSeq: 1, ChannelID: "g1", ChannelType: frame.ChannelTypeGroup},
		}}
		var capturedWrite func() error
		publishFn := func(_ int, f func() error) error {
			capturedWrite = f
			return nil
		}
		doneFn := func(err error) {
			if err != nil {
				t.Fatalf("unexpected done err: %v", err)
			}
		}
		// Warm up pools once.
		for range 4 {
			if err := entry.OnSendBatchDeferred(items[:], publishFn, doneFn); err != nil {
				t.Fatalf("warmup: %v", err)
			}
			if err := capturedWrite(); err != nil {
				t.Fatalf("warmup write: %v", err)
			}
		}
		if !raceEnabled {
			allocs := testing.AllocsPerRun(200, func() {
				if err := entry.OnSendBatchDeferred(items[:], publishFn, doneFn); err != nil {
					t.Fatalf("OnSendBatchDeferred: %v", err)
				}
				// Execute write() so the pooled deferredSendackWriter returns to pool.
				if err := capturedWrite(); err != nil {
					t.Fatalf("write: %v", err)
				}
			})
			// Only &frame.SendackPacket{} inside writeSendack may allocate (<= 1 alloc/op, vs ~17 before).
			if allocs > 1 {
				t.Fatalf("OnSendBatchDeferred(1)+write allocs/op = %.1f, want <= 1", allocs)
			}
		}
	})

	// Failure mode 6: concurrent -race stress.
	t.Run("concurrent_race_stress", func(t *testing.T) {
		stub := &inlineDeferredMessagesStub{
			result: message.SendBatchItemResult{Result: message.SendResult{Reason: message.ReasonSuccess, MessageID: 1}},
		}
		sess := session.New(session.Config{
			ID:           2,
			WriteFrameFn: func(frame.Frame, session.OutboundMeta) error { return nil },
		})
		sess.SetValue(coregateway.SessionValueUID, "alice")
		entry := New(Options{OwnerNodeID: 1, SendTimeout: time.Minute}).WithDeferredSends(stub).(coregateway.DeferredSendBatchHandler)

		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				items := []coregateway.SendBatchItem{{
					Context: coregateway.Context{Session: sess, RequestContext: context.Background()},
					Frame:   &frame.SendPacket{ClientMsgNo: "c", ChannelID: "g", ChannelType: frame.ChannelTypeGroup},
				}}
				for i := 0; i < 50; i++ {
					var w func() error
					if err := entry.OnSendBatchDeferred(items, func(_ int, f func() error) error { w = f; return nil }, func(err error) {
						if err != nil {
							t.Errorf("concurrent done err: %v", err)
						}
					}); err != nil {
						t.Errorf("concurrent submit err: %v", err)
						return
					}
					if err := w(); err != nil {
						t.Errorf("concurrent write err: %v", err)
						return
					}
				}
			}()
		}
		wg.Wait()
	})
}

func BenchmarkOnSendBatchDeferredSingleItem(b *testing.B) {
	stub := &inlineDeferredMessagesStub{
		result: message.SendBatchItemResult{Result: message.SendResult{Reason: message.ReasonSuccess, MessageID: 7, MessageSeq: 9}},
	}
	sess := session.New(session.Config{
		ID:           1,
		WriteFrameFn: func(frame.Frame, session.OutboundMeta) error { return nil },
	})
	sess.SetValue(coregateway.SessionValueUID, "alice")
	sess.SetValue(coregateway.SessionValueProtocolVersion, uint8(frame.LatestVersion))
	entry := New(Options{OwnerNodeID: 1, SendTimeout: time.Minute}).WithDeferredSends(stub).(coregateway.DeferredSendBatchHandler)

	items := [1]coregateway.SendBatchItem{{
		Context: coregateway.Context{Session: sess, RequestContext: context.Background()},
		Frame:   &frame.SendPacket{ClientMsgNo: "bench", ClientSeq: 1, ChannelID: "g1", ChannelType: frame.ChannelTypeGroup},
	}}
	var w func() error
	publishFn := func(_ int, f func() error) error { w = f; return nil }
	doneFn := func(error) {}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := entry.OnSendBatchDeferred(items[:], publishFn, doneFn); err != nil {
			b.Fatal(err)
		}
		if err := w(); err != nil {
			b.Fatal(err)
		}
	}
}
