package proxy

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/stretchr/testify/require"
)

type strictProxyLocalTimerCtx struct {
	parent             context.Context
	mu                 sync.Mutex
	err                error
	notify             func()
	rejectLocalTimer   bool
	rejectCancelNotify bool
	doneCalls          atomic.Int32
	localInstalls      atomic.Int32
	localDetaches      atomic.Int32
	cancelInstalls     atomic.Int32
	cancelDetaches     atomic.Int32
}

func newStrictProxyLocalTimerCtx(parent context.Context) *strictProxyLocalTimerCtx {
	if parent == nil {
		parent = context.Background()
	}
	return &strictProxyLocalTimerCtx{parent: parent}
}

func (c *strictProxyLocalTimerCtx) Deadline() (time.Time, bool) {
	return time.Now().Add(time.Minute), true
}
func (c *strictProxyLocalTimerCtx) Value(key any) any { return c.parent.Value(key) }
func (c *strictProxyLocalTimerCtx) Err() error {
	c.mu.Lock()
	err := c.err
	c.mu.Unlock()
	if err != nil {
		return err
	}
	return c.parent.Err()
}
func (c *strictProxyLocalTimerCtx) Done() <-chan struct{} {
	c.doneCalls.Add(1)
	ch := make(chan struct{})
	close(ch)
	return ch
}
func (c *strictProxyLocalTimerCtx) InstallLocalTimerNotify(notify func()) (<-chan struct{}, bool, bool) {
	c.localInstalls.Add(1)
	c.mu.Lock()
	if c.err != nil || c.parent.Err() != nil {
		c.mu.Unlock()
		return nil, false, true
	}
	if c.rejectLocalTimer || c.notify != nil {
		c.mu.Unlock()
		return nil, false, false
	}
	c.notify = notify
	c.mu.Unlock()
	return c.parent.Done(), true, false
}
func (c *strictProxyLocalTimerCtx) DetachLocalTimerNotify() {
	c.localDetaches.Add(1)
	c.mu.Lock()
	c.notify = nil
	c.mu.Unlock()
}
func (c *strictProxyLocalTimerCtx) InstallCancelNotify(notify func()) (bool, bool) {
	c.cancelInstalls.Add(1)
	c.mu.Lock()
	if c.err != nil || c.parent.Err() != nil {
		c.mu.Unlock()
		return false, true
	}
	if c.rejectCancelNotify || c.notify != nil {
		c.mu.Unlock()
		return false, false
	}
	c.notify = notify
	c.mu.Unlock()
	return true, false
}
func (c *strictProxyLocalTimerCtx) DetachCancelNotify() {
	c.cancelDetaches.Add(1)
	c.mu.Lock()
	c.notify = nil
	c.mu.Unlock()
}
func (c *strictProxyLocalTimerCtx) expire(err error) {
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return
	}
	c.err = err
	fn := c.notify
	c.notify = nil
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// TestSendPermissionCohortWaitCancelNotifyOptContract defines all failure modes
// for using InstallLocalTimerNotify / InstallCancelNotify on the cohort wait
// path in ReadSendPermissionMetadataBatchInto before implementation:
//  1. Normal cohort wait uses InstallLocalTimerNotify / DetachLocalTimerNotify
//     and never calls InstallCancelNotify or ctx.Done().
//  2. Rejected InstallLocalTimerNotify falls back to InstallCancelNotify without
//     calling ctx.Done().
//  3. Mid-flight local timer expiry and mid-flight parent cancellation wake the
//     waiting cohort member promptly with exact context errors and detach cleanly.
//  4. Recycled sendPermissionCohortMember instances never carry a stale cancel
//     wakeup token into subsequent normal reads.
func TestSendPermissionCohortWaitCancelNotifyOptContract(t *testing.T) {
	db, err := metadb.Open(t.TempDir())
	require.NoError(t, err)
	defer db.Close()

	wb := db.NewWriteBatch()
	_, err = wb.ApplySendBan(1, metadb.SendBanMutation{UID: "u", SendBan: 1})
	require.NoError(t, err)
	require.NoError(t, wb.UpsertChannel(2, metadb.Channel{ChannelID: "g", ChannelType: 2, SendBan: 0}))
	require.NoError(t, wb.AddSubscribers(2, "g", 2, []string{"u"}))
	require.NoError(t, wb.Commit())
	require.NoError(t, wb.Close())

	reads3 := []PermissionMetadataRead{
		{Kind: PermissionMetadataReadUserSendPolicy, UID: "u"},
		{Kind: PermissionMetadataReadChannel, ChannelID: "g", ChannelType: 2},
		{Kind: PermissionMetadataReadSubscriberContains, ChannelID: "g", ChannelType: 2, UID: "u"},
	}

	store := New(&sendPermissionTestCluster{node: 2}, db)
	store.permissionCohortWindow = 2 * time.Millisecond
	defer store.CloseSendPermissionReads()

	var dst [4]PermissionMetadataReadResult

	// 1. Normal cohort wait uses InstallLocalTimerNotify with 0 Done()/InstallCancelNotify calls.
	for i := 0; i < 6; i++ {
		ctx := newStrictProxyLocalTimerCtx(context.Background())
		out := store.ReadSendPermissionMetadataBatchInto(ctx, reads3, dst[:0])
		require.Len(t, out, 3)
		require.NoError(t, out[0].Err)
		require.EqualValues(t, 1, out[0].UserPolicy.SendBan)
		require.EqualValues(t, 1, ctx.localInstalls.Load())
		require.EqualValues(t, 1, ctx.localDetaches.Load())
		require.EqualValues(t, 0, ctx.cancelInstalls.Load())
		require.EqualValues(t, 0, ctx.doneCalls.Load())
	}

	// 2. Rejected InstallLocalTimerNotify falls back to InstallCancelNotify with 0 Done() calls.
	ctxCN := newStrictProxyLocalTimerCtx(context.Background())
	ctxCN.rejectLocalTimer = true
	outCN := store.ReadSendPermissionMetadataBatchInto(ctxCN, reads3, dst[:0])
	require.Len(t, outCN, 3)
	require.NoError(t, outCN[0].Err)
	require.EqualValues(t, 1, ctxCN.cancelInstalls.Load())
	require.EqualValues(t, 1, ctxCN.cancelDetaches.Load())
	require.EqualValues(t, 0, ctxCN.doneCalls.Load())

	// 3. Mid-flight local timer expiry & parent cancel wake promptly without calling Done().
	store.permissionCohortWindow = 200 * time.Millisecond
	ctxExp := newStrictProxyLocalTimerCtx(context.Background())
	go func() {
		time.Sleep(15 * time.Millisecond)
		ctxExp.expire(context.DeadlineExceeded)
	}()
	outExp := store.ReadSendPermissionMetadataBatchInto(ctxExp, reads3, dst[:0])
	require.Len(t, outExp, 3)
	require.ErrorIs(t, outExp[0].Err, context.DeadlineExceeded)
	require.EqualValues(t, 1, ctxExp.localDetaches.Load())
	require.EqualValues(t, 0, ctxExp.doneCalls.Load())

	pCtx, pCancel := context.WithCancel(context.Background())
	ctxPar := newStrictProxyLocalTimerCtx(pCtx)
	go func() {
		time.Sleep(15 * time.Millisecond)
		pCancel()
	}()
	outPar := store.ReadSendPermissionMetadataBatchInto(ctxPar, reads3, dst[:0])
	require.Len(t, outPar, 3)
	require.ErrorIs(t, outPar[0].Err, context.Canceled)
	require.EqualValues(t, 1, ctxPar.localDetaches.Load())
	require.EqualValues(t, 0, ctxPar.doneCalls.Load())

	// 4. Subsequent normal reads after cancel/recycle must not observe stale cancel wakes.
	store.permissionCohortWindow = 2 * time.Millisecond
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var localDst [4]PermissionMetadataReadResult
			for iter := 0; iter < 10; iter++ {
				c := newStrictProxyLocalTimerCtx(context.Background())
				out := store.ReadSendPermissionMetadataBatchInto(c, reads3, localDst[:0])
				require.Len(t, out, 3)
				require.NoError(t, out[0].Err)
				require.EqualValues(t, 0, c.doneCalls.Load())
			}
		}()
	}
	wg.Wait()
}
