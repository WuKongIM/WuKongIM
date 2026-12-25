package delivery

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/contracts/authority"
	channelappendcontract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/stretchr/testify/require"
)

type stubDynamicPresenceResolver struct{}

func (stubDynamicPresenceResolver) EndpointsByTargets(_ context.Context, targets []onlinedelivery.RecipientTargetBatch) []TargetPresenceResult {
	out := make([]TargetPresenceResult, len(targets))
	for i, tg := range targets {
		routes := make([]onlinedelivery.Route, 0, len(tg.Recipients))
		for j, rec := range tg.Recipients {
			routes = append(routes, onlinedelivery.Route{
				UID:         rec.UID,
				OwnerNodeID: 1,
				OwnerBootID: 1,
				OwnerSeq:    uint64(j + 1),
				SessionID:   uint64(i*100 + j + 1),
			})
		}
		out[i] = TargetPresenceResult{Routes: routes}
	}
	return out
}

type stubDynamicSessionWriter struct {
	mu     sync.Mutex
	byChan map[string][]uint64
	total  atomic.Int64
}

func (w *stubDynamicSessionWriter) WriteSession(_ context.Context, write LocalSessionWrite) SessionWriteResult {
	w.mu.Lock()
	w.byChan[write.Event.ChannelID] = append(w.byChan[write.Event.ChannelID], write.Event.MessageSeq)
	w.mu.Unlock()
	w.total.Add(1)
	return SessionWriteResult{Disposition: SessionWriteAccepted}
}

// TestRuntimeDynamicWorkersAndLazyPlanQueueOptContract defines all failure modes
// for Round 24 lazy orderedPlanQueue node allocation and on-demand delivery
// worker startup before implementation:
//  1. NewRuntime + Start with large QueueSize (16,384) and Workers (128) must
//     retain < 512 KiB heap (instead of preallocating ~2.6 MiB of orderedPlanNode
//     and slots channels) and start 0 managed goroutines while idle.
//  2. Stopping an idle Runtime and restarting it succeeds cleanly with 0 leaked
//     goroutines.
//  3. Enqueuing plans across multiple Channels scales workers on demand without
//     exceeding configured Workers, preserves strict per-Channel FIFO sequence
//     order, and drains cleanly on Stop.
func TestRuntimeDynamicWorkersAndLazyPlanQueueOptContract(t *testing.T) {
	reg := goruntimeregistry.New()
	writer := &stubDynamicSessionWriter{byChan: make(map[string][]uint64)}

	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)

	rt := NewRuntime(RuntimeOptions{
		LocalNodeID:   1,
		Presence:      stubDynamicPresenceResolver{},
		SessionWriter: writer,
		QueueSize:     16384,
		Workers:       128,
		Goroutines:    reg,
	})
	require.NoError(t, rt.Start(context.Background()))

	runtime.GC()
	var after runtime.MemStats
	runtime.ReadMemStats(&after)

	var retained uint64
	if after.HeapAlloc > before.HeapAlloc {
		retained = after.HeapAlloc - before.HeapAlloc
	}
	if retained >= 512<<10 {
		_ = rt.Stop(context.Background())
		t.Fatalf("idle NewRuntime+Start(QueueSize=16384, Workers=128) retained %d bytes, want < 512 KiB", retained)
	}

	// 1. Idle Start must spawn 0 managed goroutines.
	if started := reg.Snapshot().TotalStarted; started != 0 {
		_ = rt.Stop(context.Background())
		t.Fatalf("idle delivery.Runtime.Start(Workers=128) started %d goroutines, want 0", started)
	}

	// 2. Idle Stop -> Start restartability.
	require.NoError(t, rt.Stop(context.Background()))
	require.NoError(t, rt.Start(context.Background()))

	// 3. Submit 12 channels * 10 plans each = 120 plans; verify strict per-channel
	// FIFO ordering and bounded on-demand worker count (<= 32 for 12 channels, far below 128).
	const channels = 12
	const perChannel = 10
	msgID := uint64(1000)
	for seq := uint64(1); seq <= perChannel; seq++ {
		for c := 0; c < channels; c++ {
			msgID++
			chID := fmt.Sprintf("ch-%d", c)
			err := rt.EnqueueRecipientDeliveryPlan(context.Background(), onlinedelivery.RecipientDeliveryPlan{
				Mode: onlinedelivery.ModeTransient,
				Event: channelappendcontract.CommittedEnvelope{
					MessageID:   msgID,
					MessageSeq:  seq,
					ChannelID:   chID,
					ChannelType: 2,
					FromUID:     "sender",
					Payload:     []byte("hi"),
				},
				Targets: []onlinedelivery.RecipientTargetBatch{
					{
						Target: authority.Target{
							HashSlot:       1,
							SlotID:         1,
							LeaderNodeID:   1,
							LeaderTerm:     1,
							ConfigEpoch:    1,
							RouteRevision:  1,
							AuthorityEpoch: 1,
						},
						Recipients: []channelappendcontract.Recipient{{UID: "u1"}},
					},
				},
			})
			require.NoError(t, err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	require.NoError(t, rt.Stop(ctx))

	require.Equal(t, int64(channels*perChannel), writer.total.Load())
	writer.mu.Lock()
	for c := 0; c < channels; c++ {
		chID := fmt.Sprintf("ch-%d", c)
		seqs := writer.byChan[chID]
		require.Len(t, seqs, perChannel)
		for i, gotSeq := range seqs {
			require.Equal(t, uint64(i+1), gotSeq, "channel %s FIFO broken", chID)
		}
	}
	writer.mu.Unlock()

	snap := reg.Snapshot()
	require.Equal(t, int64(0), snap.ManagedTotal)
	if snap.TotalStarted > 32 {
		t.Fatalf("12-channel workload started %d goroutines on Workers=128 runtime, want <= 32 on-demand workers", snap.TotalStarted)
	}
}
