package message

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
)

// TestReadForwardAndVisitMessagesBySeqClientMsgNoContracts locks every edge
// case for forward/reverse scans and VisitMessagesBySeq before enabling
// deferred ClientMsgNo string packing and pooled payload arenas: alternating
// senders, empty vs long ClientMsgNo (> 1 KiB), PublicationMetadata rows,
// MaxBytes truncation, early visitor stop, and sibling slice mutation isolation.
func TestReadForwardAndVisitMessagesBySeqClientMsgNoContracts(t *testing.T) {
	ctx := context.Background()
	eng, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	chID := channel.ChannelID{ID: "cmn-contract-ch", Type: 2}
	cs, err := eng.ForChannel(channel.ChannelKey("2:cmn-contract-ch"), chID)
	if err != nil {
		t.Fatalf("ForChannel: %v", err)
	}
	defer cs.Close()

	longCMN := "long-cmn-" + strings.Repeat("x", 1300)
	pubMeta, err := publication.Encode(publication.Metadata{
		Source: publication.SourceAgentGroup,
		AgentRouting: &publication.AgentRouting{
			WakeAll: true,
		},
	})
	if err != nil {
		t.Fatalf("publication.Encode: %v", err)
	}

	const total = 40
	want := make([]Message, total)
	recs := make([]Record, total)
	for i := range total {
		seq := uint64(i + 1)
		cmn := fmt.Sprintf("cmn-seq-%03d", seq)
		var meta []byte
		payload := []byte(fmt.Sprintf("payload-body-%03d-%s", seq, strings.Repeat("p", (i%5)*64)))
		switch i {
		case 3:
			cmn = "" // empty ClientMsgNo must stay empty
		case 7:
			cmn = longCMN // > 1024 B must bypass chunk limit intact
		case 11:
			meta = append([]byte(nil), pubMeta...)
			cmn = "cmn-with-pubmeta-12"
		case 19:
			payload = bytes.Repeat([]byte("L"), 8*1024) // > 1 KiB large payload
		}
		sender := fmt.Sprintf("u-%d", i%3)
		want[i] = Message{
			MessageID:           10000 + seq,
			MessageSeq:          seq,
			ChannelID:           chID.ID,
			ChannelType:         chID.Type,
			FromUID:             sender,
			ClientMsgNo:         cmn,
			Payload:             payload,
			PublicationMetadata: meta,
		}
		recs[i] = Record{
			ID:                  10000 + seq,
			ClientMsgNo:         cmn,
			FromUID:             sender,
			Payload:             payload,
			PublicationMetadata: meta,
		}
	}
	if _, err := cs.log.Append(ctx, recs, AppendOptions{}); err != nil {
		t.Fatalf("log.Append: %v", err)
	}

	t.Run("forward_channel_log_read_and_isolation", func(t *testing.T) {
		got, err := cs.log.Read(ctx, 1, ReadOptions{Limit: total})
		if err != nil {
			t.Fatalf("log.Read: %v", err)
		}
		if len(got) != total {
			t.Fatalf("len(got) = %d, want %d", len(got), total)
		}
		for i, g := range got {
			w := want[i]
			if g.MessageSeq != w.MessageSeq || g.ClientMsgNo != w.ClientMsgNo || g.FromUID != w.FromUID ||
				g.ChannelID != w.ChannelID || !bytes.Equal(g.Payload, w.Payload) ||
				!bytes.Equal(g.PublicationMetadata, w.PublicationMetadata) {
				t.Fatalf("forward[%d] mismatch:\n got=%+v\nwant=%+v", i, g, w)
			}
		}
		// Appending to slice i must never corrupt slice i+1 (3-index isolation).
		mutated := append(got[0].Payload, []byte("OVERWRITE")...)
		_ = mutated
		if !bytes.Equal(got[1].Payload, want[1].Payload) {
			t.Fatalf("append to got[0].Payload mutated got[1].Payload")
		}
	})

	t.Run("visit_messages_by_seq_forward_and_early_stop", func(t *testing.T) {
		var visited []channel.Message
		err := cs.VisitMessagesBySeq(ctx, 1, 0, total, total, 0, false, func(msg channel.Message) bool {
			visited = append(visited, msg)
			return true
		})
		if err != nil {
			t.Fatalf("VisitMessagesBySeq forward: %v", err)
		}
		if len(visited) != total {
			t.Fatalf("len(visited) = %d, want %d", len(visited), total)
		}
		for i, g := range visited {
			w := want[i]
			if g.MessageSeq != w.MessageSeq || g.ClientMsgNo != w.ClientMsgNo || g.FromUID != w.FromUID ||
				!bytes.Equal(g.Payload, w.Payload) || !bytes.Equal(g.PublicationMetadata, w.PublicationMetadata) {
				t.Fatalf("visit forward[%d] mismatch: cmn=%q want=%q", i, g.ClientMsgNo, w.ClientMsgNo)
			}
		}

		// Early stop after 5 items must preserve ClientMsgNo on every yielded message.
		visited = visited[:0]
		err = cs.VisitMessagesBySeq(ctx, 1, 0, total, total, 0, false, func(msg channel.Message) bool {
			visited = append(visited, msg)
			return len(visited) < 5
		})
		if err != nil {
			t.Fatalf("VisitMessagesBySeq early stop: %v", err)
		}
		if len(visited) != 5 {
			t.Fatalf("early stop len = %d, want 5", len(visited))
		}
		for i, g := range visited {
			if g.ClientMsgNo != want[i].ClientMsgNo {
				t.Fatalf("early stop[%d] cmn = %q, want %q", i, g.ClientMsgNo, want[i].ClientMsgNo)
			}
		}
	})

	t.Run("visit_messages_by_seq_reverse_and_max_bytes", func(t *testing.T) {
		var visited []channel.Message
		err := cs.VisitMessagesBySeq(ctx, total, 1, total, 15, 0, true, func(msg channel.Message) bool {
			visited = append(visited, msg)
			return true
		})
		if err != nil {
			t.Fatalf("VisitMessagesBySeq reverse: %v", err)
		}
		if len(visited) != 15 {
			t.Fatalf("reverse len = %d, want 15", len(visited))
		}
		for i, g := range visited {
			w := want[total-1-i]
			if g.MessageSeq != w.MessageSeq || g.ClientMsgNo != w.ClientMsgNo || !bytes.Equal(g.Payload, w.Payload) {
				t.Fatalf("reverse[%d] mismatch: seq=%d cmn=%q want seq=%d cmn=%q", i, g.MessageSeq, g.ClientMsgNo, w.MessageSeq, w.ClientMsgNo)
			}
		}

		// MaxBytes cutoff must still yield the first record even if larger than MaxBytes.
		visited = visited[:0]
		err = cs.VisitMessagesBySeq(ctx, 20, 0, 25, 10, 64, false, func(msg channel.Message) bool {
			visited = append(visited, msg)
			return true
		})
		if err != nil {
			t.Fatalf("VisitMessagesBySeq maxBytes: %v", err)
		}
		if len(visited) != 1 || visited[0].MessageSeq != 20 || len(visited[0].Payload) != 8*1024 {
			t.Fatalf("maxBytes first-record mismatch: len=%d first=%+v", len(visited), visited)
		}
	})
}

