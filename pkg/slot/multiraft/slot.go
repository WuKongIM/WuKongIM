package multiraft

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/observability/rpctrace"
	"github.com/WuKongIM/WuKongIM/pkg/wklog"
	raft "go.etcd.io/raft/v3"
	"go.etcd.io/raft/v3/raftpb"
)

const maxRetainedApplyScratchCap = 64

type slot struct {
	// checkpoint is advanced only by the serialized apply/compaction owner.
	// checkpointBuf backs g.checkpoint inline to avoid per-entry heap escapes.
	checkpoint    *RecoveryCheckpoint
	checkpointBuf RecoveryCheckpoint
	clusterID     string
	// recovery tracks only the committed suffix present when this Slot opens.
	recovery                     *recoveryReporter
	recoveryFrom, recoveryTarget uint64
	mu                           sync.Mutex
	id                           SlotID
	logger                       wklog.Logger
	storage                      Storage
	stateMachine                 StateMachine
	observer                     SchedulerObserver
	status                       Status
	storageView                  *storageAdapter
	apply                        *applyPipeline
	// storageCountPaused is owner-only scheduling state, not physical ownership.
	// Close/fatal need not clear it; a replacement generation starts unpaused.
	storageCountPaused bool
	// storagePipeline owns bounded append work; only the Raft owner consumes completions.
	storagePipeline             *storagePipeline
	storageTasks                int
	storageCompletions          []storageCompletion
	inlineStorageCompletions    [storageSlotOwners]storageCompletion
	storageWake                 chan struct{}
	storageNotify               func()
	compactionPending           bool
	compactionRefresh           bool
	compactionInFlight          bool
	compactionDone              *asyncCompactionResult
	compactionEpoch             uint64
	compactionCtxCancel         context.CancelFunc
	compactionPinDeferrals      int
	compactionFinalizeDeferrals int
	closed                      bool
	fatalErr                    error
	cond                        *sync.Cond
	processing                  bool
	// applying counts async apply tasks that have been accepted for this Slot.
	applying       int
	rawNode        *raft.RawNode
	requests       []raftpb.Message
	requestWorkBuf []raftpb.Message
	requestCount   int
	controls       []controlAction
	controlWorkBuf []controlAction
	// activeControls borrows the owner's immutable batch until release. Under
	// mu, terminal paths can resolve Futures across the queue/submitted handoff.
	activeControls         []controlAction
	submittedProposals     []*future
	submittedProposalsBase []*future
	submittedConfigs       []*future
	submittedConfigsBase   []*future
	pendingProposals       map[uint64]trackedFuture
	// pendingReads, nextReadWave, unconfirmedReadRounds, and readSequence are
	// guarded by mu; only the Raft worker or exclusive inline pass issues requests.
	pendingReads           map[readBarrierKey]*readBarrierRequest
	nextReadWave           []*readBarrierRequest
	nextReadWaveScratch    []*readBarrierRequest
	nextReadWaveTerm       uint64
	nextReadWaveSince      time.Time
	nextReadWavePaced      bool
	unconfirmedReadRounds  int
	unconfirmedRoundLeader *readBarrierRequest
	readSequence           uint64
	// runtime references the owning Runtime for cross-Slot read-wave pacing;
	// nil in direct single-slot unit fixtures.
	runtime *Runtime
	// readBarrierTracing is fixed before publication; false bypasses Ready timing work.
	readBarrierTracing bool
	// supportsBorrowedApplyData caches BorrowedApplyCommandStateMachine support
	// at slot open so storageWork can reuse its bounded applyDataSlab safely.
	supportsBorrowedApplyData bool
	// readTimings is a fixed observation-only registry, guarded by mu. Active
	// Ready windows let a newly queued caller observe a preceding blocked Save.
	readTimings                      [maxObservedReadBarriers]*readBarrierTiming
	readSaveStarted, readSendStarted time.Time
	// readCountPausedStarted mirrors only the observed scheduling transition;
	// mu protects registration against pause/resume, independent of IO ownership.
	readCountPausedStarted      time.Time
	readSaveStage               rpctrace.Stage
	readOwnerStorage            *ownerStorageToken // guarded by mu; ordinary async Save never owns this scope.
	pendingConfigs              map[uint64]trackedFuture
	pendingProposalCap          int
	pendingConfigCap            int
	maxQueuedRequests           int
	maxQueuedControls           int
	maxQueuedBackgroundControls int
	queuedBackgroundControls    int
	maxApplyingTasks            int
	resolutionBuf               []futureResolution
	transportBuf                []Envelope
	// Bounded apply-owner scratch buffers reused across applyCommittedEntries
	// calls (single-threaded per Slot via waitApplyIdle / single apply worker).
	applyBatchEntries []raftpb.Entry
	applyBatchProofs  []*RecoveryCheckpoint
	applyProofValues  []RecoveryCheckpoint
	applyCommands     []Command
	applyFutures      []*future
	tickPending       bool
	tickCount         int
	lastKnownLeaderID NodeID
	// pendingLeaderTransferTarget records an expected transfer target until the next non-zero leader change is observed.
	pendingLeaderTransferTarget NodeID
	// durableAppliedIndex is the highest index that completed FSM apply and Storage.MarkApplied.
	durableAppliedIndex uint64
	// durableConfigAppliedIndex is the latest applied membership entry persisted to storage metadata.
	durableConfigAppliedIndex uint64
	// campaignAfterReady requests a local campaign after bootstrap Ready applies membership.
	campaignAfterReady bool
	// votersInitialized reports whether CurrentVoters has been populated from a full Raft status.
	votersInitialized bool
	// votersDirty requests a full status refresh after applying a config change.
	votersDirty bool
	// compactor creates local snapshots and trims applied log entries for this Slot.
	compactor *logCompactor
	// basicStatusRefreshCount counts allocation-light status refreshes for regression tests.
	basicStatusRefreshCount int
	// fullStatusRefreshCount counts full RawNode.Status refreshes for regression tests.
	fullStatusRefreshCount int
	// These owner-only fields avoid repeating an unchanged status publication
	// after a configuration Future required an earlier refresh in the same pass.
	statusRefreshedInPass bool
	lastRefreshedBasic    raft.BasicStatus
}

type trackedFuture struct {
	future *future
	term   uint64
}

type futureResolution struct {
	kind   controlKind
	index  uint64
	term   uint64
	future *future
	result Result
	err    error
}

type controlKind uint8

const (
	controlPropose controlKind = iota + 1
	controlCampaign
	controlConfigChange
	controlTransferLeader
	controlCompactLog
	controlCaptureHashSlotSnapshot
	controlFreshStatus
	controlReadBarrier
)

type controlAction struct {
	kind           controlKind
	data           []byte
	proposalClass  ProposalClass
	future         *future
	target         NodeID
	change         ConfigChange
	compact        *logCompactionRequest
	backupSnapshot *hashSlotSnapshotRequest
	strictTransfer *strictLeaderTransferRequest
	freshStatus    *freshStatusRequest
	readBarrier    *readBarrierRequest
}

// strictLeaderTransferRequest carries one exact, timeout-bounded placement
// intent from the cluster reconciler to the owning Slot worker.
type strictLeaderTransferRequest struct {
	// ctx cancels the request before it crosses the nonblocking issue point.
	ctx context.Context
	// expectedLeader fences the actual leader observed by the reconciler.
	expectedLeader NodeID
	// expectedTerm fences the Raft term observed by the reconciler.
	expectedTerm uint64
	// expectedVoters fences the stable voter set observed by the reconciler.
	expectedVoters []NodeID
	// target is the exact preferred voter; strict placement never falls back.
	target NodeID
	// guard linearizes Controller-intent invalidation with the final issue point.
	guard PreferredLeaderTransferGuard
	// resp carries the single terminal decision or error to the caller.
	resp chan strictLeaderTransferResponse
	// state prevents cancellation, execution, and completion from winning twice.
	state atomic.Uint32
}

// strictLeaderTransferResponse is the single terminal result returned by the
// Slot worker for a strict preferred-leader request.
type strictLeaderTransferResponse struct {
	// result contains the bounded decision and any fresh Raft observation.
	result PreferredLeaderTransferResult
	// err reports cancellation or terminal Slot/runtime failure.
	err error
}

const (
	strictLeaderTransferPending uint32 = iota
	strictLeaderTransferProcessing
	strictLeaderTransferExecuting
	strictLeaderTransferDone
)

func (r *strictLeaderTransferRequest) claim() bool {
	return r != nil && r.state.CompareAndSwap(strictLeaderTransferPending, strictLeaderTransferProcessing)
}

func (r *strictLeaderTransferRequest) finish(response strictLeaderTransferResponse) {
	if r == nil {
		return
	}
	for {
		state := r.state.Load()
		if state != strictLeaderTransferProcessing && state != strictLeaderTransferExecuting {
			return
		}
		if r.state.CompareAndSwap(state, strictLeaderTransferDone) {
			r.resp <- response
			return
		}
	}
}

func (r *strictLeaderTransferRequest) cancel(err error) bool {
	if r == nil {
		return false
	}
	for {
		state := r.state.Load()
		if state == strictLeaderTransferExecuting || state == strictLeaderTransferDone {
			return false
		}
		if r.state.CompareAndSwap(state, strictLeaderTransferDone) {
			r.resp <- strictLeaderTransferResponse{err: err}
			return true
		}
	}
}

func (r *strictLeaderTransferRequest) beginExecution() bool {
	return r != nil && r.state.CompareAndSwap(strictLeaderTransferProcessing, strictLeaderTransferExecuting)
}

type logCompactionRequest struct {
	ctx      context.Context
	external bool
	resp     chan logCompactionResponse
}

type logCompactionResponse struct {
	result LogCompactionResult
	err    error
}

type hashSlotSnapshotRequest struct {
	ctx                context.Context
	hashSlot           uint16
	expectedLeaderTerm uint64
	resp               chan hashSlotSnapshotResponse
	done               atomic.Bool
}

type hashSlotSnapshotResponse struct {
	result CapturedHashSlotSnapshot
	err    error
}

func (r *hashSlotSnapshotRequest) finish(response hashSlotSnapshotResponse) bool {
	if r == nil || !r.done.CompareAndSwap(false, true) {
		if response.result.Reader != nil {
			_ = response.result.Reader.Close()
		}
		return false
	}
	r.resp <- response
	return true
}

type freshStatusRequest struct {
	ctx  context.Context
	resp chan freshStatusResponse
	done atomic.Bool
}

type freshStatusResponse struct {
	status Status
	err    error
}

func (r *freshStatusRequest) finish(response freshStatusResponse) bool {
	if r == nil || !r.done.CompareAndSwap(false, true) {
		return false
	}
	r.resp <- response
	return true
}

type applyStateEvent struct {
	observer     ApplyStateObserver
	slotID       SlotID
	commitIndex  uint64
	appliedIndex uint64
}

func (e applyStateEvent) emit() {
	if e.observer != nil {
		e.observer.SetSlotApplyState(e.slotID, e.commitIndex, e.appliedIndex)
	}
}

type leaderChangeEvent struct {
	observer      LeaderChangeObserver
	causeObserver LeaderChangeCauseObserver
	slotID        SlotID
	from          NodeID
	to            NodeID
	cause         LeaderChangeCause
}

func (e leaderChangeEvent) emit() {
	if e.from == 0 || e.to == 0 || e.from == e.to {
		return
	}
	if e.cause == "" {
		e.cause = LeaderChangeCauseElection
	}
	if e.causeObserver != nil {
		e.causeObserver.ObserveSlotLeaderChangeWithCause(e.slotID, e.from, e.to, e.cause)
		return
	}
	if e.observer != nil {
		e.observer.ObserveSlotLeaderChange(e.slotID, e.from, e.to)
	}
}

