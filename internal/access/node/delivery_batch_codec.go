package node

import (
	"bytes"
	"fmt"
	"sync"

	channelappendcontract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
)

var (
	deliveryPushBatchRequestMagic  = [...]byte{'W', 'K', 'V', 'B', 1}
	deliveryPushBatchResponseMagic = [...]byte{'W', 'K', 'V', 'b', 1}
)

const (
	deliveryBatchStatusOK       byte = 0
	deliveryBatchStatusRejected byte = 1

	maxDeliveryPushBatchItems       = 32
	maxDeliveryPushBatchBytes       = 1 << 20
	maxDeliveryPushBatchTotalRoutes = maxDeliveryRPCCollectionLen

	maxPooledDeliveryBatchArenaBytes = 64 << 10
	maxPooledDeliveryBatchRoutes     = 512
)

type deliveryBatchItemSpans struct {
	from        deliveryStringSpan
	clientMsgNo deliveryStringSpan
	topic       deliveryStringSpan
	routeStart  int
	routeEnd    int
}

type deliveryBatchCountOutcome struct {
	status    byte
	accepted  int
	dropped   int
	retryable []onlinedelivery.Route
}

type deliveryBatchServerOutcome struct {
	status         byte
	accepted       int
	dropped        int
	retryableStart int
	retryableEnd   int
}

type deliveryBatchDecodeScratch struct {
	pushes           []onlinedelivery.OwnerPush
	routes           []onlinedelivery.Route
	arena            []byte
	itemSpans        []deliveryBatchItemSpans
	routeDeviceSpans []deliveryStringSpan
	outcomes         []deliveryBatchServerOutcome
	retryableRoutes  []onlinedelivery.Route
	pushResult       onlinedelivery.OwnerPushResult
}

var deliveryBatchDecodeScratchPool = sync.Pool{
	New: func() any {
		return &deliveryBatchDecodeScratch{
			pushes:           make([]onlinedelivery.OwnerPush, 0, maxDeliveryPushBatchItems),
			routes:           make([]onlinedelivery.Route, 0, 128),
			arena:            make([]byte, 0, 2048),
			itemSpans:        make([]deliveryBatchItemSpans, 0, maxDeliveryPushBatchItems),
			routeDeviceSpans: make([]deliveryStringSpan, 0, 128),
			outcomes:         make([]deliveryBatchServerOutcome, 0, maxDeliveryPushBatchItems),
			retryableRoutes:  make([]onlinedelivery.Route, 0, 32),
			pushResult: onlinedelivery.OwnerPushResult{
				Accepted: make([]onlinedelivery.Route, 0, 64),
			},
		}
	},
}

func putDeliveryBatchDecodeScratch(s *deliveryBatchDecodeScratch) {
	if s == nil {
		return
	}
	clear(s.pushes[:cap(s.pushes)])
	if cap(s.pushes) > maxDeliveryPushBatchItems {
		s.pushes = nil
	} else {
		s.pushes = s.pushes[:0]
	}
	clear(s.routes[:cap(s.routes)])
	if cap(s.routes) > maxPooledDeliveryBatchRoutes {
		s.routes = nil
	} else {
		s.routes = s.routes[:0]
	}
	if cap(s.arena) > maxPooledDeliveryBatchArenaBytes {
		s.arena = nil
	} else {
		s.arena = s.arena[:0]
	}
	if cap(s.itemSpans) > maxDeliveryPushBatchItems {
		s.itemSpans = nil
	} else {
		s.itemSpans = s.itemSpans[:0]
	}
	if cap(s.routeDeviceSpans) > maxPooledDeliveryBatchRoutes {
		s.routeDeviceSpans = nil
	} else {
		s.routeDeviceSpans = s.routeDeviceSpans[:0]
	}
	if cap(s.outcomes) > maxDeliveryPushBatchItems {
		s.outcomes = nil
	} else {
		s.outcomes = s.outcomes[:0]
	}
	clear(s.retryableRoutes[:cap(s.retryableRoutes)])
	if cap(s.retryableRoutes) > maxPooledDeliveryBatchRoutes {
		s.retryableRoutes = nil
	} else {
		s.retryableRoutes = s.retryableRoutes[:0]
	}
	clear(s.pushResult.Accepted[:cap(s.pushResult.Accepted)])
	if cap(s.pushResult.Accepted) > maxPooledDeliveryRouteSpans {
		s.pushResult.Accepted = nil
	} else {
		s.pushResult.Accepted = s.pushResult.Accepted[:0]
	}
	clear(s.pushResult.Retryable[:cap(s.pushResult.Retryable)])
	if cap(s.pushResult.Retryable) > maxPooledDeliveryRouteSpans {
		s.pushResult.Retryable = nil
	} else {
		s.pushResult.Retryable = s.pushResult.Retryable[:0]
	}
	clear(s.pushResult.Dropped[:cap(s.pushResult.Dropped)])
	if cap(s.pushResult.Dropped) > maxPooledDeliveryRouteSpans {
		s.pushResult.Dropped = nil
	} else {
		s.pushResult.Dropped = s.pushResult.Dropped[:0]
	}
	deliveryBatchDecodeScratchPool.Put(s)
}

