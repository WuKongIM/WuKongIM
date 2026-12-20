package fsm

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"fmt"
	"slices"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

const (
	// MaxCreateChannelRuntimeMetaBatchItems bounds one command-59 Raft entry.
	MaxCreateChannelRuntimeMetaBatchItems = 64

	tagCreateChannelRuntimeMetaBatchEntry uint8 = 1
)

var createChannelRuntimeMetaResultMagic = [...]byte{'W', 'K', 'R', 'M', 2}

// CreateChannelRuntimeMetaBatchItem is one create-only row in command 59.
type CreateChannelRuntimeMetaBatchItem struct {
	// HashSlot is the logical hash slot that owns Meta.ChannelID.
	HashSlot uint16
	// Meta is the canonical runtime metadata candidate.
	Meta metadb.ChannelRuntimeMeta
}

// CreateChannelRuntimeMetaBatchResult is one identity-bound authoritative outcome.
type CreateChannelRuntimeMetaBatchResult struct {
	// HashSlot is the logical shard that committed the result.
	HashSlot uint16 `json:"hash_slot"`
	// ChannelID and ChannelType bind Created to one requested row.
	ChannelID   string `json:"channel_id"`
	ChannelType int64  `json:"channel_type"`
	// Created distinguishes insertion from an idempotent concurrent loser.
	Created bool `json:"created"`
}

type createChannelRuntimeMetaBatchCmd struct {
	items   []CreateChannelRuntimeMetaBatchItem
	results []*metadb.ChannelRuntimeMetaCreateResult
}

