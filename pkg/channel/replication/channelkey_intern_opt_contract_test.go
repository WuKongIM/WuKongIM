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

// TestInternExchangeChannelKeyTwoHitAdmissionOptContract verifies that
// internExchangeChannelKey uses 2-hit admission:
//  1. Cold one-shot keys incur at most 1 heap allocation (no &k pointer box)
//     and do not evict an already-promoted warm key sharing the same slot.
//  2. Repeated keys promote on the second observation and hit at 0 allocs/op.
func TestInternExchangeChannelKeyTwoHitAdmissionOptContract(t *testing.T) {
	hotRaw := []byte("1:twohit-hot-a@twohit-hot-b")
	// Promote hotRaw via two observations.
	k1, ok1 := internExchangeChannelKey(hotRaw)
	k2, ok2 := internExchangeChannelKey(hotRaw)
	if !ok1 || !ok2 || string(k1) != string(hotRaw) || string(k2) != string(hotRaw) {
		t.Fatalf("promote hotRaw failed: (%q,%v) (%q,%v)", k1, ok1, k2, ok2)
	}

	// Collect 12 distinct one-shot cold keys that all collide with hotSlot.
	hotSlot := exchangeChannelKeyHash(hotRaw) & (exchangeChannelKeyInternSlots - 1)
	var collidingCold [][]byte
	for i := 0; i < 200000 && len(collidingCold) < 12; i++ {
		cand := []byte("1:cold-oneshot-x@" + string(rune('a'+i%26)) + string(rune('a'+(i/26)%26)) + string(rune('a'+(i/676)%26)) + string(rune('0'+(i/17576)%10)))
		if exchangeChannelKeyHash(cand)&(exchangeChannelKeyInternSlots-1) == hotSlot && string(cand) != string(hotRaw) {
			collidingCold = append(collidingCold, cand)
		}
	}
	if len(collidingCold) < 12 {
		t.Fatalf("failed to construct colliding keys: got %d", len(collidingCold))
	}

	// Each first-sight cold miss must incur <= 1 alloc (no &k box) and MUST NOT evict hotRaw.
	cursor := 0
	coldAllocs := testing.AllocsPerRun(10, func() {
		raw := collidingCold[cursor]
		cursor++
		ck, cok := internExchangeChannelKey(raw)
		if !cok || string(ck) != string(raw) {
			t.Fatalf("cold miss mismatch: (%q, %v)", ck, cok)
		}
	})
	if coldAllocs > 1 {
		t.Fatalf("first-sight cold miss allocs=%.1f, want <= 1 (no pointer boxing)", coldAllocs)
	}

	// hotRaw must still reside in the slot and hit at 0 allocs/op.
	hotAllocs := testing.AllocsPerRun(200, func() {
		hk, hok := internExchangeChannelKey(hotRaw)
		if !hok || string(hk) != string(hotRaw) {
			t.Fatalf("hot hit mismatch: (%q, %v)", hk, hok)
		}
	})
	if hotAllocs != 0 {
		t.Fatalf("hot key evicted by one-shot cold key: allocs=%.1f, want 0", hotAllocs)
	}
}
