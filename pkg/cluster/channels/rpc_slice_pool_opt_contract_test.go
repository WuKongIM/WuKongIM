package channels

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
)

// TestWithBoundedTimeoutContracts pins every deadline and cancellation invariant
// of withBoundedTimeout: preserves tighter parent deadlines without allocating
// child timers, enforces timeout when parent has no deadline or looser deadline,
// propagates parent cancel immediately, and never cancels parent on child cancel.
func TestWithBoundedTimeoutContracts(t *testing.T) {
	t.Run("preserves_tighter_parent_deadline_and_does_not_cancel_parent", func(t *testing.T) {
		parent, parentCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer parentCancel()
		parentDL, _ := parent.Deadline()

		child, childCancel := withBoundedTimeout(parent, 5*time.Second)
		childDL, ok := child.Deadline()
		if !ok || !childDL.Equal(parentDL) {
			t.Fatalf("child deadline = %v (ok=%v), want parent %v", childDL, ok, parentDL)
		}
		childCancel()
		if parent.Err() != nil {
			t.Fatalf("child cancel unexpectedly canceled parent: %v", parent.Err())
		}
		parentCancel()
		if !errors.Is(child.Err(), context.Canceled) {
			t.Fatalf("child did not observe parent cancel: %v", child.Err())
		}
	})

	t.Run("tightens_looser_parent_deadline", func(t *testing.T) {
		parent, parentCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer parentCancel()

		before := time.Now()
		child, childCancel := withBoundedTimeout(parent, 150*time.Millisecond)
		defer childCancel()
		dl, ok := child.Deadline()
		if !ok || time.Until(dl) > 500*time.Millisecond || dl.Before(before) {
			t.Fatalf("expected ~150ms deadline, got %v", time.Until(dl))
		}
	})

	t.Run("sets_deadline_when_parent_has_none", func(t *testing.T) {
		child, childCancel := withBoundedTimeout(context.Background(), 200*time.Millisecond)
		dl, ok := child.Deadline()
		if !ok || time.Until(dl) > 500*time.Millisecond {
			t.Fatalf("expected ~200ms deadline, got ok=%v until=%v", ok, time.Until(dl))
		}
		childCancel()
		if !errors.Is(child.Err(), context.Canceled) {
			t.Fatalf("child cancel did not cancel child: %v", child.Err())
		}
	})

	t.Run("already_expired_parent_stays_expired", func(t *testing.T) {
		parent, parentCancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer parentCancel()

		child, childCancel := withBoundedTimeout(parent, 5*time.Second)
		defer childCancel()
		if !errors.Is(child.Err(), context.DeadlineExceeded) {
			t.Fatalf("child.Err() = %v, want DeadlineExceeded", child.Err())
		}
	})
}

type recordingPlainCaller struct {
	mu          sync.Mutex
	savedReqs   [][]byte
	responseRaw []byte
}

func (c *recordingPlainCaller) Call(_ context.Context, _ uint64, _ uint8, payload []byte) ([]byte, error) {
	c.mu.Lock()
	c.savedReqs = append(c.savedReqs, payload)
	c.mu.Unlock()
	return c.responseRaw, nil
}

