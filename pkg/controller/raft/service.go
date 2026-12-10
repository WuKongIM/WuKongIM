package raft

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/controller/command"
	"github.com/WuKongIM/WuKongIM/pkg/controller/raft/raftstore"
	"github.com/WuKongIM/WuKongIM/pkg/controller/state"
	"github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"go.etcd.io/raft/v3/raftpb"
)

var (
	// ErrInvalidConfig indicates that the service configuration is incomplete or inconsistent.
	ErrInvalidConfig = errors.New("controller/raft: invalid config")
	// ErrNotStarted indicates that the service has not been started.
	ErrNotStarted = errors.New("controller/raft: not started")
	// ErrStopped indicates that the service has stopped.
	ErrStopped = errors.New("controller/raft: stopped")
	// ErrNotLeader indicates that proposals must be sent to the current leader.
	ErrNotLeader = errors.New("controller/raft: not leader")
	// ErrMembershipChangePending indicates that a Controller Raft membership change is already in flight.
	ErrMembershipChangePending = errors.New("controller/raft: membership change pending")
	// ErrProposalRejected indicates that a committed proposal was semantically rejected by the state machine.
	ErrProposalRejected = errors.New("controller/raft: proposal rejected")
)

// ProposalRejectedError describes a committed proposal that did not satisfy state-machine semantics.
type ProposalRejectedError struct {
	// Index is the committed Raft log index of the rejected proposal.
	Index uint64
	// Reason is the deterministic state-machine rejection reason.
	Reason string
}

func (e ProposalRejectedError) Error() string {
	return fmt.Sprintf("%s at index %d: %s", ErrProposalRejected.Error(), e.Index, e.Reason)
}

func (e ProposalRejectedError) Unwrap() error { return ErrProposalRejected }

// ProposalResult describes the FSM outcome for one committed Controller proposal.
type ProposalResult struct {
	// Changed is true when the proposal advanced the logical cluster-state revision.
	Changed bool
	// Updated is true when the command changed durable state without advancing the logical cluster-state revision.
	Updated bool
	// Noop is true when the proposal was committed but idempotent or obsolete.
	Noop bool
	// Rejected is true when the FSM rejected the committed proposal.
	Rejected bool
	// Reason describes a no-op or reject outcome.
	Reason string
	// Revision is the resulting logical cluster-state revision.
	Revision uint64
	// AppliedRaftIndex is the resulting durable Raft applied index.
	AppliedRaftIndex uint64
	// PresenceOwnerSet retains the exact immutable owner-set apply receipt.
	PresenceOwnerSet *state.PresenceOwnerSet
	// PresenceGeneration retains the exact immutable generation apply receipt.
	PresenceGeneration *state.PresenceGeneration
}

// Service owns one Controller RawNode and applies committed commands to the state machine.
type Service struct {
	cfg Config

	mu       sync.Mutex
	started  bool
	stopping bool
	stopped  bool
	stopCh   chan struct{}
	doneCh   chan struct{}
	stepCh   chan raftpb.Message
	proposal chan proposalRequest
	compact  chan compactRequest
	// Read requests are bounded across their full Raft token lifetime.
	readRequests chan *readBarrierRequest
	readPermits  chan struct{}
	readWake     chan struct{}
	readStartID  [16]byte
	readSequence atomic.Uint64
	err          error
	store        *raftstore.Store

	statusMu sync.RWMutex
	status   Status
	leaderID atomic.Uint64

	snapshotMu   sync.Mutex
	lastSnapshot time.Time
}

type proposalRequest struct {
	ctx        context.Context
	cmd        command.Command
	confChange *raftpb.ConfChange
	probe      bool
	resp       chan proposalResponse
}

type compactRequest struct {
	ctx  context.Context
	resp chan compactResponse
}

type compactResponse struct {
	result LogCompactionResult
	err    error
}

type trackedProposal struct {
	resp       chan proposalResponse
	probe      bool
	confChange bool
}

