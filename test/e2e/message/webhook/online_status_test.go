//go:build e2e

package webhook

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	wkclient "github.com/WuKongIM/WuKongIM/pkg/client"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/test/e2e/suite"
	"github.com/stretchr/testify/require"
)

const webhookEventUserSessionStatus = "user.session.status"

type webhookSessionStatusPayload struct {
	UID               string `json:"uid"`
	DeviceFlag        uint8  `json:"device_flag"`
	DeviceID          string `json:"device_id"`
	SessionID         uint64 `json:"session_id"`
	NodeID            uint64 `json:"node_id"`
	Online            bool   `json:"online"`
	DeviceOnlineCount int    `json:"device_online_count"`
	TotalOnlineCount  int    `json:"total_online_count"`
	CloseReason       string `json:"close_reason"`
	ReasonCode        uint8  `json:"reason_code"`
	Reason            string `json:"reason"`
	TimestampMS       int64  `json:"timestamp_ms"`
}

type onlineStatusWebhookReport struct {
	OptInDefaultSessionStatusCount int                           `json:"opt_in_default_session_status_count"`
	ManagerSupportedEvents         []string                      `json:"manager_supported_events"`
	PeerClosedEvent                webhookSessionStatusPayload   `json:"peer_closed_event"`
	ReplacedEvent                  webhookSessionStatusPayload   `json:"replaced_event"`
	PresenceConflictKickEvent      webhookSessionStatusPayload   `json:"presence_conflict_kick_event"`
	DeviceQuitKickEvent            webhookSessionStatusPayload   `json:"device_quit_kick_event"`
	ManagerKickEvent               webhookSessionStatusPayload   `json:"manager_kick_event"`
	ObservedOnlineStatusRecords    []string                      `json:"observed_online_status_records"`
	ClusterQueryRemainingDevices   []int                         `json:"cluster_query_remaining_devices"`
	AllSessionStatusEvents         []webhookSessionStatusPayload `json:"all_session_status_events"`
}

func TestWebhookOnlineStatusEmitsPerSessionOfflineAndKeepsSessionStatusOptIn(t *testing.T) {
	sink := newWebhookSink(t)
	defer sink.close()

	node := suite.New(t).StartSingleNodeCluster(suite.WithNodeConfigOverrides(1, map[string]string{
		"WK_CLUSTER_HASH_SLOT_COUNT":               "256",
		"WK_GATEWAY_TOKEN_AUTH_ON":                 "false",
		"WK_WEBHOOK_HTTP_ADDR":                     sink.URL(),
		"WK_WEBHOOK_QUEUE_SIZE":                    "64",
		"WK_WEBHOOK_WORKERS":                       "2",
		"WK_WEBHOOK_ONLINE_STATUS_BATCH_MAX_ITEMS": "1",
		"WK_WEBHOOK_ONLINE_STATUS_BATCH_MAX_WAIT":  "1ms",
		"WK_WEBHOOK_REQUEST_TIMEOUT":               "2s",
		"WK_WEBHOOK_RETRY_MAX_ATTEMPTS":            "1",
	}))

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	const uid = "status-user-a"
	appClient := connectWKClient(t, ctx, node.GatewayAddr(), uid, "", "app-1", frame.APP)
	appOnline := requireOnlineStatusRecord(t, sink, node, uid, uint8(frame.APP), true, 1, 1)

	pcClient := connectWKClient(t, ctx, node.GatewayAddr(), uid, "", "pc-1", frame.PC)
	pcOnline := requireOnlineStatusRecord(t, sink, node, uid, uint8(frame.PC), true, 1, 2)

	// Closing APP while PC remains active on the SAME node must emit offline for APP
	// with remaining device_online_count=0 and total_online_count=1.
	require.NoError(t, appClient.Close())
	appOffline := requireOnlineStatusRecord(t, sink, node, uid, uint8(frame.APP), false, 0, 1)
	require.Equal(t, appOnline.sessionID, appOffline.sessionID)

	// Closing the remaining PC session must emit offline with 0-0 counts.
	require.NoError(t, pcClient.Close())
	pcOffline := requireOnlineStatusRecord(t, sink, node, uid, uint8(frame.PC), false, 0, 0)
	require.Equal(t, pcOnline.sessionID, pcOffline.sessionID)

	// Default empty focus_events must never emit opt-in user.session.status webhooks.
	for _, req := range sink.snapshot() {
		require.NotEqual(t, webhookEventUserSessionStatus, req.Event,
			"unexpected opt-in event %q emitted with empty focus_events; captured=%s",
			webhookEventUserSessionStatus, sink.dump())
	}
}

