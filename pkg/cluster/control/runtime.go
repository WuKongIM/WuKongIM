package control

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	controller "github.com/WuKongIM/WuKongIM/pkg/controller"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/wklog"
	"go.etcd.io/raft/v3/raftpb"
)

// RuntimeRole declares how the local control runtime participates in Controller.
type RuntimeRole string

const (
	// RuntimeRoleVoter runs Controller Raft and serves authoritative state.
	RuntimeRoleVoter RuntimeRole = "voter"
	// RuntimeRoleMirror mirrors Controller state from Controller voters.
	RuntimeRoleMirror RuntimeRole = "mirror"
)

// RuntimeVoter identifies one Controller voter endpoint.
type RuntimeVoter struct {
	// NodeID is the stable non-zero node identity of the Controller voter.
	NodeID uint64
	// Addr is the cluster RPC address used to reach this Controller voter.
	Addr string
}

// RuntimeConfig wires a Controller-backed control runtime.
type RuntimeConfig struct {
	// NodeID is the local node identity.
	NodeID uint64
	// Addr is the local cluster RPC address.
	Addr string
	// StateDir stores Controller state and Raft files.
	StateDir string
	// ClusterID is the stable cluster identity.
	ClusterID string
	// Role declares voter or mirror behavior.
	Role RuntimeRole
	// Voters lists Controller Raft voters.
	Voters []RuntimeVoter
	// AllowBootstrap permits this node to initialize a new Controller Raft log.
	AllowBootstrap bool
	// InitialSlotCount is the number of physical slots created during bootstrap.
	InitialSlotCount uint32
	// HashSlotCount is the number of logical hash slots in the initial table.
	HashSlotCount uint16
	// ReplicaCount is the desired replica count for each physical slot.
	ReplicaCount uint16
	// TickInterval controls Controller Raft ticking.
	TickInterval time.Duration
	// RaftTransport sends Controller Raft messages.
	RaftTransport controller.Transport
	// RaftObserver receives local Controller Raft queue metrics.
	RaftObserver controller.RaftObserver
	// TaskTransitionObserver receives task edges after applied metadata is persisted.
	TaskTransitionObserver controller.TaskTransitionObserver
	// SyncClient mirrors Controller state for non-voter nodes.
	SyncClient *controller.SyncClient
	// SyncPeers resolves Controller state sync endpoints for mirror nodes.
	SyncPeers controller.PeerPicker
	// PresenceCapabilityProbe checks exact running members before new durable formats.
	PresenceCapabilityProbe controller.PresenceCapabilityProbe
	// ChannelPromiseCapabilityProbe asks exact running members for their Channel
	// replication protocol before one-way activation of authority promises.
	ChannelPromiseCapabilityProbe controller.ChannelPromiseCapabilityProbe
	// TaskClient forwards task writes and creation intents to the current Controller leader.
	TaskClient *TaskClient
	// ControlWriteClient forwards generic control writes to the current Controller leader.
	ControlWriteClient *ControlWriteClient
	// HealthReportTTL bounds how long adapted node health reports remain fresh.
	HealthReportTTL time.Duration
	// Now returns timestamps used for Controller commands.
	Now func() time.Time
	// Logger receives structured Controller lifecycle and Raft diagnostics.
	Logger wklog.Logger
}

// Runtime adapts the root Controller runtime facade to control.Controller.
type Runtime struct {
	cfg         RuntimeConfig
	backend     *controller.Runtime
	taskClient  *TaskClient
	writeClient *ControlWriteClient

	mu                  sync.RWMutex
	snapshot            Snapshot
	snapshotPresenceSeq uint64
	// hashSlotsRevision tracks the last revision at which the hash-slot mapping
	// table itself changed so unrelated Controller revisions do not falsely
	// invalidate in-flight Slot reads with ErrReadStaleRoute.
	hashSlotsRevision uint64
	// hashSlotsSeq records the highest controller hash-slot sequence observed.
	hashSlotsSeq        uint64
	hashSlotsCount      uint16
	hashSlotsRanges     []HashSlotRange
	watch               chan SnapshotEvent
	watchWake           chan struct{}
	backendWake         <-chan struct{}
	wakeWatchActive     atomic.Bool
	snapshotWatchActive atomic.Bool
	publisher           *snapshotWatchPublisher

	watchCancel context.CancelFunc
	watchWG     sync.WaitGroup
}

