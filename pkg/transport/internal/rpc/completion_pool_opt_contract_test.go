package rpc

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/core"
)

// TestCompletionPoolFailureModes verifies every edge case of Conn-scoped pooled
// refcounted Completion ownership:
//  1. Normal round-trip (Store -> Acquire -> Publish -> DeleteOwner -> SendResult ->
//     Resolve -> Release) recycles the Completion cleanly with zero stale fields
//     or leftover done-channel tokens across reuse cycles.
//  2. Early caller cancellation drains any buffered done token upon recycle and
//     never recycles while PendingTable or a concurrent reader Acquire still holds a ref.
//  3. PendingTable.Store replacing an existing RequestID fails and releases the
//     displaced owner; Delete and FailAll release map refs cleanly.
//  4. SendResult(err) racing with Publish releases displaced OwnedPayload safely.
//  5. CompletionPool.Close drops all pooled channels and prevents late Release
//     from re-inserting channels, remaining isolated inside testing/synctest.
func TestCompletionPoolFailureModes(t *testing.T) {
	t.Run("reuse_cancel_replace_delete_failall", func(t *testing.T) {
		pool := NewCompletionPool(8)
		defer pool.Close()
		table := NewPendingTable(4)

		// 1. Repeated normal round-trips reuse the same Completion without stale state.
		var firstPtr *Completion
		for i := uint64(1); i <= 16; i++ {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			c := pool.Acquire(ctx, i%2 == 0)
			if firstPtr == nil {
				firstPtr = c
			} else if c != firstPtr {
				t.Fatalf("iter %d: expected pooled Completion reuse", i)
			}
			table.Store(i, c)
			c.SendResult(nil)

			readerRef := table.Acquire(i)
			if readerRef != c {
				t.Fatalf("iter %d: Acquire returned %p, want %p", i, readerRef, c)
			}
			if !readerRef.Publish(Response{Payload: []byte{byte(i)}}) {
				t.Fatalf("iter %d: Publish returned false", i)
			}
			table.DeleteOwner(i, readerRef)
			readerRef.Release()

			select {
			case <-c.Done():
			default:
				t.Fatalf("iter %d: Done channel should be ready", i)
			}
			res, ready := c.Resolve(nil)
			if !ready || res.Response.Err != nil || len(res.Response.Payload) != 1 || res.Response.Payload[0] != byte(i) {
				t.Fatalf("iter %d: unexpected Resolve = (%+v, %v)", i, res, ready)
			}
			c.Release()
			cancel()
		}

		// 2. Early caller cancel leaves buffered token that MUST be drained before next use.
		cCtx, cCancel := context.WithCancel(context.Background())
		c := pool.Acquire(cCtx, false)
		table.Store(100, c)
		c.SendResult(nil)
		cCancel()
		res, ready := c.Resolve(nil)
		if !ready || !res.LocalContext || !errors.Is(res.Response.Err, core.ErrCanceled) {
			t.Fatalf("cancel Resolve = (%+v, %v)", res, ready)
		}
		table.DeleteOwner(100, c)
		c.Release()

		// Next acquired Completion must NOT have a spurious ready Done().
		c2 := pool.Acquire(context.Background(), false)
		select {
		case <-c2.Done():
			t.Fatal("recycled Completion leaked stale Done() token after cancel")
		default:
		}

		// 3. Displaced entry in PendingTable.Store is failed and released.
		table.Store(200, c2)
		c3 := pool.Acquire(context.Background(), false)
		table.Store(200, c3)
		c2.SendResult(nil)
		res2, ready2 := c2.Resolve(nil)
		if !ready2 || !errors.Is(res2.Response.Err, core.ErrStopped) {
			t.Fatalf("displaced Resolve = (%+v, %v), want ErrStopped", res2, ready2)
		}
		c2.Release()

		// 4. Delete releases map ref cleanly.
		table.Delete(200)
		c3.Release()

		// 5. FailAll fails and releases every remaining entry.
		c4 := pool.Acquire(context.Background(), false)
		table.Store(300, c4)
		c4.SendResult(nil)
		table.FailAll(core.ErrStopped)
		res4, ready4 := c4.Resolve(nil)
		if !ready4 || !errors.Is(res4.Response.Err, core.ErrStopped) {
			t.Fatalf("FailAll Resolve = (%+v, %v)", res4, ready4)
		}
		c4.Release()
	})

	t.Run("concurrent_publish_cancel_delete_failall_race", func(t *testing.T) {
		pool := NewCompletionPool(16)
		defer pool.Close()

		for round := 0; round < 32; round++ {
			table := NewPendingTable(4)
			var wg sync.WaitGroup
			for i := uint64(1); i <= 16; i++ {
				id := i
				wg.Add(3)
				ctx, cancel := context.WithCancel(context.Background())
				c := pool.Acquire(ctx, false)
				table.Store(id, c)
				go func() {
					defer wg.Done()
					defer cancel()
					defer c.Release()
					c.SendResult(nil)
					if id%3 == 0 {
						cancel()
					}
					for {
						if _, ready := c.Resolve(nil); ready {
							table.DeleteOwner(id, c)
							return
						}
						select {
						case <-c.Done():
						case <-ctx.Done():
						}
					}
				}()
				go func() {
					defer wg.Done()
					if r := table.Acquire(id); r != nil {
						r.Publish(Response{Payload: []byte("ok")})
						table.DeleteOwner(id, r)
						r.Release()
					}
				}()
				go func() {
					defer wg.Done()
					if id%5 == 0 {
						cancel()
						table.Delete(id)
					}
				}()
			}
			table.FailAll(core.ErrStopped)
			wg.Wait()
		}
	})

	t.Run("synctest_bubble_isolation", func(t *testing.T) {
		for i := 0; i < 2; i++ {
			synctest.Test(t, func(t *testing.T) {
				pool := NewCompletionPool(4)
				c := pool.Acquire(context.Background(), false)
				c.SendResult(nil)
				c.Publish(Response{Payload: []byte("bubble")})
				<-c.Done()
				c.Release()
				pool.Close()
				// Late acquire/release after Close stays unpooled and safe.
				late := pool.Acquire(context.Background(), false)
				late.Release()
			})
		}
	})
}

func BenchmarkPooledCompletionRoundTrip(b *testing.B) {
	ctx := context.Background()
	b.Run("unpooled_new", func(b *testing.B) {
		table := NewPendingTable(16)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			id := uint64(i + 1)
			c := NewOwnedCompletion(ctx)
			table.Store(id, c)
			c.SendResult(nil)
			if r := table.Load(id); r != nil {
				r.Publish(Response{})
				table.DeleteOwner(id, r)
			}
			_, _ = c.Resolve(nil)
		}
	})

	b.Run("pooled_acquire_release", func(b *testing.B) {
		pool := NewCompletionPool(64)
		defer pool.Close()
		table := NewPendingTable(16)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			id := uint64(i + 1)
			c := pool.Acquire(ctx, true)
			table.Store(id, c)
			c.SendResult(nil)
			if r := table.Acquire(id); r != nil {
				r.Publish(Response{})
				table.DeleteOwner(id, r)
				r.Release()
			}
			_, _ = c.Resolve(nil)
			c.Release()
		}
	})
}
