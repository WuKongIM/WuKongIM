package cluster

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"

	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
	"go.etcd.io/raft/v3/raftpb"
)

func TestNetworkSlotTransportUsesOwnedSenderWhenAvailable(t *testing.T) {
	sender := &recordingOwnedSlotSender{}
	transport := networkSlotTransport{sender: sender}

	err := transport.Send(context.Background(), []multiraft.Envelope{
		{SlotID: 7, Message: raftpb.Message{From: 1, To: 2, Type: raftpb.MsgHeartbeat, Term: 4}},
	})

	if err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	if sender.ownedSendCount != 1 || sender.sendCount != 0 {
		t.Fatalf("send counts owned=%d normal=%d, want owned only", sender.ownedSendCount, sender.sendCount)
	}
	if sender.nodeID != 2 || sender.serviceID != clusternet.MsgSlotRaftBatch {
		t.Fatalf("target=(%d,%d), want node=2 service=%d", sender.nodeID, sender.serviceID, clusternet.MsgSlotRaftBatch)
	}
	envelopes, err := decodeSlotRaftBatch(sender.payload)
	if err != nil {
		t.Fatalf("decodeSlotRaftBatch() error = %v", err)
	}
	if len(envelopes) != 1 || envelopes[0].SlotID != 7 || envelopes[0].Message.Term != 4 {
		t.Fatalf("envelopes = %#v, want one slot=7 term=4", envelopes)
	}
}

func TestNetworkSlotTransportAttemptsEveryPeerAfterOneSendFails(t *testing.T) {
	sendErr := errors.New("peer unavailable")
	sender := &failFirstSlotSender{err: sendErr}
	transport := networkSlotTransport{sender: sender}

	err := transport.Send(context.Background(), []multiraft.Envelope{
		{SlotID: 7, Message: raftpb.Message{From: 1, To: 2, Type: raftpb.MsgVote, Term: 4}},
		{SlotID: 7, Message: raftpb.Message{From: 1, To: 3, Type: raftpb.MsgVote, Term: 4}},
	})

	if !errors.Is(err, sendErr) {
		t.Fatalf("Send() error = %v, want %v", err, sendErr)
	}
	if len(sender.nodeIDs) != 2 {
		t.Fatalf("attempted nodes = %v, want both Raft peers despite one failure", sender.nodeIDs)
	}
	seen := map[uint64]bool{}
	for _, nodeID := range sender.nodeIDs {
		seen[nodeID] = true
	}
	if !seen[2] || !seen[3] {
		t.Fatalf("attempted nodes = %v, want nodes 2 and 3", sender.nodeIDs)
	}
}

func TestNetworkSlotTransportOwnsReadyMessagePayloads(t *testing.T) {
	var transport any = networkSlotTransport{}
	owner, ok := transport.(multiraft.ReadyMessagePayloadOwner)
	if !ok {
		t.Fatal("networkSlotTransport must declare synchronous payload ownership")
	}
	if !owner.OwnsReadyMessagePayloads() {
		t.Fatal("networkSlotTransport should own Ready message payloads")
	}
}

func TestNetworkSlotTransportAttemptsEveryTargetAfterSendErrors(t *testing.T) {
	sendErr := errors.New("peer unavailable")
	sender := &failingSlotSender{err: sendErr}
	transport := networkSlotTransport{sender: sender}

	err := transport.Send(context.Background(), []multiraft.Envelope{
		{SlotID: 7, Message: raftpb.Message{From: 2, To: 1, Type: raftpb.MsgVote, Term: 3}},
		{SlotID: 7, Message: raftpb.Message{From: 2, To: 3, Type: raftpb.MsgVote, Term: 3}},
		{SlotID: 8, Message: raftpb.Message{From: 2, To: 4, Type: raftpb.MsgHeartbeat, Term: 5}},
	})

	if !errors.Is(err, sendErr) {
		t.Fatalf("Send() error = %v, want %v", err, sendErr)
	}
	got := append([]uint64(nil), sender.nodeIDs...)
	slices.Sort(got)
	if want := []uint64{1, 3, 4}; !slices.Equal(got, want) {
		t.Fatalf("attempted node IDs = %v, want %v", got, want)
	}
}