type proposalResponse struct {
	result     ProposalResult
	membership MembershipChangeResult
	err        error
}

// NewService validates cfg and creates a Controller Raft service. Call Start before use.
func NewService(cfg Config) (*Service, error) {
	cfg = cfg.normalized()
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &Service{cfg: cfg, status: initialStatus(cfg)}, nil
}

// Start loads durable state, recovers cluster-state.json if required, and starts the Raft run loop.
func (s *Service) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg := s.cfg

	s.mu.Lock()
	s.joinFinishedRunLocked()
	defer s.mu.Unlock()
	if s.stopping {
		return ErrStopped
	}
	if s.started {
		return nil
	}
	s.stopped = false
	s.err = nil
	s.statusMu.Lock()
	s.status = initialStatus(cfg)
	s.statusMu.Unlock()

	store, err := raftstore.Open(ctx, raftstore.Config{Dir: cfg.RaftDir, NodeID: cfg.NodeID, SegmentSize: cfg.WALSegmentSize})
	if err != nil {
		s.recordDegraded(err)
		return err
	}
	s.store = store
	startup, err := s.recoverStartup(ctx, store)
	if err != nil {
		_ = store.Close()
		s.store = nil
		s.recordDegraded(err)
		return err
	}

	var readStartID [16]byte
	if _, err := rand.Read(readStartID[:]); err != nil {
		_ = store.Close()
		s.store = nil
		return fmt.Errorf("controller/raft: read start identity: %w", err)
	}
	readRequests := make(chan *readBarrierRequest)
	readWake := make(chan struct{}, 1)
	readPermits := make(chan struct{}, maxReadBarriers)
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	stepCh := make(chan raftpb.Message, 1024)
	proposalCh := make(chan proposalRequest)
	compactCh := make(chan compactRequest)
	initCh := make(chan error, 1)
	goroutine.SafeGo(s.cfg.Goroutines, goroutine.TaskControllerRaftRun, func() {
		s.run(store, startup, stopCh, doneCh, stepCh, proposalCh, compactCh, readRequests, readWake, initCh)
	})
	if err := <-initCh; err != nil {
		close(stopCh)
		<-doneCh
		s.store = nil
		s.recordDegraded(err)
		return err
	}

	s.stopCh = stopCh
	s.doneCh = doneCh
	s.stepCh = stepCh
	s.proposal = proposalCh
	s.compact = compactCh
	s.readRequests = readRequests
	s.readWake = readWake
	s.readPermits = readPermits
	s.readStartID = readStartID
	s.started = true
	return nil
}

// Stop terminates the Raft run loop and waits for all local resources to stop.
func (s *Service) Stop() error {
	s.mu.Lock()
	if !s.started {
		// A run that failed on its own may still be checkpointing and closing
		// its store; Stop returns only after that durable shutdown completes.
		s.joinFinishedRunLocked()
		s.mu.Unlock()
		return nil
	}
	if s.stopping {
		doneCh := s.doneCh
		s.mu.Unlock()
		if doneCh != nil {
			<-doneCh
		}
		return nil
	}
	stopCh := s.stopCh
	doneCh := s.doneCh
	s.stopping = true
	s.mu.Unlock()

	close(stopCh)
	<-doneCh

	s.mu.Lock()
	s.started = false
	s.stopping = false
	s.stopped = true
	s.stopCh = nil
	s.doneCh = nil
	s.stepCh = nil
	s.proposal = nil
	s.compact = nil
	s.readRequests = nil
	s.readPermits = nil
	s.readWake = nil
	s.store = nil
	s.mu.Unlock()

	s.leaderID.Store(0)
	s.statusMu.Lock()
	st := s.status
	st.Role = RoleUnknown
	st.LeaderID = 0
	s.status = st
	s.statusMu.Unlock()
	return nil
}