func encodeOnlineDeliveryPushBatchRequest(pushes []onlinedelivery.OwnerPush) ([]byte, error) {
	if len(pushes) == 0 || len(pushes) > maxDeliveryPushBatchItems {
		return nil, fmt.Errorf("internal/access/node: invalid delivery push batch item count %d", len(pushes))
	}
	var magics [maxDeliveryPushBatchItems][5]byte
	var sizes [maxDeliveryPushBatchItems]int
	totalSize := len(deliveryPushBatchRequestMagic) + uvarintLen(uint64(len(pushes)))
	totalRoutes := 0
	for i, push := range pushes {
		magic, size, err := onlineDeliveryPushRequestMagicAndSize(push)
		if err != nil {
			return nil, err
		}
		totalRoutes += len(push.Routes)
		if totalRoutes > maxDeliveryPushBatchTotalRoutes {
			return nil, fmt.Errorf("internal/access/node: delivery push batch routes %d exceed limit %d", totalRoutes, maxDeliveryPushBatchTotalRoutes)
		}
		magics[i] = magic
		sizes[i] = size
		totalSize += uvarintLen(uint64(size)) + size
	}
	if totalSize > maxDeliveryPushBatchBytes {
		return nil, fmt.Errorf("internal/access/node: delivery push batch size %d exceeds limit %d", totalSize, maxDeliveryPushBatchBytes)
	}
	dst := make([]byte, 0, totalSize)
	dst = append(dst, deliveryPushBatchRequestMagic[:]...)
	dst = appendUvarint(dst, uint64(len(pushes)))
	for i, push := range pushes {
		dst = appendUvarint(dst, uint64(sizes[i]))
		dst = appendOnlineDeliveryPushRequest(dst, push, magics[i])
	}
	return dst, nil
}

