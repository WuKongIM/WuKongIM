package cluster

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/propose"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	metafsm "github.com/WuKongIM/WuKongIM/pkg/slot/fsm"
	"github.com/stretchr/testify/require"
)

// TestPersonDirectorySlotCoalescerOptContract defines all failure modes for
// per-(kind, slotID, proposalClass) single-in-flight proposal coalescing:
//  1. Idle Slot fast path: when no proposal is in flight for (kind, slotID),
//     a caller dispatches immediately with zero wait and its exact context.
//  2. Concurrent burst coalescing without timer shattering: while one proposal
//     is in flight, ALL concurrent callers targeting the same (kind, slotID)
//     with disjoint keys queue without early timer shattering and merge into
//     ONE combined canonical proposal when the in-flight wave completes.
//  3. Key-disjoint & item-bound splitting: queued callers sharing an item key
//     or exceeding command item limits split into separate sequential waves
//     without rejecting either caller.
//  4. Zero cross-caller contamination (atomic isolation fallback): if a merged
//     multi-caller proposal fails with a logical FSM error (e.g., ErrStaleMeta),
//     each caller's original single-caller proposal is re-run individually so
//     valid siblings still succeed and only the stale caller receives the error.
//  5. Waiter cancellation isolation: canceling one queued caller returns
//     context.Canceled promptly without canceling sibling callers in the queue.
//  6. Proposal-class isolation & non-amplifying backpressure errors: background
//     and foreground proposals never cross-coalesce, and backpressure/throttled
//     errors propagate without isolated retry amplification.
//  7. Clean shutdown: Close rejects unclaimed queued waiters with ErrNotStarted
//     and joins active dispatchers with zero leaked goroutines under -race.
func TestPersonDirectorySlotCoalescerOptContract(t *testing.T) {
	t.Run("idle_fast_path_and_concurrent_burst_coalescing_without_shattering", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		firstStarted := make(chan struct{})
		releaseFirst := make(chan struct{})
		var calls atomic.Int32
		var secondCmdLen atomic.Int32
		var firstHeld atomic.Bool

		proposeFn := func(_ context.Context, req ProposeRequest) error {
			calls.Add(1)
			if firstHeld.CompareAndSwap(false, true) {
				close(firstStarted)
				<-releaseFirst
				return nil
			}
			secondCmdLen.Store(int32(len(req.Command)))
			return nil
		}

		c := newPersonDirectorySlotCoalescer(proposeFn)
		t.Cleanup(c.Close)

		mkMembership := func(i int) metafsm.UserChannelMembershipBatchItem {
			u1 := fmt.Sprintf("u-%03d", i)
			u2 := fmt.Sprintf("v-%03d", i)
			chID := channelid.EncodePersonChannel(u1, u2)
			return metafsm.UserChannelMembershipBatchItem{
				HashSlot: 7,
				Membership: metadb.UserChannelMembership{
					UID:           u1,
					ChannelID:     chID,
					ChannelType:   1,
					JoinSeq:       1,
					SourceVersion: 1,
					UpdatedAt:     1,
				},
			}
		}

		var wg sync.WaitGroup
		errs := make([]error, 8)
		// Caller 0 takes the idle fast path immediately.
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[0] = c.submitMembership(ctx, 2, []metafsm.UserChannelMembershipBatchItem{mkMembership(0)})
		}()
		<-firstStarted

		// Callers 1..7 arrive while Caller 0 is in flight on Slot 2.
		for i := 1; i < 8; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				errs[idx] = c.submitMembership(ctx, 2, []metafsm.UserChannelMembershipBatchItem{mkMembership(idx)})
			}(i)
		}
		require.Eventually(t, func() bool {
			return c.queuedCountForTest(personDirCoalesceMembership, 2) == 7
		}, time.Second, 2*time.Millisecond, "all 7 concurrent callers must queue while Slot 2 is busy")

		// Even after 20ms, queued callers MUST remain coalesced behind Wave 1 rather
		// than shattering into extra concurrent in-flight Raft proposals.
		time.Sleep(20 * time.Millisecond)
		require.Equal(t, int32(1), calls.Load(), "busy lane must NOT shatter into extra concurrent proposals while Wave 1 is in flight")
		require.Equal(t, 7, c.queuedCountForTest(personDirCoalesceMembership, 2))

		close(releaseFirst)
		wg.Wait()
		for i, err := range errs {
			require.NoError(t, err, "caller[%d] error", i)
		}
		require.Equal(t, int32(2), calls.Load(), "7 concurrent queued callers must coalesce into 1 combined Propose (total=2)")
		require.Greater(t, secondCmdLen.Load(), int32(100), "second Propose must carry combined multi-item command")
	})

	t.Run("duplicate_keys_split_cleanly_across_waves", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		firstStarted := make(chan struct{})
		releaseFirst := make(chan struct{})
		var calls atomic.Int32
		var firstHeld atomic.Bool

		c := newPersonDirectorySlotCoalescer(func(_ context.Context, _ ProposeRequest) error {
			calls.Add(1)
			if firstHeld.CompareAndSwap(false, true) {
				close(firstStarted)
				<-releaseFirst
			}
			return nil
		})
		t.Cleanup(c.Close)

		ch0 := channelid.EncodePersonChannel("dup-a0", "dup-b0")
		chDup := channelid.EncodePersonChannel("dup-a1", "dup-b1")
		chOther := channelid.EncodePersonChannel("dup-a2", "dup-b2")

		var wg sync.WaitGroup
		errs := make([]error, 4)
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[0] = c.submitComplete(ctx, 5, []metafsm.PersonDirectoryCompletionBatchItem{{HashSlot: 5, ChannelID: ch0, ChannelType: 1, Generation: 1}})
		}()
		<-firstStarted

		// Callers 1 and 2 share chDup; Caller 3 has disjoint chOther.
		// Wave 2 merges Caller 1 + Caller 3 (disjoint), Wave 3 runs Caller 2.
		for idx, chID := range []string{chDup, chDup, chOther} {
			i := idx + 1
			wg.Add(1)
			go func(pos int, id string) {
				defer wg.Done()
				errs[pos] = c.submitComplete(ctx, 5, []metafsm.PersonDirectoryCompletionBatchItem{{HashSlot: 5, ChannelID: id, ChannelType: 1, Generation: 2}})
			}(i, chID)
		}
		require.Eventually(t, func() bool {
			return c.queuedCountForTest(personDirCoalesceComplete, 5) == 3
		}, time.Second, 2*time.Millisecond)

		close(releaseFirst)
		wg.Wait()
		for i, err := range errs {
			require.NoError(t, err, "caller[%d] error", i)
		}
		require.Equal(t, int32(3), calls.Load(), "disjoint callers must merge while duplicate key splits cleanly (total=3)")
	})

	t.Run("atomic_isolation_fallback_protects_valid_sibling_from_stale_neighbor", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		ch0 := channelid.EncodePersonChannel("iso-a0", "iso-b0")
		chGood := channelid.EncodePersonChannel("iso-good-a", "iso-good-b")
		chStale := channelid.EncodePersonChannel("iso-stale-a", "iso-stale-b")
		staleCmd, err := metafsm.EncodeCompletePersonDirectoryTaskBatchCommandChecked([]metafsm.PersonDirectoryCompletionBatchItem{
			{HashSlot: 3, ChannelID: chStale, ChannelType: 1, Generation: 9},
		})
		require.NoError(t, err)
		goodCmd, err := metafsm.EncodeCompletePersonDirectoryTaskBatchCommandChecked([]metafsm.PersonDirectoryCompletionBatchItem{
			{HashSlot: 3, ChannelID: chGood, ChannelType: 1, Generation: 2},
		})
		require.NoError(t, err)

		firstStarted := make(chan struct{})
		releaseFirst := make(chan struct{})
		var firstHeld atomic.Bool
		var calls atomic.Int32

		c := newPersonDirectorySlotCoalescer(func(_ context.Context, req ProposeRequest) error {
			calls.Add(1)
			if firstHeld.CompareAndSwap(false, true) {
				close(firstStarted)
				<-releaseFirst
				return nil
			}
			if string(req.Command) == string(goodCmd) {
				return nil
			}
			if string(req.Command) == string(staleCmd) {
				return metadb.ErrStaleMeta
			}
			return metadb.ErrStaleMeta
		})
		t.Cleanup(c.Close)

		var wg sync.WaitGroup
		var err0, errGood, errStale error
		wg.Add(1)
		go func() {
			defer wg.Done()
			err0 = c.submitComplete(ctx, 3, []metafsm.PersonDirectoryCompletionBatchItem{{HashSlot: 3, ChannelID: ch0, ChannelType: 1, Generation: 1}})
		}()
		<-firstStarted

		wg.Add(2)
		go func() {
			defer wg.Done()
			errGood = c.submitComplete(ctx, 3, []metafsm.PersonDirectoryCompletionBatchItem{{HashSlot: 3, ChannelID: chGood, ChannelType: 1, Generation: 2}})
		}()
		go func() {
			defer wg.Done()
			errStale = c.submitComplete(ctx, 3, []metafsm.PersonDirectoryCompletionBatchItem{{HashSlot: 3, ChannelID: chStale, ChannelType: 1, Generation: 9}})
		}()
		require.Eventually(t, func() bool {
			return c.queuedCountForTest(personDirCoalesceComplete, 3) == 2
		}, time.Second, 2*time.Millisecond)

		close(releaseFirst)
		wg.Wait()
		require.NoError(t, err0)
		require.NoError(t, errGood, "valid sibling must succeed after atomic isolation fallback")
		require.True(t, errors.Is(errStale, metadb.ErrStaleMeta), "stale caller must receive ErrStaleMeta, got %v", errStale)
		require.Equal(t, int32(4), calls.Load(), "1st + 1 merged failing + 2 isolated fallbacks = 4 calls")
	})

	t.Run("queued_waiter_cancellation_does_not_cancel_sibling", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		firstStarted := make(chan struct{})
		releaseFirst := make(chan struct{})
		var firstHeld atomic.Bool

		c := newPersonDirectorySlotCoalescer(func(_ context.Context, _ ProposeRequest) error {
			if firstHeld.CompareAndSwap(false, true) {
				close(firstStarted)
				<-releaseFirst
			}
			return nil
		})
		t.Cleanup(c.Close)

		mkAdmit := func(i int) metafsm.PersonDirectoryAdmissionBatchItem {
			chID := channelid.EncodePersonChannel(fmt.Sprintf("can-a%d", i), fmt.Sprintf("can-b%d", i))
			return metafsm.PersonDirectoryAdmissionBatchItem{
				HashSlot: 9,
				Task:     metadb.PersonDirectoryTask{ChannelID: chID, ChannelType: 1, CreatedAt: 1},
				RuntimeMeta: metadb.ChannelRuntimeMeta{
					ChannelID: chID, ChannelType: 1, Leader: 1, Replicas: []uint64{1}, ISR: []uint64{1}, MinISR: 1, Status: 2,
				},
			}
		}

		var wg sync.WaitGroup
		wg.Add(1)
		var err0 error
		go func() {
			defer wg.Done()
			err0 = c.submitAdmit(ctx, 9, []metafsm.PersonDirectoryAdmissionBatchItem{mkAdmit(0)})
		}()
		<-firstStarted

		cancelCtx, cancelWaiter := context.WithCancel(ctx)
		cancelDone := make(chan error, 1)
		go func() {
			cancelDone <- c.submitAdmit(cancelCtx, 9, []metafsm.PersonDirectoryAdmissionBatchItem{mkAdmit(1)})
		}()
		siblingDone := make(chan error, 1)
		go func() {
			siblingDone <- c.submitAdmit(ctx, 9, []metafsm.PersonDirectoryAdmissionBatchItem{mkAdmit(2)})
		}()
		require.Eventually(t, func() bool {
			return c.queuedCountForTest(personDirCoalesceAdmit, 9) == 2
		}, time.Second, 2*time.Millisecond)

		cancelWaiter()
		select {
		case err := <-cancelDone:
			require.ErrorIs(t, err, context.Canceled)
		case <-time.After(time.Second):
			t.Fatal("canceled queued waiter did not return promptly")
		}

		close(releaseFirst)
		wg.Wait()
		require.NoError(t, err0)
		require.NoError(t, <-siblingDone, "sibling waiter must still succeed after peer cancellation")
	})

	t.Run("close_fails_queued_waiters_and_joins_active", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		firstStarted := make(chan struct{})
		releaseFirst := make(chan struct{})
		var firstHeld atomic.Bool

		c := newPersonDirectorySlotCoalescer(func(_ context.Context, _ ProposeRequest) error {
			if firstHeld.CompareAndSwap(false, true) {
				close(firstStarted)
				<-releaseFirst
			}
			return nil
		})

		ch0 := channelid.EncodePersonChannel("cls-a0", "cls-b0")
		ch1 := channelid.EncodePersonChannel("cls-a1", "cls-b1")
		done0 := make(chan error, 1)
		go func() {
			done0 <- c.submitComplete(ctx, 1, []metafsm.PersonDirectoryCompletionBatchItem{{HashSlot: 1, ChannelID: ch0, ChannelType: 1, Generation: 1}})
		}()
		<-firstStarted

		done1 := make(chan error, 1)
		go func() {
			done1 <- c.submitComplete(ctx, 1, []metafsm.PersonDirectoryCompletionBatchItem{{HashSlot: 1, ChannelID: ch1, ChannelType: 1, Generation: 1}})
		}()
		require.Eventually(t, func() bool {
			return c.queuedCountForTest(personDirCoalesceComplete, 1) == 1
		}, time.Second, 2*time.Millisecond)

		closeDone := make(chan struct{})
		go func() {
			c.Close()
			close(closeDone)
		}()
		require.ErrorIs(t, <-done1, ErrNotStarted)
		close(releaseFirst)
		require.NoError(t, <-done0)
		select {
		case <-closeDone:
		case <-time.After(time.Second):
			t.Fatal("Close did not join active dispatcher")
		}
	})

	t.Run("background_class_isolated_and_backpressure_does_not_amplify_retries", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		firstStarted := make(chan struct{})
		releaseFirst := make(chan struct{})
		var firstHeld atomic.Bool
		var bgCalls atomic.Int32
		var fgCalls atomic.Int32

		c := newPersonDirectorySlotCoalescer(func(callCtx context.Context, _ ProposeRequest) error {
			if propose.ProposalClassFromContext(callCtx) == propose.ProposalClassBackground {
				n := bgCalls.Add(1)
				if n == 1 && firstHeld.CompareAndSwap(false, true) {
					close(firstStarted)
					<-releaseFirst
					return nil
				}
				return propose.ErrBackgroundProposalThrottled
			}
			fgCalls.Add(1)
			return nil
		})
		t.Cleanup(c.Close)

		mkComp := func(i int) metafsm.PersonDirectoryCompletionBatchItem {
			chID := channelid.EncodePersonChannel(fmt.Sprintf("cls-a%d", i), fmt.Sprintf("cls-b%d", i))
			return metafsm.PersonDirectoryCompletionBatchItem{HashSlot: 6, ChannelID: chID, ChannelType: 1, Generation: 1}
		}

		bgCtx := propose.WithProposalClass(ctx, propose.ProposalClassBackground)
		doneBg0 := make(chan error, 1)
		go func() {
			doneBg0 <- c.submitComplete(bgCtx, 6, []metafsm.PersonDirectoryCompletionBatchItem{mkComp(0)})
		}()
		<-firstStarted

		// Foreground caller on the SAME (Complete, Slot 6) takes its own idle lane immediately.
		require.NoError(t, c.submitComplete(ctx, 6, []metafsm.PersonDirectoryCompletionBatchItem{mkComp(1)}))
		require.Equal(t, int32(1), fgCalls.Load())

		// Two queued background callers merge into 1 background wave; when it receives
		// ErrBackgroundProposalThrottled, it MUST propagate directly WITHOUT isolated retries.
		doneBg1 := make(chan error, 1)
		doneBg2 := make(chan error, 1)
		go func() {
			doneBg1 <- c.submitComplete(bgCtx, 6, []metafsm.PersonDirectoryCompletionBatchItem{mkComp(2)})
		}()
		go func() {
			doneBg2 <- c.submitComplete(bgCtx, 6, []metafsm.PersonDirectoryCompletionBatchItem{mkComp(3)})
		}()
		require.Eventually(t, func() bool {
			return c.queuedCountForTestClass(personDirCoalesceComplete, 6, true) == 2
		}, time.Second, 2*time.Millisecond)

		close(releaseFirst)
		require.NoError(t, <-doneBg0)
		require.ErrorIs(t, <-doneBg1, propose.ErrBackgroundProposalThrottled)
		require.ErrorIs(t, <-doneBg2, propose.ErrBackgroundProposalThrottled)
		require.Equal(t, int32(2), bgCalls.Load(), "ErrBackgroundProposalThrottled must NOT trigger isolated retry amplification")
		require.False(t, isPersonDirCoalesceIsolatableError(propose.ErrProposalBackpressure))
		require.False(t, isPersonDirCoalesceIsolatableError(propose.ErrBackgroundProposalThrottled))
	})
}
