package mqttsession

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	contract "github.com/WuKongIM/WuKongIM/internal/contracts/mqttsession"
	"github.com/stretchr/testify/require"
)

func TestOwnerOperationLazyContextCancellationAndRaces(t *testing.T) {
	t.Run("parent cancel before and after Context materialization", func(t *testing.T) {
		r, now := ownerFixture(t, 2, 4)
		owner, err := r.Reserve(ownerClaim("client-a"), func(context.Context) error { return nil })
		require.NoError(t, err)
		require.NoError(t, r.Activate(owner, 1, now.Add(time.Second)))

		// Cancel parent BEFORE Context() is ever called.
		parent1, cancel1 := context.WithCancelCause(context.Background())
		op1, err := r.Begin(parent1, owner)
		require.NoError(t, err)
		cause1 := errors.New("parent-cancel-before-context")
		cancel1(cause1)
		ctx1 := op1.Context()
		<-ctx1.Done()
		require.ErrorIs(t, op1.Check(), context.Canceled)
		require.ErrorIs(t, ctx1.Err(), context.Canceled)
		require.ErrorIs(t, context.Cause(ctx1), cause1)
		op1.Done()

		// Cancel parent AFTER Context() is materialized.
		parent2, cancel2 := context.WithCancelCause(context.Background())
		op2, err := r.Begin(parent2, owner)
		require.NoError(t, err)
		ctx2 := op2.Context()
		require.NoError(t, ctx2.Err())
		cause2 := errors.New("parent-cancel-after-context")
		cancel2(cause2)
		<-ctx2.Done()
		require.ErrorIs(t, ctx2.Err(), context.Canceled)
		require.ErrorIs(t, context.Cause(ctx2), cause2)
		require.ErrorIs(t, op2.Check(), context.Canceled)
		op2.Done()
	})

	t.Run("Done before Context returns canceled context without leaking", func(t *testing.T) {
		r, now := ownerFixture(t, 2, 4)
		owner, err := r.Reserve(ownerClaim("client-b"), func(context.Context) error { return nil })
		require.NoError(t, err)
		require.NoError(t, r.Activate(owner, 1, now.Add(time.Second)))

		parent, cancel := context.WithCancel(context.Background())
		defer cancel()
		op, err := r.Begin(parent, owner)
		require.NoError(t, err)
		op.Done()
		op.Done() // idempotent
		require.ErrorIs(t, op.Check(), ErrOwnerFenced)
		require.ErrorIs(t, op.Context().Err(), context.Canceled)
	})

	t.Run("fence cancels both materialized and unmaterialized operations and Quiesce still drains", func(t *testing.T) {
		r, now := ownerFixture(t, 2, 4)
		owner, err := r.Reserve(ownerClaim("client-c"), func(context.Context) error { return nil })
		require.NoError(t, err)
		require.NoError(t, r.Activate(owner, 1, now.Add(time.Second)))

		opNoCtx, err := r.Begin(context.Background(), owner)
		require.NoError(t, err)
		opWithCtx, err := r.Begin(context.Background(), owner)
		require.NoError(t, err)
		matCtx := opWithCtx.Context()

		quiesceDone := make(chan error, 1)
		go func() {
			quiesceDone <- r.Quiesce(context.Background(), owner)
		}()

		<-matCtx.Done()
		require.ErrorIs(t, context.Cause(matCtx), ErrOwnerFenced)
		require.Error(t, opNoCtx.Check())
		require.ErrorIs(t, opNoCtx.Context().Err(), context.Canceled)
		require.ErrorIs(t, context.Cause(opNoCtx.Context()), ErrOwnerFenced)

		// Quiesce must not finish until BOTH operations call Done.
		opWithCtx.Done()
		select {
		case err := <-quiesceDone:
			t.Fatalf("Quiesce finished before unmaterialized op finished: %v", err)
		case <-time.After(15 * time.Millisecond):
		}
		opNoCtx.Done()
		require.NoError(t, <-quiesceDone)
	})

	t.Run("concurrent Context and Done calls are race-free", func(t *testing.T) {
		r, now := ownerFixture(t, 2, 16)
		owner, err := r.Reserve(ownerClaim("client-race"), func(context.Context) error { return nil })
		require.NoError(t, err)
		require.NoError(t, r.Activate(owner, 1, now.Add(time.Second)))

		for iter := 0; iter < 64; iter++ {
			parent, cancel := context.WithCancel(context.Background())
			op, err := r.Begin(parent, owner)
			require.NoError(t, err)
			var wg sync.WaitGroup
			wg.Add(4)
			go func() { defer wg.Done(); _ = op.Context().Err() }()
			go func() { defer wg.Done(); _ = op.Context().Err() }()
			go func() { defer wg.Done(); _ = op.Check() }()
			go func() { defer wg.Done(); op.Done() }()
			cancel()
			wg.Wait()
			require.Error(t, op.Context().Err())
		}
	})

	t.Run("error precedence between invalid and unknown owners stays exact", func(t *testing.T) {
		r, now := ownerFixture(t, 2, 4)
		validOwner, err := r.Reserve(ownerClaim("client-err"), func(context.Context) error { return nil })
		require.NoError(t, err)
		require.NoError(t, r.Activate(validOwner, 1, now.Add(time.Second)))

		invalidOwners := []contract.Owner{
			{},
			func() contract.Owner { o := validOwner; o.ConnectionID = 0; return o }(),
			func() contract.Owner { o := validOwner; o.BootID = "bad\x00boot"; return o }(),
			func() contract.Owner { o := validOwner; o.Key.Namespace = "   "; return o }(),
			func() contract.Owner { o := validOwner; o.Key.ClientID = strings.Repeat("x", 1025); return o }(),
			func() contract.Owner { o := validOwner; o.SessionGeneration = 0; return o }(),
		}
		for _, bad := range invalidOwners {
			_, err := r.Begin(context.Background(), bad)
			require.ErrorIs(t, err, ErrOwnerInvalid)
			require.ErrorIs(t, r.Fence(bad), ErrOwnerInvalid)
			require.ErrorIs(t, r.Quiesce(context.Background(), bad), ErrOwnerInvalid)
		}

		unknownOwners := []contract.Owner{
			func() contract.Owner { o := validOwner; o.NodeID = 999; return o }(),
			func() contract.Owner { o := validOwner; o.BootID = "other-boot"; return o }(),
			func() contract.Owner { o := validOwner; o.ConnectionID = validOwner.ConnectionID + 1; return o }(),
			func() contract.Owner { o := validOwner; o.OwnerGeneration++; return o }(),
		}
		for _, unk := range unknownOwners {
			_, err := r.Begin(context.Background(), unk)
			require.ErrorIs(t, err, ErrOwnerUnknown)
			require.ErrorIs(t, r.Fence(unk), ErrOwnerUnknown)
			require.ErrorIs(t, r.Quiesce(context.Background(), unk), ErrOwnerUnknown)
		}
	})
}

