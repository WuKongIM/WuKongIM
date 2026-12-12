package reactor

import (
	"bytes"
	"context"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/machine"
)

func TestAppendRequestInlineRecordParityAndIsolation(t *testing.T) {
	now := time.Unix(1700000000, 0)

	t.Run("single mutable message clones payload inline without allocating slice", func(t *testing.T) {
		payload := []byte("hello-world")
		meta := []byte("pub-meta")
		ev := Event{
			OpID: 7,
			Append: ch.AppendBatchRequest{
				PayloadsImmutable: false,
				Messages: []ch.Message{{
					MessageID:           101,
					FromUID:             "u1",
					ClientMsgNo:         "c1",
					Payload:             payload,
					PublicationMetadata: meta,
				}},
			},
		}
		req := newAppendRequest(ev, now)
		if !req.hasInlineRecord || req.records != nil {
			t.Fatalf("expected inline record with nil slice, got hasInline=%v len=%d", req.hasInlineRecord, len(req.records))
		}
		payload[0] = 'X'
		meta[0] = 'Y'

		var buf [1]ch.Record
		recs := req.recordSlice(&buf)
		if len(recs) != 1 || !bytes.Equal(recs[0].Payload, []byte("hello-world")) || !bytes.Equal(recs[0].PublicationMetadata, []byte("pub-meta")) {
			t.Fatalf("inline record aliased mutable input: %+v", recs)
		}

		// Queue push -> popProposalInto -> restoreFront -> popBatch parity.
		q := newAppendQueue(appendQueueConfig{MaxRecords: 8, MaxBytes: 1 << 20, MaxPending: 8, MaxPendingBytes: 1 << 20})
		if err := q.push(req); err != nil {
			t.Fatalf("push() error = %v", err)
		}
		if q.records != 1 || q.bytes != len("hello-world")+len("pub-meta") {
			t.Fatalf("queue counts = (%d, %d), want (1, %d)", q.records, q.bytes, len("hello-world")+len("pub-meta"))
		}
		var batch appendBatch
		var reqBuf [1]appendRequest
		if !q.popProposalInto(&batch, &reqBuf, 99, nil, now) {
			t.Fatal("popProposalInto returned false")
		}
		if len(batch.records) != 1 || batch.records[0].ID != 101 {
			t.Fatalf("popProposalInto records = %+v", batch.records)
		}
		q.restoreFront(batch)
		if q.PendingRequests() != 1 || q.records != 1 {
			t.Fatalf("after restoreFront pending=%d records=%d", q.PendingRequests(), q.records)
		}
		popped := q.popBatch(100, nil)
		if len(popped.records) != 1 || popped.records[0].ID != 101 {
			t.Fatalf("popBatch records = %+v", popped.records)
		}
	})

	t.Run("single immutable message performs zero heap allocations in newAppendRequest", func(t *testing.T) {
		ev := Event{
			OpID: 8,
			Append: ch.AppendBatchRequest{
				PayloadsImmutable: true,
				Messages: []ch.Message{{
					MessageID:         202,
					FromUID:           "u1",
					ClientMsgNo:       "c2",
					Payload:           []byte("immutable"),
					ServerTimestampMS: 1000,
				}},
			},
		}
		allocs := testing.AllocsPerRun(100, func() {
			req := newAppendRequest(ev, now)
			if req.recordCount() != 1 {
				t.Fatalf("recordCount = %d", req.recordCount())
			}
		})
		if allocs != 0 {
			t.Fatalf("newAppendRequest(single immutable) allocs = %.1f, want 0", allocs)
		}
	})

	t.Run("multi-message falls back to slice", func(t *testing.T) {
		ev := Event{
			OpID: 9,
			Append: ch.AppendBatchRequest{
				PayloadsImmutable: true,
				Messages: []ch.Message{
					{MessageID: 1, Payload: []byte("a"), ServerTimestampMS: 1},
					{MessageID: 2, Payload: []byte("b"), ServerTimestampMS: 1},
				},
			},
		}
		req := newAppendRequest(ev, now)
		if req.hasInlineRecord || len(req.records) != 2 || req.recordCount() != 2 {
			t.Fatalf("multi-message req = hasInline=%v len=%d count=%d", req.hasInlineRecord, len(req.records), req.recordCount())
		}
	})
}

func TestRuntimeChannelInlineAppendCancelContextAndSpill(t *testing.T) {
	r := &Reactor{
		cfg:                  ReactorConfig{PullHintRetryInterval: time.Second},
		appendCancelChannels: make(map[ch.ChannelKey]*runtimeChannel),
	}
	rc := &runtimeChannel{
		state: &machine.ChannelState{Key: "2:ch-cancel"},
	}

	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()

	// Single context stays inline with nil overflow map and zero allocations.
	allocs := testing.AllocsPerRun(100, func() {
		r.registerAppendCancelContext(rc, 10, ctx1)
		r.unregisterAppendCancelContext(rc, 10)
	})
	if allocs != 0 {
		t.Fatalf("steady-state inline register/unregister allocs = %.1f, want 0", allocs)
	}
	if rc.appendCancelContexts != nil || rc.appendCancelCount() != 0 {
		t.Fatalf("expected empty inline state, got map=%v count=%d", rc.appendCancelContexts, rc.appendCancelCount())
	}
	if _, ok := r.appendCancelChannels[rc.state.Key]; ok {
		t.Fatal("channel remained in appendCancelChannels after unregister")
	}

	// Single inline cancellation fires during sweep.
	r.registerAppendCancelContext(rc, 11, ctx1)
	if rc.appendCancelContexts != nil || rc.appendCancelCount() != 1 {
		t.Fatalf("single register spilled unexpectedly: map=%v count=%d", rc.appendCancelContexts, rc.appendCancelCount())
	}
	cancel1()
	r.sweepAppendCancellationsForChannelAt(rc, time.Now())
	if rc.appendCancelCount() != 0 {
		t.Fatalf("canceled single waiter was not swept: count=%d", rc.appendCancelCount())
	}

	// Two concurrent contexts spill cleanly to map and preserve independent cancellation.
	ctx3, cancel3 := context.WithCancel(context.Background())
	defer cancel3()
	r.registerAppendCancelContext(rc, 20, ctx2)
	r.registerAppendCancelContext(rc, 21, ctx3)
	if rc.appendCancelCount() != 2 || len(rc.appendCancelContexts) != 2 {
		t.Fatalf("spill count = %d mapLen = %d, want 2/2", rc.appendCancelCount(), len(rc.appendCancelContexts))
	}
	cancel2()
	r.sweepAppendCancellationsForChannelAt(rc, time.Now())
	if rc.appendCancelCount() != 1 {
		t.Fatalf("after canceling one spilled waiter count = %d, want 1", rc.appendCancelCount())
	}
	r.clearAppendCancelContexts(rc)
	if rc.appendCancelCount() != 0 || rc.appendCancelContexts != nil || rc.hasSingleAppendCancel {
		t.Fatalf("clearAppendCancelContexts left state behind: count=%d map=%v inline=%v", rc.appendCancelCount(), rc.appendCancelContexts, rc.hasSingleAppendCancel)
	}
	if _, ok := r.appendCancelChannels[rc.state.Key]; ok {
		t.Fatal("channel remained in appendCancelChannels after clear")
	}
}
