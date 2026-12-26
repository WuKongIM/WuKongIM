package replication

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"strings"
	"sync"
	"sync/atomic"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
)

const (
	// MaxExchangeBatchItems is the fixed wire-level item allocation bound.
	MaxExchangeBatchItems = 256
	// MaxExchangeBatchBytes is the fixed wire-level frame allocation bound.
	MaxExchangeBatchBytes = 4 << 20
)

// Wire-only item kinds carry the authority-promise fields. They decode to
// ExchangeReplicate and ExchangeProbe, and are sent only after Controller
// activation proved that every node decodes them; unfenced items keep the
// original kinds byte for byte.
const (
	exchangeWireFencedReplicate byte = 6
	exchangeWirePromiseProbe    byte = 7
)

const (
	// exchangeCompactResultFormatVersion identifies the bitmask-driven compact
	// ExchangeBatchResult wire layout served by RPCChannelQuorumExchangeCompact.
	exchangeCompactResultFormatVersion byte = 1

	exchangeCompactFlagFunding   byte = 1 << 0
	exchangeCompactFlagReplicate byte = 1 << 1
	exchangeCompactFlagProbe     byte = 1 << 2
	exchangeCompactFlagFetch     byte = 1 << 3
	exchangeCompactFlagsMask     byte = exchangeCompactFlagFunding | exchangeCompactFlagReplicate | exchangeCompactFlagProbe | exchangeCompactFlagFetch
)

var (
	errInvalidExchangeFrame = errors.New("channel replication: invalid exchange frame")

	// Canonical wire bytes for zero-valued replication metadata structs.
	// ProposalManifest: 4 uvarints(0) + 32B + 4 uvarints(0) + 32B + 32B = 104 zero bytes.
	zeroProposalManifestWire [104]byte
	// EntryIdentity: 7 uvarints(0) + 32B + 32B + 32B = 103 zero bytes.
	zeroEntryIdentityWire [103]byte
	// ReplicaState: 2 uvarints(0) + ProposalManifest(104B) + EntryIdentity(103B) = 209 zero bytes.
	zeroReplicaStateWire [209]byte
)

type codecStringPatch struct {
	dst    *string
	dstKey *ch.ChannelKey
	start  int
	end    int
}

type codecBytesPatch struct {
	dst   *[]byte
	start int
	end   int
}

type exchangeDecodeScratch struct {
	strPatches   []codecStringPatch
	bytesPatches []codecBytesPatch
	strOffsets   []int
}

const (
	maxPooledDecodePatches           = 2048
	exchangeDecodeScratchFreelistCap = 32
)

var exchangeDecodeScratchPool = sync.Pool{
	New: func() any {
		return &exchangeDecodeScratch{}
	},
}

var exchangeDecodeScratchFreelist struct {
	mu    sync.Mutex
	items [exchangeDecodeScratchFreelistCap]*exchangeDecodeScratch
	count int
}

func acquireExchangeDecodeScratch() *exchangeDecodeScratch {
	exchangeDecodeScratchFreelist.mu.Lock()
	if exchangeDecodeScratchFreelist.count > 0 {
		exchangeDecodeScratchFreelist.count--
		s := exchangeDecodeScratchFreelist.items[exchangeDecodeScratchFreelist.count]
		exchangeDecodeScratchFreelist.items[exchangeDecodeScratchFreelist.count] = nil
		exchangeDecodeScratchFreelist.mu.Unlock()
		return s
	}
	exchangeDecodeScratchFreelist.mu.Unlock()
	return exchangeDecodeScratchPool.Get().(*exchangeDecodeScratch)
}

func releaseExchangeDecodeScratch(s *exchangeDecodeScratch) {
	if s == nil {
		return
	}
	clear(s.strPatches)
	clear(s.bytesPatches)
	if cap(s.strPatches) > maxPooledDecodePatches {
		s.strPatches = nil
	} else {
		s.strPatches = s.strPatches[:0]
	}
	if cap(s.bytesPatches) > maxPooledDecodePatches {
		s.bytesPatches = nil
	} else {
		s.bytesPatches = s.bytesPatches[:0]
	}
	if cap(s.strOffsets) > maxPooledDecodePatches {
		s.strOffsets = nil
	} else {
		s.strOffsets = s.strOffsets[:0]
	}
	exchangeDecodeScratchFreelist.mu.Lock()
	if exchangeDecodeScratchFreelist.count < exchangeDecodeScratchFreelistCap {
		exchangeDecodeScratchFreelist.items[exchangeDecodeScratchFreelist.count] = s
		exchangeDecodeScratchFreelist.count++
		exchangeDecodeScratchFreelist.mu.Unlock()
		return
	}
	exchangeDecodeScratchFreelist.mu.Unlock()
	exchangeDecodeScratchPool.Put(s)
}

type recordSlabArena struct {
	backing []ch.Record
	buf     []ch.Record
	used    int
	hint    int
}

func (a *recordSlabArena) init(dst []ch.Record, hint int) {
	a.hint = hint
	if cap(dst) > 0 {
		a.backing = dst[:cap(dst)]
		a.buf = a.backing
		a.used = 0
	}
}

func (a *recordSlabArena) alloc(n int) []ch.Record {
	if n == 0 {
		return []ch.Record{}
	}
	if len(a.buf) < n {
		size := a.hint
		if size < n {
			size = n
		}
		if size <= MaxExchangeBatchItems {
			allocCap := 8
			for allocCap < size {
				allocCap *= 2
			}
			if allocCap > MaxExchangeBatchItems {
				allocCap = MaxExchangeBatchItems
			}
			size = allocCap
		}
		a.buf = make([]ch.Record, size)
		if cap(a.buf) > cap(a.backing) {
			a.backing = a.buf
			a.used = 0
		}
	}
	out := a.buf[:n:n]
	a.buf = a.buf[n:]
	if len(a.backing) > 0 && cap(out) > 0 {
		// Track high-water prefix on a.backing so callers clear every written
		// element before returning the backing slice to a scratch pool.
		if consumed := len(a.backing) - len(a.buf); consumed > a.used && consumed <= len(a.backing) {
			a.used = consumed
		}
	}
	return out
}

func (a *recordSlabArena) usedBacking() []ch.Record {
	if len(a.backing) == 0 {
		return nil
	}
	if a.used > len(a.backing) {
		return a.backing
	}
	return a.backing[:a.used]
}

// EstimateExchangeBatchSize returns a tight initial byte capacity estimate for
// encoding batch without extra wire reallocations.
func EstimateExchangeBatchSize(batch ExchangeBatch) int {
	return estimateExchangeBatchSize(batch)
}

// PeekExchangeBatchPriority reads the leading wire version and ExchangePriority
// from an encoded ExchangeBatch frame without allocating. Callers may use it to
// route foreground and background RPC decode scratches into isolated freelists
// before full decoding; malformed or unknown frames return (0, false).
func PeekExchangeBatchPriority(raw []byte) (ExchangePriority, bool) {
	version, n := binary.Uvarint(raw)
	if n <= 0 || version != uint64(ExchangeVersion) || n >= len(raw) {
		return 0, false
	}
	priority := ExchangePriority(raw[n])
	if !priority.Valid() {
		return 0, false
	}
	return priority, true
}

// EncodeExchangeBatch encodes one bounded peer request batch.
func EncodeExchangeBatch(batch ExchangeBatch) ([]byte, error) {
	if batch.Version != ExchangeVersion || !batch.Priority.Valid() || len(batch.Items) == 0 || len(batch.Items) > MaxExchangeBatchItems {
		return nil, ch.ErrInvalidConfig
	}
	buf := make([]byte, 0, estimateExchangeBatchSize(batch))
	return AppendExchangeBatch(buf, batch)
}

