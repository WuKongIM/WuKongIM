package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	accessapi "github.com/WuKongIM/WuKongIM/internal/access/api"
	clusterinfra "github.com/WuKongIM/WuKongIM/internal/infra/cluster"
	runtimewebhook "github.com/WuKongIM/WuKongIM/internal/runtime/webhook"
	messageusecase "github.com/WuKongIM/WuKongIM/internal/usecase/message"
	channelruntime "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/channels"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	slotproxy "github.com/WuKongIM/WuKongIM/pkg/slot/proxy"
	"github.com/stretchr/testify/require"
)

type agentGroupWiringCluster struct {
	personDirectoryLifecycleCluster

	mu            sync.Mutex
	policy        metadb.AgentGroupPolicy
	members       map[string]metadb.AgentGroupMember
	mutVer        uint64
	tailRecords   []channelruntime.Message
	tailReadCalls int
}

var (
	_ clusterinfra.AgentGroupNode         = (*agentGroupWiringCluster)(nil)
	_ clusterinfra.AgentGroupTailReadNode = (*agentGroupWiringCluster)(nil)
)

func (c *agentGroupWiringCluster) ReadPermissionMetadataBatchAuthoritative(_ context.Context, reads []slotproxy.PermissionMetadataRead) []slotproxy.PermissionMetadataReadResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]slotproxy.PermissionMetadataReadResult, len(reads))
	for i, r := range reads {
		switch r.Kind {
		case slotproxy.PermissionMetadataReadUserSendPolicy:
			out[i] = slotproxy.PermissionMetadataReadResult{Found: true}
		case slotproxy.PermissionMetadataReadChannel:
			if r.ChannelType == metadb.ChannelTypeAgentGroup {
				out[i] = slotproxy.PermissionMetadataReadResult{
					Found:   true,
					Channel: metadb.Channel{ChannelID: r.ChannelID, ChannelType: metadb.ChannelTypeAgentGroup, SubscriberMutationVersion: c.mutVer},
				}
			}
		case slotproxy.PermissionMetadataReadSubscriberContains:
			if r.ChannelID == "mission-wire" {
				_, ok := c.members[r.UID]
				out[i] = slotproxy.PermissionMetadataReadResult{Value: ok}
			}
		case slotproxy.PermissionMetadataReadAgentGroupMember:
			m, ok := c.members[r.UID]
			out[i] = slotproxy.PermissionMetadataReadResult{Found: ok, AgentMember: m}
		}
	}
	return out
}

func (c *agentGroupWiringCluster) UpsertAgentGroup(_ context.Context, q metadb.AgentGroupUpsertMutation) (metadb.AgentGroupMutationResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.members == nil {
		c.members = make(map[string]metadb.AgentGroupMember)
	}
	if q.Policy != nil {
		c.policy = *q.Policy
	}
	if q.Reset {
		clear(c.members)
	}
	for _, m := range q.Members {
		m.AttrVersion = 1
		c.members[m.UID] = m
	}
	c.mutVer++
	return metadb.AgentGroupMutationResult{
		Status:                    metadb.AgentGroupStatusOK,
		SubscriberCount:           uint64(len(c.members)),
		SubscriberMutationVersion: c.mutVer,
		Policy:                    c.policy,
	}, nil
}

func (c *agentGroupWiringCluster) UpdateAgentGroupPolicy(_ context.Context, q metadb.AgentGroupPolicyMutation) (metadb.AgentGroupMutationResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if q.Policy != nil {
		c.policy = *q.Policy
	}
	c.mutVer++
	return metadb.AgentGroupMutationResult{Status: metadb.AgentGroupStatusOK, SubscriberMutationVersion: c.mutVer, Policy: c.policy}, nil
}

func (c *agentGroupWiringCluster) AddAgentGroupMembers(_ context.Context, q metadb.AgentGroupMembersMutation) (metadb.AgentGroupMutationResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.members == nil {
		c.members = make(map[string]metadb.AgentGroupMember)
	}
	for _, m := range q.Members {
		c.members[m.UID] = m
	}
	c.mutVer++
	return metadb.AgentGroupMutationResult{Status: metadb.AgentGroupStatusOK, SubscriberCount: uint64(len(c.members)), SubscriberMutationVersion: c.mutVer}, nil
}

func (c *agentGroupWiringCluster) RemoveAgentGroupMembers(_ context.Context, q metadb.AgentGroupRemoveMembersMutation) (metadb.AgentGroupMutationResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if q.RemoveAll {
		clear(c.members)
	} else {
		for _, uid := range q.UIDs {
			delete(c.members, uid)
		}
	}
	c.mutVer++
	return metadb.AgentGroupMutationResult{Status: metadb.AgentGroupStatusOK, SubscriberCount: uint64(len(c.members)), SubscriberMutationVersion: c.mutVer}, nil
}

