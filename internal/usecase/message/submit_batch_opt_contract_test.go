package message

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/observability/sendtrace"
)

type inlineSingleAdmissionStub struct {
	reject       error
	result       SendBatchItemResult
	shortResults bool
	doubleCall   bool
	hold         bool
	calls        atomic.Int64

	mu                 sync.Mutex
	lastItems          []SendBatchItem
	pendingCbs         []func([]SendBatchItemResult)
	useImmutableOneRes bool
	oneRes             [1]SendBatchItemResult
}

func (a *inlineSingleAdmissionStub) Submit(items []SendBatchItem, complete func([]SendBatchItemResult)) error {
	a.calls.Add(1)
	if a.reject != nil {
		return a.reject
	}
	if a.hold {
		a.mu.Lock()
		a.lastItems = append([]SendBatchItem(nil), items...)
		a.pendingCbs = append(a.pendingCbs, complete)
		a.mu.Unlock()
		return nil
	}
	if a.shortResults {
		complete(nil)
		return nil
	}
	resSlice := a.oneRes[:1]
	if !a.useImmutableOneRes {
		resSlice = []SendBatchItemResult{a.result}
	}
	complete(resSlice)
	if a.doubleCall {
		complete(resSlice)
	}
	return nil
}

type sendTraceEventCapture struct {
	mu     sync.Mutex
	events []sendtrace.Event
}

func (c *sendTraceEventCapture) RecordSendTrace(e sendtrace.Event) {
	c.mu.Lock()
	c.events = append(c.events, e)
	c.mu.Unlock()
}

