package api

import (
	"encoding/json"
	"errors"
	"net/http"

	messageusecase "github.com/WuKongIM/WuKongIM/internal/usecase/message"
	"github.com/gin-gonic/gin"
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
	if err := c.ShouldBindJSON(&req); err != nil {
		writeJSONError(c, "数据格式有误！")
		return
	}
	if s == nil || s.messages == nil {
		writeJSONError(c, "message usecase not configured")
		return
	}
	if req.Headers != nil {
		writeJSONError(c, "message event headers are not supported")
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