// NewRuntime creates a Controller-backed control runtime.
func NewRuntime(cfg RuntimeConfig) (*Runtime, error) {
	backend, err := controller.NewRuntime(controller.RuntimeConfig{
		NodeID:                        cfg.NodeID,
		Addr:                          cfg.Addr,
		StateDir:                      cfg.StateDir,
		ClusterID:                     cfg.ClusterID,
		Role:                          controller.RuntimeRole(cfg.Role),
		Voters:                        runtimeFacadeVoters(cfg.Voters),
		AllowBootstrap:                cfg.AllowBootstrap,
		InitialSlotCount:              cfg.InitialSlotCount,
		HashSlotCount:                 cfg.HashSlotCount,
		ReplicaCount:                  cfg.ReplicaCount,
		TickInterval:                  cfg.TickInterval,
		RaftTransport:                 cfg.RaftTransport,
		RaftObserver:                  cfg.RaftObserver,
		TaskTransitionObserver:        cfg.TaskTransitionObserver,
		SyncClient:                    cfg.SyncClient,
		SyncPeers:                     cfg.SyncPeers,
		PresenceCapabilityProbe:       cfg.PresenceCapabilityProbe,
		ChannelPromiseCapabilityProbe: cfg.ChannelPromiseCapabilityProbe,
		Now:                           cfg.Now,
		Logger:                        cfg.Logger,
	})
	if err != nil {
		return nil, err
	}
	watch := make(chan SnapshotEvent, 16)
	return &Runtime{
		cfg:         cfg,
		backend:     backend,
		taskClient:  cfg.TaskClient,
		writeClient: cfg.ControlWriteClient,
		watch:       watch,
		watchWake:   make(chan struct{}, 1),
		backendWake: backend.WatchWake(),
		publisher:   newSnapshotWatchPublisher(watch),
	}, nil
}

// Start starts the local Controller runtime.
func (r *Runtime) Start(ctx context.Context) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if r == nil || r.backend == nil {
		return fmt.Errorf("control runtime: controller runtime is required")
	}
	if err := r.backend.Start(ctx); err != nil {
		return err
	}
	st, _, hashSlotsSeq, _, err := r.backend.LocalStateWithSeqs(ctx, 0)
	if err != nil {
		_ = r.backend.Stop(context.Background())
		return err
	}
	if !emptyControllerState(st) {
		if err := r.publishOwnedStateWithHashSlotsSeq(st, hashSlotsSeq); err != nil {
			_ = r.backend.Stop(context.Background())
			return err
		}
	}
	r.startWatchLoop()
	return nil
}

// Stop stops local Controller resources.
func (r *Runtime) Stop(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if r.watchCancel != nil {
		r.watchCancel()
		r.watchWG.Wait()
		r.watchCancel = nil
	}
	if r.backend != nil {
		if r.wakeWatchActive.Load() {
			r.refreshCachedSnapshotBeforeStop(ctx)
		}
		if err := r.backend.Stop(ctx); err != nil {
			return err
		}
	}
	r.stopRaftTransport()
	return nil
}

func (r *Runtime) stopRaftTransport() {
	if r == nil {
		return
	}
	if transport, ok := r.cfg.RaftTransport.(interface{ Stop() }); ok {
		transport.Stop()
	}
}

// LocalSnapshot returns the latest adapted Controller control snapshot.
func (r *Runtime) LocalSnapshot(ctx context.Context) (Snapshot, error) {
	snap, _, _, err := r.LocalSnapshotIfPresenceUnchanged(ctx, 0)
	return snap, err
}

