package cluster

import (
	"context"
	"errors"
	"sort"
	"time"

	channelruntime "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/channels"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	slotproxy "github.com/WuKongIM/WuKongIM/pkg/slot/proxy"
)

// ApplyMessageUpdate delegates a channel-owned mutation to the Slot FSM.
func (n *Node) ApplyMessageUpdate(ctx context.Context, q metadb.MessageUpdateMutation) (metadb.MessageUpdateMutationResult, error) {
	if err := n.ensureForeground(); err != nil {
		return metadb.MessageUpdateMutationResult{}, err
	}
	if n.defaultSlotProxy == nil {
		return metadb.MessageUpdateMutationResult{}, ErrNotStarted
	}
	if q.Op != "update" {
		epoch, err := n.messageContentEpoch(ctx)
		if err != nil {
			return metadb.MessageUpdateMutationResult{}, err
		}
		q.ExpectedContentEpoch = epoch
	}
	return n.defaultSlotProxy.ApplyMessageUpdate(ctx, q)
}

// ReadMessageUpdatesBatch reads latest content through authoritative Slot barriers.
// A discarded stale-route result permits one fresh read within the same context.
func (n *Node) ReadMessageUpdatesBatch(ctx context.Context, q []metadb.MessageUpdateRead) ([]metadb.MessageUpdatePage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := n.ensureForeground(); err != nil {
		return nil, err
	}
	if n.defaultSlotProxy == nil {
		return nil, ErrNotStarted
	}
	pages, err := n.defaultSlotProxy.ReadMessageUpdatesBatch(ctx, q)
	if !errors.Is(err, slotproxy.ErrReadStaleRoute) {
		return pages, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := n.ensureForeground(); err != nil {
		return nil, err
	}
	if n.defaultSlotProxy == nil {
		return nil, ErrNotStarted
	}
	return n.defaultSlotProxy.ReadMessageUpdatesBatch(ctx, q)
}

// overlayMessageContent changes only transient read results, never log records
// or replication payloads. The caller has already selected existing base rows.
func (n *Node) overlayMessageContent(ctx context.Context, messages []*channelruntime.Message) error {
	if len(messages) == 0 || n.defaultSlotProxy == nil {
		return nil
	}
	// When multiple bounded chunks are required, group pointers by (leader, slot)
	// so each physical Slot and leader node is visited in as few chunks as possible.
	ordered := messages
	var leaders []multiraft.NodeID
	var slots []multiraft.SlotID
	if len(messages) > metadb.MaxMessageUpdatePage {
		ordered = make([]*channelruntime.Message, len(messages))
		copy(ordered, messages)
		slotCache := make(map[string]multiraft.SlotID)
		leaderCache := make(map[multiraft.SlotID]multiraft.NodeID)
		slotOf := func(chID string) multiraft.SlotID {
			if s, ok := slotCache[chID]; ok {
				return s
			}
			s := n.SlotForKey(chID)
			slotCache[chID] = s
			return s
		}
		leaderOf := func(slot multiraft.SlotID) multiraft.NodeID {
			if slot == 0 {
				return 0
			}
			if l, ok := leaderCache[slot]; ok {
				return l
			}
			l, _ := n.LeaderOf(slot)
			leaderCache[slot] = l
			return l
		}
		sort.SliceStable(ordered, func(i, j int) bool {
			si := slotOf(ordered[i].ChannelID)
			sj := slotOf(ordered[j].ChannelID)
			li := leaderOf(si)
			lj := leaderOf(sj)
			if li != lj {
				return li < lj
			}
			return si < sj
		})
		leaders = make([]multiraft.NodeID, len(ordered))
		slots = make([]multiraft.SlotID, len(ordered))
		for i, m := range ordered {
			s := slotOf(m.ChannelID)
			slots[i] = s
			leaders[i] = leaderOf(s)
		}
	}
	// Bound retained overlay bytes independently of the original read size.
	lease := readpool.FromContext(ctx)
	var msgGroupBuf [metadb.MaxMessageUpdatePage]int
	for start := 0; start < len(ordered); {
		end := min(start+metadb.MaxMessageUpdatePage, len(ordered))
		if len(slots) > 0 {
			end = alignOverlayChunkEnd(start, end, len(ordered), metadb.MaxMessageUpdatePage, leaders, slots)
		}
		chunk := ordered[start:end]
		msgGroup := msgGroupBuf[:len(chunk)]
		reads := buildMessageUpdateOverlayReadsWithLease(chunk, msgGroup, lease)
		pages, err := n.ReadMessageUpdatesBatch(ctx, reads)
		if err != nil {
			return err
		}
		applyMessageUpdatePagesByGroup(chunk, pages, msgGroup)
		start = end
	}
	return nil
}

// buildMessageUpdateOverlayReads groups a bounded overlay chunk by ChannelKey,
// packing all per-channel ID lists into one backing slice with full-slice bounds
// and recording each message's group index in msgGroup.
func buildMessageUpdateOverlayReads(chunk []*channelruntime.Message, msgGroup []int) []metadb.MessageUpdateRead {
	return buildMessageUpdateOverlayReadsWithLease(chunk, msgGroup, nil)
}

func buildMessageUpdateOverlayReadsWithLease(chunk []*channelruntime.Message, msgGroup []int, lease *readpool.Lease) []metadb.MessageUpdateRead {
	if len(chunk) == 0 {
		return nil
	}
	first := chunk[0]
	firstKey := metadb.ChannelKey{ChannelID: first.ChannelID, ChannelType: int64(first.ChannelType)}
	singleChannel := true
	for i := 1; i < len(chunk); i++ {
		if chunk[i].ChannelID != firstKey.ChannelID || int64(chunk[i].ChannelType) != firstKey.ChannelType {
			singleChannel = false
			break
		}
	}
	idPool := clusterUpdateIDUint64Pool.MakeLen(lease, len(chunk))
	if singleChannel {
		for i, m := range chunk {
			idPool[i] = m.MessageID
			msgGroup[i] = 0
		}
		reads := clusterUpdateReadPool.MakeLen(lease, 1)
		reads[0] = metadb.MessageUpdateRead{
			ChannelID:   firstKey.ChannelID,
			ChannelType: firstKey.ChannelType,
			IDs:         idPool[:len(chunk):len(chunk)],
		}
		return reads
	}

	var (
		countsBuf   [metadb.MaxMessageUpdatePage]int
		keyOrderBuf [metadb.MaxMessageUpdatePage]metadb.ChannelKey
		seenTable   [512]uint16
		groupsMap   map[metadb.ChannelKey]int
	)
	useStackTable := len(chunk) <= 256
	if !useStackTable {
		groupsMap = make(map[metadb.ChannelKey]int, len(chunk))
	}
	uniqueCount := 0
	var prevKey metadb.ChannelKey
	prevGroup := -1
	for i, m := range chunk {
		key := metadb.ChannelKey{ChannelID: m.ChannelID, ChannelType: int64(m.ChannelType)}
		var g int
		if prevGroup >= 0 && key == prevKey {
			g = prevGroup
		} else if useStackTable {
			h := hashOverlayChannelKey(key) & uint64(len(seenTable)-1)
			found := false
			for {
				slot := seenTable[h]
				if slot == 0 {
					g = uniqueCount
					keyOrderBuf[g] = key
					uniqueCount++
					seenTable[h] = uint16(g + 1)
					break
				}
				if keyOrderBuf[slot-1] == key {
					g = int(slot - 1)
					found = true
					break
				}
				h = (h + 1) & uint64(len(seenTable)-1)
			}
			_ = found
			prevKey = key
			prevGroup = g
		} else {
			var ok bool
			g, ok = groupsMap[key]
			if !ok {
				g = uniqueCount
				groupsMap[key] = g
				keyOrderBuf[g] = key
				uniqueCount++
			}
			prevKey = key
			prevGroup = g
		}
		msgGroup[i] = g
		countsBuf[g]++
	}

	reads := clusterUpdateReadPool.MakeLen(lease, uniqueCount)
	var (
		offsetsBuf  [metadb.MaxMessageUpdatePage]int
		writePosBuf [metadb.MaxMessageUpdatePage]int
	)
	cursor := 0
	for g := 0; g < uniqueCount; g++ {
		reads[g] = metadb.MessageUpdateRead{
			ChannelID:   keyOrderBuf[g].ChannelID,
			ChannelType: keyOrderBuf[g].ChannelType,
		}
		offsetsBuf[g] = cursor
		writePosBuf[g] = cursor
		cursor += countsBuf[g]
	}
	for i, m := range chunk {
		g := msgGroup[i]
		w := writePosBuf[g]
		idPool[w] = m.MessageID
		writePosBuf[g] = w + 1
	}
	for g := range reads {
		start := offsetsBuf[g]
		end := start + countsBuf[g]
		reads[g].IDs = idPool[start:end:end]
	}
	return reads
}

func hashOverlayChannelKey(key metadb.ChannelKey) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64) ^ uint64(key.ChannelType)
	h *= prime64
	for i := 0; i < len(key.ChannelID); i++ {
		h ^= uint64(key.ChannelID[i])
		h *= prime64
	}
	return h
}

