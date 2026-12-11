package proxy

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"slices"
	"strings"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
)

var (
	runtimeMetaRPCRequestMagicV1   = [...]byte{'W', 'K', 'R', 'M', 1}
	runtimeMetaRPCRequestMagicV2   = [...]byte{'W', 'K', 'R', 'M', 2}
	runtimeMetaRPCRequestMagic     = [...]byte{'W', 'K', 'R', 'M', 3}
	runtimeMetaRPCRequestMagicLen  = len(runtimeMetaRPCRequestMagic)
	runtimeMetaRPCResponseMagicV1  = [...]byte{'W', 'K', 'R', 'R', 1}
	runtimeMetaRPCResponseMagicV2  = [...]byte{'W', 'K', 'R', 'R', 2}
	runtimeMetaRPCResponseMagic    = [...]byte{'W', 'K', 'R', 'R', 3}
	runtimeMetaRPCResponseMagicLen = len(runtimeMetaRPCResponseMagic)
)

const (
	runtimeMetaRPCGetID byte = iota + 1
	runtimeMetaRPCBatchGetID
	runtimeMetaRPCListID
	runtimeMetaRPCScanPageID
	runtimeMetaRPCGetFreshID
)

// encodeRuntimeMetaRPCRequestBinary encodes runtime meta requests without JSON reflection.
func encodeRuntimeMetaRPCRequestBinary(req runtimeMetaRPCRequest) ([]byte, error) {
	if req.Op == runtimeMetaRPCBatchGet && len(req.Keys) > runtimeMetaBatchMaxReads {
		return nil, fmt.Errorf("%w: runtime metadata batch has %d reads, max %d", metadb.ErrInvalidArgument, len(req.Keys), runtimeMetaBatchMaxReads)
	}
	opID, err := runtimeMetaOpID(req.Op)
	if err != nil {
		return nil, err
	}
	codecVersion := runtimeMetaRPCCodecVersionOrLatest(req.CodecVersion)
	if req.Op == runtimeMetaRPCGetFresh && (codecVersion != 3 || !validRuntimeMetaFreshRequest(req)) {
		return nil, metadb.ErrInvalidArgument
	}
	requestMagic, err := runtimeMetaRPCRequestMagicForVersion(codecVersion)
	if err != nil {
		return nil, err
	}
	dst := make([]byte, 0, estimateRuntimeMetaRequestBinarySize(req))
	dst = append(dst, requestMagic...)
	dst = append(dst, opID)
	dst = runtimeMetaAppendUvarint(dst, req.SlotID)
	dst = runtimeMetaAppendString(dst, req.ChannelID)
	dst = runtimeMetaAppendVarint(dst, req.ChannelType)
	dst = runtimeMetaAppendChannelKeys(dst, req.Keys)
	dst = runtimeMetaAppendCursorPtr(dst, req.After)
	dst = runtimeMetaAppendVarint(dst, int64(req.Limit))
	return dst, nil
}

func decodeRuntimeMetaRPCRequest(body []byte) (runtimeMetaRPCRequest, error) {
	requestVersion, ok := runtimeMetaRPCRequestVersion(body)
	if !ok {
		return runtimeMetaRPCRequest{}, fmt.Errorf("metastore: invalid runtime meta request codec")
	}
	offset := runtimeMetaRPCRequestMagicLen
	if offset >= len(body) {
		return runtimeMetaRPCRequest{}, fmt.Errorf("metastore: short runtime meta op")
	}
	op, err := runtimeMetaOpFromID(body[offset])
	if err != nil {
		return runtimeMetaRPCRequest{}, err
	}
	// Bound fresh point-read frames before the shared batch decoder allocates
	// collections or decodes the channel identity.
	if op == runtimeMetaRPCGetFresh && (requestVersion != 3 || len(body) > runtimeMetaFreshMaxRequestBytes) {
		return runtimeMetaRPCRequest{}, metadb.ErrInvalidArgument
	}
	offset++

	var req runtimeMetaRPCRequest
	req.Op = op
	req.CodecVersion = requestVersion
	if req.SlotID, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
		return runtimeMetaRPCRequest{}, err
	}
	if req.ChannelID, offset, err = runtimeMetaReadString(body, offset); err != nil {
		return runtimeMetaRPCRequest{}, err
	}
	if req.ChannelType, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
		return runtimeMetaRPCRequest{}, err
	}
	if req.Op == runtimeMetaRPCGetFresh {
		// A point request has no keys, cursor or limit.
		if !bytes.Equal(body[offset:], []byte{0, 0, 0}) || !validRuntimeMetaFreshRequest(req) {
			return runtimeMetaRPCRequest{}, metadb.ErrInvalidArgument
		}
		return req, nil
	}
	if req.Keys, offset, err = runtimeMetaReadChannelKeys(body, offset); err != nil {
		return runtimeMetaRPCRequest{}, err
	}
	if req.After, offset, err = runtimeMetaReadCursorPtr(body, offset); err != nil {
		return runtimeMetaRPCRequest{}, err
	}
	if req.Limit, offset, err = runtimeMetaReadInt(body, offset, "runtime meta limit"); err != nil {
		return runtimeMetaRPCRequest{}, err
	}
	if offset != len(body) {
		return runtimeMetaRPCRequest{}, fmt.Errorf("metastore: trailing runtime meta request bytes")
	}
	return req, nil
}

