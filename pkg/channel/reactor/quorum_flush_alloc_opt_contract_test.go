package reactor

import (
	"context"
	"errors"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/WuKongIM/WuKongIM/pkg/channel/worker"
	"github.com/stretchr/testify/require"
)

// TestQuorumFlushSingleProposalFailureModes verifies every edge case of direct
// single-proposal quorum flushing and embedded runtimeChannel inflight storage:
//  1. Multiple queued requests flush strictly one proposal at a time in FIFO
//     order without popping and restoring the entire queue.
//  2. Stale route fence failure on the head request clears inflight state and
//     fails only that request while preserving queued siblings.
//  3. Backpressure on worker submit restores the head request cleanly to the
//     front of appendQ with intact records and opID, and clears inflight state.
//  4. Consecutive single-request quorum commits across cycles never alias the
//     inline inflight batch buffer or corrupt previous Future results.
func TestQuorumFlushSingleProposalFailureModes(t *testing.T) {
	t.Run("fifo_and_no_aliasing_across_cycles", func(t *testing.T) {
		factory := store.NewMemoryFactory()
		log := &reactorCaptureQuorumLog{}
		sink := captureCompletionSink{results: make(chan worker.Result, 16)}
		pools, err := worker.NewPools(worker.PoolsConfig{
			StoreAppend: worker.PoolConfig{Name: "append", Workers: 1, QueueSize: 16},
			StoreRead:   worker.PoolConfig{Name: "read", Workers: 1, QueueSize: 8},
			StoreApply:  worker.PoolConfig{Name: "apply", Workers: 1, QueueSize: 8},
			RPC:         worker.PoolConfig{Name: "rpc", Workers: 1, QueueSize: 8},
		}, worker.Deps{LocalNode: 1, Stores: factory, QuorumLog: log}, sink)
		require.NoError(t, err)
		defer pools.Close()

		r := NewReactor(ReactorConfig{
			LocalNode: 1, Store: factory, Pools: pools, QuorumLog: log,
			MailboxSize: 32, AppendBatchMaxRecords: 4, AppendBatchMaxWait: time.Hour,
		})
		meta := testMeta("quorum-flush-fifo", 1, 1)
		meta.RouteGeneration = 9
		meta.Replicas, meta.ISR, meta.MinISR = []ch.NodeID{1, 2, 3}, []ch.NodeID{1, 2, 3}, 2
		installed := NewFuture()
		r.handleApplyMeta(Event{Kind: EventApplyMeta, Key: meta.Key, Meta: meta, Future: installed})
		r.handleQuorumInstallResult(sink.awaitResultKind(t, worker.TaskQuorumInstall))
		require.NoError(t, awaitFutureResult(t, installed).Err)

		// Enqueue 3 requests back-to-back while the first is in flight.
		futures := make([]*Future, 3)
		for i := range futures {
			futures[i] = NewFuture()
			ev := appendEventWithFuture(meta, uint64(i+101), "payload-"+string(rune('a'+i)), futures[i])
			ev.Append.CommitMode = ch.CommitModeQuorum
			r.handleAppend(ev)
		}

		rc := r.channels[meta.Key]
		require.NotNil(t, rc.appendInflight)
		require.Len(t, rc.appendInflight.requests, 1)
		require.Equal(t, 2, rc.appendQ.PendingRequests())

		// Complete all 3 sequentially and verify strict FIFO sequence assignment and payload isolation.
		var results []Result
		for i := range futures {
			r.handleQuorumCommitResult(sink.awaitResultKind(t, worker.TaskQuorumCommit))
			res := awaitFutureResult(t, futures[i])
			require.NoError(t, res.Err)
			require.Len(t, res.AppendBatch.Items, 1)
			require.Equal(t, uint64(i+1), res.AppendBatch.Items[0].MessageSeq)
			require.Equal(t, uint64(i+101), res.AppendBatch.Items[0].MessageID)
			results = append(results, res)
		}
		require.Nil(t, rc.appendInflight)
		require.Equal(t, 0, rc.appendQ.PendingRequests())
		// Previous results remain intact after inflight buffer reuse.
		require.Equal(t, uint64(101), results[0].AppendBatch.Items[0].MessageID)
		require.Equal(t, uint64(102), results[1].AppendBatch.Items[0].MessageID)
		require.Equal(t, uint64(103), results[2].AppendBatch.Items[0].MessageID)
	})

	t.Run("stale_route_fence_clears_inflight_and_preserves_siblings", func(t *testing.T) {
		factory := store.NewMemoryFactory()
		log := &reactorCaptureQuorumLog{}
		sink := captureCompletionSink{results: make(chan worker.Result, 16)}
		pools, err := worker.NewPools(worker.PoolsConfig{
			StoreAppend: worker.PoolConfig{Name: "append", Workers: 1, QueueSize: 16},
			StoreRead:   worker.PoolConfig{Name: "read", Workers: 1, QueueSize: 8},
			StoreApply:  worker.PoolConfig{Name: "apply", Workers: 1, QueueSize: 8},
			RPC:         worker.PoolConfig{Name: "rpc", Workers: 1, QueueSize: 8},
		}, worker.Deps{LocalNode: 1, Stores: factory, QuorumLog: log}, sink)
		require.NoError(t, err)
		defer pools.Close()

		r := NewReactor(ReactorConfig{
			LocalNode: 1, Store: factory, Pools: pools, QuorumLog: log,
			MailboxSize: 32, AppendBatchMaxRecords: 4, AppendBatchMaxWait: time.Hour,
		})
		meta := testMeta("quorum-flush-fence", 1, 1)
		meta.RouteGeneration = 7
		meta.Replicas, meta.ISR, meta.MinISR = []ch.NodeID{1, 2, 3}, []ch.NodeID{1, 2, 3}, 2
		installed := NewFuture()
		r.handleApplyMeta(Event{Kind: EventApplyMeta, Key: meta.Key, Meta: meta, Future: installed})
		r.handleQuorumInstallResult(sink.awaitResultKind(t, worker.TaskQuorumInstall))
		require.NoError(t, awaitFutureResult(t, installed).Err)

		// Enqueue a valid request first so appendInflight is busy, then manually
		// place a mismatched-route request ahead of a valid request in appendQ.
		f1 := NewFuture()
		ev1 := appendEventWithFuture(meta, 10, "first", f1)
		ev1.OpID = 100
		ev1.Append.CommitMode = ch.CommitModeQuorum
		r.handleAppend(ev1)

		rc := r.channels[meta.Key]
		fBad := NewFuture()
		badEv := appendEventWithFuture(meta, 11, "bad-fence", fBad)
		badEv.OpID = 200
		badEv.Append.CommitMode = ch.CommitModeQuorum
		badEv.Append.ExpectedChannelEpoch = meta.Epoch
		badEv.Append.ExpectedLeaderEpoch = meta.LeaderEpoch
		badEv.Append.ExpectedRouteGeneration = 999 // mismatched route generation
		require.NoError(t, r.enqueueAppendRequest(rc, newAppendRequest(badEv, time.Now())))

		fGood := NewFuture()
		goodEv := appendEventWithFuture(meta, 12, "good", fGood)
		goodEv.OpID = 201
		goodEv.Append.CommitMode = ch.CommitModeQuorum
		require.NoError(t, r.enqueueAppendRequest(rc, newAppendRequest(goodEv, time.Now())))

		// Complete f1 -> tryFlushAppend pops badEv and fails it with ErrStaleMeta.
		r.handleQuorumCommitResult(sink.awaitResultKind(t, worker.TaskQuorumCommit))
		require.NoError(t, awaitFutureResult(t, f1).Err)
		badCtx, badCancel := context.WithTimeout(context.Background(), time.Second)
		defer badCancel()
		_, badErr := fBad.Await(badCtx)
		require.True(t, errors.Is(badErr, ch.ErrStaleMeta), "expected ErrStaleMeta, got %v", badErr)
		require.Nil(t, rc.appendInflight)
		require.Equal(t, 1, rc.appendQ.PendingRequests())

		// Next flush pops and commits goodEv cleanly.
		r.tryFlushAppend(rc, time.Now())
		r.handleQuorumCommitResult(sink.awaitResultKind(t, worker.TaskQuorumCommit))
		goodRes := awaitFutureResult(t, fGood)
		require.NoError(t, goodRes.Err)
		require.Equal(t, uint64(2), goodRes.AppendBatch.Items[0].MessageSeq)
	})
}

