package channels

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	channeltransport "github.com/WuKongIM/WuKongIM/pkg/channel/transport"
	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

type staticTransportDiscovery struct {
	addr string
}

func (d staticTransportDiscovery) Resolve(transport.NodeID) (string, error) { return d.addr, nil }

type stubChannelServiceRPCServer struct {
	headsFn func(context.Context, ConversationHeadsRequest) (ConversationHeadsResponse, error)
	readsFn func(context.Context, CommittedReadsRequest) (CommittedReadsResponse, error)
}

func (s *stubChannelServiceRPCServer) Server() channeltransport.Server { return nil }
func (s *stubChannelServiceRPCServer) Append(context.Context, ch.AppendRequest) (ch.AppendResult, error) {
	return ch.AppendResult{}, nil
}
func (s *stubChannelServiceRPCServer) AppendBatch(context.Context, ch.AppendBatchRequest) (ch.AppendBatchResult, error) {
	return ch.AppendBatchResult{}, nil
}
func (s *stubChannelServiceRPCServer) observeAppendStage(string, error, ...any) {}
func (s *stubChannelServiceRPCServer) handleForwardLastVisible(context.Context, LastVisibleRequest) (LastVisibleResponse, error) {
	return LastVisibleResponse{}, nil
}
func (s *stubChannelServiceRPCServer) handleForwardConversationHeads(ctx context.Context, req ConversationHeadsRequest) (ConversationHeadsResponse, error) {
	return s.headsFn(ctx, req)
}
func (s *stubChannelServiceRPCServer) handleForwardCommittedReads(ctx context.Context, req CommittedReadsRequest) (CommittedReadsResponse, error) {
	return s.readsFn(ctx, req)
}

func build200ConversationHeadsFixture() (ConversationHeadsRequest, ConversationHeadsResponse) {
	reqItems := make([]ConversationHeadRequest, 200)
	respItems := make([]ConversationHeadResult, 200)
	pubMeta, _ := publication.Encode(publication.Metadata{
		Source:             publication.SourceMQTT,
		QoS:                1,
		AcceptedAtMS:       1000,
		PublisherNamespace: "ns",
		PublisherClientID:  "cid",
		OriginalTopic:      "topic/a",
	})
	for i := range reqItems {
		cid := fmt.Sprintf("qps-0-%d", i)
		reqItems[i] = ConversationHeadRequest{
			ChannelID:           ch.ChannelID{ID: cid, Type: 2},
			RetentionThroughSeq: 0,
			ExpectedLeader:      2,
			ExpectedMinISR:      2,
		}
		payload := bytes.Repeat([]byte{byte('a' + (i % 26))}, 256)
		if i == 17 {
			payload = nil
		} else if i == 18 {
			payload = []byte{}
		}
		var pm []byte
		if i == 5 {
			pm = pubMeta
		}
		respItems[i] = ConversationHeadResult{
			Head: ConversationHead{
				Found: i != 19,
				Message: ch.Message{
					MessageID:           uint64(10000 + i),
					MessageSeq:          3,
					ChannelID:           cid,
					ChannelType:         2,
					FromUID:             "qps-sender",
					ClientMsgNo:         fmt.Sprintf("%s-2", cid),
					ServerTimestampMS:   1765412345678,
					ChannelKey:          "2:" + cid,
					Payload:             payload,
					RedDot:              true,
					PublicationMetadata: pm,
				},
				ReadThroughSeq:         3,
				RetentionThroughSeq:    0,
				CurrentUserLastSendSeq: 0,
			},
		}
	}
	return ConversationHeadsRequest{UID: "qps-user-0", Persisted: true, Items: reqItems}, ConversationHeadsResponse{Items: respItems}
}