func encodeRuntimeMetaRPCResponseBinary(resp runtimeMetaRPCResponse) ([]byte, error) {
	return encodeRuntimeMetaRPCResponseForVersion(resp, 0)
}

func encodeRuntimeMetaRPCResponseForVersion(resp runtimeMetaRPCResponse, version byte) ([]byte, error) {
	version = runtimeMetaRPCCodecVersionOrLatest(version)
	responseMagic, err := runtimeMetaRPCResponseMagicForVersion(version)
	if err != nil {
		return nil, err
	}
	includeWriteFence := version >= 2
	includeRouteGeneration := version >= 3
	dst := make([]byte, 0, estimateRuntimeMetaResponseBinarySize(resp))
	dst = append(dst, responseMagic...)
	dst = runtimeMetaAppendString(dst, resp.Status)
	dst = runtimeMetaAppendUvarint(dst, resp.LeaderID)
	dst = runtimeMetaAppendMetaPtrWithOptions(dst, resp.Meta, runtimeMetaEncodeOptions{
		includeWriteFence:      includeWriteFence,
		includeRouteGeneration: includeRouteGeneration,
	})
	dst = runtimeMetaAppendMetasWithOptions(dst, resp.Metas, runtimeMetaEncodeOptions{
		includeWriteFence:      includeWriteFence,
		includeRouteGeneration: includeRouteGeneration,
	})
	dst = runtimeMetaAppendCursor(dst, resp.Cursor)
	dst = runtimeMetaAppendBool(dst, resp.Done)
	return dst, nil
}

func decodeRuntimeMetaRPCResponseBinary(body []byte) (runtimeMetaRPCResponse, error) {
	return decodeRuntimeMetaRPCResponseFields(body, false)
}

func decodeRuntimeMetaRPCResponseFields(body []byte, pointOnly bool) (runtimeMetaRPCResponse, error) {
	responseVersion, ok := runtimeMetaRPCResponseVersion(body)
	if !ok {
		return runtimeMetaRPCResponse{}, fmt.Errorf("metastore: invalid runtime meta response codec")
	}
	offset := runtimeMetaRPCResponseMagicLen
	includeWriteFence := responseVersion >= 2
	includeRouteGeneration := responseVersion >= 3
	var resp runtimeMetaRPCResponse
	var err error
	if resp.Status, offset, err = runtimeMetaReadStatus(body, offset); err != nil {
		return runtimeMetaRPCResponse{}, err
	}
	if resp.LeaderID, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
		return runtimeMetaRPCResponse{}, err
	}
	if resp.Meta, offset, err = runtimeMetaReadMetaPtr(body, offset, runtimeMetaEncodeOptions{
		includeWriteFence:      includeWriteFence,
		includeRouteGeneration: includeRouteGeneration,
	}); err != nil {
		return runtimeMetaRPCResponse{}, err
	}
	if pointOnly {
		// A point reply has no additional rows, cursor or page marker.
		if !bytes.Equal(body[offset:], []byte{0, 0, 0, 0}) {
			return runtimeMetaRPCResponse{}, metadb.ErrCorruptValue
		}
		return resp, nil
	}
	if resp.Metas, offset, err = runtimeMetaReadMetas(body, offset, runtimeMetaEncodeOptions{
		includeWriteFence:      includeWriteFence,
		includeRouteGeneration: includeRouteGeneration,
	}); err != nil {
		return runtimeMetaRPCResponse{}, err
	}
	var expectedCursorID string
	if len(resp.Metas) > 0 {
		expectedCursorID = resp.Metas[len(resp.Metas)-1].ChannelID
	}
	if resp.Cursor, offset, err = runtimeMetaReadCursorExpected(body, offset, expectedCursorID); err != nil {
		return runtimeMetaRPCResponse{}, err
	}
	if resp.Done, offset, err = runtimeMetaReadBool(body, offset); err != nil {
		return runtimeMetaRPCResponse{}, err
	}
	if offset != len(body) {
		return runtimeMetaRPCResponse{}, fmt.Errorf("metastore: trailing runtime meta response bytes")
	}
	return resp, nil
}

func isRuntimeMetaRPCRequestBinary(body []byte) bool {
	_, ok := runtimeMetaRPCRequestVersion(body)
	return ok
}

func isRuntimeMetaRPCResponseBinary(body []byte) bool {
	_, ok := runtimeMetaRPCResponseVersion(body)
	return ok
}

func runtimeMetaRPCRequestVersion(body []byte) (byte, bool) {
	if runtimeMetaHasMagic(body, runtimeMetaRPCRequestMagic[:]) {
		return runtimeMetaRPCRequestMagic[len(runtimeMetaRPCRequestMagic)-1], true
	}
	if runtimeMetaHasMagic(body, runtimeMetaRPCRequestMagicV2[:]) {
		return runtimeMetaRPCRequestMagicV2[len(runtimeMetaRPCRequestMagicV2)-1], true
	}
	if runtimeMetaHasMagic(body, runtimeMetaRPCRequestMagicV1[:]) {
		return runtimeMetaRPCRequestMagicV1[len(runtimeMetaRPCRequestMagicV1)-1], true
	}
	return 0, false
}

