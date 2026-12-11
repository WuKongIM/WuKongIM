package cluster

import (
	"bytes"
	"context"
	"encoding/binary"
	"reflect"
	"testing"

	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
	"github.com/stretchr/testify/require"
	"go.etcd.io/raft/v3/raftpb"
)

// TestDecodeSlotRaftBatchFastPathParityContracts verifies exact protobuf parity
// between decodeSlotRaftBatchInto and raftpb.Message.Unmarshal across all Raft
// message shapes, edge cases, malformed frames, and Context slab capacity isolation.
func TestDecodeSlotRaftBatchFastPathParityContracts(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		envelopes []multiraft.Envelope
	}{
		{
			name: "heartbeats_and_responses_with_contexts",
			envelopes: []multiraft.Envelope{
				{
					SlotID: 1,
					Message: raftpb.Message{
						Type:    raftpb.MsgHeartbeat,
						From:    1,
						To:      2,
						Term:    42,
						Commit:  1000,
						Context: []byte("rb-slot1-seq1"),
					},
				},
				{
					SlotID: 2,
					Message: raftpb.Message{
						Type:    raftpb.MsgHeartbeatResp,
						From:    2,
						To:      1,
						Term:    42,
						Context: []byte("rb-slot2-seq2"),
					},
				},
				{
					SlotID: 3,
					Message: raftpb.Message{
						Type:       raftpb.MsgAppResp,
						From:       2,
						To:         1,
						Term:       42,
						Index:      1024,
						LogTerm:    41,
						Reject:     true,
						RejectHint: 999,
					},
				},
				{
					SlotID: 4,
					Message: raftpb.Message{
						Type:    raftpb.MsgVote,
						From:    3,
						To:      1,
						Term:    43,
						Index:   2048,
						LogTerm: 42,
						Vote:    3,
						Context: []byte{},
					},
				},
			},
		},
		{
			name: "mixed_fast_and_complex_entries_snapshot_responses",
			envelopes: []multiraft.Envelope{
				{
					SlotID: 1,
					Message: raftpb.Message{
						Type:    raftpb.MsgHeartbeat,
						From:    1,
						To:      2,
						Term:    5,
						Context: []byte("ctx-before-app"),
					},
				},
				{
					SlotID: 2,
					Message: raftpb.Message{
						Type:    raftpb.MsgApp,
						From:    1,
						To:      2,
						Term:    5,
						LogTerm: 4,
						Index:   10,
						Commit:  9,
						Entries: []raftpb.Entry{
							{Term: 5, Index: 11, Type: raftpb.EntryNormal, Data: []byte("payload-1")},
							{Term: 5, Index: 12, Type: raftpb.EntryConfChangeV2, Data: []byte("cc-2")},
						},
						Context: []byte("ctx-on-app"),
					},
				},
				{
					SlotID: 3,
					Message: raftpb.Message{
						Type: raftpb.MsgSnap,
						From: 1,
						To:   2,
						Term: 5,
						Snapshot: &raftpb.Snapshot{
							Data: []byte("snap-bytes"),
							Metadata: raftpb.SnapshotMetadata{
								Index: 100,
								Term:  5,
								ConfState: raftpb.ConfState{
									Voters: []uint64{1, 2, 3},
								},
							},
						},
					},
				},
				{
					SlotID: 4,
					Message: raftpb.Message{
						Type: raftpb.MsgStorageAppend,
						From: 1,
						To:   1,
						Term: 5,
						Vote: 1,
						Responses: []raftpb.Message{
							{Type: raftpb.MsgStorageAppendResp, From: 1, To: 1, Term: 5, Index: 12},
						},
					},
				},
				{
					SlotID: 5,
					Message: raftpb.Message{
						Type:    raftpb.MsgReadIndexResp,
						From:    1,
						To:      2,
						Term:    5,
						Index:   55,
						Context: []byte("ctx-after-complex"),
					},
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := encodeSlotRaftBatch(tc.envelopes)
			require.NoError(t, err)

			// Compute reference decode via etcd raftpb.Message.Unmarshal.
			want := referenceDecodeSlotRaftBatch(t, raw)

			got, err := decodeSlotRaftBatchInto(raw, make([]multiraft.Envelope, 0, len(tc.envelopes)))
			require.NoError(t, err)
			require.True(t, reflect.DeepEqual(want, got), "decoded mismatch:\nwant=%+v\ngot=%+v", want, got)

			// Verify Context slices do not alias input payload and are capacity-isolated.
			origPayload := append([]byte(nil), raw...)
			for i := range raw {
				raw[i] ^= 0xff
			}
			for i := range got {
				require.True(t, reflect.DeepEqual(want[i].Message, got[i].Message), "env[%d] aliased mutated wire payload", i)
			}
			// Appending to any envelope's Context must never overwrite another envelope's Context.
			var snapshots [][]byte
			for i := range got {
				if got[i].Message.Context == nil {
					snapshots = append(snapshots, nil)
				} else if len(got[i].Message.Context) == 0 {
					snapshots = append(snapshots, []byte{})
				} else {
					snapshots = append(snapshots, append([]byte(nil), got[i].Message.Context...))
				}
			}
			for i := range got {
				if len(got[i].Message.Context) > 0 {
					got[i].Message.Context = append(got[i].Message.Context, 'Z', 'Z', 'Z')
					for j := range got {
						if j == i {
							continue
						}
						require.Equal(t, snapshots[j], got[j].Message.Context, "appending env[%d].Context clobbered env[%d].Context", i, j)
					}
					break
				}
			}
			_ = origPayload
		})
	}
}

