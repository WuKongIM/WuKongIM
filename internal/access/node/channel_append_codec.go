package node

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
)

var (
	channelAppendDirectoryRequestMagic   = [...]byte{'W', 'K', 'V', 'A', 4}
	channelAppendPublicationRequestMagic = [...]byte{'W', 'K', 'V', 'A', 3}
	channelAppendRequestMagic            = [...]byte{'W', 'K', 'V', 'A', 2}
	channelAppendResponseMagic           = [...]byte{'W', 'K', 'V', 'a', 1}
)

const maxChannelAppendCollectionLen = 4096

const (
	channelAppendErrCodeNotSubmitted            = "not_submitted"
	channelAppendErrCodeNotSubmittedNotReady    = "not_submitted_not_ready"
	channelAppendErrCodeNotSubmittedPressure    = "not_submitted_pressure"
	channelAppendErrCodeNotLeader               = "not_leader"
	channelAppendErrCodeStaleRoute              = "stale_route"
	channelAppendErrCodeRouteNotReady           = "route_not_ready"
	channelAppendErrCodeChannelBusy             = "channel_busy"
	channelAppendErrCodeContextCanceled         = "context_canceled"
	channelAppendErrCodeContextDeadlineExceeded = "context_deadline_exceeded"
	channelAppendErrCodeRejected                = "rejected"
	channelAppendErrCodeNotChannelAuthority     = "not_channel_authority"
	channelAppendErrCodeBackpressured           = "backpressured"
	channelAppendErrCodeAppendResultMissing     = "append_result_missing"
)

// channelAppendItem is one send command plus the relative timeout transported over RPC.
type channelAppendItem struct {
	// Command is the entry-agnostic SEND command.
	Command channelappend.SendCommand
	// Timeout is the relative item deadline encoded for the authority node.
	Timeout time.Duration
}

// channelAppendRequest is the deterministic binary DTO for channel append calls.
type channelAppendRequest struct {
	// Target fences the request to one observed channel authority.
	Target channelappend.AuthorityTarget
	// Items carries item-aligned send commands for the channel authority.
	Items []channelAppendItem
}

// channelAppendResponse is the deterministic binary DTO returned by channel append calls.
type channelAppendResponse struct {
	// Status is the envelope-level RPC status.
	Status string
	// Results carries item-aligned SEND outcomes when Status is ok.
	Results []channelappend.SendBatchItemResult
}

func channelAppendRequestMagicAndEstimate(req channelAppendRequest) ([5]byte, int, error) {
	magic := channelAppendRequestMagic
	for i := range req.Items {
		cmd := &req.Items[i].Command
		if f := cmd.PersonDirectoryFence; f != (metadb.PersonDirectoryAppendFence{}) {
			if !f.Valid() {
				return [5]byte{}, 0, fmt.Errorf("internal/access/node: incomplete person directory fence")
			}
			magic = channelAppendDirectoryRequestMagic
		}
		if len(cmd.PublicationMetadata) == 0 {
			continue
		}
		if err := publication.Validate(cmd.PublicationMetadata); err != nil {
			return [5]byte{}, 0, err
		}
		if magic[4] < 3 {
			magic = channelAppendPublicationRequestMagic
		}
	}
	if magic[4] >= 4 && req.Target.RouteGeneration == 0 {
		return [5]byte{}, 0, fmt.Errorf("internal/access/node: missing prepared target route")
	}
	est := len(magic) +
		binary.MaxVarintLen64*6 + len(req.Target.ChannelID.ID) + len(req.Target.ChannelKey) + 4
	if magic[4] >= 4 {
		est += binary.MaxVarintLen64
	}
	est += binary.MaxVarintLen64 // item count
	for i := range req.Items {
		cmd := &req.Items[i].Command
		est += binary.MaxVarintLen64*16 + 16 +
			len(cmd.FromUID) + len(cmd.DeviceID) + len(cmd.ClientMsgNo) +
			len(cmd.TraceID) + len(cmd.ChannelKey) + len(cmd.ChannelID) +
			len(cmd.Topic) + len(cmd.Payload) + len(cmd.Origin)
		for _, uid := range cmd.MessageScopedUIDs {
			est += binary.MaxVarintLen64 + len(uid)
		}
		if magic[4] >= 3 {
			est += binary.MaxVarintLen64 + len(cmd.PublicationMetadata)
		}
		if magic[4] >= 4 {
			est += binary.MaxVarintLen64 * 4
		}
	}
	return magic, est, nil
}

func appendChannelAppendRequestWithMagic(dst []byte, req channelAppendRequest, magic [5]byte) []byte {
	dst = append(dst, magic[:]...)
	dst = appendChannelAppendTarget(dst, req.Target)
	if magic[4] >= 4 {
		dst = appendUvarint(dst, req.Target.RouteGeneration)
	}
	return appendChannelAppendItems(dst, req.Items, magic[4])
}

func encodeChannelAppendRequest(req channelAppendRequest) ([]byte, error) {
	magic, est, err := channelAppendRequestMagicAndEstimate(req)
	if err != nil {
		return nil, err
	}
	return appendChannelAppendRequestWithMagic(make([]byte, 0, est), req, magic), nil
}

