package replication

import (
	"context"
	"encoding/binary"
	"errors"
	"slices"
	"sync"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/observability/rpctrace"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
	"github.com/WuKongIM/WuKongIM/pkg/quorumlog"
)

type recoveryDispatcher interface {
	recoveryProbeDispatcher
	recoveryFetchDispatcher
}

// quorumLogConfig bounds every owner-side collection before a Channel can be
// installed. The implementation starts no goroutine or timer per Channel.
type quorumLogConfig struct {
	// Local is the only node allowed to install leader authority through this owner.
	Local ch.NodeID
	// Store, Recovery, and Durability are bounded local/peer adapters.
	Store      ReplicaStore
	Recovery   recoveryDispatcher
	Durability durabilityDispatcher
	Funding    storageFundingDispatcher
	// RepairAuthorities fences retained follower repair work whenever Channel
	// authority advances, including an advance whose recovery later fails.
	RepairAuthorities followerRepairAuthorityOwner
	// RecoveryTimeout and RecoveryPageBytes bound one proof and repair attempt.
	RecoveryTimeout   time.Duration
	RecoveryPageBytes int
	// RetentionTailVoterGrace bounds how long a read-only retention probe waits
	// for a silent straggler voter after a write quorum has already answered.
	RetentionTailVoterGrace time.Duration
	// MaxChannels bounds resident sequencers without per-Channel goroutines.
	MaxChannels int
	// MaxVoters bounds installed authority membership and the follower-repair
	// ownership ledger shared by all resident Channels.
	MaxVoters int
	// Proposal and retained-command limits bound hot-path owned memory.
	MaxProposalRecords  int
	MaxProposalBytes    int
	MaxRetainedCommands int
	// PromiseActive reports the committed one-way Controller activation of
	// authority promises. Once true, Install promises its authority on the
	// recovery probe quorum instead of writing the in-log barrier, because the
	// log index is message_seq; every append then carries its writer authority.
	// Nil keeps the barrier protocol.
	PromiseActive func() bool
}

// quorumLog owns authority fencing, one sequencer per resident Channel, and
// the complete local-plus-quorum durability protocol.
type quorumLog struct {
	cfg      quorumLogConfig
	commands commandStore

	mu       sync.Mutex
	channels map[ch.ChannelKey]*quorumChannel
}

// quorumChannel serializes one authority generation. pending is immutable
// until every admitted write is definitely absent, a definite conflict,
// or an exact durability proof resolves it.
type quorumChannel struct {
	mu sync.Mutex

	id                  ch.ChannelID
	released            bool
	authority           Authority
	frontier            ReplicaState
	hw                  uint64
	ready               bool
	pending             *durableProposal
	pendingBuf          durableProposal
	pendingInlineRecord [1]ch.Record
	// inflight marks an asynchronous round that owns this sequencer without
	// holding mu; every other admission is backpressured until it resolves.
	inflight bool
	// Committed retries need only their verified manifest. The installed
	// generation owns the authority and the manifest already binds the range.
	// Store 160-byte ProposalManifest values inline in retainedRing and index
	// active Channels (>16 commits) with a tombstone-free open-addressed 1-based
	// []int32 slot table so steady-state ring rotation allocates 0 heap bytes.
	retainedIndex []int32
	retainedRing  []ch.ProposalManifest
	retainedHead  int
	// promised is the authority whose durable promise quorum proved the
	// installed frontier; zero after a barrier-mode install. A promised
	// frontier may keep an older authority's tail because no barrier is written.
	promised AuthorityID
	// progress holds per-voter durable proofs for retention safety; it has its
	// own lock so readers never wait on Install's sequencer critical section.
	progress durableProgress
}

func newQuorumLog(cfg quorumLogConfig) (*quorumLog, error) {
	if cfg.Local == 0 || cfg.Store == nil || cfg.Recovery == nil || cfg.Durability == nil ||
		cfg.RecoveryTimeout <= 0 || cfg.RecoveryPageBytes <= 0 || cfg.MaxChannels <= 0 ||
		cfg.MaxVoters <= 0 || cfg.MaxVoters > 256 ||
		cfg.MaxProposalRecords <= 0 || cfg.MaxProposalBytes <= 0 || cfg.MaxRetainedCommands <= 0 {
		return nil, ch.ErrInvalidConfig
	}
	commands, ok := cfg.Store.(commandStore)
	if !ok {
		return nil, ch.ErrInvalidConfig
	}
	return &quorumLog{cfg: cfg, commands: commands, channels: make(map[ch.ChannelKey]*quorumChannel, cfg.MaxChannels)}, nil
}

