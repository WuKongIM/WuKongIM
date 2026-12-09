package manager

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	managementusecase "github.com/WuKongIM/WuKongIM/internal/usecase/management"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/gin-gonic/gin"
)

const (
	defaultMessageLimit = 50
	maxMessageLimit     = 200
)

// MessageListResponse is the manager message page body.
type MessageListResponse struct {
	// Items contains the ordered message page items.
	Items []MessageDTO `json:"items"`
	// HasMore reports whether another page exists.
	HasMore bool `json:"has_more"`
	// NextCursor is the opaque cursor for the next page when HasMore is true.
	NextCursor string `json:"next_cursor,omitempty"`
}

// AgentRoutingDTO is the manager-facing AgentGroup routing metadata persisted on a message.
type AgentRoutingDTO struct {
	// WakeUIDs lists targeted recipient UIDs woken by this message.
	WakeUIDs []string `json:"wake_uids,omitempty"`
	// WakeAll reports whether this message requested broadcast wakeup across eligible members.
	WakeAll bool `json:"wake_all,omitempty"`
	// TraceID correlates a multi-agent relay chain across turns.
	TraceID string `json:"trace_id,omitempty"`
	// CausationMsgID points to the triggering message ID encoded as a decimal string.
	CausationMsgID uint64 `json:"causation_msg_id,string,omitempty"`
	// HopDepth is the server-authoritative relay hop depth recorded on the message.
	HopDepth uint16 `json:"hop_depth,omitempty"`
}

// MessageDTO is the manager-facing message response item.
type MessageDTO struct {
	// MessageID is the durable message identifier.
	MessageID uint64 `json:"message_id,string"`
	// MessageSeq is the committed channel message sequence number.
	MessageSeq uint64 `json:"message_seq"`
	// ClientMsgNo is the client-provided message correlation number.
	ClientMsgNo string `json:"client_msg_no"`
	// ChannelID is the logical channel identifier.
	ChannelID string `json:"channel_id"`
	// ChannelType is the logical channel type.
	ChannelType int64 `json:"channel_type"`
	// FromUID is the sender UID recorded on the message.
	FromUID string `json:"from_uid"`
	// Timestamp is the server-side message timestamp in Unix seconds.
	Timestamp int64 `json:"timestamp"`
	// Payload is the raw message payload bytes encoded as base64 in JSON.
	Payload []byte `json:"payload"`
	// AgentRouting carries persisted AgentGroup routing metadata when present.
	AgentRouting *AgentRoutingDTO `json:"agent_routing,omitempty"`
}

// AdvanceMessageRetentionRequestDTO is the manager message retention request body.
type AdvanceMessageRetentionRequestDTO struct {
	// ChannelID identifies the channel whose history prefix should be retained.
	ChannelID string `json:"channel_id"`
	// ChannelType identifies the channel namespace for ChannelID.
	ChannelType int64 `json:"channel_type"`
	// ThroughSeq is the requested highest unavailable message sequence.
	ThroughSeq uint64 `json:"through_seq"`
	// DryRun reports the calculated outcome without mutating metadata or runtime state.
	DryRun bool `json:"dry_run"`
}

// AdvanceMessageRetentionResponseDTO is the manager message retention response body.
type AdvanceMessageRetentionResponseDTO struct {
	// ChannelID identifies the channel whose history prefix was evaluated.
	ChannelID string `json:"channel_id"`
	// ChannelType identifies the channel namespace for ChannelID.
	ChannelType int64 `json:"channel_type"`
	// RequestedThroughSeq is the operator-requested highest unavailable sequence.
	RequestedThroughSeq uint64 `json:"requested_through_seq"`
	// AdvancedThroughSeq is the safe boundary that was or would be advanced.
	AdvancedThroughSeq uint64 `json:"advanced_through_seq"`
	// MinAvailableSeq is the first sequence visible after the resulting boundary.
	MinAvailableSeq uint64 `json:"min_available_seq"`
	// Status is the manager-visible retention request outcome.
	Status managementusecase.MessageRetentionStatus `json:"status"`
	// BlockedReason explains why status is blocked.
	BlockedReason managementusecase.MessageRetentionBlockedReason `json:"blocked_reason,omitempty"`
}

