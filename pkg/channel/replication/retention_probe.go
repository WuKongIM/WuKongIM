package replication

import (
	"context"
	"slices"
	"sort"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
)

const defaultRetentionTailVoterGrace = time.Second

// RetentionProbeResult summarizes read-only durable and committed ISR progress
// inspected via PeerExchange probes without mutating logs or granting quorum.
type RetentionProbeResult struct {
	// HW is the quorum-certified (or cold quorum-tail) committed frontier.
	HW uint64
	// LocalLEO is the local replica's observed durable end offset.
	LocalLEO uint64
	// LocalCheckpointHW is the local replica's persisted committed checkpoint.
	LocalCheckpointHW uint64
	// MinISRMatchOffset is the minimum verified durable offset across all ISR voters.
	MinISRMatchOffset uint64
	// MinISRCommittedOffset is the minimum verified checkpointed offset across all ISR voters.
	MinISRCommittedOffset uint64
	// NeedsRecovery reports that cold ISR tails diverged or could not prove a quorum-identical frontier.
	NeedsRecovery bool
	// NeedsFollowerCommitRefresh reports that at least one durable ISR voter still lags in Committed checkpoint.
	NeedsFollowerCommitRefresh bool
	// NeedsFollowerRepair reports that at least one ISR voter lacks durable bytes or is behind targetSeq.
	NeedsFollowerRepair bool
	// HasUnreachableVoter reports that at least one ISR voter did not respond before grace expiry.
	HasUnreachableVoter bool
}

// RetentionProber inspects durable and committed ISR progress for hot
// (installed) and cold (unloaded) durable-quorum Channels.
type RetentionProber interface {
	ProbeInstalledISRProgress(ctx context.Context, a Authority, targetSeq uint64, requireCommitted bool, scheduleRepair bool) (RetentionProbeResult, error)
	ProbeColdRetentionProgress(ctx context.Context, a Authority, targetSeq uint64) (RetentionProbeResult, error)
}

var _ RetentionProber = (*quorumLog)(nil)

func (l *quorumLog) retentionTailVoterGrace() time.Duration {
	grace := defaultRetentionTailVoterGrace
	if l != nil && l.cfg.RetentionTailVoterGrace > 0 {
		grace = l.cfg.RetentionTailVoterGrace
	}
	if l != nil && l.cfg.RecoveryTimeout > 0 && l.cfg.RecoveryTimeout < grace {
		return l.cfg.RecoveryTimeout
	}
	return grace
}

