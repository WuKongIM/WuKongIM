package node

import (
	"bytes"
	"fmt"
	"math/bits"
	"sync"

	channelappendcontract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	runtimedelivery "github.com/WuKongIM/WuKongIM/internal/runtime/delivery"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
)

var (
	deliveryRPCRequestMagic        = [...]byte{'W', 'K', 'V', 'D', 1}
	deliveryRPCContentRequestMagic = [...]byte{'W', 'K', 'V', 'D', 2}
	deliveryRPCResponseMagic       = [...]byte{'W', 'K', 'V', 'd', 1}
)

const (
	maxDeliveryRPCCollectionLen = 4096
	maxPooledDeliveryArenaBytes = 64 << 10
	maxPooledDeliveryRouteSpans = 512
)

type deliveryStringSpan struct {
	start uint32
	end   uint32
}

type deliveryRouteStringSpans struct {
	uid    deliveryStringSpan
	device deliveryStringSpan
}

type deliveryDecodeScratch struct {
	arena      []byte
	routeSpans []deliveryRouteStringSpans
	routes     []onlinedelivery.Route
	result     onlinedelivery.OwnerPushResult
}

var deliveryDecodeScratchPool = sync.Pool{
	New: func() any {
		return &deliveryDecodeScratch{
			arena:      make([]byte, 0, 1024),
			routeSpans: make([]deliveryRouteStringSpans, 0, 64),
			routes:     make([]onlinedelivery.Route, 0, 64),
			result: onlinedelivery.OwnerPushResult{
				Accepted: make([]onlinedelivery.Route, 0, 64),
			},
		}
	},
}

func putDeliveryDecodeScratch(s *deliveryDecodeScratch) {
	if s == nil {
		return
	}
	if cap(s.arena) > maxPooledDeliveryArenaBytes {
		s.arena = nil
	} else {
		s.arena = s.arena[:0]
	}
	if cap(s.routeSpans) > maxPooledDeliveryRouteSpans {
		s.routeSpans = nil
	} else {
		s.routeSpans = s.routeSpans[:0]
	}
	clear(s.routes[:cap(s.routes)])
	if cap(s.routes) > maxPooledDeliveryRouteSpans {
		s.routes = nil
	} else {
		s.routes = s.routes[:0]
	}
	clear(s.result.Accepted[:cap(s.result.Accepted)])
	if cap(s.result.Accepted) > maxPooledDeliveryRouteSpans {
		s.result.Accepted = nil
	} else {
		s.result.Accepted = s.result.Accepted[:0]
	}
	clear(s.result.Retryable[:cap(s.result.Retryable)])
	if cap(s.result.Retryable) > maxPooledDeliveryRouteSpans {
		s.result.Retryable = nil
	} else {
		s.result.Retryable = s.result.Retryable[:0]
	}
	clear(s.result.Dropped[:cap(s.result.Dropped)])
	if cap(s.result.Dropped) > maxPooledDeliveryRouteSpans {
		s.result.Dropped = nil
	} else {
		s.result.Dropped = s.result.Dropped[:0]
	}
	deliveryDecodeScratchPool.Put(s)
}

func uvarintLen(v uint64) int {
	if v == 0 {
		return 1
	}
	return (bits.Len64(v) + 6) / 7
}

func varintLen(v int64) int {
	ux := uint64(v) << 1
	if v < 0 {
		ux = ^ux
	}
	return uvarintLen(ux)
}

func stringFieldLen(s string) int {
	return uvarintLen(uint64(len(s))) + len(s)
}

func bytesFieldLen(b []byte) int {
	return uvarintLen(uint64(len(b))) + len(b)
}

func stringSliceFieldLen(values []string) int {
	size := uvarintLen(uint64(len(values)))
	for _, value := range values {
		size += stringFieldLen(value)
	}
	return size
}

func deliveryRouteWireSize(uid, deviceID string, ownerNodeID, ownerBootID, ownerSeq, sessionID uint64) int {
	return stringFieldLen(uid) +
		uvarintLen(ownerNodeID) +
		uvarintLen(ownerBootID) +
		uvarintLen(ownerSeq) +
		uvarintLen(sessionID) +
		stringFieldLen(deviceID) +
		2
}

func deliveryPushRequestSize(cmd runtimedelivery.PushCommand, version byte) int {
	env := cmd.Envelope
	size := len(deliveryRPCRequestMagic) +
		uvarintLen(cmd.OwnerNodeID) +
		uvarintLen(env.MessageID) +
		uvarintLen(env.MessageSeq) +
		stringFieldLen(env.ChannelID) +
		1 +
		stringFieldLen(env.FromUID) +
		uvarintLen(env.SenderNodeID) +
		uvarintLen(env.SenderSessionID) +
		stringFieldLen(env.ClientMsgNo) +
		1 +
		bytesFieldLen(env.Payload) +
		stringSliceFieldLen(env.MessageScopedUIDs)
	if version == 2 {
		size += 1 +
			stringFieldLen(env.Topic) +
			uvarintLen(uint64(env.Expire)) +
			varintLen(env.ServerTimestampMS) +
			1 +
			bytesFieldLen(env.PublicationMetadata)
	}
	size += uvarintLen(uint64(len(cmd.Routes)))
	for _, route := range cmd.Routes {
		size += deliveryRouteWireSize(route.UID, route.DeviceID, route.OwnerNodeID, route.OwnerBootID, route.OwnerSeq, route.SessionID)
	}
	return size
}

func deliveryPushResponseSize(resp deliveryPushResponse) int {
	size := len(deliveryRPCResponseMagic) + stringFieldLen(resp.Status)
	for _, routes := range [][]runtimedelivery.Route{resp.Result.Accepted, resp.Result.Retryable, resp.Result.Dropped} {
		size += uvarintLen(uint64(len(routes)))
		for _, route := range routes {
			size += deliveryRouteWireSize(route.UID, route.DeviceID, route.OwnerNodeID, route.OwnerBootID, route.OwnerSeq, route.SessionID)
		}
	}
	return size
}

