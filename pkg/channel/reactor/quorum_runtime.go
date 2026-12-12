package reactor

import (
	"context"
	"errors"
	"slices"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/machine"
	"github.com/WuKongIM/WuKongIM/pkg/channel/replication"
	"github.com/WuKongIM/WuKongIM/pkg/channel/worker"
)

func (r *Reactor) requiresQuorumInstall(state *machine.ChannelState) bool {
	return r != nil && r.cfg.QuorumLog != nil && state != nil && state.Role == ch.RoleLeader &&
		(state.Status == ch.StatusActive || state.Status == ch.StatusCreating)
}

// quorumInstallRequired reports whether a loaded state must prove recovery
// and a current-authority barrier before append admission can open.
func (r *Reactor) quorumInstallRequired(rc *runtimeChannel) bool {
	return rc != nil && r.requiresQuorumInstall(rc.state)
}

func (r *Reactor) quorumMetaWouldFence(rc *runtimeChannel, meta ch.Meta) bool {
	if r == nil || r.cfg.QuorumLog == nil || rc == nil || rc.state == nil || meta.Leader != r.cfg.LocalNode {
		return false
	}
	authority, err := quorumAuthorityFromMeta(meta)
	if err != nil {
		return true
	}
	if rc.quorumInstall != nil {
		return !sameQuorumAuthority(rc.quorumInstall.authority, authority)
	}
	return rc.quorumAuthority.ID != (replication.AuthorityID{}) && !sameQuorumAuthority(rc.quorumAuthority, authority)
}

func quorumAuthorityFromMeta(meta ch.Meta) (replication.Authority, error) {
	if meta.Key == "" {
		meta.Key = ch.ChannelKeyForID(meta.ID)
	}
	if meta.Key == "" || meta.ID.ID == "" || meta.Epoch == 0 || meta.LeaderEpoch == 0 ||
		meta.RouteGeneration == 0 || meta.Leader == 0 || meta.MinISR <= 0 || meta.MinISR > len(meta.ISR) {
		return replication.Authority{}, ch.ErrInvalidConfig
	}
	leaderVoter := false
	seen := make(map[ch.NodeID]struct{}, len(meta.ISR))
	for _, voter := range meta.ISR {
		if voter == 0 {
			return replication.Authority{}, ch.ErrInvalidConfig
		}
		if _, exists := seen[voter]; exists {
			return replication.Authority{}, ch.ErrInvalidConfig
		}
		seen[voter] = struct{}{}
		leaderVoter = leaderVoter || voter == meta.Leader
	}
	if !leaderVoter {
		return replication.Authority{}, ch.ErrInvalidConfig
	}
	var learners []ch.NodeID
	for _, replica := range meta.Replicas {
		if !slices.Contains(meta.ISR, replica) {
			learners = append(learners, replica)
		}
	}
	return replication.Authority{
		Learners: learners,
		Key:      meta.Key, ChannelID: meta.ID,
		ID:     replication.AuthorityID{ChannelEpoch: meta.Epoch, LeaderTerm: meta.LeaderEpoch, FenceVersion: meta.RouteGeneration},
		Leader: meta.Leader, Voters: append([]ch.NodeID(nil), meta.ISR...), WriteQuorum: meta.MinISR, WriteFence: meta.WriteFence,
	}, nil
}

func sameQuorumAuthority(left, right replication.Authority) bool {
	return left.Key == right.Key && left.ChannelID == right.ChannelID && left.ID == right.ID &&
		left.Leader == right.Leader && left.WriteQuorum == right.WriteQuorum && left.WriteFence == right.WriteFence &&
		slices.Equal(left.Voters, right.Voters) && slices.Equal(left.Learners, right.Learners)
}

