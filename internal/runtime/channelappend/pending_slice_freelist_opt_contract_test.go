package channelappend

import (
	"context"
	"runtime"
	"testing"
)

// TestChannelStatePendingSliceFreelistOptContract defines all failure modes for
// the bounded GC-surviving L2 preparedSend slice freelist before implementation:
//  1. Overlapping in-flight appends incur 0 allocs/op even after runtime.GC():
//     enqueue B1 -> nextAppendBatch B1 -> enqueue B2 (while B1 is still in flight)
//     -> nextAppendBatch B2 -> recycle B1 -> recycle B2.
//  2. Reference clearing & isolation: recyclePending zeroes every preparedSend
//     element across items[:cap(items)] before storing in L1 pendingSpare or L2
//     freelist, and concurrent channels never alias the same backing array.
//  3. Oversized cap (> maxPooledPreparedSendCap) is rejected and L2 freelist
//     size never exceeds maxPreparedSendFreelistSlots.
func TestChannelStatePendingSliceFreelistOptContract(t *testing.T) {
	target := AuthorityTarget{
		ChannelID:    ChannelID{ID: "freelist-room", Type: 2},
		ChannelKey:   "2:freelist-room",
		LeaderNodeID: 1,
		Epoch:        1,
		LeaderEpoch:  1,
	}

	t.Run("overlapping_inflight_appends_survive_gc_with_zero_allocs", func(t *testing.T) {
		state := newChannelState(target, channelStateLimits{appendInflightLimit: 2})
		in := []preparedSend{{
			Index:   0,
			Context: context.Background(),
			Command: SendCommand{MessageID: 1, Payload: []byte("m")},
		}}

		// Warm both L1 pendingSpare and L2 freelist with 2 overlapping batches.
		state.enqueuePrepared(in)
		_, b1, ok1 := state.nextAppendBatch()
		state.enqueuePrepared(in)
		_, b2, ok2 := state.nextAppendBatch()
		if !ok1 || !ok2 {
			t.Fatalf("warmup nextAppendBatch ok=(%v,%v), want true/true", ok1, ok2)
		}
		state.finishAppend(len(b1))
		state.finishAppend(len(b2))
		state.recyclePending(b1)
		state.recyclePending(b2)

		runtime.GC()
		runtime.GC()

		allocs := testing.AllocsPerRun(50, func() {
			state.enqueuePrepared(in)
			_, items1, ok := state.nextAppendBatch()
			if !ok {
				t.Fatal("nextAppendBatch #1 failed")
			}
			state.enqueuePrepared(in)
			_, items2, ok := state.nextAppendBatch()
			if !ok {
				t.Fatal("nextAppendBatch #2 failed")
			}
			state.finishAppend(len(items1))
			state.finishAppend(len(items2))
			state.recyclePending(items1)
			state.recyclePending(items2)
		})
		if allocs != 0 {
			t.Fatalf("overlapping enqueuePrepared/nextAppendBatch/recyclePending allocs/op = %.2f, want 0", allocs)
		}
	})

	t.Run("clears_references_and_isolates_channels", func(t *testing.T) {
		s1 := newChannelState(target, channelStateLimits{appendInflightLimit: 2})
		s2 := newChannelState(target, channelStateLimits{appendInflightLimit: 2})

		f1 := newFuture(1)
		f2 := newFuture(1)
		s1.enqueuePrepared([]preparedSend{{
			Index:   0,
			Context: context.Background(),
			Command: SendCommand{MessageID: 11, Payload: []byte("secret-1")},
			future:  f1,
		}})
		_, b1, _ := s1.nextAppendBatch()
		s1.enqueuePrepared([]preparedSend{{
			Index:   0,
			Context: context.Background(),
			Command: SendCommand{MessageID: 22, Payload: []byte("secret-2")},
			future:  f2,
		}})
		_, b2, _ := s1.nextAppendBatch()
		s1.finishAppend(len(b1))
		s1.finishAppend(len(b2))
		s1.recyclePending(b1)
		s1.recyclePending(b2)

		// Inspect cleared full backing arrays of both b1 and b2.
		for idx, raw := range [][]preparedSend{b1[:cap(b1)], b2[:cap(b2)]} {
			for j, elem := range raw {
				if elem.Context != nil || elem.future != nil || elem.Command.Payload != nil || elem.Command.MessageID != 0 {
					t.Fatalf("recycled slice %d elem %d not zeroed: %+v", idx, j, elem)
				}
			}
		}

		// Two channels simultaneously holding pending items must not alias the same backing slice.
		s1.enqueuePrepared([]preparedSend{{Index: 0, Command: SendCommand{MessageID: 101}}})
		s2.enqueuePrepared([]preparedSend{{Index: 0, Command: SendCommand{MessageID: 202}}})
		if &s1.pendingItems[0] == &s2.pendingItems[0] {
			t.Fatal("s1 and s2 aliased the same pendingItems backing array")
		}
		if s1.pendingItems[0].Command.MessageID != 101 || s2.pendingItems[0].Command.MessageID != 202 {
			t.Fatalf("channel isolation broken: s1=%d s2=%d", s1.pendingItems[0].Command.MessageID, s2.pendingItems[0].Command.MessageID)
		}
	})

	t.Run("oversized_rejected_and_l2_bounded", func(t *testing.T) {
		state := newChannelState(target, channelStateLimits{appendInflightLimit: 2})
		oversized := make([]preparedSend, 0, maxPooledPreparedSendCap+1)
		state.recyclePending(oversized)
		if state.pendingSpare != nil {
			t.Fatalf("oversized slice cap=%d should not be stored in pendingSpare", cap(state.pendingSpare))
		}

		// Spill more than maxPreparedSendFreelistSlots slices into L2.
		for i := 0; i < maxPreparedSendFreelistSlots+16; i++ {
			state.recyclePending(make([]preparedSend, 1, defaultPreparedSendCap))
		}
		preparedSendFreelist.mu.Lock()
		gotCount := preparedSendFreelist.count
		preparedSendFreelist.mu.Unlock()
		if gotCount > maxPreparedSendFreelistSlots {
			t.Fatalf("preparedSendFreelist.count = %d, want <= %d", gotCount, maxPreparedSendFreelistSlots)
		}
	})
}
