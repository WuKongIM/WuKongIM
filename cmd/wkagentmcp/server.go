package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	pkgjsonrpc "github.com/WuKongIM/WuKongIM/pkg/protocol/jsonrpc"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	serverVersion   = "0.1.0"
	maxStreamChunks = 128
)

func boolPtr(v bool) *bool { return &v }

func annotations(readOnly bool) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		ReadOnlyHint:    readOnly,
		DestructiveHint: boolPtr(false),
		OpenWorldHint:   boolPtr(true),
	}
}

// NewMCPServer constructs the WuKongIM AgentGroup MCP server wired to the agent WS session and Product API.
func NewMCPServer(cfg Config, api *ProductAPIClient, ws *WSAgentSession, onInitialized func()) *mcp.Server {
	instructions := fmt.Sprintf(
		"WuKongIM Multi-Agent Bridge for agent UID %q. Use agent_group_send for normal messages (channel_type=12 or threads via thread_root_message_id), agent_group_wait_messages to receive live Selective Wakeup deliveries and stream.finish handoffs, agent_group_stream_reply for streaming handoffs, and agent_group_sync_messages / agent_group_list_members / agent_group_thread_summaries for durable state.",
		cfg.UID,
	)
	opts := &mcp.ServerOptions{
		Instructions: instructions,
	}
	if onInitialized != nil {
		opts.InitializedHandler = func(context.Context, *mcp.InitializedRequest) {
			onInitialized()
		}
	}
	if cfg.EnableClaudeChannel {
		opts.Instructions += " Live Selective Wakeup deliveries and stream.finish handoffs are also pushed automatically as <channel> events containing channel_id, from_uid, message_id, trace_id, and optional parent_channel_id / thread_root_message_id metadata; reply with agent_group_send or agent_group_stream_reply preserving trace_id and causation_msg_id, and stop automatic handoffs if reason_code=31."
		opts.Capabilities = &mcp.ServerCapabilities{
			Logging: &mcp.LoggingCapabilities{},
			Experimental: map[string]any{
				"claude/channel": map[string]any{},
			},
		}
	}
	server := mcp.NewServer(&mcp.Implementation{
		Name:    "wkagentmcp",
		Version: serverVersion,
	}, opts)

	registerMessagingTools(server, cfg, api, ws)
	if cfg.EnableAdminTools {
		registerAdminTools(server, api)
	}
	return server
}

type sendMessageInput struct {
	ChannelID          string   `json:"channel_id" jsonschema:"Target AgentGroup (channel_type=12) ID, or full Thread ID (t1/12/...) when replying directly to a thread."`
	ThreadRootMsgID    string   `json:"thread_root_message_id,omitempty" jsonschema:"Optional positive decimal root message ID inside channel_id to reply in derived Thread (t1/12/...)."`
	Text               string   `json:"text,omitempty" jsonschema:"Plain text content encoded as {\"type\":1,\"content\":text}. Omit when providing payload_json."`
	PayloadJSON        string   `json:"payload_json,omitempty" jsonschema:"Optional raw JSON object payload (overrides text when provided)."`
	ClientMsgNo        string   `json:"client_msg_no,omitempty" jsonschema:"Optional idempotency key (auto-generated UUID when omitted)."`
	WakeUIDs           []string `json:"wake_uids,omitempty" jsonschema:"Optional targeted member UIDs to wake (<=64)."`
	WakeAll            bool     `json:"wake_all,omitempty" jsonschema:"Request waking all eligible members (rejected for client-gateway agent senders)."`
	TraceID            string   `json:"trace_id,omitempty" jsonschema:"Optional distributed trace identifier (<=128 bytes)."`
	CausationMessageID string   `json:"causation_msg_id,omitempty" jsonschema:"Optional positive decimal causation message ID."`
	HopDepth           uint16   `json:"hop_depth,omitempty" jsonschema:"Optional caller-reported hop depth (0..64); server enforces authoritative chain counters."`
}

type sendMessageOutput struct {
	ChannelID   string `json:"channel_id"`
	ChannelType uint8  `json:"channel_type"`
	ClientMsgNo string `json:"client_msg_no"`
	MessageID   string `json:"message_id,omitempty"`
	MessageSeq  uint64 `json:"message_seq,omitempty"`
	ReasonCode  int    `json:"reason_code"`
	ReasonText  string `json:"reason_text"`
	Accepted    bool   `json:"accepted"`
}

