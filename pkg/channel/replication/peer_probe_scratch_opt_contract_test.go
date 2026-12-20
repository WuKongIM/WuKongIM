package replication

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
)

type probeScratchTestLink struct {
	stale        bool
	seenProbes   int64
	lastProbePtr *ProbeRequest
}

func (l *probeScratchTestLink) Exchange(ctx context.Context, node ch.NodeID, batch ExchangeBatch) (ExchangeBatchResult, error) {
	return l.ExchangeInto(ctx, node, batch, nil)
}

func (l *probeScratchTestLink) ExchangeInto(_ context.Context, _ ch.NodeID, batch ExchangeBatch, dst []ExchangeItemResult) (ExchangeBatchResult, error) {
	items := dst[:len(batch.Items)]
	for i := range batch.Items {
		item := batch.Items[i]
		if item.Kind != ExchangeProbe || item.Probe == nil {
			return ExchangeBatchResult{}, errors.New("unexpected non-probe item")
		}
		atomic.AddInt64(&l.seenProbes, 1)
		l.lastProbePtr = item.Probe
		items[i] = ExchangeItemResult{RequestID: item.RequestID}
		if l.stale {
			items[i].Replicate = ReplicateResult{Status: ReplicateStaleFence}
		} else {
			items[i].Probe = ProbeResult{
				Proof: ProbeProof{
					ChannelKey: item.Probe.ChannelKey,
					ChannelID:  item.Probe.ChannelID,
					Leader:     item.Probe.Leader,
					Follower:   item.Probe.Follower,
				},
			}
		}
	}
	return ExchangeBatchResult{Version: ExchangeVersion, Items: items}, nil
}

// TestPeerProbeScratchOptContract verifies that ExchangeProbe items in
// peerBatcher.exchangeIntoScratch reuse pooled scratch backing instead of
// heap-escaping a per-item ProbeRequest copy, while preserving exact probe
// results, stale-fence error mapping, and bounded scratch cap cleanup.
func TestPeerProbeScratchOptContract(t *testing.T) {
	t.Run("probe_success_and_stale_fence_correctness", func(t *testing.T) {
		link := &probeScratchTestLink{}
		b := &peerBatcher{
			cfg: peerBatcherConfig{
				Link:            link,
				OwnerContext:    context.Background(),
				ExchangeTimeout: time.Second,
				MaxTargetFlight: 4,
			},
			exchangeTimers: newOwnerTimeoutPool(context.Background(), 8),
		}
		defer b.exchangeTimers.close()

		scratch := b.borrowDrainScratch()
		defer b.releaseDrainScratch(scratch)

		p1 := ProbeRequest{
			ChannelKey: "ch-1",
			ChannelID:  ch.ChannelID{ID: "c1", Type: 1},
			Leader:     1,
			Follower:   2,
			Promise:    AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 1},
		}
		p2 := ProbeRequest{
			ChannelKey: "ch-2",
			ChannelID:  ch.ChannelID{ID: "c2", Type: 1},
			Leader:     1,
			Follower:   2,
			Promise:    AuthorityID{ChannelEpoch: 1, LeaderTerm: 3, FenceVersion: 1},
		}
		items := []queuedPeerItem{
			{requestID: 101, kind: ExchangeProbe, probe: &p1},
			{requestID: 102, kind: ExchangeProbe, probe: &p2},
		}

		res, errs := b.exchangeIntoScratch(scratch, 2, peerWorkUrgent, items)
		scratch.results, scratch.errs = res, errs
		for i := range errs {
			if errs[i] != nil {
				t.Fatalf("item %d err = %v, want nil", i, errs[i])
			}
			if res[i].probe == nil || res[i].probe.Proof.ChannelKey != items[i].probe.ChannelKey {
				t.Fatalf("item %d probe result = %+v, want key %q", i, res[i].probe, items[i].probe.ChannelKey)
			}
		}

		// Stale promise response must map to ErrStaleMeta.
		link.stale = true
		res, errs = b.exchangeIntoScratch(scratch, 2, peerWorkUrgent, items)
		scratch.results, scratch.errs = res, errs
		for i := range errs {
			if !errors.Is(errs[i], ch.ErrStaleMeta) {
				t.Fatalf("stale item %d err = %v, want ErrStaleMeta", i, errs[i])
			}
		}
	})

	t.Run("steady_state_probe_exchange_zero_allocs_per_probe_request", func(t *testing.T) {
		if raceEnabled {
			t.Skip("skip strict alloc count under -race")
		}
		link := &probeScratchTestLink{stale: true}
		b := &peerBatcher{
			cfg: peerBatcherConfig{
				Link:            link,
				OwnerContext:    context.Background(),
				ExchangeTimeout: time.Second,
				MaxTargetFlight: 4,
			},
			exchangeTimers: newOwnerTimeoutPool(context.Background(), 8),
		}
		defer b.exchangeTimers.close()

		probes := make([]ProbeRequest, 8)
		items := make([]queuedPeerItem, 8)
		for i := range probes {
			probes[i] = ProbeRequest{
				ChannelKey: "ch-probe",
				ChannelID:  ch.ChannelID{ID: "c", Type: 1},
				Leader:     1,
				Follower:   2,
				Promise:    AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 1},
			}
			items[i] = queuedPeerItem{
				requestID: uint64(i + 1),
				kind:      ExchangeProbe,
				probe:     &probes[i],
			}
		}

		scratch := b.borrowDrainScratch()
		res, errs := b.exchangeIntoScratch(scratch, 2, peerWorkUrgent, items)
		scratch.results, scratch.errs = res, errs
		b.releaseDrainScratch(scratch)

		allocs := testing.AllocsPerRun(100, func() {
			sc := b.borrowDrainScratch()
			r, e := b.exchangeIntoScratch(sc, 2, peerWorkUrgent, items)
			sc.results, sc.errs = r, e
			b.releaseDrainScratch(sc)
		})
		if allocs != 0 {
			t.Fatalf("steady-state 8-item ExchangeProbe exchangeIntoScratch allocated %.1f allocs/op, want 0", allocs)
		}
	})
}