func TestDecodeSlotRaftBatchRawWireEdgeCases(t *testing.T) {
	t.Parallel()

	// Build raw protobuf wire payloads testing repeated field 12 (Context),
	// zero-length field 12, unknown field (tag 15), wrong wire type, and truncation.
	wrapSingle := func(msgBytes []byte) []byte {
		var buf bytes.Buffer
		buf.WriteString(slotRaftBatchMagic)
		var tmp [10]byte
		buf.Write(tmp[:binary.PutUvarint(tmp[:], 1)])
		buf.Write(tmp[:binary.PutUvarint(tmp[:], 7)])
		buf.Write(tmp[:binary.PutUvarint(tmp[:], uint64(len(msgBytes)))])
		buf.Write(msgBytes)
		return buf.Bytes()
	}

	// 1. Repeated field 12 (last wins), including zero-length field 12.
	t.Run("repeated_and_empty_context", func(t *testing.T) {
		var msgBytes []byte
		// field 1 (Type) = MsgHeartbeat (16): tag = (1<<3)|0 = 0x08
		msgBytes = append(msgBytes, 0x08, byte(raftpb.MsgHeartbeat))
		// field 12 (Context) = "first": tag = (12<<3)|2 = 0x62
		msgBytes = append(msgBytes, 0x62, 5, 'f', 'i', 'r', 's', 't')
		// field 12 (Context) = "" (zero-length): tag = 0x62, len = 0
		msgBytes = append(msgBytes, 0x62, 0)
		// field 10 (Reject) = 2 (non-1 true): tag = (10<<3)|0 = 0x50
		msgBytes = append(msgBytes, 0x50, 2)

		frame := wrapSingle(msgBytes)
		want := referenceDecodeSlotRaftBatch(t, frame)
		got, err := decodeSlotRaftBatchInto(frame, nil)
		require.NoError(t, err)
		require.True(t, reflect.DeepEqual(want, got), "want=%+v got=%+v", want, got)
		require.NotNil(t, got[0].Message.Context, "zero-length wire Context must decode as non-nil empty slice like etcd Unmarshal")
		require.Empty(t, got[0].Message.Context)
		require.True(t, got[0].Message.Reject)
	})

	// 2. Repeated field 12 where last is non-empty.
	t.Run("repeated_context_last_wins", func(t *testing.T) {
		var msgBytes []byte
		msgBytes = append(msgBytes, 0x08, byte(raftpb.MsgHeartbeatResp))
		msgBytes = append(msgBytes, 0x62, 3, 'o', 'l', 'd')
		msgBytes = append(msgBytes, 0x62, 3, 'n', 'e', 'w')

		frame := wrapSingle(msgBytes)
		want := referenceDecodeSlotRaftBatch(t, frame)
		got, err := decodeSlotRaftBatchInto(frame, nil)
		require.NoError(t, err)
		require.True(t, reflect.DeepEqual(want, got))
		require.Equal(t, []byte("new"), got[0].Message.Context)
	})

	// 3. Unknown wire field must fall back cleanly to raftpb.Message.Unmarshal.
	t.Run("unknown_field_fallback", func(t *testing.T) {
		var msgBytes []byte
		msgBytes = append(msgBytes, 0x08, byte(raftpb.MsgHeartbeat))
		// field 15, wireType 0 (varint) = 99: tag = (15<<3)|0 = 0x78
		msgBytes = append(msgBytes, 0x78, 99)
		msgBytes = append(msgBytes, 0x62, 2, 'o', 'k')

		frame := wrapSingle(msgBytes)
		want := referenceDecodeSlotRaftBatch(t, frame)
		got, err := decodeSlotRaftBatchInto(frame, nil)
		require.NoError(t, err)
		require.True(t, reflect.DeepEqual(want, got))
	})

	// 4. Truncated varint / wrong wire type must return an error just like raftpb.Message.Unmarshal.
	t.Run("malformed_message_errors", func(t *testing.T) {
		badPayloads := [][]byte{
			{0x08, 0x80},           // truncated varint
			{0x0a, 0x01, 0x00},     // field 1 wrong wireType 2
			{0x62, 0x05, 'a', 'b'}, // truncated Context bytes
			{0x00, 0x01},           // illegal fieldNum 0
		}
		for _, bad := range badPayloads {
			frame := wrapSingle(bad)
			_, err := decodeSlotRaftBatchInto(frame, nil)
			require.Error(t, err)
		}
	})
}

