//go:build e2e

package kick_disconnect_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/codec"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/wkprotoenc"
	"github.com/WuKongIM/WuKongIM/test/e2e/suite"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

const (
	deviceFlagApp    = 0
	deviceFlagWeb    = 1
	deviceLevelSlave = 0
	deviceLevelMast  = 1

	customManagerReasonCode    = 130
	customDeviceQuitReasonCode = 131
)

type kickDisconnectReport struct {
	Topologies []topologyReport `json:"topologies"`
}

type topologyReport struct {
	Name                     string            `json:"name"`
	NodeCount                int               `json:"node_count"`
	TCPPresenceConflict      disconnectResult  `json:"tcp_presence_conflict"`
	TCPSameDeviceSilentClose silentResult      `json:"tcp_same_device_silent_close"`
	WSJSONRPCPresenceKick    disconnectResult  `json:"ws_jsonrpc_presence_kick"`
	WSWKProtoManagerDefault  disconnectResult  `json:"ws_wkproto_manager_default"`
	TCPManagerCustomKick     disconnectResult  `json:"tcp_manager_custom_kick"`
	TCPDeviceQuitCustom      disconnectResult  `json:"tcp_device_quit_custom"`
	WSJSONRPCDeviceQuit      disconnectResult  `json:"ws_jsonrpc_device_quit"`
	TCPMasterTokenKick       *disconnectResult `json:"tcp_master_token_kick,omitempty"`
	TCPPerDeviceQuit         disconnectResult  `json:"tcp_per_device_quit"`
	TCPPerSessionQuit        disconnectResult  `json:"tcp_per_session_quit"`
	PerDeviceFallbackBlocked bool              `json:"per_device_fallback_blocked"`
	SessionKickReconnectOK   bool              `json:"session_kick_reconnect_ok"`
	ClientPkgDisconnectSeen  bool              `json:"client_pkg_disconnect_seen"`
	ValidationRejectedCount  int               `json:"validation_rejected_count"`
}

type disconnectResult struct {
	ReasonCode         uint8  `json:"reason_code"`
	Reason             string `json:"reason"`
	ClosedAfterFrame   bool   `json:"closed_after_frame"`
	TrailingFrameCount int    `json:"trailing_frame_count"`
}

type silentResult struct {
	DisconnectCount int  `json:"disconnect_count"`
	ClosedCleanly   bool `json:"closed_cleanly"`
}

func TestKickDisconnectSingleAndThreeNodeClusters(t *testing.T) {
	report := kickDisconnectReport{}

	t.Run("single_node_cluster", func(t *testing.T) {
		node := suite.New(t).StartSingleNodeCluster(
			suite.WithManagerHTTP(),
			suite.WithWebSocketGateway(),
			suite.WithNodeConfigOverrides(1, map[string]string{
				"WK_CLUSTER_HASH_SLOT_COUNT": "256",
			}),
		)
		res := runKickDisconnectMatrix(t, "single_node_cluster", 1, node, node, node, node.DumpDiagnostics, false)
		report.Topologies = append(report.Topologies, res)
	})

	t.Run("three_node_cluster", func(t *testing.T) {
		cluster := suite.New(t).StartThreeNodeCluster(
			suite.WithManagerHTTP(),
			suite.WithWebSocketGateway(),
			suite.WithNodeConfigOverrides(1, map[string]string{"WK_CLUSTER_HASH_SLOT_COUNT": "256"}),
			suite.WithNodeConfigOverrides(2, map[string]string{"WK_CLUSTER_HASH_SLOT_COUNT": "256"}),
			suite.WithNodeConfigOverrides(3, map[string]string{"WK_CLUSTER_HASH_SLOT_COUNT": "256"}),
		)
		stableCtx, cancelStable := context.WithTimeout(context.Background(), 30*time.Second)
		_, err := cluster.WaitSlotLeadersStable(stableCtx, 2*time.Second)
		cancelStable()
		require.NoError(t, err, cluster.DumpDiagnostics())
		res := runKickDisconnectMatrix(t, "three_node_cluster", 3, &cluster.Nodes[0], &cluster.Nodes[1], &cluster.Nodes[2], cluster.DumpDiagnostics, true)
		report.Topologies = append(report.Topologies, res)
	})

	reportPath := strings.TrimSpace(os.Getenv("WK_E2E_KICK_DISCONNECT_REPORT"))
	if reportPath == "" {
		reportPath = filepath.Join(t.TempDir(), "kick-disconnect-report.json")
	}
	require.NoError(t, os.MkdirAll(filepath.Dir(reportPath), 0o755))
	encoded, err := json.MarshalIndent(report, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(reportPath, append(encoded, '\n'), 0o644))
	t.Logf("kick disconnect E2E report written to %s", reportPath)
}