const (
	channelAppendStringArenaMaxCap   = 64
	channelAppendStringArenaMaxBytes = 4 << 10
)

type channelAppendStringPatch struct {
	dst       *string
	dstOrigin *channelappend.SendOrigin
	start     int
	end       int
}

type channelAppendStringArena struct {
	targetIDStart  int
	targetIDEnd    int
	targetKeyStart int
	targetKeyEnd   int
	patches        []channelAppendStringPatch
	buf            []byte
	total          int
}

var channelAppendStringArenaPool = sync.Pool{
	New: func() any {
		return &channelAppendStringArena{
			patches: make([]channelAppendStringPatch, 0, 24),
			buf:     make([]byte, 0, 512),
		}
	},
}

func borrowChannelAppendStringArena() *channelAppendStringArena {
	return channelAppendStringArenaPool.Get().(*channelAppendStringArena)
}

func releaseChannelAppendStringArena(a *channelAppendStringArena) {
	if a == nil {
		return
	}
	clear(a.patches[:cap(a.patches)])
	if cap(a.patches) > channelAppendStringArenaMaxCap {
		a.patches = nil
	} else {
		a.patches = a.patches[:0]
	}
	if cap(a.buf) > channelAppendStringArenaMaxBytes {
		a.buf = nil
	} else {
		a.buf = a.buf[:0]
	}
	a.targetIDStart, a.targetIDEnd = 0, 0
	a.targetKeyStart, a.targetKeyEnd = 0, 0
	a.total = 0
	channelAppendStringArenaPool.Put(a)
}

func (a *channelAppendStringArena) readInternedTargetField(body []byte, offset int, dst *string) (start, end, nextOffset int, err error) {
	n, next, err := readUvarint(body, offset)
	if err != nil {
		return 0, 0, offset, err
	}
	if n > uint64(len(body)-next) {
		return 0, 0, offset, fmt.Errorf("internal/access/node: unexpected EOF")
	}
	end = next + int(n)
	if n == 0 {
		*dst = ""
		return 0, 0, end, nil
	}
	if s, ok := internNodeRPCBytes(body[next:end]); ok {
		*dst = s
		return 0, 0, end, nil
	}
	a.total += int(n)
	return next, end, end, nil
}

func (a *channelAppendStringArena) readInternedInto(body []byte, offset int, dst *string) (int, error) {
	n, next, err := readUvarint(body, offset)
	if err != nil {
		return offset, err
	}
	if n > uint64(len(body)-next) {
		return offset, fmt.Errorf("internal/access/node: unexpected EOF")
	}
	end := next + int(n)
	if n == 0 {
		*dst = ""
		return end, nil
	}
	if s, ok := internNodeRPCBytes(body[next:end]); ok {
		*dst = s
		return end, nil
	}
	a.patches = append(a.patches, channelAppendStringPatch{dst: dst, start: next, end: end})
	a.total += int(n)
	return end, nil
}

func (a *channelAppendStringArena) readInto(body []byte, offset int, dst *string) (int, error) {
	n, next, err := readUvarint(body, offset)
	if err != nil {
		return offset, err
	}
	if n > uint64(len(body)-next) {
		return offset, fmt.Errorf("internal/access/node: unexpected EOF")
	}
	end := next + int(n)
	if n == 0 {
		*dst = ""
		return end, nil
	}
	a.patches = append(a.patches, channelAppendStringPatch{dst: dst, start: next, end: end})
	a.total += int(n)
	return end, nil
}

func (a *channelAppendStringArena) readOriginInto(body []byte, offset int, dst *channelappend.SendOrigin) (int, error) {
	n, next, err := readUvarint(body, offset)
	if err != nil {
		return offset, err
	}
	if n > uint64(len(body)-next) {
		return offset, fmt.Errorf("internal/access/node: unexpected EOF")
	}
	end := next + int(n)
	if n == 0 {
		*dst = ""
		return end, nil
	}
	raw := body[next:end]
	switch string(raw) {
	case string(channelappend.SendOriginClient):
		*dst = channelappend.SendOriginClient
		return end, nil
	case string(channelappend.SendOriginPlugin):
		*dst = channelappend.SendOriginPlugin
		return end, nil
	}
	a.patches = append(a.patches, channelAppendStringPatch{dstOrigin: dst, start: next, end: end})
	a.total += int(n)
	return end, nil
}

