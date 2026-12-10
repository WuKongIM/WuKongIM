package cluster

import (
	"context"
	"fmt"
	"testing"

	channelruntime "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/channels"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/stretchr/testify/require"
)

// TestBuildMessageUpdateOverlayReadsContracts verifies:
//  1. Single-channel, contiguous multi-channel, interleaved non-contiguous repeated
//     channels ([A, B, A, C, B]), and full 200-unique-channel chunks map msgGroup
//     and IDs identically with 3-index full-slice isolation.
func TestBuildMessageUpdateOverlayReadsContracts(t *testing.T) {
	// Interleaved non-contiguous channels.
	msgs := []*channelruntime.Message{
		{ChannelID: "A", ChannelType: 2, MessageID: 10},
		{ChannelID: "B", ChannelType: 2, MessageID: 20},
		{ChannelID: "A", ChannelType: 2, MessageID: 11},
		{ChannelID: "C", ChannelType: 1, MessageID: 30},
		{ChannelID: "B", ChannelType: 2, MessageID: 21},
		{ChannelID: "A", ChannelType: 1, MessageID: 40}, // same ID, different ChannelType
	}
	msgGroup := make([]int, len(msgs))
	reads := buildMessageUpdateOverlayReads(msgs, msgGroup)
	require.Len(t, reads, 4)
	require.Equal(t, []int{0, 1, 0, 2, 1, 3}, msgGroup)
	require.Equal(t, []uint64{10, 11}, reads[0].IDs)
	require.Equal(t, []uint64{20, 21}, reads[1].IDs)
	require.Equal(t, []uint64{30}, reads[2].IDs)
	require.Equal(t, []uint64{40}, reads[3].IDs)

	// Prove 3-index isolation: appending to reads[0].IDs must not clobber reads[1].IDs.
	reads[0].IDs = append(reads[0].IDs, 999)
	require.Equal(t, []uint64{20, 21}, reads[1].IDs)

	// Full MaxMessageUpdatePage (200) unique channels.
	fullMsgs := make([]*channelruntime.Message, metadb.MaxMessageUpdatePage)
	for i := range fullMsgs {
		fullMsgs[i] = &channelruntime.Message{
			ChannelID:   fmt.Sprintf("ch-%03d", i),
			ChannelType: 2,
			MessageID:   uint64(1000 + i),
		}
	}
	fullGroups := make([]int, len(fullMsgs))
	fullReads := buildMessageUpdateOverlayReads(fullMsgs, fullGroups)
	require.Len(t, fullReads, metadb.MaxMessageUpdatePage)
	for i, r := range fullReads {
		require.Equal(t, i, fullGroups[i])
		require.Equal(t, fmt.Sprintf("ch-%03d", i), r.ChannelID)
		require.Equal(t, []uint64{uint64(1000 + i)}, r.IDs)
	}
}

