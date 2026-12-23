package channelappend

import "sync"

const (
	committedCompactMinPrefix    = 1024
	commitBatchMaxEvents         = 64
	maxRetainedCommittedCap      = 8
	maxPooledPreparedSendCap     = 64
	defaultPreparedSendCap       = 4
	maxPreparedSendFreelistSlots = 64
	maxPooledAppendCompletionCap = 64
)

// preparedSendFreelist is a bounded GC-surviving L2 freelist of zeroed
// []preparedSend slices backing channelState.enqueuePrepared/recyclePending
// when overlapping in-flight appends miss a channel's single L1 pendingSpare slot.
var preparedSendFreelist struct {
	mu    sync.Mutex
	items [maxPreparedSendFreelistSlots][]preparedSend
	count int
}

func acquirePreparedSendSlice(minCap int) []preparedSend {
	preparedSendFreelist.mu.Lock()
	for i := preparedSendFreelist.count - 1; i >= 0; i-- {
		s := preparedSendFreelist.items[i]
		if cap(s) >= minCap {
			last := preparedSendFreelist.count - 1
			preparedSendFreelist.items[i] = preparedSendFreelist.items[last]
			preparedSendFreelist.items[last] = nil
			preparedSendFreelist.count = last
			preparedSendFreelist.mu.Unlock()
			return s[:0]
		}
	}
	preparedSendFreelist.mu.Unlock()
	c := defaultPreparedSendCap
	if minCap > c {
		c = minCap
	}
	return make([]preparedSend, 0, c)
}

func releasePreparedSendSlice(items []preparedSend) {
	if cap(items) == 0 || cap(items) > maxPooledPreparedSendCap {
		return
	}
	preparedSendFreelist.mu.Lock()
	if preparedSendFreelist.count < maxPreparedSendFreelistSlots {
		preparedSendFreelist.items[preparedSendFreelist.count] = items[:0]
		preparedSendFreelist.count++
	}
	preparedSendFreelist.mu.Unlock()
}

type appendCompletionBuf struct {
	items []appendItemCompletion
}

var appendCompletionBufPool sync.Pool

func acquireAppendCompletionBuf(minCap int) *appendCompletionBuf {
	if minCap <= maxPooledAppendCompletionCap {
		if raw := appendCompletionBufPool.Get(); raw != nil {
			buf := raw.(*appendCompletionBuf)
			if cap(buf.items) >= minCap {
				buf.items = buf.items[:0]
				return buf
			}
		}
		c := 4
		if minCap > c {
			c = minCap
		}
		return &appendCompletionBuf{items: make([]appendItemCompletion, 0, c)}
	}
	return nil
}

func releaseAppendCompletionBuf(buf *appendCompletionBuf) {
	if buf == nil || cap(buf.items) == 0 || cap(buf.items) > maxPooledAppendCompletionCap {
		return
	}
	clear(buf.items[:cap(buf.items)])
	buf.items = buf.items[:0]
	appendCompletionBufPool.Put(buf)
}

// channelState holds in-memory state for one locally authoritative channel.
type channelState struct {
	target AuthorityTarget

	pendingItemHighWatermark int
	appendInflightLimit      int
	pendingItems             []preparedSend
	pendingSpare             []preparedSend
	appendInflight           int
	appendInflightItems      int
	nextAppendSeq            uint64
	nextAppendDrainSeq       uint64
	// readyAppendCompletion stores the next in-order append completion without allocating the out-of-order map.
	readyAppendCompletion appendCompletedEvent
	// hasReadyAppendCompletion reports whether readyAppendCompletion is populated.
	hasReadyAppendCompletion bool
	completedAppends         map[uint64]appendCompletedEvent
	committed                []committedPostCommit
	nextCommitSeq            uint64
	commitCursor             int
	commitInflight           bool
	// commitInflightSeq and commitInflightAttempt identify the only completion
	// allowed to advance the durable post-commit cursor.
	commitInflightSeq     uint64
	commitInflightAttempt int
	// commitInflightEvents is the number of committed envelopes owned by the current post-commit effect.
	commitInflightEvents int
	commitAttempts       int
	// subscriberCache stores the full non-large subscriber snapshot for post-commit fanout.
	subscriberCache subscriberCache
	// agentGuard tracks O(1) consecutive agent turns and alert cooldown on the Leader writer.
	agentGuard agentLoopGuard
	// agentGroupCache caches the versioned bounded AgentGroup (12) policy and members snapshot.
	agentGroupCache agentGroupStateCache
}

type channelStateLimits struct {
	pendingItemHighWatermark int
	appendInflightLimit      int
}