// Install grants a recovered frontier only after a complete quorum proof.
// Incomplete proofs retain their cause and public readiness identity so callers
// can retry without treating storage failures or conflicting content as pending.
func (l *quorumLog) Install(ctx context.Context, authority Authority) (installed Installed, err error) {
	defer func() {
		if !errors.Is(err, ch.ErrNotReady) &&
			(errors.Is(err, errRecoveryProbeIncomplete) || errors.Is(err, errRecoveryQuorumUnavailable)) {
			err = errors.Join(ch.ErrNotReady, err)
		}
	}()
	if l == nil || ctx == nil || !validAuthority(authority) || len(authority.Voters) > l.cfg.MaxVoters || len(authority.Voters)+len(authority.Learners) > l.cfg.MaxVoters+1 || (len(authority.Learners) > 0 && l.cfg.RepairAuthorities == nil) || authority.Leader != l.cfg.Local {
		return Installed{}, ch.ErrInvalidConfig
	}
	if err := ctx.Err(); err != nil {
		return Installed{}, err
	}
	var state *quorumChannel
	for {
		var err error
		state, err = l.channel(authority.Key, authority.ChannelID)
		if err != nil {
			return Installed{}, err
		}
		state.mu.Lock()
		if !state.released {
			break
		}
		state.mu.Unlock()
	}
	defer state.mu.Unlock()

	authorityAdvanced := false
	if state.authority.ID != (AuthorityID{}) {
		switch compareAuthorityID(authority.ID, state.authority.ID) {
		case -1:
			return Installed{}, ch.ErrStaleMeta
		case 0:
			if !sameAuthority(authority, state.authority) {
				return Installed{}, ch.ErrLogConflict
			}
			if state.ready {
				return Installed{Authority: state.authority.ID, LEO: state.frontier.LEO, HW: state.hw}, nil
			}
		case 1:
			fenceQuorumChannel(state, authority)
			authorityAdvanced = true
		}
	} else {
		fenceQuorumChannel(state, authority)
		authorityAdvanced = true
	}
	if authorityAdvanced && l.cfg.RepairAuthorities != nil {
		l.cfg.RepairAuthorities.InstallAuthority(authority)
	}
	// Installation proves recovered state even while a migration fences business
	// writes. Commit retains the fence until authoritative metadata clears it.

	// The promise mode is chosen once per installation. Probes then promise
	// the authority before reporting, so the probe quorum is also the fence.
	promise := l.writerFor(authority.ID)
	request := recoveryProbeRequest{
		ChannelKey: authority.Key, ChannelID: authority.ChannelID, Leader: authority.Leader,
		Voters: authority.Voters, Quorum: authority.WriteQuorum, Timeout: l.cfg.RecoveryTimeout,
		Promise: promise,
	}
	selection, err := recoverQuorumPrefix(ctx, request, l.cfg.Recovery)
	if err != nil {
		return Installed{}, err
	}
	if selection.NeedsConvergence {
		if err := l.convergeRecoverySuffix(ctx, authority, selection, promise); err != nil {
			return Installed{}, err
		}
		selection, err = recoverQuorumPrefix(ctx, recoveryProbeRequest{
			ChannelKey: authority.Key, ChannelID: authority.ChannelID, Leader: authority.Leader,
			Voters: authority.Voters, Quorum: authority.WriteQuorum, Timeout: l.cfg.RecoveryTimeout,
			Promise: promise,
		}, l.cfg.Recovery)
		if err != nil {
			return Installed{}, err
		}
		if selection.NeedsConvergence {
			return Installed{}, ch.ErrNotReady
		}
	}
	// When authority promises are active, the Round-1 recovery probe already
	// persisted this authority's durable promise on the local leader before
	// reading selection.LocalState. If no convergence is needed and that local
	// state already matches the selected quorum frontier (always true for
	// brand-new empty channels and clean committed cold reloads), skip the
	// redundant second local Store.Load inside repairQuorumPrefix.
	var recovered ReplicaState
	if promise != (AuthorityID{}) && !selection.NeedsConvergence && selection.HasLocalState &&
		selection.LocalState.LEO == selection.Index &&
		selection.LocalState.Committed == selection.Index &&
		selection.LocalState.TailIdentity == selection.Identity {
		recovered = selection.LocalState
	} else {
		recovered, err = repairQuorumPrefix(ctx, recoveryRepairRequest{
			ChannelKey: authority.Key, ChannelID: authority.ChannelID, Leader: authority.Leader, Local: l.cfg.Local,
			Voters: authority.Voters, Quorum: authority.WriteQuorum, Selection: selection,
			Timeout: l.cfg.RecoveryTimeout, MaxPageBytes: l.cfg.RecoveryPageBytes,
		}, l.cfg.Recovery, l.cfg.Store)
		if err != nil {
			return Installed{}, err
		}
	}
	installedFrontier := recovered
	// A quorum-proved empty log has no durable effect that needs a standalone
	// authority fence. Its first business proposal carries the complete current
	// authority and makes that proof durable in the same quorum round. A
	// non-empty frontier still needs the barrier before it can accept a proposal
	// under a different authority, unless the probe quorum already holds the
	// durable promise for this authority: then no log index is consumed.
	if promise == (AuthorityID{}) && recovered != (ReplicaState{}) && !frontierUsesAuthority(recovered, authority.ID) {
		barrier, barrierErr := writeCurrentTermBarrier(ctx, authority, recovered, l.cfg.Durability, state.progress.sink(authority.ID))
		if barrierErr != nil {
			return Installed{}, barrierErr
		}
		installedFrontier = barrier.State
	}

	if selection.Index > 0 {
		for _, supporter := range selection.Supporters {
			state.progress.record(authority.ID, supporter.Voter, selection.Index, min(supporter.State.Committed, selection.Index))
		}
	}

	state.frontier = installedFrontier
	state.hw = installedFrontier.LEO
	state.promised = promise
	state.ready = true
	state.clearPendingLocked()
	// Empty and sparse Channels pay for current receipts, not future retry headroom.
	state.resetRetainedLocked(false)
	l.scheduleLearners(state, 1)
	return Installed{Authority: authority.ID, LEO: state.frontier.LEO, HW: state.hw}, nil
}

// writerFor returns authority once Controller activation of authority promises
// is observed, and zero before it. Peers that predate promises never receive a
// writer or promise because activation requires every node to support them.
func (l *quorumLog) writerFor(authority AuthorityID) AuthorityID {
	if l.cfg.PromiseActive == nil || !l.cfg.PromiseActive() {
		return AuthorityID{}
	}
	return authority
}