// AppendExchangeBatch appends one bounded peer request batch to dst, enforcing
// the per-batch encoded byte bound on the appended portion.
func AppendExchangeBatch(dst []byte, batch ExchangeBatch) ([]byte, error) {
	if batch.Version != ExchangeVersion || !batch.Priority.Valid() || len(batch.Items) == 0 || len(batch.Items) > MaxExchangeBatchItems {
		return nil, ch.ErrInvalidConfig
	}
	startLen := len(dst)
	buf := dst
	buf = appendCodecUvarint(buf, uint64(batch.Version))
	buf = append(buf, byte(batch.Priority))
	buf = appendCodecUvarint(buf, uint64(len(batch.Items)))
	for _, item := range batch.Items {
		if item.RequestID == 0 || item.Kind != ExchangeStoragePrepare && item.Kind != ExchangeStorageCancel && item.FundingNonce != 0 {
			return nil, ch.ErrInvalidConfig
		}
		buf = appendCodecUvarint(buf, item.RequestID)
		wireKind := byte(item.Kind)
		switch {
		case item.Kind == ExchangeReplicate && item.Replicate != nil && item.Replicate.Writer != (AuthorityID{}):
			wireKind = exchangeWireFencedReplicate
		case item.Kind == ExchangeProbe && item.Probe != nil && item.Probe.Promise != (AuthorityID{}):
			wireKind = exchangeWirePromiseProbe
		case item.Replicate != nil && item.Replicate.Writer != (AuthorityID{}):
			return nil, ch.ErrInvalidConfig
		}
		buf = append(buf, wireKind)
		switch item.Kind {
		case ExchangeReplicate, ExchangeStoragePrepare, ExchangeStorageCancel:
			if item.Replicate == nil || item.Probe != nil || item.Fetch != nil || !item.Replicate.Valid() {
				return nil, ch.ErrInvalidConfig
			}
			if item.Kind != ExchangeReplicate {
				if batch.Priority != ExchangePriorityForeground || item.FundingNonce == 0 {
					return nil, ch.ErrInvalidConfig
				}
			} else if item.FundingNonce != 0 {
				return nil, ch.ErrInvalidConfig
			}
			buf = appendReplicateRequest(buf, *item.Replicate)
			if item.Kind != ExchangeReplicate {
				buf = appendCodecUvarint(buf, item.FundingNonce)
			}
			if wireKind == exchangeWireFencedReplicate {
				buf = appendAuthorityID(buf, item.Replicate.Writer)
			}
		case ExchangeProbe:
			if batch.Priority != ExchangePriorityForeground || item.Probe == nil || item.Replicate != nil || item.Fetch != nil || !item.Probe.Valid() {
				return nil, ch.ErrInvalidConfig
			}
			buf = appendProbeRequest(buf, *item.Probe)
			if wireKind == exchangeWirePromiseProbe {
				buf = appendAuthorityID(buf, item.Probe.Promise)
			}
		case ExchangeFetch:
			if batch.Priority != ExchangePriorityForeground || item.Fetch == nil || item.Replicate != nil || item.Probe != nil || !item.Fetch.Valid() {
				return nil, ch.ErrInvalidConfig
			}
			buf = appendFetchRequest(buf, *item.Fetch)
		default:
			return nil, ch.ErrInvalidConfig
		}
		if len(buf)-startLen > MaxExchangeBatchBytes {
			return nil, ch.ErrBackpressured
		}
	}
	return buf, nil
}

// DecodeExchangeBatch decodes one bounded peer request batch.
func DecodeExchangeBatch(data []byte) (ExchangeBatch, error) {
	batch, _, err := DecodeExchangeBatchInto(data, nil, nil)
	return batch, err
}

// DecodeExchangeBatchInto decodes one bounded peer request batch into optional
// caller-owned scratch slices for items and replicate requests.
func DecodeExchangeBatchInto(data []byte, itemsDst []ExchangeItem, reqsDst []ReplicateRequest) (ExchangeBatch, []ReplicateRequest, error) {
	batch, reqs, _, err := decodeExchangeBatchInto(data, itemsDst, reqsDst, nil, false)
	return batch, reqs, err
}

// DecodeExchangeBatchBorrowedInto decodes one bounded peer request batch into
// caller-owned scratch slices (including recordsDst) while borrowing payload
// and publication-metadata slices directly from data using capacity-isolated
// three-index sub-slices (data[start:end:end]). Callers MUST ensure data and
// recordsDst outlive synchronous consumption and that downstream handlers never
// retain decoded payload or record slices past return.
func DecodeExchangeBatchBorrowedInto(data []byte, itemsDst []ExchangeItem, reqsDst []ReplicateRequest, recordsDst []ch.Record) (ExchangeBatch, []ReplicateRequest, []ch.Record, error) {
	return decodeExchangeBatchInto(data, itemsDst, reqsDst, recordsDst, true)
}

func decodeExchangeBatchInto(data []byte, itemsDst []ExchangeItem, reqsDst []ReplicateRequest, recordsDst []ch.Record, borrowRawBytes bool) (ExchangeBatch, []ReplicateRequest, []ch.Record, error) {
	if len(data) == 0 || len(data) > MaxExchangeBatchBytes {
		return ExchangeBatch{}, reqsDst, recordsDst[:0], errInvalidExchangeFrame
	}
	scratch := acquireExchangeDecodeScratch()
	defer releaseExchangeDecodeScratch(scratch)

	c := exchangeCursor{data: data, scratch: scratch, borrowRawBytes: borrowRawBytes}
	version, ok := c.uvarint()
	if !ok || version != uint64(ExchangeVersion) {
		return ExchangeBatch{}, reqsDst, recordsDst[:0], errInvalidExchangeFrame
	}
	priorityByte, ok := c.byte()
	priority := ExchangePriority(priorityByte)
	if !ok || !priority.Valid() {
		return ExchangeBatch{}, reqsDst, recordsDst[:0], errInvalidExchangeFrame
	}
	count, ok := c.count(MaxExchangeBatchItems)
	if !ok || count == 0 {
		return ExchangeBatch{}, reqsDst, recordsDst[:0], errInvalidExchangeFrame
	}
	c.recArena.init(recordsDst, count)
	var items []ExchangeItem
	if cap(itemsDst) >= count {
		items = itemsDst[:count]
		clear(items)
	} else {
		allocCap := count
		if itemsDst != nil && count <= MaxExchangeBatchItems {
			allocCap = min(nextPooledDrainCap(count), MaxExchangeBatchItems)
		}
		items = make([]ExchangeItem, count, allocCap)
	}
	var reqs []ReplicateRequest
	if cap(reqsDst) >= count {
		reqs = reqsDst[:0]
	} else {
		reqs = nil
	}
	batch := ExchangeBatch{Version: ExchangeVersion, Priority: priority, Items: items}
	for index := range batch.Items {
		requestID, valid := c.uvarint()
		kind, validKind := c.byte()
		if !valid || !validKind || requestID == 0 {
			return ExchangeBatch{}, reqs, c.recArena.usedBacking(), errInvalidExchangeFrame
		}
		item := ExchangeItem{RequestID: requestID, Kind: ExchangeKind(kind)}
		switch kind {
		case exchangeWireFencedReplicate:
			item.Kind = ExchangeReplicate
		case exchangeWirePromiseProbe:
			item.Kind = ExchangeProbe
		}
		switch item.Kind {
		case ExchangeReplicate, ExchangeStoragePrepare, ExchangeStorageCancel:
			c.recArena.hint = count - index
			if reqs == nil {
				allocCap := count
				if reqsDst != nil && count <= MaxExchangeBatchItems {
					allocCap = min(nextPooledDrainCap(count), MaxExchangeBatchItems)
				}
				reqs = make([]ReplicateRequest, 0, allocCap)
			}
			reqs = append(reqs, ReplicateRequest{})
			req := &reqs[len(reqs)-1]
			valid := c.decodeReplicateRequestInto(req)
			if kind == exchangeWireFencedReplicate {
				var okWriter bool
				req.Writer, okWriter = c.authorityID()
				valid = valid && okWriter && req.Writer != (AuthorityID{})
			}
			if !valid {
				return ExchangeBatch{}, reqs, c.recArena.usedBacking(), errInvalidExchangeFrame
			}
			item.Replicate = req
			if item.Kind != ExchangeReplicate {
				nonce, ok := c.uvarint()
				if priority != ExchangePriorityForeground || !ok || nonce == 0 {
					return ExchangeBatch{}, reqs, c.recArena.usedBacking(), errInvalidExchangeFrame
				}
				item.FundingNonce = nonce
			}
		case ExchangeProbe:
			req := new(ProbeRequest)
			valid := c.decodeProbeRequestInto(req)
			if kind == exchangeWirePromiseProbe {
				var okPromise bool
				req.Promise, okPromise = c.authorityID()
				valid = valid && okPromise && req.Promise != (AuthorityID{})
			}
			if priority != ExchangePriorityForeground || !valid {
				return ExchangeBatch{}, reqs, c.recArena.usedBacking(), errInvalidExchangeFrame
			}
			item.Probe = req
		case ExchangeFetch:
			req := new(FetchRequest)
			valid := c.decodeFetchRequestInto(req)
			if priority != ExchangePriorityForeground || !valid {
				return ExchangeBatch{}, reqs, c.recArena.usedBacking(), errInvalidExchangeFrame
			}
			item.Fetch = req
		default:
			return ExchangeBatch{}, reqs, c.recArena.usedBacking(), errInvalidExchangeFrame
		}
		batch.Items[index] = item
	}
	if c.offset != len(data) {
		return ExchangeBatch{}, reqs, c.recArena.usedBacking(), errInvalidExchangeFrame
	}
	c.materialize()
	for index := range batch.Items {
		item := &batch.Items[index]
		switch item.Kind {
		case ExchangeReplicate, ExchangeStoragePrepare, ExchangeStorageCancel:
			if !item.Replicate.Valid() {
				return ExchangeBatch{}, reqs, c.recArena.usedBacking(), errInvalidExchangeFrame
			}
		case ExchangeProbe:
			if !item.Probe.Valid() {
				return ExchangeBatch{}, reqs, c.recArena.usedBacking(), errInvalidExchangeFrame
			}
		case ExchangeFetch:
			if !item.Fetch.Valid() {
				return ExchangeBatch{}, reqs, c.recArena.usedBacking(), errInvalidExchangeFrame
			}
		}
	}
	return batch, reqs, c.recArena.usedBacking(), nil
}

