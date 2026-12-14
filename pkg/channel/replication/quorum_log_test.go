package replication

import (
	"context"
	"errors"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
)

func TestQuorumLogRejectsAuthorityBeyondConfiguredVoterBound(t *testing.T) {
	harness := newReplicaHarness(t, 1, 2, 3)
	log, err := newQuorumLog(quorumLogConfig{
		Local: 1, Store: harness.stores[1], Recovery: harness, Durability: harness,
		RecoveryTimeout: time.Minute, RecoveryPageBytes: 64 << 10,
		MaxChannels: 8, MaxVoters: 2, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
	})
	if err != nil {
		t.Fatalf("newQuorumLog() error = %v", err)
	}
	_, err = log.Install(context.Background(), Authority{
		Key: "1:too-many-voters", ChannelID: ch.ChannelID{ID: "too-many-voters", Type: 1},
		ID: AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1}, Leader: 1,
		Voters: []ch.NodeID{1, 2, 3}, WriteQuorum: 2,
	})
	if !errors.Is(err, ch.ErrInvalidConfig) {
		t.Fatalf("Install() error = %v, want %v", err, ch.ErrInvalidConfig)
	}
}

func TestQuorumLogReleaseDropsResidentCacheAndReloadsFromDurableStore(t *testing.T) {
	harness := newReplicaHarness(t, 1, 2, 3)
	log, err := newQuorumLog(quorumLogConfig{
		Local: 1, Store: harness.stores[1], Recovery: harness, Durability: harness,
		RecoveryTimeout: time.Minute, RecoveryPageBytes: 64 << 10,
		MaxChannels: 1, MaxVoters: 3, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
	})
	if err != nil {
		t.Fatalf("newQuorumLog() error = %v", err)
	}
	authority := Authority{
		Key: "1:release-cache", ChannelID: ch.ChannelID{ID: "release-cache", Type: 1},
		ID:     AuthorityID{ChannelEpoch: 3, LeaderTerm: 5, FenceVersion: 7},
		Leader: 1, Voters: []ch.NodeID{1, 2, 3}, WriteQuorum: 2,
	}
	if _, err := log.Install(context.Background(), authority); err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	proposal := Proposal{
		Key: authority.Key, Expected: authority.ID, CommandID: ch.CommandID{31: 29},
		Records: []ch.Record{{
			ID: 131, Epoch: authority.ID.ChannelEpoch, FromUID: "sender", ClientMsgNo: "release-131",
			Payload:   []byte("payload retained only for exact retry acceleration"),
			SizeBytes: len("payload retained only for exact retry acceleration"), ServerTimestampMS: 131,
		}},
	}
	receipt, err := log.Commit(context.Background(), proposal)
	if err != nil {
		t.Fatalf("Commit() error = %v", err)
	}
	state := log.channels[authority.Key]
	gotRetained, hasRetained := state.lookupRetained(proposal.CommandID)
	if state == nil || state.retainedCount() != 1 || !hasRetained || gotRetained != state.frontier.Manifest {
		t.Fatalf("resident retry cache = %+v, want one sealed manifest", state)
	}
	stale := authority.ID
	stale.FenceVersion++
	if log.Release(authority.Key, stale) {
		t.Fatal("Release(stale authority) = true, want false")
	}
	if log.Release(authority.Key, authority.ID) != true {
		t.Fatal("Release(current authority) = false, want true")
	}
	if len(log.channels) != 0 || state.ready || state.pending != nil || state.retainedIndex != nil || state.retainedRing != nil || state.authority.ID != (AuthorityID{}) {
		t.Fatalf("released state still retains resident ownership: channels=%d state=%+v", len(log.channels), state)
	}

	// Release only drops process-local acceleration state. The durable command
	// index must still recover the frontier and prove the exact retry.
	installed, err := log.Install(context.Background(), authority)
	if err != nil || installed.HW != receipt.HW {
		t.Fatalf("Install(after release) = %+v, %v; want HW %d", installed, err, receipt.HW)
	}
	replayed, err := log.Commit(context.Background(), proposal)
	if err != nil || replayed != receipt {
		t.Fatalf("Commit(after release exact retry) = %+v, %v; want %+v", replayed, err, receipt)
	}
}