func (c *agentGroupWiringCluster) UpdateAgentGroupMemberAttributes(_ context.Context, q metadb.AgentGroupMemberAttrMutation) (metadb.AgentGroupMutationResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, u := range q.Updates {
		m, ok := c.members[u.UID]
		if !ok {
			return metadb.AgentGroupMutationResult{Status: metadb.AgentGroupStatusMemberNotFound, ConflictUID: u.UID}, nil
		}
		if u.WakeMode != nil {
			m.WakeMode = *u.WakeMode
		}
		if u.ReadOnly != nil {
			m.ReadOnly = *u.ReadOnly
		}
		m.AttrVersion++
		c.members[u.UID] = m
	}
	c.mutVer++
	return metadb.AgentGroupMutationResult{Status: metadb.AgentGroupStatusOK, SubscriberMutationVersion: c.mutVer, ChangedCount: len(q.Updates)}, nil
}

func (c *agentGroupWiringCluster) GetAgentGroupStateAuthoritative(_ context.Context, channelID string, _ int64) (metadb.AgentGroupState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	list := make([]metadb.AgentGroupMember, 0, len(c.members))
	for _, m := range c.members {
		list = append(list, m)
	}
	pol := c.policy
	if pol.MaxConsecutiveAgentTurns == 0 {
		pol = metadb.DefaultAgentGroupPolicy(channelID)
	}
	return metadb.AgentGroupState{
		ChannelExists:             true,
		HasPolicy:                 true,
		Policy:                    pol,
		SubscriberMutationVersion: c.mutVer,
		Members:                   list,
	}, nil
}

func (c *agentGroupWiringCluster) GetAgentGroupMemberAuthoritative(_ context.Context, _ string, _ int64, uid string) (metadb.AgentGroupMember, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	m, ok := c.members[uid]
	return m, ok, nil
}

func (c *agentGroupWiringCluster) ListAgentGroupMembersPageAuthoritative(_ context.Context, channelID string, _ int64, _ string, _ int) (metadb.AgentGroupPolicy, bool, []metadb.AgentGroupMember, string, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	list := make([]metadb.AgentGroupMember, 0, len(c.members))
	for _, m := range c.members {
		list = append(list, m)
	}
	pol := c.policy
	if pol.MaxConsecutiveAgentTurns == 0 {
		pol = metadb.DefaultAgentGroupPolicy(channelID)
	}
	return pol, true, list, "", true, nil
}

func (c *agentGroupWiringCluster) ReadChannelOriginalCommittedBatch(_ context.Context, reads []channels.CommittedRead) ([]channels.CommittedReadResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tailReadCalls++
	out := make([]channels.CommittedReadResult, len(reads))
	for i := range reads {
		out[i].Read = channelstore.ReadCommittedResult{
			Messages: append([]channelruntime.Message(nil), c.tailRecords...),
		}
	}
	return out, nil
}

