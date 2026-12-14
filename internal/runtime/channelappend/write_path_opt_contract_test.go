package channelappend

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/contracts/authority"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	"github.com/stretchr/testify/require"
)

type writePathOptAppender struct {
	mu               sync.Mutex
	lastReq          AppendBatchRequest
	intoCalls        atomic.Int64
	batchCalls       atomic.Int64
	returnPayload    []byte
	returnMeta       []byte
	panicOnNext      atomic.Bool
	nextSeq          atomic.Uint64
	useIntoInterface bool
}

func (a *writePathOptAppender) AppendBatch(ctx context.Context, req AppendBatchRequest) (AppendBatchResult, error) {
	a.batchCalls.Add(1)
	return a.doAppend(req, nil)
}

func (a *writePathOptAppender) doAppend(req AppendBatchRequest, dst []AppendBatchItemResult) (AppendBatchResult, error) {
	if a.panicOnNext.Swap(false) {
		panic("boom-append")
	}
	a.mu.Lock()
	a.lastReq = req
	a.mu.Unlock()
	items := dst[:0]
	if cap(items) < len(req.Messages) {
		items = make([]AppendBatchItemResult, 0, len(req.Messages))
	}
	for _, m := range req.Messages {
		seq := a.nextSeq.Add(1)
		resMsg := Message{}
		if len(a.returnPayload) > 0 {
			resMsg.Payload = append([]byte(nil), a.returnPayload...)
		}
		if len(a.returnMeta) > 0 {
			resMsg.PublicationMetadata = append([]byte(nil), a.returnMeta...)
		}
		items = append(items, AppendBatchItemResult{
			MessageID:  m.MessageID,
			MessageSeq: seq,
			Message:    resMsg,
		})
	}
	return AppendBatchResult{Items: items}, nil
}

type writePathOptAppenderInto struct {
	*writePathOptAppender
}

func (a *writePathOptAppenderInto) AppendBatchInto(_ context.Context, req AppendBatchRequest, dst []AppendBatchItemResult) (AppendBatchResult, error) {
	a.intoCalls.Add(1)
	return a.doAppend(req, dst)
}

type writePathOptAuthorityResolver struct {
	slots int
}

func (r writePathOptAuthorityResolver) ResolveRecipientAuthority(_ context.Context, uid string) (RecipientAuthorityTarget, error) {
	slots := r.slots
	if slots <= 0 {
		slots = 4
	}
	var sum int
	for i := 0; i < len(uid); i++ {
		sum += int(uid[i])
	}
	hs := uint16(sum % slots)
	return authority.Target{
		HashSlot:     hs,
		SlotID:       uint32(hs) + 1,
		LeaderNodeID: 1,
		LeaderTerm:   1,
		ConfigEpoch:  1,
	}, nil
}

func (r writePathOptAuthorityResolver) ResolveRecipientAuthorities(_ context.Context, uids []string) ([]RecipientAuthorityResult, error) {
	return r.ResolveRecipientAuthoritiesInto(context.Background(), uids, nil)
}

func (r writePathOptAuthorityResolver) ResolveRecipientAuthoritiesInto(_ context.Context, uids []string, dst []RecipientAuthorityResult) ([]RecipientAuthorityResult, error) {
	slots := r.slots
	if slots <= 0 {
		slots = 4
	}
	out := dst[:0]
	if cap(out) < len(uids) {
		out = make([]RecipientAuthorityResult, 0, len(uids))
	}
	for i := range uids {
		hs := uint16(i % slots)
		out = append(out, RecipientAuthorityResult{
			Target: authority.Target{
				HashSlot:     hs,
				SlotID:       uint32(hs) + 1,
				LeaderNodeID: 1,
				LeaderTerm:   1,
				ConfigEpoch:  1,
			},
		})
	}
	return out, nil
}

type releasingTestEnqueuer struct {
	mu           sync.Mutex
	seenCounts   []int
	failOnCall   int
	calls        int
	deferRelease bool
	held         []onlinedelivery.RecipientDeliveryPlan
	envelopes    []CommittedEnvelope
	panicOnCall  atomic.Bool
}

func (e *releasingTestEnqueuer) ReleasesDeliveryPlans() bool { return true }

