package reactor

import (
	"context"
	"sync"
	"sync/atomic"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/transport"
)

var closedFutureDone = func() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}()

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

type localTimerCancelNotifyContext interface {
	InstallLocalTimerNotify(notify func()) (parentDone <-chan struct{}, installed bool, alreadyDone bool)
	DetachLocalTimerNotify()
}

type cancelNotifyContext interface {
	InstallCancelNotify(notify func()) (installed bool, alreadyDone bool)
	DetachCancelNotify()
}

// Future lets synchronous callers wait for reactor completion.
// Hot append, pull, and error completions store directly in compact fields so
// creating a future does not allocate the full multi-operation Result payload.
// Pooled single-waiter futures (from Group.AcquireFuture) reuse a buffered
// notify channel and only materialize Done() if explicitly observed.
type Future struct {
	completed atomic.Uint32
	// notify is a cap-1 channel owned by pooled single-waiter futures.
	notify chan struct{}
	// cancelWake and cancelWakeFn let pooled single-waiter futures observe
	// cancelNotify contexts without materializing a per-call ctx.Done() channel.
	cancelWake   chan struct{}
	cancelWakeFn func()
	mu           sync.Mutex
	// done is closed on completion for NewFuture() or lazily materialized when
	// Done() is called on a pooled future (which opts it out of recycling).
	done                chan struct{}
	published           bool
	doneUsed            bool
	appendBatch         ch.AppendBatchResult
	inlineAppendItem    [1]ch.AppendBatchItemResult
	hasInlineAppendItem bool
	err                 error
	pull                *transport.PullResponse
	other               *Result
	// beforeComplete is an unexported test hook used to observe ordering before publish.
	beforeComplete func(Result)
}

// NewFuture creates an incomplete future.
func NewFuture() *Future {
	return &Future{done: make(chan struct{}), doneUsed: true}
}

func newPooledFuture() *Future {
	cancelWake := make(chan struct{}, 1)
	return &Future{
		notify:     make(chan struct{}, 1),
		cancelWake: cancelWake,
		cancelWakeFn: func() {
			select {
			case cancelWake <- struct{}{}:
			default:
			}
		},
	}
}

func (f *Future) publishLocked() {
	f.published = true
	done := f.done
	f.mu.Unlock()
	if done != nil {
		close(done)
	}
	if f.notify != nil {
		select {
		case f.notify <- struct{}{}:
		default:
		}
	}
}

// Complete publishes the first result and ignores later completions.
func (f *Future) Complete(result Result) {
	if f == nil || !f.completed.CompareAndSwap(0, 1) {
		return
	}
	if f.beforeComplete != nil {
		f.beforeComplete(result)
	}
	copied := result
	f.mu.Lock()
	f.other = &copied
	f.publishLocked()
}

// CompleteAppendBatch publishes an append-batch completion without allocating
// the full Result struct on the heap.
func (f *Future) CompleteAppendBatch(batch ch.AppendBatchResult, err error) {
	if f == nil || !f.completed.CompareAndSwap(0, 1) {
		return
	}
	if f.beforeComplete != nil {
		f.beforeComplete(Result{AppendBatch: batch, Err: err})
	}
	f.mu.Lock()
	f.appendBatch = batch
	f.err = err
	f.publishLocked()
}

// CompleteAppendItem publishes a single-item append completion inline inside
// the Future without allocating a 1-element AppendBatchItemResult slice.
func (f *Future) CompleteAppendItem(item ch.AppendBatchItemResult, err error) {
	if f == nil || !f.completed.CompareAndSwap(0, 1) {
		return
	}
	if f.beforeComplete != nil {
		f.beforeComplete(Result{AppendBatch: ch.AppendBatchResult{Items: []ch.AppendBatchItemResult{item}}, Err: err})
	}
	f.mu.Lock()
	f.inlineAppendItem[0] = item
	f.hasInlineAppendItem = true
	f.err = err
	f.publishLocked()
}

// CompletePull publishes a leader pull response without allocating the full
// multi-operation Result struct on the heap.
func (f *Future) CompletePull(resp transport.PullResponse) {
	if f == nil || !f.completed.CompareAndSwap(0, 1) {
		return
	}
	if f.beforeComplete != nil {
		f.beforeComplete(Result{Pull: resp})
	}
	copied := resp
	f.mu.Lock()
	f.pull = &copied
	f.publishLocked()
}

// CompleteErr publishes an error-only (or empty nil-error) completion without
// allocating the full Result struct on the heap.
func (f *Future) CompleteErr(err error) {
	if f == nil || !f.completed.CompareAndSwap(0, 1) {
		return
	}
	if f.beforeComplete != nil {
		f.beforeComplete(Result{Err: err})
	}
	f.mu.Lock()
	f.err = err
	f.publishLocked()
}

