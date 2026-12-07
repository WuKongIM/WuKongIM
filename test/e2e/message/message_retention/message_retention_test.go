//go:build e2e

package message_retention

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	channel "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/test/e2e/suite"
	"github.com/stretchr/testify/require"
)

// A Manager ingress outside the Channel replica set must return the same
// committed page as its replicas, without requiring a local message store.
func TestManagerMessageHistoryThroughNonReplicaIngress(t *testing.T) {
	s := suite.New(t)
	opts := []suite.Option{suite.WithManagerHTTP()}
	for nodeID := uint64(1); nodeID <= 3; nodeID++ {
		opts = append(opts, suite.WithNodeConfigOverrides(nodeID, map[string]string{
			"WK_CLUSTER_SLOT_REPLICA_N":    "2",
			"WK_CLUSTER_CHANNEL_REPLICA_N": "2",
		}))
	}
	cluster := s.StartThreeNodeCluster(opts...)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, cluster.WaitHTTPReady(ctx), cluster.DumpDiagnostics())
	const channelID = "e2e-manager-non-replica"
	messages := appendGroupMessages(t, cluster.MustNode(1), channelID, frame.ChannelTypeGroup, 3)
	meta := suite.RequireChannelRuntimeMetaEventually(t, cluster, cluster.MustNode(1), channelID, frame.ChannelTypeGroup, 10*time.Second)
	require.Len(t, meta.Replicas, 2)
	want := []uint64{messages[2].Seq, messages[1].Seq, messages[0].Seq}
	pages := make(map[uint64][]uint64)
	var nonReplica uint64
	for _, node := range cluster.Nodes {
		isReplica := false
		for _, replica := range meta.Replicas {
			isReplica = isReplica || replica == node.Spec.ID
		}
		if !isReplica {
			nonReplica = node.Spec.ID
		}
		requireManagerMessageSeqsEventually(t, cluster, node, channelID, frame.ChannelTypeGroup, want)
		seqs, err := managerMessageSeqs(ctx, node, channelID, frame.ChannelTypeGroup)
		require.NoError(t, err)
		require.Equal(t, want, seqs)
		pages[node.Spec.ID] = seqs
	}
	require.NotZero(t, nonReplica)
	evidence, err := json.Marshal(map[string]any{
		"channel_id": channelID, "leader": meta.Leader, "replicas": meta.Replicas,
		"non_replica_ingress": nonReplica, "message_sequences_by_ingress": pages,
	})
	require.NoError(t, err)
	t.Logf("manager_non_replica_history=%s", evidence)
}

func TestThreeNodeManagerRetentionForwardsAndSurvivesLeaderRestart(t *testing.T) {
	s := suite.New(t)
	cluster := s.StartThreeNodeCluster(
		suite.WithManagerHTTP(),
		retentionGCConfig(1),
		retentionGCConfig(2),
		retentionGCConfig(3),
	)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, cluster.WaitClusterReady(ctx), cluster.DumpDiagnostics())

	const (
		channelID   = "e2e-message-retention-group"
		channelType = frame.ChannelTypeGroup
	)
	messages := appendGroupMessages(t, cluster.MustNode(1), channelID, channelType, 3)
	require.Len(t, messages, 3)
	seqs := sentMessageSeqs(messages)
	for _, node := range cluster.Nodes {
		requireManagerMessageSeqsEventually(t, cluster, node, channelID, channelType, []uint64{seqs[2], seqs[1], seqs[0]})
	}

	meta := suite.RequireChannelRuntimeMetaEventually(t, cluster, cluster.MustNode(1), channelID, channelType, 10*time.Second)
	require.NotZero(t, meta.Leader, cluster.DumpDiagnostics())
	origin := firstNonLeaderNode(t, cluster, meta.Leader)

	retention := advanceMessageRetentionEventually(t, cluster, origin, channelID, channelType, seqs[1])
	require.Equal(t, "advanced", retention.Status, cluster.DumpDiagnostics())
	require.Equal(t, seqs[1], retention.AdvancedThroughSeq, cluster.DumpDiagnostics())
	require.Equal(t, seqs[1]+1, retention.MinAvailableSeq, cluster.DumpDiagnostics())

	for _, node := range cluster.Nodes {
		requireManagerMessageSeqsEventually(t, cluster, node, channelID, channelType, []uint64{seqs[2]})
	}

	time.Sleep(1500 * time.Millisecond)
	restartNodeWithInspection(t, cluster, meta.Leader, func(node suite.StartedNode) {
		requirePhysicalRetentionApplied(t, node, channelID, channelType, messages[:2], messages[2])
	})
	requireManagerMessageSeqsEventually(t, cluster, *cluster.MustNode(meta.Leader), channelID, channelType, []uint64{seqs[2]})
	recoveredMeta := requireChannelWritableEventually(t, cluster, cluster.MustNode(1), channelID, channelType, meta.LeaderEpoch, 45*time.Second)
	t.Logf("post-restart channel writable: leader=%d leader_epoch=%d", recoveredMeta.Leader, recoveredMeta.LeaderEpoch)

	afterRestart := appendGroupMessages(t, cluster.MustNode(1), channelID, channelType, 1)[0]
	require.Greater(t, afterRestart.Seq, seqs[2], cluster.DumpDiagnostics())
	t.Logf("post-restart send committed: message_id=%d message_seq=%d", afterRestart.ID, afterRestart.Seq)
	for _, node := range cluster.Nodes {
		requireManagerMessageSeqsEventually(t, cluster, node, channelID, channelType, []uint64{afterRestart.Seq, seqs[2]})
		t.Logf("post-restart message_seq=%d visible on node %d", afterRestart.Seq, node.Spec.ID)
	}
}

func retentionGCConfig(nodeID uint64) suite.Option {
	return suite.WithNodeConfigOverrides(nodeID, map[string]string{
		"WK_CHANNEL_MESSAGE_RETENTION_PHYSICAL_GC_ENABLE": "true",
		"WK_CHANNEL_MESSAGE_RETENTION_SCAN_INTERVAL":      "100ms",
		"WK_CHANNEL_MESSAGE_RETENTION_CHANNEL_BATCH_SIZE": "16",
		"WK_CHANNEL_MESSAGE_RETENTION_MAX_TRIM_MESSAGES":  "10",
	})
}

type sentMessage struct {
	ID  uint64
	Seq uint64
}

func appendGroupMessages(t *testing.T, node *suite.StartedNode, channelID string, channelType uint8, count int) []sentMessage {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, suite.PostChannel(ctx, node.APIAddr(), map[string]any{
		"channel_id":   channelID,
		"channel_type": channelType,
		"subscribers":  []string{"retention-sender", "retention-member-a", "retention-member-b"},
	}), node.DumpDiagnostics())

	messages := make([]sentMessage, 0, count)
	for i := 1; i <= count; i++ {
		clientMsgNo := fmt.Sprintf("retention-%d-%d", time.Now().UnixNano(), i)
		payload := fmt.Sprintf("retention payload %d", i)
		body := map[string]any{
			"from_uid":      "retention-sender",
			"channel_id":    channelID,
			"channel_type":  channelType,
			"client_msg_no": clientMsgNo,
			"payload":       base64.StdEncoding.EncodeToString([]byte(payload)),
		}
		resp, err := suite.PostMessageSendEventually(ctx, node.APIAddr(), body)
		require.NoError(t, err, node.DumpDiagnostics())
		require.Equal(t, uint8(frame.ReasonSuccess), resp.Reason, node.DumpDiagnostics())
		require.NotZero(t, resp.MessageID)
		require.NotZero(t, resp.MessageSeq)
		messages = append(messages, sentMessage{ID: uint64(resp.MessageID), Seq: resp.MessageSeq})
	}
	return messages
}

