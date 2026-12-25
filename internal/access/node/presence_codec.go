package node

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
)

var (
	presenceRPCRequestMagic  = [...]byte{'W', 'K', 'V', 'P', 2}
	presenceRPCResponseMagic = [...]byte{'W', 'K', 'V', 'R', 2}
)

const (
	presenceOpRegisterRouteID byte = iota + 1
	presenceOpCommitRouteID
	presenceOpAbortRouteID
	presenceOpUnregisterRouteID
	presenceOpEndpointsByUIDID
	presenceOpTouchRoutesID
	presenceOpApplyRouteActionID
	presenceOpEndpointsByTargetsID
	presenceOpReadOwnerRoutesID
	presenceOpReadOwnerRoutesByTargetsID
	presenceOpReadOwnerRouteCallsID
	presenceOpApplyRouteActionWithCodeID
)

const (
	maxPresenceRPCCollectionLen = 4096
	maxPooledPresenceArenaBytes = 64 << 10
	maxPooledPresenceGroups     = 512
	maxPooledPresenceUIDs       = 1024
	maxPooledPresenceRoutes     = 1024
)

type presenceRouteStringSpans struct {
	uid      deliveryStringSpan
	device   deliveryStringSpan
	listener deliveryStringSpan
}

type presenceLookupRequestScratch struct {
	groups         []presence.EndpointLookupGroup
	byteGroups     []presence.EndpointLookupByteGroup
	uids           []string
	uidBytes       [][]byte
	uidSpans       []deliveryStringSpan
	groupUIDCounts []int
	arena          []byte
	results        []presence.EndpointLookupResult
	routes         []presence.Route
}

var presenceLookupRequestScratchPool = sync.Pool{
	New: func() any {
		return &presenceLookupRequestScratch{
			groups:         make([]presence.EndpointLookupGroup, 0, 16),
			byteGroups:     make([]presence.EndpointLookupByteGroup, 0, 16),
			uids:           make([]string, 0, 32),
			uidBytes:       make([][]byte, 0, 32),
			uidSpans:       make([]deliveryStringSpan, 0, 32),
			groupUIDCounts: make([]int, 0, 16),
			arena:          make([]byte, 0, 512),
			results:        make([]presence.EndpointLookupResult, 0, 16),
			routes:         make([]presence.Route, 0, 32),
		}
	},
}

func borrowPresenceLookupRequestScratch() *presenceLookupRequestScratch {
	return presenceLookupRequestScratchPool.Get().(*presenceLookupRequestScratch)
}

func releasePresenceLookupRequestScratch(s *presenceLookupRequestScratch) {
	if s == nil {
		return
	}
	clear(s.groups[:cap(s.groups)])
	if cap(s.groups) > maxPooledPresenceGroups {
		s.groups = nil
	} else {
		s.groups = s.groups[:0]
	}
	clear(s.byteGroups[:cap(s.byteGroups)])
	if cap(s.byteGroups) > maxPooledPresenceGroups {
		s.byteGroups = nil
	} else {
		s.byteGroups = s.byteGroups[:0]
	}
	clear(s.uids[:cap(s.uids)])
	if cap(s.uids) > maxPooledPresenceUIDs {
		s.uids = nil
	} else {
		s.uids = s.uids[:0]
	}
	clear(s.uidBytes[:cap(s.uidBytes)])
	if cap(s.uidBytes) > maxPooledPresenceUIDs {
		s.uidBytes = nil
	} else {
		s.uidBytes = s.uidBytes[:0]
	}
	if cap(s.uidSpans) > maxPooledPresenceUIDs {
		s.uidSpans = nil
	} else {
		s.uidSpans = s.uidSpans[:0]
	}
	if cap(s.groupUIDCounts) > maxPooledPresenceGroups {
		s.groupUIDCounts = nil
	} else {
		s.groupUIDCounts = s.groupUIDCounts[:0]
	}
	if cap(s.arena) > maxPooledPresenceArenaBytes {
		s.arena = nil
	} else {
		s.arena = s.arena[:0]
	}
	clear(s.results[:cap(s.results)])
	if cap(s.results) > maxPooledPresenceGroups {
		s.results = nil
	} else {
		s.results = s.results[:0]
	}
	clear(s.routes[:cap(s.routes)])
	if cap(s.routes) > maxPooledPresenceRoutes {
		s.routes = nil
	} else {
		s.routes = s.routes[:0]
	}
	presenceLookupRequestScratchPool.Put(s)
}

type presenceLookupResponseScratch struct {
	arena            []byte
	routeSpans       []presenceRouteStringSpans
	groupRouteCounts []int
}

var presenceLookupResponseScratchPool = sync.Pool{
	New: func() any {
		return &presenceLookupResponseScratch{
			arena:            make([]byte, 0, 1024),
			routeSpans:       make([]presenceRouteStringSpans, 0, 32),
			groupRouteCounts: make([]int, 0, 16),
		}
	},
}

func borrowPresenceLookupResponseScratch() *presenceLookupResponseScratch {
	return presenceLookupResponseScratchPool.Get().(*presenceLookupResponseScratch)
}

func releasePresenceLookupResponseScratch(s *presenceLookupResponseScratch) {
	if s == nil {
		return
	}
	if cap(s.arena) > maxPooledPresenceArenaBytes {
		s.arena = nil
	} else {
		s.arena = s.arena[:0]
	}
	if cap(s.routeSpans) > maxPooledPresenceRoutes {
		s.routeSpans = nil
	} else {
		s.routeSpans = s.routeSpans[:0]
	}
	if cap(s.groupRouteCounts) > maxPooledPresenceGroups {
		s.groupRouteCounts = nil
	} else {
		s.groupRouteCounts = s.groupRouteCounts[:0]
	}
	presenceLookupResponseScratchPool.Put(s)
}

// presenceRPCRequest is the deterministic binary DTO for authority calls.
type presenceRPCRequest struct {
	// Op selects the authority method to call after decoding.
	Op string
	// Target fences the request to one observed hash-slot authority epoch.
	Target presence.RouteTarget
	// Route carries a route for register requests.
	Route presence.Route
	// Routes carries bulk owner routes for touch requests.
	Routes []presence.Route
	// Action carries an owner-node conflict action.
	Action presence.RouteAction
	// Identity identifies a route for unregister requests.
	Identity presence.RouteIdentity
	// PendingToken names a pending route for commit or abort requests.
	PendingToken string
	// UID selects the endpoint lookup key.
	UID string
	// OwnerSeq carries owner-side fencing for unregister requests.
	OwnerSeq uint64
	// EndpointGroups carries exact-target UID batches for grouped endpoint lookups.
	EndpointGroups []presence.EndpointLookupGroup
	// RecoveryCalls preserves each original caller's complete target groups.
	RecoveryCalls []presence.RecoveryCall
	// RecoveryStart selects the first complete caller in this owner response page.
	RecoveryStart int
}

// presenceRPCEndpointLookupResult is one group-aligned endpoint lookup wire result.
type presenceRPCEndpointLookupResult struct {
	// Status carries the stable error classification for this group.
	Status string
	// Routes contains all active routes returned for the group's UIDs.
	Routes []presence.Route
}

// presenceRPCResponse is the deterministic binary DTO returned by authority calls.
type presenceRPCResponse struct {
	// Status is one of the stable presence RPC status strings.
	Status string
	// Register carries RegisterRoute output when Status is ok.
	Register presence.RegisterResult
	// Endpoints carries EndpointsByUID output when Status is ok.
	Endpoints []presence.Route
}

