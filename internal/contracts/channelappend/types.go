package channelappend

import (
	"context"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"time"
)

// Reason is the entry-agnostic result code for SEND.
type Reason uint8

const (
	// ReasonSuccess means the send was accepted for its requested durability mode.
	ReasonSuccess Reason = iota
	// ReasonInvalidRequest means the command is malformed.
	ReasonInvalidRequest
	// ReasonAuthFail means the sender is not authenticated.
	ReasonAuthFail
	// ReasonChannelNotExist means the channel cannot accept this send.
	ReasonChannelNotExist
	// ReasonNodeNotMatch means the client should retry through a fresher route.
	ReasonNodeNotMatch
	// ReasonSystemError means the send failed due to infrastructure pressure or error.
	ReasonSystemError
	// ReasonUnsupported means the phase-1 stack does not implement this send mode.
	ReasonUnsupported
	// ReasonSubscriberNotExist means the sender is not a channel subscriber.
	ReasonSubscriberNotExist
	// ReasonInBlacklist means the sender is blocked by a channel denylist.
	ReasonInBlacklist
	// ReasonNotAllowSend means the sender is not allowed to send to the channel.
	ReasonNotAllowSend
	// ReasonNotInWhitelist means the sender is missing from a required allowlist.
	ReasonNotInWhitelist
	// ReasonBan means the channel is banned.
	ReasonBan
	// ReasonDisband means the channel has been disbanded.
	ReasonDisband
	// ReasonSendBan means the sender is send-banned.
	ReasonSendBan
	// ReasonSystemBusy means bounded admission is saturated and the send may be retried.
	ReasonSystemBusy
	// ReasonAgentLoopLimitExceeded means an AgentGroup anti-loop turn or hop limit froze agent sends.
	ReasonAgentLoopLimitExceeded
)

// SendEntryTrust distinguishes untrusted client-facing gateways from trusted server-side HTTP APIs.
// It is consumed solely at entry authorization and is never carried across node RPCs.
type SendEntryTrust uint8

const (
	// EntryTrustClient marks client-facing entrypoints (WKProto / JSON-RPC gateway).
	EntryTrustClient SendEntryTrust = iota
	// EntryTrustTrustedHTTP marks trusted server-to-server HTTP API entrypoints.
	EntryTrustTrustedHTTP
)

// CommitMode controls when durable append completes.
type CommitMode uint8

const (
	// CommitModeQuorum waits for quorum commit.
	CommitModeQuorum CommitMode = iota + 1
	// CommitModeLocal completes after local durable append.
	CommitModeLocal
)

// ChannelID identifies a message channel.
type ChannelID struct {
	// ID is the client-visible channel id.
	ID string
	// Type is the protocol channel category.
	Type uint8
}

// SendOrigin identifies where a SendCommand entered the message usecase.
type SendOrigin string

const (
	// SendOriginClient marks sends that originated from a client or trusted host caller.
	SendOriginClient SendOrigin = "client"
	// SendOriginPlugin marks sends that originated from a plugin host RPC.
	SendOriginPlugin SendOrigin = "plugin"
)

// AuthorityTarget identifies the fenced channel authority for write admission.
type AuthorityTarget struct {
	// ChannelID is the canonical channel owned by the authority node.
	ChannelID ChannelID
	// ChannelKey is the stable routing and diagnostics key for ChannelID.
	ChannelKey string
	// LeaderNodeID is the node currently authoritative for the channel.
	LeaderNodeID uint64
	// Epoch fences channel metadata changes.
	Epoch uint64
	// LeaderEpoch fences authority leadership changes.
	LeaderEpoch uint64
	// RouteGeneration versions the complete authoritative channel routing record.
	RouteGeneration uint64
	// WriteFenced reports that the resolved authority currently blocks new appends.
	// The local writer may still recover an already committed idempotent retry.
	WriteFenced bool
	// Large reports whether the channel should use paged subscriber fanout.
	Large bool
	// SubscriberMutationVersion identifies the subscriber-list version used for recipient cache invalidation.
	SubscriberMutationVersion uint64
}

