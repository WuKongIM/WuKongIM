package diagnostics

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/observability/sendtrace"
)

// TestStoreRecordInlineRPCReferenceOptContract defines all failure modes for
// storing sendtrace.RPCReference inline inside diagnostics.storedEvent and
// eliminating double-cloning in SendTraceSink.recordSendTrace:
//  1. Valid RPCReference recorded via Store.Record or SendTraceSink is returned
//     intact by Store.Query, and mutating the returned pointer OR overwriting
//     the ring slot never mutates stored or previously returned results.
//  2. Invalid RPCReference is ignored (Query returns nil RPCReference).
//  3. Steady-state Store.recordWithRPCReference with valid RPCReference incurs
//     0 heap allocations (no *sendtrace.RPCReference heap escape).
//  4. Concurrent Record + Query passes cleanly under -race.
func TestStoreRecordInlineRPCReferenceOptContract(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	store := NewStore(StoreOptions{
		Capacity:        16,
		MaxKeysPerIndex: 16,
		MaxEventsPerKey: 4,
		Now:             func() time.Time { return now },
	})
	sink := NewSendTraceSink(store, nil)

	validRef := sendtrace.RPCReference{
		State:   "bound",
		TraceID: "0123456789abcdef0123456789abcdef/1a",
	}
	if !validRef.Valid() {
		t.Fatalf("test setup error: expected validRef.Valid() == true: %+v", validRef)
	}

	// 1. SendTraceSink records inline RPCReference and Query returns isolated copy.
	sink.recordSendTrace(sendtrace.Event{
		TraceID:     "tr-inline-1",
		Stage:       sendtrace.StageChannelAppendForward,
		At:          now,
		ChannelKey:  "2:grp-inline",
		ClientMsgNo: "cm-inline-1",
		MessageSeq:  10,
		FromUID:     "u1",
		NodeID:      1,
		PeerNodeID:  2,
	}, validRef, true)

	ctx := context.Background()
	res1 := store.Query(ctx, Query{TraceID: "tr-inline-1", Limit: 10})
	if len(res1.Events) != 1 || res1.Events[0].RPCReference == nil {
		t.Fatalf("Query missing RPCReference: %+v", res1)
	}
	if *res1.Events[0].RPCReference != validRef {
		t.Fatalf("Query RPCReference = %+v, want %+v", *res1.Events[0].RPCReference, validRef)
	}
	// Mutating returned pointer must not corrupt ring storage.
	res1.Events[0].RPCReference.TraceID = "mutated"
	res2 := store.Query(ctx, Query{TraceID: "tr-inline-1", Limit: 10})
	if res2.Events[0].RPCReference.TraceID != validRef.TraceID {
		t.Fatalf("mutating Query result corrupted ring storage: got %+v", res2.Events[0].RPCReference)
	}

	// 2. Invalid RPCReference stored as nil.
	store.Record(Event{
		TraceID:      "tr-invalid-ref",
		Stage:        Stage("gateway.messages_send"),
		RPCReference: &sendtrace.RPCReference{},
	})
	resInv := store.Query(ctx, Query{TraceID: "tr-invalid-ref", Limit: 10})
	if len(resInv.Events) != 1 || resInv.Events[0].RPCReference != nil {
		t.Fatalf("invalid RPCReference should be nil, got %+v", resInv.Events)
	}

	// 2b. Forward-stage recall index still sees valid inline RPCReference so
	// slow/failed forward events survive fast traffic eviction.
	recallStore := NewStore(StoreOptions{
		Capacity:        64,
		MaxKeysPerIndex: 16,
		MaxEventsPerKey: 4,
		Now:             func() time.Time { return now },
	})
	recallSink := NewSendTraceSink(recallStore, nil)
	recallSink.recordSendTrace(sendtrace.Event{
		TraceID:  "tr-slow-recall",
		Stage:    sendtrace.StageChannelAppendForward,
		At:       now,
		Duration: 250 * time.Millisecond,
	}, validRef, true)
	for i := range 8 {
		recallSink.recordSendTrace(sendtrace.Event{
			TraceID:  "tr-fast-recall",
			Stage:    sendtrace.StageChannelAppendForward,
			At:       now.Add(time.Duration(i+1) * time.Millisecond),
			Duration: time.Millisecond,
		}, validRef, true)
	}
	recallRes := recallStore.Query(ctx, Query{Stage: recallForwardStage, Limit: 10})
	foundSlow := false
	for _, ev := range recallRes.Events {
		if ev.TraceID == "tr-slow-recall" && ev.RPCReference != nil && *ev.RPCReference == validRef {
			foundSlow = true
			break
		}
	}
	if !foundSlow {
		t.Fatalf("forward stage recall lost slow event with inline valid RPCReference: %+v", recallRes.Events)
	}

	// 3. Steady-state recordWithRPCReference (warm ring, empty TraceID so
	// strings.Clone slab-detachment is not charged) allocates 0 objects/op!
	if !raceEnabled {
		baseEv := Event{
			Stage:      Stage("channel.append.forward"),
			At:         now,
			ChannelKey: "2:grp-warm",
			NodeID:     1,
			PeerNodeID: 2,
		}
		for range 32 {
			store.recordWithRPCReference(baseEv, validRef, true)
		}
		allocs := testing.AllocsPerRun(200, func() {
			store.recordWithRPCReference(baseEv, validRef, true)
		})
		if allocs != 0 {
			t.Fatalf("recordWithRPCReference(validRef) allocs = %.1f/op, want 0", allocs)
		}
	}

	// 4. Concurrent Record + Query under -race.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := range 200 {
			sink.recordSendTrace(sendtrace.Event{
				TraceID:    "tr-race",
				Stage:      sendtrace.StageChannelAppendForward,
				MessageSeq: uint64(i + 1),
			}, validRef, true)
		}
	}()
	go func() {
		defer wg.Done()
		for range 100 {
			_ = store.Query(ctx, Query{TraceID: "tr-race", Limit: 10})
		}
	}()
	wg.Wait()
}
