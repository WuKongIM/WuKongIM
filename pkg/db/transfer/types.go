package transfer

import (
	"errors"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

const (
	bundleFormat  = "wkdb-import-bundle"
	bundleVersion = 1
)

var (
	// ErrInvalidBundle reports that an import bundle cannot be loaded or trusted.
	ErrInvalidBundle = errors.New("invalid import bundle")
	// ErrValidation reports that a decoded import bundle failed semantic validation.
	ErrValidation = errors.New("import bundle validation failed")
)

// FileKind identifies the logical WKDB data set stored in a bundle file.
type FileKind string

const (
	// FileKindMetaUsers stores user metadata rows.
	FileKindMetaUsers FileKind = "meta.users"
	// FileKindMetaDevices stores user device metadata rows.
	FileKindMetaDevices FileKind = "meta.devices"
	// FileKindMetaChannels stores channel metadata rows.
	FileKindMetaChannels FileKind = "meta.channels"
	// FileKindMetaSubscribers stores channel subscriber rows.
	FileKindMetaSubscribers FileKind = "meta.subscribers"
	// FileKindMetaSubscriberSequences retains per-Slot join allocation high water.
	FileKindMetaSubscriberSequences FileKind = "meta.subscriber_sequences"
	// FileKindMetaUserChannelMemberships stores user-to-channel membership rows.
	FileKindMetaUserChannelMemberships FileKind = "meta.user_channel_memberships"
	// FileKindMetaUserCMDChannelMemberships stores user-to-command-channel bindings.
	FileKindMetaUserCMDChannelMemberships FileKind = "meta.user_cmd_channel_memberships"
	// FileKindMetaChannelLatest stores latest channel message projection rows.
	FileKindMetaChannelLatest FileKind = "meta.channel_latest"
	// FileKindMetaPersonDirectoryTasks stores durable pending person-directory projections.
	FileKindMetaPersonDirectoryTasks FileKind = "meta.person_directory_tasks"
	// FileKindMetaMessageUpdates preserves all four exact message-edit projections.
	FileKindMetaMessageUpdates FileKind = "meta.message_updates"
	// FileKindMetaAgentGroupPolicies stores ChannelTypeAgentGroup (12) guardrail policy rows.
	FileKindMetaAgentGroupPolicies FileKind = "meta.agent_group_policies"
	// FileKindMetaAgentGroupMembers stores ChannelTypeAgentGroup (12) orthogonal member attribute rows.
	FileKindMetaAgentGroupMembers FileKind = "meta.agent_group_members"
	// FileKindMessageChannels stores message channel index rows.
	FileKindMessageChannels FileKind = "message.channels"
	// FileKindMessageMessages stores message log rows.
	FileKindMessageMessages FileKind = "message.messages"
)

// Manifest describes the files and invariants for a WKDB import bundle.
type Manifest struct {
	// Format is the bundle format identifier and must equal wkdb-import-bundle.
	Format string `json:"format"`
	// Version is the manifest schema version and must equal 1.
	Version int `json:"version"`
	// HashSlotCount is the number of hash slots used when the bundle was exported.
	HashSlotCount int `json:"hash_slot_count"`
	// Files lists the data files included in the bundle.
	Files []FileEntry `json:"files"`
}

// FileEntry describes one verified data file inside an import bundle.
type FileEntry struct {
	// Path is the clean relative path to the file inside the bundle root.
	Path string `json:"path"`
	// Kind identifies the logical WKDB data set contained by the file.
	Kind FileKind `json:"kind"`
	// Rows is the number of JSONL rows expected in the file.
	Rows int64 `json:"rows"`
	// SHA256 is the lowercase hex-encoded SHA256 checksum of the file bytes.
	SHA256 string `json:"sha256"`
}

// ImportOptions controls how a verified WKDB import bundle is validated or applied.
type ImportOptions struct {
	// HashSlotCount is the target cluster hash slot count; zero means use the manifest count.
	HashSlotCount uint16
	// RequireEmpty rejects imports when the target NodeStore already contains meta or message rows.
	RequireEmpty bool
	// SubscriberBatchSize bounds subscriber UID chunks written through the typed metadata API.
	SubscriberBatchSize int
	// MessageBatchSize bounds message record chunks written through the typed message API.
	MessageBatchSize int
	// MessageBatchBytes bounds body plus publication metadata bytes per import chunk.
	MessageBatchBytes int
}

// ImportStats summarizes the outcome of validating or applying a WKDB import bundle.
type ImportStats struct {
	// Files is the number of listed bundle data files that were opened.
	Files int64
	// RowsValidated is the number of decoded rows that passed semantic validation.
	RowsValidated int64
	// BytesRead is the sum of listed data file sizes read during validation.
	BytesRead int64
	// RowsWritten is the number of decoded rows applied to the target store.
	RowsWritten int64
	// ChannelsImported is the number of channel metadata rows written.
	ChannelsImported int64
	// MessagesImported is the number of message log rows written.
	MessagesImported int64
	// SubscribersImported is the number of subscriber rows written.
	SubscribersImported int64
}

// ExportOptions controls how a read-only store is written into a WKDB import bundle.
type ExportOptions struct {
	// HashSlotCount is the source cluster hash slot count and must be nonzero.
	HashSlotCount uint16
	// PageSize bounds rows read from inspect APIs per scan page.
	PageSize int
	// MessageFileRows bounds message rows per message/messages-*.jsonl file.
	MessageFileRows int
	// Overwrite removes an existing output directory before writing the bundle.
	Overwrite bool
}

// ExportStats summarizes the outcome of writing a WKDB import bundle.
type ExportStats struct {
	// FilesWritten is the number of data files listed in the exported manifest.
	FilesWritten int64
	// RowsExported is the number of JSONL records written.
	RowsExported int64
	// BytesWritten is the sum of listed data file sizes.
	BytesWritten int64
	// ChannelsExported is the number of channel metadata rows written.
	ChannelsExported int64
	// MessagesExported is the number of message log rows written.
	MessagesExported int64
	// SubscribersExported is the number of subscriber rows written.
	SubscribersExported int64
}

// UserRecord represents one imported user metadata row.
type UserRecord struct {
	// HashSlot is the hash slot that owns this user.
	HashSlot uint16 `json:"hash_slot"`
	// UID is the stable user identifier.
	UID string `json:"uid"`
	// Token is the user's authentication token.
	Token string `json:"token"`
	// DeviceFlag identifies the device platform for legacy-compatible metadata.
	DeviceFlag int64 `json:"device_flag"`
	// DeviceLevel describes the device trust or login level.
	DeviceLevel int64 `json:"device_level"`
	// SendBan is the UID-wide sending restriction.
	SendBan int64 `json:"send_ban"`
	// SendBanVersion preserves the exact policy CAS revision.
	SendBanVersion Uint64 `json:"send_ban_version"`
}

// DeviceRecord represents one imported user device metadata row.
type DeviceRecord struct {
	// HashSlot is the hash slot that owns this user device.
	HashSlot uint16 `json:"hash_slot"`
	// UID is the stable user identifier.
	UID string `json:"uid"`
	// DeviceFlag identifies the device platform.
	DeviceFlag int64 `json:"device_flag"`
	// Token is the device authentication token.
	Token string `json:"token"`
	// DeviceLevel describes the device trust or login level.
	DeviceLevel int64 `json:"device_level"`
}

// ChannelRecord represents one imported channel metadata row.
type ChannelRecord struct {
	// HashSlot is the hash slot that owns this channel metadata.
	HashSlot uint16 `json:"hash_slot"`
	// ChannelID is the stable channel identifier.
	ChannelID string `json:"channel_id"`
	// ChannelType is the numeric channel type.
	ChannelType int64 `json:"channel_type"`
	// Ban is the numeric 0/1 flag that marks whether the channel is banned.
	Ban int64 `json:"ban"`
	// Disband is the numeric 0/1 flag that marks whether the channel has been disbanded.
	Disband int64 `json:"disband"`
	// SendBan is the numeric 0/1 flag that marks whether sending is disabled for the channel.
	SendBan int64 `json:"send_ban"`
	// SendBanVersion preserves the exact policy CAS revision.
	SendBanVersion Uint64 `json:"send_ban_version"`
	// AllowStranger is the numeric 0/1 flag that marks whether non-subscribers may interact with the channel.
	AllowStranger int64 `json:"allow_stranger"`
	// Large is the numeric 0/1 flag that marks whether the channel should use large-channel behavior.
	Large int64 `json:"large"`
	// SubscriberMutationVersion is the exact subscriber mutation version.
	SubscriberMutationVersion Uint64 `json:"subscriber_mutation_version"`
	// DirectoryProjectionState is the durable none, pending, or ready state.
	DirectoryProjectionState uint8 `json:"directory_projection_state"`
	// DirectoryProjectionGeneration fences stale person-directory projection work.
	DirectoryProjectionGeneration Uint64 `json:"directory_projection_generation"`
}

// PersonDirectoryTaskRecord represents one durable pending directory projection.
type PersonDirectoryTaskRecord struct {
	// HashSlot is the source Channel-owned hash slot.
	HashSlot uint16 `json:"hash_slot"`
	// ChannelID is the canonical person Channel identifier.
	ChannelID string `json:"channel_id"`
	// ChannelType is always the person Channel type.
	ChannelType int64 `json:"channel_type"`
	// CommittedTail is the projection baseline captured at admission.
	CommittedTail Uint64 `json:"committed_tail"`
	// CreatedAt is the durable admission timestamp.
	CreatedAt int64 `json:"created_at"`
	// Generation is the exact source incarnation projected by this task.
	Generation Uint64 `json:"generation"`
}

// SubscriberRecord represents one imported channel subscriber row.
type SubscriberRecord struct {
	// HashSlot is the hash slot that owns this subscriber row.
	HashSlot uint16 `json:"hash_slot"`
	// ChannelID is the stable channel identifier.
	ChannelID string `json:"channel_id"`
	// ChannelType is the numeric channel type.
	ChannelType int64 `json:"channel_type"`
	// UID is the stable subscriber user identifier.
	UID string `json:"uid"`
	// Incarnation zero preserves legacy membership identity 1.
	Incarnation Uint64 `json:"incarnation,omitempty"`
}

// UserChannelMembershipRecord represents one imported user-to-channel membership row.
type UserChannelMembershipRecord struct {
	// HashSlot is the hash slot that owns this membership row.
	HashSlot uint16 `json:"hash_slot"`
	// UID is the stable user identifier.
	UID string `json:"uid"`
	// ChannelID is the stable channel identifier.
	ChannelID string `json:"channel_id"`
	// ChannelType is the numeric channel type.
	ChannelType int64 `json:"channel_type"`
	// JoinSeq is the exact message sequence visible when the user joined.
	JoinSeq Uint64 `json:"join_seq"`
	// ReadSeq is the monotonic badge baseline.
	ReadSeq Uint64 `json:"read_seq"`
	// DeletedToSeq is the monotonic visibility floor.
	DeletedToSeq Uint64 `json:"deleted_to_seq"`
	// ActivatedAt is the explicit directory ordering timestamp.
	ActivatedAt int64 `json:"activated_at"`
	// Tombstone reports that the membership has been removed.
	Tombstone bool `json:"tombstone"`
	// TombstoneAt records when the membership was removed.
	TombstoneAt int64 `json:"tombstone_at"`
	// SourceVersion fences stale subscriber-derived mutations.
	SourceVersion Uint64 `json:"source_version"`
	// UpdatedAtMS is the last update time in milliseconds.
	UpdatedAtMS int64 `json:"updated_at_ms"`
}

// UserCMDChannelMembershipRecord represents one imported command-channel binding.
type UserCMDChannelMembershipRecord struct {
	// HashSlot is the UID-owned hash slot.
	HashSlot uint16 `json:"hash_slot"`
	// UID identifies the binding owner.
	UID string `json:"uid"`
	// CommandChannelID identifies the bound command channel.
	CommandChannelID string `json:"command_channel_id"`
	// ChannelType identifies the channel namespace.
	ChannelType int64 `json:"channel_type"`
	// StartSeq is the first visible command sequence.
	StartSeq Uint64 `json:"start_seq"`
	// AckSeq is the monotonic command acknowledgement cursor.
	AckSeq Uint64 `json:"ack_seq"`
	// Tombstone reports that the binding has been removed.
	Tombstone bool `json:"tombstone"`
	// TombstoneAt records when the binding was removed.
	TombstoneAt int64 `json:"tombstone_at"`
	// UpdatedAtMS records the latest binding mutation.
	UpdatedAtMS int64 `json:"updated_at_ms"`
}

// ChannelLatestRecord represents one imported latest-message projection row for a channel.
type ChannelLatestRecord struct {
	// HashSlot is the hash slot that owns this projection row.
	HashSlot uint16 `json:"hash_slot"`
	// ChannelID is the stable channel identifier.
	ChannelID string `json:"channel_id"`
	// ChannelType is the numeric channel type.
	ChannelType int64 `json:"channel_type"`
	// LastMessageID is the exact latest message identifier.
	LastMessageID Uint64 `json:"last_message_id"`
	// LastMessageSeq is the exact latest message sequence.
	LastMessageSeq Uint64 `json:"last_message_seq"`
	// LastAt is the latest message timestamp.
	LastAt int64 `json:"last_at"`
	// FromUID is the sender of the latest message.
	FromUID string `json:"from_uid"`
	// ClientMsgNo is the client message identifier for the latest message.
	ClientMsgNo string `json:"client_msg_no"`
	// LastPayloadB64 is the base64-encoded latest message payload.
	LastPayloadB64 string `json:"last_payload_b64"`
	// Payload is the decoded latest message payload.
	Payload []byte `json:"-"`
	// UpdatedAt is the projection update timestamp.
	UpdatedAt int64 `json:"updated_at"`
}

// MessageChannelRecord represents one imported message channel index row.
type MessageChannelRecord struct {
	// ChannelKey is the encoded message channel key.
	ChannelKey string `json:"channel_key"`
	// ChannelID is the stable channel identifier.
	ChannelID string `json:"channel_id"`
	// ChannelType is the compact channel type.
	ChannelType uint8 `json:"channel_type"`
}

// MessageRecord represents one imported channel message log row.
type MessageRecord struct {
	// ChannelKey is the encoded message channel key.
	ChannelKey string `json:"channel_key"`
	// MessageSeq is the exact message sequence within the channel.
	MessageSeq Uint64 `json:"message_seq"`
	// MessageID is the exact globally unique message identifier.
	MessageID Uint64 `json:"message_id"`
	// ClientMsgNo is the client-provided message identifier.
	ClientMsgNo string `json:"client_msg_no"`
	// FromUID is the sender user identifier.
	FromUID string `json:"from_uid"`
	// ServerTimestampMS is the server timestamp in milliseconds.
	ServerTimestampMS int64 `json:"server_timestamp_ms"`
	// PayloadB64 is the base64-encoded message payload.
	PayloadB64 string `json:"payload_b64"`
	// Payload is the decoded message payload.
	Payload []byte `json:"-"`
	// PublicationMetadataB64 is optional canonical publication content. Omitting
	// it preserves native JSONL rows and old strict-reader compatibility.
	PublicationMetadataB64 string `json:"publication_metadata_b64,omitempty"`
	// PublicationMetadata is the owned decoded value, bounded to 32 KiB.
	PublicationMetadata []byte `json:"-"`
}

// MessageUpdateRecord transfers a bounded exact edit-table row, including its Hash Slot.
type MessageUpdateRecord struct {
	HashSlot uint16 `json:"hash_slot"`
	metadb.MessageUpdateImport
}

// AgentGroupPolicyRecord represents one imported ChannelTypeAgentGroup (12) anti-loop guardrail policy row.
type AgentGroupPolicyRecord struct {
	// HashSlot is the hash slot that owns this channel policy.
	HashSlot uint16 `json:"hash_slot"`
	// ChannelID is the stable AgentGroup channel identifier.
	ChannelID string `json:"channel_id"`
	// ChannelType is always 12 (ChannelTypeAgentGroup).
	ChannelType int64 `json:"channel_type"`
	// MaxConsecutiveAgentTurns bounds consecutive agent turns without human intervention (1..64).
	MaxConsecutiveAgentTurns uint16 `json:"max_consecutive_agent_turns"`
	// MaxHopDepth bounds authoritative causal hop depth (1..64).
	MaxHopDepth uint16 `json:"max_hop_depth"`
	// PolicyVersion preserves the monotonic policy revision.
	PolicyVersion Uint64 `json:"policy_version"`
	// UpdatedAt is the last policy update timestamp in Unix milliseconds.
	UpdatedAt int64 `json:"updated_at"`
}

// AgentGroupMemberRecord represents one imported ChannelTypeAgentGroup (12) orthogonal member attribute row.
type AgentGroupMemberRecord struct {
	// HashSlot is the hash slot that owns this member attribute row.
	HashSlot uint16 `json:"hash_slot"`
	// ChannelID is the stable AgentGroup channel identifier.
	ChannelID string `json:"channel_id"`
	// ChannelType is always 12 (ChannelTypeAgentGroup).
	ChannelType int64 `json:"channel_type"`
	// UID is the stable member user or agent identifier.
	UID string `json:"uid"`
	// ActorKind distinguishes human (0) and agent (1) participants.
	ActorKind uint8 `json:"actor_kind"`
	// WakeMode distinguishes always (0) and targeted (1) wakeup modes.
	WakeMode uint8 `json:"wake_mode"`
	// ReadOnly reports whether the member is forbidden from sending.
	ReadOnly bool `json:"read_only"`
	// AttrVersion preserves the monotonic member attribute revision.
	AttrVersion Uint64 `json:"attr_version"`
	// UpdatedAt is the last member attribute update timestamp in Unix milliseconds.
	UpdatedAt int64 `json:"updated_at"`
}