// Propose appends a Controller command on the leader and waits until it is applied.
func (s *Service) Propose(ctx context.Context, cmd command.Command) error {
	_, err := s.submitProposal(ctx, proposalRequest{cmd: cmd})
	return err
}

// ProposeResult appends a Controller command and returns its FSM apply outcome.
func (s *Service) ProposeResult(ctx context.Context, cmd command.Command) (ProposalResult, error) {
	return s.submitProposal(ctx, proposalRequest{cmd: cmd})
}

// CheckProposalAdmission checks local lifecycle and known leadership only. It
// performs no I/O, reserves no capacity and proves no current quorum. A later
// ProposeResult must still recheck admission and obtain its real apply receipt.
func (s *Service) CheckProposalAdmission(ctx context.Context) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if s == nil {
		return ErrNotStarted
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	if !s.started || s.stopping {
		if s.stopped || s.stopping {
			return ErrStopped
		}
		return ErrNotStarted
	}
	if s.leaderID.Load() != s.cfg.NodeID {
		return ErrNotLeader
	}
	return nil
}

// ProbePropose appends an empty Raft entry and waits until it is applied.
// It verifies the Controller proposal write path without mutating Controller cluster state.
func (s *Service) ProbePropose(ctx context.Context) error {
	_, err := s.submitProposal(ctx, proposalRequest{probe: true})
	return err
}

func (s *Service) submitMembershipChange(ctx context.Context, cc raftpb.ConfChange) (MembershipChangeResult, error) {
	if cc.NodeID == 0 {
		return MembershipChangeResult{}, ErrInvalidConfig
	}
	_, membership, err := s.submitProposalRequest(ctx, proposalRequest{confChange: &cc})
	return membership, err
}

// CompactLog forces a local Controller Raft log compaction attempt.
func (s *Service) CompactLog(ctx context.Context) (LogCompactionResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	result := LogCompactionResult{NodeID: s.cfg.NodeID}
	s.mu.Lock()
	if !s.started {
		stopped := s.stopped
		s.mu.Unlock()
		result.SkippedReason = LogCompactionSkipNotStarted
		err := ErrNotStarted
		if stopped {
			err = ErrStopped
		}
		if err != nil {
			result.Error = err.Error()
		}
		s.recordCompactionStatus(LogCompactionTriggerManual, result, err)
		return result, err
	}
	if s.stopping {
		s.mu.Unlock()
		result.SkippedReason = LogCompactionSkipNotStarted
		result.Error = ErrStopped.Error()
		s.recordCompactionStatus(LogCompactionTriggerManual, result, ErrStopped)
		return result, ErrStopped
	}
	compactCh := s.compact
	stopCh := s.stopCh
	doneCh := s.doneCh
	s.mu.Unlock()
	if compactCh == nil {
		err := fmt.Errorf("%w: compaction loop unavailable", ErrNotStarted)
		result.SkippedReason = LogCompactionSkipNotStarted
		result.Error = err.Error()
		s.recordCompactionStatus(LogCompactionTriggerManual, result, err)
		return result, err
	}

	req := compactRequest{ctx: ctx, resp: make(chan compactResponse, 1)}
	select {
	case compactCh <- req:
	case <-ctx.Done():
		return result, ctx.Err()
	case <-doneCh:
		return result, s.currentError()
	case <-stopCh:
		return result, ErrStopped
	}

	select {
	case resp := <-req.resp:
		return resp.result, resp.err
	case <-ctx.Done():
		return result, ctx.Err()
	case <-doneCh:
		return result, s.currentError()
	case <-stopCh:
		return result, ErrStopped
	}
}

func (s *Service) submitProposal(ctx context.Context, req proposalRequest) (ProposalResult, error) {
	result, _, err := s.submitProposalRequest(ctx, req)
	return result, err
}

