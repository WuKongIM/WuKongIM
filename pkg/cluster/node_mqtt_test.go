package cluster

import (
	"context"
	"errors"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	slotproxy "github.com/WuKongIM/WuKongIM/pkg/slot/proxy"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
	"github.com/stretchr/testify/require"
)

func TestMQTTMetadataNodeForegroundGates(t *testing.T) {
	ctx := context.Background()
	var absent *Node
	maintenance := &Node{}
	maintenance.started.Store(true)
	maintenance.maintenance.Store(true)
	for _, tc := range []struct {
		node *Node
		err  error
	}{{absent, ErrNotStarted}, {&Node{}, ErrNotStarted}, {maintenance, ErrMaintenance}} {
		_, err := tc.node.ReadMQTT(ctx, metadb.MQTTRead{})
		require.ErrorIs(t, err, tc.err)
		_, err = tc.node.GetChannelRuntimeMetaFresh(ctx, "ch-1", 1)
		require.ErrorIs(t, err, tc.err)
		_, err = tc.node.ReadMQTTRecovery(ctx, 0, metadb.MQTTRead{})
		require.ErrorIs(t, err, tc.err)
		_, err = tc.node.CompareAndSwapMQTTSession(ctx, 0, metadb.MQTTSession{})
		require.ErrorIs(t, err, tc.err)
		_, err = tc.node.ApplyMQTTLifecycle(ctx, metadb.MQTTLifecycleMutation{})
		require.ErrorIs(t, err, tc.err)
		_, err = tc.node.BuildMQTTReclamationIndex(ctx, 0)
		require.ErrorIs(t, err, tc.err)
		_, err = tc.node.ReclaimMQTTSession(ctx, metadb.MQTTSessionReclamation{})
		require.ErrorIs(t, err, tc.err)
		_, err = tc.node.MutateMQTTSubscription(ctx, metadb.MQTTSubscriptionMutation{})
		require.ErrorIs(t, err, tc.err)
		_, err = tc.node.MutateMQTTDeliveryCursor(ctx, metadb.MQTTDeliveryCursorMutation{})
		require.ErrorIs(t, err, tc.err)
		_, err = tc.node.MutateMQTTWindow(ctx, metadb.MQTTWindowMutation{})
		require.ErrorIs(t, err, tc.err)
		_, err = tc.node.CompareAndSwapMQTTSourceBinding(ctx, 0, metadb.MQTTSourceBinding{})
		require.ErrorIs(t, err, tc.err)
		_, err = tc.node.CompareAndSwapMQTTInboxAdmission(ctx, 0, metadb.MQTTInboxAdmission{})
		require.ErrorIs(t, err, tc.err)
		_, err = tc.node.CompareAndSwapMQTTWill(ctx, 0, metadb.MQTTWill{})
		require.ErrorIs(t, err, tc.err)
	}
}

func TestMQTTMetadataNodeRereadsAfterOneStaleRoute(t *testing.T) {
	unavailable := errors.New("test read unavailable")
	for _, tc := range []struct {
		name          string
		advanceAlways bool
		cancel        bool
		barrierError  error
		wantError     error
		wantBarriers  int
	}{
		{name: "one route publication", wantBarriers: 2},
		{name: "route keeps changing", advanceAlways: true, wantError: slotproxy.ErrReadStaleRoute, wantBarriers: 2},
		{name: "caller cancels", cancel: true, wantError: context.Canceled, wantBarriers: 1},
		{name: "other read failure", barrierError: unavailable, wantError: unavailable, wantBarriers: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node, db := newLocalMetadataScanNode(t)
			uid := keyForNodeHashSlot(t, node.controlSnapshot.HashSlots.Count, 0)
			key := metadb.ChannelKey{ChannelID: "mailbox-channel", ChannelType: 1}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			require.NoError(t, db.ForHashSlot(0).UpsertUserChannelMembership(ctx, metadb.UserChannelMembership{
				UID: uid, ChannelID: key.ChannelID, ChannelType: key.ChannelType,
			}))
			route := &mqttReadBarrierPort{Node: node, revision: node.HashSlotTableVersion()}
			route.barrier = func() error {
				if tc.barrierError == nil && (route.calls == 1 || tc.advanceAlways) {
					route.revision++
				}
				if tc.cancel {
					cancel()
				}
				return tc.barrierError
			}
			node.defaultSlotProxy = slotproxy.NewChannelMetadataStore(route, db)
			got, err := node.ReadMQTT(ctx, metadb.MQTTRead{
				Kind: metadb.MQTTReadInboxDirectory, Owner: metadb.MQTTBindingOwner{Kind: metadb.MQTTBindingUID, ID: uid}, Limit: 2,
			})
			if tc.wantError == nil {
				require.NoError(t, err)
				require.Equal(t, []metadb.ChannelKey{key}, got.Directory)
				require.True(t, got.Done)
			} else {
				require.ErrorIs(t, err, tc.wantError)
				require.Zero(t, got)
			}
			require.Equal(t, tc.wantBarriers, route.calls)
		})
	}
}

