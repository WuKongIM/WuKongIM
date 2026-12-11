package proxy

import (
	"sync"
	"sync/atomic"
	"testing"

	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/stretchr/testify/require"
)

func TestRunSlotMetadataBatchWorkersOptContract(t *testing.T) {
	t.Run("exact_index_coverage_across_group_sizes", func(t *testing.T) {
		for _, n := range []int{0, 1, 2, 3, 4, 5, 17} {
			counts := make([]atomic.Int64, n)
			runSlotMetadataBatchWorkers(goruntimeregistry.TaskSlotPermissionBatch, n, func(i int) {
				counts[i].Add(1)
			})
			for i := range n {
				require.Equal(t, int64(1), counts[i].Load(), "groupCount=%d index=%d", n, i)
			}
		}
	})

	t.Run("concurrent_dispatchers_race_free_and_pool_isolated", func(t *testing.T) {
		var outer sync.WaitGroup
		for range 16 {
			outer.Add(1)
			go func() {
				defer outer.Done()
				for iter := range 40 {
					n := (iter % 7) + 1
					seen := make([]atomic.Int32, n)
					runSlotMetadataBatchWorkers(goruntimeregistry.TaskSlotPermissionBatch, n, func(i int) {
						seen[i].Add(1)
					})
					for i := range n {
						require.Equal(t, int32(1), seen[i].Load())
					}
				}
			}()
		}
		outer.Wait()
	})
}

func BenchmarkRunSlotMetadataBatchWorkers2(b *testing.B) {
	b.ReportAllocs()
	for range b.N {
		var sum atomic.Int64
		runSlotMetadataBatchWorkers(goruntimeregistry.TaskSlotPermissionBatch, 2, func(i int) {
			sum.Add(int64(i + 1))
		})
		if sum.Load() != 3 {
			b.Fatalf("sum = %d, want 3", sum.Load())
		}
	}
}