func onlineDeliveryPushRequestSize(push onlinedelivery.OwnerPush, version byte) int {
	env := push.Event
	size := len(deliveryRPCRequestMagic) +
		uvarintLen(push.OwnerNodeID) +
		uvarintLen(env.MessageID) +
		uvarintLen(env.MessageSeq) +
		stringFieldLen(env.ChannelID) +
		1 +
		stringFieldLen(env.FromUID) +
		uvarintLen(env.SenderNodeID) +
		uvarintLen(env.SenderSessionID) +
		stringFieldLen(env.ClientMsgNo) +
		1 +
		bytesFieldLen(env.Payload) +
		stringSliceFieldLen(env.MessageScopedUIDs)
	if version == 2 {
		size += 1 +
			stringFieldLen(env.Topic) +
			uvarintLen(uint64(env.Expire)) +
			varintLen(env.ServerTimestampMS) +
			1 +
			bytesFieldLen(env.PublicationMetadata)
	}
	size += uvarintLen(uint64(len(push.Routes)))
	for _, route := range push.Routes {
		size += deliveryRouteWireSize(route.UID, route.DeviceID, route.OwnerNodeID, route.OwnerBootID, route.OwnerSeq, route.SessionID)
	}
	return size
}

func onlineDeliveryPushResponseSize(status string, result onlinedelivery.OwnerPushResult) int {
	size := len(deliveryRPCResponseMagic) + stringFieldLen(status)
	for _, routes := range [][]onlinedelivery.Route{result.Accepted, result.Retryable, result.Dropped} {
		size += uvarintLen(uint64(len(routes)))
		for _, route := range routes {
			size += deliveryRouteWireSize(route.UID, route.DeviceID, route.OwnerNodeID, route.OwnerBootID, route.OwnerSeq, route.SessionID)
		}
	}
	return size
}

func appendOnlineDeliveryRoutes(dst []byte, routes []onlinedelivery.Route) []byte {
	dst = appendUvarint(dst, uint64(len(routes)))
	for _, route := range routes {
		dst = appendString(dst, route.UID)
		dst = appendUvarint(dst, route.OwnerNodeID)
		dst = appendUvarint(dst, route.OwnerBootID)
		dst = appendUvarint(dst, route.OwnerSeq)
		dst = appendUvarint(dst, route.SessionID)
		dst = appendString(dst, route.DeviceID)
		dst = append(dst, route.DeviceFlag, route.DeviceLevel)
	}
	return dst
}

func onlineDeliveryPushRequestMagicAndSize(push onlinedelivery.OwnerPush) ([5]byte, int, error) {
	magic := deliveryRPCRequestMagic
	env := push.Event
	if len(env.PublicationMetadata) != 0 {
		if err := publication.Validate(env.PublicationMetadata); err != nil {
			return [5]byte{}, 0, err
		}
	}
	if env.Setting != 0 || env.Topic != "" || env.Expire != 0 || env.ServerTimestampMS != 0 || env.SyncOnce || len(env.PublicationMetadata) != 0 {
		magic = deliveryRPCContentRequestMagic
	}
	return magic, onlineDeliveryPushRequestSize(push, magic[4]), nil
}

func appendOnlineDeliveryPushRequest(dst []byte, push onlinedelivery.OwnerPush, magic [5]byte) []byte {
	env := push.Event
	version := magic[4]
	dst = append(dst, magic[:]...)
	dst = appendUvarint(dst, push.OwnerNodeID)
	dst = appendUvarint(dst, env.MessageID)
	dst = appendUvarint(dst, env.MessageSeq)
	dst = appendString(dst, env.ChannelID)
	dst = append(dst, env.ChannelType)
	dst = appendString(dst, env.FromUID)
	dst = appendUvarint(dst, env.SenderNodeID)
	dst = appendUvarint(dst, env.SenderSessionID)
	dst = appendString(dst, env.ClientMsgNo)
	if env.RedDot {
		dst = append(dst, 1)
	} else {
		dst = append(dst, 0)
	}
	dst = appendBytes(dst, env.Payload)
	dst = appendStringSlice(dst, env.MessageScopedUIDs)
	if version == 2 {
		dst = append(dst, env.Setting)
		dst = appendString(dst, env.Topic)
		dst = appendUvarint(dst, uint64(env.Expire))
		dst = appendVarint(dst, env.ServerTimestampMS)
		dst = appendBoolByte(dst, env.SyncOnce)
		dst = appendBytes(dst, env.PublicationMetadata)
	}
	dst = appendOnlineDeliveryRoutes(dst, push.Routes)
	return dst
}

func encodeOnlineDeliveryPushRequest(push onlinedelivery.OwnerPush) ([]byte, error) {
	magic, size, err := onlineDeliveryPushRequestMagicAndSize(push)
	if err != nil {
		return nil, err
	}
	return appendOnlineDeliveryPushRequest(make([]byte, 0, size), push, magic), nil
}

func readStringBytesView(body []byte, offset int) ([]byte, int, error) {
	n, next, err := readUvarint(body, offset)
	if err != nil {
		return nil, offset, err
	}
	offset = next
	if n > uint64(len(body)-offset) {
		return nil, offset, fmt.Errorf("internal/access/node: short string")
	}
	if n == 0 {
		return nil, offset, nil
	}
	end := offset + int(n)
	return body[offset:end:end], end, nil
}

func readStringIntoArena(body []byte, offset int, arena *[]byte) (deliveryStringSpan, int, error) {
	raw, end, err := readStringBytesView(body, offset)
	if err != nil || len(raw) == 0 {
		return deliveryStringSpan{}, end, err
	}
	start := uint32(len(*arena))
	*arena = append(*arena, raw...)
	return deliveryStringSpan{start: start, end: uint32(len(*arena))}, end, nil
}

func readBytesBorrowed(body []byte, offset int) ([]byte, int, error) {
	n, next, err := readUvarint(body, offset)
	if err != nil {
		return nil, offset, err
	}
	offset = next
	if n > uint64(len(body)-offset) {
		return nil, offset, fmt.Errorf("internal/access/node: short bytes")
	}
	if n == 0 {
		return nil, offset, nil
	}
	end := offset + int(n)
	return body[offset:end:end], end, nil
}