// committedPostCommit keeps a durable envelope and its exact handoff
// reservation in one queue record so ownership survives every state-machine
// copy without a parallel slice or per-message allocation.
type committedPostCommit struct {
	envelope    CommittedEnvelope
	reservation postCommitReservation
}

// subscriberCache is a versioned non-large channel subscriber snapshot.
type subscriberCache struct {
	// ready reports whether recipients contains a complete subscriber snapshot.
	ready bool
	// mutationVersion is the channel subscriber version used to invalidate recipients.
	mutationVersion uint64
	// recipients are cloned durable channel subscribers for non-large fanout.
	recipients []Recipient
}

func newChannelState(target AuthorityTarget, limits channelStateLimits) *channelState {
	appendLimit := limits.appendInflightLimit
	if isAgentGroupChannelID(target.ChannelID) {
		appendLimit = 1
	}
	return &channelState{
		target:                   target,
		pendingItemHighWatermark: limits.pendingItemHighWatermark,
		appendInflightLimit:      appendLimit,
	}
}

func (s *channelState) enqueuePrepared(items []preparedSend) {
	if len(items) == 0 {
		return
	}
	if s.pendingItems == nil {
		if s.pendingSpare != nil {
			s.pendingItems = s.pendingSpare[:0]
			s.pendingSpare = nil
		} else {
			s.pendingItems = acquirePreparedSendSlice(len(items))
		}
	}
	s.pendingItems = append(s.pendingItems, items...)
}

func (s *channelState) recyclePending(items []preparedSend) {
	if cap(items) == 0 || cap(items) > maxPooledPreparedSendCap {
		return
	}
	clear(items[:cap(items)])
	if s.pendingSpare == nil {
		s.pendingSpare = items[:0]
		return
	}
	if cap(items) > cap(s.pendingSpare) {
		old := s.pendingSpare
		s.pendingSpare = items[:0]
		releasePreparedSendSlice(old)
		return
	}
	releasePreparedSendSlice(items[:0])
}

func (s *channelState) refreshRecipientMetadata(target AuthorityTarget) {
	if s.target.Large != target.Large || s.target.SubscriberMutationVersion != target.SubscriberMutationVersion {
		s.subscriberCache = subscriberCache{}
		s.agentGroupCache = agentGroupStateCache{}
	}
	s.target.Large = target.Large
	s.target.SubscriberMutationVersion = target.SubscriberMutationVersion
}

func (s *channelState) refreshTargetMetadata(target AuthorityTarget) {
	s.refreshRecipientMetadata(target)
	if target.ChannelID != (ChannelID{}) {
		s.target.ChannelID = target.ChannelID
		if isAgentGroupChannelID(target.ChannelID) {
			s.appendInflightLimit = 1
		}
	}
	if target.ChannelKey != "" {
		s.target.ChannelKey = target.ChannelKey
	}
	leaderChanged := target.LeaderNodeID != 0 && s.target.LeaderNodeID != 0 && target.LeaderNodeID != s.target.LeaderNodeID
	if target.LeaderNodeID != 0 {
		s.target.LeaderNodeID = target.LeaderNodeID
	}
	if target.RouteGeneration > s.target.RouteGeneration {
		s.target.RouteGeneration = target.RouteGeneration
	}
	epochAdvanced := false
	if target.Epoch > s.target.Epoch {
		s.target.Epoch = target.Epoch
		epochAdvanced = true
	}
	if target.LeaderEpoch > s.target.LeaderEpoch {
		s.target.LeaderEpoch = target.LeaderEpoch
		epochAdvanced = true
	}
	if epochAdvanced || leaderChanged {
		// Invalidate guard and member/policy cache on leadership transfer or bounce-back.
		s.agentGuard.initialized = false
		s.agentGroupCache = agentGroupStateCache{}
	}
}

func (s *channelState) applySubscriberMutation(update SubscriberMutationUpdate) {
	s.agentGroupCache = agentGroupStateCache{}
	s.target.Large = update.Large
	s.target.SubscriberMutationVersion = update.SubscriberMutationVersion
	if update.Large {
		s.subscriberCache = subscriberCache{}
		return
	}
	if update.Reset {
		s.subscriberCache = subscriberCache{
			ready:           true,
			mutationVersion: update.SubscriberMutationVersion,
			recipients:      recipientsFromUIDs(update.AddedUIDs),
		}
		return
	}
	if !s.subscriberCache.ready {
		return
	}
	s.subscriberCache.remove(update.RemovedUIDs)
	s.subscriberCache.add(update.AddedUIDs)
	s.subscriberCache.mutationVersion = update.SubscriberMutationVersion
}

