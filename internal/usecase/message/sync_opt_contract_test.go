package message

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

type committedReadFunc func(context.Context, []MessageScanQuery) ([]MessageScanResult, error)

func (f committedReadFunc) ReadCommittedMessages(ctx context.Context, queries []MessageScanQuery) ([]MessageScanResult, error) {
	return f(ctx, queries)
}

// TestEnrichSyncedMessagesEventSummaryEdgeCasesAndNoMutation verifies lazy
// allocation on ordinary sync, single-parse stream snapshot parity, non-mutation
// of store-returned slices/payloads, and multi-event-key sorting semantics.
func TestEnrichSyncedMessagesEventSummaryEdgeCasesAndNoMutation(t *testing.T) {
	// 1. Ordinary non-stream messages must skip event store entirely and preserve result.
	store := &recordingMessageEventStore{
		stateRows: map[MessageEventMessageKey][]MessageEventState{},
	}
	app := New(Options{
		Reader: &recordingChannelMessageReader{page: ChannelMessagePage{
			Messages: []SyncedMessage{
				{ChannelID: "g1", ChannelType: 2, ClientMsgNo: "c1", MessageID: 1, MessageSeq: 1, Payload: []byte("plain")},
				{ChannelID: "g1", ChannelType: 2, ClientMsgNo: "c2", MessageID: 2, MessageSeq: 2, Payload: []byte("plain2")},
			},
		}},
		Memberships: liveSyncMembershipStore(),
		EventStore:  store,
	})
	res, err := app.SyncChannelMessages(context.Background(), SyncChannelMessagesQuery{
		LoginUID: "u1", ChannelID: "g1", ChannelType: 2, Limit: 10, IncludeEventMeta: true,
	})
	if err != nil {
		t.Fatalf("SyncChannelMessages(ordinary): %v", err)
	}
	if len(res.Messages) != 2 || res.Messages[0].EventMeta != nil || res.Messages[1].EventMeta != nil {
		t.Fatalf("ordinary messages unexpectedly enriched: %+v", res.Messages)
	}

	// 2. Single-key and multi-key stream messages (unsorted keys, full vs compact,
	// finish wake routing, invalid JSON snapshot fallback, and store-slice immutability).
	keySingle := MessageEventMessageKey{ChannelID: "g1", ChannelType: 2, ClientMsgNo: "s1"}
	keyMulti := MessageEventMessageKey{ChannelID: "g1", ChannelType: 2, ClientMsgNo: "s2"}
	keyInvalidJSON := MessageEventMessageKey{ChannelID: "g1", ChannelType: 2, ClientMsgNo: "s3"}
	origMulti := []MessageEventState{
		{
			ChannelID: "g1", ChannelType: 2, ClientMsgNo: "s2",
			EventKey: "tool:2", Status: EventStatusClosed, LastMsgEventSeq: 5,
			SnapshotPayload: []byte(`{"kind":"tool","result":"ok"}`),
		},
		{
			ChannelID: "g1", ChannelType: 2, ClientMsgNo: "s2",
			EventKey: EventKeyDefault, Status: EventStatusError, LastMsgEventSeq: 6,
			EndReason: 3, Error: "boom",
			SnapshotPayload: []byte(`{"kind":"text","text":"partial"}`),
		},
		{
			ChannelID: "g1", ChannelType: 2, ClientMsgNo: "s2",
			EventKey: EventKeyFinish, Status: EventStatusClosed, LastMsgEventSeq: 7,
			SnapshotPayload: []byte(`{"wake_uids":["agent-1"],"wake_all":true}`),
		},
	}
	origMultiOrder := []string{origMulti[0].EventKey, origMulti[1].EventKey, origMulti[2].EventKey}
	eventStore := &recordingMessageEventStore{
		stateRows: map[MessageEventMessageKey][]MessageEventState{
			keySingle: {{
				ChannelID: "g1", ChannelType: 2, ClientMsgNo: "s1",
				EventKey: EventKeyDefault, Status: EventStatusOpen, LastMsgEventSeq: 2,
				SnapshotPayload: []byte(`{"kind":"text","text":"hello stream"}`),
			}},
			keyMulti: origMulti,
			keyInvalidJSON: {{
				ChannelID: "g1", ChannelType: 2, ClientMsgNo: "s3",
				EventKey: EventKeyDefault, Status: EventStatusClosed, LastMsgEventSeq: 4,
				SnapshotPayload: []byte(`raw-non-json-bytes`),
			}},
		},
	}
	streamMsgs := []SyncedMessage{
		{ChannelID: "g1", ChannelType: 2, ClientMsgNo: "s1", MessageID: 11, MessageSeq: 1, Setting: legacySettingStream},
		{ChannelID: "g1", ChannelType: 2, ClientMsgNo: "s2", MessageID: 12, MessageSeq: 2, Setting: legacySettingStream},
		{ChannelID: "g1", ChannelType: 2, ClientMsgNo: "s3", MessageID: 13, MessageSeq: 3, Setting: legacySettingStream},
	}
	for _, mode := range []string{"full", "basic"} {
		t.Run("mode_"+mode, func(t *testing.T) {
			appStream := New(Options{
				Reader:      &recordingChannelMessageReader{page: ChannelMessagePage{Messages: append([]SyncedMessage(nil), streamMsgs...)}},
				Memberships: liveSyncMembershipStore(),
				EventStore:  eventStore,
			})
			got, err := appStream.SyncChannelMessages(context.Background(), SyncChannelMessagesQuery{
				LoginUID: "u1", ChannelID: "g1", ChannelType: 2, Limit: 10,
				IncludeEventMeta: true, EventSummaryMode: mode,
			})
			if err != nil {
				t.Fatalf("SyncChannelMessages(%s): %v", mode, err)
			}
			// Store slice order must NOT be mutated by sorting.
			for k := range origMultiOrder {
				if origMulti[k].EventKey != origMultiOrder[k] {
					t.Fatalf("store slice mutated in place: %+v", origMulti)
				}
			}
			// s1: open single-key stream.
			m0 := got.Messages[0]
			if string(m0.StreamData) != "hello stream" || m0.End != 0 || m0.EventMeta == nil || m0.EventMeta.Completed || m0.EventMeta.OpenEventCount != 1 || m0.EventHint == nil || m0.EventHint.ClientMsgNo != "s1" {
				t.Fatalf("m0 (%s) mismatch: %+v meta=%+v hint=%+v", mode, m0, m0.EventMeta, m0.EventHint)
			}
			if mode == "full" {
				snap, ok := m0.EventMeta.Events[0].Snapshot.(map[string]any)
				if !ok || snap["text"] != "hello stream" {
					t.Fatalf("m0 full snapshot mismatch: %#v", m0.EventMeta.Events[0].Snapshot)
				}
			} else if m0.EventMeta.Events[0].Snapshot != nil {
				t.Fatalf("m0 basic snapshot should be nil: %#v", m0.EventMeta.Events[0].Snapshot)
			}
			// s2: multi-key closed/error, sorted EventKeys ("main" < "tool:2"), completed via EventKeyFinish.
			m1 := got.Messages[1]
			if string(m1.StreamData) != "partial" || m1.End != 1 || m1.EndReason != 3 || m1.Error != "boom" ||
				m1.EventMeta == nil || !m1.EventMeta.Completed || m1.EventMeta.EventCount != 2 ||
				m1.EventMeta.Events[0].EventKey != EventKeyDefault || m1.EventMeta.Events[1].EventKey != "tool:2" {
				t.Fatalf("m1 (%s) mismatch: %+v meta=%+v", mode, m1, m1.EventMeta)
			}
			if mode == "full" && (!m1.EventMeta.FinishWakeAll || len(m1.EventMeta.FinishWakeUIDs) != 1 || m1.EventMeta.FinishWakeUIDs[0] != "agent-1") {
				t.Fatalf("m1 full finish wake mismatch: %+v", m1.EventMeta)
			}
			// s3: non-JSON snapshot falls back to raw detached copy.
			m2 := got.Messages[2]
			if !bytes.Equal(m2.StreamData, []byte("raw-non-json-bytes")) || m2.End != 1 {
				t.Fatalf("m2 (%s) mismatch: stream=%q end=%d", mode, m2.StreamData, m2.End)
			}
			// Mutating returned StreamData must not mutate EventStore backing bytes.
			m2.StreamData[0] = 'Z'
			if string(eventStore.stateRows[keyInvalidJSON][0].SnapshotPayload) != "raw-non-json-bytes" {
				t.Fatalf("EventStore SnapshotPayload aliased by returned StreamData")
			}
		})
	}
}

