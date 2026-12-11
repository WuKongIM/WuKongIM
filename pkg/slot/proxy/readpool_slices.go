package proxy

import (
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
)

var (
	permResultSlicePool           = readpool.NewSlicePool[PermissionMetadataReadResult](256)
	permReadSlicePool             = readpool.NewSlicePool[PermissionMetadataRead](256)
	permSlotSlicePool             = readpool.NewSlicePool[permissionSlotSlice](256)
	permSlotReqSlicePool          = readpool.NewSlicePool[nodePermissionBatchSlotRequest](256)
	permSlotReplySlicePool        = readpool.NewSlicePool[nodePermissionBatchSlotReply](256)
	channelKeySlicePool           = readpool.NewSlicePool[metadb.ChannelKey](256)
	runtimeMetaSlicePool          = readpool.NewSlicePool[metadb.ChannelRuntimeMeta](256)
	runtimeMetaPtrSlicePool       = readpool.NewSlicePool[*metadb.ChannelRuntimeMeta](256)
	runtimeMetaResultSlicePool    = readpool.NewSlicePool[ChannelRuntimeMetaReadResult](256)
	runtimeMetaSlotSlicePool      = readpool.NewSlicePool[runtimeMetaSlotSlice](256)
	runtimeMetaSlotReqSlicePool   = readpool.NewSlicePool[nodeRuntimeMetaBatchSlotRequest](256)
	runtimeMetaSlotReplySlicePool = readpool.NewSlicePool[nodeRuntimeMetaBatchSlotReply](256)
	msgUpdatePageSlicePool        = readpool.NewSlicePool[metadb.MessageUpdatePage](256)
	msgUpdateReadSlicePool        = readpool.NewSlicePool[metadb.MessageUpdateRead](256)
	msgUpdateSlotBatchPool        = readpool.NewSlicePool[messageUpdateSlotBatch](256)
	msgUpdateSlotReqSlicePool     = readpool.NewSlicePool[nodeMessageUpdateSlotRequest](256)
	msgUpdateSlotReplySlicePool   = readpool.NewSlicePool[nodeMessageUpdateSlotReply](256)
	msgUpdateSlotCheckSlicePool   = readpool.NewSlicePool[messageUpdateSlotCheck](64)
	msgUpdateItemSlicePool        = readpool.NewSlicePool[metadb.MessageUpdate](256)
	membershipRowSlicePool        = readpool.NewSlicePool[metadb.UserChannelMembership](1024)
	slotIDSlicePool               = readpool.NewSlicePool[multiraft.SlotID](64)
	slotIntSlicePool              = readpool.NewSlicePool[int](256)
	slotUint16SlicePool           = readpool.NewSlicePool[uint16](256)
	slotUint64SlicePool           = readpool.NewSlicePool[uint64](2048)
)