// EstimateExchangeBatchResultSize returns a tight encoded byte-length estimate
// for result so callers can pre-size a pooled response buffer without growth.
func EstimateExchangeBatchResultSize(result ExchangeBatchResult) int {
	return estimateExchangeBatchResultSize(result)
}

// EncodeExchangeBatchResult encodes one bounded position-correlated response.
func EncodeExchangeBatchResult(result ExchangeBatchResult) ([]byte, error) {
	return AppendExchangeBatchResult(make([]byte, 0, estimateExchangeBatchResultSize(result)), result)
}

// AppendExchangeBatchResult appends the canonical ExchangeBatchResult wire bytes
// onto dst, preserving any caller-supplied leading prefix (such as an RPC status byte).
func AppendExchangeBatchResult(dst []byte, result ExchangeBatchResult) ([]byte, error) {
	if result.Version != ExchangeVersion || len(result.Items) == 0 || len(result.Items) > MaxExchangeBatchItems {
		return nil, ch.ErrInvalidConfig
	}
	baseLen := len(dst)
	buf := appendCodecUvarint(dst, uint64(result.Version))
	buf = appendCodecUvarint(buf, uint64(len(result.Items)))
	for _, item := range result.Items {
		if item.RequestID == 0 || len(item.Probe.Entries) > maxRecoveryProbeIndexes ||
			len(item.Fetch.Proposals) > maxRecoveryReplacementProposals {
			return nil, ch.ErrInvalidConfig
		}
		for _, proposal := range item.Fetch.Proposals {
			if !validProposalRecords(proposal.Records, MaxExchangeBatchBytes) {
				return nil, ch.ErrInvalidConfig
			}
		}
		buf = appendCodecUvarint(buf, item.RequestID)
		buf = appendCodecUvarint(buf, item.Funding.Nonce)
		buf = appendCodecBool(buf, item.Funding.Prepared)
		buf = appendCodecBool(buf, item.Funding.Canceled)
		buf = appendCodecUvarint(buf, item.Funding.NeedFrom)
		buf = appendReplicateProof(buf, item.Funding.Proof)
		buf = appendReplicateResult(buf, item.Replicate)
		buf = appendProbeResult(buf, item.Probe)
		buf = appendFetchResult(buf, item.Fetch)
		if len(buf)-baseLen > MaxExchangeBatchBytes {
			return nil, ch.ErrBackpressured
		}
	}
	return buf, nil
}

// DecodeExchangeBatchResult decodes one bounded position-correlated response.
func DecodeExchangeBatchResult(data []byte) (ExchangeBatchResult, error) {
	return DecodeExchangeBatchResultInto(data, nil)
}

// DecodeExchangeBatchResultInto decodes one bounded position-correlated response
// into dst when dst has sufficient capacity, avoiding per-call slice allocation.
func DecodeExchangeBatchResultInto(data []byte, dst []ExchangeItemResult) (ExchangeBatchResult, error) {
	if len(data) == 0 || len(data) > MaxExchangeBatchBytes {
		return ExchangeBatchResult{}, errInvalidExchangeFrame
	}
	scratch := acquireExchangeDecodeScratch()
	defer releaseExchangeDecodeScratch(scratch)

	c := exchangeCursor{data: data, scratch: scratch}
	version, ok := c.uvarint()
	if !ok || version != uint64(ExchangeVersion) {
		return ExchangeBatchResult{}, errInvalidExchangeFrame
	}
	count, ok := c.count(MaxExchangeBatchItems)
	if !ok || count == 0 {
		return ExchangeBatchResult{}, errInvalidExchangeFrame
	}
	var items []ExchangeItemResult
	if cap(dst) >= count {
		items = dst[:count]
		clear(items)
	} else {
		allocCap := count
		if dst != nil && count <= MaxExchangeBatchItems {
			allocCap = nextPooledResultCap(count)
		}
		items = make([]ExchangeItemResult, count, allocCap)
	}
	result := ExchangeBatchResult{Version: ExchangeVersion, Items: items}
	hasFetchProposals := false
	for index := range result.Items {
		item := &result.Items[index]
		requestID, valid := c.uvarint()
		nonce, okNonce := c.uvarint()
		prepared, okPrepared := c.boolean()
		canceled, okCanceled := c.boolean()
		need, okNeed := c.uvarint()
		item.RequestID = requestID
		item.Funding.Nonce = nonce
		item.Funding.Prepared = prepared
		item.Funding.Canceled = canceled
		item.Funding.NeedFrom = need
		okProof := c.decodeReplicateProofInto(&item.Funding.Proof)
		if !okNonce || !okPrepared || !okCanceled || !okNeed || !okProof || prepared && canceled {
			return ExchangeBatchResult{}, errInvalidExchangeFrame
		}
		validReplicate := c.decodeReplicateResultInto(&item.Replicate)
		validProbe := c.decodeProbeResultInto(&item.Probe)
		validFetch := c.decodeFetchResultInto(&item.Fetch)
		if !valid || requestID == 0 || !validReplicate || !validProbe || !validFetch {
			return ExchangeBatchResult{}, errInvalidExchangeFrame
		}
		if len(item.Fetch.Proposals) > 0 {
			hasFetchProposals = true
		}
	}
	if c.offset != len(data) {
		return ExchangeBatchResult{}, errInvalidExchangeFrame
	}
	c.materialize()
	if hasFetchProposals {
		for i := range result.Items {
			for j := range result.Items[i].Fetch.Proposals {
				if !validProposalRecords(result.Items[i].Fetch.Proposals[j].Records, MaxExchangeBatchBytes) {
					return ExchangeBatchResult{}, errInvalidExchangeFrame
				}
			}
		}
	}
	return result, nil
}

func probeResultIsZero(r ProbeResult) bool {
	return r.Proof.ChannelKey == "" &&
		r.Proof.ChannelID == (ch.ChannelID{}) &&
		r.Proof.Leader == 0 &&
		r.Proof.Follower == 0 &&
		r.Proof.Indexes == nil &&
		r.State == (ReplicaState{}) &&
		r.Entries == nil
}

func fetchResultIsZero(r FetchResult) bool {
	return r.Proof == (FetchProof{}) &&
		r.State == (ReplicaState{}) &&
		r.Proposals == nil
}

// EstimateExchangeBatchResultCompactSize returns a tight encoded byte-length
// estimate for the compact bitmask-driven ExchangeBatchResult wire format.
func EstimateExchangeBatchResultCompactSize(result ExchangeBatchResult) int {
	return estimateExchangeBatchResultCompactSize(result)
}

// EncodeExchangeBatchResultCompact encodes one bounded position-correlated
// response using the compact bitmask wire format that omits all-zero branches.
func EncodeExchangeBatchResultCompact(result ExchangeBatchResult) ([]byte, error) {
	return AppendExchangeBatchResultCompact(make([]byte, 0, estimateExchangeBatchResultCompactSize(result)), result)
}

// AppendExchangeBatchResultCompact appends the compact ExchangeBatchResult wire
// bytes onto dst, preserving any caller-supplied leading prefix (such as an RPC
// status byte). All-zero union branches are omitted via a per-item presence
// bitmask while preserving full cryptographic proofs and nil vs empty slices.
func AppendExchangeBatchResultCompact(dst []byte, result ExchangeBatchResult) ([]byte, error) {
	if result.Version != ExchangeVersion || len(result.Items) == 0 || len(result.Items) > MaxExchangeBatchItems {
		return nil, ch.ErrInvalidConfig
	}
	baseLen := len(dst)
	buf := appendCodecUvarint(dst, uint64(result.Version))
	buf = append(buf, exchangeCompactResultFormatVersion)
	buf = appendCodecUvarint(buf, uint64(len(result.Items)))
	for i := range result.Items {
		item := &result.Items[i]
		if item.RequestID == 0 || len(item.Probe.Entries) > maxRecoveryProbeIndexes ||
			len(item.Fetch.Proposals) > maxRecoveryReplacementProposals {
			return nil, ch.ErrInvalidConfig
		}
		for _, proposal := range item.Fetch.Proposals {
			if !validProposalRecords(proposal.Records, MaxExchangeBatchBytes) {
				return nil, ch.ErrInvalidConfig
			}
		}
		var flags byte
		if item.Funding != (StorageFundingResult{}) {
			flags |= exchangeCompactFlagFunding
		}
		if item.Replicate != (ReplicateResult{}) {
			flags |= exchangeCompactFlagReplicate
		}
		if !probeResultIsZero(item.Probe) {
			flags |= exchangeCompactFlagProbe
		}
		if !fetchResultIsZero(item.Fetch) {
			flags |= exchangeCompactFlagFetch
		}
		buf = appendCodecUvarint(buf, item.RequestID)
		buf = append(buf, flags)
		if flags&exchangeCompactFlagFunding != 0 {
			buf = appendCodecUvarint(buf, item.Funding.Nonce)
			buf = appendCodecBool(buf, item.Funding.Prepared)
			buf = appendCodecBool(buf, item.Funding.Canceled)
			buf = appendCodecUvarint(buf, item.Funding.NeedFrom)
			buf = appendReplicateProof(buf, item.Funding.Proof)
		}
		if flags&exchangeCompactFlagReplicate != 0 {
			buf = appendReplicateResult(buf, item.Replicate)
		}
		if flags&exchangeCompactFlagProbe != 0 {
			buf = appendProbeResult(buf, item.Probe)
		}
		if flags&exchangeCompactFlagFetch != 0 {
			buf = appendFetchResult(buf, item.Fetch)
		}
		if len(buf)-baseLen > MaxExchangeBatchBytes {
			return nil, ch.ErrBackpressured
		}
	}
	return buf, nil
}

