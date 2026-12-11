package channels

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	channeltransport "github.com/WuKongIM/WuKongIM/pkg/channel/transport"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
	wktransport "github.com/WuKongIM/WuKongIM/pkg/transport"
)

const (
	legacyCodecVersionV3  = uint8(3)
	legacyCodecVersionV4  = uint8(4)
	legacyCodecVersionV5  = uint8(5)
	legacyCodecVersionV6  = uint8(6)
	legacyCodecVersionV7  = uint8(7)
	legacyCodecVersionV8  = uint8(8)
	legacyCodecVersionV9  = uint8(9)
	legacyCodecVersionV10 = uint8(10)
	codecVersion          = uint8(11)
	// appendRouteCodecVersion is opt-in; unfenced traffic retains codec 11.
	appendRouteCodecVersion = uint8(12)
)

var errAppendRouteCodecRequired = errors.New("channels: append route fence requires channel codec version 12")

var errPublicationCodecRequired = errors.New("channels: publication metadata requires channel codec version 11")

var errPublicationMetadata = errors.New("channels: invalid publication metadata")

var errExpireCodecRequired = errors.New("channels: expire requires channel codec version 9")

var errInvalidCodecFrame = errors.New("channels: invalid frame")

var errSyncOnceCodecRequired = errors.New("channels: sync_once requires channel codec version 8")

var errRedDotCodecRequired = errors.New("channels: red_dot requires channel codec version 8")

const (
	kindPull uint8 = iota + 1
	kindPullResponse
	kindAck
	kindPullHint
	kindNotify
	kindAppend
	kindAppendResponse
	kindAppendBatch
	kindAppendBatchResponse
	kindPullBatch
	kindPullBatchResponse
	kindPullHintBatch
	kindPullHintBatchResponse
	kindLastVisible
	kindLastVisibleResponse
	kindConversationHeads
	kindConversationHeadsResponse
	kindCommittedReads
	kindCommittedReadsResponse
	kindIndexedCommittedReads
	kindPersistedConversationHeads
	kindPersistedMessageReads
)

// EncodePullRequest encodes a Channel pull request.
func EncodePullRequest(req channeltransport.PullRequest) ([]byte, error) {
	return encodePullRequestVersion(req, codecVersion)
}

func encodePullRequestVersion(req channeltransport.PullRequest, version uint8) ([]byte, error) {
	return encodeRequestFrame(version, kindPull, appendPullRequest(nil, req))
}

// DecodePullRequest decodes a Channel pull request.
func DecodePullRequest(data []byte) (channeltransport.PullRequest, error) {
	payload, err := decodeFrame(data, kindPull)
	if err != nil {
		return channeltransport.PullRequest{}, err
	}
	req, offset, err := readPullRequest(payload, 0)
	if err != nil {
		return channeltransport.PullRequest{}, err
	}
	if offset != len(payload) {
		return channeltransport.PullRequest{}, fmt.Errorf("channels: trailing pull request bytes")
	}
	return req, nil
}

func encodePullResponse(resp channeltransport.PullResponse) ([]byte, error) {
	return encodeRPCResult(kindPullResponse, resp, nil)
}
func decodePullResponse(data []byte) (channeltransport.PullResponse, error) {
	var resp channeltransport.PullResponse
	return resp, decodeRPCResult(data, kindPullResponse, &resp)
}
func encodePullBatchRequest(req channeltransport.PullBatchRequest) ([]byte, error) {
	return encodePullBatchRequestVersion(req, codecVersion)
}
func encodePullBatchRequestVersion(req channeltransport.PullBatchRequest, version uint8) ([]byte, error) {
	return encodeRequestFrame(version, kindPullBatch, appendPullBatchRequest(nil, req))
}
func decodePullBatchRequest(data []byte) (channeltransport.PullBatchRequest, error) {
	payload, err := decodeFrame(data, kindPullBatch)
	if err != nil {
		return channeltransport.PullBatchRequest{}, err
	}
	req, offset, err := readPullBatchRequest(payload, 0)
	if err != nil {
		return channeltransport.PullBatchRequest{}, err
	}
	if offset != len(payload) {
		return channeltransport.PullBatchRequest{}, fmt.Errorf("channels: trailing pull batch request bytes")
	}
	return req, nil
}
func encodePullBatchResponse(resp channeltransport.PullBatchResponse) ([]byte, error) {
	return encodeRPCResult(kindPullBatchResponse, resp, nil)
}
func decodePullBatchResponse(data []byte) (channeltransport.PullBatchResponse, error) {
	var resp channeltransport.PullBatchResponse
	return resp, decodeRPCResult(data, kindPullBatchResponse, &resp)
}
func encodeAckRequest(req channeltransport.AckRequest) ([]byte, error) {
	return encodeAckRequestVersion(req, codecVersion)
}
func encodeAckRequestVersion(req channeltransport.AckRequest, version uint8) ([]byte, error) {
	return encodeRequestFrame(version, kindAck, appendAckRequest(nil, req))
}
func decodeAckRequest(data []byte) (channeltransport.AckRequest, error) {
	payload, err := decodeFrame(data, kindAck)
	if err != nil {
		return channeltransport.AckRequest{}, err
	}
	req, offset, err := readAckRequest(payload, 0)
	if err != nil {
		return channeltransport.AckRequest{}, err
	}
	if offset != len(payload) {
		return channeltransport.AckRequest{}, fmt.Errorf("channels: trailing ack request bytes")
	}
	return req, nil
}
func encodePullHintRequest(req channeltransport.PullHintRequest) ([]byte, error) {
	return encodePullHintRequestVersion(req, codecVersion)
}
func encodePullHintRequestVersion(req channeltransport.PullHintRequest, version uint8) ([]byte, error) {
	return encodeRequestFrame(version, kindPullHint, appendPullHintRequest(nil, req))
}
func decodePullHintRequest(data []byte) (channeltransport.PullHintRequest, error) {
	payload, err := decodeFrame(data, kindPullHint)
	if err != nil {
		return channeltransport.PullHintRequest{}, err
	}
	req, offset, err := readPullHintRequest(payload, 0)
	if err != nil {
		return channeltransport.PullHintRequest{}, err
	}
	if offset != len(payload) {
		return channeltransport.PullHintRequest{}, fmt.Errorf("channels: trailing pull hint request bytes")
	}
	return req, nil
}
func encodePullHintBatchRequest(req channeltransport.PullHintBatchRequest) ([]byte, error) {
	return encodePullHintBatchRequestVersion(req, codecVersion)
}
func encodePullHintBatchRequestVersion(req channeltransport.PullHintBatchRequest, version uint8) ([]byte, error) {
	return encodeRequestFrame(version, kindPullHintBatch, appendPullHintBatchRequest(nil, req))
}
func decodePullHintBatchRequest(data []byte) (channeltransport.PullHintBatchRequest, error) {
	payload, err := decodeFrame(data, kindPullHintBatch)
	if err != nil {
		return channeltransport.PullHintBatchRequest{}, err
	}
	req, offset, err := readPullHintBatchRequest(payload, 0)
	if err != nil {
		return channeltransport.PullHintBatchRequest{}, err
	}
	if offset != len(payload) {
		return channeltransport.PullHintBatchRequest{}, fmt.Errorf("channels: trailing pull hint batch request bytes")
	}
	return req, nil
}
func encodePullHintBatchResponse(resp channeltransport.PullHintBatchResponse) ([]byte, error) {
	return encodeRPCResult(kindPullHintBatchResponse, resp, nil)
}
func decodePullHintBatchResponse(data []byte) (channeltransport.PullHintBatchResponse, error) {
	var resp channeltransport.PullHintBatchResponse
	return resp, decodeRPCResult(data, kindPullHintBatchResponse, &resp)
}
func encodeNotifyRequest(req channeltransport.NotifyRequest) ([]byte, error) {
	return encodeNotifyRequestVersion(req, codecVersion)
}
func encodeNotifyRequestVersion(req channeltransport.NotifyRequest, version uint8) ([]byte, error) {
	return encodeRequestFrame(version, kindNotify, appendNotifyRequest(nil, req))
}
func decodeNotifyRequest(data []byte) (channeltransport.NotifyRequest, error) {
	payload, err := decodeFrame(data, kindNotify)
	if err != nil {
		return channeltransport.NotifyRequest{}, err
	}
	req, offset, err := readNotifyRequest(payload, 0)
	if err != nil {
		return channeltransport.NotifyRequest{}, err
	}
	if offset != len(payload) {
		return channeltransport.NotifyRequest{}, fmt.Errorf("channels: trailing notify request bytes")
	}
	return req, nil
}
func encodeAppendRequest(req ch.AppendRequest) ([]byte, error) {
	if req.ExpectedRouteGeneration != 0 {
		return encodeAppendRequestVersion(req, appendRouteCodecVersion)
	}
	return encodeAppendRequestVersion(req, codecVersion)
}
func encodeAppendRequestVersion(req ch.AppendRequest, version uint8) ([]byte, error) {
	if version == appendRouteCodecVersion && req.ExpectedRouteGeneration == 0 {
		return nil, errInvalidCodecFrame
	}
	if req.ExpectedRouteGeneration != 0 && version < appendRouteCodecVersion {
		return nil, errAppendRouteCodecRequired
	}
	if err := legacyMessageFlagError(req, version); err != nil {
		return nil, err
	}
	return encodeRequestFrame(version, kindAppend, appendAppendRequest(nil, req, version))
}
func decodeAppendRequest(data []byte) (ch.AppendRequest, error) {
	version, payload, err := decodeFrameWithVersion(data, kindAppend)
	if err != nil {
		return ch.AppendRequest{}, err
	}
	req, offset, err := readAppendRequest(payload, 0, version)
	if err != nil {
		return ch.AppendRequest{}, err
	}
	if offset != len(payload) {
		return ch.AppendRequest{}, fmt.Errorf("channels: trailing append request bytes")
	}
	return req, nil
}
func encodeAppendResponse(resp ch.AppendResult) ([]byte, error) {
	return encodeRPCResult(kindAppendResponse, resp, nil)
}
func decodeAppendResponse(data []byte) (ch.AppendResult, error) {
	var resp ch.AppendResult
	return resp, decodeRPCResult(data, kindAppendResponse, &resp)
}
func encodeAppendBatchRequest(req ch.AppendBatchRequest) ([]byte, error) {
	if req.ExpectedRouteGeneration != 0 {
		return encodeAppendBatchRequestVersion(req, appendRouteCodecVersion)
	}
	return encodeAppendBatchRequestVersion(req, codecVersion)
}
func encodeAppendBatchRequestVersion(req ch.AppendBatchRequest, version uint8) ([]byte, error) {
	if version == appendRouteCodecVersion && req.ExpectedRouteGeneration == 0 {
		return nil, errInvalidCodecFrame
	}
	if req.ExpectedRouteGeneration != 0 && version < appendRouteCodecVersion {
		return nil, errAppendRouteCodecRequired
	}
	if err := legacyMessageFlagError(req, version); err != nil {
		return nil, err
	}
	return encodeRequestFrame(version, kindAppendBatch, appendAppendBatchRequest(nil, req, version))
}
func decodeAppendBatchRequest(data []byte) (ch.AppendBatchRequest, error) {
	version, payload, err := decodeFrameWithVersion(data, kindAppendBatch)
	if err != nil {
		return ch.AppendBatchRequest{}, err
	}
	req, offset, err := readAppendBatchRequest(payload, 0, version)
	if err != nil {
		return ch.AppendBatchRequest{}, err
	}
	if offset != len(payload) {
		return ch.AppendBatchRequest{}, fmt.Errorf("channels: trailing append batch request bytes")
	}
	return req, nil
}
func encodeAppendBatchResponse(resp ch.AppendBatchResult) ([]byte, error) {
	return encodeRPCResult(kindAppendBatchResponse, resp, nil)
}
func decodeAppendBatchResponse(data []byte) (ch.AppendBatchResult, error) {
	var resp ch.AppendBatchResult
	return resp, decodeRPCResult(data, kindAppendBatchResponse, &resp)
}
func encodeLastVisibleRequest(req LastVisibleRequest) ([]byte, error) {
	return encodeLastVisibleRequestVersion(req, codecVersion)
}
func encodeLastVisibleRequestVersion(req LastVisibleRequest, version uint8) ([]byte, error) {
	return encodeRequestFrame(version, kindLastVisible, appendLastVisibleRequest(nil, req, version))
}
func decodeLastVisibleRequest(data []byte) (LastVisibleRequest, error) {
	version, payload, err := decodeFrameWithVersion(data, kindLastVisible)
	if err != nil {
		return LastVisibleRequest{}, err
	}
	req, offset, err := readLastVisibleRequest(payload, 0, version)
	if err != nil {
		return LastVisibleRequest{}, err
	}
	if offset != len(payload) {
		return LastVisibleRequest{}, fmt.Errorf("channels: trailing last visible request bytes")
	}
	return req, nil
}
func encodeLastVisibleResponse(resp LastVisibleResponse) ([]byte, error) {
	return encodeRPCResult(kindLastVisibleResponse, resp, nil)
}
func decodeLastVisibleResponse(data []byte) (LastVisibleResponse, error) {
	var resp LastVisibleResponse
	return resp, decodeRPCResult(data, kindLastVisibleResponse, &resp)
}

func encodeConversationHeadsRequest(req ConversationHeadsRequest) ([]byte, error) {
	return encodeConversationHeadsRequestVersion(req, codecVersion)
}

func encodeConversationHeadsRequestVersion(req ConversationHeadsRequest, version uint8) ([]byte, error) {
	kind, est, err := validateConversationHeadsRequestEncode(req, version)
	if err != nil {
		return nil, err
	}
	dst := make([]byte, 2, est)
	dst[0], dst[1] = version, kind
	return appendConversationHeadsRequest(dst, req, version), nil
}

