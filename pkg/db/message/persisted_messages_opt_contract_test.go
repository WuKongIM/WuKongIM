package message

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
)

func refFNV1a64(payload []byte) uint64 {
	h := uint64(fnv64aOffset)
	for _, b := range payload {
		h ^= uint64(b)
		h *= fnv64aPrime
	}
	return h
}

func TestHashPayloadBitExactParity(t *testing.T) {
	lengths := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 15, 16, 17, 23, 24, 31, 32, 33, 63, 64, 65, 255, 256, 4097, 131072}
	for _, n := range lengths {
		buf := make([]byte, n)
		for i := range buf {
			buf[i] = byte((i*31 + 17) & 0xff)
		}
		if got, want := hashPayload(buf), refFNV1a64(buf); got != want {
			t.Fatalf("hashPayload(len=%d) = %#x, want %#x", n, got, want)
		}
	}
}

func TestReadPersistedMessagesBatchSliceIsolationAndEdgeCases(t *testing.T) {
	eng, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	ctx := context.Background()
	longCMN := "long-cmn-" + strings.Repeat("z", 160) // > 128B stack scratch
	items := make([]PersistedMessageBatchItem, 0, 5)
	for i := 0; i < 4; i++ {
		cid := fmt.Sprintf("pm_iso_%02d", i)
		key := channel.ChannelKey("2:" + cid)
		id := channel.ChannelID{ID: cid, Type: 2}
		st := mustForChannel(t, eng, key, id)
		var recs []channel.Record
		if i != 1 { // channel 1 stays empty (LEO=0)
			for m := 0; m < 3; m++ {
				cmn := fmt.Sprintf("cmn_%d_%d", i, m)
				if i == 2 && m == 1 {
					cmn = longCMN
				}
				recs = append(recs, buildBenchCompatRecord(channel.Message{
					MessageID:   uint64(20000 + i*100 + m),
					ChannelID:   id.ID,
					ChannelType: id.Type,
					FromUID:     "sender",
					ClientMsgNo: cmn,
					Payload:     []byte(fmt.Sprintf("body_%d_%d", i, m)),
				}))
			}
		}
		if len(recs) > 0 {
			if _, err := st.Append(recs); err != nil {
				t.Fatalf("Append(%s): %v", cid, err)
			}
		} else {
			if _, err := st.LoadDurableFrontier(ctx); err != nil {
				t.Fatalf("LoadDurableFrontier(%s): %v", cid, err)
			}
		}
		if _, err := st.LoadRetentionState(); err != nil {
			t.Fatalf("LoadRetentionState(%s): %v", cid, err)
		}
		if err := st.Close(); err != nil {
			t.Fatalf("Close(%s): %v", cid, err)
		}
		items = append(items, PersistedMessageBatchItem{
			Key:      []byte(key),
			ID:       id,
			FromSeq:  3,
			Limit:    10,
			MaxBytes: 1 << 20,
			Reverse:  i%2 == 0,
		})
	}
	// Cold channel must miss without error.
	items = append(items, PersistedMessageBatchItem{
		Key:      []byte("2:pm_iso_cold"),
		ID:       channel.ChannelID{ID: "pm_iso_cold", Type: 2},
		FromSeq:  10,
		Limit:    10,
		MaxBytes: 1 << 20,
		Reverse:  true,
	})

	out := make([]PersistedMessageBatchOutcome, len(items))
	exceeded, err := eng.ReadPersistedMessagesBatch(ctx, items, 8<<20, out, nil)
	if err != nil || exceeded {
		t.Fatalf("ReadPersistedMessagesBatch = (%v, %v)", exceeded, err)
	}
	if !out[0].Hit || len(out[0].Messages) != 3 {
		t.Fatalf("item 0 = %+v", out[0])
	}
	if !out[1].Hit || len(out[1].Messages) != 0 {
		t.Fatalf("item 1 (empty) = %+v", out[1])
	}
	if !out[2].Hit || len(out[2].Messages) != 3 || out[2].Messages[1].ClientMsgNo != longCMN {
		t.Fatalf("item 2 (long cmn) = %+v", out[2])
	}
	if !out[3].Hit || len(out[3].Messages) != 1 { // forward FromSeq=3 -> only seq 3
		t.Fatalf("item 3 (forward) = %+v", out[3])
	}
	if out[4].Hit || out[4].Err != nil {
		t.Fatalf("item 4 (cold) = %+v", out[4])
	}

	// Verify strict slice & payload isolation across items.
	savedItem2First := out[2].Messages[0]
	savedItem2Payload := append([]byte(nil), out[2].Messages[0].Payload...)
	out[0].Messages = append(out[0].Messages, channel.Message{MessageID: 999999, ClientMsgNo: "sentinel"})
	out[0].Messages[0].Payload[0] = 'X'
	if out[2].Messages[0].MessageID != savedItem2First.MessageID || out[2].Messages[0].ClientMsgNo != savedItem2First.ClientMsgNo {
		t.Fatalf("append to item 0 corrupted item 2: got %+v want %+v", out[2].Messages[0], savedItem2First)
	}
	if !bytes.Equal(out[2].Messages[0].Payload, savedItem2Payload) {
		t.Fatalf("mutating item 0 payload aliased item 2")
	}

	// Verify maxBatchBytes stops immediately and signals exceeded.
	outBudget := make([]PersistedMessageBatchOutcome, len(items))
	exceeded, err = eng.ReadPersistedMessagesBatch(ctx, items, 10, outBudget, nil)
	if err != nil || !exceeded {
		t.Fatalf("expected budget exceeded, got (%v, %v)", exceeded, err)
	}
}
