package delivery

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/contracts/authority"
	channelappendcontract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	"github.com/stretchr/testify/require"
)

type poolContractPresence struct {
	routes []onlinedelivery.Route
}

func (p *poolContractPresence) EndpointsByTargets(_ context.Context, groups []onlinedelivery.RecipientTargetBatch) []TargetPresenceResult {
	out := make([]TargetPresenceResult, len(groups))
	for i := range groups {
		out[i] = TargetPresenceResult{Routes: p.routes}
	}
	return out
}

type poolContractPusher struct {
	barrierGate chan struct{}
	arrived     atomic.Int32
	expected    int32
	calls       atomic.Int64
}

func (p *poolContractPusher) PushOwner(ctx context.Context, push onlinedelivery.OwnerPush) (onlinedelivery.OwnerPushResult, error) {
	if gate := p.barrierGate; gate != nil {
		if p.arrived.Add(1) == p.expected {
			close(gate)
		}
		select {
		case <-gate:
		case <-ctx.Done():
			return onlinedelivery.OwnerPushResult{}, ctx.Err()
		}
	}
	p.calls.Add(1)
	return onlinedelivery.OwnerPushResult{Accepted: push.Routes}, nil
}

type poolContractSessionWriter struct {
	calls atomic.Int64
}

func (w *poolContractSessionWriter) WriteSession(context.Context, LocalSessionWrite) SessionWriteResult {
	w.calls.Add(1)
	return SessionWriteResult{Disposition: SessionWriteAccepted}
}

// TestOwnerPushWorkerPoolOptContract defines all failure modes for replacing
// per-plan SafeGo spawns in Runtime.runMultiOwnerBatches with a generation-
// scoped bounded persistent owner-push helper pool before implementation:
//  1. Multi-owner fanout executes distinct remote owners in true parallel
//     (proven with a 2-party barrier).
//  2. Steady-state burst of 50 multi-owner plans reuses bounded warm helpers
//     (spawns << 50).
//  3. Single-owner plans execute inline with 0 helper spawns.
//  4. Stop() drains every helper worker and leaves Runtime cleanly restartable
//     with a fresh generation pool; Quiesce() drains cleanly as well.
func TestOwnerPushWorkerPoolOptContract(t *testing.T) {
	makePlan := func(seq uint64) onlinedelivery.RecipientDeliveryPlan {
		return onlinedelivery.RecipientDeliveryPlan{
			Mode: onlinedelivery.ModeDurable,
			Event: channelappendcontract.CommittedEnvelope{
				ChannelID:   "pool-ch",
				ChannelType: 2,
				MessageID:   1000 + seq,
				MessageSeq:  seq,
				FromUID:     "sender",
				ClientMsgNo: fmt.Sprintf("cmn-%d", seq),
				Payload:     []byte("hello"),
			},
			Targets: []onlinedelivery.RecipientTargetBatch{{
				Target:     authority.Target{HashSlot: 1, SlotID: 1, LeaderNodeID: 1, LeaderTerm: 1, ConfigEpoch: 1, RouteRevision: 1, AuthorityEpoch: 1},
				Recipients: []channelappendcontract.Recipient{{UID: "u2"}, {UID: "u3"}},
			}},
		}
	}

	t.Run("single_owner_spawns_zero_helpers", func(t *testing.T) {
		writer := &poolContractSessionWriter{}
		pres := &poolContractPresence{routes: []onlinedelivery.Route{
			{UID: "u2", OwnerNodeID: 1, OwnerBootID: 1, OwnerSeq: 1, SessionID: 10},
		}}
		rt := NewRuntime(RuntimeOptions{
			LocalNodeID:      1,
			Presence:         pres,
			SessionWriter:    writer,
			Workers:          2,
			OwnerConcurrency: 4,
		})
		require.NoError(t, rt.Start(context.Background()))
		defer func() { require.NoError(t, rt.Stop(context.Background())) }()

		for seq := uint64(1); seq <= 10; seq++ {
			require.NoError(t, rt.EnqueueRecipientDeliveryPlan(context.Background(), makePlan(seq)))
		}
		require.Eventually(t, func() bool { return writer.calls.Load() == 10 }, 3*time.Second, 5*time.Millisecond)
		pool := rt.ownerPushHelpers.Load()
		require.NotNil(t, pool)
		require.Equal(t, int64(0), pool.spawns.Load(), "single-owner plans must not spawn helper workers")
	})

	t.Run("multi_owner_parallel_barrier_reuse_and_restart", func(t *testing.T) {
		pusher := &poolContractPusher{
			barrierGate: make(chan struct{}),
			expected:    2,
		}
		pres := &poolContractPresence{routes: []onlinedelivery.Route{
			{UID: "u2", OwnerNodeID: 2, OwnerBootID: 1, OwnerSeq: 1, SessionID: 20},
			{UID: "u3", OwnerNodeID: 3, OwnerBootID: 1, OwnerSeq: 1, SessionID: 30},
		}}
		rt := NewRuntime(RuntimeOptions{
			LocalNodeID:       1,
			Presence:          pres,
			RemoteOwnerPusher: pusher,
			SessionWriter:     &poolContractSessionWriter{},
			Workers:           2,
			OwnerConcurrency:  4,
		})
		require.NoError(t, rt.Start(context.Background()))

		// 1. Barrier proves nodes 2 and 3 execute concurrently.
		require.NoError(t, rt.EnqueueRecipientDeliveryPlan(context.Background(), makePlan(1)))
		select {
		case <-pusher.barrierGate:
		case <-time.After(3 * time.Second):
			t.Fatal("multi-owner fanout did not execute owners in parallel")
		}
		require.Eventually(t, func() bool { return pusher.calls.Load() == 2 }, 3*time.Second, 5*time.Millisecond)

		// 2. Burst of 50 plans reuses bounded warm helpers.
		pusher.barrierGate = nil
		for seq := uint64(2); seq <= 51; seq++ {
			require.NoError(t, rt.EnqueueRecipientDeliveryPlan(context.Background(), makePlan(seq)))
		}
		require.Eventually(t, func() bool { return pusher.calls.Load() == 102 }, 5*time.Second, 5*time.Millisecond)
		gen1Pool := rt.ownerPushHelpers.Load()
		require.NotNil(t, gen1Pool)
		spawns := gen1Pool.spawns.Load()
		require.GreaterOrEqual(t, spawns, int64(1))
		require.LessOrEqual(t, spawns, int64(6),
			"50 multi-owner plans across 2 workers must reuse warm helpers, got %d spawns", spawns)

		// 4. Stop drains helpers and Start restarts cleanly with a fresh pool.
		require.NoError(t, rt.Stop(context.Background()))
		require.True(t, gen1Pool.closed.Load())

		require.NoError(t, rt.Start(context.Background()))
		gen2Pool := rt.ownerPushHelpers.Load()
		require.NotNil(t, gen2Pool)
		require.NotSame(t, gen1Pool, gen2Pool)
		require.NoError(t, rt.EnqueueRecipientDeliveryPlan(context.Background(), makePlan(52)))
		require.Eventually(t, func() bool { return pusher.calls.Load() == 104 }, 3*time.Second, 5*time.Millisecond)
		require.NoError(t, rt.Quiesce(context.Background()))
		require.NoError(t, rt.Stop(context.Background()))
		require.True(t, gen2Pool.closed.Load())
	})
}