func build200CommittedReadsFixture() (CommittedReadsRequest, CommittedReadsResponse) {
	reqItems := make([]CommittedReadRequest, 200)
	respItems := make([]CommittedReadResult, 200)
	for i := range reqItems {
		cid := fmt.Sprintf("qps-0-%d", i)
		reqItems[i] = CommittedReadRequest{
			CommittedRead: CommittedRead{
				ChannelID: ch.ChannelID{ID: cid, Type: 2},
				Request:   channelstore.ReadCommittedRequest{FromSeq: 3, Limit: 3, MaxBytes: 1 << 20, Reverse: true},
			},
			ExpectedLeader: 2,
		}
		msgs := make([]ch.Message, 3)
		for j := range msgs {
			msgs[j] = ch.Message{
				MessageID:         uint64(50000 + i*10 + j),
				MessageSeq:        uint64(3 - j),
				ChannelID:         cid,
				ChannelType:       2,
				FromUID:           "qps-sender",
				ClientMsgNo:       fmt.Sprintf("%s-%d", cid, 2-j),
				ServerTimestampMS: 1765412345678,
				ChannelKey:        "2:" + cid,
				Payload:           bytes.Repeat([]byte{byte('A' + ((i + j) % 26))}, 256),
				RedDot:            true,
			}
		}
		respItems[i] = CommittedReadResult{
			Read: channelstore.ReadCommittedResult{
				Messages: msgs,
				NextSeq:  0,
			},
		}
	}
	return CommittedReadsRequest{Persisted: true, Items: reqItems}, CommittedReadsResponse{Items: respItems}
}

