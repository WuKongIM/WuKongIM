package diagnostics

import (
	"time"
)

const recallForwardStage Stage = "channel.append.forward"

type channelSeqIndexKey struct {
	channelKey string
	seq        uint64
}

type indexes struct {
	trace       *boundedIndex
	client      *boundedIndex
	channel     *boundedIndex
	uid         *boundedIndex
	channelSeq  *boundedKeyIndex[channelSeqIndexKey]
	node        *boundedKeyIndex[uint64]
	peerNode    *boundedKeyIndex[uint64]
	slot        *boundedKeyIndex[uint64]
	stage       *boundedIndex
	channelSpan *boundedRangeIndex
	// RPC recall shares the existing per-stage ID budget without retaining payloads.
	rpcClient *rpcRecallIndex
	rpcServer *rpcRecallIndex
	forward   *rpcRecallIndex
}

type rangeEntry struct {
	start uint64
	end   uint64
	id    uint64
}

func newIndexes(maxEventsPerKey, maxKeys int) *indexes {
	return &indexes{
		trace:       newBoundedIndex(maxEventsPerKey, maxKeys),
		client:      newBoundedIndex(maxEventsPerKey, maxKeys),
		channel:     newBoundedIndex(maxEventsPerKey, maxKeys),
		uid:         newBoundedIndex(maxEventsPerKey, maxKeys),
		channelSeq:  newBoundedKeyIndex[channelSeqIndexKey](maxEventsPerKey, maxKeys),
		node:        newBoundedKeyIndex[uint64](maxEventsPerKey, maxKeys),
		peerNode:    newBoundedKeyIndex[uint64](maxEventsPerKey, maxKeys),
		slot:        newBoundedKeyIndex[uint64](maxEventsPerKey, maxKeys),
		stage:       newBoundedIndex(maxEventsPerKey, maxKeys),
		channelSpan: newBoundedRangeIndex(maxEventsPerKey, maxKeys),
	}
}

func (i *indexes) add(id uint64, event Event, hasValidRPCRef bool) {
	if event.TraceID != "" {
		i.trace.Add(event.TraceID, id)
	}
	if event.ClientMsgNo != "" {
		i.client.Add(event.ClientMsgNo, id)
	}
	if event.ChannelKey != "" {
		i.channel.Add(event.ChannelKey, id)
		if event.MessageSeq > 0 {
			i.channelSeq.Add(channelSeqIndexKey{channelKey: event.ChannelKey, seq: event.MessageSeq}, id)
		}
	}
	if event.FromUID != "" {
		i.uid.Add(event.FromUID, id)
	}
	if event.NodeID > 0 {
		i.node.Add(event.NodeID, id)
	}
	if event.PeerNodeID > 0 {
		i.peerNode.Add(event.PeerNodeID, id)
	}
	if event.SlotID > 0 {
		i.slot.Add(uint64(event.SlotID), id)
	}
	if event.Stage != "" {
		i.addStage(id, event, hasValidRPCRef)
	}
	if event.ChannelKey != "" && event.RangeStart > 0 && event.RangeEnd >= event.RangeStart {
		i.channelSpan.Add(event.ChannelKey, rangeEntry{start: event.RangeStart, end: event.RangeEnd, id: id})
	}
}

func (i *indexes) lookup(q Query) []uint64 {
	var ids []uint64
	if q.TraceID != "" {
		ids = append(ids, i.trace.Get(q.TraceID)...)
	}
	if q.ClientMsgNo != "" {
		ids = append(ids, i.client.Get(q.ClientMsgNo)...)
	}
	if q.ChannelKey != "" {
		if q.MessageSeq > 0 {
			ids = append(ids, i.channelSeq.Get(channelSeqIndexKey{channelKey: q.ChannelKey, seq: q.MessageSeq})...)
			ids = append(ids, i.channelSpan.Get(q.ChannelKey, q.MessageSeq)...)
		} else {
			ids = append(ids, i.channel.Get(q.ChannelKey)...)
		}
	}
	if q.UID != "" {
		ids = append(ids, i.uid.Get(q.UID)...)
	}
	if q.SlotID > 0 {
		ids = append(ids, i.slot.Get(uint64(q.SlotID))...)
	}
	if q.Stage != "" {
		ids = append(ids, i.stageIDs(q.Stage)...)
	}
	return uniqueIDs(ids)
}

