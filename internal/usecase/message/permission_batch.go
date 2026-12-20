package message

import (
	"context"
	"fmt"
	"sync"

	"github.com/WuKongIM/WuKongIM/pkg/observability/sendtrace"

	channelmembers "github.com/WuKongIM/WuKongIM/internal/contracts/channelmembers"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
)

const (
	permissionFactsInlineLimit   = 8
	permissionFactsScratchMaxCap = 64
)

type permissionFactsScratch struct {
	reads       []PermissionRead
	results     []PermissionReadResult
	missReads   []PermissionRead
	missResults []PermissionReadResult
	missIndexes []int
	facts       permissionFacts
}

var permissionFactsScratchPool = sync.Pool{
	New: func() any {
		return &permissionFactsScratch{
			reads:       make([]PermissionRead, 0, permissionFactsInlineLimit),
			results:     make([]PermissionReadResult, 0, permissionFactsInlineLimit),
			missReads:   make([]PermissionRead, 0, permissionFactsInlineLimit),
			missResults: make([]PermissionReadResult, 0, permissionFactsInlineLimit),
			missIndexes: make([]int, 0, permissionFactsInlineLimit),
		}
	},
}

func borrowPermissionFactsScratch() *permissionFactsScratch {
	return permissionFactsScratchPool.Get().(*permissionFactsScratch)
}

func releasePermissionFactsScratch(s *permissionFactsScratch) {
	if s == nil {
		return
	}
	clear(s.reads[:cap(s.reads)])
	if cap(s.reads) > permissionFactsScratchMaxCap {
		s.reads = nil
	} else {
		s.reads = s.reads[:0]
	}
	clear(s.results[:cap(s.results)])
	if cap(s.results) > permissionFactsScratchMaxCap {
		s.results = nil
	} else {
		s.results = s.results[:0]
	}
	clear(s.missReads[:cap(s.missReads)])
	if cap(s.missReads) > permissionFactsScratchMaxCap {
		s.missReads = nil
	} else {
		s.missReads = s.missReads[:0]
	}
	clear(s.missResults[:cap(s.missResults)])
	if cap(s.missResults) > permissionFactsScratchMaxCap {
		s.missResults = nil
	} else {
		s.missResults = s.missResults[:0]
	}
	if cap(s.missIndexes) > permissionFactsScratchMaxCap {
		s.missIndexes = nil
	} else {
		s.missIndexes = s.missIndexes[:0]
	}
	s.facts = permissionFacts{}
	permissionFactsScratchPool.Put(s)
}

// permissionFacts exists for one sealed admission batch only. It evaluates the
// same scalar policy without any network fallback or cross-request cache.
type permissionFacts struct {
	inlineReads []PermissionRead
	indexes     map[PermissionRead]int
	results     []PermissionReadResult
}

func (f *permissionFacts) get(q PermissionRead) (PermissionReadResult, error) {
	if f.indexes == nil {
		for i := range f.inlineReads {
			if f.inlineReads[i] == q {
				if i >= len(f.results) {
					return PermissionReadResult{}, fmt.Errorf("message: missing permission fact")
				}
				r := f.results[i]
				return r, r.Err
			}
		}
		return PermissionReadResult{}, fmt.Errorf("message: missing permission fact")
	}
	i, ok := f.indexes[q]
	if !ok || i >= len(f.results) {
		return PermissionReadResult{}, fmt.Errorf("message: missing permission fact")
	}
	r := f.results[i]
	return r, r.Err
}
func (f *permissionFacts) GetUserSendPolicy(_ context.Context, uid string) (metadb.SendBanResult, error) {
	r, err := f.get(PermissionRead{Kind: PermissionReadUserSendPolicy, UID: uid})
	return r.UserPolicy, err
}
func (f *permissionFacts) GetChannelForPermission(_ context.Context, id string, kind int64) (metadb.Channel, error) {
	r, err := f.get(PermissionRead{Kind: PermissionReadChannel, ChannelID: id, ChannelType: kind})
	if err != nil {
		return metadb.Channel{}, err
	}
	if !r.Found {
		return metadb.Channel{}, metadb.ErrNotFound
	}
	return r.Channel, nil
}
func (f *permissionFacts) ContainsChannelSubscriber(_ context.Context, id string, kind int64, uid string) (bool, error) {
	r, err := f.get(PermissionRead{Kind: PermissionReadSubscriberContains, ChannelID: id, ChannelType: kind, UID: uid})
	return r.Value, err
}
func (f *permissionFacts) HasChannelSubscribers(_ context.Context, id string, kind int64) (bool, error) {
	r, err := f.get(PermissionRead{Kind: PermissionReadSubscriberHasAny, ChannelID: id, ChannelType: kind})
	return r.Value, err
}
func (f *permissionFacts) GetAgentGroupMemberAuthoritative(_ context.Context, id string, kind int64, uid string) (metadb.AgentGroupMember, bool, error) {
	r, err := f.get(PermissionRead{Kind: PermissionReadAgentGroupMember, ChannelID: id, ChannelType: kind, UID: uid})
	return r.AgentMember, r.Found, err
}