// TestPageReaderFastPathDeadlinesAndMultiWave ensures the single-channel / small-batch
// stack-backed fast path preserves deadline precedence, cancellation, and error propagation.
func TestPageReaderFastPathDeadlinesAndMultiWave(t *testing.T) {
	var seenHasDeadline bool
	var seenRemaining time.Duration
	reader := NewPageReader(committedReadFunc(func(ctx context.Context, queries []MessageScanQuery) ([]MessageScanResult, error) {
		dl, ok := ctx.Deadline()
		seenHasDeadline = ok
		if ok {
			seenRemaining = time.Until(dl)
		}
		out := make([]MessageScanResult, len(queries))
		for i, q := range queries {
			out[i] = MessageScanResult{Messages: []SyncedMessage{{
				ChannelID: q.ChannelID.ID, ChannelType: q.ChannelID.Type,
				MessageID: uint64(i + 1), MessageSeq: 1,
			}}}
		}
		return out, nil
	}))

	// 1. Caller with NO deadline gets bounded messagePageScanTimeout.
	if _, err := reader.SyncMessages(context.Background(), ChannelMessageQuery{
		ChannelID: ChannelID{ID: "g1", Type: 2}, Limit: 10,
	}); err != nil {
		t.Fatalf("SyncMessages(no deadline): %v", err)
	}
	if !seenHasDeadline || seenRemaining > messagePageScanTimeout+time.Second {
		t.Fatalf("expected bounded deadline <= %v, got has=%v rem=%v", messagePageScanTimeout, seenHasDeadline, seenRemaining)
	}

	// 2. Caller with EARLIER deadline keeps its tighter deadline without extending it.
	tightCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := reader.SyncMessages(tightCtx, ChannelMessageQuery{
		ChannelID: ChannelID{ID: "g1", Type: 2}, Limit: 10,
	}); err != nil {
		t.Fatalf("SyncMessages(tight deadline): %v", err)
	}
	if !seenHasDeadline || seenRemaining > 250*time.Millisecond {
		t.Fatalf("expected tight deadline preserved, got has=%v rem=%v", seenHasDeadline, seenRemaining)
	}

	// 3. Batch > 8 items uses heap slice fallback cleanly.
	queries := make([]ChannelMessageQuery, 12)
	for i := range queries {
		queries[i] = ChannelMessageQuery{ChannelID: ChannelID{ID: "g1", Type: 2}, Limit: 5}
	}
	res, err := reader.SyncMessagesBatch(context.Background(), queries)
	if err != nil || len(res) != 12 {
		t.Fatalf("SyncMessagesBatch(12) = (%d, %v)", len(res), err)
	}

	// 4. Canceled context fails closed immediately.
	canceled, cCancel := context.WithCancel(context.Background())
	cCancel()
	if _, err := reader.SyncMessages(canceled, ChannelMessageQuery{ChannelID: ChannelID{ID: "g1", Type: 2}, Limit: 5}); !errors.Is(err, context.Canceled) {
		t.Fatalf("SyncMessages(canceled) = %v, want context.Canceled", err)
	}
}