func sentMessageSeqs(messages []sentMessage) []uint64 {
	seqs := make([]uint64, 0, len(messages))
	for _, msg := range messages {
		seqs = append(seqs, msg.Seq)
	}
	return seqs
}

type managerMessagePage struct {
	Items []managerMessageItem `json:"items"`
}

type managerMessageItem struct {
	MessageSeq  uint64 `json:"message_seq"`
	ClientMsgNo string `json:"client_msg_no"`
}

func managerMessageSeqs(ctx context.Context, node suite.StartedNode, channelID string, channelType uint8) ([]uint64, error) {
	var page managerMessagePage
	query := url.Values{}
	query.Set("channel_id", channelID)
	query.Set("channel_type", fmt.Sprintf("%d", channelType))
	query.Set("limit", "10")
	_, err := suite.GetJSON(ctx, "http://"+node.ManagerAddr()+"/manager/messages?"+query.Encode(), &page)
	if err != nil {
		return nil, err
	}
	seqs := make([]uint64, 0, len(page.Items))
	for _, item := range page.Items {
		seqs = append(seqs, item.MessageSeq)
	}
	return seqs, nil
}

func requireManagerMessageSeqsEventually(t *testing.T, cluster *suite.StartedCluster, node suite.StartedNode, channelID string, channelType uint8, want []uint64) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	var lastSeqs []uint64
	var lastErr error
	for {
		seqs, err := managerMessageSeqs(ctx, node, channelID, channelType)
		if err == nil {
			lastSeqs = seqs
			if equalSeqs(seqs, want) {
				return
			}
			lastErr = fmt.Errorf("seqs = %v, want %v", seqs, want)
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			t.Fatalf("manager messages on node %d timed out: lastSeqs=%v lastErr=%v\n%s", node.Spec.ID, lastSeqs, lastErr, cluster.DumpDiagnostics())
		case <-ticker.C:
		}
	}
}

func equalSeqs(a, b []uint64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

type channelRuntimeMetaItem = suite.ChannelRuntimeMeta

func runtimeMeta(ctx context.Context, node *suite.StartedNode, channelID string, channelType uint8) (channelRuntimeMetaItem, error) {
	return suite.GetChannelRuntimeMeta(ctx, node, channelID, channelType)
}

func requireChannelWritableEventually(t *testing.T, cluster *suite.StartedCluster, managerNode *suite.StartedNode, channelID string, channelType uint8, minLeaderEpoch uint64, timeout time.Duration) channelRuntimeMetaItem {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	manager := cluster.ManagerClient(t, managerNode.Spec.ID)

	var lastMeta channelRuntimeMetaItem
	var lastNodes suite.NodeListDTO
	var lastErr error
	for {
		meta, err := runtimeMeta(ctx, managerNode, channelID, channelType)
		if err == nil {
			lastMeta = meta
			reqCtx, reqCancel := context.WithTimeout(ctx, 2*time.Second)
			nodes, listErr := manager.ListNodes(reqCtx)
			reqCancel()
			if listErr == nil {
				lastNodes = nodes
				confirmed, confirmErr := runtimeMeta(ctx, managerNode, channelID, channelType)
				if confirmErr != nil {
					lastErr = confirmErr
				} else if confirmed.Leader != meta.Leader || confirmed.LeaderEpoch != meta.LeaderEpoch {
					lastMeta = confirmed
					lastErr = fmt.Errorf("runtime leader changed while checking writability: before=%+v after=%+v", meta, confirmed)
				} else if checkErr := channelWritableEvidence(confirmed, nodes, minLeaderEpoch); checkErr == nil {
					return confirmed
				} else {
					lastMeta = confirmed
					lastErr = checkErr
				}
			} else {
				lastErr = listErr
			}
		} else {
			lastErr = err
		}

		select {
		case <-ctx.Done():
			t.Fatalf("channel %s/%d did not become writable after restart: lastMeta=%+v lastNodes=%+v lastErr=%v\n%s", channelID, channelType, lastMeta, lastNodes, lastErr, cluster.DumpDiagnostics())
		case <-ticker.C:
		}
	}
}

func channelWritableEvidence(meta channelRuntimeMetaItem, nodes suite.NodeListDTO, minLeaderEpoch uint64) error {
	if meta.Status != "active" || meta.Leader == 0 || meta.LeaderEpoch < minLeaderEpoch {
		return fmt.Errorf("runtime meta = %+v, want active leader with leader_epoch >= %d", meta, minLeaderEpoch)
	}
	if meta.WriteFenceToken != "" || meta.ActiveTaskID != "" {
		return fmt.Errorf("runtime meta = %+v, want no write fence or active migration", meta)
	}
	for _, node := range nodes.Items {
		if node.NodeID != meta.Leader {
			continue
		}
		if !node.Membership.Schedulable || !node.Health.Fresh || !node.Health.RuntimeReady || node.Health.Status != "alive" {
			return fmt.Errorf("channel leader %d is not healthy/schedulable: %+v", meta.Leader, node)
		}
		return nil
	}
	return fmt.Errorf("channel leader %d missing from manager node inventory: %+v", meta.Leader, nodes.Items)
}

type retentionResponse struct {
	Status             string `json:"status"`
	AdvancedThroughSeq uint64 `json:"advanced_through_seq"`
	MinAvailableSeq    uint64 `json:"min_available_seq"`
	BlockedReason      string `json:"blocked_reason"`
}

func advanceMessageRetention(t *testing.T, node *suite.StartedNode, channelID string, channelType uint8, throughSeq uint64) retentionResponse {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out retentionResponse
	_, err := suite.PostJSON(ctx, "http://"+node.ManagerAddr()+"/manager/messages/retention", map[string]any{
		"channel_id":   channelID,
		"channel_type": channelType,
		"through_seq":  throughSeq,
	}, &out)
	require.NoError(t, err, node.DumpDiagnostics())
	return out
}

func advanceMessageRetentionEventually(t *testing.T, cluster *suite.StartedCluster, node *suite.StartedNode, channelID string, channelType uint8, throughSeq uint64) retentionResponse {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	var last retentionResponse
	for {
		last = advanceMessageRetention(t, node, channelID, channelType, throughSeq)
		if last.Status == "advanced" {
			return last
		}
		select {
		case <-ctx.Done():
			t.Fatalf("advance retention timed out: last=%+v\n%s", last, cluster.DumpDiagnostics())
		case <-ticker.C:
		}
	}
}

func firstNonLeaderNode(t *testing.T, cluster *suite.StartedCluster, leaderID uint64) *suite.StartedNode {
	t.Helper()
	for i := range cluster.Nodes {
		if cluster.Nodes[i].Spec.ID != leaderID {
			return &cluster.Nodes[i]
		}
	}
	t.Fatalf("no non-leader node found for leader %d", leaderID)
	return nil
}

func restartNodeWithInspection(t *testing.T, cluster *suite.StartedCluster, nodeID uint64, inspect func(suite.StartedNode)) {
	t.Helper()

	node := cluster.MustNode(nodeID)
	require.NotNil(t, node.Process)
	binaryPath := node.Process.BinaryPath
	require.NoError(t, node.Stop())
	if inspect != nil {
		inspect(*node)
	}

	process := &suite.NodeProcess{
		Spec:       node.Spec,
		BinaryPath: binaryPath,
	}
	require.NoError(t, process.Start())
	node.Process = process

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, cluster.WaitClusterReady(ctx), cluster.DumpDiagnostics())
}