type proposalAdmissionEvent struct {
	observer ProposalAdmissionObserver
	slotID   SlotID
	class    ProposalClass
	result   string
}

func (e proposalAdmissionEvent) emit() {
	if e.observer != nil {
		e.observer.ObserveSlotProposalAdmission(e.slotID, e.class, e.result)
	}
}

func newSlot(ctx context.Context, nodeID NodeID, logger wklog.Logger, raftOpts RaftOptions, opts SlotOptions, observer SchedulerObserver, apply *applyPipeline) (_ *slot, retErr error) {
	raftOpts = NormalizeRaftOptions(raftOpts)
	progress := newRecoveryReporter(logger, nodeID, opts.ID)
	progress.report(RecoveryProgress{Stage: "open"})
	defer func() {
		if retErr != nil {
			progress.fail(retErr)
		}
	}()
	state, snapshot, memory, opened, err := openRecoverySnapshot(ctx, opts, progress.report)
	if opened != nil && opened.Reader != nil {
		defer opened.Reader.Close()
	}
	if err != nil {
		return nil, err
	}

	appliedIndex := state.AppliedIndex
	if !raft.IsEmptySnap(snapshot) {
		appliedIndex = snapshot.Metadata.Index
	} else if durableStateMachine, ok := opts.StateMachine.(DurableAppliedStateMachine); ok {
		stateMachineApplied, err := durableStateMachine.DurableAppliedIndex(ctx)
		if err != nil {
			return nil, err
		}
		if stateMachineApplied > appliedIndex {
			appliedIndex = stateMachineApplied
		}
	}
	var snapshotData []byte
	var snapshotConfigAppliedIndex uint64
	var stream io.ReadSeeker
	var streamSize int64
	if opened != nil && opened.Reader != nil {
		stream, streamSize, snapshotConfigAppliedIndex, err = startupSnapshotPayload(opened)
	} else {
		snapshotData, snapshotConfigAppliedIndex, err = decodeSlotSnapshotData(snapshot.Data)
	}
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(snapshot.Data)
	if opened != nil && opened.Reader != nil {
		digest = opened.Digest
	}
	checkpoint, reuse, err := selectRecoveryCheckpoint(ctx, nodeID, opts, state, snapshot, memory, digest, snapshotConfigAppliedIndex, progress)
	if err != nil {
		return nil, err
	}
	if reuse {
		appliedIndex = checkpoint.AppliedIndex
		memory.confState = cloneConfState(checkpoint.ConfState)
	}
	configAppliedIndex, err := restoreConfigAppliedIndex(memory, appliedIndex, state.ConfigAppliedIndex, snapshotConfigAppliedIndex)
	if err != nil {
		return nil, err
	}
	if reuse {
		configAppliedIndex = checkpoint.ConfigAppliedIndex
	}
	rawNode, err := raft.NewRawNode(&raft.Config{
		ID:                 uint64(nodeID),
		AsyncStorageWrites: true,
		ElectionTick:       raftOpts.ElectionTick,
		HeartbeatTick:      raftOpts.HeartbeatTick,
		Storage:            memory,
		Applied:            appliedIndex,
		MaxSizePerMsg:      maxSizePerMsg(raftOpts.MaxSizePerMsg),
		MaxInflightMsgs:    maxInflight(raftOpts.MaxInflight),
		CheckQuorum:        raftOpts.CheckQuorum,
		ReadOnlyOption:     raft.ReadOnlySafe,
		PreVote:            raftOpts.PreVote,
		Logger:             newEtcdRaftLogger(logger, nodeID, opts.ID),
	})
	if err != nil {
		return nil, err
	}

	g := &slot{
		clusterID:                 opts.ClusterID,
		checkpoint:                checkpoint,
		id:                        opts.ID,
		storage:                   opts.Storage,
		stateMachine:              opts.StateMachine,
		supportsBorrowedApplyData: supportsBorrowedApplyCommandData(opts.StateMachine),
		observer:                  observer,
		status: Status{
			SlotID:       opts.ID,
			NodeID:       nodeID,
			LeaderID:     NodeID(state.HardState.Vote),
			CommitIndex:  state.HardState.Commit,
			AppliedIndex: appliedIndex,
			// ConfigAppliedIndex is restored from durable metadata or already-loaded applied config entries.
			ConfigAppliedIndex: configAppliedIndex,
		},
		logger:                      logger,
		storageView:                 newStorageAdapter(opts.Storage),
		apply:                       apply,
		storageWake:                 make(chan struct{}, 1),
		rawNode:                     rawNode,
		durableAppliedIndex:         appliedIndex,
		durableConfigAppliedIndex:   configAppliedIndex,
		compactor:                   newLogCompactorForSlot(raftOpts.LogCompaction, snapshot.Metadata.Index, nodeID, opts.ID),
		maxQueuedRequests:           raftOpts.MaxQueuedRequests,
		maxQueuedControls:           raftOpts.MaxQueuedControls,
		maxQueuedBackgroundControls: raftOpts.MaxQueuedBackgroundControls,
		maxApplyingTasks:            raftOpts.MaxApplyingTasks,
	}
	g.cond = sync.NewCond(&g.mu)
	g.storageView.memory = memory
	if !raft.IsEmptySnap(snapshot) && !reuse {
		progress.report(RecoveryProgress{Stage: "snapshot_restore", SnapshotIndex: snapshot.Metadata.Index})
		snap := Snapshot{Index: snapshot.Metadata.Index, Term: snapshot.Metadata.Term, Data: snapshotData}
		if stream != nil {
			err = g.stateMachine.(StartupSnapshotRestorer).RestoreStartupSnapshot(ctx, snap, stream, streamSize, progress.report)
		} else {
			err = g.stateMachine.Restore(ctx, snap)
		}
		if err != nil {
			return nil, err
		}
		if checkpoint != nil {
			// Installation invalidates live epochs; only its completed, fenced
			// snapshot establishes a replacement anchor for the installed state.
			info, err := g.stateMachine.(CheckpointStateMachine).RecoveryState(ctx)
			if err != nil {
				return nil, err
			}
			checkpoint.LiveEpoch = info.LiveEpoch
			if err := g.stateMachine.(CheckpointStateMachine).PersistRecoveryCheckpoint(ctx, *checkpoint); err != nil {
				return nil, err
			}
		}
	}
	g.recovery = progress
	g.recoveryFrom = appliedIndex
	g.recoveryTarget = state.HardState.Commit
	if g.recoveryTarget > appliedIndex {
		progress.report(RecoveryProgress{Stage: "log_replay", TotalEntries: int64(g.recoveryTarget - appliedIndex)})
	} else {
		progress.report(RecoveryProgress{Stage: "complete"})
	}
	g.refreshStatus()
	return g, nil
}

func (g *slot) enqueueRequest(msg raftpb.Message) error {
	g.mu.Lock()
	if err := g.admissionErrLocked(); err != nil {
		g.mu.Unlock()
		return err
	}
	if queueLimitReached(g.maxQueuedRequests, len(g.requests)) {
		g.mu.Unlock()
		return ErrSlotBusy
	}
	leaderEvent := g.observeQueuedMessageLocked(msg)
	g.requests = append(g.requests, msg)
	g.mu.Unlock()
	leaderEvent.emit()
	return nil
}

func (g *slot) processRequests() bool {
	requests := g.takeRequestBatch()
	defer g.releaseRequestBatch(requests)

	before := g.rawNode.BasicStatus()
	for _, msg := range requests {
		_ = g.rawNode.Step(msg)
	}
	after := g.rawNode.BasicStatus()
	// Queue admission updates the cached status before the owner sees a higher
	// term. Compare actual owner states so that hint cannot hide leadership loss.
	if before.RaftState == raft.StateLeader && (after.RaftState != raft.StateLeader || after.Term != before.Term) {
		g.mu.Lock()
		completions := g.failLeadershipDependentLocked(ErrNotLeader)
		g.mu.Unlock()
		dispatchFutureCompletions(completions)
	}
	return len(requests) > 0
}

func (g *slot) enqueueControl(action controlAction) error {
	g.mu.Lock()
	if err := g.admissionErrLocked(); err != nil {
		g.mu.Unlock()
		return err
	}
	action.proposalClass = normalizeProposalClass(action.proposalClass)
	switch action.kind {
	case controlPropose, controlConfigChange, controlReadBarrier:
		if g.status.Role != RoleLeader {
			event := g.proposalAdmissionEventLocked(action, "not_leader")
			g.mu.Unlock()
			event.emit()
			return ErrNotLeader
		}
		if action.kind == controlConfigChange && g.hasPendingConfigChangeLocked() {
			g.mu.Unlock()
			return ErrConfigChangePending
		}
	}
	if queueLimitReached(g.maxQueuedControls, len(g.controls)) {
		event := g.proposalAdmissionEventLocked(action, "busy")
		g.mu.Unlock()
		event.emit()
		if action.kind == controlPropose {
			return fmt.Errorf("%w: %w", ErrProposalBackpressure, ErrSlotBusy)
		}
		return ErrSlotBusy
	}
	if action.kind == controlPropose &&
		action.proposalClass == ProposalClassBackground &&
		queueLimitReached(g.maxQueuedBackgroundControls, g.queuedBackgroundControls) {
		event := g.proposalAdmissionEventLocked(action, "throttled")
		g.mu.Unlock()
		event.emit()
		return fmt.Errorf("%w: %w", ErrBackgroundProposalThrottled, ErrProposalBackpressure)
	}
	if action.kind == controlPropose && action.proposalClass == ProposalClassBackground {
		g.queuedBackgroundControls++
	}
	g.controls = append(g.controls, action)
	event := g.proposalAdmissionEventLocked(action, "ok")
	g.mu.Unlock()
	event.emit()
	return nil
}

