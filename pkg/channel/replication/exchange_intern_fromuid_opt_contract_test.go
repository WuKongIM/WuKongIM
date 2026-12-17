package replication

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/stretchr/testify/require"
)

// TestExchangeInternFromUIDAndHighCardChannelKeyOptContract defines the failure
// modes for upgrading exchangeChannelKeyInternTable (Murmur3 avalanche + 4-slot
// seen filter) and interning Record.FromUID in exchangeCursor before implementation:
//  1. Interleaved warmup across 10,470 sequential channels MUST sustain >= 95%
//     zero-alloc hit rate on internExchangeChannelKey (single lastHash fails
//     under interleaved 2-pass warmup because colliding keys clobber lastHash).
//  2. Decoding an ExchangeReplicate with warm ChannelKey/ChannelID/FromUID,
//     empty ClientMsgNo, and borrowRawBytes=true MUST incur 0 allocs/op (no
//     materialize() allocation for FromUID).
//  3. Mutating wire bytes after decode MUST NOT corrupt FromUID or ClientMsgNo,
//     and oversized FromUID (>96B) falls back cleanly without polluting the cache.
//  4. Concurrent mixed hot/cold decodes stay race-free.
func TestExchangeInternFromUIDAndHighCardChannelKeyOptContract(t *testing.T) {
	t.Run("interleaved_10470_channels_hit_rate_ge_95pct", func(t *testing.T) {
		const channelCount = 10470
		keys := make([][]byte, channelCount)
		for i := range keys {
			keys[i] = []byte(fmt.Sprintf("2:g-exch-hi-%05d", i))
		}
		// Interleaved 2-pass warmup (realistic cold-channel traffic where channels
		// do NOT arrive twice back-to-back in the same hash bucket).
		for pass := 0; pass < 2; pass++ {
			for _, raw := range keys {
				k, ok := internExchangeChannelKey(raw)
				require.True(t, ok)
				require.Equal(t, string(raw), string(k))
			}
		}
		// Measure zero-alloc hit rate across all 10,470 channels via allocs per key.
		// Using lookup-only check: after 2 interleaved passes, >= 95% of channels
		// MUST be resident in exchangeChannelKeyInternTable (0 allocs on lookup).
		resident := 0
		for _, raw := range keys {
			h := exchangeChannelKeyHash(raw)
			set := &exchangeChannelKeyInternTable[h&(exchangeChannelKeyInternSlots-1)]
			for way := 0; way < exchangeChannelKeyInternWays; way++ {
				if p := set[way].Load(); p != nil && bytesEqualString(raw, string(*p)) {
					resident++
					break
				}
			}
		}
		hitRate := float64(resident) / float64(channelCount)
		require.GreaterOrEqual(t, hitRate, 0.95,
			"interleaved 10,470-channel residency = %.2f%% (%d/%d), want >= 95%%", hitRate*100, resident, channelCount)
	})

	t.Run("replicate_record_from_uid_interned_zero_alloc", func(t *testing.T) {
		key := ch.ChannelKey("2:g-fromuid-0001")
		id := ch.ChannelID{ID: "g-fromuid-0001", Type: 2}
		buildBatch := func(fromUID, clientMsgNo string) ExchangeBatch {
			rec := ch.Record{
				ID:                1001,
				Index:             1,
				Epoch:             3,
				FromUID:           fromUID,
				ClientMsgNo:       clientMsgNo,
				Payload:           []byte("replicated body"),
				SizeBytes:         len("replicated body"),
				ServerTimestampMS: 1700000000000,
			}
			cmdID := ch.CommandID{1: 7}
			manifest, _, ok := ch.SealProposalManifest(ch.ProposalManifest{
				Version:      ch.ProposalManifestVersion,
				ChannelEpoch: 3,
				LeaderTerm:   5,
				FenceVersion: 7,
				CommandID:    cmdID,
				BaseOffset:   0,
				LastOffset:   1,
			}, []ch.Record{rec})
			require.True(t, ok)
			return ExchangeBatch{
				Version:  ExchangeVersion,
				Priority: ExchangePriorityForeground,
				Items: []ExchangeItem{
					{
						RequestID: 1,
						Kind:      ExchangeReplicate,
						Replicate: &ReplicateRequest{
							ChannelKey: key,
							ChannelID:  id,
							Leader:     1,
							Follower:   2,
							Manifest:   manifest,
							Records:    []ch.Record{rec},
						},
					},
				},
			}
		}

		batch := buildBatch("u-fromuid-warm-001", "")
		wire, err := EncodeExchangeBatch(batch)
		require.NoError(t, err)

		itemsDst := make([]ExchangeItem, 0, 4)
		reqsDst := make([]ReplicateRequest, 0, 4)
		recordsDst := make([]ch.Record, 0, 4)

		// Warm 2-hit admission for both ChannelKey and FromUID.
		for pass := 0; pass < 3; pass++ {
			var got ExchangeBatch
			got, reqsDst, recordsDst, err = DecodeExchangeBatchBorrowedInto(wire, itemsDst[:0], reqsDst[:0], recordsDst[:0])
			require.NoError(t, err)
			require.Len(t, got.Items, 1)
			require.Equal(t, "u-fromuid-warm-001", got.Items[0].Replicate.Records[0].FromUID)
			itemsDst = got.Items
		}

		// With warm ChannelKey + FromUID, empty ClientMsgNo, and borrowRawBytes=true,
		// DecodeExchangeBatchBorrowedInto MUST allocate 0 objects/op (outside -race,
		// where sync.Pool randomly drops pooled scratch buffers).
		if !raceEnabled {
			allocs := testing.AllocsPerRun(200, func() {
				got, rqs, recs, decErr := DecodeExchangeBatchBorrowedInto(wire, itemsDst[:0], reqsDst[:0], recordsDst[:0])
				if decErr != nil || len(got.Items) != 1 || got.Items[0].Replicate.Records[0].FromUID != "u-fromuid-warm-001" {
					t.Fatalf("unexpected decode: (%+v, %v)", got, decErr)
				}
				itemsDst, reqsDst, recordsDst = got.Items, rqs, recs
			})
			if allocs != 0 {
				t.Fatalf("warm ExchangeReplicate decode (empty ClientMsgNo, borrowed) allocs = %.1f/op, want 0", allocs)
			}
		}

		// Oversized FromUID (>96B) + unique ClientMsgNo decode identically and detach from wire.
		longFrom := "u-long-" + strings.Repeat("a", 110)
		batchLong := buildBatch(longFrom, "cmn-detach-check-001")

		longWire, err := EncodeExchangeBatch(batchLong)
		require.NoError(t, err)
		wireMut := append([]byte(nil), longWire...)
		gotLong, _, _, err := decodeExchangeBatchInto(wireMut, nil, nil, nil, false)
		require.NoError(t, err)
		for i := range wireMut {
			wireMut[i] = 0x77
		}
		require.Equal(t, longFrom, gotLong.Items[0].Replicate.Records[0].FromUID)
		require.Equal(t, "cmn-detach-check-001", gotLong.Items[0].Replicate.Records[0].ClientMsgNo)
		require.Equal(t, []byte("replicated body"), gotLong.Items[0].Replicate.Records[0].Payload)

		// Concurrent decode safety.
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			worker := g
			wg.Add(1)
			go func() {
				defer wg.Done()
				lItems := make([]ExchangeItem, 0, 4)
				lReqs := make([]ReplicateRequest, 0, 4)
				lRecs := make([]ch.Record, 0, 4)
				for iter := 0; iter < 200; iter++ {
					src := wire
					wantFrom := "u-fromuid-warm-001"
					if (worker+iter)%5 == 0 {
						src = longWire
						wantFrom = longFrom
					}
					got, rqs, recs, decErr := DecodeExchangeBatchBorrowedInto(src, lItems[:0], lReqs[:0], lRecs[:0])
					if decErr != nil || got.Items[0].Replicate.Records[0].FromUID != wantFrom {
						t.Errorf("concurrent decode mismatch: got=%+v err=%v", got, decErr)
						return
					}
					lItems, lReqs, lRecs = got.Items, rqs, recs
				}
			}()
		}
		wg.Wait()
	})
}
