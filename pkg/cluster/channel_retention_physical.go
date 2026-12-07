package cluster

import (
	"context"
	"math"
	"time"

	channelruntime "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/channels"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

const (
	coldRetentionMaxProbesPerTick      = 32
	coldRetentionMaxActivationsPerTick = 8
	coldRetentionProbeTimeout          = 2 * time.Second
	coldRetentionMaxPassDuration       = 5 * time.Second
	defaultExpiredPrefixScanLimit      = 1000
)

type retentionChannelService interface {
	EvaluateRetention(ctx context.Context, meta channelruntime.Meta, requestedThroughSeq uint64, dryRun bool) (channelruntime.RetentionView, uint64, error)
	RefreshCommittedReplicasForRetention(ctx context.Context, id channelruntime.ChannelID, throughSeq uint64)
	ApplyRetentionForMeta(ctx context.Context, meta channelruntime.Meta, opts channelruntime.RetentionApplyOptions, budget *channels.ColdRetentionBudget) (channelruntime.RetentionApplyResult, bool, error)
}

// ChannelRetentionGCResult summarizes one bounded local automatic retention and physical cleanup pass.
type ChannelRetentionGCResult struct {
	// ScannedChannels is the number of local message catalog entries inspected.
	ScannedChannels int
	// AdvancedChannels is the number of leader channels whose durable logical retention boundary advanced automatically by age.
	AdvancedChannels int
	// AppliedChannels is the number of channels that received a retention apply request.
	AppliedChannels int
	// TrimmedChannels is the number of channels where at least one message row was removed.
	TrimmedChannels int
	// BlockedChannels is the number of channels whose logical boundary was adopted but physical trim was blocked.
	BlockedChannels int
	// DeletedMessages is the total number of message rows removed in this pass.
	DeletedMessages int
	// More reports whether the next pass should continue from the stored catalog cursor.
	More bool
	// Errors counts per-channel failures after the catalog page was read.
	Errors int
}

// ChannelRetentionView returns local Channel retention state.
func (n *Node) ChannelRetentionView(ctx context.Context, id channelruntime.ChannelID) (channelruntime.RetentionView, error) {
	if err := ctxErr(ctx); err != nil {
		return channelruntime.RetentionView{}, err
	}
	if err := n.ensureForeground(); err != nil {
		return channelruntime.RetentionView{}, err
	}
	if n.channels == nil {
		return channelruntime.RetentionView{}, ErrNotStarted
	}
	return n.channels.RetentionView(ctx, id)
}

// EvaluateChannelRetention computes a leader's retention view and highest
// readable committed sequence across both loaded and cold channels.
func (n *Node) EvaluateChannelRetention(
	ctx context.Context,
	meta metadb.ChannelRuntimeMeta,
	requestedThroughSeq uint64,
	dryRun bool,
) (channelruntime.RetentionView, uint64, error) {
	if err := ctxErr(ctx); err != nil {
		return channelruntime.RetentionView{}, 0, err
	}
	if err := n.ensureForeground(); err != nil {
		return channelruntime.RetentionView{}, 0, err
	}
	if n.channels == nil {
		return channelruntime.RetentionView{}, 0, ErrNotStarted
	}
	if eval, ok := n.channels.(retentionChannelService); ok {
		return eval.EvaluateRetention(ctx, channels.ProjectRuntimeMeta(meta), requestedThroughSeq, dryRun)
	}
	view, err := n.channels.RetentionView(ctx, channelruntime.ChannelID{ID: meta.ChannelID, Type: uint8(meta.ChannelType)})
	if err != nil {
		return channelruntime.RetentionView{}, 0, err
	}
	return view, view.HW, nil
}

// NotifyChannelRetentionAdvanced triggers best-effort follower committed
// propagation after a logical retention boundary advances.
func (n *Node) NotifyChannelRetentionAdvanced(ctx context.Context, id channelruntime.ChannelID, throughSeq uint64) {
	if n == nil || n.channels == nil {
		return
	}
	if err := n.ensureForeground(); err != nil {
		return
	}
	if eval, ok := n.channels.(retentionChannelService); ok {
		eval.RefreshCommittedReplicasForRetention(ctx, id, throughSeq)
	}
}

// ApplyChannelRetentionBoundary adopts a local logical boundary and attempts bounded physical cleanup.
func (n *Node) ApplyChannelRetentionBoundary(ctx context.Context, id channelruntime.ChannelID, throughSeq uint64, opts channelruntime.RetentionApplyOptions) (channelruntime.RetentionApplyResult, error) {
	if err := ctxErr(ctx); err != nil {
		return channelruntime.RetentionApplyResult{}, err
	}
	if err := n.ensureForeground(); err != nil {
		return channelruntime.RetentionApplyResult{}, err
	}
	if n.channels == nil {
		return channelruntime.RetentionApplyResult{}, ErrNotStarted
	}
	return n.channels.ApplyRetentionBoundary(ctx, channelruntime.RetentionApplyRequest{
		ChannelID:  id,
		ThroughSeq: throughSeq,
		Options:    opts,
	})
}

// RunChannelRetentionGCOnce scans one local channel catalog page, advances leader logical
// retention boundaries for expired message prefixes when MaxAge is configured, and applies
// committed physical retention boundaries when enabled.
func (n *Node) RunChannelRetentionGCOnce(ctx context.Context) (ChannelRetentionGCResult, error) {
	if err := ctxErr(ctx); err != nil {
		return ChannelRetentionGCResult{}, err
	}
	if err := n.ensureForeground(); err != nil {
		return ChannelRetentionGCResult{}, err
	}
	if n.defaultChannelStore == nil || n.defaultSlotMetaDB == nil || n.channels == nil {
		return ChannelRetentionGCResult{}, ErrNotStarted
	}

	n.channelRetentionGCMu.Lock()
	defer n.channelRetentionGCMu.Unlock()

	entries, cursor, more, err := n.defaultChannelStore.ListChannelsPage(ctx, n.channelRetentionCursor, n.cfg.ChannelRetention.ChannelBatchSize)
	if err != nil {
		return ChannelRetentionGCResult{}, err
	}
	result := ChannelRetentionGCResult{ScannedChannels: len(entries), More: more}
	opts := channelruntime.RetentionApplyOptions{
		MaxTrimMessages: n.cfg.ChannelRetention.MaxTrimMessages,
		MaxTrimBytes:    n.cfg.ChannelRetention.MaxTrimBytes,
	}
	budget := &channels.ColdRetentionBudget{
		MaxProbes:      coldRetentionMaxProbesPerTick,
		MaxActivations: coldRetentionMaxActivationsPerTick,
		ProbeTimeout:   coldRetentionProbeTimeout,
		Deadline:       time.Now().Add(coldRetentionMaxPassDuration),
	}
	now := n.retentionNow()
	maxAge := n.cfg.ChannelRetention.MaxAge
	// Direct RunChannelRetentionGCOnce calls with MaxAge==0 keep physical trim enabled
	// for callers and tests; when MaxAge>0, physical disk deletion requires explicit opt-in.
	runPhysicalGC := n.cfg.ChannelRetention.PhysicalGCEnabled || maxAge == 0
	coldAware, hasColdAware := n.channels.(retentionChannelService)
	for _, entry := range entries {
		meta, err := n.GetChannelRuntimeMeta(ctx, entry.ID.ID, int64(entry.ID.Type))
		if err != nil {
			result.Errors++
			continue
		}
		if maxAge > 0 {
			updatedMeta, advanced, advanceErr := n.advanceExpiredChannelRetention(ctx, entry, meta, now, maxAge, opts.MaxTrimMessages, budget)
			if advanceErr != nil {
				result.Errors++
			} else if advanced {
				meta = updatedMeta
				result.AdvancedChannels++
			}
		}
		if !runPhysicalGC || meta.RetentionThroughSeq == 0 {
			continue
		}
		var applied channelruntime.RetentionApplyResult
		var skipped bool
		if hasColdAware {
			applied, skipped, err = coldAware.ApplyRetentionForMeta(ctx, channels.ProjectRuntimeMeta(meta), opts, budget)
		} else {
			applied, err = n.ApplyChannelRetentionBoundary(ctx, entry.ID, meta.RetentionThroughSeq, opts)
		}
		if err != nil {
			result.Errors++
			continue
		}
		if skipped {
			continue
		}
		result.AppliedChannels++
		if applied.Deleted > 0 {
			result.TrimmedChannels++
			result.DeletedMessages += applied.Deleted
		}
		if applied.BlockedReason != "" {
			result.BlockedChannels++
		}
	}
	if more {
		n.channelRetentionCursor = cursor
	} else {
		n.channelRetentionCursor = ""
	}
	return result, nil
}

func (n *Node) retentionNow() time.Time {
	if n != nil && n.channelRetentionNow != nil {
		return n.channelRetentionNow()
	}
	return time.Now()
}

// advanceExpiredChannelRetention inspects one leader channel's local message prefix for messages
// older than maxAge and commits a safe, monotonic logical RetentionThroughSeq boundary in Slot metadata.
func (n *Node) advanceExpiredChannelRetention(
	ctx context.Context,
	entry channelstore.ChannelCatalogEntry,
	meta metadb.ChannelRuntimeMeta,
	now time.Time,
	maxAge time.Duration,
	scanLimit int,
	budget *channels.ColdRetentionBudget,
) (metadb.ChannelRuntimeMeta, bool, error) {
	if maxAge <= 0 || meta.Leader == 0 || meta.Leader != n.NodeID() {
		return meta, false, nil
	}
	if meta.Status != 0 && meta.Status != uint8(channelruntime.StatusActive) {
		return meta, false, nil
	}
	if meta.WriteFenceToken != "" || meta.RetentionThroughSeq == math.MaxUint64 {
		return meta, false, nil
	}
	if scanLimit <= 0 {
		scanLimit = defaultExpiredPrefixScanLimit
	}
	cs, err := n.defaultChannelStore.ChannelStore(entry.Key, entry.ID)
	if err != nil {
		return meta, false, err
	}
	scanner, ok := cs.(channelstore.ExpiredMessagePrefixScanner)
	if !ok {
		_ = cs.Close()
		return meta, false, nil
	}
	expired, scanErr := scanner.ScanExpiredMessagePrefix(ctx, meta.RetentionThroughSeq+1, now.Add(-maxAge), scanLimit)
	closeErr := cs.Close()
	if scanErr != nil {
		return meta, false, scanErr
	}
	if closeErr != nil {
		return meta, false, closeErr
	}
	if expired.ThroughSeq <= meta.RetentionThroughSeq {
		return meta, false, nil
	}
	if budget != nil && !budget.Deadline.IsZero() && !time.Now().Before(budget.Deadline) {
		return meta, false, nil
	}

	evalTimeout := coldRetentionProbeTimeout
	if budget != nil && !budget.Deadline.IsZero() {
		if remaining := time.Until(budget.Deadline); remaining < evalTimeout {
			if remaining <= 0 {
				return meta, false, nil
			}
			evalTimeout = remaining
		}
	}
	evalCtx, evalCancel := context.WithTimeout(ctx, evalTimeout)
	view, latestSeq, err := n.EvaluateChannelRetention(evalCtx, meta, expired.ThroughSeq, false)
	evalCancel()
	if err != nil {
		return meta, false, err
	}
	if latestSeq == 0 {
		return meta, false, nil
	}
	safeSeq := min(expired.ThroughSeq, latestSeq, view.HW, view.MinISRMatchOffset)
	if safeSeq <= meta.RetentionThroughSeq {
		return meta, false, nil
	}

	advance := metadb.ChannelRetentionAdvance{
		ChannelID:            meta.ChannelID,
		ChannelType:          meta.ChannelType,
		ExpectedChannelEpoch: meta.ChannelEpoch,
		ExpectedLeaderEpoch:  meta.LeaderEpoch,
		ExpectedLeader:       meta.Leader,
		ExpectedLeaseUntilMS: meta.LeaseUntilMS,
		RetentionThroughSeq:  safeSeq,
		RetentionUpdatedAtMS: now.UTC().UnixMilli(),
	}
	if err := n.AdvanceChannelRetentionThroughSeq(ctx, advance); err != nil {
		return meta, false, err
	}
	n.NotifyChannelRetentionAdvanced(ctx, entry.ID, safeSeq)
	if refreshed, err := n.GetChannelRuntimeMeta(ctx, entry.ID.ID, int64(entry.ID.Type)); err == nil {
		return refreshed, true, nil
	}
	meta.RetentionThroughSeq = safeSeq
	return meta, true, nil
}