func runtimeMetaRPCResponseVersion(body []byte) (byte, bool) {
	if runtimeMetaHasMagic(body, runtimeMetaRPCResponseMagic[:]) {
		return runtimeMetaRPCResponseMagic[len(runtimeMetaRPCResponseMagic)-1], true
	}
	if runtimeMetaHasMagic(body, runtimeMetaRPCResponseMagicV2[:]) {
		return runtimeMetaRPCResponseMagicV2[len(runtimeMetaRPCResponseMagicV2)-1], true
	}
	if runtimeMetaHasMagic(body, runtimeMetaRPCResponseMagicV1[:]) {
		return runtimeMetaRPCResponseMagicV1[len(runtimeMetaRPCResponseMagicV1)-1], true
	}
	return 0, false
}

func runtimeMetaRPCCodecVersionOrLatest(version byte) byte {
	if version == 0 {
		return 3
	}
	return version
}

func runtimeMetaRPCRequestMagicForVersion(version byte) ([]byte, error) {
	switch version {
	case 1:
		return runtimeMetaRPCRequestMagicV1[:], nil
	case 2:
		return runtimeMetaRPCRequestMagicV2[:], nil
	case 3:
		return runtimeMetaRPCRequestMagic[:], nil
	default:
		return nil, fmt.Errorf("metastore: unsupported runtime meta request codec version %d", version)
	}
}

func runtimeMetaRPCResponseMagicForVersion(version byte) ([]byte, error) {
	switch version {
	case 1:
		return runtimeMetaRPCResponseMagicV1[:], nil
	case 2:
		return runtimeMetaRPCResponseMagicV2[:], nil
	case 3:
		return runtimeMetaRPCResponseMagic[:], nil
	default:
		return nil, fmt.Errorf("metastore: unsupported runtime meta response codec version %d", version)
	}
}

func runtimeMetaOpID(op string) (byte, error) {
	switch op {
	case runtimeMetaRPCGet:
		return runtimeMetaRPCGetID, nil
	case runtimeMetaRPCGetFresh:
		return runtimeMetaRPCGetFreshID, nil
	case runtimeMetaRPCBatchGet:
		return runtimeMetaRPCBatchGetID, nil
	case runtimeMetaRPCList:
		return runtimeMetaRPCListID, nil
	case runtimeMetaRPCScanPage:
		return runtimeMetaRPCScanPageID, nil
	default:
		return 0, fmt.Errorf("metastore: unknown runtime meta rpc op %q", op)
	}
}

func runtimeMetaOpFromID(op byte) (string, error) {
	switch op {
	case runtimeMetaRPCGetID:
		return runtimeMetaRPCGet, nil
	case runtimeMetaRPCGetFreshID:
		return runtimeMetaRPCGetFresh, nil
	case runtimeMetaRPCBatchGetID:
		return runtimeMetaRPCBatchGet, nil
	case runtimeMetaRPCListID:
		return runtimeMetaRPCList, nil
	case runtimeMetaRPCScanPageID:
		return runtimeMetaRPCScanPage, nil
	default:
		return "", fmt.Errorf("metastore: unknown runtime meta rpc op id %d", op)
	}
}

func runtimeMetaAppendChannelKeys(dst []byte, keys []metadb.ChannelKey) []byte {
	dst = runtimeMetaAppendUvarint(dst, uint64(len(keys)))
	for _, key := range keys {
		dst = runtimeMetaAppendString(dst, key.ChannelID)
		dst = runtimeMetaAppendVarint(dst, key.ChannelType)
	}
	return dst
}

func runtimeMetaReadChannelKeys(body []byte, offset int) ([]metadb.ChannelKey, int, error) {
	count, next, err := runtimeMetaReadUvarint(body, offset)
	if err != nil {
		return nil, offset, err
	}
	offset = next
	if count > runtimeMetaBatchMaxReads {
		return nil, offset, fmt.Errorf("%w: runtime metadata batch has %d reads, max %d", metadb.ErrInvalidArgument, count, runtimeMetaBatchMaxReads)
	}
	keysLen, err := runtimeMetaCollectionLen(count, len(body)-offset, "runtime meta keys")
	if err != nil {
		return nil, offset, err
	}
	keys := make([]metadb.ChannelKey, keysLen)
	for i := range keys {
		if keys[i].ChannelID, offset, err = runtimeMetaReadString(body, offset); err != nil {
			return nil, offset, err
		}
		if keys[i].ChannelType, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
			return nil, offset, err
		}
	}
	return keys, offset, nil
}

func runtimeMetaAppendCursorPtr(dst []byte, cursor *metadb.ChannelRuntimeMetaCursor) []byte {
	if cursor == nil {
		return append(dst, 0)
	}
	dst = append(dst, 1)
	return runtimeMetaAppendCursor(dst, *cursor)
}

func runtimeMetaReadCursorPtr(body []byte, offset int) (*metadb.ChannelRuntimeMetaCursor, int, error) {
	marker, next, err := runtimeMetaReadMarker(body, offset, "runtime meta cursor")
	if err != nil || marker == 0 {
		return nil, next, err
	}
	cursor, next, err := runtimeMetaReadCursor(body, next)
	if err != nil {
		return nil, offset, err
	}
	return &cursor, next, nil
}

