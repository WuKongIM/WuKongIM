//go:build !race

package quorumlog

import "testing"

func TestVerifyProposalManifestPooledZeroAllocs(t *testing.T) {
	manifest := ProposalManifest{
		Version: ProposalManifestVersion, ChannelEpoch: 3, LeaderTerm: 5, FenceVersion: 7,
		CommandID: CommandID{1}, BaseOffset: 0, LastOffset: 1,
	}
	records := []Record{
		{ID: 21, Index: 1, Epoch: 3, Setting: 1, FromUID: "u1", ClientMsgNo: "c1", ServerTimestampMS: 1001, Payload: make([]byte, 4096)},
	}
	sealed, _, ok := SealProposalManifest(manifest, records)
	if !ok {
		t.Fatal("SealProposalManifest(len=4096) failed")
	}
	// Warm the digest buffer pool before measuring steady-state allocations.
	if !VerifyProposalManifest(sealed, len(records), func(i int) Record { return records[i] }) {
		t.Fatal("VerifyProposalManifest(len=4096) warmup failed")
	}
	allocs := testing.AllocsPerRun(100, func() {
		if !VerifyProposalManifest(sealed, len(records), func(i int) Record { return records[i] }) {
			t.Fatal("VerifyProposalManifest(len=4096) failed")
		}
	})
	if allocs != 0 {
		t.Fatalf("VerifyProposalManifest(len=4096) allocs = %.1f, want 0", allocs)
	}
}
