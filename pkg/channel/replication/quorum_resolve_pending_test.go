package replication

import (
	"context"
	"errors"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
)

type recordingCommitReceiver struct {
	results chan struct {
		receipt Receipt
		err     error
	}
}

func newRecordingCommitReceiver(cap int) *recordingCommitReceiver {
	return &recordingCommitReceiver{
		results: make(chan struct {
			receipt Receipt
			err     error
		}, cap),
	}
}

func (r *recordingCommitReceiver) CompleteCommit(receipt Receipt, err error) {
	r.results <- struct {
		receipt Receipt
		err     error
	}{receipt: receipt, err: err}
}

func TestQuorumLogResolvePendingRecoversAmbiguousProposalAndUnblocksNextCommit(t *testing.T) {
	harness := newReplicaHarness(t, 1, 2, 3)
	log, err := newQuorumLog(quorumLogConfig{
		Local: 1, Store: harness.stores[1], Recovery: harness, Durability: harness,
		RecoveryTimeout: time.Minute, RecoveryPageBytes: 64 << 10,
		MaxChannels: 8, MaxVoters: 3, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
	})
	if err != nil {
		t.Fatalf("newQuorumLog() error = %v", err)
	}
	authority := Authority{
		Key: "1:resolve-pending", ChannelID: ch.ChannelID{ID: "resolve-pending", Type: 1},
		ID:     AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1},
		Leader: 1, Voters: []ch.NodeID{1, 2, 3}, WriteQuorum: 2,
	}
	if _, err := log.Install(context.Background(), authority); err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	first := Proposal{
		Key: authority.Key, Expected: authority.ID, CommandID: ch.CommandID{31: 1},
		Records: []ch.Record{{
			ID: 101, Epoch: 1, FromUID: "sender", ClientMsgNo: "client-101",
			Payload: []byte("first"), SizeBytes: 5, ServerTimestampMS: 101,
		}},
	}
	// Simulate local write timing out with unknown outcome while followers persisted P1.
	harness.loseResponses = 1
	if _, err := log.Commit(context.Background(), first); err == nil {
		t.Fatal("Commit(first) error = nil after local response lost")
	}

	second := first
	second.CommandID = ch.CommandID{31: 2}
	second.Records = []ch.Record{{
		ID: 102, Epoch: 1, FromUID: "sender", ClientMsgNo: "client-102",
		Payload: []byte("second"), SizeBytes: 6, ServerTimestampMS: 102,
	}}
	// Direct Commit/SubmitCommit contract must remain unchanged while pending is unresolved.
	if _, err := log.Commit(context.Background(), second); !errors.Is(err, ch.ErrBackpressured) {
		t.Fatalf("Commit(second before resolve) error = %v, want %v", err, ch.ErrBackpressured)
	}

	// Resolve the retained pending proposal asynchronously through SubmitResolvePendingReceiver.
	recv := newRecordingCommitReceiver(2)
	started, err := log.SubmitResolvePendingReceiver(context.Background(), authority.Key, authority.ID, recv)
	if err != nil || !started {
		t.Fatalf("SubmitResolvePendingReceiver() = (%v, %v), want (true, nil)", started, err)
	}
	resolved := <-recv.results
	if resolved.err != nil {
		t.Fatalf("resolved err = %v, want nil", resolved.err)
	}
	if resolved.receipt.CommandID != first.CommandID || resolved.receipt.First != 1 || resolved.receipt.Last != 1 || resolved.receipt.HW != 1 {
		t.Fatalf("resolved receipt = %+v, want first proposal at offset 1", resolved.receipt)
	}

	// Second proposal now commits cleanly at offset 2 without backpressure.
	receipt, err := log.Commit(context.Background(), second)
	if err != nil {
		t.Fatalf("Commit(second after resolve) error = %v", err)
	}
	if receipt.First != 2 || receipt.Last != 2 || receipt.HW != 2 {
		t.Fatalf("Commit(second) receipt = %+v, want offset 2", receipt)
	}
}

