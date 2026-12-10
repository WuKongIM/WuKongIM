package replication

import (
	"bytes"
	"fmt"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
	"github.com/stretchr/testify/require"
)

func sampleReplicationBatch(t testing.TB, itemCount int, withPubMeta bool) ExchangeBatch {
	t.Helper()
	var pubMeta []byte
	if withPubMeta {
		var err error
		pubMeta, err = publication.Encode(publication.Metadata{
			Source:             publication.SourceMQTT,
			QoS:                1,
			AcceptedAtMS:       1_700_000_000_000,
			PublisherNamespace: "main",
			PublisherClientID:  "mqtt-client-1",
			OriginalTopic:      "wk/v1/groups/Z3JvdXAtMDAx/messages",
		})
		require.NoError(t, err)
	}
	items := make([]ExchangeItem, itemCount)
	for i := 0; i < itemCount; i++ {
		var cmdID ch.CommandID
		var prevDigest ch.EntryDigest
		cmdID[0] = byte(i + 1)
		prevDigest[0] = byte(i + 10)
		payload := bytes.Repeat([]byte(fmt.Sprintf("msg-%02d-", i)), 16)
		rec := ch.Record{
			ID:                  uint64(1000 + i),
			Index:               uint64(50 + i),
			Epoch:               3,
			Setting:             1,
			FromUID:             fmt.Sprintf("user-%02d", i%4),
			ClientMsgNo:         fmt.Sprintf("cmn-%04d", i),
			ServerTimestampMS:   1_700_000_000_000 + int64(i),
			Payload:             payload,
			PublicationMetadata: bytes.Clone(pubMeta),
			SizeBytes:           len(payload) + len(pubMeta),
		}
		recs := []ch.Record{rec}
		manifestVersion := ch.ProposalVersionForRecords(recs)
		manifest, _, ok := ch.SealProposalManifest(ch.ProposalManifest{
			Version:        manifestVersion,
			ChannelEpoch:   3,
			LeaderTerm:     7,
			FenceVersion:   2,
			CommandID:      cmdID,
			BaseOffset:     uint64(49 + i),
			LastOffset:     uint64(50 + i),
			PreviousTerm:   7,
			PreviousIndex:  uint64(49 + i),
			PreviousDigest: prevDigest,
		}, recs)
		require.True(t, ok)
		req := ReplicateRequest{
			ChannelKey:                ch.ChannelKey(fmt.Sprintf("2:group-%03d", i)),
			ChannelID:                 ch.ChannelID{ID: fmt.Sprintf("group-%03d", i), Type: 2},
			Leader:                    1,
			Follower:                  2,
			Manifest:                  manifest,
			Records:                   recs,
			Committed:                 uint64(49 + i),
			ServerAllocatedMessageIDs: true,
			Writer:                    AuthorityID{ChannelEpoch: 3, LeaderTerm: 7, FenceVersion: 2},
		}
		items[i] = ExchangeItem{
			RequestID: uint64(i + 1),
			Kind:      ExchangeReplicate,
			Replicate: &req,
		}
	}
	return ExchangeBatch{
		Version:  ExchangeVersion,
		Priority: ExchangePriorityForeground,
		Items:    items,
	}
}

func sampleReplicationResult(batch ExchangeBatch) ExchangeBatchResult {
	items := make([]ExchangeItemResult, len(batch.Items))
	for i, item := range batch.Items {
		items[i] = ExchangeItemResult{
			RequestID: item.RequestID,
			Replicate: ReplicateResult{
				Status:     ReplicateDurable,
				LastOffset: item.Replicate.Manifest.LastOffset,
				Proof: ReplicateProof{
					ChannelKey: item.Replicate.ChannelKey,
					ChannelID:  item.Replicate.ChannelID,
					Leader:     item.Replicate.Leader,
					Follower:   item.Replicate.Follower,
					Manifest:   item.Replicate.Manifest,
				},
			},
		}
	}
	return ExchangeBatchResult{
		Version: ExchangeVersion,
		Items:   items,
	}
}