func (r *Reactor) startQuorumInstall(rc *runtimeChannel, meta ch.Meta, futures []*Future) error {
	if !r.quorumInstallRequired(rc) {
		return ch.ErrInvalidConfig
	}
	rc.quorumReadReady = false
	authority, err := quorumAuthorityFromMeta(meta)
	if err != nil {
		return err
	}
	if rc.quorumInstall != nil {
		if sameQuorumAuthority(rc.quorumInstall.authority, authority) {
			rc.quorumInstall.futures = append(rc.quorumInstall.futures, futures...)
			return nil
		}
		r.completeFutures(rc.quorumInstall.futures, ch.ErrStaleMeta)
		rc.quorumInstall = nil
	}
	if sameQuorumAuthority(rc.quorumAuthority, authority) {
		rc.quorumReadReady = true
		rc.state.CommitReady = !authority.WriteFence.Set()
		r.completeFutures(futures, nil)
		return nil
	}
	opID := r.nextOpID()
	fence := ch.Fence{
		ChannelKey: rc.state.Key, Generation: rc.state.Generation,
		Epoch: rc.state.Epoch, LeaderEpoch: rc.state.LeaderEpoch, OpID: opID,
	}
	rc.clearQuorumPendingState()
	rc.quorumInstall = &quorumInstallState{opID: opID, authority: authority, futures: append([]*Future(nil), futures...)}
	if err := r.submitQuorumInstall(context.Background(), fence, authority); err != nil {
		rc.quorumInstall = nil
		return err
	}
	return nil
}

func (r *Reactor) handleQuorumInstallResult(result worker.Result) {
	rc := r.channels[result.Fence.ChannelKey]
	if rc == nil || rc.state == nil || rc.quorumInstall == nil {
		return
	}
	pending := rc.quorumInstall
	if result.Fence.Generation != rc.state.Generation || result.Fence.Epoch != rc.state.Epoch ||
		result.Fence.LeaderEpoch != rc.state.LeaderEpoch || result.Fence.OpID != pending.opID {
		return
	}
	err := result.Err
	if err == nil {
		if result.QuorumInstall == nil || result.QuorumInstall.Installed.Authority != pending.authority.ID ||
			result.QuorumInstall.Installed.HW > result.QuorumInstall.Installed.LEO {
			err = ch.ErrLogConflict
		}
	}
	rc.quorumInstall = nil
	rc.clearQuorumPendingState()
	if err != nil {
		rc.state.CommitReady = false
		r.completeFutures(pending.futures, err)
		return
	}
	installed := result.QuorumInstall.Installed
	rc.quorumAuthority = pending.authority
	rc.quorumReadReady = true
	rc.state.LEO = installed.LEO
	rc.state.HW = installed.HW
	rc.state.CheckpointHW = max(rc.state.CheckpointHW, installed.HW)
	rc.state.Progress[r.cfg.LocalNode] = machine.ReplicaProgress{Match: installed.LEO}
	rc.state.CommitReady = !pending.authority.WriteFence.Set()
	rc.lifecycle.version = max(rc.lifecycle.version, installed.LEO)
	r.scheduleLifecycleFromState(rc, time.Now())
	r.completeFutures(pending.futures, nil)
}

const maxQuorumPendingRetryBackoff = 250 * time.Millisecond

func (r *Reactor) quorumSupportsResolvePending() bool {
	if r == nil || r.cfg.QuorumLog == nil {
		return false
	}
	_, ok := r.cfg.QuorumLog.(replication.PendingProposalResolver)
	return ok
}

func (rc *runtimeChannel) clearQuorumPendingState() {
	if rc == nil {
		return
	}
	rc.quorumPendingDirty = false
	rc.quorumPendingResolving = 0
	rc.quorumPendingRetryBackoff = 0
}

func (rc *runtimeChannel) nextQuorumPendingBackoff(base time.Duration) time.Duration {
	if base <= 0 {
		base = time.Millisecond
	}
	if rc.quorumPendingRetryBackoff <= 0 {
		rc.quorumPendingRetryBackoff = base
	} else {
		rc.quorumPendingRetryBackoff = min(rc.quorumPendingRetryBackoff*2, maxQuorumPendingRetryBackoff)
	}
	return rc.quorumPendingRetryBackoff
}

