package clusternet

const (
	// MsgSlotRaft carries one Slot Raft message.
	MsgSlotRaft uint8 = 32 + iota
	// MsgSlotRaftBatch carries a batch of Slot Raft messages.
	MsgSlotRaftBatch
)

const (
	// RPCSlotForwardPropose forwards one Slot metadata proposal to the Slot leader.
	RPCSlotForwardPropose uint8 = 1 + iota
	// RPCChannelPull serves Channel follower pull requests.
	RPCChannelPull
	// RPCChannelAck serves Channel follower acknowledgements.
	RPCChannelAck
	// RPCChannelPullHint serves Channel pull hints.
	RPCChannelPullHint
	// RPCChannelNotify serves legacy Channel notify requests.
	RPCChannelNotify
	// RPCControlStateSync serves Controller state sync requests.
	RPCControlStateSync
	// RPCControlReportNode serves node report requests.
	RPCControlReportNode
	// RPCControlReportSlots serves Slot runtime report requests.
	RPCControlReportSlots
	// RPCChannelAppend forwards one Channel append request to the channel leader.
	RPCChannelAppend
	// RPCChannelAppendBatch forwards one Channel append batch request to the channel leader.
	RPCChannelAppendBatch
	// RPCControlRaft carries Controller Raft protocol messages.
	RPCControlRaft
	// RPCControlTaskResult serves Controller task result and progress writes.
	RPCControlTaskResult
	// RPCPresenceAuthority serves internal UID connection authority requests.
	RPCPresenceAuthority
	// RPCPresenceOwner serves internal owner-node connection actions.
	RPCPresenceOwner
	// RPCDeliveryPush serves internal owner-node delivery push batches.
	RPCDeliveryPush
	// RPCDeliveryFanout reserves the retired delivery-fanout service ID; do not reuse it.
	RPCDeliveryFanout
	// RPCChannelPullBatch serves grouped Channel follower pull requests.
	RPCChannelPullBatch
	// RPCChannelPullHintBatch serves grouped Channel pull hints.
	RPCChannelPullHintBatch
	// RPCChannelLastVisible serves routed Channel last-visible message reads.
	RPCChannelLastVisible
	// RPCReservedConversationDirectory keeps a removed development RPC number reserved.
	RPCReservedConversationDirectory
	// RPCChannelAuthoritySend serves internal SEND forwarding requests to the channel append authority.
	RPCChannelAuthoritySend
	// RPCManagerConnection serves internal owner-node manager connection inventory requests.
	RPCManagerConnection
	// RPCManagerLogs serves internal node-local manager distributed log reads.
	RPCManagerLogs
	// RPCManagerControllerRaft serves internal node-local manager Controller Raft operations.
	RPCManagerControllerRaft
	// RPCManagerSlotRaft serves internal node-local manager Slot Raft operations.
	RPCManagerSlotRaft
	// RPCManagerChannels serves internal node-local manager channel list reads.
	RPCManagerChannels
	// RPCManagerDBInspect serves internal node-local manager DB inspect reads.
	RPCManagerDBInspect
	// RPCManagerAppLogs serves internal selected-node ordinary application log reads.
	RPCManagerAppLogs
	// RPCManagerDiagnostics serves internal node-local diagnostics trace reads and tracking rules.
	RPCManagerDiagnostics
	// RPCManagerPlugins serves internal node-local manager plugin inventory reads.
	RPCManagerPlugins
	// RPCPluginBindingScan serves cluster Slot-leader plugin binding index scans.
	RPCPluginBindingScan
)