func fenceQuorumChannel(state *quorumChannel, authority Authority) {
	state.released = false
	state.authority = cloneAuthority(authority)
	state.progress.reset(authority.ID)
	state.frontier = ReplicaState{}
	state.hw = 0
	state.promised = AuthorityID{}
	state.ready = false
	state.clearPendingLocked()
	state.resetRetainedLocked(false)
}

// Release removes retry acceleration and sequencing state for one quiesced
// authority. Durable rows and the command index remain authoritative for a
// later Install, so idle runtime eviction does not retain message payloads.
func (l *quorumLog) Release(key ch.ChannelKey, expected AuthorityID) bool {
	if l == nil || key == "" || expected == (AuthorityID{}) {
		return false
	}
	l.mu.Lock()
	state := l.channels[key]
	l.mu.Unlock()
	if state == nil {
		return false
	}
	state.mu.Lock()
	l.mu.Lock()
	if l.channels[key] != state || state.released || state.authority.ID != expected {
		l.mu.Unlock()
		state.mu.Unlock()
		return false
	}
	if l.cfg.RepairAuthorities != nil {
		// Keep this under the sequencer locks: a reinstall of the same durable
		// authority must not be retired by its predecessor's delayed Release.
		l.cfg.RepairAuthorities.ReleaseAuthority(key, expected)
	}
	state.released = true
	state.ready = false
	state.progress.reset(AuthorityID{})
	state.id = ch.ChannelID{}
	state.authority = Authority{}
	state.frontier = ReplicaState{}
	state.hw = 0
	state.clearPendingLocked()
	state.resetRetainedLocked(true)
	delete(l.channels, key)
	l.mu.Unlock()
	state.mu.Unlock()
	return true
}

func (l *quorumLog) validProposal(ctx context.Context, proposal Proposal) bool {
	return l != nil && ctx != nil && proposal.Key != "" && proposal.Expected != (AuthorityID{}) &&
		proposal.CommandID != (ch.CommandID{}) && len(proposal.Records) != 0 &&
		!(proposal.MQTTSourceActivation && (proposal.MQTTReplayAnchor || proposal.MQTTReplayRetirement)) && !(proposal.MQTTReplayAnchor && proposal.MQTTReplayRetirement) &&
		len(proposal.Records) <= l.cfg.MaxProposalRecords && validProposalRecords(proposal.Records, l.cfg.MaxProposalBytes)
}

// beginLocked validates authority and sequencing for one proposal. It either
// returns a completed receipt (done) or the retained proposal whose durability
// round the caller must run; created reports that a new pending was sealed.
func (l *quorumLog) beginLocked(ctx context.Context, state *quorumChannel, proposal Proposal) (receipt Receipt, round durableProposal, done, created bool, err error) {
	if !state.ready {
		return Receipt{}, round, false, false, ch.ErrNotReady
	}
	if proposal.Expected != state.authority.ID {
		return Receipt{}, round, false, false, ch.ErrStaleMeta
	}
	if state.authority.WriteFence.Set() {
		return Receipt{}, round, false, false, ch.ErrWriteFenced
	}
	if state.inflight {
		return Receipt{}, round, false, false, ch.ErrBackpressured
	}
	if manifest, ok := state.lookupRetained(proposal.CommandID); ok {
		if !sameProposalContent(manifest, proposal.Records, proposal.MQTTSourceActivation, proposal.MQTTReplayAnchor, proposal.MQTTReplayRetirement) {
			return Receipt{}, round, false, false, ch.ErrLogConflict
		}
		return receiptForManifest(state.authority.ID, manifest), round, true, false, nil
	}
	if state.pending != nil && state.pending.manifest.CommandID == proposal.CommandID {
		if !sameProposalContent(state.pending.manifest, proposal.Records, proposal.MQTTSourceActivation, proposal.MQTTReplayAnchor, proposal.MQTTReplayRetirement) {
			return Receipt{}, round, false, false, ch.ErrLogConflict
		}
		return Receipt{}, *state.pending, false, false, nil
	}
	if state.pending != nil {
		return Receipt{}, round, false, false, ch.ErrBackpressured
	}
	durable, err := sealAppendProposal(
		state.authority, state.frontier, state.hw, proposal.CommandID, proposal.Records, proposal.PayloadsImmutable, proposal.ServerAllocatedMessageIDs, proposal.MQTTSourceActivation, proposal.MQTTReplayAnchor, proposal.MQTTReplayRetirement, &state.pendingInlineRecord,
	)
	if err != nil {
		state.pendingInlineRecord[0] = ch.Record{}
		return Receipt{}, round, false, false, err
	}
	durable.writer = l.writerFor(state.authority.ID)
	if l.cfg.Funding != nil && !proposal.MQTTSourceActivation && !proposal.MQTTReplayAnchor && !proposal.MQTTReplayRetirement {
		if err := l.cfg.Funding.fundStorage(ctx, state.authority, durable); err != nil {
			state.pendingInlineRecord[0] = ch.Record{}
			return Receipt{}, round, false, false, errors.Join(ch.ErrAppendNotSubmitted, err)
		}
	}
	state.pendingBuf = durable
	state.pending = &state.pendingBuf
	return Receipt{}, durable, false, true, nil
}

func (s *quorumChannel) clearPendingLocked() {
	s.pending = nil
	s.pendingBuf = durableProposal{}
	s.pendingInlineRecord[0] = ch.Record{}
}

const (
	// retainedLinearScanThreshold keeps small active Channels in a map-free
	// linear scan before promoting to retainedIndex, avoiding per-Channel map
	// allocations during early message traffic.
	retainedLinearScanThreshold = 16
	// initialRetainedRingCap starts active Channels at 4 inline manifests
	// (640B, capped at MaxRetainedCommands) so low-volume Channels avoid
	// over-reserving while empty installed Channels keep retainedRing nil.
	initialRetainedRingCap = 4
)