func (s *channelState) canAdmit(count int) bool {
	if count <= 0 {
		return true
	}
	if s.pendingItemHighWatermark <= 0 {
		return true
	}
	return len(s.pendingItems)+s.appendInflightItems+count <= s.pendingItemHighWatermark
}

func (s *channelState) nextAppendBatch() (uint64, []preparedSend, bool) {
	if len(s.pendingItems) == 0 {
		return 0, nil, false
	}
	if !s.canStartAppend() {
		return 0, nil, false
	}
	items := s.pendingItems
	s.pendingItems = nil
	seq := s.nextAppendSeq
	s.nextAppendSeq++
	s.appendInflight++
	s.appendInflightItems += len(items)
	return seq, items, true
}

func (s *channelState) canStartAppend() bool {
	if len(s.pendingItems) == 0 {
		return false
	}
	limit := s.appendInflightLimit
	if limit <= 0 {
		limit = 1
	}
	return s.appendInflight < limit
}

func (s *channelState) finishAppend(items int) {
	if s.appendInflight > 0 {
		s.appendInflight--
	}
	s.appendInflightItems -= items
	if s.appendInflightItems < 0 {
		s.appendInflightItems = 0
	}
}

func (s *channelState) recordAppendCompletion(event appendCompletedEvent) {
	if event.seq < s.nextAppendDrainSeq {
		return
	}
	if event.seq == s.nextAppendDrainSeq && !s.hasReadyAppendCompletion {
		s.readyAppendCompletion = event
		s.hasReadyAppendCompletion = true
		return
	}
	if s.completedAppends == nil {
		s.completedAppends = make(map[uint64]appendCompletedEvent)
	}
	s.completedAppends[event.seq] = event
}

func (s *channelState) popNextAppendCompletion() (appendCompletedEvent, bool) {
	if s.hasReadyAppendCompletion && s.readyAppendCompletion.seq == s.nextAppendDrainSeq {
		event := s.readyAppendCompletion
		s.readyAppendCompletion = appendCompletedEvent{}
		s.hasReadyAppendCompletion = false
		s.nextAppendDrainSeq++
		return event, true
	}
	if s.completedAppends == nil {
		return appendCompletedEvent{}, false
	}
	event, ok := s.completedAppends[s.nextAppendDrainSeq]
	if !ok {
		return appendCompletedEvent{}, false
	}
	delete(s.completedAppends, s.nextAppendDrainSeq)
	if len(s.completedAppends) == 0 {
		s.completedAppends = nil
	}
	s.nextAppendDrainSeq++
	return event, true
}

// enqueueCommitted transfers an already-reserved durable envelope into the
// per-channel FIFO. Global handoff admission bounds this queue before append.
func (s *channelState) enqueueCommitted(event CommittedEnvelope, reservation postCommitReservation) {
	s.committed = append(s.committed, committedPostCommit{envelope: event, reservation: reservation})
}

func (s *channelState) nextCommitEffect(key string, out *commitEffect) bool {
	if s.commitInflight {
		return false
	}
	if s.commitCursor >= len(s.committed) {
		return false
	}
	limit := commitBatchMaxEvents
	backlog := s.commitBacklog()
	if backlog < limit {
		limit = backlog
	}
	if limit <= 0 {
		return false
	}
	events := s.committed[s.commitCursor : s.commitCursor+limit]
	s.commitAttempts++
	out.key = key
	out.seq = s.nextCommitSeq
	out.attempt = s.commitAttempts
	out.events = append(out.events[:0], events...)
	out.target = s.target
	out.subscriberCache = s.subscriberCache
	s.nextCommitSeq += uint64(limit)
	s.commitInflight = true
	s.commitInflightEvents = limit
	s.commitInflightSeq = out.seq
	s.commitInflightAttempt = out.attempt
	return true
}

func (s *channelState) matchesCommitCompletion(seq uint64, attempt int) bool {
	return s.commitInflight && s.commitInflightSeq == seq && s.commitInflightAttempt == attempt
}

func (s *channelState) recordSubscriberCache(cache subscriberCache) {
	if s.target.Large || !cache.ready || cache.mutationVersion != s.target.SubscriberMutationVersion {
		return
	}
	if s.subscriberCache.sameBacking(cache) {
		return
	}
	s.subscriberCache = cache.clone()
}

func (s *channelState) finishCommit(count int) {
	s.commitInflight = false
	s.commitInflightSeq = 0
	s.commitInflightAttempt = 0
	if count <= 0 {
		count = s.commitInflightEvents
	}
	s.commitInflightEvents = 0
	s.dropCommitted(count)
}