func (s *Service) submitProposalRequest(ctx context.Context, req proposalRequest) (ProposalResult, MembershipChangeResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if !s.started {
		stopped := s.stopped
		s.mu.Unlock()
		if stopped {
			return ProposalResult{}, MembershipChangeResult{}, ErrStopped
		}
		return ProposalResult{}, MembershipChangeResult{}, ErrNotStarted
	}
	if s.stopping {
		s.mu.Unlock()
		return ProposalResult{}, MembershipChangeResult{}, ErrStopped
	}
	proposalCh := s.proposal
	stopCh := s.stopCh
	doneCh := s.doneCh
	s.mu.Unlock()

	req.ctx = ctx
	req.resp = make(chan proposalResponse, 1)
	select {
	case proposalCh <- req:
	case <-ctx.Done():
		return ProposalResult{}, MembershipChangeResult{}, ctx.Err()
	case <-doneCh:
		return ProposalResult{}, MembershipChangeResult{}, s.currentError()
	case <-stopCh:
		return ProposalResult{}, MembershipChangeResult{}, ErrStopped
	}

	select {
	case resp := <-req.resp:
		return resp.result, resp.membership, resp.err
	case <-ctx.Done():
		return ProposalResult{}, MembershipChangeResult{}, ctx.Err()
	case <-doneCh:
		return ProposalResult{}, MembershipChangeResult{}, s.currentError()
	case <-stopCh:
		return ProposalResult{}, MembershipChangeResult{}, ErrStopped
	}
}

// Step delivers an inbound Raft protocol message to the local RawNode run loop.
func (s *Service) Step(ctx context.Context, msg raftpb.Message) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if msg.To != 0 && msg.To != s.cfg.NodeID {
		return nil
	}
	// Peer-forwarded reads would bypass the local token bound and term guard.
	if msg.Type == raftpb.MsgReadIndex || msg.Type == raftpb.MsgReadIndexResp {
		return ErrReadBarrierForwardingUnsupported
	}
	s.mu.Lock()
	if !s.started {
		s.mu.Unlock()
		return ErrNotStarted
	}
	if s.stopping {
		s.mu.Unlock()
		return ErrStopped
	}
	stepCh := s.stepCh
	stopCh := s.stopCh
	doneCh := s.doneCh
	s.mu.Unlock()

	started := time.Now()
	select {
	case stepCh <- msg:
		s.observeStepQueue(stepCh)
		s.observeStepEnqueue("ok", time.Since(started))
		return nil
	case <-ctx.Done():
		s.observeStepQueue(stepCh)
		s.observeStepEnqueue("err", time.Since(started))
		return ctx.Err()
	case <-doneCh:
		s.observeStepQueue(stepCh)
		s.observeStepEnqueue("err", time.Since(started))
		return s.currentError()
	case <-stopCh:
		s.observeStepQueue(stepCh)
		s.observeStepEnqueue("err", time.Since(started))
		return ErrStopped
	}
}

// TryStep attempts a non-blocking enqueue into the Raft step queue so callers
// can skip allocating a per-message timeout context when queue capacity is
// immediately available. Returns (false, nil) when the queue is full.
func (s *Service) TryStep(ctx context.Context, msg raftpb.Message) (bool, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return true, err
		}
	}
	if msg.To != 0 && msg.To != s.cfg.NodeID {
		return true, nil
	}
	if msg.Type == raftpb.MsgReadIndex || msg.Type == raftpb.MsgReadIndexResp {
		return true, ErrReadBarrierForwardingUnsupported
	}
	s.mu.Lock()
	if !s.started {
		s.mu.Unlock()
		return true, ErrNotStarted
	}
	if s.stopping {
		s.mu.Unlock()
		return true, ErrStopped
	}
	stepCh := s.stepCh
	stopCh := s.stopCh
	doneCh := s.doneCh
	s.mu.Unlock()

	select {
	case <-doneCh:
		s.observeStepQueue(stepCh)
		s.observeStepEnqueue("err", 0)
		return true, s.currentError()
	case <-stopCh:
		s.observeStepQueue(stepCh)
		s.observeStepEnqueue("err", 0)
		return true, ErrStopped
	default:
	}
	select {
	case stepCh <- msg:
		s.observeStepQueue(stepCh)
		s.observeStepEnqueue("ok", 0)
		return true, nil
	default:
		return false, nil
	}
}

