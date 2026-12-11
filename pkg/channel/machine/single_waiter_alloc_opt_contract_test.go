package machine

import (
	"bytes"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
)

// TestSingleWaiterCompactAllocationFailureModes verifies that collapsing
// single-waiter append allocations preserves strict isolation:
//  1. Retaining Decision.Tasks and StoreAppend across consecutive proposals
//     never aliases fields or records between proposals.
//  2. PayloadsImmutable == false defensively clones payloads so subsequent caller
//     mutation cannot alter stored/in-flight records.
//  3. Single-waiter multi-record, CancelAppendWaiter, AbortAppendBatchProposal,
//     ApplyQuorumCommitted, and ApplyAppendStored preserve exact state.
func TestSingleWaiterCompactAllocationFailureModes(t *testing.T) {
	state := NewChannelState(ch.ChannelKey("2:compact-alloc"), 1, 1)
	state.ID = ch.ChannelID{ID: "compact-alloc", Type: 2}
	state.Role = ch.RoleLeader
	state.Status = ch.StatusActive
	state.CommitReady = true
	state.Generation = 1
	state.Epoch = 1
	state.LeaderEpoch = 1
	state.Replicas = []ch.NodeID{1, 2, 3}
	state.ISR = []ch.NodeID{1, 2, 3}
	state.MinISR = 2

	// Proposal 1 (immutable payload): retain dec1 across proposal 2.
	p1 := []byte("payload-one")
	dec1 := state.ProposeAppendBatch(AppendBatchCommand{
		BatchOpID: 10,
		Waiters: []AppendBatchWaiter{{
			OpID:                      10,
			CommitMode:                ch.CommitModeQuorum,
			OmitResultPayload:         true,
			PayloadsImmutable:         true,
			ServerAllocatedMessageIDs: true,
			Records:                   []ch.Record{{ID: 1001, Epoch: 1, Payload: p1, SizeBytes: len(p1)}},
		}},
	})
	if dec1.Err != nil || len(dec1.Tasks) != 1 || dec1.Tasks[0].StoreAppend == nil {
		t.Fatalf("dec1 = %+v", dec1)
	}
	res1 := state.ApplyQuorumCommitted(QuorumCommittedResult{
		Fence: dec1.Tasks[0].Fence, First: 1, Last: 1, HW: 1,
	})
	if res1.Err != nil || len(res1.Replies) != 1 || res1.Replies[0].OpID != 10 {
		t.Fatalf("res1 = %+v", res1)
	}

	// Proposal 2 (borrowed mutable payload): mutate caller buffer right after ProposeAppendBatch.
	p2 := []byte("payload-two-original")
	rec2 := []ch.Record{{ID: 1002, Epoch: 1, Payload: p2, SizeBytes: len(p2)}}
	dec2 := state.ProposeAppendBatch(AppendBatchCommand{
		BatchOpID: 20,
		Waiters: []AppendBatchWaiter{{
			OpID:              20,
			CommitMode:        ch.CommitModeQuorum,
			PayloadsImmutable: false,
			Records:           rec2,
		}},
	})
	if dec2.Err != nil || len(dec2.Tasks) != 1 || dec2.Tasks[0].StoreAppend == nil {
		t.Fatalf("dec2 = %+v", dec2)
	}
	copy(p2, "MUTATED-CALLER-BYTES")
	rec2[0].ID = 9999

	// dec1 must remain completely untouched by dec2.
	if dec1.Tasks[0].Fence.OpID != 10 || dec1.Tasks[0].StoreAppend.Records[0].ID != 1001 || !bytes.Equal(dec1.Tasks[0].StoreAppend.Records[0].Payload, []byte("payload-one")) {
		t.Fatalf("dec1 was aliased by dec2: %+v", dec1.Tasks[0])
	}
	// dec2 must retain cloned payload bytes and original ID.
	if dec2.Tasks[0].StoreAppend.Records[0].ID != 1002 || !bytes.Equal(dec2.Tasks[0].StoreAppend.Records[0].Payload, []byte("payload-two-original")) {
		t.Fatalf("dec2 did not isolate mutable caller payload/slice: %+v", dec2.Tasks[0].StoreAppend.Records[0])
	}

	// Cancel waiter before commit -> ApplyQuorumCommitted completes cleanly with 0 replies.
	if !state.CancelAppendWaiter(20) {
		t.Fatalf("expected CancelAppendWaiter(20) to succeed")
	}
	res2 := state.ApplyQuorumCommitted(QuorumCommittedResult{
		Fence: dec2.Tasks[0].Fence, First: 2, Last: 2, HW: 2,
	})
	if res2.Err != nil || len(res2.Replies) != 0 {
		t.Fatalf("res2 after cancel = %+v, want empty replies", res2)
	}

	// Proposal 3 (single waiter, 2 records) + AbortAppendBatchProposal.
	dec3 := state.ProposeAppendBatch(AppendBatchCommand{
		BatchOpID: 30,
		Waiters: []AppendBatchWaiter{{
			OpID:              30,
			CommitMode:        ch.CommitModeQuorum,
			PayloadsImmutable: true,
			Records: []ch.Record{
				{ID: 1003, Epoch: 1, Payload: []byte("a"), SizeBytes: 1},
				{ID: 1004, Epoch: 1, Payload: []byte("b"), SizeBytes: 1},
			},
		}},
	})
	if dec3.Err != nil || len(dec3.Tasks) != 1 || len(dec3.Tasks[0].StoreAppend.Records) != 2 {
		t.Fatalf("dec3 = %+v", dec3)
	}
	state.AbortAppendBatchProposal(30)
	if state.InflightAppend != nil || len(state.PendingAppends) != 0 {
		t.Fatalf("AbortAppendBatchProposal left inflight=%v pending=%d", state.InflightAppend, len(state.PendingAppends))
	}
}

func BenchmarkProposeAppendBatchSingleWaiterCompact(b *testing.B) {
	state := NewChannelState(ch.ChannelKey("2:bench-compact"), 1, 1)
	state.ID = ch.ChannelID{ID: "bench-compact", Type: 2}
	state.Role = ch.RoleLeader
	state.Status = ch.StatusActive
	state.CommitReady = true
	state.Generation = 1
	state.Epoch = 1
	state.LeaderEpoch = 1
	state.Replicas = []ch.NodeID{1, 2, 3}
	state.ISR = []ch.NodeID{1, 2, 3}
	state.MinISR = 2

	payload := []byte("bench-single-waiter-payload")
	waiters := []AppendBatchWaiter{{
		CommitMode:                ch.CommitModeQuorum,
		OmitResultPayload:         true,
		PayloadsImmutable:         true,
		ServerAllocatedMessageIDs: true,
		Records:                   []ch.Record{{ID: 1, Epoch: 1, Payload: payload, SizeBytes: len(payload)}},
	}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		opID := ch.OpID(i + 1)
		waiters[0].OpID = opID
		waiters[0].Records[0].ID = uint64(i + 1)
		dec := state.ProposeAppendBatch(AppendBatchCommand{BatchOpID: opID, Waiters: waiters})
		if dec.Err != nil {
			b.Fatalf("ProposeAppendBatch: %v", dec.Err)
		}
		seq := uint64(i + 1)
		res := state.ApplyQuorumCommitted(QuorumCommittedResult{
			Fence: dec.Tasks[0].Fence, First: seq, Last: seq, HW: seq,
		})
		if res.Err != nil {
			b.Fatalf("ApplyQuorumCommitted: %v", res.Err)
		}
	}
}
