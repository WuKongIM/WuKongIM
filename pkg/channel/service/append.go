package service

import (
	"context"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/reactor"
	"github.com/WuKongIM/WuKongIM/pkg/observability/rpctrace"
)

// appendCancelCleanupTimeout bounds best-effort waiter cleanup after caller cancellation.
const appendCancelCleanupTimeout = time.Second

type appendStageObserver interface {
	ObserveChannelAppendStage(stage string, result string, d time.Duration)
}

func (c *cluster) Append(ctx context.Context, req ch.AppendRequest) (ch.AppendResult, error) {
	batch, err := c.AppendBatch(ctx, ch.AppendBatchRequest{ChannelID: req.ChannelID, Messages: []ch.Message{req.Message}, CommitMode: req.CommitMode, ExpectedChannelEpoch: req.ExpectedChannelEpoch, ExpectedLeaderEpoch: req.ExpectedLeaderEpoch, ExpectedRouteGeneration: req.ExpectedRouteGeneration})
	if err != nil {
		return ch.AppendResult{}, err
	}
	if len(batch.Items) == 0 {
		return ch.AppendResult{}, nil
	}
	item := batch.Items[0]
	if item.Err != nil {
		return ch.AppendResult{}, item.Err
	}
	return ch.AppendResult{MessageID: item.MessageID, MessageSeq: item.MessageSeq, Message: item.Message}, nil
}

func (c *cluster) AppendBatch(ctx context.Context, req ch.AppendBatchRequest) (ch.AppendBatchResult, error) {
	return c.appendBatch(ctx, "", req, nil, nil)
}

// AppendBatchWithKey appends messages using a caller-supplied canonical
// ChannelKey hint without mutating req.ChannelKey.
func (c *cluster) AppendBatchWithKey(ctx context.Context, key ch.ChannelKey, req ch.AppendBatchRequest) (ch.AppendBatchResult, error) {
	return c.appendBatch(ctx, key, req, nil, nil)
}

// AppendBatchInto appends messages using a caller-supplied canonical ChannelKey
// hint and writes inline single-item completions into dst when capacity permits.
func (c *cluster) AppendBatchInto(ctx context.Context, key ch.ChannelKey, req ch.AppendBatchRequest, dst []ch.AppendBatchItemResult) (ch.AppendBatchResult, error) {
	return c.appendBatch(ctx, key, req, nil, dst)
}

// appendBatch preserves the ordinary sequencer/cancellation path for explicit
// source controls without exposing that intent on the generic append request.
func (c *cluster) appendBatch(ctx context.Context, keyHint ch.ChannelKey, req ch.AppendBatchRequest, source *ch.MQTTSourceRequest, dst []ch.AppendBatchItemResult) (ch.AppendBatchResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	key := resolveAppendChannelKey(req.ChannelID, keyHint, req.ChannelKey)
	started := time.Now()
	phase := rpctrace.BeginAppendPhase(ctx, rpctrace.StageChannelRuntimeReserve)
	reservation, err := c.group.ReserveAppendHandle(key)
	if phase != nil {
		phase.End(rpctrace.ResultFor(err))
	}
	c.observeAppendStage("runtime_append_reserve_wait", err, time.Since(started))
	if err != nil {
		return ch.AppendBatchResult{}, err
	}
	defer reservation.Release()
	opID := c.group.NextOpID()
	started = time.Now()
	pooledFuture := c.group.AcquireFuture()
	event := reactor.Event{Kind: reactor.EventAppend, Key: key, Append: req, Context: ctx, OpID: opID, Future: pooledFuture}
	if source != nil {
		event.MQTTSourceActivation = true
		event.MQTTSource = *source
	}
	phase = rpctrace.BeginAppendPhase(ctx, rpctrace.StageChannelRuntimeSubmit)
	future, err := c.group.Submit(ctx, key, event)
	if phase != nil {
		phase.End(rpctrace.ResultFor(err))
	}
	c.observeAppendStage("runtime_append_submit", err, time.Since(started))
	if err != nil {
		c.group.ReleaseFuture(pooledFuture)
		return ch.AppendBatchResult{}, err
	}
	started = time.Now()
	phase = rpctrace.BeginAppendPhase(ctx, rpctrace.StageChannelRuntimeFutureWait)
	batchResult, resErr, completed := future.AwaitAppendBatchInto(ctx, dst)
	if completed {
		c.group.ReleaseFuture(future)
		if phase != nil {
			if resErr != nil {
				phase.End(rpctrace.ResultFor(resErr))
			} else {
				// This wait includes reactor/quorum completion, not only storage;
				// keep its per-item outcomes aligned with the original owners.
				phase.EndItems(len(batchResult.Items), func(i int) rpctrace.Result { return rpctrace.ResultFor(batchResult.Items[i].Err) })
			}
		}
		c.observeAppendStage("runtime_append_wait", resErr, time.Since(started))
		if resErr != nil {
			return ch.AppendBatchResult{}, resErr
		}
		return batchResult, nil
	}
	if phase != nil {
		phase.End(rpctrace.ResultFor(ctx.Err()))
	}
	c.observeAppendStage("runtime_append_wait", ctx.Err(), time.Since(started))
	// Cancellation after mailbox admission is cooperative; durable writes already started are not cancelled.
	c.cancelAppendObservation(key, opID, future, ctx.Err())
	return ch.AppendBatchResult{}, ctx.Err()
}