func requirePhysicalRetentionApplied(t *testing.T, node suite.StartedNode, channelID string, channelType uint8, retained []sentMessage, suffix sentMessage) {
	t.Helper()

	factory := channelstore.NewMessageDBFactory(filepath.Join(node.Spec.DataDir, "messages"))
	defer func() { require.NoError(t, factory.Close()) }()
	id := channel.ChannelID{ID: channelID, Type: channelType}
	store, err := factory.ChannelStore(channel.ChannelKeyForID(id), id)
	require.NoError(t, err)
	defer func() { require.NoError(t, store.Close()) }()
	lookup, ok := store.(channelstore.MessageLookup)
	require.True(t, ok)

	ctx := context.Background()
	for _, msg := range retained {
		read, err := store.ReadCommitted(ctx, channelstore.ReadCommittedRequest{FromSeq: msg.Seq, MaxSeq: msg.Seq, Limit: 1, MaxBytes: 1024})
		require.NoError(t, err)
		require.Empty(t, read.Messages, "retained seq %d should be physically deleted on node %d", msg.Seq, node.Spec.ID)
		_, found, err := lookup.LookupMessageByID(ctx, msg.ID)
		require.NoError(t, err)
		require.False(t, found, "retained message id %d should be removed from index on node %d", msg.ID, node.Spec.ID)
	}

	read, err := store.ReadCommitted(ctx, channelstore.ReadCommittedRequest{FromSeq: suffix.Seq, MaxSeq: suffix.Seq, Limit: 1, MaxBytes: 1024})
	require.NoError(t, err)
	require.Len(t, read.Messages, 1, "suffix seq %d should remain on node %d", suffix.Seq, node.Spec.ID)
	require.Equal(t, suffix.ID, read.Messages[0].MessageID)
	foundSuffix, found, err := lookup.LookupMessageByID(ctx, suffix.ID)
	require.NoError(t, err)
	require.True(t, found, "suffix message id %d should remain indexed on node %d", suffix.ID, node.Spec.ID)
	require.Equal(t, suffix.Seq, foundSuffix.MessageSeq)
}

