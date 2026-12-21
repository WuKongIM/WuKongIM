package cluster

import (
	"context"
	"fmt"
	"sort"
	"sync/atomic"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/channels"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/control"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/raftlog"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/stretchr/testify/require"
)

type spyRepairScannerSource struct {
	node          *Node
	intoCalls     atomic.Int32
	legacyCalls   atomic.Int32
	snapshot      control.Snapshot
	leaderSlotIDs []uint32
}

func (s *spyRepairScannerSource) ControlSnapshot(context.Context) (control.Snapshot, error) {
	return s.snapshot, nil
}
func (s *spyRepairScannerSource) LocalLeaderSlotIDs(context.Context) ([]uint32, error) {
	return append([]uint32(nil), s.leaderSlotIDs...), nil
}
func (s *spyRepairScannerSource) ListRepairScannerRuntimeMetaPage(ctx context.Context, slotID uint32, after metadb.ChannelRuntimeMetaCursor, limit int) ([]channels.RepairScannerRuntimeMeta, metadb.ChannelRuntimeMetaCursor, bool, error) {
	s.legacyCalls.Add(1)
	return s.node.ListRepairScannerRuntimeMetaPage(ctx, slotID, after, limit)
}
func (s *spyRepairScannerSource) ListRepairScannerRuntimeMetaPageInto(ctx context.Context, slotID uint32, after metadb.ChannelRuntimeMetaCursor, limit int, dst []channels.RepairScannerRuntimeMeta) ([]channels.RepairScannerRuntimeMeta, metadb.ChannelRuntimeMetaCursor, bool, error) {
	s.intoCalls.Add(1)
	return s.node.ListRepairScannerRuntimeMetaPageInto(ctx, slotID, after, limit, dst)
}
func (s *spyRepairScannerSource) ActiveChannelMigrationInHashSlot(context.Context, uint16, ch.ChannelID) (bool, error) {
	return false, nil
}
func (s *spyRepairScannerSource) ProbeChannel(context.Context, uint64, string, uint8) (ch.RuntimeProbeChannel, error) {
	return ch.RuntimeProbeChannel{}, nil
}

type noopRepairScannerStore struct{}

func (noopRepairScannerStore) CreateLeaderFailover(context.Context, channels.CreateLeaderFailoverRequest) (metadb.ChannelMigrationTask, error) {
	return metadb.ChannelMigrationTask{}, nil
}
func (noopRepairScannerStore) CreateReplicaReplace(context.Context, channels.CreateReplicaReplaceRequest) (metadb.ChannelMigrationTask, error) {
	return metadb.ChannelMigrationTask{}, nil
}

