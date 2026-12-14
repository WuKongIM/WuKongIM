package delivery

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/contracts/authority"
	channelappendcontract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	"github.com/stretchr/testify/require"
)

type trackingPlanReleaser struct {
	releases atomic.Int32
	done     chan struct{}
}

func (r *trackingPlanReleaser) Release() {
	if r.releases.Add(1) == 1 && r.done != nil {
		close(r.done)
	}
}

type panicPresenceResolver struct{}

func (panicPresenceResolver) EndpointsByTargets(context.Context, []onlinedelivery.RecipientTargetBatch) []TargetPresenceResult {
	panic("boom-presence")
}

type errorPresenceResolver struct{ err error }

func (e errorPresenceResolver) EndpointsByTargets(context.Context, []onlinedelivery.RecipientTargetBatch) []TargetPresenceResult {
	return []TargetPresenceResult{{Err: e.err}}
}

// TestRuntimePlanReleaserOptContract verifies all lifecycle invariants of
// RecipientDeliveryPlan.Release() inside delivery.Runtime:
//  1. Runtime advertises ReleasesDeliveryPlans() == true.
//  2. Accepted plans have Release() invoked exactly once on normal completion,
//     presence error, and worker panic.
//  3. Rejected EnqueueRecipientDeliveryPlan calls (invalid plan, closed runtime,
//     canceled ctx) never invoke Release() — the caller retains rejection ownership.
//  4. RecipientDeliveryPlan.Clone() clears Releaser so cloned snapshots cannot
//     double-release pooled plan buffers.
func TestRuntimePlanReleaserOptContract(t *testing.T) {
	makePlan := func(msgID uint64, rel onlinedelivery.PlanReleaser) onlinedelivery.RecipientDeliveryPlan {
		return onlinedelivery.RecipientDeliveryPlan{
			Mode: onlinedelivery.ModeDurable,
			Event: channelappendcontract.CommittedEnvelope{
				MessageID:   msgID,
				MessageSeq:  msgID,
				ChannelID:   "g-plan-release",
				ChannelType: 2,
				FromUID:     "u-sender",
				Payload:     []byte("hi"),
			},
			Targets: []onlinedelivery.RecipientTargetBatch{{
				Target: authority.Target{
					HashSlot:     1,
					SlotID:       1,
					LeaderNodeID: 1,
					LeaderTerm:   1,
					ConfigEpoch:  1,
				},
				Recipients: []channelappendcontract.Recipient{{UID: "u-recv"}},
			}},
			Releaser: rel,
		}
	}

	t.Run("releases_on_normal_error_and_panic", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			presence PlanPresenceResolver
		}{
			{
				name: "normal",
				presence: PlanPresenceResolverFunc(func(_ context.Context, targets []onlinedelivery.RecipientTargetBatch) []TargetPresenceResult {
					return make([]TargetPresenceResult, len(targets))
				}),
			},
			{
				name:     "presence_error",
				presence: errorPresenceResolver{err: errors.New("presence failed")},
			},
			{
				name:     "presence_panic",
				presence: panicPresenceResolver{},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rt := NewRuntime(RuntimeOptions{
					LocalNodeID: 1,
					Presence:    tc.presence,
					QueueSize:   8,
					Workers:     2,
				})
				require.True(t, rt.ReleasesDeliveryPlans())
				require.NoError(t, rt.Start(context.Background()))
				defer func() { _ = rt.Stop(context.Background()) }()

				rel := &trackingPlanReleaser{done: make(chan struct{})}
				plan := makePlan(10, rel)
				cloned := plan.Clone()
				require.Nil(t, cloned.Releaser, "Clone must clear Releaser")
				cloned.Release()
				require.Zero(t, rel.releases.Load())

				require.NoError(t, rt.EnqueueRecipientDeliveryPlan(context.Background(), plan))
				select {
				case <-rel.done:
				case <-time.After(2 * time.Second):
					t.Fatal("timed out waiting for plan.Release()")
				}
				require.NoError(t, rt.Stop(context.Background()))
				require.EqualValues(t, 1, rel.releases.Load())
			})
		}
	})

	t.Run("rejected_enqueue_does_not_release", func(t *testing.T) {
		rt := NewRuntime(RuntimeOptions{LocalNodeID: 1, QueueSize: 4, Workers: 1})
		rel := &trackingPlanReleaser{done: make(chan struct{})}
		// Runtime is closed -> rejected, caller owns release.
		err := rt.EnqueueRecipientDeliveryPlan(context.Background(), makePlan(11, rel))
		require.ErrorIs(t, err, ErrRuntimeClosed)
		require.Zero(t, rel.releases.Load())

		require.NoError(t, rt.Start(context.Background()))
		defer func() { _ = rt.Stop(context.Background()) }()

		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		err = rt.EnqueueRecipientDeliveryPlan(canceledCtx, makePlan(12, rel))
		require.ErrorIs(t, err, context.Canceled)
		require.Zero(t, rel.releases.Load())

		// Invalid plan -> rejected without calling Release.
		invalid := makePlan(0, rel)
		err = rt.EnqueueRecipientDeliveryPlan(context.Background(), invalid)
		require.ErrorIs(t, err, ErrInvalidPlan)
		require.Zero(t, rel.releases.Load())
	})
}

type PlanPresenceResolverFunc func(context.Context, []onlinedelivery.RecipientTargetBatch) []TargetPresenceResult

func (f PlanPresenceResolverFunc) EndpointsByTargets(ctx context.Context, targets []onlinedelivery.RecipientTargetBatch) []TargetPresenceResult {
	return f(ctx, targets)
}