func (s *Service) observeStepQueue(stepCh chan raftpb.Message) {
	if s == nil || s.cfg.Observer == nil || stepCh == nil {
		return
	}
	s.cfg.Observer.SetStepQueueDepth(len(stepCh), cap(stepCh))
}

func (s *Service) observeStepEnqueue(result string, d time.Duration) {
	if s == nil || s.cfg.Observer == nil {
		return
	}
	if d < 0 {
		d = 0
	}
	s.cfg.Observer.ObserveStepEnqueue(result, d)
}

// LeaderID returns the leader currently known to this service.
func (s *Service) LeaderID() uint64 {
	if s == nil {
		return 0
	}
	return s.leaderID.Load()
}

// Status returns a goroutine-safe snapshot of the local Controller Raft status.
func (s *Service) Status() Status {
	if s == nil {
		return Status{Role: RoleUnknown}
	}
	s.statusMu.RLock()
	st := cloneStatus(s.status)
	s.statusMu.RUnlock()
	if s.cfg.StateMachine != nil && s.cfg.StateMachine.IsDegraded() {
		st.Degraded = true
	}
	s.mu.Lock()
	store := s.store
	s.mu.Unlock()
	if store != nil {
		if first, err := store.FirstIndex(); err == nil {
			st.FirstIndex = first
		}
		if last, err := store.LastIndex(); err == nil {
			st.LastIndex = last
		}
		if snap, err := store.Snapshot(); err == nil {
			st.SnapshotIndex = snap.Metadata.Index
			st.SnapshotTerm = snap.Metadata.Term
		}
	}
	if st.NodeID == 0 {
		st.NodeID = s.cfg.NodeID
	}
	if st.Role == "" {
		st.Role = RoleUnknown
	}
	return st
}

func (s *Service) recordCompactionStatus(trigger string, result LogCompactionResult, err error) {
	if s == nil {
		return
	}
	now := time.Now()
	s.statusMu.Lock()
	st := s.status
	status := st.Compaction
	status.Enabled = s.cfg.SnapshotCount > 0
	status.TriggerEntries = s.cfg.SnapshotCount
	status.CheckInterval = s.cfg.SnapshotMinInterval
	status.LastTrigger = trigger
	status.LastAttemptAt = now
	status.LastAppliedIndex = result.AppliedIndex
	status.BeforeSnapshotIndex = result.BeforeSnapshotIndex
	status.AfterSnapshotIndex = result.AfterSnapshotIndex
	status.Compacted = result.Compacted
	status.SkippedReason = result.SkippedReason
	if err != nil {
		status.LastError = err.Error()
		status.LastErrorAt = now
	} else if result.Error != "" {
		status.LastError = result.Error
		status.LastErrorAt = now
	} else if result.Compacted {
		status.LastSuccessAt = now
		status.LastError = ""
		status.LastErrorAt = time.Time{}
	} else {
		status.LastError = ""
		status.LastErrorAt = time.Time{}
	}
	st.Compaction = status
	s.status = st
	s.statusMu.Unlock()
}

// joinFinishedRunLocked waits, without holding s.mu, until a run loop that
// already left the started state (it failed on its own) finishes its deferred
// durable shutdown. A new Start must not open the store while the previous
// owner may still write its checkpoint. The caller holds s.mu.
func (s *Service) joinFinishedRunLocked() {
	for !s.started && s.doneCh != nil {
		doneCh := s.doneCh
		s.mu.Unlock()
		<-doneCh
		s.mu.Lock()
		if s.doneCh == doneCh {
			s.doneCh = nil
		}
	}
}