func TestQuorumLogResolvePendingNoopWhenNoPending(t *testing.T) {
	harness := newReplicaHarness(t, 1, 2, 3)
	log, err := newQuorumLog(quorumLogConfig{
		Local: 1, Store: harness.stores[1], Recovery: harness, Durability: harness,
		RecoveryTimeout: time.Minute, RecoveryPageBytes: 64 << 10,
		MaxChannels: 8, MaxVoters: 3, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
	})
	if err != nil {
		t.Fatalf("newQuorumLog() error = %v", err)
	}
	authority := Authority{
		Key: "1:resolve-noop", ChannelID: ch.ChannelID{ID: "resolve-noop", Type: 1},
		ID:     AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1},
		Leader: 1, Voters: []ch.NodeID{1, 2, 3}, WriteQuorum: 2,
	}
	if _, err := log.Install(context.Background(), authority); err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	writesBefore := harness.syncCalls
	receipt, resolved, err := log.ResolvePending(context.Background(), authority.Key, authority.ID)
	if err != nil || resolved || receipt != (Receipt{}) {
		t.Fatalf("ResolvePending(no pending) = (%+v, %v, %v), want (zero, false, nil)", receipt, resolved, err)
	}
	recv := newRecordingCommitReceiver(1)
	started, err := log.SubmitResolvePendingReceiver(context.Background(), authority.Key, authority.ID, recv)
	if err != nil || started {
		t.Fatalf("SubmitResolvePendingReceiver(no pending) = (%v, %v), want (false, nil)", started, err)
	}
	if len(recv.results) != 0 {
		t.Fatal("noop SubmitResolvePendingReceiver invoked callback")
	}
	if harness.syncCalls != writesBefore {
		t.Fatalf("noop resolve issued %d writes", harness.syncCalls-writesBefore)
	}
}

type scriptedDurabilityWriter struct {
	mu      chan struct{}
	onWrite func(voter ch.NodeID, proposal durableProposal) durabilityCompletion
}

func (w *scriptedDurabilityWriter) submitLocal(_ context.Context, proposal durableProposal, complete func(durabilityCompletion)) error {
	complete(w.onWrite(proposal.leader, proposal))
	return nil
}

func (w *scriptedDurabilityWriter) submitReplica(_ context.Context, voter ch.NodeID, proposal durableProposal, complete func(durabilityCompletion)) error {
	complete(w.onWrite(voter, proposal))
	return nil
}

func TestQuorumLogRetryDefinitelyNotWrittenDoesNotClearAmbiguousPending(t *testing.T) {
	round := 0
	writer := &scriptedDurabilityWriter{}
	writer.onWrite = func(voter ch.NodeID, _ durableProposal) durabilityCompletion {
		switch round {
		case 1:
			// Round 1: follower persisted P1, local timed out with unknown outcome.
			if voter == 1 {
				return durabilityCompletion{outcome: ch.AppendOutcomeUnknown, err: context.DeadlineExceeded}
			}
			return durabilityCompletion{outcome: ch.AppendOutcomeDurable}
		case 2:
			// Round 2 (retry / ResolvePending): every voter rejects before writing (transient backpressure).
			// This proves Attempt #2 did not write, NOT that Attempt #1 did not write!
			return durabilityCompletion{outcome: ch.AppendOutcomeDefinitelyNotWritten, err: ch.ErrBackpressured}
		default:
			return durabilityCompletion{outcome: ch.AppendOutcomeDurable}
		}
	}
	l, ps := continuationLog(t, writer)
	p1 := ps[0]
	p2 := p1
	p2.CommandID = ch.CommandID{31: 99}

	round = 1
	if _, err := l.Commit(context.Background(), p1); err == nil {
		t.Fatal("round 1 unexpectedly succeeded")
	}

	round = 2
	if _, _, err := l.ResolvePending(context.Background(), p1.Key, p1.Expected); err == nil {
		t.Fatal("round 2 unexpectedly succeeded")
	}
	// Ambiguous pending from round 1 MUST still be retained so p2 cannot overwrite offset 1!
	if _, err := l.Commit(context.Background(), p2); !errors.Is(err, ch.ErrBackpressured) {
		t.Fatalf("Commit(p2 after unwritten retry) error = %v, want %v", err, ch.ErrBackpressured)
	}

	round = 3
	receipt, resolved, err := l.ResolvePending(context.Background(), p1.Key, p1.Expected)
	if err != nil || !resolved || receipt.First != 1 || receipt.Last != 1 || receipt.CommandID != p1.CommandID {
		t.Fatalf("round 3 ResolvePending() = (%+v, %v, %v), want p1 at offset 1", receipt, resolved, err)
	}
	p2Receipt, err := l.Commit(context.Background(), p2)
	if err != nil || p2Receipt.First != 2 || p2Receipt.Last != 2 {
		t.Fatalf("Commit(p2 after round 3) = (%+v, %v), want offset 2", p2Receipt, err)
	}
}