func readPublicationBytesBorrowed(body []byte, offset int) ([]byte, int, error) {
	size, next, err := readUvarint(body, offset)
	if err != nil {
		return nil, offset, err
	}
	if size > publication.MaxEncodedBytes || size > uint64(len(body)-next) {
		return nil, offset, publication.ErrTooLarge
	}
	if size == 0 {
		return nil, next, nil
	}
	end := next + int(size)
	value := body[next:end:end]
	if err := publication.Validate(value); err != nil {
		return nil, offset, err
	}
	return value, end, nil
}

func skipString(body []byte, offset int) (int, error) {
	n, next, err := readUvarint(body, offset)
	if err != nil {
		return offset, err
	}
	offset = next
	if n > uint64(len(body)-offset) {
		return offset, fmt.Errorf("internal/access/node: short string")
	}
	return offset + int(n), nil
}

func spanString(arena string, span deliveryStringSpan) string {
	if span.start == span.end {
		return ""
	}
	return arena[span.start:span.end]
}

func readKnownDeliveryStatus(body []byte, offset int) (string, int, error) {
	n, next, err := readUvarint(body, offset)
	if err != nil {
		return "", offset, err
	}
	offset = next
	if n > uint64(len(body)-offset) {
		return "", offset, fmt.Errorf("internal/access/node: short string")
	}
	raw := body[offset : offset+int(n)]
	end := offset + int(n)
	if bytes.Equal(raw, []byte(rpcStatusOK)) {
		return rpcStatusOK, end, nil
	}
	if bytes.Equal(raw, []byte(rpcStatusRejected)) {
		return rpcStatusRejected, end, nil
	}
	return string(raw), end, nil
}

func decodeOnlineDeliveryPushRequest(body []byte) (onlinedelivery.OwnerPush, error) {
	scratch := deliveryDecodeScratchPool.Get().(*deliveryDecodeScratch)
	defer putDeliveryDecodeScratch(scratch)
	return decodeOnlineDeliveryPushRequestInto(body, scratch, false, false)
}

