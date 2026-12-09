package channelappend

import "github.com/WuKongIM/WuKongIM/pkg/protocol/publication"

// validSendPublication rejects malformed content before routing/allocation,
// including transient sends that will never reach durable storage validation.
func validSendPublication(value []byte) bool {
	return publication.ValidateSend(value) == nil
}

// allowsEmptySendPayload reports whether value authorizes an empty message body (MQTT/Will only).
func allowsEmptySendPayload(value []byte) bool {
	return publication.AllowsEmptyPayload(value)
}