// ProbeInstalledISRProgress probes only ISR voters that lack sufficient
// durable (or committed when requireCommitted is true) proofs under the
// installed authority, optionally scheduling proposal-aligned repairs.
func (l *quorumLog) ProbeInstalledISRProgress(
	ctx context.Context,
	a Authority,
	targetSeq uint64,
	requireCommitted bool,
	scheduleRepair bool,
) (RetentionProbeResult, error) {
	if l == nil || ctx == nil || !validAuthority(a) || a.Leader != l.cfg.Local {
		return RetentionProbeResult{}, ch.ErrInvalidConfig
	}
	if err := ctx.Err(); err != nil {
		return RetentionProbeResult{}, err
	}
	state := l.existingChannel(a.Key)
	if state == nil {
		return RetentionProbeResult{}, ch.ErrNotReady
	}
	state.mu.Lock()
	if state.released || !state.ready {
		state.mu.Unlock()
		return RetentionProbeResult{}, ch.ErrNotReady
	}
	if !sameAuthority(state.authority, a) {
		state.mu.Unlock()
		return RetentionProbeResult{}, ch.ErrStaleMeta
	}
	hw := state.hw
	frontier := state.frontier
	voters := append([]ch.NodeID(nil), state.authority.Voters...)
	state.mu.Unlock()

	result := RetentionProbeResult{
		HW:                hw,
		LocalLEO:          frontier.LEO,
		LocalCheckpointHW: frontier.Committed,
	}
	probeIndex := targetSeq
	if probeIndex == 0 || probeIndex > hw {
		probeIndex = hw
	}
	if probeIndex == 0 {
		return result, nil
	}

	_, progressMap := state.progress.snapshotAll()
	var missing []ch.NodeID
	for _, voter := range voters {
		if voter == l.cfg.Local {
			continue
		}
		vp := progressMap[voter]
		if vp.Durable < probeIndex || (requireCommitted && vp.Committed < probeIndex) {
			missing = append(missing, voter)
		}
	}
	if len(missing) == 0 {
		result.MinISRMatchOffset, result.MinISRCommittedOffset = summarizeVoterProgress(voters, l.cfg.Local, frontier.LEO, frontier.Committed, progressMap)
		return result, nil
	}

	probeCtx, cancel := context.WithTimeout(ctx, l.cfg.RecoveryTimeout)
	defer cancel()

	localLoaded, err := loadRecoveryReplicaState(probeCtx, l.cfg.Store, a.Key, a.ChannelID, []uint64{probeIndex})
	if err != nil {
		return RetentionProbeResult{}, err
	}
	if localLoaded.State.LEO < probeIndex || len(localLoaded.Entries) != 1 || !localLoaded.Entries[0].Present {
		return RetentionProbeResult{}, ch.ErrLogConflict
	}
	localEntry := localLoaded.Entries[0].Identity
	result.LocalLEO = localLoaded.State.LEO
	result.LocalCheckpointHW = localLoaded.State.Committed

	alreadySatisfied := len(voters) - len(missing)
	neededForQuorum := max(0, min(len(missing), a.WriteQuorum-alreadySatisfied))
	reports, err := l.collectVoterProbesWithGrace(probeCtx, a, missing, []uint64{probeIndex}, neededForQuorum)
	if err != nil {
		return RetentionProbeResult{}, err
	}
	reportByVoter := make(map[ch.NodeID]ProbeResult, len(reports))
	for _, rep := range reports {
		reportByVoter[rep.Voter] = rep.Result
	}

	for _, voter := range missing {
		rep, ok := reportByVoter[voter]
		if !ok {
			result.HasUnreachableVoter = true
			result.NeedsFollowerRepair = true
			continue
		}
		if len(rep.Entries) == 1 && rep.Entries[0].Present && rep.Entries[0].Identity == localEntry {
			committed := min(rep.State.Committed, probeIndex)
			state.progress.record(a.ID, voter, probeIndex, committed)
			if rep.State.Committed < probeIndex {
				result.NeedsFollowerCommitRefresh = true
				if requireCommitted && scheduleRepair && l.cfg.RepairAuthorities != nil {
					l.scheduleAlignedRetentionRepair(probeCtx, a, voter, frontier, rep.State, hw)
				}
			}
			continue
		}
		if scheduleRepair && l.cfg.RepairAuthorities != nil {
			l.scheduleAlignedRetentionRepair(probeCtx, a, voter, frontier, rep.State, hw)
		}
		result.NeedsFollowerRepair = true
	}

	_, updated := state.progress.snapshotAll()
	result.MinISRMatchOffset, result.MinISRCommittedOffset = summarizeVoterProgress(voters, l.cfg.Local, result.LocalLEO, result.LocalCheckpointHW, updated)
	return result, nil
}

