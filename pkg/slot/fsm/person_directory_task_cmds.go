package fsm

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"fmt"
	"slices"
	"sync"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
)

const maxPooledCanonicalBatchScratchBytes = 64 << 10

type canonicalBatchScratch struct {
	buf []byte
}

var canonicalBatchScratchPool = sync.Pool{
	New: func() any { return &canonicalBatchScratch{} },
}

func borrowCanonicalBatchScratch(size int) *canonicalBatchScratch {
	sc := canonicalBatchScratchPool.Get().(*canonicalBatchScratch)
	if cap(sc.buf) < size {
		sc.buf = make([]byte, 0, size)
	} else {
		sc.buf = sc.buf[:0]
	}
	return sc
}

func releaseCanonicalBatchScratch(sc *canonicalBatchScratch) {
	if sc == nil {
		return
	}
	if cap(sc.buf) > maxPooledCanonicalBatchScratchBytes {
		sc.buf = nil
	} else {
		sc.buf = sc.buf[:0]
	}
	canonicalBatchScratchPool.Put(sc)
}

const (
	// MaxPersonDirectoryBatchItems bounds one multi-hash-slot directory command.
	MaxPersonDirectoryBatchItems        = 128
	maxPersonDirectoryBatchBytes        = 256 << 10
	maxPreparePersonDirectoryBatchBytes = 512 << 10

	tagPersonDirectoryTaskBatchEntry = 1
	personDirectoryAdmissionPrefix   = 18
)

// PersonDirectoryBatchCommandKind identifies one coalescible person-directory
// Slot batch command type from its wire header.
type PersonDirectoryBatchCommandKind uint8

const (
	// PersonDirectoryBatchCommandNone indicates a non-person-directory or invalid command.
	PersonDirectoryBatchCommandNone PersonDirectoryBatchCommandKind = iota
	// PersonDirectoryBatchCommandAdmit identifies AdmitPersonDirectoryTaskBatch.
	PersonDirectoryBatchCommandAdmit
	// PersonDirectoryBatchCommandMembership identifies EnsureUserChannelMembershipBatch.
	PersonDirectoryBatchCommandMembership
	// PersonDirectoryBatchCommandComplete identifies CompletePersonDirectoryTaskBatch.
	PersonDirectoryBatchCommandComplete
)

// ClassifyPersonDirectoryBatchCommand classifies a Slot FSM command in O(1)
// time by inspecting its 2-byte version/type header without decoding entries.
func ClassifyPersonDirectoryBatchCommand(data []byte) PersonDirectoryBatchCommandKind {
	if len(data) < headerSize || data[0] != commandVersion {
		return PersonDirectoryBatchCommandNone
	}
	switch data[1] {
	case cmdTypeAdmitPersonDirectoryTaskBatch:
		return PersonDirectoryBatchCommandAdmit
	case cmdTypeEnsureUserChannelMembershipBatch:
		return PersonDirectoryBatchCommandMembership
	case cmdTypeCompletePersonDirectoryTaskBatch:
		return PersonDirectoryBatchCommandComplete
	default:
		return PersonDirectoryBatchCommandNone
	}
}

// DecodeAdmitPersonDirectoryTaskBatchItems decodes and validates a canonical
// person-directory admission batch command.
func DecodeAdmitPersonDirectoryTaskBatchItems(data []byte) ([]PersonDirectoryAdmissionBatchItem, error) {
	if ClassifyPersonDirectoryBatchCommand(data) != PersonDirectoryBatchCommandAdmit {
		return nil, metadb.ErrInvalidArgument
	}
	decoded, err := decodeAdmitPersonDirectoryTaskBatch(data[headerSize:])
	if err != nil {
		return nil, err
	}
	return decoded.(*admitPersonDirectoryTaskBatchCmd).items, nil
}

// DecodeEnsureUserChannelMembershipBatchItems decodes and validates a canonical
// person-directory membership batch command.
func DecodeEnsureUserChannelMembershipBatchItems(data []byte) ([]UserChannelMembershipBatchItem, error) {
	if ClassifyPersonDirectoryBatchCommand(data) != PersonDirectoryBatchCommandMembership {
		return nil, metadb.ErrInvalidArgument
	}
	decoded, err := decodeEnsureUserChannelMembershipBatch(data[headerSize:])
	if err != nil {
		return nil, err
	}
	return decoded.(*ensureUserChannelMembershipBatchCmd).items, nil
}

