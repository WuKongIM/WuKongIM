package channelappend

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
)

const (
	maxPooledPlanRecipients      = 1024
	maxLargePooledPlanRecipients = 16384
	largePlanBackingSlots        = 16
	mediumPlanBackingSlots       = 128
	smallPlanBackingSlots        = 64
	maxPooledPlanTargets         = 512
	maxPooledPlanExtraTokens     = 32
	minPooledPlanRecipientCap    = 32
	minPooledPlanTargetCap       = 16
)

// planBackingAllocCap rounds need up to the next power of two >= minCap,
// clamped to maxCap so pooled backing slices avoid staircase reallocations
// across mixed group sizes without exceeding recycle() retention caps.
func planBackingAllocCap(need, minCap, maxCap int) int {
	if need > maxCap {
		return need
	}
	c := minCap
	if c < 1 {
		c = 1
	}
	for c < need && c < maxCap {
		c <<= 1
	}
	if c > maxCap {
		c = maxCap
	}
	return c
}

func isReleasingDeliveryEnqueuer(enqueuer OnlineDeliveryEnqueuer) bool {
	rel, ok := enqueuer.(ReleasingDeliveryEnqueuer)
	return ok && rel.ReleasesDeliveryPlans()
}

func isPayloadLeaseDeliveryEnqueuer(enqueuer OnlineDeliveryEnqueuer) bool {
	rel, ok := enqueuer.(NonRetainingDeliveryPayloadEnqueuer)
	return ok && rel.ReleasesDeliveryPlans() && rel.ReleasesDeliveryPayloads()
}

// payloadLeasePlanReleaser releases one retained PayloadLease reference when a
// RecipientDeliveryPlan completes on paths without a pooled plan backing.
type payloadLeasePlanReleaser struct {
	lease    PayloadLease
	released atomic.Bool
}

func (r *payloadLeasePlanReleaser) Release() {
	if r == nil {
		return
	}
	if r.released.CompareAndSwap(false, true) {
		lease := r.lease
		r.lease = nil
		if lease != nil {
			lease.ReleasePayload()
		}
	}
}

// smallRecipientPlanBacking pools the 1-2 recipient and 1-2 target backing
// arrays for person-chat RecipientDeliveryPlans consumed by a releasing
// OnlineDeliveryEnqueuer.
type smallRecipientPlanBacking struct {
	refs         atomic.Int32
	payloadLease PayloadLease
	recipients   [2]Recipient
	targets      [2]onlinedelivery.RecipientTargetBatch
}

var smallPlanBackingPool = sync.Pool{
	New: func() any {
		return &smallRecipientPlanBacking{}
	},
}

var smallPlanBackingFreelist struct {
	mu    sync.Mutex
	items [smallPlanBackingSlots]*smallRecipientPlanBacking
	count int
}

func acquireSmallPlanBacking() *smallRecipientPlanBacking {
	smallPlanBackingFreelist.mu.Lock()
	if smallPlanBackingFreelist.count > 0 {
		smallPlanBackingFreelist.count--
		b := smallPlanBackingFreelist.items[smallPlanBackingFreelist.count]
		smallPlanBackingFreelist.items[smallPlanBackingFreelist.count] = nil
		smallPlanBackingFreelist.mu.Unlock()
		b.payloadLease = nil
		b.refs.Store(1)
		return b
	}
	smallPlanBackingFreelist.mu.Unlock()
	b := smallPlanBackingPool.Get().(*smallRecipientPlanBacking)
	b.payloadLease = nil
	b.refs.Store(1)
	return b
}

func (b *smallRecipientPlanBacking) Release() {
	if b == nil {
		return
	}
	if b.refs.CompareAndSwap(1, 0) {
		lease := b.payloadLease
		b.payloadLease = nil
		b.recipients = [2]Recipient{}
		b.targets = [2]onlinedelivery.RecipientTargetBatch{}
		smallPlanBackingFreelist.mu.Lock()
		if smallPlanBackingFreelist.count < smallPlanBackingSlots {
			smallPlanBackingFreelist.items[smallPlanBackingFreelist.count] = b
			smallPlanBackingFreelist.count++
			smallPlanBackingFreelist.mu.Unlock()
			if lease != nil {
				lease.ReleasePayload()
			}
			return
		}
		smallPlanBackingFreelist.mu.Unlock()
		smallPlanBackingPool.Put(b)
		if lease != nil {
			lease.ReleasePayload()
		}
	}
}

type planRefToken struct {
	backing  *recipientPlanBacking
	released atomic.Bool
}

func (t *planRefToken) Release() {
	if t == nil {
		return
	}
	if t.released.CompareAndSwap(false, true) {
		b := t.backing
		t.backing = nil
		b.releaseOne()
	}
}

// recipientPlanBacking pools the grouped Recipient and RecipientTargetBatch
// backing slices across one group dispatch when enqueued to a releasing
// OnlineDeliveryEnqueuer. Single-plan dispatches use b directly via an
// idempotent CAS; multi-plan dispatches issue one idempotent planRefToken per
// plan (inline for up to 4 plans, then pooled extraTokens up to 32) so
// out-of-order and double Releases stay safe without per-plan allocations.
type recipientPlanBacking struct {
	refs             atomic.Int32
	largeTier        bool
	payloadLease     PayloadLease
	recipients       []Recipient
	targets          []onlinedelivery.RecipientTargetBatch
	inlineTokens     [4]planRefToken
	inlineTokenCount int
	extraTokens      []planRefToken
	extraTokenCount  int
}

var groupPlanBackingPool = sync.Pool{
	New: func() any {
		return &recipientPlanBacking{}
	},
}

// largePlanBackingPool overflows burst concurrent large-group dispatches beyond
// the GC-surviving largePlanBackingFreelist so >16 concurrent large groups reuse
// their multi-hundred-KiB recipient slices between GC cycles.
var largePlanBackingPool = sync.Pool{
	New: func() any {
		return &recipientPlanBacking{largeTier: true}
	},
}

// largePlanBackingFreelist retains a tiny bounded number of large-group
// recipientPlanBacking buffers (1,025..16,384 recipients) across GC cycles so
// 4,096..10,000-member group dispatches and 100k paged dispatches avoid
// allocating fresh recipient/target backing slices per message.
var largePlanBackingFreelist struct {
	mu    sync.Mutex
	items [largePlanBackingSlots]*recipientPlanBacking
	count int
}

var mediumPlanBackingFreelist struct {
	mu    sync.Mutex
	items [mediumPlanBackingSlots]*recipientPlanBacking
	count int
}

func acquireRecipientPlanBacking(recipientCount int) *recipientPlanBacking {
	if recipientCount <= 0 || recipientCount > maxLargePooledPlanRecipients {
		return nil
	}
	var b *recipientPlanBacking
	if recipientCount > maxPooledPlanRecipients {
		largePlanBackingFreelist.mu.Lock()
		if largePlanBackingFreelist.count > 0 {
			largePlanBackingFreelist.count--
			b = largePlanBackingFreelist.items[largePlanBackingFreelist.count]
			largePlanBackingFreelist.items[largePlanBackingFreelist.count] = nil
		}
		largePlanBackingFreelist.mu.Unlock()
		if b == nil {
			b = largePlanBackingPool.Get().(*recipientPlanBacking)
		}
		b.largeTier = true
	} else {
		mediumPlanBackingFreelist.mu.Lock()
		if mediumPlanBackingFreelist.count > 0 {
			mediumPlanBackingFreelist.count--
			b = mediumPlanBackingFreelist.items[mediumPlanBackingFreelist.count]
			mediumPlanBackingFreelist.items[mediumPlanBackingFreelist.count] = nil
		}
		mediumPlanBackingFreelist.mu.Unlock()
		if b == nil {
			b = groupPlanBackingPool.Get().(*recipientPlanBacking)
		}
		b.largeTier = false
	}
	b.payloadLease = nil
	b.inlineTokenCount = 0
	b.extraTokenCount = 0
	b.refs.Store(0)
	maxRecCap := maxPooledPlanRecipients
	if b.largeTier {
		maxRecCap = maxLargePooledPlanRecipients
	}
	if cap(b.recipients) < recipientCount {
		allocCap := planBackingAllocCap(recipientCount, minPooledPlanRecipientCap, maxRecCap)
		b.recipients = make([]Recipient, recipientCount, allocCap)
	} else {
		b.recipients = b.recipients[:recipientCount]
	}
	return b
}