func encodeConversationHeadsRequestVersionOwned(req ConversationHeadsRequest, version uint8) (wktransport.OwnedBuffer, error) {
	kind, est, err := validateConversationHeadsRequestEncode(req, version)
	if err != nil {
		return wktransport.OwnedBuffer{}, err
	}
	rb, dst := wktransport.AcquireRPCRequestBuffer(est)
	dst = append(dst, version, kind)
	dst = appendConversationHeadsRequest(dst, req, version)
	return rb.Finalize(dst), nil
}

func validateConversationHeadsRequestEncode(req ConversationHeadsRequest, version uint8) (uint8, int, error) {
	if version < legacyCodecVersionV10 {
		for _, item := range req.Items {
			if item.Badge.AfterSeq != 0 || item.Badge.KeepUnread != nil {
				return 0, 0, errors.New("channels: badge query requires codec version 10")
			}
		}
	}
	kind := kindConversationHeads
	if req.Persisted {
		kind = kindPersistedConversationHeads
	}
	if !isValidRequestCodecVersion(version, kind) {
		return 0, 0, errInvalidCodecFrame
	}
	est := 2 + 12 + len(req.UID)
	for i := range req.Items {
		est += len(req.Items[i].ChannelID.ID) + 40
	}
	return kind, est, nil
}

func decodeConversationHeadsRequest(data []byte) (ConversationHeadsRequest, error) {
	return decodeConversationHeadsRequestWithLease(data, nil)
}

func decodeConversationHeadsRequestWithLease(data []byte, lease *readpool.Lease) (ConversationHeadsRequest, error) {
	kind := kindConversationHeads
	if len(data) > 1 && data[1] == kindPersistedConversationHeads {
		kind = kindPersistedConversationHeads
	}
	version, payload, err := decodeFrameWithVersion(data, kind)
	if err != nil {
		return ConversationHeadsRequest{}, err
	}
	req, offset, err := readConversationHeadsRequestWithLease(payload, 0, version, lease)
	req.Persisted = kind == kindPersistedConversationHeads
	if err != nil {
		return ConversationHeadsRequest{}, err
	}
	if offset != len(payload) {
		return ConversationHeadsRequest{}, fmt.Errorf("channels: trailing conversation heads request bytes")
	}
	return req, nil
}

func encodeConversationHeadsResponse(resp ConversationHeadsResponse) ([]byte, error) {
	return encodeRPCResult(kindConversationHeadsResponse, resp, nil)
}

func decodeConversationHeadsResponse(data []byte) (ConversationHeadsResponse, error) {
	return decodeConversationHeadsResponseWithHints(data, nil)
}

func decodeConversationHeadsResponseWithHints(data []byte, hints []ConversationHeadRequest) (ConversationHeadsResponse, error) {
	return decodeConversationHeadsResponseWithHintsLease(data, hints, nil)
}

func decodeConversationHeadsResponseWithHintsLease(data []byte, hints []ConversationHeadRequest, lease *readpool.Lease) (ConversationHeadsResponse, error) {
	version, body, offset, err := decodeRPCResultHeader(data, kindConversationHeadsResponse)
	if err != nil {
		return ConversationHeadsResponse{}, err
	}
	resp, next, err := readConversationHeadsResponseWithHints(body, offset, version, hints, lease)
	if err != nil {
		return ConversationHeadsResponse{}, err
	}
	if next != len(body) {
		return ConversationHeadsResponse{}, fmt.Errorf("channels: trailing result payload bytes")
	}
	return resp, nil
}

func encodeCommittedReadsRequestVersion(req CommittedReadsRequest, version uint8) ([]byte, error) {
	kind, est, err := validateCommittedReadsRequestEncode(req, version)
	if err != nil {
		return nil, err
	}
	dst := make([]byte, 2, est)
	dst[0], dst[1] = version, kind
	return appendCommittedReadsRequest(dst, req), nil
}

func encodeCommittedReadsRequestVersionOwned(req CommittedReadsRequest, version uint8) (wktransport.OwnedBuffer, error) {
	kind, est, err := validateCommittedReadsRequestEncode(req, version)
	if err != nil {
		return wktransport.OwnedBuffer{}, err
	}
	rb, dst := wktransport.AcquireRPCRequestBuffer(est)
	dst = append(dst, version, kind)
	dst = appendCommittedReadsRequest(dst, req)
	return rb.Finalize(dst), nil
}

func validateCommittedReadsRequestEncode(req CommittedReadsRequest, version uint8) (uint8, int, error) {
	kind := kindCommittedReads
	for _, item := range req.Items {
		if item.Request.MessageID != 0 || item.Request.ClientMsgNo != "" {
			kind = kindIndexedCommittedReads
			break
		}
	}
	if req.Persisted {
		if kind == kindIndexedCommittedReads {
			return 0, 0, ch.ErrInvalidConfig
		}
		kind = kindPersistedMessageReads
	}
	if !isValidRequestCodecVersion(version, kind) {
		return 0, 0, errInvalidCodecFrame
	}
	est := 2 + 12
	for i := range req.Items {
		est += len(req.Items[i].ChannelID.ID) + len(req.Items[i].Request.ClientMsgNo) + 56
	}
	return kind, est, nil
}

func decodeCommittedReadsRequest(data []byte) (CommittedReadsRequest, error) {
	return decodeCommittedReadsRequestWithLease(data, nil)
}

func decodeCommittedReadsRequestWithLease(data []byte, lease *readpool.Lease) (CommittedReadsRequest, error) {
	payload, err := decodeFrame(data, kindCommittedReads)
	indexed := false
	if err != nil {
		payload, err = decodeFrame(data, kindIndexedCommittedReads)
		indexed = err == nil
	}
	persisted := false
	if err != nil {
		payload, err = decodeFrame(data, kindPersistedMessageReads)
		persisted = err == nil
	}
	if err != nil {
		return CommittedReadsRequest{}, err
	}
	req, offset, err := readCommittedReadsRequestWithLease(payload, 0, lease)
	req.Persisted = persisted
	if err != nil {
		return CommittedReadsRequest{}, err
	}
	if offset != len(payload) {
		return CommittedReadsRequest{}, fmt.Errorf("channels: trailing committed reads request bytes")
	}
	hasLookup := false
	for _, item := range req.Items {
		hasLookup = hasLookup || item.Request.MessageID != 0 || item.Request.ClientMsgNo != ""
	}
	if indexed != hasLookup {
		return CommittedReadsRequest{}, fmt.Errorf("channels: indexed-read kind does not match selectors")
	}
	return req, nil
}

func decodeCommittedReadsResponse(data []byte) (CommittedReadsResponse, error) {
	return decodeCommittedReadsResponseWithHints(data, nil)
}

func decodeCommittedReadsResponseWithHints(data []byte, hints []CommittedReadRequest) (CommittedReadsResponse, error) {
	return decodeCommittedReadsResponseWithHintsLease(data, hints, nil)
}

func decodeCommittedReadsResponseWithHintsLease(data []byte, hints []CommittedReadRequest, lease *readpool.Lease) (CommittedReadsResponse, error) {
	version, body, offset, err := decodeRPCResultHeader(data, kindCommittedReadsResponse)
	if err != nil {
		return CommittedReadsResponse{}, err
	}
	resp, next, err := readCommittedReadsResponseWithHints(body, offset, version, hints, lease)
	if err != nil {
		return CommittedReadsResponse{}, err
	}
	if next != len(body) {
		return CommittedReadsResponse{}, fmt.Errorf("channels: trailing result payload bytes")
	}
	return resp, nil
}

// rpcApplicationError is the compact cross-node form for sentinel errors.
type rpcApplicationError struct {
	Code    string
	Message string
}

const (
	rpcErrorUnknown         = "unknown"
	rpcErrorInvalidConfig   = "invalid_config"
	rpcErrorBackpressured   = "backpressured"
	rpcErrorNotLeader       = "not_leader"
	rpcErrorNotReady        = "not_ready"
	rpcErrorStaleMeta       = "stale_meta"
	rpcErrorChannelNotFound = "channel_not_found"
	rpcErrorNotReplica      = "not_replica"
	rpcErrorClosed          = "closed"
	rpcErrorTooManyChannels = "too_many_channels"
)

const (
	rpcResultOK uint8 = iota
	rpcResultErr
)

func encodeRPCResult(kind uint8, payload any, err error) ([]byte, error) {
	return encodeRPCResultVersion(codecVersion, kind, payload, err)
}

func encodeRPCResultVersion(version uint8, kind uint8, payload any, err error) ([]byte, error) {
	if version != legacyCodecVersionV5 && version != legacyCodecVersionV6 && version != legacyCodecVersionV7 && version != legacyCodecVersionV8 && version != legacyCodecVersionV9 && version != legacyCodecVersionV10 && version != codecVersion {
		return nil, errInvalidCodecFrame
	}
	if err == nil {
		err = legacyMessageFlagError(payload, version)
	}
	if err != nil {
		switch kind {
		case kindLastVisibleResponse, kindConversationHeadsResponse, kindCommittedReadsResponse:
			err = readRPCTransportError(err)
		}
		dst := []byte{version, kind, rpcResultErr}
		dst = appendRPCApplicationError(dst, rpcApplicationError{Code: rpcErrorCode(err), Message: err.Error()})
		return dst, nil
	}
	dst := make([]byte, 3, readResponseFrameSize(payload, version))
	dst[0], dst[1], dst[2] = version, kind, rpcResultOK
	if payload != nil {
		var ok bool
		dst, ok = appendRPCPayload(dst, payload, version)
		if !ok {
			return nil, fmt.Errorf("channels: unsupported rpc result payload %T", payload)
		}
	}
	return dst, nil
}

// encodeRPCResultVersionOwned encodes measured batch read responses directly
// into a pooled transport RPCResponseBuffer when error-free so the server
// avoids both the intermediate heap allocation and the transport send copy.
func encodeRPCResultVersionOwned(version uint8, kind uint8, payload any, err error) (wktransport.EncodedRPCResponse, []byte, error) {
	if version != legacyCodecVersionV5 && version != legacyCodecVersionV6 && version != legacyCodecVersionV7 && version != legacyCodecVersionV8 && version != legacyCodecVersionV9 && version != legacyCodecVersionV10 && version != codecVersion {
		return wktransport.EncodedRPCResponse{}, nil, errInvalidCodecFrame
	}
	if err == nil {
		err = legacyMessageFlagError(payload, version)
	}
	if err != nil {
		raw, encErr := encodeRPCResultVersion(version, kind, payload, err)
		return wktransport.EncodedRPCResponse{}, raw, encErr
	}
	frameSize := readResponseFrameSize(payload, version)
	if payload == nil || frameSize <= 3 {
		raw, encErr := encodeRPCResultVersion(version, kind, payload, nil)
		return wktransport.EncodedRPCResponse{}, raw, encErr
	}
	rb, dst := wktransport.AcquireRPCResponseBuffer(frameSize)
	dst = append(dst, version, kind, rpcResultOK)
	var ok bool
	dst, ok = appendRPCPayload(dst, payload, version)
	if !ok {
		rb.Release()
		return wktransport.EncodedRPCResponse{}, nil, fmt.Errorf("channels: unsupported rpc result payload %T", payload)
	}
	if enc, finalized := rb.TryFinalize(dst); finalized {
		return enc, nil, nil
	}
	return wktransport.EncodedRPCResponse{}, dst, nil
}

// readResponseFrameSize reserves one owned frame for the measured batch read
// paths. It only examines metadata and byte lengths; payload bytes are copied
// once by the existing encoder. Other responses keep ordinary append growth.
// Error-bearing batches use that fallback too, avoiding a second Error() call.
func readResponseFrameSize(payload any, version uint8) int {
	size := 3 // version, kind, result status
	switch response := payload.(type) {
	case ConversationHeadsResponse:
		size += sliceHeaderSize(len(response.Items), response.Items == nil)
		for i := range response.Items {
			item := &response.Items[i]
			if item.Err != nil {
				return 3
			}
			size += 2 // absent error and found flag
			if item.Head.Found {
				size += messageWireSize(&item.Head.Message, version)
			}
			if version >= legacyCodecVersionV7 {
				size += uvarintSize(item.Head.ReadThroughSeq) + uvarintSize(item.Head.RetentionThroughSeq) + uvarintSize(item.Head.CurrentUserLastSendSeq)
			}
			if version >= legacyCodecVersionV10 {
				size += uvarintSize(item.Head.NonBusinessUnread) + uvarintSize(item.Head.UnreadBoundary) + 1
			}
		}
	case CommittedReadsResponse:
		size += sliceHeaderSize(len(response.Items), response.Items == nil)
		for i := range response.Items {
			item := &response.Items[i]
			if item.Err != nil {
				return 3
			}
			size += 1 + sliceHeaderSize(len(item.Read.Messages), item.Read.Messages == nil) + uvarintSize(item.Read.NextSeq)
			for j := range item.Read.Messages {
				size += messageWireSize(&item.Read.Messages[j], version)
			}
		}
	default:
		return 3
	}
	return size
}

func sliceHeaderSize(length int, nilSlice bool) int {
	if nilSlice {
		return 1
	}
	return 1 + uvarintSize(uint64(length))
}

func uvarintSize(value uint64) int { return (bits.Len64(value|1) + 6) / 7 }

// messageWireSize mirrors appendMessage, including legacy field gates and the
// distinction between nil and empty payloads. Wire-compatibility tests fence it.
func messageWireSize(message *ch.Message, version uint8) int {
	timestamp := uint64(message.ServerTimestampMS) << 1
	if message.ServerTimestampMS < 0 {
		timestamp = ^timestamp
	}
	size := uvarintSize(message.MessageID) + uvarintSize(message.MessageSeq) + uvarintSize(timestamp) + 3 // channel type, setting, payload presence
	for _, value := range [...]string{message.ChannelID, message.FromUID, message.ClientMsgNo, message.TraceID, message.ChannelKey} {
		size += uvarintSize(uint64(len(value))) + len(value)
	}
	if message.Payload != nil {
		size += uvarintSize(uint64(len(message.Payload))) + len(message.Payload)
	}
	if version >= legacyCodecVersionV8 {
		size += 2
	}
	if version >= legacyCodecVersionV9 {
		size += uvarintSize(uint64(message.Expire))
	}
	if version >= codecVersion {
		size += uvarintSize(uint64(len(message.PublicationMetadata))) + len(message.PublicationMetadata)
	}
	return size
}

