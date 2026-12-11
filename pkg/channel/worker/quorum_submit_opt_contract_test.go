package worker

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/channel/replication"
	"github.com/stretchr/testify/require"
)

type contractQuorumSubmitter struct {
	captureDurableQuorumLog
	mode        string
	submitCalls atomic.Int64
	lateDone    chan func(replication.Receipt, error)
}

func (s *contractQuorumSubmitter) Commit(context.Context, replication.Proposal) (replication.Receipt, error) {
	return replication.Receipt{}, nil
}

func (s *contractQuorumSubmitter) SubmitCommit(_ context.Context, _ replication.Proposal, done func(replication.Receipt, error)) error {
	s.submitCalls.Add(1)
	switch s.mode {
	case "sync_err":
		return errors.New("submit rejected")
	case "duplicate_cb":
		done(replication.Receipt{HW: 11}, nil)
		done(replication.Receipt{HW: 99}, errors.New("late duplicate"))
		return nil
	case "panic_after_capture":
		if s.lateDone != nil {
			s.lateDone <- done
		}
		panic("submitter exploded")
	default:
		done(replication.Receipt{HW: 7}, nil)
		return nil
	}
}

func TestRunDeferredQuorumCommitFailureModes(t *testing.T) {
	t.Run("duplicate_callback_completes_once", func(t *testing.T) {
		log := &contractQuorumSubmitter{mode: "duplicate_cb"}
		sink := &captureSink{ch: make(chan Result, 4)}
		pool, err := NewPool(PoolConfig{Name: "q-dup", Workers: 1, QueueSize: 4}, Deps{QuorumLog: log}, sink)
		require.NoError(t, err)
		defer pool.Close()

		require.NoError(t, pool.Submit(context.Background(), quorumCommitTask(1)))
		res := <-sink.ch
		require.NoError(t, res.Err)
		require.Equal(t, uint64(11), res.QuorumCommit.Receipt.HW)
		require.Equal(t, 1, sink.Len())
		require.NoError(t, pool.Close())
	})

	t.Run("sync_error_releases_budget_and_completes_once", func(t *testing.T) {
		log := &contractQuorumSubmitter{mode: "sync_err"}
		sink := &captureSink{ch: make(chan Result, 4)}
		pool, err := NewPool(PoolConfig{Name: "q-err", Workers: 1, QueueSize: 1}, Deps{QuorumLog: log}, sink)
		require.NoError(t, err)
		defer pool.Close()

		require.NoError(t, pool.Submit(context.Background(), quorumCommitTask(2)))
		res := <-sink.ch
		require.Error(t, res.Err)
		require.NoError(t, pool.Close())
	})

	t.Run("panic_recovers_as_ambiguous_and_late_callback_is_noop", func(t *testing.T) {
		lateDone := make(chan func(replication.Receipt, error), 1)
		log := &contractQuorumSubmitter{mode: "panic_after_capture", lateDone: lateDone}
		sink := &captureSink{ch: make(chan Result, 4)}
		pool, err := NewPool(PoolConfig{Name: "q-panic", Workers: 1, QueueSize: 4}, Deps{QuorumLog: log}, sink)
		require.NoError(t, err)
		defer pool.Close()

		require.NoError(t, pool.Submit(context.Background(), quorumCommitTask(3)))
		res := <-sink.ch
		require.ErrorIs(t, res.Err, errQuorumSubmitPanic)
		// Late callback after panic recovery must not double-decrement WaitGroup or re-publish.
		fn := <-lateDone
		fn(replication.Receipt{HW: 42}, nil)
		require.Equal(t, 1, sink.Len())
		require.NoError(t, pool.Close())
	})
}

type noopSink struct{}

func (noopSink) Complete(Result) {}

func BenchmarkRunDeferredQuorumCommit(b *testing.B) {
	log := &contractQuorumSubmitter{mode: "ok"}
	pool, err := NewPool(PoolConfig{Name: "q-bench", Workers: 1, QueueSize: 4}, Deps{QuorumLog: log}, noopSink{})
	if err != nil {
		b.Fatalf("NewPool: %v", err)
	}
	defer pool.Close()

	task := quorumCommitTask(1)
	ctx := context.Background()
	now := time.Now()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pool.outstanding.Add(1)
		pool.runDeferredQuorumCommit(ctx, queuedTask{task: task, enqueuedAt: now}, log)
	}
}