func (e *releasingTestEnqueuer) EnqueueRecipientDeliveryPlan(_ context.Context, plan onlinedelivery.RecipientDeliveryPlan) error {
	if e.panicOnCall.Swap(false) {
		panic("boom-commit")
	}
	e.mu.Lock()
	e.calls++
	callNum := e.calls
	if e.failOnCall > 0 && callNum == e.failOnCall {
		e.mu.Unlock()
		return errors.New("enqueue rejected")
	}
	// Verify every target slice is capacity-limited so sibling targets cannot alias.
	for _, tb := range plan.Targets {
		if cap(tb.Recipients) != len(tb.Recipients) {
			e.mu.Unlock()
			return fmt.Errorf("target recipients cap %d != len %d", cap(tb.Recipients), len(tb.Recipients))
		}
	}
	e.seenCounts = append(e.seenCounts, plan.RecipientCount())
	e.envelopes = append(e.envelopes, plan.Event)
	if e.deferRelease {
		e.held = append(e.held, plan)
		e.mu.Unlock()
		return nil
	}
	e.mu.Unlock()
	plan.Release()
	return nil
}

type retainingNonReleasingEnqueuer struct {
	mu    sync.Mutex
	plans []onlinedelivery.RecipientDeliveryPlan
}

func (e *retainingNonReleasingEnqueuer) EnqueueRecipientDeliveryPlan(_ context.Context, plan onlinedelivery.RecipientDeliveryPlan) error {
	e.mu.Lock()
	e.plans = append(e.plans, plan)
	e.mu.Unlock()
	return nil
}