func decodeRPCResultHeader(data []byte, kind uint8) (uint8, []byte, int, error) {
	version, body, err := decodeFrameWithVersion(data, kind)
	if err != nil {
		return 0, nil, 0, err
	}
	if len(body) == 0 {
		return 0, nil, 0, fmt.Errorf("channels: missing result status")
	}
	status := body[0]
	offset := 1
	if status == rpcResultErr {
		appErr, next, err := readRPCApplicationError(body, offset)
		if err != nil {
			return 0, nil, 0, err
		}
		if next != len(body) {
			return 0, nil, 0, fmt.Errorf("channels: trailing result error bytes")
		}
		return 0, nil, 0, decodeRPCApplicationError(appErr)
	}
	if status != rpcResultOK {
		return 0, nil, 0, fmt.Errorf("channels: invalid result status")
	}
	return version, body, offset, nil
}

func decodeRPCResult(data []byte, kind uint8, payload any) error {
	version, body, offset, err := decodeRPCResultHeader(data, kind)
	if err != nil {
		return err
	}
	if payload == nil {
		if offset != len(body) {
			return fmt.Errorf("channels: trailing empty result bytes")
		}
		return nil
	}
	offset, err = readRPCPayload(body, offset, payload, version)
	if err != nil {
		return err
	}
	if offset != len(body) {
		return fmt.Errorf("channels: trailing result payload bytes")
	}
	return nil
}

func isValidRequestCodecVersion(version uint8, kind uint8) bool {
	return version == legacyCodecVersionV5 ||
		version == legacyCodecVersionV6 ||
		version == legacyCodecVersionV7 ||
		version == legacyCodecVersionV8 ||
		version == legacyCodecVersionV9 ||
		version == legacyCodecVersionV10 ||
		version == codecVersion ||
		(version == appendRouteCodecVersion && (kind == kindAppend || kind == kindAppendBatch))
}

func encodeFrame(kind uint8, payload []byte) []byte {
	return encodeFrameVersion(codecVersion, kind, payload)
}

func encodeFrameVersion(version uint8, kind uint8, payload []byte) []byte {
	out := make([]byte, 0, 2+len(payload))
	out = append(out, version, kind)
	return append(out, payload...)
}

func encodeRequestFrame(version uint8, kind uint8, payload []byte) ([]byte, error) {
	if !isValidRequestCodecVersion(version, kind) {
		return nil, errInvalidCodecFrame
	}
	return encodeFrameVersion(version, kind, payload), nil
}

func decodeFrame(data []byte, wantKind uint8) ([]byte, error) {
	_, payload, err := decodeFrameWithVersion(data, wantKind)
	return payload, err
}

func decodeFrameWithVersion(data []byte, wantKind uint8) (uint8, []byte, error) {
	if len(data) < 2 || data[1] != wantKind {
		return 0, nil, errInvalidCodecFrame
	}
	version := data[0]
	if version != legacyCodecVersionV3 && version != legacyCodecVersionV4 && version != legacyCodecVersionV5 && version != legacyCodecVersionV6 && version != legacyCodecVersionV7 && version != legacyCodecVersionV8 && version != legacyCodecVersionV9 && version != legacyCodecVersionV10 && version != codecVersion && !(version == appendRouteCodecVersion && (wantKind == kindAppend || wantKind == kindAppendBatch)) {
		return 0, nil, errInvalidCodecFrame
	}
	return version, data[2:], nil
}

func responseCodecVersion(request []byte) uint8 {
	if len(request) > 0 && request[0] == legacyCodecVersionV10 {
		return legacyCodecVersionV10
	}
	if len(request) > 0 && request[0] == legacyCodecVersionV9 {
		return legacyCodecVersionV9
	}
	if len(request) > 0 && request[0] == legacyCodecVersionV5 {
		return legacyCodecVersionV5
	}
	if len(request) > 0 && request[0] == legacyCodecVersionV6 {
		return legacyCodecVersionV6
	}
	if len(request) > 0 && request[0] == legacyCodecVersionV7 {
		return legacyCodecVersionV7
	}
	if len(request) > 0 && request[0] == legacyCodecVersionV8 {
		return legacyCodecVersionV8
	}
	return codecVersion
}

func appendRPCPayload(dst []byte, payload any, version uint8) ([]byte, bool) {
	switch v := payload.(type) {
	case channeltransport.PullResponse:
		return appendPullResponse(dst, v, version), true
	case channeltransport.PullBatchResponse:
		return appendPullBatchResponse(dst, v, version), true
	case channeltransport.PullHintBatchResponse:
		return appendPullHintBatchResponse(dst, v), true
	case ch.AppendResult:
		return appendAppendResult(dst, v, version), true
	case ch.AppendBatchResult:
		return appendAppendBatchResult(dst, v, version), true
	case LastVisibleResponse:
		return appendLastVisibleResponse(dst, v, version), true
	case ConversationHeadsResponse:
		return appendConversationHeadsResponse(dst, v, version), true
	case CommittedReadsResponse:
		return appendCommittedReadsResponse(dst, v, version), true
	default:
		return dst, false
	}
}

func readRPCPayload(body []byte, offset int, payload any, version uint8) (int, error) {
	var err error
	switch v := payload.(type) {
	case *channeltransport.PullResponse:
		*v, offset, err = readPullResponse(body, offset, version)
	case *channeltransport.PullBatchResponse:
		*v, offset, err = readPullBatchResponse(body, offset, version)
	case *channeltransport.PullHintBatchResponse:
		*v, offset, err = readPullHintBatchResponse(body, offset)
	case *ch.AppendResult:
		*v, offset, err = readAppendResult(body, offset, version)
	case *ch.AppendBatchResult:
		*v, offset, err = readAppendBatchResult(body, offset, version)
	case *LastVisibleResponse:
		*v, offset, err = readLastVisibleResponse(body, offset, version)
	case *ConversationHeadsResponse:
		*v, offset, err = readConversationHeadsResponse(body, offset, version)
	case *CommittedReadsResponse:
		*v, offset, err = readCommittedReadsResponse(body, offset, version)
	default:
		return offset, fmt.Errorf("channels: unsupported rpc result target %T", payload)
	}
	return offset, err
}

func appendPullRequest(dst []byte, req channeltransport.PullRequest) []byte {
	dst = appendChannelKey(dst, req.ChannelKey)
	dst = appendChannelID(dst, req.ChannelID)
	dst = appendUvarint(dst, req.Epoch)
	dst = appendUvarint(dst, req.LeaderEpoch)
	dst = appendUvarint(dst, uint64(req.Follower))
	dst = appendUvarint(dst, req.NextOffset)
	dst = appendUvarint(dst, req.AckOffset)
	dst = appendVarint(dst, int64(req.MaxBytes))
	dst = appendBool(dst, req.NeedMeta)
	return dst
}

func readPullRequest(body []byte, offset int) (channeltransport.PullRequest, int, error) {
	var req channeltransport.PullRequest
	var err error
	if req.ChannelKey, offset, err = readChannelKey(body, offset); err != nil {
		return channeltransport.PullRequest{}, offset, err
	}
	if req.ChannelID, offset, err = readChannelID(body, offset); err != nil {
		return channeltransport.PullRequest{}, offset, err
	}
	if req.Epoch, offset, err = readUvarint(body, offset); err != nil {
		return channeltransport.PullRequest{}, offset, err
	}
	if req.LeaderEpoch, offset, err = readUvarint(body, offset); err != nil {
		return channeltransport.PullRequest{}, offset, err
	}
	var follower uint64
	if follower, offset, err = readUvarint(body, offset); err != nil {
		return channeltransport.PullRequest{}, offset, err
	}
	req.Follower = ch.NodeID(follower)
	if req.NextOffset, offset, err = readUvarint(body, offset); err != nil {
		return channeltransport.PullRequest{}, offset, err
	}
	if req.AckOffset, offset, err = readUvarint(body, offset); err != nil {
		return channeltransport.PullRequest{}, offset, err
	}
	if req.MaxBytes, offset, err = readInt(body, offset, "pull max bytes"); err != nil {
		return channeltransport.PullRequest{}, offset, err
	}
	if req.NeedMeta, offset, err = readBool(body, offset, "pull need meta"); err != nil {
		return channeltransport.PullRequest{}, offset, err
	}
	return req, offset, nil
}

func appendPullResponse(dst []byte, resp channeltransport.PullResponse, version uint8) []byte {
	dst = appendChannelKey(dst, resp.ChannelKey)
	dst = appendUvarint(dst, resp.Epoch)
	dst = appendUvarint(dst, resp.LeaderEpoch)
	dst = appendUvarint(dst, resp.LeaderHW)
	dst = appendUvarint(dst, resp.LeaderLEO)
	dst = appendUvarint(dst, resp.ActivityVersion)
	dst = appendVarint(dst, int64(resp.NextPullAfter))
	dst = append(dst, byte(resp.Control))
	dst = appendMetaPtr(dst, resp.Meta, version)
	dst = appendRecords(dst, resp.Records, version)
	return dst
}

func readPullResponse(body []byte, offset int, version uint8) (channeltransport.PullResponse, int, error) {
	var resp channeltransport.PullResponse
	var err error
	if resp.ChannelKey, offset, err = readChannelKey(body, offset); err != nil {
		return channeltransport.PullResponse{}, offset, err
	}
	if resp.Epoch, offset, err = readUvarint(body, offset); err != nil {
		return channeltransport.PullResponse{}, offset, err
	}
	if resp.LeaderEpoch, offset, err = readUvarint(body, offset); err != nil {
		return channeltransport.PullResponse{}, offset, err
	}
	if resp.LeaderHW, offset, err = readUvarint(body, offset); err != nil {
		return channeltransport.PullResponse{}, offset, err
	}
	if resp.LeaderLEO, offset, err = readUvarint(body, offset); err != nil {
		return channeltransport.PullResponse{}, offset, err
	}
	if resp.ActivityVersion, offset, err = readUvarint(body, offset); err != nil {
		return channeltransport.PullResponse{}, offset, err
	}
	var nextPullAfter int64
	if nextPullAfter, offset, err = readVarint(body, offset); err != nil {
		return channeltransport.PullResponse{}, offset, err
	}
	resp.NextPullAfter = time.Duration(nextPullAfter)
	var control byte
	if control, offset, err = readByte(body, offset, "pull response control"); err != nil {
		return channeltransport.PullResponse{}, offset, err
	}
	resp.Control = channeltransport.PullControl(control)
	if resp.Meta, offset, err = readMetaPtr(body, offset, version); err != nil {
		return channeltransport.PullResponse{}, offset, err
	}
	if resp.Records, offset, err = readRecords(body, offset, version); err != nil {
		return channeltransport.PullResponse{}, offset, err
	}
	return resp, offset, nil
}

func appendPullBatchRequest(dst []byte, req channeltransport.PullBatchRequest) []byte {
	dst = appendUvarint(dst, uint64(len(req.Items)))
	for _, item := range req.Items {
		dst = appendPullRequest(dst, item)
	}
	return dst
}

func readPullBatchRequest(body []byte, offset int) (channeltransport.PullBatchRequest, int, error) {
	count, next, err := readUvarint(body, offset)
	if err != nil {
		return channeltransport.PullBatchRequest{}, offset, err
	}
	length, err := readCollectionLen(count, len(body)-next, "pull batch items")
	if err != nil {
		return channeltransport.PullBatchRequest{}, offset, err
	}
	offset = next
	items := make([]channeltransport.PullRequest, length)
	for i := range items {
		items[i], offset, err = readPullRequest(body, offset)
		if err != nil {
			return channeltransport.PullBatchRequest{}, offset, err
		}
	}
	return channeltransport.PullBatchRequest{Items: items}, offset, nil
}

func appendPullBatchResponse(dst []byte, resp channeltransport.PullBatchResponse, version uint8) []byte {
	dst = appendUvarint(dst, uint64(len(resp.Items)))
	for _, item := range resp.Items {
		dst = appendOptionalRPCApplicationError(dst, item.Err)
		if item.Err == nil {
			dst = appendPullResponse(dst, item.Response, version)
		}
	}
	return dst
}

func readPullBatchResponse(body []byte, offset int, version uint8) (channeltransport.PullBatchResponse, int, error) {
	count, next, err := readUvarint(body, offset)
	if err != nil {
		return channeltransport.PullBatchResponse{}, offset, err
	}
	length, err := readCollectionLen(count, len(body)-next, "pull batch result items")
	if err != nil {
		return channeltransport.PullBatchResponse{}, offset, err
	}
	offset = next
	items := make([]channeltransport.PullBatchItemResult, length)
	for i := range items {
		items[i].Err, offset, err = readOptionalRPCApplicationError(body, offset)
		if err != nil {
			return channeltransport.PullBatchResponse{}, offset, err
		}
		if items[i].Err != nil {
			continue
		}
		items[i].Response, offset, err = readPullResponse(body, offset, version)
		if err != nil {
			return channeltransport.PullBatchResponse{}, offset, err
		}
	}
	return channeltransport.PullBatchResponse{Items: items}, offset, nil
}

func appendAckRequest(dst []byte, req channeltransport.AckRequest) []byte {
	dst = appendChannelKey(dst, req.ChannelKey)
	dst = appendUvarint(dst, req.Epoch)
	dst = appendUvarint(dst, req.LeaderEpoch)
	dst = appendUvarint(dst, uint64(req.Follower))
	dst = appendUvarint(dst, req.MatchOffset)
	dst = appendUvarint(dst, req.ActivityVersion)
	dst = appendBool(dst, req.Stopped)
	return dst
}