func runKickDisconnectMatrix(
	t *testing.T,
	name string,
	nodeCount int,
	ownerNode *suite.StartedNode,
	remoteNode *suite.StartedNode,
	thirdNode *suite.StartedNode,
	dumpDiagnostics func() string,
	includeMasterTokenKick bool,
) topologyReport {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	result := topologyReport{
		Name:      name,
		NodeCount: nodeCount,
	}

	// 1. WKProto TCP presence conflict (different DeviceID, Master) + pkg/client check.
	uidConflict := fmt.Sprintf("kick-tcp-conflict-%d", nodeCount)
	tokenConflict := uidConflict + "-tok"
	require.NoError(t, registerDeviceToken(ctx, ownerNode.APIAddr(), uidConflict, tokenConflict, deviceFlagApp, deviceLevelMast), dumpDiagnostics())

	oldTCP := dialRawWKProtoTCP(t, ownerNode.GatewayAddr(), uidConflict, "dev-old", tokenConflict, frame.APP, dumpDiagnostics)
	defer func() { _ = oldTCP.Close() }()

	// Also prove pkg/client.Client surfaces DISCONNECT error when kicked.
	uidPkgClient := fmt.Sprintf("kick-pkg-client-%d", nodeCount)
	tokenPkgClient := uidPkgClient + "-tok"
	require.NoError(t, registerDeviceToken(ctx, ownerNode.APIAddr(), uidPkgClient, tokenPkgClient, deviceFlagApp, deviceLevelMast), dumpDiagnostics())
	pkgOld, err := suite.NewWKProtoClient()
	require.NoError(t, err)
	defer func() { _ = pkgOld.Close() }()
	_, err = pkgOld.ConnectAuthenticatedContext(ctx, ownerNode.GatewayAddr(), uidPkgClient, "pkg-old", tokenPkgClient, frame.APP)
	require.NoError(t, err, dumpDiagnostics())

	newTCP := dialRawWKProtoTCP(t, remoteNode.GatewayAddr(), uidConflict, "dev-new", tokenConflict, frame.APP, dumpDiagnostics)
	defer func() { _ = newTCP.Close() }()

	result.TCPPresenceConflict = expectRawWKProtoDisconnect(t, oldTCP, frame.ReasonConnectKick, "presence_conflict", 5*time.Second, dumpDiagnostics)
	// Surviving connection stays usable.
	requireRawWKProtoPing(t, newTCP, 5*time.Second, dumpDiagnostics)

	// Trigger kick on pkg/client session from remoteNode.
	pkgNew, err := suite.NewWKProtoClient()
	require.NoError(t, err)
	defer func() { _ = pkgNew.Close() }()
	_, err = pkgNew.ConnectAuthenticatedContext(ctx, remoteNode.GatewayAddr(), uidPkgClient, "pkg-new", tokenPkgClient, frame.APP)
	require.NoError(t, err, dumpDiagnostics())
	_, recvErr := pkgOld.ReadRecv()
	require.Error(t, recvErr, "expected pkg/client ReadRecv to observe disconnect\n%s", dumpDiagnostics())
	require.Contains(t, recvErr.Error(), "ReasonConnectKick", dumpDiagnostics())
	require.Contains(t, recvErr.Error(), "presence_conflict", dumpDiagnostics())
	result.ClientPkgDisconnectSeen = true

	// 2. WKProto TCP same-device replacement MUST close silently (zero DISCONNECT).
	sameDevReplacement := dialRawWKProtoTCP(t, thirdNode.GatewayAddr(), uidConflict, "dev-new", tokenConflict, frame.APP, dumpDiagnostics)
	defer func() { _ = sameDevReplacement.Close() }()
	result.TCPSameDeviceSilentClose = expectRawWKProtoSilentClose(t, newTCP, 5*time.Second, dumpDiagnostics)
	requireRawWKProtoPing(t, sameDevReplacement, 5*time.Second, dumpDiagnostics)

	// 3. JSON-RPC WebSocket different-device Master takeover (cross-node).
	uidWSJSON := fmt.Sprintf("kick-ws-json-%d", nodeCount)
	tokenWSJSON := uidWSJSON + "-tok"
	require.NoError(t, registerDeviceToken(ctx, ownerNode.APIAddr(), uidWSJSON, tokenWSJSON, deviceFlagWeb, deviceLevelMast), dumpDiagnostics())

	oldWSJSON := dialJSONRPCWS(t, ownerNode.WebSocketURL(), uidWSJSON, "ws-old", tokenWSJSON, deviceFlagWeb, dumpDiagnostics)
	defer func() { _ = oldWSJSON.Close() }()
	newWSJSON := dialJSONRPCWS(t, remoteNode.WebSocketURL(), uidWSJSON, "ws-new", tokenWSJSON, deviceFlagWeb, dumpDiagnostics)
	defer func() { _ = newWSJSON.Close() }()
	result.WSJSONRPCPresenceKick = expectJSONRPCWSDisconnect(t, oldWSJSON, frame.ReasonConnectKick, "presence_conflict", 5*time.Second, dumpDiagnostics)

	// 4a. Manager kick default reason/code against WKProto Binary WebSocket (cross-node).
	uidMgrDefault := fmt.Sprintf("kick-mgr-default-%d", nodeCount)
	tokenMgrDefault := uidMgrDefault + "-tok"
	require.NoError(t, registerDeviceToken(ctx, ownerNode.APIAddr(), uidMgrDefault, tokenMgrDefault, deviceFlagApp, deviceLevelMast), dumpDiagnostics())
	wsBinClient := dialWKProtoBinaryWS(t, ownerNode.WebSocketURL(), uidMgrDefault, "ws-bin-1", tokenMgrDefault, frame.APP, dumpDiagnostics)
	defer func() { _ = wsBinClient.Close() }()

	_, err = suite.PostJSON(ctx, "http://"+remoteNode.ManagerAddr()+"/manager/users/"+uidMgrDefault+"/kick", map[string]any{
		"device_flag": "app",
	}, nil)
	require.NoError(t, err, dumpDiagnostics())
	result.WSWKProtoManagerDefault = expectWKProtoBinaryWSDisconnect(t, wsBinClient, frame.ReasonConnectKick, "manager force offline", 5*time.Second, dumpDiagnostics)

	// 4b. Manager kick custom reason & reason_code against WKProto TCP (cross-node).
	uidMgrCustom := fmt.Sprintf("kick-mgr-custom-%d", nodeCount)
	tokenMgrCustom := uidMgrCustom + "-tok"
	require.NoError(t, registerDeviceToken(ctx, ownerNode.APIAddr(), uidMgrCustom, tokenMgrCustom, deviceFlagApp, deviceLevelMast), dumpDiagnostics())
	mgrCustomTCP := dialRawWKProtoTCP(t, ownerNode.GatewayAddr(), uidMgrCustom, "mgr-custom-1", tokenMgrCustom, frame.APP, dumpDiagnostics)
	defer func() { _ = mgrCustomTCP.Close() }()

	_, err = suite.PostJSON(ctx, "http://"+remoteNode.ManagerAddr()+"/manager/users/"+uidMgrCustom+"/kick", map[string]any{
		"device_flag": "app",
		"reason":      "account suspended",
		"reason_code": customManagerReasonCode,
	}, nil)
	require.NoError(t, err, dumpDiagnostics())
	result.TCPManagerCustomKick = expectRawWKProtoDisconnect(t, mgrCustomTCP, frame.ReasonCode(customManagerReasonCode), "account suspended", 5*time.Second, dumpDiagnostics)

	// 4c. Manager kick validation rejections.
	for _, invalidBody := range []map[string]any{
		{"device_flag": "app", "reason_code": -1},
		{"device_flag": "app", "reason_code": 256},
		{"device_flag": "app", "reason": strings.Repeat("x", 513)},
		{"device_flag": "web", "device_id": "web-1", "session_id": 123},
		{"device_flag": "web", "device_id": strings.Repeat("d", 129)},
	} {
		_, err := suite.PostJSON(ctx, "http://"+remoteNode.ManagerAddr()+"/manager/users/"+uidMgrCustom+"/kick", invalidBody, nil)
		var statusErr *suite.HTTPStatusError
		require.ErrorAs(t, err, &statusErr, "expected 400 for invalid manager kick body %#v\n%s", invalidBody, dumpDiagnostics())
		require.Equal(t, http.StatusBadRequest, statusErr.StatusCode, dumpDiagnostics())
		result.ValidationRejectedCount++
	}

	// 5a. Product HTTP POST /user/device_quit cross-node with custom reason & reason_code (WKProto TCP).
	uidQuitCustom := fmt.Sprintf("kick-quit-custom-%d", nodeCount)
	tokenQuitCustom := uidQuitCustom + "-tok"
	require.NoError(t, registerDeviceToken(ctx, ownerNode.APIAddr(), uidQuitCustom, tokenQuitCustom, deviceFlagApp, deviceLevelMast), dumpDiagnostics())
	quitCustomTCP := dialRawWKProtoTCP(t, ownerNode.GatewayAddr(), uidQuitCustom, "quit-tcp-1", tokenQuitCustom, frame.APP, dumpDiagnostics)
	defer func() { _ = quitCustomTCP.Close() }()

	_, err = suite.PostJSON(ctx, "http://"+remoteNode.APIAddr()+"/user/device_quit", map[string]any{
		"uid":         uidQuitCustom,
		"device_flag": deviceFlagApp,
		"reason":      "user signed out",
		"reason_code": customDeviceQuitReasonCode,
	}, nil)
	require.NoError(t, err, dumpDiagnostics())
	result.TCPDeviceQuitCustom = expectRawWKProtoDisconnect(t, quitCustomTCP, frame.ReasonCode(customDeviceQuitReasonCode), "user signed out", 8*time.Second, dumpDiagnostics)

	// Token must be cleared: reconnecting with old token must be rejected with ReasonAuthFail.
	ackAfterQuit := tryRawWKProtoConnect(t, ownerNode.GatewayAddr(), uidQuitCustom, "quit-tcp-2", tokenQuitCustom, frame.APP, dumpDiagnostics)
	require.Equal(t, frame.ReasonAuthFail, ackAfterQuit.ReasonCode, dumpDiagnostics())

	// 5b. Product HTTP POST /user/device_quit legacy body (no reason/reason_code) cross-node (JSON-RPC WS).
	uidQuitDefault := fmt.Sprintf("kick-quit-default-%d", nodeCount)
	tokenQuitDefault := uidQuitDefault + "-tok"
	require.NoError(t, registerDeviceToken(ctx, ownerNode.APIAddr(), uidQuitDefault, tokenQuitDefault, deviceFlagWeb, deviceLevelMast), dumpDiagnostics())
	quitWS := dialJSONRPCWS(t, ownerNode.WebSocketURL(), uidQuitDefault, "quit-ws-1", tokenQuitDefault, deviceFlagWeb, dumpDiagnostics)
	defer func() { _ = quitWS.Close() }()

	_, err = suite.PostJSON(ctx, "http://"+remoteNode.APIAddr()+"/user/device_quit", map[string]any{
		"uid":         uidQuitDefault,
		"device_flag": deviceFlagWeb,
	}, nil)
	require.NoError(t, err, dumpDiagnostics())
	result.WSJSONRPCDeviceQuit = expectJSONRPCWSDisconnect(t, quitWS, frame.ReasonConnectKick, "", 8*time.Second, dumpDiagnostics)

	// 5c. Product HTTP /user/device_quit validation rejections.
	for _, invalidBody := range []map[string]any{
		{"uid": uidQuitDefault, "device_flag": deviceFlagWeb, "reason_code": -1},
		{"uid": uidQuitDefault, "device_flag": deviceFlagWeb, "reason_code": 256},
		{"uid": uidQuitDefault, "device_flag": deviceFlagWeb, "reason": strings.Repeat("y", 513)},
		{"uid": uidQuitDefault, "device_flag": deviceFlagWeb, "device_id": "web-1", "session_id": 123},
		{"uid": uidQuitDefault, "device_flag": deviceFlagWeb, "device_id": strings.Repeat("d", 129)},
	} {
		_, err := suite.PostJSON(ctx, "http://"+remoteNode.APIAddr()+"/user/device_quit", invalidBody, nil)
		var statusErr *suite.HTTPStatusError
		require.ErrorAs(t, err, &statusErr, "expected 400 for invalid device_quit body %#v\n%s", invalidBody, dumpDiagnostics())
		require.Equal(t, http.StatusBadRequest, statusErr.StatusCode, dumpDiagnostics())
		result.ValidationRejectedCount++
	}

	// 6. Master POST /user/token cross-node kick (three-node cluster).
	if includeMasterTokenKick {
		uidTokenKick := fmt.Sprintf("kick-master-token-%d", nodeCount)
		firstToken := uidTokenKick + "-tok-1"
		secondToken := uidTokenKick + "-tok-2"
		require.NoError(t, registerDeviceToken(ctx, ownerNode.APIAddr(), uidTokenKick, firstToken, deviceFlagApp, deviceLevelMast), dumpDiagnostics())
		tokenKickTCP := dialRawWKProtoTCP(t, ownerNode.GatewayAddr(), uidTokenKick, "token-old-1", firstToken, frame.APP, dumpDiagnostics)
		defer func() { _ = tokenKickTCP.Close() }()

		// Update Master token via a DIFFERENT node (remoteNode); old session on ownerNode
		// must receive DISCONNECT after updateTokenCloseDelay (10s).
		require.NoError(t, registerDeviceToken(ctx, remoteNode.APIAddr(), uidTokenKick, secondToken, deviceFlagApp, deviceLevelMast), dumpDiagnostics())
		tokRes := expectRawWKProtoDisconnect(t, tokenKickTCP, frame.ReasonConnectKick, "账号在其他设备上登录", 16*time.Second, dumpDiagnostics)
		result.TCPMasterTokenKick = &tokRes
	}

	// 7. Per-device independent tokens under the same device_flag + targeted device_id & session_id kicks (#1087).
	uidPerDev := fmt.Sprintf("kick-per-dev-%d", nodeCount)
	legacyWebTok := uidPerDev + "-legacy-shared"
	dev1Tok := uidPerDev + "-dev1-tok"
	dev2Tok := uidPerDev + "-dev2-tok"
	require.NoError(t, registerDeviceToken(ctx, ownerNode.APIAddr(), uidPerDev, legacyWebTok, deviceFlagWeb, deviceLevelSlave), dumpDiagnostics())
	require.NoError(t, registerPerDeviceToken(ctx, remoteNode.APIAddr(), uidPerDev, dev1Tok, "web-dev-1", deviceFlagWeb, deviceLevelSlave), dumpDiagnostics())
	require.NoError(t, registerPerDeviceToken(ctx, thirdNode.APIAddr(), uidPerDev, dev2Tok, "web-dev-2", deviceFlagWeb, deviceLevelSlave), dumpDiagnostics())

	// Cross-device and legacy tokens must be rejected for devices with dedicated credentials.
	require.Equal(t, frame.ReasonAuthFail, tryRawWKProtoConnect(t, ownerNode.GatewayAddr(), uidPerDev, "web-dev-1", dev2Tok, frame.WEB, dumpDiagnostics).ReasonCode, dumpDiagnostics())
	require.Equal(t, frame.ReasonAuthFail, tryRawWKProtoConnect(t, ownerNode.GatewayAddr(), uidPerDev, "web-dev-1", legacyWebTok, frame.WEB, dumpDiagnostics).ReasonCode, dumpDiagnostics())

	// Connect all three concurrently across nodes: two per-device tokens + one legacy fallback device.
	dev1Conn := dialRawWKProtoTCP(t, ownerNode.GatewayAddr(), uidPerDev, "web-dev-1", dev1Tok, frame.WEB, dumpDiagnostics)
	defer func() { _ = dev1Conn.Close() }()
	dev2Conn := dialRawWKProtoTCP(t, remoteNode.GatewayAddr(), uidPerDev, "web-dev-2", dev2Tok, frame.WEB, dumpDiagnostics)
	defer func() { _ = dev2Conn.Close() }()
	legacyConn := dialRawWKProtoTCP(t, thirdNode.GatewayAddr(), uidPerDev, "web-legacy", legacyWebTok, frame.WEB, dumpDiagnostics)
	defer func() { _ = legacyConn.Close() }()

	// Query /user/onlinestatus to discover device_id and session_id for web-dev-2.
	var onlineEntries []struct {
		UID        string `json:"uid"`
		DeviceFlag uint8  `json:"device_flag"`
		Online     int    `json:"online"`
		DeviceID   string `json:"device_id"`
		SessionID  uint64 `json:"session_id"`
	}
	var dev2SessionID uint64
	require.Eventually(t, func() bool {
		onlineEntries = nil
		if _, err := suite.PostJSON(ctx, "http://"+ownerNode.APIAddr()+"/user/onlinestatus", []string{uidPerDev}, &onlineEntries); err != nil {
			return false
		}
		foundDev1, foundDev2, foundLegacy := false, false, false
		for _, entry := range onlineEntries {
			if entry.UID == uidPerDev && entry.DeviceFlag == deviceFlagWeb && entry.Online == 1 {
				switch entry.DeviceID {
				case "web-dev-1":
					foundDev1 = entry.SessionID != 0
				case "web-dev-2":
					foundDev2 = entry.SessionID != 0
					dev2SessionID = entry.SessionID
				case "web-legacy":
					foundLegacy = entry.SessionID != 0
				}
			}
		}
		return foundDev1 && foundDev2 && foundLegacy && dev2SessionID != 0
	}, 5*time.Second, 100*time.Millisecond, "expected all 3 WEB sessions with device_id and session_id in /user/onlinestatus, got %+v\n%s", onlineEntries, dumpDiagnostics())

	// 7a. Kick ONLY web-dev-1 via POST /user/device_quit (cross-node).
	_, err = suite.PostJSON(ctx, "http://"+remoteNode.APIAddr()+"/user/device_quit", map[string]any{
		"uid":         uidPerDev,
		"device_flag": deviceFlagWeb,
		"device_id":   "web-dev-1",
		"reason":      "single device revoked",
		"reason_code": 132,
	}, nil)
	require.NoError(t, err, dumpDiagnostics())
	result.TCPPerDeviceQuit = expectRawWKProtoDisconnect(t, dev1Conn, frame.ReasonCode(132), "single device revoked", 8*time.Second, dumpDiagnostics)

	// Sibling devices must remain connected and responsive.
	requireRawWKProtoPing(t, dev2Conn, 5*time.Second, dumpDiagnostics)
	requireRawWKProtoPing(t, legacyConn, 5*time.Second, dumpDiagnostics)

	// Revoked web-dev-1 must fail with both its old token AND the legacy shared token (no fallback bypass).
	require.Equal(t, frame.ReasonAuthFail, tryRawWKProtoConnect(t, ownerNode.GatewayAddr(), uidPerDev, "web-dev-1", dev1Tok, frame.WEB, dumpDiagnostics).ReasonCode, dumpDiagnostics())
	require.Equal(t, frame.ReasonAuthFail, tryRawWKProtoConnect(t, ownerNode.GatewayAddr(), uidPerDev, "web-dev-1", legacyWebTok, frame.WEB, dumpDiagnostics).ReasonCode, dumpDiagnostics())
	result.PerDeviceFallbackBlocked = true

	// 7b. Kick ONLY web-dev-2's live session via session_id (omitted device_flag, cross-node).
	_, err = suite.PostJSON(ctx, "http://"+ownerNode.APIAddr()+"/user/device_quit", map[string]any{
		"uid":         uidPerDev,
		"session_id":  fmt.Sprintf("%d", dev2SessionID),
		"reason":      "session evicted",
		"reason_code": 133,
	}, nil)
	require.NoError(t, err, dumpDiagnostics())
	result.TCPPerSessionQuit = expectRawWKProtoDisconnect(t, dev2Conn, frame.ReasonCode(133), "session evicted", 8*time.Second, dumpDiagnostics)
	requireRawWKProtoPing(t, legacyConn, 5*time.Second, dumpDiagnostics)

	// Session-only kick must NOT revoke web-dev-2's durable token.
	dev2Reconnected := dialRawWKProtoTCP(t, remoteNode.GatewayAddr(), uidPerDev, "web-dev-2", dev2Tok, frame.WEB, dumpDiagnostics)
	defer func() { _ = dev2Reconnected.Close() }()
	requireRawWKProtoPing(t, dev2Reconnected, 5*time.Second, dumpDiagnostics)
	result.SessionKickReconnectOK = true

	// 7c. Flag-wide device_quit clears both legacy and remaining per-device credentials.
	_, err = suite.PostJSON(ctx, "http://"+thirdNode.APIAddr()+"/user/device_quit", map[string]any{
		"uid":         uidPerDev,
		"device_flag": deviceFlagWeb,
	}, nil)
	require.NoError(t, err, dumpDiagnostics())
	_ = expectRawWKProtoDisconnect(t, dev2Reconnected, frame.ReasonConnectKick, "", 8*time.Second, dumpDiagnostics)
	_ = expectRawWKProtoDisconnect(t, legacyConn, frame.ReasonConnectKick, "", 8*time.Second, dumpDiagnostics)
	require.Equal(t, frame.ReasonAuthFail, tryRawWKProtoConnect(t, ownerNode.GatewayAddr(), uidPerDev, "web-dev-2", dev2Tok, frame.WEB, dumpDiagnostics).ReasonCode, dumpDiagnostics())
	require.Equal(t, frame.ReasonAuthFail, tryRawWKProtoConnect(t, ownerNode.GatewayAddr(), uidPerDev, "web-legacy", legacyWebTok, frame.WEB, dumpDiagnostics).ReasonCode, dumpDiagnostics())

	return result
}

