//go:build e2e

package bench_churn

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/bench/planner"
	"github.com/WuKongIM/WuKongIM/internal/bench/target"
	"github.com/WuKongIM/WuKongIM/internal/bench/worker"
	"github.com/WuKongIM/WuKongIM/pkg/bench/model"
	"github.com/WuKongIM/WuKongIM/pkg/client"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/test/e2e/suite"
	"github.com/stretchr/testify/require"
)

func TestIdentitySwapKeepsReplacementUserInGroup(t *testing.T) {
	cluster := startAuthenticatedBenchCluster(t)
	node := cluster.MustNode(1)

	scenario := model.Scenario{
		Version: "wkbench/v1",
		Run: model.RunConfig{
			ID: "e2e-bench-churn", Duration: 2 * time.Second, Cooldown: 5 * time.Second, FailFast: true,
		},
		Identity: model.IdentityConfig{
			TotalUsers: 4, UIDPrefix: "churn-u", DevicePrefix: "churn-d", ClientMsgPrefix: "churn-msg",
			Token: model.TokenConfig{Mode: "bench_api"},
		},
		Online: model.OnlineConfig{
			TotalUsers: 2, ConnectRate: model.Rate{PerSecond: 100}, GatewayBalance: "round_robin",
			Churn: model.ChurnConfig{
				Enabled: true, Interval: time.Second, Ratio: 0.5, SameUserRatio: 0, IdentitySwapRatio: 1,
			},
		},
		Channels: model.ChannelsConfig{Profiles: []model.ChannelProfile{{
			Name: "group-a", ChannelType: model.ChannelTypeGroup, Count: 1,
			Members: model.MembersConfig{Count: 2, Pick: "deterministic_hash", Overlap: "disallowed"},
			Online:  model.ChannelOnlineConfig{MemberRatio: 1},
			Shard:   model.ShardConfig{Mode: "hash"},
			Prepare: model.ChannelPrepareConfig{SubscribersBatchSize: 100},
		}}},
		Messages: model.MessagesConfig{
			Payload: model.PayloadConfig{SizeBytes: 32, Mode: "deterministic"},
			Traffic: []model.TrafficConfig{{
				Name: "group-send", ChannelRef: "group-a", RatePerChannel: model.Rate{PerSecond: 10},
				Concurrency: 4, AckTimeout: 3 * time.Second, SenderPick: "round_robin",
				Verify: model.VerifyConfig{Recv: model.RecvVerifyConfig{Mode: "none"}},
			}},
		},
	}
	workerConfig := model.Worker{ID: "worker-a", Weight: 1}
	plan, err := planner.Build(scenario, []model.Worker{workerConfig})
	require.NoError(t, err)
	assignment := worker.Assignment{
		RunID: scenario.Run.ID, WorkerID: workerConfig.ID,
		Target: model.Target{
			API:      model.TargetAPIConfig{Addrs: []string{"http://" + node.APIAddr()}},
			BenchAPI: model.BenchAPIConfig{Enabled: true, Addrs: []string{"http://" + node.APIAddr()}},
			Gateway:  model.TargetGatewayConfig{TCP: model.TargetGatewayTCPConfig{Addrs: []string{node.GatewayAddr()}}},
		},
		Scenario: scenario,
		Plan:     plan.Workers[workerConfig.ID],
	}

	runner := worker.NewDefaultWorkloadRunner(nil)
	runner.(worker.AssignmentStarter).BeginAssignment(assignment)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, runner.Prepare(ctx, assignment))
	require.NoError(t, runner.Connect(ctx, assignment))
	require.NoError(t, runner.Run(ctx, assignment))
	require.Equal(t, uint64(1), runner.(worker.MetricsReporter).MetricsSnapshot().Counters["churn_window_total"])
	require.NoError(t, runner.Cooldown(ctx, assignment))
}

// startAuthenticatedBenchCluster leaves CONNECT validation to real prepared
// sessions after all three Product HTTP surfaces report readiness.
func startAuthenticatedBenchCluster(t *testing.T) *suite.StartedCluster {
	t.Helper()
	var options []suite.Option
	for nodeID := uint64(1); nodeID <= 3; nodeID++ {
		options = append(options, suite.WithNodeConfigOverrides(nodeID, map[string]string{
			"WK_BENCH_API_ENABLE": "true", "WK_BENCH_API_MAX_BATCH_SIZE": "100",
			"WK_GATEWAY_TOKEN_AUTH_ON": "true", "WK_CLUSTER_HASH_SLOT_COUNT": "256",
			"WK_CLUSTER_SLOT_REPLICA_N": "2",
		}))
	}
	cluster := suite.New(t).StartThreeNodeCluster(options...)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, cluster.WaitHTTPReady(ctx), cluster.DumpDiagnostics())
	return cluster
}

