package app

import (
	"context"

	conversationusecase "github.com/WuKongIM/WuKongIM/internal/usecase/conversation"
	messageusecase "github.com/WuKongIM/WuKongIM/internal/usecase/message"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
)

var (
	appSyncChannelMsgQueryPool     = readpool.NewSlicePool[messageusecase.SyncChannelMessagesQuery](256)
	appLegacyMsgReadResultPool     = readpool.NewSlicePool[conversationusecase.LegacyMessageReadResult](256)
	appLegacyRecentMessageSlabPool = readpool.NewSlicePool[conversationusecase.LegacyRecentMessage](2048)
)

// conversationLegacyMessageReader adapts the message use case to the narrow
// legacy conversation-sync message port without coupling sibling use cases.
type conversationLegacyMessageReader struct {
	messages *messageusecase.App
}

var _ conversationusecase.OwnedLegacyMessageReader = conversationLegacyMessageReader{}

// ReadOwnedLegacyMessagesBatch transfers freshly allocated recent slices and
// detached payloads produced by messageusecase without a redundant clone.
func (r conversationLegacyMessageReader) ReadOwnedLegacyMessagesBatch(ctx context.Context, uid string, queries []conversationusecase.LegacyMessageQuery) ([]conversationusecase.LegacyMessageReadResult, error) {
	return r.ReadLegacyMessagesBatch(ctx, uid, queries)
}

func (r conversationLegacyMessageReader) ReadLegacyMessagesBatch(ctx context.Context, uid string, queries []conversationusecase.LegacyMessageQuery) ([]conversationusecase.LegacyMessageReadResult, error) {
	lease := readpool.FromContext(ctx)
	items := appSyncChannelMsgQueryPool.MakeLen(lease, len(queries))
	for index, query := range queries {
		items[index] = messageusecase.SyncChannelMessagesQuery{
			ChannelID: query.ChannelID, ChannelType: query.ChannelType,
			StartMessageSeq: 0, EndMessageSeq: query.AfterMessageSeq,
			Limit: query.Limit, PullMode: messageusecase.PullModeDown,
			IncludeEventMeta: true,
		}
	}
	batch, err := r.messages.SyncPersistedChannelMessagesBatch(ctx, messageusecase.SyncChannelMessagesBatchQuery{
		LoginUID: uid,
		Items:    items,
	})
	if err != nil {
		return nil, err
	}
	results := appLegacyMsgReadResultPool.MakeLen(lease, len(batch.Items))
	totalMsgs := 0
	for i := range batch.Items {
		totalMsgs += len(batch.Items[i].Result.Messages)
	}
	var msgSlab []conversationusecase.LegacyRecentMessage
	if totalMsgs > 0 {
		msgSlab = appLegacyRecentMessageSlabPool.MakeLen(lease, totalMsgs)
	}
	slabPos := 0
	for index, item := range batch.Items {
		result := &results[index]
		result.ChannelID = item.ChannelID
		result.ChannelType = item.ChannelType
		result.Err = item.Err
		n := len(item.Result.Messages)
		if n == 0 {
			continue
		}
		// Pack all channel recent slices into one contiguous slab with 3-index
		// capacity bounds so appends on one channel never alias neighbors.
		dst := msgSlab[slabPos : slabPos+n : slabPos+n]
		slabPos += n
		// Message sync already detached base/stream bytes from its reader and
		// event store. Transfer those result-owned buffers through this synchronous
		// adapter; the conversation port keeps its own defensive response copy.
		for j, msg := range item.Result.Messages {
			dst[j] = conversationusecase.LegacyRecentMessage{
				Flags: conversationusecase.LegacyMessageFlags{
					NoPersist: msg.Flags.NoPersist,
					RedDot:    msg.Flags.RedDot,
					SyncOnce:  msg.Flags.SyncOnce,
				},
				Setting: msg.Setting, MessageID: msg.MessageID, Version: msg.Version, UpdatedAtMS: msg.UpdatedAtMS, ClientMsgNo: msg.ClientMsgNo,
				MessageSeq: msg.MessageSeq, FromUID: msg.FromUID, ChannelID: msg.ChannelID,
				ChannelType: msg.ChannelType, Topic: msg.Topic, Expire: msg.Expire,
				Timestamp: msg.Timestamp, Payload: msg.Payload,
				End: msg.End, EndReason: msg.EndReason, Error: msg.Error,
				StreamData: msg.StreamData,
				EventMeta:  conversationLegacyEventMeta(msg.EventMeta),
				EventHint:  conversationLegacyEventHint(msg.EventHint),
			}
		}
		result.Messages = dst
	}
	return results, nil
}

func conversationLegacyEventMeta(meta *messageusecase.MessageEventMeta) *conversationusecase.LegacyMessageEventMeta {
	if meta == nil {
		return nil
	}
	result := &conversationusecase.LegacyMessageEventMeta{
		HasEvents: meta.HasEvents, Completed: meta.Completed, EventVersion: meta.EventVersion,
		LastMsgEventSeq: meta.LastMsgEventSeq, EventCount: meta.EventCount,
		OpenEventCount: meta.OpenEventCount,
		Events:         make([]conversationusecase.LegacyMessageEventKeyMeta, 0, len(meta.Events)),
	}
	for _, event := range meta.Events {
		result.Events = append(result.Events, conversationusecase.LegacyMessageEventKeyMeta{
			EventKey: event.EventKey, Status: event.Status, LastMsgEventSeq: event.LastMsgEventSeq,
			EndReason: event.EndReason, Error: event.Error, Snapshot: event.Snapshot,
		})
	}
	return result
}

func conversationLegacyEventHint(hint *messageusecase.MessageEventSyncHint) *conversationusecase.LegacyMessageEventSyncHint {
	if hint == nil {
		return nil
	}
	return &conversationusecase.LegacyMessageEventSyncHint{
		ClientMsgNo: hint.ClientMsgNo, FromMsgEventSeq: hint.FromMsgEventSeq,
	}
}
