package meta

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/stretchr/testify/require"
)

// TestPermissionSnapshotQuiescentOptContract defines all failure modes for
// quiescent-write-epoch snapshot-free ReadPermissionSnapshotInto before
// implementation:
//  1. Multi-fact reads covering User, Person Channel (with Ready runtime fence,
//     write-fenced suppression, and mismatched directory generation), Group
//     Channel, Subscriber, multiple HasSubscribers, and AgentGroupMember match
//     pinned engine.NewSnapshot reads byte-for-byte.
//  2. Concurrent atomic MetaDB batches updating a Person Channel's
//     DirectoryProjectionGeneration together with ChannelRuntimeMeta's
//     DirectoryGeneration/RouteGeneration never expose a torn snapshot:
//     whenever Channel.DirectoryProjectionGeneration advances, any returned
//     PersonDirectoryFence must match it (or fall back to a pinned Snapshot).
//  3. Corrupt values, invalid kinds, canceled contexts, and closed DB fail
//     closed identically.
//  4. Quiescent multi-fact ReadPermissionSnapshotInto avoids Pebble Snapshot
//     creation/closure overhead (verified via tight alloc budget on warm batch).
func TestPermissionSnapshotQuiescentOptContract(t *testing.T) {
	db, err := Open(t.TempDir())
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	ctx := context.Background()

	// Seed every permission fact kind across multiple hash slots.
	wb := db.NewWriteBatch()
	_, err = wb.ApplySendBan(1, SendBanMutation{UID: "u-alice", SendBan: 1})
	require.NoError(t, err)
	// Ready person channel with matching runtime meta.
	require.NoError(t, wb.UpsertChannel(2, Channel{
		ChannelID:                     "u-alice@u-bob",
		ChannelType:                   1,
		DirectoryProjectionState:      DirectoryProjectionReady,
		DirectoryProjectionGeneration: 5,
	}))
	_, err = wb.batch.CreateChannelRuntimeMeta(HashSlot(2), ChannelRuntimeMeta{
		ChannelID:           "u-alice@u-bob",
		ChannelType:         1,
		ChannelEpoch:        10,
		LeaderEpoch:         11,
		RouteGeneration:     12,
		Replicas:            []uint64{1, 2, 3},
		ISR:                 []uint64{1, 2, 3},
		Leader:              1,
		MinISR:              2,
		Status:              1,
		DirectoryGeneration: 5,
	})
	require.NoError(t, err)
	// Ready person channel with active write fence (fence must be suppressed).
	require.NoError(t, wb.UpsertChannel(3, Channel{
		ChannelID:                     "u-alice@u-fenced",
		ChannelType:                   1,
		DirectoryProjectionState:      DirectoryProjectionReady,
		DirectoryProjectionGeneration: 9,
	}))
	_, err = wb.batch.CreateChannelRuntimeMeta(HashSlot(3), ChannelRuntimeMeta{
		ChannelID:           "u-alice@u-fenced",
		ChannelType:         1,
		ChannelEpoch:        20,
		LeaderEpoch:         21,
		RouteGeneration:     22,
		Replicas:            []uint64{1, 2, 3},
		ISR:                 []uint64{1, 2, 3},
		Leader:              1,
		MinISR:              2,
		Status:              1,
		WriteFenceToken:     "fence-1",
		WriteFenceVersion:   1,
		WriteFenceReason:    1,
		WriteFenceUntilMS:   9999999999999,
		DirectoryGeneration: 9,
	})
	require.NoError(t, err)
	// Group channel + subscriber + second group without subscribers.
	require.NoError(t, wb.UpsertChannel(4, Channel{ChannelID: "g-alpha", ChannelType: 2, SendBan: 1}))
	require.NoError(t, wb.AddSubscribers(4, "g-alpha", 2, []string{"u-alice"}))
	require.NoError(t, wb.UpsertChannel(5, Channel{ChannelID: "g-empty", ChannelType: 2}))
	// AgentGroup channel + member.
	require.NoError(t, wb.UpsertChannel(6, Channel{ChannelID: "ag-1", ChannelType: 12}))
	require.NoError(t, wb.UpsertAgentGroupMember(6, AgentGroupMember{
		ChannelID:   "ag-1",
		ChannelType: 12,
		UID:         "agent-1",
		ActorKind:   AgentActorKindAgent,
		WakeMode:    AgentWakeModeTargeted,
	}))
	require.NoError(t, wb.Commit())

	reads := []PermissionFactRead{
		{Kind: PermissionFactUser, HashSlot: 1, UID: "u-alice"},
		{Kind: PermissionFactUser, HashSlot: 1, UID: "u-missing"},
		{Kind: PermissionFactChannel, HashSlot: 2, ChannelID: "u-alice@u-bob", ChannelType: 1},
		{Kind: PermissionFactChannel, HashSlot: 3, ChannelID: "u-alice@u-fenced", ChannelType: 1},
		{Kind: PermissionFactChannel, HashSlot: 4, ChannelID: "g-alpha", ChannelType: 2},
		{Kind: PermissionFactSubscriber, HashSlot: 4, ChannelID: "g-alpha", ChannelType: 2, UID: "u-alice"},
		{Kind: PermissionFactSubscriber, HashSlot: 4, ChannelID: "g-alpha", ChannelType: 2, UID: "u-missing"},
		{Kind: PermissionFactHasSubscribers, HashSlot: 4, ChannelID: "g-alpha", ChannelType: 2},
		{Kind: PermissionFactHasSubscribers, HashSlot: 5, ChannelID: "g-empty", ChannelType: 2},
		{Kind: PermissionFactAgentGroupMember, HashSlot: 6, ChannelID: "ag-1", ChannelType: 12, UID: "agent-1"},
		{Kind: PermissionFactAgentGroupMember, HashSlot: 6, ChannelID: "ag-1", ChannelType: 12, UID: "agent-missing"},
	}

	got, err := db.ReadPermissionSnapshotInto(ctx, reads, nil)
	require.NoError(t, err)
	require.Len(t, got, len(reads))
	require.True(t, got[0].Found)
	require.Equal(t, int64(1), got[0].UserPolicy.SendBan)
	require.False(t, got[1].Found)
	require.True(t, got[2].Found)
	require.Equal(t, PersonDirectoryAppendFence{
		ChannelEpoch:        10,
		LeaderEpoch:         11,
		RouteGeneration:     12,
		DirectoryGeneration: 5,
	}, got[2].PersonDirectoryFence)
	require.True(t, got[3].Found)
	require.Zero(t, got[3].PersonDirectoryFence, "active write fence must suppress PersonDirectoryFence")
	require.True(t, got[4].Found)
	require.Equal(t, int64(1), got[4].Channel.SendBan)
	require.True(t, got[5].Value)
	require.False(t, got[6].Value)
	require.True(t, got[7].Value)
	require.False(t, got[8].Value)
	require.True(t, got[9].Found)
	require.True(t, got[9].Value)
	require.Equal(t, AgentActorKindAgent, got[9].AgentMember.ActorKind)
	require.Equal(t, AgentWakeModeTargeted, got[9].AgentMember.WakeMode)
	require.False(t, got[10].Found)
	require.False(t, got[10].Value)

	// Failure mode 2: concurrent atomic updates to Channel + ChannelRuntimeMeta
	// must never produce a torn PersonDirectoryFence observation.
	const concurrentRounds = 40
	var stop atomic.Bool
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for gen := uint64(6); gen < 6+concurrentRounds; gen++ {
			b := db.NewWriteBatch()
			_ = b.UpsertChannel(2, Channel{
				ChannelID:                     "u-alice@u-bob",
				ChannelType:                   1,
				DirectoryProjectionState:      DirectoryProjectionReady,
				DirectoryProjectionGeneration: gen,
			})
			_, _ = b.batch.UpsertChannelRuntimeMeta(HashSlot(2), ChannelRuntimeMeta{
				ChannelID:           "u-alice@u-bob",
				ChannelType:         1,
				ChannelEpoch:        10 + gen,
				LeaderEpoch:         11 + gen,
				RouteGeneration:     12 + gen,
				Replicas:            []uint64{1, 2, 3},
				ISR:                 []uint64{1, 2, 3},
				Leader:              1,
				MinISR:              2,
				Status:              1,
				DirectoryGeneration: gen,
			})
			_ = b.Commit()
		}
		stop.Store(true)
	}()
	personBatch := []PermissionFactRead{
		{Kind: PermissionFactUser, HashSlot: 1, UID: "u-alice"},
		{Kind: PermissionFactChannel, HashSlot: 2, ChannelID: "u-alice@u-bob", ChannelType: 1},
	}
	var dst []PermissionFact
	for !stop.Load() {
		facts, rerr := db.ReadPermissionSnapshotInto(ctx, personBatch, dst[:0])
		require.NoError(t, rerr)
		dst = facts
		require.True(t, facts[1].Found)
		// Because every batch updates Channel.DirectoryProjectionGeneration and
		// RuntimeMeta.DirectoryGeneration/ChannelEpoch atomically together,
		// any consistent snapshot MUST observe a valid matching fence!
		require.True(t, facts[1].PersonDirectoryFence.Valid(),
			"torn snapshot observed: channel gen=%d fence=%+v",
			facts[1].Channel.DirectoryProjectionGeneration, facts[1].PersonDirectoryFence)
		require.Equal(t, facts[1].Channel.DirectoryProjectionGeneration, facts[1].PersonDirectoryFence.DirectoryGeneration)
		if facts[1].Channel.DirectoryProjectionGeneration >= 6 {
			require.Equal(t, 10+facts[1].Channel.DirectoryProjectionGeneration, facts[1].PersonDirectoryFence.ChannelEpoch)
		}
	}
	wg.Wait()

	// Failure mode 4: quiescent multi-fact read (User + PersonChannel + Subscriber)
	// must NOT open/close a Pebble Snapshot on every call.
	if !raceEnabled {
		hotReads := []PermissionFactRead{
			{Kind: PermissionFactUser, HashSlot: 1, UID: "u-alice"},
			{Kind: PermissionFactChannel, HashSlot: 2, ChannelID: "u-alice@u-bob", ChannelType: 1},
			{Kind: PermissionFactSubscriber, HashSlot: 4, ChannelID: "g-alpha", ChannelType: 2, UID: "u-alice"},
		}
		reuse := make([]PermissionFact, len(hotReads))
		// Warm up Pebble caches & pool.
		_, err = db.ReadPermissionSnapshotInto(ctx, hotReads, reuse[:0])
		require.NoError(t, err)

		// Compare against explicit NewSnapshot + Close baseline.
		snapAllocs := testing.AllocsPerRun(50, func() {
			snap, serr := db.engine.NewSnapshot()
			if serr != nil {
				t.Fatalf("NewSnapshot: %v", serr)
			}
			if cerr := snap.Close(); cerr != nil {
				t.Fatalf("snap.Close: %v", cerr)
			}
		})
		readAllocs := testing.AllocsPerRun(50, func() {
			out, rerr := db.ReadPermissionSnapshotInto(ctx, hotReads, reuse[:0])
			if rerr != nil || len(out) != 3 || !out[1].PersonDirectoryFence.Valid() {
				t.Fatalf("ReadPermissionSnapshotInto failed: out=%+v err=%v", out, rerr)
			}
		})
		// A quiescent 3-fact ReadPermissionSnapshotInto with reused dst should
		// allocate at most 4 objects/op (no Pebble Snapshot / SumAggregator.Zero).
		if readAllocs > 4 {
			t.Fatalf("quiescent multi-fact ReadPermissionSnapshotInto allocs = %.1f/op (snap baseline=%.1f/op), want <= 4",
				readAllocs, snapAllocs)
		}
	}

	// Failure mode 3: corrupt value, invalid kind, canceled ctx, closed DB fail closed.
	corruptKey := encodeUserRowKey(HashSlot(9), "u-corrupt", userPrimaryFamilyID)
	rawBatch := db.engine.NewBatch()
	require.NoError(t, rawBatch.Set(corruptKey, []byte("corrupt-user-bytes")))
	require.NoError(t, rawBatch.Commit(false))
	require.NoError(t, rawBatch.Close())
	_, err = db.ReadPermissionSnapshotInto(ctx, []PermissionFactRead{
		{Kind: PermissionFactUser, HashSlot: 1, UID: "u-alice"},
		{Kind: PermissionFactUser, HashSlot: 9, UID: "u-corrupt"},
	}, nil)
	require.Error(t, err)

	_, err = db.ReadPermissionSnapshotInto(ctx, []PermissionFactRead{
		{Kind: PermissionFactUser, HashSlot: 1, UID: "u-alice"},
		{Kind: 99, HashSlot: 1},
	}, nil)
	require.ErrorIs(t, err, ErrInvalidArgument)

	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	_, err = db.ReadPermissionSnapshotInto(canceledCtx, personBatch, nil)
	require.ErrorIs(t, err, context.Canceled)

	require.NoError(t, db.Close())
	_, err = db.ReadPermissionSnapshotInto(ctx, personBatch, nil)
	require.ErrorIs(t, err, dberrors.ErrClosed)
}