// TestScanAndLeaderSlotsIntoOptContract defines all failure modes for:
//  1. Node.ListRepairScannerRuntimeMetaPageInto matches ListRepairScannerRuntimeMetaPage
//     row-for-row across 16 hash slots, reuses dst across pages, clears stale tail
//     elements, and pools k-way merge stream chunk slices.
//  2. channels.RepairScanner.RunOnce prefers ListRepairScannerRuntimeMetaPageInto
//     when supported, reusing its internal pageScratch without leaking stale rows.
//  3. Node.LocalLeaderHashSlotsInto matches LocalLeaderHashSlots exactly and runs
//     at 0 allocs/op in steady state when reusing dst.
func TestScanAndLeaderSlotsIntoOptContract(t *testing.T) {
	ctx := context.Background()

	t.Run("repair_scanner_page_into_and_merge_pool", func(t *testing.T) {
		db, err := metadb.Open(t.TempDir())
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		var expected []metadb.ChannelRuntimeMeta
		wb := db.NewWriteBatch()
		for hs := uint16(0); hs < 16; hs++ {
			if hs == 0 || hs == 15 {
				continue
			}
			count := 6
			if hs == 3 {
				count = 30
			}
			for i := 0; i < count; i++ {
				id := fmt.Sprintf("scan-into-%04d-hs%02d", i*13+int(hs), hs)
				m := metadb.ChannelRuntimeMeta{
					ChannelID:       id,
					ChannelType:     1,
					ChannelEpoch:    1,
					LeaderEpoch:     1,
					RouteGeneration: 1,
					Replicas:        []uint64{1, 2, 3},
					ISR:             []uint64{1, 2, 3},
					Leader:          1,
					MinISR:          2,
					Status:          1,
				}
				require.NoError(t, wb.UpsertChannelRuntimeMeta(hs, m))
				expected = append(expected, m)
			}
		}
		require.NoError(t, wb.Commit())
		sort.Slice(expected, func(i, j int) bool {
			return channelRuntimeMetaLess(expected[i], expected[j])
		})

		node := &Node{
			defaultSlotMetaDB: db,
			controlSnapshot: control.Snapshot{
				HashSlots: control.HashSlotTable{
					Ranges: []control.HashSlotRange{{From: 0, To: 15, SlotID: 1}},
				},
			},
		}
		node.started.Store(true)

		// Verify parity and dst reuse + stale tail clearing.
		dst := make([]channels.RepairScannerRuntimeMeta, 16)
		dst[15].Meta.ChannelID = "stale-tail-must-clear"
		var got []metadb.ChannelRuntimeMeta
		var cur metadb.ChannelRuntimeMetaCursor
		for {
			page, next, done, perr := node.ListRepairScannerRuntimeMetaPageInto(ctx, 1, cur, 12, dst)
			require.NoError(t, perr)
			if len(page) < len(dst) {
				for tail := len(page); tail < len(dst); tail++ {
					require.Empty(t, dst[tail].Meta.ChannelID, "stale tail element %d must be cleared", tail)
				}
			}
			dst = page
			for _, item := range page {
				got = append(got, item.Meta)
			}
			cur = next
			if done {
				break
			}
		}
		require.Len(t, got, len(expected))
		for i := range expected {
			require.Equal(t, expected[i].ChannelID, got[i].ChannelID)
			require.Equal(t, expected[i].ChannelType, got[i].ChannelType)
		}

		// Verify RepairScanner.RunOnce calls ListRepairScannerRuntimeMetaPageInto.
		spy := &spyRepairScannerSource{
			node:          node,
			leaderSlotIDs: []uint32{1},
			snapshot: control.Snapshot{
				Nodes: []control.Node{
					{NodeID: 1, Status: control.NodeAlive, Health: control.NodeHealth{Status: control.NodeAlive, Freshness: control.NodeHealthFresh, RuntimeReady: true}},
					{NodeID: 2, Status: control.NodeAlive, Health: control.NodeHealth{Status: control.NodeAlive, Freshness: control.NodeHealthFresh, RuntimeReady: true}},
					{NodeID: 3, Status: control.NodeAlive, Health: control.NodeHealth{Status: control.NodeAlive, Freshness: control.NodeHealthFresh, RuntimeReady: true}},
				},
			},
		}
		scanner := channels.NewRepairScanner(channels.RepairScannerConfig{
			Enabled:         true,
			PageLimit:       16,
			MaxPagesPerTick: 4,
			MaxTasksPerTick: 4,
		}, spy, noopRepairScannerStore{})
		res, err := scanner.RunOnce(ctx)
		require.NoError(t, err)
		require.Equal(t, 4, res.PagesScanned)
		require.Equal(t, int32(4), spy.intoCalls.Load(), "RepairScanner must use ListRepairScannerRuntimeMetaPageInto")
		require.Equal(t, int32(0), spy.legacyCalls.Load(), "RepairScanner must not call legacy ListRepairScannerRuntimeMetaPage")
	})

	t.Run("local_leader_hash_slots_into_zero_alloc", func(t *testing.T) {
		db, err := raftlog.Open(t.TempDir(), raftlog.Options{})
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		rt, err := multiraft.New(multiraft.Options{
			NodeID:       1,
			TickInterval: time.Hour,
			Workers:      1,
			Transport:    noopSlotTransport{},
			Raft: multiraft.RaftOptions{
				ElectionTick:  defaultSlotElectionTick,
				HeartbeatTick: defaultSlotHeartbeatTick,
			},
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = rt.Close() })
		for _, id := range []multiraft.SlotID{1, 2, 3} {
			require.NoError(t, rt.OpenSlot(ctx, multiraft.SlotOptions{
				ID:           id,
				Storage:      db.ForSlot(uint64(id)),
				StateMachine: noopSlotStateMachine{},
			}))
		}

		n := &Node{
			controlSnapshot: control.Snapshot{
				Revision: 10,
				HashSlots: control.HashSlotTable{
					Count: 256,
					Ranges: []control.HashSlotRange{
						{From: 0, To: 85, SlotID: 1},
						{From: 86, To: 170, SlotID: 2},
						{From: 171, To: 255, SlotID: 3},
					},
				},
			},
			defaultSlotRuntime:  rt,
			defaultSlotProposer: staticLeaderProposer{leaders: map[uint32]bool{1: true, 3: true}},
		}
		n.started.Store(true)

		want, err := n.LocalLeaderHashSlots(ctx)
		require.NoError(t, err)

		dst := make([]metadb.HashSlot, 0, 256)
		got, err := n.LocalLeaderHashSlotsInto(ctx, dst)
		require.NoError(t, err)
		require.Equal(t, want, got)

		allocs := testing.AllocsPerRun(100, func() {
			var serr error
			dst, serr = n.LocalLeaderHashSlotsInto(ctx, dst[:0])
			if serr != nil || len(dst) != len(want) {
				t.Fatalf("LocalLeaderHashSlotsInto = (%d, %v)", len(dst), serr)
			}
		})
		require.Zero(t, allocs, "steady-state LocalLeaderHashSlotsInto must allocate 0")
	})
}
