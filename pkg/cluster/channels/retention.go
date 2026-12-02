package channels

import (
	"context"
	"errors"
	"math"
	"slices"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/replication"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
)

const (
	defaultRetentionRefreshTimeout = 2 * time.Second
	defaultColdProbeTimeout        = 2 * time.Second
)

// ColdRetentionBudget bounds network probes, reactor activations, and total elapsed
// time spent on cold channels within a single physical retention scan pass.
type ColdRetentionBudget struct {
	// MaxProbes caps how many cold or stalled-ISR quorum probes this scan may issue.
	MaxProbes int
	// MaxActivations caps how many unloaded channels this scan may activate into the reactor.
	MaxActivations int
	// ProbeTimeout bounds the context duration of each individual quorum probe call.
	ProbeTimeout time.Duration
	// Deadline bounds the wall-clock duration of the entire retention scan pass.
	Deadline time.Time

	probesUsed      int
	activationsUsed int
}

func (b *ColdRetentionBudget) withinDeadline() bool {
	if b == nil || b.Deadline.IsZero() {
		return true
	}
	return time.Now().Before(b.Deadline)
}

func (b *ColdRetentionBudget) allowProbe() bool {
	if b == nil {
		return true
	}
	if !b.withinDeadline() {
		return false
	}
	if b.MaxProbes <= 0 || b.probesUsed >= b.MaxProbes {
		return false
	}
	b.probesUsed++
	return true
}

func (b *ColdRetentionBudget) allowActivation() bool {
	if b == nil {
		return true
	}
	if !b.withinDeadline() {
		return false
	}
	if b.MaxActivations <= 0 || b.activationsUsed >= b.MaxActivations {
		return false
	}
	b.activationsUsed++
	return true
}

func (b *ColdRetentionBudget) probeContext(ctx context.Context) (context.Context, context.CancelFunc) {
	timeout := defaultColdProbeTimeout
	if b != nil && b.ProbeTimeout > 0 {
		timeout = b.ProbeTimeout
	}
	if b != nil && !b.Deadline.IsZero() {
		if remaining := time.Until(b.Deadline); remaining < timeout {
			if remaining <= 0 {
				return context.WithTimeout(ctx, time.Nanosecond)
			}
			timeout = remaining
		}
	}
	return context.WithTimeout(ctx, timeout)
}

// RetentionView returns local retention state when the wrapped runtime supports it.
func (s *Service) RetentionView(ctx context.Context, id ch.ChannelID) (ch.RetentionView, error) {
	retention, ok := s.runtime.(ch.RetentionRuntime)
	if !ok {
		return ch.RetentionView{}, ch.ErrInvalidConfig
	}
	return retention.RetentionView(ctx, id)
}

// ApplyRetentionBoundary adopts a logical boundary and performs bounded physical cleanup when safe.
func (s *Service) ApplyRetentionBoundary(ctx context.Context, req ch.RetentionApplyRequest) (ch.RetentionApplyResult, error) {
	retention, ok := s.runtime.(ch.RetentionRuntime)
	if !ok {
		return ch.RetentionApplyResult{}, ch.ErrInvalidConfig
	}
	return retention.ApplyRetentionBoundary(ctx, req)
}

// EvaluateRetention computes a leader's retention view and highest committed seq
// across both loaded runtimes and unloaded cold channels.
func (s *Service) EvaluateRetention(ctx context.Context, meta ch.Meta, requestedThroughSeq uint64, dryRun bool) (ch.RetentionView, uint64, error) {
	if err := ctxErr(ctx); err != nil {
		return ch.RetentionView{}, 0, err
	}
	if s == nil {
		return ch.RetentionView{}, 0, ch.ErrInvalidConfig
	}
	if meta.Key == "" {
		meta.Key = ch.ChannelKeyForID(meta.ID)
	}
	if meta.Status == ch.StatusDeleting || meta.Status == ch.StatusDeleted {
		return ch.RetentionView{}, 0, ch.ErrChannelNotFound
	}
	if meta.Status != ch.StatusActive {
		return ch.RetentionView{}, 0, ch.ErrNotReady
	}
	if meta.Leader != s.localNode || meta.Leader == 0 {
		return ch.RetentionView{}, 0, ch.ErrNotLeader
	}

	view, latestSeq, err := s.evaluateLoadedRetention(ctx, meta, requestedThroughSeq, dryRun)
	if err == nil {
		return view, latestSeq, nil
	}
	if errors.Is(err, ch.ErrStaleMeta) {
		if dryRun {
			return ch.RetentionView{}, 0, ch.ErrNotReady
		}
		if applyErr := s.applyRequestMetaContext(ctx, meta); applyErr != nil {
			return ch.RetentionView{}, 0, applyErr
		}
		return s.evaluateLoadedRetention(ctx, meta, requestedThroughSeq, false)
	}
	if !errors.Is(err, ch.ErrChannelNotFound) {
		return ch.RetentionView{}, 0, err
	}
	return s.evaluateColdRetention(ctx, meta, requestedThroughSeq, dryRun)
}

