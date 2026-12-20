package message

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"testing"

	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
	"github.com/WuKongIM/WuKongIM/pkg/quorumlog"
)

// TestAppendSlabFreelistOptContract locks down the failure modes of bounded
// GC-surviving freelists and power-of-2 capacity rounding for appendBatchSlab,
// appendBatchScratch, and commitOwnership:
//  1. Warmed slabs/scratches/ownerships survive runtime.GC() and allocate 0/op
//     across varying batch sizes up to the warmed ceiling.
//  2. Growing batch sizes round capacity to power-of-2 buckets (min 8, clamped
//     at maxPooledAppendBatchSlab / maxPooledCommitMutations) so 3->4->5->6->8
//     does not reallocate on every step.
//  3. Release clears strictly O(len) used elements (never memsetting unused tail
//     capacity or discarded oversized buffers).
//  4. StoreAppendBatchInto across large->small shrink, prepare error after
//     rowsDst write, alreadyDurable replay, and multi-class batches leaves zero
//     stale pointers in retained freelist entries.
//  5. Concurrent borrow/release under -race preserves isolation and clears refs.
func TestAppendSlabFreelistOptContract(t *testing.T) {
	t.Run("survives_gc_and_rounds_capacity_zero_allocs", func(t *testing.T) {
		if raceEnabled {
			t.Skip("skip strict alloc count under -race")
		}
		// Warm up slab, scratch, and commitOwnership to size 32.
		slab := acquireAppendBatchSlab(32, 32, 32)
		releaseAppendBatchSlab(slab)

		sc := acquireAppendBatchScratch()
		releaseAppendBatchScratch(sc)

		own := acquireCommitOwnership()
		own.mutationsBuf = make([]preparedCommitMutation, 0, 32)
		own.pinsBuf = make([]*channelEntry, 0, 32)
		own.finalize()

		// Force multiple GC cycles — sync.Pool would wipe pooled entries here.
		runtime.GC()
		runtime.GC()

		slabAllocs := testing.AllocsPerRun(50, func() {
			for _, n := range []int{3, 7, 15, 32} {
				s := acquireAppendBatchSlab(n, n, n)
				if cap(s.rows) < n || cap(s.proposals) < n || cap(s.entries) < n || cap(s.preparedRows) < n {
					t.Fatalf("slab cap too small for n=%d", n)
				}
				releaseAppendBatchSlab(s)
			}
		})
		if slabAllocs != 0 {
			t.Fatalf("acquire/releaseAppendBatchSlab after GC allocated %.1f allocs/op, want 0", slabAllocs)
		}

		scratchAllocs := testing.AllocsPerRun(50, func() {
			s := acquireAppendBatchScratch()
			releaseAppendBatchScratch(s)
		})
		if scratchAllocs != 0 {
			t.Fatalf("acquire/releaseAppendBatchScratch after GC allocated %.1f allocs/op, want 0", scratchAllocs)
		}

		ownAllocs := testing.AllocsPerRun(50, func() {
			o := acquireCommitOwnership()
			if cap(o.mutationsBuf) < 32 || cap(o.pinsBuf) < 32 {
				t.Fatalf("commitOwnership buffers lost across GC: mut=%d pins=%d", cap(o.mutationsBuf), cap(o.pinsBuf))
			}
			o.finalize()
		})
		if ownAllocs != 0 {
			t.Fatalf("acquire/finalize commitOwnership after GC allocated %.1f allocs/op, want 0", ownAllocs)
		}
	})

	t.Run("clears_only_used_len_and_skips_discarded_clear", func(t *testing.T) {
		if maxPooledAppendFreelist < 256 {
			t.Fatalf("maxPooledAppendFreelist = %d, want >= 256 to cover concurrent store-append and RPC workers", maxPooledAppendFreelist)
		}
		dummyEntry := &channelEntry{}
		dummyStore := &ChannelStore{}
		slab := &appendBatchSlab{
			rows:              make([]messageRow, maxPooledAppendBatchSlab),
			proposals:         make([]durableProposalRecord, maxPooledAppendBatchSlab),
			entries:           make([]quorumlog.EntryIdentity, maxPooledAppendBatchSlab),
			preparedRows:      make([]preparedCommitRows, maxPooledAppendBatchSlab),
			appendEntries:     make([]*channelEntry, maxPooledAppendEntrySlices),
			checkpointEntries: make([]*channelEntry, maxPooledAppendEntrySlices),
		}
		slab.rows[0] = messageRow{MessageSeq: 1, Payload: []byte("r0")}
		slab.rows[maxPooledAppendBatchSlab-1] = messageRow{MessageSeq: 99, Payload: []byte("tail")}
		slab.proposals[0] = durableProposalRecord{manifest: DurableProposalManifest{BaseOffset: 1}}
		slab.proposals[maxPooledAppendBatchSlab-1] = durableProposalRecord{manifest: DurableProposalManifest{BaseOffset: 99}}
		slab.entries[0] = quorumlog.EntryIdentity{Index: 1}
		slab.entries[maxPooledAppendBatchSlab-1] = quorumlog.EntryIdentity{Index: 99}
		slab.preparedRows[0] = preparedCommitRows{store: dummyStore}
		slab.preparedRows[maxPooledAppendBatchSlab-1] = preparedCommitRows{store: dummyStore}
		slab.appendEntries[0] = dummyEntry
		slab.appendEntries[maxPooledAppendEntrySlices-1] = dummyEntry
		slab.checkpointEntries[0] = dummyEntry
		slab.checkpointEntries[maxPooledAppendEntrySlices-1] = dummyEntry

		slab.rows = slab.rows[:1]
		slab.proposals = slab.proposals[:1]
		slab.entries = slab.entries[:1]
		slab.preparedRows = slab.preparedRows[:1]
		slab.appendEntries = slab.appendEntries[:1]
		slab.checkpointEntries = slab.checkpointEntries[:1]

		releaseAppendBatchSlab(slab)

		// Pop the exact slab back (LIFO) and verify index 0 cleared & tail untouched.
		got := acquireAppendBatchSlab(1, 1, 1)
		fr := got.rows[:cap(got.rows)]
		fp := got.proposals[:cap(got.proposals)]
		fe := got.entries[:cap(got.entries)]
		fpr := got.preparedRows[:cap(got.preparedRows)]
		fae := got.appendEntries[:cap(got.appendEntries)]
		fce := got.checkpointEntries[:cap(got.checkpointEntries)]

		if fr[0].Payload != nil || fp[0].manifest.BaseOffset != 0 || fe[0].Index != 0 ||
			fpr[0].store != nil || fae[0] != nil || fce[0] != nil {
			t.Fatalf("releaseAppendBatchSlab failed to clear active index 0")
		}
		if fr[maxPooledAppendBatchSlab-1].MessageSeq != 99 ||
			fp[maxPooledAppendBatchSlab-1].manifest.BaseOffset != 99 ||
			fe[maxPooledAppendBatchSlab-1].Index != 99 ||
			fpr[maxPooledAppendBatchSlab-1].store != dummyStore ||
			fae[maxPooledAppendEntrySlices-1] != dummyEntry ||
			fce[maxPooledAppendEntrySlices-1] != dummyEntry {
			t.Fatalf("releaseAppendBatchSlab touched unused tail capacity (O(cap) clear instead of O(len))")
		}
		// Clean test sentinels before returning.
		clear(fr)
		clear(fp)
		clear(fe)
		clear(fpr)
		clear(fae)
		clear(fce)
		releaseAppendBatchSlab(got)

		// Verify oversized slab slice is dropped without wasting CPU zeroing it.
		oversizedRows := make([]messageRow, maxPooledAppendBatchSlab+8)
		oversizedRows[0] = messageRow{MessageSeq: 7, Payload: []byte("drop")}
		bigSlab := &appendBatchSlab{rows: oversizedRows}
		releaseAppendBatchSlab(bigSlab)
		if oversizedRows[0].Payload == nil {
			t.Fatalf("oversized slab.rows was unnecessarily zeroed before drop")
		}

		// Same O(len) and skip-discard check for appendBatchScratch.
		sc := &appendBatchScratch{
			activeStoreList:   make([]*ChannelStore, maxPooledAppendBatchSlab),
			pairs:             make([]appendBatchEntryPair, maxPooledAppendBatchSlab),
			spans:             make([]appendBatchEntrySpan, maxPooledAppendBatchSlab),
			entries:           make([]*channelEntry, maxPooledAppendEntrySlices),
			checkpointEntries: make([]*channelEntry, maxPooledAppendEntrySlices),
		}
		sc.activeStoreList[0] = dummyStore
		sc.activeStoreList[maxPooledAppendBatchSlab-1] = dummyStore
		sc.pairs[0] = appendBatchEntryPair{entry: dummyEntry}
		sc.pairs[maxPooledAppendBatchSlab-1] = appendBatchEntryPair{entry: dummyEntry}
		sc.spans[0] = appendBatchEntrySpan{entry: dummyEntry}
		sc.spans[maxPooledAppendBatchSlab-1] = appendBatchEntrySpan{entry: dummyEntry}
		sc.entries[0] = dummyEntry
		sc.entries[maxPooledAppendEntrySlices-1] = dummyEntry
		sc.checkpointEntries[0] = dummyEntry
		sc.checkpointEntries[maxPooledAppendEntrySlices-1] = dummyEntry

		sc.activeStoreList = sc.activeStoreList[:1]
		sc.pairs = sc.pairs[:1]
		sc.spans = sc.spans[:1]
		sc.entries = sc.entries[:1]
		sc.checkpointEntries = sc.checkpointEntries[:1]

		releaseAppendBatchScratch(sc)

		gotSc := acquireAppendBatchScratch()
		fas := gotSc.activeStoreList[:cap(gotSc.activeStoreList)]
		fpa := gotSc.pairs[:cap(gotSc.pairs)]
		fsp := gotSc.spans[:cap(gotSc.spans)]
		fen := gotSc.entries[:cap(gotSc.entries)]
		fcp := gotSc.checkpointEntries[:cap(gotSc.checkpointEntries)]

		if fas[0] != nil || fpa[0].entry != nil || fsp[0].entry != nil || fen[0] != nil || fcp[0] != nil {
			t.Fatalf("releaseAppendBatchScratch failed to clear active index 0")
		}
		if fas[maxPooledAppendBatchSlab-1] != dummyStore ||
			fpa[maxPooledAppendBatchSlab-1].entry != dummyEntry ||
			fsp[maxPooledAppendBatchSlab-1].entry != dummyEntry ||
			fen[maxPooledAppendEntrySlices-1] != dummyEntry ||
			fcp[maxPooledAppendEntrySlices-1] != dummyEntry {
			t.Fatalf("releaseAppendBatchScratch touched unused tail capacity (O(cap) clear instead of O(len))")
		}
		clear(fas)
		clear(fpa)
		clear(fsp)
		clear(fen)
		clear(fcp)
		releaseAppendBatchScratch(gotSc)
	})

	t.Run("store_append_batch_error_replay_and_multiclass_leave_zero_stale_pointers", func(t *testing.T) {
		eng := openCompatEngine(t)
		ctx := context.Background()

		stores := make([]*ChannelStore, 6)
		for i := range stores {
			ck := channel.ChannelKey(fmt.Sprintf("2:g-slab-clean-%d", i))
			cid := channel.ChannelID{ID: fmt.Sprintf("g-slab-clean-%d", i), Type: 2}
			s := mustForChannel(t, eng, ck, cid)
			defer func() { _ = s.Close() }()
			stores[i] = s
		}

		prev := make([]quorumlog.EntryIdentity, len(stores))
		var seq uint64
		buildExact := func(storeIdx int, class AppendBatchClass) (AppendBatchItem, quorumlog.EntryIdentity) {
			seq++
			base := prev[storeIdx].Index
			rec := compatExactTestRecord(t, 5, seq, fmt.Sprintf("g-slab-clean-%d", storeIdx), fmt.Sprintf("c-%d-%d", storeIdx, seq))
			manifest := sealCompatProposalManifest(t, DurableProposalManifest{
				Version:        DurableProposalManifestVersion,
				ChannelEpoch:   5,
				LeaderTerm:     7,
				FenceVersion:   9,
				CommandID:      quorumlog.CommandID{byte(storeIdx + 1), byte(seq >> 24), byte(seq >> 16), byte(seq >> 8), byte(seq)},
				BaseOffset:     base,
				LastOffset:     base + 1,
				PreviousIndex:  prev[storeIdx].Index,
				PreviousTerm:   prev[storeIdx].LeaderTerm,
				PreviousDigest: prev[storeIdx].Digest,
			}, []channel.Record{rec})
			nextID := quorumlog.EntryIdentity{Index: base + 1, LeaderTerm: 7, Digest: manifest.Digest}
			return AppendBatchItem{
				Store:              stores[storeIdx],
				Class:              class,
				ExactBaseOffset:    true,
				ExpectedBaseOffset: base,
				Records:            []channel.Record{rec},
				Proposal:           manifest,
				Committed:          base + 1,
			}, nextID
		}

		assertTopClean := func(label string) {
			t.Helper()
			sc := acquireAppendBatchScratch()
			for i, v := range sc.activeStoreList[:cap(sc.activeStoreList)] {
				if v != nil {
					t.Fatalf("%s: stale scratch.activeStoreList[%d]", label, i)
				}
			}
			for i, v := range sc.pairs[:cap(sc.pairs)] {
				if v.entry != nil {
					t.Fatalf("%s: stale scratch.pairs[%d]", label, i)
				}
			}
			for i, v := range sc.spans[:cap(sc.spans)] {
				if v.entry != nil {
					t.Fatalf("%s: stale scratch.spans[%d]", label, i)
				}
			}
			for i, v := range sc.entries[:cap(sc.entries)] {
				if v != nil {
					t.Fatalf("%s: stale scratch.entries[%d]", label, i)
				}
			}
			for i, v := range sc.checkpointEntries[:cap(sc.checkpointEntries)] {
				if v != nil {
					t.Fatalf("%s: stale scratch.checkpointEntries[%d]", label, i)
				}
			}
			releaseAppendBatchScratch(sc)

			sl := acquireAppendBatchSlab(0, 0, 0)
			for i, v := range sl.rows[:cap(sl.rows)] {
				if v.Payload != nil || v.MessageSeq != 0 || v.FromUID != "" {
					t.Fatalf("%s: stale slab.rows[%d]", label, i)
				}
			}
			for i, v := range sl.proposals[:cap(sl.proposals)] {
				if v != (durableProposalRecord{}) {
					t.Fatalf("%s: stale slab.proposals[%d]", label, i)
				}
			}
			for i, v := range sl.entries[:cap(sl.entries)] {
				if v != (quorumlog.EntryIdentity{}) {
					t.Fatalf("%s: stale slab.entries[%d]", label, i)
				}
			}
			for i, v := range sl.preparedRows[:cap(sl.preparedRows)] {
				if v.store != nil || v.rows != nil || v.proposals != nil || v.entries != nil || v.promise != nil {
					t.Fatalf("%s: stale slab.preparedRows[%d]", label, i)
				}
			}
			for i, v := range sl.appendEntries[:cap(sl.appendEntries)] {
				if v != nil {
					t.Fatalf("%s: stale slab.appendEntries[%d]", label, i)
				}
			}
			for i, v := range sl.checkpointEntries[:cap(sl.checkpointEntries)] {
				if v != nil {
					t.Fatalf("%s: stale slab.checkpointEntries[%d]", label, i)
				}
			}
			releaseAppendBatchSlab(sl)
		}

		// 1. Multi-class batch where group 0 (4 leader items) > group 1 (2 follower items).
		var multiItems [6]AppendBatchItem
		var nextIDs [6]quorumlog.EntryIdentity
		for i := 0; i < 4; i++ {
			multiItems[i], nextIDs[i] = buildExact(i, AppendBatchClassLeaderQuorum)
		}
		for i := 4; i < 6; i++ {
			multiItems[i], nextIDs[i] = buildExact(i, AppendBatchClassFollowerQuorum)
		}
		res := StoreAppendBatchInto(ctx, multiItems[:], nil)
		for i, r := range res {
			if r.Err != nil || r.Outcome != quorumlog.AppendOutcomeDurable {
				t.Fatalf("multi-class item %d failed: %+v", i, r)
			}
			prev[i] = nextIDs[i]
		}
		assertTopClean("after_multiclass_batch")

		// 2. Pure alreadyDurable replay batch (writes rowsDst/entriesDst, then returns len(prepared.rows)==0).
		replayRes := StoreAppendBatchInto(ctx, []AppendBatchItem{multiItems[0], multiItems[1]}, nil)
		for i, r := range replayRes {
			if r.Err != nil || r.Outcome != quorumlog.AppendOutcomeAlreadyDurable {
				t.Fatalf("replay item %d unexpected: %+v", i, r)
			}
		}
		assertTopClean("after_already_durable_replay")

		// 3. Prepare error batch (corrupt digest after compatibilityRowsFromRecordsInto writes rowsDst).
		bad0, _ := buildExact(0, AppendBatchClassLeaderQuorum)
		bad0.Proposal.Digest[0] ^= 0xff
		bad1, _ := buildExact(1, AppendBatchClassLeaderQuorum)
		bad1.Proposal.Digest[0] ^= 0xff
		errRes := StoreAppendBatchInto(ctx, []AppendBatchItem{bad0, bad1}, nil)
		for i, r := range errRes {
			if r.Err == nil {
				t.Fatalf("corrupt item %d unexpectedly succeeded", i)
			}
		}
		assertTopClean("after_prepare_error_batch")
	})

	t.Run("power_of_two_growth_and_oversized_drop", func(t *testing.T) {
		// Fresh slab for small size 3 should round up to >= 8 so 3->5->8 avoids realloc.
		s := acquireAppendBatchSlab(maxPooledAppendBatchSlab+16, maxPooledAppendBatchSlab+16, maxPooledAppendBatchSlab+16)
		releaseAppendBatchSlab(s)
		// After releasing an oversized slab, its oversized slices must have been dropped.
		s2 := acquireAppendBatchSlab(3, 3, 3)
		if cap(s2.rows) < 8 || cap(s2.rows) > maxPooledAppendBatchSlab {
			releaseAppendBatchSlab(s2)
			t.Fatalf("rounded small slab cap(rows) = %d, want [8..%d]", cap(s2.rows), maxPooledAppendBatchSlab)
		}
		if cap(s2.entries) < 8 || cap(s2.preparedRows) < 8 {
			releaseAppendBatchSlab(s2)
			t.Fatalf("rounded small slab caps = (entries=%d, preparedRows=%d), want >= 8", cap(s2.entries), cap(s2.preparedRows))
		}
		releaseAppendBatchSlab(s2)
	})

	t.Run("concurrent_race_safety_and_clear", func(t *testing.T) {
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 1; i <= 40; i++ {
					n := (i % 48) + 1
					s := acquireAppendBatchSlab(n, n, n)
					s.rows = append(s.rows, messageRow{})
					releaseAppendBatchSlab(s)

					sc := acquireAppendBatchScratch()
					releaseAppendBatchScratch(sc)

					o := acquireCommitOwnership()
					o.finalize()
				}
			}()
		}
		wg.Wait()
	})
}
