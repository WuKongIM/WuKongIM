package channels

import (
	"context"
	"errors"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
)

const (
	persistedConversationMaxChannels = 200
	persistedConversationReadBatches = 16
	// PersistedConversationReadTimeout bounds metadata routing and disk previews.
	PersistedConversationReadTimeout = 5 * time.Second
)

// readSelectedConversationHeads keeps persisted previews independent of quorum recovery.
// Admission is per serving node, shared by ingress and forwarded requests, with no waiting queue.
func (s *Service) readSelectedConversationHeads(ctx context.Context, uid string, requests []ConversationHeadRequest, persisted bool) []ConversationHeadResult {
	if !persisted {
		return s.readLocalConversationHeads(ctx, uid, requests)
	}
	results := make([]ConversationHeadResult, len(requests))
	s.readPersistedConversationHeadsInto(ctx, uid, requests, results, nil)
	return results
}

// readPersistedConversationHeadsInto writes persisted head results directly
// into dst (indexed by indexes when non-nil) to avoid allocating duplicate
// intermediate result slices for batched local reads.
func (s *Service) readPersistedConversationHeadsInto(ctx context.Context, uid string, requests []ConversationHeadRequest, dst []ConversationHeadResult, indexes []int) {
	if len(requests) == 0 {
		return
	}
	setErr := func(i int, err error) {
		if indexes != nil {
			dst[indexes[i]].Err = err
		} else {
			dst[i].Err = err
		}
	}
	outcome := "ok"
	fail := func(err error) {
		outcome = "error"
		for i := range requests {
			setErr(i, err)
		}
	}
	if err := ctx.Err(); err != nil {
		fail(err)
		return
	}
	started, admitted := s.beginPersistedRead("heads")
	if !admitted {
		fail(ch.ErrBackpressured)
		return
	}
	defer func() { s.endPersistedRead("heads", outcome, len(requests), started) }()
	for i, req := range requests {
		if err := ctx.Err(); err != nil {
			fail(err)
			return
		}
		head, _, readErr := s.readStoredConversationHead(ctx, req.ChannelID, uid, req.RetentionThroughSeq, req.ExpectedMinISR, 0, false, true, req.Badge)
		// Only metadata can prove deletion. Missing storage under valid metadata is a read failure.
		if readErr != nil {
			outcome = "error"
			if errors.Is(readErr, ch.ErrChannelNotFound) {
				readErr = ch.ErrNotReady
			}
		}
		target := i
		if indexes != nil {
			target = indexes[i]
		}
		dst[target].Head = head
		dst[target].Err = readErr
	}
}

// readLocalPersistedBatchDirect executes local persisted head reads directly
// into results under one serving-node admission slot without allocating
// intermediate local request or index slices.
func (s *Service) readLocalPersistedBatchDirect(
	ctx context.Context,
	uid string,
	ids []ch.ChannelID,
	metaResults []ChannelMetaResult,
	resolvedMetas []ch.Meta,
	badges []ConversationBadgeQuery,
	localCount int,
	results []ConversationHeadResult,
) {
	if localCount == 0 {
		return
	}
	isLocalEligible := func(index int) (ch.Meta, bool) {
		if results[index].Err != nil {
			return ch.Meta{}, false
		}
		var meta ch.Meta
		if resolvedMetas != nil {
			meta = resolvedMetas[index]
		} else {
			meta = metaResults[index].Meta
		}
		return meta, meta.Leader == s.localNode
	}
	outcome := "ok"
	failAllLocal := func(err error) {
		outcome = "error"
		for index := range ids {
			if _, ok := isLocalEligible(index); ok {
				results[index].Err = err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		failAllLocal(err)
		return
	}
	started, admitted := s.beginPersistedRead("heads")
	if !admitted {
		failAllLocal(ch.ErrBackpressured)
		return
	}
	defer func() { s.endPersistedRead("heads", outcome, localCount, started) }()
	for index, id := range ids {
		meta, ok := isLocalEligible(index)
		if !ok {
			continue
		}
		if err := ctx.Err(); err != nil {
			failAllLocal(err)
			return
		}
		var head ConversationHead
		var readErr error
		if len(badges) != 0 {
			head, _, readErr = s.readStoredConversationHead(ctx, id, uid, meta.RetentionThroughSeq, meta.MinISR, 0, false, true, badges[index])
		} else {
			head, _, readErr = s.readStoredConversationHead(ctx, id, uid, meta.RetentionThroughSeq, meta.MinISR, 0, false, true)
		}
		if readErr != nil {
			outcome = "error"
			if errors.Is(readErr, ch.ErrChannelNotFound) {
				readErr = ch.ErrNotReady
			}
		}
		results[index].Head = head
		results[index].Err = readErr
	}
}

// readForwardedPersistedHeadsDirect executes validated forwarded persisted head
// reads directly into dst under one serving-node admission slot without
// allocating intermediate local request or index slices.
func (s *Service) readForwardedPersistedHeadsDirect(ctx context.Context, uid string, items []ConversationHeadRequest, localCount int, dst []ConversationHeadResult) {
	if localCount == 0 {
		return
	}
	// Capture which slots passed metadata validation before any per-item read errors.
	var eligibleBuf [persistedConversationMaxChannels]bool
	var eligible []bool
	if len(items) <= len(eligibleBuf) {
		eligible = eligibleBuf[:len(items)]
	} else {
		eligible = make([]bool, len(items))
	}
	for i := range items {
		eligible[i] = dst[i].Err == nil
	}
	outcome := "ok"
	failAll := func(err error) {
		outcome = "error"
		for i := range items {
			if eligible[i] {
				dst[i].Err = err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		failAll(err)
		return
	}
	started, admitted := s.beginPersistedRead("heads")
	if !admitted {
		failAll(ch.ErrBackpressured)
		return
	}
	defer func() { s.endPersistedRead("heads", outcome, localCount, started) }()
	for i := range items {
		if !eligible[i] {
			continue
		}
		if err := ctx.Err(); err != nil {
			failAll(err)
			return
		}
		req := items[i]
		head, _, readErr := s.readStoredConversationHead(ctx, req.ChannelID, uid, req.RetentionThroughSeq, req.ExpectedMinISR, 0, false, true, req.Badge)
		if readErr != nil {
			outcome = "error"
			if errors.Is(readErr, ch.ErrChannelNotFound) {
				readErr = ch.ErrNotReady
			}
		}
		dst[i].Head = head
		dst[i].Err = readErr
	}
}
