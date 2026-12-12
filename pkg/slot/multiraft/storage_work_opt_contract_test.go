package multiraft

import (
	"bytes"
	"testing"

	"go.etcd.io/raft/v3/raftpb"
)

func TestCloneStorageMessageIntoDetachesAndSpills(t *testing.T) {
	t.Run("inline single response and two entries remain completely detached", func(t *testing.T) {
		var respBuf [1]raftpb.Message
		var entryBuf [2]raftpb.Entry
		src := raftpb.Message{
			Type:    raftpb.MsgStorageAppend,
			Term:    5,
			Context: []byte("ctx-1"),
			Entries: []raftpb.Entry{
				{Index: 10, Term: 5, Data: []byte("entry-a")},
				{Index: 11, Term: 5, Data: []byte("entry-b")},
			},
			Responses: []raftpb.Message{
				{Type: raftpb.MsgStorageAppendResp, To: 1, Index: 11, Context: []byte("rctx")},
			},
		}

		cloned := cloneStorageMessageInto(src, respBuf[:0], entryBuf[:0])
		// Mutate every source slice in place to verify isolation.
		src.Context[0] = 'X'
		src.Entries[0].Data[0] = 'X'
		src.Entries[1].Data[0] = 'X'
		src.Entries[0].Index = 999
		src.Responses[0].To = 999
		src.Responses[0].Context[0] = 'X'

		if !bytes.Equal(cloned.Context, []byte("ctx-1")) {
			t.Fatalf("cloned.Context mutated: %q", cloned.Context)
		}
		if len(cloned.Entries) != 2 || cloned.Entries[0].Index != 10 || !bytes.Equal(cloned.Entries[0].Data, []byte("entry-a")) || !bytes.Equal(cloned.Entries[1].Data, []byte("entry-b")) {
			t.Fatalf("cloned.Entries mutated: %+v", cloned.Entries)
		}
		if len(cloned.Responses) != 1 || cloned.Responses[0].To != 1 || !bytes.Equal(cloned.Responses[0].Context, []byte("rctx")) {
			t.Fatalf("cloned.Responses mutated: %+v", cloned.Responses)
		}
		// Ensure append/apply data sub-slices are capacity-isolated.
		if cap(cloned.Entries[0].Data) != len(cloned.Entries[0].Data) {
			t.Fatalf("cloned.Entries[0].Data cap=%d want len=%d", cap(cloned.Entries[0].Data), len(cloned.Entries[0].Data))
		}
	})

	t.Run("spill above inline capacity allocates safely without aliasing", func(t *testing.T) {
		var respBuf [1]raftpb.Message
		var entryBuf [2]raftpb.Entry
		src := raftpb.Message{
			Type: raftpb.MsgStorageAppend,
			Entries: []raftpb.Entry{
				{Index: 1, Term: 1, Data: []byte("a")},
				{Index: 2, Term: 1, Data: []byte("b")},
				{Index: 3, Term: 1, Data: []byte("c")},
			},
			Responses: []raftpb.Message{
				{Type: raftpb.MsgStorageAppendResp, To: 1, Index: 3},
				{Type: raftpb.MsgApp, To: 2, Index: 3},
			},
		}
		cloned := cloneStorageMessageInto(src, respBuf[:0], entryBuf[:0])
		if len(cloned.Entries) != 3 || len(cloned.Responses) != 2 {
			t.Fatalf("spilled lengths = (%d, %d), want (3, 2)", len(cloned.Entries), len(cloned.Responses))
		}
		src.Entries[2].Data[0] = 'Z'
		src.Responses[1].To = 99
		if !bytes.Equal(cloned.Entries[2].Data, []byte("c")) || cloned.Responses[1].To != 2 {
			t.Fatalf("spilled clone aliased source: %+v", cloned)
		}
	})

	t.Run("empty slices stay nil", func(t *testing.T) {
		var respBuf [1]raftpb.Message
		var entryBuf [2]raftpb.Entry
		cloned := cloneStorageMessageInto(raftpb.Message{Type: raftpb.MsgStorageAppend}, respBuf[:0], entryBuf[:0])
		if cloned.Context != nil || cloned.Entries != nil || cloned.Responses != nil {
			t.Fatalf("expected nil empty slices, got %+v", cloned)
		}
	})

	t.Run("inline response-only clone performs zero heap allocations", func(t *testing.T) {
		var w storageWork
		src := raftpb.Message{
			Type: raftpb.MsgStorageAppend,
			Term: 2,
			Responses: []raftpb.Message{
				{Type: raftpb.MsgStorageAppendResp, To: 1, Term: 2, Index: 5},
			},
		}
		allocs := testing.AllocsPerRun(100, func() {
			w.append = cloneStorageMessageInto(src, w.inlineResp[:0], w.inlineEntries[:0])
		})
		if allocs != 0 {
			t.Fatalf("cloneStorageMessageInto(response-only) allocs = %.1f, want 0", allocs)
		}
	})
}

