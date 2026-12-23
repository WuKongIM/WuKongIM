package raftlog

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/cockroachdb/pebble/v2"
	"go.etcd.io/raft/v3/raftpb"
)

type spyWriteOp struct {
	gotScope Scope
	gotStore *pebbleStore
}

func (o *spyWriteOp) apply(_ *pebble.Batch, _ *scopeWriteState, store *pebbleStore) error {
	o.gotScope = store.scope
	o.gotStore = store
	return nil
}

// TestRaftlogWriteWorkerBatchReuseOptContract defines all failure modes for
// single-worker *pebble.Batch reuse in pkg/raftlog/pebble_writer.go before
// implementation:
//  1. Healthy batch reuse: consecutive flushWriteRequestsWithScratch calls on
//     one writeWorkerScratch reuse the exact same *pebble.Batch pointer and
//     durably persist/reload every entry and HardState cleanly.
//  2. Error disposal: when writeCommitTestHook fails (or commit fails),
//     scratch.batch MUST be closed and set to nil (never reused across errors),
//     and subsequent healthy flushes allocate a fresh batch and succeed.
//  3. Oversized batch disposal: flushing an entry exceeding
//     maxRetainedRaftWriteBatchBytes (256 KiB) MUST close and nil scratch.batch
//     rather than pinning oversized Pebble batch memory.
//  4. Clean close hygiene: DB.Close() closes the worker and its reusable batch
//     with zero Pebble leak errors.
func TestRaftlogWriteWorkerBatchReuseOptContract(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir, Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Fatalf("db.Close: %v", err)
		}
	}()

	scope := Scope{Kind: ScopeSlot, ID: 1}
	scratch := writeWorkerScratch{
		stateCache: make(map[Scope]*scopeWriteState, 4),
		stateBuf:   make([]scopeWriteState, 0, 4),
		marshalBuf: make([]byte, 0, 4096),
	}
	defer scratch.closeBatch()

	makeReq := func(idx uint64, payload []byte) *writeRequest {
		hs := raftpb.HardState{Term: 1, Vote: 1, Commit: idx}
		return &writeRequest{
			scope:           scope,
			kind:            writeOpSave,
			inlineHardState: hs,
			save: saveOp{
				state: persistentWriteState{
					HardState: &hs,
					Entries:   []raftpb.Entry{{Term: 1, Index: idx, Data: payload}},
				},
			},
		}
	}

	// 1. Healthy consecutive flushes reuse the exact same *pebble.Batch pointer.
	if err := db.flushWriteRequestsWithScratch([]*writeRequest{makeReq(1, []byte("e1"))}, &scratch); err != nil {
		t.Fatalf("flush 1: %v", err)
	}
	firstBatch := scratch.batch
	if firstBatch == nil {
		t.Fatal("scratch.batch is nil after healthy flush; expected reusable *pebble.Batch")
	}

	if err := db.flushWriteRequestsWithScratch([]*writeRequest{makeReq(2, []byte("e2"))}, &scratch); err != nil {
		t.Fatalf("flush 2: %v", err)
	}
	if scratch.batch != firstBatch {
		t.Fatalf("scratch.batch changed across healthy flushes: got %p want %p", scratch.batch, firstBatch)
	}
	if scratch.store != (pebbleStore{}) {
		t.Fatalf("scratch.store not cleared after flush: %+v", scratch.store)
	}

	// Custom writeOp receives &scratch.store without per-request heap escape and clears it after flush.
	spy := &spyWriteOp{}
	if err := db.flushWriteRequestsWithScratch([]*writeRequest{{scope: scope, kind: writeOpCustom, op: spy}}, &scratch); err != nil {
		t.Fatalf("custom writeOp flush: %v", err)
	}
	if spy.gotScope != scope || spy.gotStore != &scratch.store {
		t.Fatalf("custom writeOp store mismatch: scope=%+v ptr=%p want %p", spy.gotScope, spy.gotStore, &scratch.store)
	}
	if scratch.store != (pebbleStore{}) {
		t.Fatalf("scratch.store not cleared after custom writeOp flush: %+v", scratch.store)
	}

	// Verify both entries were durably persisted and reload identically.
	store := db.For(scope)
	entries, err := store.Entries(context.Background(), 1, 3, 1<<20)
	if err != nil || len(entries) != 2 || !bytes.Equal(entries[0].Data, []byte("e1")) || !bytes.Equal(entries[1].Data, []byte("e2")) {
		t.Fatalf("Entries(1,3) = (%+v, %v), want e1/e2", entries, err)
	}

	// 2. Commit error MUST dispose (close & nil) scratch.batch so tainted state is never reused.
	hookErr := errors.New("injected commit failure")
	db.writeCommitTestHook = func() error { return hookErr }
	if err := db.flushWriteRequestsWithScratch([]*writeRequest{makeReq(3, []byte("e3-fail"))}, &scratch); !errors.Is(err, hookErr) {
		t.Fatalf("failed flush err = %v, want %v", err, hookErr)
	}
	db.writeCommitTestHook = nil
	if scratch.batch != nil {
		t.Fatal("scratch.batch must be nil after failed flush")
	}

	// Subsequent healthy flush allocates a fresh batch and persists entry 3 cleanly.
	if err := db.flushWriteRequestsWithScratch([]*writeRequest{makeReq(3, []byte("e3-ok"))}, &scratch); err != nil {
		t.Fatalf("recovery flush 3: %v", err)
	}
	if scratch.batch == nil {
		t.Fatal("scratch.batch should be populated after recovery healthy flush")
	}

	// 3. Oversized flush (> maxRetainedRaftWriteBatchBytes) MUST dispose scratch.batch.
	bigPayload := bytes.Repeat([]byte("Z"), maxRetainedRaftWriteBatchBytes+4096)
	if err := db.flushWriteRequestsWithScratch([]*writeRequest{makeReq(4, bigPayload)}, &scratch); err != nil {
		t.Fatalf("oversized flush 4: %v", err)
	}
	if scratch.batch != nil {
		t.Fatal("scratch.batch must be closed and nil after oversized flush")
	}

	entries, err = store.Entries(context.Background(), 3, 5, 2<<20)
	if err != nil || len(entries) != 2 || !bytes.Equal(entries[0].Data, []byte("e3-ok")) || len(entries[1].Data) != len(bigPayload) {
		t.Fatalf("Entries(3,5) = (len=%d, err=%v)", len(entries), err)
	}
}