// LocalSnapshotWithoutPresence returns the latest adapted Controller control
// snapshot with Presence omitted, avoiding cloning PresenceState.Generations
// for callers that only inspect nodes, slots, or tasks.
func (r *Runtime) LocalSnapshotWithoutPresence(ctx context.Context) (Snapshot, error) {
	if err := ctxErr(ctx); err != nil {
		return Snapshot{}, err
	}
	if r == nil {
		return Snapshot{}, controller.ErrNotStarted
	}
	if r.backend != nil {
		st, hashSlotsSeq, err := r.backend.LocalStateWithoutPresenceWithHashSlotsSeq(ctx)
		if err != nil && !errors.Is(err, controller.ErrNotStarted) {
			return Snapshot{}, err
		}
		if err == nil && !emptyControllerState(st) {
			snap, err := snapshotFromOwnedControllerStateWithHealthTTL(st, r.cfg.HealthReportTTL)
			if err != nil {
				return Snapshot{}, err
			}
			r.mu.Lock()
			r.stabilizeHashSlotRevisionLocked(&snap, hashSlotsSeq)
			r.mu.Unlock()
			return snap, nil
		}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.snapshot.CloneWithoutPresence(), nil
}

// LocalSnapshotIfPresenceUnchanged returns the latest adapted Controller
// control snapshot along with its monotonic presence sequence. When
// lastPresenceSeq is non-zero and matches the current presence sequence, the
// returned Snapshot omits Presence (Presence == nil) and presenceReused is
// true so callers retaining an already-detached Presence for that sequence can
// carry it forward without cloning PresenceState.Generations.
func (r *Runtime) LocalSnapshotIfPresenceUnchanged(ctx context.Context, lastPresenceSeq uint64) (Snapshot, uint64, bool, error) {
	if err := ctxErr(ctx); err != nil {
		return Snapshot{}, 0, false, err
	}
	if r == nil {
		return Snapshot{}, 0, false, controller.ErrNotStarted
	}
	if r.backend != nil {
		st, seq, hashSlotsSeq, reused, err := r.backend.LocalStateWithSeqs(ctx, lastPresenceSeq)
		if err != nil && !errors.Is(err, controller.ErrNotStarted) {
			return Snapshot{}, 0, false, err
		}
		if err == nil && !emptyControllerState(st) {
			snap, err := snapshotFromOwnedControllerStateWithHealthTTL(st, r.cfg.HealthReportTTL)
			if err != nil {
				return Snapshot{}, 0, false, err
			}
			r.mu.Lock()
			r.stabilizeHashSlotRevisionLocked(&snap, hashSlotsSeq)
			if !reused {
				if !snapshotLocalCacheMatches(r.snapshot, snap) {
					r.snapshot = snap.Clone()
				}
				r.snapshotPresenceSeq = seq
			} else if r.snapshotPresenceSeq == seq {
				if !snapshotLocalCacheMatchesIgnoringPresence(r.snapshot, snap) {
					cached := snap.CloneWithoutPresence()
					cached.Presence = r.snapshot.Presence
					cached.PresenceRosterCurrent = r.snapshot.PresenceRosterCurrent
					r.snapshot = cached
				}
			}
			r.mu.Unlock()
			return snap, seq, reused, nil
		}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.snapshot.Clone(), 0, false, nil
}

// HasLocalTasks reports whether the latest locally visible Controller state
// has any active reconcile tasks without cloning ClusterState or Snapshot.
func (r *Runtime) HasLocalTasks(ctx context.Context) (bool, error) {
	if err := ctxErr(ctx); err != nil {
		return false, err
	}
	if r == nil {
		return false, controller.ErrNotStarted
	}
	if r.backend != nil {
		hasTasks, ready, err := r.backend.HasLocalTasks(ctx)
		if err != nil && !errors.Is(err, controller.ErrNotStarted) {
			return false, err
		}
		if err == nil && ready {
			return hasTasks, nil
		}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.snapshot.Tasks) > 0, nil
}

// snapshotLocalCacheMatches reports whether cached already holds an equivalent
// detached snapshot for fallback reads (ignoring ephemeral ReportAge drift),
// allowing steady-state LocalSnapshot calls to avoid a second deep Clone.
func snapshotLocalCacheMatches(cached, next Snapshot) bool {
	if cached.PresenceRosterCurrent != next.PresenceRosterCurrent ||
		(cached.Presence != nil) != (next.Presence != nil) {
		return false
	}
	if cached.Presence != nil {
		if cached.Presence.RosterRevision != next.Presence.RosterRevision ||
			cached.Presence.OwnerSet.Epoch != next.Presence.OwnerSet.Epoch ||
			len(cached.Presence.OwnerSet.Owners) != len(next.Presence.OwnerSet.Owners) ||
			len(cached.Presence.Generations) != len(next.Presence.Generations) {
			return false
		}
	}
	return snapshotLocalCacheMatchesIgnoringPresence(cached, next)
}

func snapshotLocalCacheMatchesIgnoringPresence(cached, next Snapshot) bool {
	if cached.Revision != next.Revision ||
		cached.ControllerID != next.ControllerID ||
		cached.ClusterID != next.ClusterID ||
		cached.Maintenance != next.Maintenance ||
		cached.ChannelAuthorityPromiseActive != next.ChannelAuthorityPromiseActive ||
		cached.HashSlots.Revision != next.HashSlots.Revision ||
		cached.HashSlots.Count != next.HashSlots.Count ||
		len(cached.HashSlots.Ranges) != len(next.HashSlots.Ranges) ||
		len(cached.Nodes) != len(next.Nodes) ||
		len(cached.Slots) != len(next.Slots) ||
		len(cached.Tasks) != len(next.Tasks) ||
		(cached.OpsMCP != nil) != (next.OpsMCP != nil) {
		return false
	}
	for i := range cached.Nodes {
		a, b := cached.Nodes[i], next.Nodes[i]
		if a.NodeID != b.NodeID ||
			a.Addr != b.Addr ||
			a.Status != b.Status ||
			a.JoinState != b.JoinState ||
			a.CapacityWeight != b.CapacityWeight ||
			a.Health.Status != b.Health.Status ||
			a.Health.Freshness != b.Health.Freshness ||
			a.Health.RuntimeReady != b.Health.RuntimeReady ||
			a.Health.ReportSeq != b.Health.ReportSeq {
			return false
		}
	}
	return true
}

// LeaderID returns the best-known Controller leader ID.
func (r *Runtime) LeaderID() uint64 {
	if r != nil && r.backend != nil {
		return r.backend.LeaderID()
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.snapshot.ControllerID
}

// ProbePropose verifies the hosted Controller proposal path when this runtime is a voter.
func (r *Runtime) ProbePropose(ctx context.Context) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if r == nil || r.backend == nil {
		return controller.ErrNotStarted
	}
	return r.backend.ProbePropose(ctx)
}

// Step applies an inbound Controller Raft message to the local Raft service.
func (r *Runtime) Step(ctx context.Context, msg raftpb.Message) error {
	if r == nil || r.backend == nil {
		return nil
	}
	return r.backend.Step(ctx, msg)
}

// TryStep delivers an inbound Controller Raft message without blocking when
// step queue capacity is immediately available, avoiding per-message timeout
// context allocation in NewRaftHandler.
func (r *Runtime) TryStep(ctx context.Context, msg raftpb.Message) (bool, error) {
	if r == nil || r.backend == nil {
		return true, nil
	}
	return r.backend.TryStep(ctx, msg)
}

// GetState serves Controller state sync requests from the local voter state.
func (r *Runtime) GetState(ctx context.Context, req controller.GetStateRequest) (controller.GetStateResponse, error) {
	if r == nil || r.backend == nil {
		return controller.GetStateResponse{NotReady: true}, nil
	}
	return r.backend.GetState(ctx, req)
}

// Watch returns snapshot update events.
func (r *Runtime) Watch() <-chan SnapshotEvent {
	r.snapshotWatchActive.Store(true)
	return r.watch
}

// WatchWake returns a coalesced wakeup channel signaled whenever the hosted
// Controller state updates. When WatchWake is used and Watch() is never
// called, steady-state watch forwarding avoids cloning SnapshotEvents.
func (r *Runtime) WatchWake() <-chan struct{} {
	r.wakeWatchActive.Store(true)
	return r.watchWake
}

// ReportNode submits a bounded low-frequency node health report.
func (r *Runtime) ReportNode(ctx context.Context, report NodeReport) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if r == nil || r.backend == nil {
		return controller.ErrNotStarted
	}
	if r.canForwardControlWriteToLeader() {
		_, err := r.forwardControlWrite(ctx, ControlWriteRequest{
			Action:           ControlWriteActionReportNodeHealth,
			ReportNodeHealth: report,
		})
		return err
	}
	_, err := r.backend.ReportNodeHealth(ctx, controller.ReportNodeHealthRequest{
		NodeID:                  report.NodeID,
		Status:                  controller.NodeStatus(report.Status),
		RuntimeReady:            report.RuntimeReady,
		ObservedControlRevision: report.ObservedControlRevision,
		ObservedSlotRevision:    report.ObservedSlotRevision,
		ReportSeq:               report.ReportSeq,
		ErrorCode:               report.ErrorCode,
	})
	if shouldForwardControlWrite(err) {
		_, forwardErr := r.forwardControlWriteAfterError(ctx, ControlWriteRequest{
			Action:           ControlWriteActionReportNodeHealth,
			ReportNodeHealth: report,
		}, err)
		return forwardErr
	}
	return err
}

// ReportSlots is currently a best-effort no-op until Controller exposes report commands.
func (r *Runtime) ReportSlots(ctx context.Context, report SlotRuntimeReport) error {
	return ctxErr(ctx)
}

// CompleteTask submits a fenced global task completion result.
func (r *Runtime) CompleteTask(ctx context.Context, result TaskResult) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if r == nil || r.backend == nil {
		return controller.ErrNotStarted
	}
	err := r.backend.CompleteTask(ctx, result)
	if shouldForwardTaskWrite(err) {
		return r.forwardTaskRequest(ctx, TaskRequest{Action: TaskActionComplete, Result: result})
	}
	return err
}

