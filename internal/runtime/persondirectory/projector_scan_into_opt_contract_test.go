package persondirectory

import (
	"context"
	"errors"
	"fmt"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/stretchr/testify/require"
)

type optContractBufferedTaskSource struct {
	slots      []metadb.HashSlot
	tasks      map[metadb.HashSlot][]metadb.PersonDirectoryTask
	intoCalls  int
	plainCalls int
	failSlot   metadb.HashSlot
	failOnce   bool
	dstAddrs   []*metadb.PersonDirectoryTask
}

func (s *optContractBufferedTaskSource) LocalLeaderHashSlots(context.Context) ([]metadb.HashSlot, error) {
	return s.slots, nil
}

func (s *optContractBufferedTaskSource) IsLocalLeaderHashSlot(context.Context, metadb.HashSlot) (bool, error) {
	return true, nil
}

func (s *optContractBufferedTaskSource) ListPersonDirectoryTaskPage(ctx context.Context, hashSlot metadb.HashSlot, after metadb.PersonDirectoryTaskCursor, limit int) ([]metadb.PersonDirectoryTask, metadb.PersonDirectoryTaskCursor, bool, error) {
	s.plainCalls++
	return s.ListPersonDirectoryTaskPageInto(ctx, hashSlot, after, limit, nil)
}

func (s *optContractBufferedTaskSource) ListPersonDirectoryTaskPageInto(_ context.Context, hashSlot metadb.HashSlot, after metadb.PersonDirectoryTaskCursor, limit int, dst []metadb.PersonDirectoryTask) ([]metadb.PersonDirectoryTask, metadb.PersonDirectoryTaskCursor, bool, error) {
	s.intoCalls++
	if s.failOnce && hashSlot == s.failSlot {
		s.failOnce = false
		return nil, metadb.PersonDirectoryTaskCursor{}, false, errors.New("injected scan error")
	}
	if cap(dst) > 0 {
		s.dstAddrs = append(s.dstAddrs, &dst[:1][0])
	}
	all := s.tasks[hashSlot]
	out := dst[:0]
	next := after
	done := true
	for _, task := range all {
		if after != (metadb.PersonDirectoryTaskCursor{}) && task.ChannelID <= after.ChannelID {
			continue
		}
		if len(out) == limit {
			done = false
			break
		}
		out = append(out, task)
		next = metadb.PersonDirectoryTaskCursor{ChannelID: task.ChannelID, ChannelType: task.ChannelType}
	}
	return out, next, done, nil
}

func (s *optContractBufferedTaskSource) ValidatePersonDirectoryTasks(context.Context, []metadb.PersonDirectoryTaskLocation) []error {
	return nil
}

func (s *optContractBufferedTaskSource) CompletePersonDirectoryTasks(context.Context, []metadb.PersonDirectoryTaskLocation) []error {
	return nil
}

type optContractPlainOnlyTaskSource struct {
	slots      []metadb.HashSlot
	tasks      map[metadb.HashSlot][]metadb.PersonDirectoryTask
	plainCalls int
}

func (s *optContractPlainOnlyTaskSource) LocalLeaderHashSlots(context.Context) ([]metadb.HashSlot, error) {
	return s.slots, nil
}

func (s *optContractPlainOnlyTaskSource) IsLocalLeaderHashSlot(context.Context, metadb.HashSlot) (bool, error) {
	return true, nil
}

func (s *optContractPlainOnlyTaskSource) ListPersonDirectoryTaskPage(_ context.Context, hashSlot metadb.HashSlot, after metadb.PersonDirectoryTaskCursor, limit int) ([]metadb.PersonDirectoryTask, metadb.PersonDirectoryTaskCursor, bool, error) {
	s.plainCalls++
	all := s.tasks[hashSlot]
	var out []metadb.PersonDirectoryTask
	next := after
	done := true
	for _, task := range all {
		if after != (metadb.PersonDirectoryTaskCursor{}) && task.ChannelID <= after.ChannelID {
			continue
		}
		if len(out) == limit {
			done = false
			break
		}
		out = append(out, task)
		next = metadb.PersonDirectoryTaskCursor{ChannelID: task.ChannelID, ChannelType: task.ChannelType}
	}
	return out, next, done, nil
}

func (s *optContractPlainOnlyTaskSource) ValidatePersonDirectoryTasks(context.Context, []metadb.PersonDirectoryTaskLocation) []error {
	return nil
}

func (s *optContractPlainOnlyTaskSource) CompletePersonDirectoryTasks(context.Context, []metadb.PersonDirectoryTaskLocation) []error {
	return nil
}

type optContractNoopMembershipWriter struct{}