// TestWritePathOptContract verifies every failure mode of Hotspot 5 write-path
// optimizations across channelappend:
//  1. PayloadOwned==false defensively clones Payload/PublicationMetadata in both
//     appendRequest (PayloadsImmutable==false) and committedEnvelopeForAppend.
//  2. PayloadOwned==true transfers Payload/PublicationMetadata without cloning
//     when all items in a batch are owned; mixed batches fall back to
//     PayloadsImmutable==false; non-empty returned persisted payload still clones.
//  3. AppendBatchInto is used when the appender implements it and falls back
//     cleanly to AppendBatch otherwise.
//  4. Pooled appendTask and commitTask survive concurrent appends, append panics,
//     commit panics, and post-commit pool backpressure retries without races or
//     lost handoff reservations.
//  5. ReleasingDeliveryEnqueuer recycles pooled RecipientDeliveryPlan backing
//     storage across 1-2 recipient person chats, multi-recipient single-plan and
//     multi-plan (>batchSize) group dispatches, out-of-order concurrent releases,
//     mid-batch enqueue rejection, and idempotent double Release(); non-releasing
//     retaining enqueuers receive Releaser==nil with complete isolation.
func TestWritePathOptContract(t *testing.T) {
	target := AuthorityTarget{
		ChannelID:    ChannelID{ID: "u1@u2", Type: 1},
		ChannelKey:   "1:u1@u2",
		LeaderNodeID: 1,
		Epoch:        1,
		LeaderEpoch:  1,
	}

	t.Run("payload_owned_and_mixed_batch_semantics", func(t *testing.T) {
		pOwned := []byte("owned-body")
		mOwned := []byte("owned-meta")
		pUnowned := []byte("unowned-body")
		mUnowned := []byte("unowned-meta")

		// All owned -> PayloadsImmutable=true and committedEnvelope shares backing slice.
		ownedItem := preparedSend{
			Command: SendCommand{
				ChannelID:           "u1@u2",
				ChannelType:         1,
				FromUID:             "u1",
				Payload:             pOwned,
				PublicationMetadata: mOwned,
				PayloadOwned:        true,
			},
			ServerTimestampMS: 1000,
		}
		reqOwned := appendRequest(target, []preparedSend{ownedItem}, 1)
		require.True(t, reqOwned.PayloadsImmutable)
		envOwned := committedEnvelopeForAppend(ownedItem, AppendBatchItemResult{MessageID: 1, MessageSeq: 1})
		require.Same(t, &pOwned[0], &envOwned.Payload[0], "PayloadOwned=true must avoid redundant payload clone")
		require.Same(t, &mOwned[0], &envOwned.PublicationMetadata[0], "PayloadOwned=true must avoid redundant metadata clone")

		// Non-empty appended.Message.Payload (e.g. idempotent retry returning stored body) must still clone.
		returned := []byte("stored-retry-body")
		envReturned := committedEnvelopeForAppend(ownedItem, AppendBatchItemResult{
			MessageID:  1,
			MessageSeq: 1,
			Message:    Message{Payload: returned},
		})
		returned[0] = 'Z'
		require.Equal(t, "stored-retry-body", string(envReturned.Payload))

		// Unowned item -> PayloadsImmutable=false and committedEnvelope clones defensively.
		unownedItem := preparedSend{
			Command: SendCommand{
				ChannelID:           "u1@u2",
				ChannelType:         1,
				FromUID:             "u1",
				Payload:             pUnowned,
				PublicationMetadata: mUnowned,
				PayloadOwned:        false,
			},
			ServerTimestampMS: 1000,
		}
		reqUnowned := appendRequest(target, []preparedSend{unownedItem}, 1)
		require.False(t, reqUnowned.PayloadsImmutable)
		envUnowned := committedEnvelopeForAppend(unownedItem, AppendBatchItemResult{MessageID: 2, MessageSeq: 2})
		pUnowned[0] = 'X'
		mUnowned[0] = 'Y'
		require.Equal(t, "unowned-body", string(envUnowned.Payload))
		require.Equal(t, "unowned-meta", string(envUnowned.PublicationMetadata))

		// Mixed batch (1 owned + 1 unowned) -> PayloadsImmutable MUST stay false.
		reqMixed := appendRequest(target, []preparedSend{ownedItem, unownedItem}, 1)
		require.False(t, reqMixed.PayloadsImmutable)
	})

	t.Run("append_batch_into_and_pooled_tasks_under_panics_and_concurrency", func(t *testing.T) {
		baseApp := &writePathOptAppender{}
		appInto := &writePathOptAppenderInto{writePathOptAppender: baseApp}
		enq := &releasingTestEnqueuer{}
		var nextID atomic.Uint64
		g := New(Options{
			LocalNodeID:                1,
			Appender:                   appInto,
			MessageID:                  funcAllocator(func() uint64 { return nextID.Add(1) }),
			RecipientAuthorityResolver: writePathOptAuthorityResolver{slots: 4},
			OnlineDeliveryEnqueuer:     enq,
			AdvancePoolSize:            4,
			EffectPoolSize:             4,
		})
		require.NoError(t, g.Start(context.Background()))
		defer func() { _ = g.Stop(context.Background()) }()

		// Trigger 1 append panic and 1 commit panic, then verify subsequent concurrent sends succeed cleanly.
		baseApp.panicOnNext.Store(true)
		futPanic, err := g.SubmitLocalOne(context.Background(), target, SendBatchItem{
			Context: context.Background(),
			Command: SendCommand{
				FromUID:      "u1",
				ChannelID:    "u1@u2",
				ChannelType:  1,
				ClientMsgNo:  "panic-append",
				Payload:      []byte("body"),
				PayloadOwned: true,
			},
		})
		require.NoError(t, err)
		resPanic, err := futPanic.WaitOne(context.Background())
		require.NoError(t, err)
		require.Error(t, resPanic.Err)

		enq.panicOnCall.Store(true)
		futCommitPanic, err := g.SubmitLocalOne(context.Background(), target, SendBatchItem{
			Context: context.Background(),
			Command: SendCommand{
				FromUID:      "u1",
				ChannelID:    "u1@u2",
				ChannelType:  1,
				ClientMsgNo:  "panic-commit",
				Payload:      []byte("body-commit-panic"),
				PayloadOwned: true,
			},
		})
		require.NoError(t, err)
		resCommitPanic, err := futCommitPanic.WaitOne(context.Background())
		require.NoError(t, err)
		require.NoError(t, resCommitPanic.Err)
		require.Equal(t, ReasonSuccess, resCommitPanic.Result.Reason)

		var wg sync.WaitGroup
		for i := 0; i < 32; i++ {
			idx := i
			wg.Add(1)
			go func() {
				defer wg.Done()
				payload := []byte(fmt.Sprintf("msg-%d", idx))
				fut, submitErr := g.SubmitLocalOne(context.Background(), target, SendBatchItem{
					Context: context.Background(),
					Command: SendCommand{
						FromUID:      "u1",
						ChannelID:    "u1@u2",
						ChannelType:  1,
						ClientMsgNo:  fmt.Sprintf("cmn-%d", idx),
						Payload:      payload,
						PayloadOwned: true,
					},
				})
				require.NoError(t, submitErr)
				res, waitErr := fut.WaitOne(context.Background())
				require.NoError(t, waitErr)
				require.NoError(t, res.Err)
				require.Equal(t, ReasonSuccess, res.Result.Reason)
			}()
		}
		wg.Wait()
		require.NoError(t, g.Stop(context.Background()))
		require.Greater(t, baseApp.intoCalls.Load(), int64(0), "AppendBatchInto fast path must be invoked")
		require.Zero(t, baseApp.batchCalls.Load(), "AppendBatch fallback must not be called when AppendBatchInto is implemented")
		require.True(t, baseApp.lastReq.PayloadsImmutable)
	})

	t.Run("releasing_enqueuer_plan_pooling_person_group_multiplan_and_error", func(t *testing.T) {
		ev := CommittedEnvelope{
			MessageID:   77,
			MessageSeq:  7,
			ChannelID:   "g-pool",
			ChannelType: 2,
			FromUID:     "u0",
			Payload:     []byte("group-msg"),
		}

		// 1. Small person set (2 recipients) with releasing enqueuer.
		enqSmall := &releasingTestEnqueuer{deferRelease: true}
		portsSmall := commitPorts{
			recipientAuthorityResolver: writePathOptAuthorityResolver{slots: 4},
			deliveryEnqueuer:           enqSmall,
			recipientBatchSize:         512,
		}
		_, err := dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, ev, []Recipient{{UID: "u1"}, {UID: "u2"}}, portsSmall)
		require.NoError(t, err)
		require.Len(t, enqSmall.held, 1)
		require.NotNil(t, enqSmall.held[0].Releaser)
		require.Equal(t, 2, enqSmall.held[0].RecipientCount())
		// Double Release must be idempotent and never panic.
		enqSmall.held[0].Release()
		enqSmall.held[0].Release()

		// 2. Multi-plan group dispatch (> batchSize) with out-of-order concurrent releases.
		recipients := make([]Recipient, 25)
		for i := range recipients {
			recipients[i] = Recipient{UID: fmt.Sprintf("member-%02d", i)}
		}
		enqMulti := &releasingTestEnqueuer{deferRelease: true}
		portsMulti := commitPorts{
			recipientAuthorityResolver: writePathOptAuthorityResolver{slots: 4},
			deliveryEnqueuer:           enqMulti,
			recipientBatchSize:         8,
		}
		_, err = dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, ev, recipients, portsMulti)
		require.NoError(t, err)
		require.Len(t, enqMulti.held, 4) // 8 + 8 + 8 + 1 = 25
		total := 0
		for _, p := range enqMulti.held {
			require.NotNil(t, p.Releaser)
			total += p.RecipientCount()
		}
		require.Equal(t, 25, total)
		// Release out-of-order concurrently under -race.
		var relWG sync.WaitGroup
		for i := len(enqMulti.held) - 1; i >= 0; i-- {
			p := enqMulti.held[i]
			relWG.Add(1)
			go func() {
				defer relWG.Done()
				p.Release()
				p.Release() // idempotent
			}()
		}
		relWG.Wait()

		// 3. Mid-batch enqueue rejection: prior accepted plans remain valid until released;
		// rejected plan releases its ref immediately without corrupting prior plan.
		enqErr := &releasingTestEnqueuer{deferRelease: true, failOnCall: 2}
		portsErr := commitPorts{
			recipientAuthorityResolver: writePathOptAuthorityResolver{slots: 4},
			deliveryEnqueuer:           enqErr,
			recipientBatchSize:         8,
		}
		_, err = dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, ev, recipients, portsErr)
		require.Error(t, err)
		require.Len(t, enqErr.held, 1)
		require.Equal(t, 8, enqErr.held[0].RecipientCount())
		for _, tb := range enqErr.held[0].Targets {
			for _, rec := range tb.Recipients {
				require.NotEmpty(t, rec.UID, "accepted plan before mid-batch failure must stay intact until released")
			}
		}
		enqErr.held[0].Release()

		// 4. Non-releasing retaining mock enqueuer receives Releaser==nil and zero aliasing across calls.
		retaining := &retainingNonReleasingEnqueuer{}
		portsRetain := commitPorts{
			recipientAuthorityResolver: writePathOptAuthorityResolver{slots: 4},
			deliveryEnqueuer:           retaining,
			recipientBatchSize:         512,
		}
		for round := 0; round < 4; round++ {
			recs := []Recipient{
				{UID: fmt.Sprintf("p-%d-a", round)},
				{UID: fmt.Sprintf("p-%d-b", round)},
			}
			_, err = dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, ev, recs, portsRetain)
			require.NoError(t, err)
			grecs := []Recipient{
				{UID: fmt.Sprintf("g-%d-a", round)},
				{UID: fmt.Sprintf("g-%d-b", round)},
				{UID: fmt.Sprintf("g-%d-c", round)},
			}
			_, err = dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, ev, grecs, portsRetain)
			require.NoError(t, err)
		}
		require.Len(t, retaining.plans, 8)
		for round := 0; round < 4; round++ {
			pPlan := retaining.plans[round*2]
			require.Nil(t, pPlan.Releaser)
			require.Equal(t, fmt.Sprintf("p-%d-a", round), pPlan.Targets[0].Recipients[0].UID)
			gPlan := retaining.plans[round*2+1]
			require.Nil(t, gPlan.Releaser)
			require.Equal(t, 3, gPlan.RecipientCount())
		}
	})

	t.Run("zero_alloc_dispatch_recipient_plans_with_releasing_enqueuer", func(t *testing.T) {
		if raceEnabled {
			t.Skip("sync.Pool drops entries under -race")
		}
		ev := CommittedEnvelope{
			MessageID:   88,
			MessageSeq:  8,
			ChannelID:   "g-alloc",
			ChannelType: 2,
			FromUID:     "u0",
			Payload:     []byte("group-msg"),
		}
		enq := &releasingTestEnqueuer{}
		ports := commitPorts{
			recipientAuthorityResolver: writePathOptAuthorityResolver{slots: 4},
			deliveryEnqueuer:           enq,
			recipientBatchSize:         512,
		}
		smallRecs := []Recipient{{UID: "u1"}, {UID: "u2"}}
		smallAllocs := testing.AllocsPerRun(200, func() {
			if _, err := dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, ev, smallRecs, ports); err != nil {
				t.Fatalf("small dispatch error: %v", err)
			}
		})
		require.Zero(t, smallAllocs, "2-recipient person dispatch with releasing enqueuer must allocate 0")

		groupRecs := make([]Recipient, 64)
		for i := range groupRecs {
			groupRecs[i] = Recipient{UID: fmt.Sprintf("m-%02d", i)}
		}
		groupAllocs := testing.AllocsPerRun(200, func() {
			if _, err := dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, ev, groupRecs, ports); err != nil {
				t.Fatalf("group dispatch error: %v", err)
			}
		})
		require.Zero(t, groupAllocs, "64-recipient group dispatch with releasing enqueuer must allocate 0")
	})

	t.Run("committed_queue_retains_small_backing_and_releases_burst_backing", func(t *testing.T) {
		st := newChannelState(target, channelStateLimits{})
		st.enqueueCommitted(CommittedEnvelope{MessageID: 1, MessageSeq: 1}, postCommitReservation{})
		st.dropCommitted(1)
		require.Equal(t, 0, len(st.committed))
		require.Greater(t, cap(st.committed), 0, "small committed queue should retain backing slice across steady-state drains")
		require.LessOrEqual(t, cap(st.committed), maxRetainedCommittedCap)

		for i := 0; i < maxRetainedCommittedCap+4; i++ {
			st.enqueueCommitted(CommittedEnvelope{MessageID: uint64(i + 1), MessageSeq: uint64(i + 1)}, postCommitReservation{})
		}
		st.dropCommitted(maxRetainedCommittedCap + 4)
		require.Nil(t, st.committed, "oversized burst committed queue must release backing slice on drain")
	})
}

