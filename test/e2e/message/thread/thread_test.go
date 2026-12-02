//go:build e2e

package thread_e2e

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/codec"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/wkprotoenc"
	"github.com/WuKongIM/WuKongIM/test/e2e/suite"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

type threadReport struct {
	SchemaVersion int                 `json:"schema_version"`
	StartedAt     time.Time           `json:"started_at"`
	FinishedAt    time.Time           `json:"finished_at"`
	Passed        bool                `json:"passed"`
	HashSlots     int                 `json:"hash_slots"`
	Cases         []*threadCaseReport `json:"cases"`
}

type threadCaseReport struct {
	Nodes                           int    `json:"nodes"`
	Phase                           string `json:"phase"`
	Passed                          bool   `json:"passed"`
	BinarySHA256                    string `json:"binary_sha256"`
	GroupThreadID                   string `json:"group_thread_id"`
	GroupReplyCount                 uint64 `json:"group_reply_count"`
	DMThreadAliceView               string `json:"dm_thread_alice_view"`
	DMThreadBobView                 string `json:"dm_thread_bob_view"`
	DMReplyCount                    uint64 `json:"dm_reply_count"`
	EditHintReceived                bool   `json:"edit_hint_received"`
	WholeClusterRestarts            int    `json:"whole_cluster_restarts"`
	ZeroThreadConversationsVerified bool   `json:"zero_thread_conversations_verified"`
	GuardsVerified                  bool   `json:"guards_verified"`
}

type legacyMsgDTO struct {
	MessageID    int64  `json:"message_id"`
	MessageIDStr string `json:"message_idstr"`
	MessageSeq   uint64 `json:"message_seq"`
	ClientMsgNo  string `json:"client_msg_no"`
	FromUID      string `json:"from_uid"`
	ChannelID    string `json:"channel_id"`
	ChannelType  uint8  `json:"channel_type"`
	Payload      []byte `json:"payload"`
	Version      uint64 `json:"version,string"`
	Header       struct {
		NoPersist int `json:"no_persist"`
		SyncOnce  int `json:"sync_once"`
		RedDot    int `json:"red_dot"`
	} `json:"header"`
}

type messageSendHTTPResp struct {
	ClientMsgNo       string `json:"client_msg_no"`
	MessageID         int64  `json:"message_id"`
	MessageSeq        uint64 `json:"message_seq"`
	Reason            uint8  `json:"reason"`
	ThreadChannelID   string `json:"thread_channel_id"`
	ThreadChannelType uint8  `json:"thread_channel_type"`
}

type threadSummariesHTTPResp struct {
	Summaries []struct {
		RootMessageID     string        `json:"root_message_id"`
		ThreadChannelID   string        `json:"thread_channel_id"`
		ThreadChannelType uint8         `json:"thread_channel_type"`
		ReplyCount        uint64        `json:"reply_count"`
		LastReplySeq      uint64        `json:"last_reply_seq"`
		LastReply         *legacyMsgDTO `json:"last_reply"`
	} `json:"summaries"`
}

func TestMessageThreadsEndToEnd(t *testing.T) {
	report := threadReport{
		SchemaVersion: 1,
		StartedAt:     time.Now().UTC(),
		HashSlots:     256,
	}
	defer func() {
		report.Passed = !t.Failed()
		report.FinishedAt = time.Now().UTC()
		dir := os.Getenv("WK_E2E_THREAD_REPORT_DIR")
		if dir == "" {
			dir = filepath.Join(os.TempDir(), "wk-thread-e2e")
		}
		path := filepath.Join(dir, "report.json")
		if body, err := json.MarshalIndent(report, "", "  "); err == nil {
			if mkErr := os.MkdirAll(dir, 0o755); mkErr == nil {
				if wErr := os.WriteFile(path, append(body, '\n'), 0o600); wErr != nil {
					t.Errorf("write report %s: %v", path, wErr)
				}
			} else {
				t.Errorf("mkdir %s: %v", dir, mkErr)
			}
		}
		t.Logf("thread e2e report: %s", path)
	}()

	for _, nodeCount := range []int{1, 3} {
		cr := &threadCaseReport{Nodes: nodeCount, Phase: "startup"}
		report.Cases = append(report.Cases, cr)
		name := fmt.Sprintf("%d-node-cluster", nodeCount)
		cr.Passed = t.Run(name, func(t *testing.T) {
			runThreadE2ECase(t, cr)
		})
	}
}