func (s *Service) evaluateLoadedRetention(ctx context.Context, meta ch.Meta, requestedThroughSeq uint64, dryRun bool) (ch.RetentionView, uint64, error) {
	view, err := s.RetentionView(ctx, meta.ID)
	if err != nil {
		return ch.RetentionView{}, 0, err
	}
	probe, err := s.RuntimeProbe(ctx, ch.RuntimeSelector{ChannelIDs: []ch.ChannelID{meta.ID}})
	if err != nil {
		return ch.RetentionView{}, 0, err
	}
	row, found := findRuntimeProbeChannel(probe.Channels, meta.ID)
	if !found {
		return ch.RetentionView{}, 0, ch.ErrChannelNotFound
	}
	if row.ChannelEpoch != meta.Epoch || row.LeaderEpoch != meta.LeaderEpoch || row.Role != ch.RoleLeader || row.RecoveryRequired {
		return ch.RetentionView{}, 0, ch.ErrStaleMeta
	}
	if !isStrictSingleReplicaLeader(meta, s.localNode) && s.retentionProber != nil && row.RouteGeneration > 0 {
		target := view.HW
		if requestedThroughSeq > 0 && requestedThroughSeq < target {
			target = requestedThroughSeq
		}
		if target > 0 && view.MinISRMatchOffset < target {
			if auth, authErr := retentionAuthorityForInstalled(meta, row.RouteGeneration, row.WriteFence); authErr == nil {
				_, _ = s.retentionProber.ProbeInstalledISRProgress(ctx, auth, target, false, !dryRun)
				if refreshed, rErr := s.RetentionView(ctx, meta.ID); rErr == nil {
					view = refreshed
				}
			}
		}
	}
	latestSeq, err := s.readLocalLatestCommittedSeq(ctx, meta.ID, view.HW, meta.RetentionThroughSeq)
	if err != nil {
		return ch.RetentionView{}, 0, err
	}
	return view, latestSeq, nil
}