func registerDeviceToken(ctx context.Context, apiAddr, uid, token string, deviceFlag, deviceLevel uint8) error {
	_, err := suite.PostJSON(ctx, "http://"+apiAddr+"/user/token", map[string]any{
		"uid":          uid,
		"token":        token,
		"device_flag":  deviceFlag,
		"device_level": deviceLevel,
	}, nil)
	return err
}

func registerPerDeviceToken(ctx context.Context, apiAddr, uid, token, deviceID string, deviceFlag, deviceLevel uint8) error {
	_, err := suite.PostJSON(ctx, "http://"+apiAddr+"/user/token", map[string]any{
		"uid":          uid,
		"token":        token,
		"device_flag":  deviceFlag,
		"device_level": deviceLevel,
		"device_id":    deviceID,
	}, nil)
	return err
}

type rawWKProtoTCPConn struct {
	conn  net.Conn
	proto *codec.WKProto
	buf   []byte
}

func (c *rawWKProtoTCPConn) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

func dialRawWKProtoTCP(
	t *testing.T,
	addr, uid, deviceID, token string,
	flag frame.DeviceFlag,
	dumpDiagnostics func() string,
) *rawWKProtoTCPConn {
	t.Helper()
	conn, ack := connectRawWKProtoTCP(t, addr, uid, deviceID, token, flag, dumpDiagnostics)
	require.Equal(t, frame.ReasonSuccess, ack.ReasonCode, "connect uid=%s device=%s failed: %s\n%s", uid, deviceID, ack.ReasonCode, dumpDiagnostics())
	return conn
}