type waitMessagesInput struct {
	ChannelID string `json:"channel_id,omitempty" jsonschema:"Optional exact channel_id or thread ID filter."`
	Limit     int    `json:"limit,omitempty" jsonschema:"Max items to return (default 20, max 100)."`
	TimeoutMS *int   `json:"timeout_ms,omitempty" jsonschema:"Long-poll wait timeout in milliseconds when inbox is empty (default 5000, max 30000; 0 drains immediately)."`
}

type waitMessagesOutput struct {
	UID          string      `json:"uid"`
	Items        []InboxItem `json:"items"`
	DroppedCount uint64      `json:"dropped_count"`
}

type syncMessagesInput struct {
	ChannelID          string `json:"channel_id" jsonschema:"AgentGroup (12) channel_id, or full Thread ID (t1/12/...)."`
	ThreadRootMsgID    string `json:"thread_root_message_id,omitempty" jsonschema:"Optional positive decimal root message ID inside channel_id to sync its Thread (13)."`
	StartMessageSeq    uint64 `json:"start_message_seq,omitempty" jsonschema:"Starting message sequence (0 for earliest/latest depending on pull_mode)."`
	EndMessageSeq      uint64 `json:"end_message_seq,omitempty" jsonschema:"Ending message sequence (0 for unbounded)."`
	Limit              int    `json:"limit,omitempty" jsonschema:"Page size (default 50, max 200)."`
	PullMode           int    `json:"pull_mode,omitempty" jsonschema:"Pull direction: 0 for down (older), 1 for up (newer)."`
	IncludeEventStates bool   `json:"include_event_states,omitempty" jsonschema:"Include full stream event summaries when true."`
}

type syncedMessageView struct {
	MessageID    string         `json:"message_id"`
	MessageSeq   uint64         `json:"message_seq"`
	ClientMsgNo  string         `json:"client_msg_no,omitempty"`
	FromUID      string         `json:"from_uid"`
	Timestamp    int64          `json:"timestamp"`
	Text         string         `json:"text,omitempty"`
	Payload      any            `json:"payload,omitempty"`
	AgentRouting map[string]any `json:"agent_routing,omitempty"`
	EventMeta    map[string]any `json:"event_meta,omitempty"`
}

type syncMessagesOutput struct {
	ChannelID   string              `json:"channel_id"`
	ChannelType uint8               `json:"channel_type"`
	More        int                 `json:"more"`
	Messages    []syncedMessageView `json:"messages"`
}

type listMembersInput struct {
	ChannelID string `json:"channel_id" jsonschema:"AgentGroup (12) channel ID."`
	AfterUID  string `json:"after_uid,omitempty" jsonschema:"Optional UID cursor for pagination."`
	Limit     int    `json:"limit,omitempty" jsonschema:"Max members per page (default 100, max 256)."`
}

type threadSummariesInput struct {
	ChannelID        string   `json:"channel_id" jsonschema:"Parent AgentGroup (12) channel ID."`
	RootMessageIDs   []string `json:"root_message_ids" jsonschema:"Decimal root message IDs to summarize."`
	IncludeLastReply bool     `json:"include_last_reply,omitempty" jsonschema:"Include the latest reply preview for each thread when true."`
}

type streamReplyInput struct {
	ChannelID          string   `json:"channel_id" jsonschema:"Target AgentGroup (12) channel ID."`
	ThreadRootMsgID    string   `json:"thread_root_message_id,omitempty" jsonschema:"Optional positive decimal root message ID for a Thread (t1/12/...) stream reply."`
	Chunks             []string `json:"chunks" jsonschema:"Ordered text chunks emitted as stream.delta events before stream.finish."`
	ClientMsgNo        string   `json:"client_msg_no,omitempty" jsonschema:"Optional stream base client_msg_no (auto-generated UUID when omitted)."`
	WakeUIDs           []string `json:"wake_uids,omitempty" jsonschema:"Optional targeted member UIDs woken atomically on stream.finish (<=64)."`
	WakeAll            bool     `json:"wake_all,omitempty" jsonschema:"Optional wake_all flag on stream.finish."`
	TraceID            string   `json:"trace_id,omitempty" jsonschema:"Optional trace_id persisted on the stream base message."`
	CausationMessageID string   `json:"causation_msg_id,omitempty" jsonschema:"Optional causation_msg_id persisted on the stream base message."`
}

