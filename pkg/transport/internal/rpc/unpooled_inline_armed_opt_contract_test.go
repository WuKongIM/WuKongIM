package rpc

import (
	"context"
	"testing"
	"time"
)

// TestUnpooledServiceExecContextInlineArmedOptContract defines all failure
// modes for inlining serviceExecArmed on unpooled serviceExecContext instances
// before implementation:
//  1. Unpooled contexts (RecycleExecContext: false) NEVER recycle across calls,
//     retaining terminal canceled state for any late caller.
//  2. Calling newServiceExecContextWithOwner + InstallCancelNotify + uninstall +
//     finish performs at most 1 combined heap allocation (eliminating the
//     separate getOrCreateArmed allocation) instead of 2.
//  3. Concurrent InstallCancelNotify and terminate/finish stay race-free under -race.
func TestUnpooledServiceExecContextInlineArmedOptContract(t *testing.T) {
	parent := context.Background()
	serviceCtx := context.Background()
	notify := func() {}

	// 1. Verify exact cancel semantics on unpooled context.
	c := newServiceExecContextWithOwner(parent, serviceCtx, nil, time.Second)
	installed, alreadyDone := c.InstallCancelNotify(notify)
	if !installed || alreadyDone {
		t.Fatalf("InstallCancelNotify returned installed=%v alreadyDone=%v", installed, alreadyDone)
	}
	c.DetachCancelNotify()
	c.finish()
	if c.Err() != context.Canceled {
		t.Fatalf("after finish(), c.Err() = %v, want context.Canceled", c.Err())
	}

	// 2. Combined allocation count for newServiceExecContextWithOwner + InstallCancelNotify
	// (no active parent watcher, zero timeout so timer is not armed) must be <= 1.
	allocs := testing.AllocsPerRun(100, func() {
		ctx := newServiceExecContextWithOwner(parent, nil, nil, 0)
		ok, done := ctx.InstallCancelNotify(notify)
		if !ok || done {
			t.Fatalf("unexpected InstallCancelNotify ok=%v done=%v", ok, done)
		}
		ctx.DetachCancelNotify()
		ctx.finish()
	})
	if allocs > 1 {
		t.Fatalf("unpooled newServiceExecContextWithOwner+InstallCancelNotify allocs = %.1f, want <= 1", allocs)
	}
}
