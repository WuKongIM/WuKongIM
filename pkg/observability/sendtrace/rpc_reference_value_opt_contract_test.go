package sendtrace

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAppendRPCReferenceValueFromOptContract(t *testing.T) {
	t.Run("nil_and_missing_context_return_false", func(t *testing.T) {
		ref, ok := AppendRPCReferenceValueFrom(nil)
		require.False(t, ok)
		require.Equal(t, RPCReference{}, ref)

		ref, ok = AppendRPCReferenceValueFrom(context.Background())
		require.False(t, ok)
		require.Equal(t, RPCReference{}, ref)
	})

	t.Run("valid_reference_matches_pointer_variant", func(t *testing.T) {
		want := RPCReference{State: "local_untraced"}
		ctx := WithAppendRPCReference(context.Background(), want)

		gotVal, ok := AppendRPCReferenceValueFrom(ctx)
		require.True(t, ok)
		require.Equal(t, want, gotVal)

		gotPtr := AppendRPCReferenceFrom(ctx)
		require.NotNil(t, gotPtr)
		require.Equal(t, want, *gotPtr)
	})
}

func BenchmarkAppendRPCReferenceValueFrom(b *testing.B) {
	ctx := WithAppendRPCReference(context.Background(), RPCReference{State: "local_untraced"})

	b.Run("value", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			ref, ok := AppendRPCReferenceValueFrom(ctx)
			if !ok || ref.State == "" {
				b.Fatal("missing")
			}
		}
	})

	b.Run("pointer", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			ref := AppendRPCReferenceFrom(ctx)
			if ref == nil || ref.State == "" {
				b.Fatal("missing")
			}
		}
	})
}