func encodePresenceRPCRequestBinary(req presenceRPCRequest) ([]byte, error) {
	opID, err := presenceOpID(req.Op)
	if err != nil {
		return nil, err
	}
	if req.Op == presenceOpEndpointsByTargets || req.Op == presenceOpReadOwnerRoutes || req.Op == presenceOpReadOwnerRoutesByTargets {
		return encodePresenceEndpointLookupGroupsRequest(opID, req.EndpointGroups)
	}
	if req.Op == presenceOpApplyRouteActionWithCode {
		size := len(presenceRPCRequestMagic) + 1 + presenceActionWireSize(req.Action) + 1
		dst := make([]byte, 0, size)
		dst = append(dst, presenceRPCRequestMagic[:]...)
		dst = append(dst, opID)
		dst = appendPresenceAction(dst, req.Action)
		dst = append(dst, req.Action.ReasonCode)
		return dst, nil
	}
	if req.Op == presenceOpReadOwnerRouteCalls {
		dst := make([]byte, 0, 128)
		dst = append(dst, presenceRPCRequestMagic[:]...)
		dst = append(dst, opID)
		return appendOwnerRouteCallsRequest(dst, req.RecoveryCalls, req.RecoveryStart)
	}
	size := len(presenceRPCRequestMagic) + 1 +
		presenceRouteTargetWireSize(req.Target) +
		presenceRouteWireSize(req.Route) +
		presenceRoutesWireSize(req.Routes) +
		presenceActionWireSize(req.Action) +
		presenceRouteIdentityWireSize(req.Identity) +
		stringFieldLen(req.PendingToken) +
		stringFieldLen(req.UID) +
		uvarintLen(req.OwnerSeq)
	dst := make([]byte, 0, size)
	dst = append(dst, presenceRPCRequestMagic[:]...)
	dst = append(dst, opID)
	dst = appendPresenceRouteTarget(dst, req.Target)
	dst = appendPresenceRoute(dst, req.Route)
	dst = appendPresenceRoutes(dst, req.Routes)
	dst = appendPresenceAction(dst, req.Action)
	dst = appendPresenceRouteIdentity(dst, req.Identity)
	dst = appendString(dst, req.PendingToken)
	dst = appendString(dst, req.UID)
	dst = appendUvarint(dst, req.OwnerSeq)
	return dst, nil
}

func decodePresenceRPCRequest(body []byte) (presenceRPCRequest, error) {
	if !isPresenceRPCRequestBinary(body) {
		return presenceRPCRequest{}, fmt.Errorf("internal/access/node: invalid presence request codec")
	}
	offset := len(presenceRPCRequestMagic)
	opID, next, err := readByte(body, offset, "presence op")
	if err != nil {
		return presenceRPCRequest{}, err
	}
	offset = next
	op, err := presenceOpFromID(opID)
	if err != nil {
		return presenceRPCRequest{}, err
	}

	var req presenceRPCRequest
	req.Op = op
	if req.Op == presenceOpApplyRouteActionWithCode {
		if req.Action, offset, err = readPresenceAction(body, offset); err != nil {
			return presenceRPCRequest{}, err
		}
		if req.Action.ReasonCode, offset, err = readByte(body, offset, "presence action reason code"); err != nil {
			return presenceRPCRequest{}, err
		}
		if offset != len(body) {
			return presenceRPCRequest{}, fmt.Errorf("internal/access/node: trailing presence request bytes")
		}
		return req, nil
	}
	if req.Op == presenceOpReadOwnerRouteCalls {
		req.RecoveryCalls, req.RecoveryStart, offset, err = readOwnerRouteCallsRequest(body, offset)
		if err != nil {
			return presenceRPCRequest{}, err
		}
		if offset != len(body) {
			return presenceRPCRequest{}, fmt.Errorf("internal/access/node: trailing presence request bytes")
		}
		return req, nil
	}
	if req.Op == presenceOpEndpointsByTargets || req.Op == presenceOpReadOwnerRoutes || req.Op == presenceOpReadOwnerRoutesByTargets {
		if req.EndpointGroups, offset, err = readPresenceEndpointLookupGroups(body, offset); err != nil {
			return presenceRPCRequest{}, err
		}
		if offset != len(body) {
			return presenceRPCRequest{}, fmt.Errorf("internal/access/node: trailing presence request bytes")
		}
		return req, nil
	}
	if req.Target, offset, err = readPresenceRouteTarget(body, offset); err != nil {
		return presenceRPCRequest{}, err
	}
	if req.Route, offset, err = readPresenceRoute(body, offset); err != nil {
		return presenceRPCRequest{}, err
	}
	if req.Routes, offset, err = readPresenceRoutes(body, offset); err != nil {
		return presenceRPCRequest{}, err
	}
	if req.Action, offset, err = readPresenceAction(body, offset); err != nil {
		return presenceRPCRequest{}, err
	}
	if req.Identity, offset, err = readPresenceRouteIdentity(body, offset); err != nil {
		return presenceRPCRequest{}, err
	}
	if req.PendingToken, offset, err = readString(body, offset); err != nil {
		return presenceRPCRequest{}, err
	}
	if req.UID, offset, err = readString(body, offset); err != nil {
		return presenceRPCRequest{}, err
	}
	if req.OwnerSeq, offset, err = readUvarint(body, offset); err != nil {
		return presenceRPCRequest{}, err
	}
	if offset != len(body) {
		return presenceRPCRequest{}, fmt.Errorf("internal/access/node: trailing presence request bytes")
	}
	return req, nil
}

func encodePresenceRPCResponseBinary(resp presenceRPCResponse) ([]byte, error) {
	size := len(presenceRPCResponseMagic) +
		stringFieldLen(resp.Status) +
		stringFieldLen(string(resp.Register.PendingToken)) +
		presenceActionsWireSize(resp.Register.Actions) +
		presenceRoutesWireSize(resp.Endpoints)
	dst := make([]byte, 0, size)
	dst = append(dst, presenceRPCResponseMagic[:]...)
	dst = appendString(dst, resp.Status)
	dst = appendPresenceRegisterResult(dst, resp.Register)
	dst = appendPresenceRoutes(dst, resp.Endpoints)
	return dst, nil
}

func decodePresenceRPCResponse(body []byte) (presenceRPCResponse, error) {
	return decodePresenceRPCResponseBinary(body)
}

func decodePresenceRPCResponseBinary(body []byte) (presenceRPCResponse, error) {
	if !isPresenceRPCResponseBinary(body) {
		return presenceRPCResponse{}, fmt.Errorf("internal/access/node: invalid presence response codec")
	}
	offset := len(presenceRPCResponseMagic)
	var resp presenceRPCResponse
	var err error
	if resp.Status, offset, err = readString(body, offset); err != nil {
		return presenceRPCResponse{}, err
	}
	if resp.Register, offset, err = readPresenceRegisterResult(body, offset); err != nil {
		return presenceRPCResponse{}, err
	}
	if resp.Endpoints, offset, err = readPresenceRoutes(body, offset); err != nil {
		return presenceRPCResponse{}, err
	}
	if offset != len(body) {
		return presenceRPCResponse{}, fmt.Errorf("internal/access/node: trailing presence response bytes")
	}
	return resp, nil
}

func presenceRouteTargetWireSize(target presence.RouteTarget) int {
	return uvarintLen(uint64(target.HashSlot)) +
		uvarintLen(uint64(target.SlotID)) +
		uvarintLen(target.LeaderNodeID) +
		uvarintLen(target.LeaderTerm) +
		uvarintLen(target.ConfigEpoch) +
		uvarintLen(target.RouteRevision) +
		uvarintLen(target.AuthorityEpoch)
}

func presenceRouteWireSize(route presence.Route) int {
	return stringFieldLen(route.UID) +
		uvarintLen(route.OwnerNodeID) +
		uvarintLen(route.OwnerBootID) +
		uvarintLen(route.OwnerSeq) +
		uvarintLen(route.SessionID) +
		stringFieldLen(route.DeviceID) +
		2 +
		stringFieldLen(route.Listener) +
		varintLen(route.ConnectedUnix) +
		varintLen(route.LastSeenUnix)
}

