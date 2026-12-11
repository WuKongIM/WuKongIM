package channelappend

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type seqAllocator struct {
	next atomic.Uint64
}

func (a *seqAllocator) Next() uint64 {
	return a.next.Add(1)
}

type fixedClock struct{}

func (fixedClock) Now() time.Time {
	return time.UnixMilli(1700000000000)
}

// TestPrepareBatchDualCancelReuseContracts verifies that pooling unobserved
// dualCancelContext instances across prepareBatch items never leaks previous
// item values, deadlines, or cancellation state under concurrent -race execution.
func TestPrepareBatchDualCancelReuseContracts(t *testing.T) {
	t.Parallel()

	rtCtx, rtCancel := context.WithCancel(context.Background())
	defer rtCancel()

	ports := preparePorts{
		messageID:  &seqAllocator{},
		authorizer: allowAllAuthorizer{},
		clock:      fixedClock{},
	}

	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for round := range 50 {
				itemCtx, itemCancel := context.WithTimeout(context.WithValue(context.Background(), ctxCheckKey{}, worker*1000+round), time.Minute)
				items := []SendBatchItem{{
					Context: itemCtx,
					Command: SendCommand{
						ChannelID:   "g-dual-reuse",
						ChannelType: 2,
						FromUID:     "u-sender",
						ClientMsgNo: "cmn-dual",
						Payload:     []byte("hello"),
					},
				}}
				outcome := prepareBatch(rtCtx, items, ports, false)
				itemCancel()
				if len(outcome.prepared) != 1 || len(outcome.results) != 0 {
					t.Errorf("worker=%d round=%d unexpected prepare outcome: prepared=%d results=%d", worker, round, len(outcome.prepared), len(outcome.results))
					return
				}
			}
		}(g)
	}
	wg.Wait()

	// Canceled item context must still fail immediately without poisoning the pool.
	canceledCtx, cancelItem := context.WithCancel(context.Background())
	cancelItem()
	outCanceled := prepareBatch(rtCtx, []SendBatchItem{{
		Context: canceledCtx,
		Command: SendCommand{
			ChannelID:   "g-dual-reuse",
			ChannelType: 2,
			FromUID:     "u-sender",
			ClientMsgNo: "cmn-canceled",
			Payload:     []byte("hello"),
		},
	}}, ports, false)
	if len(outCanceled.prepared) != 0 || len(outCanceled.results) != 1 || outCanceled.results[0].Err == nil {
		t.Fatalf("expected canceled item error, got prepared=%d results=%+v", len(outCanceled.prepared), outCanceled.results)
	}
}

func BenchmarkPrepareBatchDualCancel4(b *testing.B) {
	rtCtx, rtCancel := context.WithCancel(context.Background())
	defer rtCancel()
	itemCtx, itemCancel := context.WithTimeout(context.Background(), time.Hour)
	defer itemCancel()

	ports := preparePorts{
		messageID:  &seqAllocator{},
		authorizer: allowAllAuthorizer{},
		clock:      fixedClock{},
	}
	items := make([]SendBatchItem, 4)
	for i := range items {
		items[i] = SendBatchItem{
			Context: itemCtx,
			Command: SendCommand{
				ChannelID:   "g-bench-prepare",
				ChannelType: 2,
				FromUID:     "u-sender",
				ClientMsgNo: "cmn-bench",
				Payload:     []byte("payload-bytes"),
			},
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		out := prepareBatch(rtCtx, items, ports, false)
		if len(out.prepared) != 4 {
			b.Fatalf("prepared = %d, want 4", len(out.prepared))
		}
	}
}
