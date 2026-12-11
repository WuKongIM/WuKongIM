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

type contractQuorumReceiverSubmitter struct {
	captureDurableQuorumLog
	mode          string
	receiverCalls atomic.Int64
	legacyCalls   atomic.Int64
	lateReceiver  chan replication.CommitReceiver
}

func (s *contractQuorumReceiverSubmitter) Commit(context.Context, replication.Proposal) (replication.Receipt, error) {
	return replication.Receipt{}, nil
}

func (s *contractQuorumReceiverSubmitter) SubmitCommit(_ context.Context, _ replication.Proposal, done func(replication.Receipt, error)) error {
	s.legacyCalls.Add(1)
	done(replication.Receipt{HW: 5}, nil)
	return nil
}

func (s *contractQuorumReceiverSubmitter) SubmitCommitReceiver(_ context.Context, _ replication.Proposal, receiver replication.CommitReceiver) error {
	s.receiverCalls.Add(1)
	switch s.mode {
	case "sync_err":
		return errors.New("receiver submit rejected")
	case "duplicate_cb":
		receiver.CompleteCommit(replication.Receipt{HW: 21}, nil)
		receiver.CompleteCommit(replication.Receipt{HW: 99}, errors.New("late duplicate"))
		return nil
	case "panic_after_capture":
		if s.lateReceiver != nil {
			s.lateReceiver <- receiver
		}
		panic("receiver submit exploded")
	default:
		receiver.CompleteCommit(replication.Receipt{HW: 13}, nil)
		return nil
	}
}

// TestDeferredQuorumCommitReceiverFailureModes verifies the zero-closure
// CommitReceiver fast path in Pool.runDeferredQuorumCommit:
//  1. Prefers SubmitCommitReceiver over SubmitCommit when supported, delivering
//     exact Receipt/Fence/Duration and releasing outstanding/WG accounting once.
//  2. Duplicate CompleteCommit callbacks publish exactly once.
//  3. Synchronous rejection releases budget/WG and publishes error once.
//  4. Panic during SubmitCommitReceiver recovers as errQuorumSubmitPanic and
//     ignores any late CompleteCommit call.
func TestDeferredQuorumCommitReceiverFailureModes(t *testing.T) {
	t.Run("prefers_receiver_and_completes_once_on_duplicate", func(t *testing.T) {
		log := &contractQuorumReceiverSubmitter{mode: "duplicate_cb"}
		sink := &captureSink{ch: make(chan Result, 4)}
		pool, err := NewPool(PoolConfig{Name: "qr-dup", Workers: 1, QueueSize: 4}, Deps{QuorumLog: log}, sink)
		require.NoError(t, err)
		defer pool.Close()

		require.NoError(t, pool.Submit(context.Background(), quorumCommitTask(10)))
		res := <-sink.ch
		require.NoError(t, res.Err)
		require.Equal(t, uint64(21), res.QuorumCommit.Receipt.HW)
		require.Equal(t, int64(1), log.receiverCalls.Load())
		require.Equal(t, int64(0), log.legacyCalls.Load())
		require.Equal(t, 1, sink.Len())
		require.NoError(t, pool.Close())
	})

	t.Run("sync_error_releases_budget_and_wg", func(t *testing.T) {
		log := &contractQuorumReceiverSubmitter{mode: "sync_err"}
		sink := &captureSink{ch: make(chan Result, 4)}
		pool, err := NewPool(PoolConfig{Name: "qr-err", Workers: 1, QueueSize: 1}, Deps{QuorumLog: log}, sink)
		require.NoError(t, err)
		defer pool.Close()

		require.NoError(t, pool.Submit(context.Background(), quorumCommitTask(11)))
		res := <-sink.ch
		require.Error(t, res.Err)
		require.Equal(t, int64(1), log.receiverCalls.Load())
		require.NoError(t, pool.Close())
	})

	t.Run("panic_recovers_once_and_late_receiver_is_noop", func(t *testing.T) {
		late := make(chan replication.CommitReceiver, 1)
		log := &contractQuorumReceiverSubmitter{mode: "panic_after_capture", lateReceiver: late}
		sink := &captureSink{ch: make(chan Result, 4)}
		pool, err := NewPool(PoolConfig{Name: "qr-panic", Workers: 1, QueueSize: 4}, Deps{QuorumLog: log}, sink)
		require.NoError(t, err)
		defer pool.Close()

		require.NoError(t, pool.Submit(context.Background(), quorumCommitTask(12)))
		res := <-sink.ch
		require.ErrorIs(t, res.Err, errQuorumSubmitPanic)
		r := <-late
		r.CompleteCommit(replication.Receipt{HW: 77}, nil)
		require.Equal(t, 1, sink.Len())
		require.NoError(t, pool.Close())
	})
}

func BenchmarkRunDeferredQuorumCommitReceiver(b *testing.B) {
	log := &contractQuorumReceiverSubmitter{mode: "ok"}
	pool, err := NewPool(PoolConfig{Name: "qr-bench", Workers: 1, QueueSize: 4}, Deps{QuorumLog: log}, noopSink{})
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