func presenceRoutesWireSize(routes []presence.Route) int {
	size := uvarintLen(uint64(len(routes)))
	for _, route := range routes {
		size += presenceRouteWireSize(route)
	}
	return size
}

func presenceRouteIdentityWireSize(identity presence.RouteIdentity) int {
	return stringFieldLen(identity.UID) +
		uvarintLen(identity.OwnerNodeID) +
		uvarintLen(identity.OwnerBootID) +
		uvarintLen(identity.SessionID)
}

func presenceActionWireSize(action presence.RouteAction) int {
	return stringFieldLen(action.UID) +
		uvarintLen(action.OwnerNodeID) +
		uvarintLen(action.OwnerBootID) +
		uvarintLen(action.SessionID) +
		stringFieldLen(action.Kind) +
		stringFieldLen(action.Reason) +
		varintLen(action.DelayMS)
}

func presenceActionsWireSize(actions []presence.RouteAction) int {
	size := uvarintLen(uint64(len(actions)))
	for _, action := range actions {
		size += presenceActionWireSize(action)
	}
	return size
}

func presenceEndpointLookupGroupsRequestSize(groups []presence.EndpointLookupGroup) (int, error) {
	if len(groups) > maxPresenceRPCCollectionLen {
		return 0, fmt.Errorf("internal/access/node: presence endpoint groups length exceeds limit")
	}
	totalUIDs := 0
	size := len(presenceRPCRequestMagic) + 1 + uvarintLen(uint64(len(groups)))
	for _, group := range groups {
		if len(group.UIDs) > maxPresenceRPCCollectionLen {
			return 0, fmt.Errorf("internal/access/node: presence endpoint UIDs length exceeds limit")
		}
		totalUIDs += len(group.UIDs)
		if totalUIDs > maxPresenceRPCCollectionLen {
			return 0, fmt.Errorf("internal/access/node: aggregate presence endpoint UIDs length exceeds limit")
		}
		size += presenceRouteTargetWireSize(group.Target) + uvarintLen(uint64(len(group.UIDs)))
		for _, uid := range group.UIDs {
			size += stringFieldLen(uid)
		}
	}
	return size, nil
}

func appendPresenceEndpointLookupGroupsRequest(dst []byte, opID byte, groups []presence.EndpointLookupGroup) []byte {
	dst = append(dst, presenceRPCRequestMagic[:]...)
	dst = append(dst, opID)
	dst = appendUvarint(dst, uint64(len(groups)))
	for _, group := range groups {
		dst = appendPresenceRouteTarget(dst, group.Target)
		dst = appendUvarint(dst, uint64(len(group.UIDs)))
		for _, uid := range group.UIDs {
			dst = appendString(dst, uid)
		}
	}
	return dst
}

func encodePresenceEndpointLookupGroupsRequest(opID byte, groups []presence.EndpointLookupGroup) ([]byte, error) {
	size, err := presenceEndpointLookupGroupsRequestSize(groups)
	if err != nil {
		return nil, err
	}
	return appendPresenceEndpointLookupGroupsRequest(make([]byte, 0, size), opID, groups), nil
}

func presenceEndpointsByTargetsResponseSizeFromLookup(results []presence.EndpointLookupResult) (int, error) {
	if len(results) > maxPresenceRPCCollectionLen {
		return 0, fmt.Errorf("internal/access/node: presence endpoint results length exceeds limit")
	}
	size := len(presenceRPCResponseMagic) + uvarintLen(uint64(len(results)))
	totalRoutes := 0
	for _, result := range results {
		status := presenceRPCStatusForError(result.Err)
		var routes []presence.Route
		if result.Err == nil {
			routes = result.Routes
		}
		if len(routes) > maxPresenceRPCCollectionLen || totalRoutes+len(routes) > maxPresenceRPCCollectionLen {
			status = rpcStatusRejected
			routes = nil
		} else {
			totalRoutes += len(routes)
		}
		size += stringFieldLen(status) + uvarintLen(uint64(len(routes)))
		for _, route := range routes {
			size += presenceRouteWireSize(route)
		}
	}
	return size, nil
}

func appendPresenceEndpointsByTargetsResponseFromLookup(dst []byte, results []presence.EndpointLookupResult) []byte {
	dst = append(dst, presenceRPCResponseMagic[:]...)
	dst = appendUvarint(dst, uint64(len(results)))
	totalRoutes := 0
	for _, result := range results {
		status := presenceRPCStatusForError(result.Err)
		var routes []presence.Route
		if result.Err == nil {
			routes = result.Routes
		}
		if len(routes) > maxPresenceRPCCollectionLen || totalRoutes+len(routes) > maxPresenceRPCCollectionLen {
			status = rpcStatusRejected
			routes = nil
		} else {
			totalRoutes += len(routes)
		}
		dst = appendString(dst, status)
		dst = appendPresenceRoutes(dst, routes)
	}
	return dst
}

func presenceEndpointsByTargetsUniformStatusResponseSize(count int, status string) (int, error) {
	if count > maxPresenceRPCCollectionLen {
		return 0, fmt.Errorf("internal/access/node: presence endpoint results length exceeds limit")
	}
	// Each entry encodes status string plus 1-byte uvarint(0) empty route list.
	return len(presenceRPCResponseMagic) + uvarintLen(uint64(count)) + count*(stringFieldLen(status)+1), nil
}

func appendPresenceEndpointsByTargetsUniformStatusResponse(dst []byte, count int, status string) []byte {
	dst = append(dst, presenceRPCResponseMagic[:]...)
	dst = appendUvarint(dst, uint64(count))
	for i := 0; i < count; i++ {
		dst = appendString(dst, status)
		dst = append(dst, 0)
	}
	return dst
}

func readKnownPresenceStatus(body []byte, offset int) (string, int, error) {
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
	switch len(raw) {
	case len(rpcStatusOK):
		if bytes.Equal(raw, []byte(rpcStatusOK)) {
			return rpcStatusOK, end, nil
		}
	case len(rpcStatusRejected):
		if bytes.Equal(raw, []byte(rpcStatusRejected)) {
			return rpcStatusRejected, end, nil
		}
	case len(rpcStatusNotFound):
		if bytes.Equal(raw, []byte(rpcStatusNotFound)) {
			return rpcStatusNotFound, end, nil
		}
	case len(rpcStatusNotLeader):
		if bytes.Equal(raw, []byte(rpcStatusNotLeader)) {
			return rpcStatusNotLeader, end, nil
		}
	case len(rpcStatusStaleRoute):
		if bytes.Equal(raw, []byte(rpcStatusStaleRoute)) {
			return rpcStatusStaleRoute, end, nil
		}
	case len(rpcStatusBackpressured):
		if bytes.Equal(raw, []byte(rpcStatusBackpressured)) {
			return rpcStatusBackpressured, end, nil
		}
	case len(rpcStatusRouteNotReady):
		if bytes.Equal(raw, []byte(rpcStatusRouteNotReady)) {
			return rpcStatusRouteNotReady, end, nil
		}
	case len(rpcStatusContextCanceled):
		if bytes.Equal(raw, []byte(rpcStatusContextCanceled)) {
			return rpcStatusContextCanceled, end, nil
		}
		if bytes.Equal(raw, []byte(rpcStatusInvalidArgument)) {
			return rpcStatusInvalidArgument, end, nil
		}
	case len(rpcStatusContextDeadlineExceeded):
		if bytes.Equal(raw, []byte(rpcStatusContextDeadlineExceeded)) {
			return rpcStatusContextDeadlineExceeded, end, nil
		}
	}
	return string(raw), end, nil
}

const (
	presenceListenerInternSlots    = 64
	presenceListenerInternMaxBytes = 64
)

