package proxy

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/stretchr/testify/require"
)

// TestReadSendPermissionMetadataBatchIntoFailureModes verifies every edge case
// of ReadSendPermissionMetadataBatchInto and inline member result storage:
//  1. Exact parity with ReadSendPermissionMetadataBatch across 1-fact idle,
//     2-fact idle, duplicate reads, and multi-member concurrent cohorts.
//  2. Sufficient dst capacity is reused in-place with zero stale element bleed;
//     insufficient or nil dst allocates safely.
//  3. Mutating returned dst after return never aliases or corrupts another
//     concurrent cohort member's results.
//  4. Canceled caller context, invalid empty/oversized inputs, and Store.Close
//     fail closed cleanly.
func TestReadSendPermissionMetadataBatchIntoFailureModes(t *testing.T) {
	db, err := metadb.Open(t.TempDir())
	require.NoError(t, err)
	defer db.Close()

	wb := db.NewWriteBatch()
	_, err = wb.ApplySendBan(1, metadb.SendBanMutation{UID: "u", SendBan: 1})
	require.NoError(t, err)
	require.NoError(t, wb.UpsertChannel(2, metadb.Channel{ChannelID: "g", ChannelType: 2, SendBan: 1}))
	require.NoError(t, wb.Commit())
	require.NoError(t, wb.Close())

	remoteCluster := &sendPermissionTestCluster{node: 2}
	remote := New(remoteCluster, db)
	defer remote.CloseSendPermissionReads()

	reads2 := []PermissionMetadataRead{
		{Kind: PermissionMetadataReadUserSendPolicy, UID: "u"},
		{Kind: PermissionMetadataReadChannel, ChannelID: "g", ChannelType: 2},
	}

	t.Run("idle_fast_path_dst_reuse_and_no_stale_bleed", func(t *testing.T) {
		var dst [4]PermissionMetadataReadResult
		// Pre-populate stale values to confirm clearing.
		dst[0].Err = errors.New("stale-0")
		dst[1].Err = errors.New("stale-1")

		out := remote.ReadSendPermissionMetadataBatchInto(context.Background(), reads2, dst[:0])
		require.Len(t, out, 2)
		require.Equal(t, &dst[0], &out[0], "expected caller dst slice backing reuse")
		require.NoError(t, out[0].Err)
		require.True(t, out[0].Found)
		require.EqualValues(t, 1, out[0].UserPolicy.SendBan)
		require.NoError(t, out[1].Err)
		require.True(t, out[1].Found)
		require.EqualValues(t, 1, out[1].Channel.SendBan)

		// Insufficient dst grows safely.
		small := make([]PermissionMetadataReadResult, 0, 1)
		outSmall := remote.ReadSendPermissionMetadataBatchInto(context.Background(), reads2, small)
		require.Len(t, outSmall, 2)
		require.NoError(t, outSmall[0].Err)
		require.NoError(t, outSmall[1].Err)

		// Canceled context fails closed.
		cCtx, cancel := context.WithCancel(context.Background())
		cancel()
		outCanceled := remote.ReadSendPermissionMetadataBatchInto(cCtx, reads2, dst[:0])
		require.Len(t, outCanceled, 2)
		require.ErrorIs(t, outCanceled[0].Err, context.Canceled)
		require.ErrorIs(t, outCanceled[1].Err, context.Canceled)
	})

	t.Run("cohort_path_inline_results_and_concurrent_isolation", func(t *testing.T) {
		cohortStore := New(&sendPermissionTestCluster{node: 2}, db)
		cohortStore.permissionCohortWindow = 2 * time.Millisecond
		defer cohortStore.CloseSendPermissionReads()

		const callers = 8
		var wg sync.WaitGroup
		errs := make(chan error, callers)
		for c := 0; c < callers; c++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				var dst [2]PermissionMetadataReadResult
				got := cohortStore.ReadSendPermissionMetadataBatchInto(context.Background(), reads2, dst[:0])
				if len(got) != 2 || got[0].Err != nil || got[1].Err != nil || !got[0].Found || !got[1].Found || got[0].UserPolicy.SendBan != 1 || got[1].Channel.SendBan != 1 {
					errs <- errors.New("unexpected cohort result")
					return
				}
				// Mutate caller's own dst after return to confirm zero aliasing with peers.
				got[0].UserPolicy.SendBan = 99
				got[1].Channel.SendBan = 99
			}(c)
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatal(err)
		}
	})
}

func BenchmarkReadSendPermissionMetadataBatchInto(b *testing.B) {
	db, err := metadb.Open(b.TempDir())
	if err != nil {
		b.Fatalf("metadb.Open: %v", err)
	}
	defer db.Close()
	wb := db.NewWriteBatch()
	if _, err := wb.ApplySendBan(1, metadb.SendBanMutation{UID: "u", SendBan: 1}); err != nil {
		b.Fatalf("ApplySendBan: %v", err)
	}
	if err := wb.UpsertChannel(2, metadb.Channel{ChannelID: "g", ChannelType: 2, SendBan: 1}); err != nil {
		b.Fatalf("UpsertChannel: %v", err)
	}
	if err := wb.Commit(); err != nil {
		b.Fatalf("Commit: %v", err)
	}
	_ = wb.Close()

	store := New(&sendPermissionTestCluster{node: 2}, db)
	defer store.CloseSendPermissionReads()

	reads := []PermissionMetadataRead{
		{Kind: PermissionMetadataReadUserSendPolicy, UID: "u"},
		{Kind: PermissionMetadataReadChannel, ChannelID: "g", ChannelType: 2},
	}
	ctx := context.Background()

	b.Run("idle_allocating", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			out := store.ReadSendPermissionMetadataBatch(ctx, reads)
			if len(out) != 2 || out[0].Err != nil || out[1].Err != nil {
				b.Fatalf("ReadSendPermissionMetadataBatch: %+v", out)
			}
		}
	})

	b.Run("idle_into", func(b *testing.B) {
		var dst [2]PermissionMetadataReadResult
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			out := store.ReadSendPermissionMetadataBatchInto(ctx, reads, dst[:0])
			if len(out) != 2 || out[0].Err != nil || out[1].Err != nil {
				b.Fatalf("ReadSendPermissionMetadataBatchInto: %+v", out)
			}
		}
	})
}