func TestEncodeSlotRaftBatchUsesBinaryFraming(t *testing.T) {
	data := bytes.Repeat([]byte("x"), 1024)
	payload, err := encodeSlotRaftBatch([]multiraft.Envelope{
		{
			SlotID: 7,
			Message: raftpb.Message{
				From:    1,
				To:      2,
				Type:    raftpb.MsgApp,
				Term:    4,
				Entries: []raftpb.Entry{{Index: 1, Term: 4, Data: data}},
			},
		},
	})
	if err != nil {
		t.Fatalf("encodeSlotRaftBatch() error = %v", err)
	}
	if !bytes.HasPrefix(payload, []byte("WKSRB1")) {
		t.Fatalf("encoded payload prefix = %q, want binary Slot Raft batch frame", payload[:min(len(payload), 16)])
	}
	if bytes.Contains(payload, []byte(`"message"`)) {
		t.Fatalf("encoded payload contains JSON field name, want raw binary frame")
	}
	envelopes, err := decodeSlotRaftBatch(payload)
	if err != nil {
		t.Fatalf("decodeSlotRaftBatch() error = %v", err)
	}
	if len(envelopes) != 1 || envelopes[0].SlotID != 7 {
		t.Fatalf("decoded envelopes = %#v, want one slot=7", envelopes)
	}
	if got := envelopes[0].Message.Entries; len(got) != 1 || !bytes.Equal(got[0].Data, data) {
		t.Fatalf("decoded entries = %#v, want original payload", got)
	}
}

func TestNetworkSlotTransportBatchesMultiSlotEnvelopesWithMinimalAllocs(t *testing.T) {
	ctx := context.Background()
	makeEnvelopes := func(peers []uint64, slots []multiraft.SlotID) []multiraft.Envelope {
		var out []multiraft.Envelope
		for _, slotID := range slots {
			for _, peer := range peers {
				out = append(out, multiraft.Envelope{
					SlotID: slotID,
					Message: raftpb.Message{
						From:    1,
						To:      peer,
						Type:    raftpb.MsgHeartbeat,
						Term:    7,
						Commit:  42,
						Context: []byte("0123456789abcdef"),
					},
				})
			}
		}
		return out
	}

	// Verify round-trip across 1, 2, 4, and 6 (>4 map fallback) peers plus To==0 filtering.
	for _, peers := range [][]uint64{{2}, {2, 3}, {2, 3, 4, 5}, {2, 3, 4, 5, 6, 7}} {
		sender := &recordingMultiPeerOwnedSender{}
		tx := networkSlotTransport{sender: sender}
		slots := []multiraft.SlotID{1, 4, 7, 10}
		batch := append(makeEnvelopes(peers, slots), multiraft.Envelope{
			SlotID:  99,
			Message: raftpb.Message{From: 1, To: 0, Type: raftpb.MsgHeartbeat, Term: 7},
		})
		if err := tx.Send(ctx, batch); err != nil {
			t.Fatalf("peers=%v Send() error = %v", peers, err)
		}
		if len(sender.frames) != len(peers) {
			t.Fatalf("peers=%v sent frames = %d, want %d", peers, len(sender.frames), len(peers))
		}
		for _, peer := range peers {
			raw, ok := sender.frames[peer]
			if !ok {
				t.Fatalf("peers=%v missing frame for peer %d", peers, peer)
			}
			decoded, err := decodeSlotRaftBatch(raw)
			if err != nil {
				t.Fatalf("peers=%v decodeSlotRaftBatch(peer=%d) error = %v", peers, peer, err)
			}
			if len(decoded) != len(slots) {
				t.Fatalf("peers=%v peer %d decoded len = %d, want %d", peers, peer, len(decoded), len(slots))
			}
			for i, slotID := range slots {
				if decoded[i].SlotID != slotID || decoded[i].Message.To != peer || decoded[i].Message.Term != 7 {
					t.Fatalf("peers=%v peer %d decoded[%d] = %+v, want slot=%d peer=%d term=7", peers, peer, i, decoded[i], slotID, peer)
				}
			}
		}
	}

	// Allocation contract: a 2-peer 4-Slot batch (8 envelopes) must allocate at
	// most 1 payload buffer per target peer (no grouping map, no per-peer slice,
	// no intermediate Marshal []byte buffers).
	discard := discardOwnedSlotSender{}
	tx := networkSlotTransport{sender: discard}
	batch := makeEnvelopes([]uint64{2, 3}, []multiraft.SlotID{1, 4, 7, 10})
	allocs := testing.AllocsPerRun(100, func() {
		if err := tx.Send(ctx, batch); err != nil {
			t.Fatal(err)
		}
	})
	if allocs > 2 {
		t.Fatalf("networkSlotTransport.Send(2 peers, 4 slots) allocs = %g, want <= 2 (one payload buffer per peer)", allocs)
	}
}

