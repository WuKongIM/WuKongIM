package proxy

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/stretchr/testify/require"
)

type sendPermBatchedTestCluster struct {
	sendPermissionTestCluster
}

func (c *sendPermBatchedTestCluster) ReadSlotBarriers(ctx context.Context, slots []multiraft.SlotID) []error {
	errs := make([]error, len(slots))
	for i, s := range slots {
		errs[i] = c.ReadSlotBarrier(ctx, s)
	}
	return errs
}

// TestSendPermissionServeDecodeFreelistOptContract defines all failure modes for
// Target 1:
//  1. sendPermScratchMaxCap covers steady-state 64-call cohorts (up to 1024 reads)
//     so 300-read cohorts reuse serve/route/req/reply scratch slices instead of
//     dropping them to nil every batch.
//  2. sendPermServeScratch, sendPermReqDecodeScratch, and sendPermReplyDecodeScratch
//     survive runtime.GC() in bounded GC-surviving freelists with 0 allocs/op.
//  3. Slices > sendPermScratchMaxCap drop on release, and retained slices clear
//     all element references before returning to the freelist.
//  4. serveAdmittedSendPermissionsBatchedInto + ReadPermissionSnapshotInto reuse
//     pre-sized power-of-2 slices with zero steady-state slice reallocations across
//     growing/repeating cohorts, and concurrent borrow/release passes -race.
func TestSendPermissionServeDecodeFreelistOptContract(t *testing.T) {
	require.GreaterOrEqual(t, sendPermScratchMaxCap, 1024, "sendPermScratchMaxCap must cover >= 1024-read cohorts")

	t.Run("freelist_survives_gc_and_clears_references", func(t *testing.T) {
		const batchCap = 384 // exceeds legacy 256 cap, within 1024 cap

		serve := borrowSendPermServeScratch()
		serve.allKeys = append(make([]string, 0, batchCap), "k-stale")
		serve.flatReads = append(make([]metadb.PermissionFactRead, 0, batchCap), metadb.PermissionFactRead{UID: "u-stale"})
		serve.facts = append(make([]metadb.PermissionFact, 0, batchCap), metadb.PermissionFact{Found: true})
		serve.preRoutes = append(make([]SendPermissionRoute, 0, batchCap), SendPermissionRoute{HashSlot: 7})
		serve.postRoutes = append(make([]SendPermissionRoute, 0, batchCap), SendPermissionRoute{HashSlot: 9})
		releaseSendPermServeScratch(serve)

		reqSc := borrowSendPermReqDecodeScratch()
		reqSc.groups = append(make([]sendPermissionGroup, 0, 32), sendPermissionGroup{Fence: SendPermissionFence{SlotID: 3}})
		reqSc.reads = append(make([]sendPermissionRead, 0, batchCap), sendPermissionRead{Index: 5})
		releaseSendPermReqDecodeScratch(reqSc)

		repSc := borrowSendPermReplyDecodeScratch()
		repSc.groups = append(make([]sendPermissionGroupReply, 0, 32), sendPermissionGroupReply{Status: "ok"})
		repSc.values = append(make([]sendPermissionValue, 0, batchCap), sendPermissionValue{Index: 9})
		releaseSendPermReplyDecodeScratch(repSc)

		runtime.GC()
		runtime.GC()

		gotServe := borrowSendPermServeScratch()
		require.GreaterOrEqual(t, cap(gotServe.allKeys), batchCap, "serve.allKeys lost capacity across GC or 256 cap")
		require.GreaterOrEqual(t, cap(gotServe.flatReads), batchCap, "serve.flatReads lost capacity across GC or 256 cap")
		require.GreaterOrEqual(t, cap(gotServe.facts), batchCap, "serve.facts lost capacity across GC or 256 cap")
		require.GreaterOrEqual(t, cap(gotServe.postRoutes), batchCap, "serve.postRoutes lost capacity across GC or 256 cap")
		require.Empty(t, gotServe.allKeys[:cap(gotServe.allKeys)][0], "serve.allKeys must be cleared on release")
		require.Empty(t, gotServe.flatReads[:cap(gotServe.flatReads)][0].UID, "serve.flatReads must be cleared on release")
		require.False(t, gotServe.facts[:cap(gotServe.facts)][0].Found, "serve.facts must be cleared on release")
		releaseSendPermServeScratch(gotServe)

		gotReq := borrowSendPermReqDecodeScratch()
		require.GreaterOrEqual(t, cap(gotReq.reads), batchCap, "reqDecode.reads lost capacity across GC or 256 cap")
		require.Equal(t, 0, gotReq.reads[:cap(gotReq.reads)][0].Index, "reqDecode.reads must be cleared on release")
		releaseSendPermReqDecodeScratch(gotReq)

		gotRep := borrowSendPermReplyDecodeScratch()
		require.GreaterOrEqual(t, cap(gotRep.values), batchCap, "replyDecode.values lost capacity across GC or 256 cap")
		require.Equal(t, 0, gotRep.values[:cap(gotRep.values)][0].Index, "replyDecode.values must be cleared on release")
		releaseSendPermReplyDecodeScratch(gotRep)

		if !raceEnabled {
			allocs := testing.AllocsPerRun(50, func() {
				s := borrowSendPermServeScratch()
				releaseSendPermServeScratch(s)
				rq := borrowSendPermReqDecodeScratch()
				releaseSendPermReqDecodeScratch(rq)
				rp := borrowSendPermReplyDecodeScratch()
				releaseSendPermReplyDecodeScratch(rp)
			})
			require.Equal(t, 0.0, allocs, "steady-state borrow/release must allocate 0")
		}
	})

	t.Run("oversized_slices_dropped_on_release", func(t *testing.T) {
		over := sendPermScratchMaxCap + 32

		s := borrowSendPermServeScratch()
		s.allKeys = make([]string, 0, over)
		s.flatReads = make([]metadb.PermissionFactRead, 0, over)
		s.facts = make([]metadb.PermissionFact, 0, over)
		releaseSendPermServeScratch(s)
		require.Nil(t, s.allKeys)
		require.Nil(t, s.flatReads)
		require.Nil(t, s.facts)

		rq := borrowSendPermReqDecodeScratch()
		rq.reads = make([]sendPermissionRead, 0, over)
		releaseSendPermReqDecodeScratch(rq)
		require.Nil(t, rq.reads)

		rp := borrowSendPermReplyDecodeScratch()
		rp.values = make([]sendPermissionValue, 0, over)
		releaseSendPermReplyDecodeScratch(rp)
		require.Nil(t, rp.values)
	})

	t.Run("batched_300_read_cohort_reuses_pre_sized_buffers", func(t *testing.T) {
		db, err := metadb.Open(t.TempDir())
		require.NoError(t, err)
		defer db.Close()

		cl := &sendPermBatchedTestCluster{sendPermissionTestCluster: sendPermissionTestCluster{node: 2}}
		store := New(cl, db)

		wb := db.NewWriteBatch()
		for i := 0; i < 32; i++ {
			uid := fmt.Sprintf("u-%02d", i)
			_, err = wb.ApplySendBan(cl.HashSlotForKey(uid), metadb.SendBanMutation{UID: uid, SendBan: int64(i % 2)})
			require.NoError(t, err)
		}
		require.NoError(t, wb.Commit())
		require.NoError(t, wb.Close())

		const nReads = 300
		reads := make([]sendPermissionRead, nReads)
		for i := 0; i < nReads; i++ {
			uid := fmt.Sprintf("u-%02d", i%32)
			reads[i] = sendPermissionRead{
				Index:    i,
				HashSlot: cl.HashSlotForKey(uid),
				Read:     PermissionMetadataRead{Kind: PermissionMetadataReadUserSendPolicy, UID: uid},
			}
		}
		fence := cl.SendPermissionRoutes([]string{"u-00"})[0].Fence
		req := sendPermissionRequest{
			Format: 1,
			Groups: []sendPermissionGroup{{
				Fence: fence,
				Reads: reads,
			}},
		}
		replyScratch := borrowSendPermReplyDecodeScratch()
		defer releaseSendPermReplyDecodeScratch(replyScratch)

		outGroups := make([]sendPermissionGroupReply, 1)
		store.serveAdmittedSendPermissionsBatchedInto(context.Background(), req, outGroups, nReads, cl, replyScratch)
		require.Equal(t, "ok", outGroups[0].Status)
		require.Len(t, outGroups[0].Results, nReads)
		require.GreaterOrEqual(t, cap(replyScratch.values), 512, "resultsSlab should grow to power-of-2 cap >= 512")
		for i := 0; i < nReads; i++ {
			require.Equal(t, int64((i%32)%2), outGroups[0].Results[i].Fact.UserPolicy.SendBan)
		}

		// Second call with slightly larger cohort (320 <= 512) must reuse replyScratch.values without reallocating.
		reads320 := append(reads, reads[:20]...)
		for i := nReads; i < len(reads320); i++ {
			reads320[i].Index = i
		}
		req.Groups[0].Reads = reads320
		prevCap := cap(replyScratch.values)
		store.serveAdmittedSendPermissionsBatchedInto(context.Background(), req, outGroups, len(reads320), cl, replyScratch)
		require.Equal(t, "ok", outGroups[0].Status)
		require.Len(t, outGroups[0].Results, len(reads320))
		require.Equal(t, prevCap, cap(replyScratch.values), "growing 300->320 inside 512 pow2 bucket must not reallocate")
	})

	t.Run("concurrent_freelist_race", func(t *testing.T) {
		var wg sync.WaitGroup
		for g := 0; g < 16; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 64; i++ {
					s := borrowSendPermServeScratch()
					s.allKeys = append(s.allKeys, "k")
					releaseSendPermServeScratch(s)
					rq := borrowSendPermReqDecodeScratch()
					rq.reads = append(rq.reads, sendPermissionRead{Index: i})
					releaseSendPermReqDecodeScratch(rq)
					rp := borrowSendPermReplyDecodeScratch()
					rp.values = append(rp.values, sendPermissionValue{Index: i})
					releaseSendPermReplyDecodeScratch(rp)
				}
			}()
		}
		wg.Wait()
	})
}
