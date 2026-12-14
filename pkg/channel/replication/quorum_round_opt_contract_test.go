package replication

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
)

type contractRoundDispatcher struct {
	mu            sync.Mutex
	localDone     func(durabilityCompletion)
	replicaDones  map[ch.NodeID]func(durabilityCompletion)
	deferredDones map[ch.NodeID]func(durabilityCompletion)
	hedgedDones   map[ch.NodeID]func(durabilityCompletion)
	hedgeDelay    time.Duration
	panicOnVoter  ch.NodeID
	submitOrder   []ch.NodeID
}

func newContractRoundDispatcher(hedgeDelay time.Duration) *contractRoundDispatcher {
	return &contractRoundDispatcher{
		replicaDones:  make(map[ch.NodeID]func(durabilityCompletion)),
		deferredDones: make(map[ch.NodeID]func(durabilityCompletion)),
		hedgedDones:   make(map[ch.NodeID]func(durabilityCompletion)),
		hedgeDelay:    hedgeDelay,
	}
}

func (d *contractRoundDispatcher) submitLocal(_ context.Context, _ durableProposal, done func(durabilityCompletion)) error {
	d.mu.Lock()
	d.submitOrder = append(d.submitOrder, 1)
	panicHere := d.panicOnVoter == 1
	d.localDone = done
	d.mu.Unlock()
	if panicHere {
		panic("injected local panic")
	}
	return nil
}

func (d *contractRoundDispatcher) submitReplica(_ context.Context, target ch.NodeID, _ durableProposal, done func(durabilityCompletion)) error {
	d.mu.Lock()
	d.submitOrder = append(d.submitOrder, target)
	panicHere := d.panicOnVoter == target
	d.replicaDones[target] = done
	d.mu.Unlock()
	if panicHere {
		panic("injected replica panic")
	}
	return nil
}

func (d *contractRoundDispatcher) submitReplicaDeferred(_ context.Context, target ch.NodeID, _ durableProposal, done func(durabilityCompletion)) error {
	d.mu.Lock()
	d.deferredDones[target] = done
	d.mu.Unlock()
	return nil
}

func (d *contractRoundDispatcher) submitReplicaHedged(_ context.Context, target ch.NodeID, _ durableProposal, done func(durabilityCompletion)) error {
	d.mu.Lock()
	d.hedgedDones[target] = done
	d.mu.Unlock()
	return nil
}

func (d *contractRoundDispatcher) replicaHedgeDelay() time.Duration { return d.hedgeDelay }

