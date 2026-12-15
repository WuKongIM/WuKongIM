package channels

import (
	"slices"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

func cloneMeta(meta ch.Meta) ch.Meta {
	nr, ni := len(meta.Replicas), len(meta.ISR)
	if nr == 0 && ni == 0 {
		meta.Replicas = nil
		meta.ISR = nil
		return meta
	}
	buf := make([]ch.NodeID, nr+ni)
	if nr > 0 {
		copy(buf[:nr], meta.Replicas)
		meta.Replicas = buf[:nr:nr]
	} else {
		meta.Replicas = nil
	}
	if ni > 0 {
		copy(buf[nr:], meta.ISR)
		meta.ISR = buf[nr : nr+ni : nr+ni]
	} else {
		meta.ISR = nil
	}
	return meta
}

// ProjectRuntimeMeta converts Slot-owned runtime metadata into the Channel runtime view.
func ProjectRuntimeMeta(meta metadb.ChannelRuntimeMeta) ch.Meta {
	routeGeneration := meta.RouteGeneration
	if routeGeneration == 0 {
		routeGeneration = max(meta.ChannelEpoch, meta.LeaderEpoch, meta.WriteFenceVersion, 1)
	}
	replicas, isr := projectNormalizedNodeIDPair(meta.Replicas, meta.ISR)
	id := ch.ChannelID{ID: meta.ChannelID, Type: uint8(meta.ChannelType)}
	var leaseUntil time.Time
	if meta.LeaseUntilMS > 0 {
		leaseUntil = time.UnixMilli(meta.LeaseUntilMS).UTC()
	}
	var writeFence ch.WriteFence
	if meta.WriteFenceToken != "" || meta.WriteFenceVersion != 0 || meta.WriteFenceReason != 0 || meta.WriteFenceUntilMS != 0 {
		writeFence = ch.WriteFence{
			Token:   meta.WriteFenceToken,
			Version: meta.WriteFenceVersion,
			Reason:  ch.WriteFenceReason(meta.WriteFenceReason),
		}
		if meta.WriteFenceUntilMS > 0 {
			writeFence.Until = time.UnixMilli(meta.WriteFenceUntilMS).UTC()
		}
	}
	return ch.Meta{
		Key:                 ch.ChannelKeyForID(id),
		ID:                  id,
		Epoch:               meta.ChannelEpoch,
		LeaderEpoch:         meta.LeaderEpoch,
		RouteGeneration:     routeGeneration,
		Leader:              ch.NodeID(meta.Leader),
		Replicas:            replicas,
		ISR:                 isr,
		MinISR:              int(meta.MinISR),
		LeaseUntil:          leaseUntil,
		RetentionThroughSeq: meta.RetentionThroughSeq,
		WriteFence:          writeFence,
		Status:              ch.Status(meta.Status),
	}
}

func projectRuntimeMeta(meta metadb.ChannelRuntimeMeta) ch.Meta {
	return ProjectRuntimeMeta(meta)
}

// cachedMetaMatchesRuntimeMeta reports whether an immutable cached ch.Meta is
// field-for-field identical to ProjectRuntimeMeta(meta), allowing hot prepared
// appends to reuse cached ChannelKey and Replicas/ISR slices after a fresh Slot
// barrier read without allocating.
func cachedMetaMatchesRuntimeMeta(cached ch.Meta, meta metadb.ChannelRuntimeMeta) bool {
	if cached.Key == "" || cached.ID.ID != meta.ChannelID || int64(cached.ID.Type) != meta.ChannelType {
		return false
	}
	routeGeneration := meta.RouteGeneration
	if routeGeneration == 0 {
		routeGeneration = max(meta.ChannelEpoch, meta.LeaderEpoch, meta.WriteFenceVersion, 1)
	}
	if cached.Epoch != meta.ChannelEpoch ||
		cached.LeaderEpoch != meta.LeaderEpoch ||
		cached.RouteGeneration != routeGeneration ||
		cached.Leader != ch.NodeID(meta.Leader) ||
		cached.MinISR != int(meta.MinISR) ||
		cached.RetentionThroughSeq != meta.RetentionThroughSeq ||
		cached.Status != ch.Status(meta.Status) {
		return false
	}
	var leaseUntil time.Time
	if meta.LeaseUntilMS > 0 {
		leaseUntil = time.UnixMilli(meta.LeaseUntilMS).UTC()
	}
	if !cached.LeaseUntil.Equal(leaseUntil) {
		return false
	}
	var writeFence ch.WriteFence
	if meta.WriteFenceToken != "" || meta.WriteFenceVersion != 0 || meta.WriteFenceReason != 0 || meta.WriteFenceUntilMS != 0 {
		writeFence = ch.WriteFence{
			Token:   meta.WriteFenceToken,
			Version: meta.WriteFenceVersion,
			Reason:  ch.WriteFenceReason(meta.WriteFenceReason),
		}
		if meta.WriteFenceUntilMS > 0 {
			writeFence.Until = time.UnixMilli(meta.WriteFenceUntilMS).UTC()
		}
	}
	if cached.WriteFence.Token != writeFence.Token ||
		cached.WriteFence.Version != writeFence.Version ||
		cached.WriteFence.Reason != writeFence.Reason ||
		!cached.WriteFence.Until.Equal(writeFence.Until) {
		return false
	}
	return rawNodeIDsMatchCanonical(meta.Replicas, cached.Replicas) &&
		rawNodeIDsMatchCanonical(meta.ISR, cached.ISR)
}

func rawNodeIDsMatchCanonical(raw []uint64, canonical []ch.NodeID) bool {
	if len(raw) != len(canonical) {
		return false
	}
	for i, id := range raw {
		if ch.NodeID(id) != canonical[i] {
			return false
		}
	}
	return true
}

// ProjectPersistedReadMeta projects only the scalar routing and retention
// fields required by persisted read paths, avoiding ChannelKey string and
// Replicas/ISR slice allocations when roster membership is not consumed.
func ProjectPersistedReadMeta(meta metadb.ChannelRuntimeMeta) ch.Meta {
	routeGeneration := meta.RouteGeneration
	if routeGeneration == 0 {
		routeGeneration = max(meta.ChannelEpoch, meta.LeaderEpoch, meta.WriteFenceVersion, 1)
	}
	id := ch.ChannelID{ID: meta.ChannelID, Type: uint8(meta.ChannelType)}
	var leaseUntil time.Time
	if meta.LeaseUntilMS > 0 {
		leaseUntil = time.UnixMilli(meta.LeaseUntilMS).UTC()
	}
	var writeFence ch.WriteFence
	if meta.WriteFenceToken != "" || meta.WriteFenceVersion != 0 || meta.WriteFenceReason != 0 || meta.WriteFenceUntilMS != 0 {
		writeFence = ch.WriteFence{
			Token:   meta.WriteFenceToken,
			Version: meta.WriteFenceVersion,
			Reason:  ch.WriteFenceReason(meta.WriteFenceReason),
		}
		if meta.WriteFenceUntilMS > 0 {
			writeFence.Until = time.UnixMilli(meta.WriteFenceUntilMS).UTC()
		}
	}
	return ch.Meta{
		ID:                  id,
		Epoch:               meta.ChannelEpoch,
		LeaderEpoch:         meta.LeaderEpoch,
		RouteGeneration:     routeGeneration,
		Leader:              ch.NodeID(meta.Leader),
		MinISR:              int(meta.MinISR),
		LeaseUntil:          leaseUntil,
		RetentionThroughSeq: meta.RetentionThroughSeq,
		WriteFence:          writeFence,
		Status:              ch.Status(meta.Status),
	}
}

// projectNormalizedNodeIDPair projects and canonicalizes Replicas and ISR into
// one packed backing slice with full-slice capacity bounds so callers cannot
// mutate or append across slices while avoiding intermediate []uint64 clones.
func projectNormalizedNodeIDPair(replicas, isr []uint64) ([]ch.NodeID, []ch.NodeID) {
	nr, ni := len(replicas), len(isr)
	if nr == 0 && ni == 0 {
		return nil, nil
	}
	buf := make([]ch.NodeID, nr+ni)
	var outR, outI []ch.NodeID
	if nr > 0 {
		dst := buf[:nr:nr]
		sorted := true
		for i, id := range replicas {
			dst[i] = ch.NodeID(id)
			if i > 0 && id <= replicas[i-1] {
				sorted = false
			}
		}
		if !sorted {
			slices.Sort(dst)
			dst = slices.Compact(dst)
			dst = dst[:len(dst):len(dst)]
		}
		outR = dst
	}
	if ni > 0 {
		dst := buf[nr : nr+ni : nr+ni]
		sorted := true
		for i, id := range isr {
			dst[i] = ch.NodeID(id)
			if i > 0 && id <= isr[i-1] {
				sorted = false
			}
		}
		if !sorted {
			slices.Sort(dst)
			dst = slices.Compact(dst)
			dst = dst[:len(dst):len(dst)]
		}
		outI = dst
	}
	return outR, outI
}

func projectNodeIDs(ids []uint64) []ch.NodeID {
	out := make([]ch.NodeID, 0, len(ids))
	for _, id := range ids {
		out = append(out, ch.NodeID(id))
	}
	return out
}

func projectUint64NodeIDs(ids []ch.NodeID) []uint64 {
	out := make([]uint64, 0, len(ids))
	for _, id := range ids {
		out = append(out, uint64(id))
	}
	return out
}