func runtimeMetaAppendCursor(dst []byte, cursor metadb.ChannelRuntimeMetaCursor) []byte {
	dst = runtimeMetaAppendString(dst, cursor.ChannelID)
	dst = runtimeMetaAppendVarint(dst, cursor.ChannelType)
	return dst
}

func runtimeMetaReadCursor(body []byte, offset int) (metadb.ChannelRuntimeMetaCursor, int, error) {
	return runtimeMetaReadCursorExpected(body, offset, "")
}

func runtimeMetaReadCursorExpected(body []byte, offset int, expectedChannelID string) (metadb.ChannelRuntimeMetaCursor, int, error) {
	var cursor metadb.ChannelRuntimeMetaCursor
	var err error
	if cursor.ChannelID, offset, err = runtimeMetaReadStringMatch(body, offset, expectedChannelID); err != nil {
		return metadb.ChannelRuntimeMetaCursor{}, offset, err
	}
	if cursor.ChannelType, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
		return metadb.ChannelRuntimeMetaCursor{}, offset, err
	}
	return cursor, offset, nil
}

type runtimeMetaEncodeOptions struct {
	includeWriteFence      bool
	includeRouteGeneration bool
}

func runtimeMetaAppendMetaPtr(dst []byte, meta *metadb.ChannelRuntimeMeta) []byte {
	return runtimeMetaAppendMetaPtrWithOptions(dst, meta, runtimeMetaEncodeOptions{
		includeWriteFence:      true,
		includeRouteGeneration: true,
	})
}

func runtimeMetaAppendMetaPtrWithOptions(dst []byte, meta *metadb.ChannelRuntimeMeta, opts runtimeMetaEncodeOptions) []byte {
	if meta == nil {
		return append(dst, 0)
	}
	dst = append(dst, 1)
	return runtimeMetaAppendMeta(dst, *meta, opts)
}

func runtimeMetaReadMetaPtr(body []byte, offset int, opts runtimeMetaEncodeOptions) (*metadb.ChannelRuntimeMeta, int, error) {
	marker, next, err := runtimeMetaReadMarker(body, offset, "runtime meta")
	if err != nil || marker == 0 {
		return nil, next, err
	}
	meta, next, err := runtimeMetaReadMeta(body, next, opts)
	if err != nil {
		return nil, offset, err
	}
	return &meta, next, nil
}

func runtimeMetaAppendMetas(dst []byte, metas []metadb.ChannelRuntimeMeta) []byte {
	return runtimeMetaAppendMetasWithOptions(dst, metas, runtimeMetaEncodeOptions{
		includeWriteFence:      true,
		includeRouteGeneration: true,
	})
}

func runtimeMetaAppendMetasWithOptions(dst []byte, metas []metadb.ChannelRuntimeMeta, opts runtimeMetaEncodeOptions) []byte {
	dst = runtimeMetaAppendUvarint(dst, uint64(len(metas)))
	for _, meta := range metas {
		dst = runtimeMetaAppendMeta(dst, meta, opts)
	}
	return dst
}

func runtimeMetaReadMetas(body []byte, offset int, opts runtimeMetaEncodeOptions) ([]metadb.ChannelRuntimeMeta, int, error) {
	count, next, err := runtimeMetaReadUvarint(body, offset)
	if err != nil {
		return nil, offset, err
	}
	offset = next
	metasLen, err := runtimeMetaCollectionLen(count, len(body)-offset, "runtime meta list")
	if err != nil {
		return nil, offset, err
	}
	metas := make([]metadb.ChannelRuntimeMeta, metasLen)
	if metasLen == 0 {
		return metas, offset, nil
	}
	var u64Arena runtimeUint64Arena
	u64Arena.reserve(metasLen * 6)
	var patchStack [64]wireStringPatch
	patches := patchStack[:0]
	totalStrBytes := 0
	for i := range metas {
		var spans runtimeMetaStringSpans
		if offset, spans, err = runtimeMetaReadMetaSpans(body, offset, opts, "", &metas[i], &u64Arena); err != nil {
			return nil, offset, err
		}
		if spans.chStart < spans.chEnd {
			patches = append(patches, wireStringPatch{dst: &metas[i].ChannelID, start: spans.chStart, end: spans.chEnd})
			totalStrBytes += spans.chEnd - spans.chStart
		}
		if spans.wfStart < spans.wfEnd {
			patches = append(patches, wireStringPatch{dst: &metas[i].WriteFenceToken, start: spans.wfStart, end: spans.wfEnd})
			totalStrBytes += spans.wfEnd - spans.wfStart
		}
	}
	materializeWireStringPatches(body, patches, totalStrBytes)
	return metas, offset, nil
}