// SendCommand is an entry-agnostic SEND request.
type SendCommand struct {
	// PersonDirectoryFence is the immutable Ready proof captured before append.
	// Router retries and node forwarding must preserve every component.
	PersonDirectoryFence metadb.PersonDirectoryAppendFence
	// FromUID is the authenticated sender uid.
	FromUID string
	// DeviceID is the authenticated gateway device id, used by trusted system-device sends.
	DeviceID string
	// DeviceFlag is the authenticated gateway device category used by plugin hooks.
	DeviceFlag uint8
	// SenderNodeID is the owner node id that accepted the sender gateway session.
	SenderNodeID uint64
	// SenderSessionID is the node-local gateway session id.
	SenderSessionID uint64
	// ClientSeq is the client sequence echoed in Sendack.
	ClientSeq uint64
	// ClientMsgNo is the client idempotency key echoed in Sendack.
	ClientMsgNo string
	// TraceID correlates diagnostics events for this SEND when sendtrace is enabled.
	TraceID string
	// ChannelKey is the diagnostics-safe channel identifier used by sendtrace.
	ChannelKey string
	// ChannelID is the client-visible channel id.
	ChannelID string
	// ChannelType is the protocol channel category.
	ChannelType uint8
	// Setting carries legacy message setting bits from the sender frame or compatible HTTP API.
	Setting uint8
	// Topic is the optional legacy message topic.
	Topic string
	// Expire is the legacy message expiration value.
	Expire uint32
	// Payload is the message body. Send-path implementations treat it as immutable.
	Payload []byte
	// PublicationMetadata is bounded immutable content and its original expiry basis.
	PublicationMetadata []byte
	// NoPersist requests transient delivery without writing the channel log.
	NoPersist bool
	// SyncOnce marks a one-shot sync command.
	SyncOnce bool
	// RedDot carries the protocol unread-badge flag for persistence and delivery.
	RedDot bool
	// NormalizePersonChannel requests canonical person-channel ID normalization before append.
	NormalizePersonChannel bool
	// RequestScoped derives a one-shot command channel from MessageScopedUIDs.
	RequestScoped bool
	// MessageScopedUIDs are request-scoped one-shot delivery targets.
	MessageScopedUIDs []string
	// MessageID is optional and must be zero for gateway-origin sends.
	MessageID uint64
	// ProtocolVersion is the client protocol version.
	ProtocolVersion uint8
	// Origin identifies the caller class for plugin hook recursion controls.
	Origin SendOrigin
	// HookDepth records how many plugin Send hook layers have already run.
	HookDepth int
	// SkipPluginHooks bypasses Send hook invocation for trusted internal paths.
	SkipPluginHooks bool
	// EntryTrust records whether this command arrived via a client gateway or trusted HTTP API.
	EntryTrust SendEntryTrust
	// PayloadOwned declares that Payload and PublicationMetadata are freshly
	// allocated, immutable buffers whose ownership has been transferred to the
	// append pipeline. Default false preserves defensive cloning at every boundary.
	PayloadOwned bool
	// PayloadLease optionally binds a ref-counted pooled backing slab to Payload
	// so local authority, quorum replication, and online delivery can recycle
	// the slab once every owner completes. Cleared by Clone().
	PayloadLease PayloadLease
}

// PayloadLease is an optional ref-counted lease on an immutable pooled Payload
// byte slice. Leaving it nil preserves standard GC ownership.
type PayloadLease interface {
	RetainPayload() bool
	ReleasePayload()
}

// Clone returns an independent copy of the send command.
func (c SendCommand) Clone() SendCommand {
	c.Payload = cloneBytes(c.Payload)
	c.PublicationMetadata = cloneBytes(c.PublicationMetadata)
	c.MessageScopedUIDs = append([]string(nil), c.MessageScopedUIDs...)
	c.PayloadOwned = false
	c.PayloadLease = nil
	return c
}

