package cluster

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	"github.com/stretchr/testify/require"
)

type strictPresenceTokenCtx struct {
	mu       sync.Mutex
	parent   context.Context
	deadline time.Time
	err      error
	nextTok  uint64
	slots    [4]struct {
		tok uint64
		fn  func()
	}
	doneCh    chan struct{}
	doneCalls atomic.Int64
	installed atomic.Int64
	detached  atomic.Int64
}

func newStrictPresenceTokenCtx(parent context.Context, deadline time.Time) *strictPresenceTokenCtx {
	if parent == nil {
		parent = context.Background()
	}
	return &strictPresenceTokenCtx{parent: parent, deadline: deadline}
}

func (c *strictPresenceTokenCtx) Deadline() (time.Time, bool) {
	if c.deadline.IsZero() {
		return time.Time{}, false
	}
	return c.deadline, true
}

func (c *strictPresenceTokenCtx) Done() <-chan struct{} {
	c.doneCalls.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.doneCh == nil {
		c.doneCh = make(chan struct{})
		if c.err != nil {
			close(c.doneCh)
		}
	}
	return c.doneCh
}

func (c *strictPresenceTokenCtx) Err() error {
	c.mu.Lock()
	err := c.err
	c.mu.Unlock()
	if err != nil {
		return err
	}
	return c.parent.Err()
}

func (c *strictPresenceTokenCtx) Value(key any) any { return c.parent.Value(key) }

func (c *strictPresenceTokenCtx) InstallLocalTimerNotifyToken(notify func()) (<-chan struct{}, uint64, bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil || c.parent.Err() != nil {
		return nil, 0, false, true
	}
	for i := range c.slots {
		if c.slots[i].tok == 0 {
			c.nextTok++
			tok := c.nextTok
			c.slots[i].tok = tok
			c.slots[i].fn = notify
			c.installed.Add(1)
			return c.parent.Done(), tok, true, false
		}
	}
	return nil, 0, false, false
}

func (c *strictPresenceTokenCtx) DetachLocalTimerNotifyToken(tok uint64) {
	if tok == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.slots {
		if c.slots[i].tok == tok {
			c.slots[i].tok = 0
			c.slots[i].fn = nil
			c.detached.Add(1)
			return
		}
	}
}

func (c *strictPresenceTokenCtx) expire(err error) {
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return
	}
	c.err = err
	var fns [4]func()
	n := 0
	for i := range c.slots {
		if c.slots[i].fn != nil {
			fns[n] = c.slots[i].fn
			n++
		}
	}
	if c.doneCh != nil {
		close(c.doneCh)
	}
	c.mu.Unlock()
	for i := 0; i < n; i++ {
		fns[i]()
	}
}