// presenceListenerInternTable caches repeated custom listener names using
// 2-hit admission so warm presence lookups never allocate scratch.arena.
var (
	presenceListenerInternTable [presenceListenerInternSlots]atomic.Pointer[string]
	presenceListenerLastHash    [presenceListenerInternSlots]atomic.Uint64
)

func internPresenceListener(raw []byte) (string, bool) {
	if len(raw) == 0 || len(raw) > presenceListenerInternMaxBytes {
		return "", false
	}
	var h uint64 = 14695981039346656037
	for _, b := range raw {
		h ^= uint64(b)
		h *= 1099511628211
	}
	idx := h & (presenceListenerInternSlots - 1)
	slot := &presenceListenerInternTable[idx]
	if p := slot.Load(); p != nil && bytesEqualString(raw, *p) {
		return *p, true
	}
	if presenceListenerLastHash[idx].Swap(h) != h {
		return "", false
	}
	s := string(raw)
	slot.Store(&s)
	return s, true
}

func readKnownPresenceListener(body []byte, offset int, arena *[]byte) (string, deliveryStringSpan, int, error) {
	n, next, err := readUvarint(body, offset)
	if err != nil {
		return "", deliveryStringSpan{}, offset, err
	}
	offset = next
	if n > uint64(len(body)-offset) {
		return "", deliveryStringSpan{}, offset, fmt.Errorf("internal/access/node: short string")
	}
	if n == 0 {
		return "", deliveryStringSpan{}, offset, nil
	}
	raw := body[offset : offset+int(n)]
	end := offset + int(n)
	switch len(raw) {
	case 2:
		if raw[0] == 'w' && raw[1] == 's' {
			return "ws", deliveryStringSpan{}, end, nil
		}
	case 3:
		if raw[0] == 't' && raw[1] == 'c' && raw[2] == 'p' {
			return "tcp", deliveryStringSpan{}, end, nil
		}
		if raw[0] == 'w' && raw[1] == 's' && raw[2] == 's' {
			return "wss", deliveryStringSpan{}, end, nil
		}
	case 7:
		if string(raw) == "ws-mqtt" {
			return "ws-mqtt", deliveryStringSpan{}, end, nil
		}
	case 8:
		if string(raw) == "tcp-mqtt" {
			return "tcp-mqtt", deliveryStringSpan{}, end, nil
		}
	case 10:
		if string(raw) == "ws-gateway" {
			return "ws-gateway", deliveryStringSpan{}, end, nil
		}
	case 11:
		if string(raw) == "tcp-wkproto" {
			return "tcp-wkproto", deliveryStringSpan{}, end, nil
		}
	}
	if interned, ok := internPresenceListener(raw); ok {
		return interned, deliveryStringSpan{}, end, nil
	}
	start := uint32(len(*arena))
	*arena = append(*arena, raw...)
	return "", deliveryStringSpan{start: start, end: uint32(len(*arena))}, end, nil
}

func bytesEqualString(raw []byte, s string) bool {
	return len(raw) == len(s) && string(raw) == s
}

func matchPresenceGroupUID(raw []byte, uids []string, cursor int) (string, int, bool) {
	n := len(uids)
	if n == 0 {
		return "", cursor, false
	}
	if cursor < n && bytesEqualString(raw, uids[cursor]) {
		return uids[cursor], cursor, true
	}
	for i := cursor + 1; i < n; i++ {
		if bytesEqualString(raw, uids[i]) {
			return uids[i], i, true
		}
	}
	if n <= 16 {
		for i := 0; i < cursor && i < n; i++ {
			if bytesEqualString(raw, uids[i]) {
				return uids[i], i, true
			}
		}
	}
	return "", cursor, false
}

func decodePresenceEndpointsByTargetsResultsInto(
	body []byte,
	dstResults []presence.EndpointLookupResult,
	dstRoutes []presence.Route,
) ([]presence.EndpointLookupResult, []presence.Route, error) {
	return decodePresenceEndpointsByTargetsResultsWithGroupsInto(body, nil, dstResults, dstRoutes)
}

func decodePresenceEndpointsByTargetsResultsWithGroupsInto(
	body []byte,
	groups []presence.EndpointLookupGroup,
	dstResults []presence.EndpointLookupResult,
	dstRoutes []presence.Route,
) ([]presence.EndpointLookupResult, []presence.Route, error) {
	if !isPresenceRPCResponseBinary(body) {
		return nil, dstRoutes[:0], fmt.Errorf("internal/access/node: invalid presence response codec")
	}
	offset := len(presenceRPCResponseMagic)
	count, next, err := readUvarint(body, offset)
	if err != nil {
		return nil, dstRoutes[:0], err
	}
	offset = next
	if err := validateCollectionLen(count, len(body)-offset, "presence endpoint results"); err != nil {
		return nil, dstRoutes[:0], err
	}
	groupCount := int(count)
	var results []presence.EndpointLookupResult
	if cap(dstResults) >= groupCount {
		results = dstResults[:groupCount]
		clear(results)
	} else {
		results = make([]presence.EndpointLookupResult, groupCount)
	}

	scratch := borrowPresenceLookupResponseScratch()
	defer releasePresenceLookupResponseScratch(scratch)
	if cap(scratch.groupRouteCounts) < groupCount {
		scratch.groupRouteCounts = make([]int, groupCount)
	} else {
		scratch.groupRouteCounts = scratch.groupRouteCounts[:groupCount]
	}

	routes := dstRoutes[:0]
	totalRoutes := 0
	var recentDevices [4]deliveryStringSpan
	recentDeviceCount := 0
	recentDeviceNext := 0
	for i := 0; i < groupCount; i++ {
		var status string
		if status, offset, err = readKnownPresenceStatus(body, offset); err != nil {
			return nil, routes[:0], err
		}
		results[i].Err = presenceRPCErrorForStatus(status)
		routeCount, nextOffset, err := readUvarint(body, offset)
		if err != nil {
			return nil, routes[:0], err
		}
		offset = nextOffset
		if routeCount == 0 {
			scratch.groupRouteCounts[i] = 0
			continue
		}
		if err := validateCollectionLen(routeCount, len(body)-offset, "presence routes"); err != nil {
			return nil, routes[:0], err
		}
		n := int(routeCount)
		totalRoutes += n
		if totalRoutes > maxPresenceRPCCollectionLen {
			return nil, routes[:0], fmt.Errorf("internal/access/node: aggregate presence endpoint routes length exceeds limit")
		}
		scratch.groupRouteCounts[i] = n
		var groupUIDs []string
		if i < len(groups) {
			groupUIDs = groups[i].UIDs
		}
		uidCursor := 0
		for j := 0; j < n; j++ {
			var route presence.Route
			var spans presenceRouteStringSpans
			rawUID, nextUIDOffset, err := readStringBytesView(body, offset)
			if err != nil {
				return nil, routes[:0], err
			}
			offset = nextUIDOffset
			if len(rawUID) > 0 {
				if matched, nextCursor, ok := matchPresenceGroupUID(rawUID, groupUIDs, uidCursor); ok {
					route.UID = matched
					uidCursor = nextCursor
				} else {
					start := uint32(len(scratch.arena))
					scratch.arena = append(scratch.arena, rawUID...)
					spans.uid = deliveryStringSpan{start: start, end: uint32(len(scratch.arena))}
				}
			}
			if route.OwnerNodeID, offset, err = readUvarint(body, offset); err != nil {
				return nil, routes[:0], err
			}
			if route.OwnerBootID, offset, err = readUvarint(body, offset); err != nil {
				return nil, routes[:0], err
			}
			if route.OwnerSeq, offset, err = readUvarint(body, offset); err != nil {
				return nil, routes[:0], err
			}
			if route.SessionID, offset, err = readUvarint(body, offset); err != nil {
				return nil, routes[:0], err
			}
			rawDevice, nextDevOffset, err := readStringBytesView(body, offset)
			if err != nil {
				return nil, routes[:0], err
			}
			offset = nextDevOffset
			if len(rawDevice) > 0 {
				if route.UID != "" && bytesEqualString(rawDevice, route.UID) {
					route.DeviceID = route.UID
				} else if interned, ok := internPresenceDeviceID(rawDevice); ok {
					route.DeviceID = interned
				} else {
					matchedSpan := false
					buf := scratch.arena
					for k := 0; k < recentDeviceCount; k++ {
						span := recentDevices[k]
						if bytes.Equal(rawDevice, buf[span.start:span.end]) {
							spans.device = span
							matchedSpan = true
							break
						}
					}
					if !matchedSpan {
						start := uint32(len(buf))
						scratch.arena = append(buf, rawDevice...)
						span := deliveryStringSpan{start: start, end: uint32(len(scratch.arena))}
						spans.device = span
						recentDevices[recentDeviceNext] = span
						recentDeviceNext = (recentDeviceNext + 1) & 3
						if recentDeviceCount < len(recentDevices) {
							recentDeviceCount++
						}
					}
				}
			}
			if route.DeviceFlag, offset, err = readByte(body, offset, "presence device flag"); err != nil {
				return nil, routes[:0], err
			}
			if route.DeviceLevel, offset, err = readByte(body, offset, "presence device level"); err != nil {
				return nil, routes[:0], err
			}
			if route.Listener, spans.listener, offset, err = readKnownPresenceListener(body, offset, &scratch.arena); err != nil {
				return nil, routes[:0], err
			}
			if route.ConnectedUnix, offset, err = readVarint(body, offset); err != nil {
				return nil, routes[:0], err
			}
			if route.LastSeenUnix, offset, err = readVarint(body, offset); err != nil {
				return nil, routes[:0], err
			}
			routes = append(routes, route)
			scratch.routeSpans = append(scratch.routeSpans, spans)
		}
	}
	if offset != len(body) {
		return nil, routes[:0], fmt.Errorf("internal/access/node: trailing presence response bytes")
	}

	if len(scratch.arena) > 0 {
		arena := string(scratch.arena)
		for i := range routes {
			spans := scratch.routeSpans[i]
			if spans.uid.end > spans.uid.start {
				routes[i].UID = spanString(arena, spans.uid)
			}
			if spans.device.end > spans.device.start {
				routes[i].DeviceID = spanString(arena, spans.device)
			}
			if spans.listener.end > spans.listener.start {
				routes[i].Listener = spanString(arena, spans.listener)
			}
		}
	}
	pos := 0
	for i, n := range scratch.groupRouteCounts {
		if n > 0 {
			results[i].Routes = routes[pos : pos+n : pos+n]
			pos += n
		}
	}
	return results, routes, nil
}

