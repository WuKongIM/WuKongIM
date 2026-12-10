package channels

import (
	"context"
	"errors"
	"sync"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
)

type persistedHeadCallScratch struct {
	reqs        []channelstore.PersistedHeadRequest
	origIndexes []int
	batchOut    []channelstore.PersistedHeadResult
	hits        []bool
	itemErrs    []error
}

var persistedHeadCallScratchPool = sync.Pool{
	New: func() any { return &persistedHeadCallScratch{} },
}

func borrowPersistedHeadCallScratch(n int) *persistedHeadCallScratch {
	s := persistedHeadCallScratchPool.Get().(*persistedHeadCallScratch)
	if cap(s.reqs) < n {
		s.reqs = make([]channelstore.PersistedHeadRequest, 0, n)
	} else {
		s.reqs = s.reqs[:0]
	}
	if cap(s.origIndexes) < n {
		s.origIndexes = make([]int, 0, n)
	} else {
		s.origIndexes = s.origIndexes[:0]
	}
	if cap(s.batchOut) < n {
		s.batchOut = make([]channelstore.PersistedHeadResult, n)
	} else {
		s.batchOut = s.batchOut[:n]
	}
	if cap(s.hits) < n {
		s.hits = make([]bool, n)
	} else {
		s.hits = s.hits[:n]
	}
	if cap(s.itemErrs) < n {
		s.itemErrs = make([]error, n)
	} else {
		s.itemErrs = s.itemErrs[:n]
	}
	return s
}