// SendResult is the client-facing SEND outcome.
type SendResult struct {
	// MessageID is the accepted message id. Transient sends allocate an id when they dispatch realtime.
	MessageID uint64
	// MessageSeq is the committed channel sequence; transient realtime sends return zero.
	MessageSeq uint64
	// Reason is the entry-agnostic result code.
	Reason Reason
}

// AuthoritativeChannelMetadata carries request-scoped mutable recipient
// metadata freshly read from Slot authority during permission evaluation.
// It is origin-only and never serialized on the wire.
type AuthoritativeChannelMetadata struct {
	// ChannelID identifies the exact canonical channel this metadata describes.
	ChannelID ChannelID
	// Large reports whether the channel uses paged large-group delivery.
	Large bool
	// SubscriberMutationVersion identifies the durable subscriber-list version.
	SubscriberMutationVersion uint64
	// Valid distinguishes a freshly observed metadata snapshot from an unset zero value.
	Valid bool
}

// SendBatchItem carries one send command with its cancellation context.
type SendBatchItem struct {
	// Context is the per-send request context.
	Context context.Context
	// Deadline bounds the complete send pipeline. Entry adapters preserve
	// Context; the message usecase derives a child context when this deadline
	// is earlier so permission and pre-append work cannot consume append time.
	Deadline time.Time
	// Command is the SEND command.
	Command SendCommand
	// OrderChannel is the optional origin-only key for SEND preparation and
	// result order. It does not participate in authority or append routing.
	OrderChannel ChannelID
	// ChannelMetadata is optional origin-only mutable recipient metadata freshly
	// read during this invocation's authoritative permission check. Router uses
	// it only on the initial route attempt when ChannelID matches the canonical
	// route target; route retries always reread fresh authority.
	ChannelMetadata AuthoritativeChannelMetadata
	// AppendAdmission is trusted origin-only permission, never wire metadata.
	// Router invokes it before every local/remote submission, including retries,
	// then strips it before handing off accepted work. Failure forbids submission.
	AppendAdmission func(context.Context) error
}

// Clone returns an independent copy of the batch item.
func (i SendBatchItem) Clone() SendBatchItem {
	i.Command = i.Command.Clone()
	return i
}

// SendBatchItemResult aligns with one SendBatch item.
type SendBatchItemResult struct {
	// Result is the send result.
	Result SendResult
	// Err is a context or infrastructure error.
	Err error
	// PayloadNotRetained reports that this node proved Command.Payload was not
	// retained locally (e.g. forwarded remotely or rejected before local
	// authority). Default is false (fail-safe).
	PayloadNotRetained bool
}

// Submitter accepts channel append commands and returns item-aligned results.
type Submitter interface {
	// Send processes one send command.
	Send(context.Context, SendCommand) (SendResult, error)
	// SendBatch processes send commands and returns item-aligned results.
	SendBatch([]SendBatchItem) []SendBatchItemResult
}

// Decision is the result of send authorization.
type Decision struct {
	// Allowed reports whether the send may proceed.
	Allowed bool
	// Reason explains rejected decisions.
	Reason Reason
}

// IdempotencyQuery identifies one canonical sender/client message key.
type IdempotencyQuery struct {
	// FromUID is the authenticated sender UID.
	FromUID string
	// ClientMsgNo is the sender-provided idempotency key.
	ClientMsgNo string
	// ChannelID is the canonical channel ID after request normalization.
	ChannelID string
	// ChannelType is the canonical channel type.
	ChannelType uint8
	// PayloadHash is the FNV-64a hash of the raw message payload used to reject conflicting key reuse.
	PayloadHash uint64
	// Payload is borrowed immutable content for exact publication retry comparison.
	// Native callers retain the existing payload-hash-only contract.
	Payload []byte
	// PublicationMetadata is compared excluding only the ingress timestamp.
	PublicationMetadata []byte
}