func (i *indexes) addStage(id uint64, event Event, hasValidRPCRef bool) {
	var index **rpcRecallIndex
	switch event.Stage {
	case StageRPCClient:
		index = &i.rpcClient
	case StageRPCServer:
		index = &i.rpcServer
	case recallForwardStage:
		index = &i.forward
	default:
		i.stage.Add(string(event.Stage), id)
		return
	}
	if *index == nil {
		*index = newRPCRecallIndex(i.stage.maxEvents)
	}
	(*index).add(id, event, hasValidRPCRef)
}

func (i *indexes) stageIDs(stage Stage) []uint64 {
	switch stage {
	case StageRPCClient:
		return i.rpcClient.ids()
	case StageRPCServer:
		return i.rpcServer.ids()
	case recallForwardStage:
		return i.forward.ids()
	default:
		return i.stage.Get(string(stage))
	}
}

// forgetRPC releases priority IDs when their sole owning global ring slot leaves.
func (i *indexes) forgetRPC(stage Stage, id uint64) {
	switch stage {
	case StageRPCClient:
		i.rpcClient.remove(id)
	case StageRPCServer:
		i.rpcServer.remove(id)
	case recallForwardStage:
		i.forward.remove(id)
	}
}

type rpcRecallCandidate struct {
	id       uint64
	duration time.Duration
}

// rpcRecallIndex divides N IDs between recent, longest and failed samples.
// Below four IDs, recency alone preserves useful behavior in tiny stores.
type rpcRecallIndex struct {
	recentLimit   int
	priorityLimit int
	recent        []uint64
	longest       []rpcRecallCandidate
	failed        []uint64
}

func newRPCRecallIndex(limit int) *rpcRecallIndex {
	priority := limit / 4
	return &rpcRecallIndex{recentLimit: limit - 2*priority, priorityLimit: priority}
}

func (r *rpcRecallIndex) add(id uint64, event Event, hasValidRPCRef bool) {
	r.recent = appendRecallID(r.recent, id, r.recentLimit)
	observed := event.RPC != nil
	if event.Stage == recallForwardStage {
		observed = hasValidRPCRef || (event.RPCReference != nil && event.RPCReference.Valid())
	}
	if !observed || r.priorityLimit == 0 {
		return
	}
	if event.Result != ResultOK {
		r.failed = appendRecallID(r.failed, id, r.priorityLimit)
	}
	if event.Duration <= 0 {
		return
	}
	candidate := rpcRecallCandidate{id: id, duration: event.Duration}
	if len(r.longest) < r.priorityLimit {
		r.longest = append(r.longest, candidate)
		return
	}
	minimum := 0
	for index := 1; index < len(r.longest); index++ {
		current, selected := r.longest[index], r.longest[minimum]
		if current.duration < selected.duration || current.duration == selected.duration && current.id < selected.id {
			minimum = index
		}
	}
	// Newer event IDs win equal-duration ties deterministically.
	if event.Duration >= r.longest[minimum].duration {
		r.longest[minimum] = candidate
	}
}

func (r *rpcRecallIndex) ids() []uint64 {
	if r == nil {
		return nil
	}
	ids := make([]uint64, 0, len(r.recent)+len(r.longest)+len(r.failed))
	ids = append(ids, r.recent...)
	for _, candidate := range r.longest {
		ids = append(ids, candidate.id)
	}
	ids = append(ids, r.failed...)
	return uniqueIDs(ids)
}

func (r *rpcRecallIndex) remove(id uint64) {
	if r == nil {
		return
	}
	r.recent = removeRecallID(r.recent, id)
	r.failed = removeRecallID(r.failed, id)
	for index, candidate := range r.longest {
		if candidate.id == id {
			copy(r.longest[index:], r.longest[index+1:])
			r.longest[len(r.longest)-1] = rpcRecallCandidate{}
			r.longest = r.longest[:len(r.longest)-1]
			return
		}
	}
}