// DecodeCompletePersonDirectoryTaskBatchItems decodes and validates a canonical
// person-directory completion batch command.
func DecodeCompletePersonDirectoryTaskBatchItems(data []byte) ([]PersonDirectoryCompletionBatchItem, error) {
	if ClassifyPersonDirectoryBatchCommand(data) != PersonDirectoryBatchCommandComplete {
		return nil, metadb.ErrInvalidArgument
	}
	decoded, err := decodeCompletePersonDirectoryTaskBatch(data[headerSize:])
	if err != nil {
		return nil, err
	}
	return decoded.(*completePersonDirectoryTaskBatchCmd).items, nil
}

// UserChannelMembershipBatchItem binds one membership row to its logical hash slot.
type UserChannelMembershipBatchItem struct {
	HashSlot   uint16
	Membership metadb.UserChannelMembership
}

// PersonDirectoryAdmissionBatchItem binds one task and its create-only
// runtime metadata to the same source hash slot.
type PersonDirectoryAdmissionBatchItem struct {
	HashSlot    uint16
	Task        metadb.PersonDirectoryTask
	RuntimeMeta metadb.ChannelRuntimeMeta
}

// PersonDirectoryCompletionBatchItem identifies one source-owned task.
type PersonDirectoryCompletionBatchItem struct {
	HashSlot    uint16
	ChannelID   string
	ChannelType int64
	Generation  uint64
}

type admitPersonDirectoryTaskBatchCmd struct {
	items   []PersonDirectoryAdmissionBatchItem
	results []*metadb.ChannelRuntimeMetaCreateResult
}

func (c *admitPersonDirectoryTaskBatchCmd) apply(wb *metadb.WriteBatch, _ uint16) error {
	c.results = make([]*metadb.ChannelRuntimeMetaCreateResult, len(c.items))
	for i, item := range c.items {
		result, err := wb.CreateChannelRuntimeMeta(item.HashSlot, item.RuntimeMeta)
		if err != nil {
			return err
		}
		c.results[i] = result
		if err := wb.EnsurePersonDirectoryTask(item.HashSlot, item.Task); err != nil {
			return err
		}
	}
	return nil
}

func (c *admitPersonDirectoryTaskBatchCmd) applyForHashSlot(wb *metadb.WriteBatch, hashSlot uint16) error {
	if len(c.results) != len(c.items) {
		c.results = make([]*metadb.ChannelRuntimeMetaCreateResult, len(c.items))
	}
	for i, item := range c.items {
		if item.HashSlot != hashSlot {
			continue
		}
		result, err := wb.CreateChannelRuntimeMeta(item.HashSlot, item.RuntimeMeta)
		if err != nil {
			return err
		}
		c.results[i] = result
		if err := wb.EnsurePersonDirectoryTask(item.HashSlot, item.Task); err != nil {
			return err
		}
	}
	return nil
}

func (c *admitPersonDirectoryTaskBatchCmd) applyHashSlots(uint16) []uint16 {
	return admissionHashSlots(c.items)
}

func (c *admitPersonDirectoryTaskBatchCmd) applyResult() []byte {
	results := make([]CreateChannelRuntimeMetaBatchResult, len(c.items))
	for i, item := range c.items {
		results[i] = CreateChannelRuntimeMetaBatchResult{HashSlot: item.HashSlot, ChannelID: item.Task.ChannelID, ChannelType: item.Task.ChannelType}
		if i < len(c.results) && c.results[i] != nil {
			results[i].Created = c.results[i].Created
		}
	}
	return EncodeCreateChannelRuntimeMetaBatchResult(results)
}

type ensureUserChannelMembershipBatchCmd struct {
	items []UserChannelMembershipBatchItem
}

func (c *ensureUserChannelMembershipBatchCmd) apply(wb *metadb.WriteBatch, _ uint16) error {
	for _, item := range c.items {
		if err := wb.EnsureUserChannelMembership(item.HashSlot, item.Membership); err != nil {
			return err
		}
	}
	return nil
}