func runtimeMetaAppendMeta(dst []byte, meta metadb.ChannelRuntimeMeta, opts runtimeMetaEncodeOptions) []byte {
	dst = runtimeMetaAppendString(dst, meta.ChannelID)
	dst = runtimeMetaAppendVarint(dst, meta.ChannelType)
	dst = runtimeMetaAppendUvarint(dst, meta.ChannelEpoch)
	dst = runtimeMetaAppendUvarint(dst, meta.LeaderEpoch)
	dst = runtimeMetaAppendNormalizedUint64s(dst, meta.Replicas)
	dst = runtimeMetaAppendNormalizedUint64s(dst, meta.ISR)
	dst = runtimeMetaAppendUvarint(dst, meta.Leader)
	dst = runtimeMetaAppendVarint(dst, meta.MinISR)
	dst = append(dst, meta.Status)
	dst = runtimeMetaAppendUvarint(dst, meta.Features)
	dst = runtimeMetaAppendVarint(dst, meta.LeaseUntilMS)
	dst = runtimeMetaAppendUvarint(dst, meta.RetentionThroughSeq)
	dst = runtimeMetaAppendVarint(dst, meta.RetentionUpdatedAtMS)
	routeGen := meta.RouteGeneration
	if routeGen == 0 {
		routeGen = max(meta.ChannelEpoch, meta.LeaderEpoch, meta.WriteFenceVersion, 1)
	}
	if !opts.includeWriteFence {
		if opts.includeRouteGeneration {
			dst = runtimeMetaAppendUvarint(dst, routeGen)
		}
		return dst
	}
	dst = runtimeMetaAppendString(dst, meta.WriteFenceToken)
	dst = runtimeMetaAppendUvarint(dst, meta.WriteFenceVersion)
	dst = append(dst, meta.WriteFenceReason)
	dst = runtimeMetaAppendVarint(dst, meta.WriteFenceUntilMS)
	if opts.includeRouteGeneration {
		dst = runtimeMetaAppendUvarint(dst, routeGen)
	}
	return dst
}

// runtimeMetaAppendNormalizedUint64s encodes a sorted, deduplicated uint64 set
// matching metadb.NormalizeChannelRuntimeMeta without cloning already-canonical
// slices or mutating caller storage.
func runtimeMetaAppendNormalizedUint64s(dst []byte, values []uint64) []byte {
	if len(values) == 0 {
		return append(dst, 0)
	}
	strictlyIncreasing := true
	for i := 1; i < len(values); i++ {
		if values[i] <= values[i-1] {
			strictlyIncreasing = false
			break
		}
	}
	if strictlyIncreasing {
		return runtimeMetaAppendUint64s(dst, values)
	}
	var stack [16]uint64
	var tmp []uint64
	if len(values) <= len(stack) {
		tmp = stack[:len(values)]
	} else {
		tmp = make([]uint64, len(values))
	}
	copy(tmp, values)
	slices.Sort(tmp)
	tmp = slices.Compact(tmp)
	return runtimeMetaAppendUint64s(dst, tmp)
}

func runtimeMetaReadMeta(body []byte, offset int, opts runtimeMetaEncodeOptions) (metadb.ChannelRuntimeMeta, int, error) {
	return runtimeMetaReadMetaExpected(body, offset, opts, "")
}

func runtimeMetaReadMetaExpected(body []byte, offset int, opts runtimeMetaEncodeOptions, expectedChannelID string) (metadb.ChannelRuntimeMeta, int, error) {
	var meta metadb.ChannelRuntimeMeta
	next, spans, err := runtimeMetaReadMetaSpans(body, offset, opts, expectedChannelID, &meta, nil)
	if err != nil {
		return metadb.ChannelRuntimeMeta{}, next, err
	}
	if spans.chStart < spans.chEnd && spans.wfStart < spans.wfEnd {
		var sb strings.Builder
		sb.Grow((spans.chEnd - spans.chStart) + (spans.wfEnd - spans.wfStart))
		sb.Write(body[spans.chStart:spans.chEnd])
		sb.Write(body[spans.wfStart:spans.wfEnd])
		packed := sb.String()
		chLen := spans.chEnd - spans.chStart
		meta.ChannelID = packed[:chLen]
		meta.WriteFenceToken = packed[chLen:]
	} else {
		if spans.chStart < spans.chEnd {
			meta.ChannelID = string(body[spans.chStart:spans.chEnd])
		}
		if spans.wfStart < spans.wfEnd {
			meta.WriteFenceToken = string(body[spans.wfStart:spans.wfEnd])
		}
	}
	return meta, next, nil
}

// runtimeUint64Arena packs decoded Replicas and ISR slices across a batch into
// shared slabs while preserving 3-index full-slice capacity isolation (s:e:e).
// When lease is non-nil, slabs are borrowed from slotUint64SlicePool and zeroed
// on lease.Release().
type runtimeUint64Arena struct {
	lease *readpool.Lease
	buf   []uint64
}

func (a *runtimeUint64Arena) reserve(n int) {
	if n > len(a.buf) {
		a.buf = slotUint64SlicePool.MakeLen(a.lease, n)
	}
}

func (a *runtimeUint64Arena) alloc(n int) []uint64 {
	if n == 0 {
		return nil
	}
	if len(a.buf) < n {
		capSize := 256
		if n > capSize {
			capSize = n
		}
		a.buf = slotUint64SlicePool.MakeLen(a.lease, capSize)
	}
	out := a.buf[:n:n]
	a.buf = a.buf[n:]
	return out
}

type wireStringPatch struct {
	dst   *string
	alias *string
	start int
	end   int
}

type runtimeMetaStringSpans struct {
	chStart int
	chEnd   int
	wfStart int
	wfEnd   int
}

