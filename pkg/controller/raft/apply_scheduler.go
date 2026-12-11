package raft

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/controller/command"
	"github.com/WuKongIM/WuKongIM/pkg/controller/fsm"
	"github.com/WuKongIM/WuKongIM/pkg/controller/state"
	"github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"go.etcd.io/raft/v3/raftpb"
)

type batchApplier interface {
	ApplyBatch(context.Context, []fsm.AppliedCommand) (fsm.BatchApplyResult, error)
}

type batchResultsApplier interface {
	ApplyBatchNoFinalState(context.Context, []fsm.AppliedCommand) ([]fsm.ApplyResult, error)
}

type snapshotRestorer interface {
	Restore(context.Context, state.ClusterState) error
}

type appliedMarker interface {
	MarkAppliedBatch(context.Context, uint64) error
}

type applyCompletion func(index uint64, result ProposalResult, err error)
type membershipCompletion func(index uint64, result MembershipChangeResult, err error)

type applySchedulerConfig struct {
	MaxEntries int
	MaxBytes   uint64
	MaxDelay   time.Duration
}

type toApply struct {
	entries     []raftpb.Entry
	snapshot    raftpb.Snapshot
	confChangeC chan confChangeRequest
}

type confChangeRequest struct {
	entry raftpb.Entry
	resp  chan confChangeResult
}

type confChangeResult struct {
	state raftpb.ConfState
	err   error
}

type applyScheduler struct {
	cfg                applySchedulerConfig
	applier            batchApplier
	marker             appliedMarker
	complete           applyCompletion
	completeMembership membershipCompletion
	onApplied          func(context.Context, uint64) error
	onTaskTransitions  func([]fsm.TaskTransition)
	batchBuf           []fsm.AppliedCommand
	indexesBuf         []uint64

	ctx    context.Context
	cancel context.CancelFunc
	jobs   chan toApply
	done   chan struct{}
	errMu  sync.Mutex
	err    error

	goroutines *goroutine.Registry
}

func newApplyScheduler(cfg applySchedulerConfig, applier batchApplier, marker appliedMarker, complete applyCompletion) *applyScheduler {
	if cfg.MaxEntries <= 0 {
		cfg.MaxEntries = 128
	}
	if cfg.MaxBytes == 0 {
		cfg.MaxBytes = 4 << 20
	}
	if cfg.MaxDelay == 0 {
		cfg.MaxDelay = 2 * time.Millisecond
	}
	return &applyScheduler{cfg: cfg, applier: applier, marker: marker, complete: complete, jobs: make(chan toApply, 1024), done: make(chan struct{})}
}

func (s *applyScheduler) start(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.ctx, s.cancel = context.WithCancel(ctx)
	goroutine.SafeGo(s.goroutines, goroutine.TaskControllerRaftApply, s.run)
}

func (s *applyScheduler) stop() error {
	if s.cancel != nil {
		s.cancel()
	}
	<-s.done
	return s.currentError()
}

func (s *applyScheduler) enqueue(ctx context.Context, job toApply) error {
	return s.enqueueWithStop(ctx, job, nil)
}

// enqueueWithStop preserves bounded ownership when the service stops while
// the asynchronous apply queue is full.
func (s *applyScheduler) enqueueWithStop(ctx context.Context, job toApply, stop <-chan struct{}) error {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case s.jobs <- job:
		return nil
	case <-stop:
		return ErrStopped
	case <-ctx.Done():
		return ctx.Err()
	case <-s.ctx.Done():
		return s.currentError()
	}
}

func (s *applyScheduler) run() {
	defer close(s.done)
	for {
		select {
		case <-s.ctx.Done():
			return
		case job := <-s.jobs:
			if err := s.applyJob(s.ctx, job); err != nil {
				s.setError(err)
				s.cancel()
				return
			}
		}
	}
}

func (s *applyScheduler) applyJob(ctx context.Context, job toApply) error {
	if len(job.snapshot.Data) > 0 || job.snapshot.Metadata.Index > 0 {
		if len(job.snapshot.Data) > 0 {
			st, err := state.Decode(job.snapshot.Data)
			if err != nil {
				return err
			}
			if st.AppliedRaftIndex < job.snapshot.Metadata.Index {
				st.AppliedRaftIndex = job.snapshot.Metadata.Index
			}
			restorer, ok := s.applier.(snapshotRestorer)
			if !ok || restorer == nil {
				return fmt.Errorf("controller/raft: snapshot restore not supported by state machine")
			}
			if err := restorer.Restore(ctx, st); err != nil {
				return err
			}
		}
		if err := s.marker.MarkAppliedBatch(ctx, job.snapshot.Metadata.Index); err != nil {
			return err
		}
		if err := s.notifyApplied(ctx, job.snapshot.Metadata.Index); err != nil {
			return err
		}
	}
	return s.applyEntries(ctx, job.entries, job.confChangeC)
}

const maxRetainedApplyScratchCap = 64