func BenchmarkNetworkSlotTransportSendMultiSlot(b *testing.B) {
	ctx := context.Background()
	tx := networkSlotTransport{sender: discardOwnedSlotSender{}}
	var batch []multiraft.Envelope
	for _, slotID := range []multiraft.SlotID{1, 4, 7, 10} {
		for _, peer := range []uint64{2, 3} {
			batch = append(batch, multiraft.Envelope{
				SlotID: slotID,
				Message: raftpb.Message{
					From:    1,
					To:      peer,
					Type:    raftpb.MsgHeartbeat,
					Term:    7,
					Commit:  42,
					Context: []byte("0123456789abcdef"),
				},
			})
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := tx.Send(ctx, batch); err != nil {
			b.Fatal(err)
		}
	}
}

type recordingMultiPeerOwnedSender struct {
	frames map[uint64][]byte
}

func (s *recordingMultiPeerOwnedSender) Send(context.Context, uint64, uint8, []byte) error {
	return errors.New("unexpected non-owned send")
}

func (s *recordingMultiPeerOwnedSender) SendOwned(_ context.Context, nodeID uint64, serviceID uint8, payload transport.OwnedBuffer) error {
	if serviceID != clusternet.MsgSlotRaftBatch {
		return errors.New("unexpected service id")
	}
	if s.frames == nil {
		s.frames = make(map[uint64][]byte)
	}
	s.frames[nodeID] = append([]byte(nil), payload.Bytes()...)
	payload.Release()
	return nil
}

type discardOwnedSlotSender struct{}

func (discardOwnedSlotSender) Send(context.Context, uint64, uint8, []byte) error {
	return errors.New("unexpected non-owned send")
}

func (discardOwnedSlotSender) SendOwned(_ context.Context, _ uint64, _ uint8, payload transport.OwnedBuffer) error {
	payload.Release()
	return nil
}

type recordingOwnedSlotSender struct {
	nodeID         uint64
	serviceID      uint8
	payload        []byte
	sendCount      int
	ownedSendCount int
}

type failFirstSlotSender struct {
	err     error
	nodeIDs []uint64
}

type failingSlotSender struct {
	err     error
	nodeIDs []uint64
}

func (s *failFirstSlotSender) Send(_ context.Context, nodeID uint64, _ uint8, _ []byte) error {
	s.nodeIDs = append(s.nodeIDs, nodeID)
	if len(s.nodeIDs) == 1 {
		return s.err
	}
	return nil
}

func (s *failingSlotSender) Send(_ context.Context, nodeID uint64, _ uint8, _ []byte) error {
	s.nodeIDs = append(s.nodeIDs, nodeID)
	return s.err
}

func (s *recordingOwnedSlotSender) Send(context.Context, uint64, uint8, []byte) error {
	s.sendCount++
	return errors.New("normal send")
}

func (s *recordingOwnedSlotSender) SendOwned(_ context.Context, nodeID uint64, serviceID uint8, payload transport.OwnedBuffer) error {
	s.ownedSendCount++
	s.nodeID = nodeID
	s.serviceID = serviceID
	s.payload = append([]byte(nil), payload.Bytes()...)
	payload.Release()
	return nil
}
