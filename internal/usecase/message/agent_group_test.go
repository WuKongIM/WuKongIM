package message

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
)

type fakeAgentGroupMessageBackend struct {
	channel        metadb.Channel
	subscribers    map[string]bool
	members        map[string]metadb.AgentGroupMember
	uidMemberships map[string]metadb.UserChannelMembership
	userSendBan    map[string]bool
	agentReadCalls int
}

func (b *fakeAgentGroupMessageBackend) GetChannelForPermission(_ context.Context, id string, kind int64) (metadb.Channel, error) {
	if b.channel.ChannelID == id && b.channel.ChannelType == kind {
		return b.channel, nil
	}
	return metadb.Channel{}, metadb.ErrNotFound
}

func (b *fakeAgentGroupMessageBackend) ContainsChannelSubscriber(_ context.Context, id string, _ int64, uid string) (bool, error) {
	if id == b.channel.ChannelID {
		return b.subscribers[uid], nil
	}
	return false, nil
}

func (b *fakeAgentGroupMessageBackend) HasChannelSubscribers(_ context.Context, _ string, _ int64) (bool, error) {
	return false, nil
}

func (b *fakeAgentGroupMessageBackend) ReadPermissionsBatch(_ context.Context, reads []PermissionRead) []PermissionReadResult {
	out := make([]PermissionReadResult, len(reads))
	for i, r := range reads {
		switch r.Kind {
		case PermissionReadUserSendPolicy:
			var sendBan int64
			if b.userSendBan[r.UID] {
				sendBan = 1
			}
			out[i] = PermissionReadResult{Found: true, UserPolicy: metadb.SendBanResult{SendBan: sendBan}}
		case PermissionReadChannel:
			if r.ChannelID == b.channel.ChannelID && r.ChannelType == b.channel.ChannelType {
				out[i] = PermissionReadResult{Found: true, Channel: b.channel}
			}
		case PermissionReadSubscriberContains:
			if r.ChannelID == b.channel.ChannelID {
				out[i] = PermissionReadResult{Value: b.subscribers[r.UID]}
			}
		case PermissionReadSubscriberHasAny:
			out[i] = PermissionReadResult{Value: false}
		case PermissionReadAgentGroupMember:
			b.agentReadCalls++
			m, ok := b.members[r.UID]
			out[i] = PermissionReadResult{Found: ok, AgentMember: m}
		}
	}
	return out
}

func (b *fakeAgentGroupMessageBackend) GetAgentGroupStateAuthoritative(_ context.Context, id string, kind int64) (metadb.AgentGroupState, error) {
	if id != b.channel.ChannelID || kind != metadb.ChannelTypeAgentGroup {
		return metadb.AgentGroupState{}, nil
	}
	members := make([]metadb.AgentGroupMember, 0, len(b.members))
	for _, m := range b.members {
		members = append(members, m)
	}
	return metadb.AgentGroupState{
		ChannelExists: true,
		HasPolicy:     true,
		Policy:        metadb.DefaultAgentGroupPolicy(id),
		Members:       members,
	}, nil
}

func (b *fakeAgentGroupMessageBackend) GetAgentGroupMemberAuthoritative(_ context.Context, id string, kind int64, uid string) (metadb.AgentGroupMember, bool, error) {
	if id != b.channel.ChannelID || kind != metadb.ChannelTypeAgentGroup {
		return metadb.AgentGroupMember{}, false, nil
	}
	b.agentReadCalls++
	m, ok := b.members[uid]
	return m, ok, nil
}

func (b *fakeAgentGroupMessageBackend) GetUserChannelMembership(_ context.Context, uid, _ string, _ int64) (metadb.UserChannelMembership, bool, error) {
	m, ok := b.uidMemberships[uid]
	return m, ok, nil
}

type noopSubmitter struct{}

func (noopSubmitter) Send(_ context.Context, _ SendCommand) (SendResult, error) {
	return SendResult{MessageID: 1, MessageSeq: 1, Reason: ReasonSuccess}, nil
}

func (noopSubmitter) SendBatch(items []SendBatchItem) []SendBatchItemResult {
	out := make([]SendBatchItemResult, len(items))
	for i := range out {
		out[i] = SendBatchItemResult{Result: SendResult{MessageID: uint64(i + 1), MessageSeq: uint64(i + 1), Reason: ReasonSuccess}}
	}
	return out
}

