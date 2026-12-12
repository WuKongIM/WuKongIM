package reactor

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/replication"
	"github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/WuKongIM/WuKongIM/pkg/channel/worker"
	"github.com/stretchr/testify/require"
)

// pendingRecoveryQuorumLog models real quorumLog pending-proposal semantics:
// once a commit ends with an ambiguous error, any Commit with a different
// CommandID is rejected with ch.ErrBackpressured until ResolvePending succeeds.
type pendingRecoveryQuorumLog struct {
	mu              sync.Mutex
	installed       map[ch.ChannelKey]replication.AuthorityID
	leo             map[ch.ChannelKey]uint64
	pending         map[ch.ChannelKey]*replication.Proposal
	commitCalls     int
	resolveCalls    int
	failCommitHook  func(call int, p replication.Proposal) (leavePending bool, err error)
	failResolveHook func(call int, key ch.ChannelKey) error
}

func newPendingRecoveryQuorumLog() *pendingRecoveryQuorumLog {
	return &pendingRecoveryQuorumLog{
		installed: make(map[ch.ChannelKey]replication.AuthorityID),
		leo:       make(map[ch.ChannelKey]uint64),
		pending:   make(map[ch.ChannelKey]*replication.Proposal),
	}
}

func (l *pendingRecoveryQuorumLog) Install(_ context.Context, authority replication.Authority) (replication.Installed, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.installed[authority.Key] = authority.ID
	delete(l.pending, authority.Key)
	leo := l.leo[authority.Key]
	return replication.Installed{Authority: authority.ID, LEO: leo, HW: leo}, nil
}

func (l *pendingRecoveryQuorumLog) Release(key ch.ChannelKey, expected replication.AuthorityID) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.installed[key] != expected {
		return false
	}
	delete(l.installed, key)
	delete(l.pending, key)
	return true
}

func (l *pendingRecoveryQuorumLog) Commit(_ context.Context, proposal replication.Proposal) (replication.Receipt, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.installed[proposal.Key] != proposal.Expected {
		return replication.Receipt{}, ch.ErrStaleMeta
	}
	if p := l.pending[proposal.Key]; p != nil && p.CommandID != proposal.CommandID {
		return replication.Receipt{}, ch.ErrBackpressured
	}
	l.commitCalls++
	if l.failCommitHook != nil {
		if leavePending, err := l.failCommitHook(l.commitCalls, proposal); err != nil {
			if leavePending {
				copyProp := proposal
				l.pending[proposal.Key] = &copyProp
			}
			return replication.Receipt{}, err
		}
	}
	first := l.leo[proposal.Key] + 1
	last := l.leo[proposal.Key] + uint64(len(proposal.Records))
	l.leo[proposal.Key] = last
	delete(l.pending, proposal.Key)
	return replication.Receipt{Authority: proposal.Expected, CommandID: proposal.CommandID, First: first, Last: last, HW: last}, nil
}

func (l *pendingRecoveryQuorumLog) ResolvePending(_ context.Context, key ch.ChannelKey, expected replication.AuthorityID) (replication.Receipt, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.installed[key] != expected {
		return replication.Receipt{}, false, ch.ErrStaleMeta
	}
	l.resolveCalls++
	p := l.pending[key]
	if p == nil {
		return replication.Receipt{}, false, nil
	}
	if l.failResolveHook != nil {
		if err := l.failResolveHook(l.resolveCalls, key); err != nil {
			if errors.Is(err, ch.ErrStaleMeta) {
				delete(l.installed, key)
			}
			return replication.Receipt{}, false, err
		}
	}
	first := l.leo[key] + 1
	last := l.leo[key] + uint64(len(p.Records))
	l.leo[key] = last
	delete(l.pending, key)
	return replication.Receipt{Authority: expected, CommandID: p.CommandID, First: first, Last: last, HW: last}, true, nil
}

func awaitFutureErr(t *testing.T, future *Future) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := future.Await(ctx)
	return err
}

