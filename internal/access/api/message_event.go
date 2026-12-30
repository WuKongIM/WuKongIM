package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"

	messageusecase "github.com/WuKongIM/WuKongIM/internal/usecase/message"
	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
)

type appendMessageEventRequest struct {
	ChannelID   string           `json:"channel_id"`
	ChannelType uint8            `json:"channel_type"`
	FromUID     string           `json:"from_uid"`
	MessageID   int64            `json:"message_id"`
	ClientMsgNo string           `json:"client_msg_no"`
	EventID     string           `json:"event_id"`
	EventType   string           `json:"event_type"`
	EventKey    string           `json:"event_key"`
	Visibility  string           `json:"visibility"`
	OccurredAt  int64            `json:"occurred_at"`
	Payload     json.RawMessage  `json:"payload"`
	Headers     *json.RawMessage `json:"headers"`
	WakeUIDs    *[]string        `json:"wake_uids,omitempty"`
	WakeAll     *bool            `json:"wake_all,omitempty"`
}

type appendMessageEventResponse struct {
	ClientMsgNo  string `json:"client_msg_no"`
	EventKey     string `json:"event_key"`
	EventID      string `json:"event_id"`
	MsgEventSeq  uint64 `json:"msg_event_seq"`
	StreamStatus string `json:"stream_status"`
	ChannelID    string `json:"channel_id"`
	ChannelType  uint8  `json:"channel_type"`
	FromUID      string `json:"from_uid"`
}

func (s *Server) handleMessageEventAppend(c *gin.Context) {
	var req appendMessageEventRequest
	if err := c.ShouldBindBodyWith(&req, binding.JSON); err != nil {
		msg, hint := describeLegacyBindError(err, "数据格式有误！", "")
		setErrorHint(c, hint)
		writeJSONError(c, msg)
		return
	}
	if s == nil || s.messages == nil {
		writeJSONError(c, "message usecase not configured")
		return
	}
	if req.Headers != nil {
		setErrorHint(c, "omit headers from POST /message/event requests")
		writeJSONError(c, "message event headers are not supported")
		return
	}
	if hasNonNullTopLevelField(c, "agent_routing") {
		setErrorHint(c, "POST /message/event reads top-level wake_uids or wake_all on stream.finish, not nested agent_routing")
		writeJSONError(c, "agent_routing is not supported on /message/event; pass top-level wake_uids or wake_all on stream.finish")
		return
	}
	var messageID uint64
	if req.MessageID > 0 {
		messageID = uint64(req.MessageID)
	}
	var wakeUIDs []string
	if req.WakeUIDs != nil {
		wakeUIDs = append([]string(nil), (*req.WakeUIDs)...)
	}
	wakeAll := req.WakeAll != nil && *req.WakeAll
	hasWakeFields := req.WakeUIDs != nil || req.WakeAll != nil
	result, err := s.messages.AppendMessageEvent(c.Request.Context(), messageusecase.MessageEventAppend{
		ChannelID:     req.ChannelID,
		ChannelType:   int64(req.ChannelType),
		FromUID:       req.FromUID,
		MessageID:     messageID,
		ClientMsgNo:   req.ClientMsgNo,
		EventID:       req.EventID,
		EventKey:      req.EventKey,
		EventType:     req.EventType,
		Visibility:    req.Visibility,
		OccurredAt:    req.OccurredAt,
		Payload:       append([]byte(nil), req.Payload...),
		WakeUIDs:      wakeUIDs,
		WakeAll:       wakeAll,
		HasWakeFields: hasWakeFields,
		EntryTrust:    messageusecase.EntryTrustTrustedHTTP,
	})
	if err != nil {
		if errors.Is(err, messageusecase.ErrMessageEventNotAllowed) {
			c.JSON(http.StatusForbidden, gin.H{"msg": err.Error(), "status": http.StatusForbidden})
			return
		}
		if errors.Is(err, messageusecase.ErrStreamBaseRequired) {
			setErrorHint(c, "commit a durable base message via POST /message/send with setting=2 and matching channel_id, channel_type, from_uid, and client_msg_no before calling POST /message/event")
		} else if errors.Is(err, messageusecase.ErrChannelNotFound) {
			setErrorHint(c, "create non-person channels via POST /channel and commit a durable base message via POST /message/send (with setting=2 for AI streaming) before calling POST /message/event")
		}
		writeJSONError(c, err.Error())
		return
	}
	fromUID := result.FromUID
	if fromUID == "" {
		fromUID = req.FromUID
	}
	c.JSON(http.StatusOK, gin.H{
		"status": http.StatusOK,
		"data": appendMessageEventResponse{
			ClientMsgNo:  result.ClientMsgNo,
			EventKey:     result.EventKey,
			EventID:      result.EventID,
			MsgEventSeq:  result.MsgEventSeq,
			StreamStatus: result.Status,
			ChannelID:    req.ChannelID,
			ChannelType:  req.ChannelType,
			FromUID:      fromUID,
		},
	})
}

func hasNonNullTopLevelField(c *gin.Context, field string) bool {
	if c == nil {
		return false
	}
	raw, ok := c.Get(gin.BodyBytesKey)
	if !ok {
		return false
	}
	bodyBytes, ok := raw.([]byte)
	if !ok || !bytes.Contains(bodyBytes, []byte(field)) {
		return false
	}
	var topLevel map[string]json.RawMessage
	if err := json.Unmarshal(bodyBytes, &topLevel); err != nil {
		return false
	}
	val, exists := topLevel[field]
	if !exists {
		return false
	}
	trimmed := bytes.TrimSpace(val)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}
