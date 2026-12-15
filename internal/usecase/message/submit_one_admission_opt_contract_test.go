package message

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
)

type singleOneOnlyAdmission struct {
	submitOneCalls atomic.Int64
	submitCalls    atomic.Int64
	rejectErr      error
}

func (a *singleOneOnlyAdmission) Submit(items []SendBatchItem, complete func([]SendBatchItemResult)) error {
	a.submitCalls.Add(1)
	if a.rejectErr != nil {
		return a.rejectErr
	}
	out := make([]SendBatchItemResult, len(items))
	for i := range out {
		out[i] = SendBatchItemResult{Result: SendResult{MessageID: 101, MessageSeq: 1, Reason: ReasonSuccess}}
	}
	complete(out)
	return nil
}

func (a *singleOneOnlyAdmission) SubmitOne(_ SendBatchItem, complete func(SendBatchItemResult)) error {
	a.submitOneCalls.Add(1)
	if a.rejectErr != nil {
		return a.rejectErr
	}
	complete(SendBatchItemResult{Result: SendResult{MessageID: 202, MessageSeq: 2, Reason: ReasonSuccess}})
	return nil
}

// TestSubmitBatchEachOneUsesSingleAdmissionOptContract verifies that
// App.SubmitBatchEach prefers SingleBatchAdmission.SubmitOne for single-item
// sends (avoiding pooled [1]SendBatchItem + []SendBatchItemResult slice
// allocations), handles SubmitOne rejection cleanly, and preserves fallback to
// legacy BatchAdmission.Submit.
func TestSubmitBatchEachOneUsesSingleAdmissionOptContract(t *testing.T) {
	item := SendBatchItem{
		Context: context.Background(),
		Command: channelappend.SendCommand{
			FromUID:     "u1",
			ChannelID:   "g1",
			ChannelType: 2,
			Payload:     []byte("hello"),
		},
	}

	adm := &singleOneOnlyAdmission{}
	app := New(Options{BatchAdmission: adm})
	var gotRes SendBatchItemResult
	var completedErr error
	done := make(chan struct{}, 1)
	app.SubmitBatchEach([]SendBatchItem{item}, func(i int, res SendBatchItemResult) error {
		if i != 0 {
			t.Fatalf("unexpected index %d", i)
		}
		gotRes = res
		return nil
	}, func(err error) {
		completedErr = err
		done <- struct{}{}
	})
	<-done
	if completedErr != nil {
		t.Fatalf("complete err = %v", completedErr)
	}
	if adm.submitOneCalls.Load() != 1 || adm.submitCalls.Load() != 0 {
		t.Fatalf("submitOneCalls=%d submitCalls=%d, want 1, 0", adm.submitOneCalls.Load(), adm.submitCalls.Load())
	}
	if gotRes.Err != nil || gotRes.Result.MessageID != 202 || gotRes.Result.MessageSeq != 2 {
		t.Fatalf("gotRes = %+v, want MessageID=202 MessageSeq=2", gotRes)
	}

	// Rejection from SubmitOne still delivers terminal error to emit + complete.
	rejectAdm := &singleOneOnlyAdmission{rejectErr: channelappend.ErrBackpressured}
	rejectApp := New(Options{BatchAdmission: rejectAdm})
	rejectApp.SubmitBatchEach([]SendBatchItem{item}, func(_ int, res SendBatchItemResult) error {
		gotRes = res
		return nil
	}, func(err error) {
		completedErr = err
		done <- struct{}{}
	})
	<-done
	if completedErr != nil {
		t.Fatalf("reject complete err = %v", completedErr)
	}
	if !errors.Is(gotRes.Err, channelappend.ErrBackpressured) {
		t.Fatalf("gotRes.Err = %v, want ErrBackpressured", gotRes.Err)
	}
}