// DecodeExchangeBatchResultCompact decodes one bounded position-correlated
// response encoded with the compact bitmask wire format.
func DecodeExchangeBatchResultCompact(data []byte) (ExchangeBatchResult, error) {
	return DecodeExchangeBatchResultCompactInto(data, nil)
}

// DecodeExchangeBatchResultCompactInto decodes one compact bitmask-encoded
// response into dst when dst has sufficient capacity, avoiding per-call slice
// allocations on hot follower reply paths.
func DecodeExchangeBatchResultCompactInto(data []byte, dst []ExchangeItemResult) (ExchangeBatchResult, error) {
	if len(data) == 0 || len(data) > MaxExchangeBatchBytes {
		return ExchangeBatchResult{}, errInvalidExchangeFrame
	}
	scratch := acquireExchangeDecodeScratch()
	defer releaseExchangeDecodeScratch(scratch)

	c := exchangeCursor{data: data, scratch: scratch}
	version, ok := c.uvarint()
	if !ok || version != uint64(ExchangeVersion) {
		return ExchangeBatchResult{}, errInvalidExchangeFrame
	}
	format, ok := c.byte()
	if !ok || format != exchangeCompactResultFormatVersion {
		return ExchangeBatchResult{}, errInvalidExchangeFrame
	}
	count, ok := c.count(MaxExchangeBatchItems)
	if !ok || count == 0 {
		return ExchangeBatchResult{}, errInvalidExchangeFrame
	}
	var items []ExchangeItemResult
	if cap(dst) >= count {
		items = dst[:count]
		clear(items)
	} else {
		allocCap := count
		if dst != nil && count <= MaxExchangeBatchItems {
			allocCap = nextPooledResultCap(count)
		}
		items = make([]ExchangeItemResult, count, allocCap)
	}
	result := ExchangeBatchResult{Version: ExchangeVersion, Items: items}
	hasFetchProposals := false
	for index := range result.Items {
		item := &result.Items[index]
		requestID, valid := c.uvarint()
		flags, okFlags := c.byte()
		if !valid || requestID == 0 || !okFlags || flags&^exchangeCompactFlagsMask != 0 {
			return ExchangeBatchResult{}, errInvalidExchangeFrame
		}
		item.RequestID = requestID
		if flags&exchangeCompactFlagFunding != 0 {
			nonce, okNonce := c.uvarint()
			prepared, okPrepared := c.boolean()
			canceled, okCanceled := c.boolean()
			need, okNeed := c.uvarint()
			item.Funding.Nonce = nonce
			item.Funding.Prepared = prepared
			item.Funding.Canceled = canceled
			item.Funding.NeedFrom = need
			okProof := c.decodeReplicateProofInto(&item.Funding.Proof)
			if !okNonce || !okPrepared || !okCanceled || !okNeed || !okProof || (prepared && canceled) {
				return ExchangeBatchResult{}, errInvalidExchangeFrame
			}
		}
		if flags&exchangeCompactFlagReplicate != 0 {
			if !c.decodeReplicateResultInto(&item.Replicate) {
				return ExchangeBatchResult{}, errInvalidExchangeFrame
			}
		}
		if flags&exchangeCompactFlagProbe != 0 {
			if !c.decodeProbeResultInto(&item.Probe) {
				return ExchangeBatchResult{}, errInvalidExchangeFrame
			}
		}
		if flags&exchangeCompactFlagFetch != 0 {
			if !c.decodeFetchResultInto(&item.Fetch) {
				return ExchangeBatchResult{}, errInvalidExchangeFrame
			}
			if len(item.Fetch.Proposals) > 0 {
				hasFetchProposals = true
			}
		}
	}
	if c.offset != len(data) {
		return ExchangeBatchResult{}, errInvalidExchangeFrame
	}
	c.materialize()
	if hasFetchProposals {
		for i := range result.Items {
			for j := range result.Items[i].Fetch.Proposals {
				if !validProposalRecords(result.Items[i].Fetch.Proposals[j].Records, MaxExchangeBatchBytes) {
					return ExchangeBatchResult{}, errInvalidExchangeFrame
				}
			}
		}
	}
	return result, nil
}

func appendReplicateRequest(dst []byte, request ReplicateRequest) []byte {
	dst = appendChannelIdentity(dst, request.ChannelKey, request.ChannelID)
	dst = appendCodecUvarint(dst, uint64(request.Leader))
	dst = appendCodecUvarint(dst, uint64(request.Follower))
	dst = appendProposalManifest(dst, request.Manifest)
	dst = appendRecords(dst, request.Records)
	dst = appendCodecUvarint(dst, request.Committed)
	return appendCodecBool(dst, request.ServerAllocatedMessageIDs)
}

func appendProbeRequest(dst []byte, request ProbeRequest) []byte {
	dst = appendChannelIdentity(dst, request.ChannelKey, request.ChannelID)
	dst = appendCodecUvarint(dst, uint64(request.Leader))
	dst = appendCodecUvarint(dst, uint64(request.Follower))
	dst = appendCodecSliceCount(dst, len(request.Indexes), request.Indexes == nil)
	for _, index := range request.Indexes {
		dst = appendCodecUvarint(dst, index)
	}
	return dst
}

func appendAuthorityID(dst []byte, id AuthorityID) []byte {
	dst = appendCodecUvarint(dst, id.ChannelEpoch)
	dst = appendCodecUvarint(dst, id.LeaderTerm)
	return appendCodecUvarint(dst, id.FenceVersion)
}

func (c *exchangeCursor) authorityID() (AuthorityID, bool) {
	epoch, okEpoch := c.uvarint()
	term, okTerm := c.uvarint()
	fence, okFence := c.uvarint()
	return AuthorityID{ChannelEpoch: epoch, LeaderTerm: term, FenceVersion: fence}, okEpoch && okTerm && okFence
}

func appendFetchRequest(dst []byte, request FetchRequest) []byte {
	dst = appendChannelIdentity(dst, request.ChannelKey, request.ChannelID)
	dst = appendCodecUvarint(dst, uint64(request.Leader))
	dst = appendCodecUvarint(dst, uint64(request.Follower))
	dst = appendReplicaState(dst, request.Expected)
	dst = appendCodecUvarint(dst, request.From)
	dst = appendCodecUvarint(dst, request.Through)
	dst = appendEntryIdentity(dst, request.Previous)
	return appendCodecUvarint(dst, uint64(request.MaxBytes))
}

func appendReplicateResult(dst []byte, result ReplicateResult) []byte {
	dst = append(dst, byte(result.Status))
	dst = appendCodecUvarint(dst, result.LastOffset)
	dst = appendCodecUvarint(dst, result.NeedFrom)
	return appendReplicateProof(dst, result.Proof)
}

func appendProbeResult(dst []byte, result ProbeResult) []byte {
	dst = appendProbeProof(dst, result.Proof)
	dst = appendReplicaState(dst, result.State)
	dst = appendCodecSliceCount(dst, len(result.Entries), result.Entries == nil)
	for _, entry := range result.Entries {
		dst = appendCodecUvarint(dst, entry.Index)
		dst = appendCodecBool(dst, entry.Present)
		dst = appendEntryIdentity(dst, entry.Identity)
	}
	return dst
}

func appendFetchResult(dst []byte, result FetchResult) []byte {
	dst = appendFetchProof(dst, result.Proof)
	dst = appendReplicaState(dst, result.State)
	dst = appendCodecSliceCount(dst, len(result.Proposals), result.Proposals == nil)
	for _, proposal := range result.Proposals {
		dst = appendProposalManifest(dst, proposal.Manifest)
		dst = appendRecords(dst, proposal.Records)
	}
	return dst
}

func appendReplicateProof(dst []byte, proof ReplicateProof) []byte {
	dst = appendChannelIdentity(dst, proof.ChannelKey, proof.ChannelID)
	dst = appendCodecUvarint(dst, uint64(proof.Leader))
	dst = appendCodecUvarint(dst, uint64(proof.Follower))
	return appendProposalManifest(dst, proof.Manifest)
}

func appendProbeProof(dst []byte, proof ProbeProof) []byte {
	dst = appendChannelIdentity(dst, proof.ChannelKey, proof.ChannelID)
	dst = appendCodecUvarint(dst, uint64(proof.Leader))
	dst = appendCodecUvarint(dst, uint64(proof.Follower))
	dst = appendCodecSliceCount(dst, len(proof.Indexes), proof.Indexes == nil)
	for _, index := range proof.Indexes {
		dst = appendCodecUvarint(dst, index)
	}
	return dst
}