func benchOwnersFixture(b *testing.B) (*Owners, contract.Owner) {
	b.Helper()
	now := time.Now()
	r, err := NewOwners(OwnerOptions{
		NodeID: 7, BootID: "bench-boot", Capacity: 8, MaxOperations: 16,
		PendingTimeout: time.Second, MaxLease: time.Minute, CloseRetry: time.Second,
		Now: func() time.Time { return now },
	})
	if err != nil {
		b.Fatal(err)
	}
	owner, err := r.Reserve(ownerClaim("bench-client"), func(context.Context) error { return nil })
	if err != nil {
		b.Fatal(err)
	}
	if err := r.Activate(owner, 1, now.Add(time.Minute)); err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = r.Close(context.Background()) })
	return r, owner
}

func BenchmarkOwnersBeginCheckDoneNoContext(b *testing.B) {
	r, owner := benchOwnersFixture(b)
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		op, err := r.Begin(parent, owner)
		if err != nil {
			b.Fatal(err)
		}
		if err := op.Check(); err != nil {
			b.Fatal(err)
		}
		op.Done()
	}
}

func BenchmarkOwnersBeginCheckDoneWithContext(b *testing.B) {
	r, owner := benchOwnersFixture(b)
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		op, err := r.Begin(parent, owner)
		if err != nil {
			b.Fatal(err)
		}
		if op.Context().Err() != nil {
			b.Fatal("unexpected canceled context")
		}
		if err := op.Check(); err != nil {
			b.Fatal(err)
		}
		op.Done()
	}
}
