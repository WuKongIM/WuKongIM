package fsm

import (
	"bytes"
	"fmt"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

const cmdTypeUpsertUserChannelMembershipBatch uint8 = 69

// MaxUserChannelMembershipBatchItems bounds one physical-Slot membership
// projection command across its owned logical shards.
const MaxUserChannelMembershipBatchItems = MaxPersonDirectoryBatchItems

type upsertUserChannelMembershipBatchCmd struct {
	items []UserChannelMembershipBatchItem
}

func (c *upsertUserChannelMembershipBatchCmd) apply(wb *metadb.WriteBatch, _ uint16) error {
	for _, item := range c.items {
		if err := wb.UpsertUserChannelMembership(item.HashSlot, item.Membership); err != nil {
			return err
		}
	}
	return nil
}

// applyForHashSlot replays only the migrating shard from a multi-shard proposal.
func (c *upsertUserChannelMembershipBatchCmd) applyForHashSlot(wb *metadb.WriteBatch, hashSlot uint16) error {
	for _, item := range c.items {
		if item.HashSlot == hashSlot {
			if err := wb.UpsertUserChannelMembership(hashSlot, item.Membership); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *upsertUserChannelMembershipBatchCmd) applyHashSlots(uint16) []uint16 {
	return membershipBatchHashSlots(c.items)
}

// EncodeUpsertUserChannelMembershipBatchCommandChecked canonicalizes bounded
// upserts without changing source-version, personal-state or rejoin semantics.
// Every embedded HashSlot must belong to the proposed physical Slot.
func EncodeUpsertUserChannelMembershipBatchCommandChecked(items []UserChannelMembershipBatchItem) ([]byte, error) {
	canonical, err := canonicalMembershipBatch(items)
	if err != nil {
		return nil, err
	}
	total := headerSize
	for i := range canonical {
		item := &canonical[i]
		if len(item.Membership.UID) > maxPersonDirectoryBatchBytes || len(item.Membership.ChannelID) > maxPersonDirectoryBatchBytes {
			return nil, metadb.ErrInvalidArgument
		}
		entrySize := 2 + encodedUserChannelMembershipEntrySize(item.Membership, true)
		if total+tlvOverhead+entrySize > maxPersonDirectoryBatchBytes {
			return nil, metadb.ErrInvalidArgument
		}
		total += tlvOverhead + entrySize
	}
	buf := make([]byte, 0, total)
	buf = append(buf, commandVersion, cmdTypeUpsertUserChannelMembershipBatch)
	return appendUserChannelMembershipBatchBody(buf, canonical), nil
}

func decodeUpsertUserChannelMembershipBatch(data []byte) (command, error) {
	items, err := decodeMembershipBatchEntries(data)
	if err != nil {
		return nil, err
	}
	canonical, err := canonicalizeMembershipBatchInPlace(items)
	if err != nil {
		return nil, err
	}
	bodySize := 0
	for i := range canonical {
		item := &canonical[i]
		if len(item.Membership.UID) > maxPersonDirectoryBatchBytes || len(item.Membership.ChannelID) > maxPersonDirectoryBatchBytes {
			return nil, metadb.ErrInvalidArgument
		}
		entrySize := 2 + encodedUserChannelMembershipEntrySize(item.Membership, true)
		if headerSize+bodySize+tlvOverhead+entrySize > maxPersonDirectoryBatchBytes {
			return nil, metadb.ErrInvalidArgument
		}
		bodySize += tlvOverhead + entrySize
	}
	if bodySize != len(data) {
		return nil, fmt.Errorf("%w: non-canonical membership upsert batch", metadb.ErrCorruptValue)
	}
	sc := borrowCanonicalBatchScratch(bodySize)
	sc.buf = appendUserChannelMembershipBatchBody(sc.buf[:0], canonical)
	equal := bytes.Equal(data, sc.buf)
	releaseCanonicalBatchScratch(sc)
	if !equal {
		return nil, fmt.Errorf("%w: non-canonical membership upsert batch", metadb.ErrCorruptValue)
	}
	return &upsertUserChannelMembershipBatchCmd{items: canonical}, nil
}