// TestOverlayMessageReadResultsSingleAndMultiChunkContracts verifies:
//  1. Single-chunk path (totalTargets <= 200): budget truncation (forward & reverse),
//     first-message overflow -> ErrInvalidArgument, and ErrInvalidArgument retry shrinking to 7.
//  2. Multi-chunk path (totalTargets > 200): slot grouping, aligned truncation, and retry.
func TestOverlayMessageReadResultsSingleAndMultiChunkContracts(t *testing.T) {
	ctx := context.Background()

	// 1a. Single-chunk MaxBytes truncation (forward & reverse) + count==0 ErrInvalidArgument.
	reads := []channels.CommittedRead{
		{ChannelID: channelruntime.ChannelID{ID: "fwd", Type: 2}, Request: channelstore.ReadCommittedRequest{MaxBytes: 12, Reverse: false}},
		{ChannelID: channelruntime.ChannelID{ID: "rev", Type: 2}, Request: channelstore.ReadCommittedRequest{MaxBytes: 12, Reverse: true}},
		{ChannelID: channelruntime.ChannelID{ID: "tiny", Type: 2}, Request: channelstore.ReadCommittedRequest{MaxBytes: 4, Reverse: false}},
	}
	results := []channels.CommittedReadResult{
		{Read: channelstore.ReadCommittedResult{Messages: []channelruntime.Message{
			{ChannelID: "fwd", ChannelType: 2, MessageID: 1, MessageSeq: 10, Payload: []byte("aaaa")},
			{ChannelID: "fwd", ChannelType: 2, MessageID: 2, MessageSeq: 11, Payload: []byte("bbbb")},
		}}},
		{Read: channelstore.ReadCommittedResult{Messages: []channelruntime.Message{
			{ChannelID: "rev", ChannelType: 2, MessageID: 3, MessageSeq: 20, Payload: []byte("cccc")},
			{ChannelID: "rev", ChannelType: 2, MessageID: 4, MessageSeq: 19, Payload: []byte("dddd")},
		}}},
		{Read: channelstore.ReadCommittedResult{Messages: []channelruntime.Message{
			{ChannelID: "tiny", ChannelType: 2, MessageID: 5, MessageSeq: 30, Payload: []byte("ee")},
		}}},
	}
	err := overlayMessageReadResultsBySlot(ctx, reads, results, nil, nil, func(_ context.Context, chunk []*channelruntime.Message) error {
		for _, m := range chunk {
			m.Payload = []byte("12345678") // 8 bytes each: 2nd overflows MaxBytes=12; 1st overflows MaxBytes=4
			m.Version = 2
		}
		return nil
	})
	require.NoError(t, err)
	require.True(t, results[0].ContentTruncated)
	require.Len(t, results[0].Read.Messages, 1)
	require.Equal(t, uint64(11), results[0].Read.NextSeq)
	require.True(t, results[1].ContentTruncated)
	require.Len(t, results[1].Read.Messages, 1)
	require.Equal(t, uint64(19), results[1].Read.NextSeq)
	require.ErrorIs(t, results[2].Err, metadb.ErrInvalidArgument)
	require.Nil(t, results[2].Read.Messages)

	// 1b. Single-chunk ErrInvalidArgument shrink-to-7 retry when len(chunk) > 7.
	const nRetry = 16
	retryReads := make([]channels.CommittedRead, nRetry)
	retryResults := make([]channels.CommittedReadResult, nRetry)
	for i := 0; i < nRetry; i++ {
		chID := fmt.Sprintf("r-%d", i)
		retryReads[i] = channels.CommittedRead{ChannelID: channelruntime.ChannelID{ID: chID, Type: 2}, Request: channelstore.ReadCommittedRequest{MaxBytes: 1024}}
		retryResults[i] = channels.CommittedReadResult{Read: channelstore.ReadCommittedResult{Messages: []channelruntime.Message{
			{ChannelID: chID, ChannelType: 2, MessageID: uint64(i + 1), MessageSeq: 1, Payload: []byte("old")},
		}}}
	}
	var chunkSizes []int
	err = overlayMessageReadResultsBySlot(ctx, retryReads, retryResults, nil, nil, func(_ context.Context, chunk []*channelruntime.Message) error {
		chunkSizes = append(chunkSizes, len(chunk))
		if len(chunk) > 7 {
			return metadb.ErrInvalidArgument
		}
		for _, m := range chunk {
			m.Payload = []byte("new")
		}
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, []int{16, 7, 7, 2}, chunkSizes)
	for i := 0; i < nRetry; i++ {
		require.Equal(t, "new", string(retryResults[i].Read.Messages[0].Payload))
	}

	// 2. Multi-chunk (>200 targets) slot-grouped path preserves every message overlay.
	const nWide = 230
	wideReads := make([]channels.CommittedRead, nWide)
	wideResults := make([]channels.CommittedReadResult, nWide)
	for i := 0; i < nWide; i++ {
		chID := fmt.Sprintf("w-%03d", i)
		wideReads[i] = channels.CommittedRead{ChannelID: channelruntime.ChannelID{ID: chID, Type: 2}, Request: channelstore.ReadCommittedRequest{MaxBytes: 1024}}
		wideResults[i] = channels.CommittedReadResult{Read: channelstore.ReadCommittedResult{Messages: []channelruntime.Message{
			{ChannelID: chID, ChannelType: 2, MessageID: uint64(i + 1), MessageSeq: 1, Payload: []byte("base")},
		}}}
	}
	err = overlayMessageReadResultsBySlot(
		ctx,
		wideReads,
		wideResults,
		func(key string) multiraft.SlotID { return multiraft.SlotID((int(key[len(key)-1]) % 4) + 1) },
		func(slot multiraft.SlotID) (multiraft.NodeID, error) { return multiraft.NodeID((slot % 2) + 1), nil },
		func(_ context.Context, chunk []*channelruntime.Message) error {
			for _, m := range chunk {
				m.Payload = []byte("wide-edited")
			}
			return nil
		},
	)
	require.NoError(t, err)
	for i := 0; i < nWide; i++ {
		require.Equal(t, "wide-edited", string(wideResults[i].Read.Messages[0].Payload))
	}
}