// FailTask submits a fenced global task failure result.
func (r *Runtime) FailTask(ctx context.Context, result TaskResult) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if r == nil || r.backend == nil {
		return controller.ErrNotStarted
	}
	err := r.backend.FailTask(ctx, result)
	if shouldForwardTaskWrite(err) {
		return r.forwardTaskRequest(ctx, TaskRequest{Action: TaskActionFail, Result: result})
	}
	return err
}

// ReportTaskProgress submits one participant's fenced progress report.
func (r *Runtime) ReportTaskProgress(ctx context.Context, progress TaskProgress) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if r == nil || r.backend == nil {
		return controller.ErrNotStarted
	}
	err := r.backend.ReportTaskProgress(ctx, progress)
	if shouldForwardTaskWrite(err) {
		return r.forwardTaskRequest(ctx, TaskRequest{Action: TaskActionProgress, Progress: progress})
	}
	return err
}

// AdvanceSlotReplicaMovePhase submits one fenced Slot replica move phase observation.
func (r *Runtime) AdvanceSlotReplicaMovePhase(ctx context.Context, phase SlotReplicaMovePhaseAdvance) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if r == nil || r.backend == nil {
		return controller.ErrNotStarted
	}
	err := r.backend.AdvanceSlotReplicaMovePhase(ctx, phase)
	if shouldForwardTaskWrite(err) {
		return r.forwardTaskRequest(ctx, TaskRequest{Action: TaskActionReplicaMovePhase, ReplicaMovePhase: phase})
	}
	return err
}

// CommitSlotReplicaMove submits the final fenced Slot replica move assignment commit.
func (r *Runtime) CommitSlotReplicaMove(ctx context.Context, commit SlotReplicaMoveCommit) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if r == nil || r.backend == nil {
		return controller.ErrNotStarted
	}
	err := r.backend.CommitSlotReplicaMove(ctx, commit)
	if shouldForwardTaskWrite(err) {
		return r.forwardTaskRequest(ctx, TaskRequest{Action: TaskActionReplicaMoveCommit, ReplicaMoveCommit: commit})
	}
	return err
}