func decodeOnlineDeliveryPushRequestInto(
	body []byte,
	scratch *deliveryDecodeScratch,
	reuseRoutes bool,
	borrowPayload bool,
) (onlinedelivery.OwnerPush, error) {
	if !hasMagic(body, deliveryRPCRequestMagic[:]) && !hasMagic(body, deliveryRPCContentRequestMagic[:]) {
		return onlinedelivery.OwnerPush{}, fmt.Errorf("internal/access/node: invalid delivery request codec")
	}
	version := body[4]
	offset := len(deliveryRPCRequestMagic)
	var push onlinedelivery.OwnerPush
	var env channelappendcontract.CommittedEnvelope
	var redDot byte
	var err error
	if push.OwnerNodeID, offset, err = readUvarint(body, offset); err != nil {
		return onlinedelivery.OwnerPush{}, err
	}
	if env.MessageID, offset, err = readUvarint(body, offset); err != nil {
		return onlinedelivery.OwnerPush{}, err
	}
	if env.MessageSeq, offset, err = readUvarint(body, offset); err != nil {
		return onlinedelivery.OwnerPush{}, err
	}
	// Borrow ChannelID bytes from body until routeCount is known: for single-route
	// pushes (routeCount == 1) there are no unrelated sessions to pin, so ChannelID
	// and routes[0].UID pack cleanly into scratch.arena (1 allocation total). For
	// multi-route fanouts, ChannelID and per-route UIDs remain individually copied
	// so AckTracker entries never pin a batch-wide string arena across sessions.
	var channelIDRaw []byte
	if channelIDRaw, offset, err = readBytesBorrowed(body, offset); err != nil {
		return onlinedelivery.OwnerPush{}, err
	}
	if env.ChannelType, offset, err = readByte(body, offset, "delivery channel type"); err != nil {
		return onlinedelivery.OwnerPush{}, err
	}

	var fromSpan, clientMsgNoSpan, topicSpan deliveryStringSpan
	var fromRaw []byte
	if fromRaw, offset, err = readStringBytesView(body, offset); err != nil {
		return onlinedelivery.OwnerPush{}, err
	}
	if len(fromRaw) > 0 {
		if s, ok := internNodeRPCBytes(fromRaw); ok {
			env.FromUID = s
		} else {
			start := uint32(len(scratch.arena))
			scratch.arena = append(scratch.arena, fromRaw...)
			fromSpan = deliveryStringSpan{start: start, end: uint32(len(scratch.arena))}
		}
	}
	if env.SenderNodeID, offset, err = readUvarint(body, offset); err != nil {
		return onlinedelivery.OwnerPush{}, err
	}
	if env.SenderSessionID, offset, err = readUvarint(body, offset); err != nil {
		return onlinedelivery.OwnerPush{}, err
	}
	if clientMsgNoSpan, offset, err = readStringIntoArena(body, offset, &scratch.arena); err != nil {
		return onlinedelivery.OwnerPush{}, err
	}
	if redDot, offset, err = readByte(body, offset, "delivery red dot"); err != nil {
		return onlinedelivery.OwnerPush{}, err
	}
	switch redDot {
	case 0:
		env.RedDot = false
	case 1:
		env.RedDot = true
	default:
		return onlinedelivery.OwnerPush{}, fmt.Errorf("internal/access/node: invalid delivery red dot flag")
	}
	if borrowPayload {
		if env.Payload, offset, err = readBytesBorrowed(body, offset); err != nil {
			return onlinedelivery.OwnerPush{}, err
		}
	} else {
		if env.Payload, offset, err = readBytes(body, offset); err != nil {
			return onlinedelivery.OwnerPush{}, err
		}
	}
	if env.MessageScopedUIDs, offset, err = readStringSlice(body, offset, "delivery message scoped uids"); err != nil {
		return onlinedelivery.OwnerPush{}, err
	}
	if version == 2 {
		if env.Setting, offset, err = readByte(body, offset, "delivery setting"); err != nil {
			return onlinedelivery.OwnerPush{}, err
		}
		var topicRaw []byte
		if topicRaw, offset, err = readStringBytesView(body, offset); err != nil {
			return onlinedelivery.OwnerPush{}, err
		}
		if len(topicRaw) > 0 {
			if s, ok := internNodeRPCBytes(topicRaw); ok {
				env.Topic = s
			} else {
				start := uint32(len(scratch.arena))
				scratch.arena = append(scratch.arena, topicRaw...)
				topicSpan = deliveryStringSpan{start: start, end: uint32(len(scratch.arena))}
			}
		}
		expire, next, err := readUvarint(body, offset)
		if err != nil {
			return onlinedelivery.OwnerPush{}, err
		}
		if expire > uint64(^uint32(0)) {
			return onlinedelivery.OwnerPush{}, fmt.Errorf("internal/access/node: delivery expire overflows uint32")
		}
		env.Expire, offset = uint32(expire), next
		if env.ServerTimestampMS, offset, err = readVarint(body, offset); err != nil {
			return onlinedelivery.OwnerPush{}, err
		}
		if env.SyncOnce, offset, err = readBoolByte(body, offset, "delivery sync once"); err != nil {
			return onlinedelivery.OwnerPush{}, err
		}
		if borrowPayload {
			if env.PublicationMetadata, offset, err = readPublicationBytesBorrowed(body, offset); err != nil {
				return onlinedelivery.OwnerPush{}, err
			}
		} else {
			if env.PublicationMetadata, offset, err = readPublicationBytes(body, offset); err != nil {
				return onlinedelivery.OwnerPush{}, err
			}
		}
	}

	routeCount, next, err := readUvarint(body, offset)
	if err != nil {
		return onlinedelivery.OwnerPush{}, err
	}
	offset = next
	var (
		channelIDSpan      deliveryStringSpan
		singleRouteUIDSpan deliveryStringSpan
		packSingleRoute    = routeCount == 1
	)
	if len(channelIDRaw) > 0 {
		if s, ok := internNodeRPCBytes(channelIDRaw); ok {
			env.ChannelID = s
		} else if packSingleRoute {
			start := len(scratch.arena)
			scratch.arena = append(scratch.arena, channelIDRaw...)
			channelIDSpan = deliveryStringSpan{start: uint32(start), end: uint32(len(scratch.arena))}
		} else {
			env.ChannelID = string(channelIDRaw)
		}
	}
	if routeCount > 0 {
		if err := validateDeliveryCollectionLen(routeCount, len(body)-offset, "delivery routes"); err != nil {
			return onlinedelivery.OwnerPush{}, err
		}
		n := int(routeCount)
		var routes []onlinedelivery.Route
		if reuseRoutes {
			if cap(scratch.routes) < n {
				scratch.routes = make([]onlinedelivery.Route, n)
			} else {
				scratch.routes = scratch.routes[:n]
			}
			routes = scratch.routes
		} else {
			routes = make([]onlinedelivery.Route, n)
		}
		if cap(scratch.routeSpans) < n {
			scratch.routeSpans = make([]deliveryRouteStringSpans, n)
		} else {
			scratch.routeSpans = scratch.routeSpans[:n]
		}
		var recentDevices [4]deliveryStringSpan
		recentDeviceCount := 0
		recentDeviceNext := 0
		for i := 0; i < n; i++ {
			var route onlinedelivery.Route
			var uidRaw []byte
			if uidRaw, offset, err = readStringBytesView(body, offset); err != nil {
				return onlinedelivery.OwnerPush{}, err
			}
			if len(uidRaw) > 0 {
				if s, ok := internNodeRPCBytes(uidRaw); ok {
					route.UID = s
				} else if packSingleRoute {
					start := len(scratch.arena)
					scratch.arena = append(scratch.arena, uidRaw...)
					singleRouteUIDSpan = deliveryStringSpan{start: uint32(start), end: uint32(len(scratch.arena))}
				} else {
					route.UID = string(uidRaw)
				}
			}
			if route.OwnerNodeID, offset, err = readUvarint(body, offset); err != nil {
				return onlinedelivery.OwnerPush{}, err
			}
			if route.OwnerBootID, offset, err = readUvarint(body, offset); err != nil {
				return onlinedelivery.OwnerPush{}, err
			}
			if route.OwnerSeq, offset, err = readUvarint(body, offset); err != nil {
				return onlinedelivery.OwnerPush{}, err
			}
			if route.SessionID, offset, err = readUvarint(body, offset); err != nil {
				return onlinedelivery.OwnerPush{}, err
			}
			var devRaw []byte
			if devRaw, offset, err = readStringBytesView(body, offset); err != nil {
				return onlinedelivery.OwnerPush{}, err
			}
			scratch.routeSpans[i].device = deliveryStringSpan{}
			if len(devRaw) > 0 {
				if s, ok := internNodeRPCBytes(devRaw); ok {
					route.DeviceID = s
				} else {
					buf := scratch.arena
					matched := false
					for j := 0; j < recentDeviceCount; j++ {
						span := recentDevices[j]
						if bytes.Equal(devRaw, buf[span.start:span.end]) {
							scratch.routeSpans[i].device = span
							matched = true
							break
						}
					}
					if !matched {
						start := uint32(len(buf))
						scratch.arena = append(buf, devRaw...)
						span := deliveryStringSpan{start: start, end: uint32(len(scratch.arena))}
						scratch.routeSpans[i].device = span
						recentDevices[recentDeviceNext] = span
						recentDeviceNext = (recentDeviceNext + 1) & 3
						if recentDeviceCount < len(recentDevices) {
							recentDeviceCount++
						}
					}
				}
			}
			if route.DeviceFlag, offset, err = readByte(body, offset, "delivery device flag"); err != nil {
				return onlinedelivery.OwnerPush{}, err
			}
			if route.DeviceLevel, offset, err = readByte(body, offset, "delivery device level"); err != nil {
				return onlinedelivery.OwnerPush{}, err
			}
			routes[i] = route
		}
		push.Routes = routes
	}
	if offset != len(body) {
		return onlinedelivery.OwnerPush{}, fmt.Errorf("internal/access/node: trailing delivery request bytes")
	}

	if len(scratch.arena) > 0 {
		arena := string(scratch.arena)
		if channelIDSpan.end > channelIDSpan.start {
			env.ChannelID = spanString(arena, channelIDSpan)
		}
		if singleRouteUIDSpan.end > singleRouteUIDSpan.start && len(push.Routes) == 1 {
			push.Routes[0].UID = spanString(arena, singleRouteUIDSpan)
		}
		if fromSpan.end > fromSpan.start {
			env.FromUID = spanString(arena, fromSpan)
		}
		if clientMsgNoSpan.end > clientMsgNoSpan.start {
			env.ClientMsgNo = spanString(arena, clientMsgNoSpan)
		}
		if topicSpan.end > topicSpan.start {
			env.Topic = spanString(arena, topicSpan)
		}
		for i := range push.Routes {
			if span := scratch.routeSpans[i].device; span.end > span.start {
				push.Routes[i].DeviceID = spanString(arena, span)
			}
		}
	}
	push.Event = env
	return push, nil
}

