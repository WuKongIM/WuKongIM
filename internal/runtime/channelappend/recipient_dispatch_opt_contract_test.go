package channelappend

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
)

type intoAuthorityResolverForOptTest struct {
	intoCalls  atomic.Int64
	allocCalls atomic.Int64
	resolve    func(uid string) (RecipientAuthorityTarget, error)
}

func (r *intoAuthorityResolverForOptTest) ResolveRecipientAuthority(_ context.Context, uid string) (RecipientAuthorityTarget, error) {
	return r.resolve(uid)
}

func (r *intoAuthorityResolverForOptTest) ResolveRecipientAuthorities(ctx context.Context, uids []string) ([]RecipientAuthorityResult, error) {
	r.allocCalls.Add(1)
	return r.ResolveRecipientAuthoritiesInto(ctx, uids, nil)
}

func (r *intoAuthorityResolverForOptTest) ResolveRecipientAuthoritiesInto(_ context.Context, uids []string, dst []RecipientAuthorityResult) ([]RecipientAuthorityResult, error) {
	r.intoCalls.Add(1)
	if cap(dst) < len(uids) {
		dst = make([]RecipientAuthorityResult, len(uids))
	} else {
		dst = dst[:len(uids)]
	}
	for i, uid := range uids {
		target, err := r.resolve(uid)
		if err != nil {
			dst[i] = RecipientAuthorityResult{Err: err}
			continue
		}
		dst[i] = RecipientAuthorityResult{Target: target}
	}
	return dst, nil
}

type capturingDeliveryEnqueuerForOptTest struct {
	plans []onlinedelivery.RecipientDeliveryPlan
}

func (e *capturingDeliveryEnqueuerForOptTest) EnqueueRecipientDeliveryPlan(_ context.Context, plan onlinedelivery.RecipientDeliveryPlan) error {
	e.plans = append(e.plans, plan)
	return nil
}