func TestChannelRuntimeMetaFreshRereadsAfterOneStaleRoute(t *testing.T) {
	unavailable := errors.New("test fresh runtime meta read unavailable")
	for _, tc := range []struct {
		name          string
		seedMeta      bool
		advanceAlways bool
		cancel        bool
		barrierError  error
		wantError     error
		wantBarriers  int
	}{
		{name: "one route publication", seedMeta: true, wantBarriers: 2},
		{name: "one route publication missing row", seedMeta: false, wantError: metadb.ErrNotFound, wantBarriers: 2},
		{name: "route keeps changing", seedMeta: true, advanceAlways: true, wantError: slotproxy.ErrReadStaleRoute, wantBarriers: 2},
		{name: "caller cancels", seedMeta: true, cancel: true, wantError: context.Canceled, wantBarriers: 1},
		{name: "other read failure", seedMeta: true, barrierError: unavailable, wantError: unavailable, wantBarriers: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node, db := newLocalMetadataScanNode(t)
			channelID := keyForNodeHashSlot(t, node.controlSnapshot.HashSlots.Count, 0)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			want := metadb.ChannelRuntimeMeta{
				ChannelID:       channelID,
				ChannelType:     1,
				ChannelEpoch:    2,
				LeaderEpoch:     3,
				RouteGeneration: 4,
				Leader:          1,
				Replicas:        []uint64{1},
				ISR:             []uint64{1},
				MinISR:          1,
				Status:          1,
			}
			if tc.seedMeta {
				require.NoError(t, db.ForHashSlot(0).UpsertChannelRuntimeMeta(ctx, want))
			}
			route := &mqttReadBarrierPort{Node: node, revision: node.HashSlotTableVersion()}
			route.barrier = func() error {
				if tc.barrierError == nil && (route.calls == 1 || tc.advanceAlways) {
					route.revision++
				}
				if tc.cancel {
					cancel()
				}
				return tc.barrierError
			}
			node.defaultSlotProxy = slotproxy.NewChannelMetadataStore(route, db)
			got, err := node.GetChannelRuntimeMetaFresh(ctx, channelID, 1)
			if tc.wantError == nil {
				require.NoError(t, err)
				require.Equal(t, metadb.NormalizeChannelRuntimeMeta(want), got)
			} else {
				require.ErrorIs(t, err, tc.wantError)
				require.Zero(t, got)
			}
			require.Equal(t, tc.wantBarriers, route.calls)
		})
	}
}

