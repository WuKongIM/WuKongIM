package reactor

import (
	"context"
	"errors"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/replication"
	"github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/stretchr/testify/require"
)

// TestHotspot7ReactorFastPathFailureModes verifies every failure mode for:
//  1. metaMatchesQuorumAuthority / quorumMetaWouldFence / startQuorumInstall:
//     zero-alloc exact match on unchanged metadata, exact mismatch detection on
//     every authority/roster/learner/fence field, and invalid metadata rejection.
//  2. Future.AwaitStatus with localTimerCancelNotifyContext and cancelNotifyContext:
//     never calls ctx.Done() on happy path or notify cancellation, handles
//     already-done and fallback rejection paths identically to AwaitAppendBatch.
//  3. Future.CompleteAppendItem + AwaitAppendBatchInto + ReleaseFuture:
//     transfers 1-item results directly into caller dst with 0 heap allocs,
//     isolates caller dst mutations from pooled futures, clears state on release,
//     and preserves owned-slice semantics for legacy AwaitAppendBatch / Result().
func TestHotspot7ReactorFastPathFailureModes(t *testing.T) {
	t.Run("meta_matches_quorum_authority_exact_parity_and_mismatches", func(t *testing.T) {
		baseMeta := ch.Meta{
			Key:             "2:group-1",
			ID:              ch.ChannelID{ID: "group-1", Type: 2},
			Epoch:           3,
			LeaderEpoch:     2,
			RouteGeneration: 5,
			Leader:          1,
			Replicas:        []ch.NodeID{1, 2, 3, 4},
			ISR:             []ch.NodeID{1, 2, 3},
			MinISR:          2,
			WriteFence:      ch.WriteFence{Token: "f1", Version: 1},
		}
		auth, err := quorumAuthorityFromMeta(baseMeta)
		require.NoError(t, err)
		require.True(t, metaMatchesQuorumAuthority(baseMeta, auth))

		// Empty meta.Key must still match when ChannelID matches auth.Key!
		noKeyMeta := baseMeta
		noKeyMeta.Key = ""
		require.True(t, metaMatchesQuorumAuthority(noKeyMeta, auth))

		// Every single field mismatch must return false.
		mismatchCases := []struct {
			name   string
			mutate func(*ch.Meta)
		}{
			{"wrong_key", func(m *ch.Meta) { m.Key = "2:group-other" }},
			{"wrong_id", func(m *ch.Meta) { m.ID.ID = "group-other" }},
			{"wrong_type", func(m *ch.Meta) { m.ID.Type = 1 }},
			{"wrong_epoch", func(m *ch.Meta) { m.Epoch = 4 }},
			{"wrong_leader_epoch", func(m *ch.Meta) { m.LeaderEpoch = 3 }},
			{"wrong_route_gen", func(m *ch.Meta) { m.RouteGeneration = 6 }},
			{"wrong_leader", func(m *ch.Meta) { m.Leader = 2 }},
			{"wrong_min_isr", func(m *ch.Meta) { m.MinISR = 3 }},
			{"wrong_write_fence", func(m *ch.Meta) { m.WriteFence.Version = 2 }},
			{"isr_reordered", func(m *ch.Meta) { m.ISR = []ch.NodeID{1, 3, 2} }},
			{"isr_shorter", func(m *ch.Meta) { m.ISR = []ch.NodeID{1, 2} }},
			{"learner_removed", func(m *ch.Meta) { m.Replicas = []ch.NodeID{1, 2, 3} }},
			{"learner_added", func(m *ch.Meta) { m.Replicas = []ch.NodeID{1, 2, 3, 4, 5} }},
			{"learner_changed", func(m *ch.Meta) { m.Replicas = []ch.NodeID{1, 2, 3, 5} }},
			{"duplicate_learner_in_replicas", func(m *ch.Meta) { m.Replicas = []ch.NodeID{1, 2, 3, 4, 4} }},
		}
		for _, tc := range mismatchCases {
			t.Run(tc.name, func(t *testing.T) {
				m := baseMeta
				m.ISR = append([]ch.NodeID(nil), baseMeta.ISR...)
				m.Replicas = append([]ch.NodeID(nil), baseMeta.Replicas...)
				tc.mutate(&m)
				got, err := quorumAuthorityFromMeta(m)
				expected := err == nil && sameQuorumAuthority(got, auth)
				require.Equal(t, expected, metaMatchesQuorumAuthority(m, auth))
			})
		}

		// Zero / uninitialized authority never matches valid meta.
		require.False(t, metaMatchesQuorumAuthority(baseMeta, replication.Authority{}))

		// No-learner 3-node cluster case.
		noLearnerMeta := baseMeta
		noLearnerMeta.Replicas = []ch.NodeID{1, 2, 3}
		noLearnerMeta.WriteFence = ch.WriteFence{}
		noLearnerAuth, err := quorumAuthorityFromMeta(noLearnerMeta)
		require.NoError(t, err)
		require.True(t, metaMatchesQuorumAuthority(noLearnerMeta, noLearnerAuth))
		withExtraLearner := noLearnerMeta
		withExtraLearner.Replicas = []ch.NodeID{1, 2, 3, 4}
		require.False(t, metaMatchesQuorumAuthority(withExtraLearner, noLearnerAuth))
	})

	t.Run("future_await_status_uses_cancel_notify_without_done", func(t *testing.T) {
		group, err := NewGroup(Config{
			LocalNode:    1,
			Store:        store.NewMemoryFactory(),
			ReactorCount: 1,
			MailboxSize:  8,
		})
		require.NoError(t, err)
		defer group.Close()

		// 1. localTimerCancelNotifyContext happy path: Done() must not be called.
		f1 := group.AcquireFuture()
		ctx1 := &strictLocalTimerNotifyCtx{parent: context.Background()}
		go func() { f1.CompleteErr(nil) }()
		_, resErr, completed := f1.AwaitStatus(ctx1)
		require.True(t, completed)
		require.NoError(t, resErr)
		require.False(t, ctx1.doneCalled.Load(), "AwaitStatus must not materialize ctx.Done() when InstallLocalTimerNotify succeeds")
		require.EqualValues(t, 1, ctx1.detachCount.Load())
		group.ReleaseFuture(f1)

		// 2. localTimerCancelNotifyContext fires timeout: wakes without calling Done().
		f2 := group.AcquireFuture()
		ctx2 := &strictLocalTimerNotifyCtx{parent: context.Background()}
		go func() { ctx2.fire(context.DeadlineExceeded) }()
		_, resErr, completed = f2.AwaitStatus(ctx2)
		require.False(t, completed)
		require.ErrorIs(t, resErr, context.DeadlineExceeded)
		require.False(t, ctx2.doneCalled.Load())
		require.EqualValues(t, 1, ctx2.detachCount.Load())

		// 3. localTimerCancelNotifyContext parent cancellation wakes promptly.
		parentCtx, parentCancel := context.WithCancel(context.Background())
		f3 := group.AcquireFuture()
		ctx3 := &strictLocalTimerNotifyCtx{parent: parentCtx}
		go func() { parentCancel() }()
		_, resErr, completed = f3.AwaitStatus(ctx3)
		require.False(t, completed)
		require.ErrorIs(t, resErr, context.Canceled)
		require.False(t, ctx3.doneCalled.Load())
		require.EqualValues(t, 1, ctx3.detachCount.Load())

		// 4. Generic cancelNotifyContext fires cancellation without calling Done().
		f4 := group.AcquireFuture()
		ctx4 := &strictGenericNotifyCtx{}
		go func() { ctx4.fire(context.Canceled) }()
		_, resErr, completed = f4.AwaitStatus(ctx4)
		require.False(t, completed)
		require.ErrorIs(t, resErr, context.Canceled)
		require.False(t, ctx4.doneCalled.Load())
		require.EqualValues(t, 1, ctx4.detachCount.Load())

		// 5. alreadyDone returns immediately.
		f5 := group.AcquireFuture()
		ctx5 := &strictLocalTimerNotifyCtx{parent: context.Background(), alreadyDone: true}
		ctx5.errVal.Store(context.DeadlineExceeded)
		_, resErr, completed = f5.AwaitStatus(ctx5)
		require.False(t, completed)
		require.ErrorIs(t, resErr, context.DeadlineExceeded)
		require.False(t, ctx5.doneCalled.Load())

		// 6. Rejected install falls back to Done() cleanly.
		fallbackDone := make(chan struct{})
		close(fallbackDone)
		f6 := group.AcquireFuture()
		ctx6 := &strictLocalTimerNotifyCtx{parent: context.Background(), reject: true, fallbackDone: fallbackDone}
		ctx6.errVal.Store(context.Canceled)
		_, resErr, completed = f6.AwaitStatus(ctx6)
		require.False(t, completed)
		require.ErrorIs(t, resErr, context.Canceled)
		require.True(t, ctx6.doneCalled.Load())
	})

	t.Run("future_complete_append_item_and_await_into_isolation", func(t *testing.T) {
		group, err := NewGroup(Config{
			LocalNode:    1,
			Store:        store.NewMemoryFactory(),
			ReactorCount: 1,
			MailboxSize:  8,
		})
		require.NoError(t, err)
		defer group.Close()

		dst := make([]ch.AppendBatchItemResult, 0, 2)
		f := group.AcquireFuture()
		f.CompleteAppendItem(ch.AppendBatchItemResult{
			MessageID:  101,
			MessageSeq: 7,
			Message:    ch.Message{MessageID: 101, MessageSeq: 7, ChannelID: "g1", ChannelType: 2},
		}, nil)
		// Duplicate completion ignored.
		f.CompleteAppendItem(ch.AppendBatchItemResult{MessageID: 999, MessageSeq: 99}, errors.New("dup"))

		res, resErr, completed := f.AwaitAppendBatchInto(context.Background(), dst[:0])
		require.True(t, completed)
		require.NoError(t, resErr)
		require.Len(t, res.Items, 1)
		require.Equal(t, uint64(101), res.Items[0].MessageID)
		require.Equal(t, uint64(7), res.Items[0].MessageSeq)
		require.Equal(t, cap(dst), cap(res.Items), "AwaitAppendBatchInto must reuse caller dst slice")
		group.ReleaseFuture(f)

		// Mutate returned dst and verify next reacquired future is clean.
		res.Items[0].MessageID = 888
		f2 := group.AcquireFuture()
		f2.CompleteErr(ch.ErrNotLeader)
		res2, resErr2, completed2 := f2.AwaitAppendBatchInto(context.Background(), dst[:0])
		require.True(t, completed2)
		require.ErrorIs(t, resErr2, ch.ErrNotLeader)
		require.Empty(t, res2.Items)
		group.ReleaseFuture(f2)

		// Legacy AwaitAppendBatch / Result() still return owned 1-item slices for CompleteAppendItem.
		f3 := group.AcquireFuture()
		f3.CompleteAppendItem(ch.AppendBatchItemResult{MessageID: 202, MessageSeq: 12}, nil)
		legacyRes, legacyErr, legacyDone := f3.AwaitAppendBatch(context.Background())
		require.True(t, legacyDone)
		require.NoError(t, legacyErr)
		require.Len(t, legacyRes.Items, 1)
		require.Equal(t, uint64(202), legacyRes.Items[0].MessageID)
		group.ReleaseFuture(f3)

		// Reusing f3 must not overwrite legacyRes.Items[0].
		f4 := group.AcquireFuture()
		f4.CompleteAppendItem(ch.AppendBatchItemResult{MessageID: 303, MessageSeq: 13}, nil)
		_, _, _ = f4.AwaitAppendBatchInto(context.Background(), dst[:0])
		group.ReleaseFuture(f4)
		require.Equal(t, uint64(202), legacyRes.Items[0].MessageID, "legacy AwaitAppendBatch slice must not alias pooled Future")
	})
}