// decodeOnlineDeliveryPushBatchRequestInto decodes and validates every item in
// a WKVB1 batch frame before returning. Cold ChannelID and route UID strings
// are never packed into the shared batch arena so AckTracker entries cannot pin
// a batch-wide string arena across unrelated sessions, while ephemeral strings
// (ClientMsgNo, cold FromUID, Topic, DeviceID) share one batch-wide string(arena).
func decodeOnlineDeliveryPushBatchRequestInto(
	body []byte,
	scratch *deliveryBatchDecodeScratch,
	reuseRoutes bool,
	borrowPayload bool,
) (int, error) {
	if len(body) > maxDeliveryPushBatchBytes {
		return 0, fmt.Errorf("internal/access/node: delivery push batch size %d exceeds limit %d", len(body), maxDeliveryPushBatchBytes)
	}
	if !hasMagic(body, deliveryPushBatchRequestMagic[:]) {
		return 0, fmt.Errorf("internal/access/node: invalid delivery push batch request codec")
	}
	offset := len(deliveryPushBatchRequestMagic)
	itemCountU64, next, err := readUvarint(body, offset)
	if err != nil {
		return 0, err
	}
	offset = next
	if itemCountU64 == 0 || itemCountU64 > maxDeliveryPushBatchItems {
		return 0, fmt.Errorf("internal/access/node: invalid delivery push batch item count %d", itemCountU64)
	}
	itemCount := int(itemCountU64)

	scratch.pushes = scratch.pushes[:0]
	scratch.routes = scratch.routes[:0]
	scratch.arena = scratch.arena[:0]
	scratch.itemSpans = scratch.itemSpans[:0]
	scratch.routeDeviceSpans = scratch.routeDeviceSpans[:0]

	totalRoutes := 0
	for i := 0; i < itemCount; i++ {
		itemLenU64, next, err := readUvarint(body, offset)
		if err != nil {
			return 0, err
		}
		offset = next
		if itemLenU64 == 0 || itemLenU64 > uint64(len(body)-offset) {
			return 0, fmt.Errorf("internal/access/node: invalid delivery push batch item %d length", i)
		}
		itemEnd := offset + int(itemLenU64)
		itemBody := body[offset:itemEnd:itemEnd]
		offset = itemEnd

		push, spans, routeCount, err := decodeOnlineDeliveryPushItemForBatch(itemBody, scratch, reuseRoutes, borrowPayload, totalRoutes, itemCount == 1)
		if err != nil {
			return 0, err
		}
		totalRoutes += routeCount
		scratch.pushes = append(scratch.pushes, push)
		scratch.itemSpans = append(scratch.itemSpans, spans)
	}
	if offset != len(body) {
		return 0, fmt.Errorf("internal/access/node: trailing delivery push batch request bytes")
	}

	// Assign pooled Routes slices only after every item has finished appending
	// to scratch.routes so slice growth on later items cannot invalidate earlier headers.
	if reuseRoutes {
		for i := range scratch.pushes {
			sp := scratch.itemSpans[i]
			if sp.routeEnd > sp.routeStart {
				scratch.pushes[i].Routes = scratch.routes[sp.routeStart:sp.routeEnd:sp.routeEnd]
			}
		}
	}

	if len(scratch.arena) > 0 {
		arena := string(scratch.arena)
		for i := range scratch.pushes {
			sp := scratch.itemSpans[i]
			if sp.from.end > sp.from.start {
				scratch.pushes[i].Event.FromUID = spanString(arena, sp.from)
			}
			if sp.clientMsgNo.end > sp.clientMsgNo.start {
				scratch.pushes[i].Event.ClientMsgNo = spanString(arena, sp.clientMsgNo)
			}
			if sp.topic.end > sp.topic.start {
				scratch.pushes[i].Event.Topic = spanString(arena, sp.topic)
			}
			routes := scratch.pushes[i].Routes
			for r := range routes {
				if devSpan := scratch.routeDeviceSpans[sp.routeStart+r]; devSpan.end > devSpan.start {
					routes[r].DeviceID = spanString(arena, devSpan)
				}
			}
		}
	}
	return itemCount, nil
}

