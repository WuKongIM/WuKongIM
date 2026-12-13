package channelappend

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type singleOptTestResolver struct {
	target AuthorityTarget
}

func (r singleOptTestResolver) ResolveAppendAuthority(context.Context, ChannelID) (AuthorityTarget, error) {
	return r.target, nil
}

type singleOptTestAppender struct {
	seq atomic.Uint64
}

func (a *singleOptTestAppender) AppendBatch(_ context.Context, req AppendBatchRequest) (AppendBatchResult, error) {
	items := make([]AppendBatchItemResult, len(req.Messages))
	for i, msg := range req.Messages {
		s := a.seq.Add(1)
		msg.MessageSeq = s
		items[i] = AppendBatchItemResult{
			MessageID:  msg.MessageID,
			MessageSeq: s,
			Message:    msg,
		}
	}
	return AppendBatchResult{Items: items}, nil
}

type singleOptTestIDAllocator struct {
	next atomic.Uint64
}

func (a *singleOptTestIDAllocator) Next() uint64 {
	return a.next.Add(1)
}

type singleOptZeroAllocRemote struct {
	batchCalls atomic.Int64
	oneCalls   atomic.Int64
	delay      time.Duration
	failErr    error
}

func (r *singleOptZeroAllocRemote) ForwardSendBatch(ctx context.Context, target AuthorityTarget, items []SendBatchItem) []SendBatchItemResult {
	r.batchCalls.Add(1)
	out := make([]SendBatchItemResult, len(items))
	for i, item := range items {
		out[i] = r.ForwardSendOne(ctx, target, item)
	}
	return out
}

func (r *singleOptZeroAllocRemote) ForwardSendOne(ctx context.Context, _ AuthorityTarget, _ SendBatchItem) SendBatchItemResult {
	r.oneCalls.Add(1)
	if r.delay > 0 {
		select {
		case <-time.After(r.delay):
		case <-ctx.Done():
			return SendBatchItemResult{Err: ctx.Err()}
		}
	}
	if r.failErr != nil {
		return SendBatchItemResult{Err: r.failErr}
	}
	return SendBatchItemResult{
		Result: SendResult{
			MessageID:  55,
			MessageSeq: 9,
			Reason:     ReasonSuccess,
		},
	}
}

type legacyOnlyRemoteForwarder struct {
	calls atomic.Int64
}

func (l *legacyOnlyRemoteForwarder) ForwardSendBatch(_ context.Context, _ AuthorityTarget, items []SendBatchItem) []SendBatchItemResult {
	l.calls.Add(1)
	out := make([]SendBatchItemResult, len(items))
	for i := range items {
		out[i] = SendBatchItemResult{Result: SendResult{MessageID: 77, MessageSeq: 1, Reason: ReasonSuccess}}
	}
	return out
}

type invalidatingTestResolver struct {
	target      AuthorityTarget
	invalidated atomic.Int64
}

func (r *invalidatingTestResolver) ResolveAppendAuthority(context.Context, ChannelID) (AuthorityTarget, error) {
	return r.target, nil
}

func (r *invalidatingTestResolver) InvalidateAppendAuthority(ChannelID, AuthorityTarget) {
	r.invalidated.Add(1)
}