func TestChannelRPCOwnedResponseTCPParityErrorsAndSlabIsolation(t *testing.T) {
	headsReq, headsResp := build200ConversationHeadsFixture()
	readsReq, readsResp := build200CommittedReadsFixture()

	errHeadsResp := ConversationHeadsResponse{
		Items: []ConversationHeadResult{
			{Err: ch.ErrNotLeader},
			{Head: headsResp.Items[1].Head},
		},
	}
	errReadsResp := CommittedReadsResponse{
		Items: []CommittedReadResult{
			{Err: ch.ErrChannelNotFound},
			{Read: readsResp.Items[1].Read},
		},
	}

	var modeFailItem bool
	var modeMu sync.RWMutex

	srv := clusternet.NewTransportServer(clusternet.TransportServerConfig{NodeID: 2})
	defer srv.Stop()
	// Register directly through RegisterServiceHandlersOn-equivalent via concrete Service wrapper.
	// Use a small adapter matching serviceRPCServer so the exact production registration code runs.
	adapter := &testTransportServiceRPCAdapter{
		headsFn: func(ctx context.Context, req ConversationHeadsRequest) (ConversationHeadsResponse, error) {
			modeMu.RLock()
			failItem := modeFailItem
			modeMu.RUnlock()
			if req.UID == "force-err" {
				return ConversationHeadsResponse{}, ch.ErrBackpressured
			}
			if failItem {
				return errHeadsResp, nil
			}
			return headsResp, nil
		},
		readsFn: func(ctx context.Context, req CommittedReadsRequest) (CommittedReadsResponse, error) {
			modeMu.RLock()
			failItem := modeFailItem
			modeMu.RUnlock()
			if len(req.Items) == 1 && req.Items[0].ChannelID.ID == "force-err" {
				return CommittedReadsResponse{}, ch.ErrNotReady
			}
			if failItem {
				return errReadsResp, nil
			}
			return readsResp, nil
		},
	}
	RegisterServiceHandlersOn(srv, adapter)
	if err := srv.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}

	netClient := clusternet.NewTransportClient(clusternet.TransportClientConfig{
		NodeID:    1,
		Discovery: staticTransportDiscovery{addr: srv.Addr()},
		PoolSize:  2,
	})
	defer netClient.Stop()
	client := NewTransportClient(netClient)

	ctx := context.Background()

	// 1. Round-trip 200 heads and verify values survive subsequent slab reuse.
	gotHeads1, err := client.ForwardConversationHeads(ctx, 2, headsReq)
	if err != nil {
		t.Fatalf("ForwardConversationHeads(1): %v", err)
	}
	gotHeads2, err := client.ForwardConversationHeads(ctx, 2, headsReq)
	if err != nil {
		t.Fatalf("ForwardConversationHeads(2): %v", err)
	}
	// Mutate gotHeads2 payloads in place; gotHeads1 must remain intact.
	for i := range gotHeads2.Items {
		for k := range gotHeads2.Items[i].Head.Message.Payload {
			gotHeads2.Items[i].Head.Message.Payload[k] = 0xff
		}
	}
	if len(gotHeads1.Items) != len(headsResp.Items) {
		t.Fatalf("len(gotHeads1) = %d, want %d", len(gotHeads1.Items), len(headsResp.Items))
	}
	for i, want := range headsResp.Items {
		got := gotHeads1.Items[i]
		if got.Head.Found != want.Head.Found {
			t.Fatalf("head[%d] Found mismatch: got=%v want=%v", i, got.Head.Found, want.Head.Found)
		}
		if want.Head.Found && (got.Head.Message.ClientMsgNo != want.Head.Message.ClientMsgNo ||
			!bytes.Equal(got.Head.Message.Payload, want.Head.Message.Payload) ||
			!bytes.Equal(got.Head.Message.PublicationMetadata, want.Head.Message.PublicationMetadata)) {
			t.Fatalf("head[%d] mismatch: got=%+v want=%+v", i, got, want)
		}
	}

	// 2. Round-trip 200x3 committed reads and verify slab isolation across consecutive calls.
	gotReads1, err := client.ForwardCommittedReads(ctx, 2, readsReq)
	if err != nil {
		t.Fatalf("ForwardCommittedReads(1): %v", err)
	}
	gotReads2, err := client.ForwardCommittedReads(ctx, 2, readsReq)
	if err != nil {
		t.Fatalf("ForwardCommittedReads(2): %v", err)
	}
	for i := range gotReads2.Items {
		for j := range gotReads2.Items[i].Read.Messages {
			for k := range gotReads2.Items[i].Read.Messages[j].Payload {
				gotReads2.Items[i].Read.Messages[j].Payload[k] = 0xee
			}
		}
	}
	if len(gotReads1.Items) != len(readsResp.Items) {
		t.Fatalf("len(gotReads1) = %d, want %d", len(gotReads1.Items), len(readsResp.Items))
	}
	for i, want := range readsResp.Items {
		got := gotReads1.Items[i]
		if len(got.Read.Messages) != len(want.Read.Messages) {
			t.Fatalf("reads[%d] len=%d want=%d", i, len(got.Read.Messages), len(want.Read.Messages))
		}
		for j, wm := range want.Read.Messages {
			gm := got.Read.Messages[j]
			if gm.MessageID != wm.MessageID || gm.ClientMsgNo != wm.ClientMsgNo || !bytes.Equal(gm.Payload, wm.Payload) {
				t.Fatalf("reads[%d][%d] mismatch", i, j)
			}
		}
	}

	// 3. Whole-RPC error and per-item error paths.
	if _, err := client.ForwardConversationHeads(ctx, 2, ConversationHeadsRequest{UID: "force-err", Persisted: true}); !errors.Is(err, ch.ErrBackpressured) {
		t.Fatalf("ForwardConversationHeads(force-err) = %v, want ErrBackpressured", err)
	}
	if _, err := client.ForwardCommittedReads(ctx, 2, CommittedReadsRequest{Persisted: true, Items: []CommittedReadRequest{{CommittedRead: CommittedRead{ChannelID: ch.ChannelID{ID: "force-err", Type: 2}}}}}); !errors.Is(err, ch.ErrNotReady) {
		t.Fatalf("ForwardCommittedReads(force-err) = %v, want ErrNotReady", err)
	}
	modeMu.Lock()
	modeFailItem = true
	modeMu.Unlock()
	gotErrHeads, err := client.ForwardConversationHeads(ctx, 2, ConversationHeadsRequest{UID: "u", Persisted: true, Items: headsReq.Items[:2]})
	if err != nil || !errors.Is(gotErrHeads.Items[0].Err, ch.ErrNotLeader) || !gotErrHeads.Items[1].Head.Found {
		t.Fatalf("item-error heads = (%+v, %v)", gotErrHeads, err)
	}
	gotErrReads, err := client.ForwardCommittedReads(ctx, 2, CommittedReadsRequest{Persisted: true, Items: readsReq.Items[:2]})
	if err != nil || !errors.Is(gotErrReads.Items[0].Err, ch.ErrChannelNotFound) || len(gotErrReads.Items[1].Read.Messages) != 3 {
		t.Fatalf("item-error reads = (%+v, %v)", gotErrReads, err)
	}
	modeMu.Lock()
	modeFailItem = false
	modeMu.Unlock()

	// 4. Concurrent TCP calls under -race.
	var wg sync.WaitGroup
	errCh := make(chan error, 8)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for iter := 0; iter < 8; iter++ {
				if (id+iter)%2 == 0 {
					r, e := client.ForwardConversationHeads(ctx, 2, headsReq)
					if e != nil || len(r.Items) != 200 || !bytes.Equal(r.Items[0].Head.Message.Payload, headsResp.Items[0].Head.Message.Payload) {
						errCh <- fmt.Errorf("concurrent heads: err=%v len=%d", e, len(r.Items))
						return
					}
				} else {
					r, e := client.ForwardCommittedReads(ctx, 2, readsReq)
					if e != nil || len(r.Items) != 200 || !bytes.Equal(r.Items[0].Read.Messages[0].Payload, readsResp.Items[0].Read.Messages[0].Payload) {
						errCh <- fmt.Errorf("concurrent reads: err=%v len=%d", e, len(r.Items))
						return
					}
				}
			}
		}(g)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatal(e)
	}
}