// runtimeMetaReadStringSpan reads a length-prefixed string header without
// allocating. When the bytes match expected, matched is returned with an empty
// span; otherwise start < end identifies the raw slice inside body.
func runtimeMetaReadStringSpan(body []byte, offset int, expected string) (matched string, start, end, next int, err error) {
	length, pos, err := runtimeMetaReadUvarint(body, offset)
	if err != nil {
		return "", 0, 0, offset, err
	}
	endPos := pos + int(length)
	if endPos < pos || endPos > len(body) {
		return "", 0, 0, pos, fmt.Errorf("metastore: short string")
	}
	if length == 0 {
		return "", 0, 0, endPos, nil
	}
	raw := body[pos:endPos]
	if len(expected) == len(raw) && string(raw) == expected {
		return expected, 0, 0, endPos, nil
	}
	return "", pos, endPos, endPos, nil
}

// materializeWireStringPatches packs all recorded spans from body into a single
// pure-Go strings.Builder allocation without escaping caller stack patch arrays.
func materializeWireStringPatches(body []byte, patches []wireStringPatch, totalBytes int) {
	if len(patches) == 0 {
		return
	}
	if len(patches) == 1 {
		p := patches[0]
		s := string(body[p.start:p.end])
		*p.dst = s
		if p.alias != nil {
			*p.alias = s
		}
		return
	}
	var sb strings.Builder
	sb.Grow(totalBytes)
	for _, p := range patches {
		sb.Write(body[p.start:p.end])
	}
	packed := sb.String()
	pos := 0
	for _, p := range patches {
		n := p.end - p.start
		s := packed[pos : pos+n]
		*p.dst = s
		if p.alias != nil {
			*p.alias = s
		}
		pos += n
	}
}

func runtimeMetaReadMetaSpans(
	body []byte,
	offset int,
	opts runtimeMetaEncodeOptions,
	expectedChannelID string,
	meta *metadb.ChannelRuntimeMeta,
	u64Arena *runtimeUint64Arena,
) (int, runtimeMetaStringSpans, error) {
	*meta = metadb.ChannelRuntimeMeta{}
	var spans runtimeMetaStringSpans
	var err error
	if meta.ChannelID, spans.chStart, spans.chEnd, offset, err = runtimeMetaReadStringSpan(body, offset, expectedChannelID); err != nil {
		return offset, spans, err
	}
	if meta.ChannelType, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
		return offset, spans, err
	}
	if meta.ChannelEpoch, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
		return offset, spans, err
	}
	if meta.LeaderEpoch, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
		return offset, spans, err
	}
	if u64Arena != nil {
		if meta.Replicas, meta.ISR, offset, err = runtimeMetaReadUint64PairArena(body, offset, u64Arena); err != nil {
			return offset, spans, err
		}
	} else {
		if meta.Replicas, meta.ISR, offset, err = runtimeMetaReadUint64Pair(body, offset); err != nil {
			return offset, spans, err
		}
	}
	if meta.Leader, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
		return offset, spans, err
	}
	if meta.MinISR, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
		return offset, spans, err
	}
	if offset >= len(body) {
		return offset, spans, fmt.Errorf("metastore: short runtime meta status")
	}
	meta.Status = body[offset]
	offset++
	if meta.Features, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
		return offset, spans, err
	}
	if meta.LeaseUntilMS, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
		return offset, spans, err
	}
	if meta.RetentionThroughSeq, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
		return offset, spans, err
	}
	if meta.RetentionUpdatedAtMS, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
		return offset, spans, err
	}
	if !opts.includeWriteFence {
		if opts.includeRouteGeneration {
			if meta.RouteGeneration, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
				return offset, spans, err
			}
		}
		*meta = metadb.NormalizeOwnedChannelRuntimeMeta(*meta)
		return offset, spans, nil
	}
	if meta.WriteFenceToken, spans.wfStart, spans.wfEnd, offset, err = runtimeMetaReadStringSpan(body, offset, ""); err != nil {
		return offset, spans, err
	}
	if meta.WriteFenceVersion, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
		return offset, spans, err
	}
	if offset >= len(body) {
		return offset, spans, fmt.Errorf("metastore: short runtime meta write fence reason")
	}
	meta.WriteFenceReason = body[offset]
	offset++
	if meta.WriteFenceUntilMS, offset, err = runtimeMetaReadVarint(body, offset); err != nil {
		return offset, spans, err
	}
	if opts.includeRouteGeneration {
		if meta.RouteGeneration, offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
			return offset, spans, err
		}
	}
	*meta = metadb.NormalizeOwnedChannelRuntimeMeta(*meta)
	return offset, spans, nil
}

func runtimeMetaReadUint64PairArena(body []byte, offset int, arena *runtimeUint64Arena) ([]uint64, []uint64, int, error) {
	rCount, next, err := runtimeMetaReadUvarint(body, offset)
	if err != nil {
		return nil, nil, offset, err
	}
	offset = next
	rLen, err := runtimeMetaCollectionLen(rCount, len(body)-offset, "runtime meta uint64 list")
	if err != nil {
		return nil, nil, offset, err
	}
	var outR []uint64
	if rLen > 0 {
		outR = arena.alloc(rLen)
		for i := range outR {
			if outR[i], offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
				return nil, nil, offset, err
			}
		}
	}
	iCount, next, err := runtimeMetaReadUvarint(body, offset)
	if err != nil {
		return nil, nil, offset, err
	}
	offset = next
	iLen, err := runtimeMetaCollectionLen(iCount, len(body)-offset, "runtime meta uint64 list")
	if err != nil {
		return nil, nil, offset, err
	}
	var outI []uint64
	if iLen > 0 {
		outI = arena.alloc(iLen)
		for i := range outI {
			if outI[i], offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
				return nil, nil, offset, err
			}
		}
	}
	return outR, outI, offset, nil
}