// RequestSlotLeaderTransfer submits a Controller-backed Slot leader transfer intent.
func (r *Runtime) RequestSlotLeaderTransfer(ctx context.Context, req SlotLeaderTransferRequest) (SlotLeaderTransferResult, error) {
	if err := ctxErr(ctx); err != nil {
		return SlotLeaderTransferResult{}, err
	}
	if r == nil || r.backend == nil {
		return SlotLeaderTransferResult{}, controller.ErrNotStarted
	}
	if r.canForwardControlWriteToLeader() {
		resp, err := r.forwardControlWrite(ctx, ControlWriteRequest{
			Action:             ControlWriteActionSlotLeaderTransfer,
			SlotLeaderTransfer: req,
		})
		if err != nil {
			return SlotLeaderTransferResult{}, err
		}
		return resp.SlotLeaderTransfer, nil
	}
	result, err := r.backend.RequestSlotLeaderTransfer(ctx, controller.SlotLeaderTransferRequest{
		SlotID:        req.SlotID,
		SourceNode:    req.SourceNode,
		TargetNode:    req.TargetNode,
		TargetPeers:   append([]uint64(nil), req.TargetPeers...),
		ConfigEpoch:   req.ConfigEpoch,
		StateRevision: req.StateRevision,
	})
	if shouldForwardControlWrite(err) {
		resp, err := r.forwardControlWriteAfterError(ctx, ControlWriteRequest{
			Action:             ControlWriteActionSlotLeaderTransfer,
			SlotLeaderTransfer: req,
		}, err)
		if err != nil {
			return SlotLeaderTransferResult{}, err
		}
		return resp.SlotLeaderTransfer, nil
	}
	if err != nil {
		return SlotLeaderTransferResult{}, err
	}
	task := leaderTransferTaskFromRequest(req)
	if result.Task != nil {
		task = reconcileTaskFromController(*result.Task)
	}
	return SlotLeaderTransferResult{Created: result.Created, Task: &task}, nil
}

// RequestSlotReplicaMove submits a Controller-backed staged Slot replica move intent.
func (r *Runtime) RequestSlotReplicaMove(ctx context.Context, req SlotReplicaMoveRequest) (SlotReplicaMoveResult, error) {
	if err := ctxErr(ctx); err != nil {
		return SlotReplicaMoveResult{}, err
	}
	if r == nil || r.backend == nil {
		return SlotReplicaMoveResult{}, controller.ErrNotStarted
	}
	if r.canForwardControlWriteToLeader() {
		resp, err := r.forwardControlWrite(ctx, ControlWriteRequest{
			Action:          ControlWriteActionSlotReplicaMove,
			SlotReplicaMove: req,
		})
		if err != nil {
			return SlotReplicaMoveResult{}, err
		}
		return resp.SlotReplicaMove, nil
	}
	result, err := r.backend.RequestSlotReplicaMove(ctx, controller.SlotReplicaMoveRequest{
		SlotID:        req.SlotID,
		SourceNode:    req.SourceNode,
		TargetNode:    req.TargetNode,
		TargetPeers:   append([]uint64(nil), req.TargetPeers...),
		ConfigEpoch:   req.ConfigEpoch,
		StateRevision: req.StateRevision,
	})
	if shouldForwardControlWrite(err) {
		resp, err := r.forwardControlWriteAfterError(ctx, ControlWriteRequest{
			Action:          ControlWriteActionSlotReplicaMove,
			SlotReplicaMove: req,
		}, err)
		if err != nil {
			return SlotReplicaMoveResult{}, err
		}
		return resp.SlotReplicaMove, nil
	}
	if err != nil {
		return SlotReplicaMoveResult{}, err
	}
	task := slotReplicaMoveTaskFromRequest(req)
	if result.Task != nil {
		task = reconcileTaskFromController(*result.Task)
	}
	return SlotReplicaMoveResult{Created: result.Created, Task: &task}, nil
}

// PromoteControllerVoter promotes one active node into Controller voting membership.
func (r *Runtime) PromoteControllerVoter(ctx context.Context, req PromoteControllerVoterRequest) (PromoteControllerVoterResult, error) {
	if err := ctxErr(ctx); err != nil {
		return PromoteControllerVoterResult{}, err
	}
	if r == nil || r.backend == nil {
		return PromoteControllerVoterResult{}, controller.ErrNotStarted
	}
	if r.canForwardControlWriteToLeader() {
		resp, err := r.forwardControlWrite(ctx, ControlWriteRequest{
			Action:                 ControlWriteActionPromoteControllerVoter,
			PromoteControllerVoter: req,
		})
		if err != nil {
			return PromoteControllerVoterResult{}, err
		}
		return resp.PromoteControllerVoter, nil
	}
	result, err := r.backend.PromoteControllerVoter(ctx, controller.PromoteControllerVoterRequest{
		NodeID:              req.NodeID,
		ExpectedRevision:    req.ExpectedRevision,
		ExpectedVoters:      copyOptionalUint64Slice(req.ExpectedVoters),
		ObservedConfigIndex: req.ObservedConfigIndex,
		ObservedVoters:      append([]uint64(nil), req.ObservedVoters...),
	})
	if shouldForwardControlWrite(err) {
		resp, err := r.forwardControlWriteAfterError(ctx, ControlWriteRequest{
			Action:                 ControlWriteActionPromoteControllerVoter,
			PromoteControllerVoter: req,
		}, err)
		if err != nil {
			return PromoteControllerVoterResult{}, err
		}
		return resp.PromoteControllerVoter, nil
	}
	if err != nil {
		return PromoteControllerVoterResult{}, err
	}
	return promoteControllerVoterResultFromController(result), nil
}

