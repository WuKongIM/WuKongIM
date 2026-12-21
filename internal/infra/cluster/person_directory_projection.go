package cluster

import (
	"context"

	"github.com/WuKongIM/WuKongIM/internal/runtime/persondirectory"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

// BufferedPersonDirectoryTaskNode is implemented by *cluster.Node to expose
// caller-buffered task page scans without promoting the optional runtime method
// onto external decorators that embed *cluster.Node.
type BufferedPersonDirectoryTaskNode interface {
	persondirectory.TaskSource
	ScanPersonDirectoryTaskPageInto(context.Context, metadb.HashSlot, metadb.PersonDirectoryTaskCursor, int, []metadb.PersonDirectoryTask) ([]metadb.PersonDirectoryTask, metadb.PersonDirectoryTaskCursor, bool, error)
}

type bufferedPersonDirectoryTaskSource struct {
	BufferedPersonDirectoryTaskNode
}

// NewBufferedPersonDirectoryTaskSource adapts a concrete cluster node so
// persondirectory.Projector can reuse one scan page buffer across hash slots.
func NewBufferedPersonDirectoryTaskSource(node BufferedPersonDirectoryTaskNode) persondirectory.TaskSource {
	return bufferedPersonDirectoryTaskSource{BufferedPersonDirectoryTaskNode: node}
}

type localLeaderHashSlotsIntoNode interface {
	LocalLeaderHashSlotsInto(context.Context, []metadb.HashSlot) ([]metadb.HashSlot, error)
}

func (s bufferedPersonDirectoryTaskSource) ListPersonDirectoryTaskPageInto(ctx context.Context, hashSlot metadb.HashSlot, after metadb.PersonDirectoryTaskCursor, limit int, dst []metadb.PersonDirectoryTask) ([]metadb.PersonDirectoryTask, metadb.PersonDirectoryTaskCursor, bool, error) {
	return s.ScanPersonDirectoryTaskPageInto(ctx, hashSlot, after, limit, dst)
}

func (s bufferedPersonDirectoryTaskSource) ScanLocalLeaderHashSlotsInto(ctx context.Context, dst []metadb.HashSlot) ([]metadb.HashSlot, error) {
	if into, ok := s.BufferedPersonDirectoryTaskNode.(localLeaderHashSlotsIntoNode); ok {
		return into.LocalLeaderHashSlotsInto(ctx, dst)
	}
	return s.LocalLeaderHashSlots(ctx)
}

// PersonDirectoryMembershipNode exposes aligned create-if-absent projection
// results from current UID Slot leaders.
type PersonDirectoryMembershipNode interface {
	EnsureUserChannelMembershipBatch(context.Context, []metadb.UserChannelMembership) []error
}

// PersonDirectoryMembershipWriter adapts cluster errors to the runtime's
// aligned result contract without interpreting projection policy.
type PersonDirectoryMembershipWriter struct {
	node PersonDirectoryMembershipNode
}

// NewPersonDirectoryMembershipWriter constructs a cluster-backed writer.
func NewPersonDirectoryMembershipWriter(node PersonDirectoryMembershipNode) *PersonDirectoryMembershipWriter {
	return &PersonDirectoryMembershipWriter{node: node}
}

// EnsureUserChannelMembershipBatch preserves exact input/result alignment.
func (w *PersonDirectoryMembershipWriter) EnsureUserChannelMembershipBatch(ctx context.Context, memberships []metadb.UserChannelMembership) []persondirectory.MembershipResult {
	results := make([]persondirectory.MembershipResult, len(memberships))
	if w == nil || w.node == nil {
		for i := range results {
			results[i].Err = metadb.ErrInvalidArgument
		}
		return results
	}
	errs := w.node.EnsureUserChannelMembershipBatch(ctx, memberships)
	if len(errs) != len(memberships) {
		for i := range results {
			results[i].Err = metadb.ErrInvalidArgument
		}
		return results
	}
	for i, err := range errs {
		results[i].Err = err
	}
	return results
}

type personDirectoryMembershipWaveNode interface {
	EnsureUserChannelMembershipWaves(context.Context, []metadb.UserChannelMembership, func(context.Context, []int, error))
}

// EnsureUserChannelMembershipWaves forwards the Node's Slot groups and the
// context that shares their proposal credits with Ready calls.
func (w *PersonDirectoryMembershipWriter) EnsureUserChannelMembershipWaves(ctx context.Context, memberships []metadb.UserChannelMembership, emit func(context.Context, []int, error)) {
	if w != nil {
		if node, ok := w.node.(personDirectoryMembershipWaveNode); ok {
			node.EnsureUserChannelMembershipWaves(ctx, memberships, emit)
			return
		}
	}
	for i, result := range w.EnsureUserChannelMembershipBatch(ctx, memberships) {
		emit(ctx, []int{i}, result.Err)
	}
}
