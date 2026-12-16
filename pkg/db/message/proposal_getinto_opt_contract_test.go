package message

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	"github.com/WuKongIM/WuKongIM/pkg/quorumlog"
	"github.com/stretchr/testify/require"
)

// TestDurableProposalGetIntoZeroAllocOptContract verifies the failure modes of
// zero-allocation engine.GetInto and stack-key durable proposal/entry reads
// before implementation:
//  1. engine.DB.GetInto and engine.Snapshot.GetInto return exact bytes into
//     caller-provided buffers at 0 allocs/op, grow cleanly when dst is too
//     small, return (dst[:0], false, nil) on miss, and fail closed on closed DB.
//  2. loadDurableProposalPairByLast, loadDurableEntryIdentityFrom, and
//     inspectDurableProposal (both fresh miss and exact already-present hit)
//     preserve exact parity and corruption detection at 0 allocs/op.
func TestDurableProposalGetIntoZeroAllocOptContract(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "msgdb")
	eng, err := engine.Open(dir, engine.Options{})
	require.NoError(t, err)
	defer eng.Close()

	key := ChannelKey("2:group-getinto-hot")
	cmdID := quorumlog.CommandID{1, 2, 3, 4, 5, 6, 7, 8}
	digest := [32]byte{9, 8, 7, 6}
	manifest := DurableProposalManifest{
		Version:        DurableProposalManifestVersion,
		ChannelEpoch:   2,
		LeaderTerm:     3,
		FenceVersion:   1,
		CommandID:      cmdID,
		BaseOffset:     0,
		LastOffset:     1,
		PreviousTerm:   0,
		PreviousIndex:  0,
		PreviousDigest: [32]byte{},
		Digest:         digest,
	}
	proposal := durableProposalRecord{manifest: manifest}
	entry := quorumlog.EntryIdentity{
		Version:      DurableProposalManifestVersion,
		Index:        1,
		ChannelEpoch: 2,
		LeaderTerm:   3,
		FenceVersion: 1,
		CommandID:    cmdID,
		Digest:       digest,
	}

	b := eng.NewBatch()
	require.NoError(t, b.Set(encodeProposalByLastKey(key, 1), encodeDurableProposalRecord(proposal)))
	require.NoError(t, b.Set(encodeProposalByCommandKey(key, cmdID), encodeDurableProposalRecord(proposal)))
	require.NoError(t, b.Set(encodeEntryIdentityKey(key, 1), encodeDurableEntryIdentity(entry)))
	require.NoError(t, b.Commit(true))
	b.Close()

	// 1. Direct engine.DB.GetInto + Snapshot.GetInto parity, growth, miss, and 0 allocs/op.
	propKey := encodeProposalByLastKey(key, 1)
	wantBytes := encodeDurableProposalRecord(proposal)
	var stackBuf [256]byte
	got, ok, err := eng.GetInto(propKey, stackBuf[:0])
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, bytes.Equal(wantBytes, got))

	// Undersized dst grows cleanly without truncation.
	var tiny [4]byte
	grown, ok, err := eng.GetInto(propKey, tiny[:0])
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, bytes.Equal(wantBytes, grown))

	// Missing key returns ok=false with zero allocs.
	missKey := encodeProposalByLastKey(key, 999)
	missVal, ok, err := eng.GetInto(missKey, stackBuf[:0])
	require.NoError(t, err)
	require.False(t, ok)
	require.Empty(t, missVal)

	// Snapshot.GetInto parity.
	snap, err := eng.NewSnapshot()
	require.NoError(t, err)
	snapGot, ok, err := snap.GetInto(propKey, stackBuf[:0])
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, bytes.Equal(wantBytes, snapGot))

	getIntoAllocs := testing.AllocsPerRun(100, func() {
		v, found, gerr := eng.GetInto(propKey, stackBuf[:0])
		if gerr != nil || !found || len(v) != durableProposalRecordSize {
			t.Fatalf("GetInto mismatch: found=%v len=%d err=%v", found, len(v), gerr)
		}
	})
	require.Zero(t, getIntoAllocs, "DB.GetInto must be 0 allocs/op")

	snapGetIntoAllocs := testing.AllocsPerRun(100, func() {
		v, found, gerr := snap.GetInto(propKey, stackBuf[:0])
		if gerr != nil || !found || len(v) != durableProposalRecordSize {
			t.Fatalf("Snapshot.GetInto mismatch: found=%v len=%d err=%v", found, len(v), gerr)
		}
	})
	require.Zero(t, snapGetIntoAllocs, "Snapshot.GetInto must be 0 allocs/op")
	require.NoError(t, snap.Close())

	// 2. loadDurableProposalPairByLast, loadDurableEntryIdentityFrom, and inspectDurableProposal: 0 allocs/op.
	pairAllocs := testing.AllocsPerRun(100, func() {
		rec, found, perr := loadDurableProposalPairByLast(eng, key, 1)
		if perr != nil || !found || rec != proposal {
			t.Fatalf("loadDurableProposalPairByLast mismatch: found=%v err=%v", found, perr)
		}
	})
	if !raceEnabled {
		require.Zero(t, pairAllocs, "loadDurableProposalPairByLast must be 0 allocs/op")
	}

	entryAllocs := testing.AllocsPerRun(100, func() {
		ent, found, eerr := loadDurableEntryIdentityFrom(eng, key, 1)
		if eerr != nil || !found || ent != entry {
			t.Fatalf("loadDurableEntryIdentityFrom mismatch: found=%v err=%v", found, eerr)
		}
	})
	if !raceEnabled {
		require.Zero(t, entryAllocs, "loadDurableEntryIdentityFrom must be 0 allocs/op")
	}

	entries := []quorumlog.EntryIdentity{entry}
	presentAllocs := testing.AllocsPerRun(100, func() {
		disp, ierr := inspectDurableProposal(eng, key, proposal, entries)
		if ierr != nil || disp != durableProposalAlreadyPresent {
			t.Fatalf("inspectDurableProposal(present) = (%v, %v)", disp, ierr)
		}
	})
	if !raceEnabled {
		require.Zero(t, presentAllocs, "inspectDurableProposal(present) must be 0 allocs/op")
	}

	freshManifest := manifest
	freshManifest.CommandID = quorumlog.CommandID{9, 9, 9}
	freshManifest.BaseOffset = 1
	freshManifest.LastOffset = 2
	freshManifest.PreviousTerm = manifest.LeaderTerm
	freshManifest.PreviousIndex = 1
	freshManifest.PreviousDigest = manifest.Digest
	freshEntry := entry
	freshEntry.Index = 2
	freshEntry.PreviousTerm = manifest.LeaderTerm
	freshEntry.PreviousIndex = 1
	freshEntry.PreviousDigest = manifest.Digest
	freshEntry.CommandID = freshManifest.CommandID
	freshEntries := []quorumlog.EntryIdentity{freshEntry}
	freshAllocs := testing.AllocsPerRun(100, func() {
		disp, ierr := inspectDurableProposal(eng, key, durableProposalRecord{manifest: freshManifest}, freshEntries)
		if ierr != nil || disp != durableProposalFresh {
			t.Fatalf("inspectDurableProposal(fresh) = (%v, %v)", disp, ierr)
		}
	})
	if !raceEnabled {
		require.Zero(t, freshAllocs, "inspectDurableProposal(fresh) must be 0 allocs/op")
	}

	// 3. Corruption detection still fails closed when paired command key is missing.
	bDel := eng.NewBatch()
	require.NoError(t, bDel.Delete(encodeProposalByCommandKey(key, cmdID)))
	require.NoError(t, bDel.Commit(true))
	bDel.Close()

	_, _, err = loadDurableProposalPairByLast(eng, key, 1)
	require.ErrorIs(t, err, dberrors.ErrCorruptState)
	_, err = inspectDurableProposal(eng, key, proposal, entries)
	require.ErrorIs(t, err, dberrors.ErrCorruptState)

	// 4. Closed engine GetInto fails closed with ErrClosed.
	require.NoError(t, eng.Close())
	_, _, err = eng.GetInto(propKey, stackBuf[:0])
	require.ErrorIs(t, err, dberrors.ErrClosed)
}