func (g *slot) processControls(ctx context.Context) bool {
	controls := g.takeControlBatch()
	defer g.releaseControlBatch(controls)

	for i := 0; i < len(controls); i++ {
		action := controls[i]
		switch action.kind {
		case controlReadBarrier:
			end := i + 1
			for end < len(controls) && controls[end].kind == controlReadBarrier {
				end++
			}
			g.issueReadBarrierBatch(controls[i:end])
			i = end - 1
		case controlPropose:
			if action.future == nil {
				continue
			}
			action.future.observeStageSince("meta_create_slot_control_wait", nil, action.future.createdAt)
			if err := g.currentErr(); err != nil {
				action.future.resolveAndDispatch(Result{}, err)
				continue
			}
			// Temporary-copy controls select opaque command bytes without adding
			// product command knowledge or changing ordinary proposal admission.
			pauseMatch := ""
			// gofail: var wkSlotProposalPauseMatch string
			// pauseMatch = wkSlotProposalPauseMatch
			if pauseMatch != "" && matchesSlotFaultCommand(action.data, pauseMatch) {
				// gofail: var wkSlotBeforeRawProposal bool
				// _ = wkSlotBeforeRawProposal
			}
			if err := g.rawNode.Propose(action.data); err != nil {
				action.future.resolveAndDispatch(Result{}, classifyRawProposalError(err, g.rawNode.BasicStatus()))
				continue
			}
			g.publishSubmittedFuture(action.future, false)
		case controlConfigChange:
			if action.future == nil {
				continue
			}
			if err := g.currentErr(); err != nil {
				action.future.resolveAndDispatch(Result{}, err)
				continue
			}
			cc, err := toRaftConfChange(action.change)
			if err != nil {
				action.future.resolveAndDispatch(Result{}, err)
				continue
			}
			if err := g.rawNode.ProposeConfChange(cc); err != nil {
				action.future.resolveAndDispatch(Result{}, err)
				continue
			}
			g.publishSubmittedFuture(action.future, true)
		case controlCampaign:
			_ = g.rawNode.Campaign()
		case controlTransferLeader:
			if action.strictTransfer != nil {
				request := action.strictTransfer
				if !request.claim() {
					continue
				}
				if err := request.ctx.Err(); err != nil {
					request.finish(strictLeaderTransferResponse{err: err})
					continue
				}
				status := g.rawNode.Status()
				target, decision := selectStrictLeaderTransferTarget(
					status,
					request.expectedLeader,
					request.expectedTerm,
					request.expectedVoters,
					request.target,
				)
				result := PreferredLeaderTransferResult{
					Decision:         decision,
					ObservedLeaderID: NodeID(status.Lead),
					ObservedTerm:     status.Term,
					RaftObserved:     true,
				}
				if target == 0 {
					request.finish(strictLeaderTransferResponse{result: result})
					continue
				}
				if err := request.ctx.Err(); err != nil {
					result.Decision = ""
					request.finish(strictLeaderTransferResponse{result: result, err: err})
					continue
				}
				g.executeStrictLeaderTransfer(request, target, result)
				continue
			}
			target := selectLeaderTransferTransferee(g.rawNode.Status(), action.target)
			if target != 0 {
				g.expectLeaderTransfer(target)
				g.rawNode.TransferLeader(uint64(target))
			}
		case controlCompactLog:
			func() {
				if action.compact == nil {
					return
				}
				if err := action.compact.ctx.Err(); err != nil {
					action.compact.resp <- logCompactionResponse{err: err}
					return
				}
				owner := g.beginOwnerStorage(0, ownerOtherCompaction)
				defer owner.end()
				if err := g.waitStorageIdle(action.compact.ctx, owner); err != nil {
					action.compact.resp <- logCompactionResponse{err: err}
					return
				}
				if err := g.fenceAsyncCompaction(action.compact.ctx); err != nil {
					action.compact.resp <- logCompactionResponse{err: err}
					return
				}
				if err := g.currentErr(); err != nil {
					action.compact.resp <- logCompactionResponse{err: err}
					return
				}
				applied := g.appliedIndex()
				var result LogCompactionResult
				var err error
				if action.compact.external {
					result = LogCompactionResult{
						NodeID:       g.nodeID(),
						SlotID:       g.id,
						AppliedIndex: applied,
					}
					if applied == 0 {
						err = ErrHashSlotSnapshotUnavailable
					} else {
						err = g.compactLogAt(action.compact.ctx, applied, true)
						if err == nil {
							result.Compacted = true
							result.AfterSnapshotIndex = applied
							g.compactor.recordSnapshot(applied)
						}
					}
				} else {
					result, err = g.compactLogManually(action.compact.ctx, applied)
				}
				action.compact.resp <- logCompactionResponse{result: result, err: err}
			}()
		case controlCaptureHashSlotSnapshot:
			func() {
				request := action.backupSnapshot
				if request == nil || request.done.Load() {
					return
				}
				if err := request.ctx.Err(); err != nil {
					request.finish(hashSlotSnapshotResponse{err: err})
					return
				}
				owner := g.beginOwnerStorage(0, ownerOtherCapture)
				defer owner.end()
				if err := g.waitStorageIdle(request.ctx, owner); err != nil {
					request.finish(hashSlotSnapshotResponse{err: err})
					return
				}
				if err := g.currentErr(); err != nil {
					request.finish(hashSlotSnapshotResponse{err: err})
					return
				}
				status := g.rawNode.Status()
				if status.ID != uint64(g.nodeID()) ||
					status.Lead != uint64(g.nodeID()) ||
					status.Term != request.expectedLeaderTerm ||
					status.RaftState != raft.StateLeader {
					request.finish(hashSlotSnapshotResponse{err: ErrNotLeader})
					return
				}
				snapshotter, ok := g.stateMachine.(HashSlotSnapshotter)
				if !ok {
					request.finish(hashSlotSnapshotResponse{err: ErrHashSlotSnapshotUnsupported})
					return
				}
				applied := g.appliedIndex()
				if applied == 0 {
					request.finish(hashSlotSnapshotResponse{err: ErrHashSlotSnapshotUnavailable})
					return
				}
				commit := g.rawNode.Status().Commit
				if commit == 0 || commit != applied {
					request.finish(hashSlotSnapshotResponse{err: ErrHashSlotSnapshotUnavailable})
					return
				}
				appliedTerm, err := g.storageView.memory.Term(applied)
				if err != nil {
					request.finish(hashSlotSnapshotResponse{err: err})
					return
				}
				reader, err := snapshotter.OpenHashSlotSnapshot(request.ctx, request.hashSlot)
				if err != nil {
					request.finish(hashSlotSnapshotResponse{err: err})
					return
				}
				request.finish(hashSlotSnapshotResponse{result: CapturedHashSlotSnapshot{
					SlotID:               g.id,
					HashSlot:             request.hashSlot,
					AppliedIndex:         applied,
					CommitIndex:          commit,
					AppliedTerm:          appliedTerm,
					LeaderTerm:           status.Term,
					CapturedAtUnixMillis: time.Now().UTC().UnixMilli(),
					Reader:               reader,
				}})
			}()
		case controlFreshStatus:
			request := action.freshStatus
			if request == nil || request.done.Load() {
				continue
			}
			if err := request.ctx.Err(); err != nil {
				request.finish(freshStatusResponse{err: err})
				continue
			}
			if err := g.currentErr(); err != nil {
				request.finish(freshStatusResponse{err: err})
				continue
			}
			g.refreshFullStatus()
			status, err := g.statusSnapshot()
			request.finish(freshStatusResponse{status: status, err: err})
		}
	}
	return len(controls) > 0
}

func classifyRawProposalError(err error, status raft.BasicStatus) error {
	if !errors.Is(err, raft.ErrProposalDropped) {
		return err
	}
	// etcd/raft uses one dropped-proposal error for both leadership changes and
	// the leader's uncommitted-entry budget. Preserve that distinction so the
	// cluster proposer retries elections/transfers without hiding backpressure.
	if status.RaftState != raft.StateLeader || status.LeadTransferee != 0 {
		return ErrNotLeader
	}
	return ErrProposalBackpressure
}

func (g *slot) executeStrictLeaderTransfer(request *strictLeaderTransferRequest, target NodeID, result PreferredLeaderTransferResult) {
	if g == nil || request == nil || target == 0 {
		return
	}
	started := false
	var terminalErr error
	current := request.guard != nil && request.guard.ExecuteIfCurrent(func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if err := g.admissionErrLocked(); err != nil {
			terminalErr = err
			return
		}
		if request.ctx.Err() != nil || !request.beginExecution() {
			return
		}
		g.expectLeaderTransferLocked(target)
		g.rawNode.TransferLeader(uint64(target))
		started = true
	})
	if !current {
		result.Decision = PreferredLeaderTransferStaleIntent
		request.finish(strictLeaderTransferResponse{result: result})
		return
	}
	if terminalErr != nil {
		result.Decision = ""
		request.finish(strictLeaderTransferResponse{result: result, err: terminalErr})
		return
	}
	if started {
		result.Decision = PreferredLeaderTransferStarted
		request.finish(strictLeaderTransferResponse{result: result})
		return
	}
	if err := request.ctx.Err(); err != nil {
		result.Decision = ""
		request.finish(strictLeaderTransferResponse{result: result, err: err})
		return
	}
	result.Decision = PreferredLeaderTransferStaleIntent
	request.finish(strictLeaderTransferResponse{result: result})
}

// publishSubmittedFuture transfers a selected control to the tracked FIFO under
// the terminal fence. The borrowed active batch preserves the exact close cause;
// completion callbacks are dispatched only after releasing mu.
func (g *slot) publishSubmittedFuture(fut *future, config bool) {
	g.mu.Lock()
	err := g.admissionErrLocked()
	if err == nil {
		if config {
			g.submittedConfigs = append(g.submittedConfigs, fut)
			if cap(g.submittedConfigs) > cap(g.submittedConfigsBase) && cap(g.submittedConfigs) <= 64 {
				g.submittedConfigsBase = g.submittedConfigs[:0]
			}
		} else {
			g.submittedProposals = append(g.submittedProposals, fut)
			if cap(g.submittedProposals) > cap(g.submittedProposalsBase) && cap(g.submittedProposals) <= 64 {
				g.submittedProposalsBase = g.submittedProposals[:0]
			}
		}
	}
	g.mu.Unlock()
	if err != nil {
		fut.resolveAndDispatch(Result{}, err)
	}
}

func (g *slot) takeRequestBatch() []raftpb.Message {
	g.mu.Lock()
	defer g.mu.Unlock()

	batch := g.requests
	g.requestCount += len(batch)
	g.requests = g.requestWorkBuf[:0]
	g.requestWorkBuf = nil
	return batch
}

func (g *slot) releaseRequestBatch(batch []raftpb.Message) {
	g.mu.Lock()
	defer g.mu.Unlock()
	clear(batch)
	g.requestWorkBuf = batch[:0]
}

func (g *slot) takeControlBatch() []controlAction {
	g.mu.Lock()
	defer g.mu.Unlock()

	batch := g.controls
	g.queuedBackgroundControls = 0
	g.controls = g.controlWorkBuf[:0]
	g.controlWorkBuf = nil
	g.activeControls = batch
	return batch
}

func (g *slot) releaseControlBatch(batch []controlAction) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.activeControls = nil
	clear(batch)
	g.controlWorkBuf = batch[:0]
}

func (g *slot) hasPendingConfigChangeLocked() bool {
	if len(g.submittedConfigs) > 0 || len(g.pendingConfigs) > 0 {
		return true
	}
	for _, action := range g.controls {
		if action.kind == controlConfigChange {
			return true
		}
	}
	return false
}

func (g *slot) takeResolutionBuffer() []futureResolution {
	g.mu.Lock()
	defer g.mu.Unlock()

	buf := g.resolutionBuf[:0]
	g.resolutionBuf = nil
	return buf
}

func (g *slot) releaseResolutionBuffer(buf []futureResolution) {
	g.mu.Lock()
	defer g.mu.Unlock()
	clear(buf)
	g.resolutionBuf = buf[:0]
}

func (g *slot) markTickPending() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tickPending = true
}

func (g *slot) processTick() bool {
	g.mu.Lock()
	defer g.mu.Unlock()

	if !g.tickPending {
		return false
	}
	g.tickPending = false
	g.tickCount++
	g.rawNode.Tick()
	return true
}

func (g *slot) processReady(ctx context.Context, transport Transport) (bool, bool) {
	return g.processReadyWithBatch(ctx, transport, nil)
}