func (l *quorumLog) scheduleAlignedRetentionRepair(
	ctx context.Context,
	a Authority,
	voter ch.NodeID,
	frontier ReplicaState,
	followerState ReplicaState,
	hw uint64,
) {
	if !frontier.Manifest.StructurallyValid() || frontier.Manifest.LastOffset == 0 {
		return
	}
	var needFrom uint64
	switch {
	case followerState.LEO == 0:
		needFrom = 1
	case followerState.LEO < frontier.Manifest.BaseOffset:
		loaded, err := loadRecoveryReplicaState(ctx, l.cfg.Store, a.Key, a.ChannelID, []uint64{followerState.LEO})
		if err != nil || len(loaded.Entries) != 1 || !loaded.Entries[0].Present || loaded.Entries[0].Identity != followerState.TailIdentity {
			return
		}
		needFrom = followerState.LEO + 1
	case followerState.LEO == frontier.Manifest.BaseOffset:
		if frontier.Manifest.BaseOffset > 0 {
			loaded, err := loadRecoveryReplicaState(ctx, l.cfg.Store, a.Key, a.ChannelID, []uint64{frontier.Manifest.BaseOffset})
			if err != nil || len(loaded.Entries) != 1 || !loaded.Entries[0].Present || loaded.Entries[0].Identity != followerState.TailIdentity {
				return
			}
		}
		needFrom = frontier.Manifest.BaseOffset + 1
	case followerState.LEO == frontier.Manifest.LastOffset && followerState.TailIdentity == frontier.TailIdentity:
		needFrom = frontier.Manifest.BaseOffset + 1
	default:
		// Divergent or longer tail than installed frontier; avoid append-only ErrConflict loops.
		return
	}
	if sink, ok := l.cfg.RepairAuthorities.(followerRepairSink); ok {
		sink.RecordFollowerRepair(followerRepair{
			channelKey: a.Key,
			channelID:  a.ChannelID,
			leader:     a.Leader,
			follower:   voter,
			manifest:   frontier.Manifest,
			needFrom:   needFrom,
			committed:  hw,
			writer:     l.writerFor(a.ID),
		})
	}
}