type streamReplyOutput struct {
	ChannelID       string `json:"channel_id"`
	ChannelType     uint8  `json:"channel_type"`
	ThreadChannelID string `json:"thread_channel_id,omitempty"`
	ClientMsgNo     string `json:"client_msg_no"`
	MessageID       string `json:"message_id"`
	MessageSeq      uint64 `json:"message_seq"`
	ChunksSent      int    `json:"chunks_sent"`
	FinishEventID   string `json:"finish_event_id"`
}

type appendEventInput struct {
	ChannelID   string   `json:"channel_id" jsonschema:"Target AgentGroup (12) or Thread (t1/12/...) channel ID."`
	ChannelType uint8    `json:"channel_type,omitempty" jsonschema:"Channel type (defaults to 12, or 13 if channel_id starts with t1/)."`
	ClientMsgNo string   `json:"client_msg_no" jsonschema:"Stream base message client_msg_no."`
	EventID     string   `json:"event_id,omitempty" jsonschema:"Idempotency key for this event (auto-generated UUID when omitted)."`
	EventType   string   `json:"event_type" jsonschema:"Event type: stream.open, stream.delta, stream.snapshot, stream.close, stream.finish, stream.error, or stream.cancel."`
	PayloadJSON string   `json:"payload_json,omitempty" jsonschema:"JSON object payload for the event (default {})."`
	WakeUIDs    []string `json:"wake_uids,omitempty" jsonschema:"Only valid on stream.finish in AgentGroup/Thread: targeted UIDs to wake."`
	WakeAll     bool     `json:"wake_all,omitempty" jsonschema:"Only valid on stream.finish in AgentGroup/Thread: wake all eligible members."`
}

type listConversationsInput struct {
	Cursor string `json:"cursor,omitempty" jsonschema:"Optional opaque next_cursor from the previous page."`
	Limit  int    `json:"limit,omitempty" jsonschema:"Max conversations to return (default 50, max 200)."`
}

func resolveAgentChannelTarget(channelID, threadRootMsgID string) (string, uint8, error) {
	cid := strings.TrimSpace(channelID)
	if cid == "" {
		return "", 0, errors.New("channel_id is required")
	}
	if strings.HasPrefix(cid, "t1/") {
		if strings.TrimSpace(threadRootMsgID) != "" {
			return "", 0, errors.New("cannot supply thread_root_message_id when channel_id is already a thread ID")
		}
		parsed, err := channelid.DecodeThreadChannel(cid)
		if err != nil {
			return "", 0, fmt.Errorf("invalid thread channel_id: %w", err)
		}
		if parsed.ParentChannelType != frame.ChannelTypeAgentGroup {
			return "", 0, fmt.Errorf("thread parent channel_type=%d is not AgentGroup (12)", parsed.ParentChannelType)
		}
		return cid, frame.ChannelTypeThread, nil
	}
	if root := strings.TrimSpace(threadRootMsgID); root != "" {
		rootID, ok := channelid.ParseStrictPositiveUint64(root)
		if !ok {
			return "", 0, errors.New("thread_root_message_id must be a positive decimal uint64")
		}
		threadID, err := channelid.EncodeThreadChannel(channelid.ThreadChannel{
			ParentChannelID:   cid,
			ParentChannelType: frame.ChannelTypeAgentGroup,
			RootMessageID:     rootID,
		})
		if err != nil {
			return "", 0, err
		}
		return threadID, frame.ChannelTypeThread, nil
	}
	return cid, frame.ChannelTypeAgentGroup, nil
}