func (s *Service) evaluateColdRetention(ctx context.Context, meta ch.Meta, requestedThroughSeq uint64, dryRun bool) (ch.RetentionView, uint64, error) {
	if isStrictSingleReplicaLeader(meta, s.localNode) {
		if s.store == nil {
			return ch.RetentionView{}, 0, ch.ErrNotReady
		}
		cs, err := s.store.ChannelStore(meta.Key, meta.ID)
		if err != nil {
			return ch.RetentionView{}, 0, err
		}
		initial, loadErr := cs.Load(ctx)
		retState, retErr := cs.LoadRetentionState(ctx)
		closeErr := cs.Close()
		if loadErr != nil || retErr != nil || closeErr != nil {
			return ch.RetentionView{}, 0, errors.Join(loadErr, retErr, closeErr)
		}
		latestSeq, err := s.readLocalLatestCommittedSeq(ctx, meta.ID, initial.LEO, meta.RetentionThroughSeq)
		if err != nil {
			return ch.RetentionView{}, 0, err
		}
		fresh, ok, err := s.resolveReadMeta(ctx, meta.ID)
		if err != nil {
			return ch.RetentionView{}, 0, err
		}
		if !ok || fresh.Status != ch.StatusActive || fresh.Epoch != meta.Epoch || fresh.LeaderEpoch != meta.LeaderEpoch || !isStrictSingleReplicaLeader(fresh, s.localNode) {
			return ch.RetentionView{}, 0, ch.ErrStaleMeta
		}
		return ch.RetentionView{
			Key:                         meta.Key,
			ChannelID:                   meta.ID,
			Role:                        ch.RoleLeader,
			Leader:                      meta.Leader,
			Replicas:                    append([]ch.NodeID(nil), meta.Replicas...),
			ISR:                         append([]ch.NodeID(nil), meta.ISR...),
			RetentionThroughSeq:         meta.RetentionThroughSeq,
			LocalRetentionThroughSeq:    retState.LocalRetentionThroughSeq,
			PhysicalRetentionThroughSeq: retState.PhysicalRetentionThroughSeq,
			LEO:                         initial.LEO,
			HW:                          initial.LEO,
			CheckpointHW:                initial.CheckpointHW,
			MinISRMatchOffset:           initial.LEO,
		}, latestSeq, nil
	}

	if s.retentionProber == nil || s.store == nil {
		return ch.RetentionView{}, 0, ch.ErrNotReady
	}
	coldAuth, err := retentionAuthorityFromMeta(meta)
	if err != nil {
		return ch.RetentionView{}, 0, err
	}
	probe, err := s.retentionProber.ProbeColdRetentionProgress(ctx, coldAuth, requestedThroughSeq)
	if err != nil {
		return ch.RetentionView{}, 0, err
	}
	fresh, ok, err := s.resolveReadMeta(ctx, meta.ID)
	if err != nil {
		return ch.RetentionView{}, 0, err
	}
	if !ok || fresh.Status != ch.StatusActive || !sameColdEvaluationAuthority(fresh, meta) {
		return ch.RetentionView{}, 0, ch.ErrStaleMeta
	}

	if dryRun {
		if probe.NeedsRecovery {
			return ch.RetentionView{}, 0, ch.ErrNotReady
		}
		if probe.LocalLEO < probe.HW && probe.LocalLEO <= meta.RetentionThroughSeq {
			return ch.RetentionView{}, 0, ch.ErrNotReady
		}
		return s.buildColdMultiReplicaView(ctx, meta, probe)
	}

	target := probe.HW
	if requestedThroughSeq > 0 && requestedThroughSeq < target {
		target = requestedThroughSeq
	}
	if !probe.NeedsRecovery && probe.LocalLEO >= target && (!probe.NeedsFollowerRepair || probe.HasUnreachableVoter) {
		return s.buildColdMultiReplicaView(ctx, meta, probe)
	}
	if err := s.applyRequestMetaContext(ctx, fresh); err != nil {
		return ch.RetentionView{}, 0, err
	}
	s.refreshCommittedWithMeta(ctx, fresh)
	return s.evaluateLoadedRetention(ctx, fresh, requestedThroughSeq, false)
}

func (s *Service) buildColdMultiReplicaView(ctx context.Context, meta ch.Meta, probe replication.RetentionProbeResult) (ch.RetentionView, uint64, error) {
	cs, err := s.store.ChannelStore(meta.Key, meta.ID)
	if err != nil {
		return ch.RetentionView{}, 0, err
	}
	retState, retErr := cs.LoadRetentionState(ctx)
	closeErr := cs.Close()
	if retErr != nil || closeErr != nil {
		return ch.RetentionView{}, 0, errors.Join(retErr, closeErr)
	}
	readableHW := min(probe.HW, probe.LocalLEO)
	latestSeq, err := s.readLocalLatestCommittedSeq(ctx, meta.ID, readableHW, meta.RetentionThroughSeq)
	if err != nil {
		return ch.RetentionView{}, 0, err
	}
	minISR := probe.MinISRMatchOffset
	if probe.LocalLEO < minISR {
		minISR = probe.LocalLEO
	}
	return ch.RetentionView{
		Key:                         meta.Key,
		ChannelID:                   meta.ID,
		Role:                        ch.RoleLeader,
		Leader:                      meta.Leader,
		Replicas:                    append([]ch.NodeID(nil), meta.Replicas...),
		ISR:                         append([]ch.NodeID(nil), meta.ISR...),
		RetentionThroughSeq:         meta.RetentionThroughSeq,
		LocalRetentionThroughSeq:    retState.LocalRetentionThroughSeq,
		PhysicalRetentionThroughSeq: retState.PhysicalRetentionThroughSeq,
		LEO:                         probe.LocalLEO,
		HW:                          probe.HW,
		CheckpointHW:                probe.LocalCheckpointHW,
		MinISRMatchOffset:           minISR,
	}, latestSeq, nil
}