// TestForwardRPCRequestBufferAndSlicePoolContracts validates end-to-end pooled
// request encoding, pooled rpcDecodeArena string-ref scratch + message slabs +
// sender dedup across 200 distinct peers, cross-round zeroing after Release,
// detached unleased isolation, and plain Caller safety.
func TestForwardRPCRequestBufferAndSlicePoolContracts(t *testing.T) {
	longFrom := "remote-sender-" + strings.Repeat("z", 1300)

	buildRound := func(round int) (CommittedReadsRequest, CommittedReadsResponse) {
		reqItems := make([]CommittedReadRequest, 200)
		respItems := make([]CommittedReadResult, 200)
		for i := range reqItems {
			cid := fmt.Sprintf("pool-r%d-ch-%03d", round, i)
			reqItems[i] = CommittedReadRequest{
				CommittedRead: CommittedRead{
					ChannelID: ch.ChannelID{ID: cid, Type: 2},
					Request:   channelstore.ReadCommittedRequest{FromSeq: 3, Limit: 3, Reverse: true},
				},
				ExpectedLeader: 2,
				ExpectedMinISR: 2,
			}
			if i == 19 {
				respItems[i] = CommittedReadResult{Err: ch.ErrNotLeader}
				continue
			}
			if i == 20 {
				respItems[i] = CommittedReadResult{Read: channelstore.ReadCommittedResult{Messages: []ch.Message{}, NextSeq: 0}}
				continue
			}
			msgs := make([]ch.Message, 3)
			for m := range 3 {
				from := fmt.Sprintf("peer-r%d-%03d-%d", round, i, m)
				switch {
				case i == 0 && m == 0:
					from = ""
				case i == 1 && m == 0:
					from = longFrom
				case i == 2:
					from = fmt.Sprintf("repeat-r%d", round)
				case i == 3:
					if m%2 == 0 {
						from = fmt.Sprintf("alice-r%d", round)
					} else {
						from = fmt.Sprintf("bob-r%d", round)
					}
				}
				msgs[m] = ch.Message{
					MessageID:         uint64(round*100000 + i*10 + m + 1),
					MessageSeq:        uint64(3 - m),
					ChannelID:         cid,
					ChannelType:       2,
					FromUID:           from,
					ClientMsgNo:       fmt.Sprintf("cmn-r%d-%03d-%d", round, i, m),
					ServerTimestampMS: 1765412345678 + int64(round),
					ChannelKey:        "2:" + cid,
					Payload:           []byte(fmt.Sprintf("payload-r%d-%03d-%d", round, i, m)),
				}
			}
			respItems[i] = CommittedReadResult{
				Read: channelstore.ReadCommittedResult{Messages: msgs, NextSeq: 0},
			}
		}
		return CommittedReadsRequest{Persisted: true, Items: reqItems}, CommittedReadsResponse{Items: respItems}
	}

	var mu sync.Mutex
	currentResp := CommittedReadsResponse{}
	server := clusternet.NewTransportServer(clusternet.TransportServerConfig{NodeID: 2})
	RegisterServiceHandlersOn(server, &testTransportServiceRPCAdapter{
		headsFn: func(_ context.Context, req ConversationHeadsRequest) (ConversationHeadsResponse, error) {
			items := make([]ConversationHeadResult, len(req.Items))
			for i, it := range req.Items {
				items[i] = ConversationHeadResult{
					Head: ConversationHead{
						Found: true,
						Message: ch.Message{
							MessageID:   uint64(i + 1),
							MessageSeq:  1,
							ChannelID:   it.ChannelID.ID,
							ChannelType: it.ChannelID.Type,
							FromUID:     fmt.Sprintf("head-peer-%03d", i),
							ClientMsgNo: fmt.Sprintf("head-cmn-%03d", i),
							ChannelKey:  "2:" + it.ChannelID.ID,
							Payload:     []byte(fmt.Sprintf("head-body-%03d", i)),
						},
						ReadThroughSeq: 1,
					},
				}
			}
			return ConversationHeadsResponse{Items: items}, nil
		},
		readsFn: func(_ context.Context, _ CommittedReadsRequest) (CommittedReadsResponse, error) {
			mu.Lock()
			resp := currentResp
			mu.Unlock()
			return resp, nil
		},
	})
	if err := server.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("server.Start: %v", err)
	}
	defer server.Stop()

	netClient := clusternet.NewTransportClient(clusternet.TransportClientConfig{
		NodeID:    1,
		Discovery: staticTransportDiscovery{addr: server.Addr()},
		PoolSize:  2,
	})
	defer netClient.Stop()
	client := NewTransportClient(netClient)

	ctx := context.Background()
	t.Run("multi_round_leased_recycling_and_detached_isolation", func(t *testing.T) {
		var detachedPrev CommittedReadsResponse
		var detachedWant CommittedReadsResponse
		for round := range 10 {
			req, want := buildRound(round)
			mu.Lock()
			currentResp = want
			mu.Unlock()

			// Leased round
			lease, reqCtx := readpool.WithContext(ctx)
			got, err := client.ForwardCommittedReads(reqCtx, 2, req)
			if err != nil {
				lease.Release()
				t.Fatalf("round %d ForwardCommittedReads: %v", round, err)
			}
			assertCommittedReadsMatch(t, round, got, want)
			lease.Release()

			// Capture one unleased detached response on round 0 and verify it stays
			// completely intact across rounds 1..9 while pools recycle!
			if round == 0 {
				var detErr error
				detachedPrev, detErr = client.ForwardCommittedReads(ctx, 2, req)
				if detErr != nil {
					t.Fatalf("detached ForwardCommittedReads: %v", detErr)
				}
				detachedWant = want
			} else {
				assertCommittedReadsMatch(t, 0, detachedPrev, detachedWant)
			}
		}

		// Heads with 200 distinct peers
		headReq, _ := build200ConversationHeadsFixture()
		lease, reqCtx := readpool.WithContext(ctx)
		gotHeads, err := client.ForwardConversationHeads(reqCtx, 2, headReq)
		if err != nil {
			lease.Release()
			t.Fatalf("ForwardConversationHeads: %v", err)
		}
		if len(gotHeads.Items) != 200 {
			lease.Release()
			t.Fatalf("len(gotHeads.Items) = %d, want 200", len(gotHeads.Items))
		}
		for i, it := range gotHeads.Items {
			wantFrom := fmt.Sprintf("head-peer-%03d", i)
			if it.Head.Message.FromUID != wantFrom {
				lease.Release()
				t.Fatalf("head %d FromUID = %q, want %q", i, it.Head.Message.FromUID, wantFrom)
			}
		}
		lease.Release()
	})

	t.Run("plain_caller_retained_request_slice_not_overwritten_by_pool", func(t *testing.T) {
		headReq1, resp1 := build200ConversationHeadsFixture()
		headReq2, _ := build200ConversationHeadsFixture()
		headReq2.UID = "different-uid-round-2"
		encodedResp, err := encodeRPCResultVersion(codecVersion, kindConversationHeadsResponse, resp1, nil)
		if err != nil {
			t.Fatalf("encodeRPCResultVersion: %v", err)
		}
		rec := &recordingPlainCaller{responseRaw: encodedResp}
		plainClient := NewTransportClient(rec)
		if _, err := plainClient.ForwardConversationHeads(ctx, 2, headReq1); err != nil {
			t.Fatalf("call 1: %v", err)
		}
		snap1 := append([]byte(nil), rec.savedReqs[0]...)
		if _, err := plainClient.ForwardConversationHeads(ctx, 2, headReq2); err != nil {
			t.Fatalf("call 2: %v", err)
		}
		if !bytes.Equal(rec.savedReqs[0], snap1) {
			t.Fatalf("plain Caller retained request slice was mutated by pooled request slab reuse!")
		}
	})
}