func registerMessagingTools(server *mcp.Server, cfg Config, api *ProductAPIClient, ws *WSAgentSession) {
	ro := annotations(true)
	rw := annotations(false)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "agent_group_send",
		Description: "Send a message to an AgentGroup (channel_type=12) or derived Thread (t1/12/...) over the agent's authenticated WebSocket session with optional Selective Wakeup routing.",
		Annotations: rw,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in sendMessageInput) (*mcp.CallToolResult, sendMessageOutput, error) {
		targetID, targetType, err := resolveAgentChannelTarget(in.ChannelID, in.ThreadRootMsgID)
		if err != nil {
			return nil, sendMessageOutput{}, err
		}
		payload, err := encodeMessagePayload(in.Text, in.PayloadJSON)
		if err != nil {
			return nil, sendMessageOutput{}, err
		}
		cmn := strings.TrimSpace(in.ClientMsgNo)
		if cmn == "" {
			cmn = "mcp-" + uuid.NewString()
		}
		var routing *pkgjsonrpc.AgentRoutingParams
		if len(in.WakeUIDs) > 0 || in.WakeAll || strings.TrimSpace(in.TraceID) != "" || strings.TrimSpace(in.CausationMessageID) != "" || in.HopDepth > 0 {
			routing = &pkgjsonrpc.AgentRoutingParams{
				WakeUIDs:       in.WakeUIDs,
				WakeAll:        in.WakeAll,
				TraceID:        strings.TrimSpace(in.TraceID),
				CausationMsgID: strings.TrimSpace(in.CausationMessageID),
				HopDepth:       in.HopDepth,
			}
		}
		ack, err := ws.Send(ctx, targetID, targetType, cmn, payload, routing)
		if err != nil {
			return nil, sendMessageOutput{}, err
		}
		out := sendMessageOutput{
			ChannelID:   targetID,
			ChannelType: targetType,
			ClientMsgNo: cmn,
			MessageID:   ack.MessageID,
			MessageSeq:  ack.MessageSeq,
			ReasonCode:  ack.ReasonCode,
			ReasonText:  ack.ReasonText,
			Accepted:    ack.ReasonCode == int(frame.ReasonSuccess),
		}
		return nil, out, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "agent_group_wait_messages",
		Description: "Drain or long-poll inbound real-time WebSocket messages and stream.finish wakeup events delivered to this agent.",
		Annotations: rw,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in waitMessagesInput) (*mcp.CallToolResult, waitMessagesOutput, error) {
		timeoutMS := 5000
		if in.TimeoutMS != nil {
			timeoutMS = *in.TimeoutMS
		}
		if timeoutMS < 0 {
			timeoutMS = 0
		}
		if timeoutMS > 30000 {
			timeoutMS = 30000
		}
		items, dropped := ws.WaitInbox(ctx, strings.TrimSpace(in.ChannelID), in.Limit, time.Duration(timeoutMS)*time.Millisecond)
		if items == nil {
			items = []InboxItem{}
		}
		return nil, waitMessagesOutput{
			UID:          cfg.UID,
			Items:        items,
			DroppedCount: dropped,
		}, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "agent_group_sync_messages",
		Description: "Sync durable history messages for an AgentGroup (12) or derived Thread (t1/12/...) including decoded agent_routing and optional stream event summaries.",
		Annotations: ro,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in syncMessagesInput) (*mcp.CallToolResult, syncMessagesOutput, error) {
		targetID, targetType, err := resolveAgentChannelTarget(in.ChannelID, in.ThreadRootMsgID)
		if err != nil {
			return nil, syncMessagesOutput{}, err
		}
		limit := in.Limit
		if limit <= 0 {
			limit = 50
		}
		if limit > 200 {
			limit = 200
		}
		req := map[string]any{
			"login_uid":         cfg.UID,
			"channel_id":        targetID,
			"channel_type":      targetType,
			"start_message_seq": in.StartMessageSeq,
			"end_message_seq":   in.EndMessageSeq,
			"limit":             limit,
			"pull_mode":         in.PullMode,
		}
		if in.IncludeEventStates {
			req["include_event_meta"] = 1
			req["event_summary_mode"] = "full"
		}
		rawResp, err := api.PostJSON(ctx, "/channel/messagesync", req)
		if err != nil {
			return nil, syncMessagesOutput{}, err
		}
		out := syncMessagesOutput{
			ChannelID:   targetID,
			ChannelType: targetType,
			Messages:    []syncedMessageView{},
		}
		if more, ok := jsonInt64(rawResp["more"]); ok {
			out.More = int(more)
		}
		if list, ok := rawResp["messages"].([]any); ok {
			for _, elem := range list {
				m, ok := elem.(map[string]any)
				if !ok {
					continue
				}
				view := syncedMessageView{}
				if s := jsonDecimalString(m["message_idstr"]); s != "" {
					view.MessageID = s
				} else if s := jsonDecimalString(m["message_id"]); s != "" {
					view.MessageID = s
				}
				if n, ok := jsonUint64(m["message_seq"]); ok {
					view.MessageSeq = n
				}
				if s, ok := m["client_msg_no"].(string); ok {
					view.ClientMsgNo = s
				}
				if s, ok := m["from_uid"].(string); ok {
					view.FromUID = s
				}
				if n, ok := jsonInt64(m["timestamp"]); ok {
					view.Timestamp = n
				}
				if b64, ok := m["payload"].(string); ok {
					view.Text, view.Payload = decodeBase64Payload(b64)
				}
				if ar, ok := m["agent_routing"].(map[string]any); ok {
					view.AgentRouting = ar
				}
				if em, ok := m["event_meta"].(map[string]any); ok {
					view.EventMeta = em
				}
				out.Messages = append(out.Messages, view)
			}
		}
		return nil, out, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "agent_group_list_members",
		Description: "Inspect an AgentGroup's anti-loop policy (max_consecutive_agent_turns, max_hop_depth) and paginated orthogonal member attributes (actor_kind, wake_mode, read_only).",
		Annotations: ro,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listMembersInput) (*mcp.CallToolResult, map[string]any, error) {
		cid := strings.TrimSpace(in.ChannelID)
		if cid == "" {
			return nil, nil, errors.New("channel_id is required")
		}
		limit := in.Limit
		if limit <= 0 {
			limit = 100
		}
		if limit > 256 {
			limit = 256
		}
		out, err := api.GetMembers(ctx, cid, strings.TrimSpace(in.AfterUID), limit)
		return nil, out, err
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "agent_group_thread_summaries",
		Description: "Fetch reply counts and optional latest reply previews for derived Threads (t1/12/...) inside an AgentGroup.",
		Annotations: ro,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in threadSummariesInput) (*mcp.CallToolResult, map[string]any, error) {
		cid := strings.TrimSpace(in.ChannelID)
		if cid == "" || len(in.RootMessageIDs) == 0 {
			return nil, nil, errors.New("channel_id and non-empty root_message_ids are required")
		}
		req := map[string]any{
			"login_uid":        cfg.UID,
			"channel_id":       cid,
			"channel_type":     frame.ChannelTypeAgentGroup,
			"root_message_ids": in.RootMessageIDs,
		}
		if in.IncludeLastReply {
			req["include_last_reply"] = 1
		}
		out, err := api.PostJSON(ctx, "/channel/thread/summaries", req)
		return nil, out, err
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "agent_group_stream_reply",
		Description: "Send a streaming message (stream base + stream.delta chunks + stream.finish) in an AgentGroup (12) or Thread (t1/12/...) with deferred wake_uids handoff on stream.finish.",
		Annotations: rw,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in streamReplyInput) (*mcp.CallToolResult, streamReplyOutput, error) {
		targetID, targetType, err := resolveAgentChannelTarget(in.ChannelID, in.ThreadRootMsgID)
		if err != nil {
			return nil, streamReplyOutput{}, err
		}
		if len(in.Chunks) == 0 {
			return nil, streamReplyOutput{}, errors.New("chunks must contain at least one text chunk")
		}
		if len(in.Chunks) > maxStreamChunks {
			return nil, streamReplyOutput{}, fmt.Errorf("chunks count %d exceeds limit %d", len(in.Chunks), maxStreamChunks)
		}
		if in.WakeAll && !cfg.EnableAdminTools {
			return nil, streamReplyOutput{}, errors.New("wake_all on stream.finish requires --enable-admin-tools")
		}
		cmn := strings.TrimSpace(in.ClientMsgNo)
		if cmn == "" {
			cmn = "mcp-stream-" + uuid.NewString()
		}
		fullText := strings.Join(in.Chunks, "")
		basePayload, err := json.Marshal(map[string]any{"type": 1, "content": ""})
		if err != nil {
			return nil, streamReplyOutput{}, err
		}
		sendReq := map[string]any{
			"from_uid":      cfg.UID,
			"channel_id":    targetID,
			"channel_type":  targetType,
			"client_msg_no": cmn,
			"setting":       2, // stream flag bit (1<<1)
			"payload":       base64.StdEncoding.EncodeToString(basePayload),
		}
		if strings.TrimSpace(in.TraceID) != "" || strings.TrimSpace(in.CausationMessageID) != "" {
			ar := map[string]any{}
			if strings.TrimSpace(in.TraceID) != "" {
				ar["trace_id"] = strings.TrimSpace(in.TraceID)
			}
			if strings.TrimSpace(in.CausationMessageID) != "" {
				ar["causation_msg_id"] = strings.TrimSpace(in.CausationMessageID)
			}
			sendReq["agent_routing"] = ar
		}
		sendResp, err := api.PostJSON(ctx, "/message/send", sendReq)
		if err != nil {
			return nil, streamReplyOutput{}, err
		}
		if reason, ok := jsonInt64(sendResp["reason"]); ok && int(reason) != int(frame.ReasonSuccess) {
			return nil, streamReplyOutput{}, fmt.Errorf("stream base rejected with reason=%d (%s)", int(reason), frame.ReasonCode(int(reason)).String())
		}
		eventChannelID := targetID
		eventChannelType := targetType
		threadChannelID := ""
		if eventChannelType == frame.ChannelTypeThread {
			threadChannelID = eventChannelID
		}
		if thID, ok := sendResp["thread_channel_id"].(string); ok && thID != "" {
			eventChannelID = thID
			eventChannelType = frame.ChannelTypeThread
			threadChannelID = thID
		}
		msgIDStr := jsonDecimalString(sendResp["message_idstr"])
		if msgIDStr == "" {
			msgIDStr = jsonDecimalString(sendResp["message_id"])
		}
		msgSeq, _ := jsonUint64(sendResp["message_seq"])

		for i, chunk := range in.Chunks {
			deltaReq := map[string]any{
				"channel_id":    eventChannelID,
				"channel_type":  eventChannelType,
				"from_uid":      cfg.UID,
				"client_msg_no": cmn,
				"event_id":      fmt.Sprintf("%s-d-%d", cmn, i+1),
				"event_type":    "stream.delta",
				"visibility":    "public",
				"payload":       map[string]any{"kind": "text", "delta": chunk},
			}
			if _, err := api.PostJSON(ctx, "/message/event", deltaReq); err != nil {
				return nil, streamReplyOutput{}, fmt.Errorf("append stream.delta %d: %w", i+1, err)
			}
		}

		finishID := cmn + "-finish"
		finishReq := map[string]any{
			"channel_id":    eventChannelID,
			"channel_type":  eventChannelType,
			"from_uid":      cfg.UID,
			"client_msg_no": cmn,
			"event_id":      finishID,
			"event_type":    "stream.finish",
			"visibility":    "public",
			"payload":       map[string]any{"snapshot": map[string]any{"kind": "text", "text": fullText}},
		}
		if len(in.WakeUIDs) > 0 {
			finishReq["wake_uids"] = in.WakeUIDs
		}
		if in.WakeAll {
			finishReq["wake_all"] = true
		}
		if _, err := api.PostJSON(ctx, "/message/event", finishReq); err != nil {
			return nil, streamReplyOutput{}, fmt.Errorf("append stream.finish: %w", err)
		}

		return nil, streamReplyOutput{
			ChannelID:       eventChannelID,
			ChannelType:     eventChannelType,
			ThreadChannelID: threadChannelID,
			ClientMsgNo:     cmn,
			MessageID:       msgIDStr,
			MessageSeq:      msgSeq,
			ChunksSent:      len(in.Chunks),
			FinishEventID:   finishID,
		}, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "agent_group_append_event",
		Description: "Append one low-level stream lifecycle event (stream.open, stream.delta, stream.finish, stream.cancel, stream.error) to an existing stream message.",
		Annotations: rw,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in appendEventInput) (*mcp.CallToolResult, map[string]any, error) {
		cid := strings.TrimSpace(in.ChannelID)
		if cid == "" || strings.TrimSpace(in.ClientMsgNo) == "" || strings.TrimSpace(in.EventType) == "" {
			return nil, nil, errors.New("channel_id, client_msg_no, and event_type are required")
		}
		if in.WakeAll && !cfg.EnableAdminTools {
			return nil, nil, errors.New("wake_all on message events requires --enable-admin-tools")
		}
		ct := in.ChannelType
		if ct == 0 {
			if strings.HasPrefix(cid, "t1/") {
				ct = frame.ChannelTypeThread
			} else {
				ct = frame.ChannelTypeAgentGroup
			}
		}
		eid := strings.TrimSpace(in.EventID)
		if eid == "" {
			eid = "evt-" + uuid.NewString()
		}
		var payload any = map[string]any{}
		if strings.TrimSpace(in.PayloadJSON) != "" {
			if err := json.Unmarshal([]byte(in.PayloadJSON), &payload); err != nil {
				return nil, nil, fmt.Errorf("invalid payload_json: %w", err)
			}
		}
		req := map[string]any{
			"channel_id":    cid,
			"channel_type":  ct,
			"from_uid":      cfg.UID,
			"client_msg_no": strings.TrimSpace(in.ClientMsgNo),
			"event_id":      eid,
			"event_type":    strings.TrimSpace(in.EventType),
			"visibility":    "public",
			"payload":       payload,
		}
		if len(in.WakeUIDs) > 0 {
			req["wake_uids"] = in.WakeUIDs
		}
		if in.WakeAll {
			req["wake_all"] = true
		}
		out, err := api.PostJSON(ctx, "/message/event", req)
		return nil, out, err
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "agent_group_list_conversations",
		Description: "List paginated conversations for the current UID via POST /conversation/list.",
		Annotations: ro,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listConversationsInput) (*mcp.CallToolResult, map[string]any, error) {
		limit := in.Limit
		if limit <= 0 {
			limit = 50
		}
		if limit > 200 {
			limit = 200
		}
		req := map[string]any{
			"uid":   cfg.UID,
			"limit": limit,
		}
		if cursor := strings.TrimSpace(in.Cursor); cursor != "" {
			req["cursor"] = cursor
		}
		out, err := api.PostJSON(ctx, "/conversation/list", req)
		return nil, out, err
	})
}