func TestSingleNodeClusterColdChannelRetentionAfterRestart(t *testing.T) {
	s := suite.New(t)
	node := s.StartSingleNodeCluster(
		suite.WithManagerHTTP(),
		retentionGCConfig(1),
	)

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	const (
		uidA    = "issue1109-a"
		uidB    = "issue1109-b"
		groupID = "issue1109-group"
	)
	registerE2EUser(t, node, uidA)
	registerE2EUser(t, node, uidB)

	groupMsg := appendGroupMessagesForSubscribers(t, node, groupID, frame.ChannelTypeGroup, []string{uidA, uidB}, uidA, 1)[0]
	personMsg := appendPersonMessage(t, node, uidA, uidB)
	personChannelID := channelid.EncodePersonChannel(uidA, uidB)

	type channelCase struct {
		Name        string
		ChannelID   string
		ChannelType uint8
		Msg         sentMessage
	}
	cases := []channelCase{
		{Name: "group", ChannelID: groupID, ChannelType: frame.ChannelTypeGroup, Msg: groupMsg},
		{Name: "person", ChannelID: personChannelID, ChannelType: frame.ChannelTypePerson, Msg: personMsg},
	}

	type retentionCallRecord struct {
		HTTPStatus int               `json:"http_status"`
		RawBody    string            `json:"raw_body"`
		Response   retentionResponse `json:"response,omitempty"`
		Error      string            `json:"error,omitempty"`
	}
	type channelReport struct {
		ChannelID           string                   `json:"channel_id"`
		ChannelType         uint8                    `json:"channel_type"`
		PreRestartDryRun    retentionCallRecord      `json:"pre_restart_dry_run"`
		PostRestartMeta     suite.ChannelRuntimeMeta `json:"post_restart_meta"`
		PostRestartMsgSeqs  []uint64                 `json:"post_restart_message_seqs"`
		PostRestartDryRun   retentionCallRecord      `json:"post_restart_dry_run"`
		PostRestartAdvance  retentionCallRecord      `json:"post_restart_advance,omitempty"`
		PostGCNextAppendSeq uint64                   `json:"post_gc_next_append_seq,omitempty"`
	}
	report := struct {
		Scenario string                   `json:"scenario"`
		Channels map[string]channelReport `json:"channels"`
	}{
		Scenario: "issue-1109-single-node-restart",
		Channels: make(map[string]channelReport, len(cases)),
	}

	for _, tc := range cases {
		meta, err := suite.GetChannelRuntimeMeta(ctx, node, tc.ChannelID, tc.ChannelType)
		require.NoError(t, err, node.DumpDiagnostics())
		require.Equal(t, "active", meta.Status, node.DumpDiagnostics())

		seqs, err := managerMessageSeqs(ctx, *node, tc.ChannelID, tc.ChannelType)
		require.NoError(t, err, node.DumpDiagnostics())
		require.Equal(t, []uint64{tc.Msg.Seq}, seqs, node.DumpDiagnostics())

		resp, status, rawBody, err := callMessageRetention(ctx, node, tc.ChannelID, tc.ChannelType, tc.Msg.Seq, true)
		require.NoError(t, err, "pre-restart dry_run for %s status=%d body=%s\n%s", tc.Name, status, rawBody, node.DumpDiagnostics())
		require.Equal(t, http.StatusOK, status)
		require.Equal(t, "would_advance", resp.Status)
		require.Equal(t, tc.Msg.Seq, resp.AdvancedThroughSeq)
		require.Equal(t, tc.Msg.Seq+1, resp.MinAvailableSeq)

		report.Channels[tc.Name] = channelReport{
			ChannelID:   tc.ChannelID,
			ChannelType: tc.ChannelType,
			PreRestartDryRun: retentionCallRecord{
				HTTPStatus: status,
				RawBody:    rawBody,
				Response:   resp,
			},
		}
	}

	require.NotNil(t, node.Process)
	binaryPath := node.Process.BinaryPath
	require.NoError(t, node.Restart(binaryPath), node.DumpDiagnostics())
	_, err := node.Process.WaitHTTPReady(ctx, node.APIAddr(), "/readyz")
	require.NoError(t, err, node.DumpDiagnostics())
	_, err = node.Process.WaitHTTPReady(ctx, node.ManagerAddr(), "/manager/auth-status")
	require.NoError(t, err, node.DumpDiagnostics())

	for _, tc := range cases {
		postMeta, metaErr := suite.GetChannelRuntimeMeta(ctx, node, tc.ChannelID, tc.ChannelType)
		require.NoError(t, metaErr, node.DumpDiagnostics())
		require.Equal(t, "active", postMeta.Status, node.DumpDiagnostics())

		postSeqs, seqErr := managerMessageSeqs(ctx, *node, tc.ChannelID, tc.ChannelType)
		require.NoError(t, seqErr, node.DumpDiagnostics())
		require.Equal(t, []uint64{tc.Msg.Seq}, postSeqs, node.DumpDiagnostics())

		postResp, postStatus, postRaw, postErr := callMessageRetention(ctx, node, tc.ChannelID, tc.ChannelType, tc.Msg.Seq, true)
		entry := report.Channels[tc.Name]
		entry.PostRestartMeta = postMeta
		entry.PostRestartMsgSeqs = postSeqs
		entry.PostRestartDryRun = retentionCallRecord{
			HTTPStatus: postStatus,
			RawBody:    postRaw,
			Response:   postResp,
		}
		if postErr != nil {
			entry.PostRestartDryRun.Error = postErr.Error()
		}
		report.Channels[tc.Name] = entry
	}

	reportBytes, err := json.MarshalIndent(report, "", "  ")
	require.NoError(t, err)
	t.Logf("issue1109_single_node_repro=%s", reportBytes)
	if reportPath := os.Getenv("WK_E2E_MESSAGE_RETENTION_REPORT"); reportPath != "" {
		require.NoError(t, os.MkdirAll(filepath.Dir(reportPath), 0o755))
		require.NoError(t, os.WriteFile(reportPath, reportBytes, 0o644))
	}

	for _, tc := range cases {
		entry := report.Channels[tc.Name]
		require.Empty(t, entry.PostRestartDryRun.Error, "post-restart dry_run for %s failed: http_status=%d raw_body=%s", tc.Name, entry.PostRestartDryRun.HTTPStatus, entry.PostRestartDryRun.RawBody)
		require.Equal(t, http.StatusOK, entry.PostRestartDryRun.HTTPStatus, "post-restart dry_run for %s raw_body=%s", tc.Name, entry.PostRestartDryRun.RawBody)
		require.Equal(t, "would_advance", entry.PostRestartDryRun.Response.Status)
		require.Equal(t, tc.Msg.Seq, entry.PostRestartDryRun.Response.AdvancedThroughSeq)
		require.Equal(t, tc.Msg.Seq+1, entry.PostRestartDryRun.Response.MinAvailableSeq)

		applyResp, applyStatus, applyRaw, applyErr := callMessageRetention(ctx, node, tc.ChannelID, tc.ChannelType, tc.Msg.Seq, false)
		require.NoError(t, applyErr, "post-restart advance for %s status=%d body=%s", tc.Name, applyStatus, applyRaw)
		require.Equal(t, http.StatusOK, applyStatus)
		require.Equal(t, "advanced", applyResp.Status)
		entry.PostRestartAdvance = retentionCallRecord{
			HTTPStatus: applyStatus,
			RawBody:    applyRaw,
			Response:   applyResp,
		}
		report.Channels[tc.Name] = entry
	}

	time.Sleep(1500 * time.Millisecond)
	require.NoError(t, node.Stop())
	for _, tc := range cases {
		requirePhysicalMessagesDeleted(t, *node, tc.ChannelID, tc.ChannelType, []sentMessage{tc.Msg})
	}

	// Start node again and verify new appends advance monotonically at seq=2.
	proc := &suite.NodeProcess{Spec: node.Spec, BinaryPath: binaryPath}
	require.NoError(t, proc.Start(), node.DumpDiagnostics())
	node.Process = proc
	_, err = node.Process.WaitHTTPReady(ctx, node.APIAddr(), "/readyz")
	require.NoError(t, err, node.DumpDiagnostics())
	_, err = node.Process.WaitHTTPReady(ctx, node.ManagerAddr(), "/manager/auth-status")
	require.NoError(t, err, node.DumpDiagnostics())

	nextGroup := appendGroupMessagesForSubscribers(t, node, groupID, frame.ChannelTypeGroup, []string{uidA, uidB}, uidA, 1)[0]
	require.Equal(t, groupMsg.Seq+1, nextGroup.Seq, node.DumpDiagnostics())
	nextPerson := appendPersonMessage(t, node, uidA, uidB)
	require.Equal(t, personMsg.Seq+1, nextPerson.Seq, node.DumpDiagnostics())

	groupEntry := report.Channels["group"]
	groupEntry.PostGCNextAppendSeq = nextGroup.Seq
	report.Channels["group"] = groupEntry
	personEntry := report.Channels["person"]
	personEntry.PostGCNextAppendSeq = nextPerson.Seq
	report.Channels["person"] = personEntry

	groupSeqs, err := managerMessageSeqs(ctx, *node, groupID, frame.ChannelTypeGroup)
	require.NoError(t, err, node.DumpDiagnostics())
	require.Equal(t, []uint64{nextGroup.Seq}, groupSeqs)
	personSeqs, err := managerMessageSeqs(ctx, *node, personChannelID, frame.ChannelTypePerson)
	require.NoError(t, err, node.DumpDiagnostics())
	require.Equal(t, []uint64{nextPerson.Seq}, personSeqs)

	finalBytes, err := json.MarshalIndent(report, "", "  ")
	require.NoError(t, err)
	t.Logf("issue1109_single_node_verified=%s", finalBytes)
	if reportPath := os.Getenv("WK_E2E_MESSAGE_RETENTION_REPORT"); reportPath != "" {
		require.NoError(t, os.MkdirAll(filepath.Dir(reportPath), 0o755))
		require.NoError(t, os.WriteFile(reportPath, finalBytes, 0o644))
	}
}