func TestQuorumReactorResolvesPendingProposalAfterAmbiguousCommitAndUnblocksSubsequentSend(t *testing.T) {
	log := newPendingRecoveryQuorumLog()
	log.failCommitHook = func(call int, _ replication.Proposal) (bool, error) {
		if call == 1 {
			return true, errors.New("channel replication: durable quorum unavailable")
		}
		return false, nil
	}
	g, err := NewGroup(Config{
		LocalNode: 1, ReactorCount: 1, MailboxSize: 32, Store: store.NewMemoryFactory(),
		QuorumLog: log, AppendBatchMaxRecords: 1, AppendStoreRetryBackoff: time.Millisecond,
	})
	require.NoError(t, err)
	defer g.Close()

	meta := testMeta("quorum-recover-pending", 1, 1)
	meta.RouteGeneration = 7
	meta.Replicas, meta.ISR, meta.MinISR = []ch.NodeID{1, 2, 3}, []ch.NodeID{1, 2, 3}, 2
	require.NoError(t, awaitSubmit(g, meta.Key, Event{Kind: EventApplyMeta, Key: meta.Key, Meta: meta}))

	ev1 := appendEvent(meta, 101, "first-ambiguous")
	ev1.Append.CommitMode = ch.CommitModeQuorum
	f1, err := g.Submit(context.Background(), meta.Key, ev1)
	require.NoError(t, err)
	require.Error(t, awaitFutureErr(t, f1))

	// Subsequent message with a different MessageID/CommandID must NOT wedge on ErrBackpressured.
	ev2 := appendEvent(meta, 102, "second-after-stall")
	ev2.Append.CommitMode = ch.CommitModeQuorum
	f2, err := g.Submit(context.Background(), meta.Key, ev2)
	require.NoError(t, err)
	r2 := awaitFutureResult(t, f2)
	require.NoError(t, r2.Err)
	require.Equal(t, uint64(2), r2.AppendBatch.Items[0].MessageSeq)

	ev3 := appendEvent(meta, 103, "third-normal")
	ev3.Append.CommitMode = ch.CommitModeQuorum
	f3, err := g.Submit(context.Background(), meta.Key, ev3)
	require.NoError(t, err)
	r3 := awaitFutureResult(t, f3)
	require.NoError(t, r3.Err)
	require.Equal(t, uint64(3), r3.AppendBatch.Items[0].MessageSeq)

	log.mu.Lock()
	require.Equal(t, 1, log.resolveCalls)
	log.mu.Unlock()
}

func TestQuorumReactorResolvePendingBacksOffOnTransientFailureAndRecovers(t *testing.T) {
	log := newPendingRecoveryQuorumLog()
	log.failCommitHook = func(call int, _ replication.Proposal) (bool, error) {
		if call == 1 {
			return true, errors.New("channel replication: durable quorum unavailable")
		}
		return false, nil
	}
	log.failResolveHook = func(call int, _ ch.ChannelKey) error {
		if call == 1 {
			return errors.New("channel replication: durable quorum unavailable")
		}
		return nil
	}
	g, err := NewGroup(Config{
		LocalNode: 1, ReactorCount: 1, MailboxSize: 32, Store: store.NewMemoryFactory(),
		QuorumLog: log, AppendBatchMaxRecords: 1, AppendStoreRetryBackoff: 5 * time.Millisecond,
	})
	require.NoError(t, err)
	defer g.Close()

	meta := testMeta("quorum-recover-retry", 1, 1)
	meta.RouteGeneration = 7
	meta.Replicas, meta.ISR, meta.MinISR = []ch.NodeID{1, 2, 3}, []ch.NodeID{1, 2, 3}, 2
	require.NoError(t, awaitSubmit(g, meta.Key, Event{Kind: EventApplyMeta, Key: meta.Key, Meta: meta}))

	ev1 := appendEvent(meta, 201, "first-stalled")
	ev1.Append.CommitMode = ch.CommitModeQuorum
	f1, err := g.Submit(context.Background(), meta.Key, ev1)
	require.NoError(t, err)
	require.Error(t, awaitFutureErr(t, f1))

	ev2 := appendEvent(meta, 202, "second-waits-for-resolve-retry")
	ev2.Append.CommitMode = ch.CommitModeQuorum
	f2, err := g.Submit(context.Background(), meta.Key, ev2)
	require.NoError(t, err)
	r2 := awaitFutureResult(t, f2)
	require.NoError(t, r2.Err)
	require.Equal(t, uint64(2), r2.AppendBatch.Items[0].MessageSeq)

	log.mu.Lock()
	require.Equal(t, 2, log.resolveCalls)
	log.mu.Unlock()
}

