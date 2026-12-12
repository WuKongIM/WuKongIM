package worker

import (
	"context"
	"errors"
	"sync"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/replication"
	"github.com/stretchr/testify/require"
)

type asyncResolvePendingQuorumLog struct {
	captureDurableQuorumLog
	mu        sync.Mutex
	started   chan ch.ChannelKey
	receivers []replication.CommitReceiver
	noop      bool
	panicNext bool
	syncResp  struct {
		receipt  replication.Receipt
		resolved bool
		err      error
	}
}

func (l *asyncResolvePendingQuorumLog) ResolvePending(_ context.Context, _ ch.ChannelKey, _ replication.AuthorityID) (replication.Receipt, bool, error) {
	return l.syncResp.receipt, l.syncResp.resolved, l.syncResp.err
}

func (l *asyncResolvePendingQuorumLog) SubmitResolvePendingReceiver(_ context.Context, key ch.ChannelKey, _ replication.AuthorityID, receiver replication.CommitReceiver) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.panicNext {
		panic("resolve submit panic")
	}
	if l.noop {
		return false, nil
	}
	l.receivers = append(l.receivers, receiver)
	l.started <- key
	return true, nil
}

func TestTaskQuorumResolvePendingSyncAndFallbackNoop(t *testing.T) {
	fence := ch.Fence{ChannelKey: "1:resolve", Generation: 1, Epoch: 1, LeaderEpoch: 1, OpID: 7}
	auth := replication.AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1}

	invalid := Task{Kind: TaskQuorumResolvePending, Fence: fence}.Run(context.Background(), Deps{QuorumLog: &captureDurableQuorumLog{}})
	require.ErrorIs(t, invalid.Err, ch.ErrInvalidConfig)

	// Log without PendingProposalResolver falls back cleanly to a no-op.
	noop := Task{
		Kind:                 TaskQuorumResolvePending,
		Fence:                fence,
		QuorumResolvePending: &QuorumResolvePendingTask{Authority: auth},
	}.Run(context.Background(), Deps{QuorumLog: &captureDurableQuorumLog{}})
	require.NoError(t, noop.Err)
	require.NotNil(t, noop.QuorumResolvePending)
	require.False(t, noop.QuorumResolvePending.Resolved)

	// Log implementing PendingProposalResolver propagates resolved receipt.
	log := &asyncResolvePendingQuorumLog{}
	log.syncResp.receipt = replication.Receipt{Authority: auth, First: 4, Last: 4, HW: 4}
	log.syncResp.resolved = true
	res := Task{
		Kind:                 TaskQuorumResolvePending,
		Fence:                fence,
		QuorumResolvePending: &QuorumResolvePendingTask{Authority: auth},
	}.Run(context.Background(), Deps{QuorumLog: log})
	require.NoError(t, res.Err)
	require.NotNil(t, res.QuorumResolvePending)
	require.True(t, res.QuorumResolvePending.Resolved)
	require.Equal(t, uint64(4), res.QuorumResolvePending.Receipt.HW)
}

func TestPoolQuorumResolvePendingAsyncReleasesWorkerNoopAndPanic(t *testing.T) {
	log := &asyncResolvePendingQuorumLog{started: make(chan ch.ChannelKey, 4)}
	sink := &captureSink{ch: make(chan Result, 4)}
	pools, err := NewPools(PoolsConfig{
		StoreAppend: PoolConfig{Name: "append", Workers: 1, QueueSize: 1},
		StoreRead:   PoolConfig{Name: "read", Workers: 1, QueueSize: 1},
		StoreApply:  PoolConfig{Name: "apply", Workers: 1, QueueSize: 1},
		RPC:         PoolConfig{Name: "rpc", Workers: 1, QueueSize: 1},
	}, Deps{LocalNode: 1, QuorumLog: log}, sink)
	require.NoError(t, err)
	defer pools.Close()

	auth := replication.AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1}
	mkTask := func(op ch.OpID, key ch.ChannelKey) Task {
		return Task{
			Kind:                 TaskQuorumResolvePending,
			Fence:                ch.Fence{ChannelKey: key, Generation: 1, Epoch: 1, LeaderEpoch: 1, OpID: op},
			QuorumResolvePending: &QuorumResolvePendingTask{Authority: auth},
		}
	}

	require.NoError(t, pools.Submit(context.Background(), mkTask(1, "1:ch-a")))
	require.Equal(t, ch.ChannelKey("1:ch-a"), <-log.started)
	// Single worker is released while resolve #1 is inflight.
	require.NoError(t, pools.Submit(context.Background(), mkTask(2, "1:ch-b")))
	require.Equal(t, ch.ChannelKey("1:ch-b"), <-log.started)
	// Outstanding budget (workers+queue = 2) is enforced.
	require.ErrorIs(t, pools.Submit(context.Background(), mkTask(3, "1:ch-c")), ch.ErrBackpressured)

	log.mu.Lock()
	r0, r1 := log.receivers[0], log.receivers[1]
	log.mu.Unlock()
	r0.CompleteCommit(replication.Receipt{Authority: auth, First: 1, Last: 1, HW: 1}, nil)
	res0 := <-sink.ch
	require.NoError(t, res0.Err)
	require.Equal(t, TaskQuorumResolvePending, res0.Kind)
	require.NotNil(t, res0.QuorumResolvePending)
	require.True(t, res0.QuorumResolvePending.Resolved)
	require.Equal(t, uint64(1), res0.QuorumResolvePending.Receipt.HW)

	r1.CompleteCommit(replication.Receipt{}, errors.New("still stalled"))
	res1 := <-sink.ch
	require.Error(t, res1.Err)
	require.NotNil(t, res1.QuorumResolvePending)
	require.False(t, res1.QuorumResolvePending.Resolved)

	// Noop resolve (nothing pending) completes immediately and releases budget.
	log.mu.Lock()
	log.noop = true
	log.mu.Unlock()
	require.NoError(t, pools.Submit(context.Background(), mkTask(3, "1:ch-c")))
	res2 := <-sink.ch
	require.NoError(t, res2.Err)
	require.NotNil(t, res2.QuorumResolvePending)
	require.False(t, res2.QuorumResolvePending.Resolved)

	// Panic during submit finishes once with error and releases budget cleanly.
	log.mu.Lock()
	log.noop = false
	log.panicNext = true
	log.mu.Unlock()
	require.NoError(t, pools.Submit(context.Background(), mkTask(4, "1:ch-d")))
	res3 := <-sink.ch
	require.Error(t, res3.Err)
}
