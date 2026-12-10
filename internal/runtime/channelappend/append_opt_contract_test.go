package channelappend

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

type ctxCheckKey struct{}

type blockingAuthorizer struct {
	sawValue any
	hasDead  bool
	waitDone bool
}

func (a *blockingAuthorizer) AuthorizeSend(ctx context.Context, _ SendCommand) (Decision, error) {
	a.sawValue = ctx.Value(ctxCheckKey{})
	_, a.hasDead = ctx.Deadline()
	if a.waitDone {
		select {
		case <-ctx.Done():
			return Decision{}, ctx.Err()
		case <-time.After(2 * time.Second):
			return Decision{}, errors.New("timed out waiting for ctx.Done()")
		}
	}
	return Decision{Allowed: true, Reason: ReasonSuccess}, nil
}

func TestPrepareItemContextPreservesValueDeadlineAndDualCancellation(t *testing.T) {
	t.Parallel()

	// 1. Runtime cancellation propagates to Done() even when itemCtx is Background.
	rtCtx, rtCancel := context.WithCancel(context.Background())
	auth := &blockingAuthorizer{waitDone: true}
	effectCtx, stop := prepareItemContext(rtCtx, context.Background())
	defer stop()
	go func() {
		time.Sleep(5 * time.Millisecond)
		rtCancel()
	}()
	if _, err := auth.AuthorizeSend(effectCtx, SendCommand{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected runtime cancel via Done(), got %v", err)
	}

	// 2. Item context Value and Deadline are preserved, and runtime cancel triggers Err() + Done().
	rtCtx2, rtCancel2 := context.WithCancel(context.Background())
	itemCtx, itemCancel := context.WithTimeout(context.WithValue(context.Background(), ctxCheckKey{}, "v42"), time.Minute)
	defer itemCancel()
	effectCtx2, stop2 := prepareItemContext(rtCtx2, itemCtx)
	if effectCtx2.Value(ctxCheckKey{}) != "v42" {
		t.Fatalf("lost context value: %v", effectCtx2.Value(ctxCheckKey{}))
	}
	if _, ok := effectCtx2.Deadline(); !ok {
		t.Fatalf("lost itemCtx deadline")
	}
	if err := effectCtx2.Err(); err != nil {
		t.Fatalf("unexpected early err: %v", err)
	}
	doneCh := effectCtx2.Done()
	rtCancel2()
	select {
	case <-doneCh:
	case <-time.After(time.Second):
		t.Fatal("Done() did not close on runtime cancel")
	}
	if !errors.Is(effectCtx2.Err(), context.Canceled) {
		t.Fatalf("expected context.Canceled after runtime cancel, got %v", effectCtx2.Err())
	}
	stop2()

	// 3. Item deadline / cancel propagates with exact itemCtx.Err().
	rtCtx3, rtCancel3 := context.WithCancel(context.Background())
	defer rtCancel3()
	itemCtx3, itemCancel3 := context.WithCancel(context.Background())
	effectCtx3, stop3 := prepareItemContext(rtCtx3, itemCtx3)
	defer stop3()
	itemCancel3()
	if !errors.Is(effectCtx3.Err(), context.Canceled) {
		t.Fatalf("expected itemCtx cancel error, got %v", effectCtx3.Err())
	}
}

func TestSubmitLocalLargeBatchMixedStaleAndCoalescedAndPostCommit(t *testing.T) {
	t.Parallel()

	// > 64 items exercises any 64-bit bitmask fallback in admitPreparedLocked and applyAppendCompletion.
	const total = 72
	grp := New(Options{
		LocalNodeID:               1,
		AuthorityShardCount:       1,
		EffectPoolSize:            2,
		AdmissionCapacityPerShard: 512,
		InboxCoalesceWindow:       -time.Nanosecond,
		MessageID:                 newBenchmarkMessageIDs(1),
		Appender:                  &benchmarkAppender{},
	})
	if err := grp.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = grp.Stop(context.Background()) }()

	target := benchmarkAuthorityTarget("group-large-72")
	items := make([]SendBatchItem, total)
	for i := range items {
		chID := "group-large-72"
		cmn := fmt.Sprintf("cmn-%d", i)
		if i == 10 || i == 68 {
			// Stale-target mismatch items
			chID = "group-other"
		}
		if i == 20 {
			// Duplicate idempotent item matching i==19
			cmn = "cmn-19"
		}
		items[i] = SendBatchItem{
			Context: context.Background(),
			Command: SendCommand{
				FromUID:     "u1",
				ChannelID:   chID,
				ChannelType: 2,
				ClientMsgNo: cmn,
				Payload:     []byte("hello-payload"),
			},
		}
	}
	fut, err := grp.SubmitLocal(context.Background(), target, items)
	if err != nil {
		t.Fatalf("SubmitLocal: %v", err)
	}
	res, err := fut.Wait(context.Background())
	if err != nil {
		t.Fatalf("SubmitLocal Wait: %v", err)
	}
	if len(res) != total {
		t.Fatalf("expected %d results, got %d", total, len(res))
	}
	for i, r := range res {
		if i == 10 || i == 68 {
			if !errors.Is(r.Err, ErrStaleRoute) {
				t.Fatalf("item %d expected ErrStaleRoute, got %+v", i, r)
			}
			continue
		}
		if r.Err != nil || r.Result.Reason != ReasonSuccess || r.Result.MessageSeq == 0 {
			t.Fatalf("item %d expected success, got %+v", i, r)
		}
	}
	if res[19].Result.MessageSeq != res[20].Result.MessageSeq {
		t.Fatalf("expected coalesced duplicate items 19 and 20 to share seq, got %d vs %d", res[19].Result.MessageSeq, res[20].Result.MessageSeq)
	}
}
