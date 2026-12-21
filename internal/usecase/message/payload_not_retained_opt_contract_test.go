package message

import (
	"context"
	"testing"
	"time"
)

type pnrTestAdmission struct {
	ret bool
}

func (a pnrTestAdmission) Submit(items []SendBatchItem, complete func([]SendBatchItemResult)) error {
	out := make([]SendBatchItemResult, len(items))
	for i := range items {
		out[i] = SendBatchItemResult{
			Result:             SendResult{MessageID: 10, MessageSeq: 1, Reason: ReasonSuccess},
			PayloadNotRetained: a.ret,
		}
	}
	complete(out)
	return nil
}

func (a pnrTestAdmission) SubmitOne(_ SendBatchItem, complete func(SendBatchItemResult)) error {
	complete(SendBatchItemResult{
		Result:             SendResult{MessageID: 10, MessageSeq: 1, Reason: ReasonSuccess},
		PayloadNotRetained: a.ret,
	})
	return nil
}

type pnrPassThroughHook struct{}

func (pnrPassThroughHook) BeforeSend(_ context.Context, cmd SendCommand) (SendCommand, Reason, error) {
	return cmd, ReasonSuccess, nil
}

type pnrOptionalActivityHook struct {
	active bool
	calls  int
}

func (h *pnrOptionalActivityHook) HasActiveSendHook() bool {
	return h.active
}

func (h *pnrOptionalActivityHook) BeforeSend(_ context.Context, cmd SendCommand) (SendCommand, Reason, error) {
	h.calls++
	return cmd, ReasonSuccess, nil
}