func appendOnlineDeliveryPushResponse(dst []byte, status string, result onlinedelivery.OwnerPushResult) []byte {
	dst = append(dst, deliveryRPCResponseMagic[:]...)
	dst = appendString(dst, status)
	dst = appendOnlineDeliveryRoutes(dst, result.Accepted)
	dst = appendOnlineDeliveryRoutes(dst, result.Retryable)
	dst = appendOnlineDeliveryRoutes(dst, result.Dropped)
	return dst
}

func encodeOnlineDeliveryPushResponse(status string, result onlinedelivery.OwnerPushResult) ([]byte, error) {
	dst := make([]byte, 0, onlineDeliveryPushResponseSize(status, result))
	return appendOnlineDeliveryPushResponse(dst, status, result), nil
}

func readOnlineDeliveryRoutesIntoArena(
	body []byte,
	offset int,
	scratch *deliveryDecodeScratch,
) ([]onlinedelivery.Route, int, int, error) {
	count, next, err := readUvarint(body, offset)
	if err != nil {
		return nil, offset, 0, err
	}
	offset = next
	if count == 0 {
		return nil, offset, len(scratch.routeSpans), nil
	}
	if err := validateDeliveryCollectionLen(count, len(body)-offset, "delivery routes"); err != nil {
		return nil, offset, 0, err
	}
	n := int(count)
	routes := make([]onlinedelivery.Route, n)
	spanStart := len(scratch.routeSpans)
	for i := 0; i < n; i++ {
		var route onlinedelivery.Route
		var spans deliveryRouteStringSpans
		var uidRaw []byte
		if uidRaw, offset, err = readStringBytesView(body, offset); err != nil {
			return nil, offset, 0, err
		}
		if len(uidRaw) > 0 {
			if s, ok := internNodeRPCBytes(uidRaw); ok {
				route.UID = s
			} else {
				start := uint32(len(scratch.arena))
				scratch.arena = append(scratch.arena, uidRaw...)
				spans.uid = deliveryStringSpan{start: start, end: uint32(len(scratch.arena))}
			}
		}
		if route.OwnerNodeID, offset, err = readUvarint(body, offset); err != nil {
			return nil, offset, 0, err
		}
		if route.OwnerBootID, offset, err = readUvarint(body, offset); err != nil {
			return nil, offset, 0, err
		}
		if route.OwnerSeq, offset, err = readUvarint(body, offset); err != nil {
			return nil, offset, 0, err
		}
		if route.SessionID, offset, err = readUvarint(body, offset); err != nil {
			return nil, offset, 0, err
		}
		var devRaw []byte
		if devRaw, offset, err = readStringBytesView(body, offset); err != nil {
			return nil, offset, 0, err
		}
		if len(devRaw) > 0 {
			if s, ok := internNodeRPCBytes(devRaw); ok {
				route.DeviceID = s
			} else {
				start := uint32(len(scratch.arena))
				scratch.arena = append(scratch.arena, devRaw...)
				spans.device = deliveryStringSpan{start: start, end: uint32(len(scratch.arena))}
			}
		}
		if route.DeviceFlag, offset, err = readByte(body, offset, "delivery device flag"); err != nil {
			return nil, offset, 0, err
		}
		if route.DeviceLevel, offset, err = readByte(body, offset, "delivery device level"); err != nil {
			return nil, offset, 0, err
		}
		routes[i] = route
		scratch.routeSpans = append(scratch.routeSpans, spans)
	}
	return routes, offset, spanStart, nil
}

func decodeOnlineDeliveryPushResponse(body []byte) (string, onlinedelivery.OwnerPushResult, error) {
	if !hasMagic(body, deliveryRPCResponseMagic[:]) {
		return "", onlinedelivery.OwnerPushResult{}, fmt.Errorf("internal/access/node: invalid delivery response codec")
	}
	offset := len(deliveryRPCResponseMagic)
	status, offset, err := readKnownDeliveryStatus(body, offset)
	if err != nil {
		return "", onlinedelivery.OwnerPushResult{}, err
	}
	scratch := deliveryDecodeScratchPool.Get().(*deliveryDecodeScratch)
	defer putDeliveryDecodeScratch(scratch)

	var result onlinedelivery.OwnerPushResult
	var acceptedSpanStart, retryableSpanStart, droppedSpanStart int
	if result.Accepted, offset, acceptedSpanStart, err = readOnlineDeliveryRoutesIntoArena(body, offset, scratch); err != nil {
		return "", onlinedelivery.OwnerPushResult{}, err
	}
	if result.Retryable, offset, retryableSpanStart, err = readOnlineDeliveryRoutesIntoArena(body, offset, scratch); err != nil {
		return "", onlinedelivery.OwnerPushResult{}, err
	}
	if result.Dropped, offset, droppedSpanStart, err = readOnlineDeliveryRoutesIntoArena(body, offset, scratch); err != nil {
		return "", onlinedelivery.OwnerPushResult{}, err
	}
	if offset != len(body) {
		return "", onlinedelivery.OwnerPushResult{}, fmt.Errorf("internal/access/node: trailing delivery response bytes")
	}
	if len(scratch.arena) > 0 {
		arena := string(scratch.arena)
		for i := range result.Accepted {
			spans := scratch.routeSpans[acceptedSpanStart+i]
			if spans.uid.end > spans.uid.start {
				result.Accepted[i].UID = spanString(arena, spans.uid)
			}
			if spans.device.end > spans.device.start {
				result.Accepted[i].DeviceID = spanString(arena, spans.device)
			}
		}
		for i := range result.Retryable {
			spans := scratch.routeSpans[retryableSpanStart+i]
			if spans.uid.end > spans.uid.start {
				result.Retryable[i].UID = spanString(arena, spans.uid)
			}
			if spans.device.end > spans.device.start {
				result.Retryable[i].DeviceID = spanString(arena, spans.device)
			}
		}
		for i := range result.Dropped {
			spans := scratch.routeSpans[droppedSpanStart+i]
			if spans.uid.end > spans.uid.start {
				result.Dropped[i].UID = spanString(arena, spans.uid)
			}
			if spans.device.end > spans.device.start {
				result.Dropped[i].DeviceID = spanString(arena, spans.device)
			}
		}
	}
	return status, result, nil
}