func tryRawWKProtoConnect(
	t *testing.T,
	addr, uid, deviceID, token string,
	flag frame.DeviceFlag,
	dumpDiagnostics func() string,
) *frame.ConnackPacket {
	t.Helper()
	conn, ack := connectRawWKProtoTCP(t, addr, uid, deviceID, token, flag, dumpDiagnostics)
	_ = conn.Close()
	return ack
}

func connectRawWKProtoTCP(
	t *testing.T,
	addr, uid, deviceID, token string,
	flag frame.DeviceFlag,
	dumpDiagnostics func() string,
) (*rawWKProtoTCPConn, *frame.ConnackPacket) {
	t.Helper()
	raw, err := net.DialTimeout("tcp", addr, 5*time.Second)
	require.NoError(t, err, dumpDiagnostics())
	c := &rawWKProtoTCPConn{conn: raw, proto: codec.New()}

	_, pub, err := wkprotoenc.GenerateKeyPair()
	require.NoError(t, err)
	pkt := &frame.ConnectPacket{
		Version:         frame.LatestVersion,
		ClientKey:       wkprotoenc.EncodePublicKey(pub),
		DeviceID:        deviceID,
		DeviceFlag:      flag,
		ClientTimestamp: time.Now().UnixMilli(),
		UID:             uid,
		Token:           token,
	}
	encoded, err := c.proto.EncodeFrame(pkt, frame.LatestVersion)
	require.NoError(t, err)
	require.NoError(t, raw.SetWriteDeadline(time.Now().Add(5*time.Second)))
	_, err = raw.Write(encoded)
	require.NoError(t, err, dumpDiagnostics())

	f, err := c.readFrame(5 * time.Second)
	require.NoError(t, err, dumpDiagnostics())
	ack, ok := f.(*frame.ConnackPacket)
	require.True(t, ok, "expected CONNACK, got %T\n%s", f, dumpDiagnostics())
	return c, ack
}