// TestPresenceRemoteCoalesceZeroAllocOptContract verifies the failure modes of
// zero-Done() waiting, pooled zero-Done() batchCtx, and reusable per-peer flush
// timers in PresenceAuthorityClient remote micro-coalescing before implementation:
//  1. Concurrent coalesced waits on a context supporting InstallLocalTimerNotifyToken
//     (matching delivery's planDeadlineContext) MUST NOT call ctx.Done(), MUST
//     detach every installed token cleanly, and MUST wake immediately on token
//     expiry without disturbing live siblings.
//  2. The shared batchCtx passed to remote CallRPC for coalesced waves MUST
//     implement InstallLocalTimerNotifyToken/DetachLocalTimerNotifyToken, wake
//     waiters on all-cancel and on max-deadline expiry, and leave zero active
//     timers under testing/synctest without Close().
//  3. Alternating early-flush and timer-flush waves on a peer's reusable
//     flushTimer stay race-free and never stall or double-dispatch.
func TestPresenceRemoteCoalesceZeroAllocOptContract(t *testing.T) {
	t.Run("zero_done_materialization_with_local_timer_token_context", func(t *testing.T) {
		baseClient, baseNode, allGroups := setupThreeNodePresenceClient(t, 3, 4)
		node := newInterceptPresenceNode(baseNode)
		client := NewPresenceAuthorityClient(node, baseClient.local)
		defer client.Close()
		client.remoteCoalesceWindow = 10 * time.Millisecond
		client.remoteCoalesceMaxWaiters = 2

		var leader2Groups, leader3Groups []presence.EndpointLookupGroup
		for _, g := range allGroups {
			switch g.Target.LeaderNodeID {
			case 2:
				leader2Groups = append(leader2Groups, g)
			case 3:
				leader3Groups = append(leader3Groups, g)
			}
		}

		// Hold first call on leader 2 & leader 3 so subsequent callers enter coalescing.
		gate2Started := make(chan struct{})
		gate2Release := make(chan struct{})
		var gate2Once, rel2Once sync.Once
		closeRel2 := func() { rel2Once.Do(func() { close(gate2Release) }) }
		defer closeRel2()

		batch2Entered := make(chan struct{})
		batch2Release := make(chan struct{})
		var batch2Once, relBatch2Once sync.Once
		closeRelBatch2 := func() { relBatch2Once.Do(func() { close(batch2Release) }) }
		defer closeRelBatch2()

		var call2Seq atomic.Int32
		node.setHook(func(ctx context.Context, nodeID uint64, _ []byte) error {
			if nodeID != 2 {
				return nil
			}
			seq := call2Seq.Add(1)
			if seq == 1 {
				gate2Once.Do(func() { close(gate2Started) })
				select {
				case <-gate2Release:
				case <-ctx.Done():
					return ctx.Err()
				}
			} else if seq == 2 {
				batch2Once.Do(func() { close(batch2Entered) })
				select {
				case <-batch2Release:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		})

		doneFirst := make(chan struct{})
		go func() {
			defer close(doneFirst)
			res, _ := client.EndpointsByTargetsInto(context.Background(), leader2Groups[0:1], nil, nil)
			require.NoError(t, res[0].Err)
		}()
		<-gate2Started

		// Two callers coalesce into call #2 using strict token contexts.
		// Caller A will expire mid-flight via token callback; Caller B completes cleanly.
		ctxA := newStrictPresenceTokenCtx(context.Background(), time.Now().Add(5*time.Second))
		ctxB := newStrictPresenceTokenCtx(context.Background(), time.Now().Add(5*time.Second))

		doneA := make(chan []presence.EndpointLookupResult, 1)
		doneB := make(chan []presence.EndpointLookupResult, 1)
		go func() {
			res, _ := client.EndpointsByTargetsInto(ctxA, leader2Groups[1:2], nil, nil)
			doneA <- res
		}()
		go func() {
			// Caller B queries BOTH leader 2 and leader 3 under the same ctxB!
			both := []presence.EndpointLookupGroup{leader2Groups[2], leader3Groups[0]}
			res, _ := client.EndpointsByTargetsInto(ctxB, both, nil, nil)
			doneB <- res
		}()

		select {
		case <-batch2Entered:
		case <-time.After(2 * time.Second):
			t.Fatal("coalesced batch #2 did not enter CallRPC")
		}

		// Expire ctxA via token callback (without ever touching ctxA.Done()).
		expStart := time.Now()
		ctxA.expire(context.DeadlineExceeded)
		select {
		case resA := <-doneA:
			require.Less(t, time.Since(expStart), 100*time.Millisecond)
			require.Len(t, resA, 1)
			require.ErrorIs(t, resA[0].Err, context.DeadlineExceeded)
		case <-time.After(1 * time.Second):
			t.Fatal("expired strict token caller did not wake promptly")
		}

		closeRelBatch2()
		select {
		case resB := <-doneB:
			require.Len(t, resB, 2)
			require.NoError(t, resB[0].Err)
			require.NoError(t, resB[1].Err)
		case <-time.After(2 * time.Second):
			t.Fatal("live sibling B did not complete")
		}

		closeRel2()
		<-doneFirst

		require.Zero(t, ctxA.doneCalls.Load(), "coalesced waiter must not call ctx.Done() when InstallLocalTimerNotifyToken is supported")
		require.Zero(t, ctxB.doneCalls.Load(), "coalesced waiter must not call ctx.Done() when InstallLocalTimerNotifyToken is supported")
		require.Greater(t, ctxA.installed.Load(), int64(0), "expected InstallLocalTimerNotifyToken usage on ctxA")
		require.Equal(t, ctxA.installed.Load(), ctxA.detached.Load(), "ctxA token leak detected")
		require.Greater(t, ctxB.installed.Load(), int64(0), "expected InstallLocalTimerNotifyToken usage on ctxB")
		require.Equal(t, ctxB.installed.Load(), ctxB.detached.Load(), "ctxB token leak detected")
	})

	t.Run("batch_ctx_implements_local_timer_token_and_recycles_cleanly", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			baseClient, baseNode, allGroups := setupThreeNodePresenceClient(t, 2, 4)
			node := newInterceptPresenceNode(baseNode)
			client := NewPresenceAuthorityClient(node, baseClient.local)
			client.remoteCoalesceWindow = 4 * time.Millisecond
			client.remoteCoalesceMaxWaiters = 2

			var remoteGroups []presence.EndpointLookupGroup
			for _, g := range allGroups {
				if g.Target.LeaderNodeID == 2 {
					remoteGroups = append(remoteGroups, g)
				}
			}

			var callSeq atomic.Int32
			firstStarted := make(chan struct{})
			firstRelease := make(chan struct{})
			batch2TokenWoke := make(chan struct{})
			batch3TokenWoke := make(chan struct{})
			var sawTokenInterface atomic.Bool

			node.setHook(func(ctx context.Context, nodeID uint64, _ []byte) error {
				seq := callSeq.Add(1)
				switch seq {
				case 1:
					close(firstStarted)
					<-firstRelease
					return nil
				case 2, 3:
					lttn, ok := ctx.(interface {
						InstallLocalTimerNotifyToken(notify func()) (<-chan struct{}, uint64, bool, bool)
						DetachLocalTimerNotifyToken(uint64)
					})
					if !ok {
						return nil
					}
					sawTokenInterface.Store(true)
					woke := make(chan struct{}, 1)
					_, tok, installed, alreadyDone := lttn.InstallLocalTimerNotifyToken(func() {
						select {
						case woke <- struct{}{}:
						default:
						}
					})
					if alreadyDone {
						return ctx.Err()
					}
					if !installed {
						return ctx.Err()
					}
					defer lttn.DetachLocalTimerNotifyToken(tok)
					<-woke
					if seq == 2 {
						close(batch2TokenWoke)
					} else {
						close(batch3TokenWoke)
					}
					return ctx.Err()
				}
				return nil
			})

			var wg sync.WaitGroup
			wg.Add(1)
			go func() {
				defer wg.Done()
				res, _ := client.EndpointsByTargetsInto(context.Background(), remoteGroups[0:1], nil, nil)
				require.NoError(t, res[0].Err)
			}()
			<-firstStarted

			// Batch #2: both members have deadlines (50ms and 80ms) -> batchCtx must expire at 80ms via token!
			ctx2A, cancel2A := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel2A()
			ctx2B, cancel2B := context.WithTimeout(context.Background(), 80*time.Millisecond)
			defer cancel2B()
			wg.Add(2)
			go func() {
				defer wg.Done()
				res, _ := client.EndpointsByTargetsInto(ctx2A, remoteGroups[1:2], nil, nil)
				require.ErrorIs(t, res[0].Err, context.DeadlineExceeded)
			}()
			go func() {
				defer wg.Done()
				res, _ := client.EndpointsByTargetsInto(ctx2B, remoteGroups[2:3], nil, nil)
				require.ErrorIs(t, res[0].Err, context.DeadlineExceeded)
			}()

			synctest.Wait()
			time.Sleep(100 * time.Millisecond)
			synctest.Wait()
			<-batch2TokenWoke
			require.True(t, sawTokenInterface.Load(), "coalesced batchCtx must implement InstallLocalTimerNotifyToken")

			// Batch #3: both members explicitly cancel -> batchCtx token wakes immediately.
			ctx3A, cancel3A := context.WithCancel(context.Background())
			ctx3B, cancel3B := context.WithCancel(context.Background())
			wg.Add(2)
			go func() {
				defer wg.Done()
				res, _ := client.EndpointsByTargetsInto(ctx3A, remoteGroups[1:2], nil, nil)
				require.ErrorIs(t, res[0].Err, context.Canceled)
			}()
			go func() {
				defer wg.Done()
				res, _ := client.EndpointsByTargetsInto(ctx3B, remoteGroups[2:3], nil, nil)
				require.ErrorIs(t, res[0].Err, context.Canceled)
			}()

			synctest.Wait()
			cancel3A()
			cancel3B()
			synctest.Wait()
			<-batch3TokenWoke

			close(firstRelease)
			wg.Wait()

			// Without calling Close(), idle workers and stopped reusable timers must leave zero leaks.
			time.Sleep(presenceBucketWorkerIdleTTL + time.Second)
			synctest.Wait()
			require.Equal(t, int32(0), client.bucketWorkerActive.Load())
		})
	})

	t.Run("reusable_peer_flush_timer_handles_alternating_early_and_timeout_waves", func(t *testing.T) {
		baseClient, baseNode, allGroups := setupThreeNodePresenceClient(t, 2, 6)
		node := newInterceptPresenceNode(baseNode)
		client := NewPresenceAuthorityClient(node, baseClient.local)
		defer client.Close()
		client.remoteCoalesceWindow = 3 * time.Millisecond
		client.remoteCoalesceMaxWaiters = 4

		var remoteGroups []presence.EndpointLookupGroup
		for _, g := range allGroups {
			if g.Target.LeaderNodeID == 2 {
				remoteGroups = append(remoteGroups, g)
			}
		}

		// Alternate 4-caller early-flush waves and 2-caller timer-flush waves.
		for wave := 0; wave < 24; wave++ {
			nCallers := 4
			if wave%2 == 1 {
				nCallers = 2
			}
			var wg sync.WaitGroup
			for c := 0; c < nCallers; c++ {
				idx := c
				wg.Add(1)
				go func() {
					defer wg.Done()
					ctx := newStrictPresenceTokenCtx(context.Background(), time.Now().Add(2*time.Second))
					res, _ := client.EndpointsByTargetsInto(ctx, remoteGroups[idx:idx+1], nil, nil)
					require.Len(t, res, 1)
					require.NoError(t, res[0].Err)
					require.Equal(t, remoteGroups[idx].UIDs[0], res[0].Routes[0].UID)
					require.Zero(t, ctx.doneCalls.Load())
					require.Equal(t, ctx.installed.Load(), ctx.detached.Load())
				}()
			}
			wg.Wait()
		}
	})
}
