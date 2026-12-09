package channelappend

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/contracts/authority"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
)

type fakeAgentGroupStateReader struct {
	mu    sync.Mutex
	state metadb.AgentGroupState
	calls int
}

func (r *fakeAgentGroupStateReader) GetAgentGroupStateAuthoritative(_ context.Context, _ string, _ int64) (metadb.AgentGroupState, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	return r.state, nil
}

type fakeAgentGroupTailReader struct {
	records []AgentGroupTailRecord
	calls   int
}

func (r *fakeAgentGroupTailReader) ReadAgentGroupCommittedTail(_ context.Context, _ ChannelID, beforeSeq uint64, limit int) ([]AgentGroupTailRecord, error) {
	r.calls++
	out := make([]AgentGroupTailRecord, 0, limit)
	for _, rec := range r.records {
		if beforeSeq > 0 && rec.MessageSeq > beforeSeq {
			continue
		}
		out = append(out, rec)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

type fakeSystemChecker map[string]bool

func (c fakeSystemChecker) IsSystemUID(uid string) bool { return c[uid] }

type recordingLoopAlertObserver struct {
	alerts []AgentLoopLimitAlert
}

func (o *recordingLoopAlertObserver) ObserveAgentLoopLimitAlert(_ context.Context, alert AgentLoopLimitAlert) {
	o.alerts = append(o.alerts, alert)
}

type staticClock struct {
	now time.Time
}

func (c *staticClock) Now() time.Time { return c.now }

type capturingAppender struct {
	mu       sync.Mutex
	requests []AppendBatchRequest
	failItem int // -1 means succeed all
}

func (a *capturingAppender) AppendBatch(_ context.Context, req AppendBatchRequest) (AppendBatchResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.requests = append(a.requests, req.Clone())
	items := make([]AppendBatchItemResult, len(req.Messages))
	for i, msg := range req.Messages {
		if a.failItem == i {
			items[i] = AppendBatchItemResult{Err: ErrAppendFailed}
			continue
		}
		items[i] = AppendBatchItemResult{
			MessageID:  msg.MessageID,
			MessageSeq: uint64(i + 1),
		}
	}
	return AppendBatchResult{Items: items}, nil
}

func TestAgentGroupEmptyPayloadRejectedAndDefaultRoutingFingerprintMatchesNil(t *testing.T) {
	meta, err := publication.EncodeAgentRouting(publication.AgentRouting{WakeUIDs: []string{"agent:1"}})
	if err != nil {
		t.Fatal(err)
	}
	_, res, done := preRouteChannel(SendCommand{
		FromUID: "alice", ChannelID: "m1", ChannelType: channelTypeAgentGroup,
		Payload: nil, PublicationMetadata: meta,
	}, runtimechannelid.CommandCodec{})
	if !done || res.Result.Reason != ReasonInvalidRequest {
		t.Fatalf("preRouteChannel(empty payload + SourceAgentGroup) = (%+v, done=%v), want ReasonInvalidRequest", res, done)
	}

	prepRes, prepDone := prepareSend(context.Background(), SendCommand{
		FromUID: "alice", ChannelID: "m1", ChannelType: channelTypeAgentGroup,
		Payload: nil, PublicationMetadata: meta,
	}, preparePorts{}, false)
	if !prepDone || prepRes.result.Reason != ReasonInvalidRequest {
		t.Fatalf("prepareSend(empty payload + SourceAgentGroup) = (%+v, done=%v), want ReasonInvalidRequest", prepRes.result, prepDone)
	}

	defaultMeta, err := publication.EncodeAgentRouting(publication.AgentRouting{})
	if err != nil {
		t.Fatal(err)
	}
	cmdNil := SendCommand{FromUID: "agent:1", ClientMsgNo: "c1", Payload: []byte("hello")}
	cmdDefault := SendCommand{FromUID: "agent:1", ClientMsgNo: "c1", Payload: []byte("hello"), PublicationMetadata: defaultMeta}
	if logicalSendFingerprint(cmdNil) != logicalSendFingerprint(cmdDefault) {
		t.Fatalf("fingerprint mismatch: nil=%x default=%x", logicalSendFingerprint(cmdNil), logicalSendFingerprint(cmdDefault))
	}
}

func TestAgentLoopGuardMixedBatchCooldownRebuildAndBounceBack(t *testing.T) {
	clk := &staticClock{now: time.Unix(1700000000, 0)}
	states := &fakeAgentGroupStateReader{
		state: metadb.AgentGroupState{
			ChannelExists: true,
			HasPolicy:     true,
			Policy: metadb.AgentGroupPolicy{
				ChannelID:                "mission-1",
				ChannelType:              12,
				MaxConsecutiveAgentTurns: 2,
				MaxHopDepth:              3,
			},
			Members: []metadb.AgentGroupMember{
				{ChannelID: "mission-1", ChannelType: 12, UID: "alice", ActorKind: metadb.AgentActorKindHuman, WakeMode: metadb.AgentWakeModeAlways},
				{ChannelID: "mission-1", ChannelType: 12, UID: "agent:1", ActorKind: metadb.AgentActorKindAgent, WakeMode: metadb.AgentWakeModeTargeted},
			},
		},
	}
	tail := &fakeAgentGroupTailReader{}
	alerts := &recordingLoopAlertObserver{}
	appender := &capturingAppender{failItem: -1}
	ports := appendPorts{
		appender:         appender,
		agentGroupStates: states,
		agentGroupTail:   tail,
		agentLoopAlerts:  alerts,
		clock:            clk,
	}
	target := AuthorityTarget{
		ChannelID:                 ChannelID{ID: "mission-1", Type: channelTypeAgentGroup},
		Epoch:                     1,
		LeaderEpoch:               1,
		SubscriberMutationVersion: 1,
	}

	mkItem := func(idx int, from, clientNo string) preparedSend {
		return preparedSend{
			Index: idx,
			Command: SendCommand{
				MessageID:   uint64(100 + idx),
				FromUID:     from,
				ChannelID:   "mission-1",
				ChannelType: channelTypeAgentGroup,
				ClientMsgNo: clientNo,
				Payload:     []byte("msg-" + clientNo),
			},
		}
	}

	// Mixed batch: [agent, agent, agent(REJECT), human(RESET), agent(OK hop=1)]
	effect := appendEffect{
		target: target,
		key:    "mission-1#12",
		seq:    1,
		items: []preparedSend{
			mkItem(0, "agent:1", "m0"),
			mkItem(1, "agent:1", "m1"),
			mkItem(2, "agent:1", "m2-reject"),
			mkItem(3, "alice", "m3-human"),
			mkItem(4, "agent:1", "m4-after-human"),
		},
	}
	done := effect.run(context.Background(), ports)
	if len(done.items) != 5 {
		t.Fatalf("completion count = %d, want 5", len(done.items))
	}
	if done.items[0].result.Result.Reason != ReasonSuccess || done.items[1].result.Result.Reason != ReasonSuccess {
		t.Fatalf("first two agent turns failed: %+v %+v", done.items[0].result, done.items[1].result)
	}
	if done.items[2].result.Result.Reason != ReasonAgentLoopLimitExceeded || done.items[2].committed {
		t.Fatalf("3rd agent turn = %+v committed=%v, want ReasonAgentLoopLimitExceeded uncommitted", done.items[2].result, done.items[2].committed)
	}
	if done.items[3].result.Result.Reason != ReasonSuccess || done.items[4].result.Result.Reason != ReasonSuccess {
		t.Fatalf("human reset + post-human agent turn failed: %+v %+v", done.items[3].result, done.items[4].result)
	}
	if len(appender.requests) != 1 || len(appender.requests[0].Messages) != 4 {
		t.Fatalf("appended messages = %d, want 4 (rejected item omitted)", len(appender.requests[0].Messages))
	}
	// Verify authoritative hop_depths persisted: 1, 2, 0(human), 1.
	wantHops := []uint16{1, 2, 0, 1}
	for i, wantHop := range wantHops {
		r, _, err := publication.DecodeAgentRouting(appender.requests[0].Messages[i].PublicationMetadata)
		if err != nil {
			t.Fatalf("msg %d DecodeAgentRouting err = %v", i, err)
		}
		if r.HopDepth != wantHop {
			t.Fatalf("msg %d hop_depth = %d, want %d", i, r.HopDepth, wantHop)
		}
	}
	if len(alerts.alerts) != 1 {
		t.Fatalf("alerts count = %d, want 1", len(alerts.alerts))
	}
	if !done.hasAgentGuard || done.agentGuard.consecutiveAgentTurns != 1 {
		t.Fatalf("final guard = (%+v, has=%v), want turns=1", done.agentGuard, done.hasAgentGuard)
	}

	// Next batch: cold rebuild from tail showing 2 consecutive agent turns -> immediate reject + cooldown check.
	tail.records = []AgentGroupTailRecord{
		{MessageSeq: 12, FromUID: "agent:1"},
		{MessageSeq: 11, FromUID: "agent:1"},
		{MessageSeq: 10, FromUID: "alice"},
	}
	effect2 := appendEffect{
		target:     target,
		key:        "mission-1#12",
		seq:        2,
		agentGuard: agentLoopGuard{initialized: false, lastAlertUnixSec: done.agentGuard.lastAlertUnixSec},
		items:      []preparedSend{mkItem(0, "agent:1", "m5-rebuild-reject")},
	}
	done2 := effect2.run(context.Background(), ports)
	if done2.items[0].result.Result.Reason != ReasonAgentLoopLimitExceeded {
		t.Fatalf("post-rebuild turn = %+v, want ReasonAgentLoopLimitExceeded", done2.items[0].result)
	}
	// Within 10s cooldown: still 1 alert.
	if len(alerts.alerts) != 1 {
		t.Fatalf("alerts within 10s cooldown = %d, want 1", len(alerts.alerts))
	}
	// Advance clock by 11s: next rejection triggers 2nd alert.
	clk.now = clk.now.Add(11 * time.Second)
	effect3 := effect2
	effect3.agentGuard = done2.agentGuard
	_ = effect3.run(context.Background(), ports)
	if len(alerts.alerts) != 2 {
		t.Fatalf("alerts after 11s cooldown = %d, want 2", len(alerts.alerts))
	}

	// Partial append failure MUST force agentGuardReset=true so turns never drift!
	appender.failItem = 1
	effect4 := appendEffect{
		target:     target,
		key:        "mission-1#12",
		seq:        4,
		agentGuard: agentLoopGuard{initialized: true, consecutiveAgentTurns: 0},
		items:      []preparedSend{mkItem(0, "agent:1", "p0"), mkItem(1, "agent:1", "p1")},
	}
	done4 := effect4.run(context.Background(), ports)
	if !done4.agentGuardReset {
		t.Fatal("partial append failure did not set agentGuardReset=true")
	}

	// LeaderEpoch bounce-back in channelState MUST reset agentGuard.initialized and agentGroupCache!
	st := newChannelState(target, channelStateLimits{appendInflightLimit: 4})
	if st.appendInflightLimit != 1 {
		t.Fatalf("AgentGroup appendInflightLimit = %d, want 1", st.appendInflightLimit)
	}
	st.agentGuard.initialized = true
	st.agentGuard.consecutiveAgentTurns = 2
	st.agentGroupCache.ready = true
	st.refreshTargetMetadata(AuthorityTarget{
		ChannelID:                 target.ChannelID,
		Epoch:                     1,
		LeaderEpoch:               2,
		SubscriberMutationVersion: 1,
	})
	if st.agentGuard.initialized || st.agentGroupCache.ready {
		t.Fatalf("LeaderEpoch change did not reset guard/cache: guard=%+v cache=%+v", st.agentGuard, st.agentGroupCache)
	}
}

type recordingDeliveryEnqueuer struct {
	plans []onlinedelivery.RecipientDeliveryPlan
}

func (e *recordingDeliveryEnqueuer) EnqueueRecipientDeliveryPlan(_ context.Context, plan onlinedelivery.RecipientDeliveryPlan) error {
	e.plans = append(e.plans, plan)
	return nil
}

type staticAuthorityResolver struct{}

func (staticAuthorityResolver) ResolveRecipientAuthority(_ context.Context, uid string) (RecipientAuthorityTarget, error) {
	return authority.Target{SlotID: 1, LeaderNodeID: 1}, nil
}

func TestAgentGroupSelectiveWakeupTruthTables(t *testing.T) {
	states := &fakeAgentGroupStateReader{
		state: metadb.AgentGroupState{
			ChannelExists: true,
			HasPolicy:     true,
			Members: []metadb.AgentGroupMember{
				{UID: "alice", ActorKind: metadb.AgentActorKindHuman, WakeMode: metadb.AgentWakeModeAlways},
				{UID: "obs", ActorKind: metadb.AgentActorKindHuman, WakeMode: metadb.AgentWakeModeAlways, ReadOnly: true},
				{UID: "agent:coord", ActorKind: metadb.AgentActorKindAgent, WakeMode: metadb.AgentWakeModeAlways},
				{UID: "agent:audit", ActorKind: metadb.AgentActorKindAgent, WakeMode: metadb.AgentWakeModeAlways, ReadOnly: true},
				{UID: "agent:w1", ActorKind: metadb.AgentActorKindAgent, WakeMode: metadb.AgentWakeModeTargeted},
				{UID: "agent:w2", ActorKind: metadb.AgentActorKindAgent, WakeMode: metadb.AgentWakeModeTargeted},
			},
		},
	}

	collectUIDs := func(enq *recordingDeliveryEnqueuer) map[string]bool {
		got := make(map[string]bool)
		for _, p := range enq.plans {
			for _, tb := range p.Targets {
				for _, r := range tb.Recipients {
					got[r.UID] = true
				}
			}
		}
		return got
	}

	// 1) Main group ordinary message from agent:w1 targeting agent:w2 + itself + non-member.
	meta1, _ := publication.EncodeAgentRouting(publication.AgentRouting{WakeUIDs: []string{"agent:w2", "agent:w1", "ghost"}})
	enq1 := &recordingDeliveryEnqueuer{}
	ports1 := commitPorts{
		agentGroupStates:           states,
		recipientAuthorityResolver: staticAuthorityResolver{},
		deliveryEnqueuer:           enq1,
		recipientBatchSize:         256,
	}
	_, err := dispatchRecipientsForTarget(context.Background(), onlinedelivery.ModeDurable, AuthorityTarget{ChannelID: ChannelID{ID: "mission-1", Type: 12}}, CommittedEnvelope{
		ChannelID: "mission-1", ChannelType: 12, FromUID: "agent:w1", PublicationMetadata: meta1,
	}, subscriberCache{}, ports1)
	if err != nil {
		t.Fatalf("main group dispatch err = %v", err)
	}
	uids1 := collectUIDs(enq1)
	for _, want := range []string{"alice", "obs", "agent:coord", "agent:audit", "agent:w2"} {
		if !uids1[want] {
			t.Fatalf("main group missing expected recipient %q: got %v", want, uids1)
		}
	}
	if uids1["agent:w1"] || uids1["ghost"] {
		t.Fatalf("main group delivered forbidden self/ghost: %v", uids1)
	}

	// 2) Main group stream base (setting.stream=1<<1) with wake_uids=[agent:w2]: agent:w2 MUST be skipped!
	enq2 := &recordingDeliveryEnqueuer{}
	ports2 := ports1
	ports2.deliveryEnqueuer = enq2
	_, err = dispatchRecipientsForTarget(context.Background(), onlinedelivery.ModeDurable, AuthorityTarget{ChannelID: ChannelID{ID: "mission-1", Type: 12}}, CommittedEnvelope{
		ChannelID: "mission-1", ChannelType: 12, FromUID: "agent:w1", Setting: 1 << 1, PublicationMetadata: meta1,
	}, subscriberCache{}, ports2)
	if err != nil {
		t.Fatalf("stream base dispatch err = %v", err)
	}
	uids2 := collectUIDs(enq2)
	if uids2["agent:w2"] {
		t.Fatalf("stream base must skip targeted agent:w2, got %v", uids2)
	}
	if !uids2["alice"] || !uids2["agent:coord"] {
		t.Fatalf("stream base missing always observers, got %v", uids2)
	}

	// 3) Thread t1/12/... ordinary message without wake_uids: writable agent:coord MUST be skipped, audit+humans delivered!
	threadID, err := runtimechannelid.EncodeThreadChannel(runtimechannelid.ThreadChannel{
		ParentChannelID: "mission-1", ParentChannelType: 12, RootMessageID: 99,
	})
	if err != nil {
		t.Fatal(err)
	}
	enq3 := &recordingDeliveryEnqueuer{}
	ports3 := ports1
	ports3.deliveryEnqueuer = enq3
	_, err = dispatchRecipientsForTarget(context.Background(), onlinedelivery.ModeDurable, AuthorityTarget{ChannelID: ChannelID{ID: threadID, Type: 13}}, CommittedEnvelope{
		ChannelID: threadID, ChannelType: 13, FromUID: "agent:w1",
	}, subscriberCache{}, ports3)
	if err != nil {
		t.Fatalf("thread dispatch err = %v", err)
	}
	uids3 := collectUIDs(enq3)
	if !uids3["alice"] || !uids3["obs"] || !uids3["agent:audit"] {
		t.Fatalf("thread missing human/readonly observers: %v", uids3)
	}
	if uids3["agent:coord"] || uids3["agent:w1"] || uids3["agent:w2"] {
		t.Fatalf("thread woke writable coordinator or untargeted agents: %v", uids3)
	}
}

func TestAgentLoopGuardTailRebuildSkipsSystemAndSyncOnceAcrossPages(t *testing.T) {
	tail := &fakeAgentGroupTailReader{
		records: []AgentGroupTailRecord{
			{MessageSeq: 20, FromUID: "system"},
			{MessageSeq: 19, FromUID: "agent:1", SyncOnce: true},
			{MessageSeq: 18, FromUID: "agent:1"},
			{MessageSeq: 17, FromUID: "system"},
			{MessageSeq: 16, FromUID: "agent:1"},
			{MessageSeq: 15, FromUID: "alice"},
		},
	}
	guard, err := rebuildAgentLoopGuardFromTail(
		context.Background(),
		ChannelID{ID: "mission-1", Type: channelTypeAgentGroup},
		metadb.AgentGroupPolicy{ChannelID: "mission-1", ChannelType: 12, MaxConsecutiveAgentTurns: 2, MaxHopDepth: 4},
		map[string]uint8{"alice": metadb.AgentActorKindHuman, "agent:1": metadb.AgentActorKindAgent},
		agentLoopGuard{},
		appendPorts{
			agentGroupTail: tail,
			systemUIDs:     fakeSystemChecker{"system": true},
		},
	)
	if err != nil {
		t.Fatalf("rebuildAgentLoopGuardFromTail() error = %v", err)
	}
	if !guard.initialized || guard.consecutiveAgentTurns != 2 {
		t.Fatalf("guard = %+v, want initialized=true and consecutiveAgentTurns=2 (tail calls=%d)", guard, tail.calls)
	}
	if tail.calls < 2 {
		t.Fatalf("expected multi-page tail scan across skipped system/syncOnce rows, got %d calls", tail.calls)
	}
}
