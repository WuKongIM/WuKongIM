package cluster

import (
	"bytes"
	"fmt"
	"slices"
	"testing"

	channelruntime "github.com/WuKongIM/WuKongIM/pkg/channel"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

func TestBuildMessageUpdateOverlayReadsAndApplyByGroup(t *testing.T) {
	// Mix contiguous runs, distinct channels, and non-adjacent duplicate channels.
	msgs := []*channelruntime.Message{
		{ChannelID: "g1", ChannelType: 2, MessageID: 10, MessageSeq: 1, Payload: []byte("orig-10")},
		{ChannelID: "g1", ChannelType: 2, MessageID: 11, MessageSeq: 2, Payload: []byte("orig-11")},
		{ChannelID: "g2", ChannelType: 2, MessageID: 20, MessageSeq: 1, Payload: []byte("orig-20")},
		{ChannelID: "g1", ChannelType: 2, MessageID: 12, MessageSeq: 3, Payload: []byte("orig-12")},
	}
	var msgGroup [metadb.MaxMessageUpdatePage]int
	reads := buildMessageUpdateOverlayReads(msgs, msgGroup[:len(msgs)])
	if len(reads) != 2 {
		t.Fatalf("len(reads) = %d, want 2", len(reads))
	}
	if reads[0].ChannelID != "g1" || !slices.Equal(reads[0].IDs, []uint64{10, 11, 12}) {
		t.Fatalf("reads[0] = %+v, want g1 [10 11 12]", reads[0])
	}
	if reads[1].ChannelID != "g2" || !slices.Equal(reads[1].IDs, []uint64{20}) {
		t.Fatalf("reads[1] = %+v, want g2 [20]", reads[1])
	}
	// Verify full-slice capacity isolation between packed ID slices.
	reads[0].IDs = append(reads[0].IDs, 999)
	if !slices.Equal(reads[1].IDs, []uint64{20}) {
		t.Fatalf("appending reads[0].IDs corrupted reads[1].IDs: %v", reads[1].IDs)
	}

	pages := []metadb.MessageUpdatePage{
		{Updates: []metadb.MessageUpdate{
			{ChannelID: "g1", ChannelType: 2, MessageID: 12, MessageSeq: 3, Version: 2, Payload: []byte("edited-12"), UpdatedAtMS: 555},
			// Sequence mismatch must be ignored.
			{ChannelID: "g1", ChannelType: 2, MessageID: 10, MessageSeq: 99, Version: 2, Payload: []byte("wrong-seq")},
		}},
		{},
	}
	applyMessageUpdatePagesByGroup(msgs, pages, msgGroup[:len(msgs)])
	if !bytes.Equal(msgs[0].Payload, []byte("orig-10")) || !bytes.Equal(msgs[1].Payload, []byte("orig-11")) || !bytes.Equal(msgs[2].Payload, []byte("orig-20")) {
		t.Fatalf("unexpected mutation on unedited/mismatched msgs: %q %q %q", msgs[0].Payload, msgs[1].Payload, msgs[2].Payload)
	}
	if !bytes.Equal(msgs[3].Payload, []byte("edited-12")) || msgs[3].Version != 2 || msgs[3].UpdatedAtMS != 555 {
		t.Fatalf("edited msg = %+v, want edited-12 v2 ts=555", msgs[3])
	}
}

func BenchmarkBuildMessageUpdateOverlayReads100Distinct(b *testing.B) {
	msgs := make([]*channelruntime.Message, 100)
	for i := range msgs {
		msgs[i] = &channelruntime.Message{
			ChannelID:   fmt.Sprintf("group_%06d", i),
			ChannelType: 2,
			MessageID:   uint64(1000 + i),
			MessageSeq:  uint64(i + 1),
		}
	}
	var msgGroup [metadb.MaxMessageUpdatePage]int
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reads := buildMessageUpdateOverlayReads(msgs, msgGroup[:len(msgs)])
		if len(reads) != 100 {
			b.Fatalf("len(reads) = %d", len(reads))
		}
	}
}