// RefreshCommittedReplicasForRetention triggers best-effort follower commit refresh
// after retention advances on a multi-replica leader, safely using either the
// already-installed RouteGeneration (hot) or post-CAS Slot metadata (cold).
func (s *Service) RefreshCommittedReplicasForRetention(ctx context.Context, id ch.ChannelID, _ uint64) {
	if s == nil || s.replicaCommitRefresh == nil || ctx != nil && ctx.Err() != nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	refreshCtx := ctx
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		refreshCtx, cancel = context.WithTimeout(ctx, defaultRetentionRefreshTimeout)
		defer cancel()
	}

	if probe, err := s.RuntimeProbe(refreshCtx, ch.RuntimeSelector{ChannelIDs: []ch.ChannelID{id}}); err == nil {
		if row, found := findRuntimeProbeChannel(probe.Channels, id); found &&
			row.Role == ch.RoleLeader && !row.RecoveryRequired && row.RouteGeneration > 0 {
			meta, ok, mErr := s.resolveReadMeta(refreshCtx, id)
			if mErr == nil && ok && meta.Status == ch.StatusActive && meta.Leader == s.localNode &&
				row.ChannelEpoch == meta.Epoch && row.LeaderEpoch == meta.LeaderEpoch && len(meta.ISR) > 1 {
				if auth, aErr := retentionAuthorityForInstalled(meta, row.RouteGeneration, row.WriteFence); aErr == nil {
					_ = s.replicaCommitRefresh.RequestCommittedReplicaRefresh(refreshCtx, auth)
				}
			}
			return
		}
	}

	fresh, ok, err := s.resolveReadMeta(refreshCtx, id)
	if err != nil || !ok || fresh.Status != ch.StatusActive || fresh.Leader != s.localNode ||
		fresh.WriteFence.Set() || len(fresh.ISR) <= 1 {
		return
	}
	if err := s.applyRequestMetaContext(refreshCtx, fresh); err != nil {
		return
	}
	s.refreshCommittedWithMeta(refreshCtx, fresh)
}

func (s *Service) refreshCommittedWithMeta(ctx context.Context, meta ch.Meta) {
	if s == nil || s.replicaCommitRefresh == nil || len(meta.ISR) <= 1 || meta.Leader != s.localNode || meta.Status != ch.StatusActive {
		return
	}
	refreshCtx := ctx
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		refreshCtx, cancel = context.WithTimeout(ctx, defaultRetentionRefreshTimeout)
		defer cancel()
	}
	if auth, err := retentionAuthorityFromMeta(meta); err == nil {
		_ = s.replicaCommitRefresh.RequestCommittedReplicaRefresh(refreshCtx, auth)
	}
}

// ApplyRetentionForMeta runs bounded physical retention cleanup for one local replica,
// fast-skipping already trimmed channels and handling unloaded leaders/followers safely.
func (s *Service) ApplyRetentionForMeta(
	ctx context.Context,
	meta ch.Meta,
	opts ch.RetentionApplyOptions,
	budget *ColdRetentionBudget,
) (ch.RetentionApplyResult, bool, error) {
	if err := ctxErr(ctx); err != nil {
		return ch.RetentionApplyResult{}, false, err
	}
	if s == nil || s.store == nil {
		return ch.RetentionApplyResult{}, false, ch.ErrInvalidConfig
	}
	if meta.Key == "" {
		meta.Key = ch.ChannelKeyForID(meta.ID)
	}
	throughSeq := meta.RetentionThroughSeq
	if meta.Status != ch.StatusActive || throughSeq == 0 || !localNodeIsReplica(meta, s.localNode) {
		return ch.RetentionApplyResult{}, true, nil
	}

	cs, err := s.store.ChannelStore(meta.Key, meta.ID)
	if err != nil {
		return ch.RetentionApplyResult{}, false, err
	}
	retState, retErr := cs.LoadRetentionState(ctx)
	closeErr := cs.Close()
	if retErr != nil || closeErr != nil {
		return ch.RetentionApplyResult{}, false, errors.Join(retErr, closeErr)
	}
	if retState.LocalRetentionThroughSeq >= throughSeq && retState.PhysicalRetentionThroughSeq >= throughSeq {
		return ch.RetentionApplyResult{
			ChannelID:                   meta.ID,
			ThroughSeq:                  throughSeq,
			LocalRetentionThroughSeq:    retState.LocalRetentionThroughSeq,
			PhysicalRetentionThroughSeq: retState.PhysicalRetentionThroughSeq,
		}, true, nil
	}

	req := ch.RetentionApplyRequest{ChannelID: meta.ID, ThroughSeq: throughSeq, Options: opts}
	applied, err := s.ApplyRetentionBoundary(ctx, req)
	if err == nil {
		if applied.BlockedReason == ch.RetentionBlockedMinISRLag &&
			meta.Leader == s.localNode && !isStrictSingleReplicaLeader(meta, s.localNode) &&
			s.retentionProber != nil && budget.allowProbe() {
			if probe, pErr := s.RuntimeProbe(ctx, ch.RuntimeSelector{ChannelIDs: []ch.ChannelID{meta.ID}}); pErr == nil {
				if row, found := findRuntimeProbeChannel(probe.Channels, meta.ID); found &&
					row.Role == ch.RoleLeader && !row.RecoveryRequired && row.RouteGeneration > 0 {
					if auth, aErr := retentionAuthorityForInstalled(meta, row.RouteGeneration, row.WriteFence); aErr == nil {
						probeCtx, cancel := budget.probeContext(ctx)
						_, _ = s.retentionProber.ProbeInstalledISRProgress(probeCtx, auth, throughSeq, true, true)
						cancel()
					}
				}
			}
		}
		return applied, false, nil
	}
	if !errors.Is(err, ch.ErrChannelNotFound) {
		return ch.RetentionApplyResult{}, false, err
	}

	return s.applyColdRetentionForMeta(ctx, meta, req, opts, budget)
}