// applyMessageUpdatePagesByGroup joins exact replacements to detached original
// rows using precomputed per-message group indices instead of map lookups.
func applyMessageUpdatePagesByGroup(messages []*channelruntime.Message, pages []metadb.MessageUpdatePage, msgGroup []int) {
	var indexes []map[uint64]int
	anyUpdates := false
	for i, page := range pages {
		anyUpdates = anyUpdates || len(page.Updates) > 0
		if len(page.Updates) > 8 {
			if indexes == nil {
				indexes = make([]map[uint64]int, len(pages))
			}
			indexes[i] = make(map[uint64]int, len(page.Updates))
			for j := range page.Updates {
				indexes[i][page.Updates[j].MessageID] = j
			}
		}
	}
	if !anyUpdates {
		return
	}
	for i, m := range messages {
		group := msgGroup[i]
		if group < 0 || group >= len(pages) {
			continue
		}
		rows := pages[group].Updates
		index := -1
		if len(rows) > 8 {
			if pos, found := indexes[group][m.MessageID]; found {
				index = pos
			}
		} else {
			for pos := len(rows) - 1; pos >= 0; pos-- {
				if rows[pos].MessageID == m.MessageID {
					index = pos
					break
				}
			}
		}
		if index < 0 {
			continue
		}
		row := &rows[index]
		if row.MessageSeq == m.MessageSeq {
			m.Payload = row.Payload
			m.Version = row.Version
			m.UpdatedAtMS = row.UpdatedAtMS
		}
	}
}

