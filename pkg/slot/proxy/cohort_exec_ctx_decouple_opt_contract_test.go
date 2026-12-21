package proxy

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestSendPermissionCohortRecyclesWhenExecCtxObservedOptContract verifies that
// decoupling cohortExecContext from sendPermissionCohort allows the large
// cohort struct (64 inline member slots + seal channel) to ALWAYS recycle even
// when Done() was observed on execCtx (e.g. remote transport RPC), while still
// retiring the observed cohortExecContext so late readers observe Canceled.
func TestSendPermissionCohortRecyclesWhenExecCtxObservedOptContract(t *testing.T) {
	store := &Store{}
	defer store.CloseSendPermissionReads()

	store.permissionCohortMu.Lock()
	c := store.newSendPermissionCohortLocked(time.Now().Add(time.Minute))
	store.permissionCohortWG.Done()
	store.permissionCohortMu.Unlock()

	oldExecCtx := c.execCtx
	oldSeal := c.seal
	oldExecCtx.setDeadline(time.Now().Add(time.Minute))

	// Simulate remote transport RPC observing ctx.Done().
	doneCh := oldExecCtx.Done()
	require.NotNil(t, doneCh)

	store.permissionCohortMu.Lock()
	c.cancel()
	delete(store.permissionCohorts, c)
	store.recycleSendPermissionCohortLocked(c)
	cohortPoolLen := len(store.permissionCohortPool)
	c2 := store.newSendPermissionCohortLocked(time.Now().Add(time.Minute))
	store.permissionCohortWG.Done()
	delete(store.permissionCohorts, c2)
	store.permissionCohortMu.Unlock()

	// The cohort struct and its seal channel MUST have been recycled.
	require.Equal(t, 1, cohortPoolLen, "sendPermissionCohort must recycle even when execCtx.Done() was observed")
	require.Same(t, c, c2, "next cohort must reuse recycled *sendPermissionCohort")
	require.Equal(t, oldSeal, c2.seal, "next cohort must reuse seal channel")

	// The observed cohortExecContext MUST be retired and distinct from c2.execCtx,
	// preserving context.Canceled for late readers without racing with c2.
	require.NotSame(t, oldExecCtx, c2.execCtx, "observed execCtx must be retired, never reused in place")
	<-doneCh
	require.ErrorIs(t, oldExecCtx.Err(), context.Canceled)
	require.NoError(t, c2.execCtx.Err())

	// When execCtx.Done() is NOT observed and timer disarms cleanly, BOTH cohort
	// AND execCtx recycle.
	c2.execCtx.setDeadline(time.Now().Add(time.Minute))
	reuseExecCtx := c2.execCtx
	store.permissionCohortMu.Lock()
	c2.cancel()
	store.recycleSendPermissionCohortLocked(c2)
	c3 := store.newSendPermissionCohortLocked(time.Now().Add(time.Minute))
	store.permissionCohortWG.Done()
	delete(store.permissionCohorts, c3)
	store.permissionCohortMu.Unlock()

	require.Same(t, c2, c3)
	require.Same(t, reuseExecCtx, c3.execCtx, "unobserved cleanly-canceled execCtx must also recycle")
}
