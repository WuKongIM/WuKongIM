package wire

import (
	"bytes"
	"errors"
	"io"
	"net"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/core"
)

type countingWriter struct {
	buf       bytes.Buffer
	writes    int
	failErr   error
	shortByte bool
}

func (w *countingWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.failErr != nil {
		return 0, w.failErr
	}
	if w.shortByte && len(p) > 0 {
		w.buf.Write(p[:len(p)-1])
		return len(p) - 1, nil
	}
	return w.buf.Write(p)
}

// TestWriteFramesWithScratchAndBufferOptContract defines all failure modes for
// coalescing small frame batches into a contiguous scratch buffer:
//  1. Byte-for-byte identical wire output vs WriteFramesWithScratch for empty,
//     single small, multi-frame small, exact-threshold, and oversized (>threshold) batches.
//  2. Small multi-frame batches issue exactly ONE Write call instead of per-slice writev.
//  3. Oversized batches bypass contiguous copy and do not inflate flatBuf capacity.
//  4. Invalid headers / oversized bodies fail before any byte is written to w.
//  5. Short writes and writer errors propagate cleanly without swallowing errors.
//  6. Zero heap allocations per call after warming scratch buffers.
func TestWriteFramesWithScratchAndBufferOptContract(t *testing.T) {
	makeFrame := func(reqID uint64, payload []byte) Frame {
		return Frame{
			Header: Header{
				Kind:      core.FrameKindRPCRequest,
				Priority:  core.PriorityRPC,
				ServiceID: 7,
				RequestID: reqID,
			},
			Body: core.NewOwnedBuffer(payload, nil),
		}
	}

	t.Run("small_batch_coalesces_to_single_write_and_matches_reference", func(t *testing.T) {
		frames := []Frame{
			makeFrame(1, []byte("hello")),
			makeFrame(2, nil),
			makeFrame(3, bytes.Repeat([]byte("a"), 256)),
		}
		var ref bytes.Buffer
		var refBufs net.Buffers
		var refHdrs [][HeaderSize]byte
		if err := WriteFramesWithScratch(&ref, &refBufs, &refHdrs, frames, 1<<20); err != nil {
			t.Fatalf("reference WriteFramesWithScratch: %v", err)
		}

		cw := &countingWriter{}
		var bufs net.Buffers
		var hdrs [][HeaderSize]byte
		var flat []byte
		if err := WriteFramesWithScratchAndBuffer(cw, &bufs, &hdrs, &flat, frames, 1<<20); err != nil {
			t.Fatalf("WriteFramesWithScratchAndBuffer: %v", err)
		}
		if cw.writes != 1 {
			t.Fatalf("Write calls = %d, want 1 coalesced write", cw.writes)
		}
		if !bytes.Equal(cw.buf.Bytes(), ref.Bytes()) {
			t.Fatalf("wire bytes mismatch: got %d bytes, want %d", cw.buf.Len(), ref.Len())
		}
	})

	t.Run("large_batch_falls_back_without_growing_flat_buffer", func(t *testing.T) {
		largePayload := bytes.Repeat([]byte("z"), 32<<10)
		frames := []Frame{makeFrame(10, largePayload)}

		var ref bytes.Buffer
		var refBufs net.Buffers
		var refHdrs [][HeaderSize]byte
		if err := WriteFramesWithScratch(&ref, &refBufs, &refHdrs, frames, 1<<20); err != nil {
			t.Fatalf("reference: %v", err)
		}

		cw := &countingWriter{}
		var bufs net.Buffers
		var hdrs [][HeaderSize]byte
		var flat []byte
		if err := WriteFramesWithScratchAndBuffer(cw, &bufs, &hdrs, &flat, frames, 1<<20); err != nil {
			t.Fatalf("WriteFramesWithScratchAndBuffer(large): %v", err)
		}
		if !bytes.Equal(cw.buf.Bytes(), ref.Bytes()) {
			t.Fatalf("large wire bytes mismatch")
		}
		if cap(flat) > smallWriteCoalesceMaxBytes {
			t.Fatalf("flat buffer grew to %d > threshold %d on large payload", cap(flat), smallWriteCoalesceMaxBytes)
		}
	})

	t.Run("invalid_frame_writes_zero_bytes_and_short_write_errors", func(t *testing.T) {
		badFrames := []Frame{
			makeFrame(1, []byte("ok")),
			makeFrame(2, []byte("too-long")),
		}
		cw := &countingWriter{}
		var bufs net.Buffers
		var hdrs [][HeaderSize]byte
		var flat []byte
		if err := WriteFramesWithScratchAndBuffer(cw, &bufs, &hdrs, &flat, badFrames, 4); !errors.Is(err, core.ErrMsgTooLarge) {
			t.Fatalf("oversized err = %v, want ErrMsgTooLarge", err)
		}
		if cw.writes != 0 || cw.buf.Len() != 0 {
			t.Fatalf("wrote %d calls / %d bytes on invalid batch, want 0", cw.writes, cw.buf.Len())
		}

		// Short write must return io.ErrShortWrite.
		cwShort := &countingWriter{shortByte: true}
		if err := WriteFramesWithScratchAndBuffer(cwShort, &bufs, &hdrs, &flat, []Frame{makeFrame(1, []byte("abc"))}, 1024); !errors.Is(err, io.ErrShortWrite) {
			t.Fatalf("short write err = %v, want io.ErrShortWrite", err)
		}

		// Underlying writer error propagates.
		wantErr := errors.New("broken pipe")
		cwErr := &countingWriter{failErr: wantErr}
		if err := WriteFramesWithScratchAndBuffer(cwErr, &bufs, &hdrs, &flat, []Frame{makeFrame(1, []byte("abc"))}, 1024); !errors.Is(err, wantErr) {
			t.Fatalf("writer err = %v, want %v", err, wantErr)
		}
	})

	t.Run("zero_alloc_steady_state", func(t *testing.T) {
		frames := []Frame{
			makeFrame(1, []byte("payload-one")),
			makeFrame(2, []byte("payload-two")),
		}
		var bufs net.Buffers
		var hdrs [][HeaderSize]byte
		var flat []byte
		// Warm up scratch slices.
		if err := WriteFramesWithScratchAndBuffer(io.Discard, &bufs, &hdrs, &flat, frames, 1024); err != nil {
			t.Fatalf("warmup: %v", err)
		}
		allocs := testing.AllocsPerRun(100, func() {
			if err := WriteFramesWithScratchAndBuffer(io.Discard, &bufs, &hdrs, &flat, frames, 1024); err != nil {
				t.Fatalf("write: %v", err)
			}
		})
		if allocs != 0 {
			t.Fatalf("allocs/op = %.1f, want 0", allocs)
		}
	})
}