func TestQuorumLogInstallDefersEmptyAuthorityBarrierIntoFirstProposal(t *testing.T) {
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
		Key: "1:quorum-log", ChannelID: ch.ChannelID{ID: "quorum-log", Type: 1},
		ID:     AuthorityID{ChannelEpoch: 3, LeaderTerm: 5, FenceVersion: 7},
		Leader: 1, Voters: []ch.NodeID{1, 2, 3}, WriteQuorum: 2,
	}
	installed, err := log.Install(context.Background(), authority)
	if err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	if installed.Authority != authority.ID || installed.LEO != 0 || installed.HW != 0 {
		t.Fatalf("Install() = %+v, want quorum-proved empty authority without a standalone barrier", installed)
	}
	if harness.syncCalls != 0 {
		t.Fatalf("Install() issued %d empty-channel barrier writes, want zero", harness.syncCalls)
	}
	proposal := Proposal{
		Key: authority.Key, Expected: authority.ID, CommandID: ch.CommandID{31: 9},
		Records: []ch.Record{{
			ID: 91, Epoch: 3, FromUID: "sender", ClientMsgNo: "client-91",
			Payload: []byte("payload"), SizeBytes: len("payload"), ServerTimestampMS: 91,
		}},
	}
	receipt, err := log.Commit(context.Background(), proposal)
	if err != nil {
		t.Fatalf("Commit() error = %v", err)
	}
	wantReceipt := Receipt{Authority: authority.ID, CommandID: proposal.CommandID, First: 1, Last: 1, HW: 1}
	if receipt != wantReceipt {
		t.Fatalf("Commit() = %+v, want %+v", receipt, wantReceipt)
	}
	beforeReplay := harness.syncCalls
	replayed, err := log.Commit(context.Background(), proposal)
	if err != nil || replayed != receipt {
		t.Fatalf("Commit(exact retry) = %+v, %v; want %+v", replayed, err, receipt)
	}
	if harness.syncCalls != beforeReplay {
		t.Fatalf("exact retry issued %d additional store writes, want zero", harness.syncCalls-beforeReplay)
	}
	changed := proposal
	changed.Records = cloneRecords(proposal.Records)
	changed.Records[0].Payload = []byte("changed")
	changed.Records[0].SizeBytes = len(changed.Records[0].Payload)
	if _, err := log.Commit(context.Background(), changed); !errors.Is(err, ch.ErrLogConflict) {
		t.Fatalf("Commit(command reuse with changed content) error = %v, want %v", err, ch.ErrLogConflict)
	}
	if harness.syncCalls != beforeReplay {
		t.Fatalf("conflicting retry issued %d additional store writes, want zero", harness.syncCalls-beforeReplay)
	}
	for _, voter := range authority.Voters {
		loaded, loadErr := harness.stores[voter].Load(context.Background(), LoadBatch{Items: []LoadRequest{{ChannelKey: authority.Key, ChannelID: authority.ChannelID}}})
		if loadErr != nil || len(loaded.Items) != 1 || loaded.Items[0].Err != nil || loaded.Items[0].State.LEO != 1 ||
			loaded.Items[0].State.Committed != 0 || loaded.Items[0].State.Manifest.CommandID != proposal.CommandID {
			t.Fatalf("voter %d state = %+v, error %v; want first proposal at 1 with no prior barrier", voter, loaded, loadErr)
		}
	}

	restarted, err := newQuorumLog(quorumLogConfig{
		Local: 1, Store: harness.stores[1], Recovery: harness, Durability: harness,
		RecoveryTimeout: time.Minute, RecoveryPageBytes: 64 << 10,
		MaxChannels: 8, MaxVoters: 3, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
	})
	if err != nil {
		t.Fatalf("newQuorumLog(restart) error = %v", err)
	}
	beforeRestart := harness.syncCalls
	reinstalled, err := restarted.Install(context.Background(), authority)
	if err != nil {
		t.Fatalf("Install(restart) error = %v", err)
	}
	if reinstalled.Authority != authority.ID || reinstalled.LEO != 1 || reinstalled.HW != 1 {
		t.Fatalf("Install(restart) = %+v, want recovered current-authority prefix at 1", reinstalled)
	}
	if harness.syncCalls != beforeRestart {
		t.Fatalf("Install(restart) issued %d barrier writes, want zero", harness.syncCalls-beforeRestart)
	}
	restartedReceipt, err := restarted.Commit(context.Background(), proposal)
	if err != nil || restartedReceipt != receipt {
		t.Fatalf("Commit(restart exact retry) = %+v, %v; want %+v", restartedReceipt, err, receipt)
	}
	if harness.syncCalls != beforeRestart+authority.WriteQuorum {
		t.Fatalf("restart exact retry issued %d store attempts, want only the initially admitted local-plus-quorum round before local conflict", harness.syncCalls-beforeRestart)
	}
	for _, voter := range authority.Voters {
		loaded, loadErr := harness.stores[voter].Load(context.Background(), LoadBatch{Items: []LoadRequest{{ChannelKey: authority.Key, ChannelID: authority.ChannelID}}})
		if loadErr != nil || len(loaded.Items) != 1 || loaded.Items[0].Err != nil || loaded.Items[0].State.LEO != 1 {
			t.Fatalf("voter %d frontier after restart retry = %+v, error %v; want no new row above 1", voter, loaded, loadErr)
		}
	}
}

