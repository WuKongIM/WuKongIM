package workload

import (
	"bytes"
	"compress/flate"
	"context"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/bench/metrics"
	"github.com/WuKongIM/WuKongIM/pkg/bench/model"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

func compressedLen(t *testing.T, data []byte) int {
	t.Helper()
	var buf bytes.Buffer
	w, err := flate.NewWriter(&buf, flate.DefaultCompression)
	if err != nil {
		t.Fatalf("flate.NewWriter() error = %v", err)
	}
	if _, err := w.Write(data); err != nil {
		t.Fatalf("flate.Write() error = %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("flate.Close() error = %v", err)
	}
	return buf.Len()
}

func TestHighEntropyPayloadIsDeterministicIncompressibleAndPreservesMarker(t *testing.T) {
	pw := &PersonWorkload{
		cfg: PersonConfig{
			RunID:            "run-entropy",
			ProfileName:      "person",
			TrafficName:      "t1",
			ClientMsgPrefix:  "bench-msg",
			PayloadSizeBytes: 1024,
			PayloadMode:      model.PayloadModeHighEntropy,
		},
	}

	p1 := pw.buildPayload("run", 3, 42)
	p2 := pw.buildPayload("run", 3, 42)
	p3 := pw.buildPayload("run", 3, 43)
	if len(p1) != 1024 {
		t.Fatalf("len(high_entropy payload) = %d, want 1024", len(p1))
	}
	if !bytes.Equal(p1, p2) {
		t.Fatal("high_entropy payload is not deterministic for identical inputs")
	}
	if bytes.Equal(p1, p3) {
		t.Fatal("high_entropy payload did not vary across messageIndex")
	}
	marker := []byte(pw.payloadMarker("run", 3, 42))
	if !bytes.HasPrefix(p1, marker) {
		t.Fatalf("high_entropy payload does not preserve marker prefix %q", marker)
	}
	if comp := compressedLen(t, p1); comp < 900 {
		t.Fatalf("compressed size of 1024B high_entropy payload = %d (< 900), expected incompressible tail", comp)
	}

	gw := &GroupWorkload{
		cfg: GroupConfig{
			RunID:            "run-entropy",
			ProfileName:      "group",
			TrafficName:      "t1",
			ClientMsgPrefix:  "bench-msg",
			PayloadSizeBytes: 1024,
			PayloadMode:      model.PayloadModeHighEntropy,
		},
	}
	gp1 := gw.buildPayload("run", 5, 99)
	gp2 := gw.buildPayload("run", 5, 99)
	if len(gp1) != 1024 || !bytes.Equal(gp1, gp2) {
		t.Fatalf("group high_entropy payload len=%d deterministic=%v", len(gp1), bytes.Equal(gp1, gp2))
	}
	if compGroup := compressedLen(t, gp1); compGroup < 900 {
		t.Fatalf("compressed size of 1024B group high_entropy payload = %d (< 900)", compGroup)
	}
}

func TestWorkloadsPropagateNoPersistFlag(t *testing.T) {
	sender := newRecordingPersonClient()
	recipient := newRecordingPersonClient()
	sender.sendacks = append(sender.sendacks, &frame.SendackPacket{
		ClientSeq:   1,
		ClientMsgNo: "bench-msg-run-np-person-t1-run-ch0-msg1",
		MessageID:   1,
		MessageSeq:  1,
		ReasonCode:  frame.ReasonSuccess,
	})

	pw, err := NewPersonWorkload(PersonConfig{
		RunID:            "run-np",
		ProfileName:      "person",
		TrafficName:      "t1",
		ClientMsgPrefix:  "bench-msg",
		PayloadSizeBytes: 128,
		PayloadMode:      model.PayloadModeHighEntropy,
		NoPersist:        true,
		Pairs:            []PersonPair{{ChannelIndex: 0, SenderUID: "u0", RecipientUID: "u1"}},
		AckTimeout:       time.Second,
		Metrics:          metrics.NewRegistry(),
	}, map[string]PersonClient{"u0": sender, "u1": recipient})
	if err != nil {
		t.Fatalf("NewPersonWorkload() error = %v", err)
	}
	if err := pw.sendPairInPhase(context.Background(), PersonPair{ChannelIndex: 0, SenderUID: "u0", RecipientUID: "u1"}, "run", 1); err != nil {
		t.Fatalf("sendPairInPhase() error = %v", err)
	}
	if len(sender.sentFrames) != 1 || !sender.sentFrames[0].Framer.NoPersist {
		t.Fatalf("PersonWorkload sentFrames=%d NoPersist=%v, want 1 / true", len(sender.sentFrames), len(sender.sentFrames) > 0 && sender.sentFrames[0].Framer.NoPersist)
	}

	gSender := newRecordingPersonClient()
	gSender.sendacks = append(gSender.sendacks, &frame.SendackPacket{
		ClientSeq:   1,
		ClientMsgNo: "bench-msg-run-np-group-t1-run-ch0-msg1",
		MessageID:   2,
		MessageSeq:  1,
		ReasonCode:  frame.ReasonSuccess,
	})
	gw, err := NewGroupWorkload(GroupConfig{
		RunID:            "run-np",
		ProfileName:      "group",
		TrafficName:      "t1",
		ClientMsgPrefix:  "bench-msg",
		PayloadSizeBytes: 128,
		PayloadMode:      model.PayloadModeHighEntropy,
		NoPersist:        true,
		AckTimeout:       time.Second,
		Channels:         []GroupChannel{{ChannelIndex: 0, ChannelID: "g-0", OnlineMembers: []string{"u0"}}},
		Metrics:          metrics.NewRegistry(),
	}, map[string]PersonClient{"u0": gSender})
	if err != nil {
		t.Fatalf("NewGroupWorkload() error = %v", err)
	}
	if err := gw.sendChannelFromSenderInPhase(context.Background(), "run", GroupChannel{ChannelIndex: 0, ChannelID: "g-0", OnlineMembers: []string{"u0"}}, 1, "u0"); err != nil {
		t.Fatalf("sendChannelFromSenderInPhase() error = %v", err)
	}
	if len(gSender.sentFrames) != 1 || !gSender.sentFrames[0].Framer.NoPersist {
		t.Fatalf("GroupWorkload sentFrames=%d NoPersist=%v, want 1 / true", len(gSender.sentFrames), len(gSender.sentFrames) > 0 && gSender.sentFrames[0].Framer.NoPersist)
	}
}
