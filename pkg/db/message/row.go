package message

import (
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
)

const (
	fnv64aOffset = 14695981039346656037
	fnv64aPrime  = 1099511628211
)

type messageRow struct {
	MessageSeq          uint64
	MessageID           uint64
	FramerFlags         uint8
	Setting             uint8
	StreamFlag          uint8
	MsgKey              string
	Expire              uint64
	ClientSeq           uint64
	ClientMsgNo         string
	StreamNo            string
	StreamID            uint64
	Timestamp           int64
	ServerTimestampMS   int64
	ChannelID           string
	ChannelType         uint8
	Topic               string
	FromUID             string
	PayloadHash         uint64
	PayloadSize         uint64
	Payload             []byte
	PublicationMetadata []byte
}

func (r messageRow) validate() error {
	if r.MessageID == 0 {
		return dberrors.ErrInvalidArgument
	}
	if len(r.PublicationMetadata) != 0 {
		if r.ServerTimestampMS <= 0 {
			return dberrors.ErrInvalidArgument
		}
		_, _, hasServerWillKey, err := publication.ValidateExpiry(r.PublicationMetadata, r.ServerTimestampMS)
		if err != nil {
			return dberrors.ErrInvalidArgument
		}
		if hasServerWillKey && (r.FromUID == "" || r.ClientMsgNo == "") {
			return dberrors.ErrInvalidArgument
		}
	}
	return nil
}

func normalizeMessageRow(row messageRow) messageRow {
	if row.PayloadHash == 0 && len(row.Payload) > 0 {
		row.PayloadHash = hashPayload(row.Payload)
	}
	if row.PayloadSize == 0 && len(row.Payload) > 0 {
		row.PayloadSize = uint64(len(row.Payload))
	}
	return row
}

func hashPayload(payload []byte) uint64 {
	hash := uint64(fnv64aOffset)
	i := 0
	for n := len(payload) - 7; i < n; i += 8 {
		_ = payload[i+7]
		hash = (hash ^ uint64(payload[i])) * fnv64aPrime
		hash = (hash ^ uint64(payload[i+1])) * fnv64aPrime
		hash = (hash ^ uint64(payload[i+2])) * fnv64aPrime
		hash = (hash ^ uint64(payload[i+3])) * fnv64aPrime
		hash = (hash ^ uint64(payload[i+4])) * fnv64aPrime
		hash = (hash ^ uint64(payload[i+5])) * fnv64aPrime
		hash = (hash ^ uint64(payload[i+6])) * fnv64aPrime
		hash = (hash ^ uint64(payload[i+7])) * fnv64aPrime
	}
	for ; i < len(payload); i++ {
		hash ^= uint64(payload[i])
		hash *= fnv64aPrime
	}
	return hash
}