func (g *slot) processReadyWithBatch(ctx context.Context, transport Transport, batchTx *batchTransport) (bool, bool) {
	completed := g.drainStorageCompletions()
	if !g.shouldProcess() {
		return completed, false
	}
	if !g.rawNode.HasReady() {
		g.compactAfterStorage()
		return completed, false
	}
	// A full per-Slot count can be checked without accepting or retaining Ready.
	// Node/byte limits and legal oversized work keep their existing fallback.
	if g.storagePipeline != nil && g.storagePipeline.budget.slotCountFull(g) {
		g.setStorageCountPaused(true)
		return completed, false
	}
	ready := g.rawNode.Ready()
	// Bind the submitted FIFO now: a later term change may admit different
	// Futures before this Ready's physical write completes.
	proposals, configs := countTrackedReadyEntries(ready.Entries)
	g.ensurePendingProposalCapacity(proposals)
	g.ensurePendingConfigCapacity(configs)
	g.trackReadyEntries(ready.Entries)
	if g.readBarrierTracing {
		g.observeReadStatesProduced(ready.ReadStates)
	}
	// A fresh proof for already durable-applied history need not wait for an
	// unrelated newer append. Refresh actual owner state before accepting it.
	if len(ready.ReadStates) > 0 {
		g.refreshStatus()
		g.acceptReadStates(ready.ReadStates)
		g.flushNextReadWaveIfIdle()
	}
	var appendMsg, applyMsg raftpb.Message
	var hasAppend, hasApply bool
	network := ready.Messages[:0]
	for _, m := range ready.Messages {
		switch m.Type {
		case raftpb.MsgStorageAppend:
			appendMsg = m
			hasAppend = true
		case raftpb.MsgStorageApply:
			applyMsg = m
			hasApply = true
		default:
			network = append(network, m)
		}
	}
	if batchTx != nil {
		if len(network) > 0 {
			batchTx.envelopes = appendWrappedMessagesWithPayloadMode(batchTx.envelopes, g.id, network, !transportOwnsReadyMessagePayloads(transport))
		}
	} else {
		g.sendReadyMessages(ctx, network, transport)
	}
	if !hasAppend && !hasApply {
		return true, g.rawNode.HasReady()
	}
	accepted := g.rawNode.BasicStatus()
	work := g.storagePipeline.acquireWork()
	work.slot = g
	work.transport = transport
	work.commitBefore = accepted.Commit
	work.acceptedTerm = accepted.Term
	work.append = appendMsg
	work.hasAppend = hasAppend
	work.apply = applyMsg
	work.hasApply = hasApply
	defer func() {
		if work != nil {
			g.storagePipeline.releaseWork(work)
		}
	}()
	charge := storageReadyCharge(ready)
	synchronous := readyRequiresSynchronousApply(ready)
	var rejectMask, otherMask uint8
	var rejectOut *uint8
	if g.readBarrierTracing {
		rejectOut = &rejectMask
		if charge > storageSlotBytes {
			otherMask |= ownerOtherOversize
		}
		if !raft.IsEmptySnap(ready.Snapshot) {
			otherMask |= ownerOtherSnapshot
			otherMask &^= ownerOtherOversize
		}
		if synchronous && raft.IsEmptySnap(ready.Snapshot) {
			otherMask |= ownerOtherConfig
		}
		if g.storagePipeline == nil || g.apply == nil {
			otherMask |= ownerOtherEmbedding
		}
	}
	for _, entry := range ready.Entries {
		if entry.Type != raftpb.EntryNormal {
			synchronous = true
			if g.readBarrierTracing {
				otherMask |= ownerOtherConfig
			}
			break
		}
	}
	if !synchronous && g.storagePipeline != nil && g.apply != nil {
		parts := storageAppendPart
		if work.hasApply {
			parts |= storageApplyPart
		}
		if lease, ok := g.storagePipeline.budget.reserveIntoWithReason(&work.inlineLease, g, charge, parts, rejectOut); ok {
			work.lease = lease
			work.armParts(parts)
			work.cloneMessagesIntoInline()
			if err := g.storagePipeline.enqueue(work); err != nil {
				work.retire()
				work = nil
				g.fail(err)
				return true, false
			}
			work = nil
			return true, g.rawNode.HasReady()
		}
	}
	owner := g.beginOwnerStorage(rejectMask, otherMask)
	defer owner.end()
	// Ready has already been accepted upstream. Borrow exactly this Ready while
	// joining prior work; neither clone an oversized payload nor accept another.
	if err := g.waitStorageIdle(ctx, owner); err != nil {
		g.fail(err)
		return true, false
	}
	if synchronous {
		// Fence any in-flight async compaction before incoming MsgSnap restore
		// or synchronous ConfChange application so durable/in-memory snapshot
		// state never races membership transitions.
		if err := g.fenceAsyncCompaction(ctx); err != nil {
			g.fail(err)
			return true, false
		}
	}
	if !g.shouldProcess() {
		return true, false
	}
	owner.setStage(ownerStageWork)
	persist, err := g.runStorageAppend(ctx, work, owner)
	if err != nil {
		g.fail(err)
		return true, false
	}
	if err = g.storageView.applyReadyToMemory(persist); err != nil {
		g.fail(err)
		return true, false
	}
	applied := raft.Ready{}
	if work.hasAppend && work.append.Snapshot != nil {
		applied.Snapshot = *work.append.Snapshot
	}
	if work.hasApply {
		applied.CommittedEntries = work.apply.Entries
	}
	if !raft.IsEmptySnap(applied.Snapshot) || len(applied.CommittedEntries) > 0 {
		g.processReadySynchronously(ctx, applied, owner)
	}
	if !g.shouldProcess() {
		return true, false
	}
	owner.setStage(ownerStageNone)
	if work.hasAppend {
		g.deliverStorageResponses(ctx, work.append.Responses, transport)
	}
	if work.hasApply {
		g.deliverStorageResponses(ctx, work.apply.Responses, transport)
	}
	owner.end()
	g.compactAfterStorage()
	if !g.rawNode.HasReady() && g.takeCampaignAfterReady() {
		_ = g.rawNode.Campaign()
	}
	return true, g.rawNode.HasReady()
}

func (g *slot) processReadySynchronously(ctx context.Context, ready raft.Ready, owner *ownerStorageToken) (bool, bool) {
	prior := owner.setStage(ownerStageDrain)
	err := g.waitApplyIdle(ctx)
	owner.setStage(prior)
	if err != nil {
		return true, false
	}
	if !g.shouldProcess() {
		return true, false
	}

	lastApplied := g.appliedIndex()
	appliedBeforeReady := lastApplied
	resolutions := g.takeResolutionBuffer()
	defer func() {
		g.releaseResolutionBuffer(resolutions)
	}()
	if !raft.IsEmptySnap(ready.Snapshot) {
		snapshotData, snapshotConfigAppliedIndex, err := decodeSlotSnapshotData(ready.Snapshot.Data)
		if err != nil {
			g.fail(err)
			return true, false
		}
		if err := g.stateMachine.Restore(ctx, Snapshot{
			Index: ready.Snapshot.Metadata.Index,
			Term:  ready.Snapshot.Metadata.Term,
			Data:  snapshotData,
		}); err != nil {
			g.fail(err)
			return true, false
		}
		g.recordConfigChangeApplied(snapshotConfigAppliedIndex)
		lastApplied = ready.Snapshot.Metadata.Index
		if err := g.resetCheckpointAnchor(ctx, ready.Snapshot, snapshotConfigAppliedIndex); err != nil {
			g.fail(err)
			return true, false
		}
	}

	batchSM, canBatch := g.stateMachine.(BatchStateMachine)
	var configChanged bool
	resolutions, configChanged = g.applyCommittedEntries(ctx, [][]raftpb.Entry{ready.CommittedEntries}, &lastApplied, resolutions, batchSM, canBatch)
	if g.hasFatalErr() {
		return true, false
	}

	if lastApplied > appliedBeforeReady {
		started := time.Now()
		err := g.markApplied(ctx, lastApplied)
		g.observeResolutionFutures(resolutions, "meta_create_slot_mark_applied", err, time.Since(started))
		if err != nil {
			g.fail(err)
			return true, false
		}
		if err := g.persistConfigAppliedIndex(ctx, lastApplied); err != nil {
			g.fail(err)
			return true, false
		}
		g.setDurableAppliedIndex(lastApplied)
	}

	if configChanged {
		// A successful configuration Future publishes the new membership too.
		// Ordinary Ready work still shares the owner pass's basic refresh.
		g.refreshFullStatus()
	}
	g.completeResolutions(resolutions)
	requeue := g.rawNode.HasReady()
	// Snapshot compaction belongs to the owner only after local storage
	// responses are consumed; applying entries alone is not the whole fence.
	g.mu.Lock()
	g.compactionPending = true
	g.compactionRefresh = g.compactionRefresh || configChanged
	g.mu.Unlock()
	return true, requeue || g.rawNode.HasReady()
}

func (g *slot) markApplied(ctx context.Context, index uint64) error {
	if durableStateMachine, ok := g.stateMachine.(DurableAppliedStateMachine); ok {
		durableIndex, err := durableStateMachine.DurableAppliedIndex(ctx)
		if err != nil {
			return err
		}
		if durableIndex > index {
			return fmt.Errorf("multiraft: state-machine applied index %d exceeds Slot applied index %d", durableIndex, index)
		}
		if durableIndex == index {
			return nil
		}
	}
	return g.storage.MarkApplied(ctx, index)
}

func (g *slot) logCompactionWarning(err error, applied uint64) {
	if g == nil || g.logger == nil || err == nil {
		return
	}
	g.logger.Warn("slot raft log compaction failed",
		wklog.SlotID(uint64(g.id)),
		wklog.Uint64("appliedIndex", applied),
		wklog.Error(err),
	)
}

func (g *slot) applyCommittedEntries(
	ctx context.Context,
	entryGroups [][]raftpb.Entry,
	lastApplied *uint64,
	resolutions []futureResolution,
	batchSM BatchStateMachine,
	canBatch bool,
) ([]futureResolution, bool) {
	// Reuse bounded Slot-owned scratch buffers for contiguous normal entries.
	batchEntries := g.applyBatchEntries[:0]
	proofValues := g.applyProofValues[:0]
	var lastCertified uint64
	if g.checkpoint != nil {
		lastCertified = g.checkpoint.AppliedIndex
	}
	var configChanged bool
	defer func() {
		clear(batchEntries)
		if cap(batchEntries) <= maxRetainedApplyScratchCap {
			g.applyBatchEntries = batchEntries[:0]
		} else {
			g.applyBatchEntries = nil
		}
		clear(proofValues)
		if cap(proofValues) <= maxRetainedApplyScratchCap {
			g.applyProofValues = proofValues[:0]
		} else {
			g.applyProofValues = nil
		}
		clear(g.applyBatchProofs)
		if cap(g.applyBatchProofs) <= maxRetainedApplyScratchCap {
			g.applyBatchProofs = g.applyBatchProofs[:0]
		} else {
			g.applyBatchProofs = nil
		}
		clear(g.applyCommands)
		if cap(g.applyCommands) <= maxRetainedApplyScratchCap {
			g.applyCommands = g.applyCommands[:0]
		} else {
			g.applyCommands = nil
		}
		clear(g.applyFutures)
		if cap(g.applyFutures) <= maxRetainedApplyScratchCap {
			g.applyFutures = g.applyFutures[:0]
		} else {
			g.applyFutures = nil
		}
	}()

	for _, entries := range entryGroups {
		for _, entry := range entries {
			*lastApplied = entry.Index
			switch entry.Type {
			case raftpb.EntryNormal:
				if err := g.advanceCheckpointInPlace(entry); err != nil {
					g.fail(err)
					return resolutions, configChanged
				}
				if len(entry.Data) == 0 {
					continue
				}
				batchEntries = append(batchEntries, entry)
				if g.checkpoint != nil {
					proofValues = append(proofValues, *g.checkpoint)
				}
				continue
			case raftpb.EntryConfChange:
				// Flush pending normal entries before processing conf change.
				var ok bool
				resolutions, ok = g.flushApplyBatch(ctx, batchEntries, proofValues, resolutions, batchSM, canBatch, &lastCertified)
				clear(batchEntries)
				batchEntries = batchEntries[:0]
				clear(proofValues)
				proofValues = proofValues[:0]
				if !ok {
					return resolutions, configChanged
				}
				var cc raftpb.ConfChange
				if err := cc.Unmarshal(entry.Data); err != nil {
					resolutions = append(resolutions, futureResolution{
						kind:  controlConfigChange,
						index: entry.Index,
						term:  entry.Term,
						err:   err,
					})
					continue
				}
				latest := g.rawNode.ApplyConfChange(cc)
				g.storageView.memory.confState = cloneConfState(*latest)
				configChanged = true
				g.recordConfigChangeApplied(entry.Index)
				resolutions = append(resolutions, futureResolution{
					kind:  controlConfigChange,
					index: entry.Index,
					term:  entry.Term,
					result: Result{
						Index: entry.Index,
						Term:  entry.Term,
					},
				})
			case raftpb.EntryConfChangeV2:
				// Flush pending normal entries before processing conf change.
				var ok bool
				resolutions, ok = g.flushApplyBatch(ctx, batchEntries, proofValues, resolutions, batchSM, canBatch, &lastCertified)
				clear(batchEntries)
				batchEntries = batchEntries[:0]
				clear(proofValues)
				proofValues = proofValues[:0]
				if !ok {
					return resolutions, configChanged
				}
				var cc raftpb.ConfChangeV2
				if err := cc.Unmarshal(entry.Data); err != nil {
					resolutions = append(resolutions, futureResolution{
						kind:  controlConfigChange,
						index: entry.Index,
						term:  entry.Term,
						err:   err,
					})
					continue
				}
				latest := g.rawNode.ApplyConfChange(cc)
				g.storageView.memory.confState = cloneConfState(*latest)
				configChanged = true
				g.recordConfigChangeApplied(entry.Index)
				resolutions = append(resolutions, futureResolution{
					kind:  controlConfigChange,
					index: entry.Index,
					term:  entry.Term,
					result: Result{
						Index: entry.Index,
						Term:  entry.Term,
					},
				})
			}
			if err := g.advanceCheckpointInPlace(entry); err != nil {
				g.fail(err)
				return resolutions, configChanged
			}
		}
	}
	// Flush any remaining normal entries, then certify a config/noop-only tail.
	var ok bool
	resolutions, ok = g.flushApplyBatch(ctx, batchEntries, proofValues, resolutions, batchSM, canBatch, &lastCertified)
	if ok && g.checkpoint != nil && g.checkpoint.AppliedIndex > lastCertified {
		if err := g.stateMachine.(CheckpointStateMachine).PersistRecoveryCheckpoint(ctx, *g.checkpoint); err != nil {
			g.fail(err)
		}
	}
	return resolutions, configChanged
}

