package gateway

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/usecase/message"
	coregateway "github.com/WuKongIM/WuKongIM/pkg/gateway"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

// TestWriteSendackPoolOptContract locks the pooling and safety contracts for
// writeSendack when gated on session.OutboundFrameReuseHint:
//  1. SynchronousFrameEncode: true reuses pooled *frame.SendackPacket with 0
//     allocs/op, preserves all fields, and clears stale fields on reuse/error.
//  2. SynchronousFrameEncode: false allocates an independent *frame.SendackPacket
//     per call so recording mocks that retain frame pointers see zero aliasing.
//  3. Deferred single-item send + writeSendack with SynchronousFrameEncode: true
//     reaches 0 allocs/op on warm steady state.
//  4. Concurrent writes under SynchronousFrameEncode: true pass cleanly under -race.
func TestWriteSendackPoolOptContract(t *testing.T) {
	t.Run("sync_encode_reuses_zero_allocs_and_clears_stale_fields", func(t *testing.T) {
		var got frame.SendackPacket
		var failNext bool
		sess := session.New(session.Config{
			ID:                     1,
			SynchronousFrameEncode: true,
			WriteFrameFn: func(f frame.Frame, _ session.OutboundMeta) error {
				ack, ok := f.(*frame.SendackPacket)
				if !ok {
					t.Fatalf("expected *frame.SendackPacket, got %T", f)
				}
				got = *ack
				if failNext {
					return errors.New("write failed")
				}
				return nil
			},
		})
		ctx := &coregateway.Context{Session: sess, RequestContext: context.Background()}

		// Write full fields, then error write, then nil-pkt write -> stale ClientSeq/ClientMsgNo must be zeroed.
		if err := writeSendack(ctx, &frame.SendPacket{ClientSeq: 99, ClientMsgNo: "cmn-99"}, message.SendResult{
			MessageID:  1234,
			MessageSeq: 56,
			Reason:     message.ReasonSuccess,
		}); err != nil {
			t.Fatalf("first writeSendack: %v", err)
		}
		if got.MessageID != 1234 || got.MessageSeq != 56 || got.ClientSeq != 99 || got.ClientMsgNo != "cmn-99" || got.ReasonCode != frame.ReasonSuccess {
			t.Fatalf("first got = %+v", got)
		}

		failNext = true
		if err := writeSendack(ctx, &frame.SendPacket{ClientSeq: 77, ClientMsgNo: "cmn-err"}, message.SendResult{
			MessageID:  5,
			MessageSeq: 6,
			Reason:     message.ReasonSystemError,
		}); err == nil {
			t.Fatal("expected error from failing WriteFrameFn")
		}
		failNext = false

		if err := writeSendack(ctx, nil, message.SendResult{
			MessageID:  88,
			MessageSeq: 9,
			Reason:     message.ReasonSuccess,
		}); err != nil {
			t.Fatalf("nil-pkt writeSendack: %v", err)
		}
		if got.MessageID != 88 || got.MessageSeq != 9 || got.ClientSeq != 0 || got.ClientMsgNo != "" || got.ReasonCode != frame.ReasonSuccess {
			t.Fatalf("stale fields leaked into nil-pkt write: %+v", got)
		}

		pkt := &frame.SendPacket{ClientSeq: 1, ClientMsgNo: "hot"}
		res := message.SendResult{MessageID: 10, MessageSeq: 20, Reason: message.ReasonSuccess}
		if !raceEnabled {
			allocs := testing.AllocsPerRun(200, func() {
				if err := writeSendack(ctx, pkt, res); err != nil {
					t.Fatalf("writeSendack: %v", err)
				}
			})
			if allocs != 0 {
				t.Fatalf("writeSendack(SynchronousFrameEncode=true) allocs/op = %.1f, want 0", allocs)
			}
		}
	})

	t.Run("non_sync_encode_retains_distinct_packets", func(t *testing.T) {
		var recorded []*frame.SendackPacket
		sess := session.New(session.Config{
			ID:                     2,
			SynchronousFrameEncode: false,
			WriteFrameFn: func(f frame.Frame, _ session.OutboundMeta) error {
				recorded = append(recorded, f.(*frame.SendackPacket))
				return nil
			},
		})
		ctx := &coregateway.Context{Session: sess, RequestContext: context.Background()}

		for i := 1; i <= 3; i++ {
			if err := writeSendack(ctx, &frame.SendPacket{
				ClientSeq:   uint64(i),
				ClientMsgNo: fmt.Sprintf("m-%d", i),
			}, message.SendResult{
				MessageID:  uint64(100 + i),
				MessageSeq: uint64(i),
				Reason:     message.ReasonSuccess,
			}); err != nil {
				t.Fatalf("writeSendack(%d): %v", i, err)
			}
		}
		if len(recorded) != 3 {
			t.Fatalf("recorded = %d, want 3", len(recorded))
		}
		for i, ack := range recorded {
			want := i + 1
			if ack.MessageID != int64(100+want) || ack.ClientSeq != uint64(want) || ack.ClientMsgNo != fmt.Sprintf("m-%d", want) {
				t.Fatalf("recorded[%d] mutated or aliased: %+v", i, ack)
			}
		}
	})

	t.Run("deferred_single_send_with_sync_encode_zero_allocs", func(t *testing.T) {
		stub := &inlineDeferredMessagesStub{
			result: message.SendBatchItemResult{Result: message.SendResult{Reason: message.ReasonSuccess, MessageID: 7, MessageSeq: 1}},
		}
		sess := session.New(session.Config{
			ID:                     3,
			SynchronousFrameEncode: true,
			WriteFrameFn:           func(frame.Frame, session.OutboundMeta) error { return nil },
		})
		sess.SetValue(coregateway.SessionValueUID, "alice")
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
				if err := capturedWrite(); err != nil {
					t.Fatalf("write: %v", err)
				}
			})
			if allocs != 0 {
				t.Fatalf("OnSendBatchDeferred(1)+write(sync encode) allocs/op = %.1f, want 0", allocs)
			}
		}
	})

	t.Run("concurrent_race_stress", func(t *testing.T) {
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				var observed frame.SendackPacket
				sess := session.New(session.Config{
					ID:                     uint64(100 + id),
					SynchronousFrameEncode: true,
					WriteFrameFn: func(f frame.Frame, _ session.OutboundMeta) error {
						observed = *(f.(*frame.SendackPacket))
						return nil
					},
				})
				ctx := &coregateway.Context{Session: sess, RequestContext: context.Background()}
				for i := 0; i < 64; i++ {
					seq := uint64(id*1000 + i)
					if err := writeSendack(ctx, &frame.SendPacket{ClientSeq: seq, ClientMsgNo: "c"}, message.SendResult{
						MessageID:  seq,
						MessageSeq: seq,
						Reason:     message.ReasonSuccess,
					}); err != nil {
						t.Errorf("writeSendack: %v", err)
						return
					}
					if observed.ClientSeq != seq || observed.MessageID != int64(seq) {
						t.Errorf("observed mismatch: got %+v, want seq=%d", observed, seq)
						return
					}
				}
			}(g)
		}
		wg.Wait()
	})
}