func TestExchangeCodecFailureModesOwnershipAndSliceIsolation(t *testing.T) {
	for _, withMeta := range []bool{false, true} {
		batch := sampleReplicationBatch(t, 8, withMeta)
		encoded, err := EncodeExchangeBatch(batch)
		require.NoError(t, err)

		wireCopy := bytes.Clone(encoded)
		decoded, _, err := DecodeExchangeBatchInto(wireCopy, nil, nil)
		require.NoError(t, err)
		require.Equal(t, batch, decoded)

		// Mutating wireCopy must not affect decoded strings/payloads/metadata.
		clear(wireCopy)
		require.Equal(t, batch, decoded)

		// Appending to one record's Payload or PublicationMetadata must never overwrite a sibling.
		origSecondPayload := bytes.Clone(decoded.Items[1].Replicate.Records[0].Payload)
		_ = append(decoded.Items[0].Replicate.Records[0].Payload, []byte("SENTINEL")...)
		require.Equal(t, origSecondPayload, decoded.Items[1].Replicate.Records[0].Payload)
		if withMeta {
			origSecondMeta := bytes.Clone(decoded.Items[1].Replicate.Records[0].PublicationMetadata)
			_ = append(decoded.Items[0].Replicate.Records[0].PublicationMetadata, []byte("META")...)
			require.Equal(t, origSecondMeta, decoded.Items[1].Replicate.Records[0].PublicationMetadata)
		}

		// Truncated and trailing-byte frames must fail closed.
		for cut := 0; cut < len(encoded); cut += max(1, len(encoded)/17) {
			_, _, decErr := DecodeExchangeBatchInto(encoded[:cut], nil, nil)
			require.Error(t, decErr, "cut %d", cut)
		}
		_, _, decErr := DecodeExchangeBatchInto(append(bytes.Clone(encoded), 0x00), nil, nil)
		require.Error(t, decErr)

		// Result round-trip, ownership isolation, and truncation checks.
		result := sampleReplicationResult(batch)
		encodedRes, err := EncodeExchangeBatchResult(result)
		require.NoError(t, err)
		resWireCopy := bytes.Clone(encodedRes)
		decodedRes, err := DecodeExchangeBatchResultInto(resWireCopy, nil)
		require.NoError(t, err)
		require.Equal(t, result, decodedRes)
		clear(resWireCopy)
		require.Equal(t, result, decodedRes)
		for cut := 0; cut < len(encodedRes); cut += max(1, len(encodedRes)/17) {
			_, rErr := DecodeExchangeBatchResultInto(encodedRes[:cut], nil)
			require.Error(t, rErr, "res cut %d", cut)
		}
		_, rErr := DecodeExchangeBatchResultInto(append(bytes.Clone(encodedRes), 0x01), nil)
		require.Error(t, rErr)
	}
}

func BenchmarkExchangeBatchCodec16Items(b *testing.B) {
	batch := sampleReplicationBatch(b, 16, false)
	encoded, err := EncodeExchangeBatch(batch)
	if err != nil {
		b.Fatal(err)
	}
	res := sampleReplicationResult(batch)
	encodedRes, err := EncodeExchangeBatchResult(res)
	if err != nil {
		b.Fatal(err)
	}

	b.Run("EncodeBatch16", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(encoded)))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			out, err := EncodeExchangeBatch(batch)
			if err != nil || len(out) != len(encoded) {
				b.Fatalf("encode failed: %v", err)
			}
		}
	})

	b.Run("DecodeBatch16Into", func(b *testing.B) {
		itemsDst := make([]ExchangeItem, 0, 16)
		reqsDst := make([]ReplicateRequest, 0, 16)
		b.ReportAllocs()
		b.SetBytes(int64(len(encoded)))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			got, reqs, err := DecodeExchangeBatchInto(encoded, itemsDst, reqsDst)
			if err != nil || len(got.Items) != 16 {
				b.Fatalf("decode failed: %v", err)
			}
			itemsDst = got.Items
			reqsDst = reqs
		}
	})

	b.Run("EncodeResult16", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(encodedRes)))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			out, err := EncodeExchangeBatchResult(res)
			if err != nil || len(out) != len(encodedRes) {
				b.Fatalf("encode result failed: %v", err)
			}
		}
	})

	b.Run("DecodeResult16Into", func(b *testing.B) {
		dst := make([]ExchangeItemResult, 0, 16)
		b.ReportAllocs()
		b.SetBytes(int64(len(encodedRes)))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			got, err := DecodeExchangeBatchResultInto(encodedRes, dst)
			if err != nil || len(got.Items) != 16 {
				b.Fatalf("decode result failed: %v", err)
			}
			dst = got.Items
		}
	})
}