// JoinNode submits a data-node join intent.
func (r *Runtime) JoinNode(ctx context.Context, req JoinNodeRequest) (JoinNodeResult, error) {
	if err := ctxErr(ctx); err != nil {
		return JoinNodeResult{}, err
	}
	if r == nil || r.backend == nil {
		return JoinNodeResult{}, controller.ErrNotStarted
	}
	if r.canForwardControlWriteToLeader() {
		resp, err := r.forwardControlWrite(ctx, ControlWriteRequest{
			Action:   ControlWriteActionJoinNode,
			JoinNode: req,
		})
		if err != nil {
			return JoinNodeResult{}, err
		}
		return resp.JoinNode, nil
	}
	result, err := r.backend.JoinNode(ctx, controllerJoinNodeRequest(req))
	if shouldForwardControlWrite(err) {
		resp, err := r.forwardControlWriteAfterError(ctx, ControlWriteRequest{
			Action:   ControlWriteActionJoinNode,
			JoinNode: req,
		}, err)
		if err != nil {
			return JoinNodeResult{}, err
		}
		return resp.JoinNode, nil
	}
	if err != nil {
		return JoinNodeResult{}, err
	}
	return joinNodeResultFromController(result), nil
}

// ActivateNode submits a node activation intent.
func (r *Runtime) ActivateNode(ctx context.Context, req ActivateNodeRequest) (ActivateNodeResult, error) {
	if err := ctxErr(ctx); err != nil {
		return ActivateNodeResult{}, err
	}
	if r == nil || r.backend == nil {
		return ActivateNodeResult{}, controller.ErrNotStarted
	}
	if r.canForwardControlWriteToLeader() {
		resp, err := r.forwardControlWrite(ctx, ControlWriteRequest{
			Action:       ControlWriteActionActivateNode,
			ActivateNode: req,
		})
		if err != nil {
			return ActivateNodeResult{}, err
		}
		return resp.ActivateNode, nil
	}
	result, err := r.backend.ActivateNode(ctx, controllerActivateNodeRequest(req))
	if shouldForwardControlWrite(err) {
		resp, err := r.forwardControlWriteAfterError(ctx, ControlWriteRequest{
			Action:       ControlWriteActionActivateNode,
			ActivateNode: req,
		}, err)
		if err != nil {
			return ActivateNodeResult{}, err
		}
		return resp.ActivateNode, nil
	}
	if err != nil {
		return ActivateNodeResult{}, err
	}
	return activateNodeResultFromController(result), nil
}

// MarkNodeLeaving submits a node leaving intent.
func (r *Runtime) MarkNodeLeaving(ctx context.Context, req MarkNodeLeavingRequest) (MarkNodeLeavingResult, error) {
	if err := ctxErr(ctx); err != nil {
		return MarkNodeLeavingResult{}, err
	}
	if r == nil || r.backend == nil {
		return MarkNodeLeavingResult{}, controller.ErrNotStarted
	}
	if r.canForwardControlWriteToLeader() {
		resp, err := r.forwardControlWrite(ctx, ControlWriteRequest{
			Action:          ControlWriteActionMarkNodeLeaving,
			MarkNodeLeaving: req,
		})
		if err != nil {
			return MarkNodeLeavingResult{}, err
		}
		return resp.MarkNodeLeaving, nil
	}
	result, err := r.backend.MarkNodeLeaving(ctx, controllerMarkNodeLeavingRequest(req))
	if shouldForwardControlWrite(err) {
		resp, err := r.forwardControlWriteAfterError(ctx, ControlWriteRequest{
			Action:          ControlWriteActionMarkNodeLeaving,
			MarkNodeLeaving: req,
		}, err)
		if err != nil {
			return MarkNodeLeavingResult{}, err
		}
		return resp.MarkNodeLeaving, nil
	}
	if err != nil {
		return MarkNodeLeavingResult{}, err
	}
	return markNodeLeavingResultFromController(result), nil
}

// MarkNodeRemoved submits a node removed intent.
func (r *Runtime) MarkNodeRemoved(ctx context.Context, req MarkNodeRemovedRequest) (MarkNodeRemovedResult, error) {
	if err := ctxErr(ctx); err != nil {
		return MarkNodeRemovedResult{}, err
	}
	if r == nil || r.backend == nil {
		return MarkNodeRemovedResult{}, controller.ErrNotStarted
	}
	if r.canForwardControlWriteToLeader() {
		resp, err := r.forwardControlWrite(ctx, ControlWriteRequest{
			Action:          ControlWriteActionMarkNodeRemoved,
			MarkNodeRemoved: req,
		})
		if err != nil {
			return MarkNodeRemovedResult{}, err
		}
		return resp.MarkNodeRemoved, nil
	}
	result, err := r.backend.MarkNodeRemoved(ctx, controllerMarkNodeRemovedRequest(req))
	if shouldForwardControlWrite(err) {
		resp, err := r.forwardControlWriteAfterError(ctx, ControlWriteRequest{
			Action:          ControlWriteActionMarkNodeRemoved,
			MarkNodeRemoved: req,
		}, err)
		if err != nil {
			return MarkNodeRemovedResult{}, err
		}
		return resp.MarkNodeRemoved, nil
	}
	if err != nil {
		return MarkNodeRemovedResult{}, err
	}
	return markNodeRemovedResultFromController(result), nil
}

