package replication

import (
	"encoding/binary"
	"errors"
	"math"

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

var errInvalidExchangeFrame = errors.New("channel replication: invalid exchange frame")

// EstimateExchangeBatchSize returns a tight initial byte capacity estimate for
// encoding batch without extra wire reallocations.
func EstimateExchangeBatchSize(batch ExchangeBatch) int {
	return estimateExchangeBatchSize(batch)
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
	if len(data) == 0 || len(data) > MaxExchangeBatchBytes {
		return ExchangeBatch{}, reqsDst, errInvalidExchangeFrame
	}
	c := exchangeCursor{data: data}
	version, ok := c.uvarint()
	if !ok || version != uint64(ExchangeVersion) {
		return ExchangeBatch{}, reqsDst, errInvalidExchangeFrame
	}
	priorityByte, ok := c.byte()
	priority := ExchangePriority(priorityByte)
	if !ok || !priority.Valid() {
		return ExchangeBatch{}, reqsDst, errInvalidExchangeFrame
	}
	count, ok := c.count(MaxExchangeBatchItems)
	if !ok || count == 0 {
		return ExchangeBatch{}, reqsDst, errInvalidExchangeFrame
	}
	var items []ExchangeItem
	if cap(itemsDst) >= count {
		items = itemsDst[:count]
		clear(items)
	} else {
		items = make([]ExchangeItem, count)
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
			return ExchangeBatch{}, reqs, errInvalidExchangeFrame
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
			request, valid := c.replicateRequest()
			if kind == exchangeWireFencedReplicate {
				var okWriter bool
				request.Writer, okWriter = c.authorityID()
				valid = valid && okWriter && request.Writer != (AuthorityID{})
			}
			if !valid || !request.Valid() {
				return ExchangeBatch{}, reqs, errInvalidExchangeFrame
			}
			if reqs == nil {
				reqs = make([]ReplicateRequest, 0, count)
			}
			reqs = append(reqs, request)
			item.Replicate = &reqs[len(reqs)-1]
			if item.Kind != ExchangeReplicate {
				nonce, ok := c.uvarint()
				if priority != ExchangePriorityForeground || !ok || nonce == 0 {
					return ExchangeBatch{}, reqs, errInvalidExchangeFrame
				}
				item.FundingNonce = nonce
			}
		case ExchangeProbe:
			request, valid := c.probeRequest()
			if kind == exchangeWirePromiseProbe {
				var okPromise bool
				request.Promise, okPromise = c.authorityID()
				valid = valid && okPromise && request.Promise != (AuthorityID{})
			}
			if priority != ExchangePriorityForeground || !valid || !request.Valid() {
				return ExchangeBatch{}, reqs, errInvalidExchangeFrame
			}
			item.Probe = &request
		case ExchangeFetch:
			request, valid := c.fetchRequest()
			if priority != ExchangePriorityForeground || !valid || !request.Valid() {
				return ExchangeBatch{}, reqs, errInvalidExchangeFrame
			}
			item.Fetch = &request
		default:
			return ExchangeBatch{}, reqs, errInvalidExchangeFrame
		}
		batch.Items[index] = item
	}
	if c.offset != len(data) {
		return ExchangeBatch{}, reqs, errInvalidExchangeFrame
	}
	return batch, reqs, nil
}

// EncodeExchangeBatchResult encodes one bounded position-correlated response.
func EncodeExchangeBatchResult(result ExchangeBatchResult) ([]byte, error) {
	if result.Version != ExchangeVersion || len(result.Items) == 0 || len(result.Items) > MaxExchangeBatchItems {
		return nil, ch.ErrInvalidConfig
	}
	buf := make([]byte, 0, estimateExchangeBatchResultSize(result))
	buf = appendCodecUvarint(buf, uint64(result.Version))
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
		if len(buf) > MaxExchangeBatchBytes {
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
	c := exchangeCursor{data: data}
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
		items = make([]ExchangeItemResult, count)
	}
	result := ExchangeBatchResult{Version: ExchangeVersion, Items: items}
	for index := range result.Items {
		requestID, valid := c.uvarint()
		nonce, okNonce := c.uvarint()
		prepared, okPrepared := c.boolean()
		canceled, okCanceled := c.boolean()
		need, okNeed := c.uvarint()
		proof, okProof := c.replicateProof()
		funding := StorageFundingResult{Nonce: nonce, Prepared: prepared, Canceled: canceled, NeedFrom: need, Proof: proof}
		if !okNonce || !okPrepared || !okCanceled || !okNeed || !okProof || prepared && canceled {
			return ExchangeBatchResult{}, errInvalidExchangeFrame
		}
		replicate, validReplicate := c.replicateResult()
		probe, validProbe := c.probeResult()
		fetch, validFetch := c.fetchResult()
		if !valid || requestID == 0 || !validReplicate || !validProbe || !validFetch {
			return ExchangeBatchResult{}, errInvalidExchangeFrame
		}
		result.Items[index] = ExchangeItemResult{RequestID: requestID, Funding: funding, Replicate: replicate, Probe: probe, Fetch: fetch}
	}
	if c.offset != len(data) {
		return ExchangeBatchResult{}, errInvalidExchangeFrame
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
		dst = binary.AppendVarint(dst, record.ServerTimestampMS)
		dst = appendCodecBool(dst, record.SyncOnce)
		dst = appendCodecBool(dst, record.RedDot)
		dst = appendCodecUvarint(dst, uint64(record.Expire))
		dst = appendCodecBytes(dst, record.Payload)
		dst = appendCodecBytes(dst, record.PublicationMetadata)
		dst = appendCodecUvarint(dst, uint64(record.SizeBytes))
	}
	return dst
}