func (s *Service) applyColdRetentionForMeta(
	ctx context.Context,
	meta ch.Meta,
	req ch.RetentionApplyRequest,
	opts ch.RetentionApplyOptions,
	budget *ColdRetentionBudget,
) (ch.RetentionApplyResult, bool, error) {
	if meta.WriteFence.Set() || !budget.withinDeadline() {
		return ch.RetentionApplyResult{}, true, nil
	}
	throughSeq := req.ThroughSeq

	cs, err := s.store.ChannelStore(meta.Key, meta.ID)
	if err != nil {
		return ch.RetentionApplyResult{}, false, err
	}
	initial, loadErr := cs.Load(ctx)
	retState, retErr := cs.LoadRetentionState(ctx)
	closeErr := cs.Close()
	if loadErr != nil || retErr != nil || closeErr != nil {
		return ch.RetentionApplyResult{}, false, errors.Join(loadErr, retErr, closeErr)
	}
	if initial.LEO < throughSeq {
		return coldBlockedResult(meta.ID, throughSeq, retState, ch.RetentionBlockedLEOLag), false, nil
	}

	singleReplica := isStrictSingleReplicaLeader(meta, s.localNode)
	isLeader := meta.Leader == s.localNode
	switch {
	case isLeader && !singleReplica:
		if initial.CheckpointHW < throughSeq {
			if !budget.allowActivation() {
				return coldBlockedResult(meta.ID, throughSeq, retState, ch.RetentionBlockedCheckpointLag), false, nil
			}
			if err := s.applyRequestMetaContext(ctx, meta); err != nil {
				return ch.RetentionApplyResult{}, false, err
			}
			res, err := s.ApplyRetentionBoundary(ctx, req)
			return res, false, err
		}
		if s.retentionProber == nil || !budget.allowProbe() {
			return coldBlockedResult(meta.ID, throughSeq, retState, ch.RetentionBlockedMinISRLag), false, nil
		}
		coldAuth, err := retentionAuthorityFromMeta(meta)
		if err != nil {
			return ch.RetentionApplyResult{}, false, err
		}
		probeCtx, cancel := budget.probeContext(ctx)
		probe, pErr := s.retentionProber.ProbeColdRetentionProgress(probeCtx, coldAuth, throughSeq)
		cancel()
		if pErr != nil {
			return ch.RetentionApplyResult{}, false, pErr
		}
		fresh, ok, err := s.resolveReadMeta(ctx, meta.ID)
		if err != nil {
			return ch.RetentionApplyResult{}, false, err
		}
		if !ok || fresh.Status != ch.StatusActive || fresh.WriteFence.Set() || !sameColdEvaluationAuthority(fresh, meta) {
			return ch.RetentionApplyResult{}, false, ch.ErrStaleMeta
		}
		if probe.NeedsRecovery || probe.MinISRMatchOffset < throughSeq || probe.MinISRCommittedOffset < throughSeq {
			if budget.allowActivation() {
				if applyErr := s.applyRequestMetaContext(ctx, fresh); applyErr == nil {
					s.refreshCommittedWithMeta(ctx, fresh)
				}
			}
			return coldBlockedResult(meta.ID, throughSeq, retState, ch.RetentionBlockedMinISRLag), false, nil
		}

	case !isLeader:
		if initial.CheckpointHW < throughSeq {
			return coldBlockedResult(meta.ID, throughSeq, retState, ch.RetentionBlockedCheckpointLag), false, nil
		}

	default:
		// Strict single-replica leader: re-verify metadata before entering local lock.
		fresh, ok, err := s.resolveReadMeta(ctx, meta.ID)
		if err != nil {
			return ch.RetentionApplyResult{}, false, err
		}
		if !ok || fresh.Status != ch.StatusActive || fresh.WriteFence.Set() ||
			fresh.Epoch != meta.Epoch || fresh.LeaderEpoch != meta.LeaderEpoch || !isStrictSingleReplicaLeader(fresh, s.localNode) {
			return ch.RetentionApplyResult{}, false, ch.ErrStaleMeta
		}
	}

	// Acquire non-blocking channel meta lock solely for local cold trim.
	shard := &s.metaApplyLocks[channelMetaApplyLockIndex(meta.ID)]
	if !shard.acquire(ctx, meta.ID, true, false) {
		if err := ctx.Err(); err != nil {
			return ch.RetentionApplyResult{}, false, err
		}
		return ch.RetentionApplyResult{}, true, nil
	}
	locked := true
	releaseLock := func() {
		if locked {
			shard.release(meta.ID)
			locked = false
		}
	}
	defer releaseLock()

	// Re-check whether the channel was concurrently loaded into the reactor.
	probe, pErr := s.RuntimeProbe(ctx, ch.RuntimeSelector{ChannelIDs: []ch.ChannelID{meta.ID}})
	if pErr != nil {
		return ch.RetentionApplyResult{}, false, pErr
	}
	if _, found := findRuntimeProbeChannel(probe.Channels, meta.ID); found {
		releaseLock()
		res, err := s.ApplyRetentionBoundary(ctx, req)
		return res, false, err
	}

	csLocked, err := s.store.ChannelStore(meta.Key, meta.ID)
	if err != nil {
		return ch.RetentionApplyResult{}, false, err
	}
	defer func() { _ = csLocked.Close() }()

	current, err := csLocked.Load(ctx)
	if err != nil {
		return ch.RetentionApplyResult{}, false, err
	}
	if current.LEO < throughSeq {
		curRet, _ := csLocked.LoadRetentionState(ctx)
		return coldBlockedResult(meta.ID, throughSeq, curRet, ch.RetentionBlockedLEOLag), false, nil
	}
	if singleReplica && current.CheckpointHW < throughSeq {
		if err := csLocked.StoreCheckpoint(ctx, ch.Checkpoint{HW: throughSeq}); err != nil {
			return ch.RetentionApplyResult{}, false, err
		}
	} else if !singleReplica && current.CheckpointHW < throughSeq {
		curRet, _ := csLocked.LoadRetentionState(ctx)
		return coldBlockedResult(meta.ID, throughSeq, curRet, ch.RetentionBlockedCheckpointLag), false, nil
	}

	if _, err := csLocked.AdoptRetentionBoundary(ctx, throughSeq, ch.RetentionCursorCommitted); err != nil {
		return ch.RetentionApplyResult{}, false, err
	}
	trimmed, err := csLocked.TrimMessagesThrough(ctx, throughSeq, channelstore.RetentionTrimOptions{
		MaxMessages: opts.MaxTrimMessages,
		MaxBytes:    opts.MaxTrimBytes,
	})
	if err != nil {
		return ch.RetentionApplyResult{}, false, err
	}
	afterRet, err := csLocked.LoadRetentionState(ctx)
	if err != nil {
		return ch.RetentionApplyResult{}, false, err
	}
	return ch.RetentionApplyResult{
		ChannelID:                   meta.ID,
		ThroughSeq:                  throughSeq,
		LocalRetentionThroughSeq:    afterRet.LocalRetentionThroughSeq,
		PhysicalRetentionThroughSeq: afterRet.PhysicalRetentionThroughSeq,
		DeletedThroughSeq:           trimmed.DeletedThroughSeq,
		Deleted:                     trimmed.Deleted,
		More:                        trimmed.More,
	}, false, nil
}

