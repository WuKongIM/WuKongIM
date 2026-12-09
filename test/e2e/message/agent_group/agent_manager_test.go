//go:build e2e

package agent_group_e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/test/e2e/suite"
	"github.com/stretchr/testify/require"
)

func TestManagerAgentGroupObservabilityAndControlWithRealCluster(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	managerUsers, err := json.Marshal([]map[string]any{{
		"username": e2eManagerUser,
		"password": e2eManagerPass,
		"permissions": []map[string]any{
			{"resource": "cluster.channel", "actions": []string{"r", "w"}},
		},
	}})
	require.NoError(t, err)

	cluster := suite.New(t).StartStaticCluster(1,
		suite.WithWebSocketGateway(),
		suite.WithManagerHTTP(),
		suite.WithNodeConfigOverrides(1, map[string]string{
			"WK_CLUSTER_HASH_SLOT_COUNT":    "256",
			"WK_CLUSTER_INITIAL_SLOT_COUNT": "8",
			"WK_CLUSTER_CHANNEL_REPLICA_N":  "1",
			"WK_MANAGER_AUTH_ON":            "true",
			"WK_MANAGER_JWT_SECRET":         "agent-group-e2e-jwt-secret-0123456789",
			"WK_MANAGER_USERS":              string(managerUsers),
		}),
	)
	require.NoError(t, cluster.WaitClusterReady(ctx))
	node := cluster.MustNode(1)
	apiBase := "http://" + node.APIAddr()
	mgrAddr := node.ManagerAddr()
	mgrBase := "http://" + mgrAddr

	info := agentGroupSuiteInfo{Name: "manager_agent_group_observability", Nodes: 1}
	defer func() {
		recordSuiteReport(t, info)
	}()

	mgrToken := loginManager(t, ctx, mgrAddr)

	// 1) Create an AgentGroup (12) with max_consecutive_agent_turns=2 via Product HTTP.
	const roomID = "mgr-obs-room-1"
	_, err = suite.PostJSON(ctx, apiBase+"/channel", map[string]any{
		"channel_id":   roomID,
		"channel_type": frame.ChannelTypeAgentGroup,
		"reset":        1,
		"agent_group_policy": map[string]any{
			"max_consecutive_agent_turns": 2,
			"max_hop_depth":               4,
		},
		"member_specs": []map[string]any{
			{"uid": "alice", "role": "human"},
			{"uid": "agent_planner", "role": "coordinator"},
			{"uid": "agent_coder", "role": "agent"},
		},
	}, nil)
	require.NoError(t, err)

	// 2) Send 1 human message + 2 consecutive agent turns -> triggers soft-freeze at turn 2!
	humanSend := sendHTTP(t, ctx, node.APIAddr(), map[string]any{
		"from_uid":      "alice",
		"channel_id":    roomID,
		"channel_type":  frame.ChannelTypeAgentGroup,
		"client_msg_no": "mgr-obs-h1",
		"payload":       b64Text("Kick off login rate limit task"),
		"agent_routing": map[string]any{
			"wake_uids": []string{"agent_planner"},
			"trace_id":  "tr-mgr-obs-1",
		},
	})
	require.Equal(t, reasonSuccess, humanSend.Reason)
	require.Positive(t, humanSend.MessageID)
	humanMsgIDStr := fmt.Sprintf("%d", humanSend.MessageID)

	a1Send := sendHTTP(t, ctx, node.APIAddr(), map[string]any{
		"from_uid":      "agent_planner",
		"channel_id":    roomID,
		"channel_type":  frame.ChannelTypeAgentGroup,
		"client_msg_no": "mgr-obs-a1",
		"payload":       b64Text("Step 1 plan ready"),
		"agent_routing": map[string]any{
			"wake_uids":        []string{"agent_coder"},
			"trace_id":         "tr-mgr-obs-1",
			"causation_msg_id": humanMsgIDStr,
		},
	})
	require.Equal(t, reasonSuccess, a1Send.Reason)

	a2Send := sendHTTP(t, ctx, node.APIAddr(), map[string]any{
		"from_uid":      "agent_coder",
		"channel_id":    roomID,
		"channel_type":  frame.ChannelTypeAgentGroup,
		"client_msg_no": "mgr-obs-a2",
		"payload":       b64Text("Step 2 patch ready"),
		"agent_routing": map[string]any{
			"wake_uids":        []string{"agent_planner"},
			"trace_id":         "tr-mgr-obs-1",
			"causation_msg_id": fmt.Sprintf("%d", a1Send.MessageID),
		},
	})
	require.Equal(t, reasonSuccess, a2Send.Reason)

	// Confirm 3rd agent turn is rejected with reason 31 (soft-frozen).
	a3Send := sendHTTP(t, ctx, node.APIAddr(), map[string]any{
		"from_uid":      "agent_planner",
		"channel_id":    roomID,
		"channel_type":  frame.ChannelTypeAgentGroup,
		"client_msg_no": "mgr-obs-a3-blocked",
		"payload":       b64Text("Should freeze"),
	})
	require.Equal(t, reasonAgentLoopLimitExceeded, a3Send.Reason)

	// 3) Manager Inspect API must report consecutive_agent_turns=2, soft_frozen=true, last_human_seq=1, and 3 members!
	var inspect struct {
		ChannelID string `json:"channel_id"`
		Policy    struct {
			MaxConsecutiveAgentTurns uint16 `json:"max_consecutive_agent_turns"`
			MaxHopDepth              uint16 `json:"max_hop_depth"`
		} `json:"policy"`
		Guard struct {
			ConsecutiveAgentTurns uint16 `json:"consecutive_agent_turns"`
			LastHumanSeq          uint64 `json:"last_human_seq"`
			SoftFrozen            bool   `json:"soft_frozen"`
			RemainingAgentTurns   uint16 `json:"remaining_agent_turns"`
		} `json:"guard"`
		Summary struct {
			TotalMembers  int `json:"total_members"`
			HumanCount    int `json:"human_count"`
			AgentCount    int `json:"agent_count"`
			AlwaysCount   int `json:"always_count"`
			TargetedCount int `json:"targeted_count"`
		} `json:"summary"`
		Members []struct {
			UID       string `json:"uid"`
			ActorKind string `json:"actor_kind"`
			WakeMode  string `json:"wake_mode"`
			ReadOnly  bool   `json:"read_only"`
		} `json:"members"`
	}
	require.NoError(t, managerAuthedRequest(ctx, http.MethodGet, fmt.Sprintf("%s/manager/channels/12/%s/agent-group", mgrBase, roomID), mgrToken, nil, &inspect))
	require.Equal(t, roomID, inspect.ChannelID)
	require.Equal(t, uint16(2), inspect.Policy.MaxConsecutiveAgentTurns)
	require.Equal(t, uint16(2), inspect.Guard.ConsecutiveAgentTurns)
	require.True(t, inspect.Guard.SoftFrozen)
	require.Equal(t, uint16(0), inspect.Guard.RemainingAgentTurns)
	require.Equal(t, 3, inspect.Summary.TotalMembers)
	require.Equal(t, 1, inspect.Summary.HumanCount)
	require.Equal(t, 2, inspect.Summary.AgentCount)
	info.Checks = append(info.Checks, "Manager_inspect_reports_soft_freeze_and_member_summary")

	// 4) Manager PATCH policy raises max_consecutive_agent_turns to 5 -> soft_frozen clears and last_human_seq=1 is observed!
	require.NoError(t, managerAuthedRequest(ctx, http.MethodPatch, fmt.Sprintf("%s/manager/channels/12/%s/agent-group/policy", mgrBase, roomID), mgrToken, map[string]any{
		"max_consecutive_agent_turns": 5,
		"max_hop_depth":               6,
	}, nil))
	require.NoError(t, managerAuthedRequest(ctx, http.MethodGet, fmt.Sprintf("%s/manager/channels/12/%s/agent-group", mgrBase, roomID), mgrToken, nil, &inspect))
	require.False(t, inspect.Guard.SoftFrozen)
	require.Equal(t, uint64(1), inspect.Guard.LastHumanSeq)
	require.Equal(t, uint16(3), inspect.Guard.RemainingAgentTurns)
	info.Checks = append(info.Checks, "Manager_policy_patch_lifts_soft_freeze")

	// 5) Manager member-attributes update + members/add!
	require.NoError(t, managerAuthedRequest(ctx, http.MethodPost, fmt.Sprintf("%s/manager/channels/12/%s/agent-group/member-attributes", mgrBase, roomID), mgrToken, map[string]any{
		"updates": []map[string]any{
			{"uid": "agent_coder", "wake_mode": "always", "read_only": true},
		},
	}, nil))
	require.NoError(t, managerAuthedRequest(ctx, http.MethodPost, fmt.Sprintf("%s/manager/channels/12/%s/agent-group/members/add", mgrBase, roomID), mgrToken, map[string]any{
		"member_specs": []map[string]any{
			{"uid": "agent_reviewer", "role": "agent"},
		},
	}, nil))
	require.NoError(t, managerAuthedRequest(ctx, http.MethodGet, fmt.Sprintf("%s/manager/channels/12/%s/agent-group", mgrBase, roomID), mgrToken, nil, &inspect))
	require.Equal(t, 4, inspect.Summary.TotalMembers)
	foundCoderUpdated := false
	for _, m := range inspect.Members {
		if m.UID == "agent_coder" && m.WakeMode == "always" && m.ReadOnly {
			foundCoderUpdated = true
		}
	}
	require.True(t, foundCoderUpdated, "agent_coder attributes must be updated via Manager")
	info.Checks = append(info.Checks, "Manager_member_attributes_and_add_members")

	// 6) Manager GET /manager/messages exposes persisted agent_routing for trace chain reconstruction!
	var msgPage struct {
		Items []struct {
			MessageID    string `json:"message_id"`
			FromUID      string `json:"from_uid"`
			AgentRouting *struct {
				TraceID        string   `json:"trace_id"`
				CausationMsgID string   `json:"causation_msg_id"`
				HopDepth       uint16   `json:"hop_depth"`
				WakeUIDs       []string `json:"wake_uids"`
			} `json:"agent_routing"`
		} `json:"items"`
	}
	require.NoError(t, managerAuthedRequest(ctx, http.MethodGet, fmt.Sprintf("%s/manager/messages?channel_id=%s&channel_type=12&limit=20", mgrBase, roomID), mgrToken, nil, &msgPage))
	tracedCount := 0
	for _, m := range msgPage.Items {
		if m.AgentRouting != nil && m.AgentRouting.TraceID == "tr-mgr-obs-1" {
			tracedCount++
		}
	}
	require.Equal(t, 3, tracedCount, "expected all 3 traced messages with agent_routing in /manager/messages")
	info.Checks = append(info.Checks, "Manager_messages_expose_agent_routing_trace_chain")

	// 7) Verify embedded Manager SPA serves /business/agent-groups route.
	spaResp, err := http.Get(mgrBase + "/business/agent-groups")
	require.NoError(t, err)
	_ = spaResp.Body.Close()
	require.Equal(t, http.StatusOK, spaResp.StatusCode)
	info.Checks = append(info.Checks, "Manager_embedded_spa_serves_agent_groups_route")

	info.Passed = true
}