func TestThreeNodeClusterColdChannelPhysicalGCAfterRestart(t *testing.T) {
	s := suite.New(t)
	disabledGCOpts := func(nodeID uint64) suite.Option {
		return suite.WithNodeConfigOverrides(nodeID, map[string]string{
			"WK_CHANNEL_MESSAGE_RETENTION_PHYSICAL_GC_ENABLE": "false",
		})
	}
	cluster := s.StartThreeNodeCluster(
		suite.WithManagerHTTP(),
		disabledGCOpts(1),
		disabledGCOpts(2),
		disabledGCOpts(3),
	)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	require.NoError(t, cluster.WaitClusterReady(ctx), cluster.DumpDiagnostics())

	const (
		channelID      = "issue1109-three-node-cold-gc"
		singleTailChID = "issue1109-three-node-cold-single-tail"
		channelType    = frame.ChannelTypeGroup
	)
	messages := appendGroupMessages(t, cluster.MustNode(1), channelID, channelType, 3)
	require.Len(t, messages, 3)
	seqs := sentMessageSeqs(messages)
	for _, node := range cluster.Nodes {
		requireManagerMessageSeqsEventually(t, cluster, node, channelID, channelType, []uint64{seqs[2], seqs[1], seqs[0]})
	}

	tailMsg := appendGroupMessages(t, cluster.MustNode(1), singleTailChID, channelType, 1)[0]
	for _, node := range cluster.Nodes {
		requireManagerMessageSeqsEventually(t, cluster, node, singleTailChID, channelType, []uint64{tailMsg.Seq})
	}

	meta := suite.RequireChannelRuntimeMetaEventually(t, cluster, cluster.MustNode(1), channelID, channelType, 10*time.Second)
	require.NotZero(t, meta.Leader, cluster.DumpDiagnostics())
	tailMeta := suite.RequireChannelRuntimeMetaEventually(t, cluster, cluster.MustNode(1), singleTailChID, channelType, 10*time.Second)
	require.NotZero(t, tailMeta.Leader, cluster.DumpDiagnostics())

	origin := firstNonLeaderNode(t, cluster, meta.Leader)
	retention := advanceMessageRetentionEventually(t, cluster, origin, channelID, channelType, seqs[1])
	require.Equal(t, "advanced", retention.Status, cluster.DumpDiagnostics())
	require.Equal(t, seqs[1], retention.AdvancedThroughSeq, cluster.DumpDiagnostics())

	require.NotNil(t, cluster.Nodes[0].Process)
	binaryPath := cluster.Nodes[0].Process.BinaryPath
	stopNodesConcurrently(t, cluster.Nodes)

	enableGCOverrides := map[string]string{
		"WK_CHANNEL_MESSAGE_RETENTION_PHYSICAL_GC_ENABLE": "true",
		"WK_CHANNEL_MESSAGE_RETENTION_SCAN_INTERVAL":      "100ms",
		"WK_CHANNEL_MESSAGE_RETENTION_CHANNEL_BATCH_SIZE": "16",
		"WK_CHANNEL_MESSAGE_RETENTION_MAX_TRIM_MESSAGES":  "10",
	}
	require.NoError(t, cluster.ReconfigureStoppedNodes(map[uint64]map[string]string{
		1: enableGCOverrides,
		2: enableGCOverrides,
		3: enableGCOverrides,
	}))
	startNodesConcurrently(t, cluster.Nodes, binaryPath)
	require.NoError(t, cluster.WaitClusterReady(ctx), cluster.DumpDiagnostics())

	// Assert unchanged Leader & LeaderEpoch so all 3/3 nodes truly stay cold without failover activation.
	postMeta, err := suite.GetChannelRuntimeMeta(ctx, cluster.MustNode(meta.Leader), channelID, channelType)
	require.NoError(t, err, cluster.DumpDiagnostics())
	require.Equal(t, meta.Leader, postMeta.Leader, cluster.DumpDiagnostics())
	require.Equal(t, meta.LeaderEpoch, postMeta.LeaderEpoch, cluster.DumpDiagnostics())

	postTailMeta, err := suite.GetChannelRuntimeMeta(ctx, cluster.MustNode(tailMeta.Leader), singleTailChID, channelType)
	require.NoError(t, err, cluster.DumpDiagnostics())
	require.Equal(t, tailMeta.Leader, postTailMeta.Leader, cluster.DumpDiagnostics())
	require.Equal(t, tailMeta.LeaderEpoch, postTailMeta.LeaderEpoch, cluster.DumpDiagnostics())

	// Verify non-leader cold dry_run evaluation returns 200 would_advance on suffix seq=3.
	dryOrigin := firstNonLeaderNode(t, cluster, postMeta.Leader)
	dryResp, dryStatus, dryRaw, dryErr := callMessageRetention(ctx, dryOrigin, channelID, channelType, seqs[2], true)
	require.NoError(t, dryErr, "cold multi-replica dry_run status=%d body=%s\n%s", dryStatus, dryRaw, cluster.DumpDiagnostics())
	require.Equal(t, http.StatusOK, dryStatus)
	require.Equal(t, "would_advance", dryResp.Status)
	require.Equal(t, seqs[2], dryResp.AdvancedThroughSeq)

	// Verify 1-message tail channel (through_seq=1) advances cold from non-leader and trims cleanly on all 3 nodes.
	tailOrigin := firstNonLeaderNode(t, cluster, postTailMeta.Leader)
	tailAdvance := advanceMessageRetentionEventually(t, cluster, tailOrigin, singleTailChID, channelType, tailMsg.Seq)
	require.Equal(t, "advanced", tailAdvance.Status, cluster.DumpDiagnostics())
	require.Equal(t, tailMsg.Seq, tailAdvance.AdvancedThroughSeq, cluster.DumpDiagnostics())

	// Allow GC ticks and follower committed refresh + physical deletion across all 3 cold nodes.
	time.Sleep(2500 * time.Millisecond)

	stopNodesConcurrently(t, cluster.Nodes)

	for _, node := range cluster.Nodes {
		requirePhysicalRetentionApplied(t, node, channelID, channelType, messages[:2], messages[2])
		requirePhysicalMessagesDeleted(t, node, singleTailChID, channelType, []sentMessage{tailMsg})
	}
}

