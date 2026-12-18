package cluster

import (
	"context"
	"encoding/binary"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	clusterchannels "github.com/WuKongIM/WuKongIM/pkg/cluster/channels"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/propose"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	metafsm "github.com/WuKongIM/WuKongIM/pkg/slot/fsm"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/stretchr/testify/require"
)

type leaderCoalesceMockRuntime struct {
	mu        sync.Mutex
	calls     int
	onPropose func(call int, ctx context.Context, slotID multiraft.SlotID, hashSlot uint16, command []byte) (multiraft.Future, error)
}

func (r *leaderCoalesceMockRuntime) Propose(ctx context.Context, slotID multiraft.SlotID, payload []byte) (multiraft.Future, error) {
	r.mu.Lock()
	r.calls++
	call := r.calls
	fn := r.onPropose
	r.mu.Unlock()
	if len(payload) < slotProposalEnvelopeSize {
		return nil, metadb.ErrInvalidArgument
	}
	hashSlot := binary.BigEndian.Uint16(payload[:2])
	command := append([]byte(nil), payload[slotProposalEnvelopeSize:]...)
	if fn != nil {
		return fn(call, ctx, slotID, hashSlot, command)
	}
	return recordingSlotFuture{}, nil
}

func (r *leaderCoalesceMockRuntime) Status(slotID multiraft.SlotID) (multiraft.Status, error) {
	return multiraft.Status{SlotID: slotID, Role: multiraft.RoleLeader}, nil
}

func (r *leaderCoalesceMockRuntime) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

type blockingSlotFuture struct {
	release <-chan struct{}
	result  multiraft.Result
	err     error
}

func (f blockingSlotFuture) Wait(ctx context.Context) (multiraft.Result, error) {
	select {
	case <-f.release:
		return f.result, f.err
	case <-ctx.Done():
		return multiraft.Result{}, ctx.Err()
	}
}

func newTestLeaderProposerWithCoalescer(t *testing.T, rt defaultSlotRuntime, observer clusterchannels.MetaCreateObserver) defaultSlotProposer {
	t.Helper()
	base := defaultSlotProposer{
		runtime:            rt,
		metaCreateObserver: observer,
	}
	coalescer := newPersonDirectorySlotCoalescer(
		func(ctx context.Context, req ProposeRequest) error {
			_, err := base.propose(ctx, req.Target.SlotID, propose.EncodePayload(req.Target.HashSlot, req.Command), false)
			return err
		},
	)
	t.Cleanup(coalescer.Close)
	base.leaderCoalescer = coalescer
	return base
}