func (a *channelAppendStringArena) materialize(body []byte, target *channelappend.AuthorityTarget) {
	if a.total == 0 {
		return
	}
	hasTargetID := a.targetIDEnd > a.targetIDStart
	hasTargetKey := a.targetKeyEnd > a.targetKeyStart
	// Fast path: warm requests almost always have only 1 uninterned string
	// (cmd.ClientMsgNo), avoiding any scratch copy or Builder allocation.
	if !hasTargetID && !hasTargetKey && len(a.patches) == 1 {
		p := a.patches[0]
		s := string(body[p.start:p.end])
		if p.dst != nil {
			*p.dst = s
		} else if p.dstOrigin != nil {
			*p.dstOrigin = channelappend.SendOrigin(s)
		}
		return
	}
	var stackBuf [256]byte
	var buf []byte
	if a.total <= len(stackBuf) {
		buf = stackBuf[:0]
	} else if cap(a.buf) >= a.total {
		buf = a.buf[:0]
	} else {
		allocCap := a.total
		if allocCap < 512 {
			allocCap = 512
		}
		a.buf = make([]byte, 0, allocCap)
		buf = a.buf
	}
	var targetIDPos, targetIDLen int
	if hasTargetID {
		targetIDPos = len(buf)
		targetIDLen = a.targetIDEnd - a.targetIDStart
		buf = append(buf, body[a.targetIDStart:a.targetIDEnd]...)
	}
	var targetKeyPos, targetKeyLen int
	if hasTargetKey {
		targetKeyPos = len(buf)
		targetKeyLen = a.targetKeyEnd - a.targetKeyStart
		buf = append(buf, body[a.targetKeyStart:a.targetKeyEnd]...)
	}
	var stackOffsets [24]int
	var offsets []int
	if len(a.patches) <= len(stackOffsets) {
		offsets = stackOffsets[:len(a.patches)]
	} else {
		offsets = make([]int, len(a.patches))
	}
	for i, p := range a.patches {
		raw := body[p.start:p.end]
		if hasTargetKey && len(raw) == targetKeyLen && bytes.Equal(raw, buf[targetKeyPos:targetKeyPos+targetKeyLen]) {
			offsets[i] = targetKeyPos
			continue
		}
		if hasTargetID && len(raw) == targetIDLen && bytes.Equal(raw, buf[targetIDPos:targetIDPos+targetIDLen]) {
			offsets[i] = targetIDPos
			continue
		}
		offsets[i] = len(buf)
		buf = append(buf, raw...)
	}
	packed := string(buf)
	if hasTargetID {
		target.ChannelID.ID = packed[targetIDPos : targetIDPos+targetIDLen]
	}
	if hasTargetKey {
		target.ChannelKey = packed[targetKeyPos : targetKeyPos+targetKeyLen]
	}
	for i, p := range a.patches {
		pos := offsets[i]
		n := p.end - p.start
		s := packed[pos : pos+n]
		if p.dst != nil {
			*p.dst = s
		} else if p.dstOrigin != nil {
			*p.dstOrigin = channelappend.SendOrigin(s)
		}
	}
}

func decodeChannelAppendRequest(body []byte) (channelAppendRequest, error) {
	return decodeChannelAppendRequestIntoWithPool(body, nil, false)
}

func decodeChannelAppendRequestInto(body []byte, itemsBuf []channelAppendItem) (channelAppendRequest, error) {
	return decodeChannelAppendRequestIntoWithPool(body, itemsBuf, false)
}

func releaseDecodedChannelAppendPayloadLeases(items []channelAppendItem) {
	for i := range items {
		if lease := items[i].Command.PayloadLease; lease != nil {
			items[i].Command.PayloadLease = nil
			lease.ReleasePayload()
		}
	}
}

func decodeChannelAppendRequestIntoWithPool(body []byte, itemsBuf []channelAppendItem, poolPayload bool) (channelAppendRequest, error) {
	if !hasMagic(body, channelAppendRequestMagic[:]) && !hasMagic(body, channelAppendPublicationRequestMagic[:]) && !hasMagic(body, channelAppendDirectoryRequestMagic[:]) {
		return channelAppendRequest{}, fmt.Errorf("internal/access/node: invalid channel append request codec")
	}
	offset := len(channelAppendRequestMagic)
	var req channelAppendRequest
	arena := borrowChannelAppendStringArena()
	defer releaseChannelAppendStringArena(arena)
	var err error
	if offset, err = readChannelAppendTargetInto(body, offset, &req.Target, arena); err != nil {
		return channelAppendRequest{}, err
	}
	if body[4] >= 4 {
		if req.Target.RouteGeneration, offset, err = readUvarint(body, offset); err != nil {
			return channelAppendRequest{}, err
		}
		if req.Target.RouteGeneration == 0 {
			return channelAppendRequest{}, fmt.Errorf("internal/access/node: missing prepared target route")
		}
	}
	if req.Items, offset, err = readChannelAppendItemsArenaInto(body, offset, body[4], itemsBuf, arena, poolPayload); err != nil {
		return channelAppendRequest{}, err
	}
	if offset != len(body) {
		releaseDecodedChannelAppendPayloadLeases(req.Items)
		return channelAppendRequest{}, fmt.Errorf("internal/access/node: trailing channel append request bytes")
	}
	arena.materialize(body, &req.Target)
	return req, nil
}

func estimateChannelAppendResponseSize(resp channelAppendResponse) int {
	est := len(channelAppendResponseMagic) + binary.MaxVarintLen64*2 + len(resp.Status)
	for i := range resp.Results {
		est += binary.MaxVarintLen64*4 + 32
		if resp.Results[i].Err != nil {
			est += len(resp.Results[i].Err.Error())
		}
	}
	return est
}

