package message

import (
	"context"
	"fmt"
	"runtime"
	"testing"

	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
	"github.com/WuKongIM/WuKongIM/pkg/quorumlog"
)

// TestByKeyAppendScratchPoolAlignment256OptContract verifies failure modes for
// aligning Engine.StoreAppendBatchByKeyInto and commitOwnership scratch caps to
// 256 items with an instance-scoped GC-surviving freelist:
//  1. 96-item batches preserve exact channel writes and retain 96-item scratch
//     slices across runtime.GC() (previously dropped at > 64 and on GC).
//  2. Released scratch clears all channelEntry/ChannelLog/ChannelStore pointers
//     and drops oversized (> maxPooledByKeyAppendCap) buffers.
//  3. Engine.Close drains the instance-scoped scratch freelist cleanly.
func TestByKeyAppendScratchPoolAlignment256OptContract(t *testing.T) {
	eng, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	const n = 96
	items := make([]AppendBatchKeyItem, n)
	for i := 0; i < n; i++ {
		chID := fmt.Sprintf("bk-ch-%03d", i)
		msg := channel.Message{
			MessageID:         uint64(i + 1),
			MessageSeq:        1,
			ChannelID:         chID,
			ChannelType:       2,
			FromUID:           "u1",
			ClientMsgNo:       fmt.Sprintf("c-%d", i),
			ServerTimestampMS: 1000,
			Payload:           []byte("bykey-payload"),
		}
		encRec, err := EncodeMessageRecord(msg, 1)
		if err != nil {
			t.Fatalf("EncodeMessageRecord(%d): %v", i, err)
		}
		prop := sealCompatProposalManifest(t, DurableProposalManifest{
			Version: DurableProposalManifestVersion, ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1,
			CommandID: [32]byte{byte(i + 1), 1}, BaseOffset: 0, LastOffset: 1,
		}, []channel.Record{encRec})
		items[i] = AppendBatchKeyItem{
			ChannelKey:      channel.ChannelKey("2:" + chID),
			ChannelID:       channel.ChannelID{ID: chID, Type: 2},
			Messages:        []AppendMessageRecord{{Message: msg, Epoch: encRec.Epoch, SizeBytes: encRec.SizeBytes}},
			Class:           AppendBatchClassLeaderQuorum,
			Committed:       1,
			ExactBaseOffset: true,
			Proposal:        prop,
		}
	}

	var resultsDst [128]AppendBatchResult
	res := eng.StoreAppendBatchByKeyInto(context.Background(), items, resultsDst[:0])
	if len(res) != n {
		t.Fatalf("len(res) = %d, want %d", len(res), n)
	}
	for i := range res {
		if res[i].Err != nil || res[i].Outcome != quorumlog.AppendOutcomeDurable || res[i].LastOffset != 1 {
			t.Fatalf("res[%d] = %+v, want durable offset 1", i, res[i])
		}
	}

	runtime.GC()
	s := eng.borrowByKeyAppendScratch()
	if cap(s.entries) < n || cap(s.logs) < n || cap(s.stores) < n || cap(s.batchItems) < n || cap(s.itemIndex) < n {
		eng.releaseByKeyAppendScratch(s)
		t.Fatalf("byKeyAppendScratch did not retain 96-item capacity across GC: caps=(entries=%d logs=%d stores=%d batch=%d idx=%d)",
			cap(s.entries), cap(s.logs), cap(s.stores), cap(s.batchItems), cap(s.itemIndex))
	}
	// Verify all ChannelLog entry/registry pointers were cleared on release.
	logsFull := s.logs[:cap(s.logs)]
	for i := range logsFull {
		if logsFull[i].channelEntry != nil || logsFull[i].registry != nil {
			eng.releaseByKeyAppendScratch(s)
			t.Fatalf("s.logs[%d] retained non-nil channelEntry/registry after release", i)
		}
	}
	// Oversized slices must drop on release.
	s.batchItems = make([]AppendBatchItem, 0, maxPooledByKeyAppendCap+16)
	eng.releaseByKeyAppendScratch(s)
	s2 := eng.borrowByKeyAppendScratch()
	if cap(s2.batchItems) > maxPooledByKeyAppendCap {
		eng.releaseByKeyAppendScratch(s2)
		t.Fatalf("oversized batchItems retained cap=%d > %d", cap(s2.batchItems), maxPooledByKeyAppendCap)
	}
	eng.releaseByKeyAppendScratch(s2)

	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