const (
	// RPCControlWrite serves generic Controller writes.
	RPCControlWrite uint8 = 64 + iota
	// RPCManagerMessageRetention serves internal manager message retention forwarding.
	RPCManagerMessageRetention
	// RPCNodeLifecycle serves internal seed join and readiness RPCs.
	RPCNodeLifecycle
	// RPCSlotStatus serves cluster Slot leader status snapshots.
	RPCSlotStatus
	// RPCManagerTaskAudit serves internal retained Controller task audit reads.
	RPCManagerTaskAudit
	// RPCChannelMigrationMeta serves cluster Slot-leader channel migration state reads.
	RPCChannelMigrationMeta
	// RPCMessageEventAppend forwards message event appends and compact state reads to the Slot leader.
	RPCMessageEventAppend
	// RPCManagerNodeConfig serves internal selected-node effective config reads.
	RPCManagerNodeConfig
	// RPCManagerLatestMessages serves node-local newest-message index reads.
	RPCManagerLatestMessages
	// RPCScheduledBackupMessages exports one bounded committed-message stream.
	RPCScheduledBackupMessages
	// RPCScheduledBackupSlot exports one complete logical Hash Slot.
	RPCScheduledBackupSlot
	// RPCScheduledBackupRepositoryProbe proves cross-node repository visibility.
	RPCScheduledBackupRepositoryProbe
	// RPCScheduledBackupRestore performs one node-local staged restore step.
	RPCScheduledBackupRestore
	// RPCOpsMCP serves token-free Manager-to-owner MCP forwarding and bounded pprof.
	RPCOpsMCP
	// RPCManagerGoroutines serves node-local managed goroutine snapshots.
	RPCManagerGoroutines
	// RPCSlotSubscriberMetadata serves Slot-leader subscriber set reads.
	RPCSlotSubscriberMetadata
	// RPCSlotChannelMetadata serves Slot-leader channel metadata point reads.
	RPCSlotChannelMetadata
	// RPCChannelConversationHeads serves one same-leader conversation-head batch.
	RPCChannelConversationHeads
	// RPCChannelCommittedReads serves one same-leader committed-message batch.
	RPCChannelCommittedReads
	// RPCSlotUserMembership serves Slot-leader ordinary and CMD membership reads.
	RPCSlotUserMembership
	// RPCSlotRuntimeMetadata serves Slot-leader Channel runtime metadata reads.
	RPCSlotRuntimeMetadata
	// RPCSlotPermissionMetadataBatch serves Slot-leader batched send-permission facts.
	RPCSlotPermissionMetadataBatch
	// RPCChannelQuorumExchange carries bounded quorum replication, probe, and repair batches.
	RPCChannelQuorumExchange
	// RPCSlotIdentityMetadata serves authoritative Slot-leader user and device reads.
	RPCSlotIdentityMetadata
	// RPCManagerNodeConfigDocument serves versioned redacted startup TOML documents.
	RPCManagerNodeConfigDocument
	// RPCSlotMessageUpdates serves bounded authoritative message-edit reads.
	RPCSlotMessageUpdates
	// RPCMessageUpdateHint delivers body-free edit hints to exact owner sessions.
	RPCMessageUpdateHint
	// RPCNodeSendPermissions multiplexes authoritative Slot permission reads per node.
	RPCNodeSendPermissions
	// RPCMessageEventDelivery delivers accepted stream events to exact owner sessions.
	RPCMessageEventDelivery
	// RPCChannelMQTTSource establishes source protection on the exact Channel leader.
	RPCChannelMQTTSource
	// RPCChannelMQTTReplay prepares bounded shared content on the current leader.
	RPCChannelMQTTReplay
	// RPCChannelMQTTCopy confirms independently derived current-voter shared content.
	RPCChannelMQTTCopy
	// RPCChannelMQTTAnchor admits a replay copy checkpoint through the leader reactor.
	RPCChannelMQTTAnchor
	// RPCChannelMQTTPlan reads a coherent source and accepted-prefix planning view.
	RPCChannelMQTTPlan
	// RPCChannelMQTTRepair transfers one independently anchored replay interval.
	RPCChannelMQTTRepair
	// RPCChannelMQTTRecovery executes one bounded target-owned replay recovery step.
	RPCChannelMQTTRecovery
	// RPCChannelMQTTRetirement admits whole-anchor retirement on the current leader.
	RPCChannelMQTTRetirement
	// RPCChannelMQTTRetirementSelection reads a bounded historical anchor page.
	RPCChannelMQTTRetirementSelection
	// RPCChannelMQTTConsumerRead serves bounded anchored consumer content.
	RPCChannelMQTTConsumerRead
	// RPCChannelWillReceipt reads retained publication proof under current authority.
	RPCChannelWillReceipt
	// RPCChannelMQTTOriginals plans and reads one bounded anchored page.
	RPCChannelMQTTOriginals
	// RPCMQTTWillDispatch seals body-free exact-node non-dispatch evidence.
	RPCMQTTWillDispatch
)