const (
	presenceDeviceInternSets     = 8192
	presenceDeviceInternWays     = 4
	presenceDeviceInternMaxBytes = 64
)

type presenceDeviceInternSet struct {
	ways   [presenceDeviceInternWays]atomic.Pointer[string]
	victim atomic.Uint32
}

// presenceDeviceInternTable is a bounded 32,768-slot 4-way set-associative
// lock-free cache of immutable DeviceID strings decoded from presence endpoint
// lookup replies.
var presenceDeviceInternTable [presenceDeviceInternSets]presenceDeviceInternSet

func internPresenceDeviceID(raw []byte) (string, bool) {
	if len(raw) == 0 || len(raw) > presenceDeviceInternMaxBytes {
		return "", false
	}
	var h uint64 = 14695981039346656037
	for _, b := range raw {
		h ^= uint64(b)
		h *= 1099511628211
	}
	// Murmur3 64-bit finalizer avalanches sequential ASCII suffixes across sets.
	h ^= h >> 33
	h *= 0xff51afd7ed558ccd
	h ^= h >> 33
	set := &presenceDeviceInternTable[h&(presenceDeviceInternSets-1)]
	emptyWay := -1
	for i := 0; i < presenceDeviceInternWays; i++ {
		p := set.ways[i].Load()
		if p == nil {
			if emptyWay < 0 {
				emptyWay = i
			}
			continue
		}
		if bytesEqualString(raw, *p) {
			return *p, true
		}
	}
	s := string(raw)
	way := emptyWay
	if way < 0 {
		way = int(set.victim.Add(1) & (presenceDeviceInternWays - 1))
	}
	set.ways[way].Store(&s)
	return s, true
}

func encodePresenceEndpointsByTargetsResponseBinary(results []presenceRPCEndpointLookupResult) ([]byte, error) {
	if len(results) > maxPresenceRPCCollectionLen {
		return nil, fmt.Errorf("internal/access/node: presence endpoint results length exceeds limit")
	}
	size := len(presenceRPCResponseMagic) + uvarintLen(uint64(len(results)))
	totalRoutes := 0
	for _, result := range results {
		status := result.Status
		routes := result.Routes
		if len(routes) > maxPresenceRPCCollectionLen || totalRoutes+len(routes) > maxPresenceRPCCollectionLen {
			status = rpcStatusRejected
			routes = nil
		} else {
			totalRoutes += len(routes)
		}
		size += stringFieldLen(status) + uvarintLen(uint64(len(routes)))
		for _, route := range routes {
			size += presenceRouteWireSize(route)
		}
	}
	dst := make([]byte, 0, size)
	dst = append(dst, presenceRPCResponseMagic[:]...)
	dst = appendUvarint(dst, uint64(len(results)))
	totalRoutes = 0
	for _, result := range results {
		status := result.Status
		routes := result.Routes
		if len(routes) > maxPresenceRPCCollectionLen || totalRoutes+len(routes) > maxPresenceRPCCollectionLen {
			status = rpcStatusRejected
			routes = nil
		} else {
			totalRoutes += len(routes)
		}
		dst = appendString(dst, status)
		dst = appendPresenceRoutes(dst, routes)
	}
	return dst, nil
}

func decodePresenceEndpointsByTargetsResponseBinary(body []byte) ([]presenceRPCEndpointLookupResult, error) {
	if !isPresenceRPCResponseBinary(body) {
		return nil, fmt.Errorf("internal/access/node: invalid presence response codec")
	}
	offset := len(presenceRPCResponseMagic)
	count, next, err := readUvarint(body, offset)
	if err != nil {
		return nil, err
	}
	offset = next
	if err := validateCollectionLen(count, len(body)-offset, "presence endpoint results"); err != nil {
		return nil, err
	}
	results := make([]presenceRPCEndpointLookupResult, 0, int(count))
	totalRoutes := 0
	for i := uint64(0); i < count; i++ {
		var result presenceRPCEndpointLookupResult
		if result.Status, offset, err = readString(body, offset); err != nil {
			return nil, err
		}
		if result.Routes, offset, err = readPresenceRoutes(body, offset); err != nil {
			return nil, err
		}
		totalRoutes += len(result.Routes)
		if totalRoutes > maxPresenceRPCCollectionLen {
			return nil, fmt.Errorf("internal/access/node: aggregate presence endpoint routes length exceeds limit")
		}
		results = append(results, result)
	}
	if offset != len(body) {
		return nil, fmt.Errorf("internal/access/node: trailing presence response bytes")
	}
	return results, nil
}

func isPresenceRPCRequestBinary(body []byte) bool {
	return hasMagic(body, presenceRPCRequestMagic[:])
}

func isPresenceRPCResponseBinary(body []byte) bool {
	return hasMagic(body, presenceRPCResponseMagic[:])
}

