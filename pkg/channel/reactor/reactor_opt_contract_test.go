package reactor

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/machine"
	"github.com/WuKongIM/WuKongIM/pkg/channel/transport"
)

func TestFutureCompactStoragePreservesEveryResultVariantAndFirstWins(t *testing.T) {
	t.Parallel()

	errBoom := errors.New("boom")
	cases := []struct {
		name   string
		result Result
		check  func(t *testing.T, got Result)
	}{
		{
			name: "append_batch_ok",
			result: Result{
				AppendBatch: ch.AppendBatchResult{
					Items: []ch.AppendBatchItemResult{{MessageID: 10, MessageSeq: 12}},
				},
			},
			check: func(t *testing.T, got Result) {
				if len(got.AppendBatch.Items) != 1 || got.AppendBatch.Items[0].MessageID != 10 || got.AppendBatch.Items[0].MessageSeq != 12 || got.Err != nil {
					t.Fatalf("unexpected AppendBatch result: %+v", got)
				}
			},
		},
		{
			name: "append_batch_err",
			result: Result{
				AppendBatch: ch.AppendBatchResult{Items: []ch.AppendBatchItemResult{{MessageID: 5}}},
				Err:         errBoom,
			},
			check: func(t *testing.T, got Result) {
				if len(got.AppendBatch.Items) != 1 || got.AppendBatch.Items[0].MessageID != 5 || !errors.Is(got.Err, errBoom) {
					t.Fatalf("unexpected AppendBatch err result: %+v", got)
				}
			},
		},
		{
			name:   "err_only",
			result: Result{Err: ch.ErrBackpressured},
			check: func(t *testing.T, got Result) {
				if !errors.Is(got.Err, ch.ErrBackpressured) {
					t.Fatalf("unexpected Err result: %+v", got)
				}
			},
		},
		{
			name: "append_single",
			result: Result{
				Append: ch.AppendResult{MessageID: 77, MessageSeq: 3},
			},
			check: func(t *testing.T, got Result) {
				if got.Append.MessageID != 77 || got.Append.MessageSeq != 3 {
					t.Fatalf("unexpected Append result: %+v", got)
				}
			},
		},
		{
			name: "lookup_message",
			result: Result{
				LookupFound:   true,
				LookupMessage: ch.Message{MessageID: 99, MessageSeq: 3, FromUID: "u1"},
			},
			check: func(t *testing.T, got Result) {
				if !got.LookupFound || got.LookupMessage.MessageID != 99 || got.LookupMessage.FromUID != "u1" {
					t.Fatalf("unexpected Lookup result: %+v", got)
				}
			},
		},
		{
			name: "pull_and_snapshot_and_retention",
			result: Result{
				Pull:                           transport.PullResponse{LeaderHW: 42},
				RuntimeActivationRejectedTotal: 9,
				RetentionApply:                 ch.RetentionApplyResult{ThroughSeq: 12, LocalRetentionThroughSeq: 12},
			},
			check: func(t *testing.T, got Result) {
				if got.Pull.LeaderHW != 42 || got.RuntimeActivationRejectedTotal != 9 || got.RetentionApply.ThroughSeq != 12 || got.RetentionApply.LocalRetentionThroughSeq != 12 {
					t.Fatalf("unexpected cold variant result: %+v", got)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := NewFuture()
			hookCalled := 0
			f.beforeComplete = func(r Result) {
				hookCalled++
			}
			var wg sync.WaitGroup
			for i := 0; i < 4; i++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					if idx == 0 {
						f.Complete(tc.result)
					} else {
						f.Complete(tc.result)
					}
				}(i)
			}
			wg.Wait()
			if hookCalled != 1 {
				t.Fatalf("expected beforeComplete once, got %d", hookCalled)
			}
			got, err := f.Await(context.Background())
			if !errors.Is(err, tc.result.Err) {
				t.Fatalf("Await err=%v want=%v", err, tc.result.Err)
			}
			tc.check(t, got)
			// Second Complete after terminal must be ignored.
			f.Complete(Result{Err: ch.ErrClosed})
			tc.check(t, f.Result())
		})
	}
}

func TestAppendQueuePopProposalAndBatchRewindIsolation(t *testing.T) {
	t.Parallel()

	q := newAppendQueue(appendQueueConfig{
		MaxRecords:      64,
		MaxBytes:        1 << 20,
		MaxPending:      128,
		MaxPendingBytes: 4 << 20,
		MaxWait:         10 * time.Millisecond,
	})
	state := &machine.ChannelState{Key: "ch-q", Generation: 1, Epoch: 1, LeaderEpoch: 1}
	now := time.Now()

	// Repeated single push -> popProposal must drain cleanly without losing order or mutating records.
	for i := 1; i <= 20; i++ {
		rec := ch.Record{ID: uint64(i), Payload: []byte("body")}
		if err := q.push(appendRequest{
			opID:       ch.OpID(i),
			enqueuedAt: now,
			records:    []ch.Record{rec},
		}); err != nil {
			t.Fatalf("push %d: %v", i, err)
		}
		batch := q.popProposal(ch.OpID(i), state, now)
		if len(batch.requests) != 1 || len(batch.records) != 1 || batch.records[0].ID != uint64(i) {
			t.Fatalf("popProposal %d mismatch: %+v", i, batch)
		}
		if q.PendingRequests() != 0 || q.PendingBytes() != 0 {
			t.Fatalf("expected empty queue after popProposal %d", i)
		}
		q.storeBlocked = false
	}

	// Push 3, popProposal 1, restoreFront, then popBatch all 3.
	for i := 1; i <= 3; i++ {
		if err := q.push(appendRequest{
			opID:       ch.OpID(100 + i),
			enqueuedAt: now,
			records:    []ch.Record{{ID: uint64(100 + i), Payload: []byte("abc")}},
		}); err != nil {
			t.Fatalf("push %d: %v", i, err)
		}
	}
	first := q.popProposal(200, state, now)
	if len(first.requests) != 1 || first.requests[0].opID != 101 || q.PendingRequests() != 2 {
		t.Fatalf("unexpected first popProposal: %+v pending=%d", first, q.PendingRequests())
	}
	q.restoreFront(first)
	if q.PendingRequests() != 3 {
		t.Fatalf("expected 3 pending after restoreFront, got %d", q.PendingRequests())
	}
	all := q.popBatch(201, state)
	if len(all.requests) != 3 || len(all.records) != 3 {
		t.Fatalf("expected 3 requests/records in popBatch, got %d/%d", len(all.requests), len(all.records))
	}
	for i := 0; i < 3; i++ {
		if all.requests[i].opID != ch.OpID(101+i) || all.records[i].ID != uint64(101+i) {
			t.Fatalf("order mismatch at %d: req=%v rec=%v", i, all.requests[i].opID, all.records[i].ID)
		}
	}
	if q.PendingRequests() != 0 || q.PendingBytes() != 0 {
		t.Fatalf("expected empty queue after popBatch")
	}
}