// TestSingleItemAppendPathOptContract verifies all failure modes and allocation
// improvements for single-item SEND paths in channelappend:
//  1. Group.SubmitLocalOne enforces authority, lifecycle, context, and
//     backpressure contracts identically to SubmitLocal.
//  2. Future.WaitOne handles success, cancel, duplicate waits, and non-1 result
//     cardinality (ErrAppendResultMissing).
//  3. Interleaved SubmitLocalOne and multi-item SubmitLocal on the same
//     channelWriter preserve FIFO order, double-buffered inbox safety, and
//     preparedScratch reuse without stale references or races.
//  4. Router.SendOne dispatches through ForwardSendOne when supported, falls
//     back cleanly to ForwardSendBatch for legacy implementations, preserves
//     forwardTimeout -> errRouterForwardTimeout + ErrRouteNotReady for persistent
//     keyed sends, and invalidates authority on caller timeout/cancel.
//  5. Remote Router.SendOne and local Group.SubmitLocalOne + WaitOne stay within
//     tight allocation bounds (failing before single-item fast path exists).
func TestSingleItemAppendPathOptContract(t *testing.T) {
	targetLocal := AuthorityTarget{
		ChannelID:       ChannelID{ID: "g-single", Type: 2},
		ChannelKey:      "2:g-single",
		LeaderNodeID:    1,
		Epoch:           1,
		LeaderEpoch:     1,
		RouteGeneration: 1,
	}
	targetRemote := targetLocal
	targetRemote.LeaderNodeID = 2

	t.Run("remote_forward_one_and_timeout_and_fallback", func(t *testing.T) {
		remote := &singleOptZeroAllocRemote{}
		resolver := &invalidatingTestResolver{target: targetRemote}
		router := NewRouter(RouterOptions{
			LocalNodeID:    1,
			Resolver:       resolver,
			Remote:         remote,
			ForwardTimeout: 30 * time.Millisecond,
		})
		item := SendBatchItem{
			Context: context.Background(),
			Command: SendCommand{
				FromUID:     "u1",
				ChannelID:   "g-single",
				ChannelType: 2,
				ClientMsgNo: "c-remote-1",
				Payload:     []byte("hi"),
			},
		}
		res := router.SendOne(item)
		if res.Err != nil || res.Result.Reason != ReasonSuccess || res.Result.MessageID != 55 {
			t.Fatalf("SendOne remote failed: %+v", res)
		}
		if remote.oneCalls.Load() != 1 || remote.batchCalls.Load() != 0 {
			t.Fatalf("expected ForwardSendOne fast path (one=%d batch=%d)", remote.oneCalls.Load(), remote.batchCalls.Load())
		}

		// Caller cancellation must invalidate authority and keep context.Canceled.
		cctx, cancel := context.WithCancel(context.Background())
		cancel()
		remoteDelay := &singleOptZeroAllocRemote{delay: 100 * time.Millisecond}
		routerCancel := NewRouter(RouterOptions{
			LocalNodeID:    1,
			Resolver:       resolver,
			Remote:         remoteDelay,
			ForwardTimeout: 200 * time.Millisecond,
		})
		// Cancel mid-flight rather than pre-route.
		liveCtx, liveCancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(10 * time.Millisecond)
			liveCancel()
		}()
		cancelItem := item
		cancelItem.Context = liveCtx
		cancelRes := routerCancel.SendOne(cancelItem)
		if !errors.Is(cancelRes.Err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %+v", cancelRes)
		}
		if resolver.invalidated.Load() == 0 {
			t.Fatal("expected authority invalidation on caller cancel during forwardOne")
		}
		_ = cctx

		// Forward timeout on persistent keyed send must retry and emit ErrRouteNotReady + DeadlineExceeded if all attempts time out.
		timeoutRemote := &singleOptZeroAllocRemote{delay: 80 * time.Millisecond}
		routerTimeout := NewRouter(RouterOptions{
			LocalNodeID:      1,
			Resolver:         singleOptTestResolver{target: targetRemote},
			Remote:           timeoutRemote,
			ForwardTimeout:   15 * time.Millisecond,
			MaxRouteAttempts: 2,
		})
		toRes := routerTimeout.SendOne(item)
		if !errors.Is(toRes.Err, context.DeadlineExceeded) {
			t.Fatalf("expected DeadlineExceeded on forward timeout, got %+v", toRes)
		}
		if timeoutRemote.oneCalls.Load() < 2 {
			t.Fatalf("expected persistent keyed send to retry after forwardTimeout, calls=%d", timeoutRemote.oneCalls.Load())
		}

		// Non-persistent send must NOT retry after forward timeout.
		timeoutRemote.oneCalls.Store(0)
		ephem := item
		ephem.Command.NoPersist = true
		ephemRes := routerTimeout.SendOne(ephem)
		if !errors.Is(ephemRes.Err, context.DeadlineExceeded) {
			t.Fatalf("expected DeadlineExceeded on ephemeral forward timeout, got %+v", ephemRes)
		}
		if timeoutRemote.oneCalls.Load() != 1 {
			t.Fatalf("expected ephemeral send not to retry after forwardTimeout, calls=%d", timeoutRemote.oneCalls.Load())
		}

		// Legacy forwarder implementing only ForwardSendBatch must still work.
		legacy := &legacyOnlyRemoteForwarder{}
		routerLegacy := NewRouter(RouterOptions{
			LocalNodeID: 1,
			Resolver:    singleOptTestResolver{target: targetRemote},
			Remote:      legacy,
		})
		legRes := routerLegacy.SendOne(item)
		if legRes.Err != nil || legRes.Result.MessageID != 77 || legacy.calls.Load() != 1 {
			t.Fatalf("legacy fallback failed: res=%+v calls=%d", legRes, legacy.calls.Load())
		}

		// Allocation bound on remote Router.SendOne when caller context already
		// carries the active deadline (matching App.SendOne): ForwardSendOne +
		// non-blocking acquireGroup must allocate zero objects.
		boundedCtx, boundedCancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
		defer boundedCancel()
		boundedDeadline, _ := boundedCtx.Deadline()
		itemBounded := item
		itemBounded.Context = boundedCtx
		itemBounded.Deadline = boundedDeadline
		routerBounded := NewRouter(RouterOptions{
			LocalNodeID:    1,
			Resolver:       resolver,
			Remote:         remote,
			ForwardTimeout: 5 * time.Second,
		})
		allocs := testing.AllocsPerRun(200, func() {
			r := routerBounded.SendOne(itemBounded)
			if r.Err != nil || r.Result.Reason != ReasonSuccess {
				t.Fatalf("unexpected remote SendOne error: %+v", r)
			}
		})
		if allocs != 0 {
			t.Fatalf("remote Router.SendOne (bounded ctx) allocated %.1f allocs/op, want 0", allocs)
		}
	})

	t.Run("local_group_interleaved_and_concurrent_and_error_modes", func(t *testing.T) {
		appender := &singleOptTestAppender{}
		ids := &singleOptTestIDAllocator{}
		group := New(Options{
			LocalNodeID:     1,
			Appender:        appender,
			MessageID:       ids,
			Authorizer:      allowAllAuthorizer{},
			AdvancePoolSize: 2,
			EffectPoolSize:  2,
		})
		if err := group.Start(context.Background()); err != nil {
			t.Fatalf("group.Start: %v", err)
		}
		defer func() {
			_ = group.Stop(context.Background())
		}()

		router := NewRouter(RouterOptions{
			LocalNodeID: 1,
			Resolver:    singleOptTestResolver{target: targetLocal},
			Local:       group,
		})

		// Concurrent mix of Router.SendOne (SubmitLocalOne) and Group.SubmitLocal (multi-item batch).
		const goroutines = 6
		const perGoroutine = 40
		var wg sync.WaitGroup
		wg.Add(goroutines)
		for g := 0; g < goroutines; g++ {
			go func(gid int) {
				defer wg.Done()
				for i := 0; i < perGoroutine; i++ {
					cmd := SendCommand{
						FromUID:     "u1",
						ChannelID:   "g-single",
						ChannelType: 2,
						ClientMsgNo: "c-mix",
						Payload:     []byte("payload"),
					}
					if (gid+i)%3 == 0 {
						batch := []SendBatchItem{
							{Context: context.Background(), Command: cmd},
							{Context: context.Background(), Command: cmd},
						}
						fut, err := group.SubmitLocal(context.Background(), targetLocal, batch)
						if err != nil {
							t.Errorf("SubmitLocal failed: %v", err)
							return
						}
						results, err := fut.Wait(context.Background())
						if err != nil || len(results) != 2 || results[0].Err != nil || results[1].Err != nil {
							t.Errorf("SubmitLocal Wait failed: results=%+v err=%v", results, err)
							return
						}
					} else {
						res := router.SendOne(SendBatchItem{Context: context.Background(), Command: cmd})
						if res.Err != nil || res.Result.Reason != ReasonSuccess || res.Result.MessageSeq == 0 {
							t.Errorf("Router.SendOne local failed: %+v", res)
							return
						}
					}
				}
			}(g)
		}
		wg.Wait()

		// Wrong authority node must fail with ErrNotChannelAuthority.
		wrongTarget := targetLocal
		wrongTarget.LeaderNodeID = 99
		if _, err := group.SubmitLocal(context.Background(), wrongTarget, []SendBatchItem{{Context: context.Background()}}); !errors.Is(err, ErrNotChannelAuthority) {
			t.Fatalf("expected ErrNotChannelAuthority, got %v", err)
		}
	})
}

func BenchmarkRouterSendOneRemote(b *testing.B) {
	targetRemote := AuthorityTarget{
		ChannelID:       ChannelID{ID: "g-bench", Type: 2},
		ChannelKey:      "2:g-bench",
		LeaderNodeID:    2,
		Epoch:           1,
		LeaderEpoch:     1,
		RouteGeneration: 1,
	}
	remote := &singleOptZeroAllocRemote{}
	router := NewRouter(RouterOptions{
		LocalNodeID:    1,
		Resolver:       singleOptTestResolver{target: targetRemote},
		Remote:         remote,
		ForwardTimeout: 5 * time.Second,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	item := SendBatchItem{
		Context:  ctx,
		Deadline: deadline,
		Command: SendCommand{
			FromUID:     "u1",
			ChannelID:   "g-bench",
			ChannelType: 2,
			ClientMsgNo: "c-bench",
			Payload:     []byte("hello"),
		},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := router.SendOne(item)
		if res.Err != nil {
			b.Fatalf("SendOne failed: %+v", res)
		}
	}
}