func decodeOnlineDeliveryPushItemForBatch(
	body []byte,
	scratch *deliveryBatchDecodeScratch,
	reuseRoutes bool,
	borrowPayload bool,
	totalRoutesSoFar int,
	singleItemBatch bool,
) (onlinedelivery.OwnerPush, deliveryBatchItemSpans, int, error) {
	if !hasMagic(body, deliveryRPCRequestMagic[:]) && !hasMagic(body, deliveryRPCContentRequestMagic[:]) {
		return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, fmt.Errorf("internal/access/node: invalid delivery request codec")
	}
	version := body[4]
	offset := len(deliveryRPCRequestMagic)
	var push onlinedelivery.OwnerPush
	var env channelappendcontract.CommittedEnvelope
	var spans deliveryBatchItemSpans
	var redDot byte
	var err error

	if push.OwnerNodeID, offset, err = readUvarint(body, offset); err != nil {
		return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
	}
	if env.MessageID, offset, err = readUvarint(body, offset); err != nil {
		return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
	}
	if env.MessageSeq, offset, err = readUvarint(body, offset); err != nil {
		return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
	}
	// ChannelID may be retained in AckTracker across sessions: use intern table
	// on warm hit, or allocate individually on cold miss so it never pins the
	// batch-wide ephemeral string arena.
	var channelIDRaw []byte
	if channelIDRaw, offset, err = readBytesBorrowed(body, offset); err != nil {
		return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
	}
	if len(channelIDRaw) > 0 {
		if s, ok := internNodeRPCBytes(channelIDRaw); ok {
			env.ChannelID = s
		} else {
			env.ChannelID = string(channelIDRaw)
		}
	}
	if env.ChannelType, offset, err = readByte(body, offset, "delivery channel type"); err != nil {
		return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
	}
	var fromRaw []byte
	if fromRaw, offset, err = readStringBytesView(body, offset); err != nil {
		return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
	}
	if len(fromRaw) > 0 {
		if s, ok := internNodeRPCBytes(fromRaw); ok {
			env.FromUID = s
		} else {
			start := uint32(len(scratch.arena))
			scratch.arena = append(scratch.arena, fromRaw...)
			spans.from = deliveryStringSpan{start: start, end: uint32(len(scratch.arena))}
		}
	}
	if env.SenderNodeID, offset, err = readUvarint(body, offset); err != nil {
		return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
	}
	if env.SenderSessionID, offset, err = readUvarint(body, offset); err != nil {
		return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
	}
	var deferredSingleClientMsgNo []byte
	if singleItemBatch {
		if deferredSingleClientMsgNo, offset, err = readStringBytesView(body, offset); err != nil {
			return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
		}
	} else {
		if spans.clientMsgNo, offset, err = readStringIntoArena(body, offset, &scratch.arena); err != nil {
			return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
		}
	}
	if redDot, offset, err = readByte(body, offset, "delivery red dot"); err != nil {
		return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
	}
	switch redDot {
	case 0:
		env.RedDot = false
	case 1:
		env.RedDot = true
	default:
		return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, fmt.Errorf("internal/access/node: invalid delivery red dot flag")
	}
	if borrowPayload {
		if env.Payload, offset, err = readBytesBorrowed(body, offset); err != nil {
			return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
		}
	} else {
		if env.Payload, offset, err = readBytes(body, offset); err != nil {
			return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
		}
	}
	if env.MessageScopedUIDs, offset, err = readStringSlice(body, offset, "delivery message scoped uids"); err != nil {
		return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
	}
	if version == 2 {
		if env.Setting, offset, err = readByte(body, offset, "delivery setting"); err != nil {
			return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
		}
		var topicRaw []byte
		if topicRaw, offset, err = readStringBytesView(body, offset); err != nil {
			return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
		}
		if len(topicRaw) > 0 {
			if s, ok := internNodeRPCBytes(topicRaw); ok {
				env.Topic = s
			} else {
				start := uint32(len(scratch.arena))
				scratch.arena = append(scratch.arena, topicRaw...)
				spans.topic = deliveryStringSpan{start: start, end: uint32(len(scratch.arena))}
			}
		}
		expire, next, err := readUvarint(body, offset)
		if err != nil {
			return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
		}
		if expire > uint64(^uint32(0)) {
			return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, fmt.Errorf("internal/access/node: delivery expire overflows uint32")
		}
		env.Expire, offset = uint32(expire), next
		if env.ServerTimestampMS, offset, err = readVarint(body, offset); err != nil {
			return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
		}
		if env.SyncOnce, offset, err = readBoolByte(body, offset, "delivery sync once"); err != nil {
			return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
		}
		if borrowPayload {
			if env.PublicationMetadata, offset, err = readPublicationBytesBorrowed(body, offset); err != nil {
				return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
			}
		} else {
			if env.PublicationMetadata, offset, err = readPublicationBytes(body, offset); err != nil {
				return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
			}
		}
	}

	routeCountU64, next, err := readUvarint(body, offset)
	if err != nil {
		return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
	}
	offset = next
	spans.routeStart = len(scratch.routeDeviceSpans)
	spans.routeEnd = spans.routeStart
	var routeCount int
	if routeCountU64 > 0 {
		if err := validateDeliveryCollectionLen(routeCountU64, len(body)-offset, "delivery routes"); err != nil {
			return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
		}
		routeCount = int(routeCountU64)
		if totalRoutesSoFar+routeCount > maxDeliveryPushBatchTotalRoutes {
			return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, fmt.Errorf("internal/access/node: delivery push batch routes exceed limit %d", maxDeliveryPushBatchTotalRoutes)
		}
		var ownedRoutes []onlinedelivery.Route
		if !reuseRoutes {
			ownedRoutes = make([]onlinedelivery.Route, routeCount)
		}
		var recentDevices [4]deliveryStringSpan
		recentDeviceCount := 0
		recentDeviceNext := 0
		for i := 0; i < routeCount; i++ {
			var route onlinedelivery.Route
			var uidRaw []byte
			if uidRaw, offset, err = readStringBytesView(body, offset); err != nil {
				return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
			}
			if len(uidRaw) > 0 {
				if s, ok := internNodeRPCBytes(uidRaw); ok {
					route.UID = s
				} else {
					// Never pack cold route UID into the batch-wide arena so
					// AckTracker entries never pin unrelated messages.
					route.UID = string(uidRaw)
				}
			}
			if route.OwnerNodeID, offset, err = readUvarint(body, offset); err != nil {
				return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
			}
			if route.OwnerBootID, offset, err = readUvarint(body, offset); err != nil {
				return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
			}
			if route.OwnerSeq, offset, err = readUvarint(body, offset); err != nil {
				return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
			}
			if route.SessionID, offset, err = readUvarint(body, offset); err != nil {
				return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
			}
			var devRaw []byte
			if devRaw, offset, err = readStringBytesView(body, offset); err != nil {
				return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
			}
			var devSpan deliveryStringSpan
			if len(devRaw) > 0 {
				if s, ok := internNodeRPCBytes(devRaw); ok {
					route.DeviceID = s
				} else {
					buf := scratch.arena
					matched := false
					for j := 0; j < recentDeviceCount; j++ {
						span := recentDevices[j]
						if bytes.Equal(devRaw, buf[span.start:span.end]) {
							devSpan = span
							matched = true
							break
						}
					}
					if !matched {
						start := uint32(len(buf))
						scratch.arena = append(buf, devRaw...)
						span := deliveryStringSpan{start: start, end: uint32(len(scratch.arena))}
						devSpan = span
						recentDevices[recentDeviceNext] = span
						recentDeviceNext = (recentDeviceNext + 1) & 3
						if recentDeviceCount < len(recentDevices) {
							recentDeviceCount++
						}
					}
				}
			}
			if route.DeviceFlag, offset, err = readByte(body, offset, "delivery device flag"); err != nil {
				return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
			}
			if route.DeviceLevel, offset, err = readByte(body, offset, "delivery device level"); err != nil {
				return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, err
			}
			if reuseRoutes {
				scratch.routes = append(scratch.routes, route)
			} else {
				ownedRoutes[i] = route
			}
			scratch.routeDeviceSpans = append(scratch.routeDeviceSpans, devSpan)
		}
		spans.routeEnd = len(scratch.routeDeviceSpans)
		if !reuseRoutes {
			push.Routes = ownedRoutes
		}
	}
	if offset != len(body) {
		return onlinedelivery.OwnerPush{}, deliveryBatchItemSpans{}, 0, fmt.Errorf("internal/access/node: trailing delivery request bytes")
	}
	if len(deferredSingleClientMsgNo) > 0 {
		if len(scratch.arena) == 0 {
			env.ClientMsgNo = string(deferredSingleClientMsgNo)
		} else {
			start := uint32(len(scratch.arena))
			scratch.arena = append(scratch.arena, deferredSingleClientMsgNo...)
			spans.clientMsgNo = deliveryStringSpan{start: start, end: uint32(len(scratch.arena))}
		}
	}
	push.Event = env
	return push, spans, routeCount, nil
}

