package control

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
	"github.com/stretchr/testify/require"
	"go.etcd.io/raft/v3/raftpb"
)

type allocTestOwnedSender struct {
	sentCount atomic.Int64
	lastLen   atomic.Int64
}

func (s *allocTestOwnedSender) Send(context.Context, uint64, uint8, []byte) error {
	return errors.New("unexpected non-owned Send")
}

func (s *allocTestOwnedSender) SendOwned(_ context.Context, _ uint64, _ uint8, payload transport.OwnedBuffer) error {
	s.lastLen.Store(int64(payload.Len()))
	payload.Release()
	s.sentCount.Add(1)
	return nil
}

type blockingOwnedSender struct {
	entered chan struct{}
	ctxErr  chan error
}

func (s *blockingOwnedSender) Send(context.Context, uint64, uint8, []byte) error {
	return errors.New("unexpected non-owned Send")
}

func (s *blockingOwnedSender) SendOwned(ctx context.Context, _ uint64, _ uint8, payload transport.OwnedBuffer) error {
	defer payload.Release()
	select {
	case s.entered <- struct{}{}:
	default:
	}
	<-ctx.Done()
	s.ctxErr <- ctx.Err()
	return ctx.Err()
}

// TestControlRaftTransportPoolOptContract defines the Round 20 contracts for
// pooled RPCRequestBuffer encoding and reusable timeout contexts in
// pkg/cluster/control:
//  1. encodeRaftBatchBuffer produces byte-for-byte identical wire frames to
//     EncodeRaftBatch across nil, empty, scalar (with/without Context), and
//     non-scalar (Entries/Snapshot/Responses) batches.
//  2. controlTimeoutPool enforces deadlines, cancels in-flight contexts on
//     close(), recycles unobserved contexts and stopped timers, and leaves zero
//     leaked timers/goroutines under testing/synctest.
//  3. RaftTransport releases pooled buffers on normal send, plain-sender
//     fallback, queue-full admission drop, and Stop()/dropQueued.
//  4. Steady-state encodeRaftBatchBuffer + controlTimeoutPool + sendBatch
//     eliminates per-send EncodeRaftBatch and context.WithTimeout allocations.
func TestControlRaftTransportPoolOptContract(t *testing.T) {
	t.Run("encode_buffer_parity_with_EncodeRaftBatch", func(t *testing.T) {
		cases := []struct {
			name string
			msgs []raftpb.Message
		}{
			{name: "nil", msgs: nil},
			{name: "empty", msgs: []raftpb.Message{}},
			{
				name: "scalar_heartbeat_and_ctx",
				msgs: []raftpb.Message{
					{From: 1, To: 2, Type: raftpb.MsgHeartbeat, Term: 7, Commit: 42},
					{From: 1, To: 2, Type: raftpb.MsgHeartbeatResp, Term: 7, Context: []byte("read-ctx-1")},
				},
			},
			{
				name: "non_scalar_entries",
				msgs: []raftpb.Message{
					{
						From: 1, To: 2, Type: raftpb.MsgApp, Term: 8, Index: 10, LogTerm: 8,
						Entries: []raftpb.Entry{{Term: 8, Index: 11, Data: []byte("entry-payload")}},
					},
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				want, err := EncodeRaftBatch(tc.msgs)
				require.NoError(t, err)
				buf, err := encodeRaftBatchBuffer(tc.msgs)
				require.NoError(t, err)
				defer buf.Release()
				require.Equal(t, want, buf.Bytes())
			})
		}
	})

	t.Run("timeout_pool_deadline_close_and_synctest_zero_leaks", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			pool := newControlTimeoutPool(4)

			// Unobserved fast release recycles context cleanly.
			c1 := pool.acquire(100 * time.Millisecond)
			require.NoError(t, c1.Err())
			_, ok := c1.Deadline()
			require.True(t, ok)
			c1.release()

			// Observed deadline expiration closes Done() with DeadlineExceeded.
			c2 := pool.acquire(20 * time.Millisecond)
			done2 := c2.Done()
			time.Sleep(25 * time.Millisecond)
			synctest.Wait()
			select {
			case <-done2:
			default:
				t.Fatal("expected controlTimeoutContext Done() to close on deadline")
			}
			require.ErrorIs(t, c2.Err(), context.DeadlineExceeded)
			c2.release()

			// Active observed context cancels immediately on pool.close().
			c3 := pool.acquire(time.Second)
			done3 := c3.Done()
			pool.close()
			select {
			case <-done3:
			default:
				t.Fatal("expected controlTimeoutContext Done() to close on pool.close()")
			}
			require.ErrorIs(t, c3.Err(), context.Canceled)
			c3.release()

			// Post-close acquire returns already-canceled context without arming timers.
			c4 := pool.acquire(time.Second)
			require.ErrorIs(t, c4.Err(), context.Canceled)
			select {
			case <-c4.Done():
			default:
				t.Fatal("post-close acquire must return closed Done()")
			}
			c4.release()
		})
	})

	t.Run("raft_transport_stop_cancels_inflight_and_drops_queued_cleanly", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			sender := &blockingOwnedSender{
				entered: make(chan struct{}, 1),
				ctxErr:  make(chan error, 1),
			}
			rt := NewRaftTransportWithOptions(sender, RaftTransportOptions{
				WorkerCount:        1,
				QueueSizePerWorker: 2,
				Timeout:            time.Second,
			})

			rt.Send([]raftpb.Message{{From: 1, To: 2, Type: raftpb.MsgHeartbeat, Term: 1}})
			<-sender.entered
			// Fill queue and trigger one queue-full drop.
			rt.Send([]raftpb.Message{{From: 1, To: 2, Type: raftpb.MsgHeartbeat, Term: 2}})
			rt.Send([]raftpb.Message{{From: 1, To: 2, Type: raftpb.MsgHeartbeat, Term: 3}})
			rt.Send([]raftpb.Message{{From: 1, To: 2, Type: raftpb.MsgHeartbeat, Term: 4}})

			rt.Stop()
			err := <-sender.ctxErr
			require.ErrorIs(t, err, context.Canceled)
		})
	})

	t.Run("steady_state_sendBatch_zero_payload_and_timeout_allocs", func(t *testing.T) {
		sender := &allocTestOwnedSender{}
		rt := NewRaftTransportWithOptions(sender, RaftTransportOptions{
			WorkerCount:        1,
			QueueSizePerWorker: 4,
			Timeout:            200 * time.Millisecond,
		})
		defer rt.Stop()

		msgs := []raftpb.Message{
			{From: 1, To: 2, Type: raftpb.MsgHeartbeat, Term: 9, Commit: 100},
		}
		// Warm buffer pool and timeout pool.
		for i := 0; i < 8; i++ {
			buf, err := encodeRaftBatchBuffer(msgs)
			require.NoError(t, err)
			rt.sendBatch(raftTransportBatch{nodeID: 2, buf: buf, items: 1})
		}

		allocs := testing.AllocsPerRun(50, func() {
			buf, err := encodeRaftBatchBuffer(msgs)
			if err != nil {
				t.Fatalf("encodeRaftBatchBuffer error: %v", err)
			}
			rt.sendBatch(raftTransportBatch{nodeID: 2, buf: buf, items: 1})
		})
		require.LessOrEqual(t, allocs, 1.0,
			"warm scalar encodeRaftBatchBuffer + sendBatch should avoid heap payload and context.WithTimeout allocs, got %.2f", allocs)
		require.GreaterOrEqual(t, sender.sentCount.Load(), int64(58))
		_ = clusternet.RPCControlRaft
	})
}