// TestMessageAppPayloadNotRetainedOptContract defines all failure modes for
// fail-safe PayloadNotRetained propagation in message.App.SubmitBatchEach:
//  1. When no sendHook, no beforeSendWebhook, and !NoPersist, SubmitBatchEach
//     propagates PayloadNotRetained=true from admission.
//  2. When a sendHook without OptionalSendHookActivity is present, SubmitBatchEach
//     MUST clear PayloadNotRetained to false.
//  3. When a sendHook implements OptionalSendHookActivity and reports false,
//     SubmitBatchEach MUST skip BeforeSend and preserve PayloadNotRetained=true
//     (for both single-item and multi-item batches); when it reports true, it
//     MUST invoke BeforeSend and clear PayloadNotRetained to false.
//  4. When cmd.NoPersist is true, SubmitBatchEach MUST clear PayloadNotRetained
//     to false.
//  5. Pre-hook synchronous rejection (invalid channel) sets PayloadNotRetained=true.
func TestMessageAppPayloadNotRetainedOptContract(t *testing.T) {
	runOne := func(app *App, cmd SendCommand) SendBatchItemResult {
		t.Helper()
		var got SendBatchItemResult
		done := make(chan error, 1)
		err := app.SubmitBatchEach([]SendBatchItem{{
			Context:  context.Background(),
			Deadline: time.Now().Add(time.Second),
			Command:  cmd,
		}}, func(_ int, res SendBatchItemResult) error {
			got = res
			return nil
		}, func(err error) {
			done <- err
		})
		if err != nil {
			t.Fatalf("SubmitBatchEach: %v", err)
		}
		if err := <-done; err != nil {
			t.Fatalf("complete err: %v", err)
		}
		return got
	}

	validCmd := SendCommand{
		FromUID:     "u1",
		ChannelID:   "g1",
		ChannelType: 2,
		ClientMsgNo: "cmn-1",
		Payload:     []byte("hello"),
	}

	// 1. Clean remote forward with no hooks -> propagates true.
	appClean := New(Options{BatchAdmission: pnrTestAdmission{ret: true}})
	if got := runOne(appClean, validCmd); got.Err != nil || !got.PayloadNotRetained {
		t.Fatalf("clean SubmitBatchEach = %+v, want PayloadNotRetained=true", got)
	}

	// Local authority (admission ret=false) -> stays false.
	appLocal := New(Options{BatchAdmission: pnrTestAdmission{ret: false}})
	if got := runOne(appLocal, validCmd); got.Err != nil || got.PayloadNotRetained {
		t.Fatalf("local SubmitBatchEach = %+v, want PayloadNotRetained=false", got)
	}

	// 2. With opaque sendHook -> MUST force PayloadNotRetained=false.
	appHook := New(Options{BatchAdmission: pnrTestAdmission{ret: true}, SendHook: pnrPassThroughHook{}})
	if got := runOne(appHook, validCmd); got.Err != nil || got.PayloadNotRetained {
		t.Fatalf("hooked SubmitBatchEach = %+v, want PayloadNotRetained=false", got)
	}

	// 3a. With OptionalSendHookActivity reporting inactive -> skips BeforeSend and preserves true.
	optHook := &pnrOptionalActivityHook{active: false}
	appOptHook := New(Options{BatchAdmission: pnrTestAdmission{ret: true}, SendHook: optHook})
	if got := runOne(appOptHook, validCmd); got.Err != nil || !got.PayloadNotRetained {
		t.Fatalf("inactive optional hook single SubmitBatchEach = %+v, want PayloadNotRetained=true", got)
	}
	if optHook.calls != 0 {
		t.Fatalf("inactive optional hook BeforeSend calls = %d, want 0", optHook.calls)
	}
	// Multi-item batch with inactive optional hook -> preserves true for all items.
	gotBatch := make([]SendBatchItemResult, 2)
	doneBatch := make(chan error, 1)
	if err := appOptHook.SubmitBatchEach([]SendBatchItem{
		{Context: context.Background(), Deadline: time.Now().Add(time.Second), Command: validCmd},
		{Context: context.Background(), Deadline: time.Now().Add(time.Second), Command: SendCommand{
			FromUID: "u2", ChannelID: "g2", ChannelType: 2, ClientMsgNo: "cmn-2", Payload: []byte("world"),
		}},
	}, func(i int, res SendBatchItemResult) error {
		gotBatch[i] = res
		return nil
	}, func(err error) {
		doneBatch <- err
	}); err != nil {
		t.Fatalf("multi SubmitBatchEach: %v", err)
	}
	if err := <-doneBatch; err != nil {
		t.Fatalf("multi complete err: %v", err)
	}
	for i, res := range gotBatch {
		if res.Err != nil || !res.PayloadNotRetained {
			t.Fatalf("inactive optional hook multi[%d] = %+v, want PayloadNotRetained=true", i, res)
		}
	}
	if optHook.calls != 0 {
		t.Fatalf("inactive optional hook multi BeforeSend calls = %d, want 0", optHook.calls)
	}

	// 3b. With OptionalSendHookActivity reporting active -> invokes BeforeSend and forces false.
	optHook.active = true
	if got := runOne(appOptHook, validCmd); got.Err != nil || got.PayloadNotRetained {
		t.Fatalf("active optional hook SubmitBatchEach = %+v, want PayloadNotRetained=false", got)
	}
	if optHook.calls != 1 {
		t.Fatalf("active optional hook BeforeSend calls = %d, want 1", optHook.calls)
	}

	// 4. NoPersist -> MUST force PayloadNotRetained=false.
	noPersistCmd := validCmd
	noPersistCmd.NoPersist = true
	if got := runOne(appClean, noPersistCmd); got.Err != nil || got.PayloadNotRetained {
		t.Fatalf("NoPersist SubmitBatchEach = %+v, want PayloadNotRetained=false", got)
	}

	// 5. Pre-hook invalid channel rejection -> sets PayloadNotRetained=true.
	badCmd := validCmd
	badCmd.ChannelID = ""
	if got := runOne(appClean, badCmd); !got.PayloadNotRetained {
		t.Fatalf("pre-hook rejected SubmitBatchEach = %+v, want PayloadNotRetained=true", got)
	}
}