type testTransportServiceRPCAdapter struct {
	headsFn func(context.Context, ConversationHeadsRequest) (ConversationHeadsResponse, error)
	readsFn func(context.Context, CommittedReadsRequest) (CommittedReadsResponse, error)
}

func (a *testTransportServiceRPCAdapter) Server() channeltransport.Server { return nil }
func (a *testTransportServiceRPCAdapter) Append(context.Context, ch.AppendRequest) (ch.AppendResult, error) {
	return ch.AppendResult{}, nil
}
func (a *testTransportServiceRPCAdapter) AppendBatch(context.Context, ch.AppendBatchRequest) (ch.AppendBatchResult, error) {
	return ch.AppendBatchResult{}, nil
}
func (a *testTransportServiceRPCAdapter) observeAppendStage(string, error, time.Duration) {}
func (a *testTransportServiceRPCAdapter) handleForwardLastVisible(context.Context, LastVisibleRequest) (LastVisibleResponse, error) {
	return LastVisibleResponse{}, nil
}
func (a *testTransportServiceRPCAdapter) handleForwardConversationHeads(ctx context.Context, req ConversationHeadsRequest) (ConversationHeadsResponse, error) {
	return a.headsFn(ctx, req)
}
func (a *testTransportServiceRPCAdapter) handleForwardCommittedReads(ctx context.Context, req CommittedReadsRequest) (CommittedReadsResponse, error) {
	return a.readsFn(ctx, req)
}

func BenchmarkTransportForwardConversationHeads200(b *testing.B) {
	headsReq, headsResp := build200ConversationHeadsFixture()
	srv := clusternet.NewTransportServer(clusternet.TransportServerConfig{NodeID: 2})
	defer srv.Stop()
	RegisterServiceHandlersOn(srv, &testTransportServiceRPCAdapter{
		headsFn: func(context.Context, ConversationHeadsRequest) (ConversationHeadsResponse, error) {
			return headsResp, nil
		},
		readsFn: func(context.Context, CommittedReadsRequest) (CommittedReadsResponse, error) {
			return CommittedReadsResponse{}, nil
		},
	})
	if err := srv.Start("127.0.0.1:0"); err != nil {
		b.Fatal(err)
	}
	netClient := clusternet.NewTransportClient(clusternet.TransportClientConfig{
		NodeID: 1, Discovery: staticTransportDiscovery{addr: srv.Addr()}, PoolSize: 2,
	})
	defer netClient.Stop()
	client := NewTransportClient(netClient)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		resp, err := client.ForwardConversationHeads(ctx, 2, headsReq)
		if err != nil || len(resp.Items) != 200 {
			b.Fatalf("ForwardConversationHeads: len=%d err=%v", len(resp.Items), err)
		}
	}
}

