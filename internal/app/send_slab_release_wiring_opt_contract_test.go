package app

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	messageusecase "github.com/WuKongIM/WuKongIM/internal/usecase/message"
	pluginusecase "github.com/WuKongIM/WuKongIM/internal/usecase/plugin"
	"github.com/WuKongIM/WuKongIM/pkg/plugin/pluginhost"
)

type pnrWiringAdmission struct{}

func (pnrWiringAdmission) Submit(items []messageusecase.SendBatchItem, complete func([]messageusecase.SendBatchItemResult)) error {
	out := make([]messageusecase.SendBatchItemResult, len(items))
	for i := range out {
		out[i] = messageusecase.SendBatchItemResult{
			Result:             messageusecase.SendResult{MessageID: 1, MessageSeq: 1, Reason: messageusecase.ReasonSuccess},
			PayloadNotRetained: true,
		}
	}
	complete(out)
	return nil
}

func (pnrWiringAdmission) SubmitOne(_ messageusecase.SendBatchItem, complete func(messageusecase.SendBatchItemResult)) error {
	complete(messageusecase.SendBatchItemResult{
		Result:             messageusecase.SendResult{MessageID: 1, MessageSeq: 1, Reason: messageusecase.ReasonSuccess},
		PayloadNotRetained: true,
	})
	return nil
}

// TestPluginSubsystemSendHookActivityWiringOptContract guards the production
// wiring contract where Plugin.Enable defaults to true (so App.plugins is
// non-nil on every node even with zero installed plugins):
//  1. With zero observed Send plugins, pluginusecase.App MUST satisfy
//     messageusecase.OptionalSendHookActivity and report HasActiveSendHook()==false,
//     allowing message.App.SubmitBatchEach to propagate PayloadNotRetained=true.
//  2. Once a Send plugin is observed in the pluginhost.Registry,
//     HasActiveSendHook() MUST flip to true and force PayloadNotRetained=false.
func TestPluginSubsystemSendHookActivityWiringOptContract(t *testing.T) {
	socket := pluginhost.NewSocketServerWithLogger(filepath.Join(t.TempDir(), "plugin.sock"), nil)
	invoker := pluginhost.NewInvoker(socket)
	rt := pluginhost.NewRuntime(pluginhost.RuntimeOptions{Enable: true, Socket: socket, Invoker: invoker})
	plugins, err := pluginusecase.NewApp(pluginusecase.Options{
		Runtime:  pluginRuntimeAdapter{runtime: rt},
		Invoker:  invoker,
		FailOpen: true,
	})
	if err != nil {
		t.Fatalf("pluginusecase.NewApp: %v", err)
	}

	activity, ok := any(plugins).(messageusecase.OptionalSendHookActivity)
	if !ok {
		t.Fatalf("*pluginusecase.App must implement messageusecase.OptionalSendHookActivity")
	}
	if activity.HasActiveSendHook() {
		t.Fatalf("empty plugin registry HasActiveSendHook() = true, want false")
	}

	msgApp := messageusecase.New(messageusecase.Options{
		BatchAdmission: pnrWiringAdmission{},
		SendHook:       plugins,
	})

	run := func() messageusecase.SendBatchItemResult {
		t.Helper()
		var got messageusecase.SendBatchItemResult
		done := make(chan error, 1)
		if err := msgApp.SubmitBatchEach([]messageusecase.SendBatchItem{{
			Context:  context.Background(),
			Deadline: time.Now().Add(time.Second),
			Command: messageusecase.SendCommand{
				FromUID:     "u1",
				ChannelID:   "g1",
				ChannelType: 2,
				ClientMsgNo: "cmn-wire-1",
				Payload:     []byte("payload"),
			},
		}}, func(_ int, res messageusecase.SendBatchItemResult) error {
			got = res
			return nil
		}, func(err error) {
			done <- err
		}); err != nil {
			t.Fatalf("SubmitBatchEach: %v", err)
		}
		if err := <-done; err != nil {
			t.Fatalf("complete err: %v", err)
		}
		return got
	}

	if got := run(); got.Err != nil || !got.PayloadNotRetained {
		t.Fatalf("0 Send plugins SubmitBatchEach = %+v, want PayloadNotRetained=true", got)
	}

	// Register an observed Send plugin -> must immediately flip active and fail-safe to false.
	rt.Registry().Upsert(pluginhost.ObservedPlugin{
		No:      "send-filter",
		Methods: []pluginhost.Method{pluginhost.MethodSend},
		Status:  pluginhost.StatusRunning,
		Enabled: true,
	})
	if !activity.HasActiveSendHook() {
		t.Fatalf("with Send plugin registered HasActiveSendHook() = false, want true")
	}
	if got := run(); got.PayloadNotRetained {
		t.Fatalf("with Send plugin registered SubmitBatchEach = %+v, want PayloadNotRetained=false", got)
	}
}
