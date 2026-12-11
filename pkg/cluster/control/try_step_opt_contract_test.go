package control

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"go.etcd.io/raft/v3/raftpb"
)

type stubTryStepper struct {
	tryCalls  atomic.Int64
	stepCalls atomic.Int64
	tryDone   bool
	tryErr    error
	stepErr   error
}

func (s *stubTryStepper) Step(ctx context.Context, _ raftpb.Message) error {
	s.stepCalls.Add(1)
	if s.stepErr != nil {
		return s.stepErr
	}
	return ctx.Err()
}

func (s *stubTryStepper) TryStep(ctx context.Context, _ raftpb.Message) (bool, error) {
	s.tryCalls.Add(1)
	if ctx != nil && ctx.Err() != nil {
		return true, ctx.Err()
	}
	return s.tryDone, s.tryErr
}

func TestControlRuntimeTryStepAndStepWithTimeoutFailureModes(t *testing.T) {
	t.Run("nil_runtime_try_step_and_step", func(t *testing.T) {
		var r *Runtime
		if err := r.Step(context.Background(), raftpb.Message{}); err != nil {
			t.Fatalf("nil Runtime.Step error = %v", err)
		}
		if err := stepWithTimeout(context.Background(), r, raftpb.Message{}, 50*time.Millisecond); err != nil {
			t.Fatalf("stepWithTimeout(nil Runtime) error = %v", err)
		}
	})

	t.Run("try_step_fast_path_and_full_queue_fallback", func(t *testing.T) {
		fast := &stubTryStepper{tryDone: true}
		if err := stepWithTimeout(context.Background(), fast, raftpb.Message{Type: raftpb.MsgHeartbeat}, time.Second); err != nil {
			t.Fatalf("fast stepWithTimeout error = %v", err)
		}
		if fast.tryCalls.Load() != 1 || fast.stepCalls.Load() != 0 {
			t.Fatalf("fast counts = (try=%d, step=%d), want (1, 0)", fast.tryCalls.Load(), fast.stepCalls.Load())
		}

		// When TryStep returns (false, nil), stepWithTimeout must fall back to Step.
		full := &stubTryStepper{tryDone: false}
		if err := stepWithTimeout(context.Background(), full, raftpb.Message{Type: raftpb.MsgHeartbeat}, time.Second); err != nil {
			t.Fatalf("full stepWithTimeout error = %v", err)
		}
		if full.tryCalls.Load() != 1 || full.stepCalls.Load() != 1 {
			t.Fatalf("full counts = (try=%d, step=%d), want (1, 1)", full.tryCalls.Load(), full.stepCalls.Load())
		}

		// When TryStep returns an error, it must propagate without falling back.
		wantErr := errors.New("boom")
		failing := &stubTryStepper{tryDone: true, tryErr: wantErr}
		if err := stepWithTimeout(context.Background(), failing, raftpb.Message{}, time.Second); !errors.Is(err, wantErr) {
			t.Fatalf("failing err = %v, want %v", err, wantErr)
		}
		if failing.stepCalls.Load() != 0 {
			t.Fatalf("failing stepCalls = %d, want 0", failing.stepCalls.Load())
		}
	})
}

func BenchmarkControlStepWithTimeoutTryStep(b *testing.B) {
	s := &stubTryStepper{tryDone: true}
	msg := raftpb.Message{Type: raftpb.MsgHeartbeat, From: 1, To: 2, Term: 3}
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := stepWithTimeout(ctx, s, msg, defaultControlRPCTimeout); err != nil {
			b.Fatal(err)
		}
	}
}
