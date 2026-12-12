package reactor

import (
	"context"
	"sync"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/replication"
	"github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/WuKongIM/WuKongIM/pkg/channel/worker"
	"github.com/stretchr/testify/require"
)

type blockingQuorumLog struct {
	mu      sync.Mutex
	entered chan struct{}
	release chan struct{}
	seenIDs []uint64
	leo     uint64
}

func (l *blockingQuorumLog) Install(_ context.Context, authority replication.Authority) (replication.Installed, error) {
	return replication.Installed{Authority: authority.ID, LEO: 0, HW: 0}, nil
}

func (l *blockingQuorumLog) Commit(_ context.Context, proposal replication.Proposal) (replication.Receipt, error) {
	select {
	case l.entered <- struct{}{}:
	default:
	}
	<-l.release
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(proposal.Records) > 0 {
		l.seenIDs = append(l.seenIDs, proposal.Records[0].ID)
	}
	first := l.leo + 1
	l.leo += uint64(len(proposal.Records))
	return replication.Receipt{
		Authority: proposal.Expected,
		CommandID: proposal.CommandID,
		First:     first,
		Last:      l.leo,
		HW:        l.leo,
	}, nil
}

func (l *blockingQuorumLog) Release(_ ch.ChannelKey, _ replication.AuthorityID) bool {
	return true
}

func TestReactorProposalScratchDetachedFromInflightQuorumWorker(t *testing.T) {
	factory := store.NewMemoryFactory()
	log := &blockingQuorumLog{
		entered: make(chan struct{}, 2),
		release: make(chan struct{}),
	}
	sink := captureCompletionSink{results: make(chan worker.Result, 8)}
	pools, err := worker.NewPools(worker.PoolsConfig{
		StoreAppend: worker.PoolConfig{Name: "append", Workers: 2, QueueSize: 8},
		StoreRead:   worker.PoolConfig{Name: "read", Workers: 1, QueueSize: 4},
		StoreApply:  worker.PoolConfig{Name: "apply", Workers: 1, QueueSize: 4},
		RPC:         worker.PoolConfig{Name: "rpc", Workers: 1, QueueSize: 4},
	}, worker.Deps{LocalNode: 1, Stores: factory, QuorumLog: log}, sink)
	require.NoError(t, err)
	defer pools.Close()

	r := NewReactor(ReactorConfig{
		LocalNode: 1, Store: factory, Pools: pools, QuorumLog: log,
		MailboxSize: 32, AppendBatchMaxRecords: 4, AppendBatchMaxWait: time.Hour,
	})
	meta := testMeta("ch-detach", 1, 1)
	meta.RouteGeneration = 7
	meta.Replicas, meta.ISR, meta.MinISR = []ch.NodeID{1, 2, 3}, []ch.NodeID{1, 2, 3}, 2
	installed := NewFuture()
	r.handleApplyMeta(Event{Kind: EventApplyMeta, Key: meta.Key, Meta: meta, Future: installed})
	r.handleQuorumInstallResult(sink.awaitResultKind(t, worker.TaskQuorumInstall))
	require.NoError(t, awaitFutureResult(t, installed).Err)

	rc := r.channels[meta.Key]
	require.NotNil(t, rc)

	f1 := NewFuture()
	ev1 := appendEventWithFuture(meta, 42, "detached-payload", f1)
	ev1.Append.CommitMode = ch.CommitModeQuorum
	r.handleAppend(ev1)

	// Wait until worker 1 is actively inside Commit holding proposal.Records.
	select {
	case <-log.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for quorum worker to start commit")
	}

	// While worker 1 is still running, fail pending waiters on the reactor goroutine
	// (which aborts and resets rc.appendProposalScratch) and immediately submit a
	// second proposal that reuses rc.appendProposalScratch. Any aliasing triggers -race.
	r.failPendingAppendWaiters(rc, ch.ErrNotLeader)

	f2 := NewFuture()
	ev2 := appendEventWithFuture(meta, 99, "second-payload", f2)
	ev2.Append.CommitMode = ch.CommitModeQuorum
	r.handleAppend(ev2)

	close(log.release)
	r.handleQuorumCommitResult(sink.awaitResultKind(t, worker.TaskQuorumCommit))
	r.handleQuorumCommitResult(sink.awaitResultKind(t, worker.TaskQuorumCommit))

	res2 := awaitFutureResult(t, f2)
	require.NoError(t, res2.Err)
	require.Equal(t, uint64(99), res2.AppendBatch.Items[0].MessageID)

	log.mu.Lock()
	defer log.mu.Unlock()
	require.ElementsMatch(t, []uint64{42, 99}, log.seenIDs)
}
