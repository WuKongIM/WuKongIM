package mqtt

import (
	"bytes"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	wire "github.com/WuKongIM/WuKongIM/pkg/protocol/mqtt"
	"github.com/stretchr/testify/require"
)

func testAdapterPublish() *wire.Publish {
	return &wire.Publish{
		Topic:    "wk/v1/groups/Z3JvdXAtMDAx/messages",
		QoS:      1,
		PacketID: 99,
		Properties: []wire.Property{
			{ID: wire.UserProperty, Text: "wk.message_id", Value: "1234567890123456"},
			{ID: wire.UserProperty, Text: "wk.message_seq", Value: "42"},
			{ID: wire.UserProperty, Text: "wk.from_uid", Value: "alice"},
			{ID: wire.UserProperty, Text: "wk.channel_id", Value: "group-001"},
			{ID: wire.UserProperty, Text: "wk.channel_type", Value: "2"},
			{ID: wire.UserProperty, Text: "wk.client_msg_no", Value: "cmn-99"},
		},
		Payload: bytes.Repeat([]byte("gateway-mqtt-payload"), 8),
	}
}

func TestAdapterEncodeRespectsPeerMaximumPacketSizeAndRejectsUnsupported(t *testing.T) {
	a := New(wire.Limits{MaxPacketBytes: 4096})
	sess := session.New(session.Config{ID: 1})
	pub := testAdapterPublish()

	full, err := a.EncodePacket(sess, pub, session.OutboundMeta{})
	require.NoError(t, err)

	sess.SetValue(SessionMaximumPacketSize, uint32(len(full)-1))
	_, err = a.EncodePacket(sess, pub, session.OutboundMeta{})
	require.Error(t, err)

	sess.SetValue(SessionMaximumPacketSize, uint32(len(full)))
	exact, err := a.EncodePacket(sess, pub, session.OutboundMeta{})
	require.NoError(t, err)
	require.Equal(t, full, exact)

	_, err = a.EncodePacket(sess, "not-a-packet", session.OutboundMeta{})
	require.Error(t, err)
}

func TestAdapterEncodePacketOwnedParityFailureModesAndZeroAlloc(t *testing.T) {
	a := New(wire.Limits{MaxPacketBytes: 4096})
	sess := session.New(session.Config{ID: 1})
	pub := testAdapterPublish()

	want, err := a.EncodePacket(sess, pub, session.OutboundMeta{})
	require.NoError(t, err)

	got, rel, err := a.EncodePacketOwned(sess, pub, session.OutboundMeta{})
	require.NoError(t, err)
	require.NotNil(t, rel)
	require.Equal(t, want, got)
	rel.ReleasePayload()

	// Peer MaximumPacketSize failure must return nil releaser and error.
	sess.SetValue(SessionMaximumPacketSize, uint32(len(want)-1))
	_, badRel, err := a.EncodePacketOwned(sess, pub, session.OutboundMeta{})
	require.Error(t, err)
	require.Nil(t, badRel)

	// Unsupported value must fail with nil releaser.
	_, badRel, err = a.EncodePacketOwned(sess, "unsupported", session.OutboundMeta{})
	require.Error(t, err)
	require.Nil(t, badRel)

	// Static PINGRESP path returns exact bytes and respects limits.
	sess.SetValue(SessionMaximumPacketSize, uint32(1))
	_, badRel, err = a.EncodePacketOwned(sess, &wire.Pingresp{}, session.OutboundMeta{})
	require.Error(t, err)
	require.Nil(t, badRel)

	sess.SetValue(SessionMaximumPacketSize, uint32(4096))
	pingBytes, pingRel, err := a.EncodePacketOwned(sess, &wire.Pingresp{}, session.OutboundMeta{})
	require.NoError(t, err)
	require.Equal(t, []byte{0xd0, 0x00}, pingBytes)
	if pingRel != nil {
		pingRel.ReleasePayload()
	}

	// Steady-state EncodePacketOwned must be 0 allocs/op.
	warmupOut, warmupRel, err := a.EncodePacketOwned(sess, pub, session.OutboundMeta{})
	require.NoError(t, err)
	require.Equal(t, want, warmupOut)
	warmupRel.ReleasePayload()

	pubAllocs := testing.AllocsPerRun(200, func() {
		out, r, err := a.EncodePacketOwned(sess, pub, session.OutboundMeta{})
		if err != nil || len(out) != len(want) {
			t.Fatalf("EncodePacketOwned failed: len=%d err=%v", len(out), err)
		}
		r.ReleasePayload()
	})
	require.Zero(t, pubAllocs)

	ping := &wire.Pingresp{}
	pingAllocs := testing.AllocsPerRun(200, func() {
		out, r, err := a.EncodePacketOwned(sess, ping, session.OutboundMeta{})
		if err != nil || len(out) != 2 {
			t.Fatalf("EncodePacketOwned(ping) failed: len=%d err=%v", len(out), err)
		}
		if r != nil {
			r.ReleasePayload()
		}
	})
	require.Zero(t, pingAllocs)
}

func BenchmarkAdapterEncodePacketOwnedPublish(b *testing.B) {
	a := New(wire.Limits{})
	sess := session.New(session.Config{ID: 1})
	pub := testAdapterPublish()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, rel, err := a.EncodePacketOwned(sess, pub, session.OutboundMeta{})
		if err != nil || len(out) == 0 {
			b.Fatalf("EncodePacketOwned failed: %v", err)
		}
		rel.ReleasePayload()
	}
}

func BenchmarkAdapterEncodePacketPublish(b *testing.B) {
	a := New(wire.Limits{})
	sess := session.New(session.Config{ID: 1})
	pub := testAdapterPublish()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := a.EncodePacket(sess, pub, session.OutboundMeta{})
		if err != nil || len(out) == 0 {
			b.Fatalf("encode failed: %v", err)
		}
	}
}

func BenchmarkAdapterEncodePacketPingresp(b *testing.B) {
	a := New(wire.Limits{})
	sess := session.New(session.Config{ID: 1})
	resp := &wire.Pingresp{}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := a.EncodePacket(sess, resp, session.OutboundMeta{})
		if err != nil || len(out) != 2 {
			b.Fatalf("encode failed: %v", err)
		}
	}
}

func BenchmarkAdapterDecodePacketsCoalesced(b *testing.B) {
	a := New(wire.Limits{})
	sess := session.New(session.Config{ID: 1})
	pubBytes, err := wire.Encode(testAdapterPublish(), wire.Limits{})
	if err != nil {
		b.Fatal(err)
	}
	ackBytes, err := wire.Encode(&wire.Puback{PacketID: 99}, wire.Limits{})
	if err != nil {
		b.Fatal(err)
	}
	var batch []byte
	batch = append(batch, pubBytes...)
	batch = append(batch, ackBytes...)
	batch = append(batch, 0xc0, 0x00)
	b.ReportAllocs()
	b.SetBytes(int64(len(batch)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pkts, n, err := a.DecodePackets(sess, batch)
		if err != nil || n != len(batch) || len(pkts) != 3 {
			b.Fatalf("decode failed: len=%d n=%d err=%v", len(pkts), n, err)
		}
	}
}