func appendCodecUvarint(dst []byte, value uint64) []byte { return binary.AppendUvarint(dst, value) }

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
	data   []byte
	offset int
}

func (c *exchangeCursor) uvarint() (uint64, bool) {
	if c.offset >= len(c.data) {
		return 0, false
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

func (c *exchangeCursor) bytes() ([]byte, bool) { return c.bytesBounded(MaxExchangeBatchBytes) }

func (c *exchangeCursor) bytesBounded(maxBytes int) ([]byte, bool) {
	count, ok := c.count(maxBytes)
	if !ok || count > len(c.data)-c.offset {
		return nil, false
	}
	if count == 0 {
		return nil, true
	}
	value := append([]byte(nil), c.data[c.offset:c.offset+count]...)
	c.offset += count
	return value, true
}

func (c *exchangeCursor) string() (string, bool) {
	count, ok := c.count(MaxExchangeBatchBytes)
	if !ok || count > len(c.data)-c.offset {
		return "", false
	}
	if count == 0 {
		return "", true
	}
	value := string(c.data[c.offset : c.offset+count])
	c.offset += count
	return value, true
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

func (c *exchangeCursor) channelIdentity() (ch.ChannelKey, ch.ChannelID, bool) {
	key, okKey := c.string()
	id, okID := c.string()
	typeValue, okType := c.byte()
	return ch.ChannelKey(key), ch.ChannelID{ID: id, Type: typeValue}, okKey && okID && okType
}

func (c *exchangeCursor) replicateRequest() (ReplicateRequest, bool) {
	key, id, ok := c.channelIdentity()
	leader, okLeader := c.uvarint()
	follower, okFollower := c.uvarint()
	manifest, okManifest := c.proposalManifest()
	records, okRecords := c.records()
	committed, okCommitted := c.uvarint()
	serverAllocatedMessageIDs, okServerAllocated := c.boolean()
	return ReplicateRequest{
		ChannelKey: key, ChannelID: id, Leader: ch.NodeID(leader), Follower: ch.NodeID(follower),
		Manifest: manifest, Records: records, Committed: committed,
		ServerAllocatedMessageIDs: serverAllocatedMessageIDs,
	}, ok && okLeader && okFollower && okManifest && okRecords && okCommitted && okServerAllocated
}

func (c *exchangeCursor) probeRequest() (ProbeRequest, bool) {
	key, id, ok := c.channelIdentity()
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
	return ProbeRequest{ChannelKey: key, ChannelID: id, Leader: ch.NodeID(leader), Follower: ch.NodeID(follower), Indexes: indexes},
		ok && okLeader && okFollower && okCount
}

func (c *exchangeCursor) fetchRequest() (FetchRequest, bool) {
	key, id, ok := c.channelIdentity()
	leader, okLeader := c.uvarint()
	follower, okFollower := c.uvarint()
	expected, okExpected := c.replicaState()
	from, okFrom := c.uvarint()
	through, okThrough := c.uvarint()
	previous, okPrevious := c.entryIdentity()
	maxBytes, okMaxBytes := c.uvarint()
	return FetchRequest{
		ChannelKey: key, ChannelID: id, Leader: ch.NodeID(leader), Follower: ch.NodeID(follower),
		Expected: expected, From: from, Through: through, Previous: previous, MaxBytes: int(maxBytes),
	}, ok && okLeader && okFollower && okExpected && okFrom && okThrough && okPrevious && okMaxBytes && maxBytes <= math.MaxInt
}

func (c *exchangeCursor) replicateResult() (ReplicateResult, bool) {
	status, okStatus := c.byte()
	last, okLast := c.uvarint()
	needFrom, okNeed := c.uvarint()
	proof, okProof := c.replicateProof()
	return ReplicateResult{Status: ReplicateStatus(status), LastOffset: last, NeedFrom: needFrom, Proof: proof},
		okStatus && okLast && okNeed && okProof
}

func (c *exchangeCursor) probeResult() (ProbeResult, bool) {
	proof, okProof := c.probeProof()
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
	return ProbeResult{Proof: proof, State: state, Entries: entries}, okProof && okState && okCount
}

func (c *exchangeCursor) fetchResult() (FetchResult, bool) {
	proof, okProof := c.fetchProof()
	state, okState := c.replicaState()
	count, nilProposals, okCount := c.sliceCount(maxRecoveryReplacementProposals)
	var proposals []RecoveryProposal
	if !nilProposals {
		proposals = make([]RecoveryProposal, count)
	}
	for index := range proposals {
		manifest, okManifest := c.proposalManifest()
		records, okRecords := c.records()
		proposals[index] = RecoveryProposal{Manifest: manifest, Records: records}
		okCount = okCount && okManifest && okRecords
	}
	return FetchResult{Proof: proof, State: state, Proposals: proposals}, okProof && okState && okCount
}

func (c *exchangeCursor) replicateProof() (ReplicateProof, bool) {
	key, id, ok := c.channelIdentity()
	leader, okLeader := c.uvarint()
	follower, okFollower := c.uvarint()
	manifest, okManifest := c.proposalManifest()
	return ReplicateProof{ChannelKey: key, ChannelID: id, Leader: ch.NodeID(leader), Follower: ch.NodeID(follower), Manifest: manifest},
		ok && okLeader && okFollower && okManifest
}

func (c *exchangeCursor) probeProof() (ProbeProof, bool) {
	key, id, ok := c.channelIdentity()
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
	return ProbeProof{ChannelKey: key, ChannelID: id, Leader: ch.NodeID(leader), Follower: ch.NodeID(follower), Indexes: indexes},
		ok && okLeader && okFollower && okCount
}

func (c *exchangeCursor) fetchProof() (FetchProof, bool) {
	key, id, ok := c.channelIdentity()
	leader, okLeader := c.uvarint()
	follower, okFollower := c.uvarint()
	expected, okExpected := c.replicaState()
	from, okFrom := c.uvarint()
	through, okThrough := c.uvarint()
	previous, okPrevious := c.entryIdentity()
	maxBytes, okMaxBytes := c.uvarint()
	return FetchProof{
		ChannelKey: key, ChannelID: id, Leader: ch.NodeID(leader), Follower: ch.NodeID(follower), Expected: expected,
		From: from, Through: through, Previous: previous, MaxBytes: int(maxBytes),
	}, ok && okLeader && okFollower && okExpected && okFrom && okThrough && okPrevious && okMaxBytes && maxBytes <= math.MaxInt
}

func (c *exchangeCursor) proposalManifest() (ch.ProposalManifest, bool) {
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
	leo, okLEO := c.uvarint()
	committed, okCommitted := c.uvarint()
	manifest, okManifest := c.proposalManifest()
	tail, okTail := c.entryIdentity()
	return ReplicaState{LEO: leo, Committed: committed, Manifest: manifest, TailIdentity: tail},
		okLEO && okCommitted && okManifest && okTail
}

func (c *exchangeCursor) records() ([]ch.Record, bool) {
	count, nilRecords, okCount := c.sliceCount(maxRecoveryProbeIndexes)
	var records []ch.Record
	if !nilRecords {
		records = make([]ch.Record, count)
	}
	for index := range records {
		id, okID := c.uvarint()
		recordIndex, okIndex := c.uvarint()
		epoch, okEpoch := c.uvarint()
		setting, okSetting := c.byte()
		fromUID, okFrom := c.string()
		clientMsgNo, okClient := c.string()
		timestamp, okTimestamp := c.varint()
		syncOnce, okSync := c.boolean()
		redDot, okRedDot := c.boolean()
		expire, okExpire := c.uvarint()
		if expire > math.MaxUint32 {
			okExpire = false
		}
		payload, okPayload := c.bytes()
		metadata, okMetadata := c.bytesBounded(publication.MaxEncodedBytes)
		sizeBytes, okSize := c.uvarint()
		if sizeBytes > math.MaxInt {
			okSize = false
		}
		records[index] = ch.Record{
			ID: id, Index: recordIndex, Epoch: epoch, Setting: setting, FromUID: fromUID, ClientMsgNo: clientMsgNo,
			ServerTimestampMS: timestamp, SyncOnce: syncOnce, RedDot: redDot, Expire: uint32(expire), Payload: payload, PublicationMetadata: metadata, SizeBytes: int(sizeBytes),
		}
		okCount = okCount && okID && okIndex && okEpoch && okSetting && okFrom && okClient && okTimestamp && okSync && okRedDot && okExpire && okPayload && okMetadata && okSize
	}
	return records, okCount && validProposalRecords(records, MaxExchangeBatchBytes)
}

const (
	encodedManifestEstimateBytes = 128
	encodedEntryEstimateBytes    = 128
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
		size += 96 +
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