func TestDurableRoundVoterSizesAndValidationAndDeferredProof(t *testing.T) {
	t.Parallel()

	prop := durableProposal{
		channelKey: "ch-round-1",
		channelID:  ch.ChannelID{ID: "ch-round-1", Type: 2},
		manifest:   ch.ProposalManifest{Version: ch.ProposalManifestVersion, ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1, BaseOffset: 0, LastOffset: 1},
	}

	// Reject duplicate voter, zero voter, missing local, quorum > voters.
	d := newContractRoundDispatcher(0)
	noop := func(durableRoundResult, error) {}
	if err := startDurableRound(context.Background(), 1, []ch.NodeID{1, 2, 2}, 2, prop, d, nil, noop); !errors.Is(err, ch.ErrInvalidConfig) {
		t.Fatalf("expected invalid config on duplicate voter, got %v", err)
	}
	if err := startDurableRound(context.Background(), 1, []ch.NodeID{1, 0, 2}, 2, prop, d, nil, noop); !errors.Is(err, ch.ErrInvalidConfig) {
		t.Fatalf("expected invalid config on zero voter, got %v", err)
	}
	if err := startDurableRound(context.Background(), 1, []ch.NodeID{2, 3}, 2, prop, d, nil, noop); !errors.Is(err, ch.ErrInvalidConfig) {
		t.Fatalf("expected invalid config on missing local, got %v", err)
	}
	if err := startDurableRound(context.Background(), 1, []ch.NodeID{1, 2}, 3, prop, d, nil, noop); !errors.Is(err, ch.ErrInvalidConfig) {
		t.Fatalf("expected invalid config on quorum > voters, got %v", err)
	}

	// Test both small (3 voters, inline mask) and large (10 voters, overflow map) voter sets.
	for _, voterCount := range []int{1, 3, 5, 10} {
		voters := make([]ch.NodeID, voterCount)
		for i := range voters {
			voters[i] = ch.NodeID(i + 1)
		}
		quorum := voterCount/2 + 1
		disp := newContractRoundDispatcher(time.Hour)
		var (
			mu       sync.Mutex
			doneCh   = make(chan durableRoundResult, 1)
			doneErr  error
			proofSet = make(map[ch.NodeID]int)
		)
		proofs := durableProofSink(func(voter ch.NodeID, _ uint64, _ uint64) {
			mu.Lock()
			proofSet[voter]++
			mu.Unlock()
		})
		err := startDurableRound(context.Background(), 1, voters, quorum, prop, disp, proofs, func(res durableRoundResult, err error) {
			doneErr = err
			doneCh <- res
		})
		if err != nil {
			t.Fatalf("voterCount=%d startDurableRound: %v", voterCount, err)
		}
		// Complete local + initial direct replicas; duplicate completion must be ignored.
		disp.mu.Lock()
		localDone := disp.localDone
		directs := make([]func(durabilityCompletion), 0, len(disp.replicaDones))
		for _, fn := range disp.replicaDones {
			directs = append(directs, fn)
		}
		disp.mu.Unlock()
		localDone(durabilityCompletion{outcome: ch.AppendOutcomeDurable})
		localDone(durabilityCompletion{outcome: ch.AppendOutcomeDurable}) // duplicate ignored
		for _, fn := range directs {
			fn(durabilityCompletion{outcome: ch.AppendOutcomeDurable})
		}
		res := <-doneCh
		if doneErr != nil || res.outcome != ch.AppendOutcomeDurable || res.durableVotes != quorum {
			t.Fatalf("voterCount=%d unexpected result: res=%+v err=%v", voterCount, res, doneErr)
		}
		// Trailing deferred followers should receive submitReplicaDeferred and forward proofs.
		disp.mu.Lock()
		deferred := make([]func(durabilityCompletion), 0, len(disp.deferredDones))
		for _, fn := range disp.deferredDones {
			deferred = append(deferred, fn)
		}
		disp.mu.Unlock()
		if len(deferred) != voterCount-quorum {
			t.Fatalf("voterCount=%d expected %d deferred followers, got %d", voterCount, voterCount-quorum, len(deferred))
		}
		for _, fn := range deferred {
			fn(durabilityCompletion{outcome: ch.AppendOutcomeDurable})
		}
		mu.Lock()
		gotProofs := len(proofSet)
		mu.Unlock()
		if gotProofs != voterCount {
			t.Fatalf("voterCount=%d expected proofs for all %d voters, got %d", voterCount, voterCount, gotProofs)
		}
	}
}

func TestQuorumLogRememberEvictsOldestCommandInOrder(t *testing.T) {
	t.Parallel()

	l := &quorumLog{cfg: quorumLogConfig{MaxRetainedCommands: 4}}
	state := &quorumChannel{}
	for i := 1; i <= 10; i++ {
		var cmd ch.CommandID
		cmd[0] = byte(i)
		l.remember(state, ch.ProposalManifest{CommandID: cmd, LastOffset: uint64(i)})
		if state.retainedCount() > 4 {
			t.Fatalf("retained map exceeded bound: %d", state.retainedCount())
		}
	}
	// Only commands 7..10 must remain.
	for i := 1; i <= 10; i++ {
		var cmd ch.CommandID
		cmd[0] = byte(i)
		_, exists := state.lookupRetained(cmd)
		want := i >= 7
		if exists != want {
			t.Fatalf("command %d exists=%v want=%v", i, exists, want)
		}
	}
}