func (s *channelState) finishCommitFailure() {
	s.commitInflight = false
	s.commitInflightSeq = 0
	s.commitInflightAttempt = 0
	s.commitInflightEvents = 0
}

func (s *channelState) cancelCommitDispatch() {
	s.commitInflight = false
	s.commitInflightSeq = 0
	s.commitInflightAttempt = 0
	s.commitInflightEvents = 0
	if s.commitAttempts > 0 {
		s.commitAttempts--
	}
}

func (s *channelState) dropCommitted(count int) {
	if count <= 0 {
		s.commitAttempts = 0
		return
	}
	if s.commitCursor >= len(s.committed) {
		s.commitAttempts = 0
		return
	}
	end := s.commitCursor + count
	if end > len(s.committed) {
		end = len(s.committed)
	}
	for i := s.commitCursor; i < end; i++ {
		s.committed[i] = committedPostCommit{}
	}
	s.commitCursor = end
	s.commitAttempts = 0
	s.pruneCommittedPrefixIfNeeded()
}

func (s *channelState) commitBacklog() int {
	backlog := len(s.committed) - s.commitCursor
	if backlog < 0 {
		return 0
	}
	return backlog
}

// hasPendingWork reports whether the channel has prepared items, in-flight
// appends, or committed envelopes still needing post-commit dispatch.
func (s *channelState) hasPendingWork() bool {
	return len(s.pendingItems) > 0 ||
		s.appendInflight > 0 ||
		s.commitBacklog() > 0 ||
		s.hasReadyAppendCompletion ||
		len(s.completedAppends) > 0
}

// hasRunnableWork reports whether advance can make progress without waiting
// for an in-flight append or commit to complete.
func (s *channelState) hasRunnableWork(includeCommit bool) bool {
	if s.canStartAppend() {
		return true
	}
	return includeCommit && !s.commitInflight && s.commitBacklog() > 0
}

func (s *channelState) pruneCommittedPrefixIfNeeded() {
	if s.commitCursor == 0 {
		return
	}
	if s.commitCursor >= len(s.committed) {
		if cap(s.committed) <= maxRetainedCommittedCap {
			s.committed = s.committed[:0]
		} else {
			s.committed = nil
		}
		s.commitCursor = 0
		return
	}
	if s.commitCursor < committedCompactMinPrefix || s.commitCursor*2 < len(s.committed) {
		return
	}
	copy(s.committed, s.committed[s.commitCursor:])
	clear(s.committed[len(s.committed)-s.commitCursor:])
	s.committed = s.committed[:len(s.committed)-s.commitCursor]
	s.commitCursor = 0
}

func (c subscriberCache) clone() subscriberCache {
	c.recipients = append([]Recipient(nil), c.recipients...)
	return c
}

func (c subscriberCache) matches(target AuthorityTarget) bool {
	return !target.Large && c.ready && c.mutationVersion == target.SubscriberMutationVersion
}

// sameBacking reports whether two caches already share the same immutable recipient snapshot.
func (c subscriberCache) sameBacking(other subscriberCache) bool {
	if c.ready != other.ready || c.mutationVersion != other.mutationVersion || len(c.recipients) != len(other.recipients) {
		return false
	}
	if len(c.recipients) == 0 {
		return true
	}
	return &c.recipients[0] == &other.recipients[0]
}

func (c *subscriberCache) remove(uids []string) {
	if c == nil || len(uids) == 0 || len(c.recipients) == 0 {
		return
	}
	removed := make(map[string]struct{}, len(uids))
	for _, uid := range uids {
		if uid != "" {
			removed[uid] = struct{}{}
		}
	}
	if len(removed) == 0 {
		return
	}
	out := c.recipients[:0]
	for _, recipient := range c.recipients {
		if _, ok := removed[recipient.UID]; ok {
			continue
		}
		out = append(out, recipient)
	}
	clear(c.recipients[len(out):])
	c.recipients = out
}

func (c *subscriberCache) add(uids []string) {
	if c == nil || len(uids) == 0 {
		return
	}
	seen := make(map[string]struct{}, len(c.recipients)+len(uids))
	for _, recipient := range c.recipients {
		if recipient.UID != "" {
			seen[recipient.UID] = struct{}{}
		}
	}
	for _, uid := range uids {
		if uid == "" {
			continue
		}
		if _, ok := seen[uid]; ok {
			continue
		}
		seen[uid] = struct{}{}
		c.recipients = append(c.recipients, Recipient{UID: uid})
	}
}
