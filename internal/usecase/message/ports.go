package message

import (
	"context"

	"github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
)

// Submitter accepts channel append commands and returns item-aligned results.
type Submitter = channelappend.Submitter

// SendHook runs before an accepted send command enters channel append.
type SendHook interface {
	// BeforeSend returns a possibly mutated command or a rejection reason.
	BeforeSend(context.Context, SendCommand) (SendCommand, Reason, error)
}

// OptionalSendHookActivity allows a SendHook implementation (such as the
// plugin subsystem) to report whether any Send hook is currently active.
// When HasActiveSendHook returns false, message admission skips invoking
// BeforeSend so no hook can inspect or retain cmd.Payload.
type OptionalSendHookActivity interface {
	HasActiveSendHook() bool
}

// ChannelMessageReader owns compatible channel message sync reads.
type ChannelMessageReader interface {
	// SyncMessages returns one authoritative channel message page.
	SyncMessages(context.Context, ChannelMessageQuery) (ChannelMessagePage, error)
}

// ChannelMessageBatchReader performs one aligned cluster-routed batch.
type ChannelMessageBatchReader interface {
	// SyncMessagesBatch returns one item-scoped result for every query.
	SyncMessagesBatch(context.Context, []ChannelMessageQuery) ([]ChannelMessageReadResult, error)
}

// MessageEventStore owns durable message event projection reads and writes.
type MessageEventStore interface {
	// AppendMessageEvent persists one message event projection update.
	AppendMessageEvent(context.Context, MessageEventAppend) (MessageEventAppendResult, error)
	// GetMessageEventStatesBatch reads compact event lane states for message keys.
	GetMessageEventStatesBatch(context.Context, []MessageEventMessageKey, int) (map[MessageEventMessageKey][]MessageEventState, error)
}
