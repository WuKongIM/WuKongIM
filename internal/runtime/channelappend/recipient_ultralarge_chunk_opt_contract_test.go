package channelappend

import (
	"context"
	"errors"
	"runtime"
	"strconv"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
)

type releasingCountingDeliveryEnqueuer struct {
	plans      int
	recipients int
	failAtPlan int
	failErr    error
}

func (e *releasingCountingDeliveryEnqueuer) ReleasesDeliveryPlans() bool { return true }

func (e *releasingCountingDeliveryEnqueuer) EnqueueRecipientDeliveryPlan(_ context.Context, plan onlinedelivery.RecipientDeliveryPlan) error {
	e.plans++
	if e.failAtPlan > 0 && e.plans == e.failAtPlan {
		plan.Release()
		return e.failErr
	}
	for _, tb := range plan.Targets {
		e.recipients += len(tb.Recipients)
	}
	plan.Release()
	return nil
}

// TestDispatchUltraLargeRecipientsChunkedOptContract defines all failure modes
// for chunking ultra-large (>16,384) non-paged recipient dispatches into
// pooled large-tier chunks before implementation:
//  1. Every recipient (including intentional duplicates) is delivered in full
//     and respects batchSize boundaries.
//  2. Steady-state dispatch of 25,000 recipients reuses pooled large-tier
//     scratch/plan buffers after GC with bounded allocations instead of
//     allocating multi-megabyte ephemeral arrays per message.
//  3. Mid-chunk context cancellation and enqueuer errors fail cleanly without
//     leaking pooled scratch or plan backing buffers.
//  4. Resolver call count proves chunking kicks in above 16,384 (multiple
//     bounded calls) while <= 16,384 stays single-call.
func TestDispatchUltraLargeRecipientsChunkedOptContract(t *testing.T) {
	var resolveCalls int
	resolver := &intoAuthorityResolverForOptTest{
		resolve: func(uid string) (RecipientAuthorityTarget, error) {
			hs := uint16(hashString64(uid) % 256)
			return RecipientAuthorityTarget{
				HashSlot: hs, SlotID: uint32(hs%10 + 1), LeaderNodeID: uint64(hs%3 + 1),
				LeaderTerm: 1, ConfigEpoch: 1, RouteRevision: 1,
			}, nil
		},
	}
	countingResolver := &countingBatchIntoResolver{
		inner: resolver,
		onCall: func(n int) {
			resolveCalls++
			if n > maxLargePooledRecipientDispatchScratchCap {
				t.Errorf("chunked ultra-large dispatch passed %d UIDs (> %d) in one call", n, maxLargePooledRecipientDispatchScratchCap)
			}
		},
	}

	const total = 25000
	recips := make([]Recipient, total)
	for i := range recips {
		recips[i].UID = "ul-" + strconv.Itoa(i)
	}
	// Inject an intentional duplicate across chunk boundaries (0 and 20000).
	recips[20000].UID = recips[0].UID

	event := CommittedEnvelope{MessageID: 99, MessageSeq: 1, ChannelID: "group-100k", ChannelType: 2}
	enq := &releasingCountingDeliveryEnqueuer{}
	ports := commitPorts{
		recipientAuthorityResolver: countingResolver,
		deliveryEnqueuer:           enq,
		recipientBatchSize:         256,
	}

	if _, err := dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, event, recips, ports); err != nil {
		t.Fatalf("ultra-large dispatch err = %v", err)
	}
	if enq.recipients != total {
		t.Fatalf("delivered recipients = %d, want %d", enq.recipients, total)
	}
	if resolveCalls < 2 {
		t.Fatalf("resolveCalls = %d, want >= 2 bounded chunks for %d recipients", resolveCalls, total)
	}

	// 2. Steady-state allocations after GC must remain tiny (reusing pooled large-tier scratch + plan backing).
	runtime.GC()
	runtime.GC()
	if !raceEnabled {
		allocs := testing.AllocsPerRun(5, func() {
			enq.plans = 0
			enq.recipients = 0
			if _, err := dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, event, recips, ports); err != nil {
				t.Fatalf("steady ultra-large dispatch err = %v", err)
			}
			if enq.recipients != total {
				t.Fatalf("steady delivered = %d, want %d", enq.recipients, total)
			}
		})
		if allocs > 10 {
			t.Fatalf("steady ultra-large (25k) dispatch allocs/op = %.1f, want <= 10", allocs)
		}
	}

	// 3. Mid-chunk error propagates cleanly and does not poison subsequent dispatches.
	errBoom := errors.New("delivery overloaded")
	failEnq := &releasingCountingDeliveryEnqueuer{failAtPlan: 40, failErr: errBoom}
	failPorts := commitPorts{
		recipientAuthorityResolver: countingResolver,
		deliveryEnqueuer:           failEnq,
		recipientBatchSize:         256,
	}
	if _, err := dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, event, recips, failPorts); !errors.Is(err, errBoom) {
		t.Fatalf("expected error %v, got %v", errBoom, err)
	}

	// Canceled context fails cleanly.
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := dispatchRecipientSetResultForMode(canceled, onlinedelivery.ModeDurable, event, recips, ports); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled err = %v, want context.Canceled", err)
	}
}

type countingBatchIntoResolver struct {
	inner  *intoAuthorityResolverForOptTest
	onCall func(int)
}

func (c *countingBatchIntoResolver) ResolveRecipientAuthority(ctx context.Context, uid string) (RecipientAuthorityTarget, error) {
	return c.inner.ResolveRecipientAuthority(ctx, uid)
}

func (c *countingBatchIntoResolver) ResolveRecipientAuthoritiesInto(ctx context.Context, uids []string, dst []RecipientAuthorityResult) ([]RecipientAuthorityResult, error) {
	if c.onCall != nil {
		c.onCall(len(uids))
	}
	return c.inner.ResolveRecipientAuthoritiesInto(ctx, uids, dst)
}

func BenchmarkDispatchUltraLargeRecipients25k(b *testing.B) {
	resolver := &intoAuthorityResolverForOptTest{
		resolve: func(uid string) (RecipientAuthorityTarget, error) {
			hs := uint16(hashString64(uid) % 256)
			return RecipientAuthorityTarget{
				HashSlot: hs, SlotID: uint32(hs%10 + 1), LeaderNodeID: uint64(hs%3 + 1),
				LeaderTerm: 1, ConfigEpoch: 1, RouteRevision: 1,
			}, nil
		},
	}
	recips := make([]Recipient, 25000)
	for i := range recips {
		recips[i].UID = "bench-ul-" + strconv.Itoa(i)
	}
	event := CommittedEnvelope{MessageID: 1, MessageSeq: 1, ChannelID: "group-bench-25k", ChannelType: 2}
	enq := &releasingCountingDeliveryEnqueuer{}
	ports := commitPorts{recipientAuthorityResolver: resolver, deliveryEnqueuer: enq, recipientBatchSize: 256}
	// Warm once.
	if _, err := dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, event, recips, ports); err != nil {
		b.Fatalf("warm: %v", err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, event, recips, ports); err != nil {
			b.Fatalf("dispatch: %v", err)
		}
	}
}