func referenceDecodeSlotRaftBatch(t *testing.T, payload []byte) []multiraft.Envelope {
	t.Helper()
	require.True(t, bytes.HasPrefix(payload, []byte(slotRaftBatchMagic)))
	pos := len(slotRaftBatchMagic)
	count, err := readSlotRaftBatchUvarint(payload, &pos)
	require.NoError(t, err)
	out := make([]multiraft.Envelope, 0, count)
	for range count {
		slotID, err := readSlotRaftBatchUvarint(payload, &pos)
		require.NoError(t, err)
		msgLen, err := readSlotRaftBatchUvarint(payload, &pos)
		require.NoError(t, err)
		var msg raftpb.Message
		require.NoError(t, msg.Unmarshal(payload[pos:pos+int(msgLen)]))
		pos += int(msgLen)
		out = append(out, multiraft.Envelope{SlotID: multiraft.SlotID(slotID), Message: msg})
	}
	return out
}

type plainRecordingSender struct {
	sent [][]byte
}

func (s *plainRecordingSender) Send(_ context.Context, _ uint64, _ uint8, payload []byte) error {
	// Intentionally retain payload without copying to verify caller detaches pooled buffers.
	s.sent = append(s.sent, payload)
	return nil
}

type ownedRecordingSender struct {
	sent [][]byte
}

func (s *ownedRecordingSender) Send(_ context.Context, _ uint64, _ uint8, payload []byte) error {
	s.sent = append(s.sent, append([]byte(nil), payload...))
	return nil
}

func (s *ownedRecordingSender) SendOwned(_ context.Context, _ uint64, _ uint8, payload transport.OwnedBuffer) error {
	s.sent = append(s.sent, append([]byte(nil), payload.Bytes()...))
	payload.Release()
	return nil
}