func TestWebhookSessionStatusOptInCapturesDisconnectReasonsAndCounts(t *testing.T) {
	sink := newWebhookSink(t)
	defer sink.close()

	node := suite.New(t).StartSingleNodeCluster(
		suite.WithManagerHTTP(),
		suite.WithNodeConfigOverrides(1, map[string]string{
			"WK_CLUSTER_HASH_SLOT_COUNT":               "256",
			"WK_GATEWAY_TOKEN_AUTH_ON":                 "true",
			"WK_WEBHOOK_HTTP_ADDR":                     sink.URL(),
			"WK_WEBHOOK_FOCUS_EVENTS":                  `["user.onlinestatus","user.session.status"]`,
			"WK_WEBHOOK_QUEUE_SIZE":                    "128",
			"WK_WEBHOOK_WORKERS":                       "2",
			"WK_WEBHOOK_ONLINE_STATUS_BATCH_MAX_ITEMS": "1",
			"WK_WEBHOOK_ONLINE_STATUS_BATCH_MAX_WAIT":  "1ms",
			"WK_WEBHOOK_REQUEST_TIMEOUT":               "2s",
			"WK_WEBHOOK_RETRY_MAX_ATTEMPTS":            "1",
		}),
	)

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	// Verify Manager exposes user.session.status in supported_events and focus_events.
	var cfgResp struct {
		Enabled         bool     `json:"enabled"`
		FocusEvents     []string `json:"focus_events"`
		SupportedEvents []string `json:"supported_events"`
	}
	_, err := suite.GetJSON(ctx, "http://"+node.ManagerAddr()+"/manager/webhooks/config", &cfgResp)
	require.NoError(t, err, node.DumpDiagnostics())
	require.True(t, cfgResp.Enabled)
	require.True(t, slices.Contains(cfgResp.SupportedEvents, webhookEventUserSessionStatus), "supported_events=%v", cfgResp.SupportedEvents)
	require.Equal(t, []string{webhookEventUserOnlineStatus, webhookEventUserSessionStatus}, cfgResp.FocusEvents)

	const (
		uid       = "reason-user-1"
		appToken  = "reason-user-1-app-tok"
		pcToken   = "reason-user-1-pc-tok"
		appFlag   = uint8(frame.APP)
		pcFlag    = uint8(frame.PC)
		masterLvl = uint8(1)
	)
	registerWebhookTestToken(t, ctx, node.APIAddr(), uid, appToken, appFlag, masterLvl, node.DumpDiagnostics)
	registerWebhookTestToken(t, ctx, node.APIAddr(), uid, pcToken, pcFlag, masterLvl, node.DumpDiagnostics)

	// 1. Connect APP + PC on the same node, then close APP cleanly -> peer_closed with total_online_count=1.
	appPeer := connectWKClient(t, ctx, node.GatewayAddr(), uid, appToken, "app-peer", frame.APP)
	appPeerOnline := requireSessionStatus(t, sink, node, func(ev webhookSessionStatusPayload) error {
		if ev.UID == uid && ev.DeviceID == "app-peer" && ev.Online && ev.DeviceFlag == appFlag && ev.DeviceOnlineCount == 1 && ev.TotalOnlineCount == 1 {
			return nil
		}
		return fmt.Errorf("got %+v", ev)
	})
	require.Equal(t, uint64(1), appPeerOnline.NodeID)
	require.Empty(t, appPeerOnline.CloseReason)
	require.Zero(t, appPeerOnline.ReasonCode)
	require.Empty(t, appPeerOnline.Reason)
	require.Positive(t, appPeerOnline.TimestampMS)

	pcFirst := connectWKClient(t, ctx, node.GatewayAddr(), uid, pcToken, "pc-a", frame.PC)
	pcFirstOnline := requireSessionStatus(t, sink, node, func(ev webhookSessionStatusPayload) error {
		if ev.UID == uid && ev.DeviceID == "pc-a" && ev.Online && ev.DeviceFlag == pcFlag && ev.DeviceOnlineCount == 1 && ev.TotalOnlineCount == 2 {
			return nil
		}
		return fmt.Errorf("got %+v", ev)
	})

	require.NoError(t, appPeer.Close())
	peerClosedEv := requireSessionStatus(t, sink, node, func(ev webhookSessionStatusPayload) error {
		if ev.SessionID == appPeerOnline.SessionID && !ev.Online {
			return nil
		}
		return fmt.Errorf("waiting for peer_closed offline of session %d", appPeerOnline.SessionID)
	})
	require.Equal(t, uid, peerClosedEv.UID)
	require.Equal(t, appFlag, peerClosedEv.DeviceFlag)
	require.Equal(t, "app-peer", peerClosedEv.DeviceID)
	require.Equal(t, uint64(1), peerClosedEv.NodeID)
	require.Equal(t, 0, peerClosedEv.DeviceOnlineCount)
	require.Equal(t, 1, peerClosedEv.TotalOnlineCount)
	require.Equal(t, "peer_closed", peerClosedEv.CloseReason)
	require.Zero(t, peerClosedEv.ReasonCode)
	require.Empty(t, peerClosedEv.Reason)
	require.Positive(t, peerClosedEv.TimestampMS)
	requireOnlineStatusRecord(t, sink, node, uid, appFlag, false, 0, 1)

	// 2. Reconnect PC with the SAME device_id -> old PC silently closed with close_reason="replaced".
	pcSecond := connectWKClient(t, ctx, node.GatewayAddr(), uid, pcToken, "pc-a", frame.PC)
	defer func() { _ = pcSecond.Close() }()
	_ = pcFirst.Close()

	replacedEv := requireSessionStatus(t, sink, node, func(ev webhookSessionStatusPayload) error {
		if ev.SessionID == pcFirstOnline.SessionID && !ev.Online {
			return nil
		}
		return fmt.Errorf("waiting for replaced offline of session %d", pcFirstOnline.SessionID)
	})
	require.Equal(t, "replaced", replacedEv.CloseReason)
	require.Zero(t, replacedEv.ReasonCode)
	require.Equal(t, "presence_conflict", replacedEv.Reason)
	require.Equal(t, 0, replacedEv.DeviceOnlineCount)
	require.Equal(t, 0, replacedEv.TotalOnlineCount)

	pcSecondOnline := requireSessionStatus(t, sink, node, func(ev webhookSessionStatusPayload) error {
		if ev.DeviceID == "pc-a" && ev.SessionID != pcFirstOnline.SessionID && ev.Online {
			return nil
		}
		return fmt.Errorf("waiting for second pc-a online")
	})

	// 3. Cross-device Master conflict -> old APP kicked with DISCONNECT(12, "presence_conflict") while PC remains online.
	appM1 := connectWKClient(t, ctx, node.GatewayAddr(), uid, appToken, "app-m1", frame.APP)
	defer func() { _ = appM1.Close() }()
	appM1Online := requireSessionStatus(t, sink, node, func(ev webhookSessionStatusPayload) error {
		if ev.DeviceID == "app-m1" && ev.Online && ev.DeviceOnlineCount == 1 && ev.TotalOnlineCount == 2 {
			return nil
		}
		return fmt.Errorf("waiting for app-m1 online")
	})

	appM2 := connectWKClient(t, ctx, node.GatewayAddr(), uid, appToken, "app-m2", frame.APP)
	defer func() { _ = appM2.Close() }()

	conflictKickEv := requireSessionStatus(t, sink, node, func(ev webhookSessionStatusPayload) error {
		if ev.SessionID == appM1Online.SessionID && !ev.Online {
			return nil
		}
		return fmt.Errorf("waiting for app-m1 conflict kick offline")
	})
	require.Equal(t, "kicked", conflictKickEv.CloseReason)
	require.Equal(t, uint8(frame.ReasonConnectKick), conflictKickEv.ReasonCode)
	require.Equal(t, "presence_conflict", conflictKickEv.Reason)
	require.Equal(t, 0, conflictKickEv.DeviceOnlineCount)
	require.Equal(t, 1, conflictKickEv.TotalOnlineCount)

	appM2Online := requireSessionStatus(t, sink, node, func(ev webhookSessionStatusPayload) error {
		if ev.DeviceID == "app-m2" && ev.Online && ev.DeviceOnlineCount == 1 && ev.TotalOnlineCount == 2 {
			return nil
		}
		return fmt.Errorf("waiting for app-m2 online")
	})

	// 4. Product HTTP POST /user/device_quit with custom reason_code & reason while PC stays online.
	_, err = suite.PostJSON(ctx, "http://"+node.APIAddr()+"/user/device_quit", map[string]any{
		"uid":         uid,
		"device_flag": appFlag,
		"reason_code": 130,
		"reason":      "security logout",
	}, nil)
	require.NoError(t, err, node.DumpDiagnostics())

	deviceQuitEv := requireSessionStatus(t, sink, node, func(ev webhookSessionStatusPayload) error {
		if ev.SessionID == appM2Online.SessionID && !ev.Online {
			return nil
		}
		return fmt.Errorf("waiting for app-m2 device_quit offline")
	})
	require.Equal(t, "kicked", deviceQuitEv.CloseReason)
	require.Equal(t, uint8(130), deviceQuitEv.ReasonCode)
	require.Equal(t, "security logout", deviceQuitEv.Reason)
	require.Equal(t, 0, deviceQuitEv.DeviceOnlineCount)
	require.Equal(t, 1, deviceQuitEv.TotalOnlineCount)

	// Confirm authoritative cluster-wide query via POST /user/onlinestatus still reports PC online.
	var onlineResp []struct {
		UID        string `json:"uid"`
		DeviceFlag uint8  `json:"device_flag"`
		Online     int    `json:"online"`
	}
	_, err = suite.PostJSON(ctx, "http://"+node.APIAddr()+"/user/onlinestatus", []string{uid}, &onlineResp)
	require.NoError(t, err, node.DumpDiagnostics())
	var remainingDevices []int
	for _, row := range onlineResp {
		if row.UID == uid && row.Online == 1 {
			remainingDevices = append(remainingDevices, int(row.DeviceFlag))
		}
	}
	require.Equal(t, []int{int(pcFlag)}, remainingDevices)

	// 5. Manager HTTP POST /manager/users/:uid/kick with custom reason_code & reason kicks final PC session.
	_, err = suite.PostJSON(ctx, "http://"+node.ManagerAddr()+"/manager/users/"+uid+"/kick", map[string]any{
		"device_flag": "pc",
		"reason_code": 131,
		"reason":      "ops ban",
	}, nil)
	require.NoError(t, err, node.DumpDiagnostics())

	managerKickEv := requireSessionStatus(t, sink, node, func(ev webhookSessionStatusPayload) error {
		if ev.SessionID == pcSecondOnline.SessionID && !ev.Online {
			return nil
		}
		return fmt.Errorf("waiting for pc-a manager kick offline")
	})
	require.Equal(t, "kicked", managerKickEv.CloseReason)
	require.Equal(t, uint8(131), managerKickEv.ReasonCode)
	require.Equal(t, "ops ban", managerKickEv.Reason)
	require.Equal(t, 0, managerKickEv.DeviceOnlineCount)
	require.Equal(t, 0, managerKickEv.TotalOnlineCount)

	// Collect evidence artifact.
	var allOnlineStrings []string
	var allSessionEvents []webhookSessionStatusPayload
	for _, req := range sink.snapshot() {
		switch req.Event {
		case webhookEventUserOnlineStatus:
			if vals, decErr := decodeOnlineStatus(req.Body); decErr == nil {
				allOnlineStrings = append(allOnlineStrings, vals...)
			}
		case webhookEventUserSessionStatus:
			if evs, decErr := decodeSessionStatus(req.Body); decErr == nil {
				allSessionEvents = append(allSessionEvents, evs...)
			}
		}
	}

	report := onlineStatusWebhookReport{
		OptInDefaultSessionStatusCount: 0,
		ManagerSupportedEvents:         cfgResp.SupportedEvents,
		PeerClosedEvent:                peerClosedEv,
		ReplacedEvent:                  replacedEv,
		PresenceConflictKickEvent:      conflictKickEv,
		DeviceQuitKickEvent:            deviceQuitEv,
		ManagerKickEvent:               managerKickEv,
		ObservedOnlineStatusRecords:    allOnlineStrings,
		ClusterQueryRemainingDevices:   remainingDevices,
		AllSessionStatusEvents:         allSessionEvents,
	}
	reportPath := strings.TrimSpace(os.Getenv("WK_E2E_ONLINE_STATUS_WEBHOOK_REPORT"))
	if reportPath == "" {
		reportPath = filepath.Join(t.TempDir(), "online-status-webhook-report.json")
	}
	require.NoError(t, os.MkdirAll(filepath.Dir(reportPath), 0o755))
	encoded, err := json.MarshalIndent(report, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(reportPath, append(encoded, '\n'), 0o644))
	t.Logf("online status webhook E2E report written to %s", reportPath)
}