func (s *Server) handleMessages(c *gin.Context) {
	if s.management == nil {
		jsonError(c, http.StatusServiceUnavailable, "service_unavailable", "management not configured")
		return
	}
	channelID := strings.TrimSpace(c.Query("channel_id"))
	var channelType int64
	var err error
	if channelID != "" {
		channelType, err = parseMessageChannelType(c.Query("channel_type"))
		if err != nil {
			jsonError(c, http.StatusBadRequest, "bad_request", "invalid channel_type")
			return
		}
	} else if c.Query("channel_type") != "" || c.Query("message_id") != "" || c.Query("client_msg_no") != "" {
		jsonError(c, http.StatusBadRequest, "bad_request", "channel_id is required for message filters")
		return
	}
	limit, err := parseMessageLimit(c.Query("limit"))
	if err != nil {
		jsonError(c, http.StatusBadRequest, "bad_request", "invalid limit")
		return
	}
	cursor, err := decodeMessageCursor(c.Query("cursor"))
	if err != nil {
		jsonError(c, http.StatusBadRequest, "bad_request", "invalid cursor")
		return
	}
	messageID, err := parseMessageID(c.Query("message_id"))
	if err != nil {
		jsonError(c, http.StatusBadRequest, "bad_request", "invalid message_id")
		return
	}
	page, err := s.management.ListMessages(c.Request.Context(), managementusecase.ListMessagesRequest{
		ChannelID: channelID, ChannelType: channelType, Limit: limit,
		Cursor: cursor, MessageID: messageID, ClientMsgNo: c.Query("client_msg_no"),
	})
	if err != nil {
		writeMessageError(c, err, "invalid message query")
		return
	}
	nextCursor, err := encodeMessageCursor(page.NextCursor)
	if err != nil {
		jsonError(c, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	c.JSON(http.StatusOK, MessageListResponse{Items: messageDTOs(page.Items), HasMore: page.HasMore, NextCursor: nextCursor})
}

func (s *Server) handleAdvanceMessageRetention(c *gin.Context) {
	if s.management == nil {
		jsonError(c, http.StatusServiceUnavailable, "service_unavailable", "management not configured")
		return
	}
	var body AdvanceMessageRetentionRequestDTO
	if err := c.ShouldBindJSON(&body); err != nil {
		jsonError(c, http.StatusBadRequest, "bad_request", "invalid message retention request")
		return
	}
	if body.ChannelID == "" || body.ChannelType <= 0 || body.ChannelType > 255 || body.ThroughSeq == 0 {
		jsonError(c, http.StatusBadRequest, "bad_request", "invalid message retention request")
		return
	}
	resp, err := s.management.AdvanceMessageRetention(c.Request.Context(), managementusecase.AdvanceMessageRetentionRequest{
		ChannelID: body.ChannelID, ChannelType: body.ChannelType, ThroughSeq: body.ThroughSeq, DryRun: body.DryRun,
	})
	if err != nil {
		writeMessageError(c, err, "invalid message retention request")
		return
	}
	c.JSON(http.StatusOK, advanceMessageRetentionDTO(resp))
}

func parseMessageChannelType(raw string) (int64, error) {
	if raw == "" {
		return 0, strconv.ErrSyntax
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value <= 0 || value > 255 {
		return 0, strconv.ErrSyntax
	}
	return value, nil
}

func parseMessageLimit(raw string) (int, error) {
	if raw == "" {
		return defaultMessageLimit, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 || value > maxMessageLimit {
		return 0, strconv.ErrSyntax
	}
	return value, nil
}

func parseMessageID(raw string) (uint64, error) {
	if raw == "" {
		return 0, nil
	}
	value, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || value == 0 {
		return 0, strconv.ErrSyntax
	}
	return value, nil
}

func writeMessageError(c *gin.Context, err error, badRequestMessage string) {
	switch {
	case errors.Is(err, metadb.ErrInvalidArgument):
		jsonError(c, http.StatusBadRequest, "bad_request", badRequestMessage)
	case errors.Is(err, metadb.ErrNotFound), errors.Is(err, channelappend.ErrChannelNotFound):
		jsonError(c, http.StatusNotFound, "not_found", "channel not found")
	case errors.Is(err, managementusecase.ErrMessageRetentionUnavailable):
		jsonError(c, http.StatusServiceUnavailable, "service_unavailable", "message retention unavailable")
	case errors.Is(err, managementusecase.ErrLatestMessagesBackpressured):
		c.Header("Retry-After", "2")
		jsonError(c, http.StatusServiceUnavailable, "latest_messages_backpressured", "latest message scan is temporarily backpressured; retry later")
	case errors.Is(err, managementusecase.ErrLatestMessagesUnavailable):
		jsonError(c, http.StatusServiceUnavailable, "service_unavailable", "latest messages unavailable")
	case errors.Is(err, channelappend.ErrNotLeader), errors.Is(err, channelappend.ErrStaleRoute), errors.Is(err, channelappend.ErrRouteNotReady):
		jsonError(c, http.StatusServiceUnavailable, "service_unavailable", "channel leader unavailable")
	default:
		jsonError(c, http.StatusInternalServerError, "internal_error", err.Error())
	}
}

func advanceMessageRetentionDTO(resp managementusecase.AdvanceMessageRetentionResponse) AdvanceMessageRetentionResponseDTO {
	return AdvanceMessageRetentionResponseDTO{
		ChannelID:           resp.ChannelID,
		ChannelType:         resp.ChannelType,
		RequestedThroughSeq: resp.RequestedThroughSeq,
		AdvancedThroughSeq:  resp.AdvancedThroughSeq,
		MinAvailableSeq:     resp.MinAvailableSeq,
		Status:              resp.Status,
		BlockedReason:       resp.BlockedReason,
	}
}

func messageDTOs(items []managementusecase.Message) []MessageDTO {
	out := make([]MessageDTO, 0, len(items))
	for _, item := range items {
		dto := MessageDTO{
			MessageID:   item.MessageID,
			MessageSeq:  item.MessageSeq,
			ClientMsgNo: item.ClientMsgNo,
			ChannelID:   item.ChannelID,
			ChannelType: item.ChannelType,
			FromUID:     item.FromUID,
			Timestamp:   item.Timestamp,
			Payload:     append([]byte(nil), item.Payload...),
		}
		if item.AgentRouting != nil {
			dto.AgentRouting = &AgentRoutingDTO{
				WakeUIDs:       append([]string(nil), item.AgentRouting.WakeUIDs...),
				WakeAll:        item.AgentRouting.WakeAll,
				TraceID:        item.AgentRouting.TraceID,
				CausationMsgID: item.AgentRouting.CausationMsgID,
				HopDepth:       item.AgentRouting.HopDepth,
			}
		}
		out = append(out, dto)
	}
	return out
}