func (c *rawWKProtoTCPConn) readFrame(timeout time.Duration) (frame.Frame, error) {
	deadline := time.Now().Add(timeout)
	tmp := make([]byte, 4096)
	for {
		if len(c.buf) > 0 {
			f, consumed, err := c.proto.DecodeFrame(c.buf, frame.LatestVersion)
			if err != nil {
				return nil, err
			}
			if f != nil && consumed > 0 {
				c.buf = append(c.buf[:0], c.buf[consumed:]...)
				return f, nil
			}
		}
		if err := c.conn.SetReadDeadline(deadline); err != nil {
			return nil, err
		}
		n, err := c.conn.Read(tmp)
		if n > 0 {
			c.buf = append(c.buf, tmp[:n]...)
			continue
		}
		if err != nil {
			return nil, err
		}
	}
}

func requireRawWKProtoPing(t *testing.T, c *rawWKProtoTCPConn, timeout time.Duration, dumpDiagnostics func() string) {
	t.Helper()
	encoded, err := c.proto.EncodeFrame(&frame.PingPacket{}, frame.LatestVersion)
	require.NoError(t, err)
	require.NoError(t, c.conn.SetWriteDeadline(time.Now().Add(timeout)))
	_, err = c.conn.Write(encoded)
	require.NoError(t, err, dumpDiagnostics())
	f, err := c.readFrame(timeout)
	require.NoError(t, err, dumpDiagnostics())
	_, ok := f.(*frame.PongPacket)
	require.True(t, ok, "expected PONG, got %T\n%s", f, dumpDiagnostics())
}