// applyMessageUpdatePages joins exact replacements to detached original rows.
// Identity and sequence must both match; unrelated/recreated records are ignored.
func applyMessageUpdatePages(messages []*channelruntime.Message, pages []metadb.MessageUpdatePage, groups map[metadb.ChannelKey]int) {
	var indexes []map[uint64]int
	anyUpdates := false
	for i, page := range pages {
		anyUpdates = anyUpdates || len(page.Updates) > 0
		if len(page.Updates) > 8 {
			if indexes == nil {
				indexes = make([]map[uint64]int, len(pages))
			}
			indexes[i] = make(map[uint64]int, len(page.Updates))
			for j := range page.Updates {
				indexes[i][page.Updates[j].MessageID] = j
			}
		}
	}
	if !anyUpdates {
		return
	}
	for _, m := range messages {
		group, ok := groups[metadb.ChannelKey{ChannelID: m.ChannelID, ChannelType: int64(m.ChannelType)}]
		if !ok {
			continue
		}
		rows := pages[group].Updates
		index := -1
		if len(rows) > 8 {
			if i, found := indexes[group][m.MessageID]; found {
				index = i
			}
		} else {
			// Small recent-message pages avoid per-channel maps and large struct copies.
			// The bound of eight keeps total matching work linear in the batch size.
			for i := len(rows) - 1; i >= 0; i-- {
				if rows[i].MessageID == m.MessageID {
					index = i
					break
				}
			}
		}
		if index < 0 {
			continue
		}
		row := &rows[index]
		if row.MessageSeq == m.MessageSeq {
			m.Payload = row.Payload
			m.Version = row.Version
			m.UpdatedAtMS = row.UpdatedAtMS
		}
	}
}