func (g *slot) flushApplyBatch(
	ctx context.Context,
	batchEntries []raftpb.Entry,
	proofValues []RecoveryCheckpoint,
	resolutions []futureResolution,
	batchSM BatchStateMachine,
	canBatch bool,
	lastCertified *uint64,
) ([]futureResolution, bool) {
	if len(batchEntries) == 0 {
		return resolutions, true
	}
	hasProofs := len(proofValues) == len(batchEntries)
	var batchProofs []*RecoveryCheckpoint
	if hasProofs {
		if cap(g.applyBatchProofs) >= len(batchEntries) {
			batchProofs = g.applyBatchProofs[:len(batchEntries)]
		} else {
			batchProofs = make([]*RecoveryCheckpoint, len(batchEntries))
			g.applyBatchProofs = batchProofs
		}
		for i := range proofValues {
			batchProofs[i] = &proofValues[i]
		}
	}

	if !canBatch || len(batchEntries) == 1 {
		// Fall back to one-by-one Apply.
		for i, entry := range batchEntries {
			fut := g.proposalFuture(entry.Index, entry.Term)
			if fut != nil {
				fut.observeStageSince("meta_create_slot_raft_commit_wait", nil, fut.trackedAt)
			}
			hashSlot, data, err := decodeProposalPayload(entry.Data)
			if err != nil {
				g.resolveProposal(entry.Index, entry.Term, Result{
					Index: entry.Index,
					Term:  entry.Term,
				}, err)
				g.fail(err)
				return resolutions, false
			}
			applyCtx := ctx
			if fut != nil && len(fut.observers) > 0 {
				applyCtx = withProposalStageObservers(ctx, fut.observers)
			}
			var cp *RecoveryCheckpoint
			if hasProofs {
				cp = batchProofs[i]
			}
			var started time.Time
			if fut != nil && len(fut.observers) > 0 {
				started = time.Now()
			}
			result, err := g.stateMachine.Apply(applyCtx, Command{
				Checkpoint: cp,
				SlotID:     g.id,
				HashSlot:   hashSlot,
				Index:      entry.Index,
				Term:       entry.Term,
				Data:       data,
			})
			if fut != nil && len(fut.observers) > 0 {
				fut.observeStage("meta_create_slot_fsm_apply", err, time.Since(started))
			}
			if err != nil {
				g.resolveProposal(entry.Index, entry.Term, Result{
					Index: entry.Index,
					Term:  entry.Term,
					Data:  result,
				}, err)
				g.fail(err)
				return resolutions, false
			}
			resolutions = append(resolutions, futureResolution{
				kind:   controlPropose,
				index:  entry.Index,
				term:   entry.Term,
				future: fut,
				result: Result{
					Index: entry.Index,
					Term:  entry.Term,
					Data:  result,
				},
			})
			*lastCertified = entry.Index
		}
		return resolutions, true
	}

	// Batched apply.
	var cmds []Command
	if cap(g.applyCommands) >= len(batchEntries) {
		cmds = g.applyCommands[:len(batchEntries)]
	} else {
		cmds = make([]Command, len(batchEntries))
		g.applyCommands = cmds
	}
	futures := g.proposalFuturesInto(batchEntries, g.applyFutures)
	g.applyFutures = futures
	for i, entry := range batchEntries {
		hashSlot, data, err := decodeProposalPayload(entry.Data)
		if err != nil {
			g.resolveProposal(entry.Index, entry.Term, Result{
				Index: entry.Index,
				Term:  entry.Term,
			}, err)
			g.fail(err)
			return resolutions, false
		}
		var cp *RecoveryCheckpoint
		if hasProofs {
			cp = batchProofs[i]
		}
		cmds[i] = Command{
			Checkpoint: cp,
			SlotID:     g.id,
			HashSlot:   hashSlot,
			Index:      entry.Index,
			Term:       entry.Term,
			Data:       data,
		}
	}
	hasObserver := false
	for _, f := range futures {
		if f != nil && len(f.observers) > 0 {
			hasObserver = true
			f.observeStageSince("meta_create_slot_raft_commit_wait", nil, f.trackedAt)
		}
	}
	applyCtx := ctx
	var started time.Time
	if hasObserver {
		applyCtx = withProposalStageObservers(ctx, proposalStageObserversFromFutures(futures))
		started = time.Now()
	}
	results, err := batchSM.ApplyBatch(applyCtx, cmds)
	if hasObserver {
		observeFutures(futures, "meta_create_slot_fsm_apply", err, time.Since(started))
	}
	if err != nil {
		// Resolve the last entry and fail the slot.
		last := batchEntries[len(batchEntries)-1]
		g.resolveProposal(last.Index, last.Term, Result{
			Index: last.Index,
			Term:  last.Term,
		}, err)
		g.fail(err)
		return resolutions, false
	}
	*lastCertified = batchEntries[len(batchEntries)-1].Index
	for i, entry := range batchEntries {
		var data []byte
		if i < len(results) {
			data = results[i]
		}
		resolutions = append(resolutions, futureResolution{
			kind:   controlPropose,
			index:  entry.Index,
			term:   entry.Term,
			future: futures[i],
			result: Result{
				Index: entry.Index,
				Term:  entry.Term,
				Data:  data,
			},
		})
	}
	return resolutions, true
}

// proposalEnvelopeSize is [hashSlot:2][createdAtMS:8] before the Slot FSM command.
const proposalEnvelopeSize = 10

func decodeProposalPayload(data []byte) (uint16, []byte, error) {
	if len(data) < proposalEnvelopeSize {
		return 0, nil, fmt.Errorf("proposal payload too short: %d", len(data))
	}
	return binary.BigEndian.Uint16(data[:2]), data[proposalEnvelopeSize:], nil
}

func (g *slot) completeResolutions(resolutions []futureResolution) {
	for _, resolution := range resolutions {
		switch resolution.kind {
		case controlPropose:
			g.resolveProposal(resolution.index, resolution.term, resolution.result, resolution.err)
		case controlConfigChange:
			g.resolveConfig(resolution.index, resolution.term, resolution.result, resolution.err)
		}
	}
}

func (g *slot) proposalFuture(index, term uint64) *future {
	g.mu.Lock()
	defer g.mu.Unlock()

	pending, ok := g.pendingProposals[index]
	if !ok || pending.term != term {
		return nil
	}
	return pending.future
}

func (g *slot) proposalFutures(entries []raftpb.Entry) []*future {
	return g.proposalFuturesInto(entries, nil)
}

func (g *slot) proposalFuturesInto(entries []raftpb.Entry, dst []*future) []*future {
	var futures []*future
	if cap(dst) >= len(entries) {
		futures = dst[:len(entries)]
		clear(futures)
	} else {
		futures = make([]*future, len(entries))
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	for i, entry := range entries {
		pending, ok := g.pendingProposals[entry.Index]
		if ok && pending.term == entry.Term {
			futures[i] = pending.future
		}
	}
	return futures
}

func (g *slot) observeResolutionFutures(resolutions []futureResolution, stage string, err error, d time.Duration) {
	for _, resolution := range resolutions {
		if resolution.kind == controlPropose && resolution.future != nil {
			resolution.future.observeStage(stage, err, d)
		}
	}
}

func observeFutures(futures []*future, stage string, err error, d time.Duration) {
	for _, future := range futures {
		if future != nil {
			future.observeStage(stage, err, d)
		}
	}
}

func observeFuturesSince(futures []*future, stage string, err error, started func(*future) time.Time) {
	for _, future := range futures {
		if future == nil {
			continue
		}
		future.observeStageSince(stage, err, started(future))
	}
}

func proposalStageObserversFromFutures(futures []*future) []ProposalStageObserver {
	var observers []ProposalStageObserver
	for _, future := range futures {
		if future == nil || len(future.observers) == 0 {
			continue
		}
		observers = append(observers, future.observers...)
	}
	return observers
}

func (g *slot) refreshStatus() {
	if g.needsFullStatusRefresh() {
		g.refreshFullStatus()
		return
	}
	g.refreshBasicStatus()
}

// refreshStatusAfterPass preserves a refresh for tick-only work, but does not
// repeat an earlier publication when its projected fields are still current.
// It is owner-only; upstream Applied is excluded because public applied status
// is published separately from the durable FSM watermark.
func (g *slot) refreshStatusAfterPass() {
	st := g.rawNode.BasicStatus()
	last := g.lastRefreshedBasic
	if !g.statusRefreshedInPass || g.needsFullStatusRefresh() ||
		st.Term != last.Term || st.Commit != last.Commit || st.Lead != last.Lead || st.RaftState != last.RaftState {
		g.refreshStatus()
	}
}

func (g *slot) needsFullStatusRefresh() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return !g.votersInitialized || g.votersDirty || g.needsLearnerProgressRefreshLocked()
}

// refreshBasicStatus updates volatile Raft status without cloning tracker progress.
func (g *slot) refreshBasicStatus() {
	st := g.rawNode.BasicStatus()
	g.lastRefreshedBasic, g.statusRefreshedInPass = st, true
	g.mu.Lock()
	g.basicStatusRefreshCount++
	leaderEvent, applyEvent, completions := g.applyBasicStatusLocked(st)
	g.mu.Unlock()
	dispatchFutureCompletions(completions)
	leaderEvent.emit()
	applyEvent.emit()
}

// refreshFullStatus updates voter membership and basic status from RawNode.Status.
func (g *slot) refreshFullStatus() {
	st := g.rawNode.Status()
	g.lastRefreshedBasic, g.statusRefreshedInPass = st.BasicStatus, true
	g.mu.Lock()
	g.fullStatusRefreshCount++
	g.votersInitialized = true
	g.votersDirty = false
	g.status.CurrentVoters = currentVotersFromRaftStatus(st)
	g.status.CurrentLearners = currentLearnersFromRaftStatus(st)
	g.status.ConfState = confStateFromRaftStatus(st)
	g.status.Progress = progressFromRaftStatus(st)
	leaderEvent, applyEvent, completions := g.applyBasicStatusLocked(st.BasicStatus)
	g.mu.Unlock()
	dispatchFutureCompletions(completions)
	leaderEvent.emit()
	applyEvent.emit()
}