func appendFetchProof(dst []byte, proof FetchProof) []byte {
	dst = appendChannelIdentity(dst, proof.ChannelKey, proof.ChannelID)
	dst = appendCodecUvarint(dst, uint64(proof.Leader))
	dst = appendCodecUvarint(dst, uint64(proof.Follower))
	dst = appendReplicaState(dst, proof.Expected)
	dst = appendCodecUvarint(dst, proof.From)
	dst = appendCodecUvarint(dst, proof.Through)
	dst = appendEntryIdentity(dst, proof.Previous)
	return appendCodecUvarint(dst, uint64(proof.MaxBytes))
}

func appendChannelIdentity(dst []byte, key ch.ChannelKey, id ch.ChannelID) []byte {
	dst = appendCodecString(dst, string(key))
	dst = appendCodecString(dst, id.ID)
	return append(dst, id.Type)
}

func appendProposalManifest(dst []byte, manifest ch.ProposalManifest) []byte {
	if manifest.Version == 0 && manifest == (ch.ProposalManifest{}) {
		return append(dst, zeroProposalManifestWire[:]...)
	}
	dst = appendCodecUvarint(dst, uint64(manifest.Version))
	dst = appendCodecUvarint(dst, manifest.ChannelEpoch)
	dst = appendCodecUvarint(dst, manifest.LeaderTerm)
	dst = appendCodecUvarint(dst, manifest.FenceVersion)
	dst = append(dst, manifest.CommandID[:]...)
	dst = appendCodecUvarint(dst, manifest.BaseOffset)
	dst = appendCodecUvarint(dst, manifest.LastOffset)
	dst = appendCodecUvarint(dst, manifest.PreviousTerm)
	dst = appendCodecUvarint(dst, manifest.PreviousIndex)
	dst = append(dst, manifest.PreviousDigest[:]...)
	return append(dst, manifest.Digest[:]...)
}

func appendEntryIdentity(dst []byte, identity ch.EntryIdentity) []byte {
	if identity.Version == 0 && identity == (ch.EntryIdentity{}) {
		return append(dst, zeroEntryIdentityWire[:]...)
	}
	dst = appendCodecUvarint(dst, uint64(identity.Version))
	dst = appendCodecUvarint(dst, identity.ChannelEpoch)
	dst = appendCodecUvarint(dst, identity.LeaderTerm)
	dst = appendCodecUvarint(dst, identity.FenceVersion)
	dst = appendCodecUvarint(dst, identity.Index)
	dst = appendCodecUvarint(dst, identity.PreviousTerm)
	dst = appendCodecUvarint(dst, identity.PreviousIndex)
	dst = append(dst, identity.CommandID[:]...)
	dst = append(dst, identity.PreviousDigest[:]...)
	return append(dst, identity.Digest[:]...)
}

func appendReplicaState(dst []byte, state ReplicaState) []byte {
	if state.LEO == 0 && state.Committed == 0 && state == (ReplicaState{}) {
		return append(dst, zeroReplicaStateWire[:]...)
	}
	dst = appendCodecUvarint(dst, state.LEO)
	dst = appendCodecUvarint(dst, state.Committed)
	dst = appendProposalManifest(dst, state.Manifest)
	return appendEntryIdentity(dst, state.TailIdentity)
}

func appendRecords(dst []byte, records []ch.Record) []byte {
	dst = appendCodecSliceCount(dst, len(records), records == nil)
	for _, record := range records {
		dst = appendCodecUvarint(dst, record.ID)
		dst = appendCodecUvarint(dst, record.Index)
		dst = appendCodecUvarint(dst, record.Epoch)
		dst = append(dst, record.Setting)
		dst = appendCodecString(dst, record.FromUID)
		dst = appendCodecString(dst, record.ClientMsgNo)
		dst = appendCodecVarint(dst, record.ServerTimestampMS)
		dst = appendCodecBool(dst, record.SyncOnce)
		dst = appendCodecBool(dst, record.RedDot)
		dst = appendCodecUvarint(dst, uint64(record.Expire))
		dst = appendCodecBytes(dst, record.Payload)
		dst = appendCodecBytes(dst, record.PublicationMetadata)
		dst = appendCodecUvarint(dst, uint64(record.SizeBytes))
	}
	return dst
}

func appendCodecUvarint(dst []byte, value uint64) []byte {
	if value < 0x80 {
		return append(dst, byte(value))
	}
	return binary.AppendUvarint(dst, value)
}

func appendCodecVarint(dst []byte, value int64) []byte {
	ux := uint64(value) << 1
	if value < 0 {
		ux = ^ux
	}
	if ux < 0x80 {
		return append(dst, byte(ux))
	}
	return binary.AppendVarint(dst, value)
}

func appendCodecBool(dst []byte, value bool) []byte {
	if value {
		return append(dst, 1)
	}
	return append(dst, 0)
}

func appendCodecString(dst []byte, value string) []byte {
	dst = appendCodecUvarint(dst, uint64(len(value)))
	return append(dst, value...)
}

func appendCodecBytes(dst []byte, value []byte) []byte {
	dst = appendCodecUvarint(dst, uint64(len(value)))
	return append(dst, value...)
}

func appendCodecSliceCount(dst []byte, count int, isNil bool) []byte {
	if isNil {
		return appendCodecUvarint(dst, 0)
	}
	return appendCodecUvarint(dst, uint64(count)+1)
}

type exchangeCursor struct {
	data           []byte
	offset         int
	scratch        *exchangeDecodeScratch
	recArena       recordSlabArena
	totalStrBytes  int
	totalRawBytes  int
	borrowRawBytes bool
}

func (c *exchangeCursor) uvarint() (uint64, bool) {
	if c.offset >= len(c.data) {
		return 0, false
	}
	if b := c.data[c.offset]; b < 0x80 {
		c.offset++
		return uint64(b), true
	}
	value, size := binary.Uvarint(c.data[c.offset:])
	if size <= 0 {
		return 0, false
	}
	c.offset += size
	return value, true
}

func (c *exchangeCursor) varint() (int64, bool) {
	if c.offset >= len(c.data) {
		return 0, false
	}
	if b := c.data[c.offset]; b < 0x80 {
		c.offset++
		ux := uint64(b)
		x := int64(ux >> 1)
		if ux&1 != 0 {
			x = ^x
		}
		return x, true
	}
	value, size := binary.Varint(c.data[c.offset:])
	if size <= 0 {
		return 0, false
	}
	c.offset += size
	return value, true
}

func (c *exchangeCursor) count(maximum int) (int, bool) {
	value, ok := c.uvarint()
	if !ok || value > uint64(maximum) || value > uint64(math.MaxInt) {
		return 0, false
	}
	return int(value), true
}

func (c *exchangeCursor) sliceCount(maximum int) (count int, isNil bool, ok bool) {
	value, valid := c.uvarint()
	if !valid {
		return 0, false, false
	}
	if value == 0 {
		return 0, true, true
	}
	value--
	if value > uint64(maximum) || value > uint64(math.MaxInt) {
		return 0, false, false
	}
	return int(value), false, true
}

func (c *exchangeCursor) byte() (byte, bool) {
	if c.offset >= len(c.data) {
		return 0, false
	}
	value := c.data[c.offset]
	c.offset++
	return value, true
}

func (c *exchangeCursor) boolean() (bool, bool) {
	value, ok := c.byte()
	return value == 1, ok && value <= 1
}

func (c *exchangeCursor) bytesBoundedInto(maxBytes int, dst *[]byte) bool {
	count, ok := c.count(maxBytes)
	if !ok || count > len(c.data)-c.offset {
		return false
	}
	if count == 0 {
		*dst = nil
		return true
	}
	start := c.offset
	end := start + count
	c.offset = end
	c.scratch.bytesPatches = append(c.scratch.bytesPatches, codecBytesPatch{dst: dst, start: start, end: end})
	c.totalRawBytes += count
	return true
}

func (c *exchangeCursor) stringInto(dst *string) bool {
	count, ok := c.count(MaxExchangeBatchBytes)
	if !ok || count > len(c.data)-c.offset {
		return false
	}
	if count == 0 {
		*dst = ""
		return true
	}
	start := c.offset
	end := start + count
	c.offset = end
	c.scratch.strPatches = append(c.scratch.strPatches, codecStringPatch{dst: dst, start: start, end: end})
	c.totalStrBytes += count
	return true
}

func (c *exchangeCursor) channelKeyInto(dst *ch.ChannelKey) bool {
	count, ok := c.count(MaxExchangeBatchBytes)
	if !ok || count > len(c.data)-c.offset {
		return false
	}
	if count == 0 {
		*dst = ""
		return true
	}
	start := c.offset
	end := start + count
	c.offset = end
	c.scratch.strPatches = append(c.scratch.strPatches, codecStringPatch{dstKey: dst, start: start, end: end})
	c.totalStrBytes += count
	return true
}