func TestSubmitBatchEachSingleItemOptContract(t *testing.T) {
	readyFence := metadb.PersonDirectoryAppendFence{
		ChannelEpoch:        2,
		LeaderEpoch:         3,
		RouteGeneration:     4,
		DirectoryGeneration: 5,
	}

	// Failure mode 1: async completion keeps deadline active until callback runs,
	// propagates parent cancellation, and cancels child deadline before complete().
	t.Run("async_deadline_and_parent_cancel", func(t *testing.T) {
		adm := &inlineSingleAdmissionStub{hold: true}
		app := New(Options{BatchAdmission: adm})
		parentCtx, parentCancel := context.WithCancel(context.Background())
		defer parentCancel()
		item := SendBatchItem{
			Context:  parentCtx,
			Deadline: time.Now().Add(time.Minute),
			Command: SendCommand{
				FromUID: "u1", ChannelID: "g1", ChannelType: channelTypeGroup,
				ClientMsgNo: "async-1", SenderNodeID: 1, SenderSessionID: 9,
			},
		}
		var emitCount int
		var doneErr error
		var doneCalled bool
		var childCtxBeforeCompleteErr error
		if err := app.SubmitBatchEach([]SendBatchItem{item}, func(i int, r SendBatchItemResult) error {
			emitCount++
			if i != 0 || r.Result.MessageID != 42 {
				t.Errorf("emit(%d, %+v) mismatch", i, r)
			}
			return nil
		}, func(err error) {
			doneCalled = true
			doneErr = err
			childCtxBeforeCompleteErr = adm.lastItems[0].Context.Err()
		}); err != nil {
			t.Fatalf("SubmitBatchEach: %v", err)
		}
		if doneCalled || len(adm.pendingCbs) != 1 {
			t.Fatalf("expected held async job, doneCalled=%v pending=%d", doneCalled, len(adm.pendingCbs))
		}
		if err := adm.lastItems[0].Context.Err(); err != nil {
			t.Fatalf("child deadline canceled before completion: %v", err)
		}
		adm.pendingCbs[0]([]SendBatchItemResult{{Result: SendResult{Reason: ReasonSuccess, MessageID: 42}}})
		if !doneCalled || doneErr != nil || emitCount != 1 {
			t.Fatalf("completion mismatch: done=%v err=%v emits=%d", doneCalled, doneErr, emitCount)
		}
		if !errors.Is(childCtxBeforeCompleteErr, context.Canceled) {
			t.Fatalf("child deadline must be canceled before complete(), got %v", childCtxBeforeCompleteErr)
		}
	})

	// Failure mode 2: admission rejection, malformed results, double callback, emitter error,
	// timeout diagnostics, permission ban, cold directory invariantErr, and sendtrace wait.
	t.Run("rejections_malformed_diagnostics_and_trace", func(t *testing.T) {
		// 2a: admission rejection turns into item result error and SubmitBatchEach returns nil.
		admReject := &inlineSingleAdmissionStub{reject: ErrChannelBusy}
		appReject := New(Options{BatchAdmission: admReject})
		var gotRes SendBatchItemResult
		var gotDoneErr error
		var gotDone bool
		err := appReject.SubmitBatchEach([]SendBatchItem{{
			Context: context.Background(),
			Command: SendCommand{FromUID: "u", ChannelID: "g1", ChannelType: channelTypeGroup},
		}}, func(i int, r SendBatchItemResult) error {
			gotRes = r
			return nil
		}, func(err error) {
			gotDone = true
			gotDoneErr = err
		})
		if err != nil || !gotDone || gotDoneErr != nil || !errors.Is(gotRes.Err, ErrChannelBusy) {
			t.Fatalf("rejected mismatch: err=%v done=%v doneErr=%v res=%+v", err, gotDone, gotDoneErr, gotRes)
		}

		// 2b: short result slice turns into ErrSendBatchEmissionMismatch.
		admShort := &inlineSingleAdmissionStub{shortResults: true}
		appShort := New(Options{BatchAdmission: admShort})
		gotRes = SendBatchItemResult{}
		if err := appShort.SubmitBatchEach([]SendBatchItem{{
			Context: context.Background(),
			Command: SendCommand{FromUID: "u", ChannelID: "g1", ChannelType: channelTypeGroup},
		}}, func(i int, r SendBatchItemResult) error {
			gotRes = r
			return nil
		}, func(err error) {
			gotDoneErr = err
		}); err != nil {
			t.Fatalf("short SubmitBatchEach: %v", err)
		}
		if !errors.Is(gotRes.Err, ErrSendBatchEmissionMismatch) || gotRes.Result.Reason != ReasonSystemError {
			t.Fatalf("short result = %+v, want ErrSendBatchEmissionMismatch", gotRes)
		}

		// 2c: double callback from admission must emit and complete at most once.
		admDouble := &inlineSingleAdmissionStub{
			doubleCall: true,
			result:     SendBatchItemResult{Result: SendResult{Reason: ReasonSuccess, MessageID: 7}},
		}
		appDouble := New(Options{BatchAdmission: admDouble})
		emits, completes := 0, 0
		if err := appDouble.SubmitBatchEach([]SendBatchItem{{
			Context: context.Background(),
			Command: SendCommand{FromUID: "u", ChannelID: "g1", ChannelType: channelTypeGroup},
		}}, func(int, SendBatchItemResult) error {
			emits++
			return nil
		}, func(error) {
			completes++
		}); err != nil {
			t.Fatalf("double SubmitBatchEach: %v", err)
		}
		if emits != 1 || completes != 1 {
			t.Fatalf("double callback produced emits=%d completes=%d, want 1/1", emits, completes)
		}

		// 2d: emitter error propagates to complete() and cancels deadline.
		sentinel := errors.New("emit write failed")
		admEmitErr := &inlineSingleAdmissionStub{
			result: SendBatchItemResult{Result: SendResult{Reason: ReasonSuccess}},
		}
		appEmitErr := New(Options{BatchAdmission: admEmitErr})
		gotDoneErr = nil
		if err := appEmitErr.SubmitBatchEach([]SendBatchItem{{
			Context:  context.Background(),
			Deadline: time.Now().Add(time.Minute),
			Command:  SendCommand{FromUID: "u", ChannelID: "g1", ChannelType: channelTypeGroup},
		}}, func(int, SendBatchItemResult) error {
			return sentinel
		}, func(err error) {
			gotDoneErr = err
		}); err != nil {
			t.Fatalf("emitErr SubmitBatchEach: %v", err)
		}
		if !errors.Is(gotDoneErr, sentinel) {
			t.Fatalf("complete err = %v, want %v", gotDoneErr, sentinel)
		}

		// 2e: DeadlineExceeded is annotated with SendBatchFailureDiagnostics.
		admTimeout := &inlineSingleAdmissionStub{
			result: SendBatchItemResult{Err: context.DeadlineExceeded},
		}
		appTimeout := New(Options{BatchAdmission: admTimeout})
		gotRes = SendBatchItemResult{}
		if err := appTimeout.SubmitBatchEach([]SendBatchItem{{
			Context:  context.Background(),
			Deadline: time.Now().Add(time.Second),
			Command:  SendCommand{FromUID: "u", ChannelID: "g1", ChannelType: channelTypeGroup},
		}}, func(_ int, r SendBatchItemResult) error {
			gotRes = r
			return nil
		}, func(error) {}); err != nil {
			t.Fatalf("timeout SubmitBatchEach: %v", err)
		}
		diag, ok := SendBatchFailureDiagnosticsFromError(gotRes.Err)
		if !ok || diag.FailedStage != sendBatchStageSubmitter {
			t.Fatalf("timeout diagnostics = (%+v, %v), want stage=submitter", diag, ok)
		}

		// 2f: cold directory wave mismatch propagates invariantErr to complete().
		dirDrop := &waveDirectoryStub{dropEmission: true}
		appDirDrop := New(Options{BatchAdmission: admEmitErr, PersonDirectory: dirDrop})
		gotDoneErr = nil
		gotRes = SendBatchItemResult{}
		if err := appDirDrop.SubmitBatchEach([]SendBatchItem{{
			Context: context.Background(),
			Command: SendCommand{FromUID: "u1", ChannelID: "u1@u2", ChannelType: channelTypePerson},
		}}, func(_ int, r SendBatchItemResult) error {
			gotRes = r
			return nil
		}, func(err error) {
			gotDoneErr = err
		}); err != nil {
			t.Fatalf("dirDrop SubmitBatchEach: %v", err)
		}
		if !errors.Is(gotDoneErr, ErrSendBatchEmissionMismatch) || !errors.Is(gotRes.Err, ErrRouteNotReady) {
			t.Fatalf("dirDrop = (res:%+v, doneErr:%v)", gotRes, gotDoneErr)
		}

		// 2g: sendtrace records StageMessageResultPublicationWait on single-item SubmitBatchEach.
		sink := &sendTraceEventCapture{}
		restore := sendtrace.SetSink(sink)
		defer restore()
		admTrace := &inlineSingleAdmissionStub{
			result: SendBatchItemResult{Result: SendResult{Reason: ReasonSuccess, MessageID: 9}},
		}
		appTrace := New(Options{BatchAdmission: admTrace})
		if err := appTrace.SubmitBatchEach([]SendBatchItem{{
			Context: context.Background(),
			Command: SendCommand{
				FromUID: "u1", ChannelID: "g1", ChannelType: channelTypeGroup,
				TraceID: "trace-one", ClientMsgNo: "msg-one", SenderNodeID: 3,
			},
		}}, func(int, SendBatchItemResult) error { return nil }, func(error) {}); err != nil {
			t.Fatalf("trace SubmitBatchEach: %v", err)
		}
		foundWait := false
		for _, ev := range sink.events {
			if ev.Stage == sendtrace.StageMessageResultPublicationWait && ev.TraceID == "trace-one" && ev.ClientMsgNo == "msg-one" && ev.NodeID == 3 {
				foundWait = true
				break
			}
		}
		if !foundWait {
			t.Fatalf("missing StageMessageResultPublicationWait trace event: %+v", sink.events)
		}
	})

	// Failure mode 3: hot-path single-item SubmitBatchEach allocation bound.
	t.Run("hot_path_zero_alloc_without_deadline_and_bounded_with_deadline", func(t *testing.T) {
		permStore := &zeroAllocPermStore{ready: true, fence: readyFence}
		dir := &waveDirectoryStub{}
		adm := &inlineSingleAdmissionStub{
			useImmutableOneRes: true,
			oneRes:             [1]SendBatchItemResult{{Result: SendResult{Reason: ReasonSuccess, MessageID: 101, MessageSeq: 7}}},
		}
		app := New(Options{
			PermissionBatchStore: permStore,
			PersonDirectory:      dir,
			BatchAdmission:       adm,
		})
		emitFn := func(_ int, r SendBatchItemResult) error {
			if r.Err != nil || r.Result.Reason != ReasonSuccess {
				t.Fatalf("unexpected result: %+v", r)
			}
			return nil
		}
		doneFn := func(err error) {
			if err != nil {
				t.Fatalf("unexpected done err: %v", err)
			}
		}
		itemsNoDeadline := [1]SendBatchItem{{
			Context: context.Background(),
			Command: SendCommand{
				FromUID: "u1", ChannelID: "u1@u2", ChannelType: channelTypePerson,
				ClientMsgNo: "c-hot", Payload: []byte("hello"),
			},
		}}
		// Warm pools once.
		for range 4 {
			if err := app.SubmitBatchEach(itemsNoDeadline[:], emitFn, doneFn); err != nil {
				t.Fatalf("warmup SubmitBatchEach: %v", err)
			}
		}
		if !raceEnabled {
			allocs := testing.AllocsPerRun(200, func() {
				if err := app.SubmitBatchEach(itemsNoDeadline[:], emitFn, doneFn); err != nil {
					t.Fatalf("SubmitBatchEach: %v", err)
				}
			})
			if allocs != 0 {
				t.Fatalf("SubmitBatchEach(1, no deadline) allocs/op = %.1f, want 0", allocs)
			}
			itemsWithDeadline := itemsNoDeadline
			itemsWithDeadline[0].Deadline = time.Now().Add(time.Minute)
			stdlibDeadlineAllocs := testing.AllocsPerRun(200, func() {
				_, cancel := context.WithDeadline(context.Background(), itemsWithDeadline[0].Deadline)
				cancel()
			})
			allocsDeadline := testing.AllocsPerRun(200, func() {
				if err := app.SubmitBatchEach(itemsWithDeadline[:], emitFn, doneFn); err != nil {
					t.Fatalf("SubmitBatchEach(deadline): %v", err)
				}
			})
			// Zero allocations beyond stdlib context.WithDeadline itself (vs ~33 allocs/op before optimization).
			if allocsDeadline > stdlibDeadlineAllocs {
				t.Fatalf("SubmitBatchEach(1, with deadline) allocs/op = %.1f, want <= %.1f (stdlib context.WithDeadline)", allocsDeadline, stdlibDeadlineAllocs)
			}
		}
	})

	// Failure mode 4: concurrent -race stress across single-item and multi-item SubmitBatchEach.
	t.Run("concurrent_race_stress", func(t *testing.T) {
		permStore := &zeroAllocPermStore{ready: true, fence: readyFence}
		adm := &inlineSingleAdmissionStub{
			result: SendBatchItemResult{Result: SendResult{Reason: ReasonSuccess, MessageID: 1}},
		}
		app := New(Options{
			PermissionBatchStore: permStore,
			BatchAdmission:       adm,
		})
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				item := SendBatchItem{
					Context:  context.Background(),
					Deadline: time.Now().Add(time.Minute),
					Command: SendCommand{
						FromUID: "u1", ChannelID: "g1", ChannelType: channelTypeGroup,
						ClientMsgNo: "c", Payload: []byte("p"),
					},
				}
				for i := 0; i < 50; i++ {
					done := false
					if err := app.SubmitBatchEach([]SendBatchItem{item}, func(int, SendBatchItemResult) error { return nil }, func(err error) {
						if err != nil {
							t.Errorf("concurrent err: %v", err)
						}
						done = true
					}); err != nil || !done {
						t.Errorf("concurrent submit failed: err=%v done=%v", err, done)
						return
					}
				}
			}()
		}
		wg.Wait()
	})
}

