package meta

// HashSlot identifies one metadata hash-slot partition.
type HashSlot = uint16

// ChannelID identifies a channel in metadata rows and indexes.
type ChannelID struct {
	// ID is the channel identifier.
	ID string
	// Type is the channel type.
	Type int64
}

// MessageEventAppend describes one incoming message event projection update.
type MessageEventAppend struct {
	// ChannelID identifies the channel that owns the message.
	ChannelID string
	// ChannelType identifies the channel namespace.
	ChannelType int64
	// ClientMsgNo identifies the message inside the channel.
	ClientMsgNo string
	// EventID is the idempotency key for this event lane.
	EventID string
	// EventKey identifies the projected event lane for this message.
	EventKey string
	// EventType identifies the reducer transition to apply.
	EventType string
	// Visibility describes who can read the projected event state.
	Visibility string
	// OccurredAt records when the source event happened.
	OccurredAt int64
	// Payload stores the reducer payload for this event.
	Payload []byte
	// UpdatedAt records when the projection update was created.
	UpdatedAt int64
}

// MessageEventAppendResult reports the durable state after applying an event.
type MessageEventAppendResult struct {
	// ChannelID identifies the channel that owns the message.
	ChannelID string
	// ChannelType identifies the channel namespace.
	ChannelType int64
	// ClientMsgNo identifies the message inside the channel.
	ClientMsgNo string
	// EventID is the applied or idempotently observed event id.
	EventID string
	// EventKey identifies the projected event lane for this message.
	EventKey string
	// MsgEventSeq is the per-message event sequence after the append.
	MsgEventSeq uint64
	// Status is the projected lane status after the append.
	Status string
	// Mutated reports whether this invocation actually transitioned durable lane
	// state (true) rather than observing an already-applied idempotent or closed
	// terminal state (false).
	Mutated bool
	// State is the full projected lane state after the append.
	State MessageEventState
}

// MessageEventState stores one message event lane projection state.
type MessageEventState struct {
	// ChannelID identifies the channel that owns the message.
	ChannelID string
	// ChannelType identifies the channel namespace.
	ChannelType int64
	// ClientMsgNo identifies the message inside the channel.
	ClientMsgNo string
	// EventKey identifies the projected event lane for this message.
	EventKey string
	// Status records whether the event lane is open or terminal.
	Status string
	// LastMsgEventSeq is the latest per-message event sequence applied to this lane.
	LastMsgEventSeq uint64
	// LastEventID is the latest idempotency key applied to this lane.
	LastEventID string
	// LastEventType is the latest event type applied to this lane.
	LastEventType string
	// LastVisibility is the latest visibility associated with this lane.
	LastVisibility string
	// LastOccurredAt records when the latest source event happened.
	LastOccurredAt int64
	// SnapshotPayload stores the compact projected lane payload.
	SnapshotPayload []byte
	// EndReason stores the terminal close reason when provided.
	EndReason uint8
	// Error stores the terminal error message when provided.
	Error string
	// UpdatedAt records when this projection row was last updated.
	UpdatedAt int64
}

// MessageEventCursor stores the latest event sequence for one message.
type MessageEventCursor struct {
	// ChannelID identifies the channel that owns the message.
	ChannelID string
	// ChannelType identifies the channel namespace.
	ChannelType int64
	// ClientMsgNo identifies the message inside the channel.
	ClientMsgNo string
	// LastMsgEventSeq is the latest event sequence allocated for the message.
	LastMsgEventSeq uint64
	// UpdatedAt records when this cursor row was last advanced.
	UpdatedAt int64
}

// MessageEventApplied stores one applied event idempotency record for a message.
type MessageEventApplied struct {
	// ChannelID identifies the channel that owns the message.
	ChannelID string
	// ChannelType identifies the channel namespace.
	ChannelType int64
	// ClientMsgNo identifies the message inside the channel.
	ClientMsgNo string
	// EventID is the idempotency key observed for the message.
	EventID string
	// EventKey identifies the lane the event was applied to.
	EventKey string
	// MsgEventSeq is the message-level sequence assigned to the event.
	MsgEventSeq uint64
	// Status is the lane status immediately after the event was applied.
	Status string
	// UpdatedAt records when this idempotency row was created.
	UpdatedAt int64
}

// MessageEventMessageKey identifies all event lanes for one message.
type MessageEventMessageKey struct {
	// ChannelID identifies the channel that owns the message.
	ChannelID string
	// ChannelType identifies the channel namespace.
	ChannelType int64
	// ClientMsgNo identifies the message inside the channel.
	ClientMsgNo string
}

// ChannelKey identifies one channel in metadata APIs.
type ChannelKey struct {
	ChannelID   string
	ChannelType int64
}