func runThreadE2ECase(t *testing.T, out *threadCaseReport) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 140*time.Second)
	defer cancel()

	opts := []suite.Option{suite.WithManagerHTTP(), suite.WithWebSocketGateway()}
	for nodeID := 1; nodeID <= out.Nodes; nodeID++ {
		opts = append(opts, suite.WithNodeConfigOverrides(uint64(nodeID), map[string]string{
			"WK_CLUSTER_HASH_SLOT_COUNT":    "256",
			"WK_CLUSTER_INITIAL_SLOT_COUNT": "12",
			"WK_CLUSTER_CHANNEL_REPLICA_N":  strconv.Itoa(out.Nodes),
		}))
	}
	cluster := suite.New(t).StartStaticCluster(out.Nodes, opts...)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("thread e2e failed phase=%s\n%s", out.Phase, cluster.DumpDiagnostics())
		}
	})

	f, err := os.Open(cluster.MustNode(1).Process.BinaryPath)
	require.NoError(t, err)
	h := sha256.New()
	_, err = io.Copy(h, f)
	require.NoError(t, f.Close())
	require.NoError(t, err)
	out.BinarySHA256 = hex.EncodeToString(h.Sum(nil))

	require.NoError(t, cluster.WaitClusterReady(ctx))
	_, err = cluster.WaitSlotLeadersStable(ctx, time.Second)
	require.NoError(t, err)

	ingressNode := cluster.MustNode(1)
	peerNode := cluster.MustNode(uint64(out.Nodes))

	const (
		alice   = "thread-alice"
		bob     = "thread-bob"
		charlie = "thread-charlie"
		dave    = "thread-dave"
		erin    = "thread-erin"
	)
	for _, uid := range []string{alice, bob, charlie, dave, erin} {
		require.NoError(t, suite.RegisterUserToken(ctx, ingressNode.APIAddr(), uid, uid+"-token"))
		_, err = suite.PostJSON(ctx, "http://"+ingressNode.APIAddr()+"/user/token", map[string]any{
			"uid": uid, "token": uid + "-ws-token", "device_flag": int(frame.WEB), "device_level": 1,
		}, nil)
		require.NoError(t, err)
	}

	// =========================================================================
	// Scenario 1: Group Thread Full Loop
	// =========================================================================
	out.Phase = "scenario-1-group-thread"
	const groupID = "e2e-thread-group"
	require.NoError(t, suite.PostChannel(ctx, ingressNode.APIAddr(), map[string]any{
		"channel_id": groupID, "channel_type": frame.ChannelTypeGroup, "reset": 1,
		"subscribers": []string{alice, bob},
	}))

	aliceTCP := connectTCP(t, ctx, ingressNode, alice)
	bobTCP := connectTCP(t, ctx, peerNode, bob)

	// Send 1 root message + 1 NoPersist-test root + 20 non-threaded messages.
	rootAck := mustHTTPSend(t, ctx, ingressNode.APIAddr(), map[string]any{
		"from_uid": alice, "channel_id": groupID, "channel_type": frame.ChannelTypeGroup,
		"client_msg_no": "grp-root", "payload": base64.StdEncoding.EncodeToString([]byte("group-root")),
		"header": map[string]int{"red_dot": 1},
	})
	drainRecv(t, ctx, aliceTCP, bobTCP, rootAck.MessageID)

	noPersistRootAck := mustHTTPSend(t, ctx, ingressNode.APIAddr(), map[string]any{
		"from_uid": alice, "channel_id": groupID, "channel_type": frame.ChannelTypeGroup,
		"client_msg_no": "grp-np-root", "payload": base64.StdEncoding.EncodeToString([]byte("group-np-root")),
		"header": map[string]int{"red_dot": 1},
	})
	drainRecv(t, ctx, aliceTCP, bobTCP, noPersistRootAck.MessageID)

	nonThreadRootIDs := make([]string, 0, 20)
	for i := 0; i < 20; i++ {
		ack := mustHTTPSend(t, ctx, ingressNode.APIAddr(), map[string]any{
			"from_uid": alice, "channel_id": groupID, "channel_type": frame.ChannelTypeGroup,
			"client_msg_no": fmt.Sprintf("grp-plain-%d", i), "payload": base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("plain-%d", i))),
			"header": map[string]int{"red_dot": 1},
		})
		nonThreadRootIDs = append(nonThreadRootIDs, strconv.FormatInt(ack.MessageID, 10))
		drainRecv(t, ctx, aliceTCP, bobTCP, ack.MessageID)
	}

	groupThreadID, err := channelid.EncodeThreadChannel(channelid.ThreadChannel{
		ParentChannelID: groupID, ParentChannelType: frame.ChannelTypeGroup, RootMessageID: uint64(rootAck.MessageID),
	})
	require.NoError(t, err)
	out.GroupThreadID = groupThreadID

	noPersistThreadID, err := channelid.EncodeThreadChannel(channelid.ThreadChannel{
		ParentChannelID: groupID, ParentChannelType: frame.ChannelTypeGroup, RootMessageID: uint64(noPersistRootAck.MessageID),
	})
	require.NoError(t, err)

	// 1a. Reply 1 via native WKProto TCP ChannelType=13 (alice -> bob).
	tcpAck := mustTCPSend(t, aliceTCP, &frame.SendPacket{
		ClientSeq: 1, ClientMsgNo: "grp-reply-1",
		ChannelID: groupThreadID, ChannelType: frame.ChannelTypeThread,
		Payload: []byte("group-reply-1"),
	})
	require.Equal(t, frame.ReasonSuccess, tcpAck.ReasonCode)
	bobR1 := waitRecvByID(t, ctx, bobTCP, tcpAck.MessageID)
	require.Equal(t, frame.ChannelTypeThread, bobR1.ChannelType)
	require.Equal(t, groupThreadID, bobR1.ChannelID)
	require.Equal(t, []byte("group-reply-1"), bobR1.Payload)

	// 1b. Reply 2 via HTTP thread_root_message_id sugar (bob -> alice).
	reply2Ack := mustHTTPSend(t, ctx, peerNode.APIAddr(), map[string]any{
		"from_uid": bob, "channel_id": groupID, "channel_type": frame.ChannelTypeGroup,
		"thread_root_message_id": strconv.FormatInt(rootAck.MessageID, 10),
		"client_msg_no":          "grp-reply-2", "payload": base64.StdEncoding.EncodeToString([]byte("group-reply-2")),
		"header": map[string]int{"red_dot": 1},
	})
	require.Equal(t, groupThreadID, reply2Ack.ThreadChannelID)
	require.Equal(t, frame.ChannelTypeThread, reply2Ack.ThreadChannelType)
	aliceR2 := waitRecvByID(t, ctx, aliceTCP, reply2Ack.MessageID)
	require.Equal(t, frame.ChannelTypeThread, aliceR2.ChannelType)
	require.Equal(t, groupThreadID, aliceR2.ChannelID)

	// 1c. NoPersist transient reply on noPersistRoot returns RECV with seq==0 & type==13.
	npAck := mustHTTPSend(t, ctx, ingressNode.APIAddr(), map[string]any{
		"from_uid": alice, "channel_id": noPersistThreadID, "channel_type": frame.ChannelTypeThread,
		"client_msg_no": "grp-np-typing", "payload": base64.StdEncoding.EncodeToString([]byte("typing")),
		"header": map[string]int{"no_persist": 1},
	})
	bobNP := waitRecvByID(t, ctx, bobTCP, npAck.MessageID)
	require.Equal(t, frame.ChannelTypeThread, bobNP.ChannelType)
	require.Equal(t, noPersistThreadID, bobNP.ChannelID)
	require.Equal(t, uint64(0), bobNP.MessageSeq)
	require.True(t, bobNP.NoPersist)

	// 1d. Parent /channel/messagesync must have ONLY 22 parent messages (zero thread replies).
	parentMsgs := syncChannelAll(t, ctx, ingressNode.APIAddr(), alice, groupID, frame.ChannelTypeGroup)
	require.Len(t, parentMsgs, 22)
	for _, m := range parentMsgs {
		require.Equal(t, frame.ChannelTypeGroup, m.ChannelType)
	}

	// 1e. /conversation/list & /conversation/sync must NEVER include type==13, and g1 preview stays on plain-19.
	lastParentMsg := parentMsgs[len(parentMsgs)-1]
	for _, uid := range []string{alice, bob} {
		assertZeroThreadConversationsAndPreview(t, ctx, *peerNode, uid, groupID, lastParentMsg.MessageSeq)
	}

	// 1f. Batch summaries on 22 roots (rootAck, noPersistRootAck, + 20 non-threaded) queried by bob (sender of latest reply!).
	queryIDs := append([]string{strconv.FormatInt(rootAck.MessageID, 10), strconv.FormatInt(noPersistRootAck.MessageID, 10)}, nonThreadRootIDs...)
	sumRespNoLast, hdrNoLast := postThreadSummaries(t, ctx, peerNode.APIAddr(), map[string]any{
		"login_uid": bob, "channel_id": groupID, "channel_type": frame.ChannelTypeGroup,
		"root_message_ids": queryIDs, "include_last_reply": 0,
	})
	require.NotEmpty(t, hdrNoLast.Get("X-WK-Content-Epoch"))
	require.Len(t, sumRespNoLast.Summaries, 1)
	require.Equal(t, strconv.FormatInt(rootAck.MessageID, 10), sumRespNoLast.Summaries[0].RootMessageID)
	require.Equal(t, uint64(2), sumRespNoLast.Summaries[0].ReplyCount)
	out.GroupReplyCount = sumRespNoLast.Summaries[0].ReplyCount
	require.Equal(t, reply2Ack.MessageSeq, sumRespNoLast.Summaries[0].LastReplySeq)
	require.Nil(t, sumRespNoLast.Summaries[0].LastReply)

	sumRespWithLast, _ := postThreadSummaries(t, ctx, peerNode.APIAddr(), map[string]any{
		"login_uid": bob, "channel_id": groupID, "channel_type": frame.ChannelTypeGroup,
		"root_message_ids": queryIDs, "include_last_reply": 1,
	})
	require.Len(t, sumRespWithLast.Summaries, 1)
	require.NotNil(t, sumRespWithLast.Summaries[0].LastReply)
	require.Equal(t, reply2Ack.MessageID, sumRespWithLast.Summaries[0].LastReply.MessageID)
	require.Equal(t, []byte("group-reply-2"), sumRespWithLast.Summaries[0].LastReply.Payload)

	// 1g. Forward/backward thread sync + mixed /channel/messagesyncbatch.
	threadUp := syncChannelPage(t, ctx, ingressNode.APIAddr(), alice, groupThreadID, frame.ChannelTypeThread, 1, 0, 1, 1)
	require.Equal(t, 1, threadUp.More)
	require.Len(t, threadUp.Messages, 1)
	require.Equal(t, []byte("group-reply-1"), threadUp.Messages[0].Payload)

	threadDown := syncChannelPage(t, ctx, peerNode.APIAddr(), bob, groupThreadID, frame.ChannelTypeThread, 0, 0, 0, 10)
	require.Len(t, threadDown.Messages, 2)

	var batchResp struct {
		Items []struct {
			ChannelID   string         `json:"channel_id"`
			ChannelType uint8          `json:"channel_type"`
			Messages    []legacyMsgDTO `json:"messages"`
		} `json:"items"`
	}
	_, err = suite.PostJSON(ctx, "http://"+peerNode.APIAddr()+"/channel/messagesyncbatch", map[string]any{
		"login_uid": bob,
		"items": []map[string]any{
			{"channel_id": groupID, "channel_type": frame.ChannelTypeGroup, "limit": 5},
			{"channel_id": groupThreadID, "channel_type": frame.ChannelTypeThread, "limit": 5},
		},
	}, &batchResp)
	require.NoError(t, err)
	require.Len(t, batchResp.Items, 2)
	require.Len(t, batchResp.Items[1].Messages, 2)

	// =========================================================================
	// Scenario 2: DM (Person) Thread Full Loop
	// =========================================================================
	out.Phase = "scenario-2-dm-thread"
	dmRootAck := mustHTTPSend(t, ctx, ingressNode.APIAddr(), map[string]any{
		"from_uid": alice, "channel_id": bob, "channel_type": frame.ChannelTypePerson,
		"client_msg_no": "dm-root", "payload": base64.StdEncoding.EncodeToString([]byte("dm-root")),
		"header": map[string]int{"red_dot": 1},
	})
	waitRecvByID(t, ctx, bobTCP, dmRootAck.MessageID)

	suite.RequireConversationEventuallyWithin(t, *peerNode, alice, bob, 15*time.Second, func(item suite.ConversationListItem) error {
		if item.ChannelType != int64(frame.ChannelTypePerson) || item.LastMessage == nil {
			return fmt.Errorf("person conversation missing")
		}
		return nil
	})

	aliceViewThread, err := channelid.EncodeThreadChannel(channelid.ThreadChannel{
		ParentChannelID: bob, ParentChannelType: frame.ChannelTypePerson, RootMessageID: uint64(dmRootAck.MessageID),
	})
	require.NoError(t, err)
	bobViewThread, err := channelid.EncodeThreadChannel(channelid.ThreadChannel{
		ParentChannelID: alice, ParentChannelType: frame.ChannelTypePerson, RootMessageID: uint64(dmRootAck.MessageID),
	})
	require.NoError(t, err)
	out.DMThreadAliceView = aliceViewThread
	out.DMThreadBobView = bobViewThread

	// Alice sends via TCP using peer-projected thread ID; bob receives projected alice-view.
	dmAck1 := mustTCPSend(t, aliceTCP, &frame.SendPacket{
		ClientSeq: 2, ClientMsgNo: "dm-reply-1",
		ChannelID: aliceViewThread, ChannelType: frame.ChannelTypeThread,
		Payload: []byte("dm-reply-1"),
	})
	require.Equal(t, frame.ReasonSuccess, dmAck1.ReasonCode)
	bobDMRecv := waitRecvByID(t, ctx, bobTCP, dmAck1.MessageID)
	require.Equal(t, frame.ChannelTypeThread, bobDMRecv.ChannelType)
	require.Equal(t, bobViewThread, bobDMRecv.ChannelID)

	// Bob replies via HTTP sugar; alice receives projected bob-view.
	dmAck2 := mustHTTPSend(t, ctx, peerNode.APIAddr(), map[string]any{
		"from_uid": bob, "channel_id": alice, "channel_type": frame.ChannelTypePerson,
		"thread_root_message_id": strconv.FormatInt(dmRootAck.MessageID, 10),
		"client_msg_no":          "dm-reply-2", "payload": base64.StdEncoding.EncodeToString([]byte("dm-reply-2")),
		"header": map[string]int{"red_dot": 1},
	})
	require.Equal(t, bobViewThread, dmAck2.ThreadChannelID)
	aliceDMRecv := waitRecvByID(t, ctx, aliceTCP, dmAck2.MessageID)
	require.Equal(t, aliceViewThread, aliceDMRecv.ChannelID)

	// Summaries and sync project per user.
	dmSumAlice, _ := postThreadSummaries(t, ctx, ingressNode.APIAddr(), map[string]any{
		"login_uid": alice, "channel_id": bob, "channel_type": frame.ChannelTypePerson,
		"root_message_ids": []string{strconv.FormatInt(dmRootAck.MessageID, 10)}, "include_last_reply": 1,
	})
	require.Len(t, dmSumAlice.Summaries, 1)
	require.Equal(t, uint64(2), dmSumAlice.Summaries[0].ReplyCount)
	out.DMReplyCount = dmSumAlice.Summaries[0].ReplyCount
	require.Equal(t, aliceViewThread, dmSumAlice.Summaries[0].ThreadChannelID)
	require.NotNil(t, dmSumAlice.Summaries[0].LastReply)
	require.Equal(t, aliceViewThread, dmSumAlice.Summaries[0].LastReply.ChannelID)

	// Non-participant charlie forging canonical alice@bob thread ID is rejected on send, sync, and summaries.
	canonicalDM := channelid.EncodePersonChannel(alice, bob)
	canonicalDMThread, err := channelid.EncodeThreadChannel(channelid.ThreadChannel{
		ParentChannelID: canonicalDM, ParentChannelType: frame.ChannelTypePerson, RootMessageID: uint64(dmRootAck.MessageID),
	})
	require.NoError(t, err)
	assertHTTPStatusNotOK(t, ctx, ingressNode.APIAddr(), "/message/send", map[string]any{
		"from_uid": charlie, "channel_id": canonicalDMThread, "channel_type": frame.ChannelTypeThread,
		"payload": base64.StdEncoding.EncodeToString([]byte("spoof")),
	})
	assertHTTPStatusNotOK(t, ctx, ingressNode.APIAddr(), "/channel/messagesync", map[string]any{
		"login_uid": charlie, "channel_id": canonicalDMThread, "channel_type": frame.ChannelTypeThread, "limit": 10,
	})
	assertHTTPStatusNotOK(t, ctx, ingressNode.APIAddr(), "/channel/thread/summaries", map[string]any{
		"login_uid": charlie, "channel_id": canonicalDM, "channel_type": frame.ChannelTypePerson,
		"root_message_ids": []string{strconv.FormatInt(dmRootAck.MessageID, 10)},
	})

	// =========================================================================
	// Scenario 3: Permissions, Visibility Floors & Domain Guards
	// =========================================================================
	out.Phase = "scenario-3-guards-and-visibility"
	// Non-member charlie denied on group send, sync, summaries.
	nonMemberResp := mustPostSendRaw(t, ctx, ingressNode.APIAddr(), map[string]any{
		"from_uid": charlie, "channel_id": groupThreadID, "channel_type": frame.ChannelTypeThread,
		"payload": base64.StdEncoding.EncodeToString([]byte("intrude")),
	})
	require.Equal(t, uint8(frame.ReasonSubscriberNotExist), nonMemberResp.Reason)
	assertHTTPStatusNotOK(t, ctx, ingressNode.APIAddr(), "/channel/messagesync", map[string]any{
		"login_uid": charlie, "channel_id": groupThreadID, "channel_type": frame.ChannelTypeThread, "limit": 10,
	})
	assertHTTPStatusNotOK(t, ctx, ingressNode.APIAddr(), "/channel/thread/summaries", map[string]any{
		"login_uid": charlie, "channel_id": groupID, "channel_type": frame.ChannelTypeGroup,
		"root_message_ids": []string{strconv.FormatInt(rootAck.MessageID, 10)},
	})

	// Nonexistent root rejected with ReasonChannelNotExist; nested thread rejected with 400.
	badRootResp := mustPostSendRaw(t, ctx, ingressNode.APIAddr(), map[string]any{
		"from_uid": alice, "channel_id": groupID, "channel_type": frame.ChannelTypeGroup,
		"thread_root_message_id": "999999999",
		"payload":                base64.StdEncoding.EncodeToString([]byte("ghost")),
	})
	require.Equal(t, uint8(frame.ReasonChannelNotExist), badRootResp.Reason)
	assertHTTPStatusNotOK(t, ctx, ingressNode.APIAddr(), "/message/send", map[string]any{
		"from_uid": alice, "channel_id": groupThreadID, "channel_type": frame.ChannelTypeThread,
		"thread_root_message_id": "100",
		"payload":                base64.StdEncoding.EncodeToString([]byte("nested")),
	})

	// Late joiner dave (added AFTER rootAck) must NOT see rootAck's thread in sync or summaries.
	_, err = suite.PostJSON(ctx, "http://"+ingressNode.APIAddr()+"/channel/subscriber_add", map[string]any{
		"channel_id": groupID, "channel_type": frame.ChannelTypeGroup, "subscribers": []string{dave},
	}, nil)
	require.NoError(t, err)
	daveThreadSync := syncChannelAll(t, ctx, ingressNode.APIAddr(), dave, groupThreadID, frame.ChannelTypeThread)
	require.Empty(t, daveThreadSync)
	daveSum, _ := postThreadSummaries(t, ctx, peerNode.APIAddr(), map[string]any{
		"login_uid": dave, "channel_id": groupID, "channel_type": frame.ChannelTypeGroup,
		"root_message_ids": []string{strconv.FormatInt(rootAck.MessageID, 10)},
	})
	require.Empty(t, daveSum.Summaries)
	daveLateSend := mustPostSendRaw(t, ctx, ingressNode.APIAddr(), map[string]any{
		"from_uid": dave, "channel_id": groupThreadID, "channel_type": frame.ChannelTypeThread,
		"payload": base64.StdEncoding.EncodeToString([]byte("late-join-reply")),
	})
	require.Equal(t, uint8(frame.ReasonChannelNotExist), daveLateSend.Reason)

	// History clear + permission guards on dedicated guard group g_guard.
	const guardGroup = "e2e-thread-guard-group"
	require.NoError(t, suite.PostChannel(ctx, ingressNode.APIAddr(), map[string]any{
		"channel_id": guardGroup, "channel_type": frame.ChannelTypeGroup, "reset": 1,
		"subscribers": []string{alice, bob},
	}))
	guardRoot := mustHTTPSend(t, ctx, ingressNode.APIAddr(), map[string]any{
		"from_uid": alice, "channel_id": guardGroup, "channel_type": frame.ChannelTypeGroup,
		"client_msg_no": "guard-root", "payload": base64.StdEncoding.EncodeToString([]byte("guard-root")),
		"header": map[string]int{"red_dot": 1},
	})
	guardReply := mustHTTPSend(t, ctx, ingressNode.APIAddr(), map[string]any{
		"from_uid": bob, "channel_id": guardGroup, "channel_type": frame.ChannelTypeGroup,
		"thread_root_message_id": strconv.FormatInt(guardRoot.MessageID, 10),
		"client_msg_no":          "guard-r1", "payload": base64.StdEncoding.EncodeToString([]byte("guard-r1")),
	})
	require.Equal(t, frame.ReasonSuccess, frame.ReasonCode(guardReply.Reason))

	// Bob clears conversation history -> deleted_to_seq >= guardRoot.Seq -> guard thread hidden in sync & summaries!
	_, err = suite.PostJSON(ctx, "http://"+ingressNode.APIAddr()+"/conversations/delete", map[string]any{
		"uid": bob, "channel_id": guardGroup, "channel_type": frame.ChannelTypeGroup,
	}, nil)
	require.NoError(t, err)
	bobGuardSync := syncChannelAll(t, ctx, ingressNode.APIAddr(), bob, guardReply.ThreadChannelID, frame.ChannelTypeThread)
	require.Empty(t, bobGuardSync)
	bobGuardSum, _ := postThreadSummaries(t, ctx, ingressNode.APIAddr(), map[string]any{
		"login_uid": bob, "channel_id": guardGroup, "channel_type": frame.ChannelTypeGroup,
		"root_message_ids": []string{strconv.FormatInt(guardRoot.MessageID, 10)},
	})
	require.Empty(t, bobGuardSum.Summaries)
	bobClearedSend := mustPostSendRaw(t, ctx, ingressNode.APIAddr(), map[string]any{
		"from_uid": bob, "channel_id": guardReply.ThreadChannelID, "channel_type": frame.ChannelTypeThread,
		"payload": base64.StdEncoding.EncodeToString([]byte("cleared-history-reply")),
	})
	require.Equal(t, uint8(frame.ReasonChannelNotExist), bobClearedSend.Reason)

	// Send-ban, denylist, and disband on guardGroup block thread operations.
	_, err = suite.PostJSON(ctx, "http://"+ingressNode.APIAddr()+"/channel/send_ban", map[string]any{
		"channel_id": guardGroup, "channel_type": frame.ChannelTypeGroup, "send_ban": 1,
	}, nil)
	require.NoError(t, err)
	require.Equal(t, uint8(frame.ReasonSendBan), mustPostSendRaw(t, ctx, ingressNode.APIAddr(), map[string]any{
		"from_uid": alice, "channel_id": guardReply.ThreadChannelID, "channel_type": frame.ChannelTypeThread,
		"payload": base64.StdEncoding.EncodeToString([]byte("banned")),
	}).Reason)
	_, err = suite.PostJSON(ctx, "http://"+ingressNode.APIAddr()+"/channel/send_ban", map[string]any{
		"channel_id": guardGroup, "channel_type": frame.ChannelTypeGroup, "send_ban": 0,
	}, nil)
	require.NoError(t, err)
	_, err = suite.PostJSON(ctx, "http://"+ingressNode.APIAddr()+"/channel/blacklist_set", map[string]any{
		"channel_id": guardGroup, "channel_type": frame.ChannelTypeGroup, "uids": []string{alice},
	}, nil)
	require.NoError(t, err)
	require.Equal(t, uint8(frame.ReasonInBlacklist), mustPostSendRaw(t, ctx, ingressNode.APIAddr(), map[string]any{
		"from_uid": alice, "channel_id": guardReply.ThreadChannelID, "channel_type": frame.ChannelTypeThread,
		"payload": base64.StdEncoding.EncodeToString([]byte("denylisted")),
	}).Reason)
	_, err = suite.PostJSON(ctx, "http://"+ingressNode.APIAddr()+"/channel/delete", map[string]any{
		"channel_id": guardGroup, "channel_type": frame.ChannelTypeGroup,
	}, nil)
	require.NoError(t, err)
	assertHTTPStatusNotOK(t, ctx, ingressNode.APIAddr(), "/channel/messagesync", map[string]any{
		"login_uid": alice, "channel_id": guardReply.ThreadChannelID, "channel_type": frame.ChannelTypeThread, "limit": 10,
	})

	// Direct channel/conversation/cmdsync mutations on ChannelTypeThread=13 must ALL be rejected.
	for _, tc := range []struct {
		path string
		body map[string]any
	}{
		{"/channel/subscriber_add", map[string]any{"channel_id": groupThreadID, "channel_type": frame.ChannelTypeThread, "subscribers": []string{alice}}},
		{"/channel/delete", map[string]any{"channel_id": groupThreadID, "channel_type": frame.ChannelTypeThread}},
		{"/conversations/clearUnread", map[string]any{"uid": alice, "channel_id": groupThreadID, "channel_type": frame.ChannelTypeThread}},
		{"/conversations/setUnread", map[string]any{"uid": alice, "channel_id": groupThreadID, "channel_type": frame.ChannelTypeThread, "unread": 1}},
		{"/conversations/delete", map[string]any{"uid": alice, "channel_id": groupThreadID, "channel_type": frame.ChannelTypeThread}},
		{"/message/cmd/bind", map[string]any{"uid": alice, "channel_id": groupThreadID, "channel_type": frame.ChannelTypeThread}},
	} {
		assertHTTPStatusNotOK(t, ctx, ingressNode.APIAddr(), tc.path, tc.body)
	}
	out.GuardsVerified = true

	// =========================================================================
	// Scenario 4: Message Edits, /channel/messageupdates (JoinSeq > 1) & Cluster Restart
	// =========================================================================
	out.Phase = "scenario-4-edits-and-restart"
	// Create g_edit: send 2 msgs first, add erin (so erin's JoinSeq == 3 > 1), then send editRoot (Seq == 3).
	const editGroup = "e2e-thread-edit-group"
	require.NoError(t, suite.PostChannel(ctx, ingressNode.APIAddr(), map[string]any{
		"channel_id": editGroup, "channel_type": frame.ChannelTypeGroup, "reset": 1,
		"subscribers": []string{alice},
	}))
	for i := 0; i < 2; i++ {
		mustHTTPSend(t, ctx, ingressNode.APIAddr(), map[string]any{
			"from_uid": alice, "channel_id": editGroup, "channel_type": frame.ChannelTypeGroup,
			"client_msg_no": fmt.Sprintf("pre-erin-%d", i), "payload": base64.StdEncoding.EncodeToString([]byte("pre")),
		})
	}
	_, err = suite.PostJSON(ctx, "http://"+ingressNode.APIAddr()+"/channel/subscriber_add", map[string]any{
		"channel_id": editGroup, "channel_type": frame.ChannelTypeGroup, "subscribers": []string{erin},
	}, nil)
	require.NoError(t, err)
	editRoot := mustHTTPSend(t, ctx, ingressNode.APIAddr(), map[string]any{
		"from_uid": alice, "channel_id": editGroup, "channel_type": frame.ChannelTypeGroup,
		"client_msg_no": "edit-root", "payload": base64.StdEncoding.EncodeToString([]byte("edit-root")),
		"header": map[string]int{"red_dot": 1},
	})
	editReply := mustHTTPSend(t, ctx, peerNode.APIAddr(), map[string]any{
		"from_uid": alice, "channel_id": editGroup, "channel_type": frame.ChannelTypeGroup,
		"thread_root_message_id": strconv.FormatInt(editRoot.MessageID, 10),
		"client_msg_no":          "edit-reply-1", "payload": base64.StdEncoding.EncodeToString([]byte("edit-before")),
		"header": map[string]int{"red_dot": 1},
	})
	editThreadID := editReply.ThreadChannelID

	// Connect erin over WebSocket JSON-RPC and enable message_updates to receive online hint.
	ws := dialAndEnableMessageUpdatesWS(t, peerNode.WebSocketURL(), erin, erin+"-ws-token")

	// Bootstrap erin's /channel/messageupdates cursor before editing.
	var muInit struct {
		Updates []struct {
			MessageID  string `json:"message_id"`
			MessageSeq string `json:"message_seq"`
			Payload    []byte `json:"payload"`
			Version    string `json:"version"`
		} `json:"updates"`
		NextUpdateCursor string `json:"next_update_cursor"`
		ResetRequired    bool   `json:"reset_required"`
	}
	_, err = suite.PostJSON(ctx, "http://"+peerNode.APIAddr()+"/channel/messageupdates", map[string]any{
		"login_uid": erin, "channel_id": editThreadID, "channel_type": frame.ChannelTypeThread,
	}, &muInit)
	require.NoError(t, err)
	require.True(t, muInit.ResetRequired)

	// Fetch content epoch and edit editReply.
	_, hdr := postThreadSummaries(t, ctx, ingressNode.APIAddr(), map[string]any{
		"login_uid": erin, "channel_id": editGroup, "channel_type": frame.ChannelTypeGroup,
		"root_message_ids": []string{strconv.FormatInt(editRoot.MessageID, 10)}, "include_last_reply": 1,
	})
	contentEpoch := hdr.Get("X-WK-Content-Epoch")
	require.NotEmpty(t, contentEpoch)

	_, err = suite.PostJSON(ctx, "http://"+ingressNode.APIAddr()+"/message/update", map[string]any{
		"login_uid":              alice,
		"channel_id":             editThreadID,
		"channel_type":           frame.ChannelTypeThread,
		"message_id":             strconv.FormatInt(editReply.MessageID, 10),
		"expected_version":       "0",
		"expected_content_epoch": contentEpoch,
		"request_id":             "e2e-edit-req-1",
		"payload":                []byte("edit-after"),
	}, nil)
	require.NoError(t, err)

	// Wait for online message_updated hint on erin's WebSocket JSON-RPC session.
	waitMessageUpdatedHintWS(t, ws, editThreadID, editReply.MessageID)
	out.EditHintReceived = true
	_ = ws.Close()

	// Verify /channel/messageupdates returns the edited reply for erin even with parent JoinSeq > 1.
	var muPoll struct {
		Updates []struct {
			MessageID  string `json:"message_id"`
			MessageSeq string `json:"message_seq"`
			Payload    []byte `json:"payload"`
			Version    string `json:"version"`
		} `json:"updates"`
		NextUpdateCursor string `json:"next_update_cursor"`
		ResetRequired    bool   `json:"reset_required"`
	}
	_, err = suite.PostJSON(ctx, "http://"+peerNode.APIAddr()+"/channel/messageupdates", map[string]any{
		"login_uid": erin, "channel_id": editThreadID, "channel_type": frame.ChannelTypeThread,
		"update_cursor": muInit.NextUpdateCursor,
	}, &muPoll)
	require.NoError(t, err)
	require.False(t, muPoll.ResetRequired)
	require.Len(t, muPoll.Updates, 1)
	require.Equal(t, []byte("edit-after"), muPoll.Updates[0].Payload)

	// Check /channel/thread/summaries shows edited last_reply before restart.
	editSumBefore, _ := postThreadSummaries(t, ctx, ingressNode.APIAddr(), map[string]any{
		"login_uid": erin, "channel_id": editGroup, "channel_type": frame.ChannelTypeGroup,
		"root_message_ids": []string{strconv.FormatInt(editRoot.MessageID, 10)}, "include_last_reply": 1,
	})
	require.Len(t, editSumBefore.Summaries, 1)
	require.NotNil(t, editSumBefore.Summaries[0].LastReply)
	require.Equal(t, []byte("edit-after"), editSumBefore.Summaries[0].LastReply.Payload)

	// Close TCP connections and execute full cluster restart.
	require.NoError(t, aliceTCP.Close())
	require.NoError(t, bobTCP.Close())

	out.Phase = "whole-cluster-restart"
	for i := range cluster.Nodes {
		require.NoError(t, cluster.Nodes[i].Stop())
	}
	for i := range cluster.Nodes {
		require.NoError(t, cluster.StartStoppedNode(cluster.Nodes[i].Spec.ID))
	}
	out.WholeClusterRestarts++
	require.NoError(t, cluster.WaitClusterReady(ctx))
	_, err = cluster.WaitSlotLeadersStable(ctx, time.Second)
	require.NoError(t, err)

	// After restart: verify group thread history, DM thread history, edited summary, and zero conversations!
	restartedGroupSync := syncChannelAll(t, ctx, peerNode.APIAddr(), bob, groupThreadID, frame.ChannelTypeThread)
	require.Len(t, restartedGroupSync, 2)
	restartedEditSum, _ := postThreadSummaries(t, ctx, peerNode.APIAddr(), map[string]any{
		"login_uid": erin, "channel_id": editGroup, "channel_type": frame.ChannelTypeGroup,
		"root_message_ids": []string{strconv.FormatInt(editRoot.MessageID, 10)}, "include_last_reply": 1,
	})
	require.Len(t, restartedEditSum.Summaries, 1)
	require.NotNil(t, restartedEditSum.Summaries[0].LastReply)
	require.Equal(t, []byte("edit-after"), restartedEditSum.Summaries[0].LastReply.Payload)

	restartedDMSum, _ := postThreadSummaries(t, ctx, peerNode.APIAddr(), map[string]any{
		"login_uid": bob, "channel_id": alice, "channel_type": frame.ChannelTypePerson,
		"root_message_ids": []string{strconv.FormatInt(dmRootAck.MessageID, 10)}, "include_last_reply": 1,
	})
	require.Len(t, restartedDMSum.Summaries, 1)
	require.Equal(t, uint64(2), restartedDMSum.Summaries[0].ReplyCount)
	require.Equal(t, bobViewThread, restartedDMSum.Summaries[0].ThreadChannelID)

	for _, uid := range []string{alice, bob, erin} {
		assertZeroThreadConversationsAndPreview(t, ctx, *peerNode, uid, "", 0)
	}
	out.ZeroThreadConversationsVerified = true
	out.Phase = "complete"
}