// TestNetworkSlotTransportSendIsolationContracts verifies that both OwnedSender
// and plain Sender receive identical WKSRB1 wire bytes without buffer aliasing
// across consecutive sends.
func TestNetworkSlotTransportSendIsolationContracts(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	plain := &plainRecordingSender{}
	owned := &ownedRecordingSender{}
	txPlain := networkSlotTransport{sender: plain}
	txOwned := networkSlotTransport{sender: owned}

	batches := [][]multiraft.Envelope{
		{
			{SlotID: 1, Message: raftpb.Message{Type: raftpb.MsgHeartbeat, From: 1, To: 2, Term: 1, Context: []byte("batch-1-n2")}},
			{SlotID: 2, Message: raftpb.Message{Type: raftpb.MsgHeartbeat, From: 1, To: 3, Term: 1, Context: []byte("batch-1-n3")}},
		},
		{
			{SlotID: 1, Message: raftpb.Message{Type: raftpb.MsgHeartbeat, From: 1, To: 2, Term: 2, Context: []byte("batch-2-n2")}},
			{SlotID: 2, Message: raftpb.Message{Type: raftpb.MsgHeartbeat, From: 1, To: 3, Term: 2, Context: []byte("batch-2-n3")}},
		},
		{
			{SlotID: 3, Message: raftpb.Message{Type: raftpb.MsgHeartbeatResp, From: 1, To: 2, Term: 3, Context: []byte("single-env")}},
		},
	}

	for _, b := range batches {
		require.NoError(t, txPlain.Send(ctx, b))
		require.NoError(t, txOwned.Send(ctx, b))
	}

	require.Equal(t, len(owned.sent), len(plain.sent))
	for i := range owned.sent {
		require.Equal(t, owned.sent[i], plain.sent[i], "frame[%d] diverged or was overwritten by buffer reuse", i)
	}
}

type noopOwnedSender struct{}

func (noopOwnedSender) Send(context.Context, uint64, uint8, []byte) error { return nil }
func (noopOwnedSender) SendOwned(_ context.Context, _ uint64, _ uint8, payload transport.OwnedBuffer) error {
	payload.Release()
	return nil
}

var _ clusternet.OwnedSender = noopOwnedSender{}

func BenchmarkNetworkSlotTransportSendHeartbeats3Node(b *testing.B) {
	ctx := context.Background()
	tx := networkSlotTransport{sender: noopOwnedSender{}}
	batch := make([]multiraft.Envelope, 8)
	for i := range batch {
		batch[i] = multiraft.Envelope{
			SlotID: multiraft.SlotID(1 + (i / 2)),
			Message: raftpb.Message{
				Type:    raftpb.MsgHeartbeat,
				From:    1,
				To:      uint64(2 + (i % 2)),
				Term:    10,
				Commit:  uint64(1000 + i),
				Context: []byte("rb-000000123"),
			},
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if err := tx.Send(ctx, batch); err != nil {
			b.Fatalf("Send: %v", err)
		}
	}
}

func BenchmarkDecodeSlotRaftBatchHeartbeats8(b *testing.B) {
	batch := make([]multiraft.Envelope, 8)
	for i := range batch {
		batch[i] = multiraft.Envelope{
			SlotID: multiraft.SlotID(1 + i),
			Message: raftpb.Message{
				Type:    raftpb.MsgHeartbeat,
				From:    1,
				To:      2,
				Term:    10,
				Commit:  uint64(1000 + i),
				Context: []byte("rb-000000123"),
			},
		}
	}
	payload, err := encodeSlotRaftBatch(batch)
	if err != nil {
		b.Fatalf("encodeSlotRaftBatch: %v", err)
	}
	dst := make([]multiraft.Envelope, 0, 16)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		out, err := decodeSlotRaftBatchInto(payload, dst[:0])
		if err != nil || len(out) != 8 {
			b.Fatalf("decodeSlotRaftBatchInto: len=%d err=%v", len(out), err)
		}
		dst = out
	}
}