func (b *recipientPlanBacking) ensureTargetsCap(targetCount int) []onlinedelivery.RecipientTargetBatch {
	if cap(b.targets) < targetCount {
		allocCap := planBackingAllocCap(targetCount, minPooledPlanTargetCap, maxPooledPlanTargets)
		b.targets = make([]onlinedelivery.RecipientTargetBatch, 0, allocCap)
	} else {
		b.targets = b.targets[:0]
	}
	return b.targets
}

func (b *recipientPlanBacking) acquirePlanToken() *planRefToken {
	b.refs.Add(1)
	if b.inlineTokenCount < len(b.inlineTokens) {
		tok := &b.inlineTokens[b.inlineTokenCount]
		b.inlineTokenCount++
		tok.backing = b
		tok.released.Store(false)
		return tok
	}
	if b.extraTokenCount < maxPooledPlanExtraTokens {
		idx := b.extraTokenCount
		if idx >= len(b.extraTokens) {
			if cap(b.extraTokens) < maxPooledPlanExtraTokens {
				// Pre-size once to the bounded cap so pointers into b.extraTokens
				// never move if a later plan in the same dispatch acquires another token.
				grown := make([]planRefToken, maxPooledPlanExtraTokens)
				b.extraTokens = grown
			} else {
				b.extraTokens = b.extraTokens[:maxPooledPlanExtraTokens]
			}
		}
		b.extraTokenCount++
		tok := &b.extraTokens[idx]
		tok.backing = b
		tok.released.Store(false)
		return tok
	}
	return &planRefToken{backing: b}
}

// Release implements onlinedelivery.PlanReleaser for the single-plan fast path.
func (b *recipientPlanBacking) Release() {
	if b == nil {
		return
	}
	if b.refs.CompareAndSwap(1, 0) {
		b.recycle()
	}
}

func (b *recipientPlanBacking) releaseOne() {
	if b == nil {
		return
	}
	if b.refs.Add(-1) == 0 {
		b.recycle()
	}
}

func (b *recipientPlanBacking) recycle() {
	if b == nil {
		return
	}
	lease := b.payloadLease
	b.payloadLease = nil
	clear(b.recipients)
	clear(b.targets)
	for i := 0; i < b.inlineTokenCount; i++ {
		b.inlineTokens[i].backing = nil
		b.inlineTokens[i].released.Store(false)
	}
	b.inlineTokenCount = 0
	for i := 0; i < b.extraTokenCount; i++ {
		b.extraTokens[i].backing = nil
		b.extraTokens[i].released.Store(false)
	}
	b.extraTokenCount = 0
	maxRecCap := maxPooledPlanRecipients
	if b.largeTier {
		maxRecCap = maxLargePooledPlanRecipients
	}
	if cap(b.recipients) > maxRecCap {
		b.recipients = nil
	} else {
		b.recipients = b.recipients[:0]
	}
	if cap(b.targets) > maxPooledPlanTargets {
		b.targets = nil
	} else {
		b.targets = b.targets[:0]
	}
	if !b.largeTier && cap(b.extraTokens) > maxPooledPlanExtraTokens {
		b.extraTokens = nil
	}
	if b.largeTier {
		largePlanBackingFreelist.mu.Lock()
		if largePlanBackingFreelist.count < largePlanBackingSlots {
			largePlanBackingFreelist.items[largePlanBackingFreelist.count] = b
			largePlanBackingFreelist.count++
			largePlanBackingFreelist.mu.Unlock()
			if lease != nil {
				lease.ReleasePayload()
			}
			return
		}
		largePlanBackingFreelist.mu.Unlock()
		largePlanBackingPool.Put(b)
		if lease != nil {
			lease.ReleasePayload()
		}
		return
	}
	mediumPlanBackingFreelist.mu.Lock()
	if mediumPlanBackingFreelist.count < mediumPlanBackingSlots {
		mediumPlanBackingFreelist.items[mediumPlanBackingFreelist.count] = b
		mediumPlanBackingFreelist.count++
		mediumPlanBackingFreelist.mu.Unlock()
		if lease != nil {
			lease.ReleasePayload()
		}
		return
	}
	mediumPlanBackingFreelist.mu.Unlock()
	groupPlanBackingPool.Put(b)
	if lease != nil {
		lease.ReleasePayload()
	}
}

// Bound each snapshot read before the Slot store allocates its row page.
const subscriberSnapshotLoadLimit = 1024

const (
	inlineRecipientAuthorityUIDLimit = 512
	inlineRecipientAuthorityUIDSlots = 1024
)

type inlineRecipientAuthorityUIDTable struct {
	// hashes stores the allocation-free FNV-1a hash for each occupied probe slot.
	hashes [inlineRecipientAuthorityUIDSlots]uint64
	// positions stores the authority UID index plus one; zero marks an empty probe slot.
	positions [inlineRecipientAuthorityUIDSlots]uint16
}

// lookupOrInsert resolves one UID against the inline table and records nextIndex when absent.
func (t *inlineRecipientAuthorityUIDTable) lookupOrInsert(uid string, authorityUIDs []string, nextIndex int) (int, bool) {
	hash := hashString64(uid)
	position := int(hash & (inlineRecipientAuthorityUIDSlots - 1))
	for {
		indexPlusOne := t.positions[position]
		if indexPlusOne == 0 {
			t.hashes[position] = hash
			t.positions[position] = uint16(nextIndex + 1)
			return nextIndex, false
		}
		index := int(indexPlusOne - 1)
		if t.hashes[position] == hash && authorityUIDs[index] == uid {
			return index, true
		}
		position = (position + 1) & (inlineRecipientAuthorityUIDSlots - 1)
	}
}

type recipientDispatchResult struct {
	// subscriberCache carries a successfully loaded non-large recipient snapshot.
	subscriberCache subscriberCache
}

type recipientSetDispatchResult struct{}

type normalizedRecipientAuthoritySet struct {
	// recipients preserves the normalized delivery input order, including duplicate UIDs.
	recipients []Recipient
	// authorityUIDs contains each UID once for aligned authority resolution.
	authorityUIDs []string
	// authorityRecipient marks authorityUIDs entries that also receive delivery.
	authorityRecipient []bool
	// recipientAuthorityIndexes maps each recipient back to its authorityUIDs entry.
	recipientAuthorityIndexes []int
	// uniqueRecipientCount counts distinct normalized recipient UIDs.
	uniqueRecipientCount int
}

// recipientDispatchScratch owns page-local indexes that can be reused after
// each delivery plan has taken ownership of its grouped recipient storage.
type recipientDispatchScratch struct {
	largeTier                 bool
	inlineUIDs                inlineRecipientAuthorityUIDTable
	seen                      map[string]int
	authorityUIDs             []string
	authorityRecipient        []bool
	recipientAuthorityIndexes []int
	normalizedRecipients      []Recipient
	authorityResults          []RecipientAuthorityResult
	groups                    []recipientAuthorityGroup
	deliveryOrder             []int
	authorityGroupIndexes     []int
	recipientGroupIndexes     []int
	firstGroupByHashSlot      [256]uint32
}

