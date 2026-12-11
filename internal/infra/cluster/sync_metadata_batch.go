package cluster

import (
	"context"
	"fmt"
	messageusecase "github.com/WuKongIM/WuKongIM/internal/usecase/message"
	clusterpkg "github.com/WuKongIM/WuKongIM/pkg/cluster"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
	slotproxy "github.com/WuKongIM/WuKongIM/pkg/slot/proxy"
)

var (
	syncMembershipResultSlicePool   = readpool.NewSlicePool[messageusecase.SyncMembershipReadResult](256)
	syncChannelStateResultSlicePool = readpool.NewSlicePool[messageusecase.SyncChannelStateReadResult](256)
	infraChannelKeySlicePool        = readpool.NewSlicePool[metadb.ChannelKey](256)
	infraPermReadSlicePool          = readpool.NewSlicePool[slotproxy.PermissionMetadataRead](256)
)

type messageMembershipBatchNode interface {
	GetUserChannelMemberships(context.Context, string, []metadb.ChannelKey) ([]metadb.UserChannelMembership, error)
}

// GetUserChannelMemberships maps exact UID-owned rows to aligned usecase results.
// Missing rows remain explicit; transport/storage failures never become absence.
func (s *MessageMembershipStore) GetUserChannelMemberships(ctx context.Context, uid string, ids []messageusecase.ChannelID) ([]messageusecase.SyncMembershipReadResult, error) {
	if len(ids) > slotproxy.MembershipReadBatchMaxKeys {
		return nil, metadb.ErrInvalidArgument
	}
	lease := readpool.FromContext(ctx)
	results := syncMembershipResultSlicePool.MakeLen(lease, len(ids))
	if len(ids) == 0 {
		return results, nil
	}
	if s == nil || s.node == nil {
		return nil, messageusecase.ErrSyncMembershipRequired
	}
	batch, ok := s.node.(messageMembershipBatchNode)
	if !ok {
		for i, id := range ids {
			results[i].Membership, results[i].Found, results[i].Err = s.GetUserChannelMembership(ctx, uid, id.ID, int64(id.Type))
		}
		return results, nil
	}
	keys := infraChannelKeySlicePool.MakeLen(lease, len(ids))
	for i, id := range ids {
		keys[i] = metadb.ChannelKey{ChannelID: id.ID, ChannelType: int64(id.Type)}
	}
	rows, err := batch.GetUserChannelMemberships(ctx, uid, keys)
	if err != nil {
		return nil, err
	}
	// Fast path: when every requested unique channel returned in input order
	// (standard conversation sync), avoid allocating the key-position map.
	if len(rows) == len(ids) && membershipBatchRowsAlignedAndUnique(uid, ids, rows) {
		for i, row := range rows {
			results[i] = messageusecase.SyncMembershipReadResult{Membership: row, Found: true}
		}
		return results, nil
	}
	firstPos := make(map[metadb.ChannelKey]int, len(ids))
	var dupPos map[metadb.ChannelKey][]int
	for i, key := range keys {
		if _, exists := firstPos[key]; !exists {
			firstPos[key] = i
		} else {
			if dupPos == nil {
				dupPos = make(map[metadb.ChannelKey][]int, 4)
			}
			dupPos[key] = append(dupPos[key], i)
		}
	}
	for _, row := range rows {
		key := metadb.ChannelKey{ChannelID: row.ChannelID, ChannelType: row.ChannelType}
		first, ok := firstPos[key]
		if !ok || row.UID != uid {
			return nil, messageusecase.ErrSyncBatchResultMismatch
		}
		results[first] = messageusecase.SyncMembershipReadResult{Membership: row, Found: true}
		if dupPos != nil {
			for _, i := range dupPos[key] {
				results[i] = messageusecase.SyncMembershipReadResult{Membership: row, Found: true}
			}
		}
		delete(firstPos, key)
	}
	return results, nil
}

func membershipBatchRowsAlignedAndUnique(uid string, ids []messageusecase.ChannelID, rows []metadb.UserChannelMembership) bool {
	if len(ids) > 256 {
		return false
	}
	var seen [512]uint16
	for i, id := range ids {
		row := rows[i]
		if row.UID != uid || row.ChannelID != id.ID || row.ChannelType != int64(id.Type) {
			return false
		}
		h := hashSyncChannelID(id) & uint64(len(seen)-1)
		for {
			slot := seen[h]
			if slot == 0 {
				seen[h] = uint16(i + 1)
				break
			}
			if ids[slot-1] == id {
				return false
			}
			h = (h + 1) & uint64(len(seen)-1)
		}
	}
	return true
}

func hashSyncChannelID(id messageusecase.ChannelID) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64) ^ uint64(id.Type)
	h *= prime64
	for i := 0; i < len(id.ID); i++ {
		h ^= uint64(id.ID[i])
		h *= prime64
	}
	return h
}

// GetChannelsForMessagePull reuses Slot-grouped raw metadata reads, bypassing
// the SEND permission cache and preserving item-scoped authority failures.
func (s *ChannelMetadataStore) GetChannelsForMessagePull(ctx context.Context, ids []messageusecase.ChannelID) ([]messageusecase.SyncChannelStateReadResult, error) {
	if len(ids) > slotproxy.MembershipReadBatchMaxKeys {
		return nil, metadb.ErrInvalidArgument
	}
	lease := readpool.FromContext(ctx)
	results := syncChannelStateResultSlicePool.MakeLen(lease, len(ids))
	if len(ids) == 0 {
		return results, nil
	}
	if s == nil || s.node == nil {
		return nil, clusterpkg.ErrRouteNotReady
	}
	batch, ok := s.node.(AuthoritativePermissionBatchNode)
	if !ok {
		for i, id := range ids {
			results[i].Channel, results[i].Err = s.GetChannelForMessagePull(ctx, id.ID, int64(id.Type))
		}
		return results, nil
	}
	reads := infraPermReadSlicePool.MakeLen(lease, len(ids))
	for i, id := range ids {
		reads[i] = slotproxy.PermissionMetadataRead{Kind: slotproxy.PermissionMetadataReadChannel, ChannelID: id.ID, ChannelType: int64(id.Type)}
	}
	facts := batch.ReadPermissionMetadataBatchAuthoritative(ctx, reads)
	if len(facts) != len(ids) {
		return nil, messageusecase.ErrSyncBatchResultMismatch
	}
	for i, fact := range facts {
		results[i] = messageusecase.SyncChannelStateReadResult{Channel: fact.Channel, Err: fact.Err}
		if fact.Err == nil {
			if !fact.Found {
				results[i].Err = metadb.ErrNotFound
			} else if fact.Channel.ChannelID != ids[i].ID || fact.Channel.ChannelType != int64(ids[i].Type) {
				return nil, fmt.Errorf("channel metadata: mismatched batch identity")
			}
		}
	}
	return results, nil
}

var _ messageusecase.SyncMembershipBatchStore = (*MessageMembershipStore)(nil)
var _ messageusecase.SyncChannelStateBatchStore = (*ChannelMetadataStore)(nil)