func (c *createChannelRuntimeMetaBatchCmd) apply(wb *metadb.WriteBatch, _ uint16) error {
	c.results = make([]*metadb.ChannelRuntimeMetaCreateResult, len(c.items))
	for i, item := range c.items {
		result, err := wb.CreateChannelRuntimeMeta(item.HashSlot, item.Meta)
		if err != nil {
			return err
		}
		c.results[i] = result
		if item.Meta.ChannelType == 1 {
			if err := wb.EnsurePersonDirectoryTask(item.HashSlot, metadb.PersonDirectoryTask{
				ChannelID: item.Meta.ChannelID, ChannelType: item.Meta.ChannelType,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *createChannelRuntimeMetaBatchCmd) applyResult() []byte {
	results := make([]CreateChannelRuntimeMetaBatchResult, len(c.items))
	for i, item := range c.items {
		results[i] = CreateChannelRuntimeMetaBatchResult{
			HashSlot: item.HashSlot, ChannelID: item.Meta.ChannelID, ChannelType: item.Meta.ChannelType,
		}
		if i < len(c.results) && c.results[i] != nil {
			results[i].Created = c.results[i].Created
		}
	}
	return EncodeCreateChannelRuntimeMetaBatchResult(results)
}

func (c *createChannelRuntimeMetaBatchCmd) applyHashSlots(uint16) []uint16 {
	hashSlots := make([]uint16, 0, len(c.items))
	for _, item := range c.items {
		if len(hashSlots) == 0 || hashSlots[len(hashSlots)-1] != item.HashSlot {
			hashSlots = append(hashSlots, item.HashSlot)
		}
	}
	return hashSlots
}

// EncodeCreateChannelRuntimeMetaBatchCommandChecked validates, canonicalizes,
// and encodes one bounded command-59 batch.
func EncodeCreateChannelRuntimeMetaBatchCommandChecked(items []CreateChannelRuntimeMetaBatchItem) ([]byte, error) {
	canonical, err := canonicalCreateChannelRuntimeMetaBatch(items)
	if err != nil {
		return nil, err
	}
	total := headerSize
	for i := range canonical {
		entrySize := 2 + encodedNormalizedUpsertChannelRuntimeMetaCommandSize(canonical[i].Meta)
		total += tlvOverhead + entrySize
	}
	buf := make([]byte, 0, total)
	buf = append(buf, commandVersion, cmdTypeCreateChannelRuntimeMeta)
	for i := range canonical {
		item := &canonical[i]
		entrySize := 2 + encodedNormalizedUpsertChannelRuntimeMetaCommandSize(item.Meta)
		buf = appendTLVHeader(buf, tagCreateChannelRuntimeMetaBatchEntry, entrySize)
		buf = binary.BigEndian.AppendUint16(buf, item.HashSlot)
		buf = appendNormalizedUpsertChannelRuntimeMetaCommand(buf, item.Meta)
	}
	return buf, nil
}

func canonicalCreateChannelRuntimeMetaBatch(items []CreateChannelRuntimeMetaBatchItem) ([]CreateChannelRuntimeMetaBatchItem, error) {
	if len(items) == 0 || len(items) > MaxCreateChannelRuntimeMetaBatchItems {
		return nil, metadb.ErrInvalidArgument
	}
	canonical := make([]CreateChannelRuntimeMetaBatchItem, len(items))
	for i, item := range items {
		item.Meta = metadb.NormalizeReadOnlyChannelRuntimeMeta(item.Meta)
		if item.Meta.ChannelID == "" || item.Meta.ChannelType == 0 {
			return nil, metadb.ErrInvalidArgument
		}
		canonical[i] = item
	}
	if len(canonical) > 1 {
		slices.SortFunc(canonical, func(a, b CreateChannelRuntimeMetaBatchItem) int {
			if c := cmp.Compare(a.HashSlot, b.HashSlot); c != 0 {
				return c
			}
			if c := cmp.Compare(a.Meta.ChannelType, b.Meta.ChannelType); c != 0 {
				return c
			}
			return cmp.Compare(a.Meta.ChannelID, b.Meta.ChannelID)
		})
		if len(canonical) <= 8 {
			for i := 1; i < len(canonical); i++ {
				for j := 0; j < i; j++ {
					if canonical[i].Meta.ChannelType == canonical[j].Meta.ChannelType &&
						canonical[i].Meta.ChannelID == canonical[j].Meta.ChannelID {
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
					channelType: canonical[i].Meta.ChannelType,
					channelID:   canonical[i].Meta.ChannelID,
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

// IsCreateChannelRuntimeMetaCommand reports whether data carries authoritative
// create-only runtime metadata outcomes.
func IsCreateChannelRuntimeMetaCommand(data []byte) bool {
	return len(data) >= 2 && data[0] == commandVersion &&
		(data[1] == cmdTypeCreateChannelRuntimeMeta || data[1] == cmdTypeAdmitPersonDirectoryTaskBatch)
}

// CreateChannelRuntimeMetaBatchCommandSize validates a create-bearing command
// and returns the number of logical create outcomes its authoritative future owns.
func CreateChannelRuntimeMetaBatchCommandSize(data []byte) (int, error) {
	if !IsCreateChannelRuntimeMetaCommand(data) {
		return 0, metadb.ErrInvalidArgument
	}
	decoded, err := decodeCommand(data)
	if err != nil {
		return 0, err
	}
	switch batch := decoded.(type) {
	case *createChannelRuntimeMetaBatchCmd:
		return len(batch.items), nil
	case *admitPersonDirectoryTaskBatchCmd:
		return len(batch.items), nil
	default:
		return 0, fmt.Errorf("%w: create runtime metadata batch", metadb.ErrCorruptValue)
	}
}

func decodeCreateChannelRuntimeMeta(data []byte) (command, error) {
	items := make([]CreateChannelRuntimeMetaBatchItem, 0, countTLVEntriesHint(data, MaxCreateChannelRuntimeMetaBatchItems))
	for off := 0; off < len(data); {
		tag, value, n, err := readTLV(data[off:])
		if err != nil {
			return nil, err
		}
		off += n
		if tag != tagCreateChannelRuntimeMetaBatchEntry || len(value) < 4 {
			return nil, fmt.Errorf("%w: invalid create runtime metadata batch entry", metadb.ErrCorruptValue)
		}
		if len(items) == MaxCreateChannelRuntimeMetaBatchItems {
			return nil, fmt.Errorf("%w: oversized create runtime metadata batch", metadb.ErrCorruptValue)
		}
		hashSlot := binary.BigEndian.Uint16(value[:2])
		if value[2] != commandVersion || value[3] != cmdTypeUpsertChannelRuntimeMeta {
			return nil, fmt.Errorf("%w: invalid create runtime metadata record", metadb.ErrCorruptValue)
		}
		meta, err := decodeUpsertChannelRuntimeMetaValue(value[4:])
		if err != nil {
			return nil, err
		}
		items = append(items, CreateChannelRuntimeMetaBatchItem{HashSlot: hashSlot, Meta: meta})
	}
	canonical, err := canonicalCreateChannelRuntimeMetaBatch(items)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid create runtime metadata batch", metadb.ErrCorruptValue)
	}
	if !createRuntimeMetaItemsEqual(items, canonical) {
		return nil, fmt.Errorf("%w: non-canonical create runtime metadata batch", metadb.ErrCorruptValue)
	}
	return &createChannelRuntimeMetaBatchCmd{items: canonical}, nil
}

func createRuntimeMetaItemsEqual(left, right []CreateChannelRuntimeMetaBatchItem) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i].HashSlot != right[i].HashSlot || left[i].Meta.ChannelID != right[i].Meta.ChannelID ||
			left[i].Meta.ChannelType != right[i].Meta.ChannelType {
			return false
		}
	}
	return true
}

// EncodeCreateChannelRuntimeMetaBatchResult encodes identity-bound outcomes.
func EncodeCreateChannelRuntimeMetaBatchResult(results []CreateChannelRuntimeMetaBatchResult) []byte {
	total := len(createChannelRuntimeMetaResultMagic) + 2
	for i := range results {
		total += 15 + len(results[i].ChannelID)
	}
	buf := make([]byte, 0, total)
	buf = append(buf, createChannelRuntimeMetaResultMagic[:]...)
	buf = binary.BigEndian.AppendUint16(buf, uint16(len(results)))
	for i := range results {
		result := &results[i]
		buf = binary.BigEndian.AppendUint16(buf, result.HashSlot)
		buf = binary.BigEndian.AppendUint64(buf, uint64(result.ChannelType))
		if result.Created {
			buf = append(buf, 1)
		} else {
			buf = append(buf, 0)
		}
		buf = binary.BigEndian.AppendUint32(buf, uint32(len(result.ChannelID)))
		buf = append(buf, result.ChannelID...)
	}
	return buf
}

// DecodeCreateChannelRuntimeMetaBatchResult decodes identity-bound outcomes.
func DecodeCreateChannelRuntimeMetaBatchResult(data []byte) ([]CreateChannelRuntimeMetaBatchResult, error) {
	if len(data) < len(createChannelRuntimeMetaResultMagic)+2 ||
		!bytes.HasPrefix(data, createChannelRuntimeMetaResultMagic[:]) {
		return nil, fmt.Errorf("%w: create channel runtime metadata batch result", metadb.ErrCorruptValue)
	}
	off := len(createChannelRuntimeMetaResultMagic)
	count := int(binary.BigEndian.Uint16(data[off : off+2]))
	off += 2
	if count == 0 || count > MaxCreateChannelRuntimeMetaBatchItems {
		return nil, fmt.Errorf("%w: create channel runtime metadata batch result count", metadb.ErrCorruptValue)
	}
	results := make([]CreateChannelRuntimeMetaBatchResult, 0, count)
	for i := 0; i < count; i++ {
		if len(data)-off < 15 {
			return nil, fmt.Errorf("%w: truncated create channel runtime metadata batch result", metadb.ErrCorruptValue)
		}
		result := CreateChannelRuntimeMetaBatchResult{
			HashSlot:    binary.BigEndian.Uint16(data[off : off+2]),
			ChannelType: int64(binary.BigEndian.Uint64(data[off+2 : off+10])),
		}
		switch data[off+10] {
		case 0:
		case 1:
			result.Created = true
		default:
			return nil, fmt.Errorf("%w: invalid create channel runtime metadata batch result value", metadb.ErrCorruptValue)
		}
		channelIDLen := int(binary.BigEndian.Uint32(data[off+11 : off+15]))
		off += 15
		if channelIDLen == 0 || channelIDLen > len(data)-off {
			return nil, fmt.Errorf("%w: invalid create channel runtime metadata batch result identity", metadb.ErrCorruptValue)
		}
		result.ChannelID = string(data[off : off+channelIDLen])
		off += channelIDLen
		results = append(results, result)
	}
	if off != len(data) {
		return nil, fmt.Errorf("%w: trailing create channel runtime metadata batch result", metadb.ErrCorruptValue)
	}
	return results, nil
}
