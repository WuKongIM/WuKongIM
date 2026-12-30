package api

import (
	"encoding/base64"
	"net/http"
	"strings"

	"github.com/WuKongIM/WuKongIM/internal/observability/diagnostics/tracectx"
	messageusecase "github.com/WuKongIM/WuKongIM/internal/usecase/message"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type agentRoutingRequest struct {
	WakeUIDs       []string `json:"wake_uids,omitempty"`
	WakeAll        bool     `json:"wake_all,omitempty"`
	TraceID        string   `json:"trace_id,omitempty"`
	CausationMsgID string   `json:"causation_msg_id,omitempty"`
	HopDepth       uint16   `json:"hop_depth,omitempty"`
}

type sendMessageRequest struct {
	FromUID             string                   `json:"from_uid"`
	LegacyFromUID       string                   `json:"sender_uid"`
	DeviceID            string                   `json:"device_id"`
	ChannelID           string                   `json:"channel_id"`
	ChannelType         uint8                    `json:"channel_type"`
	ThreadRootMessageID string                   `json:"thread_root_message_id,omitempty"`
	ClientMsgNo         string                   `json:"client_msg_no"`
	Setting             uint8                    `json:"setting"`
	Topic               string                   `json:"topic"`
	Expire              uint32                   `json:"expire"`
	Payload             string                   `json:"payload"`
	Subscribers         []string                 `json:"subscribers"`
	Header              sendMessageHeaderRequest `json:"header"`
	NoPersist           int                      `json:"no_persist"`
	SyncOnce            int                      `json:"sync_once"`
	AgentRouting        *agentRoutingRequest     `json:"agent_routing,omitempty"`
}

type sendMessageHeaderRequest struct {
	// RedDot preserves the protocol unread-badge flag when non-zero.
	RedDot int `json:"red_dot"`
	// NoPersist marks the send as non-durable when non-zero.
	NoPersist int `json:"no_persist"`
	// SyncOnce marks the send as a one-shot command-channel message when non-zero.
	SyncOnce int `json:"sync_once"`
}

type sendMessageResponse struct {
	// ClientMsgNo is the caller-provided or generated identifier stored with the message.
	ClientMsgNo       string `json:"client_msg_no"`
	MessageID         int64  `json:"message_id"`
	MessageSeq        uint64 `json:"message_seq"`
	Reason            uint8  `json:"reason"`
	ThreadChannelID   string `json:"thread_channel_id,omitempty"`
	ThreadChannelType uint8  `json:"thread_channel_type,omitempty"`
}

func (s *Server) registerMessageRoutes() {
	if s == nil || s.engine == nil {
		return
	}
	s.engine.POST("/messages", s.handleMessageLookup)
	s.engine.POST("/message/send", s.handleSendMessage)
	s.engine.POST("/message/update", s.handleMessageUpdate)
	s.engine.POST("/channel/messageupdates", s.handleChannelMessageUpdates)
	s.engine.POST("/message/event", s.handleMessageEventAppend)
	s.engine.POST("/message/eventsync", s.handleMessageEventSync)
	s.engine.POST("/message/sync", s.handleMessageSync)
	s.engine.POST("/message/syncack", s.handleMessageSyncAck)
	s.engine.POST("/message/cmd/bind", s.handleMessageCMDBind)
	s.engine.POST("/message/cmd/unbind", s.handleMessageCMDUnbind)
	s.engine.POST("/channel/messagesync", s.handleChannelMessageSync)
	s.engine.POST("/channel/messagesyncbatch", s.handleChannelMessageSyncBatch)
	s.engine.POST("/channel/thread/summaries", s.handleChannelThreadSummaries)
}

func (s *Server) handleSendMessage(c *gin.Context) {
	var req sendMessageRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		setErrorHint(c, describeJSONBindHint(err, ""))
		writeSendJSONError(c, http.StatusBadRequest, "invalid request")
		return
	}
	if req.FromUID == "" {
		req.FromUID = req.LegacyFromUID
	}
	if req.FromUID == "" {
		// Preserve the legacy HTTP contract: an omitted sender is a system send.
		req.FromUID = s.systemUID
	}
	requestScoped := len(req.Subscribers) > 0
	if req.Payload == "" {
		setErrorHint(c, "supply non-empty standard Base64-encoded bytes in payload")
		writeSendJSONError(c, http.StatusBadRequest, "invalid request")
		return
	}
	if requestScoped {
		if req.ChannelID != "" {
			setErrorHint(c, "omit channel_id when sending to explicit subscribers with sync_once=1")
			writeSendJSONError(c, http.StatusBadRequest, "invalid request")
			return
		}
	} else if req.ChannelID == "" || req.ChannelType == 0 {
		setErrorHint(c, "provide non-empty channel_id and channel_type (e.g. 1=person, 2=group, 12=agent_group)")
		writeSendJSONError(c, http.StatusBadRequest, "invalid request")
		return
	}

	payload, err := base64.StdEncoding.DecodeString(req.Payload)
	if err != nil {
		setErrorHint(c, "payload must be standard Base64-encoded bytes (e.g. Base64 of JSON payload)")
		writeSendJSONError(c, http.StatusBadRequest, "invalid payload")
		return
	}
	if s == nil || s.messages == nil {
		writeSendJSONError(c, http.StatusInternalServerError, "message usecase not configured")
		return
	}

	if strings.TrimSpace(req.ClientMsgNo) == "" {
		// Legacy HTTP sends supply a unique client key even for system messages.
		id, err := uuid.NewRandom()
		if err != nil {
			writeSendJSONError(c, http.StatusInternalServerError, "message identity unavailable")
			return
		}
		req.ClientMsgNo = formatLegacyUUIDClientMsgNo(id)
	}

	reqCtx := c.Request.Context()
	if traceID, ok := tracectx.ValidateHeaderTraceID(c.GetHeader("X-WK-Trace-ID")); ok {
		reqCtx = tracectx.WithContext(reqCtx, tracectx.Context{TraceID: traceID, Sampled: true})
	}
	reqCtx, traceCtx := tracectx.Ensure(reqCtx, nil)
	noPersist := req.Header.NoPersist != 0 || req.NoPersist != 0
	syncOnce := req.Header.SyncOnce != 0 || req.SyncOnce != 0
	channelID := req.ChannelID
	channelType := req.ChannelType
	if req.ThreadRootMessageID != "" {
		threadRootRaw := strings.TrimSpace(req.ThreadRootMessageID)
		if requestScoped || syncOnce || channelType == frame.ChannelTypeThread || (channelType != frame.ChannelTypePerson && channelType != frame.ChannelTypeGroup && channelType != frame.ChannelTypeAgentGroup) {
			setErrorHint(c, "thread_root_message_id is only valid on parent channel_type 1, 2, or 12 without sync_once or subscribers")
			writeSendJSONError(c, http.StatusBadRequest, "invalid request")
			return
		}
		rootID, ok := runtimechannelid.ParseStrictPositiveUint64(threadRootRaw)
		if !ok {
			setErrorHint(c, "thread_root_message_id must be a canonical positive decimal uint64 string")
			writeSendJSONError(c, http.StatusBadRequest, "invalid request")
			return
		}
		encoded, encErr := runtimechannelid.EncodeThreadChannel(runtimechannelid.ThreadChannel{
			ParentChannelID:   channelID,
			ParentChannelType: channelType,
			RootMessageID:     rootID,
		})
		if encErr != nil {
			setErrorHint(c, "channel_id cannot be encoded as a derived thread channel; verify parent channel_id length and characters")
			writeSendJSONError(c, http.StatusBadRequest, "invalid channel id")
			return
		}
		channelID = encoded
		channelType = frame.ChannelTypeThread
	}
	var pubMeta []byte
	if req.AgentRouting != nil {
		var causationID uint64
		if raw := strings.TrimSpace(req.AgentRouting.CausationMsgID); raw != "" {
			parsedID, ok := runtimechannelid.ParseStrictPositiveUint64(raw)
			if !ok {
				setErrorHint(c, "agent_routing.causation_msg_id must be a canonical positive decimal uint64 string")
				writeSendJSONError(c, http.StatusBadRequest, "invalid agent_routing")
				return
			}
			causationID = parsedID
		}
		encodedMeta, metaErr := publication.EncodeAgentRouting(publication.AgentRouting{
			WakeUIDs:       req.AgentRouting.WakeUIDs,
			WakeAll:        req.AgentRouting.WakeAll,
			TraceID:        req.AgentRouting.TraceID,
			CausationMsgID: causationID,
			HopDepth:       req.AgentRouting.HopDepth,
		})
		if metaErr != nil {
			setErrorHint(c, "agent_routing fields exceed bounds or contain invalid wake_uids / trace_id values")
			writeSendJSONError(c, http.StatusBadRequest, "invalid agent_routing")
			return
		}
		pubMeta = encodedMeta
	}
	cmd := messageusecase.SendCommand{
		TraceID:                traceCtx.TraceID,
		FromUID:                req.FromUID,
		DeviceID:               req.DeviceID,
		ChannelID:              channelID,
		ChannelType:            channelType,
		ClientMsgNo:            req.ClientMsgNo,
		Setting:                req.Setting,
		Topic:                  req.Topic,
		Expire:                 req.Expire,
		Payload:                payload,
		PublicationMetadata:    pubMeta,
		NoPersist:              noPersist,
		RedDot:                 req.Header.RedDot != 0,
		SyncOnce:               syncOnce,
		NormalizePersonChannel: channelType == frame.ChannelTypePerson || channelType == frame.ChannelTypeThread,
		ProtocolVersion:        frame.LatestVersion,
		EntryTrust:             messageusecase.EntryTrustTrustedHTTP,
	}
	if requestScoped {
		cmd.ChannelID = ""
		cmd.ChannelType = 0
		cmd.RequestScoped = true
		cmd.MessageScopedUIDs = append([]string(nil), req.Subscribers...)
	}

	result, err := s.messages.Send(reqCtx, cmd)
	if err != nil {
		if status, msg, ok := mapSendError(err); ok {
			if status == http.StatusBadRequest {
				setErrorHint(c, "verify channel_id, channel_type, from_uid, setting (note setting=2 requires durable send without no_persist or sync_once), and agent_routing on POST /message/send")
			}
			writeSendJSONError(c, status, msg)
			return
		}
		writeSendJSONError(c, http.StatusInternalServerError, err.Error())
		return
	}
	resp := sendMessageResponse{
		ClientMsgNo: req.ClientMsgNo,
		MessageID:   int64(result.MessageID),
		MessageSeq:  result.MessageSeq,
		Reason:      uint8(mapMessageReason(result.Reason)),
	}
	if cmd.ChannelType == frame.ChannelTypeThread && result.Reason == messageusecase.ReasonSuccess {
		canonicalID := cmd.ChannelID
		if normalized, _, normErr := runtimechannelid.NormalizeThreadChannelForUser(req.FromUID, canonicalID); normErr == nil {
			canonicalID = normalized
		}
		resp.ThreadChannelID = runtimechannelid.ProjectThreadChannelForUser(req.FromUID, canonicalID)
		resp.ThreadChannelType = frame.ChannelTypeThread
	}
	var stackBuf [256]byte
	encoded := appendSendMessageResponseJSON(stackBuf[:0], &resp)
	writeConversationJSON(c, encoded)
}

func formatLegacyUUIDClientMsgNo(id uuid.UUID) string {
	var buf [33]byte
	for i, b := range id {
		buf[i*2] = jsonHexDigits[b>>4]
		buf[i*2+1] = jsonHexDigits[b&0x0f]
	}
	buf[32] = '0'
	return string(buf[:])
}

func writeSendJSONError(c *gin.Context, status int, message string) {
	if c == nil {
		return
	}
	if message == "" {
		message = http.StatusText(status)
	}
	c.JSON(status, gin.H{"error": message})
}