func expectRawWKProtoDisconnect(
	t *testing.T,
	c *rawWKProtoTCPConn,
	wantCode frame.ReasonCode,
	wantReason string,
	timeout time.Duration,
	dumpDiagnostics func() string,
) disconnectResult {
	t.Helper()
	f, err := c.readFrame(timeout)
	require.NoError(t, err, "expected DISCONNECT frame before EOF\n%s", dumpDiagnostics())
	pkt, ok := f.(*frame.DisconnectPacket)
	require.True(t, ok, "expected *frame.DisconnectPacket, got %T (%v)\n%s", f, f, dumpDiagnostics())
	require.Equal(t, wantCode, pkt.ReasonCode, "unexpected DISCONNECT reason code\n%s", dumpDiagnostics())
	require.Equal(t, wantReason, pkt.Reason, "unexpected DISCONNECT reason\n%s", dumpDiagnostics())

	// Connection must close immediately after DISCONNECT with zero trailing frames.
	trailing := 0
	closedAfter := false
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		next, nextErr := c.readFrame(time.Until(deadline))
		if nextErr != nil {
			closedAfter = isPeerClosedErr(nextErr)
			break
		}
		if next != nil {
			trailing++
		}
	}
	require.True(t, closedAfter, "expected TCP EOF after DISCONNECT\n%s", dumpDiagnostics())
	require.Equal(t, 0, trailing, "unexpected frames after DISCONNECT\n%s", dumpDiagnostics())
	return disconnectResult{
		ReasonCode:         uint8(pkt.ReasonCode),
		Reason:             pkt.Reason,
		ClosedAfterFrame:   closedAfter,
		TrailingFrameCount: trailing,
	}
}

