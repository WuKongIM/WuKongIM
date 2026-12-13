package multiraft

import (
	"errors"
	"testing"

	"go.etcd.io/raft/v3/raftpb"
)

func TestRuntimeLeaderSummaryPopulatesNodeIDAndMatchesStatusZeroAlloc(t *testing.T) {
	rt := &Runtime{
		slots: map[SlotID]*slot{
			7: {
				id: 7,
				status: Status{
					SlotID:          7,
					NodeID:          3,
					LeaderID:        3,
					Term:            11,
					Role:            RoleLeader,
					CurrentVoters:   []NodeID{1, 2, 3},
					CurrentLearners: []NodeID{4},
					ConfState:       raftpb.ConfState{Voters: []uint64{1, 2, 3}, Learners: []uint64{4}},
					Progress: map[NodeID]PeerProgress{
						1: {Match: 100, Next: 101},
						2: {Match: 100, Next: 101},
						3: {Match: 100, Next: 101},
					},
				},
			},
		},
	}

	got, err := rt.LeaderSummary(7)
	if err != nil {
		t.Fatalf("LeaderSummary(7) err = %v", err)
	}
	wantStatus, err := rt.Status(7)
	if err != nil {
		t.Fatalf("Status(7) err = %v", err)
	}
	if got.SlotID != wantStatus.SlotID || got.NodeID != wantStatus.NodeID || got.LeaderID != wantStatus.LeaderID || got.Term != wantStatus.Term || got.Role != wantStatus.Role {
		t.Fatalf("LeaderSummary(7) = %+v, want matching Status(%+v)", got, wantStatus)
	}
	if got.NodeID != 3 {
		t.Fatalf("LeaderSummary(7).NodeID = %d, want 3", got.NodeID)
	}

	allocs := testing.AllocsPerRun(200, func() {
		s, err := rt.LeaderSummary(7)
		if err != nil || s.NodeID != 3 || s.LeaderID != 3 || s.Term != 11 || s.Role != RoleLeader {
			t.Fatalf("unexpected LeaderSummary result: %+v, %v", s, err)
		}
	})
	if allocs != 0 {
		t.Fatalf("LeaderSummary allocs/op = %.1f, want 0", allocs)
	}
}

func TestRuntimeLeaderSummaryErrorsMatchStatus(t *testing.T) {
	fatalErr := errors.New("slot fatal failure")
	rt := &Runtime{
		slots: map[SlotID]*slot{
			1: {id: 1, closed: true},
			2: {id: 2, fatalErr: fatalErr},
		},
	}
	if _, err := rt.LeaderSummary(99); !errors.Is(err, ErrSlotNotFound) {
		t.Fatalf("missing slot err = %v, want ErrSlotNotFound", err)
	}
	if _, err := rt.LeaderSummary(1); !errors.Is(err, ErrSlotNotFound) {
		t.Fatalf("closed slot err = %v, want ErrSlotNotFound", err)
	}
	if _, err := rt.LeaderSummary(2); !errors.Is(err, fatalErr) {
		t.Fatalf("fatal slot err = %v, want %v", err, fatalErr)
	}
	rt.closed = true
	if _, err := rt.LeaderSummary(2); !errors.Is(err, ErrRuntimeClosed) {
		t.Fatalf("closed runtime err = %v, want ErrRuntimeClosed", err)
	}
}

func BenchmarkRuntimeLeaderSummaryVsStatus(b *testing.B) {
	rt := &Runtime{
		slots: map[SlotID]*slot{
			7: {
				id: 7,
				status: Status{
					SlotID:          7,
					NodeID:          3,
					LeaderID:        3,
					Term:            11,
					Role:            RoleLeader,
					CurrentVoters:   []NodeID{1, 2, 3},
					CurrentLearners: []NodeID{4},
					ConfState:       raftpb.ConfState{Voters: []uint64{1, 2, 3}, Learners: []uint64{4}},
					Progress: map[NodeID]PeerProgress{
						1: {Match: 100, Next: 101},
						2: {Match: 100, Next: 101},
						3: {Match: 100, Next: 101},
					},
				},
			},
		},
	}

	b.Run("Status", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := rt.Status(7); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("LeaderSummary", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := rt.LeaderSummary(7); err != nil {
				b.Fatal(err)
			}
		}
	})
}