func TestStorageBudgetReserveIntoAndInlineCompletions(t *testing.T) {
	budget, err := newStorageBudget(2, 2)
	if err != nil {
		t.Fatalf("newStorageBudget() error = %v", err)
	}
	g := &slot{}

	var w1, w2, w3 storageWork
	l1, ok := budget.reserveIntoWithReason(&w1.inlineLease, g, 100, storageAppendPart|storageApplyPart, nil)
	if !ok || l1 != &w1.inlineLease {
		t.Fatalf("reserveInto #1 failed: ok=%v l1=%p want=%p", ok, l1, &w1.inlineLease)
	}
	l2, ok := budget.reserveIntoWithReason(&w2.inlineLease, g, 200, storageAppendPart, nil)
	if !ok || l2 != &w2.inlineLease {
		t.Fatalf("reserveInto #2 failed: ok=%v", ok)
	}
	var reject uint8
	l3, ok := budget.reserveIntoWithReason(&w3.inlineLease, g, 50, storageAppendPart, &reject)
	if ok || l3 != nil || reject&1 == 0 {
		t.Fatalf("reserveInto #3 = (%v, %v, reject=%d), want slot-count rejection", l3, ok, reject)
	}
	if w3.inlineLease != (storageLease{}) {
		t.Fatalf("rejected reserveInto mutated dst lease: %+v", w3.inlineLease)
	}

	// Completing only append part must retain budget until apply part completes.
	l1.complete(storageAppendPart)
	if budget.used.count != 2 || budget.used.bytes != 300 {
		t.Fatalf("after partial complete used = %+v, want count=2 bytes=300", budget.used)
	}
	// Duplicate part completion must not refund early.
	l1.complete(storageAppendPart)
	if budget.used.count != 2 || budget.used.bytes != 300 {
		t.Fatalf("after duplicate partial complete used = %+v, want count=2 bytes=300", budget.used)
	}
	l1.complete(storageApplyPart)
	l2.retire()
	l2.retire() // idempotent
	if budget.used.count != 0 || budget.used.bytes != 0 || len(budget.slots) != 0 {
		t.Fatalf("after full release used = %+v slots=%d, want zero", budget.used, len(budget.slots))
	}

	// Inline storageCompletions reuse: spill above inline cap then shrink back and clear references.
	for i := 0; i < storageSlotOwners+2; i++ {
		w := &storageWork{slot: g}
		l, ok := budget.reserveIntoWithReason(&w.inlineLease, g, 10, storageAppendPart, nil)
		if !ok {
			// Exceeds slotCount=2, just test completion slice directly with nil lease.
			w.lease = nil
		} else {
			w.lease = l
		}
		g.publishStorageCompletion(storageCompletion{work: w, part: storageAppendPart})
	}
	if len(g.storageCompletions) != storageSlotOwners+2 {
		t.Fatalf("len(storageCompletions) = %d, want %d", len(g.storageCompletions), storageSlotOwners+2)
	}
	g.retireStorageCompletions()
	if len(g.storageCompletions) != 0 {
		t.Fatalf("len(storageCompletions) after retire = %d, want 0", len(g.storageCompletions))
	}
	if cap(g.storageCompletions) != storageSlotOwners {
		t.Fatalf("cap(storageCompletions) after retire = %d, want inline cap %d", cap(g.storageCompletions), storageSlotOwners)
	}
	for i := range g.inlineStorageCompletions {
		if g.inlineStorageCompletions[i].work != nil {
			t.Fatalf("inlineStorageCompletions[%d] retained work pointer", i)
		}
	}

	// Steady-state publish + pop on inline array must allocate 0 times.
	w := &storageWork{slot: g}
	allocs := testing.AllocsPerRun(100, func() {
		g.publishStorageCompletion(storageCompletion{work: w, part: storageAppendPart})
		g.mu.Lock()
		g.storageCompletions[0] = storageCompletion{}
		g.storageCompletions = g.inlineStorageCompletions[:0]
		g.mu.Unlock()
	})
	if allocs != 0 {
		t.Fatalf("inline publishStorageCompletion allocs = %.1f, want 0", allocs)
	}
}
