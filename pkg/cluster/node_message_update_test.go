package cluster

import (
	"context"
	"errors"
	"fmt"
	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	store "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/channels"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	slotproxy "github.com/WuKongIM/WuKongIM/pkg/slot/proxy"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestMessageUpdateGrowthPreservesPageContinuation(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		msgs := []ch.Message{{MessageSeq: 10, Payload: []byte("longer")}, {MessageSeq: 11, Payload: []byte("longer")}}
		if reverse {
			msgs[0].MessageSeq = 11
			msgs[1].MessageSeq = 10
		}
		reads := []channels.CommittedRead{{Request: store.ReadCommittedRequest{MaxBytes: 6, Reverse: reverse}}}
		results := []channels.CommittedReadResult{{Read: store.ReadCommittedResult{Messages: msgs}}}
		if err := (&Node{}).overlayMessageReads(context.Background(), reads, results); err != nil {
			t.Fatal(err)
		}
		result := results[0]
		want := uint64(11)
		if reverse {
			want = 10
		}
		if len(result.Read.Messages) != 1 || !result.ContentTruncated || result.Read.NextSeq != want {
			t.Fatalf("reverse=%v result=%+v", reverse, result)
		}
	}
}

// A page of 100 conversations with three recents must retain cross-channel
// batching after crossing the 200-record bound, rather than doing 100 barriers.
func TestMessageUpdateWideRecentsStayBatched(t *testing.T) {
	reads := make([]channels.CommittedRead, 100)
	results := make([]channels.CommittedReadResult, 100)
	for i := range results {
		results[i].Read.Messages = []ch.Message{{MessageSeq: 1}, {MessageSeq: 2}, {MessageSeq: 3}}
	}
	calls := 0
	err := overlayMessageReadResults(context.Background(), reads, results, func(_ context.Context, messages []*ch.Message) error {
		calls++
		if len(messages) > 200 {
			t.Fatalf("unbounded batch: %d", len(messages))
		}
		for _, m := range messages {
			m.Payload = []byte("edited")
			m.Version = 1
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("300 recents require two bounded batches, got %d", calls)
	}
	for _, r := range results {
		for _, m := range r.Read.Messages {
			if m.Version != 1 {
				t.Fatal("missed overlay")
			}
		}
	}
}

func TestMessageUpdateWideBatchGrowthBoundsAndContinuation(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		reads := []channels.CommittedRead{{Request: store.ReadCommittedRequest{MaxBytes: 2 << 20, Reverse: reverse}}, {Request: store.ReadCommittedRequest{MaxBytes: 3 << 20, Reverse: reverse}}}
		results := make([]channels.CommittedReadResult, 2)
		for row := range results {
			for i := 0; i < 210; i++ {
				seq := uint64(i + 1)
				if reverse {
					seq = uint64(210 - i)
				}
				results[row].Read.Messages = append(results[row].Read.Messages, ch.Message{MessageSeq: seq})
			}
		}
		calls := 0
		err := overlayMessageReadResults(context.Background(), reads, results, func(_ context.Context, messages []*ch.Message) error {
			calls++
			if len(messages) > 7 {
				return metadb.ErrInvalidArgument
			}
			for _, m := range messages {
				m.Payload = make([]byte, 1<<20)
				m.Version = 1
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if calls != 3 {
			t.Fatalf("must skip truncated rows and bound retries, got %d calls", calls)
		}
		for row, r := range results {
			want := uint64(row + 3)
			if reverse {
				want = uint64(208 - row)
			}
			if len(r.Read.Messages) != row+2 || !r.ContentTruncated || r.Read.NextSeq != want {
				t.Fatalf("reverse=%v row=%d count=%d next=%d", reverse, row, len(r.Read.Messages), r.Read.NextSeq)
			}
		}
	}
}

func TestMessageUpdateEmptyOverlayNeedsNoJoinAllocations(t *testing.T) {
	messages := []*ch.Message{{ChannelID: "a", ChannelType: 2, MessageID: 1, MessageSeq: 1}}
	pages := []metadb.MessageUpdatePage{{}}
	groups := map[metadb.ChannelKey]int{{ChannelID: "a", ChannelType: 2}: 0}
	if got := testing.AllocsPerRun(100, func() { applyMessageUpdatePages(messages, pages, groups) }); got != 0 {
		t.Fatalf("empty overlay must not build join maps: %g allocations", got)
	}
}

func TestMessageUpdatePageJoinPreservesChannelAndSequenceIdentity(t *testing.T) {
	for _, size := range []int{1, 9, 200} {
		messages := []*ch.Message{{ChannelID: "a", ChannelType: 2, MessageID: 1, MessageSeq: 1}, {ChannelID: "b", ChannelType: 2, MessageID: 1, MessageSeq: 1}, {ChannelID: "a", ChannelType: 2, MessageID: 1, MessageSeq: 999, Payload: []byte("original")}, {ChannelID: "a", ChannelType: 2, MessageID: 1, MessageSeq: 1}}
		reads := []metadb.MessageUpdateRead{{ChannelID: "a", ChannelType: 2}, {ChannelID: "b", ChannelType: 2}}
		pages := make([]metadb.MessageUpdatePage, 2)
		for i := range pages {
			for j := 0; j < size; j++ {
				pages[i].Updates = append(pages[i].Updates, metadb.MessageUpdate{MessageID: uint64(j + 1), MessageSeq: uint64(j + 1), Version: 2, UpdatedAtMS: 123, Payload: []byte(reads[i].ChannelID)})
			}
		}
		groups := map[metadb.ChannelKey]int{{ChannelID: "a", ChannelType: 2}: 0, {ChannelID: "b", ChannelType: 2}: 1}
		applyMessageUpdatePages(messages, pages, groups)
		for _, i := range []int{0, 1, 3} {
			if string(messages[i].Payload) != messages[i].ChannelID || messages[i].Version != 2 || messages[i].UpdatedAtMS != 123 {
				t.Fatalf("size=%d incorrect match %d", size, i)
			}
		}
		if string(messages[2].Payload) != "original" || messages[2].Version != 0 {
			t.Fatalf("size=%d overlaid a different retained sequence", size)
		}
	}
}

func TestMessageUpdatesBatchRereadsAfterOneStaleRoute(t *testing.T) {
	unavailable := errors.New("test message update read unavailable")
	for _, tc := range []struct {
		name          string
		advanceAlways bool
		cancel        bool
		barrierError  error
		wantError     error
		wantBarriers  int
	}{
		{name: "one route publication", wantBarriers: 2},
		{name: "route keeps changing", advanceAlways: true, wantError: slotproxy.ErrReadStaleRoute, wantBarriers: 2},
		{name: "caller cancels", cancel: true, wantError: context.Canceled, wantBarriers: 1},
		{name: "other read failure", barrierError: unavailable, wantError: unavailable, wantBarriers: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node, db := newLocalMetadataScanNode(t)
			channelID := keyForNodeHashSlot(t, node.controlSnapshot.HashSlots.Count, 0)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			route := &mqttReadBarrierPort{Node: node, revision: node.HashSlotTableVersion()}
			route.barrier = func() error {
				if tc.barrierError == nil && (route.calls == 1 || tc.advanceAlways) {
					route.revision++
				}
				if tc.cancel {
					cancel()
				}
				return tc.barrierError
			}
			node.defaultSlotProxy = slotproxy.NewChannelMetadataStore(route, db)
			pages, err := node.ReadMessageUpdatesBatch(ctx, []metadb.MessageUpdateRead{{
				ChannelID:   channelID,
				ChannelType: 2,
				Limit:       10,
			}})
			if tc.wantError == nil {
				require.NoError(t, err)
				require.Len(t, pages, 1)
			} else {
				require.ErrorIs(t, err, tc.wantError)
				require.Nil(t, pages)
			}
			require.Equal(t, tc.wantBarriers, route.calls)
		})
	}
}

// A 100-conversation × 3-recent page (300 messages) spans 12 physical Slots
// led by 3 nodes. Grouping rows by (leader, slot) before chunking at 200 must
// eliminate duplicate Slot barrier visits across chunks (12 instead of 24) and
// reduce cross-node RPC visits while preserving per-row truncation semantics.
func TestOverlayMessageReadResultsGroupsRowsByLeaderAndSlotBeforeChunking(t *testing.T) {
	const (
		convCount   = 100
		msgsPerConv = 3
		slotCount   = 12
		nodeCount   = 3
	)
	reads := make([]channels.CommittedRead, convCount)
	results := make([]channels.CommittedReadResult, convCount)
	channelToSlot := make(map[string]multiraft.SlotID, convCount)
	for i := 0; i < convCount; i++ {
		chID := fmt.Sprintf("conv-%03d", i)
		// Interleave conversations across all 12 Slots in input order.
		slotID := multiraft.SlotID((i % slotCount) + 1)
		channelToSlot[chID] = slotID
		reads[i] = channels.CommittedRead{
			Request: store.ReadCommittedRequest{MaxBytes: 1 << 20},
		}
		msgs := make([]ch.Message, msgsPerConv)
		for j := 0; j < msgsPerConv; j++ {
			msgs[j] = ch.Message{
				ChannelID:   chID,
				ChannelType: 2,
				MessageID:   uint64(i*10 + j + 1),
				MessageSeq:  uint64(j + 1),
				Payload:     []byte("base"),
			}
		}
		results[i] = channels.CommittedReadResult{
			Read: store.ReadCommittedResult{Messages: msgs},
		}
	}
	slotForKey := func(key string) multiraft.SlotID {
		return channelToSlot[key]
	}
	leaderOf := func(slot multiraft.SlotID) (multiraft.NodeID, error) {
		return multiraft.NodeID(((slot - 1) % nodeCount) + 1), nil
	}

	calls := 0
	totalSlotVisits := 0
	totalLeaderVisits := 0
	err := overlayMessageReadResultsBySlot(context.Background(), reads, results, slotForKey, leaderOf, func(_ context.Context, messages []*ch.Message) error {
		calls++
		require.LessOrEqual(t, len(messages), metadb.MaxMessageUpdatePage)
		slotsSeen := make(map[multiraft.SlotID]struct{})
		leadersSeen := make(map[multiraft.NodeID]struct{})
		for _, m := range messages {
			s := slotForKey(m.ChannelID)
			slotsSeen[s] = struct{}{}
			l, _ := leaderOf(s)
			leadersSeen[l] = struct{}{}
			m.Payload = []byte("edited")
			m.Version = 2
		}
		totalSlotVisits += len(slotsSeen)
		totalLeaderVisits += len(leadersSeen)
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, 2, calls, "300 recents must still take only 2 bounded batches")
	require.Equal(t, slotCount, totalSlotVisits, "grouped chunking must visit each physical Slot once (12), not twice (24)")
	require.LessOrEqual(t, totalLeaderVisits, 4, "leader-grouped chunking must cut cross-node RPC fanout across chunks")
	for i, r := range results {
		require.Len(t, r.Read.Messages, msgsPerConv, "row %d message count", i)
		for j, m := range r.Read.Messages {
			require.Equal(t, uint64(2), m.Version, "row %d msg %d missed overlay", i, j)
			require.Equal(t, []byte("edited"), m.Payload, "row %d msg %d payload", i, j)
		}
	}
}

func TestOverlayMessageReadResultsBySlotPreservesRowTruncationOrder(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		// 70 channels × 4 msgs = 280 > 200 across 12 Slots; channel 5 exceeds MaxBytes on msg 2.
		reads := make([]channels.CommittedRead, 70)
		results := make([]channels.CommittedReadResult, 70)
		channelToSlot := make(map[string]multiraft.SlotID, 70)
		for i := range reads {
			chID := fmt.Sprintf("trunc-%03d", i)
			channelToSlot[chID] = multiraft.SlotID((i % 12) + 1)
			budget := 1 << 20
			if i == 5 {
				budget = 10
			}
			reads[i] = channels.CommittedRead{Request: store.ReadCommittedRequest{MaxBytes: budget, Reverse: reverse}}
			for j := 0; j < 4; j++ {
				seq := uint64(10 + j)
				if reverse {
					seq = uint64(13 - j)
				}
				results[i].Read.Messages = append(results[i].Read.Messages, ch.Message{
					ChannelID:  chID,
					MessageID:  uint64(i*10 + j + 1),
					MessageSeq: seq,
				})
			}
		}
		err := overlayMessageReadResultsBySlot(
			context.Background(),
			reads,
			results,
			func(k string) multiraft.SlotID { return channelToSlot[k] },
			func(s multiraft.SlotID) (multiraft.NodeID, error) { return multiraft.NodeID((s-1)%3 + 1), nil },
			func(_ context.Context, messages []*ch.Message) error {
				for _, m := range messages {
					m.Payload = []byte("123456") // 6 bytes each: 1 fits in 10, 2nd (12 > 10) truncates!
				}
				return nil
			},
		)
		require.NoError(t, err)
		require.True(t, results[5].ContentTruncated)
		require.Len(t, results[5].Read.Messages, 1)
		wantNext := uint64(11)
		if reverse {
			wantNext = 12
		}
		require.Equal(t, wantNext, results[5].Read.NextSeq)
	}
}