// overlayMessageReads keeps replacement growth inside the caller's page budget.
// A larger edited body shortens the page and preserves the next sequence.
func (n *Node) overlayMessageReads(ctx context.Context, reads []channels.CommittedRead, results []channels.CommittedReadResult) error {
	var slotForKey func(string) multiraft.SlotID
	var leaderOf func(multiraft.SlotID) (multiraft.NodeID, error)
	if n != nil {
		slotForKey = n.SlotForKey
		leaderOf = n.LeaderOf
	}
	return overlayMessageReadResultsBySlot(ctx, reads, results, slotForKey, leaderOf, n.overlayMessageContent)
}

// overlayMessageReadResults bounds replacement reads and preserves each source page.
func overlayMessageReadResults(ctx context.Context, reads []channels.CommittedRead, results []channels.CommittedReadResult, overlay func(context.Context, []*channelruntime.Message) error) error {
	return overlayMessageReadResultsBySlot(ctx, reads, results, nil, nil, overlay)
}

type overlayRowOrder struct {
	row    int
	leader multiraft.NodeID
	slot   multiraft.SlotID
}

type overlayTarget struct {
	row, index int
	message    *channelruntime.Message
}

var (
	overlayMsgPtrSlicePool = readpool.NewSlicePool[*channelruntime.Message](256)
	overlayRowOrderPool    = readpool.NewSlicePool[overlayRowOrder](256)
	overlayTargetSlicePool = readpool.NewSlicePool[overlayTarget](1024)
	overlayNodeIDSlicePool = readpool.NewSlicePool[multiraft.NodeID](1024)
	overlaySlotIDSlicePool = readpool.NewSlicePool[multiraft.SlotID](1024)
)