const (
	// Small/medium groups (<= 512) use the inline UID hash table and never
	// retain a Go map or large slice backing arrays in the general sync.Pool.
	maxSmallPooledRecipientDispatchScratchCap = inlineRecipientAuthorityUIDLimit
	// Large non-paged groups (513..16384, such as 1k..10k GroupLarge channels)
	// and 1024-item subscriber pages use a bounded GC-surviving freelist so
	// periodic GC cycles do not repeatedly reallocate MB-sized scratch buffers.
	maxLargePooledRecipientDispatchScratchCap = 16384
	largeRecipientDispatchScratchSlots        = 8
	mediumRecipientDispatchScratchSlots       = 16
	linearRecipientAuthorityUIDLimit          = 16
	linearRecipientGroupScanLimit             = 8
)

var recipientDispatchScratchPool = sync.Pool{
	New: func() any {
		return &recipientDispatchScratch{}
	},
}

var largeRecipientDispatchScratchFreelist struct {
	mu    sync.Mutex
	items [largeRecipientDispatchScratchSlots]*recipientDispatchScratch
	count int
}

var mediumRecipientDispatchScratchFreelist struct {
	mu    sync.Mutex
	items [mediumRecipientDispatchScratchSlots]*recipientDispatchScratch
	count int
}

func acquireRecipientDispatchScratch(recipientCount int) *recipientDispatchScratch {
	if recipientCount > inlineRecipientAuthorityUIDLimit && recipientCount <= maxLargePooledRecipientDispatchScratchCap {
		largeRecipientDispatchScratchFreelist.mu.Lock()
		if largeRecipientDispatchScratchFreelist.count > 0 {
			largeRecipientDispatchScratchFreelist.count--
			s := largeRecipientDispatchScratchFreelist.items[largeRecipientDispatchScratchFreelist.count]
			largeRecipientDispatchScratchFreelist.items[largeRecipientDispatchScratchFreelist.count] = nil
			largeRecipientDispatchScratchFreelist.mu.Unlock()
			return s
		}
		largeRecipientDispatchScratchFreelist.mu.Unlock()
		return &recipientDispatchScratch{largeTier: true}
	}
	mediumRecipientDispatchScratchFreelist.mu.Lock()
	if mediumRecipientDispatchScratchFreelist.count > 0 {
		mediumRecipientDispatchScratchFreelist.count--
		s := mediumRecipientDispatchScratchFreelist.items[mediumRecipientDispatchScratchFreelist.count]
		mediumRecipientDispatchScratchFreelist.items[mediumRecipientDispatchScratchFreelist.count] = nil
		mediumRecipientDispatchScratchFreelist.mu.Unlock()
		return s
	}
	mediumRecipientDispatchScratchFreelist.mu.Unlock()
	return recipientDispatchScratchPool.Get().(*recipientDispatchScratch)
}

func releaseRecipientDispatchScratch(s *recipientDispatchScratch) {
	if s == nil {
		return
	}
	clear(s.authorityUIDs)
	clear(s.normalizedRecipients)
	clear(s.authorityResults)
	clear(s.groups)
	maxCap := maxSmallPooledRecipientDispatchScratchCap
	if s.largeTier {
		maxCap = maxLargePooledRecipientDispatchScratchCap
	}
	if cap(s.authorityUIDs) > maxCap {
		s.authorityUIDs = nil
	} else {
		s.authorityUIDs = s.authorityUIDs[:0]
	}
	if cap(s.authorityRecipient) > maxCap {
		s.authorityRecipient = nil
	} else {
		s.authorityRecipient = s.authorityRecipient[:0]
	}
	if cap(s.recipientAuthorityIndexes) > maxCap {
		s.recipientAuthorityIndexes = nil
	} else {
		s.recipientAuthorityIndexes = s.recipientAuthorityIndexes[:0]
	}
	if cap(s.normalizedRecipients) > maxCap {
		s.normalizedRecipients = nil
	} else {
		s.normalizedRecipients = s.normalizedRecipients[:0]
	}
	if cap(s.authorityResults) > maxCap {
		s.authorityResults = nil
	} else {
		s.authorityResults = s.authorityResults[:0]
	}
	if cap(s.groups) > maxCap {
		s.groups = nil
	} else {
		s.groups = s.groups[:0]
	}
	if cap(s.deliveryOrder) > maxCap {
		s.deliveryOrder = nil
	} else {
		s.deliveryOrder = s.deliveryOrder[:0]
	}
	if cap(s.authorityGroupIndexes) > maxCap {
		s.authorityGroupIndexes = nil
	} else {
		s.authorityGroupIndexes = s.authorityGroupIndexes[:0]
	}
	if cap(s.recipientGroupIndexes) > maxCap {
		s.recipientGroupIndexes = nil
	} else {
		s.recipientGroupIndexes = s.recipientGroupIndexes[:0]
	}
	if !s.largeTier || len(s.seen) > maxCap {
		s.seen = nil
	} else if s.seen != nil {
		clear(s.seen)
	}
	if s.largeTier {
		largeRecipientDispatchScratchFreelist.mu.Lock()
		if largeRecipientDispatchScratchFreelist.count < largeRecipientDispatchScratchSlots {
			largeRecipientDispatchScratchFreelist.items[largeRecipientDispatchScratchFreelist.count] = s
			largeRecipientDispatchScratchFreelist.count++
		}
		largeRecipientDispatchScratchFreelist.mu.Unlock()
		return
	}
	mediumRecipientDispatchScratchFreelist.mu.Lock()
	if mediumRecipientDispatchScratchFreelist.count < mediumRecipientDispatchScratchSlots {
		mediumRecipientDispatchScratchFreelist.items[mediumRecipientDispatchScratchFreelist.count] = s
		mediumRecipientDispatchScratchFreelist.count++
		mediumRecipientDispatchScratchFreelist.mu.Unlock()
		return
	}
	mediumRecipientDispatchScratchFreelist.mu.Unlock()
	recipientDispatchScratchPool.Put(s)
}

type smallRecipientDispatchScratch struct {
	uids    [2]string
	results [2]RecipientAuthorityResult
}

var smallRecipientDispatchScratchPool = sync.Pool{
	New: func() any {
		return &smallRecipientDispatchScratch{}
	},
}

func acquireSmallRecipientDispatchScratch() *smallRecipientDispatchScratch {
	return smallRecipientDispatchScratchPool.Get().(*smallRecipientDispatchScratch)
}

func releaseSmallRecipientDispatchScratch(s *smallRecipientDispatchScratch) {
	if s == nil {
		return
	}
	s.uids = [2]string{}
	s.results = [2]RecipientAuthorityResult{}
	smallRecipientDispatchScratchPool.Put(s)
}

type recipientAuthorityGroup struct {
	// target is the exact fenced authority shared by this group.
	target RecipientAuthorityTarget
	// recipientCount sizes the delivery slice before the fill pass.
	recipientCount int
	// recipients preserves delivery order for UIDs owned by target.
	recipients []Recipient
	// deliverySeen reports whether target has at least one delivery recipient.
	deliverySeen bool
}

type recipientAuthorityGrouping struct {
	// groups stores one entry per distinct exact authority target.
	groups []recipientAuthorityGroup
	// deliveryOrder preserves first-seen target order for delivery dispatch.
	deliveryOrder []int
}

func dispatchCommittedRecipients(ctx context.Context, event CommittedEnvelope, ports commitPorts) error {
	target := AuthorityTarget{
		ChannelID: ChannelID{ID: event.ChannelID, Type: event.ChannelType},
		Large:     true,
	}
	_, err := dispatchCommittedRecipientsForTarget(ctx, target, event, subscriberCache{}, ports)
	return err
}

func dispatchCommittedRecipientsForTarget(ctx context.Context, target AuthorityTarget, event CommittedEnvelope, cache subscriberCache, ports commitPorts) (recipientDispatchResult, error) {
	return dispatchRecipientsForTarget(ctx, onlinedelivery.ModeDurable, target, event, cache, ports)
}