func expectRawWKProtoSilentClose(
	t *testing.T,
	c *rawWKProtoTCPConn,
	timeout time.Duration,
	dumpDiagnostics func() string,
) silentResult {
	t.Helper()
	f, err := c.readFrame(timeout)
	if err == nil {
		_, isDisconnect := f.(*frame.DisconnectPacket)
		require.False(t, isDisconnect, "same-device replacement must NOT send DISCONNECT (got %v)\n%s", f, dumpDiagnostics())
		t.Fatalf("expected silent EOF on same-device replacement, got frame %T (%v)\n%s", f, f, dumpDiagnostics())
	}
	require.True(t, isPeerClosedErr(err), "expected clean EOF on same-device replacement, got %v\n%s", err, dumpDiagnostics())
	return silentResult{DisconnectCount: 0, ClosedCleanly: true}
}

func isPeerClosedErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "eof") || strings.Contains(msg, "connection reset") || strings.Contains(msg, "broken pipe")
}

func dialJSONRPCWS(
	t *testing.T,
	wsURL, uid, deviceID, token string,
	deviceFlag uint8,
	dumpDiagnostics func() string,
) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(t, err, dumpDiagnostics())

	req := map[string]any{
		"jsonrpc": "2.0",
		"id":      "connect-1",
		"method":  "connect",
		"params": map[string]any{
			"uid":        uid,
			"token":      token,
			"deviceId":   deviceID,
			"deviceFlag": deviceFlag,
		},
	}
	require.NoError(t, conn.SetWriteDeadline(time.Now().Add(5*time.Second)))
	require.NoError(t, conn.WriteJSON(req), dumpDiagnostics())

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	msgType, payload, err := conn.ReadMessage()
	require.NoError(t, err, dumpDiagnostics())
	require.Equal(t, websocket.TextMessage, msgType, dumpDiagnostics())
	var resp struct {
		ID     string `json:"id"`
		Result *struct {
			ReasonCode int `json:"reasonCode"`
		} `json:"result"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(payload, &resp), "payload=%s", string(payload))
	require.Nil(t, resp.Error, "connect error payload=%s\n%s", string(payload), dumpDiagnostics())
	require.NotNil(t, resp.Result, "connect missing result payload=%s\n%s", string(payload), dumpDiagnostics())
	require.Equal(t, int(frame.ReasonSuccess), resp.Result.ReasonCode, dumpDiagnostics())
	return conn
}

func expectJSONRPCWSDisconnect(
	t *testing.T,
	conn *websocket.Conn,
	wantCode frame.ReasonCode,
	wantReason string,
	timeout time.Duration,
	dumpDiagnostics func() string,
) disconnectResult {
	t.Helper()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(timeout)))
	msgType, payload, err := conn.ReadMessage()
	require.NoError(t, err, "expected JSON-RPC disconnect notification before WS close\n%s", dumpDiagnostics())
	require.Equal(t, websocket.TextMessage, msgType, "expected text WS message for JSON-RPC disconnect\n%s", dumpDiagnostics())

	var notif struct {
		JSONRPC string `json:"jsonrpc"`
		Method  string `json:"method"`
		Params  struct {
			ReasonCode uint8  `json:"reasonCode"`
			Reason     string `json:"reason"`
		} `json:"params"`
	}
	require.NoError(t, json.Unmarshal(payload, &notif), "payload=%s", string(payload))
	require.Equal(t, "2.0", notif.JSONRPC, dumpDiagnostics())
	require.Equal(t, "disconnect", notif.Method, dumpDiagnostics())
	require.Equal(t, uint8(wantCode), notif.Params.ReasonCode, "payload=%s\n%s", string(payload), dumpDiagnostics())
	require.Equal(t, wantReason, notif.Params.Reason, "payload=%s\n%s", string(payload), dumpDiagnostics())

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, _, closeErr := conn.ReadMessage()
	require.Error(t, closeErr, "expected WebSocket closure after disconnect notification\n%s", dumpDiagnostics())
	return disconnectResult{
		ReasonCode:         notif.Params.ReasonCode,
		Reason:             notif.Params.Reason,
		ClosedAfterFrame:   true,
		TrailingFrameCount: 0,
	}
}

func dialWKProtoBinaryWS(
	t *testing.T,
	wsURL, uid, deviceID, token string,
	flag frame.DeviceFlag,
	dumpDiagnostics func() string,
) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(t, err, dumpDiagnostics())

	proto := codec.New()
	_, pub, err := wkprotoenc.GenerateKeyPair()
	require.NoError(t, err)
	pkt := &frame.ConnectPacket{
		Version:         frame.LatestVersion,
		ClientKey:       wkprotoenc.EncodePublicKey(pub),
		DeviceID:        deviceID,
		DeviceFlag:      flag,
		ClientTimestamp: time.Now().UnixMilli(),
		UID:             uid,
		Token:           token,
	}
	encoded, err := proto.EncodeFrame(pkt, frame.LatestVersion)
	require.NoError(t, err)
	require.NoError(t, conn.SetWriteDeadline(time.Now().Add(5*time.Second)))
	require.NoError(t, conn.WriteMessage(websocket.BinaryMessage, encoded), dumpDiagnostics())

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	msgType, payload, err := conn.ReadMessage()
	require.NoError(t, err, dumpDiagnostics())
	require.Equal(t, websocket.BinaryMessage, msgType, dumpDiagnostics())
	f, consumed, err := proto.DecodeFrame(payload, frame.LatestVersion)
	require.NoError(t, err, dumpDiagnostics())
	require.Equal(t, len(payload), consumed)
	ack, ok := f.(*frame.ConnackPacket)
	require.True(t, ok, "expected CONNACK, got %T", f)
	require.Equal(t, frame.ReasonSuccess, ack.ReasonCode, dumpDiagnostics())
	return conn
}

func expectWKProtoBinaryWSDisconnect(
	t *testing.T,
	conn *websocket.Conn,
	wantCode frame.ReasonCode,
	wantReason string,
	timeout time.Duration,
	dumpDiagnostics func() string,
) disconnectResult {
	t.Helper()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(timeout)))
	msgType, payload, err := conn.ReadMessage()
	require.NoError(t, err, "expected binary WS DISCONNECT before WS close\n%s", dumpDiagnostics())
	require.Equal(t, websocket.BinaryMessage, msgType, dumpDiagnostics())

	proto := codec.New()
	f, consumed, err := proto.DecodeFrame(payload, frame.LatestVersion)
	require.NoError(t, err, dumpDiagnostics())
	require.Equal(t, len(bytes.Clone(payload)), consumed)
	pkt, ok := f.(*frame.DisconnectPacket)
	require.True(t, ok, "expected *frame.DisconnectPacket, got %T\n%s", f, dumpDiagnostics())
	require.Equal(t, wantCode, pkt.ReasonCode, dumpDiagnostics())
	require.Equal(t, wantReason, pkt.Reason, dumpDiagnostics())

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, _, closeErr := conn.ReadMessage()
	require.Error(t, closeErr, "expected WebSocket closure after binary DISCONNECT\n%s", dumpDiagnostics())
	return disconnectResult{
		ReasonCode:         uint8(pkt.ReasonCode),
		Reason:             pkt.Reason,
		ClosedAfterFrame:   true,
		TrailingFrameCount: 0,
	}
}
