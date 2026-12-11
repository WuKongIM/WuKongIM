package api

import (
	"net/http"

	messageusecase "github.com/WuKongIM/WuKongIM/internal/usecase/message"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
	"github.com/gin-gonic/gin"
)

type syncChannelMessagesRequest struct {
	LoginUID         string                  `json:"login_uid"`
	ChannelID        string                  `json:"channel_id"`
	ChannelType      uint8                   `json:"channel_type"`
	StartMessageSeq  uint64                  `json:"start_message_seq"`
	EndMessageSeq    uint64                  `json:"end_message_seq"`
	Limit            int                     `json:"limit"`
	PullMode         messageusecase.PullMode `json:"pull_mode"`
	IncludeEventMeta int                     `json:"include_event_meta"`
	EventSummaryMode string                  `json:"event_summary_mode"`
}

type syncChannelMessagesResponse struct {
	StartMessageSeq uint64              `json:"start_message_seq"`
	EndMessageSeq   uint64              `json:"end_message_seq"`
	More            int                 `json:"more"`
	Messages        []legacyMessageResp `json:"messages"`
}

type syncChannelMessagesBatchRequest struct {
	LoginUID string                       `json:"login_uid"`
	Items    []syncChannelMessagesRequest `json:"items"`
}

type syncChannelMessagesBatchItemResponse struct {
	ChannelID       string              `json:"channel_id"`
	ChannelType     uint8               `json:"channel_type"`
	StartMessageSeq uint64              `json:"start_message_seq"`
	EndMessageSeq   uint64              `json:"end_message_seq"`
	More            int                 `json:"more"`
	Messages        []legacyMessageResp `json:"messages"`
	Error           string              `json:"error,omitempty"`
}

type syncChannelMessagesBatchResponse struct {
	Items []syncChannelMessagesBatchItemResponse `json:"items"`
}

func (s *Server) handleChannelMessageSync(c *gin.Context) {
	var req syncChannelMessagesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"msg": "数据格式有误！", "status": http.StatusBadRequest})
		return
	}
	if s == nil || s.messages == nil {
		writeJSONError(c, "message usecase not configured")
		return
	}
	lease, reqCtx := readpool.WithContext(c.Request.Context())
	defer lease.Release()
	result, err := s.messages.SyncChannelMessages(reqCtx, messageusecase.SyncChannelMessagesQuery{
		LoginUID:         req.LoginUID,
		ChannelID:        req.ChannelID,
		ChannelType:      req.ChannelType,
		StartMessageSeq:  req.StartMessageSeq,
		EndMessageSeq:    req.EndMessageSeq,
		Limit:            req.Limit,
		PullMode:         req.PullMode,
		IncludeEventMeta: req.IncludeEventMeta != 0,
		EventSummaryMode: req.EventSummaryMode,
	})
	if err != nil {
		if writeReadUnavailable(c, err) {
			return
		}
		writeJSONError(c, err.Error())
		return
	}
	bp := borrowConversationJSONBuf(estimateChannelMessageSyncJSONSize(result.Messages))
	encoded, encErr := appendChannelMessageSyncJSON(*bp, req.LoginUID, req.StartMessageSeq, req.EndMessageSeq, result)
	if encErr != nil {
		releaseConversationJSONBuf(bp)
		writeJSONError(c, encErr.Error())
		return
	}
	*bp = encoded
	writeConversationJSON(c, encoded)
	releaseConversationJSONBuf(bp)
}

func (s *Server) handleChannelMessageSyncBatch(c *gin.Context) {
	var req syncChannelMessagesBatchRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"msg": "数据格式有误！", "status": http.StatusBadRequest})
		return
	}
	if s == nil || s.messages == nil {
		writeJSONError(c, "message usecase not configured")
		return
	}
	query := messageusecase.SyncChannelMessagesBatchQuery{
		LoginUID: req.LoginUID,
		Items:    make([]messageusecase.SyncChannelMessagesQuery, len(req.Items)),
	}
	for index, item := range req.Items {
		query.Items[index] = messageusecase.SyncChannelMessagesQuery{
			ChannelID:        item.ChannelID,
			ChannelType:      item.ChannelType,
			StartMessageSeq:  item.StartMessageSeq,
			EndMessageSeq:    item.EndMessageSeq,
			Limit:            item.Limit,
			PullMode:         item.PullMode,
			IncludeEventMeta: item.IncludeEventMeta != 0,
			EventSummaryMode: item.EventSummaryMode,
		}
	}
	lease, reqCtx := readpool.WithContext(c.Request.Context())
	defer lease.Release()
	result, err := s.messages.SyncChannelMessagesBatch(reqCtx, query)
	if err != nil {
		writeJSONError(c, err.Error())
		return
	}
	bp := borrowConversationJSONBuf(estimateChannelMessageSyncBatchJSONSize(result))
	encoded, encErr := appendChannelMessageSyncBatchJSON(*bp, req.LoginUID, req.Items, result)
	if encErr != nil {
		releaseConversationJSONBuf(bp)
		writeJSONError(c, encErr.Error())
		return
	}
	*bp = encoded
	writeConversationJSON(c, encoded)
	releaseConversationJSONBuf(bp)
}