func skipOnlineDeliveryRoutes(body []byte, offset int) (int, int, error) {
	count, next, err := readUvarint(body, offset)
	if err != nil {
		return 0, offset, err
	}
	offset = next
	if count == 0 {
		return 0, offset, nil
	}
	if err := validateDeliveryCollectionLen(count, len(body)-offset, "delivery routes"); err != nil {
		return 0, offset, err
	}
	n := int(count)
	for i := 0; i < n; i++ {
		if offset, err = skipString(body, offset); err != nil {
			return 0, offset, err
		}
		if _, offset, err = readUvarint(body, offset); err != nil {
			return 0, offset, err
		}
		if _, offset, err = readUvarint(body, offset); err != nil {
			return 0, offset, err
		}
		if _, offset, err = readUvarint(body, offset); err != nil {
			return 0, offset, err
		}
		if _, offset, err = readUvarint(body, offset); err != nil {
			return 0, offset, err
		}
		if offset, err = skipString(body, offset); err != nil {
			return 0, offset, err
		}
		if _, offset, err = readByte(body, offset, "delivery device flag"); err != nil {
			return 0, offset, err
		}
		if _, offset, err = readByte(body, offset, "delivery device level"); err != nil {
			return 0, offset, err
		}
	}
	return n, offset, nil
}

// decodeOnlineDeliveryPushResponseCounts validates the entire wire response
// while avoiding slice and string arena allocations for Accepted and Dropped
// routes, materializing only Retryable routes when non-empty.
func decodeOnlineDeliveryPushResponseCounts(body []byte) (string, int, []onlinedelivery.Route, int, error) {
	if !hasMagic(body, deliveryRPCResponseMagic[:]) {
		return "", 0, nil, 0, fmt.Errorf("internal/access/node: invalid delivery response codec")
	}
	offset := len(deliveryRPCResponseMagic)
	status, offset, err := readKnownDeliveryStatus(body, offset)
	if err != nil {
		return "", 0, nil, 0, err
	}
	acceptedCount, offset, err := skipOnlineDeliveryRoutes(body, offset)
	if err != nil {
		return "", 0, nil, 0, err
	}
	retryableCount, next, err := readUvarint(body, offset)
	if err != nil {
		return "", 0, nil, 0, err
	}
	var retryable []onlinedelivery.Route
	if retryableCount == 0 {
		offset = next
	} else {
		scratch := deliveryDecodeScratchPool.Get().(*deliveryDecodeScratch)
		defer putDeliveryDecodeScratch(scratch)
		var retryableSpanStart int
		retryable, offset, retryableSpanStart, err = readOnlineDeliveryRoutesIntoArena(body, offset, scratch)
		if err != nil {
			return "", 0, nil, 0, err
		}
		if len(scratch.arena) > 0 {
			arena := string(scratch.arena)
			for i := range retryable {
				spans := scratch.routeSpans[retryableSpanStart+i]
				if spans.uid.end > spans.uid.start {
					retryable[i].UID = spanString(arena, spans.uid)
				}
				if spans.device.end > spans.device.start {
					retryable[i].DeviceID = spanString(arena, spans.device)
				}
			}
		}
	}
	droppedCount, offset, err := skipOnlineDeliveryRoutes(body, offset)
	if err != nil {
		return "", 0, nil, 0, err
	}
	if offset != len(body) {
		return "", 0, nil, 0, fmt.Errorf("internal/access/node: trailing delivery response bytes")
	}
	return status, acceptedCount, retryable, droppedCount, nil
}

// deliveryPushRequest is the deterministic binary DTO for owner-node delivery push calls.
type deliveryPushRequest struct {
	// Command carries one owner-node delivery push batch.
	Command runtimedelivery.PushCommand
}

// deliveryPushResponse is the deterministic binary DTO returned by delivery push calls.
type deliveryPushResponse struct {
	// Status is one of the stable delivery RPC status strings.
	Status string
	// Result reports how the owner node classified pushed routes.
	Result runtimedelivery.PushResult
}

func encodeDeliveryPushRequest(req deliveryPushRequest) ([]byte, error) {
	magic := deliveryRPCRequestMagic
	env := req.Command.Envelope
	if len(env.PublicationMetadata) != 0 {
		if err := publication.Validate(env.PublicationMetadata); err != nil {
			return nil, err
		}
	}
	if env.Setting != 0 || env.Topic != "" || env.Expire != 0 || env.ServerTimestampMS != 0 || env.SyncOnce || len(env.PublicationMetadata) != 0 {
		magic = deliveryRPCContentRequestMagic
	}
	dst := make([]byte, 0, deliveryPushRequestSize(req.Command, magic[4]))
	dst = append(dst, magic[:]...)
	dst = appendDeliveryPushCommand(dst, req.Command, magic[4])
	return dst, nil
}