func appendRecallID(ids []uint64, id uint64, limit int) []uint64 {
	if len(ids) < limit {
		return append(ids, id)
	}
	copy(ids, ids[1:])
	ids[len(ids)-1] = id
	return ids
}

func removeRecallID(ids []uint64, id uint64) []uint64 {
	for index, current := range ids {
		if current == id {
			copy(ids[index:], ids[index+1:])
			ids[len(ids)-1] = 0
			return ids[:len(ids)-1]
		}
	}
	return ids
}

const boundedKeyInlineCap = 4

// boundedKeySlot stores up to boundedKeyInlineCap event IDs directly inline
// inside the slot table to avoid per-key []uint64 heap allocations for
// low-cardinality keys (such as trace, client, and channelSeq keys), promoting
// to a reusable extra slice only when a key exceeds inline capacity.
type boundedKeySlot struct {
	inline [boundedKeyInlineCap]uint64
	count  uint8
	extra  []uint64
}

// boundedKeyIndex maintains a FIFO-bounded set of keys, each storing up to
// maxEvents recent event IDs. Once maxKeys is reached, evicted slots recycle
// inline storage and any promoted []uint64 slice directly so rotating unique
// keys incur zero slice allocations in steady state while still releasing
// evicted key strings.
type boundedKeyIndex[K comparable] struct {
	maxEvents int
	maxKeys   int
	values    map[K]int
	slots     []boundedKeySlot
	order     []K
	orderHead int
}

type boundedIndex = boundedKeyIndex[string]

func newBoundedKeyIndex[K comparable](maxEvents, maxKeys int) *boundedKeyIndex[K] {
	return &boundedKeyIndex[K]{
		maxEvents: maxEvents,
		maxKeys:   maxKeys,
		values:    make(map[K]int),
	}
}

func newBoundedIndex(maxEvents, maxKeys int) *boundedIndex {
	return newBoundedKeyIndex[string](maxEvents, maxKeys)
}

func (b *boundedKeyIndex[K]) Add(key K, id uint64) {
	var zero K
	if key == zero || b.maxKeys <= 0 {
		return
	}
	slotIdx, ok := b.values[key]
	if !ok {
		slotIdx = b.allocateSlot(key)
	}
	slot := &b.slots[slotIdx]
	if b.maxEvents <= 0 {
		slot.count = 0
		slot.extra = nil
		return
	}
	if len(slot.extra) > 0 {
		ids := slot.extra
		if len(ids) < b.maxEvents {
			ids = append(ids, id)
		} else {
			copy(ids, ids[1:])
			ids[len(ids)-1] = id
		}
		slot.extra = ids
		return
	}
	if b.maxEvents <= boundedKeyInlineCap {
		if int(slot.count) < b.maxEvents {
			slot.inline[slot.count] = id
			slot.count++
		} else {
			copy(slot.inline[:b.maxEvents-1], slot.inline[1:b.maxEvents])
			slot.inline[b.maxEvents-1] = id
		}
		return
	}
	if int(slot.count) < boundedKeyInlineCap {
		slot.inline[slot.count] = id
		slot.count++
		return
	}
	// Promote inline[0..3] + id into reusable extra slice.
	initCap := b.maxEvents
	if initCap > 8 {
		initCap = 8
	}
	if cap(slot.extra) >= initCap {
		slot.extra = append(slot.extra[:0], slot.inline[:]...)
	} else {
		ids := make([]uint64, 0, initCap)
		ids = append(ids, slot.inline[:]...)
		slot.extra = ids
	}
	slot.extra = append(slot.extra, id)
	slot.count = 0
}