func TestMQTTMetadataNodeRereadsAfterRemoteStaleRoute(t *testing.T) {
	for _, tc := range []struct {
		name      string
		alwaysErr bool
		wantErr   error
		wantCalls int
	}{
		{name: "remote stale route once", wantCalls: 2},
		{name: "remote stale route twice", alwaysErr: true, wantErr: slotproxy.ErrReadStaleRoute, wantCalls: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node, db := newLocalMetadataScanNode(t)
			uid := keyForNodeHashSlot(t, node.controlSnapshot.HashSlots.Count, 0)
			key := metadb.ChannelKey{ChannelID: "remote-mailbox", ChannelType: 1}
			ctx := context.Background()
			require.NoError(t, db.ForHashSlot(0).UpsertUserChannelMembership(ctx, metadb.UserChannelMembership{
				UID: uid, ChannelID: key.ChannelID, ChannelType: key.ChannelType,
			}))

			leaderNode, leaderDB := newLocalMetadataScanNode(t)
			require.NoError(t, leaderDB.ForHashSlot(0).UpsertUserChannelMembership(ctx, metadb.UserChannelMembership{
				UID: uid, ChannelID: key.ChannelID, ChannelType: key.ChannelType,
			}))
			var registered func(context.Context, []byte) ([]byte, error)
			leaderPort := &mqttRemoteTestPort{
				Node:     leaderNode,
				leaderID: 1,
				localID:  1,
				peers:    []multiraft.NodeID{1, 2},
				onRegister: func(serviceID uint8, handler func(context.Context, []byte) ([]byte, error)) {
					if serviceID == 106 {
						registered = handler
					}
				},
			}
			_ = slotproxy.NewChannelMetadataStore(leaderPort, leaderDB)
			require.NotNil(t, registered)

			var leaderCalls int
			var seenPeers []multiraft.NodeID
			followerPort := &mqttRemoteTestPort{
				Node:     node,
				leaderID: 1,
				localID:  2,
				peers:    []multiraft.NodeID{1, 2},
				rpc: func(ctx context.Context, peer multiraft.NodeID, _ multiraft.SlotID, _ uint8, payload []byte) ([]byte, error) {
					seenPeers = append(seenPeers, peer)
					if peer != 1 {
						return nil, errors.New("follower must not serve remote leader read")
					}
					leaderCalls++
					if leaderCalls == 1 || tc.alwaysErr {
						return nil, transport.RemoteError{
							Code:    transport.RemoteErrorCodeGeneric,
							Message: slotproxy.ErrReadStaleRoute.Error(),
						}
					}
					return registered(ctx, payload)
				},
			}
			node.defaultSlotProxy = slotproxy.NewChannelMetadataStore(followerPort, db)
			got, err := node.ReadMQTT(ctx, metadb.MQTTRead{
				Kind: metadb.MQTTReadInboxDirectory, Owner: metadb.MQTTBindingOwner{Kind: metadb.MQTTBindingUID, ID: uid}, Limit: 2,
			})
			if tc.wantErr == nil {
				require.NoError(t, err)
				require.Equal(t, []metadb.ChannelKey{key}, got.Directory)
				require.True(t, got.Done)
			} else {
				require.ErrorIs(t, err, tc.wantErr)
				require.Zero(t, got)
			}
			require.Equal(t, tc.wantCalls, leaderCalls)
			require.Equal(t, []multiraft.NodeID{1, 1}, seenPeers)
		})
	}
}

func TestMQTTRecoveryNodeRereadsAfterOneStaleRoute(t *testing.T) {
	node, db := newLocalMetadataScanNode(t)
	ctx := context.Background()
	route := &mqttReadBarrierPort{Node: node, revision: node.HashSlotTableVersion()}
	route.barrier = func() error {
		if route.calls == 1 {
			route.revision++
		}
		return nil
	}
	node.defaultSlotProxy = slotproxy.NewChannelMetadataStore(route, db)
	got, err := node.ReadMQTTRecovery(ctx, 0, metadb.MQTTRead{Kind: metadb.MQTTReadSessionDeadlines, Limit: 2})
	require.NoError(t, err)
	require.Empty(t, got.Sessions)
	require.True(t, got.Done)
	require.Equal(t, 2, route.calls)
}

type mqttRemoteTestPort struct {
	*Node
	leaderID   multiraft.NodeID
	localID    multiraft.NodeID
	peers      []multiraft.NodeID
	rpc        func(context.Context, multiraft.NodeID, multiraft.SlotID, uint8, []byte) ([]byte, error)
	onRegister func(uint8, func(context.Context, []byte) ([]byte, error))
}

func (p *mqttRemoteTestPort) LeaderOf(multiraft.SlotID) (multiraft.NodeID, error) {
	return p.leaderID, nil
}
func (p *mqttRemoteTestPort) IsLocal(id multiraft.NodeID) bool { return id == p.localID }
func (p *mqttRemoteTestPort) PeersForSlot(multiraft.SlotID) []multiraft.NodeID {
	return append([]multiraft.NodeID(nil), p.peers...)
}
func (p *mqttRemoteTestPort) RPCService(ctx context.Context, nodeID multiraft.NodeID, slotID multiraft.SlotID, serviceID uint8, payload []byte) ([]byte, error) {
	return p.rpc(ctx, nodeID, slotID, serviceID, payload)
}
func (p *mqttRemoteTestPort) RegisterSlotProxyRPC(serviceID uint8, handler func(context.Context, []byte) ([]byte, error)) {
	if p.onRegister != nil {
		p.onRegister(serviceID, handler)
	}
}
func (p *mqttRemoteTestPort) ReadSlotBarrier(context.Context, multiraft.SlotID) error { return nil }

type mqttReadBarrierPort struct {
	*Node
	revision uint64
	calls    int
	barrier  func() error
}

func (p *mqttReadBarrierPort) HashSlotTableVersion() uint64 { return p.revision }

func (p *mqttReadBarrierPort) ReadSlotBarrier(context.Context, multiraft.SlotID) error {
	p.calls++
	return p.barrier()
}