func TestThreeNodeClusterColdChannelRetentionBlockedWhenFollowerOffline(t *testing.T) {
	s := suite.New(t)
	cluster := s.StartThreeNodeCluster(
		suite.WithManagerHTTP(),
		retentionGCConfig(1),
		retentionGCConfig(2),
		retentionGCConfig(3),
	)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	require.NoError(t, cluster.WaitClusterReady(ctx), cluster.DumpDiagnostics())

	const (
		channelID   = "issue1109-three-node-follower-offline"
		channelType = frame.ChannelTypeGroup
	)
	messages := appendGroupMessages(t, cluster.MustNode(1), channelID, channelType, 2)
	require.Len(t, messages, 2)
	seqs := sentMessageSeqs(messages)
	for _, node := range cluster.Nodes {
		requireManagerMessageSeqsEventually(t, cluster, node, channelID, channelType, []uint64{seqs[1], seqs[0]})
	}

	meta := suite.RequireChannelRuntimeMetaEventually(t, cluster, cluster.MustNode(1), channelID, channelType, 10*time.Second)
	require.NotZero(t, meta.Leader, cluster.DumpDiagnostics())

	require.NotNil(t, cluster.Nodes[0].Process)
	binaryPath := cluster.Nodes[0].Process.BinaryPath
	stopNodesConcurrently(t, cluster.Nodes)
	startNodesConcurrently(t, cluster.Nodes, binaryPath)
	require.NoError(t, cluster.WaitClusterReady(ctx), cluster.DumpDiagnostics())

	postMeta, err := suite.GetChannelRuntimeMeta(ctx, cluster.MustNode(meta.Leader), channelID, channelType)
	require.NoError(t, err, cluster.DumpDiagnostics())
	require.Equal(t, meta.Leader, postMeta.Leader, cluster.DumpDiagnostics())
	require.Equal(t, meta.LeaderEpoch, postMeta.LeaderEpoch, cluster.DumpDiagnostics())

	var offlineFollower *suite.StartedNode
	var onlineFollower *suite.StartedNode
	for i := range cluster.Nodes {
		if cluster.Nodes[i].Spec.ID == postMeta.Leader {
			continue
		}
		if offlineFollower == nil {
			offlineFollower = &cluster.Nodes[i]
		} else {
			onlineFollower = &cluster.Nodes[i]
		}
	}
	require.NotNil(t, offlineFollower)
	require.NotNil(t, onlineFollower)

	require.NoError(t, offlineFollower.Stop())

	// Bounded grace ensures cold probe fails closed quickly without hanging RecoveryTimeout.
	// Stopping offlineFollower may also trigger a brief Slot leader election (HTTP 503).
	var (
		blockedResp   retentionResponse
		blockedStatus int
		blockedRaw    string
		blockedErr    error
	)
	require.Eventually(t, func() bool {
		blockedResp, blockedStatus, blockedRaw, blockedErr = callMessageRetention(ctx, onlineFollower, channelID, channelType, seqs[1], false)
		return blockedErr == nil
	}, 15*time.Second, 200*time.Millisecond, "blocked cold retention status=%d body=%s err=%v\n%s", blockedStatus, blockedRaw, blockedErr, cluster.DumpDiagnostics())
	require.Equal(t, http.StatusOK, blockedStatus)
	require.Equal(t, "blocked", blockedResp.Status)
	require.Equal(t, "min_isr_match_offset", blockedResp.BlockedReason)

	// Confirm messages are NOT hidden or trimmed while follower is offline.
	visibleSeqs, err := managerMessageSeqs(ctx, *cluster.MustNode(postMeta.Leader), channelID, channelType)
	require.NoError(t, err)
	require.Equal(t, []uint64{seqs[1], seqs[0]}, visibleSeqs)

	// Bring follower back online; retention should advance and physically clean up all 3 nodes.
	proc := &suite.NodeProcess{Spec: offlineFollower.Spec, BinaryPath: binaryPath}
	require.NoError(t, proc.Start())
	offlineFollower.Process = proc
	_, err = offlineFollower.Process.WaitHTTPReady(ctx, offlineFollower.APIAddr(), "/readyz")
	require.NoError(t, err, cluster.DumpDiagnostics())
	_, err = offlineFollower.Process.WaitHTTPReady(ctx, offlineFollower.ManagerAddr(), "/manager/auth-status")
	require.NoError(t, err, cluster.DumpDiagnostics())

	advanced := advanceMessageRetentionEventually(t, cluster, onlineFollower, channelID, channelType, seqs[1])
	require.Equal(t, "advanced", advanced.Status, cluster.DumpDiagnostics())
	require.Equal(t, seqs[1], advanced.AdvancedThroughSeq, cluster.DumpDiagnostics())

	time.Sleep(2500 * time.Millisecond)
	stopNodesConcurrently(t, cluster.Nodes)
	for _, node := range cluster.Nodes {
		requirePhysicalMessagesDeleted(t, node, channelID, channelType, messages)
	}
}

func stopNodesConcurrently(t *testing.T, nodes []suite.StartedNode) {
	t.Helper()
	var wg sync.WaitGroup
	errs := make([]error, len(nodes))
	for i := range nodes {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = nodes[i].Stop()
		}()
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
}

func startNodesConcurrently(t *testing.T, nodes []suite.StartedNode, binaryPath string) {
	t.Helper()
	var wg sync.WaitGroup
	errs := make([]error, len(nodes))
	for i := range nodes {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			proc := &suite.NodeProcess{
				Spec:       nodes[i].Spec,
				BinaryPath: binaryPath,
			}
			err := proc.Start()
			if err == nil {
				nodes[i].Process = proc
			}
			errs[i] = err
		}()
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
}

type retentionPayloadResponse struct {
	ChannelID           string `json:"channel_id"`
	ChannelType         int64  `json:"channel_type"`
	RequestedThroughSeq uint64 `json:"requested_through_seq"`
	AdvancedThroughSeq  uint64 `json:"advanced_through_seq"`
	MinAvailableSeq     uint64 `json:"min_available_seq"`
	Status              string `json:"status"`
	BlockedReason       string `json:"blocked_reason"`
}

func callMessageRetention(ctx context.Context, node *suite.StartedNode, channelID string, channelType uint8, throughSeq uint64, dryRun bool) (retentionResponse, int, string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	var decoded retentionPayloadResponse
	rawBytes, err := suite.PostJSON(reqCtx, "http://"+node.ManagerAddr()+"/manager/messages/retention", map[string]any{
		"channel_id":   channelID,
		"channel_type": channelType,
		"through_seq":  throughSeq,
		"dry_run":      dryRun,
	}, &decoded)
	if err != nil {
		var statusErr *suite.HTTPStatusError
		if errors.As(err, &statusErr) {
			return retentionResponse{}, statusErr.StatusCode, statusErr.Body, err
		}
		return retentionResponse{}, 0, "", err
	}
	return retentionResponse{
		Status:             decoded.Status,
		AdvancedThroughSeq: decoded.AdvancedThroughSeq,
		MinAvailableSeq:    decoded.MinAvailableSeq,
		BlockedReason:      decoded.BlockedReason,
	}, http.StatusOK, string(rawBytes), nil
}

func registerE2EUser(t *testing.T, node *suite.StartedNode, uid string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, suite.RegisterUserToken(ctx, node.APIAddr(), uid, uid+"-token"), node.DumpDiagnostics())
}

func appendGroupMessagesForSubscribers(t *testing.T, node *suite.StartedNode, channelID string, channelType uint8, subscribers []string, fromUID string, count int) []sentMessage {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, suite.PostChannel(ctx, node.APIAddr(), map[string]any{
		"channel_id":   channelID,
		"channel_type": channelType,
		"subscribers":  subscribers,
	}), node.DumpDiagnostics())

	messages := make([]sentMessage, 0, count)
	for i := 1; i <= count; i++ {
		clientMsgNo := fmt.Sprintf("retention-%d-%d", time.Now().UnixNano(), i)
		payload := fmt.Sprintf("retention payload %d", i)
		body := map[string]any{
			"from_uid":      fromUID,
			"channel_id":    channelID,
			"channel_type":  channelType,
			"client_msg_no": clientMsgNo,
			"payload":       base64.StdEncoding.EncodeToString([]byte(payload)),
		}
		resp, err := suite.PostMessageSendEventually(ctx, node.APIAddr(), body)
		require.NoError(t, err, node.DumpDiagnostics())
		require.Equal(t, uint8(frame.ReasonSuccess), resp.Reason, node.DumpDiagnostics())
		require.NotZero(t, resp.MessageID)
		require.NotZero(t, resp.MessageSeq)
		messages = append(messages, sentMessage{ID: uint64(resp.MessageID), Seq: resp.MessageSeq})
	}
	return messages
}

