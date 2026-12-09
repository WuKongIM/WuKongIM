package api

import (
	"context"
	"errors"
	"net/http"

	messageusecase "github.com/WuKongIM/WuKongIM/internal/usecase/message"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

func mapSendError(err error) (int, string, bool) {
	switch {
	case errors.Is(err, messageusecase.ErrChannelNotFound):
		return http.StatusNotFound, "channel not found", true
	case errors.Is(err, messageusecase.ErrNotLeader), errors.Is(err, messageusecase.ErrStaleRoute), errors.Is(err, messageusecase.ErrRouteNotReady):
		return http.StatusServiceUnavailable, "retry required", true
	case errors.Is(err, runtimechannelid.ErrInvalidPersonChannel), errors.Is(err, runtimechannelid.ErrInvalidAgentChannel), errors.Is(err, runtimechannelid.ErrInvalidThreadChannel):
		return http.StatusBadRequest, "invalid channel id", true
	case errors.Is(err, messageusecase.ErrInvalidCommand):
		return http.StatusBadRequest, "invalid request", true
	case errors.Is(err, messageusecase.ErrRequestSubscribersRequireSyncOnce):
		return http.StatusBadRequest, "request subscribers require sync_once", true
	case errors.Is(err, messageusecase.ErrRequestSubscribersConflictChannel):
		return http.StatusBadRequest, "request subscribers cannot include channel_id", true
	case errors.Is(err, messageusecase.ErrRequestSubscribersRequired):
		return http.StatusBadRequest, "request subscribers required", true
	case errors.Is(err, context.Canceled):
		return http.StatusRequestTimeout, "request canceled", true
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusRequestTimeout, "request timeout", true
	default:
		return 0, "", false
	}
}

func mapMessageReason(reason messageusecase.Reason) frame.ReasonCode {
	// Business rejection codes occupy the same reserved range on every entry.
	if messageusecase.IsBusinessReasonCode(uint32(reason)) {
		return frame.ReasonCode(reason)
	}
	switch reason {
	case messageusecase.ReasonSuccess:
		return frame.ReasonSuccess
	case messageusecase.ReasonAuthFail:
		return frame.ReasonAuthFail
	case messageusecase.ReasonChannelNotExist:
		return frame.ReasonChannelNotExist
	case messageusecase.ReasonNodeNotMatch:
		return frame.ReasonNodeNotMatch
	case messageusecase.ReasonSubscriberNotExist:
		return frame.ReasonSubscriberNotExist
	case messageusecase.ReasonInBlacklist:
		return frame.ReasonInBlacklist
	case messageusecase.ReasonNotAllowSend:
		return frame.ReasonNotAllowSend
	case messageusecase.ReasonNotInWhitelist:
		return frame.ReasonNotInWhitelist
	case messageusecase.ReasonBan:
		return frame.ReasonBan
	case messageusecase.ReasonDisband:
		return frame.ReasonDisband
	case messageusecase.ReasonSendBan:
		return frame.ReasonSendBan
	case messageusecase.ReasonSystemBusy:
		return frame.ReasonSystemBusy
	case messageusecase.ReasonAgentLoopLimitExceeded:
		return frame.ReasonAgentLoopLimitExceeded
	case messageusecase.ReasonInvalidRequest, messageusecase.ReasonUnsupported:
		return frame.ReasonPayloadDecodeError
	default:
		return frame.ReasonSystemError
	}
}
