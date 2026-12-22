package cluster

import (
	"context"
	"sync"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/channels"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

const (
	channelRuntimeMetaChunkFreelistSlots = 32
	maxPooledChannelRuntimeMetaChunkCap  = 16
)

var channelRuntimeMetaChunkFreelist struct {
	mu    sync.Mutex
	items [channelRuntimeMetaChunkFreelistSlots]*[]metadb.ChannelRuntimeMeta
	count int
}

func acquireChannelRuntimeMetaChunkBuf() *[]metadb.ChannelRuntimeMeta {
	channelRuntimeMetaChunkFreelist.mu.Lock()
	if channelRuntimeMetaChunkFreelist.count > 0 {
		channelRuntimeMetaChunkFreelist.count--
		p := channelRuntimeMetaChunkFreelist.items[channelRuntimeMetaChunkFreelist.count]
		channelRuntimeMetaChunkFreelist.items[channelRuntimeMetaChunkFreelist.count] = nil
		channelRuntimeMetaChunkFreelist.mu.Unlock()
		return p
	}
	channelRuntimeMetaChunkFreelist.mu.Unlock()
	buf := make([]metadb.ChannelRuntimeMeta, 0, maxPooledChannelRuntimeMetaChunkCap)
	return &buf
}

func releaseChannelRuntimeMetaChunkBuf(p *[]metadb.ChannelRuntimeMeta) {
	if p == nil {
		return
	}
	s := *p
	clear(s)
	if cap(s) > maxPooledChannelRuntimeMetaChunkCap {
		return
	}
	*p = s[:0]
	channelRuntimeMetaChunkFreelist.mu.Lock()
	if channelRuntimeMetaChunkFreelist.count < channelRuntimeMetaChunkFreelistSlots {
		channelRuntimeMetaChunkFreelist.items[channelRuntimeMetaChunkFreelist.count] = p
		channelRuntimeMetaChunkFreelist.count++
	}
	channelRuntimeMetaChunkFreelist.mu.Unlock()
}

// ScanChannelRuntimeMetaSlotPage reads one channel runtime metadata page for a physical Slot.
func (n *Node) ScanChannelRuntimeMetaSlotPage(ctx context.Context, slotID uint32, after metadb.ChannelRuntimeMetaCursor, limit int) ([]metadb.ChannelRuntimeMeta, metadb.ChannelRuntimeMetaCursor, bool, error) {
	var metas []metadb.ChannelRuntimeMeta
	cursor, done, err := n.scanChannelRuntimeMetaSlotPageEach(ctx, slotID, after, limit, func(_ uint16, m metadb.ChannelRuntimeMeta) {
		if metas == nil {
			metas = make([]metadb.ChannelRuntimeMeta, 0, limit)
		}
		metas = append(metas, m)
	})
	if err != nil {
		return nil, metadb.ChannelRuntimeMetaCursor{}, false, err
	}
	if metas == nil {
		metas = []metadb.ChannelRuntimeMeta{}
	}
	return metas, cursor, done, nil
}

// ListRepairScannerRuntimeMetaPage reads one repair-scanner page and preserves each row's owning hash slot.
func (n *Node) ListRepairScannerRuntimeMetaPage(ctx context.Context, slotID uint32, after metadb.ChannelRuntimeMetaCursor, limit int) ([]channels.RepairScannerRuntimeMeta, metadb.ChannelRuntimeMetaCursor, bool, error) {
	return n.ListRepairScannerRuntimeMetaPageInto(ctx, slotID, after, limit, nil)
}

// ListRepairScannerRuntimeMetaPageInto reads one repair-scanner page into dst[:0]
// when its capacity suffices, clearing stale tail entries on reuse.
func (n *Node) ListRepairScannerRuntimeMetaPageInto(ctx context.Context, slotID uint32, after metadb.ChannelRuntimeMetaCursor, limit int, dst []channels.RepairScannerRuntimeMeta) ([]channels.RepairScannerRuntimeMeta, metadb.ChannelRuntimeMetaCursor, bool, error) {
	rows, cursor, done, _, err := n.ListRepairScannerRuntimeMetaPageWithBackingInto(ctx, slotID, after, limit, dst, nil)
	return rows, cursor, done, err
}

// ListRepairScannerRuntimeMetaPageWithBackingInto reads one repair-scanner page
// into dst[:0] while reusing u64Dst as the backing slab for row Replicas/ISR slices.
func (n *Node) ListRepairScannerRuntimeMetaPageWithBackingInto(ctx context.Context, slotID uint32, after metadb.ChannelRuntimeMetaCursor, limit int, dst []channels.RepairScannerRuntimeMeta, u64Dst []uint64) ([]channels.RepairScannerRuntimeMeta, metadb.ChannelRuntimeMetaCursor, bool, []uint64, error) {
	clear(dst)
	out := dst[:0]
	cursor, done, u64Out, err := n.scanChannelRuntimeMetaSlotPageEachWithBacking(ctx, slotID, after, limit, u64Dst, func(hashSlot uint16, m metadb.ChannelRuntimeMeta) {
		if cap(out) < limit {
			out = make([]channels.RepairScannerRuntimeMeta, 0, limit)
		}
		out = append(out, channels.RepairScannerRuntimeMeta{HashSlot: hashSlot, Meta: m})
	})
	if err != nil {
		return nil, metadb.ChannelRuntimeMetaCursor{}, false, u64Out, err
	}
	if out == nil {
		out = []channels.RepairScannerRuntimeMeta{}
	}
	return out, cursor, done, u64Out, nil
}

func (n *Node) scanChannelRuntimeMetaSlotPageEach(
	ctx context.Context,
	slotID uint32,
	after metadb.ChannelRuntimeMetaCursor,
	limit int,
	emit func(hashSlot uint16, meta metadb.ChannelRuntimeMeta),
) (metadb.ChannelRuntimeMetaCursor, bool, error) {
	cursor, done, _, err := n.scanChannelRuntimeMetaSlotPageEachWithBacking(ctx, slotID, after, limit, nil, emit)
	return cursor, done, err
}

func (n *Node) scanChannelRuntimeMetaSlotPageEachWithBacking(
	ctx context.Context,
	slotID uint32,
	after metadb.ChannelRuntimeMetaCursor,
	limit int,
	u64Slab []uint64,
	emit func(hashSlot uint16, meta metadb.ChannelRuntimeMeta),
) (metadb.ChannelRuntimeMetaCursor, bool, []uint64, error) {
	if err := ctxErr(ctx); err != nil {
		return metadb.ChannelRuntimeMetaCursor{}, false, u64Slab, err
	}
	if err := n.ensureForeground(); err != nil {
		return metadb.ChannelRuntimeMetaCursor{}, false, u64Slab, err
	}
	if n.defaultSlotMetaDB == nil {
		return metadb.ChannelRuntimeMetaCursor{}, false, u64Slab, ErrNotStarted
	}
	if limit <= 0 {
		return metadb.ChannelRuntimeMetaCursor{}, false, u64Slab, metadb.ErrInvalidArgument
	}
	var hashSlotsStack [32]uint16
	n.mu.RLock()
	hashSlots := hashSlotsOfPhysicalSlotInto(n.controlSnapshot.HashSlots, slotID, hashSlotsStack[:0])
	n.mu.RUnlock()
	if len(hashSlots) == 0 {
		return metadb.ChannelRuntimeMetaCursor{}, false, u64Slab, ErrSlotNotFound
	}

	// Single-hashSlot fast path avoids any k-way merge heap overhead.
	if len(hashSlots) == 1 {
		hs := hashSlots[0]
		var (
			pooled *[]metadb.ChannelRuntimeMeta
			dst    []metadb.ChannelRuntimeMeta
		)
		if limit <= maxPooledChannelRuntimeMetaChunkCap {
			pooled = acquireChannelRuntimeMetaChunkBuf()
			dst = (*pooled)[:0]
			defer func() {
				*pooled = dst
				releaseChannelRuntimeMetaChunkBuf(pooled)
			}()
		}
		rows, next, done, u64Out, err := n.defaultSlotMetaDB.ForHashSlot(hs).ListChannelRuntimeMetaPageWithBackingInto(ctx, after, limit, dst, u64Slab)
		if pooled != nil {
			dst = rows
		}
		if err != nil {
			return metadb.ChannelRuntimeMetaCursor{}, false, u64Out, err
		}
		for i := range rows {
			emit(hs, rows[i])
		}
		if len(rows) == 0 {
			return after, true, u64Out, nil
		}
		return next, done, u64Out, nil
	}

	// Concrete typed min-heap of per-hashSlot adaptive streams (zero container/heap
	// interface boxing). Seed each slot with 1 row to avoid wasting decodes on
	// non-contributing slots, then adaptively prefetch 4 -> 8 -> 16 rows (capped
	// by remaining page budget) only when a slot actually wins the merge heap.
	var streamsStack [32]channelRuntimeMetaMergeStream
	var streams []channelRuntimeMetaMergeStream
	if len(hashSlots) <= len(streamsStack) {
		streams = streamsStack[:0]
	} else {
		streams = make([]channelRuntimeMetaMergeStream, 0, len(hashSlots))
	}
	var seedBuf [1]metadb.ChannelRuntimeMeta
	for _, hashSlot := range hashSlots {
		rows, nextCursor, done, nextSlab, err := n.defaultSlotMetaDB.ForHashSlot(hashSlot).ListChannelRuntimeMetaPageWithBackingInto(ctx, after, 1, seedBuf[:0], u64Slab)
		u64Slab = nextSlab
		if err != nil {
			return metadb.ChannelRuntimeMetaCursor{}, false, u64Slab, err
		}
		if len(rows) == 0 {
			continue
		}
		streams = append(streams, channelRuntimeMetaMergeStream{
			hashSlot:  hashSlot,
			head:      rows[0],
			cursor:    nextCursor,
			done:      done,
			nextChunk: 4,
		})
	}
	if len(streams) == 0 {
		return after, true, u64Slab, nil
	}
	defer func() {
		for i := range streams {
			if streams[i].pooledBuf != nil {
				*streams[i].pooledBuf = streams[i].buf
				releaseChannelRuntimeMetaChunkBuf(streams[i].pooledBuf)
				streams[i].pooledBuf = nil
				streams[i].buf = nil
			}
		}
	}()
	for i := len(streams)/2 - 1; i >= 0; i-- {
		siftDownChannelRuntimeMetaStreams(streams, i)
	}

	count := 0
	cursor := after
	for count < limit && len(streams) > 0 {
		top := &streams[0]
		emitted := top.head
		emit(top.hashSlot, emitted)
		count++
		cursor = metadb.ChannelRuntimeMetaCursor{ChannelID: emitted.ChannelID, ChannelType: emitted.ChannelType}

		if top.idx < len(top.buf) {
			top.head = top.buf[top.idx]
			top.idx++
			siftDownChannelRuntimeMetaStreams(streams, 0)
			continue
		}
		if top.done {
			if top.pooledBuf != nil {
				*top.pooledBuf = top.buf
				releaseChannelRuntimeMetaChunkBuf(top.pooledBuf)
				top.pooledBuf = nil
				top.buf = nil
			}
			last := len(streams) - 1
			streams[0] = streams[last]
			streams[last] = channelRuntimeMetaMergeStream{}
			streams = streams[:last]
			if len(streams) > 0 {
				siftDownChannelRuntimeMetaStreams(streams, 0)
			}
			continue
		}

		if count >= limit {
			// top.done is false, so at least one more row exists in this stream;
			// return done == false without a wasted refill scan past the page boundary.
			break
		}

		// Refill this winning stream, capping prefetch at the remaining page budget.
		remaining := limit - count
		fetchLimit := top.nextChunk
		if fetchLimit > remaining {
			fetchLimit = remaining
		}
		if fetchLimit < 1 {
			fetchLimit = 1
		}
		if top.pooledBuf == nil && fetchLimit <= maxPooledChannelRuntimeMetaChunkCap {
			top.pooledBuf = acquireChannelRuntimeMetaChunkBuf()
			top.buf = (*top.pooledBuf)[:0]
		}
		rows, nextCursor, done, nextSlab, err := n.defaultSlotMetaDB.ForHashSlot(top.hashSlot).ListChannelRuntimeMetaPageWithBackingInto(ctx, top.cursor, fetchLimit, top.buf[:0], u64Slab)
		u64Slab = nextSlab
		if err != nil {
			return metadb.ChannelRuntimeMetaCursor{}, false, u64Slab, err
		}
		if len(rows) == 0 {
			if top.pooledBuf != nil {
				*top.pooledBuf = rows
				releaseChannelRuntimeMetaChunkBuf(top.pooledBuf)
				top.pooledBuf = nil
				top.buf = nil
			}
			last := len(streams) - 1
			streams[0] = streams[last]
			streams[last] = channelRuntimeMetaMergeStream{}
			streams = streams[:last]
			if len(streams) > 0 {
				siftDownChannelRuntimeMetaStreams(streams, 0)
			}
			continue
		}
		top.head = rows[0]
		top.buf = rows
		if top.pooledBuf != nil {
			*top.pooledBuf = rows
		}
		top.idx = 1
		top.cursor = nextCursor
		top.done = done
		if top.nextChunk < 16 {
			top.nextChunk *= 2
		}
		siftDownChannelRuntimeMetaStreams(streams, 0)
	}
	return cursor, len(streams) == 0, u64Slab, nil
}

type channelRuntimeMetaMergeStream struct {
	hashSlot  uint16
	head      metadb.ChannelRuntimeMeta
	buf       []metadb.ChannelRuntimeMeta
	pooledBuf *[]metadb.ChannelRuntimeMeta
	idx       int
	cursor    metadb.ChannelRuntimeMetaCursor
	done      bool
	nextChunk int
}

func siftDownChannelRuntimeMetaStreams(h []channelRuntimeMetaMergeStream, i int) {
	n := len(h)
	for {
		left := 2*i + 1
		if left >= n {
			return
		}
		smallest := left
		if right := left + 1; right < n && channelRuntimeMetaLess(h[right].head, h[left].head) {
			smallest = right
		}
		if !channelRuntimeMetaLess(h[smallest].head, h[i].head) {
			return
		}
		h[i], h[smallest] = h[smallest], h[i]
		i = smallest
	}
}

func channelRuntimeMetaLess(left, right metadb.ChannelRuntimeMeta) bool {
	if len(left.ChannelID) != len(right.ChannelID) {
		return len(left.ChannelID) < len(right.ChannelID)
	}
	if left.ChannelID != right.ChannelID {
		return left.ChannelID < right.ChannelID
	}
	return left.ChannelType < right.ChannelType
}
