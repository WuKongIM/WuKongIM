package quorumlog

import (
	"bytes"
	"crypto/sha256"
	"runtime"
	"sync"
	"testing"
)

// TestProposalDigestFreelistOptContract defines all failure modes for Target 7:
//  1. digestProposalEntry produces bit-exact SHA-256 digests across stack
//     (<= 2048 B), pooled (2049..65536 B), and oversized (> 65536 B) payloads.
//  2. proposalDigestBufFreelist survives runtime.GC() so pooled payloads incur
//     0 allocs/op across repeated GC cycles.
//  3. Buffer growth rounds up to power-of-2 (4096..65536) so varying large
//     payloads (4100 -> 5000 -> 7500 B) avoid step-reallocations.
//  4. Buffers > proposalDigestPoolMax (64 KiB) never enter the freelist, and
//     concurrent hashing passes cleanly under -race.
func TestProposalDigestFreelistOptContract(t *testing.T) {
	entry := EntryIdentity{
		Version:       PublicationProposalManifestVersion,
		ChannelEpoch:  3,
		LeaderTerm:    5,
		FenceVersion:  2,
		Index:         10,
		PreviousTerm:  5,
		PreviousIndex: 9,
		CommandID:     CommandID{1, 2, 3, 4},
	}

	// 1. Bit-exact parity across stack, pooled, and oversized sizes.
	for _, payloadSize := range []int{128, 2500, 4200, 9000, 70000} {
		rec := Record{
			ID:                1001,
			Index:             10,
			Epoch:             3,
			ServerTimestampMS: 1700000000000,
			FromUID:           "sender-1",
			ClientMsgNo:       "client-msg-digest-parity",
			Payload:           bytes.Repeat([]byte{byte(payloadSize % 251)}, payloadSize),
		}
		got := digestProposalEntry(entry, rec)
		wantRaw := appendProposalEntryDigestBytes(nil, proposalEntryDomainTag(entry.Version), entry, rec)
		want := EntryDigest(sha256.Sum256(wantRaw))
		if got != want {
			t.Fatalf("digest mismatch for payloadSize=%d", payloadSize)
		}
	}

	// 2 & 3. Warm a 5000B payload (should allocate 8192B pow2 bucket) and verify
	// GC survival + 0 allocs/op for payloads up to 7500B.
	rec5000 := Record{
		ID:                1002,
		Index:             10,
		Epoch:             3,
		ServerTimestampMS: 1700000000001,
		FromUID:           "sender-1",
		ClientMsgNo:       "client-msg-5000",
		Payload:           bytes.Repeat([]byte("a"), 5000),
	}
	rec7500 := rec5000
	rec7500.Payload = bytes.Repeat([]byte("b"), 7500)

	_ = digestProposalEntry(entry, rec5000)
	runtime.GC()
	runtime.GC()

	if !raceEnabled {
		allocs := testing.AllocsPerRun(40, func() {
			_ = digestProposalEntry(entry, rec7500)
		})
		if allocs != 0 {
			t.Fatalf("steady pooled digestProposalEntry(7500B) after 5000B warmup+GC allocs/op = %.2f, want 0", allocs)
		}
	}

	// 4. Oversized payload (> 64 KiB) must not grow freelist beyond cap or retain > 64 KiB buffer.
	recOver := rec5000
	recOver.Payload = bytes.Repeat([]byte("z"), proposalDigestPoolMax+4096)
	_ = digestProposalEntry(entry, recOver)

	proposalDigestBufFreelist.mu.Lock()
	for i := 0; i < proposalDigestBufFreelist.count; i++ {
		if cap(*proposalDigestBufFreelist.items[i]) > proposalDigestPoolMax {
			proposalDigestBufFreelist.mu.Unlock()
			t.Fatalf("oversized buffer retained in proposalDigestBufFreelist: cap=%d", cap(*proposalDigestBufFreelist.items[i]))
		}
	}
	proposalDigestBufFreelist.mu.Unlock()

	// Concurrent hashing under -race.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			r := rec5000
			r.Payload = bytes.Repeat([]byte{byte(id + 1)}, 3000+id*1000)
			for i := 0; i < 40; i++ {
				_ = digestProposalEntry(entry, r)
			}
		}(g)
	}
	wg.Wait()
}