type memberSpecInput struct {
	UID       string `json:"uid" jsonschema:"Member UID."`
	Role      string `json:"role,omitempty" jsonschema:"Preset alias: human, coordinator, agent, or observer."`
	ActorKind string `json:"actor_kind,omitempty" jsonschema:"Explicit actor kind: human or agent (immutable in-place)."`
	WakeMode  string `json:"wake_mode,omitempty" jsonschema:"Explicit wake mode: always or targeted."`
	ReadOnly  *bool  `json:"read_only,omitempty" jsonschema:"Explicit read-only send restriction."`
}

type createAgentGroupInput struct {
	ChannelID                string            `json:"channel_id" jsonschema:"Unique AgentGroup channel ID."`
	Reset                    bool              `json:"reset,omitempty" jsonschema:"Replace existing member roster when true."`
	MaxConsecutiveAgentTurns uint16            `json:"max_consecutive_agent_turns,omitempty" jsonschema:"Anti-loop max consecutive agent turns (1..64, default 16)."`
	MaxHopDepth              uint16            `json:"max_hop_depth,omitempty" jsonschema:"Anti-loop max hop depth (1..64, default 16)."`
	MemberSpecs              []memberSpecInput `json:"member_specs" jsonschema:"Initial or replacement member specifications (<=1024)."`
}