func shouldForwardTaskWrite(err error) bool {
	return errors.Is(err, controller.ErrNotLeader) || errors.Is(err, controller.ErrNotStarted)
}

func shouldForwardControlWrite(err error) bool {
	return errors.Is(err, controller.ErrNotLeader) || errors.Is(err, controller.ErrNotStarted)
}

func (r *Runtime) canForwardControlWriteToLeader() bool {
	if r == nil || r.writeClient == nil {
		return false
	}
	leaderID := r.LeaderID()
	return leaderID != 0 && leaderID != r.cfg.NodeID
}

func (r *Runtime) forwardTaskRequest(ctx context.Context, req TaskRequest) error {
	if r == nil || r.taskClient == nil {
		return controller.ErrNotLeader
	}
	leaderID := r.LeaderID()
	if leaderID == 0 || leaderID == r.cfg.NodeID {
		return controller.ErrNotLeader
	}
	return r.taskClient.SubmitTask(ctx, leaderID, req)
}

func (r *Runtime) forwardControlWrite(ctx context.Context, req ControlWriteRequest) (ControlWriteResponse, error) {
	if r == nil || r.writeClient == nil {
		return ControlWriteResponse{}, controller.ErrNotLeader
	}
	leaderID := r.LeaderID()
	if leaderID == 0 || leaderID == r.cfg.NodeID {
		return ControlWriteResponse{}, controller.ErrNotLeader
	}
	return r.writeClient.Submit(ctx, leaderID, req)
}

func (r *Runtime) forwardControlWriteAfterError(ctx context.Context, req ControlWriteRequest, fallback error) (ControlWriteResponse, error) {
	if r == nil || r.writeClient == nil {
		return ControlWriteResponse{}, fallbackControlWriteError(fallback)
	}
	leaderID := r.LeaderID()
	if leaderID == 0 || leaderID == r.cfg.NodeID {
		return ControlWriteResponse{}, fallbackControlWriteError(fallback)
	}
	return r.writeClient.Submit(ctx, leaderID, req)
}

func fallbackControlWriteError(fallback error) error {
	if fallback != nil {
		return fallback
	}
	return controller.ErrNotLeader
}

func (r *Runtime) startWatchLoop() {
	if r.watchCancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.watchCancel = cancel
	r.watchWG.Add(1)
	goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskClusterRuntimeControlWatch, func() {
		defer r.watchWG.Done()
		wake := r.backendWake
		if wake == nil {
			wake = r.backend.WatchWake()
		}
		for {
			select {
			case <-ctx.Done():
				return
			case _, ok := <-wake:
				if !ok {
					return
				}
				if r.wakeWatchActive.Load() && !r.snapshotWatchActive.Load() {
					r.signalWatchWake()
					continue
				}
				st, _, hashSlotsSeq, _, err := r.backend.LocalStateWithSeqs(ctx, 0)
				if err != nil || emptyControllerState(st) {
					continue
				}
				_ = r.publishOwnedStateWithHashSlotsSeq(st, hashSlotsSeq)
			}
		}
	})
}

func (r *Runtime) refreshCachedSnapshotBeforeStop(ctx context.Context) {
	if r == nil || r.backend == nil {
		return
	}
	st, seq, hashSlotsSeq, _, err := r.backend.LocalStateWithSeqs(ctx, 0)
	if err != nil || emptyControllerState(st) {
		return
	}
	snap, err := snapshotFromOwnedControllerStateWithHealthTTL(st, r.cfg.HealthReportTTL)
	if err != nil {
		return
	}
	r.mu.Lock()
	r.stabilizeHashSlotRevisionLocked(&snap, hashSlotsSeq)
	r.snapshot = snap
	r.snapshotPresenceSeq = seq
	r.mu.Unlock()
}

func (r *Runtime) publishState(st controller.ClusterState) error {
	snap, err := SnapshotFromControllerWithHealthTTL(st, r.cfg.HealthReportTTL)
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.stabilizeHashSlotRevisionLocked(&snap, 0)
	r.snapshot = snap
	r.snapshotPresenceSeq = 0
	r.mu.Unlock()
	r.signalWatchWake()
	if r.shouldPublishSnapshotEvents() {
		r.publisher.publish(snap)
	}
	return nil
}

func (r *Runtime) publishOwnedState(st controller.ClusterState) error {
	return r.publishOwnedStateWithHashSlotsSeq(st, 0)
}

func (r *Runtime) publishOwnedStateWithHashSlotsSeq(st controller.ClusterState, hashSlotsSeq uint64) error {
	snap, err := snapshotFromOwnedControllerStateWithHealthTTL(st, r.cfg.HealthReportTTL)
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.stabilizeHashSlotRevisionLocked(&snap, hashSlotsSeq)
	r.snapshot = snap
	r.snapshotPresenceSeq = 0
	r.mu.Unlock()
	r.signalWatchWake()
	if r.shouldPublishSnapshotEvents() {
		r.publisher.publish(snap)
	}
	return nil
}