// ProbeColdRetentionProgress inspects cold ISR watermarks without creating any
// resident quorumChannel or mutating peer promises.
func (l *quorumLog) ProbeColdRetentionProgress(ctx context.Context, a Authority, targetSeq uint64) (RetentionProbeResult, error) {
	if l == nil || ctx == nil || !validAuthority(a) || a.Leader != l.cfg.Local {
		return RetentionProbeResult{}, ch.ErrInvalidConfig
	}
	if _, err := validateRecoveryTopology(a.Voters, a.WriteQuorum); err != nil {
		return RetentionProbeResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return RetentionProbeResult{}, err
	}

	probeCtx, cancel := context.WithTimeout(ctx, l.cfg.RecoveryTimeout)
	defer cancel()

	// Step 1: inspect local frontier at zero network cost to build Round 1 indexes.
	localInit, err := loadRecoveryReplicaState(probeCtx, l.cfg.Store, a.Key, a.ChannelID, nil)
	if err != nil {
		return RetentionProbeResult{}, err
	}
	initialIndexes := buildColdProbeIndexes(localInit.State.LEO, localInit.State.Committed, targetSeq)
	localRound1 := localInit
	if len(initialIndexes) > 0 {
		localRound1, err = loadRecoveryReplicaState(probeCtx, l.cfg.Store, a.Key, a.ChannelID, initialIndexes)
		if err != nil {
			return RetentionProbeResult{}, err
		}
	}

	remoteVoters := make([]ch.NodeID, 0, len(a.Voters))
	for _, v := range a.Voters {
		if v != l.cfg.Local {
			remoteVoters = append(remoteVoters, v)
		}
	}
	remoteQuorum := a.WriteQuorum - 1
	if remoteQuorum < 0 {
		remoteQuorum = 0
	}
	remoteReports, err := l.collectVoterProbesWithGrace(probeCtx, a, remoteVoters, initialIndexes, remoteQuorum)
	if err != nil {
		return RetentionProbeResult{}, err
	}

	round1Reports := make([]recoveryProbeReport, 0, len(a.Voters))
	round1Reports = append(round1Reports, recoveryProbeReport{
		Voter: l.cfg.Local,
		Result: ProbeResult{
			State:   localRound1.State,
			Entries: localRound1.Entries,
		},
	})
	round1Reports = append(round1Reports, remoteReports...)
	if len(round1Reports) < a.WriteQuorum {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return RetentionProbeResult{}, ctxErr
		}
		return RetentionProbeResult{}, ch.ErrNotReady
	}

	quorumLEO, certifiedCommitted, err := computeQuorumFrontiers(round1Reports, a.WriteQuorum)
	if err != nil {
		return RetentionProbeResult{}, err
	}
	if quorumLEO == 0 {
		return RetentionProbeResult{
			HW:                0,
			LocalLEO:          localRound1.State.LEO,
			LocalCheckpointHW: localRound1.State.Committed,
		}, nil
	}

	activeReports := round1Reports
	activeIndexes := initialIndexes
	if !hasAllRequiredIndexes(initialIndexes, quorumLEO, certifiedCommitted, targetSeq) {
		neededIndexes := buildColdProbeIndexes(quorumLEO, certifiedCommitted, targetSeq)
		if !slices.Equal(neededIndexes, initialIndexes) {
			round2Remote, err := l.collectVoterProbesWithGrace(probeCtx, a, remoteVoters, neededIndexes, remoteQuorum)
			if err != nil {
				return RetentionProbeResult{}, err
			}
			localRound2, err := loadRecoveryReplicaState(probeCtx, l.cfg.Store, a.Key, a.ChannelID, neededIndexes)
			if err != nil {
				return RetentionProbeResult{}, err
			}
			round2Reports := make([]recoveryProbeReport, 0, len(a.Voters))
			round2Reports = append(round2Reports, recoveryProbeReport{
				Voter:  l.cfg.Local,
				Result: ProbeResult{State: localRound2.State, Entries: localRound2.Entries},
			})
			round2Reports = append(round2Reports, round2Remote...)
			if len(round2Reports) < a.WriteQuorum {
				if ctxErr := ctx.Err(); ctxErr != nil {
					return RetentionProbeResult{}, ctxErr
				}
				return RetentionProbeResult{}, ch.ErrNotReady
			}
			qLEO2, cert2, err := computeQuorumFrontiers(round2Reports, a.WriteQuorum)
			if err != nil {
				return RetentionProbeResult{}, err
			}
			if hasAllRequiredIndexes(neededIndexes, qLEO2, cert2, targetSeq) {
				quorumLEO = qLEO2
				certifiedCommitted = cert2
			}
			activeReports = round2Reports
			activeIndexes = neededIndexes
		}
	}

	byIndex := indexPositions(activeIndexes)
	localLatest := localRound1.State
	for _, rep := range activeReports {
		if rep.Voter == l.cfg.Local {
			localLatest = rep.Result.State
			break
		}
	}
	quorumTailPos, ok := byIndex[quorumLEO]
	if !ok {
		return RetentionProbeResult{}, ch.ErrNotReady
	}
	quorumTailID, ok := quorumIdentityAt(activeReports, quorumTailPos, quorumLEO, a.WriteQuorum)
	if !ok {
		return RetentionProbeResult{
			HW:                certifiedCommitted,
			LocalLEO:          localLatest.LEO,
			LocalCheckpointHW: localLatest.Committed,
			NeedsRecovery:     true,
		}, nil
	}
	if certifiedCommitted > 0 {
		certPos, ok := byIndex[certifiedCommitted]
		if !ok {
			return RetentionProbeResult{}, ch.ErrNotReady
		}
		if _, ok := quorumCommittedIdentityAt(activeReports, certPos, certifiedCommitted, a.WriteQuorum); !ok {
			return RetentionProbeResult{
				HW:                certifiedCommitted,
				LocalLEO:          localLatest.LEO,
				LocalCheckpointHW: localLatest.Committed,
				NeedsRecovery:     true,
			}, nil
		}
	}

	evalTarget := quorumLEO
	if targetSeq > 0 && targetSeq < evalTarget {
		evalTarget = targetSeq
	}

	reportByVoter := make(map[ch.NodeID]recoveryProbeReport, len(activeReports))
	for _, rep := range activeReports {
		reportByVoter[rep.Voter] = rep
	}
	supporters := make(map[ch.NodeID]struct{}, len(activeReports))
	var supporterIDs []ch.NodeID
	var laggingIndexes []uint64
	for _, v := range a.Voters {
		rep, ok := reportByVoter[v]
		if !ok {
			continue
		}
		if quorumTailPos < len(rep.Result.Entries) && rep.Result.Entries[quorumTailPos].Present &&
			rep.Result.Entries[quorumTailPos].Identity == quorumTailID {
			supporters[v] = struct{}{}
			supporterIDs = append(supporterIDs, v)
			continue
		}
		if rep.Result.State.LEO > 0 && rep.Result.State.LEO < quorumLEO {
			laggingIndexes = append(laggingIndexes, rep.Result.State.LEO)
		}
	}

	laggingIDs, err := l.resolveLaggingIdentities(probeCtx, a, supporters, supporterIDs, laggingIndexes)
	if err != nil {
		return RetentionProbeResult{}, err
	}

	progressMap := make(map[ch.NodeID]VoterProgress, len(a.Voters))
	res := RetentionProbeResult{
		HW:                quorumLEO,
		LocalLEO:          localLatest.LEO,
		LocalCheckpointHW: localLatest.Committed,
	}
	for _, v := range a.Voters {
		rep, ok := reportByVoter[v]
		if !ok {
			res.HasUnreachableVoter = true
			res.NeedsFollowerRepair = true
			continue
		}
		var durable uint64
		if _, isSupporter := supporters[v]; isSupporter {
			durable = quorumLEO
		} else if rep.Result.State.LEO > 0 && rep.Result.State.LEO < quorumLEO {
			if id, matchOK := laggingIDs[rep.Result.State.LEO]; matchOK && id == rep.Result.State.TailIdentity {
				durable = rep.Result.State.LEO
			}
		}
		committed := min(rep.Result.State.Committed, durable)
		progressMap[v] = VoterProgress{Durable: durable, Committed: committed}
		if durable < evalTarget {
			res.NeedsFollowerRepair = true
		} else if v != a.Leader && committed < evalTarget {
			res.NeedsFollowerCommitRefresh = true
		}
	}
	res.MinISRMatchOffset, res.MinISRCommittedOffset = summarizeAllVoterProgress(a.Voters, progressMap)
	return res, nil
}