func (c *ensureUserChannelMembershipBatchCmd) applyForHashSlot(wb *metadb.WriteBatch, hashSlot uint16) error {
	for _, item := range c.items {
		if item.HashSlot == hashSlot {
			if err := wb.EnsureUserChannelMembership(item.HashSlot, item.Membership); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *ensureUserChannelMembershipBatchCmd) applyHashSlots(uint16) []uint16 {
	return membershipBatchHashSlots(c.items)
}

type completePersonDirectoryTaskBatchCmd struct {
	items []PersonDirectoryCompletionBatchItem
}

func (c *completePersonDirectoryTaskBatchCmd) apply(wb *metadb.WriteBatch, _ uint16) error {
	for _, item := range c.items {
		if err := wb.CompletePersonDirectoryTask(item.HashSlot, metadb.PersonDirectoryTaskLocation{HashSlot: item.HashSlot, ChannelID: item.ChannelID, ChannelType: item.ChannelType, Generation: item.Generation}); err != nil {
			return err
		}
	}
	return nil
}

func (c *completePersonDirectoryTaskBatchCmd) applyForHashSlot(wb *metadb.WriteBatch, hashSlot uint16) error {
	for _, item := range c.items {
		if item.HashSlot == hashSlot {
			if err := wb.CompletePersonDirectoryTask(item.HashSlot, metadb.PersonDirectoryTaskLocation{HashSlot: item.HashSlot, ChannelID: item.ChannelID, ChannelType: item.ChannelType, Generation: item.Generation}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *completePersonDirectoryTaskBatchCmd) applyHashSlots(uint16) []uint16 {
	hashSlots := make([]uint16, 0, len(c.items))
	for _, item := range c.items {
		if len(hashSlots) == 0 || hashSlots[len(hashSlots)-1] != item.HashSlot {
			hashSlots = append(hashSlots, item.HashSlot)
		}
	}
	return hashSlots
}

func encodedAdmitPersonDirectoryTaskBatchBodySize(canonical []PersonDirectoryAdmissionBatchItem) int {
	total := 0
	for i := range canonical {
		entrySize := personDirectoryAdmissionPrefix + encodedNormalizedUpsertChannelRuntimeMetaCommandSize(canonical[i].RuntimeMeta)
		total += tlvOverhead + entrySize
	}
	return total
}

func appendAdmitPersonDirectoryTaskBatchBody(dst []byte, canonical []PersonDirectoryAdmissionBatchItem) []byte {
	for i := range canonical {
		item := &canonical[i]
		entrySize := personDirectoryAdmissionPrefix + encodedNormalizedUpsertChannelRuntimeMetaCommandSize(item.RuntimeMeta)
		dst = appendTLVHeader(dst, tagPersonDirectoryTaskBatchEntry, entrySize)
		dst = binary.BigEndian.AppendUint16(dst, item.HashSlot)
		dst = binary.BigEndian.AppendUint64(dst, item.Task.CommittedTail)
		dst = binary.BigEndian.AppendUint64(dst, uint64(item.Task.CreatedAt))
		dst = appendNormalizedUpsertChannelRuntimeMetaCommand(dst, item.RuntimeMeta)
	}
	return dst
}

// EncodeAdmitPersonDirectoryTaskBatchCommandChecked encodes source-Slot task
// admission together with create-only Channel runtime metadata.
func EncodeAdmitPersonDirectoryTaskBatchCommandChecked(items []PersonDirectoryAdmissionBatchItem) ([]byte, error) {
	canonical, err := canonicalAdmissionBatch(items)
	if err != nil {
		return nil, err
	}
	total := headerSize + encodedAdmitPersonDirectoryTaskBatchBodySize(canonical)
	if total > maxPreparePersonDirectoryBatchBytes {
		return nil, metadb.ErrInvalidArgument
	}
	buf := make([]byte, 0, total)
	buf = append(buf, commandVersion, cmdTypeAdmitPersonDirectoryTaskBatch)
	return appendAdmitPersonDirectoryTaskBatchBody(buf, canonical), nil
}

func encodedUserChannelMembershipBatchBodySize(canonical []UserChannelMembershipBatchItem) int {
	total := 0
	for i := range canonical {
		entrySize := 2 + encodedUserChannelMembershipEntrySize(canonical[i].Membership, true)
		total += tlvOverhead + entrySize
	}
	return total
}

func appendUserChannelMembershipBatchBody(dst []byte, canonical []UserChannelMembershipBatchItem) []byte {
	for i := range canonical {
		item := &canonical[i]
		entrySize := 2 + encodedUserChannelMembershipEntrySize(item.Membership, true)
		dst = appendTLVHeader(dst, tagPersonDirectoryTaskBatchEntry, entrySize)
		dst = binary.BigEndian.AppendUint16(dst, item.HashSlot)
		dst = appendUserChannelMembershipEntry(dst, item.Membership, true)
	}
	return dst
}

// EncodeEnsureUserChannelMembershipBatchCommandChecked encodes bounded
// create-if-absent person memberships routed by UID hash slot.
func EncodeEnsureUserChannelMembershipBatchCommandChecked(items []UserChannelMembershipBatchItem) ([]byte, error) {
	canonical, err := canonicalPersonMembershipBatch(items)
	if err != nil {
		return nil, err
	}
	total := headerSize + encodedUserChannelMembershipBatchBodySize(canonical)
	if total > maxPersonDirectoryBatchBytes {
		return nil, metadb.ErrInvalidArgument
	}
	buf := make([]byte, 0, total)
	buf = append(buf, commandVersion, cmdTypeEnsureUserChannelMembershipBatch)
	return appendUserChannelMembershipBatchBody(buf, canonical), nil
}

// EncodeCompletePersonDirectoryTaskBatchCommandChecked encodes atomic source
// task deletion and pending-to-ready transitions.
func EncodeCompletePersonDirectoryTaskBatchCommandChecked(items []PersonDirectoryCompletionBatchItem) ([]byte, error) {
	canonical, err := canonicalCompletionBatch(items)
	if err != nil {
		return nil, err
	}
	total := headerSize
	for i := range canonical {
		entrySize := 10 + encodedChannelCommandBodySize(canonical[i].ChannelID)
		total += tlvOverhead + entrySize
	}
	if total > maxPersonDirectoryBatchBytes {
		return nil, metadb.ErrInvalidArgument
	}
	buf := make([]byte, 0, total)
	buf = append(buf, commandVersion, cmdTypeCompletePersonDirectoryTaskBatch)
	for i := range canonical {
		item := &canonical[i]
		entrySize := 10 + encodedChannelCommandBodySize(item.ChannelID)
		buf = appendTLVHeader(buf, tagPersonDirectoryTaskBatchEntry, entrySize)
		buf = binary.BigEndian.AppendUint16(buf, item.HashSlot)
		buf = binary.BigEndian.AppendUint64(buf, item.Generation)
		buf = appendChannelCommandBody(buf, metadb.Channel{ChannelID: item.ChannelID, ChannelType: item.ChannelType})
	}
	return buf, nil
}

func decodeAdmitPersonDirectoryTaskBatch(data []byte) (command, error) {
	if len(data)+headerSize > maxPreparePersonDirectoryBatchBytes {
		return nil, metadb.ErrInvalidArgument
	}
	items := make([]PersonDirectoryAdmissionBatchItem, 0, countTLVEntriesHint(data, MaxPersonDirectoryBatchItems))
	for off := 0; off < len(data); {
		tag, value, n, err := readTLV(data[off:])
		if err != nil {
			return nil, err
		}
		off += n
		if tag != tagPersonDirectoryTaskBatchEntry || len(value) < personDirectoryAdmissionPrefix+2 || len(items) == MaxPersonDirectoryBatchItems {
			return nil, metadb.ErrInvalidArgument
		}
		if value[personDirectoryAdmissionPrefix] != commandVersion || value[personDirectoryAdmissionPrefix+1] != cmdTypeUpsertChannelRuntimeMeta {
			return nil, metadb.ErrInvalidArgument
		}
		meta, err := decodeUpsertChannelRuntimeMetaValue(value[personDirectoryAdmissionPrefix+2:])
		if err != nil {
			return nil, err
		}
		items = append(items, PersonDirectoryAdmissionBatchItem{
			HashSlot: binary.BigEndian.Uint16(value[:2]),
			Task: metadb.PersonDirectoryTask{ChannelID: meta.ChannelID, ChannelType: meta.ChannelType,
				CommittedTail: binary.BigEndian.Uint64(value[2:10]), CreatedAt: int64(binary.BigEndian.Uint64(value[10:18]))},
			RuntimeMeta: meta,
		})
	}
	canonical, err := canonicalizeAdmissionBatchInPlace(items)
	if err != nil {
		return nil, err
	}
	bodySize := encodedAdmitPersonDirectoryTaskBatchBodySize(canonical)
	if headerSize+bodySize > maxPreparePersonDirectoryBatchBytes {
		return nil, metadb.ErrInvalidArgument
	}
	if bodySize != len(data) {
		return nil, fmt.Errorf("%w: non-canonical person directory admission batch", metadb.ErrCorruptValue)
	}
	sc := borrowCanonicalBatchScratch(bodySize)
	sc.buf = appendAdmitPersonDirectoryTaskBatchBody(sc.buf[:0], canonical)
	equal := bytes.Equal(data, sc.buf)
	releaseCanonicalBatchScratch(sc)
	if !equal {
		return nil, fmt.Errorf("%w: non-canonical person directory admission batch", metadb.ErrCorruptValue)
	}
	return &admitPersonDirectoryTaskBatchCmd{items: canonical}, nil
}

func decodeEnsureUserChannelMembershipBatch(data []byte) (command, error) {
	items, err := decodeMembershipBatchEntries(data)
	if err != nil {
		return nil, err
	}
	canonical, err := canonicalPersonMembershipBatch(items)
	if err != nil {
		return nil, err
	}
	if !membershipBatchItemsEqual(items, canonical) {
		return nil, fmt.Errorf("%w: non-canonical ensured membership batch", metadb.ErrCorruptValue)
	}
	return &ensureUserChannelMembershipBatchCmd{items: canonical}, nil
}

func decodeCompletePersonDirectoryTaskBatch(data []byte) (command, error) {
	if len(data)+headerSize > maxPersonDirectoryBatchBytes {
		return nil, metadb.ErrInvalidArgument
	}
	items := make([]PersonDirectoryCompletionBatchItem, 0, countTLVEntriesHint(data, MaxPersonDirectoryBatchItems))
	for off := 0; off < len(data); {
		tag, value, n, err := readTLV(data[off:])
		if err != nil {
			return nil, err
		}
		off += n
		if tag != tagPersonDirectoryTaskBatchEntry || len(value) < 10 || len(items) == MaxPersonDirectoryBatchItems {
			return nil, metadb.ErrInvalidArgument
		}
		channel, err := decodeChannel(value[10:])
		if err != nil {
			return nil, err
		}
		items = append(items, PersonDirectoryCompletionBatchItem{HashSlot: binary.BigEndian.Uint16(value[:2]), ChannelID: channel.ChannelID, ChannelType: channel.ChannelType, Generation: binary.BigEndian.Uint64(value[2:10])})
	}
	canonical, err := canonicalCompletionBatch(items)
	if err != nil {
		return nil, err
	}
	if !completionItemsEqual(items, canonical) {
		return nil, fmt.Errorf("%w: non-canonical person directory completion batch", metadb.ErrCorruptValue)
	}
	return &completePersonDirectoryTaskBatchCmd{items: canonical}, nil
}

func decodeMembershipBatchEntries(data []byte) ([]UserChannelMembershipBatchItem, error) {
	if len(data)+headerSize > maxPersonDirectoryBatchBytes {
		return nil, metadb.ErrInvalidArgument
	}
	items := make([]UserChannelMembershipBatchItem, 0, countTLVEntriesHint(data, MaxPersonDirectoryBatchItems))
	for off := 0; off < len(data); {
		tag, value, n, err := readTLV(data[off:])
		if err != nil {
			return nil, err
		}
		off += n
		if tag != tagPersonDirectoryTaskBatchEntry || len(value) < 2 || len(items) == MaxPersonDirectoryBatchItems {
			return nil, metadb.ErrInvalidArgument
		}
		membership, err := decodeUserChannelMembershipEntry(value[2:], true)
		if err != nil {
			return nil, err
		}
		items = append(items, UserChannelMembershipBatchItem{HashSlot: binary.BigEndian.Uint16(value[:2]), Membership: membership})
	}
	return items, nil
}

func canonicalAdmissionBatch(items []PersonDirectoryAdmissionBatchItem) ([]PersonDirectoryAdmissionBatchItem, error) {
	if len(items) == 0 || len(items) > MaxPersonDirectoryBatchItems {
		return nil, metadb.ErrInvalidArgument
	}
	canonical := append([]PersonDirectoryAdmissionBatchItem(nil), items...)
	return canonicalizeAdmissionBatchInPlace(canonical)
}

func canonicalizeAdmissionBatchInPlace(canonical []PersonDirectoryAdmissionBatchItem) ([]PersonDirectoryAdmissionBatchItem, error) {
	if len(canonical) == 0 || len(canonical) > MaxPersonDirectoryBatchItems {
		return nil, metadb.ErrInvalidArgument
	}
	for i := range canonical {
		item := &canonical[i]
		item.RuntimeMeta = metadb.NormalizeReadOnlyChannelRuntimeMeta(item.RuntimeMeta)
		if item.RuntimeMeta.ChannelID == "" || item.RuntimeMeta.ChannelType == 0 ||
			item.Task.ChannelID != item.RuntimeMeta.ChannelID ||
			item.Task.ChannelType != item.RuntimeMeta.ChannelType ||
			item.Task.CreatedAt < 0 ||
			!canonicalPersonChannel(item.Task.ChannelID, item.Task.ChannelType) {
			return nil, metadb.ErrInvalidArgument
		}
	}
	if len(canonical) > MaxCreateChannelRuntimeMetaBatchItems {
		return nil, metadb.ErrInvalidArgument
	}
	if len(canonical) > 1 {
		slices.SortFunc(canonical, func(a, b PersonDirectoryAdmissionBatchItem) int {
			if c := cmp.Compare(a.HashSlot, b.HashSlot); c != 0 {
				return c
			}
			if c := cmp.Compare(a.Task.ChannelType, b.Task.ChannelType); c != 0 {
				return c
			}
			return cmp.Compare(a.Task.ChannelID, b.Task.ChannelID)
		})
		if len(canonical) <= 8 {
			for i := 1; i < len(canonical); i++ {
				for j := 0; j < i; j++ {
					if canonical[i].RuntimeMeta.ChannelType == canonical[j].RuntimeMeta.ChannelType &&
						canonical[i].RuntimeMeta.ChannelID == canonical[j].RuntimeMeta.ChannelID {
						return nil, metadb.ErrInvalidArgument
					}
				}
			}
		} else {
			type channelIdentity struct {
				channelType int64
				channelID   string
			}
			seen := make(map[channelIdentity]struct{}, len(canonical))
			for i := range canonical {
				key := channelIdentity{
					channelType: canonical[i].RuntimeMeta.ChannelType,
					channelID:   canonical[i].RuntimeMeta.ChannelID,
				}
				if _, ok := seen[key]; ok {
					return nil, metadb.ErrInvalidArgument
				}
				seen[key] = struct{}{}
			}
		}
	}
	return canonical, nil
}

func canonicalPersonMembershipBatch(items []UserChannelMembershipBatchItem) ([]UserChannelMembershipBatchItem, error) {
	canonical, err := canonicalMembershipBatch(items)
	if err != nil {
		return nil, err
	}
	for _, item := range canonical {
		left, right, err := runtimechannelid.DecodePersonChannel(item.Membership.ChannelID)
		if err != nil || runtimechannelid.EncodePersonChannel(left, right) != item.Membership.ChannelID || item.Membership.ChannelType != 1 || (item.Membership.UID != left && item.Membership.UID != right) {
			return nil, metadb.ErrInvalidArgument
		}
	}
	return canonical, nil
}

func canonicalCompletionBatch(items []PersonDirectoryCompletionBatchItem) ([]PersonDirectoryCompletionBatchItem, error) {
	if len(items) == 0 || len(items) > MaxPersonDirectoryBatchItems {
		return nil, metadb.ErrInvalidArgument
	}
	canonical := append([]PersonDirectoryCompletionBatchItem(nil), items...)
	for _, item := range canonical {
		if !canonicalPersonChannel(item.ChannelID, item.ChannelType) || item.Generation == 0 {
			return nil, metadb.ErrInvalidArgument
		}
	}
	if len(canonical) > 1 {
		slices.SortFunc(canonical, func(a, b PersonDirectoryCompletionBatchItem) int {
			if c := cmp.Compare(a.HashSlot, b.HashSlot); c != 0 {
				return c
			}
			if c := cmp.Compare(a.ChannelType, b.ChannelType); c != 0 {
				return c
			}
			return cmp.Compare(a.ChannelID, b.ChannelID)
		})
		for i := 1; i < len(canonical); i++ {
			if canonical[i-1].HashSlot == canonical[i].HashSlot && canonical[i-1].ChannelID == canonical[i].ChannelID && canonical[i-1].ChannelType == canonical[i].ChannelType {
				return nil, metadb.ErrInvalidArgument
			}
		}
	}
	return canonical, nil
}

func canonicalPersonChannel(channelID string, channelType int64) bool {
	left, right, err := runtimechannelid.DecodePersonChannel(channelID)
	return err == nil && channelType == 1 && runtimechannelid.EncodePersonChannel(left, right) == channelID
}

func admissionHashSlots(items []PersonDirectoryAdmissionBatchItem) []uint16 {
	result := make([]uint16, 0, len(items))
	for _, item := range items {
		if len(result) == 0 || result[len(result)-1] != item.HashSlot {
			result = append(result, item.HashSlot)
		}
	}
	return result
}

func completionItemsEqual(left, right []PersonDirectoryCompletionBatchItem) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func canonicalMembershipBatch(items []UserChannelMembershipBatchItem) ([]UserChannelMembershipBatchItem, error) {
	if len(items) == 0 || len(items) > MaxPersonDirectoryBatchItems {
		return nil, metadb.ErrInvalidArgument
	}
	canonical := append([]UserChannelMembershipBatchItem(nil), items...)
	return canonicalizeMembershipBatchInPlace(canonical)
}

func canonicalizeMembershipBatchInPlace(canonical []UserChannelMembershipBatchItem) ([]UserChannelMembershipBatchItem, error) {
	if len(canonical) == 0 || len(canonical) > MaxPersonDirectoryBatchItems {
		return nil, metadb.ErrInvalidArgument
	}
	for _, item := range canonical {
		if item.Membership.UID == "" || item.Membership.ChannelID == "" || item.Membership.ChannelType <= 0 {
			return nil, metadb.ErrInvalidArgument
		}
	}
	switch len(canonical) {
	case 1:
		if err := validateSubscriberCommandUIDCount(1); err != nil {
			return nil, err
		}
		if err := validateSubscriberCommandUIDBytes(len(canonical[0].Membership.UID)); err != nil {
			return nil, err
		}
	case 2:
		if err := validateSubscriberCommandUIDCount(2); err != nil {
			return nil, err
		}
		uidBytes := len(canonical[0].Membership.UID)
		if canonical[0].Membership.UID != canonical[1].Membership.UID {
			uidBytes += 1 + len(canonical[1].Membership.UID)
		}
		if err := validateSubscriberCommandUIDBytes(uidBytes); err != nil {
			return nil, err
		}
	default:
		if err := validateSubscriberCommandUIDCount(len(canonical)); err != nil {
			return nil, err
		}
		rawBytes := len(canonical) - 1
		withinBound := true
		for _, item := range canonical {
			if len(item.Membership.UID) > MaxSubscriberCommandUIDBytes-rawBytes {
				withinBound = false
				break
			}
			rawBytes += len(item.Membership.UID)
		}
		if !withinBound {
			if err := ValidateSubscriberCommandLimits(userChannelMembershipBatchUIDs(canonical)); err != nil {
				return nil, err
			}
		}
	}
	if len(canonical) > 1 {
		slices.SortFunc(canonical, func(left, right UserChannelMembershipBatchItem) int {
			if c := cmp.Compare(left.HashSlot, right.HashSlot); c != 0 {
				return c
			}
			if c := cmp.Compare(left.Membership.UID, right.Membership.UID); c != 0 {
				return c
			}
			if c := cmp.Compare(left.Membership.ChannelType, right.Membership.ChannelType); c != 0 {
				return c
			}
			return cmp.Compare(left.Membership.ChannelID, right.Membership.ChannelID)
		})
		for i := 1; i < len(canonical); i++ {
			left, right := canonical[i-1], canonical[i]
			if left.HashSlot == right.HashSlot && left.Membership.UID == right.Membership.UID && left.Membership.ChannelID == right.Membership.ChannelID && left.Membership.ChannelType == right.Membership.ChannelType {
				return nil, metadb.ErrInvalidArgument
			}
		}
	}
	return canonical, nil
}

func userChannelMembershipBatchUIDs(items []UserChannelMembershipBatchItem) []string {
	uids := make([]string, len(items))
	for i, item := range items {
		uids[i] = item.Membership.UID
	}
	return uids
}

func membershipBatchHashSlots(items []UserChannelMembershipBatchItem) []uint16 {
	hashSlots := make([]uint16, 0, len(items))
	for _, item := range items {
		if len(hashSlots) == 0 || hashSlots[len(hashSlots)-1] != item.HashSlot {
			hashSlots = append(hashSlots, item.HashSlot)
		}
	}
	return hashSlots
}

func membershipBatchItemsEqual(left, right []UserChannelMembershipBatchItem) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i].HashSlot != right[i].HashSlot || left[i].Membership != right[i].Membership {
			return false
		}
	}
	return true
}