func TestAgentGroupPermissionCoalescingAndCacheBypass(t *testing.T) {
	backend := &fakeAgentGroupMessageBackend{
		channel:     metadb.Channel{ChannelID: "mission-1", ChannelType: metadb.ChannelTypeAgentGroup},
		subscribers: map[string]bool{"alice": true, "agent:1": true, "obs": true},
		members: map[string]metadb.AgentGroupMember{
			"alice":   {ChannelID: "mission-1", ChannelType: 12, UID: "alice", ActorKind: metadb.AgentActorKindHuman, WakeMode: metadb.AgentWakeModeAlways},
			"agent:1": {ChannelID: "mission-1", ChannelType: 12, UID: "agent:1", ActorKind: metadb.AgentActorKindAgent, WakeMode: metadb.AgentWakeModeTargeted},
			"obs":     {ChannelID: "mission-1", ChannelType: 12, UID: "obs", ActorKind: metadb.AgentActorKindHuman, WakeMode: metadb.AgentWakeModeAlways, ReadOnly: true},
		},
	}
	now := time.Unix(1700000000, 0)
	app := New(Options{
		Submitter:            noopSubmitter{},
		PermissionStore:      backend,
		PermissionBatchStore: backend,
		AgentGroupReader:     backend,
		PermissionCacheTTL:   10 * time.Second,
		Now:                  func() time.Time { return now },
	})

	metaNoWakeAll, err := publication.EncodeAgentRouting(publication.AgentRouting{WakeUIDs: []string{"alice"}})
	if err != nil {
		t.Fatal(err)
	}
	metaWakeAll, err := publication.EncodeAgentRouting(publication.AgentRouting{WakeAll: true})
	if err != nil {
		t.Fatal(err)
	}

	// Same agent in one SendBatch: wake_all=false must succeed while client wake_all=true must fail!
	batchRes := app.SendBatch([]SendBatchItem{
		{
			Context: context.Background(),
			Command: SendCommand{
				FromUID: "agent:1", ChannelID: "mission-1", ChannelType: channelTypeAgentGroup,
				ClientMsgNo: "c1", Payload: []byte("hi"), PublicationMetadata: metaNoWakeAll, EntryTrust: EntryTrustClient,
			},
		},
		{
			Context: context.Background(),
			Command: SendCommand{
				FromUID: "agent:1", ChannelID: "mission-1", ChannelType: channelTypeAgentGroup,
				ClientMsgNo: "c2", Payload: []byte("all"), PublicationMetadata: metaWakeAll, EntryTrust: EntryTrustClient,
			},
		},
		{
			Context: context.Background(),
			Command: SendCommand{
				FromUID: "agent:1", ChannelID: "mission-1", ChannelType: channelTypeAgentGroup,
				ClientMsgNo: "c3", Payload: []byte("http-all"), PublicationMetadata: metaWakeAll, EntryTrust: EntryTrustTrustedHTTP,
			},
		},
		{
			Context: context.Background(),
			Command: SendCommand{
				FromUID: "obs", ChannelID: "mission-1", ChannelType: channelTypeAgentGroup,
				ClientMsgNo: "c4", Payload: []byte("ro"), EntryTrust: EntryTrustClient,
			},
		},
		{
			Context: context.Background(),
			Command: SendCommand{
				FromUID: "alice", ChannelID: "mission-1", ChannelType: channelTypeAgentGroup,
				ClientMsgNo: "c5", Payload: []byte("human-all"), PublicationMetadata: metaWakeAll, EntryTrust: EntryTrustClient,
			},
		},
	})
	if batchRes[0].Err != nil || batchRes[0].Result.Reason != ReasonSuccess {
		t.Fatalf("item 0 (agent no wake_all) = %+v, want success", batchRes[0])
	}
	if batchRes[1].Result.Reason != ReasonNotAllowSend {
		t.Fatalf("item 1 (client agent wake_all) = %+v, want ReasonNotAllowSend", batchRes[1])
	}
	if batchRes[2].Err != nil || batchRes[2].Result.Reason != ReasonSuccess {
		t.Fatalf("item 2 (trusted HTTP agent wake_all) = %+v, want success", batchRes[2])
	}
	if batchRes[3].Result.Reason != ReasonNotAllowSend {
		t.Fatalf("item 3 (read_only) = %+v, want ReasonNotAllowSend", batchRes[3])
	}
	if batchRes[4].Err != nil || batchRes[4].Result.Reason != ReasonSuccess {
		t.Fatalf("item 4 (human client wake_all) = %+v, want success", batchRes[4])
	}

	// Flip agent:1 to read_only=true within the 10s permissionCache TTL: MUST take effect immediately!
	m := backend.members["agent:1"]
	m.ReadOnly = true
	backend.members["agent:1"] = m
	res, err := app.Send(context.Background(), SendCommand{
		FromUID: "agent:1", ChannelID: "mission-1", ChannelType: channelTypeAgentGroup,
		ClientMsgNo: "c6", Payload: []byte("after-ro"), EntryTrust: EntryTrustClient,
	})
	if err != nil || res.Reason != ReasonNotAllowSend {
		t.Fatalf("Send after flipping read_only within TTL = (%+v, %v), want ReasonNotAllowSend", res, err)
	}

	// Agent routing on non-12 channel (Group=2) must be rejected BEFORE User SendBan (Spec §3.5).
	backend.userSendBan = map[string]bool{"alice": true}
	res, err = app.Send(context.Background(), SendCommand{
		FromUID: "alice", ChannelID: "group-2", ChannelType: channelTypeGroup,
		ClientMsgNo: "c7", Payload: []byte("bad"), PublicationMetadata: metaNoWakeAll,
	})
	if !errors.Is(err, ErrInvalidCommand) || res.Reason == ReasonSendBan {
		t.Fatalf("Send agent_routing to group(2) by send-banned user = (%+v, %v), want ErrInvalidCommand before ReasonSendBan", res, err)
	}
	delete(backend.userSendBan, "alice")
}

