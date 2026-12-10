package reactor

import (
	"context"
	"sync"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/transport"
)

// Result is the synchronous facade completion payload.
type Result struct {
	Append          ch.AppendResult
	AppendBatch     ch.AppendBatchResult
	LookupMessage   ch.Message
	LookupFound     bool
	MQTTSource      ch.MQTTSourceSnapshot
	MQTTSourceFound bool
	MQTTReplay      ch.MQTTReplayPage
	MQTTAnchor      ch.MQTTReplayAnchorProof
	MQTTRetirement  ch.MQTTReplayRetirementProof
	MQTTPlan        ch.MQTTReplayPlan
	WillReceipt     ch.WillReceiptResult
	Pull            transport.PullResponse
	RuntimeSnapshot ch.RuntimeReactorSnapshot
	// RuntimeActivationRejectedTotal carries reactor-local rejection counts for node snapshots.
	RuntimeActivationRejectedTotal uint64
	RuntimeProbe                   ch.RuntimeProbeResult
	DrainChannel                   ch.DrainChannelResult
	RuntimeEvict                   ch.RuntimeEvictResult
	RetentionView                  ch.RetentionView
	RetentionApply                 ch.RetentionApplyResult
	Err                            error
}

// Future lets synchronous callers wait for reactor completion.
// Hot append, pull, and error completions store directly in compact fields so
// creating a future does not allocate the full multi-operation Result payload.
type Future struct {
	once        sync.Once
	done        chan struct{}
	mu          sync.Mutex
	appendBatch ch.AppendBatchResult
	err         error
	pull        *transport.PullResponse
	other       *Result
	// beforeComplete is an unexported test hook used to observe ordering before publish.
	beforeComplete func(Result)
}

// NewFuture creates an incomplete future.
func NewFuture() *Future {
	return &Future{done: make(chan struct{})}
}

// Complete publishes the first result and ignores later completions.
func (f *Future) Complete(result Result) {
	if f == nil {
		return
	}
	f.once.Do(func() {
		if f.beforeComplete != nil {
			f.beforeComplete(result)
		}
		copied := result
		f.mu.Lock()
		f.other = &copied
		f.mu.Unlock()
		close(f.done)
	})
}

// CompleteAppendBatch publishes an append-batch completion without allocating
// the full Result struct on the heap.
func (f *Future) CompleteAppendBatch(batch ch.AppendBatchResult, err error) {
	if f == nil {
		return
	}
	f.once.Do(func() {
		if f.beforeComplete != nil {
			f.beforeComplete(Result{AppendBatch: batch, Err: err})
		}
		f.mu.Lock()
		f.appendBatch = batch
		f.err = err
		f.mu.Unlock()
		close(f.done)
	})
}

// CompletePull publishes a leader pull response without allocating the full
// multi-operation Result struct on the heap.
func (f *Future) CompletePull(resp transport.PullResponse) {
	if f == nil {
		return
	}
	f.once.Do(func() {
		if f.beforeComplete != nil {
			f.beforeComplete(Result{Pull: resp})
		}
		copied := resp
		f.mu.Lock()
		f.pull = &copied
		f.mu.Unlock()
		close(f.done)
	})
}

// CompleteErr publishes an error-only (or empty nil-error) completion without
// allocating the full Result struct on the heap.
func (f *Future) CompleteErr(err error) {
	if f == nil {
		return
	}
	f.once.Do(func() {
		if f.beforeComplete != nil {
			f.beforeComplete(Result{Err: err})
		}
		f.mu.Lock()
		f.err = err
		f.mu.Unlock()
		close(f.done)
	})
}

// Done is closed when the future has a result.
func (f *Future) Done() <-chan struct{} {
	if f == nil {
		return nil
	}
	return f.done
}

// Result returns the completed result. Callers should wait for Done or Await first.
func (f *Future) Result() Result {
	if f == nil {
		return Result{Err: ch.ErrClosed}
	}
	f.mu.Lock()
	other := f.other
	pull := f.pull
	appendBatch := f.appendBatch
	err := f.err
	f.mu.Unlock()
	if other != nil {
		return *other
	}
	if pull != nil {
		return Result{Pull: *pull, Err: err}
	}
	return Result{AppendBatch: appendBatch, Err: err}
}

// AppendBatchResult returns only the append-batch completion fields without
// copying the full multi-operation Result struct.
func (f *Future) AppendBatchResult() (ch.AppendBatchResult, error) {
	if f == nil {
		return ch.AppendBatchResult{}, ch.ErrClosed
	}
	f.mu.Lock()
	other := f.other
	appendBatch := f.appendBatch
	err := f.err
	f.mu.Unlock()
	if other != nil {
		return other.AppendBatch, other.Err
	}
	return appendBatch, err
}

// Await waits for completion or context cancellation.
func (f *Future) Await(ctx context.Context) (Result, error) {
	if f == nil {
		return Result{}, ch.ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-f.done:
		result := f.Result()
		return result, result.Err
	default:
	}
	select {
	case <-f.done:
		result := f.Result()
		return result, result.Err
	case <-ctx.Done():
		select {
		case <-f.done:
			result := f.Result()
			return result, result.Err
		default:
		}
		return Result{}, ctx.Err()
	}
}