// MQTT metadata and owner services occupy new IDs; main already owns 91/92.
const (
	// RPCSlotMQTTMetadata serves bounded authoritative MQTT metadata reads.
	RPCSlotMQTTMetadata uint8 = 106 + iota
	// RPCMQTTOwner requests exact MQTT owner execution quiescence.
	RPCMQTTOwner
	// RPCPresenceControl proves capability and commits bounded Presence generations.
	RPCPresenceControl
	// RPCPersonDirectoryPrepare waits for source-owned person discovery preparation.
	RPCPersonDirectoryPrepare
	// RPCChannelReplicationControl answers the Channel replication capability
	// probe that gates one-way activation of authority promises. Older nodes do
	// not register it, so probing them fails closed.
	RPCChannelReplicationControl
	// RPCNodeMessageUpdates multiplexes bounded authoritative message-edit reads
	// for Slots led by the target node using a binary wire codec.
	RPCNodeMessageUpdates
	// RPCNodePermissionMetadataBatch multiplexes authoritative permission and
	// conversation metadata reads for Slots led by the target node.
	RPCNodePermissionMetadataBatch
	// RPCNodeRuntimeMetadataBatch multiplexes authoritative Channel runtime
	// metadata batch reads for Slots led by the target node.
	RPCNodeRuntimeMetadataBatch
	// RPCSlotAgentGroupRead serves bounded authoritative AgentGroup (12) policy and member reads.
	RPCSlotAgentGroupRead
	// RPCDeliveryPushBatch multiplexes coalesced remote owner-node delivery pushes
	// for one owner node using a compact binary batch wire codec.
	RPCDeliveryPushBatch
	// RPCChannelQuorumExchangeCompact carries bounded quorum replication, probe,
	// and repair batches with bitmask-compacted responses that omit zero branches.
	RPCChannelQuorumExchangeCompact
	// RPCNodeSendPermissionsBinary multiplexes authoritative Slot permission
	// reads per node using a compact bitmask binary wire codec (WSP1/WSp1).
	RPCNodeSendPermissionsBinary
)

