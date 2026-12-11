package readpool

import (
	"context"
	"testing"
	"time"
)

func TestWithContextLeaseContextContracts(t *testing.T) {
	t.Run("nil parent falls back to background", func(t *testing.T) {
		lease, ctx := WithContext(nil)
		if lease == nil || ctx == nil {
			t.Fatalf("WithContext(nil) returned nil (%v, %v)", lease, ctx)
		}
		if got := FromContext(ctx); got != lease {
			t.Fatalf("FromContext(ctx) = %p, want %p", got, lease)
		}
		if ctx.Err() != nil {
			t.Fatalf("ctx.Err() = %v, want nil", ctx.Err())
		}
		if _, ok := ctx.Deadline(); ok {
			t.Fatal("unexpected deadline on background context")
		}
		lease.Release()
		if ctx.Err() != nil {
			t.Fatalf("ctx.Err() after Release() = %v, want nil", ctx.Err())
		}
	})

	t.Run("preserves parent values deadline cancellation and child wrapping", func(t *testing.T) {
		type keyType struct{}
		deadline := time.Now().Add(5 * time.Second)
		parent, cancel := context.WithDeadline(context.WithValue(context.Background(), keyType{}, "v1"), deadline)
		defer cancel()

		lease, ctx := WithContext(parent)
		if got := FromContext(ctx); got != lease {
			t.Fatalf("FromContext(ctx) = %p, want %p", got, lease)
		}
		if got := ctx.Value(keyType{}); got != "v1" {
			t.Fatalf("ctx.Value(parentKey) = %v, want v1", got)
		}
		gotDeadline, ok := ctx.Deadline()
		if !ok || !gotDeadline.Equal(deadline) {
			t.Fatalf("Deadline() = (%v, %v), want (%v, true)", gotDeadline, ok, deadline)
		}
		child, childCancel := context.WithCancel(context.WithValue(ctx, "k2", "v2"))
		defer childCancel()
		if got := FromContext(child); got != lease {
			t.Fatalf("FromContext(child) = %p, want %p", got, lease)
		}
		if got := child.Value(keyType{}); got != "v1" {
			t.Fatalf("child.Value(parentKey) = %v, want v1", got)
		}

		cancel()
		select {
		case <-ctx.Done():
		default:
			t.Fatal("ctx.Done() did not close after parent cancel")
		}
		if ctx.Err() != context.Canceled {
			t.Fatalf("ctx.Err() = %v, want context.Canceled", ctx.Err())
		}

		lease.Release()
		// Late borrows after Release must fall back to plain heap without racing.
		pool := NewSlicePool[int](64)
		s := pool.MakeLen(lease, 8)
		if len(s) != 8 {
			t.Fatalf("late MakeLen = %d, want 8", len(s))
		}
		if buf := lease.BorrowChunk(128); buf != nil {
			t.Fatalf("late BorrowChunk = len %d, want nil", len(buf))
		}
	})
}

func BenchmarkWithContextRelease(b *testing.B) {
	parent := context.Background()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		lease, ctx := WithContext(parent)
		if FromContext(ctx) != lease {
			b.Fatal("lease lookup failed")
		}
		lease.Release()
	}
}