func readAckRequest(body []byte, offset int) (channeltransport.AckRequest, int, error) {
	var req channeltransport.AckRequest
	var err error
	if req.ChannelKey, offset, err = readChannelKey(body, offset); err != nil {
		return channeltransport.AckRequest{}, offset, err
	}
	if req.Epoch, offset, err = readUvarint(body, offset); err != nil {
		return channeltransport.AckRequest{}, offset, err
	}
	if req.LeaderEpoch, offset, err = readUvarint(body, offset); err != nil {
		return channeltransport.AckRequest{}, offset, err
	}
	var follower uint64
	if follower, offset, err = readUvarint(body, offset); err != nil {
		return channeltransport.AckRequest{}, offset, err
	}
	req.Follower = ch.NodeID(follower)
	if req.MatchOffset, offset, err = readUvarint(body, offset); err != nil {
		return channeltransport.AckRequest{}, offset, err
	}
	if req.ActivityVersion, offset, err = readUvarint(body, offset); err != nil {
		return channeltransport.AckRequest{}, offset, err
	}
	if req.Stopped, offset, err = readBool(body, offset, "ack stopped"); err != nil {
		return channeltransport.AckRequest{}, offset, err
	}
	return req, offset, nil
}

func appendPullHintRequest(dst []byte, req channeltransport.PullHintRequest) []byte {
	dst = appendChannelKey(dst, req.ChannelKey)
	dst = appendChannelID(dst, req.ChannelID)
	dst = appendUvarint(dst, req.Epoch)
	dst = appendUvarint(dst, req.LeaderEpoch)
	dst = appendUvarint(dst, uint64(req.Leader))
	dst = appendUvarint(dst, req.LeaderLEO)
	dst = appendUvarint(dst, req.ActivityVersion)
	dst = append(dst, byte(req.Reason))
	return dst
}

func readPullHintRequest(body []byte, offset int) (channeltransport.PullHintRequest, int, error) {
	var req channeltransport.PullHintRequest
	var err error
	if req.ChannelKey, offset, err = readChannelKey(body, offset); err != nil {
		return channeltransport.PullHintRequest{}, offset, err
	}
	if req.ChannelID, offset, err = readChannelID(body, offset); err != nil {
		return channeltransport.PullHintRequest{}, offset, err
	}
	if req.Epoch, offset, err = readUvarint(body, offset); err != nil {
		return channeltransport.PullHintRequest{}, offset, err
	}
	if req.LeaderEpoch, offset, err = readUvarint(body, offset); err != nil {
		return channeltransport.PullHintRequest{}, offset, err
	}
	var leader uint64
	if leader, offset, err = readUvarint(body, offset); err != nil {
		return channeltransport.PullHintRequest{}, offset, err
	}
	req.Leader = ch.NodeID(leader)
	if req.LeaderLEO, offset, err = readUvarint(body, offset); err != nil {
		return channeltransport.PullHintRequest{}, offset, err
	}
	if req.ActivityVersion, offset, err = readUvarint(body, offset); err != nil {
		return channeltransport.PullHintRequest{}, offset, err
	}
	var reason byte
	if reason, offset, err = readByte(body, offset, "pull hint reason"); err != nil {
		return channeltransport.PullHintRequest{}, offset, err
	}
	req.Reason = channeltransport.PullHintReason(reason)
	return req, offset, nil
}

func appendPullHintBatchRequest(dst []byte, req channeltransport.PullHintBatchRequest) []byte {
	dst = appendUvarint(dst, uint64(len(req.Items)))
	for _, item := range req.Items {
		dst = appendPullHintRequest(dst, item)
	}
	return dst
}

func readPullHintBatchRequest(body []byte, offset int) (channeltransport.PullHintBatchRequest, int, error) {
	count, next, err := readUvarint(body, offset)
	if err != nil {
		return channeltransport.PullHintBatchRequest{}, offset, err
	}
	length, err := readCollectionLen(count, len(body)-next, "pull hint batch items")
	if err != nil {
		return channeltransport.PullHintBatchRequest{}, offset, err
	}
	offset = next
	items := make([]channeltransport.PullHintRequest, length)
	for i := range items {
		items[i], offset, err = readPullHintRequest(body, offset)
		if err != nil {
			return channeltransport.PullHintBatchRequest{}, offset, err
		}
	}
	return channeltransport.PullHintBatchRequest{Items: items}, offset, nil
}

func appendPullHintBatchResponse(dst []byte, resp channeltransport.PullHintBatchResponse) []byte {
	dst = appendUvarint(dst, uint64(len(resp.Items)))
	for _, item := range resp.Items {
		dst = appendOptionalRPCApplicationError(dst, item.Err)
	}
	return dst
}

func readPullHintBatchResponse(body []byte, offset int) (channeltransport.PullHintBatchResponse, int, error) {
	count, next, err := readUvarint(body, offset)
	if err != nil {
		return channeltransport.PullHintBatchResponse{}, offset, err
	}
	length, err := readCollectionLen(count, len(body)-next, "pull hint batch result items")
	if err != nil {
		return channeltransport.PullHintBatchResponse{}, offset, err
	}
	offset = next
	items := make([]channeltransport.PullHintBatchItemResult, length)
	for i := range items {
		items[i].Err, offset, err = readOptionalRPCApplicationError(body, offset)
		if err != nil {
			return channeltransport.PullHintBatchResponse{}, offset, err
		}
	}
	return channeltransport.PullHintBatchResponse{Items: items}, offset, nil
}

func appendNotifyRequest(dst []byte, req channeltransport.NotifyRequest) []byte {
	dst = appendChannelKey(dst, req.ChannelKey)
	dst = appendChannelID(dst, req.ChannelID)
	dst = appendUvarint(dst, req.Epoch)
	dst = appendUvarint(dst, req.LeaderEpoch)
	dst = appendUvarint(dst, uint64(req.Leader))
	dst = appendUvarint(dst, req.LeaderLEO)
	return dst
}

func readNotifyRequest(body []byte, offset int) (channeltransport.NotifyRequest, int, error) {
	var req channeltransport.NotifyRequest
	var err error
	if req.ChannelKey, offset, err = readChannelKey(body, offset); err != nil {
		return channeltransport.NotifyRequest{}, offset, err
	}
	if req.ChannelID, offset, err = readChannelID(body, offset); err != nil {
		return channeltransport.NotifyRequest{}, offset, err
	}
	if req.Epoch, offset, err = readUvarint(body, offset); err != nil {
		return channeltransport.NotifyRequest{}, offset, err
	}
	if req.LeaderEpoch, offset, err = readUvarint(body, offset); err != nil {
		return channeltransport.NotifyRequest{}, offset, err
	}
	var leader uint64
	if leader, offset, err = readUvarint(body, offset); err != nil {
		return channeltransport.NotifyRequest{}, offset, err
	}
	req.Leader = ch.NodeID(leader)
	if req.LeaderLEO, offset, err = readUvarint(body, offset); err != nil {
		return channeltransport.NotifyRequest{}, offset, err
	}
	return req, offset, nil
}

func appendAppendRequest(dst []byte, req ch.AppendRequest, version uint8) []byte {
	dst = appendChannelID(dst, req.ChannelID)
	dst = appendMessage(dst, req.Message, version)
	dst = append(dst, byte(req.CommitMode))
	dst = appendUvarint(dst, req.ExpectedChannelEpoch)
	dst = appendUvarint(dst, req.ExpectedLeaderEpoch)
	if version >= appendRouteCodecVersion {
		dst = appendUvarint(dst, req.ExpectedRouteGeneration)
	}
	return dst
}

func readAppendRequest(body []byte, offset int, version uint8) (ch.AppendRequest, int, error) {
	var req ch.AppendRequest
	var err error
	if req.ChannelID, offset, err = readChannelID(body, offset); err != nil {
		return ch.AppendRequest{}, offset, err
	}
	if req.Message, offset, err = readMessage(body, offset, version); err != nil {
		return ch.AppendRequest{}, offset, err
	}
	var commitMode byte
	if commitMode, offset, err = readByte(body, offset, "append commit mode"); err != nil {
		return ch.AppendRequest{}, offset, err
	}
	req.CommitMode = ch.CommitMode(commitMode)
	if req.ExpectedChannelEpoch, offset, err = readUvarint(body, offset); err != nil {
		return ch.AppendRequest{}, offset, err
	}
	if req.ExpectedLeaderEpoch, offset, err = readUvarint(body, offset); err != nil {
		return ch.AppendRequest{}, offset, err
	}
	if version >= appendRouteCodecVersion {
		if req.ExpectedRouteGeneration, offset, err = readUvarint(body, offset); err != nil {
			return ch.AppendRequest{}, offset, err
		}
		if req.ExpectedRouteGeneration == 0 {
			return ch.AppendRequest{}, offset, errInvalidCodecFrame
		}
	}
	return req, offset, nil
}

func appendAppendResult(dst []byte, result ch.AppendResult, version uint8) []byte {
	dst = appendUvarint(dst, result.MessageID)
	dst = appendUvarint(dst, result.MessageSeq)
	dst = appendMessage(dst, result.Message, version)
	return dst
}

func readAppendResult(body []byte, offset int, version uint8) (ch.AppendResult, int, error) {
	var result ch.AppendResult
	var err error
	if result.MessageID, offset, err = readUvarint(body, offset); err != nil {
		return ch.AppendResult{}, offset, err
	}
	if result.MessageSeq, offset, err = readUvarint(body, offset); err != nil {
		return ch.AppendResult{}, offset, err
	}
	if result.Message, offset, err = readMessage(body, offset, version); err != nil {
		return ch.AppendResult{}, offset, err
	}
	return result, offset, nil
}

func appendAppendBatchRequest(dst []byte, req ch.AppendBatchRequest, version uint8) []byte {
	dst = appendChannelID(dst, req.ChannelID)
	dst = appendMessages(dst, req.Messages, version)
	dst = appendString(dst, req.TraceID)
	dst = appendChannelKey(dst, ch.ChannelKey(req.ChannelKey))
	dst = appendVarint(dst, int64(req.Attempt))
	dst = append(dst, byte(req.CommitMode))
	dst = appendUvarint(dst, req.ExpectedChannelEpoch)
	dst = appendUvarint(dst, req.ExpectedLeaderEpoch)
	dst = appendBool(dst, req.OmitResultPayload)
	if version >= legacyCodecVersionV7 {
		dst = appendBool(dst, req.ServerAllocatedMessageIDs)
	}
	if version >= appendRouteCodecVersion {
		dst = appendUvarint(dst, req.ExpectedRouteGeneration)
	}
	return dst
}

func readAppendBatchRequest(body []byte, offset int, version uint8) (ch.AppendBatchRequest, int, error) {
	var req ch.AppendBatchRequest
	var err error
	if req.ChannelID, offset, err = readChannelID(body, offset); err != nil {
		return ch.AppendBatchRequest{}, offset, err
	}
	if req.Messages, offset, err = readMessages(body, offset, version); err != nil {
		return ch.AppendBatchRequest{}, offset, err
	}
	if req.TraceID, offset, err = readString(body, offset); err != nil {
		return ch.AppendBatchRequest{}, offset, err
	}
	var channelKey ch.ChannelKey
	if channelKey, offset, err = readChannelKey(body, offset); err != nil {
		return ch.AppendBatchRequest{}, offset, err
	}
	req.ChannelKey = string(channelKey)
	if req.Attempt, offset, err = readInt(body, offset, "append batch attempt"); err != nil {
		return ch.AppendBatchRequest{}, offset, err
	}
	var commitMode byte
	if commitMode, offset, err = readByte(body, offset, "append batch commit mode"); err != nil {
		return ch.AppendBatchRequest{}, offset, err
	}
	req.CommitMode = ch.CommitMode(commitMode)
	if req.ExpectedChannelEpoch, offset, err = readUvarint(body, offset); err != nil {
		return ch.AppendBatchRequest{}, offset, err
	}
	if req.ExpectedLeaderEpoch, offset, err = readUvarint(body, offset); err != nil {
		return ch.AppendBatchRequest{}, offset, err
	}
	if req.OmitResultPayload, offset, err = readBool(body, offset, "append batch omit result payload"); err != nil {
		return ch.AppendBatchRequest{}, offset, err
	}
	if version >= legacyCodecVersionV7 {
		if req.ServerAllocatedMessageIDs, offset, err = readBool(body, offset, "append batch server allocated message ids"); err != nil {
			return ch.AppendBatchRequest{}, offset, err
		}
	}
	if version >= appendRouteCodecVersion {
		if req.ExpectedRouteGeneration, offset, err = readUvarint(body, offset); err != nil {
			return ch.AppendBatchRequest{}, offset, err
		}
		if req.ExpectedRouteGeneration == 0 {
			return ch.AppendBatchRequest{}, offset, errInvalidCodecFrame
		}
	}
	return req, offset, nil
}

func appendLastVisibleRequest(dst []byte, req LastVisibleRequest, version uint8) []byte {
	dst = appendChannelID(dst, req.ChannelID)
	dst = appendUvarint(dst, req.VisibleAfterSeq)
	dst = appendUvarint(dst, uint64(req.ExpectedLeader))
	dst = appendUvarint(dst, req.ExpectedChannelEpoch)
	dst = appendUvarint(dst, req.ExpectedLeaderEpoch)
	if version < legacyCodecVersionV7 {
		return dst
	}
	dst = appendString(dst, req.HeadUID)
	return appendUvarint(dst, uint64(req.ExpectedMinISR))
}