func onlineDeliveryPushBatchResponseSize(outcomes []deliveryBatchServerOutcome, retryableBacking []onlinedelivery.Route) int {
	size := len(deliveryPushBatchResponseMagic) + uvarintLen(uint64(len(outcomes)))
	for _, out := range outcomes {
		size++ // 1-byte status
		if out.status != deliveryBatchStatusOK {
			continue
		}
		size += uvarintLen(uint64(out.accepted)) + uvarintLen(uint64(out.dropped))
		retryable := retryableBacking[out.retryableStart:out.retryableEnd]
		size += uvarintLen(uint64(len(retryable)))
		for _, route := range retryable {
			size += deliveryRouteWireSize(route.UID, route.DeviceID, route.OwnerNodeID, route.OwnerBootID, route.OwnerSeq, route.SessionID)
		}
	}
	return size
}

func appendOnlineDeliveryPushBatchResponse(dst []byte, outcomes []deliveryBatchServerOutcome, retryableBacking []onlinedelivery.Route) []byte {
	dst = append(dst, deliveryPushBatchResponseMagic[:]...)
	dst = appendUvarint(dst, uint64(len(outcomes)))
	for _, out := range outcomes {
		dst = append(dst, out.status)
		if out.status != deliveryBatchStatusOK {
			continue
		}
		dst = appendUvarint(dst, uint64(out.accepted))
		dst = appendUvarint(dst, uint64(out.dropped))
		dst = appendOnlineDeliveryRoutes(dst, retryableBacking[out.retryableStart:out.retryableEnd])
	}
	return dst
}

