package replication

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
)

type hedgedContractDispatcher struct {
	delay     time.Duration
	blockPeer atomic.Bool
	mu        sync.Mutex
	calls     []ch.NodeID
	pending   []func(durabilityCompletion)
}

func (d *hedgedContractDispatcher) replicaHedgeDelay() time.Duration { return d.delay }

func (d *hedgedContractDispatcher) submitLocal(_ context.Context, _ durableProposal, done func(durabilityCompletion)) error {
	d.mu.Lock()
	d.calls = append(d.calls, 1)
	d.mu.Unlock()
	done(durabilityCompletion{outcome: ch.AppendOutcomeDurable})
	return nil
}

func (d *hedgedContractDispatcher) submitReplica(_ context.Context, node ch.NodeID, _ durableProposal, done func(durabilityCompletion)) error {
	d.mu.Lock()
	d.calls = append(d.calls, node)
	if d.blockPeer.Load() {
		d.pending = append(d.pending, done)
		d.mu.Unlock()
		return nil
	}
	d.mu.Unlock()
	done(durabilityCompletion{outcome: ch.AppendOutcomeDurable})
	return nil
}

func (d *hedgedContractDispatcher) submitReplicaHedged(ctx context.Context, node ch.NodeID, proposal durableProposal, done func(durabilityCompletion)) error {
	return d.submitReplica(ctx, node, proposal, done)
}

func TestDurableRoundHedgeTimerAndProofSinkFailureModes(t *testing.T) {
	t.Run("hedge_fires_after_delay_and_no_aba_after_early_stop", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			disp := &hedgedContractDispatcher{delay: 30 * time.Millisecond}
			auth := AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1}
			var progress durableProgress
			progress.reset(auth)

			proposal := durableProposal{
				first:             1,
				last:              1,
				channelKey:        "1:hedge",
				payloadsImmutable: true,
				manifest:          ch.ProposalManifest{BaseOffset: 1, LastOffset: 1},
			}

			// First run 6 fast rounds where local+peer1 succeed immediately, stopping the hedge timer.
			for i := 0; i < 6; i++ {
				done := make(chan durableRoundResult, 1)
				err := startDurableRound(context.Background(), 1, []ch.NodeID{1, 2, 3}, 2, proposal, disp, progress.sink(auth), func(res durableRoundResult, err error) {
					if err != nil {
						t.Errorf("fast round %d err = %v", i, err)
					}
					done <- res
				})
				if err != nil {
					t.Fatalf("fast startDurableRound(%d): %v", i, err)
				}
				res := <-done
				if res.outcome != ch.AppendOutcomeDurable {
					t.Fatalf("fast round %d outcome = %v, want Durable", i, res.outcome)
				}
			}

			// Now block peer writes and verify hedge fires at 30ms (not prematurely).
			disp.blockPeer.Store(true)
			disp.mu.Lock()
			disp.calls = nil
			disp.mu.Unlock()

			done := make(chan durableRoundResult, 1)
			err := startDurableRound(context.Background(), 1, []ch.NodeID{1, 2, 3}, 2, proposal, disp, progress.sink(auth), func(res durableRoundResult, err error) {
				done <- res
			})
			if err != nil {
				t.Fatalf("hedged startDurableRound: %v", err)
			}
			time.Sleep(25 * time.Millisecond)
			synctest.Wait()
			disp.mu.Lock()
			callsBefore := len(disp.calls)
			disp.mu.Unlock()
			if callsBefore != 2 {
				t.Fatalf("calls before hedge delay = %d, want 2 (local + 1 follower)", callsBefore)
			}

			time.Sleep(10 * time.Millisecond)
			synctest.Wait()
			disp.mu.Lock()
			callsAfter := len(disp.calls)
			pending := make([]func(durabilityCompletion), len(disp.pending))
			copy(pending, disp.pending)
			disp.pending = nil
			disp.mu.Unlock()
			if callsAfter != 3 {
				t.Fatalf("calls after hedge delay = %d, want 3 (local + both followers)", callsAfter)
			}
			for _, cb := range pending {
				cb(durabilityCompletion{outcome: ch.AppendOutcomeDurable})
			}
			res := <-done
			if res.outcome != ch.AppendOutcomeDurable {
				t.Fatalf("hedged outcome = %v, want Durable", res.outcome)
			}

			// Stale authority proof must be ignored after reset.
			newAuth := AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 1}
			progress.reset(newAuth)
			progress.record(auth, 2, 99, 99)
			gotAuth, snap := progress.snapshot()
			if gotAuth != newAuth || snap[2] != 0 {
				t.Fatalf("stale proof leaked: auth=%+v snap=%+v", gotAuth, snap)
			}
		})
	})

	t.Run("sameAuthority_parity", func(t *testing.T) {
		a := Authority{Key: "1:a", ID: AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 3}, Leader: 1, WriteQuorum: 2, Voters: []ch.NodeID{1, 2, 3}, Learners: []ch.NodeID{4}}
		b := cloneAuthority(a)
		if !sameAuthority(a, b) {
			t.Fatal("expected identical cloned authorities to match")
		}
		b.Voters[2] = 5
		if sameAuthority(a, b) {
			t.Fatal("expected differing voters not to match")
		}
		b = cloneAuthority(a)
		b.Learners = nil
		if sameAuthority(a, b) {
			t.Fatal("expected differing learners not to match")
		}
	})
}

func BenchmarkStartDurableRoundHedged(b *testing.B) {
	disp := &hedgedContractDispatcher{delay: 50 * time.Millisecond}
	auth := AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1}
	var progress durableProgress
	progress.reset(auth)
	proposal := durableProposal{
		first:             1,
		last:              1,
		channelKey:        "1:bench",
		payloadsImmutable: true,
		manifest:          ch.ProposalManifest{BaseOffset: 1, LastOffset: 1},
	}
	voters := []ch.NodeID{1, 2, 3}
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		err := startDurableRound(ctx, 1, voters, 2, proposal, disp, progress.sink(auth), func(durableRoundResult, error) {})
		if err != nil {
			b.Fatal(err)
		}
	}
}