func connectTCP(t *testing.T, ctx context.Context, node *suite.StartedNode, uid string) *suite.WKProtoClient {
	t.Helper()
	c, err := suite.NewWKProtoClientWithTimeout(8 * time.Second)
	require.NoError(t, err)
	_, err = c.ConnectWithTokenContext(ctx, node.GatewayAddr(), uid, uid+"-dev", uid+"-token")
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func mustHTTPSend(t *testing.T, ctx context.Context, apiAddr string, body map[string]any) messageSendHTTPResp {
	t.Helper()
	data, err := json.Marshal(body)
	require.NoError(t, err)
	var out messageSendHTTPResp
	deadline := time.Now().Add(15 * time.Second)
	for {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+apiAddr+"/message/send", bytes.NewReader(data))
		require.NoError(t, reqErr)
		req.Header.Set("Content-Type", "application/json")
		resp, doErr := http.DefaultClient.Do(req)
		require.NoError(t, doErr)
		respBytes, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.NoError(t, readErr)
		if resp.StatusCode == http.StatusServiceUnavailable && strings.Contains(string(respBytes), "retry required") && time.Now().Before(deadline) {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		require.Equal(t, http.StatusOK, resp.StatusCode, "POST /message/send body=%s", string(respBytes))
		require.NoError(t, json.Unmarshal(respBytes, &out))
		require.Equal(t, uint8(frame.ReasonSuccess), out.Reason, "send response=%s", string(respBytes))
		return out
	}
}

func mustPostSendRaw(t *testing.T, ctx context.Context, apiAddr string, body map[string]any) messageSendHTTPResp {
	t.Helper()
	var out messageSendHTTPResp
	_, err := suite.PostJSON(ctx, "http://"+apiAddr+"/message/send", body, &out)
	require.NoError(t, err)
	return out
}

func mustTCPSend(t *testing.T, c *suite.WKProtoClient, pkt *frame.SendPacket) *frame.SendackPacket {
	t.Helper()
	require.NoError(t, c.SendFrame(pkt))
	ack, err := c.ReadSendAck()
	require.NoError(t, err)
	return ack
}

func drainRecv(t *testing.T, ctx context.Context, a, b *suite.WKProtoClient, msgID int64) {
	t.Helper()
	waitRecvByID(t, ctx, b, msgID)
	_ = a
}

func waitRecvByID(t *testing.T, ctx context.Context, c *suite.WKProtoClient, wantID int64) *frame.RecvPacket {
	t.Helper()
	_ = ctx
	for {
		pkt, err := c.ReadRecv()
		require.NoError(t, err, "waiting RECV message_id=%d", wantID)
		if pkt.MessageID == wantID {
			return pkt
		}
	}
}

func syncChannelPage(t *testing.T, ctx context.Context, apiAddr, uid, channelID string, channelType uint8, start, end uint64, pullMode uint8, limit int) struct {
	More     int            `json:"more"`
	Messages []legacyMsgDTO `json:"messages"`
} {
	t.Helper()
	var resp struct {
		More     int            `json:"more"`
		Messages []legacyMsgDTO `json:"messages"`
	}
	_, err := suite.PostJSON(ctx, "http://"+apiAddr+"/channel/messagesync", map[string]any{
		"login_uid":         uid,
		"channel_id":        channelID,
		"channel_type":      channelType,
		"start_message_seq": start,
		"end_message_seq":   end,
		"pull_mode":         pullMode,
		"limit":             limit,
	}, &resp)
	require.NoError(t, err)
	return resp
}

func syncChannelAll(t *testing.T, ctx context.Context, apiAddr, uid, channelID string, channelType uint8) []legacyMsgDTO {
	t.Helper()
	page := syncChannelPage(t, ctx, apiAddr, uid, channelID, channelType, 1, 0, 1, 200)
	return page.Messages
}

func postThreadSummaries(t *testing.T, ctx context.Context, apiAddr string, body map[string]any) (threadSummariesHTTPResp, http.Header) {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+apiAddr+"/channel/thread/summaries", bytes.NewReader(raw))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	respBytes, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", string(respBytes))
	var out threadSummariesHTTPResp
	require.NoError(t, json.Unmarshal(respBytes, &out))
	return out, resp.Header
}