func presenceOpID(op string) (byte, error) {
	switch op {
	case presenceOpRegisterRoute:
		return presenceOpRegisterRouteID, nil
	case presenceOpCommitRoute:
		return presenceOpCommitRouteID, nil
	case presenceOpAbortRoute:
		return presenceOpAbortRouteID, nil
	case presenceOpUnregisterRoute:
		return presenceOpUnregisterRouteID, nil
	case presenceOpEndpointsByUID:
		return presenceOpEndpointsByUIDID, nil
	case presenceOpTouchRoutes:
		return presenceOpTouchRoutesID, nil
	case presenceOpApplyRouteAction:
		return presenceOpApplyRouteActionID, nil
	case presenceOpApplyRouteActionWithCode:
		return presenceOpApplyRouteActionWithCodeID, nil
	case presenceOpReadOwnerRoutesByTargets:
		return presenceOpReadOwnerRoutesByTargetsID, nil
	case presenceOpReadOwnerRouteCalls:
		return presenceOpReadOwnerRouteCallsID, nil
	case presenceOpReadOwnerRoutes:
		return presenceOpReadOwnerRoutesID, nil
	case presenceOpEndpointsByTargets:
		return presenceOpEndpointsByTargetsID, nil
	default:
		return 0, fmt.Errorf("internal/access/node: unknown presence op %q", op)
	}
}

func presenceOpFromID(op byte) (string, error) {
	switch op {
	case presenceOpRegisterRouteID:
		return presenceOpRegisterRoute, nil
	case presenceOpCommitRouteID:
		return presenceOpCommitRoute, nil
	case presenceOpAbortRouteID:
		return presenceOpAbortRoute, nil
	case presenceOpUnregisterRouteID:
		return presenceOpUnregisterRoute, nil
	case presenceOpEndpointsByUIDID:
		return presenceOpEndpointsByUID, nil
	case presenceOpTouchRoutesID:
		return presenceOpTouchRoutes, nil
	case presenceOpApplyRouteActionID:
		return presenceOpApplyRouteAction, nil
	case presenceOpApplyRouteActionWithCodeID:
		return presenceOpApplyRouteActionWithCode, nil
	case presenceOpReadOwnerRoutesByTargetsID:
		return presenceOpReadOwnerRoutesByTargets, nil
	case presenceOpReadOwnerRouteCallsID:
		return presenceOpReadOwnerRouteCalls, nil
	case presenceOpReadOwnerRoutesID:
		return presenceOpReadOwnerRoutes, nil
	case presenceOpEndpointsByTargetsID:
		return presenceOpEndpointsByTargets, nil
	default:
		return "", fmt.Errorf("internal/access/node: unknown presence op id %d", op)
	}
}

func appendPresenceEndpointLookupGroups(dst []byte, groups []presence.EndpointLookupGroup) ([]byte, error) {
	if len(groups) > maxPresenceRPCCollectionLen {
		return nil, fmt.Errorf("internal/access/node: presence endpoint groups length exceeds limit")
	}
	totalUIDs := 0
	for _, group := range groups {
		if len(group.UIDs) > maxPresenceRPCCollectionLen {
			return nil, fmt.Errorf("internal/access/node: presence endpoint UIDs length exceeds limit")
		}
		totalUIDs += len(group.UIDs)
		if totalUIDs > maxPresenceRPCCollectionLen {
			return nil, fmt.Errorf("internal/access/node: aggregate presence endpoint UIDs length exceeds limit")
		}
	}
	dst = appendUvarint(dst, uint64(len(groups)))
	for _, group := range groups {
		dst = appendPresenceRouteTarget(dst, group.Target)
		dst = appendUvarint(dst, uint64(len(group.UIDs)))
		for _, uid := range group.UIDs {
			dst = appendString(dst, uid)
		}
	}
	return dst, nil
}

func isPresenceEndpointsByTargetsRequest(body []byte) bool {
	return len(body) > len(presenceRPCRequestMagic) &&
		isPresenceRPCRequestBinary(body) &&
		body[len(presenceRPCRequestMagic)] == presenceOpEndpointsByTargetsID
}

func readPresenceEndpointLookupGroupsInto(
	body []byte,
	offset int,
	scratch *presenceLookupRequestScratch,
) ([]presence.EndpointLookupGroup, int, error) {
	count, next, err := readUvarint(body, offset)
	if err != nil {
		return nil, offset, err
	}
	offset = next
	if err := validateCollectionLen(count, len(body)-offset, "presence endpoint groups"); err != nil {
		return nil, offset, err
	}
	groupCount := int(count)
	if cap(scratch.groups) < groupCount {
		scratch.groups = make([]presence.EndpointLookupGroup, groupCount)
	} else {
		scratch.groups = scratch.groups[:groupCount]
	}
	if cap(scratch.groupUIDCounts) < groupCount {
		scratch.groupUIDCounts = make([]int, groupCount)
	} else {
		scratch.groupUIDCounts = scratch.groupUIDCounts[:groupCount]
	}
	groups := scratch.groups
	totalUIDs := 0
	for i := 0; i < groupCount; i++ {
		if groups[i].Target, offset, err = readPresenceRouteTarget(body, offset); err != nil {
			return nil, offset, err
		}
		uidCount, nextOffset, err := readUvarint(body, offset)
		if err != nil {
			return nil, offset, err
		}
		offset = nextOffset
		if err := validateCollectionLen(uidCount, len(body)-offset, "presence endpoint UIDs"); err != nil {
			return nil, offset, err
		}
		n := int(uidCount)
		totalUIDs += n
		if totalUIDs > maxPresenceRPCCollectionLen {
			return nil, offset, fmt.Errorf("internal/access/node: aggregate presence endpoint UIDs length exceeds limit")
		}
		scratch.groupUIDCounts[i] = n
		for j := 0; j < n; j++ {
			span, nextSpan, err := readStringIntoArena(body, offset, &scratch.arena)
			if err != nil {
				return nil, offset, err
			}
			offset = nextSpan
			scratch.uidSpans = append(scratch.uidSpans, span)
		}
	}
	var uids []string
	if totalUIDs > 0 {
		if cap(scratch.uids) < totalUIDs {
			scratch.uids = make([]string, totalUIDs)
		} else {
			scratch.uids = scratch.uids[:totalUIDs]
		}
		uids = scratch.uids
		var arena string
		if len(scratch.arena) > 0 {
			arena = string(scratch.arena)
		}
		for i, span := range scratch.uidSpans {
			uids[i] = spanString(arena, span)
		}
	}
	pos := 0
	for i, n := range scratch.groupUIDCounts {
		if n == 0 {
			groups[i].UIDs = []string{}
			continue
		}
		groups[i].UIDs = uids[pos : pos+n : pos+n]
		pos += n
	}
	return groups, offset, nil
}

// readPresenceEndpointLookupByteGroupsInto decodes endpoint lookup groups with
// read-only UID byte slices pointing directly into body, avoiding the per-call
// string arena allocation on steady-state proven authority lookups.
func readPresenceEndpointLookupByteGroupsInto(
	body []byte,
	offset int,
	scratch *presenceLookupRequestScratch,
) ([]presence.EndpointLookupByteGroup, int, error) {
	count, next, err := readUvarint(body, offset)
	if err != nil {
		return nil, offset, err
	}
	offset = next
	if err := validateCollectionLen(count, len(body)-offset, "presence endpoint groups"); err != nil {
		return nil, offset, err
	}
	groupCount := int(count)
	if cap(scratch.byteGroups) < groupCount {
		scratch.byteGroups = make([]presence.EndpointLookupByteGroup, groupCount)
	} else {
		scratch.byteGroups = scratch.byteGroups[:groupCount]
	}
	if cap(scratch.groupUIDCounts) < groupCount {
		scratch.groupUIDCounts = make([]int, groupCount)
	} else {
		scratch.groupUIDCounts = scratch.groupUIDCounts[:groupCount]
	}
	groups := scratch.byteGroups
	scratch.uidBytes = scratch.uidBytes[:0]
	totalUIDs := 0
	for i := 0; i < groupCount; i++ {
		if groups[i].Target, offset, err = readPresenceRouteTarget(body, offset); err != nil {
			return nil, offset, err
		}
		uidCount, nextOffset, err := readUvarint(body, offset)
		if err != nil {
			return nil, offset, err
		}
		offset = nextOffset
		if err := validateCollectionLen(uidCount, len(body)-offset, "presence endpoint UIDs"); err != nil {
			return nil, offset, err
		}
		n := int(uidCount)
		totalUIDs += n
		if totalUIDs > maxPresenceRPCCollectionLen {
			return nil, offset, fmt.Errorf("internal/access/node: aggregate presence endpoint UIDs length exceeds limit")
		}
		scratch.groupUIDCounts[i] = n
		for j := 0; j < n; j++ {
			rawUID, nextSpan, err := readStringBytesView(body, offset)
			if err != nil {
				return nil, offset, err
			}
			offset = nextSpan
			scratch.uidBytes = append(scratch.uidBytes, rawUID)
		}
	}
	uidBytes := scratch.uidBytes
	pos := 0
	for i, n := range scratch.groupUIDCounts {
		if n == 0 {
			groups[i].UIDs = nil
			continue
		}
		groups[i].UIDs = uidBytes[pos : pos+n : pos+n]
		pos += n
	}
	return groups, offset, nil
}