// Done is closed when the future has a result.
func (f *Future) Done() <-chan struct{} {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	f.doneUsed = true
	if f.done != nil {
		ch := f.done
		f.mu.Unlock()
		return ch
	}
	if f.published {
		f.mu.Unlock()
		return closedFutureDone
	}
	ch := make(chan struct{})
	f.done = ch
	f.mu.Unlock()
	return ch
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
	hasInline := f.hasInlineAppendItem
	inlineItem := f.inlineAppendItem[0]
	err := f.err
	f.mu.Unlock()
	if other != nil {
		return *other
	}
	if pull != nil {
		return Result{Pull: *pull, Err: err}
	}
	if hasInline {
		return Result{AppendBatch: ch.AppendBatchResult{Items: []ch.AppendBatchItemResult{inlineItem}}, Err: err}
	}
	return Result{AppendBatch: appendBatch, Err: err}
}

// AppendBatchResult returns only the append-batch completion fields without
// copying the full multi-operation Result struct.
func (f *Future) AppendBatchResult() (ch.AppendBatchResult, error) {
	return f.appendBatchResultInto(nil)
}

func (f *Future) appendBatchResultInto(dst []ch.AppendBatchItemResult) (ch.AppendBatchResult, error) {
	if f == nil {
		return ch.AppendBatchResult{}, ch.ErrClosed
	}
	f.mu.Lock()
	other := f.other
	appendBatch := f.appendBatch
	hasInline := f.hasInlineAppendItem
	inlineItem := f.inlineAppendItem[0]
	err := f.err
	f.mu.Unlock()
	if other != nil {
		return other.AppendBatch, other.Err
	}
	if hasInline {
		items := append(dst[:0], inlineItem)
		return ch.AppendBatchResult{Items: items}, err
	}
	return appendBatch, err
}

// Await waits for completion or context cancellation.
func (f *Future) Await(ctx context.Context) (Result, error) {
	result, err, _ := f.AwaitStatus(ctx)
	return result, err
}