func decodeOnlineDeliveryPushBatchResponse(body []byte, expectedCount int, dst []deliveryBatchCountOutcome) ([]deliveryBatchCountOutcome, error) {
	if !hasMagic(body, deliveryPushBatchResponseMagic[:]) {
		return nil, fmt.Errorf("internal/access/node: invalid delivery push batch response codec")
	}
	offset := len(deliveryPushBatchResponseMagic)
	countU64, next, err := readUvarint(body, offset)
	if err != nil {
		return nil, err
	}
	offset = next
	if countU64 == 0 || countU64 > maxDeliveryPushBatchItems {
		return nil, fmt.Errorf("internal/access/node: invalid delivery push batch response count %d", countU64)
	}
	count := int(countU64)
	if expectedCount > 0 && count != expectedCount {
		return nil, fmt.Errorf("internal/access/node: delivery push batch response count %d does not match request %d", count, expectedCount)
	}
	if cap(dst) < count {
		dst = make([]deliveryBatchCountOutcome, count)
	} else {
		dst = dst[:count]
		clear(dst)
	}

	var scratch *deliveryDecodeScratch
	defer func() {
		if scratch != nil {
			putDeliveryDecodeScratch(scratch)
		}
	}()

	for i := 0; i < count; i++ {
		status, next, err := readByte(body, offset, "delivery push batch item status")
		if err != nil {
			return nil, err
		}
		offset = next
		switch status {
		case deliveryBatchStatusOK:
			acceptedU64, next, err := readUvarint(body, offset)
			if err != nil {
				return nil, err
			}
			offset = next
			droppedU64, next, err := readUvarint(body, offset)
			if err != nil {
				return nil, err
			}
			offset = next
			retryableCount, peekNext, err := readUvarint(body, offset)
			if err != nil {
				return nil, err
			}
			var retryable []onlinedelivery.Route
			if retryableCount == 0 {
				offset = peekNext
			} else {
				if scratch == nil {
					scratch = deliveryDecodeScratchPool.Get().(*deliveryDecodeScratch)
				}
				scratch.arena = scratch.arena[:0]
				scratch.routeSpans = scratch.routeSpans[:0]
				var retryableSpanStart int
				retryable, offset, retryableSpanStart, err = readOnlineDeliveryRoutesIntoArena(body, offset, scratch)
				if err != nil {
					return nil, err
				}
				if len(scratch.arena) > 0 {
					arena := string(scratch.arena)
					for r := range retryable {
						spans := scratch.routeSpans[retryableSpanStart+r]
						if spans.uid.end > spans.uid.start {
							retryable[r].UID = spanString(arena, spans.uid)
						}
						if spans.device.end > spans.device.start {
							retryable[r].DeviceID = spanString(arena, spans.device)
						}
					}
				}
			}
			dst[i] = deliveryBatchCountOutcome{
				status:    deliveryBatchStatusOK,
				accepted:  int(acceptedU64),
				dropped:   int(droppedU64),
				retryable: retryable,
			}
		case deliveryBatchStatusRejected:
			dst[i] = deliveryBatchCountOutcome{
				status: deliveryBatchStatusRejected,
			}
		default:
			return nil, fmt.Errorf("internal/access/node: unknown delivery push batch item status %d", status)
		}
	}
	if offset != len(body) {
		return nil, fmt.Errorf("internal/access/node: trailing delivery push batch response bytes")
	}
	return dst, nil
}