func appendChannelAppendResponse(dst []byte, resp channelAppendResponse) []byte {
	dst = append(dst, channelAppendResponseMagic[:]...)
	dst = appendString(dst, resp.Status)
	return appendChannelAppendResults(dst, resp.Results)
}

func encodeChannelAppendResponse(resp channelAppendResponse) ([]byte, error) {
	return appendChannelAppendResponse(make([]byte, 0, estimateChannelAppendResponseSize(resp)), resp), nil
}

func decodeChannelAppendResponse(body []byte) (channelAppendResponse, error) {
	return decodeChannelAppendResponseInto(body, nil)
}

func decodeChannelAppendResponseInto(body []byte, resultsBuf []channelappend.SendBatchItemResult) (channelAppendResponse, error) {
	if !hasMagic(body, channelAppendResponseMagic[:]) {
		return channelAppendResponse{}, fmt.Errorf("internal/access/node: invalid channel append response codec")
	}
	offset := len(channelAppendResponseMagic)
	var resp channelAppendResponse
	statusRaw, next, err := readBytesSlice(body, offset)
	if err != nil {
		return channelAppendResponse{}, err
	}
	offset = next
	switch string(statusRaw) {
	case rpcStatusOK:
		resp.Status = rpcStatusOK
	case rpcStatusRejected:
		resp.Status = rpcStatusRejected
	default:
		resp.Status = string(statusRaw)
	}
	if resp.Results, offset, err = readChannelAppendResultsInto(body, offset, resultsBuf); err != nil {
		return channelAppendResponse{}, err
	}
	if offset != len(body) {
		return channelAppendResponse{}, fmt.Errorf("internal/access/node: trailing channel append response bytes")
	}
	return resp, nil
}

// decodeChannelAppendResponseOne decodes a channel append RPC response for a
// single-item caller without allocating or escaping a result slice. It applies
// the exact same wire, status, collection-length, item, and trailing-byte
// validation as decodeChannelAppendResponseInto.
func decodeChannelAppendResponseOne(body []byte) (string, channelappend.SendBatchItemResult, int, error) {
	if !hasMagic(body, channelAppendResponseMagic[:]) {
		return "", channelappend.SendBatchItemResult{}, 0, fmt.Errorf("internal/access/node: invalid channel append response codec")
	}
	offset := len(channelAppendResponseMagic)
	statusRaw, next, err := readBytesSlice(body, offset)
	if err != nil {
		return "", channelappend.SendBatchItemResult{}, 0, err
	}
	offset = next
	var status string
	switch string(statusRaw) {
	case rpcStatusOK:
		status = rpcStatusOK
	case rpcStatusRejected:
		status = rpcStatusRejected
	default:
		status = string(statusRaw)
	}
	count, next, err := readUvarint(body, offset)
	if err != nil {
		return "", channelappend.SendBatchItemResult{}, 0, err
	}
	offset = next
	var first channelappend.SendBatchItemResult
	if count > 0 {
		if err := validateChannelAppendCollectionLen(count, len(body)-offset, "channel append results"); err != nil {
			return "", channelappend.SendBatchItemResult{}, 0, err
		}
		for i := uint64(0); i < count; i++ {
			var result channelappend.SendBatchItemResult
			if result, offset, err = readChannelAppendResult(body, offset); err != nil {
				return "", channelappend.SendBatchItemResult{}, 0, err
			}
			if i == 0 {
				first = result
			}
		}
	}
	if offset != len(body) {
		return "", channelappend.SendBatchItemResult{}, 0, fmt.Errorf("internal/access/node: trailing channel append response bytes")
	}
	return status, first, int(count), nil
}

func readBytesSlice(body []byte, offset int) ([]byte, int, error) {
	n, next, err := readUvarint(body, offset)
	if err != nil {
		return nil, offset, err
	}
	if n > uint64(len(body)-next) {
		return nil, offset, fmt.Errorf("internal/access/node: unexpected EOF")
	}
	end := next + int(n)
	return body[next:end], end, nil
}

func appendChannelAppendTarget(dst []byte, target channelappend.AuthorityTarget) []byte {
	dst = appendString(dst, target.ChannelID.ID)
	dst = append(dst, target.ChannelID.Type)
	dst = appendString(dst, target.ChannelKey)
	dst = appendUvarint(dst, target.LeaderNodeID)
	dst = appendUvarint(dst, target.Epoch)
	dst = appendUvarint(dst, target.LeaderEpoch)
	dst = appendChannelAppendBool(dst, target.WriteFenced)
	dst = appendChannelAppendBool(dst, target.Large)
	return appendUvarint(dst, target.SubscriberMutationVersion)
}

