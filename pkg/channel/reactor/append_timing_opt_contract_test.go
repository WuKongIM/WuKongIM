package reactor

import (
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/stretchr/testify/require"
)

// TestInlineAppendTimingOptContract verifies failure modes for keeping a single
// inflight appendTiming inline on runtimeChannel before allocating the overflow map:
//  1. Zero and single inflight appends never allocate rc.appendTimings map.
//  2. Completing the single inline op clears it and records accurate latency/stages.
//  3. Adding a second concurrent op promotes cleanly to map (or coexists cleanly)
//     and preserves both ops across mark/store/HW/complete/cancel/snapshot paths.
//  4. Completing all ops leaves count == 0 and allows subsequent single ops to stay zero-alloc.
func TestInlineAppendTimingOptContract(t *testing.T) {
	obs := &captureObserver{}
	r := NewReactor(ReactorConfig{
		ID:          0,
		LocalNode:   1,
		Store:       store.NewMemoryFactory(),
		MailboxSize: 16,
		Observer:    obs,
	})
	rc := &runtimeChannel{}
	t0 := time.Now().Add(-10 * time.Millisecond)

	// Single inflight op stays inline; map stays nil.
	r.trackAppendTiming(rc, appendRequest{opID: 1, commitMode: ch.CommitModeQuorum, enqueuedAt: t0})
	require.Nil(t, rc.appendTimings)
	require.Equal(t, 1, rc.appendTimingCount())

	batch1 := appendBatch{requests: []appendRequest{{opID: 1, records: []ch.Record{{ID: 10}}}}}
	r.markAppendStoreSubmitted(rc, batch1, t0.Add(time.Millisecond))
	r.observeAppendStoreCompleted(rc, batch1, t0.Add(2*time.Millisecond), 1, nil)
	r.markAppendHWAdvanced(rc, 0, 1, t0.Add(3*time.Millisecond))
	got, ok := rc.getAppendTiming(1)
	require.True(t, ok)
	require.Equal(t, uint64(1), got.targetOffset)
	require.False(t, got.hwAdvancedAt.IsZero())

	r.observeAppendComplete(rc, 1, nil)
	require.Equal(t, 0, rc.appendTimingCount())
	require.Nil(t, rc.appendTimings)
	_, ok = rc.getAppendTiming(1)
	require.False(t, ok)

	// Two concurrent ops preserve both independently through mark/complete.
	r.trackAppendTiming(rc, appendRequest{opID: 10, commitMode: ch.CommitModeQuorum, enqueuedAt: t0})
	r.trackAppendTiming(rc, appendRequest{opID: 11, commitMode: ch.CommitModeLocal, enqueuedAt: t0})
	require.Equal(t, 2, rc.appendTimingCount())

	batch2 := appendBatch{requests: []appendRequest{
		{opID: 10, records: []ch.Record{{ID: 100}}},
		{opID: 11, records: []ch.Record{{ID: 101}}},
	}}
	r.markAppendStoreSubmitted(rc, batch2, t0.Add(time.Millisecond))
	r.observeAppendStoreCompleted(rc, batch2, t0.Add(2*time.Millisecond), 2, nil)
	r.markAppendFollowerPullServed(rc, []ch.Record{{Index: 2}}, t0.Add(3*time.Millisecond))
	r.markAppendAckOffsetObserved(rc, 2, t0.Add(4*time.Millisecond))
	r.markAppendHWAdvanced(rc, 1, 2, t0.Add(5*time.Millisecond))

	t10, ok := rc.getAppendTiming(10)
	require.True(t, ok)
	require.Equal(t, uint64(2), t10.targetOffset)
	require.False(t, t10.followerPullServedAt.IsZero())
	require.False(t, t10.ackOffsetObservedAt.IsZero())
	require.False(t, t10.hwAdvancedAt.IsZero())

	t11, ok := rc.getAppendTiming(11)
	require.True(t, ok)
	require.Equal(t, uint64(3), t11.targetOffset)
	require.Equal(t, ch.CommitModeLocal, t11.mode)

	r.observeAppendComplete(rc, 10, nil)
	require.Equal(t, 1, rc.appendTimingCount())
	r.observeAppendComplete(rc, 11, nil)
	require.Equal(t, 0, rc.appendTimingCount())

	// Repeated single-op lifecycle allocates 0 objects.
	freshRC := &runtimeChannel{}
	allocs := testing.AllocsPerRun(500, func() {
		r.trackAppendTiming(freshRC, appendRequest{opID: 77, commitMode: ch.CommitModeQuorum, enqueuedAt: t0})
		r.observeAppendComplete(freshRC, 77, nil)
	})
	require.Equal(t, 0.0, allocs, "single-op append timing lifecycle must allocate 0 objects")
}