func releasePersistedHeadCallScratch(s *persistedHeadCallScratch) {
	if s == nil {
		return
	}
	if cap(s.reqs) > persistedConversationMaxChannels || cap(s.batchOut) > persistedConversationMaxChannels {
		return
	}
	clear(s.reqs[:cap(s.reqs)])
	clear(s.batchOut)
	clear(s.hits)
	clear(s.itemErrs)
	s.reqs = s.reqs[:0]
	s.origIndexes = s.origIndexes[:0]
	s.batchOut = s.batchOut[:0]
	s.hits = s.hits[:0]
	s.itemErrs = s.itemErrs[:0]
	persistedHeadCallScratchPool.Put(s)
}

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
	if batchReader, ok := s.store.(channelstore.PersistedHeadBatchReader); ok && uid != "" {
		scratch := borrowPersistedHeadCallScratch(len(requests))
		defer releasePersistedHeadCallScratch(scratch)
		reqs := scratch.reqs[:len(requests)]
		for i, req := range requests {
			senderUID := uid
			if req.ChannelID.Type == channelTypeThread {
				senderUID = ""
			}
			reqs[i] = channelstore.PersistedHeadRequest{
				ID:                req.ChannelID,
				SenderUID:         senderUID,
				MinRetentionSeq:   req.RetentionThroughSeq,
				CountAfterSeq:     req.Badge.AfterSeq,
				KeepOrdinaryCount: req.Badge.KeepUnread,
				MaxMessageBytes:   1 << 20,
			}
		}
		batchOut := scratch.batchOut[:len(requests)]
		hits := scratch.hits[:len(requests)]
		itemErrs := scratch.itemErrs[:len(requests)]
		if err := batchReader.ReadPersistedHeads(ctx, reqs, batchOut, hits, itemErrs); err != nil {
			if ctx.Err() != nil {
				fail(err)
				return
			}
			if errors.Is(err, ch.ErrChannelNotFound) {
				err = ch.ErrNotReady
			}
			fail(err)
			return
		}
		for i, req := range requests {
			var (
				head    ConversationHead
				readErr error
			)
			switch {
			case itemErrs[i] != nil:
				readErr = itemErrs[i]
			case hits[i]:
				head, readErr = conversationHeadFromPersistedResult(batchOut[i], req.Badge)
			default:
				if err := ctx.Err(); err != nil {
					fail(err)
					return
				}
				head, _, readErr = s.readStoredConversationHeadFromStore(ctx, req.ChannelID, uid, req.RetentionThroughSeq, req.ExpectedMinISR, 0, false, true, req.Badge)
			}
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
		return
	}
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
		var meta ch.Meta
		if resolvedMetas != nil {
			meta = resolvedMetas[index]
		} else {
			meta = metaResults[index].Meta
		}
		if meta.Leader != s.localNode {
			return ch.Meta{}, false
		}
		if results[index].Err != nil {
			return ch.Meta{}, false
		}
		return meta, true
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
	if batchReader, ok := s.store.(channelstore.PersistedHeadBatchReader); ok && uid != "" {
		scratch := borrowPersistedHeadCallScratch(localCount)
		defer releasePersistedHeadCallScratch(scratch)
		reqs := scratch.reqs[:0]
		origIndexes := scratch.origIndexes[:0]
		for index, id := range ids {
			meta, ok := isLocalEligible(index)
			if !ok {
				continue
			}
			senderUID := uid
			if id.Type == channelTypeThread {
				senderUID = ""
			}
			var badge ConversationBadgeQuery
			if len(badges) != 0 {
				badge = badges[index]
			}
			reqs = append(reqs, channelstore.PersistedHeadRequest{
				ID:                id,
				SenderUID:         senderUID,
				MinRetentionSeq:   meta.RetentionThroughSeq,
				CountAfterSeq:     badge.AfterSeq,
				KeepOrdinaryCount: badge.KeepUnread,
				MaxMessageBytes:   1 << 20,
			})
			origIndexes = append(origIndexes, index)
		}
		scratch.reqs = reqs
		scratch.origIndexes = origIndexes
		batchOut := scratch.batchOut[:len(reqs)]
		hits := scratch.hits[:len(reqs)]
		itemErrs := scratch.itemErrs[:len(reqs)]
		if err := batchReader.ReadPersistedHeads(ctx, reqs, batchOut, hits, itemErrs); err != nil {
			if ctx.Err() == nil && errors.Is(err, ch.ErrChannelNotFound) {
				err = ch.ErrNotReady
			}
			failAllLocal(err)
			return
		}
		for k, index := range origIndexes {
			var badge ConversationBadgeQuery
			if len(badges) != 0 {
				badge = badges[index]
			}
			var (
				head    ConversationHead
				readErr error
			)
			switch {
			case itemErrs[k] != nil:
				readErr = itemErrs[k]
			case hits[k]:
				head, readErr = conversationHeadFromPersistedResult(batchOut[k], badge)
			default:
				if err := ctx.Err(); err != nil {
					failAllLocal(err)
					return
				}
				meta, _ := isLocalEligible(index)
				if len(badges) != 0 {
					head, _, readErr = s.readStoredConversationHeadFromStore(ctx, ids[index], uid, meta.RetentionThroughSeq, meta.MinISR, 0, false, true, badge)
				} else {
					head, _, readErr = s.readStoredConversationHeadFromStore(ctx, ids[index], uid, meta.RetentionThroughSeq, meta.MinISR, 0, false, true)
				}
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
		return
	}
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
	if batchReader, ok := s.store.(channelstore.PersistedHeadBatchReader); ok && uid != "" {
		scratch := borrowPersistedHeadCallScratch(localCount)
		defer releasePersistedHeadCallScratch(scratch)
		reqs := scratch.reqs[:0]
		origIndexes := scratch.origIndexes[:0]
		for i := range items {
			if !eligible[i] {
				continue
			}
			req := items[i]
			senderUID := uid
			if req.ChannelID.Type == channelTypeThread {
				senderUID = ""
			}
			reqs = append(reqs, channelstore.PersistedHeadRequest{
				ID:                req.ChannelID,
				SenderUID:         senderUID,
				MinRetentionSeq:   req.RetentionThroughSeq,
				CountAfterSeq:     req.Badge.AfterSeq,
				KeepOrdinaryCount: req.Badge.KeepUnread,
				MaxMessageBytes:   1 << 20,
			})
			origIndexes = append(origIndexes, i)
		}
		scratch.reqs = reqs
		scratch.origIndexes = origIndexes
		batchOut := scratch.batchOut[:len(reqs)]
		hits := scratch.hits[:len(reqs)]
		itemErrs := scratch.itemErrs[:len(reqs)]
		if err := batchReader.ReadPersistedHeads(ctx, reqs, batchOut, hits, itemErrs); err != nil {
			if ctx.Err() == nil && errors.Is(err, ch.ErrChannelNotFound) {
				err = ch.ErrNotReady
			}
			failAll(err)
			return
		}
		for k, i := range origIndexes {
			req := items[i]
			var (
				head    ConversationHead
				readErr error
			)
			switch {
			case itemErrs[k] != nil:
				readErr = itemErrs[k]
			case hits[k]:
				head, readErr = conversationHeadFromPersistedResult(batchOut[k], req.Badge)
			default:
				if err := ctx.Err(); err != nil {
					failAll(err)
					return
				}
				head, _, readErr = s.readStoredConversationHeadFromStore(ctx, req.ChannelID, uid, req.RetentionThroughSeq, req.ExpectedMinISR, 0, false, true, req.Badge)
			}
			if readErr != nil {
				outcome = "error"
				if errors.Is(readErr, ch.ErrChannelNotFound) {
					readErr = ch.ErrNotReady
				}
			}
			dst[i].Head = head
			dst[i].Err = readErr
		}
		return
	}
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
