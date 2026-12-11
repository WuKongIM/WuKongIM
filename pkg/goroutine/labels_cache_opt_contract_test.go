package goroutine

import (
	"context"
	"runtime/pprof"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCachedTaskPprofLabelsOptContract(t *testing.T) {
	reg := New()

	t.Run("preserves_exact_module_and_task_pprof_labels", func(t *testing.T) {
		tasks := []TaskID{
			TaskSlotPermissionBatch,
			TaskChannelQuorumOwner,
			TaskTransportConnRead,
		}
		for _, taskID := range tasks {
			spec, state := reg.mustTask(taskID)

			done := make(chan struct{})
			reg.Go(taskID, func() {
				defer close(done)
			})
			<-done

			ctx := pprof.WithLabels(context.Background(), state.pprofLabels())
			var modVal, taskVal string
			pprof.ForLabels(ctx, func(key, value string) bool {
				switch key {
				case "module":
					modVal = value
				case "task":
					taskVal = value
				}
				return true
			})
			require.Equal(t, string(spec.Module), modVal)
			require.Equal(t, spec.Name, taskVal)
		}
	})

	t.Run("concurrent_go_calls_race_free", func(t *testing.T) {
		var wg sync.WaitGroup
		for range 32 {
			wg.Add(1)
			reg.Go(TaskSlotPermissionBatch, func() {
				defer wg.Done()
			})
		}
		wg.Wait()
	})
}

func BenchmarkRegistryGoCachedLabels(b *testing.B) {
	reg := New()
	done := make(chan struct{}, 1)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		reg.Go(TaskSlotPermissionBatch, func() {
			done <- struct{}{}
		})
		<-done
	}
}
