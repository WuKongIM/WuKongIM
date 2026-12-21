package replication

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/stretchr/testify/require"
)

type trackingQuorumPayloadLease struct {
	refs     atomic.Int32
	retains  atomic.Int32
	releases atomic.Int32
	freed    chan struct{}
}

func newTrackingQuorumPayloadLease() *trackingQuorumPayloadLease {
	l := &trackingQuorumPayloadLease{freed: make(chan struct{})}
	l.refs.Store(1) // initial caller ref
	return l
}

func (l *trackingQuorumPayloadLease) RetainPayload() bool {
	for {
		cur := l.refs.Load()
		if cur <= 0 {
			return false
		}
		if l.refs.CompareAndSwap(cur, cur+1) {
			l.retains.Add(1)
			return true
		}
	}
}

func (l *trackingQuorumPayloadLease) ReleasePayload() {
	l.releases.Add(1)
	if l.refs.Add(-1) == 0 {
		close(l.freed)
	}
}

// TestQuorumRoundPayloadLeaseOptContract defines all failure modes for
// durableRound PayloadLease retention/release and peerBatcher callbackReady
// capacity retention before implementation:
//  1. On a 3-voter cluster (quorum 2), durableRound retains PayloadLease in
//     startDurableRoundInternal, keeps it pinned after 2/3 quorum returns while
//     the 3rd trailing deferred follower is still running, and releases it ONLY
//     once the trailing follower completes and outcome == AppendOutcomeDurable.
//  2. On non-durable failure (quorum unavailable / conflict / cancel),
//     durableRound drops the lease WITHOUT calling ReleasePayload() (fail-safe).
//  3. peerBatcher.callbackReady retains capacity up to 1024 entries across waves
//     so 256-callback steady waves do not trigger slice reallocations in readyCallbackLocked.
func TestQuorumRoundPayloadLeaseOptContract(t *testing.T) {
	t.Run("trailing_follower_pins_lease_until_deferred_complete", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		id := ch.ChannelID{ID: "lease-trailing-ch", Type: 2}
		key := ch.ChannelKeyForID(id)
		trailingFollower := ch.NodeID(3)
		if preferredFollowerIndex(key, 2) == 1 {
			trailingFollower = 2
		}

		releaseDeferred := make(chan struct{})
		var releaseOnce sync.Once
		unblockDeferred := func() { releaseOnce.Do(func() { close(releaseDeferred) }) }
		deferredEntered := make(chan struct{}, 1)
		link := &contractReplicaPeerLink{
			handler: func(target ch.NodeID, _ ExchangeItem) (ReplicateResult, error) {
				if target == trailingFollower {
					select {
					case deferredEntered <- struct{}{}:
					default:
					}
					<-releaseDeferred
				}
				return ReplicateResult{Status: ReplicateDurable}, nil
			},
		}
		pb, err := newPeerBatcher(peerBatcherConfig{
			Link:                 link,
			Executor:             asyncContractPeerExecutor{},
			OwnerContext:         ctx,
			ExchangeTimeout:      2 * time.Second,
			MaxTargetFlight:      4,
			MaxBatchItems:        16,
			MaxBatchBytes:        1 << 20,
			MaxQueuedItems:       64,
			MaxQueuedBytes:       4 << 20,
			MaxTargetQueuedItems: 48,
			MaxTargetQueuedBytes: 3 << 20,
		})
		require.NoError(t, err)
		defer stopPeerBatcher(pb)
		defer unblockDeferred()

		disp := &batchingDurabilityDispatcher{
			ownerContext: ctx,
			local:        contractLocalSubmitter{res: durabilityCompletion{outcome: ch.AppendOutcomeDurable}},
			peers:        pb,
			repairs:      &recordingRepairSink{},
			hedgeDelay:   50 * time.Millisecond,
		}
		defer disp.closeHedgeTimers()

		lease := newTrackingQuorumPayloadLease()
		payload := []byte("durable-payload-bytes")
		rec := ch.Record{
			ID: 1, Index: 1, Epoch: 1, FromUID: "u1", ClientMsgNo: "cmn-1",
			ServerTimestampMS: 1700000000001, Payload: payload, SizeBytes: len(payload),
			PayloadLease: lease,
		}
		manifest, tail, ok := ch.SealProposalManifestTail(ch.ProposalManifest{
			Version: ch.ProposalVersionForRecords([]ch.Record{rec}), ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1,
			CommandID: ch.CommandID{1, 2}, BaseOffset: 0, LastOffset: 1,
		}, []ch.Record{rec})
		require.True(t, ok)

		prop := durableProposal{
			first: 1, last: 1, channelKey: key, channelID: id, leader: 1,
			manifest: manifest, tailIdentity: tail, records: []ch.Record{rec},
			payloadsImmutable: true,
		}
		done := make(chan error, 1)
		err = startDurableRoundInternal(nil, ctx, 1, []ch.NodeID{1, 2, 3}, 2, prop, disp, nil, nil, AuthorityID{1, 1, 1}, func(res durableRoundResult, rerr error) {
			if rerr != nil {
				done <- rerr
				return
			}
			if res.outcome != ch.AppendOutcomeDurable {
				done <- errors.New("append failed")
				return
			}
			done <- nil
		}, nil, nil, false, nil, nil)
		require.NoError(t, err)
		require.NoError(t, <-done)

		// Quorum committed; release caller's initial ref.
		require.Equal(t, int32(1), lease.retains.Load(), "durableRound must retain PayloadLease")
		lease.ReleasePayload()

		// Flush deferred trailing follower write so it enters the RPC handler.
		_ = pb.flushDeferred()

		// Wait until trailing follower is blocked inside RPC handler.
		select {
		case <-deferredEntered:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for trailing follower 3")
		}
		// Lease MUST remain pinned while trailing follower 3 is in flight!
		require.Equal(t, int32(1), lease.refs.Load(), "lease must stay pinned while trailing follower runs")
		select {
		case <-lease.freed:
			t.Fatal("lease freed prematurely before trailing follower finished")
		default:
		}

		// Unblock trailing follower -> durableRound finishes all refs and releases lease.
		unblockDeferred()
		select {
		case <-lease.freed:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for durableRound to release PayloadLease after trailing follower")
		}
		require.Equal(t, int32(0), lease.refs.Load())
	})

	t.Run("non_durable_failure_never_releases_lease", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		link := &contractReplicaPeerLink{
			handler: func(_ ch.NodeID, _ ExchangeItem) (ReplicateResult, error) {
				return ReplicateResult{}, errors.New("append failed")
			},
		}
		pb, err := newPeerBatcher(peerBatcherConfig{
			Link:                 link,
			Executor:             asyncContractPeerExecutor{},
			OwnerContext:         ctx,
			ExchangeTimeout:      time.Second,
			MaxTargetFlight:      4,
			MaxBatchItems:        16,
			MaxBatchBytes:        1 << 20,
			MaxQueuedItems:       64,
			MaxQueuedBytes:       4 << 20,
			MaxTargetQueuedItems: 48,
			MaxTargetQueuedBytes: 3 << 20,
		})
		require.NoError(t, err)
		defer stopPeerBatcher(pb)

		disp := &batchingDurabilityDispatcher{
			ownerContext: ctx,
			local:        contractLocalSubmitter{res: durabilityCompletion{outcome: ch.AppendOutcomeUnknown, err: errors.New("append failed")}},
			peers:        pb,
			repairs:      &recordingRepairSink{},
			hedgeDelay:   5 * time.Millisecond,
		}
		defer disp.closeHedgeTimers()

		lease := newTrackingQuorumPayloadLease()
		id := ch.ChannelID{ID: "lease-fail-ch", Type: 2}
		key := ch.ChannelKeyForID(id)
		payload := []byte("failed-payload")
		rec := ch.Record{
			ID: 2, Index: 1, Epoch: 1, FromUID: "u1", ClientMsgNo: "cmn-fail",
			ServerTimestampMS: 1700000000002, Payload: payload, SizeBytes: len(payload),
			PayloadLease: lease,
		}
		manifest, tail, ok := ch.SealProposalManifestTail(ch.ProposalManifest{
			Version: ch.ProposalVersionForRecords([]ch.Record{rec}), ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1,
			CommandID: ch.CommandID{2, 3}, BaseOffset: 0, LastOffset: 1,
		}, []ch.Record{rec})
		require.True(t, ok)

		prop := durableProposal{
			first: 1, last: 1, channelKey: key, channelID: id, leader: 1,
			manifest: manifest, tailIdentity: tail, records: []ch.Record{rec},
			payloadsImmutable: true,
		}
		done := make(chan error, 1)
		err = startDurableRoundInternal(nil, ctx, 1, []ch.NodeID{1, 2, 3}, 2, prop, disp, nil, nil, AuthorityID{1, 1, 1}, func(_ durableRoundResult, rerr error) {
			done <- rerr
		}, nil, nil, false, nil, nil)
		require.NoError(t, err)
		require.Error(t, <-done)
		time.Sleep(20 * time.Millisecond)
		// durableRound retained 1 ref and MUST NOT call ReleasePayload on non-durable failure.
		require.Equal(t, int32(1), lease.retains.Load())
		require.Equal(t, int32(0), lease.releases.Load(), "non-durable round must not release lease")
	})

	t.Run("peer_batcher_callback_ready_retains_cap_up_to_1024", func(t *testing.T) {
		b := &peerBatcher{}
		queues := make([]peerCallbackQueue, 256)
		keys := make([]peerCallbackKey, 256)
		for i := range queues {
			queues[i].push(&peerCallbackEnvelope{})
			keys[i] = peerCallbackKey{node: 2, channel: ch.ChannelKey("ch")}
		}
		// Prime once so callbackReady grows to >= 256.
		for i := range queues {
			b.readyCallbackLocked(keys[i], &queues[i])
		}
		for i := range queues {
			queues[i].ready = false
			b.popReadyCallbackLocked()
		}
		require.GreaterOrEqual(t, cap(b.callbackReady), 256, "callbackReady backing must be retained up to 1024")
		allocs := testing.AllocsPerRun(20, func() {
			for i := range queues {
				b.readyCallbackLocked(keys[i], &queues[i])
			}
			for i := range queues {
				queues[i].ready = false
				b.popReadyCallbackLocked()
			}
		})
		require.Zero(t, allocs, "steady 256-callback wave must allocate 0")
	})
}