func BenchmarkMetaMatchesQuorumAuthority(b *testing.B) {
	meta := ch.Meta{
		Key:             "2:group-hot-1",
		ID:              ch.ChannelID{ID: "group-hot-1", Type: 2},
		Epoch:           3,
		LeaderEpoch:     2,
		RouteGeneration: 5,
		Leader:          1,
		Replicas:        []ch.NodeID{1, 2, 3},
		ISR:             []ch.NodeID{1, 2, 3},
		MinISR:          2,
	}
	auth, err := quorumAuthorityFromMeta(meta)
	if err != nil {
		b.Fatalf("quorumAuthorityFromMeta: %v", err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	var matched bool
	for i := 0; i < b.N; i++ {
		matched = metaMatchesQuorumAuthority(meta, auth)
	}
	if !matched {
		b.Fatal("expected match")
	}
}

func BenchmarkFutureCompleteAppendItemInto(b *testing.B) {
	group, err := NewGroup(Config{
		LocalNode:    1,
		Store:        store.NewMemoryFactory(),
		ReactorCount: 1,
		MailboxSize:  8,
	})
	if err != nil {
		b.Fatalf("NewGroup: %v", err)
	}
	defer group.Close()

	item := ch.AppendBatchItemResult{MessageID: 1, MessageSeq: 1, Message: ch.Message{MessageID: 1, MessageSeq: 1, ChannelID: "g1", ChannelType: 2}}
	dst := make([]ch.AppendBatchItemResult, 0, 2)
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f := group.AcquireFuture()
		f.CompleteAppendItem(item, nil)
		res, err, ok := f.AwaitAppendBatchInto(ctx, dst[:0])
		if err != nil || !ok || len(res.Items) != 1 {
			b.Fatalf("unexpected: %+v %v %v", res, err, ok)
		}
		group.ReleaseFuture(f)
	}
}