// tryStartQuorumResolvePending converges an ambiguous pending proposal retained
// in QuorumLog before popping newer appends, preventing permanent ErrBackpressured
// livelock after transient storage or peer timeouts.
func (r *Reactor) tryStartQuorumResolvePending(rc *runtimeChannel, now time.Time) {
	if r == nil || rc == nil || rc.state == nil || !rc.quorumPendingDirty || rc.quorumPendingResolving != 0 {
		return
	}
	if !r.quorumSupportsResolvePending() || rc.state.Role != ch.RoleLeader || rc.state.Status != ch.StatusActive ||
		!rc.quorumReadReady || !rc.state.CommitReady || rc.quorumInstall != nil || rc.quorumAuthority.ID == (replication.AuthorityID{}) {
		return
	}
	opID := r.nextOpID()
	fence := ch.Fence{
		ChannelKey: rc.state.Key, Generation: rc.state.Generation,
		Epoch: rc.state.Epoch, LeaderEpoch: rc.state.LeaderEpoch, OpID: opID,
	}
	rc.quorumPendingResolving = opID
	if err := r.submitQuorumResolvePending(context.Background(), fence, rc.quorumAuthority.ID); err != nil {
		rc.quorumPendingResolving = 0
		if errors.Is(err, ch.ErrBackpressured) {
			rc.appendStoreBlocked = true
			rc.appendRetryAt = now.Add(rc.nextQuorumPendingBackoff(r.cfg.AppendStoreRetryBackoff))
			return
		}
		if errors.Is(err, ch.ErrStaleMeta) || errors.Is(err, ch.ErrNotReady) {
			rc.quorumReadReady = false
			rc.state.CommitReady = false
			rc.quorumAuthority = replication.Authority{}
		}
		rc.clearQuorumPendingState()
		r.failPendingAppendWaiters(rc, err)
		return
	}
	rc.appendStoreBlocked = false
	rc.appendRetryAt = time.Time{}
}

func (r *Reactor) handleQuorumResolvePendingResult(result worker.Result) {
	rc, err := r.lookupLoadedChannel(result.Fence.ChannelKey)
	if err != nil || rc.quorumPendingResolving == 0 {
		return
	}
	if result.Fence.Generation != rc.state.Generation || result.Fence.Epoch != rc.state.Epoch ||
		result.Fence.LeaderEpoch != rc.state.LeaderEpoch || result.Fence.OpID != rc.quorumPendingResolving {
		return
	}
	rc.quorumPendingResolving = 0
	now := time.Now()
	if result.Err != nil {
		if errors.Is(result.Err, ch.ErrStaleMeta) || errors.Is(result.Err, ch.ErrNotReady) ||
			errors.Is(result.Err, ch.ErrWriteFenced) || errors.Is(result.Err, ch.ErrLogConflict) {
			if errors.Is(result.Err, ch.ErrStaleMeta) || errors.Is(result.Err, ch.ErrNotReady) {
				rc.quorumReadReady = false
				rc.state.CommitReady = false
				rc.quorumAuthority = replication.Authority{}
			}
			rc.clearQuorumPendingState()
			rc.appendStoreBlocked = false
			rc.appendRetryAt = time.Time{}
			r.failPendingAppendWaiters(rc, result.Err)
			return
		}
		rc.appendStoreBlocked = true
		rc.appendRetryAt = now.Add(rc.nextQuorumPendingBackoff(r.cfg.AppendStoreRetryBackoff))
		r.scheduleAppendFlushFromState(rc)
		return
	}
	if result.QuorumResolvePending != nil && result.QuorumResolvePending.Resolved {
		receipt := result.QuorumResolvePending.Receipt
		if receipt.Authority != rc.quorumAuthority.ID || receipt.First == 0 || receipt.Last < receipt.First || receipt.HW != receipt.Last {
			rc.quorumReadReady = false
			rc.state.CommitReady = false
			rc.quorumAuthority = replication.Authority{}
			rc.clearQuorumPendingState()
			rc.appendStoreBlocked = false
			rc.appendRetryAt = time.Time{}
			r.failPendingAppendWaiters(rc, ch.ErrLogConflict)
			return
		}
		oldHW := rc.state.HW
		rc.state.LEO = max(rc.state.LEO, receipt.Last)
		rc.state.HW = max(rc.state.HW, receipt.HW)
		progress := rc.state.Progress[r.cfg.LocalNode]
		progress.Match = max(progress.Match, receipt.Last)
		rc.state.Progress[r.cfg.LocalNode] = progress
		r.markAppendHWAdvanced(rc, oldHW, rc.state.HW, now)
		r.afterSuccessfulQuorumCommit(rc, now)
	}
	rc.clearQuorumPendingState()
	rc.appendStoreBlocked = false
	rc.appendRetryAt = time.Time{}
	r.tryFlushAppend(rc, now)
}