func (optContractNoopMembershipWriter) EnsureUserChannelMembershipBatch(_ context.Context, items []metadb.UserChannelMembership) []MembershipResult {
	return make([]MembershipResult, len(items))
}

// TestProjectorScanIntoBufferReuseOptContract defines failure modes for
// Projector.scan buffered page reuse before implementation:
//  1. When TaskSource implements ListPersonDirectoryTaskPageInto, Projector.scan
//     calls it instead of ListPersonDirectoryTaskPage and reuses one state.pageBuf
//     backing array across slots and across consecutive scan calls.
//  2. After copying rows into scanResult.tasks, state.pageBuf is cleared so no
//     stale ChannelID strings remain pinned in its backing array.
//  3. Transient nil-slice scan errors preserve state.pageBuf capacity for
//     subsequent slots.
//  4. Plain TaskSource implementations without ListPersonDirectoryTaskPageInto
//     continue using ListPersonDirectoryTaskPage untouched.
//  5. state.selected is reused and cleared before scan returns.
func TestProjectorScanIntoBufferReuseOptContract(t *testing.T) {
	ctx := context.Background()

	t.Run("buffered_source_reuses_and_clears_pageBuf", func(t *testing.T) {
		src := &optContractBufferedTaskSource{
			slots: []metadb.HashSlot{1, 2, 3},
			tasks: map[metadb.HashSlot][]metadb.PersonDirectoryTask{
				1: {{ChannelID: "a@b", ChannelType: 1, Generation: 1}},
				2: {
					{ChannelID: "c@d", ChannelType: 1, Generation: 2},
					{ChannelID: "e@f", ChannelType: 1, Generation: 3},
				},
				3: {{ChannelID: "g@h", ChannelType: 1, Generation: 4}},
			},
			failSlot: 2,
			failOnce: true,
		}
		p, err := New(Options{Source: src, Memberships: optContractNoopMembershipWriter{}})
		require.NoError(t, err)

		state := projectorScanState{cursors: make(map[metadb.HashSlot]metadb.PersonDirectoryTaskCursor)}
		res1 := p.scan(ctx, scanRequest{limit: 16}, &state)
		require.Equal(t, 0, src.plainCalls, "buffered source must not call unbuffered ListPersonDirectoryTaskPage")
		require.GreaterOrEqual(t, src.intoCalls, 4)
		// Pass 1 discovers slot 1 and slot 3 while slot 2 errors once; pass 2
		// retries slot 2 using the preserved pageBuf and discovers its 2 tasks.
		require.Len(t, res1.tasks, 4)
		require.NotEmpty(t, src.dstAddrs)
		firstAddr := src.dstAddrs[0]
		for i, addr := range src.dstAddrs {
			require.Same(t, firstAddr, addr, "call %d did not reuse the same pageBuf backing array", i)
		}

		// Second scan with empty inflight rediscovers all 4 tasks reusing the exact same pageBuf.
		res2 := p.scan(ctx, scanRequest{limit: 16}, &state)
		require.Len(t, res2.tasks, 4)
		for i, addr := range src.dstAddrs {
			require.Same(t, firstAddr, addr, "second scan call %d did not reuse the same pageBuf backing array", i)
		}

		// Backing array of state.pageBuf must be fully zeroed (no retained ChannelID strings).
		require.Equal(t, 0, len(state.pageBuf))
		require.GreaterOrEqual(t, cap(state.pageBuf), projectorPageSize)
		for i, slot := range state.pageBuf[:cap(state.pageBuf)] {
			require.Zero(t, slot, "stale PersonDirectoryTask retained in pageBuf[%d]", i)
		}

		// state.selected must be cleared when scan returns.
		require.Empty(t, state.selected, "state.selected must be cleared before scan returns")
	})

	t.Run("plain_source_fallback_unchanged", func(t *testing.T) {
		src := &optContractPlainOnlyTaskSource{
			slots: []metadb.HashSlot{7},
			tasks: map[metadb.HashSlot][]metadb.PersonDirectoryTask{
				7: {{ChannelID: fmt.Sprintf("u1@u2"), ChannelType: 1, Generation: 1}},
			},
		}
		p, err := New(Options{Source: src, Memberships: optContractNoopMembershipWriter{}})
		require.NoError(t, err)

		state := projectorScanState{cursors: make(map[metadb.HashSlot]metadb.PersonDirectoryTaskCursor)}
		res := p.scan(ctx, scanRequest{limit: 8}, &state)
		require.GreaterOrEqual(t, src.plainCalls, 1)
		require.Len(t, res.tasks, 1)
		require.Equal(t, "u1@u2", res.tasks[0].task.ChannelID)
	})
}