func readPresenceEndpointLookupGroups(body []byte, offset int) ([]presence.EndpointLookupGroup, int, error) {
	count, next, err := readUvarint(body, offset)
	if err != nil {
		return nil, offset, err
	}
	offset = next
	if err := validateCollectionLen(count, len(body)-offset, "presence endpoint groups"); err != nil {
		return nil, offset, err
	}
	groupCount := int(count)
	groups := make([]presence.EndpointLookupGroup, groupCount)
	scratch := borrowPresenceLookupRequestScratch()
	defer releasePresenceLookupRequestScratch(scratch)
	if cap(scratch.groupUIDCounts) < groupCount {
		scratch.groupUIDCounts = make([]int, groupCount)
	} else {
		scratch.groupUIDCounts = scratch.groupUIDCounts[:groupCount]
	}
	totalUIDs := 0
	for i := 0; i < groupCount; i++ {
		if groups[i].Target, offset, err = readPresenceRouteTarget(body, offset); err != nil {
			return nil, offset, err
		}
		uidCount, nextOffset, err := readUvarint(body, offset)
		if err != nil {
			return nil, offset, err
		}
		offset = nextOffset
		if err := validateCollectionLen(uidCount, len(body)-offset, "presence endpoint UIDs"); err != nil {
			return nil, offset, err
		}
		n := int(uidCount)
		totalUIDs += n
		if totalUIDs > maxPresenceRPCCollectionLen {
			return nil, offset, fmt.Errorf("internal/access/node: aggregate presence endpoint UIDs length exceeds limit")
		}
		scratch.groupUIDCounts[i] = n
		for j := 0; j < n; j++ {
			span, nextSpan, err := readStringIntoArena(body, offset, &scratch.arena)
			if err != nil {
				return nil, offset, err
			}
			offset = nextSpan
			scratch.uidSpans = append(scratch.uidSpans, span)
		}
	}
	var uids []string
	if totalUIDs > 0 {
		uids = make([]string, totalUIDs)
		var arena string
		if len(scratch.arena) > 0 {
			arena = string(scratch.arena)
		}
		for i, span := range scratch.uidSpans {
			uids[i] = spanString(arena, span)
		}
	}
	pos := 0
	for i, n := range scratch.groupUIDCounts {
		if n == 0 {
			groups[i].UIDs = []string{}
			continue
		}
		groups[i].UIDs = uids[pos : pos+n : pos+n]
		pos += n
	}
	return groups, offset, nil
}

func appendPresenceRouteTarget(dst []byte, target presence.RouteTarget) []byte {
	dst = appendUvarint(dst, uint64(target.HashSlot))
	dst = appendUvarint(dst, uint64(target.SlotID))
	dst = appendUvarint(dst, target.LeaderNodeID)
	dst = appendUvarint(dst, target.LeaderTerm)
	dst = appendUvarint(dst, target.ConfigEpoch)
	dst = appendUvarint(dst, target.RouteRevision)
	dst = appendUvarint(dst, target.AuthorityEpoch)
	return dst
}

func readPresenceRouteTarget(body []byte, offset int) (presence.RouteTarget, int, error) {
	var target presence.RouteTarget
	var v uint64
	var err error
	if v, offset, err = readUvarint(body, offset); err != nil {
		return presence.RouteTarget{}, offset, err
	}
	if v > uint64(^uint16(0)) {
		return presence.RouteTarget{}, offset, fmt.Errorf("internal/access/node: presence hash slot overflows uint16")
	}
	target.HashSlot = uint16(v)
	if v, offset, err = readUvarint(body, offset); err != nil {
		return presence.RouteTarget{}, offset, err
	}
	if v > uint64(^uint32(0)) {
		return presence.RouteTarget{}, offset, fmt.Errorf("internal/access/node: presence slot id overflows uint32")
	}
	target.SlotID = uint32(v)
	if target.LeaderNodeID, offset, err = readUvarint(body, offset); err != nil {
		return presence.RouteTarget{}, offset, err
	}
	if target.LeaderTerm, offset, err = readUvarint(body, offset); err != nil {
		return presence.RouteTarget{}, offset, err
	}
	if target.ConfigEpoch, offset, err = readUvarint(body, offset); err != nil {
		return presence.RouteTarget{}, offset, err
	}
	if target.RouteRevision, offset, err = readUvarint(body, offset); err != nil {
		return presence.RouteTarget{}, offset, err
	}
	if target.AuthorityEpoch, offset, err = readUvarint(body, offset); err != nil {
		return presence.RouteTarget{}, offset, err
	}
	return target, offset, nil
}

func appendPresenceRoute(dst []byte, route presence.Route) []byte {
	dst = appendString(dst, route.UID)
	dst = appendUvarint(dst, route.OwnerNodeID)
	dst = appendUvarint(dst, route.OwnerBootID)
	dst = appendUvarint(dst, route.OwnerSeq)
	dst = appendUvarint(dst, route.SessionID)
	dst = appendString(dst, route.DeviceID)
	dst = append(dst, route.DeviceFlag, route.DeviceLevel)
	dst = appendString(dst, route.Listener)
	dst = appendVarint(dst, route.ConnectedUnix)
	dst = appendVarint(dst, route.LastSeenUnix)
	return dst
}

func readStringInterned(body []byte, offset int) (string, int, error) {
	raw, next, err := readStringBytesView(body, offset)
	if err != nil {
		return "", offset, err
	}
	if len(raw) == 0 {
		return "", next, nil
	}
	if s, ok := internNodeRPCBytes(raw); ok {
		return s, next, nil
	}
	return string(raw), next, nil
}

func readPresenceRoute(body []byte, offset int) (presence.Route, int, error) {
	var route presence.Route
	var err error
	if route.UID, offset, err = readStringInterned(body, offset); err != nil {
		return presence.Route{}, offset, err
	}
	if route.OwnerNodeID, offset, err = readUvarint(body, offset); err != nil {
		return presence.Route{}, offset, err
	}
	if route.OwnerBootID, offset, err = readUvarint(body, offset); err != nil {
		return presence.Route{}, offset, err
	}
	if route.OwnerSeq, offset, err = readUvarint(body, offset); err != nil {
		return presence.Route{}, offset, err
	}
	if route.SessionID, offset, err = readUvarint(body, offset); err != nil {
		return presence.Route{}, offset, err
	}
	if route.DeviceID, offset, err = readStringInterned(body, offset); err != nil {
		return presence.Route{}, offset, err
	}
	if route.DeviceFlag, offset, err = readByte(body, offset, "presence device flag"); err != nil {
		return presence.Route{}, offset, err
	}
	if route.DeviceLevel, offset, err = readByte(body, offset, "presence device level"); err != nil {
		return presence.Route{}, offset, err
	}
	if route.Listener, offset, err = readStringInterned(body, offset); err != nil {
		return presence.Route{}, offset, err
	}
	if route.ConnectedUnix, offset, err = readVarint(body, offset); err != nil {
		return presence.Route{}, offset, err
	}
	if route.LastSeenUnix, offset, err = readVarint(body, offset); err != nil {
		return presence.Route{}, offset, err
	}
	return route, offset, nil
}