func transportServiceAlias(serviceID uint8) string {
	switch serviceID {
	case RPCPersonDirectoryPrepare:
		return "person directory prepare"
	case RPCSlotAgentGroupRead:
		return "slot agent group read"
	case MsgSlotRaft:
		return "slot raft"
	case MsgSlotRaftBatch:
		return "slot raft batch"
	case RPCSlotForwardPropose:
		return "slot propose"
	case RPCChannelPull:
		return "channel pull"
	case RPCChannelAck:
		return "channel ack"
	case RPCChannelPullHint:
		return "channel pull hint"
	case RPCChannelNotify:
		return "channel notify"
	case RPCControlStateSync:
		return "controller state sync"
	case RPCControlReportNode:
		return "controller node report"
	case RPCControlReportSlots:
		return "slot runtime report"
	case RPCChannelAppend:
		return "channel append"
	case RPCChannelAppendBatch:
		return "channel append batch"
	case RPCControlRaft:
		return "controller raft"
	case RPCControlTaskResult:
		return "controller task result"
	case RPCPresenceAuthority:
		return "presence authority"
	case RPCPresenceOwner:
		return "presence owner action"
	case RPCDeliveryPush:
		return "delivery push"
	case RPCDeliveryPushBatch:
		return "delivery push batch"
	case RPCDeliveryFanout:
		return "delivery fanout"
	case RPCChannelPullBatch:
		return "channel pull batch"
	case RPCChannelPullHintBatch:
		return "channel pull hint batch"
	case RPCChannelLastVisible:
		return "channel last visible"
	case RPCReservedConversationDirectory:
		return "reserved conversation directory"
	case RPCChannelConversationHeads:
		return "channel conversation heads"
	case RPCChannelCommittedReads:
		return "channel committed reads"
	case RPCChannelAuthoritySend:
		return "send authority"
	case RPCManagerConnection:
		return "manager connections"
	case RPCManagerLogs:
		return "manager logs"
	case RPCManagerControllerRaft:
		return "manager controller raft"
	case RPCManagerSlotRaft:
		return "manager slot raft"
	case RPCManagerChannels:
		return "manager channels"
	case RPCManagerDBInspect:
		return "manager DB inspect"
	case RPCManagerAppLogs:
		return "manager app logs"
	case RPCManagerDiagnostics:
		return "manager diagnostics"
	case RPCManagerPlugins:
		return "manager plugins"
	case RPCManagerNodeConfigDocument:
		return "manager node config document"
	case RPCManagerNodeConfig:
		return "manager node config"
	case RPCManagerLatestMessages:
		return "manager latest messages"
	case RPCScheduledBackupMessages:
		return "scheduled backup messages"
	case RPCScheduledBackupSlot:
		return "scheduled backup slot"
	case RPCScheduledBackupRepositoryProbe:
		return "scheduled backup repository probe"
	case RPCScheduledBackupRestore:
		return "scheduled backup restore"
	case RPCOpsMCP:
		return "operations MCP"
	case RPCManagerMessageRetention:
		return "manager message retention"
	case RPCNodeLifecycle:
		return "node lifecycle"
	case RPCControlWrite:
		return "controller write"
	case RPCPluginBindingScan:
		return "plugin binding scan"
	case RPCSlotStatus:
		return "slot status"
	case RPCManagerTaskAudit:
		return "manager task audit"
	case RPCManagerGoroutines:
		return "manager goroutines"
	case RPCSlotSubscriberMetadata:
		return "slot subscriber metadata"
	case RPCSlotChannelMetadata:
		return "slot channel metadata"
	case RPCSlotUserMembership:
		return "slot user membership"
	case RPCSlotRuntimeMetadata:
		return "slot runtime metadata"
	case RPCSlotPermissionMetadataBatch:
		return "slot permission metadata batch"
	case RPCChannelQuorumExchange:
		return "channel quorum exchange"
	case RPCChannelQuorumExchangeCompact:
		return "channel quorum exchange compact"
	case RPCSlotIdentityMetadata:
		return "slot identity metadata"
	case RPCChannelMigrationMeta:
		return "channel migration meta"
	case RPCMessageEventAppend:
		return "message event append"
	case RPCSlotMessageUpdates:
		return "slot message updates"
	case RPCNodeSendPermissions:
		return "node send permissions"
	case RPCMessageUpdateHint:
		return "message update hint"
	case RPCSlotMQTTMetadata:
		return "slot mqtt metadata"
	case RPCPresenceControl:
		return "presence control"
	case RPCChannelReplicationControl:
		return "channel replication control"
	case RPCNodeMessageUpdates:
		return "node message updates"
	case RPCNodePermissionMetadataBatch:
		return "node permission metadata batch"
	case RPCNodeRuntimeMetadataBatch:
		return "node runtime metadata batch"
	case RPCMQTTOwner:
		return "mqtt owner"
	case RPCChannelMQTTSource:
		return "channel mqtt source"
	case RPCChannelMQTTCopy:
		return "channel mqtt copy"
	case RPCChannelMQTTAnchor:
		return "channel mqtt anchor"
	case RPCChannelMQTTRepair:
		return "channel mqtt repair"
	case RPCChannelMQTTRecovery:
		return "channel mqtt recovery"
	case RPCChannelMQTTRetirement:
		return "channel mqtt retirement"
	case RPCChannelMQTTRetirementSelection:
		return "channel mqtt retirement selection"
	case RPCChannelMQTTPlan:
		return "channel mqtt plan"
	case RPCChannelMQTTConsumerRead:
		return "channel mqtt consumer read"
	case RPCChannelWillReceipt:
		return "channel will receipt"
	case RPCChannelMQTTOriginals:
		return "channel mqtt originals"
	case RPCMQTTWillDispatch:
		return "mqtt will dispatch"
	case RPCChannelMQTTReplay:
		return "channel mqtt replay"
	case RPCMessageEventDelivery:
		return "message event delivery"
	case RPCNodeSendPermissionsBinary:
		return "node send permissions binary"
	default:
		return "unknown service"
	}
}
