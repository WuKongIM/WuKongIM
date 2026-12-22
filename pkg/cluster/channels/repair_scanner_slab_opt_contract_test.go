package channels

import (
	"context"
	"errors"
	"fmt"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/control"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/stretchr/testify/require"
)

type slabTrackingRepairScannerSource struct {
	pages          map[uint32][]RepairScannerRuntimeMeta
	backingCalls   int
	legacyCalls    int
	failNext       bool
	reusedBacking  int
	lastBackingCap int
}

func (s *slabTrackingRepairScannerSource) LocalLeaderSlotIDs(context.Context) ([]uint32, error) {
	return []uint32{1}, nil
}

func (s *slabTrackingRepairScannerSource) ControlSnapshot(context.Context) (control.Snapshot, error) {
	return control.Snapshot{
		Nodes: []control.Node{
			{NodeID: 1, Status: control.NodeAlive},
			{NodeID: 2, Status: control.NodeAlive},
			{NodeID: 3, Status: control.NodeAlive},
		},
	}, nil
}

func (s *slabTrackingRepairScannerSource) ListRepairScannerRuntimeMetaPage(context.Context, uint32, metadb.ChannelRuntimeMetaCursor, int) ([]RepairScannerRuntimeMeta, metadb.ChannelRuntimeMetaCursor, bool, error) {
	s.legacyCalls++
	return nil, metadb.ChannelRuntimeMetaCursor{}, true, nil
}

func (s *slabTrackingRepairScannerSource) ListRepairScannerRuntimeMetaPageWithBackingInto(
	_ context.Context,
	slotID uint32,
	_ metadb.ChannelRuntimeMetaCursor,
	limit int,
	dst []RepairScannerRuntimeMeta,
	u64Dst []uint64,
) ([]RepairScannerRuntimeMeta, metadb.ChannelRuntimeMetaCursor, bool, []uint64, error) {
	s.backingCalls++
	if s.failNext {
		s.failNext = false
		return nil, metadb.ChannelRuntimeMetaCursor{}, false, u64Dst, errors.New("injected scan failure")
	}
	if cap(u64Dst) > 0 {
		s.reusedBacking++
	}
	rows := s.pages[slotID]
	if len(rows) > limit {
		rows = rows[:limit]
	}
	out := dst[:0]
	slab := u64Dst[:0]
	for _, r := range rows {
		rStart := len(slab)
		slab = append(slab, r.Meta.Replicas...)
		rEnd := len(slab)
		iStart := len(slab)
		slab = append(slab, r.Meta.ISR...)
		iEnd := len(slab)
		copied := r
		copied.Meta.Replicas = slab[rStart:rEnd:rEnd]
		copied.Meta.ISR = slab[iStart:iEnd:iEnd]
		out = append(out, copied)
	}
	s.lastBackingCap = cap(slab)
	var next metadb.ChannelRuntimeMetaCursor
	if len(out) > 0 {
		last := out[len(out)-1].Meta
		next = metadb.ChannelRuntimeMetaCursor{ChannelID: last.ChannelID, ChannelType: last.ChannelType}
	}
	return out, next, true, slab, nil
}

func (s *slabTrackingRepairScannerSource) ActiveChannelMigrationInHashSlot(context.Context, uint16, ch.ChannelID) (bool, error) {
	return false, nil
}

func (s *slabTrackingRepairScannerSource) ProbeChannel(context.Context, uint64, string, uint8) (ch.RuntimeProbeChannel, error) {
	return ch.RuntimeProbeChannel{}, nil
}

type noopRepairScannerStore struct{}

func (noopRepairScannerStore) CreateLeaderFailover(context.Context, CreateLeaderFailoverRequest) (metadb.ChannelMigrationTask, error) {
	return metadb.ChannelMigrationTask{}, nil
}

func (noopRepairScannerStore) CreateReplicaReplace(context.Context, CreateReplicaReplaceRequest) (metadb.ChannelMigrationTask, error) {
	return metadb.ChannelMigrationTask{}, nil
}

// TestRepairScannerSlabOptContract defines all failure modes for Target 2b:
//  1. RepairScanner prefers ListRepairScannerRuntimeMetaPageWithBackingInto when
//     available and reuses u64Scratch across consecutive RunOnce ticks.
//  2. u64Scratch is cleared to len 0 after each page and on error returns.
//  3. Oversized u64Scratch (> 4096 uint64s) is dropped on page completion so
//     one large spike never pins memory indefinitely.
func TestRepairScannerSlabOptContract(t *testing.T) {
	rows := make([]RepairScannerRuntimeMeta, 16)
	for i := range rows {
		rows[i] = RepairScannerRuntimeMeta{
			HashSlot: 1,
			Meta: metadb.ChannelRuntimeMeta{
				ChannelID:   fmt.Sprintf("ch-%02d", i),
				ChannelType: 2,
				Leader:      1,
				Replicas:    []uint64{1, 2, 3},
				ISR:         []uint64{1, 2, 3},
				MinISR:      2,
				Status:      uint8(ch.StatusActive),
			},
		}
	}
	src := &slabTrackingRepairScannerSource{pages: map[uint32][]RepairScannerRuntimeMeta{1: rows}}
	scanner := NewRepairScanner(RepairScannerConfig{Enabled: true, PageLimit: 100, MaxPagesPerTick: 1, MaxTasksPerTick: 1}, src, noopRepairScannerStore{})

	res1, err := scanner.RunOnce(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, res1.PagesScanned)
	require.Equal(t, 1, src.backingCalls)
	require.Equal(t, 0, src.legacyCalls)
	require.Len(t, scanner.u64Scratch, 0, "u64Scratch must reset to len 0 after page")
	require.Greater(t, cap(scanner.u64Scratch), 0, "u64Scratch must retain bounded capacity")

	// Second tick must reuse u64Scratch.
	res2, err := scanner.RunOnce(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, res2.PagesScanned)
	require.Equal(t, 2, src.backingCalls)
	require.Equal(t, 1, src.reusedBacking, "second RunOnce must pass non-zero-cap u64Scratch")

	// Error path must clear pageScratch and u64Scratch cleanly.
	src.failNext = true
	_, err = scanner.RunOnce(context.Background())
	require.Error(t, err)
	require.Len(t, scanner.u64Scratch, 0)

	// Oversized u64Scratch (> 4096) must be dropped after page completion.
	scanner.u64Scratch = make([]uint64, 0, 8192)
	_, err = scanner.RunOnce(context.Background())
	require.NoError(t, err)
	require.Nil(t, scanner.u64Scratch, "oversized u64Scratch > 4096 must be dropped")
}