func readLastVisibleRequest(body []byte, offset int, version uint8) (LastVisibleRequest, int, error) {
	var req LastVisibleRequest
	var err error
	var expectedLeader uint64
	if req.ChannelID, offset, err = readChannelID(body, offset); err != nil {
		return LastVisibleRequest{}, offset, err
	}
	if req.VisibleAfterSeq, offset, err = readUvarint(body, offset); err != nil {
		return LastVisibleRequest{}, offset, err
	}
	if expectedLeader, offset, err = readUvarint(body, offset); err != nil {
		return LastVisibleRequest{}, offset, err
	}
	req.ExpectedLeader = ch.NodeID(expectedLeader)
	if req.ExpectedChannelEpoch, offset, err = readUvarint(body, offset); err != nil {
		return LastVisibleRequest{}, offset, err
	}
	if req.ExpectedLeaderEpoch, offset, err = readUvarint(body, offset); err != nil {
		return LastVisibleRequest{}, offset, err
	}
	if version < legacyCodecVersionV7 {
		return req, offset, nil
	}
	if req.HeadUID, offset, err = readString(body, offset); err != nil {
		return LastVisibleRequest{}, offset, err
	}
	var minISR uint64
	if minISR, offset, err = readUvarint(body, offset); err != nil {
		return LastVisibleRequest{}, offset, err
	}
	if minISR > uint64(maxInt()) {
		return LastVisibleRequest{}, offset, fmt.Errorf("channels: last visible min ISR overflow")
	}
	req.ExpectedMinISR = int(minISR)
	return req, offset, nil
}

func appendConversationHeadsRequest(dst []byte, req ConversationHeadsRequest, version uint8) []byte {
	dst = appendString(dst, req.UID)
	dst = appendSliceHeader(dst, len(req.Items), req.Items == nil)
	for _, item := range req.Items {
		dst = appendChannelID(dst, item.ChannelID)
		dst = appendUvarint(dst, item.RetentionThroughSeq)
		dst = appendUvarint(dst, uint64(item.ExpectedLeader))
		dst = appendUvarint(dst, item.ExpectedChannelEpoch)
		dst = appendUvarint(dst, item.ExpectedLeaderEpoch)
		dst = appendUvarint(dst, uint64(item.ExpectedMinISR))
		if version >= legacyCodecVersionV10 {
			dst = appendUvarint(dst, item.Badge.AfterSeq)
			dst = appendBool(dst, item.Badge.KeepUnread != nil)
			if item.Badge.KeepUnread != nil {
				dst = appendUvarint(dst, *item.Badge.KeepUnread)
			}
		}
	}
	return dst
}

func readConversationHeadsRequest(body []byte, offset int, version uint8) (ConversationHeadsRequest, int, error) {
	return readConversationHeadsRequestWithLease(body, offset, version, nil)
}

func readConversationHeadsRequestWithLease(body []byte, offset int, version uint8, lease *readpool.Lease) (ConversationHeadsRequest, int, error) {
	var req ConversationHeadsRequest
	var err error
	var arena rpcDecodeArena
	defer arena.release()
	rawUID, next, err := readBytes(body, offset, "string")
	if err != nil {
		return ConversationHeadsRequest{}, offset, err
	}
	offset = next
	nilSlice, count, next, err := readSliceHeader(body, offset, "conversation head requests")
	if err != nil {
		return ConversationHeadsRequest{}, offset, err
	}
	offset = next
	if nilSlice {
		req.UID = string(rawUID)
		return req, offset, nil
	}
	arena.prepareStrings(count+1, len(rawUID)+count*16)
	arena.assignString(&req.UID, rawUID)
	req.Items = convHeadRequestSlicePool.MakeLen(lease, count)
	for index := range req.Items {
		item := &req.Items[index]
		if offset, err = readChannelIDIntoArena(&item.ChannelID, body, offset, &arena); err != nil {
			return ConversationHeadsRequest{}, offset, err
		}
		if item.RetentionThroughSeq, offset, err = readUvarint(body, offset); err != nil {
			return ConversationHeadsRequest{}, offset, err
		}
		var leader uint64
		if leader, offset, err = readUvarint(body, offset); err != nil {
			return ConversationHeadsRequest{}, offset, err
		}
		item.ExpectedLeader = ch.NodeID(leader)
		if item.ExpectedChannelEpoch, offset, err = readUvarint(body, offset); err != nil {
			return ConversationHeadsRequest{}, offset, err
		}
		if item.ExpectedLeaderEpoch, offset, err = readUvarint(body, offset); err != nil {
			return ConversationHeadsRequest{}, offset, err
		}
		var minISR uint64
		if minISR, offset, err = readUvarint(body, offset); err != nil {
			return ConversationHeadsRequest{}, offset, err
		}
		if minISR > uint64(maxInt()) {
			return ConversationHeadsRequest{}, offset, fmt.Errorf("channels: conversation head min ISR overflow")
		}
		item.ExpectedMinISR = int(minISR)
		if version >= legacyCodecVersionV10 {
			if item.Badge.AfterSeq, offset, err = readUvarint(body, offset); err != nil {
				return ConversationHeadsRequest{}, offset, err
			}
			var hasLimit bool
			if hasLimit, offset, err = readBool(body, offset, "unread limit"); err != nil {
				return ConversationHeadsRequest{}, offset, err
			}
			if hasLimit {
				var limit uint64
				if limit, offset, err = readUvarint(body, offset); err != nil {
					return ConversationHeadsRequest{}, offset, err
				}
				item.Badge.KeepUnread = &limit
			}
		}
	}
	arena.flushStrings()
	return req, offset, nil
}

func appendAppendBatchResult(dst []byte, result ch.AppendBatchResult, version uint8) []byte {
	dst = appendSliceHeader(dst, len(result.Items), result.Items == nil)
	for _, item := range result.Items {
		dst = appendOptionalRPCApplicationError(dst, item.Err)
		dst = appendUvarint(dst, item.MessageID)
		dst = appendUvarint(dst, item.MessageSeq)
		dst = appendMessage(dst, item.Message, version)
	}
	return dst
}

func readAppendBatchResult(body []byte, offset int, version uint8) (ch.AppendBatchResult, int, error) {
	nilSlice, count, next, err := readSliceHeader(body, offset, "append batch result")
	if err != nil {
		return ch.AppendBatchResult{}, offset, err
	}
	offset = next
	if nilSlice {
		return ch.AppendBatchResult{}, offset, nil
	}
	items := make([]ch.AppendBatchItemResult, count)
	for i := range items {
		if items[i].Err, offset, err = readOptionalRPCApplicationError(body, offset); err != nil {
			return ch.AppendBatchResult{}, offset, err
		}
		if items[i].MessageID, offset, err = readUvarint(body, offset); err != nil {
			return ch.AppendBatchResult{}, offset, err
		}
		if items[i].MessageSeq, offset, err = readUvarint(body, offset); err != nil {
			return ch.AppendBatchResult{}, offset, err
		}
		if items[i].Message, offset, err = readMessage(body, offset, version); err != nil {
			return ch.AppendBatchResult{}, offset, err
		}
	}
	return ch.AppendBatchResult{Items: items}, offset, nil
}

func appendLastVisibleResponse(dst []byte, resp LastVisibleResponse, version uint8) []byte {
	dst = appendBool(dst, resp.Found)
	if resp.Found {
		dst = appendMessage(dst, resp.Message, version)
	}
	if version < legacyCodecVersionV7 {
		return dst
	}
	dst = appendUvarint(dst, resp.ReadThroughSeq)
	dst = appendUvarint(dst, resp.RetentionThroughSeq)
	dst = appendUvarint(dst, resp.CurrentUserLastSendSeq)
	return dst
}

func readLastVisibleResponse(body []byte, offset int, version uint8) (LastVisibleResponse, int, error) {
	return readLastVisibleResponseExpected(body, offset, version, "", "")
}

func readLastVisibleResponseExpected(body []byte, offset int, version uint8, expectedChannelID string, expectedFromUID string) (LastVisibleResponse, int, error) {
	var resp LastVisibleResponse
	var err error
	if resp.Found, offset, err = readBool(body, offset, "last visible found"); err != nil {
		return LastVisibleResponse{}, offset, err
	}
	if resp.Found {
		if resp.Message, offset, err = readMessageExpected(body, offset, version, expectedChannelID, "", expectedFromUID); err != nil {
			return LastVisibleResponse{}, offset, err
		}
	}
	if version < legacyCodecVersionV7 {
		return resp, offset, nil
	}
	if resp.ReadThroughSeq, offset, err = readUvarint(body, offset); err != nil {
		return LastVisibleResponse{}, offset, err
	}
	if resp.RetentionThroughSeq, offset, err = readUvarint(body, offset); err != nil {
		return LastVisibleResponse{}, offset, err
	}
	if resp.CurrentUserLastSendSeq, offset, err = readUvarint(body, offset); err != nil {
		return LastVisibleResponse{}, offset, err
	}
	return resp, offset, nil
}

func appendConversationHeadsResponse(dst []byte, resp ConversationHeadsResponse, version uint8) []byte {
	dst = appendSliceHeader(dst, len(resp.Items), resp.Items == nil)
	for _, item := range resp.Items {
		dst = appendOptionalRPCApplicationError(dst, readRPCTransportError(item.Err))
		dst = appendLastVisibleResponse(dst, lastVisibleResponseFromHead(item.Head), version)
		if version >= legacyCodecVersionV10 {
			dst = appendUvarint(dst, item.Head.NonBusinessUnread)
			dst = appendUvarint(dst, item.Head.UnreadBoundary)
			dst = appendBool(dst, item.Head.BoundaryComputed)
		}
	}
	return dst
}

func readConversationHeadsResponse(body []byte, offset int, version uint8) (ConversationHeadsResponse, int, error) {
	return readConversationHeadsResponseWithHints(body, offset, version, nil, nil)
}

func readConversationHeadsResponseWithHints(body []byte, offset int, version uint8, hints []ConversationHeadRequest, lease *readpool.Lease) (ConversationHeadsResponse, int, error) {
	nilSlice, count, next, err := readSliceHeader(body, offset, "conversation head results")
	if err != nil {
		return ConversationHeadsResponse{}, offset, err
	}
	offset = next
	if nilSlice {
		return ConversationHeadsResponse{}, offset, nil
	}
	response := ConversationHeadsResponse{Items: convHeadResultSlicePool.MakeLen(lease, count)}
	var arena rpcDecodeArena
	defer arena.release()
	arena.init(lease, count)
	for index := range response.Items {
		item := &response.Items[index]
		if item.Err, offset, err = readOptionalRPCApplicationError(body, offset); err != nil {
			return ConversationHeadsResponse{}, offset, err
		}
		var expectedChannelID string
		if index < len(hints) {
			expectedChannelID = hints[index].ChannelID.ID
		}
		if offset, err = readConversationHeadInto(&item.Head, body, offset, version, expectedChannelID, &arena); err != nil {
			return ConversationHeadsResponse{}, offset, err
		}
		if version >= legacyCodecVersionV10 {
			head := &item.Head
			if head.NonBusinessUnread, offset, err = readUvarint(body, offset); err != nil {
				return ConversationHeadsResponse{}, offset, err
			}
			if head.UnreadBoundary, offset, err = readUvarint(body, offset); err != nil {
				return ConversationHeadsResponse{}, offset, err
			}
			if head.BoundaryComputed, offset, err = readBool(body, offset, "unread boundary"); err != nil {
				return ConversationHeadsResponse{}, offset, err
			}
		}
	}
	arena.flushStrings()
	return response, offset, nil
}

func readConversationHeadInto(head *ConversationHead, body []byte, offset int, version uint8, expectedChannelID string, arena *rpcDecodeArena) (int, error) {
	var err error
	if head.Found, offset, err = readBool(body, offset, "last visible found"); err != nil {
		return offset, err
	}
	if head.Found {
		if offset, err = readMessageIntoArena(&head.Message, body, offset, version, expectedChannelID, "", arena); err != nil {
			return offset, err
		}
	}
	if version < legacyCodecVersionV7 {
		return offset, nil
	}
	if head.ReadThroughSeq, offset, err = readUvarint(body, offset); err != nil {
		return offset, err
	}
	if head.RetentionThroughSeq, offset, err = readUvarint(body, offset); err != nil {
		return offset, err
	}
	if head.CurrentUserLastSendSeq, offset, err = readUvarint(body, offset); err != nil {
		return offset, err
	}
	return offset, nil
}

func appendCommittedReadsRequest(dst []byte, req CommittedReadsRequest) []byte {
	dst = appendSliceHeader(dst, len(req.Items), req.Items == nil)
	for _, item := range req.Items {
		dst = appendChannelID(dst, item.ChannelID)
		dst = appendUvarint(dst, item.Request.FromSeq)
		dst = appendUvarint(dst, item.Request.MaxSeq)
		dst = appendUvarint(dst, item.Request.MinSeq)
		dst = appendVarint(dst, int64(item.Request.Limit))
		dst = appendVarint(dst, int64(item.Request.MaxBytes))
		dst = appendBool(dst, item.Request.Reverse)
		dst = appendUvarint(dst, item.RetentionThroughSeq)
		dst = appendUvarint(dst, uint64(item.ExpectedLeader))
		dst = appendUvarint(dst, item.ExpectedChannelEpoch)
		dst = appendUvarint(dst, item.ExpectedLeaderEpoch)
		dst = appendVarint(dst, int64(item.ExpectedMinISR))
	}
	// Keep range-only requests byte-for-byte compatible with older nodes.
	// Older decoders reject the extension, never execute an unfiltered lookup.
	hasLookup := false
	for _, item := range req.Items {
		hasLookup = hasLookup || item.Request.MessageID != 0 || item.Request.ClientMsgNo != ""
	}
	if hasLookup {
		dst = appendUvarint(dst, 1)
		for _, item := range req.Items {
			dst = appendUvarint(dst, item.Request.MessageID)
			dst = appendString(dst, item.Request.ClientMsgNo)
		}
	}
	return dst
}

func readCommittedReadsRequest(body []byte, offset int) (CommittedReadsRequest, int, error) {
	return readCommittedReadsRequestWithLease(body, offset, nil)
}

