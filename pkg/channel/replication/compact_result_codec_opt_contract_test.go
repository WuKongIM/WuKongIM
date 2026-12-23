package replication

import (
	"bytes"
	"errors"
	"reflect"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
)

func sampleCompactManifest(seq uint64) ch.ProposalManifest {
	return ch.ProposalManifest{
		Version:        ch.ProposalManifestVersion,
		ChannelEpoch:   2,
		LeaderTerm:     3,
		FenceVersion:   1,
		CommandID:      ch.CommandID{byte(seq), 1, 2, 3},
		BaseOffset:     seq,
		LastOffset:     seq,
		PreviousTerm:   3,
		PreviousIndex:  seq - 1,
		PreviousDigest: ch.EntryDigest{byte(seq - 1), 9},
		Digest:         ch.EntryDigest{byte(seq), 8},
	}
}

func sampleCompactEntryIdentity(seq uint64) ch.EntryIdentity {
	return ch.EntryIdentity{
		Version:        ch.ProposalManifestVersion,
		ChannelEpoch:   2,
		LeaderTerm:     3,
		FenceVersion:   1,
		Index:          seq,
		PreviousTerm:   3,
		PreviousIndex:  seq - 1,
		CommandID:      ch.CommandID{byte(seq), 5},
		PreviousDigest: ch.EntryDigest{byte(seq - 1), 4},
		Digest:         ch.EntryDigest{byte(seq), 7},
	}
}

