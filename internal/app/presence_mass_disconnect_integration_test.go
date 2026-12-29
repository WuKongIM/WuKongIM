//go:build integration

package app

import (
	"context"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	accessgateway "github.com/WuKongIM/WuKongIM/internal/access/gateway"
	accessnode "github.com/WuKongIM/WuKongIM/internal/access/node"
	clusterinfra "github.com/WuKongIM/WuKongIM/internal/infra/cluster"
	"github.com/WuKongIM/WuKongIM/internal/runtime/online"
	authoritypresence "github.com/WuKongIM/WuKongIM/internal/runtime/presence"
	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	clusterpkg "github.com/WuKongIM/WuKongIM/pkg/cluster"
	"github.com/WuKongIM/WuKongIM/pkg/controller"
	"github.com/WuKongIM/WuKongIM/pkg/gateway"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/core"
	wkprotogw "github.com/WuKongIM/WuKongIM/pkg/gateway/protocol/wkproto"
	gnettransport "github.com/WuKongIM/WuKongIM/pkg/gateway/transport/gnet"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/codec"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

type massDisconnectGenAuthority struct {
	claim          presence.GenerationClaim
	ownerCut       presence.OwnerCut
	unregisterErr  atomic.Pointer[error]
	unregisterWait time.Duration
	unregisterHits atomic.Int64
}

func (a *massDisconnectGenAuthority) RegisterRoute(_ context.Context, _ presence.RouteTarget, route presence.Route) (presence.RegisterResult, error) {
	receipt := presence.ActivationReceipt{
		Claim:    a.claim,
		Owner:    a.ownerCut,
		Identity: route.Identity(),
		OwnerSeq: route.OwnerSeq,
	}
	return presence.RegisterResult{Receipt: &receipt}, nil
}

func (a *massDisconnectGenAuthority) CommitRouteWithReceipt(context.Context, presence.GenerationClaim, presence.PendingRouteToken) (presence.ActivationReceipt, error) {
	return presence.ActivationReceipt{}, nil
}

func (a *massDisconnectGenAuthority) AbortRouteWithClaim(context.Context, presence.GenerationClaim, presence.PendingRouteToken) error {
	return nil
}

func (a *massDisconnectGenAuthority) TouchRoutes(context.Context, presence.GenerationClaim, []presence.Route) error {
	return nil
}

func (a *massDisconnectGenAuthority) UnregisterRoute(ctx context.Context, _ presence.GenerationClaim, _ presence.RouteIdentity, _ uint64) error {
	a.unregisterHits.Add(1)
	if a.unregisterWait > 0 {
		select {
		case <-time.After(a.unregisterWait):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if errPtr := a.unregisterErr.Load(); errPtr != nil {
		return *errPtr
	}
	return nil
}

type massDisconnectClusterNode struct {
	nodeID        uint64
	route         clusterpkg.Route
	claim         controller.PresenceGeneration
	ownerSetEpoch uint64
	adapter       *accessnode.Adapter
}

func (n *massDisconnectClusterNode) NodeID() uint64 { return n.nodeID }
func (n *massDisconnectClusterNode) RouteKey(string) (clusterpkg.Route, error) {
	return n.route, nil
}
func (n *massDisconnectClusterNode) RouteKeysPartial(keys []string) ([]clusterpkg.RouteKeyResult, error) {
	out := make([]clusterpkg.RouteKeyResult, len(keys))
	for i := range out {
		out[i].Route = n.route
	}
	return out, nil
}
func (n *massDisconnectClusterNode) RouteHashSlot(uint16) (clusterpkg.Route, error) {
	return n.route, nil
}
func (n *massDisconnectClusterNode) CallRPC(ctx context.Context, _ uint64, _ uint8, payload []byte) ([]byte, error) {
	return n.adapter.HandlePresenceAuthorityRPC(ctx, payload)
}
func (n *massDisconnectClusterNode) RegisterRPC(uint8, clusterpkg.NodeRPCHandler) {}
func (n *massDisconnectClusterNode) WatchRouteAuthorities() <-chan clusterpkg.RouteAuthorityEvent {
	return nil
}
func (n *massDisconnectClusterNode) GetLocalPresenceGenerationClaim(uint16) (controller.PresenceGeneration, uint64, error) {
	return n.claim, n.ownerSetEpoch, nil
}

func dialTestWKProto(addr, uid string) (net.Conn, error) {
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	proto := codec.New()
	pkt := &frame.ConnectPacket{
		Version:         frame.LatestVersion,
		DeviceID:        "d-1",
		DeviceFlag:      frame.APP,
		ClientTimestamp: time.Now().UnixMilli(),
		UID:             uid,
		Token:           "tok",
	}
	data, err := proto.EncodeFrame(pkt, frame.LatestVersion)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if _, err := conn.Write(data); err != nil {
		_ = conn.Close()
		return nil, err
	}
	f, err := proto.DecodePacketWithConn(conn, frame.LatestVersion)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	ack, ok := f.(*frame.ConnackPacket)
	if !ok || ack.ReasonCode != frame.ReasonSuccess {
		_ = conn.Close()
		return nil, fmt.Errorf("unexpected connack: %#v", f)
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

// Failure-first end-to-end gateway+gnet+presence test for #1349:
// Mass concurrent TCP teardown while the remote authority slot is returning
// ErrStaleGeneration (revoked generationClosed) must drain GatewaySessions to 0
// promptly, must never starve new CONNECT handshakes, and must let Server.Stop
// complete cleanly without exceeding shutdown deadlines.
func TestGatewayMassDisconnectWithStaleGenerationRemoteAuthorityDoesNotStarveHandshakes(t *testing.T) {
	route := clusterpkg.Route{
		HashSlot:       7,
		SlotID:         11,
		Leader:         2, // Remote authority leader
		LeaderTerm:     3,
		ConfigEpoch:    4,
		Revision:       5,
		AuthorityEpoch: 6,
	}
	ctrlClaim := controller.PresenceGeneration{
		Fence: controller.PresenceFence{
			HashSlot:     route.HashSlot,
			SlotID:       route.SlotID,
			LeaderNodeID: route.Leader,
			LeaderTerm:   route.LeaderTerm,
			ConfigEpoch:  route.ConfigEpoch,
		},
		OwnerSetEpoch:    9,
		ServingBoot:      22,
		Generation:       1,
		AppliedRaftIndex: 100,
	}
	claim := presence.GenerationClaim{
		Target: presence.RouteTarget{
			HashSlot:     route.HashSlot,
			SlotID:       route.SlotID,
			LeaderNodeID: route.Leader,
			LeaderTerm:   route.LeaderTerm,
			ConfigEpoch:  route.ConfigEpoch,
		},
		OwnerSetEpoch:    9,
		ServingBoot:      22,
		Generation:       1,
		AppliedRaftIndex: 100,
	}
	ownerCut := presence.OwnerCut{NodeID: 1, BootID: 11, Cut: 1}
	remoteAuth := &massDisconnectGenAuthority{
		claim:          claim,
		ownerCut:       ownerCut,
		unregisterWait: 5 * time.Millisecond,
	}
	staleErr := authoritypresence.ErrStaleGeneration
	remoteAuth.unregisterErr.Store(&staleErr)

	node := &massDisconnectClusterNode{
		nodeID:        1,
		route:         route,
		claim:         ctrlClaim,
		ownerSetEpoch: 9,
		adapter:       accessnode.New(accessnode.Options{GenerationAuthority: remoteAuth}),
	}
	onlineReg := online.NewRegistry(online.RegistryOptions{})
	cut, err := onlineReg.BeginSlot(claim, 1, 11)
	if err != nil {
		t.Fatal(err)
	}
	page, err := onlineReg.ReadSlotPage(presence.SlotPageRequest{Claim: claim, Owner: cut, Sequence: 1, MaxRows: 16, MaxBytes: 64 << 10})
	if err != nil {
		t.Fatal(err)
	}
	page.Release()
	if _, err := onlineReg.EndSlot(presence.SlotEndRequest{Claim: claim, Owner: cut, Sequence: 1}); err != nil {
		t.Fatal(err)
	}
	remoteAuth.ownerCut = cut
	client := clusterinfra.NewPresenceAuthorityClient(node, nil)
	client.SetGenerationAuthority(remoteAuth)
	defer client.Close()

	var ownerSeq atomic.Uint64
	presApp := presence.New(presence.Options{
		Local:       onlineReg,
		Authority:   client,
		OwnerNodeID: 1,
		OwnerBootID: 11,
		HashSlot:    func(string) (uint16, error) { return route.HashSlot, nil },
		OwnerSeq:    func(string) uint64 { return ownerSeq.Add(1) },
	})
	handler := accessgateway.New(accessgateway.Options{
		Presence:    presApp,
		OwnerNodeID: 1,
	})

	registry := core.NewRegistry()
	if err := registry.RegisterProtocol(wkprotogw.New()); err != nil {
		t.Fatal(err)
	}
	if err := registry.RegisterTransport(gnettransport.NewFactory()); err != nil {
		t.Fatal(err)
	}

	srv, err := core.NewServer(registry, &gateway.Options{
		Handler: handler,
		Authenticator: gateway.AuthenticatorFunc(func(_ *gateway.Context, connect *frame.ConnectPacket) (*gateway.AuthResult, error) {
			return &gateway.AuthResult{
				Connack: &frame.ConnackPacket{ReasonCode: frame.ReasonSuccess},
				SessionValues: map[string]any{
					gateway.SessionValueUID:        connect.UID,
					gateway.SessionValueDeviceFlag: uint8(connect.DeviceFlag),
					gateway.SessionValueDeviceID:   connect.DeviceID,
				},
			}, nil
		}),
		Listeners: []gateway.ListenerOptions{{
			Name:      "tcp",
			Network:   "tcp",
			Address:   "127.0.0.1:0",
			Transport: "gnet",
			Protocol:  "wkproto",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Stop() }()

	addr := srv.ListenerAddr("tcp")
	const waveSize = 128
	conns := make([]net.Conn, waveSize)
	var wg sync.WaitGroup
	var dialErrMu sync.Mutex
	var dialErr error
	for i := 0; i < waveSize; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			c, err := dialTestWKProto(addr, fmt.Sprintf("mass-u-%d", idx))
			if err != nil {
				dialErrMu.Lock()
				if dialErr == nil {
					dialErr = err
				}
				dialErrMu.Unlock()
				return
			}
			conns[idx] = c
		}(i)
	}
	wg.Wait()
	if dialErr != nil {
		t.Fatalf("wave connect failed: %v", dialErr)
	}
	if got := srv.SessionSummary().GatewaySessions; got != waveSize {
		t.Fatalf("active sessions after ramp = %d, want %d", got, waveSize)
	}

	// Close the entire wave simultaneously while remote unregister returns ErrStaleGeneration.
	for _, c := range conns {
		if c != nil {
			_ = c.Close()
		}
	}

	// Immediately probe fresh CONNECT handshakes across multiple shards while teardown runs.
	probeStart := time.Now()
	const probeCount = 16
	probes := make([]net.Conn, 0, probeCount)
	for i := 0; i < probeCount; i++ {
		c, err := dialTestWKProto(addr, fmt.Sprintf("probe-u-%d", i))
		if err != nil {
			t.Fatalf("fresh handshake #%d starved/failed during mass teardown (elapsed=%v active=%d): %v",
				i, time.Since(probeStart), srv.SessionSummary().GatewaySessions, err)
		}
		probes = append(probes, c)
	}
	if elapsed := time.Since(probeStart); elapsed > 1500*time.Millisecond {
		t.Fatalf("%d fresh handshakes took %v during mass teardown, want <1.5s", probeCount, elapsed)
	}

	// Close probes too and verify every closed session drains cleanly to 0 active.
	for _, c := range probes {
		_ = c.Close()
	}
	drainDeadline := time.Now().Add(2 * time.Second)
	for srv.SessionSummary().GatewaySessions > 0 && time.Now().Before(drainDeadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := srv.SessionSummary().GatewaySessions; got != 0 {
		t.Fatalf("GatewaySessions stuck at %d after mass disconnect (issue #1349)", got)
	}

	// Shutdown must complete promptly without hitting lifecycle timeout.
	stopStart := time.Now()
	if err := srv.Stop(); err != nil {
		t.Fatalf("srv.Stop() error = %v", err)
	}
	client.Close()
	if elapsed := time.Since(stopStart); elapsed > 2*time.Second {
		t.Fatalf("gateway + presence shutdown took %v, want <2s", elapsed)
	}
}