func decodeDeliveryPushRequest(body []byte) (deliveryPushRequest, error) {
	if !hasMagic(body, deliveryRPCRequestMagic[:]) && !hasMagic(body, deliveryRPCContentRequestMagic[:]) {
		return deliveryPushRequest{}, fmt.Errorf("internal/access/node: invalid delivery request codec")
	}
	offset := len(deliveryRPCRequestMagic)
	var req deliveryPushRequest
	var err error
	if req.Command, offset, err = readDeliveryPushCommand(body, offset, body[4]); err != nil {
		return deliveryPushRequest{}, err
	}
	if offset != len(body) {
		return deliveryPushRequest{}, fmt.Errorf("internal/access/node: trailing delivery request bytes")
	}
	return req, nil
}

func encodeDeliveryPushResponse(resp deliveryPushResponse) ([]byte, error) {
	dst := make([]byte, 0, deliveryPushResponseSize(resp))
	dst = append(dst, deliveryRPCResponseMagic[:]...)
	dst = appendString(dst, resp.Status)
	dst = appendDeliveryPushResult(dst, resp.Result)
	return dst, nil
}

func decodeDeliveryPushResponse(body []byte) (deliveryPushResponse, error) {
	if !hasMagic(body, deliveryRPCResponseMagic[:]) {
		return deliveryPushResponse{}, fmt.Errorf("internal/access/node: invalid delivery response codec")
	}
	offset := len(deliveryRPCResponseMagic)
	var resp deliveryPushResponse
	var err error
	if resp.Status, offset, err = readString(body, offset); err != nil {
		return deliveryPushResponse{}, err
	}
	if resp.Result, offset, err = readDeliveryPushResult(body, offset); err != nil {
		return deliveryPushResponse{}, err
	}
	if offset != len(body) {
		return deliveryPushResponse{}, fmt.Errorf("internal/access/node: trailing delivery response bytes")
	}
	return resp, nil
}

func appendDeliveryPushCommand(dst []byte, cmd runtimedelivery.PushCommand, version byte) []byte {
	dst = appendUvarint(dst, cmd.OwnerNodeID)
	dst = appendDeliveryEnvelope(dst, cmd.Envelope, version)
	return appendDeliveryRoutes(dst, cmd.Routes)
}

func readDeliveryPushCommand(body []byte, offset int, version byte) (runtimedelivery.PushCommand, int, error) {
	var cmd runtimedelivery.PushCommand
	var err error
	if cmd.OwnerNodeID, offset, err = readUvarint(body, offset); err != nil {
		return runtimedelivery.PushCommand{}, offset, err
	}
	if cmd.Envelope, offset, err = readDeliveryEnvelope(body, offset, version); err != nil {
		return runtimedelivery.PushCommand{}, offset, err
	}
	if cmd.Routes, offset, err = readDeliveryRoutes(body, offset); err != nil {
		return runtimedelivery.PushCommand{}, offset, err
	}
	return cmd, offset, nil
}

func appendDeliveryEnvelope(dst []byte, env runtimedelivery.Envelope, version byte) []byte {
	dst = appendUvarint(dst, env.MessageID)
	dst = appendUvarint(dst, env.MessageSeq)
	dst = appendString(dst, env.ChannelID)
	dst = append(dst, env.ChannelType)
	dst = appendString(dst, env.FromUID)
	dst = appendUvarint(dst, env.SenderNodeID)
	dst = appendUvarint(dst, env.SenderSessionID)
	dst = appendString(dst, env.ClientMsgNo)
	if env.RedDot {
		dst = append(dst, 1)
	} else {
		dst = append(dst, 0)
	}
	dst = appendBytes(dst, env.Payload)
	dst = appendStringSlice(dst, env.MessageScopedUIDs)
	if version == 2 {
		dst = append(dst, env.Setting)
		dst = appendString(dst, env.Topic)
		dst = appendUvarint(dst, uint64(env.Expire))
		dst = appendVarint(dst, env.ServerTimestampMS)
		dst = appendBoolByte(dst, env.SyncOnce)
		dst = appendBytes(dst, env.PublicationMetadata)
	}
	return dst
}

func readDeliveryEnvelope(body []byte, offset int, version byte) (runtimedelivery.Envelope, int, error) {
	var env runtimedelivery.Envelope
	var redDot byte
	var err error
	if env.MessageID, offset, err = readUvarint(body, offset); err != nil {
		return runtimedelivery.Envelope{}, offset, err
	}
	if env.MessageSeq, offset, err = readUvarint(body, offset); err != nil {
		return runtimedelivery.Envelope{}, offset, err
	}
	if env.ChannelID, offset, err = readString(body, offset); err != nil {
		return runtimedelivery.Envelope{}, offset, err
	}
	if env.ChannelType, offset, err = readByte(body, offset, "delivery channel type"); err != nil {
		return runtimedelivery.Envelope{}, offset, err
	}
	if env.FromUID, offset, err = readString(body, offset); err != nil {
		return runtimedelivery.Envelope{}, offset, err
	}
	if env.SenderNodeID, offset, err = readUvarint(body, offset); err != nil {
		return runtimedelivery.Envelope{}, offset, err
	}
	if env.SenderSessionID, offset, err = readUvarint(body, offset); err != nil {
		return runtimedelivery.Envelope{}, offset, err
	}
	if env.ClientMsgNo, offset, err = readString(body, offset); err != nil {
		return runtimedelivery.Envelope{}, offset, err
	}
	if redDot, offset, err = readByte(body, offset, "delivery red dot"); err != nil {
		return runtimedelivery.Envelope{}, offset, err
	}
	switch redDot {
	case 0:
		env.RedDot = false
	case 1:
		env.RedDot = true
	default:
		return runtimedelivery.Envelope{}, offset, fmt.Errorf("internal/access/node: invalid delivery red dot flag")
	}
	if env.Payload, offset, err = readBytes(body, offset); err != nil {
		return runtimedelivery.Envelope{}, offset, err
	}
	if env.MessageScopedUIDs, offset, err = readStringSlice(body, offset, "delivery message scoped uids"); err != nil {
		return runtimedelivery.Envelope{}, offset, err
	}
	if version == 2 {
		if env.Setting, offset, err = readByte(body, offset, "delivery setting"); err != nil {
			return runtimedelivery.Envelope{}, offset, err
		}
		if env.Topic, offset, err = readString(body, offset); err != nil {
			return runtimedelivery.Envelope{}, offset, err
		}
		expire, next, err := readUvarint(body, offset)
		if err != nil {
			return runtimedelivery.Envelope{}, offset, err
		}
		if expire > uint64(^uint32(0)) {
			return runtimedelivery.Envelope{}, offset, fmt.Errorf("internal/access/node: delivery expire overflows uint32")
		}
		env.Expire, offset = uint32(expire), next
		if env.ServerTimestampMS, offset, err = readVarint(body, offset); err != nil {
			return runtimedelivery.Envelope{}, offset, err
		}
		if env.SyncOnce, offset, err = readBoolByte(body, offset, "delivery sync once"); err != nil {
			return runtimedelivery.Envelope{}, offset, err
		}
		if env.PublicationMetadata, offset, err = readPublicationBytes(body, offset); err != nil {
			return runtimedelivery.Envelope{}, offset, err
		}
	}
	return env, offset, nil
}