func (b *boundedKeyIndex[K]) Get(key K) []uint64 {
	slotIdx, ok := b.values[key]
	if !ok {
		return nil
	}
	slot := &b.slots[slotIdx]
	if len(slot.extra) > 0 {
		return append([]uint64(nil), slot.extra...)
	}
	if slot.count == 0 {
		return nil
	}
	out := make([]uint64, slot.count)
	copy(out, slot.inline[:slot.count])
	return out
}

func (b *boundedKeyIndex[K]) Len() int { return len(b.values) }

func (b *boundedKeyIndex[K]) allocateSlot(key K) int {
	if len(b.order) < b.maxKeys {
		slotIdx := len(b.order)
		if slotIdx == cap(b.order) {
			nextCap := cap(b.order) * 2
			if nextCap < 16 {
				nextCap = 16
			}
			if nextCap > b.maxKeys {
				nextCap = b.maxKeys
			}
			nextOrder := make([]K, slotIdx, nextCap)
			copy(nextOrder, b.order)
			b.order = nextOrder
			nextSlots := make([]boundedKeySlot, slotIdx, nextCap)
			copy(nextSlots, b.slots)
			b.slots = nextSlots
		}
		b.order = append(b.order, key)
		b.slots = append(b.slots, boundedKeySlot{})
		b.values[key] = slotIdx
		return slotIdx
	}
	evict := b.order[b.orderHead]
	slotIdx := b.values[evict]
	delete(b.values, evict)
	// Overwriting the slot releases any backing string referenced by evict.
	b.order[b.orderHead] = key
	b.orderHead++
	if b.orderHead == len(b.order) {
		b.orderHead = 0
	}
	slot := &b.slots[slotIdx]
	slot.count = 0
	if slot.extra != nil {
		slot.extra = slot.extra[:0]
	}
	b.values[key] = slotIdx
	return slotIdx
}

type boundedRangeIndex struct {
	maxEvents int
	maxKeys   int
	values    map[string]int
	slots     [][]rangeEntry
	order     []string
	orderHead int
}

func newBoundedRangeIndex(maxEvents, maxKeys int) *boundedRangeIndex {
	return &boundedRangeIndex{maxEvents: maxEvents, maxKeys: maxKeys, values: make(map[string]int)}
}

func (b *boundedRangeIndex) Add(key string, entry rangeEntry) {
	if key == "" || b.maxKeys <= 0 {
		return
	}
	slotIdx, ok := b.values[key]
	if !ok {
		slotIdx = b.allocateSlot(key)
	}
	if b.maxEvents <= 0 {
		b.slots[slotIdx] = nil
		return
	}
	entries := b.slots[slotIdx]
	if len(entries) < b.maxEvents {
		entries = append(entries, entry)
	} else {
		copy(entries, entries[1:])
		entries[len(entries)-1] = entry
	}
	b.slots[slotIdx] = entries
}

func (b *boundedRangeIndex) Get(key string, seq uint64) []uint64 {
	slotIdx, ok := b.values[key]
	if !ok {
		return nil
	}
	entries := b.slots[slotIdx]
	if len(entries) == 0 {
		return nil
	}
	ids := make([]uint64, 0, len(entries))
	for _, entry := range entries {
		if seq >= entry.start && seq <= entry.end {
			ids = append(ids, entry.id)
		}
	}
	return ids
}

func (b *boundedRangeIndex) allocateSlot(key string) int {
	if len(b.order) < b.maxKeys {
		slotIdx := len(b.order)
		b.order = append(b.order, key)
		b.slots = append(b.slots, nil)
		b.values[key] = slotIdx
		return slotIdx
	}
	evict := b.order[b.orderHead]
	slotIdx := b.values[evict]
	delete(b.values, evict)
	b.order[b.orderHead] = key
	b.orderHead++
	if b.orderHead == len(b.order) {
		b.orderHead = 0
	}
	b.slots[slotIdx] = b.slots[slotIdx][:0]
	b.values[key] = slotIdx
	return slotIdx
}

func uniqueIDs(ids []uint64) []uint64 {
	if len(ids) < 2 {
		return ids
	}
	seen := make(map[uint64]struct{}, len(ids))
	out := ids[:0]
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}
