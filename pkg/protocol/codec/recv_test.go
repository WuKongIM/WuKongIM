package codec

import (
	"bytes"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/stretchr/testify/assert"
)

func TestRecvEncodeAndDecode(t *testing.T) {

	packet := &frame.RecvPacket{
		MessageID:   1223,
		Expire:      10,
		MessageSeq:  9238934,
		Timestamp:   int32(time.Now().Unix()),
		ChannelID:   "3434",
		ChannelType: 2,
		FromUID:     "123",
		Payload:     []byte("中文测试"),
	}
	packet.Framer = frame.Framer{
		NoPersist: true,
		SyncOnce:  true,
	}

	codec := New()
	// 编码
	packetBytes, err := codec.EncodeFrame(packet, 3)
	assert.NoError(t, err)

	// 解码
	resultPacket, _, err := codec.DecodeFrame(packetBytes, 3)
	assert.NoError(t, err)
	resultRecvPacket, ok := resultPacket.(*frame.RecvPacket)
	assert.Equal(t, true, ok)

	// 比较
	assert.Equal(t, packet.MessageID, resultRecvPacket.MessageID)
	assert.Equal(t, packet.MessageSeq, resultRecvPacket.MessageSeq)
	assert.Equal(t, packet.Timestamp, resultRecvPacket.Timestamp)
	assert.Equal(t, packet.ChannelID, resultRecvPacket.ChannelID)
	assert.Equal(t, packet.ChannelType, resultRecvPacket.ChannelType)
	assert.Equal(t, packet.Payload, resultRecvPacket.Payload)
	assert.Equal(t, packet.Expire, resultRecvPacket.Expire)

	assert.Equal(t, packet.Framer.GetNoPersist(), resultRecvPacket.Framer.GetNoPersist())
	assert.Equal(t, packet.Framer.GetRedDot(), resultRecvPacket.Framer.GetRedDot())
	assert.Equal(t, packet.Framer.GetsyncOnce(), resultRecvPacket.Framer.GetsyncOnce())
}

func TestRecvEncodeAndDecodeSupportsUint64MessageSeqOnLatestVersion(t *testing.T) {
	packet := &frame.RecvPacket{
		MessageID:   1223,
		Expire:      10,
		MessageSeq:  uint64(^uint32(0)) + 7,
		Timestamp:   int32(time.Now().Unix()),
		ChannelID:   "3434",
		ChannelType: 2,
		FromUID:     "123",
		Payload:     []byte("u64"),
	}

	codec := New()
	packetBytes, err := codec.EncodeFrame(packet, frame.LatestVersion)
	assert.NoError(t, err)

	resultPacket, _, err := codec.DecodeFrame(packetBytes, frame.LatestVersion)
	assert.NoError(t, err)
	resultRecvPacket, ok := resultPacket.(*frame.RecvPacket)
	assert.Equal(t, true, ok)
	assert.Equal(t, packet.MessageSeq, resultRecvPacket.MessageSeq)
}

func TestRecvEncodeFramePreallocatesExactCapacity(t *testing.T) {
	packet := &frame.RecvPacket{
		MessageID:   1223,
		Expire:      10,
		MessageSeq:  9238934,
		Timestamp:   int32(time.Now().Unix()),
		ChannelID:   "3434",
		ChannelType: 2,
		FromUID:     "123",
		Payload:     []byte("capacity"),
	}

	packetBytes, err := New().EncodeFrame(packet, frame.LatestVersion)

	assert.NoError(t, err)
	assert.Equal(t, len(packetBytes), cap(packetBytes))
}

func TestRecvEncodeFrameAndWriteFrameAllocBudget(t *testing.T) {
	packet := &frame.RecvPacket{
		MessageID:   1223,
		Expire:      10,
		MessageSeq:  9238934,
		Timestamp:   1700000000,
		ChannelID:   "3434",
		ChannelType: 2,
		FromUID:     "123",
		ClientMsgNo: "bench-client-msg-no",
		Payload:     []byte("benchmark recv payload"),
	}
	proto := New()
	want, err := proto.EncodeFrame(packet, frame.LatestVersion)
	assert.NoError(t, err)

	encodeAllocs := testing.AllocsPerRun(100, func() {
		got, err := proto.EncodeFrame(packet, frame.LatestVersion)
		if err != nil || len(got) != len(want) {
			t.Fatalf("EncodeFrame() = (%d, %v)", len(got), err)
		}
	})
	assert.Equal(t, float64(1), encodeAllocs, "EncodeFrame should allocate only the returned frame slice")

	buf := bytes.NewBuffer(make([]byte, 0, len(want)))
	writeAllocs := testing.AllocsPerRun(100, func() {
		buf.Reset()
		if err := proto.WriteFrame(buf, packet, frame.LatestVersion); err != nil {
			t.Fatalf("WriteFrame() error = %v", err)
		}
	})
	assert.Equal(t, want, buf.Bytes())
	assert.Equal(t, float64(0), writeAllocs, "WriteFrame into a pre-sized *bytes.Buffer should allocate zero objects")
}

func TestDecodeRecvackAllocBudget(t *testing.T) {
	proto := New()
	raw, err := proto.EncodeFrame(&frame.RecvackPacket{
		MessageID:  123456789,
		MessageSeq: 42,
	}, frame.LatestVersion)
	assert.NoError(t, err)

	allocs := testing.AllocsPerRun(100, func() {
		decoded, n, err := proto.DecodeFrame(raw, frame.LatestVersion)
		if err != nil || n != len(raw) {
			t.Fatalf("DecodeFrame() = (%v, %d, %v)", decoded, n, err)
		}
		ack, ok := decoded.(*frame.RecvackPacket)
		if !ok || ack.MessageID != 123456789 || ack.MessageSeq != 42 {
			t.Fatalf("decoded = %#v", decoded)
		}
	})
	assert.LessOrEqual(t, allocs, float64(1), "DecodeFrame(RECVACK) should allocate at most one object per packet")
}

func BenchmarkRecvEncodeFrame(b *testing.B) {
	packet := &frame.RecvPacket{
		MessageID:   1223,
		Expire:      10,
		MessageSeq:  9238934,
		Timestamp:   int32(time.Date(2026, 4, 30, 12, 0, 0, 0, time.UTC).Unix()),
		ChannelID:   "3434",
		ChannelType: 2,
		FromUID:     "123",
		ClientMsgNo: "bench-client-msg-no",
		Payload:     []byte("benchmark recv payload"),
	}
	proto := New()

	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		encoded, err := proto.EncodeFrame(packet, frame.LatestVersion)
		if err != nil {
			b.Fatalf("EncodeFrame() error = %v", err)
		}
		if len(encoded) == 0 {
			b.Fatal("empty encoded frame")
		}
	}
}