func hashRetainedCommandID(id ch.CommandID) uint64 {
	w0 := binary.LittleEndian.Uint64(id[0:8])
	w1 := binary.LittleEndian.Uint64(id[8:16])
	w2 := binary.LittleEndian.Uint64(id[16:24])
	w3 := binary.LittleEndian.Uint64(id[24:32])
	h := w0*0x9e3779b97f4a7c15 ^ w1*0xbf58476d1ce4e5b9 ^ w2*0x94d049bb133111eb ^ w3*0xd6e8feb86659fd93
	h ^= h >> 30
	h *= 0xbf58476d1ce4e5b9
	h ^= h >> 27
	return h
}

func retainedIndexTableLen(maxRetained int) int {
	n := 32
	need := maxRetained * 2
	for n < need {
		n *= 2
	}
	return n
}

func (s *quorumChannel) retainedIndexLookup(command ch.CommandID) (int, bool) {
	table := s.retainedIndex
	mask := uint64(len(table) - 1)
	idx := hashRetainedCommandID(command) & mask
	for {
		v := table[idx]
		if v == 0 {
			return 0, false
		}
		slot := int(v - 1)
		if s.retainedRing[slot].CommandID == command {
			return slot, true
		}
		idx = (idx + 1) & mask
	}
}

func (s *quorumChannel) retainedIndexInsertNew(command ch.CommandID, slot int) {
	table := s.retainedIndex
	mask := uint64(len(table) - 1)
	idx := hashRetainedCommandID(command) & mask
	for table[idx] != 0 {
		idx = (idx + 1) & mask
	}
	table[idx] = int32(slot + 1)
}

func (s *quorumChannel) retainedIndexDeleteSlot(oldCommand ch.CommandID, slot int) {
	table := s.retainedIndex
	mask := uint64(len(table) - 1)
	target := int32(slot + 1)
	i := hashRetainedCommandID(oldCommand) & mask
	for {
		v := table[i]
		if v == 0 {
			return
		}
		if v == target {
			break
		}
		i = (i + 1) & mask
	}
	empty := i
	j := (i + 1) & mask
	for {
		v := table[j]
		if v == 0 {
			table[empty] = 0
			return
		}
		natural := hashRetainedCommandID(s.retainedRing[v-1].CommandID) & mask
		if ((j - natural) & mask) >= ((j - empty) & mask) {
			table[empty] = v
			empty = j
		}
		j = (j + 1) & mask
	}
}

func (s *quorumChannel) lookupRetained(command ch.CommandID) (ch.ProposalManifest, bool) {
	if s == nil || len(s.retainedRing) == 0 {
		return ch.ProposalManifest{}, false
	}
	if s.retainedIndex == nil {
		for i := range s.retainedRing {
			if s.retainedRing[i].CommandID == command {
				return s.retainedRing[i], true
			}
		}
		return ch.ProposalManifest{}, false
	}
	slot, ok := s.retainedIndexLookup(command)
	if !ok {
		return ch.ProposalManifest{}, false
	}
	return s.retainedRing[slot], true
}

func (s *quorumChannel) retainedCount() int {
	if s == nil {
		return 0
	}
	return len(s.retainedRing)
}

func (s *quorumChannel) resetRetainedLocked(dropBacking bool) {
	s.retainedIndex = nil
	if dropBacking {
		s.retainedRing = nil
	} else {
		s.retainedRing = s.retainedRing[:0]
	}
	s.retainedHead = 0
}

// resolveRoundLocked applies one terminal durability result to the sequencer.
// clearOnUnwritten is true only for a newly sealed round; a retry of already
// ambiguous pending debt must not clear pending when a later attempt fails
// before writing.
func (l *quorumLog) resolveRoundLocked(ctx context.Context, state *quorumChannel, round durableProposal, result durableRoundResult, err error, clearOnUnwritten bool) (Receipt, error) {
	if err != nil && errors.Is(err, ch.ErrStaleMeta) {
		// A replica refused this authority for a newer one: this sequencer is a
		// stale owner. Unknown local debt stays pending until a reinstall, which
		// a newer promise also refuses.
		if clearOnUnwritten && result.outcome == ch.AppendOutcomeDefinitelyNotWritten {
			state.clearPendingLocked()
		}
		state.ready = false
		return Receipt{}, ch.ErrStaleMeta
	}
	if err != nil {
		// Definitively unwritten fresh rounds release pending sequencing, never unknown debt.
		if clearOnUnwritten && result.outcome == ch.AppendOutcomeDefinitelyNotWritten {
			state.clearPendingLocked()
		}
		if result.outcome == ch.AppendOutcomeConflict {
			state.clearPendingLocked()
			return l.reconcileCommandConflict(ctx, state, Proposal{
				Key: state.authority.Key, Expected: state.authority.ID,
				CommandID: round.manifest.CommandID, Records: round.records,
				MQTTSourceActivation: round.manifest.Version == quorumlog.MQTTSourceProposalManifestVersion,
				MQTTReplayAnchor:     round.manifest.Version == quorumlog.MQTTReplayAnchorProposalManifestVersion,
				MQTTReplayRetirement: round.manifest.Version == quorumlog.MQTTReplayRetirementProposalManifestVersion,
			})
		}
		return Receipt{}, err
	}
	return l.finishCommit(state, round, result)
}