func readCommittedReadsRequestWithLease(body []byte, offset int, lease *readpool.Lease) (CommittedReadsRequest, int, error) {
	nilSlice, count, next, err := readSliceHeader(body, offset, "committed read requests")
	if err != nil {
		return CommittedReadsRequest{}, offset, err
	}
	offset = next
	if nilSlice {
		return CommittedReadsRequest{}, offset, nil
	}
	request := CommittedReadsRequest{Items: committedReadRequestSlicePool.MakeLen(lease, count)}
	var arena rpcDecodeArena
	defer arena.release()
	arena.prepareStrings(count, count*16)
	for index := range request.Items {
		item := &request.Items[index]
		if offset, err = readChannelIDIntoArena(&item.ChannelID, body, offset, &arena); err != nil {
			return CommittedReadsRequest{}, offset, err
		}
		if item.Request.FromSeq, offset, err = readUvarint(body, offset); err != nil {
			return CommittedReadsRequest{}, offset, err
		}
		if item.Request.MaxSeq, offset, err = readUvarint(body, offset); err != nil {
			return CommittedReadsRequest{}, offset, err
		}
		if item.Request.MinSeq, offset, err = readUvarint(body, offset); err != nil {
			return CommittedReadsRequest{}, offset, err
		}
		if item.Request.Limit, offset, err = readInt(body, offset, "committed read limit"); err != nil {
			return CommittedReadsRequest{}, offset, err
		}
		if item.Request.MaxBytes, offset, err = readInt(body, offset, "committed read max bytes"); err != nil {
			return CommittedReadsRequest{}, offset, err
		}
		if item.Request.Reverse, offset, err = readBool(body, offset, "committed read reverse"); err != nil {
			return CommittedReadsRequest{}, offset, err
		}
		if item.RetentionThroughSeq, offset, err = readUvarint(body, offset); err != nil {
			return CommittedReadsRequest{}, offset, err
		}
		var leader uint64
		if leader, offset, err = readUvarint(body, offset); err != nil {
			return CommittedReadsRequest{}, offset, err
		}
		item.ExpectedLeader = ch.NodeID(leader)
		if item.ExpectedChannelEpoch, offset, err = readUvarint(body, offset); err != nil {
			return CommittedReadsRequest{}, offset, err
		}
		if item.ExpectedLeaderEpoch, offset, err = readUvarint(body, offset); err != nil {
			return CommittedReadsRequest{}, offset, err
		}
		if item.ExpectedMinISR, offset, err = readInt(body, offset, "committed read min ISR"); err != nil {
			return CommittedReadsRequest{}, offset, err
		}
	}
	if offset < len(body) {
		var extension uint64
		extension, offset, err = readUvarint(body, offset)
		if err != nil || extension != 1 {
			return CommittedReadsRequest{}, offset, fmt.Errorf("channels: invalid indexed-read extension")
		}
		for i := range request.Items {
			r := &request.Items[i].Request
			if r.MessageID, offset, err = readUvarint(body, offset); err != nil {
				return CommittedReadsRequest{}, offset, err
			}
			var rawCMN []byte
			if rawCMN, offset, err = readBytes(body, offset, "string"); err != nil {
				return CommittedReadsRequest{}, offset, err
			}
			if (r.MessageID != 0 && len(rawCMN) > 0) || len(rawCMN) > 1024 {
				return CommittedReadsRequest{}, offset, fmt.Errorf("channels: invalid indexed-read selector")
			}
			arena.assignString(&r.ClientMsgNo, rawCMN)
		}
	}
	arena.flushStrings()
	return request, offset, nil
}

func appendCommittedReadsResponse(dst []byte, resp CommittedReadsResponse, version uint8) []byte {
	dst = appendSliceHeader(dst, len(resp.Items), resp.Items == nil)
	for _, item := range resp.Items {
		dst = appendOptionalRPCApplicationError(dst, readRPCTransportError(item.Err))
		dst = appendMessages(dst, item.Read.Messages, version)
		dst = appendUvarint(dst, item.Read.NextSeq)
	}
	return dst
}

func readCommittedReadsResponse(body []byte, offset int, version uint8) (CommittedReadsResponse, int, error) {
	return readCommittedReadsResponseWithHints(body, offset, version, nil, nil)
}

func readCommittedReadsResponseWithHints(body []byte, offset int, version uint8, hints []CommittedReadRequest, lease *readpool.Lease) (CommittedReadsResponse, int, error) {
	nilSlice, count, next, err := readSliceHeader(body, offset, "committed read results")
	if err != nil {
		return CommittedReadsResponse{}, offset, err
	}
	offset = next
	if nilSlice {
		return CommittedReadsResponse{}, offset, nil
	}
	response := CommittedReadsResponse{Items: committedReadResultSlicePool.MakeLen(lease, count)}
	var arena rpcDecodeArena
	defer arena.release()
	arena.init(lease, count)
	for index := range response.Items {
		item := &response.Items[index]
		if item.Err, offset, err = readOptionalRPCApplicationError(body, offset); err != nil {
			return CommittedReadsResponse{}, offset, err
		}
		var expectedChannelID string
		if index < len(hints) {
			expectedChannelID = hints[index].ChannelID.ID
		}
		if item.Read.Messages, offset, err = readMessagesArena(body, offset, version, expectedChannelID, &arena); err != nil {
			return CommittedReadsResponse{}, offset, err
		}
		if item.Read.NextSeq, offset, err = readUvarint(body, offset); err != nil {
			return CommittedReadsResponse{}, offset, err
		}
	}
	arena.flushStrings()
	return response, offset, nil
}

func appendChannelKey(dst []byte, key ch.ChannelKey) []byte {
	return appendString(dst, string(key))
}

func readChannelKey(body []byte, offset int) (ch.ChannelKey, int, error) {
	value, next, err := readString(body, offset)
	return ch.ChannelKey(value), next, err
}

func appendChannelID(dst []byte, id ch.ChannelID) []byte {
	dst = appendString(dst, id.ID)
	return append(dst, id.Type)
}

func readChannelID(body []byte, offset int) (ch.ChannelID, int, error) {
	id, next, err := readString(body, offset)
	if err != nil {
		return ch.ChannelID{}, offset, err
	}
	offset = next
	channelType, next, err := readByte(body, offset, "channel type")
	if err != nil {
		return ch.ChannelID{}, offset, err
	}
	return ch.ChannelID{ID: id, Type: channelType}, next, nil
}

func readChannelIDIntoArena(dst *ch.ChannelID, body []byte, offset int, arena *rpcDecodeArena) (int, error) {
	rawID, next, err := readBytes(body, offset, "string")
	if err != nil {
		return offset, err
	}
	channelType, next, err := readByte(body, next, "channel type")
	if err != nil {
		return offset, err
	}
	dst.Type = channelType
	arena.assignString(&dst.ID, rawID)
	return next, nil
}

func appendMessage(dst []byte, msg ch.Message, version uint8) []byte {
	dst = appendUvarint(dst, msg.MessageID)
	dst = appendUvarint(dst, msg.MessageSeq)
	dst = appendString(dst, msg.ChannelID)
	dst = append(dst, msg.ChannelType)
	dst = appendString(dst, msg.FromUID)
	dst = appendString(dst, msg.ClientMsgNo)
	dst = appendVarint(dst, msg.ServerTimestampMS)
	dst = append(dst, msg.Setting)
	dst = appendString(dst, msg.TraceID)
	dst = appendChannelKey(dst, ch.ChannelKey(msg.ChannelKey))
	dst = appendOptionalBytes(dst, msg.Payload)
	if version >= legacyCodecVersionV8 {
		dst = appendBool(dst, msg.RedDot)
		dst = appendBool(dst, msg.SyncOnce)
	}
	if version >= legacyCodecVersionV9 {
		dst = appendUvarint(dst, uint64(msg.Expire))
	}
	if version >= codecVersion {
		dst = appendBytes(dst, msg.PublicationMetadata)
	}
	return dst
}

func readMessage(body []byte, offset int, version uint8) (ch.Message, int, error) {
	return readMessageExpected(body, offset, version, "", "", "")
}

func readMessageExpected(body []byte, offset int, version uint8, expectedChannelID, expectedChannelKey, expectedFromUID string) (ch.Message, int, error) {
	var msg ch.Message
	var err error
	if msg.MessageID, offset, err = readUvarint(body, offset); err != nil {
		return ch.Message{}, offset, err
	}
	if msg.MessageSeq, offset, err = readUvarint(body, offset); err != nil {
		return ch.Message{}, offset, err
	}
	if msg.ChannelID, offset, err = readStringMatch(body, offset, expectedChannelID); err != nil {
		return ch.Message{}, offset, err
	}
	if msg.ChannelType, offset, err = readByte(body, offset, "message channel type"); err != nil {
		return ch.Message{}, offset, err
	}
	if msg.FromUID, offset, err = readStringMatch(body, offset, expectedFromUID); err != nil {
		return ch.Message{}, offset, err
	}
	if msg.ClientMsgNo, offset, err = readString(body, offset); err != nil {
		return ch.Message{}, offset, err
	}
	switch version {
	case legacyCodecVersionV3:
		return readMessageV3LegacyRemainder(body, offset, msg, expectedChannelKey)
	case legacyCodecVersionV4:
		return readMessageV4Remainder(body, offset, msg, expectedChannelKey)
	case legacyCodecVersionV5, legacyCodecVersionV6, legacyCodecVersionV7:
		return readMessageV5Remainder(body, offset, msg, expectedChannelKey)
	case legacyCodecVersionV8, legacyCodecVersionV9, legacyCodecVersionV10, codecVersion, appendRouteCodecVersion:
		msg, offset, err = readMessageV5Remainder(body, offset, msg, expectedChannelKey)
		if err == nil {
			msg.RedDot, offset, err = readBool(body, offset, "red dot")
		}
		if err == nil {
			msg.SyncOnce, offset, err = readBool(body, offset, "sync once")
		}
		if err == nil && version >= legacyCodecVersionV9 {
			msg.Expire, offset, err = readExpiry(body, offset)
		}
		if err == nil && version >= codecVersion {
			msg.PublicationMetadata, offset, err = readPublicationMetadata(body, offset)
		}
		return msg, offset, err
	default:
		return ch.Message{}, offset, fmt.Errorf("channels: unsupported message codec version %d", version)
	}
}

func readMessageV5Remainder(body []byte, offset int, msg ch.Message, expectedChannelKey string) (ch.Message, int, error) {
	var err error
	if msg.ServerTimestampMS, offset, err = readInt64(body, offset, "message server timestamp ms"); err != nil {
		return ch.Message{}, offset, err
	}
	if msg.Setting, offset, err = readByte(body, offset, "message setting"); err != nil {
		return ch.Message{}, offset, err
	}
	if msg.TraceID, offset, err = readString(body, offset); err != nil {
		return ch.Message{}, offset, err
	}
	return readMessageV3AfterTrace(body, offset, msg, expectedChannelKey)
}

func readMessageV4Remainder(body []byte, offset int, msg ch.Message, expectedChannelKey string) (ch.Message, int, error) {
	var err error
	if msg.ServerTimestampMS, offset, err = readInt64(body, offset, "message server timestamp ms"); err != nil {
		return ch.Message{}, offset, err
	}
	if msg.TraceID, offset, err = readString(body, offset); err != nil {
		return ch.Message{}, offset, err
	}
	return readMessageV3AfterTrace(body, offset, msg, expectedChannelKey)
}

// readMessageV3LegacyRemainder decodes the original v3 message tail used before
// ServerTimestampMS was inserted, which keeps rolling upgrades from misreading
// old v3 frames.
func readMessageV3LegacyRemainder(body []byte, offset int, msg ch.Message, expectedChannelKey string) (ch.Message, int, error) {
	var err error
	if msg.TraceID, offset, err = readString(body, offset); err != nil {
		return ch.Message{}, offset, err
	}
	return readMessageV3AfterTrace(body, offset, msg, expectedChannelKey)
}

func readMessageV3AfterTrace(body []byte, offset int, msg ch.Message, expectedChannelKey string) (ch.Message, int, error) {
	var err error
	if msg.ChannelKey, offset, err = readStringMatch(body, offset, expectedChannelKey); err != nil {
		return ch.Message{}, offset, err
	}
	if msg.Payload, offset, err = readOptionalBytes(body, offset, "message payload"); err != nil {
		return ch.Message{}, offset, err
	}
	return msg, offset, nil
}

func appendMessages(dst []byte, messages []ch.Message, version uint8) []byte {
	dst = appendSliceHeader(dst, len(messages), messages == nil)
	for _, msg := range messages {
		dst = appendMessage(dst, msg, version)
	}
	return dst
}

func readMessages(body []byte, offset int, version uint8) ([]ch.Message, int, error) {
	return readMessagesExpected(body, offset, version, "")
}

func readMessagesExpected(body []byte, offset int, version uint8, expectedChannelID string) ([]ch.Message, int, error) {
	var arena rpcDecodeArena
	defer arena.release()
	messages, next, err := readMessagesArena(body, offset, version, expectedChannelID, &arena)
	if err != nil {
		return nil, next, err
	}
	arena.flushStrings()
	return messages, next, nil
}

func readMessagesArena(body []byte, offset int, version uint8, expectedChannelID string, arena *rpcDecodeArena) ([]ch.Message, int, error) {
	nilSlice, count, next, err := readSliceHeader(body, offset, "messages")
	if err != nil {
		return nil, offset, err
	}
	offset = next
	if nilSlice {
		return nil, offset, nil
	}
	messages := arena.allocMessages(count)
	var prevChannelID = expectedChannelID
	for i := range messages {
		msg := &messages[i]
		var rawChannelKey []byte
		if rawChannelKey, offset, err = readMessageIntoArenaWithKey(msg, body, offset, version, prevChannelID, "", nil, arena); err != nil {
			return nil, offset, err
		}
		if msg.ChannelID != "" {
			prevChannelID = msg.ChannelID
		}
		if len(rawChannelKey) > 0 {
			arena.assignDedupString(&msg.ChannelKey, rawChannelKey)
		}
	}
	return messages, offset, nil
}

func readMessageIntoArena(msg *ch.Message, body []byte, offset int, version uint8, expectedChannelID, expectedChannelKey string, arena *rpcDecodeArena) (int, error) {
	rawKey, next, err := readMessageIntoArenaWithKey(msg, body, offset, version, expectedChannelID, expectedChannelKey, nil, arena)
	if err != nil {
		return next, err
	}
	if len(rawKey) > 0 {
		arena.assignString(&msg.ChannelKey, rawKey)
	}
	return next, nil
}

