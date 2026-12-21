package message

import (
	"context"
	"encoding/binary"
	"fmt"
	"testing"

	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
	"github.com/WuKongIM/WuKongIM/pkg/quorumlog"
)

// TestStoreAppendSmallSpanMapFreeOptContract defines all failure modes for
// small-span (<= 8 items on one channel) map-free staged proposal/entry lookup
// in storeAppendBatchOwner before implementation:
//  1. Multi-item adjacent exact appends on the same channel (2..6 items) commit
//     durably with exact monotonic offsets and zero staged map allocations.
//  2. In-batch exact replay (repeating a previously staged item in the same
//     batch) returns AppendOutcomeAlreadyDurable with matching offsets.
//  3. In-batch duplicate CommandID with conflicting offset fails closed with
//     ErrCorruptState (never silently admits duplicate command).
//  4. Large same-channel spans (> 8 items) seamlessly transition to staged maps
//     with identical adjacent append, replay, and conflict semantics.
func TestStoreAppendSmallSpanMapFreeOptContract(t *testing.T) {
	eng, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = eng.Close() }()

	ctx := context.Background()
	id := channel.ChannelID{ID: "small-span-ch", Type: 2}
	st, err := eng.ForChannel(channel.ChannelKey("2:small-span-ch"), id)
	if err != nil {
		t.Fatalf("ForChannel: %v", err)
	}
	defer func() { _ = st.Close() }()

	makeCmdID := func(seq uint64) quorumlog.CommandID {
		var c quorumlog.CommandID
		binary.BigEndian.PutUint64(c[:8], seq)
		return c
	}

	makeExactItem := func(base uint64, prev quorumlog.EntryIdentity, msgID uint64, cmdID quorumlog.CommandID) (AppendBatchItem, quorumlog.EntryIdentity) {
		rec := AppendMessageRecord{
			Message: channel.Message{
				MessageID:         msgID,
				ChannelID:         id.ID,
				ChannelType:       id.Type,
				FromUID:           "u1",
				ClientMsgNo:       fmt.Sprintf("cmn-%d", msgID),
				Payload:           []byte("payload-bytes"),
				ServerTimestampMS: 1730000000000 + int64(msgID),
			},
			Epoch: 1,
		}
		recs := []AppendMessageRecord{rec}
		rows, err := compatibilityRowsFromMessagesInto(nil, base+1, recs)
		if err != nil {
			t.Fatalf("compatibilityRowsFromMessagesInto: %v", err)
		}
		manifest := DurableProposalManifest{
			Version:        1,
			ChannelEpoch:   1,
			LeaderTerm:     1,
			FenceVersion:   1,
			CommandID:      cmdID,
			BaseOffset:     base,
			LastOffset:     base + 1,
			PreviousIndex:  prev.Index,
			PreviousTerm:   prev.LeaderTerm,
			PreviousDigest: prev.Digest,
		}
		entries, ok := deriveDurableProposalEntriesForMessagesInto(nil, manifest, recs, rows)
		if !ok {
			t.Fatal("deriveDurableProposalEntriesForMessagesInto failed")
		}
		manifest.Digest = entries[len(entries)-1].Digest
		return AppendBatchItem{
			Store:                     st,
			Messages:                  recs,
			ExactBaseOffset:           true,
			ExpectedBaseOffset:        base,
			Proposal:                  manifest,
			ServerAllocatedMessageIDs: true,
		}, entries[len(entries)-1]
	}

	// 1 + 2. Adjacent 3-item exact batch + in-batch replay of item 2.
	var prev quorumlog.EntryIdentity
	it1, e1 := makeExactItem(0, prev, 1001, makeCmdID(1))
	it2, e2 := makeExactItem(1, e1, 1002, makeCmdID(2))
	it3, e3 := makeExactItem(2, e2, 1003, makeCmdID(3))
	res := StoreAppendBatch(ctx, []AppendBatchItem{it1, it2, it2, it3})
	if len(res) != 4 {
		t.Fatalf("len(res) = %d, want 4", len(res))
	}
	if res[0].Err != nil || res[0].Outcome != quorumlog.AppendOutcomeDurable || res[0].LastOffset != 1 {
		t.Fatalf("res[0] = %+v", res[0])
	}
	if res[1].Err != nil || res[1].Outcome != quorumlog.AppendOutcomeDurable || res[1].LastOffset != 2 {
		t.Fatalf("res[1] = %+v", res[1])
	}
	if res[2].Err != nil || res[2].Outcome != quorumlog.AppendOutcomeAlreadyDurable || res[2].LastOffset != 2 {
		t.Fatalf("res[2] replay = %+v, want AlreadyDurable@2", res[2])
	}
	if res[3].Err != nil || res[3].Outcome != quorumlog.AppendOutcomeDurable || res[3].LastOffset != 3 {
		t.Fatalf("res[3] = %+v", res[3])
	}

	// 3. In-batch duplicate CommandID on adjacent item must fail with ErrCorruptState.
	dupCmd := makeCmdID(10)
	it4, e4 := makeExactItem(3, e3, 1004, dupCmd)
	it5Dup, _ := makeExactItem(4, e4, 1005, dupCmd)
	resDup := StoreAppendBatch(ctx, []AppendBatchItem{it4, it5Dup})
	if resDup[0].Err != nil || resDup[0].Outcome != quorumlog.AppendOutcomeDurable {
		t.Fatalf("resDup[0] = %+v", resDup[0])
	}
	if resDup[1].Err != channel.ErrCorruptState {
		t.Fatalf("resDup[1].Err = %v, want ErrCorruptState", resDup[1].Err)
	}

	// 4. Large span (> 8 items, 10 adjacent + 1 replay) transitions to maps cleanly.
	curPrev := e4
	curBase := uint64(4)
	large := make([]AppendBatchItem, 0, 11)
	var replayItem AppendBatchItem
	for i := 0; i < 10; i++ {
		item, nextPrev := makeExactItem(curBase, curPrev, uint64(2000+i), makeCmdID(uint64(100+i)))
		large = append(large, item)
		if i == 4 {
			replayItem = item
		}
		curPrev = nextPrev
		curBase++
	}
	large = append(large, replayItem)
	resLarge := StoreAppendBatch(ctx, large)
	for i := 0; i < 10; i++ {
		if resLarge[i].Err != nil || resLarge[i].Outcome != quorumlog.AppendOutcomeDurable {
			t.Fatalf("resLarge[%d] = %+v", i, resLarge[i])
		}
	}
	if resLarge[10].Err != nil || resLarge[10].Outcome != quorumlog.AppendOutcomeAlreadyDurable {
		t.Fatalf("resLarge[10] replay = %+v, want AlreadyDurable", resLarge[10])
	}

	// Verify small-span helper lookup directly without allocating maps.
	var proposals []durableProposalRecord
	var entries []quorumlog.EntryIdentity
	for i := uint64(1); i <= 4; i++ {
		p := durableProposalRecord{manifest: DurableProposalManifest{
			CommandID:  makeCmdID(500 + i),
			LastOffset: i,
		}}
		proposals = append(proposals, p)
		entries = append(entries, quorumlog.EntryIdentity{Index: i, LeaderTerm: 1})
	}
	if !raceEnabled {
		allocs := testing.AllocsPerRun(100, func() {
			if _, ok := lookupStagedCommand(nil, proposals, makeCmdID(503)); !ok {
				t.Fatal("lookupStagedCommand missed")
			}
			if _, ok := lookupStagedLast(nil, proposals, 4); !ok {
				t.Fatal("lookupStagedLast missed")
			}
			if _, ok := lookupStagedEntry(nil, entries, 2); !ok {
				t.Fatal("lookupStagedEntry missed")
			}
		})
		if allocs != 0 {
			t.Fatalf("small-span staged lookups allocs/op = %.1f, want 0", allocs)
		}
	}
}