func TestQuorumLogFreshDefinitelyNotWrittenStillClearsPending(t *testing.T) {
	attempt := 0
	writer := &scriptedDurabilityWriter{
		onWrite: func(_ ch.NodeID, _ durableProposal) durabilityCompletion {
			if attempt == 1 {
				return durabilityCompletion{outcome: ch.AppendOutcomeDefinitelyNotWritten, err: ch.ErrBackpressured}
			}
			return durabilityCompletion{outcome: ch.AppendOutcomeDurable}
		},
	}
	l, ps := continuationLog(t, writer)
	p1 := ps[0]
	p2 := p1
	p2.CommandID = ch.CommandID{31: 77}

	attempt = 1
	if _, err := l.Commit(context.Background(), p1); err == nil {
		t.Fatal("attempt 1 unexpectedly succeeded")
	}
	// Fresh unwritten proposal must not remain pending.
	attempt = 2
	_, resolved, err := l.ResolvePending(context.Background(), p1.Key, p1.Expected)
	if err != nil || resolved {
		t.Fatalf("ResolvePending after fresh unwritten = (%v, %v), want (false, nil)", resolved, err)
	}
	receipt, err := l.Commit(context.Background(), p2)
	if err != nil || receipt.First != 1 || receipt.Last != 1 {
		t.Fatalf("Commit(p2) = (%+v, %v), want offset 1", receipt, err)
	}
}

func TestQuorumLogResolvePendingValidationAndStaleMeta(t *testing.T) {
	writer := &continuationWriter{}
	l, ps := continuationLog(t, writer)
	p := ps[0]

	recv := newRecordingCommitReceiver(2)
	if started, err := l.SubmitResolvePendingReceiver(context.Background(), "", p.Expected, recv); started || !errors.Is(err, ch.ErrInvalidConfig) {
		t.Fatalf("empty key = (%v, %v), want ErrInvalidConfig", started, err)
	}
	if started, err := l.SubmitResolvePendingReceiver(context.Background(), p.Key, p.Expected, nil); started || !errors.Is(err, ch.ErrInvalidConfig) {
		t.Fatalf("nil receiver = (%v, %v), want ErrInvalidConfig", started, err)
	}
	stale := p.Expected
	stale.FenceVersion++
	if started, err := l.SubmitResolvePendingReceiver(context.Background(), p.Key, stale, recv); started || !errors.Is(err, ch.ErrStaleMeta) {
		t.Fatalf("stale authority = (%v, %v), want ErrStaleMeta", started, err)
	}

	// While an inflight round owns the sequencer, SubmitResolvePendingReceiver must backpressure.
	if err := l.SubmitCommit(context.Background(), p, func(Receipt, error) {}); err != nil {
		t.Fatalf("SubmitCommit() error = %v", err)
	}
	if started, err := l.SubmitResolvePendingReceiver(context.Background(), p.Key, p.Expected, recv); started || !errors.Is(err, ch.ErrBackpressured) {
		t.Fatalf("inflight resolve = (%v, %v), want ErrBackpressured", started, err)
	}

	// Finish round 1 with unknown outcome on local + durable on peer -> retains pending.
	peer := []ch.NodeID{2, 3}[preferredFollowerIndex(p.Key, 2)]
	otherPeer := []ch.NodeID{3, 2}[preferredFollowerIndex(p.Key, 2)]
	writer.callback(string(p.Key), 1)(durabilityCompletion{outcome: ch.AppendOutcomeUnknown, err: context.DeadlineExceeded})
	writer.callback(string(p.Key), peer)(durabilityCompletion{outcome: ch.AppendOutcomeDurable})
	writer.callback(string(p.Key), otherPeer)(durabilityCompletion{outcome: ch.AppendOutcomeDurable})

	// Resolve round hits ErrStaleMeta from a voter -> sequencer marks ready=false and delivers ErrStaleMeta.
	started, err := l.SubmitResolvePendingReceiver(context.Background(), p.Key, p.Expected, recv)
	if err != nil || !started {
		t.Fatalf("SubmitResolvePendingReceiver() = (%v, %v), want (true, nil)", started, err)
	}
	writer.callback(string(p.Key), 1)(durabilityCompletion{outcome: ch.AppendOutcomeDefinitelyNotWritten, err: ch.ErrStaleMeta})
	writer.callback(string(p.Key), peer)(durabilityCompletion{outcome: ch.AppendOutcomeDefinitelyNotWritten, err: ch.ErrStaleMeta})
	writer.callback(string(p.Key), otherPeer)(durabilityCompletion{outcome: ch.AppendOutcomeDefinitelyNotWritten, err: ch.ErrStaleMeta})
	res := <-recv.results
	if !errors.Is(res.err, ch.ErrStaleMeta) {
		t.Fatalf("resolve stale err = %v, want ErrStaleMeta", res.err)
	}
	if _, err := l.Commit(context.Background(), p); !errors.Is(err, ch.ErrNotReady) {
		t.Fatalf("Commit after stale resolve = %v, want ErrNotReady", err)
	}
}
