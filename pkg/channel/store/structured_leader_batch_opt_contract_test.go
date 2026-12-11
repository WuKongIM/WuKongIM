package store

import (
	"context"
	"encoding/hex"
	"fmt"
	"sync"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/stretchr/testify/require"
)

// TestAppendLeaderBatchIntoStructuredAndMixedFailureModes verifies all failure
// modes for pooled AppendLeaderBatchInto scratch and the structured native
// message fast path:
//  1. Mixed batch with invalid class, native records, and MQTT publication
//     metadata records preserves per-item error isolation and durable content.
//  2. Concurrent AppendLeaderBatchInto calls across channels with exact proposal
//     manifests + retries never alias pooled scratch slices under -race.
//  3. Invalid publication metadata fails closed without mutating sibling channels.
func TestAppendLeaderBatchIntoStructuredAndMixedFailureModes(t *testing.T) {
	ctx := context.Background()
	factory := NewMessageDBFactory(t.TempDir())
	t.Cleanup(func() { require.NoError(t, factory.Close()) })

	validPubMeta, err := hex.DecodeString("01010100000000000003e800016e00016300017400030600017800036f6e65020000003c06000178000374776f")
	require.NoError(t, err)

	nativeID := ch.ChannelID{ID: "mixed-native", Type: 2}
	pubID := ch.ChannelID{ID: "mixed-pub", Type: 2}
	badClassID := ch.ChannelID{ID: "mixed-bad-class", Type: 2}
	badPubID := ch.ChannelID{ID: "mixed-bad-pub", Type: 2}

	nativePayload := []byte("native-fast-path-payload")
	pubPayload := []byte("pub-metadata-payload")
	items := []AppendLeaderBatchItem{
		{
			ChannelKey: ch.ChannelKeyForID(badClassID),
			ChannelID:  badClassID,
			Request: AppendLeaderRequest{
				Class:   AppendClass(99),
				Records: []ch.Record{{ID: 1, Epoch: 1, Payload: nativePayload, SizeBytes: len(nativePayload), ServerTimestampMS: 1000}},
			},
		},
		{
			ChannelKey: ch.ChannelKeyForID(nativeID),
			ChannelID:  nativeID,
			Request: AppendLeaderRequest{
				Class: AppendClassLeaderQuorum,
				Records: []ch.Record{{
					ID: 101, Index: 1, Epoch: 1, FromUID: "u-n", ClientMsgNo: "cm-n",
					ServerTimestampMS: 1700000000001, SyncOnce: true, RedDot: true, Setting: 2, Expire: 60,
					Payload: nativePayload, SizeBytes: len(nativePayload),
				}},
				ServerAllocatedMessageIDs: true,
			},
		},
		{
			ChannelKey: ch.ChannelKeyForID(badPubID),
			ChannelID:  badPubID,
			Request: AppendLeaderRequest{
				Class: AppendClassLeaderQuorum,
				Records: []ch.Record{{
					ID: 102, Index: 1, Epoch: 1, Payload: pubPayload,
					PublicationMetadata: []byte{1}, SizeBytes: len(pubPayload) + 1, ServerTimestampMS: 1000,
				}},
			},
		},
		{
			ChannelKey: ch.ChannelKeyForID(pubID),
			ChannelID:  pubID,
			Request: AppendLeaderRequest{
				Class: AppendClassLeaderQuorum,
				Records: []ch.Record{{
					ID: 103, Index: 1, Epoch: 1, FromUID: "u-p", ClientMsgNo: "cm-p",
					Payload: pubPayload, PublicationMetadata: validPubMeta,
					SizeBytes: len(pubPayload) + len(validPubMeta), ServerTimestampMS: 1000,
				}},
				ServerAllocatedMessageIDs: true,
			},
		},
	}

	var dst [4]AppendLeaderBatchResult
	res := factory.AppendLeaderBatchInto(ctx, items, dst[:0])
	require.Len(t, res, 4)
	require.ErrorIs(t, res[0].Err, ch.ErrInvalidConfig)
	require.Equal(t, AppendOutcomeDefinitelyNotWritten, res[0].Outcome)

	require.NoError(t, res[1].Err)
	require.Equal(t, uint64(1), res[1].LastOffset)

	require.ErrorIs(t, res[2].Err, ch.ErrInvalidConfig)
	require.Equal(t, AppendOutcomeDefinitelyNotWritten, res[2].Outcome)

	require.NoError(t, res[3].Err)
	require.Equal(t, uint64(1), res[3].LastOffset)

	// Verify both persisted channels round-trip identically.
	stNative, err := factory.ChannelStore(ch.ChannelKeyForID(nativeID), nativeID)
	require.NoError(t, err)
	gotNative, err := stNative.ReadCommitted(ctx, ReadCommittedRequest{FromSeq: 1, Limit: 4, MaxBytes: 4096})
	require.NoError(t, stNative.Close())
	require.NoError(t, err)
	require.Len(t, gotNative.Messages, 1)
	require.Equal(t, nativePayload, gotNative.Messages[0].Payload)
	require.Equal(t, "u-n", gotNative.Messages[0].FromUID)
	require.Equal(t, "cm-n", gotNative.Messages[0].ClientMsgNo)
	require.Equal(t, uint32(60), gotNative.Messages[0].Expire)
	require.True(t, gotNative.Messages[0].SyncOnce)
	require.True(t, gotNative.Messages[0].RedDot)

	stPub, err := factory.ChannelStore(ch.ChannelKeyForID(pubID), pubID)
	require.NoError(t, err)
	gotPub, err := stPub.ReadCommitted(ctx, ReadCommittedRequest{FromSeq: 1, Limit: 4, MaxBytes: 4096})
	require.NoError(t, stPub.Close())
	require.NoError(t, err)
	require.Len(t, gotPub.Messages, 1)
	require.Equal(t, pubPayload, gotPub.Messages[0].Payload)
	require.Equal(t, validPubMeta, gotPub.Messages[0].PublicationMetadata)

	// Concurrent exact appends across 8 channels verifying pooled scratch isolation.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			id := ch.ChannelID{ID: fmt.Sprintf("conc-struct-%d", worker), Type: 2}
			key := ch.ChannelKeyForID(id)
			var prevDigest [32]byte
			var outBuf [1]AppendLeaderBatchResult
			for seq := uint64(1); seq <= 15; seq++ {
				payload := []byte(fmt.Sprintf("w-%d-s-%d", worker, seq))
				rec := ch.Record{
					ID: uint64(worker*1000+100) + seq, Index: seq, Epoch: 1,
					FromUID: fmt.Sprintf("u-%d", worker), ClientMsgNo: fmt.Sprintf("cm-%d-%d", worker, seq),
					ServerTimestampMS: 1700000000000 + int64(seq),
					Payload:           payload, SizeBytes: len(payload),
				}
				var prevIdx, prevTerm uint64
				if seq > 1 {
					prevIdx = seq - 1
					prevTerm = 1
				}
				manifest, tail, ok := ch.SealProposalManifestTail(ch.ProposalManifest{
					Version:      ch.ProposalVersionForRecords([]ch.Record{rec}),
					ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1,
					CommandID:  ch.CommandID{byte(worker + 1), byte(seq)},
					BaseOffset: seq - 1, LastOffset: seq,
					PreviousIndex: prevIdx, PreviousTerm: prevTerm, PreviousDigest: prevDigest,
				}, []ch.Record{rec})
				if !ok {
					t.Errorf("SealProposalManifestTail failed")
					return
				}
				prevDigest = tail.Digest

				r := factory.AppendLeaderBatchInto(ctx, []AppendLeaderBatchItem{{
					ChannelKey: key, ChannelID: id,
					Request: AppendLeaderRequest{
						Class: AppendClassLeaderQuorum, Records: []ch.Record{rec},
						Committed: seq, ExactBaseOffset: true, ExpectedBaseOffset: seq - 1,
						Proposal: manifest, ServerAllocatedMessageIDs: true,
					},
				}}, outBuf[:0])
				if len(r) != 1 || r[0].Err != nil || r[0].Outcome != AppendOutcomeDurable || r[0].LastOffset != seq {
					t.Errorf("worker %d seq %d got %+v", worker, seq, r)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}

func BenchmarkAppendLeaderBatchIntoNative(b *testing.B) {
	ctx := context.Background()
	factory := NewMessageDBFactory(b.TempDir())
	defer func() { _ = factory.Close() }()

	id := ch.ChannelID{ID: "bench-leader-into", Type: 2}
	key := ch.ChannelKeyForID(id)
	payload := []byte("benchmark-leader-batch-into-native-payload")
	var outBuf [1]AppendLeaderBatchResult
	items := []AppendLeaderBatchItem{{
		ChannelKey: key, ChannelID: id,
		Request: AppendLeaderRequest{
			Class: AppendClassLeaderQuorum,
			Records: []ch.Record{{
				Epoch: 1, FromUID: "u-bench", ServerTimestampMS: 1700000000001,
				Payload: payload, SizeBytes: len(payload),
			}},
			ServerAllocatedMessageIDs: true,
		},
	}}
	cmns := make([]string, b.N)
	for i := range cmns {
		cmns[i] = fmt.Sprintf("cm-bench-%d", i)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		seq := uint64(i + 1)
		items[0].Request.Records[0].ID = seq
		items[0].Request.Records[0].Index = seq
		items[0].Request.Records[0].ClientMsgNo = cmns[i]
		res := factory.AppendLeaderBatchInto(ctx, items, outBuf[:0])
		if len(res) != 1 || res[0].Err != nil {
			b.Fatalf("AppendLeaderBatchInto: %+v", res)
		}
	}
}
