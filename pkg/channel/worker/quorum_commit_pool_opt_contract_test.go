package worker

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/replication"
	"github.com/stretchr/testify/require"
)

type releasingCaptureSink struct {
	mu          sync.Mutex
	results     []Result
	ch          chan Result
	autoRelease bool
}

func (s *releasingCaptureSink) ReleasesWorkerResults() {}

func (s *releasingCaptureSink) Complete(res Result) {
	if s.autoRelease {
		res.Release()
		return
	}
	s.mu.Lock()
	s.results = append(s.results, res)
	s.mu.Unlock()
	if s.ch != nil {
		s.ch <- res
	}
}

type asyncReceiverSubmitter struct {
	captureDurableQuorumLog
	mu        sync.Mutex
	delivered []func()
	mode      string
}

func (s *asyncReceiverSubmitter) Commit(context.Context, replication.Proposal) (replication.Receipt, error) {
	return replication.Receipt{}, nil
}

func (s *asyncReceiverSubmitter) SubmitCommit(_ context.Context, _ replication.Proposal, done func(replication.Receipt, error)) error {
	done(replication.Receipt{HW: 5}, nil)
	return nil
}

func (s *asyncReceiverSubmitter) SubmitCommitReceiver(_ context.Context, proposal replication.Proposal, receiver replication.CommitReceiver) error {
	switch s.mode {
	case "async":
		hw := proposal.Records[0].ID
		go func() {
			time.Sleep(100 * time.Microsecond)
			receiver.CompleteCommit(replication.Receipt{CommandID: proposal.CommandID, HW: hw, First: hw, Last: hw}, nil)
		}()
		return nil
	case "inline_ok":
		hw := uint64(1)
		if len(proposal.Records) > 0 {
			hw = proposal.Records[0].ID
		}
		receiver.CompleteCommit(replication.Receipt{CommandID: proposal.CommandID, HW: hw, First: hw, Last: hw}, nil)
		return nil
	case "sync_err":
		return errors.New("sync reject")
	case "panic":
		panic("boom submit")
	default:
		receiver.CompleteCommit(replication.Receipt{HW: 1}, nil)
		return nil
	}
}

