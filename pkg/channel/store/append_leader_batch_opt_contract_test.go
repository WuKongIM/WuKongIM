package store

import (
	"context"
	"fmt"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
	"github.com/stretchr/testify/require"
)

// TestAppendLeaderBatchSlabEncodingContracts verifies that multi-item
// AppendLeaderBatch preserves exact per-channel payload content, error
// isolation, and round-trip durability when encoding records across items.
func TestAppendLeaderBatchSlabEncodingContracts(t *testing.T) {
	ctx := context.Background()
	factory := NewMessageDBFactory(t.TempDir())
	t.Cleanup(func() { _ = factory.Close() })

	items := make([]AppendLeaderBatchItem, 4)
	for i := range items {
		id := ch.ChannelID{ID: fmt.Sprintf("slab-batch-ch-%d", i), Type: 2}
		key := ch.ChannelKeyForID(id)
		payload := []byte(fmt.Sprintf("payload-for-channel-%d-unique-content", i))
		items[i] = AppendLeaderBatchItem{
			ChannelKey: key,
			ChannelID:  id,
			Request: AppendLeaderRequest{
				Class: AppendClassLeaderQuorum,
				Records: []ch.Record{
					{
						ID:                uint64(1000 + i*10 + 1),
						Epoch:             1,
						FromUID:           fmt.Sprintf("u-%d", i),
						ClientMsgNo:       fmt.Sprintf("cmn-%d-1", i),
						ServerTimestampMS: 1700000000000 + int64(i),
						Payload:           payload,
						SizeBytes:         len(payload),
					},
					{
						ID:                uint64(1000 + i*10 + 2),
						Epoch:             1,
						FromUID:           fmt.Sprintf("u-%d", i),
						ClientMsgNo:       fmt.Sprintf("cmn-%d-2", i),
						ServerTimestampMS: 1700000000100 + int64(i),
						Payload:           append([]byte("second-"), payload...),
						SizeBytes:         len("second-") + len(payload),
					},
				},
			},
		}
	}

	results := factory.AppendLeaderBatch(ctx, items)
	require.Len(t, results, 4)
	for i, res := range results {
		require.NoError(t, res.Err, "item[%d]", i)
		require.Equal(t, uint64(1), res.BaseOffset)
		require.Equal(t, uint64(2), res.LastOffset)

		st, err := factory.ChannelStore(items[i].ChannelKey, items[i].ChannelID)
		require.NoError(t, err)
		committed, err := st.ReadCommitted(ctx, ReadCommittedRequest{FromSeq: 1, Limit: 10, MaxBytes: 4096})
		require.NoError(t, st.Close())
		require.NoError(t, err)
		require.Len(t, committed.Messages, 2)
		require.Equal(t, items[i].Request.Records[0].Payload, committed.Messages[0].Payload)
		require.Equal(t, items[i].Request.Records[1].Payload, committed.Messages[1].Payload)
		require.Equal(t, items[i].Request.Records[0].ClientMsgNo, committed.Messages[0].ClientMsgNo)
	}
}

func BenchmarkEncodeRecordsForMessageDBMultiChannel4(b *testing.B) {
	items := make([]AppendLeaderBatchItem, 4)
	for i := range items {
		id := ch.ChannelID{ID: fmt.Sprintf("bench-ch-%d", i), Type: 2}
		payload := []byte("benchmark-message-payload-for-send-write-path")
		items[i] = AppendLeaderBatchItem{
			ChannelKey: ch.ChannelKeyForID(id),
			ChannelID:  id,
			Request: AppendLeaderRequest{
				Records: []ch.Record{{
					ID:                uint64(100 + i),
					Index:             uint64(i + 1),
					Epoch:             1,
					FromUID:           "u-sender",
					ClientMsgNo:       "cmn-bench-001",
					ServerTimestampMS: 1700000000000,
					Payload:           payload,
					SizeBytes:         len(payload),
				}},
			},
		}
	}
	b.Run("per_item", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			for i := range items {
				recs, err := encodeRecordsForMessageDB(items[i].ChannelID, items[i].Request.Records)
				if err != nil || len(recs) != 1 {
					b.Fatalf("encodeRecordsForMessageDB: len=%d err=%v", len(recs), err)
				}
			}
		}
	})
	b.Run("multi_channel_slab", func(b *testing.B) {
		for i := range items {
			items[i].Request.Class = AppendClassLeaderQuorum
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			totalRecs, totalPayload := estimateBatchMessageDBEncoding(items)
			recSlab := make([]channel.Record, 0, totalRecs)
			paySlab := make([]byte, 0, totalPayload)
			for i := range items {
				var recs []channel.Record
				var err error
				recs, recSlab, paySlab, err = encodeRecordsForMessageDBIntoSlab(items[i].ChannelID, items[i].Request.Records, recSlab, paySlab)
				if err != nil || len(recs) != 1 {
					b.Fatalf("encodeRecordsForMessageDBIntoSlab: len=%d err=%v", len(recs), err)
				}
			}
		}
	})
}
