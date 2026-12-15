package replication

import (
	"strings"
	"sync"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
)

// TestExchangeChannelKeyInternOptContract defines failure modes for bounded
// ChannelKey interning in exchangeCursor before implementation:
//  1. DecodeExchangeBatchResultInto produces exact ChannelKey and ChannelID.ID
//     across normal keys, long keys (>128B), non-suffix ChannelID.ID, and
//     concurrent decodes under -race.
//  2. Overwriting the input wire slice after decode never mutates decoded
//     ChannelKey or ChannelID.ID strings (strict immutability).
//  3. Steady-state DecodeExchangeBatchResultInto with repeated hot ChannelKeys
//     allocates 0 objects per decode.
func TestExchangeChannelKeyInternOptContract(t *testing.T) {
	longID := strings.Repeat("c", 160)
	longKey := ch.ChannelKey("2:" + longID)
	batchRes := ExchangeBatchResult{
		Version: ExchangeVersion,
		Items: []ExchangeItemResult{
			{
				RequestID: 1,
				Replicate: ReplicateResult{
					Status:     ReplicateDurable,
					LastOffset: 10,
					Proof: ReplicateProof{
						ChannelKey: "1:alice@bob",
						ChannelID:  ch.ChannelID{ID: "alice@bob", Type: 1},
						Leader:     1,
						Follower:   2,
					},
				},
			},
			{
				RequestID: 2,
				Replicate: ReplicateResult{
					Status:     ReplicateDurable,
					LastOffset: 11,
					Proof: ReplicateProof{
						ChannelKey: longKey,
						ChannelID:  ch.ChannelID{ID: longID, Type: 2},
						Leader:     1,
						Follower:   2,
					},
				},
			},
			{
				RequestID: 3,
				Replicate: ReplicateResult{
					Status:     ReplicateDurable,
					LastOffset: 12,
					Proof: ReplicateProof{
						ChannelKey: "2:custom-key",
						ChannelID:  ch.ChannelID{ID: "different-id", Type: 2},
						Leader:     1,
						Follower:   2,
					},
				},
			},
		},
	}

	wire, err := EncodeExchangeBatchResult(batchRes)
	if err != nil {
		t.Fatalf("EncodeExchangeBatchResult: %v", err)
	}
	wireCopy := append([]byte(nil), wire...)
	out, err := DecodeExchangeBatchResultInto(wireCopy, nil)
	if err != nil {
		t.Fatalf("DecodeExchangeBatchResultInto: %v", err)
	}
	for i := range wireCopy {
		wireCopy[i] = 'Z'
	}
	if len(out.Items) != 3 {
		t.Fatalf("decoded items = %d, want 3", len(out.Items))
	}
	if out.Items[0].Replicate.Proof.ChannelKey != "1:alice@bob" || out.Items[0].Replicate.Proof.ChannelID.ID != "alice@bob" {
		t.Fatalf("item[0] mismatch: %+v", out.Items[0].Replicate.Proof)
	}
	if out.Items[1].Replicate.Proof.ChannelKey != longKey || out.Items[1].Replicate.Proof.ChannelID.ID != longID {
		t.Fatalf("item[1] long key mismatch: %+v", out.Items[1].Replicate.Proof)
	}
	if out.Items[2].Replicate.Proof.ChannelKey != "2:custom-key" || out.Items[2].Replicate.Proof.ChannelID.ID != "different-id" {
		t.Fatalf("item[2] non-suffix mismatch: %+v", out.Items[2].Replicate.Proof)
	}

	// Steady-state hot ChannelKey DecodeExchangeBatchResultInto must allocate 0 objects.
	hotWire, err := EncodeExchangeBatchResult(ExchangeBatchResult{
		Version: ExchangeVersion,
		Items: []ExchangeItemResult{{
			RequestID: 7,
			Replicate: ReplicateResult{
				Status:     ReplicateDurable,
				LastOffset: 77,
				Proof: ReplicateProof{
					ChannelKey: "1:u100@u200",
					ChannelID:  ch.ChannelID{ID: "u100@u200", Type: 1},
					Leader:     1,
					Follower:   2,
				},
			},
		}},
	})
	if err != nil {
		t.Fatalf("EncodeExchangeBatchResult(hot): %v", err)
	}
	dstBuf := make([]ExchangeItemResult, 0, 4)
	// Warm intern cache and dst backing once.
	hotOut, err := DecodeExchangeBatchResultInto(hotWire, dstBuf[:0])
	if err != nil {
		t.Fatalf("warm decode: %v", err)
	}
	dstBuf = hotOut.Items
	if !raceEnabled {
		allocs := testing.AllocsPerRun(100, func() {
			res, e := DecodeExchangeBatchResultInto(hotWire, dstBuf[:0])
			if e != nil {
				t.Fatalf("hot decode: %v", e)
			}
			dstBuf = res.Items
			p := res.Items[0].Replicate.Proof
			if p.ChannelKey != "1:u100@u200" || p.ChannelID.ID != "u100@u200" {
				t.Fatalf("hot decode mismatch: %+v", p)
			}
		})
		if allocs != 0 {
			t.Fatalf("steady-state DecodeExchangeBatchResultInto allocs = %.1f, want 0", allocs)
		}
	}

	// Concurrent stress under -race.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			key := ch.ChannelKey("1:userA@user" + string(rune('0'+id)))
			cid := string(key[2:])
			w, e := EncodeExchangeBatchResult(ExchangeBatchResult{
				Version: ExchangeVersion,
				Items: []ExchangeItemResult{{
					RequestID: 1,
					Replicate: ReplicateResult{
						Status:     ReplicateDurable,
						LastOffset: 1,
						Proof: ReplicateProof{
							ChannelKey: key,
							ChannelID:  ch.ChannelID{ID: cid, Type: 1},
							Leader:     1,
							Follower:   2,
						},
					},
				}},
			})
			if e != nil {
				t.Errorf("encode: %v", e)
				return
			}
			var items []ExchangeItemResult
			for i := 0; i < 64; i++ {
				res, e := DecodeExchangeBatchResultInto(w, items[:0])
				if e != nil {
					t.Errorf("decode: %v", e)
					return
				}
				items = res.Items
				p := res.Items[0].Replicate.Proof
				if p.ChannelKey != key || p.ChannelID.ID != cid {
					t.Errorf("mismatch got=%+v want=%q/%q", p, key, cid)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}