func TestQuorumLogRetriesSameImmutableRangeAfterLostDurabilityResponses(t *testing.T) {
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
		Key: "1:lost-response", ChannelID: ch.ChannelID{ID: "lost-response", Type: 1},
		ID:     AuthorityID{ChannelEpoch: 3, LeaderTerm: 5, FenceVersion: 7},
		Leader: 1, Voters: []ch.NodeID{1, 2, 3}, WriteQuorum: 2,
	}
	if _, err := log.Install(context.Background(), authority); err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	proposal := Proposal{
		Key: authority.Key, Expected: authority.ID, CommandID: ch.CommandID{31: 19},
		Records: []ch.Record{{
			ID: 101, Epoch: 3, FromUID: "sender", ClientMsgNo: "client-101",
			Payload: []byte("payload"), SizeBytes: len("payload"), ServerTimestampMS: 101,
		}},
	}
	harness.loseResponses = len(authority.Voters)
	if _, err := log.Commit(context.Background(), proposal); err == nil {
		t.Fatal("Commit() error = nil after every durability response was lost")
	}
	writesAfterLostResponse := harness.syncCalls
	other := proposal
	other.CommandID[30] = 1
	if _, err := log.Commit(context.Background(), other); !errors.Is(err, ch.ErrBackpressured) {
		t.Fatalf("Commit(other while proposal ambiguous) error = %v, want %v", err, ch.ErrBackpressured)
	}
	if harness.syncCalls != writesAfterLostResponse {
		t.Fatalf("other command issued %d writes while exact proposal was pending", harness.syncCalls-writesAfterLostResponse)
	}
	receipt, err := log.Commit(context.Background(), proposal)
	if err != nil {
		t.Fatalf("Commit(exact retry) error = %v", err)
	}
	if receipt.First != 1 || receipt.Last != 1 || receipt.HW != 1 {
		t.Fatalf("Commit(exact retry) = %+v, want original range 1", receipt)
	}
}

