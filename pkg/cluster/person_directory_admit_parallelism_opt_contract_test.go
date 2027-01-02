package cluster

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/propose"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/stretchr/testify/require"
)

type countingStubProposer struct {
	fn func(context.Context, propose.Request) error
}

func (p countingStubProposer) Propose(ctx context.Context, req propose.Request) error {
	return p.fn(ctx, req)
}

// TestPersonDirectoryAdmitParallelismOptContract locks:
//  1. Unbudgeted Admit waves (submitPersonDirectoryProposalWaves without
//     personDirectoryProposalBudgetKey) fan out across all 12 physical Slots in
//     one parallel wave instead of serializing Slots 11-12 behind a 10-worker cap.
//  2. Concurrency stays strictly bounded at maxPersonDirectoryAdmitConcurrency (16)
//     even when > 16 Slot proposals are submitted.
//  3. Membership waves keep maxPersonDirectoryProposalConcurrency == 10 so
//     TestDirectoryReadySharesMembershipProposalBudget remains unchanged.
//  4. Single-Slot failure and cancellation preserve aligned results and leave
//     zero leaked managed goroutines.
func TestPersonDirectoryAdmitParallelismOptContract(t *testing.T) {
	require.Equal(t, 10, maxPersonDirectoryProposalConcurrency)
	require.Equal(t, 16, maxPersonDirectoryAdmitConcurrency)

	t.Run("twelve_slots_execute_in_one_parallel_wave", func(t *testing.T) {
		reg := goruntimeregistry.New()
		var active, peak atomic.Int32
		allTwelve := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once

		node := &Node{
			cfg: Config{Goroutines: reg},
			proposer: countingStubProposer{fn: func(ctx context.Context, _ propose.Request) error {
				cur := active.Add(1)
				defer active.Add(-1)
				for old := peak.Load(); cur > old && !peak.CompareAndSwap(old, cur); old = peak.Load() {
				}
				if cur == 12 {
					once.Do(func() { close(allTwelve) })
				}
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}},
		}
		node.started.Store(true)

		proposals := make([]personDirectoryProposal, 12)
		for i := range proposals {
			proposals[i] = personDirectoryProposal{
				slotID:   uint32(i + 1),
				hashSlot: uint16(i),
				command:  []byte{byte(i + 1)},
				indices:  []int{i},
			}
		}

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		errs := make([]error, 12)
		done := make(chan struct{})
		go func() {
			defer close(done)
			node.submitPersonDirectoryProposalWaves(ctx, proposals, func(index int, err error) {
				errs[index] = err
			})
		}()

		select {
		case <-allTwelve:
		case <-ctx.Done():
			close(release)
			<-done
			t.Fatalf("12-Slot Admit wave only reached peak concurrency %d (want 12 in one parallel wave)", peak.Load())
		}
		close(release)
		<-done
		for i, err := range errs {
			require.NoError(t, err, "slot[%d]", i)
		}
		require.Equal(t, int32(12), peak.Load())
		require.Zero(t, reg.Snapshot().ManagedTotal)
	})

	t.Run("bounded_at_sixteen_and_isolates_single_slot_failure", func(t *testing.T) {
		reg := goruntimeregistry.New()
		var active, peak atomic.Int32
		boom := errors.New("slot-7-failed")
		release := make(chan struct{})
		hitCap := make(chan struct{})
		var once sync.Once

		node := &Node{
			cfg: Config{Goroutines: reg},
			proposer: countingStubProposer{fn: func(ctx context.Context, req propose.Request) error {
				cur := active.Add(1)
				defer active.Add(-1)
				for old := peak.Load(); cur > old && !peak.CompareAndSwap(old, cur); old = peak.Load() {
				}
				if cur == int32(maxPersonDirectoryAdmitConcurrency) {
					once.Do(func() { close(hitCap) })
				}
				select {
				case <-release:
				case <-ctx.Done():
					return ctx.Err()
				}
				if req.Target.SlotID == 7 {
					return boom
				}
				return nil
			}},
		}
		node.started.Store(true)

		proposals := make([]personDirectoryProposal, 24)
		for i := range proposals {
			proposals[i] = personDirectoryProposal{
				slotID:   uint32(i + 1),
				hashSlot: uint16(i),
				command:  []byte{byte(i + 1)},
				indices:  []int{i},
			}
		}

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		errs := make([]error, len(proposals))
		done := make(chan struct{})
		go func() {
			defer close(done)
			node.submitPersonDirectoryProposalWaves(ctx, proposals, func(index int, err error) {
				errs[index] = err
			})
		}()

		select {
		case <-hitCap:
		case <-ctx.Done():
			close(release)
			<-done
			t.Fatalf("24-Slot wave peak=%d, want %d", peak.Load(), maxPersonDirectoryAdmitConcurrency)
		}
		time.Sleep(15 * time.Millisecond)
		require.Equal(t, int32(maxPersonDirectoryAdmitConcurrency), peak.Load(), "must not exceed 16 concurrent proposals")
		close(release)
		<-done

		for i, err := range errs {
			if i == 6 {
				require.ErrorIs(t, err, boom)
			} else {
				require.NoError(t, err, "slot[%d]", i)
			}
		}
		require.Zero(t, reg.Snapshot().ManagedTotal)
	})

	t.Run("completion_and_membership_waves_stay_bounded_at_ten", func(t *testing.T) {
		for _, kind := range []personDirCoalesceKind{personDirCoalesceComplete, personDirCoalesceMembership} {
			reg := goruntimeregistry.New()
			var active, peak atomic.Int32
			release := make(chan struct{})
			hitTen := make(chan struct{})
			var once sync.Once

			node := &Node{
				cfg: Config{Goroutines: reg},
				proposer: countingStubProposer{fn: func(ctx context.Context, _ propose.Request) error {
					cur := active.Add(1)
					defer active.Add(-1)
					for old := peak.Load(); cur > old && !peak.CompareAndSwap(old, cur); old = peak.Load() {
					}
					if cur == int32(maxPersonDirectoryProposalConcurrency) {
						once.Do(func() { close(hitTen) })
					}
					select {
					case <-release:
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				}},
			}
			node.started.Store(true)

			proposals := make([]personDirectoryProposal, 16)
			for i := range proposals {
				proposals[i] = personDirectoryProposal{
					slotID:   uint32(i + 1),
					hashSlot: uint16(i),
					command:  []byte{byte(i + 1)},
					indices:  []int{i},
					kind:     kind,
				}
			}

			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			errs := make([]error, len(proposals))
			done := make(chan struct{})
			go func() {
				defer close(done)
				node.submitPersonDirectoryProposalWaves(ctx, proposals, func(index int, err error) {
					errs[index] = err
				})
			}()

			select {
			case <-hitTen:
			case <-ctx.Done():
				close(release)
				<-done
				t.Fatalf("kind=%d only reached peak %d, want %d", kind, peak.Load(), maxPersonDirectoryProposalConcurrency)
			}
			time.Sleep(15 * time.Millisecond)
			require.Equal(t, int32(maxPersonDirectoryProposalConcurrency), peak.Load(), "kind=%d must stay bounded at 10 concurrent proposals", kind)
			close(release)
			<-done
			for i, err := range errs {
				require.NoError(t, err, "slot[%d]", i)
			}
			require.Zero(t, reg.Snapshot().ManagedTotal)
		}
	})
}