func TestSmallRecipientFastPathAllEdgeCasesAndFailureModes(t *testing.T) {
	resolver := &intoAuthorityResolverForOptTest{
		resolve: func(uid string) (RecipientAuthorityTarget, error) {
			switch uid {
			case "u1":
				return RecipientAuthorityTarget{HashSlot: 1, SlotID: 1, LeaderNodeID: 1, LeaderTerm: 1, ConfigEpoch: 1, RouteRevision: 1}, nil
			case "u1-same":
				return RecipientAuthorityTarget{HashSlot: 1, SlotID: 1, LeaderNodeID: 1, LeaderTerm: 1, ConfigEpoch: 1, RouteRevision: 1}, nil
			case "u2":
				return RecipientAuthorityTarget{HashSlot: 2, SlotID: 2, LeaderNodeID: 2, LeaderTerm: 1, ConfigEpoch: 1, RouteRevision: 1}, nil
			case "err-uid":
				return RecipientAuthorityTarget{}, ErrRouteNotReady
			case "invalid-uid":
				return RecipientAuthorityTarget{HashSlot: 3, SlotID: 1, LeaderNodeID: 0}, nil
			default:
				return RecipientAuthorityTarget{HashSlot: 4, SlotID: 1, LeaderNodeID: 1, LeaderTerm: 1, ConfigEpoch: 1, RouteRevision: 1}, nil
			}
		},
	}
	event := CommittedEnvelope{MessageID: 1, MessageSeq: 1, ChannelID: "u1@u2", ChannelType: channelTypePerson}

	// Case 1: duplicate UID resolves authority once, retains duplicate recipient rows in one target batch.
	enq := &capturingDeliveryEnqueuerForOptTest{}
	ports := commitPorts{recipientAuthorityResolver: resolver, deliveryEnqueuer: enq, recipientBatchSize: 64}
	in := []Recipient{{UID: " u1 "}, {UID: "u1"}}
	_, err := dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, event, in, ports)
	if err != nil {
		t.Fatalf("duplicate UID dispatch err = %v", err)
	}
	// Mutating input after dispatch MUST NOT affect enqueued plan.
	in[0].UID = "mutated"
	if len(enq.plans) != 1 || len(enq.plans[0].Targets) != 1 || len(enq.plans[0].Targets[0].Recipients) != 2 {
		t.Fatalf("duplicate UID plans = %#v, want 1 plan / 1 target / 2 recipients", enq.plans)
	}
	if enq.plans[0].Targets[0].Recipients[0].UID != "u1" || enq.plans[0].Targets[0].Recipients[1].UID != "u1" {
		t.Fatalf("duplicate UID recipients = %#v", enq.plans[0].Targets[0].Recipients)
	}
	if resolver.allocCalls.Load() != 0 || resolver.intoCalls.Load() != 1 {
		t.Fatalf("resolver calls = (into:%d, alloc:%d), want (1, 0)", resolver.intoCalls.Load(), resolver.allocCalls.Load())
	}

	// Case 2: two distinct UIDs sharing the same authority target coalesce into 1 target batch.
	enq = &capturingDeliveryEnqueuerForOptTest{}
	ports.deliveryEnqueuer = enq
	_, err = dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, event, []Recipient{{UID: "u1"}, {UID: "u1-same"}}, ports)
	if err != nil {
		t.Fatalf("same-target dispatch err = %v", err)
	}
	if len(enq.plans) != 1 || len(enq.plans[0].Targets) != 1 || len(enq.plans[0].Targets[0].Recipients) != 2 {
		t.Fatalf("same-target plans = %#v, want 1 plan / 1 target / 2 recipients", enq.plans)
	}

	// Case 3: two distinct UIDs on distinct targets with batchSize=1 MUST split into 2 plans!
	enq = &capturingDeliveryEnqueuerForOptTest{}
	ports.deliveryEnqueuer = enq
	ports.recipientBatchSize = 1
	_, err = dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, event, []Recipient{{UID: "u1"}, {UID: "u2"}}, ports)
	if err != nil {
		t.Fatalf("batchSize=1 dispatch err = %v", err)
	}
	if len(enq.plans) != 2 || len(enq.plans[0].Targets) != 1 || len(enq.plans[1].Targets) != 1 {
		t.Fatalf("batchSize=1 plans = %#v, want 2 separate plans", enq.plans)
	}
	if cap(enq.plans[0].Targets) != len(enq.plans[0].Targets) || cap(enq.plans[1].Targets) != len(enq.plans[1].Targets) {
		t.Fatalf("plan targets must be capacity-limited: caps=(%d,%d)", cap(enq.plans[0].Targets), cap(enq.plans[1].Targets))
	}

	// Case 4: whitespace-only UIDs produce 0 plans and no error.
	enq = &capturingDeliveryEnqueuerForOptTest{}
	ports.deliveryEnqueuer = enq
	ports.recipientBatchSize = 64
	_, err = dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, event, []Recipient{{UID: " "}, {UID: ""}}, ports)
	if err != nil || len(enq.plans) != 0 {
		t.Fatalf("blank UIDs = (plans:%d, err:%v), want (0, nil)", len(enq.plans), err)
	}

	// Case 5: one blank + one valid UID delivers only the valid UID.
	_, err = dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, event, []Recipient{{UID: " "}, {UID: " u2 "}}, ports)
	if err != nil || len(enq.plans) != 1 || len(enq.plans[0].Targets) != 1 || enq.plans[0].Targets[0].Recipients[0].UID != "u2" {
		t.Fatalf("mixed blank+valid plans = %#v, err = %v", enq.plans, err)
	}

	// Case 6: authority error preserves PostCommitFailureDetail.
	_, err = dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, event, []Recipient{{UID: "u1"}, {UID: "err-uid"}}, ports)
	if !errors.Is(err, ErrRouteNotReady) {
		t.Fatalf("authority error = %v, want ErrRouteNotReady", err)
	}
	if detail := postCommitFailureDetailFromError(err); detail.Phase != "recipient_route_resolve" || detail.UIDCount != 2 {
		t.Fatalf("authority error detail = %+v", detail)
	}

	// Case 7: invalid target preserves recipient_target_validate detail.
	_, err = dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, event, []Recipient{{UID: "u1"}, {UID: "invalid-uid"}}, ports)
	if !errors.Is(err, ErrRouteNotReady) {
		t.Fatalf("invalid target error = %v, want ErrRouteNotReady", err)
	}
	if detail := postCommitFailureDetailFromError(err); detail.Phase != "recipient_target_validate" || detail.UID != "invalid-uid" {
		t.Fatalf("invalid target detail = %+v", detail)
	}
}