func appendDeliveryPushResult(dst []byte, result runtimedelivery.PushResult) []byte {
	dst = appendDeliveryRoutes(dst, result.Accepted)
	dst = appendDeliveryRoutes(dst, result.Retryable)
	return appendDeliveryRoutes(dst, result.Dropped)
}

func readDeliveryPushResult(body []byte, offset int) (runtimedelivery.PushResult, int, error) {
	var result runtimedelivery.PushResult
	var err error
	if result.Accepted, offset, err = readDeliveryRoutes(body, offset); err != nil {
		return runtimedelivery.PushResult{}, offset, err
	}
	if result.Retryable, offset, err = readDeliveryRoutes(body, offset); err != nil {
		return runtimedelivery.PushResult{}, offset, err
	}
	if result.Dropped, offset, err = readDeliveryRoutes(body, offset); err != nil {
		return runtimedelivery.PushResult{}, offset, err
	}
	return result, offset, nil
}

func appendDeliveryRoutes(dst []byte, routes []runtimedelivery.Route) []byte {
	dst = appendUvarint(dst, uint64(len(routes)))
	for _, route := range routes {
		dst = appendDeliveryRoute(dst, route)
	}
	return dst
}

func readDeliveryRoutes(body []byte, offset int) ([]runtimedelivery.Route, int, error) {
	count, next, err := readUvarint(body, offset)
	if err != nil {
		return nil, offset, err
	}
	offset = next
	if count == 0 {
		return nil, offset, nil
	}
	if err := validateDeliveryCollectionLen(count, len(body)-offset, "delivery routes"); err != nil {
		return nil, offset, err
	}
	routes := make([]runtimedelivery.Route, 0, int(count))
	for i := uint64(0); i < count; i++ {
		var route runtimedelivery.Route
		if route, offset, err = readDeliveryRoute(body, offset); err != nil {
			return nil, offset, err
		}
		routes = append(routes, route)
	}
	return routes, offset, nil
}

func appendDeliveryRoute(dst []byte, route runtimedelivery.Route) []byte {
	dst = appendString(dst, route.UID)
	dst = appendUvarint(dst, route.OwnerNodeID)
	dst = appendUvarint(dst, route.OwnerBootID)
	dst = appendUvarint(dst, route.OwnerSeq)
	dst = appendUvarint(dst, route.SessionID)
	dst = appendString(dst, route.DeviceID)
	dst = append(dst, route.DeviceFlag, route.DeviceLevel)
	return dst
}

func readDeliveryRoute(body []byte, offset int) (runtimedelivery.Route, int, error) {
	var route runtimedelivery.Route
	var err error
	if route.UID, offset, err = readString(body, offset); err != nil {
		return runtimedelivery.Route{}, offset, err
	}
	if route.OwnerNodeID, offset, err = readUvarint(body, offset); err != nil {
		return runtimedelivery.Route{}, offset, err
	}
	if route.OwnerBootID, offset, err = readUvarint(body, offset); err != nil {
		return runtimedelivery.Route{}, offset, err
	}
	if route.OwnerSeq, offset, err = readUvarint(body, offset); err != nil {
		return runtimedelivery.Route{}, offset, err
	}
	if route.SessionID, offset, err = readUvarint(body, offset); err != nil {
		return runtimedelivery.Route{}, offset, err
	}
	if route.DeviceID, offset, err = readString(body, offset); err != nil {
		return runtimedelivery.Route{}, offset, err
	}
	if route.DeviceFlag, offset, err = readByte(body, offset, "delivery device flag"); err != nil {
		return runtimedelivery.Route{}, offset, err
	}
	if route.DeviceLevel, offset, err = readByte(body, offset, "delivery device level"); err != nil {
		return runtimedelivery.Route{}, offset, err
	}
	return route, offset, nil
}

func appendBytes(dst []byte, value []byte) []byte {
	dst = appendUvarint(dst, uint64(len(value)))
	return append(dst, value...)
}

func readBytes(body []byte, offset int) ([]byte, int, error) {
	n, next, err := readUvarint(body, offset)
	if err != nil {
		return nil, offset, err
	}
	offset = next
	if n > uint64(len(body)-offset) {
		return nil, offset, fmt.Errorf("internal/access/node: short bytes")
	}
	if n == 0 {
		return nil, offset, nil
	}
	end := offset + int(n)
	return append([]byte(nil), body[offset:end]...), end, nil
}

func appendStringSlice(dst []byte, values []string) []byte {
	dst = appendUvarint(dst, uint64(len(values)))
	for _, value := range values {
		dst = appendString(dst, value)
	}
	return dst
}

func readStringSlice(body []byte, offset int, label string) ([]string, int, error) {
	count, next, err := readUvarint(body, offset)
	if err != nil {
		return nil, offset, err
	}
	offset = next
	if count == 0 {
		return nil, offset, nil
	}
	if err := validateDeliveryCollectionLen(count, len(body)-offset, label); err != nil {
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

func validateDeliveryCollectionLen(count uint64, remaining int, label string) error {
	if count > uint64(remaining) {
		return fmt.Errorf("internal/access/node: %s length exceeds payload", label)
	}
	if count > maxDeliveryRPCCollectionLen {
		return fmt.Errorf("internal/access/node: %s length exceeds limit", label)
	}
	return nil
}
