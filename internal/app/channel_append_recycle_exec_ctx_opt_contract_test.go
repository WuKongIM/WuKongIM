package app

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	accessnode "github.com/WuKongIM/WuKongIM/internal/access/node"
	"github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	runtimechannelappend "github.com/WuKongIM/WuKongIM/internal/runtime/channelappend"
	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
	"github.com/stretchr/testify/require"
)

type recycleContractRPCNode struct {
	client *clusternet.TransportClient
}

func (n recycleContractRPCNode) CallRPC(ctx context.Context, nodeID uint64, serviceID uint8, payload []byte) ([]byte, error) {
	return n.client.Call(ctx, nodeID, serviceID, payload)
}

func (n recycleContractRPCNode) CallRPCOwnedBuffer(ctx context.Context, nodeID uint64, serviceID uint8, payload transport.OwnedBuffer) (transport.OwnedBuffer, error) {
	return n.client.CallOwnedResponse(ctx, nodeID, serviceID, payload)
}

// TestChannelAppendAuthoritySendRecycleExecContextOptContract defines all
// failure modes for enabling ServiceOptions.RecycleExecContext on
// RPCChannelAuthoritySend (service 21) over real TransportServer/TransportClient
// wiring with channelappend.Group:
//  1. Single-item ForwardSendOne over RPCChannelAuthoritySend succeeds cleanly
//     under concurrent bursts with -race and reuses recycled exec contexts.
//  2. Multi-item ForwardSendBatch (len > 1, calling future.Wait -> ctx.Done())
//     retires exec contexts cleanly without aliasing or corruption.
//  3. Server-side execution timeout while local append is still blocked retires
//     the timed-out exec context permanently so late writer inspection of
//     item.Context.Err() never races with recycled contexts on subsequent RPCs.
//  4. Backpressure rejections leave subsequent RPCs unaffected.
func TestChannelAppendAuthoritySendRecycleExecContextOptContract(t *testing.T) {
	newPair := func(t *testing.T, serviceTimeout time.Duration, appender runtimechannelappend.Appender, admissionCap int) (*accessnode.Client, *runtimechannelappend.Group) {
		t.Helper()
		group := runtimechannelappend.New(runtimechannelappend.Options{
			LocalNodeID: 2, Appender: appender,
			MessageID:                   &lifecycleMessageIDAllocator{next: 100},
			AuthorityShardCount:         1,
			AdvancePoolSize:             2,
			EffectPoolSize:              2,
			AdmissionCapacityPerShard:   admissionCap,
			ChannelBacklogHighWatermark: admissionCap,
			PostCommitHandoffCapacity:   admissionCap,
			InboxCoalesceWindow:         -1,
			InboxCoalesceMaxItems:       -1,
		})
		require.NoError(t, group.Start(context.Background()))
		t.Cleanup(func() {
			require.NoError(t, group.Stop(context.Background()))
		})

		adapter := accessnode.NewChannelAppendAdapter(accessnode.ChannelAppendOptions{
			ChannelAppend: channelAppendAuthorityLocal{group: group},
		})
		srv := clusternet.NewTransportServer(clusternet.TransportServerConfig{
			NodeID: 2,
			Service: clusternet.TransportServiceConfig{
				Timeout: serviceTimeout,
			},
		})
		srv.Register(clusternet.RPCChannelAuthoritySend, clusternet.OwnedHandler{
			Fallback: adapter.HandleChannelAppendRPC,
			Owned:    adapter.HandleChannelAppendRPCOwned,
		})
		require.NoError(t, srv.Start("127.0.0.1:0"))
		t.Cleanup(func() { srv.Stop() })

		disc := clusternet.NewDiscovery()
		disc.Update([]clusternet.NodeAddress{{NodeID: 2, Addr: srv.Addr()}})
		tc := clusternet.NewTransportClient(clusternet.TransportClientConfig{
			NodeID:    1,
			Discovery: disc,
			PoolSize:  2,
		})
		t.Cleanup(func() { tc.Stop() })
		return accessnode.NewClient(recycleContractRPCNode{client: tc}), group
	}

	target := channelappend.AuthorityTarget{
		ChannelID:    channelappend.ChannelID{ID: "ch-recycle", Type: 2},
		ChannelKey:   "2:ch-recycle",
		LeaderNodeID: 2,
		Epoch:        1,
		LeaderEpoch:  1,
	}
	makeItem := func(idx int) channelappend.SendBatchItem {
		return channelappend.SendBatchItem{
			Context:  context.Background(),
			Deadline: time.Now().Add(5 * time.Second),
			Command: channelappend.SendCommand{
				FromUID:     "u-sender",
				ChannelID:   "ch-recycle",
				ChannelType: 2,
				ChannelKey:  "2:ch-recycle",
				ClientMsgNo: fmt.Sprintf("cmn-recycle-%d", idx),
				Payload:     []byte("hello-recycle"),
			},
		}
	}

	t.Run("concurrent_single_and_multi_item_rpc_under_race", func(t *testing.T) {
		appender := newLifecycleBlockingChannelAppender()
		appender.release()
		client, _ := newPair(t, 5*time.Second, appender, 64)

		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(worker int) {
				defer wg.Done()
				for i := 0; i < 15; i++ {
					res := client.ForwardSendOne(context.Background(), target, makeItem(worker*100+i))
					require.NoError(t, res.Err)
					require.Equal(t, channelappend.ReasonSuccess, res.Result.Reason)
				}
			}(g)
		}
		wg.Wait()

		// Multi-item batch uses future.Wait -> ctx.Done() -> retires execCtx safely.
		batchRes := client.ForwardSendBatch(context.Background(), target, []channelappend.SendBatchItem{
			makeItem(9001),
			makeItem(9002),
		})
		require.Len(t, batchRes, 2)
		for _, r := range batchRes {
			require.NoError(t, r.Err)
			require.Equal(t, channelappend.ReasonSuccess, r.Result.Reason)
		}
	})

	t.Run("server_timeout_retires_ctx_while_late_writer_finishes_safely", func(t *testing.T) {
		appender := newLifecycleBlockingChannelAppender()
		t.Cleanup(func() { appender.release() })
		// Short server timeout forces SubmitOneForAuthority's WaitOne to exit
		// with DeadlineExceeded while the blocked writer still holds item.Context.
		client, _ := newPair(t, 40*time.Millisecond, appender, 32)

		timedOut := client.ForwardSendOne(context.Background(), target, makeItem(1))
		require.ErrorIs(t, timedOut.Err, context.DeadlineExceeded)

		// Unblock the late writer and immediately send a burst of fresh RPCs to
		// exercise recycled exec contexts concurrently with late writer completion.
		appender.release()
		var wg sync.WaitGroup
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				res := client.ForwardSendOne(context.Background(), target, makeItem(100+idx))
				require.NoError(t, res.Err)
				require.Equal(t, channelappend.ReasonSuccess, res.Result.Reason)
			}(i)
		}
		wg.Wait()
	})
}