func TestPooledDispatchScratchReuseAndPlanTargetsCapacityIsolation(t *testing.T) {
	resolver := &intoAuthorityResolverForOptTest{
		resolve: func(uid string) (RecipientAuthorityTarget, error) {
			hs := uint16(hashString64(uid) % 256)
			return RecipientAuthorityTarget{
				HashSlot: hs, SlotID: uint32(hs%10 + 1), LeaderNodeID: uint64(hs%3 + 1),
				LeaderTerm: 1, ConfigEpoch: 1, RouteRevision: 1,
			}, nil
		},
	}

	makeRecipients := func(prefix string, n int) []Recipient {
		out := make([]Recipient, n)
		for i := range out {
			out[i].UID = prefix + strconv.Itoa(i)
		}
		return out
	}

	// Exercise >512 (seen map), 12 (tiny linear), and 200 (inline table) back-to-back through pooled scratch.
	for _, tc := range []struct {
		prefix    string
		count     int
		batchSize int
	}{
		{prefix: "big-", count: 640, batchSize: 128},
		{prefix: "tiny-", count: 12, batchSize: 64},
		{prefix: "med-", count: 200, batchSize: 64},
	} {
		enq := &capturingDeliveryEnqueuerForOptTest{}
		ports := commitPorts{recipientAuthorityResolver: resolver, deliveryEnqueuer: enq, recipientBatchSize: tc.batchSize}
		event := CommittedEnvelope{MessageID: 10, MessageSeq: 1, ChannelID: "g-" + tc.prefix, ChannelType: 2}
		_, err := dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, event, makeRecipients(tc.prefix, tc.count), ports)
		if err != nil {
			t.Fatalf("%s dispatch err = %v", tc.prefix, err)
		}
		total := 0
		for i, plan := range enq.plans {
			if cap(plan.Targets) != len(plan.Targets) {
				t.Fatalf("%s plan[%d] Targets cap=%d != len=%d (not isolated)", tc.prefix, i, cap(plan.Targets), len(plan.Targets))
			}
			for _, tb := range plan.Targets {
				if cap(tb.Recipients) != len(tb.Recipients) {
					t.Fatalf("%s plan[%d] Recipients cap=%d != len=%d", tc.prefix, i, cap(tb.Recipients), len(tb.Recipients))
				}
				total += len(tb.Recipients)
			}
		}
		if total != tc.count {
			t.Fatalf("%s delivered total = %d, want %d", tc.prefix, total, tc.count)
		}
		// Appending to plan[0].Targets must never mutate plan[1].Targets!
		if len(enq.plans) >= 2 {
			origFirst := enq.plans[1].Targets[0].Target
			_ = append(enq.plans[0].Targets, onlinedelivery.RecipientTargetBatch{Target: RecipientAuthorityTarget{HashSlot: 999}})
			if enq.plans[1].Targets[0].Target != origFirst {
				t.Fatalf("%s append to plan[0].Targets clobbered plan[1].Targets", tc.prefix)
			}
		}
	}
	if resolver.allocCalls.Load() != 0 {
		t.Fatalf("expected all resolutions to use Into path, got allocCalls=%d", resolver.allocCalls.Load())
	}
}

func TestCommitEffectRunIntoSingleEventZeroAlloc(t *testing.T) {
	event := CommittedEnvelope{MessageID: 1, MessageSeq: 1, ChannelID: "room", ChannelType: 2, Payload: []byte("payload")}
	effect := commitEffect{events: []committedPostCommit{{envelope: event}}}
	// Warm pool once.
	warm := effect.run(context.Background(), commitPorts{})
	if len(warm.items) != 1 || len(warm.failures) != 0 || warm.items[0].checkpointSeq != 1 {
		t.Fatalf("unexpected completion: len=%d failures=%d", len(warm.items), len(warm.failures))
	}
	warm.release()
	if raceEnabled {
		return
	}
	allocs := testing.AllocsPerRun(200, func() {
		done := effect.run(context.Background(), commitPorts{})
		if len(done.items) != 1 || len(done.failures) != 0 || done.items[0].checkpointSeq != 1 {
			t.Fatalf("unexpected completion len=%d", len(done.items))
		}
		done.release()
	})
	if allocs != 0 {
		t.Fatalf("commitEffect.run pooled allocs/op = %.1f, want 0", allocs)
	}
}

func BenchmarkRecipientDispatchHotPaths(b *testing.B) {
	resolver := &intoAuthorityResolverForOptTest{
		resolve: func(uid string) (RecipientAuthorityTarget, error) {
			hs := uint16(hashString64(uid) % 256)
			return RecipientAuthorityTarget{
				HashSlot: hs, SlotID: uint32(hs%10 + 1), LeaderNodeID: uint64(hs%3 + 1),
				LeaderTerm: 1, ConfigEpoch: 1, RouteRevision: 1,
			}, nil
		},
	}
	enqueuer := &benchmarkCountingDeliveryEnqueuer{}
	ports := commitPorts{
		recipientAuthorityResolver: resolver,
		deliveryEnqueuer:           enqueuer,
		recipientBatchSize:         512,
	}

	b.Run("person-2", func(b *testing.B) {
		event := CommittedEnvelope{MessageID: 1, MessageSeq: 1, ChannelID: "u1@u2", ChannelType: channelTypePerson}
		target := benchmarkAuthorityTarget(event.ChannelID)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := dispatchCommittedRecipientsForTarget(context.Background(), target, event, subscriberCache{}, ports); err != nil {
				b.Fatal(err)
			}
		}
	})

	for _, count := range []int{64, 512, 1024} {
		recips := make([]Recipient, count)
		for i := range recips {
			recips[i].UID = "u-" + strconv.Itoa(i)
		}
		event := CommittedEnvelope{MessageID: 1, MessageSeq: 1, ChannelID: "g-bench", ChannelType: 2}
		b.Run("group-"+strconv.Itoa(count), func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, event, recips, ports); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