func dispatchRecipientsForTarget(ctx context.Context, mode onlinedelivery.Mode, target AuthorityTarget, event CommittedEnvelope, cache subscriberCache, ports commitPorts) (recipientDispatchResult, error) {
	enqueuer := ports.deliveryEnqueuer
	if enqueuer == nil {
		return recipientDispatchResult{}, nil
	}
	if err := contextErr(ctx); err != nil {
		return recipientDispatchResult{}, withPostCommitFailureDetail(err, PostCommitFailureDetail{Phase: "context"})
	}
	if len(event.MessageScopedUIDs) > 0 {
		_, err := dispatchRecipientSetResultForMode(ctx, mode, event, recipientsFromUIDs(event.MessageScopedUIDs), ports)
		return recipientDispatchResult{}, err
	}
	if event.ChannelType == channelTypePerson {
		// Resolve participants from the source ID, retaining the command ID on the event.
		sourceID, _ := ports.commandChannels.FromCommandChannel(event.ChannelID)
		left, right, err := runtimechannelid.DecodePersonChannel(sourceID)
		if err != nil {
			return recipientDispatchResult{}, withPostCommitFailureDetail(err, PostCommitFailureDetail{Phase: "person_channel_decode"})
		}
		personRecipients := [2]Recipient{{UID: left}, {UID: right}}
		_, dispatchErr := dispatchSmallRecipientSetForMode(ctx, mode, event, personRecipients[:], ports)
		return recipientDispatchResult{}, dispatchErr
	}
	if event.ChannelType == channelTypeThread {
		parsed, err := runtimechannelid.DecodeThreadChannel(event.ChannelID)
		if err != nil {
			return recipientDispatchResult{}, withPostCommitFailureDetail(err, PostCommitFailureDetail{Phase: "thread_channel_decode"})
		}
		if parsed.ParentChannelType == channelTypePerson {
			left, right, decErr := runtimechannelid.DecodePersonChannel(parsed.ParentChannelID)
			if decErr != nil {
				return recipientDispatchResult{}, withPostCommitFailureDetail(decErr, PostCommitFailureDetail{Phase: "person_channel_decode"})
			}
			personRecipients := [2]Recipient{{UID: left}, {UID: right}}
			_, dispatchErr := dispatchSmallRecipientSetForMode(ctx, mode, event, personRecipients[:], ports)
			return recipientDispatchResult{}, dispatchErr
		}
		if parsed.ParentChannelType == channelTypeAgentGroup {
			return dispatchAgentGroupRecipients(ctx, mode, target, parsed.ParentChannelID, true, event, ports)
		}
		// Derived threads have no parent-group membership version fence; always page parent subscribers.
		return dispatchSubscriberPagesForChannel(ctx, mode, ChannelID{ID: parsed.ParentChannelID, Type: parsed.ParentChannelType}, event, ports)
	}
	// Command runtime metadata has no version fence for the source group's
	// membership. Read bounded source pages on each send instead of reusing a
	// snapshot fenced by the command Channel's unrelated mutation version.
	_, command := ports.commandChannels.FromCommandChannel(event.ChannelID)
	if event.ChannelType == channelTypeAgentGroup && !command {
		return dispatchAgentGroupRecipients(ctx, mode, target, event.ChannelID, false, event, ports)
	}
	if target.Large || command {
		return dispatchSubscriberPages(ctx, mode, event, ports)
	}
	return dispatchSubscriberSnapshot(ctx, mode, target, event, cache, ports)
}

func dispatchSubscriberPages(ctx context.Context, mode onlinedelivery.Mode, event CommittedEnvelope, ports commitPorts) (recipientDispatchResult, error) {
	sourceID, _ := ports.commandChannels.FromCommandChannel(event.ChannelID)
	return dispatchSubscriberPagesForChannel(ctx, mode, ChannelID{ID: sourceID, Type: event.ChannelType}, event, ports)
}

func dispatchSubscriberPagesForChannel(ctx context.Context, mode onlinedelivery.Mode, subscriberChannel ChannelID, event CommittedEnvelope, ports commitPorts) (recipientDispatchResult, error) {
	if ports.subscribers == nil {
		return recipientDispatchResult{}, nil
	}
	pageSize := boundedPositive(ports.subscriberPageSize, defaultSubscriberScanPageSize)
	cursor := ""
	var result recipientDispatchResult
	scratch := acquireRecipientDispatchScratch(pageSize)
	defer releaseRecipientDispatchScratch(scratch)
	for {
		previousCursor := cursor
		if err := contextErr(ctx); err != nil {
			return result, withPostCommitFailureDetail(err, PostCommitFailureDetail{Phase: "context"})
		}
		page, err := ports.subscribers.NextSubscriberPage(ctx, SubscriberPageRequest{
			ChannelID: subscriberChannel,
			Cursor:    cursor,
			Limit:     pageSize,
		})
		if err != nil {
			return result, withPostCommitFailureDetail(err, PostCommitFailureDetail{Phase: "subscriber_page"})
		}
		if !page.Done && (page.Cursor == "" || page.Cursor == previousCursor) {
			return result, withPostCommitFailureDetail(ErrInvalidSubscriberCursor, PostCommitFailureDetail{
				Phase:          "subscriber_cursor",
				RecipientCount: len(page.Recipients),
			})
		}
		_, dispatchErr := dispatchRecipientSetResultForModeWithScratch(ctx, mode, event, page.Recipients, ports, scratch)
		if dispatchErr != nil {
			return result, dispatchErr
		}
		if page.Done {
			return result, nil
		}
		cursor = page.Cursor
	}
}

func dispatchSubscriberSnapshot(ctx context.Context, mode onlinedelivery.Mode, target AuthorityTarget, event CommittedEnvelope, cache subscriberCache, ports commitPorts) (recipientDispatchResult, error) {
	if ports.subscribers == nil {
		return recipientDispatchResult{}, nil
	}
	if cache.matches(target) {
		_, err := dispatchRecipientSetResultForMode(ctx, mode, event, cache.recipients, ports)
		return recipientDispatchResult{subscriberCache: cache}, err
	}
	if err := contextErr(ctx); err != nil {
		return recipientDispatchResult{}, withPostCommitFailureDetail(err, PostCommitFailureDetail{Phase: "context"})
	}
	var recipients []Recipient
	cursor := ""
	for {
		if err := contextErr(ctx); err != nil {
			return recipientDispatchResult{}, withPostCommitFailureDetail(err, PostCommitFailureDetail{Phase: "context"})
		}
		page, err := ports.subscribers.NextSubscriberPage(ctx, SubscriberPageRequest{
			ChannelID: ChannelID{ID: event.ChannelID, Type: event.ChannelType},
			Cursor:    cursor,
			Limit:     subscriberSnapshotLoadLimit,
		})
		if err != nil {
			return recipientDispatchResult{}, withPostCommitFailureDetail(err, PostCommitFailureDetail{Phase: "subscriber_snapshot"})
		}
		if !page.Done && (page.Cursor == "" || page.Cursor == cursor) {
			return recipientDispatchResult{}, withPostCommitFailureDetail(ErrInvalidSubscriberCursor, PostCommitFailureDetail{
				Phase: "subscriber_cursor", RecipientCount: len(page.Recipients),
			})
		}
		recipients = append(recipients, page.Recipients...)
		if page.Done {
			break
		}
		cursor = page.Cursor
	}
	nextCache := subscriberCache{
		ready:           true,
		mutationVersion: target.SubscriberMutationVersion,
		recipients:      recipients,
	}
	_, err := dispatchRecipientSetResultForMode(ctx, mode, event, recipients, ports)
	if err != nil {
		return recipientDispatchResult{}, err
	}
	return recipientDispatchResult{subscriberCache: nextCache}, nil
}

func dispatchRecipientSet(ctx context.Context, event CommittedEnvelope, recipients []Recipient, ports commitPorts) error {
	_, err := dispatchRecipientSetResult(ctx, event, recipients, ports)
	return err
}