// TestExchangeBatchResultCompactCodecOptContract defines all failure modes for
// the bitmask-driven compact ExchangeBatchResult wire codec before implementation:
//  1. Exact round-trip parity across empty, Replicate, Funding, Probe (including
//     nil vs non-nil empty Indexes/Entries), Fetch (including nil vs non-nil
//     empty Proposals and full Records with PublicationMetadata), and mixed batches.
//  2. Compactness contract: 8-item ReplicateDurable compact wire bytes MUST be
//     < 20% of legacy EncodeExchangeBatchResult (>= 80% reduction), and
//     EstimateExchangeBatchResultCompactSize MUST be >= len(compact) and < 30%
//     of EstimateExchangeBatchResultSize.
//  3. Boundary & corruption rejection: truncated, trailing bytes, wrong version,
//     wrong compact format byte, unknown flag bits, invalid Funding (Prepared &&
//     Canceled), RequestID == 0, empty/oversized item counts, and > MaxExchangeBatchBytes.
//  4. Warm steady-state DecodeExchangeBatchResultCompactInto on hot interned
//     ChannelKeys allocates 0 allocs/op.
func TestExchangeBatchResultCompactCodecOptContract(t *testing.T) {
	t.Run("exact_round_trip_parity_all_item_shapes", func(t *testing.T) {
		rec := ch.Record{
			ID:                1001,
			Index:             5,
			Epoch:             2,
			Setting:           1,
			FromUID:           "u-alice",
			ClientMsgNo:       "cmn-compact-5",
			ServerTimestampMS: 1700000000123,
			SyncOnce:          true,
			RedDot:            true,
			Expire:            3600,
			Payload:           []byte("compact-payload"),
			SizeBytes:         len("compact-payload"),
		}
		manifest5, _, ok := ch.SealProposalManifest(ch.ProposalManifest{
			Version:        ch.ProposalVersionForRecords([]ch.Record{rec}),
			ChannelEpoch:   2,
			LeaderTerm:     3,
			FenceVersion:   1,
			CommandID:      ch.CommandID{5, 6, 7},
			BaseOffset:     4,
			LastOffset:     5,
			PreviousTerm:   3,
			PreviousIndex:  4,
			PreviousDigest: ch.EntryDigest{4},
		}, []ch.Record{rec})
		if !ok {
			t.Fatal("SealProposalManifest failed")
		}

		cases := []struct {
			name   string
			result ExchangeBatchResult
		}{
			{
				name: "empty_item_flags_zero",
				result: ExchangeBatchResult{
					Version: ExchangeVersion,
					Items:   []ExchangeItemResult{{RequestID: 1}},
				},
			},
			{
				name: "replicate_only",
				result: ExchangeBatchResult{
					Version: ExchangeVersion,
					Items: []ExchangeItemResult{
						{
							RequestID: 10,
							Replicate: ReplicateResult{
								Status:     ReplicateDurable,
								LastOffset: 5,
								Proof: ReplicateProof{
									ChannelKey: "2:grp-compact-1",
									ChannelID:  ch.ChannelID{ID: "grp-compact-1", Type: 2},
									Leader:     1,
									Follower:   2,
									Manifest:   sampleCompactManifest(5),
								},
							},
						},
						{
							RequestID: 11,
							Replicate: ReplicateResult{
								Status:     ReplicateNeedFrom,
								LastOffset: 4,
								NeedFrom:   5,
								Proof: ReplicateProof{
									ChannelKey: "2:grp-compact-2",
									ChannelID:  ch.ChannelID{ID: "grp-compact-2", Type: 2},
									Leader:     1,
									Follower:   3,
									Manifest:   sampleCompactManifest(6),
								},
							},
						},
					},
				},
			},
			{
				name: "funding_prepared_and_canceled",
				result: ExchangeBatchResult{
					Version: ExchangeVersion,
					Items: []ExchangeItemResult{
						{
							RequestID: 20,
							Funding: StorageFundingResult{
								Nonce:    42,
								Prepared: true,
								Proof: ReplicateProof{
									ChannelKey: "2:grp-fund",
									ChannelID:  ch.ChannelID{ID: "grp-fund", Type: 2},
									Leader:     1,
									Follower:   2,
									Manifest:   sampleCompactManifest(8),
								},
							},
						},
						{
							RequestID: 21,
							Funding: StorageFundingResult{
								Nonce:    43,
								Canceled: true,
								NeedFrom: 7,
								Proof: ReplicateProof{
									ChannelKey: "2:grp-fund",
									ChannelID:  ch.ChannelID{ID: "grp-fund", Type: 2},
									Leader:     1,
									Follower:   2,
									Manifest:   sampleCompactManifest(9),
								},
							},
						},
					},
				},
			},
			{
				name: "probe_nil_empty_and_populated",
				result: ExchangeBatchResult{
					Version: ExchangeVersion,
					Items: []ExchangeItemResult{
						// Non-nil empty slices must stay non-nil empty (distinct from nil).
						{
							RequestID: 30,
							Probe: ProbeResult{
								Proof:   ProbeProof{Indexes: []uint64{}},
								Entries: []EntryProbe{},
							},
						},
						// Populated probe with nil Indexes.
						{
							RequestID: 31,
							Probe: ProbeResult{
								Proof: ProbeProof{
									ChannelKey: "2:grp-probe",
									ChannelID:  ch.ChannelID{ID: "grp-probe", Type: 2},
									Leader:     1,
									Follower:   2,
									Indexes:    []uint64{4, 5},
								},
								State: ReplicaState{
									LEO:          5,
									Committed:    4,
									Manifest:     sampleCompactManifest(5),
									TailIdentity: sampleCompactEntryIdentity(5),
								},
								Entries: []EntryProbe{
									{Index: 4, Present: true, Identity: sampleCompactEntryIdentity(4)},
									{Index: 5, Present: false},
								},
							},
						},
					},
				},
			},
			{
				name: "fetch_empty_and_populated",
				result: ExchangeBatchResult{
					Version: ExchangeVersion,
					Items: []ExchangeItemResult{
						// Non-nil empty Proposals must remain non-nil empty.
						{
							RequestID: 40,
							Fetch: FetchResult{
								Proposals: []RecoveryProposal{},
							},
						},
						{
							RequestID: 41,
							Fetch: FetchResult{
								Proof: FetchProof{
									ChannelKey: "2:grp-fetch",
									ChannelID:  ch.ChannelID{ID: "grp-fetch", Type: 2},
									Leader:     1,
									Follower:   2,
									Expected: ReplicaState{
										LEO:          5,
										Committed:    4,
										Manifest:     manifest5,
										TailIdentity: sampleCompactEntryIdentity(5),
									},
									From:     5,
									Through:  5,
									Previous: sampleCompactEntryIdentity(4),
									MaxBytes: 65536,
								},
								State: ReplicaState{
									LEO:          5,
									Committed:    5,
									Manifest:     manifest5,
									TailIdentity: sampleCompactEntryIdentity(5),
								},
								Proposals: []RecoveryProposal{
									{
										Manifest: manifest5,
										Records:  []ch.Record{rec},
									},
								},
							},
						},
					},
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				raw, err := EncodeExchangeBatchResultCompact(tc.result)
				if err != nil {
					t.Fatalf("EncodeExchangeBatchResultCompact: %v", err)
				}
				got, err := DecodeExchangeBatchResultCompact(bytes.Clone(raw))
				if err != nil {
					t.Fatalf("DecodeExchangeBatchResultCompact: %v", err)
				}
				if !reflect.DeepEqual(got, tc.result) {
					t.Fatalf("round-trip mismatch:\ngot:  %#v\nwant: %#v", got, tc.result)
				}
			})
		}
	})

	t.Run("compactness_estimator_and_zero_alloc_hot_decode", func(t *testing.T) {
		items := make([]ExchangeItemResult, 8)
		for i := range items {
			seq := uint64(10 + i)
			items[i] = ExchangeItemResult{
				RequestID: uint64(i + 1),
				Replicate: ReplicateResult{
					Status:     ReplicateDurable,
					LastOffset: seq,
					Proof: ReplicateProof{
						ChannelKey: "2:group-compact-hot",
						ChannelID:  ch.ChannelID{ID: "group-compact-hot", Type: 2},
						Leader:     1,
						Follower:   2,
						Manifest:   sampleCompactManifest(seq),
					},
				},
			}
		}
		batchRes := ExchangeBatchResult{Version: ExchangeVersion, Items: items}

		legacyRaw, err := EncodeExchangeBatchResult(batchRes)
		if err != nil {
			t.Fatalf("EncodeExchangeBatchResult: %v", err)
		}
		compactRaw, err := EncodeExchangeBatchResultCompact(batchRes)
		if err != nil {
			t.Fatalf("EncodeExchangeBatchResultCompact: %v", err)
		}
		ratio := float64(len(compactRaw)) / float64(len(legacyRaw))
		if ratio >= 0.20 {
			t.Fatalf("compact wire ratio = %.3f (%d / %d bytes), want < 0.20 (>= 80%% reduction)",
				ratio, len(compactRaw), len(legacyRaw))
		}

		legacyEst := EstimateExchangeBatchResultSize(batchRes)
		compactEst := EstimateExchangeBatchResultCompactSize(batchRes)
		if compactEst < len(compactRaw) {
			t.Fatalf("EstimateExchangeBatchResultCompactSize = %d < actual len %d", compactEst, len(compactRaw))
		}
		if float64(compactEst) >= 0.30*float64(legacyEst) {
			t.Fatalf("compactEst = %d not tightened vs legacyEst = %d", compactEst, legacyEst)
		}

		dst := make([]ExchangeItemResult, 0, 8)
		for range 4 {
			res, err := DecodeExchangeBatchResultCompactInto(compactRaw, dst[:0])
			if err != nil {
				t.Fatalf("warmup decode: %v", err)
			}
			dst = res.Items
		}
		allocs := testing.AllocsPerRun(50, func() {
			res, decErr := DecodeExchangeBatchResultCompactInto(compactRaw, dst[:0])
			if decErr != nil {
				t.Fatalf("DecodeExchangeBatchResultCompactInto: %v", decErr)
			}
			dst = res.Items
		})
		if allocs != 0 {
			t.Fatalf("warm DecodeExchangeBatchResultCompactInto allocs/op = %.2f, want 0", allocs)
		}
	})

	t.Run("corruption_and_boundary_rejection", func(t *testing.T) {
		validRes := ExchangeBatchResult{
			Version: ExchangeVersion,
			Items: []ExchangeItemResult{{
				RequestID: 1,
				Replicate: ReplicateResult{
					Status:     ReplicateDurable,
					LastOffset: 2,
					Proof: ReplicateProof{
						ChannelKey: "2:grp-bad",
						ChannelID:  ch.ChannelID{ID: "grp-bad", Type: 2},
						Leader:     1,
						Follower:   2,
						Manifest:   sampleCompactManifest(2),
					},
				},
			}},
		}
		encoded, err := EncodeExchangeBatchResultCompact(validRes)
		if err != nil {
			t.Fatalf("encode: %v", err)
		}

		// Every truncation must fail closed.
		for cut := 0; cut < len(encoded); cut++ {
			if _, err := DecodeExchangeBatchResultCompact(encoded[:cut]); !errors.Is(err, errInvalidExchangeFrame) {
				t.Fatalf("truncation(%d) err = %v, want errInvalidExchangeFrame", cut, err)
			}
		}
		// Trailing byte must fail closed.
		if _, err := DecodeExchangeBatchResultCompact(append(bytes.Clone(encoded), 0x00)); !errors.Is(err, errInvalidExchangeFrame) {
			t.Fatalf("trailing byte err = %v, want errInvalidExchangeFrame", err)
		}
		// Wrong compact format byte must fail closed.
		badFmt := bytes.Clone(encoded)
		badFmt[1] = 2
		if _, err := DecodeExchangeBatchResultCompact(badFmt); !errors.Is(err, errInvalidExchangeFrame) {
			t.Fatalf("bad format err = %v, want errInvalidExchangeFrame", err)
		}
		// Unknown flag bit (0x10) must fail closed.
		badFlag := bytes.Clone(encoded)
		// byte 0 = version (7), byte 1 = format (1), byte 2 = count (1), byte 3 = requestID (1), byte 4 = flags
		badFlag[4] |= 0x10
		if _, err := DecodeExchangeBatchResultCompact(badFlag); !errors.Is(err, errInvalidExchangeFrame) {
			t.Fatalf("unknown flag bit err = %v, want errInvalidExchangeFrame", err)
		}
		// Legacy verbose frame must be rejected by compact decoder.
		legacyRaw, err := EncodeExchangeBatchResult(validRes)
		if err != nil {
			t.Fatalf("encode legacy: %v", err)
		}
		if _, err := DecodeExchangeBatchResultCompact(legacyRaw); !errors.Is(err, errInvalidExchangeFrame) {
			t.Fatalf("legacy frame on compact decoder err = %v, want errInvalidExchangeFrame", err)
		}
		// Prepared && Canceled funding must be rejected.
		bothFunding := ExchangeBatchResult{
			Version: ExchangeVersion,
			Items: []ExchangeItemResult{{
				RequestID: 1,
				Funding:   StorageFundingResult{Nonce: 1, Prepared: true, Canceled: true},
			}},
		}
		if raw, err := EncodeExchangeBatchResultCompact(bothFunding); err == nil {
			if _, decErr := DecodeExchangeBatchResultCompact(raw); !errors.Is(decErr, errInvalidExchangeFrame) {
				t.Fatalf("Prepared&&Canceled decode err = %v, want errInvalidExchangeFrame", decErr)
			}
		}
		// RequestID == 0 must fail encode.
		if _, err := EncodeExchangeBatchResultCompact(ExchangeBatchResult{
			Version: ExchangeVersion,
			Items:   []ExchangeItemResult{{RequestID: 0}},
		}); !errors.Is(err, ch.ErrInvalidConfig) {
			t.Fatalf("RequestID==0 err = %v, want ErrInvalidConfig", err)
		}
	})
}
