package message

import (
	"context"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
)

// prepareSyncBatch uses request-scoped authority batches when both fact ports
// support them. It preserves input-order failures and never starts message reads
// until every fact read joins. Optional point-only adapters retain bounded reads.
func (a *App) prepareSyncBatch(ctx context.Context, uid string, items []SyncChannelMessagesQuery, prepared []preparedSyncChannelMessages) []error {
	errs := make([]error, len(items))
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
	type syncBatchItemState struct {
		normalized SyncChannelMessagesQuery
		authTarget ChannelID
		rootMsgID  uint64
		isThread   bool
		membership metadb.UserChannelMembership
	}
	itemStates := make([]syncBatchItemState, len(items))
	keys := make([]ChannelID, 0, len(items))
	indexes := make([]int, 0, len(items))
	for i, item := range items {
		item.LoginUID = uid
		itemStates[i].normalized, errs[i] = a.normalizeSyncChannelMessages(item)
		if errs[i] == nil {
			itemStates[i].authTarget, itemStates[i].rootMsgID, itemStates[i].isThread, errs[i] = threadParentTarget(itemStates[i].normalized.ChannelID, item.ChannelType)
		}
		if errs[i] == nil {
			keys = append(keys, itemStates[i].authTarget)
			indexes = append(indexes, i)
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
	channelKeys := make([]ChannelID, 0, len(keys))
	channelIndexes := make([]int, 0, len(keys))
	for j, i := range indexes {
		if facts[j].Err != nil {
			errs[i] = facts[j].Err
			continue
		}
		membership, found, fbErr := a.fallbackAgentGroupReadMembership(ctx, uid, itemStates[i].authTarget, facts[j].Membership, facts[j].Found)
		if fbErr != nil {
			errs[i] = fbErr
			continue
		}
		authQuery := itemStates[i].normalized
		authQuery.ChannelID = itemStates[i].authTarget.ID
		authQuery.ChannelType = itemStates[i].authTarget.Type
		prepared[i], errs[i] = prepareSyncMembership(authQuery, membership, found)
		itemStates[i].membership = membership
		if errs[i] == nil && !prepared[i].empty {
			channelKeys = append(channelKeys, keys[j])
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
	var (
		threadItemIndexes []int
		threadRootKeys    []threadRootCacheKey
	)
	for _, i := range channelIndexes {
		if errs[i] != nil || !itemStates[i].isThread || prepared[i].empty {
			continue
		}
		st := itemStates[i]
		if floor := visibilityFloorFromMembership(st.membership); floor > 0 {
			threadItemIndexes = append(threadItemIndexes, i)
			threadRootKeys = append(threadRootKeys, threadRootCacheKey{
				parentID:      st.authTarget.ID,
				parentType:    st.authTarget.Type,
				rootMessageID: st.rootMsgID,
			})
			continue
		}
		prepared[i].query.ChannelID = ChannelID{ID: st.normalized.ChannelID, Type: channelTypeThread}
		prepared[i].query.MinSeq = 1
	}
	if len(threadRootKeys) > 0 {
		seqs, visibleList, rootErrs := a.resolveThreadRootSeqBatch(ctx, threadRootKeys, 0)
		for tIdx, i := range threadItemIndexes {
			if rootErrs[tIdx] != nil {
				errs[i] = rootErrs[tIdx]
				continue
			}
			floor := visibilityFloorFromMembership(itemStates[i].membership)
			if !visibleList[tIdx] || seqs[tIdx] <= floor {
				prepared[i].empty = true
				continue
			}
			prepared[i].query.ChannelID = ChannelID{ID: itemStates[i].normalized.ChannelID, Type: channelTypeThread}
			prepared[i].query.MinSeq = 1
		}
	}
	return errs
}