// materialize packs all deferred decoded strings into one pure-Go string
// allocation (deduplicating adjacent suffixes such as ChannelID.ID inside
// ChannelKey) and all deferred byte slices into one capacity-isolated byte slab.
func (c *exchangeCursor) materialize() {
	if patches := c.scratch.strPatches; len(patches) > 0 {
		if len(patches) == 1 {
			p := patches[0]
			assignDecodedString(p, string(c.data[p.start:p.end]))
		} else if len(patches) == 2 && bytes.HasSuffix(c.data[patches[0].start:patches[0].end], c.data[patches[1].start:patches[1].end]) {
			s := string(c.data[patches[0].start:patches[0].end])
			assignDecodedString(patches[0], s)
			n1 := patches[1].end - patches[1].start
			assignDecodedString(patches[1], s[len(s)-n1:])
		} else {
			var stackOffsets [32]int
			var offsets []int
			if len(patches) <= len(stackOffsets) {
				offsets = stackOffsets[:len(patches)]
			} else {
				if cap(c.scratch.strOffsets) < len(patches) {
					c.scratch.strOffsets = make([]int, len(patches))
				}
				offsets = c.scratch.strOffsets[:len(patches)]
			}
			// Pass 1: compute deduplicated byte length and packed offsets.
			// Adjacent suffix matches (e.g. ChannelKey followed by ChannelID.ID)
			// share the suffix inside the same packed string without extra bytes.
			dedupBytes := 0
			prevStart, prevEnd, prevPos := 0, 0, 0
			hasPrev := false
			for i, p := range patches {
				raw := c.data[p.start:p.end]
				if hasPrev && bytes.HasSuffix(c.data[prevStart:prevEnd], raw) {
					offsets[i] = prevPos + (prevEnd - prevStart) - len(raw)
					continue
				}
				offsets[i] = dedupBytes
				prevStart, prevEnd, prevPos = p.start, p.end, dedupBytes
				hasPrev = true
				dedupBytes += len(raw)
			}
			var sb strings.Builder
			sb.Grow(dedupBytes)
			written := 0
			for i, p := range patches {
				if offsets[i] == written {
					sb.Write(c.data[p.start:p.end])
					written += p.end - p.start
				}
			}
			packed := sb.String()
			for i, p := range patches {
				off := offsets[i]
				n := p.end - p.start
				assignDecodedString(p, packed[off:off+n])
			}
		}
	}
	if patches := c.scratch.bytesPatches; len(patches) > 0 {
		if c.borrowRawBytes {
			for _, p := range patches {
				*p.dst = c.data[p.start:p.end:p.end]
			}
		} else {
			buf := make([]byte, c.totalRawBytes)
			pos := 0
			for _, p := range patches {
				n := p.end - p.start
				copy(buf[pos:pos+n], c.data[p.start:p.end])
				*p.dst = buf[pos : pos+n : pos+n]
				pos += n
			}
		}
	}
}

func assignDecodedString(p codecStringPatch, s string) {
	if p.dst != nil {
		*p.dst = s
	} else {
		*p.dstKey = ch.ChannelKey(s)
	}
}

func (c *exchangeCursor) fixed32() ([32]byte, bool) {
	var value [32]byte
	if len(c.data)-c.offset < len(value) {
		return value, false
	}
	copy(value[:], c.data[c.offset:c.offset+len(value)])
	c.offset += len(value)
	return value, true
}

const (
	exchangeChannelKeyInternSlots    = 16384
	exchangeChannelKeyInternWays     = 4
	exchangeChannelKeyInternMaxBytes = 128

	exchangeFromUIDInternSlots    = 16384
	exchangeFromUIDInternWays     = 4
	exchangeFromUIDInternMaxBytes = 96
)

// exchangeChannelKeyInternTable is a bounded, lock-free, 4-way set-associative
// cache of immutable ChannelKey strings decoded from quorum exchange
// requests/replies. exchangeChannelKeySeen provides 4-slot 2-hit admission per
// set so interleaved warm channels admit without last-hash ping-pong while
// one-shot cold keys still never allocate pointer boxes or evict hot channels.
var (
	exchangeChannelKeyInternTable  [exchangeChannelKeyInternSlots][exchangeChannelKeyInternWays]atomic.Pointer[ch.ChannelKey]
	exchangeChannelKeySeen         [exchangeChannelKeyInternSlots][exchangeChannelKeyInternWays]atomic.Uint64
	exchangeChannelKeyVictimCursor [exchangeChannelKeyInternSlots]atomic.Uint32

	exchangeFromUIDInternTable  [exchangeFromUIDInternSlots][exchangeFromUIDInternWays]atomic.Pointer[string]
	exchangeFromUIDSeen         [exchangeFromUIDInternSlots][exchangeFromUIDInternWays]atomic.Uint64
	exchangeFromUIDVictimCursor [exchangeFromUIDInternSlots]atomic.Uint32
)

func exchangeChannelKeyHash(raw []byte) uint64 {
	var h uint64 = 14695981039346656037
	for _, b := range raw {
		h ^= uint64(b)
		h *= 1099511628211
	}
	// Murmur3 64-bit finalizer avalanches sequential ASCII channel suffixes across sets.
	h ^= h >> 33
	h *= 0xff51afd7ed558ccd
	h ^= h >> 33
	if h == 0 {
		h = 1
	}
	return h
}

func internExchangeChannelKey(raw []byte) (ch.ChannelKey, bool) {
	if len(raw) == 0 || len(raw) > exchangeChannelKeyInternMaxBytes {
		return "", false
	}
	h := exchangeChannelKeyHash(raw)
	idx := h & (exchangeChannelKeyInternSlots - 1)
	set := &exchangeChannelKeyInternTable[idx]
	emptyWay := -1
	for way := 0; way < exchangeChannelKeyInternWays; way++ {
		if p := set[way].Load(); p != nil {
			if bytesEqualString(raw, string(*p)) {
				return *p, true
			}
		} else if emptyWay < 0 {
			emptyWay = way
		}
	}
	seenSet := &exchangeChannelKeySeen[idx]
	seenHit := false
	emptySeen := -1
	for way := 0; way < exchangeChannelKeyInternWays; way++ {
		v := seenSet[way].Load()
		if v == h {
			seenHit = true
			break
		}
		if v == 0 && emptySeen < 0 {
			emptySeen = way
		}
	}
	if !seenHit {
		slot := emptySeen
		if slot < 0 {
			slot = int(exchangeChannelKeyVictimCursor[idx].Add(1)-1) & (exchangeChannelKeyInternWays - 1)
		}
		seenSet[slot].Store(h)
		return ch.ChannelKey(raw), true
	}
	k := ch.ChannelKey(raw)
	way := emptyWay
	if way < 0 {
		way = int(exchangeChannelKeyVictimCursor[idx].Add(1)-1) & (exchangeChannelKeyInternWays - 1)
	}
	set[way].Store(&k)
	return k, true
}

func internExchangeFromUID(raw []byte) (string, bool) {
	if len(raw) == 0 || len(raw) > exchangeFromUIDInternMaxBytes {
		return "", false
	}
	h := exchangeChannelKeyHash(raw)
	idx := h & (exchangeFromUIDInternSlots - 1)
	set := &exchangeFromUIDInternTable[idx]
	emptyWay := -1
	for way := 0; way < exchangeFromUIDInternWays; way++ {
		if p := set[way].Load(); p != nil {
			if bytesEqualString(raw, *p) {
				return *p, true
			}
		} else if emptyWay < 0 {
			emptyWay = way
		}
	}
	seenSet := &exchangeFromUIDSeen[idx]
	seenHit := false
	emptySeen := -1
	for way := 0; way < exchangeFromUIDInternWays; way++ {
		v := seenSet[way].Load()
		if v == h {
			seenHit = true
			break
		}
		if v == 0 && emptySeen < 0 {
			emptySeen = way
		}
	}
	if !seenHit {
		slot := emptySeen
		if slot < 0 {
			slot = int(exchangeFromUIDVictimCursor[idx].Add(1)-1) & (exchangeFromUIDInternWays - 1)
		}
		seenSet[slot].Store(h)
		return "", false
	}
	s := string(raw)
	way := emptyWay
	if way < 0 {
		way = int(exchangeFromUIDVictimCursor[idx].Add(1)-1) & (exchangeFromUIDInternWays - 1)
	}
	set[way].Store(&s)
	return s, true
}

func (c *exchangeCursor) fromUIDInto(dst *string) bool {
	count, ok := c.count(MaxExchangeBatchBytes)
	if !ok || count > len(c.data)-c.offset {
		return false
	}
	if count == 0 {
		*dst = ""
		return true
	}
	start := c.offset
	end := start + count
	c.offset = end
	if s, ok := internExchangeFromUID(c.data[start:end]); ok {
		*dst = s
		return true
	}
	c.scratch.strPatches = append(c.scratch.strPatches, codecStringPatch{dst: dst, start: start, end: end})
	c.totalStrBytes += count
	return true
}

func bytesEqualString(b []byte, s string) bool {
	if len(b) != len(s) {
		return false
	}
	for i := range b {
		if b[i] != s[i] {
			return false
		}
	}
	return true
}

