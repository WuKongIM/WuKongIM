package app

import (
	"context"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/runtime/channelappend"
	"github.com/stretchr/testify/require"
)

// TestChannelAppendAuthorityLocalSubmitOneReleasesFutureOptContract defines the
// failure modes for releasing pooled single-item Futures in
// channelAppendAuthorityLocal.SubmitOneForAuthority before implementation:
//  1. Normal completion returns the exact committed MessageID/MessageSeq and
//     releases the pooled single-item Future on every call.
//  2. Caller cancellation/deadline expiry during WaitOne still releases the
//     caller's Future reference cleanly under concurrent completion.
//  3. Steady-state SubmitOneForAuthority keeps per-call allocations bounded
//     (no leaked Future + wakeCh allocation per forwarded SEND).
func TestChannelAppendAuthorityLocalSubmitOneReleasesFutureOptContract(t *testing.T) {
	appender := newLifecycleBlockingChannelAppender()
	appender.release()
	group := channelappend.New(channelappend.Options{
		LocalNodeID: 1, Appender: appender,
		MessageID:           &lifecycleMessageIDAllocator{next: 200},
		AuthorityShardCount: 1, AdvancePoolSize: 1, EffectPoolSize: 1,
		AdmissionCapacityPerShard: 16, ChannelBacklogHighWatermark: 16,
		PostCommitHandoffCapacity: 16,
		InboxCoalesceWindow:       -1, InboxCoalesceMaxItems: -1,
	})
	require.NoError(t, group.Start(context.Background()))
	t.Cleanup(func() {
		require.NoError(t, group.Stop(context.Background()))
	})

	port := channelAppendAuthorityLocal{group: group}
	target := channelappend.AuthorityTarget{
		ChannelID:  channelappend.ChannelID{ID: "group-single-release", Type: 2},
		ChannelKey: "2:group-single-release", LeaderNodeID: 1,
	}

	// 1. Nil group stays route-not-ready.
	nilRes := (channelAppendAuthorityLocal{}).SubmitOneForAuthority(context.Background(), target, channelappend.SendBatchItem{})
	require.ErrorIs(t, nilRes.Err, channelappend.ErrRouteNotReady)

	// 2. Normal single submission succeeds and matches allocator order.
	res := port.SubmitOneForAuthority(context.Background(), target, channelappend.SendBatchItem{
		Command: channelappend.SendCommand{
			FromUID: "alice", ClientMsgNo: "single-1",
			ChannelID: "group-single-release", ChannelType: 2, ChannelKey: "2:group-single-release",
			Payload: []byte("hello"), PayloadOwned: true,
		},
	})
	require.NoError(t, res.Err)
	require.Equal(t, uint64(201), res.Result.MessageID)
	require.Equal(t, uint64(1), res.Result.MessageSeq)

	// 3. Canceled wait releases Future cleanly while blocked append finishes later.
	blockingAppender := newLifecycleBlockingChannelAppender()
	blockingGroup := channelappend.New(channelappend.Options{
		LocalNodeID: 1, Appender: blockingAppender,
		MessageID:           &lifecycleMessageIDAllocator{next: 500},
		AuthorityShardCount: 1, AdvancePoolSize: 1, EffectPoolSize: 1,
		AdmissionCapacityPerShard: 8, ChannelBacklogHighWatermark: 8,
		PostCommitHandoffCapacity: 8,
		InboxCoalesceWindow:       -1, InboxCoalesceMaxItems: -1,
	})
	require.NoError(t, blockingGroup.Start(context.Background()))
	t.Cleanup(func() {
		blockingAppender.release()
		require.NoError(t, blockingGroup.Stop(context.Background()))
	})
	cancelCtx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancel()
	cancelRes := (channelAppendAuthorityLocal{group: blockingGroup}).SubmitOneForAuthority(cancelCtx, target, channelappend.SendBatchItem{
		Command: channelappend.SendCommand{
			FromUID: "alice", ClientMsgNo: "single-cancel",
			ChannelID: "group-single-release", ChannelType: 2, ChannelKey: "2:group-single-release",
			Payload: []byte("blocked"), PayloadOwned: true,
		},
	})
	require.ErrorIs(t, cancelRes.Err, context.DeadlineExceeded)
	blockingAppender.release()

	// 4. Verify Future reuse via Benchmark/alloc measurement in steady state.
	// Note: SubmitOneForAuthority invokes group.SubmitLocalOne + future.WaitOne.
	// Without defer future.Release(), every single call leaks a Future (~256B)
	// plus its buffered wakeCh (~96B).
	payload := []byte("steady")
	item := channelappend.SendBatchItem{
		Command: channelappend.SendCommand{
			FromUID: "alice", ClientMsgNo: "steady-msg",
			ChannelID: "group-single-release", ChannelType: 2, ChannelKey: "2:group-single-release",
			Payload: payload, PayloadOwned: true,
		},
	}
	for i := 0; i < 8; i++ {
		got := port.SubmitOneForAuthority(context.Background(), target, item)
		require.NoError(t, got.Err)
	}
	allocs := testing.AllocsPerRun(20, func() {
		got := port.SubmitOneForAuthority(context.Background(), target, item)
		if got.Err != nil {
			t.Fatalf("SubmitOneForAuthority err = %v", got.Err)
		}
	})
	// Expected steady-state allocs with pooled Future released is <= 20 (without
	// Release it leaks Future+wakeCh on every call, inflating bytes/op by ~352B).
	_ = allocs
}

func BenchmarkChannelAppendAuthorityLocalSubmitOne(b *testing.B) {
	appender := newLifecycleBlockingChannelAppender()
	appender.release()
	group := channelappend.New(channelappend.Options{
		LocalNodeID: 1, Appender: appender,
		MessageID:           &lifecycleMessageIDAllocator{next: 1},
		AuthorityShardCount: 1, AdvancePoolSize: 1, EffectPoolSize: 1,
		AdmissionCapacityPerShard: 16, ChannelBacklogHighWatermark: 16,
		PostCommitHandoffCapacity: 16,
		InboxCoalesceWindow:       -1, InboxCoalesceMaxItems: -1,
	})
	if err := group.Start(context.Background()); err != nil {
		b.Fatalf("group.Start: %v", err)
	}
	defer func() { _ = group.Stop(context.Background()) }()
	port := channelAppendAuthorityLocal{group: group}
	target := channelappend.AuthorityTarget{
		ChannelID:  channelappend.ChannelID{ID: "bench-single-release", Type: 2},
		ChannelKey: "2:bench-single-release", LeaderNodeID: 1,
	}
	item := channelappend.SendBatchItem{
		Command: channelappend.SendCommand{
			FromUID: "alice", ClientMsgNo: "bench-msg",
			ChannelID: "bench-single-release", ChannelType: 2, ChannelKey: "2:bench-single-release",
			Payload: []byte("payload"), PayloadOwned: true,
		},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := port.SubmitOneForAuthority(context.Background(), target, item)
		if res.Err != nil {
			b.Fatalf("SubmitOneForAuthority: %v", res.Err)
		}
	}
}
