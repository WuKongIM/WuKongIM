package message

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"testing"

	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
)

func buildBenchCompatRecord(msg channel.Message) channel.Record {
	payload := make([]byte, 0, channel.DurableMessageHeaderSize+len(msg.Payload)+64)
	payload = append(payload, channel.DurableMessageCodecVersion)
	payload = binary.BigEndian.AppendUint64(payload, msg.MessageID)
	payload = append(payload, 0, byte(msg.Setting), byte(msg.StreamFlag), msg.ChannelType)
	payload = binary.BigEndian.AppendUint32(payload, msg.Expire)
	payload = binary.BigEndian.AppendUint64(payload, msg.ClientSeq)
	payload = binary.BigEndian.AppendUint64(payload, msg.StreamID)
	payload = binary.BigEndian.AppendUint32(payload, uint32(msg.Timestamp))
	payload = binary.BigEndian.AppendUint64(payload, compatTestFNV64a(msg.Payload))
	payload = appendCompatTestString(payload, msg.MsgKey)
	payload = appendCompatTestString(payload, msg.ClientMsgNo)
	payload = appendCompatTestString(payload, msg.StreamNo)
	payload = appendCompatTestString(payload, msg.ChannelID)
	payload = appendCompatTestString(payload, msg.Topic)
	payload = appendCompatTestString(payload, msg.FromUID)
	payload = appendCompatTestBytes(payload, msg.Payload)
	return channel.Record{ID: msg.MessageID, Payload: payload, SizeBytes: len(payload)}
}

func TestChannelStoreVisitMessagesBySeqEdgeCases(t *testing.T) {
	eng, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	key := channel.ChannelKey("2:group_visit_01")
	id := channel.ChannelID{ID: "group_visit_01", Type: 2}
	store := mustForChannel(t, eng, key, id)
	defer store.Close()

	records := make([]channel.Record, 10)
	for i := range records {
		records[i] = buildBenchCompatRecord(channel.Message{
			MessageID:   uint64(1000 + i),
			ChannelID:   id.ID,
			ChannelType: id.Type,
			FromUID:     fmt.Sprintf("u_%d", i%3),
			ClientMsgNo: fmt.Sprintf("cmn_%03d", i),
			Payload:     []byte(fmt.Sprintf("payload_%03d", i)),
		})
	}
	if _, err := store.Append(records); err != nil {
		t.Fatalf("Append: %v", err)
	}

	ctx := context.Background()

	// Reverse visit with minSeq bound stops early and matches ListMessagesBySeq.
	var rev []channel.Message
	if err := store.VisitMessagesBySeq(ctx, 8, 5, 0, 10, 0, true, func(m channel.Message) bool {
		rev = append(rev, m)
		return true
	}); err != nil {
		t.Fatalf("VisitMessagesBySeq(reverse minSeq): %v", err)
	}
	if len(rev) != 4 || rev[0].MessageSeq != 8 || rev[3].MessageSeq != 5 {
		t.Fatalf("reverse minSeq got len=%d, want 4 [8 7 6 5]", len(rev))
	}
	if !bytes.Equal(rev[0].Payload, []byte("payload_007")) || rev[0].ChannelID != id.ID {
		t.Fatalf("reverse payload/channel mismatch: %+v", rev[0])
	}

	// Callback returning false stops immediately.
	var stopped []uint64
	if err := store.VisitMessagesBySeq(ctx, 10, 1, 0, 10, 0, true, func(m channel.Message) bool {
		stopped = append(stopped, m.MessageSeq)
		return len(stopped) < 2
	}); err != nil {
		t.Fatalf("VisitMessagesBySeq(stop): %v", err)
	}
	if len(stopped) != 2 || stopped[0] != 10 || stopped[1] != 9 {
		t.Fatalf("early stop got %v, want [10 9]", stopped)
	}

	// Forward visit with maxSeq bound.
	var fwd []uint64
	if err := store.VisitMessagesBySeq(ctx, 3, 0, 6, 10, 0, false, func(m channel.Message) bool {
		fwd = append(fwd, m.MessageSeq)
		return true
	}); err != nil {
		t.Fatalf("VisitMessagesBySeq(forward maxSeq): %v", err)
	}
	if len(fwd) != 4 || fwd[0] != 3 || fwd[3] != 6 {
		t.Fatalf("forward maxSeq got %v, want [3 4 5 6]", fwd)
	}

	// Single-item limit=1 fast path still honors minSeq.
	var single []uint64
	if err := store.VisitMessagesBySeq(ctx, 4, 5, 0, 1, 0, true, func(m channel.Message) bool {
		single = append(single, m.MessageSeq)
		return true
	}); err != nil {
		t.Fatalf("VisitMessagesBySeq(single below minSeq): %v", err)
	}
	if len(single) != 0 {
		t.Fatalf("single below minSeq got %v, want empty", single)
	}
}

func BenchmarkListAndVisitMessagesBySeqReverse10(b *testing.B) {
	eng, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer eng.Close()

	key := channel.ChannelKey("2:group_bench_01")
	id := channel.ChannelID{ID: "group_bench_01", Type: 2}
	store, err := eng.ForChannel(key, id)
	if err != nil {
		b.Fatal(err)
	}
	defer store.Close()

	records := make([]channel.Record, 20)
	for i := range records {
		records[i] = buildBenchCompatRecord(channel.Message{
			MessageID:   uint64(2000 + i),
			ChannelID:   id.ID,
			ChannelType: id.Type,
			FromUID:     "u_sender_0001",
			ClientMsgNo: fmt.Sprintf("cmn_bench_%04d", i),
			Payload:     []byte(`{"type":1,"content":"hello world payload for benchmark"}`),
		})
	}
	if _, err := store.Append(records); err != nil {
		b.Fatal(err)
	}

	ctx := context.Background()
	b.Run("ListMessagesBySeq", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			msgs, err := store.ListMessagesBySeq(ctx, 20, 10, 64<<10, true)
			if err != nil || len(msgs) != 10 {
				b.Fatalf("ListMessagesBySeq = (len=%d, err=%v)", len(msgs), err)
			}
		}
	})
	b.Run("VisitMessagesBySeq", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			count := 0
			err := store.VisitMessagesBySeq(ctx, 20, 1, 0, 10, 64<<10, true, func(m channel.Message) bool {
				count++
				return true
			})
			if err != nil || count != 10 {
				b.Fatalf("VisitMessagesBySeq = (count=%d, err=%v)", count, err)
			}
		}
	})
}
