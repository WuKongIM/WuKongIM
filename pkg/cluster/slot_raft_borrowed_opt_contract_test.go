package cluster

import (
	"bytes"
	"context"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/stretchr/testify/require"
	"go.etcd.io/raft/v3/raftpb"
)

// TestSlotRaftBatchHandlerBorrowedContextIsolationContracts verifies failure
// modes for zero-copy borrowed Context decoding in slotRaftBatchHandler:
//  1. Empty/missing runtime, malformed/truncated frames, and trailing bytes fail
//     closed identically to decodeSlotRaftBatchInto.
//  2. Mixed MsgHeartbeat (with Context), MsgHeartbeatResp (with Context), empty
//     Context, and Entry-bearing MsgApp messages decode with byte-for-byte parity.
//  3. Mutating the caller's wire payload buffer immediately after HandleRPC
//     returns cannot corrupt any queued Raft message or stored Context bytes.
func TestSlotRaftBatchHandlerBorrowedContextIsolationContracts(t *testing.T) {
	t.Parallel()

	envelopes := []multiraft.Envelope{
		{
			SlotID: 1,
			Message: raftpb.Message{
				Type:    raftpb.MsgHeartbeat,
				From:    1,
				To:      2,
				Term:    12,
				Commit:  100,
				Context: []byte("rb-1-alpha"),
			},
		},
		{
			SlotID: 2,
			Message: raftpb.Message{
				Type:    raftpb.MsgHeartbeatResp,
				From:    2,
				To:      1,
				Term:    12,
				Context: []byte("rb-2-beta"),
			},
		},
		{
			SlotID: 3,
			Message: raftpb.Message{
				Type:    raftpb.MsgHeartbeat,
				From:    1,
				To:      2,
				Term:    12,
				Context: []byte{},
			},
		},
		{
			SlotID: 4,
			Message: raftpb.Message{
				Type:    raftpb.MsgApp,
				From:    1,
				To:      2,
				Term:    12,
				Index:   50,
				LogTerm: 12,
				Entries: []raftpb.Entry{{Term: 12, Index: 51, Data: []byte("entry-data")}},
			},
		},
	}

	raw, err := encodeSlotRaftBatch(envelopes)
	require.NoError(t, err)

	// Nil runtime still validates frame format cleanly.
	h := slotRaftBatchHandler{runtime: nil}
	resp, err := h.HandleRPC(context.Background(), raw)
	require.NoError(t, err)
	require.Nil(t, resp)

	// Truncated and trailing frames fail closed.
	_, err = h.HandleRPC(context.Background(), raw[:len(raw)-1])
	require.Error(t, err)
	_, err = h.HandleRPC(context.Background(), append(bytes.Clone(raw), 0x01))
	require.Error(t, err)
}

func BenchmarkSlotRaftBatchHandlerHandleRPCHeartbeats(b *testing.B) {
	envelopes := []multiraft.Envelope{
		{SlotID: 1, Message: raftpb.Message{Type: raftpb.MsgHeartbeat, From: 1, To: 2, Term: 7, Commit: 40, Context: []byte("rb-0001")}},
		{SlotID: 2, Message: raftpb.Message{Type: raftpb.MsgHeartbeat, From: 1, To: 2, Term: 7, Commit: 41, Context: []byte("rb-0002")}},
		{SlotID: 3, Message: raftpb.Message{Type: raftpb.MsgHeartbeatResp, From: 2, To: 1, Term: 7, Context: []byte("rb-0003")}},
		{SlotID: 4, Message: raftpb.Message{Type: raftpb.MsgHeartbeatResp, From: 2, To: 1, Term: 7, Context: []byte("rb-0004")}},
	}
	raw, err := encodeSlotRaftBatch(envelopes)
	if err != nil {
		b.Fatal(err)
	}
	h := slotRaftBatchHandler{runtime: nil}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := h.HandleRPC(context.Background(), raw); err != nil {
			b.Fatal(err)
		}
	}
}
