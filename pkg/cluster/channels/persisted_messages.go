package channels

import (
	"context"
	"errors"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
)

const persistedMessageBatchBytes = 8 << 20

// ReadPersistedBatch reads current-Leader disk tails without loading Channel runtimes.
// The wire shape is shared with history, but a distinct request kind selects LEO.
func (s *Service) ReadPersistedBatch(ctx context.Context, reads []CommittedRead) ([]CommittedReadResult, error) {
	if len(reads) > persistedConversationMaxChannels {
		return nil, ch.ErrInvalidConfig
	}
	ctx, cancel := context.WithTimeout(ctx, PersistedConversationReadTimeout)
	defer cancel()
	return s.readMessageBatch(ctx, reads, true)
}

// readSelectedMessageBatch shares serving-node admission with persisted heads.
// All admitted storage work runs serially; overflow never queues or starts recovery.
func (s *Service) readSelectedMessageBatch(ctx context.Context, requests []CommittedReadRequest, persisted bool) []CommittedReadResult {
	if !persisted {
		return s.readLocalCommittedBatch(ctx, requests)
	}
	results := make([]CommittedReadResult, len(requests))
	if len(requests) == 0 {
		return results
	}
	outcome := "ok"
	fail := func(err error) []CommittedReadResult {
		outcome = "error"
		for i := range results {
			results[i] = CommittedReadResult{Err: err}
		}
		return results
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	started, admitted := s.beginPersistedRead("recents")
	if !admitted {
		return fail(ch.ErrBackpressured)
	}
	defer func() { s.endPersistedRead("recents", outcome, len(requests), started) }()
	for _, req := range requests {
		q := req.Request
		if q.MessageID != 0 || q.ClientMsgNo != "" || q.Limit <= 0 || q.Limit > 1024 || q.MaxBytes <= 0 || q.MaxBytes > 1<<20 {
			return fail(ch.ErrInvalidConfig)
		}
	}
	if batchReader, ok := s.store.(channelstore.PersistedMessageBatchReader); ok {
		reqs := make([]channelstore.PersistedMessageBatchRequest, len(requests))
		for i, req := range requests {
			reqs[i] = channelstore.PersistedMessageBatchRequest{
				ID:              req.ChannelID,
				MinRetentionSeq: req.RetentionThroughSeq,
				Request:         req.Request,
			}
		}
		batchOut := make([]channelstore.ReadCommittedResult, len(requests))
		hits := make([]bool, len(requests))
		itemErrs := make([]error, len(requests))
		budgetExceeded, err := batchReader.ReadPersistedMessages(ctx, reqs, persistedMessageBatchBytes, batchOut, hits, itemErrs)
		if err != nil {
			if ctx.Err() == nil && errors.Is(err, ch.ErrChannelNotFound) {
				err = ch.ErrNotReady
			}
			return fail(err)
		}
		if budgetExceeded {
			failed := fail(ch.ErrBackpressured)
			outcome = "byte_budget"
			return failed
		}
		used := 0
		for i, req := range requests {
			var (
				readRes channelstore.ReadCommittedResult
				readErr error
			)
			switch {
			case itemErrs[i] != nil:
				readErr = itemErrs[i]
			case hits[i]:
				readRes = batchOut[i]
				if readRes.Messages != nil {
					readRes.Messages = normalizeOwnedMessages(readRes.Messages)
				}
			default:
				if err := ctx.Err(); err != nil {
					return fail(err)
				}
				readRes, readErr = s.readStoredMessages(ctx, req.CommittedRead, req.RetentionThroughSeq, req.ExpectedMinISR, 0, false, true)
			}
			if readErr != nil {
				outcome = "error"
				if errors.Is(readErr, ch.ErrChannelNotFound) {
					readErr = ch.ErrNotReady
				}
			}
			results[i].Read = readRes
			results[i].Err = readErr
			for _, msg := range results[i].Read.Messages {
				used += len(msg.Payload) + len(msg.PublicationMetadata)
				if used > persistedMessageBatchBytes {
					failed := fail(ch.ErrBackpressured)
					outcome = "byte_budget"
					return failed
				}
			}
		}
		return results
	}
	used := 0
	for i, req := range requests {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		results[i].Read, results[i].Err = s.readStoredMessages(ctx, req.CommittedRead, req.RetentionThroughSeq, req.ExpectedMinISR, 0, false, true)
		if results[i].Err != nil {
			outcome = "error"
		}
		if errors.Is(results[i].Err, ch.ErrChannelNotFound) {
			results[i].Err = ch.ErrNotReady
		}
		for _, msg := range results[i].Read.Messages {
			used += len(msg.Payload) + len(msg.PublicationMetadata)
			if used > persistedMessageBatchBytes {
				failed := fail(ch.ErrBackpressured)
				outcome = "byte_budget"
				return failed
			}
		}
	}
	return results
}