// checkSendPermissionsBatch collects user, source-Channel and auxiliary facts in
// one plan, including mixed channel types and explicit-recipient commands.
func (a *App) checkSendPermissionsBatch(ctx context.Context, items []SendBatchItem, groups []sendBatchPermissionGroup, indexes []int) []sendBatchPermissionOutcome {
	out := make([]sendBatchPermissionOutcome, len(indexes))
	a.checkSendPermissionsBatchInto(ctx, items, groups, indexes, out)
	return out
}

func (a *App) checkSendPermissionsBatchInto(ctx context.Context, items []SendBatchItem, groups []sendBatchPermissionGroup, indexes []int, out []sendBatchPermissionOutcome) {
	const maxPlanGroups = 512 // at most seven facts per group (AgentGroup adds 1 member fact), below the 4096 fact cap
	if len(indexes) > maxPlanGroups {
		for start := 0; start < len(indexes); start += maxPlanGroups {
			end := min(start+maxPlanGroups, len(indexes))
			a.checkSendPermissionsBatchInto(ctx, items, groups, indexes[start:end], out[start:end])
		}
		return
	}
	planStarted := a.permissionStart()
	beforeCount := 0
	scratch := borrowPermissionFactsScratch()
	defer releasePermissionFactsScratch(scratch)
	reads := scratch.reads[:0]
	if want := len(indexes) * 7; cap(reads) < want {
		reads = make([]PermissionRead, 0, want)
	}
	facts := &scratch.facts
	add := func(q PermissionRead) {
		beforeCount++
		if facts.indexes == nil {
			for i := range reads {
				if reads[i] == q {
					return
				}
			}
			if len(reads) < permissionFactsInlineLimit {
				reads = append(reads, q)
				return
			}
			facts.indexes = make(map[PermissionRead]int, len(indexes)*7)
			for i, existing := range reads {
				facts.indexes[existing] = i
			}
		}
		if _, ok := facts.indexes[q]; !ok {
			facts.indexes[q] = len(reads)
			reads = append(reads, q)
		}
	}
	channel := func(id string, kind uint8) {
		add(PermissionRead{Kind: PermissionReadChannel, ChannelID: id, ChannelType: int64(kind)})
	}
	member := func(id string, kind uint8, uid string) {
		add(PermissionRead{Kind: PermissionReadSubscriberContains, ChannelID: id, ChannelType: int64(kind), UID: uid})
	}
	common := func(id string, kind uint8, uid string) {
		k := channelmembers.ChannelKey{ChannelID: id, ChannelType: kind}
		member(a.denylistChannelID(k), kind, uid)
		member(id, kind, uid)
		allow := a.allowlistChannelID(k)
		add(PermissionRead{Kind: PermissionReadSubscriberHasAny, ChannelID: allow, ChannelType: int64(kind)})
		member(allow, kind, uid)
	}
	var (
		sourceStack           [permissionFactsInlineLimit]string
		sources               []string
		sourceNormalizedStack [permissionFactsInlineLimit]bool
		sourceNormalized      []bool
	)
	if len(indexes) <= len(sourceStack) {
		sources = sourceStack[:len(indexes)]
		sourceNormalized = sourceNormalizedStack[:len(indexes)]
	} else {
		sources = make([]string, len(indexes))
		sourceNormalized = make([]bool, len(indexes))
	}
	for i, index := range indexes {
		cmd := items[groups[index].representative].Command
		out[i].channelID = cmd.ChannelID
		add(PermissionRead{Kind: PermissionReadUserSendPolicy, UID: cmd.FromUID})
		var id string
		var channelType uint8
		if cmd.ChannelType == channelTypeThread {
			canonicalThreadID, parentCmd, err := a.resolveThreadSendPermissionTarget(cmd)
			if err != nil {
				out[i].err = err
				continue
			}
			out[i].channelID = canonicalThreadID
			id = parentCmd.ChannelID
			channelType = parentCmd.ChannelType
		} else {
			if cmd.RequestScoped || (len(cmd.MessageScopedUIDs) > 0 && cmd.ChannelID == "") {
				continue
			}
			var isCommand bool
			id, isCommand = a.commandChannels.FromCommandChannel(cmd.ChannelID)
			channelType = cmd.ChannelType
			if channelType == channelTypePerson && cmd.NormalizePersonChannel {
				var err error
				id, err = runtimechannelid.NormalizePersonChannel(cmd.FromUID, id)
				if err != nil {
					out[i].err = err
					continue
				}
				if !isCommand {
					if _, looksLikeCommand := a.commandChannels.FromCommandChannel(id); !looksLikeCommand {
						sourceNormalized[i] = true
					}
				}
			}
			sources[i] = id
		}
		channel(id, channelType)
		if a.systemUIDs != nil && a.systemUIDs.IsSystemUID(cmd.FromUID) || a.systemDeviceID != "" && cmd.DeviceID == a.systemDeviceID {
			continue
		}
		switch channelType {
		case channelTypeGroup:
			common(id, channelType, cmd.FromUID)
		case channelTypeAgentGroup:
			common(id, channelType, cmd.FromUID)
			add(PermissionRead{Kind: PermissionReadAgentGroupMember, ChannelID: id, ChannelType: int64(channelType), UID: cmd.FromUID})
		case channelTypeVisitors:
			if cmd.FromUID != id {
				common(id, channelTypeCustomerService, cmd.FromUID)
			}
		case channelTypePerson:
			left, right, err := runtimechannelid.DecodePersonChannel(id)
			if err != nil {
				out[i].err = err
				continue
			}
			receiver := right
			if cmd.FromUID == right {
				receiver = left
			}
			if a.systemUIDs != nil && a.systemUIDs.IsSystemUID(receiver) {
				continue
			}
			key := channelmembers.ChannelKey{ChannelID: receiver, ChannelType: channelTypePerson}
			member(a.denylistChannelID(key), channelTypePerson, cmd.FromUID)
			if a.personWhitelistEnabled {
				member(a.allowlistChannelID(key), channelTypePerson, cmd.FromUID)
				channel(receiver, channelTypePerson)
			}
		}
	}
	users, channels, messages := 0, 0, 0
	for _, q := range reads {
		switch q.Kind {
		case PermissionReadUserSendPolicy:
			users++
		case PermissionReadChannel:
			channels++
		}
	}
	for _, i := range indexes {
		messages += max(1, len(groups[i].indexes))
	}
	a.permissionCount("messages", messages)
	a.permissionCount("users", users)
	a.permissionCount("channels", channels)
	a.permissionCount("facts_before", beforeCount)
	a.permissionCount("facts", len(reads))
	a.permissionStage("plan", "ok", planStarted)
	// Share observation values, never one member's cancellation or parent Trace.
	var attempts sendtrace.PermissionAttempts
	attempts.AddContext(ctx)
	for _, index := range indexes {
		for _, original := range groups[index].indexes {
			attempts.AddContext(items[original].Context)
		}
	}
	ctx = attempts.WithContext(ctx)
	if cap(reads) <= permissionFactsScratchMaxCap {
		scratch.reads = reads
	} else {
		scratch.reads = nil
	}
	facts.inlineReads = reads
	if cap(scratch.results) < len(reads) && len(reads) <= permissionFactsScratchMaxCap {
		scratch.results = make([]PermissionReadResult, 0, len(reads))
	}
	if cap(scratch.missReads) < len(reads) && len(reads) <= permissionFactsScratchMaxCap {
		scratch.missReads = make([]PermissionRead, 0, len(reads))
	}
	if cap(scratch.missResults) < len(reads) && len(reads) <= permissionFactsScratchMaxCap {
		scratch.missResults = make([]PermissionReadResult, 0, len(reads))
	}
	if cap(scratch.missIndexes) < len(reads) && len(reads) <= permissionFactsScratchMaxCap {
		scratch.missIndexes = make([]int, 0, len(reads))
	}
	facts.results = a.readPermissionFactsWithScratch(ctx, reads, scratch.results[:0], scratch.missReads[:0], scratch.missResults[:0], scratch.missIndexes[:0])
	if len(facts.results) != len(reads) {
		err := fmt.Errorf("message: permission batch returned %d facts for %d reads", len(facts.results), len(reads))
		for i := range out {
			out[i].reason = ReasonSystemError
			out[i].err = err
		}
		return
	}
	evaluateStarted := a.permissionStart()
	defer a.permissionStage("evaluate", "ok", evaluateStarted)
	evaluator := *a
	evaluator.permissionObserver = nil
	evaluator.permissionBatch = nil
	evaluator.permissions = facts
	evaluator.permissionAuthority = facts
	evaluator.agentGroupMemberReader = facts
	for i, index := range indexes {
		if out[i].err != nil {
			continue
		}
		item := items[groups[index].representative]
		if item.Context != nil && item.Context.Err() != nil {
			out[i].reason = ReasonSystemError
			out[i].err = item.Context.Err()
			continue
		}
		evalCmd := item.Command
		if sourceNormalized[i] {
			evalCmd.ChannelID = sources[i]
			evalCmd.NormalizePersonChannel = false
		}
		cmd, reason, err := evaluator.checkSendPermission(ctx, evalCmd)
		out[i].channelID, out[i].reason, out[i].err = cmd.ChannelID, reason, err
		if err == nil && reason == ReasonSendBan {
			scope := "channel"
			policy, policyErr := facts.GetUserSendPolicy(ctx, item.Command.FromUID)
			if policyErr == nil && policy.SendBan != 0 {
				scope = "user"
			}
			a.observeSendBan(scope, max(1, len(groups[index].indexes)))
		}
		if item.Command.ChannelType == channelTypePerson && sources[i] != "" {
			r, e := facts.get(PermissionRead{Kind: PermissionReadChannel, ChannelID: sources[i], ChannelType: int64(channelTypePerson)})
			if e == nil {
				out[i].personDirectoryFactVal = PersonDirectoryChannelFact{Found: r.Found, Channel: r.Channel, PersonDirectoryFence: r.PersonDirectoryFence}
				out[i].hasPersonDirectoryFact = true
			}
		} else if item.Command.ChannelType != channelTypePerson && item.Command.ChannelType != channelTypeThread && sources[i] != "" && !item.Command.RequestScoped && len(item.Command.MessageScopedUIDs) == 0 {
			r, e := facts.get(PermissionRead{Kind: PermissionReadChannel, ChannelID: sources[i], ChannelType: int64(item.Command.ChannelType)})
			if e == nil && r.Found && r.Channel.ChannelID == sources[i] && r.Channel.ChannelType == int64(item.Command.ChannelType) {
				out[i].channelMetadata = AuthoritativeChannelMetadata{
					ChannelID:                 ChannelID{ID: sources[i], Type: item.Command.ChannelType},
					Large:                     r.Channel.Large != 0,
					SubscriberMutationVersion: r.Channel.SubscriberMutationVersion,
					Valid:                     true,
				}
			}
		}
	}
}

