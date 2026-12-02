package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	messageusecase "github.com/WuKongIM/WuKongIM/internal/usecase/message"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/gin-gonic/gin"
)

type threadSummaryUsecase interface {
	ListThreadSummaries(context.Context, messageusecase.ListThreadSummariesQuery) (messageusecase.ListThreadSummariesResult, error)
}

type channelThreadSummariesRequest struct {
	LoginUID         string   `json:"login_uid"`
	ChannelID        string   `json:"channel_id"`
	ChannelType      uint8    `json:"channel_type"`
	RootMessageIDs   []string `json:"root_message_ids"`
	IncludeLastReply int      `json:"include_last_reply"`
}

type channelThreadSummaryResponse struct {
	RootMessageID     string             `json:"root_message_id"`
	ThreadChannelID   string             `json:"thread_channel_id"`
	ThreadChannelType uint8              `json:"thread_channel_type"`
	ReplyCount        uint64             `json:"reply_count"`
	LastReplySeq      uint64             `json:"last_reply_seq"`
	LastReply         *legacyMessageResp `json:"last_reply,omitempty"`
}

type channelThreadSummariesResponse struct {
	Summaries []channelThreadSummaryResponse `json:"summaries"`
}

func (s *Server) handleChannelThreadSummaries(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 256<<10)
	var req channelThreadSummariesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeJSONError(c, "数据格式有误！")
		return
	}
	if len(req.RootMessageIDs) == 0 || len(req.RootMessageIDs) > messageusecase.MaxThreadSummaryRootIDs {
		writeJSONError(c, "invalid root_message_ids")
		return
	}
	rootIDs := make([]uint64, len(req.RootMessageIDs))
	for i, raw := range req.RootMessageIDs {
		v, ok := runtimechannelid.ParseStrictPositiveUint64(strings.TrimSpace(raw))
		if !ok {
			writeJSONError(c, "invalid root_message_id")
			return
		}
		rootIDs[i] = v
	}
	app, ok := s.messages.(threadSummaryUsecase)
	if !ok {
		writeReadUnavailable(c, messageusecase.ErrThreadSummaryUnavailable)
		return
	}
	loginUID := strings.TrimSpace(req.LoginUID)
	result, err := app.ListThreadSummaries(c.Request.Context(), messageusecase.ListThreadSummariesQuery{
		LoginUID:          loginUID,
		ParentChannelID:   req.ChannelID,
		ParentChannelType: req.ChannelType,
		RootMessageIDs:    rootIDs,
		IncludeLastReply:  req.IncludeLastReply != 0,
	})
	if err != nil {
		if writeReadUnavailable(c, err) {
			return
		}
		if errors.Is(err, messageusecase.ErrSyncMembershipRequired) || errors.Is(err, messageusecase.ErrSyncChannelDisbanded) {
			writeSendJSONError(c, http.StatusForbidden, err.Error())
			return
		}
		writeJSONError(c, err.Error())
		return
	}
	items := make([]channelThreadSummaryResponse, 0, len(result.Items))
	for _, item := range result.Items {
		var lastReply *legacyMessageResp
		if item.LastReply != nil {
			converted := newLegacyMessageResp(loginUID, *item.LastReply)
			lastReply = &converted
		}
		items = append(items, channelThreadSummaryResponse{
			RootMessageID:     strconv.FormatUint(item.RootMessageID, 10),
			ThreadChannelID:   runtimechannelid.ProjectThreadChannelForUser(loginUID, item.ThreadChannelID),
			ThreadChannelType: frame.ChannelTypeThread,
			ReplyCount:        item.ReplyCount,
			LastReplySeq:      item.LastReplySeq,
			LastReply:         lastReply,
		})
	}
	c.JSON(http.StatusOK, channelThreadSummariesResponse{Summaries: items})
}