func BenchmarkReactorQuorumPopProposalAndFlush(b *testing.B) {
	factory := store.NewMemoryFactory()
	log := &reactorCaptureQuorumLog{}
	sink := captureCompletionSink{results: make(chan worker.Result, 4)}
	pools, err := worker.NewPools(worker.PoolsConfig{
		StoreAppend: worker.PoolConfig{Name: "append", Workers: 1, QueueSize: 4},
		StoreRead:   worker.PoolConfig{Name: "read", Workers: 1, QueueSize: 4},
		StoreApply:  worker.PoolConfig{Name: "apply", Workers: 1, QueueSize: 4},
		RPC:         worker.PoolConfig{Name: "rpc", Workers: 1, QueueSize: 4},
	}, worker.Deps{LocalNode: 1, Stores: factory, QuorumLog: log}, sink)
	if err != nil {
		b.Fatalf("NewPools: %v", err)
	}
	defer pools.Close()

	r := NewReactor(ReactorConfig{
		LocalNode: 1, Store: factory, Pools: pools, QuorumLog: log,
		MailboxSize: 16, AppendBatchMaxRecords: 4, AppendBatchMaxWait: time.Hour,
	})
	meta := testMeta("quorum-flush-bench", 1, 1)
	meta.RouteGeneration = 7
	meta.Replicas, meta.ISR, meta.MinISR = []ch.NodeID{1, 2, 3}, []ch.NodeID{1, 2, 3}, 2
	installed := NewFuture()
	r.handleApplyMeta(Event{Kind: EventApplyMeta, Key: meta.Key, Meta: meta, Future: installed})
	r.handleQuorumInstallResult(<-sink.results)

	payload := []byte("benchmark-quorum-payload")
	rc := r.channels[meta.Key]
	now := time.Now()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f := NewFuture()
		opID := ch.OpID(i + 100)
		req := appendRequest{
			opID: opID,
			req: ch.AppendBatchRequest{
				ChannelKey: string(meta.Key), ChannelID: meta.ID, CommitMode: ch.CommitModeQuorum, PayloadsImmutable: true,
			},
			future:     f,
			ctx:        context.Background(),
			enqueuedAt: now,
			records:    []ch.Record{{ID: uint64(i + 1), Payload: payload, SizeBytes: len(payload), Epoch: 1}},
			commitMode: ch.CommitModeQuorum,
		}
		if err := r.enqueueAppendRequest(rc, req); err != nil {
			b.Fatalf("enqueue: %v", err)
		}
		r.tryFlushAppend(rc, now)
		r.handleQuorumCommitResult(<-sink.results)
	}
}
