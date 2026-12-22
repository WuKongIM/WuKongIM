package types

import "testing"

// TestNormalizeSessionOptionsZeroAllocOptContract verifies all failure modes
// for eliminating boolPtr(true) heap allocations on pre-normalized SessionOptions:
//  1. Calling NormalizeSessionOptions on an options struct with non-nil
//     CloseOnHandlerError MUST incur 0 allocations/op.
//  2. Calling NormalizeSessionOptions on zero-value SessionOptions{} MUST still
//     return CloseOnHandlerError == true and all documented default fields.
//  3. Mutating *opt.CloseOnHandlerError on one returned struct MUST NOT affect
//     subsequent NormalizeSessionOptions(SessionOptions{}) calls (no shared
//     mutable *bool pointer).
func TestNormalizeSessionOptionsZeroAllocOptContract(t *testing.T) {
	def1 := NormalizeSessionOptions(SessionOptions{})
	if def1.CloseOnHandlerError == nil || !*def1.CloseOnHandlerError {
		t.Fatalf("NormalizeSessionOptions(zero).CloseOnHandlerError = %v, want true", def1.CloseOnHandlerError)
	}
	*def1.CloseOnHandlerError = false
	def2 := NormalizeSessionOptions(SessionOptions{})
	if def2.CloseOnHandlerError == nil || !*def2.CloseOnHandlerError {
		t.Fatalf("mutating prior CloseOnHandlerError leaked into next NormalizeSessionOptions call")
	}

	pre := DefaultSessionOptions()
	allocs := testing.AllocsPerRun(1000, func() {
		got := NormalizeSessionOptions(pre)
		if got.MaxInboundBytes == 0 || got.CloseOnHandlerError == nil {
			t.Fatal("unexpected normalized options")
		}
	})
	if allocs != 0 {
		t.Fatalf("NormalizeSessionOptions(pre-normalized) allocs/op = %.1f, want 0", allocs)
	}
}