func dispatchRecipientSetResult(ctx context.Context, event CommittedEnvelope, recipients []Recipient, ports commitPorts) (recipientSetDispatchResult, error) {
	return dispatchRecipientSetResultForMode(ctx, onlinedelivery.ModeDurable, event, recipients, ports)
}

const ultraLargeRecipientChunkTarget = 8192

func dispatchRecipientSetResultForMode(ctx context.Context, mode onlinedelivery.Mode, event CommittedEnvelope, recipients []Recipient, ports commitPorts) (recipientSetDispatchResult, error) {
	if len(recipients) == 0 || ports.deliveryEnqueuer == nil {
		return recipientSetDispatchResult{}, nil
	}
	if len(recipients) <= 2 {
		return dispatchSmallRecipientSetForMode(ctx, mode, event, recipients, ports)
	}
	batchSize := boundedPositive(ports.recipientBatchSize, defaultRecipientBatchSize)
	if len(recipients) > maxLargePooledRecipientDispatchScratchCap && batchSize <= maxLargePooledRecipientDispatchScratchCap {
		// Chunk ultra-large non-paged snapshots (such as 100k-member groups) into
		// batchSize-aligned windows inside the pooled large-tier scratch/route/plan
		// ceiling so each send reuses bounded buffers instead of allocating ~20 MiB.
		chunkSize := ultraLargeRecipientChunkTarget
		if batchSize > chunkSize {
			chunkSize = maxLargePooledRecipientDispatchScratchCap
		}
		chunkSize -= chunkSize % batchSize
		if chunkSize <= 0 {
			chunkSize = batchSize
		}
		scratch := acquireRecipientDispatchScratch(chunkSize)
		defer releaseRecipientDispatchScratch(scratch)
		for start := 0; start < len(recipients); start += chunkSize {
			if err := contextErr(ctx); err != nil {
				return recipientSetDispatchResult{}, withPostCommitFailureDetail(err, PostCommitFailureDetail{Phase: "context"})
			}
			end := start + chunkSize
			if end > len(recipients) {
				end = len(recipients)
			}
			if _, err := dispatchRecipientSetResultForModeWithScratch(ctx, mode, event, recipients[start:end], ports, scratch); err != nil {
				return recipientSetDispatchResult{}, err
			}
		}
		return recipientSetDispatchResult{}, nil
	}
	scratch := acquireRecipientDispatchScratch(len(recipients))
	defer releaseRecipientDispatchScratch(scratch)
	return dispatchRecipientSetResultForModeWithScratch(ctx, mode, event, recipients, ports, scratch)
}

// dispatchSmallRecipientSetForMode handles 1- and 2-recipient dispatches (such
// as person chats) without acquiring or clearing the 11.5 KiB multi-recipient
// scratch table, preserving identical normalization, deduplication, validation,
// batching, and ownership semantics.
func dispatchSmallRecipientSetForMode(
	ctx context.Context,
	mode onlinedelivery.Mode,
	event CommittedEnvelope,
	recipients []Recipient,
	ports commitPorts,
) (recipientSetDispatchResult, error) {
	enqueuer := ports.deliveryEnqueuer
	if len(recipients) == 0 || enqueuer == nil {
		return recipientSetDispatchResult{}, nil
	}
	var norm [2]Recipient
	normCount := 0
	for _, recipient := range recipients {
		uid := strings.TrimSpace(recipient.UID)
		if uid == "" {
			continue
		}
		recipient.UID = uid
		norm[normCount] = recipient
		normCount++
	}
	if normCount == 0 {
		return recipientSetDispatchResult{}, nil
	}
	if ports.recipientAuthorityResolver == nil {
		return recipientSetDispatchResult{}, withPostCommitFailureDetail(
			errors.New("channelappend: recipient authority resolver required"),
			PostCommitFailureDetail{Phase: "recipient_route_resolve"},
		)
	}

	scratch := acquireSmallRecipientDispatchScratch()
	defer releaseSmallRecipientDispatchScratch(scratch)

	uidCount := 1
	scratch.uids[0] = norm[0].UID
	secondAuthIdx := 0
	if normCount == 2 && norm[1].UID != norm[0].UID {
		scratch.uids[1] = norm[1].UID
		uidCount = 2
		secondAuthIdx = 1
	}

	results, resolveErr := resolveRecipientAuthorityTargetsInto(
		ctx,
		ports.recipientAuthorityResolver,
		scratch.uids[:uidCount],
		scratch.results[:0],
	)
	if resolveErr != nil {
		return recipientSetDispatchResult{}, withPostCommitFailureDetail(resolveErr, PostCommitFailureDetail{
			Phase:          "recipient_route_resolve",
			UID:            norm[0].UID,
			UIDCount:       uidCount,
			RecipientCount: normCount,
		})
	}
	if len(results) != uidCount {
		return recipientSetDispatchResult{}, fmt.Errorf("channelappend: aligned recipient authority result count %d does not match UID count %d: %w", len(results), uidCount, ErrRouteNotReady)
	}

	for i := 0; i < normCount; i++ {
		authIdx := 0
		if i == 1 {
			authIdx = secondAuthIdx
		}
		res := results[authIdx]
		if res.Err != nil {
			return recipientSetDispatchResult{}, withPostCommitFailureDetail(res.Err, PostCommitFailureDetail{
				Phase:          "recipient_route_resolve",
				UID:            norm[0].UID,
				UIDCount:       uidCount,
				RecipientCount: normCount,
			})
		}
		if err := res.Target.Validate(); err != nil {
			detail := postCommitTargetDetail(res.Target)
			detail.Phase = "recipient_target_validate"
			detail.UID = norm[i].UID
			detail.UIDCount = uidCount
			detail.RecipientCount = normCount
			return recipientSetDispatchResult{}, withPostCommitFailureDetail(ErrRouteNotReady, detail)
		}
	}

	batchSize := boundedPositive(ports.recipientBatchSize, defaultRecipientBatchSize)
	target0 := results[0].Target
	sameTarget := normCount == 1 || secondAuthIdx == 0 || results[secondAuthIdx].Target == target0

	if batchSize >= normCount {
		var (
			recipientStorage []Recipient
			targets          []onlinedelivery.RecipientTargetBatch
			releaser         onlinedelivery.PlanReleaser
		)
		if isReleasingDeliveryEnqueuer(enqueuer) {
			backing := acquireSmallPlanBacking()
			if event.PayloadLease != nil && isPayloadLeaseDeliveryEnqueuer(enqueuer) && event.PayloadLease.RetainPayload() {
				backing.payloadLease = event.PayloadLease
			}
			recipientStorage = backing.recipients[:normCount:normCount]
			copy(recipientStorage, norm[:normCount])
			if sameTarget {
				targets = backing.targets[:1:1]
				targets[0] = onlinedelivery.RecipientTargetBatch{
					Target:     target0,
					Recipients: recipientStorage[:normCount:normCount],
				}
			} else {
				targets = backing.targets[:2:2]
				targets[0] = onlinedelivery.RecipientTargetBatch{
					Target:     target0,
					Recipients: recipientStorage[0:1:1],
				}
				targets[1] = onlinedelivery.RecipientTargetBatch{
					Target:     results[1].Target,
					Recipients: recipientStorage[1:2:2],
				}
			}
			releaser = backing
		} else {
			recipientStorage = make([]Recipient, normCount)
			copy(recipientStorage, norm[:normCount])
			if sameTarget {
				targets = make([]onlinedelivery.RecipientTargetBatch, 1)
				targets[0] = onlinedelivery.RecipientTargetBatch{
					Target:     target0,
					Recipients: recipientStorage[:normCount:normCount],
				}
			} else {
				targets = make([]onlinedelivery.RecipientTargetBatch, 2)
				targets[0] = onlinedelivery.RecipientTargetBatch{
					Target:     target0,
					Recipients: recipientStorage[0:1:1],
				}
				targets[1] = onlinedelivery.RecipientTargetBatch{
					Target:     results[1].Target,
					Recipients: recipientStorage[1:2:2],
				}
			}
		}
		planEvent := event
		planEvent.PayloadLease = nil
		plan := onlinedelivery.RecipientDeliveryPlan{
			Mode:     mode,
			Event:    planEvent,
			Targets:  targets,
			Releaser: releaser,
		}
		if err := enqueuer.EnqueueRecipientDeliveryPlan(ctx, plan); err != nil {
			plan.Release()
			detail := postCommitTargetDetail(target0)
			detail.Phase = "recipient_dispatch"
			detail.UID = norm[0].UID
			detail.RecipientCount = normCount
			detail.DispatchTargetCount = len(targets)
			detail.DispatchBatchSize = normCount
			return recipientSetDispatchResult{}, withPostCommitFailureDetail(err, detail)
		}
		return recipientSetDispatchResult{}, nil
	}

	recipientStorage := make([]Recipient, normCount)
	copy(recipientStorage, norm[:normCount])
	var groups [2]recipientAuthorityGroup
	var order [2]int
	orderLen := 1
	if sameTarget {
		groups[0] = recipientAuthorityGroup{target: target0, recipientCount: normCount, recipients: recipientStorage, deliverySeen: true}
		order[0] = 0
	} else {
		groups[0] = recipientAuthorityGroup{target: target0, recipientCount: 1, recipients: recipientStorage[0:1:1], deliverySeen: true}
		groups[1] = recipientAuthorityGroup{target: results[1].Target, recipientCount: 1, recipients: recipientStorage[1:2:2], deliverySeen: true}
		order[0] = 0
		order[1] = 1
		orderLen = 2
	}
	return recipientSetDispatchResult{}, dispatchRecipientPlans(ctx, mode, event, groups[:orderLen], order[:orderLen], batchSize, enqueuer)
}