func assertZeroThreadConversationsAndPreview(t *testing.T, ctx context.Context, node suite.StartedNode, uid, checkGroupID string, checkGroupTail uint64) {
	t.Helper()
	if checkGroupID != "" {
		suite.RequireConversationEventuallyWithin(t, node, uid, checkGroupID, 15*time.Second, func(item suite.ConversationListItem) error {
			if item.LastMessage == nil || item.LastMessage.MessageSeq != checkGroupTail {
				return fmt.Errorf("group %s expected tail=%d got=%#v", checkGroupID, checkGroupTail, item.LastMessage)
			}
			return nil
		})
	}
	listPage, err := suite.PostConversationList(ctx, node.APIAddr(), uid, 200)
	require.NoError(t, err)
	for _, c := range listPage.Conversations {
		require.NotEqual(t, int64(frame.ChannelTypeThread), c.ChannelType, "conversation/list leaked thread %+v", c)
	}
	var legacy []struct {
		ChannelID   string `json:"channel_id"`
		ChannelType uint8  `json:"channel_type"`
	}
	_, err = suite.PostJSON(ctx, "http://"+node.APIAddr()+"/conversation/sync", map[string]any{
		"uid": uid, "version": 0, "msg_count": 20,
	}, &legacy)
	require.NoError(t, err)
	for _, c := range legacy {
		require.NotEqual(t, frame.ChannelTypeThread, c.ChannelType, "conversation/sync leaked thread %+v", c)
	}
}