func (c *exchangeCursor) decodeChannelIdentityInto(key *ch.ChannelKey, id *ch.ChannelID) bool {
	keyStart, keyEnd, okKey := c.bytesViewSpan()
	idStart, idEnd, okID := c.bytesViewSpan()
	typeValue, okType := c.byte()
	if !okKey || !okID || !okType {
		return false
	}
	id.Type = typeValue
	rawKey := c.data[keyStart:keyEnd]
	rawID := c.data[idStart:idEnd]
	if len(rawKey) == 0 {
		*key = ""
	} else if interned, ok := internExchangeChannelKey(rawKey); ok {
		*key = interned
		if len(rawID) == 0 {
			id.ID = ""
		} else if len(rawID) <= len(interned) && bytesEqualString(rawID, string(interned[len(interned)-len(rawID):])) {
			id.ID = string(interned[len(interned)-len(rawID):])
		} else {
			c.scratch.strPatches = append(c.scratch.strPatches, codecStringPatch{dst: &id.ID, start: idStart, end: idEnd})
			c.totalStrBytes += len(rawID)
		}
		return true
	} else {
		c.scratch.strPatches = append(c.scratch.strPatches, codecStringPatch{dstKey: key, start: keyStart, end: keyEnd})
		c.totalStrBytes += len(rawKey)
	}
	if len(rawID) == 0 {
		id.ID = ""
	} else {
		c.scratch.strPatches = append(c.scratch.strPatches, codecStringPatch{dst: &id.ID, start: idStart, end: idEnd})
		c.totalStrBytes += len(rawID)
	}
	return true
}

func (c *exchangeCursor) bytesViewSpan() (int, int, bool) {
	count, ok := c.count(MaxExchangeBatchBytes)
	if !ok || count > len(c.data)-c.offset {
		return 0, 0, false
	}
	start := c.offset
	end := start + count
	c.offset = end
	return start, end, true
}

func (c *exchangeCursor) decodeReplicateRequestInto(req *ReplicateRequest) bool {
	ok := c.decodeChannelIdentityInto(&req.ChannelKey, &req.ChannelID)
	leader, okLeader := c.uvarint()
	follower, okFollower := c.uvarint()
	manifest, okManifest := c.proposalManifest()
	records, okRecords := c.decodeRecords()
	committed, okCommitted := c.uvarint()
	serverAllocatedMessageIDs, okServerAllocated := c.boolean()
	req.Leader = ch.NodeID(leader)
	req.Follower = ch.NodeID(follower)
	req.Manifest = manifest
	req.Records = records
	req.Committed = committed
	req.ServerAllocatedMessageIDs = serverAllocatedMessageIDs
	return ok && okLeader && okFollower && okManifest && okRecords && okCommitted && okServerAllocated
}

func (c *exchangeCursor) decodeProbeRequestInto(req *ProbeRequest) bool {
	ok := c.decodeChannelIdentityInto(&req.ChannelKey, &req.ChannelID)
	leader, okLeader := c.uvarint()
	follower, okFollower := c.uvarint()
	count, nilIndexes, okCount := c.sliceCount(maxRecoveryProbeIndexes)
	var indexes []uint64
	if !nilIndexes {
		indexes = make([]uint64, count)
	}
	for index := range indexes {
		var valid bool
		indexes[index], valid = c.uvarint()
		okCount = okCount && valid
	}
	req.Leader = ch.NodeID(leader)
	req.Follower = ch.NodeID(follower)
	req.Indexes = indexes
	return ok && okLeader && okFollower && okCount
}

func (c *exchangeCursor) decodeFetchRequestInto(req *FetchRequest) bool {
	ok := c.decodeChannelIdentityInto(&req.ChannelKey, &req.ChannelID)
	leader, okLeader := c.uvarint()
	follower, okFollower := c.uvarint()
	expected, okExpected := c.replicaState()
	from, okFrom := c.uvarint()
	through, okThrough := c.uvarint()
	previous, okPrevious := c.entryIdentity()
	maxBytes, okMaxBytes := c.uvarint()
	req.Leader = ch.NodeID(leader)
	req.Follower = ch.NodeID(follower)
	req.Expected = expected
	req.From = from
	req.Through = through
	req.Previous = previous
	req.MaxBytes = int(maxBytes)
	return ok && okLeader && okFollower && okExpected && okFrom && okThrough && okPrevious && okMaxBytes && maxBytes <= math.MaxInt
}

func (c *exchangeCursor) decodeReplicateResultInto(res *ReplicateResult) bool {
	status, okStatus := c.byte()
	last, okLast := c.uvarint()
	needFrom, okNeed := c.uvarint()
	res.Status = ReplicateStatus(status)
	res.LastOffset = last
	res.NeedFrom = needFrom
	okProof := c.decodeReplicateProofInto(&res.Proof)
	return okStatus && okLast && okNeed && okProof
}

func (c *exchangeCursor) decodeProbeResultInto(res *ProbeResult) bool {
	okProof := c.decodeProbeProofInto(&res.Proof)
	state, okState := c.replicaState()
	count, nilEntries, okCount := c.sliceCount(maxRecoveryProbeIndexes)
	var entries []EntryProbe
	if !nilEntries {
		entries = make([]EntryProbe, count)
	}
	for index := range entries {
		entryIndex, okIndex := c.uvarint()
		present, okPresent := c.boolean()
		identity, okIdentity := c.entryIdentity()
		entries[index] = EntryProbe{Index: entryIndex, Present: present, Identity: identity}
		okCount = okCount && okIndex && okPresent && okIdentity
	}
	res.State = state
	res.Entries = entries
	return okProof && okState && okCount
}

func (c *exchangeCursor) decodeFetchResultInto(res *FetchResult) bool {
	okProof := c.decodeFetchProofInto(&res.Proof)
	state, okState := c.replicaState()
	count, nilProposals, okCount := c.sliceCount(maxRecoveryReplacementProposals)
	var proposals []RecoveryProposal
	if !nilProposals {
		proposals = make([]RecoveryProposal, count)
	}
	for index := range proposals {
		manifest, okManifest := c.proposalManifest()
		records, okRecords := c.decodeRecords()
		proposals[index] = RecoveryProposal{Manifest: manifest, Records: records}
		okCount = okCount && okManifest && okRecords
	}
	res.State = state
	res.Proposals = proposals
	return okProof && okState && okCount
}

func (c *exchangeCursor) decodeReplicateProofInto(proof *ReplicateProof) bool {
	ok := c.decodeChannelIdentityInto(&proof.ChannelKey, &proof.ChannelID)
	leader, okLeader := c.uvarint()
	follower, okFollower := c.uvarint()
	manifest, okManifest := c.proposalManifest()
	proof.Leader = ch.NodeID(leader)
	proof.Follower = ch.NodeID(follower)
	proof.Manifest = manifest
	return ok && okLeader && okFollower && okManifest
}

func (c *exchangeCursor) decodeProbeProofInto(proof *ProbeProof) bool {
	ok := c.decodeChannelIdentityInto(&proof.ChannelKey, &proof.ChannelID)
	leader, okLeader := c.uvarint()
	follower, okFollower := c.uvarint()
	count, nilIndexes, okCount := c.sliceCount(maxRecoveryProbeIndexes)
	var indexes []uint64
	if !nilIndexes {
		indexes = make([]uint64, count)
	}
	for index := range indexes {
		var valid bool
		indexes[index], valid = c.uvarint()
		okCount = okCount && valid
	}
	proof.Leader = ch.NodeID(leader)
	proof.Follower = ch.NodeID(follower)
	proof.Indexes = indexes
	return ok && okLeader && okFollower && okCount
}

func (c *exchangeCursor) decodeFetchProofInto(proof *FetchProof) bool {
	ok := c.decodeChannelIdentityInto(&proof.ChannelKey, &proof.ChannelID)
	leader, okLeader := c.uvarint()
	follower, okFollower := c.uvarint()
	expected, okExpected := c.replicaState()
	from, okFrom := c.uvarint()
	through, okThrough := c.uvarint()
	previous, okPrevious := c.entryIdentity()
	maxBytes, okMaxBytes := c.uvarint()
	proof.Leader = ch.NodeID(leader)
	proof.Follower = ch.NodeID(follower)
	proof.Expected = expected
	proof.From = from
	proof.Through = through
	proof.Previous = previous
	proof.MaxBytes = int(maxBytes)
	return ok && okLeader && okFollower && okExpected && okFrom && okThrough && okPrevious && okMaxBytes && maxBytes <= math.MaxInt
}

func (c *exchangeCursor) proposalManifest() (ch.ProposalManifest, bool) {
	if len(c.data)-c.offset >= len(zeroProposalManifestWire) && c.data[c.offset] == 0 && bytes.Equal(c.data[c.offset:c.offset+len(zeroProposalManifestWire)], zeroProposalManifestWire[:]) {
		c.offset += len(zeroProposalManifestWire)
		return ch.ProposalManifest{}, true
	}
	version, okVersion := c.uvarint()
	epoch, okEpoch := c.uvarint()
	term, okTerm := c.uvarint()
	fence, okFence := c.uvarint()
	command, okCommand := c.fixed32()
	base, okBase := c.uvarint()
	last, okLast := c.uvarint()
	previousTerm, okPreviousTerm := c.uvarint()
	previousIndex, okPreviousIndex := c.uvarint()
	previousDigest, okPreviousDigest := c.fixed32()
	digest, okDigest := c.fixed32()
	return ch.ProposalManifest{
			Version: uint16(version), ChannelEpoch: epoch, LeaderTerm: term, FenceVersion: fence, CommandID: command,
			BaseOffset: base, LastOffset: last, PreviousTerm: previousTerm, PreviousIndex: previousIndex,
			PreviousDigest: previousDigest, Digest: digest,
		}, okVersion && version <= math.MaxUint16 && okEpoch && okTerm && okFence && okCommand && okBase && okLast &&
			okPreviousTerm && okPreviousIndex && okPreviousDigest && okDigest
}