func (g *slot) refreshDurableAppliedStatus() {
	g.mu.Lock()
	g.status.AppliedIndex = g.durableAppliedIndex
	applyEvent := g.applyStateEventLocked(g.status.CommitIndex, g.durableAppliedIndex)
	g.mu.Unlock()
	applyEvent.emit()
}

func (g *slot) applyBasicStatusLocked(st raft.BasicStatus) (leaderChangeEvent, applyStateEvent, []futureCompletion) {
	prevRole := g.status.Role
	nextRole := mapRole(st.RaftState)
	nextLeader := NodeID(st.Lead)
	if nextLeader == 0 && nextRole == RoleLeader {
		nextLeader = g.status.NodeID
	}
	leaderEvent := g.setLeaderIDLocked(nextLeader)
	g.status.Term = st.Term
	g.status.CommitIndex = st.Commit
	g.status.AppliedIndex = g.durableAppliedIndex
	g.status.Role = nextRole
	g.completeReadBarriersLocked()
	applyEvent := g.applyStateEventLocked(st.Commit, g.durableAppliedIndex)
	var completions []futureCompletion
	if prevRole == RoleLeader && g.status.Role != RoleLeader {
		completions = g.failLeadershipDependentLocked(ErrNotLeader)
	}
	return leaderEvent, applyEvent, completions
}

func (g *slot) needsLearnerProgressRefreshLocked() bool {
	return g.status.Role == RoleLeader && len(g.status.CurrentLearners) > 0
}

func (g *slot) recordConfigChangeApplied(index uint64) {
	if index == 0 {
		return
	}
	g.mu.Lock()
	if index > g.status.ConfigAppliedIndex {
		g.status.ConfigAppliedIndex = index
	}
	g.votersDirty = true
	g.mu.Unlock()
}

func (g *slot) requestCampaignAfterReady() {
	g.mu.Lock()
	g.campaignAfterReady = true
	g.mu.Unlock()
}

func (g *slot) takeCampaignAfterReady() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.campaignAfterReady {
		return false
	}
	g.campaignAfterReady = false
	return true
}

func currentVotersFromRaftStatus(st raft.Status) []NodeID {
	ids := st.Config.Voters.IDs()
	if len(ids) == 0 {
		return nil
	}
	voters := make([]NodeID, 0, len(ids))
	for id := range ids {
		voters = append(voters, NodeID(id))
	}
	sort.Slice(voters, func(i, j int) bool {
		return voters[i] < voters[j]
	})
	return voters
}

func currentLearnersFromRaftStatus(st raft.Status) []NodeID {
	if len(st.Config.Learners) == 0 {
		return nil
	}
	learners := make([]NodeID, 0, len(st.Config.Learners))
	for id := range st.Config.Learners {
		learners = append(learners, NodeID(id))
	}
	sort.Slice(learners, func(i, j int) bool {
		return learners[i] < learners[j]
	})
	return learners
}

func confStateFromRaftStatus(st raft.Status) raftpb.ConfState {
	return raftpb.ConfState{
		Voters:         sortedRaftIDs(st.Config.Voters[0]),
		VotersOutgoing: sortedRaftIDs(st.Config.Voters[1]),
		Learners:       sortedRaftIDs(st.Config.Learners),
		LearnersNext:   sortedRaftIDs(st.Config.LearnersNext),
		AutoLeave:      st.Config.AutoLeave,
	}
}

func sortedRaftIDs(ids map[uint64]struct{}) []uint64 {
	if len(ids) == 0 {
		return nil
	}
	out := make([]uint64, 0, len(ids))
	for id := range ids {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i] < out[j]
	})
	return out
}

func progressFromRaftStatus(st raft.Status) map[NodeID]PeerProgress {
	if len(st.Progress) == 0 {
		return nil
	}
	progress := make(map[NodeID]PeerProgress, len(st.Progress))
	for id, peer := range st.Progress {
		progress[NodeID(id)] = PeerProgress{
			Match: peer.Match,
			Next:  peer.Next,
			State: peer.State.String(),
		}
	}
	return progress
}

func restoreConfigAppliedIndex(memory *loadedMemoryStorage, appliedIndex uint64, durableConfigAppliedIndex uint64, snapshotConfigAppliedIndex uint64) (uint64, error) {
	if appliedIndex == 0 {
		return 0, nil
	}
	first, err := memory.FirstIndex()
	if err != nil {
		return 0, err
	}
	last, err := memory.LastIndex()
	if err != nil {
		return 0, err
	}
	if last > appliedIndex {
		last = appliedIndex
	}
	if last >= first {
		entries, err := memory.Entries(first, last+1, maxSizePerMsg(0))
		if err != nil {
			if !errors.Is(err, raft.ErrCompacted) && !errors.Is(err, raft.ErrUnavailable) {
				return 0, err
			}
		} else {
			for i := len(entries) - 1; i >= 0; i-- {
				if isConfigChangeEntry(entries[i]) {
					return entries[i].Index, nil
				}
			}
		}
	}
	return latestValidConfigAppliedIndex(appliedIndex, durableConfigAppliedIndex, snapshotConfigAppliedIndex), nil
}

func isConfigChangeEntry(entry raftpb.Entry) bool {
	return entry.Type == raftpb.EntryConfChange || entry.Type == raftpb.EntryConfChangeV2
}

func latestValidConfigAppliedIndex(appliedIndex uint64, indexes ...uint64) uint64 {
	var latest uint64
	for _, index := range indexes {
		if index == 0 || index > appliedIndex || index <= latest {
			continue
		}
		latest = index
	}
	return latest
}

const (
	slotSnapshotDataMagic           = "WKSLOTSN"
	slotSnapshotDataVersion    byte = 1
	slotSnapshotDataHeaderSize      = len(slotSnapshotDataMagic) + 1 + 8
)

func encodeSlotSnapshotData(payload []byte, configAppliedIndex uint64) []byte {
	out := make([]byte, 0, slotSnapshotDataHeaderSize+len(payload))
	out = append(out, slotSnapshotDataMagic...)
	out = append(out, slotSnapshotDataVersion)
	out = binary.BigEndian.AppendUint64(out, configAppliedIndex)
	out = append(out, payload...)
	return out
}

// stampSlotSnapshotDataHeader writes the slot snapshot envelope header into
// prefixed[:slotSnapshotDataHeaderSize] in place without copying the payload.
// If prefixed is shorter than slotSnapshotDataHeaderSize it falls back to
// encodeSlotSnapshotData.
func stampSlotSnapshotDataHeader(prefixed []byte, configAppliedIndex uint64) []byte {
	if len(prefixed) < slotSnapshotDataHeaderSize {
		return encodeSlotSnapshotData(prefixed, configAppliedIndex)
	}
	copy(prefixed[:len(slotSnapshotDataMagic)], slotSnapshotDataMagic)
	prefixed[len(slotSnapshotDataMagic)] = slotSnapshotDataVersion
	binary.BigEndian.PutUint64(prefixed[len(slotSnapshotDataMagic)+1:slotSnapshotDataHeaderSize], configAppliedIndex)
	return prefixed
}

func supportsBorrowedApplyCommandData(sm StateMachine) bool {
	if bsm, ok := sm.(BorrowedApplyCommandStateMachine); ok {
		return bsm.SupportsBorrowedApplyCommandData()
	}
	return false
}

func decodeSlotSnapshotData(data []byte) ([]byte, uint64, error) {
	if !bytes.HasPrefix(data, []byte(slotSnapshotDataMagic)) {
		return data, 0, nil
	}
	if len(data) < slotSnapshotDataHeaderSize {
		return nil, 0, fmt.Errorf("slot snapshot data envelope too short: %d", len(data))
	}
	version := data[len(slotSnapshotDataMagic)]
	if version != slotSnapshotDataVersion {
		return nil, 0, fmt.Errorf("slot snapshot data envelope version %d unsupported", version)
	}
	configAppliedIndex := binary.BigEndian.Uint64(data[len(slotSnapshotDataMagic)+1 : slotSnapshotDataHeaderSize])
	return data[slotSnapshotDataHeaderSize:], configAppliedIndex, nil
}

func selectLeaderTransferTransferee(st raft.Status, preferred NodeID) NodeID {
	voters := st.Config.Voters.IDs()
	if len(voters) == 0 {
		return 0
	}
	lead := st.Lead
	requiredMatch := st.Commit
	isEligible := func(id uint64) bool {
		if id == 0 || id == lead {
			return false
		}
		if _, ok := voters[id]; !ok {
			return false
		}
		progress, ok := st.Progress[id]
		return ok && progress.Match >= requiredMatch
	}
	if isEligible(uint64(preferred)) {
		return preferred
	}

	var selected uint64
	var selectedMatch uint64
	for id := range voters {
		if !isEligible(id) {
			continue
		}
		match := st.Progress[id].Match
		if selected == 0 || match > selectedMatch || (match == selectedMatch && id < selected) {
			selected = id
			selectedMatch = match
		}
	}
	return NodeID(selected)
}

// selectStrictLeaderTransferTarget returns preferred only when the caller's
// leader fence still matches and preferred is a caught-up voter. Unlike the
// operator-facing advisory transfer path, it never falls back to another
// voter; steady-state placement reconciliation must retain the valid current
// leader when the preferred voter cannot safely lead yet.
func selectStrictLeaderTransferTarget(st raft.Status, expectedLeader NodeID, expectedTerm uint64, expectedVoters []NodeID, preferred NodeID) (NodeID, PreferredLeaderTransferDecision) {
	if expectedLeader == 0 || preferred == 0 || preferred == expectedLeader ||
		st.ID != uint64(expectedLeader) || st.Lead != uint64(expectedLeader) ||
		st.Term != expectedTerm || st.RaftState != raft.StateLeader {
		return 0, PreferredLeaderTransferStaleIntent
	}
	if st.LeadTransferee != 0 {
		return 0, PreferredLeaderTransferInProgress
	}
	if len(st.Config.Voters[1]) != 0 {
		return 0, PreferredLeaderTransferJointConfig
	}
	currentVoters := st.Config.Voters[0]
	if len(currentVoters) != len(expectedVoters) {
		return 0, PreferredLeaderTransferVoterMismatch
	}
	for i, voter := range expectedVoters {
		if voter == 0 {
			return 0, PreferredLeaderTransferVoterMismatch
		}
		for _, previous := range expectedVoters[:i] {
			if previous == voter {
				return 0, PreferredLeaderTransferVoterMismatch
			}
		}
		if _, ok := currentVoters[uint64(voter)]; !ok {
			return 0, PreferredLeaderTransferVoterMismatch
		}
	}
	if _, ok := st.Config.Voters.IDs()[uint64(preferred)]; !ok {
		return 0, PreferredLeaderTransferVoterMismatch
	}
	progress, ok := st.Progress[uint64(preferred)]
	if !ok || !progress.RecentActive {
		return 0, PreferredLeaderTransferPreferredInactive
	}
	if progress.Match < st.Commit {
		return 0, PreferredLeaderTransferPreferredLagging
	}
	return preferred, PreferredLeaderTransferStarted
}

func (g *slot) appliedIndex() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.durableAppliedIndex
}

func (g *slot) setDurableAppliedIndex(index uint64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.recovery != nil && g.recoveryTarget > g.recoveryFrom {
		done := index
		if done > g.recoveryTarget {
			done = g.recoveryTarget
		}
		if done >= g.recoveryFrom {
			stage := "log_replay"
			if done == g.recoveryTarget {
				stage = "complete"
			}
			g.recovery.report(RecoveryProgress{Stage: stage, Entries: int64(done - g.recoveryFrom), TotalEntries: int64(g.recoveryTarget - g.recoveryFrom)})
		}
	}
	if index > g.durableAppliedIndex {
		g.durableAppliedIndex = index
	}
	g.status.AppliedIndex = g.durableAppliedIndex
	g.completeReadBarriersLocked()
}