func TestQuorumLogInstallWritesAuthorityBarrierAboveNonEmptyForeignFrontier(t *testing.T) {
	harness := newReplicaHarness(t, 1, 2, 3)
	newLog := func() *quorumLog {
		log, err := newQuorumLog(quorumLogConfig{
			Local: 1, Store: harness.stores[1], Recovery: harness, Durability: harness,
			RecoveryTimeout: time.Minute, RecoveryPageBytes: 64 << 10,
			MaxChannels: 8, MaxVoters: 3, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
		})
		if err != nil {
			t.Fatalf("newQuorumLog() error = %v", err)
		}
		return log
	}
	authority := Authority{
		Key: "1:authority-change", ChannelID: ch.ChannelID{ID: "authority-change", Type: 1},
		ID:     AuthorityID{ChannelEpoch: 3, LeaderTerm: 5, FenceVersion: 7},
		Leader: 1, Voters: []ch.NodeID{1, 2, 3}, WriteQuorum: 2,
	}
	log := newLog()
	if installed, err := log.Install(context.Background(), authority); err != nil || installed.LEO != 0 {
		t.Fatalf("Install(empty) = %+v, %v; want empty frontier", installed, err)
	}
	proposal := Proposal{
		Key: authority.Key, Expected: authority.ID, CommandID: ch.CommandID{31: 27},
		Records: []ch.Record{{
			ID: 121, Epoch: authority.ID.ChannelEpoch, FromUID: "sender", ClientMsgNo: "authority-121",
			Payload: []byte("payload"), SizeBytes: len("payload"), ServerTimestampMS: 121,
		}},
	}
	if receipt, err := log.Commit(context.Background(), proposal); err != nil || receipt.HW != 1 {
		t.Fatalf("Commit() = %+v, %v; want first proposal at 1", receipt, err)
	}

	next := authority
	next.ID.LeaderTerm++
	next.ID.FenceVersion++
	before := harness.syncCalls
	installed, err := newLog().Install(context.Background(), next)
	if err != nil {
		t.Fatalf("Install(new authority) error = %v", err)
	}
	if installed.Authority != next.ID || installed.LEO != 2 || installed.HW != 2 {
		t.Fatalf("Install(new authority) = %+v, want barrier above non-empty frontier at 2", installed)
	}
	if harness.syncCalls-before != len(next.Voters) {
		t.Fatalf("Install(new authority) issued %d writes, want one barrier attempt per voter", harness.syncCalls-before)
	}
}

func TestQuorumLogHigherFencedAuthorityPermanentlyClosesOldAdmission(t *testing.T) {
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
		Key: "1:fenced-authority", ChannelID: ch.ChannelID{ID: "fenced-authority", Type: 1},
		ID:     AuthorityID{ChannelEpoch: 3, LeaderTerm: 5, FenceVersion: 7},
		Leader: 1, Voters: []ch.NodeID{1, 2, 3}, WriteQuorum: 2,
	}
	if _, err := log.Install(context.Background(), authority); err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	fenced := authority
	fenced.ID.LeaderTerm++
	fenced.ID.FenceVersion++
	fenced.WriteFence = ch.WriteFence{Token: "transfer", Version: fenced.ID.FenceVersion, Reason: ch.WriteFenceReasonLeaderTransfer}
	if _, err := log.Install(context.Background(), fenced); err != nil {
		t.Fatalf("Install(fenced authority) must recover with writes closed: %v", err)
	}
	before := harness.syncCalls
	proposal := Proposal{
		Key: authority.Key, Expected: authority.ID, CommandID: ch.CommandID{31: 23},
		Records: []ch.Record{{
			ID: 111, Epoch: authority.ID.ChannelEpoch, Payload: []byte("payload"),
			SizeBytes: len("payload"), ServerTimestampMS: 111,
		}},
	}
	if _, err := log.Commit(context.Background(), proposal); !errors.Is(err, ch.ErrNotReady) && !errors.Is(err, ch.ErrStaleMeta) {
		t.Fatalf("Commit(old authority after fence) error = %v, want fail-closed admission", err)
	}
	proposal.Expected = fenced.ID
	if _, err := log.Commit(context.Background(), proposal); !errors.Is(err, ch.ErrWriteFenced) {
		t.Fatalf("Commit(current fenced authority) error=%v, want ErrWriteFenced", err)
	}
	if _, err := log.Install(context.Background(), fenced); err != nil {
		t.Fatal(err)
	}
	if harness.syncCalls != before {
		t.Fatalf("fenced authority issued %d business writes", harness.syncCalls-before)
	}
}

type replicaHarness struct {
	stores        map[ch.NodeID]ReplicaStore
	syncCalls     int
	loseResponses int
	// probeDown makes recovery probes to these voters fail as unreachable.
	probeDown map[ch.NodeID]bool
	// syncDown makes durability submissions to these voters fail as unreachable.
	syncDown map[ch.NodeID]bool
}

