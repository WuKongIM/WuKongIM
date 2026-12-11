package proxy

import (
	"context"
	"fmt"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

// MembershipReadBatchMaxKeys bounds the UID-owned point-read batch and wire payload cardinality.
const MembershipReadBatchMaxKeys = 200

// GetUserChannelMemberships reads exact keys from the current UID Slot leader.
// Only found rows are returned, once per identity; absence never masks a read error.
// It neither scans the directory nor creates membership or channel runtimes.
func (s *Store) GetUserChannelMemberships(ctx context.Context, uid string, keys []metadb.ChannelKey) ([]metadb.UserChannelMembership, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return []metadb.UserChannelMembership{}, nil
	}
	if err := validateMembershipBatch(uid, keys); err != nil {
		return nil, err
	}
	if s == nil || s.cluster == nil || s.db == nil {
		return nil, fmt.Errorf("metastore: membership batch store not ready")
	}
	slotID := s.cluster.SlotForKey(uid)
	if s.shouldServeSlotLocally(slotID) {
		return s.readMembershipBatchLocal(ctx, uid, keys)
	}
	resp, err := s.callMembershipRPC(ctx, slotID, membershipRPCRequest{Op: membershipRPCGetBatch, SlotID: uint64(slotID), UID: uid, Keys: keys})
	if err != nil {
		return nil, err
	}
	if resp.Status != rpcStatusOK {
		return nil, fmt.Errorf("metastore: unexpected membership batch status %q", resp.Status)
	}
	if err := validateMembershipBatchRows(uid, keys, resp.Memberships); err != nil {
		return nil, err
	}
	return resp.Memberships, nil
}

func validateMembershipBatch(uid string, keys []metadb.ChannelKey) error {
	if uid == "" || len(keys) == 0 || len(keys) > MembershipReadBatchMaxKeys {
		return metadb.ErrInvalidArgument
	}
	for _, key := range keys {
		if key.ChannelID == "" || key.ChannelType <= 0 || key.ChannelType > 255 {
			return metadb.ErrInvalidArgument
		}
	}
	return nil
}

func validateMembershipBatchRows(uid string, keys []metadb.ChannelKey, rows []metadb.UserChannelMembership) error {
	if len(keys) <= 256 {
		return validateMembershipBatchRowsStack(uid, keys, rows)
	}
	remaining := make(map[metadb.ChannelKey]struct{}, len(keys))
	for _, key := range keys {
		remaining[key] = struct{}{}
	}
	for _, row := range rows {
		key := metadb.ChannelKey{ChannelID: row.ChannelID, ChannelType: row.ChannelType}
		if _, ok := remaining[key]; !ok || row.UID != uid {
			return fmt.Errorf("metastore: mismatched or duplicate membership batch result")
		}
		delete(remaining, key)
	}
	return nil
}

func validateMembershipBatchRowsStack(uid string, keys []metadb.ChannelKey, rows []metadb.UserChannelMembership) error {
	var (
		table   [512]uint16
		uniq    [256]metadb.ChannelKey
		matched [256]bool
	)
	const mask = uint64(len(table) - 1)
	uniqCount := 0
	for _, key := range keys {
		h := hashProxyChannelKey(key) & mask
		for {
			slot := table[h]
			if slot == 0 {
				uniq[uniqCount] = key
				uniqCount++
				table[h] = uint16(uniqCount)
				break
			}
			if uniq[slot-1] == key {
				break
			}
			h = (h + 1) & mask
		}
	}
	for _, row := range rows {
		if row.UID != uid {
			return fmt.Errorf("metastore: mismatched or duplicate membership batch result")
		}
		key := metadb.ChannelKey{ChannelID: row.ChannelID, ChannelType: row.ChannelType}
		h := hashProxyChannelKey(key) & mask
		found := false
		for {
			slot := table[h]
			if slot == 0 {
				break
			}
			idx := slot - 1
			if uniq[idx] == key {
				if matched[idx] {
					return fmt.Errorf("metastore: mismatched or duplicate membership batch result")
				}
				matched[idx] = true
				found = true
				break
			}
			h = (h + 1) & mask
		}
		if !found {
			return fmt.Errorf("metastore: mismatched or duplicate membership batch result")
		}
	}
	return nil
}

func hashProxyChannelKey(key metadb.ChannelKey) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64) ^ uint64(key.ChannelType)
	h *= prime64
	for i := 0; i < len(key.ChannelID); i++ {
		h ^= uint64(key.ChannelID[i])
		h *= prime64
	}
	return h
}

func (s *Store) readMembershipBatchLocal(ctx context.Context, uid string, keys []metadb.ChannelKey) ([]metadb.UserChannelMembership, error) {
	if err := validateMembershipBatch(uid, keys); err != nil {
		return nil, err
	}
	shard := s.db.MetaDB().HashSlot(metadb.HashSlot(hashSlotForKey(s.cluster, uid)))
	return shard.GetUserChannelMemberships(ctx, uid, keys)
}