func appendPresenceRoutes(dst []byte, routes []presence.Route) []byte {
	dst = appendUvarint(dst, uint64(len(routes)))
	for _, route := range routes {
		dst = appendPresenceRoute(dst, route)
	}
	return dst
}

func readPresenceRoutes(body []byte, offset int) ([]presence.Route, int, error) {
	count, next, err := readUvarint(body, offset)
	if err != nil {
		return nil, offset, err
	}
	offset = next
	if count == 0 {
		return nil, offset, nil
	}
	if err := validateCollectionLen(count, len(body)-offset, "presence routes"); err != nil {
		return nil, offset, err
	}
	routes := make([]presence.Route, 0, int(count))
	for i := uint64(0); i < count; i++ {
		var route presence.Route
		if route, offset, err = readPresenceRoute(body, offset); err != nil {
			return nil, offset, err
		}
		routes = append(routes, route)
	}
	return routes, offset, nil
}

func appendPresenceRouteIdentity(dst []byte, identity presence.RouteIdentity) []byte {
	dst = appendString(dst, identity.UID)
	dst = appendUvarint(dst, identity.OwnerNodeID)
	dst = appendUvarint(dst, identity.OwnerBootID)
	dst = appendUvarint(dst, identity.SessionID)
	return dst
}

func readPresenceRouteIdentity(body []byte, offset int) (presence.RouteIdentity, int, error) {
	var identity presence.RouteIdentity
	var err error
	if identity.UID, offset, err = readString(body, offset); err != nil {
		return presence.RouteIdentity{}, offset, err
	}
	if identity.OwnerNodeID, offset, err = readUvarint(body, offset); err != nil {
		return presence.RouteIdentity{}, offset, err
	}
	if identity.OwnerBootID, offset, err = readUvarint(body, offset); err != nil {
		return presence.RouteIdentity{}, offset, err
	}
	if identity.SessionID, offset, err = readUvarint(body, offset); err != nil {
		return presence.RouteIdentity{}, offset, err
	}
	return identity, offset, nil
}

func appendPresenceRegisterResult(dst []byte, result presence.RegisterResult) []byte {
	dst = appendString(dst, string(result.PendingToken))
	return appendPresenceActions(dst, result.Actions)
}

func readPresenceRegisterResult(body []byte, offset int) (presence.RegisterResult, int, error) {
	var result presence.RegisterResult
	var token string
	var err error
	if token, offset, err = readString(body, offset); err != nil {
		return presence.RegisterResult{}, offset, err
	}
	result.PendingToken = presence.PendingRouteToken(token)
	if result.Actions, offset, err = readPresenceActions(body, offset); err != nil {
		return presence.RegisterResult{}, offset, err
	}
	return result, offset, nil
}

func appendPresenceActions(dst []byte, actions []presence.RouteAction) []byte {
	dst = appendUvarint(dst, uint64(len(actions)))
	for _, action := range actions {
		dst = appendPresenceAction(dst, action)
	}
	return dst
}

func appendPresenceAction(dst []byte, action presence.RouteAction) []byte {
	dst = appendString(dst, action.UID)
	dst = appendUvarint(dst, action.OwnerNodeID)
	dst = appendUvarint(dst, action.OwnerBootID)
	dst = appendUvarint(dst, action.SessionID)
	dst = appendString(dst, action.Kind)
	dst = appendString(dst, action.Reason)
	dst = appendVarint(dst, action.DelayMS)
	return dst
}

func readPresenceActions(body []byte, offset int) ([]presence.RouteAction, int, error) {
	count, next, err := readUvarint(body, offset)
	if err != nil {
		return nil, offset, err
	}
	offset = next
	if count == 0 {
		return nil, offset, nil
	}
	if err := validateCollectionLen(count, len(body)-offset, "presence actions"); err != nil {
		return nil, offset, err
	}
	actions := make([]presence.RouteAction, 0, int(count))
	for i := uint64(0); i < count; i++ {
		var action presence.RouteAction
		if action, offset, err = readPresenceAction(body, offset); err != nil {
			return nil, offset, err
		}
		actions = append(actions, action)
	}
	return actions, offset, nil
}

func readPresenceAction(body []byte, offset int) (presence.RouteAction, int, error) {
	var action presence.RouteAction
	var err error
	if action.UID, offset, err = readString(body, offset); err != nil {
		return presence.RouteAction{}, offset, err
	}
	if action.OwnerNodeID, offset, err = readUvarint(body, offset); err != nil {
		return presence.RouteAction{}, offset, err
	}
	if action.OwnerBootID, offset, err = readUvarint(body, offset); err != nil {
		return presence.RouteAction{}, offset, err
	}
	if action.SessionID, offset, err = readUvarint(body, offset); err != nil {
		return presence.RouteAction{}, offset, err
	}
	if action.Kind, offset, err = readString(body, offset); err != nil {
		return presence.RouteAction{}, offset, err
	}
	if action.Reason, offset, err = readString(body, offset); err != nil {
		return presence.RouteAction{}, offset, err
	}
	if action.DelayMS, offset, err = readVarint(body, offset); err != nil {
		return presence.RouteAction{}, offset, err
	}
	return action, offset, nil
}

func appendString(dst []byte, value string) []byte {
	dst = appendUvarint(dst, uint64(len(value)))
	return append(dst, value...)
}

func readString(body []byte, offset int) (string, int, error) {
	n, next, err := readUvarint(body, offset)
	if err != nil {
		return "", offset, err
	}
	offset = next
	if n > uint64(len(body)-offset) {
		return "", offset, fmt.Errorf("internal/access/node: short string")
	}
	end := offset + int(n)
	return string(body[offset:end]), end, nil
}

func appendUvarint(dst []byte, value uint64) []byte {
	var buf [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(buf[:], value)
	return append(dst, buf[:n]...)
}

func readUvarint(body []byte, offset int) (uint64, int, error) {
	if offset >= len(body) {
		return 0, offset, fmt.Errorf("internal/access/node: short uvarint")
	}
	value, n := binary.Uvarint(body[offset:])
	if n <= 0 {
		return 0, offset, fmt.Errorf("internal/access/node: invalid uvarint")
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
		return 0, offset, fmt.Errorf("internal/access/node: short varint")
	}
	value, n := binary.Varint(body[offset:])
	if n <= 0 {
		return 0, offset, fmt.Errorf("internal/access/node: invalid varint")
	}
	return value, offset + n, nil
}

func readByte(body []byte, offset int, label string) (byte, int, error) {
	if offset >= len(body) {
		return 0, offset, fmt.Errorf("internal/access/node: short %s", label)
	}
	return body[offset], offset + 1, nil
}

func validateCollectionLen(count uint64, remaining int, label string) error {
	if count > uint64(remaining) {
		return fmt.Errorf("internal/access/node: %s length exceeds payload", label)
	}
	if count > maxPresenceRPCCollectionLen {
		return fmt.Errorf("internal/access/node: %s length exceeds limit", label)
	}
	return nil
}

func hasMagic(body []byte, magic []byte) bool {
	if len(body) < len(magic) {
		return false
	}
	for i := range magic {
		if body[i] != magic[i] {
			return false
		}
	}
	return true
}