func assertHTTPStatusNotOK(t *testing.T, ctx context.Context, apiAddr, path string, body any) {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+apiAddr+path, bytes.NewReader(raw))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	respBytes, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	if resp.StatusCode/100 == 2 {
		t.Fatalf("POST %s unexpectedly succeeded: status=%d body=%s", path, resp.StatusCode, string(respBytes))
	}
}

func dialAndEnableMessageUpdatesWS(t *testing.T, wsURL, uid, token string) *websocket.Conn {
	t.Helper()
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close() })

	_, pub, err := wkprotoenc.GenerateKeyPair()
	require.NoError(t, err)
	proto := codec.New()

	connectWire, err := proto.EncodeFrame(&frame.ConnectPacket{
		Version:         frame.LatestVersion,
		UID:             uid,
		Token:           token,
		DeviceID:        uid + "-ws-dev",
		DeviceFlag:      frame.WEB,
		ClientTimestamp: time.Now().UnixMilli(),
		ClientKey:       wkprotoenc.EncodePublicKey(pub),
	}, frame.LatestVersion)
	require.NoError(t, err)
	require.NoError(t, ws.WriteMessage(websocket.BinaryMessage, connectWire))

	require.NoError(t, ws.SetReadDeadline(time.Now().Add(8*time.Second)))
	msgType, data, err := ws.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.BinaryMessage, msgType)
	f, _, err := proto.DecodeFrame(data, frame.LatestVersion)
	require.NoError(t, err)
	connAck, ok := f.(*frame.ConnackPacket)
	require.True(t, ok, "expected CONNACK, got %T", f)
	require.Equal(t, frame.ReasonSuccess, connAck.ReasonCode)

	enableWire, err := proto.EncodeFrame(&frame.EventPacket{
		Id:        "mu-enable-1",
		Type:      "message_updates.enable",
		Timestamp: time.Now().UnixMilli(),
		Data:      []byte(`{"enabled":true}`),
	}, frame.LatestVersion)
	require.NoError(t, err)
	require.NoError(t, ws.WriteMessage(websocket.BinaryMessage, enableWire))

	require.NoError(t, ws.SetReadDeadline(time.Now().Add(8*time.Second)))
	for {
		msgType, data, err := ws.ReadMessage()
		require.NoError(t, err)
		if msgType != websocket.BinaryMessage {
			continue
		}
		for len(data) > 0 {
			frm, consumed, decErr := proto.DecodeFrame(data, frame.LatestVersion)
			require.NoError(t, decErr)
			if consumed == 0 {
				break
			}
			data = data[consumed:]
			if evt, ok := frm.(*frame.EventPacket); ok && evt.Type == "message_updates.ready" {
				return ws
			}
		}
	}
}

func waitMessageUpdatedHintWS(t *testing.T, ws *websocket.Conn, wantChannelID string, wantMsgID int64) {
	t.Helper()
	proto := codec.New()
	require.NoError(t, ws.SetReadDeadline(time.Now().Add(10*time.Second)))
	for {
		msgType, data, err := ws.ReadMessage()
		require.NoError(t, err)
		if msgType != websocket.BinaryMessage {
			continue
		}
		for len(data) > 0 {
			frm, consumed, decErr := proto.DecodeFrame(data, frame.LatestVersion)
			require.NoError(t, decErr)
			if consumed == 0 {
				break
			}
			data = data[consumed:]
			evt, ok := frm.(*frame.EventPacket)
			if !ok || evt.Type != "message_updated" {
				continue
			}
			var hint struct {
				ChannelID   string `json:"channel_id"`
				ChannelType uint8  `json:"channel_type"`
				MessageID   string `json:"message_id"`
			}
			require.NoError(t, json.Unmarshal(evt.Data, &hint))
			if hint.ChannelID == wantChannelID && hint.ChannelType == frame.ChannelTypeThread && hint.MessageID == strconv.FormatInt(wantMsgID, 10) {
				return
			}
		}
	}
}

var _ = errors.Is