func (l *quorumLog) resolveLaggingIdentities(
	ctx context.Context,
	a Authority,
	supporters map[ch.NodeID]struct{},
	supporterIDs []ch.NodeID,
	rawLagging []uint64,
) (map[uint64]ch.EntryIdentity, error) {
	if len(rawLagging) == 0 {
		return nil, nil
	}
	unique := uniqueSortedUint64s(rawLagging...)
	out := make(map[uint64]ch.EntryIdentity, len(unique))
	if _, localIsSupporter := supporters[l.cfg.Local]; localIsSupporter {
		loaded, err := loadRecoveryReplicaState(ctx, l.cfg.Store, a.Key, a.ChannelID, unique)
		if err != nil {
			return nil, err
		}
		for _, entry := range loaded.Entries {
			if entry.Present {
				out[entry.Index] = entry.Identity
			}
		}
		return out, nil
	}
	reports, err := l.collectVoterProbesWithGrace(ctx, a, supporterIDs, unique, min(a.WriteQuorum, len(supporterIDs)))
	if err != nil {
		return nil, err
	}
	quorum := min(a.WriteQuorum, len(reports))
	for pos, idx := range unique {
		if qid, qok := quorumIdentityAt(reports, pos, idx, quorum); qok {
			out[idx] = qid
		}
	}
	return out, nil
}

func (l *quorumLog) collectVoterProbesWithGrace(
	ctx context.Context,
	a Authority,
	voters []ch.NodeID,
	indexes []uint64,
	waitQuorum int,
) ([]recoveryProbeReport, error) {
	if len(voters) == 0 {
		return nil, nil
	}
	completions := make(chan recoveryProbeCompletion, len(voters))
	for _, voter := range voters {
		voter := voter
		query := recoveryProbeQuery{
			ChannelKey: a.Key,
			ChannelID:  a.ChannelID,
			Leader:     a.Leader,
			Voter:      voter,
			Indexes:    append([]uint64(nil), indexes...),
		}
		complete := func(result ProbeResult, err error) {
			completions <- recoveryProbeCompletion{voter: voter, result: result, err: err}
		}
		if err := l.cfg.Recovery.submitRecoveryProbe(ctx, query, complete); err != nil {
			completions <- recoveryProbeCompletion{voter: voter, err: err}
		}
	}

	reports := make([]recoveryProbeReport, 0, len(voters))
	var graceTimer *time.Timer
	var graceCh <-chan time.Time
	defer func() {
		if graceTimer != nil {
			graceTimer.Stop()
		}
	}()
	startGrace := func() {
		if graceTimer == nil {
			graceTimer = time.NewTimer(l.retentionTailVoterGrace())
			graceCh = graceTimer.C
		}
	}
	if len(reports) >= waitQuorum {
		startGrace()
	}

	for pending := len(voters); pending > 0; pending-- {
		var completion recoveryProbeCompletion
		select {
		case <-ctx.Done():
			return reports, nil
		case <-graceCh:
			return reports, nil
		case completion = <-completions:
		}
		if completion.err != nil {
			continue
		}
		if !validRecoveryProbeResult(completion.result) || !sameRecoveryProbeIndexes(indexes, completion.result.Entries) {
			return nil, ch.ErrLogConflict
		}
		reports = append(reports, recoveryProbeReport{Voter: completion.voter, Result: completion.result})
		if len(reports) >= waitQuorum {
			startGrace()
		}
	}
	return reports, nil
}