func (c *exchangeCursor) entryIdentity() (ch.EntryIdentity, bool) {
	if len(c.data)-c.offset >= len(zeroEntryIdentityWire) && c.data[c.offset] == 0 && bytes.Equal(c.data[c.offset:c.offset+len(zeroEntryIdentityWire)], zeroEntryIdentityWire[:]) {
		c.offset += len(zeroEntryIdentityWire)
		return ch.EntryIdentity{}, true
	}
	version, okVersion := c.uvarint()
	epoch, okEpoch := c.uvarint()
	term, okTerm := c.uvarint()
	fence, okFence := c.uvarint()
	index, okIndex := c.uvarint()
	previousTerm, okPreviousTerm := c.uvarint()
	previousIndex, okPreviousIndex := c.uvarint()
	command, okCommand := c.fixed32()
	previousDigest, okPreviousDigest := c.fixed32()
	digest, okDigest := c.fixed32()
	return ch.EntryIdentity{
			Version: uint16(version), ChannelEpoch: epoch, LeaderTerm: term, FenceVersion: fence, Index: index,
			PreviousTerm: previousTerm, PreviousIndex: previousIndex, CommandID: command,
			PreviousDigest: previousDigest, Digest: digest,
		}, okVersion && version <= math.MaxUint16 && okEpoch && okTerm && okFence && okIndex && okPreviousTerm &&
			okPreviousIndex && okCommand && okPreviousDigest && okDigest
}

func (c *exchangeCursor) replicaState() (ReplicaState, bool) {
	if len(c.data)-c.offset >= len(zeroReplicaStateWire) && c.data[c.offset] == 0 && bytes.Equal(c.data[c.offset:c.offset+len(zeroReplicaStateWire)], zeroReplicaStateWire[:]) {
		c.offset += len(zeroReplicaStateWire)
		return ReplicaState{}, true
	}
	leo, okLEO := c.uvarint()
	committed, okCommitted := c.uvarint()
	manifest, okManifest := c.proposalManifest()
	tail, okTail := c.entryIdentity()
	return ReplicaState{LEO: leo, Committed: committed, Manifest: manifest, TailIdentity: tail},
		okLEO && okCommitted && okManifest && okTail
}

func (c *exchangeCursor) decodeRecords() ([]ch.Record, bool) {
	count, nilRecords, okCount := c.sliceCount(maxRecoveryProbeIndexes)
	if !okCount {
		return nil, false
	}
	if nilRecords {
		return nil, true
	}
	records := c.recArena.alloc(count)
	for index := range records {
		rec := &records[index]
		id, okID := c.uvarint()
		recordIndex, okIndex := c.uvarint()
		epoch, okEpoch := c.uvarint()
		setting, okSetting := c.byte()
		okFrom := c.fromUIDInto(&rec.FromUID)
		okClient := c.stringInto(&rec.ClientMsgNo)
		timestamp, okTimestamp := c.varint()
		syncOnce, okSync := c.boolean()
		redDot, okRedDot := c.boolean()
		expire, okExpire := c.uvarint()
		if expire > math.MaxUint32 {
			okExpire = false
		}
		okPayload := c.bytesBoundedInto(MaxExchangeBatchBytes, &rec.Payload)
		okMetadata := c.bytesBoundedInto(publication.MaxEncodedBytes, &rec.PublicationMetadata)
		sizeBytes, okSize := c.uvarint()
		if sizeBytes > math.MaxInt {
			okSize = false
		}
		rec.ID = id
		rec.Index = recordIndex
		rec.Epoch = epoch
		rec.Setting = setting
		rec.ServerTimestampMS = timestamp
		rec.SyncOnce = syncOnce
		rec.RedDot = redDot
		rec.Expire = uint32(expire)
		rec.SizeBytes = int(sizeBytes)
		okCount = okCount && okID && okIndex && okEpoch && okSetting && okFrom && okClient && okTimestamp && okSync && okRedDot && okExpire && okPayload && okMetadata && okSize
	}
	return records, okCount
}

const (
	encodedManifestEstimateBytes = 108
	encodedEntryEstimateBytes    = 106
)

func estimateRecordsSize(records []ch.Record) int {
	size := 4
	for i := range records {
		r := &records[i]
		size += 56 + len(r.FromUID) + len(r.ClientMsgNo) + len(r.Payload) + len(r.PublicationMetadata)
	}
	return size
}

func estimateExchangeBatchSize(batch ExchangeBatch) int {
	size := 16
	for i := range batch.Items {
		item := &batch.Items[i]
		size += 16
		switch item.Kind {
		case ExchangeReplicate, ExchangeStoragePrepare, ExchangeStorageCancel:
			if item.Replicate != nil {
				r := item.Replicate
				size += 48 + len(r.ChannelKey) + len(r.ChannelID.ID) + encodedManifestEstimateBytes + estimateRecordsSize(r.Records)
				if r.Writer != (AuthorityID{}) {
					size += 30
				}
			}
		case ExchangeProbe:
			if item.Probe != nil {
				p := item.Probe
				size += 48 + len(p.ChannelKey) + len(p.ChannelID.ID) + len(p.Indexes)*10
				if p.Promise != (AuthorityID{}) {
					size += 30
				}
			}
		case ExchangeFetch:
			if item.Fetch != nil {
				f := item.Fetch
				size += 64 + len(f.ChannelKey) + len(f.ChannelID.ID) + encodedManifestEstimateBytes + 2*encodedEntryEstimateBytes
			}
		}
		if size >= MaxExchangeBatchBytes {
			return MaxExchangeBatchBytes
		}
	}
	return size
}

func estimateExchangeBatchResultSize(result ExchangeBatchResult) int {
	size := 16
	for i := range result.Items {
		item := &result.Items[i]
		// Funding + ReplicateResult + ProbeResult + FetchResult fixed headers & manifests/states.
		size += 48 +
			len(item.Funding.Proof.ChannelKey) + len(item.Funding.Proof.ChannelID.ID) + encodedManifestEstimateBytes +
			len(item.Replicate.Proof.ChannelKey) + len(item.Replicate.Proof.ChannelID.ID) + encodedManifestEstimateBytes +
			len(item.Probe.Proof.ChannelKey) + len(item.Probe.Proof.ChannelID.ID) + len(item.Probe.Proof.Indexes)*10 +
			encodedManifestEstimateBytes + encodedEntryEstimateBytes + len(item.Probe.Entries)*(encodedEntryEstimateBytes+12) +
			len(item.Fetch.Proof.ChannelKey) + len(item.Fetch.Proof.ChannelID.ID) +
			2*encodedManifestEstimateBytes + 3*encodedEntryEstimateBytes
		for j := range item.Fetch.Proposals {
			size += encodedManifestEstimateBytes + estimateRecordsSize(item.Fetch.Proposals[j].Records)
		}
		if size >= MaxExchangeBatchBytes {
			return MaxExchangeBatchBytes
		}
	}
	return size
}

func estimateExchangeBatchResultCompactSize(result ExchangeBatchResult) int {
	size := 16
	for i := range result.Items {
		item := &result.Items[i]
		size += 12
		if item.Funding != (StorageFundingResult{}) {
			size += 32 + len(item.Funding.Proof.ChannelKey) + len(item.Funding.Proof.ChannelID.ID) + encodedManifestEstimateBytes
		}
		if item.Replicate != (ReplicateResult{}) {
			size += 32 + len(item.Replicate.Proof.ChannelKey) + len(item.Replicate.Proof.ChannelID.ID) + encodedManifestEstimateBytes
		}
		if !probeResultIsZero(item.Probe) {
			size += 32 + len(item.Probe.Proof.ChannelKey) + len(item.Probe.Proof.ChannelID.ID) + len(item.Probe.Proof.Indexes)*10 +
				encodedManifestEstimateBytes + encodedEntryEstimateBytes + len(item.Probe.Entries)*(encodedEntryEstimateBytes+12)
		}
		if !fetchResultIsZero(item.Fetch) {
			size += 48 + len(item.Fetch.Proof.ChannelKey) + len(item.Fetch.Proof.ChannelID.ID) +
				2*encodedManifestEstimateBytes + 3*encodedEntryEstimateBytes
			for j := range item.Fetch.Proposals {
				size += encodedManifestEstimateBytes + estimateRecordsSize(item.Fetch.Proposals[j].Records)
			}
		}
		if size >= MaxExchangeBatchBytes {
			return MaxExchangeBatchBytes
		}
	}
	return size
}
