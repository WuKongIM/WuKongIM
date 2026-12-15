package controller

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/controller/fsm"
	controllerraft "github.com/WuKongIM/WuKongIM/pkg/controller/raft"
	"github.com/WuKongIM/WuKongIM/pkg/controller/server"
	"github.com/WuKongIM/WuKongIM/pkg/controller/statefile"
	cv2sync "github.com/WuKongIM/WuKongIM/pkg/controller/sync"
	"go.etcd.io/raft/v3/raftpb"
)

// Runtime hosts Controller Raft or mirror sync behind the public facade.
type Runtime struct {
	cfg RuntimeConfig

	// mu protects visible state and resource publication to startup ingress.
	mu    sync.RWMutex
	state ClusterState
	// presenceSeq advances whenever r.state.Presence changes (never on health-only refreshes).
	presenceSeq uint64
	// smPresenceSeq records the fsm.StateMachine presence sequence matching r.state.Presence.
	smPresenceSeq uint64
	// hashSlotsSeq advances only when r.state.HashSlots changes (including voter A -> B -> A transitions).
	hashSlotsSeq uint64
	// smHashSlotsSeq records the fsm.StateMachine hash-slot sequence matching r.state.HashSlots.
	smHashSlotsSeq uint64
	watch          chan StateEvent
	watchWake      chan struct{}
	// watchObserved tracks whether any caller subscribed to full StateEvent delivery via Watch().
	watchObserved atomic.Bool
	// wakeWatchObserved tracks whether a lightweight wake-only consumer subscribed via WatchWake().
	wakeWatchObserved atomic.Bool

	store *statefile.Store
	sm    *fsm.StateMachine
	// raft is published/captured under mu for inbound Step calls that can arrive
	// during startup. Other lifecycle operations retain serialized ownership.
	raft   *controllerraft.Service
	server *server.Server

	syncServer *cv2sync.Server
	syncClient *cv2sync.Client

	refreshCancel context.CancelFunc
	refreshWG     sync.WaitGroup
}

// NewRuntime creates a Controller runtime facade.
func NewRuntime(cfg RuntimeConfig) (*Runtime, error) {
	if cfg.Role == "" {
		cfg.Role = RuntimeRoleVoter
	}
	if cfg.TickInterval == 0 {
		cfg.TickInterval = controllerraft.DefaultTickInterval
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.NodeID == 0 || cfg.StateDir == "" || cfg.ClusterID == "" || len(cfg.Voters) == 0 {
		return nil, fmt.Errorf("controller: invalid runtime config")
	}
	return &Runtime{cfg: cfg, watch: make(chan StateEvent, 16), watchWake: make(chan struct{}, 1)}, nil
}

// Start starts the local Controller runtime.
func (r *Runtime) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(r.cfg.StateDir, 0o755); err != nil {
		return err
	}
	r.store = statefile.New(filepath.Join(r.cfg.StateDir, "cluster-state.json"))
	switch r.cfg.Role {
	case RuntimeRoleVoter:
		return r.startVoter(ctx)
	case RuntimeRoleMirror:
		return r.startMirror(ctx)
	default:
		return fmt.Errorf("controller: invalid runtime role %q", r.cfg.Role)
	}
}

// Stop stops local Controller resources.
func (r *Runtime) Stop(ctx context.Context) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	r.stopRefreshLoop()
	if service := r.raftService(); service != nil {
		return service.Stop()
	}
	return nil
}

