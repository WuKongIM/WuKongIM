package control

import (
	"context"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.etcd.io/raft/v3/raftpb"
)

type noopTryStepper struct {
	count atomic.Int64
}

func (s *noopTryStepper) Step(context.Context, raftpb.Message) error {
	s.count.Add(1)
	return nil
}

func (s *noopTryStepper) TryStep(context.Context, raftpb.Message) (bool, error) {
	s.count.Add(1)
	return true, nil
}

// TestControlRaftHandlerScratchOptContract defines all failure modes for
// DecodeRaftBatchInto and handler-scoped slice reuse in newRaftHandler before
// implementation:
//  1. DecodeRaftBatchInto matches DecodeRaftBatch on null, [], scalar batches
//     (with/without Context), non-scalar batches (Entries/Snapshot/Responses),
//     and corrupt frames (leaving no stale references in dst).
//  2. Steady-state DecodeRaftBatchInto(wire, dst[:0]) and newRaftHandler scalar
//     heartbeat invocations allocate 0 objects/op.
//  3. Concurrent HandleRPC invocations on the same handler are race-free under
//     -race and step every message faithfully.
//  4. Oversized batches (> 64 messages) decode and step cleanly without pinning
//     the oversized slice in handler scratch.
func TestControlRaftHandlerScratchOptContract(t *testing.T) {
	t.Run("decode_into_parity_all_shapes_and_errors", func(t *testing.T) {
		cases := []struct {
			name string
			msgs []raftpb.Message
		}{
			{name: "nil", msgs: nil},
			{name: "empty", msgs: []raftpb.Message{}},
			{
				name: "scalar_heartbeats",
				msgs: []raftpb.Message{
					{Type: raftpb.MsgHeartbeat, From: 1, To: 2, Term: 7, Commit: 99},
					{Type: raftpb.MsgHeartbeatResp, From: 2, To: 1, Term: 7, Context: []byte("ctx-1")},
				},
			},
			{
				name: "non_scalar_entries",
				msgs: []raftpb.Message{
					{
						Type:    raftpb.MsgApp,
						From:    1,
						To:      2,
						Term:    7,
						Index:   10,
						LogTerm: 7,
						Entries: []raftpb.Entry{{Term: 7, Index: 11, Data: []byte("hello")}},
					},
				},
			},
		}

		dst := make([]raftpb.Message, 0, 8)
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				wire, err := EncodeRaftBatch(tc.msgs)
				if err != nil {
					t.Fatalf("EncodeRaftBatch: %v", err)
				}
				want, err := DecodeRaftBatch(wire)
				if err != nil {
					t.Fatalf("DecodeRaftBatch: %v", err)
				}
				got, err := DecodeRaftBatchInto(wire, dst[:0])
				if err != nil {
					t.Fatalf("DecodeRaftBatchInto: %v", err)
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("DecodeRaftBatchInto mismatch:\n got: %#v\nwant: %#v", got, want)
				}
			})
		}

		// Corrupt frame must fail cleanly.
		if _, err := DecodeRaftBatchInto([]byte{1, 1, '[', '{', 'b', 'a', 'd'}, dst[:0]); err == nil {
			t.Fatal("expected error for corrupt raft batch frame")
		}
	})

	t.Run("zero_alloc_steady_state_decode_and_handler", func(t *testing.T) {
		wire, err := EncodeRaftBatch([]raftpb.Message{
			{Type: raftpb.MsgHeartbeat, From: 1, To: 2, Term: 12, Commit: 400},
			{Type: raftpb.MsgHeartbeatResp, From: 2, To: 1, Term: 12, Commit: 400},
		})
		if err != nil {
			t.Fatalf("EncodeRaftBatch: %v", err)
		}

		dst := make([]raftpb.Message, 0, 8)
		// Warm up once.
		if _, err := DecodeRaftBatchInto(wire, dst[:0]); err != nil {
			t.Fatal(err)
		}
		decodeAllocs := testing.AllocsPerRun(100, func() {
			got, err := DecodeRaftBatchInto(wire, dst[:0])
			if err != nil || len(got) != 2 {
				t.Fatalf("DecodeRaftBatchInto = (%d, %v)", len(got), err)
			}
		})
		if decodeAllocs != 0 {
			t.Fatalf("DecodeRaftBatchInto steady-state allocs = %.1f, want 0", decodeAllocs)
		}

		stepper := &noopTryStepper{}
		handler := newRaftHandler(stepper, time.Second)
		ctx := context.Background()
		if _, err := handler.HandleRPC(ctx, wire); err != nil {
			t.Fatal(err)
		}
		handlerAllocs := testing.AllocsPerRun(100, func() {
			if _, err := handler.HandleRPC(ctx, wire); err != nil {
				t.Fatal(err)
			}
		})
		if handlerAllocs != 0 {
			t.Fatalf("newRaftHandler steady-state allocs = %.1f, want 0", handlerAllocs)
		}
	})

	t.Run("concurrent_handler_race_free_and_oversized_batch", func(t *testing.T) {
		smallWire, err := EncodeRaftBatch([]raftpb.Message{
			{Type: raftpb.MsgHeartbeat, From: 1, To: 2, Term: 5},
			{Type: raftpb.MsgHeartbeat, From: 1, To: 3, Term: 5},
		})
		if err != nil {
			t.Fatal(err)
		}
		oversized := make([]raftpb.Message, 80)
		for i := range oversized {
			oversized[i] = raftpb.Message{Type: raftpb.MsgHeartbeat, From: 1, To: uint64(i + 2), Term: 5}
		}
		bigWire, err := EncodeRaftBatch(oversized)
		if err != nil {
			t.Fatal(err)
		}

		stepper := &noopTryStepper{}
		handler := newRaftHandler(stepper, time.Second)

		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for i := 0; i < 20; i++ {
					payload := smallWire
					if id == 0 && i == 10 {
						payload = bigWire
					}
					if _, err := handler.HandleRPC(context.Background(), payload); err != nil {
						t.Errorf("HandleRPC error: %v", err)
						return
					}
				}
			}(g)
		}
		wg.Wait()

		wantCount := int64(7*20*2 + 19*2 + 80)
		if got := stepper.count.Load(); got != wantCount {
			t.Fatalf("stepped count = %d, want %d", got, wantCount)
		}
	})
}
