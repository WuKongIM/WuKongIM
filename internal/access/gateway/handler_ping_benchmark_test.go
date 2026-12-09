package gateway

import (
	"context"
	"sync"
	"testing"

	coregateway "github.com/WuKongIM/WuKongIM/pkg/gateway"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

func TestGatewayHandlerPingConcurrentReadOnlyPong(t *testing.T) {
	handler := New(Options{})
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id uint64) {
			defer wg.Done()
			var count int
			sess := session.New(session.Config{
				ID: id + 1,
				WriteFrameFn: func(f frame.Frame, _ session.OutboundMeta) error {
					if _, ok := f.(*frame.PongPacket); !ok {
						t.Errorf("got frame %T, want *frame.PongPacket", f)
					}
					count++
					return nil
				},
			})
			ctx := coregateway.Context{
				Session:        sess,
				RequestContext: context.Background(),
			}
			ping := &frame.PingPacket{}
			for i := 0; i < 64; i++ {
				if err := handler.OnFrame(ctx, ping); err != nil {
					t.Errorf("OnFrame(PING) error = %v", err)
					return
				}
			}
			if count != 64 {
				t.Errorf("pong count = %d, want 64", count)
			}
		}(uint64(g))
	}
	wg.Wait()
}

func BenchmarkGatewayHandlerPing(b *testing.B) {
	handler := New(Options{})
	sess := session.New(session.Config{
		ID: 1,
		WriteFrameFn: func(_ frame.Frame, _ session.OutboundMeta) error {
			return nil
		},
	})
	ctx := coregateway.Context{
		Session:        sess,
		RequestContext: context.Background(),
	}
	ping := &frame.PingPacket{}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := handler.OnFrame(ctx, ping); err != nil {
			b.Fatal(err)
		}
	}
}