// localReplicaHarness routes submitLocal to one chosen leader's store.
type localReplicaHarness struct {
	*replicaHarness
	local ch.NodeID
}

func (h *replicaHarness) as(local ch.NodeID) durabilityDispatcher {
	return localReplicaHarness{replicaHarness: h, local: local}
}

func (h localReplicaHarness) submitLocal(_ context.Context, proposal durableProposal, complete func(durabilityCompletion)) error {
	h.submit(h.local, proposal, complete)
	return nil
}

func newReplicaHarness(t *testing.T, voters ...ch.NodeID) *replicaHarness {
	t.Helper()
	harness := &replicaHarness{stores: make(map[ch.NodeID]ReplicaStore, len(voters))}
	for _, voter := range voters {
		store, err := NewStoreAdapter(StoreAdapterConfig{
			Factory: channelstore.NewMemoryFactory(), MaxBatchItems: 4, MaxBatchBytes: 1 << 20,
		})
		if err != nil {
			t.Fatalf("NewStoreAdapter(voter=%d) error = %v", voter, err)
		}
		harness.stores[voter] = store
	}
	return harness
}

func (h *replicaHarness) submitRecoveryProbe(_ context.Context, query recoveryProbeQuery, complete func(ProbeResult, error)) error {
	if h.probeDown[query.Voter] {
		complete(ProbeResult{}, errors.New("voter unreachable"))
		return nil
	}
	loaded, err := h.stores[query.Voter].Load(context.Background(), LoadBatch{Items: []LoadRequest{{
		ChannelKey: query.ChannelKey, ChannelID: query.ChannelID, ProbeIndexes: query.Indexes, Promise: query.Promise,
	}}})
	if err != nil || len(loaded.Items) != 1 || loaded.Items[0].Err != nil {
		if err == nil && len(loaded.Items) == 1 {
			err = loaded.Items[0].Err
		}
		complete(ProbeResult{}, err)
		return nil
	}
	request := ProbeRequest{
		ChannelKey: query.ChannelKey, ChannelID: query.ChannelID,
		Leader: query.Leader, Follower: query.Voter, Indexes: query.Indexes,
	}
	complete(ProbeResult{Proof: probeProofFor(request), State: loaded.Items[0].State, Entries: loaded.Items[0].Entries}, nil)
	return nil
}

func (h *replicaHarness) submitRecoveryFetch(_ context.Context, query recoveryFetchQuery, complete func(FetchResult, error)) error {
	fetched := h.stores[query.Donor].Fetch(context.Background(), []FetchRange{{
		ChannelKey: query.ChannelKey, ChannelID: query.ChannelID, Expected: query.Expected,
		From: query.From, Through: query.Through, Previous: query.Previous, MaxBytes: query.MaxBytes,
	}})
	if len(fetched) != 1 || fetched[0].Err != nil {
		var err error
		if len(fetched) == 1 {
			err = fetched[0].Err
		}
		complete(FetchResult{}, err)
		return nil
	}
	request := FetchRequest{
		ChannelKey: query.ChannelKey, ChannelID: query.ChannelID,
		Leader: query.Leader, Follower: query.Donor, Expected: query.Expected,
		From: query.From, Through: query.Through, Previous: query.Previous, MaxBytes: query.MaxBytes,
	}
	complete(FetchResult{Proof: fetchProofFor(request), State: fetched[0].State, Proposals: fetched[0].Proposals}, nil)
	return nil
}

func (h *replicaHarness) submitLocal(_ context.Context, proposal durableProposal, complete func(durabilityCompletion)) error {
	h.submit(1, proposal, complete)
	return nil
}

func (h *replicaHarness) submitReplica(_ context.Context, voter ch.NodeID, proposal durableProposal, complete func(durabilityCompletion)) error {
	h.submit(voter, proposal, complete)
	return nil
}