// AwaitStatus waits for completion or context cancellation, reporting whether the
// future itself completed (safe for pooled single-waiter release) versus being
// abandoned due to caller context cancellation.
func (f *Future) AwaitStatus(ctx context.Context) (Result, error, bool) {
	if f == nil {
		return Result{}, ch.ErrClosed, true
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if f.notify != nil {
		select {
		case <-f.notify:
			result := f.Result()
			return result, result.Err, true
		default:
		}
		if f.cancelWake != nil && f.cancelWakeFn != nil {
			if lcn, ok := ctx.(localTimerCancelNotifyContext); ok {
				parentDone, installed, alreadyDone := lcn.InstallLocalTimerNotify(f.cancelWakeFn)
				if alreadyDone {
					select {
					case <-f.notify:
						result := f.Result()
						return result, result.Err, true
					default:
					}
					return Result{}, ctx.Err(), false
				}
				if installed {
					select {
					case <-f.notify:
						lcn.DetachLocalTimerNotify()
						select {
						case <-f.cancelWake:
						default:
						}
						result := f.Result()
						return result, result.Err, true
					case <-f.cancelWake:
						lcn.DetachLocalTimerNotify()
						select {
						case <-f.notify:
							result := f.Result()
							return result, result.Err, true
						default:
						}
						return Result{}, ctx.Err(), false
					case <-parentDone:
						lcn.DetachLocalTimerNotify()
						select {
						case <-f.cancelWake:
						default:
						}
						select {
						case <-f.notify:
							result := f.Result()
							return result, result.Err, true
						default:
						}
						return Result{}, ctx.Err(), false
					}
				}
			} else if cn, ok := ctx.(cancelNotifyContext); ok {
				installed, alreadyDone := cn.InstallCancelNotify(f.cancelWakeFn)
				if alreadyDone {
					select {
					case <-f.notify:
						result := f.Result()
						return result, result.Err, true
					default:
					}
					return Result{}, ctx.Err(), false
				}
				if installed {
					select {
					case <-f.notify:
						cn.DetachCancelNotify()
						select {
						case <-f.cancelWake:
						default:
						}
						result := f.Result()
						return result, result.Err, true
					case <-f.cancelWake:
						cn.DetachCancelNotify()
						select {
						case <-f.notify:
							result := f.Result()
							return result, result.Err, true
						default:
						}
						return Result{}, ctx.Err(), false
					}
				}
			}
		}
		select {
		case <-f.notify:
			result := f.Result()
			return result, result.Err, true
		case <-ctx.Done():
			select {
			case <-f.notify:
				result := f.Result()
				return result, result.Err, true
			default:
			}
			return Result{}, ctx.Err(), false
		}
	}
	done := f.Done()
	select {
	case <-done:
		result := f.Result()
		return result, result.Err, true
	default:
	}
	select {
	case <-done:
		result := f.Result()
		return result, result.Err, true
	case <-ctx.Done():
		select {
		case <-done:
			result := f.Result()
			return result, result.Err, true
		default:
		}
		return Result{}, ctx.Err(), false
	}
}

// AwaitAppendBatch waits for an append-batch completion without copying the
// full multi-operation Result struct or materializing a lazy Done() channel on
// pooled single-waiter futures.
func (f *Future) AwaitAppendBatch(ctx context.Context) (ch.AppendBatchResult, error, bool) {
	return f.AwaitAppendBatchInto(ctx, nil)
}

// AwaitAppendBatchInto behaves identically to AwaitAppendBatch while writing
// inline single-item completions into dst when capacity permits.
func (f *Future) AwaitAppendBatchInto(ctx context.Context, dst []ch.AppendBatchItemResult) (ch.AppendBatchResult, error, bool) {
	if f == nil {
		return ch.AppendBatchResult{}, ch.ErrClosed, true
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if f.notify != nil {
		select {
		case <-f.notify:
			res, err := f.appendBatchResultInto(dst)
			return res, err, true
		default:
		}
		if f.cancelWake != nil && f.cancelWakeFn != nil {
			if lcn, ok := ctx.(localTimerCancelNotifyContext); ok {
				parentDone, installed, alreadyDone := lcn.InstallLocalTimerNotify(f.cancelWakeFn)
				if alreadyDone {
					select {
					case <-f.notify:
						res, err := f.appendBatchResultInto(dst)
						return res, err, true
					default:
					}
					return ch.AppendBatchResult{}, ctx.Err(), false
				}
				if installed {
					select {
					case <-f.notify:
						lcn.DetachLocalTimerNotify()
						select {
						case <-f.cancelWake:
						default:
						}
						res, err := f.appendBatchResultInto(dst)
						return res, err, true
					case <-f.cancelWake:
						lcn.DetachLocalTimerNotify()
						select {
						case <-f.notify:
							res, err := f.appendBatchResultInto(dst)
							return res, err, true
						default:
						}
						return ch.AppendBatchResult{}, ctx.Err(), false
					case <-parentDone:
						lcn.DetachLocalTimerNotify()
						select {
						case <-f.cancelWake:
						default:
						}
						select {
						case <-f.notify:
							res, err := f.appendBatchResultInto(dst)
							return res, err, true
						default:
						}
						return ch.AppendBatchResult{}, ctx.Err(), false
					}
				}
			} else if cn, ok := ctx.(cancelNotifyContext); ok {
				installed, alreadyDone := cn.InstallCancelNotify(f.cancelWakeFn)
				if alreadyDone {
					select {
					case <-f.notify:
						res, err := f.appendBatchResultInto(dst)
						return res, err, true
					default:
					}
					return ch.AppendBatchResult{}, ctx.Err(), false
				}
				if installed {
					select {
					case <-f.notify:
						cn.DetachCancelNotify()
						select {
						case <-f.cancelWake:
						default:
						}
						res, err := f.appendBatchResultInto(dst)
						return res, err, true
					case <-f.cancelWake:
						cn.DetachCancelNotify()
						select {
						case <-f.notify:
							res, err := f.appendBatchResultInto(dst)
							return res, err, true
						default:
						}
						return ch.AppendBatchResult{}, ctx.Err(), false
					}
				}
			}
		}
		select {
		case <-f.notify:
			res, err := f.appendBatchResultInto(dst)
			return res, err, true
		case <-ctx.Done():
			select {
			case <-f.notify:
				res, err := f.appendBatchResultInto(dst)
				return res, err, true
			default:
			}
			return ch.AppendBatchResult{}, ctx.Err(), false
		}
	}
	done := f.Done()
	select {
	case <-done:
		res, err := f.appendBatchResultInto(dst)
		return res, err, true
	default:
	}
	select {
	case <-done:
		res, err := f.appendBatchResultInto(dst)
		return res, err, true
	case <-ctx.Done():
		select {
		case <-done:
			res, err := f.appendBatchResultInto(dst)
			return res, err, true
		default:
		}
		return ch.AppendBatchResult{}, ctx.Err(), false
	}
}