func readChannelAppendTargetInto(body []byte, offset int, target *channelappend.AuthorityTarget, arena *channelAppendStringArena) (int, error) {
	var err error
	if arena.targetIDStart, arena.targetIDEnd, offset, err = arena.readInternedTargetField(body, offset, &target.ChannelID.ID); err != nil {
		return offset, err
	}
	if target.ChannelID.Type, offset, err = readByte(body, offset, "channel append target channel type"); err != nil {
		return offset, err
	}
	if arena.targetKeyStart, arena.targetKeyEnd, offset, err = arena.readInternedTargetField(body, offset, &target.ChannelKey); err != nil {
		return offset, err
	}
	if target.LeaderNodeID, offset, err = readUvarint(body, offset); err != nil {
		return offset, err
	}
	if target.Epoch, offset, err = readUvarint(body, offset); err != nil {
		return offset, err
	}
	if target.LeaderEpoch, offset, err = readUvarint(body, offset); err != nil {
		return offset, err
	}
	if target.WriteFenced, offset, err = readChannelAppendBool(body, offset, "channel append target write fenced"); err != nil {
		return offset, err
	}
	if target.Large, offset, err = readChannelAppendBool(body, offset, "channel append target large"); err != nil {
		return offset, err
	}
	if target.SubscriberMutationVersion, offset, err = readUvarint(body, offset); err != nil {
		return offset, err
	}
	return offset, nil
}

func appendChannelAppendItems(dst []byte, items []channelAppendItem, version byte) []byte {
	dst = appendUvarint(dst, uint64(len(items)))
	for i := range items {
		dst = appendChannelAppendItem(dst, items[i], version)
	}
	return dst
}

func readChannelAppendItemsArenaInto(body []byte, offset int, version byte, itemsBuf []channelAppendItem, arena *channelAppendStringArena, poolPayload bool) ([]channelAppendItem, int, error) {
	count, next, err := readUvarint(body, offset)
	if err != nil {
		return nil, offset, err
	}
	offset = next
	if count == 0 {
		return nil, offset, fmt.Errorf("internal/access/node: empty channel append request")
	}
	if err := validateChannelAppendCollectionLen(count, len(body)-offset, "channel append items"); err != nil {
		return nil, offset, err
	}
	var items []channelAppendItem
	if cap(itemsBuf) >= int(count) {
		items = itemsBuf[:int(count)]
		clear(items)
	} else {
		items = make([]channelAppendItem, int(count))
	}
	for i := range items {
		if offset, err = readChannelAppendItemInto(body, offset, version, &items[i], arena, poolPayload); err != nil {
			releaseDecodedChannelAppendPayloadLeases(items[:i+1])
			return nil, offset, err
		}
	}
	return items, offset, nil
}

func appendChannelAppendItem(dst []byte, item channelAppendItem, version byte) []byte {
	dst = appendChannelAppendSendCommand(dst, item.Command, version)
	return appendVarint(dst, int64(item.Timeout))
}

func readChannelAppendItemInto(body []byte, offset int, version byte, item *channelAppendItem, arena *channelAppendStringArena, poolPayload bool) (int, error) {
	var timeout int64
	var err error
	if offset, err = readChannelAppendSendCommandInto(body, offset, version, &item.Command, arena, poolPayload); err != nil {
		return offset, err
	}
	if timeout, offset, err = readVarint(body, offset); err != nil {
		return offset, err
	}
	if timeout < 0 {
		return offset, fmt.Errorf("internal/access/node: channel append timeout is negative")
	}
	item.Timeout = time.Duration(timeout)
	return offset, nil
}

func appendChannelAppendSendCommand(dst []byte, cmd channelappend.SendCommand, version byte) []byte {
	dst = appendString(dst, cmd.FromUID)
	dst = appendString(dst, cmd.DeviceID)
	dst = append(dst, cmd.DeviceFlag)
	dst = appendUvarint(dst, cmd.SenderNodeID)
	dst = appendUvarint(dst, cmd.SenderSessionID)
	dst = appendUvarint(dst, cmd.ClientSeq)
	dst = appendString(dst, cmd.ClientMsgNo)
	dst = appendString(dst, cmd.TraceID)
	dst = appendString(dst, cmd.ChannelKey)
	dst = appendString(dst, cmd.ChannelID)
	dst = append(dst, cmd.ChannelType)
	dst = append(dst, cmd.Setting)
	dst = appendString(dst, cmd.Topic)
	dst = appendUvarint(dst, uint64(cmd.Expire))
	dst = appendBytes(dst, cmd.Payload)
	dst = appendChannelAppendBool(dst, cmd.NoPersist)
	dst = appendChannelAppendBool(dst, cmd.SyncOnce)
	dst = appendChannelAppendBool(dst, cmd.RedDot)
	dst = appendChannelAppendBool(dst, cmd.NormalizePersonChannel)
	dst = appendChannelAppendBool(dst, cmd.RequestScoped)
	dst = appendChannelAppendStringSlice(dst, cmd.MessageScopedUIDs)
	dst = appendUvarint(dst, cmd.MessageID)
	dst = append(dst, cmd.ProtocolVersion)
	dst = appendString(dst, string(cmd.Origin))
	dst = appendVarint(dst, int64(cmd.HookDepth))
	dst = appendChannelAppendBool(dst, cmd.SkipPluginHooks)
	if version >= 3 {
		dst = appendBytes(dst, cmd.PublicationMetadata)
	}
	if version >= 4 {
		f := cmd.PersonDirectoryFence
		for _, v := range []uint64{f.ChannelEpoch, f.LeaderEpoch, f.RouteGeneration, f.DirectoryGeneration} {
			dst = appendUvarint(dst, v)
		}
	}
	return dst
}