func computeQuorumFrontiers(reports []recoveryProbeReport, quorum int) (uint64, uint64, error) {
	leos := make([]uint64, 0, len(reports))
	committeds := make([]uint64, 0, len(reports))
	for _, rep := range reports {
		leos = append(leos, rep.Result.State.LEO)
		committeds = append(committeds, rep.Result.State.Committed)
	}
	quorumLEO := quorumFrontier(leos, quorum)
	certifiedCommitted := quorumFrontier(committeds, quorum)
	if certifiedCommitted > quorumLEO {
		return 0, 0, ch.ErrLogConflict
	}
	return quorumLEO, certifiedCommitted, nil
}

func buildColdProbeIndexes(leo, committed, targetSeq uint64) []uint64 {
	var raw []uint64
	if targetSeq > 0 && targetSeq < leo {
		raw = append(raw, targetSeq)
	}
	if committed > 0 && committed < leo {
		raw = append(raw, committed)
	}
	if leo > 0 {
		raw = append(raw, leo)
	}
	return uniqueSortedUint64s(raw...)
}

func hasAllRequiredIndexes(indexes []uint64, quorumLEO, certifiedCommitted, targetSeq uint64) bool {
	has := func(v uint64) bool {
		if v == 0 {
			return true
		}
		return slices.Contains(indexes, v)
	}
	target := targetSeq
	if target > quorumLEO {
		target = quorumLEO
	}
	return has(quorumLEO) && has(certifiedCommitted) && has(target)
}

func indexPositions(indexes []uint64) map[uint64]int {
	pos := make(map[uint64]int, len(indexes))
	for i, v := range indexes {
		pos[v] = i
	}
	return pos
}

func uniqueSortedUint64s(values ...uint64) []uint64 {
	if len(values) == 0 {
		return nil
	}
	out := make([]uint64, 0, len(values))
	for _, v := range values {
		if v == 0 || slices.Contains(out, v) {
			continue
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func summarizeVoterProgress(
	voters []ch.NodeID,
	local ch.NodeID,
	localLEO uint64,
	localCommitted uint64,
	progressMap map[ch.NodeID]VoterProgress,
) (minDurable uint64, minCommitted uint64) {
	if len(voters) == 0 {
		return 0, 0
	}
	for i, voter := range voters {
		var d, c uint64
		if voter == local {
			d = localLEO
			c = min(localCommitted, localLEO)
		} else if vp, ok := progressMap[voter]; ok {
			d = vp.Durable
			c = min(vp.Committed, vp.Durable)
		}
		if i == 0 || d < minDurable {
			minDurable = d
		}
		if i == 0 || c < minCommitted {
			minCommitted = c
		}
	}
	return minDurable, minCommitted
}

func summarizeAllVoterProgress(voters []ch.NodeID, progressMap map[ch.NodeID]VoterProgress) (minDurable, minCommitted uint64) {
	if len(voters) == 0 {
		return 0, 0
	}
	for i, voter := range voters {
		vp := progressMap[voter]
		if i == 0 || vp.Durable < minDurable {
			minDurable = vp.Durable
		}
		if i == 0 || vp.Committed < minCommitted {
			minCommitted = vp.Committed
		}
	}
	return minDurable, minCommitted
}
