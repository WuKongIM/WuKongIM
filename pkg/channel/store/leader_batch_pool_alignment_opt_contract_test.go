package store

import (
	"context"
	"fmt"
	"runtime"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	messagedb "github.com/WuKongIM/WuKongIM/pkg/db/message"
)

// TestLeaderBatchScratchPoolAlignment256OptContract verifies failure modes for
// aligning MessageDBFactory.AppendLeaderBatchInto scratch pooling to 256 items
// with an instance-scoped GC-surviving freelist:
//  1. 96-item batches survive runtime.GC() without dropping scratch slices
//     (which previously dropped at > 64).
//  2. Oversized batches (> maxPooledLeaderBatchCap) release oversized backing
//     arrays cleanly instead of pinning memory.
//  3. Close drains the factory-scoped scratch freelist and rejects new appends.
func TestLeaderBatchScratchPoolAlignment256OptContract(t *testing.T) {
	factory := NewMessageDBFactory(t.TempDir())
	defer factory.Close()

	const n = 96
	items := make([]AppendLeaderBatchItem, n)
	for i := 0; i < n; i++ {
		chID := fmt.Sprintf("lb-ch-%03d", i)
		rec := ch.Record{
			ID:                uint64(i + 1),
			Epoch:             1,
			ClientMsgNo:       fmt.Sprintf("c-%d", i),
			FromUID:           "u1",
			ServerTimestampMS: 1,
			Payload:           []byte("leader-batch-payload"),
			SizeBytes:         len("leader-batch-payload"),
		}
		manifest, _, ok := ch.SealProposalManifest(ch.ProposalManifest{
			Version:      ch.ProposalManifestVersion,
			ChannelEpoch: 1,
			LeaderTerm:   1,
			FenceVersion: 1,
			CommandID:    ch.CommandID{byte(i + 1), 1},
			BaseOffset:   0,
			LastOffset:   1,
		}, []ch.Record{rec})
		if !ok {
			t.Fatal("SealProposalManifest failed")
		}
		items[i] = AppendLeaderBatchItem{
			ChannelKey: ch.ChannelKey("2:" + chID),
			ChannelID:  ch.ChannelID{ID: chID, Type: 2},
			Request: AppendLeaderRequest{
				Records:            []ch.Record{rec},
				Class:              AppendClassLeaderQuorum,
				Committed:          1,
				ExactBaseOffset:    true,
				ExpectedBaseOffset: 0,
				Proposal:           manifest,
			},
		}
	}

	var resultsDst [128]AppendLeaderBatchResult
	res := factory.AppendLeaderBatchInto(context.Background(), items, resultsDst[:0])
	if len(res) != n {
		t.Fatalf("len(res) = %d, want %d", len(res), n)
	}
	for i := range res {
		if res[i].Err != nil || res[i].Outcome != AppendOutcomeDurable || res[i].LastOffset != 1 {
			t.Fatalf("res[%d] = %+v, want durable offset 1", i, res[i])
		}
	}

	// After GC, the factory's scratch freelist must retain the 96-item slices.
	runtime.GC()
	s := factory.borrowAppendLeaderBatchScratch()
	if cap(s.keyItems) < n || cap(s.itemIndex) < n || cap(s.msgRecords) < n || cap(s.dbResults) < n {
		factory.releaseAppendLeaderBatchScratch(s)
		t.Fatalf("appendLeaderBatchScratch did not retain 96-item capacity across GC: caps=(key=%d idx=%d rec=%d db=%d)",
			cap(s.keyItems), cap(s.itemIndex), cap(s.msgRecords), cap(s.dbResults))
	}
	// Oversized slices (> maxPooledLeaderBatchCap) must drop on release.
	s.keyItems = make([]messagedb.AppendBatchKeyItem, 0, maxPooledLeaderBatchCap+16)
	factory.releaseAppendLeaderBatchScratch(s)
	s2 := factory.borrowAppendLeaderBatchScratch()
	if cap(s2.keyItems) > maxPooledLeaderBatchCap {
		factory.releaseAppendLeaderBatchScratch(s2)
		t.Fatalf("oversized keyItems retained cap=%d > %d", cap(s2.keyItems), maxPooledLeaderBatchCap)
	}
	factory.releaseAppendLeaderBatchScratch(s2)

	// Close must drain freelist cleanly.
	if err := factory.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	closedRes := factory.AppendLeaderBatchInto(context.Background(), items[:1], resultsDst[:0])
	if len(closedRes) != 1 || closedRes[0].Err == nil {
		t.Fatalf("expected error after Close, got %+v", closedRes)
	}
}