func appendPersonMessage(t *testing.T, node *suite.StartedNode, fromUID, toUID string) sentMessage {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	body := map[string]any{
		"from_uid":      fromUID,
		"channel_id":    toUID,
		"channel_type":  frame.ChannelTypePerson,
		"client_msg_no": fmt.Sprintf("retention-person-%d", time.Now().UnixNano()),
		"payload":       base64.StdEncoding.EncodeToString([]byte("retention person payload")),
	}
	resp, err := suite.PostMessageSendEventually(ctx, node.APIAddr(), body)
	require.NoError(t, err, node.DumpDiagnostics())
	require.Equal(t, uint8(frame.ReasonSuccess), resp.Reason, node.DumpDiagnostics())
	require.NotZero(t, resp.MessageID)
	require.NotZero(t, resp.MessageSeq)
	return sentMessage{ID: uint64(resp.MessageID), Seq: resp.MessageSeq}
}

func requirePhysicalMessagesDeleted(t *testing.T, node suite.StartedNode, channelID string, channelType uint8, retained []sentMessage) {
	t.Helper()

	factory := channelstore.NewMessageDBFactory(filepath.Join(node.Spec.DataDir, "messages"))
	defer func() { require.NoError(t, factory.Close()) }()
	id := channel.ChannelID{ID: channelID, Type: channelType}
	store, err := factory.ChannelStore(channel.ChannelKeyForID(id), id)
	require.NoError(t, err)
	defer func() { require.NoError(t, store.Close()) }()
	lookup, ok := store.(channelstore.MessageLookup)
	require.True(t, ok)

	ctx := context.Background()
	for _, msg := range retained {
		read, err := store.ReadCommitted(ctx, channelstore.ReadCommittedRequest{FromSeq: msg.Seq, MaxSeq: msg.Seq, Limit: 1, MaxBytes: 1024})
		require.NoError(t, err)
		require.Empty(t, read.Messages, "retained seq %d should be physically deleted on node %d", msg.Seq, node.Spec.ID)
		_, found, err := lookup.LookupMessageByID(ctx, msg.ID)
		require.NoError(t, err)
		require.False(t, found, "retained message id %d should be removed from index on node %d", msg.ID, node.Spec.ID)
	}
}

func requirePhysicalMessagesPresent(t *testing.T, node suite.StartedNode, channelID string, channelType uint8, messages []sentMessage) {
	t.Helper()

	factory := channelstore.NewMessageDBFactory(filepath.Join(node.Spec.DataDir, "messages"))
	defer func() { require.NoError(t, factory.Close()) }()
	id := channel.ChannelID{ID: channelID, Type: channelType}
	store, err := factory.ChannelStore(channel.ChannelKeyForID(id), id)
	require.NoError(t, err)
	defer func() { require.NoError(t, store.Close()) }()

	ctx := context.Background()
	for _, msg := range messages {
		read, err := store.ReadCommitted(ctx, channelstore.ReadCommittedRequest{FromSeq: msg.Seq, MaxSeq: msg.Seq, Limit: 1, MaxBytes: 1024})
		require.NoError(t, err)
		require.Len(t, read.Messages, 1, "message seq %d should remain physically present on node %d when physical GC is disabled", msg.Seq, node.Spec.ID)
		require.Equal(t, msg.ID, read.Messages[0].MessageID)
	}
}

func requireSingleNodeManagerMessageSeqsEventually(t *testing.T, node *suite.StartedNode, channelID string, channelType uint8, want []uint64) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	var lastSeqs []uint64
	var lastErr error
	for {
		seqs, err := managerMessageSeqs(ctx, *node, channelID, channelType)
		if err == nil {
			lastSeqs = seqs
			if equalSeqs(seqs, want) {
				return
			}
			lastErr = fmt.Errorf("seqs = %v, want %v", seqs, want)
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			t.Fatalf("manager messages on node %d timed out: lastSeqs=%v lastErr=%v\n%s", node.Spec.ID, lastSeqs, lastErr, node.DumpDiagnostics())
		case <-ticker.C:
		}
	}
}