func readMessageIntoArenaWithKey(msg *ch.Message, body []byte, offset int, version uint8, expectedChannelID, expectedChannelKey string, prevKeyBytes []byte, arena *rpcDecodeArena) ([]byte, int, error) {
	var err error
	if msg.MessageID, offset, err = readUvarint(body, offset); err != nil {
		return nil, offset, err
	}
	if msg.MessageSeq, offset, err = readUvarint(body, offset); err != nil {
		return nil, offset, err
	}
	rawChID, next, err := readBytes(body, offset, "string")
	if err != nil {
		return nil, offset, err
	}
	offset = next
	if len(rawChID) == 0 {
		msg.ChannelID = ""
	} else if len(expectedChannelID) == len(rawChID) && string(rawChID) == expectedChannelID {
		msg.ChannelID = expectedChannelID
	} else {
		msg.ChannelID = string(rawChID)
	}
	if msg.ChannelType, offset, err = readByte(body, offset, "message channel type"); err != nil {
		return nil, offset, err
	}
	rawFromUID, next, err := readBytes(body, offset, "string")
	if err != nil {
		return nil, offset, err
	}
	offset = next
	arena.assignSender(&msg.FromUID, rawFromUID)

	rawCMN, next, err := readBytes(body, offset, "string")
	if err != nil {
		return nil, offset, err
	}
	offset = next
	arena.assignString(&msg.ClientMsgNo, rawCMN)

	switch version {
	case legacyCodecVersionV3:
		rawTrace, next, err := readBytes(body, offset, "string")
		if err != nil {
			return nil, offset, err
		}
		offset = next
		arena.assignString(&msg.TraceID, rawTrace)
		return readMessageAfterTraceArena(msg, body, offset, expectedChannelKey, prevKeyBytes, arena)
	case legacyCodecVersionV4:
		if msg.ServerTimestampMS, offset, err = readInt64(body, offset, "message server timestamp ms"); err != nil {
			return nil, offset, err
		}
		rawTrace, next, err := readBytes(body, offset, "string")
		if err != nil {
			return nil, offset, err
		}
		offset = next
		arena.assignString(&msg.TraceID, rawTrace)
		return readMessageAfterTraceArena(msg, body, offset, expectedChannelKey, prevKeyBytes, arena)
	case legacyCodecVersionV5, legacyCodecVersionV6, legacyCodecVersionV7:
		if msg.ServerTimestampMS, offset, err = readInt64(body, offset, "message server timestamp ms"); err != nil {
			return nil, offset, err
		}
		if msg.Setting, offset, err = readByte(body, offset, "message setting"); err != nil {
			return nil, offset, err
		}
		rawTrace, next, err := readBytes(body, offset, "string")
		if err != nil {
			return nil, offset, err
		}
		offset = next
		arena.assignString(&msg.TraceID, rawTrace)
		return readMessageAfterTraceArena(msg, body, offset, expectedChannelKey, prevKeyBytes, arena)
	case legacyCodecVersionV8, legacyCodecVersionV9, legacyCodecVersionV10, codecVersion, appendRouteCodecVersion:
		if msg.ServerTimestampMS, offset, err = readInt64(body, offset, "message server timestamp ms"); err != nil {
			return nil, offset, err
		}
		if msg.Setting, offset, err = readByte(body, offset, "message setting"); err != nil {
			return nil, offset, err
		}
		rawTrace, next, err := readBytes(body, offset, "string")
		if err != nil {
			return nil, offset, err
		}
		offset = next
		arena.assignString(&msg.TraceID, rawTrace)
		rawKey, nextOff, err := readMessageAfterTraceArena(msg, body, offset, expectedChannelKey, prevKeyBytes, arena)
		if err != nil {
			return nil, nextOff, err
		}
		offset = nextOff
		if msg.RedDot, offset, err = readBool(body, offset, "red dot"); err != nil {
			return nil, offset, err
		}
		if msg.SyncOnce, offset, err = readBool(body, offset, "sync once"); err != nil {
			return nil, offset, err
		}
		if version >= legacyCodecVersionV9 {
			if msg.Expire, offset, err = readExpiry(body, offset); err != nil {
				return nil, offset, err
			}
		}
		if version >= codecVersion {
			if msg.PublicationMetadata, offset, err = readPublicationMetadataArena(body, offset, arena); err != nil {
				return nil, offset, err
			}
		}
		return rawKey, offset, nil
	default:
		return nil, offset, fmt.Errorf("channels: unsupported message codec version %d", version)
	}
}

func readMessageAfterTraceArena(msg *ch.Message, body []byte, offset int, expectedChannelKey string, _ []byte, arena *rpcDecodeArena) ([]byte, int, error) {
	rawKey, next, err := readBytes(body, offset, "string")
	if err != nil {
		return nil, offset, err
	}
	offset = next
	var deferredKey []byte
	if len(rawKey) == 0 {
		msg.ChannelKey = ""
	} else if len(expectedChannelKey) == len(rawKey) && string(rawKey) == expectedChannelKey {
		msg.ChannelKey = expectedChannelKey
	} else {
		deferredKey = rawKey
	}
	if offset >= len(body) {
		return nil, offset, fmt.Errorf("channels: short message payload presence")
	}
	present := body[offset]
	offset++
	switch present {
	case 0:
		msg.Payload = nil
	case 1:
		rawPayload, nextOff, err := readBytes(body, offset, "message payload")
		if err != nil {
			return nil, offset, err
		}
		offset = nextOff
		msg.Payload = arena.copyBytes(rawPayload)
	default:
		return nil, offset, fmt.Errorf("channels: invalid message payload presence")
	}
	return deferredKey, offset, nil
}

func readPublicationMetadataArena(body []byte, offset int, arena *rpcDecodeArena) ([]byte, int, error) {
	size, next, err := readUvarint(body, offset)
	if err != nil {
		return nil, offset, err
	}
	if size > publication.MaxEncodedBytes || size > uint64(len(body)-next) {
		return nil, offset, errPublicationMetadata
	}
	if size == 0 {
		return nil, next, nil
	}
	end := next + int(size)
	value := body[next:end]
	if err := publication.Validate(value); err != nil {
		return nil, offset, errPublicationMetadata
	}
	return arena.copyBytes(value), end, nil
}

func appendMetaPtr(dst []byte, meta *ch.Meta, version uint8) []byte {
	if meta == nil {
		return append(dst, 0)
	}
	dst = append(dst, 1)
	return appendMeta(dst, *meta, version)
}

func readMetaPtr(body []byte, offset int, version uint8) (*ch.Meta, int, error) {
	present, next, err := readByte(body, offset, "meta presence")
	if err != nil {
		return nil, offset, err
	}
	offset = next
	if present == 0 {
		return nil, offset, nil
	}
	if present != 1 {
		return nil, offset, fmt.Errorf("channels: invalid meta presence")
	}
	meta, next, err := readMeta(body, offset, version)
	if err != nil {
		return nil, offset, err
	}
	return &meta, next, nil
}

func appendMeta(dst []byte, meta ch.Meta, version uint8) []byte {
	dst = appendChannelKey(dst, meta.Key)
	dst = appendChannelID(dst, meta.ID)
	dst = appendUvarint(dst, meta.Epoch)
	dst = appendUvarint(dst, meta.LeaderEpoch)
	dst = appendUvarint(dst, uint64(meta.Leader))
	dst = appendNodeIDs(dst, meta.Replicas)
	dst = appendNodeIDs(dst, meta.ISR)
	dst = appendVarint(dst, int64(meta.MinISR))
	dst = appendTime(dst, meta.LeaseUntil)
	dst = append(dst, byte(meta.Status))
	if version >= legacyCodecVersionV6 {
		dst = appendUvarint(dst, meta.RetentionThroughSeq)
		dst = appendString(dst, meta.WriteFence.Token)
		dst = appendUvarint(dst, meta.WriteFence.Version)
		dst = append(dst, byte(meta.WriteFence.Reason))
		dst = appendTime(dst, meta.WriteFence.Until)
	}
	return dst
}

func readMeta(body []byte, offset int, version uint8) (ch.Meta, int, error) {
	var meta ch.Meta
	var err error
	if meta.Key, offset, err = readChannelKey(body, offset); err != nil {
		return ch.Meta{}, offset, err
	}
	if meta.ID, offset, err = readChannelID(body, offset); err != nil {
		return ch.Meta{}, offset, err
	}
	if meta.Epoch, offset, err = readUvarint(body, offset); err != nil {
		return ch.Meta{}, offset, err
	}
	if meta.LeaderEpoch, offset, err = readUvarint(body, offset); err != nil {
		return ch.Meta{}, offset, err
	}
	var leader uint64
	if leader, offset, err = readUvarint(body, offset); err != nil {
		return ch.Meta{}, offset, err
	}
	meta.Leader = ch.NodeID(leader)
	if meta.Replicas, offset, err = readNodeIDs(body, offset); err != nil {
		return ch.Meta{}, offset, err
	}
	if meta.ISR, offset, err = readNodeIDs(body, offset); err != nil {
		return ch.Meta{}, offset, err
	}
	if meta.MinISR, offset, err = readInt(body, offset, "meta min isr"); err != nil {
		return ch.Meta{}, offset, err
	}
	if meta.LeaseUntil, offset, err = readTime(body, offset); err != nil {
		return ch.Meta{}, offset, err
	}
	var status byte
	if status, offset, err = readByte(body, offset, "meta status"); err != nil {
		return ch.Meta{}, offset, err
	}
	meta.Status = ch.Status(status)
	if version < legacyCodecVersionV6 {
		return meta, offset, nil
	}
	if meta.RetentionThroughSeq, offset, err = readUvarint(body, offset); err != nil {
		return ch.Meta{}, offset, err
	}
	if meta.WriteFence.Token, offset, err = readString(body, offset); err != nil {
		return ch.Meta{}, offset, err
	}
	if meta.WriteFence.Version, offset, err = readUvarint(body, offset); err != nil {
		return ch.Meta{}, offset, err
	}
	var reason byte
	if reason, offset, err = readByte(body, offset, "meta write fence reason"); err != nil {
		return ch.Meta{}, offset, err
	}
	meta.WriteFence.Reason = ch.WriteFenceReason(reason)
	if meta.WriteFence.Until, offset, err = readTime(body, offset); err != nil {
		return ch.Meta{}, offset, err
	}
	return meta, offset, nil
}

func appendNodeIDs(dst []byte, ids []ch.NodeID) []byte {
	dst = appendSliceHeader(dst, len(ids), ids == nil)
	for _, id := range ids {
		dst = appendUvarint(dst, uint64(id))
	}
	return dst
}

func readNodeIDs(body []byte, offset int) ([]ch.NodeID, int, error) {
	nilSlice, count, next, err := readSliceHeader(body, offset, "node ids")
	if err != nil {
		return nil, offset, err
	}
	offset = next
	if nilSlice {
		return nil, offset, nil
	}
	ids := make([]ch.NodeID, count)
	for i := range ids {
		var value uint64
		if value, offset, err = readUvarint(body, offset); err != nil {
			return nil, offset, err
		}
		ids[i] = ch.NodeID(value)
	}
	return ids, offset, nil
}

func appendRecords(dst []byte, records []ch.Record, version uint8) []byte {
	dst = appendSliceHeader(dst, len(records), records == nil)
	for _, record := range records {
		dst = appendRecord(dst, record, version)
	}
	return dst
}

func readRecords(body []byte, offset int, version uint8) ([]ch.Record, int, error) {
	nilSlice, count, next, err := readSliceHeader(body, offset, "records")
	if err != nil {
		return nil, offset, err
	}
	offset = next
	if nilSlice {
		return nil, offset, nil
	}
	records := make([]ch.Record, count)
	for i := range records {
		if records[i], offset, err = readRecord(body, offset, version); err != nil {
			return nil, offset, err
		}
	}
	return records, offset, nil
}

func appendRecord(dst []byte, record ch.Record, version uint8) []byte {
	dst = appendUvarint(dst, record.ID)
	dst = appendUvarint(dst, record.Index)
	dst = appendUvarint(dst, record.Epoch)
	dst = appendString(dst, record.FromUID)
	dst = appendString(dst, record.ClientMsgNo)
	dst = appendVarint(dst, record.ServerTimestampMS)
	dst = append(dst, record.Setting)
	dst = appendOptionalBytes(dst, record.Payload)
	dst = appendVarint(dst, int64(record.SizeBytes))
	if version >= legacyCodecVersionV8 {
		dst = appendBool(dst, record.RedDot)
		dst = appendBool(dst, record.SyncOnce)
	}
	if version >= legacyCodecVersionV9 {
		dst = appendUvarint(dst, uint64(record.Expire))
	}
	if version >= codecVersion {
		dst = appendBytes(dst, record.PublicationMetadata)
	}
	return dst
}

func readRecord(body []byte, offset int, version uint8) (ch.Record, int, error) {
	var record ch.Record
	var err error
	if record.ID, offset, err = readUvarint(body, offset); err != nil {
		return ch.Record{}, offset, err
	}
	if record.Index, offset, err = readUvarint(body, offset); err != nil {
		return ch.Record{}, offset, err
	}
	if record.Epoch, offset, err = readUvarint(body, offset); err != nil {
		return ch.Record{}, offset, err
	}
	switch version {
	case legacyCodecVersionV3:
		return readRecordV3LegacyRemainder(body, offset, record)
	case legacyCodecVersionV4:
		return readRecordV4Remainder(body, offset, record)
	case legacyCodecVersionV5, legacyCodecVersionV6, legacyCodecVersionV7:
		return readRecordV5Remainder(body, offset, record)
	case legacyCodecVersionV8, legacyCodecVersionV9, legacyCodecVersionV10, codecVersion, appendRouteCodecVersion:
		record, offset, err = readRecordV5Remainder(body, offset, record)
		if err == nil {
			record.RedDot, offset, err = readBool(body, offset, "red dot")
		}
		if err == nil {
			record.SyncOnce, offset, err = readBool(body, offset, "sync once")
		}
		if err == nil && version >= legacyCodecVersionV9 {
			record.Expire, offset, err = readExpiry(body, offset)
		}
		if err == nil && version >= codecVersion {
			record.PublicationMetadata, offset, err = readPublicationMetadata(body, offset)
		}
		return record, offset, err
	default:
		return ch.Record{}, offset, fmt.Errorf("channels: unsupported record codec version %d", version)
	}
}