// LocalState returns a deep copy of the latest locally visible cluster state.
func (r *Runtime) LocalState(ctx context.Context) (ClusterState, error) {
	if err := ctxErr(ctx); err != nil {
		return ClusterState{}, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.state.Clone(), nil
}

// LocalStateWithoutPresence returns a deep copy of the latest locally visible
// cluster state with Presence omitted.
func (r *Runtime) LocalStateWithoutPresence(ctx context.Context) (ClusterState, error) {
	st, _, err := r.LocalStateWithoutPresenceWithHashSlotsSeq(ctx)
	return st, err
}

// LocalStateWithoutPresenceWithHashSlotsSeq returns a deep copy of the latest
// locally visible cluster state with Presence omitted alongside its monotonic
// hash-slot table sequence.
func (r *Runtime) LocalStateWithoutPresenceWithHashSlotsSeq(ctx context.Context) (ClusterState, uint64, error) {
	if err := ctxErr(ctx); err != nil {
		return ClusterState{}, 0, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.state.CloneWithoutPresence(), r.hashSlotsSeq, nil
}

// LocalStateIfPresenceUnchanged returns a deep copy of the latest locally
// visible cluster state along with its presence sequence. When lastPresenceSeq
// is non-zero and matches the current presence sequence, Presence is omitted
// and presenceReused is true so callers retaining an already-detached Presence
// for that sequence avoid cloning PresenceState.Generations.
func (r *Runtime) LocalStateIfPresenceUnchanged(ctx context.Context, lastPresenceSeq uint64) (ClusterState, uint64, bool, error) {
	st, presenceSeq, _, reused, err := r.LocalStateWithSeqs(ctx, lastPresenceSeq)
	return st, presenceSeq, reused, err
}

// LocalStateWithSeqs returns a deep copy of the latest locally visible cluster
// state along with its monotonic presence and hash-slot table sequences.
func (r *Runtime) LocalStateWithSeqs(ctx context.Context, lastPresenceSeq uint64) (ClusterState, uint64, uint64, bool, error) {
	if err := ctxErr(ctx); err != nil {
		return ClusterState{}, 0, 0, false, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if lastPresenceSeq != 0 && r.presenceSeq == lastPresenceSeq {
		return r.state.CloneWithoutPresence(), r.presenceSeq, r.hashSlotsSeq, true, nil
	}
	return r.state.Clone(), r.presenceSeq, r.hashSlotsSeq, false, nil
}

// HasLocalTasks reports whether the latest locally visible state has any
// active reconcile tasks and whether a non-empty state has been materialized,
// without cloning ClusterState.
func (r *Runtime) HasLocalTasks(ctx context.Context) (hasTasks bool, ready bool, err error) {
	if err := ctxErr(ctx); err != nil {
		return false, false, err
	}
	r.mu.RLock()
	ready = r.state.Revision != 0 || r.state.SchemaVersion != 0 || len(r.state.Nodes) > 0 || len(r.state.Slots) > 0 || len(r.state.Tasks) > 0
	hasTasks = len(r.state.Tasks) > 0
	r.mu.RUnlock()
	return hasTasks, ready, nil
}

// LocalBackupSessionEpoch returns the latest locally visible Controller
// revision and ScheduledBackup.ManagerSessionEpoch without cloning cluster state.
func (r *Runtime) LocalBackupSessionEpoch(ctx context.Context) (revision uint64, epoch uint64, err error) {
	if err := ctxErr(ctx); err != nil {
		return 0, 0, err
	}
	r.mu.RLock()
	revision = r.state.Revision
	if r.state.ScheduledBackup != nil {
		epoch = r.state.ScheduledBackup.ManagerSessionEpoch
	}
	r.mu.RUnlock()
	return revision, epoch, nil
}

// LocalScheduledBackupState returns the latest locally visible Controller
// revision and a detached copy of ScheduledBackup without cloning the rest of
// ClusterState (including PresenceState.Generations).
func (r *Runtime) LocalScheduledBackupState(ctx context.Context) (uint64, *ScheduledBackupState, error) {
	if err := ctxErr(ctx); err != nil {
		return 0, nil, err
	}
	r.mu.RLock()
	revision := r.state.Revision
	var stateCopy *ScheduledBackupState
	if r.state.ScheduledBackup != nil {
		cloned := r.state.ScheduledBackup.Clone()
		stateCopy = &cloned
	}
	r.mu.RUnlock()
	return revision, stateCopy, nil
}

// LeaderID returns the best-known Controller leader ID.
func (r *Runtime) LeaderID() uint64 {
	r.mu.RLock()
	service, client := r.raft, r.syncClient
	r.mu.RUnlock()
	if service != nil {
		return service.LeaderID()
	}
	if client != nil {
		if leaderID := client.LeaderID(); leaderID != 0 {
			return leaderID
		}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.state.Controllers) > 0 {
		return r.state.Controllers[0].NodeID
	}
	return 0
}

// ProbePropose verifies the hosted Controller proposal path when this runtime is a voter.
func (r *Runtime) ProbePropose(ctx context.Context) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	service := r.raftService()
	if service == nil {
		return ErrNotStarted
	}
	return service.ProbePropose(ctx)
}

// ControllerRaftStatus returns the local Controller Raft status snapshot.
func (r *Runtime) ControllerRaftStatus(ctx context.Context) (RaftStatus, error) {
	if err := ctxErr(ctx); err != nil {
		return RaftStatus{}, err
	}
	service := r.raftService()
	if service == nil {
		return RaftStatus{}, ErrNotStarted
	}
	return service.Status(), nil
}

// CompactControllerRaftLog forces local Controller Raft log compaction.
func (r *Runtime) CompactControllerRaftLog(ctx context.Context) (LogCompactionResult, error) {
	if err := ctxErr(ctx); err != nil {
		return LogCompactionResult{}, err
	}
	service := r.raftService()
	if service == nil {
		return LogCompactionResult{}, ErrNotStarted
	}
	return service.CompactLog(ctx)
}

// Step applies an inbound Controller Raft message to the local Raft service.
func (r *Runtime) Step(ctx context.Context, msg raftpb.Message) error {
	if r == nil {
		return nil
	}
	// Transport starts before the Controller. Snapshot its published service
	// without holding the state lock while the bounded Step queue waits.
	service := r.raftService()
	if service == nil {
		return nil
	}
	return service.Step(ctx, msg)
}

// TryStep delivers a Raft message without blocking when step queue capacity is
// immediately available, returning (false, nil) if the caller should fall back
// to Step with a timeout.
func (r *Runtime) TryStep(ctx context.Context, msg raftpb.Message) (bool, error) {
	if r == nil {
		return true, nil
	}
	service := r.raftService()
	if service == nil {
		return true, nil
	}
	return service.TryStep(ctx, msg)
}

// GetState serves Controller state sync requests from local voter state.
func (r *Runtime) GetState(ctx context.Context, req GetStateRequest) (GetStateResponse, error) {
	if r == nil {
		return GetStateResponse{NotReady: true}, nil
	}
	r.mu.RLock()
	syncServer := r.syncServer
	r.mu.RUnlock()
	if syncServer == nil {
		return GetStateResponse{NotReady: true}, nil
	}
	return syncServer.GetState(ctx, req)
}

// Watch returns state update events.
func (r *Runtime) Watch() <-chan StateEvent {
	r.watchObserved.Store(true)
	return r.watch
}

// WatchWake returns a coalesced wakeup channel signaled whenever local state
// is published. When only WatchWake() is observed (and Watch() is never called),
// state publications skip cloning StateEvent payloads into the Watch channel.
func (r *Runtime) WatchWake() <-chan struct{} {
	r.wakeWatchObserved.Store(true)
	return r.watchWake
}

func (r *Runtime) stopRefreshLoop() {
	if r.refreshCancel == nil {
		return
	}
	r.refreshCancel()
	r.refreshWG.Wait()
	r.refreshCancel = nil
}

func ctxErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

// raftService snapshots the published service before any protocol or proposal
// work. Each caller retains one generation and releases the lock before waiting.
func (r *Runtime) raftService() *controllerraft.Service {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.raft
}
