package multiraft

import (
	"testing"

	"go.etcd.io/raft/v3/raftpb"
)

func TestSubmittedQueueReusePreservesFIFOAndClearsRefs(t *testing.T) {
	g := &slot{}

	// Repeated single-item publish + track cycles must preserve exact FIFO and not leak refs.
	for i := uint64(1); i <= 64; i++ {
		fut := newFuture(nil)
		g.publishSubmittedFuture(fut, false)
		g.trackReadyEntries([]raftpb.Entry{{Index: i, Term: 1, Type: raftpb.EntryNormal, Data: []byte("cmd")}})
		g.mu.Lock()
		if len(g.submittedProposals) != 0 {
			g.mu.Unlock()
			t.Fatalf("iter %d: len(submittedProposals) = %d, want 0", i, len(g.submittedProposals))
		}
		if tf, ok := g.pendingProposals[i]; !ok || tf.future != fut || tf.term != 1 {
			g.mu.Unlock()
			t.Fatalf("iter %d: unexpected pendingProposals = %+v", i, g.pendingProposals)
		}
		delete(g.pendingProposals, i)
		g.mu.Unlock()
	}

	// Burst of multiple proposals and partial tracks must maintain strict FIFO order.
	f1, f2, f3 := newFuture(nil), newFuture(nil), newFuture(nil)
	g.publishSubmittedFuture(f1, false)
	g.publishSubmittedFuture(f2, false)
	g.publishSubmittedFuture(f3, false)
	g.trackReadyEntries([]raftpb.Entry{
		{Index: 100, Term: 2, Type: raftpb.EntryNormal, Data: []byte("a")},
		{Index: 101, Term: 2, Type: raftpb.EntryNormal, Data: []byte("b")},
	})
	g.mu.Lock()
	if len(g.submittedProposals) != 1 || g.submittedProposals[0] != f3 {
		g.mu.Unlock()
		t.Fatalf("after partial track submittedProposals = %v, want [f3]", g.submittedProposals)
	}
	g.mu.Unlock()
	g.trackReadyEntries([]raftpb.Entry{
		{Index: 102, Term: 2, Type: raftpb.EntryNormal, Data: []byte("c")},
	})
	g.mu.Lock()
	if len(g.submittedProposals) != 0 {
		g.mu.Unlock()
		t.Fatalf("after full track submittedProposals = %d, want 0", len(g.submittedProposals))
	}
	if g.pendingProposals[100].future != f1 || g.pendingProposals[101].future != f2 || g.pendingProposals[102].future != f3 {
		g.mu.Unlock()
		t.Fatalf("FIFO order violated: %+v", g.pendingProposals)
	}
	clear(g.pendingProposals)
	g.mu.Unlock()

	// Config proposals follow the same FIFO invariant.
	c1, c2 := newFuture(nil), newFuture(nil)
	g.publishSubmittedFuture(c1, true)
	g.publishSubmittedFuture(c2, true)
	g.trackReadyEntries([]raftpb.Entry{
		{Index: 200, Term: 2, Type: raftpb.EntryConfChangeV2, Data: []byte("cc1")},
		{Index: 201, Term: 2, Type: raftpb.EntryConfChangeV2, Data: []byte("cc2")},
	})
	g.mu.Lock()
	if len(g.submittedConfigs) != 0 {
		g.mu.Unlock()
		t.Fatalf("submittedConfigs = %d, want 0", len(g.submittedConfigs))
	}
	if g.pendingConfigs[200].future != c1 || g.pendingConfigs[201].future != c2 {
		g.mu.Unlock()
		t.Fatalf("config FIFO violated: %+v", g.pendingConfigs)
	}
	g.mu.Unlock()
}

func BenchmarkPublishAndBindSubmittedProposal(b *testing.B) {
	g := &slot{}
	entries := []raftpb.Entry{{Index: 1, Term: 1, Type: raftpb.EntryNormal, Data: []byte("x")}}
	fut := newFuture(nil)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		g.publishSubmittedFuture(fut, false)
		g.trackReadyEntries(entries)
		delete(g.pendingProposals, 1)
	}
}