// TestSlotLeaderPersonDirectoryProposeCoalescerOptContract defines all failure
// modes for single-point cross-node Slot-leader coalescing:
//  1. Idle fast path & bypass: non-person-directory commands and ProposeResult
//     bypass leaderCoalescer completely without queueing or waiting behind
//     in-flight person-directory proposals.
//  2. Cross-node Admit coalescing + exact MetaCreate accounting (zero shattering):
//     concurrent local and ForwardHandler AdmitPersonDirectoryTaskBatch
//     proposals targeting the same busy Slot queue without shattering and merge
//     into ONE canonical runtime.Propose on leader handoff, recording exact 1:1
//     Created and AlreadyExisting outcomes across all merged items.
//  3. Cross-node Membership coalescing: concurrent local and forwarded
//     EnsureUserChannelMembershipBatch proposals targeting the same busy Slot
//     merge into ONE canonical Raft entry containing every node's items.
//  4. Single-point coalescing (no double-hop): when Node has an active
//     defaultSlotLeaderCoalescer, runPersonDirectoryProposal skips origin
//     serialization so concurrent callers coalesce ONCE at the Slot leader
//     rather than waiting twice across origin and leader.
//  5. Malformed command fallback: invalid bytes matching a person-directory
//     command header fall back cleanly to direct propose without panicking or
//     hiding errors.
func TestSlotLeaderPersonDirectoryProposeCoalescerOptContract(t *testing.T) {
	t.Run("non_person_dir_and_propose_result_bypass_leader_coalescer", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		firstStarted := make(chan struct{})
		releaseFirst := make(chan struct{})
		var firstHeld atomic.Bool

		rt := &leaderCoalesceMockRuntime{
			onPropose: func(_ int, _ context.Context, _ multiraft.SlotID, _ uint16, command []byte) (multiraft.Future, error) {
				if metafsm.ClassifyPersonDirectoryBatchCommand(command) == metafsm.PersonDirectoryBatchCommandComplete &&
					firstHeld.CompareAndSwap(false, true) {
					close(firstStarted)
					return blockingSlotFuture{release: releaseFirst}, nil
				}
				return recordingSlotFuture{data: []byte("ok")}, nil
			},
		}
		leader := newTestLeaderProposerWithCoalescer(t, rt, nil)

		ch0 := channelid.EncodePersonChannel("byp-a0", "byp-b0")
		compCmd, err := metafsm.EncodeCompletePersonDirectoryTaskBatchCommandChecked([]metafsm.PersonDirectoryCompletionBatchItem{
			{HashSlot: 7, ChannelID: ch0, ChannelType: 1, Generation: 1},
		})
		require.NoError(t, err)

		done0 := make(chan error, 1)
		go func() {
			done0 <- leader.Propose(ctx, 7, propose.EncodePayload(7, compCmd))
		}()
		<-firstStarted

		// Non-person-directory command bypasses leaderCoalescer immediately.
		require.NoError(t, leader.Propose(ctx, 7, propose.EncodePayload(7, metafsm.EncodeNoopCommand())))
		// ProposeResult (wantResult=true) bypasses leaderCoalescer immediately even for person-directory command.
		got, err := leader.ProposeResult(ctx, 7, propose.EncodePayload(7, compCmd))
		require.NoError(t, err)
		require.Equal(t, []byte("ok"), got)

		close(releaseFirst)
		require.NoError(t, <-done0)
		require.Equal(t, 3, rt.callCount())
	})

	t.Run("merges_local_and_forwarded_admit_into_single_wave_with_exact_meta_create_accounting", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		firstStarted := make(chan struct{})
		releaseFirst := make(chan struct{})
		var firstHeld atomic.Bool
		var wave2DecodedItems atomic.Int32

		rt := &leaderCoalesceMockRuntime{
			onPropose: func(_ int, _ context.Context, _ multiraft.SlotID, _ uint16, command []byte) (multiraft.Future, error) {
				items, err := metafsm.DecodeAdmitPersonDirectoryTaskBatchItems(command)
				if err != nil {
					return nil, err
				}
				results := make([]metafsm.CreateChannelRuntimeMetaBatchResult, len(items))
				for i, item := range items {
					results[i] = metafsm.CreateChannelRuntimeMetaBatchResult{
						HashSlot:    item.HashSlot,
						ChannelID:   item.Task.ChannelID,
						ChannelType: item.Task.ChannelType,
						Created:     i%2 == 0,
					}
				}
				encodedRes := metafsm.EncodeCreateChannelRuntimeMetaBatchResult(results)
				if firstHeld.CompareAndSwap(false, true) {
					close(firstStarted)
					return blockingSlotFuture{
						release: releaseFirst,
						result:  multiraft.Result{Data: encodedRes},
					}, nil
				}
				wave2DecodedItems.Store(int32(len(items)))
				return recordingSlotFuture{data: encodedRes}, nil
			},
		}
		observer := &recordingMetaCreateObserver{}
		leader := newTestLeaderProposerWithCoalescer(t, rt, observer)
		forwardHandler := propose.NewForwardHandler(leader)

		mkAdmitCmd := func(idx int) []byte {
			chID := channelid.EncodePersonChannel(fmt.Sprintf("ldr-a%d", idx), fmt.Sprintf("ldr-b%d", idx))
			cmd, err := metafsm.EncodeAdmitPersonDirectoryTaskBatchCommandChecked([]metafsm.PersonDirectoryAdmissionBatchItem{{
				HashSlot: 12,
				Task:     metadb.PersonDirectoryTask{ChannelID: chID, ChannelType: 1, CreatedAt: 1},
				RuntimeMeta: metadb.ChannelRuntimeMeta{
					ChannelID: chID, ChannelType: 1, ChannelEpoch: 1, LeaderEpoch: 1,
					Leader: 1, Replicas: []uint64{1, 2, 3}, ISR: []uint64{1, 2, 3}, MinISR: 2, Status: 2,
				},
			}})
			require.NoError(t, err)
			return cmd
		}

		// Wave 1 enters idle fast path and blocks.
		done0 := make(chan error, 1)
		go func() {
			done0 <- leader.Propose(ctx, 12, propose.EncodePayload(12, mkAdmitCmd(0)))
		}()
		<-firstStarted

		// Simulate 1 local proposal + 2 remote forwarded proposals arriving concurrently
		// on Slot 12 while Wave 1 is in flight.
		var wg sync.WaitGroup
		errs := make([]error, 3)
		wg.Add(3)
		go func() {
			defer wg.Done()
			errs[0] = leader.Propose(ctx, 12, propose.EncodePayload(12, mkAdmitCmd(1)))
		}()
		for remoteIdx := 1; remoteIdx <= 2; remoteIdx++ {
			pos := remoteIdx
			cmd := mkAdmitCmd(remoteIdx + 1)
			fwdBytes, err := propose.EncodeForwardRequest(propose.ForwardRequest{
				SlotID:   12,
				HashSlot: 12,
				Payload:  propose.EncodePayload(12, cmd),
			})
			require.NoError(t, err)
			go func() {
				defer wg.Done()
				_, errs[pos] = forwardHandler.HandleRPC(ctx, fwdBytes)
			}()
		}

		require.Eventually(t, func() bool {
			return leader.leaderCoalescer.queuedCountForTest(personDirCoalesceAdmit, 12) == 3
		}, time.Second, 2*time.Millisecond)
		// Single-in-flight leader handoff must NOT shatter into extra concurrent proposals.
		time.Sleep(15 * time.Millisecond)
		require.Equal(t, 1, rt.callCount(), "leader coalescer must keep exactly 1 in-flight Admit wave per Slot")

		close(releaseFirst)
		wg.Wait()
		require.NoError(t, <-done0)
		for i, err := range errs {
			require.NoError(t, err, "wave2 caller[%d] error", i)
		}
		require.Equal(t, 2, rt.callCount(), "1 local + 2 forwarded Admit callers must coalesce into ONE single Raft proposal (total=2)")
		require.Equal(t, int32(3), wave2DecodedItems.Load(), "merged Raft proposal must carry all 3 cross-node Admit items")

		// Verify exact 1:1 authoritative MetaCreate accounting across all 4 items (1 in Wave 1 + 3 in Wave 2).
		require.Len(t, observer.events, 4, "metaCreateObserver must record exactly 1 event per admitted channel across merged waves")
		for _, ev := range observer.events {
			require.Equal(t, uint32(12), ev.slotID)
			require.NotEqual(t, clusterchannels.MetaCreateError, ev.result)
		}
	})

	t.Run("merges_local_and_forwarded_membership_into_single_raft_proposal", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		firstStarted := make(chan struct{})
		releaseFirst := make(chan struct{})
		var firstHeld atomic.Bool
		var mergedCount atomic.Int32

		rt := &leaderCoalesceMockRuntime{
			onPropose: func(_ int, _ context.Context, _ multiraft.SlotID, _ uint16, command []byte) (multiraft.Future, error) {
				if firstHeld.CompareAndSwap(false, true) {
					close(firstStarted)
					return blockingSlotFuture{release: releaseFirst}, nil
				}
				items, err := metafsm.DecodeEnsureUserChannelMembershipBatchItems(command)
				if err != nil {
					return nil, err
				}
				mergedCount.Store(int32(len(items)))
				return recordingSlotFuture{}, nil
			},
		}
		leader := newTestLeaderProposerWithCoalescer(t, rt, nil)
		forwardHandler := propose.NewForwardHandler(leader)

		mkMemCmd := func(idx int) []byte {
			u1 := fmt.Sprintf("lu-%02d", idx)
			u2 := fmt.Sprintf("lv-%02d", idx)
			chID := channelid.EncodePersonChannel(u1, u2)
			cmd, err := metafsm.EncodeEnsureUserChannelMembershipBatchCommandChecked([]metafsm.UserChannelMembershipBatchItem{{
				HashSlot: 9,
				Membership: metadb.UserChannelMembership{
					UID: u1, ChannelID: chID, ChannelType: 1, JoinSeq: 1, SourceVersion: 1, UpdatedAt: 1,
				},
			}})
			require.NoError(t, err)
			return cmd
		}

		done0 := make(chan error, 1)
		go func() {
			done0 <- leader.Propose(ctx, 9, propose.EncodePayload(9, mkMemCmd(0)))
		}()
		<-firstStarted

		var wg sync.WaitGroup
		errs := make([]error, 3)
		wg.Add(3)
		go func() {
			defer wg.Done()
			errs[0] = leader.Propose(ctx, 9, propose.EncodePayload(9, mkMemCmd(1)))
		}()
		for remoteIdx := 1; remoteIdx <= 2; remoteIdx++ {
			pos := remoteIdx
			fwdBytes, err := propose.EncodeForwardRequest(propose.ForwardRequest{
				SlotID:   9,
				HashSlot: 9,
				Payload:  propose.EncodePayload(9, mkMemCmd(remoteIdx+1)),
			})
			require.NoError(t, err)
			go func() {
				defer wg.Done()
				_, errs[pos] = forwardHandler.HandleRPC(ctx, fwdBytes)
			}()
		}
		require.Eventually(t, func() bool {
			return leader.leaderCoalescer.queuedCountForTest(personDirCoalesceMembership, 9) == 3
		}, time.Second, 2*time.Millisecond)

		close(releaseFirst)
		wg.Wait()
		require.NoError(t, <-done0)
		for i, err := range errs {
			require.NoError(t, err, "caller[%d] error", i)
		}
		require.Equal(t, 2, rt.callCount(), "1 local + 2 forwarded membership batches must coalesce into ONE single Raft proposal")
		require.Equal(t, int32(3), mergedCount.Load(), "merged Raft proposal must contain all 3 nodes' membership items")
	})

	t.Run("node_skips_origin_coalescer_when_leader_coalescer_active", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		var originCalls atomic.Int32
		var directCalls atomic.Int32
		proposer := &stubProposer{
			proposeFn: func(_ context.Context, _ propose.Request) error {
				directCalls.Add(1)
				return nil
			},
		}
		node := &Node{
			proposer: proposer,
		}
		node.started.Store(true)
		originCoalescer := newPersonDirectorySlotCoalescer(func(ctx context.Context, req ProposeRequest) error {
			originCalls.Add(1)
			return node.Propose(ctx, req)
		})
		t.Cleanup(originCoalescer.Close)
		node.personDirCoalescer.Store(originCoalescer)

		chID := channelid.EncodePersonChannel("sp-a", "sp-b")
		item := metafsm.PersonDirectoryCompletionBatchItem{HashSlot: 4, ChannelID: chID, ChannelType: 1, Generation: 1}
		cmd, err := metafsm.EncodeCompletePersonDirectoryTaskBatchCommandChecked([]metafsm.PersonDirectoryCompletionBatchItem{item})
		require.NoError(t, err)
		prop := personDirectoryProposal{
			slotID:      4,
			hashSlot:    4,
			command:     cmd,
			kind:        personDirCoalesceComplete,
			completions: []metafsm.PersonDirectoryCompletionBatchItem{item},
		}

		// Without defaultSlotLeaderCoalescer, Node falls back to origin personDirCoalescer.
		require.NoError(t, node.runPersonDirectoryProposal(ctx, prop))
		require.Equal(t, int32(1), originCalls.Load())
		require.Equal(t, int32(1), directCalls.Load())

		// With active defaultSlotLeaderCoalescer, Node bypasses origin personDirCoalescer
		// so proposals coalesce ONCE at the authoritative Slot leader without double-hop wait.
		leaderCoalescer := newPersonDirectorySlotCoalescer(func(_ context.Context, _ ProposeRequest) error { return nil })
		t.Cleanup(leaderCoalescer.Close)
		node.defaultSlotLeaderCoalescer.Store(leaderCoalescer)

		require.NoError(t, node.runPersonDirectoryProposal(ctx, prop))
		require.Equal(t, int32(1), originCalls.Load(), "origin coalescer must be bypassed when leader coalescer is active")
		require.Equal(t, int32(2), directCalls.Load())
	})

	t.Run("malformed_command_falls_back_cleanly_while_busy", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		firstStarted := make(chan struct{})
		releaseFirst := make(chan struct{})
		var firstHeld atomic.Bool

		rt := &leaderCoalesceMockRuntime{
			onPropose: func(_ int, _ context.Context, _ multiraft.SlotID, _ uint16, _ []byte) (multiraft.Future, error) {
				if firstHeld.CompareAndSwap(false, true) {
					close(firstStarted)
					return blockingSlotFuture{release: releaseFirst}, nil
				}
				return recordingSlotFuture{}, nil
			},
		}
		leader := newTestLeaderProposerWithCoalescer(t, rt, nil)

		ch0 := channelid.EncodePersonChannel("bad-a0", "bad-b0")
		validCmd, err := metafsm.EncodeCompletePersonDirectoryTaskBatchCommandChecked([]metafsm.PersonDirectoryCompletionBatchItem{
			{HashSlot: 3, ChannelID: ch0, ChannelType: 1, Generation: 1},
		})
		require.NoError(t, err)

		done0 := make(chan error, 1)
		go func() {
			done0 <- leader.Propose(ctx, 3, propose.EncodePayload(3, validCmd))
		}()
		<-firstStarted

		// Header matches cmdTypeCompletePersonDirectoryTaskBatch (version 1, type 65) with truncated body.
		malformed := []byte{1, 65, 0xff, 0x01}
		err = leader.Propose(ctx, 3, propose.EncodePayload(3, malformed))
		require.NoError(t, err)

		close(releaseFirst)
		require.NoError(t, <-done0)
		require.Equal(t, 2, rt.callCount())
	})
}

type stubProposer struct {
	proposeFn func(context.Context, propose.Request) error
}

func (s *stubProposer) Propose(ctx context.Context, req propose.Request) error {
	return s.proposeFn(ctx, req)
}
