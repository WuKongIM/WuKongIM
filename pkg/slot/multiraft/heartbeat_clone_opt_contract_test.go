package multiraft

import (
	"bytes"
	"testing"

	"go.etcd.io/raft/v3/raftpb"
)

// TestCloneMessageContextOwnershipContract verifies that clonePayloads=true
// deep-copies Message.Context (preventing caller mutation leaks), while
// clonePayloads=false preserves exact Context bytes for owning transports.
func TestCloneMessageContextOwnershipContract(t *testing.T) {
	t.Parallel()

	origCtx := []byte("read-ctx-0123")
	orig := raftpb.Message{
		Type:    raftpb.MsgHeartbeat,
		From:    1,
		To:      2,
		Term:    7,
		Commit:  42,
		Context: origCtx,
	}

	deep := cloneMessage(orig, true)
	if !bytes.Equal(deep.Context, origCtx) {
		t.Fatalf("deep clone Context mismatch: got %q want %q", deep.Context, origCtx)
	}
	deep.Context[0] = 'X'
	if !bytes.Equal(orig.Context, []byte("read-ctx-0123")) {
		t.Fatalf("deep clone mutated original Context: %q", orig.Context)
	}

	borrowed := cloneMessage(orig, false)
	if !bytes.Equal(borrowed.Context, origCtx) {
		t.Fatalf("borrowed clone Context mismatch: got %q want %q", borrowed.Context, origCtx)
	}
	if &borrowed.Context[0] != &origCtx[0] {
		t.Fatalf("expected MsgHeartbeat Context to avoid copy when clonePayloads=false")
	}

	respOrig := raftpb.Message{Type: raftpb.MsgHeartbeatResp, From: 2, To: 1, Term: 7, Context: origCtx}
	respBorrowed := cloneMessage(respOrig, false)
	if &respBorrowed.Context[0] != &origCtx[0] {
		t.Fatalf("expected MsgHeartbeatResp Context to avoid copy when clonePayloads=false")
	}

	// Non-heartbeat messages still deep-clone Context even when clonePayloads=false.
	appOrig := raftpb.Message{Type: raftpb.MsgApp, From: 1, To: 2, Term: 7, Context: append([]byte(nil), origCtx...)}
	appCloned := cloneMessage(appOrig, false)
	appOrig.Context[0] = 'Y'
	if !bytes.Equal(appCloned.Context, origCtx) {
		t.Fatalf("MsgApp Context must remain deep-cloned even when clonePayloads=false")
	}

	empty := raftpb.Message{Type: raftpb.MsgHeartbeat, From: 1, To: 2, Term: 7}
	if got := cloneMessage(empty, false); got.Context != nil {
		t.Fatalf("expected nil Context for empty message, got %q", got.Context)
	}
	if got := cloneMessage(empty, true); got.Context != nil {
		t.Fatalf("expected nil Context for empty deep message, got %q", got.Context)
	}
}

func BenchmarkCloneMessageHeartbeat(b *testing.B) {
	msg := raftpb.Message{
		Type:    raftpb.MsgHeartbeat,
		From:    1,
		To:      2,
		Term:    7,
		Commit:  1024,
		Context: []byte("rb-000000012"),
	}
	b.Run("clonePayloads_false", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			_ = cloneMessage(msg, false)
		}
	})
	b.Run("clonePayloads_true", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			_ = cloneMessage(msg, true)
		}
	})
}

func BenchmarkWrapMessagesHeartbeatBatch8(b *testing.B) {
	msgs := make([]raftpb.Message, 8)
	for i := range msgs {
		msgs[i] = raftpb.Message{
			Type:    raftpb.MsgHeartbeat,
			From:    1,
			To:      uint64(2 + (i % 2)),
			Term:    9,
			Commit:  uint64(1000 + i),
			Context: []byte("rb-000000099"),
		}
	}
	b.Run("owning_transport", func(b *testing.B) {
		dst := make([]Envelope, 0, 16)
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			dst = appendWrappedMessagesWithPayloadMode(dst[:0], 1, msgs, !transportOwnsReadyMessagePayloads(owningPayloadTransport{}))
		}
	})
	b.Run("non_owning_transport", func(b *testing.B) {
		dst := make([]Envelope, 0, 16)
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			dst = appendWrappedMessagesWithPayloadMode(dst[:0], 1, msgs, true)
		}
	})
}