func readRecordV5Remainder(body []byte, offset int, record ch.Record) (ch.Record, int, error) {
	var err error
	if record.FromUID, offset, err = readString(body, offset); err != nil {
		return ch.Record{}, offset, err
	}
	if record.ClientMsgNo, offset, err = readString(body, offset); err != nil {
		return ch.Record{}, offset, err
	}
	if record.ServerTimestampMS, offset, err = readInt64(body, offset, "record server timestamp ms"); err != nil {
		return ch.Record{}, offset, err
	}
	if record.Setting, offset, err = readByte(body, offset, "record setting"); err != nil {
		return ch.Record{}, offset, err
	}
	return readRecordV3PayloadAndSize(body, offset, record)
}

func readRecordV4Remainder(body []byte, offset int, record ch.Record) (ch.Record, int, error) {
	var err error
	if record.FromUID, offset, err = readString(body, offset); err != nil {
		return ch.Record{}, offset, err
	}
	if record.ClientMsgNo, offset, err = readString(body, offset); err != nil {
		return ch.Record{}, offset, err
	}
	if record.ServerTimestampMS, offset, err = readInt64(body, offset, "record server timestamp ms"); err != nil {
		return ch.Record{}, offset, err
	}
	return readRecordV3PayloadAndSize(body, offset, record)
}

// readRecordV3LegacyRemainder decodes the original v3 record tail used before
// conversation display fields were inserted, so old pull responses stay valid
// during rolling upgrades.
func readRecordV3LegacyRemainder(body []byte, offset int, record ch.Record) (ch.Record, int, error) {
	return readRecordV3PayloadAndSize(body, offset, record)
}

func readRecordV3PayloadAndSize(body []byte, offset int, record ch.Record) (ch.Record, int, error) {
	var err error
	if record.Payload, offset, err = readOptionalBytes(body, offset, "record payload"); err != nil {
		return ch.Record{}, offset, err
	}
	if record.SizeBytes, offset, err = readInt(body, offset, "record size bytes"); err != nil {
		return ch.Record{}, offset, err
	}
	return record, offset, nil
}

func appendRPCApplicationError(dst []byte, err rpcApplicationError) []byte {
	dst = appendString(dst, err.Code)
	return appendString(dst, err.Message)
}

func readRPCApplicationError(body []byte, offset int) (rpcApplicationError, int, error) {
	var err rpcApplicationError
	var readErr error
	if err.Code, offset, readErr = readString(body, offset); readErr != nil {
		return rpcApplicationError{}, offset, readErr
	}
	if err.Message, offset, readErr = readString(body, offset); readErr != nil {
		return rpcApplicationError{}, offset, readErr
	}
	return err, offset, nil
}

func appendOptionalRPCApplicationError(dst []byte, err error) []byte {
	if err == nil {
		return append(dst, 0)
	}
	dst = append(dst, 1)
	return appendRPCApplicationError(dst, rpcApplicationError{Code: rpcErrorCode(err), Message: err.Error()})
}

func readOptionalRPCApplicationError(body []byte, offset int) (error, int, error) {
	present, next, err := readByte(body, offset, "application error presence")
	if err != nil {
		return nil, offset, err
	}
	offset = next
	if present == 0 {
		return nil, offset, nil
	}
	if present != 1 {
		return nil, offset, fmt.Errorf("channels: invalid application error presence")
	}
	appErr, next, err := readRPCApplicationError(body, offset)
	if err != nil {
		return nil, offset, err
	}
	return decodeRPCApplicationError(appErr), next, nil
}

func rpcErrorCode(err error) string {
	switch {
	case errors.Is(err, ch.ErrInvalidConfig):
		return rpcErrorInvalidConfig
	case errors.Is(err, ch.ErrBackpressured):
		return rpcErrorBackpressured
	case errors.Is(err, ch.ErrNotLeader):
		return rpcErrorNotLeader
	case errors.Is(err, ch.ErrNotReady):
		return rpcErrorNotReady
	case errors.Is(err, ch.ErrStaleMeta):
		return rpcErrorStaleMeta
	case errors.Is(err, ch.ErrChannelNotFound):
		return rpcErrorChannelNotFound
	case errors.Is(err, ch.ErrNotReplica):
		return rpcErrorNotReplica
	case errors.Is(err, ch.ErrClosed):
		return rpcErrorClosed
	case errors.Is(err, ch.ErrTooManyChannels):
		return rpcErrorTooManyChannels
	default:
		return rpcErrorUnknown
	}
}

func decodeRPCApplicationError(err rpcApplicationError) error {
	switch err.Code {
	case rpcErrorInvalidConfig:
		return wrapRPCApplicationError(ch.ErrInvalidConfig, err.Message)
	case rpcErrorBackpressured:
		return wrapRPCApplicationError(ch.ErrBackpressured, err.Message)
	case rpcErrorNotLeader:
		return wrapRPCApplicationError(ch.ErrNotLeader, err.Message)
	case rpcErrorNotReady:
		return wrapRPCApplicationError(ch.ErrNotReady, err.Message)
	case rpcErrorStaleMeta:
		return wrapRPCApplicationError(ch.ErrStaleMeta, err.Message)
	case rpcErrorChannelNotFound:
		return wrapRPCApplicationError(ch.ErrChannelNotFound, err.Message)
	case rpcErrorNotReplica:
		return wrapRPCApplicationError(ch.ErrNotReplica, err.Message)
	case rpcErrorClosed:
		return wrapRPCApplicationError(ch.ErrClosed, err.Message)
	case rpcErrorTooManyChannels:
		return wrapRPCApplicationError(ch.ErrTooManyChannels, err.Message)
	default:
		if err.Message != "" {
			return errors.New(err.Message)
		}
		return errors.New("channels: remote application error")
	}
}

func wrapRPCApplicationError(sentinel error, message string) error {
	if message == "" {
		return sentinel
	}
	detail := ch.TrimErrorMessagePrefix(message, sentinel)
	if detail == "" {
		return sentinel
	}
	return fmt.Errorf("%w: %s", sentinel, detail)
}

func appendSliceHeader(dst []byte, length int, nilSlice bool) []byte {
	if nilSlice {
		return append(dst, 0)
	}
	dst = append(dst, 1)
	return appendUvarint(dst, uint64(length))
}

func readSliceHeader(body []byte, offset int, label string) (bool, int, int, error) {
	if offset >= len(body) {
		return false, 0, offset, fmt.Errorf("channels: short %s presence", label)
	}
	present := body[offset]
	offset++
	if present == 0 {
		return true, 0, offset, nil
	}
	if present != 1 {
		return false, 0, offset, fmt.Errorf("channels: invalid %s presence", label)
	}
	count, next, err := readUvarint(body, offset)
	if err != nil {
		return false, 0, offset, err
	}
	length, err := readCollectionLen(count, len(body)-next, label)
	if err != nil {
		return false, 0, offset, err
	}
	return false, length, next, nil
}

func appendOptionalBytes(dst []byte, value []byte) []byte {
	if value == nil {
		return append(dst, 0)
	}
	dst = append(dst, 1)
	return appendBytes(dst, value)
}

func readOptionalBytes(body []byte, offset int, label string) ([]byte, int, error) {
	if offset >= len(body) {
		return nil, offset, fmt.Errorf("channels: short %s presence", label)
	}
	present := body[offset]
	offset++
	if present == 0 {
		return nil, offset, nil
	}
	if present != 1 {
		return nil, offset, fmt.Errorf("channels: invalid %s presence", label)
	}
	return readBytesCopy(body, offset, label)
}

func appendTime(dst []byte, value time.Time) []byte {
	if value.IsZero() {
		return append(dst, 0)
	}
	dst = append(dst, 1)
	return appendVarint(dst, value.UnixNano())
}

func readTime(body []byte, offset int) (time.Time, int, error) {
	present, next, err := readByte(body, offset, "time presence")
	if err != nil {
		return time.Time{}, offset, err
	}
	offset = next
	if present == 0 {
		return time.Time{}, offset, nil
	}
	if present != 1 {
		return time.Time{}, offset, fmt.Errorf("channels: invalid time presence")
	}
	nanos, next, err := readVarint(body, offset)
	if err != nil {
		return time.Time{}, offset, err
	}
	return time.Unix(0, nanos), next, nil
}

func appendBool(dst []byte, value bool) []byte {
	if value {
		return append(dst, 1)
	}
	return append(dst, 0)
}

func readBool(body []byte, offset int, label string) (bool, int, error) {
	value, next, err := readByte(body, offset, label)
	if err != nil {
		return false, offset, err
	}
	switch value {
	case 0:
		return false, next, nil
	case 1:
		return true, next, nil
	default:
		return false, offset, fmt.Errorf("channels: invalid %s bool", label)
	}
}

func appendString(dst []byte, value string) []byte {
	dst = appendUvarint(dst, uint64(len(value)))
	return append(dst, value...)
}

func readString(body []byte, offset int) (string, int, error) {
	return readStringMatch(body, offset, "")
}

// readStringMatch decodes a length-prefixed string, reusing expected without
// heap allocation when the wire bytes match verbatim.
func readStringMatch(body []byte, offset int, expected string) (string, int, error) {
	value, next, err := readBytes(body, offset, "string")
	if err != nil {
		return "", offset, err
	}
	if len(value) == 0 {
		return "", next, nil
	}
	if len(expected) == len(value) && string(value) == expected {
		return expected, next, nil
	}
	return string(value), next, nil
}

func appendBytes(dst []byte, value []byte) []byte {
	dst = appendUvarint(dst, uint64(len(value)))
	return append(dst, value...)
}

func readBytesCopy(body []byte, offset int, label string) ([]byte, int, error) {
	value, next, err := readBytes(body, offset, label)
	if err != nil {
		return nil, offset, err
	}
	return append([]byte(nil), value...), next, nil
}

func readBytes(body []byte, offset int, label string) ([]byte, int, error) {
	length, next, err := readUvarint(body, offset)
	if err != nil {
		return nil, offset, err
	}
	offset = next
	end := offset + int(length)
	if end < offset || end > len(body) {
		return nil, offset, fmt.Errorf("channels: short %s bytes", label)
	}
	return body[offset:end], end, nil
}

func appendUvarint(dst []byte, value uint64) []byte {
	var buf [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(buf[:], value)
	return append(dst, buf[:n]...)
}

func readUvarint(body []byte, offset int) (uint64, int, error) {
	if offset >= len(body) {
		return 0, offset, fmt.Errorf("channels: short uvarint")
	}
	if b := body[offset]; b < 0x80 {
		return uint64(b), offset + 1, nil
	}
	value, n := binary.Uvarint(body[offset:])
	if n <= 0 {
		return 0, offset, fmt.Errorf("channels: invalid uvarint")
	}
	return value, offset + n, nil
}

func appendVarint(dst []byte, value int64) []byte {
	var buf [binary.MaxVarintLen64]byte
	n := binary.PutVarint(buf[:], value)
	return append(dst, buf[:n]...)
}

func readVarint(body []byte, offset int) (int64, int, error) {
	if offset >= len(body) {
		return 0, offset, fmt.Errorf("channels: short varint")
	}
	value, n := binary.Varint(body[offset:])
	if n <= 0 {
		return 0, offset, fmt.Errorf("channels: invalid varint")
	}
	return value, offset + n, nil
}

func readInt(body []byte, offset int, label string) (int, int, error) {
	value, next, err := readVarint(body, offset)
	if err != nil {
		return 0, offset, err
	}
	maxInt := int64(int(^uint(0) >> 1))
	minInt := -maxInt - 1
	if value > maxInt || value < minInt {
		return 0, offset, fmt.Errorf("channels: %s overflows int", label)
	}
	return int(value), next, nil
}

func readInt64(body []byte, offset int, _ string) (int64, int, error) {
	value, next, err := readVarint(body, offset)
	if err != nil {
		return 0, offset, err
	}
	return value, next, nil
}

func readByte(body []byte, offset int, label string) (byte, int, error) {
	if offset >= len(body) {
		return 0, offset, fmt.Errorf("channels: short %s", label)
	}
	return body[offset], offset + 1, nil
}

func readCollectionLen(count uint64, remaining int, label string) (int, error) {
	maxInt := uint64(^uint(0) >> 1)
	if count > maxInt {
		return 0, fmt.Errorf("channels: %s count overflows int", label)
	}
	if count > uint64(remaining) {
		return 0, fmt.Errorf("channels: %s count exceeds remaining bytes", label)
	}
	return int(count), nil
}

// readExpiry preserves the uint32 protocol lifetime and rejects truncation or overflow.
func readExpiry(body []byte, offset int) (uint32, int, error) {
	value, next, err := readUvarint(body, offset)
	if err != nil {
		return 0, next, err
	}
	if value > math.MaxUint32 {
		return 0, next, errInvalidCodecFrame
	}
	return uint32(value), next, nil
}

// readPublicationMetadata validates the bounded borrowed value before returning
// owned bytes. Empty values remain absent for native messages.
func readPublicationMetadata(body []byte, offset int) ([]byte, int, error) {
	size, next, err := readUvarint(body, offset)
	if err != nil {
		return nil, offset, err
	}
	if size > publication.MaxEncodedBytes || size > uint64(len(body)-next) {
		return nil, offset, errPublicationMetadata
	}
	if size == 0 {
		return nil, next, nil
	}
	end := next + int(size)
	value := body[next:end]
	if err := publication.Validate(value); err != nil {
		return nil, offset, errPublicationMetadata
	}
	return append([]byte(nil), value...), end, nil
}