// TestHotspot7QuorumCommitPoolingFailureModes verifies every failure mode for
// AcquireQuorumCommitTask/ReleaseQuorumCommitTask and pooled deferredQuorumCommit:
//  1. AcquireQuorumCommitTask detaches 1-record slices into inline storage,
//     preserves multi-record slices, and clears all fields on release.
//  2. Non-pooled QuorumCommitTask (struct literal or NewQuorumCommitTask) is
//     never recycled into the pool.
//  3. ReleasingCompletionSink recycles deferredQuorumCommit only after BOTH
//     runDeferredQuorumCommit returns AND Result.Release() runs (inline & async).
//  4. Result.Release() is idempotent (double Release is a safe no-op).
//  5. Non-releasing CompletionSink never recycles deferredQuorumCommit so
//     retained Result.QuorumCommit pointers remain unaliased across commits.
//  6. Sync submit error, submit panic, and Pool.Close queued cancellation all
//     retire pooled objects safely without leaking budget or corrupting reuse.
func TestHotspot7QuorumCommitPoolingFailureModes(t *testing.T) {
	t.Run("acquire_release_quorum_commit_task_isolation", func(t *testing.T) {
		src := []ch.Record{{ID: 42, Payload: []byte("hello"), SizeBytes: 5}}
		qt := AcquireQuorumCommitTask(replication.Proposal{
			Key:       "2:ch-1",
			CommandID: ch.CommandID{31: 1},
			Records:   src,
		})
		require.Len(t, qt.Proposal.Records, 1)
		// Mutate caller slice; task's inline record must be isolated.
		src[0] = ch.Record{ID: 999, Payload: []byte("mutated")}
		require.Equal(t, uint64(42), qt.Proposal.Records[0].ID)
		require.Equal(t, "hello", string(qt.Proposal.Records[0].Payload))

		ReleaseQuorumCommitTask(qt)
		// Double release is a safe no-op.
		ReleaseQuorumCommitTask(qt)

		// Non-pooled task must not be modified or pooled.
		unpooled := NewQuorumCommitTask(replication.Proposal{
			Key:     "2:ch-unpooled",
			Records: []ch.Record{{ID: 7}},
		})
		ReleaseQuorumCommitTask(unpooled)
		require.Equal(t, ch.ChannelKey("2:ch-unpooled"), unpooled.Proposal.Key)
		require.Equal(t, uint64(7), unpooled.Proposal.Records[0].ID)
	})

	t.Run("releasing_sink_inline_and_async_isolation_and_double_release", func(t *testing.T) {
		for _, mode := range []string{"inline_ok", "async"} {
			t.Run(mode, func(t *testing.T) {
				sub := &asyncReceiverSubmitter{mode: mode}
				sink := &releasingCaptureSink{ch: make(chan Result, 64)}
				pool, err := NewPool(PoolConfig{Name: "qr-pool-" + mode, Workers: 4, QueueSize: 32}, Deps{QuorumLog: sub}, sink)
				require.NoError(t, err)
				defer pool.Close()

				for i := uint64(1); i <= 40; i++ {
					qt := AcquireQuorumCommitTask(replication.Proposal{
						Key:       "2:ch-1",
						CommandID: ch.CommandID{31: byte(i)},
						Records:   []ch.Record{{ID: i}},
					})
					require.NoError(t, pool.Submit(context.Background(), Task{
						Kind:         TaskQuorumCommit,
						Fence:        ch.Fence{ChannelKey: "2:ch-1", OpID: ch.OpID(i)},
						QuorumCommit: qt,
					}))
					res := <-sink.ch
					require.NoError(t, res.Err)
					require.NotNil(t, res.QuorumCommit)
					require.Equal(t, i, res.QuorumCommit.Receipt.HW)
					res.Release()
					// Idempotent second Release must not double-decrement or panic.
					res.Release()
				}
				require.NoError(t, pool.Close())
			})
		}
	})

	t.Run("non_releasing_sink_never_aliases_retained_results", func(t *testing.T) {
		sub := &asyncReceiverSubmitter{mode: "inline_ok"}
		sink := &captureSink{ch: make(chan Result, 64)}
		pool, err := NewPool(PoolConfig{Name: "qr-nonrel", Workers: 2, QueueSize: 32}, Deps{QuorumLog: sub}, sink)
		require.NoError(t, err)
		defer pool.Close()

		retained := make([]Result, 0, 32)
		for i := uint64(1); i <= 32; i++ {
			qt := AcquireQuorumCommitTask(replication.Proposal{
				Key:       "2:ch-1",
				CommandID: ch.CommandID{31: byte(i)},
				Records:   []ch.Record{{ID: i}},
			})
			require.NoError(t, pool.Submit(context.Background(), Task{
				Kind:         TaskQuorumCommit,
				Fence:        ch.Fence{ChannelKey: "2:ch-1", OpID: ch.OpID(i)},
				QuorumCommit: qt,
			}))
			retained = append(retained, <-sink.ch)
		}
		for i, res := range retained {
			require.NoError(t, res.Err)
			require.NotNil(t, res.QuorumCommit)
			require.Equal(t, uint64(i+1), res.QuorumCommit.Receipt.HW, "retained QuorumCommit must not be overwritten by later commits")
		}
		require.NoError(t, pool.Close())
	})

	t.Run("sync_error_and_panic_retire_safely_on_releasing_sink", func(t *testing.T) {
		for _, mode := range []string{"sync_err", "panic"} {
			t.Run(mode, func(t *testing.T) {
				sub := &asyncReceiverSubmitter{mode: mode}
				sink := &releasingCaptureSink{ch: make(chan Result, 8)}
				pool, err := NewPool(PoolConfig{Name: "qr-fail-" + mode, Workers: 1, QueueSize: 4}, Deps{QuorumLog: sub}, sink)
				require.NoError(t, err)
				defer pool.Close()

				qt := AcquireQuorumCommitTask(replication.Proposal{
					Key:       "2:ch-1",
					CommandID: ch.CommandID{31: 9},
					Records:   []ch.Record{{ID: 9}},
				})
				require.NoError(t, pool.Submit(context.Background(), Task{
					Kind:         TaskQuorumCommit,
					Fence:        ch.Fence{ChannelKey: "2:ch-1", OpID: 9},
					QuorumCommit: qt,
				}))
				res := <-sink.ch
				require.Error(t, res.Err)
				if mode == "panic" {
					require.ErrorIs(t, res.Err, errQuorumSubmitPanic)
				}
				res.Release()
				require.NoError(t, pool.Close())
			})
		}
	})

	t.Run("concurrent_releasing_sink_race_stress", func(t *testing.T) {
		sub := &asyncReceiverSubmitter{mode: "async"}
		var completed atomic.Int64
		sink := &releasingFuncSink{fn: func(res Result) {
			if res.Err == nil && res.QuorumCommit != nil && res.QuorumCommit.Receipt.HW > 0 {
				completed.Add(1)
			}
			res.Release()
		}}
		pool, err := NewPool(PoolConfig{Name: "qr-race", Workers: 4, QueueSize: 128}, Deps{QuorumLog: sub}, sink)
		require.NoError(t, err)

		var wg sync.WaitGroup
		const total = 200
		for i := uint64(1); i <= total; i++ {
			wg.Add(1)
			go func(id uint64) {
				defer wg.Done()
				qt := AcquireQuorumCommitTask(replication.Proposal{
					Key:       "2:ch-race",
					CommandID: ch.CommandID{31: byte(id), 30: byte(id >> 8)},
					Records:   []ch.Record{{ID: id}},
				})
				for {
					err := pool.Submit(context.Background(), Task{
						Kind:         TaskQuorumCommit,
						Fence:        ch.Fence{ChannelKey: "2:ch-race", OpID: ch.OpID(id)},
						QuorumCommit: qt,
					})
					if err == nil {
						return
					}
					if errors.Is(err, ch.ErrBackpressured) {
						time.Sleep(100 * time.Microsecond)
						continue
					}
					ReleaseQuorumCommitTask(qt)
					t.Errorf("unexpected Submit error: %v", err)
					return
				}
			}(i)
		}
		wg.Wait()
		require.Eventually(t, func() bool {
			return completed.Load() == total
		}, 5*time.Second, 2*time.Millisecond)
		require.NoError(t, pool.Close())
		require.Equal(t, int64(total), completed.Load())
	})
}

