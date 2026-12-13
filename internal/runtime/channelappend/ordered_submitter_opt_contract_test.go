package channelappend

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type zeroAllocOrderedBatchSender struct {
	mu      sync.Mutex
	seen    []string
	record  bool
	oneRes  [1]SendBatchItemResult
	multiFn func([]SendBatchItem) []SendBatchItemResult
}

func (s *zeroAllocOrderedBatchSender) SendBatch(items []SendBatchItem) []SendBatchItemResult {
	if s.multiFn != nil {
		return s.multiFn(items)
	}
	if s.record {
		s.mu.Lock()
		for _, item := range items {
			s.seen = append(s.seen, item.Command.ClientMsgNo)
		}
		s.mu.Unlock()
	}
	if len(items) == 1 {
		return s.oneRes[:]
	}
	out := make([]SendBatchItemResult, len(items))
	for i := range out {
		out[i] = SendBatchItemResult{Result: SendResult{Reason: ReasonSuccess, MessageID: uint64(i + 1)}}
	}
	return out
}

func TestOrderedSubmitterSingleItemPoolReuseAndFailureModes(t *testing.T) {
	// Failure mode 1: steady-state 1-item Submit must reuse job/items/links/lane with 0 allocs.
	sender := &zeroAllocOrderedBatchSender{
		oneRes: [1]SendBatchItemResult{{Result: SendResult{Reason: ReasonSuccess, MessageID: 1}}},
	}
	s, err := NewOrderedSubmitter(OrderedSubmitterOptions{
		Workers:         1,
		Capacity:        64,
		PayloadCapacity: 64 * 1024,
	}, sender)
	if err != nil {
		t.Fatalf("NewOrderedSubmitter: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := s.Close(ctx); err != nil {
			t.Fatalf("Close: %v", err)
		}
	}()

	doneCh := make(chan struct{}, 1)
	cb := func([]SendBatchItemResult) { doneCh <- struct{}{} }
	item := SendBatchItem{
		Context: context.Background(),
		Command: SendCommand{
			FromUID:     "u1",
			ChannelID:   "g-hot",
			ChannelType: 2,
			ClientMsgNo: "m1",
			Payload:     []byte("hi"),
		},
	}
	itemsBuf := [1]SendBatchItem{item}

	// Warm up job/lane freelists.
	for range 8 {
		if err := s.Submit(itemsBuf[:], cb); err != nil {
			t.Fatalf("warmup Submit: %v", err)
		}
		<-doneCh
	}

	if !raceEnabled {
		allocs := testing.AllocsPerRun(200, func() {
			if err := s.Submit(itemsBuf[:], cb); err != nil {
				t.Fatalf("Submit: %v", err)
			}
			<-doneCh
		})
		if allocs != 0 {
			t.Fatalf("OrderedSubmitter.Submit(1) allocs/op = %.1f, want 0", allocs)
		}
	}

	// Failure mode 2: mutating caller items & MessageScopedUIDs after Submit must not affect routed copy.
	capturedUIDs := make(chan string, 1)
	capturedMsgNo := make(chan string, 1)
	release := make(chan struct{})
	isoSender := &zeroAllocOrderedBatchSender{
		multiFn: func(items []SendBatchItem) []SendBatchItemResult {
			if items[0].Command.ClientMsgNo == "blocker" {
				<-release
			} else {
				capturedMsgNo <- items[0].Command.ClientMsgNo
				if len(items[0].Command.MessageScopedUIDs) > 0 {
					capturedUIDs <- items[0].Command.MessageScopedUIDs[0]
				}
			}
			return make([]SendBatchItemResult, len(items))
		},
	}
	iso, err := NewOrderedSubmitter(OrderedSubmitterOptions{Workers: 1, Capacity: 8, PayloadCapacity: 4096}, isoSender)
	if err != nil {
		t.Fatalf("NewOrderedSubmitter(iso): %v", err)
	}
	blocker := item
	blocker.Command.ClientMsgNo = "blocker"
	if err := iso.Submit([]SendBatchItem{blocker}, func([]SendBatchItemResult) {}); err != nil {
		t.Fatalf("Submit blocker: %v", err)
	}
	scoped := []string{"target-a"}
	mutable := []SendBatchItem{{
		Context: context.Background(),
		Command: SendCommand{
			FromUID:           "u1",
			ChannelID:         "g-hot",
			ChannelType:       2,
			ClientMsgNo:       "orig-msg",
			MessageScopedUIDs: scoped,
			Payload:           []byte("x"),
		},
	}}
	if err := iso.Submit(mutable, func([]SendBatchItemResult) {}); err != nil {
		t.Fatalf("Submit mutable: %v", err)
	}
	mutable[0].Command.ClientMsgNo = "corrupted"
	scoped[0] = "corrupted-uid"
	close(release)
	if got := <-capturedMsgNo; got != "orig-msg" {
		t.Fatalf("routed ClientMsgNo = %q, want orig-msg", got)
	}
	if got := <-capturedUIDs; got != "target-a" {
		t.Fatalf("routed MessageScopedUIDs[0] = %q, want target-a", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := iso.Close(ctx); err != nil {
		t.Fatalf("iso.Close: %v", err)
	}
	if err := iso.Submit(itemsBuf[:], cb); !errors.Is(err, ErrRouteNotReady) {
		t.Fatalf("Submit after Close = %v, want ErrRouteNotReady", err)
	}

	// Failure mode 3: multi-item batches (<=8 linear dedup and >8 map dedup) with duplicate channels + concurrent stress.
	multiSender := &zeroAllocOrderedBatchSender{
		oneRes: [1]SendBatchItemResult{{Result: SendResult{Reason: ReasonSuccess, MessageID: 1}}},
	}
	multi, err := NewOrderedSubmitter(OrderedSubmitterOptions{Workers: 4, Capacity: 256, PayloadCapacity: 256 * 1024}, multiSender)
	if err != nil {
		t.Fatalf("NewOrderedSubmitter(multi): %v", err)
	}
	var wg sync.WaitGroup
	var completed atomic.Int64
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(gid int) {
			defer wg.Done()
			for _, size := range []int{1, 4, 12} {
				batch := make([]SendBatchItem, size)
				for i := range batch {
					batch[i] = SendBatchItem{
						Context: context.Background(),
						Command: SendCommand{
							FromUID:     "u",
							ChannelID:   "ch-" + strconv.Itoa((gid+i)%5),
							ChannelType: 2,
							ClientMsgNo: "m-" + strconv.Itoa(gid) + "-" + strconv.Itoa(i),
							Payload:     []byte("p"),
						},
					}
				}
				done := make(chan struct{})
				if err := multi.Submit(batch, func(res []SendBatchItemResult) {
					if len(res) != size {
						t.Errorf("result count = %d, want %d", len(res), size)
					}
					completed.Add(int64(len(res)))
					close(done)
				}); err != nil {
					t.Errorf("Submit(size=%d): %v", size, err)
					return
				}
				<-done
			}
		}(g)
	}
	wg.Wait()
	if err := multi.Close(ctx); err != nil {
		t.Fatalf("multi.Close: %v", err)
	}
	if got, want := completed.Load(), int64(8*(1+4+12)); got != want {
		t.Fatalf("completed = %d, want %d", got, want)
	}
}

func BenchmarkOrderedSubmitterSingleItem(b *testing.B) {
	sender := &zeroAllocOrderedBatchSender{
		oneRes: [1]SendBatchItemResult{{Result: SendResult{Reason: ReasonSuccess, MessageID: 1}}},
	}
	s, err := NewOrderedSubmitter(OrderedSubmitterOptions{
		Workers:         1,
		Capacity:        64,
		PayloadCapacity: 64 * 1024,
	}, sender)
	if err != nil {
		b.Fatalf("NewOrderedSubmitter: %v", err)
	}
	defer func() {
		_ = s.Close(context.Background())
	}()

	doneCh := make(chan struct{}, 1)
	cb := func([]SendBatchItemResult) { doneCh <- struct{}{} }
	itemsBuf := [1]SendBatchItem{{
		Context: context.Background(),
		Command: SendCommand{
			FromUID:     "u1",
			ChannelID:   "g-bench",
			ChannelType: 2,
			ClientMsgNo: "m-bench",
			Payload:     []byte("hello"),
		},
	}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := s.Submit(itemsBuf[:], cb); err != nil {
			b.Fatal(err)
		}
		<-doneCh
	}
}
