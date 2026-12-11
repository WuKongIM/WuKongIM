package proxy

import (
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
)

var (
	permResultSlicePool        = readpool.NewSlicePool[PermissionMetadataReadResult](256)
	permSlotSlicePool          = readpool.NewSlicePool[permissionSlotSlice](256)
	runtimeMetaSlicePool       = readpool.NewSlicePool[metadb.ChannelRuntimeMeta](256)
	runtimeMetaPtrSlicePool    = readpool.NewSlicePool[*metadb.ChannelRuntimeMeta](256)
	runtimeMetaResultSlicePool = readpool.NewSlicePool[ChannelRuntimeMetaReadResult](256)
	runtimeMetaSlotSlicePool   = readpool.NewSlicePool[runtimeMetaSlotSlice](256)
	msgUpdatePageSlicePool     = readpool.NewSlicePool[metadb.MessageUpdatePage](256)
	msgUpdateReadSlicePool     = readpool.NewSlicePool[metadb.MessageUpdateRead](256)
	msgUpdateSlotBatchPool     = readpool.NewSlicePool[messageUpdateSlotBatch](256)
	membershipRowSlicePool     = readpool.NewSlicePool[metadb.UserChannelMembership](1024)
	slotIntSlicePool           = readpool.NewSlicePool[int](256)
)