// runtimeMetaReadUint64Pair decodes adjacent Replicas and ISR lists into one
// packed allocation with full-slice capacity isolation for small clusters.
func runtimeMetaReadUint64Pair(body []byte, offset int) ([]uint64, []uint64, int, error) {
	var rStack [8]uint64
	rLen, rHeap, next, err := runtimeMetaReadUint64sInto(body, offset, rStack[:])
	if err != nil {
		return nil, nil, offset, err
	}
	offset = next
	var iStack [8]uint64
	iLen, iHeap, next, err := runtimeMetaReadUint64sInto(body, offset, iStack[:])
	if err != nil {
		return nil, nil, offset, err
	}
	offset = next

	if rHeap == nil && iHeap == nil {
		if rLen == 0 && iLen == 0 {
			return nil, nil, offset, nil
		}
		buf := make([]uint64, rLen+iLen)
		var outR, outI []uint64
		if rLen > 0 {
			copy(buf[:rLen], rStack[:rLen])
			outR = buf[:rLen:rLen]
		}
		if iLen > 0 {
			copy(buf[rLen:], iStack[:iLen])
			outI = buf[rLen : rLen+iLen : rLen+iLen]
		}
		return outR, outI, offset, nil
	}
	var outR, outI []uint64
	if rHeap != nil {
		outR = rHeap
	} else if rLen > 0 {
		outR = append([]uint64(nil), rStack[:rLen]...)
	}
	if iHeap != nil {
		outI = iHeap
	} else if iLen > 0 {
		outI = append([]uint64(nil), iStack[:iLen]...)
	}
	return outR, outI, offset, nil
}

func runtimeMetaReadUint64sInto(body []byte, offset int, scratch []uint64) (int, []uint64, int, error) {
	count, next, err := runtimeMetaReadUvarint(body, offset)
	if err != nil {
		return 0, nil, offset, err
	}
	offset = next
	valuesLen, err := runtimeMetaCollectionLen(count, len(body)-offset, "runtime meta uint64 list")
	if err != nil {
		return 0, nil, offset, err
	}
	if valuesLen <= len(scratch) {
		for i := 0; i < valuesLen; i++ {
			if scratch[i], offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
				return 0, nil, offset, err
			}
		}
		return valuesLen, nil, offset, nil
	}
	values := make([]uint64, valuesLen)
	for i := range values {
		if values[i], offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
			return 0, nil, offset, err
		}
	}
	return valuesLen, values, offset, nil
}

func runtimeMetaAppendUint64s(dst []byte, values []uint64) []byte {
	dst = runtimeMetaAppendUvarint(dst, uint64(len(values)))
	for _, value := range values {
		dst = runtimeMetaAppendUvarint(dst, value)
	}
	return dst
}

func runtimeMetaReadUint64s(body []byte, offset int) ([]uint64, int, error) {
	count, next, err := runtimeMetaReadUvarint(body, offset)
	if err != nil {
		return nil, offset, err
	}
	offset = next
	valuesLen, err := runtimeMetaCollectionLen(count, len(body)-offset, "runtime meta uint64 list")
	if err != nil {
		return nil, offset, err
	}
	values := make([]uint64, valuesLen)
	for i := range values {
		if values[i], offset, err = runtimeMetaReadUvarint(body, offset); err != nil {
			return nil, offset, err
		}
	}
	return values, offset, nil
}

func runtimeMetaAppendBool(dst []byte, v bool) []byte {
	if v {
		return append(dst, 1)
	}
	return append(dst, 0)
}

func runtimeMetaReadBool(body []byte, offset int) (bool, int, error) {
	if offset >= len(body) {
		return false, offset, fmt.Errorf("metastore: short runtime meta bool")
	}
	return body[offset] != 0, offset + 1, nil
}

func runtimeMetaReadMarker(body []byte, offset int, label string) (byte, int, error) {
	if offset >= len(body) {
		return 0, offset, fmt.Errorf("metastore: short %s marker", label)
	}
	marker := body[offset]
	if marker > 1 {
		return 0, offset, fmt.Errorf("metastore: invalid %s marker", label)
	}
	return marker, offset + 1, nil
}

func runtimeMetaAppendUvarint(dst []byte, v uint64) []byte {
	if v < 0x80 {
		return append(dst, byte(v))
	}
	return binary.AppendUvarint(dst, v)
}

func runtimeMetaAppendVarint(dst []byte, v int64) []byte {
	ux := uint64(v) << 1
	if v < 0 {
		ux = ^ux
	}
	if ux < 0x80 {
		return append(dst, byte(ux))
	}
	return binary.AppendVarint(dst, v)
}

func runtimeMetaAppendString(dst []byte, v string) []byte {
	dst = runtimeMetaAppendUvarint(dst, uint64(len(v)))
	return append(dst, v...)
}