// stabilizeHashSlotRevisionLocked ensures snap.HashSlots.Revision advances only
// when the hash-slot mapping table actually changes (or its monotonic sequence
// advances across A -> B -> A transitions), preventing unrelated Controller
// revisions from falsely invalidating in-flight Slot reads.
func (r *Runtime) stabilizeHashSlotRevisionLocked(snap *Snapshot, hashSlotsSeq uint64) {
	if snap == nil || (snap.HashSlots.Count == 0 && len(snap.HashSlots.Ranges) == 0) {
		return
	}
	if r.hashSlotsRevision == 0 {
		rev := snap.HashSlots.Revision
		if rev == 0 {
			rev = snap.Revision
		}
		if rev == 0 {
			rev = 1
		}
		r.hashSlotsRevision = rev
		r.hashSlotsSeq = hashSlotsSeq
		r.hashSlotsCount = snap.HashSlots.Count
		r.hashSlotsRanges = slices.Clone(snap.HashSlots.Ranges)
		snap.HashSlots.Revision = r.hashSlotsRevision
		return
	}
	if hashSlotsSeq != 0 && r.hashSlotsSeq != 0 && hashSlotsSeq < r.hashSlotsSeq {
		// Stale concurrent read behind a newer hash-slot transition: keep its
		// revision distinct from the newer cached revision without regressing state.
		if snap.HashSlots.Revision >= r.hashSlotsRevision && r.hashSlotsRevision > 1 {
			snap.HashSlots.Revision = r.hashSlotsRevision - 1
		}
		return
	}
	seqAdvanced := hashSlotsSeq != 0 && r.hashSlotsSeq != 0 && hashSlotsSeq > r.hashSlotsSeq
	tableChanged := snap.HashSlots.Count != r.hashSlotsCount || !slices.Equal(snap.HashSlots.Ranges, r.hashSlotsRanges)
	if seqAdvanced || tableChanged {
		nextRev := snap.Revision
		if nextRev <= r.hashSlotsRevision {
			nextRev = r.hashSlotsRevision + 1
		}
		r.hashSlotsRevision = nextRev
		if hashSlotsSeq > r.hashSlotsSeq {
			r.hashSlotsSeq = hashSlotsSeq
		}
		r.hashSlotsCount = snap.HashSlots.Count
		r.hashSlotsRanges = slices.Clone(snap.HashSlots.Ranges)
		snap.HashSlots.Revision = r.hashSlotsRevision
		return
	}
	if r.hashSlotsSeq == 0 && hashSlotsSeq != 0 {
		r.hashSlotsSeq = hashSlotsSeq
	}
	snap.HashSlots.Revision = r.hashSlotsRevision
}

func (r *Runtime) shouldPublishSnapshotEvents() bool {
	return !r.wakeWatchActive.Load() || r.snapshotWatchActive.Load()
}

func (r *Runtime) signalWatchWake() {
	if r.watchWake == nil {
		return
	}
	select {
	case r.watchWake <- struct{}{}:
	default:
	}
}

func runtimeFacadeVoters(voters []RuntimeVoter) []controller.Voter {
	out := make([]controller.Voter, 0, len(voters))
	for _, voter := range voters {
		out = append(out, controller.Voter{NodeID: voter.NodeID, Addr: voter.Addr})
	}
	return out
}

func emptyControllerState(st controller.ClusterState) bool {
	return st.SchemaVersion == 0 &&
		st.ClusterID == "" &&
		st.Revision == 0 &&
		st.AppliedRaftIndex == 0 &&
		len(st.Controllers) == 0 &&
		len(st.Nodes) == 0 &&
		len(st.NodeHealthReports) == 0 &&
		len(st.Slots) == 0 &&
		st.HashSlots.SlotCount == 0 &&
		len(st.HashSlots.Ranges) == 0 &&
		len(st.Tasks) == 0
}

func reconcileTaskFromController(task controller.ReconcileTask) ReconcileTask {
	return ReconcileTask{
		TaskID:              task.TaskID,
		SlotID:              task.SlotID,
		Kind:                TaskKind(task.Kind),
		Step:                TaskStep(task.Step),
		SourceNode:          task.SourceNode,
		TargetNode:          task.TargetNode,
		TargetPeers:         append([]uint64(nil), task.TargetPeers...),
		CompletionPolicy:    TaskCompletionPolicy(task.CompletionPolicy),
		ParticipantProgress: append([]TaskParticipantProgress(nil), task.ParticipantProgress...),
		ConfigEpoch:         task.ConfigEpoch,
		Attempt:             task.Attempt,
		Status:              TaskStatus(task.Status),
		LastError:           task.LastError,
		PhaseIndex:          task.PhaseIndex,
		ObservedConfigIndex: task.ObservedConfigIndex,
		ObservedVoters:      append([]uint64(nil), task.ObservedVoters...),
		ObservedLearners:    append([]uint64(nil), task.ObservedLearners...),
	}
}

var _ Controller = (*Runtime)(nil)