func dispatchRecipientSetResultForModeWithScratch(ctx context.Context, mode onlinedelivery.Mode, event CommittedEnvelope, recipients []Recipient, ports commitPorts, scratch *recipientDispatchScratch) (recipientSetDispatchResult, error) {
	enqueuer := ports.deliveryEnqueuer
	if len(recipients) == 0 || enqueuer == nil {
		return recipientSetDispatchResult{}, nil
	}
	normalized := normalizeRecipientsForAuthorityResolutionWithScratch(recipients, scratch)
	if len(normalized.recipients) == 0 {
		return recipientSetDispatchResult{}, nil
	}

	var (
		results    []RecipientAuthorityResult
		resolveErr error
		grouping   recipientAuthorityGrouping
		groupErr   error
		backing    *recipientPlanBacking
	)
	if ports.recipientAuthorityResolver != nil {
		var dst []RecipientAuthorityResult
		if scratch != nil {
			dst = scratch.authorityResults[:0]
		}
		results, resolveErr = resolveRecipientAuthorityTargetsInto(ctx, ports.recipientAuthorityResolver, normalized.authorityUIDs, dst)
		if scratch != nil && results != nil {
			scratch.authorityResults = results
		}
		if resolveErr == nil {
			if isReleasingDeliveryEnqueuer(enqueuer) {
				backing = acquireRecipientPlanBacking(len(normalized.recipients))
			}
			grouping, groupErr = groupRecipientAuthoritiesWithBacking(normalized, results, scratch, backing)
			if groupErr != nil && backing != nil {
				backing.recycle()
				backing = nil
			}
		}
	}

	var deliveryErr error
	if enqueuer != nil {
		switch {
		case ports.recipientAuthorityResolver == nil:
			deliveryErr = withPostCommitFailureDetail(errors.New("channelappend: recipient authority resolver required"), PostCommitFailureDetail{Phase: "recipient_route_resolve"})
		case resolveErr != nil:
			deliveryErr = withRecipientRouteResolveDetail(resolveErr, normalized)
		case groupErr != nil:
			deliveryErr = groupErr
		default:
			deliveryErr = dispatchRecipientDeliveryWithBacking(ctx, mode, event, grouping, ports, enqueuer, backing)
			backing = nil
		}
	}
	if backing != nil {
		backing.recycle()
	}

	return recipientSetDispatchResult{}, deliveryErr
}

func dispatchRecipientDelivery(ctx context.Context, mode onlinedelivery.Mode, event CommittedEnvelope, grouping recipientAuthorityGrouping, ports commitPorts, enqueuer OnlineDeliveryEnqueuer) error {
	return dispatchRecipientDeliveryWithBacking(ctx, mode, event, grouping, ports, enqueuer, nil)
}

func dispatchRecipientDeliveryWithBacking(ctx context.Context, mode onlinedelivery.Mode, event CommittedEnvelope, grouping recipientAuthorityGrouping, ports commitPorts, enqueuer OnlineDeliveryEnqueuer, backing *recipientPlanBacking) error {
	if enqueuer == nil {
		if backing != nil {
			backing.recycle()
		}
		return nil
	}
	batchSize := boundedPositive(ports.recipientBatchSize, defaultRecipientBatchSize)
	return dispatchRecipientPlansWithBacking(ctx, mode, event, grouping.groups, grouping.deliveryOrder, batchSize, enqueuer, backing)
}

func countRecipientPlanTargetBatches(groups []recipientAuthorityGroup, order []int, batchSize int) int {
	total := 0
	remaining := batchSize
	for _, groupIndex := range order {
		left := len(groups[groupIndex].recipients)
		for left > 0 {
			if remaining == 0 {
				remaining = batchSize
			}
			n := remaining
			if n > left {
				n = left
			}
			total++
			left -= n
			remaining -= n
		}
	}
	return total
}

func dispatchRecipientPlans(
	ctx context.Context,
	mode onlinedelivery.Mode,
	event CommittedEnvelope,
	groups []recipientAuthorityGroup,
	order []int,
	batchSize int,
	enqueuer OnlineDeliveryEnqueuer,
) error {
	return dispatchRecipientPlansWithBacking(ctx, mode, event, groups, order, batchSize, enqueuer, nil)
}

