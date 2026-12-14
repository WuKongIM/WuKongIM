package delivery

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/contracts/authority"
	channelappendcontract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	"github.com/stretchr/testify/require"
)

// TestPlanDeadlineContextOptContract defines all failure modes for replacing
// context.WithTimeout in delivery.Runtime.runPlan with an instance-scoped
// planDeadlinePool / planDeadlineContext before implementation:
//  1. planDeadlineContext implements context.Context, InstallLocalTimerNotify,
//     and InstallCancelNotify with lazy Done() and exact Deadline/Err semantics.
//  2. Runtime.runPlan passes a context implementing InstallLocalTimerNotify to
//     PlanPresenceResolver and enforces PlanTimeout expiry and Stop cancellation.
//  3. Runtime.Stop drains all pooled planDeadlinePool timers cleanly, and a
//     subsequent Start + Enqueue works identically.
//  4. Concurrent -race stress verifies zero late callbacks after Detach/cancel.
func TestPlanDeadlineContextOptContract(t *testing.T) {
	type localTimerNotifier interface {
		InstallLocalTimerNotify(func()) (<-chan struct{}, bool, bool)
		DetachLocalTimerNotify()
	}

	makePlan := func(msgID uint64, rel onlinedelivery.PlanReleaser) onlinedelivery.RecipientDeliveryPlan {
		return onlinedelivery.RecipientDeliveryPlan{
			Mode: onlinedelivery.ModeDurable,
			Event: channelappendcontract.CommittedEnvelope{
				MessageID:   msgID,
				MessageSeq:  msgID,
				ChannelID:   "g-plan-deadline",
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

	t.Run("runtime_runPlan_uses_local_timer_ctx_and_drains_on_stop_restart", func(t *testing.T) {
		var sawLocalTimer atomic.Int32
		presence := PlanPresenceResolverFunc(func(ctx context.Context, targets []onlinedelivery.RecipientTargetBatch) []TargetPresenceResult {
			if ltn, ok := ctx.(localTimerNotifier); ok {
				if _, inst, done := ltn.InstallLocalTimerNotify(func() {}); inst && !done {
					sawLocalTimer.Add(1)
					ltn.DetachLocalTimerNotify()
				}
			}
			return make([]TargetPresenceResult, len(targets))
		})
		rt := NewRuntime(RuntimeOptions{
			LocalNodeID: 1,
			Workers:     2,
			PlanTimeout: 2 * time.Second,
			Presence:    presence,
		})
		require.NoError(t, rt.Start(context.Background()))

		for i := uint64(1); i <= 4; i++ {
			done := make(chan struct{})
			rel := &trackingPlanReleaser{done: done}
			require.NoError(t, rt.EnqueueRecipientDeliveryPlan(context.Background(), makePlan(i, rel)))
			<-done
		}
		require.EqualValues(t, 4, sawLocalTimer.Load())

		// Timers must be pooled before Stop and drained to 0 after Stop.
		rt.planDeadlines.mu.Lock()
		beforeStop := len(rt.planDeadlines.timers)
		rt.planDeadlines.mu.Unlock()
		require.Greater(t, beforeStop, 0)
		require.LessOrEqual(t, beforeStop, maxPlanDeadlineTimers)

		require.NoError(t, rt.Stop(context.Background()))
		rt.planDeadlines.mu.Lock()
		afterStop := len(rt.planDeadlines.timers)
		rt.planDeadlines.mu.Unlock()
		require.Equal(t, 0, afterStop)

		// Restart after Stop must work seamlessly.
		require.NoError(t, rt.Start(context.Background()))
		done := make(chan struct{})
		rel := &trackingPlanReleaser{done: done}
		require.NoError(t, rt.EnqueueRecipientDeliveryPlan(context.Background(), makePlan(5, rel)))
		<-done
		require.EqualValues(t, 5, sawLocalTimer.Load())
		require.NoError(t, rt.Stop(context.Background()))
	})

	t.Run("plan_timeout_expires_blocking_presence_via_local_timer_and_done", func(t *testing.T) {
		var timedOut atomic.Bool
		presence := PlanPresenceResolverFunc(func(ctx context.Context, targets []onlinedelivery.RecipientTargetBatch) []TargetPresenceResult {
			ltn, ok := ctx.(localTimerNotifier)
			if !ok {
				return []TargetPresenceResult{{Err: errors.New("missing InstallLocalTimerNotify")}}
			}
			woke := make(chan struct{}, 1)
			parentDone, inst, alreadyDone := ltn.InstallLocalTimerNotify(func() {
				select {
				case woke <- struct{}{}:
				default:
				}
			})
			if alreadyDone {
				timedOut.Store(errors.Is(ctx.Err(), context.DeadlineExceeded))
				return []TargetPresenceResult{{Err: ctx.Err()}}
			}
			if inst {
				defer ltn.DetachLocalTimerNotify()
				select {
				case <-woke:
				case <-parentDone:
				case <-time.After(2 * time.Second):
					return []TargetPresenceResult{{Err: errors.New("timer did not fire")}}
				}
			}
			timedOut.Store(errors.Is(ctx.Err(), context.DeadlineExceeded))
			return []TargetPresenceResult{{Err: ctx.Err()}}
		})
		rt := NewRuntime(RuntimeOptions{
			LocalNodeID: 1,
			Workers:     1,
			PlanTimeout: 15 * time.Millisecond,
			Presence:    presence,
		})
		require.NoError(t, rt.Start(context.Background()))
		defer func() { _ = rt.Stop(context.Background()) }()

		done := make(chan struct{})
		rel := &trackingPlanReleaser{done: done}
		require.NoError(t, rt.EnqueueRecipientDeliveryPlan(context.Background(), makePlan(10, rel)))
		<-done
		require.True(t, timedOut.Load())
	})

	t.Run("concurrent_pool_race_safety", func(t *testing.T) {
		var pool planDeadlinePool
		defer pool.drain()
		var wg sync.WaitGroup
		for i := 0; i < 64; i++ {
			pCtx, pCancel := context.WithCancel(context.Background())
			dc := pool.acquire(pCtx, 5*time.Millisecond)
			var detached atomic.Bool
			var late atomic.Bool
			_, inst, _ := dc.InstallLocalTimerNotify(func() {
				if detached.Load() {
					late.Store(true)
				}
			})
			if !inst {
				pCancel()
				dc.cancel()
				continue
			}
			wg.Add(2)
			go func() {
				defer wg.Done()
				pCancel()
			}()
			go func() {
				defer wg.Done()
				dc.DetachLocalTimerNotify()
				detached.Store(true)
				dc.cancel()
			}()
			wg.Wait()
			require.False(t, late.Load())
		}
	})
}

func BenchmarkPlanDeadlineAcquireNotifyCancel(b *testing.B) {
	var pool planDeadlinePool
	defer pool.drain()
	parent, parentCancel := context.WithCancel(context.Background())
	defer parentCancel()
	wake := func() {}
	warm := pool.acquire(parent, time.Minute)
	_, _, _ = warm.InstallLocalTimerNotify(wake)
	warm.DetachLocalTimerNotify()
	warm.cancel()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dc := pool.acquire(parent, time.Minute)
		_, inst, done := dc.InstallLocalTimerNotify(wake)
		if !inst || done {
			b.Fatalf("unexpected (%v, %v)", inst, done)
		}
		dc.DetachLocalTimerNotify()
		dc.cancel()
	}
}