func readChannelAppendSendCommandInto(body []byte, offset int, version byte, cmd *channelappend.SendCommand, arena *channelAppendStringArena, poolPayload bool) (int, error) {
	var err error
	if offset, err = arena.readInternedInto(body, offset, &cmd.FromUID); err != nil {
		return offset, err
	}
	if offset, err = arena.readInternedInto(body, offset, &cmd.DeviceID); err != nil {
		return offset, err
	}
	if cmd.DeviceFlag, offset, err = readByte(body, offset, "channel append command device flag"); err != nil {
		return offset, err
	}
	if cmd.SenderNodeID, offset, err = readUvarint(body, offset); err != nil {
		return offset, err
	}
	if cmd.SenderSessionID, offset, err = readUvarint(body, offset); err != nil {
		return offset, err
	}
	if cmd.ClientSeq, offset, err = readUvarint(body, offset); err != nil {
		return offset, err
	}
	if offset, err = arena.readInto(body, offset, &cmd.ClientMsgNo); err != nil {
		return offset, err
	}
	if offset, err = arena.readInto(body, offset, &cmd.TraceID); err != nil {
		return offset, err
	}
	if offset, err = arena.readInternedInto(body, offset, &cmd.ChannelKey); err != nil {
		return offset, err
	}
	if offset, err = arena.readInternedInto(body, offset, &cmd.ChannelID); err != nil {
		return offset, err
	}
	if cmd.ChannelType, offset, err = readByte(body, offset, "channel append command channel type"); err != nil {
		return offset, err
	}
	if cmd.Setting, offset, err = readByte(body, offset, "channel append command setting"); err != nil {
		return offset, err
	}
	if offset, err = arena.readInternedInto(body, offset, &cmd.Topic); err != nil {
		return offset, err
	}
	expire, next, err := readUvarint(body, offset)
	if err != nil {
		return offset, err
	}
	if expire > uint64(^uint32(0)) {
		return offset, fmt.Errorf("internal/access/node: channel append expire overflows uint32")
	}
	cmd.Expire = uint32(expire)
	offset = next
	rawPayload, nextOff, err := readBytesBorrowed(body, offset)
	if err != nil {
		return offset, err
	}
	offset = nextOff
	if cmd.NoPersist, offset, err = readChannelAppendBool(body, offset, "channel append no persist"); err != nil {
		return offset, err
	}
	if len(rawPayload) == 0 {
		cmd.Payload = nil
	} else if poolPayload && !cmd.NoPersist {
		if slab, lease := AcquireNodePayloadSlab(len(rawPayload)); slab != nil {
			copy(slab, rawPayload)
			cmd.Payload = slab
			cmd.PayloadLease = lease
		} else {
			copied := make([]byte, len(rawPayload))
			copy(copied, rawPayload)
			cmd.Payload = copied
		}
	} else {
		copied := make([]byte, len(rawPayload))
		copy(copied, rawPayload)
		cmd.Payload = copied
	}
	if cmd.SyncOnce, offset, err = readChannelAppendBool(body, offset, "channel append sync once"); err != nil {
		return offset, err
	}
	if cmd.RedDot, offset, err = readChannelAppendBool(body, offset, "channel append red dot"); err != nil {
		return offset, err
	}
	if cmd.NormalizePersonChannel, offset, err = readChannelAppendBool(body, offset, "channel append normalize person channel"); err != nil {
		return offset, err
	}
	if cmd.RequestScoped, offset, err = readChannelAppendBool(body, offset, "channel append request scoped"); err != nil {
		return offset, err
	}
	if cmd.MessageScopedUIDs, offset, err = readChannelAppendStringSlice(body, offset, "channel append message scoped uids"); err != nil {
		return offset, err
	}
	if cmd.MessageID, offset, err = readUvarint(body, offset); err != nil {
		return offset, err
	}
	if cmd.ProtocolVersion, offset, err = readByte(body, offset, "channel append protocol version"); err != nil {
		return offset, err
	}
	if offset, err = arena.readOriginInto(body, offset, &cmd.Origin); err != nil {
		return offset, err
	}
	var hookDepth int64
	if hookDepth, offset, err = readVarint(body, offset); err != nil {
		return offset, err
	}
	if hookDepth < 0 {
		return offset, fmt.Errorf("internal/access/node: channel append hook depth is negative")
	}
	cmd.HookDepth = int(hookDepth)
	if cmd.SkipPluginHooks, offset, err = readChannelAppendBool(body, offset, "channel append skip plugin hooks"); err != nil {
		return offset, err
	}
	if version >= 3 {
		if cmd.PublicationMetadata, offset, err = readPublicationBytes(body, offset); err != nil {
			return offset, err
		}
	}
	if version >= 4 {
		f := &cmd.PersonDirectoryFence
		if f.ChannelEpoch, offset, err = readUvarint(body, offset); err != nil {
			return offset, err
		}
		if f.LeaderEpoch, offset, err = readUvarint(body, offset); err != nil {
			return offset, err
		}
		if f.RouteGeneration, offset, err = readUvarint(body, offset); err != nil {
			return offset, err
		}
		if f.DirectoryGeneration, offset, err = readUvarint(body, offset); err != nil {
			return offset, err
		}
		if *f != (metadb.PersonDirectoryAppendFence{}) && !f.Valid() {
			return offset, fmt.Errorf("internal/access/node: incomplete person directory fence")
		}
	}
	return offset, nil
}