func dispatchRecipientPlansWithBacking(
	ctx context.Context,
	mode onlinedelivery.Mode,
	event CommittedEnvelope,
	groups []recipientAuthorityGroup,
	order []int,
	batchSize int,
	enqueuer OnlineDeliveryEnqueuer,
	backing *recipientPlanBacking,
) error {
	totalTargetBatches := countRecipientPlanTargetBatches(groups, order, batchSize)
	if totalTargetBatches == 0 {
		if backing != nil {
			backing.recycle()
		}
		return nil
	}
	totalRecipients := 0
	for _, groupIndex := range order {
		totalRecipients += len(groups[groupIndex].recipients)
	}
	// Allocate one exact-sized backing slice for every plan target window and
	// hand each enqueued plan a capacity-limited subslice so sibling plans
	// remain isolated without over-allocating per flushed plan.
	var allTargets []onlinedelivery.RecipientTargetBatch
	singlePlan := false
	leaseEnqueuer := event.PayloadLease != nil && isPayloadLeaseDeliveryEnqueuer(enqueuer)
	if backing != nil {
		if leaseEnqueuer && event.PayloadLease.RetainPayload() {
			backing.payloadLease = event.PayloadLease
		}
		allTargets = backing.ensureTargetsCap(totalTargetBatches)
		singlePlan = totalRecipients <= batchSize
		if singlePlan {
			backing.refs.Store(1)
		} else {
			backing.refs.Store(1)
			defer backing.releaseOne()
		}
	} else {
		allTargets = make([]onlinedelivery.RecipientTargetBatch, 0, totalTargetBatches)
	}
	planEvent := event
	planEvent.PayloadLease = nil
	planStart := 0
	flush := func() error {
		if len(allTargets) == planStart {
			return nil
		}
		var releaser onlinedelivery.PlanReleaser
		if backing != nil {
			if singlePlan {
				releaser = backing
			} else {
				releaser = backing.acquirePlanToken()
			}
		} else if leaseEnqueuer && event.PayloadLease.RetainPayload() {
			releaser = &payloadLeasePlanReleaser{lease: event.PayloadLease}
		}
		plan := onlinedelivery.RecipientDeliveryPlan{
			Mode:     mode,
			Event:    planEvent,
			Targets:  allTargets[planStart:len(allTargets):len(allTargets)],
			Releaser: releaser,
		}
		planStart = len(allTargets)
		if err := enqueuer.EnqueueRecipientDeliveryPlan(ctx, plan); err != nil {
			plan.Release()
			target := plan.Targets[0].Target
			detail := postCommitTargetDetail(target)
			detail.Phase = "recipient_dispatch"
			detail.UID = firstRecipientUID(plan.Targets[0].Recipients)
			detail.RecipientCount = plan.RecipientCount()
			detail.DispatchTargetCount = len(plan.Targets)
			detail.DispatchBatchSize = plan.RecipientCount()
			return withPostCommitFailureDetail(err, detail)
		}
		return nil
	}

	remaining := batchSize
	for _, groupIndex := range order {
		group := groups[groupIndex]
		target := group.target
		recipients := group.recipients
		for len(recipients) > 0 {
			if remaining == 0 {
				if err := flush(); err != nil {
					return err
				}
				remaining = batchSize
			}
			n := remaining
			if n > len(recipients) {
				n = len(recipients)
			}
			allTargets = append(allTargets, onlinedelivery.RecipientTargetBatch{
				Target: target,
				// Grouping already owns this normalized recipient storage. A
				// capacity-limited view can transfer to the async plan without
				// another copy and cannot overwrite a sibling target window.
				Recipients: recipients[:n:n],
			})
			recipients = recipients[n:]
			remaining -= n
		}
	}
	if backing != nil {
		backing.targets = allTargets
	}
	return flush()
}

func normalizeRecipientsForAuthorityResolutionWithScratch(recipients []Recipient, scratch *recipientDispatchScratch) normalizedRecipientAuthoritySet {
	if scratch == nil {
		scratch = &recipientDispatchScratch{}
	}
	clear(scratch.authorityUIDs)
	clear(scratch.normalizedRecipients)
	scratch.authorityUIDs = scratch.authorityUIDs[:0]
	scratch.authorityRecipient = scratch.authorityRecipient[:0]
	scratch.recipientAuthorityIndexes = scratch.recipientAuthorityIndexes[:0]
	scratch.normalizedRecipients = scratch.normalizedRecipients[:0]
	if cap(scratch.authorityUIDs) < len(recipients) {
		scratch.authorityUIDs = make([]string, 0, len(recipients))
	}
	if cap(scratch.authorityRecipient) < len(recipients) {
		scratch.authorityRecipient = make([]bool, 0, len(recipients))
	}
	if cap(scratch.recipientAuthorityIndexes) < len(recipients) {
		scratch.recipientAuthorityIndexes = make([]int, 0, len(recipients))
	}
	set := normalizedRecipientAuthoritySet{
		authorityUIDs:             scratch.authorityUIDs,
		authorityRecipient:        scratch.authorityRecipient,
		recipientAuthorityIndexes: scratch.recipientAuthorityIndexes,
	}
	copyRecipients := false
	var seen map[string]int
	useLinearUIDScan := len(recipients) <= linearRecipientAuthorityUIDLimit
	if len(recipients) > inlineRecipientAuthorityUIDLimit {
		if scratch.seen == nil {
			scratch.seen = make(map[string]int, len(recipients))
		} else {
			clear(scratch.seen)
		}
		seen = scratch.seen
	} else if !useLinearUIDScan {
		clear(scratch.inlineUIDs.positions[:])
	}
	for recipientIndex, recipient := range recipients {
		uid := strings.TrimSpace(recipient.UID)
		if uid == "" {
			if !copyRecipients {
				if cap(scratch.normalizedRecipients) < len(recipients) {
					scratch.normalizedRecipients = make([]Recipient, 0, len(recipients))
				}
				set.recipients = scratch.normalizedRecipients
				set.recipients = append(set.recipients, recipients[:recipientIndex]...)
				copyRecipients = true
			}
			continue
		}
		if uid != recipient.UID && !copyRecipients {
			if cap(scratch.normalizedRecipients) < len(recipients) {
				scratch.normalizedRecipients = make([]Recipient, 0, len(recipients))
			}
			set.recipients = scratch.normalizedRecipients
			set.recipients = append(set.recipients, recipients[:recipientIndex]...)
			copyRecipients = true
		}
		if copyRecipients {
			recipient.UID = uid
			set.recipients = append(set.recipients, recipient)
		}
		var (
			authorityIndex int
			ok             bool
		)
		if seen != nil {
			authorityIndex, ok = seen[uid]
		} else if useLinearUIDScan {
			for idx, existing := range set.authorityUIDs {
				if existing == uid {
					authorityIndex = idx
					ok = true
					break
				}
			}
		} else {
			authorityIndex, ok = scratch.inlineUIDs.lookupOrInsert(uid, set.authorityUIDs, len(set.authorityUIDs))
		}
		if !ok {
			authorityIndex = len(set.authorityUIDs)
			set.authorityUIDs = append(set.authorityUIDs, uid)
			set.authorityRecipient = append(set.authorityRecipient, true)
			set.uniqueRecipientCount++
			if seen != nil {
				seen[uid] = authorityIndex
			}
		} else if !set.authorityRecipient[authorityIndex] {
			set.authorityRecipient[authorityIndex] = true
			set.uniqueRecipientCount++
		}
		set.recipientAuthorityIndexes = append(set.recipientAuthorityIndexes, authorityIndex)
	}
	if !copyRecipients {
		// The caller retains ownership; downstream grouping only reads this normalized view.
		set.recipients = recipients
	} else {
		scratch.normalizedRecipients = set.recipients
	}
	scratch.authorityUIDs = set.authorityUIDs
	scratch.authorityRecipient = set.authorityRecipient
	scratch.recipientAuthorityIndexes = set.recipientAuthorityIndexes
	return set
}

func resolveRecipientAuthorityTargets(ctx context.Context, resolver RecipientAuthorityResolver, uids []string) ([]RecipientAuthorityResult, error) {
	return resolveRecipientAuthorityTargetsInto(ctx, resolver, uids, nil)
}

func resolveRecipientAuthorityTargetsInto(ctx context.Context, resolver RecipientAuthorityResolver, uids []string, dst []RecipientAuthorityResult) ([]RecipientAuthorityResult, error) {
	if intoResolver, ok := resolver.(BatchRecipientAuthorityResolverInto); ok {
		results, err := intoResolver.ResolveRecipientAuthoritiesInto(ctx, uids, dst)
		if err != nil {
			return nil, err
		}
		if len(results) != len(uids) {
			return nil, fmt.Errorf("channelappend: aligned recipient authority result count %d does not match UID count %d: %w", len(results), len(uids), ErrRouteNotReady)
		}
		return results, nil
	}
	if batchResolver, ok := resolver.(BatchRecipientAuthorityResolver); ok {
		results, err := batchResolver.ResolveRecipientAuthorities(ctx, uids)
		if err != nil {
			return nil, err
		}
		if len(results) != len(uids) {
			return nil, fmt.Errorf("channelappend: aligned recipient authority result count %d does not match UID count %d: %w", len(results), len(uids), ErrRouteNotReady)
		}
		return results, nil
	}
	var results []RecipientAuthorityResult
	if cap(dst) >= len(uids) {
		results = dst[:len(uids)]
	} else {
		results = make([]RecipientAuthorityResult, len(uids))
	}
	for index, uid := range uids {
		target, err := resolver.ResolveRecipientAuthority(ctx, uid)
		if err != nil {
			results[index] = RecipientAuthorityResult{Err: err}
			continue
		}
		results[index] = RecipientAuthorityResult{Target: target}
	}
	return results, nil
}