// overlayMessageReadResultsBySlot groups multi-chunk overlay rows by
// (leaderNodeID, slotID) before chunking at MaxMessageUpdatePage so wide
// multi-conversation reads avoid issuing duplicate Slot ReadIndex barriers and
// cross-node RPCs across chunks while preserving exact per-row sequence order.
func overlayMessageReadResultsBySlot(
	ctx context.Context,
	reads []channels.CommittedRead,
	results []channels.CommittedReadResult,
	slotForKey func(string) multiraft.SlotID,
	leaderOf func(multiraft.SlotID) (multiraft.NodeID, error),
	overlay func(context.Context, []*channelruntime.Message) error,
) error {
	if len(reads) != len(results) {
		return channelruntime.ErrInvalidConfig
	}
	totalTargets := 0
	for i := range results {
		if results[i].Err == nil {
			totalTargets += len(results[i].Read.Messages)
		}
	}
	if totalTargets == 0 {
		return nil
	}

	lease := readpool.FromContext(ctx)
	var (
		usedBuf [256]int
		doneBuf [256]bool
		used    []int
		done    []bool
	)
	if len(results) <= len(usedBuf) {
		used = usedBuf[:len(results)]
		done = doneBuf[:len(results)]
	} else {
		used = make([]int, len(results))
		done = make([]bool, len(results))
	}
	chunkBuf := overlayMsgPtrSlicePool.MakeCap(lease, min(totalTargets, metadb.MaxMessageUpdatePage))

	// Single-chunk fast path: up to MaxMessageUpdatePage messages fit one
	// overlay call without allocating rowOrder, target, used, done, or chunk slices.
	if totalTargets <= metadb.MaxMessageUpdatePage {
		var (
			targetRowBuf [metadb.MaxMessageUpdatePage]int
			targetIdxBuf [metadb.MaxMessageUpdatePage]int
			targetMsgBuf [metadb.MaxMessageUpdatePage]*channelruntime.Message
		)
		n := 0
		for i := range results {
			if results[i].Err != nil || len(results[i].Read.Messages) == 0 {
				continue
			}
			msgs := results[i].Read.Messages
			for j := range msgs {
				targetRowBuf[n] = i
				targetIdxBuf[n] = j
				targetMsgBuf[n] = &msgs[j]
				n++
			}
		}
		batchLimit := metadb.MaxMessageUpdatePage
		for start := 0; start < n; {
			end := min(start+batchLimit, n)
			chunk := chunkBuf[:0]
			for k := start; k < end; k++ {
				if !done[targetRowBuf[k]] {
					chunk = append(chunk, targetMsgBuf[k])
				}
			}
			if len(chunk) == 0 {
				start = end
				continue
			}
			err := overlay(ctx, chunk)
			if errors.Is(err, metadb.ErrInvalidArgument) && len(chunk) > 7 {
				batchLimit = 7
				continue
			}
			if err != nil {
				return err
			}
			for k := start; k < end; k++ {
				row := targetRowBuf[k]
				if done[row] {
					continue
				}
				budget := reads[row].Request.MaxBytes
				if budget <= 0 || budget > metadb.MaxMessageUpdatePageBytes {
					budget = metadb.MaxMessageUpdatePageBytes
				}
				msg := targetMsgBuf[k]
				size := len(msg.Payload) + len(msg.PublicationMetadata)
				if used[row]+size > budget {
					truncateMessageUpdateRead(reads[row], &results[row], targetIdxBuf[k])
					done[row] = true
					continue
				}
				used[row] += size
			}
			start = end
		}
		return nil
	}

	rows := overlayRowOrderPool.MakeCap(lease, len(results))
	groupBySlot := slotForKey != nil
	var (
		fastLeader [257]multiraft.NodeID
		fastCached [257]bool
		leaderMap  map[multiraft.SlotID]multiraft.NodeID
	)
	for i := range results {
		if results[i].Err != nil || len(results[i].Read.Messages) == 0 {
			continue
		}
		entry := overlayRowOrder{row: i}
		if groupBySlot {
			chID := results[i].Read.Messages[0].ChannelID
			if chID == "" {
				chID = reads[i].ChannelID.ID
			}
			entry.slot = slotForKey(chID)
			if leaderOf != nil && entry.slot != 0 {
				if entry.slot < multiraft.SlotID(len(fastLeader)) {
					if !fastCached[entry.slot] {
						fastLeader[entry.slot], _ = leaderOf(entry.slot)
						fastCached[entry.slot] = true
					}
					entry.leader = fastLeader[entry.slot]
				} else {
					if leaderMap == nil {
						leaderMap = make(map[multiraft.SlotID]multiraft.NodeID)
					}
					l, ok := leaderMap[entry.slot]
					if !ok {
						l, _ = leaderOf(entry.slot)
						leaderMap[entry.slot] = l
					}
					entry.leader = l
				}
			}
		}
		rows = append(rows, entry)
	}
	if groupBySlot {
		sort.SliceStable(rows, func(i, j int) bool {
			if rows[i].leader != rows[j].leader {
				return rows[i].leader < rows[j].leader
			}
			return rows[i].slot < rows[j].slot
		})
	}

	targets := overlayTargetSlicePool.MakeCap(lease, totalTargets)
	var targetLeaders []multiraft.NodeID
	var targetSlots []multiraft.SlotID
	if groupBySlot {
		targetLeaders = overlayNodeIDSlicePool.MakeCap(lease, totalTargets)
		targetSlots = overlaySlotIDSlicePool.MakeCap(lease, totalTargets)
	}
	for _, r := range rows {
		for j := range results[r.row].Read.Messages {
			targets = append(targets, overlayTarget{r.row, j, &results[r.row].Read.Messages[j]})
			if groupBySlot {
				targetLeaders = append(targetLeaders, r.leader)
				targetSlots = append(targetSlots, r.slot)
			}
		}
	}

	batchLimit := metadb.MaxMessageUpdatePage
	for start := 0; start < len(targets); {
		end := min(start+batchLimit, len(targets))
		if groupBySlot && batchLimit == metadb.MaxMessageUpdatePage {
			end = alignOverlayChunkEnd(start, end, len(targets), batchLimit, targetLeaders, targetSlots)
		}
		chunk := chunkBuf[:0]
		for _, item := range targets[start:end] {
			if !done[item.row] {
				chunk = append(chunk, item.message)
			}
		}
		if len(chunk) == 0 {
			start = end
			continue
		}
		err := overlay(ctx, chunk)
		if errors.Is(err, metadb.ErrInvalidArgument) && len(chunk) > 7 {
			// Seven maximum-sized replacements fit the eight-MiB encoded reply bound.
			// Retry only this unconsumed chunk; no sequence or page state has advanced.
			batchLimit = 7
			continue
		}
		if err != nil {
			return err
		}
		for _, item := range targets[start:end] {
			if done[item.row] {
				continue
			}
			budget := reads[item.row].Request.MaxBytes
			if budget <= 0 || budget > metadb.MaxMessageUpdatePageBytes {
				budget = metadb.MaxMessageUpdatePageBytes
			}
			size := len(item.message.Payload) + len(item.message.PublicationMetadata)
			if used[item.row]+size > budget {
				truncateMessageUpdateRead(reads[item.row], &results[item.row], item.index)
				done[item.row] = true
				continue
			}
			used[item.row] += size
		}
		start = end
	}
	return nil
}

