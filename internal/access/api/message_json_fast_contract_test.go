package api

import (
	"bytes"
	"encoding/json"
	"math"
	"testing"

	messageusecase "github.com/WuKongIM/WuKongIM/internal/usecase/message"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
)

// TestMessageSyncFastJSONEventSnapshotAndAgentRoutingParity verifies byte-for-byte
// parity against encoding/json.Marshal for all EventMeta.Events[].Snapshot value
// types (including sorted keys, HTML escaping, Unicode separators, numeric edge
// cases, and NaN/Inf error propagation) and AgentRouting wire metadata.
func TestMessageSyncFastJSONEventSnapshotAndAgentRoutingParity(t *testing.T) {
	pubAgent, err := publication.EncodeAgentRouting(publication.AgentRouting{
		WakeUIDs:       []string{"agent-a", "agent-b<>&\"\\\n"},
		WakeAll:        true,
		TraceID:        "trace<>&\"1",
		CausationMsgID: 123456789012345,
		HopDepth:       4,
	})
	if err != nil {
		// Control char \n is rejected by EncodeAgentRouting; keep printable HTML chars.
		pubAgent, err = publication.EncodeAgentRouting(publication.AgentRouting{
			WakeUIDs:       []string{"agent-a", "agent-b<>&\"\\"},
			WakeAll:        true,
			TraceID:        "trace<>&\"1",
			CausationMsgID: 123456789012345,
			HopDepth:       4,
		})
		if err != nil {
			t.Fatalf("EncodeAgentRouting: %v", err)
		}
	}
	pubMQTT, err := publication.Encode(publication.Metadata{Source: publication.SourceMQTT, AcceptedAtMS: 1700000000000, PublisherNamespace: "default", PublisherClientID: "c1", OriginalTopic: "t/1"})
	if err != nil {
		t.Fatalf("Encode(MQTT): %v", err)
	}

	snapshots := []map[string]any{
		{},
		{"z": "last", "a": "first", "m": "middle"},
		{
			"str_escape": "a<b>c&d\"e\\f\t\r\n\x00\u2028\u2029中文",
			"bool_t":     true,
			"bool_f":     false,
			"nil_val":    nil,
			"int_val":    -42,
			"int64_val":  int64(9007199254740993),
			"uint64_val": uint64(18446744073709551615),
			"float_int":  float64(100),
			"float_neg":  float64(-0.0),
			"float_frac": float64(3.141592653589793),
			"float_sci":  float64(1e25),
			"float_tiny": float64(1e-8),
			"nested_arr": []any{nil, true, false, 1, "x<y>", []any{}, map[string]any{"k2": 2, "k1": 1}},
			"empty_arr":  []any{},
			"empty_map":  map[string]any{},
			"json_num":   json.Number("12345.6789"),
			"custom":     struct{ X int }{X: 7},
		},
	}

	msgs := make([]messageusecase.SyncedMessage, 0, len(snapshots)+3)
	for i, snap := range snapshots {
		msgs = append(msgs, messageusecase.SyncedMessage{
			MessageID:           uint64(100 + i),
			MessageSeq:          uint64(i + 1),
			ClientMsgNo:         "cmn-snap",
			FromUID:             "u1",
			ChannelID:           "g1",
			ChannelType:         2,
			Payload:             []byte(`{"hi":1}`),
			PublicationMetadata: pubAgent,
			EventMeta: &messageusecase.MessageEventMeta{
				HasEvents: true,
				Events: []messageusecase.MessageEventKeyMeta{{
					EventKey:        "main",
					Status:          "open",
					LastMsgEventSeq: 3,
					Snapshot:        snap,
				}},
			},
		})
	}
	// Non-AgentGroup valid MQTT metadata and invalid corrupt metadata must both omit agent_routing.
	msgs = append(msgs,
		messageusecase.SyncedMessage{
			MessageID: 201, MessageSeq: 10, ChannelID: "g1", ChannelType: 2,
			Payload: []byte("a"), PublicationMetadata: pubMQTT,
		},
		messageusecase.SyncedMessage{
			MessageID: 202, MessageSeq: 11, ChannelID: "g1", ChannelType: 2,
			Payload: []byte("b"), PublicationMetadata: []byte{0xff, 0x00, 0x01},
		},
	)

	res := messageusecase.SyncChannelMessagesResult{More: true, Messages: msgs}
	got, err := appendChannelMessageSyncJSON(nil, "u1", 1, 20, res)
	if err != nil {
		t.Fatalf("appendChannelMessageSyncJSON: %v", err)
	}
	wantMsgs := make([]legacyMessageResp, 0, len(msgs))
	for _, msg := range msgs {
		wantMsgs = append(wantMsgs, newLegacyMessageResp("u1", msg))
	}
	wantResp := syncChannelMessagesResponse{
		StartMessageSeq: 1,
		EndMessageSeq:   20,
		More:            1,
		Messages:        wantMsgs,
	}
	want, err := json.Marshal(wantResp)
	if err != nil {
		t.Fatalf("json.Marshal(wantResp): %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("JSON parity mismatch:\ngot:  %s\nwant: %s", got, want)
	}

	// Failure mode: NaN/Inf floats inside Snapshot must propagate an error just like json.Marshal.
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		badRes := messageusecase.SyncChannelMessagesResult{
			Messages: []messageusecase.SyncedMessage{{
				MessageID: 300, MessageSeq: 1, ChannelID: "g1", ChannelType: 2,
				EventMeta: &messageusecase.MessageEventMeta{
					HasEvents: true,
					Events: []messageusecase.MessageEventKeyMeta{{
						EventKey: "main",
						Status:   "open",
						Snapshot: map[string]any{"bad": bad},
					}},
				},
			}},
		}
		if _, err := appendChannelMessageSyncJSON(nil, "u1", 1, 1, badRes); err == nil {
			t.Fatalf("appendChannelMessageSyncJSON(%v) succeeded, want error", bad)
		}
	}
}
