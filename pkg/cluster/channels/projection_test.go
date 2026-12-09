package channels

import (
	"slices"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

func TestProjectRuntimeMetaCanonicalAndIsolated(t *testing.T) {
	input := metadb.ChannelRuntimeMeta{
		ChannelID:         "group_001",
		ChannelType:       2,
		ChannelEpoch:      3,
		LeaderEpoch:       7,
		Leader:            2,
		Replicas:          []uint64{3, 1, 2, 1},
		ISR:               []uint64{2, 1, 2},
		MinISR:            2,
		LeaseUntilMS:      1700000000000,
		WriteFenceToken:   "fence-1",
		WriteFenceVersion: 9,
		WriteFenceReason:  1,
		WriteFenceUntilMS: 1700000005000,
		Status:            1,
	}
	origReplicas := slices.Clone(input.Replicas)
	origISR := slices.Clone(input.ISR)

	got := ProjectRuntimeMeta(input)
	// Caller input slices must never be mutated.
	if !slices.Equal(input.Replicas, origReplicas) || !slices.Equal(input.ISR, origISR) {
		t.Fatalf("ProjectRuntimeMeta mutated input slices: Replicas=%v ISR=%v", input.Replicas, input.ISR)
	}
	if !slices.Equal(got.Replicas, []ch.NodeID{1, 2, 3}) || !slices.Equal(got.ISR, []ch.NodeID{1, 2}) {
		t.Fatalf("projected rosters = Replicas=%v ISR=%v, want [1 2 3] / [1 2]", got.Replicas, got.ISR)
	}
	if got.RouteGeneration != 9 {
		t.Fatalf("RouteGeneration = %d, want 9 (max of ChannelEpoch/LeaderEpoch/WriteFenceVersion/1)", got.RouteGeneration)
	}

	// Mutating and appending to got.Replicas must not corrupt got.ISR.
	got.Replicas[0] = 99
	got.Replicas = append(got.Replicas, 100)
	if !slices.Equal(got.ISR, []ch.NodeID{1, 2}) {
		t.Fatalf("mutating/appending projected Replicas corrupted ISR: %v", got.ISR)
	}

	// Already-sorted empty/zero-generation case.
	empty := ProjectRuntimeMeta(metadb.ChannelRuntimeMeta{ChannelID: "c0", ChannelType: 2})
	if empty.RouteGeneration != 1 || empty.Replicas != nil || empty.ISR != nil {
		t.Fatalf("empty projected meta = %+v, want RouteGeneration=1 and nil rosters", empty)
	}
}

func BenchmarkProjectRuntimeMeta(b *testing.B) {
	meta := metadb.NormalizeChannelRuntimeMeta(metadb.ChannelRuntimeMeta{
		ChannelID:       "group_000123",
		ChannelType:     2,
		ChannelEpoch:    2,
		LeaderEpoch:     3,
		RouteGeneration: 4,
		Leader:          1,
		Replicas:        []uint64{1, 2, 3},
		ISR:             []uint64{1, 2, 3},
		MinISR:          2,
		Status:          1,
	})
	b.ReportAllocs()
	b.ResetTimer()
	var sink ch.Meta
	for i := 0; i < b.N; i++ {
		sink = ProjectRuntimeMeta(meta)
	}
	_ = sink
}
