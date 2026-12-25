//go:build e2e

package sender_echo_red_dot_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/gateway/testkit"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/codec"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/test/e2e/suite"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

const (
	senderUID   = "e2e-reddot-user-a"
	receiverUID = "e2e-reddot-user-b"
	groupID     = "e2e-reddot-group"
)

type recvObservation struct {
	Case        string `json:"case"`
	Device      string `json:"device"`
	Protocol    string `json:"protocol"`
	Recipient   string `json:"recipient_uid"`
	MessageID   string `json:"message_id"`
	MessageSeq  uint64 `json:"message_seq"`
	ClientMsgNo string `json:"client_msg_no"`
	FromUID     string `json:"from_uid"`
	ChannelID   string `json:"channel_id"`
	ChannelType uint8  `json:"channel_type"`
	RedDot      bool   `json:"red_dot"`
	NoPersist   bool   `json:"no_persist"`
}

type sendFact struct {
	Case        string `json:"case"`
	Entry       string `json:"entry"`
	MessageID   string `json:"message_id"`
	MessageSeq  uint64 `json:"message_seq"`
	ClientMsgNo string `json:"client_msg_no"`
	FromUID     string `json:"from_uid"`
	TargetID    string `json:"target_channel_id"`
	ChannelType uint8  `json:"channel_type"`
	NoPersist   bool   `json:"no_persist"`
	SentRedDot  bool   `json:"sent_red_dot"`
}

type historyFact struct {
	LoginUID    string `json:"login_uid"`
	ChannelID   string `json:"channel_id"`
	ChannelType uint8  `json:"channel_type"`
	MessageID   string `json:"message_id"`
	MessageSeq  uint64 `json:"message_seq"`
	ClientMsgNo string `json:"client_msg_no"`
	RedDot      int    `json:"header_red_dot"`
}

type unreadFact struct {
	UID         string `json:"uid"`
	ChannelID   string `json:"channel_id"`
	ChannelType int64  `json:"channel_type"`
	Unread      uint64 `json:"unread"`
	LastSeq     uint64 `json:"last_message_seq"`
}

type topologyReceipt struct {
	Nodes        int               `json:"nodes"`
	Passed       bool              `json:"passed"`
	BinarySHA256 string            `json:"binary_sha256"`
	Sends        []sendFact        `json:"sends"`
	Receives     []recvObservation `json:"receives"`
	History      []historyFact     `json:"history"`
	Unreads      []unreadFact      `json:"conversation_unreads"`
}

func TestSenderEchoClearsRedDotAcrossHTTPAndMultiDeviceSends(t *testing.T) {
	report := struct {
		SchemaVersion int                `json:"schema_version"`
		Issue         int                `json:"issue"`
		StartedAt     time.Time          `json:"started_at"`
		FinishedAt    time.Time          `json:"finished_at"`
		Passed        bool               `json:"passed"`
		HashSlots     int                `json:"hash_slots"`
		Topologies    []*topologyReceipt `json:"topologies"`
	}{
		SchemaVersion: 1,
		Issue:         1307,
		StartedAt:     time.Now().UTC(),
		HashSlots:     256,
	}
	defer func() {
		report.Passed = !t.Failed()
		report.FinishedAt = time.Now().UTC()
		outPath := os.Getenv("WK_E2E_SENDER_ECHO_RED_DOT_REPORT")
		if outPath == "" {
			outPath = filepath.Join(os.TempDir(), "wukongim-sender-echo-red-dot.json")
		}
		body, err := json.MarshalIndent(report, "", "  ")
		if err == nil {
			err = os.MkdirAll(filepath.Dir(outPath), 0755)
		}
		if err == nil {
			err = os.WriteFile(outPath, append(body, '\n'), 0600)
		}
		if err != nil {
			t.Errorf("write sender-echo-red-dot report: %v", err)
		}
		t.Logf("sender-echo-red-dot report: %s", outPath)
	}()

	for _, nodeCount := range []int{1, 3} {
		receipt := &topologyReceipt{Nodes: nodeCount}
		report.Topologies = append(report.Topologies, receipt)
		receipt.Passed = t.Run(fmt.Sprintf("%d-node-cluster", nodeCount), func(t *testing.T) {
			runTopology(t, receipt)
		})
	}
}

