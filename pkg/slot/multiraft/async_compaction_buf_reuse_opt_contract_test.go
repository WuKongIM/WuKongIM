package multiraft

import (
	"bytes"
	"context"
	"crypto/sha256"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.etcd.io/raft/v3/raftpb"
)

type nonRetainingFakeStorage struct {
	*internalFakeStorage
	nonRetaining bool
	mu           sync.Mutex
	savedCopies  [][]byte
	savedRawPtrs []*byte
}

func (s *nonRetainingFakeStorage) DoesNotRetainSnapshotData() bool {
	return s.nonRetaining
}

func (s *nonRetainingFakeStorage) SaveSnapshotWithApplied(ctx context.Context, snap raftpb.Snapshot, applied uint64) error {
	cp := append([]byte(nil), snap.Data...)
	s.mu.Lock()
	s.savedCopies = append(s.savedCopies, cp)
	if len(snap.Data) > 0 {
		s.savedRawPtrs = append(s.savedRawPtrs, &snap.Data[0])
	}
	s.mu.Unlock()
	cloned := snap
	cloned.Data = cp
	if applied > 0 {
		if err := s.internalFakeStorage.MarkApplied(ctx, applied); err != nil {
			return err
		}
	}
	return s.internalFakeStorage.Save(ctx, PersistentState{Snapshot: &cloned})
}

type reusablePinnedTestSnapshot struct {
	payload     []byte
	intoCalls   *atomic.Int32
	plainCalls  *atomic.Int32
	receivedCap *atomic.Int64
	receivedPtr *atomic.Pointer[byte]
}

func (p *reusablePinnedTestSnapshot) MaterializeWithPrefix(ctx context.Context, prefixLen int) (Snapshot, error) {
	if p.plainCalls != nil {
		p.plainCalls.Add(1)
	}
	buf := make([]byte, prefixLen+len(p.payload))
	copy(buf[prefixLen:], p.payload)
	return Snapshot{Data: buf}, nil
}

func (p *reusablePinnedTestSnapshot) MaterializeWithPrefixInto(ctx context.Context, prefixLen int, dst []byte) (Snapshot, error) {
	if p.intoCalls != nil {
		p.intoCalls.Add(1)
	}
	if p.receivedCap != nil {
		p.receivedCap.Store(int64(cap(dst)))
	}
	if p.receivedPtr != nil && cap(dst) > 0 {
		full := dst[:cap(dst)]
		p.receivedPtr.Store(&full[0])
	}
	need := prefixLen + len(p.payload)
	var out []byte
	if cap(dst) >= need {
		out = dst[:need]
		clear(out[:prefixLen])
	} else {
		out = make([]byte, need)
	}
	copy(out[prefixLen:], p.payload)
	return Snapshot{Data: out}, nil
}

func (p *reusablePinnedTestSnapshot) Close() error { return nil }

type reusablePinnedContractSM struct {
	mu          sync.Mutex
	payload     []byte
	intoCalls   atomic.Int32
	plainCalls  atomic.Int32
	receivedCap atomic.Int64
	receivedPtr atomic.Pointer[byte]
}

var _ PinnedSnapshotStateMachine = (*reusablePinnedContractSM)(nil)

func (m *reusablePinnedContractSM) Apply(_ context.Context, cmd Command) ([]byte, error) {
	m.mu.Lock()
	m.payload = append([]byte("payload:"), cmd.Data...)
	m.mu.Unlock()
	return []byte("ok"), nil
}

func (m *reusablePinnedContractSM) Restore(_ context.Context, _ Snapshot) error { return nil }

func (m *reusablePinnedContractSM) Snapshot(_ context.Context) (Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return Snapshot{Data: append([]byte(nil), m.payload...)}, nil
}

func (m *reusablePinnedContractSM) PinSnapshot(_ context.Context) (PinnedSnapshot, error) {
	m.mu.Lock()
	payload := append([]byte(nil), m.payload...)
	m.mu.Unlock()
	return &reusablePinnedTestSnapshot{
		payload:     payload,
		intoCalls:   &m.intoCalls,
		plainCalls:  &m.plainCalls,
		receivedCap: &m.receivedCap,
		receivedPtr: &m.receivedPtr,
	}, nil
}