func (g *slot) pendingConfigAppliedIndex(lastApplied uint64) uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	index := g.status.ConfigAppliedIndex
	if index == 0 || index > lastApplied || index <= g.durableConfigAppliedIndex {
		return 0
	}
	return index
}

func (g *slot) configAppliedIndexForSnapshot(applied uint64) uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	index := g.status.ConfigAppliedIndex
	if index == 0 || index > applied {
		return 0
	}
	return index
}

func (g *slot) setDurableConfigAppliedIndex(index uint64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if index > g.durableConfigAppliedIndex {
		g.durableConfigAppliedIndex = index
	}
}

func (g *slot) persistConfigAppliedIndex(ctx context.Context, lastApplied uint64) error {
	index := g.pendingConfigAppliedIndex(lastApplied)
	if index == 0 {
		return nil
	}
	if storage, ok := g.storage.(ConfigAppliedIndexStorage); ok {
		if err := storage.MarkConfigApplied(ctx, index); err != nil {
			return err
		}
	}
	g.setDurableConfigAppliedIndex(index)
	return nil
}

func (g *slot) nodeID() NodeID {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.status.NodeID
}

func (g *slot) leaderSummary() (LeaderSummary, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return LeaderSummary{}, ErrSlotClosed
	}
	if g.fatalErr != nil {
		return LeaderSummary{}, g.fatalErr
	}
	return LeaderSummary{
		SlotID:   g.status.SlotID,
		NodeID:   g.status.NodeID,
		LeaderID: g.status.LeaderID,
		Term:     g.status.Term,
		Role:     g.status.Role,
	}, nil
}

func (g *slot) statusSnapshot() (Status, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return Status{}, ErrSlotClosed
	}
	if g.fatalErr != nil {
		return Status{}, g.fatalErr
	}
	status := g.status
	status.CurrentVoters = append([]NodeID(nil), g.status.CurrentVoters...)
	status.CurrentLearners = append([]NodeID(nil), g.status.CurrentLearners...)
	status.ConfState = cloneConfState(g.status.ConfState)
	if len(g.status.Progress) > 0 {
		status.Progress = make(map[NodeID]PeerProgress, len(g.status.Progress))
		for id, progress := range g.status.Progress {
			status.Progress[id] = progress
		}
	}
	return status, nil
}

func (g *slot) admissionErrLocked() error {
	if g.closed {
		return ErrSlotClosed
	}
	if g.fatalErr != nil {
		return g.fatalErr
	}
	return nil
}

func (g *slot) observeQueuedMessageLocked(msg raftpb.Message) leaderChangeEvent {
	if msg.Term <= g.status.Term {
		return leaderChangeEvent{}
	}

	g.status.Term = msg.Term
	g.status.Role = RoleFollower

	switch msg.Type {
	case raftpb.MsgApp, raftpb.MsgHeartbeat, raftpb.MsgSnap:
		return g.setLeaderIDLocked(NodeID(msg.From))
	default:
		return g.setLeaderIDLocked(0)
	}
}

func (g *slot) setLeaderIDLocked(next NodeID) leaderChangeEvent {
	prev := g.status.LeaderID
	g.status.LeaderID = next
	eventFrom := prev
	if next != 0 {
		if eventFrom == 0 {
			eventFrom = g.lastKnownLeaderID
		}
		g.lastKnownLeaderID = next
	}
	cause := g.leaderChangeCauseLocked(eventFrom, next)
	observer, _ := g.observer.(LeaderChangeObserver)
	causeObserver, _ := g.observer.(LeaderChangeCauseObserver)
	return leaderChangeEvent{
		observer:      observer,
		causeObserver: causeObserver,
		slotID:        g.id,
		from:          eventFrom,
		to:            next,
		cause:         cause,
	}
}

func (g *slot) expectLeaderTransfer(target NodeID) {
	if target == 0 {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.expectLeaderTransferLocked(target)
}

func (g *slot) expectLeaderTransferLocked(target NodeID) {
	if target == 0 {
		return
	}
	g.pendingLeaderTransferTarget = target
}

func (g *slot) leaderChangeCauseLocked(from, to NodeID) LeaderChangeCause {
	cause := LeaderChangeCauseElection
	if to == 0 || from == to {
		return cause
	}
	if g.pendingLeaderTransferTarget == to {
		if from != 0 {
			cause = LeaderChangeCausePlannedTransfer
		}
		g.pendingLeaderTransferTarget = 0
		return cause
	}
	if from != 0 {
		g.pendingLeaderTransferTarget = 0
	}
	return cause
}

func (g *slot) applyStateEventLocked(commitIndex, appliedIndex uint64) applyStateEvent {
	observer, _ := g.observer.(ApplyStateObserver)
	return applyStateEvent{
		observer:     observer,
		slotID:       g.id,
		commitIndex:  commitIndex,
		appliedIndex: appliedIndex,
	}
}

func (g *slot) proposalAdmissionEventLocked(action controlAction, result string) proposalAdmissionEvent {
	if action.kind != controlPropose {
		return proposalAdmissionEvent{}
	}
	observer, _ := g.observer.(ProposalAdmissionObserver)
	return proposalAdmissionEvent{
		observer: observer,
		slotID:   g.id,
		class:    action.proposalClass,
		result:   result,
	}
}

func (g *slot) shouldProcess() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.admissionErrLocked() == nil
}

func (g *slot) beginProcessing() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.admissionErrLocked() != nil {
		return false
	}
	if g.processing {
		return false
	}
	g.processing = true
	return true
}

func (g *slot) finishProcessing() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.processing = false
	if g.cond != nil {
		g.cond.Broadcast()
	}
}

func (g *slot) beginApply() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.admissionErrLocked(); err != nil {
		return err
	}
	if queueLimitReached(g.maxApplyingTasks, g.applying) {
		return ErrSlotBusy
	}
	g.applying++
	return nil
}

func (g *slot) finishApply() {
	g.mu.Lock()
	if g.applying > 0 {
		g.applying--
	}
	if g.cond != nil {
		g.cond.Broadcast()
	}
	wake := g.storageWake
	g.mu.Unlock()
	if wake != nil {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}

func (g *slot) waitIdleLocked() {
	for g.processing || g.applying > 0 || g.storageTasks > 0 || g.compactionInFlight {
		g.cond.Wait()
	}
}

func (g *slot) proposalsQuiescent() bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.processing || len(g.submittedProposals) > 0 || len(g.pendingProposals) > 0 {
		return false
	}
	for _, action := range g.controls {
		if action.kind == controlPropose {
			return false
		}
	}
	return true
}

func (g *slot) waitApplyIdle(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var stop chan struct{}
	if done := ctx.Done(); done != nil {
		stop = make(chan struct{})
		goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskSlotConditionWaiter, func() {
			select {
			case <-done:
				g.mu.Lock()
				if g.cond != nil {
					g.cond.Broadcast()
				}
				g.mu.Unlock()
			case <-stop:
			}
		})
		defer close(stop)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for g.applying > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		g.cond.Wait()
	}
	return ctx.Err()
}

func (g *slot) currentErr() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.admissionErrLocked()
}

func (g *slot) hasFatalErr() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.fatalErr != nil
}

func (g *slot) fail(err error) {
	if g.recovery != nil {
		g.recovery.fail(err)
	}
	g.mu.Lock()
	if err == nil || g.closed || g.fatalErr != nil {
		g.mu.Unlock()
		return
	}
	g.fatalErr = err
	g.cancelAsyncCompactionLocked()
	g.retireStorageCompletionsLocked()
	completions := g.failPendingLocked(err)
	g.mu.Unlock()
	dispatchFutureCompletions(completions)
}

func countTrackedReadyEntries(entries []raftpb.Entry) (proposalCount, configCount int) {
	for _, entry := range entries {
		switch entry.Type {
		case raftpb.EntryNormal:
			if len(entry.Data) > 0 {
				proposalCount++
			}
		case raftpb.EntryConfChange:
			configCount++
		case raftpb.EntryConfChangeV2:
			configCount++
		}
	}
	return proposalCount, configCount
}

func readyRequiresSynchronousApply(ready raft.Ready) bool {
	if !raft.IsEmptySnap(ready.Snapshot) {
		return true
	}
	for _, entry := range ready.CommittedEntries {
		if entry.Type == raftpb.EntryConfChange || entry.Type == raftpb.EntryConfChangeV2 {
			return true
		}
	}
	return false
}

func cloneEntries(entries []raftpb.Entry) []raftpb.Entry {
	if len(entries) == 0 {
		return nil
	}
	out := make([]raftpb.Entry, len(entries))
	for i, entry := range entries {
		out[i] = cloneEntry(entry, true)
	}
	return out
}

func (g *slot) ensurePendingProposalCapacity(additional int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.pendingProposals, g.pendingProposalCap = ensureTrackedFutureMapCapacity(
		g.pendingProposals,
		g.pendingProposalCap,
		additional,
	)
}

func (g *slot) ensurePendingConfigCapacity(additional int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.pendingConfigs, g.pendingConfigCap = ensureTrackedFutureMapCapacity(
		g.pendingConfigs,
		g.pendingConfigCap,
		additional,
	)
}

func ensureTrackedFutureMapCapacity(
	current map[uint64]trackedFuture,
	currentCap int,
	additional int,
) (map[uint64]trackedFuture, int) {
	if additional <= 0 {
		if current == nil {
			return nil, 0
		}
		if currentCap < len(current) {
			currentCap = len(current)
		}
		return current, currentCap
	}

	required := len(current) + additional
	if current == nil {
		return make(map[uint64]trackedFuture, required), required
	}
	if currentCap >= required {
		return current, currentCap
	}

	nextCap := currentCap * 2
	if nextCap < required {
		nextCap = required
	}
	resized := make(map[uint64]trackedFuture, nextCap)
	for index, pending := range current {
		resized[index] = pending
	}
	return resized, nextCap
}

func (g *slot) trackReadyEntries(entries []raftpb.Entry) {
	g.mu.Lock()
	defer g.mu.Unlock()

	for _, entry := range entries {
		switch entry.Type {
		case raftpb.EntryNormal:
			if len(entry.Data) == 0 || len(g.submittedProposals) == 0 {
				continue
			}
			if g.pendingProposals == nil {
				g.pendingProposals = make(map[uint64]trackedFuture)
			}
			fut := g.submittedProposals[0]
			fut.trackedAt = time.Now()
			g.pendingProposals[entry.Index] = trackedFuture{
				future: fut,
				term:   entry.Term,
			}
			g.submittedProposals = popSubmittedFuture(g.submittedProposals, &g.submittedProposalsBase)
		case raftpb.EntryConfChange, raftpb.EntryConfChangeV2:
			if len(g.submittedConfigs) == 0 {
				continue
			}
			if g.pendingConfigs == nil {
				g.pendingConfigs = make(map[uint64]trackedFuture)
			}
			g.pendingConfigs[entry.Index] = trackedFuture{
				future: g.submittedConfigs[0],
				term:   entry.Term,
			}
			g.submittedConfigs = popSubmittedFuture(g.submittedConfigs, &g.submittedConfigsBase)
		}
	}
}

// popSubmittedFuture clears the consumed head slot immediately (preserving zero
// retention in the backing slice) and reclaims the bounded base backing slice
// once the queue drains so steady-state proposals avoid reallocations.
func popSubmittedFuture(q []*future, base *[]*future) []*future {
	if len(q) == 0 {
		return q
	}
	q[0] = nil
	if len(q) > 1 {
		return q[1:]
	}
	if cap(*base) > 0 && cap(*base) <= 64 {
		return (*base)[:0]
	}
	*base = nil
	return q[:0]
}

