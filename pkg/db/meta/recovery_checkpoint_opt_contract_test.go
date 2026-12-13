package meta

import (
	"bytes"
	"context"
	"encoding/binary"
	"path/filepath"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/keycodec"
)

// TestRecoveryCheckpointKeyPrecomputeOptContract verifies failure modes for
// precomputed recovery checkpoint keys:
//  1. Byte-for-byte parity with dynamic keycodec.Builder keys for seal,
//     database identity, checkpoint prefix, and boundary slot IDs.
//  2. Immutability: mutating returned slices never corrupts subsequent calls.
//  3. End-to-end SetSlotRecoveryCheckpointAt -> SlotRecoveryCheckpoint ->
//     ClearSlotRecoveryCheckpoint roundtrip preserves proof/applied invariants.
//  4. Allocation bound: recoveryCheckpointKey allocates at most 1 object (no
//     Builder + Clone + AppendUint64 intermediate copies).
func TestRecoveryCheckpointKeyPrecomputeOptContract(t *testing.T) {
	expectedSystemKey := func(id uint16) []byte {
		var b keycodec.Builder
		return bytes.Clone(b.Reset().Domain(keycodec.DomainMeta).Partition(keycodec.PartitionGlobal, nil).System(0, id).Key())
	}

	for _, id := range []uint16{systemIDRecoverySeal, systemIDRecoveryCheckpoint, systemIDRecoveryDatabase} {
		want := expectedSystemKey(id)
		got := recoverySystemKey(id)
		if !bytes.Equal(got, want) {
			t.Fatalf("recoverySystemKey(%d) = %x, want %x", id, got, want)
		}
		// Mutate returned slice and ensure subsequent calls are unaffected.
		if len(got) > 0 {
			got[0] ^= 0xff
			got2 := recoverySystemKey(id)
			if !bytes.Equal(got2, want) {
				t.Fatalf("mutating recoverySystemKey(%d) corrupted cached key: got %x want %x", id, got2, want)
			}
		}
	}

	prefix := expectedSystemKey(systemIDRecoveryCheckpoint)
	for _, slotID := range []uint64{0, 1, 255, 256, 1<<32 + 7, ^uint64(0)} {
		want := make([]byte, len(prefix)+8)
		copy(want, prefix)
		binary.BigEndian.PutUint64(want[len(prefix):], slotID)
		got := recoveryCheckpointKey(slotID)
		if !bytes.Equal(got, want) {
			t.Fatalf("recoveryCheckpointKey(%d) = %x, want %x", slotID, got, want)
		}
		got[len(got)-1] ^= 0xaa
		if !bytes.Equal(recoveryCheckpointKey(slotID), want) {
			t.Fatalf("mutating recoveryCheckpointKey(%d) corrupted subsequent key", slotID)
		}
	}

	// End-to-end roundtrip on a sealed MetaDB.
	dir := filepath.Join(t.TempDir(), "meta")
	db, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()
	mdb := db.MetaDB()
	if err := mdb.EnableRecoveryCheckpoints(); err != nil {
		t.Fatalf("EnableRecoveryCheckpoints: %v", err)
	}
	ctx := context.Background()
	proof := []byte("slot-proof-payload-v1")
	wb := mdb.NewBatch()
	if err := wb.SetSlotRecoveryCheckpointAt(7, 42, proof, mdb.RecoveryEpoch()); err != nil {
		t.Fatalf("SetSlotRecoveryCheckpointAt: %v", err)
	}
	if err := wb.Commit(ctx); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	_ = wb.Close()
	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	rmdb := reopened.MetaDB()
	if err := rmdb.EnableRecoveryCheckpoints(); err != nil {
		t.Fatalf("reopen EnableRecoveryCheckpoints: %v", err)
	}
	idx, gotProof, ok, err := rmdb.SlotRecoveryCheckpoint(ctx, 7)
	if err != nil || !ok || idx != 42 || !bytes.Equal(gotProof, proof) {
		t.Fatalf("SlotRecoveryCheckpoint = (%d, %q, %v, %v), want (42, %q, true, nil)", idx, gotProof, ok, err, proof)
	}
	wb2 := rmdb.NewBatch()
	if err := wb2.ClearSlotRecoveryCheckpoint(7, 43); err != nil {
		t.Fatalf("ClearSlotRecoveryCheckpoint: %v", err)
	}
	if err := wb2.Commit(ctx); err != nil {
		t.Fatalf("Commit clear: %v", err)
	}
	_ = wb2.Close()
	idx, gotProof, ok, err = rmdb.SlotRecoveryCheckpoint(ctx, 7)
	if err != nil || ok || idx != 0 || len(gotProof) != 0 {
		t.Fatalf("after clear SlotRecoveryCheckpoint = (%d, %q, %v, %v), want empty", idx, gotProof, ok, err)
	}

	// Allocation contract: single exact-size allocation (currently 3 allocs before opt).
	allocs := testing.AllocsPerRun(200, func() {
		k := recoveryCheckpointKey(123)
		if len(k) == 0 {
			t.Fatal("empty key")
		}
	})
	if allocs > 1 {
		t.Fatalf("recoveryCheckpointKey allocated %.1f allocs/op, want <= 1", allocs)
	}
}

func BenchmarkRecoveryCheckpointKey(b *testing.B) {
	b.ReportAllocs()
	var sink []byte
	for i := 0; i < b.N; i++ {
		sink = recoveryCheckpointKey(uint64(i & 255))
	}
	_ = sink
}
