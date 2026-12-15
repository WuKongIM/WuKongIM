package fsm

import (
	"fmt"
	"strings"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/stretchr/testify/require"
)

// TestValidateSubscriberCommandLimitsFastPathOptContract defines all failure
// modes for zero-alloc raw-byte upper-bound validation in
// ValidateSubscriberCommandLimits and canonicalMembershipBatch:
//  1. Valid multi-UID slices within MaxSubscriberCommandUIDBytes pass with
//     0 B/op, 0 allocs/op (no encodeStringSet allocation).
//  2. Oversized distinct UID slices strictly reject with ErrInvalidArgument.
//  3. Duplicate-heavy slices whose raw byte sum exceeds MaxSubscriberCommandUIDBytes
//     but whose deduplicated encoded set fits within the limit MUST still pass
//     (exact parity with len(encodeStringSet(uids))).
//  4. Oversized UID count (> MaxSubscriberCommandUIDs) still rejects immediately.
func TestValidateSubscriberCommandLimitsFastPathOptContract(t *testing.T) {
	uids := make([]string, 32)
	for i := range uids {
		uids[i] = fmt.Sprintf("user-%04d", i)
	}
	require.NoError(t, ValidateSubscriberCommandLimits(uids))

	allocs := testing.AllocsPerRun(100, func() {
		if err := ValidateSubscriberCommandLimits(uids); err != nil {
			t.Fatalf("ValidateSubscriberCommandLimits: %v", err)
		}
	})
	if allocs != 0 {
		t.Fatalf("ValidateSubscriberCommandLimits(32 uids) allocs = %.1f, want 0", allocs)
	}

	// Failure mode 2: distinct UIDs whose encoded set exceeds MaxSubscriberCommandUIDBytes fail.
	longPrefix := strings.Repeat("a", 2048)
	tooLarge := make([]string, 40)
	for i := range tooLarge {
		tooLarge[i] = fmt.Sprintf("%s-%04d", longPrefix, i)
	}
	require.ErrorIs(t, ValidateSubscriberCommandLimits(tooLarge), metadb.ErrInvalidArgument)

	// Failure mode 3: duplicate-heavy slice whose raw sum exceeds limit but unique set fits passes.
	dupUID := strings.Repeat("d", 1024)
	dupHeavy := make([]string, 80)
	for i := range dupHeavy {
		dupHeavy[i] = dupUID
	}
	require.Greater(t, len(dupHeavy)*(len(dupUID)+1), MaxSubscriberCommandUIDBytes)
	require.NoError(t, ValidateSubscriberCommandLimits(dupHeavy))

	// Failure mode 4: count > MaxSubscriberCommandUIDs fails.
	tooMany := make([]string, MaxSubscriberCommandUIDs+1)
	for i := range tooMany {
		tooMany[i] = "u"
	}
	require.ErrorIs(t, ValidateSubscriberCommandLimits(tooMany), metadb.ErrInvalidArgument)
}
