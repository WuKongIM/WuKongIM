package message

import (
	"context"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
)

var (
	syncBatchErrSlicePool       = readpool.NewSlicePool[error](256)
	syncBatchChannelIDSlicePool = readpool.NewSlicePool[ChannelID](256)
	syncBatchIntSlicePool       = readpool.NewSlicePool[int](256)
)

// prepareSyncBatch uses request-scoped authority batches when both fact ports
// support them. It preserves input-order failures and never starts message reads
// until every fact read joins. Optional point-only adapters retain bounded reads.
func (a *App) prepareSyncBatch(ctx context.Context, uid string, items []SyncChannelMessagesQuery, prepared []preparedSyncChannelMessages) []error {
	lease := readpool.FromContext(ctx)
	errs := syncBatchErrSlicePool.MakeLen(lease, len(items))
	memberships, batchMemberships := a.memberships.(SyncMembershipBatchStore)
	channels, batchChannels := a.channelState.(SyncChannelStateBatchStore)
	if !batchMemberships || (a.channelState != nil && !batchChannels) {
		runMessageBatchWorkers(goruntimeregistry.TaskMessagePermissionBatch, len(items), maxSyncPermissionWorkers, func(i int) {
			if err := ctx.Err(); err != nil {
				errs[i] = err
				return
			}
			item := items[i]
			item.LoginUID = uid
			prepared[i], errs[i] = a.prepareSyncChannelMessages(ctx, item)
		})
		return errs
	}
	type threadSyncState struct {
		itemIndex  int
		threadID   string
		authTarget ChannelID
		rootMsgID  uint64
		membership metadb.UserChannelMembership
	}
	keys := syncBatchChannelIDSlicePool.MakeCap(lease, len(items))
	indexes := syncBatchIntSlicePool.MakeCap(lease, len(items))
	var (
		threadStates     []threadSyncState
		threadStateByIdx map[int]int
	)
	for i, item := range items {
		item.LoginUID = uid
		normalized, normErr := a.normalizeSyncChannelMessages(item)
		if normErr != nil {
			errs[i] = normErr
			continue
		}
		authTarget, rootMsgID, isThread, targetErr := threadParentTarget(normalized.ChannelID, item.ChannelType)
		if targetErr != nil {
			errs[i] = targetErr
			continue
		}
		keys = append(keys, authTarget)
		indexes = append(indexes, i)
		if isThread {
			if threadStateByIdx == nil {
				threadStateByIdx = make(map[int]int, 4)
			}
			threadStateByIdx[i] = len(threadStates)
			threadStates = append(threadStates, threadSyncState{
				itemIndex:  i,
				threadID:   normalized.ChannelID,
				authTarget: authTarget,
				rootMsgID:  rootMsgID,
			})
		}
	}
	if len(keys) == 0 {
		return errs
	}
	facts, err := memberships.GetUserChannelMemberships(ctx, uid, keys)
	if err == nil && len(facts) != len(keys) {
		err = ErrSyncBatchResultMismatch
	}
	if err != nil {
		for _, i := range indexes {
			errs[i] = err
		}
		return errs
	}
	channelKeys := syncBatchChannelIDSlicePool.MakeCap(lease, len(keys))
	channelIndexes := syncBatchIntSlicePool.MakeCap(lease, len(keys))
	for j, i := range indexes {
		if facts[j].Err != nil {
			errs[i] = facts[j].Err
			continue
		}
		authTarget := keys[j]
		membership, found, fbErr := a.fallbackAgentGroupReadMembership(ctx, uid, authTarget, facts[j].Membership, facts[j].Found)
		if fbErr != nil {
			errs[i] = fbErr
			continue
		}
		authQuery := items[i]
		authQuery.LoginUID = uid
		authQuery.ChannelID = authTarget.ID
		authQuery.ChannelType = authTarget.Type
		prepared[i], errs[i] = prepareSyncMembership(authQuery, membership, found)
		if threadStateByIdx != nil {
			if tPos, ok := threadStateByIdx[i]; ok {
				threadStates[tPos].membership = membership
			}
		}
		if errs[i] == nil && !prepared[i].empty {
			channelKeys = append(channelKeys, authTarget)
			channelIndexes = append(channelIndexes, i)
		}
	}
	if a.channelState != nil && len(channelKeys) > 0 {
		states, err := channels.GetChannelsForMessagePull(ctx, channelKeys)
		if err == nil && len(states) != len(channelKeys) {
			err = ErrSyncBatchResultMismatch
		}
		for j, i := range channelIndexes {
			if err != nil {
				errs[i] = err
			} else {
				errs[i] = validateSyncChannelState(states[j].Channel, states[j].Err)
			}
		}
	}
	if len(threadStates) == 0 {
		return errs
	}
	var (
		threadItemIndexes []int
		threadRootKeys    []threadRootCacheKey
	)
	for _, st := range threadStates {
		i := st.itemIndex
		if errs[i] != nil || prepared[i].empty {
			continue
		}
		if floor := visibilityFloorFromMembership(st.membership); floor > 0 {
			threadItemIndexes = append(threadItemIndexes, i)
			threadRootKeys = append(threadRootKeys, threadRootCacheKey{
				parentID:      st.authTarget.ID,
				parentType:    st.authTarget.Type,
				rootMessageID: st.rootMsgID,
			})
			continue
		}
		prepared[i].query.ChannelID = ChannelID{ID: st.threadID, Type: channelTypeThread}
		prepared[i].query.MinSeq = 1
	}
	if len(threadRootKeys) > 0 {
		seqs, visibleList, rootErrs := a.resolveThreadRootSeqBatch(ctx, threadRootKeys, 0)
		for tIdx, i := range threadItemIndexes {
			if rootErrs[tIdx] != nil {
				errs[i] = rootErrs[tIdx]
				continue
			}
			st := threadStates[threadStateByIdx[i]]
			floor := visibilityFloorFromMembership(st.membership)
			if !visibleList[tIdx] || seqs[tIdx] <= floor {
				prepared[i].empty = true
				continue
			}
			prepared[i].query.ChannelID = ChannelID{ID: st.threadID, Type: channelTypeThread}
			prepared[i].query.MinSeq = 1
		}
	}
	return errs
}