const (
	// TableIDUser stores user token and device defaults.
	TableIDUser uint32 = 1
	// TableIDChannel stores channel flags and subscriber version.
	TableIDChannel uint32 = 2
	// TableIDChannelRuntimeMeta stores channel runtime routing metadata.
	TableIDChannelRuntimeMeta uint32 = 3
	// TableIDDevice stores per-device token state.
	TableIDDevice uint32 = 4
	// TableIDSubscriber stores channel subscribers.
	TableIDSubscriber uint32 = 5
	// TableIDConversation is reserved by the removed development-era conversation table.
	TableIDConversation uint32 = 6
	// TableIDCMDConversation is reserved by the development-era split CMD table and must not be reused.
	TableIDCMDConversation uint32 = 7
	// TableIDPluginBinding stores plugin user bindings.
	TableIDPluginBinding uint32 = 8
	// TableIDChannelMigration stores channel migration tasks.
	TableIDChannelMigration uint32 = 9
	// TableIDHashSlotMigration stores hash-slot migration tasks.
	TableIDHashSlotMigration uint32 = 10
	// TableIDUserChannelMembership stores UID-owned channel membership rows.
	TableIDUserChannelMembership uint32 = 11
	// TableIDChannelLatest stores channel-owned latest message projections.
	TableIDChannelLatest uint32 = 12
	// TableIDMessageEventState stores message event lane projection state.
	TableIDMessageEventState uint32 = 13
	// TableIDMessageEventCursor stores the latest event sequence per message.
	TableIDMessageEventCursor uint32 = 14
	// TableIDMessageEventApplied stores applied event idempotency records.
	TableIDMessageEventApplied uint32 = 15
	// TableIDUserCMDChannelMembership stores UID-owned command-channel discovery state.
	TableIDUserCMDChannelMembership uint32 = 16
	// TableIDPersonDirectoryTask stores durable person-channel directory projection work.
	TableIDPersonDirectoryTask uint32 = 17
	// TableIDMessageUpdate stores latest payload replacements and ordered indexes.
	TableIDMessageUpdate uint32 = 18
	// TableIDMessageUpdateHead stores per-channel edit progress and incarnation.
	TableIDMessageUpdateHead uint32 = 19
	// TableIDMessageUpdateRequest stores per-target edit idempotency results.
	TableIDMessageUpdateRequest uint32 = 20
	// TableIDMessageUpdatePending stores body-free notification checkpoints.
	TableIDMessageUpdatePending uint32 = 21
	// TableIDMQTTSession stores broker-scoped ClientID bindings and session fences.
	TableIDMQTTSession uint32 = 22
	// TableIDMQTTSubscription stores owner-fenced subscription intents and recovery stages.
	TableIDMQTTSubscription uint32 = 23
	// TableIDMQTTDeliveryCursor stores per-subscription source progress and backlog accounting.
	TableIDMQTTDeliveryCursor uint32 = 24
	// TableIDMQTTInflight stores only the bounded unacknowledged exchange window.
	TableIDMQTTInflight uint32 = 25
	// TableIDMQTTSourceBinding stores source-owned subscription projections.
	TableIDMQTTSourceBinding uint32 = 26
	// TableIDMQTTWill retains configuration, obligations and execution receipts.
	TableIDMQTTWill uint32 = 27
	// TableIDMQTTStorageLedger retains non-expiring cluster capacity grants.
	TableIDMQTTStorageLedger uint32 = 28
	// TableIDDeviceCredential stores per-(UID, DeviceFlag, DeviceID) token credentials.
	TableIDDeviceCredential uint32 = 29
	// TableIDAgentGroupPolicy stores per-channel guardrail policies for ChannelTypeAgentGroup (12).
	TableIDAgentGroupPolicy uint32 = 30
	// TableIDAgentGroupMember stores per-member orthogonal attributes for ChannelTypeAgentGroup (12).
	TableIDAgentGroupMember uint32 = 31
)

const (
	userPrimaryFamilyID uint16 = 0
	userPrimaryIndexID  uint16 = 1

	devicePrimaryFamilyID uint16 = 0
	devicePrimaryIndexID  uint16 = 1

	deviceCredentialPrimaryFamilyID uint16 = 0
	deviceCredentialPrimaryIndexID  uint16 = 1

	agentGroupPolicyPrimaryFamilyID uint16 = 0
	agentGroupPolicyPrimaryIndexID  uint16 = 1
	agentGroupMemberPrimaryFamilyID uint16 = 0
	agentGroupMemberPrimaryIndexID  uint16 = 1

	channelPrimaryFamilyID    uint16 = 0
	channelPrimaryIndexID     uint16 = 1
	channelIDIndexID          uint16 = 2
	channelActiveIndexID      uint16 = 3
	subscriberPrimaryFamilyID uint16 = 0
	subscriberPrimaryIndexID  uint16 = 1

	userChannelMembershipPrimaryFamilyID   uint16 = 0
	userChannelMembershipPrimaryIndexID    uint16 = 1
	userChannelMembershipActivationIndexID uint16 = 2

	userCMDChannelMembershipPrimaryFamilyID uint16 = 0
	userCMDChannelMembershipPrimaryIndexID  uint16 = 1

	channelLatestPrimaryFamilyID uint16 = 0
	channelLatestPrimaryIndexID  uint16 = 1

	messageEventStatePrimaryFamilyID uint16 = 0
	messageEventStatePrimaryIndexID  uint16 = 1

	messageEventCursorPrimaryFamilyID uint16 = 0
	messageEventCursorPrimaryIndexID  uint16 = 1

	messageEventAppliedPrimaryFamilyID uint16 = 0
	messageEventAppliedPrimaryIndexID  uint16 = 1

	conversationPrimaryIndexID uint16 = 1
	conversationActiveIndexID  uint16 = 2

	systemIDSnapshot    uint16 = 1
	systemIDSlotApplied uint16 = 2
	// systemIDSlotRestorePending fences incomplete startup installs outside hash-slot snapshots.
	systemIDSlotRestorePending uint16 = 3
)