type parsedOnlineStatus struct {
	uid               string
	deviceFlag        uint8
	online            bool
	sessionID         uint64
	deviceOnlineCount int
	totalOnlineCount  int
}

func parseOnlineStatusValue(value string) (parsedOnlineStatus, error) {
	parts := strings.Split(value, "-")
	if len(parts) < 6 {
		return parsedOnlineStatus{}, fmt.Errorf("invalid online status %q", value)
	}
	n := len(parts)
	uid := strings.Join(parts[:n-5], "-")
	flag, err := strconv.ParseUint(parts[n-5], 10, 8)
	if err != nil {
		return parsedOnlineStatus{}, err
	}
	onlineInt, err := strconv.Atoi(parts[n-4])
	if err != nil {
		return parsedOnlineStatus{}, err
	}
	sessionID, err := strconv.ParseUint(parts[n-3], 10, 64)
	if err != nil {
		return parsedOnlineStatus{}, err
	}
	devCount, err := strconv.Atoi(parts[n-2])
	if err != nil {
		return parsedOnlineStatus{}, err
	}
	totCount, err := strconv.Atoi(parts[n-1])
	if err != nil {
		return parsedOnlineStatus{}, err
	}
	return parsedOnlineStatus{
		uid:               uid,
		deviceFlag:        uint8(flag),
		online:            onlineInt == 1,
		sessionID:         sessionID,
		deviceOnlineCount: devCount,
		totalOnlineCount:  totCount,
	}, nil
}

