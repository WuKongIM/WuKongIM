package channelappend

import (
	"context"
	"errors"
	"runtime"
	"strconv"
	"sync"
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

func TestLargeRecipientScratchFreelistSurvivesGCAndBoundsOversized(t *testing.T) {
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

	// Failure mode 1: 8192-member GroupLarge scratch must survive GC cycles
	// without re-allocating scratch slices or seen map (only recipientStorage + allTargets).
	recips8k := makeRecipients("g8k-", 8192)
	event := CommittedEnvelope{MessageID: 1, MessageSeq: 1, ChannelID: "group-8k", ChannelType: 2}
	enq := &benchmarkCountingDeliveryEnqueuer{}
	ports := commitPorts{recipientAuthorityResolver: resolver, deliveryEnqueuer: enq, recipientBatchSize: 512}
	if _, err := dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, event, recips8k, ports); err != nil {
		t.Fatalf("warmup 8192 dispatch err = %v", err)
	}
	// Force two full GCs to wipe any sync.Pool entries; bounded large freelist must survive.
	runtime.GC()
	runtime.GC()
	if !raceEnabled {
		allocs := testing.AllocsPerRun(20, func() {
			if _, err := dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, event, recips8k, ports); err != nil {
				t.Fatalf("8192 dispatch err = %v", err)
			}
		})
		if allocs > 2 {
			t.Fatalf("group-8192 dispatch allocs/op after GC = %.1f, want <= 2 (large scratch evicted on release or GC)", allocs)
		}
	}

	// Failure mode 2: stale seen/slices in large freelist must never bleed into a subsequent group.
	recipsTrimDup := makeRecipients("dup-", 6000)
	recipsTrimDup[0].UID = " dup-0 "
	recipsTrimDup[1].UID = "dup-0"
	capEnq1 := &capturingDeliveryEnqueuerForOptTest{}
	ports1 := commitPorts{recipientAuthorityResolver: resolver, deliveryEnqueuer: capEnq1, recipientBatchSize: 512}
	if _, err := dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, event, recipsTrimDup, ports1); err != nil {
		t.Fatalf("dup-6000 dispatch err = %v", err)
	}
	recipsFresh := makeRecipients("fresh-", 6000)
	capEnq2 := &capturingDeliveryEnqueuerForOptTest{}
	ports2 := commitPorts{recipientAuthorityResolver: resolver, deliveryEnqueuer: capEnq2, recipientBatchSize: 512}
	if _, err := dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, event, recipsFresh, ports2); err != nil {
		t.Fatalf("fresh-6000 dispatch err = %v", err)
	}
	delivered := 0
	for _, plan := range capEnq2.plans {
		for _, tb := range plan.Targets {
			for _, r := range tb.Recipients {
				if len(r.UID) < 6 || r.UID[:6] != "fresh-" {
					t.Fatalf("stale UID leaked across large scratch reuse: %q", r.UID)
				}
				delivered++
			}
		}
	}
	if delivered != 6000 {
		t.Fatalf("fresh-6000 delivered = %d, want 6000", delivered)
	}

	// Failure mode 3: oversized (>16384) recipient set must succeed without pinning
	// oversized slices into the large freelist.
	recipsOversized := makeRecipients("over-", 17000)
	capEnqOver := &capturingDeliveryEnqueuerForOptTest{}
	portsOver := commitPorts{recipientAuthorityResolver: resolver, deliveryEnqueuer: capEnqOver, recipientBatchSize: 512}
	if _, err := dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, event, recipsOversized, portsOver); err != nil {
		t.Fatalf("oversized-17000 dispatch err = %v", err)
	}
	overTotal := 0
	for _, plan := range capEnqOver.plans {
		for _, tb := range plan.Targets {
			overTotal += len(tb.Recipients)
		}
	}
	if overTotal != 17000 {
		t.Fatalf("oversized-17000 delivered = %d, want 17000", overTotal)
	}

	// Failure mode 4: concurrent burst exceeding freelist slot count must be race-free.
	var wg sync.WaitGroup
	for g := 0; g < 12; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			localRecips := makeRecipients("c-"+strconv.Itoa(id)+"-", 5000)
			localEnq := &benchmarkCountingDeliveryEnqueuer{}
			localPorts := commitPorts{recipientAuthorityResolver: resolver, deliveryEnqueuer: localEnq, recipientBatchSize: 512}
			for iter := 0; iter < 3; iter++ {
				if _, err := dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, event, localRecips, localPorts); err != nil {
					t.Errorf("concurrent 5000 dispatch err = %v", err)
					return
				}
			}
			if got, want := localEnq.recipients.Load(), uint64(15000); got != want {
				t.Errorf("concurrent 5000 recipients = %d, want %d", got, want)
			}
		}(g)
	}
	wg.Wait()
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

	for _, count := range []int{64, 512, 1024, 8192} {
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