func (s *applyScheduler) applyEntries(ctx context.Context, entries []raftpb.Entry, confChangeC chan confChangeRequest) error {
	if len(entries) == 0 {
		return nil
	}
	wantCap := min(len(entries), s.cfg.MaxEntries)
	batch := s.batchBuf[:0]
	if cap(batch) < wantCap {
		batch = make([]fsm.AppliedCommand, 0, wantCap)
	}
	indexes := s.indexesBuf[:0]
	if cap(indexes) < wantCap {
		indexes = make([]uint64, 0, wantCap)
	}
	defer func() {
		clear(batch)
		if cap(batch) <= maxRetainedApplyScratchCap {
			s.batchBuf = batch[:0]
		} else {
			s.batchBuf = nil
		}
		if cap(indexes) <= maxRetainedApplyScratchCap {
			s.indexesBuf = indexes[:0]
		} else {
			s.indexesBuf = nil
		}
	}()
	var batchBytes uint64
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		var (
			results []fsm.ApplyResult
			err     error
		)
		if fast, ok := s.applier.(batchResultsApplier); ok {
			results, err = fast.ApplyBatchNoFinalState(ctx, batch)
		} else {
			var batchResult fsm.BatchApplyResult
			batchResult, err = s.applier.ApplyBatch(ctx, batch)
			results = batchResult.Results
		}
		if err != nil {
			return err
		}
		if len(results) != len(batch) {
			return fmt.Errorf("controller/raft: apply result count %d does not match command count %d", len(results), len(batch))
		}
		transitions := collectTaskTransitions(results)
		last := indexes[len(indexes)-1]
		if err := s.marker.MarkAppliedBatch(ctx, last); err != nil {
			return err
		}
		if err := s.notifyApplied(ctx, last); err != nil {
			return err
		}
		s.notifyTaskTransitions(transitions)
		for i, applyResult := range results {
			var proposalErr error
			if applyResult.Rejected {
				proposalErr = ProposalRejectedError{Index: indexes[i], Reason: applyResult.Reason}
			}
			if s.complete != nil {
				s.complete(indexes[i], proposalResultFromApplyResult(applyResult), proposalErr)
			}
		}
		clear(batch)
		batch = batch[:0]
		indexes = indexes[:0]
		batchBytes = 0
		return nil
	}

	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		switch entry.Type {
		case raftpb.EntryNormal:
			if len(entry.Data) == 0 {
				if err := flush(); err != nil {
					return err
				}
				if err := s.marker.MarkAppliedBatch(ctx, entry.Index); err != nil {
					return err
				}
				if err := s.notifyApplied(ctx, entry.Index); err != nil {
					return err
				}
				if s.complete != nil {
					s.complete(entry.Index, ProposalResult{Noop: true, AppliedRaftIndex: entry.Index}, nil)
				}
				continue
			}
			cmd, err := command.Decode(entry.Data)
			if err != nil {
				return err
			}
			if len(batch) >= s.cfg.MaxEntries || (len(batch) > 0 && batchBytes+uint64(len(entry.Data)) > s.cfg.MaxBytes) {
				if err := flush(); err != nil {
					return err
				}
			}
			batch = append(batch, fsm.AppliedCommand{Index: entry.Index, Term: entry.Term, Command: cmd})
			indexes = append(indexes, entry.Index)
			batchBytes += uint64(len(entry.Data))
		case raftpb.EntryConfChange, raftpb.EntryConfChangeV2:
			if err := flush(); err != nil {
				return err
			}
			membership := MembershipChangeResult{Index: entry.Index}
			if confChangeC != nil {
				req := confChangeRequest{entry: entry, resp: make(chan confChangeResult, 1)}
				select {
				case confChangeC <- req:
				case <-ctx.Done():
					return ctx.Err()
				}
				select {
				case result := <-req.resp:
					membership.ConfState = result.state
					if result.err != nil {
						if s.completeMembership != nil {
							s.completeMembership(entry.Index, membership, result.err)
						}
						return result.err
					}
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			if err := s.marker.MarkAppliedBatch(ctx, entry.Index); err != nil {
				if s.completeMembership != nil {
					s.completeMembership(entry.Index, membership, err)
				}
				return err
			}
			if err := s.notifyApplied(ctx, entry.Index); err != nil {
				if s.completeMembership != nil {
					s.completeMembership(entry.Index, membership, err)
				}
				return err
			}
			if s.completeMembership != nil {
				s.completeMembership(entry.Index, membership, nil)
			}
		}
	}
	return flush()
}

func proposalResultFromApplyResult(result fsm.ApplyResult) ProposalResult {
	out := ProposalResult{
		Changed:          result.Changed,
		Updated:          result.Updated,
		Noop:             result.Noop,
		Rejected:         result.Rejected,
		Reason:           result.Reason,
		Revision:         result.Revision,
		AppliedRaftIndex: result.AppliedRaftIndex,
	}
	if result.PresenceOwnerSet != nil {
		set := result.PresenceOwnerSet.Clone()
		out.PresenceOwnerSet = &set
	}
	if result.PresenceGeneration != nil {
		generation := *result.PresenceGeneration
		out.PresenceGeneration = &generation
	}
	return out
}

func (s *applyScheduler) notifyApplied(ctx context.Context, index uint64) error {
	if s.onApplied == nil || index == 0 {
		return nil
	}
	return s.onApplied(ctx, index)
}

func (s *applyScheduler) notifyTaskTransitions(items []fsm.TaskTransition) {
	if s.onTaskTransitions == nil || len(items) == 0 {
		return
	}
	s.onTaskTransitions(items)
}

func collectTaskTransitions(results []fsm.ApplyResult) []fsm.TaskTransition {
	var out []fsm.TaskTransition
	for _, result := range results {
		out = append(out, result.TaskTransitions...)
	}
	return out
}

func (s *applyScheduler) setError(err error) {
	s.errMu.Lock()
	s.err = err
	s.errMu.Unlock()
}

func (s *applyScheduler) currentError() error {
	s.errMu.Lock()
	defer s.errMu.Unlock()
	if s.err != nil {
		return s.err
	}
	return ErrStopped
}