func appendChannelAppendResults(dst []byte, results []channelappend.SendBatchItemResult) []byte {
	dst = appendUvarint(dst, uint64(len(results)))
	for _, result := range results {
		dst = appendChannelAppendResult(dst, result)
	}
	return dst
}

func readChannelAppendResults(body []byte, offset int) ([]channelappend.SendBatchItemResult, int, error) {
	return readChannelAppendResultsInto(body, offset, nil)
}

func readChannelAppendResultsInto(body []byte, offset int, dst []channelappend.SendBatchItemResult) ([]channelappend.SendBatchItemResult, int, error) {
	count, next, err := readUvarint(body, offset)
	if err != nil {
		return nil, offset, err
	}
	offset = next
	if count == 0 {
		return nil, offset, nil
	}
	if err := validateChannelAppendCollectionLen(count, len(body)-offset, "channel append results"); err != nil {
		return nil, offset, err
	}
	var results []channelappend.SendBatchItemResult
	if cap(dst) >= int(count) {
		results = dst[:0]
	} else {
		results = make([]channelappend.SendBatchItemResult, 0, int(count))
	}
	for i := uint64(0); i < count; i++ {
		var result channelappend.SendBatchItemResult
		if result, offset, err = readChannelAppendResult(body, offset); err != nil {
			return nil, offset, err
		}
		results = append(results, result)
	}
	return results, offset, nil
}

func appendChannelAppendResult(dst []byte, result channelappend.SendBatchItemResult) []byte {
	// Error completions use an empty result whose zero reason equals Success.
	// Normalize that empty default to failure before emitting negative proof.
	// Actual successful identities remain contradictory and decode fails closed.
	if errors.Is(result.Err, channelappend.ErrAppendNotSubmitted) && result.Result == (channelappend.SendResult{}) {
		result.Result.Reason = channelappend.ReasonSystemError
	}
	if errors.Is(result.Err, channelappend.ErrAppendNotSubmitted) && result.Result.MessageSeq == 0 && result.Result.Reason != channelappend.ReasonSuccess {
		result.Result.MessageID = 0
	}
	dst = appendChannelAppendSendResult(dst, result.Result)
	return appendChannelAppendResultError(dst, result.Err)
}

func readChannelAppendResult(body []byte, offset int) (channelappend.SendBatchItemResult, int, error) {
	var result channelappend.SendBatchItemResult
	var err error
	if result.Result, offset, err = readChannelAppendSendResult(body, offset); err != nil {
		return channelappend.SendBatchItemResult{}, offset, err
	}
	if result.Err, offset, err = readChannelAppendResultError(body, offset); err != nil {
		return channelappend.SendBatchItemResult{}, offset, err
	}
	if errors.Is(result.Err, channelappend.ErrAppendNotSubmitted) && (result.Result.MessageID != 0 || result.Result.MessageSeq != 0 || result.Result.Reason == channelappend.ReasonSuccess) {
		return channelappend.SendBatchItemResult{}, offset, fmt.Errorf("internal/access/node: contradictory non-submission result")
	}
	return result, offset, nil
}

func appendChannelAppendSendResult(dst []byte, result channelappend.SendResult) []byte {
	dst = appendUvarint(dst, result.MessageID)
	dst = appendUvarint(dst, result.MessageSeq)
	return append(dst, byte(result.Reason))
}

func readChannelAppendSendResult(body []byte, offset int) (channelappend.SendResult, int, error) {
	var result channelappend.SendResult
	var reason byte
	var err error
	if result.MessageID, offset, err = readUvarint(body, offset); err != nil {
		return channelappend.SendResult{}, offset, err
	}
	if result.MessageSeq, offset, err = readUvarint(body, offset); err != nil {
		return channelappend.SendResult{}, offset, err
	}
	if reason, offset, err = readByte(body, offset, "channel append result reason"); err != nil {
		return channelappend.SendResult{}, offset, err
	}
	result.Reason = channelappend.Reason(reason)
	return result, offset, nil
}

func appendChannelAppendResultError(dst []byte, err error) []byte {
	code := channelAppendErrorCode(err)
	dst = appendString(dst, code)
	if err == nil {
		return appendString(dst, "")
	}
	return appendString(dst, err.Error())
}