func requireOnlineStatusRecord(
	t *testing.T,
	sink *webhookSink,
	node *suite.StartedNode,
	uid string,
	deviceFlag uint8,
	online bool,
	wantDeviceCount int,
	wantTotalCount int,
) parsedOnlineStatus {
	t.Helper()
	var matched parsedOnlineStatus
	sink.requireEvent(t, webhookEventUserOnlineStatus, node, func(req webhookRequest) error {
		values, err := decodeOnlineStatus(req.Body)
		if err != nil {
			return err
		}
		for _, v := range values {
			parsed, err := parseOnlineStatusValue(v)
			if err != nil {
				continue
			}
			if parsed.uid == uid &&
				parsed.deviceFlag == deviceFlag &&
				parsed.online == online &&
				parsed.deviceOnlineCount == wantDeviceCount &&
				parsed.totalOnlineCount == wantTotalCount {
				matched = parsed
				return nil
			}
		}
		return fmt.Errorf("want uid=%s flag=%d online=%t dev=%d total=%d, got %v",
			uid, deviceFlag, online, wantDeviceCount, wantTotalCount, values)
	})
	return matched
}

func decodeSessionStatus(body []byte) ([]webhookSessionStatusPayload, error) {
	var events []webhookSessionStatusPayload
	if err := json.Unmarshal(body, &events); err != nil {
		return nil, err
	}
	return events, nil
}