// Message is the durable append payload used by the channel appender port.
type Message struct {
	// MessageID is the durable message id.
	MessageID uint64
	// MessageSeq is the committed channel sequence.
	MessageSeq uint64
	// ChannelID is the client-visible channel id.
	ChannelID string
	// ChannelType is the protocol channel category.
	ChannelType uint8
	// Setting carries legacy message setting bits from the send command.
	Setting uint8
	// Topic is the optional legacy message topic.
	Topic string
	// Expire is the legacy message expiration value.
	Expire uint32
	// FromUID is the sender user id.
	FromUID string
	// ClientMsgNo is the client idempotency key.
	ClientMsgNo string
	// TraceID correlates diagnostics events for this message append when sendtrace is enabled.
	TraceID string
	// ChannelKey is the diagnostics-safe channel identifier propagated with this message append.
	ChannelKey string
	// Payload is the durable message body.
	Payload []byte
	// PayloadLease optionally pins a pooled Payload slab across quorum writes.
	PayloadLease PayloadLease
	// PublicationMetadata is bounded immutable content and its original expiry basis.
	PublicationMetadata []byte
	// SyncOnce marks this durable message as a one-shot command-sync entry.
	SyncOnce bool
	// RedDot preserves the protocol unread-badge flag through storage and replication.
	RedDot bool
	// ServerTimestampMS is the server append timestamp in Unix milliseconds.
	ServerTimestampMS int64
}

// Clone returns an independent copy of the durable append message.
func (m Message) Clone() Message {
	m.Payload = cloneBytes(m.Payload)
	m.PublicationMetadata = cloneBytes(m.PublicationMetadata)
	m.PayloadLease = nil
	return m
}

// AppendBatchRequest appends messages to one canonical channel.
type AppendBatchRequest struct {
	// ChannelID is the canonical append target.
	ChannelID ChannelID
	// ExpectedEpoch fences append against stale channel metadata.
	ExpectedEpoch uint64
	// ExpectedLeaderEpoch fences append against stale authority leadership.
	ExpectedLeaderEpoch uint64
	// ExpectedRouteGeneration optionally binds preparation to exact durable authority.
	// Nonzero requires both epochs and quorum commit; adapters must preserve it.
	ExpectedRouteGeneration uint64
	// Messages are the durable messages for the target channel.
	Messages []Message
	// TraceID is the first non-empty diagnostics trace identifier among request messages.
	TraceID string
	// ChannelKey is the first non-empty diagnostics-safe channel identifier among request messages.
	ChannelKey string
	// Attempt is the one-based append attempt associated with diagnostics metadata.
	Attempt int
	// CommitMode controls the durability requirement for this append.
	CommitMode CommitMode
	// OmitResultPayload lets appenders skip payloads in successful item results when callers only need id and sequence.
	OmitResultPayload bool
	// ServerAllocatedMessageIDs proves every message ID in this request was issued by the node-scoped allocator.
	// Storage may skip only its existing-message-ID lookup; idempotency-key validation remains strict.
	ServerAllocatedMessageIDs bool
	// PayloadsImmutable promises that Messages payload and publication metadata
	// slices are owned immutable buffers that callers will not mutate after
	// AppendBatch is invoked. Default false preserves defensive cloning.
	PayloadsImmutable bool
}

// Clone returns an independent copy of the append request.
func (r AppendBatchRequest) Clone() AppendBatchRequest {
	r.Messages = cloneMessages(r.Messages)
	r.PayloadsImmutable = false
	return r
}

// AppendBatchResult returns item-aligned append outcomes.
type AppendBatchResult struct {
	// Items are ordered to match the append request messages.
	Items []AppendBatchItemResult
}

// Clone returns an independent copy of the append result.
func (r AppendBatchResult) Clone() AppendBatchResult {
	r.Items = append([]AppendBatchItemResult(nil), r.Items...)
	for i := range r.Items {
		r.Items[i] = r.Items[i].Clone()
	}
	return r
}

