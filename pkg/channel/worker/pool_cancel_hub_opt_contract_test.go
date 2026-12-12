package worker

import (
	"context"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/channel/replication"
	"github.com/stretchr/testify/require"
)

type captureCtxQuorumSubmitter struct {
	captureDurableQuorumLog
	seenCtx chan context.Context
}

func (s *captureCtxQuorumSubmitter) Commit(context.Context, replication.Proposal) (replication.Receipt, error) {
	return replication.Receipt{}, nil
}

func (s *captureCtxQuorumSubmitter) SubmitCommit(ctx context.Context, _ replication.Proposal, done func(replication.Receipt, error)) error {
	s.seenCtx <- ctx
	go func() {
		<-ctx.Done()
		done(replication.Receipt{}, ctx.Err())
	}()
	return nil
}

func (s *captureCtxQuorumSubmitter) SubmitCommitReceiver(ctx context.Context, _ replication.Proposal, receiver replication.CommitReceiver) error {
	s.seenCtx <- ctx
	go func() {
		<-ctx.Done()
		receiver.CompleteCommit(replication.Receipt{}, ctx.Err())
	}()
	return nil
}

// TestPoolCancelHubDeferredQuorumCommitOptContract verifies that Pool's
// shared CancelHubContext propagates Pool.Close() cancellation to deferred
// quorum commits and stops cleanly without leaks.
func TestPoolCancelHubDeferredQuorumCommitOptContract(t *testing.T) {
	submitter := &captureCtxQuorumSubmitter{seenCtx: make(chan context.Context, 4)}
	sink := &captureSink{ch: make(chan Result, 4)}
	pool, err := NewPool(PoolConfig{
		Name:      "cancel-hub-test",
		Workers:   2,
		QueueSize: 8,
	}, Deps{QuorumLog: submitter}, sink)
	require.NoError(t, err)

	require.NoError(t, pool.Submit(context.Background(), quorumCommitTask(1)))

	var gotCtx context.Context
	select {
	case gotCtx = <-submitter.seenCtx:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for deferred quorum submit")
	}
	require.NoError(t, gotCtx.Err())

	// Pool.Close must cancel the hub context and deliver canceled result.
	require.NoError(t, pool.Close())
	require.ErrorIs(t, gotCtx.Err(), context.Canceled)

	select {
	case res := <-sink.ch:
		require.ErrorIs(t, res.Err, context.Canceled)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for canceled quorum commit result")
	}
}