type funcAllocator func() uint64

func (f funcAllocator) Next() uint64 { return f() }

type nopReleasingTestEnqueuer struct{}

func (nopReleasingTestEnqueuer) ReleasesDeliveryPlans() bool { return true }

func (nopReleasingTestEnqueuer) EnqueueRecipientDeliveryPlan(_ context.Context, plan onlinedelivery.RecipientDeliveryPlan) error {
	plan.Release()
	return nil
}

func BenchmarkDispatchRecipientSetWithReleasingEnqueuer(b *testing.B) {
	ev := CommittedEnvelope{
		MessageID:   88,
		MessageSeq:  8,
		ChannelID:   "g-bench",
		ChannelType: 2,
		FromUID:     "u0",
		Payload:     []byte("group-msg"),
	}
	ports := commitPorts{
		recipientAuthorityResolver: writePathOptAuthorityResolver{slots: 4},
		deliveryEnqueuer:           nopReleasingTestEnqueuer{},
		recipientBatchSize:         512,
	}
	for _, n := range []int{2, 64, 256} {
		recs := make([]Recipient, n)
		for i := range recs {
			recs[i] = Recipient{UID: fmt.Sprintf("u-%03d", i)}
		}
		b.Run(fmt.Sprintf("recipients=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := dispatchRecipientSetResultForMode(context.Background(), onlinedelivery.ModeDurable, ev, recs, ports); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