func (s *Service) readLocalLatestCommittedSeq(ctx context.Context, id ch.ChannelID, hw uint64, currentRetentionThroughSeq uint64) (uint64, error) {
	if s == nil || s.store == nil {
		return 0, ch.ErrInvalidConfig
	}
	minSeq := nextSeq(currentRetentionThroughSeq)
	// Never pass MaxSeq == 0 to ReadCommitted; Pebble treats 0 as unbounded.
	if hw == 0 || minSeq > hw {
		return 0, nil
	}
	cs, err := s.store.ChannelStore(ch.ChannelKeyForID(id), id)
	if err != nil {
		return 0, err
	}
	read, readErr := cs.ReadCommitted(ctx, channelstore.ReadCommittedRequest{
		FromSeq:  hw,
		MaxSeq:   hw,
		MinSeq:   minSeq,
		Limit:    1,
		MaxBytes: math.MaxInt,
		Reverse:  true,
	})
	closeErr := cs.Close()
	if readErr != nil {
		return 0, readErr
	}
	if closeErr != nil {
		return 0, closeErr
	}
	if len(read.Messages) == 0 {
		return 0, nil
	}
	return read.Messages[0].MessageSeq, nil
}

func coldBlockedResult(id ch.ChannelID, throughSeq uint64, state channelstore.RetentionState, reason string) ch.RetentionApplyResult {
	return ch.RetentionApplyResult{
		ChannelID:                   id,
		ThroughSeq:                  throughSeq,
		LocalRetentionThroughSeq:    state.LocalRetentionThroughSeq,
		PhysicalRetentionThroughSeq: state.PhysicalRetentionThroughSeq,
		BlockedReason:               reason,
	}
}