func BenchmarkAppSubmitBatchEachSingleItem(b *testing.B) {
	readyFence := metadb.PersonDirectoryAppendFence{
		ChannelEpoch:        2,
		LeaderEpoch:         3,
		RouteGeneration:     4,
		DirectoryGeneration: 5,
	}
	permStore := &zeroAllocPermStore{ready: true, fence: readyFence}
	adm := &inlineSingleAdmissionStub{
		useImmutableOneRes: true,
		oneRes:             [1]SendBatchItemResult{{Result: SendResult{Reason: ReasonSuccess, MessageID: 101, MessageSeq: 7}}},
	}
	app := New(Options{
		PermissionBatchStore: permStore,
		PersonDirectory:      &waveDirectoryStub{},
		BatchAdmission:       adm,
	})
	emitFn := func(int, SendBatchItemResult) error { return nil }
	doneFn := func(error) {}

	for _, tc := range []struct {
		name     string
		deadline time.Time
	}{
		{name: "no_deadline"},
		{name: "with_deadline", deadline: time.Now().Add(time.Hour)},
	} {
		b.Run(tc.name, func(b *testing.B) {
			items := [1]SendBatchItem{{
				Context:  context.Background(),
				Deadline: tc.deadline,
				Command: SendCommand{
					FromUID: "u1", ChannelID: "u1@u2", ChannelType: channelTypePerson,
					ClientMsgNo: "c-bench", Payload: []byte("hello"),
				},
			}}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := app.SubmitBatchEach(items[:], emitFn, doneFn); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
