package app

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/runtime/online"
	authoritypresence "github.com/WuKongIM/WuKongIM/internal/runtime/presence"
	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
)

type recordingPresenceTouchObserver struct {
	observations []presenceTouchFlushObservation
}

func (o *recordingPresenceTouchObserver) ObservePresenceExpiry(authoritypresence.ExpireResult, time.Duration) {
}

func (o *recordingPresenceTouchObserver) ObservePresenceTouchFlush(obs presenceTouchFlushObservation) {
	o.observations = append(o.observations, obs)
}

// Failure-first contract for #1349: when a hash slot's authority generation is
// closed/stale, incomplete, or rejects stale routes, presenceTouchWorker must
// not spin-requeue the same dirty routes on every flush tick (which produced
// 17.4M requeues / 99.2% wasted flushes in v3.4.4). Transient errors must still
// requeue, healthy sibling slots must still flush, and local LastActivityUnix
// must remain intact in online.Registry for future generation rebuilds.
func TestPresenceTouchWorkerDoesNotSpinRequeueOnStaleGenerationOrSlotIncomplete(t *testing.T) {
	cases := []struct {
		name        string
		err         error
		wantRequeue bool
	}{
		{name: "stale generation", err: authoritypresence.ErrStaleGeneration, wantRequeue: false},
		{name: "wrapped stale generation", err: fmt.Errorf("rpc touch: %w", authoritypresence.ErrStaleGeneration), wantRequeue: false},
		{name: "slot incomplete", err: authoritypresence.ErrSlotIncomplete, wantRequeue: false},
		{name: "stale route", err: authoritypresence.ErrStaleRoute, wantRequeue: false},
		{name: "transient not leader requeues", err: authoritypresence.ErrNotLeader, wantRequeue: true},
		{name: "transient route not ready requeues", err: authoritypresence.ErrRouteNotReady, wantRequeue: true},
		{name: "transient rpc error requeues", err: errors.New("temporary peer timeout"), wantRequeue: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg := online.NewRegistry(online.RegistryOptions{ShardCount: 2})
			failingConn := online.OwnerRoute{
				UID: "u-stale", HashSlot: 9, OwnerNodeID: 1, OwnerBootID: 7,
				OwnerSeq: 11, SessionID: 101, ConnectedUnix: 1001,
			}
			healthyConn := online.OwnerRoute{
				UID: "u-healthy", HashSlot: 10, OwnerNodeID: 1, OwnerBootID: 7,
				OwnerSeq: 12, SessionID: 102, ConnectedUnix: 1001,
			}
			for _, conn := range []online.OwnerRoute{failingConn, healthyConn} {
				if err := reg.RegisterPending(online.LocalSession{Route: conn}); err != nil {
					t.Fatalf("RegisterPending(%d) error = %v", conn.SessionID, err)
				}
				if err := reg.MarkActive(conn.SessionID); err != nil {
					t.Fatalf("MarkActive(%d) error = %v", conn.SessionID, err)
				}
				reg.MarkTouched(conn.SessionID, 2000)
			}

			failingTarget := presence.RouteTarget{HashSlot: 9, SlotID: 1, LeaderNodeID: 1, RouteRevision: 3, AuthorityEpoch: 2}
			healthyTarget := presence.RouteTarget{HashSlot: 10, SlotID: 2, LeaderNodeID: 1, RouteRevision: 3, AuthorityEpoch: 2}
			authority := &recordingTouchAuthority{
				targets: map[string]presence.RouteTarget{
					"u-stale":   failingTarget,
					"u-healthy": healthyTarget,
				},
				touchErrors: map[presence.RouteTarget]error{
					failingTarget: tc.err,
				},
			}
			observer := &recordingPresenceTouchObserver{}
			logger := &recordingAppLogger{}
			worker := newPresenceTouchWorker(presenceTouchWorkerOptions{
				Local:     reg,
				Authority: authority,
				Observer:  observer,
				BatchSize: 16,
				Logger:    logger,
			})

			worker.flushOnce(context.Background(), time.Now())

			if len(observer.observations) != 1 {
				t.Fatalf("observations = %d, want 1", len(observer.observations))
			}
			obs := observer.observations[0]
			if obs.Sent != 1 {
				t.Fatalf("healthy sibling sent = %d, want 1", obs.Sent)
			}
			if obs.Result != presenceTouchResultPartial {
				t.Fatalf("flush result = %q, want %q", obs.Result, presenceTouchResultPartial)
			}
			requireAppLogEvent(t, logger, "WARN", "internal.app.presence_touch_failed")

			snap := reg.Snapshot()
			if tc.wantRequeue {
				if obs.Requeued != 1 || snap.TouchedDirty != 1 {
					t.Fatalf("transient error requeued=%d dirty=%d, want 1/1", obs.Requeued, snap.TouchedDirty)
				}
			} else {
				if obs.Requeued != 0 || snap.TouchedDirty != 0 {
					t.Fatalf("terminal generation error requeued=%d dirty=%d, want 0/0 (no infinite requeue storm)", obs.Requeued, snap.TouchedDirty)
				}
				// A subsequent tick must drain zero routes instead of hot-spinning.
				worker.flushOnce(context.Background(), time.Now())
				if len(observer.observations) != 2 {
					t.Fatalf("second flush observations = %d, want 2", len(observer.observations))
				}
				second := observer.observations[1]
				if second.Drained != 0 || second.Result != presenceTouchResultEmpty {
					t.Fatalf("second flush drained=%d result=%q, want 0/%q", second.Drained, second.Result, presenceTouchResultEmpty)
				}
			}

			// Local registry retains the updated LastActivityUnix for any future full-slot rebuild.
			route, ok := reg.Route(failingConn.SessionID)
			if !ok || route.LastActivityUnix != 2000 {
				t.Fatalf("local route = %+v ok=%v, want LastActivityUnix=2000 retained", route, ok)
			}
		})
	}
}