func readNodeCombinedLogs(node suite.StartedNode) string {
	var b strings.Builder
	for _, path := range []string{node.Spec.StdoutPath, node.Spec.StderrPath} {
		if path == "" {
			continue
		}
		if data, err := os.ReadFile(path); err == nil {
			b.Write(data)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func TestSingleNodeAutoMessageRetentionMaxAgeLogicalAndPhysical(t *testing.T) {
	t.Run("logical_only_without_physical_gc", func(t *testing.T) {
		s := suite.New(t)
		node := s.StartSingleNodeCluster(
			suite.WithManagerHTTP(),
			suite.WithNodeConfigOverrides(1, map[string]string{
				"WK_CHANNEL_MESSAGE_RETENTION_MAX_AGE":            "1500ms",
				"WK_CHANNEL_MESSAGE_RETENTION_PHYSICAL_GC_ENABLE": "false",
				"WK_CHANNEL_MESSAGE_RETENTION_SCAN_INTERVAL":      "100ms",
				"WK_CHANNEL_MESSAGE_RETENTION_CHANNEL_BATCH_SIZE": "16",
				"WK_CHANNEL_MESSAGE_RETENTION_MAX_TRIM_MESSAGES":  "10",
			}),
		)

		const (
			channelID   = "issue374-single-logical-only"
			channelType = frame.ChannelTypeGroup
		)
		oldMsgs := appendGroupMessages(t, node, channelID, channelType, 2)
		require.Len(t, oldMsgs, 2)
		requireSingleNodeManagerMessageSeqsEventually(t, node, channelID, channelType, []uint64{oldMsgs[1].Seq, oldMsgs[0].Seq})

		// Wait until oldMsgs exceed MaxAge, then send a fresh message.
		time.Sleep(1800 * time.Millisecond)
		freshMsg := appendGroupMessages(t, node, channelID, channelType, 1)[0]
		require.Equal(t, oldMsgs[1].Seq+1, freshMsg.Seq)

		// Logical retention must hide oldMsgs while keeping freshMsg visible.
		requireSingleNodeManagerMessageSeqsEventually(t, node, channelID, channelType, []uint64{freshMsg.Seq})

		// Verify startup warning log reminded operator that physical GC is disabled.
		logs := readNodeCombinedLogs(*node)
		require.Contains(t, logs, "pkg.cluster.channel_retention.physical_gc_disabled", node.DumpDiagnostics())

		// Stop node and inspect disk: physical rows must remain intact when physical GC is disabled.
		require.NoError(t, node.Stop())
		requirePhysicalMessagesPresent(t, *node, channelID, channelType, append(oldMsgs, freshMsg))
	})

	t.Run("logical_and_physical_gc_including_full_expiry", func(t *testing.T) {
		s := suite.New(t)
		node := s.StartSingleNodeCluster(
			suite.WithManagerHTTP(),
			suite.WithNodeConfigOverrides(1, map[string]string{
				"WK_CHANNEL_MESSAGE_RETENTION_MAX_AGE":            "2500ms",
				"WK_CHANNEL_MESSAGE_RETENTION_PHYSICAL_GC_ENABLE": "true",
				"WK_CHANNEL_MESSAGE_RETENTION_SCAN_INTERVAL":      "100ms",
				"WK_CHANNEL_MESSAGE_RETENTION_CHANNEL_BATCH_SIZE": "16",
				"WK_CHANNEL_MESSAGE_RETENTION_MAX_TRIM_MESSAGES":  "10",
			}),
		)

		const (
			channelID   = "issue374-single-physical-full"
			channelType = frame.ChannelTypeGroup
		)
		oldMsgs := appendGroupMessages(t, node, channelID, channelType, 2)
		require.Len(t, oldMsgs, 2)
		requireSingleNodeManagerMessageSeqsEventually(t, node, channelID, channelType, []uint64{oldMsgs[1].Seq, oldMsgs[0].Seq})

		// Age oldMsgs past MaxAge (2.5s), then send a fresh message so only oldMsgs expire first.
		time.Sleep(2700 * time.Millisecond)
		freshMsg := appendGroupMessages(t, node, channelID, channelType, 1)[0]
		require.Equal(t, oldMsgs[1].Seq+1, freshMsg.Seq)

		requireSingleNodeManagerMessageSeqsEventually(t, node, channelID, channelType, []uint64{freshMsg.Seq})
		// Give physical GC loop a short moment to complete disk trim before stopping for disk verification.
		time.Sleep(400 * time.Millisecond)

		require.NotNil(t, node.Process)
		binaryPath := node.Process.BinaryPath
		require.NoError(t, node.Stop())
		requirePhysicalRetentionApplied(t, *node, channelID, channelType, oldMsgs, freshMsg)

		// Restart node and allow freshMsg to also expire (2A: full channel expiry).
		proc := &suite.NodeProcess{Spec: node.Spec, BinaryPath: binaryPath}
		require.NoError(t, proc.Start(), node.DumpDiagnostics())
		node.Process = proc
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, err := node.Process.WaitHTTPReady(ctx, node.APIAddr(), "/readyz")
		require.NoError(t, err, node.DumpDiagnostics())
		_, err = node.Process.WaitHTTPReady(ctx, node.ManagerAddr(), "/manager/auth-status")
		require.NoError(t, err, node.DumpDiagnostics())

		requireSingleNodeManagerMessageSeqsEventually(t, node, channelID, channelType, []uint64{})
		time.Sleep(400 * time.Millisecond)

		// Stop and verify freshMsg is physically deleted as well.
		require.NoError(t, node.Stop())
		requirePhysicalMessagesDeleted(t, *node, channelID, channelType, []sentMessage{freshMsg})

		// Restart and verify subsequent send commits monotonically at seq=4 and is visible.
		proc2 := &suite.NodeProcess{Spec: node.Spec, BinaryPath: binaryPath}
		require.NoError(t, proc2.Start(), node.DumpDiagnostics())
		node.Process = proc2
		_, err = node.Process.WaitHTTPReady(ctx, node.APIAddr(), "/readyz")
		require.NoError(t, err, node.DumpDiagnostics())
		_, err = node.Process.WaitHTTPReady(ctx, node.ManagerAddr(), "/manager/auth-status")
		require.NoError(t, err, node.DumpDiagnostics())

		postExpiry := appendGroupMessages(t, node, channelID, channelType, 1)[0]
		require.Equal(t, freshMsg.Seq+1, postExpiry.Seq)
		requireSingleNodeManagerMessageSeqsEventually(t, node, channelID, channelType, []uint64{postExpiry.Seq})
	})
}

func TestThreeNodeAutoMessageRetentionMaxAgeAcrossReplicas(t *testing.T) {
	s := suite.New(t)
	opts := []suite.Option{suite.WithManagerHTTP()}
	for nodeID := uint64(1); nodeID <= 3; nodeID++ {
		opts = append(opts, suite.WithNodeConfigOverrides(nodeID, map[string]string{
			"WK_CLUSTER_SLOT_REPLICA_N":                       "2",
			"WK_CLUSTER_CHANNEL_REPLICA_N":                    "2",
			"WK_CHANNEL_MESSAGE_RETENTION_MAX_AGE":            "3s",
			"WK_CHANNEL_MESSAGE_RETENTION_PHYSICAL_GC_ENABLE": "true",
			"WK_CHANNEL_MESSAGE_RETENTION_SCAN_INTERVAL":      "100ms",
			"WK_CHANNEL_MESSAGE_RETENTION_CHANNEL_BATCH_SIZE": "16",
			"WK_CHANNEL_MESSAGE_RETENTION_MAX_TRIM_MESSAGES":  "10",
		}))
	}
	cluster := s.StartThreeNodeCluster(opts...)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	require.NoError(t, cluster.WaitClusterReady(ctx), cluster.DumpDiagnostics())

	const (
		channelID   = "issue374-three-node-auto-retention"
		channelType = frame.ChannelTypeGroup
	)
	oldMsgs := appendGroupMessages(t, cluster.MustNode(1), channelID, channelType, 2)
	require.Len(t, oldMsgs, 2)
	for _, node := range cluster.Nodes {
		requireManagerMessageSeqsEventually(t, cluster, node, channelID, channelType, []uint64{oldMsgs[1].Seq, oldMsgs[0].Seq})
	}

	meta := suite.RequireChannelRuntimeMetaEventually(t, cluster, cluster.MustNode(1), channelID, channelType, 10*time.Second)
	require.NotZero(t, meta.Leader, cluster.DumpDiagnostics())
	require.Len(t, meta.Replicas, 2, cluster.DumpDiagnostics())

	// Age oldMsgs past MaxAge (3s), then append a fresh message.
	time.Sleep(3300 * time.Millisecond)
	freshMsg := appendGroupMessages(t, cluster.MustNode(1), channelID, channelType, 1)[0]
	require.Equal(t, oldMsgs[1].Seq+1, freshMsg.Seq)

	// Every node (leader, follower, and non-replica ingress) must reflect the automatically advanced retention boundary.
	for _, node := range cluster.Nodes {
		requireManagerMessageSeqsEventually(t, cluster, node, channelID, channelType, []uint64{freshMsg.Seq})
	}

	// Allow follower committed refresh and physical GC to complete across replicas before inspecting disk.
	time.Sleep(800 * time.Millisecond)
	require.NotNil(t, cluster.Nodes[0].Process)
	binaryPath := cluster.Nodes[0].Process.BinaryPath
	stopNodesConcurrently(t, cluster.Nodes)

	for _, replicaID := range meta.Replicas {
		requirePhysicalRetentionApplied(t, *cluster.MustNode(replicaID), channelID, channelType, oldMsgs, freshMsg)
	}

	// Restart cluster and confirm post-restart writes still commit cleanly on the channel.
	startNodesConcurrently(t, cluster.Nodes, binaryPath)
	require.NoError(t, cluster.WaitClusterReady(ctx), cluster.DumpDiagnostics())
	recoveredMeta := requireChannelWritableEventually(t, cluster, cluster.MustNode(1), channelID, channelType, meta.LeaderEpoch, 45*time.Second)
	t.Logf("issue374 post-restart channel writable: leader=%d leader_epoch=%d", recoveredMeta.Leader, recoveredMeta.LeaderEpoch)

	afterRestart := appendGroupMessages(t, cluster.MustNode(1), channelID, channelType, 1)[0]
	require.Greater(t, afterRestart.Seq, freshMsg.Seq, cluster.DumpDiagnostics())
}