func (l *quorumLog) Commit(ctx context.Context, proposal Proposal) (Receipt, error) {
	if !l.validProposal(ctx, proposal) {
		return Receipt{}, ch.ErrInvalidConfig
	}
	if err := ctx.Err(); err != nil {
		return Receipt{}, err
	}
	state := l.existingChannel(proposal.Key)
	if state == nil {
		return Receipt{}, ch.ErrNotReady
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return l.commitLocked(ctx, state, proposal)
}

// commitLocked keeps typed MQTT controls on the same sequencer as callback commits.
// The caller holds state.mu until durability and frontier publication complete.
func (l *quorumLog) commitLocked(ctx context.Context, state *quorumChannel, proposal Proposal) (Receipt, error) {
	if err := ctx.Err(); err != nil {
		return Receipt{}, err
	}
	receipt, round, done, created, err := l.beginLocked(ctx, state, proposal)
	if err != nil || done {
		return receipt, err
	}
	result, err := runDurableRoundWithProgress(ctx, l.cfg.Local, state.authority.Voters, state.authority.WriteQuorum, round, l.cfg.Durability, &state.progress, state.authority.ID)
	decisionPhase := rpctrace.BeginAppendPhase(ctx, rpctrace.StageChannelQuorumDecision)
	receipt, err = l.resolveRoundLocked(ctx, state, round, result, err, created)
	decisionPhase.End(rpctrace.ResultFor(err))
	return receipt, err
}

// CommitReceiver receives the single terminal outcome of an asynchronous
// durable quorum commit without allocating a per-commit callback closure.
type CommitReceiver interface {
	CompleteCommit(Receipt, error)
}

// SubmitCommit starts the same protocol as Commit without holding the caller
// until durability. A nil return transfers exactly one complete callback,
// possibly inline; an error transfers none. The Channel sequencer stays owned
// by the round until its terminal result and is released before complete runs,
// permitting already-durable same-Channel retries. A completion handler must
// not synchronously wait for an operation requiring a subsequent peer completion
// on that Channel; return control to its existing owner before such a wait.
func (l *quorumLog) SubmitCommit(ctx context.Context, proposal Proposal, complete func(Receipt, error)) error {
	if complete == nil {
		return ch.ErrInvalidConfig
	}
	return l.submitCommitCore(ctx, proposal, complete, nil)
}

// SubmitCommitReceiver starts one asynchronous durable quorum commit and
// delivers its single terminal outcome to receiver.CompleteCommit, avoiding
// method-value closure allocation on the hot write path.
func (l *quorumLog) SubmitCommitReceiver(ctx context.Context, proposal Proposal, receiver CommitReceiver) error {
	if receiver == nil {
		return ch.ErrInvalidConfig
	}
	return l.submitCommitCore(ctx, proposal, nil, receiver)
}

func (l *quorumLog) submitCommitCore(ctx context.Context, proposal Proposal, complete func(Receipt, error), receiver CommitReceiver) error {
	if !l.validProposal(ctx, proposal) {
		return ch.ErrInvalidConfig
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	state := l.existingChannel(proposal.Key)
	if state == nil {
		return ch.ErrNotReady
	}
	state.mu.Lock()
	receipt, round, done, created, err := l.beginLocked(ctx, state, proposal)
	if err != nil {
		state.mu.Unlock()
		return err
	}
	if done {
		state.mu.Unlock()
		if receiver != nil {
			receiver.CompleteCommit(receipt, nil)
		} else {
			complete(receipt, nil)
		}
		return nil
	}
	authorityID := state.authority.ID
	voters := state.authority.Voters
	writeQuorum := state.authority.WriteQuorum
	var preacquired *durableRound
	if len(round.records) == 1 {
		preacquired = acquireDurableRound()
		preacquired.inlineRecord[0] = round.records[0]
		round.records = preacquired.inlineRecord[:1]
	}
	state.inflight = true
	state.mu.Unlock()
	err = startDurableRoundForCommit(preacquired, ctx, l, state, authorityID, voters, writeQuorum, round, created, complete, receiver)
	if err != nil {
		state.mu.Lock()
		state.inflight = false
		// A rejected start dispatched nothing, so a newly sealed range is unwritten.
		if created && state.pending != nil && state.pending.manifest.CommandID == proposal.CommandID {
			state.clearPendingLocked()
		}
		state.mu.Unlock()
		return err
	}
	return nil
}

// ResolvePending synchronously re-drives any ambiguous pending proposal retained
// under expected so the sequencer can unblock newer proposals once storage or
// quorum recovers. It returns resolved=false, err=nil when nothing is pending.
func (l *quorumLog) ResolvePending(ctx context.Context, key ch.ChannelKey, expected AuthorityID) (Receipt, bool, error) {
	if l == nil || ctx == nil || key == "" || expected == (AuthorityID{}) {
		return Receipt{}, false, ch.ErrInvalidConfig
	}
	if err := ctx.Err(); err != nil {
		return Receipt{}, false, err
	}
	state := l.existingChannel(key)
	if state == nil {
		return Receipt{}, false, ch.ErrNotReady
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if !state.ready {
		return Receipt{}, false, ch.ErrNotReady
	}
	if expected != state.authority.ID {
		return Receipt{}, false, ch.ErrStaleMeta
	}
	if state.authority.WriteFence.Set() {
		return Receipt{}, false, ch.ErrWriteFenced
	}
	if state.inflight {
		return Receipt{}, false, ch.ErrBackpressured
	}
	if state.pending == nil {
		return Receipt{}, false, nil
	}
	receipt, err := l.retryPending(ctx, state, *state.pending)
	if err != nil {
		return Receipt{}, false, err
	}
	return receipt, true, nil
}

// SubmitResolvePendingReceiver starts an asynchronous durability round for any
// retained ambiguous pending proposal under expected. When nothing is pending it
// returns (false, nil) without invoking receiver.
func (l *quorumLog) SubmitResolvePendingReceiver(ctx context.Context, key ch.ChannelKey, expected AuthorityID, receiver CommitReceiver) (bool, error) {
	if l == nil || ctx == nil || key == "" || expected == (AuthorityID{}) || receiver == nil {
		return false, ch.ErrInvalidConfig
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	state := l.existingChannel(key)
	if state == nil {
		return false, ch.ErrNotReady
	}
	state.mu.Lock()
	if !state.ready {
		state.mu.Unlock()
		return false, ch.ErrNotReady
	}
	if expected != state.authority.ID {
		state.mu.Unlock()
		return false, ch.ErrStaleMeta
	}
	if state.authority.WriteFence.Set() {
		state.mu.Unlock()
		return false, ch.ErrWriteFenced
	}
	if state.inflight {
		state.mu.Unlock()
		return false, ch.ErrBackpressured
	}
	if state.pending == nil {
		state.mu.Unlock()
		return false, nil
	}
	round := *state.pending
	authorityID := state.authority.ID
	voters := state.authority.Voters
	writeQuorum := state.authority.WriteQuorum
	var preacquired *durableRound
	if len(round.records) == 1 {
		preacquired = acquireDurableRound()
		preacquired.inlineRecord[0] = round.records[0]
		round.records = preacquired.inlineRecord[:1]
	}
	state.inflight = true
	state.mu.Unlock()
	if err := startDurableRoundForCommit(preacquired, ctx, l, state, authorityID, voters, writeQuorum, round, false, nil, receiver); err != nil {
		state.mu.Lock()
		state.inflight = false
		state.mu.Unlock()
		return false, err
	}
	return true, nil
}

func (l *quorumLog) reconcileCommandConflict(ctx context.Context, state *quorumChannel, proposal Proposal) (Receipt, error) {
	// Follower catch-up can advance a resumed former leader's durable replica
	// before its cached routing and sequencer receive the new metadata. Only a
	// validated newer durable authority proves that this is a stale owner.
	if l.durableAuthorityAdvanced(ctx, state) {
		state.ready = false
		return Receipt{}, ch.ErrStaleMeta
	}
	manifest, found, err := l.loadCommittedManifest(ctx, state, proposal.CommandID)
	if err != nil {
		return Receipt{}, err
	}
	if !found || !sameProposalContent(manifest, proposal.Records, proposal.MQTTSourceActivation, proposal.MQTTReplayAnchor, proposal.MQTTReplayRetirement) {
		return Receipt{}, ch.ErrLogConflict
	}
	l.remember(state, manifest)
	return receiptForManifest(state.authority.ID, manifest), nil
}

// durableAuthorityAdvanced performs one bounded frontier read on the conflict
// path. Missing, malformed, or same-authority evidence cannot reclassify a
// command conflict or authorize a retry as a different leader.
func (l *quorumLog) durableAuthorityAdvanced(ctx context.Context, state *quorumChannel) bool {
	loaded, err := l.cfg.Store.Load(ctx, LoadBatch{Items: []LoadRequest{{
		ChannelKey: state.authority.Key, ChannelID: state.authority.ChannelID,
	}}})
	if err != nil || len(loaded.Items) != 1 || loaded.Items[0].Err != nil {
		return false
	}
	frontier := loaded.Items[0].State
	if !validReplicaState(frontier) || frontier.LEO == 0 {
		return false
	}
	tail := frontier.TailIdentity
	return compareAuthorityID(AuthorityID{
		ChannelEpoch: tail.ChannelEpoch, LeaderTerm: tail.LeaderTerm, FenceVersion: tail.FenceVersion,
	}, state.authority.ID) > 0
}

func (l *quorumLog) loadCommittedManifest(ctx context.Context, state *quorumChannel, command ch.CommandID) (ch.ProposalManifest, bool, error) {
	results := l.commands.LookupCommands(ctx, []CommandLookup{{
		ChannelKey: state.authority.Key, ChannelID: state.authority.ChannelID, CommandID: command,
		MaxRecords: l.cfg.MaxProposalRecords, MaxBytes: l.cfg.MaxProposalBytes,
	}})
	if len(results) != 1 {
		return ch.ProposalManifest{}, false, ch.ErrLogConflict
	}
	result := results[0]
	if result.Err != nil {
		return ch.ProposalManifest{}, false, result.Err
	}
	if !result.Found {
		return ch.ProposalManifest{}, false, nil
	}
	manifest := result.Manifest
	if !manifest.StructurallyValid() || manifest.CommandID != command || manifest.LastOffset > state.hw ||
		manifest.ChannelEpoch != state.authority.ID.ChannelEpoch || manifest.LeaderTerm != state.authority.ID.LeaderTerm ||
		manifest.FenceVersion != state.authority.ID.FenceVersion {
		return ch.ProposalManifest{}, false, ch.ErrLogConflict
	}
	if !ch.VerifyProposalManifest(manifest, result.Records) {
		return ch.ProposalManifest{}, false, ch.ErrLogConflict
	}
	return manifest, true, nil
}

// retryPending resumes exact MQTT control admission while its caller owns state.mu.
// An asynchronous round owns the sequencer until its terminal callback joins.
func (l *quorumLog) retryPending(ctx context.Context, state *quorumChannel, round durableProposal) (Receipt, error) {
	if err := ctx.Err(); err != nil {
		return Receipt{}, err
	}
	if state.inflight {
		return Receipt{}, ch.ErrBackpressured
	}
	result, err := runDurableRoundWithProgress(ctx, l.cfg.Local, state.authority.Voters, state.authority.WriteQuorum, round, l.cfg.Durability, &state.progress, state.authority.ID)
	return l.resolveRoundLocked(ctx, state, round, result, err, false)
}

func (l *quorumLog) finishCommit(state *quorumChannel, proposal durableProposal, result durableRoundResult) (Receipt, error) {
	if !result.localDurable || result.durableVotes < state.authority.WriteQuorum || !result.outcome.Durable() {
		return Receipt{}, errDurableQuorumUnavailable
	}
	tail := proposal.tailIdentity
	if tail.Digest != proposal.manifest.Digest || tail.Index != proposal.last || tail.Index == 0 {
		var ok bool
		_, tail, ok = ch.SealProposalManifestTail(proposal.manifest, proposal.records)
		if !ok {
			return Receipt{}, ch.ErrLogConflict
		}
	}
	state.frontier = ReplicaState{
		LEO: proposal.last, Committed: proposal.committed,
		Manifest: proposal.manifest, TailIdentity: tail,
	}
	state.hw = proposal.last
	state.clearPendingLocked()
	l.remember(state, proposal.manifest)
	l.scheduleLearners(state, proposal.first)
	return receiptForManifest(state.authority.ID, proposal.manifest), nil
}

func receiptForManifest(authority AuthorityID, manifest ch.ProposalManifest) Receipt {
	return Receipt{
		Authority: authority, CommandID: manifest.CommandID,
		First: manifest.BaseOffset + 1, Last: manifest.LastOffset, HW: manifest.LastOffset,
	}
}

func growRetainedRing(state *quorumChannel, maxRetained int) {
	if len(state.retainedRing) < cap(state.retainedRing) {
		return
	}
	curCap := cap(state.retainedRing)
	var nextCap int
	switch {
	case curCap == 0:
		nextCap = initialRetainedRingCap
	case curCap < 16:
		nextCap = 16
	case curCap < 64:
		nextCap = 64
	default:
		nextCap = curCap * 2
	}
	if nextCap > maxRetained {
		nextCap = maxRetained
	}
	grown := make([]ch.ProposalManifest, len(state.retainedRing), nextCap)
	copy(grown, state.retainedRing)
	state.retainedRing = grown
}

func (l *quorumLog) remember(state *quorumChannel, manifest ch.ProposalManifest) {
	command := manifest.CommandID
	if state.retainedIndex != nil {
		if slot, exists := state.retainedIndexLookup(command); exists {
			state.retainedRing[slot] = manifest
			return
		}
		if len(state.retainedRing) < l.cfg.MaxRetainedCommands {
			growRetainedRing(state, l.cfg.MaxRetainedCommands)
			slot := len(state.retainedRing)
			state.retainedRing = append(state.retainedRing, manifest)
			state.retainedIndexInsertNew(command, slot)
			return
		}
		slot := state.retainedHead
		state.retainedIndexDeleteSlot(state.retainedRing[slot].CommandID, slot)
		state.retainedRing[slot] = manifest
		state.retainedIndexInsertNew(command, slot)
		state.retainedHead++
		if state.retainedHead == len(state.retainedRing) {
			state.retainedHead = 0
		}
		return
	}

	for i := range state.retainedRing {
		if state.retainedRing[i].CommandID == command {
			state.retainedRing[i] = manifest
			return
		}
	}
	if len(state.retainedRing) < l.cfg.MaxRetainedCommands {
		if len(state.retainedRing) >= retainedLinearScanThreshold {
			state.retainedIndex = make([]int32, retainedIndexTableLen(l.cfg.MaxRetainedCommands))
			for i := range state.retainedRing {
				state.retainedIndexInsertNew(state.retainedRing[i].CommandID, i)
			}
			growRetainedRing(state, l.cfg.MaxRetainedCommands)
			slot := len(state.retainedRing)
			state.retainedRing = append(state.retainedRing, manifest)
			state.retainedIndexInsertNew(command, slot)
			return
		}
		growRetainedRing(state, l.cfg.MaxRetainedCommands)
		state.retainedRing = append(state.retainedRing, manifest)
		return
	}
	slot := state.retainedHead
	state.retainedRing[slot] = manifest
	state.retainedHead++
	if state.retainedHead == len(state.retainedRing) {
		state.retainedHead = 0
	}
}

func (l *quorumLog) channel(key ch.ChannelKey, id ch.ChannelID) (*quorumChannel, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if state := l.channels[key]; state != nil {
		if state.id != id {
			return nil, ch.ErrLogConflict
		}
		return state, nil
	}
	if len(l.channels) >= l.cfg.MaxChannels {
		return nil, ch.ErrTooManyChannels
	}
	state := &quorumChannel{id: id}
	l.channels[key] = state
	return state, nil
}

func (l *quorumLog) existingChannel(key ch.ChannelKey) *quorumChannel {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.channels[key]
}

func sealAppendProposal(
	authority Authority,
	frontier ReplicaState,
	hw uint64,
	command ch.CommandID,
	records []ch.Record,
	payloadsImmutable bool,
	serverAllocatedMessageIDs bool,
	sourceActivation bool,
	replayAnchor bool,
	replayRetirement bool,
	singleDst *[1]ch.Record,
) (durableProposal, error) {
	if frontier.LEO == ^uint64(0) || uint64(len(records)) > ^uint64(0)-frontier.LEO {
		return durableProposal{}, ch.ErrInvalidConfig
	}
	var frozen []ch.Record
	if payloadsImmutable && len(records) == 1 && singleDst != nil {
		singleDst[0] = records[0]
		frozen = singleDst[:1]
	} else {
		frozen = immutableProposalRecords(records, payloadsImmutable)
	}
	version := ch.ProposalVersionForRecords(frozen)
	if sourceActivation {
		version = quorumlog.MQTTSourceProposalManifestVersion
	}
	if replayAnchor {
		version = quorumlog.MQTTReplayAnchorProposalManifestVersion
	}
	if replayRetirement {
		version = quorumlog.MQTTReplayRetirementProposalManifestVersion
	}
	manifest, tailIdentity, ok := ch.SealProposalManifestTail(ch.ProposalManifest{
		Version:      version,
		ChannelEpoch: authority.ID.ChannelEpoch, LeaderTerm: authority.ID.LeaderTerm, FenceVersion: authority.ID.FenceVersion,
		CommandID: command, BaseOffset: frontier.LEO, LastOffset: frontier.LEO + uint64(len(frozen)),
		PreviousTerm: frontier.TailIdentity.LeaderTerm, PreviousIndex: frontier.LEO, PreviousDigest: frontier.TailIdentity.Digest,
	}, frozen)
	if !ok {
		return durableProposal{}, ch.ErrInvalidConfig
	}
	return durableProposal{
		first: frontier.LEO + 1, last: manifest.LastOffset,
		channelKey: authority.Key, channelID: authority.ChannelID, leader: authority.Leader,
		manifest: manifest, tailIdentity: tailIdentity, records: frozen, committed: hw,
		payloadsImmutable:         true,
		serverAllocatedMessageIDs: serverAllocatedMessageIDs,
	}, nil
}

func immutableProposalRecords(records []ch.Record, payloadsImmutable bool) []ch.Record {
	if !payloadsImmutable {
		return cloneRecords(records)
	}
	return append([]ch.Record(nil), records...)
}

func validProposalRecords(records []ch.Record, maxBytes int) bool {
	total := 0
	for _, record := range records {
		if record.ID == 0 || record.Epoch == 0 || record.ServerTimestampMS <= 0 || record.SizeBytes != len(record.Payload)+len(record.PublicationMetadata) {
			return false
		}
		if len(record.PublicationMetadata) != 0 {
			if _, _, _, err := publication.ValidateExpiry(record.PublicationMetadata, record.ServerTimestampMS); err != nil {
				return false
			}
		}
		item := 96 + len(record.FromUID) + len(record.ClientMsgNo) + len(record.Payload) + len(record.PublicationMetadata)
		if item > maxBytes-total {
			return false
		}
		total += item
	}
	return total <= maxBytes
}

func sameProposalContent(retained ch.ProposalManifest, records []ch.Record, activation, anchor, retirement bool) bool {
	if (retained.Version == quorumlog.MQTTReplayRetirementProposalManifestVersion) != retirement {
		return false
	}
	if (retained.Version == quorumlog.MQTTReplayAnchorProposalManifestVersion) != anchor {
		return false
	}
	if (retained.Version == quorumlog.MQTTSourceProposalManifestVersion) != activation {
		return false
	}
	if retained.LastOffset < retained.BaseOffset ||
		uint64(len(records)) != retained.LastOffset-retained.BaseOffset {
		return false
	}
	return ch.VerifyProposalManifest(retained, records)
}

func cloneRecords(records []ch.Record) []ch.Record {
	cloned := append([]ch.Record(nil), records...)
	for index := range cloned {
		cloned[index].Payload = append([]byte(nil), cloned[index].Payload...)
		cloned[index].PublicationMetadata = append([]byte(nil), cloned[index].PublicationMetadata...)
	}
	return cloned
}

func cloneAuthority(authority Authority) Authority {
	authority.Voters = append([]ch.NodeID(nil), authority.Voters...)
	authority.Learners = append([]ch.NodeID(nil), authority.Learners...)
	return authority
}

func sameAuthority(left, right Authority) bool {
	return left.Key == right.Key && left.ChannelID == right.ChannelID && left.ID == right.ID && left.Leader == right.Leader &&
		left.WriteQuorum == right.WriteQuorum && left.WriteFence == right.WriteFence && slices.Equal(left.Voters, right.Voters) && slices.Equal(left.Learners, right.Learners)
}

func compareAuthorityID(left, right AuthorityID) int {
	for _, pair := range [][2]uint64{
		{left.ChannelEpoch, right.ChannelEpoch},
		{left.LeaderTerm, right.LeaderTerm},
		{left.FenceVersion, right.FenceVersion},
	} {
		if pair[0] < pair[1] {
			return -1
		}
		if pair[0] > pair[1] {
			return 1
		}
	}
	return 0
}

func frontierUsesAuthority(frontier ReplicaState, authority AuthorityID) bool {
	return frontier.LEO > 0 && frontier.Manifest.ChannelEpoch == authority.ChannelEpoch &&
		frontier.Manifest.LeaderTerm == authority.LeaderTerm && frontier.Manifest.FenceVersion == authority.FenceVersion
}

// scheduleLearners transfers only quorum-proven progress to bounded background
// workers. Learners never participate in recovery selection or write quorum.
func (l *quorumLog) scheduleLearners(state *quorumChannel, from uint64) {
	sink, ok := l.cfg.RepairAuthorities.(followerRepairSink)
	if !ok || state.hw == 0 {
		return
	}
	for _, learner := range state.authority.Learners {
		sink.RecordFollowerRepair(followerRepair{
			channelKey: state.authority.Key, channelID: state.authority.ChannelID,
			leader: state.authority.Leader, follower: learner, manifest: state.frontier.Manifest,
			needFrom: from, committed: state.hw, writer: l.writerFor(state.authority.ID),
		})
	}
}