func isStrictSingleReplicaLeader(meta ch.Meta, local ch.NodeID) bool {
	return meta.Leader == local &&
		len(meta.Replicas) == 1 &&
		len(meta.ISR) == 1 &&
		meta.ISR[0] == local &&
		meta.MinISR <= 1
}

func retentionAuthorityFromMeta(meta ch.Meta) (replication.Authority, error) {
	return retentionAuthorityForInstalled(meta, meta.RouteGeneration, meta.WriteFence)
}

func retentionAuthorityForInstalled(meta ch.Meta, routeGeneration uint64, writeFence ch.WriteFence) (replication.Authority, error) {
	if meta.Key == "" {
		meta.Key = ch.ChannelKeyForID(meta.ID)
	}
	if meta.Key == "" || meta.ID.ID == "" || meta.Epoch == 0 || meta.LeaderEpoch == 0 ||
		routeGeneration == 0 || meta.Leader == 0 || meta.MinISR <= 0 || meta.MinISR > len(meta.ISR) {
		return replication.Authority{}, ch.ErrInvalidConfig
	}
	var learners []ch.NodeID
	for _, replica := range meta.Replicas {
		if !slices.Contains(meta.ISR, replica) {
			learners = append(learners, replica)
		}
	}
	return replication.Authority{
		Learners:  learners,
		Key:       meta.Key,
		ChannelID: meta.ID,
		ID: replication.AuthorityID{
			ChannelEpoch: meta.Epoch,
			LeaderTerm:   meta.LeaderEpoch,
			FenceVersion: routeGeneration,
		},
		Leader:      meta.Leader,
		Voters:      append([]ch.NodeID(nil), meta.ISR...),
		WriteQuorum: meta.MinISR,
		WriteFence:  writeFence,
	}, nil
}

func findRuntimeProbeChannel(channels []ch.RuntimeProbeChannel, id ch.ChannelID) (ch.RuntimeProbeChannel, bool) {
	for _, row := range channels {
		if row.ChannelID == id {
			return row, true
		}
	}
	return ch.RuntimeProbeChannel{}, false
}

func sameColdEvaluationAuthority(left, right ch.Meta) bool {
	return left.Epoch == right.Epoch &&
		left.LeaderEpoch == right.LeaderEpoch &&
		left.Leader == right.Leader &&
		left.MinISR == right.MinISR &&
		slices.Equal(left.ISR, right.ISR) &&
		slices.Equal(left.Replicas, right.Replicas)
}
