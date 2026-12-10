package control

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	controller "github.com/WuKongIM/WuKongIM/pkg/controller"
	"go.etcd.io/raft/v3/raftpb"
)

type stubPresenceBackend struct{}

func (stubPresenceBackend) PresenceCapabilities() controller.PresenceCapabilities {
	return controller.PresenceCapabilities{}
}
func (stubPresenceBackend) EnsurePresenceOwnerSet(context.Context) (controller.PresenceOwnerSet, error) {
	return controller.PresenceOwnerSet{}, nil
}
func (stubPresenceBackend) ClaimPresenceGeneration(context.Context, controller.ClaimPresenceGenerationRequest) (controller.PresenceGeneration, error) {
	return controller.PresenceGeneration{}, nil
}
func (stubPresenceBackend) GetPresenceGeneration(context.Context, uint16) (controller.PresenceGenerationSnapshot, error) {
	return controller.PresenceGenerationSnapshot{}, nil
}

func TestPresenceControlCancelRunningForStrictParity(t *testing.T) {
	h := presenceControlHandler{backend: stubPresenceBackend{}}

	cases := []struct {
		name    string
		payload string
		want    bool
	}{
		{"capabilities canonical", `{"version":1,"operation":"capabilities"}`, true},
		{"capabilities zero slot", `{"version":1,"operation":"capabilities","hash_slot":0}`, true},
		{"capabilities nonzero slot", `{"version":1,"operation":"capabilities","hash_slot":1}`, false},
		{"capabilities null claim", `{"version":1,"operation":"capabilities","claim":null}`, true},
		{"capabilities non-null claim", `{"version":1,"operation":"capabilities","claim":{}}`, false},
		{"get canonical", `{"version":1,"operation":"get","hash_slot":42}`, true},
		{"get reordered with whitespace", " \n\t { \"operation\" : \"get\" , \"hash_slot\" : 255 , \"version\" : 1 } \n", true},
		{"get zero slot", `{"version":1,"operation":"get"}`, true},
		{"get unicode escape op", `{"version":1,"operation":"\u0067et","hash_slot":7}`, true},
		{"get duplicate key last wins", `{"version":1,"operation":"ensure","operation":"get","hash_slot":3}`, true},
		{"get duplicate key invalid override", `{"version":1,"operation":"get","operation":"ensure"}`, false},
		{"get overflow hash_slot", `{"version":1,"operation":"get","hash_slot":70000}`, false},
		{"get negative hash_slot", `{"version":1,"operation":"get","hash_slot":-1}`, false},
		{"ensure mutation", `{"version":1,"operation":"ensure"}`, false},
		{"claim mutation", `{"version":1,"operation":"claim","claim":{}}`, false},
		{"wrong version 0", `{"version":0,"operation":"get"}`, false},
		{"wrong version 2", `{"version":2,"operation":"get"}`, false},
		{"unknown field", `{"version":1,"operation":"get","extra":1}`, false},
		{"trailing token", `{"version":1,"operation":"get"}{}`, false},
		{"trailing garbage", `{"version":1,"operation":"get"}x`, false},
		{"empty", ``, false},
		{"invalid json", `{`, false},
		{"oversized", `{"version":1,"operation":"get","hash_slot":0}` + strings.Repeat(" ", presenceControlMaxBytes), false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := h.CancelRunningFor([]byte(tc.payload)); got != tc.want {
				t.Fatalf("CancelRunningFor(%q) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
	if (presenceControlHandler{}).CancelRunningFor([]byte(`{"version":1,"operation":"get"}`)) {
		t.Fatal("nil backend returned true")
	}
}

type stubBlockingStepper struct {
	ch chan raftpb.Message
}

func (s *stubBlockingStepper) Step(ctx context.Context, msg raftpb.Message) error {
	select {
	case s.ch <- msg:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestStepWithTimeoutFailureModes(t *testing.T) {
	s := &stubBlockingStepper{ch: make(chan raftpb.Message, 1)}
	if err := stepWithTimeout(context.Background(), s, raftpb.Message{Type: raftpb.MsgHeartbeat}, 20*time.Millisecond); err != nil {
		t.Fatalf("stepWithTimeout(open) error = %v", err)
	}
	// Channel is now full -> drops on timeout when parent ctx is active.
	if err := stepWithTimeout(context.Background(), s, raftpb.Message{Type: raftpb.MsgHeartbeat}, 5*time.Millisecond); err != nil {
		t.Fatalf("stepWithTimeout(full drop) error = %v, want nil", err)
	}
	// Parent already canceled -> returns context.Canceled.
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := stepWithTimeout(canceled, s, raftpb.Message{Type: raftpb.MsgHeartbeat}, 20*time.Millisecond); !errors.Is(err, context.Canceled) {
		t.Fatalf("stepWithTimeout(canceled) error = %v, want Canceled", err)
	}
}

func BenchmarkPresenceControlCancelRunningFor(b *testing.B) {
	h := presenceControlHandler{backend: stubPresenceBackend{}}
	payload := []byte(`{"version":1,"operation":"get","hash_slot":128}`)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if !h.CancelRunningFor(payload) {
			b.Fatal("expected true")
		}
	}
}