func TestAppWiringConnectsAgentGroupPortsWebhookAndMetrics(t *testing.T) {
	webhookEvents := make(chan string, 16)
	webhookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		webhookEvents <- r.URL.Query().Get("event")
		w.WriteHeader(http.StatusOK)
	}))
	defer webhookSrv.Close()

	cluster := &agentGroupWiringCluster{
		policy: metadb.AgentGroupPolicy{
			ChannelID:                "mission-wire",
			ChannelType:              metadb.ChannelTypeAgentGroup,
			MaxConsecutiveAgentTurns: 1,
			MaxHopDepth:              4,
		},
		members: map[string]metadb.AgentGroupMember{
			"alice":     {ChannelID: "mission-wire", ChannelType: metadb.ChannelTypeAgentGroup, UID: "alice", ActorKind: metadb.AgentActorKindHuman, WakeMode: metadb.AgentWakeModeAlways},
			"agent:bot": {ChannelID: "mission-wire", ChannelType: metadb.ChannelTypeAgentGroup, UID: "agent:bot", ActorKind: metadb.AgentActorKindAgent, WakeMode: metadb.AgentWakeModeTargeted},
		},
		mutVer: 1,
		// Seed 1 prior committed agent turn so cold tail rebuild triggers immediate loop rejection.
		tailRecords: []channelruntime.Message{
			{ChannelID: "mission-wire", ChannelType: frame.ChannelTypeAgentGroup, MessageID: 500, MessageSeq: 5, FromUID: "agent:bot"},
		},
	}

	app, err := newTestApp(t, Config{
		NodeID:        1,
		DataDir:       t.TempDir(),
		API:           APIConfig{ListenAddr: "127.0.0.1:0"},
		Observability: ObservabilityConfig{MetricsEnabled: true},
		Webhook: WebhookConfig{
			HTTPAddr: webhookSrv.URL,
			FocusEvents: []string{
				runtimewebhook.EventAgentLoopLimit,
				runtimewebhook.EventMsgOffline,
			},
			Workers:             1,
			QueueSize:           32,
			OfflineUIDBatchSize: 1,
			RequestTimeout:      2 * time.Second,
			RetryMaxAttempts:    1,
		},
	}, WithCluster(cluster), WithGateway(nil))
	require.NoError(t, err)
	require.NotNil(t, app.channels)
	require.NotNil(t, app.messages)
	require.NotNil(t, app.channelAppends)
	require.NotNil(t, app.webhookAgentLoop)
	require.NotNil(t, app.metrics)
	require.NotNil(t, app.metrics.AgentGroup)

	require.NoError(t, app.Start(context.Background()))
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = app.Stop(stopCtx)
	})

	// 1) Verify API routes for AgentGroup (POST /channel, POST /channel/member_attributes, GET /channel/members, POST /message/event).
	srv, ok := app.api.(*accessapi.Server)
	require.True(t, ok)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/channel", bytes.NewBufferString(`{
		"channel_id":"mission-wire","channel_type":12,"reset":1,
		"agent_group_policy":{"max_consecutive_agent_turns":1,"max_hop_depth":4},
		"member_specs":[{"uid":"alice","role":"human"},{"uid":"agent:bot","role":"agent"}]
	}`))
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/channel/member_attributes", bytes.NewBufferString(`{
		"channel_id":"mission-wire","channel_type":12,
		"updates":[{"uid":"agent:bot","wake_mode":"always"}]
	}`))
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/channel/members?channel_id=mission-wire&channel_type=12&limit=10", nil)
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var membersResp map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &membersResp))
	require.Len(t, membersResp["members"], 2)

	// Explicit empty wake_uids on non-stream.finish must fail closed with HTTP 400.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/message/event", bytes.NewBufferString(`{
		"channel_id":"mission-wire","channel_type":12,"from_uid":"agent:bot",
		"client_msg_no":"s-1","event_id":"e-1","event_type":"stream.delta",
		"payload":{"kind":"text","delta":"hi"},"wake_uids":[]
	}`))
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())

	// 2) Send as agent:bot through wired app.messages -> channelappend rebuilds via AgentGroupTail,
	// rejects with ReasonAgentLoopLimitExceeded, records metrics, and emits agent.loop_limit webhook.
	sendRes, err := app.messages.Send(context.Background(), messageusecase.SendCommand{
		FromUID:     "agent:bot",
		ChannelID:   "mission-wire",
		ChannelType: frame.ChannelTypeAgentGroup,
		ClientMsgNo: "wire-loop-1",
		Payload:     []byte(`{"type":1,"content":"loop"}`),
	})
	require.NoError(t, err)
	require.Equal(t, messageusecase.ReasonAgentLoopLimitExceeded, sendRes.Reason)
	cluster.mu.Lock()
	require.GreaterOrEqual(t, cluster.tailReadCalls, 1, "expected wired AgentGroupTail reader to rebuild guard")
	cluster.mu.Unlock()

	// 3) Verify wireMessageEvents wires StreamFinishOffline + AgentGroupStreamFinishObserver.
	var msgOpts messageusecase.Options
	app.wireMessageEvents(&msgOpts)
	require.NotNil(t, msgOpts.StreamFinishOffline)
	require.NotNil(t, msgOpts.AgentGroupStreamFinishObserver)
	msgOpts.AgentGroupStreamFinishObserver("offline", 2)
	msgOpts.StreamFinishOffline.DispatchStreamFinishOffline(context.Background(), messageusecase.StreamFinishOfflineMessage{
		Base:          messageusecase.SyncedMessage{ChannelID: "mission-wire", ChannelType: frame.ChannelTypeAgentGroup, FromUID: "alice", MessageID: 77, MessageSeq: 9},
		FinishEventID: "fin-1",
		FinishPayload: []byte(`{"snapshot":{"text":"done"}}`),
		OfflineUIDs:   []string{"agent:bot"},
	})

	// Wait for both webhook event types to arrive.
	seenEvents := map[string]bool{}
	deadline := time.After(3 * time.Second)
	for len(seenEvents) < 2 {
		select {
		case evt := <-webhookEvents:
			seenEvents[evt] = true
		case <-deadline:
			t.Fatalf("timed out waiting for agent.loop_limit and msg.offline webhooks; got %v", seenEvents)
		}
	}
	require.True(t, seenEvents[runtimewebhook.EventAgentLoopLimit])
	require.True(t, seenEvents[runtimewebhook.EventMsgOffline])

	// 4) Verify Prometheus registry exports AgentGroup metrics with bounded labels only.
	families, err := app.metrics.Gather()
	require.NoError(t, err)
	requireAppMetricFamily(t, families, "wukongim_agent_group_loop_guard_rebuilds_total")
	requireAppMetricFamily(t, families, "wukongim_agent_group_loop_rejections_total")
	requireAppMetricFamily(t, families, "wukongim_agent_group_stream_finish_wakeups_total")
	for _, fam := range families {
		if fam.GetName() == "wukongim_agent_group_loop_rejections_total" ||
			fam.GetName() == "wukongim_agent_group_loop_guard_rebuilds_total" ||
			fam.GetName() == "wukongim_agent_group_stream_finish_wakeups_total" {
			for _, m := range fam.GetMetric() {
				for _, lp := range m.GetLabel() {
					require.NotContains(t, []string{"channel_id", "uid", "trace_id"}, lp.GetName())
				}
			}
		}
	}
}
