package meta

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/stretchr/testify/require"
)

// TestMetaBatchSlimStructAndPooledCommitStateOptContract enforces the Round 22
// MetaDB.Batch slimming contract:
//  1. reflect.TypeOf(Batch{}).Size() stays <= 640 bytes by housing commitState
//     and inline ensure-op arrays inside pooled metaBatchBufs rather than on
//     every unpooled &Batch{} allocation.
//  2. Warm NewBatch -> EnsurePersonDirectoryTask + EnsureUserChannelMembership
//     -> Commit -> Close persists exact rows, clears all pooled commitState and
//     inline op references before returning metaBatchBufs to the freelist, and
//     keeps post-Close ErrClosed safety intact without touching recycled bufs.
//  3. Unpooled &Batch{db: mdb} (pooledBufs == nil) works cleanly without panic.
func TestMetaBatchSlimStructAndPooledCommitStateOptContract(t *testing.T) {
	openDB := func(t *testing.T) *MetaDB {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "meta")
		db, err := Open(dir)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		return db.MetaDB()
	}

	t.Run("batch_struct_size_budget", func(t *testing.T) {
		got := reflect.TypeOf(Batch{}).Size()
		require.LessOrEqual(t, got, uintptr(640), "Batch struct size must be <= 640 bytes, got %d", got)
	})

	t.Run("warm_commit_close_clears_pooled_state_and_fences_post_close", func(t *testing.T) {
		mdb := openDB(t)
		ctx := context.Background()
		hs := HashSlot(3)

		b := mdb.NewBatch()
		require.NotNil(t, b.pooledBufs)
		require.NotNil(t, b.commitState)
		require.NoError(t, b.EnsurePersonDirectoryTask(hs, PersonDirectoryTask{
			ChannelID:   "u1@u2",
			ChannelType: 1,
			Generation:  1,
			CreatedAt:   1000,
		}))
		require.NoError(t, b.EnsureUserChannelMembership(hs, UserChannelMembership{
			UID:         "u1",
			ChannelID:   "u1@u2",
			ChannelType: 1,
			ActivatedAt: 1000,
		}))
		require.NoError(t, b.UpsertUser(hs, User{UID: "u1", Token: "tok-1"}))
		require.NoError(t, b.Commit(ctx))
		require.NoError(t, b.Close())

		// Post-Close calls must return ErrClosed without panicking or mutating recycled bufs.
		require.ErrorIs(t, b.Commit(ctx), dberrors.ErrClosed)
		require.ErrorIs(t, b.UpsertUser(hs, User{UID: "u2", Token: "tok-2"}), dberrors.ErrClosed)
		require.ErrorIs(t, b.EnsurePersonDirectoryTask(hs, PersonDirectoryTask{ChannelID: "u1@u3", ChannelType: 1}), dberrors.ErrClosed)
		require.ErrorIs(t, b.EnsureUserChannelMembership(hs, UserChannelMembership{UID: "u2", ChannelID: "u1@u3", ChannelType: 1}), dberrors.ErrClosed)
		require.Nil(t, b.commitState, "Close must detach commitState from recycled metaBatchBufs")

		// Verify recycled metaBatchBufs was zeroed before returning to pool.
		bufs := mdb.borrowBatchBufs()
		require.NotNil(t, bufs)
		require.Nil(t, bufs.commitState.db)
		require.Nil(t, bufs.commitState.tableRows)
		require.Nil(t, bufs.commitState.ops)
		require.Zero(t, bufs.inlineEnsurePersonTasks[0].task.ChannelID)
		require.Zero(t, bufs.inlineEnsureMemberships[0].membership.UID)
		mdb.releaseBatchBufs(bufs)

		// Verify persisted rows.
		u, ok, err := mdb.HashSlot(hs).GetUser(ctx, "u1")
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, "tok-1", u.Token)

		m, ok, err := mdb.HashSlot(hs).GetUserChannelMembership(ctx, "u1", "u1@u2", 1)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, int64(1000), m.ActivatedAt)
	})

	t.Run("nil_pooled_bufs_fallback", func(t *testing.T) {
		mdb := openDB(t)
		ctx := context.Background()
		hs := HashSlot(4)

		b := &Batch{db: mdb}
		require.NoError(t, b.EnsurePersonDirectoryTask(hs, PersonDirectoryTask{
			ChannelID:   "a@b",
			ChannelType: 1,
			Generation:  1,
			CreatedAt:   2000,
		}))
		require.NoError(t, b.EnsureUserChannelMembership(hs, UserChannelMembership{
			UID:         "a",
			ChannelID:   "a@b",
			ChannelType: 1,
			ActivatedAt: 2000,
		}))
		require.NoError(t, b.UpsertUser(hs, User{UID: "a", Token: "tok-a"}))
		require.NoError(t, b.Commit(ctx))
		require.NoError(t, b.Close())

		u, ok, err := mdb.HashSlot(hs).GetUser(ctx, "a")
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, "tok-a", u.Token)
	})
}