func runtimeMetaReadUvarint(body []byte, offset int) (uint64, int, error) {
	if offset >= len(body) {
		return 0, offset, fmt.Errorf("metastore: short uvarint")
	}
	if b := body[offset]; b < 0x80 {
		return uint64(b), offset + 1, nil
	}
	v, n := binary.Uvarint(body[offset:])
	if n <= 0 {
		return 0, offset, fmt.Errorf("metastore: invalid uvarint")
	}
	return v, offset + n, nil
}

func runtimeMetaReadVarint(body []byte, offset int) (int64, int, error) {
	if offset >= len(body) {
		return 0, offset, fmt.Errorf("metastore: short varint")
	}
	if b := body[offset]; b < 0x80 {
		ux := uint64(b)
		x := int64(ux >> 1)
		if ux&1 != 0 {
			x = ^x
		}
		return x, offset + 1, nil
	}
	v, n := binary.Varint(body[offset:])
	if n <= 0 {
		return 0, offset, fmt.Errorf("metastore: invalid varint")
	}
	return v, offset + n, nil
}

// runtimeMetaReadStatus decodes an RPC status string without allocating for
// known canonical status literals.
func runtimeMetaReadStatus(body []byte, offset int) (string, int, error) {
	length, next, err := runtimeMetaReadUvarint(body, offset)
	if err != nil {
		return "", offset, err
	}
	offset = next
	end := offset + int(length)
	if end < offset || end > len(body) {
		return "", offset, fmt.Errorf("metastore: short string")
	}
	if length == 0 {
		return "", end, nil
	}
	raw := body[offset:end]
	switch string(raw) {
	case rpcStatusOK:
		return rpcStatusOK, end, nil
	case rpcStatusNotFound:
		return rpcStatusNotFound, end, nil
	case rpcStatusNotLeader:
		return rpcStatusNotLeader, end, nil
	case rpcStatusNoLeader:
		return rpcStatusNoLeader, end, nil
	case rpcStatusNoSlot:
		return rpcStatusNoSlot, end, nil
	case rpcStatusStaleMeta:
		return rpcStatusStaleMeta, end, nil
	case rpcStatusStaleRoute:
		return rpcStatusStaleRoute, end, nil
	case rpcStatusInvalidArgument:
		return rpcStatusInvalidArgument, end, nil
	case rpcStatusCorruptValue:
		return rpcStatusCorruptValue, end, nil
	case rpcStatusError:
		return rpcStatusError, end, nil
	default:
		return string(raw), end, nil
	}
}

func runtimeMetaReadInt(body []byte, offset int, label string) (int, int, error) {
	v, next, err := runtimeMetaReadVarint(body, offset)
	if err != nil {
		return 0, offset, err
	}
	if int64(int(v)) != v {
		return 0, offset, fmt.Errorf("metastore: %s overflows int", label)
	}
	return int(v), next, nil
}

func runtimeMetaReadString(body []byte, offset int) (string, int, error) {
	return runtimeMetaReadStringMatch(body, offset, "")
}

// runtimeMetaReadStringMatch decodes a length-prefixed string, reusing expected
// without heap allocation when the wire bytes match verbatim.
func runtimeMetaReadStringMatch(body []byte, offset int, expected string) (string, int, error) {
	length, next, err := runtimeMetaReadUvarint(body, offset)
	if err != nil {
		return "", offset, err
	}
	offset = next
	end := offset + int(length)
	if end < offset || end > len(body) {
		return "", offset, fmt.Errorf("metastore: short string")
	}
	if length == 0 {
		return "", end, nil
	}
	raw := body[offset:end]
	if len(expected) == len(raw) && string(raw) == expected {
		return expected, end, nil
	}
	return string(raw), end, nil
}

func runtimeMetaCollectionLen(count uint64, remaining int, label string) (int, error) {
	maxInt := uint64(^uint(0) >> 1)
	if count > maxInt {
		return 0, fmt.Errorf("metastore: %s count overflows int", label)
	}
	if count > uint64(remaining) {
		return 0, fmt.Errorf("metastore: %s count exceeds remaining bytes", label)
	}
	return int(count), nil
}

func runtimeMetaHasMagic(body []byte, magic []byte) bool {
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

func estimateRuntimeMetaRequestBinarySize(req runtimeMetaRPCRequest) int {
	size := len(runtimeMetaRPCRequestMagic) + 1 + binary.MaxVarintLen64*3 + len(req.ChannelID)
	for _, key := range req.Keys {
		size += len(key.ChannelID) + binary.MaxVarintLen64*2
	}
	size += 1
	if req.After != nil {
		size += len(req.After.ChannelID) + binary.MaxVarintLen64*2
	}
	return size
}

func estimateRuntimeMetaResponseBinarySize(resp runtimeMetaRPCResponse) int {
	size := len(runtimeMetaRPCResponseMagic) + len(resp.Status) + binary.MaxVarintLen64*2 + 1
	if resp.Meta != nil {
		size += estimateRuntimeMetaBinarySize(*resp.Meta)
	}
	size += binary.MaxVarintLen64
	for _, meta := range resp.Metas {
		size += estimateRuntimeMetaBinarySize(meta)
	}
	size += len(resp.Cursor.ChannelID) + binary.MaxVarintLen64*2 + 1
	return size
}

func estimateRuntimeMetaBinarySize(meta metadb.ChannelRuntimeMeta) int {
	return len(meta.ChannelID) + len(meta.WriteFenceToken) + 64 + len(meta.Replicas)*2 + len(meta.ISR)*2
}