func (g *slot) resolveProposal(index, term uint64, result Result, err error) {
	g.mu.Lock()

	pending, ok := g.pendingProposals[index]
	if !ok || pending.term != term {
		g.mu.Unlock()
		return
	}
	delete(g.pendingProposals, index)
	fut := pending.future
	g.mu.Unlock()
	g.observeSlotProposal(fut)
	if fut != nil {
		fut.resolveAndDispatch(result, err)
	}
}

func (g *slot) failPending(err error) {
	g.mu.Lock()
	completions := g.failPendingLocked(err)
	g.mu.Unlock()
	dispatchFutureCompletions(completions)
}

func (g *slot) failPendingLocked(err error) []futureCompletion {
	if g.closed || g.fatalErr != nil {
		g.failReadBarriersLocked(err)
	} else {
		g.failUnconfirmedReadCallersLocked(err)
	}
	completions := make([]futureCompletion, 0, len(g.submittedProposals)+len(g.submittedConfigs)+len(g.pendingProposals)+len(g.pendingConfigs))
	terminal := g.closed || g.fatalErr != nil
	if terminal {
		for _, action := range g.activeControls {
			if action.future != nil {
				if completion := action.future.resolve(Result{}, err); completion.future != nil {
					completions = append(completions, completion)
				}
			}
		}
	}
	for i := range g.controls {
		if terminal && g.controls[i].future != nil {
			if completion := g.controls[i].future.resolve(Result{}, err); completion.future != nil {
				completions = append(completions, completion)
			}
			// Terminal proposal controls cannot enter RawNode. Release queued
			// references without clearing the concurrently borrowed batch.
			g.controls[i].future = nil
			g.controls[i].data = nil
			g.controls[i].change.Context = nil
		}
		if g.controls[i].readBarrier != nil {
			g.controls[i].readBarrier.finish(err)
			g.controls[i].readBarrier.releaseWorker()
			g.controls[i].readBarrier = nil
		}
		if g.controls[i].strictTransfer != nil {
			g.controls[i].strictTransfer.cancel(err)
		}
		if g.controls[i].backupSnapshot != nil {
			g.controls[i].backupSnapshot.finish(hashSlotSnapshotResponse{err: err})
		}
		if g.controls[i].freshStatus != nil {
			g.controls[i].freshStatus.finish(freshStatusResponse{err: err})
		}
	}
	for _, fut := range g.submittedProposals {
		if completion := fut.resolve(Result{}, err); completion.future != nil {
			completions = append(completions, completion)
		}
	}
	for _, fut := range g.submittedConfigs {
		if completion := fut.resolve(Result{}, err); completion.future != nil {
			completions = append(completions, completion)
		}
	}
	for index, pending := range g.pendingProposals {
		if completion := pending.future.resolve(Result{}, err); completion.future != nil {
			completions = append(completions, completion)
		}
		delete(g.pendingProposals, index)
	}
	for index, pending := range g.pendingConfigs {
		if completion := pending.future.resolve(Result{}, err); completion.future != nil {
			completions = append(completions, completion)
		}
		delete(g.pendingConfigs, index)
	}
	g.submittedProposals = nil
	g.submittedProposalsBase = nil
	g.submittedConfigs = nil
	g.submittedConfigsBase = nil
	return completions
}

func (g *slot) failLeadershipDependentLocked(err error) []futureCompletion {
	if err != nil {
		g.failReadBarriersLocked(err)
	}
	if err == nil {
		return nil
	}
	completions := make([]futureCompletion, 0, len(g.submittedProposals)+len(g.submittedConfigs)+len(g.pendingProposals)+len(g.pendingConfigs))
	for _, fut := range g.submittedProposals {
		if completion := fut.resolve(Result{}, err); completion.future != nil {
			completions = append(completions, completion)
		}
	}
	for _, fut := range g.submittedConfigs {
		if completion := fut.resolve(Result{}, err); completion.future != nil {
			completions = append(completions, completion)
		}
	}
	for index, pending := range g.pendingProposals {
		if completion := pending.future.resolve(Result{}, err); completion.future != nil {
			completions = append(completions, completion)
		}
		delete(g.pendingProposals, index)
	}
	for index, pending := range g.pendingConfigs {
		if completion := pending.future.resolve(Result{}, err); completion.future != nil {
			completions = append(completions, completion)
		}
		delete(g.pendingConfigs, index)
	}
	g.submittedProposals = nil
	g.submittedProposalsBase = nil
	g.submittedConfigs = nil
	g.submittedConfigsBase = nil
	return completions
}

func (g *slot) resolveConfig(index, term uint64, result Result, err error) {
	g.mu.Lock()
	pending, ok := g.pendingConfigs[index]
	if !ok || pending.term != term {
		g.mu.Unlock()
		return
	}
	delete(g.pendingConfigs, index)
	g.mu.Unlock()
	pending.future.resolveAndDispatch(result, err)
}

func (g *slot) observeSlotProposal(fut *future) {
	if g == nil || fut == nil || fut.createdAt.IsZero() {
		return
	}
	observer, ok := g.observer.(ProposalObserver)
	if !ok || observer == nil {
		return
	}
	observer.ObserveSlotProposal(g.id, time.Since(fut.createdAt))
}

// matchesSlotFaultCommand accepts a temporary hex selector because gofail v0.2
// string parsing cannot preserve escaped quotes in opaque JSON command bytes.
// Empty ordinary selectors never invoke it. Invalid selectors match no command.
func matchesSlotFaultCommand(data []byte, selector string) bool {
	needle, err := hex.DecodeString(selector)
	return err == nil && len(needle) > 0 && bytes.Contains(data, needle)
}

func wrapMessages(slotID SlotID, messages []raftpb.Message) []Envelope {
	return wrapMessagesInto(nil, slotID, messages)
}

func wrapMessagesInto(dst []Envelope, slotID SlotID, messages []raftpb.Message) []Envelope {
	return wrapMessagesIntoWithPayloadMode(dst, slotID, messages, true)
}

func wrapMessagesIntoForTransport(dst []Envelope, slotID SlotID, messages []raftpb.Message, transport Transport) []Envelope {
	return wrapMessagesIntoWithPayloadMode(dst, slotID, messages, !transportOwnsReadyMessagePayloads(transport))
}

func transportOwnsReadyMessagePayloads(transport Transport) bool {
	owner, ok := transport.(ReadyMessagePayloadOwner)
	return ok && owner.OwnsReadyMessagePayloads()
}

func wrapMessagesIntoWithPayloadMode(dst []Envelope, slotID SlotID, messages []raftpb.Message, clonePayloads bool) []Envelope {
	return appendWrappedMessagesWithPayloadMode(dst[:0], slotID, messages, clonePayloads)
}

func appendWrappedMessagesWithPayloadMode(out []Envelope, slotID SlotID, messages []raftpb.Message, clonePayloads bool) []Envelope {
	// Exact temporary command loss keeps heartbeats, voting and the ordinary
	// Raft retry path. The empty ordinary selector adds no payload inspection.
	dropMatch := ""
	// gofail: var wkSlotAppendDropMatch string
	// dropMatch = wkSlotAppendDropMatch
	for _, msg := range messages {
		matched := false
		if dropMatch != "" && msg.Type == raftpb.MsgApp {
			for _, entry := range msg.Entries {
				if matchesSlotFaultCommand(entry.Data, dropMatch) {
					matched = true
					break
				}
			}
		}
		if matched {
			// gofail: var wkSlotDroppedAppend bool
			// if wkSlotDroppedAppend {
			//     continue
			// }
		}
		out = append(out, Envelope{
			SlotID:  slotID,
			Message: cloneMessage(msg, clonePayloads),
		})
	}
	return out
}

func cloneMessage(msg raftpb.Message, clonePayloads bool) raftpb.Message {
	cloned := msg
	if len(msg.Context) > 0 && (clonePayloads || (msg.Type != raftpb.MsgHeartbeat && msg.Type != raftpb.MsgHeartbeatResp)) {
		cloned.Context = append([]byte(nil), msg.Context...)
	}
	if len(msg.Entries) > 0 {
		cloned.Entries = make([]raftpb.Entry, len(msg.Entries))
		if clonePayloads && len(msg.Entries) > 1 {
			totalData := 0
			for i := range msg.Entries {
				totalData += len(msg.Entries[i].Data)
			}
			var dataSlab []byte
			if totalData > 0 {
				dataSlab = make([]byte, totalData)
			}
			off := 0
			for i, entry := range msg.Entries {
				cloned.Entries[i] = entry
				if len(entry.Data) > 0 {
					n := copy(dataSlab[off:], entry.Data)
					cloned.Entries[i].Data = dataSlab[off : off+n : off+n]
					off += n
				}
			}
		} else {
			for i, entry := range msg.Entries {
				cloned.Entries[i] = cloneEntry(entry, clonePayloads)
			}
		}
	}
	if msg.Snapshot != nil {
		snap := cloneSnapshot(*msg.Snapshot, clonePayloads)
		cloned.Snapshot = &snap
	}
	if len(msg.Responses) > 0 {
		cloned.Responses = make([]raftpb.Message, len(msg.Responses))
		for i, response := range msg.Responses {
			cloned.Responses[i] = cloneMessage(response, clonePayloads)
		}
	}
	return cloned
}

func cloneEntry(entry raftpb.Entry, clonePayloads bool) raftpb.Entry {
	cloned := entry
	if clonePayloads && len(entry.Data) > 0 {
		cloned.Data = append([]byte(nil), entry.Data...)
	}
	return cloned
}

func cloneSnapshot(snapshot raftpb.Snapshot, clonePayloads bool) raftpb.Snapshot {
	cloned := snapshot
	if clonePayloads && len(snapshot.Data) > 0 {
		cloned.Data = append([]byte(nil), snapshot.Data...)
	}
	cloned.Metadata.ConfState = cloneConfState(snapshot.Metadata.ConfState)
	return cloned
}

func cloneConfState(state raftpb.ConfState) raftpb.ConfState {
	cloned := state
	if len(state.Voters) > 0 {
		cloned.Voters = append([]uint64(nil), state.Voters...)
	}
	if len(state.Learners) > 0 {
		cloned.Learners = append([]uint64(nil), state.Learners...)
	}
	if len(state.VotersOutgoing) > 0 {
		cloned.VotersOutgoing = append([]uint64(nil), state.VotersOutgoing...)
	}
	if len(state.LearnersNext) > 0 {
		cloned.LearnersNext = append([]uint64(nil), state.LearnersNext...)
	}
	return cloned
}

func mapRole(state raft.StateType) Role {
	switch state {
	case raft.StateLeader:
		return RoleLeader
	case raft.StateCandidate:
		return RoleCandidate
	default:
		return RoleFollower
	}
}

func maxSizePerMsg(v uint64) uint64 {
	if v == 0 {
		return math.MaxUint64
	}
	return v
}

func maxInflight(v int) int {
	if v <= 0 {
		return 256
	}
	return v
}

func queueLimitReached(limit, current int) bool {
	return limit > 0 && current >= limit
}

func toRaftConfChange(change ConfigChange) (raftpb.ConfChange, error) {
	cc := raftpb.ConfChange{
		NodeID:  uint64(change.NodeID),
		Context: append([]byte(nil), change.Context...),
	}

	switch change.Type {
	case AddVoter:
		cc.Type = raftpb.ConfChangeAddNode
	case RemoveVoter:
		cc.Type = raftpb.ConfChangeRemoveNode
	case AddLearner:
		cc.Type = raftpb.ConfChangeAddLearnerNode
	case PromoteLearner:
		cc.Type = raftpb.ConfChangeAddNode
	default:
		return raftpb.ConfChange{}, errNotImplemented
	}
	return cc, nil
}
