package wire

import (
	"fmt"
	"io"
	"net"

	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/core"
)

// AppendFrame appends a frame header and body to buffers without copying the body.
// The appended net.Buffers borrow frame.Body.Bytes(); callers must keep the payload
// alive and release it only after net.Buffers.WriteTo completes.
func AppendFrame(buffers *net.Buffers, frame Frame, maxBodyBytes int) error {
	var encoded [HeaderSize]byte
	return AppendFrameWithHeader(buffers, &encoded, frame, maxBodyBytes)
}

// AppendFrameWithHeader appends a frame header encoded into caller-owned
// headerBuf and borrows frame.Body.Bytes() without heap allocations.
func AppendFrameWithHeader(buffers *net.Buffers, headerBuf *[HeaderSize]byte, frame Frame, maxBodyBytes int) error {
	body := frame.Body.Bytes()
	if len(body) > maxBodyBytes {
		return fmt.Errorf("%w: body %d > max %d", core.ErrMsgTooLarge, len(body), maxBodyBytes)
	}
	if uint64(len(body)) > uint64(^uint32(0)) {
		return fmt.Errorf("%w: body %d > uint32", core.ErrMsgTooLarge, len(body))
	}

	header := frame.Header
	header.BodyLen = uint32(len(body))
	if err := validateOutboundHeader(header, maxBodyBytes); err != nil {
		return err
	}

	EncodeHeaderInto(headerBuf, header)
	*buffers = append(*buffers, headerBuf[:])
	if len(body) > 0 {
		*buffers = append(*buffers, body)
	}
	return nil
}

// WriteFrame writes one frame using net.Buffers. It borrows frame.Body.Bytes() for
// the duration of the call and does not release frame.Body.
func WriteFrame(w io.Writer, frame Frame, maxBodyBytes int) error {
	return WriteFrames(w, []Frame{frame}, maxBodyBytes)
}

// WriteFrames writes frames as one net.Buffers batch. It borrows every
// frame.Body.Bytes() for the duration of the call and does not release bodies.
func WriteFrames(w io.Writer, frames []Frame, maxBodyBytes int) error {
	var buffers net.Buffers
	return WriteFramesInto(w, &buffers, frames, maxBodyBytes)
}

// WriteFramesInto writes frames using the caller-provided net.Buffers as scratch.
// It resets buffers to zero length, appends each frame's header and borrowed body,
// and writes them as one batch. The caller's backing capacity is reused across calls.
// It borrows every frame.Body.Bytes() for the duration of the call and does not
// release bodies.
func WriteFramesInto(w io.Writer, buffers *net.Buffers, frames []Frame, maxBodyBytes int) error {
	var headers [][HeaderSize]byte
	return WriteFramesWithScratch(w, buffers, &headers, frames, maxBodyBytes)
}

// smallWriteCoalesceMaxBytes bounds the total wire bytes copied into a
// connection-owned contiguous write scratch buffer to replace scatter-gather
// writev syscalls with a single write on small RPC frame batches.
const smallWriteCoalesceMaxBytes = 8 * 1024

// WriteFramesWithScratchAndBuffer writes frames to w. Small batches whose total
// encoded size fits within smallWriteCoalesceMaxBytes are copied into caller-owned
// flatBuf and written in one contiguous w.Write call, avoiding scatter-gather
// iovec marshaling overhead; larger batches fall back to zero-copy net.Buffers
// via WriteFramesWithScratch without growing flatBuf.
func WriteFramesWithScratchAndBuffer(w io.Writer, buffers *net.Buffers, headers *[][HeaderSize]byte, flatBuf *[]byte, frames []Frame, maxBodyBytes int) error {
	if len(frames) == 0 {
		if buffers != nil {
			*buffers = (*buffers)[:0]
		}
		return nil
	}
	if flatBuf != nil {
		totalBytes := 0
		fitsFlat := true
		for _, frame := range frames {
			bodyLen := len(frame.Body.Bytes())
			if bodyLen > maxBodyBytes || uint64(bodyLen) > uint64(^uint32(0)) {
				fitsFlat = false
				break
			}
			totalBytes += HeaderSize + bodyLen
			if totalBytes > smallWriteCoalesceMaxBytes {
				fitsFlat = false
				break
			}
		}
		if fitsFlat {
			// Validate every header before writing any byte to w.
			for _, frame := range frames {
				header := frame.Header
				header.BodyLen = uint32(len(frame.Body.Bytes()))
				if err := validateOutboundHeader(header, maxBodyBytes); err != nil {
					return err
				}
			}
			buf := *flatBuf
			if cap(buf) < totalBytes {
				buf = make([]byte, totalBytes)
			} else {
				buf = buf[:totalBytes]
			}
			offset := 0
			for _, frame := range frames {
				body := frame.Body.Bytes()
				header := frame.Header
				header.BodyLen = uint32(len(body))
				EncodeHeaderInto((*[HeaderSize]byte)(buf[offset:offset+HeaderSize]), header)
				offset += HeaderSize
				if len(body) > 0 {
					copy(buf[offset:offset+len(body)], body)
					offset += len(body)
				}
			}
			n, err := w.Write(buf[:offset])
			*flatBuf = buf[:0]
			if err != nil {
				return err
			}
			if n != offset {
				return io.ErrShortWrite
			}
			return nil
		}
	}
	return WriteFramesWithScratch(w, buffers, headers, frames, maxBodyBytes)
}

// WriteFramesWithScratch writes frames as one net.Buffers batch using
// caller-owned net.Buffers and header scratch slices to avoid per-frame
// header and net.Buffers allocations on long-lived connection writer loops.
func WriteFramesWithScratch(w io.Writer, buffers *net.Buffers, headers *[][HeaderSize]byte, frames []Frame, maxBodyBytes int) error {
	*buffers = (*buffers)[:0]
	if len(frames) == 0 {
		return nil
	}
	if cap(*headers) < len(frames) {
		*headers = make([][HeaderSize]byte, len(frames))
	} else {
		*headers = (*headers)[:len(frames)]
	}
	headerSlice := *headers
	for i, frame := range frames {
		if err := AppendFrameWithHeader(buffers, &headerSlice[i], frame, maxBodyBytes); err != nil {
			clear(*buffers)
			*buffers = (*buffers)[:0]
			return err
		}
	}
	backing := *buffers
	_, err := buffers.WriteTo(w)
	clear(backing)
	*buffers = backing[:0]
	return err
}

func validateOutboundHeader(header Header, maxBodyBytes int) error {
	if header.Kind != core.FrameKindRPCBudgetRequest && header.BudgetMillis != 0 {
		return fmt.Errorf("%w: unexpected budget", core.ErrInvalidFrame)
	}
	if header.Kind == core.FrameKindRPCCancel && header.BodyLen != 0 {
		return fmt.Errorf("%w: cancel body", core.ErrInvalidFrame)
	}
	if !header.Kind.Valid() {
		return fmt.Errorf("%w: kind %d", core.ErrInvalidFrame, header.Kind)
	}
	if err := header.Priority.Validate(); err != nil {
		return err
	}
	if bodyExceedsMax(header.BodyLen, maxBodyBytes) {
		return fmt.Errorf("%w: body %d > max %d", core.ErrMsgTooLarge, header.BodyLen, maxBodyBytes)
	}
	return nil
}