type permissionBatchStoreInto interface {
	ReadPermissionsBatchInto(context.Context, []PermissionRead, []PermissionReadResult) []PermissionReadResult
}

// readPermissionFacts merges cache misses into the same fresh read as mandatory
// user/channel policy. Only auxiliary set facts can cross request boundaries.
func (a *App) readPermissionFacts(ctx context.Context, reads []PermissionRead) []PermissionReadResult {
	return a.readPermissionFactsInto(ctx, reads, nil)
}

func (a *App) readPermissionFactsInto(ctx context.Context, reads []PermissionRead, dst []PermissionReadResult) []PermissionReadResult {
	return a.readPermissionFactsWithScratch(ctx, reads, dst, nil, nil, nil)
}

func (a *App) readPermissionFactsWithScratch(ctx context.Context, reads []PermissionRead, dst []PermissionReadResult, missReadsDst []PermissionRead, missResultsDst []PermissionReadResult, missIndexesDst []int) []PermissionReadResult {
	readBatch := func(batch []PermissionRead, target []PermissionReadResult) []PermissionReadResult {
		if into, ok := a.permissionBatch.(permissionBatchStoreInto); ok {
			return into.ReadPermissionsBatchInto(ctx, batch, target)
		}
		return a.permissionBatch.ReadPermissionsBatch(ctx, batch)
	}
	cache, ok := a.permissions.(*permissionCache)
	if !ok {
		return readBatch(reads, dst)
	}
	now := cache.now()
	var (
		indexesBuf []int
		indexStack [permissionFactsInlineLimit]int
	)
	if cap(missIndexesDst) >= len(reads) {
		indexesBuf = missIndexesDst[:0]
	} else if len(reads) <= len(indexStack) {
		indexesBuf = indexStack[:0]
	} else {
		indexesBuf = make([]int, 0, len(reads))
	}
	out, indexes, generation := cache.readBatchMissIndexesInto(reads, now, indexesBuf, dst)
	if len(indexes) == 0 {
		if out == nil {
			if cap(dst) >= len(reads) {
				res := dst[:len(reads)]
				clear(res)
				return res
			}
			return make([]PermissionReadResult, len(reads))
		}
		return out
	}
	if len(indexes) == len(reads) {
		fresh := readBatch(reads, dst)
		if len(fresh) != len(reads) {
			return nil
		}
		cache.putBatch(reads, indexes, fresh, now.Add(cache.ttl), generation)
		return fresh
	}
	var misses []PermissionRead
	if cap(missReadsDst) >= len(indexes) {
		misses = missReadsDst[:len(indexes)]
	} else {
		misses = make([]PermissionRead, len(indexes))
	}
	for j, i := range indexes {
		misses[j] = reads[i]
	}
	fresh := readBatch(misses, missResultsDst)
	if len(fresh) != len(misses) {
		return nil
	}
	for j, i := range indexes {
		out[i] = fresh[j]
	}
	cache.putBatch(reads, indexes, out, now.Add(cache.ttl), generation)
	return out
}
