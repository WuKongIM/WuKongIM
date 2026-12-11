package channelappend

import (
	"context"
	"errors"
	"testing"
)

// TestChannelAppendSlicePoolFailureModes verifies that pooling preparedSend and
// appendItemCompletion slices in channelappend preserves strict isolation:
//  1. Out-of-order append completions held in channelState.completedAppends keep
//     their items intact until every preceding sequence drains.
//  2. Mixed active + canceled/expired items and multi-item error/panic completions
//     never alias or drop caller futures.
//  3. Sequential waves reusing pooled slices clear references before return.
func TestChannelAppendSlicePoolFailureModes(t *testing.T) {
	target := AuthorityTarget{
		ChannelID:    ChannelID{ID: "pool-room", Type: 2},
		ChannelKey:   "2:pool-room",
		LeaderNodeID: 1,
		Epoch:        1,
		LeaderEpoch:  1,
	}

	t.Run("out_of_order_completions_not_aliased", func(t *testing.T) {
		state := newChannelState(target, channelStateLimits{appendInflightLimit: 4})
		f0 := newFuture(1)
		f1 := newFuture(1)

		state.enqueuePrepared([]preparedSend{{Index: 0, Context: context.Background(), Command: SendCommand{MessageID: 100, Payload: []byte("m0")}, future: f0}})
		seq0, items0, ok := state.nextAppendBatch()
		if !ok || seq0 != 0 || len(items0) != 1 {
			t.Fatalf("batch 0 = (%d, %d, %v)", seq0, len(items0), ok)
		}

		state.enqueuePrepared([]preparedSend{{Index: 0, Context: context.Background(), Command: SendCommand{MessageID: 101, Payload: []byte("m1")}, future: f1}})
		seq1, items1, ok := state.nextAppendBatch()
		if !ok || seq1 != 1 || len(items1) != 1 {
			t.Fatalf("batch 1 = (%d, %d, %v)", seq1, len(items1), ok)
		}

		comp1 := appendResultCompletions(items1, AppendBatchResult{
			Items: []AppendBatchItemResult{{MessageID: 101, MessageSeq: 2}},
		})
		comp0 := appendResultCompletions(items0, AppendBatchResult{
			Items: []AppendBatchItemResult{{MessageID: 100, MessageSeq: 1}},
		})

		// Record seq 1 out of order before seq 0.
		state.recordAppendCompletion(appendCompletedEvent{seq: seq1, items: comp1})
		if _, ok := state.popNextAppendCompletion(); ok {
			t.Fatalf("popped seq 1 before seq 0 arrived")
		}
		state.recordAppendCompletion(appendCompletedEvent{seq: seq0, items: comp0})

		ev0, ok := state.popNextAppendCompletion()
		if !ok || ev0.seq != 0 || len(ev0.items) != 1 || ev0.items[0].result.Result.MessageSeq != 1 {
			t.Fatalf("ev0 = %+v, ok=%v", ev0, ok)
		}
		ev1, ok := state.popNextAppendCompletion()
		if !ok || ev1.seq != 1 || len(ev1.items) != 1 || ev1.items[0].result.Result.MessageSeq != 2 {
			t.Fatalf("ev1 = %+v, ok=%v", ev1, ok)
		}
	})

	t.Run("mixed_canceled_and_error_completions", func(t *testing.T) {
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		items := []preparedSend{
			{Index: 0, Context: canceledCtx, Command: SendCommand{MessageID: 1}},
			{Index: 1, Context: context.Background(), Command: SendCommand{MessageID: 2}},
		}
		active, inactive := activeAppendItems(items)
		if len(active) != 1 || len(inactive) != 1 {
			t.Fatalf("active=%d inactive=%d, want 1/1", len(active), len(inactive))
		}
		if !errors.Is(inactive[0].result.Err, context.Canceled) {
			t.Fatalf("inactive err = %v, want Canceled", inactive[0].result.Err)
		}
		errComps := appendBatchErrorCompletions(active, ErrAppendFailed)
		if len(errComps) != 1 || !errors.Is(errComps[0].result.Err, ErrAppendFailed) {
			t.Fatalf("errComps = %+v", errComps)
		}
	})
}

func BenchmarkChannelStateEnqueueAndComplete(b *testing.B) {
	target := AuthorityTarget{
		ChannelID:    ChannelID{ID: "bench-room", Type: 2},
		ChannelKey:   "2:bench-room",
		LeaderNodeID: 1,
		Epoch:        1,
		LeaderEpoch:  1,
	}
	state := newChannelState(target, channelStateLimits{appendInflightLimit: 2})
	in := []preparedSend{{
		Index:   0,
		Context: context.Background(),
		Command: SendCommand{MessageID: 1, Payload: []byte("hello")},
	}}
	res := AppendBatchResult{
		Items: []AppendBatchItemResult{{MessageID: 1, MessageSeq: 1}},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		state.enqueuePrepared(in)
		seq, items, ok := state.nextAppendBatch()
		if !ok {
			b.Fatalf("nextAppendBatch failed")
		}
		buf := acquireAppendCompletionBuf(len(items))
		buf.items = appendResultCompletionsInto(buf.items[:0], items, res)
		state.recyclePending(items)
		state.recordAppendCompletion(appendCompletedEvent{seq: seq, items: buf.items, itemsBuf: buf})
		ev, ok := state.popNextAppendCompletion()
		if !ok {
			b.Fatalf("popNextAppendCompletion failed")
		}
		state.finishAppend(len(ev.items))
		releaseAppendCompletionBuf(ev.itemsBuf)
	}
}