func assertCommittedReadsMatch(t *testing.T, round int, got, want CommittedReadsResponse) {
	t.Helper()
	if len(got.Items) != len(want.Items) {
		t.Fatalf("round %d len(Items) = %d, want %d", round, len(got.Items), len(want.Items))
	}
	for i := range want.Items {
		gi, wi := got.Items[i], want.Items[i]
		if (gi.Err != nil) != (wi.Err != nil) {
			t.Fatalf("round %d item %d err = %v, want %v", round, i, gi.Err, wi.Err)
		}
		if wi.Err != nil {
			continue
		}
		if len(gi.Read.Messages) != len(wi.Read.Messages) {
			t.Fatalf("round %d item %d len(Messages) = %d, want %d", round, i, len(gi.Read.Messages), len(wi.Read.Messages))
		}
		for j := range wi.Read.Messages {
			gm, wm := gi.Read.Messages[j], wi.Read.Messages[j]
			if gm.MessageID != wm.MessageID || gm.MessageSeq != wm.MessageSeq ||
				gm.ChannelID != wm.ChannelID || gm.FromUID != wm.FromUID ||
				gm.ClientMsgNo != wm.ClientMsgNo || gm.ChannelKey != wm.ChannelKey ||
				!bytes.Equal(gm.Payload, wm.Payload) {
				t.Fatalf("round %d item %d msg %d mismatch:\ngot  %+v\nwant %+v", round, i, j, gm, wm)
			}
		}
	}
}
