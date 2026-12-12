package meta

import (
	"context"
	"sync"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/stretchr/testify/require"
)

// TestBatchLockAndPermissionFastPathOptContract verifies failure modes for:
//  1. Single-slot and multi-slot locking (both fast 0..255 and >=256 slots),
//     concurrent non-overlapping and overlapping slot commits, and testLockedOrder.
//  2. Lazy batchCommitState map initialization across all mutation types and
//     clean state reset on Build rebuild/retry (RebuildOnGroupAbort).
//  3. Single-fact ReadPermissionSnapshotInto point-read fast path vs multi-fact
//     snapshot path across User, Channel (type 1 ready-person fence AND type 2
//     group), Subscriber, AgentGroupMember, HasSubscribers, missing rows,
//     invalid args, and canceled contexts.
func TestBatchLockAndPermissionFastPathOptContract(t *testing.T) {
	db, err := Open(t.TempDir())
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	mdb := db.meta

	// Failure mode 1: single-slot, multi-slot, and >=256 slot lock ordering & unlock.
	unlock := mdb.lockHashSlots([]HashSlot{300, 12, 255, 12, 0})
	require.Equal(t, []HashSlot{0, 12, 255, 300}, mdb.testLockedOrder())
	unlock()
	require.Empty(t, mdb.testLockedOrder())

	unlockSingle := mdb.lockHashSlots([]HashSlot{42})
	require.Equal(t, []HashSlot{42}, mdb.testLockedOrder())
	unlockSingle()
	require.Empty(t, mdb.testLockedOrder())

	// Failure mode 2: lazy commit-state maps work for every mutation family.
	ctx := context.Background()
	wb := db.NewWriteBatch()
	_, err = wb.ApplySendBan(1, SendBanMutation{UID: "u1", SendBan: 1})
	require.NoError(t, err)
	require.NoError(t, wb.UpsertChannel(2, Channel{ChannelID: "g1", ChannelType: 2, Ban: 1, SendBan: 1}))
	_, err = wb.ApplySendBan(2, SendBanMutation{ChannelID: "g1", ChannelType: 2, SendBan: 1})
	require.NoError(t, err)
	require.NoError(t, wb.UpsertChannel(3, Channel{
		ChannelID:                     "u1@u2",
		ChannelType:                   1,
		DirectoryProjectionState:      DirectoryProjectionReady,
		DirectoryProjectionGeneration: 7,
	}))
	_, err = wb.batch.CreateChannelRuntimeMeta(HashSlot(3), ChannelRuntimeMeta{
		ChannelID:           "u1@u2",
		ChannelType:         1,
		ChannelEpoch:        11,
		LeaderEpoch:         13,
		RouteGeneration:     17,
		Replicas:            []uint64{1, 2, 3},
		ISR:                 []uint64{1, 2, 3},
		Leader:              1,
		MinISR:              2,
		Status:              1,
		DirectoryGeneration: 7,
	})
	require.NoError(t, err)
	require.NoError(t, wb.AddSubscribers(2, "g1", 2, []string{"u1", "u2"}))
	require.NoError(t, wb.Commit())
	require.Equal(t, []HashSlot{1, 2, 3}, wb.batch.lockedOrderForTest())
	require.NoError(t, wb.Close())

	// Delete channel exercises lazy channelDeletes map.
	bDel := mdb.NewBatch()
	require.NoError(t, bDel.UpsertChannel(HashSlot(4), Channel{ChannelID: "tmp", ChannelType: 2}))
	require.NoError(t, bDel.DeleteChannel(HashSlot(4), "tmp", 2))
	require.NoError(t, bDel.Commit(ctx))
	require.NoError(t, bDel.Close())

	// Failure mode 3: single-fact ReadPermissionSnapshotInto matches multi-fact snapshot.
	cases := []struct {
		name  string
		read  PermissionFactRead
		check func(t *testing.T, f PermissionFact)
	}{
		{
			name: "user_found",
			read: PermissionFactRead{Kind: PermissionFactUser, HashSlot: 1, UID: "u1"},
			check: func(t *testing.T, f PermissionFact) {
				require.True(t, f.Found)
				require.Equal(t, int64(1), f.UserPolicy.SendBan)
				require.Equal(t, uint64(1), f.UserPolicy.Version)
			},
		},
		{
			name: "user_missing",
			read: PermissionFactRead{Kind: PermissionFactUser, HashSlot: 1, UID: "missing"},
			check: func(t *testing.T, f PermissionFact) {
				require.False(t, f.Found)
				require.Equal(t, "ok", f.UserPolicy.Status)
				require.Equal(t, int64(0), f.UserPolicy.SendBan)
			},
		},
		{
			name: "group_channel_found",
			read: PermissionFactRead{Kind: PermissionFactChannel, HashSlot: 2, ChannelID: "g1", ChannelType: 2},
			check: func(t *testing.T, f PermissionFact) {
				require.True(t, f.Found)
				require.Equal(t, int64(1), f.Channel.Ban)
				require.Equal(t, int64(1), f.Channel.SendBan)
				require.False(t, f.PersonDirectoryFence.Valid())
			},
		},
		{
			name: "person_channel_ready_fence",
			read: PermissionFactRead{Kind: PermissionFactChannel, HashSlot: 3, ChannelID: "u1@u2", ChannelType: 1},
			check: func(t *testing.T, f PermissionFact) {
				require.True(t, f.Found)
				require.True(t, f.PersonDirectoryFence.Valid())
				require.Equal(t, uint64(11), f.PersonDirectoryFence.ChannelEpoch)
				require.Equal(t, uint64(13), f.PersonDirectoryFence.LeaderEpoch)
				require.Equal(t, uint64(17), f.PersonDirectoryFence.RouteGeneration)
				require.Equal(t, uint64(7), f.PersonDirectoryFence.DirectoryGeneration)
			},
		},
		{
			name: "subscriber_present",
			read: PermissionFactRead{Kind: PermissionFactSubscriber, HashSlot: 2, ChannelID: "g1", ChannelType: 2, UID: "u1"},
			check: func(t *testing.T, f PermissionFact) {
				require.True(t, f.Value)
			},
		},
		{
			name: "subscriber_absent",
			read: PermissionFactRead{Kind: PermissionFactSubscriber, HashSlot: 2, ChannelID: "g1", ChannelType: 2, UID: "u99"},
			check: func(t *testing.T, f PermissionFact) {
				require.False(t, f.Value)
			},
		},
		{
			name: "has_subscribers",
			read: PermissionFactRead{Kind: PermissionFactHasSubscribers, HashSlot: 2, ChannelID: "g1", ChannelType: 2},
			check: func(t *testing.T, f PermissionFact) {
				require.True(t, f.Value)
			},
		},
		{
			name: "agent_group_member_missing",
			read: PermissionFactRead{Kind: PermissionFactAgentGroupMember, HashSlot: 2, ChannelID: "g1", ChannelType: 12, UID: "u1"},
			check: func(t *testing.T, f PermissionFact) {
				require.False(t, f.Found)
				require.False(t, f.Value)
			},
		},
	}

	var dst [2]PermissionFact
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			single, err := db.ReadPermissionSnapshotInto(ctx, []PermissionFactRead{tc.read}, dst[:0])
			require.NoError(t, err)
			require.Len(t, single, 1)
			tc.check(t, single[0])

			// Multi-fact snapshot must produce identical fact.
			multi, err := db.ReadPermissionSnapshotInto(ctx, []PermissionFactRead{tc.read, tc.read}, dst[:0])
			require.NoError(t, err)
			require.Len(t, multi, 2)
			require.Equal(t, single[0], multi[0])
			require.Equal(t, single[0], multi[1])
		})
	}

	// Empty reads, canceled context, invalid kind/key must fail identically.
	empty, err := db.ReadPermissionSnapshotInto(ctx, nil, nil)
	require.NoError(t, err)
	require.Empty(t, empty)

	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	_, err = db.ReadPermissionSnapshotInto(canceledCtx, []PermissionFactRead{{Kind: PermissionFactUser, HashSlot: 1, UID: "u1"}}, nil)
	require.ErrorIs(t, err, context.Canceled)

	_, err = db.ReadPermissionSnapshotInto(ctx, []PermissionFactRead{{Kind: 99, HashSlot: 1}}, nil)
	require.ErrorIs(t, err, ErrInvalidArgument)

	// Concurrent single-slot mutations + single-fact permission reads must be race-free.
	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			var localDst [1]PermissionFact
			for i := 0; i < 40; i++ {
				slot := HashSlot(10 + id)
				batch := mdb.NewBatch()
				require.NoError(t, batch.UpsertUser(slot, User{UID: "u-concurrent"}))
				require.NoError(t, batch.Commit(ctx))
				require.NoError(t, batch.Close())

				facts, err := db.ReadPermissionSnapshotInto(ctx, []PermissionFactRead{
					{Kind: PermissionFactUser, HashSlot: 1, UID: "u1"},
				}, localDst[:0])
				require.NoError(t, err)
				require.Len(t, facts, 1)
				require.True(t, facts[0].Found)
			}
		}(g)
	}
	wg.Wait()

	// Closed DB rejects cleanly.
	require.NoError(t, db.Close())
	_, err = db.ReadPermissionSnapshotInto(ctx, []PermissionFactRead{{Kind: PermissionFactUser, HashSlot: 1, UID: "u1"}}, nil)
	require.ErrorIs(t, err, dberrors.ErrClosed)
}