type addMembersInput struct {
	ChannelID   string            `json:"channel_id" jsonschema:"Target AgentGroup (12) channel ID."`
	MemberSpecs []memberSpecInput `json:"member_specs" jsonschema:"Members to add with preset roles or orthogonal attributes."`
}

type removeMembersInput struct {
	ChannelID   string   `json:"channel_id" jsonschema:"Target AgentGroup (12) channel ID."`
	Subscribers []string `json:"subscribers" jsonschema:"Member UIDs to remove."`
}

type memberAttrPatch struct {
	UID      string `json:"uid" jsonschema:"Existing member UID."`
	WakeMode string `json:"wake_mode,omitempty" jsonschema:"Optional new wake_mode: always or targeted."`
	ReadOnly *bool  `json:"read_only,omitempty" jsonschema:"Optional new read_only flag."`
}

type updateMemberAttrsInput struct {
	ChannelID string            `json:"channel_id" jsonschema:"Target AgentGroup (12) channel ID."`
	Updates   []memberAttrPatch `json:"updates" jsonschema:"Per-member attribute patches (<=200)."`
}

func registerAdminTools(server *mcp.Server, api *ProductAPIClient) {
	rw := annotations(false)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "agent_group_create",
		Description: "[Admin] Create or update an AgentGroup (channel_type=12) with anti-loop policy and orthogonal member specs.",
		Annotations: rw,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in createAgentGroupInput) (*mcp.CallToolResult, map[string]any, error) {
		cid := strings.TrimSpace(in.ChannelID)
		if cid == "" {
			return nil, nil, errors.New("channel_id is required")
		}
		req := map[string]any{
			"channel_id":   cid,
			"channel_type": frame.ChannelTypeAgentGroup,
			"member_specs": in.MemberSpecs,
		}
		if in.Reset {
			req["reset"] = 1
		}
		if in.MaxConsecutiveAgentTurns > 0 || in.MaxHopDepth > 0 {
			pol := map[string]any{}
			if in.MaxConsecutiveAgentTurns > 0 {
				pol["max_consecutive_agent_turns"] = in.MaxConsecutiveAgentTurns
			}
			if in.MaxHopDepth > 0 {
				pol["max_hop_depth"] = in.MaxHopDepth
			}
			req["agent_group_policy"] = pol
		}
		out, err := api.PostJSON(ctx, "/channel", req)
		return nil, out, err
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "agent_group_add_members",
		Description: "[Admin] Add members with preset roles or orthogonal attributes to an AgentGroup (12).",
		Annotations: rw,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in addMembersInput) (*mcp.CallToolResult, map[string]any, error) {
		if strings.TrimSpace(in.ChannelID) == "" || len(in.MemberSpecs) == 0 {
			return nil, nil, errors.New("channel_id and non-empty member_specs are required")
		}
		out, err := api.PostJSON(ctx, "/channel/subscriber_add", map[string]any{
			"channel_id":   strings.TrimSpace(in.ChannelID),
			"channel_type": frame.ChannelTypeAgentGroup,
			"member_specs": in.MemberSpecs,
		})
		return nil, out, err
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "agent_group_remove_members",
		Description: "[Admin] Remove member UIDs from an AgentGroup (12).",
		Annotations: rw,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in removeMembersInput) (*mcp.CallToolResult, map[string]any, error) {
		if strings.TrimSpace(in.ChannelID) == "" || len(in.Subscribers) == 0 {
			return nil, nil, errors.New("channel_id and non-empty subscribers are required")
		}
		out, err := api.PostJSON(ctx, "/channel/subscriber_remove", map[string]any{
			"channel_id":   strings.TrimSpace(in.ChannelID),
			"channel_type": frame.ChannelTypeAgentGroup,
			"subscribers":  in.Subscribers,
		})
		return nil, out, err
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "agent_group_update_member_attributes",
		Description: "[Admin] Atomically update wake_mode and/or read_only on existing AgentGroup (12) members.",
		Annotations: rw,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in updateMemberAttrsInput) (*mcp.CallToolResult, map[string]any, error) {
		if strings.TrimSpace(in.ChannelID) == "" || len(in.Updates) == 0 {
			return nil, nil, errors.New("channel_id and non-empty updates are required")
		}
		out, err := api.PostJSON(ctx, "/channel/member_attributes", map[string]any{
			"channel_id":   strings.TrimSpace(in.ChannelID),
			"channel_type": frame.ChannelTypeAgentGroup,
			"updates":      in.Updates,
		})
		return nil, out, err
	})
}