// alignOverlayChunkEnd avoids straddling a leader or physical Slot boundary
// when pulling the chunk end back does not increase total remaining chunks.
func alignOverlayChunkEnd(start, end, total, limit int, leaders []multiraft.NodeID, slots []multiraft.SlotID) int {
	if end >= total || end <= start || limit <= 0 {
		return end
	}
	baseRemainingChunks := (total - end + limit - 1) / limit
	// First prefer avoiding a leader split across chunks when chunk count stays constant.
	if len(leaders) == total && leaders[end] != 0 && leaders[end] == leaders[end-1] {
		leaderStart := end - 1
		for leaderStart > start && leaders[leaderStart-1] == leaders[end] {
			leaderStart--
		}
		if leaderStart > start && (total-leaderStart+limit-1)/limit <= baseRemainingChunks {
			return leaderStart
		}
	}
	// Otherwise avoid splitting a single physical Slot across chunks when chunk count stays constant.
	if len(slots) == total && slots[end] != 0 && slots[end] == slots[end-1] {
		slotStart := end - 1
		for slotStart > start && slots[slotStart-1] == slots[end] {
			slotStart--
		}
		if slotStart > start && (total-slotStart+limit-1)/limit <= baseRemainingChunks {
			return slotStart
		}
	}
	return end
}
func truncateMessageUpdateRead(read channels.CommittedRead, result *channels.CommittedReadResult, count int) {
	if count == 0 {
		result.Err = metadb.ErrInvalidArgument
		result.Read.Messages = nil
		return
	}
	result.ContentTruncated = true
	last := result.Read.Messages[count-1].MessageSeq
	result.Read.Messages = result.Read.Messages[:count:count]
	if read.Request.Reverse {
		result.Read.NextSeq = last - 1
	} else {
		result.Read.NextSeq = last + 1
	}
}

// ListPendingMessageUpdates exposes bounded source work only while this node
// owns the hash slot; dispatch still revalidates through authoritative reads.
func (n *Node) ListPendingMessageUpdates(ctx context.Context, hs metadb.HashSlot, cursor metadb.MessageUpdatePendingCursor, limit int) ([]metadb.MessageUpdate, metadb.MessageUpdatePendingCursor, bool, error) {
	owned, err := n.IsLocalLeaderHashSlot(ctx, hs)
	if err != nil {
		return nil, cursor, false, err
	}
	if !owned {
		return nil, cursor, false, ErrNotLeader
	}
	return n.defaultSlotMetaDB.ForHashSlot(uint16(hs)).ListPendingMessageUpdates(ctx, cursor, limit)
}

