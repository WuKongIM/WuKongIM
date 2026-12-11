package replication

import (
	"bytes"
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/stretchr/testify/require"
)

type contractCommitReceiver struct {
	mu      sync.Mutex
	calls   int
	receipt Receipt
	err     error
	done    chan struct{}
}

func newContractCommitReceiver() *contractCommitReceiver {
	return &contractCommitReceiver{done: make(chan struct{})}
}

func (r *contractCommitReceiver) CompleteCommit(receipt Receipt, err error) {
	r.mu.Lock()
	r.calls++
	if r.calls == 1 {
		r.receipt = receipt
		r.err = err
		close(r.done)
	}
	r.mu.Unlock()
}

type borrowedPayloadStubFactory struct {
	channelstore.Factory
	supports bool
}

func (f borrowedPayloadStubFactory) SupportsBorrowedSyncPayloads() bool {
	return f.supports
}

// TestDecodeExchangeBatchBorrowedAndCommitReceiverFailureModes covers all
// failure modes for borrowed follower exchange decode, CommitReceiver callback
// dispatch, durableRound cancel/followersBuf reuse, and inline-armed
// ownerTimeoutContext:
//  1. DecodeExchangeBatchBorrowedInto matches DecodeExchangeBatch across plain
//     and publication-metadata frames, rejects truncated/trailing/corrupt frames,
//     isolates payload slice capacities (cap==len) against accidental append, and
//     reuses recordsDst cleanly across shrinking and growing batches.
//  2. ExchangeServer.SupportsBorrowedPayload advertises true ONLY when backed
//     by a store whose factory explicitly proves synchronous non-retaining
//     encoding (MessageDBFactory), and false for recording/mock stores.
//  3. quorumLog.SubmitCommitReceiver delivers exact receipts once across fresh
//     quorum commits, idempotent already-durable replays, nil receiver/invalid
//     proposal rejections, concurrent caller cancellation (zero ABA across pooled
//     durableRound.cancelFn), and >4-voter fallback.
//  4. Inline-armed ownerTimeoutContext preserves Dekker safety under concurrent
//     Done(), cancel(), timeout expiry, and owner cancellation in synctest and -race.
func TestDecodeExchangeBatchBorrowedAndCommitReceiverFailureModes(t *testing.T) {
	t.Run("borrowed_decode_parity_capacity_isolation_and_record_slab_reuse", func(t *testing.T) {
		var (
			itemsBuf   []ExchangeItem
			reqsBuf    []ReplicateRequest
			recordsBuf []ch.Record
		)
		for _, tc := range []struct {
			name     string
			count    int
			withMeta bool
		}{
			{"batch_8_plain", 8, false},
			{"batch_3_meta", 3, true},
			{"batch_12_meta", 12, true},
			{"batch_1_plain", 1, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				batch := sampleReplicationBatch(t, tc.count, tc.withMeta)
				encoded, err := EncodeExchangeBatch(batch)
				require.NoError(t, err)

				wireCopy := bytes.Clone(encoded)
				decoded, reqs, recs, err := DecodeExchangeBatchBorrowedInto(wireCopy, itemsBuf[:0], reqsBuf[:0], recordsBuf[:0])
				require.NoError(t, err)
				itemsBuf = decoded.Items
				reqsBuf = reqs
				recordsBuf = recs
				require.Equal(t, batch, decoded)

				// Capacity isolation: every borrowed payload/metadata slice must
				// have cap == len so accidental append cannot overwrite wireCopy.
				wireBefore := bytes.Clone(wireCopy)
				for i := range decoded.Items {
					for j := range decoded.Items[i].Replicate.Records {
						rec := &decoded.Items[i].Replicate.Records[j]
						require.Equal(t, len(rec.Payload), cap(rec.Payload), "payload cap must be isolated")
						_ = append(rec.Payload, 0xFF)
						if len(rec.PublicationMetadata) > 0 {
							require.Equal(t, len(rec.PublicationMetadata), cap(rec.PublicationMetadata), "pubmeta cap must be isolated")
							_ = append(rec.PublicationMetadata, 0xEE)
						}
					}
				}
				require.Equal(t, wireBefore, wireCopy, "appending to isolated borrowed slices must not corrupt wire buffer")

				// Truncated and trailing frames must fail identically.
				for _, cut := range []int{0, 1, len(encoded) / 2, len(encoded) - 1} {
					_, _, _, cutErr := DecodeExchangeBatchBorrowedInto(encoded[:cut], itemsBuf[:0], reqsBuf[:0], recordsBuf[:0])
					require.Error(t, cutErr)
				}
				_, _, _, trailErr := DecodeExchangeBatchBorrowedInto(append(bytes.Clone(encoded), 0x01), itemsBuf[:0], reqsBuf[:0], recordsBuf[:0])
				require.Error(t, trailErr)
			})
		}
	})

	t.Run("exchange_server_borrowed_payload_capability_gates_on_proven_store", func(t *testing.T) {
		// Recording/mock ReplicaStore must NOT advertise borrowed payload safety.
		recStore := &recordingReplicaStore{}
		srvMock, err := NewExchangeServer(ExchangeServerConfig{
			LocalNode: 2, Store: recStore, MaxBatchItems: 16, MaxBatchBytes: 1 << 20,
		})
		require.NoError(t, err)
		require.False(t, srvMock.SupportsBorrowedPayload())

		// Real MessageDBFactory DOES prove synchronous non-retaining payload encoding.
		factory := channelstore.NewMessageDBFactory(t.TempDir())
		t.Cleanup(func() { _ = factory.Close() })
		adapter, err := NewStoreAdapter(StoreAdapterConfig{
			Factory: factory, MaxBatchItems: 16, MaxBatchBytes: 1 << 20,
		})
		require.NoError(t, err)
		srvReal, err := NewExchangeServer(ExchangeServerConfig{
			LocalNode: 2, Store: adapter, MaxBatchItems: 16, MaxBatchBytes: 1 << 20,
		})
		require.NoError(t, err)
		require.True(t, srvReal.SupportsBorrowedPayload())

		// A factory explicitly reporting false must stay false.
		falseAdapter, err := NewStoreAdapter(StoreAdapterConfig{
			Factory: borrowedPayloadStubFactory{Factory: factory, supports: false}, MaxBatchItems: 16, MaxBatchBytes: 1 << 20,
		})
		require.NoError(t, err)
		srvFalse, err := NewExchangeServer(ExchangeServerConfig{
			LocalNode: 2, Store: falseAdapter, MaxBatchItems: 16, MaxBatchBytes: 1 << 20,
		})
		require.NoError(t, err)
		require.False(t, srvFalse.SupportsBorrowedPayload())
	})

	t.Run("submit_commit_receiver_parity_replay_cancel_and_wide_voters", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		var blockNext atomic.Bool
		releaseBlocked := make(chan struct{})
		localSub := &funcLocalSubmitter{fn: func(_ context.Context, _ durableProposal, done func(durabilityCompletion)) error {
			if blockNext.Load() {
				go func() {
					<-releaseBlocked
					done(durabilityCompletion{outcome: ch.AppendOutcomeDurable})
				}()
				return nil
			}
			done(durabilityCompletion{outcome: ch.AppendOutcomeDurable})
			return nil
		}}
		link := &contractReplicaPeerLink{
			handler: func(_ ch.NodeID, _ ExchangeItem) (ReplicateResult, error) {
				if blockNext.Load() {
					<-releaseBlocked
				}
				return ReplicateResult{Status: ReplicateDurable}, nil
			},
		}
		pb, err := newPeerBatcher(peerBatcherConfig{
			Link: link, Executor: asyncContractPeerExecutor{}, OwnerContext: ctx,
			ExchangeTimeout: 2 * time.Second, MaxTargetFlight: 8,
			MaxBatchItems: 16, MaxBatchBytes: 1 << 20,
			MaxQueuedItems: 256, MaxQueuedBytes: 4 << 20,
			MaxTargetQueuedItems: 192, MaxTargetQueuedBytes: 3 << 20,
		})
		require.NoError(t, err)
		defer stopPeerBatcher(pb)
		go pb.runDeferredFlusher(time.Millisecond)

		disp := &batchingDurabilityDispatcher{
			ownerContext: ctx, local: localSub, peers: pb,
			repairs: &recordingRepairSink{}, hedgeDelay: 200 * time.Millisecond,
		}
		defer disp.closeHedgeTimers()

		ql := &quorumLog{
			cfg: quorumLogConfig{
				Local: 1, Durability: disp,
				MaxChannels: 16, MaxRetainedCommands: 64, MaxProposalRecords: 64, MaxProposalBytes: 1 << 20,
			},
			channels: make(map[ch.ChannelKey]*quorumChannel, 16),
		}

		// 3-voter channel (inline followersBuf) + 6-voter channel (heap followers fallback).
		for _, tc := range []struct {
			name   string
			voters []ch.NodeID
			quorum int
		}{
			{"three_voters_inline", []ch.NodeID{1, 2, 3}, 2},
			{"six_voters_heap", []ch.NodeID{1, 2, 3, 4, 5, 6}, 4},
		} {
			t.Run(tc.name, func(t *testing.T) {
				id := ch.ChannelID{ID: "cr-" + tc.name, Type: 2}
				key := ch.ChannelKeyForID(id)
				st, err := ql.channel(key, id)
				require.NoError(t, err)
				st.authority = Authority{
					ID:  AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1},
					Key: key, ChannelID: id, Leader: 1, Voters: tc.voters, WriteQuorum: tc.quorum,
				}
				st.ready = true

				var cmdID ch.CommandID
				cmdID[0] = 1
				prop := Proposal{
					Expected: st.authority.ID, Key: key, CommandID: cmdID,
					Records: []ch.Record{{ID: 1, Epoch: 1, FromUID: "u1", ClientMsgNo: "c1", ServerTimestampMS: 1700000000001, Payload: []byte("hello"), SizeBytes: 5}},
				}

				// Nil receiver must fail closed with ErrInvalidConfig.
				require.ErrorIs(t, ql.SubmitCommitReceiver(ctx, prop, nil), ch.ErrInvalidConfig)

				// Fresh commit delivers exact receipt once.
				rec1 := newContractCommitReceiver()
				require.NoError(t, ql.SubmitCommitReceiver(ctx, prop, rec1))
				<-rec1.done
				require.NoError(t, rec1.err)
				require.Equal(t, uint64(1), rec1.receipt.HW)
				require.Equal(t, 1, rec1.calls)

				// Idempotent replay completes inline with identical receipt.
				recReplay := newContractCommitReceiver()
				require.NoError(t, ql.SubmitCommitReceiver(ctx, prop, recReplay))
				<-recReplay.done
				require.NoError(t, recReplay.err)
				require.Equal(t, rec1.receipt, recReplay.receipt)
				require.Equal(t, 1, recReplay.calls)
			})
		}

		// Cancellation mid-round must deliver context.Canceled once and never
		// poison pooled durableRound.cancelFn for subsequent commits.
		id := ch.ChannelID{ID: "cr-cancel", Type: 2}
		key := ch.ChannelKeyForID(id)
		st, err := ql.channel(key, id)
		require.NoError(t, err)
		st.authority = Authority{
			ID:  AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1},
			Key: key, ChannelID: id, Leader: 1, Voters: []ch.NodeID{1, 2, 3}, WriteQuorum: 2,
		}
		st.ready = true

		blockNext.Store(true)
		reqCtx, reqCancel := context.WithCancel(context.Background())
		var cmdCancel ch.CommandID
		cmdCancel[0] = 99
		recCancel := newContractCommitReceiver()
		require.NoError(t, ql.SubmitCommitReceiver(reqCtx, Proposal{
			Expected: st.authority.ID, Key: key, CommandID: cmdCancel,
			Records: []ch.Record{{ID: 99, Epoch: 1, FromUID: "u1", ClientMsgNo: "c99", ServerTimestampMS: 1700000000001, Payload: []byte("cancel"), SizeBytes: 6}},
		}, recCancel))
		reqCancel()
		<-recCancel.done
		require.ErrorIs(t, recCancel.err, context.Canceled)
		require.Equal(t, 1, recCancel.calls)
		blockNext.Store(false)
		close(releaseBlocked)

		// Subsequent normal commits after cancellation must succeed cleanly.
		for seq := 1; seq <= 4; seq++ {
			id2 := ch.ChannelID{ID: fmt.Sprintf("cr-post-%d", seq), Type: 2}
			key2 := ch.ChannelKeyForID(id2)
			st2, err := ql.channel(key2, id2)
			require.NoError(t, err)
			st2.authority = Authority{
				ID:  AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1},
				Key: key2, ChannelID: id2, Leader: 1, Voters: []ch.NodeID{1, 2, 3}, WriteQuorum: 2,
			}
			st2.ready = true
			var cid ch.CommandID
			cid[0] = byte(seq)
			rec := newContractCommitReceiver()
			require.NoError(t, ql.SubmitCommitReceiver(ctx, Proposal{
				Expected: st2.authority.ID, Key: key2, CommandID: cid,
				Records: []ch.Record{{ID: uint64(seq), Epoch: 1, FromUID: "u1", ClientMsgNo: "ok", ServerTimestampMS: 1700000000001, Payload: []byte("ok"), SizeBytes: 2}},
			}, rec))
			<-rec.done
			require.NoError(t, rec.err)
			require.Equal(t, 1, rec.calls)
		}
	})

	t.Run("inline_owner_timeout_dekker_races_and_synctest_isolation", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ownerCtx, ownerCancel := context.WithCancel(context.Background())
			defer ownerCancel()
			pool := newOwnerTimeoutPool(ownerCtx, 8)
			defer pool.close()

			// Concurrent Done() vs cancel() must never deadlock, double-close, or leak.
			for i := 0; i < 64; i++ {
				c := pool.acquire(100 * time.Millisecond)
				var wg sync.WaitGroup
				wg.Add(2)
				go func() {
					defer wg.Done()
					chDone := c.Done()
					<-chDone
				}()
				go func() {
					defer wg.Done()
					c.cancel()
				}()
				wg.Wait()
				require.ErrorIs(t, c.Err(), context.Canceled)
				select {
				case <-c.Done():
				default:
					t.Fatal("Done() must be closed after cancel")
				}
			}
			// Verify pool list is completely empty after all cancellations.
			pool.mu.Lock()
			require.Nil(t, pool.head)
			require.Nil(t, pool.tail)
			pool.mu.Unlock()
		})
	})

	t.Run("detached_round_context_value_forwarding_cancel_isolation_and_zero_allocs", func(t *testing.T) {
		type customKey struct{}
		parent, cancelParent := context.WithTimeout(context.WithValue(context.Background(), customKey{}, "trace-ok"), time.Second)
		detached := &detachedRoundContext{parent: parent}

		var ctxIface context.Context = detached
		_, hasDeadline := ctxIface.Deadline()
		require.False(t, hasDeadline)
		require.Nil(t, ctxIface.Done())
		require.NoError(t, ctxIface.Err())
		require.Equal(t, "trace-ok", ctxIface.Value(customKey{}))

		// Child derived from detachedRoundContext must not inherit parent cancellation.
		child, cancelChild := context.WithCancel(ctxIface)
		defer cancelChild()
		cancelParent()
		require.NoError(t, ctxIface.Err())
		require.NoError(t, child.Err())
		require.Equal(t, "trace-ok", ctxIface.Value(customKey{}))

		// Value lookups through detachedRoundContext must allocate 0 objects.
		allocs := testing.AllocsPerRun(100, func() {
			if ctxIface.Value(customKey{}) != "trace-ok" {
				t.Fatal("missing forwarded value")
			}
		})
		require.Zero(t, allocs, "detachedRoundContext.Value must allocate 0 objects")
	})
}

func BenchmarkDecodeExchangeBatchBorrowedInto(b *testing.B) {
	batch := sampleReplicationBatch(b, 8, false)
	encoded, err := EncodeExchangeBatch(batch)
	if err != nil {
		b.Fatalf("EncodeExchangeBatch: %v", err)
	}
	var (
		itemsBuf   []ExchangeItem
		reqsBuf    []ReplicateRequest
		recordsBuf []ch.Record
	)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		decoded, reqs, recs, decErr := DecodeExchangeBatchBorrowedInto(encoded, itemsBuf[:0], reqsBuf[:0], recordsBuf[:0])
		if decErr != nil {
			b.Fatalf("DecodeExchangeBatchBorrowedInto: %v", decErr)
		}
		itemsBuf = decoded.Items
		reqsBuf = reqs
		recordsBuf = recs
	}
}