func BenchmarkTransportForwardCommittedReads200x3(b *testing.B) {
	readsReq, readsResp := build200CommittedReadsFixture()
	srv := clusternet.NewTransportServer(clusternet.TransportServerConfig{NodeID: 2})
	defer srv.Stop()
	RegisterServiceHandlersOn(srv, &testTransportServiceRPCAdapter{
		headsFn: func(context.Context, ConversationHeadsRequest) (ConversationHeadsResponse, error) {
			return ConversationHeadsResponse{}, nil
		},
		readsFn: func(context.Context, CommittedReadsRequest) (CommittedReadsResponse, error) { return readsResp, nil },
	})
	if err := srv.Start("127.0.0.1:0"); err != nil {
		b.Fatal(err)
	}
	netClient := clusternet.NewTransportClient(clusternet.TransportClientConfig{
		NodeID: 1, Discovery: staticTransportDiscovery{addr: srv.Addr()}, PoolSize: 2,
	})
	defer netClient.Stop()
	client := NewTransportClient(netClient)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		resp, err := client.ForwardCommittedReads(ctx, 2, readsReq)
		if err != nil || len(resp.Items) != 200 {
			b.Fatalf("ForwardCommittedReads: len=%d err=%v", len(resp.Items), err)
		}
	}
}

func BenchmarkTransportForwardConversationHeads200Pooled(b *testing.B) {
	headsReq, headsResp := build200ConversationHeadsFixture()
	srv := clusternet.NewTransportServer(clusternet.TransportServerConfig{NodeID: 2})
	defer srv.Stop()
	RegisterServiceHandlersOn(srv, &testTransportServiceRPCAdapter{
		headsFn: func(context.Context, ConversationHeadsRequest) (ConversationHeadsResponse, error) {
			return headsResp, nil
		},
		readsFn: func(context.Context, CommittedReadsRequest) (CommittedReadsResponse, error) {
			return CommittedReadsResponse{}, nil
		},
	})
	if err := srv.Start("127.0.0.1:0"); err != nil {
		b.Fatal(err)
	}
	netClient := clusternet.NewTransportClient(clusternet.TransportClientConfig{
		NodeID: 1, Discovery: staticTransportDiscovery{addr: srv.Addr()}, PoolSize: 2,
	})
	defer netClient.Stop()
	client := NewTransportClient(netClient)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		lease, reqCtx := readpool.WithContext(context.Background())
		resp, err := client.ForwardConversationHeads(reqCtx, 2, headsReq)
		if err != nil || len(resp.Items) != 200 {
			lease.Release()
			b.Fatalf("ForwardConversationHeads: len=%d err=%v", len(resp.Items), err)
		}
		lease.Release()
	}
}

func BenchmarkTransportForwardCommittedReads200x3Pooled(b *testing.B) {
	readsReq, readsResp := build200CommittedReadsFixture()
	srv := clusternet.NewTransportServer(clusternet.TransportServerConfig{NodeID: 2})
	defer srv.Stop()
	RegisterServiceHandlersOn(srv, &testTransportServiceRPCAdapter{
		headsFn: func(context.Context, ConversationHeadsRequest) (ConversationHeadsResponse, error) {
			return ConversationHeadsResponse{}, nil
		},
		readsFn: func(context.Context, CommittedReadsRequest) (CommittedReadsResponse, error) { return readsResp, nil },
	})
	if err := srv.Start("127.0.0.1:0"); err != nil {
		b.Fatal(err)
	}
	netClient := clusternet.NewTransportClient(clusternet.TransportClientConfig{
		NodeID: 1, Discovery: staticTransportDiscovery{addr: srv.Addr()}, PoolSize: 2,
	})
	defer netClient.Stop()
	client := NewTransportClient(netClient)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		lease, reqCtx := readpool.WithContext(context.Background())
		resp, err := client.ForwardCommittedReads(reqCtx, 2, readsReq)
		if err != nil || len(resp.Items) != 200 {
			lease.Release()
			b.Fatalf("ForwardCommittedReads: len=%d err=%v", len(resp.Items), err)
		}
		lease.Release()
	}
}
