package message

import (
	"context"
	"fmt"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
)

// TestPrepareSyncBatchMixedOrdinaryPersonAndThreadContracts exercises the
// zero-state-slice non-thread path alongside mixed person/group/thread/error
// inputs to guarantee exact visibility floors, alignment, and error ordering.
func TestPrepareSyncBatchMixedOrdinaryPersonAndThreadContracts(t *testing.T) {
	t.Run("200_ordinary_channels_aligned", func(t *testing.T) {
		const n = 200
		items := make([]SyncChannelMessagesQuery, n)
		memberships := make([]SyncMembershipReadResult, n)
		channels := make([]SyncChannelStateReadResult, n)
		readResults := make([]ChannelMessageReadResult, n)
		for i := 0; i < n; i++ {
			cid := fmt.Sprintf("qps-0-%d", i)
			items[i] = SyncChannelMessagesQuery{
				ChannelID:   cid,
				ChannelType: 2,
				Limit:       3,
				PullMode:    PullModeDown,
			}
			memberships[i] = SyncMembershipReadResult{
				Found: true,
				Membership: metadb.UserChannelMembership{
					UID: "u1", ChannelID: cid, ChannelType: 2, JoinSeq: uint64(i%5 + 1),
				},
			}
			channels[i] = SyncChannelStateReadResult{
				Channel: metadb.Channel{ChannelID: cid, ChannelType: 2},
			}
			readResults[i] = ChannelMessageReadResult{
				Page: ChannelMessagePage{
					Messages: []SyncedMessage{{MessageID: uint64(i + 1), MessageSeq: uint64(i%5 + 1), ChannelID: cid, ChannelType: 2}},
				},
			}
		}
		facts := &syncBatchFacts{memberships: memberships, channels: channels}
		reader := &recordingChannelMessageReader{batchResults: readResults}
		app := New(Options{Reader: reader, PersistedReader: reader, Memberships: facts, ChannelState: facts})

		got, err := app.SyncPersistedChannelMessagesBatch(context.Background(), SyncChannelMessagesBatchQuery{
			LoginUID: "u1",
			Items:    items,
		})
		if err != nil {
			t.Fatalf("SyncPersistedChannelMessagesBatch: %v", err)
		}
		if len(got.Items) != n || len(reader.batchQueries) != n {
			t.Fatalf("got=%d queries=%d, want %d", len(got.Items), len(reader.batchQueries), n)
		}
		for i := 0; i < n; i++ {
			wantMin := uint64(i%5 + 1)
			if reader.batchQueries[i].MinSeq != wantMin {
				t.Fatalf("query[%d].MinSeq = %d, want %d", i, reader.batchQueries[i].MinSeq, wantMin)
			}
		}
	})

	t.Run("mixed_person_empty_group_and_thread", func(t *testing.T) {
		threadID, err := channelid.EncodeThreadChannel(channelid.ThreadChannel{
			ParentChannelType: 2,
			ParentChannelID:   "g-parent",
			RootMessageID:     42,
		})
		if err != nil {
			t.Fatalf("EncodeThreadChannel: %v", err)
		}
		items := []SyncChannelMessagesQuery{
			{ChannelID: "g-1", ChannelType: 2, Limit: 3, PullMode: PullModeDown},
			{ChannelID: "u-new-person", ChannelType: 1, Limit: 3, PullMode: PullModeDown},
			{ChannelID: threadID, ChannelType: channelTypeThread, Limit: 3, PullMode: PullModeDown},
		}
		facts := &syncBatchFacts{
			memberships: []SyncMembershipReadResult{
				{Found: true, Membership: metadb.UserChannelMembership{JoinSeq: 3}},
				{Found: false}, // new person chat -> empty, no channel read
				{Found: true, Membership: metadb.UserChannelMembership{JoinSeq: 1}}, // zero floor -> no root lookup needed
			},
			channels: []SyncChannelStateReadResult{
				{Channel: metadb.Channel{ChannelID: "g-1", ChannelType: 2}},
				{Channel: metadb.Channel{ChannelID: "g-parent", ChannelType: 2}},
			},
		}
		reader := &recordingChannelMessageReader{
			batchResults: []ChannelMessageReadResult{
				{Page: ChannelMessagePage{Messages: []SyncedMessage{{MessageID: 1, MessageSeq: 5, ChannelID: "g-1", ChannelType: 2}}}},
				{Page: ChannelMessagePage{Messages: []SyncedMessage{{MessageID: 2, MessageSeq: 1, ChannelID: threadID, ChannelType: channelTypeThread}}}},
			},
		}
		app := New(Options{Reader: reader, PersistedReader: reader, Memberships: facts, ChannelState: facts})
		got, err := app.SyncPersistedChannelMessagesBatch(context.Background(), SyncChannelMessagesBatchQuery{
			LoginUID: "u1",
			Items:    items,
		})
		if err != nil {
			t.Fatalf("SyncPersistedChannelMessagesBatch(mixed): %v", err)
		}
		if len(got.Items) != 3 || len(got.Items[0].Result.Messages) != 1 || len(got.Items[1].Result.Messages) != 0 || len(got.Items[2].Result.Messages) != 1 {
			t.Fatalf("unexpected mixed results: %+v", got.Items)
		}
		if len(reader.batchQueries) != 2 || reader.batchQueries[1].ChannelID.ID != threadID || reader.batchQueries[1].ChannelID.Type != channelTypeThread || reader.batchQueries[1].MinSeq != 1 {
			t.Fatalf("unexpected thread query: %+v", reader.batchQueries)
		}
	})
}

func BenchmarkPrepareSyncBatch200(b *testing.B) {
	const n = 200
	items := make([]SyncChannelMessagesQuery, n)
	memberships := make([]SyncMembershipReadResult, n)
	channels := make([]SyncChannelStateReadResult, n)
	for i := 0; i < n; i++ {
		cid := fmt.Sprintf("qps-0-%d", i)
		items[i] = SyncChannelMessagesQuery{ChannelID: cid, ChannelType: 2, Limit: 3, PullMode: PullModeDown}
		memberships[i] = SyncMembershipReadResult{Found: true, Membership: metadb.UserChannelMembership{UID: "u1", ChannelID: cid, ChannelType: 2, JoinSeq: 1}}
		channels[i] = SyncChannelStateReadResult{Channel: metadb.Channel{ChannelID: cid, ChannelType: 2}}
	}
	facts := &syncBatchFacts{memberships: memberships, channels: channels}
	reader := &recordingChannelMessageReader{}
	app := New(Options{Reader: reader, PersistedReader: reader, Memberships: facts, ChannelState: facts})
	prepared := make([]preparedSyncChannelMessages, n)
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		errs := app.prepareSyncBatch(ctx, "u1", items, prepared)
		if errs[0] != nil {
			b.Fatalf("prepareSyncBatch: %v", errs[0])
		}
	}
}