// AppendBatchItemResult is one append result inside a batch.
type AppendBatchItemResult struct {
	// MessageID is the durable message id.
	MessageID uint64
	// MessageSeq is the committed channel sequence.
	MessageSeq uint64
	// Message is the appended message as accepted by the appender.
	Message Message
	// Err is the per-message append failure.
	Err error
}

// Clone returns an independent copy of the append item result.
func (r AppendBatchItemResult) Clone() AppendBatchItemResult {
	r.Message = r.Message.Clone()
	return r
}

// CommittedEnvelope carries one committed message into post-commit effects.
type CommittedEnvelope struct {
	// MessageID is the globally unique durable message identifier.
	MessageID uint64
	// MessageSeq is the committed channel sequence assigned by the channel runtime.
	MessageSeq uint64
	// ChannelID is the client-visible channel identifier.
	ChannelID string
	// ChannelType is the protocol channel category.
	ChannelType uint8
	// FromUID is the sender user id.
	FromUID string
	// SenderNodeID is the sender owner node id used to suppress same-connection echo.
	SenderNodeID uint64
	// SenderSessionID is the owner-local sender session id used to suppress same-connection echo.
	SenderSessionID uint64
	// Setting carries legacy message setting bits from the committed append.
	Setting uint8
	// Topic is the optional legacy message topic.
	Topic string
	// Expire is the legacy message expiration value.
	Expire uint32
	// ClientMsgNo is the client idempotency key.
	ClientMsgNo string
	// ServerTimestampMS is the server append timestamp used for conversation ordering.
	ServerTimestampMS int64
	// Payload is the writer-owned post-commit payload copy. Delivery paths treat it as immutable.
	Payload []byte
	// PayloadLease optionally pins a pooled Payload slab until post-commit and
	// online delivery plans finish consuming Payload. Cleared by Clone().
	PayloadLease PayloadLease
	// PublicationMetadata is bounded immutable content and its original expiry basis.
	PublicationMetadata []byte
	// RedDot carries the client red-dot flag for delivery side effects.
	RedDot bool
	// SyncOnce marks a one-shot command that is persisted in the separate CMD Channel log.
	SyncOnce bool
	// MessageScopedUIDs are request-scoped one-shot delivery targets.
	MessageScopedUIDs []string
}

// Clone returns an independent copy of the committed envelope.
func (e CommittedEnvelope) Clone() CommittedEnvelope {
	e.Payload = cloneBytes(e.Payload)
	e.PayloadLease = nil
	e.PublicationMetadata = cloneBytes(e.PublicationMetadata)
	e.MessageScopedUIDs = append([]string(nil), e.MessageScopedUIDs...)
	return e
}

// Recipient identifies one UID selected for committed-message effects.
type Recipient struct {
	// UID identifies the receiving user.
	UID string
	// JoinSeq is the first visible channel sequence for this recipient.
	JoinSeq uint64
}

// SubscriberPageRequest describes one channel subscriber page scan.
type SubscriberPageRequest struct {
	// ChannelID identifies the channel whose subscribers should be scanned.
	ChannelID ChannelID
	// Cursor resumes after the previous page.
	Cursor string
	// Limit bounds the number of recipients returned in one page.
	Limit int
}

// SubscriberPage is one bounded subscriber scan page.
type SubscriberPage struct {
	// Recipients are the durable recipients found in this page.
	Recipients []Recipient
	// Cursor is the opaque continuation token for the next page.
	Cursor string
	// Done reports whether the scan is complete after this page.
	Done bool
}

// Clone returns an independent copy of the subscriber page.
func (p SubscriberPage) Clone() SubscriberPage {
	p.Recipients = append([]Recipient(nil), p.Recipients...)
	return p
}

func cloneMessages(in []Message) []Message {
	out := append([]Message(nil), in...)
	for i := range out {
		out[i] = out[i].Clone()
	}
	return out
}

func cloneBytes(in []byte) []byte {
	return append([]byte(nil), in...)
}
