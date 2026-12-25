package rpc

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/core"
	"github.com/stretchr/testify/require"
)

// TestServiceLazyPumpAndZeroWaitGoroutineOptContract defines all failure modes
// for Round 24 lazy Service.pump startup and elimination of per-Service
// WaitGroup.Wait watcher goroutines before implementation:
//  1. Registering/creating N idle RPC Services must start 0 TaskTransportRPCService
//     goroutines (eliminating both N idle pump goroutines and N permanent
//     WaitGroup.Wait goroutines).
//  2. Stopping or closing admission on an unused Service closes Done immediately
//     without spawning any goroutine.
//  3. Active Services spawn at most 1 TaskTransportRPCService goroutine (the pump
//     itself, with 0 companion WaitGroup.Wait goroutine), execute requests cleanly,
//     and return TaskTransportRPCService active count to baseline on Stop().
func TestServiceLazyPumpAndZeroWaitGoroutineOptContract(t *testing.T) {
	baseSnap := goruntimeregistry.Default().Snapshot()
	baseActive := taskActiveCount(baseSnap, goruntimeregistry.TaskTransportRPCService)

	exec, err := NewExecutor(8, nil)
	require.NoError(t, err)
	defer func() { _ = exec.Stop() }()

	const totalServices = 64
	var handled atomic.Int64
	services := make([]*Service, totalServices)
	for i := 0; i < totalServices; i++ {
		services[i] = NewServiceWithExecutor(
			uint16(1000+i),
			func(_ context.Context, payload []byte) ([]byte, error) {
				handled.Add(1)
				return append([]byte(nil), payload...), nil
			},
			core.ServiceOptions{
				Concurrency:   4,
				QueueSize:     32,
				MaxQueueBytes: 64 << 10,
			},
			nil,
			exec,
		)
	}

	// 1. Idle services must add 0 TaskTransportRPCService goroutines.
	afterCreate := taskActiveCount(goruntimeregistry.Default().Snapshot(), goruntimeregistry.TaskTransportRPCService)
	if delta := afterCreate - baseActive; delta != 0 {
		for _, svc := range services {
			svc.Stop()
		}
		t.Fatalf("creating %d idle RPC Services added %d TaskTransportRPCService goroutines, want 0", totalServices, delta)
	}

	// 2. Stopping 60 unused services must complete immediately with 0 goroutines spawned.
	for i := 4; i < totalServices; i++ {
		if i%2 == 0 {
			services[i].CloseAdmission()
		}
		services[i].Stop()
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		require.NoError(t, services[i].Wait(ctx))
		cancel()
	}

	// 3. Drive concurrent traffic through 4 active services: at most 4 pump goroutines
	// (1 per active service, 0 extra WaitGroup.Wait goroutines).
	var wg sync.WaitGroup
	for sIdx := 0; sIdx < 4; sIdx++ {
		svc := services[sIdx]
		for reqIdx := 0; reqIdx < 16; reqIdx++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				reply := make(chan Response, 1)
				err := svc.Enqueue(Request{
					Context: context.Background(),
					Payload: core.CopyOwnedBuffer([]byte("ping")),
					Reply:   reply,
				})
				require.NoError(t, err)
				resp := <-reply
				require.NoError(t, resp.Err)
				require.Equal(t, []byte("ping"), resp.Payload)
			}()
		}
	}
	wg.Wait()
	require.Equal(t, int64(64), handled.Load())

	activeDuring := taskActiveCount(goruntimeregistry.Default().Snapshot(), goruntimeregistry.TaskTransportRPCService) - baseActive
	if activeDuring > 4 {
		for i := 0; i < 4; i++ {
			services[i].Stop()
		}
		t.Fatalf("4 active RPC Services ran %d TaskTransportRPCService goroutines, want <= 4 (no WaitGroup.Wait companion goroutines)", activeDuring)
	}

	for i := 0; i < 4; i++ {
		services[i].Stop()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		require.NoError(t, services[i].Wait(ctx))
		cancel()
	}

	afterStop := taskActiveCount(goruntimeregistry.Default().Snapshot(), goruntimeregistry.TaskTransportRPCService)
	require.Equal(t, baseActive, afterStop)
}

func taskActiveCount(snap goruntimeregistry.Snapshot, target goruntimeregistry.TaskID) int64 {
	for _, mod := range snap.Modules {
		for _, task := range mod.Tasks {
			if task.Task == target {
				return task.Active
			}
		}
	}
	return 0
}
