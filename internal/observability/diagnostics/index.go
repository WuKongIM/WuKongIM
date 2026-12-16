package diagnostics

import (
	"fmt"
	"time"
)

const recallForwardStage Stage = "channel.append.forward"

type indexes struct {
	trace       *boundedIndex
	client      *boundedIndex
	channel     *boundedIndex
	uid         *boundedIndex
	channelSeq  *boundedIndex
	node        *boundedIndex
	peerNode    *boundedIndex
	slot        *boundedIndex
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
		channelSeq:  newBoundedIndex(maxEventsPerKey, maxKeys),
		node:        newBoundedIndex(maxEventsPerKey, maxKeys),
		peerNode:    newBoundedIndex(maxEventsPerKey, maxKeys),
		slot:        newBoundedIndex(maxEventsPerKey, maxKeys),
		stage:       newBoundedIndex(maxEventsPerKey, maxKeys),
		channelSpan: newBoundedRangeIndex(maxEventsPerKey, maxKeys),
	}
}

func (i *indexes) add(id uint64, event Event) {
	if event.TraceID != "" {
		i.trace.Add(event.TraceID, id)
	}
	if event.ClientMsgNo != "" {
		i.client.Add(event.ClientMsgNo, id)
	}
	if event.ChannelKey != "" {
		i.channel.Add(event.ChannelKey, id)
		if event.MessageSeq > 0 {
			i.channelSeq.Add(channelSeqKey(event.ChannelKey, event.MessageSeq), id)
		}
	}
	if event.FromUID != "" {
		i.uid.Add(event.FromUID, id)
	}
	if event.NodeID > 0 {
		i.node.Add(fmt.Sprint(event.NodeID), id)
	}
	if event.PeerNodeID > 0 {
		i.peerNode.Add(fmt.Sprint(event.PeerNodeID), id)
	}
	if event.SlotID > 0 {
		i.slot.Add(fmt.Sprint(event.SlotID), id)
	}
	if event.Stage != "" {
		i.addStage(id, event)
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
			ids = append(ids, i.channelSeq.Get(channelSeqKey(q.ChannelKey, q.MessageSeq))...)
			ids = append(ids, i.channelSpan.Get(q.ChannelKey, q.MessageSeq)...)
		} else {
			ids = append(ids, i.channel.Get(q.ChannelKey)...)
		}
	}
	if q.UID != "" {
		ids = append(ids, i.uid.Get(q.UID)...)
	}
	if q.SlotID > 0 {
		ids = append(ids, i.slot.Get(fmt.Sprint(q.SlotID))...)
	}
	if q.Stage != "" {
		ids = append(ids, i.stageIDs(q.Stage)...)
	}
	return uniqueIDs(ids)
}

func (i *indexes) addStage(id uint64, event Event) {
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
	(*index).add(id, event)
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

func (r *rpcRecallIndex) add(id uint64, event Event) {
	r.recent = appendRecallID(r.recent, id, r.recentLimit)
	observed := event.RPC != nil
	if event.Stage == recallForwardStage {
		observed = event.RPCReference != nil && event.RPCReference.Valid()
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

type boundedIndex struct {
	maxEvents int
	maxKeys   int
	values    map[string][]uint64
	order     []string
	orderHead int
}

func newBoundedIndex(maxEvents, maxKeys int) *boundedIndex {
	return &boundedIndex{maxEvents: maxEvents, maxKeys: maxKeys, values: make(map[string][]uint64)}
}

func (b *boundedIndex) Add(key string, id uint64) {
	if key == "" || b.maxKeys <= 0 {
		return
	}
	ids, ok := b.values[key]
	if !ok {
		b.recordKey(key)
	}
	if b.maxEvents <= 0 {
		b.values[key] = nil
		return
	}
	if len(ids) < b.maxEvents {
		ids = append(ids, id)
	} else {
		copy(ids, ids[1:])
		ids[len(ids)-1] = id
	}
	b.values[key] = ids
}

func (b *boundedIndex) Get(key string) []uint64 {
	ids := b.values[key]
	if len(ids) == 0 {
		return nil
	}
	return append([]uint64(nil), ids...)
}

func (b *boundedIndex) Len() int { return len(b.values) }

func (b *boundedIndex) recordKey(key string) {
	if len(b.order) < b.maxKeys {
		b.order = append(b.order, key)
		return
	}
	evict := b.order[b.orderHead]
	// Overwriting the slot releases any backing string referenced by evict.
	b.order[b.orderHead] = key
	b.orderHead++
	if b.orderHead == len(b.order) {
		b.orderHead = 0
	}
	delete(b.values, evict)
}

type boundedRangeIndex struct {
	maxEvents int
	maxKeys   int
	values    map[string][]rangeEntry
	order     []string
	orderHead int
}

func newBoundedRangeIndex(maxEvents, maxKeys int) *boundedRangeIndex {
	return &boundedRangeIndex{maxEvents: maxEvents, maxKeys: maxKeys, values: make(map[string][]rangeEntry)}
}

func (b *boundedRangeIndex) Add(key string, entry rangeEntry) {
	if key == "" || b.maxKeys <= 0 {
		return
	}
	entries, ok := b.values[key]
	if !ok {
		b.recordKey(key)
	}
	if b.maxEvents <= 0 {
		b.values[key] = nil
		return
	}
	if len(entries) < b.maxEvents {
		entries = append(entries, entry)
	} else {
		copy(entries, entries[1:])
		entries[len(entries)-1] = entry
	}
	b.values[key] = entries
}

func (b *boundedRangeIndex) Get(key string, seq uint64) []uint64 {
	entries := b.values[key]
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

func (b *boundedRangeIndex) recordKey(key string) {
	if len(b.order) < b.maxKeys {
		b.order = append(b.order, key)
		return
	}
	evict := b.order[b.orderHead]
	b.order[b.orderHead] = key
	b.orderHead++
	if b.orderHead == len(b.order) {
		b.orderHead = 0
	}
	delete(b.values, evict)
}

func channelSeqKey(channelKey string, seq uint64) string {
	return fmt.Sprintf("%s#%d", channelKey, seq)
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