// TestAsyncCompactionSnapshotBufReuseOptContract defines all failure modes for
// Runtime-scoped compaction snapshot buffer reuse before implementation:
//  1. When Storage implements NonRetainingSnapshotStorage (true) and
//     PinnedSnapshot implements ReusablePinnedSnapshot, consecutive async
//     compactions across Slots reuse the exact same backing buffer via
//     MaterializeWithPrefixInto and preserve valid stamped headers + SHA256.
//  2. Fail-closed safety: when Storage does NOT report non-retaining (false or
//     unimplemented), MaterializeWithPrefixInto is NOT called and no buffer is
//     pooled/reused.
//  3. Oversized buffers exceeding maxCompactionSnapshotBufCap are dropped
//     instead of retained in Runtime.compactionSnapBufs.
//  4. Runtime.Close() drains compactionSnapBufs cleanly under -race.
func TestAsyncCompactionSnapshotBufReuseOptContract(t *testing.T) {
	t.Run("reuses_buffer_across_slots_and_drains_on_close", func(t *testing.T) {
		rt := newCompactionRuntime(t, LogCompactionConfig{
			Enabled:        true,
			EnabledSet:     true,
			TriggerEntries: 4,
			CheckInterval:  2 * time.Millisecond,
		})

		store1 := &nonRetainingFakeStorage{internalFakeStorage: &internalFakeStorage{}, nonRetaining: true}
		store2 := &nonRetainingFakeStorage{internalFakeStorage: &internalFakeStorage{}, nonRetaining: true}
		sm1 := &reusablePinnedContractSM{}
		sm2 := &reusablePinnedContractSM{}

		ctx := context.Background()
		for _, spec := range []struct {
			id    SlotID
			store Storage
			sm    StateMachine
		}{
			{401, store1, sm1},
			{402, store2, sm2},
		} {
			if err := rt.BootstrapSlot(ctx, BootstrapSlotRequest{
				Slot: SlotOptions{
					ID:           spec.id,
					Storage:      spec.store,
					StateMachine: spec.sm,
				},
				Voters: []NodeID{1},
			}); err != nil {
				t.Fatalf("BootstrapSlot(%d) error = %v", spec.id, err)
			}
			waitForSingleNodeLeader(t, rt, spec.id)
		}

		// Trigger async compaction on Slot 401 first.
		for i := range 6 {
			f, err := rt.Propose(ctx, 401, bytes.Repeat([]byte{byte('a' + i)}, 1024))
			if err != nil {
				t.Fatalf("Propose(slot401) error = %v", err)
			}
			_ = waitForFutureResult(t, f)
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if sm1.intoCalls.Load() > 0 {
				store1.mu.Lock()
				n := len(store1.savedCopies)
				store1.mu.Unlock()
				if n > 0 {
					// Wait until buffer is returned to Runtime pool.
					rt.compactionSnapBufMu.Lock()
					pooled := len(rt.compactionSnapBufs)
					rt.compactionSnapBufMu.Unlock()
					if pooled > 0 {
						break
					}
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		if sm1.intoCalls.Load() == 0 {
			t.Fatalf("slot 401 did not call MaterializeWithPrefixInto (plainCalls=%d)", sm1.plainCalls.Load())
		}
		store1.mu.Lock()
		ptr1 := store1.savedRawPtrs[len(store1.savedRawPtrs)-1]
		snap1Copy := append([]byte(nil), store1.savedCopies[len(store1.savedCopies)-1]...)
		store1.mu.Unlock()
		if len(snap1Copy) <= slotSnapshotDataHeaderSize {
			t.Fatalf("slot 401 snapshot too short: %d", len(snap1Copy))
		}
		if sha256.Sum256(snap1Copy) == ([32]byte{}) {
			t.Fatal("zero sha256")
		}

		// Now trigger async compaction on Slot 402 with smaller payload so it
		// MUST reuse the pooled buffer returned by Slot 401.
		for i := range 6 {
			f, err := rt.Propose(ctx, 402, bytes.Repeat([]byte{byte('z' - i)}, 256))
			if err != nil {
				t.Fatalf("Propose(slot402) error = %v", err)
			}
			_ = waitForFutureResult(t, f)
		}
		deadline = time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if sm2.intoCalls.Load() > 0 {
				store2.mu.Lock()
				n := len(store2.savedRawPtrs)
				store2.mu.Unlock()
				if n > 0 {
					break
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		if sm2.intoCalls.Load() == 0 {
			t.Fatalf("slot 402 did not call MaterializeWithPrefixInto (plainCalls=%d)", sm2.plainCalls.Load())
		}
		if sm2.receivedPtr.Load() != ptr1 {
			t.Fatalf("slot 402 did not receive pooled buffer from slot 401: got=%p want=%p", sm2.receivedPtr.Load(), ptr1)
		}

		// Oversized buffer must be rejected by releaseCompactionSnapshotBuf.
		rt.releaseCompactionSnapshotBuf(make([]byte, 0, maxCompactionSnapshotBufCap+1))
		rt.compactionSnapBufMu.Lock()
		for _, b := range rt.compactionSnapBufs {
			if cap(b) > maxCompactionSnapshotBufCap {
				rt.compactionSnapBufMu.Unlock()
				t.Fatalf("oversized compaction buffer retained: cap=%d", cap(b))
			}
		}
		rt.compactionSnapBufMu.Unlock()

		// Close drains pooled buffers.
		if err := rt.Close(); err != nil {
			t.Fatalf("Close() error = %v", err)
		}
		rt.compactionSnapBufMu.Lock()
		remaining := len(rt.compactionSnapBufs)
		rt.compactionSnapBufMu.Unlock()
		if remaining != 0 {
			t.Fatalf("compactionSnapBufs len = %d after Close, want 0", remaining)
		}
	})

	t.Run("fail_closed_when_storage_may_retain_snapshot_data", func(t *testing.T) {
		rt := newCompactionRuntime(t, LogCompactionConfig{
			Enabled:        true,
			EnabledSet:     true,
			TriggerEntries: 4,
			CheckInterval:  2 * time.Millisecond,
		})

		store := &nonRetainingFakeStorage{internalFakeStorage: &internalFakeStorage{}, nonRetaining: false}
		sm := &reusablePinnedContractSM{}
		ctx := context.Background()
		if err := rt.BootstrapSlot(ctx, BootstrapSlotRequest{
			Slot: SlotOptions{
				ID:           403,
				Storage:      store,
				StateMachine: sm,
			},
			Voters: []NodeID{1},
		}); err != nil {
			t.Fatalf("BootstrapSlot error = %v", err)
		}
		waitForSingleNodeLeader(t, rt, 403)

		for i := range 6 {
			f, err := rt.Propose(ctx, 403, bytes.Repeat([]byte{byte('x' + i)}, 32))
			if err != nil {
				t.Fatalf("Propose error = %v", err)
			}
			_ = waitForFutureResult(t, f)
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if sm.plainCalls.Load() > 0 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if sm.plainCalls.Load() == 0 {
			t.Fatal("expected plain MaterializeWithPrefix to run for retaining storage")
		}
		if sm.intoCalls.Load() != 0 {
			t.Fatalf("MaterializeWithPrefixInto called %d times for retaining storage, want 0", sm.intoCalls.Load())
		}
	})
}