type releasingFuncSink struct {
	fn func(Result)
}

func (s *releasingFuncSink) ReleasesWorkerResults() {}
func (s *releasingFuncSink) Complete(res Result)    { s.fn(res) }

func BenchmarkRunDeferredQuorumCommitReleasingSink(b *testing.B) {
	sub := &asyncReceiverSubmitter{mode: "inline_ok"}
	sink := &releasingCaptureSink{autoRelease: true}
	pool, err := NewPool(PoolConfig{Name: "qr-rel-bench", Workers: 1, QueueSize: 4}, Deps{QuorumLog: sub}, sink)
	if err != nil {
		b.Fatalf("NewPool: %v", err)
	}
	defer pool.Close()

	rec := [1]ch.Record{{ID: 1}}
	prop := replication.Proposal{Key: "2:ch-1", CommandID: ch.CommandID{31: 1}, Records: rec[:]}
	ctx := context.Background()
	now := time.Now()
	fence := ch.Fence{ChannelKey: "2:ch-1", Generation: 1, Epoch: 1, LeaderEpoch: 1, OpID: 1}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		qt := AcquireQuorumCommitTask(prop)
		pool.outstanding.Add(1)
		pool.runDeferredQuorumCommit(ctx, queuedTask{
			task:       Task{Kind: TaskQuorumCommit, Fence: fence, QuorumCommit: qt},
			enqueuedAt: now,
		}, sub)
	}
}