func requireSessionStatus(
	t *testing.T,
	sink *webhookSink,
	node *suite.StartedNode,
	match func(webhookSessionStatusPayload) error,
) webhookSessionStatusPayload {
	t.Helper()
	var matched webhookSessionStatusPayload
	sink.requireEvent(t, webhookEventUserSessionStatus, node, func(req webhookRequest) error {
		events, err := decodeSessionStatus(req.Body)
		if err != nil {
			return err
		}
		var lastErr error
		for _, ev := range events {
			if err := match(ev); err == nil {
				matched = ev
				return nil
			} else {
				lastErr = err
			}
		}
		if lastErr == nil {
			return fmt.Errorf("empty session status batch")
		}
		return lastErr
	})
	return matched
}

func connectWKClient(
	t *testing.T,
	ctx context.Context,
	addr, uid, token, deviceID string,
	flag frame.DeviceFlag,
) *wkclient.Client {
	t.Helper()
	cli, err := wkclient.New(wkclient.Config{Addr: addr, AutoRecvAck: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })
	_, err = cli.Connect(ctx, wkclient.ConnectOptions{
		UID:        uid,
		Token:      token,
		DeviceID:   deviceID,
		DeviceFlag: flag,
	})
	require.NoError(t, err)
	return cli
}

func registerWebhookTestToken(
	t *testing.T,
	ctx context.Context,
	apiAddr, uid, token string,
	deviceFlag, deviceLevel uint8,
	dumpDiagnostics func() string,
) {
	t.Helper()
	_, err := suite.PostJSON(ctx, "http://"+apiAddr+"/user/token", map[string]any{
		"uid":          uid,
		"token":        token,
		"device_flag":  deviceFlag,
		"device_level": deviceLevel,
	}, nil)
	require.NoError(t, err, dumpDiagnostics())
}
