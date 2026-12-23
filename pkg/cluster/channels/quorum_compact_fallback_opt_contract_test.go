package channels

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/channel/replication"
	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

type trackingQuorumCaller struct {
	mu           sync.Mutex
	handlers     map[uint8]clusternet.Handler
	calls        []uint8
	respBytes    map[uint8]int
	injectErr    map[uint8]error
	releaseCount int
}

func newTrackingQuorumCaller() *trackingQuorumCaller {
	return &trackingQuorumCaller{
		handlers:  make(map[uint8]clusternet.Handler),
		respBytes: make(map[uint8]int),
		injectErr: make(map[uint8]error),
	}
}

func (c *trackingQuorumCaller) Register(serviceID uint8, handler clusternet.Handler) {
	c.mu.Lock()
	c.handlers[serviceID] = handler
	c.mu.Unlock()
}

func (c *trackingQuorumCaller) Call(ctx context.Context, _ uint64, serviceID uint8, payload []byte) ([]byte, error) {
	c.mu.Lock()
	c.calls = append(c.calls, serviceID)
	errInj := c.injectErr[serviceID]
	h := c.handlers[serviceID]
	c.mu.Unlock()
	if errInj != nil {
		return nil, errInj
	}
	if h == nil {
		return nil, clusternet.ErrServiceNotFound
	}
	resp, err := h.HandleRPC(ctx, payload)
	if err == nil {
		c.mu.Lock()
		c.respBytes[serviceID] = len(resp)
		c.mu.Unlock()
	}
	return resp, err
}

func (c *trackingQuorumCaller) CallOwnedResponse(ctx context.Context, _ uint64, serviceID uint8, payload transport.OwnedBuffer) (transport.OwnedBuffer, error) {
	// Always consume and release payload just like real cluster/net transport.
	rawReq := append([]byte(nil), payload.Bytes()...)
	payload.Release()

	c.mu.Lock()
	c.releaseCount++
	c.calls = append(c.calls, serviceID)
	errInj := c.injectErr[serviceID]
	h := c.handlers[serviceID]
	c.mu.Unlock()
	if errInj != nil {
		return transport.OwnedBuffer{}, errInj
	}
	if h == nil {
		return transport.OwnedBuffer{}, clusternet.ErrServiceNotFound
	}
	if owned, ok := h.(clusternet.OwnedResponseHandler); ok {
		enc, raw, err := owned.HandleOwnedRPC(ctx, rawReq)
		if err != nil {
			return transport.OwnedBuffer{}, err
		}
		if enc.Valid() {
			c.mu.Lock()
			c.respBytes[serviceID] = len(enc.PayloadBytes())
			c.mu.Unlock()
			return transport.NewOwnedBuffer(enc.PayloadBytes(), func([]byte) { enc.Release() }), nil
		}
		c.mu.Lock()
		c.respBytes[serviceID] = len(raw)
		c.mu.Unlock()
		return transport.NewOwnedBuffer(raw, nil), nil
	}
	resp, err := h.HandleRPC(ctx, rawReq)
	if err != nil {
		return transport.OwnedBuffer{}, err
	}
	c.mu.Lock()
	c.respBytes[serviceID] = len(resp)
	c.mu.Unlock()
	return transport.NewOwnedBuffer(resp, nil), nil
}