func readChannelAppendResultError(body []byte, offset int) (error, int, error) {
	codeRaw, next, err := readBytesSlice(body, offset)
	if err != nil {
		return nil, offset, err
	}
	offset = next
	msgRaw, next, err := readBytesSlice(body, offset)
	if err != nil {
		return nil, offset, err
	}
	offset = next
	switch string(codeRaw) {
	case rpcStatusOK:
		return nil, offset, nil
	case channelAppendErrCodeNotSubmitted:
		return channelappend.ErrAppendNotSubmitted, offset, nil
	case channelAppendErrCodeNotSubmittedNotReady:
		return errors.Join(channelappend.ErrAppendNotSubmitted, channelappend.ErrRouteNotReady), offset, nil
	case channelAppendErrCodeNotSubmittedPressure:
		return errors.Join(channelappend.ErrAppendNotSubmitted, channelappend.ErrBackpressured), offset, nil
	case channelAppendErrCodeNotLeader:
		return channelappend.ErrNotLeader, offset, nil
	case channelAppendErrCodeNotChannelAuthority:
		return channelappend.ErrNotChannelAuthority, offset, nil
	case channelAppendErrCodeStaleRoute:
		return channelappend.ErrStaleRoute, offset, nil
	case channelAppendErrCodeRouteNotReady:
		return channelappend.ErrRouteNotReady, offset, nil
	case channelAppendErrCodeBackpressured:
		return channelappend.ErrBackpressured, offset, nil
	case channelAppendErrCodeAppendResultMissing:
		return channelappend.ErrAppendResultMissing, offset, nil
	case channelAppendErrCodeChannelBusy:
		return channelappend.ErrChannelBusy, offset, nil
	case channelAppendErrCodeContextCanceled:
		return context.Canceled, offset, nil
	case channelAppendErrCodeContextDeadlineExceeded:
		return context.DeadlineExceeded, offset, nil
	case channelAppendErrCodeRejected:
		msg := string(msgRaw)
		if msg == "" {
			msg = "channel append result rejected"
		}
		return fmt.Errorf("internal/access/node: %s", msg), offset, nil
	default:
		return nil, offset, fmt.Errorf("internal/access/node: unknown channel append result error code %q", string(codeRaw))
	}
}

func channelAppendErrorCode(err error) string {
	switch {
	case err == nil:
		return rpcStatusOK
	case errors.Is(err, channelappend.ErrAppendNotSubmitted):
		if errors.Is(err, channelappend.ErrRouteNotReady) {
			return channelAppendErrCodeNotSubmittedNotReady
		}
		if errors.Is(err, channelappend.ErrBackpressured) {
			return channelAppendErrCodeNotSubmittedPressure
		}
		return channelAppendErrCodeNotSubmitted
	case errors.Is(err, channelappend.ErrNotLeader):
		return channelAppendErrCodeNotLeader
	case errors.Is(err, channelappend.ErrNotChannelAuthority):
		return channelAppendErrCodeNotChannelAuthority
	case errors.Is(err, channelappend.ErrStaleRoute):
		return channelAppendErrCodeStaleRoute
	case errors.Is(err, channelappend.ErrRouteNotReady):
		return channelAppendErrCodeRouteNotReady
	case errors.Is(err, channelappend.ErrBackpressured):
		return channelAppendErrCodeBackpressured
	case errors.Is(err, channelappend.ErrAppendResultMissing):
		return channelAppendErrCodeAppendResultMissing
	case errors.Is(err, channelappend.ErrChannelBusy):
		return channelAppendErrCodeChannelBusy
	case errors.Is(err, context.Canceled):
		return channelAppendErrCodeContextCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return channelAppendErrCodeContextDeadlineExceeded
	default:
		return channelAppendErrCodeRejected
	}
}

func appendChannelAppendStringSlice(dst []byte, values []string) []byte {
	dst = appendUvarint(dst, uint64(len(values)))
	for _, value := range values {
		dst = appendString(dst, value)
	}
	return dst
}

func readChannelAppendStringSlice(body []byte, offset int, label string) ([]string, int, error) {
	count, next, err := readUvarint(body, offset)
	if err != nil {
		return nil, offset, err
	}
	offset = next
	if count == 0 {
		return nil, offset, nil
	}
	if err := validateChannelAppendCollectionLen(count, len(body)-offset, label); err != nil {
		return nil, offset, err
	}
	values := make([]string, 0, int(count))
	for i := uint64(0); i < count; i++ {
		var value string
		if value, offset, err = readString(body, offset); err != nil {
			return nil, offset, err
		}
		values = append(values, value)
	}
	return values, offset, nil
}

func appendChannelAppendBool(dst []byte, value bool) []byte {
	if value {
		return append(dst, 1)
	}
	return append(dst, 0)
}

func readChannelAppendBool(body []byte, offset int, label string) (bool, int, error) {
	v, next, err := readByte(body, offset, label)
	if err != nil {
		return false, offset, err
	}
	switch v {
	case 0:
		return false, next, nil
	case 1:
		return true, next, nil
	default:
		return false, offset, fmt.Errorf("internal/access/node: invalid %s flag", label)
	}
}

func validateChannelAppendCollectionLen(count uint64, remaining int, label string) error {
	if count > maxChannelAppendCollectionLen {
		return fmt.Errorf("internal/access/node: %s length exceeds limit", label)
	}
	if count > uint64(remaining) {
		return fmt.Errorf("internal/access/node: %s length exceeds payload", label)
	}
	return nil
}