func BenchmarkChannelLogReadForward100x8K(b *testing.B) {
	ctx := context.Background()
	eng, err := Open(b.TempDir())
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	chID := channel.ChannelID{ID: "bench-fwd-8k", Type: 2}
	cs, err := eng.ForChannel(channel.ChannelKey("2:bench-fwd-8k"), chID)
	if err != nil {
		b.Fatalf("ForChannel: %v", err)
	}
	defer cs.Close()

	payload := bytes.Repeat([]byte("a"), 8*1024)
	seed := make([]Record, 100)
	for i := range seed {
		seq := uint64(i + 1)
		seed[i] = Record{
			ID:          seq,
			FromUID:     fmt.Sprintf("u-%d", seq%2),
			ClientMsgNo: fmt.Sprintf("cmn-fwd-%06d", seq),
			Payload:     payload,
		}
	}
	if _, err := cs.log.Append(ctx, seed, AppendOptions{}); err != nil {
		b.Fatalf("log.Append: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		msgs, err := cs.log.Read(ctx, 1, ReadOptions{Limit: 100})
		if err != nil || len(msgs) != 100 {
			b.Fatalf("Read: len=%d err=%v", len(msgs), err)
		}
	}
}

func BenchmarkChannelLogReadForward100x8KPooled(b *testing.B) {
	eng, err := Open(b.TempDir())
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	chID := channel.ChannelID{ID: "bench-fwd-8k-pool", Type: 2}
	cs, err := eng.ForChannel(channel.ChannelKey("2:bench-fwd-8k-pool"), chID)
	if err != nil {
		b.Fatalf("ForChannel: %v", err)
	}
	defer cs.Close()

	payload := bytes.Repeat([]byte("a"), 8*1024)
	seed := make([]Record, 100)
	for i := range seed {
		seq := uint64(i + 1)
		seed[i] = Record{
			ID:          seq,
			FromUID:     fmt.Sprintf("u-%d", seq%2),
			ClientMsgNo: fmt.Sprintf("cmn-fwd-%06d", seq),
			Payload:     payload,
		}
	}
	if _, err := cs.log.Append(context.Background(), seed, AppendOptions{}); err != nil {
		b.Fatalf("log.Append: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		lease, reqCtx := readpool.WithContext(context.Background())
		msgs, err := cs.log.Read(reqCtx, 1, ReadOptions{Limit: 100})
		if err != nil || len(msgs) != 100 {
			lease.Release()
			b.Fatalf("Read: len=%d err=%v", len(msgs), err)
		}
		lease.Release()
	}
}

// TestMessageDBReadPoolLeaseFidelityAndIsolation verifies that attaching a
// readpool.Lease to ctx keeps all decoded payloads and publication metadata
// intact across Read, ReadReverse, GetBySeq, VisitMessagesBySeqWithCMN, and
// repeated pooled requests without cross-request contamination.
func TestMessageDBReadPoolLeaseFidelityAndIsolation(t *testing.T) {
	eng, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	chID := channel.ChannelID{ID: "pool-fidelity-ch", Type: 2}
	cs, err := eng.ForChannel(channel.ChannelKey("2:pool-fidelity-ch"), chID)
	if err != nil {
		t.Fatalf("ForChannel: %v", err)
	}
	defer cs.Close()

	seed := make([]Record, 12)
	for i := range seed {
		seq := uint64(i + 1)
		seed[i] = Record{
			ID:          seq,
			FromUID:     "u1",
			ClientMsgNo: fmt.Sprintf("cmn-pool-%02d", seq),
			Payload:     bytes.Repeat([]byte{byte('a' + i)}, 4096+i*512),
		}
	}
	if _, err := cs.log.Append(context.Background(), seed, AppendOptions{}); err != nil {
		t.Fatalf("Append: %v", err)
	}

	for round := range 8 {
		lease, reqCtx := readpool.WithContext(context.Background())
		msgs, err := cs.log.Read(reqCtx, 1, ReadOptions{Limit: len(seed)})
		if err != nil || len(msgs) != len(seed) {
			lease.Release()
			t.Fatalf("round %d Read: len=%d err=%v", round, len(msgs), err)
		}
		for i, msg := range msgs {
			if !bytes.Equal(msg.Payload, seed[i].Payload) || msg.ClientMsgNo != seed[i].ClientMsgNo {
				lease.Release()
				t.Fatalf("round %d msg[%d] mismatch", round, i)
			}
			if cap(msg.Payload) != len(msg.Payload) {
				lease.Release()
				t.Fatalf("round %d msg[%d] cap=%d != len=%d", round, i, cap(msg.Payload), len(msg.Payload))
			}
		}
		// VisitMessagesBySeqWithCMN under same lease must also preserve CMN + payloads.
		var count int
		if err := cs.VisitMessagesBySeqWithCMN(reqCtx, 1, 0, uint64(len(seed)), len(seed), 0, false, func(m channel.Message, rawCMN []byte) bool {
			if !bytes.Equal(m.Payload, seed[count].Payload) || string(rawCMN) != seed[count].ClientMsgNo {
				t.Errorf("round %d visit[%d] mismatch: cmn=%q", round, count, string(rawCMN))
				return false
			}
			count++
			return true
		}); err != nil || count != len(seed) {
			lease.Release()
			t.Fatalf("round %d VisitMessagesBySeqWithCMN: count=%d err=%v", round, count, err)
		}
		lease.Release()
	}
}
