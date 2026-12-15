package diagnostics

import (
	"context"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/observability/sendtrace"
)

type plainCaptureSendTraceSink struct {
	events []sendtrace.Event
}

func (s *plainCaptureSendTraceSink) RecordSendTrace(event sendtrace.Event) {
	s.events = append(s.events, event)
}

// TestSendTraceRPCReferenceValueOptContract locks the zero-allocation value path
// for RPCReference on SendTraceSink and sendtrace.RecordWithRPCReference:
//  1. Sampled-out events (including StageChannelAppendForward with AttemptStore
//     and StageMessageSendDurable) incur 0 allocs/op — no RPCReference heap clone.
//  2. Sampled-in events still store a valid detached *RPCReference clone.
//  3. StageChannelAppendForward still records its RPCReference into AttemptStore
//     even when the event is sampled out of the diagnostics Store.
//  4. Malformed RPCReference or hasRef=false stays nil in stored events.
//  5. Plain sendtrace.Sink implementations (without RPCReferenceValueSink)
//     still receive a valid detached *RPCReference clone via fallback.
func TestSendTraceRPCReferenceValueOptContract(t *testing.T) {
	validRef := sendtrace.RPCReference{
		State:   "bound",
		TraceID: "0123456789abcdef0123456789abcdef/1a",
	}
	if !validRef.Valid() {
		t.Fatal("test fixture validRef must be valid")
	}
	invalidRef := sendtrace.RPCReference{State: "bound", TraceID: "bad"}

	t.Run("sampled_out_zero_alloc_and_attempt_link_preserved", func(t *testing.T) {
		store := NewStore(StoreOptions{Capacity: 128})
		sampler := NewSampler(SamplerOptions{
			SampleRate:    0,
			SlowThreshold: time.Hour,
		})
		attempts := attemptStoreFixture(t)
		sink := NewSendTraceSink(store, sampler).WithAttemptStore(attempts)
		restore := sendtrace.SetSink(sink)
		defer restore()

		traceID := "0123456789abcdef0123456789abcdef"
		key := attemptStoreKey(1)
		token := attempts.BeginSendAttempt(key, time.Now())
		attempts.BindAttemptTrace(token, traceID)

		fwdEvent := sendtrace.Event{
			Stage:       sendtrace.StageChannelAppendForward,
			At:          time.Now(),
			Duration:    time.Millisecond,
			TraceID:     traceID,
			ClientMsgNo: "c1",
			ChannelKey:  "channel/2/ZzE",
			NodeID:      1,
			PeerNodeID:  2,
			Result:      sendtrace.ResultOK,
		}
		durableEvent := sendtrace.Event{
			Stage:       sendtrace.StageMessageSendDurable,
			At:          time.Now(),
			Duration:    time.Millisecond,
			TraceID:     traceID,
			ClientMsgNo: "c1",
			ChannelKey:  "channel/2/ZzE",
			NodeID:      1,
			MessageSeq:  42,
			Result:      sendtrace.ResultOK,
		}

		sendtrace.RecordWithRPCReference(fwdEvent, validRef, true)
		sendtrace.RecordWithRPCReference(durableEvent, validRef, true)

		if got := len(store.Query(context.Background(), Query{}).Events); got != 0 {
			t.Fatalf("sampled-out events stored = %d, want 0", got)
		}
		res := attempts.QuerySendAttempts(context.Background(), []sendtrace.AttemptKey{key})
		if len(res.Results) != 1 || len(res.Results[0].Candidates) != 1 {
			t.Fatalf("expected 1 attempt candidate, got %+v", res)
		}
		refs := res.Results[0].Candidates[0].RPCReferences
		if len(refs) != 1 || refs[0] != validRef {
			t.Fatalf("AttemptStore RPCReferences = %+v, want [%+v]", refs, validRef)
		}

		allocsDurable := testing.AllocsPerRun(200, func() {
			sendtrace.RecordWithRPCReference(durableEvent, validRef, true)
		})
		if allocsDurable != 0 {
			t.Fatalf("sampled-out StageMessageSendDurable allocs/op = %.1f, want 0", allocsDurable)
		}
		allocsForward := testing.AllocsPerRun(200, func() {
			sendtrace.RecordWithRPCReference(fwdEvent, validRef, true)
		})
		if allocsForward != 0 {
			t.Fatalf("sampled-out StageChannelAppendForward allocs/op = %.1f, want 0", allocsForward)
		}
	})

	t.Run("sampled_in_stores_detached_clone_and_omits_invalid", func(t *testing.T) {
		store := NewStore(StoreOptions{Capacity: 128})
		sampler := NewSampler(SamplerOptions{SampleRate: 1.0})
		sink := NewSendTraceSink(store, sampler)
		restore := sendtrace.SetSink(sink)
		defer restore()

		ref := validRef
		sendtrace.RecordWithRPCReference(sendtrace.Event{
			Stage:       sendtrace.StageMessageSendDurable,
			At:          time.Now(),
			TraceID:     "t-valid",
			ClientMsgNo: "c-valid",
			Result:      sendtrace.ResultOK,
		}, ref, true)
		ref.TraceID = "mutated"

		sendtrace.RecordWithRPCReference(sendtrace.Event{
			Stage:       sendtrace.StageMessageSendDurable,
			At:          time.Now(),
			TraceID:     "t-invalid",
			ClientMsgNo: "c-invalid",
			Result:      sendtrace.ResultOK,
		}, invalidRef, true)

		sendtrace.RecordWithRPCReference(sendtrace.Event{
			Stage:       sendtrace.StageMessageSendDurable,
			At:          time.Now(),
			TraceID:     "t-absent",
			ClientMsgNo: "c-absent",
			Result:      sendtrace.ResultOK,
		}, validRef, false)

		events := store.Query(context.Background(), Query{Stage: Stage(sendtrace.StageMessageSendDurable)}).Events
		if len(events) != 3 {
			t.Fatalf("stored events = %d, want 3", len(events))
		}
		byTrace := make(map[string]Event, len(events))
		for _, ev := range events {
			byTrace[ev.TraceID] = ev
		}
		if ev := byTrace["t-valid"]; ev.RPCReference == nil || *ev.RPCReference != validRef {
			t.Fatalf("t-valid RPCReference = %+v, want %+v", ev.RPCReference, validRef)
		}
		if ev := byTrace["t-invalid"]; ev.RPCReference != nil {
			t.Fatalf("t-invalid RPCReference = %+v, want nil", ev.RPCReference)
		}
		if ev := byTrace["t-absent"]; ev.RPCReference != nil {
			t.Fatalf("t-absent RPCReference = %+v, want nil", ev.RPCReference)
		}
	})

	t.Run("plain_sink_fallback_clones_valid_only", func(t *testing.T) {
		plain := &plainCaptureSendTraceSink{}
		restore := sendtrace.SetSink(plain)
		defer restore()

		sendtrace.RecordWithRPCReference(sendtrace.Event{
			Stage:   sendtrace.StageChannelAppendForward,
			At:      time.Now(),
			TraceID: "t1",
			Result:  sendtrace.ResultOK,
		}, validRef, true)
		sendtrace.RecordWithRPCReference(sendtrace.Event{
			Stage:   sendtrace.StageChannelAppendForward,
			At:      time.Now(),
			TraceID: "t2",
			Result:  sendtrace.ResultOK,
		}, invalidRef, true)
		sendtrace.RecordWithRPCReference(sendtrace.Event{
			Stage:   sendtrace.StageChannelAppendForward,
			At:      time.Now(),
			TraceID: "t3",
			Result:  sendtrace.ResultOK,
		}, validRef, false)

		if len(plain.events) != 3 {
			t.Fatalf("plain events = %d, want 3", len(plain.events))
		}
		if plain.events[0].RPCReference == nil || *plain.events[0].RPCReference != validRef {
			t.Fatalf("plain[0].RPCReference = %+v, want %+v", plain.events[0].RPCReference, validRef)
		}
		if plain.events[1].RPCReference != nil {
			t.Fatalf("plain[1].RPCReference = %+v, want nil", plain.events[1].RPCReference)
		}
		if plain.events[2].RPCReference != nil {
			t.Fatalf("plain[2].RPCReference = %+v, want nil", plain.events[2].RPCReference)
		}
	})
}