// TestQuorumPeerLinkCompactAndRollingUpgradeFallbackOptContract defines all
// failure modes for RPCChannelQuorumExchangeCompact (116) and rolling-upgrade
// fallback before implementation:
//  1. New Client -> New Server uses RPCChannelQuorumExchangeCompact (116),
//     produces < 25% of legacy response wire bytes, and returns exact parity.
//  2. New Client -> Old Server (returning ErrServiceNotFound on 116) falls back
//     on the very first call with a fresh RPCRequestBuffer, caches cooldown so
//     subsequent calls skip 116 directly to 86, and re-probes 116 after cooldown.
//  3. Non-ErrServiceNotFound errors on 116 return immediately without retrying 86.
//  4. Old Client -> New Server calling RPCChannelQuorumExchange (86) directly
//     continues receiving legacy DecodeExchangeBatchResult-compatible bytes.
func TestQuorumPeerLinkCompactAndRollingUpgradeFallbackOptContract(t *testing.T) {
	t.Run("new_client_new_server_uses_compact_and_old_client_still_works", func(t *testing.T) {
		caller := newTrackingQuorumCaller()
		RegisterQuorumExchangeHandlerOn(caller, echoQuorumExchangeServer{})

		if caller.handlers[clusternet.RPCChannelQuorumExchangeCompact] == nil {
			t.Fatal("RegisterQuorumExchangeHandlerOn did not register RPCChannelQuorumExchangeCompact")
		}
		if caller.handlers[clusternet.RPCChannelQuorumExchange] == nil {
			t.Fatal("RegisterQuorumExchangeHandlerOn did not register legacy RPCChannelQuorumExchange")
		}

		link, err := NewQuorumPeerLink(1, caller)
		if err != nil {
			t.Fatalf("NewQuorumPeerLink: %v", err)
		}
		batch := sampleQuorumExchangeBatch(8, 1)
		gotCompact, err := link.ExchangeInto(context.Background(), 2, batch, nil)
		if err != nil {
			t.Fatalf("ExchangeInto compact: %v", err)
		}
		if len(caller.calls) != 1 || caller.calls[0] != clusternet.RPCChannelQuorumExchangeCompact {
			t.Fatalf("calls = %v, want [RPCChannelQuorumExchangeCompact]", caller.calls)
		}

		// Old client calling legacy RPCChannelQuorumExchange directly must still decode legacy bytes.
		reqBuf, err := link.encodeRequestBuffer(batch)
		if err != nil {
			t.Fatalf("encodeRequestBuffer: %v", err)
		}
		legacyResp, err := caller.CallOwnedResponse(context.Background(), 2, clusternet.RPCChannelQuorumExchange, reqBuf)
		if err != nil {
			t.Fatalf("legacy CallOwnedResponse: %v", err)
		}
		defer legacyResp.Release()
		gotLegacy, err := replication.DecodeExchangeBatchResult(legacyResp.Bytes())
		if err != nil {
			t.Fatalf("DecodeExchangeBatchResult on legacy handler: %v", err)
		}
		if !reflect.DeepEqual(gotCompact, gotLegacy) {
			t.Fatalf("compact vs legacy result mismatch")
		}

		compactBytes := caller.respBytes[clusternet.RPCChannelQuorumExchangeCompact]
		legacyBytes := caller.respBytes[clusternet.RPCChannelQuorumExchange]
		if compactBytes <= 0 || legacyBytes <= 0 || float64(compactBytes)/float64(legacyBytes) >= 0.25 {
			t.Fatalf("compact bytes = %d vs legacy bytes = %d (ratio=%.3f), want < 0.25",
				compactBytes, legacyBytes, float64(compactBytes)/float64(legacyBytes))
		}
	})

	t.Run("rolling_upgrade_fallback_cooldown_and_reprobe", func(t *testing.T) {
		full := newTrackingQuorumCaller()
		RegisterQuorumExchangeHandlerOn(full, echoQuorumExchangeServer{})

		// Simulate an old server that ONLY registers legacy RPCChannelQuorumExchange (86).
		oldPeer := newTrackingQuorumCaller()
		oldPeer.Register(clusternet.RPCChannelQuorumExchange, full.handlers[clusternet.RPCChannelQuorumExchange])

		link, err := NewQuorumPeerLink(1, oldPeer)
		if err != nil {
			t.Fatalf("NewQuorumPeerLink: %v", err)
		}
		link.compactRetryInterval = 25 * time.Millisecond

		batch := sampleQuorumExchangeBatch(4, 10)
		// Call 1: probes 116 -> ErrServiceNotFound -> immediately succeeds on 86.
		res1, err := link.ExchangeInto(context.Background(), 2, batch, nil)
		if err != nil || len(res1.Items) != 4 {
			t.Fatalf("first fallback call = (len=%d, err=%v)", len(res1.Items), err)
		}
		if len(oldPeer.calls) != 2 || oldPeer.calls[0] != clusternet.RPCChannelQuorumExchangeCompact || oldPeer.calls[1] != clusternet.RPCChannelQuorumExchange {
			t.Fatalf("call 1 sequence = %v, want [116, 86]", oldPeer.calls)
		}

		// Call 2 (within cooldown): skips 116 and goes straight to 86.
		oldPeer.calls = nil
		res2, err := link.ExchangeInto(context.Background(), 2, batch, nil)
		if err != nil || len(res2.Items) != 4 {
			t.Fatalf("cooldown call = (len=%d, err=%v)", len(res2.Items), err)
		}
		if len(oldPeer.calls) != 1 || oldPeer.calls[0] != clusternet.RPCChannelQuorumExchange {
			t.Fatalf("call 2 sequence = %v, want [86]", oldPeer.calls)
		}

		// Simulate peer upgrade (now registers 116) and wait for cooldown to expire.
		oldPeer.Register(clusternet.RPCChannelQuorumExchangeCompact, full.handlers[clusternet.RPCChannelQuorumExchangeCompact])
		time.Sleep(35 * time.Millisecond)

		oldPeer.calls = nil
		res3, err := link.ExchangeInto(context.Background(), 2, batch, nil)
		if err != nil || len(res3.Items) != 4 {
			t.Fatalf("reprobe call = (len=%d, err=%v)", len(res3.Items), err)
		}
		if len(oldPeer.calls) != 1 || oldPeer.calls[0] != clusternet.RPCChannelQuorumExchangeCompact {
			t.Fatalf("call 3 sequence = %v, want [116]", oldPeer.calls)
		}
		if link.hasUnsupported.Load() {
			t.Fatal("hasUnsupported should clear after peer upgrades and re-probe succeeds")
		}
	})

	t.Run("non_service_not_found_error_never_retries_legacy", func(t *testing.T) {
		caller := newTrackingQuorumCaller()
		RegisterQuorumExchangeHandlerOn(caller, echoQuorumExchangeServer{})
		wantErr := errors.New("transport reset")
		caller.injectErr[clusternet.RPCChannelQuorumExchangeCompact] = wantErr

		link, err := NewQuorumPeerLink(1, caller)
		if err != nil {
			t.Fatalf("NewQuorumPeerLink: %v", err)
		}
		batch := sampleQuorumExchangeBatch(2, 1)
		if _, err := link.ExchangeInto(context.Background(), 2, batch, nil); !errors.Is(err, wantErr) {
			t.Fatalf("err = %v, want %v", err, wantErr)
		}
		if len(caller.calls) != 1 || caller.calls[0] != clusternet.RPCChannelQuorumExchangeCompact {
			t.Fatalf("unexpected retry on non-ErrServiceNotFound: calls=%v", caller.calls)
		}
	})
}