func (h *replicaHarness) submit(voter ch.NodeID, proposal durableProposal, complete func(durabilityCompletion)) {
	h.syncCalls++
	if h.syncDown[voter] {
		complete(durabilityCompletion{outcome: ch.AppendOutcomeUnknown, err: errors.New("voter unreachable")})
		return
	}
	results := h.stores[voter].Sync(context.Background(), []Mutation{{
		ChannelKey: proposal.channelKey, ChannelID: proposal.channelID,
		Manifest: proposal.manifest, Records: proposal.records, Committed: proposal.committed, Writer: proposal.writer,
	}})
	if len(results) != 1 {
		complete(durabilityCompletion{outcome: ch.AppendOutcomeUnknown, err: ch.ErrLogConflict})
		return
	}
	if h.loseResponses > 0 {
		h.loseResponses--
		complete(durabilityCompletion{outcome: ch.AppendOutcomeUnknown, err: errors.New("durability response lost")})
		return
	}
	complete(durabilityCompletion{outcome: results[0].Outcome, err: results[0].Err})
}

var _ DurableQuorumLog = (*quorumLog)(nil)
var _ recoveryProbeDispatcher = (*replicaHarness)(nil)
var _ recoveryFetchDispatcher = (*replicaHarness)(nil)
var _ durabilityDispatcher = (*replicaHarness)(nil)

func TestQuorumLogFencedRecoveryPreservesCommittedPrefixUntilFenceClears(t *testing.T) {
	harness := newReplicaHarness(t, 1, 2, 3)
	log, err := newQuorumLog(quorumLogConfig{Local: 1, Store: harness.stores[1], Recovery: harness, Durability: harness, RecoveryTimeout: time.Minute, RecoveryPageBytes: 64 << 10, MaxChannels: 8, MaxVoters: 3, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16})
	if err != nil {
		t.Fatal(err)
	}
	authority := Authority{Key: "1:fenced-recovery", ChannelID: ch.ChannelID{ID: "fenced-recovery", Type: 1}, ID: AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1}, Leader: 1, Voters: []ch.NodeID{1, 2, 3}, WriteQuorum: 2}
	if _, err := log.Install(context.Background(), authority); err != nil {
		t.Fatal(err)
	}
	proposal := Proposal{Key: authority.Key, Expected: authority.ID, CommandID: ch.CommandID{31: 91}, Records: []ch.Record{{ID: 901, Epoch: 1, Payload: []byte("before"), SizeBytes: 6, ServerTimestampMS: 901}}}
	receipt, err := log.Commit(context.Background(), proposal)
	if err != nil {
		t.Fatal(err)
	}
	fenced := authority
	fenced.ID.LeaderTerm++
	fenced.ID.FenceVersion++
	fenced.WriteFence = ch.WriteFence{Token: "failover", Version: 2, Reason: ch.WriteFenceReasonLeaderTransfer}
	installed, err := log.Install(context.Background(), fenced)
	if err != nil || installed.HW != receipt.Last+1 {
		t.Fatalf("fenced recovery=%+v err=%v receipt=%+v", installed, err, receipt)
	}
	before := harness.syncCalls
	proposal.Expected = fenced.ID
	proposal.CommandID = ch.CommandID{31: 92}
	proposal.Records[0].ID = 902
	if _, err := log.Commit(context.Background(), proposal); !errors.Is(err, ch.ErrWriteFenced) {
		t.Fatalf("fenced commit=%v", err)
	}
	repeated, err := log.Install(context.Background(), fenced)
	if err != nil || repeated != installed || harness.syncCalls != before {
		t.Fatalf("repeat=%+v err=%v writes=%d", repeated, err, harness.syncCalls-before)
	}
	cleared := fenced
	cleared.ID.FenceVersion++
	cleared.WriteFence = ch.WriteFence{}
	ready, err := log.Install(context.Background(), cleared)
	if err != nil {
		t.Fatal(err)
	}
	proposal.Expected = cleared.ID
	after, err := log.Commit(context.Background(), proposal)
	if err != nil || after.First != ready.HW+1 {
		t.Fatalf("unfenced commit=%+v ready=%+v err=%v", after, ready, err)
	}
}