func TestBeforeSendWebhookRejectsEmptyPayloadForAgentGroupRouting(t *testing.T) {
	called := false
	w, err := NewBeforeSendWebhook(BeforeSendOptions{
		Caller: beforeSendCallerFunc(func(_ context.Context, _ BeforeSendRequest) (BeforeSendDecision, error) {
			called = true
			return BeforeSendDecision{Allow: true}, nil
		}),
		Timeout:         time.Second,
		OnTimeout:       "deny",
		OnError:         "deny",
		MaxInFlight:     2,
		MaxPayloadBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	meta, err := publication.EncodeAgentRouting(publication.AgentRouting{WakeUIDs: []string{"agent:1"}})
	if err != nil {
		t.Fatal(err)
	}
	_, reason, err := w.check(context.Background(), SendCommand{
		FromUID:             "alice",
		ChannelID:           "mission-1",
		ChannelType:         channelTypeAgentGroup,
		ClientMsgNo:         "c-empty",
		Payload:             nil,
		PublicationMetadata: meta,
	}, runtimechannelid.CommandCodec{})
	if err != nil || reason != ReasonInvalidRequest {
		t.Fatalf("check(empty payload + SourceAgentGroup) = (%v, %v), want ReasonInvalidRequest", reason, err)
	}
	if called {
		t.Fatal("before_send caller should not be invoked for empty AgentGroup payload")
	}
}

func TestAgentGroupFormerHumanTombstoneFallbackAcrossReadPaths(t *testing.T) {
	backend := &fakeAgentGroupMessageBackend{
		channel:     metadb.Channel{ChannelID: "mission-1", ChannelType: metadb.ChannelTypeAgentGroup},
		subscribers: map[string]bool{"ex-human-now-agent": true},
		members: map[string]metadb.AgentGroupMember{
			"ex-human-now-agent": {
				ChannelID: "mission-1", ChannelType: 12, UID: "ex-human-now-agent",
				ActorKind: metadb.AgentActorKindAgent, WakeMode: metadb.AgentWakeModeTargeted, AttrVersion: 7,
			},
		},
		uidMemberships: map[string]metadb.UserChannelMembership{
			"ex-human-now-agent": {UID: "ex-human-now-agent", ChannelID: "mission-1", ChannelType: 12, Tombstone: true, DeletedToSeq: 99},
			"removed-human":      {UID: "removed-human", ChannelID: "mission-1", ChannelType: 12, Tombstone: true},
		},
	}
	app := New(Options{
		Memberships:      backend,
		AgentGroupReader: backend,
	})

	// Former human re-added as agent must recover active membership with floor=0.
	m, ok, err := app.resolveChannelReadMembership(context.Background(), "ex-human-now-agent", ChannelID{ID: "mission-1", Type: channelTypeAgentGroup})
	if err != nil || !ok || m.Tombstone || visibilityFloorFromMembership(m) != 0 {
		t.Fatalf("resolveChannelReadMembership(former-human-agent) = (%+v, %v, %v), want active floor=0", m, ok, err)
	}
	// Truly removed human stays tombstoned.
	m2, ok2, err2 := app.resolveChannelReadMembership(context.Background(), "removed-human", ChannelID{ID: "mission-1", Type: channelTypeAgentGroup})
	if err2 != nil || !ok2 || !m2.Tombstone {
		t.Fatalf("resolveChannelReadMembership(removed-human) = (%+v, %v, %v), want tombstone", m2, ok2, err2)
	}
}

type fakeStreamEventStore struct {
	states     map[MessageEventMessageKey][]MessageEventState
	appendRes  MessageEventAppendResult
	lastAppend MessageEventAppend
}

func (s *fakeStreamEventStore) AppendMessageEvent(_ context.Context, event MessageEventAppend) (MessageEventAppendResult, error) {
	s.lastAppend = event
	res := s.appendRes
	if res.EventID == "" {
		res.EventID = event.EventID
		res.EventKey = event.EventKey
		res.State.LastEventID = event.EventID
		res.State.LastVisibility = VisibilityPublic
		res.State.SnapshotPayload = cloneBytes(event.Payload)
	}
	return res, nil
}

func (s *fakeStreamEventStore) GetMessageEventStatesBatch(_ context.Context, keys []MessageEventMessageKey, _ int) (map[MessageEventMessageKey][]MessageEventState, error) {
	out := make(map[MessageEventMessageKey][]MessageEventState, len(keys))
	for _, k := range keys {
		if rows, ok := s.states[k]; ok {
			out[k] = rows
		}
	}
	return out, nil
}

type fakeStreamLookupReader struct {
	msg SyncedMessage
}

func (r *fakeStreamLookupReader) ReadCommittedMessages(_ context.Context, _ []MessageScanQuery) ([]MessageScanResult, error) {
	return []MessageScanResult{{Messages: []SyncedMessage{r.msg}}}, nil
}

type fakeStreamEventNotifier struct {
	sent []struct {
		uids []string
		n    MessageEventNotification
	}
	offlineSet map[string]bool
}

func (f *fakeStreamEventNotifier) SendMessageEvent(_ context.Context, uids []string, n MessageEventNotification) error {
	f.sent = append(f.sent, struct {
		uids []string
		n    MessageEventNotification
	}{uids: append([]string(nil), uids...), n: n})
	return nil
}

func (f *fakeStreamEventNotifier) SendMessageEventWithUnrouted(_ context.Context, uids []string, n MessageEventNotification) ([]string, error) {
	f.sent = append(f.sent, struct {
		uids []string
		n    MessageEventNotification
	}{uids: append([]string(nil), uids...), n: n})
	var off []string
	for _, u := range uids {
		if f.offlineSet[u] {
			off = append(off, u)
		}
	}
	return off, nil
}

type fakeStreamOfflineDispatcher struct {
	dispatched []StreamFinishOfflineMessage
}

func (d *fakeStreamOfflineDispatcher) DispatchStreamFinishOffline(_ context.Context, msg StreamFinishOfflineMessage) {
	d.dispatched = append(d.dispatched, msg)
}

type dummyEventSubscribers struct{}

func (dummyEventSubscribers) ListChannelSubscribersAuthoritative(context.Context, string, int64, string, int) ([]string, string, bool, error) {
	return nil, "", true, nil
}

func TestAgentGroupStreamFinishDynamicWakeupAndAbortedProtection(t *testing.T) {
	baseMeta, err := publication.EncodeAgentRouting(publication.AgentRouting{
		WakeUIDs: []string{"agent:base-target"},
		TraceID:  "tr-stream",
		HopDepth: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	baseMsg := SyncedMessage{
		ChannelID:           "mission-1",
		ChannelType:         channelTypeAgentGroup,
		MessageID:           1001,
		MessageSeq:          5,
		ClientMsgNo:         "stream-1",
		FromUID:             "agent:speaker",
		Setting:             legacySettingStream,
		Timestamp:           1700000123,
		Payload:             []byte(`{"kind":"stream"}`),
		PublicationMetadata: baseMeta,
	}
	backend := &fakeAgentGroupMessageBackend{
		channel: metadb.Channel{ChannelID: "mission-1", ChannelType: metadb.ChannelTypeAgentGroup},
		members: map[string]metadb.AgentGroupMember{
			"alice":             {ChannelID: "mission-1", ChannelType: 12, UID: "alice", ActorKind: metadb.AgentActorKindHuman, WakeMode: metadb.AgentWakeModeAlways},
			"agent:speaker":     {ChannelID: "mission-1", ChannelType: 12, UID: "agent:speaker", ActorKind: metadb.AgentActorKindAgent, WakeMode: metadb.AgentWakeModeTargeted},
			"agent:base-target": {ChannelID: "mission-1", ChannelType: 12, UID: "agent:base-target", ActorKind: metadb.AgentActorKindAgent, WakeMode: metadb.AgentWakeModeTargeted},
			"agent:dynamic":     {ChannelID: "mission-1", ChannelType: 12, UID: "agent:dynamic", ActorKind: metadb.AgentActorKindAgent, WakeMode: metadb.AgentWakeModeTargeted},
			"agent:sleeper":     {ChannelID: "mission-1", ChannelType: 12, UID: "agent:sleeper", ActorKind: metadb.AgentActorKindAgent, WakeMode: metadb.AgentWakeModeTargeted},
		},
	}
	store := &fakeStreamEventStore{
		appendRes: MessageEventAppendResult{
			EventID: "evt-fin-1", EventKey: EventKeyFinish, Mutated: true,
			State: MessageEventState{
				EventKey:        EventKeyFinish,
				LastEventID:     "evt-fin-1",
				LastVisibility:  VisibilityPublic,
				SnapshotPayload: []byte(`{"snapshot":{"kind":"text","text":"done!"},"wake_uids":["agent:base-target","agent:dynamic"]}`),
			},
		},
	}
	notifier := &fakeStreamEventNotifier{offlineSet: map[string]bool{"agent:dynamic": true}}
	offline := &fakeStreamOfflineDispatcher{}
	app := New(Options{
		EventStore:          store,
		LookupReader:        &fakeStreamLookupReader{msg: baseMsg},
		EventNotifications:  notifier,
		EventSubscribers:    dummyEventSubscribers{},
		AgentGroupReader:    backend,
		StreamFinishOffline: offline,
	})

	// 1) Normal stream.finish merges base + dynamic wake_uids, wakes online & dispatches offline ONLY for offline target.
	_, err = app.AppendMessageEvent(context.Background(), MessageEventAppend{
		ChannelID: "mission-1", ChannelType: 12, FromUID: "agent:speaker",
		ClientMsgNo: "stream-1", EventID: "evt-fin-1", EventType: EventTypeStreamFinish,
		Visibility: VisibilityPublic, Payload: []byte(`{"snapshot":{"kind":"text","text":"done!"}}`),
		WakeUIDs: []string{"agent:dynamic", "agent:speaker", "non-member"},
	})
	if err != nil {
		t.Fatalf("AppendMessageEvent(finish) error = %v", err)
	}
	if len(offline.dispatched) != 1 || len(offline.dispatched[0].OfflineUIDs) != 1 || offline.dispatched[0].OfflineUIDs[0] != "agent:dynamic" {
		t.Fatalf("offline dispatched = %+v, want only [agent:dynamic]", offline.dispatched)
	}
	// Verify agent:sleeper and agent:speaker were never notified.
	for _, call := range notifier.sent {
		for _, uid := range call.uids {
			if uid == "agent:sleeper" || uid == "agent:speaker" || uid == "non-member" {
				t.Fatalf("unexpected notified uid %q in %+v", uid, call.uids)
			}
		}
	}

	// 2) Duplicate Mutated=false must NOT wake again!
	notifier.sent = nil
	offline.dispatched = nil
	store.appendRes.Mutated = false
	_, err = app.AppendMessageEvent(context.Background(), MessageEventAppend{
		ChannelID: "mission-1", ChannelType: 12, FromUID: "agent:speaker",
		ClientMsgNo: "stream-1", EventID: "evt-fin-1", EventType: EventTypeStreamFinish,
		Visibility: VisibilityPublic, Payload: []byte(`{"snapshot":{"kind":"text","text":"done!"}}`),
		WakeUIDs: []string{"agent:dynamic"},
	})
	if err != nil {
		t.Fatalf("AppendMessageEvent(dup finish) error = %v", err)
	}
	if len(notifier.sent) != 0 || len(offline.dispatched) != 0 {
		t.Fatalf("duplicate Mutated=false triggered wakeup: sent=%d offline=%d", len(notifier.sent), len(offline.dispatched))
	}

	// 3) Cancelled lane ignores base wake_uids when finish has no explicit wake_uids!
	key := MessageEventMessageKey{ChannelID: "mission-1", ChannelType: 12, ClientMsgNo: "stream-1"}
	store.states = map[MessageEventMessageKey][]MessageEventState{
		key: {{EventKey: EventKeyDefault, Status: EventStatusCancelled}},
	}
	store.appendRes = MessageEventAppendResult{
		EventID: "evt-fin-2", EventKey: EventKeyFinish, Mutated: true,
		State: MessageEventState{
			EventKey:        EventKeyFinish,
			LastEventID:     "evt-fin-2",
			LastVisibility:  VisibilityPublic,
			SnapshotPayload: []byte(`{}`),
		},
	}
	_, err = app.AppendMessageEvent(context.Background(), MessageEventAppend{
		ChannelID: "mission-1", ChannelType: 12, FromUID: "agent:speaker",
		ClientMsgNo: "stream-1", EventID: "evt-fin-2", EventType: EventTypeStreamFinish,
		Visibility: VisibilityPublic, Payload: []byte(`{}`),
	})
	if err != nil {
		t.Fatalf("AppendMessageEvent(finish after cancel) error = %v", err)
	}
	// Check persisted payload did NOT carry base wake_uids.
	var persisted map[string]any
	_ = json.Unmarshal(store.lastAppend.Payload, &persisted)
	if _, hasWake := persisted["wake_uids"]; hasWake {
		t.Fatalf("cancelled finish unexpectedly persisted base wake_uids: %s", store.lastAppend.Payload)
	}
	if len(offline.dispatched) != 0 {
		t.Fatalf("cancelled finish unexpectedly woke offline targets: %+v", offline.dispatched)
	}

	// 4) Non-stream.finish carrying WakeUIDs (or explicit empty HasWakeFields) must be rejected.
	_, err = app.AppendMessageEvent(context.Background(), MessageEventAppend{
		ChannelID: "mission-1", ChannelType: 12, FromUID: "agent:speaker",
		ClientMsgNo: "stream-1", EventID: "evt-delta-bad", EventType: EventTypeStreamDelta,
		Payload: []byte(`{"kind":"text","delta":"x"}`), WakeUIDs: []string{"agent:dynamic"},
	})
	if !errors.Is(err, ErrInvalidCommand) {
		t.Fatalf("AppendMessageEvent(delta with wake_uids) err = %v, want ErrInvalidCommand", err)
	}
	_, err = app.AppendMessageEvent(context.Background(), MessageEventAppend{
		ChannelID: "mission-1", ChannelType: 12, FromUID: "agent:speaker",
		ClientMsgNo: "stream-1", EventID: "evt-delta-empty-wake", EventType: EventTypeStreamDelta,
		Payload: []byte(`{"kind":"text","delta":"x"}`), HasWakeFields: true,
	})
	if !errors.Is(err, ErrInvalidCommand) {
		t.Fatalf("AppendMessageEvent(delta with explicit empty wake fields) err = %v, want ErrInvalidCommand", err)
	}
	_, err = app.AppendMessageEvent(context.Background(), MessageEventAppend{
		ChannelID: "group-2", ChannelType: 2, FromUID: "alice",
		ClientMsgNo: "stream-g2", EventID: "evt-fin-g2", EventType: EventTypeStreamFinish,
		Payload: []byte(`{}`), HasWakeFields: true,
	})
	if !errors.Is(err, ErrInvalidCommand) {
		t.Fatalf("AppendMessageEvent(group-2 finish with explicit empty wake fields) err = %v, want ErrInvalidCommand", err)
	}
}