func TestQuorumReactorResolvePendingNoopWhenDefinitelyNotWrittenPreservesOffset(t *testing.T) {
	log := newPendingRecoveryQuorumLog()
	log.failCommitHook = func(call int, _ replication.Proposal) (bool, error) {
		if call == 1 {
			// Definitely not written: quorumLog cleared pending before returning error.
			return false, errors.New("channel replication: durable quorum unavailable")
		}
		return false, nil
	}
	g, err := NewGroup(Config{
		LocalNode: 1, ReactorCount: 1, MailboxSize: 32, Store: store.NewMemoryFactory(),
		QuorumLog: log, AppendBatchMaxRecords: 1, AppendStoreRetryBackoff: time.Millisecond,
	})
	require.NoError(t, err)
	defer g.Close()

	meta := testMeta("quorum-unwritten-noop", 1, 1)
	meta.RouteGeneration = 7
	meta.Replicas, meta.ISR, meta.MinISR = []ch.NodeID{1, 2, 3}, []ch.NodeID{1, 2, 3}, 2
	require.NoError(t, awaitSubmit(g, meta.Key, Event{Kind: EventApplyMeta, Key: meta.Key, Meta: meta}))

	ev1 := appendEvent(meta, 301, "first-unwritten")
	ev1.Append.CommitMode = ch.CommitModeQuorum
	f1, err := g.Submit(context.Background(), meta.Key, ev1)
	require.NoError(t, err)
	require.Error(t, awaitFutureErr(t, f1))

	// Because P1 was definitely unwritten, ResolvePending is a no-op and P2 gets offset 1.
	ev2 := appendEvent(meta, 302, "second-gets-offset-1")
	ev2.Append.CommitMode = ch.CommitModeQuorum
	f2, err := g.Submit(context.Background(), meta.Key, ev2)
	require.NoError(t, err)
	r2 := awaitFutureResult(t, f2)
	require.NoError(t, r2.Err)
	require.Equal(t, uint64(1), r2.AppendBatch.Items[0].MessageSeq)
}

func TestQuorumReactorResolvePendingStaleMetaFencesChannelAndFailsQueuedAppends(t *testing.T) {
	log := newPendingRecoveryQuorumLog()
	log.failCommitHook = func(call int, _ replication.Proposal) (bool, error) {
		if call == 1 {
			return true, errors.New("channel replication: durable quorum unavailable")
		}
		return false, nil
	}
	log.failResolveHook = func(_ int, _ ch.ChannelKey) error {
		return ch.ErrStaleMeta
	}
	g, err := NewGroup(Config{
		LocalNode: 1, ReactorCount: 1, MailboxSize: 32, Store: store.NewMemoryFactory(),
		QuorumLog: log, AppendBatchMaxRecords: 1, AppendStoreRetryBackoff: time.Millisecond,
	})
	require.NoError(t, err)
	defer g.Close()

	meta := testMeta("quorum-resolve-stale", 1, 1)
	meta.RouteGeneration = 7
	meta.Replicas, meta.ISR, meta.MinISR = []ch.NodeID{1, 2, 3}, []ch.NodeID{1, 2, 3}, 2
	require.NoError(t, awaitSubmit(g, meta.Key, Event{Kind: EventApplyMeta, Key: meta.Key, Meta: meta}))

	ev1 := appendEvent(meta, 401, "first-ambiguous")
	ev1.Append.CommitMode = ch.CommitModeQuorum
	f1, err := g.Submit(context.Background(), meta.Key, ev1)
	require.NoError(t, err)
	require.Error(t, awaitFutureErr(t, f1))

	ev2 := appendEvent(meta, 402, "second-sees-stale-meta")
	ev2.Append.CommitMode = ch.CommitModeQuorum
	f2, err := g.Submit(context.Background(), meta.Key, ev2)
	require.NoError(t, err)
	require.ErrorIs(t, awaitFutureErr(t, f2), ch.ErrStaleMeta)
}