// ListMessageUpdateRetentionCandidates scans body-free cleanup keys on the owner.
func (n *Node) ListMessageUpdateRetentionCandidates(ctx context.Context, hs metadb.HashSlot, cursor metadb.MessageUpdateRetentionCursor, limit int) ([]metadb.MessageUpdate, metadb.MessageUpdateRetentionCursor, bool, error) {
	owned, err := n.IsLocalLeaderHashSlot(ctx, hs)
	if err != nil {
		return nil, cursor, false, err
	}
	if !owned {
		return nil, cursor, false, ErrNotLeader
	}
	return n.defaultSlotMetaDB.ForHashSlot(uint16(hs)).ListMessageUpdateRetentionCandidates(ctx, cursor, limit)
}

// messageContentEpoch reads Controller state outside the restored metadata.
// The serving proposer invokes it under maintenance admission, including RPCs
// delayed across restore. Accepted proposals precede restore's Slot drain.
func (n *Node) messageContentEpoch(ctx context.Context) (uint64, error) {
	_, epoch, err := n.LocalBackupSessionEpoch(ctx)
	return epoch, err
}

const readSlotBarrierTimeout = 5 * time.Second

func (n *Node) withReadSlotBarrierDeadline(ctx context.Context) (context.Context, *readBarrierDeadlineContext) {
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= readSlotBarrierTimeout {
		return ctx, nil
	}
	dc := n.readBarrierDeadlines.acquire(ctx, time.Now().Add(readSlotBarrierTimeout))
	return dc, dc
}

// ReadSlotBarrier confirms current local Slot leadership with a quorum read
// index and waits for durable apply without creating a metadata log entry.
func (n *Node) ReadSlotBarrier(ctx context.Context, slot multiraft.SlotID) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := n.ensureForeground(); err != nil {
		return err
	}
	if n.defaultSlotRuntime == nil {
		return ErrNotStarted
	}
	if err := n.enterWriteAdmission(); err != nil {
		return err
	}
	defer n.leaveWriteAdmission()
	ctx, dc := n.withReadSlotBarrierDeadline(ctx)
	if dc != nil {
		defer dc.release()
	}
	return n.defaultSlotRuntime.ReadBarrier(ctx, slot)
}

// ReadSlotBarriers confirms current local Slot leadership for every Slot in
// slots with quorum read indexes and waits for durable apply on each Slot
// without creating metadata log entries, coalescing outbound heartbeats per peer.
func (n *Node) ReadSlotBarriers(ctx context.Context, slots []multiraft.SlotID) []error {
	return n.ReadSlotBarriersInto(ctx, slots, nil)
}

// ReadSlotBarriersInto behaves identically to ReadSlotBarriers while reusing
// caller-provided dst capacity when large enough to avoid per-call []error allocs.
func (n *Node) ReadSlotBarriersInto(ctx context.Context, slots []multiraft.SlotID, dst []error) []error {
	if len(slots) == 0 {
		return nil
	}
	if len(slots) == 1 {
		var errs []error
		if cap(dst) >= 1 {
			errs = dst[:1]
		} else {
			errs = make([]error, 1)
		}
		errs[0] = n.ReadSlotBarrier(ctx, slots[0])
		return errs
	}
	if ctx == nil {
		ctx = context.Background()
	}
	fillErr := func(err error) []error {
		var errs []error
		if cap(dst) >= len(slots) {
			errs = dst[:len(slots)]
		} else {
			errs = make([]error, len(slots))
		}
		for i := range errs {
			errs[i] = err
		}
		return errs
	}
	if err := n.ensureForeground(); err != nil {
		return fillErr(err)
	}
	if n.defaultSlotRuntime == nil {
		return fillErr(ErrNotStarted)
	}
	if err := n.enterWriteAdmission(); err != nil {
		return fillErr(err)
	}
	defer n.leaveWriteAdmission()
	ctx, dc := n.withReadSlotBarrierDeadline(ctx)
	if dc != nil {
		defer dc.release()
	}
	return n.defaultSlotRuntime.ReadBarriersInto(ctx, slots, dst)
}