func groupRecipientAuthoritiesWithScratch(set normalizedRecipientAuthoritySet, results []RecipientAuthorityResult, scratch *recipientDispatchScratch) (recipientAuthorityGrouping, error) {
	return groupRecipientAuthoritiesWithBacking(set, results, scratch, nil)
}

func groupRecipientAuthoritiesWithBacking(set normalizedRecipientAuthoritySet, results []RecipientAuthorityResult, scratch *recipientDispatchScratch, backing *recipientPlanBacking) (recipientAuthorityGrouping, error) {
	if scratch == nil {
		scratch = &recipientDispatchScratch{}
	}
	groupCapacity := recipientAuthorityGroupCapacity(results)
	clear(scratch.groups)
	scratch.groups = scratch.groups[:0]
	scratch.deliveryOrder = scratch.deliveryOrder[:0]
	if cap(scratch.groups) < groupCapacity {
		scratch.groups = make([]recipientAuthorityGroup, 0, groupCapacity)
	}
	if cap(scratch.deliveryOrder) < groupCapacity {
		scratch.deliveryOrder = make([]int, 0, groupCapacity)
	}
	grouping := recipientAuthorityGrouping{
		groups:        scratch.groups,
		deliveryOrder: scratch.deliveryOrder,
	}
	if len(results) != len(set.authorityUIDs) {
		return grouping, fmt.Errorf("channelappend: aligned recipient authority result count %d does not match UID count %d: %w", len(results), len(set.authorityUIDs), ErrRouteNotReady)
	}
	// The default physical hash-slot table is 256 entries. The fixed first-group
	// index removes a target-keyed map from the hot path while the exact-target
	// scan preserves semantics for custom slot counts and transition collisions.
	useLinearGroupScan := len(results) <= linearRecipientGroupScanLimit
	var firstGroupByHashSlot *[256]uint32
	if !useLinearGroupScan {
		clear(scratch.firstGroupByHashSlot[:])
		firstGroupByHashSlot = &scratch.firstGroupByHashSlot
	}
	if cap(scratch.authorityGroupIndexes) < len(results) {
		scratch.authorityGroupIndexes = make([]int, len(results))
	} else {
		scratch.authorityGroupIndexes = scratch.authorityGroupIndexes[:len(results)]
	}
	authorityGroupIndexes := scratch.authorityGroupIndexes
	for index := range authorityGroupIndexes {
		authorityGroupIndexes[index] = -1
	}
	ensureGroup := func(target RecipientAuthorityTarget) int {
		if useLinearGroupScan {
			for index := range grouping.groups {
				if grouping.groups[index].target == target {
					return index
				}
			}
			index := len(grouping.groups)
			grouping.groups = append(grouping.groups, recipientAuthorityGroup{target: target})
			return index
		}
		hashSlot := int(target.HashSlot)
		if hashSlot < len(firstGroupByHashSlot) {
			if position := firstGroupByHashSlot[hashSlot]; position != 0 {
				index := int(position - 1)
				if grouping.groups[index].target == target {
					return index
				}
				for index := range grouping.groups {
					if grouping.groups[index].target == target {
						return index
					}
				}
			}
		} else {
			for index := range grouping.groups {
				if grouping.groups[index].target == target {
					return index
				}
			}
		}
		index := len(grouping.groups)
		grouping.groups = append(grouping.groups, recipientAuthorityGroup{target: target})
		if hashSlot < len(firstGroupByHashSlot) && firstGroupByHashSlot[hashSlot] == 0 {
			firstGroupByHashSlot[hashSlot] = uint32(index + 1)
		}
		return index
	}
	for index, result := range results {
		if result.Err != nil || result.Target.Validate() != nil {
			continue
		}
		indexForGroup := ensureGroup(result.Target)
		authorityGroupIndexes[index] = indexForGroup
	}

	if cap(scratch.recipientGroupIndexes) < len(set.recipients) {
		scratch.recipientGroupIndexes = make([]int, len(set.recipients))
	} else {
		scratch.recipientGroupIndexes = scratch.recipientGroupIndexes[:len(set.recipients)]
	}
	recipientGroupIndexes := scratch.recipientGroupIndexes
	for index, recipient := range set.recipients {
		authorityIndex := set.recipientAuthorityIndexes[index]
		result := results[authorityIndex]
		if result.Err != nil {
			return grouping, withRecipientRouteResolveDetail(result.Err, set)
		}
		if err := result.Target.Validate(); err != nil {
			detail := postCommitTargetDetail(result.Target)
			detail.Phase = "recipient_target_validate"
			detail.UID = recipient.UID
			detail.UIDCount = set.uniqueRecipientCount
			detail.RecipientCount = len(set.recipients)
			return grouping, withPostCommitFailureDetail(ErrRouteNotReady, detail)
		}
		indexForGroup := authorityGroupIndexes[authorityIndex]
		recipientGroupIndexes[index] = indexForGroup
		group := &grouping.groups[indexForGroup]
		if !group.deliverySeen {
			group.deliverySeen = true
			grouping.deliveryOrder = append(grouping.deliveryOrder, indexForGroup)
		}
		group.recipientCount++
	}

	var recipientStorage []Recipient
	if backing != nil && len(backing.recipients) >= len(set.recipients) {
		recipientStorage = backing.recipients[:len(set.recipients)]
	} else {
		recipientStorage = make([]Recipient, len(set.recipients))
	}
	recipientOffset := 0
	for index := range grouping.groups {
		count := grouping.groups[index].recipientCount
		if count == 0 {
			continue
		}
		end := recipientOffset + count
		// Reserve an empty, group-capped window so appends fill only this group's range.
		grouping.groups[index].recipients = recipientStorage[recipientOffset:recipientOffset:end]
		recipientOffset = end
	}
	for index, recipient := range set.recipients {
		groupIndex := recipientGroupIndexes[index]
		grouping.groups[groupIndex].recipients = append(grouping.groups[groupIndex].recipients, recipient)
	}
	scratch.groups = grouping.groups
	scratch.deliveryOrder = grouping.deliveryOrder

	return grouping, nil
}

func recipientAuthorityGroupCapacity(results []RecipientAuthorityResult) int {
	if len(results) <= linearRecipientGroupScanLimit {
		return len(results)
	}
	var occupiedPhysicalSlots [256]bool
	capacity := 0
	for _, result := range results {
		if result.Err != nil || result.Target.Validate() != nil {
			continue
		}
		hashSlot := int(result.Target.HashSlot)
		if hashSlot >= len(occupiedPhysicalSlots) {
			// Custom physical slot tables are uncommon and may contain exact
			// duplicates. A slight overestimate is preferable to a map here.
			capacity++
			continue
		}
		if occupiedPhysicalSlots[hashSlot] {
			continue
		}
		occupiedPhysicalSlots[hashSlot] = true
		capacity++
	}
	return capacity
}

func withRecipientRouteResolveDetail(err error, set normalizedRecipientAuthoritySet) error {
	return withPostCommitFailureDetail(err, PostCommitFailureDetail{
		Phase:          "recipient_route_resolve",
		UID:            firstRecipientUID(set.recipients),
		UIDCount:       set.uniqueRecipientCount,
		RecipientCount: len(set.recipients),
	})
}

func firstString(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

func firstRecipientUID(recipients []Recipient) string {
	if len(recipients) == 0 {
		return ""
	}
	return recipients[0].UID
}

func recipientsFromUIDs(uids []string) []Recipient {
	out := make([]Recipient, 0, len(uids))
	for _, uid := range uids {
		uid = strings.TrimSpace(uid)
		if uid == "" {
			continue
		}
		out = append(out, Recipient{UID: uid})
	}
	return out
}

func boundedPositive(value, fallback int) int {
	if value > 0 {
		return value
	}
	return fallback
}