func runTopology(t *testing.T, receipt *topologyReceipt) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	opts := []suite.Option{
		suite.WithManagerHTTP(),
		suite.WithWebSocketGateway(),
	}
	for nodeID := 1; nodeID <= receipt.Nodes; nodeID++ {
		opts = append(opts, suite.WithNodeConfigOverrides(uint64(nodeID), map[string]string{
			"WK_CLUSTER_HASH_SLOT_COUNT":    "256",
			"WK_CLUSTER_INITIAL_SLOT_COUNT": "12",
			"WK_CLUSTER_CHANNEL_REPLICA_N":  strconv.Itoa(receipt.Nodes),
		}))
	}
	cluster := suite.New(t).StartStaticCluster(receipt.Nodes, opts...)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("sender-echo-red-dot diagnostics (%d-node):\n%s", receipt.Nodes, cluster.DumpDiagnostics())
		}
	})

	receipt.BinarySHA256 = mustFileSHA256(t, cluster.MustNode(1).Process.BinaryPath)
	require.NoError(t, cluster.WaitClusterReady(ctx))
	_, err := cluster.WaitSlotLeadersStable(ctx, time.Second)
	require.NoError(t, err)

	nodeAApp := cluster.MustNode(1)
	nodeBApp := cluster.MustNode(uint64(min(2, receipt.Nodes)))
	nodeAWeb := cluster.MustNode(uint64(receipt.Nodes))

	const (
		tokenAApp = "token-user-a-app"
		tokenAWeb = "token-user-a-web"
		tokenBApp = "token-user-b-app"
	)
	for _, cred := range []struct {
		uid   string
		token string
		flag  frame.DeviceFlag
	}{
		{senderUID, tokenAApp, frame.APP},
		{senderUID, tokenAWeb, frame.WEB},
		{receiverUID, tokenBApp, frame.APP},
	} {
		_, err = suite.PostJSON(ctx, "http://"+nodeAApp.APIAddr()+"/user/token", map[string]any{
			"uid":          cred.uid,
			"token":        cred.token,
			"device_flag":  int(cred.flag),
			"device_level": 0,
		}, nil)
		require.NoError(t, err)
	}

	require.NoError(t, suite.PostChannel(ctx, nodeAApp.APIAddr(), map[string]any{
		"channel_id":   groupID,
		"channel_type": frame.ChannelTypeGroup,
		"reset":        1,
		"subscribers":  []string{senderUID, receiverUID},
	}))

	senderApp := connectRawWKProtoTCP(t, nodeAApp.GatewayAddr(), senderUID, "user-a-app", frame.APP, tokenAApp)
	senderWeb := connectJSONRPCWS(t, nodeAWeb.WebSocketURL(), senderUID, "user-a-web", frame.WEB, tokenAWeb)
	receiverApp := connectRawWKProtoTCP(t, nodeBApp.GatewayAddr(), receiverUID, "user-b-app", frame.APP, tokenBApp)

	type durableExpectation struct {
		channelType uint8
		clientMsgNo string
		messageID   string
		messageSeq  uint64
		wantRedDot  int
	}
	var durablePerson, durableGroup []durableExpectation

	// 1. HTTP POST /message/send with from_uid=senderUID and header.red_dot=1
	// across Person and Group channels (both durable and transient no_persist=1).
	for _, chType := range []uint8{frame.ChannelTypePerson, frame.ChannelTypeGroup} {
		targetID, senderViewID, receiverViewID := receiverUID, receiverUID, senderUID
		chLabel := "person"
		if chType == frame.ChannelTypeGroup {
			targetID, senderViewID, receiverViewID = groupID, groupID, groupID
			chLabel = "group"
		}
		for _, noPersist := range []bool{false, true} {
			modeLabel := "durable"
			noPersistInt := 0
			if noPersist {
				modeLabel = "nopersist"
				noPersistInt = 1
			}
			caseName := fmt.Sprintf("http_send_%s_%s", chLabel, modeLabel)
			msgNo := fmt.Sprintf("msg-%d-%s", receipt.Nodes, caseName)
			payload := []byte(`{"type":1,"content":"` + caseName + `"}`)

			sendNode := cluster.MustNode(uint64(receipt.Nodes))
			resp, err := suite.PostMessageSendEventually(ctx, sendNode.APIAddr(), map[string]any{
				"from_uid":      senderUID,
				"channel_id":    targetID,
				"channel_type":  chType,
				"client_msg_no": msgNo,
				"payload":       base64.StdEncoding.EncodeToString(payload),
				"header": map[string]int{
					"no_persist": noPersistInt,
					"red_dot":    1,
					"sync_once":  0,
				},
			})
			require.NoError(t, err)
			require.Equal(t, uint8(frame.ReasonSuccess), resp.Reason)
			require.Positive(t, resp.MessageID)
			if noPersist {
				require.Zero(t, resp.MessageSeq)
			} else {
				require.Positive(t, resp.MessageSeq)
			}
			msgIDStr := strconv.FormatInt(resp.MessageID, 10)
			receipt.Sends = append(receipt.Sends, sendFact{
				Case: caseName, Entry: "http", MessageID: msgIDStr, MessageSeq: resp.MessageSeq,
				ClientMsgNo: msgNo, FromUID: senderUID, TargetID: targetID, ChannelType: chType,
				NoPersist: noPersist, SentRedDot: true,
			})
			if !noPersist {
				exp := durableExpectation{channelType: chType, clientMsgNo: msgNo, messageID: msgIDStr, messageSeq: resp.MessageSeq, wantRedDot: 1}
				if chType == frame.ChannelTypePerson {
					durablePerson = append(durablePerson, exp)
				} else {
					durableGroup = append(durableGroup, exp)
				}
			}

			// Receiver user_b MUST observe RedDot=true.
			gotB := receiverApp.requireRecv(t, msgIDStr, resp.MessageSeq, msgNo, senderUID, receiverViewID, chType, payload, noPersist)
			require.True(t, gotB.RedDot, "%s: receiver user_b must receive RedDot=true", caseName)
			receipt.Receives = append(receipt.Receives, gotB.toObservation(caseName, "user_b_app", "wkproto_tcp", receiverUID))

			// Sender user_a (both APP TCP and WEB JSON-RPC) MUST observe RedDot=false on self-echo.
			gotAApp := senderApp.requireRecv(t, msgIDStr, resp.MessageSeq, msgNo, senderUID, senderViewID, chType, payload, noPersist)
			require.False(t, gotAApp.RedDot, "%s: sender user_a APP echo must receive RedDot=false", caseName)
			receipt.Receives = append(receipt.Receives, gotAApp.toObservation(caseName, "user_a_app", "wkproto_tcp", senderUID))

			gotAWeb := senderWeb.requireRecv(t, msgIDStr, resp.MessageSeq, msgNo, senderUID, senderViewID, chType, payload, noPersist)
			require.False(t, gotAWeb.RedDot, "%s: sender user_a WEB JSON-RPC echo must receive RedDot=false", caseName)
			receipt.Receives = append(receipt.Receives, gotAWeb.toObservation(caseName, "user_a_web", "jsonrpc_ws", senderUID))
		}
	}

	// 2. Client multi-device WKProto TCP SEND (RedDot=true) from user_a APP ->
	// user_a WEB gets RedDot=false, user_b APP gets RedDot=true, user_a APP gets no echo.
	for _, chType := range []uint8{frame.ChannelTypePerson, frame.ChannelTypeGroup} {
		targetID, senderViewID, receiverViewID := receiverUID, receiverUID, senderUID
		chLabel := "person"
		if chType == frame.ChannelTypeGroup {
			targetID, senderViewID, receiverViewID = groupID, groupID, groupID
			chLabel = "group"
		}
		caseName := "wkproto_client_send_" + chLabel
		msgNo := fmt.Sprintf("msg-%d-%s", receipt.Nodes, caseName)
		payload := []byte(`{"type":1,"content":"` + caseName + `"}`)

		ack := senderApp.sendWithRetry(t, targetID, chType, msgNo, payload, true, false)
		msgIDStr := strconv.FormatInt(ack.MessageID, 10)
		receipt.Sends = append(receipt.Sends, sendFact{
			Case: caseName, Entry: "wkproto_tcp", MessageID: msgIDStr, MessageSeq: ack.MessageSeq,
			ClientMsgNo: msgNo, FromUID: senderUID, TargetID: targetID, ChannelType: chType,
			NoPersist: false, SentRedDot: true,
		})
		exp := durableExpectation{channelType: chType, clientMsgNo: msgNo, messageID: msgIDStr, messageSeq: ack.MessageSeq, wantRedDot: 1}
		if chType == frame.ChannelTypePerson {
			durablePerson = append(durablePerson, exp)
		} else {
			durableGroup = append(durableGroup, exp)
		}

		gotB := receiverApp.requireRecv(t, msgIDStr, ack.MessageSeq, msgNo, senderUID, receiverViewID, chType, payload, false)
		require.True(t, gotB.RedDot, "%s: receiver user_b must receive RedDot=true", caseName)
		receipt.Receives = append(receipt.Receives, gotB.toObservation(caseName, "user_b_app", "wkproto_tcp", receiverUID))

		gotAWeb := senderWeb.requireRecv(t, msgIDStr, ack.MessageSeq, msgNo, senderUID, senderViewID, chType, payload, false)
		require.False(t, gotAWeb.RedDot, "%s: sender sibling device user_a WEB must receive RedDot=false", caseName)
		receipt.Receives = append(receipt.Receives, gotAWeb.toObservation(caseName, "user_a_web", "jsonrpc_ws", senderUID))

		// Sending device itself must not receive same-connection echo.
		senderApp.requireQuiet(t, 250*time.Millisecond)
	}

	// 3. Client multi-device JSON-RPC WebSocket SEND (red_dot=true) from user_a WEB ->
	// user_a APP gets RedDot=false, user_b APP gets RedDot=true.
	for _, chType := range []uint8{frame.ChannelTypePerson, frame.ChannelTypeGroup} {
		targetID, senderViewID, receiverViewID := receiverUID, receiverUID, senderUID
		chLabel := "person"
		if chType == frame.ChannelTypeGroup {
			targetID, senderViewID, receiverViewID = groupID, groupID, groupID
			chLabel = "group"
		}
		caseName := "jsonrpc_client_send_" + chLabel
		msgNo := fmt.Sprintf("msg-%d-%s", receipt.Nodes, caseName)
		payload := []byte(`{"type":1,"content":"` + caseName + `"}`)

		msgIDStr, msgSeq := senderWeb.sendWithRetry(t, targetID, chType, msgNo, payload, true)
		receipt.Sends = append(receipt.Sends, sendFact{
			Case: caseName, Entry: "jsonrpc_ws", MessageID: msgIDStr, MessageSeq: msgSeq,
			ClientMsgNo: msgNo, FromUID: senderUID, TargetID: targetID, ChannelType: chType,
			NoPersist: false, SentRedDot: true,
		})
		exp := durableExpectation{channelType: chType, clientMsgNo: msgNo, messageID: msgIDStr, messageSeq: msgSeq, wantRedDot: 1}
		if chType == frame.ChannelTypePerson {
			durablePerson = append(durablePerson, exp)
		} else {
			durableGroup = append(durableGroup, exp)
		}

		gotB := receiverApp.requireRecv(t, msgIDStr, msgSeq, msgNo, senderUID, receiverViewID, chType, payload, false)
		require.True(t, gotB.RedDot, "%s: receiver user_b must receive RedDot=true", caseName)
		receipt.Receives = append(receipt.Receives, gotB.toObservation(caseName, "user_b_app", "wkproto_tcp", receiverUID))

		gotAApp := senderApp.requireRecv(t, msgIDStr, msgSeq, msgNo, senderUID, senderViewID, chType, payload, false)
		require.False(t, gotAApp.RedDot, "%s: sender sibling device user_a APP must receive RedDot=false", caseName)
		receipt.Receives = append(receipt.Receives, gotAApp.toObservation(caseName, "user_a_app", "wkproto_tcp", senderUID))
	}

	// 4. Verify server-side /conversation/list unread parity (user_a unread=0, user_b unread=3)
	// and durable /channel/messagesync preservation of header.red_dot=1.
	lastPersonSeq := durablePerson[len(durablePerson)-1].messageSeq
	lastGroupSeq := durableGroup[len(durableGroup)-1].messageSeq

	for _, check := range []struct {
		uid          string
		channelID    string
		channelType  uint8
		wantLastSeq  uint64
		wantUnread   uint64
		expectations []durableExpectation
	}{
		{senderUID, receiverUID, frame.ChannelTypePerson, lastPersonSeq, 0, durablePerson},
		{receiverUID, senderUID, frame.ChannelTypePerson, lastPersonSeq, uint64(len(durablePerson)), durablePerson},
		{senderUID, groupID, frame.ChannelTypeGroup, lastGroupSeq, 0, durableGroup},
		{receiverUID, groupID, frame.ChannelTypeGroup, lastGroupSeq, uint64(len(durableGroup)), durableGroup},
	} {
		var observedUnread unreadFact
		suite.RequireConversationEventuallyWithin(t, *nodeAApp, check.uid, check.channelID, 15*time.Second, func(item suite.ConversationListItem) error {
			if item.ChannelType != int64(check.channelType) || item.LastMessage == nil || item.LastMessage.MessageSeq != check.wantLastSeq {
				return fmt.Errorf("uid=%s channel=%s/%d tail not projected to seq %d yet", check.uid, check.channelID, check.channelType, check.wantLastSeq)
			}
			observedUnread = unreadFact{
				UID:         check.uid,
				ChannelID:   check.channelID,
				ChannelType: item.ChannelType,
				Unread:      item.Unread,
				LastSeq:     item.LastMessage.MessageSeq,
			}
			return nil
		})
		require.Equal(t, check.wantUnread, observedUnread.Unread, "server conversation unread for uid=%s channel=%s", check.uid, check.channelID)
		receipt.Unreads = append(receipt.Unreads, observedUnread)

		rows := fetchHistoryMessages(t, ctx, nodeAWeb.APIAddr(), check.uid, check.channelID, check.channelType)
		require.Len(t, rows, len(check.expectations))
		for i, exp := range check.expectations {
			require.Equal(t, exp.messageID, rows[i].MessageIDStr)
			require.Equal(t, exp.messageSeq, rows[i].MessageSeq)
			require.Equal(t, exp.clientMsgNo, rows[i].ClientMsgNo)
			require.Equal(t, exp.wantRedDot, rows[i].Header.RedDot, "durable history header.red_dot must preserve sent flag")
			receipt.History = append(receipt.History, historyFact{
				LoginUID: check.uid, ChannelID: check.channelID, ChannelType: check.channelType,
				MessageID: rows[i].MessageIDStr, MessageSeq: rows[i].MessageSeq,
				ClientMsgNo: rows[i].ClientMsgNo, RedDot: rows[i].Header.RedDot,
			})
		}
	}
}