func resolveAppendChannelKey(id ch.ChannelID, keyHint ch.ChannelKey, reqKey string) ch.ChannelKey {
	if keyHint != "" && canonicalChannelKeyMatches(id, string(keyHint)) {
		return keyHint
	}
	if reqKey != "" && canonicalChannelKeyMatches(id, reqKey) {
		return ch.ChannelKey(reqKey)
	}
	return ch.ChannelKeyForID(id)
}

func canonicalChannelKeyMatches(id ch.ChannelID, hint string) bool {
	if int(id.Type) < len(smallAppendChannelTypePrefixes) {
		prefix := smallAppendChannelTypePrefixes[id.Type]
		return len(hint) == len(prefix)+len(id.ID) &&
			hint[:len(prefix)] == prefix &&
			hint[len(prefix):] == id.ID
	}
	return false
}

func channelKeyForAppend(id ch.ChannelID, hint string) ch.ChannelKey {
	if canonicalChannelKeyMatches(id, hint) {
		return ch.ChannelKey(hint)
	}
	return ch.ChannelKeyForID(id)
}

var smallAppendChannelTypePrefixes = [...]string{
	"0:", "1:", "2:", "3:", "4:", "5:", "6:", "7:",
	"8:", "9:", "10:", "11:", "12:", "13:", "14:", "15:",
	"16:", "17:", "18:", "19:", "20:", "21:", "22:", "23:",
	"24:", "25:", "26:", "27:", "28:", "29:", "30:", "31:",
}

func awaitAppendBatchFuture(ctx context.Context, future *reactor.Future) (ch.AppendBatchResult, error, bool) {
	res, err, completed := future.AwaitAppendBatch(ctx)
	if !completed {
		return ch.AppendBatchResult{}, nil, false
	}
	return res, err, true
}

func awaitAppendFuture(ctx context.Context, future *reactor.Future) (reactor.Result, bool) {
	select {
	case <-future.Done():
		return future.Result(), true
	default:
	}
	select {
	case <-future.Done():
		return future.Result(), true
	case <-ctx.Done():
		select {
		case <-future.Done():
			return future.Result(), true
		default:
			return reactor.Result{}, false
		}
	}
}

func (c *cluster) observeAppendStage(stage string, err error, d time.Duration) {
	if c == nil || c.observer == nil {
		return
	}
	observer, ok := c.observer.(appendStageObserver)
	if !ok {
		return
	}
	if d < 0 {
		d = 0
	}
	result := "ok"
	if err != nil {
		result = "err"
	}
	observer.ObserveChannelAppendStage(stage, result, d)
}

// cancelAppendObservation removes a caller without canceling admitted durability.
func (c *cluster) cancelAppendObservation(key ch.ChannelKey, opID ch.OpID, future *reactor.Future, cancelErr error) {
	cleanup, err := c.group.Submit(context.Background(), key, reactor.Event{Kind: reactor.EventCancelWaiter, Key: key, CancelOp: opID, CancelErr: cancelErr})
	if err == nil {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), appendCancelCleanupTimeout)
		_, err = cleanup.Await(cleanupCtx)
		cleanupCancel()
	}
	if err != nil {
		future.CompleteErr(cancelErr)
	}
}