func TestQuorumReactorPendingWorkViewBlocksEvictionWhileResolveInflight(t *testing.T) {
	factory := store.NewMemoryFactory()
	log := newPendingRecoveryQuorumLog()
	log.failCommitHook = func(call int, _ replication.Proposal) (bool, error) {
		if call == 1 {
			return true, errors.New("channel replication: durable quorum unavailable")
		}
		return false, nil
	}
	sink := captureCompletionSink{results: make(chan worker.Result, 8)}
	pools, err := worker.NewPools(worker.PoolsConfig{
		StoreAppend: worker.PoolConfig{Name: "append", Workers: 1, QueueSize: 8},
		StoreRead:   worker.PoolConfig{Name: "read", Workers: 1, QueueSize: 8},
		StoreApply:  worker.PoolConfig{Name: "apply", Workers: 1, QueueSize: 8},
		RPC:         worker.PoolConfig{Name: "rpc", Workers: 1, QueueSize: 8},
	}, worker.Deps{LocalNode: 1, Stores: factory, QuorumLog: log}, sink)
	require.NoError(t, err)
	defer pools.Close()

	r := NewReactor(ReactorConfig{
		LocalNode: 1, Store: factory, Pools: pools, QuorumLog: log,
		MailboxSize: 16, AppendBatchMaxRecords: 1, AppendStoreRetryBackoff: time.Millisecond,
	})
	meta := testMeta("quorum-evict-guard", 1, 1)
	meta.RouteGeneration = 7
	meta.Replicas, meta.ISR, meta.MinISR = []ch.NodeID{1, 2, 3}, []ch.NodeID{1, 2, 3}, 2
	installed := NewFuture()
	r.handleApplyMeta(Event{Kind: EventApplyMeta, Key: meta.Key, Meta: meta, Future: installed})
	r.handleQuorumInstallResult(sink.awaitResultKind(t, worker.TaskQuorumInstall))
	require.NoError(t, awaitFutureResult(t, installed).Err)

	f1 := NewFuture()
	ev1 := appendEventWithFuture(meta, 501, "first", f1)
	ev1.Append.CommitMode = ch.CommitModeQuorum
	r.handleAppend(ev1)
	r.handleQuorumCommitResult(sink.awaitResultKind(t, worker.TaskQuorumCommit))
	require.Error(t, awaitFutureErr(t, f1))

	f2 := NewFuture()
	ev2 := appendEventWithFuture(meta, 502, "second", f2)
	ev2.Append.CommitMode = ch.CommitModeQuorum
	r.handleAppend(ev2)

	rc := r.channels[meta.Key]
	require.NotZero(t, rc.quorumPendingResolving)
	require.True(t, pendingWorkViewFromChannel(rc).hasPendingWork())

	r.handleQuorumResolvePendingResult(sink.awaitResultKind(t, worker.TaskQuorumResolvePending))
	require.Zero(t, rc.quorumPendingResolving)
	require.Equal(t, uint64(1), rc.state.HW)

	r.handleQuorumCommitResult(sink.awaitResultKind(t, worker.TaskQuorumCommit))
	r2 := awaitFutureResult(t, f2)
	require.NoError(t, r2.Err)
	require.Equal(t, uint64(2), r2.AppendBatch.Items[0].MessageSeq)
	require.False(t, pendingWorkViewFromChannel(rc).hasPendingWork())
}
