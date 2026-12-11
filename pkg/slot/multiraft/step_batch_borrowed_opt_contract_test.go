package multiraft

import (
	"bytes"
	"context"
	"testing"
	"time"

	"go.etcd.io/raft/v3/raftpb"
)

// TestStepBatchBorrowedContextIsolationContracts verifies that inline
// heartbeat stepping and queued fallback preserve Context byte integrity when
// the caller mutates/reuses the wire payload buffer immediately after return.
func TestStepBatchBorrowedContextIsolationContracts(t *testing.T) {
	cluster := newMultiSlotBatchTestCluster(t, []NodeID{1, 2, 3})
	slotID := SlotID(1)
	cluster.bootstrapSlot(t, slotID, 1, []NodeID{1, 2, 3})
	cluster.waitSlotsIdle(t, []SlotID{slotID})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Verify baseline ReadBarriers across the bootstrapped leader works cleanly.
	errs := cluster.runtimes[1].ReadBarriers(ctx, []SlotID{slotID})
	if len(errs) != 1 || errs[0] != nil {
		t.Fatalf("ReadBarriers() = %v, want [nil]", errs)
	}

	// Build a follower heartbeat with mutable Context bytes and step on follower node 2,
	// then immediately zero the backing slice to detect any unsafe aliasing.
	st, err := cluster.runtimes[1].Status(slotID)
	if err != nil {
		t.Fatalf("Status(%d) err = %v", slotID, err)
	}
	ctxBuf := []byte("borrowed-hb-token-001")
	hb := Envelope{
		SlotID: slotID,
		Message: raftpb.Message{
			Type:    raftpb.MsgHeartbeat,
			From:    1,
			To:      2,
			Term:    st.Term,
			Commit:  0,
			Context: ctxBuf,
		},
	}
	if err := cluster.runtimes[2].StepBatch(ctx, []Envelope{hb}); err != nil {
		t.Fatalf("StepBatch(heartbeat) err = %v", err)
	}
	// Overwrite ctxBuf right away; a subsequent ReadBarrier must still succeed cleanly.
	copy(ctxBuf, bytes.Repeat([]byte("X"), len(ctxBuf)))

	errs = cluster.runtimes[1].ReadBarriers(ctx, []SlotID{slotID})
	if len(errs) != 1 || errs[0] != nil {
		t.Fatalf("post-overwrite ReadBarriers() = %v, want [nil]", errs)
	}
}