func TestBenchTokensAuthenticateAcrossNodes(t *testing.T) {
	cluster := startAuthenticatedBenchCluster(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	api := target.NewClient(target.Config{APIAddrs: []string{"http://" + cluster.MustNode(1).APIAddr()}})
	const uid = "e2e-bench-token-user"
	previousToken := "wrong-token"
	for index, token := range []string{"e2e-bench-connect-token", "e2e-bench-rotated-token"} {
		require.NoError(t, api.UpsertTokens(ctx, model.BatchTokensRequest{
			RunID: "e2e-bench-token", BatchID: "prepare-" + strconv.Itoa(index), Upsert: true,
			Users: []model.UserTokenItem{{UID: uid, Token: token}},
		}))
		for _, nodeID := range []uint64{1, 2, 3} {
			connect := func(credential string) error {
				conn, err := client.New(client.Config{Addr: cluster.MustNode(nodeID).GatewayAddr(), OperationTimeout: 5 * time.Second})
				if err != nil {
					return err
				}
				defer conn.Close()
				_, err = conn.Connect(ctx, client.ConnectOptions{UID: uid, DeviceID: "e2e-bench-device", Token: credential})
				return err
			}
			require.NoError(t, connect(token), "persisted token must authenticate immediately on every ingress, including a non-replica")
			require.EqualError(t, connect(previousToken), "client: connack reason=ReasonAuthFail")
		}
		previousToken = token
	}
}

func TestBenchTokensBatchThroughputAndDurableMessages(t *testing.T) {
	var options []suite.Option
	for nodeID := uint64(1); nodeID <= 3; nodeID++ {
		options = append(options, suite.WithNodeConfigOverrides(nodeID, map[string]string{
			"WK_BENCH_API_ENABLE":          "true",
			"WK_BENCH_API_MAX_BATCH_SIZE":  "1000",
			"WK_GATEWAY_TOKEN_AUTH_ON":     "true",
			"WK_CLUSTER_HASH_SLOT_COUNT":   "256",
			"WK_CLUSTER_SLOT_REPLICA_N":    "3",
			"WK_CLUSTER_CHANNEL_REPLICA_N": "3",
		}))
	}
	cluster := suite.New(t).StartThreeNodeCluster(options...)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	require.NoError(t, cluster.WaitHTTPReady(ctx), cluster.DumpDiagnostics())

	const totalUsers = 2000
	scenario := model.Scenario{
		Version: "wkbench/v1",
		Run: model.RunConfig{
			ID: "e2e-bench-tokens-batch", Duration: time.Second, Cooldown: 2 * time.Second, FailFast: true,
		},
		Prepare: model.PrepareConfig{Concurrency: 4},
		Identity: model.IdentityConfig{
			TotalUsers: totalUsers, UIDPrefix: "batch-u", DevicePrefix: "batch-d", ClientMsgPrefix: "batch-msg",
			Token: model.TokenConfig{Mode: "bench_api"},
		},
		Online: model.OnlineConfig{
			TotalUsers: totalUsers, ConnectRate: model.Rate{PerSecond: 1000}, GatewayBalance: "round_robin",
		},
		Messages: model.MessagesConfig{
			Payload: model.PayloadConfig{SizeBytes: 32, Mode: "deterministic"},
		},
	}
	workerCfg := model.Worker{ID: "worker-1", Weight: 1}
	plan, err := planner.Build(scenario, []model.Worker{workerCfg})
	require.NoError(t, err)
	apiAddrs := []string{
		"http://" + cluster.MustNode(1).APIAddr(),
		"http://" + cluster.MustNode(2).APIAddr(),
		"http://" + cluster.MustNode(3).APIAddr(),
	}
	assignment := worker.Assignment{
		RunID: scenario.Run.ID, WorkerID: workerCfg.ID,
		Target: model.Target{
			API:      model.TargetAPIConfig{Addrs: apiAddrs},
			BenchAPI: model.BenchAPIConfig{Enabled: true, Addrs: apiAddrs},
			Gateway:  model.TargetGatewayConfig{TCP: model.TargetGatewayTCPConfig{Addrs: []string{cluster.MustNode(1).GatewayAddr()}}},
		},
		Scenario: scenario,
		Plan:     plan.Workers[workerCfg.ID],
	}

	runner := worker.NewDefaultWorkloadRunner(nil)
	runner.(worker.AssignmentStarter).BeginAssignment(assignment)
	prepStart := time.Now()
	require.NoError(t, runner.Prepare(ctx, assignment))
	prepDuration := time.Since(prepStart)
	usersPerSec := float64(totalUsers) / prepDuration.Seconds()

	// Verify immediate cross-node WKProto auth across all three nodes on sampled users.
	for _, idx := range []int{0, 499, 999, 1499, 1999} {
		uid := fmt.Sprintf("batch-u-%d", idx)
		tok := fmt.Sprintf("bench-token-%s", uid)
		nodeID := uint64(idx%3 + 1)
		conn, err := client.New(client.Config{Addr: cluster.MustNode(nodeID).GatewayAddr(), OperationTimeout: 5 * time.Second})
		require.NoError(t, err)
		_, err = conn.Connect(ctx, client.ConnectOptions{UID: uid, DeviceID: fmt.Sprintf("batch-d-%d", idx), Token: tok})
		_ = conn.Close()
		require.NoError(t, err, "uid=%s node=%d must authenticate immediately", uid, nodeID)
	}

	// Send durable 1.5 KiB messages (above the 512B value-separation threshold) across nodes and verify restart survival.
	senderConn, err := client.New(client.Config{Addr: cluster.MustNode(1).GatewayAddr(), OperationTimeout: 10 * time.Second})
	require.NoError(t, err)
	defer senderConn.Close()
	_, err = senderConn.Connect(ctx, client.ConnectOptions{UID: "batch-u-0", DeviceID: "batch-d-0", Token: "bench-token-batch-u-0"})
	require.NoError(t, err)

	receiverConn, err := client.New(client.Config{Addr: cluster.MustNode(2).GatewayAddr(), OperationTimeout: 10 * time.Second})
	require.NoError(t, err)
	defer receiverConn.Close()
	_, err = receiverConn.Connect(ctx, client.ConnectOptions{UID: "batch-u-1", DeviceID: "batch-d-1", Token: "bench-token-batch-u-1"})
	require.NoError(t, err)

	const msgCount = 16
	sentPayloads := make([][]byte, msgCount)
	for i := 0; i < msgCount; i++ {
		payload := make([]byte, 1536)
		_, _ = rand.Read(payload)
		sentPayloads[i] = payload
		ack, err := senderConn.Send(ctx, client.Message{
			ChannelID:   "batch-u-1",
			ChannelType: frame.ChannelTypePerson,
			ClientMsgNo: fmt.Sprintf("e2e-valsep-msg-%03d", i),
			Payload:     payload,
		})
		require.NoError(t, err)
		require.Equal(t, frame.ReasonSuccess, ack.ReasonCode)
	}
	_ = senderConn.Close()
	_ = receiverConn.Close()

	// Restart node 1 and verify both batch-provisioned tokens and 1.5 KiB messages survive intact.
	require.NoError(t, cluster.RestartNode(1))
	require.NoError(t, cluster.WaitHTTPReady(ctx), cluster.DumpDiagnostics())

	recheckConn, err := client.New(client.Config{Addr: cluster.MustNode(1).GatewayAddr(), OperationTimeout: 10 * time.Second})
	require.NoError(t, err)
	_, err = recheckConn.Connect(ctx, client.ConnectOptions{UID: "batch-u-1999", DeviceID: "batch-d-1999", Token: "bench-token-batch-u-1999"})
	_ = recheckConn.Close()
	require.NoError(t, err, "batch-provisioned token must survive node restart")

	var syncResp struct {
		Messages []struct {
			MessageSeq uint64 `json:"message_seq"`
			Payload    []byte `json:"payload"`
		} `json:"messages"`
	}
	_, err = suite.PostJSON(ctx, "http://"+cluster.MustNode(1).APIAddr()+"/channel/messagesync", map[string]any{
		"login_uid":         "batch-u-1",
		"channel_id":        "batch-u-0",
		"channel_type":      frame.ChannelTypePerson,
		"start_message_seq": 1,
		"end_message_seq":   0,
		"limit":             msgCount + 10,
		"pull_mode":         1,
	}, &syncResp)
	require.NoError(t, err)
	require.Len(t, syncResp.Messages, msgCount)
	for i, msg := range syncResp.Messages {
		require.True(t, bytes.Equal(msg.Payload, sentPayloads[i]), "message %d payload mismatch after restart", i)
	}

	t.Logf("batch token prepare: users=%d elapsed=%s rate=%.1f users/s", totalUsers, prepDuration.Round(time.Millisecond), usersPerSec)
	if reportPath := os.Getenv("WK_E2E_BENCH_CHURN_REPORT"); reportPath != "" {
		report := map[string]any{
			"total_users":         totalUsers,
			"prepare_duration_ms": float64(prepDuration.Microseconds()) / 1000.0,
			"users_per_second":    usersPerSec,
			"durable_1536b_msgs":  msgCount,
			"restart_verified":    true,
		}
		require.NoError(t, os.MkdirAll(filepath.Dir(reportPath), 0o755))
		encoded, err := json.MarshalIndent(report, "", "  ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(reportPath, append(encoded, '\n'), 0o644))
	}
}