type historyRow struct {
	MessageIDStr string `json:"message_idstr"`
	MessageSeq   uint64 `json:"message_seq"`
	ClientMsgNo  string `json:"client_msg_no"`
	Header       struct {
		RedDot int `json:"red_dot"`
	} `json:"header"`
}

func fetchHistoryMessages(t *testing.T, ctx context.Context, apiAddr, loginUID, channelID string, channelType uint8) []historyRow {
	t.Helper()
	var page struct {
		Messages []historyRow `json:"messages"`
	}
	readCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for {
		_, err := suite.PostJSON(readCtx, "http://"+apiAddr+"/channel/messagesync", map[string]any{
			"login_uid":         loginUID,
			"channel_id":        channelID,
			"channel_type":      channelType,
			"start_message_seq": 1,
			"end_message_seq":   0,
			"pull_mode":         1,
			"limit":             50,
		}, &page)
		if err == nil {
			return page.Messages
		}
		var statusErr *suite.HTTPStatusError
		if !errors.As(err, &statusErr) || statusErr.StatusCode != http.StatusServiceUnavailable {
			require.NoError(t, err)
		}
		select {
		case <-readCtx.Done():
			require.NoError(t, readCtx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func mustFileSHA256(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	h := sha256.New()
	_, err = io.Copy(h, f)
	require.NoError(t, err)
	return hex.EncodeToString(h.Sum(nil))
}

type decodedRecv struct {
	MessageID   string
	MessageSeq  uint64
	ClientMsgNo string
	FromUID     string
	ChannelID   string
	ChannelType uint8
	Payload     []byte
	RedDot      bool
	NoPersist   bool
}

func (d decodedRecv) toObservation(caseName, device, protocol, recipient string) recvObservation {
	return recvObservation{
		Case:        caseName,
		Device:      device,
		Protocol:    protocol,
		Recipient:   recipient,
		MessageID:   d.MessageID,
		MessageSeq:  d.MessageSeq,
		ClientMsgNo: d.ClientMsgNo,
		FromUID:     d.FromUID,
		ChannelID:   d.ChannelID,
		ChannelType: d.ChannelType,
		RedDot:      d.RedDot,
		NoPersist:   d.NoPersist,
	}
}

// rawWKProtoTCPClient exercises the real WKProto v6 binary TCP wire format
// including Framer.RedDot and Framer.NoPersist bits on outbound SEND frames.
type rawWKProtoTCPClient struct {
	conn    net.Conn
	proto   *codec.WKProto
	crypto  *testkit.WKProtoClient
	version uint8
	buf     []byte
	seq     atomic.Uint64
	seen    map[string]decodedRecv
}

func connectRawWKProtoTCP(t *testing.T, addr, uid, deviceID string, flag frame.DeviceFlag, token string) *rawWKProtoTCPClient {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	cryptoClient, err := testkit.NewWKProtoClient()
	require.NoError(t, err)
	proto := codec.New()

	connectPkt, err := cryptoClient.UseClientKey(&frame.ConnectPacket{
		Version:         frame.LatestVersion,
		UID:             uid,
		Token:           token,
		DeviceID:        deviceID,
		DeviceFlag:      flag,
		ClientTimestamp: time.Now().UnixMilli(),
	})
	require.NoError(t, err)

	wire, err := proto.EncodeFrame(connectPkt, frame.LatestVersion)
	require.NoError(t, err)
	require.NoError(t, conn.SetWriteDeadline(time.Now().Add(5*time.Second)))
	_, err = conn.Write(wire)
	require.NoError(t, err)

	c := &rawWKProtoTCPClient{
		conn:    conn,
		proto:   proto,
		crypto:  cryptoClient,
		version: frame.LatestVersion,
		seen:    make(map[string]decodedRecv),
	}
	rawFrame, err := c.readNextFrame(5 * time.Second)
	require.NoError(t, err)
	connack, ok := rawFrame.(*frame.ConnackPacket)
	require.True(t, ok, "expected ConnackPacket, got %T", rawFrame)
	require.Equal(t, frame.ReasonSuccess, connack.ReasonCode)
	if connack.ServerVersion > 0 {
		c.version = connack.ServerVersion
	}
	require.NoError(t, cryptoClient.ApplyConnack(connack))
	return c
}

func (c *rawWKProtoTCPClient) readNextFrame(timeout time.Duration) (frame.Frame, error) {
	deadline := time.Now().Add(timeout)
	var scratch [4096]byte
	for {
		decoded, consumed, err := c.proto.DecodeFrameDetached(c.buf, c.version)
		if err != nil {
			return nil, err
		}
		if decoded != nil {
			c.buf = append(c.buf[:0], c.buf[consumed:]...)
			return decoded, nil
		}
		if err := c.conn.SetReadDeadline(deadline); err != nil {
			return nil, err
		}
		n, readErr := c.conn.Read(scratch[:])
		if n > 0 {
			c.buf = append(c.buf, scratch[:n]...)
		}
		if readErr != nil {
			return nil, readErr
		}
	}
}

func (c *rawWKProtoTCPClient) writeFrame(f frame.Frame) error {
	wire, err := c.proto.EncodeFrame(f, c.version)
	if err != nil {
		return err
	}
	if err := c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	_, err = c.conn.Write(wire)
	return err
}

func (c *rawWKProtoTCPClient) sendWithRetry(t *testing.T, channelID string, channelType uint8, clientMsgNo string, payload []byte, redDot, noPersist bool) *frame.SendackPacket {
	t.Helper()
	seq := c.seq.Add(1)
	for attempt := 1; attempt <= 10; attempt++ {
		pkt := &frame.SendPacket{
			Framer:      frame.Framer{RedDot: redDot, NoPersist: noPersist},
			ClientSeq:   seq,
			ClientMsgNo: clientMsgNo,
			ChannelID:   channelID,
			ChannelType: channelType,
			Payload:     append([]byte(nil), payload...),
		}
		require.NoError(t, c.crypto.EncryptSendPacket(pkt))
		require.NoError(t, c.writeFrame(pkt))

		ack := c.awaitSendAck(t, seq)
		if ack.ReasonCode == frame.ReasonSuccess {
			return ack
		}
		require.True(t, suite.RetryableSendackReason(ack.ReasonCode) && attempt < 10,
			"non-retryable or exhausted SENDACK reason=%v attempt=%d msg_no=%s", ack.ReasonCode, attempt, clientMsgNo)
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("unreachable")
	return nil
}

func (c *rawWKProtoTCPClient) awaitSendAck(t *testing.T, clientSeq uint64) *frame.SendackPacket {
	t.Helper()
	for {
		raw, err := c.readNextFrame(8 * time.Second)
		require.NoError(t, err)
		switch pkt := raw.(type) {
		case *frame.SendackPacket:
			if pkt.ClientSeq == clientSeq {
				return pkt
			}
		case *frame.RecvPacket:
			c.recordAndAckRecv(t, pkt)
		case *frame.PongPacket:
		}
	}
}

func (c *rawWKProtoTCPClient) recordAndAckRecv(t *testing.T, pkt *frame.RecvPacket) decodedRecv {
	t.Helper()
	require.NoError(t, c.crypto.DecryptRecvPacket(pkt))
	idStr := strconv.FormatInt(pkt.MessageID, 10)
	rec := decodedRecv{
		MessageID:   idStr,
		MessageSeq:  pkt.MessageSeq,
		ClientMsgNo: pkt.ClientMsgNo,
		FromUID:     pkt.FromUID,
		ChannelID:   pkt.ChannelID,
		ChannelType: pkt.ChannelType,
		Payload:     append([]byte(nil), pkt.Payload...),
		RedDot:      pkt.RedDot,
		NoPersist:   pkt.NoPersist,
	}
	if prev, dup := c.seen[idStr]; dup {
		require.Equal(t, prev, rec, "duplicate RECV altered fields for message %s", idStr)
	} else {
		c.seen[idStr] = rec
	}
	if !pkt.NoPersist {
		require.NoError(t, c.writeFrame(&frame.RecvackPacket{
			MessageID:  pkt.MessageID,
			MessageSeq: pkt.MessageSeq,
		}))
	}
	return rec
}

func (c *rawWKProtoTCPClient) requireRecv(t *testing.T, wantID string, wantSeq uint64, wantMsgNo, wantFrom, wantChannel string, wantType uint8, wantPayload []byte, wantNoPersist bool) decodedRecv {
	t.Helper()
	for {
		if got, ok := c.seen[wantID]; ok {
			assertDecodedRecv(t, got, wantID, wantSeq, wantMsgNo, wantFrom, wantChannel, wantType, wantPayload, wantNoPersist)
			return got
		}
		raw, err := c.readNextFrame(8 * time.Second)
		require.NoError(t, err)
		if pkt, ok := raw.(*frame.RecvPacket); ok {
			c.recordAndAckRecv(t, pkt)
		}
	}
}

func (c *rawWKProtoTCPClient) requireQuiet(t *testing.T, window time.Duration) {
	t.Helper()
	deadline := time.Now().Add(window)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return
		}
		raw, err := c.readNextFrame(remaining)
		if err != nil {
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				return
			}
			require.NoError(t, err)
		}
		if pkt, ok := raw.(*frame.RecvPacket); ok {
			idStr := strconv.FormatInt(pkt.MessageID, 10)
			_, alreadySeen := c.seen[idStr]
			require.True(t, alreadySeen, "unexpected echo or unseen RECV on quiet sending session: id=%s", idStr)
			c.recordAndAckRecv(t, pkt)
		}
	}
}

func assertDecodedRecv(t *testing.T, got decodedRecv, wantID string, wantSeq uint64, wantMsgNo, wantFrom, wantChannel string, wantType uint8, wantPayload []byte, wantNoPersist bool) {
	t.Helper()
	require.Equal(t, wantID, got.MessageID)
	require.Equal(t, wantSeq, got.MessageSeq)
	require.Equal(t, wantMsgNo, got.ClientMsgNo)
	require.Equal(t, wantFrom, got.FromUID)
	require.Equal(t, wantChannel, got.ChannelID)
	require.Equal(t, wantType, got.ChannelType)
	require.JSONEq(t, string(wantPayload), string(got.Payload))
	require.Equal(t, wantNoPersist, got.NoPersist)
}

// jsonRPCWSClient exercises the EasySDK JSON-RPC 2.0 WebSocket protocol.
type jsonRPCWSClient struct {
	conn  *websocket.Conn
	reqID atomic.Uint64
	seen  map[string]decodedRecv
}

type jsonRPCEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      string          `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

type jsonRPCRecvHeader struct {
	NoPersist bool `json:"noPersist"`
	RedDot    bool `json:"redDot"`
	SyncOnce  bool `json:"syncOnce"`
}

type jsonRPCRecvParams struct {
	Header      *jsonRPCRecvHeader `json:"header"`
	MessageID   string             `json:"messageId"`
	MessageSeq  uint64             `json:"messageSeq"`
	ClientMsgNo string             `json:"clientMsgNo"`
	ChannelID   string             `json:"channelId"`
	ChannelType uint8              `json:"channelType"`
	FromUID     string             `json:"fromUid"`
	Payload     json.RawMessage    `json:"payload"`
}

func connectJSONRPCWS(t *testing.T, wsURL, uid, deviceID string, flag frame.DeviceFlag, token string) *jsonRPCWSClient {
	t.Helper()
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, _, err := dialer.Dial(wsURL, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	c := &jsonRPCWSClient{
		conn: conn,
		seen: make(map[string]decodedRecv),
	}
	res := c.call(t, "connect", map[string]any{
		"uid":             uid,
		"token":           token,
		"deviceId":        deviceID,
		"deviceFlag":      int(flag),
		"clientTimestamp": time.Now().UnixMilli(),
	})
	var ack struct {
		ReasonCode int `json:"reasonCode"`
	}
	require.NoError(t, json.Unmarshal(res, &ack))
	require.Equal(t, int(frame.ReasonSuccess), ack.ReasonCode)
	return c
}

func (c *jsonRPCWSClient) call(t *testing.T, method string, params any) json.RawMessage {
	t.Helper()
	id := fmt.Sprintf("req-%d", c.reqID.Add(1))
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	})
	require.NoError(t, err)
	require.NoError(t, c.conn.SetWriteDeadline(time.Now().Add(5*time.Second)))
	require.NoError(t, c.conn.WriteMessage(websocket.TextMessage, body))

	for {
		env := c.readEnvelope(t, 8*time.Second)
		if env.ID == id {
			require.Empty(t, env.Error, "JSON-RPC %s returned error %s", method, string(env.Error))
			return env.Result
		}
		if env.Method == "recv" {
			c.recordAndAckRecv(t, env.Params)
		}
	}
}

func (c *jsonRPCWSClient) sendWithRetry(t *testing.T, channelID string, channelType uint8, clientMsgNo string, payload []byte, redDot bool) (string, uint64) {
	t.Helper()
	var payloadObj any
	require.NoError(t, json.Unmarshal(payload, &payloadObj))
	for attempt := 1; attempt <= 10; attempt++ {
		res := c.call(t, "send", map[string]any{
			"clientMsgNo": clientMsgNo,
			"channelId":   channelID,
			"channelType": channelType,
			"payload":     payloadObj,
			"header": map[string]any{
				"redDot": redDot,
			},
		})
		var ack struct {
			MessageID  string `json:"messageId"`
			MessageSeq uint64 `json:"messageSeq"`
			ReasonCode uint8  `json:"reasonCode"`
		}
		require.NoError(t, json.Unmarshal(res, &ack))
		if frame.ReasonCode(ack.ReasonCode) == frame.ReasonSuccess {
			require.NotEmpty(t, ack.MessageID)
			require.Positive(t, ack.MessageSeq)
			return ack.MessageID, ack.MessageSeq
		}
		require.True(t, suite.RetryableSendackReason(frame.ReasonCode(ack.ReasonCode)) && attempt < 10,
			"JSON-RPC send reason=%d attempt=%d msg_no=%s", ack.ReasonCode, attempt, clientMsgNo)
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("unreachable")
	return "", 0
}

func (c *jsonRPCWSClient) readEnvelope(t *testing.T, timeout time.Duration) jsonRPCEnvelope {
	t.Helper()
	require.NoError(t, c.conn.SetReadDeadline(time.Now().Add(timeout)))
	_, raw, err := c.conn.ReadMessage()
	require.NoError(t, err)
	var env jsonRPCEnvelope
	require.NoError(t, json.Unmarshal(raw, &env))
	return env
}

func (c *jsonRPCWSClient) recordAndAckRecv(t *testing.T, rawParams json.RawMessage) decodedRecv {
	t.Helper()
	var p jsonRPCRecvParams
	require.NoError(t, json.Unmarshal(rawParams, &p))
	var redDot, noPersist bool
	if p.Header != nil {
		redDot = p.Header.RedDot
		noPersist = p.Header.NoPersist
	}
	// JSON-RPC payload may be an inline JSON object or a JSON string depending on dialect.
	payloadBytes := []byte(p.Payload)
	if len(payloadBytes) > 0 && payloadBytes[0] == '"' {
		var unquoted string
		require.NoError(t, json.Unmarshal(p.Payload, &unquoted))
		payloadBytes = []byte(unquoted)
	}
	rec := decodedRecv{
		MessageID:   p.MessageID,
		MessageSeq:  p.MessageSeq,
		ClientMsgNo: p.ClientMsgNo,
		FromUID:     p.FromUID,
		ChannelID:   p.ChannelID,
		ChannelType: p.ChannelType,
		Payload:     payloadBytes,
		RedDot:      redDot,
		NoPersist:   noPersist,
	}
	if prev, dup := c.seen[p.MessageID]; dup {
		require.Equal(t, prev, rec, "duplicate JSON-RPC recv altered fields for message %s", p.MessageID)
	} else {
		c.seen[p.MessageID] = rec
	}
	if !noPersist {
		ackBody, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"method":  "recvack",
			"params": map[string]any{
				"messageId":  p.MessageID,
				"messageSeq": p.MessageSeq,
			},
		})
		require.NoError(t, err)
		require.NoError(t, c.conn.SetWriteDeadline(time.Now().Add(5*time.Second)))
		require.NoError(t, c.conn.WriteMessage(websocket.TextMessage, ackBody))
	}
	return rec
}

func (c *jsonRPCWSClient) requireRecv(t *testing.T, wantID string, wantSeq uint64, wantMsgNo, wantFrom, wantChannel string, wantType uint8, wantPayload []byte, wantNoPersist bool) decodedRecv {
	t.Helper()
	for {
		if got, ok := c.seen[wantID]; ok {
			assertDecodedRecv(t, got, wantID, wantSeq, wantMsgNo, wantFrom, wantChannel, wantType, wantPayload, wantNoPersist)
			return got
		}
		env := c.readEnvelope(t, 8*time.Second)
		if env.Method == "recv" {
			c.recordAndAckRecv(t, env.Params)
		}
	}
}
